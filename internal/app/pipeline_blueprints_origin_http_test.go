package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
)

func seedBlueprintOriginHTTP(t *testing.T, app *Application) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Invented Blueprint',1,0),(92001,'Invented Product',1,0),
		 (93001,'Origin Blueprint A',1,0),(93002,'Other Origin',1,0),
		 (34201,'Decryptor I',1,1304)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,1,3600,false)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		 VALUES(93001,91001,1,0.4)`,
		`INSERT INTO sde_attribute_types(attribute_id,name,default_value)
		 VALUES(1112,'inventionProbabilityMultiplier',1),(1113,'inventionMEModifier',0),
		       (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value)
		 VALUES(34201,1112,1.2),(34201,1113,2),(34201,1114,4),(34201,1124,1)
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func postBlueprintForm(app *Application, cookie *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec
}

func TestPipelineBlueprintInventionSettingsHTTP(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	seedBlueprintOriginHTTP(t, app)
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")

	selection := "/industry/blueprints/?kind=blueprint&recipe=91001"
	code, body := getPage(t, app, cookie, selection)
	if code != http.StatusOK || !strings.Contains(body, "Invented Blueprint") ||
		!strings.Contains(body, "Invented Product") || !strings.Contains(body, "Origin Blueprint A") ||
		!strings.Contains(body, "Decryptor I") || !strings.Contains(body, "Add defaults") ||
		!strings.Contains(body, `name="settings_token"`) {
		t.Fatalf("new invention selection %d %s", code, body)
	}

	form := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"91001"},
		"make": {"make"}, "me": {"10"}, "te": {"20"}, "max_runs": {"5"},
		"facility": {""}, "origin": {"93001"}, "decryptor": {"34201"},
	}
	rec := postBlueprintForm(app, cookie, "/industry/blueprints/", form)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/industry/blueprints/" {
		t.Fatalf("save invention default: status %d location %q body %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}

	code, body = getPage(t, app, cookie, "/industry/blueprints/")
	if code != http.StatusOK || !strings.Contains(body, "Invented Blueprint") || !strings.Contains(body, "Invented Product") ||
		!strings.Contains(body, "10 / 20") || !strings.Contains(body, "Origin chosen") || !strings.Contains(body, "Decryptor I") ||
		!strings.Contains(body, `name="settings_token"`) {
		t.Fatalf("invention defaults list %d %s", code, body)
	}
	code, body = getPage(t, app, cookie, selection)
	if code != http.StatusOK || !strings.Contains(body, "Edit defaults") ||
		!strings.Contains(body, `value="93001" selected`) || !strings.Contains(body, `value="34201" selected`) {
		t.Fatalf("invention edit form %d %s", code, body)
	}
	// The old blueprint settings path remains a working alias.
	code, body = getPage(t, app, cookie, "/industry/pipelines/blueprints/?kind=blueprint&recipe=91001")
	if code != http.StatusOK || !strings.Contains(body, "Edit defaults") {
		t.Fatalf("old blueprint settings alias %d %s", code, body)
	}

	// An origin that does not invent this blueprint is rejected.
	bad := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"91001"},
		"make": {"make"}, "me": {"10"}, "te": {"20"}, "max_runs": {"5"},
		"facility": {""}, "origin": {"93002"}, "decryptor": {""},
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", bad)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Could not save these settings") {
		t.Fatalf("invalid origin save: status %d body %s", rec.Code, rec.Body.String())
	}
	code, body = getPage(t, app, cookie, selection)
	if code != http.StatusOK || !strings.Contains(body, `value="93001" selected`) {
		t.Fatalf("invalid origin changed saved default %d %s", code, body)
	}

	// An unpublished or mismatched selection query is not a valid recipe.
	if code, _ := getPage(t, app, cookie, "/industry/blueprints/?kind=reaction&recipe=91001"); code != http.StatusNotFound {
		t.Fatalf("mismatched selection kind status = %d, want 404", code)
	}
	if code, _ := getPage(t, app, cookie, "/industry/blueprints/?kind=blueprint&recipe=999999"); code != http.StatusNotFound {
		t.Fatalf("missing selection status = %d, want 404", code)
	}

	// Facility eligibility is enforced inside SaveBlueprintDefault through the
	// Store.ResolveSite hook: a valid exact site saves, while legacy, foreign
	// and missing-product sites are rejected at the HTTP boundary.
	seedFacilitySelectionSDE(t, app)
	if _, err := app.pool.Exec(context.Background(), `INSERT INTO sde_types(type_id,name,published,group_id)
		VALUES(691,'Rifter Blueprint',1,0);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		VALUES(691,587,1,false)`); err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	validSite := insertSelectionFacility(t, app, user.ID, "Valid Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true,
		[]industryfac.FittedRig{{Slot: 0, TypeID: 37154}}, []int64{35878}, true)
	legacySite := insertSelectionFacility(t, app, user.ID, "Legacy Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	foreignSite := insertSelectionFacility(t, app, other.ID, "Foreign Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true,
		[]industryfac.FittedRig{{Slot: 0, TypeID: 37154}}, []int64{35878}, true)

	facilityForm := func(recipe int64, site int64) url.Values {
		return url.Values{
			"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {strconv.FormatInt(recipe, 10)},
			"make": {"make"}, "me": {"0"}, "te": {"0"}, "max_runs": {"1"},
			"facility": {strconv.FormatInt(site, 10)}, "origin": {""}, "decryptor": {""},
		}
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", facilityForm(691, validSite))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("valid site default save status %d body %s", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name   string
		recipe int64
		site   int64
	}{
		{"legacy site", 691, legacySite},
		{"foreign site", 691, foreignSite},
		{"missing product SDE", 91001, validSite},
	} {
		rec = postBlueprintForm(app, cookie, "/industry/blueprints/", facilityForm(tc.recipe, tc.site))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Could not save these settings") {
			t.Fatalf("%s: status %d body %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Legacy saved defaults remain readable and editable even when their
	// recipe is no longer present in the stored SDE.
	if _, err := app.pool.Exec(context.Background(), `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,'blueprint',999999,3,2,4)`, user.ID); err != nil {
		t.Fatal(err)
	}
	code, body = getPage(t, app, cookie, "/industry/blueprints/")
	if code != http.StatusOK || !strings.Contains(body, "Blueprint #999999") {
		t.Fatalf("legacy default list %d %s", code, body)
	}
	code, body = getPage(t, app, cookie, "/industry/blueprints/?kind=blueprint&recipe=999999")
	if code != http.StatusOK || !strings.Contains(body, "Edit defaults") || !strings.Contains(body, "Blueprint #999999") {
		t.Fatalf("legacy default edit %d %s", code, body)
	}

	// Optimistic tokens: stale update/delete return a conflict notice without
	// writing, while current tokens update and delete normally.
	store := pipeline.Store{Pool: app.pool}
	findDefault := func(kind string, recipeID int64) pipeline.BlueprintDefault {
		t.Helper()
		defaults, err := store.ListBlueprintDefaults(context.Background(), user.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range defaults {
			if d.RecipeKind == kind && d.RecipeID == recipeID {
				return d
			}
		}
		return pipeline.BlueprintDefault{}
	}
	legacy := findDefault("blueprint", 999999)
	if legacy.RecipeID == 0 {
		t.Fatal("legacy default missing before token checks")
	}
	legacyToken := pipeline.BlueprintDefaultToken(&legacy)

	// An unpublished recipe is still not writable even with its current token.
	unpublished := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"999999"},
		"make": {"make"}, "me": {"3"}, "te": {"2"}, "max_runs": {"99"},
		"facility": {""}, "origin": {""}, "decryptor": {""}, "settings_token": {legacyToken},
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", unpublished)
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "another tab") {
		t.Fatalf("unpublished recipe write: status %d body %s", rec.Code, rec.Body.String())
	}
	if current := findDefault("blueprint", 999999); current.MaxRunsPerLine != 4 {
		t.Fatalf("unpublished write changed max_runs=%d, want 4", current.MaxRunsPerLine)
	}

	// Positive token flows use a published, eligible recipe with its valid site.
	eligible := findDefault("blueprint", 691)
	if eligible.RecipeID == 0 || eligible.FacilityID == nil || *eligible.FacilityID != validSite {
		t.Fatalf("eligible default missing before token checks: %+v", eligible)
	}
	token0 := pipeline.BlueprintDefaultToken(&eligible)
	staleSave := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"691"},
		"make": {"make"}, "me": {"0"}, "te": {"0"}, "max_runs": {"99"},
		"facility": {strconv.FormatInt(validSite, 10)}, "origin": {""}, "decryptor": {""},
		"settings_token": {token0 + "-stale"},
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", staleSave)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "another tab") {
		t.Fatalf("stale settings update: status %d body %s", rec.Code, rec.Body.String())
	}
	if current := findDefault("blueprint", 691); current.MaxRunsPerLine != 1 {
		t.Fatalf("stale update wrote max_runs=%d, want 1", current.MaxRunsPerLine)
	}

	validSave := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"691"},
		"make": {"make"}, "me": {"0"}, "te": {"0"}, "max_runs": {"7"},
		"facility": {strconv.FormatInt(validSite, 10)}, "origin": {""}, "decryptor": {""},
		"settings_token": {token0},
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", validSave)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("valid token update: status %d body %s", rec.Code, rec.Body.String())
	}
	updated := findDefault("blueprint", 691)
	if updated.MaxRunsPerLine != 7 {
		t.Fatalf("valid update max_runs=%d, want 7", updated.MaxRunsPerLine)
	}
	token1 := pipeline.BlueprintDefaultToken(&updated)

	staleDelete := url.Values{
		"action": {"delete"}, "kind": {"blueprint"}, "recipe_id": {"691"}, "settings_token": {token0},
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", staleDelete)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "another tab") {
		t.Fatalf("stale delete: status %d body %s", rec.Code, rec.Body.String())
	}
	if current := findDefault("blueprint", 691); current.RecipeID == 0 {
		t.Fatal("stale delete removed the row")
	}

	validDelete := url.Values{
		"action": {"delete"}, "kind": {"blueprint"}, "recipe_id": {"691"}, "settings_token": {token1},
	}
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", validDelete)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("valid delete: status %d body %s", rec.Code, rec.Body.String())
	}
	if current := findDefault("blueprint", 691); current.RecipeID != 0 {
		t.Fatalf("valid delete left row: %+v", current)
	}
}
