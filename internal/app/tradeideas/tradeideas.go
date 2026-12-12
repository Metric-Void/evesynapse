// Package tradeideas is the Trade Ideas module: a model's read on the
// Forge spread scanner, on its own page under Market. The worker asks
// the configured model (Gemini with a Google AI Studio MODEL_API_KEY,
// Meta's Muse Wonder with any other key, else Gemma on Cloudflare
// Workers AI) about the top scanner rows every so
// often and stores the answer; the page renders the stored answer only,
// so the model is never on the render path. One model call per refresh:
// the home module displays a smaller amount of the page's saved answer
// and never asks itself. The external model calls
// belong to this module: a build without it never makes one.
//
// Cost bounds: the prompt carries at most tradeIdeasPageCSVRows
// scanner rows, refreshes run at most every tradeIdeasRefreshAge (and
// only when the Forge sweep has data), a failing refresh backs off
// from 30 minutes (trade_ideas_attempts), the call runs beside the
// worker cycle rather than in it, the answer is truncated to
// tradeIdeasPageBodyCap, and the token travels in the Authorization
// header alone: never a URL, never a log line.
package tradeideas

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"sort"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/ideas"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/tradefees"
)

// Module is the Trade Ideas module's registration.
var Module = module.Module{
	ID:            "tradeideas",
	Title:         "Trade Ideas",
	Requires:      []string{},
	Scopes:        []module.Scope{},
	EnhanceScopes: []module.Scope{},
	Activities:    []string{"market"},
	Sitemap:       []module.SitemapEntry{{Path: "/market/ideas/", ChangeFreq: "daily", Priority: "0.6"}},
	Nav: []module.NavSection{{
		Section: "market",
		Entries: []module.NavEntry{
			{Href: "/market/ideas/", Label: "Trade Ideas", Pages: []string{"market_tradeideas.html"}, After: "/market/baskets/"},
		},
	}},
	Pages: []module.Page{
		{Template: "market_tradeideas.html", Section: "market"},
	},
	WorkerJobs: []module.WorkerJob{{Name: "trade ideas refresh", After: module.AfterMarket, Start: Start}},
	Routes: func(r chi.Router, deps module.Deps) {
		r.With(deps.AnonPages()).Get("/market/ideas/", handlePage(deps))
	},
}

// PageData is the view model of market_tradeideas.html.
type PageData struct {
	module.ShellData
	TradeIdeas *ideas.Widget
}

// Shell returns the embedded shell state for the core renderer.
func (p *PageData) Shell() *module.ShellData { return &p.ShellData }

// handlePage renders the trade ideas page (/market/ideas/): the page's
// own stored answer only, no model call, one tab per strategy.
func handlePage(deps module.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		data := PageData{ShellData: deps.PublicShell(ctx)} // public: stored market data only
		data.TradeIdeas = ideas.StoredPage(ctx, deps.DB(), deps.ModelConfig().Configured())
		deps.Render(ctx, w, http.StatusOK, "market_tradeideas.html", &data)
	}
}

// refreshBusy is set while a refresh runs beside the worker: one at a
// time.
var refreshBusy atomic.Bool

// Start runs Refresh beside the worker cycle, never inside it: the model
// call can take up to tradeIdeasTimeout, and a cycle must not wait on it.
// One refresh at a time; shutdown waits for one in flight (Background).
func Start(ctx context.Context, deps module.Deps) {
	if !deps.ModelConfig().Configured() || !refreshBusy.CompareAndSwap(false, true) {
		return
	}
	deps.Background(func() {
		defer refreshBusy.Store(false)
		Refresh(ctx, deps)
	})
}

