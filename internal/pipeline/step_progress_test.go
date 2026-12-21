package pipeline

import (
	"reflect"
	"strings"
	"testing"
)

func TestStepProgressLinesCollapsePreservesOrderAndSums(t *testing.T) {
	lines := []GrossLine{
		{
			StepKey: "target:9", LineKey: "slot:0",
			Signature: "gross:v1;root;product=92001;recipe=blueprint:91001;per_run=2;me=10;te=20;factor=90/100;decryptor=34201;runs_per_line=2;lines=2;site_id=100;site_material=1.1;site_time=0.9;origin=91111",
			ProductID: 92001, TargetID: 9, Slot: 0, Runs: 2, Output: 4, Seconds: 120,
		},
		{
			StepKey: "intermediate:2:blueprint:22", LineKey: "slot:0",
			Signature: "gross:v1;intermediate;product=2;recipe=blueprint:22;per_run=2;me=10;te=20;factor=90/100;decryptor=none;max_runs=10;runs=10",
			ProductID: 2, TargetID: 0, Slot: 0, Runs: 10, Output: 20, Seconds: 400,
		},
		{
			StepKey: "target:9", LineKey: "slot:1",
			Signature: "gross:v1;root;product=92001;recipe=blueprint:91001;per_run=2;me=10;te=20;factor=90/100;decryptor=34201;runs_per_line=2;lines=2;site_id=100;site_material=1.1;site_time=0.9;origin=91111",
			ProductID: 92001, TargetID: 9, Slot: 1, Runs: 2, Output: 4, Seconds: 120,
		},
	}
	before := append([]GrossLine(nil), lines...)

	got := StepProgressLines(lines)
	if !reflect.DeepEqual(lines, before) {
		t.Fatal("StepProgressLines mutated its input")
	}
	if len(got) != 2 {
		t.Fatalf("collapsed lines = %+v, want 2 steps", got)
	}
	root := got[0]
	if root.StepKey != "target:9" || root.LineKey != "step" || root.Slot != 0 ||
		root.ProductID != 92001 || root.TargetID != 9 ||
		root.Runs != 4 || root.Output != 8 || root.Seconds != 240 {
		t.Fatalf("root aggregate = %+v", root)
	}
	const wantRootSignature = "gross:v1;root;product=92001;recipe=blueprint:91001;per_run=2;me=10;te=20;factor=90/100;decryptor=34201;site_id=100;site_material=1.1;site_time=0.9;origin=91111"
	if root.Signature != wantRootSignature {
		t.Fatalf("root aggregate signature = %q, want %q", root.Signature, wantRootSignature)
	}
	child := got[1]
	if child.StepKey != "intermediate:2:blueprint:22" || child.LineKey != "step" ||
		child.Slot != 0 || child.ProductID != 2 || child.TargetID != 0 ||
		child.Runs != 10 || child.Output != 20 || child.Seconds != 400 {
		t.Fatalf("intermediate aggregate = %+v", child)
	}
	const wantChildSignature = "gross:v1;intermediate;product=2;recipe=blueprint:22;per_run=2;me=10;te=20;factor=90/100;decryptor=none"
	if child.Signature != wantChildSignature {
		t.Fatalf("intermediate aggregate signature = %q, want %q", child.Signature, wantChildSignature)
	}
}

