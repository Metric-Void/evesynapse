package app

// The market API, version 1 (/api/market/v1). Read-only market data
// from the same stored rows the pages read, in the wire format of
// internal/marketwire:
//
//	GET  /health                         the API's own state, no key (status page)
//	GET  /key                            this key's quota and today's use
//	GET  /prices?region=&types=1,2,...   resolved prices, book statistics, trends
//	GET  /history?region=&type=&days=    a type's stored daily rows
//	GET  /changes?region=&days=&kind=    the region's change feed
//	POST /appraise                       lines priced in the house order:
//	                                     abyssal items by item id, blueprint
//	                                     copies by runs, researched originals
//	                                     by ME and TE, everything else by type
//	GET  /abyssal/{type_id}/{item_id}    one mutated item's estimate, or its queue state
//
// Every answer is built from stored rows with bounded reads; no
// request reaches ESI. An abyssal item the corpus has not seen is
// queued for the worker (market_api_abyssal.go) and answers pending.
// The front door (market_api_guard.go) holds keys, rates, quotas,
// concurrency, body size and deadlines.

import (
	"context"
	"database/sql"
	"errors"
	json "github.com/goccy/go-json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/marketwire"
	"evesynapse/internal/pricing"
	"github.com/jackc/pgx/v5"
)

const (
	apiAbyssalWantsPerKeyDay = 200
	apiAbyssalWantsPending   = 5000
	apiHistoryMaxDays        = 365
)

// mountMarketAPI registers the routes.
func (app *Application) mountMarketAPI(r chi.Router) {
	r.Route("/api/market/v1", func(r chi.Router) {
		r.Get("/health", app.handleMarketAPIHealth)
		r.Group(func(r chi.Router) {
			r.Use(app.marketAPIGuard)
			r.Get("/key", app.handleMarketAPIKey)
			r.Get("/prices", app.handleMarketAPIPrices)
			r.Get("/history", app.handleMarketAPIHistory)
			r.Get("/changes", app.handleMarketAPIChanges)
			r.Post("/appraise", app.handleMarketAPIAppraise)
			r.Get("/abyssal/{typeID}/{itemID}", app.handleMarketAPIAbyssal)
		})
	})
}

