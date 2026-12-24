package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

// pipelineCorporationJobs reads the full authorized corporation book, not
// only jobs installed by linked characters. The pipeline's future source
// selection must still filter installers and job states before allocation.
func (app *Application) pipelineCorporationJobs(ctx context.Context, userID, corporationID int64) (esi.IndustryJobs, time.Time, bool, error) {
	snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, corporationID, esi.SnapCorpIndustryJobs)
	if err != nil || !ok {
		return nil, time.Time{}, false, err
	}
	jobs, err := app.pipelineJobSnapshotFromPayload(userID, true, corporationID, esi.SnapCorpIndustryJobs, snap.Payload)
	if err != nil {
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
	if err != nil {
		return db.Character{}, nil, time.Time{}, false
	}
	jobs, err := app.pipelineJobSnapshotFromPayload(userID, false, characterID, esi.SnapIndustryJobs, []byte(snap.Payload))
	if err != nil || jobs == nil {
		return db.Character{}, nil, time.Time{}, false
	}
	return ch, jobs, snap.FetchedAt, true
}

// PipelineJobInstallers reads only account-authorized snapshots. Corporation
// installers need not be linked characters, but the reading character must
// have current verified access to that corporation's job snapshot.
func (app *Application) PipelineJobInstallers(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]module.PipelineInstaller, bool, error) {
	installers, _, _, ok, err := app.pipelineJobFeed(ctx, userID, corporate, ownerID)
	return installers, ok, err
}

// PipelineJobFeed is the explicit metadata form of PipelineJobInstallers.
// It returns the verified snapshot timestamp and a feed notice even when the
// feed is verified and empty (and therefore has no installer entries).
func (app *Application) PipelineJobFeed(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]module.PipelineInstaller, time.Time, string, bool, error) {
	return app.pipelineJobFeed(ctx, userID, corporate, ownerID)
}

func (app *Application) pipelineJobFeed(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]module.PipelineInstaller, time.Time, string, bool, error) {
	if userID <= 0 || ownerID <= 0 {
		return nil, time.Time{}, "", false, nil
	}
	if corporate {
		jobs, at, ok, err := app.pipelineCorporationJobs(ctx, userID, ownerID)
		if err != nil || !ok {
			notice := ""
			if err == nil {
				notice = "Verified corporation job snapshot is unavailable; check access and sync."
			}
			return nil, time.Time{}, notice, false, err
		}
		if err := pipelineValidateJobFeed("corporation", ownerID, jobs); err != nil {
			return nil, time.Time{}, "Stored corporation job snapshot is invalid.", false, err
		}
		out, err := app.pipelineCorporateInstallers(ctx, jobs, at)
		if err != nil {
			return nil, time.Time{}, "Could not resolve stored corporation jobs.", false, err
		}
		notice := ""
		if len(out) == 0 {
			notice = "Verified snapshot has no active, ready or paused production jobs."
		}
		return out, at, notice, true, nil
	}
	ch, personal, at, ok := app.pipelinePersonalJobs(ctx, userID, ownerID)
	if !ok {
		return nil, time.Time{}, "Verified personal job snapshot is unavailable; relink this pilot with job access or wait for sync.", false, nil
	}
	if err := pipelineValidateJobFeed("character", ownerID, personal); err != nil {
		return nil, time.Time{}, "Stored personal job snapshot is invalid.", false, err
	}
	installer := module.PipelineInstaller{ID: ownerID, Name: ch.Name, FetchedAt: at}
	var selected esi.IndustryJobs
	for _, job := range personal {
		if selectablePipelineJob(job) {
			selected = append(selected, job)
		}
	}
	options, missing, err := app.pipelineJobOptions(ctx, selected)
	if err != nil {
		return nil, time.Time{}, "Could not resolve stored job metadata.", false, err
	}
	installer.Jobs = options
	if missing {
		installer.Notice = "Some job outputs are unavailable in the stored SDE."
	}
	notice := ""
	if len(options) == 0 {
		notice = "Verified snapshot has no active, ready or paused production jobs."
	}
	return []module.PipelineInstaller{installer}, at, notice, true, nil
}

func pipelineValidateJobFeed(ownerKind string, ownerID int64, jobs esi.IndustryJobs) error {
	seen := map[int64]bool{}
	for _, job := range jobs {
		if job.JobID > 0 {
			if seen[job.JobID] {
				return fmt.Errorf("duplicate %s job ID %d", ownerKind, job.JobID)
			}
			seen[job.JobID] = true
		}
		if ownerKind == "character" && job.InstallerID > 0 && job.InstallerID != ownerID {
			return fmt.Errorf("personal job %d has installer %d, want %d", job.JobID, job.InstallerID, ownerID)
		}
	}
	return nil
}

