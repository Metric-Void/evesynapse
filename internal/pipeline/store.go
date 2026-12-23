package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrConflict = errors.New("pipeline queue changed")
var ErrNotFound = errors.New("pipeline job not found")

// mapQueueConflict reports repeatable-read serialization/deadlock failures as
// an optimistic queue conflict so callers retry or reload instead of seeing a
// storage error.
func mapQueueConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01") {
		return ErrConflict
	}
	return err
}

// Store owns queue writes. Every mutation locks the user's row before checking
// the queue revision, including the first mutation of a newly created queue.
// ResolveSite may be supplied by the page resolver; nil uses neutral site
// factors inside BuildJobLayout. ResolveInventionSite returns the saved
// facility ID selected for invention, or zero when unavailable; nil keeps
// science consumables on the consuming manufacturing step's site.
type Store struct {
	Pool                 *pgxpool.Pool
	ResolveSite          func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error)
	ResolveInventionSite func(ctx context.Context, tx pgx.Tx, userID int64) (int64, error)
}

type Target struct {
	ID          int64
	ProductID   int64
	RecipeKind  string
	RecipeID    int64
	RunsPerLine int64
	Lines       int64
	// RemainderRuns is the final physical line's runs when it is shorter than
	// RunsPerLine. Zero means every one of Lines has RunsPerLine runs.
	RemainderRuns      int64
	MaterialEfficiency *int32
	TimeEfficiency     *int32
	FacilityID         *int64
	DecryptorOverride  *int64
	OriginID           *int64
	ScienceMode        string
}

type Definition struct {
	Name     string
	Note     string
	Mode     string
	MaxDepth int
	Defaults json.RawMessage
	Targets  []Target
}

type BlueprintDefault struct {
	RecipeKind         string `json:"recipe_kind"`
	RecipeID           int64  `json:"recipe_id"`
	MakeProduct        bool   `json:"make_product"`
	MaterialEfficiency int32  `json:"material_efficiency"`
	TimeEfficiency     int32  `json:"time_efficiency"`
	MaxRunsPerLine     int64  `json:"max_runs_per_line"`
	DecryptorTypeID    *int64 `json:"decryptor_type_id,omitempty"`
	FacilityID         *int64 `json:"facility_id,omitempty"`
	OriginID           *int64 `json:"origin_id,omitempty"`
}

