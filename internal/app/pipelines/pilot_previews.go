package pipelines

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

// pilotPreview is the Plan Time preview for one production step or invention
// operation. Pilots are the linked pilots whose active skill levels satisfy
// the blueprint activity's requirements; Note explains missing or partial
// data such as a missing SDE activity, skills snapshot or jobs snapshot.
type pilotPreview struct {
	Pilots []pilotPreviewRow
	Note   string
}

// pilotPreviewRow is one qualified linked pilot in the Plan Time preview.
// Every display field is already formatted: Duration includes the pilot's
// skills and the selected facility, Slots lists only free slots for the
// activity the task uses, and Chance is the skill-adjusted invention chance
// when available. The unexported fields keep the duration and slot ordering
// facts the preview sorts by (shortest duration first, then most free slots).
type pilotPreviewRow struct {
	Name, Duration, Slots, Chance string
	durationSeconds               int64
	durationKnown                 bool
	freeSlots                     int
	slotsKnown                    bool
}

// Skill and scope identifiers used by the preview. These are CCP's stable
// type/scope identifiers used elsewhere in the application.
const (
	pilotSkillIndustry                    = int64(3380)  // Industry: 4%/level manufacturing time
	pilotSkillAdvancedIndustry            = int64(3388)  // Advanced Industry: 3%/level manufacturing, research, invention and copying time
	pilotSkillReactions                   = int64(45746) // Reactions: 4%/level reaction time
	pilotSkillScience                     = int64(3402)  // Science: 5%/level copying speed
	pilotSkillMassProduction              = int64(3387)
	pilotSkillAdvancedMassProduction      = int64(24625)
	pilotSkillLaboratoryOperation         = int64(3406)
	pilotSkillAdvancedLaboratoryOperation = int64(24624)
	pilotSkillMassReactions               = int64(45748)
	pilotSkillAdvancedMassReactions       = int64(45749)
	pilotScopeSkills                      = "esi-skills.read_skills.v1"
	pilotScopeJobs                        = "esi-industry.read_character_jobs.v1"
)

// pilotSlotClass indexes the three industry job queues exactly like the
// Industry Jobs page: manufacturing, research/science, reactions.
const (
	pilotFeedRefused  = "refused"
	pilotFeedScope    = "scope"
	pilotFeedSnapshot = "snapshot"
)

const (
	pilotSlotManufacturing = iota
	pilotSlotResearch
	pilotSlotReactions
)

func pilotJobSlotClass(activityID int64) int {
	switch activityID {
	case 1:
		return pilotSlotManufacturing
	case 9, 11:
		return pilotSlotReactions
	default:
		return pilotSlotResearch
	}
}

// pilotMaxSlots mirrors the Industry Jobs page slot rules: a base slot per
// queue plus one per level of its ordinary and advanced skill.
func pilotMaxSlots(levels map[int64]int) [3]int {
	var m [3]int
	m[pilotSlotManufacturing] = 1 + levels[pilotSkillMassProduction] + levels[pilotSkillAdvancedMassProduction]
	m[pilotSlotResearch] = 1 + levels[pilotSkillLaboratoryOperation] + levels[pilotSkillAdvancedLaboratoryOperation]
	m[pilotSlotReactions] = 1 + levels[pilotSkillMassReactions] + levels[pilotSkillAdvancedMassReactions]
	return m
}

type pilotScriptRecord struct {
	id            int64
	name          string
	skillsKnown   bool
	skillsMissing string
	levels        map[int64]int
	jobsKnown     bool
	jobsMissing   string
	jobsStale     bool
	jobsFetchedAt time.Time
	jobs          []pilotJobObservation
	jobsUsed      [3]int
}

// pilotJobObservation is one job that may occupy a linked pilot's slot. It
// comes from a personal industry_jobs snapshot or an authorized corporation
// industry-jobs snapshot (via pipeline_job_outputs). JobID deduplication
// across both sources retains the newest observation.
type pilotJobObservation struct {
	jobID      int64
	ownerID    int64
	installer  int64
	activityID int64
	status     string
	fetchedAt  time.Time
	sourceID   int64
	stale      bool
}

func (o pilotJobObservation) occupiesSlot() bool {
	return o.status == "active" || o.status == "paused" || o.status == "ready"
}

type pilotActivityKey struct {
	blueprintID int64
	activity    string
}

type pilotActivityRequirement struct {
	skillID int64
	level   int
	name    string
	groupID int64
}

type pilotActivityInfo struct {
	supported    bool
	requirements []pilotActivityRequirement
}

type pilotProductionTarget struct {
	key  string
	step pipeline.Step
}

type pilotInventionTarget struct {
	key              string
	req              pipeline.ScienceRequirement
	inventionParts   []int64 // facility-scaled invention seconds, one per compatible requirement
	copyParts        []int64 // raw copying work seconds, one per compatible requirement
	hasInventionTime bool
	hasCopyTime      bool
}

