package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
)

func seedProfitAuditSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	_, err := app.pool.Exec(ctx, `INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30000142,'Jita',10000002,0.9),(30004759,'Tama',10000002,0.3);
		INSERT INTO sde_blueprints (blueprint_type_id, product_type_id, product_quantity, max_production_limit, manufacturing_time_seconds, is_reaction) VALUES
		(9301,9302,1,100,600,false),(9311,9312,1,100,600,true);
		INSERT INTO sde_blueprint_materials (blueprint_type_id, material_type_id, quantity) VALUES
		(9301,34,100),(9311,50,50);
		INSERT INTO sde_invention (blueprint_type_id, product_type_id, runs) VALUES (9301,9303,10);
		INSERT INTO sde_invention_materials (blueprint_type_id, material_type_id, quantity) VALUES (9301,20410,2);
		INSERT INTO market_region_stats (region_id, type_id, best_sell, best_buy, updated_at) VALUES
		(10000002,34,6,5,'`+now+`'),(10000002,50,6,5,'`+now+`'),(10000002,9302,500,450,'`+now+`'),(10000002,9312,500,450,'`+now+`'),(10000002,20410,1100,1000,'`+now+`')`)
	if err != nil {
		t.Fatalf("seed profit audit SDE: %v", err)
	}
}

type profitAuditJobState struct {
	bonus  float64
	source string
	qty    int64
}

func readProfitAuditJob(t *testing.T, app *Application, ownerID, jobID, materialType int64) profitAuditJobState {
	t.Helper()
	var st profitAuditJobState
	if err := app.pool.QueryRow(context.Background(), `SELECT material_bonus, bonus_source FROM ledger_jobs
		WHERE owner_kind='char' AND owner_id=$1 AND job_id=$2`, ownerID, jobID).Scan(&st.bonus, &st.source); err != nil {
		t.Fatalf("read ledger job %d: %v", jobID, err)
	}
	if err := app.pool.QueryRow(context.Background(), `SELECT quantity FROM ledger_job_materials
		WHERE owner_kind='char' AND owner_id=$1 AND job_id=$2 AND type_id=$3`, ownerID, jobID, materialType).Scan(&st.qty); err != nil {
		t.Fatalf("read ledger job %d material %d: %v", jobID, materialType, err)
	}
	return st
}

func assertProfitAuditJob(t *testing.T, app *Application, ownerID, jobID, materialType int64, wantBonus float64, wantSource string, wantQty int64) {
	t.Helper()
	got := readProfitAuditJob(t, app, ownerID, jobID, materialType)
	if math.Abs(got.bonus-wantBonus) > 1e-9 || got.source != wantSource || got.qty != wantQty {
		t.Fatalf("job %d = bonus %v source %q qty %d; want bonus %v source %q qty %d", jobID, got.bonus, got.source, got.qty, wantBonus, wantSource, wantQty)
	}
}

