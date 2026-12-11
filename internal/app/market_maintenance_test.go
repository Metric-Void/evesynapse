//go:build !core_only

package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/marketmaintenance"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

const maintenanceStructure = int64(1049873423001)

type maintenanceESI struct {
	requests []string
	refused  bool
	torn     bool
}

func (s *maintenanceESI) RoundTrip(r *http.Request) (*http.Response, error) {
	response := &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}
	switch r.URL.Path {
	case fmt.Sprintf("/markets/structures/%d/", maintenanceStructure):
		page := r.URL.Query().Get("page")
		s.requests = append(s.requests, r.Header.Get("Authorization")+":"+page)
		if s.refused {
			response.StatusCode = 403
			break
		}
		response.StatusCode = 200
		response.Header.Set("X-Pages", "2")
		modified := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		if page == "2" && s.torn {
			modified = modified.Add(5 * time.Minute)
		}
		response.Header.Set("Last-Modified", modified.Format(http.TimeFormat))
		orderID, price, quantity := 110, 10, 4
		if page == "2" {
			orderID, price, quantity = 120, 11, 7
		}
		response.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(
			`[{"order_id":%d,"type_id":34,"location_id":%d,"price":%d,"volume_remain":%d}]`,
			orderID, maintenanceStructure, price, quantity)))
	case fmt.Sprintf("/universe/structures/%d/", maintenanceStructure):
		response.StatusCode = 200
		response.Body = io.NopCloser(strings.NewReader(`{"name":"Fixture Market","solar_system_id":30000142}`))
	}
	return response, nil
}

