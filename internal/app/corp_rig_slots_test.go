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

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// seedObservedCorpSnapshot stores a snapshot as a verified corporation
// observation for corpID (with an allowed access record) so exact rig
// ingestion can read it as an authorized observation.
func seedObservedCorpSnapshot(t *testing.T, q *db.Queries, ch db.Character, corpID int64, kind string, payload any, cachedUntil time.Time) {
	t.Helper()
	ctx := context.Background()
	seedSnapshot(t, q, ch.CharacterID, kind, payload)
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: corpID, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed corporation mapping: %v", err)
	}
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatalf("read corporation mapping: %v", err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: kind, Payload: string(raw),
		FetchedAt: now, CachedUntil: sql.NullTime{Time: cachedUntil, Valid: true},
	})
	if err != nil || n != 1 {
		t.Fatalf("seed verified %s snapshot: n=%d err=%v", kind, n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: corpID,
		MembershipGeneration: mapping.MembershipGeneration, Kind: kind,
		Allowed: true, CheckedAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("seed snapshot access: %v", err)
	}
}

// viewerContext returns a context carrying the signed-in user, matching how
// page and module code reads deps.UserID(ctx) for observed-data authorization.
func viewerContext(t *testing.T, app *Application, userID int64) context.Context {
	t.Helper()
	ctx, err := app.sessions.Load(context.Background(), "")
	if err != nil {
		t.Fatalf("session load: %v", err)
	}
	app.sessions.Put(ctx, sessionUserID, int(userID))
	return ctx
}

func observedRigSlots(t *testing.T, q *db.Queries, structureIDs []int64) []db.ListCorpStructureRigSlotsRow {
	t.Helper()
	rows, err := q.ListCorpStructureRigSlots(context.Background(), structureIDs)
	if err != nil {
		t.Fatalf("list observed rig slots: %v", err)
	}
	return rows
}

type rigSlotRow struct {
	StructureID int64
	CorpID      int64
	Slot        int16
	RigTypeID   int64
}

func assertObservedRigSlots(t *testing.T, q *db.Queries, structureIDs []int64, want []rigSlotRow) {
	t.Helper()
	rows := observedRigSlots(t, q, structureIDs)
	got := make([]rigSlotRow, 0, len(rows))
	for _, r := range rows {
		got = append(got, rigSlotRow{StructureID: r.StructureID, CorpID: r.CorpID, Slot: r.Slot, RigTypeID: r.RigTypeID})
	}
	if len(got) != len(want) {
		t.Fatalf("observed rig slots = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("observed rig slot[%d] = %+v, want %+v (all=%+v)", i, got[i], want[i], got)
		}
	}
}

