package app

// Step 8 HTTP acceptance through the real authenticated router, isolated
// embedded PostgreSQL and the actual /industry/hangars/ forms. These tests
// drive GET/POST forms, parse the rendered selection tree and verify the
// independently authorized physical stock and incoming production readers.
// They use stored SDE/snapshot fixtures only; countingTransport fails any
// outbound ESI request. Handler and snapshot unit tests live elsewhere.

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

const (
	step8Station    = int64(60003760)
	step8StationTwo = int64(60003761)
	step8ForeignID  = int64(90000010)
	step8MemberTwo  = int64(93300002)
	step8Hangars    = "/industry/hangars/"
	step8Legacy     = "/industry/pipelines/hangars/"
)

func step8Setup(t *testing.T) (*Application, *countingTransport, *db.Queries, int64, int64) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPipelineAssetTypeData(t, app)
	seedPipelineJobSDE(t, app)
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return app, transport, q, owner.ID, other.ID
}

func step8Character(t *testing.T, app *Application, q *db.Queries, userID, characterID int64, name, scopes string) db.Character {
	t.Helper()
	ch := seedCharacter(t, q, userID, characterID, name)
	if scopes != "" {
		if _, err := app.pool.Exec(context.Background(), `UPDATE characters SET scopes=$1 WHERE character_id=$2`, scopes, characterID); err != nil {
			t.Fatal(err)
		}
	}
	return ch
}

