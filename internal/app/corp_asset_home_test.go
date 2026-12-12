package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestCorpHomeAmounts(t *testing.T) {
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
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, "esi-assets.read_corporation_assets.v1 esi-wallet.read_corporation_wallets.v1", ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	assets := `[{"item_id":1,"type_id":34,"location_id":60003760,"location_type":"station","location_flag":"CorpSAG1","quantity":2}]`
	for kind, payload := range map[string]string{
		esi.SnapCorpAssets:  assets,
		esi.SnapCorpWallets: `[{"division":1,"balance":50},{"division":2,"balance":80}]`,
	} {
		if _, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corp, Valid: true}, Kind: kind,
			Payload: payload, FetchedAt: now, CachedUntil: sql.NullTime{Time: now.Add(time.Hour), Valid: true},
		}); err != nil {
			t.Fatal(err)
		}
		app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corp, 0, kind, true, now)
	}
	if err := q.UpsertCorpAssetFold(ctx, db.UpsertCorpAssetFoldParams{CharacterID: ch.CharacterID, CorporationID: corp, PayloadHash: corpAssetPayloadHash(assets), ComputedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []db.InsertCorpAssetLocationValueParams{
		{CharacterID: ch.CharacterID, CorporationID: corp, LocationID: 60003760, LocationType: "station", Division: "1", EstValue: 200, PricedStacks: 1, TotalStacks: 1},
		{CharacterID: ch.CharacterID, CorporationID: corp, LocationID: 60003760, LocationType: "station", Division: "2", EstValue: 500, PricedStacks: 1, TotalStacks: 1},
	} {
		if err := q.InsertCorpAssetLocationValue(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	settings := corpAssetSettings{Enabled: true, Wallets: map[int64]bool{2: true}, Cells: map[int64]map[string]bool{60003760: {"1": true}}}
	if _, err := app.saveCorpAssetSettings(ctx, user.ID, corp, 0, settings); err != nil {
		t.Fatal(err)
	}
	got := app.corpHomeAmounts(ctx, user.ID)
	if got.wallet != 80 || got.assets != 200 || got.priced != 1 || got.stacks != 1 || !got.included || got.incomplete {
		t.Fatalf("amounts %+v", got)
	}
	widget := app.buildNetWorth(ctx, user.ID, nil, nil)
	if widget.totalNow != 280 || widget.walletNow != 80 || widget.assetsNow != 200 || !widget.CorpIncluded {
		t.Fatalf("home totals = %+v", widget)
	}
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corp, 0, esi.SnapCorpAssets, false, now.Add(time.Second))
	got = app.corpHomeAmounts(ctx, user.ID)
	if got.assets != 0 || got.wallet != 80 || !got.incomplete {
		t.Fatalf("revoked assets: %+v", got)
	}
}

func TestCorpAssetFoldTracksSourceAndEmptySnapshots(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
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
	write := func(payload string, at time.Time) {
		t.Helper()
		n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corp, Valid: true},
			Kind: esi.SnapCorpAssets, Payload: payload, FetchedAt: at,
		})
		if err != nil || n != 1 {
			t.Fatalf("write assets: %d %v", n, err)
		}
	}
	write(`[]`, now)
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, corp, 0, esi.SnapCorpAssets, true, now)
	app.refreshCorpAssetValues(ctx, ch, corp)
	params := db.HasCurrentCorpAssetFoldParams{CharacterID: ch.CharacterID, CorporationID: corp}
	if ok, err := q.HasCurrentCorpAssetFold(ctx, params); err != nil || !ok {
		t.Fatalf("empty snapshot fold: %v %v", ok, err)
	}
	write(`[{"item_id":2,"type_id":34,"location_id":60003760,"location_type":"station","location_flag":"CorpSAG1","quantity":2}]`, now.Add(time.Second))
	if ok, err := q.HasCurrentCorpAssetFold(ctx, params); err != nil || ok {
		t.Fatalf("old fold remained current: %v %v", ok, err)
	}
	app.refreshCorpAssetValues(ctx, ch, corp)
	rows, err := q.ListCurrentCorpAssetValues(ctx, db.ListCurrentCorpAssetValuesParams(params))
	if err != nil || len(rows) != 1 || rows[0].TotalItems != 2 {
		t.Fatalf("new fold rows %+v, err %v", rows, err)
	}
}
