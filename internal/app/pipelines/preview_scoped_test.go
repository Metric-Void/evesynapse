package pipelines

import (
	"context"
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

func TestPreviewDefaultsForViewIncludesScopedRulesAndSkipsExact(t *testing.T) {
	facility, decryptor, origin := int64(42), int64(34201), int64(30752)
	beforeExact := pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true, MaterialEfficiency: 2,
	}
	afterExact := pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true, MaterialEfficiency: 4,
	}
	got := previewDefaultsForView(pipeline.DefaultsPreview{
		Token:  "preview-token",
		Before: []pipeline.BlueprintDefault{beforeExact},
		After:  []pipeline.BlueprintDefault{afterExact},
		BeforeRules: []pipeline.BlueprintDefaultChange{
			{Default: beforeExact},
			{Scope: "manufacturing", Default: pipeline.BlueprintDefault{
				MakeProduct: true, MaterialEfficiency: 6, TimeEfficiency: 12, MaxRunsPerLine: 3,
			}},
			{Scope: "gas", Default: pipeline.BlueprintDefault{MaxRunsPerLine: 4}},
			{Scope: "gas", Default: pipeline.BlueprintDefault{MaxRunsPerLine: 99}},
		},
		AfterRules: []pipeline.BlueprintDefaultChange{
			{Default: afterExact},
			{Scope: "manufacturing", Default: pipeline.BlueprintDefault{
				MakeProduct: true, MaterialEfficiency: 8, TimeEfficiency: 16, MaxRunsPerLine: 4,
				FacilityID: &facility,
			}},
			{Scope: "all", Default: pipeline.BlueprintDefault{
				MakeProduct: true, MaterialEfficiency: 5, TimeEfficiency: 7, MaxRunsPerLine: 6,
				DecryptorTypeID: &decryptor, OriginID: &origin,
			}},
		},
	})
	if len(got.Before) != 1 || len(got.After) != 1 {
		t.Fatalf("exact preview rows = %d before / %d after", len(got.Before), len(got.After))
	}
	// Scoped rules follow BlueprintDefaultScopes order; exact rows and duplicate
	// scope entries from the rule snapshots are skipped.
	if len(got.BeforeRules) != 2 {
		t.Fatalf("before scoped rules = %+v", got.BeforeRules)
	}
	if got.BeforeRules[0].Scope != "gas" || got.BeforeRules[0].ScopeName != "Gas reactions" ||
		got.BeforeRules[0].ScopeKind != "reaction" || got.BeforeRules[0].MaxRunsPerLine != 4 {
		t.Fatalf("before gas rule = %+v", got.BeforeRules[0])
	}
	if got.BeforeRules[1].Scope != "manufacturing" || got.BeforeRules[1].ScopeName != "Other manufacturing" ||
		got.BeforeRules[1].ScopeKind != "blueprint" || got.BeforeRules[1].MaterialEfficiency != 6 ||
		got.BeforeRules[1].TimeEfficiency != 12 || got.BeforeRules[1].MaxRunsPerLine != 3 {
		t.Fatalf("before manufacturing rule = %+v", got.BeforeRules[1])
	}
	if len(got.AfterRules) != 2 {
		t.Fatalf("after scoped rules = %+v", got.AfterRules)
	}
	if got.AfterRules[0].Scope != "all" || got.AfterRules[0].ScopeName != "All blueprints and formulas" ||
		got.AfterRules[0].ScopeKind != "" || got.AfterRules[0].MakeProduct != true ||
		got.AfterRules[0].MaterialEfficiency != 5 || got.AfterRules[0].TimeEfficiency != 7 ||
		got.AfterRules[0].MaxRunsPerLine != 6 || got.AfterRules[0].DecryptorTypeID != decryptor ||
		got.AfterRules[0].OriginID != origin || got.AfterRules[0].FacilityID != 0 {
		t.Fatalf("after all rule = %+v", got.AfterRules[0])
	}
	if got.AfterRules[1].Scope != "manufacturing" || got.AfterRules[1].ScopeName != "Other manufacturing" ||
		got.AfterRules[1].MaterialEfficiency != 8 || got.AfterRules[1].TimeEfficiency != 16 ||
		got.AfterRules[1].MaxRunsPerLine != 4 || got.AfterRules[1].FacilityID != facility {
		t.Fatalf("after manufacturing rule = %+v", got.AfterRules[1])
	}
	for _, rows := range [][]scopedDefaultPreviewView{got.BeforeRules, got.AfterRules} {
		for _, row := range rows {
			if row.RecipeKind != "" || row.RecipeID != 0 {
				t.Fatalf("scoped rule kept a recipe identity: %+v", row)
			}
		}
	}
}

