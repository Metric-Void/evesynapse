package app

import (
	"context"
	"time"

	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

// A region's sweep rewrites only the types whose orders changed, but it
// reads and verifies the whole book every time (schema 198): a row it
// left alone is as fresh as the sweep, not as old as its own last write
// (Nate 2026-12-03: unchanged is not stale). Every freshness decision on
// our own price rows (the fallback order, the outside aggregate's right to
// replace a row) reads the later of the two. A row only goes stale when its
// region's sweep does, and the sweep drops the rows of types that left the
// book, so a verified stamp never vouches for a type no longer listed.

// verifiedTimes is, per region, when its sweep last verified the book.
type verifiedTimes map[int64]time.Time

// regionVerifiedTimes returns the last verified sweep of each region, from
// the resident stamps, reading market_region_sweeps once for any region not
// yet known (an absent region reads zero and is remembered as such).
func (app *Application) regionVerifiedTimes(ctx context.Context, regions ...int64) verifiedTimes {
	out := make(verifiedTimes, len(regions))
	var missing []int64
	for _, id := range regions {
		if v, ok := app.regionVerified.Load(id); ok {
			out[id] = v.(time.Time)
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 || app.queries == nil {
		return out
	}
	rows, err := app.queries.StatsRegionSweepsByRegions(ctx, missing)
	if err != nil {
		logging.Errorf("pricing: region sweep stamps: %v", err)
		return out
	}
	found := make(map[int64]time.Time, len(rows))
	for _, r := range rows {
		found[r.RegionID] = r.SweptAt.UTC()
	}
	for _, id := range missing {
		at := found[id]
		app.regionVerified.Store(id, at)
		out[id] = at
	}
	return out
}

// noteRegionVerified records a committed sweep of regionID at at.
func (app *Application) noteRegionVerified(regionID int64, at time.Time) {
	app.regionVerified.Store(regionID, at.UTC())
}

// lift returns p with an own row's freshness raised to its region's last
// verified sweep. Other sources keep their own stamps.
func (vt verifiedTimes) lift(p pricing.ItemPrice) pricing.ItemPrice {
	if p.Source != pricing.SourceRegionMicrostructure && p.Source != pricing.SourceHubMicrostructure {
		return p
	}
	if at := vt[int64(p.RegionID)]; at.After(p.UpdatedAt) {
		p.UpdatedAt = at
	}
	return p
}

// ownStaleCutoff is the time before which a row of regionID's own book
// counts as stale for the outside aggregate: none while the region's sweep
// is within pricing.OwnFreshWindow (the zero time: nothing is older), the
// usual cutoff on the row's own stamp once the sweep itself has stalled.
func (app *Application) ownStaleCutoff(ctx context.Context, regionID int64, now time.Time) time.Time {
	cutoff := now.Add(-pricing.OwnFreshWindow)
	if at := app.regionVerifiedTimes(ctx, regionID)[regionID]; !at.Before(cutoff) {
		return time.Time{}
	}
	return cutoff
}
