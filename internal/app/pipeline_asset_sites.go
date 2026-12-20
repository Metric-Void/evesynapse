package app

import (
	"context"
	"encoding/json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// pipelineSiteVerifier confirms orphan location_type=item roots against
// stored station/structure data. It never trusts an item-looking location ID
// from a numeric range alone. Unknown IDs and lookup failures fail closed.
func (app *Application) pipelineSiteVerifier(ctx context.Context, userID int64) pipelineSiteVerifier {
	knownStructures := map[int64]bool{}
	if userID > 0 && app.queries != nil {
		if rows, err := app.queries.ListSnapshotsForUser(ctx, db.ListSnapshotsForUserParams{
			UserID: userID, Kinds: []string{esi.SnapCorpStructures},
		}); err == nil {
			for _, row := range rows {
				var structures esi.CorpStructures
				if json.Unmarshal([]byte(row.Payload), &structures) != nil {
					continue
				}
				for _, structure := range structures {
					if structure.StructureID > 0 {
						knownStructures[structure.StructureID] = true
					}
				}
			}
		}
	}
	type verifiedSite struct {
		kind string
		ok   bool
	}
	cache := map[int64]verifiedSite{}
	return func(locationID int64) (string, bool) {
		if result, ok := cache[locationID]; ok {
			return result.kind, result.ok
		}
		kind, ok := app.pipelineVerifySite(ctx, locationID, knownStructures)
		cache[locationID] = verifiedSite{kind: kind, ok: ok}
		return kind, ok
	}
}

func (app *Application) pipelineVerifySite(ctx context.Context, locationID int64, knownStructures map[int64]bool) (string, bool) {
	if locationID <= 0 || app == nil {
		return "", false
	}
	if locationID >= 60_000_000 && locationID < 70_000_000 {
		if app.queries != nil {
			if _, err := app.queries.GetSDEStation(ctx, locationID); err == nil {
				return "station", true
			}
		}
		if name, ok := app.CachedPlaceName(ctx, locationID); ok && name != "" {
			return "station", true
		}
		return "", false
	}
	if isStructureID(locationID) {
		if knownStructures[locationID] {
			return "structure", true
		}
		if app.esi != nil {
			if name, ok := app.esi.CachedStructureName(ctx, locationID); ok && name != "" {
				return "structure", true
			}
		}
		if name, ok := app.CachedPlaceName(ctx, locationID); ok && name != "" {
			return "structure", true
		}
		if app.queries != nil {
			if _, err := app.queries.GetStructureContext(ctx, locationID); err == nil {
				return "structure", true
			}
		}
		if app.pool != nil {
			var known bool
			err := app.pool.QueryRow(ctx, `SELECT
				EXISTS(SELECT 1 FROM structure_context WHERE structure_id=$1) OR
				EXISTS(SELECT 1 FROM structure_names WHERE structure_id=$1 AND state=$2 AND name <> '') OR
				EXISTS(SELECT 1 FROM public_structures WHERE structure_id=$1)`,
				locationID, esi.StructureResolved).Scan(&known)
			if err == nil && known {
				return "structure", true
			}
		}
		return "", false
	}
	return "", false
}
