package stockwatch

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/app/multibuy"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const path = "/industry/stock-watch/"
const templateName = "stock_watch.html"

var Module = module.Module{
	ID: "stockwatch", Title: "Stock Watch",
	Requires: []string{}, Scopes: []module.Scope{},
	EnhanceScopes: []module.Scope{
		{Scope: "esi-assets.read_assets.v1", Unlocks: "Watch personal hangar stock."},
		{Scope: "esi-assets.read_corporation_assets.v1", Unlocks: "Watch corporation hangar stock."},
		{Scope: "esi-corporations.read_divisions.v1", Unlocks: "Show corporation division names."},
	},
	Activities: []string{"industry"},
	Nav: []module.NavSection{{Section: "industry", Entries: []module.NavEntry{
		{Href: path, Label: "Stock Watch", After: "/planner/", Pages: []string{templateName}},
	}}},
	Pages: []module.Page{{Template: templateName, Section: "industry"}},
	Routes: func(r chi.Router, d module.Deps) {
		p := page{d, d.DB()}
		auth := r.With(d.RequireAuth())
		auth.Get(path, p.show)
		auth.Post(path, p.save)
		auth.Get(path+"stations", p.stations)
	},
}

type page struct {
	module.Deps
	q *db.Queries
}

type owner struct {
	Kind string
	ID   int64
}

func (o owner) Key() string { return fmt.Sprintf("%s:%d", o.Kind, o.ID) }
func parseOwner(s string) owner {
	kind, id, _ := strings.Cut(s, ":")
	return owner{kind, positive(id)}
}
func positive(s string) int64 {
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

type option struct{ Key, Name string }
type source struct {
	db.StockWatchSource
	Key, Owner, Location, DivisionName, Status string
	Unavailable                                bool
}
type row struct {
	db.ListStockWatchTargetsRow
	Target, OnHand, Missing string
	Short                   bool
}
type view struct {
	module.ShellData
	Profiles                               []db.ListStockWatchProfilesRow
	Profile                                db.ListStockWatchProfilesRow
	ImportOpen                             bool
	Owners, Locations                      []option
	Picker                                 string
	PickError                              string
	Corporate                              bool
	Divisions                              [8]string
	Sources                                []source
	Rows                                   []row
	Complete, Stale, Unknown               bool
	Oldest                                 time.Time
	ShortCount                             int
	Targets, Shortfall, Notice, ImportText string
}

func (v *view) Shell() *module.ShellData { return &v.ShellData }

func failed(w http.ResponseWriter, err error) {
	logging.Errorf("stock watch: %v", err)
	http.Error(w, "Could not load Stock Watch.", 500)
}
func (p page) stations(w http.ResponseWriter, r *http.Request) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	rows := []module.SuggestItem{}
	if len(term) >= 2 && len(term) <= 180 {
		stations, err := p.q.SuggestMaintenanceStations(r.Context(), term)
		if err != nil {
			failed(w, err)
			return
		}
		for _, s := range stations {
			rows = append(rows, module.SuggestItem{ID: s.StationID, Name: s.Name})
		}
	}
	p.WriteSuggest(w, rows)
}
func (p page) show(w http.ResponseWriter, r *http.Request) {
	p.render(w, r, positive(r.URL.Query().Get("profile")), "")
}
func (p page) render(w http.ResponseWriter, r *http.Request, id int64, notice string) {
	ctx := r.Context()
	user := p.UserID(ctx)
	profiles, err := p.q.ListStockWatchProfiles(ctx, user)
	if err != nil {
		failed(w, err)
		return
	}
	v := view{ShellData: p.PageShell(ctx), Profiles: profiles, Notice: notice, Picker: r.URL.Query().Get("owner")}
	status := 200
	if notice != "" {
		status = 400
		v.ImportOpen = id != 0 && r.PostForm.Get("action") == "import"
		if text := r.PostForm.Get("multibuy"); len(text) <= multibuy.MaxBytes {
			v.ImportText = text
		}
	}
	for _, profile := range profiles {
		if profile.ID == id {
			v.Profile = profile
			break
		}
	}
	if id != 0 && v.Profile.ID == 0 {
		http.NotFound(w, r)
		return
	}
	if v.Profile.ID != 0 {
		if err := p.load(ctx, &v); err != nil {
			failed(w, err)
			return
		}
	}
	p.Render(ctx, w, status, templateName, &v)
}

