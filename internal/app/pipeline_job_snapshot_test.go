package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const pipelineJobTestStation = int64(60003760)

const pipelineJobTestSDE = `
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (46212,'Hypersynaptic Fibers Reaction Formula',1888,1),
 (16682,'Hypersynaptic Fibers',429,1),
 (4313,'Oxygen Fuel Block Blueprint',1137,1),
 (4312,'Oxygen Fuel Block',1136,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
 (46212,16682,750,10800,true),
 (4313,4312,40,900,false)
 ON CONFLICT (blueprint_type_id) DO UPDATE SET
 product_type_id=EXCLUDED.product_type_id,product_quantity=EXCLUDED.product_quantity,
 is_reaction=EXCLUDED.is_reaction;
INSERT INTO sde_stations(station_id,name,system_id) VALUES
 (60003760,'Jita IV - Moon 4 - Caldari Navy Assembly Plant',30000142)
 ON CONFLICT DO NOTHING;
`

func seedPipelineJobSDE(t *testing.T, app *Application) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), pipelineJobTestSDE); err != nil {
		t.Fatalf("seed job SDE: %v", err)
	}
}

func seedPersonalJobsAt(t *testing.T, q *db.Queries, characterID int64, jobs esi.IndustryJobs, fetchedAt string) {
	t.Helper()
	raw, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertSnapshot(context.Background(), db.UpsertSnapshotParams{
		CharacterID: characterID, Kind: esi.SnapIndustryJobs, Payload: string(raw),
		FetchedAt: mustTime(fetchedAt), CachedUntil: mustNullTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
}

func seedVerifiedCorpJobsAt(t *testing.T, q *db.Queries, characterID, corpID int64, jobs esi.IndustryJobs, fetchedAt string) {
	t.Helper()
	ctx := context.Background()
	mapping, err := q.GetCharacterCorporation(ctx, characterID)
	if err != nil || mapping.CorporationID != corpID {
		t.Fatalf("corporation mapping: %v", err)
	}
	raw, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: characterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: esi.SnapCorpIndustryJobs,
		Payload: string(raw), FetchedAt: mustTime(fetchedAt), CachedUntil: mustNullTime("2999-01-01T00:00:00Z"),
	})
	if err != nil || n != 1 {
		t.Fatalf("seed verified jobs: %d %v", n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: characterID, CorporationID: corpID, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpIndustryJobs, Allowed: true, CheckedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func seedVerifiedCorpAssets(t *testing.T, q *db.Queries, characterID, corpID int64, items []esi.Asset) {
	t.Helper()
	ctx := context.Background()
	mapping, err := q.GetCharacterCorporation(ctx, characterID)
	if err != nil || mapping.CorporationID != corpID {
		t.Fatalf("corporation mapping: %v", err)
	}
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: characterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: esi.SnapCorpAssets,
		Payload: string(raw), FetchedAt: now, CachedUntil: mustNullTime("2999-01-01T00:00:00Z"),
	})
	if err != nil || n != 1 {
		t.Fatalf("seed verified assets: %d %v", n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: characterID, CorporationID: corpID, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpAssets, Allowed: true, CheckedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func pipelineJobTestSetup(t *testing.T) (*Application, *countingTransport, *db.Queries, int64, db.Character) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPipelineJobSDE(t, app)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-industry.read_character_jobs.v1 esi-industry.read_corporation_jobs.v1 esi-assets.read_assets.v1 esi-assets.read_corporation_assets.v1",
		ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	return app, transport, q, user.ID, ch
}

func pipelineTestJob(id, installer, blueprint, product, activity, runs int64, status string, output int64) esi.IndustryJob {
	return esi.IndustryJob{
		JobID: id, InstallerID: installer, ActivityID: activity,
		BlueprintTypeID: blueprint, ProductTypeID: product, Runs: runs, Status: status,
		FacilityID: pipelineJobTestStation, OutputLocationID: output,
		EndDate: "2026-12-21T12:00:00Z",
	}
}

func TestPipelineJobInstallersResolveStoredSDEAndEmptyFeedStamp(t *testing.T) {
	app, transport, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		pipelineTestJob(1, ch.CharacterID, 46212, 0, 9, 1, "active", pipelineJobTestStation),
		pipelineTestJob(2, ch.CharacterID, 46212, 16682, 11, 2, "paused", pipelineJobTestStation),
		pipelineTestJob(3, ch.CharacterID, 46212, 16682, 9, 1, "delivered", pipelineJobTestStation),
		pipelineTestJob(4, ch.CharacterID, 4313, 4312, 1, 2, "active", pipelineJobTestStation),
	})
	installers, ok, err := app.PipelineJobInstallers(ctx, userID, false, ch.CharacterID)
	if err != nil || !ok || len(installers) != 1 || len(installers[0].Jobs) != 3 {
		t.Fatalf("personal installers %+v ok=%v err=%v", installers, ok, err)
	}
	got := installers[0]
	wantAt, _ := time.Parse(time.RFC3339, "2026-01-01T00:00:00Z")
	if got.ID != ch.CharacterID || got.Name != "Director" || !got.FetchedAt.Equal(wantAt) || got.Notice != "" {
		t.Fatalf("personal installer metadata %+v", got)
	}
	byID := map[int64]int64{}
	for _, job := range got.Jobs {
		byID[job.ID] = job.Quantity
	}
	if byID[1] != 750 || byID[2] != 1500 || byID[4] != 80 {
		t.Fatalf("resolved quantities %+v", got.Jobs)
	}
	if got.Jobs[0].ProductID != 16682 || got.Jobs[0].ProductName != "Hypersynaptic Fibers" ||
		got.Jobs[0].FacilityName != "Jita IV - Moon 4 - Caldari Navy Assembly Plant" ||
		got.Jobs[0].OutputName != "Jita IV - Moon 4 - Caldari Navy Assembly Plant" ||
		got.Jobs[0].OutputID != pipelineJobTestStation || got.Jobs[0].Runs != 1 ||
		!got.Jobs[0].EndDate.Equal(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("resolved job fields %+v", got.Jobs[0])
	}
	if got.Jobs[1].Status != "paused" || got.Jobs[1].Quantity != 1500 {
		t.Fatalf("paused job option %+v", got.Jobs[1])
	}

	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(10, fixtureMember, 46212, 0, 11, 1, "active", pipelineJobTestStation),
		pipelineTestJob(11, fixtureMember, 46212, 16682, 9, 1, "delivered", pipelineJobTestStation),
		pipelineTestJob(12, ch.CharacterID, 46212, 16682, 9, 1, "ready", pipelineJobTestStation),
	})
	corpInstallers, at, notice, ready, err := app.PipelineJobFeed(ctx, userID, true, fixtureCorpA)
	if err != nil || !ready || notice != "" || at.IsZero() || len(corpInstallers) != 2 {
		t.Fatalf("corp feed %+v at=%v notice=%q ready=%v err=%v", corpInstallers, at, notice, ready, err)
	}
	externalID := int64(0)
	for _, installer := range corpInstallers {
		if installer.ID == fixtureMember {
			externalID = installer.ID
			if installer.Name != "Pilot #93300001" || len(installer.Jobs) != 1 || installer.Jobs[0].Quantity != 750 ||
				!installer.FetchedAt.Equal(at) {
				t.Fatalf("external installer %+v", installer)
			}
		}
	}
	if externalID == 0 {
		t.Fatalf("external installer absent: %+v", corpInstallers)
	}

	// A verified empty feed still exposes its timestamp through the explicit
	// feed method instead of disappearing with the installer list.
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{})
	emptyInstallers, emptyAt, _, emptyReady, err := app.PipelineJobFeed(ctx, userID, true, fixtureCorpA)
	if err != nil || !emptyReady || emptyAt.IsZero() || len(emptyInstallers) != 0 {
		t.Fatalf("empty corp feed %+v at=%v ready=%v err=%v", emptyInstallers, emptyAt, emptyReady, err)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("job feed made %d outbound calls", transport.calls.Load())
	}
}

