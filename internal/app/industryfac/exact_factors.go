package industryfac

import (
	"context"
	"fmt"

	"evesynapse/internal/industryrules"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

// ExactFactors is a product-specific estimate from a saved, validated exact
// fitting. It does not establish that the required service is fitted or
// online; callers must verify service compatibility separately.
type ExactFactors struct {
	Factors industryrules.Factors
	Band    string
}

// ExactFitRequest selects one saved facility or one observed corporation
// structure for product-specific exact factor resolution. Exactly one of
// SavedFacilityID and ObservedStructureID must be set. Activity is
// "manufacturing" or "reaction"; when empty it is read from the saved
// facility or inferred from the observed hull.
type ExactFitRequest struct {
	UserID              int64
	SavedFacilityID     int64
	ObservedStructureID int64
	ProductID           int64
	Activity            string
}

// ResolveExactFit is the shared resolver for saved/configured and observed
// exact fittings. Saved fits read user_industry_facilities and
// industry_facility_rigs. Observed fits read only authorized verified
// corporation snapshots and corp_structure_rig_slots; they are never copied
// into or mixed with user-defined facilities.
func ResolveExactFit(ctx context.Context, tx pgx.Tx, req ExactFitRequest) (ExactFactors, error) {
	if req.UserID <= 0 || req.ProductID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid exact facility request")
	}
	saved := req.SavedFacilityID > 0
	observed := req.ObservedStructureID > 0
	if saved == observed {
		return ExactFactors{}, fmt.Errorf("invalid exact facility request")
	}
	if saved {
		return resolveSavedExactFit(ctx, tx, req.UserID, req.SavedFacilityID, req.ProductID, req.Activity)
	}
	return resolveObservedExactFit(ctx, tx, req.UserID, req.ObservedStructureID, req.ProductID, req.Activity)
}

// ResolveExactManufacturing calculates only manufacturing factors for
// supported engineering hulls. Legacy tier-only rows are not treated as
// exact, and an unauthorized or incomplete facility is an error.
func ResolveExactManufacturing(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64) (ExactFactors, error) {
	if userID <= 0 || facilityID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid facility request")
	}
	return resolveSavedExactFit(ctx, tx, userID, facilityID, productID, "manufacturing")
}

// ResolveExactReaction calculates product-specific reaction factors from a
// saved, validated exact refinery fitting. High-security systems are rejected.
func ResolveExactReaction(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64) (ExactFactors, error) {
	if userID <= 0 || facilityID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid reaction facility request")
	}
	return resolveSavedExactFit(ctx, tx, userID, facilityID, productID, "reaction")
}

// resolveSavedExactFit reads one owned saved facility, validates its exact
// fit mode and hull, loads its rig slots, and delegates product computation
// to the shared resolver.
func resolveSavedExactFit(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64, wantActivity string) (ExactFactors, error) {
	if userID <= 0 || facilityID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid facility request")
	}
	var hullID, systemID int64
	var security float64
	var mode, activity string
	err := tx.QueryRow(ctx, `SELECT f.hull_type_id,f.system_id,f.rig_fit_mode,f.activity,s.security
		FROM user_industry_facilities f JOIN sde_systems s ON s.system_id=f.system_id
		WHERE f.id=$1 AND f.user_id=$2`, facilityID, userID).
		Scan(&hullID, &systemID, &mode, &activity, &security)
	if err != nil {
		return ExactFactors{}, fmt.Errorf("facility unavailable: %w", err)
	}
	if wantActivity == "" {
		wantActivity = activity
	}
	switch wantActivity {
	case "manufacturing":
		if mode != "exact" || activity != "manufacturing" || !IsComplex(hullID) {
			return ExactFactors{}, fmt.Errorf("facility has no supported exact manufacturing fit")
		}
	case "reaction":
		band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
		if mode != "exact" || activity != "reaction" ||
			(hullID != reactionplan.AthanorTypeID && hullID != reactionplan.TataraTypeID) {
			return ExactFactors{}, fmt.Errorf("facility has no supported exact reaction fit")
		}
		if band == "high" {
			return ExactFactors{}, reactionplan.ErrHighsec
		}
	default:
		return ExactFactors{}, fmt.Errorf("facility has no supported exact fit")
	}
	rigs, err := loadSavedFacilityRigs(ctx, tx, facilityID)
	if err != nil {
		return ExactFactors{}, err
	}
	return computeExactProductFactors(ctx, tx, wantActivity, hullID, systemID, security, rigs, productID)
}