// Refresh asks the model about the Forge scanner rows and stores the
// answer, when one is due (tradeIdeasDue). One ask only, the page's:
// the home module displays a smaller amount of the page's saved
// answer and never asks itself, so a short widget cap can never block
// the page. It reports how many answers landed. Anything failing
// (unconfigured, no sweep yet, the model down) keeps the previous
// answer; a failed ask is recorded and backs off.
func Refresh(ctx context.Context, deps module.Deps) (stored int) {
	cfg := deps.ModelConfig()
	if !cfg.Configured() {
		return 0
	}
	q := deps.DB()
	now := time.Now().UTC()
	// One model answers: Gemini for a Google AI Studio key, Muse
	// Wonder for any other key, else Gemma. An answer another model
	// gave counts as never answered, so switching models (setting,
	// swapping or clearing MODEL_API_KEY) asks the new one on the next
	// cycle instead of up to 12 hours later.
	var model string
	switch {
	case cfg.UsesGemini():
		model = geminiModelFor(cfg)
	case cfg.UsesMeta():
		model = metaAIModel
	default:
		model = tradeIdeasModel
	}
	var pageAt, attemptedAt time.Time
	failures := 0
	if row, err := q.GetTradeIdeasPage(ctx); err == nil && row.Model == model {
		pageAt = row.AsOf
	}
	if a, err := q.GetTradeIdeasAttempt(ctx); err == nil {
		attemptedAt, failures = a.AttemptedAt, int(a.Failures)
	}
	if !tradeIdeasDue(now, pageAt, attemptedAt, failures) {
		return 0
	}
	rows, ok := BuildCSVRows(ctx, deps, tradeIdeasPageCSVRows)
	if !ok {
		return 0 // nothing to ask about yet: not an attempt
	}
	csvText := RenderCSV(rows)
	prompt := tradeIdeasWrap(tradeIdeasPagePrompt, csvText)
	var body string
	var err error
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: tradeIdeasTimeout}
	}
	switch {
	case cfg.UsesGemini():
		base := cfg.GeminiAPIBase
		if base == "" {
			base = geminiAIAPIBase
		}
		body, err = callGeminiAI(ctx, client, base, cfg.MetaKey, model, prompt, tradeIdeasPageBodyCap, geminiPageMaxTokens)
	case cfg.UsesMeta():
		base := cfg.MetaAPIBase
		if base == "" {
			base = metaAIAPIBase
		}
		body, err = callMetaAI(ctx, client, base, cfg.MetaKey, model, prompt, tradeIdeasPageBodyCap, metaAIPageMaxTokens)
	default:
		body, err = callCloudflareAIWith(ctx, client, tradeIdeasAPIBase,
			cfg.CloudflareAccountID, cfg.CloudflareToken, model, prompt, tradeIdeasPageBodyCap, tradeIdeasPageMaxTokens)
	}
	if err == nil {
		raw, encErr := ideas.EncodeRows(rows)
		if encErr != nil {
			err = encErr
		} else if err = q.PutTradeIdeasPage(ctx, db.PutTradeIdeasPageParams{Body: body, Rows: sql.NullString{String: raw, Valid: true}, AsOf: now, Model: model}); err != nil {
			err = fmt.Errorf("store: %w", err)
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			logging.Errorf("trade ideas: refresh page (failure %d in a row; next try in %s): %v",
				failures+1, tradeIdeasBackoff(failures+1), err)
			noteAttempt(ctx, q, now, failures+1)
		}
		return 0
	}
	noteAttempt(ctx, q, now, 0)
	return 1
}

// noteAttempt records an ask and the run of failures it ends with (0
// after a success).
func noteAttempt(ctx context.Context, q *db.Queries, at time.Time, failures int) {
	if err := q.PutTradeIdeasAttempt(ctx, db.PutTradeIdeasAttemptParams{AttemptedAt: at, Failures: int32(failures)}); err != nil {
		logging.Errorf("trade ideas: note attempt: %v", err)
	}
}

// forgeRegionID is The Forge (Jita): the region the trade-ideas prompt
// asks about. It matches the scanner's default region.
const forgeRegionID = markethistory.ForgeRegionID

