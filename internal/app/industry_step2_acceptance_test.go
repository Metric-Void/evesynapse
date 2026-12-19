package app

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/reactionplan"
)

// seedIndustryStep2AcceptanceSDE is deliberately self-contained. The fitting
// fixtures use distinct rig groups where a test needs three valid slots, and
// two rigs in one group where the group limit must reject a duplicate.
func seedIndustryStep2AcceptanceSDE(t *testing.T, app *Application) {
	t.Helper()
	_, err := app.pool.Exec(context.Background(), `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1404,'Complex',65),(1824,'Rig A',66),(1825,'Rig B',66),(1826,'Rig C',66),
		(25,'Frigate',6),(324,'Assault Frigate',6);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),
		(37154,'Rig one',1824,1),(37155,'Rig two',1825,1),(37156,'Rig three',1826,1),
		(37157,'Wrong size',1824,1),(37158,'Wrong hull',1824,1),(43855,'Rig reverse hull',1824,1),
		(587,'Rifter',25,1),(11400,'Jaguar',324,1);
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		(1137,'rigSlots',0),(1547,'rigSize',0),(1132,'upgradeCapacity',0),
		(1153,'upgradeCost',0),(1544,'maxGroupFitted',0),(1299,'canFitShipGroup02',0),
		(2431,'maxTypeFitted',0),(2355,'highSecModifier',1);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),
		(35825,2056,3),(35825,48,12000),(35825,11,800000),
		(35825,2600,0.99),(35825,2601,0.97),(35825,2602,0.85),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),(37154,1299,1404),(37154,2594,-2),
		(37155,1547,2),(37155,1153,100),(37155,1544,3),(37155,1299,1404),(37155,2594,-2),
		(37156,1547,2),(37156,1153,100),(37156,1544,3),(37156,1299,1404),(37156,2594,-2),
		(37157,1547,3),(37157,1153,100),(37157,1544,1),(37157,1299,1404),
		(37158,1547,2),(37158,1153,100),(37158,1544,1),(37158,1299,999),
		(43855,1547,2),(43855,1153,100),(43855,1544,1),(43855,1299,1404),(43855,2594,-2);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES
		(37154,2663),(37155,2663),(37156,2663),(37157,2663),(37158,2663),(43855,2663),
		(37154,6812),(43855,6818);
		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
		(6812,'structureID','ItemModifier',2544,2594,6),
		(6818,'structureID','ItemModifier',2550,2594,6);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES(5,'Basic small ships'),(6,'Reverse hull');
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
		(5,'group',25),(6,'group',324);
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(37154,'manufacturing','material',2544,5),(43855,'manufacturing','material',2550,6);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES(30000142,'Jita',10000002,0.9)`)
	if err != nil {
		t.Fatalf("seed Step 2 acceptance SDE: %v", err)
	}
}

func step2AcceptanceForm(name string) url.Values {
	return url.Values{
		"name":        {name},
		"system":      {"Jita"},
		"hull":        {"35825"},
		"me":          {"t2"},
		"te":          {"t2"},
		"tax":         {"1"},
		"sci":         {"3.5"},
		"courier_isk": {"0"},
		"courier_m3":  {"1"},
		"courier_pct": {"0"},
	}
}

func step2AcceptanceClone(in url.Values) url.Values {
	out := make(url.Values, len(in))
	for key, values := range in {
		out[key] = append([]string(nil), values...)
	}
	return out
}

type step2AcceptanceFacility struct {
	Name       string
	Mode       string
	ME         string
	TE         string
	Tax        float64
	SCI        float64
	CourierISK float64
	CourierM3  float64
	CourierPct float64
	Structure  int64
	RigCount   int64
}

