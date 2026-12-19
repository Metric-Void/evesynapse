package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/esi"
)

const unifiedStructureObservedID int64 = 1035000000301

func seedUnifiedStructureSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	_, err := app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1404,'Complex',65),(1824,'Rig',66),(999,'Service',66);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(37154,'Small Ship Rig',1824,1),(35878,'Manufacturing Plant',999,1);
		INSERT INTO sde_attribute_types(attribute_id,name) VALUES(1299,'canFitShipGroup02'),(30,'power'),(50,'cpu');
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),(35825,2056,3),(35825,48,12000),(35825,11,800000),
		(35826,1137,3),(35826,1547,3),(35826,1132,400),(35826,2056,3),(35826,48,12000),(35826,11,800000),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),(37154,1299,1404),
		(35878,30,60000),(35878,50,300),(35878,1299,1404),(35878,2431,1);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(37154,2663),(35878,6306);
		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES(175,1,'Basic',1,1);
		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES(35878,175);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9);
		INSERT INTO structure_context(structure_id,owner_corporation_id,system_id,type_id,updated_at)
		VALUES(1035000000301,98000001,30000142,35825,now());
		INSERT INTO structure_names(structure_id,name,state) VALUES(1035000000301,'Observed Raitaru','resolved')`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestIndustryStructureUnifiedSaveCreateAndRollback(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedUnifiedStructureSDE(t, app)
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{{
		ItemID: 9001, TypeID: 34, Quantity: 5, LocationID: unifiedStructureObservedID,
		LocationType: "station", LocationFlag: "Hangar",
	}})
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)

	form := url.Values{
		"name":         {"Unified Facility"},
		"system":       {"Jita"},
		"hull":         {"35825"},
		"me":           {"t2"},
		"te":           {"none"},
		"tax":          {"1"},
		"structure_id": {strconv.FormatInt(unifiedStructureObservedID, 10)},
		"exact_fit":    {"1"},
		"rig_slot":     {"37154", "", ""},
		"services":     {"1"},
		"service":      {"35878"},
	}
	if code, body := postForm(t, app, cookie, "/industry/structures/", form); code != http.StatusSeeOther {
		t.Fatalf("unified create status %d %s", code, body)
	}
	var id, mapped int64
	var rigMode, serviceMode string
	if err := app.pool.QueryRow(ctx, `SELECT id,structure_id,rig_fit_mode,service_fit_mode
		FROM user_industry_facilities WHERE user_id=$1 AND name='Unified Facility'`, user.ID).
		Scan(&id, &mapped, &rigMode, &serviceMode); err != nil {
		t.Fatal(err)
	}
	if mapped != unifiedStructureObservedID || rigMode != "exact" || serviceMode != "assumed" {
		t.Fatalf("facility persisted incomplete: map %d rig %q service %q", mapped, rigMode, serviceMode)
	}
	var rigID, serviceID int64
	if err := app.pool.QueryRow(ctx, `SELECT rig_type_id FROM industry_facility_rigs WHERE facility_id=$1`, id).Scan(&rigID); err != nil || rigID != 37154 {
		t.Fatalf("rig slot not saved: %d %v", rigID, err)
	}
	if err := app.pool.QueryRow(ctx, `SELECT service_type_id FROM industry_facility_services WHERE facility_id=$1`, id).Scan(&serviceID); err != nil || serviceID != 35878 {
		t.Fatalf("service assumption not saved: %d %v", serviceID, err)
	}

	// Invalid exact fitting rolls back the facility, mapping and service rows.
	badRig := url.Values{}
	for k, v := range form {
		badRig[k] = append([]string(nil), v...)
	}
	badRig.Set("name", "Invalid Rig Facility")
	badRig["rig_slot"] = []string{"37154", "37154", ""}
	if code, _ := postForm(t, app, cookie, "/industry/structures/", badRig); code != http.StatusSeeOther {
		t.Fatalf("invalid rig create status %d", code)
	}
	var count int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name='Invalid Rig Facility'`, user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid rig create was not atomic: %d %v", count, err)
	}

	// Invalid service assumption also rolls back the facility and exact rigs.
	badService := url.Values{}
	for k, v := range form {
		badService[k] = append([]string(nil), v...)
	}
	badService.Set("name", "Invalid Service Facility")
	badService["service"] = []string{"99999"}
	if code, _ := postForm(t, app, cookie, "/industry/structures/", badService); code != http.StatusSeeOther {
		t.Fatalf("invalid service create status %d", code)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name='Invalid Service Facility'`, user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid service create was not atomic: %d %v", count, err)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM industry_facility_rigs r JOIN user_industry_facilities f ON f.id=r.facility_id
		WHERE f.user_id=$1 AND f.name='Invalid Service Facility'`, user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid service create left rig rows: %d %v", count, err)
	}
}

