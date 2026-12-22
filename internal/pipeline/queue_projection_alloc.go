package pipeline

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"time"
)

// queueSupplyLot is one mutable quantity pool for a SupplyLot. Provenance and
// ETA stay on the immutable lot value; remaining is the only allocation state.
type queueSupplyLot struct {
	lot             SupplyLot
	initial         int64
	remaining       int64
	usedByJobs      []int64
	poolIdx         int
	sortSourceLotID int64
	sortSourceJobID int64
}

type queueSupplyTypeIndex struct {
	all        []int
	byLocation map[int64][]int
}

type queueSupplyPoolState struct {
	key       projectionPoolKey
	initial   int64
	remaining int64
}

type queueSupplyAllocator struct {
	lots            []queueSupplyLot
	hangarOrder     []int
	productionOrder []int

	hangarIndex     map[int64]*queueSupplyTypeIndex
	productionIndex map[int64]*queueSupplyTypeIndex

	remainingByType       map[int64]int64
	hangarRemainingByType map[int64]int64

	// pool holds every supply pool key in canonical order. The live allocator
	// owns the only mutable quantities; hangar-only clones record sparse
	// physical deviations in overlay over base's immutable initial lots, and
	// saved-plan clones record deviations for all lots (including incoming)
	// while keeping prior-use job marks in their own usedByJobs map.
	pool      []queueSupplyPoolState
	poolByKey map[projectionPoolKey]int

	base        *queueSupplyAllocator
	overlay     map[int]int64
	usedByJobs  map[int][]int64
	fullBase    bool
	poolOverlay map[int]int64
}

func firstSourceLotID(lot SupplyLot) int64 {
	if len(lot.SourceLots) == 0 {
		return 0
	}
	return lot.SourceLots[0].LotID
}

func firstSourceJobID(lot SupplyLot) int64 {
	var best int64
	for _, source := range lot.SourceJobs {
		if source.JobID <= 0 {
			continue
		}
		if best == 0 || source.JobID < best {
			best = source.JobID
		}
	}
	return best
}

func compareETA(a, b time.Time) int {
	if a.IsZero() != b.IsZero() {
		if a.IsZero() {
			return 1
		}
		return -1 // known ETA before unknown
	}
	if a.Equal(b) {
		return 0
	}
	if a.Before(b) {
		return -1
	}
	return 1
}

func compareHangarLotOrder(a, b SupplyLot, aSourceLot, bSourceLot int64) int {
	return cmp.Or(
		cmp.Compare(a.LocationID, b.LocationID),
		cmp.Compare(a.OwnerKind, b.OwnerKind),
		cmp.Compare(a.OwnerID, b.OwnerID),
		cmp.Compare(a.HangarID, b.HangarID),
		cmp.Compare(a.DivisionID, b.DivisionID),
		cmp.Compare(aSourceLot, bSourceLot),
	)
}

func compareProductionLotOrder(a, b SupplyLot, aSourceJob, bSourceJob int64) int {
	return cmp.Or(
		compareETA(a.ETA, b.ETA),
		cmp.Compare(aSourceJob, bSourceJob),
		cmp.Compare(a.LocationID, b.LocationID),
		cmp.Compare(a.OwnerKind, b.OwnerKind),
		cmp.Compare(a.OwnerID, b.OwnerID),
	)
}

func appendTypeIndex(index map[int64]*queueSupplyTypeIndex, lot SupplyLot, idx int) {
	entry := index[lot.TypeID]
	if entry == nil {
		entry = &queueSupplyTypeIndex{byLocation: make(map[int64][]int)}
		index[lot.TypeID] = entry
	}
	entry.all = append(entry.all, idx)
	entry.byLocation[lot.LocationID] = append(entry.byLocation[lot.LocationID], idx)
}