func step2AcceptanceReadFacility(t *testing.T, app *Application, id int64) step2AcceptanceFacility {
	t.Helper()
	var got step2AcceptanceFacility
	err := app.pool.QueryRow(context.Background(), `SELECT f.name,f.rig_fit_mode,f.me_rig,f.te_rig,
		f.facility_tax_pct,COALESCE(f.sci_override_pct,0),f.courier_isk,f.courier_m3,
		f.courier_jita_sell_pct,COALESCE(f.structure_id,0),
		(SELECT count(*) FROM industry_facility_rigs r WHERE r.facility_id=f.id)
		FROM user_industry_facilities f WHERE f.id=$1`, id).
		Scan(&got.Name, &got.Mode, &got.ME, &got.TE, &got.Tax, &got.SCI,
			&got.CourierISK, &got.CourierM3, &got.CourierPct, &got.Structure, &got.RigCount)
	if err != nil {
		t.Fatalf("read facility %d: %v", id, err)
	}
	return got
}

func step2AcceptanceAssertRigs(t *testing.T, app *Application, facilityID int64, want ...int64) {
	t.Helper()
	rows, err := app.pool.Query(context.Background(),
		`SELECT rig_type_id FROM industry_facility_rigs WHERE facility_id=$1 ORDER BY slot`, facilityID)
	if err != nil {
		t.Fatalf("read rigs for facility %d: %v", facilityID, err)
	}
	defer rows.Close()
	var got []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan rig for facility %d: %v", facilityID, err)
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read rigs for facility %d: %v", facilityID, err)
	}
	if len(got) != len(want) {
		t.Fatalf("facility %d rigs = %v, want %v", facilityID, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("facility %d rigs = %v, want %v", facilityID, got, want)
		}
	}
}

func step2AcceptanceFacilityID(t *testing.T, app *Application, userID int64, name string) int64 {
	t.Helper()
	var id int64
	if err := app.pool.QueryRow(context.Background(),
		`SELECT id FROM user_industry_facilities WHERE user_id=$1 AND name=$2`, userID, name).Scan(&id); err != nil {
		t.Fatalf("find facility %q: %v", name, err)
	}
	return id
}

