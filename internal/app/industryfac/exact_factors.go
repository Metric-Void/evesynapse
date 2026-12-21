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
	session := SessionFor(ctx, tx)
	ctx = WithSelectionSession(ctx, session)
	if saved {
		return session.resolveSavedExactFit(ctx, req.UserID, req.SavedFacilityID, req.ProductID, req.Activity)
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
	return SessionFor(ctx, tx).resolveSavedExactFit(ctx, userID, facilityID, productID, "manufacturing")
}

// ResolveExactReaction calculates product-specific reaction factors from a
// saved, validated exact refinery fitting. High-security systems are rejected.
func ResolveExactReaction(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64) (ExactFactors, error) {
	if userID <= 0 || facilityID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid reaction facility request")
	}
	return SessionFor(ctx, tx).resolveSavedExactFit(ctx, userID, facilityID, productID, "reaction")
}

// resolveSavedExactFit reads one owned saved facility, validates its exact
// fit mode and hull, loads its rig slots, and delegates product computation
// to the shared resolver. Results are cached for the request/transaction in
// the SelectionSession so repeated product resolutions and the picker reuse
// the same factor calculation.
func (s *SelectionSession) resolveSavedExactFit(ctx context.Context, userID, facilityID, productID int64, wantActivity string) (ExactFactors, error) {
	if userID <= 0 || facilityID <= 0 || productID <= 0 {
		return ExactFactors{}, fmt.Errorf("invalid facility request")
	}
	site, err := s.loadSavedSite(ctx, userID, facilityID)
	if err != nil {
		return ExactFactors{}, fmt.Errorf("facility unavailable: %w", err)
	}
	if !site.SystemKnown || site.SystemID <= 0 {
		return ExactFactors{}, fmt.Errorf("facility unavailable: %w", pgx.ErrNoRows)
	}
	effectiveActivity := wantActivity
	if effectiveActivity == "" {
		effectiveActivity = site.Activity
	}
	key := exactFactorKey{userID: userID, facilityID: facilityID, productID: productID, activity: effectiveActivity}
	if entry, ok := s.exactFactors[key]; ok {
		return entry.exact, entry.err
	}
	exact, err := s.computeSavedExactFit(ctx, site, productID, effectiveActivity)
	s.exactFactors[key] = exactFactorCacheEntry{exact: exact, err: err}
	return exact, err
}

func (s *SelectionSession) computeSavedExactFit(ctx context.Context, site savedSite, productID int64, wantActivity string) (ExactFactors, error) {
	switch wantActivity {
	case "manufacturing":
		if site.RigFitMode != "exact" || site.Activity != "manufacturing" || !IsComplex(site.HullID) {
			return ExactFactors{}, fmt.Errorf("facility has no supported exact manufacturing fit")
		}
	case "reaction":
		band := string(reactionplan.BandOf(site.Security, reactionplan.IsWormholeSystem(site.SystemID)))
		if site.RigFitMode != "exact" || site.Activity != "reaction" ||
			(site.HullID != reactionplan.AthanorTypeID && site.HullID != reactionplan.TataraTypeID) {
			return ExactFactors{}, fmt.Errorf("facility has no supported exact reaction fit")
		}
		if band == "high" {
			return ExactFactors{}, reactionplan.ErrHighsec
		}
	default:
		return ExactFactors{}, fmt.Errorf("facility has no supported exact fit")
	}
	rigs, err := s.siteFittedRigs(ctx, site)
	if err != nil {
		return ExactFactors{}, err
	}
	return s.computeExactProductFactors(ctx, wantActivity, site.HullID, site.SystemID, site.Security, rigs, productID)
}

// computeExactProductFactors is the one product factor calculation shared by
// saved and observed exact fits. Callers supply an already authorized,
// validated hull/system and rig slot list for the selected activity.
func (s *SelectionSession) computeExactProductFactors(ctx context.Context, activity string, hullID, systemID int64, security float64, rigs []FittedRig, productID int64) (ExactFactors, error) {
	product, err := s.selectionProduct(ctx, productID)
	if err != nil {
		if activity == "reaction" {
			return ExactFactors{}, fmt.Errorf("reaction product data unavailable: %w", err)
		}
		return ExactFactors{}, fmt.Errorf("product data unavailable: %w", err)
	}
	var hull industryrules.Factors
	switch activity {
	case "manufacturing":
		hull, err = s.manufacturingHullFactors(ctx, hullID)
		if err != nil {
			return ExactFactors{}, fmt.Errorf("hull bonus data unavailable: %w", err)
		}
	case "reaction":
		hullTime := 1.0
		if hullID == reactionplan.TataraTypeID {
			hullTime, err = s.reactionHullTime(ctx, hullID)
			if err != nil {
				return ExactFactors{}, fmt.Errorf("refinery hull bonus data unavailable: %w", err)
			}
		}
		hull = industryrules.Factors{Material: 1, Time: hullTime, Cost: 1}
	default:
		return ExactFactors{}, fmt.Errorf("unsupported exact activity")
	}
	if err := s.validateExactRigFit(ctx, hullID, rigs); err != nil {
		return ExactFactors{}, err
	}
	band := string(reactionplan.BandOf(security, reactionplan.IsWormholeSystem(systemID)))
	ids := make([]int64, 0, len(rigs))
	for _, rig := range rigs {
		ids = append(ids, rig.TypeID)
	}
	mods, err := s.rigCatalog(ctx, ids, band)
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

func (s *SelectionSession) manufacturingHullFactors(ctx context.Context, hullID int64) (industryrules.Factors, error) {
	if entry, ok := s.manufacturingHull[hullID]; ok {
		return entry.hull, entry.err
	}
	var hull industryrules.Factors
	err := s.tx.QueryRow(ctx, `SELECT m.value,c.value,t.value FROM sde_type_attributes m
		JOIN sde_type_attributes c ON c.type_id=m.type_id AND c.attribute_id=2601
		JOIN sde_type_attributes t ON t.type_id=m.type_id AND t.attribute_id=2602
		WHERE m.type_id=$1 AND m.attribute_id=2600`, hullID).Scan(&hull.Material, &hull.Cost, &hull.Time)
	s.manufacturingHull[hullID] = hullFactorsCacheEntry{hull: hull, err: err}
	return hull, err
}

func (s *SelectionSession) reactionHullTime(ctx context.Context, hullID int64) (float64, error) {
	if entry, ok := s.reactionHull[hullID]; ok {
		return entry.time, entry.err
	}
	var hullTime float64
	err := s.tx.QueryRow(ctx, `SELECT value FROM sde_type_attributes WHERE type_id=$1 AND attribute_id=2721`, hullID).Scan(&hullTime)
	s.reactionHull[hullID] = reactionHullCacheEntry{time: hullTime, err: err}
	return hullTime, err
}
