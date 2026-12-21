package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// PlanStepEdit is one job-specific Plan Runs popup edit. TargetID zero edits
// the job-wide intermediate settings for ProductID; a positive TargetID edits
// that root target row. RunsPerLine is the maximum runs on one line; ME and TE
// are explicit efficiency overrides, or nil to leave the existing inherited /
// explicit value untouched. Reset restores the inherited defaults for the
// popup fields while preserving unrelated settings (site, decryptor, origin,
// science mode, facility, target quantity and manual progress).
type PlanStepEdit struct {
	ProductID   int64
	TargetID    int64
	RunsPerLine int64
	ME          *int32
	TE          *int32
	Reset       bool
}

// splitTargetTotalRuns splits an unchanged total committed run count under a
// new maximum runs-per-line. Lines is the physical line count and remainder
// is the final line's runs when shorter than runsPerLine (zero if even).
func splitTargetTotalRuns(total, runsPerLine int64) (lines, remainder int64, err error) {
	if total <= 0 || runsPerLine <= 0 {
		return 0, 0, fmt.Errorf("invalid target runs")
	}
	full := total / runsPerLine
	tail := total % runsPerLine
	if full == 0 {
		return 1, tail, nil
	}
	if tail == 0 {
		return full, 0, nil
	}
	if full == math.MaxInt64 {
		return 0, 0, fmt.Errorf("invalid target runs")
	}
	return full + 1, tail, nil
}

func mergeEfficiencyOverride(existing *int32, submitted *int32, effective int64) *int32 {
	if submitted == nil {
		return existing
	}
	if existing != nil {
		if int64(*submitted) == int64(*existing) {
			return existing
		}
		value := *submitted
		return &value
	}
	if int64(*submitted) == effective {
		// A split-only save posts the current effective values. Leaving the
		// inherited setting unpinned preserves ME/TE history and defaults.
		return nil
	}
	value := *submitted
	return &value
}

// planStepDefaultCap returns the inherited runs-per-line cap for a target
// reset: a copied blueprint/formula maximum when one exists, otherwise the
// resolved invented copy's licensed runs (with any selected decryptor delta).
func mergeMaxRunsOverride(existing *int64, submitted int64, step Step) *int64 {
	if existing != nil {
		if *existing == submitted {
			return existing
		}
		value := submitted
		return &value
	}
	effective := step.MaxRunsPerLine
	if effective <= 0 || effective == math.MaxInt64 {
		effective = step.Runs
	}
	if submitted == effective {
		// A no-op popup save posts the inherited/displayed per-line cap.
		// Leave it unpinned instead of storing a redundant override.
		return nil
	}
	value := submitted
	return &value
}

func planStepDefaultCap(ctx context.Context, tx pgx.Tx, userID, jobID int64, step Step) (int64, bool, error) {
	snapshot, err := readCopiedDefaultsSnapshot(ctx, tx, userID, jobID)
	if err != nil {
		return 0, false, err
	}
	resolver, err := newBlueprintDefaultResolver(ctx, tx, userID, snapshot)
	if err != nil {
		return 0, false, err
	}
	route := Route{ProductID: step.ProductID, Kind: step.Kind, RecipeID: step.RecipeID}
	var raw *UnrefinedRecipe
	if step.Unrefined != nil {
		raw = &UnrefinedRecipe{Entry: ReactionCatalogEntry{Pair: step.Unrefined.Pair}}
		route = Route{ProductID: step.Unrefined.Pair.ProductID, Kind: "reaction", RecipeID: step.Unrefined.Pair.NormalFormula}
	}
	var productGroupID int64
	if raw == nil {
		productGroupID, err = loadProductTypeGroup(ctx, tx, step.ProductID)
		if err != nil {
			return 0, false, err
		}
	}
	if d, ok := resolver.resolve(route, raw, productGroupID, nil); ok {
		if d.MaxRunsPerLine > 0 {
			return d.MaxRunsPerLine, true, nil
		}
		return 0, false, nil
	}
	if step.Kind != "blueprint" || step.ScienceMode == "existing" || step.OriginID <= 0 {
		return 0, false, nil
	}
	records, err := loadPublishedInventionOrigins(ctx, tx, []int64{step.RecipeID})
	if err != nil {
		return 0, false, err
	}
	var runs int64
	for _, record := range records[step.RecipeID] {
		if record.BlueprintID == step.OriginID && record.Runs > 0 {
			runs = record.Runs
			break
		}
	}
	if runs <= 0 {
		return 0, false, nil
	}
	if step.DecryptorID > 0 {
		decryptors, err := loadInventionDecryptors(ctx, tx, []int64{step.DecryptorID})
		if err != nil {
			return 0, false, err
		}
		if d, ok := decryptors[step.DecryptorID]; ok {
			if d.RunsDelta < 0 && runs <= -d.RunsDelta {
				return 0, false, fmt.Errorf("invalid invention runs per copy")
			}
			if d.RunsDelta > 0 && runs > math.MaxInt64-d.RunsDelta {
				return 0, false, fmt.Errorf("invalid invention runs per copy")
			}
			runs += d.RunsDelta
		}
	}
	if runs <= 0 {
		return 0, false, fmt.Errorf("invalid invention runs per copy")
	}
	return runs, true, nil
}

