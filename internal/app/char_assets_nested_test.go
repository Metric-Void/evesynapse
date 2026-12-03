package app

// The character Assets page: a ship's contents ride the ship's row
// and its inspector rather than filing as rows of their own; a
// container's contents are matrix rows that say which container
// they are in; the search covers the whole account and says whose
// each hit is and what it is inside; and the search box suggests
// only what the account owns.

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

const (
	nestStation  = int64(60003760)
	nestStationB = int64(60008494)
	typeLoki     = int64(29990)
	typeBox      = int64(3467)
	typeAmmo     = int64(210)
	typeTrit     = int64(34)
	typeRifter   = int64(587)
)

// assetsFixture is an app with one account and its first character.
type assetsFixture struct {
	app    *Application
	q      *db.Queries
	userID int64
	ch     db.Character
	calls  *countingTransport
}

func newAssetsFixture(t *testing.T) *assetsFixture {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &assetsFixture{app: app, q: q, userID: user.ID, calls: transport,
		ch: seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")}
}

// seedAssetGroups gives the fixture types their SDE groups, the
// ship detection among them (category 6).
func seedAssetGroups(t *testing.T, f *assetsFixture) {
	t.Helper()
	if _, err := f.app.db.ExecContext(context.Background(),
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES
			(963, 'Strategic Cruiser', 6), (340, 'Secure Cargo Container', 2),
			(18, 'Mineral', 4), (385, 'Heavy Missile', 8), (25, 'Frigate', 6)`); err != nil {
		t.Fatalf("seed groups: %v", err)
	}
}

// seedNestedAssets gives Fixture Ceo a Loki docked in Jita holding
// ammunition and a container (which holds Tritanium), plus loose
// Tritanium in the same station; and Fixture Alt a Rifter and some
// Tritanium in Amarr.
func seedNestedAssets(t *testing.T, f *assetsFixture) {
	t.Helper()
	if _, err := f.app.db.ExecContext(context.Background(),
		`INSERT INTO sde_types (type_id, name, group_id) VALUES
			(29990, 'Loki', 963), (3467, 'Small Secure Container', 340), (210, 'Scourge Heavy Missile', 385),
			(34, 'Tritanium', 18), (587, 'Rifter', 25)`); err != nil {
		t.Fatalf("seed types: %v", err)
	}
	f.app.esi.StorePlaceName(nestStation, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")
	f.app.esi.StorePlaceName(nestStationB, "Amarr VIII (Oris) - Emperor Family Academy")

	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 104, TypeID: typeTrit, Quantity: 5000, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 100, TypeID: typeLoki, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 101, TypeID: typeAmmo, Quantity: 500, LocationID: 100, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 102, TypeID: typeBox, Quantity: 1, IsSingleton: true, LocationID: 100, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 103, TypeID: typeTrit, Quantity: 1000, LocationID: 102, LocationType: "item", LocationFlag: "Unlocked"},
	})
	alt := seedCharacter(t, f.q, f.userID, fixtureCharB, "Fixture Alt")
	seedSnapshot(t, f.q, alt.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 200, TypeID: typeTrit, Quantity: 10, LocationID: nestStationB, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 201, TypeID: typeRifter, Quantity: 1, IsSingleton: true, LocationID: nestStationB, LocationType: "station", LocationFlag: "Hangar"},
	})
}

func TestAssetsMatrixFilesShipsAndCans(t *testing.T) {
	f := newAssetsFixture(t)
	seedNestedAssets(t, f)
	seedAssetGroups(t, f)
	// One more container, this one top-level in the same station,
	// holding Tritanium: the card and drill-in case. (The seeded
	// container sits in the Loki's cargo, so it is ship's cargo,
	// not a station can.)
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 104, TypeID: typeTrit, Quantity: 5000, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 100, TypeID: typeLoki, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 101, TypeID: typeAmmo, Quantity: 500, LocationID: 100, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 102, TypeID: typeBox, Quantity: 1, IsSingleton: true, LocationID: 100, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 103, TypeID: typeTrit, Quantity: 1000, LocationID: 102, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 105, TypeID: typeBox, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 106, TypeID: typeTrit, Quantity: 250, LocationID: 105, LocationType: "item", LocationFlag: "Unlocked"},
	})
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	code, body := getPage(t, f.app, cookie, "/assets/?character=90000001&scope=90000001")
	if code != http.StatusOK {
		t.Fatalf("GET /assets/ = %d", code)
	}
	// One place: the station. No place is named for a ship or a
	// container of its own.
	if strings.Contains(body, "Inside: ") {
		t.Fatal("a ship or container is still shown as a location of its own")
	}
	mustContain(t, "/assets/", body,
		"Jita IV - Moon 4 - Caldari Navy Assembly Plant",
		"6753 items · 1 locations",
		// No prices are seeded, so every stack says so instead of
		// reading as worth zero.
		"7 unpriced",
		// The Loki's loadout chips: everything inside it, and its
		// two cargo stacks (the ammunition and the container).
		"⊞ 3 inside",
		"+2 Cargo",
		// The top-level container is a card, and its Tritanium is
		// a row in the matrix.
		"1 stack · no price",
		// The strip's grid and the name each card carries.
		`id="assets-cangrid"`,
		`data-name="Small Secure Container`,
		// The strip's expander control, labelled with the count;
		// the script only reveals it when the cans overflow the
		// compact strip.
		`id="assets-cantoggle"`,
		"Show all 1 container",
	)
	// The ship comes before the loose stack it outweighs in the
	// reading order (with no prices, the name breaks the tie).
	loki, loose := strings.Index(body, ">Loki<"), strings.Index(body, ">5,000<")
	if loki < 0 || loose < 0 || loki > loose {
		t.Fatalf("the Loki (at %d) should come before the loose Tritanium (at %d)", loki, loose)
	}
	// What is inside the ship is not a matrix row: the ammunition
	// rides the ship's row, and shows in its inspector instead.
	if strings.Contains(body, "Scourge Heavy Missile") {
		t.Fatal("a ship's cargo is listed as a matrix row of its own")
	}
	_, body = getPage(t, f.app, cookie, "/assets/?scope=90000001&ship=100")
	mustContain(t, "inspector", body,
		"Scourge Heavy Missile",
		"Cargo, Drone Bay and Fuel",
		"Hull + fitted estimate",
		"Open in fitting tool",
		"[Loki, Loki]",
	)
}

// TestAssetsScopeSelectorChecklist pins the character scope
// control: a button naming the current selection over a
// checklist panel whose search field (in app.js) matches each
// row's data-name or data-tags; every row is a link to the
// scope with that character toggled, so a pick applies at
// once; the scope parameter is a set of character IDs, or
// none for the empty scope.
func TestAssetsScopeSelectorChecklist(t *testing.T) {
	f := newAssetsFixture(t)
	seedNestedAssets(t, f)
	seedAssetGroups(t, f)
	// A third character, so a two-character set is a real subset.
	seedCharacter(t, f.q, f.userID, 90000003, "Fixture Third")
	setCharTags(t, f.app, fixtureCharB, "indy, scout")
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	// The default view: all characters, every row ticked, the
	// alt's tags on its row, and each row toggling itself out.
	_, body := getPage(t, f.app, cookie, "/assets/")
	mustContain(t, "scope selector", body,
		`data-assetscope`,
		`<span class="asset-scope-label">All characters</span>`,
		`data-assetscope-q`,
		`data-name="Fixture Ceo"`,
		`data-name="Fixture Alt" data-tags="indy, scout"`,
		// Toggling the CEO out of "all" leaves the other two.
		`<a class="charselector-option asset-scope-row on" href="/assets/?scope=90000002,90000003" data-name="Fixture Ceo" data-tags="" data-id="90000001">`,
		// Toggling the third character out leaves CEO and alt
		// (the set is written in account order: alt, CEO, third).
		`href="/assets/?scope=90000002,90000001"`,
		// The All row is a link like the rest: from all
		// characters it unselects into the empty scope. Each
		// row's Only link scopes to that character alone.
		`<a class="charselector-option asset-scope-all on" href="/assets/?scope=none" data-assetscope-allrow>`,
		`<a class="asset-scope-only" href="/assets/?scope=90000002" data-assetscope-only>Only</a>`,
	)

	// A set scope: the button names the pair, the page shows
	// only their places, and the unticked row's link completes
	// the set back to all.
	_, body = getPage(t, f.app, cookie, "/assets/?scope=90000001,90000002")
	mustContain(t, "scope set", body,
		`<span class="asset-scope-label">Fixture Alt, Fixture Ceo</span>`,
		// The unticked row completes the set, which reads as all.
		`<a class="charselector-option asset-scope-row" href="/assets/" data-name="Fixture Third" data-tags="" data-id="90000003">`,
		"Jita IV - Moon 4 - Caldari Navy Assembly Plant",
	)
	// A saved quick filter keeps the set it was saved under:
	// its chip links back to the same scope.
	code, _, _ := doReq(t, f.app, http.MethodPost, "/assets/filters", url.Values{
		"name":  {"Pair"},
		"scope": {"90000001,90000002"},
	}, cookie)
	if code != http.StatusSeeOther {
		t.Fatalf("save filter = %d", code)
	}
	_, body = getPage(t, f.app, cookie, "/assets/")
	mustContain(t, "saved filter scope", body,
		`<a class="fchip" href="/assets/?scope=90000002,90000001">Pair</a>`)

	// One character: the button names them, and only their
	// place is on the page.
	_, body = getPage(t, f.app, cookie, "/assets/?scope=90000002")
	mustContain(t, "scope one", body,
		`<span class="asset-scope-label">Fixture Alt</span>`,
		"Amarr VIII (Oris) - Emperor Family Academy",
	)
	if strings.Contains(body, "Jita IV - Moon 4") {
		t.Fatal("a one-character scope still shows another character's place")
	}

	// A set naming the whole account reads back as all.
	_, body = getPage(t, f.app, cookie, "/assets/?scope=90000001,90000002,90000003")
	mustContain(t, "scope full set", body,
		`<span class="asset-scope-label">All characters</span>`)

	// The empty scope: nobody is ticked, the button says so,
	// the All row links back to all, and toggling one row out
	// of empty scopes to that character alone.
	_, body = getPage(t, f.app, cookie, "/assets/?scope=none")
	mustContain(t, "scope none", body,
		`<span class="asset-scope-label">No characters</span>`,
		`<a class="charselector-option asset-scope-all" href="/assets/" data-assetscope-allrow>`,
		`<a class="charselector-option asset-scope-row" href="/assets/?scope=90000001" data-name="Fixture Ceo" data-tags="" data-id="90000001">`,
	)
}

func TestAssetSearchCoversTheAccountAndSaysWhere(t *testing.T) {
	f := newAssetsFixture(t)
	seedNestedAssets(t, f)
	seedAssetGroups(t, f)
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	code, body := getPage(t, f.app, cookie, "/assets/?q=trit")
	if code != http.StatusOK {
		t.Fatalf("search = %d", code)
	}
	mustContain(t, "search", body,
		`3 stacks matching "trit" across 2 characters`,
		// Each hit says whose it is, where it is, and what it is
		// inside: the Tritanium in the container in the Loki is
		// filed under the station.
		"Fixture Alt",
		"in Loki › Small Secure Container",
		"Jita IV - Moon 4 - Caldari Navy Assembly Plant",
		"Amarr VIII (Oris) - Emperor Family Academy",
	)
	if strings.Contains(body, "Inside: ") {
		t.Fatal("a search hit is filed under a ship instead of the station")
	}

	// Follow the search hit for Tritanium inside the container inside the Loki:
	// the link points to the Loki's ship inspector with item 103 highlighted.
	hitRe := regexp.MustCompile(`<tr[^>]*data-sel="([^"]+)"[^>]*>[\s\S]*?in Loki › Small Secure Container`)
	m := hitRe.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("could not find link for Tritanium inside Loki in search results")
	}
	hitHref := html.UnescapeString(m[1])
	if !strings.Contains(hitHref, "ship=100") || !strings.Contains(hitHref, "item=103") {
		t.Fatalf("ship search hit href = %q, want ship=100 and item=103", hitHref)
	}
	code, inspBody := getPage(t, f.app, cookie, hitHref)
	if code != http.StatusOK {
		t.Fatalf("follow hit %s = %d", hitHref, code)
	}
	mustContain(t, "ship inspector from search hit", inspBody,
		"Hull + fitted estimate",
		"Cargo · in Small Secure Container",
		`<div class="modrow on" aria-current="true"><span class="modrow-name"><span class="mq">1000 ×</span> <a href="/items/type/34/">Tritanium</a>`,
	)

	// A direct ?item=103 link without ship= also maps to the Loki inspector.
	code, directBody := getPage(t, f.app, cookie, "/assets/?item=103&loc=all")
	if code != http.StatusOK {
		t.Fatalf("direct item inside ship = %d", code)
	}
	mustContain(t, "direct item inside ship", directBody,
		"Hull + fitted estimate",
		`<div class="modrow on" aria-current="true"><span class="modrow-name"><span class="mq">1000 ×</span> <a href="/items/type/34/">Tritanium</a>`,
	)

	// Ticked, the search is the acting character's alone.
	_, body = getPage(t, f.app, cookie, "/assets/?q=trit&only=1")
	mustContain(t, "search only", body,
		`2 stacks matching "trit" on this character`)
	if strings.Contains(body, "Amarr VIII") {
		t.Fatal("the narrowed search still shows another character's assets")
	}
	_, body = getPage(t, f.app, cookie, "/assets/?q=rifter&only=1")
	mustContain(t, "search only, no hit", body, `No stacks matching "rifter" on this character.`)
}

