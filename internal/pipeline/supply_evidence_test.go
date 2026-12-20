package pipeline

import (
	"reflect"
	"testing"
	"time"
)

func TestAttachSupplyEvidenceOrdersJobsAndUsesLatestETA(t *testing.T) {
	settings := ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: true}
	t1 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)

	incoming := []ProductionLot{
		{JobID: 30, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 5}},
		{JobID: 10, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 5}},
	}
	converted, err := ConvertSupply(
		[]StockLot{{LotID: 1, OwnerKind: "character", OwnerID: 5, SiteID: 20, TypeID: 16667, Quantity: 7}},
		incoming, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	byJob := map[int64]SupplyEvidence{
		10: {JobID: 10, InstallerID: 100, Status: "active", EndDate: t1},
		30: {JobID: 30, InstallerID: 300, Status: "active", EndDate: t2},
		99: {JobID: 99, InstallerID: 900, Status: "active", EndDate: t3},
	}
	AttachSupplyEvidence(converted.Lots, byJob)

	var productionLots int
	for _, lot := range converted.Lots {
		if lot.Kind == Hangar {
			if len(lot.Evidence) != 0 || !lot.ETA.IsZero() {
				t.Fatalf("hangar lot gained evidence: %+v", lot)
			}
			continue
		}
		productionLots++
		if len(lot.SourceJobs) != 2 || lot.SourceJobs[0].JobID != 10 || lot.SourceJobs[1].JobID != 30 {
			t.Fatalf("source jobs = %+v", lot.SourceJobs)
		}
		want := []SupplyEvidence{
			{JobID: 10, InstallerID: 100, Status: "active", EndDate: t1},
			{JobID: 30, InstallerID: 300, Status: "active", EndDate: t2},
		}
		if !reflect.DeepEqual(lot.Evidence, want) {
			t.Fatalf("evidence = %+v, want %+v", lot.Evidence, want)
		}
		if !lot.ETA.Equal(t2) {
			t.Fatalf("eta = %v, want %v", lot.ETA, t2)
		}
	}
	if productionLots != 2 {
		t.Fatalf("production lots = %d, want 2", productionLots)
	}

	// Re-attaching replaces prior evidence and ignores unrelated jobs.
	lots := []SupplyLot{{Kind: Production, SourceJobs: []ProductionConversionSource{{JobID: 30, Quantity: 5}}}}
	AttachSupplyEvidence(lots, byJob)
	if len(lots[0].Evidence) != 1 || !reflect.DeepEqual(lots[0].Evidence[0], byJob[30]) || !lots[0].ETA.Equal(t2) {
		t.Fatalf("single-job evidence = %+v eta=%v", lots[0].Evidence, lots[0].ETA)
	}

	// Retained raw production lots still receive evidence for their job.
	settings.UnrefinedReactions = false
	raw, err := ConvertSupply(nil, incoming, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	AttachSupplyEvidence(raw.Lots, byJob)
	if len(raw.Lots) != 2 {
		t.Fatalf("raw lots = %+v", raw.Lots)
	}
	for _, lot := range raw.Lots {
		if len(lot.Evidence) != 1 || lot.Evidence[0].JobID != lot.SourceJobs[0].JobID {
			t.Fatalf("raw evidence = %+v", lot)
		}
	}
}

func TestSupplyEvidencePreservesPooledLatestEndDate(t *testing.T) {
	lots := []SupplyLot{
		{TypeID: 16667, LocationID: 10, Kind: Production, Converted: true,
			SourceJobs: []ProductionConversionSource{{JobID: 7, Quantity: 1}, {JobID: 2, Quantity: 1}}},
	}
	t1 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	byJob := map[int64]SupplyEvidence{
		2: {JobID: 2, InstallerID: 20, Status: "ready", EndDate: t1},
		7: {JobID: 7, InstallerID: 70, Status: "active", EndDate: t1.Add(-time.Hour)},
	}
	AttachSupplyEvidence(lots, byJob)
	if got := lots[0].Evidence; len(got) != 2 || got[0].JobID != 2 || got[1].JobID != 7 {
		t.Fatalf("ordered evidence = %+v", got)
	}
	if !lots[0].ETA.Equal(t1) {
		t.Fatalf("eta = %v, want %v", lots[0].ETA, t1)
	}
}
