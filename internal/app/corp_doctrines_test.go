package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fit"
	"evesynapse/internal/standing"
)

// savedFit stores a fit for an account, as the fitting tool would.
func (f *notifyFixture) savedFit(userID int64, name string, ship int64, public bool, tags string) int64 {
	f.t.Helper()
	now := time.Now().UTC()
	row, err := f.q.CreateLocalFitting(f.ctx, db.CreateLocalFittingParams{
		UserID: userID, Name: name, ShipTypeID: ship, IsPublic: public, CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"` + name + `","tags":[` + tags + `],"shipTypeId":` + strconv.FormatInt(ship, 10) + `,"items":[{"typeId":2048,"qty":1}],"charges":{}}`,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return row.ID
}

func (f *notifyFixture) doctrines(corp int64) []db.Doctrine {
	f.t.Helper()
	rows, err := f.q.ListDoctrinesForOwner(f.ctx, db.ListDoctrinesForOwnerParams{OwnerKind: ownerCorporation, OwnerID: corp})
	if err != nil {
		f.t.Fatal(err)
	}
	return rows
}

// TestDoctrines: a corporation's doctrines are kept by its directors
// and whoever they hand it to, read by its members and nobody else;
// fits are copied in from saved and public fits; an op names one; the
// corporate fits page lists only doctrine fits and the public fits page
// only public ones.
func TestDoctrines(t *testing.T) {
	f := newNotifyFixture(t)
	director := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	f.joinCorp(f.ch.CharacterID, discordCorp, "Director")
	mate, _ := f.q.CreateUser(f.ctx)
	seedCharacter(t, f.q, mate.ID, fixtureCharB, "Fixture Mate")
	f.joinCorp(fixtureCharB, discordCorp, "Accountant")
	member := sessionCookie(t, f.app, mate.ID, fixtureCharB, "Fixture Mate")
	other, _ := f.q.CreateUser(f.ctx)
	seedCharacter(t, f.q, other.ID, 90000003, "Fixture Stranger")
	f.joinCorp(90000003, discordOtherCorp, "Director")
	stranger := sessionCookie(t, f.app, other.ID, 90000003, "Fixture Stranger")

	mine := f.savedFit(f.userID, "Fleet Guardian", 11987, false, `"logi"`)
	theirs := f.savedFit(other.ID, "Secret Loki", 29990, false, ``)
	public := f.savedFit(other.ID, "Public Rifter", 587, true, `"frigate"`)

	// Only a keeper makes a doctrine, and only for their own corporation.
	create := url.Values{"corporation": {"98000001"}, "name": {" Shield   Lokis "}, "category": {"Stratop"}, "tags": {"shield, t3c, Shield"}}
	f.post(member, "/doctrines/create", create)
	f.post(stranger, "/doctrines/create", create)
	if len(f.doctrines(discordCorp)) != 0 {
		t.Fatal("somebody who does not keep the corporation's doctrines made one")
	}
	f.post(director, "/doctrines/create", create)
	f.post(director, "/doctrines/create", url.Values{"corporation": {"98000001"}, "name": {"shield lokis"}})
	made := f.doctrines(discordCorp)
	if len(made) != 1 || made[0].Name != "Shield Lokis" || made[0].Tags != "shield,t3c" {
		t.Fatalf("doctrines %+v, want the one, tidied", made)
	}
	d := made[0]
	page := doctrineURL(d.ID)

	// Fits: the keeper's own, a public one, never somebody's private one.
	add := page + "/fits/add"
	f.post(director, add, url.Values{"fit": {strconv.FormatInt(mine, 10)}, "fleet_role": {"Logistics"}, "note": {"anchor on the FC"}})
	f.post(director, add, url.Values{"fit": {strconv.FormatInt(theirs, 10)}})
	f.post(director, add, url.Values{"public": {strconv.FormatInt(theirs, 10)}})
	f.post(director, add, url.Values{"public": {strconv.FormatInt(public, 10)}, "fleet_role": {"nonsense"}})
	f.post(member, add, url.Values{"public": {strconv.FormatInt(public, 10)}})
	fits, _ := f.q.ListDoctrineFits(f.ctx, []int64{d.ID})
	if len(fits) != 2 || fits[0].Name != "Fleet Guardian" || fits[0].FleetRole != "Logistics" || fits[1].Name != "Public Rifter" || fits[1].FleetRole != "" {
		t.Fatalf("doctrine fits %+v", fits)
	}
	if in, _ := f.q.DoctrineHasShip(f.ctx, db.DoctrineHasShipParams{DoctrineID: d.ID, ShipTypeID: 11987}); !in {
		t.Fatal("the doctrine does not know its own ship")
	}

	// Members read it; the fitting tool opens its fits for them; outsiders get neither.
	_, body := getPage(t, f.app, member, page)
	mustContain(t, "doctrine page for a member", body, "Shield Lokis", "Fleet Guardian", "anchor on the FC", "/fittings/?doctrine="+strconv.FormatInt(fits[0].ID, 10))
	if strings.Contains(body, "Keep this doctrine") {
		t.Fatal("a member is offered the keeper's controls")
	}
	if _, body = getPage(t, f.app, stranger, page); strings.Contains(body, "Fleet Guardian") {
		t.Fatal("an outsider reads another corporation's doctrine")
	}
	if doc, ok := f.app.doctrineFitDoc(f.ctx, mate.ID, fits[0].ID); !ok || doc.ShipTypeID != 11987 {
		t.Fatalf("a member cannot open the doctrine's fit: %+v", doc)
	}
	if _, ok := f.app.doctrineFitDoc(f.ctx, other.ID, fits[0].ID); ok {
		t.Fatal("an outsider can open another corporation's doctrine fit")
	}

	// The list finds a doctrine by its fits' ships, its category and its tags.
	for _, query := range []string{"", "?q=guardian", "?category=stratop", "?tag=T3C"} {
		_, body = getPage(t, f.app, member, doctrinesPath+query)
		mustContain(t, "doctrines list "+query, body, `<a href="`+page+`">Shield Lokis</a>`)
	}
	if _, body = getPage(t, f.app, member, doctrinesPath+"?tag=armor"); strings.Contains(body, `<a href="`+page+`">`) {
		t.Fatal("a doctrine is listed under a tag it does not have")
	}

	// Corporate fits: the doctrines' fits only, by tag and doctrine, for members only.
	browse := func(cookie *http.Cookie, address string) string {
		_, body := getPage(t, f.app, cookie, address)
		return body
	}
	corporate := browse(member, doctrineFitsPath)
	mustContain(t, "corporate fits", corporate, "Fleet Guardian", "Public Rifter", `<a href="`+page+`">Shield Lokis</a>`)
	if strings.Contains(corporate, "Fixture Stranger") || strings.Contains(corporate, "Secret Loki") {
		t.Fatal("corporate fits lists a public fit's author, or a private fit")
	}
	for query, want := range map[string][2]string{
		"?tag=frigate": {"Public Rifter", "Fleet Guardian"},
		"?tag=LOGI":    {"Fleet Guardian", "Public Rifter"},
		"?q=guardian":  {"Fleet Guardian", "Public Rifter"},
		"?doctrine=" + strconv.FormatInt(d.ID+1000, 10): {"No fit matches", "\">Fleet Guardian</a>"},
	} {
		body := browse(member, doctrineFitsPath+query)
		if !strings.Contains(body, want[0]) || strings.Contains(body, want[1]) {
			t.Fatalf("corporate fits %s: want %q without %q", query, want[0], want[1])
		}
	}
	if body := browse(stranger, doctrineFitsPath); strings.Contains(body, "Fleet Guardian") || strings.Contains(body, "Public Rifter") {
		t.Fatal("corporate fits shows an outsider another corporation's fits")
	}

	// Public fits: everyone's public fits and nothing else, by name and tag.
	public0 := browse(member, publicFitsPath)
	mustContain(t, "public fits", public0, "Public Rifter", "Fixture Stranger", "/fittings/?public="+strconv.FormatInt(public, 10))
	if strings.Contains(public0, "Fleet Guardian") || strings.Contains(public0, "Secret Loki") || strings.Contains(public0, "Shield Lokis") {
		t.Fatal("public fits lists a corporate fit, a doctrine, or a private fit")
	}
	mustContain(t, "public fits by tag", browse(member, publicFitsPath+"?tag=FRIGATE"), "Public Rifter")
	if strings.Contains(browse(member, publicFitsPath+"?tag=logi"), "Public Rifter") || strings.Contains(browse(member, publicFitsPath+"?q=loki"), "Public Rifter") {
		t.Fatal("public fits ignores its filters")
	}
	mustContain(t, "public fits for their owner", browse(stranger, publicFitsPath), "Public Rifter", "/fittings/?local="+strconv.FormatInt(public, 10))

	// Only a keeper who came from a doctrine gets the add buttons, on either page.
	chosen := "?for=" + strconv.FormatInt(d.ID, 10)
	if strings.Contains(browse(member, doctrineFitsPath+chosen)+browse(member, publicFitsPath+chosen), "/fits/add") {
		t.Fatal("a member is offered the add-to-doctrine buttons")
	}
	mustContain(t, "corporate fits for a keeper", browse(director, doctrineFitsPath+chosen), page+"/fits/add", `name="copy"`)
	mustContain(t, "public fits for a keeper", browse(director, publicFitsPath+chosen), page+"/fits/add", `name="public"`)
	// A keeper's own public fit adds as one of their saved fits, and the
	// browser keeps the doctrine in its address, so after one add the
	// next can follow.
	ownPublic := f.savedFit(f.userID, "Keeper Rifter", 587, true, ``)
	mustContain(t, "own public fit for a keeper", browse(director, publicFitsPath+chosen), `name="fit" value="`+strconv.FormatInt(ownPublic, 10)+`"`)
	if _, back := f.post(director, add, url.Values{"fit": {strconv.FormatInt(ownPublic, 10)}, "next": {publicFitsPath + chosen}}); back != publicFitsPath+chosen {
		t.Fatalf("adding a public fit went back to %q, want the browser still choosing for the doctrine", back)
	}
	added, _ := f.q.ListDoctrineFits(f.ctx, []int64{d.ID})
	found := false
	for _, df := range added {
		if df.Name == "Keeper Rifter" {
			found = true
			f.post(director, page+"/fits/"+strconv.FormatInt(df.ID, 10)+"/remove", url.Values{})
		}
	}
	if !found {
		t.Fatal("the keeper's own public fit was not added to the doctrine")
	}

	// Doctrine boosts for the fitting tool: a fit loading a burst
	// charge gives that boost, to the corporation's members only.
	for _, stmt := range []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (42526, 'Fixture Shield Command Burst II', 1770, 1, 1)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES (42526, 604, 1774)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (42832, 'Fixture Shield Harmonizing Charge', 1774, 1, 1)`,
	} {
		if _, err := f.app.db.ExecContext(f.ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	fit.ResetBurstData()
	booster := f.savedFit(f.userID, "Fleet Claymore", 22468, false, ``)
	if _, err := f.app.db.ExecContext(f.ctx, `UPDATE local_fittings SET items_json = '{"name":"Fleet Claymore","shipTypeId":22468,"items":[{"typeId":42526,"qty":1}],"charges":{"42526":42832}}' WHERE id = $1`, booster); err != nil {
		t.Fatal(err)
	}
	f.post(director, add, url.Values{"fit": {strconv.FormatInt(booster, 10)}, "fleet_role": {"Booster"}})
	_, body = getPage(t, f.app, member, "/doctrines/boosts.json")
	mustContain(t, "doctrine boosts for a member", body, `"name":"Shield Lokis"`, `"charge":42832`, `"hull":22468`)
	if _, body = getPage(t, f.app, stranger, "/doctrines/boosts.json"); strings.Contains(body, "Shield Lokis") {
		t.Fatal("somebody outside the corporation got its doctrine's boosts")
	}
	withBooster, _ := f.q.ListDoctrineFits(f.ctx, []int64{d.ID})
	for _, df := range withBooster {
		if df.Name == "Fleet Claymore" {
			f.post(director, page+"/fits/"+strconv.FormatInt(df.ID, 10)+"/remove", url.Values{})
		}
	}

	// An op names the doctrine; one of another corporation is refused.
	start := time.Now().UTC().Add(48 * time.Hour).Format(opDateTimeLayout)
	op := url.Values{"title": {"Stratop"}, "owner": {"corporation:98000001"}, "fc": {"90000001"}, "starts_at": {start}, "duration": {"60"}}
	op.Set("doctrine_id", "999999")
	f.post(director, "/fleets/save", op)
	op.Set("doctrine_id", strconv.FormatInt(d.ID, 10))
	f.post(director, "/fleets/save", op)
	ops, _ := f.q.ListOpsForCorporationsBetween(f.ctx, db.ListOpsForCorporationsBetweenParams{
		CorporationIds: []int64{discordCorp}, FromTime: time.Now(), ToTime: time.Now().Add(72 * time.Hour),
	})
	if len(ops) != 1 || ops[0].DoctrineID != d.ID || ops[0].Doctrine != "Shield Lokis" {
		t.Fatalf("ops %+v, want the one naming the doctrine", ops)
	}
	_, body = getPage(t, f.app, member, opURL(ops[0].ID))
	mustContain(t, "op page", body, `<a href="`+page+`">Shield Lokis</a>`, "Doctrine fits", "Fleet Guardian")

	// Handing it on: an accountant keeps doctrines once the director says so.
	f.post(member, "/corporations/settings/save", url.Values{"corporation": {"98000001"}, "doctrines_who": {"eve_role:Accountant"}})
	f.post(member, page+"/save", url.Values{"name": {"Hijacked"}})
	f.post(member, page+"/fits/"+strconv.FormatInt(fits[0].ID, 10)+"/remove", url.Values{})
	f.post(member, page+"/delete", url.Values{})
	if kept := f.doctrines(discordCorp); len(kept) != 1 || kept[0].Name != "Shield Lokis" {
		t.Fatal("a member changed the doctrine, or who keeps it")
	}
	f.post(director, "/corporations/settings/save", url.Values{"corporation": {"98000001"}, "doctrines_who": {"eve_role:Accountant"}})
	f.post(member, page+"/save", url.Values{"name": {"Shield Lokis"}, "category": {"Roam"}})
	f.post(member, page+"/fits/"+strconv.FormatInt(fits[1].ID, 10)+"/remove", url.Values{})
	if kept := f.doctrines(discordCorp); kept[0].Category != "Roam" {
		t.Fatal("an accountant handed the doctrines could not change one")
	}
	if left, _ := f.q.ListDoctrineFits(f.ctx, []int64{d.ID}); len(left) != 1 {
		t.Fatalf("%d fit(s) left, want one", len(left))
	}
	f.post(stranger, page+"/delete", url.Values{})
	f.post(director, page+"/delete", url.Values{})
	if len(f.doctrines(discordCorp)) != 0 {
		t.Fatal("the director could not delete the doctrine")
	}
	if kept, _ := f.q.GetOp(f.ctx, ops[0].ID); kept.Doctrine != "Shield Lokis" {
		t.Fatal("the op lost its doctrine's name when the doctrine was deleted")
	}
}

// TestCommunityDoctrineAccessAndFleetCopy: only who runs a community
// keeps its doctrines, a private one answers like a missing one, a
// public one opens with no sign-in, a pilot's public corporation never
// reads a corporation's doctrine, and a fleet that has started keeps
// the doctrine it flew through a later edit.
func TestCommunityDoctrineAccessAndFleetCopy(t *testing.T) {
	f := newNotifyFixture(t)
	leader := sessionCookie(t, f.app, f.userID, f.ch.CharacterID, f.ch.Name)
	otherUser, _ := f.q.CreateUser(f.ctx)
	seedCharacter(t, f.q, otherUser.ID, fixtureCharB, "Fixture Outsider")
	outsider := sessionCookie(t, f.app, otherUser.ID, fixtureCharB, "Fixture Outsider")
	now := time.Now().UTC()
	community, err := f.q.CreateCommunity(f.ctx, db.CreateCommunityParams{
		Slug: "doctrine-pilots", Name: "Doctrine Pilots", JoinPolicy: "open", CreatedByCharacter: f.ch.CharacterID, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.q.UpsertVerifiedPilot(f.ctx, db.UpsertVerifiedPilotParams{CharacterID: f.ch.CharacterID, Name: f.ch.Name, SeenAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.AddCommunityMember(f.ctx, db.AddCommunityMemberParams{
		CommunityID: community.ID, CharacterID: f.ch.CharacterID, Name: f.ch.Name,
		Role: standing.CommunityLeader, State: "active", JoinedAt: now, AddedBy: f.ch.CharacterID,
	}); err != nil {
		t.Fatal(err)
	}
	owner := orgOwner{Kind: ownerCommunity, ID: community.ID}
	list := func() []db.Doctrine {
		rows, err := f.q.ListDoctrinesForOwner(f.ctx, db.ListDoctrinesForOwnerParams{OwnerKind: owner.Kind, OwnerID: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	create := url.Values{"owner": {owner.Key()}, "name": {"Community Caracals"}}
	f.post(outsider, "/doctrines/create", create)
	if len(list()) != 0 {
		t.Fatal("somebody outside the community made it a doctrine")
	}
	f.post(leader, "/doctrines/create", create)
	made := list()
	if len(made) != 1 || made[0].CorporationID >= 0 {
		t.Fatalf("doctrines %+v, want one that names no real corporation", made)
	}
	d := made[0]
	page := doctrineURL(d.ID)
	fitID, err := f.q.AddDoctrineFit(f.ctx, db.AddDoctrineFitParams{
		DoctrineID: d.ID, Name: "Fleet Caracal", ShipTypeID: 621, ItemsJson: `{"shipTypeId":621,"items":[]}`, FleetRole: "DPS", AddedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	anonymous := func() (int, string) {
		rec := httptest.NewRecorder()
		f.app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, page, nil))
		return rec.Code, rec.Body.String()
	}
	if code, body := anonymous(); code != http.StatusNotFound || strings.Contains(body, "Fleet Caracal") {
		t.Fatalf("a private doctrine, signed out: %d", code)
	}
	if _, body := getPage(t, f.app, outsider, page); strings.Contains(body, "Fleet Caracal") {
		t.Fatal("somebody outside the community read its private doctrine")
	}
	pilot := fleetViewer{Pilot: &fleetPilot{CorporationID: discordCorp, Communities: map[int64]bool{community.ID: true}}}
	if !pilot.readsDoctrine(owner, module.DoctrineMembers) {
		t.Fatal("a verified pilot in the community cannot read its doctrine")
	}
	if pilot.readsDoctrine(orgOwner{Kind: ownerCorporation, ID: discordCorp}, module.DoctrineMembers) {
		t.Fatal("a verified pilot's public corporation read that corporation's doctrine")
	}
	f.post(leader, page+"/save", url.Values{"name": {d.Name}, "visibility": {module.DoctrinePublic}})
	if code, body := anonymous(); code != http.StatusOK || !strings.Contains(body, "Fleet Caracal") {
		t.Fatalf("a public doctrine, signed out: %d", code)
	}

	id, err := f.q.CreateFleet(f.ctx, db.CreateFleetParams{
		OwnerKind: owner.Kind, OwnerID: owner.ID, FleetType: fleetTypeCommunity, Visibility: fleetRestricted, JoinGate: joinByRule,
		Title: "Caracal roam", StartsAt: now.Add(-10 * time.Minute), DurationMinutes: 60, Doctrine: d.Name, DoctrineID: d.ID,
		DoctrineMode: doctrineRequired, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.post(leader, page+"/fits/"+strconv.FormatInt(fitID, 10)+"/remove", url.Values{})
	if left, _ := f.q.ListDoctrineFits(f.ctx, []int64{d.ID}); len(left) != 0 {
		t.Fatalf("%d fit(s) left in the doctrine, want none", len(left))
	}
	op, err := f.q.GetOp(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !op.DoctrineSnapshotAt.Valid || !slices.Contains(op.DoctrineSnapshotShips, 621) || !strings.Contains(op.DoctrineSnapshot.String, "Fleet Caracal") {
		t.Fatalf("the started fleet lost the doctrine it flew: %+v", op)
	}
}

// TestFitToolOpensLibraryFits: a pasted fit goes into a doctrine with
// what could not be read left out, and the fitting tool opens a
// doctrine's fit and a public fit, but not a doctrine fit of a
// corporation the account is not in.
func TestFitToolOpensLibraryFits(t *testing.T) {
	app, cookie := fitTestApp(t)
	ctx, q := context.Background(), app.queries
	inCorp := func(corp int64) {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{CharacterID: fixtureCharA, CorporationID: corp, UpdatedAt: notifyT0}); err != nil {
			t.Fatal(err)
		}
	}
	inCorp(discordCorp)
	seedSnapshot(t, q, fixtureCharA, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})

	postForm(t, app, cookie, "/doctrines/create", url.Values{"corporation": {"98000001"}, "name": {"Blaster boats"}})
	made, _ := q.ListDoctrinesForOwner(ctx, db.ListDoctrinesForOwnerParams{OwnerKind: ownerCorporation, OwnerID: discordCorp})
	if len(made) != 1 {
		t.Fatalf("%d doctrine(s), want one", len(made))
	}
	postForm(t, app, cookie, doctrineURL(made[0].ID)+"/fits/add", url.Values{
		"eft": {"[Fixture Frigate, Pasted Boat]\nFixture Blaster\nBogus Module X9\n"}, "fleet_role": {"DPS"},
	})
	postForm(t, app, cookie, doctrineURL(made[0].ID)+"/fits/add", url.Values{"eft": {"not a fit at all"}})
	fits, _ := q.ListDoctrineFits(ctx, []int64{made[0].ID})
	if len(fits) != 1 || fits[0].Name != "Pasted Boat" || fits[0].ShipTypeID != fitShipID || fits[0].FleetRole != "DPS" {
		t.Fatalf("pasted fits %+v", fits)
	}
	_, body := getPage(t, app, cookie, doctrineURL(made[0].ID))
	mustContain(t, "doctrine page", body, "[Fixture Frigate, Pasted Boat]", "Fixture Blaster", "Keep this doctrine")

	// The doctrine page keeps its in-place EFT details block: the
	// My Loadouts preview popover does not reach this page.
	mustContain(t, "doctrine page", body,
		`<details class="doctrine-eft">`,
		`<summary>Fit as text, to import in game</summary>`)
	if strings.Contains(body, "loadout-preview") {
		t.Errorf("doctrine page grew the loadouts preview popover")
	}

	// An in-game fit of one of the account's characters is found and added too.
	seedSnapshot(t, q, fixtureCharA, esi.SnapFittings, esi.Fittings{{
		FittingID: 42, Name: "Ingame Boat", ShipTypeID: fitShipID,
		Items: []esi.FittingItem{{TypeID: fitBlasterID, Quantity: 1, Flag: "HiSlot0"}},
	}})
	_, suggested := getPage(t, app, cookie, "/doctrines/suggest?scope=myfits&q=ingame")
	mustContain(t, "in-game fit suggestions", suggested, "Ingame Boat", `"value":"eve:90000001:42"`, "in game on Fixture Ceo")
	postForm(t, app, cookie, doctrineURL(made[0].ID)+"/fits/add", url.Values{"pick": {"eve:90000002:42"}})
	postForm(t, app, cookie, doctrineURL(made[0].ID)+"/fits/add", url.Values{"pick": {"eve:90000001:42"}, "fit_name": {"Ingame Boat"}})
	if all, _ := q.ListDoctrineFits(ctx, []int64{made[0].ID}); len(all) != 2 || all[1].Name != "Ingame Boat" || all[1].ShipTypeID != fitShipID {
		t.Fatalf("after adding an in-game fit: %+v", all)
	}
	_, body = getPage(t, app, cookie, doctrineURL(made[0].ID))
	mustContain(t, "doctrine page for a keeper with no saved fits", body, "Search your saved and in-game fits")

	author, _ := q.CreateUser(ctx)
	now := time.Now().UTC()
	public, err := q.CreateLocalFitting(ctx, db.CreateLocalFittingParams{
		UserID: author.ID, Name: "Shared Boat", ShipTypeID: fitShipID, IsPublic: true, CreatedAt: now, UpdatedAt: now,
		ItemsJson: `{"name":"Shared Boat","shipTypeId":1001,"items":[{"typeId":3001,"qty":1}],"charges":{}}`,
	})
	if err != nil {
		t.Fatal(err)
	}

	open := "/fittings/?doctrine=" + strconv.FormatInt(fits[0].ID, 10)
	_, body = getPage(t, app, cookie, open)
	mustContain(t, "fitting tool on a doctrine fit", body, "Pasted Boat", "Fixture Blaster", "Damage per second")
	_, body = getPage(t, app, cookie, "/fittings/?public="+strconv.FormatInt(public.ID, 10))
	mustContain(t, "fitting tool on a public fit", body, "Shared Boat", "Fixture Blaster")

	inCorp(discordOtherCorp)
	if _, body = getPage(t, app, cookie, open); strings.Contains(body, "Pasted Boat") {
		t.Fatal("the fitting tool opened a doctrine fit of a corporation the account is not in")
	}
}
