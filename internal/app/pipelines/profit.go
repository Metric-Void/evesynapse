package pipelines

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/buildplan"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
	"evesynapse/internal/piplan"
)

// profitView is the gross job valuation shown above the selected job. It
// mirrors CEVE's ProfitHelper: materials and all job fees are cost, final
// target output at the stored Jita IV-4 best sell is value, and profit is
// value minus cost. Rate is the profit divided by cost. Each field is
// independent: when only one side is known, the other fields use "—" and
// Missing gives a concise reason. A zero cost keeps Cost/Value/Profit but
// leaves Rate unavailable.
type profitView struct {
	Cost    string
	Value   string
	Profit  string
	Rate    string
	Loss    bool
	Missing string
}

const (
	profitMissing         = "—"
	profitMaxIssueReasons = 3
	profitMaxIssueRunes   = 400
)

type profitCostKey struct {
	systemID int64
	activity string
}

type profitFacility struct {
	ID             int64
	Name           string
	SystemID       int64
	SystemName     string
	Activity       string
	FacilityTaxPct float64
	SciOverridePct *float64
}

// profitData is the stored market and facility input for one calculation.
// Value maps contain usable prices; a missing map entry is an incomplete
// valuation, never zero. A known zero adjusted price is valid and stored in
// adjusted; invalid adjusted values are recorded in adjustedIssues so the
// reason can distinguish missing, null, non-finite and negative rows.
type profitData struct {
	quotes         map[int64]float64
	adjusted       map[int64]float64
	adjustedIssues map[int64]string
	facilities     map[int64]profitFacility
	costIndices    map[profitCostKey]float64
	baseMaterials  map[int64][]pipeline.Ingredient
	names          map[int64]string
	// invention carries the selected science facility's separate fee rate.
	// nil means this valuation has no invention fee context (for example a
	// job without science), preserving legacy gross estimates.
	invention *profitInvention
	// pricing, when present, prices external material demand through the
	// shared account material rules at each consuming structure. nil keeps a
	// legacy Jita IV-4 best-sell fallback for default callers and tests.
	pricing *materialPricing
}

// profitInvention is the invention facility's fee input for gross profit.
// FeeRate is the fraction applied to the invention job's EIV, which EVE
// defines as 2% of the invented product blueprint's ME0 base-material value;
// the caller applies it to expected attempts, never whole attempts.
type profitInvention struct {
	ID       int64
	Name     string
	FeeRate  float64
	FeeKnown bool
}

func profitInventionLabel(inv profitInvention) string {
	if name := strings.TrimSpace(inv.Name); name != "" {
		return name
	}
	return fmt.Sprintf("facility #%d", inv.ID)
}

type profitIssues struct {
	seen map[string]bool
	list []string
}

func (i *profitIssues) add(format string, args ...any) {
	if i.seen == nil {
		i.seen = make(map[string]bool)
	}
	reason := fmt.Sprintf(format, args...)
	reason = strings.TrimSpace(reason)
	if reason == "" || i.seen[reason] {
		return
	}
	i.seen[reason] = true
	i.list = append(i.list, reason)
}

// summary keeps the explanation concise: at most three distinct reasons plus
// a count of the remainder, capped to a readable length.
func (i *profitIssues) summary() string {
	if len(i.list) == 0 {
		return ""
	}
	shown := i.list
	extra := 0
	if len(shown) > profitMaxIssueReasons {
		extra = len(shown) - profitMaxIssueReasons
		shown = shown[:profitMaxIssueReasons]
	}
	parts := append([]string(nil), shown...)
	if extra > 0 {
		parts = append(parts, fmt.Sprintf("and %d more pricing gaps", extra))
	}
	return truncateRunes(strings.Join(parts, "; "), profitMaxIssueRunes)
}

func profitFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func profitTypeLabel(names map[int64]string, typeID int64) string {
	if name := strings.TrimSpace(names[typeID]); name != "" {
		return fmt.Sprintf("%s (#%d)", name, typeID)
	}
	return fmt.Sprintf("Type #%d", typeID)
}

func profitFacilityLabel(facility profitFacility) string {
	if name := strings.TrimSpace(facility.Name); name != "" {
		return name
	}
	return fmt.Sprintf("facility #%d", facility.ID)
}

