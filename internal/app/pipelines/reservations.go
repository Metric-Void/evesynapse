package pipelines

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

// A saved plan consumes a private copy of the same post-queue stock as
// every other saved plan. Cache only that immutable starting point. Live
// market data, progress marks and selected-plan details are still read.
func (p page) projectPage(ctx context.Context, tx pgx.Tx, userID int64, v *view) (pipeline.QueuePageProjection, error) {
	if p.reservations != nil && v.Selected.ID != 0 && len(v.Jobs) > 1 && (!v.Selected.Saved || len(v.supply) <= 120000) {
		key, err := reservationKey(ctx, tx, userID, v)
		if err != nil {
			return pipeline.QueuePageProjection{}, err
		}
		if key != "" {
			hit, _ := p.reservations.Get(key)
			ctx = pipeline.WithSavedPlanPool(ctx, hit, func(pool *pipeline.SavedPlanPool) {
				p.reservations.Put(key, pool)
			})
		}
	}
	return p.store.ProjectQueuePage(ctx, tx, userID, v.Jobs, v.supply, v.Selected.ID)
}

// Job choices and overrides advance the queue revision. Facility edits,
// global reaction settings, reprocessing and SDE imports can change route
// selection or quantities independently, so include them explicitly. Hash
// the authorized lots *after* source filtering, including all provenance.
func reservationKey(ctx context.Context, tx pgx.Tx, userID int64, v *view) (string, error) {
	var stamp, settings string
	err := tx.QueryRow(ctx, `WITH f AS (SELECT * FROM user_industry_facilities WHERE user_id=$1)
	SELECT COALESCE((SELECT value FROM sde_meta WHERE key='imported_at'),''),
	jsonb_build_array(
		(SELECT jsonb_agg(f ORDER BY id) FROM f),
		(SELECT jsonb_agg(s ORDER BY facility_id,slot) FROM industry_facility_services s WHERE facility_id IN (SELECT id FROM f)),
		(SELECT jsonb_agg(r ORDER BY facility_id,slot) FROM industry_facility_rigs r WHERE facility_id IN (SELECT id FROM f)),
		(SELECT jsonb_agg(a ORDER BY product_type_id) FROM pipeline_reaction_routes a WHERE user_id=$1),
		(SELECT to_jsonb(b) FROM pipeline_reprocessing_settings b WHERE user_id=$1)
	)::text`, userID).Scan(&stamp, &settings)
	if err != nil || stamp == "" {
		return "", err
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, item := range []any{userID, v.Revision, stamp, settings, v.Jobs, v.Selected.Saved} {
		if enc.Encode(item) != nil {
			return "", nil
		}
	}
	// Queued selections reuse only the sidebar's gross step lines.
	// The selected job and earlier reservations still use fresh supply.
	if !v.Selected.Saved {
		return string(h.Sum(nil)), nil
	}
	sources := 0
	for i := range v.supply {
		lot := &v.supply[i]
		sources += len(lot.SourceLots) + len(lot.SourceJobs) + len(lot.Evidence)
		if sources > 120000 || enc.Encode(lot) != nil {
			return "", nil
		}
	}
	return string(h.Sum(nil)), nil
}
