package pipeline

import (
	"reflect"
	"testing"
)

func TestAllocatePrioritizesLocalAcrossJobAndCarriesQueue(t *testing.T) {
	lots := []Lot{{1, 10, Hangar, 100}, {1, 20, Hangar, 150}, {1, 10, Production, 100}}
	demand := []Demand{{1, 10, 200, false}, {1, 20, 200, false}}
	res, left, remaining, err := Allocate(demand, lots)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(left, []int64{0, 50}) {
		t.Fatalf("unfilled: %v", left)
	}
	want := []Reservation{{0, 0, 100, false}, {1, 1, 150, false}, {0, 2, 100, false}}
	if !reflect.DeepEqual(res, want) {
		t.Fatalf("reservations: %#v", res)
	}
	if lots[0].Quantity != 100 || remaining[0].Quantity != 0 {
		t.Fatal("inputs changed or stock not reserved")
	}
	_, next, _, err := Allocate([]Demand{{1, 10, 1, false}}, remaining)
	if err != nil || next[0] != 1 {
		t.Fatalf("next job: %v, %v", next, err)
	}
}

func TestAllocateBuildNewAndRemoteShipping(t *testing.T) {
	lots := []Lot{{1, 20, Hangar, 10}, {1, 20, Production, 3}}
	res, left, remaining, err := Allocate([]Demand{{1, 10, 8, true}}, lots)
	if err != nil || left[0] != 5 || remaining[0].Quantity != 10 ||
		!reflect.DeepEqual(res, []Reservation{{0, 1, 3, true}}) {
		t.Fatalf("got %v %v %v %v", res, left, remaining, err)
	}
	res, left, _, err = Allocate([]Demand{{1, 10, 8, false}}, lots)
	if err != nil || left[0] != 0 || len(res) != 1 || !res[0].NeedsShipping || res[0].Quantity != 8 {
		t.Fatalf("got %v %v %v", res, left, err)
	}
}

func TestStockCoverageExcludesProductionAndRequiresCompleteSnapshot(t *testing.T) {
	demands := []Demand{{1, 10, 10, true}}
	lots := []Lot{{1, 20, Hangar, 7}, {1, 10, Production, 50}}
	left, err := StockCoverage(demands, lots, true)
	if err != nil || !reflect.DeepEqual(left, []int64{3}) {
		t.Fatalf("coverage: %v, %v", left, err)
	}
	if _, err := StockCoverage(demands, lots, false); err == nil {
		t.Fatal("incomplete stock must not qualify")
	}
}

func TestStockCoverageUsesOnlyStockLeftAfterEarlierJob(t *testing.T) {
	lots := []Lot{{1, 20, Hangar, 250}, {1, 10, Production, 100}}
	_, _, remaining, err := Allocate([]Demand{{1, 10, 200, false}}, lots)
	if err != nil {
		t.Fatal(err)
	}
	left, err := StockCoverage([]Demand{{1, 10, 200, false}}, remaining, true)
	if err != nil || !reflect.DeepEqual(left, []int64{150}) {
		t.Fatalf("stock-only after earlier reservation: %v, %v", left, err)
	}
	// The projection does not consume the remaining 50 physical units.
	if remaining[0].Quantity != 50 {
		t.Fatalf("coverage mutated stock: %+v", remaining)
	}
}