func unavailableProfit(reason string) profitView {
	return profitView{
		Cost: profitMissing, Value: profitMissing, Profit: profitMissing, Rate: profitMissing,
		Missing: reason,
	}
}

// profitScienceWarningIgnorable reports whether every part of a science
// warning affects time only. Time does not change ISK cost; any other warning
// (missing probability, origin, decryptor, materials or an unknown mode)
// makes the science cost incomplete.
func profitScienceWarningIgnorable(warning string) bool {
	for _, part := range strings.Split(warning, ";") {
		switch strings.TrimSpace(part) {
		case "", "Invention time is unavailable.", "Source copying time is unavailable.", "Source copy runs are unavailable.":
		default:
			return false
		}
	}
	return true
}

// profitQuote accepts only a positive finite sell quote. A zero sell quote is
// not a usable valuation.
func profitQuote(data profitData, typeID int64) (float64, bool) {
	price, ok := data.quotes[typeID]
	if !ok || !profitFinite(price) || price <= 0 {
		return 0, false
	}
	return price, true
}

// profitAdjusted accepts a known zero adjusted price (ESI publishes real
// zeroes). Missing rows and null/non-finite/negative values stay incomplete
// and report which case occurred.
func profitAdjusted(data profitData, typeID int64) (float64, bool, string) {
	if price, ok := data.adjusted[typeID]; ok {
		switch {
		case math.IsNaN(price) || math.IsInf(price, 0):
			return 0, false, "non-finite adjusted price"
		case price < 0:
			return 0, false, "negative adjusted price"
		default:
			return price, true, ""
		}
	}
	if reason, ok := data.adjustedIssues[typeID]; ok && strings.TrimSpace(reason) != "" {
		return 0, false, strings.TrimSpace(reason)
	}
	return 0, false, "missing adjusted price"
}

// profitTotalCost is the gross cost side shared by the displayed profit view
// and in-memory optimization evaluation. It charges bought external demand
// (including destination courier and gas conversion), expected science
// consumables, manufacturing/reaction installation fees and invention fees.
func profitTotalCost(layout pipeline.Layout, data profitData, issues *profitIssues) (float64, bool) {
	materialCost, materialOK := profitMaterialCost(layout, data, issues)
	fees, feesOK := profitJobFees(layout, data, issues)
	costOK := materialOK && feesOK
	totalCost := materialCost + fees
	if costOK && (!profitFinite(totalCost) || totalCost < 0) {
		issues.add("job cost is invalid")
		costOK = false
	}
	return totalCost, costOK
}

// calculateProfitCost returns the same gross cost shown as the displayed
// Profit Cost, or a concise reason when it is incomplete. Output value quotes
// are deliberately not required because the displayed Cost side remains
// available when only the sale value is unknown.
func calculateProfitCost(layout pipeline.Layout, data profitData) (float64, string) {
	issues := &profitIssues{}
	totalCost, costOK := profitTotalCost(layout, data, issues)
	if !costOK {
		reason := issues.summary()
		if reason == "" {
			reason = "job cost is unavailable"
		}
		return 0, reason
	}
	return totalCost, ""
}

func calculateProfit(layout pipeline.Layout, data profitData) profitView {
	issues := &profitIssues{}

	value, valueOK := profitOutputValue(layout, data, issues)
	totalCost, costOK := profitTotalCost(layout, data, issues)
	if valueOK && (!profitFinite(value) || value < 0) {
		issues.add("output value is invalid")
		valueOK = false
	}

	profitOK := valueOK && costOK
	profit := value - totalCost
	if profitOK && !profitFinite(profit) {
		issues.add("job profit overflow")
		profitOK = false
	}
	rateOK := profitOK && totalCost > 0
	if profitOK && totalCost == 0 {
		issues.add("job cost is zero; profit rate is unavailable")
	}
	if profitOK && profit == 0 {
		profit = 0 // normalize negative zero
	}

	view := profitView{
		Cost:    profitMissing,
		Value:   profitMissing,
		Profit:  profitMissing,
		Rate:    profitMissing,
		Missing: issues.summary(),
	}
	if valueOK {
		view.Value = esi.FormatISK(value) + " ISK"
	}
	if costOK {
		view.Cost = esi.FormatISK(totalCost) + " ISK"
	}
	if profitOK {
		view.Profit = esi.FormatISK(profit) + " ISK"
		view.Loss = profit < 0
	}
	if rateOK {
		ratio := profit / totalCost
		if !profitFinite(ratio) {
			issues.add("profit rate is invalid")
			view.Missing = issues.summary()
		} else {
			view.Rate = fmt.Sprintf("%.2f%%", ratio*100)
		}
	}
	return view
}

