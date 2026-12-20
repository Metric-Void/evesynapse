package industryfac

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"evesynapse/internal/industryrules"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

// FacilitySelectionStatus describes the outcome of selecting a saved site for
// one product and activity.
type FacilitySelectionStatus string

const (
	// FacilitySelected means a saved site (explicit, blueprint or automatic)
	// supplied exact, compatible factors for the product.
	FacilitySelected FacilitySelectionStatus = "selected"
	// FacilityReviewRequired means the explicitly requested or copied
	// blueprint site is missing, incomplete or incompatible. Callers must not
	// silently choose another site.
	FacilityReviewRequired FacilitySelectionStatus = "review_required"
	// FacilityAssignRequired means no enabled saved site is eligible and base
	// estimates apply until a facility is assigned.
	FacilityAssignRequired FacilitySelectionStatus = "assign_required"
)

// FacilitySelectionSource identifies how a site was chosen.
type FacilitySelectionSource string

const (
	FacilitySourceNone      FacilitySelectionSource = ""
	FacilitySourceExplicit  FacilitySelectionSource = "explicit"
	FacilitySourceBlueprint FacilitySelectionSource = "blueprint"
	FacilitySourceAutomatic FacilitySelectionSource = "automatic"
)

// FacilitySelectionRequest asks for the saved facility to use for one product
// and activity. ExplicitFacilityID is an explicit job site (also used for
// pinning). BlueprintFacilityID is the copied blueprint default site. Both are
// saved user_industry_facilities IDs, never ESI structure IDs, and precedence
// is explicit site, then copied blueprint site, then automatic selection.
type FacilitySelectionRequest struct {
	UserID              int64
	Activity            string
	ProductID           int64
	ExplicitFacilityID  int64
	BlueprintFacilityID int64
}

// FacilityRigEvidence names one rig in the winning exact fit and whether its
// stored activity/product filter modifiers actually apply to the selected
// product. Applicability is derived from SDE filter membership, never names.
type FacilityRigEvidence struct {
	Slot       int
	TypeID     int64
	Name       string
	Applies    bool
	Dimensions []string
}

// FacilityExplanation describes why a site won, including the hull, security
// band, exact rigs and supporting service line.
type FacilityExplanation struct {
	Source                            FacilitySelectionSource
	FacilityID                        int64
	Name                              string
	HullID                            int64
	HullName                          string
	Band                              string
	Rigs                              []FacilityRigEvidence
	ServiceID                         int64
	ServiceName                       string
	MatchingLineIDs                   []int64
	ServiceRequiresSovereigntyUpgrade bool
	SovereigntyUpgradeAssumed         bool
	Material                          float64
	Time                              float64
	Cost                              float64
	Text                              string
}

// FacilityCandidateEvaluation records the outcome for one saved site. It is
// provided for diagnostics and for showing why an automatic choice changed.
type FacilityCandidateEvaluation struct {
	FacilityID      int64
	Activity        string
	Name            string
	HullID          int64
	HullName        string
	Band            string
	Default         bool
	EligibleForAuto bool
	Eligible        bool
	Factors         industryrules.Factors
	ServiceID       int64
	ServiceName     string
	MatchingLineIDs []int64
	Reasons         []string
}

// FacilitySelection is the deterministic result of resolving one saved site.
type FacilitySelection struct {
	Status                            FacilitySelectionStatus
	Source                            FacilitySelectionSource
	FacilityID                        int64
	StructureID                       int64
	Name                              string
	HullID                            int64
	HullName                          string
	Band                              string
	Factors                           industryrules.Factors
	ServiceID                         int64
	ServiceName                       string
	MatchingLineIDs                   []int64
	ServiceRequiresSovereigntyUpgrade bool
	SovereigntyUpgradeAssumed         bool
	Explanation                       FacilityExplanation
	Review                            bool
	Reason                            string
	Candidates                        []FacilityCandidateEvaluation
}