func TestAssetSuggestionsAreWhatTheAccountOwns(t *testing.T) {
	f := newAssetsFixture(t)
	seedNestedAssets(t, f)
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	suggest := func(query string) []suggestItem {
		t.Helper()
		code, body := getPage(t, f.app, cookie, "/assets/suggest?"+query)
		if code != http.StatusOK {
			t.Fatalf("suggest %s = %d", query, code)
		}
		var rows []suggestItem
		if err := json.Unmarshal([]byte(body), &rows); err != nil {
			t.Fatalf("suggest %s: %v in %q", query, err, body)
		}
		return rows
	}

	// Owned by both characters: says so.
	if rows := suggest("q=trit"); len(rows) != 1 || rows[0].Name != "Tritanium" || rows[0].Label != "2 characters" || rows[0].ID != typeTrit {
		t.Fatalf("trit: %+v", rows)
	}
	// Owned by one: names them. Items inside a ship count as owned.
	if rows := suggest("q=scourge"); len(rows) != 1 || rows[0].Label != "Fixture Ceo" {
		t.Fatalf("scourge: %+v", rows)
	}
	if rows := suggest("q=rif"); len(rows) != 1 || rows[0].Label != "Fixture Alt" {
		t.Fatalf("rif: %+v", rows)
	}
	// Narrowed to the acting character, the alt's Rifter is not offered.
	if rows := suggest("q=rif&only=1"); len(rows) != 0 {
		t.Fatalf("rif, only: %+v", rows)
	}
	if rows := suggest("q=trit&only=1"); len(rows) != 1 || rows[0].Label != "Fixture Ceo" {
		t.Fatalf("trit, only: %+v", rows)
	}
	// Scoped via scope=: suggests only what that scope owns.
	if rows := suggest(fmt.Sprintf("q=rif&scope=%d", fixtureCharA)); len(rows) != 0 {
		t.Fatalf("rif, scope charA: %+v", rows)
	}
	if rows := suggest(fmt.Sprintf("q=rif&scope=%d", fixtureCharB)); len(rows) != 1 || rows[0].Label != "Fixture Alt" {
		t.Fatalf("rif, scope charB: %+v", rows)
	}
	if rows := suggest(fmt.Sprintf("q=scourge&scope=%d", fixtureCharB)); len(rows) != 0 {
		t.Fatalf("scourge, scope charB: %+v", rows)
	}
	if rows := suggest(fmt.Sprintf("q=trit&scope=%d", fixtureCharB)); len(rows) != 1 || rows[0].Label != "Fixture Alt" {
		t.Fatalf("trit, scope charB: %+v", rows)
	}
	if rows := suggest(fmt.Sprintf("q=trit&scope=%d,%d", fixtureCharA, fixtureCharB)); len(rows) != 1 || rows[0].Label != "2 characters" {
		t.Fatalf("trit, scope both: %+v", rows)
	}
	if rows := suggest("q=trit&scope=none"); len(rows) != 0 {
		t.Fatalf("trit, scope none: %+v", rows)
	}
	// Names that start with the query come first; nothing the account
	// does not own is ever offered; one letter is not a query.
	if rows := suggest("q=s"); len(rows) != 0 {
		t.Fatalf("one letter: %+v", rows)
	}
	if rows := suggest("q=sec"); len(rows) != 1 || rows[0].Name != "Small Secure Container" {
		t.Fatalf("sec: %+v", rows)
	}
	if rows := suggest("q=veldspar"); len(rows) != 0 {
		t.Fatalf("something not owned: %+v", rows)
	}
	if got := f.calls.calls.Load(); got != 0 {
		t.Fatalf("%d outbound call(s) from the assets page", got)
	}
}

