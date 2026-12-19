package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

const (
	auditRigScopeStructures = "esi-corporations.read_structures.v1"
	auditRigScopeAssets     = "esi-assets.read_corporation_assets.v1"
)

type auditRigTransport struct {
	denyAssets     bool
	denyStructures bool
}

func (t auditRigTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	respond := func(status int, body string) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}, "Expires": []string{"Wed, 01 Jan 2999 00:00:00 GMT"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
	path := req.URL.Path
	switch {
	case strings.HasSuffix(path, "/assets/") && t.denyAssets:
		return respond(http.StatusForbidden, `{"error":"forbidden"}`)
	case strings.HasSuffix(path, "/structures/") && t.denyStructures:
		return respond(http.StatusForbidden, `{"error":"forbidden"}`)
	case path == fmt.Sprintf("/characters/%d/", fixtureCharA):
		return respond(http.StatusOK, fmt.Sprintf(`{"name":"Fixture Ceo","corporation_id":%d,"birthday":"2010-01-01T00:00:00Z"}`, fixtureCorpA))
	case path == fmt.Sprintf("/characters/%d/", fixtureCharB):
		return respond(http.StatusOK, fmt.Sprintf(`{"name":"Fixture B","corporation_id":%d,"birthday":"2010-01-01T00:00:00Z"}`, fixtureCorpA))
	case strings.HasPrefix(path, "/corporations/") && strings.HasSuffix(path, "/") && strings.Count(path, "/") == 3:
		return respond(http.StatusOK, `{"name":"Fixture Corp","ticker":"FXC","member_count":3,"tax_rate":0.05,"ceo_id":90000001}`)
	case strings.HasSuffix(path, "/assets/names/"):
		return respond(http.StatusOK, `[]`)
	case strings.HasSuffix(path, "/structures/"), strings.HasSuffix(path, "/assets/"):
		return respond(http.StatusOK, `[]`)
	default:
		return respond(http.StatusOK, `[]`)
	}
}

func auditSetScopes(t *testing.T, app *Application, characterID int64, scopes string) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), `UPDATE characters SET scopes = $1 WHERE character_id = $2`, scopes, characterID); err != nil {
		t.Fatalf("set scopes: %v", err)
	}
}

func auditSeedCorpSnapshot(t *testing.T, q *db.Queries, ch db.Character, corpID int64, kind string, payload any, fetchedAt, cachedUntil time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: corpID, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed corporation mapping: %v", err)
	}
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatalf("read corporation mapping: %v", err)
	}
	var raw string
	switch p := payload.(type) {
	case string:
		raw = p
	default:
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: kind, Payload: raw,
		FetchedAt: fetchedAt, CachedUntil: sql.NullTime{Time: cachedUntil, Valid: !cachedUntil.IsZero()},
	})
	if err != nil || n != 1 {
		t.Fatalf("seed verified %s snapshot: n=%d err=%v", kind, n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: corpID,
		MembershipGeneration: mapping.MembershipGeneration, Kind: kind,
		Allowed: true, CheckedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed snapshot access: %v", err)
	}
}

func auditSlotRows(t *testing.T, app *Application, structureIDs ...int64) []auditSlot {
	t.Helper()
	rows, err := app.pool.Query(context.Background(), `
		SELECT structure_id, corp_id, slot, rig_type_id, updated_at
		FROM corp_structure_rig_slots
		WHERE structure_id = ANY($1::bigint[])
		ORDER BY structure_id, slot`, structureIDs)
	if err != nil {
		t.Fatalf("query observed rig slots: %v", err)
	}
	defer rows.Close()
	var out []auditSlot
	for rows.Next() {
		var row auditSlot
		if err := rows.Scan(&row.StructureID, &row.CorpID, &row.Slot, &row.RigTypeID, &row.UpdatedAt); err != nil {
			t.Fatalf("scan observed rig slot: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate observed rig slots: %v", err)
	}
	return out
}

type auditSlot struct {
	StructureID int64
	CorpID      int64
	Slot        int16
	RigTypeID   int64
	UpdatedAt   time.Time
}

func auditSeedObservedCorp(t *testing.T, q *db.Queries, ch db.Character, corpID, structureID int64, rigTypeID int64, at time.Time) {
	t.Helper()
	cache := at.Add(24 * time.Hour)
	auditSeedCorpSnapshot(t, q, ch, corpID, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: structureID, CorporationID: corpID, TypeID: 35825, Name: "Audit Raitaru"},
	}, at, cache)
	auditSeedCorpSnapshot(t, q, ch, corpID, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: structureID + 1, TypeID: rigTypeID, LocationID: structureID, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, at, cache)
}

