package pipeline

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"
)

func cloneSupplyLotForReference(lot SupplyLot) SupplyLot {
	out := lot
	out.SourceLots = append([]StockConversionSource(nil), lot.SourceLots...)
	out.SourceJobs = append([]ProductionConversionSource(nil), lot.SourceJobs...)
	out.Evidence = append([]SupplyEvidence(nil), lot.Evidence...)
	return out
}

type referenceQueueLot struct {
	lot        SupplyLot
	initial    int64
	remaining  int64
	usedByJobs []int64
}

type referenceQueueAllocator struct {
	lots            []referenceQueueLot
	hangarOrder     []int
	productionOrder []int
}

func newReferenceQueueAllocator(lots []SupplyLot) (*referenceQueueAllocator, error) {
	a := &referenceQueueAllocator{}
	for i, lot := range lots {
		if lot.TypeID <= 0 || lot.LocationID <= 0 || lot.Quantity < 0 ||
			(lot.Kind != Hangar && lot.Kind != Production) {
			return nil, fmt.Errorf("invalid supply lot %d", i)
		}
		a.lots = append(a.lots, referenceQueueLot{
			lot: cloneSupplyLotForReference(lot), initial: lot.Quantity, remaining: lot.Quantity,
		})
		if lot.Kind == Hangar {
			a.hangarOrder = append(a.hangarOrder, i)
		} else {
			a.productionOrder = append(a.productionOrder, i)
		}
	}
	sort.SliceStable(a.hangarOrder, func(i, j int) bool {
		li, lj := a.hangarOrder[i], a.hangarOrder[j]
		return compareHangarLotOrder(a.lots[li].lot, a.lots[lj].lot,
			firstSourceLotID(a.lots[li].lot), firstSourceLotID(a.lots[lj].lot)) < 0
	})
	sort.SliceStable(a.productionOrder, func(i, j int) bool {
		li, lj := a.productionOrder[i], a.productionOrder[j]
		return compareProductionLotOrder(a.lots[li].lot, a.lots[lj].lot,
			firstSourceJobID(a.lots[li].lot), firstSourceJobID(a.lots[lj].lot)) < 0
	})
	return a, nil
}

func (a *referenceQueueAllocator) cloneHangarOnly() *referenceQueueAllocator {
	out := &referenceQueueAllocator{}
	for _, state := range a.lots {
		if state.lot.Kind != Hangar || state.remaining <= 0 {
			continue
		}
		lot := cloneSupplyLotForReference(state.lot)
		lot.Quantity = state.remaining
		idx := len(out.lots)
		out.lots = append(out.lots, referenceQueueLot{
			lot: lot, initial: state.remaining, remaining: state.remaining,
		})
		out.hangarOrder = append(out.hangarOrder, idx)
	}
	sort.SliceStable(out.hangarOrder, func(i, j int) bool {
		li, lj := out.hangarOrder[i], out.hangarOrder[j]
		return compareHangarLotOrder(out.lots[li].lot, out.lots[lj].lot,
			firstSourceLotID(out.lots[li].lot), firstSourceLotID(out.lots[lj].lot)) < 0
	})
	return out
}

func (a *referenceQueueAllocator) remainingType(typeID int64) int64 {
	var total int64
	for _, state := range a.lots {
		if state.lot.TypeID == typeID {
			total += state.remaining
		}
	}
	return total
}

