package app

import (
	"context"
	"encoding/json"
	"strings"

	"evesynapse/internal/esi"
)

// corpAssetInventory applies the account's choices before any names, counts,
// search or inspectors are built. Offices are physical roots, not items.
func (app *Application) corpAssetInventory(ctx context.Context, userID int64, owner assetOwner) (*assetCharData, bool) {
	settings, _, err := app.loadCorpAssetSettings(ctx, userID, owner.ID)
	if err != nil || !settings.Enabled {
		return nil, false
	}
	snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, owner.ID, esi.SnapCorpAssets)
	if err != nil || !ok {
		return nil, false
	}
	var all []esi.Asset
	if json.Unmarshal(snap.Payload, &all) != nil {
		return nil, false
	}
	var divisions esi.CorpDivisions
	if names, ok, _ := app.accountCorpSnapshotFor(ctx, userID, owner.ID, esi.SnapCorpDivisions); ok {
		_ = json.Unmarshal(names.Payload, &divisions)
	}
	byID := make(map[int64]esi.Asset, len(all))
	for _, item := range all {
		byID[item.ItemID] = item
	}
	places := corpAssetPlaces(all)
	var items []esi.Asset
	labels := make(map[int64]string)
	ticker := owner.Tags
	if ticker == "" {
		ticker = owner.Name
	}
	for _, item := range all {
		place, exists := places[item.ItemID]
		if !exists || !settings.includesHangar(place) {
			continue
		}
		if parent, exists := byID[item.LocationID]; exists && corpAssetOffice(parent) {
			item.LocationID, item.LocationType = place.LocationID, place.LocationType
		} else if item.LocationID == place.LocationID {
			// Corporate structure roots can be reported as "item" even
			// when their physical location is the structure itself.
			item.LocationType = place.LocationType
		}
		title := place.Division
		switch place.Division {
		case "projects":
			title = "Projects"
		case "delivery":
			title = "Delivery"
		default:
			title = "Division " + place.Division
			for _, division := range divisions.Hangar {
				if division.Division == int64(place.Division[0]-'0') && strings.TrimSpace(division.Name) != "" {
					title = division.Name
					break
				}
			}
		}
		items = append(items, item)
		labels[item.ItemID] = ticker + " · " + title
	}
	return &assetCharData{items: items, ix: app.newAssetIndex(ctx, items), owner: &owner, labels: labels}, true
}