// BuildCSV renders the Forge scanner's top rows as the CSV the model
// reads, capped to limit rows. Each row leads with its 1-based "#"
// number, the reference the model's answer names; the rest of the
// CSV is byte-identical to what it has always been.
func BuildCSV(ctx context.Context, deps module.Deps, limit int) (string, bool) {
	rows, ok := BuildCSVRows(ctx, deps, limit)
	if !ok {
		return "", false
	}
	return RenderCSV(rows), true
}

// otherTradeHubs are the major regional hubs outside The Forge checked
// for inter-hub arbitrage spreads from Jita.
var otherTradeHubs = []struct {
	regionID int64
	name     string
}{
	{markethistory.DomainRegionID, "Amarr"},
	{markethistory.SinqLaisonRegionID, "Dodixie"},
	{markethistory.HeimatarRegionID, "Rens"},
	{markethistory.MetropolisRegionID, "Hek"},
}

// RenderCSV renders row values as the CSV text the model reads: the
// header and one line per row, the leading "#" column the model's
// "(#n)" references name.
func RenderCSV(rows []ideas.Row) string {
	var buf bytes.Buffer
	out := csv.NewWriter(&buf)
	_ = out.Write([]string{
		"#", "Item", "Station", "Best buy price", "Best sell price",
		"Spread %", "Sold per day", "Estimated daily profit",
		"Daily ISK turnover", "Orders (B/S)", "Order heat (12h)",
		"Sell supply days", "Volume 7d vs 30d", "Volatility 30d", "Best hub arb",
		"Estimated value", "Estimated value 7d", "True value", "Contract vs sell",
		"VWAP 7d vs 30d", "Estimated value vs VWAP 7d", "Trend vs value",
	})
	for _, r := range rows {
		_ = out.Write([]string{
			fmt.Sprintf("%d", r.N), r.Item, r.Station, r.Buy, r.Sell,
			r.Spread, r.Sold, r.Profit,
			r.Turnover, r.Orders, r.Heat,
			r.SupplyDays, r.VolSurge, r.Volatility, r.HubArb,
			r.Value, r.Value7, r.True, r.ContractGap,
			r.Trend, r.VsValue, r.Signal,
		})
	}
	out.Flush()
	return buf.String()
}

type ideaCandidate struct {
	s              db.ListScannerOpportunitiesRow
	spreadPct      float64
	netProfit      float64
	enrich         db.ListTradeIdeasEnrichmentRow
	hasEnrich      bool
	supplyDays     float64
	volSurge       float64
	contractGapPct float64
	hubArbLabel    string
	hubArbPct      float64
	hubArbScore    float64
	signal         string
	trendPct       float64
	vsValuePct     float64
	hasTrend       bool
}

