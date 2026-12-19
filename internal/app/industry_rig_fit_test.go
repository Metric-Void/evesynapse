package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
)

func TestIndustryExactRigFitSDE(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES(1404,'Complex',65),(1824,'Rig',66);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(37154,'Rig one',1824,1),(37155,'Rig two',1824,1),(37156,'Wrong size',1824,1),
		(37157,'Rig wrong hull',1824,1),(43855,'Reverse hull',1824,1);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),
		(37155,1547,2),(37155,1153,100),(37155,1544,1),
		(37156,1547,3),(37156,1153,100),
		(37154,1299,1404),(37155,1299,1404),(37156,1299,1404),
		(37157,1547,2),(37157,1153,100),(37157,1299,999),
		(43855,1547,2),(43855,1153,100),(43855,1544,1),(43855,1299,1404);
		INSERT INTO sde_attribute_types(attribute_id,name) VALUES(1299,'canFitShipGroup02');
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(37154,2663),(37155,2663),(37156,2663),(37157,2663),(43855,2663)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := industryfac.ValidateExactRigFit(ctx, tx, 35825, []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}); err != nil {
		t.Fatal(err)
	}
	options, err := industryfac.SearchRigOptions(ctx, tx, 35825, "Rig")
	if err != nil || len(options) != 2 || options[0].TypeID != 37154 || options[1].TypeID != 37155 {
		t.Fatalf("rig search returned wrong-sized or missing rigs: %+v %v", options, err)
	}
	for _, rigs := range [][]industryfac.FittedRig{
		{{Slot: 0, TypeID: 37154}, {Slot: 1, TypeID: 37155}},
		{{Slot: 0, TypeID: 37156}},
		{{Slot: 0, TypeID: 37157}},
		{{Slot: 3, TypeID: 37154}},
		{{Slot: 0, TypeID: 99999}},
	} {
		if err := industryfac.ValidateExactRigFit(ctx, tx, 35825, rigs); err == nil {
			t.Fatalf("invalid rig fit accepted: %+v", rigs)
		}
	}
	var facilityID int64
	if err := tx.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity,me_rig,te_rig)
		VALUES($1,'Test',30000142,35825,'manufacturing','t1','t2') RETURNING id`, user.ID).Scan(&facilityID); err != nil {
		t.Fatal(err)
	}
	valid := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, facilityID, valid); err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, other.ID, facilityID, nil); err == nil {
		t.Fatal("foreign owner changed a fitting")
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, facilityID, []industryfac.FittedRig{{Slot: 0, TypeID: 37156}}); err == nil {
		t.Fatal("wrong-size rig saved")
	}
	var mode, me, te string
	var rigID int64
	if err := tx.QueryRow(ctx, `SELECT f.rig_fit_mode,f.me_rig,f.te_rig,r.rig_type_id
		FROM user_industry_facilities f JOIN industry_facility_rigs r ON r.facility_id=f.id WHERE f.id=$1`, facilityID).
		Scan(&mode, &me, &te, &rigID); err != nil {
		t.Fatal(err)
	}
	if mode != "exact" || me != "t1" || te != "t2" || rigID != 37154 {
		t.Fatalf("fit or legacy tiers changed unexpectedly: %s %s %s %d", mode, me, te, rigID)
	}
	_, err = tx.Exec(ctx, `INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9);
		INSERT INTO sde_groups(group_id,name,category_id) VALUES(25,'Frigate',6),(324,'Assault Frigate',6);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES(587,'Rifter',25,1),(11400,'Jaguar',324,1);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,2600,0.99),(35825,2601,0.97),(35825,2602,0.85),(37154,2594,-2),(43855,2594,-2);
		INSERT INTO sde_attribute_types(attribute_id,default_value) VALUES(2355,1);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES(5,'Basic small ships'),(6,'Reverse hull');
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES(5,'group',25),(6,'group',324);
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id)
		VALUES(37154,'manufacturing','material',2544,5),(43855,'manufacturing','material',2550,6);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(37154,6812),(43855,6818);
		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation)
		VALUES(6812,'structureID','ItemModifier',2544,2594,6),(6818,'structureID','ItemModifier',2550,2594,6)`)
	if err != nil {
		t.Fatal(err)
	}
	rifter, err := industryfac.ResolveExactManufacturing(ctx, tx, user.ID, facilityID, 587)
	if err != nil || math.Abs(rifter.Factors.Material-0.9702) > 1e-9 {
		t.Fatalf("Rifter exact factors %+v: %v", rifter, err)
	}
	jaguar, err := industryfac.ResolveExactManufacturing(ctx, tx, user.ID, facilityID, 11400)
	if err != nil || math.Abs(jaguar.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("Jaguar exact factors %+v: %v", jaguar, err)
	}
	if _, err := industryfac.ResolveExactManufacturing(ctx, tx, other.ID, facilityID, 587); err == nil {
		t.Fatal("foreign facility factors exposed")
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, facilityID, []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}); err != nil {
		t.Fatal(err)
	}
	rifter, err = industryfac.ResolveExactManufacturing(ctx, tx, user.ID, facilityID, 587)
	if err != nil || math.Abs(rifter.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("reverse rig Rifter factors %+v: %v", rifter, err)
	}
	jaguar, err = industryfac.ResolveExactManufacturing(ctx, tx, user.ID, facilityID, 11400)
	if err != nil || math.Abs(jaguar.Factors.Material-0.9702) > 1e-9 {
		t.Fatalf("reverse rig Jaguar factors %+v: %v", jaguar, err)
	}
}

func TestIndustryExactRigsPage(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES(1404,'Complex',65),(1824,'Rig',66);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(37154,'Small Ship Rig',1824,1),(35878,'Manufacturing Plant',1824,1);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),(35825,2056,3),(35825,48,12000),(35825,11,800000),
		(35826,1137,3),(35826,1547,3),(35826,1132,400),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),(37154,1299,1404),
		(35878,1299,1404),(35878,30,60000),(35878,50,300);
		INSERT INTO sde_attribute_types(attribute_id,name) VALUES(1299,'canFitShipGroup02'),(30,'power'),(50,'cpu');
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(37154,2663),(35878,6306);
		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES(175,1,'Basic',1,1);
		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES(35878,175);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9)`)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity)
		VALUES($1,'Test',30000142,35825,'manufacturing') RETURNING id`, user.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	code, body := getPage(t, app, cookie, "/industry/structures/")
	if code != http.StatusOK || !strings.Contains(body, `name="exact_fit"`) || !strings.Contains(body, "Search by name") {
		t.Fatalf("create structure rig controls %d", code)
	}
	create := url.Values{"name": {"Created"}, "hull": {"35825"}, "system": {"Jita"}, "me": {"none"}, "te": {"none"},
		"tax": {"0"}, "exact_fit": {"1"}, "rig_slot": {"37154", "", ""}}
	postForm(t, app, cookie, "/industry/structures/", create)
	var createdMode string
	var createdRig int64
	if err := app.pool.QueryRow(ctx, `SELECT f.rig_fit_mode,r.rig_type_id FROM user_industry_facilities f
		JOIN industry_facility_rigs r ON r.facility_id=f.id WHERE f.user_id=$1 AND f.name='Created'`, user.ID).
		Scan(&createdMode, &createdRig); err != nil || createdMode != "exact" || createdRig != 37154 {
		t.Fatalf("create exact fitting %s %d: %v", createdMode, createdRig, err)
	}
	create.Set("name", "Invalid fit")
	create["rig_slot"] = []string{"37154", "37154", ""}
	postForm(t, app, cookie, "/industry/structures/", create)
	var invalidCount int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name='Invalid fit'`, user.ID).
		Scan(&invalidCount); err != nil || invalidCount != 0 {
		t.Fatalf("invalid create was not atomic: %d %v", invalidCount, err)
	}
	code, body = getPage(t, app, cookie, "/industry/structures/rigs/search?hull=35825&q=Ship")
	if code != http.StatusOK || !strings.Contains(body, `"TypeID":37154`) {
		t.Fatalf("rig search %d %s", code, body)
	}
	form := url.Values{"id": {fmt.Sprint(id)}, "rig_slot": {"37154", "", ""}}
	if code, body := postForm(t, app, cookie, "/industry/structures/rigs", form); code != http.StatusSeeOther {
		t.Fatalf("save rig %d %s", code, body)
	}
	code, body = getPage(t, app, cookie, fmt.Sprintf("/industry/structures/?edit=%d", id))
	if code != http.StatusOK || !strings.Contains(body, `value="37154"`) || !strings.Contains(body, "data-exact-fit checked") ||
		!strings.Contains(body, "Small Ship Rig") || !strings.Contains(body, "Search by name") || !strings.Contains(body, "Manufacturing Plant") ||
		!strings.Contains(body, "Product-specific") {
		t.Fatalf("edit rig %d %s", code, body)
	}
	serviceForm := url.Values{"id": {fmt.Sprint(id)}, "service": {"35878"}}
	postForm(t, app, cookie, "/industry/structures/services", serviceForm)
	var serviceMode string
	var serviceID int64
	if err := app.pool.QueryRow(ctx, `SELECT f.service_fit_mode,s.service_type_id FROM user_industry_facilities f
		JOIN industry_facility_services s ON s.facility_id=f.id WHERE f.id=$1`, id).Scan(&serviceMode, &serviceID); err != nil ||
		serviceMode != "assumed" || serviceID != 35878 {
		t.Fatalf("service assumptions not saved %q %d: %v", serviceMode, serviceID, err)
	}
	foreign := sessionCookie(t, app, other.ID, 0, "")
	postForm(t, app, foreign, "/industry/structures/services", url.Values{"id": {fmt.Sprint(id)}})
	form["rig_slot"] = []string{"", "", ""}
	postForm(t, app, foreign, "/industry/structures/rigs", form)
	edit := url.Values{"id": {fmt.Sprint(id)}, "name": {"Changed"}, "hull": {"35826"}, "system": {"Jita"},
		"me": {"none"}, "te": {"none"}, "tax": {"0"}}
	postForm(t, app, cookie, "/industry/structures/", edit)
	var hull, rig int64
	if err := app.pool.QueryRow(ctx, `SELECT f.hull_type_id,r.rig_type_id FROM user_industry_facilities f
		JOIN industry_facility_rigs r ON r.facility_id=f.id WHERE f.id=$1`, id).Scan(&hull, &rig); err != nil {
		t.Fatal(err)
	}
	if hull != 35825 || rig != 37154 {
		t.Fatalf("foreign or invalid update changed fit: %d %d", hull, rig)
	}
	if err := app.pool.QueryRow(ctx, `SELECT service_type_id FROM industry_facility_services WHERE facility_id=$1`, id).Scan(&serviceID); err != nil || serviceID != 35878 {
		t.Fatalf("foreign service edit changed assumptions: %d %v", serviceID, err)
	}
}