func loadSavedFacilityRigs(ctx context.Context, tx pgx.Tx, facilityID int64) ([]FittedRig, error) {
	rows, err := tx.Query(ctx, `SELECT slot,rig_type_id FROM industry_facility_rigs WHERE facility_id=$1 ORDER BY slot`, facilityID)
	if err != nil {
		return nil, err
	}
	var rigs []FittedRig
	for rows.Next() {
		var rig FittedRig
		if err = rows.Scan(&rig.Slot, &rig.TypeID); err != nil {
			break
		}
		rigs = append(rigs, rig)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	return rigs, nil
}

// computeExactProductFactors is the one product factor calculation shared by
// saved and observed exact fits. Callers supply an already authorized,
// validated hull/system and rig slot list for the selected activity.
func computeExactProductFactors(ctx context.Context, tx pgx.Tx, activity string, hullID, systemID int64, security float64, rigs []FittedRig, productID int64) (ExactFactors, error) {
	var product industryrules.Product
	err := tx.QueryRow(ctx, `SELECT t.type_id,t.group_id,g.category_id FROM sde_types t
		JOIN sde_groups g ON g.group_id=t.group_id WHERE t.type_id=$1 AND t.published=1`, productID).
		Scan(&product.TypeID, &product.GroupID, &product.CategoryID)
	if err != nil {
		if activity == "reaction" {
			return ExactFactors{}, fmt.Errorf("reaction product data unavailable: %w", err)
		}
		return ExactFactors{}, fmt.Errorf("product data unavailable: %w", err)
	}
	var hull industryrules.Factors
	switch activity {
	case "manufacturing":
		err = tx.QueryRow(ctx, `SELECT m.value,c.value,t.value FROM sde_type_attributes m
			JOIN sde_type_attributes c ON c.type_id=m.type_id AND c.attribute_id=2601
			JOIN sde_type_attributes t ON t.type_id=m.type_id AND t.attribute_id=2602
			WHERE m.type_id=$1 AND m.attribute_id=2600`, hullID).Scan(&hull.Material, &hull.Cost, &hull.Time)
		if err != nil {
			return ExactFactors{}, fmt.Errorf("hull bonus data unavailable: %w", err)
		}
	case "reaction":
		hullTime := 1.0
		if hullID == reactionplan.TataraTypeID {
			if err := tx.QueryRow(ctx, `SELECT value FROM sde_type_attributes WHERE type_id=$1 AND attribute_id=2721`, hullID).Scan(&hullTime); err != nil {
				return ExactFactors{}, fmt.Errorf("refinery hull bonus data unavailable: %w", err)
			}
		}
		hull = industryrules.Factors{Material: 1, Time: hullTime, Cost: 1}
	default:
		return ExactFactors{}, fmt.Errorf("unsupported exact activity")
	}
	if err := ValidateExactRigFit(ctx, tx, hullID, rigs); err != nil {
		return ExactFactors{}, err
	}
	band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
	ids := make([]int64, 0, len(rigs))
	for _, rig := range rigs {
		ids = append(ids, rig.TypeID)
	}
	mods, err := RigCatalog(ctx, tx, ids, band)
	if err != nil {
		return ExactFactors{}, err
	}
	rigFactors, err := industryrules.RigFactors(product, activity, mods)
	if err != nil {
		return ExactFactors{}, err
	}
	factors, err := industryrules.Compose(hull, rigFactors)
	if err != nil {
		return ExactFactors{}, err
	}
	return ExactFactors{Factors: factors, Band: band}, nil
}