// BuildCSVRows reads a diversified set of Forge market opportunities
// as the values the CSV carries and the answer later stores, capped to
// limit rows. It combines high-turnover scanner leaders with
// high-margin / thin-book candidates, enriches every row with station
// competition, undercut heat, turnover, volume acceleration,
// volatility, contract true value, inter-hub arbitrage, and value
// trends, and selects a balanced pool across all six trade strategies.
func BuildCSVRows(ctx context.Context, deps module.Deps, limit int) ([]ideas.Row, bool) {
	q := deps.DB()
	stamp, err := q.GetMarketStationStatsStamp(ctx, forgeRegionID)
	if err != nil || stamp.RowCount == 0 {
		if err != nil {
			logging.Errorf("trade ideas: station stats stamp for region %d: %v", forgeRegionID, err)
		}
		return nil, false
	}
	minSpread, rowLimit := deps.SpreadDefaults()
	capN := limit
	if capN <= 0 || capN > tradeIdeasPageCSVRows {
		capN = tradeIdeasPageCSVRows
	}
	minIsk := float64(markethistory.DefaultMinISK(forgeRegionID))
	primaryCap := int64(max(capN*2, rowLimit))
	if primaryCap > 400 {
		primaryCap = 400
	}
	opp, err := q.ListScannerOpportunities(ctx, db.ListScannerOpportunitiesParams{
		RegionID:  forgeRegionID,
		MinSpread: minSpread,
		MinVolume: 0,
		MinIsk:    minIsk,
		RowCap:    primaryCap,
	})
	if err != nil {
		logging.Errorf("trade ideas: list opportunities for region %d: %v", forgeRegionID, err)
		return nil, false
	}
	suppCap := int64(min(capN, 100))
	supp, err := q.ListTradeIdeasSupplement(ctx, db.ListTradeIdeasSupplementParams{
		RegionID:  forgeRegionID,
		MinSpread: minSpread,
		MinIsk:    minIsk,
		RowCap:    suppCap,
	})
	if err != nil {
		logging.Errorf("trade ideas: supplement candidates for region %d: %v", forgeRegionID, err)
	}
	if len(opp) == 0 && len(supp) == 0 {
		return nil, false
	}
	type pairKey struct {
		typeID     int64
		locationID int64
	}
	seenPair := make(map[pairKey]bool, len(opp)+len(supp))
	merged := make([]db.ListScannerOpportunitiesRow, 0, len(opp)+len(supp))
	for _, s := range opp {
		k := pairKey{s.TypeID, s.LocationID}
		if !seenPair[k] {
			seenPair[k] = true
			merged = append(merged, s)
		}
	}
	for _, s := range supp {
		k := pairKey{s.TypeID, s.LocationID}
		if !seenPair[k] {
			seenPair[k] = true
			merged = append(merged, db.ListScannerOpportunitiesRow(s))
		}
	}

	broker, salesTax := tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax()
	kept := make([]ideaCandidate, 0, len(merged))
	for _, s := range merged {
		// The rows are built by the background worker with no viewer,
		// so spread and profit are net of broker fees and sales tax at
		// perfect skills and relations. Drop rows under the spread floor
		// or with non-positive net profit before anything reaches the model.
		spreadPct := tradefees.NetSpreadPct(s.BestBuy, s.BestSell, broker, salesTax)
		if spreadPct < minSpread {
			continue
		}
		unitProfit, _ := tradefees.NetRoundTrip(s.BestBuy, s.BestSell, broker, salesTax)
		if unitProfit <= 0 {
			continue
		}
		// The tradeable size is whichever runs out first: what trades
		// each day, what sellers hold, or what buyers want.
		size := s.DailyVolume
		if float64(s.SellVolume) < size {
			size = float64(s.SellVolume)
		}
		if float64(s.BuyVolume) < size {
			size = float64(s.BuyVolume)
		}
		c := ideaCandidate{
			s:         s,
			spreadPct: spreadPct,
			netProfit: unitProfit * size,
		}
		if s.DailyVolume > 0 {
			c.supplyDays = float64(s.SellVolume) / s.DailyVolume
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		return nil, false
	}

	// Collect unique type and station IDs for bounded enrichment queries.
	typeSeen := make(map[int64]bool, len(kept))
	locSeen := make(map[int64]bool, 8)
	typeIDs := make([]int64, 0, len(kept))
	locIDs := make([]int64, 0, 8)
	for _, c := range kept {
		if !typeSeen[c.s.TypeID] {
			typeSeen[c.s.TypeID] = true
			typeIDs = append(typeIDs, c.s.TypeID)
		}
		if !locSeen[c.s.LocationID] {
			locSeen[c.s.LocationID] = true
			locIDs = append(locIDs, c.s.LocationID)
		}
	}

	enrichMap := make(map[pairKey]db.ListTradeIdeasEnrichmentRow, len(kept))
	if en, err := q.ListTradeIdeasEnrichment(ctx, db.ListTradeIdeasEnrichmentParams{
		RegionID:    forgeRegionID,
		TypeIds:     typeIDs,
		LocationIds: locIDs,
	}); err != nil {
		logging.Errorf("trade ideas: enrichment for region %d: %v", forgeRegionID, err)
	} else {
		for _, r := range en {
			enrichMap[pairKey{r.TypeID, r.LocationID}] = r
		}
	}

	destRegions := make([]int64, len(otherTradeHubs))
	hubNameByID := make(map[int64]string, len(otherTradeHubs))
	for i, h := range otherTradeHubs {
		destRegions[i] = h.regionID
		hubNameByID[h.regionID] = h.name
	}
	hubArbByType := make(map[int64][]db.ListTradeIdeasHubArbRow)
	if arbs, err := q.ListTradeIdeasHubArb(ctx, db.ListTradeIdeasHubArbParams{
		DestRegions: destRegions,
		TypeIds:     typeIDs,
		Cutoff:      time.Now().UTC().Add(-72 * time.Hour),
		MinIsk:      float64(markethistory.DefaultMinISKHub),
		MinTrades:   float64(markethistory.DefaultMinTrades),
	}); err != nil {
		logging.Errorf("trade ideas: hub arb lookup: %v", err)
	} else {
		for _, a := range arbs {
			hubArbByType[a.TypeID] = append(hubArbByType[a.TypeID], a)
		}
	}

	for i := range kept {
		c := &kept[i]
		if e, ok := enrichMap[pairKey{c.s.TypeID, c.s.LocationID}]; ok {
			c.enrich = e
			c.hasEnrich = true
			if e.AvgVol30d > 0 && e.AvgVol7d > 0 {
				c.volSurge = e.AvgVol7d / e.AvgVol30d
			}
			if e.TrueValue.Valid && e.TrueValue.Float64 > 0 && c.s.BestSell > 0 {
				c.contractGapPct = (e.TrueValue.Float64 - c.s.BestSell) / c.s.BestSell * 100
			}
			if e.Signal != "" && e.VsValuePct.Valid {
				c.signal = e.Signal
				if e.MaTrendPct.Valid {
					c.trendPct = e.MaTrendPct.Float64
				} else if e.TradedAvg7d > 0 && e.TradedAvg30d > 0 {
					c.trendPct = (e.TradedAvg7d - e.TradedAvg30d) / e.TradedAvg30d * 100
				}
				c.vsValuePct = e.VsValuePct.Float64
				c.hasTrend = true
			}
		}
		if c.s.BestSell > 0 {
			for _, dest := range hubArbByType[c.s.TypeID] {
				if dest.AskBest <= c.s.BestSell || dest.AskBest > c.s.BestSell*10 {
					continue
				}
				netPct := tradefees.NetSpreadPct(c.s.BestSell, dest.AskBest, broker, salesTax)
				if netPct < minSpread {
					continue
				}
				movable := dest.AvgDailyVolume
				if float64(c.s.SellVolume) < movable {
					movable = float64(c.s.SellVolume)
				}
				score := netPct * movable
				if score > c.hubArbScore || (score == c.hubArbScore && netPct > c.hubArbPct) {
					c.hubArbPct = netPct
					c.hubArbScore = score
					c.hubArbLabel = fmt.Sprintf("%s %+.1f%%", hubNameByID[dest.RegionID], netPct)
				}
			}
		}
	}

	selected := selectDiversifiedCandidates(kept, capN)
	rows := make([]ideas.Row, 0, len(selected))
	stationMemo := make(map[int64]module.PlaceRef)
	for i, c := range selected {
		row := ideas.Row{
			N:          i + 1,
			TypeID:     c.s.TypeID,
			Item:       tradeIdeasCell(deps.TypeName(ctx, c.s.TypeID)),
			Station:    tradeIdeasCell(deps.StationRef(ctx, stationMemo, c.s.LocationID).Name),
			Buy:        esi.FormatISK(c.s.BestBuy),
			Sell:       esi.FormatISK(c.s.BestSell),
			Spread:     fmt.Sprintf("%.1f%%", c.spreadPct),
			Sold:       esi.FormatInt(int64(math.Round(c.s.DailyVolume))),
			Profit:     esi.FormatISK(c.netProfit),
			SupplyDays: formatSupplyDays(c.supplyDays),
			HubArb:     c.hubArbLabel,
		}
		if c.hasEnrich {
			e := c.enrich
			if e.IskTraded7d > 0 {
				row.Turnover = markethistory.FormatCompactAxisNumber(e.IskTraded7d)
			}
			if e.BuyOrders > 0 || e.SellOrders > 0 {
				row.Orders = fmt.Sprintf("%dB / %dS", e.BuyOrders, e.SellOrders)
			}
			if e.Beats12h > 0 {
				row.Heat = fmt.Sprintf("%d/12h", e.Beats12h)
			} else {
				row.Heat = "quiet"
			}
			if c.volSurge > 0 {
				row.VolSurge = fmt.Sprintf("%.1fx", c.volSurge)
			}
			if e.Swing30d.Valid && e.Swing30d.Float64 > 0 {
				row.Volatility = fmt.Sprintf("%.1f%%", e.Swing30d.Float64)
			}
			if e.Mark > 0 {
				row.Value = esi.FormatISK(e.Mark)
				if e.Chg7d.Valid {
					row.Value7 = fmt.Sprintf("%+.1f%%", e.Chg7d.Float64)
				}
			}
			if e.TrueValue.Valid && e.TrueValue.Float64 > 0 {
				row.True = esi.FormatISK(e.TrueValue.Float64)
				if c.s.BestSell > 0 {
					row.ContractGap = fmt.Sprintf("%+.1f%%", c.contractGapPct)
				}
			}
			if c.hasTrend {
				row.Trend = fmt.Sprintf("%+.1f%%", c.trendPct)
				row.VsValue = fmt.Sprintf("%+.1f%%", c.vsValuePct)
				row.Signal = c.signal
			}
		}
		rows = append(rows, row)
	}
	return rows, true
}

func sortByNetProfit(cands []ideaCandidate) {
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].netProfit != cands[j].netProfit {
			return cands[i].netProfit > cands[j].netProfit
		}
		if cands[i].s.TypeID != cands[j].s.TypeID {
			return cands[i].s.TypeID < cands[j].s.TypeID
		}
		return cands[i].s.LocationID < cands[j].s.LocationID
	})
}

