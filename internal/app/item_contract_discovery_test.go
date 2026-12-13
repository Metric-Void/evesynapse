package app

// The item <-> contract discovery loop: the top banner search
// finds contract-only item types (blueprints and reaction
// formulas carry no market group, and the suggestion feed
// must still offer them), every item page links into
// Contract Search filtered to its type, and the contract
// search honors that item_type deep link with an exact type
// match (the name search stays a substring convenience).

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// seedContractOnlySDE plants the type classes that trade only
// through contracts: a published blueprint and a published
// reaction formula (SDE category 9, no market group), plus an
// unpublished blueprint that must stay hidden everywhere.
func seedContractOnlySDE(t *testing.T, conn *sql.DB) {
	t.Helper()
	ctx := context.Background()
	stmts := []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (9, 'Blueprint')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES
		   (960, 'Fixture Blueprints', 9), (961, 'Fixture Reaction Formulas', 9)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
		   (991, 'Kryos Blueprint', 960, 0, 1),
		   (992, 'Kryos Reaction Formula', 961, 0, 1),
		   (993, 'Unreleased Kryos Blueprint', 960, 0, 0)`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed contract-only SDE: %v", err)
		}
	}
}

func TestTopbarSearchFindsContractOnlyTypes(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")
	seedNext1SDE(t, conn)
	seedContractOnlySDE(t, conn)

	hitNames := func(path string) map[string]bool {
		t.Helper()
		names := map[string]bool{}
		for _, h := range getSearchHits(t, app, cookie, path) {
			if h.Kind == "item" {
				names[h.Name] = true
			}
		}
		return names
	}

	// The banner search offers the blueprint and the formula:
	// published category-9 types with no market group.
	items := hitNames("/search.json?q=kryos")
	if !items["Kryos Blueprint"] {
		t.Error("topbar search must find the Kryos Blueprint (contract-only type)")
	}
	if !items["Kryos Reaction Formula"] {
		t.Error("topbar search must find the Kryos Reaction Formula (contract-only type)")
	}
	if items["Unreleased Kryos Blueprint"] {
		t.Error("topbar search must never offer an unpublished type")
	}

	// Ordinary tradeables still answer, and a published
	// non-market type outside category 9 stays out: the floor
	// widened for contract-only blueprints, not for every
	// untradeable row.
	items = hitNames("/search.json?q=tritanium")
	if !items["Tritanium"] {
		t.Error("topbar search lost the ordinary tradeable Tritanium")
	}
	if items["Secret Tritanium"] {
		t.Error("topbar search must still exclude a published non-market type outside the blueprint category")
	}

	// The Items DB suggestion feed shares the 'all' pool: same
	// widening there...
	code, body := getPage(t, app, cookie, "/items/search.json?q=kryos")
	if code != http.StatusOK {
		t.Fatalf("GET items search.json: status %d", code)
	}
	mustContain(t, "items suggest kryos", body, "Kryos Blueprint", "Kryos Reaction Formula")
	if strings.Contains(body, "Unreleased Kryos Blueprint") {
		t.Error("items suggest must never offer an unpublished type")
	}
	// ...but the Market page's pool keeps the market floor
	// alone: contract-only types are not market suggestions.
	code, body = getPage(t, app, cookie, "/items/search.json?q=kryos&pool=market")
	if code != http.StatusOK {
		t.Fatalf("GET items search.json pool=market: status %d", code)
	}
	if strings.Contains(body, "Kryos Blueprint") || strings.Contains(body, "Kryos Reaction Formula") {
		t.Error("market pool must keep the market-group floor: no contract-only types")
	}

	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("handlers made %d outbound calls, want 0", got)
	}
}

func TestItemPageLinksToContractSearch(t *testing.T) {
	transport := &countingTransport{}
	app, conn, _ := buildCorpTestApp(t, transport)
	seedNext1SDE(t, conn)
	seedContractOnlySDE(t, conn)

	// A contract-only type: no market link exists to lean on,
	// so the contract link is the page's trade path.
	code, body := getSwapPage(t, app, nil, "/items/type/991/")
	if code != http.StatusOK {
		t.Fatalf("GET kryos blueprint page: status %d", code)
	}
	mustContain(t, "kryos blueprint page", body,
		"Kryos Blueprint",
		"Not traded on the market",
		`href="/contracts/search/?item_type=991">Find contracts for this item</a>`,
	)

	// A market-traded type carries the contract link beside
	// its market link: the loop closes for every item.
	code, body = getSwapPage(t, app, nil, "/items/type/34/")
	if code != http.StatusOK {
		t.Fatalf("GET tritanium page: status %d", code)
	}
	mustContain(t, "tritanium page", body,
		`href="/market/?type=34">Orders &amp; price history</a>`,
		`href="/contracts/search/?item_type=34">Find contracts for this item</a>`,
	)
}

func TestContractSearchItemTypeFilter(t *testing.T) {
	tr := &openWindowTransport{}
	app, conn, _ := buildCorpTestApp(t, tr)
	seedContractCorpus(t, app, conn)

	// The deep link from the Test Blueprint's item page: both
	// contracts holding that exact type, and nothing else.
	_, body := getAnon(t, app, "/contracts/search/?item_type=9999")
	mustContain(t, "item_type=9999", body,
		"Original For Sale", "Copy For Sale", "Item: Test Blueprint")
	for _, title := range []string{"Cheap Tritanium", "Swap Meet", "Rare Relic", "Half Known"} {
		if strings.Contains(body, title) {
			t.Errorf("item_type=9999 must not match %q", title)
		}
	}

	// Direction rides along, exactly as it does for the name
	// search: offered-only and wanted-only split the two
	// Tritanium contracts.
	_, body = getAnon(t, app, "/contracts/search/?item_type=34")
	mustContain(t, "item_type=34 either", body, "Cheap Tritanium", "Swap Meet")
	_, body = getAnon(t, app, "/contracts/search/?item_type=34&item_dir=offered")
	mustContain(t, "item_type=34 offered", body, "Cheap Tritanium")
	if strings.Contains(body, "Swap Meet") {
		t.Error("offered-only item_type search matched a contract merely wanting the type")
	}
	_, body = getAnon(t, app, "/contracts/search/?item_type=34&item_dir=wanted")
	mustContain(t, "item_type=34 wanted", body, "Swap Meet")
	if strings.Contains(body, "Cheap Tritanium") {
		t.Error("wanted-only item_type search matched a contract merely offering the type")
	}

	// An unknown type id filters to nothing rather than
	// falling back to the whole corpus.
	_, body = getAnon(t, app, "/contracts/search/?item_type=424242")
	for _, title := range []string{"Cheap Tritanium", "Swap Meet", "Original For Sale", "Copy For Sale"} {
		if strings.Contains(body, title) {
			t.Errorf("item_type=424242 must match nothing, found %q", title)
		}
	}
}

func TestItemCanHaveContracts(t *testing.T) {
	cases := []struct {
		name  string
		typ   db.SdeType
		catID int64
		want  bool
	}{
		{"published market mineral", db.SdeType{Published: 1, MarketGroupID: 1857}, 4, true},
		{"published contract-only blueprint", db.SdeType{Published: 1, MarketGroupID: 0}, 9, true},
		{"published non-market ship (AT/titan)", db.SdeType{Published: 1, MarketGroupID: 0}, 6, true},
		{"published player structure", db.SdeType{Published: 1, MarketGroupID: 0}, 65, true},
		{"published celestial container on market", db.SdeType{Published: 1, MarketGroupID: 448}, 2, true},
		{"published celestial stargate", db.SdeType{Published: 1, MarketGroupID: 0}, 2, false},
		{"published frozen corpse (biomass)", db.SdeType{Published: 1, GroupID: 14, MarketGroupID: 0}, 2, true},
		{"published environment effect", db.SdeType{Published: 1, MarketGroupID: 0}, 53, false},
		{"published NPC entity stronghold", db.SdeType{Published: 1, MarketGroupID: 0}, 11, false},
		{"published NPC station", db.SdeType{Published: 1, MarketGroupID: 0}, 3, false},
		{"unpublished blueprint", db.SdeType{Published: 0, MarketGroupID: 0}, 9, false},
		{"unpublished market row", db.SdeType{Published: 0, MarketGroupID: 100}, 4, false},
	}
	for _, tc := range cases {
		if got := itemCanHaveContracts(tc.typ, tc.catID); got != tc.want {
			t.Errorf("%s: itemCanHaveContracts = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestItemPageHidesContractsForNonTradableEntities(t *testing.T) {
	transport := &countingTransport{}
	app, conn, _ := buildCorpTestApp(t, transport)
	seedNext1SDE(t, conn)
	seedContractOnlySDE(t, conn)

	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (11, 'Entity')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (1924, 'Stronghold', 11)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (46364, 'Blood Raiders Stronghold', 1924, 0, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed NPC entity SDE: %v", err)
		}
	}

	for _, tc := range []struct {
		path string
		name string
	}{
		{"/items/type/46364/", "Blood Raiders Stronghold"},
		{"/items/type/993/", "Unreleased Kryos Blueprint"},
	} {
		code, body := getSwapPage(t, app, nil, tc.path)
		if code != http.StatusOK {
			t.Fatalf("GET %s: status %d", tc.path, code)
		}
		mustContain(t, tc.path, body, tc.name)
		if strings.Contains(body, "Find contracts for this item") || strings.Contains(body, "/contracts/search/?item_type=") {
			t.Errorf("%s must not render a contract search link", tc.path)
		}
	}
}

func TestKillPageAndKillmailsGateNonItemVictimLinks(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()

	for _, stmt := range []string{
		`INSERT INTO sde_systems (system_id, name, security) VALUES (30000142, 'Jita', 0.9)`,
		`INSERT INTO sde_categories (category_id, name) VALUES (6, 'Ship'), (11, 'Entity')`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (25, 'Frigate', 6), (1924, 'Stronghold', 11)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
		   (587, 'Rifter', 25, 64, 1),
		   (46364, 'Blood Raiders Stronghold', 1924, 0, 1),
		   (2873, '200mm AutoCannon I', 25, 100, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}

	at := time.Now().UTC().Add(-time.Hour)
	ingest := func(id int64, victimChar, shipType int64, items string) {
		t.Helper()
		esi := `{"killmail_id":` + idString(id) + `,"killmail_time":"` + at.Format("2006-01-02T15:04:05Z") + `","solar_system_id":30000142,` +
			`"victim":{"character_id":` + idString(victimChar) + `,"corporation_id":98000101,"ship_type_id":` + idString(shipType) + `,"damage_taken":500,"items":[` + items + `]},` +
			`"attackers":[{"character_id":90000001,"corporation_id":98000201,"ship_type_id":587,"weapon_type_id":2873,"damage_done":500,"final_blow":true}]}`
		frame := `{"killmail_id":` + idString(id) + `,"hash":"h` + idString(id) + `","esi":` + esi + `,` +
			`"zkb":{"locationID":60003760,"totalValue":0,"points":1,"npc":false,"solo":false,"awox":false},"sequence_id":1}`
		if err := app.ingestKillPackage(ctx, []byte(frame)); err != nil {
			t.Fatalf("ingest kill %d: %v", id, err)
		}
	}
	ingest(810001, 9201, 587, `{"item_type_id":2873,"flag":27,"quantity_destroyed":1,"quantity_dropped":0,"singleton":0}`)
	ingest(810002, 0, 46364, ``)

	// Player ship kill: links to /items/type/587/ (not /market/?type=587),
	// and fitted module links to /items/type/2873/.
	code, body := getSwapPage(t, app, nil, "/intel/kill/810001/")
	if code != http.StatusOK {
		t.Fatalf("GET /intel/kill/810001/: status %d", code)
	}
	mustContain(t, "player ship kill", body,
		`<a class="kp-ship-link" href="/items/type/587/">Item details</a>`,
		`<a class="kp-item-link" href="/items/type/2873/">200mm AutoCannon I</a>`,
	)
	if strings.Contains(body, `/market/?type=587`) || strings.Contains(body, `/market/?type=2873`) {
		t.Errorf("player ship kill should link to /items/type/, not /market/?type=")
	}

	// NPC stronghold kill: no "Item details" link at all.
	code, body = getSwapPage(t, app, nil, "/intel/kill/810002/")
	if code != http.StatusOK {
		t.Fatalf("GET /intel/kill/810002/: status %d", code)
	}
	mustContain(t, "stronghold kill", body, "Blood Raiders Stronghold")
	if strings.Contains(body, `class="kp-ship-link"`) || strings.Contains(body, "/items/type/46364/") || strings.Contains(body, "/market/?type=46364") {
		t.Errorf("NPC stronghold kill must not link to item details or market")
	}

	// Character killmails table + inspector: Rifter links, Stronghold stays plain text.
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	seedCharacter(t, q, user.ID, 90000001, "FOB Hunter")
	seedSnapshot(t, q, 90000001, esi.SnapKillmails, []esi.KillmailRef{})
	cookie := sessionCookie(t, app, user.ID, 90000001, "FOB Hunter")
	code, body = getPage(t, app, cookie, "/killmails/?character=90000001&kill=810002")
	if code != http.StatusOK {
		t.Fatalf("GET /killmails/: status %d", code)
	}
	mustContain(t, "killmails page", body,
		`<a href="/items/type/587/">Rifter</a>`,
		"Blood Raiders Stronghold",
	)
	if strings.Contains(body, `/items/type/46364/`) {
		t.Errorf("killmails page must not link NPC entity 46364 to /items/type/46364/")
	}
}
