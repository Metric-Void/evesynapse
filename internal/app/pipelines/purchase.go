package pipelines

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/multibuy"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

// purchaseReasonView is one reduction between the no-stock gross purchase
// quantity and the residual net purchase. It is shown in the Net purchase
// tooltip and the expanded row detail.
type purchaseReasonView struct {
	Label    string
	Quantity int64
	Detail   string
}

// purchaseConsumerView is one consumer/destination demand group for a bought
// type. Gross/Live are before this job's stock and incoming are applied; the
// allocations and Net are the live projection's per-consumer slice.
type purchaseConsumerView struct {
	Consumer, Destination              string
	Gross, Live, OnHand, Incoming, Net int64
	Science                            bool
}

// purchaseNonMarketView is an input that is not a market purchase, such as a
// source blueprint copy consumed by invention. It stays visible but never
// enters the copied multibuy list.
type purchaseNonMarketView struct {
	TypeID   int64
	Name     string
	Quantity int64
	Reason   string
}

// purchaseBreakdownView is one destination's priced slice of a bought type.
// Required is the original demand unit quantity (normal gas for compressed
// gas); Quantity, TypeID, Name, Unit and Total are the purchasable form
// returned by material pricing after per-destination batch rounding.
type purchaseBreakdownView struct {
	SiteID                             int64
	Destination                        string
	Required, RequiredMarket           int64
	RequiredScience                    int64
	TypeID                             int64
	Name                               string
	Quantity                           int64
	Unit, Total                        float64
	BaseUnitPrice, CourierUnitPrice    string
	CustomsUnitPrice                   string
	CourierIncluded                    bool
	UnitPrice, TotalPrice, Volume      string
	UnitPriceSort, TotalPriceSort      string
	VolumeSort, QuantitySort           string
	Source, Issue                      string
	QuoteAge, QuoteTitle, QuoteAgeSort string
}

// purchaseItemView is one bought type, including gross rows fully covered by
// stock or incoming production. MarketNet is the copyable whole market
// quantity; ScienceNet is the estimate portion kept out of EVE multibuy.
// GrossNoStock, OnHand, Incoming, Net and RequiredQuantity stay in original
// demand units. PurchasableTypeID/Name/Quantity describe what is actually
// bought after any gas conversion and batch rounding.
type purchaseItemView struct {
	TypeID                             int64
	Name, SearchText                   string
	GrossNoStock                       int64
	LiveRequested                      int64
	OnHand, Incoming, Net              int64
	RequiredQuantity                   int64
	PurchasableTypeID                  int64
	PurchasableName                    string
	PurchasableQuantity                int64
	Converted                          bool
	GrossPurchasableTypeID             int64
	GrossPurchasableName               string
	GrossPurchasableQuantity           int64
	GrossConverted                     bool
	MarketNet, ScienceNet              int64
	ExportTypeID                       int64
	ExportName                         string
	ExportQuantity                     int64
	Covered, EstimateOnly, HasEstimate bool
	NonMarket, Reduced                 bool
	UnitPrice, TotalPrice, Volume      string
	RemainingPrice, RemainingPriceSort string
	CostShare, QuoteAge, QuoteTitle    string
	PriceSource, PriceIssue            string
	UnitPriceSort, TotalPriceSort      string
	VolumeSort, CostShareSort          string
	QuoteAgeSort                       string
	PerAttempt                         int64
	Expected                           float64
	PerAttemptText, ExpectedText       string
	Reductions                         []purchaseReasonView
	Consumers                          []purchaseConsumerView
	Breakdown                          []purchaseBreakdownView
	GrossBreakdown                     []purchaseBreakdownView
}

// purchaseView is the Step 10 Purchase read model: one row per bought type
// from the live queue projection (science consumables included), with gross
// no-stock demand, applied stock/incoming, residual net purchase, cost,
// share, volume, quote age, consumer drill-down, reduction reasons and a
// market-only multibuy export.
type purchaseView struct {
	Rows             []purchaseItemView
	Total            string
	RemainingTotal   string
	Incomplete       bool
	LiveKnown        bool
	LiveNote         string
	CopyText         string
	CopyCount        int
	CopyReady        bool
	CopyTitle        string
	CopyNote         string
	ExcludedEstimate int64
	NonMarket        []purchaseNonMarketView
}

type purchaseDemandKey struct {
	consumerKey string
	destination int64
	science     bool
}

type purchaseDemandAccum struct {
	key          purchaseDemandKey
	siteID       int64
	locationID   int64
	gross        int64
	liveEdges    int64
	boughtLive   int64
	onHand       int64
	incoming     int64
	net          int64
	hasBoughtRow bool
}

// purchaseSiteAccum groups one purchasable destination before pricing so
// batch rounding happens once per type, site and plan.
type purchaseSiteAccum struct {
	siteID       int64
	locationID   int64
	destination  string
	gross        int64
	grossMarket  int64
	grossScience int64
	live         int64
	net          int64
	market       int64
	science      int64
}

func (d *purchaseDemandAccum) live() int64 {
	if d.hasBoughtRow {
		return d.boughtLive
	}
	return d.liveEdges
}

func (d *purchaseDemandAccum) netQuantity() int64 {
	if d.hasBoughtRow || d.net > 0 {
		return d.net
	}
	return d.live()
}

