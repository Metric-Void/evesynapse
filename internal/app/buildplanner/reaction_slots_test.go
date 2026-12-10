package buildplanner

import (
	"context"
	"testing"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
)

type reactionSlotDeps struct {
	module.Deps
	jobs module.IndustryJobsState
	ids  []int64
}

func (d *reactionSlotDeps) IndustryJobs(_ context.Context, ids []int64) module.IndustryJobsState {
	d.ids = ids
	return d.jobs
}

func TestPlanFreeReactionSlotsUsesMergedJobs(t *testing.T) {
	const pilot int64 = 42
	deps := &reactionSlotDeps{jobs: module.IndustryJobsState{
		Loaded: map[int64]bool{pilot: true},
		ByCharacter: map[int64]esi.IndustryJobs{pilot: {
			{JobID: 1, InstallerID: pilot, ActivityID: 11, Status: "active"},
			{JobID: 2, InstallerID: pilot, ActivityID: 9, Status: "ready"},
			{JobID: 3, InstallerID: pilot, ActivityID: 11, Status: "paused"},
			{JobID: 4, InstallerID: pilot, ActivityID: 11, Status: "delivered"},
			{JobID: 5, InstallerID: pilot, ActivityID: 1, Status: "active"},
		}},
	}}
	p := planner{deps: deps}
	chars := []db.Character{{CharacterID: pilot}}
	data := plannerScopeData{Skills: map[int64]map[int64]int{
		pilot: {reactionplan.MassReactionsSkill: 5, reactionplan.AdvancedMassReactionSkill: 4},
	}}
	free, total, known := p.planFreeReactionSlots(context.Background(), chars, data)
	if free != 7 || total != 10 || !known || len(deps.ids) != 1 || deps.ids[0] != pilot {
		t.Fatalf("free %d total %d known %v selected %v", free, total, known, deps.ids)
	}
	deps.jobs.Notes = []string{"Corporation jobs are unavailable."}
	_, _, known = p.planFreeReactionSlots(context.Background(), chars, data)
	if known {
		t.Fatal("partial job data advertised as known slot availability")
	}
	deps.jobs.Notes = nil
	deps.jobs.Loaded[pilot] = false
	_, _, known = p.planFreeReactionSlots(context.Background(), chars, data)
	if known {
		t.Fatal("missing job data advertised as known slot availability")
	}
}
