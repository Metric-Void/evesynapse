package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// SetProductSite applies one explicit site (or explicit automatic zero) to a
// product across the whole job. All matching non-planetary final targets get
// facility_override and, when the product is actively made as a non-planetary
// intermediate, its job-wide pipeline_overrides row gets only facility_id
// updated. Other override fields, other products and copied defaults are
// untouched.
func (s Store) SetProductSite(ctx context.Context, userID, revision, jobID, productID, facilityID int64) error {
	return mapQueueConflict(s.setProductSite(ctx, userID, revision, jobID, productID, facilityID))
}

func (s Store) setProductSite(ctx context.Context, userID, revision, jobID, productID, facilityID int64) error {
	if jobID <= 0 || productID <= 0 {
		return ErrNotFound
	}
	if facilityID < 0 {
		return fmt.Errorf("invalid facility override")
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

	routes := make([]Route, 0, 2)
	seenRoutes := make(map[Route]bool, 2)
	hasTarget := false
	hasIntermediate := false
	hasPlanetary := false
	for _, step := range layout.Steps {
		if step.ProductID != productID {
			continue
		}
		if step.Kind == "planetary" {
			hasPlanetary = true
			continue
		}
		if step.Root {
			if step.TargetID <= 0 {
				continue
			}
			hasTarget = true
		} else {
			hasIntermediate = true
		}
		route := Route{ProductID: productID, Kind: step.Kind, RecipeID: step.RecipeID}
		if step.Unrefined != nil {
			route = Route{
				ProductID: step.Unrefined.Pair.RawProductID,
				Kind:      "reaction",
				RecipeID:  step.Unrefined.Pair.RawFormula,
			}
		}
		if !seenRoutes[route] {
			seenRoutes[route] = true
			routes = append(routes, route)
		}
	}
	if len(routes) == 0 {
		if hasPlanetary {
			return fmt.Errorf("planetary products do not use a saved facility")
		}
		return fmt.Errorf("product is not actively made in this job")
	}

	if facilityID > 0 {
		var activity string
		err := tx.QueryRow(ctx, `SELECT activity FROM user_industry_facilities WHERE id=$1 AND user_id=$2`,
			facilityID, userID).Scan(&activity)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("facility is not owned by this account")
			}
			return err
		}
		for _, route := range routes {
			expected := "manufacturing"
			if route.Kind == "reaction" {
				expected = "reaction"
			}
			if activity != expected {
				return fmt.Errorf("facility activity does not match product recipe")
			}
		}
		if s.ResolveSite != nil {
			for _, route := range routes {
				site, err := s.ResolveSite(ctx, tx, userID, route, facilityID, 0)
				if err != nil {
					return fmt.Errorf("facility is not eligible for this product: %w", err)
				}
				if site.Review || site.ID != facilityID {
					reason := strings.TrimSpace(site.Explanation)
					if reason == "" {
						reason = "facility is not eligible for this product"
					}
					return fmt.Errorf("facility is not eligible for this product: %s", reason)
				}
			}
		}
	}

	if hasTarget {
		if _, err := tx.Exec(ctx, `UPDATE pipeline_targets SET facility_override=$1
			WHERE job_id=$2 AND product_type_id=$3 AND recipe_kind <> 'planetary'`,
			facilityID, jobID, productID); err != nil {
			return err
		}
	}
	if hasIntermediate {
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_overrides
			(job_id,target_id,product_type_id,facility_id,updated_at)
			VALUES($1,0,$2,$3,now())
			ON CONFLICT(job_id,target_id,product_type_id) DO UPDATE SET
			facility_id=EXCLUDED.facility_id,updated_at=now()`,
			jobID, productID, facilityID); err != nil {
			return err
		}
	}
	if _, err := s.BuildJobLayout(ctx, tx, userID, jobID); err != nil {
		return err
	}
	return s.finishQueueMutation(ctx, tx, userID, jobID)
}
