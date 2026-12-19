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

// ResolveExactManufacturing calculates only manufacturing factors for
// supported engineering hulls. Legacy tier-only rows are not treated as
// exact, and an unauthorized or incomplete facility is an error.
func ResolveExactManufacturing(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64) (ExactFactors, error) {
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
	if mode != "exact" || activity != "manufacturing" ||
		(hullID != RaitaruTypeID && hullID != AzbelTypeID && hullID != SotiyoTypeID) {
		return ExactFactors{}, fmt.Errorf("facility has no supported exact manufacturing fit")
	}
	var product industryrules.Product
	err = tx.QueryRow(ctx, `SELECT t.type_id,t.group_id,g.category_id FROM sde_types t
		JOIN sde_groups g ON g.group_id=t.group_id WHERE t.type_id=$1 AND t.published=1`, productID).
		Scan(&product.TypeID, &product.GroupID, &product.CategoryID)
	if err != nil {
		return ExactFactors{}, fmt.Errorf("product data unavailable: %w", err)
	}
	var hull industryrules.Factors
	err = tx.QueryRow(ctx, `SELECT m.value,c.value,t.value FROM sde_type_attributes m
		JOIN sde_type_attributes c ON c.type_id=m.type_id AND c.attribute_id=2601
		JOIN sde_type_attributes t ON t.type_id=m.type_id AND t.attribute_id=2602
		WHERE m.type_id=$1 AND m.attribute_id=2600`, hullID).Scan(&hull.Material, &hull.Cost, &hull.Time)
	if err != nil {
		return ExactFactors{}, fmt.Errorf("hull bonus data unavailable: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT slot,rig_type_id FROM industry_facility_rigs WHERE facility_id=$1 ORDER BY slot`, facilityID)
	if err != nil {
		return ExactFactors{}, err
	}
	var rigs []FittedRig
	var ids []int64
	for rows.Next() {
		var rig FittedRig
		if err = rows.Scan(&rig.Slot, &rig.TypeID); err != nil {
			break
		}
		rigs = append(rigs, rig)
		ids = append(ids, rig.TypeID)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return ExactFactors{}, err
	}
	if err := ValidateExactRigFit(ctx, tx, hullID, rigs); err != nil {
		return ExactFactors{}, err
	}
	band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
	mods, err := RigCatalog(ctx, tx, ids, band)
	if err != nil {
		return ExactFactors{}, err
	}
	rigFactors, err := industryrules.RigFactors(product, "manufacturing", mods)
	if err != nil {
		return ExactFactors{}, err
	}
	factors, err := industryrules.Compose(hull, rigFactors)
	if err != nil {
		return ExactFactors{}, err
	}
	return ExactFactors{Factors: factors, Band: band}, nil
}