func newQueueSupplyAllocator(lots []SupplyLot) (*queueSupplyAllocator, error) {
	var sourceLotCount, sourceJobCount, evidenceCount, hangarCount int
	for i, lot := range lots {
		if lot.TypeID <= 0 || lot.LocationID <= 0 || lot.Quantity < 0 ||
			(lot.Kind != Hangar && lot.Kind != Production) {
			return nil, fmt.Errorf("invalid supply lot %d", i)
		}
		sourceLotCount += len(lot.SourceLots)
		sourceJobCount += len(lot.SourceJobs)
		evidenceCount += len(lot.Evidence)
		if lot.Kind == Hangar {
			hangarCount++
		}
	}
	a := &queueSupplyAllocator{
		lots:                  make([]queueSupplyLot, 0, len(lots)),
		hangarOrder:           make([]int, 0, hangarCount),
		productionOrder:       make([]int, 0, len(lots)-hangarCount),
		remainingByType:       make(map[int64]int64),
		hangarRemainingByType: make(map[int64]int64),
	}
	sourceLots := make([]StockConversionSource, 0, sourceLotCount)
	sourceJobs := make([]ProductionConversionSource, 0, sourceJobCount)
	evidence := make([]SupplyEvidence, 0, evidenceCount)
	poolTotals := make(map[projectionPoolKey]int64)
	for i, lot := range lots {
		cloned := lot
		if n := len(lot.SourceLots); n > 0 {
			start := len(sourceLots)
			sourceLots = append(sourceLots, lot.SourceLots...)
			cloned.SourceLots = sourceLots[start:len(sourceLots):len(sourceLots)]
		} else {
			cloned.SourceLots = nil
		}
		if n := len(lot.SourceJobs); n > 0 {
			start := len(sourceJobs)
			sourceJobs = append(sourceJobs, lot.SourceJobs...)
			cloned.SourceJobs = sourceJobs[start:len(sourceJobs):len(sourceJobs)]
		} else {
			cloned.SourceJobs = nil
		}
		if n := len(lot.Evidence); n > 0 {
			start := len(evidence)
			evidence = append(evidence, lot.Evidence...)
			cloned.Evidence = evidence[start:len(evidence):len(evidence)]
		} else {
			cloned.Evidence = nil
		}
		a.lots = append(a.lots, queueSupplyLot{
			lot:             cloned,
			initial:         lot.Quantity,
			remaining:       lot.Quantity,
			sortSourceLotID: firstSourceLotID(cloned),
			sortSourceJobID: firstSourceJobID(cloned),
		})
		if lot.Kind == Hangar {
			a.hangarOrder = append(a.hangarOrder, i)
		} else {
			a.productionOrder = append(a.productionOrder, i)
		}
		total, err := checkedAdd(a.remainingByType[lot.TypeID], lot.Quantity)
		if err != nil {
			return nil, fmt.Errorf("supply quantity overflow for type %d", lot.TypeID)
		}
		a.remainingByType[lot.TypeID] = total
		if lot.Kind == Hangar {
			hangarTotal, err := checkedAdd(a.hangarRemainingByType[lot.TypeID], lot.Quantity)
			if err != nil {
				return nil, fmt.Errorf("hangar quantity overflow for type %d", lot.TypeID)
			}
			a.hangarRemainingByType[lot.TypeID] = hangarTotal
		}
		key := projectionPoolKey{TypeID: lot.TypeID, LocationID: lot.LocationID, Kind: lot.Kind}
		poolTotal, err := checkedAdd(poolTotals[key], lot.Quantity)
		if err != nil {
			return nil, fmt.Errorf("supply pool overflow for type %d at location %d", key.TypeID, key.LocationID)
		}
		poolTotals[key] = poolTotal
	}
	// Canonical same-input/same-result ordering: hangar lots by location,
	// owner, hangar/division and source; incoming lots by ETA then stable job ID.
	slices.SortStableFunc(a.hangarOrder, func(li, lj int) int {
		la, lb := &a.lots[li], &a.lots[lj]
		return compareHangarLotOrder(la.lot, lb.lot, la.sortSourceLotID, lb.sortSourceLotID)
	})
	slices.SortStableFunc(a.productionOrder, func(li, lj int) int {
		la, lb := &a.lots[li], &a.lots[lj]
		return compareProductionLotOrder(la.lot, lb.lot, la.sortSourceJobID, lb.sortSourceJobID)
	})
	a.hangarIndex = make(map[int64]*queueSupplyTypeIndex)
	for _, idx := range a.hangarOrder {
		appendTypeIndex(a.hangarIndex, a.lots[idx].lot, idx)
	}
	a.productionIndex = make(map[int64]*queueSupplyTypeIndex)
	for _, idx := range a.productionOrder {
		appendTypeIndex(a.productionIndex, a.lots[idx].lot, idx)
	}
	poolKeys := make([]projectionPoolKey, 0, len(poolTotals))
	for key := range poolTotals {
		poolKeys = append(poolKeys, key)
	}
	sort.Slice(poolKeys, func(i, j int) bool {
		return lessProjectionPoolKey(poolKeys[i], poolKeys[j])
	})
	a.pool = make([]queueSupplyPoolState, len(poolKeys))
	a.poolByKey = make(map[projectionPoolKey]int, len(poolKeys))
	for i, key := range poolKeys {
		initial := poolTotals[key]
		a.pool[i] = queueSupplyPoolState{key: key, initial: initial, remaining: initial}
		a.poolByKey[key] = i
	}
	for i := range a.lots {
		lot := &a.lots[i].lot
		key := projectionPoolKey{TypeID: lot.TypeID, LocationID: lot.LocationID, Kind: lot.Kind}
		a.lots[i].poolIdx = a.poolByKey[key]
	}
	return a, nil
}