// profitOutputValue values only the selected final targets' produced output,
// matching ProfitHelper's totalPrice. Intermediate surplus is consumed or
// left in the plan and is not counted as saleable output. Its result is
// independent from material/fee availability.
func profitOutputValue(layout pipeline.Layout, data profitData, issues *profitIssues) (float64, bool) {
	var value float64
	roots := 0
	complete := true
	for _, step := range layout.Steps {
		if !step.Root {
			continue
		}
		if step.Output < 0 {
			issues.add("invalid final output quantity for %s", profitTypeLabel(data.names, step.ProductID))
			complete = false
			continue
		}
		if step.Output == 0 {
			continue
		}
		roots++
		price, ok := profitQuote(data, step.ProductID)
		if !ok {
			issues.add("missing Jita IV-4 best sell quote for output %s", profitTypeLabel(data.names, step.ProductID))
			complete = false
			continue
		}
		value += float64(step.Output) * price
		if !profitFinite(value) {
			issues.add("output value overflow")
			return value, false
		}
	}
	if roots == 0 {
		issues.add("no final product output in this job")
		complete = false
	}
	return value, complete
}

// profitMaterialCost sums bought leaves and expected invention consumables.
// Edges with a producer are internal production and are never charged again
// here; science edges are replaced by each requirement's fractional expected
// quantity (ScienceNeed.ExpectedQuantity), avoiding both the whole-attempt
// overstatement and double counting.
func profitMaterialCost(layout pipeline.Layout, data profitData, issues *profitIssues) (float64, bool) {
	engine := data.pricing
	if engine == nil {
		engine = profitLegacyMaterialPricing(data)
	}
	return profitMaterialCostPriced(layout, data, engine, issues)
}

// profitLegacyMaterialPricing keeps the pre-settings Jita IV-4 best-sell
// estimate for callers that have no shared pricing snapshot. It uses the same
// batch aggregation and issue path as configured pricing.
func profitLegacyMaterialPricing(data profitData) *materialPricing {
	sell := make(map[int64]scienceQuote, len(data.quotes))
	for typeID, price := range data.quotes {
		if profitFinite(price) && price > 0 {
			sell[typeID] = scienceQuote{price: price}
		}
	}
	return &materialPricing{
		settings: pipeline.MaterialSettings{
			Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
			Overrides:  map[int64]pipeline.MaterialRule{},
			Compressed: map[int64]int64{},
		},
		buy:   map[int64]scienceQuote{},
		sell:  sell,
		names: data.names,
	}
}

// profitScienceCoverage records science consumable types already priced from
// their fractional expected consumption so their whole-attempt science edges
// are not charged again. Source blueprint copies are non-market inputs.
func profitScienceCoverage(layout pipeline.Layout) (map[int64]bool, map[int64]bool) {
	coveredScience := map[int64]bool{}
	sourceCopies := map[int64]bool{}
	for _, req := range layout.Science {
		for _, material := range req.Materials {
			if material.TypeID <= 0 {
				continue
			}
			if isSourceBlueprintCopy(req, material.TypeID) {
				sourceCopies[material.TypeID] = true
				continue
			}
			coveredScience[material.TypeID] = true
		}
	}
	return coveredScience, sourceCopies
}

type profitMaterialDemandKey struct {
	typeID int64
	siteID int64
}

type profitMaterialDemand struct {
	key      profitMaterialDemandKey
	quantity int64
	overflow bool
}