func TestPipelineSelectedJobsRulesInclusionsAndExclusions(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	job203 := pipelineTestJob(203, fixtureMember, 46212, 16682, 9, 1, "active", 60003761)
	job203.FacilityID = 60003762
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		pipelineTestJob(101, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	})
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(201, fixtureMember, 46212, 16682, 11, 2, "active", pipelineJobTestStation),
		pipelineTestJob(202, fixtureMember, 4313, 4312, 1, 1, "active", pipelineJobTestStation),
		job203,
		pipelineTestJob(204, 93300002, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2),($1,'corporation',$3,$4)`, userID, ch.CharacterID, fixtureCorpA, fixtureMember); err != nil {
		t.Fatal(err)
	}
	selectedIDs := func() []int64 {
		t.Helper()
		got, err := app.pipelineSelectedJobs(ctx, userID)
		if err != nil || !got.Complete {
			t.Fatalf("selected jobs complete=%v err=%v notes=%v", got.Complete, err, got.Notes)
		}
		var ids []int64
		for _, job := range got.Jobs {
			ids = append(ids, job.JobID)
		}
		return ids
	}
	if ids := selectedIDs(); len(ids) != 4 || ids[0] != 101 || ids[1] != 201 || ids[2] != 202 || ids[3] != 203 {
		t.Fatalf("installer source fallback %v", ids)
	}
	// Owner rule excludes, installer rule includes: the installer rule is
	// more specific and wins even though the owner rule is also present.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,0,0,0,false),($1,'corporation',$2,$3,0,0,true)`,
		userID, fixtureCorpA, fixtureMember); err != nil {
		t.Fatal(err)
	}
	if ids := selectedIDs(); len(ids) != 4 || ids[0] != 101 || ids[1] != 201 || ids[2] != 202 || ids[3] != 203 {
		t.Fatalf("installer rule specificity %v", ids)
	}
	// Facility rule excludes at the station; output rule includes at that
	// same facility/output and wins as the more specific rule.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,$3,$4,0,false)`, userID, fixtureCorpA, fixtureMember, pipelineJobTestStation); err != nil {
		t.Fatal(err)
	}
	if ids := selectedIDs(); len(ids) != 2 || ids[0] != 101 || ids[1] != 203 {
		t.Fatalf("facility rule specificity %v", ids)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,$3,$4,$4,true)`, userID, fixtureCorpA, fixtureMember, pipelineJobTestStation); err != nil {
		t.Fatal(err)
	}
	if ids := selectedIDs(); len(ids) != 4 || ids[0] != 101 || ids[1] != 201 || ids[2] != 202 || ids[3] != 203 {
		t.Fatalf("output rule specificity %v", ids)
	}
	// An explicit inclusion selects one-off job 204 even though its installer
	// is not in the sources and the owner rule excludes it.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,204)`, userID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	if ids := selectedIDs(); len(ids) != 5 {
		t.Fatalf("one-off inclusion %v", ids)
	}
	found204 := false
	for _, id := range selectedIDs() {
		if id == 204 {
			found204 = true
		}
	}
	if !found204 {
		t.Fatal("included one-off job 204 absent")
	}
	// Explicit exclusions still override inclusion.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,204)`, userID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	for _, id := range selectedIDs() {
		if id == 204 {
			t.Fatal("exclusion did not override inclusion")
		}
	}
}