func TestPreviewTemplateRendersScopedRulesAlongsideExactRows(t *testing.T) {
	facility, decryptor, origin := int64(42), int64(34201), int64(30752)
	beforeExact := pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 11401}
	afterExact := pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true,
		MaterialEfficiency: 4, TimeEfficiency: 10, MaxRunsPerLine: 3,
	}
	preview := previewDefaultsForView(pipeline.DefaultsPreview{
		Token:  "preview-token",
		Before: []pipeline.BlueprintDefault{beforeExact},
		After:  []pipeline.BlueprintDefault{afterExact},
		BeforeRules: []pipeline.BlueprintDefaultChange{
			{Default: beforeExact},
			{Scope: "manufacturing", Default: pipeline.BlueprintDefault{
				MakeProduct: true, MaterialEfficiency: 2, TimeEfficiency: 4, MaxRunsPerLine: 2,
			}},
		},
		AfterRules: []pipeline.BlueprintDefaultChange{
			{Default: afterExact},
			{Scope: "manufacturing", Default: pipeline.BlueprintDefault{
				MakeProduct: true, MaterialEfficiency: 6, TimeEfficiency: 12, MaxRunsPerLine: 3,
			}},
			{Scope: "all", Default: pipeline.BlueprintDefault{
				MakeProduct: true, MaterialEfficiency: 5, TimeEfficiency: 7, MaxRunsPerLine: 6,
				DecryptorTypeID: &decryptor, OriginID: &origin,
			}},
			{Scope: "gas", Default: pipeline.BlueprintDefault{
				MaxRunsPerLine: 4, FacilityID: &facility,
			}},
		},
	})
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
		View: "plan", Revision: 1, Preview: preview, Search: "Rifter",
		RecipeNames: map[int64]string{
			11401: "Jaguar Blueprint", 42: "Rifter Raitaru", 34201: "Accelerant", 30752: "Tengu Relic",
		},
		Facilities: []db.UserIndustryFacility{{ID: 42, Name: "Rifter Raitaru"}},
		Decryptors: []pipeline.Decryptor{{TypeID: 34201, Name: "Accelerant"}},
		Matches: []recipeMatch{{ProductID: 587, Name: "Rifter", Kind: "blueprint", RecipeID: 691,
			Inventable: true, MaxRuns: 5, Origins: []originOption{{ID: 30752, Name: "Tengu Relic"}}}},
		TargetRows: []targetFormRow{{ID: "1", ProductID: "587", Kind: "blueprint", RecipeID: "691",
			Runs: "1", Lines: "1", ProductName: "Rifter", Inventable: true,
			Origins: []originOption{{ID: 30752, Name: "Tengu Relic"}}}},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	htmlOut := out.String()
	for _, want := range []string{
		"Reapply copied defaults", "Jaguar Blueprint",
		"Other manufacturing", "All blueprints and formulas", "Gas reactions",
		`<td>Other manufacturing <span class="muted">· group default</span></td>`,
		"Rifter Raitaru", "Accelerant", "Tengu Relic",
	} {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("preview page missing %q", want)
		}
	}
	if got := strings.Count(htmlOut, "blueprint #11401 Jaguar Blueprint"); got != 2 {
		t.Fatalf("exact preview row rendered %d times, want once before and once after", got)
	}
	if got := strings.Count(htmlOut, "· group default"); got != 4 {
		t.Fatalf("scoped preview rows = %d, want 4", got)
	}
	for _, unwanted := range []string{" #0 ", ">#0", "Site #42", "Decryptor #34201", "Origin #30752"} {
		if strings.Contains(htmlOut, unwanted) {
			t.Fatalf("preview page showed %q", unwanted)
		}
	}
}

func TestLoadPreviewNameDataResolvesScopedRuleOrigins(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedDefaultsHTTPTestSDE(t, pool)
	origin := int64(93001)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	preview := pipeline.DefaultsPreview{
		BeforeRules: []pipeline.BlueprintDefaultChange{{
			Scope: "all", Default: pipeline.BlueprintDefault{OriginID: &origin},
		}},
		AfterRules: []pipeline.BlueprintDefaultChange{{
			Scope: "manufacturing", Default: pipeline.BlueprintDefault{OriginID: &origin},
		}},
	}
	data, err := loadPreviewNameData(ctx, tx, preview, pipeline.Job{}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := data.recipes[origin]; got != "Origin Blueprint A" {
		t.Fatalf("scoped rule origin name = %q", got)
	}
	if got := data.types[origin]; got != "Origin Blueprint A" {
		t.Fatalf("scoped rule origin type = %q", got)
	}
}