// cloneHangarOnly returns an independent snapshot of remaining physical stock.
// Stock-only Finish evaluation never mutates the real queue pool and never
// considers incoming production. The snapshot shares immutable lot metadata
// and records only sparse per-lot physical quantity deviations.
func (a *queueSupplyAllocator) cloneHangarOnly() *queueSupplyAllocator {
	base := a.base
	if base == nil {
		base = a
	}
	out := &queueSupplyAllocator{
		base:            base,
		remainingByType: make(map[int64]int64, len(a.remainingByType)),
	}
	if a.base == nil {
		for typeID, qty := range a.hangarRemainingByType {
			out.remainingByType[typeID] = qty
		}
	} else {
		for typeID, qty := range a.remainingByType {
			out.remainingByType[typeID] = qty
		}
	}
	if len(a.overlay) > 0 {
		out.overlay = make(map[int]int64, len(a.overlay))
		for idx, rem := range a.overlay {
			if base.lots[idx].lot.Kind != Hangar {
				continue
			}
			out.overlay[idx] = rem
		}
		if len(out.overlay) == 0 {
			out.overlay = nil
		}
	}
	return out
}

// cloneWithIncoming returns an independent snapshot of all current supply,
// including incoming production lots, for one saved plan calculation. Its
// allocations and job marks stay in the clone, while prior-use job history
// from earlier queued jobs remains visible to reservation provenance. The
// base live allocator must not be mutated while the clone is in use.
func (a *queueSupplyAllocator) cloneWithIncoming() *queueSupplyAllocator {
	base := a
	if a.base != nil {
		base = a.base
	}
	out := &queueSupplyAllocator{
		base:                  base,
		fullBase:              true,
		poolByKey:             base.poolByKey,
		remainingByType:       make(map[int64]int64, len(a.remainingByType)),
		hangarRemainingByType: make(map[int64]int64, len(a.hangarRemainingByType)),
	}
	for typeID, qty := range a.remainingByType {
		out.remainingByType[typeID] = qty
	}
	for typeID, qty := range a.hangarRemainingByType {
		out.hangarRemainingByType[typeID] = qty
	}
	if len(a.overlay) > 0 {
		out.overlay = make(map[int]int64, len(a.overlay))
		for idx, rem := range a.overlay {
			out.overlay[idx] = rem
		}
	}
	if len(a.poolOverlay) > 0 {
		out.poolOverlay = make(map[int]int64, len(a.poolOverlay))
		for idx, rem := range a.poolOverlay {
			out.poolOverlay[idx] = rem
		}
	}
	return out
}

func (a *queueSupplyAllocator) remainingAt(idx int) int64 {
	if a.base != nil {
		if rem, ok := a.overlay[idx]; ok {
			return rem
		}
		return a.base.lots[idx].initial
	}
	return a.lots[idx].remaining
}