func TestMarketMaintenanceProfilesAndBooks(t *testing.T) {
	transport := &maintenanceESI{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id) VALUES (30000142, 'Jita', 10000002)`)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Fixture Station', 30000142)`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES (34, 'Tritanium') ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES (35, 'Pyerite') ON CONFLICT DO NOTHING`)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Market Pilot")
	seedCharacter(t, q, other.ID, fixtureCharB, "Other Pilot")
	exec(`UPDATE characters SET scopes = 'esi-markets.structure_markets.v1 esi-markets.read_character_orders.v1 esi-universe.read_structures.v1'`)
	if err := q.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: fixtureCharA, Kind: esi.SnapOrders, Payload: fmt.Sprintf(
			`[{"order_id":110,"location_id":%d,"type_id":34},{"order_id":210,"location_id":60003760,"type_id":34}]`, maintenanceStructure),
		FetchedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Market Pilot")
	otherCookie := sessionCookie(t, app, other.ID, fixtureCharB, "Other Pilot")
	const path = "/market/maintenance/"
	post := func(want int, form url.Values) {
		t.Helper()
		if status, body := postForm(t, app, cookie, path, form); status != want {
			t.Fatalf("POST %v: status %d, want %d: %.500s", form, status, want, body)
		}
	}
	bodyAt := func(profile string) string {
		t.Helper()
		status, body := getPage(t, app, cookie, path+"?profile="+profile)
		if status != http.StatusOK {
			t.Fatalf("GET status %d: %.500s", status, body)
		}
		return body
	}
	refresh := func() { marketmaintenance.Module.WorkerJobs[0].Start(ctx, app) }
	refresh()
	post(400, url.Values{"action": {"create"}, "name": {"Private Hub"}, "location": {strconv.FormatInt(maintenanceStructure, 10)}, "character_id": {strconv.FormatInt(fixtureCharB, 10)}})
	post(303, url.Values{"action": {"create"}, "name": {"Private Hub"}, "location": {strconv.FormatInt(maintenanceStructure, 10)}, "character_id": {strconv.FormatInt(fixtureCharA, 10)}})
	post(303, url.Values{"action": {"create"}, "name": {"NPC Hub"}, "location": {"Fixture Station"}})
	profiles, err := q.ListMarketMaintenanceProfiles(ctx, user.ID)
	if err != nil || len(profiles) != 2 {
		t.Fatalf("profiles: %+v: %v", profiles, err)
	}
	station, structure := strconv.FormatInt(profiles[0].ID, 10), strconv.FormatInt(profiles[1].ID, 10)
	refresh()
	if len(transport.requests) != 0 {
		t.Fatal("structure fetched without targets")
	}
	for _, profile := range []string{station, structure} {
		post(303, url.Values{"action": {"target"}, "profile_id": {profile}, "type_id": {"34"}, "target_qty": {"20"}})
	}
	if status, _ := postForm(t, app, otherCookie, path, url.Values{"action": {"remove"}, "profile_id": {structure}, "type_id": {"34"}}); status != http.StatusNotFound {
		t.Fatalf("non-owner remove: %d", status)
	}
	if status, _ := getPage(t, app, otherCookie, path+"?profile="+structure); status != http.StatusNotFound {
		t.Fatalf("non-owner read: %d", status)
	}
	mustContain(t, "pending market", bodyAt(structure), "Waiting for the first market refresh")
	refresh()
	if got := strings.Join(transport.requests, ","); got != "Bearer fixture:1,Bearer fixture:2" {
		t.Fatalf("structure requests: %s", got)
	}
	mustContain(t, "lowest local price", bodyAt(structure), "10.00 ISK", "mk-price-ok", "Lowest here")
	book := newHubBook([][]esi.MarketOrder{{
		{OrderID: 210, TypeID: 34, LocationID: 60003760, SystemID: 30000142, Price: 9, VolumeRemain: 5},
		{OrderID: 220, TypeID: 34, LocationID: 60003760, SystemID: 30000142, Price: 8, VolumeRemain: 8},
		{OrderID: 230, TypeID: 34, LocationID: 60003761, SystemID: 30000143, Price: 1, VolumeRemain: 99},
		{OrderID: 240, TypeID: 35, LocationID: 60003760, SystemID: 30000142, Price: 10, VolumeRemain: 5},
	}})
	book.sweptAt = time.Now()
	if err := app.storeMaintenancePublicBooks(ctx, 10000002, book); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "structure market", bodyAt(structure), "Fixture Market",
		`data-sort="2">2 (1/1)<small class="mk-order-units muted">11 units (4/7)</small>`, `<td class="mt-num" data-sort="9">9</td>`,
		"10.00 ISK", "mk-price-warn", "Beaten in system", "Delete profile", "All profiles")
	mustContain(t, "station market", bodyAt(station), "Fixture Station",
		`2 (1/1)<small class="mk-order-units muted">13 units (5/8)</small>`, `<td class="mt-num" data-sort="7">7</td>`,
		"8.00 ISK", "Beaten in station")
	overview := bodyAt("")
	mustContain(t, "profile overview", overview, "Create a profile", "Fixture Station", "Fixture Market",
		"?profile="+structure, "?profile="+station, "11 listed units", "20 target units", "1 item type", "1 below target", "1 undercut")
	if strings.Contains(overview, `class="mk-table"`) || strings.Contains(bodyAt(structure), "Create a profile") {
		t.Fatal("profile overview and detail are not separate")
	}

	multibuy := func(text string) url.Values {
		return url.Values{"action": {"import"}, "profile_id": {station}, "multibuy": {text}}
	}
	if status, _ := postForm(t, app, otherCookie, path, multibuy("Tritanium\t2")); status != http.StatusNotFound {
		t.Fatalf("non-owner import: %d", status)
	}
	post(303, multibuy("Tritanium\t2\r\ntritanium 3\r\n\r\nPyerite\t5"))
	const wantTargets = "<pre id=\"maintenance-export-targets\" hidden>Pyerite\t5\nTritanium\t25</pre>"
	const wantShortfall = "<pre id=\"maintenance-export-shortfall\" hidden>Tritanium\t12</pre>"
	mustContain(t, "export without market data for one type", bodyAt(station), wantTargets, wantShortfall,
		"Items without market data are omitted")

	book.sweptAt = time.Now()
	if err := app.storeMaintenancePublicBooks(ctx, 10000002, book); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "export omits zero shortfall", bodyAt(station), wantTargets, wantShortfall)

	for _, tc := range []struct{ input, message string }{
		{"Tritanium 3\nUnknown item 1", "unknown item"},
		{"Pyerite 2\nTritanium\t9223372036854775807", "make a saved target too large"},
	} {
		code, body := postForm(t, app, cookie, path, multibuy(tc.input))
		if code != http.StatusBadRequest {
			t.Fatalf("invalid Multibuy %q: status %d", tc.input, code)
		}
		mustContain(t, "invalid import leaves all quantities unchanged", body, tc.message, wantTargets, wantShortfall,
			`aria-labelledby="maintenance-import-title" open`)
	}

	due := `UPDATE market_maintenance_books SET next_fetch = now() WHERE character_id <> 0`
	exec(due)
	transport.torn = true
	refresh()
	mustContain(t, "failed refresh keeps previous complete market", bodyAt(structure), "(stale)",
		`11 units</small>`)

	exec(due)
	transport.refused = true
	refresh()
	mustContain(t, "revoked access", bodyAt(structure), "cannot access this market", "Market data unavailable")
	post(303, url.Values{"action": {"delete"}, "profile_id": {structure}})
	if strings.Contains(bodyAt(""), "Private Hub") {
		t.Fatal("deleted profile remains on the overview")
	}
	exec(due)
	requests := len(transport.requests)
	refresh()
	if len(transport.requests) != requests {
		t.Fatal("deleted profile still fetched")
	}
}
