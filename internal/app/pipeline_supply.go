package app

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const (
	pipelineStockStaleAfter = time.Hour
	pipelineJobStaleAfter   = 5 * time.Minute
)

// pipelineVerifiedSupply is the reusable filtered and converted selected input
// pool. Stock and incoming lots remain distinct by SupplyKind. No queue
// allocation is performed here.
type pipelineVerifiedSupply struct {
	Stock      pipelineStockSnapshot
	Jobs       pipelineJobSnapshot
	Conversion pipeline.SupplyConversionResult
	Lots       []pipeline.SupplyLot
	Complete   bool
	Notes      []string
}

type pipelineSupplyOwner struct {
	Corporate bool
	OwnerID   int64
}

func pipelineSupplyOwnerLabel(owner pipelineSupplyOwner) (string, int64) {
	if owner.Corporate {
		return "corporation", owner.OwnerID
	}
	return "character", owner.OwnerID
}

func pipelineProductionActivity(activityID int64) bool {
	return activityID == 1 || activityID == 9 || activityID == 11
}

func pipelineTerminalJobStatus(status string) bool {
	return status == "delivered" || status == "cancelled" || status == "reverted"
}

func pipelineRelevantProductionJob(job pipelineSelectedJob) bool {
	if !pipelineProductionActivity(job.ActivityID) || pipelineTerminalJobStatus(job.Status) {
		return false
	}
	return job.Status == "active" || job.Status == "ready" || job.Status == "paused"
}

func pipelineStaleAssetOwners(stock pipelineStockSnapshot, now time.Time) []pipelineSupplyOwner {
	stale := map[pipelineSupplyOwner]bool{}
	for key, at := range stock.AssetTimes {
		if at.IsZero() || now.Sub(at) <= pipelineStockStaleAfter {
			continue
		}
		stale[pipelineSupplyOwner{Corporate: key.Corporate, OwnerID: key.OwnerID}] = true
	}
	out := make([]pipelineSupplyOwner, 0, len(stale))
	for owner := range stale {
		out = append(out, owner)
	}
	sort.Slice(out, func(i, j int) bool {
		ki, _ := pipelineSupplyOwnerLabel(out[i])
		kj, _ := pipelineSupplyOwnerLabel(out[j])
		if ki != kj {
			return ki < kj
		}
		return out[i].OwnerID < out[j].OwnerID
	})
	return out
}

func pipelineStaleJobOwners(jobs pipelineJobSnapshot, now time.Time) []pipelineSupplyOwner {
	stale := map[pipelineSupplyOwner]bool{}
	for _, job := range jobs.Jobs {
		if !pipelineRelevantProductionJob(job) {
			continue
		}
		if job.FetchedAt.IsZero() || now.Sub(job.FetchedAt) <= pipelineJobStaleAfter {
			continue
		}
		stale[pipelineSupplyOwner{Corporate: job.SnapshotCorporate, OwnerID: job.OwnerID}] = true
	}
	out := make([]pipelineSupplyOwner, 0, len(stale))
	for owner := range stale {
		out = append(out, owner)
	}
	sort.Slice(out, func(i, j int) bool {
		ki, _ := pipelineSupplyOwnerLabel(out[i])
		kj, _ := pipelineSupplyOwnerLabel(out[j])
		if ki != kj {
			return ki < kj
		}
		return out[i].OwnerID < out[j].OwnerID
	})
	return out
}

// pipelineJobAssetTime returns the newest selected asset snapshot timestamp
// for the job's exact owner/kind and output site. AssetTimes carries one
// timestamp per selected authorized owner/site/division key, so a same-site
// snapshot belonging to another owner or the other owner kind cannot match.
func pipelineJobAssetTime(stock pipelineStockSnapshot, job pipelineSelectedJob, locationID int64) (time.Time, bool) {
	var newest time.Time
	found := false
	for key, at := range stock.AssetTimes {
		if at.IsZero() || key.OwnerID != job.OwnerID || key.Corporate != job.SnapshotCorporate ||
			key.LocationID != locationID {
			continue
		}
		if job.SnapshotCorporate {
			if key.Division <= 0 {
				continue
			}
		} else if key.Division != 0 {
			continue
		}
		if !found || at.After(newest) {
			newest = at
			found = true
		}
	}
	return newest, found
}

