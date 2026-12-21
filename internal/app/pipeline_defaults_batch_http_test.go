package app

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

type blueprintDefaultsSearchOrigin struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	CanCopy bool   `json:"can_copy"`
}

type blueprintDefaultsSearchMatch struct {
	RecipeID    int64                           `json:"recipe_id"`
	Kind        string                          `json:"kind"`
	ProductID   int64                           `json:"product_id"`
	ProductName string                          `json:"product_name"`
	RecipeName  string                          `json:"recipe_name"`
	Inventable  bool                            `json:"inventable"`
	Origins     []blueprintDefaultsSearchOrigin `json:"origins"`
	Saved       bool                            `json:"saved"`
	Token       string                          `json:"token"`
}

type blueprintDefaultsSearchResponse struct {
	Query    string                         `json:"query"`
	NewToken string                         `json:"new_token"`
	Matches  []blueprintDefaultsSearchMatch `json:"matches"`
}

// getBlueprintDefaultsSearch exercises the authenticated inline defaults
// search JSON endpoint through the real router and session.
func getBlueprintDefaultsSearch(t *testing.T, app *Application, cookie *http.Cookie, term string) blueprintDefaultsSearchResponse {
	t.Helper()
	target := "/industry/blueprints/?find=" + url.QueryEscape(term) + "&format=json"
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d body %s", target, rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("GET %s: content-type %q", target, ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET %s: cache-control %q", target, cc)
	}
	var response blueprintDefaultsSearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("GET %s: decode JSON: %v body %s", target, err, rec.Body.String())
	}
	return response
}

// blueprintDefaultsRowHTML returns the rendered inline defaults row for key
// ("blueprint:691", "reaction:91002" or "scope:all").
func blueprintDefaultsRowHTML(t *testing.T, body, key string) string {
	t.Helper()
	marker := `data-bp-key="` + key + `"`
	idx := strings.Index(body, marker)
	if idx < 0 {
		t.Fatalf("defaults row %q missing from page", key)
	}
	start := strings.LastIndex(body[:idx], "<tr")
	endRel := strings.Index(body[idx:], "</tr>")
	if start < 0 || endRel < 0 {
		t.Fatalf("defaults row %q is not a complete table row", key)
	}
	return body[start : idx+endRel+len("</tr>")]
}

// blueprintDefaultsRowFieldValue reads the value attribute of an input in an
// inline defaults row, addressed by data-bp-field.
func blueprintDefaultsRowFieldValue(t *testing.T, row, field string) string {
	t.Helper()
	marker := `data-bp-field="` + field + `"`
	idx := strings.Index(row, marker)
	if idx < 0 {
		t.Fatalf("defaults row field %q missing", field)
	}
	start := strings.LastIndex(row[:idx], "<")
	endRel := strings.Index(row[idx:], ">")
	if start < 0 || endRel < 0 {
		t.Fatalf("defaults row field %q tag malformed", field)
	}
	tag := row[start : idx+endRel+1]
	pos := strings.Index(tag, `value="`)
	if pos < 0 {
		t.Fatalf("defaults row field %q has no value: %s", field, tag)
	}
	value, _, ok := strings.Cut(tag[pos+len(`value="`):], `"`)
	if !ok {
		t.Fatalf("defaults row field %q value unterminated: %s", field, tag)
	}
	return html.UnescapeString(value)
}

// blueprintDefaultsRowSelectedOption returns the selected option value of a
// select control in an inline defaults row, addressed by data-bp-field.
func blueprintDefaultsRowSelectedOption(t *testing.T, row, field string) string {
	t.Helper()
	marker := `data-bp-field="` + field + `"`
	idx := strings.Index(row, marker)
	if idx < 0 {
		t.Fatalf("defaults row select %q missing", field)
	}
	openEndRel := strings.Index(row[idx:], ">")
	if openEndRel < 0 {
		t.Fatalf("defaults row select %q unterminated open tag", field)
	}
	rest := row[idx+openEndRel+1:]
	closeIdx := strings.Index(rest, "</select>")
	if closeIdx < 0 {
		t.Fatalf("defaults row select %q unterminated", field)
	}
	options := rest[:closeIdx]
	for {
		start := strings.Index(options, "<option")
		if start < 0 {
			break
		}
		endRel := strings.Index(options[start:], ">")
		if endRel < 0 {
			break
		}
		tag := options[start : start+endRel+1]
		if strings.Contains(tag, " selected") {
			pos := strings.Index(tag, `value="`)
			if pos >= 0 {
				value, _, ok := strings.Cut(tag[pos+len(`value="`):], `"`)
				if ok {
					return html.UnescapeString(value)
				}
			}
		}
		options = options[start+endRel+1:]
	}
	t.Fatalf("defaults row select %q has no selected option", field)
	return ""
}