func TestProfitExactFacilityManualOverrideRemovalAndInventionExclusion(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Exact Pilot")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	seedProfitAuditSDE(t, app)
	const facID int64 = 1035000000401
	if _, err := app.pool.Exec(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,structure_id,system_id,hull_type_id,activity,me_rig,te_rig,rig_fit_mode)
		VALUES($1,'Exact Raitaru',$2,30000142,35825,'manufacturing','t2','t2','exact')`, user.ID, facID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 701, ActivityID: 1, BlueprintTypeID: 9301, ProductTypeID: 9302, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: facID},
		{JobID: 702, ActivityID: 8, BlueprintTypeID: 9301, ProductTypeID: 9303, Runs: 2, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: facID},
		{JobID: 703, ActivityID: 11, BlueprintTypeID: 9311, ProductTypeID: 9312, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: facID},
	})
	if _, err := q.GetCharacter(ctx, fixtureCharA); err != nil {
		t.Fatal(err)
	}
	ch, _ = q.GetCharacter(ctx, fixtureCharA)
	app.refreshProfitLedger(ctx, ch, now)

	// New exact fits are planner assumptions; an asset-location mapping alone
	// does not silently flatten them into a Profit scalar bonus.
	assertProfitAuditJob(t, app, fixtureCharA, 701, 34, 0, "none_assumed", 100)
	assertProfitAuditJob(t, app, fixtureCharA, 702, 20410, 0, "none_assumed", 4)
	assertProfitAuditJob(t, app, fixtureCharA, 703, 50, 0, "none_assumed", 50)

	postOverride := func(raw string) {
		t.Helper()
		form := url.Values{"facility_id": {strconv.FormatInt(facID, 10)}, "bonus": {raw}}
		if code, body := postForm(t, app, cookie, "/profit/facility", form); code != http.StatusSeeOther {
			t.Fatalf("POST /profit/facility bonus=%q: status %d %s", raw, code, body)
		}
	}
	postOverride("5")
	assertProfitAuditJob(t, app, fixtureCharA, 701, 34, 5, "user_declared", 95)
	assertProfitAuditJob(t, app, fixtureCharA, 702, 20410, 0, "none_assumed", 4)
	assertProfitAuditJob(t, app, fixtureCharA, 703, 50, 5, "user_declared", 48)

	// Clearing the override must not reapply a productless exact 0 bonus or
	// rewrite the invention job's datacores/bonus source.
	postOverride("")
	assertProfitAuditJob(t, app, fixtureCharA, 701, 34, 0, "none_assumed", 100)
	assertProfitAuditJob(t, app, fixtureCharA, 702, 20410, 0, "none_assumed", 4)
	assertProfitAuditJob(t, app, fixtureCharA, 703, 50, 0, "none_assumed", 50)
	var exactSources int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM ledger_jobs WHERE bonus_source IN ('exact_product_specific','saved_structure_exact')`).Scan(&exactSources); err != nil || exactSources != 0 {
		t.Fatalf("exact scalar/source leaked into ledger jobs: %d %v", exactSources, err)
	}
}

func TestProfitLegacyOverrideRemovalAndHistoricalStructureEdits(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Legacy Pilot")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	seedProfitAuditSDE(t, app)
	const facID int64 = 1035000000402
	var savedID int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,structure_id,system_id,hull_type_id,activity,me_rig,te_rig)
		VALUES($1,'Legacy Sotiyo',$2,30000142,35827,'manufacturing','t2','t2') RETURNING id`, user.ID, facID).Scan(&savedID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 711, ActivityID: 1, BlueprintTypeID: 9301, ProductTypeID: 9302, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: facID},
	})
	app.refreshProfitLedger(ctx, ch, now)

	legacyBonus := 3.376
	assertProfitAuditJob(t, app, fixtureCharA, 711, 34, legacyBonus, "saved_structure", 97)

	postOverride := func(raw string) {
		t.Helper()
		form := url.Values{"facility_id": {strconv.FormatInt(facID, 10)}, "bonus": {raw}}
		if code, body := postForm(t, app, cookie, "/profit/facility", form); code != http.StatusSeeOther {
			t.Fatalf("POST /profit/facility bonus=%q: status %d %s", raw, code, body)
		}
	}
	postOverride("5")
	assertProfitAuditJob(t, app, fixtureCharA, 711, 34, 5, "user_declared", 95)
	postOverride("")
	assertProfitAuditJob(t, app, fixtureCharA, 711, 34, legacyBonus, "saved_structure", 97)

	// Editing a mapped legacy structure (unmapping and changing rigs) must not
	// rewrite historical Profit job assumptions.
	edit := url.Values{"id": {strconv.FormatInt(savedID, 10)}, "name": {"Legacy Sotiyo"}, "system": {"Jita"},
		"hull": {"35827"}, "me": {"t1"}, "te": {"none"}, "tax": {"1"}}
	if code, body := postForm(t, app, cookie, "/industry/structures/", edit); code != http.StatusSeeOther {
		t.Fatalf("edit structure status %d %s", code, body)
	}
	var mapped *int64
	if err := app.pool.QueryRow(ctx, `SELECT structure_id FROM user_industry_facilities WHERE id=$1`, savedID).Scan(&mapped); err != nil {
		t.Fatal(err)
	}
	if mapped != nil {
		t.Fatalf("edit did not clear mapping: %v", *mapped)
	}
	assertProfitAuditJob(t, app, fixtureCharA, 711, 34, legacyBonus, "saved_structure", 97)

	if code, body := postForm(t, app, cookie, "/industry/structures/delete", url.Values{"id": {strconv.FormatInt(savedID, 10)}}); code != http.StatusSeeOther {
		t.Fatalf("delete structure status %d %s", code, body)
	}
	assertProfitAuditJob(t, app, fixtureCharA, 711, 34, legacyBonus, "saved_structure", 97)
}

func TestProfitDuplicateMappingIsAmbiguous(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Duplicate Pilot")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	seedProfitAuditSDE(t, app)
	const facID int64 = 1035000000403
	if _, err := app.pool.Exec(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,structure_id,system_id,hull_type_id,activity,me_rig,te_rig) VALUES
		($1,'Twin One',$2,30000142,35825,'manufacturing','t1','none'),
		($1,'Twin Two',$2,30000142,35825,'manufacturing','t2','none')`, user.ID, facID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 721, ActivityID: 1, BlueprintTypeID: 9301, ProductTypeID: 9302, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: facID},
	})
	app.refreshProfitLedger(ctx, ch, now)
	resolved := app.resolveFacilityBonuses(ctx, user.ID, []int64{fixtureCharA})[facID]
	if resolved.Source != "ambiguous_mapping" || resolved.Candidates != 2 || resolved.Bonus != 0 {
		t.Fatalf("duplicate mapping resolved ambiguously = %+v", resolved)
	}
	assertProfitAuditJob(t, app, fixtureCharA, 721, 34, 0, "none_assumed", 100)

	postOverride := func(raw string) {
		t.Helper()
		form := url.Values{"facility_id": {strconv.FormatInt(facID, 10)}, "bonus": {raw}}
		if code, body := postForm(t, app, cookie, "/profit/facility", form); code != http.StatusSeeOther {
			t.Fatalf("POST /profit/facility bonus=%q: status %d %s", raw, code, body)
		}
	}
	postOverride("5")
	assertProfitAuditJob(t, app, fixtureCharA, 721, 34, 5, "user_declared", 95)
	postOverride("")
	assertProfitAuditJob(t, app, fixtureCharA, 721, 34, 0, "none_assumed", 100)
}