func loadUserBlueprintDefaults(ctx context.Context, tx pgx.Tx, userID int64) ([]BlueprintDefault, error) {
	rows, err := tx.Query(ctx, `SELECT recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,
		max_runs_per_line,decryptor_type_id,facility_id,origin_id FROM pipeline_blueprint_defaults
		WHERE user_id=$1 ORDER BY recipe_kind,recipe_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var defaults []BlueprintDefault
	for rows.Next() {
		var d BlueprintDefault
		if err := rows.Scan(&d.RecipeKind, &d.RecipeID, &d.MakeProduct, &d.MaterialEfficiency,
			&d.TimeEfficiency, &d.MaxRunsPerLine, &d.DecryptorTypeID, &d.FacilityID, &d.OriginID); err != nil {
			return nil, err
		}
		defaults = append(defaults, d)
	}
	return defaults, rows.Err()
}

func copiedDefaultOrigin(defaults []BlueprintDefault, kind string, recipeID int64) int64 {
	for _, d := range defaults {
		if d.RecipeKind == kind && d.RecipeID == recipeID && d.OriginID != nil {
			return *d.OriginID
		}
	}
	return 0
}

func validScienceMode(mode string) bool {
	return mode == "" || mode == "existing" || mode == "invent" || mode == "copy"
}

const scienceRelicGroupID int64 = 997

// eligibleCopySourcesFromOrigins returns only published, non-relic blueprint
// origins for a recipe that actually have positive copying activity. Relic
// groups are excluded explicitly even when malformed activity rows pretend to
// copy them.
func eligibleCopySourcesFromOrigins(ctx context.Context, tx pgx.Tx, records []inventionOriginRecord) ([]int64, error) {
	ids := make([]int64, 0, len(records))
	for _, record := range records {
		if record.GroupID == scienceRelicGroupID {
			continue
		}
		ids = append(ids, record.BlueprintID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	details, err := loadInventionBlueprintDetails(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	activities, err := loadInventionActivities(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		detail, ok := details[id]
		if !ok || detail.IsReaction {
			continue
		}
		if detail.CopyingSeconds > 0 || activities[id]["copying"] > 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

func validateScienceModeForRecipe(ctx context.Context, tx pgx.Tx, kind string, recipeID int64, effectiveOrigin int64, mode string) error {
	if mode == "" {
		return nil
	}
	if !validScienceMode(mode) {
		return fmt.Errorf("invalid science mode")
	}
	if kind != "blueprint" {
		return fmt.Errorf("science mode requires an inventable blueprint")
	}
	var exactBlueprint bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sde_blueprints b
		JOIN sde_types t ON t.type_id=b.blueprint_type_id AND t.published=1
		WHERE b.blueprint_type_id=$1 AND NOT b.is_reaction)`, recipeID).Scan(&exactBlueprint); err != nil {
		return err
	}
	if !exactBlueprint {
		return fmt.Errorf("science mode requires an inventable blueprint")
	}
	origins, err := loadPublishedInventionOrigins(ctx, tx, []int64{recipeID})
	if err != nil {
		return err
	}
	records := origins[recipeID]
	if len(records) == 0 {
		return fmt.Errorf("science mode requires an inventable blueprint")
	}
	if mode != "copy" {
		return nil
	}
	eligible, err := eligibleCopySourcesFromOrigins(ctx, tx, records)
	if err != nil {
		return err
	}
	if effectiveOrigin > 0 {
		for _, id := range eligible {
			if id == effectiveOrigin {
				return nil
			}
		}
		return fmt.Errorf("copy science mode requires a published non-relic source blueprint with positive copying activity")
	}
	if len(records) != 1 {
		return fmt.Errorf("copy science mode requires an explicit origin when multiple published origins exist")
	}
	if len(eligible) != 1 || eligible[0] != records[0].BlueprintID {
		return fmt.Errorf("copy science mode requires a published non-relic source blueprint with positive copying activity")
	}
	return nil
}

func validateTargetScienceModesSnapshot(ctx context.Context, tx pgx.Tx, userID int64, targets []Target,
	snapshot copiedDefaultsSnapshot) error {
	for _, target := range targets {
		if target.ScienceMode == "" {
			continue
		}
		origin := int64(0)
		if target.OriginID != nil {
			origin = *target.OriginID
		} else if userID > 0 {
			var err error
			origin, err = resolveCopiedDefaultOriginForRoute(ctx, tx, userID, snapshot,
				Route{ProductID: target.ProductID, Kind: target.RecipeKind, RecipeID: target.RecipeID}, nil)
			if err != nil {
				return err
			}
		} else {
			origin = copiedDefaultOrigin(snapshot.Blueprints, target.RecipeKind, target.RecipeID)
		}
		if err := validateScienceModeForRecipe(ctx, tx, target.RecipeKind, target.RecipeID, origin, target.ScienceMode); err != nil {
			return err
		}
	}
	return nil
}

type Job struct {
	ID       int64
	Revision int64
	// Saved marks a plan outside the production queue. The zero value is the
	// queue, so fixtures that predate saved plans stay queued.
	Saved bool
	Definition
}

