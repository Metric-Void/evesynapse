package pipelines

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"evesynapse/internal/pipeline"
)

func formValues(pairs ...string) map[string][]string {
	values := make(map[string][]string)
	for i := 0; i+1 < len(pairs); i += 2 {
		values[pairs[i]] = append(values[pairs[i]], pairs[i+1])
	}
	return values
}

func TestParseQueueRequestAcceptsCreateWithBlankJobID(t *testing.T) {
	revision, jobID, action, err := parseQueueRequest(formValues(
		"revision", "3", "action", "create", "job_id", "",
	))
	if err != nil || revision != 3 || jobID != 0 || action != "create" {
		t.Fatalf("parse create = %d %d %q %v", revision, jobID, action, err)
	}
	revision, jobID, action, err = parseQueueRequest(formValues(
		"revision", "3", "action", "update", "job_id", "42",
	))
	if err != nil || revision != 3 || jobID != 42 || action != "update" {
		t.Fatalf("parse update = %d %d %q %v", revision, jobID, action, err)
	}
	for _, moveAction := range []string{"save_plan", "enqueue"} {
		revision, jobID, action, err = parseQueueRequest(formValues(
			"revision", "5", "action", moveAction, "job_id", "42",
		))
		if err != nil || revision != 5 || jobID != 42 || action != moveAction {
			t.Fatalf("parse %s = %d %d %q %v", moveAction, revision, jobID, action, err)
		}
	}
}

func TestParseQueueRequestRejectsInvalidAndStaleShapes(t *testing.T) {
	bad := []map[string][]string{
		formValues("action", "create", "job_id", ""),                                  // missing revision
		formValues("revision", "0", "action", "create", "job_id", ""),                 // zero revision
		formValues("revision", "-1", "action", "create", "job_id", ""),                // negative revision
		formValues("revision", "1", "revision", "2", "action", "create"),              // repeated revision
		formValues("revision", "1", "action", "create", "action", "delete"),           // repeated action
		formValues("revision", "1", "action", "create", "job_id", "9"),                // create with saved ID
		formValues("revision", "1", "action", "create", "job_id", "9", "job_id", ""),  // repeated create ID
		formValues("revision", "1", "action", "create", "job_id", "x"),                // non-empty malformed create ID
		formValues("revision", "1", "action", "update"),                               // missing job ID
		formValues("revision", "1", "action", "update", "job_id", ""),                 // empty job ID
		formValues("revision", "1", "action", "update", "job_id", "0"),                // zero job ID
		formValues("revision", "1", "action", "update", "job_id", "abc"),              // malformed job ID
		formValues("revision", "1", "action", "update", "job_id", "2", "job_id", "3"), // repeated job ID
		formValues("revision", "1", "action", "line"),                                 // missing job ID
		formValues("revision", "1", "action", "delete", "job_id", "-5"),               // negative job ID
	}
	for i, values := range bad {
		if revision, jobID, action, err := parseQueueRequest(values); err == nil {
			t.Fatalf("case %d accepted: %d %d %q %v", i, revision, jobID, action, values)
		}
	}
}

func TestMoveJobTopBottomBoundaries(t *testing.T) {
	id := func(ns ...int64) []int64 { return append([]int64(nil), ns...) }
	cases := []struct {
		name   string
		ids    []int64
		id     int64
		action string
		want   []int64
		ok     bool
	}{
		{"top from middle", id(1, 2, 3, 4), 3, "top", id(3, 1, 2, 4), true},
		{"top from last", id(1, 2, 3, 4), 4, "top", id(4, 1, 2, 3), true},
		{"bottom from first", id(1, 2, 3, 4), 1, "bottom", id(2, 3, 4, 1), true},
		{"bottom from middle", id(1, 2, 3, 4), 2, "bottom", id(1, 3, 4, 2), true},
		{"up from middle", id(1, 2, 3, 4), 3, "up", id(1, 3, 2, 4), true},
		{"down from middle", id(1, 2, 3, 4), 2, "down", id(1, 3, 2, 4), true},
		{"top already top", id(1, 2, 3), 1, "top", id(1, 2, 3), false},
		{"bottom already bottom", id(1, 2, 3), 3, "bottom", id(1, 2, 3), false},
		{"up already first", id(1, 2, 3), 1, "up", id(1, 2, 3), false},
		{"down already last", id(1, 2, 3), 3, "down", id(1, 2, 3), false},
		{"missing id", id(1, 2, 3), 9, "top", id(1, 2, 3), false},
		{"unknown action", id(1, 2, 3), 2, "sideways", id(1, 2, 3), false},
		{"empty queue", nil, 1, "top", nil, false},
	}
	for _, tc := range cases {
		got := append([]int64(nil), tc.ids...)
		ok := moveJob(got, tc.id, tc.action)
		if ok != tc.ok || !equalIDs(got, tc.want) {
			t.Fatalf("%s: moveJob(%v,%d,%q) = %v,%v want %v,%v", tc.name, tc.ids, tc.id, tc.action, got, ok, tc.want, tc.ok)
		}
	}
}