func TestPipelineSelectedJobsNewestTerminalAndDuplicateExclusion(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	seedSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		pipelineTestJob(301, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
		pipelineTestJob(302, ch.CharacterID, 46212, 16682, 9, 2, "active", pipelineJobTestStation),
		pipelineTestJob(303, ch.CharacterID, 46212, 0, 11, 1, "active", pipelineJobTestStation),
		pipelineTestJob(304, ch.CharacterID, 46212, 16682, 9, 1, "paused", pipelineJobTestStation),
	})
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(301, ch.CharacterID, 46212, 16682, 9, 1, "delivered", pipelineJobTestStation),
		pipelineTestJob(302, ch.CharacterID, 46212, 16682, 9, 2, "active", pipelineJobTestStation),
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2),($1,'corporation',$3,$2)`, userID, ch.CharacterID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	// An exclusion attached to only one duplicate view still suppresses the
	// same ESI job ID from the other selected feed.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'corporation',$2,302)`, userID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, userID)
	if err != nil || !got.Complete {
		t.Fatalf("selected jobs complete=%v err=%v notes=%v", got.Complete, err, got.Notes)
	}
	if len(got.Jobs) != 3 {
		t.Fatalf("selected jobs %+v", got.Jobs)
	}
	byID := map[int64]pipelineSelectedJob{}
	for _, job := range got.Jobs {
		byID[job.JobID] = job
	}
	if byID[301].Status != "delivered" || !byID[301].SnapshotCorporate || byID[301].OwnerID != fixtureCorpA {
		t.Fatalf("newest terminal did not suppress older active: %+v", byID[301])
	}
	if _, exists := byID[302]; exists {
		t.Fatalf("duplicate-view exclusion did not apply: %+v", byID[302])
	}
	if byID[303].Status != "active" {
		t.Fatalf("resolved product job %+v", byID[303])
	}
	if len(got.ProductionLots) != 2 {
		t.Fatalf("production lots %+v", got.ProductionLots)
	}
	for _, lot := range got.ProductionLots {
		if (lot.JobID != 303 && lot.JobID != 304) || lot.Lot.TypeID != 16682 || lot.Lot.Quantity != 750 ||
			lot.Lot.LocationID != pipelineJobTestStation || lot.Lot.Kind != pipeline.Production ||
			lot.OwnerKind != "character" || lot.OwnerID != ch.CharacterID {
			t.Fatalf("46212 production lot %+v", lot)
		}
	}
	if len(got.unavailable) != 0 {
		t.Fatalf("paused job should be counted, unavailable %v", got.unavailable)
	}
	wantOldest, _ := time.Parse(time.RFC3339, "2026-01-01T00:00:00Z")
	if !got.Oldest.Equal(wantOldest) {
		t.Fatalf("oldest snapshot %v", got.Oldest)
	}
}

