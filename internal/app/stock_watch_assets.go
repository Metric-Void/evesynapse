package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func (app *Application) StockInventory(ctx context.Context, userID int64, corporate bool, ownerID int64, tracked map[int64]bool) (module.StockInventory, error) {
	var inv module.StockInventory
	var payload []byte
	if corporate {
		snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, ownerID, esi.SnapCorpAssets)
		if err != nil || !ok {
			inv.Unavailable = "No verified corporation assets. Check access and sync."
			return inv, err
		}
		payload, inv.FetchedAt = snap.Payload, snap.FetchedAt
		var divisions esi.CorpDivisions
		if names, ok, _ := app.accountCorpSnapshotFor(ctx, userID, ownerID, esi.SnapCorpDivisions); ok {
			_ = json.Unmarshal(names.Payload, &divisions)
		}
		for n := 1; n <= 7; n++ {
			_, inv.Divisions[n] = corpAssetDivision("CorpSAG"+strconv.Itoa(n), divisions.Hangar)
		}
	} else {
		ch, err := app.queries.GetCharacter(ctx, ownerID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return inv, err
		}
		if ch.UserID != userID || (ch.LinkState != "" && ch.LinkState != "ok") || !characterHasScope(ch, "esi-assets.read_assets.v1") {
			inv.Unavailable = "Relink this pilot with asset access."
			return inv, nil
		}
		snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ownerID, Kind: esi.SnapAssets})
		if errors.Is(err, pgx.ErrNoRows) {
			inv.Unavailable = "Waiting for the first asset sync."
			return inv, nil
		}
		if err != nil {
			return inv, err
		}
		payload, inv.FetchedAt = []byte(snap.Payload), snap.FetchedAt
	}
	var items []esi.Asset
	if json.Unmarshal(payload, &items) != nil || items == nil || !directStock(&inv, items, corporate, tracked) {
		return module.StockInventory{Unavailable: "Invalid asset snapshot. Waiting for sync."}, nil
	}
	return inv, nil
}

func stockSite(id int64, kind string) bool {
	return id > 0 && (kind == "station" || kind == "structure" ||
		(kind == "item" && ((id >= 60_000_000 && id < 70_000_000) || isStructureID(id))))
}

// Resolve only immediate office parents. A Hangar flag can also appear
// inside asset safety, and an inventory item ID can look like a structure.
func directStock(inv *module.StockInventory, items []esi.Asset, corporate bool, tracked map[int64]bool) bool {
	parents := make(map[int64]*esi.Asset, len(items))
	for i := range items {
		it := &items[i]
		if it.ItemID <= 0 || it.TypeID <= 0 || parents[it.ItemID] != nil {
			return false
		}
		parents[it.ItemID] = it
	}
	inv.Locations = make(map[int64]bool)
	inv.Units = make(map[module.StockHangar]map[int64]int64)
	for _, it := range items {
		loc, kind := it.LocationID, it.LocationType
		var division int32
		if corporate {
			if corpAssetOffice(it) {
				if parents[loc] == nil && stockSite(loc, kind) {
					inv.Locations[loc] = true
				}
				continue
			}
			key, _ := corpAssetDivision(it.LocationFlag, nil)
			if len(key) != 1 {
				continue
			}
			division = int32(key[0] - '0')
			if parent := parents[loc]; parent != nil && corpAssetOffice(*parent) {
				loc, kind = parent.LocationID, parent.LocationType
			}
		} else if it.LocationFlag != "Hangar" {
			continue
		}
		if parents[loc] != nil || !stockSite(loc, kind) {
			continue
		}
		inv.Locations[loc] = true
		if !tracked[it.TypeID] || it.Quantity <= 0 {
			continue
		}
		key := module.StockHangar{LocationID: loc, Division: division}
		if inv.Units[key] == nil {
			inv.Units[key] = make(map[int64]int64)
		}
		if inv.Units[key][it.TypeID] > math.MaxInt64-it.Quantity {
			return false
		}
		inv.Units[key][it.TypeID] += it.Quantity
	}
	return true
}