func (a *queueSupplyAllocator) consume(idx int, qty int64) {
	if a.base != nil {
		if a.overlay == nil {
			a.overlay = make(map[int]int64)
		}
		a.overlay[idx] = a.remainingAt(idx) - qty
		lot := &a.base.lots[idx].lot
		a.remainingByType[lot.TypeID] -= qty
		if a.fullBase {
			if a.hangarRemainingByType != nil && lot.Kind == Hangar {
				a.hangarRemainingByType[lot.TypeID] -= qty
			}
			poolIdx := a.base.lots[idx].poolIdx
			if a.poolOverlay == nil {
				a.poolOverlay = make(map[int]int64)
			}
			a.poolOverlay[poolIdx] = a.poolRemainingAt(poolIdx) - qty
		}
		return
	}
	state := &a.lots[idx]
	state.remaining -= qty
	if a.overlay == nil {
		a.overlay = make(map[int]int64)
	}
	a.overlay[idx] = state.remaining
	if state.lot.Kind == Hangar {
		a.hangarRemainingByType[state.lot.TypeID] -= qty
	}
	a.remainingByType[state.lot.TypeID] -= qty
	a.pool[state.poolIdx].remaining -= qty
}

func (a *queueSupplyAllocator) indexFor(kind SupplyKind, typeID int64) *queueSupplyTypeIndex {
	if a.base != nil {
		if a.fullBase {
			if kind == Hangar {
				return a.base.hangarIndex[typeID]
			}
			return a.base.productionIndex[typeID]
		}
		if kind != Hangar {
			return nil
		}
		return a.base.hangarIndex[typeID]
	}
	if kind == Hangar {
		return a.hangarIndex[typeID]
	}
	return a.productionIndex[typeID]
}

func (a *queueSupplyAllocator) usedByJobsAt(idx int) []int64 {
	if a.base != nil {
		if a.fullBase {
			if jobs, ok := a.usedByJobs[idx]; ok {
				return jobs
			}
			return a.base.usedByJobsAt(idx)
		}
		return a.usedByJobs[idx]
	}
	return a.lots[idx].usedByJobs
}

func (a *queueSupplyAllocator) markUsedByJob(idx int, jobID int64) {
	if a.base != nil {
		jobs := a.usedByJobs[idx]
		if a.fullBase && len(jobs) == 0 {
			if baseJobs := a.base.usedByJobsAt(idx); len(baseJobs) > 0 {
				jobs = append([]int64(nil), baseJobs...)
			}
		}
		if len(jobs) == 0 || jobs[len(jobs)-1] != jobID {
			jobs = append(jobs, jobID)
		}
		if a.usedByJobs == nil {
			a.usedByJobs = make(map[int][]int64)
		}
		a.usedByJobs[idx] = jobs
		return
	}
	state := &a.lots[idx]
	if len(state.usedByJobs) == 0 || state.usedByJobs[len(state.usedByJobs)-1] != jobID {
		state.usedByJobs = append(state.usedByJobs, jobID)
	}
}

func (a *queueSupplyAllocator) poolCount() int {
	if a.fullBase {
		return len(a.base.pool)
	}
	return len(a.pool)
}

func (a *queueSupplyAllocator) poolAt(idx int) queueSupplyPoolState {
	if a.fullBase {
		pool := a.base.pool[idx]
		if rem, ok := a.poolOverlay[idx]; ok {
			pool.remaining = rem
		}
		return pool
	}
	return a.pool[idx]
}

func (a *queueSupplyAllocator) poolRemainingAt(idx int) int64 {
	if a.fullBase {
		if rem, ok := a.poolOverlay[idx]; ok {
			return rem
		}
		return a.base.pool[idx].remaining
	}
	return a.pool[idx].remaining
}

func priorJobID(usedByJobs []int64, jobID int64) int64 {
	for i := len(usedByJobs) - 1; i >= 0; i-- {
		if usedByJobs[i] != jobID {
			return usedByJobs[i]
		}
	}
	return 0
}

func (a *queueSupplyAllocator) remainingType(typeID int64) int64 {
	return a.remainingByType[typeID]
}

type planAllocationDemand struct {
	ProductID             int64
	Quantity              int64
	DestinationSiteID     int64
	DestinationLocationID int64
	ConsumerKey           string
	StepKey               string
	TargetIDs             []int64
	TargetOrder           int64
	SkipHangar            bool
	Science               bool
}