func auditNewChar(t *testing.T, app *Application, q *db.Queries, userID, characterID int64, name string) db.Character {
	t.Helper()
	ch := seedCharacter(t, q, userID, characterID, name)
	scopes := auditRigScopeStructures + " " + auditRigScopeAssets
	auditSetScopes(t, app, ch.CharacterID, scopes)
	ch.Scopes = scopes
	return ch
}

func auditRequireSlots(t *testing.T, app *Application, structureID int64, want []auditSlot) {
	t.Helper()
	got := auditSlotRows(t, app, structureID)
	if len(got) != len(want) {
		t.Fatalf("observed slots = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].StructureID != want[i].StructureID || got[i].CorpID != want[i].CorpID ||
			got[i].Slot != want[i].Slot || got[i].RigTypeID != want[i].RigTypeID {
			t.Fatalf("observed slot[%d] = %+v, want %+v", i, got[i], want[i])
		}
		if !want[i].UpdatedAt.IsZero() && !got[i].UpdatedAt.Equal(want[i].UpdatedAt) {
			t.Fatalf("observed slot[%d] updated_at = %s, want source stamp %s", i, got[i].UpdatedAt, want[i].UpdatedAt)
		}
	}
}

func TestCorpRigAuditAssetOnly403ClearsAndPreservesOtherReader(t *testing.T) {
	app, _, q := buildCorpTestApp(t, auditRigTransport{denyAssets: true})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const structureID = int64(1035000000901)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	a := auditNewChar(t, app, q, user.ID, fixtureCharA, "A")
	b := auditNewChar(t, app, q, user.ID, fixtureCharB, "B")
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, at)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// B is another valid joint reader: A's asset-only 403 must preserve slots.
	auditSeedObservedCorp(t, q, b, fixtureCorpA, structureID, 37154, at)
	if _, err := app.pool.Exec(ctx, `UPDATE character_snapshots SET cached_until = now() - interval '1 hour'
		WHERE character_id = $1 AND kind = $2`, a.CharacterID, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}
	app.refreshCorpSnapshotsFor(ctx, a, fixtureCorpA, true)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// Once B's assets also lose access there is no valid joint reader left.
	if _, err := app.pool.Exec(ctx, `UPDATE character_snapshots SET cached_until = now() - interval '1 hour'
		WHERE character_id = $1 AND kind = $2`, b.CharacterID, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}
	app.refreshCorpSnapshotsFor(ctx, b, fixtureCorpA, true)
	auditRequireSlots(t, app, structureID, nil)
}

func TestCorpRigAuditRemovedGrantClearsAndPreservesOtherReader(t *testing.T) {
	app, _, q := buildCorpTestApp(t, auditRigTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const structureID = int64(1035000000902)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	a := auditNewChar(t, app, q, user.ID, fixtureCharA, "A")
	b := auditNewChar(t, app, q, user.ID, fixtureCharB, "B")
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, at)
	auditSeedObservedCorp(t, q, b, fixtureCorpA, structureID, 37154, at)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// Removing A's assets grant leaves B as the valid joint reader.
	auditSetScopes(t, app, a.CharacterID, auditRigScopeStructures)
	a.Scopes = auditRigScopeStructures
	app.refreshCorpSnapshotsFor(ctx, a, fixtureCorpA, true)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// Removing B's assets grant leaves no valid joint reader.
	auditSetScopes(t, app, b.CharacterID, auditRigScopeStructures)
	b.Scopes = auditRigScopeStructures
	auditRequireSlots(t, app, structureID, nil)

	// Restoring grants and re-authorizing the same old snapshots cannot
	// resurrect slots removed by cleanup: the source watermark is still
	// ahead of that older pair.
	auditSetScopes(t, app, a.CharacterID, auditRigScopeStructures+" "+auditRigScopeAssets)
	a.Scopes = auditRigScopeStructures + " " + auditRigScopeAssets
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, at)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, nil)

	// A genuinely newer authorized pair restores them.
	newer := at.Add(time.Minute)
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, newer)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: newer}})

	// Removing the grants to an empty scope string is still a revocation
	// (not legacy-unknown) and clears the observations.
	auditSetScopes(t, app, a.CharacterID, "")
	auditRequireSlots(t, app, structureID, nil)
}