func (app *Application) pipelineCorporateInstallers(ctx context.Context, jobs esi.IndustryJobs, at time.Time) ([]module.PipelineInstaller, error) {
	byInstaller := map[int64]esi.IndustryJobs{}
	var order []int64
	for _, job := range jobs {
		if job.InstallerID <= 0 || !selectablePipelineJob(job) {
			continue
		}
		if _, exists := byInstaller[job.InstallerID]; !exists {
			order = append(order, job.InstallerID)
		}
		byInstaller[job.InstallerID] = append(byInstaller[job.InstallerID], job)
	}
	out := make([]module.PipelineInstaller, 0, len(order))
	for _, installerID := range order {
		name, _ := app.resolvedCharacterName(ctx, installerID)
		if name == "" {
			name = fmt.Sprintf("Pilot #%d", installerID)
		}
		options, missing, err := app.pipelineJobOptions(ctx, byInstaller[installerID])
		if err != nil {
			return nil, err
		}
		sort.Slice(options, func(i, j int) bool { return options[i].ID < options[j].ID })
		installer := module.PipelineInstaller{ID: installerID, Name: name, FetchedAt: at, Jobs: options}
		if missing {
			installer.Notice = "Some job outputs are unavailable in the stored SDE."
		}
		out = append(out, installer)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || (out[i].Name == out[j].Name && out[i].ID < out[j].ID)
	})
	return out, nil
}

func selectablePipelineJob(job esi.IndustryJob) bool {
	return job.JobID > 0 && (job.Status == "active" || job.Status == "ready" || job.Status == "paused") &&
		(job.ActivityID == 1 || job.ActivityID == 9 || job.ActivityID == 11)
}

func pipelineJobTerminalStatus(status string) bool {
	return status == "delivered" || status == "cancelled" || status == "reverted"
}

func pipelineJobStatusPriority(status string) int {
	switch {
	case pipelineJobTerminalStatus(status):
		return 4
	case status == "paused":
		return 3
	case status == "ready":
		return 2
	case status == "active":
		return 1
	default:
		return 0
	}
}

// pipelineJobObservationWins prefers newer evidence and, for equal snapshot
// times, terminal evidence over active/ready and paused over active.
func pipelineJobObservationWins(candidate, current pipelineSelectedJob) bool {
	if candidate.FetchedAt.After(current.FetchedAt) {
		return true
	}
	if candidate.FetchedAt.Equal(current.FetchedAt) {
		return pipelineJobStatusPriority(candidate.Status) > pipelineJobStatusPriority(current.Status)
	}
	return false
}

func pipelineJobRecipeMatches(job esi.IndustryJob, recipe pipeline.ProductionRecipe) bool {
	if recipe.BlueprintID != job.BlueprintTypeID || recipe.ProductID <= 0 || recipe.PerRun <= 0 {
		return false
	}
	if job.ProductTypeID != 0 && job.ProductTypeID != recipe.ProductID {
		return false
	}
	if recipe.Reaction {
		return job.ActivityID == 9 || job.ActivityID == 11
	}
	return job.ActivityID == 1
}

func pipelineJobOutputQuantity(job esi.IndustryJob, recipe pipeline.ProductionRecipe) (int64, bool) {
	if job.Runs <= 0 || recipe.PerRun <= 0 || job.Runs > math.MaxInt64/recipe.PerRun {
		return 0, false
	}
	return job.Runs * recipe.PerRun, true
}

func pipelineJobEndDate(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Time{}
}

func (app *Application) pipelineJobRecipes(ctx context.Context, jobs []esi.IndustryJob) (map[int64]pipeline.ProductionRecipe, error) {
	var ids []int64
	seen := map[int64]bool{}
	for _, job := range jobs {
		if job.BlueprintTypeID > 0 && !seen[job.BlueprintTypeID] {
			seen[job.BlueprintTypeID] = true
			ids = append(ids, job.BlueprintTypeID)
		}
	}
	if len(ids) == 0 {
		return map[int64]pipeline.ProductionRecipe{}, nil
	}
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	return pipeline.ProductionRecipes(ctx, tx, ids)
}

