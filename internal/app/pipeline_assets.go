package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

type pipelineHangarKey struct {
	LocationID int64
	Division   int32 // 0 personal; 1–7 corporation
}

// pipelineStockLot retains source identity even when several owners have
// stock at the same location. Authorization and snapshot completeness must
// be established by the caller before passing items here.
type pipelineStockLot struct {
	OwnerID   int64
	Corporate bool
	ItemID    int64
	Division  int32
	Lot       pipeline.Lot
}

type pipelineStockSnapshot struct {
	Lots     []pipelineStockLot
	Complete bool
	Notes    []string
	Oldest   time.Time
}

// pipelineSelectedStock rechecks ownership, scope and corporation provenance
// whenever selected sources are read. No ESI request is made here.
func (app *Application) pipelineSelectedStock(ctx context.Context, userID int64, tracked map[int64]bool) (pipelineStockSnapshot, error) {
	out := pipelineStockSnapshot{Complete: true}
	if userID <= 0 {
		return pipelineStockSnapshot{}, fmt.Errorf("invalid account")
	}
	type owner struct {
		kind string
		id   int64
	}
	selected := map[owner]map[pipelineHangarKey]bool{}
	rows, err := app.pool.Query(ctx, `SELECT owner_kind,owner_id,location_id,division FROM pipeline_hangar_sources WHERE user_id=$1
		ORDER BY owner_kind,owner_id,location_id,division`, userID)
	if err != nil {
		return pipelineStockSnapshot{}, err
	}
	var owners []owner
	for rows.Next() {
		var src owner
		var key pipelineHangarKey
		if err := rows.Scan(&src.kind, &src.id, &key.LocationID, &key.Division); err != nil {
			rows.Close()
			return pipelineStockSnapshot{}, err
		}
		if selected[src] == nil {
			selected[src] = make(map[pipelineHangarKey]bool)
			owners = append(owners, src)
		}
		selected[src][key] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return pipelineStockSnapshot{}, err
	}
	for _, src := range owners {
		var payload []byte
		var fetchedAt time.Time
		if src.kind == "corporation" {
			snapshot, ok, err := app.accountCorpSnapshotFor(ctx, userID, src.id, esi.SnapCorpAssets)
			if err != nil {
				return pipelineStockSnapshot{}, err
			}
			if ok {
				payload = snapshot.Payload
				fetchedAt = snapshot.FetchedAt
			}
		} else if src.kind == "character" {
			ch, err := app.queries.GetCharacter(ctx, src.id)
			if err == nil && ch.UserID == userID && (ch.LinkState == "" || ch.LinkState == "ok") &&
				characterHasScope(ch, "esi-assets.read_assets.v1") {
				state, detail, _ := app.corpKindState(ctx, src.id, esi.SnapAssets)
				if state != fetchStateRoleMissing && !(state == fetchStateError && refusalDetail(detail)) {
					snapshot, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: src.id, Kind: esi.SnapAssets})
					if err == nil {
						payload = []byte(snapshot.Payload)
						fetchedAt = snapshot.FetchedAt
					}
				}
			}
		}
		var assets []esi.Asset
		if len(payload) == 0 || json.Unmarshal(payload, &assets) != nil || assets == nil {
			out.Complete = false
			out.Notes = append(out.Notes, fmt.Sprintf("%s %d asset access or snapshot unavailable", src.kind, src.id))
			continue
		}
		lots, err := pipelineHangarLots(src.id, src.kind == "corporation", assets, selected[src], tracked)
		if err != nil {
			out.Complete = false
			out.Notes = append(out.Notes, fmt.Sprintf("%s %d asset snapshot invalid", src.kind, src.id))
			continue
		}
		out.Lots = append(out.Lots, lots...)
		if out.Oldest.IsZero() || fetchedAt.Before(out.Oldest) {
			out.Oldest = fetchedAt
		}
	}
	return out, nil
}

// pipelineHangarLots resolves nested inventory to explicitly selected
// physical hangars. It rejects malformed or cyclic snapshots rather than
// presenting a partial projection as complete.
func pipelineHangarLots(ownerID int64, corporate bool, items []esi.Asset, selected map[pipelineHangarKey]bool, tracked map[int64]bool) ([]pipelineStockLot, error) {
	if ownerID <= 0 || items == nil {
		return nil, fmt.Errorf("invalid asset source")
	}
	byID := make(map[int64]esi.Asset, len(items))
	for _, item := range items {
		if item.ItemID <= 0 || item.TypeID <= 0 || item.Quantity <= 0 || byID[item.ItemID].ItemID != 0 {
			return nil, fmt.Errorf("invalid or duplicate asset")
		}
		byID[item.ItemID] = item
	}
	// Validate each chain even when it belongs to an unselected hangar.
	// This makes the completeness signal conservative.
	state := make(map[int64]uint8, len(items))
	depths := make(map[int64]int, len(items))
	var walk func(esi.Asset, int) (int, error)
	walk = func(item esi.Asset, levels int) (int, error) {
		if levels > assetNestMax {
			return 0, fmt.Errorf("asset containment exceeds supported depth")
		}
		if state[item.ItemID] == 1 {
			return 0, fmt.Errorf("invalid asset containment")
		}
		if state[item.ItemID] == 2 {
			return depths[item.ItemID], nil
		}
		state[item.ItemID] = 1
		depth := 1
		if parent, ok := byID[item.LocationID]; ok {
			n, err := walk(parent, levels+1)
			if err != nil {
				return 0, err
			}
			depth += n
		}
		if depth > assetNestMax {
			return 0, fmt.Errorf("asset containment exceeds supported depth")
		}
		state[item.ItemID], depths[item.ItemID] = 2, depth
		return depth, nil
	}
	for _, item := range items {
		if _, err := walk(item, 1); err != nil {
			return nil, err
		}
	}
	var corpPlaces map[int64]corpAssetPlace
	if corporate {
		corpPlaces = corpAssetPlaces(items)
	}
	var out []pipelineStockLot
	for _, item := range items {
		if !tracked[item.TypeID] || item.IsBlueprintCopy || (corporate && corpAssetOffice(item)) {
			continue
		}
		var key pipelineHangarKey
		if corporate {
			place, ok := corpPlaces[item.ItemID]
			if !ok {
				continue
			}
			division, err := strconv.ParseInt(place.Division, 10, 32)
			if err != nil || division < 1 || division > 7 {
				continue
			}
			key = pipelineHangarKey{LocationID: place.LocationID, Division: int32(division)}
		} else {
			root := item
			for {
				parent, ok := byID[root.LocationID]
				if !ok {
					break
				}
				root = parent
			}
			if root.LocationFlag != "Hangar" || !stockSite(root.LocationID, root.LocationType) {
				continue
			}
			key = pipelineHangarKey{LocationID: root.LocationID}
		}
		if selected[key] {
			out = append(out, pipelineStockLot{
				OwnerID: ownerID, Corporate: corporate, ItemID: item.ItemID, Division: key.Division,
				Lot: pipeline.Lot{TypeID: item.TypeID, LocationID: key.LocationID, Kind: pipeline.Hangar, Quantity: item.Quantity},
			})
		}
	}
	return out, nil
}