// marketAPIHostGate keeps the API's own host to the API: any other
// path there is not found, so the site's pages, sign-in and session
// cookies never live on it.
func (app *Application) marketAPIHostGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host := app.cfg.marketAPIHost; host != "" {
			reqHost := strings.ToLower(r.Host)
			if i := strings.LastIndexByte(reqHost, ':'); i > 0 && !strings.Contains(reqHost[i:], "]") {
				reqHost = reqHost[:i]
			}
			if reqHost == host && !strings.HasPrefix(r.URL.Path, "/api/") {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// Health: for the public status page. State and age only.
// ---------------------------------------------------------------------------

var (
	marketAPIHealthMu   sync.Mutex
	marketAPIHealthAt   time.Time
	marketAPIHealthBody map[string]string
	marketAPIHealthRate = newAnonThrottle(30, 10)
)

func (app *Application) handleMarketAPIHealth(w http.ResponseWriter, r *http.Request) {
	if origin := app.cfg.statusPageOrigin; origin != "" && r.Header.Get("Origin") == origin {
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
	w.Header().Add("Vary", "Origin")
	if ok, wait := marketAPIHealthRate.allow(clientAddr(r)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeMarketAPIError(w, http.StatusTooManyRequests, "slow_down", "Too many health checks from this address.")
		return
	}
	marketAPIHealthMu.Lock()
	defer marketAPIHealthMu.Unlock()
	now := time.Now().UTC()
	if marketAPIHealthBody == nil || now.Sub(marketAPIHealthAt) > 30*time.Second {
		state := "ok"
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		if err := app.pool.Ping(ctx); err != nil {
			state = "down"
		} else if len(marketAPIInFlight)*4 >= cap(marketAPIInFlight)*3 {
			state = "degraded" // three quarters of the request slots busy
		}
		cancel()
		marketAPIHealthAt = now
		marketAPIHealthBody = map[string]string{"service": "market_api", "state": state, "checked_at": now.Format(time.RFC3339)}
	}
	w.Header().Set("Cache-Control", "public, max-age=30")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = json.NewEncoder(w).Encode(marketAPIHealthBody)
}

// ---------------------------------------------------------------------------
// Parameters.
// ---------------------------------------------------------------------------

// apiRegion reads ?region=: a hub, the global market, or any region
// the static data knows; the default hub when absent.
func (app *Application) apiRegion(ctx context.Context, raw string) (int64, bool) {
	if raw == "" {
		return defaultMarketRegion, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || nonMarketRegion(id) {
		return 0, false
	}
	if _, ok := app.marketRegionName(ctx, id); ok {
		return id, true
	}
	rows, err := app.queries.ListSDERegionNames(ctx, []int64{id})
	return id, err == nil && len(rows) == 1
}

// apiTypeList reads a comma list of type ids, deduplicated, capped.
func apiTypeList(raw string) ([]int64, bool) {
	var out []int64
	seen := map[int64]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			return nil, false
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
		if len(out) > marketAPIMaxBatch {
			return nil, false
		}
	}
	return out, len(out) > 0
}

func nullPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

// ---------------------------------------------------------------------------
// Handlers.
// ---------------------------------------------------------------------------

func (app *Application) handleMarketAPIKey(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	writeMarketAPIData(w, marketwire.KeyStatus{
		DailyQuota: key.Quota, UsedToday: marketAPIUsage.used(key.ID),
		PerMinute: marketAPIPerMinute, Burst: marketAPIBurst, MaxBatch: marketAPIMaxBatch,
	})
}

func (app *Application) handleMarketAPIPrices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	region, ok := app.apiRegion(ctx, q.Get("region"))
	if !ok {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_region", "Unknown region id.")
		return
	}
	types, ok := apiTypeList(q.Get("types"))
	if !ok {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_types", "Send types=1,2,3: one to 200 type ids.")
		return
	}
	itemPrices, err := app.GetItemPrices(ctx, region, types)
	if err != nil {
		logging.Errorf("market api: prices: %v", err)
		writeMarketAPIError(w, http.StatusServiceUnavailable, "unavailable", "Try again shortly.")
		return
	}
	packs, _ := app.loadStatPacks(ctx, region, types)
	moves := make(map[int64]db.ListMarketValueMovesForTypesRow, len(types))
	if rows, err := app.queries.ListMarketValueMovesForTypes(ctx, db.ListMarketValueMovesForTypesParams{RegionID: region, TypeIds: types}); err != nil {
		logging.Errorf("market api: value moves: %v", err)
	} else {
		for _, m := range rows {
			moves[m.TypeID] = m
		}
	}
	out := make([]marketwire.TypePrice, 0, len(types))
	for _, id := range types {
		tp := marketwire.TypePrice{TypeID: id, RegionID: region}
		if ip, ok := itemPrices[id]; ok {
			tp.RawBestBuy = ip.RawBestBuy
			tp.RawBestSell = ip.RawBestSell
			tp.BestBuy = ip.BidBest
			tp.BestSell = ip.AskBest
			tp.FlowAlpha = ip.FlowAlpha
			tp.DailyVolume14d = ip.DailyVolume14d
			tp.Confidence = ip.Confidence
			tp.Source = ip.Source
			tp.Evidence = ip.Evidence
			tp.Samples = ip.Samples
			tp.NoMarket = ip.NoMarket
			tp.Seeded = ip.Seeded
			tp.BuySideEmpty = pricing.BuySideEmpty(ip)
			var srcReg int64
			if int64(ip.RegionID) != 0 && int64(ip.RegionID) != region {
				srcReg = int64(ip.RegionID)
			}
			// sell and buy are the executable prices at the hub (the
			// engine's Ask and Bid), never its blended references.
			if ip.Ask > 0 {
				tp.Sell = &marketwire.Price{Value: ip.Ask, Tier: pricingTierForItemPrice(ip, module.AppraisalModeSell), AsOf: ip.UpdatedAt.UTC(), SourceRegionID: srcReg}
			}
			if ip.Bid > 0 {
				tp.Buy = &marketwire.Price{Value: ip.Bid, Tier: pricingTierForItemPrice(ip, module.AppraisalModeBuy), AsOf: ip.UpdatedAt.UTC(), SourceRegionID: srcReg}
			}
			if ip.Mark > 0 {
				tp.Mark = &marketwire.Price{Value: ip.Mark, Tier: pricingTierForItemPrice(ip, module.AppraisalModeMark), AsOf: ip.UpdatedAt.UTC(), SourceRegionID: srcReg}
			}
			if um := ip.UnconstrainedMark(); um > 0 {
				tp.MarkUnconstrained = &marketwire.Price{Value: um, Tier: pricingTierForItemPrice(ip, module.AppraisalModeMark), AsOf: ip.UpdatedAt.UTC(), SourceRegionID: srcReg}
			}
		}
		if p := packs[id]; p != nil && p.Own != nil {
			// The book sides: the hub's engine figures beside the
			// region's order and unit counts from our sweep.
			s := p.Own
			ip := itemPrices[id]
			tp.BookAsOf = s.UpdatedAt.UTC()
			if s.SellOrders > 0 {
				tp.BookSell = &marketwire.BookSide{Best: ip.AskBest, Fill: ip.Ask, NearUnits: ip.AskNearVol, NearOrders: int64(ip.AskNearOrders),
					Orders: s.SellOrders, Units: s.SellVolume}
			}
			if s.BuyOrders > 0 {
				tp.BookBuy = &marketwire.BookSide{Best: ip.BidBest, Fill: ip.Bid, NearUnits: ip.BidNearVol, NearOrders: int64(ip.BidNearOrders),
					Orders: s.BuyOrders, Units: s.BuyVolume}
			}
			mv := moves[id]
			tp.Trend = &marketwire.Trend{
				ValueChange1d: nullPtr(mv.Chg1d), ValueChange7d: nullPtr(mv.Chg7d), ValueChange30d: nullPtr(mv.Chg30d),
				AskChange1d: nullPtr(mv.AskChg1d), AskChange7d: nullPtr(mv.AskChg7d), AskChange30d: nullPtr(mv.AskChg30d),
				BidChange1d: nullPtr(mv.BidChg1d), BidChange7d: nullPtr(mv.BidChg7d), BidChange30d: nullPtr(mv.BidChg30d),
				Volatility30d: nullPtr(mv.Swing30d), MATrendPct: nullPtr(s.MaTrendPct), HoldDays: s.MoverHoldDays,
				Signal: mv.Signal, VsValuePct: nullPtr(mv.VsValuePct), ValueBandPct: nullPtr(mv.ValueBand),
				TradedAvg7d: s.TradedAvg7d, TradedAvg30d: s.TradedAvg30d,
				HistoryDays: s.HistoryDays, TradedPerDay30d: s.AvgDailyVolume30d,
			}
		}
		out = append(out, tp)
	}
	writeMarketAPIData(w, out, "Prices resolve from our unified microstructure engine (region microstructure, hub microstructure, contract history, labeled 48h outside fallback, or build cost). Trends use the unconstrained estimated value (mark_unconstrained).")
}

func (app *Application) handleMarketAPIHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	region, ok := app.apiRegion(ctx, q.Get("region"))
	if !ok {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_region", "Unknown region id.")
		return
	}
	typeID, err := strconv.ParseInt(q.Get("type"), 10, 64)
	if err != nil || typeID <= 0 {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_type", "Send type=<type id>.")
		return
	}
	days := 90
	if v, err := strconv.Atoi(q.Get("days")); err == nil {
		days = min(max(v, 1), apiHistoryMaxDays)
	}
	rows, err := app.queries.ListMarketRegionStatsDailyRecent(ctx, db.ListMarketRegionStatsDailyRecentParams{
		RegionID: region, TypeID: typeID, Since: time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02"),
		RowLimit: 90,
	})
	if err != nil {
		logging.Errorf("market api: history: %v", err)
		writeMarketAPIError(w, http.StatusServiceUnavailable, "unavailable", "Try again shortly.")
		return
	}
	out := make([]marketwire.HistoryDay, 0, len(rows))
	for _, d := range rows {
		unconstrained := d.MarkUnconstrained
		if unconstrained <= 0 {
			unconstrained = d.Mark
		}
		out = append(out, marketwire.HistoryDay{Day: d.Day, HubBestSell: d.AskBest, HubBestBuy: d.BidBest, Value: d.Mark,
			ValueUnconstrained: unconstrained,
			SellOrders:         d.SellOrders, BuyOrders: d.BuyOrders, SellUnits: d.SellVolume, BuyUnits: d.BuyVolume})
	}
	writeMarketAPIData(w, out, "Daily rows from our own sweeps: the hub's best sell and buy at the day's last sweep (recorded from December 2026 on), the estimated value's daily close, and the region's orders and units; at most 90 rows per request.")
}

func (app *Application) handleMarketAPIChanges(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	region, ok := app.apiRegion(ctx, q.Get("region"))
	if !ok {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_region", "Unknown region id.")
		return
	}
	days := 1
	if v, err := strconv.Atoi(q.Get("days")); err == nil {
		days = min(max(v, 1), marketChangeKeepDays)
	}
	kind := q.Get("kind")
	valid := false
	for _, k := range marketChangeKinds {
		valid = valid || k.key == kind
	}
	if !valid {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_kind", "kind is one of price_up, price_down, supply_down, spread_wide, buy_gap, or empty.")
		return
	}
	rows, err := app.queries.ListMarketChangesForRegion(ctx, db.ListMarketChangesForRegionParams{
		RowLimit:  100,
		RegionID:  region,
		Since:     time.Now().UTC().AddDate(0, 0, -days+1).Format("2006-01-02"),
		Kind:      kind,
		MinIsk:    float64(markethistory.DefaultMinISK(region)),
		MinTrades: float64(markethistory.DefaultMinTrades),
	})
	if err != nil {
		logging.Errorf("market api: changes: %v", err)
		writeMarketAPIError(w, http.StatusServiceUnavailable, "unavailable", "Try again shortly.")
		return
	}
	out := make([]marketwire.Change, 0, len(rows))
	for _, c := range rows {
		out = append(out, marketwire.Change{TypeID: c.TypeID, Day: c.Day, Kind: c.Kind, Before: c.Before, After: c.After, Pct: c.Pct, DetectedAt: c.DetectedAt.UTC()})
	}
	writeMarketAPIData(w, out, "At most 100 changes, newest day first.")
}

func (app *Application) handleMarketAPIAppraise(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req marketwire.AppraiseRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_body", "Send JSON: {\"region_id\":..., \"mode\":\"sell\", \"lines\":[{\"type_id\":..., \"quantity\":...}]}.")
		return
	}
	if len(req.Lines) == 0 || len(req.Lines) > marketAPIMaxBatch {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_lines", "Send one to 200 lines.")
		return
	}
	region, ok := app.apiRegion(ctx, strconv.FormatInt(req.RegionID, 10))
	if req.RegionID == 0 {
		region, ok = defaultMarketRegion, true
	}
	if !ok {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_region", "Unknown region id.")
		return
	}
	mode := req.Mode
	switch mode {
	case "", module.AppraisalModeSell:
		mode = module.AppraisalModeSell
	case module.AppraisalModeBuy, module.AppraisalModeSplit, module.AppraisalModeMark:
	default:
		writeMarketAPIError(w, http.StatusBadRequest, "bad_mode", "mode is sell, buy, split or mark.")
		return
	}
	lines := make([]module.AppraisalLine, 0, len(req.Lines))
	for _, l := range req.Lines {
		if l.TypeID <= 0 || l.Quantity <= 0 || l.Quantity > 1_000_000_000 || l.ItemID < 0 ||
			l.Runs < 0 || l.ME < 0 || l.ME > 10 || l.TE < 0 || l.TE > 20 {
			writeMarketAPIError(w, http.StatusBadRequest, "bad_line", "Each line needs type_id and quantity above zero; me 0 to 10, te 0 to 20.")
			return
		}
		lines = append(lines, module.AppraisalLine{TypeID: l.TypeID, Quantity: l.Quantity, ItemID: l.ItemID, Included: true,
			BlueprintCopy: l.Copy, Runs: l.Runs, MaterialEfficiency: l.ME, TimeEfficiency: l.TE})
	}
	res, err := app.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{RegionID: region, Mode: mode})
	if err != nil {
		logging.Errorf("market api: appraise: %v", err)
		writeMarketAPIError(w, http.StatusServiceUnavailable, "unavailable", "Try again shortly.")
		return
	}
	out := marketwire.Appraisal{RegionID: region, Mode: mode, Lines: make([]marketwire.AppraisedLine, 0, len(res.Lines))}
	key := apiKeyFrom(ctx)
	pending := app.wantAbyssalPending(ctx, key, res.Lines, req.Lines)
	for i, al := range res.Lines {
		line := marketwire.AppraisedLine{TypeID: al.TypeID, Quantity: al.Quantity, ItemID: al.ItemID,
			UnitPrice: al.UnitPrice, LineValue: al.LineValue, Priced: al.Priced, Tier: al.Tier,
			ResearchUnmatched: al.ResearchUnmatched, SourceRegionID: al.SourceRegionID}
		if al.Priced {
			line.AsOf = al.AsOf.UTC()
			out.Total += al.LineValue
			out.PricedLines++
		}
		if !al.Priced && req.Lines[i].ItemID > 0 && al.Tier == module.AppraisalTierUnpriced {
			line.Pending = pending[req.Lines[i].ItemID]
		}
		out.Lines = append(out.Lines, line)
	}
	writeMarketAPIData(w, out, "Lines with an item_id are priced as that one mutated item; pending ones are queued, ask again in a few minutes.")
}

