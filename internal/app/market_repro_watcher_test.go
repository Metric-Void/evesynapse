//go:build !core_only

package app

// The Repro Watcher (/market/repro-watcher/): raw mineral quotes from
// the stored top book ranked against a fixed Jita 4-4 reprocessing
// benchmark, with saved profiles behind optimistic revisions.

import (
	"context"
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
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge'), ($1, 'Metropolis')`, rwOuter)
	exec(`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES
		(30000142, 'Jita', 10000002, 0.9), (30041154, 'Amamake', $1, 0.0)`, rwOuter)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES
		(60003760, 'Jita IV - Moon 4 - Caldari Navy Assembly Plant', 30000142),
		($1, 'Amamake Station', 30041154)`, rwAmamake)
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
	exec(`INSERT INTO market_region_sweeps (region_id, swept_at) VALUES (10000002, $1), ($2, $1)`, now, rwOuter)
	// The Jita 4-4 benchmark: Tritanium sells at 10 (its highest buy
	// is 9); the fixture ore buys at 10 there for the courier percent.
	// The unpublished dregs carry a 5,000-ISK sell order — a price
	// that must never reach the value, because the type is off-market.
	exec(`INSERT INTO market_station_stats (location_id, region_id, type_id, best_sell, best_buy, updated_at) VALUES
		(60003760, 10000002, $1, 10, 9, $3),
		(60003760, 10000002, $2, 12, 10, $3),
		(60003760, 10000002, $6, 5000, 0, $3),
		($4, $5, $2, 6, 5, $3)`, rwTrit, rwVeldspar, now, rwAmamake, rwOuter, rwDregs)
	// Region top books: the ore sells at 8 in the Forge (buy 7) and
	// at 6 in Usmoli (buy 5).
	exec(`INSERT INTO market_book_orders (region_id, type_id, is_buy_order, rank, price, location_id) VALUES
		(10000002, $1, 0, 0, 8, 60003760), (10000002, $1, 1, 0, 7, 60003760),
		($2, $1, 0, 0, 6, $3), ($2, $1, 1, 0, 5, $3),
		(10000002, $4, 0, 0, 5, 60003760), (10000002, $4, 1, 0, 4, 60003760)`,
		rwVeldspar, rwOuter, rwAmamake, rwDregOre)

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Repro Pilot")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Repro Pilot")
	const path = "/market/repro-watcher/"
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
		app.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String(), rec.Header().Get("Location")
	}

	// The default run: The Forge with the asteroid family ticked (the
	// ore lives in group 54) at the default 90.6% ore rate, no tax or
	// courier. The lot yields 906 Tritanium per 1,000 units, worth
	// 9.06 ISK per input unit at Jita's 10-ISK sell; profit is 9.06
	// minus the raw sell of 8, so 1.06. The second ore's only output
	// is unpublished (no market group): its lingering 5,000-ISK Jita
	// ask is no value at all, so that ore values at zero and is flagged.
	_, body := get("")
	mustContain(t, path, body, "Fixture Veldspar", "The Forge", ">9.06<", ">1.06<")
	mustContain(t, path+" (off-market output)", body,
		"Fixture Compressed Dreg Ore", "not on the market, zero value", "unpriced output")
	if strings.Contains(tableBody(t, body), "Metropolis") {
		t.Error("the default run is Forge-only and must not rank the outer region")
	}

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
	mustContain(t, path+" (all regions)", body, "-0.5", "-2.5")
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
	mustContain(t, path+" (tax run)", body, ">4.9<")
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

	// Adding a source place from the form's box (exact NPC name, no
	// JS): Usmoli's own station joins the search, and the Forge book
	// already covers Jita.
	status, body, _ = post(url.Values{
		"action": {"add_loc"}, "regions": {"10000042"}, "groups": {"54"},
		"tiers": {"t1"}, "securities": {"highsec", "lowsec", "nullsec"}, "ore_eff": {"50"}, "scrap_eff": {"50"}, "output_side": {"sell"}, "raw_side": {"sell"},
		"new_location": {"Amamake Station"},
	})
	if status != http.StatusOK || !strings.Contains(body, `name="drop_location" value="`+strconv.FormatInt(rwAmamake, 10)) {
		t.Fatalf("add_loc: status %d chip missing: %.800s", status, body)
	}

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