// TestAssetNestingSurvivesBadData: a snapshot in which two assets
// each claim to be inside the other, or one inside itself, must not
// hang the page.
func TestAssetNestingSurvivesBadData(t *testing.T) {
	f := newAssetsFixture(t)
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: typeTrit, Quantity: 1, LocationID: 2, LocationType: "item"},
		{ItemID: 2, TypeID: typeTrit, Quantity: 1, LocationID: 1, LocationType: "item"},
		{ItemID: 3, TypeID: typeTrit, Quantity: 7, LocationID: 3, LocationType: "item"},
		{ItemID: 4, TypeID: typeTrit, Quantity: 9, LocationID: nestStation, LocationType: "station"},
	})
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	for _, path := range []string{"/assets/?character=90000001", "/assets/?q=type", "/assets/suggest?q=type"} {
		if code, _ := getPage(t, f.app, cookie, path); code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, code)
		}
	}
}

// assetNamesESI stands in for ESI's asset-names call: it records the
// item ids it is asked about and answers with the names it was given.
type assetNamesESI struct {
	status int
	answer string
	asked  [][]int64
}

func (s *assetNamesESI) RoundTrip(req *http.Request) (*http.Response, error) {
	respond := func(code int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/characters/90000001/assets/names/") {
		return respond(http.StatusNotFound, `{"error":"unexpected `+req.Method+" "+req.URL.Path+`"}`)
	}
	var ids []int64
	if err := json.NewDecoder(req.Body).Decode(&ids); err != nil {
		return respond(http.StatusBadRequest, `{"error":"bad body"}`)
	}
	s.asked = append(s.asked, ids)
	return respond(s.status, s.answer)
}

