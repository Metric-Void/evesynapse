package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"evesynapse/internal/esi"
)

type observedStructureLocation struct {
	StructureID int64
	Name        string
	SystemID    int64
	System      string
	HullID      int64
	Source      string
}

// observedStructureLocations lists ESI asset locations where the account's
// linked characters actually hold assets: NPC stations and player structures,
// including corporation asset locations from verified snapshots the account
// is currently authorized to read. Corporation-owned structures without
// assets are not listed. This is a read-only location mapping source and
// never exports rigs, services, taxes or bonuses.
func (app *Application) observedStructureLocations(ctx context.Context, userID int64) []observedStructureLocation {
	if userID <= 0 {
		return nil
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return nil
	}
	byID := map[int64]observedStructureLocation{}
	add := func(assets []esi.Asset, source string) {
		if assets == nil {
			return
		}
		itemIDs := make(map[int64]bool, len(assets))
		for _, a := range assets {
			if a.ItemID > 0 {
				itemIDs[a.ItemID] = true
			}
		}
		for _, a := range assets {
			if a.LocationID <= 0 || itemIDs[a.LocationID] || byID[a.LocationID].StructureID != 0 {
				continue
			}
			// Asset roots are station/structure locations or an ID outside
			// the item space. Skip solar-system/planet anchors.
			isLocation := a.LocationType == "station" || a.LocationType == "structure" ||
				a.LocationID >= 1_000_000_000_000 || (a.LocationID >= 60_000_000 && a.LocationID < 100_000_000)
			if !isLocation {
				continue
			}
			byID[a.LocationID] = observedStructureLocation{StructureID: a.LocationID, Source: source}
		}
	}
	for _, ch := range chars {
		if ch.LinkState != "" && ch.LinkState != "ok" {
			continue
		}
		var personal []esi.Asset
		if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapAssets, &personal) {
			add(personal, "ESI assets")
		}
	}
	// Corporation asset locations come from the account's verified
	// corporation snapshots: one per corporation, never a per-character
	// legacy payload. accountCorpSnapshotFor rechecks current membership,
	// granted scope, in-game role and the recorded access decision on every
	// read, so a refused, moved or stale corporation payload cannot keep
	// listing locations after access is lost.
	for _, corpID := range app.UserCorps(ctx, userID) {
		snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, corpID, esi.SnapCorpAssets)
		if err != nil || !ok {
			continue
		}
		var corp []esi.Asset
		if json.Unmarshal(snap.Payload, &corp) != nil {
			continue
		}
		add(corp, "Corporation assets")
	}
	for id, loc := range byID {
		if id >= 1_000_000_000_000 {
			if sc, err := app.queries.GetStructureContext(ctx, id); err == nil {
				loc.SystemID, loc.HullID = sc.SystemID, sc.TypeID
			}
			loc.Name = app.econLocationTitle(ctx, id)
		} else {
			var name string
			var systemID int64
			if err := app.pool.QueryRow(ctx, `SELECT name,system_id FROM sde_stations WHERE station_id=$1`, id).Scan(&name, &systemID); err == nil {
				loc.Name, loc.SystemID = name, systemID
			}
			if loc.Name == "" {
				loc.Name = app.econLocationTitle(ctx, id)
			}
		}
		if loc.SystemID > 0 {
			if sys, err := app.queries.GetSDESystem(ctx, loc.SystemID); err == nil {
				loc.System = sys.Name
			}
		}
		if loc.Name == "" {
			loc.Name = fmt.Sprintf("Location #%d", id)
		}
		byID[id] = loc
	}
	out := make([]observedStructureLocation, 0, len(byID))
	for _, loc := range byID {
		out = append(out, loc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].StructureID < out[j].StructureID
	})
	return out
}

func (app *Application) observedLocationMap(ctx context.Context, userID int64) ([]observedStructureLocation, map[int64]observedStructureLocation) {
	list := app.observedStructureLocations(ctx, userID)
	byID := make(map[int64]observedStructureLocation, len(list))
	for _, loc := range list {
		byID[loc.StructureID] = loc
	}
	return list, byID
}