func step8CorpMapping(t *testing.T, app *Application, q *db.Queries, characterID, corpID int64, roles ...string) {
	t.Helper()
	ctx := context.Background()
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: characterID, CorporationID: corpID, UpdatedAt: mustTime("2026-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, characterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: roles})
}

func step8FreshSnapshot(t *testing.T, q *db.Queries, characterID int64, kind string, payload any, at time.Time) {
	t.Helper()
	seedPipelineSupplySnapshot(t, q, characterID, kind, payload, at.UTC().Format(time.RFC3339))
}

func step8TimeText(at time.Time) string { return at.UTC().Format("2006-01-02 15:04 UTC") }

// --- rendered form parsing ------------------------------------------------

type step8Form struct {
	Raw      string
	Hidden   url.Values
	Visible  []string
	Keys     []string
	Checked  map[string]bool
	Disabled map[string]bool
	Nodes    map[string]map[string]string
}

func step8AttrMap(tag string) map[string]string {
	attrs := map[string]string{}
	i := 0
	for i < len(tag) && tag[i] != ' ' && tag[i] != '\t' && tag[i] != '\n' && tag[i] != '\r' && tag[i] != '>' && tag[i] != '/' {
		i++
	}
	for i < len(tag) {
		for i < len(tag) && (tag[i] == ' ' || tag[i] == '\t' || tag[i] == '\n' || tag[i] == '\r' || tag[i] == '/') {
			i++
		}
		if i >= len(tag) || tag[i] == '>' {
			break
		}
		start := i
		for i < len(tag) && tag[i] != '=' && tag[i] != ' ' && tag[i] != '\t' && tag[i] != '\n' && tag[i] != '\r' && tag[i] != '>' && tag[i] != '/' {
			i++
		}
		name := strings.ToLower(tag[start:i])
		if name == "" {
			i++
			continue
		}
		for i < len(tag) && (tag[i] == ' ' || tag[i] == '\t' || tag[i] == '\n' || tag[i] == '\r') {
			i++
		}
		value := ""
		if i < len(tag) && tag[i] == '=' {
			i++
			for i < len(tag) && (tag[i] == ' ' || tag[i] == '\t' || tag[i] == '\n' || tag[i] == '\r') {
				i++
			}
			if i < len(tag) && (tag[i] == '"' || tag[i] == '\'') {
				quote := tag[i]
				i++
				startValue := i
				for i < len(tag) && tag[i] != quote {
					i++
				}
				value = tag[startValue:i]
				if i < len(tag) {
					i++
				}
			} else {
				startValue := i
				for i < len(tag) && tag[i] != ' ' && tag[i] != '\t' && tag[i] != '\n' && tag[i] != '\r' && tag[i] != '>' {
					i++
				}
				value = tag[startValue:i]
			}
		}
		attrs[name] = html.UnescapeString(value)
	}
	return attrs
}

func step8InputTags(fragment string) []map[string]string {
	var out []map[string]string
	rest := fragment
	for {
		at := strings.Index(rest, "<input")
		if at < 0 {
			return out
		}
		rest = rest[at:]
		end := strings.Index(rest, ">")
		if end < 0 {
			return out
		}
		out = append(out, step8AttrMap(rest[:end+1]))
		rest = rest[end+1:]
	}
}

func step8NodeTagAttrs(fragment string) map[string]map[string]string {
	out := map[string]map[string]string{}
	rest := fragment
	for {
		at := strings.Index(rest, "data-node-key")
		if at < 0 {
			return out
		}
		start := strings.LastIndex(rest[:at], "<")
		if start < 0 {
			rest = rest[at+len("data-node-key"):]
			continue
		}
		end := strings.Index(rest[start:], ">")
		if end < 0 {
			return out
		}
		tag := rest[start : start+end+1]
		attrs := step8AttrMap(tag)
		if key := attrs["data-node-key"]; key != "" {
			if _, exists := out[key]; !exists {
				out[key] = attrs
			}
		}
		rest = rest[start+end+1:]
	}
}

func step8FormFragments(body string) []string {
	var out []string
	rest := body
	for {
		start := strings.Index(rest, "<form")
		if start < 0 {
			return out
		}
		rest = rest[start:]
		end := strings.Index(rest, "</form>")
		if end < 0 {
			return out
		}
		out = append(out, rest[:end+len("</form>")])
		rest = rest[end+len("</form>"):]
	}
}

func step8ParseForm(raw string) step8Form {
	f := step8Form{
		Raw: raw, Hidden: url.Values{}, Checked: map[string]bool{},
		Disabled: map[string]bool{}, Nodes: step8NodeTagAttrs(raw),
	}
	for _, attrs := range step8InputTags(raw) {
		name := attrs["name"]
		typ := strings.ToLower(attrs["type"])
		if typ == "" {
			typ = "text"
		}
		value := attrs["value"]
		if typ == "checkbox" {
			key := value
			if key == "" {
				key = attrs["data-node-key"]
			}
			if name == "included_node" || attrs["data-hangar-check"] != "" {
				if _, ok := attrs["checked"]; ok {
					f.Checked[key] = true
				}
				if _, ok := attrs["disabled"]; ok {
					f.Disabled[key] = true
				}
				f.Keys = append(f.Keys, key)
			}
			continue
		}
		if typ == "hidden" || name == "visible_node" || name == "revision" || name == "owner_kind" || name == "owner_id" || name == "source" {
			if name != "" {
				f.Hidden.Add(name, value)
			}
			if name == "visible_node" {
				f.Visible = append(f.Visible, value)
			}
		}
	}
	if len(f.Visible) == 0 {
		for key := range f.Nodes {
			if !f.Disabled[key] {
				f.Visible = append(f.Visible, key)
			}
		}
	}
	seen := map[string]bool{}
	var visible []string
	for _, key := range f.Visible {
		if key != "" && !seen[key] {
			seen[key] = true
			visible = append(visible, key)
		}
	}
	if len(visible) == 0 {
		for key := range f.Checked {
			if key != "" && !seen[key] {
				seen[key] = true
				visible = append(visible, key)
			}
		}
	}
	sort.Strings(visible)
	f.Visible = visible
	return f
}

func step8IsJobKey(key string) bool {
	for _, prefix := range []string{"owner:", "installer:", "output:", "job:"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func step8FindForm(t *testing.T, body, kind string, ownerID int64, source string) step8Form {
	t.Helper()
	owner := strconv.FormatInt(ownerID, 10)
	for _, raw := range step8FormFragments(body) {
		f := step8ParseForm(raw)
		if f.Hidden.Get("owner_kind") != kind || f.Hidden.Get("owner_id") != owner {
			continue
		}
		isJobs := f.Hidden.Get("source") == "jobs"
		if !isJobs && f.Hidden.Get("source") != "assets" {
			for _, key := range f.Visible {
				if step8IsJobKey(key) {
					isJobs = true
					break
				}
			}
			if !isJobs {
				for key := range f.Checked {
					if step8IsJobKey(key) {
						isJobs = true
						break
					}
				}
			}
		}
		if source == "jobs" && !isJobs {
			continue
		}
		if source == "assets" && isJobs {
			continue
		}
		return f
	}
	t.Fatalf("no %s form for %s %d in page", source, kind, ownerID)
	return step8Form{}
}

func (f step8Form) values(included ...string) url.Values {
	vals := url.Values{}
	for name, values := range f.Hidden {
		if name == "visible_node" {
			continue
		}
		vals[name] = append([]string(nil), values...)
	}
	for _, key := range f.Visible {
		vals.Add("visible_node", key)
	}
	seen := map[string]bool{}
	for _, key := range included {
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		vals.Add("included_node", key)
	}
	return vals
}

func step8FormFor(t *testing.T, app *Application, cookie *http.Cookie, kind string, ownerID int64, source string) (step8Form, string) {
	t.Helper()
	body := step8Get(t, app, cookie)
	return step8FindForm(t, body, kind, ownerID, source), body
}

func step8Post(t *testing.T, app *Application, cookie *http.Cookie, vals url.Values, want int) string {
	t.Helper()
	code, body := postForm(t, app, cookie, step8Hangars, vals)
	if code != want {
		t.Fatalf("POST hangars: status %d, want %d, body %s", code, want, body)
	}
	return body
}

func step8Get(t *testing.T, app *Application, cookie *http.Cookie) string {
	t.Helper()
	code, body := getPage(t, app, cookie, step8Hangars)
	if code != http.StatusOK {
		t.Fatalf("GET hangars: status %d body %s", code, body)
	}
	return body
}

func step8PageText(body string) string { return step3Text(body) }

// --- assertions over selected output -------------------------------------

func step8Supply(t *testing.T, app *Application, userID int64) module.PipelineSupplySummary {
	t.Helper()
	got, err := app.PipelineSupplySummary(context.Background(), userID)
	if err != nil {
		t.Fatalf("PipelineSupplySummary: %v", err)
	}
	return got
}

func step8StockByItem(t *testing.T, app *Application, userID int64) map[int64]int64 {
	t.Helper()
	got, err := app.pipelineSelectedStock(context.Background(), userID, nil)
	if err != nil {
		t.Fatalf("pipelineSelectedStock: %v", err)
	}
	out := map[int64]int64{}
	for _, lot := range got.Lots {
		if _, exists := out[lot.ItemID]; exists {
			t.Fatalf("duplicate selected asset lot %d", lot.ItemID)
		}
		out[lot.ItemID] = lot.Lot.Quantity
	}
	return out
}

func step8WantStock(t *testing.T, app *Application, userID int64, want map[int64]int64) {
	t.Helper()
	if want == nil {
		want = map[int64]int64{}
	}
	got := step8StockByItem(t, app, userID)
	if len(got) != len(want) {
		t.Fatalf("selected stock lots = %+v, want %+v", got, want)
	}
	for item, qty := range want {
		if got[item] != qty {
			t.Fatalf("selected stock lots = %+v, want %+v", got, want)
		}
	}
}

func step8SelectedJobIDs(t *testing.T, app *Application, userID int64) []int64 {
	t.Helper()
	got, err := app.pipelineSelectedJobs(context.Background(), userID)
	if err != nil {
		t.Fatalf("pipelineSelectedJobs: %v", err)
	}
	var ids []int64
	for _, job := range got.Jobs {
		ids = append(ids, job.JobID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func step8WantJobs(t *testing.T, app *Application, userID int64, want ...int64) {
	t.Helper()
	got := step8SelectedJobIDs(t, app, userID)
	want = append([]int64(nil), want...)
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("selected jobs = %v, want %v", got, want)
	}
}

func step8WantSummary(t *testing.T, app *Application, userID int64, stock, incoming int64, complete bool) module.PipelineSupplySummary {
	t.Helper()
	got := step8Supply(t, app, userID)
	if got.StockUnits != stock || got.IncomingUnits != incoming || got.Complete != complete {
		t.Fatalf("supply summary = %+v, want stock=%d incoming=%d complete=%v", got, stock, incoming, complete)
	}
	return got
}

func step8QueryRows(t *testing.T, app *Application, query string, args ...any) string {
	t.Helper()
	rows, err := app.pool.Query(context.Background(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatal(err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "|")
}

func step8SourceState(t *testing.T, app *Application, userID int64) string {
	t.Helper()
	var parts []string
	for _, query := range []string{
		`SELECT owner_kind||':'||owner_id||':'||location_id||':'||division FROM pipeline_hangar_sources WHERE user_id=$1 ORDER BY 1`,
		`SELECT owner_kind||':'||owner_id||':'||location_id||':'||branch_id||':'||included::text FROM pipeline_asset_branches WHERE user_id=$1 ORDER BY 1`,
		`SELECT owner_kind||':'||owner_id||':'||installer_id FROM pipeline_job_sources WHERE user_id=$1 ORDER BY 1`,
		`SELECT owner_kind||':'||owner_id||':'||installer_id||':'||facility_id||':'||output_id||':'||included::text FROM pipeline_job_rules WHERE user_id=$1 ORDER BY 1`,
		`SELECT owner_kind||':'||owner_id||':'||job_id FROM pipeline_job_inclusions WHERE user_id=$1 ORDER BY 1`,
		`SELECT owner_kind||':'||owner_id||':'||job_id FROM pipeline_job_exclusions WHERE user_id=$1 ORDER BY 1`,
	} {
		parts = append(parts, step8QueryRows(t, app, query, userID))
	}
	return strings.Join(parts, "\n")
}

func step8Revision(t *testing.T, app *Application, userID int64) int64 {
	t.Helper()
	var revision int64
	if err := app.pool.QueryRow(context.Background(), `SELECT revision FROM pipeline_queues WHERE user_id=$1`, userID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	return revision
}

func step8Checked(t *testing.T, f step8Form, key string) bool {
	t.Helper()
	if f.Checked[key] {
		return true
	}
	if f.Disabled[key] {
		return false
	}
	found := false
	for _, candidate := range f.Keys {
		if candidate == key {
			found = true
			break
		}
	}
	if !found {
		if _, ok := f.Nodes[key]; !ok {
			t.Fatalf("rendered node %q missing from form for owner %s", key, f.Hidden.Get("owner_id"))
		}
	}
	return false
}

func step8NodeAttr(f step8Form, key, attr string) bool {
	if node, ok := f.Nodes[key]; ok {
		if _, exists := node[attr]; exists {
			return true
		}
	}
	return false
}

func step8UnitText(n int64) string {
	raw := strconv.FormatInt(n, 10)
	sign := ""
	if strings.HasPrefix(raw, "-") {
		sign, raw = "-", raw[1:]
	}
	var out []byte
	for i, r := range raw {
		if i > 0 && (len(raw)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, byte(r))
	}
	return sign + string(out)
}

func step8WantRenderedSummary(t *testing.T, body string, stock, incoming int64, complete bool) {
	t.Helper()
	text := step8PageText(body)
	if !strings.Contains(text, "Stock units "+step8UnitText(stock)) ||
		!strings.Contains(text, "Incoming units "+step8UnitText(incoming)) {
		t.Fatalf("rendered supply figures do not show stock=%d incoming=%d: %s", stock, incoming, text)
	}
	incomplete := strings.Contains(text, "Incomplete: some sources are missing or unverified")
	if incomplete == complete {
		t.Fatalf("rendered completeness: incomplete=%v, complete=%v: %s", incomplete, complete, text)
	}
}

// --- tests ----------------------------------------------------------------

func TestPipelineStep8HangarsPersonalBranchFormsHTTP(t *testing.T) {
	app, transport, q, ownerID, _ := step8Setup(t)
	ch := step8Character(t, app, q, ownerID, fixtureCharA, "Pilot", "esi-assets.read_assets.v1")
	assetAt := time.Now().UTC()
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 10, TypeID: 3467, Quantity: 1, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar", IsSingleton: true},
		{ItemID: 11, TypeID: 34, Quantity: 50, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 12, TypeID: 3293, Quantity: 1, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked", IsSingleton: true},
		{ItemID: 13, TypeID: 34, Quantity: 25, LocationID: 12, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 30, TypeID: 34, Quantity: 999, LocationID: step8Station, LocationType: "station", LocationFlag: "AssetSafety"},
	}, assetAt)
	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)

	form, body := step8FormFor(t, app, cookie, "character", ch.CharacterID, "assets")
	text := step8PageText(body)
	for _, want := range []string{"Pilot", "60003760:0", "branch:60003760:10", "branch:60003760:12", step8TimeText(assetAt)} {
		if !strings.Contains(body, want) && !strings.Contains(text, want) {
			t.Fatalf("initial hangars page missing %q", want)
		}
	}
	for _, key := range []string{"60003760:0", "branch:60003760:10", "branch:60003760:12"} {
		if step8Checked(t, form, key) {
			t.Fatalf("box %s checked before any save", key)
		}
	}
	if strings.Contains(body, "branch:60003760:20") {
		t.Fatal("asset safety item appeared as a selectable branch")
	}
	step8WantStock(t, app, ownerID, nil)
	step8WantSummary(t, app, ownerID, 0, 0, true)
	step8WantRenderedSummary(t, body, 0, 0, true)

	// Ticking the site root selects the whole tree, including nested containers.
	step8Post(t, app, cookie, form.values("60003760:0", "branch:60003760:10", "branch:60003760:12"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{1: 10, 10: 1, 11: 50, 12: 1, 13: 25})
	step8WantSummary(t, app, ownerID, 87, 0, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 87, 0, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "assets")
	for _, key := range []string{"60003760:0", "branch:60003760:10", "branch:60003760:12"} {
		if !step8Checked(t, form, key) {
			t.Fatalf("box %s unchecked after root save", key)
		}
	}
	// Branches that inherit the checked cell are not stored redundantly.
	if got := step8QueryRows(t, app, `SELECT owner_kind||':'||owner_id||':'||location_id||':'||branch_id||':'||included::text FROM pipeline_asset_branches WHERE user_id=$1 ORDER BY 1`, ownerID); got != "" {
		t.Fatalf("saved branches after root save = %q, want no redundant rows", got)
	}

	// Root selected, container 10 excluded: the nested rule is dropped (its
	// parent is off) and the whole container subtree leaves the stock.
	step8Post(t, app, cookie, form.values("60003760:0"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{1: 10})
	step8WantSummary(t, app, ownerID, 10, 0, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 10, 0, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "assets")
	if !step8Checked(t, form, "60003760:0") || step8Checked(t, form, "branch:60003760:10") || step8Checked(t, form, "branch:60003760:12") {
		t.Fatalf("root exclusion render: root=%v branch10=%v branch12=%v",
			step8Checked(t, form, "60003760:0"), step8Checked(t, form, "branch:60003760:10"), step8Checked(t, form, "branch:60003760:12"))
	}
	wantBranches := "character:90000001:60003760:10:false"
	if got := step8QueryRows(t, app, `SELECT owner_kind||':'||owner_id||':'||location_id||':'||branch_id||':'||included::text FROM pipeline_asset_branches WHERE user_id=$1 ORDER BY 1`, ownerID); got != wantBranches {
		t.Fatalf("saved branches after root exclusion = %q, want %q", got, wantBranches)
	}

	// No root cell; only nested branches chosen: parent renders partial.
	step8Post(t, app, cookie, form.values("branch:60003760:10", "branch:60003760:12"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{10: 1, 11: 50, 12: 1, 13: 25})
	step8WantSummary(t, app, ownerID, 77, 0, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 77, 0, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "assets")
	if step8Checked(t, form, "60003760:0") || !step8Checked(t, form, "branch:60003760:10") || !step8Checked(t, form, "branch:60003760:12") {
		t.Fatalf("nested selection render: root=%v branch10=%v branch12=%v",
			step8Checked(t, form, "60003760:0"), step8Checked(t, form, "branch:60003760:10"), step8Checked(t, form, "branch:60003760:12"))
	}
	if !step8NodeAttr(form, "60003760:0", "data-node-partial") {
		t.Fatalf("unchecked root with selected descendants is not partial: %s", form.Raw)
	}
	if got := step8QueryRows(t, app, `SELECT location_id||':'||branch_id||':'||included::text FROM pipeline_asset_branches WHERE user_id=$1 AND owner_id=$2 ORDER BY 1`, ownerID, ch.CharacterID); got != "60003760:10:true" {
		t.Fatalf("saved branches after nested selection = %q, want branch 10 rule only", got)
	}

	// Selected container with its nested container switched off: the nested
	// exclusion overrides the selected parent.
	step8Post(t, app, cookie, form.values("branch:60003760:10"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{10: 1, 11: 50})
	step8WantSummary(t, app, ownerID, 51, 0, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 51, 0, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "assets")
	if step8Checked(t, form, "60003760:0") || !step8Checked(t, form, "branch:60003760:10") || step8Checked(t, form, "branch:60003760:12") {
		t.Fatalf("nested exclusion render: root=%v branch10=%v branch12=%v",
			step8Checked(t, form, "60003760:0"), step8Checked(t, form, "branch:60003760:10"), step8Checked(t, form, "branch:60003760:12"))
	}
	if got := step8QueryRows(t, app, `SELECT location_id||':'||branch_id||':'||included::text FROM pipeline_asset_branches WHERE user_id=$1 AND owner_id=$2 ORDER BY 1`, ownerID, ch.CharacterID); got != "60003760:10:true|60003760:12:false" {
		t.Fatalf("saved branches after nested exclusion = %q", got)
	}
	if got := step8QueryRows(t, app, `SELECT owner_kind||':'||owner_id||':'||location_id||':'||division FROM pipeline_hangar_sources WHERE user_id=$1 ORDER BY 1`, ownerID); got != "" {
		t.Fatalf("branch-only selection wrote a root cell: %q", got)
	}

	// The legacy alias serves the same renderer and saver.
	code, legacyBody := getPage(t, app, cookie, step8Legacy)
	if code != http.StatusOK || !strings.Contains(legacyBody, "branch:60003760:10") {
		t.Fatalf("legacy hangars alias: status %d body %s", code, legacyBody)
	}
	legacyForm := step8FindForm(t, legacyBody, "character", ch.CharacterID, "assets")
	step8Post(t, app, cookie, legacyForm.values("60003760:0"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{1: 10})
	step8WantRenderedSummary(t, step8Get(t, app, cookie), 10, 0, true)

	// A newly arriving container under the selected site follows the root
	// rule without adding a saved branch row or an explicit exclusion.
	assetAt = time.Now().UTC()
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 10, TypeID: 3467, Quantity: 1, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar", IsSingleton: true},
		{ItemID: 11, TypeID: 34, Quantity: 50, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 12, TypeID: 3293, Quantity: 1, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked", IsSingleton: true},
		{ItemID: 13, TypeID: 34, Quantity: 25, LocationID: 12, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 40, TypeID: 3467, Quantity: 1, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar", IsSingleton: true},
		{ItemID: 41, TypeID: 34, Quantity: 5, LocationID: 40, LocationType: "item", LocationFlag: "Unlocked"},
	}, assetAt)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 16, 0, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "assets")
	if !step8Checked(t, form, "branch:60003760:40") {
		t.Fatalf("new container under selected site did not inherit the rule: %s", form.Raw)
	}
	step8WantStock(t, app, ownerID, map[int64]int64{1: 10, 40: 1, 41: 5})
	if got := step8QueryRows(t, app, `SELECT location_id||':'||branch_id||':'||included::text FROM pipeline_asset_branches WHERE user_id=$1 AND owner_id=$2 ORDER BY 1`, ownerID, ch.CharacterID); got != "60003760:10:false|60003760:12:false" {
		t.Fatalf("future descendant changed branch rules: %q", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("hangars page made %d outbound ESI calls", transport.calls.Load())
	}
}

func TestPipelineStep8HangarsPersonalJobRulesHTTP(t *testing.T) {
	app, transport, q, ownerID, _ := step8Setup(t)
	ch := step8Character(t, app, q, ownerID, fixtureCharA, "Pilot", "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	assetAt := time.Now().UTC()
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar"},
	}, assetAt)
	job := func(id, runs int64, status string) esi.IndustryJob {
		return pipelineTestJob(id, ch.CharacterID, 46212, 16682, 9, runs, status, step8Station)
	}
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		job(101, 1, "active"), job(102, 2, "ready"), job(103, 1, "paused"),
	}, assetAt)
	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)

	form, body := step8FormFor(t, app, cookie, "character", ch.CharacterID, "jobs")
	text := step8PageText(body)
	for _, want := range []string{
		fmt.Sprintf("owner:%d", ch.CharacterID), fmt.Sprintf("installer:%d", ch.CharacterID),
		fmt.Sprintf("output:%d:%d:%d", ch.CharacterID, step8Station, step8Station),
		"job:101", "job:102", "job:103", "Hypersynaptic Fibers", "active", "ready", "paused",
	} {
		if !strings.Contains(body, want) && !strings.Contains(text, want) {
			t.Fatalf("initial job tree missing %q", want)
		}
	}
	for _, key := range form.Keys {
		if step8Checked(t, form, key) {
			t.Fatalf("job key %q checked before any save", key)
		}
	}
	step8WantJobs(t, app, ownerID)
	step8WantSummary(t, app, ownerID, 0, 0, true)
	step8WantRenderedSummary(t, body, 0, 0, true)

	// An explicit one-job choice saves only that leaf; a newly arriving job
	// under the unchecked parent is not pulled in.
	step8Post(t, app, cookie, form.values("job:101"), http.StatusSeeOther)
	step8WantJobs(t, app, ownerID, 101)
	step8WantSummary(t, app, ownerID, 0, 750, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 750, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "jobs")
	if !step8Checked(t, form, "job:101") || step8Checked(t, form, "job:102") || step8Checked(t, form, "job:103") ||
		step8Checked(t, form, fmt.Sprintf("installer:%d", ch.CharacterID)) {
		t.Fatalf("explicit job render form=%+v", form.Checked)
	}
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		job(101, 1, "active"), job(102, 2, "ready"), job(103, 1, "paused"), job(105, 1, "active"),
	}, time.Now().UTC())
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 750, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "jobs")
	if !strings.Contains(body, "job:105") || step8Checked(t, form, "job:105") {
		t.Fatalf("explicit job selection unexpectedly followed new job: %s", form.Raw)
	}
	step8WantJobs(t, app, ownerID, 101)
	step8WantSummary(t, app, ownerID, 0, 750, true)

	// Choose the facility/output group (its current leaves are checked by the
	// form). A later job under the same group follows the saved rule.
	outputKey := fmt.Sprintf("output:%d:%d:%d", ch.CharacterID, step8Station, step8Station)
	step8Post(t, app, cookie, form.values(outputKey, "job:101", "job:102", "job:103", "job:105"), http.StatusSeeOther)
	step8WantJobs(t, app, ownerID, 101, 102, 103, 105)
	got := step8WantSummary(t, app, ownerID, 0, 3750, true)
	if strings.Contains(strings.Join(got.Notes, " "), "paused") {
		t.Fatalf("paused job should count without exclusion note: %+v", got)
	}
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 3750, true)
	if !strings.Contains(step8PageText(body), "paused") {
		t.Fatalf("rendered page lost explicit paused status label: %s", step8PageText(body))
	}
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		job(101, 1, "active"), job(102, 2, "ready"), job(103, 1, "paused"), job(105, 1, "active"), job(106, 1, "active"),
	}, time.Now().UTC())
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 4500, true)
	form = step8FindForm(t, body, "character", ch.CharacterID, "jobs")
	if !step8Checked(t, form, "job:106") {
		t.Fatalf("new job under selected facility/output is not checked: %s", form.Raw)
	}
	step8WantJobs(t, app, ownerID, 101, 102, 103, 105, 106)
	step8WantSummary(t, app, ownerID, 0, 4500, true)

	// Asset and production rules are saved independently: selecting a hangar
	// reports both pools separately, and clearing jobs keeps the hangar.
	assetForm := step8FindForm(t, body, "character", ch.CharacterID, "assets")
	step8Post(t, app, cookie, assetForm.values("60003760:0"), http.StatusSeeOther)
	step8WantSummary(t, app, ownerID, 10, 4500, true)
	step8WantJobs(t, app, ownerID, 101, 102, 103, 105, 106)
	assetForm, body = step8FormFor(t, app, cookie, "character", ch.CharacterID, "assets")
	step8WantRenderedSummary(t, body, 10, 4500, true)
	if !step8Checked(t, assetForm, "60003760:0") {
		t.Fatal("asset checkbox lost after job save")
	}
	jobForm := step8FindForm(t, body, "character", ch.CharacterID, "jobs")
	clear := jobForm.values()
	clear.Set("clear", "1")
	step8Post(t, app, cookie, clear, http.StatusSeeOther)
	step8WantJobs(t, app, ownerID)
	step8WantSummary(t, app, ownerID, 10, 0, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 10, 0, true)
	assetForm = step8FindForm(t, body, "character", ch.CharacterID, "assets")
	if !step8Checked(t, assetForm, "60003760:0") {
		t.Fatal("clearing jobs also cleared the independent hangar selection")
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("hangars page made %d outbound ESI calls", transport.calls.Load())
	}
}