// pipelineJobOptions resolves only stored SDE and cached names. The real
// blueprint output and optional product_type_id agreement determine expected
// quantity; mismatches are rejected instead of guessed.
func (app *Application) pipelineJobOptions(ctx context.Context, jobs esi.IndustryJobs) ([]module.PipelineJobOption, bool, error) {
	recipes, err := app.pipelineJobRecipes(ctx, jobs)
	if err != nil {
		return nil, false, err
	}
	options := make([]module.PipelineJobOption, len(jobs))
	missing := false
	var productIDs, placeIDs []int64
	for i, job := range jobs {
		option := module.PipelineJobOption{
			ID: job.JobID, ProductID: job.ProductTypeID, Status: job.Status,
			FacilityID: job.FacilityID, OutputID: job.OutputLocationID,
			Runs: job.Runs, EndDate: pipelineJobEndDate(job.EndDate),
		}
		recipe, ok := recipes[job.BlueprintTypeID]
		if ok && pipelineJobRecipeMatches(job, recipe) {
			option.ProductID = recipe.ProductID
			if quantity, ok := pipelineJobOutputQuantity(job, recipe); ok {
				option.Quantity = quantity
			} else {
				missing = true
			}
		} else {
			missing = true
		}
		options[i] = option
		if option.ProductID > 0 {
			productIDs = append(productIDs, option.ProductID)
		}
		if option.FacilityID > 0 {
			placeIDs = append(placeIDs, option.FacilityID)
		}
		if option.OutputID > 0 {
			placeIDs = append(placeIDs, option.OutputID)
		}
	}
	typeNames := app.CachedTypeNames(ctx, productIDs)
	placeNames := map[int64]string{}
	for _, id := range placeIDs {
		if _, seen := placeNames[id]; seen {
			continue
		}
		name, _ := app.resolvedPlaceName(ctx, id)
		placeNames[id] = name
	}
	for i := range options {
		options[i].ProductName = typeNames[options[i].ProductID]
		options[i].FacilityName = placeNames[options[i].FacilityID]
		options[i].OutputName = placeNames[options[i].OutputID]
	}
	return options, missing, nil
}

type pipelineJobOwner struct {
	kind string
	id   int64
}

type pipelineJobRule struct {
	ownerKind   string
	ownerID     int64
	installerID int64
	facilityID  int64
	outputID    int64
	included    bool
}

func pipelineJobRuleSpecificity(rule pipelineJobRule) int {
	level := 0
	if rule.installerID > 0 {
		level = 1
	}
	if rule.facilityID > 0 || rule.outputID > 0 {
		level = 2
	}
	score := level * 100
	if rule.installerID > 0 {
		score++
	}
	if rule.facilityID > 0 {
		score += 2
	}
	if rule.outputID > 0 {
		score += 4
	}
	return score
}

func matchingPipelineJobRule(rules []pipelineJobRule, installerID, facilityID, outputID int64) (pipelineJobRule, bool) {
	var best pipelineJobRule
	bestScore := -1
	found := false
	for _, rule := range rules {
		if rule.installerID != 0 && rule.installerID != installerID {
			continue
		}
		if rule.facilityID != 0 && rule.facilityID != facilityID {
			continue
		}
		if rule.outputID != 0 && rule.outputID != outputID {
			continue
		}
		score := pipelineJobRuleSpecificity(rule)
		if !found || score > bestScore {
			best, bestScore, found = rule, score, true
		}
	}
	return best, found
}

func pipelineJobOccurrenceIncluded(
	owner pipelineJobOwner,
	job esi.IndustryJob,
	installerID int64,
	sources map[pipelineJobOwner]map[int64]bool,
	rules map[pipelineJobOwner][]pipelineJobRule,
	inclusions map[pipelineJobOwner]map[int64]bool,
	excludedJobs map[int64]bool,
) bool {
	if job.JobID > 0 && excludedJobs[job.JobID] {
		return false
	}
	if job.JobID > 0 && inclusions[owner][job.JobID] {
		return true
	}
	if rule, ok := matchingPipelineJobRule(rules[owner], installerID, job.FacilityID, job.OutputLocationID); ok {
		return rule.included
	}
	return sources[owner][installerID]
}

type pipelineSelectedJob struct {
	esi.IndustryJob
	Corporate         bool // present in at least one selected corporation snapshot
	SnapshotCorporate bool // owner kind for the chosen newest payload
	OwnerID           int64
	FetchedAt         time.Time
}

type pipelineJobSnapshot struct {
	Jobs           []pipelineSelectedJob
	ProductionLots []pipeline.ProductionLot
	Complete       bool
	Oldest         time.Time
	Notes          []string
	unavailable    []int64
}