func TestIndustryStep2AcceptanceCRUDOwnershipAndCourier(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryStep2AcceptanceSDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := sessionCookie(t, app, owner.ID, 0, "")
	otherCookie := sessionCookie(t, app, other.ID, 0, "")

	create := step2AcceptanceForm("Acceptance Facility")
	create.Set("exact_fit", "1")
	create["rig_slot"] = []string{"37154", "", ""}
	create.Set("courier_isk", "100")
	create.Set("courier_m3", "10")
	create.Set("courier_pct", "2")
	if code, body := postForm(t, app, ownerCookie, "/industry/structures/", create); code != http.StatusSeeOther {
		t.Fatalf("create status %d %s", code, body)
	}
	id := step2AcceptanceFacilityID(t, app, owner.ID, "Acceptance Facility")
	got := step2AcceptanceReadFacility(t, app, id)
	if got.Mode != "exact" || got.ME != "t2" || got.TE != "t2" || got.Tax != 1 || got.SCI != 3.5 ||
		got.CourierISK != 100 || got.CourierM3 != 10 || got.CourierPct != 2 || got.Structure != 0 {
		t.Fatalf("created facility = %+v", got)
	}
	step2AcceptanceAssertRigs(t, app, id, 37154)

	// Reload both the list and the edit model. Exact slots must not be
	// flattened into the stored universal T2 tier fields.
	view := app.buildIndustryStructuresView(ctx, owner.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if len(view.ComplexRows) != 1 || view.ComplexRows[0].LegacyTier || view.ComplexRows[0].Mat != "Product-specific" ||
		!strings.Contains(view.ComplexRows[0].Warn, "Unbound") {
		t.Fatalf("reloaded list rows = %+v", view.ComplexRows)
	}
	if view.Form.RigFitMode != "exact" || !view.Form.ExactFit || view.Form.RigSlots[0].ID != "37154" ||
		view.Form.CourierISK != "100" || view.Form.CourierM3 != "10" || view.Form.CourierPct != "2" || view.Form.SCI != "3.5" {
		t.Fatalf("reloaded edit form = %+v", view.Form)
	}
	if view.Form.RigSlots[0].Families != "Basic small ships" {
		t.Fatalf("exact rig families = %q, want Basic small ships", view.Form.RigSlots[0].Families)
	}

	edit := step2AcceptanceClone(create)
	edit.Set("id", strconv.FormatInt(id, 10))
	edit.Set("name", "Acceptance Edited")
	edit.Set("tax", "2.5")
	edit.Set("sci", "4.5")
	edit["rig_slot"] = []string{"43855", "", ""}
	if code, body := postForm(t, app, ownerCookie, "/industry/structures/", edit); code != http.StatusSeeOther {
		t.Fatalf("edit status %d %s", code, body)
	}
	got = step2AcceptanceReadFacility(t, app, id)
	if got.Name != "Acceptance Edited" || got.Mode != "exact" || got.Tax != 2.5 || got.SCI != 4.5 {
		t.Fatalf("edited facility = %+v", got)
	}
	step2AcceptanceAssertRigs(t, app, id, 43855)
	view = app.buildIndustryStructuresView(ctx, owner.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if view.Form.RigSlots[0].ID != "43855" || view.Form.RigSlots[0].Families != "Reverse hull" {
		t.Fatalf("edited rig reload = %+v", view.Form.RigSlots)
	}

	// A foreign user cannot edit, read through the edit form, or delete the
	// owner's facility, even when the POST is otherwise valid.
	foreign := step2AcceptanceClone(edit)
	foreign.Set("name", "Foreign Takeover")
	foreign.Set("courier_isk", "999")
	if code, _ := postForm(t, app, otherCookie, "/industry/structures/", foreign); code != http.StatusSeeOther {
		t.Fatalf("foreign edit status %d", code)
	}
	got = step2AcceptanceReadFacility(t, app, id)
	if got.Name != "Acceptance Edited" || got.CourierISK != 100 {
		t.Fatalf("foreign edit changed facility = %+v", got)
	}
	if code, body := getPage(t, app, otherCookie, "/industry/structures/?edit="+strconv.FormatInt(id, 10)); code != http.StatusOK || strings.Contains(body, "Acceptance Edited") {
		t.Fatalf("foreign edit read status %d body contains private name: %v", code, strings.Contains(body, "Acceptance Edited"))
	}
	if code, _ := postForm(t, app, otherCookie, "/industry/structures/delete", url.Values{"id": {strconv.FormatInt(id, 10)}}); code != http.StatusSeeOther {
		t.Fatalf("foreign delete status %d", code)
	}
	if got = step2AcceptanceReadFacility(t, app, id); got.Name != "Acceptance Edited" {
		t.Fatalf("foreign delete removed facility = %+v", got)
	}

	if code, body := postForm(t, app, ownerCookie, "/industry/structures/delete", url.Values{"id": {strconv.FormatInt(id, 10)}}); code != http.StatusSeeOther {
		t.Fatalf("owner delete status %d %s", code, body)
	}
	var count int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE id=$1`, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("owner delete left facility: count=%d err=%v", count, err)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM industry_facility_rigs WHERE facility_id=$1`, id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("owner delete left rigs: count=%d err=%v", count, err)
	}
}

func TestIndustryStep2AcceptanceLegacyRowAndCourier(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryStep2AcceptanceSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")

	// This is the old row shape: no exact mode or rig rows are supplied. The
	// schema default must keep it a labeled legacy estimate, not invent a rig.
	var id int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,me_rig,te_rig,facility_tax_pct,sci_override_pct)
		VALUES($1,'Legacy Tier Row',30000142,35825,'manufacturing','t2','t2',1,3.5) RETURNING id`, user.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	got := step2AcceptanceReadFacility(t, app, id)
	if got.Mode != "legacy" || got.ME != "t2" || got.TE != "t2" || got.RigCount != 0 {
		t.Fatalf("old row migration state = %+v", got)
	}
	view := app.buildIndustryStructuresView(ctx, user.ID, url.Values{})
	if len(view.ComplexRows) != 1 || !view.ComplexRows[0].LegacyTier || !strings.Contains(view.ComplexRows[0].Warn, "Unbound") {
		t.Fatalf("legacy list row = %+v", view.ComplexRows)
	}
	beforeMat, beforeTime := view.ComplexRows[0].Mat, view.ComplexRows[0].Time
	if code, body := getPage(t, app, cookie, "/industry/structures/"); code != http.StatusOK ||
		!strings.Contains(body, "Legacy tier estimate · needs review") {
		t.Fatalf("legacy review label status %d body=%s", code, body)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := industryfac.ResolveExactManufacturing(ctx, tx, user.ID, id, 587); err == nil {
		t.Fatal("legacy tier row was treated as an exact fit")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// Courier values round-trip through the real edit endpoint and reload,
	// while the current displayed material/time estimate stays unchanged.
	courier := step2AcceptanceForm("Legacy Tier Row")
	courier.Set("id", strconv.FormatInt(id, 10))
	courier.Set("courier_isk", "100")
	courier.Set("courier_m3", "10")
	courier.Set("courier_pct", "2")
	if code, body := postForm(t, app, cookie, "/industry/structures/", courier); code != http.StatusSeeOther {
		t.Fatalf("courier edit status %d %s", code, body)
	}
	got = step2AcceptanceReadFacility(t, app, id)
	if got.Mode != "legacy" || got.ME != "t2" || got.TE != "t2" || got.CourierISK != 100 || got.CourierM3 != 10 || got.CourierPct != 2 {
		t.Fatalf("courier round trip = %+v", got)
	}
	view = app.buildIndustryStructuresView(ctx, user.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if view.Form.CourierISK != "100" || view.Form.CourierM3 != "10" || view.Form.CourierPct != "2" {
		t.Fatalf("courier edit reload = %+v", view.Form)
	}
	if len(view.ComplexRows) != 1 || view.ComplexRows[0].Mat != beforeMat || view.ComplexRows[0].Time != beforeTime {
		t.Fatalf("courier changed current estimate: before %s/%s after %+v", beforeMat, beforeTime, view.ComplexRows)
	}

	// Legacy consumers still receive the original tier settings.
	options := industryfac.Complexes(ctx, app, user.ID, nil)
	found := false
	for _, option := range options {
		if option.SavedID == id {
			found = true
			if option.RigFitMode != "legacy" || option.Fac.MERig != reactionplan.RigT2 || option.Fac.TERig != reactionplan.RigT2 {
				t.Fatalf("legacy consumer option = %+v", option)
			}
		}
	}
	if !found {
		t.Fatal("legacy facility missing from legacy consumer options")
	}
}

func TestIndustryStep2AcceptanceExactEmptyAndLegacyOptOut(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryStep2AcceptanceSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")

	create := step2AcceptanceForm("Exact Empty Transition")
	create.Set("exact_fit", "1")
	create["rig_slot"] = []string{"37154", "", ""}
	if code, body := postForm(t, app, cookie, "/industry/structures/", create); code != http.StatusSeeOther {
		t.Fatalf("create populated exact status %d %s", code, body)
	}
	id := step2AcceptanceFacilityID(t, app, user.ID, "Exact Empty Transition")
	step2AcceptanceAssertRigs(t, app, id, 37154)

	// Clearing all three physical slots while explicitly requesting exact
	// mode is still an exact (empty) fit. The old T2 tier fields remain stored
	// for legacy consumers, but must not silently select legacy mode.
	empty := step2AcceptanceClone(create)
	empty.Set("id", strconv.FormatInt(id, 10))
	empty.Set("exact_fit", "1")
	empty["rig_slot"] = []string{"", "", ""}
	if code, body := postForm(t, app, cookie, "/industry/structures/", empty); code != http.StatusSeeOther {
		t.Fatalf("save empty exact status %d %s", code, body)
	}
	got := step2AcceptanceReadFacility(t, app, id)
	if got.Mode != "exact" || got.ME != "t2" || got.TE != "t2" || got.RigCount != 0 {
		t.Fatalf("empty exact transition = %+v", got)
	}
	step2AcceptanceAssertRigs(t, app, id)
	view := app.buildIndustryStructuresView(ctx, user.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if view.Form.RigFitMode != "exact" || !view.Form.ExactFit || view.Form.RigSlots[0].ID != "" || view.Form.RigSlots[1].ID != "" || view.Form.RigSlots[2].ID != "" {
		t.Fatalf("empty exact edit reload = %+v", view.Form)
	}

	// Unticking exact_fit omits the checkbox in the real browser form. That is
	// the deliberate opt-out back to the retained T2 legacy estimate.
	legacy := step2AcceptanceClone(empty)
	legacy.Del("exact_fit")
	legacy["rig_slot"] = []string{"", "", ""}
	if code, body := postForm(t, app, cookie, "/industry/structures/", legacy); code != http.StatusSeeOther {
		t.Fatalf("legacy opt-out status %d %s", code, body)
	}
	got = step2AcceptanceReadFacility(t, app, id)
	if got.Mode != "legacy" || got.ME != "t2" || got.TE != "t2" || got.RigCount != 0 {
		t.Fatalf("legacy opt-out = %+v", got)
	}
	view = app.buildIndustryStructuresView(ctx, user.ID, url.Values{"edit": {strconv.FormatInt(id, 10)}})
	if view.Form.RigFitMode != "legacy" || view.Form.ExactFit {
		t.Fatalf("legacy opt-out edit reload = %+v", view.Form)
	}
}

func TestIndustryStep2AcceptanceExactRigExamplesAndValidation(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryStep2AcceptanceSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,me_rig,te_rig)
		VALUES($1,'Exact Examples',30000142,35825,'manufacturing','t2','t2') RETURNING id`, user.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	for _, tc := range []struct {
		name string
		rigs []industryfac.FittedRig
	}{
		{"fourth slot", []industryfac.FittedRig{{Slot: 0, TypeID: 37154}, {Slot: 1, TypeID: 37155}, {Slot: 2, TypeID: 37156}, {Slot: 3, TypeID: 37155}}},
		{"wrong size", []industryfac.FittedRig{{Slot: 0, TypeID: 37157}}},
		{"duplicate group", []industryfac.FittedRig{{Slot: 0, TypeID: 37154}, {Slot: 1, TypeID: 43855}}},
		{"wrong hull", []industryfac.FittedRig{{Slot: 0, TypeID: 37158}}},
	} {
		if err := industryfac.ValidateExactRigFit(ctx, tx, 35825, tc.rigs); err == nil {
			t.Errorf("%s accepted: %+v", tc.name, tc.rigs)
		}
	}

	options, err := industryfac.SearchRigOptions(ctx, tx, 35825, "Rig")
	if err != nil {
		t.Fatal(err)
	}
	wantOptions := map[int64]bool{37154: true, 37155: true, 37156: true, 43855: true}
	if len(options) != len(wantOptions) {
		t.Fatalf("fit-constrained rig search = %+v", options)
	}
	for _, option := range options {
		if !wantOptions[option.TypeID] {
			t.Errorf("incompatible rig returned by search: %+v", option)
		}
		if option.TypeID == 37154 && option.Families != "Basic small ships" {
			t.Errorf("rig family = %q, want Basic small ships", option.Families)
		}
	}

	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, id, []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}); err != nil {
		t.Fatal(err)
	}
	rifter, err := industryfac.ResolveExactManufacturing(ctx, tx, user.ID, id, 587)
	if err != nil || math.Abs(rifter.Factors.Material-0.9702) > 1e-9 {
		t.Fatalf("Rifter exact factors = %+v, err=%v", rifter, err)
	}
	jaguar, err := industryfac.ResolveExactManufacturing(ctx, tx, user.ID, id, 11400)
	if err != nil || math.Abs(jaguar.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("Jaguar exact factors = %+v, err=%v", jaguar, err)
	}
	if _, err := industryfac.ResolveExactManufacturing(ctx, tx, other.ID, id, 587); err == nil {
		t.Fatal("foreign user resolved exact facility factors")
	}

	if err := industryfac.SaveExactRigFit(ctx, tx, user.ID, id, []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}); err != nil {
		t.Fatal(err)
	}
	rifter, err = industryfac.ResolveExactManufacturing(ctx, tx, user.ID, id, 587)
	if err != nil || math.Abs(rifter.Factors.Material-0.99) > 1e-9 {
		t.Fatalf("reverse-rig Rifter factors = %+v, err=%v", rifter, err)
	}
	jaguar, err = industryfac.ResolveExactManufacturing(ctx, tx, user.ID, id, 11400)
	if err != nil || math.Abs(jaguar.Factors.Material-0.9702) > 1e-9 {
		t.Fatalf("reverse-rig Jaguar factors = %+v, err=%v", jaguar, err)
	}
}