func TestReorderJobAtPositionMovesBothDirectionsAndRejectsInvalid(t *testing.T) {
	id := func(ns ...int64) []int64 { return append([]int64(nil), ns...) }
	cases := []struct {
		name     string
		ids      []int64
		id       int64
		position int
		want     []int64
	}{
		{"down to last", id(1, 2, 3, 4), 1, 4, id(2, 3, 4, 1)},
		{"down to middle", id(1, 2, 3, 4), 1, 3, id(2, 3, 1, 4)},
		{"up to first", id(1, 2, 3, 4), 4, 1, id(4, 1, 2, 3)},
		{"up to middle", id(1, 2, 3, 4), 4, 2, id(1, 4, 2, 3)},
		{"same position", id(1, 2, 3), 2, 2, id(1, 2, 3)},
		{"single job", id(7), 7, 1, id(7)},
	}
	for _, tc := range cases {
		got := append([]int64(nil), tc.ids...)
		if err := reorderJobAtPosition(got, tc.id, tc.position, 5, 5); err != nil || !equalIDs(got, tc.want) {
			t.Fatalf("%s: reorderJobAtPosition(%v,%d,%d) = %v, %v want %v", tc.name, tc.ids, tc.id, tc.position, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		name     string
		ids      []int64
		id       int64
		position int
		current  int64
		expected int64
		want     error
	}{
		{"stale", id(1, 2, 3), 1, 2, 2, 1, pipeline.ErrConflict},
		{"saved or foreign", id(1, 2, 3), 9, 2, 1, 1, pipeline.ErrNotFound},
		{"zero position", id(1, 2, 3), 1, 0, 1, 1, nil},
		{"past end", id(1, 2, 3), 1, 4, 1, 1, nil},
		{"negative position", id(1, 2, 3), 1, -1, 1, 1, nil},
		{"empty queue", nil, 1, 1, 1, 1, pipeline.ErrNotFound},
	} {
		got := append([]int64(nil), tc.ids...)
		err := reorderJobAtPosition(got, tc.id, tc.position, tc.current, tc.expected)
		if tc.want != nil {
			if !errors.Is(err, tc.want) || !equalIDs(got, tc.ids) {
				t.Fatalf("%s: err=%v ids=%v want %v unchanged %v", tc.name, err, got, tc.want, tc.ids)
			}
			continue
		}
		if err == nil || !equalIDs(got, tc.ids) {
			t.Fatalf("%s: err=%v ids=%v, want error and unchanged %v", tc.name, err, got, tc.ids)
		}
	}
}

func TestParseReorderPositionIsStrictSinglePositive(t *testing.T) {
	position, err := parseReorderPosition(formValues("position", "3"))
	if err != nil || position != 3 {
		t.Fatalf("parse position = %d %v", position, err)
	}
	for _, values := range []map[string][]string{
		formValues(),
		formValues("position", ""),
		formValues("position", "0"),
		formValues("position", "-1"),
		formValues("position", "abc"),
		formValues("position", " 2"),
		formValues("position", "2 "),
		formValues("position", "+2"),
		formValues("position", "02"),
		formValues("position", "1", "position", "2"),
		formValues("position", "9223372036854775808"),
	} {
		if position, err := parseReorderPosition(values); err == nil {
			t.Fatalf("parseReorderPosition(%v) accepted %d", values, position)
		}
	}
}

func TestParseSelectedIDOptionalAndStrict(t *testing.T) {
	for _, values := range []map[string][]string{
		formValues(),
		formValues("selected_id", ""),
		formValues("selected_id", "0"),
	} {
		if selected, err := parseSelectedID(values); err != nil || selected != 0 {
			t.Fatalf("parseSelectedID(%v) = %d %v, want 0 nil", values, selected, err)
		}
	}
	if selected, err := parseSelectedID(formValues("selected_id", "42")); err != nil || selected != 42 {
		t.Fatalf("parseSelectedID(42) = %d %v", selected, err)
	}
	for _, values := range []map[string][]string{
		formValues("selected_id", "-1"),
		formValues("selected_id", "abc"),
		formValues("selected_id", " 42"),
		formValues("selected_id", "+42"),
		formValues("selected_id", "042"),
		formValues("selected_id", "1", "selected_id", "2"),
	} {
		if selected, err := parseSelectedID(values); err == nil {
			t.Fatalf("parseSelectedID(%v) accepted %d", values, selected)
		}
	}
}

func TestReorderJobsReportsStaleConflictBeforeBoundary(t *testing.T) {
	// The poster still expects revision 1 and moves job 2 up. A concurrent
	// edit moved job 2 to the top and advanced the queue to revision 2:
	// the stale request must report a conflict, not "not found".
	ids := []int64{2, 1}
	if err := reorderJobs(ids, 2, "up", 2, 1); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale boundary move = %v, want ErrConflict", err)
	}
	if !equalIDs(ids, []int64{2, 1}) {
		t.Fatalf("stale boundary move changed order: %v", ids)
	}
	if err := reorderJobs(ids, 2, "up", 1, 1); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("current boundary move = %v, want ErrNotFound", err)
	}
	if err := reorderJobs(ids, 1, "top", 1, 1); err != nil || !equalIDs(ids, []int64{1, 2}) {
		t.Fatalf("current top move = %v, order %v", err, ids)
	}
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParseTargetFieldsAllowsDuplicateProductsButRejectsDraftHazards(t *testing.T) {
	base := map[string][]string{
		"target_id":           {"", ""},
		"product_id":          {"92001", "92001"},
		"recipe_kind":         {"blueprint", "blueprint"},
		"recipe_id":           {"91001", "91001"},
		"runs":                {"2", "5"},
		"lines":               {"3", "1"},
		"target_me":           {"10", ""},
		"target_te":           {"20", ""},
		"target_facility":     {"0", "42"},
		"target_decryptor":    {"", "34201"},
		"target_origin":       {"", "30752"},
		"target_science_mode": {"copy", ""},
	}
	targets, err := parseTargetFields(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 || targets[0].ProductID != 92001 || targets[0].RunsPerLine != 2 || targets[0].Lines != 3 ||
		targets[0].MaterialEfficiency == nil || *targets[0].MaterialEfficiency != 10 ||
		targets[0].TimeEfficiency == nil || *targets[0].TimeEfficiency != 20 ||
		targets[0].FacilityID == nil || *targets[0].FacilityID != 0 ||
		targets[0].ScienceMode != "copy" ||
		targets[1].RunsPerLine != 5 || targets[1].Lines != 1 || targets[1].DecryptorOverride == nil ||
		*targets[1].DecryptorOverride != 34201 || targets[1].FacilityID == nil || *targets[1].FacilityID != 42 ||
		targets[1].OriginID == nil || *targets[1].OriginID != 30752 || targets[1].ScienceMode != "" {
		t.Fatalf("duplicate product targets = %+v", targets)
	}

	// Blank rows are skipped only when they do not name a saved target.
	withBlank := map[string][]string{
		"target_id":   {"11", "", ""},
		"product_id":  {"92001", "", ""},
		"recipe_kind": {"blueprint", "blueprint", "blueprint"},
		"recipe_id":   {"91001", "", ""},
		"runs":        {"1", "1", "1"},
		"lines":       {"1", "1", "1"},
	}
	targets, err = parseTargetFields(withBlank)
	if err != nil || len(targets) != 1 || targets[0].ID != 11 {
		t.Fatalf("blank rows = %+v %v", targets, err)
	}
	emptySaved := map[string][]string{
		"target_id":   {"11"},
		"product_id":  {""},
		"recipe_kind": {"blueprint"},
		"recipe_id":   {""},
		"runs":        {"1"},
		"lines":       {"1"},
	}
	if _, err := parseTargetFields(emptySaved); err == nil {
		t.Fatal("blank row with saved target ID accepted")
	}

	bad := []struct {
		name   string
		values map[string][]string
	}{
		{"duplicate target ID", map[string][]string{
			"target_id": {"11", "11"}, "product_id": {"92001", "92001"},
			"recipe_kind": {"blueprint", "blueprint"}, "recipe_id": {"91001", "91001"},
			"runs": {"1", "1"}, "lines": {"1", "1"},
		}},
		{"zero target ID", map[string][]string{
			"target_id": {"0"}, "product_id": {"92001"}, "recipe_kind": {"blueprint"},
			"recipe_id": {"91001"}, "runs": {"1"}, "lines": {"1"},
		}},
		{"malformed target ID", map[string][]string{
			"target_id": {"abc"}, "product_id": {"92001"}, "recipe_kind": {"blueprint"},
			"recipe_id": {"91001"}, "runs": {"1"}, "lines": {"1"},
		}},
		{"missing ID row", map[string][]string{
			"target_id": {"11"}, "product_id": {"92001", "92001"},
			"recipe_kind": {"blueprint", "blueprint"}, "recipe_id": {"91001", "91001"},
			"runs": {"1", "1"}, "lines": {"1", "1"},
		}},
		{"invalid kind", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"formula"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"},
		}},
		{"mismatched rows", map[string][]string{
			"product_id": {"92001", "92002"}, "recipe_kind": {"blueprint", "blueprint"},
			"recipe_id": {"91001"}, "runs": {"1", "1"}, "lines": {"1", "1"},
		}},
		{"overflow lines", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {strconv.FormatInt(math.MaxInt64, 10)}, "lines": {"2"},
		}},
		{"me on reaction", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"reaction"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_me": {"2"},
		}},
		{"me out of range", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_me": {"11"},
		}},
		{"negative decryptor", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_decryptor": {"-1"},
		}},
		{"all rows blank", map[string][]string{
			"product_id": {""}, "recipe_kind": {"blueprint"}, "recipe_id": {""},
			"runs": {"1"}, "lines": {"1"},
		}},
		{"te out of range", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_te": {"21"},
		}},
		{"te on reaction", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"reaction"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_te": {"1"},
		}},
		{"facility on planetary", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"planetary"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_facility": {"42"},
		}},
		{"negative facility", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_facility": {"-1"},
		}},
		{"malformed facility", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_facility": {"not-a-number"},
		}},
		{"zero origin", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_origin": {"0"},
		}},
		{"origin on reaction", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"reaction"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_origin": {"30752"},
		}},
		{"mismatched te rows", map[string][]string{
			"product_id": {"92001", "92002"}, "recipe_kind": {"blueprint", "blueprint"},
			"recipe_id": {"91001", "91001"}, "runs": {"1", "1"}, "lines": {"1", "1"},
			"target_te": {"1"},
		}},
		{"mismatched facility rows", map[string][]string{
			"product_id": {"92001", "92002"}, "recipe_kind": {"blueprint", "blueprint"},
			"recipe_id": {"91001", "91001"}, "runs": {"1", "1"}, "lines": {"1", "1"},
			"target_facility": {"0"},
		}},
		{"mismatched origin rows", map[string][]string{
			"product_id": {"92001", "92002"}, "recipe_kind": {"blueprint", "blueprint"},
			"recipe_id": {"91001", "91001"}, "runs": {"1", "1"}, "lines": {"1", "1"},
			"target_origin": {"30752"},
		}},
		{"invalid science mode", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_science_mode": {"bogus"},
		}},
		{"science mode on reaction", map[string][]string{
			"product_id": {"92001"}, "recipe_kind": {"reaction"}, "recipe_id": {"91001"},
			"runs": {"1"}, "lines": {"1"}, "target_science_mode": {"invent"},
		}},
		{"mismatched science mode rows", map[string][]string{
			"product_id": {"92001", "92002"}, "recipe_kind": {"blueprint", "blueprint"},
			"recipe_id": {"91001", "91001"}, "runs": {"1", "1"}, "lines": {"1", "1"},
			"target_science_mode": {"invent"},
		}},
	}
	for _, tc := range bad {
		if targets, err := parseTargetFields(tc.values); err == nil {
			t.Fatalf("%s accepted: %+v", tc.name, targets)
		}
	}
}

