package pipeline

import (
	"fmt"
	"sort"
)

// SupplyKind distinguishes physical inventory from output not yet delivered.
type SupplyKind uint8

const (
	Hangar SupplyKind = iota + 1
	Production
)

// Lot retains the source location for transfer reporting. Callers are
// responsible for supplying only selected and authorized ESI sources.
type Lot struct {
	TypeID     int64
	LocationID int64
	Kind       SupplyKind
	Quantity   int64
}

// Demand is one item requirement at a destination. IgnoreFinalStock is
// appropriate only for final products of a Build new job.
type Demand struct {
	TypeID           int64
	LocationID       int64
	Quantity         int64
	IgnoreFinalStock bool
}

type Reservation struct {
	DemandIndex   int
	LotIndex      int
	Quantity      int64
	NeedsShipping bool
}

// Allocate reserves local stock, remote stock, local production, then remote
// production, across the whole job. Inputs are never modified. The returned
// remaining lots can be supplied to the next job in queue order.
func Allocate(demands []Demand, lots []Lot) ([]Reservation, []int64, []Lot, error) {
	remaining := append([]Lot(nil), lots...)
	unfilled := make([]int64, len(demands))
	for i, d := range demands {
		if d.TypeID <= 0 || d.LocationID <= 0 || d.Quantity < 0 {
			return nil, nil, nil, fmt.Errorf("invalid demand %d", i)
		}
		unfilled[i] = d.Quantity
	}
	for i, lot := range lots {
		if lot.TypeID <= 0 || lot.LocationID <= 0 || lot.Quantity < 0 || (lot.Kind != Hangar && lot.Kind != Production) {
			return nil, nil, nil, fmt.Errorf("invalid supply lot %d", i)
		}
	}
	// Within each priority phase, consume lots in a canonical order so the
	// result does not depend on the caller's supply slice order. Local phases
	// have one location; remote phases order by location then quantity, with
	// the original index only breaking ties between otherwise identical lots.
	lotOrder := make([]int, len(remaining))
	for i := range lotOrder {
		lotOrder[i] = i
	}
	sort.SliceStable(lotOrder, func(i, j int) bool {
		a, b := remaining[lotOrder[i]], remaining[lotOrder[j]]
		if a.LocationID != b.LocationID {
			return a.LocationID < b.LocationID
		}
		if a.Quantity != b.Quantity {
			return a.Quantity < b.Quantity
		}
		return lotOrder[i] < lotOrder[j]
	})
	var reservations []Reservation
	for _, kind := range []SupplyKind{Hangar, Production} {
		for _, local := range []bool{true, false} {
			for di, d := range demands {
				if kind == Hangar && d.IgnoreFinalStock {
					continue
				}
				for _, li := range lotOrder {
					lot := &remaining[li]
					if unfilled[di] == 0 {
						break
					}
					if lot.Kind != kind || lot.TypeID != d.TypeID || lot.Quantity == 0 || (lot.LocationID == d.LocationID) != local {
						continue
					}
					qty := min(unfilled[di], lot.Quantity)
					unfilled[di] -= qty
					lot.Quantity -= qty
					reservations = append(reservations, Reservation{di, li, qty, !local})
				}
			}
		}
	}
	return reservations, unfilled, remaining, nil
}

// StockCoverage projects coverage without reserving inventory or changing
// progress. Incomplete selected hangar snapshots must never justify a finish
// action. Production is excluded even when it is ready for delivery.
func StockCoverage(demands []Demand, lots []Lot, complete bool) ([]int64, error) {
	if !complete {
		return nil, fmt.Errorf("selected hangar snapshots are incomplete")
	}
	stock := make([]Lot, 0, len(lots))
	for _, lot := range lots {
		if lot.Kind == Hangar {
			stock = append(stock, lot)
		} else if lot.Kind != Production {
			return nil, fmt.Errorf("invalid supply kind")
		}
	}
	// A stock-only finish projection checks physical coverage regardless of
	// whether final stock was ignored by the normal Build new calculation.
	check := append([]Demand(nil), demands...)
	for i := range check {
		check[i].IgnoreFinalStock = false
	}
	_, unfilled, _, err := Allocate(check, stock)
	return unfilled, err
}