// TestShipsShowTheNamesTheirOwnersGaveThem: the worker asks ESI for
// the names of ships and of anything with contents, once, and the
// page, the search and the suggestions use them.
func TestShipsShowTheNamesTheirOwnersGaveThem(t *testing.T) {
	names := &assetNamesESI{status: http.StatusOK, answer: `[{"item_id":100,"name":"Zoom Zoom"},{"item_id":102,"name":"None"}]`}
	app, _, q := buildCorpTestApp(t, names)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := &assetsFixture{app: app, q: q, userID: user.ID, ch: seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")}
	seedNestedAssets(t, f)
	if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_groups (group_id, name, category_id) VALUES (963, 'Strategic Cruiser', 6), (340, 'Secure Cargo Container', 2), (18, 'Mineral', 4), (385, 'Heavy Missile', 8)`); err != nil {
		t.Fatalf("seed groups: %v", err)
	}

	// Asked about: the Loki (a ship) and the container (it has
	// something inside). Not the ammunition or the Tritanium.
	stored, limited := app.warmCharacterAssetNames(ctx, f.ch)
	if stored != 1 || limited {
		t.Fatalf("stored %d name(s), limited=%v; want 1 (the container has none)", stored, limited)
	}
	if len(names.asked) != 1 || len(names.asked[0]) != 2 || names.asked[0][0] != 100 || names.asked[0][1] != 102 {
		t.Fatalf("asked ESI about %v, want one call for items 100 and 102", names.asked)
	}
	// Nothing new to name: no second call.
	if app.warmCharacterAssetNames(ctx, f.ch); len(names.asked) != 1 {
		t.Fatalf("asked again with nothing new: %v", names.asked)
	}

	cookie := sessionCookie(t, app, f.userID, f.ch.CharacterID, f.ch.Name)
	_, body := getPage(t, app, cookie, "/assets/?character=90000001")
	mustContain(t, "/assets/", body,
		">Zoom Zoom</a> <small>Loki</small>",
		"⊞ 3 inside")
	// The unnamed container keeps its type name: it rides the
	// ship's cargo, so it shows in the ship's inspector.
	_, body = getPage(t, app, cookie, "/assets/?ship=100")
	mustContain(t, "inspector", body, "Small Secure Container")

	// Searching by the given name finds the ship; a hit inside it
	// says so by that name.
	_, body = getPage(t, app, cookie, "/assets/?q=zoom")
	mustContain(t, "search zoom", body, `1 stack matching "zoom"`, ">Zoom Zoom</a> <small>Loki</small>")
	_, body = getPage(t, app, cookie, "/assets/?q=trit&only=1")
	mustContain(t, "search trit", body, "in Zoom Zoom › Small Secure Container")

	_, body = getPage(t, app, cookie, "/assets/suggest?q=zoo")
	var rows []suggestItem
	if err := json.Unmarshal([]byte(body), &rows); err != nil || len(rows) != 1 || rows[0].Name != "Zoom Zoom" || rows[0].Label != "Loki · Fixture Ceo" {
		t.Fatalf("suggest zoo: %+v (%v)", rows, err)
	}
	// Searching by type still finds it.
	_, body = getPage(t, app, cookie, "/assets/?q=loki&only=1")
	mustContain(t, "search loki", body, ">Zoom Zoom</a> <small>Loki</small>")
}

// TestAssetNamesBackOffAfterAFailure: ESI refusing the names call is
// recorded, and the worker does not ask again a minute later.
func TestAssetNamesBackOffAfterAFailure(t *testing.T) {
	names := &assetNamesESI{status: http.StatusNotFound, answer: `{"error":"Invalid IDs in the request"}`}
	app, _, q := buildCorpTestApp(t, names)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := &assetsFixture{app: app, q: q, userID: user.ID, ch: seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")}
	seedNestedAssets(t, f)

	for i := 0; i < 3; i++ {
		if stored, _ := app.warmCharacterAssetNames(ctx, f.ch); stored != 0 {
			t.Fatalf("stored %d name(s) from a refused call", stored)
		}
	}
	if len(names.asked) != 1 {
		t.Fatalf("ESI was asked %d times after refusing; want once, then a wait", len(names.asked))
	}
	// The page is unaffected: the assets render under their type
	// names, and no given name appears.
	cookie := sessionCookie(t, app, f.userID, f.ch.CharacterID, f.ch.Name)
	_, body := getPage(t, app, cookie, "/assets/?character=90000001")
	mustContain(t, "/assets/", body, "Loki", "Scourge Heavy Missile")
	if strings.Contains(body, "Zoom Zoom") {
		t.Fatal("a name ESI refused is shown on the page")
	}
}

// TestAssetInspectorEFTComesFromTheShipsFit: the inspector's EFT
// is the fitting tool's export of the fit read from the asset
// tree: the ship's given name in the header, its fitted modules,
// drones and cargo from the snapshot's flags.
func TestAssetInspectorEFTComesFromTheShipsFit(t *testing.T) {
	f := newAssetsFixture(t)
	ctx := context.Background()
	if _, err := f.app.db.ExecContext(ctx,
		`INSERT INTO sde_types (type_id, name, group_id) VALUES
			(587, 'Rifter', 25), (7001, '200mm AutoCannon II', 55),
			(7002, '1MN Afterburner II', 46), (7003, 'Hobgoblin II', 549),
			(7004, 'Republic Fleet EMP S', 3142)`); err != nil {
		t.Fatalf("seed types: %v", err)
	}
	if _, err := f.app.db.ExecContext(ctx,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (25, 'Frigate', 6)`); err != nil {
		t.Fatalf("seed groups: %v", err)
	}
	f.app.esi.StorePlaceName(nestStation, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 100, TypeID: typeRifter, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 101, TypeID: 7001, Quantity: 1, IsSingleton: true, LocationID: 100, LocationType: "item", LocationFlag: "HiSlot0"},
		{ItemID: 102, TypeID: 7001, Quantity: 1, IsSingleton: true, LocationID: 100, LocationType: "item", LocationFlag: "HiSlot1"},
		{ItemID: 103, TypeID: 7002, Quantity: 1, IsSingleton: true, LocationID: 100, LocationType: "item", LocationFlag: "MedSlot0"},
		{ItemID: 104, TypeID: 7003, Quantity: 2, LocationID: 100, LocationType: "item", LocationFlag: "DroneBay"},
		{ItemID: 105, TypeID: 7004, Quantity: 300, LocationID: 100, LocationType: "item", LocationFlag: "Cargo"},
	})
	if err := f.q.UpsertItemName(ctx, db.UpsertItemNameParams{ItemID: 100, Name: "Vale's Rifter"}); err != nil {
		t.Fatalf("seed item name: %v", err)
	}

	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	code, body := getPage(t, f.app, cookie, "/assets/?ship=100")
	if code != http.StatusOK {
		t.Fatalf("GET inspector = %d", code)
	}
	mustContain(t, "inspector", body,
		// The slot sections group by the snapshot's flags.
		"High Slots",
		"Mid Slots",
		// The EFT block: the exporter's header names the ship by
		// the name its owner gave it, and its lines are the fit.
		// (The apostrophe is HTML-escaped in the page source; the
		// browser and the clipboard both read it as written.)
		"[Rifter, Vale&#39;s Rifter]",
		"200mm AutoCannon II",
		"Hobgoblin II x2",
	)
}