func TestPipelineStep8HangarsJobOnlyCorpExternalInstallerHTTP(t *testing.T) {
	app, transport, q, ownerID, _ := step8Setup(t)
	ch := step8Character(t, app, q, ownerID, fixtureCharA, "Job reader", "esi-industry.read_corporation_jobs.v1")
	step8CorpMapping(t, app, q, ch.CharacterID, fixtureCorpA, "Director")
	jobs := esi.IndustryJobs{
		pipelineTestJob(201, fixtureMember, 46212, 16682, 9, 1, "active", step8Station),
		pipelineTestJob(202, fixtureMember, 46212, 16682, 11, 2, "ready", step8Station),
		pipelineTestJob(203, fixtureMember, 46212, 16682, 9, 1, "paused", step8Station),
		pipelineTestJob(204, step8MemberTwo, 46212, 16682, 9, 1, "active", step8StationTwo),
	}
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, jobs)
	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)

	form, body := step8FormFor(t, app, cookie, "corporation", fixtureCorpA, "jobs")
	text := step8PageText(body)
	for _, want := range []string{
		"asset access", "active", "ready", "paused",
		fmt.Sprintf("owner:%d", fixtureCorpA), fmt.Sprintf("installer:%d", fixtureMember),
		fmt.Sprintf("installer:%d", step8MemberTwo), "job:201", "job:204",
	} {
		if !strings.Contains(body, want) && !strings.Contains(text, want) {
			t.Fatalf("corp job page missing %q", want)
		}
	}
	for _, key := range form.Keys {
		if step8Checked(t, form, key) {
			t.Fatalf("corp job key %q checked before any save", key)
		}
	}
	step8WantSummary(t, app, ownerID, 0, 0, true)
	step8WantRenderedSummary(t, body, 0, 0, true)

	// External installer job 201: one run of 46212 yields 750 incoming even
	// with no corporation asset access at all.
	step8Post(t, app, cookie, form.values("job:201"), http.StatusSeeOther)
	step8WantJobs(t, app, ownerID, 201)
	summary := step8WantSummary(t, app, ownerID, 0, 750, true)
	for _, note := range summary.Notes {
		if strings.Contains(note, "unavailable") || strings.Contains(note, "unresolved") {
			t.Fatalf("unexpected note for job-only corp: %q", note)
		}
	}
	selected, err := app.pipelineSelectedJobs(context.Background(), ownerID)
	if err != nil || len(selected.ProductionLots) != 1 {
		t.Fatalf("job-only corp production lots = %+v err=%v", selected.ProductionLots, err)
	}
	lot := selected.ProductionLots[0]
	if lot.JobID != 201 || lot.Lot.TypeID != 16682 || lot.Lot.Quantity != 750 || lot.Lot.LocationID != step8Station {
		t.Fatalf("external installer production lot = %+v", lot)
	}
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 750, true)
	form = step8FindForm(t, body, "corporation", fixtureCorpA, "jobs")
	if !step8Checked(t, form, "job:201") || step8Checked(t, form, "job:204") {
		t.Fatalf("explicit corp job render form=%+v", form.Checked)
	}

	// Whole installer rule: current leaves and output groups are selected,
	// another installer stays out, and a future job follows its installer even
	// at a new output.
	installerKey := fmt.Sprintf("installer:%d", fixtureMember)
	outputKey := fmt.Sprintf("output:%d:%d:%d", fixtureMember, step8Station, step8Station)
	step8Post(t, app, cookie, form.values(installerKey, outputKey, "job:201", "job:202", "job:203"), http.StatusSeeOther)
	step8WantJobs(t, app, ownerID, 201, 202, 203)
	// Jobs covered by the installer/output rules are not stored as dormant
	// explicit inclusions or exclusions.
	if got := step8QueryRows(t, app, `SELECT owner_id||':'||job_id FROM pipeline_job_inclusions WHERE user_id=$1 ORDER BY 1`, ownerID); got != "" {
		t.Fatalf("inherited jobs stored as explicit inclusions: %q", got)
	}
	if got := step8QueryRows(t, app, `SELECT owner_id||':'||job_id FROM pipeline_job_exclusions WHERE user_id=$1 ORDER BY 1`, ownerID); got != "" {
		t.Fatalf("inherited jobs stored as explicit exclusions: %q", got)
	}
	got := step8WantSummary(t, app, ownerID, 0, 3000, true)
	if strings.Contains(strings.Join(got.Notes, " "), "paused") {
		t.Fatalf("corp paused job should count without exclusion note: %+v", got)
	}
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 3000, true)
	if !strings.Contains(step8PageText(body), "paused") {
		t.Fatalf("corp page lost explicit paused status label: %s", step8PageText(body))
	}
	jobs = append(jobs, pipelineTestJob(205, fixtureMember, 46212, 16682, 9, 1, "active", step8StationTwo))
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, jobs)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 0, 3750, true)
	form = step8FindForm(t, body, "corporation", fixtureCorpA, "jobs")
	if !step8Checked(t, form, "job:205") || step8Checked(t, form, "job:204") {
		t.Fatalf("future installer job 205 checked=%v, foreign installer 204 checked=%v",
			step8Checked(t, form, "job:205"), step8Checked(t, form, "job:204"))
	}
	step8WantJobs(t, app, ownerID, 201, 202, 203, 205)
	step8WantSummary(t, app, ownerID, 0, 3750, true)

	// Losing the corporation grant hides production and explains it, retains
	// the saved rules, and rejects an attempt to add an unseen job without
	// writing anything.
	before := step8SourceState(t, app, ownerID)
	beforeRev := step8Revision(t, app, ownerID)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	body = step8Get(t, app, cookie)
	text = step8PageText(body)
	step8WantRenderedSummary(t, body, 0, 0, false)
	for _, want := range []string{
		"Verified corporation job snapshot is unavailable; check access and sync.",
		"Corporation asset access or a verified snapshot is unavailable",
		"All production",
		"Pilot #93300001",
		"Saved rule (not in current feed)",
	} {
		if !strings.Contains(body, want) && !strings.Contains(text, want) {
			t.Fatalf("permission-loss page missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "Saved job rule (not in current feed)") || strings.Contains(text, "Job #201") {
		t.Fatalf("inherited jobs rendered as dormant explicit leaves: %s", text)
	}
	if got := step8SourceState(t, app, ownerID); got != before {
		t.Fatalf("permission loss changed saved rules:\n%s\nwant:\n%s", got, before)
	}
	summary = step8Supply(t, app, ownerID)
	if summary.Complete || summary.IncomingUnits != 0 || len(summary.Notes) == 0 {
		t.Fatalf("permission-loss summary = %+v", summary)
	}
	form = step8FindForm(t, body, "corporation", fixtureCorpA, "jobs")
	reject := form.values()
	reject.Add("visible_node", "job:999999")
	reject.Add("included_node", "job:999999")
	if code, resp := postForm(t, app, cookie, step8Hangars, reject); code != http.StatusBadRequest {
		t.Fatalf("unseen job while unavailable accepted: %d %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != before {
		t.Fatalf("rejected job changed saved rules:\n%s\nwant:\n%s", got, before)
	}
	if rev := step8Revision(t, app, ownerID); rev != beforeRev {
		t.Fatalf("rejected job changed revision %d -> %d", beforeRev, rev)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("job-only corp page made %d outbound ESI calls", transport.calls.Load())
	}
}

func TestPipelineStep8HangarsCorporationMatrixHTTP(t *testing.T) {
	app, transport, q, ownerID, _ := step8Setup(t)
	ch := step8Character(t, app, q, ownerID, fixtureCharA, "Director",
		"esi-assets.read_corporation_assets.v1 esi-corporations.read_divisions.v1")
	step8CorpMapping(t, app, q, ch.CharacterID, fixtureCorpA, "Director")
	seedVerifiedCorpAssets(t, q, ch.CharacterID, fixtureCorpA, []esi.Asset{
		{ItemID: 1, TypeID: 27, Quantity: 1, LocationID: step8Station, LocationType: "station", LocationFlag: "OfficeFolder"},
		{ItemID: 301, TypeID: 34, Quantity: 60, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG3"},
		{ItemID: 302, TypeID: 34, Quantity: 40, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG5"},
		{ItemID: 303, TypeID: 34, Quantity: 7, LocationID: step8Station, LocationType: "station", LocationFlag: "CorpSAG3"},
	})
	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)

	form, body := step8FormFor(t, app, cookie, "corporation", fixtureCorpA, "assets")
	text := step8PageText(body)
	for _, want := range []string{"Corporation", "60003760:1", "60003760:3", "60003760:5", "60003760:7"} {
		if !strings.Contains(body, want) && !strings.Contains(text, want) {
			t.Fatalf("corp matrix page missing %q", want)
		}
	}
	for _, key := range []string{"60003760:3", "60003760:5"} {
		if step8Checked(t, form, key) {
			t.Fatalf("corp cell %s checked before save", key)
		}
	}
	step8WantStock(t, app, ownerID, nil)
	step8WantRenderedSummary(t, body, 0, 0, true)

	step8Post(t, app, cookie, form.values("60003760:3", "60003760:5"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{301: 60, 302: 40, 303: 7})
	step8WantSummary(t, app, ownerID, 107, 0, true)
	body = step8Get(t, app, cookie)
	step8WantRenderedSummary(t, body, 107, 0, true)
	form = step8FindForm(t, body, "corporation", fixtureCorpA, "assets")
	if !step8Checked(t, form, "60003760:3") || !step8Checked(t, form, "60003760:5") || step8Checked(t, form, "60003760:1") || step8Checked(t, form, "60003760:7") {
		t.Fatalf("corp matrix render form=%+v", form.Checked)
	}
	if got := step8QueryRows(t, app, `SELECT location_id||':'||division FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_kind='corporation' ORDER BY 1`, ownerID); got != "60003760:3|60003760:5" {
		t.Fatalf("saved corp cells = %q", got)
	}

	// A division selected alone and saved again keeps only that cell.
	step8Post(t, app, cookie, form.values("60003760:5"), http.StatusSeeOther)
	step8WantStock(t, app, ownerID, map[int64]int64{302: 40})
	step8WantRenderedSummary(t, step8Get(t, app, cookie), 40, 0, true)
	if got := step8QueryRows(t, app, `SELECT location_id||':'||division FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_kind='corporation' ORDER BY 1`, ownerID); got != "60003760:5" {
		t.Fatalf("saved corp cells after unchecking division 3 = %q", got)
	}

	// Losing the corporation role keeps saved cells but reports the missing
	// grant and refuses new selections without writing.
	before := step8SourceState(t, app, ownerID)
	beforeRev := step8Revision(t, app, ownerID)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	body = step8Get(t, app, cookie)
	text = step8PageText(body)
	step8WantRenderedSummary(t, body, 0, 0, false)
	if !strings.Contains(text, "Corporation asset access") && !strings.Contains(text, "asset access") {
		t.Fatalf("corp asset permission loss notice missing: %s", text)
	}
	if got := step8SourceState(t, app, ownerID); got != before {
		t.Fatalf("corp permission loss changed saved cells:\n%s", got)
	}
	form = step8FindForm(t, body, "corporation", fixtureCorpA, "assets")
	if !step8Checked(t, form, "60003760:5") {
		t.Fatalf("saved corp cell not shown after permission loss: %s", form.Raw)
	}
	reject := form.values()
	reject.Add("visible_node", "60003760:2")
	reject.Add("included_node", "60003760:2")
	if code, resp := postForm(t, app, cookie, step8Hangars, reject); code != http.StatusBadRequest {
		t.Fatalf("new corp cell while unavailable accepted: %d %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != before {
		t.Fatalf("rejected corp cell changed rules:\n%s", got)
	}
	if rev := step8Revision(t, app, ownerID); rev != beforeRev {
		t.Fatalf("rejected corp cell changed revision %d -> %d", beforeRev, rev)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("corp matrix page made %d outbound ESI calls", transport.calls.Load())
	}
}

func TestPipelineStep8HangarsRejectionsStaleForeignAndIsolationHTTP(t *testing.T) {
	app, transport, q, ownerID, otherID := step8Setup(t)
	ctx := context.Background()
	pilotA := step8Character(t, app, q, ownerID, fixtureCharA, "Pilot A", "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	pilotB := step8Character(t, app, q, ownerID, fixtureCharB, "Pilot B", "esi-assets.read_assets.v1")
	foreign := step8Character(t, app, q, otherID, step8ForeignID, "Foreign", "esi-assets.read_assets.v1")
	assetAt := time.Now().UTC()
	for _, id := range []int64{pilotA.CharacterID, pilotB.CharacterID, foreign.CharacterID} {
		step8FreshSnapshot(t, q, id, esi.SnapAssets, []esi.Asset{
			{ItemID: id, TypeID: 34, Quantity: 10, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar"},
		}, assetAt)
	}
	jobA := pipelineTestJob(101, pilotA.CharacterID, 46212, 16682, 9, 1, "active", step8Station)
	jobA2 := pipelineTestJob(102, pilotA.CharacterID, 46212, 16682, 9, 1, "active", step8Station)
	step8FreshSnapshot(t, q, pilotA.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{jobA, jobA2}, assetAt)
	ownerCookie := sessionCookie(t, app, ownerID, pilotA.CharacterID, pilotA.Name)
	otherCookie := sessionCookie(t, app, otherID, foreign.CharacterID, foreign.Name)

	// Baseline selections for both linked owners of the account and another
	// account. Each save uses the live rendered form.
	formA, _ := step8FormFor(t, app, ownerCookie, "character", pilotA.CharacterID, "assets")
	step8Post(t, app, ownerCookie, formA.values("60003760:0"), http.StatusSeeOther)
	formAJobs, _ := step8FormFor(t, app, ownerCookie, "character", pilotA.CharacterID, "jobs")
	step8Post(t, app, ownerCookie, formAJobs.values("job:101"), http.StatusSeeOther)
	formB, _ := step8FormFor(t, app, ownerCookie, "character", pilotB.CharacterID, "assets")
	step8Post(t, app, ownerCookie, formB.values("60003760:0"), http.StatusSeeOther)
	formForeign, _ := step8FormFor(t, app, otherCookie, "character", foreign.CharacterID, "assets")
	step8Post(t, app, otherCookie, formForeign.values("60003760:0"), http.StatusSeeOther)
	baseline := step8SourceState(t, app, ownerID)
	otherBaseline := step8SourceState(t, app, otherID)
	step8WantStock(t, app, ownerID, map[int64]int64{fixtureCharA: 10, fixtureCharB: 10})
	step8WantJobs(t, app, ownerID, 101)
	step8WantRenderedSummary(t, step8Get(t, app, ownerCookie), 20, 750, true)

	// Stale form: capture before another save bumps the queue revision.
	staleForm, _ := step8FormFor(t, app, ownerCookie, "character", pilotA.CharacterID, "assets")
	staleValues := staleForm.values("60003760:0")
	formB, _ = step8FormFor(t, app, ownerCookie, "character", pilotB.CharacterID, "assets")
	step8Post(t, app, ownerCookie, formB.values("60003760:0"), http.StatusSeeOther)
	afterBumpRev := step8Revision(t, app, ownerID)
	if afterBumpRev <= 0 {
		t.Fatal("save did not advance the queue revision")
	}
	code, staleBody := postForm(t, app, ownerCookie, step8Hangars, staleValues)
	if code != http.StatusConflict {
		t.Fatalf("stale hangars form status %d body %s", code, staleBody)
	}
	if !strings.Contains(step8PageText(staleBody), "changed") {
		t.Fatalf("stale form response missing notice: %s", step8PageText(staleBody))
	}
	if got := step8SourceState(t, app, ownerID); got != baseline {
		t.Fatalf("stale form changed saved rules:\n%s\nwant:\n%s", got, baseline)
	}
	if rev := step8Revision(t, app, ownerID); rev != afterBumpRev {
		t.Fatalf("stale form changed revision %d -> %d", afterBumpRev, rev)
	}

	// Foreign owner IDs, unknown nodes, and another user's IDs are rejected
	// without touching either account.
	liveForm, _ := step8FormFor(t, app, ownerCookie, "character", pilotA.CharacterID, "assets")
	resetRev := step8Revision(t, app, ownerID)
	foreignOwner := liveForm.values()
	foreignOwner.Set("owner_kind", "character")
	foreignOwner.Set("owner_id", strconv.FormatInt(foreign.CharacterID, 10))
	if code, body := postForm(t, app, ownerCookie, step8Hangars, foreignOwner); code != http.StatusBadRequest {
		t.Fatalf("foreign owner id accepted: %d %s", code, body)
	}
	badVisible := liveForm.values("60003760:0")
	badVisible.Add("visible_node", "60003799:0")
	badVisible.Add("included_node", "60003799:0")
	if code, body := postForm(t, app, ownerCookie, step8Hangars, badVisible); code != http.StatusBadRequest {
		t.Fatalf("unknown asset node accepted: %d %s", code, body)
	}
	badBranch := liveForm.values("60003760:0")
	badBranch.Add("visible_node", "branch:60003760:999999")
	badBranch.Add("included_node", "branch:60003760:999999")
	if code, body := postForm(t, app, ownerCookie, step8Hangars, badBranch); code != http.StatusBadRequest {
		t.Fatalf("unknown branch accepted: %d %s", code, body)
	}
	jobForm, _ := step8FormFor(t, app, ownerCookie, "character", pilotA.CharacterID, "jobs")
	if code, body := postForm(t, app, ownerCookie, step8Hangars, jobForm.values("job:999999")); code != http.StatusBadRequest {
		t.Fatalf("unknown job accepted: %d %s", code, body)
	}
	legacyJob := url.Values{
		"source": {"jobs"}, "revision": {jobForm.Hidden.Get("revision")},
		"owner_kind": {"character"}, "owner_id": {strconv.FormatInt(pilotA.CharacterID, 10)},
		"installer": {"123456789"},
	}
	if code, body := postForm(t, app, ownerCookie, step8Hangars, legacyJob); code != http.StatusBadRequest {
		t.Fatalf("foreign installer accepted: %d %s", code, body)
	}
	if got := step8SourceState(t, app, ownerID); got != baseline {
		t.Fatalf("rejections changed owner rules:\n%s\nwant:\n%s", got, baseline)
	}
	if got := step8SourceState(t, app, otherID); got != otherBaseline {
		t.Fatalf("rejections changed other account rules:\n%s\nwant:\n%s", got, otherBaseline)
	}
	if rev := step8Revision(t, app, ownerID); rev != resetRev {
		t.Fatalf("rejections changed revision %d -> %d", resetRev, rev)
	}

	// Permission loss: the page keeps saved choices visible, explains the
	// missing grant, refuses new nodes, and makes selected readers incomplete.
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='' WHERE character_id=$1`, pilotA.CharacterID); err != nil {
		t.Fatal(err)
	}
	body := step8Get(t, app, ownerCookie)
	text := step8PageText(body)
	step8WantRenderedSummary(t, body, 10, 0, false)
	for _, want := range []string{"Relink this pilot with asset access", "job access"} {
		if !strings.Contains(body, want) && !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Fatalf("permission loss page missing %q: %s", want, text)
		}
	}
	if got := step8SourceState(t, app, ownerID); got != baseline {
		t.Fatalf("permission loss changed saved rules:\n%s", got)
	}
	assetAfterLoss := step8FindForm(t, body, "character", pilotA.CharacterID, "assets")
	rejectNew := assetAfterLoss.values("60003760:0")
	rejectNew.Add("visible_node", "60003760:1")
	rejectNew.Add("included_node", "60003760:1")
	if code, resp := postForm(t, app, ownerCookie, step8Hangars, rejectNew); code != http.StatusBadRequest {
		t.Fatalf("new asset node after permission loss accepted: %d %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != baseline {
		t.Fatalf("rejected permission-loss save changed rules:\n%s", got)
	}
	stock, err := app.pipelineSelectedStock(ctx, ownerID, nil)
	if err != nil || stock.Complete {
		t.Fatalf("revoked personal stock complete=%v err=%v", stock.Complete, err)
	}
	for _, lot := range stock.Lots {
		if lot.ItemID == fixtureCharA {
			t.Fatalf("revoked pilot stock lot survived: %+v", lot)
		}
	}
	if len(stock.Lots) != 1 {
		t.Fatalf("other linked pilot stock = %+v", stock.Lots)
	}
	jobs, err := app.pipelineSelectedJobs(ctx, ownerID)
	if err != nil || jobs.Complete || len(jobs.Jobs) != 0 {
		t.Fatalf("revoked personal jobs = %+v err=%v", jobs, err)
	}
	// Pilot B and the other account remain untouched.
	if got := step8SourceState(t, app, otherID); got != otherBaseline {
		t.Fatalf("permission loss changed other account rules:\n%s", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("rejection tests made %d outbound ESI calls", transport.calls.Load())
	}
}