func purchaseSourceCopyIDs(layouts ...pipeline.Layout) map[int64]bool {
	out := map[int64]bool{}
	for _, layout := range layouts {
		for _, req := range layout.Science {
			if !req.Relic && req.OriginID > 0 {
				out[req.OriginID] = true
			}
		}
	}
	return out
}

func purchaseStepsMap(layouts ...pipeline.Layout) map[string]pipeline.Step {
	out := map[string]pipeline.Step{}
	for _, layout := range layouts {
		for _, step := range layout.Steps {
			if _, exists := out[step.Key]; !exists {
				out[step.Key] = step
			}
		}
	}
	return out
}

func purchaseConsumerName(key string, steps map[string]pipeline.Step, names map[int64]string) string {
	if step, ok := steps[key]; ok {
		if step.Unrefined != nil && step.Unrefined.Pair.RawProductID > 0 {
			if name := strings.TrimSpace(names[step.Unrefined.Pair.RawProductID]); name != "" {
				return name
			}
		}
		if step.ProductID > 0 {
			return displayName(names, step.ProductID)
		}
	}
	return "Unknown consumer"
}

func purchaseDestinationName(consumerKey string, siteID, locationID int64,
	steps map[string]pipeline.Step, locations map[int64]string) string {
	if siteID == planetaryPricingSiteID {
		return "Planetary industry"
	}
	if step, ok := steps[consumerKey]; ok && step.Kind == "planetary" && siteID == step.Site.ID {
		return "Planetary industry"
	}
	if step, ok := steps[consumerKey]; ok {
		if siteID == 0 || siteID == step.Site.ID {
			if name := strings.TrimSpace(step.Site.Name); name != "" {
				return name
			}
			if name := strings.TrimSpace(locations[step.Site.ID]); name != "" {
				return name
			}
		}
	}
	if siteID > 0 {
		if name := strings.TrimSpace(locations[siteID]); name != "" {
			return name
		}
	}
	if locationID > 0 {
		if label := locationLabel(locationID, locations); label != "location unknown" && !strings.HasPrefix(label, "Location #") {
			return label
		}
	}
	return "location unknown"
}

func purchaseEdgeDestination(edge pipeline.Edge, steps map[string]pipeline.Step) int64 {
	if edge.DestinationID > 0 {
		return edge.DestinationID
	}
	if step, ok := steps[edge.ConsumerKey]; ok {
		return step.Site.ID
	}
	return 0
}

func purchaseVolumeTotal(unit float64, quantity int64) (float64, bool) {
	if quantity <= 0 {
		return 0, true
	}
	total := unit * float64(quantity)
	if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
		return 0, false
	}
	return total, true
}

func purchaseVolumeText(unit float64, quantity int64) string {
	total, ok := purchaseVolumeTotal(unit, quantity)
	if !ok {
		return "—"
	}
	if total == 0 {
		return "0 m³"
	}
	switch {
	case total >= 100:
		return esi.FormatInt(int64(math.Round(total))) + " m³"
	case total >= 1:
		return fmt.Sprintf("%s m³", strconv.FormatFloat(math.Round(total*100)/100, 'f', -1, 64))
	default:
		return fmt.Sprintf("%s m³", strconv.FormatFloat(math.Round(total*10000)/10000, 'f', -1, 64))
	}
}

func purchaseSortNumber(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	if math.Abs(value) < 1e9 {
		value = math.Round(value*1e6) / 1e6
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func purchaseTypeName(pricing *materialPricing, names map[int64]string, typeID int64) string {
	if pricing != nil {
		if name := strings.TrimSpace(pricing.names[typeID]); name != "" {
			return name
		}
	}
	return displayName(names, typeID)
}

func purchaseTypeVolume(pricing *materialPricing, science scienceView, typeID int64) (float64, bool) {
	if pricing != nil {
		if volume, ok := pricing.volumes[typeID]; ok {
			return volume, true
		}
	}
	if volume, ok := science.volumes[typeID]; ok {
		return volume, true
	}
	return 0, false
}

func purchasePriceTitle(source string, updated time.Time) string {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "Configured material price"
	}
	if updated.IsZero() {
		return source
	}
	return source + " · " + updated.UTC().Format("2006-01-02 15:04 UTC")
}

func purchaseAddFinite(a, b float64) (float64, bool) {
	if math.IsNaN(a) || math.IsInf(a, 0) || math.IsNaN(b) || math.IsInf(b, 0) || b < 0 {
		return a, false
	}
	sum := a + b
	if math.IsNaN(sum) || math.IsInf(sum, 0) || sum < 0 {
		return a, false
	}
	return sum, true
}

func purchaseAddInt64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return a, false
	}
	if b < 0 && a < math.MinInt64-b {
		return a, false
	}
	return a + b, true
}

func purchaseUniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func purchaseQuoteFields(typeID int64, quotes map[int64]scienceQuote, now time.Time) (unit, age, title string, price float64, known bool, ageSort string) {
	quote, ok := quotes[typeID]
	if !ok || quote.price <= 0 || math.IsNaN(quote.price) || math.IsInf(quote.price, 0) {
		return scienceUnavailable, "—", "No stored Jita IV-4 best sell quote", 0, false, ""
	}
	unit = scienceISK(quote.price)
	if quote.updated.IsZero() {
		age = "—"
		title = "Jita IV-4 best sell · quote time unavailable"
	} else {
		age = scienceAgeText(now, quote.updated)
		title = "Jita IV-4 best sell · " + quote.updated.UTC().Format("2006-01-02 15:04 UTC")
		seconds := now.Sub(quote.updated).Seconds()
		if seconds < 0 {
			seconds = 0
		}
		ageSort = purchaseSortNumber(seconds)
	}
	return unit, age, title, quote.price, true, ageSort
}

