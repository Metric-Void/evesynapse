package pipelines

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/pipeline"
)

type defaultsPageTestDeps struct {
	module.Deps
	userID   int64
	pool     *pgxpool.Pool
	queries  *db.Queries
	rendered bool
	status   int
	page     string
	data     any
}

func (d *defaultsPageTestDeps) UserID(context.Context) int64 { return d.userID }
func (d *defaultsPageTestDeps) PGPool() *pgxpool.Pool        { return d.pool }
func (d *defaultsPageTestDeps) DB() *db.Queries              { return d.queries }
func (d *defaultsPageTestDeps) PageShell(context.Context) module.ShellData {
	return module.ShellData{}
}
func (d *defaultsPageTestDeps) Render(_ context.Context, w http.ResponseWriter, status int, page string, data any) {
	d.rendered, d.status, d.page, d.data = true, status, page, data
	w.WriteHeader(status)
}

func seedDefaultsHTTPTestSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Invented Blueprint',1,0),(92001,'Invented Product',1,0),
		 (91002,'Reaction Formula',1,0),(92002,'Reaction Product',1,0),
		 (91003,'Hidden Blueprint',0,0),(92003,'Hidden Product',1,0),
		 (93001,'Origin Blueprint A',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,copying_time_seconds,is_reaction) VALUES
		 (91001,92001,1,3600,120,false),(91002,92002,1,0,0,true),(91003,92003,1,0,0,false)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (93001,91001,1,0.4)`,
		`INSERT INTO sde_attribute_types(attribute_id,name,default_value)
		 VALUES (1112,'inventionProbabilityMultiplier',1),(1113,'inventionMEModifier',0),
		       (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := pool.Exec(context.Background(), query); err != nil {
			t.Fatalf("seed defaults HTTP SDE: %v", err)
		}
	}
}

func newDefaultsTestPage(pool *pgxpool.Pool, userID int64) (page, *defaultsPageTestDeps, *pipeline.Store) {
	deps := &defaultsPageTestDeps{userID: userID, pool: pool, queries: db.New(pool)}
	store := pipeline.Store{Pool: pool}
	return page{Deps: deps, store: store}, deps, &store
}

func defaultsGet(p page, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	p.showDefaults(rec, req)
	return rec
}

func defaultsPost(p page, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, defaultsPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		panic(err)
	}
	rec := httptest.NewRecorder()
	p.saveDefaults(rec, req)
	return rec
}

func addBatchRow(form url.Values, index int, fields map[string]string) {
	prefix := "row." + strconv.Itoa(index) + "."
	for key, value := range fields {
		form.Set(prefix+key, value)
	}
}

func rowFields(kind string, recipeID int64, token string, mutate func(map[string]string)) map[string]string {
	fields := map[string]string{
		"scope": "", "kind": kind, "recipe_id": strconv.FormatInt(recipeID, 10), "settings_token": token,
		"make": "make", "me": "0", "te": "0", "max_runs": "1",
		"facility": "", "origin": "", "decryptor": "",
	}
	if mutate != nil {
		mutate(fields)
	}
	return fields
}

func findExactRule(t *testing.T, store *pipeline.Store, userID int64, kind string, recipeID int64) (pipeline.BlueprintDefaultChange, bool) {
	t.Helper()
	rules, err := store.ListBlueprintDefaultRules(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.Scope == "" && rule.Default.RecipeKind == kind && rule.Default.RecipeID == recipeID {
			return rule, true
		}
	}
	return pipeline.BlueprintDefaultChange{}, false
}