// ReviewRequiredError reports that an explicit or copied-blueprint site cannot
// be used for the requested product. Callers must present review instead of
// falling back to automatic selection.
type ReviewRequiredError struct {
	Source     FacilitySelectionSource
	FacilityID int64
	Reason     string
	Err        error
}

func (e *ReviewRequiredError) Error() string {
	if e.Reason != "" {
		return "facility review required: " + e.Reason
	}
	return "facility review required"
}

func (e *ReviewRequiredError) Unwrap() error { return e.Err }

// FacilityEligibilityError explains why one saved site cannot run a product.
// Err preserves underlying sentinel errors such as reactionplan.ErrHighsec.
type FacilityEligibilityError struct {
	FacilityID int64
	Reason     string
	Err        error
}

func (e *FacilityEligibilityError) Error() string {
	if e.Reason != "" {
		return "facility ineligible: " + e.Reason
	}
	return "facility ineligible"
}

func (e *FacilityEligibilityError) Unwrap() error { return e.Err }

const (
	manufacturingActivityID int64 = 1
	reactionActivityID      int64 = 9
)

func validSelectionActivity(activity string) bool {
	return activity == "manufacturing" || activity == "reaction"
}

func selectionActivityID(activity string) (int64, bool) {
	switch activity {
	case "manufacturing":
		return manufacturingActivityID, true
	case "reaction":
		return reactionActivityID, true
	default:
		return 0, false
	}
}

type savedSite struct {
	FacilityID      int64
	UserID          int64
	Name            string
	StructureID     int64
	SystemID        int64
	HullID          int64
	Activity        string
	RigFitMode      string
	ServiceFitMode  string
	IsDefault       bool
	EligibleForAuto bool
	SystemName      string
	Security        float64
	SystemKnown     bool
}

const savedSiteColumns = `f.id,f.user_id,f.name,COALESCE(f.structure_id,0),f.system_id,f.hull_type_id,
	f.activity,f.rig_fit_mode,f.service_fit_mode,f.is_default,f.eligible_for_auto,
	COALESCE(s.name,''),COALESCE(s.security,0),(s.system_id IS NOT NULL)`

func scanSavedSite(scan func(...any) error) (savedSite, error) {
	var site savedSite
	err := scan(&site.FacilityID, &site.UserID, &site.Name, &site.StructureID, &site.SystemID,
		&site.HullID, &site.Activity, &site.RigFitMode, &site.ServiceFitMode, &site.IsDefault,
		&site.EligibleForAuto, &site.SystemName, &site.Security, &site.SystemKnown)
	return site, err
}

func loadSavedSite(ctx context.Context, tx pgx.Tx, userID, facilityID int64) (savedSite, error) {
	row := tx.QueryRow(ctx, `SELECT `+savedSiteColumns+`
		FROM user_industry_facilities f
		LEFT JOIN sde_systems s ON s.system_id=f.system_id
		WHERE f.user_id=$1 AND f.id=$2`, userID, facilityID)
	return scanSavedSite(row.Scan)
}

