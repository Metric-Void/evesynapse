package pipelines

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const (
	scienceJitaStationID = int64(60003760)
	scienceJitaRegionID  = int64(10000002)
)

const scienceUnavailable = "Unavailable"

// scienceView is the read model for the Plan/Breakdown science sections and
// the Purchase view. Estimates are displayed distinctly from the actionable
// gross buy list; nothing here edits intent, progress or stock.
type scienceView struct {
	T2, T3        []scienceRow
	Purchases     []purchaseRow
	PurchaseTotal string
	QuoteAsOf     string
	Incomplete    bool

	// Purchase is the Step 10 per-type purchase view. It is filled from the
	// live queue projection after locations are resolved; the quote and volume
	// maps below are loaded with the science rows so no extra price fetch or
	// ESI call is needed at render time.
	Purchase purchaseView
	pricing  *materialPricing
	quotes   map[int64]scienceQuote
	volumes  map[int64]float64
	// unresolved records missing invention data on a science requirement. A
	// warning means an estimate (and therefore a purchase total) is not whole.
	unresolved bool
}

// scienceRow is one blueprint's estimate, with its consumables broken out for
// direct inspection. ProbabilityPercent, BaseProbabilityPercent and the
// decryptor deltas are view conveniences derived from stored reference data.
type scienceRow struct {
	pipeline.ScienceRequirement
	Name                   string
	OriginName             string
	DecryptorName          string
	ProbabilityPercent     string
	BaseProbabilityPercent string
	MaterialDelta          int64
	TimeDelta              int64
	RunsDelta              int64
	BaseRuns               int64
	ExpectedCost           string
	AttemptCost            string
	SuggestedCost          string
	PerSuccessCost         string
	Inputs                 []purchaseRow
}

// purchaseRow is one aggregated gross buy line. PerAttempt, ScienceQuantity
// and Expected are populated only for consumables contributed by invention or
// copying; Quantity is the whole gross purchase amount from Buy edges.
type purchaseRow struct {
	TypeID          int64
	Quantity        int64
	PerAttempt      int64
	ScienceQuantity int64
	Name            string
	UnitPrice       string
	TotalPrice      string
	Expected        float64
}

type scienceQuote struct {
	price   float64
	updated time.Time
}

type scienceDecryptorDelta struct {
	material int64
	time     int64
	runs     int64
}

func scienceISK(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return scienceUnavailable
	}
	return esi.FormatISK(value) + " ISK"
}

// sciencePercent renders a 0..1 probability with at most two fractional
// digits, trimming trailing zeroes: 0.30 -> "30%", 0.36 -> "36%".
func sciencePercent(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return scienceUnavailable
	}
	pct := math.Round(value*100*100) / 100
	if pct == 0 {
		pct = 0 // avoid "-0%"
	}
	return strconv.FormatFloat(pct, 'f', -1, 64) + "%"
}