// EditPlanStep validates ownership, locks the account queue and edits one
// target or job-wide intermediate product without changing unrelated fields.
// Stale revisions return ErrConflict; foreign jobs, targets and products
// return ErrNotFound.
func (s Store) EditPlanStep(ctx context.Context, userID, revision, jobID int64, edit PlanStepEdit) error {
	return mapQueueConflict(s.editPlanStep(ctx, userID, revision, jobID, edit))
}

func (s Store) editPlanStep(ctx context.Context, userID, revision, jobID int64, edit PlanStepEdit) error {
	if userID <= 0 || revision <= 0 || jobID <= 0 || edit.ProductID <= 0 || edit.TargetID < 0 {
		return fmt.Errorf("invalid plan step edit")
	}
	if !edit.Reset && edit.RunsPerLine <= 0 {
		return fmt.Errorf("invalid runs per line")
	}
	if edit.ME != nil && (*edit.ME < 0 || *edit.ME > 10) {
		return fmt.Errorf("invalid material efficiency")
	}
	if edit.TE != nil && (*edit.TE < 0 || *edit.TE > 20) {
		return fmt.Errorf("invalid time efficiency")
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
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		return err
	}
	if edit.TargetID > 0 {
		var oldProductID int64
		var kind string
		var oldRuns, oldLines, oldRemainder int64
		var oldME, oldTE *int32
		err := tx.QueryRow(ctx, `SELECT product_type_id,recipe_kind,runs_per_line,line_count,remainder_runs,
			material_efficiency_override,time_efficiency_override
			FROM pipeline_targets WHERE id=$1 AND job_id=$2 FOR UPDATE`,
			edit.TargetID, jobID).Scan(&oldProductID, &kind, &oldRuns, &oldLines, &oldRemainder, &oldME, &oldTE)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if oldProductID != edit.ProductID {
			return ErrNotFound
		}
		var step Step
		found := false
		for _, candidate := range layout.Steps {
			if candidate.Root && candidate.TargetID == edit.TargetID && candidate.ProductID == edit.ProductID {
				step = candidate
				found = true
				break
			}
		}
		if !found {
			return ErrNotFound
		}
		newRuns, newLines, newRemainder := oldRuns, oldLines, oldRemainder
		if edit.Reset {
			if defaultCap, ok, err := planStepDefaultCap(ctx, tx, userID, jobID, step); err != nil {
				return err
			} else if ok && defaultCap != oldRuns {
				total, err := targetTotalRuns(oldRuns, oldLines, oldRemainder)
				if err != nil {
					return err
				}
				newLines, newRemainder, err = splitTargetTotalRuns(total, defaultCap)
				if err != nil {
					return err
				}
				newRuns = defaultCap
			}
		} else if edit.RunsPerLine != oldRuns {
			total, err := targetTotalRuns(oldRuns, oldLines, oldRemainder)
			if err != nil {
				return err
			}
			newLines, newRemainder, err = splitTargetTotalRuns(total, edit.RunsPerLine)
			if err != nil {
				return err
			}
			newRuns = edit.RunsPerLine
		}
		newME, newTE := oldME, oldTE
		if kind == "blueprint" {
			if edit.Reset {
				newME, newTE = nil, nil
			} else {
				newME = mergeEfficiencyOverride(oldME, edit.ME, step.ME)
				newTE = mergeEfficiencyOverride(oldTE, edit.TE, step.TE)
			}
		} else if (edit.ME != nil && *edit.ME != 0) || (edit.TE != nil && *edit.TE != 0) {
			return fmt.Errorf("efficiency overrides require a blueprint recipe")
		}
		tag, err := tx.Exec(ctx, `UPDATE pipeline_targets SET runs_per_line=$1,line_count=$2,remainder_runs=$3,
			material_efficiency_override=$4,time_efficiency_override=$5 WHERE id=$6 AND job_id=$7`,
			newRuns, newLines, newRemainder, newME, newTE, edit.TargetID, jobID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrNotFound
		}
		if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
			return err
		}
		return s.finishQueueMutation(ctx, tx, userID, jobID)
	}

	var step Step
	found := false
	for _, candidate := range layout.Steps {
		if !candidate.Root && candidate.ProductID == edit.ProductID {
			step = candidate
			found = true
			break
		}
	}
	if !found {
		return ErrNotFound
	}
	current := Override{TargetID: 0, ProductID: edit.ProductID}
	err = tx.QueryRow(ctx, `SELECT material_efficiency,time_efficiency,max_runs_per_line,facility_id,decryptor_type_id,origin_id,science_mode
		FROM pipeline_overrides WHERE job_id=$1 AND target_id=0 AND product_type_id=$2`,
		jobID, edit.ProductID).Scan(&current.MaterialEfficiency, &current.TimeEfficiency, &current.MaxRunsPerLine,
		&current.FacilityID, &current.DecryptorTypeID, &current.OriginID, &current.ScienceMode)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	next := current
	if edit.Reset {
		next.MaterialEfficiency = nil
		next.TimeEfficiency = nil
		next.MaxRunsPerLine = nil
	} else {
		next.MaxRunsPerLine = mergeMaxRunsOverride(current.MaxRunsPerLine, edit.RunsPerLine, step)
		if step.Kind == "blueprint" {
			next.MaterialEfficiency = mergeEfficiencyOverride(current.MaterialEfficiency, edit.ME, step.ME)
			next.TimeEfficiency = mergeEfficiencyOverride(current.TimeEfficiency, edit.TE, step.TE)
		} else if (edit.ME != nil && *edit.ME != 0) || (edit.TE != nil && *edit.TE != 0) {
			return fmt.Errorf("efficiency overrides require a blueprint recipe")
		}
	}
	if err := validateOverrideShape(next); err != nil {
		return err
	}
	if err := validateOverrideCompatibility(ctx, tx, userID, step, next); err != nil {
		return err
	}
	if overrideIsEmpty(next) {
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_overrides WHERE job_id=$1 AND target_id=0 AND product_type_id=$2`,
			jobID, edit.ProductID); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency,time_efficiency,max_runs_per_line,facility_id,decryptor_type_id,origin_id,science_mode,updated_at)
		VALUES($1,0,$2,$3,$4,$5,$6,$7,$8,$9,now())
		ON CONFLICT(job_id,target_id,product_type_id) DO UPDATE SET
		material_efficiency=EXCLUDED.material_efficiency,time_efficiency=EXCLUDED.time_efficiency,
		max_runs_per_line=EXCLUDED.max_runs_per_line,facility_id=EXCLUDED.facility_id,
		decryptor_type_id=EXCLUDED.decryptor_type_id,origin_id=EXCLUDED.origin_id,
		science_mode=EXCLUDED.science_mode,updated_at=now()`,
		jobID, edit.ProductID, next.MaterialEfficiency, next.TimeEfficiency, next.MaxRunsPerLine,
		next.FacilityID, next.DecryptorTypeID, next.OriginID, next.ScienceMode); err != nil {
		return err
	}
	if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
		return err
	}
	return s.finishQueueMutation(ctx, tx, userID, jobID)
}