type planAllocationResult struct {
	AllocatedHangar   int64
	AllocatedIncoming int64
	Remaining         int64
}

type planAllocationSummary struct {
	Requested         int64
	AllocatedHangar   int64
	AllocatedIncoming int64
	Remaining         int64
	LeftInPool        int64
	Results           []planAllocationResult
	Consumers         []StepDemandQuantities
}

func sourceIDForLot(lot SupplyLot) int64 {
	if lot.Kind == Production {
		return firstSourceJobID(lot)
	}
	if len(lot.SourceLots) > 0 {
		var best int64
		for _, source := range lot.SourceLots {
			if source.LotID <= 0 {
				continue
			}
			if best == 0 || source.LotID < best {
				best = source.LotID
			}
		}
		if best > 0 {
			return best
		}
	}
	if lot.HangarID > 0 {
		return lot.HangarID
	}
	return lot.LocationID
}

func reservationFor(jobID int64, priorJobID int64, demand planAllocationDemand, lot SupplyLot, qty int64) QueueReservation {
	destLoc := demand.DestinationLocationID
	needsShipping := destLoc <= 0 || lot.LocationID != destLoc
	siteID := lot.SiteID
	if siteID <= 0 {
		siteID = lot.LocationID
	}
	return QueueReservation{
		JobID:                 jobID,
		PriorJobID:            priorJobID,
		StepKey:               demand.StepKey,
		ConsumerKey:           demand.ConsumerKey,
		TargetIDs:             append([]int64(nil), demand.TargetIDs...),
		TypeID:                demand.ProductID,
		Quantity:              qty,
		SourceKind:            lot.Kind,
		SourceID:              sourceIDForLot(lot),
		SourceLocationID:      lot.LocationID,
		SourceSiteID:          siteID,
		DestinationSiteID:     demand.DestinationSiteID,
		DestinationLocationID: destLoc,
		NeedsShipping:         needsShipping,
		LocationUnknown:       destLoc <= 0,
		OwnerKind:             lot.OwnerKind,
		OwnerID:               lot.OwnerID,
		HangarID:              lot.HangarID,
		DivisionID:            lot.DivisionID,
		Converted:             lot.Converted,
		Category:              lot.Category,
		SourceLots:            append([]StockConversionSource(nil), lot.SourceLots...),
		SourceJobs:            append([]ProductionConversionSource(nil), lot.SourceJobs...),
		Evidence:              append([]SupplyEvidence(nil), lot.Evidence...),
		ETA:                   lot.ETA,
	}
}

func (a *queueSupplyAllocator) allocateFromLots(indices []int, jobID int64, demand *planAllocationDemand, result *planAllocationResult, kind SupplyKind, skipLocation int64, record bool, reservations *[]QueueReservation) {
	lots := a.lots
	if a.base != nil {
		lots = a.base.lots
	}
	for _, li := range indices {
		if result.Remaining == 0 {
			return
		}
		remaining := a.remainingAt(li)
		if remaining <= 0 {
			continue
		}
		lot := lots[li].lot
		if skipLocation > 0 && lot.LocationID == skipLocation {
			continue
		}
		qty := result.Remaining
		if remaining < qty {
			qty = remaining
		}
		var prevJobID int64
		if record {
			prevJobID = priorJobID(a.usedByJobsAt(li), jobID)
		}
		a.consume(li, qty)
		result.Remaining -= qty
		if kind == Hangar {
			result.AllocatedHangar += qty
		} else {
			result.AllocatedIncoming += qty
		}
		if record {
			*reservations = append(*reservations, reservationFor(jobID, prevJobID, *demand, lot, qty))
			a.markUsedByJob(li, jobID)
		}
	}
}

