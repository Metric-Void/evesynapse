package marketmaintenance

import (
	"testing"

	"evesynapse/internal/esi"
)

func TestCalculate(t *testing.T) {
	orders := []esi.MarketOrder{
		{OrderID: 1, TypeID: 34, LocationID: 10, Price: 12, VolumeRemain: 4},
		{OrderID: 2, TypeID: 34, LocationID: 10, Price: 10, VolumeRemain: 3},
		{OrderID: 3, TypeID: 34, LocationID: 10, Price: 10, VolumeRemain: 5},
		{OrderID: 4, TypeID: 34, LocationID: 11, SystemID: 20, Price: 9, VolumeRemain: 99},
		{OrderID: 7, TypeID: 34, LocationID: 12, SystemID: 21, Price: 8, VolumeRemain: 100},
		{OrderID: 5, TypeID: 34, LocationID: 10, Price: 1, VolumeRemain: 100, IsBuyOrder: true},
		{OrderID: 6, TypeID: 35, LocationID: 10, Price: 1, VolumeRemain: 100},
	}
	got := Calculate(34, 10, 20, 20, orders, orders, map[int64]bool{1: true, 2: true})
	if got != (Stock{Ours: 7, Others: 5, Shortfall: 8, OurOrders: 2, OtherOrders: 1, Lowest: 10, OurLowest: 10, Beaten: "system"}) {
		t.Fatalf("got %+v", got)
	}
	got = Calculate(34, 10, 20, 1, orders, orders, map[int64]bool{1: true})
	if got != (Stock{Ours: 4, Others: 8, OurOrders: 1, OtherOrders: 2, Lowest: 10, OurLowest: 12, Beaten: "station"}) {
		t.Fatalf("competitor has lowest: %+v", got)
	}
	got = Calculate(34, 10, 20, 20, orders, orders[4:5], map[int64]bool{1: true, 2: true})
	if got.Beaten != "region" {
		t.Fatalf("region undercut: %+v", got)
	}
	got = Calculate(34, 10, 20, 20, orders, nil, map[int64]bool{2: true})
	if got.Beaten != "" || got.OurLowest != got.Lowest {
		t.Fatalf("tied local lowest: %+v", got)
	}
	got = Calculate(999, 10, 20, 5, orders, orders, nil)
	if got != (Stock{Shortfall: 5}) {
		t.Fatalf("empty market: %+v", got)
	}
}
