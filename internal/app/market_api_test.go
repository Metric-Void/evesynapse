package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/markethistory"
)

// The market API's front door and its pricing: no key or a revoked
// key is refused, a live key is served until its daily quota is
// spent, the API's own host serves nothing but /api/, the health
// answer needs no key and allows only the status page's origin, and
// a researched blueprint prices from its exact research median.
func TestMarketAPIAccessAndPricing(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	app.cfg.marketAPIHost = "api.example.test"
	app.cfg.statusPageOrigin = "https://status.example.test"
	h := app.Handler()
	do := func(method, host, path, key, origin, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = host
		req.RemoteAddr = "203.0.113.9:4000"
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	key, err := newAPIKey()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	id, err := q.CreateAPIKey(ctx, db.CreateAPIKeyParams{UserID: user.ID, Name: "test", Prefix: key[:10], KeyHash: hashAPIKey(key)})
	if err != nil {
		t.Fatalf("store key: %v", err)
	}
	if _, err := app.db.ExecContext(ctx, `UPDATE api_keys SET daily_quota = 3 WHERE id = $1`, id); err != nil {
		t.Fatalf("set quota: %v", err)
	}

	if rec := do("GET", "example.test", "/api/market/v1/prices?types=34", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key: status %d, want 401", rec.Code)
	}
	bogus := apiKeyPrefix + strings.Repeat("A", apiKeyBodyLen)
	if rec := do("GET", "example.test", "/api/market/v1/prices?types=34", bogus, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("unknown key: status %d, want 401", rec.Code)
	}
	if rec := do("GET", "api.example.test", "/market/", "", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("site page on the API host: status %d, want 404", rec.Code)
	}

	// Researched original: a stored ME 10 / TE 20 median prices it.
	if _, err := app.db.ExecContext(ctx, `INSERT INTO market_blueprint_prices (type_id, is_copy, runs, me, te, price, samples, evidence, computed_at) VALUES (23919, false, 0, 10, 20, 2500000000, 6, 'likely_sale', $1)`, time.Now().UTC()); err != nil {
		t.Fatalf("seed research median: %v", err)
	}
	rec := do("POST", "api.example.test", "/api/market/v1/appraise", key, "", `{"lines":[{"type_id":23919,"quantity":1,"me":10,"te":20}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("appraise: status %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data struct {
			Total float64 `json:"total"`
			Lines []struct {
				Tier string `json:"tier"`
			} `json:"lines"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Data.Lines) != 1 ||
		got.Data.Lines[0].Tier != "research_median" || got.Data.Total != 2.5e9 {
		t.Errorf("appraise = %s, want one research_median line at 2.5B", rec.Body.String())
	}

	// Quota of 3: one spent above, two more pass, the fourth is refused.
	for i := 0; i < 2; i++ {
		if rec := do("GET", "api.example.test", "/api/market/v1/key", key, "", ""); rec.Code != http.StatusOK {
			t.Fatalf("request %d: status %d", i+2, rec.Code)
		}
	}
	if rec := do("GET", "api.example.test", "/api/market/v1/key", key, "", ""); rec.Code != http.StatusTooManyRequests {
		t.Errorf("past quota: status %d, want 429", rec.Code)
	}

	if _, err := q.RevokeAPIKey(ctx, db.RevokeAPIKeyParams{ID: id, UserID: user.ID}); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if rec := do("GET", "api.example.test", "/api/market/v1/key", key, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked key: status %d, want 401", rec.Code)
	}

	rec = do("GET", "api.example.test", "/api/market/v1/health", "", "https://status.example.test", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "https://status.example.test" {
		t.Errorf("health from the status page: status %d, allow-origin %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec := do("GET", "api.example.test", "/api/market/v1/health", "", "https://evil.example", ""); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("health allows a foreign origin")
	}
}

func TestMarketAPIPricesUnconstrainedAndTrends(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	now := time.Now().UTC()
	day7 := now.AddDate(0, 0, -7).Format("2006-01-02")

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	key, err := newAPIKey()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	if _, err := q.CreateAPIKey(ctx, db.CreateAPIKeyParams{UserID: user.ID, Name: "pricing-api", Prefix: key[:10], KeyHash: hashAPIKey(key)}); err != nil {
		t.Fatalf("store key: %v", err)
	}

	// Seed a 7-day daily close at 100 (both constrained and unconstrained)
	// and a live price whose constrained Mark is clamped to 100 while
	// MarkUnconstrained is 120 (+20% trend move).
	if err := q.UpsertMarketRegionStatDaily(ctx, db.UpsertMarketRegionStatDailyParams{
		RegionID: 10000002, TypeID: 34, Day: day7,
		BestSell: 102, BestBuy: 98, SellOrders: 10, BuyOrders: 10, SellVolume: 1000, BuyVolume: 1000, Mark: 100,
	}); err != nil {
		t.Fatalf("seed daily stat: %v", err)
	}
	if _, err := app.db.ExecContext(ctx, `UPDATE market_region_stats_daily SET mark_unconstrained = 100, ask_best = 102, bid_best = 98 WHERE region_id = 10000002 AND type_id = 34 AND day = $1`, day7); err != nil {
		t.Fatalf("seed daily unconstrained: %v", err)
	}
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: 10000002, TypeID: 34, BestSell: 100, BestBuy: 95,
		SellOrders: 10, BuyOrders: 10, SellVolume: 1000, BuyVolume: 1000,
		UpdatedAt: now, SweptAt: now,
	}); err != nil {
		t.Fatalf("seed region stat: %v", err)
	}
	if _, err := app.db.ExecContext(ctx, `UPDATE market_region_stats SET traded_avg_7d = 100, traded_avg_30d = 95, ma_trend_pct = 5.26, avg_daily_volume_30d = 500, history_days = 30 WHERE region_id = 10000002 AND type_id = 34`); err != nil {
		t.Fatalf("seed traded avgs: %v", err)
	}
	one := func(v float64) []float64 { return []float64{v} }
	if err := q.UpsertMarketItemPrices(ctx, db.UpsertMarketItemPricesParams{
		RegionID: 10000002, TypeIds: []int64{34}, Buys: one(95), Sells: one(100),
		Marks: one(100), MarkUnconstraineds: one(120),
		RawBestBuys: one(95), RawBestSells: one(100), HSells: one(122), HBuys: one(118), HMids: one(120),
		FlowAlphas: one(0.6), SellTrusts: one(0.7), BuyTrusts: one(0.7),
		SellNearOrders: []int32{5}, BuyNearOrders: []int32{5}, DailyVolumes: one(500),
		Confidences: []string{"high"}, Sources: []string{"region_microstructure"}, UpdatedAt: now,
		AskBests: one(100), BidBests: one(95), Asks: one(100), Bids: one(95),
		AskNearVols: []int64{500}, BidNearVols: []int64{500}, AskNearOrders: []int32{5}, BidNearOrders: []int32{5},
		NoMarkets: []bool{false}, Seededs: []bool{false},
	}); err != nil {
		t.Fatalf("seed item price: %v", err)
	}
	if _, err := q.RefreshMarketValueMoves(ctx, db.RefreshMarketValueMovesParams{
		RegionID: 10000002, Today: now, TypeIds: []int64{34}, Now: now,
		TrendMin: markethistory.ValueTrendMinimum, BandFloor: markethistory.ValueBandFloor, BandNoVol: markethistory.ValueBandNoVol,
	}); err != nil {
		t.Fatalf("refresh value moves: %v", err)
	}

	h := app.Handler()
	req := httptest.NewRequest("GET", "/api/market/v1/prices?region=10000002&types=34", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /prices = %d: %s", rec.Code, rec.Body.String())
	}
	var pricesResp struct {
		Data []struct {
			Mark              *struct{ Value float64 } `json:"mark"`
			MarkUnconstrained *struct{ Value float64 } `json:"mark_unconstrained"`
			Evidence          string                   `json:"evidence"`
			DailyVolume14d    float64                  `json:"daily_volume_14d"`
			Trend             *struct {
				ValueChange7d *float64 `json:"value_change_7d_pct"`
				MATrendPct    *float64 `json:"ma_trend_pct"`
				Signal        string   `json:"signal"`
				VsValuePct    *float64 `json:"vs_value_pct"`
				ValueBandPct  *float64 `json:"value_band_pct"`
			} `json:"trend"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pricesResp); err != nil || len(pricesResp.Data) != 1 {
		t.Fatalf("decode /prices: %v body=%s", err, rec.Body.String())
	}
	got := pricesResp.Data[0]
	if got.Mark == nil || got.Mark.Value != 100 {
		t.Errorf("mark = %+v, want 100", got.Mark)
	}
	if got.MarkUnconstrained == nil || got.MarkUnconstrained.Value != 120 {
		t.Errorf("mark_unconstrained = %+v, want 120", got.MarkUnconstrained)
	}
	if got.Evidence != "order_book" || got.DailyVolume14d != 500 {
		t.Errorf("evidence=%q daily_volume_14d=%v, want order_book / 500", got.Evidence, got.DailyVolume14d)
	}
	if got.Trend == nil || got.Trend.ValueChange7d == nil || math.Abs(*got.Trend.ValueChange7d-20.0) > 0.01 {
		t.Errorf("trend.value_change_7d_pct = %+v, want 20.0 (unconstrained 120 vs 100)", got.Trend)
	}
	if got.Trend == nil || got.Trend.Signal != "Stretched" || got.Trend.VsValuePct == nil || math.Abs(*got.Trend.VsValuePct-20.0) > 0.01 {
		t.Errorf("trend signal/vs_value_pct = %+v, want Stretched / +20%%", got.Trend)
	}
	if got.Trend == nil || got.Trend.ValueBandPct == nil || math.Abs(*got.Trend.ValueBandPct-5.0) > 0.01 {
		t.Errorf("trend.value_band_pct = %+v, want 5.0", got.Trend)
	}

	// POST /appraise accepts mode=mark and uses constrained Mark (100), not unconstrained (120).
	reqA := httptest.NewRequest("POST", "/api/market/v1/appraise", strings.NewReader(`{"region_id":10000002,"mode":"mark","lines":[{"type_id":34,"quantity":2}]}`))
	reqA.Header.Set("Authorization", "Bearer "+key)
	reqA.Header.Set("Content-Type", "application/json")
	recA := httptest.NewRecorder()
	h.ServeHTTP(recA, reqA)
	if recA.Code != http.StatusOK {
		t.Fatalf("POST /appraise mode=mark = %d: %s", recA.Code, recA.Body.String())
	}
	var appResp struct {
		Data struct {
			Mode  string  `json:"mode"`
			Total float64 `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recA.Body.Bytes(), &appResp); err != nil || appResp.Data.Mode != "mark" || appResp.Data.Total != 200 {
		t.Errorf("appraise mode=mark = %s, want mode=mark total=200", recA.Body.String())
	}

	// GET /changes accepts kind=buy_gap.
	reqC := httptest.NewRequest("GET", "/api/market/v1/changes?region=10000002&kind=buy_gap", nil)
	reqC.Header.Set("Authorization", "Bearer "+key)
	recC := httptest.NewRecorder()
	h.ServeHTTP(recC, reqC)
	if recC.Code != http.StatusOK {
		t.Errorf("GET /changes?kind=buy_gap = %d: %s", recC.Code, recC.Body.String())
	}
}

func TestRefreshMarketValueMovesSignalParity(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const region int64 = 10000002

	cases := []struct {
		typeID int64
		mark   float64
		uncon  float64
		vwap7  float64
		vwap30 float64
		trend  sql.NullFloat64
		vol    sql.NullFloat64
		want   string
	}{
		{9001, 100, 120, 100, 90, sql.NullFloat64{Float64: 11.1, Valid: true}, sql.NullFloat64{Float64: 6.0, Valid: true}, "Stretched"},
		{9002, 100, 103, 100, 90, sql.NullFloat64{Float64: 11.1, Valid: true}, sql.NullFloat64{Float64: 6.0, Valid: true}, "Supported"},
		{9003, 100, 90, 100, 90, sql.NullFloat64{Float64: 11.1, Valid: true}, sql.NullFloat64{Float64: 6.0, Valid: true}, "Pullback"},
		{9004, 100, 90, 100, 110, sql.NullFloat64{Float64: -9.1, Valid: true}, sql.NullFloat64{Float64: 6.0, Valid: true}, "Discount"},
		{9005, 100, 110, 100, 110, sql.NullFloat64{Float64: -9.1, Valid: true}, sql.NullFloat64{Float64: 6.0, Valid: true}, "Rebound"},
		{9006, 100, 97, 100, 110, sql.NullFloat64{Float64: -9.1, Valid: true}, sql.NullFloat64{Float64: 6.0, Valid: true}, "Falling"},
		{9007, 100, 100, 100, 99, sql.NullFloat64{Float64: 1.0, Valid: true}, sql.NullFloat64{Float64: 1.0, Valid: true}, "Range"},
		// No volatility -> 5% default band; trend derived from VWAPs when ma_trend_pct is NULL.
		{9008, 100, 104, 100, 95, sql.NullFloat64{}, sql.NullFloat64{}, "Supported"},
		// Volatility under 2% floor -> 2% band floor applies.
		{9009, 100, 101.5, 100, 95, sql.NullFloat64{Float64: 5.2, Valid: true}, sql.NullFloat64{Float64: 0.5, Valid: true}, "Supported"},
		// Zero unconstrained mark falls back to constrained mark.
		{9010, 110, 0, 100, 95, sql.NullFloat64{Float64: 5.2, Valid: true}, sql.NullFloat64{Float64: 4.0, Valid: true}, "Stretched"},
	}

	ids := make([]int64, 0, len(cases))
	one := func(v float64) []float64 { return []float64{v} }
	for _, tc := range cases {
		ids = append(ids, tc.typeID)
		if err := q.UpsertMarketItemPrices(ctx, db.UpsertMarketItemPricesParams{
			RegionID: region, TypeIds: []int64{tc.typeID}, Buys: one(tc.mark), Sells: one(tc.mark),
			Marks: one(tc.mark), MarkUnconstraineds: one(tc.uncon),
			RawBestBuys: one(tc.mark), RawBestSells: one(tc.mark), HSells: one(tc.mark), HBuys: one(tc.mark), HMids: one(tc.mark),
			FlowAlphas: one(0.5), SellTrusts: one(0.7), BuyTrusts: one(0.7),
			SellNearOrders: []int32{1}, BuyNearOrders: []int32{1}, DailyVolumes: one(100),
			Confidences: []string{"high"}, Sources: []string{"region_microstructure"}, UpdatedAt: now,
			AskBests: one(tc.mark), BidBests: one(tc.mark), Asks: one(tc.mark), Bids: one(tc.mark),
			AskNearVols: []int64{10}, BidNearVols: []int64{10}, AskNearOrders: []int32{1}, BidNearOrders: []int32{1},
			NoMarkets: []bool{false}, Seededs: []bool{false},
		}); err != nil {
			t.Fatalf("seed price %d: %v", tc.typeID, err)
		}
		if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
			RegionID: region, TypeID: tc.typeID, BestSell: tc.mark, BestBuy: tc.mark,
			SellOrders: 5, BuyOrders: 5, SellVolume: 100, BuyVolume: 100, UpdatedAt: now, SweptAt: now,
		}); err != nil {
			t.Fatalf("seed stats %d: %v", tc.typeID, err)
		}
		if _, err := app.db.ExecContext(ctx, `
			UPDATE market_region_stats
			SET traded_avg_7d = $1, traded_avg_30d = $2, ma_trend_pct = $3, volatility_30d = $4
			WHERE region_id = $5 AND type_id = $6
		`, tc.vwap7, tc.vwap30, tc.trend, tc.vol, region, tc.typeID); err != nil {
			t.Fatalf("update stats %d: %v", tc.typeID, err)
		}
	}

	if _, err := q.RefreshMarketValueMoves(ctx, db.RefreshMarketValueMovesParams{
		RegionID: region, Today: now, TypeIds: ids, Now: now,
		TrendMin: markethistory.ValueTrendMinimum, BandFloor: markethistory.ValueBandFloor, BandNoVol: markethistory.ValueBandNoVol,
	}); err != nil {
		t.Fatalf("RefreshMarketValueMoves: %v", err)
	}
	rows, err := q.ListMarketValueMovesForTypes(ctx, db.ListMarketValueMovesForTypesParams{RegionID: region, TypeIds: ids})
	if err != nil {
		t.Fatalf("ListMarketValueMovesForTypes: %v", err)
	}
	byID := make(map[int64]db.ListMarketValueMovesForTypesRow, len(rows))
	for _, r := range rows {
		byID[r.TypeID] = r
	}
	for _, tc := range cases {
		val := tc.uncon
		if val <= 0 {
			val = tc.mark
		}
		goVT, ok := markethistory.ReadValueTrend(val, tc.vwap7, tc.vwap30, tc.trend, tc.vol)
		if !ok {
			t.Fatalf("type %d: ReadValueTrend returned !ok", tc.typeID)
		}
		sqlRow, ok := byID[tc.typeID]
		if !ok {
			t.Fatalf("type %d: missing SQL row", tc.typeID)
		}
		if sqlRow.Signal != tc.want || sqlRow.Signal != goVT.Label {
			t.Errorf("type %d: sql signal=%q go=%q want=%q", tc.typeID, sqlRow.Signal, goVT.Label, tc.want)
		}
		if !sqlRow.VsValuePct.Valid || math.Abs(sqlRow.VsValuePct.Float64-goVT.Gap) > 1e-6 {
			t.Errorf("type %d: sql gap=%v go=%v", tc.typeID, sqlRow.VsValuePct, goVT.Gap)
		}
		if !sqlRow.ValueBand.Valid || math.Abs(sqlRow.ValueBand.Float64-goVT.Band) > 1e-6 {
			t.Errorf("type %d: sql band=%v go=%v", tc.typeID, sqlRow.ValueBand, goVT.Band)
		}
	}
}
