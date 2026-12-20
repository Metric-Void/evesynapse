package pipeline

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newSourceRulesTestStore(t *testing.T) (Store, *pgxpool.Pool, int64, int64) {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	createUser := func() int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&id); err != nil {
			t.Fatalf("create test user: %v", err)
		}
		return id
	}
	return Store{Pool: pool}, pool, createUser(), createUser()
}

func sourceRulesTestRevision(t *testing.T, s Store, userID int64) int64 {
	t.Helper()
	revision, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatalf("read queue revision: %v", err)
	}
	return revision
}

func sourceRulesTestCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query: %v", err)
	}
	return n
}

func TestSourceRulesSaveLoadSidesCompatibilityAndIsolation(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := newSourceRulesTestStore(t)
	const (
		characterID = int64(900001)
		locationA   = int64(60000001)
		locationB   = int64(60000002)
	)

	rev := sourceRulesTestRevision(t, s, owner)
	if rev != 1 {
		t.Fatalf("initial revision = %d, want 1", rev)
	}
	asset := SourceRules{
		Cells: []SourceCell{
			{LocationID: locationB, Division: 0},
			{LocationID: locationA, Division: 0},
		},
		Branches: []SourceBranch{
			{LocationID: locationA, BranchID: 7002, Included: false},
			{LocationID: locationA, BranchID: 7001, Included: true},
		},
	}
	if err := s.SaveSourceRules(ctx, owner, rev, "character", characterID, false, asset); err != nil {
		t.Fatalf("save asset rules: %v", err)
	}
	got, err := s.LoadSourceRules(ctx, owner, "character", characterID)
	if err != nil {
		t.Fatalf("load asset rules: %v", err)
	}
	wantAsset := SourceRules{
		Cells: []SourceCell{
			{LocationID: locationA, Division: 0},
			{LocationID: locationB, Division: 0},
		},
		Branches: []SourceBranch{
			{LocationID: locationA, BranchID: 7001, Included: true},
			{LocationID: locationA, BranchID: 7002, Included: false},
		},
	}
	if !reflect.DeepEqual(got, wantAsset) {
		t.Fatalf("loaded asset rules = %+v, want %+v", got, wantAsset)
	}

	rev = sourceRulesTestRevision(t, s, owner)
	production := SourceRules{
		Jobs: []SourceJobRule{
			{InstallerID: 0, FacilityID: 0, OutputID: 0, Included: false},
			{InstallerID: 555, FacilityID: 0, OutputID: 0, Included: true},
			{InstallerID: 555, FacilityID: 777, OutputID: 0, Included: false},
			{InstallerID: 556, FacilityID: 0, OutputID: 888, Included: true},
		},
		IncludedJobs: []int64{2002, 2001},
		ExcludedJobs: []int64{2003},
	}
	if err := s.SaveSourceRules(ctx, owner, rev, "corporation", 555, true, production); err != nil {
		t.Fatalf("save production rules: %v", err)
	}
	// Saving production rules for one owner must leave that owner's asset
	// rules intact and must not touch the other account.
	if err := s.SaveSourceRules(ctx, owner, rev, "character", characterID, false, asset); err == nil ||
		!errors.Is(err, ErrConflict) {
		t.Fatalf("stale asset save error = %v, want ErrConflict", err)
	}
	got, err = s.LoadSourceRules(ctx, owner, "character", characterID)
	if err != nil {
		t.Fatalf("load combined rules: %v", err)
	}
	wantCombined := wantAsset
	if !reflect.DeepEqual(got, wantCombined) {
		t.Fatalf("asset rules changed after production save: %+v", got)
	}

	got, err = s.LoadSourceRules(ctx, owner, "corporation", 555)
	if err != nil {
		t.Fatalf("load production rules: %v", err)
	}
	wantProduction := SourceRules{
		Jobs: []SourceJobRule{
			{InstallerID: 0, FacilityID: 0, OutputID: 0, Included: false},
			{InstallerID: 555, FacilityID: 0, OutputID: 0, Included: true},
			{InstallerID: 555, FacilityID: 777, OutputID: 0, Included: false},
			{InstallerID: 556, FacilityID: 0, OutputID: 888, Included: true},
		},
		IncludedJobs: []int64{2001, 2002},
		ExcludedJobs: []int64{2003},
	}
	if !reflect.DeepEqual(got, wantProduction) {
		t.Fatalf("loaded production rules = %+v, want %+v", got, wantProduction)
	}
	// Positive installer-only selection remains compatible with the legacy
	// pipeline_job_sources table and is not duplicated in pipeline_job_rules.
	if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM pipeline_job_sources
		WHERE user_id=$1 AND owner_kind='corporation' AND owner_id=555`, owner); n != 1 {
		t.Fatalf("legacy installer rows = %d, want 1", n)
	}
	if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM pipeline_job_rules
		WHERE user_id=$1 AND owner_kind='corporation' AND owner_id=555`, owner); n != 3 {
		t.Fatalf("hierarchical rule rows = %d, want 3", n)
	}
	if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM pipeline_job_rules
		WHERE user_id=$1 AND installer_id=555 AND facility_id=0 AND output_id=0`, owner); n != 0 {
		t.Fatalf("installer-only rule duplicated in pipeline_job_rules: %d", n)
	}

	// Another user's load and save for the same owner IDs are isolated.
	otherLoaded, err := s.LoadSourceRules(ctx, other, "corporation", 555)
	if err != nil {
		t.Fatalf("other load: %v", err)
	}
	if !reflect.DeepEqual(otherLoaded, SourceRules{}) {
		t.Fatalf("other account saw source rules: %+v", otherLoaded)
	}
	otherRev := sourceRulesTestRevision(t, s, other)
	if err := s.SaveSourceRules(ctx, other, otherRev, "corporation", 555, true, SourceRules{
		Jobs: []SourceJobRule{{InstallerID: 555, FacilityID: 0, OutputID: 0, Included: true}},
	}); err != nil {
		t.Fatalf("other save: %v", err)
	}
	got, err = s.LoadSourceRules(ctx, owner, "corporation", 555)
	if err != nil || !reflect.DeepEqual(got, wantProduction) {
		t.Fatalf("owner rules affected by other account: %+v err=%v", got, err)
	}

	// Another owner on the same account is replaced only on its own side.
	rev = sourceRulesTestRevision(t, s, owner)
	if err := s.SaveSourceRules(ctx, owner, rev, "corporation", 556, true, SourceRules{
		Jobs: []SourceJobRule{{InstallerID: 556, FacilityID: 0, OutputID: 0, Included: false}},
	}); err != nil {
		t.Fatalf("save second owner: %v", err)
	}
	got, err = s.LoadSourceRules(ctx, owner, "corporation", 555)
	if err != nil || !reflect.DeepEqual(got, wantProduction) {
		t.Fatalf("first owner rules affected by second owner: %+v err=%v", got, err)
	}
	second, err := s.LoadSourceRules(ctx, owner, "corporation", 556)
	if err != nil {
		t.Fatalf("load second owner: %v", err)
	}
	if !reflect.DeepEqual(second, SourceRules{Jobs: []SourceJobRule{{InstallerID: 556, Included: false}}}) {
		t.Fatalf("second owner rules = %+v", second)
	}

	// Invalid users and missing users are refused.
	if _, err := s.LoadSourceRules(ctx, 0, "character", characterID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero user load error = %v, want ErrNotFound", err)
	}
	if _, err := s.LoadSourceRules(ctx, 99999999, "character", characterID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user load error = %v, want ErrNotFound", err)
	}

	// Deleting the owner cascades through every source table.
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner); err != nil {
		t.Fatalf("delete owner: %v", err)
	}
	for _, table := range []string{
		"pipeline_hangar_sources", "pipeline_asset_branches",
		"pipeline_job_sources", "pipeline_job_rules",
		"pipeline_job_inclusions", "pipeline_job_exclusions",
	} {
		if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM `+table+` WHERE user_id=$1`, owner); n != 0 {
			t.Fatalf("%s rows survived user deletion: %d", table, n)
		}
	}
	if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM pipeline_job_sources WHERE user_id=$1`, other); n != 1 {
		t.Fatalf("other user's rows deleted: %d", n)
	}
}

func TestSourceRulesLegacyInstallerDedupeAndReplacement(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, _ := newSourceRulesTestStore(t)
	const (
		corporationID = int64(98000001)
		locationID    = int64(60000101)
	)
	seeds := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
			VALUES($1,'corporation',$2,$3,2)`, []any{owner, corporationID, locationID}},
		{`INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id) VALUES
			($1,'corporation',$2,404),($1,'corporation',$2,405)`, []any{owner, corporationID}},
		{`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included) VALUES
			($1,'corporation',$2,404,0,0,true),
			($1,'corporation',$2,406,0,0,false)`, []any{owner, corporationID}},
		{`INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
			VALUES($1,'corporation',$2,501)`, []any{owner, corporationID}},
		{`INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
			VALUES($1,'corporation',$2,502)`, []any{owner, corporationID}},
	}
	for _, seed := range seeds {
		if _, err := pool.Exec(ctx, seed.query, seed.args...); err != nil {
			t.Fatalf("seed legacy sources: %v", err)
		}
	}
	got, err := s.LoadSourceRules(ctx, owner, "corporation", corporationID)
	if err != nil {
		t.Fatalf("load legacy rules: %v", err)
	}
	want := SourceRules{
		Cells: []SourceCell{{LocationID: locationID, Division: 2}},
		Jobs: []SourceJobRule{
			{InstallerID: 404, Included: true},
			{InstallerID: 405, Included: true},
			{InstallerID: 406, Included: false},
		},
		IncludedJobs: []int64{501},
		ExcludedJobs: []int64{502},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loaded legacy rules = %+v, want %+v", got, want)
	}
	// Installing a new selection replaces legacy rows for this owner only.
	rev := sourceRulesTestRevision(t, s, owner)
	if err := s.SaveSourceRules(ctx, owner, rev, "corporation", corporationID, true, SourceRules{
		Jobs: []SourceJobRule{
			{InstallerID: 404, Included: true},
			{InstallerID: 407, FacilityID: 900, OutputID: 901, Included: true},
		},
		IncludedJobs: []int64{503},
	}); err != nil {
		t.Fatalf("replace legacy rules: %v", err)
	}
	got, err = s.LoadSourceRules(ctx, owner, "corporation", corporationID)
	if err != nil {
		t.Fatalf("load replaced rules: %v", err)
	}
	if !reflect.DeepEqual(got.Jobs, []SourceJobRule{
		{InstallerID: 404, Included: true},
		{InstallerID: 407, FacilityID: 900, OutputID: 901, Included: true},
	}) {
		t.Fatalf("replaced jobs = %+v", got.Jobs)
	}
	if !reflect.DeepEqual(got.IncludedJobs, []int64{503}) || len(got.ExcludedJobs) != 0 {
		t.Fatalf("replaced one-off jobs = %+v", got)
	}
	// The root hangar cell survives production replacement.
	if !reflect.DeepEqual(got.Cells, want.Cells) {
		t.Fatalf("asset cells changed by production save: %+v", got.Cells)
	}
	if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM pipeline_job_sources WHERE user_id=$1 AND owner_id=$2`, owner, corporationID); n != 1 {
		t.Fatalf("legacy installer rows after replacement = %d, want 1", n)
	}
	if n := sourceRulesTestCount(t, pool, `SELECT count(*) FROM pipeline_job_rules WHERE user_id=$1 AND owner_id=$2`, owner, corporationID); n != 1 {
		t.Fatalf("rule rows after replacement = %d, want 1", n)
	}
}

func TestSourceRulesValidationAndConstraints(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, _ := newSourceRulesTestStore(t)
	const (
		characterID   = int64(990001)
		corporationID = int64(990002)
	)
	rev := sourceRulesTestRevision(t, s, owner)

	invalidSaves := []struct {
		name       string
		kind       string
		ownerID    int64
		production bool
		rules      SourceRules
	}{
		{"invalid kind", "alliance", corporationID, false, SourceRules{}},
		{"zero owner", "corporation", 0, false, SourceRules{}},
		{"personal nonzero division", "character", characterID, false, SourceRules{
			Cells: []SourceCell{{LocationID: 1, Division: 1}},
		}},
		{"corporate zero division", "corporation", corporationID, false, SourceRules{
			Cells: []SourceCell{{LocationID: 1, Division: 0}},
		}},
		{"corporate division eight", "corporation", corporationID, false, SourceRules{
			Cells: []SourceCell{{LocationID: 1, Division: 8}},
		}},
		{"duplicate cell", "corporation", corporationID, false, SourceRules{
			Cells: []SourceCell{{LocationID: 1, Division: 1}, {LocationID: 1, Division: 1}},
		}},
		{"zero branch", "character", characterID, false, SourceRules{
			Branches: []SourceBranch{{LocationID: 5, BranchID: 0, Included: true}},
		}},
		{"duplicate branch", "character", characterID, false, SourceRules{
			Branches: []SourceBranch{
				{LocationID: 5, BranchID: 6, Included: true},
				{LocationID: 5, BranchID: 6, Included: false},
			},
		}},
		{"negative installer", "corporation", corporationID, true, SourceRules{
			Jobs: []SourceJobRule{{InstallerID: -1, Included: true}},
		}},
		{"negative facility", "corporation", corporationID, true, SourceRules{
			Jobs: []SourceJobRule{{FacilityID: -1, Included: true}},
		}},
		{"character installer mismatch", "character", characterID, true, SourceRules{
			Jobs: []SourceJobRule{{InstallerID: characterID + 1, Included: true}},
		}},
		{"duplicate job rule", "corporation", corporationID, true, SourceRules{
			Jobs: []SourceJobRule{
				{InstallerID: 1, FacilityID: 2, Included: true},
				{InstallerID: 1, FacilityID: 2, Included: false},
			},
		}},
		{"duplicate included job", "corporation", corporationID, true, SourceRules{
			IncludedJobs: []int64{3, 3},
		}},
		{"duplicate excluded job", "corporation", corporationID, true, SourceRules{
			ExcludedJobs: []int64{3, 3},
		}},
		{"included and excluded job", "corporation", corporationID, true, SourceRules{
			IncludedJobs: []int64{3},
			ExcludedJobs: []int64{3},
		}},
		{"zero job id", "corporation", corporationID, true, SourceRules{
			ExcludedJobs: []int64{0},
		}},
	}
	for _, tc := range invalidSaves {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.SaveSourceRules(ctx, owner, rev, tc.kind, tc.ownerID, tc.production, tc.rules); err == nil {
				t.Fatal("invalid save accepted")
			}
		})
	}
	if got := sourceRulesTestRevision(t, s, owner); got != rev {
		t.Fatalf("failed saves changed revision from %d to %d", rev, got)
	}
	if err := s.SaveSourceRules(ctx, 0, rev, "character", characterID, false, SourceRules{}); err == nil {
		t.Fatal("zero user save accepted")
	}
	if err := s.SaveSourceRules(ctx, owner, 0, "character", characterID, false, SourceRules{}); err == nil {
		t.Fatal("zero revision save accepted")
	}

	// Database constraints also enforce owner and hierarchy basics.
	invalidInserts := []string{
		`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		 VALUES($1,'character',$2,$3,0,0,true)`,
		`INSERT INTO pipeline_asset_branches(user_id,owner_kind,owner_id,location_id,branch_id,included)
		 VALUES($1,'character',$2,10,0,true)`,
		`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		 VALUES($1,'corporation',$2,-1,0,0,true)`,
	}
	args := [][]any{
		{owner, characterID, characterID + 1},
		{owner, characterID},
		{owner, corporationID},
	}
	for i, query := range invalidInserts {
		if _, err := pool.Exec(ctx, query, args[i]...); err == nil {
			t.Fatalf("invalid schema insert %d accepted", i)
		}
	}

	// Character rules with the matching installer (or the owner wildcard) and
	// all-zero wildcards are valid.
	if err := s.SaveSourceRules(ctx, owner, rev, "character", characterID, true, SourceRules{
		Jobs: []SourceJobRule{
			{InstallerID: 0, FacilityID: 0, OutputID: 0, Included: true},
			{InstallerID: characterID, Included: true},
			{InstallerID: characterID, FacilityID: 4, OutputID: 5, Included: false},
		},
	}); err != nil {
		t.Fatalf("valid character rules rejected: %v", err)
	}
}