func TestDefaultsTemplateBlueprintIcons(t *testing.T) {
	components, err := os.ReadFile("../templates/item_components.html")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../templates/pipeline_blueprints.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.New("pipeline_blueprints").Funcs(template.FuncMap{
		"itemRef":   func(id int64, name string) itemsheet.ItemRef { return itemsheet.NewItemRef(id, name) },
		"battleNum": func(v int64) string { return strconv.FormatInt(v, 10) },
	})
	template.Must(tmpl.Parse(string(components)))
	template.Must(tmpl.Parse(string(raw)))
	view := &defaultsView{
		NewToken: "token", Scopes: pipeline.BlueprintDefaultScopes(),
		Rows: []defaultEditRow{
			{
				RecipeName: "Invented Blueprint", ProductName: "Invented Product",
				Default: pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 1},
			},
			{
				RecipeName: "Reaction Formula", ProductName: "Reaction Product",
				Default: pipeline.BlueprintDefault{RecipeKind: "reaction", RecipeID: 91002, MakeProduct: true, MaxRunsPerLine: 1},
			},
			{
				Scope:   "basic_reaction",
				Default: pipeline.BlueprintDefault{RecipeKind: "", RecipeID: 0, MakeProduct: true, MaxRunsPerLine: 1},
			},
		},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", view); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`src="https://images.evetech.net/types/91001/bp?size=64"`,
		`src="https://images.evetech.net/types/91002/bp?size=64"`,
		`data-fallback-src="/static/img/item.svg"`,
		`class="itm itm--sm"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("blueprints template missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`types/91001/icon`, `types/91002/icon`, `types/0/bp`, `types/0/icon`,
	} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("blueprints template rendered bogus icon %q", unwanted)
		}
	}
	if got := strings.Count(html, `class="itm-icon"`); got != 2 {
		t.Fatalf("blueprints template exact row icon count = %d, want 2 (group rows must stay iconless)", got)
	}
}

func TestParseDefaultBatchIndexedRows(t *testing.T) {
	newToken := pipeline.BlueprintDefaultToken(nil)
	form := url.Values{
		"action":               {"batch"},
		"row.2.scope":          {""},
		"row.2.kind":           {"reaction"},
		"row.2.recipe_id":      {"91002"},
		"row.2.settings_token": {newToken},
		"row.2.make":           {"buy"},
		"row.2.me":             {"0"},
		"row.2.te":             {"0"},
		"row.2.max_runs":       {"4"},
		"row.2.facility":       {""},
		"row.2.origin":         {""},
		"row.2.decryptor":      {""},
		"row.0.scope":          {""},
		"row.0.kind":           {"blueprint"},
		"row.0.recipe_id":      {"91001"},
		"row.0.settings_token": {"token-0"},
		"row.0.make":           {"make"},
		"row.0.me":             {"10"},
		"row.0.te":             {"20"},
		"row.0.max_runs":       {"5"},
		"row.0.facility":       {"12"},
		"row.0.origin":         {"93001"},
		"row.0.decryptor":      {"34201"},
		"row.5.scope":          {""},
		"row.5.kind":           {"blueprint"},
		"row.5.recipe_id":      {"91004"},
		"row.5.settings_token": {"token-5"},
		"row.5.remove":         {"1"},
		"row.5.make":           {"ignored"},
		"unrelated":            {"value"},
	}
	changes, err := parseDefaultBatch(form)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 {
		t.Fatalf("changes = %d, want 3: %+v", len(changes), changes)
	}
	first := changes[0]
	if first.Scope != "" || first.Token != "token-0" || first.Remove ||
		first.Default.RecipeKind != "blueprint" || first.Default.RecipeID != 91001 ||
		!first.Default.MakeProduct || first.Default.MaterialEfficiency != 10 || first.Default.TimeEfficiency != 20 ||
		first.Default.MaxRunsPerLine != 5 || first.Default.FacilityID == nil || *first.Default.FacilityID != 12 ||
		first.Default.OriginID == nil || *first.Default.OriginID != 93001 ||
		first.Default.DecryptorTypeID == nil || *first.Default.DecryptorTypeID != 34201 {
		t.Fatalf("first change = %+v", first)
	}
	second := changes[1]
	if second.Default.RecipeKind != "reaction" || second.Default.RecipeID != 91002 || second.Default.MakeProduct ||
		second.Default.MaterialEfficiency != 0 || second.Default.TimeEfficiency != 0 || second.Default.MaxRunsPerLine != 4 ||
		second.Default.FacilityID != nil || second.Default.OriginID != nil || second.Default.DecryptorTypeID != nil {
		t.Fatalf("second change = %+v", second)
	}
	third := changes[2]
	if !third.Remove || third.Token != "token-5" || third.Default.RecipeKind != "blueprint" || third.Default.RecipeID != 91004 {
		t.Fatalf("remove change = %+v", third)
	}
}

func TestParseDefaultBatchDefaultsEmptyToken(t *testing.T) {
	form := url.Values{
		"row.0.kind":      {"blueprint"},
		"row.0.recipe_id": {"91001"},
		"row.0.make":      {"buy"},
		"row.0.me":        {"1"},
		"row.0.te":        {"2"},
		"row.0.max_runs":  {"3"},
		"row.0.facility":  {""},
		"row.0.origin":    {""},
		"row.0.decryptor": {""},
	}
	changes, err := parseDefaultBatch(form)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Token != pipeline.BlueprintDefaultToken(nil) || changes[0].Scope != "" {
		t.Fatalf("default token change = %+v", changes)
	}
}

func TestParseDefaultBatchRejectsInvalidRows(t *testing.T) {
	token := pipeline.BlueprintDefaultToken(nil)
	cases := []struct {
		name string
		form url.Values
	}{
		{"empty", url.Values{"action": {"batch"}}},
		{"bad index", url.Values{"row.x.kind": {"blueprint"}}},
		{"negative index", url.Values{"row.-1.kind": {"blueprint"}}},
		{"nested field", url.Values{"row.0.make.extra": {"make"}}},
		{"missing field suffix", url.Values{"row.0.": {"make"}}},
		{"duplicate index field", url.Values{"row.0.make": {"make", "buy"}}},
		{"duplicate target", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, nil))
			addBatchRow(f, 1, rowFields("blueprint", 91001, token, nil))
			return f
		}()},
		{"missing kind", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { delete(m, "kind") }))
			return f
		}()},
		{"missing recipe", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["recipe_id"] = "0" }))
			return f
		}()},
		{"invalid recipe text", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["recipe_id"] = "abc" }))
			return f
		}()},
		{"unknown scope", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["scope"] = "not-a-scope" }))
			return f
		}()},
		{"scope with recipe", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["scope"] = "all" }))
			return f
		}()},
		{"make invalid", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["make"] = "both" }))
			return f
		}()},
		{"me out of range", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["me"] = "11" }))
			return f
		}()},
		{"te out of range", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["te"] = "-1" }))
			return f
		}()},
		{"reaction efficiency", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("reaction", 91002, token, func(m map[string]string) { m["me"] = "2" }))
			return f
		}()},
		{"reaction origin", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("reaction", 91002, token, func(m map[string]string) { m["origin"] = "93001" }))
			return f
		}()},
		{"max runs zero", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["max_runs"] = "0" }))
			return f
		}()},
		{"foreign facility text", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["facility"] = "-2" }))
			return f
		}()},
		{"invalid remove", func() url.Values {
			f := url.Values{}
			addBatchRow(f, 0, rowFields("blueprint", 91001, token, func(m map[string]string) { m["remove"] = "maybe" }))
			return f
		}()},
	}
	for _, tc := range cases {
		if changes, err := parseDefaultBatch(tc.form); err == nil {
			t.Fatalf("%s accepted: %+v", tc.name, changes)
		}
	}
}

func findScopeRule(t *testing.T, store *pipeline.Store, userID int64, scope string) (pipeline.BlueprintDefaultChange, bool) {
	t.Helper()
	rules, err := store.ListBlueprintDefaultRules(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.Scope == scope {
			return rule, true
		}
	}
	return pipeline.BlueprintDefaultChange{}, false
}

func TestParseDefaultBatchScopedRules(t *testing.T) {
	existing := pipeline.BlueprintDefault{MakeProduct: true, MaxRunsPerLine: 2}
	existingToken := pipeline.BlueprintDefaultToken(&existing)
	newToken := pipeline.BlueprintDefaultToken(nil)
	form := url.Values{
		"row.0.scope":          {"gas"},
		"row.0.kind":           {""},
		"row.0.recipe_id":      {""},
		"row.0.settings_token": {existingToken},
		"row.0.make":           {"buy"},
		"row.0.me":             {"0"},
		"row.0.te":             {"0"},
		"row.0.max_runs":       {"2"},
		"row.0.facility":       {""},
		"row.0.origin":         {""},
		"row.0.decryptor":      {""},
		"row.1.scope":          {"all"},
		"row.1.kind":           {""},
		"row.1.recipe_id":      {"0"},
		"row.1.settings_token": {newToken},
		"row.1.make":           {"make"},
		"row.1.me":             {"5"},
		"row.1.te":             {"7"},
		"row.1.max_runs":       {"3"},
		"row.1.facility":       {""},
		"row.1.origin":         {"93001"},
		"row.1.decryptor":      {""},
	}
	changes, err := parseDefaultBatch(form)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 {
		t.Fatalf("scoped changes = %d, want 2", len(changes))
	}
	if changes[0].Scope != "gas" || changes[0].Token != existingToken || changes[0].Remove ||
		changes[0].Default.RecipeKind != "" || changes[0].Default.RecipeID != 0 ||
		changes[0].Default.MakeProduct || changes[0].Default.MaxRunsPerLine != 2 {
		t.Fatalf("gas scoped change = %+v", changes[0])
	}
	all := changes[1]
	if all.Scope != "all" || all.Token != newToken || !all.Default.MakeProduct ||
		all.Default.MaterialEfficiency != 5 || all.Default.TimeEfficiency != 7 || all.Default.MaxRunsPerLine != 3 ||
		all.Default.OriginID == nil || *all.Default.OriginID != 93001 ||
		all.Default.RecipeKind != "" || all.Default.RecipeID != 0 {
		t.Fatalf("all scoped change = %+v", all)
	}

	remove, err := parseDefaultBatch(url.Values{
		"row.0.scope":          {"all"},
		"row.0.settings_token": {"remove-token"},
		"row.0.remove":         {"true"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(remove) != 1 || !remove[0].Remove || remove[0].Scope != "all" || remove[0].Token != "remove-token" ||
		remove[0].Default.RecipeKind != "" || remove[0].Default.RecipeID != 0 {
		t.Fatalf("scoped remove = %+v", remove)
	}

	for name, form := range map[string]url.Values{
		"scope kind mismatch": {
			"row.0.scope": {"gas"}, "row.0.kind": {"blueprint"}, "row.0.make": {"buy"},
			"row.0.me": {"0"}, "row.0.te": {"0"}, "row.0.max_runs": {"1"},
		},
		"duplicate scope rows": {
			"row.0.scope": {"all"}, "row.0.make": {"buy"}, "row.0.me": {"0"}, "row.0.te": {"0"}, "row.0.max_runs": {"1"},
			"row.1.scope": {"all"}, "row.1.make": {"buy"}, "row.1.me": {"0"}, "row.1.te": {"0"}, "row.1.max_runs": {"2"},
		},
		"scoped recipe nonzero": {
			"row.0.scope": {"all"}, "row.0.recipe_id": {"91001"}, "row.0.make": {"buy"},
			"row.0.me": {"0"}, "row.0.te": {"0"}, "row.0.max_runs": {"1"},
		},
		"reaction scope efficiency": {
			"row.0.scope": {"gas"}, "row.0.make": {"buy"}, "row.0.me": {"1"}, "row.0.te": {"0"}, "row.0.max_runs": {"1"},
		},
		"reaction scope origin": {
			"row.0.scope": {"gas"}, "row.0.make": {"buy"}, "row.0.me": {"0"}, "row.0.te": {"0"}, "row.0.max_runs": {"1"},
			"row.0.origin": {"93001"},
		},
	} {
		if got, err := parseDefaultBatch(form); err == nil {
			t.Fatalf("%s accepted: %+v", name, got)
		}
	}
}

func TestDefaultsBatchHTTPScopedRules(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedDefaultsHTTPTestSDE(t, pool)
	userID := createPipelinesTestUser(t, pool)
	p, deps, store := newDefaultsTestPage(pool, userID)
	newToken := pipeline.BlueprintDefaultToken(nil)

	form := url.Values{"action": {"batch"}}
	addBatchRow(form, 0, rowFields("blueprint", 91001, newToken, func(m map[string]string) {
		m["max_runs"] = "3"
	}))
	addBatchRow(form, 1, map[string]string{
		"scope": "gas", "kind": "", "recipe_id": "", "settings_token": newToken,
		"make": "buy", "me": "0", "te": "0", "max_runs": "4",
		"facility": "", "origin": "", "decryptor": "",
	})
	addBatchRow(form, 2, map[string]string{
		"scope": "all", "kind": "", "recipe_id": "", "settings_token": newToken,
		"make": "make", "me": "5", "te": "7", "max_runs": "6",
		"facility": "", "origin": "93001", "decryptor": "",
	})
	rec := defaultsPost(p, form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("scoped batch save status %d body %s", rec.Code, rec.Body.String())
	}
	rules, err := store.ListBlueprintDefaultRules(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 3 {
		t.Fatalf("saved rules = %+v, want 3", rules)
	}
	allRule, ok := findScopeRule(t, store, userID, "all")
	if !ok {
		t.Fatal("all scope rule missing")
	}
	if allRule.Default.RecipeKind != "" || allRule.Default.RecipeID != 0 ||
		allRule.Default.MaterialEfficiency != 5 || allRule.Default.TimeEfficiency != 7 ||
		allRule.Default.MaxRunsPerLine != 6 || allRule.Default.OriginID == nil || *allRule.Default.OriginID != 93001 {
		t.Fatalf("all rule = %+v", allRule)
	}
	gasRule, ok := findScopeRule(t, store, userID, "gas")
	if !ok || gasRule.Default.MakeProduct || gasRule.Default.MaxRunsPerLine != 4 {
		t.Fatalf("gas rule = %+v ok=%v", gasRule, ok)
	}

	// View rows: exact first, then scoped rules in BlueprintDefaultScopes order.
	rec = defaultsGet(p, defaultsPath)
	if rec.Code != http.StatusOK {
		t.Fatalf("defaults page status %d body %s", rec.Code, rec.Body.String())
	}
	view, ok := deps.data.(*defaultsView)
	if !ok || len(view.Rows) != 3 {
		t.Fatalf("view rows = %+v", deps.data)
	}
	if view.Rows[0].Scope != "" || view.Rows[1].Scope != "all" || view.Rows[2].Scope != "gas" {
		t.Fatalf("row scopes = %q, %q, %q", view.Rows[0].Scope, view.Rows[1].Scope, view.Rows[2].Scope)
	}
	if view.Rows[1].Token != allRule.Token || view.Rows[2].Token != gasRule.Token ||
		view.Rows[1].RecipeName != "" || view.Rows[1].ProductName != "" || view.Rows[1].Default.RecipeKind != "" {
		t.Fatalf("scoped rows = %+v / %+v", view.Rows[1], view.Rows[2])
	}

	// Stale scoped token is rejected without writing.
	stale := url.Values{"action": {"batch"}}
	addBatchRow(stale, 0, map[string]string{
		"scope": "all", "kind": "", "recipe_id": "", "settings_token": allRule.Token + "-stale",
		"make": "make", "me": "5", "te": "7", "max_runs": "99",
		"facility": "", "origin": "", "decryptor": "",
	})
	rec = defaultsPost(p, stale)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("stale scoped batch status %d body %s", rec.Code, rec.Body.String())
	}
	if current, _ := findScopeRule(t, store, userID, "all"); current.Default.MaxRunsPerLine != 6 {
		t.Fatalf("stale scoped batch wrote max_runs=%d", current.Default.MaxRunsPerLine)
	}

	// Current token updates the scoped rule; duplicate scope rows are rejected.
	update := url.Values{"action": {"batch"}}
	addBatchRow(update, 0, map[string]string{
		"scope": "all", "kind": "", "recipe_id": "", "settings_token": allRule.Token,
		"make": "make", "me": "4", "te": "6", "max_runs": "8",
		"facility": "", "origin": "", "decryptor": "",
	})
	rec = defaultsPost(p, update)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("scoped update status %d body %s", rec.Code, rec.Body.String())
	}
	updated, _ := findScopeRule(t, store, userID, "all")
	if updated.Default.MaxRunsPerLine != 8 || updated.Default.MaterialEfficiency != 4 || updated.Default.TimeEfficiency != 6 ||
		updated.Token == "" || updated.Token == allRule.Token {
		t.Fatalf("updated all rule = %+v", updated)
	}
	duplicate := url.Values{"action": {"batch"}}
	addBatchRow(duplicate, 0, map[string]string{
		"scope": "all", "settings_token": updated.Token,
		"make": "make", "me": "4", "te": "6", "max_runs": "1",
	})
	addBatchRow(duplicate, 1, map[string]string{
		"scope": "all", "settings_token": updated.Token,
		"make": "make", "me": "4", "te": "6", "max_runs": "2",
	})
	rec = defaultsPost(p, duplicate)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate scoped batch status %d body %s", rec.Code, rec.Body.String())
	}
	if current, _ := findScopeRule(t, store, userID, "all"); current.Default.MaxRunsPerLine != 8 {
		t.Fatalf("duplicate scoped batch wrote max_runs=%d", current.Default.MaxRunsPerLine)
	}

	// Scoped removal with current token deletes only that scope.
	remove := url.Values{"action": {"batch"}}
	addBatchRow(remove, 0, map[string]string{
		"scope": "gas", "settings_token": gasRule.Token, "remove": "1",
	})
	rec = defaultsPost(p, remove)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("scoped remove status %d body %s", rec.Code, rec.Body.String())
	}
	if _, exists := findScopeRule(t, store, userID, "gas"); exists {
		t.Fatal("scoped remove kept the gas rule")
	}
	if _, exists := findScopeRule(t, store, userID, "all"); !exists {
		t.Fatal("scoped remove deleted an unrelated scope")
	}
}

func TestDefaultsPageLoadsDecryptorsOnEmptyPage(t *testing.T) {
	pool := openPipelinesTestDB(t)
	for _, query := range []string{
		`INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		 (1112,'inventionProbabilityMultiplier',1),(1113,'inventionMEModifier',0),
		 (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (34201,'Decryptor I',1,1304),(34202,'Decryptor II',1,1304)`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (34201,1112,1.2),(34201,1113,2),(34201,1114,4),(34201,1124,1),
		 (34202,1112,1.1),(34202,1113,0),(34202,1114,0),(34202,1124,0)`,
	} {
		if _, err := pool.Exec(context.Background(), query); err != nil {
			t.Fatalf("seed decryptor SDE: %v", err)
		}
	}
	userID := createPipelinesTestUser(t, pool)
	p, deps, _ := newDefaultsTestPage(pool, userID)

	// No saved defaults exist and no search has been run yet.
	rec := defaultsGet(p, defaultsPath)
	if rec.Code != http.StatusOK || !deps.rendered {
		t.Fatalf("empty defaults page status %d rendered=%v", rec.Code, deps.rendered)
	}
	view, ok := deps.data.(*defaultsView)
	if !ok {
		t.Fatalf("render data = %T", deps.data)
	}
	if len(view.Rows) != 0 || len(view.Defaults) != 0 {
		t.Fatalf("empty page rows=%d defaults=%d, want 0", len(view.Rows), len(view.Defaults))
	}
	if len(view.Decryptors) != 2 {
		t.Fatalf("empty page decryptors = %+v, want 2", view.Decryptors)
	}
	if view.Decryptors[0].TypeID != 34201 || view.Decryptors[0].Name != "Decryptor I" ||
		view.Decryptors[0].Probability != 1.2 || view.Decryptors[0].MaterialDelta != 2 ||
		view.Decryptors[0].TimeDelta != 4 || view.Decryptors[0].RunsDelta != 1 {
		t.Fatalf("first decryptor = %+v", view.Decryptors[0])
	}
	if view.Decryptors[1].TypeID != 34202 || view.Decryptors[1].Name != "Decryptor II" {
		t.Fatalf("second decryptor = %+v", view.Decryptors[1])
	}
}

