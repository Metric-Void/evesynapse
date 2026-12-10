package app

import (
	"context"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

type myIndustryJobSnapshots struct {
	jobs     []scopedJob
	personal map[int64]econSectionState
	notes    []string
}

// myIndustryJobs is the single merged source for My Jobs and planner slot
// counts. The caller supplies this account's linked characters; readers
// outside the selected installer scope may still supply corporation jobs.
func (app *Application) myIndustryJobs(ctx context.Context, characters []db.Character, selected map[int64]db.Character) myIndustryJobSnapshots {
	out := myIndustryJobSnapshots{personal: map[int64]econSectionState{}}
	seen := map[int64]int{}
	for _, ch := range characters {
		if _, ok := selected[ch.CharacterID]; !ok {
			continue
		}
		var jobs esi.IndustryJobs
		state := app.econSection(ctx, ch.CharacterID, esi.SnapIndustryJobs, &jobs)
		out.personal[ch.CharacterID] = state
		for _, job := range jobs {
			out.jobs = appendMyJob(out.jobs, seen, scopedJob{IndustryJob: job, owner: ch, fetchedAt: state.FetchedAt})
		}
	}
	corpJobs, notes := app.myCorporationJobs(ctx, characters, selected)
	out.notes = notes
	for _, job := range corpJobs {
		out.jobs = appendMyJob(out.jobs, seen, job)
	}
	return out
}

// IndustryJobs exposes the shared source across the module boundary while
// enforcing account ownership of both the selected installers and readers.
func (app *Application) IndustryJobs(ctx context.Context, characterIDs []int64) module.IndustryJobsState {
	out := module.IndustryJobsState{
		ByCharacter: map[int64]esi.IndustryJobs{},
		Loaded:      map[int64]bool{},
	}
	if len(characterIDs) == 0 || app.userID(ctx) == 0 {
		return out
	}
	characters, err := app.queries.ListCharactersByUser(ctx, app.userID(ctx))
	if err != nil {
		out.Notes = append(out.Notes, "Could not load linked pilots; slot usage is unknown.")
		return out
	}
	wanted := map[int64]bool{}
	for _, id := range characterIDs {
		wanted[id] = true
	}
	selected := map[int64]db.Character{}
	for _, ch := range characters {
		if wanted[ch.CharacterID] {
			selected[ch.CharacterID] = ch
		}
	}
	merged := app.myIndustryJobs(ctx, characters, selected)
	out.Notes = merged.notes
	for _, ch := range characters {
		if _, ok := selected[ch.CharacterID]; !ok {
			continue
		}
		state := merged.personal[ch.CharacterID]
		out.Loaded[ch.CharacterID] = state.Loaded
		if !state.Loaded {
			note := state.Note
			if note == "" {
				note = "personal jobs are still syncing"
			}
			out.Notes = append(out.Notes, ch.Name+": "+note+". Slot usage may be incomplete.")
		}
	}
	for _, job := range merged.jobs {
		id := job.owner.CharacterID
		out.ByCharacter[id] = append(out.ByCharacter[id], job.IndustryJob)
		out.Loaded[id] = true
	}
	return out
}
