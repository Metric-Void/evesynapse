package app

import (
	"context"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestCorporationAssetsLocationTree(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	alt := seedCharacter(t, q, user.ID, fixtureCharB, "Alt with another structure list")
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES
		(27,'Office',0),(587,'Rifter',25),(34,'Tritanium',18),(35,'Pyerite',18),
		(36,'Mexallon',18),(37,'Isogen',18),(38,'Nocxium',18),(3293,'Small Standard Container',12)`); err != nil {
		t.Fatal(err)
	}
	const structure = 1022734985671
	const altStructure = 1022734985672 // named only in the alt's snapshot
	const unnamedStructure = 1022734985673
	asset := func(id, typ, loc int64, flag string, singleton bool) esi.Asset {
		return esi.Asset{ItemID: id, TypeID: typ, LocationID: loc, LocationType: "item", LocationFlag: flag, Quantity: 1, IsSingleton: singleton}
	}
	// Place children before their parents as ESI does not guarantee order.
	items := []esi.Asset{
		asset(11, 35, 9, "Unlocked", false),
		asset(12, 36, 10, "Locked", false),
		asset(10, 3293, 9, "Unlocked", true),
		asset(9, 3293, 8, "CorpSAG1", true),
		asset(13, 34, 8, "CorpSAG1", false),
		asset(14, 37, 8, "CorpSAG2", false),
		asset(15, 38, structure, "CorpDeliveries", false),
		asset(16, 38, structure, "CorporationGoalDeliveries", false),
		asset(17, 587, 8, "CorpSAG1", true),
		asset(18, 38, 17, "Cargo", false),
		asset(19, 38, 7777, "Unknown", false),
		asset(20, 3293, 8, "CorpSAG2", true),
		asset(8, 27, structure, "OfficeFolder", true),
		{ItemID: 21, TypeID: 34, LocationID: altStructure, LocationType: "structure", LocationFlag: "CorpSAG1", Quantity: 5},
		{ItemID: 22, TypeID: 34, LocationID: unnamedStructure, LocationType: "structure", LocationFlag: "CorpSAG1", Quantity: 6},
	}
	if err := q.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: 9, Name: "Materials Box"}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpAssets, items)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpStructures, esi.CorpStructures{{StructureID: structure, Name: "Fixture Refinery"}})
	seedSnapshot(t, q, alt.CharacterID, esi.SnapCorpStructures, esi.CorpStructures{{StructureID: altStructure, Name: "Alt Named Structure"}})
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpDivisions, esi.CorpDivisions{Hangar: []esi.CorpDivision{{Division: 1, Name: "Production"}}})
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	base := "/corporations/assets/?character=90000001&loc="
	for _, tc := range []struct {
		loc       string
		want      []string
		forbidden []string
	}{
		{"1022734985671", []string{"Fixture Refinery", "Division 1 — Production", "Division 2", ">Delivery<", ">Projects<", "Materials Box", "Small Standard Container #10", "Small Standard Container #20", "Unresolved location #7777", "Other / Unresolved", "Select a division or container", "Alt Named Structure", "Structure #1022734985673", `data-keep-scroll="corp-assets-directory"`}, []string{`id="ca-table"`, "Rifter", "Tritanium", "Inside:"}},
		{"1022734985671-1", []string{`id="ca-table"`, "Tritanium", "Rifter", "loc=item-17"}, []string{"Pyerite", "Mexallon", "Nocxium", "Isogen"}},
		{"item-9", []string{`id="ca-table"`, "Pyerite", "Materials Box", "loc=item-10"}, []string{"Tritanium", "Mexallon", "Rifter"}},
		{"10", []string{`id="ca-table"`, "Mexallon"}, []string{"Pyerite", "Tritanium"}},
		{"item-20", []string{"Small Standard Container #20", "No items here."}, []string{`id="ca-table"`}},
		{"1022734985671-delivery", []string{"Nocxium"}, []string{"Tritanium"}},
		{"1022734985671-projects", []string{"Nocxium"}, []string{"Tritanium"}},
		{"7777-other", []string{"Nocxium"}, []string{"Tritanium"}},
	} {
		t.Run(tc.loc, func(t *testing.T) {
			code, body := getPage(t, app, cookie, base+tc.loc)
			if code != 200 {
				t.Fatalf("status %d", code)
			}
			mustContain(t, base+tc.loc, body, tc.want...)
			for _, unwanted := range tc.forbidden {
				if strings.Contains(body, unwanted) {
					t.Errorf("unexpected %q", unwanted)
				}
			}
		})
	}
	// A structure no linked corporation names is queued for the
	// worker's resolver instead of staying permanently unresolved.
	var queued int
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM structure_names WHERE structure_id = $1`, unnamedStructure).Scan(&queued); err != nil {
		t.Fatalf("read structure queue: %v", err)
	}
	if queued != 1 {
		t.Fatalf("unresolved structure queued %d times, want 1", queued)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("asset pages made %d outbound calls", calls)
	}
}