func TestIndustryStep2AcceptanceCourierValidation(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedIndustryStep2AcceptanceSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")

	for _, tc := range []struct {
		name  string
		field string
		value string
	}{
		{"negative X", "courier_isk", "-1"},
		{"infinite X", "courier_isk", "+Inf"},
		{"NaN X", "courier_isk", "NaN"},
		{"zero Y", "courier_m3", "0"},
		{"negative Y", "courier_m3", "-1"},
		{"NaN Y", "courier_m3", "NaN"},
		{"negative Z", "courier_pct", "-1"},
		{"infinite Z", "courier_pct", "+Inf"},
		{"NaN Z", "courier_pct", "NaN"},
	} {
		form := step2AcceptanceForm("Invalid Courier " + tc.name)
		form.Set(tc.field, tc.value)
		if code, body := postForm(t, app, cookie, "/industry/structures/", form); code != http.StatusSeeOther {
			t.Errorf("%s status %d %s", tc.name, code, body)
		}
		var count int
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM user_industry_facilities WHERE user_id=$1 AND name=$2`, user.ID, form.Get("name")).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s was saved: count=%d err=%v", tc.name, count, err)
		}
	}

	// X and Z may be zero; Y must remain positive. An invalid edit must not
	// overwrite the last valid courier settings.
	valid := step2AcceptanceForm("Courier Zero Boundaries")
	valid.Set("courier_isk", "0")
	valid.Set("courier_m3", "0.000001")
	valid.Set("courier_pct", "0")
	if code, body := postForm(t, app, cookie, "/industry/structures/", valid); code != http.StatusSeeOther {
		t.Fatalf("valid zero-boundary courier status %d %s", code, body)
	}
	id := step2AcceptanceFacilityID(t, app, user.ID, "Courier Zero Boundaries")
	got := step2AcceptanceReadFacility(t, app, id)
	if got.CourierISK != 0 || math.Abs(got.CourierM3-0.000001) > 1e-12 || got.CourierPct != 0 {
		t.Fatalf("zero-boundary courier = %+v", got)
	}
	invalidEdit := step2AcceptanceClone(valid)
	invalidEdit.Set("id", strconv.FormatInt(id, 10))
	invalidEdit.Set("name", "Must Not Overwrite")
	invalidEdit.Set("courier_m3", "0")
	if code, _ := postForm(t, app, cookie, "/industry/structures/", invalidEdit); code != http.StatusSeeOther {
		t.Fatalf("invalid edit status %d", code)
	}
	got = step2AcceptanceReadFacility(t, app, id)
	if got.Name != "Courier Zero Boundaries" || math.Abs(got.CourierM3-0.000001) > 1e-12 {
		t.Fatalf("invalid edit overwrote courier settings = %+v", got)
	}
}