// wantAbyssalPending resolves the queue state of every unpriced
// item line in one appraisal with batched reads: the wants and the
// known items load as sets, and the two cap counts are read once per
// request, never once per line. Items the corpus has not seen are
// queued while both caps allow, mirroring wantAbyssal's per-item
// rules. The result maps item id to "queued or already queued".
func (app *Application) wantAbyssalPending(ctx context.Context, key apiKeyRef, appraised []module.AppraisedLine, requested []marketwire.AppraiseLine) map[int64]bool {
	out := make(map[int64]bool)
	type candidate struct{ itemID, typeID int64 }
	var cands []candidate
	seen := make(map[int64]bool)
	for i, al := range appraised {
		if al.Priced || requested[i].ItemID <= 0 || al.Tier != module.AppraisalTierUnpriced {
			continue
		}
		if id := requested[i].ItemID; !seen[id] {
			seen[id] = true
			cands = append(cands, candidate{id, requested[i].TypeID})
		}
	}
	if len(cands) == 0 {
		return out
	}
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.itemID
	}
	wantState := make(map[int64]string)
	if rows, err := app.queries.ListAbyssalWantsByItems(ctx, ids); err == nil {
		for _, row := range rows {
			wantState[row.ItemID] = row.State
		}
	}
	known := make(map[int64]bool)
	if items, err := app.queries.ListAbyssalItemsByIDs(ctx, ids); err == nil {
		for _, item := range items {
			known[item.ItemID] = true
		}
	}
	// Only what could be a real mutated item may reach ESI.
	screen := make([]module.AbyssalWant, len(cands))
	for i, c := range cands {
		screen[i] = module.AbyssalWant{ItemID: c.itemID, TypeID: c.typeID}
	}
	plausible := make(map[int64]bool, len(cands))
	for _, w := range app.screenAbyssalWants(ctx, screen) {
		plausible[w.ItemID] = true
	}
	keyLeft, globalLeft := -1, -1
	for _, c := range cands {
		if state, ok := wantState[c.itemID]; ok {
			out[c.itemID] = state == abyssalWantPending
			continue
		}
		if known[c.itemID] || !plausible[c.itemID] {
			continue
		}
		if keyLeft < 0 {
			keyLeft, globalLeft = 0, 0
			if n, err := app.queries.CountAbyssalWantsSince(ctx, db.CountAbyssalWantsSinceParams{KeyID: key.ID, Since: time.Now().UTC().Add(-24 * time.Hour)}); err == nil {
				if left := apiAbyssalWantsPerKeyDay - n; left > 0 {
					keyLeft = int(left)
				}
			}
			if n, err := app.queries.CountPendingAbyssalWants(ctx); err == nil {
				if left := apiAbyssalWantsPending - n; left > 0 {
					globalLeft = int(left)
				}
			}
		}
		if keyLeft == 0 || globalLeft == 0 {
			continue
		}
		if _, err := app.queries.AddAbyssalWant(ctx, db.AddAbyssalWantParams{ItemID: c.itemID, TypeID: c.typeID, KeyID: sql.NullInt64{Int64: key.ID, Valid: true}, Source: "api", RequestedAt: time.Now().UTC()}); err != nil {
			logging.Errorf("market api: queue abyssal %d: %v", c.itemID, err)
			continue
		}
		keyLeft--
		globalLeft--
		out[c.itemID] = true
	}
	return out
}