func TestPipelineJobRulesAndInclusionsRecheckAuthorization(t *testing.T) {
	app, transport, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foreign := seedCharacter(t, q, other.ID, fixtureCharB, "Foreign")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-industry.read_character_jobs.v1", foreign.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, foreign.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		pipelineTestJob(601, foreign.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'character',$2,0,0,0,true)`, userID, foreign.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
		VALUES($1,'character',$2,601)`, userID, foreign.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, userID)
	if err != nil || got.Complete || len(got.Jobs) != 0 || len(got.ProductionLots) != 0 || len(got.Notes) == 0 {
		t.Fatalf("foreign rule/inclusion bypassed authorization: %+v err=%v", got, err)
	}
	if _, err := app.pool.Exec(ctx, `DELETE FROM pipeline_job_rules WHERE user_id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `DELETE FROM pipeline_job_inclusions WHERE user_id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(602, fixtureMember, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
		VALUES($1,'corporation',$2,0,0,0,true)`, userID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	got, err = app.pipelineSelectedJobs(ctx, userID)
	if err != nil || !got.Complete || len(got.Jobs) != 1 || got.Jobs[0].JobID != 602 {
		t.Fatalf("authorized rule source %+v err=%v", got, err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	got, err = app.pipelineSelectedJobs(ctx, userID)
	if err != nil || got.Complete || len(got.Jobs) != 0 || len(got.ProductionLots) != 0 {
		t.Fatalf("revoked role did not hide ruled source: %+v err=%v", got, err)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("job readers made %d outbound calls", transport.calls.Load())
	}
}

func TestPipelineSelectedJobsEqualTimesPreferTerminalAndPaused(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	at := "2026-02-01T00:00:00Z"
	seedPersonalJobsAt(t, q, ch.CharacterID, esi.IndustryJobs{
		pipelineTestJob(701, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
		pipelineTestJob(702, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
		pipelineTestJob(703, ch.CharacterID, 46212, 16682, 9, 1, "ready", pipelineJobTestStation),
	}, at)
	seedVerifiedCorpJobsAt(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(701, ch.CharacterID, 46212, 16682, 9, 1, "delivered", pipelineJobTestStation),
		pipelineTestJob(702, ch.CharacterID, 46212, 16682, 9, 1, "paused", pipelineJobTestStation),
		pipelineTestJob(703, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	}, at)
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2),($1,'corporation',$3,$2)`, userID, ch.CharacterID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, userID)
	if err != nil || !got.Complete || len(got.Jobs) != 3 {
		t.Fatalf("equal-time jobs complete=%v err=%v jobs=%+v", got.Complete, err, got.Jobs)
	}
	byID := map[int64]pipelineSelectedJob{}
	for _, job := range got.Jobs {
		byID[job.JobID] = job
	}
	if byID[701].Status != "delivered" {
		t.Fatalf("equal-time terminal did not win: %+v", byID[701])
	}
	if byID[702].Status != "paused" {
		t.Fatalf("equal-time paused did not win: %+v", byID[702])
	}
	if byID[703].Status != "ready" {
		t.Fatalf("equal-time ready did not beat active: %+v", byID[703])
	}
	if len(got.ProductionLots) != 2 || got.ProductionLots[0].JobID != 702 ||
		got.ProductionLots[1].JobID != 703 {
		t.Fatalf("equal-time terminal/paused/ready lots = %+v", got.ProductionLots)
	}
}

func TestPipelineSelectedJobsUnselectedTerminalEvidenceSuppressesStaleActive(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	seedPersonalJobsAt(t, q, ch.CharacterID, esi.IndustryJobs{
		pipelineTestJob(711, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	}, "2026-01-02T00:00:00Z")
	seedVerifiedCorpJobsAt(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(711, ch.CharacterID, 46212, 16682, 9, 1, "delivered", pipelineJobTestStation),
		pipelineTestJob(712, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	}, "2026-01-03T00:00:00Z")
	// Only the personal feed is selected. The corporation feed is authorized
	// evidence, not a selected positive source.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, userID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, userID)
	if err != nil || !got.Complete || len(got.Jobs) != 1 {
		t.Fatalf("unselected terminal evidence complete=%v err=%v jobs=%+v", got.Complete, err, got.Jobs)
	}
	if got.Jobs[0].JobID != 711 || got.Jobs[0].Status != "delivered" || len(got.ProductionLots) != 0 {
		t.Fatalf("stale active not suppressed by unselected terminal: %+v", got)
	}
	if got.Jobs[0].Corporate {
		t.Fatalf("unselected corporation feed marked as selected: %+v", got.Jobs[0])
	}
}

func TestPipelineSelectedJobsRejectDuplicateFeedIDsAndWrongPersonalInstaller(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	seedPersonalJobsAt(t, q, ch.CharacterID, esi.IndustryJobs{
		pipelineTestJob(801, ch.CharacterID, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
		pipelineTestJob(801, ch.CharacterID, 46212, 16682, 9, 1, "delivered", pipelineJobTestStation),
	}, "2026-01-01T00:00:00Z")
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, userID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pipelineSelectedJobs(ctx, userID); err == nil {
		t.Fatal("duplicate personal same-feed job IDs accepted")
	}
	if _, _, err := app.PipelineJobInstallers(ctx, userID, false, ch.CharacterID); err == nil {
		t.Fatal("installer API accepted duplicate personal same-feed job IDs")
	}

	seedPersonalJobsAt(t, q, ch.CharacterID, esi.IndustryJobs{
		pipelineTestJob(802, fixtureMember, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
	}, "2026-01-01T00:00:00Z")
	if _, err := app.pipelineSelectedJobs(ctx, userID); err == nil {
		t.Fatal("wrong personal installer accepted")
	}
	if _, _, err := app.PipelineJobInstallers(ctx, userID, false, ch.CharacterID); err == nil {
		t.Fatal("installer API accepted wrong personal installer")
	}

	seedPersonalJobsAt(t, q, ch.CharacterID, esi.IndustryJobs{}, "2026-01-01T00:00:00Z")
	if _, err := app.pool.Exec(ctx, `DELETE FROM pipeline_job_sources WHERE user_id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,$3)`, userID, fixtureCorpA, fixtureMember); err != nil {
		t.Fatal(err)
	}
	seedVerifiedCorpJobsAt(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		pipelineTestJob(803, fixtureMember, 46212, 16682, 9, 1, "active", pipelineJobTestStation),
		pipelineTestJob(803, fixtureMember, 46212, 16682, 9, 1, "ready", pipelineJobTestStation),
	}, "2026-01-01T00:00:00Z")
	if _, err := app.pipelineSelectedJobs(ctx, userID); err == nil {
		t.Fatal("duplicate corporation same-feed job IDs accepted")
	}
	if _, _, err := app.PipelineJobInstallers(ctx, userID, true, fixtureCorpA); err == nil {
		t.Fatal("installer API accepted duplicate corporation same-feed job IDs")
	}
}

func TestPipelineProductionLotsDoNotGuessSitesFromNumericIDs(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	const (
		verifiedStructure = int64(1049588189998)
		highUnknown       = int64(1049588189999)
		unverifiedStation = int64(60003799)
		corpLocation      = int64(60003761)
	)
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_stations(station_id,name,system_id)
		VALUES($1,'Corp Facility Station',30000142) ON CONFLICT DO NOTHING`, corpLocation); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO structure_names(structure_id,name,state)
		VALUES($1,'Verified Citadel',$2) ON CONFLICT (structure_id)
		DO UPDATE SET name=EXCLUDED.name,state=EXCLUDED.state`, verifiedStructure, esi.StructureResolved); err != nil {
		t.Fatal(err)
	}
	jobHigh := pipelineTestJob(901, fixtureMember, 46212, 16682, 9, 1, "active", highUnknown)
	jobHigh.FacilityID = 0
	jobStation := pipelineTestJob(902, fixtureMember, 46212, 16682, 9, 1, "active", unverifiedStation)
	jobStation.FacilityID = 0
	jobStructure := pipelineTestJob(903, fixtureMember, 46212, 16682, 9, 1, "active", verifiedStructure)
	jobStructure.FacilityID = 0
	jobCorpLocation := pipelineTestJob(904, fixtureMember, 46212, 16682, 9, 1, "active", highUnknown)
	jobCorpLocation.FacilityID = 0
	jobCorpLocation.LocationID = corpLocation
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		jobHigh, jobStation, jobStructure, jobCorpLocation,
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,$3)`, userID, fixtureCorpA, fixtureMember); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, userID)
	if err != nil || !got.Complete || len(got.ProductionLots) != 4 {
		t.Fatalf("site metadata lots complete=%v err=%v notes=%v lots=%+v", got.Complete, err, got.Notes, got.ProductionLots)
	}
	byJob := map[int64]pipeline.ProductionLot{}
	for _, lot := range got.ProductionLots {
		if lot.Lot.LocationID <= 0 {
			t.Fatalf("non-positive lot location %+v", lot)
		}
		byJob[lot.JobID] = lot
	}
	if byJob[901].Lot.LocationID == highUnknown || byJob[901].Lot.LocationID == pipelineJobTestStation {
		t.Fatalf("high unknown output ID was guessed as a site: %+v", byJob[901])
	}
	if byJob[902].Lot.LocationID == unverifiedStation {
		t.Fatalf("numeric station range was guessed as a site: %+v", byJob[902])
	}
	if byJob[903].Lot.LocationID != verifiedStructure {
		t.Fatalf("verified structure metadata not used: %+v", byJob[903])
	}
	if byJob[904].Lot.LocationID != corpLocation {
		t.Fatalf("corporation location_id was not preferred: %+v", byJob[904])
	}
	warnings := 0
	for _, note := range got.Notes {
		if strings.Contains(note, "output location is unresolved") {
			warnings++
		}
	}
	if warnings != 2 {
		t.Fatalf("unresolved warnings = %d, notes=%v", warnings, got.Notes)
	}
}