func (a *referenceQueueAllocator) allocateDemands(jobID int64, demands []planAllocationDemand, record bool) ([]planAllocationResult, []QueueReservation, error) {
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

func queueProjectionEquivalenceSupply() []SupplyLot {
	baseTime := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	lots := make([]SupplyLot, 0, 240)
	for i := 0; i < 240; i++ {
		seed := i / 2
		typeID := int64(1 + seed%5)
		locationID := int64(10 + (seed%3)*100)
		quantity := int64(seed % 8)
		if seed%29 == 0 {
			quantity = 0
		}
		lot := SupplyLot{
			TypeID: typeID, LocationID: locationID, Quantity: quantity,
			SiteID: locationID,
		}
		if seed%5 == 0 {
			lot.Converted = true
			lot.Category = ReprocessingOre
		}
		if seed%2 == 0 {
			lot.Kind = Hangar
			if seed%3 == 0 {
				lot.OwnerKind = "character"
			} else if seed%3 == 1 {
				lot.OwnerKind = "corporation"
			} else {
				lot.OwnerKind = ""
			}
			lot.OwnerID = int64(seed % 3)
			lot.HangarID = int64(seed % 2)
			lot.DivisionID = int64(seed % 3)
			if seed%6 == 0 {
				lot.SourceLots = []StockConversionSource{
					{LotID: int64(7 - seed%4), Quantity: 1},
				}
			} else if seed%6 == 1 {
				lot.SourceLots = []StockConversionSource{
					{LotID: int64(9 - seed%5), Quantity: 1},
					{LotID: int64(2 + seed%4), Quantity: 2},
				}
			} else if seed%6 == 2 {
				lot.SourceLots = []StockConversionSource{{LotID: 0, Quantity: 1}}
			}
			lot.Evidence = []SupplyEvidence{{
				JobID: int64(i + 1), InstallerID: int64(i%4 + 1), Status: "hangar", EndDate: baseTime,
			}}
		} else {
			lot.Kind = Production
			if seed%4 != 0 {
				lot.ETA = baseTime.Add(time.Duration(seed%3) * time.Hour)
			}
			if seed%3 == 0 {
				lot.OwnerKind = "character"
				lot.OwnerID = int64(seed % 2)
			}
			if seed%7 == 0 {
				lot.SourceJobs = []ProductionConversionSource{{JobID: int64(20 - seed%4), Quantity: 1}}
			} else {
				lot.SourceJobs = []ProductionConversionSource{
					{JobID: int64(20 - seed%4), Quantity: 1},
					{JobID: int64(10 + seed%3), Quantity: 2},
				}
			}
			lot.Evidence = []SupplyEvidence{{
				JobID: int64(1000 + i), InstallerID: int64(i%5 + 1), Status: "active", EndDate: baseTime,
			}}
		}
		lots = append(lots, lot)
	}
	return lots
}

func queueProjectionEquivalenceJobs() [][]planAllocationDemand {
	jobs := make([][]planAllocationDemand, 0, 12)
	for j := 0; j < 12; j++ {
		var demands []planAllocationDemand
		for k := 0; k < 4; k++ {
			productID := int64(1 + (j*2+k)%5)
			destination := []int64{10, 110, 210, 0}[(j+k)%4]
			demands = append(demands, planAllocationDemand{
				ProductID:             productID,
				Quantity:              int64((j*3 + k*5) % 9),
				DestinationSiteID:     int64(50 + (j+k)%4),
				DestinationLocationID: destination,
				ConsumerKey:           fmt.Sprintf("target:%d:%d", j, k),
				StepKey:               fmt.Sprintf("step:%d:%d", j, k),
				TargetIDs:             []int64{int64(j*10 + k)},
				TargetOrder:           int64(j),
				SkipHangar:            k == 3 && j%3 == 0,
				Science:               k == 2 && j%2 == 0,
			})
		}
		jobs = append(jobs, demands)
	}
	return jobs
}

func TestQueueSupplyAllocatorMatchesReferenceAcrossJobs(t *testing.T) {
	lots := queueProjectionEquivalenceSupply()
	jobs := queueProjectionEquivalenceJobs()
	ref, err := newReferenceQueueAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	opt, err := newQueueSupplyAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	for j, demands := range jobs {
		jobID := int64(100 + j)
		refStock := ref.cloneHangarOnly()
		optStock := opt.cloneHangarOnly()
		stockRecord := j%4 == 0
		refResults, refReservations, refErr := refStock.allocateDemands(jobID, demands, stockRecord)
		optResults, optReservations, optErr := optStock.allocateDemands(jobID, demands, stockRecord)
		if fmt.Sprint(refErr) != fmt.Sprint(optErr) {
			t.Fatalf("job %d stock error = %v, want %v", jobID, optErr, refErr)
		}
		if !reflect.DeepEqual(optResults, refResults) {
			t.Fatalf("job %d stock results = %+v, want %+v", jobID, optResults, refResults)
		}
		if !reflect.DeepEqual(optReservations, refReservations) {
			t.Fatalf("job %d stock reservations differ:\nopt=%+v\nref=%+v", jobID, optReservations, refReservations)
		}
		if !stockRecord && len(optReservations) != 0 {
			t.Fatalf("job %d stock recorded reservations without recording: %+v", jobID, optReservations)
		}
		for typeID := int64(0); typeID <= 6; typeID++ {
			if got, want := optStock.remainingType(typeID), refStock.remainingType(typeID); got != want {
				t.Fatalf("job %d stock remainingType(%d) = %d, want %d", jobID, typeID, got, want)
			}
		}
		beforeLiveStock := map[int64]int64{}
		for typeID := int64(0); typeID <= 6; typeID++ {
			beforeLiveStock[typeID] = optStock.remainingType(typeID)
		}

		refResults, refReservations, refErr = ref.allocateDemands(jobID, demands, true)
		optResults, optReservations, optErr = opt.allocateDemands(jobID, demands, true)
		if fmt.Sprint(refErr) != fmt.Sprint(optErr) {
			t.Fatalf("job %d live error = %v, want %v", jobID, optErr, refErr)
		}
		if !reflect.DeepEqual(optResults, refResults) {
			t.Fatalf("job %d live results = %+v, want %+v", jobID, optResults, refResults)
		}
		if !reflect.DeepEqual(optReservations, refReservations) {
			t.Fatalf("job %d live reservations differ:\nopt=%+v\nref=%+v", jobID, optReservations, refReservations)
		}
		for typeID := int64(0); typeID <= 6; typeID++ {
			if got, want := opt.remainingType(typeID), ref.remainingType(typeID); got != want {
				t.Fatalf("job %d live remainingType(%d) = %d, want %d", jobID, typeID, got, want)
			}
			if got := optStock.remainingType(typeID); got != beforeLiveStock[typeID] {
				t.Fatalf("job %d live mutated stock-only snapshot type %d: %d -> %d", jobID, typeID, beforeLiveStock[typeID], got)
			}
		}
		if len(lots) != len(opt.lots) || len(lots) != len(ref.lots) {
			t.Fatalf("lot count changed")
		}
		for i := range lots {
			if got, want := opt.lots[i].remaining, ref.lots[i].remaining; got != want {
				t.Fatalf("job %d lot %d remaining = %d, want %d", jobID, i, got, want)
			}
			if opt.lots[i].remaining < 0 {
				t.Fatalf("job %d lot %d negative remaining %d", jobID, i, opt.lots[i].remaining)
			}
		}
	}
}

func TestQueueSupplyHangarOnlyOverlayIsIndependentSnapshot(t *testing.T) {
	lots := []SupplyLot{
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 5, SourceLots: []StockConversionSource{{LotID: 7, Quantity: 5}}},
		{TypeID: 1, LocationID: 20, Kind: Hangar, Quantity: 4},
		{TypeID: 1, LocationID: 10, Kind: Production, Quantity: 9,
			SourceJobs: []ProductionConversionSource{{JobID: 30, Quantity: 9}}},
	}
	allocator, err := newQueueSupplyAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := allocator.cloneHangarOnly()
	if snapshot.remainingType(1) != 9 {
		t.Fatalf("snapshot remaining = %d, want 9", snapshot.remainingType(1))
	}
	liveDemand := []planAllocationDemand{{
		ProductID: 1, Quantity: 7, DestinationSiteID: 1, DestinationLocationID: 10,
		ConsumerKey: "live",
	}}
	if _, _, err := allocator.allocateDemands(200, liveDemand, true); err != nil {
		t.Fatal(err)
	}
	if got := snapshot.remainingType(1); got != 9 {
		t.Fatalf("live allocation changed snapshot remaining = %d, want 9", got)
	}
	stockDemand := []planAllocationDemand{{
		ProductID: 1, Quantity: 6, DestinationSiteID: 1, DestinationLocationID: 20,
		ConsumerKey: "stock",
	}}
	results, _, err := snapshot.allocateDemands(201, stockDemand, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].AllocatedHangar != 6 || results[0].Remaining != 0 {
		t.Fatalf("snapshot allocation = %+v, want local 4 plus remote 2 hangar", results)
	}
	if got := snapshot.remainingType(1); got != 3 {
		t.Fatalf("snapshot remaining after stock pass = %d, want 3", got)
	}
	// Live consumed 7 hangar and kept all 9 incoming: 9+9-7 total remaining.
	if got := allocator.remainingType(1); got != 9+9-7 {
		t.Fatalf("snapshot allocation changed live remaining = %d, want %d", got, 9+9-7)
	}
}

