package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// pipelineCorporationJobs reads the full authorized corporation book, not
// only jobs installed by linked characters. The pipeline's future source
// selection must still filter installers and job states before allocation.
func (app *Application) pipelineCorporationJobs(ctx context.Context, userID, corporationID int64) (esi.IndustryJobs, time.Time, bool, error) {
	snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, corporationID, esi.SnapCorpIndustryJobs)
	if err != nil || !ok {
		return nil, time.Time{}, false, err
	}
	var jobs esi.IndustryJobs
	if err := json.Unmarshal(snap.Payload, &jobs); err != nil {
		return nil, time.Time{}, false, fmt.Errorf("decode corporation jobs: %w", err)
	}
	return jobs, snap.FetchedAt, true, nil
}

func (app *Application) pipelinePersonalJobs(ctx context.Context, userID, characterID int64) (db.Character, esi.IndustryJobs, time.Time, bool) {
	ch, err := app.queries.GetCharacter(ctx, characterID)
	if err != nil || ch.UserID != userID || (ch.LinkState != "" && ch.LinkState != "ok") ||
		!characterHasScope(ch, "esi-industry.read_character_jobs.v1") {
		return db.Character{}, nil, time.Time{}, false
	}
	state, detail, _ := app.corpKindState(ctx, characterID, esi.SnapIndustryJobs)
	if state == fetchStateRoleMissing || (state == fetchStateError && refusalDetail(detail)) {
		return db.Character{}, nil, time.Time{}, false
	}
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: characterID, Kind: esi.SnapIndustryJobs})
	var jobs esi.IndustryJobs
	if err != nil || json.Unmarshal([]byte(snap.Payload), &jobs) != nil || jobs == nil {
		return db.Character{}, nil, time.Time{}, false
	}
	return ch, jobs, snap.FetchedAt, true
}

// PipelineJobInstallers reads only account-authorized snapshots. Corporation
// installers need not be linked characters, but the reading character must
// have current verified access to that corporation's job snapshot.
func (app *Application) PipelineJobInstallers(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]module.PipelineInstaller, bool, error) {
	if userID <= 0 || ownerID <= 0 {
		return nil, false, nil
	}
	var jobs esi.IndustryJobs
	if corporate {
		var ok bool
		var err error
		jobs, _, ok, err = app.pipelineCorporationJobs(ctx, userID, ownerID)
		if err != nil || !ok {
			return nil, false, err
		}
	} else {
		ch, personal, _, ok := app.pipelinePersonalJobs(ctx, userID, ownerID)
		if !ok {
			return nil, false, nil
		}
		installer := module.PipelineInstaller{ID: ownerID, Name: ch.Name}
		jobIDs := map[int64]bool{}
		for _, job := range personal {
			if selectablePipelineJob(job) {
				if jobIDs[job.JobID] {
					return nil, false, fmt.Errorf("duplicate personal job ID")
				}
				jobIDs[job.JobID] = true
				installer.Jobs = append(installer.Jobs, module.PipelineJobOption{ID: job.JobID, ProductID: job.ProductTypeID, Status: job.Status})
			}
		}
		return []module.PipelineInstaller{installer}, true, nil
	}
	seen := map[int64]bool{}
	var out []module.PipelineInstaller
	for _, job := range jobs {
		if job.InstallerID <= 0 || !selectablePipelineJob(job) || seen[job.InstallerID] {
			continue
		}
		seen[job.InstallerID] = true
		name, _ := app.resolvedCharacterName(ctx, job.InstallerID)
		if name == "" {
			name = fmt.Sprintf("Pilot #%d", job.InstallerID)
		}
		out = append(out, module.PipelineInstaller{ID: job.InstallerID, Name: name})
	}
	byID := map[int64]int{}
	jobIDs := map[int64]bool{}
	for i := range out {
		byID[out[i].ID] = i
	}
	for _, job := range jobs {
		if i, ok := byID[job.InstallerID]; ok && selectablePipelineJob(job) {
			if jobIDs[job.JobID] {
				return nil, false, fmt.Errorf("duplicate corporation job ID")
			}
			jobIDs[job.JobID] = true
			out[i].Jobs = append(out[i].Jobs, module.PipelineJobOption{ID: job.JobID, ProductID: job.ProductTypeID, Status: job.Status})
		}
	}
	for i := range out {
		sort.Slice(out[i].Jobs, func(a, b int) bool { return out[i].Jobs[a].ID < out[i].Jobs[b].ID })
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || (out[i].Name == out[j].Name && out[i].ID < out[j].ID)
	})
	return out, true, nil
}

