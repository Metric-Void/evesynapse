package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Site is the resolved saved-facility decision for one step. Review means an
// explicit or copied site is unavailable/ineligible and the plan must keep
// base estimates visible instead of silently choosing another site.
type Site struct {
	ID          int64
	Name        string
	Source      string
	Explanation string
	Material    float64
	Time        float64
	Cost        float64
	Review      bool
}

// Override is one job-wide intermediate setting. TargetID is retained for
// compatibility and legacy branch rows, but only zero (job-wide) overrides are
// supported and returned. Nil fields inherit copied defaults; facility_id 0
// explicitly requests automatic selection; decryptor_type_id 0 explicitly
// means no decryptor.
type Override struct {
	TargetID           int64
	ProductID          int64
	MaterialEfficiency *int32
	TimeEfficiency     *int32
	MaxRunsPerLine     *int64
	FacilityID         *int64
	DecryptorTypeID    *int64
	OriginID           *int64
	ScienceMode        string
}

func overrideIsEmpty(o Override) bool {
	return o.MaterialEfficiency == nil && o.TimeEfficiency == nil && o.MaxRunsPerLine == nil &&
		o.FacilityID == nil && o.DecryptorTypeID == nil && o.OriginID == nil && o.ScienceMode == ""
}

func validateOverrideShape(o Override) error {
	if o.TargetID < 0 || o.ProductID <= 0 {
		return fmt.Errorf("invalid pipeline override")
	}
	if o.TargetID > 0 {
		return fmt.Errorf("target-specific pipeline overrides are not supported")
	}
	if o.MaterialEfficiency != nil && (*o.MaterialEfficiency < 0 || *o.MaterialEfficiency > 10) {
		return fmt.Errorf("invalid material efficiency override")
	}
	if o.TimeEfficiency != nil && (*o.TimeEfficiency < 0 || *o.TimeEfficiency > 20) {
		return fmt.Errorf("invalid time efficiency override")
	}
	if o.MaxRunsPerLine != nil && *o.MaxRunsPerLine <= 0 {
		return fmt.Errorf("invalid maximum runs override")
	}
	if o.FacilityID != nil && *o.FacilityID < 0 {
		return fmt.Errorf("invalid facility override")
	}
	if o.DecryptorTypeID != nil && *o.DecryptorTypeID < 0 {
		return fmt.Errorf("invalid decryptor override")
	}
	if o.OriginID != nil && *o.OriginID <= 0 {
		return fmt.Errorf("invalid invention origin override")
	}
	if !validScienceMode(o.ScienceMode) {
		return fmt.Errorf("invalid science mode override")
	}
	return nil
}

