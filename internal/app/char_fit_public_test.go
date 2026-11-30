package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
)

// TestPublicFitPageMirrorsTool: the public fit page renders the
// fitting tool's own layout read-only, ship centerpiece, slot
// groups, headline stats at All-V, with the page's extras (EFT,
// share links) intact and none of the editor's controls.
func TestPublicFitPageMirrorsTool(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedFitUniverse(t, func(stmt string) error {
		_, err := conn.ExecContext(ctx, stmt)
		return err
	})
	now := time.Now().UTC()
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Public Fixture", ShipTypeID: 1001, IsPublic: true,
		CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"Public Fixture","shipTypeId":1001,` +
			`"items":[{"typeId":3001,"qty":1},{"typeId":3002,"qty":1}],"charges":{"3001":4001}}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	t.Cleanup(func() {
		if transport.calls.Load() != 0 {
			t.Errorf("public fit page made %d outbound calls, want 0", transport.calls.Load())
		}
	})

	app.cfg.eveCallbackURL = "https://node.example.org/auth/callback" // share links need an origin
	// The fixture row was inserted, not saved through the editor:
	// its page is built the way the worker builds it.
	if n := app.refreshPublicFitPages(ctx); n != 1 {
		t.Fatalf("built %d public fit pages, want 1", n)
	}
	code, body := getSwapPage(t, app, nil, publicFitsPath+"fit/"+strconv.FormatInt(row.ID, 10)+"/")
	if code != http.StatusOK {
		t.Fatalf("public fit page (anonymous): status %d, want 200", code)
	}
	mustContain(t, "public fit page (anonymous)", body,
		"Public Fixture",
		// Ship centerpiece, slot groups, headline stats: the
		// tool's structure and classes.
		`class="fit-visual"`,
		`types/1001/render?size=512`,
		"High slots",
		"Fixture Blaster",
		`class="fit-glance"`,
		`>DPS</abbr>`,
		`class="fit-resists"`,
		"Effective hit points",
		"with All V's skills",
		// The page's own extras stay.
		`id="fit-eft"`,
		"Copy EFT",
		"Share to Discord",
	)
	for _, editable := range []string{
		"data-fit-dec", "data-fit-inc", "data-fit-add", "data-fit-qty",
		"data-fit-charge", "fit-slot-empty", `id="fit-mod-search"`,
		`id="fit-pilot"`, `id="fit-save"`, `id="fit-yourfits-search"`,
	} {
		if strings.Contains(body, editable) {
			t.Errorf("public fit page exposes editor control %q", editable)
		}
	}
}

// TestPublicFitPageTooltips: the public page's modules carry
// the tooltip's computed rows, the same figures the fitting
// tool shows, and none of the editor's state plumbing:
// viewing a fit is information-only.
func TestPublicFitPageTooltips(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedFitUniverse(t, func(stmt string) error {
		_, err := conn.ExecContext(ctx, stmt)
		return err
	})
	now := time.Now().UTC()
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Tooltip Fixture", ShipTypeID: 1001, IsPublic: true,
		CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"Tooltip Fixture","shipTypeId":1001,` +
			`"items":[{"typeId":3001,"qty":1},{"typeId":3002,"qty":1}],"charges":{"3001":4001}}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	app.refreshPublicFitPages(ctx)
	code, body := getSwapPage(t, app, nil, publicFitsPath+"fit/"+strconv.FormatInt(row.ID, 10)+"/")
	if code != http.StatusOK {
		t.Fatalf("public fit page (anonymous): status %d, want 200", code)
	}
	// The blaster's rows, by hand: charge damage 12+8 = 20,
	// multiplier 5, cycle 5 s -> volley 100, DPS 20; CPU
	// 15 tf, PG 10 MW.
	mustContain(t, "public fit tooltips", body,
		`data-tip-lines="DPS|20||weapon;Volley|100||weapon;CPU|15 tf||cpu;PG|10 MW||powergrid"`)
	for _, editorOnly := range []string{"data-tip-states", "data-tip-key", "data-fit-states", "fit-mhead", "fit-mtabs", "data-fit-search-btn"} {
		if strings.Contains(body, editorOnly) {
			t.Errorf("public fit page carries editor-only %q", editorOnly)
		}
	}
}

