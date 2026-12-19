package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrConflict = errors.New("pipeline queue changed")
var ErrNotFound = errors.New("pipeline job not found")

// Store owns queue writes. Every mutation locks the user's row before checking
// the queue revision, including the first mutation of a newly created queue.
type Store struct{ Pool *pgxpool.Pool }

type Target struct {
	ProductID          int64
	RecipeKind         string
	RecipeID           int64
	RunsPerLine        int64
	Lines              int64
	MaterialEfficiency *int32
	DecryptorOverride  *int64
}

type Definition struct {
	Name     string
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
}

func copyBlueprintDefaults(ctx context.Context, tx pgx.Tx, userID int64) (json.RawMessage, error) {
	// Include intermediate settings too: make/buy choices can expose their
	// recipes after this job is created, and must not silently use new defaults.
	rows, err := tx.Query(ctx, `SELECT recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,
		max_runs_per_line,decryptor_type_id,facility_id FROM pipeline_blueprint_defaults
		WHERE user_id=$1 ORDER BY recipe_kind,recipe_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var defaults []BlueprintDefault
	for rows.Next() {
		var d BlueprintDefault
		if err := rows.Scan(&d.RecipeKind, &d.RecipeID, &d.MakeProduct, &d.MaterialEfficiency,
			&d.TimeEfficiency, &d.MaxRunsPerLine, &d.DecryptorTypeID, &d.FacilityID); err != nil {
			return nil, err
		}
		defaults = append(defaults, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(defaults) == 0 {
		return json.RawMessage(`{}`), nil
	}
	raw, err := json.Marshal(struct {
		Blueprints []BlueprintDefault `json:"blueprints"`
	}{Blueprints: defaults})
	return raw, err
}

type Job struct {
	ID       int64
	Revision int64
	Definition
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
	var revision int64
	err = tx.QueryRow(ctx, `SELECT COALESCE(q.revision,1) FROM users u LEFT JOIN pipeline_queues q ON q.user_id=u.id WHERE u.id=$1`, userID).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, ErrNotFound
	}
	if err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id, revision, name, target_mode, max_depth, copied_defaults
		FROM pipeline_jobs WHERE user_id=$1 ORDER BY position,id`, userID)
	if err != nil {
		return 0, nil, err
	}
	var jobs []Job
	for rows.Next() {
		var job Job
		if err := rows.Scan(&job.ID, &job.Revision, &job.Name, &job.Mode, &job.MaxDepth, &job.Defaults); err != nil {
			rows.Close()
			return 0, nil, err
		}
		jobs = append(jobs, job)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, nil, err
	}
	rows, err = tx.Query(ctx, `SELECT t.job_id,t.product_type_id,t.recipe_kind,t.recipe_id,t.runs_per_line,t.line_count,t.material_efficiency_override,t.decryptor_override
		FROM pipeline_targets t JOIN pipeline_jobs j ON j.id=t.job_id WHERE j.user_id=$1
		ORDER BY j.position,j.id,t.position,t.id`, userID)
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
		if err := rows.Scan(&jobID, &target.ProductID, &target.RecipeKind, &target.RecipeID, &target.RunsPerLine, &target.Lines, &target.MaterialEfficiency, &target.DecryptorOverride); err != nil {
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
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return revision, jobs, nil
}

func validateDefinition(d Definition) error {
	name := strings.TrimSpace(d.Name)
	if len([]rune(name)) < 1 || len([]rune(name)) > 80 || (d.Mode != "build_new" && d.Mode != "stock_target") || d.MaxDepth < 0 || d.MaxDepth > 32 || len(d.Targets) == 0 || len(d.Targets) > 100 {
		return fmt.Errorf("invalid pipeline definition")
	}
	var defaults map[string]json.RawMessage
	if len(d.Defaults) != 0 && (json.Unmarshal(d.Defaults, &defaults) != nil || defaults == nil) {
		return fmt.Errorf("invalid copied defaults")
	}
	for _, t := range d.Targets {
		if t.ProductID <= 0 || t.RecipeID <= 0 || t.RunsPerLine <= 0 || t.Lines <= 0 ||
			t.RunsPerLine > math.MaxInt64/t.Lines ||
			(t.MaterialEfficiency != nil && (t.RecipeKind != "blueprint" || *t.MaterialEfficiency < 0 || *t.MaterialEfficiency > 10)) ||
			(t.DecryptorOverride != nil && (t.RecipeKind != "blueprint" || *t.DecryptorOverride < 0)) ||
			(t.RecipeKind != "blueprint" && t.RecipeKind != "reaction" && t.RecipeKind != "planetary") {
			return fmt.Errorf("invalid pipeline target")
		}
	}
	return nil
}

func validateTargetDecryptors(ctx context.Context, tx pgx.Tx, targets []Target) error {
	for _, target := range targets {
		if target.DecryptorOverride == nil {
			continue
		}
		var valid bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sde_invention WHERE product_type_id=$1)
			AND ($2::bigint=0 OR EXISTS(SELECT 1 FROM sde_types WHERE type_id=$2 AND group_id=1304 AND published=1))`,
			target.RecipeID, *target.DecryptorOverride).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("invention route or decryptor unavailable")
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
	if err := validateDefinition(d); err != nil {
		return 0, err
	}
	tx, err := s.Pool.Begin(ctx)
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
	defaults := d.Defaults
	if len(defaults) == 0 {
		defaults, err = copyBlueprintDefaults(ctx, tx, userID)
		if err != nil {
			return 0, err
		}
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO pipeline_jobs (user_id,name,position,target_mode,max_depth,copied_defaults)
		SELECT $1,$2,COALESCE(MAX(position)+1,0),$3,$4,$5::jsonb FROM pipeline_jobs WHERE user_id=$1 RETURNING id`,
		userID, strings.TrimSpace(d.Name), d.Mode, d.MaxDepth, string(defaults)).Scan(&id)
	if err != nil {
		return 0, err
	}
	for i, t := range d.Targets {
		_, err = tx.Exec(ctx, `INSERT INTO pipeline_targets(job_id,position,product_type_id,recipe_kind,recipe_id,runs_per_line,line_count,material_efficiency_override,decryptor_override)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, i, t.ProductID, t.RecipeKind, t.RecipeID, t.RunsPerLine, t.Lines, t.MaterialEfficiency, t.DecryptorOverride)
		if err != nil {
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

// Reorder requires the exact set of owned IDs, preventing partial writes and
// accidental deletion or insertion by a stale or malicious client.
func (s Store) Reorder(ctx context.Context, userID, expectedRevision int64, ids []int64) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, expectedRevision); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM pipeline_jobs WHERE user_id=$1`, userID)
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
	for i, id := range ids {
		if !existing[id] {
			return ErrConflict
		}
		delete(existing, id)
		if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET position=$1 WHERE id=$2 AND user_id=$3`, i, id, userID); err != nil {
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

// Update replaces the definition atomically and invalidates both job and
// queue revisions. Progress rows remain separate; a future plan renderer
// must match their definition signatures before displaying them as current.
func (s Store) Update(ctx context.Context, userID, expectedRevision, jobID int64, d Definition) error {
	if err := validateDefinition(d); err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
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
	var defaults any
	if len(d.Defaults) > 0 {
		defaults = string(d.Defaults)
	}
	tag, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET name=$1,target_mode=$2,max_depth=$3,copied_defaults=COALESCE($4::jsonb,copied_defaults),
		revision=revision+1,updated_at=now() WHERE id=$5 AND user_id=$6`,
		strings.TrimSpace(d.Name), d.Mode, d.MaxDepth, defaults, jobID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	if _, err = tx.Exec(ctx, `DELETE FROM pipeline_targets WHERE job_id=$1`, jobID); err != nil {
		return err
	}
	for i, t := range d.Targets {
		if _, err = tx.Exec(ctx, `INSERT INTO pipeline_targets(job_id,position,product_type_id,recipe_kind,recipe_id,runs_per_line,line_count,material_efficiency_override,decryptor_override)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, jobID, i, t.ProductID, t.RecipeKind, t.RecipeID, t.RunsPerLine, t.Lines, t.MaterialEfficiency, t.DecryptorOverride); err != nil {
			return err
		}
		// A final target owns its route; an old intermediate override for
		// the same product would otherwise conflict with the definition.
		if _, err = tx.Exec(ctx, `DELETE FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=$2`, jobID, t.ProductID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