// wantAbyssal queues a mutated item the corpus has not seen, within
// the per-key daily and total caps, and reports its state.
func (app *Application) wantAbyssal(ctx context.Context, key apiKeyRef, itemID, typeID int64) string {
	if want, err := app.queries.GetAbyssalWant(ctx, itemID); err == nil {
		return want.State
	}
	if _, err := app.queries.GetAbyssalItem(ctx, itemID); err == nil {
		return "unpriced" // read already; the scoring pass has no estimate for it
	}
	if len(app.screenAbyssalWants(ctx, []module.AbyssalWant{{ItemID: itemID, TypeID: typeID}})) == 0 {
		return "unpriced" // cannot be a real mutated item: no ESI call
	}
	if n, err := app.queries.CountAbyssalWantsSince(ctx, db.CountAbyssalWantsSinceParams{KeyID: key.ID, Since: time.Now().UTC().Add(-24 * time.Hour)}); err != nil || n >= apiAbyssalWantsPerKeyDay {
		return "unpriced"
	}
	if n, err := app.queries.CountPendingAbyssalWants(ctx); err != nil || n >= apiAbyssalWantsPending {
		return "unpriced"
	}
	if _, err := app.queries.AddAbyssalWant(ctx, db.AddAbyssalWantParams{ItemID: itemID, TypeID: typeID, KeyID: sql.NullInt64{Int64: key.ID, Valid: true}, Source: "api", RequestedAt: time.Now().UTC()}); err != nil {
		logging.Errorf("market api: queue abyssal %d: %v", itemID, err)
		return "unpriced"
	}
	return abyssalWantPending
}

