package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"evesynapse/internal/esi"
)

func TestAssetsResolvesStoredItemLocationTypes(t *testing.T) {
	f := newAssetsFixture(t)
	ctx := context.Background()
	const station int64 = 60003760
	const structure int64 = 1044752365771
	const unknown int64 = 1044752365772
	for _, query := range []string{
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (18, 'Mineral', 4)`,
		`INSERT INTO sde_types (type_id, name, group_id) VALUES (34, 'Tritanium', 18)`,
		`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30000142, 'Jita', 10000002, 0.9), (30004759, 'Nullsec', 10000060, -0.01)`,
		`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Fixture Station', 30000142)`,
		`INSERT INTO structure_context (structure_id, owner_corporation_id, system_id, type_id, updated_at) VALUES (1044752365771, 1, 30004759, 0, now())`,
	} {
		if _, err := f.app.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	// Corp structure lists can warm only the place-name cache; that name
	// should be used even when no structure_names record exists.
	f.app.esi.StorePlaceName(structure, "Fixture Refinery")
	seedSnapshot(t, f.q, f.ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 5, LocationID: station, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 34, Quantity: 6, LocationID: structure, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 3, TypeID: 34, Quantity: 7, LocationID: unknown, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 4, TypeID: 34, Quantity: 8, LocationID: 2004, LocationType: "other"},
	})
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	check := func(label string) {
		t.Helper()
		code, body := getPage(t, f.app, cookie, "/assets/")
		if code != http.StatusOK {
			t.Fatalf("%s status %d", label, code)
		}
		mustContain(t, label, body, "Fixture Station", "Fixture Refinery",
			fmt.Sprintf("Structure #%d", unknown), "In space / other",
			`class="sec sec-9 dir-sec">0.9</span>`, `class="sec sec-0 dir-sec">-0.0</span>`)
		if got := strings.Count(body, `<span class="dir-name">In space / other</span>`); got != 1 {
			t.Fatalf("%s: %d unknown locations, want only the genuine other location", label, got)
		}
	}
	check("snapshot fallback")
	f.app.refreshAssetLocationValues(ctx, f.ch)
	check("stored fold")
	_, all := getPage(t, f.app, cookie, "/assets/?loc=all")
	mustContain(t, "all locations row", all, `Mineral · Fixture Refinery</span>`)
	_, search := getPage(t, f.app, cookie, "/assets/?q=tritanium&tab=all")
	mustContain(t, "search location row", search, `Mineral · Fixture Ceo · Fixture Refinery</span>`)
	_, single := getPage(t, f.app, cookie, fmt.Sprintf("/assets/?loc=%d", structure))
	if strings.Contains(single, `Mineral · Fixture Refinery</span>`) {
		t.Fatal("single-location rows should not repeat the location")
	}

	if title := f.app.assetLocationTitle(ctx, structure, "item", map[int64]int64{structure: 34},
		func(int64) string { return "Tritanium" }, nil); title != "Inside: Tritanium" {
		t.Fatalf("known item parent = %q", title)
	}
	var queued int
	if err := f.app.db.QueryRowContext(ctx, `SELECT count(*) FROM structure_names WHERE structure_id = $1`, unknown).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("unresolved structure queue count %d: %v", queued, err)
	}
	if f.calls.calls.Load() != 0 {
		t.Fatal("asset page made outbound requests")
	}
}

func TestAssetOwnerLocation(t *testing.T) {
	if got := assetOwnerLocation("MI-NT · 公用机库", "1DH-SX - OnlyFeed Magnets", true); got != "MI-NT · 1DH-SX - OnlyFeed Magnets · 公用机库" {
		t.Fatal(got)
	}
}

func TestCorpAssetTreeLocationSecurity(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	const structure int64 = 1044752365771
	for _, query := range []string{
		`INSERT INTO sde_types (type_id, name, group_id) VALUES (27, 'Office', 0), (34, 'Tritanium', 18)`,
		`INSERT INTO sde_systems (system_id, name, region_id, security) VALUES (30000142, 'Jita', 10000002, 0.9), (30004759, 'Nullsec', 10000060, -0.01)`,
		`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Fixture Station', 30000142)`,
		`INSERT INTO structure_context (structure_id, owner_corporation_id, system_id, type_id, updated_at) VALUES (1044752365771, 1, 30004759, 0, now())`,
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "CorpSAG1"},
		{ItemID: 2, TypeID: 27, Quantity: 1, LocationID: structure, LocationType: "item", LocationFlag: "OfficeFolder"},
		{ItemID: 3, TypeID: 34, Quantity: 1, LocationID: 2, LocationType: "item", LocationFlag: "CorpSAG1"},
		{ItemID: 4, TypeID: 34, Quantity: 1, LocationID: 1044752365772, LocationType: "item", LocationFlag: "CorpSAG1"},
	})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpStructures, esi.CorpStructures{{StructureID: structure, Name: "Fixture Refinery"}})
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	code, body := getPage(t, app, cookie, "/corporations/assets/")
	if code != http.StatusOK {
		t.Fatalf("corporation assets status %d", code)
	}
	mustContain(t, "corporation assets security", body,
		`class="sec sec-9 dir-sec">0.9</span>`, `class="sec sec-0 dir-sec">-0.0</span>`,
		"Fixture Station", "Fixture Refinery", "Structure #1044752365772")
	if got := strings.Count(body, `class="sec sec-`); got != 2 {
		t.Fatalf("got %d security badges; the unresolved structure must not invent one", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatal("corporation assets page made outbound requests")
	}
}
