package pipeline

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"

	"github.com/jackc/pgx/v5"
)

type projectionPoolKey struct {
	TypeID     int64
	LocationID int64
	Kind       SupplyKind
}

func lessProjectionPoolKey(a, b projectionPoolKey) bool {
	if a.TypeID != b.TypeID {
		return a.TypeID < b.TypeID
	}
	if a.LocationID != b.LocationID {
		return a.LocationID < b.LocationID
	}
	return a.Kind < b.Kind
}

func loadFacilityLocations(ctx context.Context, tx pgx.Tx, userID int64) (map[int64]int64, error) {
	locations := make(map[int64]int64)
	rows, err := tx.Query(ctx, `SELECT id,COALESCE(structure_id,0)
		FROM user_industry_facilities WHERE user_id=$1 ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, locationID int64
		if err := rows.Scan(&id, &locationID); err != nil {
			return nil, err
		}
		if id <= 0 || locationID < 0 {
			return nil, fmt.Errorf("invalid saved facility location mapping")
		}
		locations[id] = locationID
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return locations, nil
}

// layoutHasScienceMaterials reports whether a layout has any bought
// invention/copy consumable that must be allocated at the invention site.
func layoutHasScienceMaterials(layout Layout) bool {
	for _, req := range layout.Science {
		if len(req.Materials) > 0 {
			return true
		}
	}
	return false
}

// applyScienceDestination points science consumable edges at the selected
// invention facility so purchase and breakdown consumers share the same
// physical destination as their stock allocation. Manufacturing edges are
// untouched.
func applyScienceDestination(layout *Layout, inventionSiteID int64) {
	if layout == nil || inventionSiteID <= 0 {
		return
	}
	for i := range layout.Edges {
		if layout.Edges[i].Science {
			layout.Edges[i].DestinationID = inventionSiteID
		}
	}
}

func quantitiesFromStat(key string, stat *stepSupplyStat) StepSupplyQuantities {
	if stat == nil {
		return StepSupplyQuantities{StepKey: key}
	}
	consumers := make([]StepDemandQuantities, len(stat.Consumers))
	for i, consumer := range stat.Consumers {
		consumer.TargetIDs = append([]int64(nil), consumer.TargetIDs...)
		consumers[i] = consumer
	}
	return StepSupplyQuantities{
		StepKey:           key,
		Requested:         stat.Requested,
		AllocatedHangar:   stat.AllocatedHangar,
		AllocatedIncoming: stat.AllocatedIncoming,
		Allocated:         stat.AllocatedHangar + stat.AllocatedIncoming,
		Remaining:         stat.Remaining,
		Runs:              stat.Runs,
		Output:            stat.Output,
		BatchExcess:       stat.BatchExcess,
		Lines:             stat.Lines,
		LineRuns:          append([]int64(nil), stat.LineRuns...),
		LeftInPool:        stat.LeftInPool,
		Consumers:         consumers,
	}
}

func grossStepQuantities(step Step, lines []GrossLine) StepSupplyQuantities {
	var lineRuns []int64
	for _, line := range lines {
		lineRuns = append(lineRuns, line.Runs)
	}
	return StepSupplyQuantities{
		StepKey:     step.Key,
		Requested:   step.Need,
		Remaining:   step.Need,
		Runs:        step.Runs,
		Output:      step.Output,
		BatchExcess: step.Surplus,
		Lines:       int64(len(lineRuns)),
		LineRuns:    lineRuns,
	}
}

// stockOnlyCoverage reports which gross make steps are covered by the
// hangar-only stock pass. A step with a stock-only stat is covered only when
// its stock-only demand has no remaining shortfall. Steps hidden behind a
// covered consumer (no stock-only demand) inherit coverage recursively.
func stockOnlyCoverage(gross Layout, stockStats map[string]*stepSupplyStat) map[string]bool {
	grossSteps := make(map[string]Step, len(gross.Steps))
	for _, step := range gross.Steps {
		grossSteps[step.Key] = step
	}
	consumersByProducer := make(map[string][]string)
	seen := make(map[string]bool)
	for _, edge := range gross.Edges {
		if edge.ProducerKey == "" || edge.ConsumerKey == edge.ProducerKey {
			continue
		}
		if _, ok := grossSteps[edge.ProducerKey]; !ok {
			continue
		}
		key := edge.ProducerKey + "\x00" + edge.ConsumerKey
		if seen[key] {
			continue
		}
		seen[key] = true
		consumersByProducer[edge.ProducerKey] = append(consumersByProducer[edge.ProducerKey], edge.ConsumerKey)
	}
	for key := range consumersByProducer {
		sort.Strings(consumersByProducer[key])
	}
	eligible := make(map[string]bool, len(gross.Steps))
	visiting := make(map[string]bool)
	var covered func(key string) bool
	covered = func(key string) bool {
		if stat, ok := stockStats[key]; ok {
			return stat.Remaining == 0
		}
		if visiting[key] {
			return false
		}
		visiting[key] = true
		defer delete(visiting, key)
		consumers := consumersByProducer[key]
		if len(consumers) > 0 {
			allCovered := true
			for _, consumerKey := range consumers {
				if _, ok := grossSteps[consumerKey]; !ok || !covered(consumerKey) {
					allCovered = false
					break
				}
			}
			if allCovered {
				return true
			}
		}
		return false
	}
	for _, step := range gross.Steps {
		eligible[step.Key] = covered(step.Key)
	}
	return eligible
}

// finishEligibility reports whether one gross make step can be marked
// finished in the live projection, plus a user-facing blocker when it cannot.
// A step with live demand is eligible only when live allocation has no
// remaining shortfall and no incoming production. Steps with no live demand,
// including descendants hidden because a parent is covered by incoming
// production, are eligible; a parent directly allocated incoming production
// remains ineligible.
func finishEligibility(live StepSupplyQuantities) (bool, string) {
	switch {
	case live.Remaining > 0:
		return false, fmt.Sprintf("%d short before production", live.Remaining)
	case live.AllocatedIncoming > 0:
		return false, fmt.Sprintf("%d covered by incoming production", live.AllocatedIncoming)
	default:
		return true, ""
	}
}

func projectQueue(ctx context.Context, tx pgx.Tx, userID int64, jobs []Job, supply []SupplyLot,
	resolveSiteFn func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error),
	resolveInventionSiteFn func(ctx context.Context, tx pgx.Tx, userID int64) (int64, error)) ([]JobProjection, error) {
	result, err := projectQueueWithMode(ctx, tx, userID, jobs, supply, resolveSiteFn, resolveInventionSiteFn, false, 0)
	if err != nil {
		return nil, err
	}
	return result.projections, nil
}

func projectQueuePage(ctx context.Context, tx pgx.Tx, userID int64, jobs []Job, supply []SupplyLot, selectedJobID int64,
	resolveSiteFn func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error),
	resolveInventionSiteFn func(ctx context.Context, tx pgx.Tx, userID int64) (int64, error)) (QueuePageProjection, error) {
	result, err := projectQueueWithMode(ctx, tx, userID, jobs, supply, resolveSiteFn, resolveInventionSiteFn, true, selectedJobID)
	if err != nil {
		return QueuePageProjection{}, err
	}
	return QueuePageProjection{Selected: result.selected, StepLines: result.stepLines}, nil
}

type queueProjectionResult struct {
	projections []JobProjection
	selected    *JobProjection
	stepLines   [][]GrossLine
}

func livePoolUsage(reservations []QueueReservation, allocator *queueSupplyAllocator) (map[projectionPoolKey]int64, error) {
	usageMap := make(map[projectionPoolKey]int64)
	for _, reservation := range reservations {
		key := projectionPoolKey{TypeID: reservation.TypeID, LocationID: reservation.SourceLocationID, Kind: reservation.SourceKind}
		if _, ok := allocator.poolByKey[key]; !ok {
			return nil, fmt.Errorf("unknown supply pool for type %d at location %d", key.TypeID, key.LocationID)
		}
		total, addErr := checkedAdd(usageMap[key], reservation.Quantity)
		if addErr != nil {
			return nil, fmt.Errorf("pool usage overflow for type %d", key.TypeID)
		}
		usageMap[key] = total
	}
	return usageMap, nil
}

func poolUsageAndBalances(jobID int64, usageMap map[projectionPoolKey]int64, allocator *queueSupplyAllocator,
	priorUsedByKey map[projectionPoolKey]int64, collectBalances bool) ([]QueuePoolUsage, []QueuePoolBalance, error) {
	currentRows := make([]QueuePoolUsage, 0, len(usageMap))
	var balances []QueuePoolBalance
	if collectBalances {
		balances = make([]QueuePoolBalance, 0, allocator.poolCount())
	}
	for i := 0; i < allocator.poolCount(); i++ {
		pool := allocator.poolAt(i)
		key := pool.key
		initial := pool.initial
		priorUsed := priorUsedByKey[key]
		usedByJob := usageMap[key]
		remaining := pool.remaining
		if usedByJob > 0 {
			currentRows = append(currentRows, QueuePoolUsage{
				JobID: jobID, TypeID: key.TypeID, LocationID: key.LocationID,
				Kind: key.Kind, Quantity: usedByJob,
			})
		}
		if initial == 0 && remaining == 0 && priorUsed == 0 && usedByJob == 0 {
			continue
		}
		if remaining < 0 || priorUsed < 0 || usedByJob < 0 {
			return nil, nil, fmt.Errorf("negative pool balance for type %d", key.TypeID)
		}
		if priorUsed > initial || usedByJob > initial-priorUsed || initial-priorUsed-usedByJob != remaining {
			return nil, nil, fmt.Errorf("pool balance mismatch for type %d at location %d", key.TypeID, key.LocationID)
		}
		if collectBalances {
			balances = append(balances, QueuePoolBalance{
				TypeID: key.TypeID, LocationID: key.LocationID, Kind: key.Kind,
				InitialQuantity: initial, PriorUsed: priorUsed,
				UsedByJob: usedByJob, RemainingQuantity: remaining,
			})
		}
	}
	return currentRows, balances, nil
}

func addPriorPoolUsage(priorUsedByKey map[projectionPoolKey]int64, usageMap map[projectionPoolKey]int64) error {
	for key, qty := range usageMap {
		total, addErr := checkedAdd(priorUsedByKey[key], qty)
		if addErr != nil {
			return fmt.Errorf("prior pool usage overflow for type %d", key.TypeID)
		}
		priorUsedByKey[key] = total
	}
	return nil
}

func validateProjectionJobs(jobs []Job) error {
	seenJobIDs := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		if job.ID <= 0 {
			return ErrNotFound
		}
		if seenJobIDs[job.ID] {
			return fmt.Errorf("duplicate queue job %d", job.ID)
		}
		seenJobIDs[job.ID] = true
		if job.Mode != ProjectionModeBuildNew && job.Mode != ProjectionModeStockTarget {
			return fmt.Errorf("invalid target mode for job %d", job.ID)
		}
	}
	return nil
}

func projectionInput(spec jobPlanSpec) planGraphInput {
	return planGraphInput{Roots: spec.roots, ResolveIntermediate: spec.resolveIntermediate}
}

func reserveQueuedProjectionLive(ctx context.Context, tx pgx.Tx, job Job, input planGraphInput,
	grossSnapshot *grossLayoutSnapshot,
	facilityLocations map[int64]int64, liveAllocator *queueSupplyAllocator,
	priorUsedByKey map[projectionPoolKey]int64, priorUsageRows *[]QueuePoolUsage,
	resolveInventionSite func() (int64, error), sde *planLoadSession) ([]GrossLine, error) {
	// Queue jobs before the selected job (or every queued job when a saved
	// plan is selected) only need to reserve their exact live lots, including
	// science consumables, and carry prior usage forward; their full display is
	// not rendered. Gross work is still expanded for progress marking.
	var gross *Layout
	if grossSnapshot != nil {
		gross = &grossSnapshot.layout
	} else {
		expanded, err := expandPlanGraphWithSupply(input, nil)
		if err != nil {
			return nil, err
		}
		gross = &expanded
	}
	var scienceFacts *scienceReferenceFacts
	var err error
	if sde != nil {
		scienceFacts, err = sde.scienceReferenceFactsFor(gross)
	} else {
		scienceFacts, err = loadScienceReferenceFacts(ctx, tx, gross)
	}
	if err != nil {
		return nil, err
	}
	livePolicy := &planSupplyPolicy{
		allocator: liveAllocator, jobID: job.ID, targetMode: job.Mode,
		siteLocations: facilityLocations, recordReservations: true,
	}
	live, err := expandPlanGraphWithSupply(input, livePolicy)
	if err != nil {
		return nil, err
	}
	if err := attachScienceFacts(&live, scienceFacts); err != nil {
		return nil, err
	}
	var inventionSiteID int64
	if layoutHasScienceMaterials(live) {
		inventionSiteID, err = resolveInventionSite()
		if err != nil {
			return nil, err
		}
		applyScienceDestination(&live, inventionSiteID)
	}
	if err := allocateScienceConsumables(livePolicy, live, job, facilityLocations, inventionSiteID); err != nil {
		return nil, err
	}
	usageMap, err := livePoolUsage(livePolicy.reservations, liveAllocator)
	if err != nil {
		return nil, err
	}
	currentRows, _, err := poolUsageAndBalances(job.ID, usageMap, liveAllocator, priorUsedByKey, false)
	if err != nil {
		return nil, err
	}
	if err := addPriorPoolUsage(priorUsedByKey, usageMap); err != nil {
		return nil, err
	}
	*priorUsageRows = append(*priorUsageRows, currentRows...)
	return StepProgressLines(gross.Lines), nil
}

func projectFullJob(ctx context.Context, tx pgx.Tx, job Job, input planGraphInput,
	grossSnapshot *grossLayoutSnapshot,
	facilityLocations map[int64]int64, liveAllocator, stockAllocator *queueSupplyAllocator,
	priorUsedByKey map[projectionPoolKey]int64, priorUsageRows []QueuePoolUsage,
	resolveInventionSite func() (int64, error), sde *planLoadSession) (JobProjection, map[projectionPoolKey]int64, []QueuePoolUsage, error) {
	// The selected job (and every queued job for the full ProjectQueue call)
	// keeps the complete three-pass projection. Saved plans use an isolated
	// full clone of the post-queue live allocator as their live pass and a
	// hangar-only clone for the stock-only pass.
	var (
		gross      Layout
		grossStats map[string]*stepSupplyStat
		err        error
	)
	if grossSnapshot != nil && grossSnapshot.stats != nil {
		gross = cloneLayout(grossSnapshot.layout)
		grossStats = grossSnapshot.stats
	} else {
		grossPolicy := &planSupplyPolicy{
			jobID: job.ID, targetMode: job.Mode, siteLocations: facilityLocations,
		}
		gross, err = expandPlanGraphWithSupply(input, grossPolicy)
		if err != nil {
			return JobProjection{}, nil, nil, err
		}
		grossStats = grossPolicy.stats
	}
	// SDE reference facts are immutable for the job. Load them once from
	// the gross layout, whose steps are a superset of both supply-aware
	// passes, and calculate each pass independently with its own lines.
	var scienceFacts *scienceReferenceFacts
	if sde != nil {
		scienceFacts, err = sde.scienceReferenceFactsFor(&gross)
	} else {
		scienceFacts, err = loadScienceReferenceFacts(ctx, tx, &gross)
	}
	if err != nil {
		return JobProjection{}, nil, nil, err
	}
	if err := attachScienceFacts(&gross, scienceFacts); err != nil {
		return JobProjection{}, nil, nil, err
	}
	var inventionSiteID int64
	if layoutHasScienceMaterials(gross) {
		inventionSiteID, err = resolveInventionSite()
		if err != nil {
			return JobProjection{}, nil, nil, err
		}
		applyScienceDestination(&gross, inventionSiteID)
	}

	stockPolicy := &planSupplyPolicy{
		allocator: stockAllocator, jobID: job.ID,
		targetMode: job.Mode, siteLocations: facilityLocations,
	}
	stockOnly, err := expandPlanGraphWithSupply(input, stockPolicy)
	if err != nil {
		return JobProjection{}, nil, nil, err
	}
	if err := attachScienceFacts(&stockOnly, scienceFacts); err != nil {
		return JobProjection{}, nil, nil, err
	}
	applyScienceDestination(&stockOnly, inventionSiteID)

	livePolicy := &planSupplyPolicy{
		allocator: liveAllocator, jobID: job.ID, targetMode: job.Mode,
		siteLocations: facilityLocations, recordReservations: true,
	}
	live, err := expandPlanGraphWithSupply(input, livePolicy)
	if err != nil {
		return JobProjection{}, nil, nil, err
	}
	if err := attachScienceFacts(&live, scienceFacts); err != nil {
		return JobProjection{}, nil, nil, err
	}
	applyScienceDestination(&live, inventionSiteID)
	// Science consumables are bought leaves produced by the final live
	// line budget, so allocate their stock/incoming after the graph pass.
	if err := allocateScienceConsumables(livePolicy, live, job, facilityLocations, inventionSiteID); err != nil {
		return JobProjection{}, nil, nil, err
	}

	stockCovered := stockOnlyCoverage(gross, stockPolicy.stats)
	stepLines := make(map[string][]GrossLine)
	for _, line := range gross.Lines {
		stepLines[line.StepKey] = append(stepLines[line.StepKey], line)
	}
	stepOrder := make([]string, 0, len(gross.Steps))
	stepProjections := make(map[string]StepProjection, len(gross.Steps))
	finishSteps := make([]FinishStep, 0, len(gross.Steps))
	for _, grossStep := range gross.Steps {
		key := grossStep.Key
		stepOrder = append(stepOrder, key)
		grossQuantities, ok := grossStats[key]
		var gq StepSupplyQuantities
		if ok {
			gq = quantitiesFromStat(key, grossQuantities)
		} else {
			gq = grossStepQuantities(grossStep, stepLines[key])
		}
		projection := StepProjection{
			StepKey:    key,
			TargetID:   grossStep.TargetID,
			TargetIDs:  append([]int64(nil), grossStep.TargetIDs...),
			ProductID:  grossStep.ProductID,
			RecipeID:   grossStep.RecipeID,
			Kind:       grossStep.Kind,
			Root:       grossStep.Root,
			SiteID:     grossStep.Site.ID,
			LocationID: facilityLocations[grossStep.Site.ID],
			Gross:      gq,
			Live:       quantitiesFromStat(key, livePolicy.stats[key]),
			StockOnly:  quantitiesFromStat(key, stockPolicy.stats[key]),
		}
		projection.StockOnlyCovered = stockCovered[key]
		projection.FinishEligible, projection.FinishReason = finishEligibility(projection.Live)
		stepProjections[key] = projection
		finishSteps = append(finishSteps, FinishStep{
			StepKey: key, Eligible: projection.FinishEligible, Reason: projection.FinishReason,
		})
	}

	bought := make([]BoughtQuantities, 0, len(livePolicy.bought))
	boughtIDs := make([]int64, 0, len(livePolicy.bought))
	for typeID := range livePolicy.bought {
		boughtIDs = append(boughtIDs, typeID)
	}
	sort.Slice(boughtIDs, func(i, j int) bool { return boughtIDs[i] < boughtIDs[j] })
	for _, typeID := range boughtIDs {
		row := livePolicy.bought[typeID]
		row.Allocated = row.AllocatedHangar + row.AllocatedIncoming
		consumers := make([]StepDemandQuantities, len(row.Consumers))
		copy(consumers, row.Consumers)
		for i := range consumers {
			consumers[i].TargetIDs = append([]int64(nil), consumers[i].TargetIDs...)
		}
		row.Consumers = consumers
		bought = append(bought, row)
	}

	usageMap, err := livePoolUsage(livePolicy.reservations, liveAllocator)
	if err != nil {
		return JobProjection{}, nil, nil, err
	}
	priorUsage := make([]QueuePoolUsage, len(priorUsageRows))
	copy(priorUsage, priorUsageRows)

	currentRows, balances, err := poolUsageAndBalances(job.ID, usageMap, liveAllocator, priorUsedByKey, true)
	if err != nil {
		return JobProjection{}, nil, nil, err
	}
	// Live residual start readiness uses only physical hangar supply that
	// remains after earlier jobs, summed across all sites. Enabled
	// conversions are already reflected in the supplied lots; incoming
	// production and current-job allocations are excluded. Each step is
	// evaluated against the same full pre-job quantity independently.
	availableHangar := make(map[int64]int64)
	for _, balance := range balances {
		if balance.Kind != Hangar {
			continue
		}
		qty := balance.InitialQuantity - balance.PriorUsed
		if qty <= 0 {
			continue
		}
		total, addErr := checkedAdd(availableHangar[balance.TypeID], qty)
		if addErr != nil {
			return JobProjection{}, nil, nil, fmt.Errorf("hangar readiness overflow for type %d", balance.TypeID)
		}
		availableHangar[balance.TypeID] = total
	}
	for key, projection := range stepProjections {
		cfg, ok := livePolicy.stepConfigs[key]
		if !ok {
			// A branch covered before live expansion emits no live step at
			// all, so it also has no live suggestion to start.
			if projection.Live.Runs == 0 {
				continue
			}
			return JobProjection{}, nil, nil, fmt.Errorf("missing plan configuration for step %s", key)
		}
		startable, canStartSplit, canStartAll, err := liveStepStartability(
			cfg, projection.Live.Runs, projection.Live.LineRuns, availableHangar)
		if err != nil {
			return JobProjection{}, nil, nil, err
		}
		projection.StartableRuns = startable
		projection.CanStartSplit = canStartSplit
		projection.CanStartAll = canStartAll
		stepProjections[key] = projection
	}

	reservations := make([]QueueReservation, len(livePolicy.reservations))
	for i, reservation := range livePolicy.reservations {
		reservations[i] = reservation
		reservations[i].TargetIDs = append([]int64(nil), reservation.TargetIDs...)
		reservations[i].SourceLots = append([]StockConversionSource(nil), reservation.SourceLots...)
		reservations[i].SourceJobs = append([]ProductionConversionSource(nil), reservation.SourceJobs...)
		reservations[i].Evidence = append([]SupplyEvidence(nil), reservation.Evidence...)
	}

	jobProjection := JobProjection{
		JobID: job.ID, Mode: job.Mode,
		Gross: gross, StockOnly: stockOnly, Live: live,
		Steps: stepProjections, StepOrder: stepOrder, FinishSteps: finishSteps,
		Bought: bought, Reservations: reservations,
		PriorUsage: priorUsage, PoolBalances: balances,
	}
	return jobProjection, usageMap, currentRows, nil
}

func projectQueueWithMode(ctx context.Context, tx pgx.Tx, userID int64, jobs []Job, supply []SupplyLot,
	resolveSiteFn func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error),
	resolveInventionSiteFn func(ctx context.Context, tx pgx.Tx, userID int64) (int64, error),
	page bool, selectedJobID int64) (queueProjectionResult, error) {
	if userID <= 0 {
		return queueProjectionResult{}, ErrNotFound
	}
	if tx == nil {
		return queueProjectionResult{}, fmt.Errorf("invalid queue projection transaction")
	}
	facilityLocations, err := loadFacilityLocations(ctx, tx, userID)
	if err != nil {
		return queueProjectionResult{}, err
	}
	// All jobs share one invention facility. Skip the lookup for queues
	// without science inputs.
	resolveInventionSite := sync.OnceValues(func() (int64, error) {
		if resolveInventionSiteFn == nil {
			return 0, nil
		}
		id, err := resolveInventionSiteFn(ctx, tx, userID)
		if err != nil {
			return 0, err
		}
		if _, ok := facilityLocations[id]; id != 0 && !ok {
			return 0, fmt.Errorf("invention site %d is not a saved facility", id)
		}
		return id, nil
	})
	liveAllocator, err := newQueueSupplyAllocator(supply)
	if err != nil {
		return queueProjectionResult{}, err
	}
	if err := validateProjectionJobs(jobs); err != nil {
		return queueProjectionResult{}, err
	}
	priorUsedByKey := make(map[projectionPoolKey]int64)
	var priorUsageRows []QueuePoolUsage

	selectedIndex := -1
	if page && selectedJobID > 0 {
		for i, job := range jobs {
			if job.ID == selectedJobID {
				selectedIndex = i
				break
			}
		}
	}
	result := queueProjectionResult{}
	if page {
		result.stepLines = make([][]GrossLine, len(jobs))
	} else {
		result.projections = make([]JobProjection, len(jobs))
	}

	var sde *planLoadSession
	var batch *queuePlanLoader
	if page {
		sde = newPlanLoadSession(ctx, tx, userID, resolveSiteFn)
		batch = newQueuePlanLoader(sde, jobs)
	}
	loadSpec := func(job Job) (planGraphInput, error) {
		var spec jobPlanSpec
		var err error
		if batch != nil {
			spec, err = batch.load(job)
		} else {
			spec, err = loadJobPlanSpec(ctx, tx, userID, job.ID, job.Mode, resolveSiteFn)
		}
		if err != nil {
			return planGraphInput{}, err
		}
		return projectionInput(spec), nil
	}

	if !page {
		// Queued jobs reserve the shared supply in queue order first. Saved
		// plans then each start from the identical state left by the entire
		// queue without reserving or leaking prior-use marks.
		for i, job := range jobs {
			if job.Saved {
				continue
			}
			input, err := loadSpec(job)
			if err != nil {
				return queueProjectionResult{}, err
			}
			stockAllocator := liveAllocator.cloneHangarOnly()
			projection, usageMap, currentRows, err := projectFullJob(ctx, tx, job, input, nil,
				facilityLocations, liveAllocator, stockAllocator, priorUsedByKey, priorUsageRows, resolveInventionSite, sde)
			if err != nil {
				return queueProjectionResult{}, err
			}
			if err := addPriorPoolUsage(priorUsedByKey, usageMap); err != nil {
				return queueProjectionResult{}, err
			}
			priorUsageRows = append(priorUsageRows, currentRows...)
			result.projections[i] = projection
		}
		for i, job := range jobs {
			if !job.Saved {
				continue
			}
			input, err := loadSpec(job)
			if err != nil {
				return queueProjectionResult{}, err
			}
			stockAllocator := liveAllocator.cloneHangarOnly()
			planAllocator := liveAllocator.cloneWithIncoming()
			projection, _, _, err := projectFullJob(ctx, tx, job, input, nil,
				facilityLocations, planAllocator, stockAllocator, priorUsedByKey, priorUsageRows, resolveInventionSite, sde)
			if err != nil {
				return queueProjectionResult{}, err
			}
			result.projections[i] = projection
		}
		return result, nil
	}

	cache, _ := ctx.Value(savedPoolKey{}).(savedPoolContext)
	hit := cache.hit
	if hit != nil && (hit.userID != userID || len(hit.lines) != len(jobs)) {
		hit = nil
	}
	cacheBase := grossLayoutCacheBaseFor(ctx, tx, userID)
	var ids []int64
	if cacheBase.cache != nil {
		for _, job := range jobs {
			ids = append(ids, job.ID)
		}
	}
	keys, err := cacheBase.keys(ctx, tx, userID, ids)
	if err != nil {
		return queueProjectionResult{}, err
	}
	grossSnapshotFor := func(job Job, input *planGraphInput) (*grossLayoutSnapshot, error) {
		key, cacheable := keys[job.ID]
		if cacheable {
			if snapshot, hit := cacheBase.cache.get(key); hit {
				return snapshot, nil
			}
		}
		var loaded planGraphInput
		if input != nil {
			loaded = *input
		} else {
			var err error
			loaded, err = loadSpec(job)
			if err != nil {
				return nil, err
			}
		}
		snapshot, err := buildGrossLayoutSnapshot(loaded, facilityLocations)
		if err != nil {
			return nil, err
		}
		if cacheable {
			cacheBase.cache.put(key, snapshot)
		}
		return snapshot, nil
	}
	if selectedIndex >= 0 && jobs[selectedIndex].Saved {
		// Every queued job reserves its exact live lots first, regardless of
		// the display order of saved plans. The selected saved plan then uses
		// an isolated full copy of the post-queue state; other saved plans
		// only need gross progress lines.
		if hit != nil && !hit.restore(liveAllocator) {
			hit = nil
		}
		if hit != nil {
			priorUsedByKey, priorUsageRows = hit.used, hit.usage
			result.stepLines = copyProgressLines(hit.lines)
		}
		for i, job := range jobs {
			if hit != nil || job.Saved {
				continue
			}
			input, err := loadSpec(job)
			if err != nil {
				return queueProjectionResult{}, err
			}
			snapshot, err := grossSnapshotFor(job, &input)
			if err != nil {
				return queueProjectionResult{}, err
			}
			lines, err := reserveQueuedProjectionLive(ctx, tx, job, input, snapshot,
				facilityLocations, liveAllocator, priorUsedByKey, &priorUsageRows, resolveInventionSite, sde)
			if err != nil {
				return queueProjectionResult{}, err
			}
			result.stepLines[i] = lines
		}
		for i, job := range jobs {
			if !job.Saved || (hit != nil && i != selectedIndex) {
				continue
			}
			if i != selectedIndex {
				snapshot, err := grossSnapshotFor(job, nil)
				if err != nil {
					return queueProjectionResult{}, err
				}
				result.stepLines[i] = StepProgressLines(snapshot.layout.Lines)
				continue
			}
			input, err := loadSpec(job)
			if err != nil {
				return queueProjectionResult{}, err
			}
			snapshot, err := grossSnapshotFor(job, &input)
			if err != nil {
				return queueProjectionResult{}, err
			}
			stockAllocator := liveAllocator.cloneHangarOnly()
			planAllocator := liveAllocator.cloneWithIncoming()
			projection, _, _, err := projectFullJob(ctx, tx, job, input, snapshot,
				facilityLocations, planAllocator, stockAllocator, priorUsedByKey, priorUsageRows, resolveInventionSite, sde)
			if err != nil {
				return queueProjectionResult{}, err
			}
			result.stepLines[i] = StepProgressLines(projection.Gross.Lines)
			selected := projection
			result.selected = &selected
		}
		if hit == nil && cache.put != nil {
			cache.put(&SavedPlanPool{userID, reservedLots(liveAllocator), priorUsedByKey, priorUsageRows, copyProgressLines(result.stepLines)})
		}
		return result, nil
	}

	// Queued selection (or no selection) keeps the existing fast path: queued
	// jobs before the selected one reserve live, later queued jobs and all
	// saved plans need only gross progress lines.
	for i, job := range jobs {
		if hit != nil && (job.Saved || i > selectedIndex) {
			result.stepLines[i] = slices.Clone(hit.lines[i])
			continue
		}
		if job.Saved || selectedIndex < 0 || i > selectedIndex {
			snapshot, err := grossSnapshotFor(job, nil)
			if err != nil {
				return queueProjectionResult{}, err
			}
			result.stepLines[i] = StepProgressLines(snapshot.layout.Lines)
			continue
		}
		input, err := loadSpec(job)
		if err != nil {
			return queueProjectionResult{}, err
		}
		snapshot, err := grossSnapshotFor(job, &input)
		if err != nil {
			return queueProjectionResult{}, err
		}
		if selectedIndex >= 0 && i < selectedIndex {
			lines, err := reserveQueuedProjectionLive(ctx, tx, job, input, snapshot,
				facilityLocations, liveAllocator, priorUsedByKey, &priorUsageRows, resolveInventionSite, sde)
			if err != nil {
				return queueProjectionResult{}, err
			}
			result.stepLines[i] = lines
			continue
		}
		stockAllocator := liveAllocator.cloneHangarOnly()
		projection, usageMap, currentRows, err := projectFullJob(ctx, tx, job, input, snapshot,
			facilityLocations, liveAllocator, stockAllocator, priorUsedByKey, priorUsageRows, resolveInventionSite, sde)
		if err != nil {
			return queueProjectionResult{}, err
		}
		if err := addPriorPoolUsage(priorUsedByKey, usageMap); err != nil {
			return queueProjectionResult{}, err
		}
		priorUsageRows = append(priorUsageRows, currentRows...)
		result.stepLines[i] = StepProgressLines(projection.Gross.Lines)
		selected := projection
		result.selected = &selected
	}
	if hit == nil && cache.put != nil {
		cache.put(&SavedPlanPool{userID: userID, lines: copyProgressLines(result.stepLines)})
	}
	return result, nil
}

// allocateScienceConsumables reserves bought invention/copy consumables from
// the live pool after the final shortened line budgets are known. The live
// layout's Science requirements already reflect the live step runs. When an
// invention facility is selected, every science input is consumed there
// instead of at the manufacturing step's site.
func allocateScienceConsumables(policy *planSupplyPolicy, live Layout, job Job,
	facilityLocations map[int64]int64, inventionSiteID int64) error {
	if len(live.Science) == 0 {
		return nil
	}
	targetRanks := make(map[int64]int, len(job.Targets))
	for i, target := range job.Targets {
		targetRanks[target.ID] = i
	}
	steps := make(map[string]Step, len(live.Steps))
	for _, step := range live.Steps {
		steps[step.Key] = step
	}
	demandsByType := make(map[int64][]planAllocationDemand)
	for _, science := range live.Science {
		step, ok := steps[science.StepKey]
		if !ok || len(science.Materials) == 0 {
			continue
		}
		order := int64(len(job.Targets))
		for _, targetID := range step.TargetIDs {
			if rank, ok := targetRanks[targetID]; ok && int64(rank) < order {
				order = int64(rank)
			}
		}
		destinationSiteID := step.Site.ID
		if inventionSiteID > 0 {
			destinationSiteID = inventionSiteID
		}
		siteLoc := facilityLocations[destinationSiteID]
		for _, material := range science.Materials {
			if material.TypeID <= 0 || material.Quantity <= 0 {
				continue
			}
			demandsByType[material.TypeID] = append(demandsByType[material.TypeID], planAllocationDemand{
				ProductID:             material.TypeID,
				Quantity:              material.Quantity,
				DestinationSiteID:     destinationSiteID,
				DestinationLocationID: siteLoc,
				ConsumerKey:           science.StepKey,
				TargetIDs:             append([]int64(nil), step.TargetIDs...),
				TargetOrder:           order,
				Science:               true,
			})
		}
	}
	typeIDs := make([]int64, 0, len(demandsByType))
	for typeID := range demandsByType {
		typeIDs = append(typeIDs, typeID)
	}
	sort.Slice(typeIDs, func(i, j int) bool { return typeIDs[i] < typeIDs[j] })
	for _, typeID := range typeIDs {
		demands := demandsByType[typeID]
		sort.SliceStable(demands, func(a, b int) bool {
			if demands[a].TargetOrder != demands[b].TargetOrder {
				return demands[a].TargetOrder < demands[b].TargetOrder
			}
			if demands[a].ConsumerKey != demands[b].ConsumerKey {
				return demands[a].ConsumerKey < demands[b].ConsumerKey
			}
			return demands[a].DestinationSiteID < demands[b].DestinationSiteID
		})
		if _, err := policy.allocateDemandsForBought(typeID, demands); err != nil {
			return err
		}
	}
	return nil
}