func pipelineJobDeliveredAt(job pipelineSelectedJob) time.Time {
	deliveredAt := job.FetchedAt
	if completed, err := time.Parse(time.RFC3339Nano, job.CompletedDate); err == nil {
		deliveredAt = completed
	}
	return deliveredAt
}

// pipelineJobAssetWindow returns the oldest and newest selected asset snapshot
// timestamps for the job's exact owner and owner kind.
func pipelineJobAssetWindow(stock pipelineStockSnapshot, job pipelineSelectedJob) (oldest, newest time.Time, ok bool) {
	for key, at := range stock.AssetTimes {
		if at.IsZero() || key.OwnerID != job.OwnerID || key.Corporate != job.SnapshotCorporate {
			continue
		}
		if !ok || at.Before(oldest) {
			oldest = at
		}
		if !ok || at.After(newest) {
			newest = at
		}
		ok = true
	}
	return oldest, newest, ok
}

// pipelineDeliveryMayBeHidden reports whether a delivered job was observed
// after the selected asset snapshot for its output location, so the delivered
// items may not be visible in assets yet. The clock is never used as delivery
// evidence.
func pipelineDeliveryMayBeHidden(stock pipelineStockSnapshot, job pipelineSelectedJob, locationID int64) bool {
	if job.Status != "delivered" {
		return false
	}
	assetAt, ok := pipelineJobAssetTime(stock, job, locationID)
	if !ok {
		return false
	}
	return assetAt.Before(pipelineJobDeliveredAt(job))
}

func (app *Application) pipelineMarkCharacterPriority(characterID int64) {
	app.priorityMu.Lock()
	if app.priorityChars == nil {
		app.priorityChars = make(map[int64]bool)
	}
	app.priorityChars[characterID] = true
	app.priorityMu.Unlock()
}

// requestPipelineWorkerRefresh asks the existing worker freshness path to
// refresh the source behind an uncertain delivery gap. It queues
// priority/freshness hints only and never calls ESI itself.
func (app *Application) requestPipelineWorkerRefresh(ctx context.Context, userID int64, job pipelineSelectedJob, kind string) {
	now := time.Now().UTC()
	if job.SnapshotCorporate {
		characters, err := app.queries.ListCharactersByUser(ctx, userID)
		if err != nil {
			return
		}
		for _, ch := range characters {
			mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
			if err != nil || mapping.CorporationID != job.OwnerID {
				continue
			}
			app.pipelineMarkCharacterPriority(ch.CharacterID)
			app.activity.boost(ch.CharacterID, kind, now)
		}
		return
	}
	app.pipelineMarkCharacterPriority(job.OwnerID)
	app.activity.boost(job.OwnerID, kind, now)
}

