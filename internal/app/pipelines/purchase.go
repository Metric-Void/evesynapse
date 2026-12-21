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

// purchaseItemView is one bought type, including gross rows fully covered by
// stock or incoming production. MarketNet is the copyable whole market
// quantity; ScienceNet is the estimate portion kept out of EVE multibuy.
type purchaseItemView struct {
	TypeID                             int64
	Name, SearchText                   string
	GrossNoStock                       int64
	LiveRequested                      int64
	OnHand, Incoming, Net              int64
	MarketNet, ScienceNet              int64
	Covered, EstimateOnly, HasEstimate bool
	NonMarket, Reduced                 bool
	UnitPrice, TotalPrice, Volume      string
	CostShare, QuoteAge, QuoteTitle    string
	UnitPriceSort, TotalPriceSort      string
	VolumeSort, CostShareSort          string
	QuoteAgeSort                       string
	PerAttempt                         int64
	Expected                           float64
	PerAttemptText, ExpectedText       string
	Reductions                         []purchaseReasonView
	Consumers                          []purchaseConsumerView
}

// purchaseView is the Step 10 Purchase read model: one row per bought type
// from the live queue projection (science consumables included), with gross
// no-stock demand, applied stock/incoming, residual net purchase, cost,
// share, volume, quote age, consumer drill-down, reduction reasons and a
// market-only multibuy export.
type purchaseView struct {
	Rows             []purchaseItemView
	Total            string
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
			siteID := purchaseEdgeDestination(edge, steps)
			locationID := int64(0)
			if step, ok := steps[edge.ConsumerKey]; ok && siteID == step.Site.ID {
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
			key := purchaseDemandKey{
				consumerKey: consumer.ConsumerKey,
				destination: consumer.DestinationSiteID,
				science:     consumer.Science,
			}
			entry := accumDemand(typeID, key, consumer.DestinationSiteID, consumer.DestinationLocationID)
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

	rows := make([]purchaseItemView, 0, len(sortedTypes))
	type rowPricing struct {
		price   float64
		known   bool
		rowCost float64
	}
	pricing := make([]rowPricing, 0, len(sortedTypes))
	var pricedTotal float64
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
		// The arithmetic must close: gross minus net equals every reason.
		var reasonTotal int64
		for _, reason := range reductions {
			reasonTotal += reason.Quantity
		}
		if remaining := grossQuantity - net - reasonTotal; remaining > 0 {
			reductions = append(reductions, purchaseReasonView{Label: "Other demand reduced", Quantity: remaining})
		}
		row := purchaseItemView{
			TypeID: typeID, Name: displayName(names, typeID),
			GrossNoStock: grossQuantity, LiveRequested: liveRequested,
			OnHand: onHand, Incoming: incoming, Net: net,
			MarketNet: marketNet, ScienceNet: scienceNet,
			Covered:      grossQuantity > 0 && net == 0,
			HasEstimate:  scienceNet > 0,
			EstimateOnly: net > 0 && scienceNet > 0 && marketNet == 0,
			Reduced:      grossQuantity > net,
			Reductions:   reductions, Consumers: consumers,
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
		// Search covers the item plus its consumer/destination drill-down.
		parts := []string{row.Name}
		for _, consumer := range consumers {
			parts = append(parts, consumer.Consumer, consumer.Destination)
		}
		row.SearchText = strings.Join(parts, " ")
		unit, age, title, price, known, ageSort := purchaseQuoteFields(typeID, science.quotes, now)
		row.UnitPrice = unit
		row.QuoteAge = age
		row.QuoteTitle = title
		row.QuoteAgeSort = ageSort
		if known {
			row.UnitPriceSort = purchaseSortNumber(price)
		}
		if volume, ok := science.volumes[typeID]; ok {
			row.Volume = purchaseVolumeText(volume, net)
			if total, valid := purchaseVolumeTotal(volume, net); valid {
				row.VolumeSort = purchaseSortNumber(total)
			}
		} else {
			row.Volume = "—"
		}
		rows = append(rows, row)
		priceRow := rowPricing{price: price, known: known}
		if net > 0 {
			netCount++
			if known {
				priceRow.rowCost = float64(net) * price
				pricedTotal += priceRow.rowCost
				pricedCount++
			}
		}
		pricing = append(pricing, priceRow)
	}

	unresolved := purchaseScienceUnresolved(science)
	view.Incomplete = unresolved
	switch {
	case netCount == 0:
		if unresolved {
			view.Total = scienceUnavailable
			view.Incomplete = true
		} else {
			view.Total = scienceISK(0)
		}
	case pricedCount == 0:
		view.Total = scienceUnavailable
		view.Incomplete = true
	case pricedCount == netCount && !unresolved:
		view.Total = scienceISK(pricedTotal)
	default:
		view.Total = "Partial: " + scienceISK(pricedTotal)
		view.Incomplete = true
	}
	for i := range rows {
		row := &rows[i]
		if row.Net <= 0 {
			row.TotalPrice = scienceISK(0)
			row.CostShare = "0.0%"
			row.TotalPriceSort = "0"
			row.CostShareSort = "0"
			continue
		}
		if pricing[i].known {
			row.TotalPrice = scienceISK(pricing[i].rowCost)
			row.TotalPriceSort = purchaseSortNumber(pricing[i].rowCost)
			if pricedTotal > 0 {
				share := 100 * pricing[i].rowCost / pricedTotal
				row.CostShare = fmt.Sprintf("%.1f%%", share)
				row.CostShareSort = purchaseSortNumber(share)
			} else {
				row.CostShare = "—"
			}
		} else {
			row.TotalPrice = scienceUnavailable
			row.CostShare = "—"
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
		if row.MarketNet > 0 && !row.NonMarket && strings.TrimSpace(row.Name) != "" && !strings.HasPrefix(row.Name, "Type #") {
			multibuy.WriteLine(&copyText, row.Name, row.MarketNet)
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