// ListJobs reads the revision, job order and all target definitions from the
// caller's snapshot. Queued jobs come first in queue order, followed by saved
// plans by name, then ID. It does not commit the transaction or create a queue
// for an empty account, so page handlers can read jobs, targets and progress
// from one consistent snapshot.
func ListJobs(ctx context.Context, tx pgx.Tx, userID int64) (int64, []Job, error) {
	if userID <= 0 {
		return 0, nil, ErrNotFound
	}
	var revision int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(q.revision,1) FROM users u LEFT JOIN pipeline_queues q ON q.user_id=u.id WHERE u.id=$1`, userID).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, ErrNotFound
	}
	if err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id, revision, name, note, target_mode, max_depth, copied_defaults, queued
		FROM pipeline_jobs WHERE user_id=$1
		ORDER BY queued DESC, CASE WHEN queued THEN position END,
			CASE WHEN queued THEN NULL::text ELSE name END, id`, userID)
	if err != nil {
		return 0, nil, err
	}
	var jobs []Job
	for rows.Next() {
		var job Job
		var queued bool
		if err := rows.Scan(&job.ID, &job.Revision, &job.Name, &job.Note, &job.Mode, &job.MaxDepth, &job.Defaults, &queued); err != nil {
			rows.Close()
			return 0, nil, err
		}
		job.Saved = !queued
		jobs = append(jobs, job)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, nil, err
	}
	rows, err = tx.Query(ctx, `SELECT t.id,t.job_id,t.product_type_id,t.recipe_kind,t.recipe_id,t.runs_per_line,t.line_count,t.remainder_runs,
		t.material_efficiency_override,t.time_efficiency_override,t.facility_override,t.decryptor_override,t.origin_override,t.science_mode
		FROM pipeline_targets t JOIN pipeline_jobs j ON j.id=t.job_id WHERE j.user_id=$1
		ORDER BY j.queued DESC, CASE WHEN j.queued THEN j.position END,
			CASE WHEN j.queued THEN NULL::text ELSE j.name END, j.id, t.position, t.id`, userID)
	if err != nil {
		return 0, nil, err
	}
	byID := make(map[int64]int, len(jobs))
	for i := range jobs {
		byID[jobs[i].ID] = i
	}
	for rows.Next() {
		var jobID int64
		var target Target
		if err := rows.Scan(&target.ID, &jobID, &target.ProductID, &target.RecipeKind, &target.RecipeID, &target.RunsPerLine, &target.Lines, &target.RemainderRuns,
			&target.MaterialEfficiency, &target.TimeEfficiency, &target.FacilityID, &target.DecryptorOverride, &target.OriginID, &target.ScienceMode); err != nil {
			rows.Close()
			return 0, nil, err
		}
		index, ok := byID[jobID]
		if !ok {
			rows.Close()
			return 0, nil, fmt.Errorf("target references missing job")
		}
		jobs[index].Targets = append(jobs[index].Targets, target)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, nil, err
	}
	return revision, jobs, nil
}