// loadPilotPreviews builds batched, read-only Plan Time previews from the
// signed-in account's stored authorized linked pilots. It never calls ESI and
// never changes progress, quantities or slots. Keys are pipeline Step.Key for
// production steps and pipeline.InventionOperationKey(req) for invention
// operations.
func loadPilotPreviews(ctx context.Context, tx pgx.Tx, userID int64, projection *pipeline.JobProjection, inventionTimeFactor float64) (map[string]pilotPreview, error) {
	previews := map[string]pilotPreview{}
	if projection == nil || userID <= 0 {
		return previews, nil
	}
	inventionTimeFactor = planInventionTimeFactor(inventionTimeFactor)

	production, invention, pairs, decryptorIDs := collectPilotPreviewTargets(projection, inventionTimeFactor)
	if len(production) == 0 && len(invention) == 0 {
		return previews, nil
	}

	pilots, err := loadPilotScriptRecords(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if len(pilots) == 0 {
		for _, target := range production {
			previews[target.key] = pilotPreview{Note: "No linked pilot is available."}
		}
		for _, target := range invention {
			previews[target.key] = pilotPreview{Note: "No linked pilot is available."}
		}
		return previews, nil
	}

	pilotIDs := make([]int64, 0, len(pilots))
	for _, rec := range pilots {
		pilotIDs = append(pilotIDs, rec.id)
	}
	corpJobs, err := loadPilotCorpJobObservations(ctx, tx, userID, pilotIDs)
	if err != nil {
		return nil, err
	}
	pilotApplyJobObservations(pilots, corpJobs)

	activities, reactions, err := loadPilotActivityInfo(ctx, tx, pairs)
	if err != nil {
		return nil, err
	}
	attrs, err := loadPilotSdeAttributes(ctx, tx, pairs, activities, decryptorIDs)
	if err != nil {
		return nil, err
	}

	// Gross/live layout indexes shared by all production targets.
	grossLines := pilotLinesByStep(projection.Gross.Lines)
	liveLines := pilotLinesByStep(projection.Live.Lines)
	grossSteps := pilotStepMap(projection.Gross.Steps)
	liveSteps := pilotStepMap(projection.Live.Steps)

	for _, target := range production {
		previews[target.key] = buildPilotProductionPreview(target, projection, grossLines, liveLines, grossSteps, liveSteps, pilots, activities, reactions, attrs)
	}
	for _, target := range invention {
		previews[target.key] = buildPilotInventionPreview(target, pilots, activities, attrs)
	}
	return previews, nil
}

func collectPilotPreviewTargets(projection *pipeline.JobProjection, inventionTimeFactor float64) ([]pilotProductionTarget, []pilotInventionTarget, []pilotActivityKey, []int64) {
	pairSeen := map[pilotActivityKey]bool{}
	var pairs []pilotActivityKey
	addPair := func(blueprintID int64, activity string) {
		if blueprintID <= 0 {
			return
		}
		key := pilotActivityKey{blueprintID: blueprintID, activity: activity}
		if pairSeen[key] {
			return
		}
		pairSeen[key] = true
		pairs = append(pairs, key)
	}

	steps := projection.Gross.Steps
	if len(steps) == 0 {
		steps = projection.Live.Steps
	}
	if len(steps) == 0 && len(projection.Steps) > 0 {
		keys := append([]string(nil), projection.StepOrder...)
		if len(keys) == 0 {
			for key := range projection.Steps {
				keys = append(keys, key)
			}
			sort.Strings(keys)
		}
		for _, key := range keys {
			sp, ok := projection.Steps[key]
			if !ok || sp.RecipeID <= 0 {
				continue
			}
			steps = append(steps, pipeline.Step{
				Key: key, TargetID: sp.TargetID, ProductID: sp.ProductID,
				RecipeID: sp.RecipeID, Kind: sp.Kind, Root: sp.Root,
			})
		}
	}
	seenStep := map[string]bool{}
	var production []pilotProductionTarget
	for _, step := range steps {
		if step.Key == "" || seenStep[step.Key] || step.Kind == "planetary" || step.RecipeID <= 0 {
			continue
		}
		if step.Kind != "" && step.Kind != "blueprint" && step.Kind != "reaction" {
			continue
		}
		seenStep[step.Key] = true
		production = append(production, pilotProductionTarget{key: step.Key, step: step})
		// Both candidate activities are loaded: sde_blueprints.is_reaction
		// tells us which one the recipe actually supports, including raw
		// unrefined reaction formulas.
		addPair(step.RecipeID, "manufacturing")
		addPair(step.RecipeID, "reaction")
	}

	type inventionAggregate struct {
		req              pipeline.ScienceRequirement
		inventionParts   []int64
		copyParts        []int64
		hasInventionTime bool
		hasCopyTime      bool
	}
	byKey := map[string]*inventionAggregate{}
	var order []string
	science := projection.Gross.Science
	if len(science) == 0 {
		science = projection.Live.Science
	}
	for _, req := range science {
		if !pipeline.InventionOperationEligible(req) {
			continue
		}
		key := pipeline.InventionOperationKey(req)
		if key == "" {
			continue
		}
		agg := byKey[key]
		if agg == nil {
			agg = &inventionAggregate{req: req}
			byKey[key] = agg
			order = append(order, key)
		} else if agg.req.BaseProbability <= 0 && req.BaseProbability > 0 {
			agg.req = req
		}
		if req.InventionSeconds > 0 {
			agg.inventionParts = append(agg.inventionParts, scalePlanInventionSeconds(req.InventionSeconds, inventionTimeFactor))
			agg.hasInventionTime = true
		}
		if req.CopySeconds > 0 {
			agg.copyParts = append(agg.copyParts, req.CopySeconds)
			agg.hasCopyTime = true
		}
		addPair(req.OriginID, "invention")
	}
	var invention []pilotInventionTarget
	for _, key := range order {
		agg := byKey[key]
		invention = append(invention, pilotInventionTarget{
			key: key, req: agg.req, inventionParts: agg.inventionParts,
			copyParts: agg.copyParts, hasInventionTime: agg.hasInventionTime,
			hasCopyTime: agg.hasCopyTime,
		})
	}
	decryptorIDs := map[int64]bool{}
	for _, target := range invention {
		if target.req.DecryptorID > 0 {
			decryptorIDs[target.req.DecryptorID] = true
		}
	}
	ids := make([]int64, 0, len(decryptorIDs))
	for id := range decryptorIDs {
		ids = append(ids, id)
	}
	return production, invention, pairs, ids
}

func pilotLinesByStep(lines []pipeline.GrossLine) map[string][]pipeline.GrossLine {
	out := make(map[string][]pipeline.GrossLine)
	for _, line := range lines {
		if line.StepKey != "" {
			out[line.StepKey] = append(out[line.StepKey], line)
		}
	}
	return out
}

func pilotStepMap(steps []pipeline.Step) map[string]pipeline.Step {
	out := make(map[string]pipeline.Step, len(steps))
	for _, step := range steps {
		if step.Key != "" {
			out[step.Key] = step
		}
	}
	return out
}

func loadPilotScriptRecords(ctx context.Context, tx pgx.Tx, userID int64) ([]pilotScriptRecord, error) {
	rows, err := tx.Query(ctx, `SELECT c.character_id,c.name,c.scopes,
		COALESCE(sk.payload,''),(sk.character_id IS NOT NULL),
		COALESCE(jb.payload,''),(jb.character_id IS NOT NULL),
		COALESCE(jb.cached_until IS NOT NULL AND jb.cached_until <= now(),false),
		COALESCE(jb.fetched_at,'epoch'::timestamptz),
		COALESCE(fsk.state,''),COALESCE(fsk.detail,''),
		COALESCE(fsj.state,''),COALESCE(fsj.detail,'')
		FROM characters c
		LEFT JOIN character_snapshots sk ON sk.character_id=c.character_id AND sk.kind=$2
		LEFT JOIN character_snapshots jb ON jb.character_id=c.character_id AND jb.kind=$3
		LEFT JOIN snapshot_fetch_state fsk ON fsk.character_id=c.character_id AND fsk.kind=$2
		LEFT JOIN snapshot_fetch_state fsj ON fsj.character_id=c.character_id AND fsj.kind=$3
		WHERE c.user_id=$1 AND (c.link_state='' OR c.link_state='ok')
		ORDER BY c.name,c.character_id`, userID, esi.SnapSkills, esi.SnapIndustryJobs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pilotScriptRecord
	for rows.Next() {
		var rec pilotScriptRecord
		var scopes, skillsPayload, jobsPayload string
		var hasSkills, hasJobs bool
		var skillsState, skillsDetail, jobsState, jobsDetail string
		if err := rows.Scan(&rec.id, &rec.name, &scopes,
			&skillsPayload, &hasSkills, &jobsPayload, &hasJobs, &rec.jobsStale,
			&rec.jobsFetchedAt, &skillsState, &skillsDetail, &jobsState, &jobsDetail); err != nil {
			return nil, err
		}
		rec.name = strings.TrimSpace(rec.name)
		if rec.name == "" {
			rec.name = fmt.Sprintf("Character #%d", rec.id)
		}
		if pilotFetchRefused(skillsState, skillsDetail) {
			rec.skillsMissing = pilotFeedRefused
		} else if !pilotScopeAllowed(scopes, pilotScopeSkills) {
			rec.skillsMissing = pilotFeedScope
		} else if levels, ok := pilotDecodeSkills(skillsPayload, hasSkills); ok {
			rec.levels = levels
			rec.skillsKnown = true
		} else {
			rec.skillsMissing = pilotFeedSnapshot
		}
		if pilotFetchRefused(jobsState, jobsDetail) {
			rec.jobsMissing = pilotFeedRefused
		} else if !pilotScopeAllowed(scopes, pilotScopeJobs) {
			rec.jobsMissing = pilotFeedScope
		} else if jobs, ok := pilotDecodeJobs(jobsPayload, hasJobs, rec.id, rec.jobsFetchedAt, rec.jobsStale); ok {
			rec.jobs = jobs
			rec.jobsKnown = true
		} else {
			rec.jobsMissing = pilotFeedSnapshot
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// loadPilotCorpJobObservations reads authorized corporation industry jobs
// through the same pipeline_job_outputs projection used by pipeline supply.
// That view enforces snapshot provenance, current corporation membership,
// allowed corp_snapshot_access, scope, non-NPC corporation, reader link state
// and Director/Factory_Manager roles from the stored corp_roles snapshot. A
// recorded corp_industry_jobs refusal on the reading character is also
// excluded here, matching the Industry Jobs page reader.
func loadPilotCorpJobObservations(ctx context.Context, tx pgx.Tx, userID int64, pilotIDs []int64) ([]pilotJobObservation, error) {
	if userID <= 0 || len(pilotIDs) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT v.job_id,v.installer_id,COALESCE(v.activity_id,0),v.status,
		v.source_fetched_at,
		COALESCE(v.source_cached_until IS NOT NULL AND v.source_cached_until <= now(),false),
		v.source_character_id
		FROM pipeline_job_outputs v
		LEFT JOIN snapshot_fetch_state f
		  ON f.character_id=v.source_character_id AND f.kind='corp_industry_jobs'
		WHERE v.account_user_id=$1
		  AND v.owner_kind='corporation'
		  AND v.job_id>0
		  AND v.installer_id = ANY($2::bigint[])
		  AND NOT pipeline_fetch_refused(f.state,f.detail)
		ORDER BY v.job_id,v.source_fetched_at DESC,v.source_character_id`, userID, pilotIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pilotJobObservation
	for rows.Next() {
		var obs pilotJobObservation
		if err := rows.Scan(&obs.jobID, &obs.installer, &obs.activityID, &obs.status,
			&obs.fetchedAt, &obs.stale, &obs.sourceID); err != nil {
			return nil, err
		}
		obs.ownerID = obs.installer
		out = append(out, obs)
	}
	return out, rows.Err()
}

// pilotApplyJobObservations merges each linked pilot's personal jobs with
// authorized corporation jobs installed by that pilot. A job ID seen in both
// feeds is counted once using the newest snapshot; only occupying statuses
// (active, ready, paused) consume a slot, and a job installed by a coworker is
// never assigned to a linked pilot. Jobs data unavailable personally remains
// unknown rather than being guessed from corporation data.
func pilotApplyJobObservations(records []pilotScriptRecord, corpJobs []pilotJobObservation) {
	known := make(map[int64]int, len(records))
	for i := range records {
		if records[i].jobsKnown {
			known[records[i].id] = i
		}
	}
	byID := map[int64]pilotJobObservation{}
	var noID []pilotJobObservation
	add := func(obs pilotJobObservation) {
		if _, ok := known[obs.ownerID]; !ok {
			return
		}
		if obs.jobID <= 0 {
			noID = append(noID, obs)
			return
		}
		old, exists := byID[obs.jobID]
		if !exists || obs.fetchedAt.After(old.fetchedAt) ||
			(obs.fetchedAt.Equal(old.fetchedAt) && obs.sourceID < old.sourceID) {
			byID[obs.jobID] = obs
		}
	}
	for _, rec := range records {
		if !rec.jobsKnown {
			continue
		}
		for _, obs := range rec.jobs {
			add(obs)
		}
	}
	for _, obs := range corpJobs {
		add(obs)
	}
	for i := range records {
		if records[i].jobsKnown {
			records[i].jobsUsed = [3]int{}
		}
	}
	count := func(obs pilotJobObservation) {
		idx, ok := known[obs.ownerID]
		if !ok {
			return
		}
		if obs.stale {
			records[idx].jobsStale = true
		}
		if obs.occupiesSlot() {
			records[idx].jobsUsed[pilotJobSlotClass(obs.activityID)]++
		}
	}
	for _, obs := range byID {
		count(obs)
	}
	for _, obs := range noID {
		count(obs)
	}
}

func pilotFetchRefused(state, detail string) bool {
	if state == "role_missing" {
		return true
	}
	if state != "error" {
		return false
	}
	return strings.HasPrefix(detail, "ESI refused (401)") ||
		strings.HasPrefix(detail, "ESI refused (403)") ||
		strings.HasPrefix(detail, "Planetary industry")
}

func pilotScopeAllowed(scopes, want string) bool {
	fields := strings.Fields(scopes)
	if len(fields) == 0 {
		return true // legacy rows with no recorded scope list are not treated as a revoked grant
	}
	for _, scope := range fields {
		if scope == want {
			return true
		}
	}
	return false
}

func pilotClampLevel(level int) int {
	if level < 0 {
		return 0
	}
	if level > 5 {
		return 5
	}
	return level
}

func pilotDecodeSkills(payload string, present bool) (map[int64]int, bool) {
	if !present {
		return nil, false
	}
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" || trimmed == "null" {
		return nil, false
	}
	var skills esi.Skills
	if err := json.Unmarshal([]byte(payload), &skills); err != nil {
		return nil, false
	}
	levels := make(map[int64]int, len(skills.Skills))
	for _, skill := range skills.Skills {
		if skill.SkillID <= 0 {
			continue
		}
		level := pilotClampLevel(skill.ActiveSkillLevel)
		if level > levels[skill.SkillID] {
			levels[skill.SkillID] = level
		}
	}
	return levels, true
}

func pilotDecodeJobs(payload string, present bool, characterID int64, fetchedAt time.Time, stale bool) ([]pilotJobObservation, bool) {
	if !present {
		return nil, false
	}
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" || trimmed == "null" {
		return nil, false
	}
	var jobs esi.IndustryJobs
	if err := json.Unmarshal([]byte(payload), &jobs); err != nil {
		return nil, false
	}
	// Deduplicate within the snapshot by globally unique ESI job ID, keeping
	// the latest entry, and never assign another character's job to this
	// pilot's personal feed.
	dedup := make([]esi.IndustryJob, 0, len(jobs))
	index := map[int64]int{}
	for _, job := range jobs {
		if job.InstallerID > 0 && job.InstallerID != characterID {
			continue
		}
		if job.JobID > 0 {
			if i, ok := index[job.JobID]; ok {
				dedup[i] = job
				continue
			}
			index[job.JobID] = len(dedup)
		}
		dedup = append(dedup, job)
	}
	out := make([]pilotJobObservation, 0, len(dedup))
	for _, job := range dedup {
		out = append(out, pilotJobObservation{
			jobID: job.JobID, ownerID: characterID, installer: job.InstallerID,
			activityID: job.ActivityID, status: job.Status, fetchedAt: fetchedAt,
			sourceID: characterID, stale: stale,
		})
	}
	return out, true
}

func loadPilotActivityInfo(ctx context.Context, tx pgx.Tx, pairs []pilotActivityKey) (map[pilotActivityKey]pilotActivityInfo, map[int64]bool, error) {
	out := make(map[pilotActivityKey]pilotActivityInfo, len(pairs))
	reactions := map[int64]bool{}
	if len(pairs) == 0 {
		return out, reactions, nil
	}
	bps := make([]int64, len(pairs))
	acts := make([]string, len(pairs))
	for i, pair := range pairs {
		bps[i] = pair.blueprintID
		acts[i] = pair.activity
	}
	rows, err := tx.Query(ctx, `WITH req(bp,act) AS (SELECT * FROM unnest($1::bigint[],$2::text[]))
		SELECT r.bp,r.act,(a.blueprint_type_id IS NOT NULL),COALESCE(b.is_reaction,false),
			COALESCE(s.skill_type_id,0),COALESCE(s.level,0),COALESCE(t.name,''),COALESCE(t.group_id,0)
		FROM req r
		LEFT JOIN sde_blueprint_activities a ON a.blueprint_type_id=r.bp AND a.activity=r.act
		LEFT JOIN sde_blueprints b ON b.blueprint_type_id=r.bp
		LEFT JOIN sde_blueprint_activity_skills s ON s.blueprint_type_id=a.blueprint_type_id AND s.activity=a.activity
		LEFT JOIN sde_types t ON t.type_id=s.skill_type_id
		ORDER BY r.bp,r.act,s.skill_type_id`, bps, acts)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bp, skillID, groupID int64
		var act, name string
		var supported, isReaction bool
		var level int
		if err := rows.Scan(&bp, &act, &supported, &isReaction, &skillID, &level, &name, &groupID); err != nil {
			return nil, nil, err
		}
		key := pilotActivityKey{blueprintID: bp, activity: act}
		info := out[key]
		if supported {
			info.supported = true
		}
		if skillID > 0 && level > 0 {
			info.requirements = append(info.requirements, pilotActivityRequirement{
				skillID: skillID, level: level, name: name, groupID: groupID,
			})
		}
		out[key] = info
		reactions[bp] = isReaction
	}
	return out, reactions, rows.Err()
}

func loadPilotSdeAttributes(ctx context.Context, tx pgx.Tx, pairs []pilotActivityKey,
	activities map[pilotActivityKey]pilotActivityInfo, decryptorIDs []int64) (map[int64]map[int64]float64, error) {
	idSet := map[int64]bool{}
	for _, pair := range pairs {
		info := activities[pair]
		for _, req := range info.requirements {
			if req.skillID > 0 {
				idSet[req.skillID] = true
			}
		}
	}
	for _, id := range decryptorIDs {
		if id > 0 {
			idSet[id] = true
		}
	}
	if len(idSet) == 0 {
		return map[int64]map[int64]float64{}, nil
	}
	ids := make([]int64, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	rows, err := tx.Query(ctx, `SELECT type_id,attribute_id,value FROM sde_type_attributes
		WHERE type_id=ANY($1::bigint[]) AND attribute_id IN (1112,1982)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[int64]float64{}
	for rows.Next() {
		var typeID, attributeID int64
		var value float64
		if err := rows.Scan(&typeID, &attributeID, &value); err != nil {
			return nil, err
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		if out[typeID] == nil {
			out[typeID] = map[int64]float64{}
		}
		out[typeID][attributeID] = value
	}
	return out, rows.Err()
}

func pilotLevel(levels map[int64]int, skillID int64) int {
	if levels == nil || skillID <= 0 {
		return 0
	}
	return pilotClampLevel(levels[skillID])
}

func pilotMeetsRequirements(levels map[int64]int, reqs []pilotActivityRequirement) bool {
	for _, req := range reqs {
		if pilotLevel(levels, req.skillID) < req.level {
			return false
		}
	}
	return true
}

func pilotManufacturingFactor(levels map[int64]int, reqs []pilotActivityRequirement, attrs map[int64]map[int64]float64) float64 {
	factor := 1 - 0.04*float64(pilotLevel(levels, pilotSkillIndustry))
	factor *= 1 - 0.03*float64(pilotLevel(levels, pilotSkillAdvancedIndustry))
	for _, req := range reqs {
		if req.skillID == pilotSkillIndustry || req.skillID == pilotSkillAdvancedIndustry {
			continue // already applied above exactly once
		}
		bonus, ok := attrs[req.skillID][1982]
		if !ok || bonus == 0 {
			continue
		}
		factor *= 1 + bonus/100*float64(pilotLevel(levels, req.skillID))
	}
	return pilotValidFactor(factor)
}

func pilotReactionFactor(levels map[int64]int) float64 {
	return pilotValidFactor(1 - 0.04*float64(pilotLevel(levels, pilotSkillReactions)))
}

func pilotInventionTimeFactor(levels map[int64]int) float64 {
	return pilotValidFactor(1 - 0.03*float64(pilotLevel(levels, pilotSkillAdvancedIndustry)))
}

func pilotCopyTimeFactor(levels map[int64]int) float64 {
	factor := 1 - 0.03*float64(pilotLevel(levels, pilotSkillAdvancedIndustry))
	factor *= 1 - 0.05*float64(pilotLevel(levels, pilotSkillScience))
	return pilotValidFactor(factor)
}

func pilotValidFactor(factor float64) float64 {
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor <= 0 {
		return 1
	}
	return factor
}

func pilotChooseActivity(step pipeline.Step, reactions map[int64]bool) string {
	if step.Kind == "reaction" || step.Unrefined != nil || reactions[step.RecipeID] {
		return "reaction"
	}
	return "manufacturing"
}

func pilotLongestLineSeconds(lines []pipeline.GrossLine) (int64, bool) {
	if len(lines) == 0 {
		return 0, false
	}
	var longest int64
	for _, line := range lines {
		if line.Seconds > longest {
			longest = line.Seconds
		}
	}
	return longest, true
}

func pilotStepDurationSeconds(projection *pipeline.JobProjection, target pilotProductionTarget,
	grossLines, liveLines map[string][]pipeline.GrossLine,
	grossSteps, liveSteps map[string]pipeline.Step) (seconds int64, covered, known bool) {
	key := target.key
	sp, hasSP := projection.Steps[key]
	if hasSP {
		covered = sp.Live.Runs <= 0
	}
	if !covered {
		if sec, ok := pilotLongestLineSeconds(liveLines[key]); ok {
			return sec, false, true
		}
		if step, ok := liveSteps[key]; ok {
			return step.Seconds, false, true
		}
		// A projection without live lines can still be previewed from the
		// gross physical split.
		if sec, ok := pilotLongestLineSeconds(grossLines[key]); ok {
			return sec, false, true
		}
		if step, ok := grossSteps[key]; ok {
			return step.Seconds, false, true
		}
		return 0, false, false
	}
	// Covered steps have no remaining live lines; show the gross longest
	// split and explain that coverage in the preview note.
	if sec, ok := pilotLongestLineSeconds(grossLines[key]); ok {
		return sec, true, true
	}
	if step, ok := grossSteps[key]; ok {
		return step.Seconds, true, true
	}
	if step, ok := liveSteps[key]; ok {
		return step.Seconds, true, true
	}
	return 0, true, false
}

func pilotDurationText(seconds int64, known bool) string {
	if !known {
		return ""
	}
	if seconds <= 0 {
		return "0 s"
	}
	return inventionHumanSeconds(seconds)
}

// pilotFormatSlots shows only the remaining slots for the activity the
// previewed task uses: manufacturing for blueprint production, reactions for
// reaction steps, and research for invention operations.
func pilotFormatSlots(remaining [3]int, primary int) string {
	if primary < 0 || primary > pilotSlotReactions {
		primary = pilotSlotManufacturing
	}
	if remaining[primary] == 1 {
		return "1 slot free"
	}
	return strconv.Itoa(remaining[primary]) + " slots free"
}

// pilotSortPreviewRows orders qualified pilots by shortest duration first,
// then by most free slots for the task. Unknown durations follow known ones
// and unknown slot feeds follow known ones, keeping the query's name order
// for exact ties.
func pilotSortPreviewRows(rows []pilotPreviewRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.durationKnown != b.durationKnown {
			return a.durationKnown
		}
		if a.durationKnown && a.durationSeconds != b.durationSeconds {
			return a.durationSeconds < b.durationSeconds
		}
		if a.slotsKnown != b.slotsKnown {
			return a.slotsKnown
		}
		if a.slotsKnown && a.freeSlots != b.freeSlots {
			return a.freeSlots > b.freeSlots
		}
		return false
	})
}

func pilotSlotsText(rec pilotScriptRecord, remaining [3]int, primary int) string {
	text := pilotFormatSlots(remaining, primary)
	if rec.jobsStale {
		return "stale · " + text
	}
	return text
}

func pilotRemainingSlots(rec pilotScriptRecord) ([3]int, bool) {
	if !rec.skillsKnown || !rec.jobsKnown {
		return [3]int{}, false
	}
	max := pilotMaxSlots(rec.levels)
	var remaining [3]int
	for i := range remaining {
		remaining[i] = max[i] - rec.jobsUsed[i]
		if remaining[i] < 0 {
			remaining[i] = 0
		}
	}
	return remaining, true
}

func pilotJoinNames(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names, ", ")
}

func pilotQualifiesNote(n int) string {
	if n == 1 {
		return "One linked pilot qualifies."
	}
	return fmt.Sprintf("%d linked pilots qualify.", n)
}

func buildPilotProductionPreview(target pilotProductionTarget, projection *pipeline.JobProjection,
	grossLines, liveLines map[string][]pipeline.GrossLine,
	grossSteps, liveSteps map[string]pipeline.Step,
	pilots []pilotScriptRecord, activities map[pilotActivityKey]pilotActivityInfo,
	reactions map[int64]bool, attrs map[int64]map[int64]float64) pilotPreview {
	preview := pilotPreview{}
	activity := pilotChooseActivity(target.step, reactions)
	key := pilotActivityKey{blueprintID: target.step.RecipeID, activity: activity}
	info := activities[key]
	if !info.supported {
		alt := "reaction"
		if activity == "reaction" {
			alt = "manufacturing"
		}
		if altInfo, ok := activities[pilotActivityKey{blueprintID: target.step.RecipeID, activity: alt}]; ok && altInfo.supported {
			activity, info = alt, altInfo
		}
	}
	if !info.supported {
		preview.Note = "Skill requirements are unavailable for this " + activity + " activity."
		return preview
	}
	baseSeconds, covered, durationKnown := pilotStepDurationSeconds(projection, target, grossLines, liveLines, grossSteps, liveSteps)

	var gaps pilotFeedGaps
	assessed := 0
	for _, rec := range pilots {
		if !rec.skillsKnown {
			gaps.addSkill(rec)
			continue
		}
		assessed++
		if !pilotMeetsRequirements(rec.levels, info.requirements) {
			continue
		}
		var duration string
		var durationSeconds int64
		if durationKnown {
			var factor float64
			if activity == "reaction" {
				factor = pilotReactionFactor(rec.levels)
			} else {
				factor = pilotManufacturingFactor(rec.levels, info.requirements, attrs)
			}
			durationSeconds = scalePlanInventionSeconds(baseSeconds, factor)
			duration = pilotDurationText(durationSeconds, true)
		}
		remaining, slotsKnown := pilotRemainingSlots(rec)
		slots := "slots unknown"
		freeSlots := 0
		if slotsKnown {
			primary := pilotSlotManufacturing
			if activity == "reaction" {
				primary = pilotSlotReactions
			}
			slots = pilotSlotsText(rec, remaining, primary)
			freeSlots = remaining[primary]
		} else {
			gaps.addJobs(rec)
		}
		preview.Pilots = append(preview.Pilots, pilotPreviewRow{
			Name: rec.name, Duration: duration, Slots: slots,
			durationSeconds: durationSeconds, durationKnown: durationKnown,
			freeSlots: freeSlots, slotsKnown: slotsKnown,
		})
	}
	pilotSortPreviewRows(preview.Pilots)
	note := pilotPreviewNote(len(preview.Pilots), assessed, gaps, covered)
	if len(preview.Pilots) > 0 && !durationKnown {
		note += " Duration is unavailable for this step."
	}
	preview.Note = strings.TrimSpace(note)
	return preview
}

// pilotFeedGaps groups unavailable or stale stored feeds by reason so the
// preview note can explain a refused grant separately from a missing snapshot.
type pilotFeedGaps struct {
	skillRefused  []string
	skillScope    []string
	skillSnapshot []string
	jobRefused    []string
	jobScope      []string
	jobSnapshot   []string
}

func (g *pilotFeedGaps) addSkill(rec pilotScriptRecord) {
	switch rec.skillsMissing {
	case pilotFeedRefused:
		g.skillRefused = append(g.skillRefused, rec.name)
	case pilotFeedScope:
		g.skillScope = append(g.skillScope, rec.name)
	default:
		g.skillSnapshot = append(g.skillSnapshot, rec.name)
	}
}

func (g *pilotFeedGaps) addJobs(rec pilotScriptRecord) {
	switch rec.jobsMissing {
	case pilotFeedRefused:
		g.jobRefused = append(g.jobRefused, rec.name)
	case pilotFeedScope:
		g.jobScope = append(g.jobScope, rec.name)
	default:
		g.jobSnapshot = append(g.jobSnapshot, rec.name)
	}
}

func (g pilotFeedGaps) skillParts() []string {
	var parts []string
	if len(g.skillRefused) > 0 {
		parts = append(parts, "Skill access failed. Check character authorization and refresh skills. Affected pilots: "+pilotJoinNames(g.skillRefused)+".")
	}
	if len(g.skillScope) > 0 {
		parts = append(parts, "Skills scope is not granted for "+pilotJoinNames(g.skillScope)+". Relink the character to restore skills.")
	}
	if len(g.skillSnapshot) > 0 {
		parts = append(parts, "Skills are unavailable for "+pilotJoinNames(g.skillSnapshot)+", so eligibility is unknown.")
	}
	return parts
}

func (g pilotFeedGaps) jobParts() []string {
	var parts []string
	if len(g.jobRefused) > 0 {
		parts = append(parts, "Jobs access failed. Check character authorization and refresh jobs. Affected pilots: "+pilotJoinNames(g.jobRefused)+".")
	}
	if len(g.jobScope) > 0 {
		parts = append(parts, "Jobs scope is not granted for "+pilotJoinNames(g.jobScope)+". Relink the character to restore jobs.")
	}
	if len(g.jobSnapshot) > 0 {
		parts = append(parts, "Jobs data is unavailable for "+pilotJoinNames(g.jobSnapshot)+", so remaining slots are unknown.")
	}
	return parts
}

func pilotPreviewNote(qualified, assessed int, gaps pilotFeedGaps, covered bool) string {
	skillParts := gaps.skillParts()
	jobParts := gaps.jobParts()
	if qualified == 0 {
		if assessed > 0 {
			parts := []string{"No linked pilot has the required skills."}
			parts = append(parts, skillParts...)
			return strings.Join(parts, " ")
		}
		if len(skillParts) > 0 {
			if len(gaps.skillRefused) == 0 && len(gaps.skillScope) == 0 && len(gaps.skillSnapshot) > 0 {
				return "Stored skills are unavailable for linked pilots."
			}
			return strings.Join(skillParts, " ")
		}
		return "No linked pilot has the required skills."
	}
	parts := []string{pilotQualifiesNote(qualified)}
	parts = append(parts, skillParts...)
	parts = append(parts, jobParts...)
	if covered {
		parts = append(parts, "Covered by selected stock or incoming output; duration uses the gross split.")
	}
	return strings.Join(parts, " ")
}

func pilotIsEncryptionSkill(req pilotActivityRequirement) bool {
	switch req.skillID {
	case 3408, 21790, 21791, 23087, 23121, 52308, 55025:
		return true
	}
	return strings.Contains(strings.ToLower(req.name), "encryption")
}

func pilotIsScienceSkill(req pilotActivityRequirement) bool {
	if pilotIsEncryptionSkill(req) {
		return false
	}
	switch req.skillID {
	case 22242, 3400: // construction production skills do not add invention chance
		return false
	}
	if req.groupID == 270 {
		return true
	}
	if req.groupID != 0 {
		return false
	}
	name := strings.ToLower(req.name)
	if strings.Contains(name, "ship construction") || strings.Contains(name, "outpost construction") {
		return false
	}
	return true
}

func pilotInventionChance(reqs []pilotActivityRequirement, levels map[int64]int, base, decryptorMultiplier float64) (float64, bool) {
	if base <= 0 || math.IsNaN(base) || math.IsInf(base, 0) ||
		decryptorMultiplier <= 0 || math.IsNaN(decryptorMultiplier) || math.IsInf(decryptorMultiplier, 0) {
		return 0, false
	}
	encryption, science := 0, 0
	for _, req := range reqs {
		level := pilotLevel(levels, req.skillID)
		switch {
		case pilotIsEncryptionSkill(req):
			encryption += level
		case pilotIsScienceSkill(req):
			science += level
		}
	}
	modifier := 1 + float64(encryption)/40 + float64(science)/30
	probability := base * decryptorMultiplier * modifier
	if probability > 1 {
		probability = 1
	}
	if probability <= 0 || math.IsNaN(probability) || math.IsInf(probability, 0) {
		return 0, false
	}
	return probability, true
}

func pilotDecryptorMultiplier(req pipeline.ScienceRequirement, attrs map[int64]map[int64]float64) (float64, bool) {
	if req.DecryptorID <= 0 {
		if req.ProbabilityMultiplier > 0 && !math.IsNaN(req.ProbabilityMultiplier) && !math.IsInf(req.ProbabilityMultiplier, 0) {
			return req.ProbabilityMultiplier, true
		}
		return 1, true
	}
	if value, ok := attrs[req.DecryptorID][1112]; ok && value > 0 &&
		!math.IsNaN(value) && !math.IsInf(value, 0) {
		return value, true
	}
	if req.ProbabilityMultiplier > 0 && !math.IsNaN(req.ProbabilityMultiplier) && !math.IsInf(req.ProbabilityMultiplier, 0) {
		return req.ProbabilityMultiplier, true
	}
	if req.BaseProbability > 0 && req.Probability > 0 &&
		!math.IsNaN(req.Probability) && !math.IsInf(req.Probability, 0) {
		ratio := req.Probability / req.BaseProbability
		if ratio > 0 && !math.IsNaN(ratio) && !math.IsInf(ratio, 0) {
			return ratio, true
		}
	}
	return 0, false
}

func pilotChancePercent(probability float64) string {
	if math.IsNaN(probability) || math.IsInf(probability, 0) {
		return ""
	}
	pct := math.Round(probability*100*1000) / 1000
	if pct == 0 {
		pct = 0 // avoid "-0%"
	}
	return strconv.FormatFloat(pct, 'f', -1, 64) + "%"
}

func pilotInventionDurationText(target pilotInventionTarget, rec pilotScriptRecord) (string, int64, bool) {
	var inventionSeconds, copySeconds int64
	if target.hasInventionTime {
		factor := pilotInventionTimeFactor(rec.levels)
		for _, part := range target.inventionParts {
			inventionSeconds += scalePlanInventionSeconds(part, factor)
		}
	}
	if target.hasCopyTime {
		factor := pilotCopyTimeFactor(rec.levels)
		for _, part := range target.copyParts {
			copySeconds += scalePlanInventionSeconds(part, factor)
		}
	}
	total := inventionSeconds + copySeconds
	switch {
	case inventionSeconds > 0 && copySeconds > 0:
		return inventionHumanSeconds(inventionSeconds) + " inventing + " + inventionHumanSeconds(copySeconds) + " copying", total, true
	case inventionSeconds > 0:
		return inventionHumanSeconds(inventionSeconds), total, true
	case copySeconds > 0:
		return inventionHumanSeconds(copySeconds) + " copying", total, true
	default:
		return "", 0, false
	}
}

func buildPilotInventionPreview(target pilotInventionTarget, pilots []pilotScriptRecord,
	activities map[pilotActivityKey]pilotActivityInfo, attrs map[int64]map[int64]float64) pilotPreview {
	preview := pilotPreview{}
	originID := target.req.OriginID
	info := activities[pilotActivityKey{blueprintID: originID, activity: "invention"}]
	if originID <= 0 || !info.supported {
		preview.Note = "Skill requirements are unavailable for this invention origin."
		return preview
	}
	decryptorMultiplier, decryptorKnown := pilotDecryptorMultiplier(target.req, attrs)
	baseProbability := target.req.BaseProbability
	if baseProbability > 0 && target.req.Probability > 0 && decryptorKnown && decryptorMultiplier > 1 &&
		math.Abs(target.req.Probability-target.req.BaseProbability) <= 1e-9 {
		// A hand-built requirement whose Probability equals BaseProbability
		// despite a decryptor already carries the decryptor in BaseProbability;
		// avoid multiplying the decryptor in twice.
		baseProbability = target.req.BaseProbability / decryptorMultiplier
	}
	if baseProbability <= 0 && target.req.Probability > 0 && decryptorKnown && decryptorMultiplier > 0 {
		baseProbability = target.req.Probability / decryptorMultiplier
	}
	var chanceUnavailable bool
	var gaps pilotFeedGaps
	assessed := 0
	for _, rec := range pilots {
		if !rec.skillsKnown {
			gaps.addSkill(rec)
			continue
		}
		assessed++
		if !pilotMeetsRequirements(rec.levels, info.requirements) {
			continue
		}
		chance := ""
		if baseProbability > 0 && decryptorKnown {
			if probability, ok := pilotInventionChance(info.requirements, rec.levels,
				baseProbability, decryptorMultiplier); ok {
				chance = pilotChancePercent(probability)
			} else {
				chanceUnavailable = true
			}
		} else {
			chanceUnavailable = true
		}
		duration, durationSeconds, durationKnown := pilotInventionDurationText(target, rec)
		remaining, slotsKnown := pilotRemainingSlots(rec)
		slots := "slots unknown"
		freeSlots := 0
		if slotsKnown {
			slots = pilotSlotsText(rec, remaining, pilotSlotResearch)
			freeSlots = remaining[pilotSlotResearch]
		} else {
			gaps.addJobs(rec)
		}
		preview.Pilots = append(preview.Pilots, pilotPreviewRow{
			Name: rec.name, Duration: duration, Slots: slots, Chance: chance,
			durationSeconds: durationSeconds, durationKnown: durationKnown,
			freeSlots: freeSlots, slotsKnown: slotsKnown,
		})
	}
	pilotSortPreviewRows(preview.Pilots)
	note := pilotPreviewNote(len(preview.Pilots), assessed, gaps, false)
	if len(preview.Pilots) > 0 {
		if !target.hasInventionTime && !target.hasCopyTime {
			note += " Invention duration is unavailable for this operation."
		}
		if chanceUnavailable {
			note += " Success chance is unavailable."
		}
	}
	preview.Note = strings.TrimSpace(note)
	return preview
}
