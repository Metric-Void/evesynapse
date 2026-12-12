package app

import (
	"context"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"net/http"
	"sort"
	"strings"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Assets, nested. ESI lists every asset flat, with the id of where it
// is: a station, a structure, a system, or another asset (the ship or
// container it is inside).
//
// The index below arranges one character's snapshot by that
// containment: every asset knows the place its outermost container
// sits in, which is what the matrix page (char_assets_matrix.go),
// the value fold (char_assets_values.go) and the search all file by.
// ---------------------------------------------------------------------------

// assetNestMax bounds how deep containment is followed. EVE's own
// nesting stops well short of it; the bound is what makes a damaged
// or looping snapshot harmless.
const assetNestMax = 12

// assetIndex is one character's assets arranged by containment.
type assetIndex struct {
	byID     map[int64]esi.Asset
	children map[int64][]esi.Asset // an asset's id -> the assets directly inside it
	names    map[int64]string      // type id -> name, as far as local data knows
	given    map[int64]string      // an asset's id -> the name its owner gave it (ships, containers)
}

func (app *Application) newAssetIndex(ctx context.Context, items []esi.Asset) *assetIndex {
	ix := &assetIndex{
		byID:     make(map[int64]esi.Asset, len(items)),
		children: map[int64][]esi.Asset{},
	}
	typeIDs := make([]int64, 0, len(items))
	for _, it := range items {
		ix.byID[it.ItemID] = it
		typeIDs = append(typeIDs, it.TypeID)
	}
	for _, it := range items {
		if _, inside := ix.byID[it.LocationID]; inside && it.LocationID != it.ItemID {
			ix.children[it.LocationID] = append(ix.children[it.LocationID], it)
		}
	}
	ix.names = app.esi.CachedTypeNames(ctx, typeIDs)
	// Player-given names, where the worker has fetched them
	// (char_assets_names_worker.go). Only singletons can have one.
	ix.given = map[int64]string{}
	var singles []int64
	for _, it := range items {
		if it.IsSingleton {
			singles = append(singles, it.ItemID)
		}
	}
	if len(singles) > 0 {
		if rows, err := app.queries.ListItemNamesByIDs(ctx, singles); err != nil {
			logging.Errorf("assets: list item names: %v", err)
		} else {
			for _, row := range rows {
				if row.Name != "" {
					ix.given[row.ItemID] = row.Name
				}
			}
		}
	}
	// Types no local tier can name yet become current-page wants on a
	// page render (a no-op elsewhere).
	seen := make(map[int64]bool, len(typeIDs))
	for _, id := range typeIDs {
		if !seen[id] {
			seen[id] = true
			if _, ok := ix.names[id]; !ok {
				app.notePageWantFromContext(ctx, pageWantTypeDescription, id)
			}
		}
	}
	return ix
}

func (ix *assetIndex) nameOf(typeID int64) string {
	if n, ok := ix.names[typeID]; ok {
		return n
	}
	return fmt.Sprintf("Type #%d", typeID)
}

// label is how an asset is named on the page: the name its owner gave
// it when there is one (with its type beside it), else its type.
func (ix *assetIndex) label(it esi.Asset) (name, typeName string) {
	if given := ix.given[it.ItemID]; given != "" {
		return given, ix.nameOf(it.TypeID)
	}
	return ix.nameOf(it.TypeID), ""
}

// place finds where an asset really is: the location of its
// outermost container. containers lists what it is inside, outermost
// first (empty for a top-level asset).
func (ix *assetIndex) place(it esi.Asset) (locID int64, locType string, containers []esi.Asset) {
	cur := it
	for depth := 0; depth < assetNestMax; depth++ {
		parent, inside := ix.byID[cur.LocationID]
		if !inside || parent.ItemID == cur.ItemID {
			break
		}
		containers = append([]esi.Asset{parent}, containers...)
		cur = parent
	}
	return cur.LocationID, cur.LocationType, containers
}

// inside counts every stack within an asset, at any depth.
func (ix *assetIndex) inside(it esi.Asset, depth int) int {
	if depth >= assetNestMax {
		return 0
	}
	n := 0
	for _, child := range ix.children[it.ItemID] {
		n += 1 + ix.inside(child, depth+1)
	}
	return n
}

// ---------------------------------------------------------------------------
// Suggestions for the search box: the items the account actually
// owns, each with whose it is.
// ---------------------------------------------------------------------------

// assetSuggestLimit is how many suggestions the box shows.
const assetSuggestLimit = 10

// characterAssets reads one character's stored asset list. ok is
// false when there is none yet or it cannot be read.
func (app *Application) characterAssets(ctx context.Context, ch db.Character) (items []esi.Asset, ok bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: esi.SnapAssets})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("assets: read snapshot for character %d: %v", ch.CharacterID, err)
		}
		return nil, false
	}
	if err := json.Unmarshal([]byte(snap.Payload), &items); err != nil {
		logging.Errorf("assets: decode snapshot for character %d: %v", ch.CharacterID, err)
		return nil, false
	}
	return items, true
}