// TestAssetsSortingReversesAndPaginatesFullList verifies that sorting
// toggles ascending/descending across all columns, sorts the entire
// station list before slicing pages, and renders top and bottom
// pagination controls without truncating rows behind "+N more stacks".
func TestAssetsSortingReversesAndPaginatesFullList(t *testing.T) {
	f := newAssetsFixture(t)
	ctx := context.Background()
	if _, err := f.app.db.ExecContext(ctx, `INSERT INTO sde_groups (group_id, name, category_id) VALUES (18, 'Mineral', 4)`); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	f.app.esi.StorePlaceName(nestStation, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")

	// Seed 105 distinct types with distinct unit prices (100 .. 10500 ISK)
	// so page 1 has 100 rows and page 2 has 5 rows.
	assets := make([]esi.Asset, 0, 105)
	for i := 1; i <= 105; i++ {
		tid := int64(50000 + i)
		name := fmt.Sprintf("Widget %03d", i)
		if _, err := f.app.db.ExecContext(ctx,
			`INSERT INTO sde_types (type_id, name, group_id, market_group_id) VALUES ($1, $2, 18, 1)`,
			tid, name); err != nil {
			t.Fatalf("seed type %d: %v", tid, err)
		}
		if _, err := f.app.db.ExecContext(ctx,
			`INSERT INTO sde_type_physics (type_id, volume) VALUES ($1, $2)`,
			tid, float64(i)); err != nil {
			t.Fatalf("seed physics %d: %v", tid, err)
		}
		if _, err := f.app.db.ExecContext(ctx,
			`INSERT INTO market_region_stats (region_id, type_id, typical_sell, best_sell, updated_at, swept_at) VALUES (10000002, $1, $2, $2, NOW(), NOW())`,
			tid, float64(i*100)); err != nil {
			t.Fatalf("seed price %d: %v", tid, err)
		}
		assets = append(assets, esi.Asset{
			ItemID: int64(70000 + i), TypeID: tid, Quantity: int64(106 - i),
			LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar",
		})
	}
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, assets)
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	// Default sort is Est. value descending (item 53 = 5300 * 53 = 280,900 max; item 1 = 100 * 105 = 10,500 min).
	// Wait: i*(106-i) peaks at i=53 (280,900 ISK) and is lowest at i=1 (10,500) and i=105 (10,500).
	code, descP1 := getPage(t, f.app, cookie, "/assets/?scope=90000001")
	if code != http.StatusOK {
		t.Fatalf("GET /assets/ = %d", code)
	}
	mustContain(t, "assets page 1 desc", descP1,
		`id="assets-list-top"`,
		`aria-sort="descending"`,
		`href="/assets/?dir=asc"`,
		`Page 1 of 2`,
		`data-land-target="assets-list-top"`,
		`Widget 053`,
	)
	if strings.Contains(descP1, "Widget 001") {
		t.Error("value-desc page 1 contains the lowest-value stack Widget 001")
	}

	// Clicking Est. value reverses to ascending across the ENTIRE 105-item list,
	// putting Widget 001 on page 1 and Widget 053 on page 2.
	_, ascP1 := getPage(t, f.app, cookie, "/assets/?scope=90000001&dir=asc")
	mustContain(t, "assets page 1 asc", ascP1,
		`aria-sort="ascending"`,
		`href="/assets/" class="srt-on">Est. value</a>`,
		`Page 1 of 2`,
		`Widget 001`,
	)
	if strings.Contains(ascP1, "Widget 053") {
		t.Error("value-asc page 1 still shows highest-value Widget 053 instead of sorting the full list first")
	}

	// Page 2 of ascending sort holds the top 5 stacks including Widget 053.
	_, ascP2 := getPage(t, f.app, cookie, "/assets/?scope=90000001&dir=asc&page=2")
	mustContain(t, "assets page 2 asc", ascP2,
		`Page 2 of 2`,
		`Widget 053`,
	)
	if strings.Contains(ascP2, "Widget 001") {
		t.Error("value-asc page 2 repeats page 1 item Widget 001")
	}

	// Qty sorting also works and reverses cleanly (Widget 001 has qty 105, Widget 105 has qty 1).
	_, qtyAsc := getPage(t, f.app, cookie, "/assets/?scope=90000001&sort=qty&dir=asc")
	mustContain(t, "assets qty asc", qtyAsc, `aria-sort="ascending"`, `Widget 105`)
	if strings.Contains(qtyAsc, "Widget 001") {
		t.Error("qty-asc page 1 should not contain highest-qty Widget 001")
	}
}