func TestCorpRigAuditMembershipAndRoleLossCleanup(t *testing.T) {
	app, _, q := buildCorpTestApp(t, auditRigTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const structureID = int64(1035000000903)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	a := auditNewChar(t, app, q, user.ID, fixtureCharA, "A")
	b := auditNewChar(t, app, q, user.ID, fixtureCharB, "B")
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, at)
	auditSeedObservedCorp(t, q, b, fixtureCorpA, structureID, 37154, at)
	seedSnapshot(t, q, a.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// A loses Director while B remains a valid Director reader: preserve.
	seedSnapshot(t, q, a.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Station_Manager"}})
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// B loses Director too: cleanup removes the observations.
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Station_Manager"}})
	auditRequireSlots(t, app, structureID, nil)

	// Restore both as Directors and ingest a fresh pair; moving A away
	// must preserve while B remains, then moving B away must clear.
	seedSnapshot(t, q, a.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	newer := at.Add(time.Minute)
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, newer)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: newer}})

	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: a.CharacterID, CorporationID: fixtureCorpB, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: newer}})

	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: b.CharacterID, CorporationID: fixtureCorpB, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	auditRequireSlots(t, app, structureID, nil)
}

func TestCorpRigAuditOlderAuthorizedPairCannotResurrect(t *testing.T) {
	app, _, q := buildCorpTestApp(t, auditRigTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const structureID = int64(1035000000904)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	t1, t2, t3, t4, t5 := base, base.Add(1*time.Minute), base.Add(2*time.Minute), base.Add(3*time.Minute), base.Add(4*time.Minute)
	a := auditNewChar(t, app, q, user.ID, fixtureCharA, "A")
	b := auditNewChar(t, app, q, user.ID, fixtureCharB, "B")
	seedSnapshot(t, q, a.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedSnapshot(t, q, b.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})

	// A's newer authorized pair establishes the observations.
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, t3)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: t3}})

	// B's older authorized pair must not replace or resurrect anything.
	auditSeedObservedCorp(t, q, b, fixtureCorpA, structureID, 37147, t1)
	app.storeCorpIndustryRigs(ctx, b, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: t3}})

	// A complete empty newer pair removes all observations and advances
	// the watermark even though no slot row remains.
	auditSeedCorpSnapshot(t, q, a, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{}, t4, t4.Add(24*time.Hour))
	auditSeedCorpSnapshot(t, q, a, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{}, t4, t4.Add(24*time.Hour))
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, nil)

	// B's older authorized pair cannot resurrect slots after the empty
	// replacement either.
	auditSeedObservedCorp(t, q, b, fixtureCorpA, structureID, 37154, t2)
	app.storeCorpIndustryRigs(ctx, b, fixtureCorpA)
	auditRequireSlots(t, app, structureID, nil)

	// A pair newer on one side but older on the other is still rejected.
	c := auditNewChar(t, app, q, user.ID, 90000003, "C")
	seedSnapshot(t, q, c.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	auditSeedCorpSnapshot(t, q, c, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: structureID, CorporationID: fixtureCorpA, TypeID: 35825, Name: "Audit Raitaru"},
	}, t5, t5.Add(24*time.Hour))
	auditSeedCorpSnapshot(t, q, c, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: structureID, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, t1, t1.Add(24*time.Hour))
	app.storeCorpIndustryRigs(ctx, c, fixtureCorpA)
	auditRequireSlots(t, app, structureID, nil)

	// A pair newer on both sides restores valid observations with the
	// real source stamp.
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37147, t5)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37147, UpdatedAt: t5}})
}

func TestCorpRigAuditReplacementRequiresJointAuthorizationAndCompletePayload(t *testing.T) {
	app, _, q := buildCorpTestApp(t, auditRigTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const structureID = int64(1035000000905)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	a := auditNewChar(t, app, q, user.ID, fixtureCharA, "A")
	b := auditNewChar(t, app, q, user.ID, fixtureCharB, "B")
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37154, at)
	auditSeedObservedCorp(t, q, b, fixtureCorpA, structureID, 37154, at)
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// A has a newer pair, but its assets access is denied. B remains a
	// valid reader, so A cannot replace B's preserved observation.
	newer := at.Add(time.Minute)
	auditSeedObservedCorp(t, q, a, fixtureCorpA, structureID, 37147, newer)
	if _, err := app.pool.Exec(ctx, `UPDATE corp_snapshot_access SET allowed = false
		WHERE character_id = $1 AND corporation_id = $2 AND kind = $3`,
		a.CharacterID, fixtureCorpA, esi.SnapCorpAssets); err != nil {
		t.Fatal(err)
	}
	app.storeCorpIndustryRigs(ctx, a, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})

	// A new authorized pair with a null structures payload is malformed,
	// not an empty complete list: it must not clear the existing slots.
	auditSeedCorpSnapshot(t, q, b, fixtureCorpA, esi.SnapCorpStructures, "null", newer, newer.Add(24*time.Hour))
	auditSeedCorpSnapshot(t, q, b, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 10, TypeID: 37147, LocationID: structureID, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, newer, newer.Add(24*time.Hour))
	app.storeCorpIndustryRigs(ctx, b, fixtureCorpA)
	auditRequireSlots(t, app, structureID, []auditSlot{{StructureID: structureID, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154, UpdatedAt: at}})
}
