package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func TestIndustryStructuresSeparateDetectedLocationsFromFacilities(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9);
		INSERT INTO sde_types(type_id,name,published,group_id) VALUES(35825,'Raitaru',1,1404),(35827,'Sotiyo',1,1404);
		INSERT INTO sde_groups(group_id,name,category_id) VALUES(1404,'Complex',65)`); err != nil {
		t.Fatal(err)
	}
	const observedID int64 = 1035000000301
	// A corporation structure is NOT a mapping choice unless the user has
	// assets at that location. Seed the actual asset location + context/name.
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpStructures, esi.CorpStructures{
		{StructureID: observedID, CorporationID: fixtureCorpA, TypeID: 35827, SystemID: 30000142,
			Name: "Observed Alliance Sotiyo", Services: []esi.CorpStructureService{{Name: "Manufacturing (Standard)", State: "online"}}},
		{StructureID: 1035000000302, CorporationID: fixtureCorpA, TypeID: 35825, SystemID: 30000142,
			Name: "Empty Corp Raitaru", Services: []esi.CorpStructureService{{Name: "Manufacturing (Standard)", State: "online"}}},
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO structure_context(structure_id,owner_corporation_id,system_id,type_id,updated_at) VALUES($1,$2,30000142,35827,now())`, observedID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO structure_names(structure_id,name,state) VALUES($1,'Observed Alliance Sotiyo','resolved')`, observedID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{{
		ItemID: 9001, TypeID: 34, Quantity: 5, LocationID: observedID, LocationType: "station", LocationFlag: "Hangar",
	}})
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)

	code, body := getPage(t, app, cookie, "/industry/structures/")
	if code != http.StatusOK || strings.Contains(body, "Detected corporation locations") ||
		!strings.Contains(body, "every location where your linked characters") {
		t.Fatalf("asset location mapping view %d %s", code, body)
	}
	if strings.Contains(body, "Save with rigs") {
		t.Fatal("asset locations still offer configured-facility saving")
	}
	if strings.Contains(body, "Empty Corp Raitaru") {
		t.Fatal("corporation structure without user assets was listed as an ESI location")
	}

	code, body = getPage(t, app, cookie, "/industry/structures/?map=1035000000301")
	if code != http.StatusOK || !strings.Contains(body, "Add a facility for Observed Alliance Sotiyo") ||
		!strings.Contains(body, `value="1035000000301" selected`) ||
		!strings.Contains(body, "Lists every location where your linked characters") {
		t.Fatalf("mapping prefill %d %s", code, body)
	}
	if strings.Contains(body, "data-rig-current>Standup") {
		t.Fatal("mapping copied observed rigs into a new facility")
	}

	invalid := url.Values{"name": {"Unmapped"}, "system": {"Jita"}, "hull": {"35825"}, "me": {"none"}, "te": {"none"},
		"tax": {"0"}, "structure_id": {"1035000000999"}}
	if code, _ := postForm(t, app, cookie, "/industry/structures/", invalid); code != http.StatusSeeOther {
		t.Fatalf("unobserved mapping save status %d", code)
	}
	var count int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name='Unmapped'`, user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unobserved mapping captured: %d %v", count, err)
	}

	form := url.Values{"name": {"My Assumed Sotiyo"}, "system": {"Jita"}, "hull": {"35827"},
		"me": {"t2"}, "te": {"none"}, "tax": {"1"}, "structure_id": {"1035000000301"}}
	if code, body := postForm(t, app, cookie, "/industry/structures/", form); code != http.StatusSeeOther {
		t.Fatalf("save mapped facility %d %s", code, body)
	}
	var savedID, mappedID int64
	var me, te string
	if err := app.pool.QueryRow(ctx, `SELECT id,structure_id,me_rig,te_rig FROM user_industry_facilities
		WHERE user_id=$1 AND name='My Assumed Sotiyo'`, user.ID).Scan(&savedID, &mappedID, &me, &te); err != nil ||
		mappedID != observedID || me != "t2" || te != "none" {
		t.Fatalf("saved mapped facility %d %d %s %s: %v", savedID, mappedID, me, te, err)
	}
	bonus := app.resolveFacilityBonuses(ctx, user.ID, []int64{ch.CharacterID})[observedID]
	if bonus.Source != "saved_structure" || bonus.Label != "My Assumed Sotiyo" {
		t.Fatalf("Profit did not use the user-defined mapping: %+v", bonus)
	}
	complexes := industryfac.Complexes(ctx, app, user.ID, []int64{ch.CharacterID})
	foundSaved := false
	for _, option := range complexes {
		if option.Key == "s:"+strconv.FormatInt(savedID, 10) {
			foundSaved = true
		}
		if option.StructureID == observedID && option.Group != industryfac.GroupSaved {
			t.Fatalf("detected corp struct leaked into planner options: %+v", option)
		}
	}
	if !foundSaved {
		t.Fatalf("saved mapped facility missing from planner options: %+v", complexes)
	}
	code, body = getPage(t, app, cookie, "/industry/structures/")
	if code != http.StatusOK || !strings.Contains(body, "ESI location: Observed Alliance Sotiyo") {
		t.Fatalf("mapping display %d %s", code, body)
	}
	courier := url.Values{"id": {strconv.FormatInt(savedID, 10)}, "name": {"My Assumed Sotiyo"}, "system": {"Jita"},
		"hull": {"35827"}, "me": {"t2"}, "te": {"none"}, "tax": {"1"}, "structure_id": {"1035000000301"},
		"courier_isk": {"100"}, "courier_m3": {"10"}, "courier_pct": {"2"}}
	if code, body := postForm(t, app, cookie, "/industry/structures/", courier); code != http.StatusSeeOther {
		t.Fatalf("save courier settings %d %s", code, body)
	}
	var courierISK, courierM3, courierPct float64
	if err := app.pool.QueryRow(ctx, `SELECT courier_isk,courier_m3,courier_jita_sell_pct FROM user_industry_facilities WHERE id=$1`, savedID).
		Scan(&courierISK, &courierM3, &courierPct); err != nil || courierISK != 100 || courierM3 != 10 || courierPct != 2 {
		t.Fatalf("courier round trip %v %v %v: %v", courierISK, courierM3, courierPct, err)
	}
	after := app.resolveFacilityBonuses(ctx, user.ID, []int64{ch.CharacterID})[observedID]
	if after != bonus {
		t.Fatalf("courier settings changed bonus: before %+v after %+v", bonus, after)
	}
}