func purchaseNonMarketInputs(layout pipeline.Layout, names map[int64]string) []purchaseNonMarketView {
	counts := map[int64]int64{}
	for _, req := range layout.Science {
		if req.Relic || req.OriginID <= 0 || req.SourceRuns <= 0 {
			continue
		}
		counts[req.OriginID] += req.SourceRuns
	}
	ids := make([]int64, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]purchaseNonMarketView, 0, len(ids))
	for _, id := range ids {
		out = append(out, purchaseNonMarketView{
			TypeID: id, Name: displayName(names, id), Quantity: counts[id],
			Reason: "source blueprint copies",
		})
	}
	return out
}

func purchaseScienceUnresolved(science scienceView) bool {
	if science.unresolved {
		return true
	}
	for _, row := range science.T2 {
		if strings.TrimSpace(row.Warning) != "" {
			return true
		}
	}
	for _, row := range science.T3 {
		if strings.TrimSpace(row.Warning) != "" {
			return true
		}
	}
	return false
}

type purchaseScienceAnnotation struct {
	perAttempt int64
	expected   float64
	steps      int
}

func purchaseScienceAnnotations(layout pipeline.Layout) map[int64]purchaseScienceAnnotation {
	out := map[int64]purchaseScienceAnnotation{}
	for _, req := range layout.Science {
		seen := map[int64]bool{}
		for _, material := range req.Materials {
			if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
				continue
			}
			if material.PerAttempt <= 0 && material.Quantity <= 0 && material.Expected <= 0 {
				continue
			}
			a := out[material.TypeID]
			a.perAttempt += material.PerAttempt
			a.expected += material.Expected
			if !seen[material.TypeID] {
				seen[material.TypeID] = true
				a.steps++
			}
			out[material.TypeID] = a
		}
	}
	for id, a := range out {
		if a.steps > 1 {
			a.perAttempt = 0
			out[id] = a
		}
	}
	return out
}

// purchaseRowPricing is the per-row result of pricing each destination once
// with the material pricing engine. Breakdown keeps each destination slice.
type purchaseRowPricing struct {
	Breakdown           []purchaseBreakdownView
	Converted           bool
	PurchasableTypeID   int64
	PurchasableName     string
	PurchasableQuantity int64
	TotalCost           float64
	Sources, Issues     []string
	OldestUpdated       time.Time
	FirstKnownUnit      float64
	HasKnownUnit        bool
	Unpriced            bool
	QuantityOverflow    bool
	CostOverflow        bool
}