func TestParseTargetFieldsTooManyRows(t *testing.T) {
	values := map[string][]string{
		"product_id": make([]string, 101), "recipe_kind": make([]string, 101), "recipe_id": make([]string, 101),
		"runs": make([]string, 101), "lines": make([]string, 101),
	}
	for i := range values["product_id"] {
		values["product_id"][i] = "92001"
		values["recipe_kind"][i] = "blueprint"
		values["recipe_id"][i] = "91001"
		values["runs"][i] = "1"
		values["lines"][i] = "1"
	}
	if _, err := parseTargetFields(values); err == nil {
		t.Fatal("more than 100 targets accepted")
	}
}

func TestParseTargetsLegacyText(t *testing.T) {
	targets, err := parseTargets("\n 92001, blueprint, 91001, 2, 3 \n92001,blueprint,91001,5,1\n")
	if err != nil || len(targets) != 2 || targets[0].ProductID != 92001 || targets[0].RunsPerLine != 2 ||
		targets[1].Lines != 1 {
		t.Fatalf("parse targets = %+v %v", targets, err)
	}
	for _, raw := range []string{
		"", "92001,blueprint,91001,2", "92001,formula,91001,2,3",
		"92001,blueprint,0,2,3", "92001,blueprint,91001,0,3",
		"92001,blueprint,91001,2,0", "92001,blueprint,91001,9223372036854775807,2",
	} {
		if targets, err := parseTargets(raw); err == nil {
			t.Fatalf("parseTargets(%q) accepted %+v", raw, targets)
		}
	}
}

