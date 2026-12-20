package app

import (
	"context"
	"reflect"
	"testing"

	"evesynapse/internal/pipeline"
)

// TestMergeAccountsPipelineSourceRulesKeptAccountWins verifies account merge
// destination preference for the hierarchical source rule tables.
func TestMergeAccountsPipelineSourceRulesKeptAccountWins(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, _ := q.CreateUser(ctx)
	from, _ := q.CreateUser(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := app.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// Same asset branch key: destination inclusion wins over the source.
	exec(`INSERT INTO pipeline_asset_branches(user_id,owner_kind,owner_id,location_id,branch_id,included)
		VALUES($1,'character',10,20,30,true),($2,'character',10,20,30,false),
		      ($2,'character',10,20,31,false)`, kept.ID, from.ID)
	// Same job rule key: destination included flag wins; source-only moves.
	exec(`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',11,100,200,300,false),($2,'corporation',11,100,200,300,true),
		      ($2,'corporation',11,100,200,301,true)`, kept.ID, from.ID)
	// One-off selections: duplicate keys collapse to the kept account's row,
	// source-only rows move.
	exec(`INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',11,500),($2,'corporation',11,500),($2,'corporation',11,501)`, kept.ID, from.ID)
	exec(`INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',11,600),($2,'corporation',11,600),($2,'corporation',11,601)`, kept.ID, from.ID)

	if _, err := app.mergeAccounts(ctx, from.ID, kept.ID); err != nil {
		t.Fatalf("merge: %v", err)
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := app.pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	var keptIncluded bool
	if err := app.pool.QueryRow(ctx, `SELECT included FROM pipeline_asset_branches
		WHERE user_id=$1 AND owner_kind='character' AND owner_id=10 AND location_id=20 AND branch_id=30`, kept.ID).Scan(&keptIncluded); err != nil {
		t.Fatalf("kept branch row: %v", err)
	}
	if !keptIncluded {
		t.Error("merge replaced the kept account's asset branch inclusion with the source's")
	}
	if n := count(`SELECT count(*) FROM pipeline_asset_branches WHERE user_id=$1`, kept.ID); n != 2 {
		t.Errorf("kept account has %d asset branch rows, want 2", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_asset_branches WHERE user_id=$1`, from.ID); n != 1 {
		t.Errorf("source account kept %d conflicting asset branch rows, want 1 (destination wins)", n)
	}

	if err := app.pool.QueryRow(ctx, `SELECT included FROM pipeline_job_rules
		WHERE user_id=$1 AND owner_kind='corporation' AND owner_id=11 AND installer_id=100 AND facility_id=200 AND output_id=300`, kept.ID).Scan(&keptIncluded); err != nil {
		t.Fatalf("kept job rule row: %v", err)
	}
	if keptIncluded {
		t.Error("merge replaced the kept account's job rule inclusion with the source's")
	}
	if n := count(`SELECT count(*) FROM pipeline_job_rules WHERE user_id=$1`, kept.ID); n != 2 {
		t.Errorf("kept account has %d job rule rows, want 2", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_inclusions WHERE user_id=$1`, kept.ID); n != 2 {
		t.Errorf("kept account has %d included job rows, want 2", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_exclusions WHERE user_id=$1`, kept.ID); n != 2 {
		t.Errorf("kept account has %d excluded job rows, want 2", n)
	}
}

// TestMergeAccountsPipelineSourceRulesCrossTableConflicts verifies that
// cross-table conflicts resolve in favor of the destination in both
// directions, while other owners move normally.
func TestMergeAccountsPipelineSourceRulesCrossTableConflicts(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, _ := q.CreateUser(ctx)
	from, _ := q.CreateUser(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := app.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	const (
		conflictOwner = int64(11)
		otherOwner    = int64(12)
	)
	// Destination preferences:
	//   job 700 included, job 701 excluded.
	//   installer 900 positively selected in legacy pipeline_job_sources.
	//   installer 901 negatively selected in pipeline_job_rules.
	exec(`INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,700)`, kept.ID, conflictOwner)
	exec(`INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,701)`, kept.ID, conflictOwner)
	exec(`INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,900)`, kept.ID, conflictOwner)
	exec(`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,901,0,0,false)`, kept.ID, conflictOwner)

	// Incoming opposing entries for the same owner/keys.
	exec(`INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,700)`, from.ID, conflictOwner)
	exec(`INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,701)`, from.ID, conflictOwner)
	exec(`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,900,0,0,false)`, from.ID, conflictOwner)
	exec(`INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,901)`, from.ID, conflictOwner)

	// The same keys on another owner have no destination conflict and must move.
	exec(`INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,700)`, from.ID, otherOwner)
	exec(`INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,701)`, from.ID, otherOwner)
	exec(`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,900,0,0,false)`, from.ID, otherOwner)
	exec(`INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,901)`, from.ID, otherOwner)

	if _, err := app.mergeAccounts(ctx, from.ID, kept.ID); err != nil {
		t.Fatalf("merge: %v", err)
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := app.pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	// Cross-table opposing rows from the source were discarded, not moved.
	if n := count(`SELECT count(*) FROM pipeline_job_exclusions
		WHERE user_id=$1 AND owner_id=$2 AND job_id=700`, kept.ID, conflictOwner); n != 0 {
		t.Errorf("kept account gained %d incoming exclusion(s) for destination-included job", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_inclusions
		WHERE user_id=$1 AND owner_id=$2 AND job_id=701`, kept.ID, conflictOwner); n != 0 {
		t.Errorf("kept account gained %d incoming inclusion(s) for destination-excluded job", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_rules
		WHERE user_id=$1 AND owner_id=$2 AND installer_id=900`, kept.ID, conflictOwner); n != 0 {
		t.Errorf("kept account gained %d incoming negative rule(s) for legacy-selected installer", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_sources
		WHERE user_id=$1 AND owner_id=$2 AND installer_id=901`, kept.ID, conflictOwner); n != 0 {
		t.Errorf("kept account gained %d incoming legacy selection(s) for negatively ruled installer", n)
	}
	// Destination preferences remain intact.
	if n := count(`SELECT count(*) FROM pipeline_job_inclusions
		WHERE user_id=$1 AND owner_id=$2 AND job_id=700`, kept.ID, conflictOwner); n != 1 {
		t.Errorf("destination inclusion for job 700 count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_exclusions
		WHERE user_id=$1 AND owner_id=$2 AND job_id=701`, kept.ID, conflictOwner); n != 1 {
		t.Errorf("destination exclusion for job 701 count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_sources
		WHERE user_id=$1 AND owner_id=$2 AND installer_id=900`, kept.ID, conflictOwner); n != 1 {
		t.Errorf("destination legacy installer 900 count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_rules
		WHERE user_id=$1 AND owner_id=$2 AND installer_id=901 AND NOT included`, kept.ID, conflictOwner); n != 1 {
		t.Errorf("destination negative rule installer 901 count = %d, want 1", n)
	}
	// Other owners' same keys moved untouched.
	if n := count(`SELECT count(*) FROM pipeline_job_exclusions
		WHERE user_id=$1 AND owner_id=$2 AND job_id=700`, kept.ID, otherOwner); n != 1 {
		t.Errorf("other owner's exclusion count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_inclusions
		WHERE user_id=$1 AND owner_id=$2 AND job_id=701`, kept.ID, otherOwner); n != 1 {
		t.Errorf("other owner's inclusion count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_rules
		WHERE user_id=$1 AND owner_id=$2 AND installer_id=900 AND NOT included`, kept.ID, otherOwner); n != 1 {
		t.Errorf("other owner's negative rule count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM pipeline_job_sources
		WHERE user_id=$1 AND owner_id=$2 AND installer_id=901`, kept.ID, otherOwner); n != 1 {
		t.Errorf("other owner's legacy selection count = %d, want 1", n)
	}

	store := pipeline.Store{Pool: app.pool}
	conflictLoaded, err := store.LoadSourceRules(ctx, kept.ID, "corporation", conflictOwner)
	if err != nil {
		t.Fatalf("load conflict owner rules: %v", err)
	}
	if !reflect.DeepEqual(conflictLoaded.IncludedJobs, []int64{700}) ||
		!reflect.DeepEqual(conflictLoaded.ExcludedJobs, []int64{701}) ||
		!reflect.DeepEqual(conflictLoaded.Jobs, []pipeline.SourceJobRule{
			{InstallerID: 900, Included: true},
			{InstallerID: 901, Included: false},
		}) {
		t.Fatalf("loaded conflict owner rules = %+v", conflictLoaded)
	}
	otherLoaded, err := store.LoadSourceRules(ctx, kept.ID, "corporation", otherOwner)
	if err != nil {
		t.Fatalf("load other owner rules: %v", err)
	}
	if !reflect.DeepEqual(otherLoaded.IncludedJobs, []int64{701}) ||
		!reflect.DeepEqual(otherLoaded.ExcludedJobs, []int64{700}) ||
		!reflect.DeepEqual(otherLoaded.Jobs, []pipeline.SourceJobRule{
			{InstallerID: 900, Included: false},
			{InstallerID: 901, Included: true},
		}) {
		t.Fatalf("loaded other owner rules = %+v", otherLoaded)
	}
}
