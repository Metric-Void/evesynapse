package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestPipelineSelectedStockChecksAccountAndSnapshot(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	own := seedCharacter(t, q, user.ID, fixtureCharA, "Own")
	foreign := seedCharacter(t, q, other.ID, fixtureCharB, "Foreign")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=ANY($1::bigint[])`,
		[]int64{own.CharacterID, foreign.CharacterID}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{own.CharacterID, foreign.CharacterID} {
		seedSnapshot(t, q, id, esi.SnapAssets, []esi.Asset{
			{ItemID: id, TypeID: 34, Quantity: 50, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		})
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0),($1,'character',$3,60003760,0)`, user.ID, own.CharacterID, foreign.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedStock(ctx, user.ID, map[int64]bool{34: true})
	if err != nil || got.Complete || len(got.Notes) != 1 || len(got.Lots) != 1 || got.Lots[0].OwnerID != own.CharacterID {
		t.Fatalf("source isolation %+v: %v", got, err)
	}
	if _, err := app.pool.Exec(ctx, `DELETE FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_id=$2`, user.ID, foreign.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err = app.pipelineSelectedStock(ctx, user.ID, map[int64]bool{34: true})
	if err != nil || !got.Complete || len(got.Lots) != 1 {
		t.Fatalf("verified personal stock %+v: %v", got, err)
	}
}

func TestPipelineSelectedStockRequiresVerifiedCorporationAccess(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_corporation_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 50, LocationID: 60003760, LocationType: "station", LocationFlag: "CorpSAG3"},
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'corporation',$2,60003760,3)`, user.ID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedStock(ctx, user.ID, map[int64]bool{34: true})
	if err != nil || got.Complete || len(got.Lots) != 0 {
		t.Fatalf("legacy snapshot accepted %+v: %v", got, err)
	}
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: fixtureCorpA, Valid: true}, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpAssets, FetchedAt: now, Payload: `[{"item_id":1,"type_id":34,"quantity":50,"location_id":60003760,"location_type":"station","location_flag":"CorpSAG3"}]`,
	})
	if err != nil || n != 1 {
		t.Fatalf("verified snapshot %d: %v", n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpAssets, Allowed: true, CheckedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = app.pipelineSelectedStock(ctx, user.ID, map[int64]bool{34: true})
	if err != nil || !got.Complete || len(got.Lots) != 1 || got.Lots[0].Division != 3 {
		t.Fatalf("verified corporation stock %+v: %v", got, err)
	}
}

func TestPipelineHangarsPageValidatesSelections(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 25, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	code, body := getPage(t, app, cookie, "/industry/pipelines/hangars/")
	if code != http.StatusOK || !strings.Contains(body, "Pilot") || !strings.Contains(body, "60003760:0") {
		t.Fatalf("hangars page %d %s", code, body)
	}
	form := url.Values{"revision": {"1"}, "owner_kind": {"character"}, "owner_id": {fmt.Sprint(ch.CharacterID)}, "cell": {"60003760:0"}}
	code, body = postForm(t, app, cookie, "/industry/pipelines/hangars/", form)
	if code != http.StatusSeeOther {
		t.Fatalf("save hangars %d %s", code, body)
	}
	got, err := app.pipelineSelectedStock(ctx, user.ID, map[int64]bool{34: true})
	if err != nil || !got.Complete || len(got.Lots) != 1 || got.Lots[0].Lot.Quantity != 25 {
		t.Fatalf("saved hangar stock %+v: %v", got, err)
	}
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/hangars/", form); code != http.StatusConflict {
		t.Fatalf("stale revision status %d", code)
	}
	form.Set("revision", "2")
	form.Set("cell", "60003761:0")
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/hangars/", form); code != http.StatusBadRequest {
		t.Fatalf("unknown hangar status %d", code)
	}
}

func TestPipelineHangarLotsNestedSelectedAndSafe(t *testing.T) {
	items := []esi.Asset{
		{ItemID: 1, TypeID: 100, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 34, Quantity: 50, LocationID: 1, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 3, TypeID: 34, Quantity: 90, LocationID: 60003760, LocationType: "station", LocationFlag: "AssetSafety"},
		{ItemID: 4, TypeID: 34, Quantity: 10, LocationID: 60003761, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 5, TypeID: 34, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar", IsBlueprintCopy: true},
	}
	lots, err := pipelineHangarLots(42, false, items, map[pipelineHangarKey]bool{{LocationID: 60003760}: true}, map[int64]bool{34: true})
	if err != nil || len(lots) != 1 || lots[0].ItemID != 2 || lots[0].Lot.Quantity != 50 || lots[0].Lot.LocationID != 60003760 {
		t.Fatalf("personal lots %+v: %v", lots, err)
	}
	items[0].LocationID = 2
	if _, err := pipelineHangarLots(42, false, items, nil, nil); err == nil {
		t.Fatal("cyclic asset tree accepted")
	}
}

func TestPipelineHangarLotsCorporateDivision(t *testing.T) {
	items := []esi.Asset{
		{ItemID: 1, TypeID: 27, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "OfficeFolder"},
		{ItemID: 2, TypeID: 100, Quantity: 1, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG3"},
		{ItemID: 3, TypeID: 34, Quantity: 75, LocationID: 2, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 4, TypeID: 34, Quantity: 33, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG4"},
	}
	lots, err := pipelineHangarLots(99, true, items,
		map[pipelineHangarKey]bool{{LocationID: 60003760, Division: 3}: true}, map[int64]bool{34: true})
	if err != nil || len(lots) != 1 || lots[0].ItemID != 3 || lots[0].Division != 3 || lots[0].Lot.Quantity != 75 {
		t.Fatalf("corporate lots %+v: %v", lots, err)
	}
}
