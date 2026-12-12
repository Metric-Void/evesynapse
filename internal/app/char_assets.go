package app

import (
	"context"
	"fmt"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
)

// assetCharLink is one entry of the Assets page character switcher.
type assetCharLink = module.CharLink

// assetLocationTitle turns a (location_id, location_type) pair into a
// display title. Stations and systems come from the local caches; a
// player structure shows its worker-resolved name, else "Structure
// #<id>" unless extraTitles names it; an item inside another owned item
// is labelled with the parent's type name.
//
// ESI can label a physical station or structure as "item"; the worker's
// existing per-location folds retain that type, so classify by location ID
// at read time rather than requiring every old fold to be rebuilt.
func assetPlaceKind(locID int64, locType string) string {
	if locType == "item" || locType == "other" || locType == "" {
		switch {
		case isStructureID(locID):
			return "structure"
		case locID >= 60_000_000 && locID < 70_000_000:
			return "station"
		}
	}
	return locType
}

func (app *Application) assetLocationTitle(ctx context.Context, locID int64, locType string, itemType map[int64]int64, nameOf func(int64) string, extraTitles map[int64]string) string {
	if title, ok := extraTitles[locID]; ok {
		return title
	}
	// An identified owned parent takes precedence over the numeric ID
	// heuristic: EVE item IDs can also lie in the structure range.
	if locType != "station" && locType != "solar_system" && locType != "structure" {
		if parentType, ok := itemType[locID]; ok {
			return "Inside: " + nameOf(parentType)
		}
	}
	locType = assetPlaceKind(locID, locType)
	switch locType {
	case "station":
		if name, ok := app.esi.CachedPlaceName(ctx, locID); ok {
			return name
		}
		app.notePageWantFromContext(ctx, pageWantPlace, locID)
		return fmt.Sprintf("Station #%d", locID)
	case "solar_system":
		if name, ok := app.esi.CachedPlaceName(ctx, locID); ok {
			return name
		}
		app.notePageWantFromContext(ctx, pageWantPlace, locID)
		return fmt.Sprintf("System #%d", locID)
	case "structure":
		if name, ok := app.esi.CachedPlaceName(ctx, locID); ok && name != "" {
			return name
		}
		if name := app.resolvedStructureTitle(ctx, locID); name != "" {
			return name
		}
		app.noteStructureIDs(ctx, locID)
		app.notePageWantFromContext(ctx, pageWantStructure, locID)
		return fmt.Sprintf("Structure #%d", locID)
	default: // "other", "item", anything unexpected
		return "In space / other"
	}
}

// assetNote labels the special stack states worth a glance:
// blueprint copies.
func assetNote(it esi.Asset) string {
	if it.IsBlueprintCopy {
		return "BPC"
	}
	return ""
}
