package industryfac

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"evesynapse/internal/buildplan"
	"evesynapse/internal/industryrules"
	"github.com/jackc/pgx/v5"
)

// EVE activity 8 is Invention (sde_industry_activities). Saved Engineering
// Complexes are stored with user_industry_facilities.activity = 'manufacturing'
// because the facility table only has manufacturing/reaction rows; invention
// eligibility is established independently from SDE activity 8 lines, hull
// invention modifiers and invention cost indices. Manufacturing hull/rig
// factors, manufacturing SCI and the facility's saved manufacturing SCI
// override are never reused for invention.
const (
	inventionActivityID   int64 = 8
	inventionActivityName       = "invention"
)

// InventionFacility is the automatic invention site selection for one account.
// ID is the saved user_industry_facilities ID and is zero when no eligible
// facility exists. Time and Cost are multipliers on the blueprint's invention
// time and installation cost (hull and exact invention rig factors). FeeRate
// is the fraction of invention EIV charged as installation cost:
//
//	FeeRate = invention system cost index x Cost + facility tax + SCC surcharge
//
// FeeKnown is false when the invention cost index or facility tax is missing
// or invalid. Selection never changes the invention success probability.
// Explanation records the hull, security band, service, applied rigs, factor
// composition and fee basis, or why no eligible facility was available.
type InventionFacility struct {
	ID          int64
	Name        string
	Time        float64
	Cost        float64
	FeeRate     float64
	FeeKnown    bool
	Explanation string
}

type inventionCandidate struct {
	facilityID  int64
	name        string
	time        float64
	cost        float64
	feeRate     float64
	feeKnown    bool
	explanation string
}

type inventionHullCacheEntry struct {
	time float64
	cost float64
	err  error
}

type costIndexKey struct {
	systemID int64
	activity string
}

type costIndexCacheEntry struct {
	costIndex float64
	known     bool
	err       error
}

// betterInventionCandidate ranks eligible invention sites by fastest time,
// then lower installation cost (invention SCI x facility cost factor, facility
// tax and SCC), preferring a known fee when fees tie and using the stable saved
// facility ID as the final deterministic tie-break.
func betterInventionCandidate(a, b inventionCandidate) bool {
	if a.time != b.time {
		return a.time < b.time
	}
	if a.feeKnown != b.feeKnown {
		return a.feeKnown
	}
	if a.feeKnown && a.feeRate != b.feeRate {
		return a.feeRate < b.feeRate
	}
	return a.facilityID < b.facilityID
}

// SelectInventionFacility chooses one eligible user-saved Engineering Complex
// for invention independently of any product. Only the account's configured
// saved facilities are read; observed corporation structures are never mixed
// in. Candidates must be saved as manufacturing, be an Engineering Complex
// hull allowed in their security band, be enabled for automatic selection,
// have an exact valid rig fit and configured assumed services that fit the
// hull and include an SDE activity 8 (invention) service line with one or more
// product scopes. Exact invention hull/rig time and cost modifiers must resolve
// from stored SDE invention data. When none is eligible the result has ID 0,
// Time 1, Cost 1 and an explanation instead of blocking the caller's job.
func SelectInventionFacility(ctx context.Context, tx pgx.Tx, userID int64) (InventionFacility, error) {
	if userID <= 0 {
		return InventionFacility{}, fmt.Errorf("invalid invention facility request")
	}
	session := SessionFor(ctx, tx)
	sites, err := session.loadUserSavedSites(ctx, userID)
	if err != nil {
		return InventionFacility{}, err
	}
	if len(sites) > 0 {
		ids := make([]int64, 0, len(sites))
		for _, site := range sites {
			ids = append(ids, site.FacilityID)
		}
		if err := session.ensureServices(ctx, ids); err != nil {
			return InventionFacility{}, err
		}
		if err := session.ensureRigs(ctx, ids); err != nil {
			return InventionFacility{}, err
		}
	}
	var eligible []inventionCandidate
	var rejected []string
	for _, site := range sites {
		candidate, reasons, err := session.evaluateInventionSite(ctx, site)
		if err != nil {
			return InventionFacility{}, err
		}
		if len(reasons) > 0 {
			rejected = append(rejected, fmt.Sprintf("%s (#%d): %s", site.Name, site.FacilityID, strings.Join(reasons, "; ")))
			continue
		}
		eligible = append(eligible, candidate)
	}
	if len(eligible) == 0 {
		explanation := "No eligible saved Engineering Complex is available for invention; base time and cost estimates apply."
		if len(rejected) > 0 {
			explanation += " Rejected: " + strings.Join(rejected, "; ")
		}
		return InventionFacility{
			ID:          0,
			Time:        1,
			Cost:        1,
			FeeRate:     0,
			FeeKnown:    false,
			Explanation: explanation,
		}, nil
	}
	best := eligible[0]
	for _, candidate := range eligible[1:] {
		if betterInventionCandidate(candidate, best) {
			best = candidate
		}
	}
	return InventionFacility{
		ID:          best.facilityID,
		Name:        best.name,
		Time:        best.time,
		Cost:        best.cost,
		FeeRate:     best.feeRate,
		FeeKnown:    best.feeKnown,
		Explanation: best.explanation,
	}, nil
}