func pipelineSupplyTypeIDs(stock []pipeline.StockLot, incoming []pipeline.ProductionLot) []int64 {
	set := make(map[int64]bool, len(stock)+len(incoming))
	for _, lot := range stock {
		if lot.TypeID > 0 {
			set[lot.TypeID] = true
		}
	}
	for _, lot := range incoming {
		if lot.Lot.TypeID > 0 {
			set[lot.Lot.TypeID] = true
		}
	}
	ids := make([]int64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func pipelineAddUnits(total, quantity int64) (int64, error) {
	if quantity < 0 {
		return 0, fmt.Errorf("invalid supply quantity")
	}
	if quantity > math.MaxInt64-total {
		return 0, fmt.Errorf("pipeline supply quantity overflow")
	}
	return total + quantity, nil
}

// pipelineDeliveredJobSites resolves physical sites for delivered production
// jobs eligible for the delivery-gap check in one shared metadata sweep. It
// keeps the same user-independent stored-SDE scope as the single-job resolver
// and performs no remote structure lookups. Jobs without a resolved site are
// omitted so callers fall back to their OutputLocationID.
func (app *Application) pipelineDeliveredJobSites(ctx context.Context, stock pipelineStockSnapshot, jobs []pipelineSelectedJob) map[int]int64 {
	candidates := map[int64]bool{}
	var eligible []int
	for i, job := range jobs {
		if job.Status != "delivered" || !pipelineProductionActivity(job.ActivityID) {
			continue
		}
		oldestAsset, _, hasOwnerAssets := pipelineJobAssetWindow(stock, job)
		if !hasOwnerAssets || pipelineJobDeliveredAt(job).Before(oldestAsset) {
			continue
		}
		eligible = append(eligible, i)
		for _, id := range []int64{job.LocationID, job.OutputLocationID, job.FacilityID, job.StationID} {
			if id > 0 {
				candidates[id] = true
			}
		}
	}
	out := make(map[int]int64, len(eligible))
	if len(eligible) == 0 {
		return out
	}
	meta := &pipelineSiteMetadata{stations: map[int64]bool{}, structures: map[int64]bool{}}
	if err := app.pipelineLoadSiteMetadata(ctx, 0, nil, candidates, meta); err != nil {
		return out
	}
	for _, i := range eligible {
		job := jobs[i]
		ownerKind := "character"
		if job.SnapshotCorporate {
			ownerKind = "corporation"
		}
		if site, ok := pipelineResolveJobSite(ownerKind, job.IndustryJob, nil, meta); ok {
			out[i] = site
		}
	}
	return out
}

// pipelineConvertedSupply builds one reusable, filtered and converted selected
// supply pool for an account: authorized physical hangars and selected
// unfinished production jobs (active, ready or paused), stale-source notes
// and one non-recursive conversion pass. Selected asset and
// job snapshots are read independently; job status changes, not relative
// snapshot times, decide incoming eligibility. Physical and incoming quantities
// remain distinct SupplyKinds. Later queue work can consume these lots
// directly; this method performs no queue allocation.
func (app *Application) pipelineConvertedSupply(ctx context.Context, userID int64) (pipelineVerifiedSupply, error) {
	if userID <= 0 {
		return pipelineVerifiedSupply{}, fmt.Errorf("invalid account")
	}
	requestAssets := newPipelineRequestAssets(userID)
	stock, err := app.pipelineSelectedStockWithAssets(ctx, userID, nil, requestAssets)
	if err != nil {
		return pipelineVerifiedSupply{}, err
	}
	jobs, err := app.pipelineSelectedJobsWithAssets(ctx, userID, requestAssets)
	if err != nil {
		return pipelineVerifiedSupply{}, err
	}
	out := pipelineVerifiedSupply{
		Stock: stock, Jobs: jobs,
		Complete: stock.Complete && jobs.Complete,
	}
	out.Notes = append(out.Notes, stock.Notes...)
	out.Notes = append(out.Notes, jobs.Notes...)
	now := time.Now().UTC()

	for _, owner := range pipelineStaleAssetOwners(stock, now) {
		kind, ownerID := pipelineSupplyOwnerLabel(owner)
		out.Complete = false
		out.Notes = append(out.Notes, fmt.Sprintf("%s %d asset snapshot is stale (older than 1 hour); last known stock counts shown", kind, ownerID))
	}
	for _, owner := range pipelineStaleJobOwners(jobs, now) {
		kind, ownerID := pipelineSupplyOwnerLabel(owner)
		out.Complete = false
		out.Notes = append(out.Notes, fmt.Sprintf("%s %d job snapshot is stale (older than 5 minutes); last known production counts shown", kind, ownerID))
	}

	jobByID := make(map[int64]pipelineSelectedJob, len(jobs.Jobs))
	for _, job := range jobs.Jobs {
		jobByID[job.JobID] = job
	}
	for _, id := range jobs.unavailable {
		job, ok := jobByID[id]
		if !ok || !pipelineProductionActivity(job.ActivityID) || pipelineTerminalJobStatus(job.Status) {
			continue // unrelated science or terminal history is not a production warning
		}
		out.Complete = false
		out.Notes = append(out.Notes, fmt.Sprintf("industry job %d production output is unavailable", id))
	}

	sites := app.pipelineDeliveredJobSites(ctx, stock, jobs.Jobs)
	refreshed := make(map[string]bool)
	for i, job := range jobs.Jobs {
		if job.Status != "delivered" || !pipelineProductionActivity(job.ActivityID) {
			continue // only selected production deliveries can have a delivery gap
		}
		ownerKind := "character"
		if job.SnapshotCorporate {
			ownerKind = "corporation"
		}
		oldestAsset, _, hasOwnerAssets := pipelineJobAssetWindow(stock, job)
		if !hasOwnerAssets || pipelineJobDeliveredAt(job).Before(oldestAsset) {
			continue // no selected asset comparison, or all asset data is newer than the delivery
		}
		// A delivered job's output may be an office item ID. Use the
		// batched, user-independent stored metadata resolution and keep
		// OutputLocationID as the fallback when no site resolves.
		locationID := job.OutputLocationID
		if site, ok := sites[i]; ok {
			locationID = site
		}
		if pipelineDeliveryMayBeHidden(stock, job, locationID) {
			out.Complete = false
			// Normal ESI asset delays are expected; keep the completeness
			// guard and worker refresh without generating a notice.
			assetKind := esi.SnapAssets
			if job.SnapshotCorporate {
				assetKind = esi.SnapCorpAssets
			}
			key := "assets:" + ownerKind + ":" + strconv.FormatInt(job.OwnerID, 10)
			if !refreshed[key] {
				refreshed[key] = true
				app.requestPipelineWorkerRefresh(ctx, userID, job, assetKind)
			}
		}
	}

	incoming := jobs.ProductionLots

	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return pipelineVerifiedSupply{}, err
	}
	settings, err := pipeline.LoadReprocessingSettings(ctx, tx, userID)
	if err != nil {
		_ = tx.Rollback(ctx) //nolint:errcheck
		return pipelineVerifiedSupply{}, err
	}
	catalog, err := pipeline.LoadReprocessingCatalog(ctx, tx, pipelineSupplyTypeIDs(stock.StockLots, incoming))
	_ = tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		return pipelineVerifiedSupply{}, err
	}
	converted, err := pipeline.ConvertSupply(stock.StockLots, incoming, catalog, settings)
	if err != nil {
		return pipelineVerifiedSupply{}, err
	}
	out.Conversion = converted
	out.Lots = converted.Lots

	// Attach the eligible ESI job evidence to incoming lots after conversion.
	// Active, ready and paused production jobs can contribute incoming credit;
	// the map keeps their installer, explicit status and ETA for provenance and
	// stable remote-incoming ordering. Non-production and terminal rows are
	// ignored.
	evidence := make(map[int64]pipeline.SupplyEvidence, len(jobs.Jobs))
	for _, job := range jobs.Jobs {
		if !pipelineRelevantProductionJob(job) {
			continue
		}
		endDate, _ := time.Parse(time.RFC3339Nano, job.EndDate)
		evidence[job.JobID] = pipeline.SupplyEvidence{
			JobID: job.JobID, InstallerID: job.InstallerID,
			Status: job.Status, EndDate: endDate,
		}
	}
	pipeline.AttachSupplyEvidence(out.Lots, evidence)
	return out, nil
}