// allocateDemands reserves supply for one demand group. Local hangar is
// consumed across all demands first, then remote hangar, then local incoming
// and remote incoming (ETA then stable job ID), matching the queue contract.
// Demand ordering is supplied by the caller (target order then logical step
// key) and the phase loop makes local consumers inside the group take their
// local units before anything is shipped elsewhere.
func (a *queueSupplyAllocator) allocateDemands(jobID int64, demands []planAllocationDemand, record bool) ([]planAllocationResult, []QueueReservation, error) {
	results := make([]planAllocationResult, len(demands))
	for i, d := range demands {
		if d.ProductID <= 0 || d.Quantity < 0 || d.DestinationSiteID < 0 || d.DestinationLocationID < 0 {
			return nil, nil, fmt.Errorf("invalid allocation demand %d", i)
		}
		results[i].Remaining = d.Quantity
	}
	var reservations []QueueReservation
	for phase := 0; phase < 4; phase++ {
		kind := Hangar
		local := true
		switch phase {
		case 0:
			kind, local = Hangar, true
		case 1:
			kind, local = Hangar, false
		case 2:
			kind, local = Production, true
		case 3:
			kind, local = Production, false
		}
		for di := range demands {
			d := &demands[di]
			if kind == Hangar && d.SkipHangar {
				continue
			}
			result := &results[di]
			if result.Remaining == 0 {
				continue
			}
			index := a.indexFor(kind, d.ProductID)
			if index == nil {
				continue
			}
			destLoc := d.DestinationLocationID
			if local {
				if destLoc <= 0 {
					continue
				}
				a.allocateFromLots(index.byLocation[destLoc], jobID, d, result, kind, 0, record, &reservations)
				continue
			}
			a.allocateFromLots(index.all, jobID, d, result, kind, destLoc, record, &reservations)
		}
	}
	return results, reservations, nil
}

// planSupplyPolicy binds one expansion pass to a mutable allocation pool and
// collects per-step quantities plus (for live) positive reservations.
type planSupplyPolicy struct {
	allocator          *queueSupplyAllocator
	jobID              int64
	targetMode         string
	siteLocations      map[int64]int64
	recordReservations bool
	stats              map[string]*stepSupplyStat
	stepConfigs        map[string]planConfig
	bought             map[int64]BoughtQuantities
	reservations       []QueueReservation
}

func (p *planSupplyPolicy) setConfig(key string, cfg planConfig) {
	if p == nil {
		return
	}
	if p.stepConfigs == nil {
		p.stepConfigs = make(map[string]planConfig)
	}
	p.stepConfigs[key] = cfg
}

type stepSupplyStat struct {
	StepKey           string
	Requested         int64
	AllocatedHangar   int64
	AllocatedIncoming int64
	Remaining         int64
	Runs              int64
	Output            int64
	BatchExcess       int64
	Lines             int64
	LineRuns          []int64
	LeftInPool        int64
	Consumers         []StepDemandQuantities
}

func (p *planSupplyPolicy) locationFor(siteID int64) int64 {
	if p == nil || siteID <= 0 {
		return 0
	}
	if loc := p.siteLocations[siteID]; loc > 0 {
		return loc
	}
	return 0
}

func (p *planSupplyPolicy) rootSkipHangar() bool {
	return p != nil && p.targetMode == ProjectionModeBuildNew
}

func noSupplySummary(demands []planAllocationDemand) planAllocationSummary {
	var summary planAllocationSummary
	for _, d := range demands {
		summary.Requested += d.Quantity
		summary.Remaining += d.Quantity
		summary.Results = append(summary.Results, planAllocationResult{Remaining: d.Quantity})
		summary.Consumers = append(summary.Consumers, StepDemandQuantities{
			ConsumerKey: d.ConsumerKey, TargetIDs: append([]int64(nil), d.TargetIDs...),
			DestinationSiteID: d.DestinationSiteID, DestinationLocationID: d.DestinationLocationID,
			Requested: d.Quantity, Remaining: d.Quantity, Science: d.Science,
		})
	}
	return summary
}