func TestQueueSupplyAllocatorDoesNotAliasInputsOrOutputs(t *testing.T) {
	lots := []SupplyLot{
		{
			TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 10,
			OwnerKind: "character", OwnerID: 3, HangarID: 4, DivisionID: 2, SiteID: 10,
			SourceLots: []StockConversionSource{{LotID: 7, Quantity: 10}},
			Evidence:   []SupplyEvidence{{JobID: 1, InstallerID: 2, Status: "ok"}},
		},
		{
			TypeID: 1, LocationID: 10, Kind: Production, Quantity: 10,
			SourceJobs: []ProductionConversionSource{{JobID: 40, Quantity: 10}},
			Evidence:   []SupplyEvidence{{JobID: 40, InstallerID: 2, Status: "active"}},
		},
	}
	allocator, err := newQueueSupplyAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating the caller input after construction must not reach the allocator.
	lots[0].Quantity = 999
	lots[0].SourceLots[0].Quantity = 999
	lots[0].Evidence[0].Status = "mutated-input"
	lots[1].SourceJobs[0].JobID = 999
	lots[0] = SupplyLot{}

	targetIDs := []int64{8}
	demands := []planAllocationDemand{{
		ProductID: 1, Quantity: 2, DestinationSiteID: 1, DestinationLocationID: 10,
		ConsumerKey: "consumer", StepKey: "step", TargetIDs: targetIDs,
	}}
	_, reservations, err := allocator.allocateDemands(300, demands, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(reservations) != 1 {
		t.Fatalf("reservations = %+v", reservations)
	}
	first := reservations[0]
	if first.Quantity != 2 || len(first.SourceLots) != 1 || first.SourceLots[0].LotID != 7 ||
		first.SourceLots[0].Quantity != 10 || first.Evidence[0].Status != "ok" ||
		!reflect.DeepEqual(first.TargetIDs, []int64{8}) {
		t.Fatalf("reservation aliased mutable input = %+v", first)
	}
	// Mutating one output (and the demand's TargetIDs) must not affect future
	// reservations or the immutable pool.
	first.SourceLots[0].LotID = 777
	first.SourceLots[0].Quantity = 777
	first.Evidence[0].Status = "mutated-output"
	first.TargetIDs[0] = 777
	demands[0].TargetIDs[0] = 888

	_, reservations, err = allocator.allocateDemands(301, demands, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(reservations) != 1 {
		t.Fatalf("second reservations = %+v", reservations)
	}
	second := reservations[0]
	if second.SourceLots[0].LotID != 7 || second.SourceLots[0].Quantity != 10 ||
		second.Evidence[0].Status != "ok" || !reflect.DeepEqual(second.TargetIDs, []int64{888}) {
		t.Fatalf("second reservation aliased previous output = %+v", second)
	}
	if second.PriorJobID != 300 {
		t.Fatalf("second reservation prior job = %d, want 300", second.PriorJobID)
	}
}

func TestQueueSupplyAllocatorPrecomputedPoolBalancesIncludeUnused(t *testing.T) {
	lots := []SupplyLot{
		{TypeID: 2, LocationID: 20, Kind: Production, Quantity: 7},
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 5},
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 4},
		{TypeID: 1, LocationID: 30, Kind: Hangar, Quantity: 6}, // unused pool
		{TypeID: 1, LocationID: 10, Kind: Production, Quantity: 0},
	}
	allocator, err := newQueueSupplyAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := []projectionPoolKey{
		{TypeID: 1, LocationID: 10, Kind: Hangar},
		{TypeID: 1, LocationID: 10, Kind: Production},
		{TypeID: 1, LocationID: 30, Kind: Hangar},
		{TypeID: 2, LocationID: 20, Kind: Production},
	}
	if len(allocator.pool) != len(wantKeys) {
		t.Fatalf("pool count = %d, want %d", len(allocator.pool), len(wantKeys))
	}
	for i, key := range wantKeys {
		if allocator.pool[i].key != key {
			t.Fatalf("pool[%d] key = %+v, want %+v", i, allocator.pool[i].key, key)
		}
	}
	wantInitial := []int64{9, 0, 6, 7}
	for i, want := range wantInitial {
		if got := allocator.pool[i].initial; got != want {
			t.Fatalf("pool[%d] initial = %d, want %d", i, got, want)
		}
		if got := allocator.pool[i].remaining; got != want {
			t.Fatalf("pool[%d] remaining = %d, want %d", i, got, want)
		}
	}
	demands := []planAllocationDemand{{
		ProductID: 1, Quantity: 3, DestinationSiteID: 1, DestinationLocationID: 10,
		ConsumerKey: "c",
	}}
	if _, _, err := allocator.allocateDemands(400, demands, true); err != nil {
		t.Fatal(err)
	}
	wantRemaining := []int64{6, 0, 6, 7}
	for i, want := range wantRemaining {
		if got := allocator.pool[i].remaining; got != want {
			t.Fatalf("after allocation pool[%d] remaining = %d, want %d", i, got, want)
		}
	}
	if got := allocator.remainingType(1); got != 12 {
		t.Fatalf("remainingType(1) = %d, want 12", got)
	}
	if got := allocator.remainingType(2); got != 7 {
		t.Fatalf("remainingType(2) = %d, want 7", got)
	}
	// Consumed, unused (1/30/Hangar) and zero-initial pools all still conserve.
	priorUsed := map[projectionPoolKey]int64{
		{TypeID: 1, LocationID: 10, Kind: Hangar}: 3,
	}
	for _, pool := range allocator.pool {
		if pool.initial-priorUsed[pool.key] != pool.remaining {
			t.Fatalf("pool %+v does not conserve: initial=%d prior=%d remaining=%d", pool.key, pool.initial, priorUsed[pool.key], pool.remaining)
		}
	}
}