func TestDraftedTargetRowsPreserveSubmittedDraft(t *testing.T) {
	values := map[string][]string{
		"target_id":           {"11", ""},
		"product_id":          {"92001", "92002"},
		"recipe_kind":         {"blueprint", "reaction"},
		"recipe_id":           {"91001", "91002"},
		"runs":                {"2", "4"},
		"lines":               {"3", "5"},
		"target_me":           {"8", ""},
		"target_te":           {"15", ""},
		"target_facility":     {"42", "0"},
		"target_decryptor":    {"34201", ""},
		"target_origin":       {"", "30752"},
		"target_science_mode": {"existing", "invent"},
	}
	rows := draftedTargetRows(values)
	if len(rows) != 2 {
		t.Fatalf("draft rows = %+v", rows)
	}
	if rows[0].ID != "11" || rows[0].ProductID != "92001" || rows[0].Kind != "blueprint" || rows[0].RecipeID != "91001" ||
		rows[0].Runs != "2" || rows[0].Lines != "3" || rows[0].MaterialEfficiency != "8" ||
		rows[0].TimeEfficiency != "15" || rows[0].FacilityID != "42" ||
		rows[0].Decryptor != "34201" || rows[0].OriginID != "" || rows[0].ScienceMode != "existing" {
		t.Fatalf("first draft row = %+v", rows[0])
	}
	if rows[1].ID != "" || rows[1].ProductID != "92002" || rows[1].Kind != "reaction" || rows[1].RecipeID != "91002" ||
		rows[1].Runs != "4" || rows[1].Lines != "5" || rows[1].MaterialEfficiency != "" ||
		rows[1].TimeEfficiency != "" || rows[1].FacilityID != "0" ||
		rows[1].Decryptor != "" || rows[1].OriginID != "30752" || rows[1].ScienceMode != "invent" {
		t.Fatalf("second draft row = %+v", rows[1])
	}
	// A truncated sibling array must not silently drop later submitted rows.
	short := map[string][]string{"product_id": {"92001", "92002"}, "recipe_id": {"91001"}}
	rows = draftedTargetRows(short)
	if len(rows) != 2 || rows[0].RecipeID != "91001" || rows[1].ProductID != "92002" || rows[1].RecipeID != "" {
		t.Fatalf("short sibling draft rows = %+v", rows)
	}
	if rows := draftedTargetRows(map[string][]string{"product_id": make([]string, 101)}); rows != nil {
		t.Fatalf("oversized draft returned %d rows", len(rows))
	}
	if rows := draftedTargetRows(nil); rows != nil {
		t.Fatalf("empty draft returned %+v", rows)
	}
}

func TestValidRecipeKind(t *testing.T) {
	for _, kind := range []string{"blueprint", "reaction", "planetary"} {
		if !validRecipeKind(kind) {
			t.Fatalf("valid kind %q rejected", kind)
		}
	}
	for _, kind := range []string{"", "Blueprint", "formula", "invention"} {
		if validRecipeKind(kind) {
			t.Fatalf("invalid kind %q accepted", kind)
		}
	}
}