func (s *SelectionSession) evaluateInventionSite(ctx context.Context, site savedSite) (inventionCandidate, []string, error) {
	var reasons []string
	reject := func(reason string) { reasons = append(reasons, reason) }
	if !site.EligibleForAuto {
		return inventionCandidate{}, []string{"disabled for automatic selection"}, nil
	}
	if site.Activity != "manufacturing" {
		reject(fmt.Sprintf("saved activity %q is not a manufacturing Engineering Complex entry", site.Activity))
	}
	hullSupported := IsComplex(site.HullID)
	if !hullSupported {
		reject(fmt.Sprintf("hull %s does not support invention", HullName(site.HullID)))
	}
	if site.RigFitMode != "exact" {
		reject("legacy tier estimate requires review; exact rig slots are required")
	}
	band, bandKnown := savedSiteBand(site)
	if !bandKnown {
		reject("system or security status unavailable")
	}
	if bandKnown && hullSupported {
		denied, reason, err := s.hullSecurityRestriction(ctx, site.HullID, band)
		if err != nil {
			return inventionCandidate{}, nil, err
		}
		if denied {
			reject(reason)
		}
	}
	var serviceID int64
	var serviceName string
	var matchingLines []int64
	if site.ServiceFitMode != "assumed" {
		reject("service assumptions unavailable; configured assumed services are required for invention")
	} else if bandKnown && hullSupported {
		serviceIDs, serviceNames, err := s.siteServices(ctx, site)
		if err != nil {
			return inventionCandidate{}, nil, err
		}
		if len(serviceIDs) == 0 {
			reject("no industry service is assumed at this facility")
		} else {
			hullFacts, serviceFacts, fitErr := s.serviceFitFacts(ctx, site.HullID, serviceIDs, band)
			if fitErr != nil {
				reject("service fitting facts unavailable: " + fitErr.Error())
			} else if err := industryrules.ValidateServiceFit(hullFacts, serviceFacts); err != nil {
				reject("service assumptions do not fit this hull and security band: " + err.Error())
			} else {
				for i, id := range serviceIDs {
					lines, supported, err := s.serviceSupportsActivity(ctx, id, inventionActivityID)
					if err != nil {
						return inventionCandidate{}, nil, fmt.Errorf("service %d invention activity: %w", id, err)
					}
					if supported && serviceID == 0 {
						serviceID = id
						serviceName = serviceNames[i]
						matchingLines = append([]int64(nil), lines...)
					}
				}
				if serviceID == 0 {
					reject("no assumed service supports invention (activity 8)")
				}
			}
		}
	}
	if len(reasons) > 0 {
		return inventionCandidate{}, reasons, nil
	}

	rigs, err := s.siteFittedRigs(ctx, site)
	if err != nil {
		return inventionCandidate{}, nil, err
	}
	if err := s.validateExactRigFit(ctx, site.HullID, rigs); err != nil {
		reject("exact rig fit unavailable: " + err.Error())
		return inventionCandidate{}, reasons, nil
	}
	hullTime, hullCost, err := s.inventionHullFactors(ctx, site.HullID)
	if err != nil {
		reject("hull invention time/cost data unavailable: " + err.Error())
		return inventionCandidate{}, reasons, nil
	}
	rigIDs := make([]int64, 0, len(rigs))
	for _, rig := range rigs {
		rigIDs = append(rigIDs, rig.TypeID)
	}
	modifiers, err := s.rigCatalog(ctx, rigIDs, band)
	if err != nil {
		reject("invention rig factors unavailable: " + err.Error())
		return inventionCandidate{}, reasons, nil
	}
	rigFactors, err := industryrules.ActivityFactors(inventionActivityName, modifiers)
	if err != nil {
		reject("invention rig factors unavailable: " + err.Error())
		return inventionCandidate{}, reasons, nil
	}
	factors, err := industryrules.Compose(
		industryrules.Factors{Material: 1, Time: hullTime, Cost: hullCost},
		rigFactors,
	)
	if err != nil {
		reject("invention time/cost factors unavailable: " + err.Error())
		return inventionCandidate{}, reasons, nil
	}

	taxValid := !math.IsNaN(site.FacilityTaxPct) && !math.IsInf(site.FacilityTaxPct, 0) &&
		site.FacilityTaxPct >= 0 && site.FacilityTaxPct <= 100
	taxFraction := site.FacilityTaxPct / 100
	sci, sciKnown, err := s.industryCostIndex(ctx, site.SystemID, inventionActivityName)
	if err != nil {
		return inventionCandidate{}, nil, err
	}
	feeKnown := false
	feeRate := 0.0
	if sciKnown && taxValid {
		rate := buildplan.JobFee(1, sci, factors.Cost, taxFraction, false)
		if !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0 {
			feeRate = rate
			feeKnown = true
		}
	}

	rigEvidence, err := s.siteRigs(ctx, site)
	if err != nil {
		return inventionCandidate{}, nil, err
	}
	rigEvidence = inventionRigEvidence(rigEvidence, modifiers)
	explanation := buildInventionExplanation(site, band, serviceID, serviceName, matchingLines,
		rigEvidence, factors, hullTime, hullCost, rigFactors, taxFraction, taxValid, sci, sciKnown, feeRate, feeKnown)
	return inventionCandidate{
		facilityID:  site.FacilityID,
		name:        site.Name,
		time:        factors.Time,
		cost:        factors.Cost,
		feeRate:     feeRate,
		feeKnown:    feeKnown,
		explanation: explanation,
	}, nil, nil
}