func TestQueueSupplyAllocatorRejectsOverflow(t *testing.T) {
	_, err := newQueueSupplyAllocator([]SupplyLot{
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: math.MaxInt64},
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 1},
	})
	if err == nil {
		t.Fatalf("expected overflow error for aggregated supply pool")
	}
	_, err = newQueueSupplyAllocator([]SupplyLot{
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: math.MaxInt64},
		{TypeID: 1, LocationID: 20, Kind: Hangar, Quantity: 1},
	})
	if err == nil {
		t.Fatalf("expected overflow error for aggregated supply type")
	}
	allocator, err := newQueueSupplyAllocator([]SupplyLot{
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	policy := &planSupplyPolicy{
		allocator: allocator, jobID: 1, targetMode: ProjectionModeStockTarget,
		siteLocations: map[int64]int64{1: 10}, recordReservations: true,
	}
	_, err = policy.allocateDemands([]planAllocationDemand{
		{ProductID: 1, Quantity: math.MaxInt64, DestinationSiteID: 1, DestinationLocationID: 10, ConsumerKey: "a"},
		{ProductID: 1, Quantity: 1, DestinationSiteID: 1, DestinationLocationID: 10, ConsumerKey: "b"},
	})
	if err == nil {
		t.Fatalf("expected allocation summary overflow error")
	}
}
