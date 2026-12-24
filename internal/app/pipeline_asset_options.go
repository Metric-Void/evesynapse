package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
)

// PipelineAssetOptions lists the selectable asset branches for one owner from
// an authorized stored snapshot. It never fetches ESI and reports missing
// grants or snapshots through Ready/Notice rather than partial branches.
func (app *Application) PipelineAssetOptions(ctx context.Context, userID int64, corporate bool, ownerID int64) (module.PipelineAssetOptions, error) {
	snap, notice, ok, err := app.pipelineOwnerAssetSnapshot(ctx, userID, corporate, ownerID)
	if err != nil {
		return module.PipelineAssetOptions{}, err
	}
	if !ok {
		return module.PipelineAssetOptions{Notice: notice}, nil
	}
	items, fetchedAt := snap.Items, snap.FetchedAt
	kind := "character"
	if corporate {
		kind = "corporation"
	}
	hangars, err := app.pipelineHangarKeysFor(ctx, userID, kind, ownerID)
	if err != nil {
		return module.PipelineAssetOptions{}, err
	}
	rows, err := app.pipelineAssetBranchRows(ctx, userID)
	if err != nil {
		return module.PipelineAssetOptions{}, err
	}
	rules := pipelineAssetRules{Hangars: hangars, Overrides: make(map[int64]map[int64]bool)}
	if !corporate {
		for _, row := range rows {
			if row.Kind != "character" || row.OwnerID != ownerID {
				continue
			}
			if rules.Overrides[row.LocationID] == nil {
				rules.Overrides[row.LocationID] = make(map[int64]bool)
			}
			rules.Overrides[row.LocationID][row.BranchID] = row.Included
		}
	}
	meta, err := app.pipelineAssetMeta(ctx, items)
	if err != nil {
		return module.PipelineAssetOptions{FetchedAt: fetchedAt, Notice: "Asset type classification is unavailable. Waiting for SDE data."}, nil
	}
	// Options expose all branches and their quantities; an empty non-nil
	// tracked filter avoids building unused selected lots.
	verify := app.pipelineSiteVerifier(ctx, userID)
	resolved, err := pipelineResolveCachedAssets(ownerID, corporate, snap, meta, rules, map[int64]bool{}, verify, true)
	if err != nil {
		return module.PipelineAssetOptions{FetchedAt: fetchedAt, Notice: "Invalid asset snapshot. Waiting for sync."}, nil
	}

	var containerIDs, typeIDs []int64
	for _, branch := range resolved.Branches {
		if branch.BranchID != 0 && branch.Container.ItemID != 0 {
			containerIDs = append(containerIDs, branch.Container.ItemID)
			typeIDs = append(typeIDs, branch.Container.TypeID)
		}
	}
	givenNames := map[int64]string{}
	if len(containerIDs) > 0 {
		if names, err := app.queries.ListItemNamesByIDs(ctx, containerIDs); err == nil {
			for _, name := range names {
				if name.Name != "" {
					givenNames[name.ItemID] = name.Name
				}
			}
		}
	}
	typeNames := app.CachedTypeNames(ctx, typeIDs)
	var divisions esi.CorpDivisions
	if corporate {
		if snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, ownerID, esi.SnapCorpDivisions); err == nil && ok {
			_ = json.Unmarshal(snap.Payload, &divisions)
		}
	}
	locationNames := make(map[int64]string)
	out := module.PipelineAssetOptions{
		Ready: true, FetchedAt: fetchedAt, Unresolved: resolved.Unresolved,
		Branches: make([]module.PipelineAssetBranch, 0, len(resolved.Branches)),
	}
	for _, branch := range resolved.Branches {
		locationName, ok := locationNames[branch.LocationID]
		if !ok {
			locationName = app.pipelineAssetLocationName(ctx, branch.LocationID, branch.LocationType)
			locationNames[branch.LocationID] = locationName
		}
		name := "Hangar"
		if corporate {
			_, name = corpAssetDivision("CorpSAG"+strconv.Itoa(int(branch.Division)), divisions.Hangar)
		} else if branch.BranchID != 0 {
			container := branch.Container
			name = givenNames[container.ItemID]
			if name == "" {
				name = typeNames[container.TypeID]
			}
			if name == "" {
				name = fmt.Sprintf("Container #%d", container.ItemID)
			}
		}
		out.Branches = append(out.Branches, module.PipelineAssetBranch{
			LocationID: branch.LocationID, LocationName: locationName,
			Division: branch.Division, BranchID: branch.BranchID, ParentID: branch.ParentID,
			Name: name, Quantity: branch.Quantity,
		})
	}
	return out, nil
}

func (app *Application) pipelineAssetLocationName(ctx context.Context, locationID int64, locationType string) string {
	if locationID <= 0 {
		return "Unknown location"
	}
	if name, ok := app.CachedPlaceName(ctx, locationID); ok && name != "" {
		return name
	}
	if locationType == "structure" || isStructureID(locationID) {
		if name := app.resolvedStructureTitle(ctx, locationID); name != "" {
			return name
		}
	}
	return fmt.Sprintf("Location #%d", locationID)
}