func TestStepProgressSignatureStableAcrossReSplit(t *testing.T) {
	cfg := lineConfig{
		Route:              Route{ProductID: 587, Kind: "blueprint", RecipeID: 691},
		Recipe:             Recipe{ProductID: 587, Output: 1},
		FactorNumerator:    90,
		FactorDenominator:  100,
		MaxRunsPerLine:     100,
		MaterialEfficiency: 10,
		TimeEfficiency:     20,
		Decryptor:          34201,
	}
	const siteAndOrigin = ";site_id=100;site_material=1.1;site_time=0.9;origin=91111"

	rootCfg := cfg
	rootCfg.MaxRunsPerLine = 0
	rootLines := []GrossLine{
		{StepKey: "target:9", LineKey: "slot:0", Signature: rootSignature(rootCfg, 2, 2) + siteAndOrigin, Runs: 2},
		{StepKey: "target:9", LineKey: "slot:1", Signature: rootSignature(rootCfg, 2, 2) + siteAndOrigin, Runs: 2},
	}
	rootResplit := []GrossLine{
		{StepKey: "target:9", LineKey: "slot:0", Signature: rootSignature(rootCfg, 1, 4) + siteAndOrigin, Runs: 1},
		{StepKey: "target:9", LineKey: "slot:1", Signature: rootSignature(rootCfg, 1, 4) + siteAndOrigin, Runs: 1},
		{StepKey: "target:9", LineKey: "slot:2", Signature: rootSignature(rootCfg, 1, 4) + siteAndOrigin, Runs: 1},
		{StepKey: "target:9", LineKey: "slot:3", Signature: rootSignature(rootCfg, 1, 4) + siteAndOrigin, Runs: 1},
	}
	first := StepProgressLines(rootLines)[0]
	second := StepProgressLines(rootResplit)[0]
	if first.Signature != second.Signature || first.Runs != 4 || second.Runs != 4 {
		t.Fatalf("root signature changed across split: %+v vs %+v", first, second)
	}
	if strings.Contains(first.Signature, "runs_per_line") || strings.Contains(first.Signature, "lines=") ||
		strings.Contains(first.Signature, "runs_total") {
		t.Fatalf("root aggregate retained split or quantity fields: %q", first.Signature)
	}
	if !strings.Contains(first.Signature, "site_id=100") ||
		!strings.Contains(first.Signature, "origin=91111") {
		t.Fatalf("root aggregate missing definition fields: %q", first.Signature)
	}

	cap100 := cfg
	cap50 := cfg
	cap50.MaxRunsPerLine = 50
	childLines := []GrossLine{
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:0", Signature: intermediateSignature(cap100, 100) + siteAndOrigin, Runs: 100},
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:1", Signature: intermediateSignature(cap100, 100) + siteAndOrigin, Runs: 100},
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:2", Signature: intermediateSignature(cap100, 50) + siteAndOrigin, Runs: 50},
	}
	childResplit := []GrossLine{
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:0", Signature: intermediateSignature(cap50, 50) + siteAndOrigin, Runs: 50},
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:1", Signature: intermediateSignature(cap50, 50) + siteAndOrigin, Runs: 50},
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:2", Signature: intermediateSignature(cap50, 50) + siteAndOrigin, Runs: 50},
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:3", Signature: intermediateSignature(cap50, 50) + siteAndOrigin, Runs: 50},
		{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:4", Signature: intermediateSignature(cap50, 50) + siteAndOrigin, Runs: 50},
	}
	childFirst := StepProgressLines(childLines)[0]
	childSecond := StepProgressLines(childResplit)[0]
	if childFirst.Signature != childSecond.Signature || childFirst.Runs != 250 || childSecond.Runs != 250 {
		t.Fatalf("intermediate signature changed across cap/line split: %+v vs %+v", childFirst, childSecond)
	}
	if strings.Contains(childFirst.Signature, "max_runs") || strings.Contains(childFirst.Signature, ";runs=") ||
		strings.Contains(childFirst.Signature, "runs_total") {
		t.Fatalf("intermediate aggregate retained split or quantity fields: %q", childFirst.Signature)
	}
}

func TestStepProgressSignatureIgnoresQuantityForRootAndIntermediate(t *testing.T) {
	rootCfg := lineConfig{
		Route: Route{ProductID: 587, Kind: "blueprint", RecipeID: 691}, Recipe: Recipe{ProductID: 587, Output: 1},
		FactorNumerator: 90, FactorDenominator: 100, MaxRunsPerLine: 1,
		MaterialEfficiency: 10, TimeEfficiency: 20, Decryptor: 34201,
	}
	childCfg := rootCfg
	childCfg.Route = Route{ProductID: 93001, Kind: "reaction", RecipeID: 91002}
	childCfg.Recipe = Recipe{ProductID: 93001, Output: 1}
	childCfg.MaxRunsPerLine = 80
	aggregate := func(stepKey string, raw string, runs int64) string {
		return StepProgressLines([]GrossLine{{
			StepKey: stepKey, LineKey: "slot:0", Signature: raw, Runs: runs,
		}})[0].Signature
	}
	rootSmall := aggregate("target:1", rootSignature(rootCfg, 1, 1)+";site_id=100;origin=91111", 1)
	rootLarge := aggregate("target:1", rootSignature(rootCfg, 10, 10)+";site_id=100;origin=91111", 100)
	if rootSmall != rootLarge {
		t.Fatalf("root quantity edit changed signature: %q vs %q", rootSmall, rootLarge)
	}
	childSmall := aggregate("intermediate:93001:reaction:91002", intermediateSignature(childCfg, 80)+";site_id=100", 80)
	childLarge := aggregate("intermediate:93001:reaction:91002", intermediateSignature(childCfg, 10)+";site_id=100", 900)
	if childSmall != childLarge {
		t.Fatalf("intermediate quantity edit changed signature: %q vs %q", childSmall, childLarge)
	}
}

func TestStepProgressSignatureChangesWithGrossDefinition(t *testing.T) {
	baseCfg := lineConfig{
		Route:              Route{ProductID: 587, Kind: "blueprint", RecipeID: 691},
		Recipe:             Recipe{ProductID: 587, Output: 1},
		FactorNumerator:    90,
		FactorDenominator:  100,
		MaxRunsPerLine:     1,
		MaterialEfficiency: 10,
		TimeEfficiency:     20,
		Decryptor:          34201,
	}
	const siteAndOrigin = ";site_id=100;site_material=1.1;site_time=0.9;origin=91111"
	aggregate := func(cfg lineConfig, runs int64, siteOrigin string) string {
		signature := rootSignature(cfg, runs, 1) + siteOrigin
		return StepProgressLines([]GrossLine{{StepKey: "target:9", LineKey: "slot:0", Signature: signature, Runs: runs}})[0].Signature
	}
	base := aggregate(baseCfg, 4, siteAndOrigin)
	if quantity := aggregate(baseCfg, 5, siteAndOrigin); quantity != base {
		t.Fatalf("quantity-only change changed signature: %q vs %q", quantity, base)
	}
	for _, tc := range []struct {
		name string
		got  string
	}{
		{"ME", aggregate(func() lineConfig { c := baseCfg; c.MaterialEfficiency = 11; return c }(), 4, siteAndOrigin)},
		{"TE", aggregate(func() lineConfig { c := baseCfg; c.TimeEfficiency = 21; return c }(), 4, siteAndOrigin)},
		{"factor", aggregate(func() lineConfig { c := baseCfg; c.FactorNumerator = 91; return c }(), 4, siteAndOrigin)},
		{"decryptor", aggregate(func() lineConfig { c := baseCfg; c.Decryptor = 34202; return c }(), 4, siteAndOrigin)},
		{"recipe", aggregate(func() lineConfig { c := baseCfg; c.Route.RecipeID = 692; return c }(), 4, siteAndOrigin)},
		{"site", aggregate(baseCfg, 4, ";site_id=101;site_material=1.1;site_time=0.9;origin=91111")},
		{"site material", aggregate(baseCfg, 4, ";site_id=100;site_material=1.2;site_time=0.9;origin=91111")},
		{"origin", aggregate(baseCfg, 4, ";site_id=100;site_material=1.1;site_time=0.9;origin=91112")},
	} {
		if tc.got == base {
			t.Fatalf("%s change kept signature %q", tc.name, base)
		}
	}
}

func TestStepProgressSignatureHashesOversizedDefinition(t *testing.T) {
	cfg := lineConfig{
		Route:              Route{ProductID: 587, Kind: "blueprint", RecipeID: 691},
		Recipe:             Recipe{ProductID: 587, Output: 1},
		FactorNumerator:    90,
		FactorDenominator:  100,
		MaxRunsPerLine:     1,
		MaterialEfficiency: 10,
		TimeEfficiency:     20,
		Decryptor:          -1,
	}
	longToken := "note=" + strings.Repeat("x", 600)
	first := StepProgressLines([]GrossLine{{
		StepKey: "target:9", LineKey: "slot:0",
		Signature: rootSignature(cfg, 4, 1) + ";" + longToken,
		Runs:      4,
	}})[0]
	second := StepProgressLines([]GrossLine{{
		StepKey: "target:9", LineKey: "slot:0",
		Signature: rootSignature(cfg, 1, 4) + ";" + longToken,
		Runs:      4,
	}})[0]
	if first.Signature != second.Signature {
		t.Fatalf("hashed signature changed across re-split: %q vs %q", first.Signature, second.Signature)
	}
	if !strings.HasPrefix(first.Signature, "gross-step:v1:") || len(first.Signature) > 512 {
		t.Fatalf("oversized signature was not hashed within limits: len=%d %q", len(first.Signature), first.Signature)
	}
	if changed := StepProgressLines([]GrossLine{{
		StepKey: "target:9", LineKey: "slot:0",
		Signature: rootSignature(cfg, 4, 1) + ";" + longToken,
		Runs:      5,
	}})[0]; changed.Signature != first.Signature {
		t.Fatalf("quantity-only change altered hashed signature %q vs %q", changed.Signature, first.Signature)
	}
}

func TestStepSignatureMatchesLegacyRunsTotalOnly(t *testing.T) {
	current := "gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=10;te=20;factor=90/100;decryptor=34201;site_id=100;origin=91111"
	legacy := current + ";runs_total=4"
	if !StepSignatureMatches(current, current) || !StepSignatureMatches(current, legacy) {
		t.Fatalf("quantity variants did not match: %q / %q", current, legacy)
	}
	for _, changed := range []string{
		"gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=11;te=20;factor=90/100;decryptor=34201;site_id=100;origin=91111;runs_total=4",
		"gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=10;te=20;factor=90/100;decryptor=34201;site_id=101;origin=91111;runs_total=4",
		"gross:v1;root;product=587;recipe=blueprint:692;per_run=1;me=10;te=20;factor=90/100;decryptor=34201;site_id=100;origin=91111;runs_total=4",
		"gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=10;te=20;factor=90/100;decryptor=34201;site_id=100;origin=91112",
	} {
		if StepSignatureMatches(current, changed) {
			t.Fatalf("definition change matched current: %q", changed)
		}
	}
	hashed := "gross-step:v1:" + strings.Repeat("a", 64)
	if StepSignatureMatches(current, hashed) || StepSignatureMatches(current, "") || StepSignatureMatches("", legacy) {
		t.Fatal("hashed or empty legacy signature matched without exact identity")
	}
}

func TestStepProgressLinesEmptyInput(t *testing.T) {
	if got := StepProgressLines(nil); got != nil {
		t.Fatalf("nil input = %+v, want nil", got)
	}
	if got := StepProgressLines([]GrossLine{}); got != nil {
		t.Fatalf("empty input = %+v, want nil", got)
	}
}

func TestStepProgressLinesSignatureProductRemainsParseable(t *testing.T) {
	line := StepProgressLines([]GrossLine{{
		StepKey:   "target:1",
		LineKey:   "slot:0",
		Signature: "gross:v1;root;product=92001;recipe=blueprint:91001;runs_per_line=1;lines=1",
		ProductID: 92001,
		TargetID:  1,
		Runs:      1,
	}})[0]
	fields := strings.FieldsFunc(line.Signature, func(r rune) bool { return r == ';' })
	found := false
	for _, field := range fields {
		if field == "product=92001" {
			found = true
		}
	}
	if !found {
		t.Fatalf("aggregate signature lost parseable product field: %q", line.Signature)
	}
}
