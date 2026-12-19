package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SaveBlueprintDefault validates ownership and current SDE evidence before
// storing a preference. Existing jobs retain their copied snapshot.
func (s Store) SaveBlueprintDefault(ctx context.Context, userID int64, d BlueprintDefault) error {
	if userID <= 0 || d.RecipeID <= 0 || (d.RecipeKind != "blueprint" && d.RecipeKind != "reaction") ||
		d.MaterialEfficiency < 0 || d.MaterialEfficiency > 10 || d.TimeEfficiency < 0 || d.TimeEfficiency > 20 ||
		d.MaxRunsPerLine <= 0 || (d.RecipeKind == "reaction" && (d.MaterialEfficiency != 0 || d.TimeEfficiency != 0 || d.DecryptorTypeID != nil)) {
		return fmt.Errorf("invalid blueprint settings")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var valid bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM sde_blueprints b JOIN sde_types t ON t.type_id=b.blueprint_type_id AND t.published=1
		WHERE b.blueprint_type_id=$1 AND b.is_reaction=$2)`, d.RecipeID, d.RecipeKind == "reaction").Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("recipe is not a published %s", d.RecipeKind)
	}
	if d.FacilityID != nil {
		if *d.FacilityID <= 0 {
			return fmt.Errorf("invalid facility")
		}
		activity := "manufacturing"
		if d.RecipeKind == "reaction" {
			activity = "reaction"
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_industry_facilities WHERE id=$1 AND user_id=$2 AND activity=$3)`,
			*d.FacilityID, userID, activity).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("facility is not owned by this account or configured for the activity")
		}
	}
	if d.DecryptorTypeID != nil {
		if *d.DecryptorTypeID <= 0 {
			return fmt.Errorf("invalid decryptor")
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sde_types WHERE type_id=$1 AND group_id=1304 AND published=1)
			AND EXISTS(SELECT 1 FROM sde_invention WHERE product_type_id=$2)`, *d.DecryptorTypeID, d.RecipeID).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("decryptor or invention route unavailable")
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults(user_id,recipe_kind,recipe_id,make_product,
		material_efficiency,time_efficiency,max_runs_per_line,decryptor_type_id,facility_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT(user_id,recipe_kind,recipe_id) DO UPDATE SET make_product=EXCLUDED.make_product,
		material_efficiency=EXCLUDED.material_efficiency,time_efficiency=EXCLUDED.time_efficiency,
		max_runs_per_line=EXCLUDED.max_runs_per_line,decryptor_type_id=EXCLUDED.decryptor_type_id,facility_id=EXCLUDED.facility_id`,
		userID, d.RecipeKind, d.RecipeID, d.MakeProduct, d.MaterialEfficiency, d.TimeEfficiency,
		d.MaxRunsPerLine, d.DecryptorTypeID, d.FacilityID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s Store) ListBlueprintDefaults(ctx context.Context, userID int64) ([]BlueprintDefault, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	rows, err := s.Pool.Query(ctx, `SELECT recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,
		max_runs_per_line,decryptor_type_id,facility_id FROM pipeline_blueprint_defaults
		WHERE user_id=$1 ORDER BY recipe_kind,recipe_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlueprintDefault
	for rows.Next() {
		var d BlueprintDefault
		if err := rows.Scan(&d.RecipeKind, &d.RecipeID, &d.MakeProduct, &d.MaterialEfficiency, &d.TimeEfficiency,
			&d.MaxRunsPerLine, &d.DecryptorTypeID, &d.FacilityID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s Store) DeleteBlueprintDefault(ctx context.Context, userID int64, kind string, recipeID int64) error {
	if userID <= 0 || recipeID <= 0 || (kind != "blueprint" && kind != "reaction") {
		return ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM pipeline_blueprint_defaults WHERE user_id=$1 AND recipe_kind=$2 AND recipe_id=$3`,
		userID, kind, recipeID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
