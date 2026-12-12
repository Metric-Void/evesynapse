package app

import "evesynapse/internal/esi"

// corpAssetSettings holds an account's private accounting choices for a
// corporation. All overrides are separate from the individual selections.
type corpAssetSettings struct {
	Enabled      bool                      `json:"-"`
	Wallets      map[int64]bool            `json:"wallets,omitempty"`
	AllLocations map[int64]bool            `json:"all_locations,omitempty"`
	AllDivisions map[string]bool           `json:"all_divisions,omitempty"`
	Cells        map[int64]map[string]bool `json:"cells,omitempty"`
}

func (s corpAssetSettings) includesWallet(division int64) bool {
	return s.Enabled && division >= 1 && division <= walletDivisionCount && s.Wallets[division]
}

func (s corpAssetSettings) includesHangar(place corpAssetPlace) bool {
	if !s.Enabled || place.LocationID <= 0 || !validCorpAssetDivision(place.Division) {
		return false
	}
	return s.AllLocations[place.LocationID] || s.AllDivisions[place.Division] || s.Cells[place.LocationID][place.Division]
}

func validCorpAssetDivision(division string) bool {
	switch division {
	case "1", "2", "3", "4", "5", "6", "7", "projects", "delivery":
		return true
	default:
		return false
	}
}

// corpAssetPlace is the physical hangar containing a corporation asset.
// Division is a stable key, independent of the corporation's display names.
type corpAssetPlace struct {
	LocationID   int64
	LocationType string
	Division     string
}

// corpAssetPlaces resolves the physical location and corporate division of
// each inventory stack. Offices are boundaries, not inventory; descendants
// inherit the hangar of their outermost container or ship.
func corpAssetPlaces(items []esi.Asset) map[int64]corpAssetPlace {
	byID := make(map[int64]esi.Asset, len(items))
	for _, item := range items {
		byID[item.ItemID] = item
	}
	resolved := make(map[int64]corpAssetPlace, len(items))
	visiting := make(map[int64]bool)
	var resolve func(esi.Asset, int) (corpAssetPlace, bool)
	resolve = func(item esi.Asset, depth int) (corpAssetPlace, bool) {
		if depth >= assetNestMax || visiting[item.ItemID] || corpAssetOffice(item) {
			return corpAssetPlace{}, false
		}
		visiting[item.ItemID] = true
		defer delete(visiting, item.ItemID)

		locID, locType, flag := item.LocationID, item.LocationType, item.LocationFlag
		if locID <= 0 || locID == item.ItemID {
			return corpAssetPlace{}, false
		}
		if parent, ok := byID[locID]; ok {
			if !corpAssetOffice(parent) {
				return resolve(parent, depth+1)
			}
			locID, locType = parent.LocationID, parent.LocationType
		}
		// Office locations often arrive as location_type "item". Only
		// recognize known EVE station/structure ID ranges in that case.
		if locType == "item" {
			switch {
			case locID >= 60_000_000 && locID < 70_000_000:
				locType = "station"
			case isStructureID(locID):
				locType = "structure"
			}
		}
		if locID <= 0 || (locType != "station" && locType != "structure") {
			return corpAssetPlace{}, false
		}
		division, _ := corpAssetDivision(flag, nil)
		if !validCorpAssetDivision(division) {
			return corpAssetPlace{}, false
		}
		p := corpAssetPlace{LocationID: locID, LocationType: locType, Division: division}
		return p, true
	}
	for _, item := range items {
		if p, ok := resolve(item, 0); ok {
			resolved[item.ItemID] = p
		}
	}
	return resolved
}