// TestAssetsInspectorShowsLinksAndBasicStats verifies that inspecting a
// plain item or module shows Market Details, Item Details, Contracts links,
// and fitting-tool-styled basic stats from the stored item sheet.
func TestAssetsInspectorShowsLinksAndBasicStats(t *testing.T) {
	f := newAssetsFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	stmts := []string{
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (77, 'Shield Hardener', 7), (52, 'Warp Scrambler', 7), (25, 'Frigate', 6)`,
		`INSERT INTO sde_categories (category_id, name) VALUES (7, 'Module'), (6, 'Ship')`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id) VALUES
			(2281, 'Multispectrum Shield Hardener II', 77, 1),
			(448, 'Warp Scrambler II', 52, 1),
			(47732, 'Abyssal Warp Scrambler', 52, 0),
			(47736, 'Gravid Warp Scrambler Mutaplasmid', 52, 1),
			(587, 'Rifter', 25, 1)`,
		`INSERT INTO sde_type_physics (type_id, volume) VALUES (2281, 5), (448, 5), (47732, 5), (587, 2500)`,
		`INSERT INTO sde_units (unit_id, display_name) VALUES (1, 'm'), (105, '%'), (106, 'tf'), (107, 'MW'), (114, 'GJ')`,
		`INSERT INTO sde_attribute_types (attribute_id, name, display_name, unit_id, category_id, high_is_good, published) VALUES
			(6, 'capacitorNeed', 'Activation Cost', 114, 5, 0, 1),
			(50, 'cpu', 'CPU usage', 106, 1, 0, 1),
			(30, 'power', 'Powergrid usage', 107, 1, 0, 1),
			(54, 'maxRange', 'Optimal Range', 1, 6, 1, 1),
			(984, 'emDamageResistanceBonus', 'EM Damage Resistance Bonus', 105, 2, 0, 1),
			(985, 'explosiveDamageResistanceBonus', 'Explosive Damage Resistance Bonus', 105, 2, 0, 1),
			(986, 'kineticDamageResistanceBonus', 'Kinetic Damage Resistance Bonus', 105, 2, 0, 1),
			(987, 'thermalDamageResistanceBonus', 'Thermal Damage Resistance Bonus', 105, 2, 0, 1)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
			(2281, 50, 30), (2281, 30, 1),
			(2281, 984, -32.5), (2281, 985, -32.5), (2281, 986, -32.5), (2281, 987, -32.5),
			(448, 50, 36), (448, 30, 1), (448, 6, 6), (448, 54, 9000)`,
		`INSERT INTO sde_type_effects (type_id, effect_id) VALUES (2281, 13), (448, 13)`,
		`INSERT INTO abyssal_mappings (mutator_type_id, applicable_type_id, resulting_type_id) VALUES (47736, 448, 47732)`,
	}
	for _, stmt := range stmts {
		if _, err := f.app.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v (%s)", err, stmt)
		}
	}
	for _, itemID := range []int64{902, 904} {
		if _, err := f.app.db.ExecContext(ctx, `
			INSERT INTO abyssal_items (
				item_id, type_id, source_type_id, mutator_type_id, created_by,
				attributes, fetched_at, first_seen_at, last_seen_at,
				family, score, percentiles, derived_stats,
				est_value, est_basis, est_scope, est_comps, premium_mult, scored_at
			) VALUES (
				$1, 47732, 448, 47736, 90000001,
				'[{"attribute_id":50,"value":28.85},{"attribute_id":30,"value":1},{"attribute_id":6,"value":7.2},{"attribute_id":54,"value":10450}]',
				$2, $2, $2,
				'warp_scrambler', 0.84, '{"6":0.4,"50":0.92,"54":0.86}', '[]',
				185000000, 'corpus', 'module', 12, 1, $2
			)`, itemID, now); err != nil {
			t.Fatalf("seed abyssal %d: %v", itemID, err)
		}
	}
	f.app.esi.StorePlaceName(nestStation, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 901, TypeID: 2281, Quantity: 2, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 902, TypeID: 47732, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 903, TypeID: 587, Quantity: 1, IsSingleton: true, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 904, TypeID: 47732, Quantity: 1, IsSingleton: true, LocationID: 903, LocationType: "item", LocationFlag: "MedSlot0"},
	})
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	code, body := getPage(t, f.app, cookie, "/assets/?scope=90000001&item=901")
	if code != http.StatusOK {
		t.Fatalf("GET item inspector = %d", code)
	}
	mustContain(t, "item inspector", body,
		`href="/market/?type=2281">Market Details</a>`,
		`href="/items/type/2281/">Item Details</a>`,
		`href="/contracts/search/?item_type=2281">Contracts</a>`,
		`Mid slot`,
		`fit-tip-line k-cpu`,
		`fit-tip-line k-powergrid`,
		`fit-tip-res k-bonus`,
		`data-w="32.5"`,
	)

	// A mutated singleton shows its rolled stats against the base module,
	// links Item Details to the base type, and points Contracts at the family.
	code, abBody := getPage(t, f.app, cookie, "/assets/?scope=90000001&item=902")
	if code != http.StatusOK {
		t.Fatalf("GET abyssal item inspector = %d", code)
	}
	mustContain(t, "abyssal item inspector", abBody,
		`href="/items/type/448/">Item Details</a>`,
		`href="/contracts/search/?family=warp_scrambler">Contracts</a>`,
		`84 / 100`,
		`28.85 tf`,
		`base 36 tf`,
		`10.45 km`,
		`base 9,000 m`,
		`fit-tip-v good`,
		`fit-tip-v bad`,
	)
	if strings.Contains(abBody, `item_type=47732`) {
		t.Error("abyssal contracts link fell back to generic item_type instead of family")
	}

	// A fitted abyssal inside an assembled ship keeps its ItemID and
	// shows its rolled stats and family contracts link in the ship inspector.
	code, shipBody := getPage(t, f.app, cookie, "/assets/?scope=90000001&ship=903")
	if code != http.StatusOK {
		t.Fatalf("GET ship inspector with fitted abyssal = %d", code)
	}
	mustContain(t, "ship inspector fitted abyssal", shipBody,
		`<a href="/items/type/448/">Abyssal Warp Scrambler</a>`,
		`Roll 84/100`,
		`28.85 tf`,
		`base 36 tf`,
		`href="/contracts/search/?family=warp_scrambler"`,
	)

	// The type-level ETag'd sheet JSON stays clean of per-item overlays.
	code, sheetJSON := getPage(t, f.app, cookie, "/items/sheet/448.json")
	if code != http.StatusOK {
		t.Fatalf("GET /items/sheet/448.json = %d", code)
	}
	mustContain(t, "base type sheet JSON", sheetJSON, `9,000 m`)
	if strings.Contains(sheetJSON, `10.45 km`) || strings.Contains(sheetJSON, `28.85 tf`) {
		t.Error("per-item overlay leaked into type-level sheet JSON")
	}
}