// pipelineSelectedJobs deduplicates selected personal and corporation job
// snapshots by ESI job ID, retaining the newest observation. It does not
// infer production quantities or alter user progress.
func (app *Application) pipelineSelectedJobs(ctx context.Context, userID int64) (pipelineJobSnapshot, error) {
	return app.pipelineSelectedJobsWithAssets(ctx, userID, nil)
}

func (app *Application) pipelineSelectedJobsWithAssets(ctx context.Context, userID int64, requestAssets *pipelineRequestAssets) (pipelineJobSnapshot, error) {
	out := pipelineJobSnapshot{Complete: true}
	if userID <= 0 {
		return pipelineJobSnapshot{}, fmt.Errorf("invalid account")
	}
	sources := map[pipelineJobOwner]map[int64]bool{}
	rules := map[pipelineJobOwner][]pipelineJobRule{}
	inclusions := map[pipelineJobOwner]map[int64]bool{}
	candidates := map[pipelineJobOwner]bool{}
	var owners []pipelineJobOwner
	addOwner := func(owner pipelineJobOwner) {
		if owner.kind == "" || owner.id <= 0 || candidates[owner] {
			return
		}
		candidates[owner] = true
		owners = append(owners, owner)
	}
	rows, err := app.pool.Query(ctx, `SELECT owner_kind,owner_id,installer_id FROM pipeline_job_sources WHERE user_id=$1 ORDER BY owner_kind,owner_id,installer_id`, userID)
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	for rows.Next() {
		var owner pipelineJobOwner
		var installer int64
		if err = rows.Scan(&owner.kind, &owner.id, &installer); err != nil {
			break
		}
		if sources[owner] == nil {
			sources[owner] = map[int64]bool{}
		}
		sources[owner][installer] = true
		addOwner(owner)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	rows, err = app.pool.Query(ctx, `SELECT owner_kind,owner_id,installer_id,facility_id,output_id,included
		FROM pipeline_job_rules WHERE user_id=$1 ORDER BY owner_kind,owner_id,installer_id,facility_id,output_id`, userID)
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	for rows.Next() {
		var rule pipelineJobRule
		if err = rows.Scan(&rule.ownerKind, &rule.ownerID, &rule.installerID, &rule.facilityID, &rule.outputID, &rule.included); err != nil {
			break
		}
		owner := pipelineJobOwner{kind: rule.ownerKind, id: rule.ownerID}
		rules[owner] = append(rules[owner], rule)
		addOwner(owner)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	rows, err = app.pool.Query(ctx, `SELECT owner_kind,owner_id,job_id FROM pipeline_job_inclusions WHERE user_id=$1 ORDER BY owner_kind,owner_id,job_id`, userID)
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	for rows.Next() {
		var owner pipelineJobOwner
		var jobID int64
		if err = rows.Scan(&owner.kind, &owner.id, &jobID); err != nil {
			break
		}
		if inclusions[owner] == nil {
			inclusions[owner] = map[int64]bool{}
		}
		inclusions[owner][jobID] = true
		addOwner(owner)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	// Explicit per-job exclusions override rules and duplicate feed views.
	excludedJobs := map[int64]bool{}
	rows, err = app.pool.Query(ctx, `SELECT job_id FROM pipeline_job_exclusions WHERE user_id=$1`, userID)
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	for rows.Next() {
		var jobID int64
		if err = rows.Scan(&jobID); err != nil {
			break
		}
		if jobID > 0 {
			excludedJobs[jobID] = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return pipelineJobSnapshot{}, err
	}
	sort.Slice(owners, func(i, j int) bool {
		if owners[i].kind != owners[j].kind {
			return owners[i].kind < owners[j].kind
		}
		return owners[i].id < owners[j].id
	})
	seen := map[int64]int{}
	fetchedFeeds := map[pipelineJobOwner]pipelineJobFeedEntry{}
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
		if err := pipelineValidateJobFeed(owner.kind, owner.id, jobs); err != nil {
			return pipelineJobSnapshot{}, err
		}
		fetchedFeeds[owner] = pipelineJobFeedEntry{jobs: jobs, at: at}
		if out.Oldest.IsZero() || at.Before(out.Oldest) {
			out.Oldest = at
		}
		for _, job := range jobs {
			installer := job.InstallerID
			if owner.kind == "character" && installer == 0 {
				installer = owner.id
			}
			if !pipelineJobOccurrenceIncluded(owner, job, installer, sources, rules, inclusions, excludedJobs) {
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
				if pipelineJobObservationWins(entry, out.Jobs[i]) {
					out.Jobs[i] = entry
				}
				out.Jobs[i].Corporate = corporate
			} else {
				seen[job.JobID] = len(out.Jobs)
				out.Jobs = append(out.Jobs, entry)
			}
		}
	}
	if len(seen) > 0 {
		if err := app.applyUnselectedTerminalJobEvidence(ctx, userID, fetchedFeeds, seen, &out); err != nil {
			return pipelineJobSnapshot{}, err
		}
	}
	if err := app.fillPipelineProductionLotsWithAssets(ctx, userID, &out, requestAssets); err != nil {
		return pipelineJobSnapshot{}, err
	}
	return out, nil
}

type pipelineJobFeedEntry struct {
	jobs esi.IndustryJobs
	at   time.Time
}

// applyUnselectedTerminalJobEvidence lets a newer terminal observation in
// any other currently authorized feed suppress a stale active duplicate.
// Non-terminal observations from unselected feeds are never used, so they
// can never grant positive incoming credit.
func (app *Application) applyUnselectedTerminalJobEvidence(ctx context.Context, userID int64, fetchedFeeds map[pipelineJobOwner]pipelineJobFeedEntry, seen map[int64]int, out *pipelineJobSnapshot) error {
	owners := map[pipelineJobOwner]bool{}
	for owner := range fetchedFeeds {
		owners[owner] = true
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return err
	}
	for _, ch := range characters {
		owners[pipelineJobOwner{kind: "character", id: ch.CharacterID}] = true
	}
	links, err := app.queries.ListWorkingCharacterCorporationsByUser(ctx, userID)
	if err != nil {
		return err
	}
	for _, link := range links {
		owners[pipelineJobOwner{kind: "corporation", id: link.CorporationID}] = true
	}
	var ordered []pipelineJobOwner
	for owner := range owners {
		ordered = append(ordered, owner)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].kind != ordered[j].kind {
			return ordered[i].kind < ordered[j].kind
		}
		return ordered[i].id < ordered[j].id
	})
	for _, owner := range ordered {
		entry, loaded := fetchedFeeds[owner]
		jobs, at := entry.jobs, entry.at
		if !loaded {
			if owner.kind == "corporation" {
				var ok bool
				jobs, at, ok, err = app.pipelineCorporationJobs(ctx, userID, owner.id)
				if err != nil || !ok {
					continue
				}
			} else if owner.kind == "character" {
				var ok bool
				_, jobs, at, ok = app.pipelinePersonalJobs(ctx, userID, owner.id)
				if !ok {
					continue
				}
			} else {
				continue
			}
			if pipelineValidateJobFeed(owner.kind, owner.id, jobs) != nil {
				continue
			}
		}
		for _, job := range jobs {
			if job.JobID <= 0 || !pipelineJobTerminalStatus(job.Status) {
				continue
			}
			i, exists := seen[job.JobID]
			if !exists {
				continue
			}
			installer := job.InstallerID
			if owner.kind == "character" && installer == 0 {
				installer = owner.id
			}
			entry := pipelineSelectedJob{IndustryJob: job, Corporate: owner.kind == "corporation", SnapshotCorporate: owner.kind == "corporation", OwnerID: owner.id, FetchedAt: at}
			entry.InstallerID = installer
			if !pipelineJobObservationWins(entry, out.Jobs[i]) {
				continue
			}
			corporate := out.Jobs[i].Corporate
			out.Jobs[i] = entry
			out.Jobs[i].Corporate = corporate
		}
	}
	return nil
}

const pipelineUnresolvedSiteBase = int64(8_000_000_000_000_000_000)

func pipelineUnresolvedSite(jobID int64) int64 {
	if jobID > 0 && jobID <= math.MaxInt64-pipelineUnresolvedSiteBase {
		return pipelineUnresolvedSiteBase + jobID
	}
	return pipelineUnresolvedSiteBase
}

// pipelineStoredAssetIndex is best-effort, read-only support for resolving
// output locations that ESI reports as office or container item IDs. Failure
// to read a snapshot never grants or denies job access; it only leaves the
// output location unverified.
func (app *Application) pipelineStoredAssetIndex(ctx context.Context, userID int64, corporate bool, ownerID int64) map[int64]esi.Asset {
	var payload []byte
	kind := esi.SnapAssets
	if corporate {
		kind = esi.SnapCorpAssets
		snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, ownerID, esi.SnapCorpAssets)
		if err != nil || !ok {
			return nil
		}
		payload = snap.Payload
	} else {
		ch, err := app.queries.GetCharacter(ctx, ownerID)
		if err != nil || ch.UserID != userID || (ch.LinkState != "" && ch.LinkState != "ok") ||
			!characterHasScope(ch, "esi-assets.read_assets.v1") {
			return nil
		}
		state, detail, _ := app.corpKindState(ctx, ownerID, esi.SnapAssets)
		if state == fetchStateRoleMissing || (state == fetchStateError && refusalDetail(detail)) {
			return nil
		}
		snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ownerID, Kind: esi.SnapAssets})
		if err != nil {
			return nil
		}
		payload = []byte(snap.Payload)
	}
	cached, err := app.pipelineAssetSnapshotFromPayload(userID, corporate, ownerID, kind, payload)
	if err != nil {
		return nil
	}
	return pipelineAssetIndexFromItems(cached.items)
}

