package pipelines

import (
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPreparationConditionTonesAndHTMLClasses(t *testing.T) {
	cases := []struct{ condition, want string }{
		{"Transfer 9", "is-transfer"},
		{"Future shipment 5", "is-inbound"},
		{"Future delivery 3", "is-inbound"},
		{"Ready", "is-ready"},
		{"Shortage: buy 4", "is-shortage"},
		{"Shortage: make 2", "is-shortage"},
		{"Location unknown", "is-unknown"},
		{"Production location unknown for Factory", "is-unknown"},
		{"Something else", "is-neutral"},
	}
	row := preparationRowView{}
	for _, tc := range cases {
		if got := row.ConditionTone(tc.condition); got != tc.want {
			t.Fatalf("ConditionTone(%q) = %q, want %q", tc.condition, got, tc.want)
		}
	}

	conditions := []string{
		"Transfer 9", "Future shipment 5", "Future delivery 3", "Ready",
		"Shortage: buy 4", "Shortage: make 2", "Location unknown", "Other",
	}
	prep := preparationView{
		Items: []preparationItemView{{
			TypeID: 93001, Name: "Module", Requested: 9,
			Sites: []preparationSiteView{{SiteName: "Factory", Requested: 9, Conditions: conditions}},
		}},
	}
	prep.Rows = preparationRowViews(prep.Items)
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	v := &view{
		View: "preparation", Revision: 4,
		Selected:    pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Tone job", Mode: "build_new"}},
		Preparation: prep,
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`class="pipeline-badge is-transfer">Transfer 9`,
		`class="pipeline-badge is-inbound">Future shipment 5`,
		`class="pipeline-badge is-inbound">Future delivery 3`,
		`class="pipeline-badge is-ready">Ready`,
		`class="pipeline-badge is-shortage">Shortage: buy 4`,
		`class="pipeline-badge is-shortage">Shortage: make 2`,
		`class="pipeline-badge is-unknown">Location unknown`,
		`class="pipeline-badge is-neutral">Other`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("preparation status chip missing %q", want)
		}
	}
}
