package app

import (
	"testing"

	"evesynapse/internal/esi"
)

func TestFoldCorpAssetValues(t *testing.T) {
	items := []esi.Asset{
		{ItemID: 1, TypeID: 27, LocationID: 60003760, LocationType: "station", LocationFlag: "OfficeFolder", Quantity: 1},
		{ItemID: 2, TypeID: 100, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG1", Quantity: 1},
		{ItemID: 3, TypeID: 101, LocationID: 2, LocationType: "item", LocationFlag: "Cargo", Quantity: 4},
		{ItemID: 4, TypeID: 102, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG2", Quantity: 3},
		{ItemID: 5, TypeID: 103, LocationID: 1, LocationType: "item", LocationFlag: "Unknown", Quantity: 1},
	}
	mark := func(it esi.Asset) (float64, bool) {
		switch it.TypeID {
		case 100:
			return 10, true
		case 101:
			return 2, true
		default:
			return 0, false
		}
	}
	bid := func(it esi.Asset) (float64, bool) {
		p, ok := mark(it)
		return p / 2, ok
	}
	rows := foldCorpAssetValues(items, mark, bid)
	byDivision := make(map[string]struct {
		value                 float64
		buy                   float64
		priced, stacks, items int64
	})
	for _, row := range rows {
		byDivision[row.Division] = struct {
			value                 float64
			buy                   float64
			priced, stacks, items int64
		}{row.EstValue, row.ValueBuy, row.PricedStacks, row.TotalStacks, row.TotalItems}
	}
	if len(rows) != 2 || byDivision["1"].value != 18 || byDivision["1"].buy != 9 ||
		byDivision["1"].priced != 2 || byDivision["1"].stacks != 2 || byDivision["1"].items != 5 ||
		byDivision["2"].priced != 0 || byDivision["2"].stacks != 1 {
		t.Fatalf("unexpected fold: %+v", byDivision)
	}
}
