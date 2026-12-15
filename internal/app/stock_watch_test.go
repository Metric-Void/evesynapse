//go:build !core_only

package app

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestStockWatchMixedProfile(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	u, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, u.ID, fixtureCharA, "Pilot A")
	seedCharacter(t, q, u.ID, fixtureCharB, "Pilot B")
	seedCharacter(t, q, other.ID, 90000003, "Other")
	cookie := sessionCookie(t, app, u.ID, fixtureCharA, "Pilot A")
	outsider := sessionCookie(t, app, other.ID, 90000003, "Other")
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_types (type_id,name) VALUES (34,'Tritanium'),(35,'Pyerite') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1 esi-assets.read_corporation_assets.v1'`); err != nil {
		t.Fatal(err)
	}
	const corp = 98000001
	now := time.Now().UTC()
	for _, ch := range []int64{fixtureCharA, fixtureCharB} {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: ch, CorporationID: corp, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		seedSnapshot(t, q, ch, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
		n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{CharacterID: ch, CorporationID: sql.NullInt64{Int64: corp, Valid: true}, Kind: esi.SnapCorpAssets, FetchedAt: now, Payload: `[
			{"item_id":1,"type_id":27,"location_type":"item","location_id":60003760,"location_flag":"OfficeFolder"},
			{"item_id":2,"type_id":34,"location_type":"item","location_id":1,"location_flag":"CorpSAG3","quantity":400},
			{"item_id":3,"type_id":34,"location_type":"station","location_id":60003760,"location_flag":"CorpHangar4","quantity":900},
			{"item_id":4,"type_id":34,"location_type":"item","location_id":2,"location_flag":"Cargo","quantity":999}
		]`})
		if err != nil || n != 1 {
			t.Fatalf("corp snapshot: %d, %v", n, err)
		}
		app.recordCorpSnapshotAccess(ctx, ch, corp, 0, esi.SnapCorpAssets, true, now)
	}
	seedSnapshot(t, q, fixtureCharA, esi.SnapAssets, `[
		{"item_id":10,"type_id":34,"location_type":"station","location_id":60003760,"location_flag":"Hangar","quantity":250},
		{"item_id":1049873423001,"type_id":60,"location_type":"station","location_id":60003760,"location_flag":"AssetSafety"},
		{"item_id":12,"type_id":34,"location_type":"item","location_id":1049873423001,"location_flag":"Hangar","quantity":700}
	]`)
	seedSnapshot(t, q, fixtureCharB, esi.SnapAssets, `[{"item_id":11,"type_id":34,"location_type":"item","location_id":1049873423002,"location_flag":"Hangar","quantity":150}]`)
	const path = "/industry/stock-watch/"
	var id string
	post := func(want int, action string, f url.Values) {
		t.Helper()
		f.Set("action", action)
		f.Set("profile_id", id)
		if status, body := postForm(t, app, cookie, path, f); status != want {
			t.Fatalf("%s: got %d want %d: %.250s", action, status, want, body)
		}
	}
	post(303, "create", url.Values{"name": {"Materials"}})
	profiles, err := q.ListStockWatchProfiles(ctx, u.ID)
	if err != nil || len(profiles) != 1 {
		t.Fatalf("profiles %v: %v", profiles, err)
	}
	id = strconv.FormatInt(profiles[0].ID, 10)
	if status, body := getPage(t, app, cookie, path); status != 200 ||
		!strings.Contains(body, `href="`+path+`?profile=`+id+`"`) || strings.Contains(body, `id="watch-import-dialog"`) {
		t.Fatal("expected a profile list linking to the separate details page")
	}
	check := func(wants ...string) {
		t.Helper()
		status, body := getPage(t, app, cookie, path+"?profile="+id+"&owner=corporation:98000001")
		for _, want := range wants {
			if status != 200 || !strings.Contains(body, want) {
				t.Fatalf("status %d missing %q: %.350s", status, want, body)
			}
		}
	}
	if status, _ := getPage(t, app, outsider, path+"?profile="+id); status != 404 {
		t.Fatalf("foreign read: %d", status)
	}
	if status, _ := postForm(t, app, outsider, path, url.Values{"action": {"delete"}, "profile_id": {id}}); status != 404 {
		t.Fatalf("foreign delete: %d", status)
	}
	post(303, "target", url.Values{"item": {"Tritanium"}, "qty": {"500"}})
	post(303, "target", url.Values{"type_id": {"34"}, "qty": {"926,640,000"}})
	post(400, "target", url.Values{"type_id": {"34"}, "qty": {"92,66,400"}})
	check(`value="926,640,000"`, "Tritanium\t926640000", `data-fallback-src="/static/img/item.svg"`)
	post(303, "target", url.Values{"type_id": {"34"}, "qty": {"500"}})
	post(400, "add", url.Values{"owner": {"character:90000003"}, "division": {"0"}, "location": {"60003760"}})
	post(400, "add", url.Values{"owner": {"corporation:98000001"}, "division": {"8"}, "location": {"60003760"}})
	post(303, "import", url.Values{"multibuy": {"Tritanium 300\nTritanium\t200"}})
	post(400, "import", url.Values{"multibuy": {"Tritanium 1\nUnknown 20"}})
	check("Tritanium\t1000", "Add a hangar to calculate", "All profiles", `commandfor="watch-import-dialog" command="show-modal"`)
	for _, pilot := range []struct {
		ch  int64
		loc string
	}{{fixtureCharA, "60003760"}, {fixtureCharB, "1049873423002"}} {
		post(303, "add", url.Values{"owner": {"character:" + strconv.FormatInt(pilot.ch, 10)}, "location": {pilot.loc}, "division": {"0"}})
	}
	src := url.Values{"owner": {"corporation:98000001"}, "location": {"60003760"}, "division": {"3"}}
	post(303, "add", src)
	post(400, "add", src)
	check("Tritanium\t200", "Division 3", "over two hours old")
	src.Set("division", "4")
	post(303, "add", src)
	check("Fully stocked", `id="watch-short"></pre>`)
	post(303, "remove", src)
	seedSnapshot(t, q, fixtureCharB, esi.SnapAssets, `[]`)
	check("Tritanium\t350")
	for _, ch := range []int64{fixtureCharA, fixtureCharB} {
		app.recordCorpSnapshotAccess(ctx, ch, corp, 0, esi.SnapCorpAssets, false, now.Add(time.Minute))
	}
	check("Inventory incomplete", `id="watch-short"></pre>`, "Tritanium\t1000")
	src.Set("division", "3")
	post(303, "remove", src)
	post(303, "rename", url.Values{"name": {"Minerals"}})
	check("Minerals", "Tritanium\t750")
	results := make(chan int, 2)
	for range 2 {
		go func() {
			code, _ := postForm(t, app, cookie, path, url.Values{"action": {"import"}, "profile_id": {id}, "multibuy": {"Tritanium 50"}})
			results <- code
		}()
	}
	for range 2 {
		if code := <-results; code != 303 {
			t.Errorf("concurrent import: %d", code)
		}
	}
	check("Tritanium\t1100", "Tritanium\t850")
	post(400, "import", url.Values{"multibuy": {"Pyerite 10\nTritanium 9223372036854775807"}})
	check(`id="watch-targets">Tritanium` + "\t1100</pre>")
	post(303, "drop", url.Values{"type_id": {"34"}})
	check("0 types")
	post(303, "delete", url.Values{})
	if status, _ := getPage(t, app, cookie, path+"?profile="+id); status != 404 {
		t.Fatalf("deleted profile: %d", status)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("unexpected ESI requests: %d", calls)
	}
}