func TestPipelineProductionLotsResolveOfficeFacilityAndUnknownSites(t *testing.T) {
	app, _, q, userID, ch := pipelineJobTestSetup(t)
	ctx := context.Background()
	const officeID, containerID, unresolvedOfficeID, unknownID = int64(1049588189963), int64(1049588189964), int64(1049588189965), int64(888)
	seedVerifiedCorpAssets(t, q, ch.CharacterID, fixtureCorpA, []esi.Asset{
		{ItemID: officeID, TypeID: 27, LocationID: pipelineJobTestStation, LocationType: "station", LocationFlag: "OfficeFolder"},
		{ItemID: containerID, TypeID: 120, LocationID: pipelineJobTestStation, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: unresolvedOfficeID, TypeID: 27, LocationID: 777, LocationType: "item", LocationFlag: "OfficeFolder"},
	})
	job401 := pipelineTestJob(401, fixtureMember, 46212, 16682, 9, 2, "active", officeID)
	job401.FacilityID = 0
	job402 := pipelineTestJob(402, fixtureMember, 46212, 16682, 9, 1, "active", containerID)
	job402.FacilityID = 0
	job403 := pipelineTestJob(403, fixtureMember, 46212, 16682, 9, 1, "active", unresolvedOfficeID)
	job403.FacilityID = 0
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		job401,
		job402,
		job403,
		pipelineTestJob(404, fixtureMember, 46212, 16682, 9, 1, "active", unknownID),
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,$3)`, userID, fixtureCorpA, fixtureMember); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedJobs(ctx, userID)
	if err != nil || !got.Complete || len(got.ProductionLots) != 4 {
		t.Fatalf("resolved production lots complete=%v err=%v notes=%v lots=%+v", got.Complete, err, got.Notes, got.ProductionLots)
	}
	byJob := map[int64]pipeline.ProductionLot{}
	for _, lot := range got.ProductionLots {
		if lot.Lot.LocationID <= 0 {
			t.Fatalf("non-positive lot location %+v", lot)
		}
		byJob[lot.JobID] = lot
	}
	if byJob[401].Lot.LocationID != pipelineJobTestStation || byJob[401].Lot.Quantity != 1500 {
		t.Fatalf("office output not resolved to station: %+v", byJob[401])
	}
	if byJob[402].Lot.LocationID != pipelineJobTestStation {
		t.Fatalf("container output not resolved to station: %+v", byJob[402])
	}
	if byJob[403].Lot.LocationID == unresolvedOfficeID || byJob[403].Lot.LocationID == pipelineJobTestStation || byJob[403].Lot.LocationID == 777 {
		t.Fatalf("unresolved office borrowed as site: %+v", byJob[403])
	}
	if byJob[404].Lot.LocationID != pipelineJobTestStation {
		t.Fatalf("facility fallback not used: %+v", byJob[404])
	}
	foundWarning := false
	for _, note := range got.Notes {
		if strings.Contains(note, "job 403 output location is unresolved") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatalf("missing unresolved output warning: %v", got.Notes)
	}
	if byJob[401].OwnerKind != "corporation" || byJob[401].OwnerID != fixtureCorpA {
		t.Fatalf("owner metadata %+v", byJob[401])
	}
}