// profitMaterialCostPriced charges gross external demand through the shared
// material pricing engine. Integer material quantities are aggregated by type
// and consuming structure before calling batch, so gas conversion rounds once
// per demand group rather than per plan line. Fractional invention
// consumables use unit pricing at the invention destination instead.
func profitMaterialCostPriced(layout pipeline.Layout, data profitData, engine *materialPricing, issues *profitIssues) (float64, bool) {
	coveredScience, sourceCopies := profitScienceCoverage(layout)
	var cost float64
	complete := true

	steps := make(map[string]pipeline.Step, len(layout.Steps))
	// Connected schematics share one planet. Only final outputs and the
	// quantities sent to non-PI jobs cross the customs office outbound.
	// Purchased imports are priced separately by materialPricing.batch.
	export := func(typeID, quantity int64) {
		if engine.piFees.CustomsPct == 0 || quantity == 0 {
			return
		}
		commodity, ok := piplan.AllCommodities[data.names[typeID]]
		if !ok {
			issues.add("missing PI export taxable value for %s", profitTypeLabel(data.names, typeID))
			complete = false
			return
		}
		cost += float64(quantity) * commodity.TaxValue * (engine.piFees.CustomsPct / 100)
	}
	for _, step := range layout.Steps {
		steps[step.Key] = step
		if step.Root && step.Kind == "planetary" {
			export(step.ProductID, step.Output)
		}
	}
	demands := map[profitMaterialDemandKey]int{}
	order := make([]profitMaterialDemand, 0)
	for _, edge := range layout.Edges {
		if edge.ProducerKey != "" {
			if !edge.Science && steps[edge.ProducerKey].Kind == "planetary" && steps[edge.ConsumerKey].Kind != "planetary" {
				export(edge.ProductID, edge.Quantity)
			}
			continue
		}
		if edge.Quantity < 0 {
			issues.add("invalid material quantity for %s", profitTypeLabel(data.names, edge.ProductID))
			complete = false
			continue
		}
		if edge.Quantity == 0 {
			continue
		}
		if edge.Science && (coveredScience[edge.ProductID] || sourceCopies[edge.ProductID]) {
			continue
		}
		siteID := edge.DestinationID
		if siteID <= 0 {
			if step, ok := steps[edge.ConsumerKey]; ok {
				siteID = step.Site.ID
			}
		}
		siteID = materialPricingDestination(siteID, steps[edge.ConsumerKey], edge.Science)
		key := profitMaterialDemandKey{typeID: edge.ProductID, siteID: siteID}
		index, ok := demands[key]
		if !ok {
			demands[key] = len(order)
			order = append(order, profitMaterialDemand{key: key, quantity: edge.Quantity})
			continue
		}
		if order[index].overflow {
			continue
		}
		if edge.Quantity > math.MaxInt64-order[index].quantity {
			order[index].overflow = true
			complete = false
			issues.add("material quantity overflow for %s", profitTypeLabel(data.names, edge.ProductID))
			continue
		}
		order[index].quantity += edge.Quantity
	}

	for _, demand := range order {
		if demand.overflow {
			continue
		}
		label := profitTypeLabel(data.names, demand.key.typeID)
		batch := engine.batch(demand.key.typeID, demand.key.siteID, demand.quantity)
		if issue := strings.TrimSpace(batch.Issue); issue != "" {
			issues.add("%s for material %s", issue, label)
			complete = false
			continue
		}
		if !profitFinite(batch.Total) || batch.Total < 0 {
			issues.add("invalid material cost for %s", label)
			complete = false
			continue
		}
		cost += batch.Total
		if !profitFinite(cost) {
			issues.add("material cost overflow")
			return cost, false
		}
	}

	scienceSiteID := profitSciencePricingSite(data, engine)
	for _, req := range layout.Science {
		if req.Mode == "existing" {
			continue
		}
		if warning := strings.TrimSpace(req.Warning); warning != "" && !profitScienceWarningIgnorable(warning) {
			issues.add("invention estimate for %s is incomplete: %s", profitTypeLabel(data.names, req.ProductID), warning)
			complete = false
			continue
		}
		if len(req.Materials) == 0 {
			issues.add("invention materials for %s are unavailable", profitTypeLabel(data.names, req.ProductID))
			complete = false
			continue
		}
		for _, material := range req.Materials {
			if material.TypeID <= 0 {
				issues.add("invalid invention material for %s", profitTypeLabel(data.names, req.ProductID))
				complete = false
				continue
			}
			if isSourceBlueprintCopy(req, material.TypeID) {
				continue
			}
			if !profitFinite(material.Expected) || material.Expected < 0 {
				issues.add("invalid invention quantity for %s", profitTypeLabel(data.names, material.TypeID))
				complete = false
				continue
			}
			if material.Expected == 0 {
				continue
			}
			label := profitTypeLabel(data.names, material.TypeID)
			unit := engine.unit(material.TypeID, scienceSiteID)
			if issue := strings.TrimSpace(unit.Issue); issue != "" {
				issues.add("%s for invention material %s", issue, label)
				complete = false
				continue
			}
			if !profitFinite(unit.Unit) || unit.Unit < 0 {
				issues.add("invalid invention material cost for %s", label)
				complete = false
				continue
			}
			line := material.Expected * unit.Unit
			if !profitFinite(line) {
				issues.add("material cost overflow")
				return cost, false
			}
			cost += line
			if !profitFinite(cost) {
				issues.add("material cost overflow")
				return cost, false
			}
		}
	}
	return cost, complete
}

