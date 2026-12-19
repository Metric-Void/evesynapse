package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
)

func TestIndustryStructureAutoEligibilityPersistence(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedUnifiedStructureSDE(t, app)
	cookie := sessionCookie(t, app, user.ID, 0, "")

	// The initial dialog starts eligible and offers an exact empty fitting
	// instead of a legacy tier estimate.
	view := app.buildIndustryStructuresView(ctx, user.ID, url.Values{"new": {"1"}})
	if !view.Form.EligibleForAuto || !view.Form.ExactFit || view.Form.RigFitMode != "exact" {
		t.Fatalf("new facility defaults: eligible=%v exact=%v mode=%q",
			view.Form.EligibleForAuto, view.Form.ExactFit, view.Form.RigFitMode)
	}

	base := url.Values{
		"name": {"Auto Facility"}, "system": {"Jita"}, "hull": {"35825"},
		"me": {"none"}, "te": {"none"}, "tax": {"0"},
	}

	// An older form that omits the eligibility field preserves the default
	// (true on insert), and three empty exact slots save exact empty.
	create := cloneValues(base)
	create.Set("name", "Older Form Default")
	if code, body := postForm(t, app, cookie, "/industry/structures/", create); code != http.StatusSeeOther {
		t.Fatalf("create without auto field: %d %s", code, body)
	}
	var id int64
	var eligible bool
	var mode string
	if err := app.pool.QueryRow(ctx, `SELECT id,eligible_for_auto,rig_fit_mode FROM user_industry_facilities
		WHERE user_id=$1 AND name='Older Form Default'`, user.ID).Scan(&id, &eligible, &mode); err != nil {
		t.Fatal(err)
	}
	if !eligible {
		t.Fatal("insert without auto field did not default eligible_for_auto true")
	}
	if mode != "legacy" {
		t.Fatalf("legacy save without rig fields changed mode to %q", mode)
	}

	// Explicit initial-dialog submission: exact empty and eligible.
	exactEmpty := cloneValues(base)
	exactEmpty.Set("name", "Exact Empty")
	exactEmpty.Set("auto_present", "1")
	exactEmpty.Set("eligible_for_auto", "1")
	exactEmpty.Set("exact_fit", "1")
	exactEmpty["rig_slot"] = []string{"", "", ""}
	if code, body := postForm(t, app, cookie, "/industry/structures/", exactEmpty); code != http.StatusSeeOther {
		t.Fatalf("create exact empty: %d %s", code, body)
	}
	var exactID int64
	if err := app.pool.QueryRow(ctx, `SELECT id,eligible_for_auto,rig_fit_mode FROM user_industry_facilities
		WHERE user_id=$1 AND name='Exact Empty'`, user.ID).Scan(&exactID, &eligible, &mode); err != nil {
		t.Fatal(err)
	}
	if !eligible || mode != "exact" {
		t.Fatalf("exact empty create: eligible=%v mode=%q", eligible, mode)
	}
	var exactRigCount int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM industry_facility_rigs WHERE facility_id=$1`, exactID).Scan(&exactRigCount); err != nil || exactRigCount != 0 {
		t.Fatalf("exact empty create saved rigs: %d %v", exactRigCount, err)
	}

	// Hidden marker present with the checkbox omitted stores false.
	unchecked := cloneValues(base)
	unchecked.Set("id", strconv.FormatInt(id, 10))
	unchecked.Set("name", "Older Form Default")
	unchecked.Set("auto_present", "1")
	if code, body := postForm(t, app, cookie, "/industry/structures/", unchecked); code != http.StatusSeeOther {
		t.Fatalf("uncheck auto: %d %s", code, body)
	}
	if err := app.pool.QueryRow(ctx, `SELECT eligible_for_auto,rig_fit_mode FROM user_industry_facilities WHERE id=$1`, id).Scan(&eligible, &mode); err != nil {
		t.Fatal(err)
	}
	if eligible || mode != "legacy" {
		t.Fatalf("unchecked update: eligible=%v mode=%q", eligible, mode)
	}
	view = app.buildIndustryStructuresView(ctx, user.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if view.Form.EligibleForAuto || view.Form.ExactFit || view.Form.RigFitMode != "legacy" {
		t.Fatalf("legacy edit form: eligible=%v exact=%v mode=%q",
			view.Form.EligibleForAuto, view.Form.ExactFit, view.Form.RigFitMode)
	}

	// Absent auto field on update preserves the saved false value and legacy
	// mode, including courier-only edits.
	older := cloneValues(base)
	older.Set("id", strconv.FormatInt(id, 10))
	older.Set("name", "Older Form Default")
	older.Set("courier_isk", "25")
	if code, body := postForm(t, app, cookie, "/industry/structures/", older); code != http.StatusSeeOther {
		t.Fatalf("update without auto field: %d %s", code, body)
	}
	var courierISK float64
	if err := app.pool.QueryRow(ctx, `SELECT eligible_for_auto,rig_fit_mode,courier_isk FROM user_industry_facilities WHERE id=$1`, id).
		Scan(&eligible, &mode, &courierISK); err != nil {
		t.Fatal(err)
	}
	if eligible || mode != "legacy" || courierISK != 25 {
		t.Fatalf("absent field update changed saved state: eligible=%v mode=%q courier=%v", eligible, mode, courierISK)
	}

	// Re-checking the box stores true.
	recheck := cloneValues(base)
	recheck.Set("id", strconv.FormatInt(id, 10))
	recheck.Set("name", "Older Form Default")
	recheck.Set("auto_present", "1")
	recheck.Set("eligible_for_auto", "1")
	if code, body := postForm(t, app, cookie, "/industry/structures/", recheck); code != http.StatusSeeOther {
		t.Fatalf("recheck auto: %d %s", code, body)
	}
	if err := app.pool.QueryRow(ctx, `SELECT eligible_for_auto FROM user_industry_facilities WHERE id=$1`, id).Scan(&eligible); err != nil || !eligible {
		t.Fatalf("rechecked eligible_for_auto = %v: %v", eligible, err)
	}
	view = app.buildIndustryStructuresView(ctx, user.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if !view.Form.EligibleForAuto {
		t.Fatal("edit form did not reflect saved eligible_for_auto")
	}
}

func cloneValues(in url.Values) url.Values {
	out := make(url.Values, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func TestIndustryRigFamiliesUseStoredSDEFilters(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES(1404,'Complex',65),(1824,'Rig',66),(1825,'Rig two',66),(1826,'Rig no data',66);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),
		(37154,'Rig one',1824,1),(37155,'Rig two',1825,1),(37156,'Rig all',1824,1),(37157,'Rig missing',1824,1),(37158,'Rig no data',1826,1);
		INSERT INTO sde_attribute_types(attribute_id,name) VALUES(1299,'canFitShipGroup02');
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),(37154,1299,1404),
		(37155,1547,2),(37155,1153,100),(37155,1544,1),(37155,1299,1404),
		(37156,1547,2),(37156,1153,100),(37156,1544,1),(37156,1299,1404),
		(37157,1547,2),(37157,1153,100),(37157,1544,1),(37157,1299,1404),
		(37158,1547,2),(37158,1153,100),(37158,1544,1),(37158,1299,1404);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(37154,2663),(37155,2663),(37156,2663),(37157,2663),(37158,2663);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES
		(5,'Basic small ships'),(6,'Reverse hull'),(7,'Advanced small ships');
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(37154,'manufacturing','material',2544,5),
		(37154,'manufacturing','time',2545,5),
		(37155,'manufacturing','material',2544,6),
		(37155,'manufacturing','time',2545,7),
		(37156,'manufacturing','cost',2546,0),
		(37157,'reaction','material',2544,99)`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	options, err := industryfac.SearchRigOptions(ctx, tx, 35825, "Rig")
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, option := range options {
		got[option.TypeID] = option.Families
	}
	want := map[int64]string{
		37154: "Basic small ships",
		37155: "Reverse hull, Advanced small ships",
		37156: "All products",
		37157: "Unavailable family #99",
		37158: "No industry modifier data — estimate unavailable",
	}
	for id, families := range want {
		if got[id] != families {
			t.Fatalf("rig %d families = %q, want %q (all %v)", id, got[id], families, got)
		}
	}

	// The search JSON exposes the same stored families for the UI.
	cookie := sessionCookie(t, app, user.ID, 0, "")
	code, body := getPage(t, app, cookie, "/industry/structures/rigs/search?hull=35825&q=Rig")
	if code != http.StatusOK || !strings.Contains(body, `"Families":"Basic small ships"`) ||
		!strings.Contains(body, `"Families":"Reverse hull, Advanced small ships"`) ||
		!strings.Contains(body, `"Families":"All products"`) ||
		!strings.Contains(body, `"Families":"Unavailable family #99"`) ||
		!strings.Contains(body, `"Families":"No industry modifier data — estimate unavailable"`) {
		t.Fatalf("rig search JSON families %d %s", code, body)
	}

	// Exact saved slot families load into the edit form.
	var facilityID int64
	if err := tx.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity)
		VALUES($1,'Families',$2,35825,'manufacturing') RETURNING id`, user.ID, 30000142).Scan(&facilityID); err != nil {
		t.Fatal(err)
	}
	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, facilityID, []industryfac.FittedRig{
		{Slot: 0, TypeID: 37154}, {Slot: 1, TypeID: 37155}, {Slot: 2, TypeID: 37158},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9)`); err != nil {
		t.Fatal(err)
	}
	view := app.buildIndustryStructuresView(ctx, user.ID, url.Values{"edit": {strconv.FormatInt(facilityID, 10)}})
	if view.Form.RigSlots[0].Families != "Basic small ships" ||
		view.Form.RigSlots[1].Families != "Reverse hull, Advanced small ships" ||
		view.Form.RigSlots[2].Families != "No industry modifier data — estimate unavailable" {
		t.Fatalf("edit rig slot families: %+v", view.Form.RigSlots)
	}
}
