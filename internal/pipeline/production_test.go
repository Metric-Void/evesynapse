package pipeline

import (
	"testing"

	"evesynapse/internal/esi"
)

func TestProductionLotsSelectionStatusAndRecipe(t *testing.T) {
	base := esi.IndustryJob{JobID: 1, InstallerID: 100, BlueprintTypeID: 10, ProductTypeID: 20, ActivityID: 9, Status: "active", Runs: 3, OutputLocationID: 500}
	jobs := esi.IndustryJobs{base}
	ready, paused, delivered, cancelled, unselected, wrong := base, base, base, base, base, base
	ready.JobID, ready.Status = 2, "ready"
	paused.JobID, paused.Status, paused.Runs = 3, "paused", 2
	delivered.JobID, delivered.Status = 4, "delivered"
	cancelled.JobID, cancelled.Status = 5, "cancelled"
	unselected.JobID, unselected.InstallerID = 6, 200
	wrong.JobID, wrong.ActivityID = 7, 1
	jobs = append(jobs, ready, paused, delivered, cancelled, unselected, wrong)
	lots, missing, err := ProductionLots(jobs, map[int64]bool{100: true},
		map[int64]ProductionRecipe{10: {BlueprintID: 10, ProductID: 20, PerRun: 5, Reaction: true}},
		map[int64]int64{500: 600})
	if err != nil || len(lots) != 3 || lots[0].JobID != 1 || lots[0].Lot.Quantity != 15 ||
		lots[1].JobID != 2 || lots[1].Lot.Quantity != 15 ||
		lots[2].JobID != 3 || lots[2].Lot.Quantity != 10 ||
		lots[0].Lot.LocationID != 600 ||
		len(missing) != 1 || missing[0] != 7 {
		t.Fatalf("lots %+v unavailable %v err %v", lots, missing, err)
	}
	if _, _, err := ProductionLots(append(jobs, base), map[int64]bool{100: true}, nil, nil); err == nil {
		t.Fatal("duplicate selected job accepted")
	}
}

func TestProductionLotsPausedManufacturingAndReactionCompatibility(t *testing.T) {
	jobs := esi.IndustryJobs{
		{JobID: 11, InstallerID: 100, BlueprintTypeID: 30, ProductTypeID: 31, ActivityID: 1, Status: "paused", Runs: 2, OutputLocationID: 500},
		{JobID: 12, InstallerID: 100, BlueprintTypeID: 40, ProductTypeID: 41, ActivityID: 9, Status: "paused", Runs: 3, OutputLocationID: 500},
		{JobID: 13, InstallerID: 100, BlueprintTypeID: 40, ProductTypeID: 41, ActivityID: 11, Status: "paused", Runs: 1, OutputLocationID: 500},
		{JobID: 14, InstallerID: 100, BlueprintTypeID: 40, ProductTypeID: 41, ActivityID: 8, Status: "paused", Runs: 1, OutputLocationID: 500},
		{JobID: 15, InstallerID: 100, BlueprintTypeID: 30, ProductTypeID: 31, ActivityID: 1, Status: "reverted", Runs: 1, OutputLocationID: 500},
	}
	lots, missing, err := ProductionLots(jobs, map[int64]bool{100: true},
		map[int64]ProductionRecipe{
			30: {BlueprintID: 30, ProductID: 31, PerRun: 4},
			40: {BlueprintID: 40, ProductID: 41, PerRun: 50, Reaction: true},
		},
		map[int64]int64{500: 600})
	if err != nil || len(lots) != 3 ||
		lots[0].JobID != 11 || lots[0].Lot.TypeID != 31 || lots[0].Lot.Quantity != 8 ||
		lots[1].JobID != 12 || lots[1].Lot.TypeID != 41 || lots[1].Lot.Quantity != 150 ||
		lots[2].JobID != 13 || lots[2].Lot.TypeID != 41 || lots[2].Lot.Quantity != 50 ||
		len(missing) != 1 || missing[0] != 14 {
		t.Fatalf("paused compatibility lots=%+v missing=%v err=%v", lots, missing, err)
	}
}