func pipelineAssetIndexFromItems(items []esi.Asset) map[int64]esi.Asset {
	byID := make(map[int64]esi.Asset, len(items))
	for _, item := range items {
		if item.ItemID > 0 {
			byID[item.ItemID] = item
		}
	}
	return byID
}

// pipelineJobAssetIndex prefers an authorized snapshot already read and
// decoded during this same request for the exact owner, and otherwise falls
// back to the standalone stored snapshot reader. It never retains the result
// beyond the caller.
func (app *Application) pipelineJobAssetIndex(ctx context.Context, userID int64, owner pipelineJobOwner, requestAssets *pipelineRequestAssets) map[int64]esi.Asset {
	corporate := owner.kind == "corporation"
	if items, _, ok := requestAssets.lookup(userID, corporate, owner.id); ok {
		return pipelineAssetIndexFromItems(items)
	}
	return app.pipelineStoredAssetIndex(ctx, userID, corporate, owner.id)
}

func pipelineAssetItemCollision(items []esi.Asset, candidates map[int64]bool) bool {
	if len(candidates) == 0 {
		return false
	}
	for _, item := range items {
		if item.ItemID > 0 && candidates[item.ItemID] {
			return true
		}
	}
	return false
}

// pipelineJobSiteIDs lists the positive location IDs a job site resolver may
// inspect for this owner kind.
func pipelineJobSiteIDs(job esi.IndustryJob) []int64 {
	return []int64{job.LocationID, job.OutputLocationID, job.FacilityID, job.StationID}
}