// TestCorpRigSlotsExactAndIsolated proves exact RigSlot0..2 type IDs are
// retained for tracked corporation refineries/complexes only, scoped to
// the owning corporation, exposed read-only with corp_id, and never
// copied into user-defined facilities or their saved rig fits.
func TestCorpRigSlotsExactAndIsolated(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chA := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	chB := seedCharacter(t, q, user.ID, fixtureCharB, "Fixture B")

	const (
		raitaru  = int64(1035000000401)
		tatara   = int64(1035000000402)
		astrahus = int64(1035000000403)
		foreign  = int64(1035000000404)
		corpBStr = int64(1035000000405)
	)
	future := time.Now().UTC().Add(24 * time.Hour)

	seedObservedCorpSnapshot(t, q, chA, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "Raitaru"},
		{StructureID: tatara, CorporationID: fixtureCorpA, TypeID: 35836, SystemID: 30000142, Name: "Tatara"},
		{StructureID: astrahus, CorporationID: fixtureCorpA, TypeID: 35832, SystemID: 30000142, Name: "Astrahus"},
		// A malformed payload naming another corp's structure must not
		// let its rigs become corpA observations.
		{StructureID: foreign, CorporationID: fixtureCorpB, TypeID: 35825, SystemID: 30000142, Name: "Foreign Raitaru"},
	}, future)
	seedObservedCorpSnapshot(t, q, chA, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 2, TypeID: 37155, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot2", Quantity: 1},
		{ItemID: 3, TypeID: 46496, LocationID: tatara, LocationType: "item", LocationFlag: "RigSlot1", Quantity: 1},
		// Ignored: untracked hull, foreign corp structure, invalid slot,
		// prefix-only flag, wrong flag, and zero type ID.
		{ItemID: 4, TypeID: 37154, LocationID: astrahus, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 5, TypeID: 37154, LocationID: foreign, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 6, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot3", Quantity: 1},
		{ItemID: 7, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot", Quantity: 1},
		{ItemID: 8, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "Cargo", Quantity: 1},
		{ItemID: 9, TypeID: 0, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot1", Quantity: 1},
	}, future)

	// A user-defined facility mapped to the same location and an exact
	// fitting the user saved must remain completely untouched.
	var facilityID int64
	if err := conn.QueryRowContext(ctx, `INSERT INTO user_industry_facilities
		(user_id, name, structure_id, system_id, hull_type_id, activity)
		VALUES ($1, 'Mapped Raitaru', $2, 30000142, 35825, 'manufacturing') RETURNING id`,
		user.ID, raitaru).Scan(&facilityID); err != nil {
		t.Fatalf("seed user facility: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO industry_facility_rigs (facility_id, slot, rig_type_id)
		VALUES ($1, 0, 37146)`, facilityID); err != nil {
		t.Fatalf("seed user facility rig: %v", err)
	}

	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpA)

	allA := []int64{raitaru, tatara, astrahus, foreign}
	wantA := []rigSlotRow{
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154},
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 2, RigTypeID: 37155},
		{StructureID: tatara, CorpID: fixtureCorpA, Slot: 1, RigTypeID: 46496},
	}
	assertObservedRigSlots(t, q, allA, wantA)

	// Another corporation's observations stay separate, even when a
	// character from corpA tries to ingest against corpB.
	seedObservedCorpSnapshot(t, q, chB, fixtureCorpB, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: corpBStr, CorporationID: fixtureCorpB, TypeID: 35825, SystemID: 30000142, Name: "Corp B Raitaru"},
	}, future)
	seedObservedCorpSnapshot(t, q, chB, fixtureCorpB, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 20, TypeID: 43855, LocationID: corpBStr, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, chB, fixtureCorpB)
	assertObservedRigSlots(t, q, []int64{corpBStr}, []rigSlotRow{
		{StructureID: corpBStr, CorpID: fixtureCorpB, Slot: 0, RigTypeID: 43855},
	})
	app.storeCorpIndustryRigs(ctx, chA, fixtureCorpB)
	assertObservedRigSlots(t, q, append(allA, corpBStr), append(append([]rigSlotRow{}, wantA...),
		rigSlotRow{StructureID: corpBStr, CorpID: fixtureCorpB, Slot: 0, RigTypeID: 43855}))

	// The read helper exposes exact slots with corporation provenance for the
	// signed-in owner, with hull and system from the verified snapshot.
	viewer := viewerContext(t, app, user.ID)
	observed := industryfac.ObservedRigSlots(viewer, app, []int64{raitaru, tatara, astrahus, foreign, corpBStr})
	if len(observed) != 4 {
		t.Fatalf("ObservedRigSlots returned %d rows, want 4: %+v", len(observed), observed)
	}
	for _, o := range observed {
		if o.CorpID == fixtureCorpA && (o.StructureID == raitaru || o.StructureID == tatara) {
			continue
		}
		if o.StructureID == corpBStr && o.CorpID == fixtureCorpB {
			continue
		}
		t.Fatalf("unexpected observed slot: %+v", o)
	}

	// Observation ingestion and reads must not mutate user facilities.
	var mode string
	var rigCount, rigType int64
	if err := conn.QueryRowContext(ctx, `SELECT rig_fit_mode FROM user_industry_facilities WHERE id=$1`, facilityID).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "legacy" {
		t.Fatalf("user facility rig_fit_mode = %q, want legacy", mode)
	}
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(rig_type_id), 0) FROM industry_facility_rigs WHERE facility_id=$1`, facilityID).Scan(&rigCount, &rigType); err != nil {
		t.Fatal(err)
	}
	if rigCount != 1 || rigType != 37146 {
		t.Fatalf("user facility rigs changed: count=%d type=%d, want 1/37146", rigCount, rigType)
	}
}

// TestCorpRigSlotsReplaceAndRemove proves a complete snapshot replaces
// changed slots, drops removed rigs, and removes observations for
// structures that disappeared (including an empty structures list).
func TestCorpRigSlotsReplaceAndRemove(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	const (
		raitaru = int64(1035000000411)
		sotiyo  = int64(1035000000412)
	)
	future := time.Now().UTC().Add(24 * time.Hour)
	structures := esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "Raitaru"},
		{StructureID: sotiyo, CorporationID: fixtureCorpA, TypeID: 35827, SystemID: 30000142, Name: "Sotiyo"},
	}
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpStructures, structures, future)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 2, TypeID: 37155, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot1", Quantity: 1},
		{ItemID: 3, TypeID: 37146, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot2", Quantity: 1},
		{ItemID: 4, TypeID: 37147, LocationID: sotiyo, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)
	assertObservedRigSlots(t, q, []int64{raitaru, sotiyo}, []rigSlotRow{
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154},
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 1, RigTypeID: 37155},
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 2, RigTypeID: 37146},
		{StructureID: sotiyo, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37147},
	})

	// Rig change and removal: slot1 emptied, slot0 replaced, Sotiyo rig gone.
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 5, TypeID: 37147, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 6, TypeID: 37146, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot2", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)
	assertObservedRigSlots(t, q, []int64{raitaru, sotiyo}, []rigSlotRow{
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37147},
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 2, RigTypeID: 37146},
	})

	// The Raitaru disappears from the structures snapshot while stale
	// asset rows still mention it: its slots must not survive.
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: sotiyo, CorporationID: fixtureCorpA, TypeID: 35827, SystemID: 30000142, Name: "Sotiyo"},
	}, future)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 7, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
		{ItemID: 8, TypeID: 37146, LocationID: sotiyo, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)
	assertObservedRigSlots(t, q, []int64{raitaru, sotiyo}, []rigSlotRow{
		{StructureID: sotiyo, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37146},
	})

	// An empty, complete structures snapshot removes every observation.
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)
	assertObservedRigSlots(t, q, []int64{raitaru, sotiyo}, nil)
}