// TestPrefetchIsNotAView: a hover prefetch of a public fit page shows
// the page but counts no view and asks for nothing at viewed
// priority; the plain request that follows a real open counts once.
func TestPrefetchIsNotAView(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedFitUniverse(t, func(stmt string) error {
		_, err := conn.ExecContext(ctx, stmt)
		return err
	})
	now := time.Now().UTC()
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Hover Fixture", ShipTypeID: 1001, IsPublic: true,
		CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"Hover Fixture","shipTypeId":1001,"items":[{"typeId":3001,"qty":1}]}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	app.refreshPublicFitPages(ctx)
	handler := app.Handler()
	get := func(prefetch bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, publicFitsPath+"fit/"+strconv.FormatInt(row.ID, 10)+"/", nil)
		if prefetch {
			r.Header.Set("X-Swap-Prefetch", "1")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	for i := 0; i < 3; i++ {
		if rec := get(true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hover Fixture") {
			t.Fatalf("prefetch %d: status %d", i+1, rec.Code)
		}
	}
	if n := app.fitViews.peek(row.ID); n != 0 {
		t.Errorf("three prefetches counted %d views, want 0", n)
	}
	if rec := get(false); !strings.Contains(rec.Body.String(), "<dt>Views</dt><dd>1</dd>") {
		t.Error("the opened page does not show its one view")
	}
	if n := app.fitViews.peek(row.ID); n != 1 {
		t.Errorf("one open counted %d views, want 1", n)
	}

	// Fetches a prefetched page asks for wait below viewed priority.
	pre := httptest.NewRequest(http.MethodGet, "/", nil)
	pre.Header.Set("X-Swap-Prefetch", "1")
	var seen int64 = -1
	markPrefetch(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = viewedPriority(r.Context())
	})).ServeHTTP(httptest.NewRecorder(), pre)
	if seen != wantTyping {
		t.Errorf("prefetch priority = %d, want the typing tier %d", seen, wantTyping)
	}
	if got := viewedPriority(context.Background()); got != wantViewed {
		t.Errorf("view priority = %d, want %d", got, wantViewed)
	}
}

// TestPublicFitCostIsHullPlusParts: a public fit costs its hull plus
// every line on it, the same number on its page, in its stored price
// and in the fitting tool's own stats panel. Prices resolve in the
// house order: The Forge's swept typical sell wins where the sweep
// has one, and a type with only a stored estimated sell falls back
// to it. The guide fixture carries decoys, if the average or the
// adjusted priced anything, the total would move.
func TestPublicFitCostIsHullPlusParts(t *testing.T) {
	transport := &pricesTransport{body: `[
		{"type_id":1001,"average_price":9999,"adjusted_price":8888},
		{"type_id":3001,"average_price":777,"adjusted_price":999},
		{"type_id":3002,"average_price":666,"adjusted_price":555}
	]`}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	seedFitUniverse(t, func(stmt string) error {
		_, err := conn.ExecContext(ctx, stmt)
		return err
	})
	now := time.Now().UTC()
	items := `[{"typeId":3001,"qty":2},{"typeId":3002,"qty":3}]`
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Priced Fixture", ShipTypeID: 1001, IsPublic: true,
		CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"Priced Fixture","shipTypeId":1001,"items":` + items + `}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	// The house sources: typical sells for the hull and 3002,
	// a stored estimated sell for 3001.
	for typeID, typical := range map[int64]float64{1001: 1000, 3002: 40} {
		if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
			RegionID: 10000002, TypeID: typeID, BestSell: typical, TypicalSell: typical,
			AvgDailyVolume: 100, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed region stat %d: %v", typeID, err)
		}
	}
	seedTrueValue(t, q, 3001, 200, 250, 2)
	if stored, limited := app.refreshGuidePrices(ctx); limited || !stored {
		t.Fatalf("guide refresh = (stored %v, limited %v), want (true, false)", stored, limited)
	}
	if n := app.refreshPublicFitPages(ctx); n != 1 {
		t.Fatalf("built %d public fit pages, want 1", n)
	}

	// Hull 1,000 (typical) + 2 x 250 (estimated sell) + 3 x 40 (typical),
	// the hull's part of it 62%.
	const total = 1620.0
	const hullLine = `<li class="fc-hull"><span>Hull</span> <b>1.00K</b> <small>62%</small></li>`
	code, body := getSwapPage(t, app, nil, publicFitsPath+"fit/"+strconv.FormatInt(row.ID, 10)+"/")
	if code != http.StatusOK {
		t.Fatalf("public fit page: status %d", code)
	}
	mustContain(t, "public fit page", body,
		esi.FormatISK(total)+" ISK",
		hullLine,
		`data-fit-cost="1620"`,
	)
	if got, err := q.GetPublicFitting(ctx, row.ID); err != nil || got.TotalPrice != total {
		t.Errorf("stored price = %v (err %v), want %v: the browser must list the same number", got.TotalPrice, err, total)
	}

	// The fitting tool prices the same fit the same way.
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")
	code, tool := postFitJSON(t, app, cookie, "/fittings/simulate/",
		`{"shipTypeId":1001,"items":`+items+`,"charges":{},"pilot":0}`)
	if code != http.StatusOK {
		t.Fatalf("simulate: status %d", code)
	}
	mustContain(t, "fitting tool stats", tool, `data-fit-cost="1620"`, hullLine)
}