// serviceSupportsActivity reports whether a service has at least one SDE line
// for activityID whose product scope is resolved group/category membership.
// Missing line data or type-list/unknown membership fails closed.
func (s *SelectionSession) serviceSupportsActivity(ctx context.Context, serviceID, activityID int64) ([]int64, bool, error) {
	details, err := s.serviceLineDetails(ctx, serviceID, activityID)
	if err != nil {
		return nil, false, err
	}
	if len(details) == 0 {
		return nil, false, nil
	}
	type lineState struct {
		resolved  bool
		uncertain bool
	}
	lines := map[int64]*lineState{}
	var order []int64
	for _, detail := range details {
		state := lines[detail.lineID]
		if state == nil {
			state = &lineState{}
			lines[detail.lineID] = state
			order = append(order, detail.lineID)
		}
		if detail.kind == nil || detail.member == nil {
			state.uncertain = true
			continue
		}
		switch *detail.kind {
		case "group", "category":
			state.resolved = true
		default:
			state.uncertain = true
		}
	}
	var matching []int64
	unresolved := false
	for _, lineID := range order {
		state := lines[lineID]
		if state.resolved {
			matching = append(matching, lineID)
		}
		if state.uncertain {
			unresolved = true
		}
	}
	if unresolved || len(matching) == 0 {
		return nil, false, nil
	}
	return matching, true, nil
}

// inventionHullFactors reads hull cost and time multipliers for invention from
// stored SDE industry modifiers. Only activity "invention" rows with no
// product filter are accepted; manufacturing attributes are never reused.
func (s *SelectionSession) inventionHullFactors(ctx context.Context, hullID int64) (float64, float64, error) {
	if entry, ok := s.inventionHulls[hullID]; ok {
		return entry.time, entry.cost, entry.err
	}
	timeFactor, costFactor, err := s.loadInventionHullFactors(ctx, hullID)
	s.inventionHulls[hullID] = inventionHullCacheEntry{time: timeFactor, cost: costFactor, err: err}
	return timeFactor, costFactor, err
}

func (s *SelectionSession) loadInventionHullFactors(ctx context.Context, hullID int64) (float64, float64, error) {
	rows, err := s.tx.Query(ctx, `SELECT m.dimension,m.filter_id,COALESCE(a.value,0),(a.type_id IS NOT NULL)
		FROM sde_industry_modifiers m
		LEFT JOIN sde_type_attributes a ON a.type_id=m.type_id AND a.attribute_id=m.attribute_id
		WHERE m.type_id=$1 AND m.activity='invention' AND m.dimension IN ('time','cost')
		ORDER BY m.dimension,m.attribute_id,m.filter_id`, hullID)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var hasTime, hasCost bool
	var timeFactor, costFactor float64
	for rows.Next() {
		var dimension string
		var filterID int64
		var value float64
		var hasValue bool
		if err := rows.Scan(&dimension, &filterID, &value, &hasValue); err != nil {
			return 0, 0, err
		}
		if filterID != 0 {
			return 0, 0, fmt.Errorf("hull %s has product-filtered invention modifiers; cannot select without a product", HullName(hullID))
		}
		if !hasValue || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
			return 0, 0, fmt.Errorf("hull %s invention modifier value unavailable", HullName(hullID))
		}
		switch dimension {
		case "time":
			if hasTime {
				return 0, 0, fmt.Errorf("ambiguous hull %s invention time modifier", HullName(hullID))
			}
			hasTime, timeFactor = true, value
		case "cost":
			if hasCost {
				return 0, 0, fmt.Errorf("ambiguous hull %s invention cost modifier", HullName(hullID))
			}
			hasCost, costFactor = true, value
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if !hasTime || !hasCost {
		return 0, 0, fmt.Errorf("hull %s invention time/cost modifier missing", HullName(hullID))
	}
	return timeFactor, costFactor, nil
}

// industryCostIndex reads the stored cost index for one system and activity.
// A missing or non-positive index is reported as unknown; the facility's saved
// manufacturing SCI override is intentionally not inherited.
func (s *SelectionSession) industryCostIndex(ctx context.Context, systemID int64, activity string) (float64, bool, error) {
	if systemID <= 0 || activity == "" {
		return 0, false, nil
	}
	key := costIndexKey{systemID: systemID, activity: activity}
	if entry, ok := s.systemCostIndices[key]; ok {
		return entry.costIndex, entry.known, entry.err
	}
	var index float64
	err := s.tx.QueryRow(ctx, `SELECT cost_index FROM industry_cost_indices
		WHERE solar_system_id=$1 AND activity=$2`, systemID, activity).Scan(&index)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.systemCostIndices[key] = costIndexCacheEntry{}
			return 0, false, nil
		}
		return 0, false, err
	}
	if math.IsNaN(index) || math.IsInf(index, 0) || index <= 0 {
		s.systemCostIndices[key] = costIndexCacheEntry{}
		return 0, false, nil
	}
	s.systemCostIndices[key] = costIndexCacheEntry{costIndex: index, known: true}
	return index, true, nil
}