func scienceAgeText(now, at time.Time) string {
	d := now.Sub(at)
	switch {
	case d < 90*time.Second:
		return "just now"
	case d < time.Hour:
		if minutes := int(d.Minutes()); minutes == 1 {
			return "1 minute ago"
		} else {
			return fmt.Sprintf("%d minutes ago", minutes)
		}
	case d < 48*time.Hour:
		if hours := int(d.Hours()); hours == 1 {
			return "1 hour ago"
		} else {
			return fmt.Sprintf("%d hours ago", hours)
		}
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}

func scienceQuoteAsOf(oldest time.Time, now time.Time) string {
	if oldest.IsZero() {
		return ""
	}
	return oldest.UTC().Format("2006-01-02 15:04 UTC") +
		" · Jita IV-4 best sell · " + scienceAgeText(now, oldest)
}

func sortedScienceIDs(set map[int64]bool) []int64 {
	ids := make([]int64, 0, len(set))
	for id := range set {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func loadScienceQuotes(ctx context.Context, tx pgx.Tx, typeIDs []int64, buys map[int64]scienceQuote) (map[int64]scienceQuote, error) {
	out := make(map[int64]scienceQuote, len(typeIDs))
	if len(typeIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT type_id,COALESCE(best_sell,0),COALESCE(best_buy,0),updated_at
		FROM market_station_stats
		WHERE location_id=$1 AND region_id=$2
		  AND type_id=ANY($3::bigint[]) AND (best_sell>0 OR best_buy>0)
		ORDER BY type_id`, scienceJitaStationID, scienceJitaRegionID, typeIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var typeID int64
		var price, buy float64
		var updated time.Time
		if err := rows.Scan(&typeID, &price, &buy, &updated); err != nil {
			return nil, err
		}
		if buys != nil && buy > 0 && profitFinite(buy) {
			buys[typeID] = scienceQuote{price: buy, updated: updated}
		}
		if price > 0 && profitFinite(price) {
			out[typeID] = scienceQuote{price: price, updated: updated}
		}
	}
	return out, rows.Err()
}

// loadScienceTypeInfo keeps the type-name lookup and stored unit volumes in
// one query so the Purchase view's volume never needs an extra read.
func loadScienceTypeInfo(ctx context.Context, q recipeQuerier, ids []int64) (map[int64]string, map[int64]float64, error) {
	names := make(map[int64]string, len(ids))
	volumes := make(map[int64]float64, len(ids))
	if len(ids) == 0 {
		return names, volumes, nil
	}
	rows, err := q.Query(ctx, `SELECT t.type_id,t.name,p.type_id IS NOT NULL,COALESCE(p.volume,0)
		FROM sde_types t LEFT JOIN sde_type_physics p ON p.type_id=t.type_id
		WHERE t.type_id=ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var typeID int64
		var name string
		var known bool
		var volume float64
		if err := rows.Scan(&typeID, &name, &known, &volume); err != nil {
			return nil, nil, err
		}
		names[typeID] = name
		if known && volume >= 0 && !math.IsNaN(volume) && !math.IsInf(volume, 0) {
			volumes[typeID] = volume
		}
	}
	return names, volumes, rows.Err()
}

func scienceDogmaDelta(value *float64) int64 {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return 0
	}
	return int64(math.Round(*value))
}

func loadScienceDecryptorDeltas(ctx context.Context, tx pgx.Tx, typeIDs []int64) (map[int64]scienceDecryptorDelta, error) {
	out := make(map[int64]scienceDecryptorDelta, len(typeIDs))
	if len(typeIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT t.type_id,
		max(a.value) FILTER (WHERE a.attribute_id=1113),
		max(a.value) FILTER (WHERE a.attribute_id=1114),
		max(a.value) FILTER (WHERE a.attribute_id=1124)
		FROM sde_types t
		LEFT JOIN sde_type_attributes a ON a.type_id=t.type_id
		WHERE t.type_id=ANY($1::bigint[])
		GROUP BY t.type_id ORDER BY t.type_id`, typeIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var typeID int64
		var material, timeDelta, runs *float64
		if err := rows.Scan(&typeID, &material, &timeDelta, &runs); err != nil {
			return nil, err
		}
		out[typeID] = scienceDecryptorDelta{
			material: scienceDogmaDelta(material),
			time:     scienceDogmaDelta(timeDelta),
			runs:     scienceDogmaDelta(runs),
		}
	}
	return out, rows.Err()
}

// isSourceBlueprintCopy identifies the source blueprint item represented by
// SourceRuns/CopySeconds rather than a market purchase.
func isSourceBlueprintCopy(req pipeline.ScienceRequirement, typeID int64) bool {
	return !req.Relic && req.OriginID > 0 && typeID == req.OriginID
}

func scienceRowInputs(req pipeline.ScienceRequirement,
	names map[int64]string, quotes map[int64]scienceQuote) ([]purchaseRow, bool, bool) {
	var inputs []purchaseRow
	var missingPrice bool
	type accumulated struct {
		perAttempt int64
		quantity   int64
		expected   float64
	}
	byType := make(map[int64]accumulated, len(req.Materials))
	for _, material := range req.Materials {
		if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
			continue
		}
		if material.PerAttempt <= 0 && material.Quantity <= 0 && material.Expected <= 0 {
			continue
		}
		current := byType[material.TypeID]
		current.perAttempt += material.PerAttempt
		current.quantity += material.Quantity
		current.expected += material.Expected
		byType[material.TypeID] = current
	}
	ids := make([]int64, 0, len(byType))
	for id := range byType {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, typeID := range ids {
		material := byType[typeID]
		row := purchaseRow{
			TypeID: typeID, Name: displayName(names, typeID),
			PerAttempt: material.perAttempt, Quantity: material.quantity,
			ScienceQuantity: material.quantity, Expected: material.expected,
			UnitPrice: scienceUnavailable, TotalPrice: scienceUnavailable,
		}
		if quote, ok := quotes[typeID]; ok {
			row.UnitPrice = scienceISK(quote.price)
			row.TotalPrice = scienceISK(float64(material.quantity) * quote.price)
		} else {
			missingPrice = true
		}
		inputs = append(inputs, row)
	}
	return inputs, missingPrice, len(inputs) > 0
}

func scienceRowCosts(req pipeline.ScienceRequirement,
	inputs []purchaseRow, quotes map[int64]scienceQuote, missingPrice bool) (string, string, string, string) {
	unavailable := scienceUnavailable
	if req.Warning != "" && (len(req.Materials) == 0 || req.Attempts <= 0) {
		return unavailable, unavailable, unavailable, unavailable
	}
	if req.Mode == "existing" {
		zero := scienceISK(0)
		return zero, zero, zero, zero
	}
	if len(req.Materials) == 0 || req.Attempts <= 0 {
		return unavailable, unavailable, unavailable, unavailable
	}
	if missingPrice {
		return unavailable, unavailable, unavailable, unavailable
	}
	var attemptCost, expectedCost, suggestedCost float64
	for _, material := range req.Materials {
		if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
			continue
		}
		quote, ok := quotes[material.TypeID]
		if !ok {
			return unavailable, unavailable, unavailable, unavailable
		}
		attemptCost += float64(material.PerAttempt) * quote.price
		expectedCost += material.Expected * quote.price
		suggestedCost += float64(material.Quantity) * quote.price
	}
	if len(inputs) == 0 && attemptCost == 0 && expectedCost == 0 && suggestedCost == 0 {
		return unavailable, unavailable, unavailable, unavailable
	}
	perSuccess := unavailable
	if req.Probability > 0 && !math.IsNaN(req.Probability) && !math.IsInf(req.Probability, 0) {
		perSuccess = scienceISK(attemptCost / req.Probability)
	}
	return scienceISK(expectedCost), scienceISK(attemptCost), scienceISK(suggestedCost), perSuccess
}

func loadScienceView(ctx context.Context, tx pgx.Tx, layout pipeline.Layout) (scienceView, error) {
	return loadScienceViewForQueue(ctx, tx, layout, layout)
}

// loadScienceViewForQueue keeps science estimates on the gross layout while
// aggregating the Purchase view from the live layout's residual buy edges.
func loadScienceViewForQueue(ctx context.Context, tx pgx.Tx, layout, purchaseLayout pipeline.Layout) (scienceView, error) {
	return loadScienceViewForQueueWithInventionFactor(ctx, tx, layout, purchaseLayout, 1)
}

// loadScienceViewForQueueWithInventionFactor applies the independent
// invention facility's time multiplier to each row's inventing duration only.
// Success chance, copying time, expected attempts, materials and costs keep
// their stored values.
func loadScienceViewForQueueWithInventionFactor(ctx context.Context, tx pgx.Tx, layout, purchaseLayout pipeline.Layout, inventionTimeFactor float64) (scienceView, error) {
	return loadPricedScienceView(ctx, tx, layout, purchaseLayout, inventionTimeFactor, nil)
}

func loadPricedScienceView(ctx context.Context, tx pgx.Tx, layout, purchaseLayout pipeline.Layout, inventionTimeFactor float64, pricing *materialPricing) (scienceView, error) {
	inventionTimeFactor = planInventionTimeFactor(inventionTimeFactor)
	var view scienceView

	typeIDs := map[int64]bool{}
	quoteIDs := map[int64]bool{}
	decryptorIDs := map[int64]bool{}
	addType := func(id int64) {
		if id > 0 {
			typeIDs[id] = true
		}
	}
	addQuote := func(id int64) {
		if id > 0 {
			quoteIDs[id] = true
			typeIDs[id] = true
		}
	}
	sourceCopies := map[int64]bool{}
	for _, req := range layout.Science {
		addType(req.ProductID)
		addType(req.OriginID)
		addType(req.DecryptorID)
		if req.DecryptorID > 0 {
			decryptorIDs[req.DecryptorID] = true
		}
		if !req.Relic && req.OriginID > 0 {
			sourceCopies[req.OriginID] = true
		}
		for _, material := range req.Materials {
			if isSourceBlueprintCopy(req, material.TypeID) {
				continue
			}
			addQuote(material.TypeID)
		}
	}
	for _, edge := range purchaseLayout.Edges {
		if edge.ProducerKey != "" || edge.Quantity <= 0 || edge.ProductID <= 0 {
			continue
		}
		if sourceCopies[edge.ProductID] {
			continue
		}
		addQuote(edge.ProductID)
	}
	// Covered gross rows still show their unit price and quote age on the
	// Purchase view even when they have no residual live edge.
	for _, edge := range layout.Edges {
		if edge.ProducerKey != "" || edge.Quantity <= 0 || edge.ProductID <= 0 {
			continue
		}
		if sourceCopies[edge.ProductID] {
			continue
		}
		addQuote(edge.ProductID)
	}

	fetchQuoteIDs := quoteIDs
	var estimatedIDs []int64
	if pricing != nil {
		for normal, compressed := range pricing.settings.Compressed {
			if quoteIDs[normal] && compressed > 0 {
				addQuote(compressed)
			}
		}
		sellIDs, buyIDs, estimated := pricing.quoteNeeds(quoteIDs)
		fetchQuoteIDs = map[int64]bool{}
		for _, id := range sellIDs {
			fetchQuoteIDs[id] = true
		}
		for _, id := range buyIDs {
			fetchQuoteIDs[id] = true
		}
		estimatedIDs = estimated
	}
	names, volumes, err := loadScienceTypeInfo(ctx, tx, sortedScienceIDs(typeIDs))
	if err != nil {
		return scienceView{}, err
	}
	buys := make(map[int64]scienceQuote)
	quotes, err := loadScienceQuotes(ctx, tx, sortedScienceIDs(fetchQuoteIDs), buys)
	if err != nil {
		return scienceView{}, err
	}
	view.quotes = quotes
	view.volumes = volumes
	if pricing != nil {
		view.pricing = pricing
		pricing.names, pricing.volumes = names, volumes
		pricing.buy, pricing.sell = buys, quotes
		if len(estimatedIDs) > 0 {
			marks, _, err := loadForgeMarkQuotes(ctx, tx, estimatedIDs, time.Now().UTC())
			if err != nil {
				return scienceView{}, err
			}
			pricing.estimated = marks
		}
		// Invention consumables use expected (fractional) demand and the
		// invention facility, independently of the manufacturing location.
		quotes = make(map[int64]scienceQuote)
		for _, req := range layout.Science {
			for _, m := range req.Materials {
				if m.TypeID <= 0 || isSourceBlueprintCopy(req, m.TypeID) {
					continue
				}
				if b := pricing.unit(m.TypeID, pricing.inventionID); b.Issue == "" {
					quotes[m.TypeID] = scienceQuote{price: b.Unit, updated: b.Updated}
				}
			}
		}
	}
	deltas, err := loadScienceDecryptorDeltas(ctx, tx, sortedScienceIDs(decryptorIDs))
	if err != nil {
		return scienceView{}, err
	}

	var oldestQuote time.Time
	for _, quote := range view.quotes {
		if quote.updated.IsZero() {
			continue
		}
		if oldestQuote.IsZero() || quote.updated.Before(oldestQuote) {
			oldestQuote = quote.updated
		}
	}
	view.QuoteAsOf = scienceQuoteAsOf(oldestQuote, time.Now())
	if pricing != nil && (pricing.settings.Default.Source != "sell" || len(pricing.settings.Overrides) != 0 || len(pricing.settings.Compressed) != 0) {
		// Mixed sources have individual timestamps on the purchase rows.
		view.QuoteAsOf = ""
	}

	incomplete := false
	unresolved := false
	for _, req := range layout.Science {
		if strings.TrimSpace(req.Warning) != "" {
			unresolved = true
		}
		row := scienceRow{
			ScienceRequirement:     req,
			Name:                   displayName(names, req.ProductID),
			ProbabilityPercent:     sciencePercent(req.Probability),
			BaseProbabilityPercent: sciencePercent(req.BaseProbability),
		}
		row.ScienceRequirement.InventionSeconds = scalePlanInventionSeconds(req.InventionSeconds, inventionTimeFactor)
		if name := strings.TrimSpace(names[req.OriginID]); name != "" {
			row.OriginName = name
		}
		if name := strings.TrimSpace(names[req.DecryptorID]); name != "" {
			row.DecryptorName = name
		}
		if req.DecryptorID > 0 {
			if delta, ok := deltas[req.DecryptorID]; ok {
				row.MaterialDelta, row.TimeDelta, row.RunsDelta = delta.material, delta.time, delta.runs
			}
		}
		row.BaseRuns = req.RunsPerCopy - row.RunsDelta
		inputs, missingInputPrice, _ := scienceRowInputs(req, names, quotes)
		row.Inputs = inputs
		if missingInputPrice {
			incomplete = true
		}
		row.ExpectedCost, row.AttemptCost, row.SuggestedCost, row.PerSuccessCost =
			scienceRowCosts(req, inputs, quotes, missingInputPrice)
		if req.Relic {
			view.T3 = append(view.T3, row)
		} else {
			view.T2 = append(view.T2, row)
		}
	}

	if pricing != nil {
		// buildPurchaseView prices the projected quantities by destination.
		view.Incomplete, view.unresolved = incomplete || unresolved, unresolved
		return view, nil
	}
	// Aggregate only the selected job's residual buy edges (no producer). The
	// engine already emits science consumables as Buy edges with Science=true;
	// adding requirement materials again here would double count them.
	bought := map[int64]int64{}
	for _, edge := range purchaseLayout.Edges {
		if edge.ProducerKey != "" || edge.Quantity <= 0 || edge.ProductID <= 0 {
			continue
		}
		if sourceCopies[edge.ProductID] {
			continue
		}
		bought[edge.ProductID] += edge.Quantity
	}
	type annotation struct {
		perAttempt int64
		scienceQty int64
		expected   float64
		steps      int
	}
	annotations := map[int64]annotation{}
	for _, req := range layout.Science {
		seenInStep := map[int64]bool{}
		for _, material := range req.Materials {
			if material.TypeID <= 0 || isSourceBlueprintCopy(req, material.TypeID) {
				continue
			}
			a := annotations[material.TypeID]
			a.perAttempt += material.PerAttempt
			a.scienceQty += material.Quantity
			a.expected += material.Expected
			if !seenInStep[material.TypeID] {
				seenInStep[material.TypeID] = true
				a.steps++
			}
			annotations[material.TypeID] = a
		}
	}
	// A per-attempt quantity is only meaningful for one science step. When two
	// distinct invention steps share a consumable (for example Jaguar 2 and
	// Tengu 3 datacores), summing them would invent a nonexistent 5-per-attempt
	// activity, so leave PerAttempt unset while keeping the gross, science
	// quantity and expected totals summed.
	for typeID, a := range annotations {
		if a.steps > 1 {
			a.perAttempt = 0
			annotations[typeID] = a
		}
	}

	purchaseIDs := make([]int64, 0, len(bought))
	for id := range bought {
		purchaseIDs = append(purchaseIDs, id)
	}
	sort.Slice(purchaseIDs, func(i, j int) bool { return purchaseIDs[i] < purchaseIDs[j] })
	var total float64
	pricedCount := 0
	for _, typeID := range purchaseIDs {
		quantity := bought[typeID]
		row := purchaseRow{
			TypeID: typeID, Name: displayName(names, typeID), Quantity: quantity,
			UnitPrice: scienceUnavailable, TotalPrice: scienceUnavailable,
		}
		if a, ok := annotations[typeID]; ok {
			row.PerAttempt, row.ScienceQuantity, row.Expected = a.perAttempt, a.scienceQty, a.expected
		}
		if quote, ok := quotes[typeID]; ok && quote.price > 0 {
			row.UnitPrice = scienceISK(quote.price)
			row.TotalPrice = scienceISK(float64(quantity) * quote.price)
			total += float64(quantity) * quote.price
			pricedCount++
		} else {
			incomplete = true
		}
		view.Purchases = append(view.Purchases, row)
	}
	view.Incomplete = incomplete || unresolved
	view.unresolved = unresolved
	switch {
	case len(view.Purchases) == 0:
		if unresolved {
			view.PurchaseTotal = scienceUnavailable
		} else {
			view.PurchaseTotal = scienceISK(0)
		}
	case pricedCount == 0:
		view.PurchaseTotal = scienceUnavailable
	case pricedCount == len(view.Purchases) && !unresolved:
		view.PurchaseTotal = scienceISK(total)
	default:
		view.PurchaseTotal = "Partial: " + scienceISK(total)
	}
	return view, nil
}