func (p page) load(ctx context.Context, v *view) error {
	user, id := v.Profile.UserID, v.Profile.ID
	targets, err := p.q.ListStockWatchTargets(ctx, db.ListStockWatchTargetsParams{ID: id, UserID: user})
	if err != nil {
		return err
	}
	sources, err := p.q.ListStockWatchSources(ctx, db.ListStockWatchSourcesParams{ID: id, UserID: user})
	if err != nil {
		return err
	}
	chars, err := p.q.ListCharactersByUser(ctx, user)
	if err != nil {
		return err
	}
	links, err := p.q.ListWorkingCharacterCorporationsByUser(ctx, user)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, ch := range chars {
		names[owner{"character", ch.CharacterID}.Key()] = "Pilot · " + ch.Name
	}
	for _, link := range links {
		if link.CorporationID <= 0 {
			continue
		}
		key := owner{"corporation", link.CorporationID}.Key()
		if _, ok := names[key]; !ok {
			names[key] = "Corporation · " + p.CorpDisplayName(ctx, link.CorporationID)
		}
	}
	for key, name := range names {
		v.Owners = append(v.Owners, option{key, name})
	}
	sort.Slice(v.Owners, func(i, j int) bool { return v.Owners[i].Name < v.Owners[j].Name })
	tracked := map[int64]bool{}
	for _, t := range targets {
		tracked[t.TypeID] = true
	}
	cache := map[string]module.StockInventory{}
	read := func(key string) module.StockInventory {
		if inv, ok := cache[key]; ok {
			return inv
		}
		if names[key] == "" {
			return module.StockInventory{Unavailable: "Owner no longer linked."}
		}
		o := parseOwner(key)
		inv, err := p.StockInventory(ctx, user, o.Kind == "corporation", o.ID, tracked)
		if err != nil {
			logging.Errorf("stock watch inventory: %v", err)
			inv = module.StockInventory{Unavailable: "Unable to read assets."}
		}
		cache[key] = inv
		return inv
	}
	if names[v.Picker] != "" {
		inv := read(v.Picker)
		v.PickError = inv.Unavailable
		v.Corporate = parseOwner(v.Picker).Kind == "corporation"
		v.Divisions = inv.Divisions
		for loc := range inv.Locations {
			v.Locations = append(v.Locations, option{strconv.FormatInt(loc, 10), p.CorpLocationTitle(ctx, loc, nil)})
		}
		sort.Slice(v.Locations, func(i, j int) bool { return v.Locations[i].Name < v.Locations[j].Name })
	} else {
		v.Picker = ""
	}
	v.Complete = len(sources) > 0
	totals := map[int64]int64{}
	// Source keys are unique in PostgreSQL, even with multiple feeding pilots.
	for _, s := range sources {
		key := owner{s.OwnerKind, s.OwnerID}.Key()
		inv := read(key)
		line := source{StockWatchSource: s, Key: key, Owner: names[key], Location: fmt.Sprintf("#%d", s.LocationID), DivisionName: inv.Divisions[s.Division]}
		if line.Owner == "" {
			line.Owner = key
		}
		if s.Division > 0 && line.DivisionName == "" {
			line.DivisionName = fmt.Sprintf("Division %d", s.Division)
		}
		if inv.Unavailable != "" {
			v.Complete = false
			line.Unavailable = true
			line.Status = inv.Unavailable
		} else {
			line.Location = p.CorpLocationTitle(ctx, s.LocationID, nil)
			line.Status = inv.FetchedAt.UTC().Format("02 Jan 15:04 UTC")
			if v.Oldest.IsZero() || inv.FetchedAt.Before(v.Oldest) {
				v.Oldest = inv.FetchedAt
			}
			for typ, qty := range inv.Units[module.StockHangar{LocationID: s.LocationID, Division: s.Division}] {
				if totals[typ] > math.MaxInt64-qty {
					return fmt.Errorf("quantity overflow for type %d", typ)
				}
				totals[typ] += qty
			}
		}
		v.Sources = append(v.Sources, line)
	}
	v.Stale = !v.Oldest.IsZero() && time.Since(v.Oldest) > 2*time.Hour
	v.report(targets, totals)
	return nil
}

func (v *view) report(targets []db.ListStockWatchTargetsRow, totals map[int64]int64) {
	var all, short strings.Builder
	for _, t := range targets {
		if t.Name == "" {
			v.Unknown = true
			t.Name = fmt.Sprintf("Unknown type #%d", t.TypeID)
		}
		multibuy.WriteLine(&all, t.Name, t.TargetQty)
		qty := totals[t.TypeID]
		r := row{ListStockWatchTargetsRow: t, Target: esi.FormatInt(t.TargetQty), OnHand: esi.FormatInt(qty), Missing: "—"}
		if len(v.Sources) == 0 {
			r.OnHand = "—"
		}
		if v.Complete {
			missing := max(t.TargetQty-qty, 0)
			r.Missing = esi.FormatInt(missing)
			if missing > 0 {
				r.Short = true
				v.ShortCount++
				multibuy.WriteLine(&short, t.Name, missing)
			}
		}
		v.Rows = append(v.Rows, r)
	}
	if !v.Unknown {
		v.Targets = strings.TrimSpace(all.String())
		v.Shortfall = strings.TrimSpace(short.String())
	}
}