// ReadOverrides returns the job-wide intermediate overrides for an owned job
// from the caller's consistent snapshot, ordered by product. Legacy
// target-specific rows remain stored but inert and are never returned.
func ReadOverrides(ctx context.Context, tx pgx.Tx, userID, jobID int64) ([]Override, error) {
	if userID <= 0 || jobID <= 0 {
		return nil, ErrNotFound
	}
	var owned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pipeline_jobs WHERE id=$1 AND user_id=$2)`, jobID, userID).Scan(&owned); err != nil {
		return nil, err
	}
	if !owned {
		return nil, ErrNotFound
	}
	rows, err := tx.Query(ctx, `SELECT target_id,product_type_id,material_efficiency,time_efficiency,
		max_runs_per_line,facility_id,decryptor_type_id,origin_id,science_mode
		FROM pipeline_overrides WHERE job_id=$1 AND target_id=0 ORDER BY product_type_id`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Override
	for rows.Next() {
		var o Override
		if err := rows.Scan(&o.TargetID, &o.ProductID, &o.MaterialEfficiency, &o.TimeEfficiency,
			&o.MaxRunsPerLine, &o.FacilityID, &o.DecryptorTypeID, &o.OriginID, &o.ScienceMode); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func findOverrideStep(layout Layout, productID int64) (Step, bool) {
	for _, step := range layout.Steps {
		if step.Root || step.ProductID != productID {
			continue
		}
		return step, true
	}
	return Step{}, false
}

func validateOverrideCompatibility(ctx context.Context, tx pgx.Tx, userID int64, step Step, o Override) error {
	switch step.Kind {
	case "blueprint":
	case "reaction":
		if o.MaterialEfficiency != nil || o.TimeEfficiency != nil {
			return fmt.Errorf("material and time efficiency overrides require a blueprint recipe")
		}
		if o.DecryptorTypeID != nil || o.OriginID != nil {
			return fmt.Errorf("invention overrides require a blueprint recipe")
		}
	case "planetary":
		if o.MaterialEfficiency != nil || o.TimeEfficiency != nil || o.DecryptorTypeID != nil ||
			o.OriginID != nil || o.FacilityID != nil {
			return fmt.Errorf("override is not applicable to planetary production")
		}
	default:
		return fmt.Errorf("intermediate recipe kind %q is not overridable", step.Kind)
	}
	if o.FacilityID != nil && *o.FacilityID > 0 {
		activity := "manufacturing"
		if step.Kind == "reaction" {
			activity = "reaction"
		}
		var actual string
		err := tx.QueryRow(ctx, `SELECT activity FROM user_industry_facilities WHERE id=$1 AND user_id=$2`,
			*o.FacilityID, userID).Scan(&actual)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("facility is not owned by this account")
			}
			return err
		}
		if actual != activity {
			return fmt.Errorf("facility activity does not match intermediate recipe")
		}
	}
	if o.DecryptorTypeID != nil {
		inventable, err := publishedInventableBlueprint(ctx, tx, step.RecipeID)
		if err != nil {
			return err
		}
		valid := inventable
		if valid && *o.DecryptorTypeID > 0 {
			valid, err = publishedDecryptorType(ctx, tx, *o.DecryptorTypeID)
			if err != nil {
				return err
			}
		}
		if !valid {
			return fmt.Errorf("invention route or decryptor unavailable")
		}
	}
	if o.OriginID != nil {
		inventable, err := publishedInventableBlueprint(ctx, tx, step.RecipeID)
		if err != nil {
			return err
		}
		valid := false
		if inventable {
			valid, err = publishedInventionOrigin(ctx, tx, step.RecipeID, *o.OriginID)
			if err != nil {
				return err
			}
		}
		if !valid {
			return fmt.Errorf("invention origin unavailable")
		}
	}
	return nil
}

// SetOverride writes one complete job-wide override row; nil fields reset
// those fields to inherited defaults, and an all-blank override removes the
// job-wide row. Target-specific overrides are rejected.
func (s Store) SetOverride(ctx context.Context, userID, revision, jobID int64, o Override) error {
	return mapQueueConflict(s.setOverride(ctx, userID, revision, jobID, o))
}

func (s Store) setOverride(ctx context.Context, userID, revision, jobID int64, o Override) error {
	if jobID <= 0 {
		return ErrNotFound
	}
	if err := validateOverrideShape(o); err != nil {
		return err
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	if err := checkOwnedJob(ctx, tx, userID, jobID); err != nil {
		return err
	}
	if overrideIsEmpty(o) {
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_overrides WHERE job_id=$1 AND target_id=0 AND product_type_id=$2`,
			jobID, o.ProductID); err != nil {
			return err
		}
		if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
			return err
		}
		return s.finishQueueMutation(ctx, tx, userID, jobID)
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	step, found := findOverrideStep(layout, o.ProductID)
	if !found {
		return ErrNotFound
	}
	if step.Key == "" {
		return ErrConflict
	}
	if err := validateOverrideCompatibility(ctx, tx, userID, step, o); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency,time_efficiency,max_runs_per_line,facility_id,decryptor_type_id,origin_id,science_mode,updated_at)
		VALUES($1,0,$2,$3,$4,$5,$6,$7,$8,$9,now())
		ON CONFLICT(job_id,target_id,product_type_id) DO UPDATE SET
		material_efficiency=EXCLUDED.material_efficiency,time_efficiency=EXCLUDED.time_efficiency,
		max_runs_per_line=EXCLUDED.max_runs_per_line,facility_id=EXCLUDED.facility_id,
		decryptor_type_id=EXCLUDED.decryptor_type_id,origin_id=EXCLUDED.origin_id,
		science_mode=EXCLUDED.science_mode,updated_at=now()`,
		jobID, o.ProductID, o.MaterialEfficiency, o.TimeEfficiency, o.MaxRunsPerLine,
		o.FacilityID, o.DecryptorTypeID, o.OriginID, o.ScienceMode); err != nil {
		return err
	}
	updatedLayout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	finalStep, found := findOverrideStep(updatedLayout, o.ProductID)
	if !found || finalStep.Key == "" {
		return ErrConflict
	}
	if o.ScienceMode != "" {
		origin := finalStep.OriginID
		if o.OriginID != nil {
			origin = *o.OriginID
		} else if origin == 0 {
			copied, err := readCopiedDefaults(ctx, tx, userID, jobID)
			if err != nil {
				return err
			}
			origin = copiedDefaultOrigin(copied, finalStep.Kind, finalStep.RecipeID)
		}
		if err := validateScienceModeForRecipe(ctx, tx, finalStep.Kind, finalStep.RecipeID, origin, o.ScienceMode); err != nil {
			return err
		}
	}
	return s.finishQueueMutation(ctx, tx, userID, jobID)
}

// checkOwnedJob verifies job ownership without changing state; the
// empty-override clear path still needs this before deleting stale rows.
func checkOwnedJob(ctx context.Context, tx pgx.Tx, userID, jobID int64) error {
	if userID <= 0 || jobID <= 0 {
		return ErrNotFound
	}
	var owned bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pipeline_jobs WHERE id=$1 AND user_id=$2)`,
		jobID, userID).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return ErrNotFound
	}
	return nil
}

func (s Store) finishQueueMutation(ctx context.Context, tx pgx.Tx, userID, jobID int64) error {
	if _, err := tx.Exec(ctx, `UPDATE pipeline_jobs SET revision=revision+1,updated_at=now() WHERE id=$1 AND user_id=$2`,
		jobID, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ResetChoice removes an intermediate explicit Make/Buy choice so copied
// defaults apply again. It is safe for a product that is also a root target.
func (s Store) ResetChoice(ctx context.Context, userID, revision, jobID, productID int64) error {
	return mapQueueConflict(s.resetChoice(ctx, userID, revision, jobID, productID))
}

func (s Store) resetChoice(ctx context.Context, userID, revision, jobID, productID int64) error {
	if jobID <= 0 || productID <= 0 {
		return ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockQueue(ctx, tx, userID, revision); err != nil {
		return err
	}
	if err := checkOwnedJob(ctx, tx, userID, jobID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=$2`,
		jobID, productID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
		return err
	}
	return s.finishQueueMutation(ctx, tx, userID, jobID)
}
