package app

import (
	"context"
	"net/url"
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

func TestCorporationAssetsItemSearch(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	const jita, amarr int64 = 60003760, 60008494
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id) VALUES
		(24690,'Bistot',18),(62572,'Compressed Bistot',18),
		(62573,'Batch Compressed Bistot II-Grade',18),(34,'Tritanium',18),
		(35,'Pyerite',18),(3293,'Small Standard Container',12),
		(9001,'Lif',25),(9002,'Amplifier',25),(9003,'LIF',25)`); err != nil {
		t.Fatal(err)
	}
	assets := []esi.Asset{
		{ItemID: 101, TypeID: 24690, Quantity: 100, LocationID: jita, LocationType: "station", LocationFlag: "CorpSAG1"},
		{ItemID: 102, TypeID: 34, Quantity: 500, LocationID: jita, LocationType: "station", LocationFlag: "CorpSAG1"},
		{ItemID: 103, TypeID: 35, Quantity: 700, LocationID: jita, LocationType: "station", LocationFlag: "CorpSAG2"},
		{ItemID: 200, TypeID: 3293, Quantity: 1, IsSingleton: true, LocationID: amarr, LocationType: "station", LocationFlag: "CorpSAG1"},
		{ItemID: 201, TypeID: 62572, Quantity: 50, LocationID: 200, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 202, TypeID: 34, Quantity: 10, LocationID: 200, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 104, TypeID: 9001, Quantity: 1, LocationID: jita, LocationType: "station", LocationFlag: "CorpSAG1"},
		{ItemID: 105, TypeID: 9002, Quantity: 1, LocationID: jita, LocationType: "station", LocationFlag: "CorpSAG1"},
		{ItemID: 106, TypeID: 9003, Quantity: 1, LocationID: jita, LocationType: "station", LocationFlag: "CorpSAG1"},
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpAssets, assets)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpDivisions, esi.CorpDivisions{Hangar: []esi.CorpDivision{
		{Division: 1, Name: "Ore Bay"}, {Division: 2, Name: "Minerals"},
	}})
	if err := q.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: 200, Name: "Ore Crate"}); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	page := func(query string) string {
		t.Helper()
		code, body := getPage(t, app, cookie, "/corporations/assets/?character=90000001"+query)
		if code != 200 {
			t.Fatalf("status %d for %s", code, query)
		}
		return body
	}

	// Case-insensitive substring matching across a division and a
	// container: only the divisions holding Bistot survive.
	body := page("&q=BISTOT")
	mustContain(t, "uppercase search", body, "Ore Bay", "Ore Crate", "q=BISTOT", "2 matching stacks", "2 locations")
	if strings.Count(body, ">Minerals<") != 0 {
		t.Fatal("division with no matching item survived the search")
	}
	if strings.Contains(body, `id="ca-table"`) {
		t.Fatal("search results landed on unchecked contents")
	}

	// A division lists direct matching stacks only, with its matching
	// count and the query preserved in its links.
	body = page("&q=BISTOT&loc=60003760-1")
	mustContain(t, "division contents", body, "1 matching stack", "Bistot", "q=BISTOT")
	if strings.Contains(body, "Tritanium") {
		t.Fatal("non-matching item shown in filtered division")
	}

	// A renamed container matches by its own name, keeps its branch,
	// and its interior stays searchable by item name.
	body = page("&q=ore&loc=60008494-1")
	mustContain(t, "renamed container", body, "Ore Crate", "1 matching stack")
	body = page("&q=compressed&loc=item-200")
	mustContain(t, "container interior", body, "Compressed Bistot")
	if strings.Contains(body, "Tritanium") {
		t.Fatal("non-matching interior item shown")
	}

	// Selecting a branch hidden by the search shows no contents.
	body = page("&q=BISTOT&loc=60003760-2")
	mustContain(t, "hidden pick", body, "Select a division or container")
	if strings.Contains(body, `id="ca-table"`) {
		t.Fatal("hidden branch still rendered its contents")
	}

	// No matches: a plain result, not the "owns no assets" gate.
	body = page("&q=zzz")
	mustContain(t, "empty search", body, "No items match “zzz”", "Nothing is shown", "Clear search")
	if strings.Contains(body, "data-asset-tree") {
		t.Fatal("empty search still rendered the tree")
	}

	// Plain search is an insensitive substring: "lif" also finds
	// Amplifier. Regex mode is the user's pattern, case-sensitive unless
	// they ask otherwise.
	body = page("&q=lif&loc=60003760-1")
	mustContain(t, "plain substring", body, "3 matching stacks", "Lif", "LIF", "Amplifier")

	body = page("&re=1&q=" + url.QueryEscape("^Lif$") + "&loc=60003760-1")
	mustContain(t, "regex anchors", body, "1 matching stack", "Lif", "re=1")
	if strings.Contains(body, "Amplifier") || strings.Contains(body, ">LIF<") {
		t.Fatal("case-sensitive regex matched another name")
	}

	body = page("&re=1&q=" + url.QueryEscape("(?i)^lif$") + "&loc=60003760-1")
	mustContain(t, "regex inline flag", body, "2 matching stacks", "Lif", "LIF")
	if strings.Contains(body, "Amplifier") {
		t.Fatal("case-insensitive regex matched a substring")
	}

	body = page("&re=1&q=" + url.QueryEscape("["))
	mustContain(t, "invalid regex", body, "Invalid regular expression", "Clear search")
	if strings.Contains(body, "data-asset-tree") {
		t.Fatal("invalid regex still rendered the tree")
	}

	// Clear keeps regex mode selected for the next pattern.
	mustContain(t, "regex clear link", page("&re=1&q=lif&loc=60003760-1"),
		`&amp;loc=60003760-1&amp;re=1`)

	// Clear drops the query but keeps the character, the pick, and regex mode.
	mustContain(t, "clear link", page("&q=BISTOT&loc=60003760-1"),
		`href="/corporations/assets/?character=90000001&amp;loc=60003760-1"`)

	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("asset search made %d outbound calls", calls)
	}
}