// TestPublicFitCostBuildTier: a hull no market price and no
// contract-backed estimate can speak for still carries a
// value, its stored build cost, in the stored reprice and in
// the fitting tool's own sum, and every surface that shows
// the figure asterisks it and labels it as build cost.
func TestPublicFitCostBuildTier(t *testing.T) {
	transport := &pricesTransport{body: `[]`}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	seedFitUniverse(t, func(stmt string) error {
		_, err := conn.ExecContext(ctx, stmt)
		return err
	})
	now := time.Now().UTC()
	items := `[{"typeId":3001,"qty":2}]`
	row, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: user.ID, Name: "Build Priced Fixture", ShipTypeID: 1001, IsPublic: true,
		CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"Build Priced Fixture","shipTypeId":1001,"items":` + items + `}`,
	})
	if err != nil {
		t.Fatalf("create fitting: %v", err)
	}
	// The hull's stored row carries a build cost and no
	// estimate (one contract sample is not enough to stand
	// one up); the item rides The Forge's typical.
	seedTrueValue(t, q, 1001, 5000, 0, 1)
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: 10000002, TypeID: 3001, BestSell: 250, TypicalSell: 250,
		AvgDailyVolume: 100, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed region stat: %v", err)
	}
	if stored, limited := app.refreshGuidePrices(ctx); limited || !stored {
		t.Fatalf("guide refresh = (stored %v, limited %v), want (true, false)", stored, limited)
	}
	if n := app.refreshPublicFitPages(ctx); n != 1 {
		t.Fatalf("built %d public fit pages, want 1", n)
	}

	// Hull 5,000 (build cost) + 2 x 250 (typical) = 5,500, the
	// hull's part of it 91%.
	const total = 5500.0
	if got, err := q.GetPublicFitting(ctx, row.ID); err != nil || got.TotalPrice != total {
		t.Errorf("stored price = %v (err %v), want %v (the reprice's build tier agrees with the live sum)", got.TotalPrice, err, total)
	}
	const note = "* Part of this value is priced at build cost, where no market or contract price is known."
	const hullLine = `<li class="fc-hull"><span>Hull</span> <b>5.00K*</b> <small>91%</small></li>`
	code, body := getSwapPage(t, app, nil, publicFitsPath+"fit/"+strconv.FormatInt(row.ID, 10)+"/")
	if code != http.StatusOK {
		t.Fatalf("public fit page: status %d", code)
	}
	mustContain(t, "public fit page", body,
		esi.FormatISK(total)+"* ISK",
		hullLine,
		`data-fit-cost="5500"`,
		note,
	)

	doc := &fitview.FitDoc{
		ShipTypeID: 1001,
		Items:      []fitview.FitDocItem{{TypeID: 3001, Qty: 2}},
	}
	cost := app.FitBuilder().FitCost(ctx, doc, nil)
	if cost.HullRaw != 5000 || cost.TotalRaw != total || !cost.BuildPriced {
		t.Errorf("FitCost hull/total/build = %v / %v / %v, want 5000 / %v / true", cost.HullRaw, cost.TotalRaw, cost.BuildPriced, total)
	}
	if len(cost.Lines) == 0 || !cost.Lines[0].Build {
		t.Errorf("FitCost hull line build flag = %+v, want the hull line flagged", cost.Lines)
	}

	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")
	code, tool := postFitJSON(t, app, cookie, "/fittings/simulate/",
		`{"shipTypeId":1001,"items":`+items+`,"charges":{},"pilot":0}`)
	if code != http.StatusOK {
		t.Fatalf("simulate: status %d", code)
	}
	mustContain(t, "fitting tool stats", tool, `data-fit-cost="5500"`, hullLine, note)
}
