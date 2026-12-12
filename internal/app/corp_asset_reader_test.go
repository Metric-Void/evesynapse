package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestAccountCorpSnapshotReader(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	b := seedCharacter(t, q, user.ID, fixtureCharB, "Accountant")
	outsider := seedCharacter(t, q, other.ID, 90000003, "Other account")
	const corp int64 = 98000001
	now := time.Now().UTC()
	for _, ch := range []db.Character{a, b, outsider} {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: ch.CharacterID, CorporationID: corp, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes = $1 WHERE character_id = $2`, "esi-assets.read_corporation_assets.v1 esi-wallet.read_corporation_wallets.v1", ch.CharacterID); err != nil {
			t.Fatal(err)
		}
	}
	seedSnapshot(t, q, a.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Accountant"}})
	seedSnapshot(t, q, outsider.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	write := func(ch int64, kind string, at time.Time, payload string) {
		t.Helper()
		n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch, CorporationID: sql.NullInt64{Int64: corp, Valid: true}, Kind: kind,
			Payload: payload, FetchedAt: at, CachedUntil: sql.NullTime{Time: at.Add(time.Hour), Valid: true},
		})
		if err != nil || n != 1 {
			t.Fatalf("write: %d %v", n, err)
		}
		if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
			CharacterID: ch, CorporationID: corp, Kind: kind, Allowed: true, CheckedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(a.CharacterID, esi.SnapCorpAssets, now, `[{"item_id":1}]`)
	write(b.CharacterID, esi.SnapCorpAssets, now.Add(time.Second), `[{"item_id":2}]`)
	write(b.CharacterID, esi.SnapCorpWallets, now, `[{"division":1,"balance":42}]`)
	write(outsider.CharacterID, esi.SnapCorpAssets, now.Add(2*time.Second), `[{"item_id":3}]`)
	get := func(kind string) accountCorpSnapshot {
		t.Helper()
		snapshot, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, corp, kind)
		if err != nil || !ok {
			t.Fatalf("read %s: ok %v, err %v", kind, ok, err)
		}
		return snapshot
	}
	if got := get(esi.SnapCorpAssets); got.CharacterID != a.CharacterID {
		t.Fatalf("assets reader = %d, want director", got.CharacterID)
	}
	if got := get(esi.SnapCorpWallets); got.CharacterID != b.CharacterID {
		t.Fatalf("wallet reader = %d, want accountant", got.CharacterID)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes = '' WHERE character_id = $1`, a.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, corp, esi.SnapCorpAssets); err != nil || ok {
		t.Fatalf("assets visible without scope: ok %v, err %v", ok, err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE characters SET scopes = $1 WHERE character_id = $2`, "esi-assets.read_corporation_assets.v1", a.CharacterID); err != nil {
		t.Fatal(err)
	}
	app.recordCorpSnapshotAccess(ctx, a.CharacterID, corp, 0, esi.SnapCorpAssets, false, now.Add(3*time.Second))
	if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, corp, esi.SnapCorpAssets); err != nil || ok {
		t.Fatalf("refused assets: ok %v, err %v", ok, err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: b.CharacterID, CorporationID: corp + 1, UpdatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: b.CharacterID, CorporationID: corp, UpdatedAt: now.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := app.accountCorpSnapshotFor(ctx, user.ID, corp, esi.SnapCorpWallets); err != nil || ok {
		t.Fatalf("old wallet revived after move: ok %v, err %v", ok, err)
	}
	// A request started before both moves must not revive the old payload
	// even though the character is back in the same corporation.
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: b.CharacterID, CorporationID: sql.NullInt64{Int64: corp, Valid: true},
		MembershipGeneration: 0, Kind: esi.SnapCorpWallets, Payload: `[]`,
		FetchedAt: now.Add(3 * time.Minute),
	})
	if err != nil || n != 0 {
		t.Fatalf("stale in-flight write: rows %d, err %v", n, err)
	}
}
