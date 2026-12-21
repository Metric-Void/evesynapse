package pipelines

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/pipeline"
)

func TestHangarJobDetailFormatting(t *testing.T) {
	if got, want := hangarJobUnitsDetail(2, 80), "2 runs · 80 units"; got != want {
		t.Fatalf("runs/units = %q, want %q", got, want)
	}
	if got, want := hangarJobUnitsDetail(1, 1), "1 run · 1 unit"; got != want {
		t.Fatalf("singular runs/units = %q, want %q", got, want)
	}
	if got, want := hangarJobUnitsDetail(0, 0), "runs unavailable · units unavailable"; got != want {
		t.Fatalf("missing runs/units = %q, want %q", got, want)
	}
	if got, want := hangarJobUnitsDetail(0, 40), "runs unavailable · 40 units"; got != want {
		t.Fatalf("missing runs = %q, want %q", got, want)
	}
	if got, want := hangarJobUnitsDetail(2, 0), "2 runs · units unavailable"; got != want {
		t.Fatalf("missing units = %q, want %q", got, want)
	}
	got := hangarJobLeafDetail("active", 201, 2, 80, time.Time{})
	if want := "active · #201 · 2 runs · 80 units"; got != want {
		t.Fatalf("leaf detail = %q, want %q", got, want)
	}
	end := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	got = hangarJobLeafDetail("", 7, 1, 40, end)
	if want := "unknown · #7 · 1 run · 40 units · ends 2026-12-21 12:00 UTC"; got != want {
		t.Fatalf("leaf detail with end = %q, want %q", got, want)
	}
	if strings.Contains(got, "job(s)") || strings.Contains(got, "×") {
		t.Fatalf("leaf detail retained bad formatting: %q", got)
	}

	if got, want := hangarOutputGroupDetail("Jita", "Jita", 2), "2 jobs"; got != want {
		t.Fatalf("identical output/facility = %q, want %q", got, want)
	}
	if got, want := hangarOutputGroupDetail("Jita", "Structure", 1), "Structure · 1 job"; got != want {
		t.Fatalf("different output/facility = %q, want %q", got, want)
	}
	if got, want := hangarOutputGroupDetail("Output", "", 0), ""; got != want {
		t.Fatalf("empty group detail = %q, want %q", got, want)
	}
}