// List reads the revision, job order and all target definitions from one
// repeatable-read snapshot. It does not create a queue for an empty account.
func (s Store) List(ctx context.Context, userID int64) (int64, []Job, error) {
	if userID <= 0 {
		return 0, nil, ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	revision, jobs, err := ListJobs(ctx, tx, userID)
	if err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return revision, jobs, nil
}

func validateDefinition(d Definition) error {
	name := strings.TrimSpace(d.Name)
	if len([]rune(name)) < 1 || len([]rune(name)) > 80 || len([]rune(d.Note)) > 4000 ||
		(d.Mode != "build_new" && d.Mode != "stock_target") || d.MaxDepth < 0 || d.MaxDepth > 32 || len(d.Targets) == 0 || len(d.Targets) > 100 {
		return fmt.Errorf("invalid pipeline definition")
	}
	var defaults map[string]json.RawMessage
	if len(d.Defaults) != 0 && (json.Unmarshal(d.Defaults, &defaults) != nil || defaults == nil) {
		return fmt.Errorf("invalid copied defaults")
	}
	totalLines := int64(0)
	seenIDs := make(map[int64]bool, len(d.Targets))
	for _, t := range d.Targets {
		if t.ID < 0 {
			return fmt.Errorf("invalid pipeline target")
		}
		if t.ID > 0 {
			if seenIDs[t.ID] {
				return fmt.Errorf("%w: duplicate pipeline target ID", ErrConflict)
			}
			seenIDs[t.ID] = true
		}
		if t.ProductID <= 0 || t.RecipeID <= 0 || t.RunsPerLine <= 0 || t.Lines <= 0 ||
			t.RemainderRuns < 0 || t.RemainderRuns >= t.RunsPerLine ||
			(t.MaterialEfficiency != nil && (t.RecipeKind != "blueprint" || *t.MaterialEfficiency < 0 || *t.MaterialEfficiency > 10)) ||
			(t.TimeEfficiency != nil && (t.RecipeKind != "blueprint" || *t.TimeEfficiency < 0 || *t.TimeEfficiency > 20)) ||
			(t.FacilityID != nil && (*t.FacilityID < 0 || t.RecipeKind == "planetary")) ||
			(t.DecryptorOverride != nil && (t.RecipeKind != "blueprint" || *t.DecryptorOverride < 0)) ||
			(t.OriginID != nil && (t.RecipeKind != "blueprint" || *t.OriginID <= 0)) ||
			(t.ScienceMode != "" && (t.RecipeKind != "blueprint" || !validScienceMode(t.ScienceMode))) ||
			(t.RecipeKind != "blueprint" && t.RecipeKind != "reaction" && t.RecipeKind != "planetary") {
			return fmt.Errorf("invalid pipeline target")
		}
		if _, err := targetTotalRuns(t.RunsPerLine, t.Lines, t.RemainderRuns); err != nil {
			return fmt.Errorf("invalid pipeline target")
		}
		if t.Lines > math.MaxInt64-totalLines {
			return fmt.Errorf("too many pipeline lines")
		}
		totalLines += t.Lines
		if totalLines > int64(MaxGrossLines) {
			return fmt.Errorf("too many pipeline lines")
		}
	}
	return nil
}

// publishedInventableBlueprint reports whether a recipe is a published,
// non-reaction blueprint with at least one published invention origin.
func publishedInventableBlueprint(ctx context.Context, tx pgx.Tx, recipeID int64) (bool, error) {
	if recipeID <= 0 {
		return false, nil
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM sde_blueprints b
		JOIN sde_types rt ON rt.type_id=b.blueprint_type_id AND rt.published=1
		WHERE b.blueprint_type_id=$1 AND NOT b.is_reaction
	) AND EXISTS(
		SELECT 1 FROM sde_invention i
		JOIN sde_types origin ON origin.type_id=i.blueprint_type_id AND origin.published=1
		WHERE i.product_type_id=$1
	)`, recipeID).Scan(&valid)
	return valid, err
}

func publishedInventionOrigin(ctx context.Context, tx pgx.Tx, recipeID, originID int64) (bool, error) {
	if recipeID <= 0 || originID <= 0 {
		return false, nil
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sde_invention i
		JOIN sde_types origin ON origin.type_id=i.blueprint_type_id AND origin.published=1
		WHERE i.product_type_id=$1 AND i.blueprint_type_id=$2)`, recipeID, originID).Scan(&valid)
	return valid, err
}