func seedMappingStructures(t *testing.T, app *Application, names map[int64]string) {
	t.Helper()
	ctx := context.Background()
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9) ON CONFLICT DO NOTHING;
		INSERT INTO sde_groups(group_id,name,category_id) VALUES(1404,'Complex',65) ON CONFLICT DO NOTHING;
		INSERT INTO sde_types(type_id,name,published,group_id) VALUES(35825,'Raitaru',1,1404),(35827,'Sotiyo',1,1404) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for id, name := range names {
		if _, err := app.pool.Exec(ctx, `INSERT INTO structure_context(structure_id,owner_corporation_id,system_id,type_id,updated_at)
			VALUES($1,$2,30000142,35825,now())`, id, fixtureCorpA); err != nil {
			t.Fatal(err)
		}
		if _, err := app.pool.Exec(ctx, `INSERT INTO structure_names(structure_id,name,state) VALUES($1,$2,'resolved')`, id, name); err != nil {
			t.Fatal(err)
		}
	}
}

// TestIndustryStructureCorpAssetLocationsRequireCurrentAccess proves
// corporation asset locations are offered only while the account holds
// a verified, currently authorized corporation assets observation.
// Scope loss, role loss and a recorded access refusal each remove the
// location from both the displayed list and saved/mapping choices,
// while personal asset locations remain available.
func TestIndustryStructureCorpAssetLocationsRequireCurrentAccess(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const (
		corpLocation     int64 = 1035000000311
		personalLocation int64 = 1035000000312
	)
	seedMappingStructures(t, app, map[int64]string{
		corpLocation:     "Corp Assets Raitaru",
		personalLocation: "Personal Raitaru",
	})
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 9001, TypeID: 34, Quantity: 5, LocationID: personalLocation, LocationType: "station", LocationFlag: "Hangar"},
	})
	now := time.Now().UTC()
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	setScopes := func(scopes string) {
		t.Helper()
		if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`, scopes, ch.CharacterID); err != nil {
			t.Fatal(err)
		}
	}
	setScopes("esi-assets.read_corporation_assets.v1 esi-skills.read_skills.v1")
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 9002, TypeID: 34, Quantity: 5, LocationID: corpLocation, LocationType: "station", LocationFlag: "CorpSAG1"},
	}, now.Add(24*time.Hour))

	assertLocations := func(label string, wantCorp bool) {
		t.Helper()
		code, body := getPage(t, app, cookie, "/industry/structures/")
		if code != http.StatusOK {
			t.Fatalf("%s page status %d", label, code)
		}
		if got := strings.Contains(body, "Corp Assets Raitaru"); got != wantCorp {
			t.Fatalf("%s: corporation asset location shown=%v, want %v", label, got, wantCorp)
		}
		if !strings.Contains(body, "Personal Raitaru") {
			t.Fatalf("%s: personal asset location missing", label)
		}
	}
	save := func(label, name string, locationID int64, wantRows int) {
		t.Helper()
		form := url.Values{"name": {name}, "system": {"Jita"}, "hull": {"35825"},
			"me": {"none"}, "te": {"none"}, "tax": {"0"},
			"structure_id": {strconv.FormatInt(locationID, 10)}}
		if code, _ := postForm(t, app, cookie, "/industry/structures/", form); code != http.StatusSeeOther {
			t.Fatalf("%s save status %d", label, code)
		}
		var count int
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name=$2`,
			user.ID, name).Scan(&count); err != nil || count != wantRows {
			t.Fatalf("%s saved rows=%d want %d: %v", label, count, wantRows, err)
		}
	}
	assertPrefill := func(label string, wantCorp bool) {
		t.Helper()
		code, body := getPage(t, app, cookie, "/industry/structures/?map="+strconv.FormatInt(corpLocation, 10))
		if code != http.StatusOK {
			t.Fatalf("%s prefill status %d", label, code)
		}
		has := strings.Contains(body, "Add a facility for Corp Assets Raitaru")
		if has != wantCorp {
			t.Fatalf("%s: corp prefill shown=%v, want %v", label, has, wantCorp)
		}
		if hasOption := strings.Contains(body, `value="1035000000311"`); hasOption != wantCorp {
			t.Fatalf("%s: corp mapping option present=%v, want %v", label, hasOption, wantCorp)
		}
	}

	assertLocations("authorized", true)
	assertPrefill("authorized", true)
	save("authorized corp", "Authorized Corp Facility", corpLocation, 1)

	// Losing the granted scope hides the corporation's locations immediately.
	setScopes("esi-skills.read_skills.v1")
	assertLocations("scope lost", false)
	assertPrefill("scope lost", false)
	save("scope lost corp", "Scope Lost Facility", corpLocation, 0)
	_, body := getPage(t, app, cookie, "/industry/structures/")
	if !strings.Contains(body, "Mapped location #1035000000311 (unavailable)") {
		t.Fatalf("scope lost saved mapping still named: %s", body)
	}

	// Restoring the grant alone does not revive a denied observation: the
	// scope-loss trigger records the revocation, and the recorded access
	// decision must stay denied until a fresh successful read.
	setScopes("esi-assets.read_corporation_assets.v1 esi-skills.read_skills.v1")
	assertLocations("scope restored without refresh", false)
	assertPrefill("scope restored without refresh", false)
	save("scope restored without refresh", "Stale Scope Restored Facility", corpLocation, 0)
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatal(err)
	}
	// An older allowed access record cannot override the newer denial.
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA,
		MembershipGeneration: mapping.MembershipGeneration, Kind: esi.SnapCorpAssets,
		Allowed: true, CheckedAt: time.Now().UTC().Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	assertLocations("stale access record", false)
	assertPrefill("stale access record", false)

	// A refreshed verified snapshot followed by a later allowed access
	// decision restores the authorized choice.
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 9002, TypeID: 34, Quantity: 5, LocationID: corpLocation, LocationType: "station", LocationFlag: "CorpSAG1"},
	}, now.Add(24*time.Hour))
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, fixtureCorpA, mapping.MembershipGeneration,
		esi.SnapCorpAssets, true, time.Now().UTC().Add(time.Hour))
	assertLocations("refreshed access", true)
	assertPrefill("refreshed access", true)
	save("refreshed corp", "Refreshed Corp Facility", corpLocation, 1)

	// Losing the in-game Director role hides the locations too.
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Member"}})
	assertLocations("role lost", false)
	assertPrefill("role lost", false)
	save("role lost corp", "Role Lost Facility", corpLocation, 0)

	// A later definitive access refusal removes the location from display
	// and choices while personal asset locations stay usable.
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	assertLocations("role restored", true)
	app.recordCorpSnapshotAccess(ctx, ch.CharacterID, fixtureCorpA, mapping.MembershipGeneration,
		esi.SnapCorpAssets, false, time.Now().UTC().Add(2*time.Hour))
	assertLocations("access refused", false)
	assertPrefill("access refused", false)
	_, body = getPage(t, app, cookie, "/industry/structures/")
	if !strings.Contains(body, "Mapped location #1035000000311 (unavailable)") {
		t.Fatalf("refused corp saved mapping still named: %s", body)
	}
	save("refused corp", "Refused Corp Facility", corpLocation, 0)
	save("personal still allowed", "Personal Facility", personalLocation, 1)
}