func TestDefaultsSearchJSONPublishedAndSavedToken(t *testing.T) {

	pool := openPipelinesTestDB(t)
	seedDefaultsHTTPTestSDE(t, pool)
	userID := createPipelinesTestUser(t, pool)
	p, _, store := newDefaultsTestPage(pool, userID)
	ctx := context.Background()

	rec := defaultsGet(p, defaultsPath+"?find=Invented&format=json")
	if rec.Code != http.StatusOK {
		t.Fatalf("search status %d body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("search content type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("search cache control = %q", got)
	}
	var resp defaultSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode search: %v: %s", err, rec.Body.String())
	}
	newToken := pipeline.BlueprintDefaultToken(nil)
	if resp.Query != "Invented" || resp.NewToken != newToken || len(resp.Matches) != 1 {
		t.Fatalf("search response = %+v", resp)
	}
	match := resp.Matches[0]
	if match.RecipeID != 91001 || match.Kind != "blueprint" || match.ProductID != 92001 ||
		match.ProductName != "Invented Product" || match.RecipeName != "Invented Blueprint" ||
		!match.Inventable || match.Saved || match.Token != newToken {
		t.Fatalf("search match = %+v", match)
	}
	if len(match.Origins) != 1 || match.Origins[0].ID != 93001 || match.Origins[0].Name != "Origin Blueprint A" {
		t.Fatalf("search origins = %+v", match.Origins)
	}

	// Unpublished recipes and products stay hidden; an empty result is [].
	rec = defaultsGet(p, defaultsPath+"?find=Hidden&format=json")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Hidden Blueprint") ||
		strings.Contains(rec.Body.String(), "Hidden Product") ||
		!strings.Contains(rec.Body.String(), `"matches":[]`) {
		t.Fatalf("hidden search status %d body %s", rec.Code, rec.Body.String())
	}

	// Saved exact rows report saved=true with their current token.
	saved := pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 2}
	if err := store.SaveBlueprintDefault(ctx, userID, saved); err != nil {
		t.Fatal(err)
	}
	wantToken := pipeline.BlueprintDefaultToken(&saved)
	rec = defaultsGet(p, defaultsPath+"?find=Invented&format=json")
	if rec.Code != http.StatusOK {
		t.Fatalf("saved search status %d body %s", rec.Code, rec.Body.String())
	}
	resp = defaultSearchResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) != 1 || !resp.Matches[0].Saved || resp.Matches[0].Token != wantToken {
		t.Fatalf("saved search response = %+v, want token %s", resp, wantToken)
	}

	// Invalid search term and unauthenticated calls are JSON errors.
	rec = defaultsGet(p, defaultsPath+"?find=a&format=json")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") ||
		!strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("short search status %d headers %v body %s", rec.Code, rec.Header(), rec.Body.String())
	}
	anonymous, _, _ := newDefaultsTestPage(pool, 0)
	rec = defaultsGet(anonymous, defaultsPath+"?find=Invented&format=json")
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("anonymous search status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestDefaultsBatchHTTPCommitRejectAndLegacy(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedDefaultsHTTPTestSDE(t, pool)
	userID := createPipelinesTestUser(t, pool)
	p, deps, store := newDefaultsTestPage(pool, userID)
	ctx := context.Background()
	newToken := pipeline.BlueprintDefaultToken(nil)

	// Batch add a blueprint with an invention origin and a reaction.
	form := url.Values{"action": {"batch"}}
	addBatchRow(form, 0, rowFields("blueprint", 91001, newToken, func(m map[string]string) {
		m["make"], m["me"], m["te"], m["max_runs"], m["origin"] = "make", "10", "20", "5", "93001"
	}))
	addBatchRow(form, 1, rowFields("reaction", 91002, newToken, func(m map[string]string) {
		m["make"], m["max_runs"] = "buy", "3"
	}))
	rec := defaultsPost(p, form)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != defaultsPath {
		t.Fatalf("batch save status %d location %q body %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	rules, err := store.ListBlueprintDefaultRules(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("saved rules = %+v, want 2", rules)
	}
	blueprintRule, ok := findExactRule(t, store, userID, "blueprint", 91001)
	if !ok {
		t.Fatal("blueprint batch row missing")
	}
	b := blueprintRule.Default
	if !b.MakeProduct || b.MaterialEfficiency != 10 || b.TimeEfficiency != 20 || b.MaxRunsPerLine != 5 ||
		b.OriginID == nil || *b.OriginID != 93001 {
		t.Fatalf("saved blueprint row = %+v", b)
	}
	reactionRule, ok := findExactRule(t, store, userID, "reaction", 91002)
	if !ok || reactionRule.Default.MakeProduct || reactionRule.Default.MaxRunsPerLine != 3 {
		t.Fatalf("saved reaction row = %+v ok=%v", reactionRule, ok)
	}
	blueprintToken := blueprintRule.Token
	if blueprintToken == "" || blueprintToken != pipeline.BlueprintDefaultToken(&b) {
		t.Fatalf("blueprint batch token = %q, want %q", blueprintToken, pipeline.BlueprintDefaultToken(&b))
	}

	// The page lists rows with names, scoped selector, and batched origins.
	rec = defaultsGet(p, defaultsPath)
	if rec.Code != http.StatusOK || !deps.rendered || deps.page != "pipeline_blueprints.html" {
		t.Fatalf("defaults page status %d rendered=%v page=%q", rec.Code, deps.rendered, deps.page)
	}
	view, ok := deps.data.(*defaultsView)
	if !ok {
		t.Fatalf("render data = %T", deps.data)
	}
	if len(view.Rows) != 2 || len(view.Scopes) == 0 {
		t.Fatalf("view rows=%d scopes=%d", len(view.Rows), len(view.Scopes))
	}
	var blueprintRow, reactionRow *defaultEditRow
	for i := range view.Rows {
		switch view.Rows[i].Default.RecipeID {
		case 91001:
			blueprintRow = &view.Rows[i]
		case 91002:
			reactionRow = &view.Rows[i]
		}
	}
	if blueprintRow == nil || reactionRow == nil {
		t.Fatalf("view rows = %+v", view.Rows)
	}
	if blueprintRow.RecipeName != "Invented Blueprint" || blueprintRow.ProductName != "Invented Product" ||
		!blueprintRow.Inventable || len(blueprintRow.Origins) != 1 || blueprintRow.Origins[0].ID != 93001 ||
		blueprintRow.Token != blueprintToken || blueprintRow.Scope != "" {
		t.Fatalf("blueprint row = %+v", blueprintRow)
	}
	if reactionRow.Inventable || len(reactionRow.Origins) != 0 || reactionRow.RecipeName != "Reaction Formula" ||
		reactionRow.ProductName != "Reaction Product" {
		t.Fatalf("reaction row = %+v", reactionRow)
	}
	if len(view.Defaults) != 2 || view.Tokens[91001] != blueprintToken {
		t.Fatalf("legacy view fields defaults=%d tokens=%+v", len(view.Defaults), view.Tokens)
	}

	// Stale token: rejected with the conflict notice and no write.
	stale := url.Values{"action": {"batch"}}
	addBatchRow(stale, 0, rowFields("blueprint", 91001, blueprintToken+"-stale", func(m map[string]string) {
		m["max_runs"] = "99"
	}))
	rec = defaultsPost(p, stale)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "another tab") &&
		!(deps.data != nil && strings.Contains(deps.data.(*defaultsView).Notice, "another tab")) {
		t.Fatalf("stale batch status %d body %s", rec.Code, rec.Body.String())
	}
	if current, _ := findExactRule(t, store, userID, "blueprint", 91001); current.Default.MaxRunsPerLine != 5 {
		t.Fatalf("stale batch wrote max_runs=%d", current.Default.MaxRunsPerLine)
	}

	// Duplicate targets: rejected with no writes.
	duplicate := url.Values{"action": {"batch"}}
	addBatchRow(duplicate, 0, rowFields("blueprint", 91001, blueprintToken, func(m map[string]string) { m["max_runs"] = "8" }))
	addBatchRow(duplicate, 1, rowFields("blueprint", 91001, blueprintToken, func(m map[string]string) { m["max_runs"] = "9" }))
	rec = defaultsPost(p, duplicate)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate batch status %d body %s", rec.Code, rec.Body.String())
	}
	if current, _ := findExactRule(t, store, userID, "blueprint", 91001); current.Default.MaxRunsPerLine != 5 {
		t.Fatalf("duplicate batch wrote max_runs=%d", current.Default.MaxRunsPerLine)
	}

	// Unknown scope and unpublished/foreign recipe reject the whole batch.
	for name, badFields := range map[string]map[string]string{
		"unknown scope": rowFields("blueprint", 91001, blueprintToken, func(m map[string]string) { m["scope"] = "bogus-scope" }),
		"unpublished":   rowFields("blueprint", 91003, newToken, nil),
		"foreign site": rowFields("blueprint", 91001, blueprintToken, func(m map[string]string) {
			m["facility"], m["max_runs"] = "999999", "7"
		}),
	} {
		bad := url.Values{"action": {"batch"}}
		addBatchRow(bad, 0, badFields)
		// A valid sibling row must not be written when another row fails.
		addBatchRow(bad, 1, rowFields("reaction", 91002, reactionRule.Token, func(m map[string]string) { m["max_runs"] = "77" }))
		rec = defaultsPost(p, bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status %d body %s", name, rec.Code, rec.Body.String())
		}
		if current, _ := findExactRule(t, store, userID, "reaction", 91002); current.Default.MaxRunsPerLine != 3 {
			t.Fatalf("%s partially wrote reaction max_runs=%d", name, current.Default.MaxRunsPerLine)
		}
		if _, exists := findExactRule(t, store, userID, "blueprint", 91003); exists {
			t.Fatalf("%s wrote unpublished recipe", name)
		}
	}

	// Remove through the batch with the current token.
	remove := url.Values{
		"action":               {"batch"},
		"row.0.scope":          {""},
		"row.0.kind":           {"blueprint"},
		"row.0.recipe_id":      {"91001"},
		"row.0.settings_token": {blueprintToken},
		"row.0.remove":         {"1"},
	}
	rec = defaultsPost(p, remove)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("batch remove status %d body %s", rec.Code, rec.Body.String())
	}
	if _, exists := findExactRule(t, store, userID, "blueprint", 91001); exists {
		t.Fatal("batch remove kept the row")
	}

	// Stale batch remove is rejected and keeps the row.
	staleRemove := url.Values{
		"action":               {"batch"},
		"row.0.kind":           {"reaction"},
		"row.0.recipe_id":      {"91002"},
		"row.0.settings_token": {reactionRule.Token + "-stale"},
		"row.0.remove":         {"1"},
	}
	rec = defaultsPost(p, staleRemove)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("stale batch remove status %d body %s", rec.Code, rec.Body.String())
	}
	if _, exists := findExactRule(t, store, userID, "reaction", 91002); !exists {
		t.Fatal("stale batch remove deleted the row")
	}

	// Legacy single save/delete endpoints still work with optimistic tokens.
	legacySave := url.Values{
		"action": {"save"}, "kind": {"reaction"}, "recipe_id": {"91002"},
		"make": {"make"}, "me": {"0"}, "te": {"0"}, "max_runs": {"9"},
		"facility": {""}, "origin": {""}, "decryptor": {""}, "settings_token": {reactionRule.Token},
	}
	rec = defaultsPost(p, legacySave)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("legacy save status %d body %s", rec.Code, rec.Body.String())
	}
	updated, ok := findExactRule(t, store, userID, "reaction", 91002)
	if !ok || updated.Default.MaxRunsPerLine != 9 {
		t.Fatalf("legacy save row = %+v ok=%v", updated, ok)
	}
	legacyDelete := url.Values{
		"action": {"delete"}, "kind": {"reaction"}, "recipe_id": {"91002"}, "settings_token": {updated.Token},
	}
	rec = defaultsPost(p, legacyDelete)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("legacy delete status %d body %s", rec.Code, rec.Body.String())
	}
	if _, exists := findExactRule(t, store, userID, "reaction", 91002); exists {
		t.Fatal("legacy delete kept the row")
	}

	// Unauthenticated writes are refused before touching the store.
	anonymous, _, _ := newDefaultsTestPage(pool, 0)
	rec = defaultsPost(anonymous, form)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous batch status %d body %s", rec.Code, rec.Body.String())
	}
}
