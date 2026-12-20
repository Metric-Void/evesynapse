package pipeline

import "testing"

func TestSuggestedSplitRemainderCountFirst(t *testing.T) {
	cases := []struct {
		name      string
		runs, cap int64
		want      string
	}{
		{"five batches of ten", 50, 10, "5*10"},
		{"exact batches", 320, 80, "4*80"},
		{"batches plus remainder", 330, 80, "4*80+10"},
		{"three hundred at forty", 300, 40, "7*40+20"},
		{"single chunk at cap", 10, 10, "10"},
		{"single chunk below cap", 10, 40, "10"},
		{"cap larger than runs", 50, 100, "50"},
		{"no cap non-positive", 50, 0, "50"},
		{"no cap negative", 50, -1, "50"},
		{"zero runs", 0, 40, "0"},
		{"zero runs no cap", 0, 0, "0"},
		{"negative runs", -5, 40, "0"},
		{"one full batch plus remainder", 15, 10, "10+5"},
		{"two full batches plus remainder", 25, 10, "2*10+5"},
		{"cap of one", 5, 1, "5*1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SuggestedSplit(tc.runs, tc.cap); got != tc.want {
				t.Fatalf("SuggestedSplit(%d, %d) = %q, want %q", tc.runs, tc.cap, got, tc.want)
			}
		})
	}
}

func netRow(t *testing.T, rows []NetRequirement, typeID int64) NetRequirement {
	t.Helper()
	for _, row := range rows {
		if row.TypeID == typeID {
			return row
		}
	}
	t.Fatalf("type %d missing from net requirements %+v", typeID, rows)
	return NetRequirement{}
}

// A 50-run production job, or any partition, order or location of production
// lots totalling 700, aggregates to the same remaining quantity and suggestion.
func TestNetSuggestedSplitAggregatesProductionWithoutJobMapping(t *testing.T) {
	recipes := []Recipe{{ProductID: 1, Output: 1}}
	variants := []struct {
		name string
		lots []Lot
	}{
		{
			name: "single production lot",
			lots: []Lot{
				{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 200},
				{TypeID: 1, LocationID: 10, Kind: Production, Quantity: 700},
			},
		},
		{
			name: "fourteen fifty-run jobs",
			lots: func() []Lot {
				lots := []Lot{{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 200}}
				for i := 0; i < 14; i++ {
					lots = append(lots, Lot{TypeID: 1, LocationID: 10, Kind: Production, Quantity: 50})
				}
				return lots
			}(),
		},
		{
			name: "reordered remote and local jobs",
			lots: func() []Lot {
				lots := []Lot{
					{TypeID: 1, LocationID: 22, Kind: Production, Quantity: 150},
					{TypeID: 1, LocationID: 11, Kind: Production, Quantity: 200},
					{TypeID: 1, LocationID: 22, Kind: Hangar, Quantity: 100},
					{TypeID: 1, LocationID: 10, Kind: Production, Quantity: 250},
					{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 100},
					{TypeID: 1, LocationID: 11, Kind: Production, Quantity: 100},
				}
				return lots
			}(),
		},
	}
	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			rows, _, _, err := Net([]Ingredient{{1, 1200}}, recipes, variant.lots, 10, false)
			if err != nil {
				t.Fatal(err)
			}
			row := netRow(t, rows, 1)
			if row.Stock != 200 || row.InProduction != 700 || row.Remaining != 300 ||
				row.Runs != 300 || row.Produced != 300 {
				t.Fatalf("net requirement = %+v, want stock 200 production 700 remaining/runs 300", row)
			}
			if got := row.SuggestedSplit(40); got != "7*40+20" {
				t.Fatalf("suggested split = %q, want %q", got, "7*40+20")
			}
			if got := SuggestedSplit(row.Runs, 40); got != "7*40+20" {
				t.Fatalf("package split = %q, want %q", got, "7*40+20")
			}
		})
	}
}

func TestNetSuggestedSplitZeroRemaining(t *testing.T) {
	recipes := []Recipe{{ProductID: 1, Output: 1}}
	rows, _, _, err := Net([]Ingredient{{1, 1200}}, recipes, []Lot{
		{TypeID: 1, LocationID: 10, Kind: Hangar, Quantity: 200},
		{TypeID: 1, LocationID: 10, Kind: Production, Quantity: 1000},
	}, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	row := netRow(t, rows, 1)
	if row.Stock != 200 || row.InProduction != 1000 || row.Remaining != 0 ||
		row.Runs != 0 || row.Produced != 0 {
		t.Fatalf("fully covered requirement = %+v", row)
	}
	if got := row.SuggestedSplit(40); got != "0" {
		t.Fatalf("zero remaining split = %q, want 0", got)
	}
	if got := row.SuggestedSplit(0); got != "0" {
		t.Fatalf("zero remaining uncapped split = %q, want 0", got)
	}
}

func TestNetSuggestedSplitUsesNormalizedRunsForNonUnitYield(t *testing.T) {
	recipes := []Recipe{{ProductID: 2, Output: 10}}
	lots := []Lot{
		{TypeID: 2, LocationID: 10, Kind: Hangar, Quantity: 200},
		{TypeID: 2, LocationID: 10, Kind: Production, Quantity: 700},
	}
	t.Run("exact output multiple", func(t *testing.T) {
		rows, _, _, err := Net([]Ingredient{{2, 1200}}, recipes, lots, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		row := netRow(t, rows, 2)
		if row.Remaining != 300 || row.Runs != 30 || row.Produced != 300 {
			t.Fatalf("non-unit yield requirement = %+v, want remaining 300 runs 30 produced 300", row)
		}
		if got := row.SuggestedSplit(8); got != "3*8+6" {
			t.Fatalf("non-unit yield split = %q, want %q", got, "3*8+6")
		}
		if got := row.SuggestedSplit(0); got != "30" {
			t.Fatalf("non-unit yield uncapped split = %q, want 30", got)
		}
	})
	t.Run("rounded up to whole run", func(t *testing.T) {
		rows, _, _, err := Net([]Ingredient{{2, 1205}}, recipes, lots, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		row := netRow(t, rows, 2)
		if row.Remaining != 305 || row.Runs != 31 || row.Produced != 310 {
			t.Fatalf("rounded non-unit yield requirement = %+v, want remaining 305 runs 31 produced 310", row)
		}
		if got := row.SuggestedSplit(8); got != "3*8+7" {
			t.Fatalf("rounded non-unit yield split = %q, want %q", got, "3*8+7")
		}
	})
}