func selectablePipelineJob(job esi.IndustryJob) bool {
	return job.JobID > 0 && (job.Status == "active" || job.Status == "ready" || job.Status == "paused") &&
		(job.ActivityID == 1 || job.ActivityID == 9 || job.ActivityID == 11)
}

type pipelineSelectedJob struct {
	esi.IndustryJob
	Corporate         bool // present in at least one selected corporation snapshot
	SnapshotCorporate bool // owner kind for the chosen newest payload
	OwnerID           int64
	FetchedAt         time.Time
}

type pipelineJobSnapshot struct {
	Jobs     []pipelineSelectedJob
	Complete bool
	Oldest   time.Time
	Notes    []string
}

// pipelineSelectedJobs deduplicates selected personal and corporation job
// snapshots by ESI job ID, retaining the newest observation. It does not
// infer production quantities or alter user progress.
func (app *Application) pipelineSelectedJobs(ctx context.Context, userID int64) (pipelineJobSnapshot, error) {
	out := pipelineJobSnapshot{Complete: true}
	if userID <= 0 {
		return pipelineJobSnapshot{}, fmt.Errorf("invalid account")
	}
	type owner struct {
		kind string
		id   int64
	}
	selections := map[owner]map[int64]bool{}
	var owners []owner
	rows, err := app.pool.Query(ctx, `SELECT owner_kind,owner_id,installer_id FROM pipeline_job_sources WHERE user_id=$1 ORDER BY owner_kind,owner_id,installer_id`, userID)
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	for rows.Next() {
		var key owner
		var installer int64
		if err = rows.Scan(&key.kind, &key.id, &installer); err != nil {
			break
		}
		if selections[key] == nil {
			selections[key] = map[int64]bool{}
			owners = append(owners, key)
		}
		selections[key][installer] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	excluded := map[owner]map[int64]bool{}
	rows, err = app.pool.Query(ctx, `SELECT owner_kind,owner_id,job_id FROM pipeline_job_exclusions WHERE user_id=$1`, userID)
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	for rows.Next() {
		var key owner
		var jobID int64
		if err = rows.Scan(&key.kind, &key.id, &jobID); err != nil {
			break
		}
		if excluded[key] == nil {
			excluded[key] = map[int64]bool{}
		}
		excluded[key][jobID] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	seen := map[int64]int{}
	for _, owner := range owners {
		var jobs esi.IndustryJobs
		var at time.Time
		var ok bool
		if owner.kind == "corporation" {
			jobs, at, ok, err = app.pipelineCorporationJobs(ctx, userID, owner.id)
			if err != nil {
				return pipelineJobSnapshot{}, err
			}
		} else if owner.kind == "character" {
			_, jobs, at, ok = app.pipelinePersonalJobs(ctx, userID, owner.id)
		}
		if !ok {
			out.Complete = false
			out.Notes = append(out.Notes, fmt.Sprintf("%s %d job access or snapshot unavailable", owner.kind, owner.id))
			continue
		}
		if out.Oldest.IsZero() || at.Before(out.Oldest) {
			out.Oldest = at
		}
		for _, job := range jobs {
			installer := job.InstallerID
			if owner.kind == "character" && installer == 0 {
				installer = owner.id
			}
			if !selections[owner][installer] || excluded[owner][job.JobID] {
				continue
			}
			if job.JobID <= 0 {
				out.Complete = false
				out.Notes = append(out.Notes, fmt.Sprintf("%s %d has a job without an ID", owner.kind, owner.id))
				continue
			}
			entry := pipelineSelectedJob{IndustryJob: job, Corporate: owner.kind == "corporation", SnapshotCorporate: owner.kind == "corporation", OwnerID: owner.id, FetchedAt: at}
			entry.InstallerID = installer
			if i, exists := seen[job.JobID]; exists {
				corporate := out.Jobs[i].Corporate || entry.Corporate
				if entry.FetchedAt.After(out.Jobs[i].FetchedAt) {
					out.Jobs[i] = entry
				}
				out.Jobs[i].Corporate = corporate
			} else {
				seen[job.JobID] = len(out.Jobs)
				out.Jobs = append(out.Jobs, entry)
			}
		}
	}
	return out, nil
}