// profitSciencePricingSite uses the selected invention facility when the job
// has one, falling back to the pricing engine's configured invention
// destination so science materials still receive their structure courier rule.
func profitSciencePricingSite(data profitData, engine *materialPricing) int64 {
	if data.invention != nil && data.invention.ID > 0 {
		return data.invention.ID
	}
	if engine != nil {
		return engine.inventionID
	}
	return 0
}

// profitJobFees computes EVE installation fees from the existing gross plan:
// EIV at ME0 base materials times adjusted price, then the saved facility's
// system cost index (or override), structure cost factor, facility tax and
// the SCC surcharge. Planetary steps have no installation fee. The same fee
// formula is shared with the Build Planner through buildplan.JobFee.
func profitJobFees(layout pipeline.Layout, data profitData, issues *profitIssues) (float64, bool) {
	var fees float64
	complete := true
	for _, step := range layout.Steps {
		if step.Kind == "planetary" {
			continue
		}
		if step.Runs < 0 {
			issues.add("invalid run count for %s", profitTypeLabel(data.names, step.ProductID))
			complete = false
			continue
		}
		if step.Runs == 0 {
			continue
		}
		label := profitTypeLabel(data.names, step.ProductID)
		if step.Site.Review {
			reason := strings.TrimSpace(step.Site.Explanation)
			if reason == "" {
				reason = "facility requires review"
			} else {
				reason = truncateRunes(reason, 120)
			}
			issues.add("facility for %s requires review: %s", label, reason)
			complete = false
			continue
		}
		if step.Site.ID <= 0 {
			issues.add("no saved facility selected for %s; job fees are incomplete", label)
			complete = false
			continue
		}
		if !profitFinite(step.Site.Cost) || step.Site.Cost <= 0 {
			issues.add("invalid facility cost factor for %s", label)
			complete = false
			continue
		}
		facility, ok := data.facilities[step.Site.ID]
		if !ok {
			issues.add("saved facility #%d for %s is unavailable", step.Site.ID, label)
			complete = false
			continue
		}
		activity := "manufacturing"
		if step.Kind == "reaction" {
			activity = "reaction"
		}
		if facility.Activity != "" && facility.Activity != activity {
			issues.add("saved facility %s for %s is configured for %s, not %s",
				profitFacilityLabel(facility), label, facility.Activity, activity)
			complete = false
			continue
		}
		materials := data.baseMaterials[step.RecipeID]
		if len(materials) == 0 {
			issues.add("base materials for recipe #%d (%s) are unavailable", step.RecipeID, label)
			complete = false
			continue
		}
		var eiv float64
		eivKnown := true
		for _, material := range materials {
			if material.TypeID <= 0 || material.Quantity <= 0 {
				issues.add("invalid base material for recipe #%d (%s)", step.RecipeID, label)
				eivKnown = false
				continue
			}
			adjusted, ok, reason := profitAdjusted(data, material.TypeID)
			if !ok {
				if reason == "" {
					reason = "missing adjusted price"
				}
				issues.add("%s for job fee material %s", reason, profitTypeLabel(data.names, material.TypeID))
				eivKnown = false
				continue
			}
			eiv += float64(material.Quantity) * adjusted
			if !profitFinite(eiv) {
				issues.add("job fee EIV overflow for %s", label)
				eivKnown = false
				break
			}
		}
		if !eivKnown || eiv < 0 || !profitFinite(eiv) {
			complete = false
			continue
		}
		eiv *= float64(step.Runs)
		if !profitFinite(eiv) {
			issues.add("job fee EIV overflow for %s", label)
			complete = false
			continue
		}
		var costIndex float64
		if facility.SciOverridePct != nil {
			if !profitFinite(*facility.SciOverridePct) || *facility.SciOverridePct < 0 || *facility.SciOverridePct > 100 {
				issues.add("invalid cost index override for facility %s", profitFacilityLabel(facility))
				complete = false
				continue
			}
			costIndex = *facility.SciOverridePct / 100
		} else {
			if facility.SystemID <= 0 {
				issues.add("facility %s has no solar system for its cost index", profitFacilityLabel(facility))
				complete = false
				continue
			}
			index, ok := data.costIndices[profitCostKey{systemID: facility.SystemID, activity: activity}]
			if !ok || !profitFinite(index) || index <= 0 {
				system := strings.TrimSpace(facility.SystemName)
				if system == "" {
					system = fmt.Sprintf("system #%d", facility.SystemID)
				}
				issues.add("missing %s cost index for %s (facility %s)", activity, system, profitFacilityLabel(facility))
				complete = false
				continue
			}
			costIndex = index
		}
		if !profitFinite(facility.FacilityTaxPct) || facility.FacilityTaxPct < 0 || facility.FacilityTaxPct > 100 {
			issues.add("invalid facility tax for facility %s", profitFacilityLabel(facility))
			complete = false
			continue
		}
		fee := buildplan.JobFee(eiv, costIndex, step.Site.Cost, facility.FacilityTaxPct/100, false)
		if !profitFinite(fee) || fee < 0 {
			issues.add("invalid job fee for %s", label)
			complete = false
			continue
		}
		fees += fee
		if !profitFinite(fees) {
			issues.add("job fee overflow")
			return fees, false
		}
	}
	inventionFees, inventionOK := profitInventionFees(layout, data, issues)
	if !inventionOK {
		complete = false
	}
	fees += inventionFees
	if !profitFinite(fees) {
		issues.add("job fee overflow")
		return fees, false
	}
	return fees, complete
}