// PipelineQueueSupply exposes the reusable converted selected supply lots
// (physical hangars and incoming production kept distinct, with provenance,
// conversion and job evidence attached) and source notes for queue projection
// and stock-only finish evaluation. It wraps pipelineConvertedSupply without
// allocating stock; callers must not invoke it while holding an open write
// transaction because it reads through the application's own connections.
func (app *Application) PipelineQueueSupply(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, error) {
	lots, notes, _, err := app.PipelineQueueSupplyState(ctx, userID)
	return lots, notes, err
}

// PipelineQueueSupplyState is the explicit completeness form of
// PipelineQueueSupply. Complete is false when any selected source is stale,
// unauthorized, unreadable or uncertain, so stock-only finish can refuse to
// infer eligibility from partial supply.
func (app *Application) PipelineQueueSupplyState(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, bool, error) {
	pool, err := app.pipelineConvertedSupply(ctx, userID)
	if err != nil {
		return nil, nil, false, err
	}
	notes := append([]string(nil), pool.Notes...)
	return append([]pipeline.SupplyLot(nil), pool.Lots...), notes, pool.Complete, nil
}

// PipelineSupplySummary is the module-facing selected input summary. It
// consumes the reusable verified converted lot pool and reports physical and
// incoming quantities separately, never as one mixed total.
func (app *Application) PipelineSupplySummary(ctx context.Context, userID int64) (module.PipelineSupplySummary, error) {
	pool, err := app.pipelineConvertedSupply(ctx, userID)
	if err != nil {
		return module.PipelineSupplySummary{}, err
	}
	out := module.PipelineSupplySummary{
		Complete: pool.Complete,
		Notes:    append([]string(nil), pool.Notes...),
	}
	for _, lot := range pool.Lots {
		switch lot.Kind {
		case pipeline.Hangar:
			if out.StockUnits, err = pipelineAddUnits(out.StockUnits, lot.Quantity); err != nil {
				return module.PipelineSupplySummary{}, err
			}
		case pipeline.Production:
			if out.IncomingUnits, err = pipelineAddUnits(out.IncomingUnits, lot.Quantity); err != nil {
				return module.PipelineSupplySummary{}, err
			}
		}
	}
	return out, nil
}
