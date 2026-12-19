package pipeline

import (
	"testing"

	"evesynapse/internal/esi"
)

func TestProductionLotsSelectionStatusAndRecipe(t *testing.T) {
	base := esi.IndustryJob{JobID: 1, InstallerID: 100, BlueprintTypeID: 10, ProductTypeID: 20, ActivityID: 9, Status: "active", Runs: 3, OutputLocationID: 500}
	jobs := esi.IndustryJobs{base}
	ready, paused, delivered, unselected, wrong := base, base, base, base, base
	ready.JobID, ready.Status = 2, "ready"
	paused.JobID, paused.Status = 3, "paused"
	delivered.JobID, delivered.Status = 4, "delivered"
	unselected.JobID, unselected.InstallerID = 5, 200
	wrong.JobID, wrong.ActivityID = 6, 1
	jobs = append(jobs, ready, paused, delivered, unselected, wrong)
	lots, missing, err := ProductionLots(jobs, map[int64]bool{100: true},
		map[int64]ProductionRecipe{10: {BlueprintID: 10, ProductID: 20, PerRun: 5, Reaction: true}},
		map[int64]int64{500: 600})
	if err != nil || len(lots) != 2 || lots[0].Lot.Quantity != 15 || lots[0].Lot.LocationID != 600 ||
		len(missing) != 2 || missing[0] != 3 || missing[1] != 6 {
		t.Fatalf("lots %+v unavailable %v err %v", lots, missing, err)
	}
	if _, _, err := ProductionLots(append(jobs, base), map[int64]bool{100: true}, nil, nil); err == nil {
		t.Fatal("duplicate selected job accepted")
	}
}