func inventionRigEvidence(rigs []FacilityRigEvidence, modifiers []industryrules.Modifier) []FacilityRigEvidence {
	out := append([]FacilityRigEvidence(nil), rigs...)
	for i := range out {
		applied := map[string]bool{}
		for _, mod := range modifiers {
			if mod.RigID != out[i].TypeID || mod.Activity != inventionActivityName || mod.Filter != nil {
				continue
			}
			applied[mod.Dimension] = true
		}
		out[i].Dimensions = out[i].Dimensions[:0]
		for _, dimension := range []string{"material", "time", "cost"} {
			if applied[dimension] {
				out[i].Dimensions = append(out[i].Dimensions, dimension)
			}
		}
		out[i].Applies = len(out[i].Dimensions) > 0
	}
	return out
}

func buildInventionExplanation(site savedSite, band string, serviceID int64, serviceName string,
	matchingLines []int64, rigs []FacilityRigEvidence, factors industryrules.Factors,
	hullTime, hullCost float64, rigFactors industryrules.Factors, taxFraction float64, taxValid bool,
	sci float64, sciKnown bool, feeRate float64, feeKnown bool) string {
	parts := []string{
		fmt.Sprintf("automatic invention facility %s (saved facility %d)", site.Name, site.FacilityID),
		fmt.Sprintf("hull %s (%d)", HullName(site.HullID), site.HullID),
		fmt.Sprintf("band %s (%s)", band, bandLabel(band)),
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
				rigParts = append(rigParts, fmt.Sprintf("%s (%d, does not apply to invention)", name, rig.TypeID))
			}
		}
		parts = append(parts, "rigs "+strings.Join(rigParts, ", "))
	}
	lineParts := make([]string, 0, len(matchingLines))
	for _, line := range matchingLines {
		lineParts = append(lineParts, strconv.FormatInt(line, 10))
	}
	if serviceName == "" {
		serviceName = "Service #" + strconv.FormatInt(serviceID, 10)
	}
	parts = append(parts, fmt.Sprintf("service %s (%d) activity %d line %s", serviceName, serviceID, inventionActivityID, strings.Join(lineParts, ",")))
	parts = append(parts, fmt.Sprintf("invention time factor %s (hull %s x rigs %s), cost factor %s (hull %s x rigs %s)",
		formatFactor(factors.Time), formatFactor(hullTime), formatFactor(rigFactors.Time),
		formatFactor(factors.Cost), formatFactor(hullCost), formatFactor(rigFactors.Cost)))
	switch {
	case feeKnown:
		parts = append(parts, fmt.Sprintf("fee rate %s = invention cost index %s x cost factor %s + facility tax %s + SCC %s",
			formatFactor(feeRate), formatFactor(sci), formatFactor(factors.Cost),
			formatFactor(taxFraction), formatFactor(buildplan.SCCSurcharge)))
	case !sciKnown:
		parts = append(parts, fmt.Sprintf("fee rate unavailable: invention cost index for system %d is unavailable (saved manufacturing SCI override is not inherited)", site.SystemID))
	case !taxValid:
		parts = append(parts, "fee rate unavailable: facility tax is invalid")
	default:
		parts = append(parts, "fee rate unavailable: invention cost index or fee data is invalid")
	}
	parts = append(parts, "success probability unchanged")
	return strings.Join(parts, "; ")
}