func blueprintDefaultsRule(t *testing.T, store pipeline.Store, userID int64, scope, kind string, recipeID int64) (pipeline.BlueprintDefaultChange, bool) {
	t.Helper()
	rules, err := store.ListBlueprintDefaultRules(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if scope == "" {
			if rule.Scope == "" && rule.Default.RecipeKind == kind && rule.Default.RecipeID == recipeID {
				return rule, true
			}
			continue
		}
		if rule.Scope == scope {
			return rule, true
		}
	}
	return pipeline.BlueprintDefaultChange{}, false
}

func blueprintDefaultsBatchField(form url.Values, index int, fields map[string]string) {
	prefix := "row." + strconv.Itoa(index) + "."
	for key, value := range fields {
		form.Set(prefix+key, value)
	}
}

func TestPipelineBlueprintDefaultsBatchHTTPRoundTrip(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (11400,'Jaguar',1,0),(11401,'Jaguar Blueprint',1,0),
		 (587,'Rifter',1,0),(691,'Rifter Blueprint',1,0),
		 (92001,'Test Reaction Product',1,0),(91002,'Test Reaction Formula',1,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (11401,11400,1,3600,false),(691,587,1,3600,false),(91002,92001,1,3600,true)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, owner.ID, 0, "")
	store := pipeline.Store{Pool: app.pool}
	newToken := pipeline.BlueprintDefaultToken(nil)
	anonymous := &http.Cookie{Name: "evesynapse_session", Value: "none", Path: "/"}

	// Anonymous reads and writes never reach the defaults page or store.
	for _, target := range []string{"/industry/blueprints/", "/industry/blueprints/?find=Jaguar&format=json"} {
		code, _ := getPage(t, app, anonymous, target)
		if code == http.StatusOK {
			t.Fatalf("anonymous GET %s served the page", target)
		}
		if code != http.StatusSeeOther && code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET %s: status %d, want redirect or 401", target, code)
		}
	}
	anonymousBatch := url.Values{"action": {"batch"}}
	blueprintDefaultsBatchField(anonymousBatch, 0, map[string]string{
		"scope": "", "kind": "blueprint", "recipe_id": "11401", "settings_token": newToken,
		"make": "make", "me": "0", "te": "0", "max_runs": "1",
		"facility": "", "origin": "", "decryptor": "",
	})
	anonymousRec := postBlueprintForm(app, anonymous, "/industry/blueprints/", anonymousBatch)
	if anonymousRec.Code == http.StatusSeeOther {
		if location := anonymousRec.Header().Get("Location"); location != "/" {
			t.Fatalf("anonymous batch redirected to %q, want sign-in", location)
		}
	} else if anonymousRec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous batch status %d body %s", anonymousRec.Code, anonymousRec.Body.String())
	}
	var anonymousDefaults, anonymousRules int
	if err := app.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pipeline_blueprint_defaults),
		(SELECT count(*) FROM pipeline_blueprint_default_rules)`).Scan(&anonymousDefaults, &anonymousRules); err != nil ||
		anonymousDefaults != 0 || anonymousRules != 0 {
		t.Fatalf("anonymous batch wrote defaults=%d rules=%d err=%v", anonymousDefaults, anonymousRules, err)
	}
	if rules, err := store.ListBlueprintDefaultRules(ctx, owner.ID); err != nil || len(rules) != 0 {
		t.Fatalf("anonymous batch wrote owner rules: %+v %v", rules, err)
	}

	// Inline search JSON supplies the new-row token for exact recipes.
	search := getBlueprintDefaultsSearch(t, app, cookie, "Jaguar")
	if search.Query != "Jaguar" || search.NewToken != newToken || len(search.Matches) != 1 {
		t.Fatalf("Jaguar search = %+v", search)
	}
	exactMatch := search.Matches[0]
	if exactMatch.RecipeID != 11401 || exactMatch.Kind != "blueprint" || exactMatch.ProductID != 11400 ||
		exactMatch.ProductName != "Jaguar" || exactMatch.RecipeName != "Jaguar Blueprint" ||
		exactMatch.Inventable || len(exactMatch.Origins) != 0 || exactMatch.Saved || exactMatch.Token != newToken {
		t.Fatalf("Jaguar search match = %+v", exactMatch)
	}

	// One authenticated batch POST adds an exact recipe, a group rule and the
	// catch-all rule in one transaction.
	form := url.Values{"action": {"batch"}}
	blueprintDefaultsBatchField(form, 0, map[string]string{
		"scope": "", "kind": "blueprint", "recipe_id": "11401", "settings_token": exactMatch.Token,
		"make": "make", "me": "10", "te": "20", "max_runs": "5",
		"facility": "", "origin": "", "decryptor": "",
	})
	blueprintDefaultsBatchField(form, 1, map[string]string{
		"scope": "gas", "kind": "", "recipe_id": "", "settings_token": newToken,
		"make": "buy", "me": "0", "te": "0", "max_runs": "4",
		"facility": "", "origin": "", "decryptor": "",
	})
	blueprintDefaultsBatchField(form, 2, map[string]string{
		"scope": "all", "kind": "", "recipe_id": "0", "settings_token": newToken,
		"make": "make", "me": "5", "te": "7", "max_runs": "6",
		"facility": "", "origin": "", "decryptor": "",
	})
	rec := postBlueprintForm(app, cookie, "/industry/blueprints/", form)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/industry/blueprints/" {
		t.Fatalf("batch save: status %d location %q body %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}

	exactRule, ok := blueprintDefaultsRule(t, store, owner.ID, "", "blueprint", 11401)
	if !ok || !exactRule.Default.MakeProduct || exactRule.Default.MaterialEfficiency != 10 ||
		exactRule.Default.TimeEfficiency != 20 || exactRule.Default.MaxRunsPerLine != 5 || exactRule.Token == "" {
		t.Fatalf("exact batch rule = %+v ok=%v", exactRule, ok)
	}
	gasRule, ok := blueprintDefaultsRule(t, store, owner.ID, "gas", "", 0)
	if !ok || gasRule.Default.RecipeKind != "" || gasRule.Default.RecipeID != 0 ||
		gasRule.Default.MakeProduct || gasRule.Default.MaxRunsPerLine != 4 || gasRule.Token == "" {
		t.Fatalf("gas batch rule = %+v ok=%v", gasRule, ok)
	}
	allRule, ok := blueprintDefaultsRule(t, store, owner.ID, "all", "", 0)
	if !ok || allRule.Default.RecipeKind != "" || allRule.Default.RecipeID != 0 ||
		!allRule.Default.MakeProduct || allRule.Default.MaterialEfficiency != 5 ||
		allRule.Default.TimeEfficiency != 7 || allRule.Default.MaxRunsPerLine != 6 || allRule.Token == "" {
		t.Fatalf("all batch rule = %+v ok=%v", allRule, ok)
	}
	if rules, err := store.ListBlueprintDefaultRules(ctx, owner.ID); err != nil || len(rules) != 3 {
		t.Fatalf("owner rules after batch = %+v, %v", rules, err)
	}

	// The inline defaults page lists the exact row first, then the scoped
	// rules, with their editable values and current tokens.
	code, body := getPage(t, app, cookie, "/industry/blueprints/")
	if code != http.StatusOK {
		t.Fatalf("defaults page: status %d body %s", code, body)
	}
	exactRow := blueprintDefaultsRowHTML(t, body, "blueprint:11401")
	if !strings.Contains(exactRow, "Jaguar Blueprint") || !strings.Contains(exactRow, "Jaguar") ||
		blueprintDefaultsRowSelectedOption(t, exactRow, "make") != "make" ||
		blueprintDefaultsRowFieldValue(t, exactRow, "me") != "10" ||
		blueprintDefaultsRowFieldValue(t, exactRow, "te") != "20" ||
		blueprintDefaultsRowFieldValue(t, exactRow, "max_runs") != "5" ||
		blueprintDefaultsRowFieldValue(t, exactRow, "settings_token") != exactRule.Token {
		t.Fatalf("exact inline row = %s", exactRow)
	}
	allRow := blueprintDefaultsRowHTML(t, body, "scope:all")
	if !strings.Contains(allRow, "All blueprints and formulas") ||
		blueprintDefaultsRowSelectedOption(t, allRow, "make") != "make" ||
		blueprintDefaultsRowFieldValue(t, allRow, "me") != "5" ||
		blueprintDefaultsRowFieldValue(t, allRow, "te") != "7" ||
		blueprintDefaultsRowFieldValue(t, allRow, "max_runs") != "6" ||
		blueprintDefaultsRowFieldValue(t, allRow, "settings_token") != allRule.Token {
		t.Fatalf("all inline row = %s", allRow)
	}
	gasRow := blueprintDefaultsRowHTML(t, body, "scope:gas")
	if !strings.Contains(gasRow, "Gas reactions") ||
		blueprintDefaultsRowSelectedOption(t, gasRow, "make") != "buy" ||
		blueprintDefaultsRowFieldValue(t, gasRow, "me") != "0" ||
		blueprintDefaultsRowFieldValue(t, gasRow, "te") != "0" ||
		blueprintDefaultsRowFieldValue(t, gasRow, "max_runs") != "4" ||
		blueprintDefaultsRowFieldValue(t, gasRow, "settings_token") != gasRule.Token {
		t.Fatalf("gas inline row = %s", gasRow)
	}
	if strings.Index(body, `data-bp-key="blueprint:11401"`) > strings.Index(body, `data-bp-key="scope:all"`) ||
		strings.Index(body, `data-bp-key="scope:all"`) > strings.Index(body, `data-bp-key="scope:gas"`) {
		t.Fatal("defaults rows are not ordered exact, catch-all, group")
	}

	// Search JSON now reports the saved exact row with its current token.
	savedSearch := getBlueprintDefaultsSearch(t, app, cookie, "Jaguar")
	if len(savedSearch.Matches) != 1 || !savedSearch.Matches[0].Saved ||
		savedSearch.Matches[0].Token != exactRule.Token {
		t.Fatalf("saved search = %+v", savedSearch)
	}

	// A stale scoped token rejects the whole batch: the earlier valid update
	// and new group row must both roll back.
	conflict := url.Values{"action": {"batch"}}
	blueprintDefaultsBatchField(conflict, 0, map[string]string{
		"scope": "", "kind": "blueprint", "recipe_id": "11401", "settings_token": exactRule.Token,
		"make": "make", "me": "10", "te": "20", "max_runs": "9",
		"facility": "", "origin": "", "decryptor": "",
	})
	blueprintDefaultsBatchField(conflict, 1, map[string]string{
		"scope": "fuel", "kind": "", "recipe_id": "", "settings_token": newToken,
		"make": "buy", "me": "1", "te": "2", "max_runs": "8",
		"facility": "", "origin": "", "decryptor": "",
	})
	blueprintDefaultsBatchField(conflict, 2, map[string]string{
		"scope": "all", "kind": "", "recipe_id": "", "settings_token": allRule.Token + "-stale",
		"make": "make", "me": "5", "te": "7", "max_runs": "99",
		"facility": "", "origin": "", "decryptor": "",
	})
	rec = postBlueprintForm(app, cookie, "/industry/blueprints/", conflict)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "another tab") {
		t.Fatalf("stale mixed batch: status %d body %s", rec.Code, rec.Body.String())
	}
	if current, _ := blueprintDefaultsRule(t, store, owner.ID, "", "blueprint", 11401); current.Default.MaxRunsPerLine != 5 {
		t.Fatalf("stale mixed batch wrote exact max_runs=%d", current.Default.MaxRunsPerLine)
	}
	if current, _ := blueprintDefaultsRule(t, store, owner.ID, "all", "", 0); current.Default.MaxRunsPerLine != 6 {
		t.Fatalf("stale mixed batch wrote all max_runs=%d", current.Default.MaxRunsPerLine)
	}
	if _, ok := blueprintDefaultsRule(t, store, owner.ID, "fuel", "", 0); ok {
		t.Fatal("stale mixed batch kept the rolled-back fuel row")
	}
	if rules, err := store.ListBlueprintDefaultRules(ctx, owner.ID); err != nil || len(rules) != 3 {
		t.Fatalf("owner rules after stale batch = %+v, %v", rules, err)
	}

	// Another authenticated account cannot borrow the owner's token, and its
	// own identical recipe row stays isolated from the owner's.
	otherCookie := sessionCookie(t, app, other.ID, 0, "")
	otherStale := url.Values{"action": {"batch"}}
	blueprintDefaultsBatchField(otherStale, 0, map[string]string{
		"scope": "", "kind": "blueprint", "recipe_id": "11401", "settings_token": exactRule.Token,
		"make": "buy", "me": "0", "te": "0", "max_runs": "2",
		"facility": "", "origin": "", "decryptor": "",
	})
	rec = postBlueprintForm(app, otherCookie, "/industry/blueprints/", otherStale)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "another tab") {
		t.Fatalf("foreign token batch: status %d body %s", rec.Code, rec.Body.String())
	}
	otherAdd := url.Values{"action": {"batch"}}
	blueprintDefaultsBatchField(otherAdd, 0, map[string]string{
		"scope": "", "kind": "blueprint", "recipe_id": "11401", "settings_token": newToken,
		"make": "buy", "me": "0", "te": "0", "max_runs": "2",
		"facility": "", "origin": "", "decryptor": "",
	})
	rec = postBlueprintForm(app, otherCookie, "/industry/blueprints/", otherAdd)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("other account batch: status %d body %s", rec.Code, rec.Body.String())
	}
	if otherRule, ok := blueprintDefaultsRule(t, store, other.ID, "", "blueprint", 11401); !ok ||
		otherRule.Default.MakeProduct || otherRule.Default.MaxRunsPerLine != 2 {
		t.Fatalf("other account rule = %+v ok=%v", otherRule, ok)
	}
	if current, _ := blueprintDefaultsRule(t, store, owner.ID, "", "blueprint", 11401); !current.Default.MakeProduct ||
		current.Default.MaterialEfficiency != 10 || current.Default.MaxRunsPerLine != 5 {
		t.Fatalf("other account batch changed owner rule = %+v", current.Default)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("blueprint defaults batch made %d outbound ESI calls", calls)
	}
}