// profitInventionFees adds invention installation fees when the independently
// selected science facility is known. EVE bases each invention attempt's job
// cost on 2% of the invented product blueprint's ME0 base-material EIV, then
// applies the facility fee rate (system cost index x structure cost factor,
// facility tax and the SCC surcharge). Expected attempts are used because
// progress and materials are estimated on average. An unknown facility never
// makes an otherwise useful gross profit unavailable: the fee is excluded and
// the assumption is disclosed in the profit view's Missing note.
func profitInventionFees(layout pipeline.Layout, data profitData, issues *profitIssues) (float64, bool) {
	if data.invention == nil {
		return 0, true
	}
	hasInvention := false
	for _, req := range layout.Science {
		if req.Mode != "existing" {
			hasInvention = true
			break
		}
	}
	if !hasInvention {
		return 0, true
	}
	inv := *data.invention
	if inv.ID <= 0 || !inv.FeeKnown {
		if inv.ID <= 0 {
			issues.add("no invention site selected; invention installation fees are excluded from gross cost")
		} else {
			issues.add("invention installation fees for %s are unavailable; excluded from gross cost", profitInventionLabel(inv))
		}
		return 0, true
	}
	if !profitFinite(inv.FeeRate) || inv.FeeRate < 0 {
		issues.add("invalid invention fee rate for %s", profitInventionLabel(inv))
		return 0, false
	}
	var fees float64
	complete := true
	for _, req := range layout.Science {
		if req.Mode == "existing" {
			continue
		}
		label := profitTypeLabel(data.names, req.ProductID)
		if warning := strings.TrimSpace(req.Warning); warning != "" && !profitScienceWarningIgnorable(warning) {
			// The science material estimate already reports this incomplete
			// step; do not invent a fee for an unknown attempt count.
			continue
		}
		expected := req.ExpectedAttempts
		if !profitFinite(expected) || expected < 0 {
			issues.add("invalid expected invention attempts for %s", label)
			complete = false
			continue
		}
		if expected == 0 {
			continue
		}
		materials := data.baseMaterials[req.RecipeID]
		if len(materials) == 0 {
			issues.add("base materials for invention blueprint #%d (%s) are unavailable", req.RecipeID, label)
			complete = false
			continue
		}
		var eiv float64
		eivKnown := true
		for _, material := range materials {
			if material.TypeID <= 0 || material.Quantity <= 0 {
				issues.add("invalid base material for invention blueprint #%d (%s)", req.RecipeID, label)
				eivKnown = false
				continue
			}
			adjusted, ok, reason := profitAdjusted(data, material.TypeID)
			if !ok {
				if reason == "" {
					reason = "missing adjusted price"
				}
				issues.add("%s for invention fee material %s", reason, profitTypeLabel(data.names, material.TypeID))
				eivKnown = false
				continue
			}
			eiv += float64(material.Quantity) * adjusted
			if !profitFinite(eiv) {
				issues.add("invention fee EIV overflow for %s", label)
				eivKnown = false
				break
			}
		}
		if !eivKnown || eiv < 0 || !profitFinite(eiv) {
			complete = false
			continue
		}
		// EVE's invention base job cost is 2% of the product blueprint's EIV
		// at ME0; use expected attempts, not the rounded whole-attempt count.
		baseCost := eiv * 0.02
		fee := baseCost * inv.FeeRate * expected
		if !profitFinite(fee) || fee < 0 {
			issues.add("invalid invention installation fee for %s", label)
			complete = false
			continue
		}
		fees += fee
		if !profitFinite(fees) {
			issues.add("job fee overflow")
			return fees, false
		}
	}
	return fees, complete
}

