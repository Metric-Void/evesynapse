//go:build !core_only

package app

// The Repro Watcher (/market/repro-watcher/): raw mineral quotes from
// the stored top book ranked against a fixed Jita 4-4 reprocessing
// benchmark, with saved profiles behind optimistic revisions.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	rwVeldspar = int64(90001)
	rwTrit     = int64(34)
	rwDregs    = int64(90002) // unpublished output with stale Jita asks
	rwDregOre  = int64(90003) // input whose only output is off-market
	rwOuter    = int64(10000042)
	rwAmamake  = int64(60015079)
)

// tableBody carves the ranked results out of the page: the settings
// form lists every region too, so row assertions read the table only.
func tableBody(t *testing.T, body string) string {
	t.Helper()
	at := strings.Index(body, "<tbody>")
	if at < 0 {
		t.Fatal("no results table in the page")
	}
	end := strings.Index(body[at:], "</tbody>")
	if end < 0 {
		t.Fatal("unterminated results table")
	}
	return body[at : at+end]
}

func TestReproWatcherRunAndProfiles(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	now := time.Now().UTC()
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge'), ($1, 'Metropolis'), (10000001, 'Detorid')`, rwOuter)
	exec(`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30000142, 'Jita', 10000002, 0.9), (30041154, 'Amamake', $1, 0.0),
		(30000001, 'Unionilla', 10000001, 0.7)`, rwOuter)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES
		(60003760, 'Jita IV - Moon 4 - Caldari Navy Assembly Plant', 30000142),
		($1, 'Amamake Station', 30041154),
		(60000001, 'Unionilla III - Moon 1', 30000001)`, rwAmamake)
	exec(`INSERT INTO sde_market_groups (market_group_id, parent_group_id, name) VALUES (54, 0, 'Ore'), (1234, 0, 'Core Ores')`)
	exec(`INSERT INTO sde_types (type_id, name, market_group_id, published) VALUES
		($1, 'Tritanium', 1234, 1), ($2, 'Fixture Veldspar', 54, 1),
		($3, 'Crystalline Fixture Dregs', 0, 0), ($4, 'Fixture Compressed Dreg Ore', 54, 1)`,
		rwTrit, rwVeldspar, rwDregs, rwDregOre)
	exec(`INSERT INTO sde_type_physics (type_id, volume, portion_size) VALUES
		($1, 0.01, 100), ($2, 0.02, 100)`, rwVeldspar, rwDregOre)
	exec(`INSERT INTO sde_reprocessing (type_id, material_type_id, quantity) VALUES ($1, $2, 100), ($3, $4, 50)`,
		rwVeldspar, rwTrit, rwDregOre, rwDregs)
	exec(`INSERT INTO guide_prices (type_id, adjusted_price, average_price) VALUES ($1, 4, 4)`, rwTrit)
	exec(`INSERT INTO market_region_sweeps (region_id, swept_at) VALUES (10000002, $1), ($2, $1), (10000001, $1)`, now, rwOuter)
	// The Jita 4-4 benchmark: Tritanium sells at 10 (its highest buy
	// is 9); the fixture ore buys at 10 there for the courier percent.
	// The unpublished dregs carry a 5,000-ISK sell order — a price
	// that must never reach the value, because the type is off-market.
	exec(`INSERT INTO market_station_stats (location_id, region_id, type_id, best_sell, best_buy, updated_at) VALUES
		(60003760, 10000002, $1, 10, 9, $3),
		(60003760, 10000002, $2, 12, 10, $3),
		(60003760, 10000002, $6, 5000, 0, $3),
		($4, $5, $2, 6, 5, $3)`, rwTrit, rwVeldspar, now, rwAmamake, rwOuter, rwDregs)
	// Region top books: the ore sells at 8 in the Forge (buy 7), at 6
	// in Usmoli (buy 5) and at 3 in cheap highsec Detorid (buy 2).
	exec(`INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, location_id) VALUES
		(10000002, $1, 0, 0, 8, 60003760), (10000002, $1, 1, 0, 7, 60003760),
		($2, $1, 0, 0, 6, $3), ($2, $1, 1, 0, 5, $3),
		(10000001, $1, 0, 0, 3, $5), (10000001, $1, 1, 0, 2, $5),
		(10000002, $4, 0, 0, 5, 60003760), (10000002, $4, 1, 0, 4, 60003760)`,
		rwVeldspar, rwOuter, rwAmamake, rwDregOre, 60000001)
	// Thirty more ores in a group of their own: a Forge run over them
	// alone fills the page and has a second one, without touching the
	// group-54 runs every other case here relies on.
	exec(`INSERT INTO sde_market_groups (market_group_id, parent_group_id, name) VALUES (456, 0, 'Paged Ores')`)
	exec(`INSERT INTO sde_types (type_id, name, market_group_id, published)
		SELECT 91000+n, 'Paged Ore '||n, 456, 1 FROM generate_series(1, 30) n`)
	exec(`INSERT INTO sde_type_physics (type_id, volume, portion_size)
		SELECT 91000+n, 0.02, 100 FROM generate_series(1, 30) n`)
	exec(`INSERT INTO sde_reprocessing (type_id, material_type_id, quantity)
		SELECT 91000+n, $1, 100 FROM generate_series(1, 30) n`, rwTrit)
	exec(`INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, location_id)
		SELECT 10000002, 91000+n, 0, 0, 8, 60003760 FROM generate_series(1, 30) n
		UNION ALL
		SELECT 10000002, 91000+n, 1, 0, 7, 60003760 FROM generate_series(1, 30) n`)
	// Compressed gas: the SDE models its decompression in the recipe
	// table alongside real recipes, and the watcher prices it at the
	// player's gas decompression rate. The group id matches the gas
	// family and the type hangs one level under it, so the subtree
	// walk must do the work. The book order is dear enough that the
	// comparison reads as an enormous loss.
	exec(`INSERT INTO sde_market_groups (market_group_id, parent_group_id, name) VALUES (2814, 0, 'Compressed Gas'), (2815, 2814, 'Atmospheric Gases')`)
	exec(`INSERT INTO sde_types (type_id, name, market_group_id, published) VALUES (90004, 'Fixture Compressed Vapours', 2815, 1)`)
	exec(`INSERT INTO sde_type_physics (type_id, volume, portion_size) VALUES (90004, 0.01, 1)`)
	exec(`INSERT INTO sde_reprocessing (type_id, material_type_id, quantity) VALUES (90004, $1, 1)`, rwTrit)
	exec(`INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, location_id) VALUES
		(10000002, 90004, 0, 0, 100000, 60003760), (10000002, 90004, 1, 0, 99000, 60003760)`)

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Repro Pilot")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Repro Pilot")
	const path = "/market/repro-watcher/"
	handler := app.Handler()
	get := func(query string) (int, string) {
		t.Helper()
		status, body := getPage(t, app, cookie, path+query)
		if status != http.StatusOK {
			t.Fatalf("GET %s%s: status %d: %.600s", path, query, status, body)
		}
		return status, body
	}
	post := func(form url.Values) (int, string, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String(), rec.Header().Get("Location")
	}

	// The default run: The Forge with the asteroid family ticked (the
	// ore lives in group 54) at the default 90.6% ore rate, no tax or
	// courier. One 100-unit portion yields 90 Tritanium, worth
	// 9 ISK per input unit at Jita's 10-ISK sell; profit is 9
	// minus the raw sell of 8, so 1. The second ore's only output
	// is unpublished (no market group): its lingering 5,000-ISK Jita
	// ask is no value at all, so that ore values at zero and is flagged.
	_, body := get("")
	mustContain(t, path, body, ">Profit %<", ">11.11%<", ">—</td>")
	mustContain(t, path, tableBody(t, body), "Fixture Veldspar", "The Forge", ">9<", ">1<", "Reprocess unit: 100", "Tritanium", ">90<", ">10<")
	mustContain(t, path+" (off-market output)", body,
		"Fixture Compressed Dreg Ore", "not on the market, zero value", "unpriced output")
	if strings.Contains(tableBody(t, body), "Metropolis") {
		t.Error("the default run is Forge-only and must not rank the outer region")
	}

	// The tooltip reads one side, filtering security before the ten-order cut.
	exec(`INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, location_id, volume_remain)
		SELECT 10000002, $1, 0, n, 8+n, 60003760, 3 FROM generate_series(1, 12) n`, rwVeldspar)
	const orders = "orders?region=10000002&type=90001&side="
	_, book := get(orders + "sell&security=highsec")
	var depth struct {
		Orders []struct {
			Station, Price, Quantity, Total string
			UnitPrice                       float64 `json:"unit_price"`
		}
	}
	if err := json.Unmarshal([]byte(book), &depth); err != nil {
		t.Fatal(err)
	}
	if len(depth.Orders) != 10 || depth.Orders[0].Price != "8.00" || depth.Orders[0].UnitPrice != 8 || depth.Orders[9].Price != "17.00" ||
		depth.Orders[1].Quantity != "3" || depth.Orders[1].Total != "27.00" || !strings.Contains(depth.Orders[1].Station, "Jita") {
		t.Fatalf("unexpected regional sell orders: %s", book)
	}
	_, book = get(orders + "buy&security=highsec")
	mustContain(t, "buy book", book, `"price":"7.00"`)
	_, book = get(orders + "sell&security=nullsec")
	mustContain(t, "filtered book", book, `"orders":[]`)

	// Independent windows: yesterday's 6 and six days ago's 2 yield
	// a weighted 7D input price of 3, not 4. Ignore today's partial data.
	exec(`INSERT INTO market_history(region_id,type_id,date,average,volume)
		SELECT r, t, ($1::date-d)::text, price, units FROM (VALUES
		(10000042,90001,1,6,10),(10000042,90001,6,2,30),(10000042,90001,0,100,1000),
		(10000002,34,1,8,10),(10000002,34,30,12,30),(10000002,34,31,90,100),
		(10000042,34,1,80,100)) AS h(r,t,d,price,units)`, now.Format(time.DateOnly))
	hist := url.Values{
		"action": {"apply"}, "regions": {"10000042", "10000002"}, "groups": {"54"}, "tiers": {"t1"},
		"ore_eff": {"50"}, "securities": {"highsec", "lowsec", "nullsec"},
		"raw_side": {"avg7"}, "output_side": {"avg30"}, "filter_days": {"1"},
		"min_units": {"10"}, "min_turnover": {"59"}, "filter_mode": {"or"},
	}
	if status, body, _ := post(hist); status != http.StatusOK {
		t.Fatalf("historical apply: %d %.400s", status, body)
	} else {
		rows := tableBody(t, body)
		mustContain(t, "historical prices", rows, "Metropolis", ">3<", ">5.5<", ">2.5<", ">45.45%<", ">11<")
		if strings.Count(rows, "<tr") != 1 {
			t.Error("missing input history must not fall back to spot")
		}
	}
	hist.Set("filter_mode", "and")
	if status, body, _ := post(hist); status != http.StatusOK || strings.Contains(body, `data-type="90001"`) {
		t.Error("quantity exactly at the threshold must not pass AND")
	}
	hist.Del("min_units")
	hist.Del("min_turnover")
	hist.Set("raw_side", "avg1")
	hist.Set("output_side", "avg1")
	_, oneDay, _ := post(hist)
	mustContain(t, "yesterday only", tableBody(t, oneDay), ">-2<", ">-50.00%<")
	mustContain(t, "order tooltips", tableBody(t, oneDay), `data-side="buy"`, `data-side="sell"`, `data-rw-vtip`)
	exec(`DELETE FROM market_history WHERE type_id = 34 AND region_id = 10000002`)
	_, missingOutput, _ := post(hist)
	mustContain(t, "no fallback for missing output history", tableBody(t, missingOutput), "missing output trade history", ">—</td>")

	// All regions on the buy side: Jita's 9-ISK buy prices the output
	// at 4.5 per input unit and each region's highest raw buy is
	// subtracted (Forge 7, Usmoli 5), so -2.5 in the Forge, -0.5 in
	// Usmoli, best deal first.
	status, body, _ := post(url.Values{
		"action": {"apply"}, "all_regions": {"1"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"buy"}, "raw_side": {"buy"},
	})
	if status != http.StatusOK {
		t.Fatalf("all-regions apply: status %d: %.600s", status, body)
	}
	mustContain(t, path+" (all regions)", body, "-0.5", "-2.5", ">-11.11%<", ">-55.56%<")
	rows := tableBody(t, body)
	mustContain(t, path+" (all regions) rows", rows, "Metropolis", "The Forge")
	if strings.Index(rows, "Metropolis") > strings.Index(rows, "The Forge") {
		t.Error("the profitable outer source should rank above the Forge one")
	}

	// An ad-hoc tax run: 5% of Tritanium's adjusted price (4) on the
	// lot's 500 units is 100 ISK, 0.1 per input unit, valuing the
	// ore at 4.9 instead of 5.
	status, body, _ = post(url.Values{
		"action": {"apply"}, "regions": {"10000002"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "tax_pct": {"5"},
		"output_side": {"sell"}, "raw_side": {"sell"},
	})
	if status != http.StatusOK {
		t.Fatalf("apply: status %d: %.600s", status, body)
	}
	mustContain(t, path+" (tax run)", body, ">4.9<", ">-63.27%<")
	if strings.Contains(tableBody(t, body), "Metropolis") {
		t.Error("a Forge-only run must not rank outer-region rows")
	}

	// Saving the same form as a profile redirects to the profile,
	// which renders the same numbers.
	status, body, location := post(url.Values{
		"action": {"save"}, "name": {"My minerals"}, "regions": {"10000002"},
		"groups": {"54"}, "tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"},
		"tax_pct": {"5"}, "output_side": {"sell"}, "raw_side": {"sell"},
	})
	if status != http.StatusSeeOther || !strings.Contains(location, "profile=") {
		t.Fatalf("save: status %d location %q: %.300s", status, location, body)
	}
	profileID := strings.TrimPrefix(location, path+"?profile=")
	id, err := strconv.ParseInt(profileID, 10, 64)
	if err != nil || id <= 0 {
		t.Fatalf("profile id from %q: %v", location, err)
	}
	_, body = get("?profile=" + profileID)
	mustContain(t, path+"?profile", body, "My minerals", ">4.9<")
	profiles, err := q.ListReproWatcherProfiles(ctx, user.ID)
	if err != nil || len(profiles) != 1 || profiles[0].Revision != 1 {
		t.Fatalf("stored profiles = %+v: %v", profiles, err)
	}

	// Saving on a stale revision refuses rather than overwrite.
	if status, body, _ := post(url.Values{
		"action": {"save"}, "profile_id": {profileID}, "revision": {"99"},
		"name": {"Clobbered"}, "regions": {"10000002"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusConflict || !strings.Contains(body, "another tab") {
		t.Fatalf("stale save: status %d: %.300s", status, body)
	}

	// The first source can be a typed station, with no regions selected.
	status, body, _ = post(url.Values{
		"action": {"add_loc"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
		"new_location": {"Amamake Station"},
	})
	if status != http.StatusOK || !strings.Contains(body, `name="drop_location" value="`+strconv.FormatInt(rwAmamake, 10)) {
		t.Fatalf("add_loc: status %d chip missing: %.800s", status, body)
	}
	mustContain(t, path+" (first station)", tableBody(t, body), ">-20.00%<")

	// And its chip's × button forgets the place again.
	status, body, _ = post(url.Values{
		"regions": {"10000042"}, "groups": {"54"}, "tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"},
		"ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
		"locations":     {strconv.FormatInt(rwAmamake, 10)},
		"drop_location": {strconv.FormatInt(rwAmamake, 10)},
	})
	if status != http.StatusOK || strings.Contains(body, `name="drop_location" value="`+strconv.FormatInt(rwAmamake, 10)) {
		t.Fatalf("drop chip: status %d chip kept: %.400s", status, body)
	}

	// A station is a source in its own right: with no region chosen at
	// all, Amamake's own book carries the quote (sell 6, so profit -1)
	// and the row keeps its real region.
	status, body, _ = post(url.Values{
		"action": {"apply"}, "groups": {"54"}, "tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"},
		"ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
		"locations": {strconv.FormatInt(rwAmamake, 10)},
	})
	if status != http.StatusOK {
		t.Fatalf("station-only apply: status %d: %.600s", status, body)
	}
	rows = tableBody(t, body)
	mustContain(t, path+" (station only)", rows, ">-1<")
	if strings.Contains(rows, "The Forge") {
		t.Error("a station-only run must not rank region rows")
	}

	// A single hand-picked item is compared even with no group ticked.
	status, body, _ = post(url.Values{
		"action": {"apply"}, "regions": {"10000002"}, "items": {strconv.FormatInt(rwVeldspar, 10)},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
	})
	if status != http.StatusOK {
		t.Fatalf("item-only apply: status %d: %.600s", status, body)
	}
	mustContain(t, path+" (item only)", tableBody(t, body), ">-3<")

	// Neither region nor place is a nonsense search: the form says so.
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "groups": {"54"}, "tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "source region or one source place") {
		t.Errorf("no-source apply: status %d, want the honest refusal", status)
	}

	// Security bands pick which systems' books count. Jita sits in
	// highsec (0.9) and Amamake in nullsec (0.0), so a highsec-only
	// all-regions run keeps the Forge and drops Usmoli, and the
	// nullsec-only run is the mirror. The Jita benchmark itself is
	// never filtered, so both runs still value the output.
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "all_regions": {"1"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"},
		"output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusOK {
		t.Fatalf("highsec apply: status %d: %.600s", status, body)
	} else if rows := tableBody(t, body); !strings.Contains(rows, "The Forge") || strings.Contains(rows, "Metropolis") {
		t.Errorf("highsec-only must keep The Forge and drop the nullsec region: %.300s", rows)
	}
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "all_regions": {"1"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"},
		"output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusOK {
		t.Fatalf("nullsec apply: status %d: %.600s", status, body)
	} else if rows := tableBody(t, body); !strings.Contains(rows, "Metropolis") || strings.Contains(rows, "The Forge") {
		t.Errorf("nullsec-only must keep the nullsec region and drop The Forge: %.300s", rows)
	}

	// No band ticked is no source at all: the form says so.
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "all_regions": {"1"}, "groups": {"54"}, "tiers": {"t1"},
		"output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "security band") {
		t.Errorf("no-band apply: status %d, want the honest refusal", status)
	}

	// The price cells colour themselves against break-even: 50% ore
	// eff against Jita's 10-ISK sell puts it at 5, so Detorid's 3 and
	// 2 read green, the Forge's 8 and 7 red, and Usmoli's buy of
	// exactly 5 keeps the plain cell.
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "all_regions": {"1"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"},
		"ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusOK {
		t.Fatalf("colouring apply: status %d: %.600s", status, body)
	} else {
		for _, want := range []string{`class="mt-num pos" data-sort="3.00"`, `class="mt-num pos" data-sort="2.00"`,
			`class="mt-num neg" data-sort="8.00"`, `class="mt-num neg" data-sort="7.00"`, `class="mt-num" data-sort="5.00"`} {
			if !strings.Contains(body, want) {
				t.Errorf("colouring run must carry %s", want)
			}
		}
	}

	// Thirty paged ores in group 456 make two pages of twenty-five.
	// A pager button posts the whole settings form with only its page
	// number added — no action — and the run lands on that page.
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "regions": {"10000002"}, "groups": {"456"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"},
	}); status != http.StatusOK {
		t.Fatalf("paged apply: status %d: %.600s", status, body)
	} else if rows, turns := strings.Count(tableBody(t, body), "<tr"), strings.Contains(body, "Page 1 of 2"); rows != 25 || !turns {
		t.Fatalf("paged apply: %d rows (want 25), Page 1 of 2: %v", rows, turns)
	} else if !strings.Contains(body, `name="page" value="2"`) || strings.Contains(body, `name="page" value="3"`) {
		t.Error("page one must offer page 2, never a page 3")
	}
	if status, body, _ := post(url.Values{
		"regions": {"10000002"}, "groups": {"456"}, "tiers": {"t1"}, "page": {"2"},
		"securities": {"highsec", "lowsec", "nullsec"},
	}); status != http.StatusOK {
		t.Fatalf("page-two apply: status %d: %.600s", status, body)
	} else {
		if rows, turns := strings.Count(tableBody(t, body), "<tr"), strings.Contains(body, "Page 2 of 2"); rows != 5 || !turns {
			t.Errorf("page two: %d rows (want 5), Page 2 of 2: %v", rows, turns)
		}
		// The last page offers the way back to 1 and never a page 3:
		// the next/last buttons are disabled spans, not submits.
		if !strings.Contains(body, `name="page" value="1"`) || strings.Contains(body, `name="page" value="3"`) {
			t.Error("page two must offer page 1, never a page 3")
		}
	}
	// A page beyond the end clamps to the last page.
	if status, body, _ := post(url.Values{
		"regions": {"10000002"}, "groups": {"456"}, "tiers": {"t1"}, "page": {"9"},
		"securities": {"highsec", "lowsec", "nullsec"},
	}); status != http.StatusOK || !strings.Contains(body, "Page 2 of 2") {
		t.Errorf("beyond-last page: status %d, want page 2 of 2", status)
	}

	// Compressed gas decompresses at the player's gas rate: the group
	// is listed, and ticking the gas root compares the vapour — its
	// one-unit output rounds down to zero at the default 95% rate.
	if _, body := get(""); !strings.Contains(body, "Fixture Compressed Vapours") || !strings.Contains(body, ">Compressed Gas<") {
		t.Error("the picker must list compressed gas and its group")
	}
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "regions": {"10000002"}, "groups": {"2814"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "gas_eff": {"95"},
	}); status != http.StatusOK {
		t.Fatalf("gas run: status %d: %.400s", status, body)
	} else if rows := tableBody(t, body); !strings.Contains(rows, "100,000.00") || !strings.Contains(rows, "Value 0 ISK/unit") || strings.Contains(rows, "Tritanium") {
		t.Errorf("gas run must round a single portion down to zero: %.500s", rows)
	}
	// At 100%, the single output survives rounding and is worth 10.
	if status, body, _ := post(url.Values{
		"action": {"apply"}, "regions": {"10000002"}, "groups": {"2814"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "gas_eff": {"100"},
	}); status != http.StatusOK {
		t.Fatalf("gas-rate run: status %d", status)
	} else if rows := tableBody(t, body); !strings.Contains(rows, "Tritanium") || !strings.Contains(rows, "Value 10 ISK/unit") {
		t.Errorf("at 100%% gas the vapour must be worth 10: %.500s", rows)
	}

	// The shared demo account (demo.go allows the page's POSTs):
	// comparisons and source places still work, but the module
	// refuses profile saves and deletes and hides the profile UI,
	// so the sample fleet's rows stay put.
	exec(`UPDATE users SET is_demo = 1 WHERE id = $1`, user.ID)
	app.setDemoUserID(user.ID)
	if status, body, location := post(url.Values{
		"action": {"save"}, "name": {"Demo clobber"}, "regions": {"10000002"},
		"groups": {"54"}, "tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "output_side": {"sell"}, "raw_side": {"sell"},
	}); status != http.StatusOK || location != "" ||
		!strings.Contains(body, "switched off") || strings.Contains(body, `name="name"`) {
		t.Fatalf("demo save: status %d location %q: %.300s", status, location, body)
	}
	if got, err := q.ListReproWatcherProfiles(ctx, user.ID); err != nil || len(got) != 1 || got[0].Name != "My minerals" {
		t.Fatalf("demo save stored profiles = %+v: %v", got, err)
	}
	if status, body, location := post(url.Values{
		"action": {"delete"}, "profile_id": {profileID}, "revision": {"1"},
	}); status != http.StatusOK || location != "" || !strings.Contains(body, "switched off") {
		t.Fatalf("demo delete: status %d location %q: %.300s", status, location, body)
	}
	if _, body, _ := post(url.Values{
		"action": {"add_loc"}, "regions": {"10000042"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
		"new_location": {"Amamake Station"},
	}); !strings.Contains(body, `name="drop_location" value="`+strconv.FormatInt(rwAmamake, 10)) {
		t.Error("the demo should still be able to add a source place")
	}
	exec(`UPDATE users SET is_demo = 0 WHERE id = $1`, user.ID)
	app.setDemoUserID(0)

	// A stale source region is named and skipped outright; the fresh
	// one still carries its valued row.
	exec(`UPDATE market_region_sweeps SET swept_at = $1 WHERE region_id = $2`, now.Add(-2*time.Hour), rwOuter)
	status, body, _ = post(url.Values{
		"action": {"apply"}, "all_regions": {"1"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
	})
	if status != http.StatusOK {
		t.Fatalf("stale-region apply: status %d: %.600s", status, body)
	}
	rows = tableBody(t, body)
	mustContain(t, path+" (stale region) rows", rows, ">5<")
	if strings.Contains(rows, "Metropolis") {
		t.Error("the stale outer region must not keep a row")
	}
	mustContain(t, path+" (stale region)", body, "Metropolis", "no recent book")

	// And a stale benchmark: no Jita-4-4 anchored figure is shown,
	// only the honest note (the Forge is both benchmark and source
	// here, so its rows go with it).
	exec(`UPDATE market_region_sweeps SET swept_at = $1 WHERE region_id = 10000002`, now.Add(-2*time.Hour))
	_, body = get("")
	mustContain(t, path+" (stale Jita)", body, "Jita 4-4 benchmark is stale")
	_, book = get(orders + "sell&security=highsec")
	mustContain(t, "stale book", book, `"orders":[]`)

	// The location feed serves stations and structures in one shape.
	{
		req := httptest.NewRequest(http.MethodGet, path+"locations?q=Jita", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "60003760") {
			t.Fatalf("suggest: status %d body %.200s", rec.Code, rec.Body.String())
		}
	}

	// Deleting on the current revision works; the profile then 404s.
	profiles, err = q.ListReproWatcherProfiles(ctx, user.ID)
	if err != nil || len(profiles) != 1 {
		t.Fatalf("profiles before delete = %+v: %v", profiles, err)
	}
	if status, _, location := post(url.Values{
		"action": {"delete"}, "profile_id": {profileID}, "revision": {strconv.FormatInt(profiles[0].Revision, 10)},
	}); status != http.StatusSeeOther || location != path {
		t.Fatalf("delete: status %d location %q", status, location)
	}
	if status, _ := getPage(t, app, cookie, path+"?profile="+profileID); status != http.StatusNotFound {
		t.Errorf("deleted profile: status %d, want 404", status)
	}

	// The whole session — every run, the picker lookup, every profile
	// write — answered from stored rows: nothing left the building.
	if n := transport.calls.Load(); n != 0 {
		t.Errorf("%d ESI calls during the session, want none", n)
	}
}