func TestCanonicalRuleChoice(t *testing.T) {
	cases := []struct {
		name          string
		checked       bool
		parentChecked bool
		savedInclude  bool
		savedExclude  bool
		feed          bool
		want          sourceRuleChoice
	}{
		{"feed checked under checked parent inherits", true, true, true, false, true, sourceRuleNone},
		{"feed checked under unchecked parent includes", true, false, false, false, true, sourceRuleInclude},
		{"feed checked overrides saved exclusion", true, false, false, true, true, sourceRuleInclude},
		{"feed unchecked under checked parent excludes", false, true, false, false, true, sourceRuleExclude},
		{"feed unchecked under unchecked parent drops include", false, false, true, false, true, sourceRuleNone},
		{"feed unchecked under unchecked parent preserves exclusion", false, false, false, true, true, sourceRuleExclude},
		{"dormant checked preserves include", true, false, true, false, false, sourceRuleInclude},
		{"dormant unchecked clears include", false, false, true, false, false, sourceRuleNone},
		{"dormant unchecked preserves exclusion", false, false, false, true, false, sourceRuleExclude},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canonicalRuleChoice(tc.checked, tc.parentChecked, tc.savedInclude, tc.savedExclude, tc.feed); got != tc.want {
				t.Fatalf("canonicalRuleChoice = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCanonicalAssetSourceRulesDoesNotExpandDescendants(t *testing.T) {
	feedBranches := map[string]module.PipelineAssetBranch{
		assetBranchKey(60003760, 10): {LocationID: 60003760, BranchID: 10, ParentID: 0, Division: 0},
		assetBranchKey(60003760, 12): {LocationID: 60003760, BranchID: 12, ParentID: 10, Division: 0},
	}
	feedCells := map[string]bool{"60003760:0": true}
	cellKey := "60003760:0"
	containerKey := assetBranchKey(60003760, 10)
	nestedKey := assetBranchKey(60003760, 12)
	visible := []string{cellKey, containerKey, nestedKey}

	// Ticking the site root leaves descendants inherited, not independent rows.
	got := canonicalAssetSourceRules(visible, map[string]bool{cellKey: true, containerKey: true, nestedKey: true}, false,
		feedCells, feedBranches, map[string]pipeline.SourceCell{}, map[string]pipeline.SourceBranch{})
	if len(got.Cells) != 1 || got.Cells[0].LocationID != 60003760 || got.Cells[0].Division != 0 || len(got.Branches) != 0 {
		t.Fatalf("root selection = %+v, want cell only", got)
	}

	// Root selected, container excluded: only the immediate exclusion persists.
	got = canonicalAssetSourceRules(visible, map[string]bool{cellKey: true}, false,
		feedCells, feedBranches, map[string]pipeline.SourceCell{}, map[string]pipeline.SourceBranch{})
	if len(got.Branches) != 1 || got.Branches[0].BranchID != 10 || got.Branches[0].Included {
		t.Fatalf("root exclusion = %+v, want container 10 false", got.Branches)
	}

	// Branch-only selection: parent checked under unchecked root; nested inherits.
	got = canonicalAssetSourceRules(visible, map[string]bool{containerKey: true, nestedKey: true}, false,
		feedCells, feedBranches, map[string]pipeline.SourceCell{}, map[string]pipeline.SourceBranch{})
	wantBranches := []pipeline.SourceBranch{{LocationID: 60003760, BranchID: 10, Included: true}}
	if !reflect.DeepEqual(got.Branches, wantBranches) || len(got.Cells) != 0 {
		t.Fatalf("branch-only selection = %+v, want %+v without cell", got, wantBranches)
	}

	// Selected container with nested container switched off keeps one exclusion.
	got = canonicalAssetSourceRules(visible, map[string]bool{containerKey: true}, false,
		feedCells, feedBranches, map[string]pipeline.SourceCell{}, map[string]pipeline.SourceBranch{})
	wantBranches = []pipeline.SourceBranch{
		{LocationID: 60003760, BranchID: 10, Included: true},
		{LocationID: 60003760, BranchID: 12, Included: false},
	}
	if !reflect.DeepEqual(got.Branches, wantBranches) {
		t.Fatalf("nested exclusion = %+v, want %+v", got.Branches, wantBranches)
	}

	// Dormant saved branch exclusion survives, dormant inclusion clears when unticked.
	saved := map[string]pipeline.SourceBranch{
		assetBranchKey(60003760, 15): {LocationID: 60003760, BranchID: 15, Included: false},
		assetBranchKey(60003760, 16): {LocationID: 60003760, BranchID: 16, Included: true},
	}
	dormantVisible := []string{cellKey, assetBranchKey(60003760, 15), assetBranchKey(60003760, 16)}
	got = canonicalAssetSourceRules(dormantVisible, map[string]bool{cellKey: true}, false,
		feedCells, feedBranches, map[string]pipeline.SourceCell{}, saved)
	wantBranches = []pipeline.SourceBranch{{LocationID: 60003760, BranchID: 15, Included: false}}
	if !reflect.DeepEqual(got.Branches, wantBranches) {
		t.Fatalf("dormant rules = %+v, want %+v", got.Branches, wantBranches)
	}
}

func canonicalJobTestFixture(ownerID int64, jobs ...module.PipelineJobOption) ([]module.PipelineInstaller, map[string]bool, map[string]bool, map[string]bool) {
	inst := module.PipelineInstaller{ID: ownerID, Name: "Pilot", Jobs: jobs}
	installers := []module.PipelineInstaller{inst}
	feedInst, feedOut, feedJobs, _ := jobFeedAllowlist(installers, ownerID, false, true)
	return installers, feedInst, feedOut, feedJobs
}

func TestCanonicalProductionSourceRulesCanonicalDifferences(t *testing.T) {
	const ownerID, facility, output = int64(90000001), int64(60003760), int64(60003760)
	ownerKey := jobOwnerKey(ownerID)
	installerKey := jobInstallerKey(ownerID)
	outputKey := jobOutputKey(ownerID, facility, output)
	installers, feedInst, feedOut, feedJobs := canonicalJobTestFixture(ownerID,
		module.PipelineJobOption{ID: 1, FacilityID: facility, OutputID: output},
		module.PipelineJobOption{ID: 2, FacilityID: facility, OutputID: output},
	)
	visible := []string{ownerKey, installerKey, outputKey, "job:1", "job:2"}
	allIncluded := map[string]bool{ownerKey: true, installerKey: true, outputKey: true, "job:1": true, "job:2": true}

	// Owner rule covers inherited descendants without duplicating them.
	got := canonicalProductionSourceRules(ownerID, false, true, visible, allIncluded, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	wantRules := []pipeline.SourceJobRule{{Included: true}}
	if !reflect.DeepEqual(got.Jobs, wantRules) || len(got.IncludedJobs) != 0 || len(got.ExcludedJobs) != 0 {
		t.Fatalf("owner rule canonicalization = %+v, want %+v only", got, wantRules)
	}

	// Leaf-only selection: no parent rule, one inclusive job; future jobs stay out.
	leafOnly := map[string]bool{"job:1": true}
	got = canonicalProductionSourceRules(ownerID, false, true, visible, leafOnly, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	if len(got.Jobs) != 0 || !reflect.DeepEqual(got.IncludedJobs, []int64{1}) || len(got.ExcludedJobs) != 0 {
		t.Fatalf("leaf-only canonicalization = %+v", got)
	}

	// Unchecked internal installer under checked owner persists an exclusion.
	form := map[string]bool{ownerKey: true}
	got = canonicalProductionSourceRules(ownerID, false, true, visible, form, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	wantRules = []pipeline.SourceJobRule{
		{Included: true},
		{InstallerID: ownerID, Included: false},
	}
	if !reflect.DeepEqual(got.Jobs, wantRules) {
		t.Fatalf("unchecked installer exclusion = %+v, want %+v", got.Jobs, wantRules)
	}

	// Output group chosen alone: only output rule, leaf inheritance needs no one-off.
	form = map[string]bool{outputKey: true, "job:1": true, "job:2": true}
	got = canonicalProductionSourceRules(ownerID, false, true, visible, form, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	wantRules = []pipeline.SourceJobRule{{InstallerID: ownerID, FacilityID: facility, OutputID: output, Included: true}}
	if !reflect.DeepEqual(got.Jobs, wantRules) || len(got.IncludedJobs) != 0 {
		t.Fatalf("output rule canonicalization = %+v, want %+v", got, wantRules)
	}

	// Unchecked job under a checked output persists an explicit exclusion.
	form = map[string]bool{outputKey: true, "job:1": true}
	got = canonicalProductionSourceRules(ownerID, false, true, visible, form, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	wantRules = []pipeline.SourceJobRule{{InstallerID: ownerID, FacilityID: facility, OutputID: output, Included: true}}
	if !reflect.DeepEqual(got.Jobs, wantRules) || !reflect.DeepEqual(got.ExcludedJobs, []int64{2}) || len(got.IncludedJobs) != 0 {
		t.Fatalf("job exclusion canonicalization = %+v", got)
	}

	// Legacy/dormant explicit exclusions survive an unchecked, unchecked-parent leaf.
	form = map[string]bool{}
	prior := pipeline.SourceRules{ExcludedJobs: []int64{2}}
	got = canonicalProductionSourceRules(ownerID, false, true, visible, form, installers, feedInst, feedOut, feedJobs, prior)
	if !reflect.DeepEqual(got.ExcludedJobs, []int64{2}) || len(got.Jobs) != 0 {
		t.Fatalf("legacy exclusion preservation = %+v", got)
	}
}

func TestCanonicalProductionSourceRulesOutputZeroDoesNotDuplicateInstallerWildcard(t *testing.T) {
	const ownerID = int64(90000002)
	ownerKey := jobOwnerKey(ownerID)
	installerKey := jobInstallerKey(ownerID)
	outputKey := jobOutputKey(ownerID, 0, 0)
	installers, feedInst, feedOut, feedJobs := canonicalJobTestFixture(ownerID,
		module.PipelineJobOption{ID: 7, FacilityID: 0, OutputID: 0},
	)
	visible := []string{ownerKey, installerKey, outputKey, "job:7"}
	// Output group with both IDs zero maps to the installer wildcard tuple.
	got := canonicalProductionSourceRules(ownerID, false, true, visible, map[string]bool{outputKey: true, "job:7": true}, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	if len(got.Jobs) != 1 || got.Jobs[0] != (pipeline.SourceJobRule{InstallerID: ownerID, Included: true}) {
		t.Fatalf("zero output rule = %+v, want one installer wildcard", got.Jobs)
	}
	if len(got.IncludedJobs) != 0 {
		t.Fatalf("zero output selected one-off jobs: %+v", got.IncludedJobs)
	}
	// Both installer and zero output checked still produces one deduplicated rule.
	got = canonicalProductionSourceRules(ownerID, false, true, visible, map[string]bool{installerKey: true, outputKey: true, "job:7": true}, installers, feedInst, feedOut, feedJobs, pipeline.SourceRules{})
	if len(got.Jobs) != 1 || got.Jobs[0] != (pipeline.SourceJobRule{InstallerID: ownerID, Included: true}) {
		t.Fatalf("duplicate wildcard rules = %+v", got.Jobs)
	}
}

func TestParseHangarBatchPostForm(t *testing.T) {
	form := url.Values{
		"action":                            {"batch"},
		"revision":                          {"7"},
		"owner_kind":                        {"corporation"}, // legacy non-scoped ignored
		"clear":                             {"1"},           // must never default-clear in batch
		"character.42.assets":               {"1"},
		"character.42.visible_node":         {"60003760:0", "branch:60003760:10"},
		"character.42.included_node":        {"60003760:0"},
		"character.42.cell":                 {"60003760:0"},
		"corporation.90000010.jobs":         {"1"},
		"corporation.90000010.visible_node": {"job:101"},
		"corporation.90000010.installer":    {"93300001"},
		"corporation.90000010.clear_jobs":   {"1"},
	}
	revision, owners, err := parseHangarBatchPostForm(form)
	if err != nil {
		t.Fatalf("parse batch: %v", err)
	}
	if revision != 7 || len(owners) != 2 {
		t.Fatalf("revision=%d owners=%d, want 7 and 2", revision, len(owners))
	}
	if owners[0].key != (hangarOwnerKey{"character", 42}) || !owners[0].assets || owners[0].jobs ||
		owners[0].clearAssets || owners[0].clearJobs || owners[0].clear {
		t.Fatalf("character owner = %+v", owners[0])
	}
	if got := owners[0].values["visible_node"]; !reflect.DeepEqual(got, []string{"60003760:0", "branch:60003760:10"}) {
		t.Fatalf("character visible_node = %v", got)
	}
	if owners[1].key != (hangarOwnerKey{"corporation", 90000010}) || !owners[1].jobs || owners[1].assets || !owners[1].clearJobs {
		t.Fatalf("corporation owner = %+v", owners[1])
	}

	// The existing source field is accepted owner-scoped as a marker alias.
	revision, owners, err = parseHangarBatchPostForm(url.Values{
		"revision": {"3"}, "character.42.source": {"jobs"}, "character.42.visible_node": {"job:1"},
	})
	if err != nil || revision != 3 || len(owners) != 1 || !owners[0].jobs || owners[0].assets {
		t.Fatalf("source alias parse: rev=%d owners=%+v err=%v", revision, owners, err)
	}

	invalid := []struct {
		name string
		form url.Values
	}{
		{"missing revision", url.Values{"action": {"batch"}}},
		{"missing marker for cell", url.Values{"revision": {"2"}, "character.42.cell": {"60003760:0"}}},
		{"missing marker for visible", url.Values{"revision": {"2"}, "character.42.visible_node": {"60003760:0"}}},
		{"missing jobs marker for installer", url.Values{"revision": {"2"}, "character.42.installer": {"42"}}},
		{"clear without marker", url.Values{"revision": {"2"}, "character.42.clear": {"1"}}},
		{"ambiguous clear", url.Values{
			"revision": {"2"}, "character.42.assets": {"1"}, "character.42.jobs": {"1"}, "character.42.clear": {"1"},
		}},
		{"clear asset without marker", url.Values{"revision": {"2"}, "character.42.clear_assets": {"1"}}},
		{"bad kind", url.Values{"revision": {"2"}, "alliance.42.assets": {"1"}}},
		{"leading zero owner id", url.Values{"revision": {"2"}, "character.042.assets": {"1"}}},
		{"zero owner id", url.Values{"revision": {"2"}, "character.0.assets": {"1"}}},
		{"unknown field", url.Values{"revision": {"2"}, "character.42.bogus": {"1"}}},
		{"bad source alias", url.Values{"revision": {"2"}, "character.42.source": {"hangars"}}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := parseHangarBatchPostForm(tc.form); err == nil {
				t.Fatal("invalid batch form accepted")
			}
		})
	}
}

func TestHangarBatchNodeKeyPartition(t *testing.T) {
	for _, key := range []string{"owner:42", "installer:93300001", "output:42:60003760:60003760", "job:101"} {
		if !isJobNodeKey(key) {
			t.Fatalf("%q not classified as a job key", key)
		}
	}
	for _, key := range []string{"60003760:0", "60003760:7", "branch:60003760:10"} {
		if isJobNodeKey(key) {
			t.Fatalf("%q classified as a job key", key)
		}
	}
}

func TestHangarValidationRevokedSyntheticParentsAndForeignReject(t *testing.T) {
	// Dormant branch-only selection renders under a synthetic parent cell.
	// That visible key may be submitted while revoked, but included new keys
	// and foreign owners with no saved rules are still rejected.
	currentAsset := pipeline.SourceRules{Branches: []pipeline.SourceBranch{{LocationID: 60003760, BranchID: 10, Included: true}}}
	updated, serr := validateHangarAssetNodes(false, module.PipelineAssetOptions{}, currentAsset,
		[]string{"60003760:0", "branch:60003760:10"}, nil)
	if serr != nil {
		t.Fatalf("revoked synthetic parent cell rejected: %v", serr.text)
	}
	if len(updated.Cells) != 0 || len(updated.Branches) != 0 {
		t.Fatalf("revoked uncheck did not clear dormant branch: %+v", updated)
	}
	if _, serr = validateHangarAssetNodes(false, module.PipelineAssetOptions{}, pipeline.SourceRules{},
		[]string{"60003760:0"}, nil); serr == nil || serr.notice {
		t.Fatalf("foreign/unsaved visible cell error = %+v, want bad request", serr)
	}
	if _, serr = validateHangarAssetNodes(false, module.PipelineAssetOptions{}, currentAsset,
		[]string{"60003760:0"}, []string{"60003760:0"}); serr == nil || !serr.notice {
		t.Fatalf("included unsaved cell while revoked error = %+v, want unavailable notice", serr)
	}

	// A saved output rule renders synthetic owner + installer parents when
	// the job feed is unavailable; unchecking them may clear the dormant rule.
	const ownerID = int64(9001)
	currentJobs := pipeline.SourceRules{Jobs: []pipeline.SourceJobRule{
		{InstallerID: ownerID, FacilityID: 2, OutputID: 3, Included: true},
	}}
	visible := []string{jobOwnerKey(ownerID), jobInstallerKey(ownerID), jobOutputKey(ownerID, 2, 3)}
	updated, serr = validateHangarProductionNodes(ownerID, false, false, nil, currentJobs, visible, nil)
	if serr != nil {
		t.Fatalf("revoked synthetic production parents rejected: %v", serr.text)
	}
	if len(updated.Jobs) != 0 || len(updated.IncludedJobs) != 0 || len(updated.ExcludedJobs) != 0 {
		t.Fatalf("revoked uncheck left dormant production rule: %+v", updated)
	}
	if _, serr = validateHangarProductionNodes(ownerID, false, false, nil, pipeline.SourceRules{},
		[]string{jobOwnerKey(ownerID)}, nil); serr == nil {
		t.Fatal("foreign/unsaved job owner visible key accepted")
	}
	if _, serr = validateHangarProductionNodes(ownerID, false, false, nil, currentJobs,
		visible, []string{jobInstallerKey(ownerID)}); serr == nil || !serr.notice {
		t.Fatalf("included unsaved synthetic installer error = %+v, want unavailable notice", serr)
	}
}
