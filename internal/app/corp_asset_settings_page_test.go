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

func TestCorpAssetSettingsPage(t *testing.T) {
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
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, "esi-assets.read_corporation_assets.v1", ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	if _, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corp, Valid: true}, Kind: esi.SnapCorpAssets,
		Payload:   `[{"item_id":1,"type_id":34,"location_id":60003760,"location_type":"station","location_flag":"CorpSAG1","quantity":1}]`,
		FetchedAt: now, CachedUntil: sql.NullTime{Time: now.Add(time.Hour), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corp, 0, esi.SnapCorpAssets, true, now)
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	code, body := getPage(t, app, cookie, corpAssetSettingsPath)
	if code != http.StatusOK {
		t.Fatalf("GET status %d: %s", code, body)
	}
	mustContain(t, "asset settings", body, `name="enabled"`, `data-cas-column="1"`, `data-cas-row="60003760"`, `name="revision" value="0"`, `data-cards="off" data-nosort`)
	post := func(form url.Values) int {
		req := httptest.NewRequest(http.MethodPost, "/corporations/asset-settings/save", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	form := url.Values{
		"corporation": {"98000001"}, "revision": {"0"}, "enabled": {"on"},
		"wallet": {"2"}, "all_division": {"3"}, "cell": {"60003760:1"},
	}
	if code := post(form); code != http.StatusSeeOther {
		t.Fatalf("POST status %d", code)
	}
	s, rev, err := app.loadCorpAssetSettings(ctx, user.ID, corp)
	if err != nil || rev != 1 || !s.includesWallet(2) ||
		!s.includesHangar(corpAssetPlace{LocationID: 60003760, Division: "1"}) ||
		!s.includesHangar(corpAssetPlace{LocationID: 60003760, Division: "3"}) {
		t.Fatalf("saved settings %+v rev %d err %v", s, rev, err)
	}
	if code := post(form); code != http.StatusConflict {
		t.Fatalf("stale POST status %d", code)
	}
	form.Set("corporation", "98000002")
	if code := post(form); code != http.StatusForbidden {
		t.Fatalf("forged corporation POST status %d", code)
	}
}