func loadProfitViewWithInvention(ctx context.Context, tx pgx.Tx, userID int64, layout pipeline.Layout, invention *profitInvention, pricing ...*materialPricing) (profitView, error) {
	var engine *materialPricing
	if len(pricing) > 0 {
		engine = pricing[0]
	}
	data, err := loadProfitDataWithInvention(ctx, tx, userID, layout, invention, engine)
	if err != nil {
		return profitView{}, err
	}
	if engine != nil {
		data.pricing = engine
	}
	return calculateProfit(layout, data), nil
}

func loadProfitDataWithInvention(ctx context.Context, tx pgx.Tx, userID int64, layout pipeline.Layout, invention *profitInvention, pricing *materialPricing) (profitData, error) {
	data := profitData{
		quotes:         map[int64]float64{},
		adjusted:       map[int64]float64{},
		adjustedIssues: map[int64]string{},
		facilities:     map[int64]profitFacility{},
		costIndices:    map[profitCostKey]float64{},
		baseMaterials:  map[int64][]pipeline.Ingredient{},
		names:          map[int64]string{},
		invention:      invention,
	}
	quoteIDs := map[int64]bool{}
	facilityIDs := map[int64]bool{}
	recipeIDs := map[int64]bool{}
	nameIDs := map[int64]bool{}
	addName := func(id int64) {
		if id > 0 {
			nameIDs[id] = true
		}
	}
	for _, step := range layout.Steps {
		addName(step.ProductID)
		if step.Unrefined != nil {
			addName(step.Unrefined.Pair.ProductID)
			addName(step.Unrefined.Pair.RawProductID)
		}
		if step.Root && step.Output > 0 && step.ProductID > 0 {
			quoteIDs[step.ProductID] = true
		}
		if step.Kind != "planetary" && step.Runs > 0 && !step.Site.Review && step.Site.ID > 0 {
			facilityIDs[step.Site.ID] = true
			recipeIDs[step.RecipeID] = true
		}
	}
	for _, req := range layout.Science {
		addName(req.ProductID)
		addName(req.OriginID)
		addName(req.DecryptorID)
		if req.Mode == "existing" {
			continue
		}
		if invention != nil && invention.ID > 0 && invention.FeeKnown && req.RecipeID > 0 {
			recipeIDs[req.RecipeID] = true
		}
		for _, material := range req.Materials {
			addName(material.TypeID)
			if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
				continue
			}
			if pricing == nil && material.Expected > 0 && profitFinite(material.Expected) {
				quoteIDs[material.TypeID] = true
			}
		}
	}
	for _, edge := range layout.Edges {
		if edge.ProducerKey != "" || edge.Quantity <= 0 || edge.ProductID <= 0 {
			continue
		}
		if pricing == nil {
			quoteIDs[edge.ProductID] = true
		}
		addName(edge.ProductID)
	}

	if len(facilityIDs) > 0 && userID > 0 {
		rows, err := tx.Query(ctx, `SELECT f.id,f.name,f.system_id,f.activity,f.facility_tax_pct,f.sci_override_pct,
			COALESCE(s.name,'')
			FROM user_industry_facilities f
			LEFT JOIN sde_systems s ON s.system_id=f.system_id
			WHERE f.user_id=$1 AND f.id=ANY($2::bigint[])
			ORDER BY f.id`, userID, sortedScienceIDs(facilityIDs))
		if err != nil {
			return profitData{}, err
		}
		systemIDs := map[int64]bool{}
		for rows.Next() {
			var facility profitFacility
			var override sql.NullFloat64
			if err := rows.Scan(&facility.ID, &facility.Name, &facility.SystemID, &facility.Activity,
				&facility.FacilityTaxPct, &override, &facility.SystemName); err != nil {
				rows.Close()
				return profitData{}, err
			}
			if override.Valid {
				value := override.Float64
				facility.SciOverridePct = &value
			}
			data.facilities[facility.ID] = facility
			if facility.SystemID > 0 {
				systemIDs[facility.SystemID] = true
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return profitData{}, err
		}
		if len(systemIDs) > 0 {
			rows, err := tx.Query(ctx, `SELECT solar_system_id,activity,cost_index
				FROM industry_cost_indices WHERE solar_system_id=ANY($1::bigint[])
				ORDER BY solar_system_id,activity`, sortedScienceIDs(systemIDs))
			if err != nil {
				return profitData{}, err
			}
			for rows.Next() {
				var key profitCostKey
				var index float64
				if err := rows.Scan(&key.systemID, &key.activity, &index); err != nil {
					rows.Close()
					return profitData{}, err
				}
				data.costIndices[key] = index
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return profitData{}, err
			}
		}
	}

	adjustedIDs := map[int64]bool{}
	if len(recipeIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT blueprint_type_id,material_type_id,quantity
			FROM sde_blueprint_materials
			WHERE blueprint_type_id=ANY($1::bigint[]) AND quantity>0
			ORDER BY blueprint_type_id,material_type_id`, sortedScienceIDs(recipeIDs))
		if err != nil {
			return profitData{}, err
		}
		for rows.Next() {
			var recipeID int64
			var material pipeline.Ingredient
			if err := rows.Scan(&recipeID, &material.TypeID, &material.Quantity); err != nil {
				rows.Close()
				return profitData{}, err
			}
			data.baseMaterials[recipeID] = append(data.baseMaterials[recipeID], material)
			adjustedIDs[material.TypeID] = true
			addName(material.TypeID)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return profitData{}, err
		}
	}
	if len(adjustedIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT type_id,adjusted_price FROM guide_prices
			WHERE type_id=ANY($1::bigint[])`, sortedScienceIDs(adjustedIDs))
		if err != nil {
			return profitData{}, err
		}
		for rows.Next() {
			var typeID int64
			var price sql.NullFloat64
			if err := rows.Scan(&typeID, &price); err != nil {
				rows.Close()
				return profitData{}, err
			}
			switch {
			case !price.Valid:
				data.adjustedIssues[typeID] = "null adjusted price"
			case math.IsNaN(price.Float64) || math.IsInf(price.Float64, 0):
				data.adjustedIssues[typeID] = "non-finite adjusted price"
			case price.Float64 < 0:
				data.adjustedIssues[typeID] = "negative adjusted price"
			default:
				data.adjusted[typeID] = price.Float64 // zero is a known contribution
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return profitData{}, err
		}
	}
	if len(quoteIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT type_id,best_sell FROM market_station_stats
			WHERE location_id=$1 AND region_id=$2 AND type_id=ANY($3::bigint[])`,
			profitJitaStationID, profitJitaRegionID, sortedScienceIDs(quoteIDs))
		if err != nil {
			return profitData{}, err
		}
		for rows.Next() {
			var typeID int64
			var price sql.NullFloat64
			if err := rows.Scan(&typeID, &price); err != nil {
				rows.Close()
				return profitData{}, err
			}
			if price.Valid && profitFinite(price.Float64) && price.Float64 > 0 {
				data.quotes[typeID] = price.Float64
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return profitData{}, err
		}
	}
	if len(nameIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT type_id,name FROM sde_types
			WHERE type_id=ANY($1::bigint[])`, sortedScienceIDs(nameIDs))
		if err != nil {
			return profitData{}, err
		}
		for rows.Next() {
			var typeID int64
			var name string
			if err := rows.Scan(&typeID, &name); err != nil {
				rows.Close()
				return profitData{}, err
			}
			data.names[typeID] = name
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return profitData{}, err
		}
	}
	return data, nil
}

const (
	profitJitaStationID = int64(60003760)
	profitJitaRegionID  = int64(10000002)
)