func publishedDecryptorType(ctx context.Context, tx pgx.Tx, typeID int64) (bool, error) {
	if typeID <= 0 {
		return false, nil
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sde_types
		WHERE type_id=$1 AND group_id=1304 AND published=1)`, typeID).Scan(&valid)
	return valid, err
}

func validateTargetDecryptors(ctx context.Context, tx pgx.Tx, targets []Target) error {
	for _, target := range targets {
		if target.DecryptorOverride == nil {
			continue
		}
		valid, err := publishedInventableBlueprint(ctx, tx, target.RecipeID)
		if err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("invention route or decryptor unavailable")
		}
		if *target.DecryptorOverride > 0 {
			decryptorValid, err := publishedDecryptorType(ctx, tx, *target.DecryptorOverride)
			if err != nil {
				return err
			}
			if !decryptorValid {
				return fmt.Errorf("invention route or decryptor unavailable")
			}
		}
	}
	return nil
}

func validateTargetReferences(ctx context.Context, tx pgx.Tx, userID int64, targets []Target) error {
	for _, target := range targets {
		if target.OriginID != nil {
			inventable, err := publishedInventableBlueprint(ctx, tx, target.RecipeID)
			if err != nil {
				return err
			}
			valid := false
			if inventable {
				valid, err = publishedInventionOrigin(ctx, tx, target.RecipeID, *target.OriginID)
				if err != nil {
					return err
				}
			}
			if !valid {
				return fmt.Errorf("invention origin unavailable")
			}
		}
		if target.FacilityID == nil || *target.FacilityID == 0 {
			continue
		}
		activity := "manufacturing"
		if target.RecipeKind == "reaction" {
			activity = "reaction"
		}
		var actual string
		err := tx.QueryRow(ctx, `SELECT activity FROM user_industry_facilities WHERE id=$1 AND user_id=$2`,
			*target.FacilityID, userID).Scan(&actual)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("facility is not owned by this account")
			}
			return err
		}
		if actual != activity {
			return fmt.Errorf("facility activity does not match target recipe")
		}
	}
	return nil
}

func lockQueue(ctx context.Context, tx pgx.Tx, userID, expectedRevision int64) error {
	if userID <= 0 || expectedRevision <= 0 {
		return fmt.Errorf("invalid owner or revision")
	}
	var id int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO pipeline_queues(user_id) VALUES($1) ON CONFLICT DO NOTHING`, userID); err != nil {
		return err
	}
	var revision int64
	if err := tx.QueryRow(ctx, `SELECT revision FROM pipeline_queues WHERE user_id=$1`, userID).Scan(&revision); err != nil {
		return err
	}
	if revision != expectedRevision {
		return ErrConflict
	}
	return nil
}

// Create appends an entire multi-target job or writes nothing. Callers must
// resolve and validate recipes and copied defaults from the SDE first.
func (s Store) Create(ctx context.Context, userID, expectedRevision int64, d Definition) (int64, error) {
	return s.create(ctx, userID, expectedRevision, d, false, true)
}

// CreateValidated is Create plus a BuildJobLayout check inside the same
// transaction, so missing recipes, overflows and line limits roll back the
// new job and its queue revision.
func (s Store) CreateValidated(ctx context.Context, userID, expectedRevision int64, d Definition) (int64, error) {
	return s.create(ctx, userID, expectedRevision, d, true, true)
}

// CreatePlan writes an entire multi-target saved plan directly outside the
// production queue or writes nothing. It uses the same validation, copied
// defaults and single queue-revision change as Create, without temporarily
// queueing the plan or reserving a queue position.
func (s Store) CreatePlan(ctx context.Context, userID, expectedRevision int64, d Definition) (int64, error) {
	return s.create(ctx, userID, expectedRevision, d, false, false)
}

// CreatePlanValidated is CreatePlan plus the same BuildJobLayout check as
// CreateValidated inside the same transaction.
func (s Store) CreatePlanValidated(ctx context.Context, userID, expectedRevision int64, d Definition) (int64, error) {
	return s.create(ctx, userID, expectedRevision, d, true, false)
}

func (s Store) create(ctx context.Context, userID, expectedRevision int64, d Definition, validateLayout, queued bool) (int64, error) {
	id, err := s.createTx(ctx, userID, expectedRevision, d, validateLayout, queued)
	return id, mapQueueConflict(err)
}