func (app *Application) handleMarketAPIAbyssal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	typeID, err1 := strconv.ParseInt(chi.URLParam(r, "typeID"), 10, 64)
	itemID, err2 := strconv.ParseInt(chi.URLParam(r, "itemID"), 10, 64)
	if err1 != nil || err2 != nil || typeID <= 0 || itemID <= 0 {
		writeMarketAPIError(w, http.StatusBadRequest, "bad_item", "Use /abyssal/{type_id}/{item_id}.")
		return
	}
	out := marketwire.Abyssal{ItemID: itemID, TypeID: typeID}
	item, err := app.queries.GetAbyssalItem(ctx, itemID)
	switch {
	case err == nil:
		if item.TypeID != typeID {
			writeMarketAPIError(w, http.StatusBadRequest, "type_mismatch", "That item is a different type.")
			return
		}
		out.State = "unpriced"
		if item.EstValue.Valid {
			out.State, out.Estimate = "priced", item.EstValue.Float64
			out.Low, out.High = item.EstLow.Float64, item.EstHigh.Float64
			out.Basis, out.Comps = item.EstBasis, item.EstComps
			out.Score = item.Score.Float64
			if item.ScoredAt.Valid {
				out.ScoredAt = item.ScoredAt.Time.UTC()
			}
		}
	case errors.Is(err, pgx.ErrNoRows):
		out.State = app.wantAbyssal(ctx, apiKeyFrom(ctx), itemID, typeID)
	default:
		logging.Errorf("market api: abyssal %d: %v", itemID, err)
		writeMarketAPIError(w, http.StatusServiceUnavailable, "unavailable", "Try again shortly.")
		return
	}
	if out.State == abyssalWantPending {
		writeMarketAPIJSON(w, http.StatusAccepted, marketwire.Envelope{Data: out, Meta: marketwire.Meta{
			Version: marketwire.Version, GeneratedAt: time.Now().UTC(), Notes: []string{"Queued: its rolls are read and scored within a few minutes; ask again then."},
		}})
		return
	}
	writeMarketAPIData(w, out)
}