// TestAssetsBasisToggleRendersTotals verifies that the Assets page renders
// without error when total value is present in both default Fair Mark mode
// and ?basis=buy Instant cash-out mode.
func TestAssetsBasisToggleRendersTotals(t *testing.T) {
	f := newAssetsFixture(t)
	ctx := context.Background()
	if _, err := f.app.db.ExecContext(ctx, `INSERT INTO sde_types (type_id, name, group_id, market_group_id) VALUES (34, 'Tritanium', 18, 1) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("seed type: %v", err)
	}
	if _, err := f.app.db.ExecContext(ctx, `
		INSERT INTO market_item_prices (
			region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
			h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
			sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
		ask_best, bid_best, ask, bid
		) VALUES (10000002, 34, 4.0, 6.0, 5.0, 4.0, 6.0, 6.0, 4.0, 5.0, 0.5, 0.9, 0.9, 10, 10, 100000, 'high', 'region_microstructure', NOW(), 6.0, 4.0, 6.0, 4.0)
	`); err != nil {
		t.Fatalf("seed price: %v", err)
	}
	f.app.esi.StorePlaceName(nestStation, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")
	seedSnapshot(t, f.q, fixtureCharA, esi.SnapAssets, []esi.Asset{
		{ItemID: 950, TypeID: 34, Quantity: 1000, LocationID: nestStation, LocationType: "station", LocationFlag: "Hangar"},
	})
	f.app.refreshAssetLocationValues(ctx, f.ch)
	cookie := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)

	code, markBody := getPage(t, f.app, cookie, "/assets/?scope=90000001")
	if code != http.StatusOK {
		t.Fatalf("GET /assets/ fair mark = %d", code)
	}
	mustContain(t, "assets fair mark", markBody, "Total fair mark value", "5.00K", "basis=buy")

	code, buyBody := getPage(t, f.app, cookie, "/assets/?scope=90000001&basis=buy")
	if code != http.StatusOK {
		t.Fatalf("GET /assets/?basis=buy = %d", code)
	}
	mustContain(t, "assets instant buy", buyBody, "Instant cash-out value", "4.00K")

	// A fold stored before value_buy existed (0, watermark current) is
	// rebuilt once The Forge's rewrite after the anchor seed ran.
	if _, err := f.app.db.ExecContext(ctx, `UPDATE asset_location_values SET value_buy = 0`); err != nil {
		t.Fatalf("zero value_buy: %v", err)
	}
	valueBuy := func() float64 {
		t.Helper()
		var v float64
		if err := f.app.db.QueryRowContext(ctx, `SELECT SUM(value_buy) FROM asset_location_values`).Scan(&v); err != nil {
			t.Fatalf("read value_buy: %v", err)
		}
		return v
	}
	f.app.maybeRebuildAssetValues(ctx)
	if v := valueBuy(); v != 0 {
		t.Fatalf("value_buy = %v before The Forge's anchored rewrite, want 0", v)
	}
	f.app.markRegionSeeded(ctx, pricingAnchorRewriteKind, defaultMarketRegion)
	f.app.maybeRebuildAssetValues(ctx)
	if v := valueBuy(); v != 4000 {
		t.Errorf("value_buy after the rebuild = %v, want 4000 (1000 x Buy 4)", v)
	}
}
