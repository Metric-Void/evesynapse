package app

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestCorpAssetInventoryOnAssetsPage(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	const corp int64 = 98000001
	now := time.Now().UTC()
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: ch.CharacterID, CorporationID: corp, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, "esi-assets.read_corporation_assets.v1 esi-corporations.read_divisions.v1", ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES (34,'Tritanium',18),(35,'Pyerite',18),(36,'Mexallon',18)`); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 100, TypeID: 36, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar", Quantity: 1},
	})
	for kind, payload := range map[string]string{
		esi.SnapCorpAssets:    `[{"item_id":1,"type_id":27,"location_id":60003760,"location_type":"station","location_flag":"OfficeFolder","quantity":1},{"item_id":2,"type_id":34,"location_id":1,"location_type":"item","location_flag":"CorpSAG1","quantity":2},{"item_id":3,"type_id":35,"location_id":1,"location_type":"item","location_flag":"CorpSAG2","quantity":4},{"item_id":4,"type_id":34,"location_id":1022734985671,"location_type":"item","location_flag":"CorpSAG1","quantity":3}]`,
		esi.SnapCorpDivisions: `{"hangar":[{"division":1,"name":"Production"}]}`,
		esi.SnapCorpInfo:      `{"name":"Example Corp","ticker":"EX"}`,
	} {
		if _, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corp, Valid: true},
			Kind: kind, Payload: payload, FetchedAt: now,
			CachedUntil: sql.NullTime{Time: now.Add(time.Hour), Valid: true},
		}); err != nil {
			t.Fatal(err)
		}
		app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corp, 0, kind, true, now)
	}
	settings := corpAssetSettings{Enabled: true, Cells: map[int64]map[string]bool{60003760: {"1": true}, 1022734985671: {"1": true}}}
	if _, err := app.saveCorpAssetSettings(ctx, user.ID, corp, 0, settings); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	code, body := getPage(t, app, cookie, "/assets/?scope=corp:98000001&loc=60003760")
	if code != 200 {
		t.Fatalf("corp page status %d", code)
	}
	mustContain(t, "corp inventory", body, "Tritanium", "EX · Production", "All owners", "Structure #1022734985671")
	if strings.Contains(body, "Pyerite") || strings.Contains(body, "Mexallon") {
		t.Fatal("corporation-only scope showed a personal or excluded item")
	}
	_, body = getPage(t, app, cookie, "/assets/?loc=60003760")
	mustContain(t, "mixed inventory", body, "Tritanium", "Mexallon", "EX · Production")
	if strings.Contains(body, "Pyerite") {
		t.Fatal("mixed scope showed an excluded corporate hangar")
	}
	_, body = getPage(t, app, cookie, "/assets/suggest?q=pyer&scope=corp:98000001")
	if strings.Contains(body, "Pyerite") {
		t.Fatal("suggestions exposed an excluded hangar")
	}
	_, body = getPage(t, app, cookie, "/assets/suggest?q=trit&scope=corp:98000001")
	mustContain(t, "corporation suggestions", body, "Tritanium", "EX")
	form := url.Values{"name": {"Corp only"}, "scope": {"corp:98000001"}}
	req := httptest.NewRequest(http.MethodPost, "/assets/filters", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "corp%3A98000001") {
		t.Fatalf("save mixed filter status %d location %q", rec.Code, rec.Header().Get("Location"))
	}
	_, body = getPage(t, app, cookie, "/assets/?scope=corp:98000001")
	mustContain(t, "saved mixed filter", body, "Corp only", "corp%3A98000001")
}