// suggestOwnedAssets lists owned item types whose name contains q:
// names that start with it first, then the rest, alphabetical in each.
// The label says whose it is, or how many characters have it.
func (app *Application) suggestOwnedAssets(ctx context.Context, characters []db.Character, q string) []suggestItem {
	out := []suggestItem{}
	needle := strings.ToLower(strings.TrimSpace(q))
	if len(needle) < 2 {
		return out
	}
	owners := map[int64][]string{} // type id -> the characters holding it, in account order
	var typeIDs []int64
	// Singletons, for the names their owners gave them.
	var singles []int64
	singleType, singleOwner := map[int64]int64{}, map[int64]string{}
	for _, ch := range characters {
		items, ok := app.characterAssets(ctx, ch)
		if !ok {
			continue
		}
		has := map[int64]bool{}
		for _, it := range items {
			if it.IsSingleton {
				singles = append(singles, it.ItemID)
				singleType[it.ItemID], singleOwner[it.ItemID] = it.TypeID, ch.Name
			}
			if has[it.TypeID] {
				continue
			}
			has[it.TypeID] = true
			if _, known := owners[it.TypeID]; !known {
				typeIDs = append(typeIDs, it.TypeID)
			}
			owners[it.TypeID] = append(owners[it.TypeID], ch.Name)
		}
	}
	names := app.esi.CachedTypeNames(ctx, typeIDs)
	type match struct {
		id     int64
		name   string
		prefix bool
	}
	var matches []match
	for _, id := range typeIDs {
		name, ok := names[id]
		if !ok {
			continue
		}
		lower := strings.ToLower(name)
		if strings.Contains(lower, needle) {
			matches = append(matches, match{id: id, name: name, prefix: strings.HasPrefix(lower, needle)})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].prefix != matches[j].prefix {
			return matches[i].prefix
		}
		return matches[i].name < matches[j].name
	})
	// A ship or container by the name its owner gave it leads the
	// list: someone typing "zoom" means their Zoom Zoom.
	if len(singles) > 0 {
		if rows, err := app.queries.ListItemNamesByIDs(ctx, singles); err == nil {
			sort.Slice(rows, func(i, j int) bool {
				pi := strings.HasPrefix(strings.ToLower(rows[i].Name), needle)
				pj := strings.HasPrefix(strings.ToLower(rows[j].Name), needle)
				if pi != pj {
					return pi
				}
				return rows[i].Name < rows[j].Name
			})
			for _, row := range rows {
				if row.Name == "" || !strings.Contains(strings.ToLower(row.Name), needle) || len(out) >= assetSuggestLimit {
					continue
				}
				typeID := singleType[row.ItemID]
				label := singleOwner[row.ItemID]
				if typeName, ok := names[typeID]; ok {
					label = typeName + " · " + label
				}
				out = append(out, suggestItem{ID: typeID, Name: row.Name, Label: label})
			}
		}
	}
	if room := assetSuggestLimit - len(out); len(matches) > room {
		matches = matches[:room]
	}
	for _, m := range matches {
		label := owners[m.id][0]
		if n := len(owners[m.id]); n > 1 {
			label = fmt.Sprintf("%d characters", n)
		}
		out = append(out, suggestItem{ID: m.id, Name: m.name, Label: label})
	}
	return out
}

// handleAssetsSuggest serves GET /assets/suggest?q=&scope=&only=: the
// search box's suggestions for the selected scope, using the same
// scope rules and name sources as the Assets search filter.
func (app *Application) handleAssetsSuggest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil || userID == 0 || len(characters) == 0 {
		writeSuggestJSON(w, nil)
		return
	}
	active := characters[0]
	if sid := sessionCharID(app.sessions, ctx); sid != 0 {
		for _, ch := range characters {
			if ch.CharacterID == sid {
				active = ch
				break
			}
		}
	}
	corps := app.enabledCorpAssetOwners(ctx, userID)
	st := parseAssetPageState(r.URL.Query(), characters, active, corps)
	scopeChars := make([]db.Character, 0, len(characters))
	for _, ch := range characters {
		if st.inScope(ch.CharacterID) {
			scopeChars = append(scopeChars, ch)
		}
	}
	suggestions := app.suggestOwnedAssets(ctx, scopeChars, r.URL.Query().Get("q"))
	needle := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(needle) >= 2 {
		for _, corp := range corps {
			if !st.corpInScope(corp.ID) {
				continue
			}
			data, ok := app.corpAssetInventory(ctx, userID, corp)
			if !ok {
				continue
			}
			seen := map[string]bool{}
			for _, item := range data.items {
				name, typeName := data.ix.label(item)
				if !strings.Contains(strings.ToLower(name), needle) && !strings.Contains(strings.ToLower(typeName), needle) {
					continue
				}
				label := data.ownerName(item.ItemID)
				key := fmt.Sprintf("%d:%s:%s", item.TypeID, name, label)
				if seen[key] || len(suggestions) >= assetSuggestLimit {
					continue
				}
				seen[key] = true
				suggestions = append(suggestions, suggestItem{ID: item.TypeID, Name: name, Label: label})
			}
		}
	}
	writeSuggestJSON(w, suggestions)
}