func TestProfitReactionActivityMatchingAndOverrideRemoval(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Reaction Pilot")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	seedProfitAuditSDE(t, app)
	const reactionFacID int64 = 1035000000404
	const manufacturingFacID int64 = 1035000000405
	if _, err := app.pool.Exec(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,structure_id,system_id,hull_type_id,activity,me_rig,te_rig) VALUES
		($1,'Reaction Tatara',$2,30004759,35836,'reaction','t2','none'),
		($1,'Manufacturing Raitaru',$3,30000142,35825,'manufacturing','t2','t2')`, user.ID, reactionFacID, manufacturingFacID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 731, ActivityID: 11, BlueprintTypeID: 9311, ProductTypeID: 9312, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: reactionFacID},
		{JobID: 732, ActivityID: 9, BlueprintTypeID: 9311, ProductTypeID: 9312, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: reactionFacID},
		{JobID: 733, ActivityID: 11, BlueprintTypeID: 9311, ProductTypeID: 9312, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: manufacturingFacID},
		{JobID: 734, ActivityID: 1, BlueprintTypeID: 9301, ProductTypeID: 9302, Runs: 1, SuccessfulRuns: 1,
			Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100, FacilityID: manufacturingFacID},
	})
	app.refreshProfitLedger(ctx, ch, now)

	reactionBonus := industryfac.MaterialBonusPct(35836, reactionplan.RigT2, reactionplan.Low)
	reactionQty := jobMaterialQty(50, 1, 0, reactionBonus)
	if reactionBonus <= 0 {
		t.Fatalf("unexpected reaction bonus %v", reactionBonus)
	}
	// Both reaction activity IDs match the refinery assumption; the
	// manufacturing-only facility supplies no reaction bonus.
	assertProfitAuditJob(t, app, fixtureCharA, 731, 50, reactionBonus, "saved_structure", reactionQty)
	assertProfitAuditJob(t, app, fixtureCharA, 732, 50, reactionBonus, "saved_structure", reactionQty)
	assertProfitAuditJob(t, app, fixtureCharA, 733, 50, 0, "none_assumed", 50)
	assertProfitAuditJob(t, app, fixtureCharA, 734, 34, 3.376, "saved_structure", 97)

	// Both reaction activity IDs (9 and 11) belong in the blueprint summary
	// and job listing for the reaction formula.
	summary, err := q.ListIndustrySummary(ctx, db.ListIndustrySummaryParams{PoolKind: poolAcct, PoolIds: []int64{user.ID}, RowCap: 10})
	if err != nil {
		t.Fatal(err)
	}
	var reactionSummary *db.ListIndustrySummaryRow
	for i := range summary {
		if summary[i].BlueprintTypeID == 9311 {
			reactionSummary = &summary[i]
		}
	}
	if reactionSummary == nil || reactionSummary.Jobs != 3 || reactionSummary.Runs != 3 || reactionSummary.Units != 3 {
		t.Fatalf("reaction summary = %+v, want jobs/runs/units 3", reactionSummary)
	}
	listed, err := q.ListPoolJobsForBlueprint(ctx, db.ListPoolJobsForBlueprintParams{
		PoolKind: poolAcct, PoolID: user.ID, OwnerKind: ownerChar, OwnerIds: []int64{fixtureCharA}, BlueprintTypeID: 9311,
	})
	if err != nil {
		t.Fatal(err)
	}
	listedIDs := map[int64]bool{}
	for _, job := range listed {
		listedIDs[job.JobID] = true
	}
	if len(listed) != 3 || !listedIDs[731] || !listedIDs[732] || !listedIDs[733] {
		t.Fatalf("reaction blueprint jobs = %+v, want 731, 732 and 733 (activities 11 and 9)", listed)
	}

	postOverride := func(facID int64, raw string) {
		t.Helper()
		form := url.Values{"facility_id": {fmt.Sprintf("%d", facID)}, "bonus": {raw}}
		if code, body := postForm(t, app, cookie, "/profit/facility", form); code != http.StatusSeeOther {
			t.Fatalf("POST /profit/facility %d bonus=%q: status %d %s", facID, raw, code, body)
		}
	}
	postOverride(reactionFacID, "5")
	assertProfitAuditJob(t, app, fixtureCharA, 731, 50, 5, "user_declared", 48)
	assertProfitAuditJob(t, app, fixtureCharA, 732, 50, 5, "user_declared", 48)
	postOverride(reactionFacID, "")
	assertProfitAuditJob(t, app, fixtureCharA, 731, 50, reactionBonus, "saved_structure", reactionQty)
	assertProfitAuditJob(t, app, fixtureCharA, 732, 50, reactionBonus, "saved_structure", reactionQty)
}

func TestProfitLandingRejectsRecipeIdentityMismatches(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Identity Pilot")
	seedProfitAuditSDE(t, app)
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	job := func(id, activity, bp, product int64) esi.IndustryJob {
		return esi.IndustryJob{JobID: id, ActivityID: activity, BlueprintTypeID: bp, ProductTypeID: product,
			Runs: 1, SuccessfulRuns: 1, Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100}
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		job(741, 9, 9311, 9312),  // valid reaction formula (SDE activity)
		job(742, 11, 9311, 9312), // valid reaction formula (ESI/My Jobs activity)
		job(743, 1, 9301, 9302),  // valid manufacturing recipe
		job(744, 9, 9301, 9302),  // reaction activity on manufacturing blueprint
		job(745, 11, 9301, 9302), // reaction activity on manufacturing blueprint
		job(746, 1, 9311, 9312),  // manufacturing activity on reaction formula
		job(747, 1, 9301, 9312),  // manufacturing product mismatch
		job(748, 9, 9311, 9302),  // reaction product mismatch
		job(749, 3, 9301, 9302),  // TE research is not a production activity
		job(750, 5, 9301, 9302),  // copying is not a production activity
		job(751, 8, 9301, 9303),  // valid invention source -> target blueprint
		job(752, 8, 9301, 9302),  // no SDE invention formula for this pair
		job(753, 1, 9999, 9999),  // no SDE blueprint row (pgx.ErrNoRows -> skip)
		job(754, 9, 9998, 9998),  // no SDE reaction formula row (pgx.ErrNoRows -> skip)
	})
	app.refreshProfitLedger(ctx, ch, now)

	rows, err := app.pool.Query(ctx, `SELECT job_id FROM ledger_jobs WHERE owner_kind='char' AND owner_id=$1 ORDER BY job_id`, fixtureCharA)
	if err != nil {
		t.Fatal(err)
	}
	var landed []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		landed = append(landed, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []int64{741, 742, 743, 751}
	if len(landed) != len(want) {
		t.Fatalf("landed jobs = %v, want %v", landed, want)
	}
	for i := range want {
		if landed[i] != want[i] {
			t.Fatalf("landed jobs = %v, want %v", landed, want)
		}
	}

	summary, err := q.ListIndustrySummary(ctx, db.ListIndustrySummaryParams{PoolKind: poolAcct, PoolIds: []int64{user.ID}, RowCap: 10})
	if err != nil || len(summary) != 2 {
		t.Fatalf("summary = %+v (%v), want manufacturing and reaction rows", summary, err)
	}
	for _, row := range summary {
		switch row.BlueprintTypeID {
		case 9311:
			if row.Jobs != 2 || row.Runs != 2 || row.Units != 2 {
				t.Fatalf("reaction summary = %+v, want both activity 9 and 11 jobs", row)
			}
		case 9301:
			if row.Jobs != 1 || row.Runs != 1 || row.Units != 1 {
				t.Fatalf("manufacturing summary = %+v, want only the manufacturing job", row)
			}
		default:
			t.Fatalf("unexpected summary blueprint %d", row.BlueprintTypeID)
		}
	}
}

func TestProfitLandingSkipsHistoricalJobsBeforeRecipeLookupAndRetriesDBErrors(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Retry Pilot")
	seedProfitAuditSDE(t, app)
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	job := func(id int64) esi.IndustryJob {
		return esi.IndustryJob{JobID: id, ActivityID: 1, BlueprintTypeID: 9301, ProductTypeID: 9302,
			Runs: 1, SuccessfulRuns: 1, Status: "delivered", StartDate: at(40), EndDate: at(30), CompletedDate: at(30), Cost: 100}
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{job(761)})
	app.refreshProfitLedger(ctx, ch, now)
	assertProfitAuditJob(t, app, fixtureCharA, 761, 34, 0, "none_assumed", 100)

	if _, err := app.pool.Exec(ctx, `ALTER TABLE sde_blueprints RENAME TO sde_blueprints_retry_offline`); err != nil {
		t.Fatal(err)
	}
	renamed := true
	defer func() {
		if renamed {
			_, _ = app.pool.Exec(context.Background(), `ALTER TABLE sde_blueprints_retry_offline RENAME TO sde_blueprints`)
		}
	}()
	snap, err := q.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: fixtureCharA, Kind: esi.SnapIndustryJobs})
	if err != nil {
		t.Fatal(err)
	}
	// The already-landed job 761 must be skipped by seen before any recipe
	// lookup, so unavailable SDE tables do not fail or rewrite it.
	types, earliest, err := app.landDeliveredJobs(ctx, ledgerSource{kind: ownerChar, ownerID: fixtureCharA, userID: user.ID, jobs: &snap}, now)
	if err != nil || len(types) != 0 || !earliest.IsZero() {
		t.Fatalf("historical refresh = types %v earliest %v err %v; want skipped without recipe lookup", types, earliest, err)
	}
	assertProfitAuditJob(t, app, fixtureCharA, 761, 34, 0, "none_assumed", 100)

	// An unseen job must propagate a real DB lookup error so the pass retries
	// instead of silently skipping the job.
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{job(761), job(762)})
	snap, err = q.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: fixtureCharA, Kind: esi.SnapIndustryJobs})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.landDeliveredJobs(ctx, ledgerSource{kind: ownerChar, ownerID: fixtureCharA, userID: user.ID, jobs: &snap}, now); err == nil {
		t.Fatal("landDeliveredJobs swallowed a recipe lookup database error")
	}
	var count int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM ledger_jobs WHERE owner_kind='char' AND owner_id=$1 AND job_id=762`, fixtureCharA).Scan(&count); err != nil || count != 0 {
		t.Fatalf("job landed despite recipe lookup error: %d %v", count, err)
	}

	if _, err := app.pool.Exec(ctx, `ALTER TABLE sde_blueprints_retry_offline RENAME TO sde_blueprints`); err != nil {
		t.Fatal(err)
	}
	renamed = false
	types, earliest, err = app.landDeliveredJobs(ctx, ledgerSource{kind: ownerChar, ownerID: fixtureCharA, userID: user.ID, jobs: &snap}, now)
	if err != nil || len(types) == 0 || earliest.IsZero() {
		t.Fatalf("retry did not land job 762: types %v earliest %v err %v", types, earliest, err)
	}
	assertProfitAuditJob(t, app, fixtureCharA, 762, 34, 0, "none_assumed", 100)
}