func (p *planSupplyPolicy) allocateDemands(demands []planAllocationDemand) (planAllocationSummary, error) {
	if p == nil || p.allocator == nil {
		return noSupplySummary(demands), nil
	}
	results, reservations, err := p.allocator.allocateDemands(p.jobID, demands, p.recordReservations)
	if err != nil {
		return planAllocationSummary{}, err
	}
	var summary planAllocationSummary
	summary.Results = results
	for i, d := range demands {
		r := results[i]
		consumer := StepDemandQuantities{
			ConsumerKey: d.ConsumerKey, TargetIDs: append([]int64(nil), d.TargetIDs...),
			DestinationSiteID: d.DestinationSiteID, DestinationLocationID: d.DestinationLocationID,
			Requested: d.Quantity, AllocatedHangar: r.AllocatedHangar,
			AllocatedIncoming: r.AllocatedIncoming, Remaining: r.Remaining,
			Science: d.Science,
		}
		if summary.Requested, err = checkedAdd(summary.Requested, d.Quantity); err != nil {
			return planAllocationSummary{}, fmt.Errorf("allocation requested overflow")
		}
		if summary.AllocatedHangar, err = checkedAdd(summary.AllocatedHangar, r.AllocatedHangar); err != nil {
			return planAllocationSummary{}, fmt.Errorf("allocation hangar overflow")
		}
		if summary.AllocatedIncoming, err = checkedAdd(summary.AllocatedIncoming, r.AllocatedIncoming); err != nil {
			return planAllocationSummary{}, fmt.Errorf("allocation incoming overflow")
		}
		if summary.Remaining, err = checkedAdd(summary.Remaining, r.Remaining); err != nil {
			return planAllocationSummary{}, fmt.Errorf("allocation remaining overflow")
		}
		summary.Consumers = append(summary.Consumers, consumer)
	}
	if p.recordReservations {
		p.reservations = append(p.reservations, reservations...)
	}
	var productID int64
	if len(demands) > 0 {
		productID = demands[0].ProductID
	}
	summary.LeftInPool = p.allocator.remainingType(productID)
	return summary, nil
}

func (p *planSupplyPolicy) allocateDemandsForBought(productID int64, demands []planAllocationDemand) (planAllocationSummary, error) {
	summary, err := p.allocateDemands(demands)
	if err != nil || p == nil {
		return summary, err
	}
	if p.bought == nil {
		p.bought = make(map[int64]BoughtQuantities)
	}
	row := p.bought[productID]
	row.TypeID = productID
	if row.Requested, err = checkedAdd(row.Requested, summary.Requested); err != nil {
		return planAllocationSummary{}, fmt.Errorf("bought requested overflow")
	}
	if row.AllocatedHangar, err = checkedAdd(row.AllocatedHangar, summary.AllocatedHangar); err != nil {
		return planAllocationSummary{}, fmt.Errorf("bought hangar overflow")
	}
	if row.AllocatedIncoming, err = checkedAdd(row.AllocatedIncoming, summary.AllocatedIncoming); err != nil {
		return planAllocationSummary{}, fmt.Errorf("bought incoming overflow")
	}
	if row.Allocated, err = checkedAdd(row.AllocatedHangar, row.AllocatedIncoming); err != nil {
		return planAllocationSummary{}, fmt.Errorf("bought allocated overflow")
	}
	if row.Remaining, err = checkedAdd(row.Remaining, summary.Remaining); err != nil {
		return planAllocationSummary{}, fmt.Errorf("bought remaining overflow")
	}
	row.LeftInPool = summary.LeftInPool
	row.Consumers = append(row.Consumers, summary.Consumers...)
	p.bought[productID] = row
	return summary, nil
}

func (p *planSupplyPolicy) setStat(key string, summary planAllocationSummary, runs, output, lines int64, lineRuns []int64) {
	if p == nil {
		return
	}
	if p.stats == nil {
		p.stats = make(map[string]*stepSupplyStat)
	}
	excess := int64(0)
	if output >= summary.Remaining {
		excess = output - summary.Remaining
	}
	p.stats[key] = &stepSupplyStat{
		StepKey:           key,
		Requested:         summary.Requested,
		AllocatedHangar:   summary.AllocatedHangar,
		AllocatedIncoming: summary.AllocatedIncoming,
		Remaining:         summary.Remaining,
		Runs:              runs,
		Output:            output,
		BatchExcess:       excess,
		Lines:             lines,
		LineRuns:          append([]int64(nil), lineRuns...),
		LeftInPool:        summary.LeftInPool,
		Consumers:         append([]StepDemandQuantities(nil), summary.Consumers...),
	}
}
