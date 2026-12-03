package app

import (
	"context"

	"encoding/json"
	"evesynapse/internal/markethistory"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A player's basket is theirs alone: another player gets a 404 for
// it and cannot edit it, and its value history is rebuilt from the
// stored daily rows as quantity times the typical sell.
func TestMarketBasketOwnershipAndValue(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, owner.ID, fixtureCharA, "Owner")
	seedCharacter(t, q, other.ID, fixtureCharB, "Other")
	ownerCookie := sessionCookie(t, app, owner.ID, fixtureCharA, "Owner")
	otherCookie := sessionCookie(t, app, other.ID, fixtureCharB, "Other")

	day := time.Now().UTC().Format("2006-01-02")
	for _, s := range []struct {
		id   int64
		name string
		sell float64
	}{{900001, "Basket Test Alpha", 10}, {900002, "Basket Test Beta", 2.5}} {
		if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES ($1, $2, 1)`, s.id, s.name); err != nil {
			t.Fatalf("seed type: %v", err)
		}
		if _, err := app.db.ExecContext(ctx, `INSERT INTO market_region_stats (region_id, type_id, best_sell, typical_sell, typical_buy, updated_at) VALUES (10000002, $1, $2, $2, $2, now())`, s.id, s.sell); err != nil {
			t.Fatalf("seed stats: %v", err)
		}
	}

	code, _ := postForm(t, app, ownerCookie, "/market/baskets/", url.Values{
		"name": {"Mine"}, "region": {"10000002"}, "items": {"basket test alpha 3\nBasket Test Beta x4\nNo Such Thing 1"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("create: status %d, want 303", code)
	}
	var id int64
	if err := app.db.QueryRowContext(ctx, `SELECT id FROM market_baskets WHERE user_id = $1`, owner.ID).Scan(&id); err != nil {
		t.Fatalf("read basket: %v", err)
	}
	var value float64
	var priced, count int64
	if err := app.db.QueryRowContext(ctx, `SELECT value_sell, priced_items, item_count FROM market_basket_values_daily WHERE basket_id = $1 AND day = $2`, id, day).Scan(&value, &priced, &count); err != nil {
		t.Fatalf("read value: %v", err)
	}
	if math.Abs(value-40) > 1e-9 || priced != 2 || count != 2 {
		t.Errorf("value = %v (%d of %d priced), want 40 (3*10 + 4*2.5), 2 of 2", value, priced, count)
	}

	path := "/market/baskets/" + strconv.FormatInt(id, 10) + "/"
	if code, _ := getPage(t, app, ownerCookie, path); code != http.StatusOK {
		t.Errorf("owner GET: status %d, want 200", code)
	}

	// Outside movers apply the shared Trends activity floors and rank by
	// the estimated value's move weighted by ISK traded (with the traded
	// median moving the same way), never a thin book's raw percentage.
	if _, err := app.db.ExecContext(ctx, `
		UPDATE sde_types SET market_group_id = 910 WHERE type_id IN (900001, 900002);
		INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
		  (900003, 'Thin Spike Outside', 1, 910, 1),
		  (900004, 'Liquid Mover High', 1, 910, 1),
		  (900005, 'Liquid Mover Low', 1, 910, 1);
		INSERT INTO market_region_stats (region_id, type_id, typical_sell, sell_orders, mover_chg_7v30, isk_traded_7d, avg_orders_7d, updated_at) VALUES
		  (10000002, 900003, 100, 10, 500.0, 1000000, 2, now()),
		  (10000002, 900004, 1000, 10, 18.0, 500000000, 40, now()),
		  (10000002, 900005, 1000, 10, 10.0, 150000000, 15, now());
		INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell, h_sell, h_buy, h_mid,
		  flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at) VALUES
		  (10000002, 900003, 90, 100, 95, 90, 100, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', now()),
		  (10000002, 900004, 990, 1000, 995, 990, 1000, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', now()),
		  (10000002, 900005, 990, 1000, 995, 990, 1000, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', now());
		INSERT INTO market_value_moves (region_id, type_id, chg_7d, updated_at) VALUES
		  (10000002, 900003, 500.0, now()),
		  (10000002, 900004, 18.0, now()),
		  (10000002, 900005, 12.0, now());
	`); err != nil {
		t.Fatalf("seed outside movers: %v", err)
	}
	if code, body := getPage(t, app, ownerCookie, path); code != http.StatusOK {
		t.Errorf("owner GET with outside movers: status %d, want 200", code)
	} else {
		if strings.Contains(body, "Thin Spike Outside") {
			t.Errorf("outside movers included thin item below activity floor")
		}
		hi := strings.Index(body, "Liquid Mover High")
		lo := strings.Index(body, "Liquid Mover Low")
		if hi < 0 || lo < 0 || hi > lo {
			t.Errorf("outside movers order: High=%d Low=%d, want High ranked ahead of Low by the ISK-weighted value move", hi, lo)
		}
	}
	if code, _ := getPage(t, app, otherCookie, path); code != http.StatusNotFound {
		t.Errorf("other player GET: status %d, want 404", code)
	}
	if code, _ := postForm(t, app, otherCookie, path+"edit", url.Values{"name": {"Taken"}, "items": {""}}); code != http.StatusNotFound {
		t.Errorf("other player edit: status %d, want 404", code)
	}
}

func TestMarketBasketBuilderAPI(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, owner.ID, fixtureCharA, "Owner")
	seedCharacter(t, q, other.ID, fixtureCharB, "Other")
	ownerCookie := sessionCookie(t, app, owner.ID, fixtureCharA, "Owner")
	otherCookie := sessionCookie(t, app, other.ID, fixtureCharB, "Other")
	if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES (900001, 'Basket Test Alpha', 1)`); err != nil {
		t.Fatalf("seed type: %v", err)
	}
	if _, err := app.db.ExecContext(ctx, `INSERT INTO market_region_stats (region_id, type_id, best_sell, typical_sell, typical_buy, updated_at) VALUES (10000002, 900001, 10, 10, 9, now())`); err != nil {
		t.Fatalf("seed stats: %v", err)
	}

	post := func(cookie *http.Cookie, path, body string) (int, []byte) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}
	get := func(cookie *http.Cookie, path string) (int, []byte) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	code, body := post(ownerCookie, "/market/baskets/api", `{"name":"Built","region":10000002,"items":[{"id":900001,"qty":3},{"id":900001,"qty":2}]}`)
	if code != http.StatusCreated {
		t.Fatalf("api create: status %d, body %s", code, body)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.ID == 0 {
		t.Fatalf("api create body: %s", body)
	}
	var qty int64
	if err := app.db.QueryRowContext(ctx, `SELECT quantity FROM market_basket_items WHERE basket_id = $1 AND type_id = 900001`, created.ID).Scan(&qty); err != nil || qty != 5 {
		t.Errorf("merged quantity = %d, err %v; want 5", qty, err)
	}

	itemsPath := "/market/baskets/" + strconv.FormatInt(created.ID, 10) + "/items.json"
	code, body = get(ownerCookie, itemsPath)
	if code != http.StatusOK || !strings.Contains(string(body), `"Basket Test Alpha"`) || !strings.Contains(string(body), `"qty":5`) || !strings.Contains(string(body), `"9.50"`) {
		t.Errorf("items.json owner: status %d, body %s", code, body)
	}
	if code, _ := get(otherCookie, itemsPath); code != http.StatusNotFound {
		t.Errorf("items.json other player: status %d, want 404", code)
	}

	code, _ = post(ownerCookie, "/market/baskets/"+strconv.FormatInt(created.ID, 10)+"/api-edit", `{"items":[]}`)
	if code != http.StatusOK {
		t.Fatalf("api edit: status %d", code)
	}
	var n int64
	if err := app.db.QueryRowContext(ctx, `SELECT count(*) FROM market_basket_items WHERE basket_id = $1`, created.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("items after clearing edit = %d, err %v; want 0", n, err)
	}

	// Baskets price at Mark: best sell 10 and typical buy 9 give 9.50.
	code, body = get(ownerCookie, "/market/baskets/prices?region=10000002&types=900001")
	if code != http.StatusOK || !strings.Contains(string(body), `"9.50"`) {
		t.Errorf("prices: status %d, body %s", code, body)
	}
}

// Baskets show up in the watch search next to items and can be
// watched as a whole: the row reads the basket's stored daily
// totals, and only the owner's own baskets (or presets) can be
// watched, never another player's.
func TestWatchlistBasket(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, owner.ID, fixtureCharA, "Owner")
	seedCharacter(t, q, other.ID, fixtureCharB, "Other")
	ownerCookie := sessionCookie(t, app, owner.ID, fixtureCharA, "Owner")
	otherCookie := sessionCookie(t, app, other.ID, fixtureCharB, "Other")

	if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES (900011, 'Watch Pebble', 1)`); err != nil {
		t.Fatalf("seed type: %v", err)
	}
	code, _ := postForm(t, app, ownerCookie, "/market/baskets/", url.Values{
		"name": {"Watch Target"}, "region": {"10000002"}, "items": {"Watch Pebble 1"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("create basket: status %d, want 303", code)
	}
	var basketID int64
	if err := app.db.QueryRowContext(ctx, `SELECT id FROM market_baskets WHERE user_id = $1`, owner.ID).Scan(&basketID); err != nil {
		t.Fatalf("read basket: %v", err)
	}
	// Stored house-order totals: flat a month back, up 20% by today
	// (today's row replaces the unpriced one the create wrote).
	for _, v := range []struct {
		daysAgo int
		value   float64
	}{{-30, 100}, {-7, 100}, {0, 120}} {
		day := time.Now().UTC().AddDate(0, 0, v.daysAgo).Format("2006-01-02")
		if _, err := app.db.ExecContext(ctx, `INSERT INTO market_basket_values_daily (basket_id, day, value_sell, value_buy, priced_items, item_count, house) VALUES ($1, $2, $3, $3, 1, 1, true) ON CONFLICT (basket_id, day) DO UPDATE SET value_sell = excluded.value_sell, value_buy = excluded.value_buy, priced_items = 1, item_count = 1, house = true`, basketID, day, v.value); err != nil {
			t.Fatalf("seed value: %v", err)
		}
	}
	// The figures the pages read are derived where values are written.
	if err := storeBasketFigures(ctx, app.pool, []int64{basketID}, time.Now().UTC()); err != nil {
		t.Fatalf("store figures: %v", err)
	}

	view := app.buildWatchlistView(ctx, owner.ID, "watch target")
	if len(view.BasketMatches) != 1 || view.BasketMatches[0].ID != basketID || view.BasketMatches[0].Watched {
		t.Fatalf("search matches = %+v, want the basket, unwatched", view.BasketMatches)
	}
	if view.NoMatches {
		t.Fatal("NoMatches set despite a basket match")
	}

	// Another player cannot watch the owner's basket.
	code, _ = postForm(t, app, otherCookie, "/market/watch", url.Values{
		"action": {"add-basket"}, "basket": {strconv.FormatInt(basketID, 10)}, "threshold": {"5"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("foreign add-basket: status %d, want 303", code)
	}
	if rows, _ := q.ListWatchlistBasketsByUser(ctx, other.ID); len(rows) != 0 {
		t.Fatalf("foreign watch landed: %+v", rows)
	}

	code, _ = postForm(t, app, ownerCookie, "/market/watch", url.Values{
		"action": {"add-basket"}, "basket": {strconv.FormatInt(basketID, 10)}, "threshold": {"5"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("add-basket: status %d, want 303", code)
	}
	view = app.buildWatchlistView(ctx, owner.ID, "")
	if len(view.BasketRows) != 1 {
		t.Fatalf("basket rows = %+v, want one", view.BasketRows)
	}
	row := view.BasketRows[0]
	if row.Change7 != markethistory.FormatChangePct(20) || row.Change30 != markethistory.FormatChangePct(20) {
		t.Fatalf("changes = %s / %s, want +20%% both", row.Change7, row.Change30)
	}
	if !row.Moving {
		t.Fatal("a 20% move past a 5% line should read as moving")
	}
	view = app.buildWatchlistView(ctx, owner.ID, "watch target")
	if len(view.BasketMatches) != 1 || !view.BasketMatches[0].Watched {
		t.Fatalf("after watch, match = %+v, want watched", view.BasketMatches)
	}

	code, _ = postForm(t, app, ownerCookie, "/market/watch", url.Values{
		"action": {"remove-basket"}, "basket": {strconv.FormatInt(basketID, 10)},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("remove-basket: status %d, want 303", code)
	}
	if view = app.buildWatchlistView(ctx, owner.ID, ""); len(view.BasketRows) != 0 {
		t.Fatalf("after remove, rows = %+v, want none", view.BasketRows)
	}
}

// The basket editor's search offers market groups beside single
// items, and a group's bulk-add list is its whole subtree:
// published marketable types only, counted the same way.
func TestMarketBasketGroupSuggestAndTypes(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, owner.ID, fixtureCharA, "Owner")
	ownerCookie := sessionCookie(t, app, owner.ID, fixtureCharA, "Owner")

	for _, g := range []struct {
		id, parent int64
		name       string
	}{{9100, 0, "Test Clouds"}, {9101, 9100, "Test Cloud Scoops"}, {9200, 0, "Test Rocks"}} {
		if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_market_groups (market_group_id, parent_group_id, name) VALUES ($1, $2, $3)`, g.id, g.parent, g.name); err != nil {
			t.Fatalf("seed group: %v", err)
		}
	}
	for _, s := range []struct {
		id, mg, pub int64
		name        string
	}{{900101, 9100, 1, "Test Cloud Alpha"}, {900102, 9101, 1, "Test Cloud Beta"}, {900103, 9101, 0, "Test Cloud Draft"}, {900104, 9200, 1, "Unrelated Rock"}} {
		if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES ($1, $2, 1, $3, $4)`, s.id, s.name, s.mg, s.pub); err != nil {
			t.Fatalf("seed type: %v", err)
		}
	}

	code, body := getPage(t, app, ownerCookie, "/market/baskets/suggest?q=cloud")
	if code != http.StatusOK {
		t.Fatalf("suggest: status %d, want 200", code)
	}
	var rows []suggestItem
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		t.Fatalf("suggest body: %v", err)
	}
	var group *suggestItem
	types := map[int64]bool{}
	for i := range rows {
		if rows[i].Kind == "group" {
			// Both test groups match; which sorts first depends on
			// the database collation, so pick the parent by id.
			if rows[i].ID == 9100 {
				group = &rows[i]
			}
		} else {
			types[rows[i].ID] = true
		}
	}
	if group == nil || group.ID != 9100 || group.Label != "Group · 2 items" {
		t.Fatalf("group row = %+v, want Test Clouds with label %q", group, "Group · 2 items")
	}
	if !types[900101] || !types[900102] || types[900103] {
		t.Errorf("type rows = %v, want Alpha and Beta but not the unpublished Draft", types)
	}

	code, body = getPage(t, app, ownerCookie, "/market/baskets/group-types?id=9100")
	if code != http.StatusOK {
		t.Fatalf("group-types: status %d, want 200", code)
	}
	var gt basketGroupTypes
	if err := json.Unmarshal([]byte(body), &gt); err != nil {
		t.Fatalf("group-types body: %v", err)
	}
	if gt.Count != 2 || len(gt.Items) != 2 || gt.Items[0].ID != 900101 || gt.Items[1].ID != 900102 {
		t.Errorf("group-types = %+v, want count 2 with Alpha then Beta", gt)
	}

	if code, _ := getPage(t, app, ownerCookie, "/market/baskets/group-types?id=999999"); code != http.StatusNotFound {
		t.Errorf("missing group: status %d, want 404", code)
	}
}