func (s Store) createTx(ctx context.Context, userID, expectedRevision int64, d Definition, validateLayout, queued bool) (int64, error) {
	if err := validateDefinition(d); err != nil {
		return 0, err
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return 0, err
	}
	if err := validateTargetDecryptors(ctx, tx, d.Targets); err != nil {
		return 0, err
	}
	if err := validateTargetReferences(ctx, tx, userID, d.Targets); err != nil {
		return 0, err
	}
	var snapshot copiedDefaultsSnapshot
	if len(d.Defaults) == 0 {
		snapshot, err = loadUserCopiedDefaults(ctx, tx, userID)
		if err != nil {
			return 0, err
		}
	} else {
		snapshot, err = parseCopiedDefaults(d.Defaults)
		if err != nil {
			return 0, err
		}
	}
	defaults, err := marshalCopiedDefaults(snapshot)
	if err != nil {
		return 0, err
	}
	if err := validateTargetScienceModesSnapshot(ctx, tx, userID, d.Targets, snapshot); err != nil {
		return 0, err
	}
	var id int64
	if queued {
		err = tx.QueryRow(ctx, `INSERT INTO pipeline_jobs (user_id,name,note,position,target_mode,max_depth,copied_defaults)
			SELECT $1,$2,$3,COALESCE(MAX(position)+1,0),$4,$5,$6::jsonb FROM pipeline_jobs WHERE user_id=$1 AND queued RETURNING id`,
			userID, strings.TrimSpace(d.Name), d.Note, d.Mode, d.MaxDepth, string(defaults)).Scan(&id)
	} else {
		// Saved plans do not occupy a queue position and are listed by name,
		// so insert them directly as non-queued without touching the queue
		// order or requiring a temporary queued row.
		err = tx.QueryRow(ctx, `INSERT INTO pipeline_jobs (user_id,name,note,position,target_mode,max_depth,copied_defaults,queued)
			VALUES($1,$2,$3,0,$4,$5,$6::jsonb,FALSE) RETURNING id`,
			userID, strings.TrimSpace(d.Name), d.Note, d.Mode, d.MaxDepth, string(defaults)).Scan(&id)
	}
	if err != nil {
		return 0, err
	}
	for i, t := range d.Targets {
		_, err = tx.Exec(ctx, `INSERT INTO pipeline_targets(job_id,position,product_type_id,recipe_kind,recipe_id,runs_per_line,line_count,remainder_runs,
			material_efficiency_override,time_efficiency_override,facility_override,decryptor_override,origin_override,science_mode)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, id, i, t.ProductID, t.RecipeKind, t.RecipeID, t.RunsPerLine, t.Lines, t.RemainderRuns,
			t.MaterialEfficiency, t.TimeEfficiency, t.FacilityID, t.DecryptorOverride, t.OriginID, t.ScienceMode)
		if err != nil {
			return 0, err
		}
	}
	if validateLayout {
		if _, err := s.BuildJobLayout(ctx, tx, userID, id); err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

// Reorder requires the exact set of owned queued IDs, preventing partial
// writes and accidental deletion, insertion or reordering of saved plans by a
// stale or malicious client.
func (s Store) Reorder(ctx context.Context, userID, expectedRevision int64, ids []int64) error {
	return mapQueueConflict(s.reorder(ctx, userID, expectedRevision, ids))
}

func (s Store) reorder(ctx context.Context, userID, expectedRevision int64, ids []int64) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM pipeline_jobs WHERE user_id=$1 AND queued`, userID)
	if err != nil {
		return err
	}
	existing := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		existing[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(ids) != len(existing) {
		return ErrConflict
	}
	for _, id := range ids {
		if !existing[id] {
			return ErrConflict
		}
		delete(existing, id)
	}
	for i, id := range ids {
		if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET position=$1 WHERE id=$2 AND user_id=$3 AND queued`, i, id, userID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetJobQueued moves an owned job between the production queue and saved
// plans in one transaction using the same owner and queue revision checks as
// other pipeline writes. Moving into the queue appends after all queued jobs;
// moving out leaves position untouched because saved plans ignore it.
func (s Store) SetJobQueued(ctx context.Context, userID, expectedRevision, jobID int64, queued bool) error {
	return mapQueueConflict(s.setJobQueued(ctx, userID, expectedRevision, jobID, queued))
}

func (s Store) setJobQueued(ctx context.Context, userID, expectedRevision, jobID int64, queued bool) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	var current bool
	err = tx.QueryRow(ctx, `SELECT queued FROM pipeline_jobs WHERE id=$1 AND user_id=$2 FOR UPDATE`,
		jobID, userID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if current == queued {
		return nil
	}
	if queued {
		var position int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(position)+1,0) FROM pipeline_jobs WHERE user_id=$1 AND queued`,
			userID).Scan(&position); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET queued=TRUE,position=$1,revision=revision+1,updated_at=now()
			WHERE id=$2 AND user_id=$3`, position, jobID, userID); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET queued=FALSE,revision=revision+1,updated_at=now()
			WHERE id=$1 AND user_id=$2`, jobID, userID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Delete removes an owned job and its targets and manual progress atomically.
func (s Store) Delete(ctx context.Context, userID, expectedRevision, jobID int64) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, jobID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetJobNote updates the job-level note without touching per-line historical
// notes or target definitions.
func (s Store) SetJobNote(ctx context.Context, userID, revision, jobID int64, note string) error {
	return mapQueueConflict(s.setJobNote(ctx, userID, revision, jobID, note))
}

func (s Store) setJobNote(ctx context.Context, userID, revision, jobID int64, note string) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	if len([]rune(note)) > 4000 {
		return fmt.Errorf("pipeline note is too long")
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET note=$1,revision=revision+1,updated_at=now()
		WHERE id=$2 AND user_id=$3`, note, jobID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Update replaces the definition atomically and invalidates both job and
// queue revisions. Supplied target IDs must belong to this job and remain
// stable across edits; zero IDs insert new rows and omitted IDs are deleted.
// Progress rows remain separate; a future plan renderer must match their
// definition signatures before displaying them as current.
func (s Store) Update(ctx context.Context, userID, expectedRevision, jobID int64, d Definition) error {
	return s.update(ctx, userID, expectedRevision, jobID, d, false)
}

// UpdateValidated is Update plus a BuildJobLayout check inside the same
// transaction, so invalid target changes roll back the entire edit.
func (s Store) UpdateValidated(ctx context.Context, userID, expectedRevision, jobID int64, d Definition) error {
	return s.update(ctx, userID, expectedRevision, jobID, d, true)
}

func (s Store) update(ctx context.Context, userID, expectedRevision, jobID int64, d Definition, validateLayout bool) error {
	return mapQueueConflict(s.updateTx(ctx, userID, expectedRevision, jobID, d, validateLayout))
}

func (s Store) updateTx(ctx context.Context, userID, expectedRevision, jobID int64, d Definition, validateLayout bool) error {
	if err := validateDefinition(d); err != nil {
		return err
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	if err := validateTargetDecryptors(ctx, tx, d.Targets); err != nil {
		return err
	}
	if err := validateTargetReferences(ctx, tx, userID, d.Targets); err != nil {
		return err
	}
	var defaults any
	var snapshot copiedDefaultsSnapshot
	if len(d.Defaults) > 0 {
		snapshot, err = parseCopiedDefaults(d.Defaults)
		if err != nil {
			return err
		}
		// Persist only the current blueprint-defaults document so historical
		// reaction keys are dropped instead of carried forward.
		raw, err := marshalCopiedDefaults(snapshot)
		if err != nil {
			return err
		}
		defaults = string(raw)
	} else {
		snapshot, err = readCopiedDefaultsSnapshot(ctx, tx, userID, jobID)
		if err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET name=$1,note=$2,target_mode=$3,max_depth=$4,copied_defaults=COALESCE($5::jsonb,copied_defaults),
		revision=revision+1,updated_at=now() WHERE id=$6 AND user_id=$7`,
		strings.TrimSpace(d.Name), d.Note, d.Mode, d.MaxDepth, defaults, jobID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	if err := validateTargetScienceModesSnapshot(ctx, tx, userID, d.Targets, snapshot); err != nil {
		return err
	}
	type targetIdentity struct {
		productID   int64
		recipeKind  string
		recipeID    int64
		runsPerLine int64
		lines       int64
		remainder   int64
	}
	rows, err := tx.Query(ctx, `SELECT id,product_type_id,recipe_kind,recipe_id,runs_per_line,line_count,remainder_runs FROM pipeline_targets WHERE job_id=$1`, jobID)
	if err != nil {
		return err
	}
	oldTargets := map[int64]targetIdentity{}
	for rows.Next() {
		var id int64
		var identity targetIdentity
		if err := rows.Scan(&id, &identity.productID, &identity.recipeKind, &identity.recipeID, &identity.runsPerLine, &identity.lines, &identity.remainder); err != nil {
			rows.Close()
			return err
		}
		oldTargets[id] = identity
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var kept, changedIdentity []int64
	for _, t := range d.Targets {
		if t.ID == 0 {
			continue
		}
		old, ok := oldTargets[t.ID]
		if !ok {
			return ErrConflict
		}
		kept = append(kept, t.ID)
		if old.productID != t.ProductID || old.recipeKind != t.RecipeKind || old.recipeID != t.RecipeID {
			changedIdentity = append(changedIdentity, t.ID)
		}
	}
	if len(kept) == 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM pipeline_targets WHERE job_id=$1`, jobID); err != nil {
			return err
		}
	} else if _, err = tx.Exec(ctx, `DELETE FROM pipeline_targets WHERE job_id=$1 AND NOT (id=ANY($2::bigint[]))`, jobID, kept); err != nil {
		return err
	}
	for i, t := range d.Targets {
		if t.ID > 0 {
			remainder := t.RemainderRuns
			if remainder == 0 {
				if old, ok := oldTargets[t.ID]; ok && old.runsPerLine == t.RunsPerLine && old.lines == t.Lines {
					remainder = old.remainder
				}
			}
			tag, err = tx.Exec(ctx, `UPDATE pipeline_targets SET position=$1,product_type_id=$2,recipe_kind=$3,recipe_id=$4,
				runs_per_line=$5,line_count=$6,remainder_runs=$7,material_efficiency_override=$8,time_efficiency_override=$9,
				facility_override=$10,decryptor_override=$11,origin_override=$12,science_mode=$13
				WHERE id=$14 AND job_id=$15`,
				i, t.ProductID, t.RecipeKind, t.RecipeID, t.RunsPerLine, t.Lines, remainder,
				t.MaterialEfficiency, t.TimeEfficiency, t.FacilityID, t.DecryptorOverride, t.OriginID, t.ScienceMode, t.ID, jobID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrConflict
			}
		} else if _, err = tx.Exec(ctx, `INSERT INTO pipeline_targets(job_id,position,product_type_id,recipe_kind,recipe_id,runs_per_line,line_count,remainder_runs,
			material_efficiency_override,time_efficiency_override,facility_override,decryptor_override,origin_override,science_mode)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, jobID, i, t.ProductID, t.RecipeKind, t.RecipeID, t.RunsPerLine, t.Lines, t.RemainderRuns,
			t.MaterialEfficiency, t.TimeEfficiency, t.FacilityID, t.DecryptorOverride, t.OriginID, t.ScienceMode); err != nil {
			return err
		}
	}
	// Target-scoped intermediate overrides belong to one owned root branch.
	// Remove them with their target or when its product/recipe identity
	// changes; global overrides (target_id=0) and unchanged targets survive
	// reorders, renames, split/run edits and Make/Buy toggles.
	if len(kept) == 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM pipeline_overrides WHERE job_id=$1 AND target_id > 0`, jobID); err != nil {
			return err
		}
	} else if _, err = tx.Exec(ctx, `DELETE FROM pipeline_overrides WHERE job_id=$1 AND target_id > 0 AND NOT (target_id=ANY($2::bigint[]))`, jobID, kept); err != nil {
		return err
	}
	if len(changedIdentity) > 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM pipeline_overrides WHERE job_id=$1 AND target_id=ANY($2::bigint[])`, jobID, changedIdentity); err != nil {
			return err
		}
	}
	if validateLayout {
		if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