// TestCorpRigSlotsRequireAuthorizedSnapshots proves unverified legacy
// snapshots (the pre-provenance/test seed shape) never feed exact slots.
func TestCorpRigSlotsRequireAuthorizedSnapshots(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture A")
	const raitaru = int64(1035000000421)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "Raitaru"},
	})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	})
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)
	assertObservedRigSlots(t, q, []int64{raitaru}, nil)
}

type structuresDeniedTransport struct{}

func (structuresDeniedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	respond := func(status int, body string) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
	path := req.URL.Path
	switch {
	case path == fmt.Sprintf("/characters/%d/", fixtureCharA):
		return respond(http.StatusOK, `{"name":"Fixture Ceo","corporation_id":98000001,"birthday":"2010-01-01T00:00:00Z"}`)
	case path == fmt.Sprintf("/corporations/%d/", fixtureCorpA):
		return respond(http.StatusOK, `{"name":"Fixture Corp","ticker":"FXC","member_count":3,"tax_rate":0.05,"ceo_id":90000001}`)
	case strings.HasSuffix(path, "/structures/"):
		return respond(http.StatusForbidden, `{"error":"forbidden"}`)
	default:
		return respond(http.StatusOK, `[]`)
	}
}

// TestCorpRigSlotsClearedOnStructuresAccessLoss drives the sync flow
// with a stale structures snapshot and an ESI 403: the refusal is
// recorded and the corporation's observed slots are removed, while
// another corporation's slots remain.
func TestCorpRigSlotsClearedOnStructuresAccessLoss(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, structuresDeniedTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	chB := seedCharacter(t, q, user.ID, fixtureCharB, "Fixture B")
	const (
		raitaru  = int64(1035000000431)
		corpBStr = int64(1035000000432)
	)
	future := time.Now().UTC().Add(24 * time.Hour)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: raitaru, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142, Name: "Raitaru"},
	}, future)
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 37154, LocationID: raitaru, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, ch, fixtureCorpA)
	assertObservedRigSlots(t, q, []int64{raitaru}, []rigSlotRow{
		{StructureID: raitaru, CorpID: fixtureCorpA, Slot: 0, RigTypeID: 37154},
	})

	// A second corporation's observation must survive corpA's access loss.
	seedObservedCorpSnapshot(t, q, chB, fixtureCorpB, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: corpBStr, CorporationID: fixtureCorpB, TypeID: 35825, SystemID: 30000142, Name: "Corp B"},
	}, future)
	seedObservedCorpSnapshot(t, q, chB, fixtureCorpB, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 2, TypeID: 37146, LocationID: corpBStr, LocationType: "item", LocationFlag: "RigSlot0", Quantity: 1},
	}, future)
	app.storeCorpIndustryRigs(ctx, chB, fixtureCorpB)
	assertObservedRigSlots(t, q, []int64{corpBStr}, []rigSlotRow{
		{StructureID: corpBStr, CorpID: fixtureCorpB, Slot: 0, RigTypeID: 37146},
	})

	// Make the structures snapshot stale so the next sync pass asks ESI
	// and receives the 403 (no Station Manager/Director access).
	if _, err := conn.ExecContext(ctx, `UPDATE character_snapshots
		SET cached_until = now() - interval '1 hour', fetched_at = now() - interval '2 hours'
		WHERE character_id = $1 AND kind = $2`, ch.CharacterID, esi.SnapCorpStructures); err != nil {
		t.Fatalf("age structures snapshot: %v", err)
	}
	app.refreshCorpSnapshotsFor(ctx, ch, fixtureCorpA, true)

	assertObservedRigSlots(t, q, []int64{raitaru}, nil)
	assertObservedRigSlots(t, q, []int64{corpBStr}, []rigSlotRow{
		{StructureID: corpBStr, CorpID: fixtureCorpB, Slot: 0, RigTypeID: 37146},
	})
}