// pricePurchaseSites groups by site before calling batch, once per site, so
// ceil conversion and rounding happen per destination. It guards quantity and
// cost sums against overflow and keeps unavailable reasons explicit.
func pricePurchaseSites(pricing *materialPricing, science scienceView, names map[int64]string,
	now time.Time, typeID, rowTotal int64, siteIDs []int64,
	siteAccums map[int64]*purchaseSiteAccum, gross bool) purchaseRowPricing {
	var out purchaseRowPricing
	for _, siteID := range siteIDs {
		site := siteAccums[siteID]
		required, requiredMarket, requiredScience := site.net, site.market, site.science
		if gross {
			required, requiredMarket, requiredScience = site.gross, site.grossMarket, site.grossScience
		}
		batch := pricing.batch(typeID, site.siteID, required)
		if batch.TypeID <= 0 {
			batch.TypeID = typeID
		}
		if batch.Quantity < 0 {
			batch.Quantity = 0
		}
		issue := strings.TrimSpace(batch.Issue)
		if issue == "" && (math.IsNaN(batch.Unit) || math.IsInf(batch.Unit, 0) || batch.Unit < 0 ||
			math.IsNaN(batch.Total) || math.IsInf(batch.Total, 0) || batch.Total < 0) {
			issue = "Material price is unavailable"
		}
		bd := purchaseBreakdownView{
			SiteID: site.siteID, Destination: site.destination,
			Required: required, RequiredMarket: requiredMarket, RequiredScience: requiredScience,
			TypeID: batch.TypeID, Name: purchaseTypeName(pricing, names, batch.TypeID),
			Quantity: batch.Quantity, Unit: batch.Unit, Total: batch.Total,
			Source: strings.TrimSpace(batch.Source), Issue: issue,
			QuantitySort: purchaseSortNumber(float64(batch.Quantity)),
		}
		if bd.Destination == "" {
			bd.Destination = "location unknown"
		}
		if issue != "" {
			bd.UnitPrice = scienceUnavailable
			bd.TotalPrice = scienceUnavailable
			bd.QuoteAge = "—"
			bd.QuoteTitle = issue
		} else {
			bd.UnitPrice = scienceISK(batch.Unit)
			bd.UnitPriceSort = purchaseSortNumber(batch.Unit)
			bd.BaseUnitPrice = scienceISK(batch.BaseUnit)
			bd.CourierUnitPrice = scienceISK(batch.CourierUnit)
			if profitFinite(batch.CustomsUnit) && batch.CustomsUnit > 0 {
				bd.CustomsUnitPrice = scienceISK(batch.CustomsUnit)
			}
			bd.CourierIncluded = batch.CourierIncluded
			bd.TotalPrice = scienceISK(batch.Total)
			bd.TotalPriceSort = purchaseSortNumber(batch.Total)
			bd.QuoteTitle = purchasePriceTitle(bd.Source, batch.Updated)
			if !batch.Updated.IsZero() {
				bd.QuoteAge = scienceAgeText(now, batch.Updated)
				seconds := now.Sub(batch.Updated).Seconds()
				if seconds < 0 {
					seconds = 0
				}
				bd.QuoteAgeSort = purchaseSortNumber(seconds)
			} else {
				bd.QuoteAge = "—"
			}
			if !out.HasKnownUnit {
				out.FirstKnownUnit = batch.Unit
				out.HasKnownUnit = true
			}
		}
		if volume, ok := purchaseTypeVolume(pricing, science, bd.TypeID); ok {
			bd.Volume = purchaseVolumeText(volume, bd.Quantity)
			if total, valid := purchaseVolumeTotal(volume, bd.Quantity); valid {
				bd.VolumeSort = purchaseSortNumber(total)
			}
		} else {
			bd.Volume = "—"
		}
		out.Breakdown = append(out.Breakdown, bd)
		if bd.TypeID != typeID || bd.Quantity != bd.Required {
			out.Converted = true
		}
		if out.PurchasableTypeID == 0 {
			out.PurchasableTypeID = bd.TypeID
		}
		if sum, ok := purchaseAddInt64(out.PurchasableQuantity, bd.Quantity); ok {
			out.PurchasableQuantity = sum
		} else {
			out.PurchasableQuantity = math.MaxInt64
			out.QuantityOverflow = true
			out.Unpriced = true
			out.Issues = append(out.Issues, "material quantity overflow")
		}
		if issue != "" {
			out.Issues = append(out.Issues, issue)
			if rowTotal <= 0 || bd.Required > 0 {
				out.Unpriced = true
			}
			if bd.Source != "" {
				out.Sources = append(out.Sources, bd.Source)
			}
			continue
		}
		if rowTotal > 0 && bd.Required == 0 {
			continue
		}
		if sum, ok := purchaseAddFinite(out.TotalCost, bd.Total); ok {
			out.TotalCost = sum
		} else {
			out.CostOverflow = true
			out.Unpriced = true
			out.Issues = append(out.Issues, "material cost overflow")
		}
		if bd.Source != "" {
			out.Sources = append(out.Sources, bd.Source)
		}
		if !batch.Updated.IsZero() && (out.OldestUpdated.IsZero() || batch.Updated.Before(out.OldestUpdated)) {
			out.OldestUpdated = batch.Updated
		}
	}
	if out.PurchasableTypeID == 0 {
		out.PurchasableTypeID = typeID
	}
	out.PurchasableName = purchaseTypeName(pricing, names, out.PurchasableTypeID)
	if out.PurchasableName == "" || (out.PurchasableTypeID == typeID && strings.HasPrefix(out.PurchasableName, "Type #")) {
		out.PurchasableName = purchaseTypeName(pricing, names, typeID)
	}
	return out
}

type purchaseExport struct {
	TypeID   int64
	Name     string
	Quantity int64
}

// purchaseExportForRow uses the purchasable type and quantity. Missing quotes
// on a valid quantity still export; an unmapped, overflowed or zero compressed
// conversion never silently falls back to exporting the normal gas quantity.
func purchaseExportForRow(pricing *materialPricing, names map[int64]string,
	typeID, marketNet, scienceNet int64, siteIDs []int64,
	siteAccums map[int64]*purchaseSiteAccum, priced purchaseRowPricing) purchaseExport {
	if marketNet <= 0 || priced.QuantityOverflow {
		return purchaseExport{}
	}
	_, gasMapped := pricing.settings.Compressed[typeID]
	if gasMapped && priced.PurchasableTypeID == typeID {
		return purchaseExport{}
	}
	if !priced.Converted {
		if gasMapped {
			return purchaseExport{}
		}
		return purchaseExport{TypeID: priced.PurchasableTypeID, Name: priced.PurchasableName, Quantity: marketNet}
	}
	if scienceNet == 0 {
		if priced.PurchasableQuantity <= 0 {
			return purchaseExport{}
		}
		return purchaseExport{
			TypeID: priced.PurchasableTypeID, Name: priced.PurchasableName,
			Quantity: priced.PurchasableQuantity,
		}
	}
	var total int64
	var marketTypeID int64
	var marketName string
	for _, siteID := range siteIDs {
		site := siteAccums[siteID]
		if site.market <= 0 {
			continue
		}
		batch := pricing.batch(typeID, site.siteID, site.market)
		if batch.TypeID <= 0 || (gasMapped && batch.TypeID == typeID) || batch.Quantity <= 0 {
			return purchaseExport{}
		}
		if marketTypeID == 0 {
			marketTypeID = batch.TypeID
			marketName = purchaseTypeName(pricing, names, batch.TypeID)
		} else if marketTypeID != batch.TypeID {
			return purchaseExport{}
		}
		sum, ok := purchaseAddInt64(total, batch.Quantity)
		if !ok {
			return purchaseExport{}
		}
		total = sum
	}
	if total <= 0 || marketTypeID == 0 {
		return purchaseExport{}
	}
	return purchaseExport{TypeID: marketTypeID, Name: marketName, Quantity: total}
}