func loadUserSavedSites(ctx context.Context, tx pgx.Tx, userID int64) ([]savedSite, error) {
	rows, err := tx.Query(ctx, `SELECT `+savedSiteColumns+`
		FROM user_industry_facilities f
		LEFT JOIN sde_systems s ON s.system_id=f.system_id
		WHERE f.user_id=$1
		ORDER BY f.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sites []savedSite
	for rows.Next() {
		site, err := scanSavedSite(rows.Scan)
		if err != nil {
			return nil, err
		}
		sites = append(sites, site)
	}
	return sites, rows.Err()
}

func loadSelectionProduct(ctx context.Context, tx pgx.Tx, productID int64) (industryrules.Product, error) {
	var product industryrules.Product
	err := tx.QueryRow(ctx, `SELECT t.type_id,t.group_id,g.category_id
		FROM sde_types t JOIN sde_groups g ON g.group_id=t.group_id
		WHERE t.type_id=$1 AND t.published=1`, productID).
		Scan(&product.TypeID, &product.GroupID, &product.CategoryID)
	if err != nil {
		return industryrules.Product{}, err
	}
	return product, nil
}

func savedSiteBand(site savedSite) (string, bool) {
	if !site.SystemKnown || site.SystemID <= 0 {
		return "", false
	}
	band := reactionplan.BandOf(site.Security, reactionplan.IsWormholeSystem(site.SystemID))
	if canonical, ok := canonicalSecurityBand(string(band)); ok {
		return canonical, true
	}
	return "", false
}

// hullSecurityRestriction checks SDE structure hull restrictions. Attribute
// 1970 disallowInHighSec blocks high security; attribute 1074
// disallowInEmpireSpace blocks high and low security. Null security and
// wormhole space remain allowed.
func hullSecurityRestriction(ctx context.Context, tx pgx.Tx, hullID int64, band string) (bool, string, error) {
	if band != "high" && band != "low" {
		return false, "", nil
	}
	rows, err := tx.Query(ctx, `SELECT attribute_id,value FROM sde_type_attributes
		WHERE type_id=$1 AND attribute_id IN (1970,1074) ORDER BY attribute_id`, hullID)
	if err != nil {
		return false, "", err
	}
	defer rows.Close()
	denied := false
	for rows.Next() {
		var attrID int64
		var value float64
		if err := rows.Scan(&attrID, &value); err != nil {
			return false, "", err
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false, "", fmt.Errorf("invalid hull security restriction")
		}
		if value == 0 {
			continue
		}
		switch attrID {
		case 1970:
			denied = denied || band == "high"
		case 1074:
			denied = denied || band == "high" || band == "low"
		}
	}
	if err := rows.Err(); err != nil {
		return false, "", err
	}
	if denied {
		return true, fmt.Sprintf("hull %s cannot operate in %s security space", HullName(hullID), bandLabel(band)), nil
	}
	return false, "", nil
}

type siteEligibility struct {
	Eligible                          bool
	Reasons                           []string
	Cause                             error
	Band                              string
	ServiceID                         int64
	ServiceName                       string
	MatchingLines                     []int64
	ServiceRequiresSovereigntyUpgrade bool
}

func (e *siteEligibility) addReason(reason string, cause error) {
	e.Reasons = append(e.Reasons, reason)
	if e.Cause == nil && cause != nil {
		e.Cause = cause
	}
	e.Eligible = false
}

// evaluateSavedSite applies the product-aware eligibility rules shared by
// explicit resolution and automatic selection. forAuto enables the
// eligible_for_auto filter; explicit and copied-blueprint sites ignore that
// column because the user requested them directly.
func evaluateSavedSite(ctx context.Context, tx pgx.Tx, site savedSite, product industryrules.Product, activity string, activityID int64, forAuto bool) (siteEligibility, error) {
	result := siteEligibility{}
	if forAuto && !site.EligibleForAuto {
		result.addReason("disabled for automatic selection", nil)
		return result, nil
	}
	if site.Activity != activity {
		result.addReason(fmt.Sprintf("saved activity %q does not match requested activity %q", site.Activity, activity), nil)
	}
	if site.RigFitMode != "exact" {
		result.addReason("legacy tier estimate requires review; exact rig slots are required", nil)
	}
	band, bandKnown := savedSiteBand(site)
	if !bandKnown {
		result.addReason("system or security status unavailable", nil)
	} else {
		result.Band = band
	}
	hullSupported := false
	switch activity {
	case "manufacturing":
		hullSupported = IsComplex(site.HullID)
		if !hullSupported {
			result.addReason(fmt.Sprintf("hull %s does not support manufacturing", HullName(site.HullID)), nil)
		}
	case "reaction":
		hullSupported = IsRefinery(site.HullID)
		if !hullSupported {
			result.addReason(fmt.Sprintf("hull %s does not support reactions", HullName(site.HullID)), nil)
		}
	}
	if bandKnown && hullSupported {
		if activity == "reaction" && band == string(reactionplan.High) {
			result.addReason("reactions cannot run in high security space", reactionplan.ErrHighsec)
		}
		denied, reason, err := hullSecurityRestriction(ctx, tx, site.HullID, band)
		if err != nil {
			return result, err
		}
		if denied {
			result.addReason(reason, nil)
		}
	}

	if site.ServiceFitMode != "assumed" {
		result.addReason("service assumptions unavailable; service/product compatibility cannot be established", nil)
	} else if bandKnown && hullSupported {
		serviceIDs, serviceNames, err := loadSavedSiteServices(ctx, tx, site.FacilityID)
		if err != nil {
			return result, err
		}
		if len(serviceIDs) == 0 {
			result.addReason("no industry service is assumed at this facility", nil)
		} else {
			hullFacts, serviceFacts, fitErr := ServiceFitFacts(ctx, tx, site.HullID, serviceIDs, band)
			if fitErr != nil {
				result.addReason("service fitting facts unavailable: "+fitErr.Error(), nil)
			} else if err := industryrules.ValidateServiceFit(hullFacts, serviceFacts); err != nil {
				result.addReason("service assumptions do not fit this hull and security band: "+err.Error(), nil)
			} else {
				unresolved := false
				found := false
				for i, serviceID := range serviceIDs {
					compat, err := CheckServiceProduct(ctx, tx, serviceID, product.TypeID, activityID)
					if err != nil {
						return result, fmt.Errorf("service %d product compatibility: %w", serviceID, err)
					}
					if compat.Unresolved {
						unresolved = true
					}
					if len(compat.MatchingLines) > 0 && !compat.Unresolved && !found {
						found = true
						result.ServiceID = serviceID
						result.ServiceName = serviceNames[i]
						result.MatchingLines = append([]int64(nil), compat.MatchingLines...)
						requiresSovereignty, err := ServiceRequiresSovereigntyUpgrade(ctx, tx, serviceID)
						if err != nil {
							return result, err
						}
						result.ServiceRequiresSovereigntyUpgrade = requiresSovereignty
					}
				}
				if !found {
					if unresolved {
						result.addReason("service/product compatibility is unresolved (type-list or missing line data)", nil)
					} else {
						result.addReason(fmt.Sprintf("no assumed service supports product %d for %s", product.TypeID, activity), nil)
					}
				}
			}
		}
	}
	result.Eligible = len(result.Reasons) == 0
	return result, nil
}

func loadSavedSiteServices(ctx context.Context, tx pgx.Tx, facilityID int64) ([]int64, []string, error) {
	rows, err := tx.Query(ctx, `SELECT s.service_type_id,COALESCE(t.name,'')
		FROM industry_facility_services s
		LEFT JOIN sde_types t ON t.type_id=s.service_type_id
		WHERE s.facility_id=$1 ORDER BY s.slot`, facilityID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ids []int64
	var names []string
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
		names = append(names, name)
	}
	return ids, names, rows.Err()
}

func loadFacilityRigs(ctx context.Context, tx pgx.Tx, facilityID int64) ([]FacilityRigEvidence, error) {
	rows, err := tx.Query(ctx, `SELECT r.slot,r.rig_type_id,COALESCE(t.name,'')
		FROM industry_facility_rigs r
		LEFT JOIN sde_types t ON t.type_id=r.rig_type_id
		WHERE r.facility_id=$1 ORDER BY r.slot`, facilityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rigs []FacilityRigEvidence
	for rows.Next() {
		var rig FacilityRigEvidence
		if err := rows.Scan(&rig.Slot, &rig.TypeID, &rig.Name); err != nil {
			return nil, err
		}
		rigs = append(rigs, rig)
	}
	return rigs, rows.Err()
}

func resolveExactForSite(ctx context.Context, tx pgx.Tx, site savedSite, productID int64, activity string) (ExactFactors, error) {
	switch activity {
	case "manufacturing":
		return ResolveExactManufacturing(ctx, tx, site.UserID, site.FacilityID, productID)
	case "reaction":
		return ResolveExactReaction(ctx, tx, site.UserID, site.FacilityID, productID)
	default:
		return ExactFactors{}, fmt.Errorf("unsupported activity")
	}
}

// ResolveEligibleExact resolves exact product factors for an explicitly saved
// facility while enforcing product/service compatibility, hull support,
// security and fitting rules. It is the shared entry point for planners that
// already hold an explicit saved-site ID. The eligible_for_auto flag is
// intentionally ignored for explicit choices.
func ResolveEligibleExact(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64, activity string) (ExactFactors, error) {
	if userID <= 0 || facilityID <= 0 || productID <= 0 || !validSelectionActivity(activity) {
		return ExactFactors{}, fmt.Errorf("invalid facility eligibility request")
	}
	activityID, _ := selectionActivityID(activity)
	site, err := loadSavedSite(ctx, tx, userID, facilityID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ExactFactors{}, &FacilityEligibilityError{FacilityID: facilityID, Reason: "facility unavailable or removed", Err: err}
		}
		return ExactFactors{}, err
	}
	product, err := loadSelectionProduct(ctx, tx, productID)
	if err != nil {
		return ExactFactors{}, fmt.Errorf("product data unavailable: %w", err)
	}
	eval, err := evaluateSavedSite(ctx, tx, site, product, activity, activityID, false)
	if err != nil {
		return ExactFactors{}, err
	}
	if !eval.Eligible {
		return ExactFactors{}, &FacilityEligibilityError{
			FacilityID: facilityID,
			Reason:     strings.Join(eval.Reasons, "; "),
			Err:        eval.Cause,
		}
	}
	factors, err := resolveExactForSite(ctx, tx, site, productID, activity)
	if err != nil {
		return ExactFactors{}, &FacilityEligibilityError{
			FacilityID: facilityID,
			Reason:     "exact product factors unavailable: " + err.Error(),
			Err:        err,
		}
	}
	return factors, nil
}

func candidateFromEligibility(site savedSite, eval siteEligibility) FacilityCandidateEvaluation {
	band := eval.Band
	if band == "" {
		band, _ = savedSiteBand(site)
	}
	return FacilityCandidateEvaluation{
		FacilityID:      site.FacilityID,
		Activity:        site.Activity,
		Name:            site.Name,
		HullID:          site.HullID,
		HullName:        HullName(site.HullID),
		Band:            band,
		Default:         site.IsDefault,
		EligibleForAuto: site.EligibleForAuto,
		Eligible:        false,
		Reasons:         append([]string(nil), eval.Reasons...),
	}
}

type autoCandidate struct {
	site  savedSite
	eval  siteEligibility
	exact ExactFactors
}

// betterAutoCandidate implements the deterministic automatic ranking:
// smallest material factor, smallest time factor, saved default, then stable
// saved facility ID.
func betterAutoCandidate(a, b autoCandidate) bool {
	if a.exact.Factors.Material != b.exact.Factors.Material {
		return a.exact.Factors.Material < b.exact.Factors.Material
	}
	if a.exact.Factors.Time != b.exact.Factors.Time {
		return a.exact.Factors.Time < b.exact.Factors.Time
	}
	if a.site.IsDefault != b.site.IsDefault {
		return a.site.IsDefault
	}
	return a.site.FacilityID < b.site.FacilityID
}

// modifierMatchesProduct mirrors industryrules.RigFactors filter matching
// using only stored group/category membership. Name text is never parsed.
func modifierMatchesProduct(mod industryrules.Modifier, product industryrules.Product) bool {
	if mod.Filter == nil {
		return true
	}
	return mod.Filter.Groups[product.GroupID] || mod.Filter.Categories[product.CategoryID]
}

// rigApplicability returns the ordered modifier dimensions for which rigID
// actually applies to the selected product and activity. Non-matching rigs
// (for example a Rifter-only rig on a Jaguar job) report false instead of
// being presented as a contributing bonus.
func rigApplicability(rigID int64, modifiers []industryrules.Modifier, product industryrules.Product, activity string) (bool, []string) {
	applied := map[string]bool{}
	for _, mod := range modifiers {
		if mod.RigID != rigID || mod.Activity != activity || !modifierMatchesProduct(mod, product) {
			continue
		}
		applied[mod.Dimension] = true
	}
	dimensions := make([]string, 0, len(applied))
	for _, dimension := range []string{"material", "time", "cost"} {
		if applied[dimension] {
			dimensions = append(dimensions, dimension)
		}
	}
	return len(dimensions) > 0, dimensions
}

func buildFacilityExplanation(ctx context.Context, tx pgx.Tx, source FacilitySelectionSource, site savedSite, product industryrules.Product, activity string, factors ExactFactors, eval siteEligibility) (FacilityExplanation, error) {
	rigs, err := loadFacilityRigs(ctx, tx, site.FacilityID)
	if err != nil {
		return FacilityExplanation{}, err
	}
	band := factors.Band
	if band == "" {
		band, _ = savedSiteBand(site)
	}
	var rigIDs []int64
	for _, rig := range rigs {
		rigIDs = append(rigIDs, rig.TypeID)
	}
	var modifiers []industryrules.Modifier
	if len(rigIDs) > 0 {
		modifiers, err = RigCatalog(ctx, tx, rigIDs, band)
		if err != nil {
			return FacilityExplanation{}, err
		}
	}
	for i := range rigs {
		rigs[i].Applies, rigs[i].Dimensions = rigApplicability(rigs[i].TypeID, modifiers, product, activity)
	}
	requiresSovereignty := eval.ServiceRequiresSovereigntyUpgrade
	if eval.ServiceID > 0 {
		requiresSovereignty, err = ServiceRequiresSovereigntyUpgrade(ctx, tx, eval.ServiceID)
		if err != nil {
			return FacilityExplanation{}, err
		}
	}
	sovereigntyAssumed := requiresSovereignty && band == "null"
	exp := FacilityExplanation{
		Source:                            source,
		FacilityID:                        site.FacilityID,
		Name:                              site.Name,
		HullID:                            site.HullID,
		HullName:                          HullName(site.HullID),
		Band:                              band,
		Rigs:                              rigs,
		ServiceID:                         eval.ServiceID,
		ServiceName:                       eval.ServiceName,
		MatchingLineIDs:                   append([]int64(nil), eval.MatchingLines...),
		ServiceRequiresSovereigntyUpgrade: requiresSovereignty,
		SovereigntyUpgradeAssumed:         sovereigntyAssumed,
		Material:                          factors.Factors.Material,
		Time:                              factors.Factors.Time,
		Cost:                              factors.Factors.Cost,
	}
	if exp.ServiceID > 0 && exp.ServiceName == "" {
		exp.ServiceName = "Service #" + strconv.FormatInt(exp.ServiceID, 10)
	}
	parts := []string{
		fmt.Sprintf("source %s", source),
		fmt.Sprintf("hull %s (%d)", exp.HullName, exp.HullID),
		fmt.Sprintf("band %s (%s)", exp.Band, bandLabel(exp.Band)),
	}
	if len(rigs) == 0 {
		parts = append(parts, "rigs none")
	} else {
		rigParts := make([]string, 0, len(rigs))
		for _, rig := range rigs {
			name := rig.Name
			if name == "" {
				name = "Rig #" + strconv.FormatInt(rig.TypeID, 10)
			}
			if rig.Applies {
				rigParts = append(rigParts, fmt.Sprintf("%s (%d, applies: %s)", name, rig.TypeID, strings.Join(rig.Dimensions, ",")))
			} else {
				rigParts = append(rigParts, fmt.Sprintf("%s (%d, does not apply)", name, rig.TypeID))
			}
		}
		parts = append(parts, "rigs "+strings.Join(rigParts, ", "))
	}
	if exp.ServiceID > 0 {
		lineParts := make([]string, 0, len(exp.MatchingLineIDs))
		for _, line := range exp.MatchingLineIDs {
			lineParts = append(lineParts, strconv.FormatInt(line, 10))
		}
		parts = append(parts, fmt.Sprintf("service %s (%d) line %s", exp.ServiceName, exp.ServiceID, strings.Join(lineParts, ",")))
		if sovereigntyAssumed {
			parts = append(parts, "sovereignty upgrade (IHub/SovHub) assumed present at configured null site (not verified)")
		}
	}
	parts = append(parts, fmt.Sprintf("material factor %s, time factor %s, cost factor %s",
		formatFactor(exp.Material), formatFactor(exp.Time), formatFactor(exp.Cost)))
	exp.Text = strings.Join(parts, "; ")
	return exp, nil
}

func formatFactor(v float64) string {
	return strconv.FormatFloat(v, 'g', 10, 64)
}

// SelectSavedFacility resolves one saved facility for a product. Explicit and
// copied-blueprint sites are validated as requested and return review-required
// errors when invalid; they never fall back to automatic selection. Automatic
// selection ranks enabled eligible exact sites deterministically and returns
// base estimates with assign_required when none exist.
func SelectSavedFacility(ctx context.Context, tx pgx.Tx, req FacilitySelectionRequest) (FacilitySelection, error) {
	if req.UserID <= 0 || req.ProductID <= 0 || !validSelectionActivity(req.Activity) ||
		req.ExplicitFacilityID < 0 || req.BlueprintFacilityID < 0 {
		return FacilitySelection{}, fmt.Errorf("invalid facility selection request")
	}
	product, err := loadSelectionProduct(ctx, tx, req.ProductID)
	if err != nil {
		return FacilitySelection{}, fmt.Errorf("product data unavailable: %w", err)
	}
	activityID, _ := selectionActivityID(req.Activity)
	switch {
	case req.ExplicitFacilityID > 0:
		return selectExplicitSavedFacility(ctx, tx, req, product, activityID, FacilitySourceExplicit, req.ExplicitFacilityID)
	case req.BlueprintFacilityID > 0:
		return selectExplicitSavedFacility(ctx, tx, req, product, activityID, FacilitySourceBlueprint, req.BlueprintFacilityID)
	default:
		return selectAutomaticSavedFacility(ctx, tx, req, product, activityID)
	}
}

func selectExplicitSavedFacility(ctx context.Context, tx pgx.Tx, req FacilitySelectionRequest, product industryrules.Product, activityID int64, source FacilitySelectionSource, facilityID int64) (FacilitySelection, error) {
	sel := FacilitySelection{
		Status:     FacilityReviewRequired,
		Source:     source,
		FacilityID: facilityID,
		Review:     true,
	}
	site, err := loadSavedSite(ctx, tx, req.UserID, facilityID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			reason := "requested facility is unavailable or was removed"
			if source == FacilitySourceBlueprint {
				reason = "copied blueprint facility is unavailable or was removed"
			}
			sel.Reason = reason
			return sel, &ReviewRequiredError{Source: source, FacilityID: facilityID, Reason: reason, Err: err}
		}
		return FacilitySelection{}, err
	}
	sel.StructureID = site.StructureID
	sel.Name = site.Name
	sel.HullID = site.HullID
	sel.HullName = HullName(site.HullID)
	sel.Band, _ = savedSiteBand(site)
	eval, err := evaluateSavedSite(ctx, tx, site, product, req.Activity, activityID, false)
	if err != nil {
		return FacilitySelection{}, err
	}
	candidate := candidateFromEligibility(site, eval)
	sel.Candidates = []FacilityCandidateEvaluation{candidate}
	if !eval.Eligible {
		reason := strings.Join(eval.Reasons, "; ")
		sel.Reason = reason
		return sel, &ReviewRequiredError{Source: source, FacilityID: facilityID, Reason: reason, Err: eval.Cause}
	}
	exact, err := resolveExactForSite(ctx, tx, site, req.ProductID, req.Activity)
	if err != nil {
		reason := "exact product factors unavailable: " + err.Error()
		sel.Reason = reason
		sel.Candidates[0].Reasons = append(sel.Candidates[0].Reasons, reason)
		return sel, &ReviewRequiredError{Source: source, FacilityID: facilityID, Reason: reason, Err: err}
	}
	explanation, err := buildFacilityExplanation(ctx, tx, source, site, product, req.Activity, exact, eval)
	if err != nil {
		return FacilitySelection{}, err
	}
	sel.Status = FacilitySelected
	sel.Review = false
	sel.Band = exact.Band
	sel.Factors = exact.Factors
	sel.ServiceID = eval.ServiceID
	sel.ServiceName = eval.ServiceName
	sel.MatchingLineIDs = append([]int64(nil), eval.MatchingLines...)
	sel.ServiceRequiresSovereigntyUpgrade = explanation.ServiceRequiresSovereigntyUpgrade
	sel.SovereigntyUpgradeAssumed = explanation.SovereigntyUpgradeAssumed
	sel.Explanation = explanation
	sel.Candidates[0].Eligible = true
	sel.Candidates[0].Factors = exact.Factors
	sel.Candidates[0].ServiceID = eval.ServiceID
	sel.Candidates[0].ServiceName = eval.ServiceName
	sel.Candidates[0].MatchingLineIDs = append([]int64(nil), eval.MatchingLines...)
	return sel, nil
}

func selectAutomaticSavedFacility(ctx context.Context, tx pgx.Tx, req FacilitySelectionRequest, product industryrules.Product, activityID int64) (FacilitySelection, error) {
	sites, err := loadUserSavedSites(ctx, tx, req.UserID)
	if err != nil {
		return FacilitySelection{}, err
	}
	sel := FacilitySelection{
		Status:  FacilityAssignRequired,
		Source:  FacilitySourceNone,
		Factors: industryrules.Factors{Material: 1, Time: 1, Cost: 1},
	}
	var eligible []autoCandidate
	for _, site := range sites {
		eval, err := evaluateSavedSite(ctx, tx, site, product, req.Activity, activityID, true)
		if err != nil {
			return FacilitySelection{}, err
		}
		candidate := candidateFromEligibility(site, eval)
		if eval.Eligible {
			exact, factorErr := resolveExactForSite(ctx, tx, site, req.ProductID, req.Activity)
			if factorErr != nil {
				candidate.Reasons = append(candidate.Reasons, "exact product factors unavailable: "+factorErr.Error())
			} else {
				candidate.Eligible = true
				candidate.Factors = exact.Factors
				candidate.ServiceID = eval.ServiceID
				candidate.ServiceName = eval.ServiceName
				candidate.MatchingLineIDs = append([]int64(nil), eval.MatchingLines...)
				eligible = append(eligible, autoCandidate{site: site, eval: eval, exact: exact})
			}
		}
		sel.Candidates = append(sel.Candidates, candidate)
	}
	if len(eligible) == 0 {
		sel.Reason = "no enabled saved facility is eligible for this product; assign a facility"
		return sel, nil
	}
	best := eligible[0]
	for _, candidate := range eligible[1:] {
		if betterAutoCandidate(candidate, best) {
			best = candidate
		}
	}
	explanation, err := buildFacilityExplanation(ctx, tx, FacilitySourceAutomatic, best.site, product, req.Activity, best.exact, best.eval)
	if err != nil {
		return FacilitySelection{}, err
	}
	sel.Status = FacilitySelected
	sel.Source = FacilitySourceAutomatic
	sel.FacilityID = best.site.FacilityID
	sel.StructureID = best.site.StructureID
	sel.Name = best.site.Name
	sel.HullID = best.site.HullID
	sel.HullName = HullName(best.site.HullID)
	sel.Band = best.exact.Band
	sel.Factors = best.exact.Factors
	sel.ServiceID = best.eval.ServiceID
	sel.ServiceName = best.eval.ServiceName
	sel.MatchingLineIDs = append([]int64(nil), best.eval.MatchingLines...)
	sel.ServiceRequiresSovereigntyUpgrade = explanation.ServiceRequiresSovereigntyUpgrade
	sel.SovereigntyUpgradeAssumed = explanation.SovereigntyUpgradeAssumed
	sel.Explanation = explanation
	return sel, nil
}