func TestIndustryStructureUnifiedSaveEditAndClear(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedUnifiedStructureSDE(t, app)
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{{
		ItemID: 9001, TypeID: 34, Quantity: 5, LocationID: unifiedStructureObservedID,
		LocationType: "station", LocationFlag: "Hangar",
	}})
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)

	var id int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,structure_id,system_id,hull_type_id,activity,me_rig,te_rig,rig_fit_mode,service_fit_mode)
		VALUES($1,'Initial',$2,30000142,35825,'manufacturing','none','none','legacy','unknown') RETURNING id`, user.ID, unifiedStructureObservedID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	edit := url.Values{
		"id":           {strconv.FormatInt(id, 10)},
		"name":         {"Edited Facility"},
		"system":       {"Jita"},
		"hull":         {"35825"},
		"me":           {"t2"},
		"te":           {"none"},
		"tax":          {"2"},
		"structure_id": {strconv.FormatInt(unifiedStructureObservedID, 10)},
		"exact_fit":    {"1"},
		"rig_slot":     {"37154", "", ""},
		"services":     {"1"},
		"service":      {"35878"},
	}
	if code, body := postForm(t, app, cookie, "/industry/structures/", edit); code != http.StatusSeeOther {
		t.Fatalf("unified edit status %d %s", code, body)
	}
	var name, rigMode, serviceMode, me string
	var tax float64
	if err := app.pool.QueryRow(ctx, `SELECT name,me_rig,facility_tax_pct,rig_fit_mode,service_fit_mode
		FROM user_industry_facilities WHERE id=$1`, id).Scan(&name, &me, &tax, &rigMode, &serviceMode); err != nil {
		t.Fatal(err)
	}
	if name != "Edited Facility" || me != "t2" || tax != 2 || rigMode != "exact" || serviceMode != "assumed" {
		t.Fatalf("unified edit fields: %q %q %v %q %q", name, me, tax, rigMode, serviceMode)
	}
	var rigID, serviceID int64
	if err := app.pool.QueryRow(ctx, `SELECT rig_type_id FROM industry_facility_rigs WHERE facility_id=$1`, id).Scan(&rigID); err != nil || rigID != 37154 {
		t.Fatalf("edit rig not saved: %d %v", rigID, err)
	}
	if err := app.pool.QueryRow(ctx, `SELECT service_type_id FROM industry_facility_services WHERE facility_id=$1`, id).Scan(&serviceID); err != nil || serviceID != 35878 {
		t.Fatalf("edit service not saved: %d %v", serviceID, err)
	}

	// Unchecking exact_fit with three empty slots clears back to legacy,
	// clearing mapping works, and an explicit empty service selection clears
	// the assumptions while keeping the assumed marker.
	clear := url.Values{
		"id":       {strconv.FormatInt(id, 10)},
		"name":     {"Edited Facility"},
		"system":   {"Jita"},
		"hull":     {"35825"},
		"me":       {"t2"},
		"te":       {"none"},
		"tax":      {"2"},
		"rig_slot": {"", "", ""},
		"services": {"1"},
	}
	if code, body := postForm(t, app, cookie, "/industry/structures/", clear); code != http.StatusSeeOther {
		t.Fatalf("clear edit status %d %s", code, body)
	}
	var mapped *int64
	if err := app.pool.QueryRow(ctx, `SELECT structure_id,rig_fit_mode,service_fit_mode FROM user_industry_facilities WHERE id=$1`, id).
		Scan(&mapped, &rigMode, &serviceMode); err != nil {
		t.Fatal(err)
	}
	if mapped != nil || rigMode != "legacy" || serviceMode != "assumed" {
		t.Fatalf("clear edit: map %v rig %q service %q", mapped, rigMode, serviceMode)
	}
	var rigCount, serviceCount int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM industry_facility_rigs WHERE facility_id=$1`, id).Scan(&rigCount); err != nil || rigCount != 0 {
		t.Fatalf("cleared exact rigs remain: %d %v", rigCount, err)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM industry_facility_services WHERE facility_id=$1`, id).Scan(&serviceCount); err != nil || serviceCount != 0 {
		t.Fatalf("cleared services remain: %d %v", serviceCount, err)
	}

	// New and edit forms both load exact rig controls and service choices.
	code, body := getPage(t, app, cookie, "/industry/structures/?new=1")
	if code != http.StatusOK || !strings.Contains(body, `name="services" value="1"`) ||
		!strings.Contains(body, `name="exact_fit"`) || !strings.Contains(body, "Manufacturing Plant") {
		t.Fatalf("new unified form controls %d", code)
	}
	code, body = getPage(t, app, cookie, "/industry/structures/?edit="+strconv.FormatInt(id, 10))
	if code != http.StatusOK || !strings.Contains(body, "Manufacturing Plant") || !strings.Contains(body, "Edited Facility") {
		t.Fatalf("edit unified form controls %d", code)
	}
}