// buildPurchaseView builds the Purchase panel from the same gross/live passes
// and live queue projection used by the Plan. It performs no DB, market or
// ESI work: quote and volume data are attached to the science view loaded for
// this job in the same transaction.
func buildPurchaseView(gross, live pipeline.Layout, projection *pipeline.JobProjection,
	names, locations map[int64]string, science scienceView) purchaseView {
	return buildPurchaseViewAt(time.Now(), gross, live, projection, names, locations, science)
}

func buildPurchaseViewAt(now time.Time, gross, live pipeline.Layout, projection *pipeline.JobProjection,
	names, locations map[int64]string, science scienceView) purchaseView {
	pricing := science.pricing
	if pricing == nil {
		// Legacy callers without a loaded pricing snapshot still use the same
		// engine and Jita sell default instead of a parallel quote code path.
		pricing = &materialPricing{
			settings: pipeline.MaterialSettings{
				Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
				Overrides:  map[int64]pipeline.MaterialRule{},
				Compressed: map[int64]int64{},
			},
			sell:    science.quotes,
			names:   names,
			volumes: science.volumes,
		}
	}
	view := purchaseView{LiveKnown: projection != nil}
	if projection == nil {
		view.LiveNote = "Live queue projection is unavailable; quantities show gross demand without stock or incoming."
	}
	sourceCopies := purchaseSourceCopyIDs(gross, live)
	scienceAnnotations := purchaseScienceAnnotations(live)
	steps := purchaseStepsMap(gross, live)
	demands := map[int64]map[purchaseDemandKey]*purchaseDemandAccum{}
	accumDemand := func(typeID int64, key purchaseDemandKey, siteID, locationID int64) *purchaseDemandAccum {
		byKey := demands[typeID]
		if byKey == nil {
			byKey = map[purchaseDemandKey]*purchaseDemandAccum{}
			demands[typeID] = byKey
		}
		entry := byKey[key]
		if entry == nil {
			entry = &purchaseDemandAccum{key: key, siteID: siteID, locationID: locationID}
			byKey[key] = entry
		}
		return entry
	}
	grossByType := map[int64]int64{}
	liveByType := map[int64]int64{}
	typeIDs := map[int64]bool{}
	addEdge := func(layout pipeline.Layout, isGross bool) {
		for _, edge := range layout.Edges {
			if edge.ProducerKey != "" || edge.Quantity <= 0 || edge.ProductID <= 0 {
				continue
			}
			if sourceCopies[edge.ProductID] {
				continue
			}
			typeIDs[edge.ProductID] = true
			if isGross {
				grossByType[edge.ProductID] += edge.Quantity
			} else {
				liveByType[edge.ProductID] += edge.Quantity
			}
			step, hasStep := steps[edge.ConsumerKey]
			siteID := purchaseEdgeDestination(edge, steps)
			siteID = materialPricingDestination(siteID, step, edge.Science)
			if edge.Science && pricing.inventionID > 0 {
				siteID = pricing.inventionID
			}
			locationID := int64(0)
			if hasStep && siteID == step.Site.ID {
				locationID = step.Site.ID
			}
			key := purchaseDemandKey{consumerKey: edge.ConsumerKey, destination: siteID, science: edge.Science}
			entry := accumDemand(edge.ProductID, key, siteID, locationID)
			if isGross {
				entry.gross += edge.Quantity
			} else {
				entry.liveEdges += edge.Quantity
			}
		}
	}
	addEdge(gross, true)
	addEdge(live, false)

	// Science and normal demand are distinct: allocateScienceConsumables
	// carries an explicit Science flag through StepDemandQuantities, so no
	// quantity/destination guessing is needed even when both use the same
	// consumer and equal quantities.
	boughtByType := map[int64]pipeline.BoughtQuantities{}
	if projection != nil {
		for _, bought := range projection.Bought {
			if bought.TypeID <= 0 {
				continue
			}
			boughtByType[bought.TypeID] = bought
			typeIDs[bought.TypeID] = true
		}
	}
	for typeID, bought := range boughtByType {
		for _, consumer := range bought.Consumers {
			destination := materialPricingDestination(consumer.DestinationSiteID,
				steps[consumer.ConsumerKey], consumer.Science)
			if consumer.Science && pricing.inventionID > 0 {
				destination = pricing.inventionID
			}
			key := purchaseDemandKey{
				consumerKey: consumer.ConsumerKey,
				destination: destination,
				science:     consumer.Science,
			}
			entry := accumDemand(typeID, key, destination, consumer.DestinationLocationID)
			entry.hasBoughtRow = true
			entry.boughtLive += consumer.Requested
			entry.onHand += consumer.AllocatedHangar
			entry.incoming += consumer.AllocatedIncoming
			entry.net += consumer.Remaining
			if entry.locationID <= 0 {
				entry.locationID = consumer.DestinationLocationID
			}
		}
	}

	sortedTypes := make([]int64, 0, len(typeIDs))
	for id := range typeIDs {
		sortedTypes = append(sortedTypes, id)
	}
	sort.Slice(sortedTypes, func(i, j int) bool { return sortedTypes[i] < sortedTypes[j] })

	type rowPricing struct {
		grossKnown bool
		grossCost  float64
		netKnown   bool
		netCost    float64
	}
	rows := make([]purchaseItemView, 0, len(sortedTypes))
	rowPrices := make([]rowPricing, 0, len(sortedTypes))
	var grossPricedTotal, remainingPricedTotal float64
	grossPricedCount, grossCount := 0, 0
	pricedCount, netCount := 0, 0
	for _, typeID := range sortedTypes {
		grossQuantity := grossByType[typeID]
		liveEdgesQuantity := liveByType[typeID]
		bought, hasBought := boughtByType[typeID]
		var liveRequested, onHand, incoming, net int64
		if hasBought {
			liveRequested = bought.Requested
			onHand = bought.AllocatedHangar
			incoming = bought.AllocatedIncoming
			net = bought.Remaining
		} else {
			// Covered gross-only rows or a nil projection have no live
			// allocation row. Their live quantity is the live layout's own
			// buy leaves (zero when a parent was fully covered).
			liveRequested = liveEdgesQuantity
			net = liveEdgesQuantity
		}
		if grossQuantity <= 0 && liveRequested <= 0 && net <= 0 {
			continue
		}
		rowName := purchaseTypeName(pricing, names, typeID)
		byKey := demands[typeID]
		keys := make([]purchaseDemandKey, 0, len(byKey))
		for key := range byKey {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].consumerKey != keys[j].consumerKey {
				return keys[i].consumerKey < keys[j].consumerKey
			}
			if keys[i].destination != keys[j].destination {
				return keys[i].destination < keys[j].destination
			}
			return !keys[i].science && keys[j].science
		})
		var marketNet, scienceNet int64
		siteAccums := map[int64]*purchaseSiteAccum{}
		consumers := make([]purchaseConsumerView, 0, len(keys))
		reductions := make([]purchaseReasonView, 0, len(keys)+2)
		if onHand > 0 {
			reductions = append(reductions, purchaseReasonView{Label: "Stock applied", Quantity: onHand})
		}
		if incoming > 0 {
			reductions = append(reductions, purchaseReasonView{Label: "Incoming applied", Quantity: incoming})
		}
		for _, key := range keys {
			entry := byKey[key]
			liveQuantity := entry.live()
			netQuantity := entry.netQuantity()
			if entry.key.science {
				scienceNet += netQuantity
			} else {
				marketNet += netQuantity
			}
			consumerName := purchaseConsumerName(key.consumerKey, steps, names)
			destination := purchaseDestinationName(key.consumerKey, entry.siteID, entry.locationID, steps, locations)
			// Science consumables are always priced at the selected invention
			// structure, including site 0 when no facility ID is selected.
			pricingSite := entry.siteID
			pricingDestination := destination
			if key.science {
				pricingSite = pricing.inventionID
				if label := strings.TrimSpace(locations[pricingSite]); label != "" {
					pricingDestination = label
				}
			}
			site := siteAccums[pricingSite]
			if site == nil {
				site = &purchaseSiteAccum{
					siteID: pricingSite, locationID: entry.locationID,
					destination: pricingDestination,
				}
				siteAccums[pricingSite] = site
			}
			site.gross += entry.gross
			site.live += liveQuantity
			site.net += netQuantity
			if key.science {
				site.grossScience += entry.gross
				site.science += netQuantity
			} else {
				site.grossMarket += entry.gross
				site.market += netQuantity
			}
			consumers = append(consumers, purchaseConsumerView{
				Consumer: consumerName, Destination: destination,
				Gross: entry.gross, Live: liveQuantity,
				OnHand: entry.onHand, Incoming: entry.incoming, Net: netQuantity,
				Science: key.science,
			})
			if drop := entry.gross - liveQuantity; drop > 0 {
				label := consumerName + " production reduced"
				if key.science {
					label = consumerName + " estimate reduced"
				} else if liveQuantity == 0 {
					label = consumerName + " production covered"
				}
				detail := destination
				if detail == "location unknown" {
					detail = ""
				}
				reductions = append(reductions, purchaseReasonView{Label: label, Quantity: drop, Detail: detail})
			}
		}
		if len(siteAccums) == 0 {
			siteAccums[0] = &purchaseSiteAccum{
				siteID: 0, destination: "location unknown",
				gross: grossQuantity, grossMarket: marketNet, grossScience: scienceNet,
				live: liveRequested, net: net, market: marketNet, science: scienceNet,
			}
		}
		siteIDs := make([]int64, 0, len(siteAccums))
		for id := range siteAccums {
			siteIDs = append(siteIDs, id)
		}
		sort.Slice(siteIDs, func(i, j int) bool { return siteIDs[i] < siteIDs[j] })

		// Gross cost includes every no-stock input, even covered ones, and
		// rounds gas independently from the stock-adjusted remaining spend.
		grossPriced := pricePurchaseSites(pricing, science, names, now, typeID,
			grossQuantity, siteIDs, siteAccums, true)
		priced := pricePurchaseSites(pricing, science, names, now, typeID,
			net, siteIDs, siteAccums, false)

		// The arithmetic must close: gross minus net equals every reason.
		var reasonTotal int64
		for _, reason := range reductions {
			reasonTotal += reason.Quantity
		}
		if remaining := grossQuantity - net - reasonTotal; remaining > 0 {
			reductions = append(reductions, purchaseReasonView{Label: "Other demand reduced", Quantity: remaining})
		}
		row := purchaseItemView{
			TypeID: typeID, Name: rowName,
			GrossNoStock: grossQuantity, LiveRequested: liveRequested,
			OnHand: onHand, Incoming: incoming, Net: net,
			RequiredQuantity:         net,
			PurchasableTypeID:        priced.PurchasableTypeID,
			PurchasableName:          priced.PurchasableName,
			PurchasableQuantity:      priced.PurchasableQuantity,
			Converted:                priced.Converted,
			GrossPurchasableTypeID:   grossPriced.PurchasableTypeID,
			GrossPurchasableName:     grossPriced.PurchasableName,
			GrossPurchasableQuantity: grossPriced.PurchasableQuantity,
			GrossConverted:           grossPriced.Converted,
			MarketNet:                marketNet, ScienceNet: scienceNet,
			Covered:      grossQuantity > 0 && net == 0,
			HasEstimate:  scienceNet > 0,
			EstimateOnly: net > 0 && scienceNet > 0 && marketNet == 0,
			Reduced:      grossQuantity > net,
			Reductions:   reductions, Consumers: consumers,
			Breakdown: priced.Breakdown, GrossBreakdown: grossPriced.Breakdown,
			PerAttemptText: "—", ExpectedText: "—",
		}
		if annotation, ok := scienceAnnotations[typeID]; ok {
			row.PerAttempt = annotation.perAttempt
			row.Expected = annotation.expected
			if annotation.perAttempt > 0 {
				row.PerAttemptText = strconv.FormatInt(annotation.perAttempt, 10)
			}
			if annotation.expected > 0 {
				row.ExpectedText = fmt.Sprintf("%.2f", annotation.expected)
			}
		}
		// Search covers the item, its purchasable name and the consumer and
		// destination drill-down.
		parts := []string{row.Name}
		if row.PurchasableName != "" && row.PurchasableName != row.Name {
			parts = append(parts, row.PurchasableName)
		}
		for _, consumer := range consumers {
			parts = append(parts, consumer.Consumer, consumer.Destination)
		}
		for _, slice := range priced.Breakdown {
			parts = append(parts, slice.Destination)
		}
		for _, slice := range grossPriced.Breakdown {
			parts = append(parts, slice.Destination)
		}
		row.SearchText = strings.Join(parts, " ")

		// Price source, quote age and title describe the delivered gross cost
		// at each destination, including configured markup and courier.
		allSources := append(append([]string{}, grossPriced.Sources...), priced.Sources...)
		allIssues := append(append([]string{}, grossPriced.Issues...), priced.Issues...)
		uniqueSources := purchaseUniqueStrings(allSources)
		uniqueIssues := purchaseUniqueStrings(allIssues)
		row.PriceIssue = strings.Join(uniqueIssues, "; ")
		if len(uniqueSources) == 1 {
			row.PriceSource = uniqueSources[0]
		} else if len(uniqueSources) > 1 {
			row.PriceSource = "Mixed sources (" + strings.Join(uniqueSources, ", ") + ")"
		}
		oldestUpdated := grossPriced.OldestUpdated
		if !priced.OldestUpdated.IsZero() && (oldestUpdated.IsZero() || priced.OldestUpdated.Before(oldestUpdated)) {
			oldestUpdated = priced.OldestUpdated
		}
		if grossPriced.Unpriced {
			row.UnitPrice = scienceUnavailable
			row.QuoteAge = "—"
			row.QuoteTitle = strings.Join(purchaseUniqueStrings(grossPriced.Issues), "; ")
			if row.QuoteTitle == "" {
				row.QuoteTitle = row.PriceIssue
			}
			if row.QuoteTitle == "" {
				row.QuoteTitle = "Material price is unavailable"
			}
		} else {
			unitAvg := grossPriced.FirstKnownUnit
			if grossQuantity > 0 && grossPriced.PurchasableQuantity > 0 {
				unitAvg = grossPriced.TotalCost / float64(grossPriced.PurchasableQuantity)
			}
			row.UnitPrice = scienceISK(unitAvg)
			row.UnitPriceSort = purchaseSortNumber(unitAvg)
			titleSource := row.PriceSource
			if titleSource == "" {
				titleSource = "Configured material price"
			}
			if !oldestUpdated.IsZero() {
				row.QuoteAge = scienceAgeText(now, oldestUpdated)
				row.QuoteTitle = titleSource + " · " + oldestUpdated.UTC().Format("2006-01-02 15:04 UTC")
				seconds := now.Sub(oldestUpdated).Seconds()
				if seconds < 0 {
					seconds = 0
				}
				row.QuoteAgeSort = purchaseSortNumber(seconds)
			} else {
				row.QuoteAge = "—"
				row.QuoteTitle = titleSource
			}
		}
		// Exports use the purchasable type and quantity; mixed rows recompute
		// the market-only batch so estimates stay out of copied multibuy.
		exported := purchaseExportForRow(pricing, names, typeID, marketNet, scienceNet, siteIDs, siteAccums, priced)
		row.ExportTypeID = exported.TypeID
		row.ExportName = exported.Name
		row.ExportQuantity = exported.Quantity

		if volume, ok := purchaseTypeVolume(pricing, science, priced.PurchasableTypeID); ok {
			row.Volume = purchaseVolumeText(volume, priced.PurchasableQuantity)
			if total, valid := purchaseVolumeTotal(volume, priced.PurchasableQuantity); valid {
				row.VolumeSort = purchaseSortNumber(total)
			}
		} else {
			row.Volume = "—"
		}
		rows = append(rows, row)
		priceRow := rowPricing{
			grossKnown: grossQuantity > 0 && !grossPriced.Unpriced,
			grossCost:  grossPriced.TotalCost,
			netKnown:   net > 0 && !priced.Unpriced,
			netCost:    priced.TotalCost,
		}
		if grossQuantity > 0 {
			grossCount++
			if !grossPriced.Unpriced {
				if sum, ok := purchaseAddFinite(grossPricedTotal, grossPriced.TotalCost); ok {
					grossPricedTotal = sum
				} else {
					grossPricedTotal = math.Inf(1)
				}
				grossPricedCount++
			}
		}
		if net > 0 {
			netCount++
			if !priced.Unpriced {
				if sum, ok := purchaseAddFinite(remainingPricedTotal, priced.TotalCost); ok {
					remainingPricedTotal = sum
				} else {
					remainingPricedTotal = math.Inf(1)
				}
				pricedCount++
			}
		}
		rowPrices = append(rowPrices, priceRow)
	}

	unresolved := purchaseScienceUnresolved(science)
	var grossIncomplete, remainingIncomplete bool
	view.Total, grossIncomplete = purchaseTotalText(grossCount, grossPricedCount, grossPricedTotal, unresolved)
	view.RemainingTotal, remainingIncomplete = purchaseTotalText(netCount, pricedCount, remainingPricedTotal, unresolved)
	view.Incomplete = grossIncomplete || remainingIncomplete
	for i := range rows {
		row := &rows[i]
		rowPrice := rowPrices[i]
		if row.GrossNoStock <= 0 {
			row.TotalPrice = scienceISK(0)
			row.CostShare = "0.0%"
			row.TotalPriceSort = "0"
			row.CostShareSort = "0"
		} else if rowPrice.grossKnown {
			row.TotalPrice = scienceISK(rowPrice.grossCost)
			row.TotalPriceSort = purchaseSortNumber(rowPrice.grossCost)
			if purchasedKnownTotal(grossPricedTotal) && grossPricedTotal > 0 {
				share := 100 * rowPrice.grossCost / grossPricedTotal
				row.CostShare = fmt.Sprintf("%.1f%%", share)
				row.CostShareSort = purchaseSortNumber(share)
			} else {
				row.CostShare = "—"
			}
		} else {
			row.TotalPrice = scienceUnavailable
			row.CostShare = "—"
		}
		switch {
		case row.Net <= 0:
			row.RemainingPrice = scienceISK(0)
			row.RemainingPriceSort = "0"
		case rowPrice.netKnown:
			row.RemainingPrice = scienceISK(rowPrice.netCost)
			row.RemainingPriceSort = purchaseSortNumber(rowPrice.netCost)
		default:
			row.RemainingPrice = scienceUnavailable
		}
	}
	view.Rows = rows
	view.NonMarket = purchaseNonMarketInputs(live, names)

	var copyText strings.Builder
	copyCount := 0
	var excludedEstimate int64
	for _, row := range rows {
		if row.ScienceNet > 0 {
			excludedEstimate += row.ScienceNet
		}
		exportName := strings.TrimSpace(row.ExportName)
		if row.ExportQuantity > 0 && !row.NonMarket && exportName != "" && !strings.HasPrefix(exportName, "Type #") {
			multibuy.WriteLine(&copyText, exportName, row.ExportQuantity)
			copyCount++
		}
	}
	view.ExcludedEstimate = excludedEstimate
	view.CopyCount = copyCount
	text := strings.TrimSuffix(copyText.String(), "\n")
	if len(text) > multibuy.MaxBytes {
		view.CopyText = ""
		view.CopyReady = false
		view.CopyTitle = "The multibuy list is too large to copy"
		view.CopyNote = "The multibuy list is too large to copy."
		return view
	}
	view.CopyText = text
	view.CopyReady = copyCount > 0 && text != ""
	if view.CopyReady {
		view.CopyTitle = "Copy the positive whole market quantities as EVE multibuy text; estimates and non-market inputs are excluded"
	} else {
		view.CopyTitle = "No positive market quantities to copy"
	}
	var notes []string
	if excludedEstimate > 0 {
		notes = append(notes, fmt.Sprintf("%d science estimate unit(s) excluded", excludedEstimate))
	}
	if len(view.NonMarket) > 0 {
		notes = append(notes, fmt.Sprintf("%d non-market input(s) excluded", len(view.NonMarket)))
	}
	if copyCount > 0 {
		if len(notes) > 0 {
			view.CopyNote = fmt.Sprintf("Copied list has %d positive market line(s); %s.", copyCount, strings.Join(notes, " and "))
		}
	} else if len(notes) > 0 {
		view.CopyNote = "Nothing to copy: " + strings.Join(notes, " and ") + "."
	}
	return view
}

func purchasedKnownTotal(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value > 0
}

func purchaseTotalText(count, pricedCount int, total float64, unresolved bool) (string, bool) {
	switch {
	case count == 0:
		if unresolved {
			return scienceUnavailable, true
		}
		return scienceISK(0), false
	case pricedCount == 0:
		return scienceUnavailable, true
	case math.IsInf(total, 0) || math.IsNaN(total):
		return scienceUnavailable, true
	case pricedCount == count && !unresolved:
		return scienceISK(total), false
	default:
		return "Partial: " + scienceISK(total), true
	}
}