// pipelineJobSiteMetadataComplete reports whether every positive site ID on a
// job is independently known from stored metadata. Unknown IDs may be office
// or container item IDs and therefore require the owner's asset index.
func pipelineJobSiteMetadataComplete(job esi.IndustryJob, meta *pipelineSiteMetadata) bool {
	for _, id := range pipelineJobSiteIDs(job) {
		if id > 0 && !meta.known(id) {
			return false
		}
	}
	return true
}

type pipelineSiteMetadata struct {
	stations   map[int64]bool
	structures map[int64]bool
}

func (m *pipelineSiteMetadata) known(id int64) bool {
	return id > 0 && (m.stations[id] || m.structures[id])
}

func pipelineAssetRoot(item esi.Asset, byID map[int64]esi.Asset) (int64, string, bool) {
	cur := item
	seen := map[int64]bool{}
	for depth := 0; depth <= assetNestMax; depth++ {
		if cur.ItemID <= 0 || seen[cur.ItemID] {
			return 0, "", false
		}
		seen[cur.ItemID] = true
		if parent, ok := byID[cur.LocationID]; ok {
			if parent.ItemID == cur.ItemID {
				return 0, "", false
			}
			cur = parent
			continue
		}
		if cur.LocationID <= 0 {
			return 0, "", false
		}
		return cur.LocationID, cur.LocationType, true
	}
	return 0, "", false
}

func pipelineCollectAssetSites(assets map[int64]esi.Asset, candidates map[int64]bool, meta *pipelineSiteMetadata) {
	for _, item := range assets {
		rootID, rootType, ok := pipelineAssetRoot(item, assets)
		if !ok {
			continue
		}
		switch rootType {
		case "station":
			meta.stations[rootID] = true
		case "structure":
			meta.structures[rootID] = true
		default:
			candidates[rootID] = true
		}
	}
}

