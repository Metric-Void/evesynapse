package pipeline

import (
	"fmt"
	"sort"
)

// queueSupplyLot is one mutable quantity pool for a SupplyLot. Provenance and
// ETA stay on the immutable lot value; remaining is the only allocation state.
type queueSupplyLot struct {
	lot        SupplyLot
	initial    int64
	remaining  int64
	usedByJobs []int64
}

type queueSupplyAllocator struct {
	lots            []queueSupplyLot
	hangarOrder     []int
	productionOrder []int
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

func lessProductionLot(a, b SupplyLot, ai, bi int) bool {
	if a.ETA.IsZero() != b.ETA.IsZero() {
		return !a.ETA.IsZero() // known ETA before unknown
	}
	if !a.ETA.Equal(b.ETA) {
		return a.ETA.Before(b.ETA)
	}
	if ja, jb := firstSourceJobID(a), firstSourceJobID(b); ja != jb {
		return ja < jb
	}
	if a.LocationID != b.LocationID {
		return a.LocationID < b.LocationID
	}
	if a.OwnerKind != b.OwnerKind {
		return a.OwnerKind < b.OwnerKind
	}
	if a.OwnerID != b.OwnerID {
		return a.OwnerID < b.OwnerID
	}
	return ai < bi
}

func lessHangarLot(a, b SupplyLot, ai, bi int) bool {
	if a.LocationID != b.LocationID {
		return a.LocationID < b.LocationID
	}
	if a.OwnerKind != b.OwnerKind {
		return a.OwnerKind < b.OwnerKind
	}
	if a.OwnerID != b.OwnerID {
		return a.OwnerID < b.OwnerID
	}
	if a.HangarID != b.HangarID {
		return a.HangarID < b.HangarID
	}
	if a.DivisionID != b.DivisionID {
		return a.DivisionID < b.DivisionID
	}
	if la, lb := firstSourceLotID(a), firstSourceLotID(b); la != lb {
		return la < lb
	}
	return ai < bi
}

func newQueueSupplyAllocator(lots []SupplyLot) (*queueSupplyAllocator, error) {
	a := &queueSupplyAllocator{}
	for i, lot := range lots {
		if lot.TypeID <= 0 || lot.LocationID <= 0 || lot.Quantity < 0 ||
			(lot.Kind != Hangar && lot.Kind != Production) {
			return nil, fmt.Errorf("invalid supply lot %d", i)
		}
		a.lots = append(a.lots, queueSupplyLot{
			lot:       cloneSupplyLot(lot),
			initial:   lot.Quantity,
			remaining: lot.Quantity,
		})
		if lot.Kind == Hangar {
			a.hangarOrder = append(a.hangarOrder, i)
		} else {
			a.productionOrder = append(a.productionOrder, i)
		}
	}
	// Canonical same-input/same-result ordering: hangar lots by location,
	// owner, hangar/division and source; incoming lots by ETA then stable job ID.
	sort.SliceStable(a.hangarOrder, func(i, j int) bool {
		li, lj := a.hangarOrder[i], a.hangarOrder[j]
		return lessHangarLot(a.lots[li].lot, a.lots[lj].lot, li, lj)
	})
	sort.SliceStable(a.productionOrder, func(i, j int) bool {
		li, lj := a.productionOrder[i], a.productionOrder[j]
		return lessProductionLot(a.lots[li].lot, a.lots[lj].lot, li, lj)
	})
	return a, nil
}

func cloneSupplyLot(lot SupplyLot) SupplyLot {
	out := lot
	out.SourceLots = append([]StockConversionSource(nil), lot.SourceLots...)
	out.SourceJobs = append([]ProductionConversionSource(nil), lot.SourceJobs...)
	out.Evidence = append([]SupplyEvidence(nil), lot.Evidence...)
	return out
}

// cloneHangarOnly returns an independent snapshot of remaining physical stock.
// Stock-only Finish evaluation never mutates the real queue pool and never
// considers incoming production.
func (a *queueSupplyAllocator) cloneHangarOnly() *queueSupplyAllocator {
	out := &queueSupplyAllocator{}
	for _, state := range a.lots {
		if state.lot.Kind != Hangar || state.remaining <= 0 {
			continue
		}
		lot := cloneSupplyLot(state.lot)
		lot.Quantity = state.remaining
		idx := len(out.lots)
		out.lots = append(out.lots, queueSupplyLot{
			lot:       lot,
			initial:   state.remaining,
			remaining: state.remaining,
		})
		out.hangarOrder = append(out.hangarOrder, idx)
	}
	sort.SliceStable(out.hangarOrder, func(i, j int) bool {
		li, lj := out.hangarOrder[i], out.hangarOrder[j]
		return lessHangarLot(out.lots[li].lot, out.lots[lj].lot, li, lj)
	})
	return out
}

func (a *queueSupplyAllocator) remainingType(typeID int64) int64 {
	var total int64
	for _, state := range a.lots {
		if state.lot.TypeID == typeID {
			total += state.remaining
		}
	}
	return total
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
		order := a.hangarOrder
		if kind == Production {
			order = a.productionOrder
		}
		for di := range demands {
			d := demands[di]
			if kind == Hangar && d.SkipHangar {
				continue
			}
			if results[di].Remaining == 0 {
				continue
			}
			destLoc := d.DestinationLocationID
			for _, li := range order {
				if results[di].Remaining == 0 {
					break
				}
				state := &a.lots[li]
				if state.remaining <= 0 || state.lot.Kind != kind || state.lot.TypeID != d.ProductID {
					continue
				}
				isLocal := destLoc > 0 && state.lot.LocationID == destLoc
				if isLocal != local {
					continue
				}
				qty := min(results[di].Remaining, state.remaining)
				if qty <= 0 {
					continue
				}
				var priorJobID int64
				for i := len(state.usedByJobs) - 1; i >= 0; i-- {
					if state.usedByJobs[i] != jobID {
						priorJobID = state.usedByJobs[i]
						break
					}
				}
				state.remaining -= qty
				results[di].Remaining -= qty
				if kind == Hangar {
					results[di].AllocatedHangar += qty
				} else {
					results[di].AllocatedIncoming += qty
				}
				if record {
					reservations = append(reservations, reservationFor(jobID, priorJobID, d, state.lot, qty))
					if len(state.usedByJobs) == 0 || state.usedByJobs[len(state.usedByJobs)-1] != jobID {
						state.usedByJobs = append(state.usedByJobs, jobID)
					}
				}
			}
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
		summary.Requested += d.Quantity
		summary.AllocatedHangar += r.AllocatedHangar
		summary.AllocatedIncoming += r.AllocatedIncoming
		summary.Remaining += r.Remaining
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
	row.Requested += summary.Requested
	row.AllocatedHangar += summary.AllocatedHangar
	row.AllocatedIncoming += summary.AllocatedIncoming
	row.Allocated = row.AllocatedHangar + row.AllocatedIncoming
	row.Remaining += summary.Remaining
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