// selectDiversifiedCandidates builds a balanced capN-row pool across
// all six trading dimensions when more than capN candidates qualify,
// keeping deterministic net-profit ordering when len(kept) <= capN.
func selectDiversifiedCandidates(kept []ideaCandidate, capN int) []ideaCandidate {
	sortByNetProfit(kept)
	if len(kept) <= capN {
		return kept
	}
	picked := make([]bool, len(kept))
	selected := make([]ideaCandidate, 0, capN)
	take := func(indices []int, quota int) {
		added := 0
		for _, idx := range indices {
			if added >= quota || len(selected) >= capN {
				break
			}
			if picked[idx] {
				continue
			}
			picked[idx] = true
			selected = append(selected, kept[idx])
			added++
		}
	}
	allIndices := func() []int {
		idx := make([]int, len(kept))
		for i := range kept {
			idx[i] = i
		}
		return idx
	}

	// 1. Station Trading: top net daily profit / high turnover (40%).
	take(allIndices(), capN*40/100)

	// 2. Margin & Niche Flips: wide net spread with calmer, lower competition (15%).
	niche := make([]int, 0, len(kept))
	for i, c := range kept {
		if !picked[i] && c.spreadPct >= 10 {
			niche = append(niche, i)
		}
	}
	sort.SliceStable(niche, func(a, b int) bool {
		ca, cb := kept[niche[a]], kept[niche[b]]
		ordA := float64(max(ca.enrich.BuyOrders+ca.enrich.SellOrders, 6))
		ordB := float64(max(cb.enrich.BuyOrders+cb.enrich.SellOrders, 6))
		scoreA := ca.spreadPct / math.Sqrt(ordA)
		scoreB := cb.spreadPct / math.Sqrt(ordB)
		if scoreA != scoreB {
			return scoreA > scoreB
		}
		return ca.netProfit > cb.netProfit
	})
	take(niche, capN*15/100)

	// 3. Supply Gaps & Thin Books: tight sell supply or surging 7d demand (15%).
	supply := make([]int, 0, len(kept))
	for i, c := range kept {
		if !picked[i] && ((c.supplyDays > 0 && c.supplyDays <= 3.0) || c.volSurge >= 1.25) {
			supply = append(supply, i)
		}
	}
	sort.SliceStable(supply, func(a, b int) bool {
		ca, cb := kept[supply[a]], kept[supply[b]]
		scoreA := ca.volSurge + 2.0/math.Max(ca.supplyDays, 0.25)
		scoreB := cb.volSurge + 2.0/math.Max(cb.supplyDays, 0.25)
		if scoreA != scoreB {
			return scoreA > scoreB
		}
		return ca.netProfit > cb.netProfit
	})
	take(supply, capN*15/100)

	// 4. Undervalued & Pullbacks: below fair value, contract gap, or Pullback/Discount (10%).
	value := make([]int, 0, len(kept))
	for i, c := range kept {
		if picked[i] {
			continue
		}
		belowMark := c.hasEnrich && c.enrich.Mark > 0 && c.s.BestSell < c.enrich.Mark*0.95
		if c.contractGapPct >= 5.0 || c.signal == "Pullback" || c.signal == "Discount" || belowMark {
			value = append(value, i)
		}
	}
	sort.SliceStable(value, func(a, b int) bool {
		ca, cb := kept[value[a]], kept[value[b]]
		if ca.contractGapPct != cb.contractGapPct {
			return ca.contractGapPct > cb.contractGapPct
		}
		return ca.netProfit > cb.netProfit
	})
	take(value, capN*10/100)

	// 5. Regional Arbitrage: verified post-fee inter-hub spread (10%).
	arb := make([]int, 0, len(kept))
	for i, c := range kept {
		if !picked[i] && c.hubArbPct > 0 {
			arb = append(arb, i)
		}
	}
	sort.SliceStable(arb, func(a, b int) bool {
		ca, cb := kept[arb[a]], kept[arb[b]]
		if ca.hubArbScore != cb.hubArbScore {
			return ca.hubArbScore > cb.hubArbScore
		}
		return ca.hubArbPct > cb.hubArbPct
	})
	take(arb, capN*10/100)

	// 6. Momentum & Breakouts: Supported rising items (10%).
	mom := make([]int, 0, len(kept))
	for i, c := range kept {
		if !picked[i] && c.signal == "Supported" && c.trendPct > 0 {
			mom = append(mom, i)
		}
	}
	sort.SliceStable(mom, func(a, b int) bool {
		ca, cb := kept[mom[a]], kept[mom[b]]
		if ca.trendPct != cb.trendPct {
			return ca.trendPct > cb.trendPct
		}
		return ca.netProfit > cb.netProfit
	})
	take(mom, capN*10/100)

	// Fill any remaining slots up to capN by net daily profit.
	take(allIndices(), capN-len(selected))
	sortByNetProfit(selected)
	return selected
}

func formatSupplyDays(days float64) string {
	if days <= 0 || math.IsNaN(days) || math.IsInf(days, 0) {
		return ""
	}
	switch {
	case days < 0.1:
		return "<0.1d"
	case days < 10:
		return fmt.Sprintf("%.1fd", days)
	case days <= 90:
		return fmt.Sprintf("%.0fd", math.Round(days))
	default:
		return ">90d"
	}
}