// TestIndustryStructureCorpAssetLocationsIgnoreLegacyAndStaleMembership
// proves legacy unlabelled corporation snapshots and payloads orphaned
// by a corporation move never become displayed or available locations.
func TestIndustryStructureCorpAssetLocationsIgnoreLegacyAndStaleMembership(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const (
		legacyLocation   int64 = 1035000000321
		verifiedLocation int64 = 1035000000322
	)
	seedMappingStructures(t, app, map[int64]string{
		legacyLocation:   "Legacy Corp Raitaru",
		verifiedLocation: "Verified Corp Raitaru",
	})
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	now := time.Now().UTC()
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-assets.read_corporation_assets.v1", ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})

	saveCorp := func(name string, locationID int64) int {
		t.Helper()
		form := url.Values{"name": {name}, "system": {"Jita"}, "hull": {"35825"},
			"me": {"none"}, "te": {"none"}, "tax": {"0"},
			"structure_id": {strconv.FormatInt(locationID, 10)}}
		if code, _ := postForm(t, app, cookie, "/industry/structures/", form); code != http.StatusSeeOther {
			t.Fatalf("%s save status %d", name, code)
		}
		var count int
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name=$2`,
			user.ID, name).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}

	// Legacy per-character snapshot without provenance or access record.
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 1, LocationID: legacyLocation, LocationType: "station", LocationFlag: "CorpSAG1"},
	})
	code, body := getPage(t, app, cookie, "/industry/structures/")
	if code != http.StatusOK || strings.Contains(body, "Legacy Corp Raitaru") {
		t.Fatalf("legacy corp snapshot leaked %d %s", code, body)
	}
	if got := saveCorp("Legacy Corp Facility", legacyLocation); got != 0 {
		t.Fatalf("legacy corp location saved: %d", got)
	}

	// A verified, currently authorized corporation snapshot is listed.
	seedObservedCorpSnapshot(t, q, ch, fixtureCorpA, esi.SnapCorpAssets, []esi.Asset{
		{ItemID: 2, TypeID: 34, Quantity: 1, LocationID: verifiedLocation, LocationType: "station", LocationFlag: "CorpSAG1"},
	}, now.Add(24*time.Hour))
	code, body = getPage(t, app, cookie, "/industry/structures/")
	if code != http.StatusOK || !strings.Contains(body, "Verified Corp Raitaru") {
		t.Fatalf("authorized corp snapshot missing %d %s", code, body)
	}

	// Leaving and returning to the corporation must not revive the old
	// payload: the membership move bumps provenance and invalidates access.
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpB, UpdatedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	code, body = getPage(t, app, cookie, "/industry/structures/")
	if code != http.StatusOK || strings.Contains(body, "Verified Corp Raitaru") {
		t.Fatalf("stale membership payload leaked %d %s", code, body)
	}
	if got := saveCorp("Revived Corp Facility", verifiedLocation); got != 0 {
		t.Fatalf("stale membership corp location saved: %d", got)
	}
}