func pipelineAssetPhysicalSite(item esi.Asset, byID map[int64]esi.Asset, meta *pipelineSiteMetadata) (int64, bool) {
	rootID, rootType, ok := pipelineAssetRoot(item, byID)
	if !ok || rootID <= 0 {
		return 0, false
	}
	if meta.known(rootID) || rootType == "station" || rootType == "structure" {
		return rootID, true
	}
	return 0, false
}

// pipelineLoadSiteMetadata resolves station and structure IDs from stored,
// already-authorized metadata in bounded queries rather than guessing from
// numeric ID ranges or querying once per job.
func (app *Application) pipelineLoadSiteMetadata(ctx context.Context, userID int64, corpOwners map[pipelineJobOwner]bool, candidates map[int64]bool, meta *pipelineSiteMetadata) error {
	var ids []int64
	for id := range candidates {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if len(ids) > 0 {
		rows, err := app.pool.Query(ctx, `SELECT id,kind FROM (
			SELECT station_id AS id,'station' AS kind FROM sde_stations WHERE station_id=ANY($1::bigint[])
			UNION ALL
			SELECT structure_id,'structure' FROM structure_context WHERE structure_id=ANY($1::bigint[])
			UNION ALL
			SELECT structure_id,'structure' FROM structure_names WHERE structure_id=ANY($1::bigint[]) AND state=$2 AND name<>''
			UNION ALL
			SELECT structure_id,'structure' FROM public_structures WHERE structure_id=ANY($1::bigint[])
			UNION ALL
			SELECT structure_id,'structure' FROM user_industry_facilities WHERE user_id=$3 AND structure_id IS NOT NULL AND structure_id=ANY($1::bigint[])
		) sites`, ids, esi.StructureResolved, userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var kind string
			if err := rows.Scan(&id, &kind); err != nil {
				return err
			}
			if id <= 0 {
				continue
			}
			if kind == "station" {
				meta.stations[id] = true
			} else {
				meta.structures[id] = true
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for owner := range corpOwners {
		snap, ok, err := app.accountCorpSnapshotFor(ctx, userID, owner.id, esi.SnapCorpStructures)
		if err != nil || !ok {
			continue
		}
		var structures esi.CorpStructures
		if json.Unmarshal(snap.Payload, &structures) != nil {
			continue
		}
		for _, structure := range structures {
			if structure.StructureID > 0 {
				meta.structures[structure.StructureID] = true
			}
		}
	}
	return nil
}

// pipelineResolveJobSite prefers a corporation endpoint's explicit
// location_id, then a verified asset-root office/container resolution or
// independently known facility site. It never borrows a container/office ID
// as a station and never guesses a site from a numeric range.
func pipelineResolveJobSite(ownerKind string, job esi.IndustryJob, assets map[int64]esi.Asset, meta *pipelineSiteMetadata) (int64, bool) {
	try := func(id int64) (int64, bool) {
		if id <= 0 {
			return 0, false
		}
		if item, ok := assets[id]; ok {
			if site, ok := pipelineAssetPhysicalSite(item, assets, meta); ok {
				return site, true
			}
			// A known office/container item ID must never become a site.
			return 0, false
		}
		if meta.known(id) {
			return id, true
		}
		return 0, false
	}
	if ownerKind == "corporation" {
		if site, ok := try(job.LocationID); ok {
			return site, true
		}
	}
	if site, ok := try(job.OutputLocationID); ok {
		return site, true
	}
	if site, ok := try(job.FacilityID); ok {
		return site, true
	}
	if site, ok := try(job.StationID); ok {
		return site, true
	}
	if ownerKind != "corporation" {
		if site, ok := try(job.LocationID); ok {
			return site, true
		}
	}
	return 0, false
}

type pipelinePendingLot struct {
	job      pipelineSelectedJob
	owner    pipelineJobOwner
	recipe   pipeline.ProductionRecipe
	quantity int64
}

func (app *Application) fillPipelineProductionLotsWithAssets(ctx context.Context, userID int64, snapshot *pipelineJobSnapshot, requestAssets *pipelineRequestAssets) error {
	var jobs []esi.IndustryJob
	for _, selected := range snapshot.Jobs {
		jobs = append(jobs, selected.IndustryJob)
	}
	recipes, err := app.pipelineJobRecipes(ctx, jobs)
	if err != nil {
		return err
	}
	var pending []pipelinePendingLot
	var unavailable []int64
	for _, selected := range snapshot.Jobs {
		job := selected.IndustryJob
		if pipelineJobTerminalStatus(job.Status) {
			continue
		}
		if job.Status != "active" && job.Status != "ready" && job.Status != "paused" {
			unavailable = append(unavailable, job.JobID)
			continue
		}
		recipe, ok := recipes[job.BlueprintTypeID]
		if !ok || !pipelineJobRecipeMatches(job, recipe) || job.Runs <= 0 {
			unavailable = append(unavailable, job.JobID)
			continue
		}
		quantity, ok := pipelineJobOutputQuantity(job, recipe)
		if !ok {
			return fmt.Errorf("industry job %d output overflow", job.JobID)
		}
		ownerKind := "character"
		if selected.SnapshotCorporate {
			ownerKind = "corporation"
		}
		pending = append(pending, pipelinePendingLot{
			job: selected, owner: pipelineJobOwner{kind: ownerKind, id: selected.OwnerID},
			recipe: recipe, quantity: quantity,
		})
	}
	var lots []pipeline.ProductionLot
	if len(pending) > 0 {
		assetCache := map[pipelineJobOwner]map[int64]esi.Asset{}
		candidates := map[int64]bool{}
		candidatesByOwner := map[pipelineJobOwner]map[int64]bool{}
		pendingOwners := map[pipelineJobOwner]bool{}
		corpOwners := map[pipelineJobOwner]bool{}
		for _, item := range pending {
			job := item.job.IndustryJob
			pendingOwners[item.owner] = true
			if item.owner.kind == "corporation" {
				corpOwners[item.owner] = true
			}
			if candidatesByOwner[item.owner] == nil {
				candidatesByOwner[item.owner] = map[int64]bool{}
			}
			for _, id := range pipelineJobSiteIDs(job) {
				if id > 0 {
					candidates[id] = true
					candidatesByOwner[item.owner][id] = true
				}
			}
		}
		meta := &pipelineSiteMetadata{stations: map[int64]bool{}, structures: map[int64]bool{}}
		if err := app.pipelineLoadSiteMetadata(ctx, userID, corpOwners, candidates, meta); err != nil {
			return err
		}
		// Lazy fallback: when every positive site ID is independently known from
		// stored metadata and no request-local authorized asset item collides
		// with those IDs, job sites are unambiguous and the asset index (and
		// its JSON decode/index) can be skipped entirely. Unknown IDs or owners
		// without a same-request authorized snapshot still use the full asset
		// tree resolution, including office/container handling.
		needAssets := false
		for _, item := range pending {
			if !pipelineJobSiteMetadataComplete(item.job.IndustryJob, meta) {
				needAssets = true
				break
			}
		}
		if !needAssets {
			for owner := range pendingOwners {
				items, _, ok := requestAssets.lookup(userID, owner.kind == "corporation", owner.id)
				if !ok || pipelineAssetItemCollision(items, candidatesByOwner[owner]) {
					needAssets = true
					break
				}
			}
		}
		if needAssets {
			for owner := range pendingOwners {
				if _, loaded := assetCache[owner]; !loaded {
					assetCache[owner] = app.pipelineJobAssetIndex(ctx, userID, owner, requestAssets)
				}
			}
			extra := map[int64]bool{}
			for _, assets := range assetCache {
				pipelineCollectAssetSites(assets, extra, meta)
			}
			for id := range candidates {
				delete(extra, id)
			}
			if len(extra) > 0 {
				if err := app.pipelineLoadSiteMetadata(ctx, userID, nil, extra, meta); err != nil {
					return err
				}
			}
		}
		for _, item := range pending {
			job := item.job.IndustryJob
			site, resolved := pipelineResolveJobSite(item.owner.kind, job, assetCache[item.owner], meta)
			if !resolved {
				site = pipelineUnresolvedSite(job.JobID)
				snapshot.Notes = append(snapshot.Notes, fmt.Sprintf("job %d output location is unresolved; kept as incoming", job.JobID))
			}
			lots = append(lots, pipeline.ProductionLot{
				JobID: job.JobID,
				Lot: pipeline.Lot{
					TypeID: item.recipe.ProductID, LocationID: site,
					Kind: pipeline.Production, Quantity: item.quantity,
				},
				OwnerKind: item.owner.kind, OwnerID: item.owner.id,
			})
		}
	}
	sort.Slice(lots, func(i, j int) bool { return lots[i].JobID < lots[j].JobID })
	sort.Slice(unavailable, func(i, j int) bool { return unavailable[i] < unavailable[j] })
	snapshot.ProductionLots = lots
	snapshot.unavailable = unavailable
	return nil
}
