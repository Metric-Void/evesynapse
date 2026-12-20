package pipeline

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

type projectionPoolKey struct {
	TypeID     int64
	LocationID int64
	Kind       SupplyKind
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

func finishEligibility(gross Layout, stockStats map[string]*stepSupplyStat) (map[string]bool, map[string]string) {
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
	reasons := make(map[string]string, len(gross.Steps))
	visiting := make(map[string]bool)
	var covered func(key string) (bool, string)
	covered = func(key string) (bool, string) {
		if stat, ok := stockStats[key]; ok {
			if stat.Remaining == 0 {
				return true, ""
			}
			return false, fmt.Sprintf("%d short before production", stat.Remaining)
		}
		if visiting[key] {
			return false, "coverage unknown"
		}
		visiting[key] = true
		defer delete(visiting, key)
		consumers := consumersByProducer[key]
		if len(consumers) > 0 {
			allCovered := true
			for _, consumerKey := range consumers {
				if _, ok := grossSteps[consumerKey]; !ok {
					allCovered = false
					break
				}
				ok, _ := covered(consumerKey)
				if !ok {
					allCovered = false
					break
				}
			}
			if allCovered {
				return true, ""
			}
		}
		return false, "not covered by hangar stock"
	}
	for _, step := range gross.Steps {
		ok, reason := covered(step.Key)
		eligible[step.Key] = ok
		if ok {
			reason = ""
		}
		reasons[step.Key] = reason
	}
	return eligible, reasons
}

func projectQueue(ctx context.Context, tx pgx.Tx, userID int64, jobs []Job, supply []SupplyLot, resolveSiteFn func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error)) ([]JobProjection, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	if tx == nil {
		return nil, fmt.Errorf("invalid queue projection transaction")
	}
	facilityLocations, err := loadFacilityLocations(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	liveAllocator, err := newQueueSupplyAllocator(supply)
	if err != nil {
		return nil, err
	}
	initialByKey := make(map[projectionPoolKey]int64)
	for _, state := range liveAllocator.lots {
		key := projectionPoolKey{TypeID: state.lot.TypeID, LocationID: state.lot.LocationID, Kind: state.lot.Kind}
		initialByKey[key] += state.initial
	}
	priorUsedByKey := make(map[projectionPoolKey]int64)
	var priorUsageRows []QueuePoolUsage

	projections := make([]JobProjection, 0, len(jobs))
	seenJobIDs := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		if job.ID <= 0 {
			return nil, ErrNotFound
		}
		if seenJobIDs[job.ID] {
			return nil, fmt.Errorf("duplicate queue job %d", job.ID)
		}
		seenJobIDs[job.ID] = true
		if job.Mode != ProjectionModeBuildNew && job.Mode != ProjectionModeStockTarget {
			return nil, fmt.Errorf("invalid target mode for job %d", job.ID)
		}
		spec, err := loadJobPlanSpec(ctx, tx, userID, job.ID, job.Mode, resolveSiteFn)
		if err != nil {
			return nil, err
		}
		grossPolicy := &planSupplyPolicy{
			jobID: job.ID, targetMode: job.Mode, siteLocations: facilityLocations,
		}
		gross, err := expandPlanGraphWithSupply(planGraphInput{Roots: spec.roots, ResolveIntermediate: spec.resolveIntermediate}, grossPolicy)
		if err != nil {
			return nil, err
		}
		if err := attachScience(ctx, tx, &gross); err != nil {
			return nil, err
		}

		stockPolicy := &planSupplyPolicy{
			allocator: liveAllocator.cloneHangarOnly(), jobID: job.ID,
			targetMode: job.Mode, siteLocations: facilityLocations,
		}
		stockOnly, err := expandPlanGraphWithSupply(planGraphInput{Roots: spec.roots, ResolveIntermediate: spec.resolveIntermediate}, stockPolicy)
		if err != nil {
			return nil, err
		}
		if err := attachScience(ctx, tx, &stockOnly); err != nil {
			return nil, err
		}

		livePolicy := &planSupplyPolicy{
			allocator: liveAllocator, jobID: job.ID, targetMode: job.Mode,
			siteLocations: facilityLocations, recordReservations: true,
		}
		live, err := expandPlanGraphWithSupply(planGraphInput{Roots: spec.roots, ResolveIntermediate: spec.resolveIntermediate}, livePolicy)
		if err != nil {
			return nil, err
		}
		if err := attachScience(ctx, tx, &live); err != nil {
			return nil, err
		}
		// Science consumables are bought leaves produced by the final live
		// line budget, so allocate their stock/incoming after the graph pass.
		if err := allocateScienceConsumables(livePolicy, live, job, facilityLocations); err != nil {
			return nil, err
		}

		eligible, reasons := finishEligibility(gross, stockPolicy.stats)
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
			grossQuantities, ok := grossPolicy.stats[key]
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
			projection.StockOnlyCovered = eligible[key]
			projection.FinishEligible = eligible[key]
			projection.FinishReason = reasons[key]
			if projection.FinishEligible {
				projection.FinishReason = ""
			}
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

		usageMap := make(map[projectionPoolKey]int64)
		for _, reservation := range livePolicy.reservations {
			key := projectionPoolKey{TypeID: reservation.TypeID, LocationID: reservation.SourceLocationID, Kind: reservation.SourceKind}
			usageMap[key] += reservation.Quantity
		}
		priorUsage := make([]QueuePoolUsage, len(priorUsageRows))
		copy(priorUsage, priorUsageRows)

		var currentRows []QueuePoolUsage
		usageKeys := make([]projectionPoolKey, 0, len(usageMap))
		for key := range usageMap {
			usageKeys = append(usageKeys, key)
		}
		sort.Slice(usageKeys, func(i, j int) bool {
			if usageKeys[i].TypeID != usageKeys[j].TypeID {
				return usageKeys[i].TypeID < usageKeys[j].TypeID
			}
			if usageKeys[i].LocationID != usageKeys[j].LocationID {
				return usageKeys[i].LocationID < usageKeys[j].LocationID
			}
			return usageKeys[i].Kind < usageKeys[j].Kind
		})
		for _, key := range usageKeys {
			if usageMap[key] <= 0 {
				continue
			}
			currentRows = append(currentRows, QueuePoolUsage{
				JobID: job.ID, TypeID: key.TypeID, LocationID: key.LocationID,
				Kind: key.Kind, Quantity: usageMap[key],
			})
		}

		remainingByKey := make(map[projectionPoolKey]int64)
		for _, state := range liveAllocator.lots {
			key := projectionPoolKey{TypeID: state.lot.TypeID, LocationID: state.lot.LocationID, Kind: state.lot.Kind}
			remainingByKey[key] += state.remaining
		}
		balanceKeysSet := make(map[projectionPoolKey]bool, len(initialByKey)+len(remainingByKey))
		for key := range initialByKey {
			balanceKeysSet[key] = true
		}
		for key := range remainingByKey {
			balanceKeysSet[key] = true
		}
		balanceKeys := make([]projectionPoolKey, 0, len(balanceKeysSet))
		for key := range balanceKeysSet {
			balanceKeys = append(balanceKeys, key)
		}
		sort.Slice(balanceKeys, func(i, j int) bool {
			if balanceKeys[i].TypeID != balanceKeys[j].TypeID {
				return balanceKeys[i].TypeID < balanceKeys[j].TypeID
			}
			if balanceKeys[i].LocationID != balanceKeys[j].LocationID {
				return balanceKeys[i].LocationID < balanceKeys[j].LocationID
			}
			return balanceKeys[i].Kind < balanceKeys[j].Kind
		})
		balances := make([]QueuePoolBalance, 0, len(balanceKeys))
		for _, key := range balanceKeys {
			initial := initialByKey[key]
			priorUsed := priorUsedByKey[key]
			usedByJob := usageMap[key]
			remaining := remainingByKey[key]
			if initial == 0 && remaining == 0 && priorUsed == 0 && usedByJob == 0 {
				continue
			}
			if initial-priorUsed-usedByJob != remaining {
				return nil, fmt.Errorf("pool balance mismatch for type %d at location %d", key.TypeID, key.LocationID)
			}
			if remaining < 0 || priorUsed < 0 || usedByJob < 0 {
				return nil, fmt.Errorf("negative pool balance for type %d", key.TypeID)
			}
			balances = append(balances, QueuePoolBalance{
				TypeID: key.TypeID, LocationID: key.LocationID, Kind: key.Kind,
				InitialQuantity: initial, PriorUsed: priorUsed,
				UsedByJob: usedByJob, RemainingQuantity: remaining,
			})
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
				return nil, fmt.Errorf("hangar readiness overflow for type %d", balance.TypeID)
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
				return nil, fmt.Errorf("missing plan configuration for step %s", key)
			}
			startable, canStartSplit, canStartAll, err := liveStepStartability(
				cfg, projection.Live.Runs, projection.Live.LineRuns, availableHangar)
			if err != nil {
				return nil, err
			}
			projection.StartableRuns = startable
			projection.CanStartSplit = canStartSplit
			projection.CanStartAll = canStartAll
			stepProjections[key] = projection
		}
		for key, qty := range usageMap {
			priorUsedByKey[key] += qty
		}
		priorUsageRows = append(priorUsageRows, currentRows...)

		reservations := make([]QueueReservation, len(livePolicy.reservations))
		for i, reservation := range livePolicy.reservations {
			reservations[i] = reservation
			reservations[i].TargetIDs = append([]int64(nil), reservation.TargetIDs...)
			reservations[i].SourceLots = append([]StockConversionSource(nil), reservation.SourceLots...)
			reservations[i].SourceJobs = append([]ProductionConversionSource(nil), reservation.SourceJobs...)
			reservations[i].Evidence = append([]SupplyEvidence(nil), reservation.Evidence...)
		}

		projections = append(projections, JobProjection{
			JobID: job.ID, Mode: job.Mode,
			Gross: gross, StockOnly: stockOnly, Live: live,
			Steps: stepProjections, StepOrder: stepOrder, FinishSteps: finishSteps,
			Bought: bought, Reservations: reservations,
			PriorUsage: priorUsage, PoolBalances: balances,
		})
	}
	return projections, nil
}

// allocateScienceConsumables reserves bought invention/copy consumables from
// the live pool after the final shortened line budgets are known. The live
// layout's Science requirements already reflect the live step runs.
func allocateScienceConsumables(policy *planSupplyPolicy, live Layout, job Job, facilityLocations map[int64]int64) error {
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
		siteLoc := facilityLocations[step.Site.ID]
		for _, material := range science.Materials {
			if material.TypeID <= 0 || material.Quantity <= 0 {
				continue
			}
			demandsByType[material.TypeID] = append(demandsByType[material.TypeID], planAllocationDemand{
				ProductID:             material.TypeID,
				Quantity:              material.Quantity,
				DestinationSiteID:     step.Site.ID,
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
