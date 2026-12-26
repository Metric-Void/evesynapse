package app

// Step 11 security and regression integration coverage.
//
// These tests use only disposable embedded PostgreSQL databases and mock ESI
// transports/fixtures. They exercise the real router and stored snapshots;
// sync tests count mock ESI requests explicitly, and every pipeline read/save
// below must add zero outbound HTTP requests.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const (
	step11StationA  = int64(60003760)
	step11StationB  = int64(60003761)
	step11ProductID = int64(601) // Widget from seedPipelineSupplySDE
	step11RecipeID  = int64(501) // 5 Widgets per run, 100 Tritanium per run
	step11RawTypeID = int64(1230)
	step11TritID    = int64(34)
)

func step11SeedSDE(t *testing.T, app *Application) {
	t.Helper()
	seedPipelineSupplySDE(t, app)
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,group_id,market_group_id,published) VALUES
		 (27,'Office',0,0,1) ON CONFLICT (type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (501,34,100) ON CONFLICT (blueprint_type_id,material_type_id)
		 DO UPDATE SET quantity=EXCLUDED.quantity`,
		`INSERT INTO sde_stations(station_id,name,system_id) VALUES
		 (60003761,'Jita IV - Moon 5 - Caldari Navy Assembly Plant',30000142)
		 ON CONFLICT (station_id) DO NOTHING`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatalf("seed Step 11 SDE: %v", err)
		}
	}
}

func step11JSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func step11CreateJob(t *testing.T, app *Application, userID int64, name, mode string, runs int64) int64 {
	t.Helper()
	ctx := context.Background()
	s := pipeline.Store{Pool: app.pool}
	rev, _, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.CreateValidated(ctx, userID, rev, pipeline.Definition{
		Name: name, Mode: mode,
		Targets: []pipeline.Target{{
			ProductID: step11ProductID, RecipeKind: "blueprint", RecipeID: step11RecipeID,
			RunsPerLine: runs, Lines: 1,
		}},
	})
	if err != nil {
		t.Fatalf("create Step 11 job %q: %v", name, err)
	}
	return id
}

func step11ProjectQueue(t *testing.T, app *Application, userID int64) ([]pipeline.SupplyLot, []string, []pipeline.Job, []pipeline.JobProjection) {
	t.Helper()
	ctx := context.Background()
	lots, notes, err := app.PipelineQueueSupply(ctx, userID)
	if err != nil {
		t.Fatalf("PipelineQueueSupply: %v", err)
	}
	s := pipeline.Store{Pool: app.pool}
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	projections, err := s.ProjectQueue(ctx, tx, userID, jobs, lots)
	if err != nil {
		t.Fatalf("ProjectQueue: %v", err)
	}
	if len(projections) != len(jobs) {
		t.Fatalf("projections=%d jobs=%d", len(projections), len(jobs))
	}
	return lots, notes, jobs, projections
}

func step11ProjectionFor(t *testing.T, projections []pipeline.JobProjection, jobID int64) pipeline.JobProjection {
	t.Helper()
	for _, p := range projections {
		if p.JobID == jobID {
			return p
		}
	}
	t.Fatalf("projection for job %d missing", jobID)
	return pipeline.JobProjection{}
}

func step11StepFor(t *testing.T, p pipeline.JobProjection, productID int64) pipeline.StepProjection {
	t.Helper()
	for _, key := range p.StepOrder {
		if step, ok := p.Steps[key]; ok && step.ProductID == productID {
			return step
		}
	}
	t.Fatalf("step for product %d missing from job %d: %+v", productID, p.JobID, p.StepOrder)
	return pipeline.StepProjection{}
}

func step11BoughtFor(t *testing.T, p pipeline.JobProjection, typeID int64) pipeline.BoughtQuantities {
	t.Helper()
	for _, item := range p.Bought {
		if item.TypeID == typeID {
			return item
		}
	}
	t.Fatalf("bought row %d missing from job %d: %+v", typeID, p.JobID, p.Bought)
	return pipeline.BoughtQuantities{}
}

func step11LotCount(lots []pipeline.SupplyLot, typeID int64, kind pipeline.SupplyKind) (count, quantity int64) {
	for _, lot := range lots {
		if lot.TypeID == typeID && lot.Kind == kind {
			count++
			quantity += lot.Quantity
		}
	}
	return count, quantity
}

func step11Balance(balances []pipeline.QueuePoolBalance, typeID, locationID int64, kind pipeline.SupplyKind) pipeline.QueuePoolBalance {
	for _, balance := range balances {
		if balance.TypeID == typeID && balance.LocationID == locationID && balance.Kind == kind {
			return balance
		}
	}
	return pipeline.QueuePoolBalance{}
}

func step11SelectAssetCell(t *testing.T, app *Application, cookie *http.Cookie, kind string, ownerID int64, cell string) {
	t.Helper()
	form, _ := step8FormFor(t, app, cookie, kind, ownerID, "assets")
	step8Post(t, app, cookie, form.values(cell), http.StatusSeeOther)
}

func step11SelectJob(t *testing.T, app *Application, cookie *http.Cookie, kind string, ownerID int64, jobKey string) {
	t.Helper()
	form, _ := step8FormFor(t, app, cookie, kind, ownerID, "jobs")
	step8Post(t, app, cookie, form.values(jobKey), http.StatusSeeOther)
}

// TestPipelineStep11VerifiedMockESISyncAndNoDoubledStock drives a verified
// corporation asset + job sync through a mock ESI HTTP endpoint, selects the
// synced source through the real hangar forms, and proves the queue projection
// counts the unfinished job once; after a newer verified sync marks the job
// delivered and adds its output to assets, incoming disappears and the output
// is not also counted as physical stock.
func TestPipelineStep11VerifiedMockESISyncAndNoDoubledStock(t *testing.T) {
	ctx := context.Background()
	assetsEP, jobsEP := &provEndpoint{}, &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{assets: assetsEP, jobs: jobsEP})
	step11SeedSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "Director", provScopeAssets+" "+provScopeJobs)
	seedPipelineSupplySettings(t, app, user.ID)

	assetItems := []esi.Asset{
		{ItemID: 1, TypeID: 27, Quantity: 1, LocationID: step11StationA, LocationType: "station", LocationFlag: "OfficeFolder"},
		{ItemID: 2, TypeID: step11RawTypeID, Quantity: 250, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG1"},
	}
	activeJob := esi.IndustryJob{
		JobID: 5011, InstallerID: fixtureMember, ActivityID: 1,
		BlueprintTypeID: step11RecipeID, ProductTypeID: step11ProductID,
		Runs: 2, Status: "active", FacilityID: step11StationA, OutputLocationID: step11StationA,
		EndDate: "2027-01-02T03:04:05Z",
	}
	assetsEP.setPages(map[int]provPage{1: {body: step11JSON(t, assetItems), etag: `"a1"`}}, 1)
	jobsEP.setPages(map[int]provPage{1: {body: step11JSON(t, esi.IndustryJobs{activeJob}), etag: `"j1"`}}, 1)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("mock asset sync = %v", got)
	}
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("mock job sync = %v", got)
	}
	syncCalls := len(assetsEP.recorded()) + len(jobsEP.recorded())
	if syncCalls != 2 {
		t.Fatalf("sync made %d mock ESI requests, want 2", syncCalls)
	}

	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	step11SelectAssetCell(t, app, cookie, "corporation", fixtureCorpA, fmt.Sprintf("%d:1", step11StationA))
	step11SelectJob(t, app, cookie, "corporation", fixtureCorpA, "job:5011")
	step8WantSummary(t, app, user.ID, 770, 10, true)
	step8WantJobs(t, app, user.ID, 5011)

	// Pipeline reads must not call the mock ESI endpoints again.
	before := len(assetsEP.recorded()) + len(jobsEP.recorded())
	jobID := step11CreateJob(t, app, user.ID, "Verified sync job", pipeline.ProjectionModeStockTarget, 1)
	lots, notes, jobs, projections := step11ProjectQueue(t, app, user.ID)
	if len(notes) != 0 || len(jobs) != 1 || len(lots) != 3 {
		t.Fatalf("projected queue lots=%+v notes=%v jobs=%+v", lots, notes, jobs)
	}
	if count, qty := step11LotCount(lots, step11ProductID, pipeline.Production); count != 1 || qty != 10 {
		t.Fatalf("incoming Widget lots = count %d qty %d, want 1/10: %+v", count, qty, lots)
	}
	projection := step11ProjectionFor(t, projections, jobID)
	step := step11StepFor(t, projection, step11ProductID)
	if step.Live.Requested != 5 || step.Live.AllocatedIncoming != 5 || step.Live.AllocatedHangar != 0 ||
		step.Live.Remaining != 0 || step.Live.Runs != 0 || step.Live.LeftInPool != 5 {
		t.Fatalf("initial verified incoming step = %+v", step.Live)
	}
	if len(projection.Reservations) != 1 {
		t.Fatalf("initial verified reservations = %+v", projection.Reservations)
	}
	reservation := projection.Reservations[0]
	if reservation.SourceKind != pipeline.Production || reservation.Quantity != 5 ||
		len(reservation.SourceJobs) != 1 || reservation.SourceJobs[0].JobID != 5011 ||
		len(reservation.Evidence) != 1 || reservation.Evidence[0].JobID != 5011 ||
		reservation.Evidence[0].Status != "active" ||
		!reservation.ETA.Equal(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("initial verified reservation = %+v", reservation)
	}
	page := step3JobPage(t, app, cookie, jobID)
	if got := step10PlanRowNamed(t, page, "Widget"); got.Stock != "(0/10)" {
		t.Fatalf("initial Plan stock = %q, want (0/10)", got.Stock)
	}
	if got := len(assetsEP.recorded()) + len(jobsEP.recorded()); got != before {
		t.Fatalf("pipeline pages made %d mock ESI calls, want 0", got-before)
	}

	// A newer verified job sync reports the job delivered. Its output then
	// arrives in the newer asset snapshot: stock gets the 10 Widgets once and
	// the delivered job contributes no incoming lot.
	delivered := activeJob
	delivered.Status = "delivered"
	delivered.CompletedDate = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	jobsEP.setPages(map[int]provPage{1: {body: step11JSON(t, esi.IndustryJobs{delivered}), etag: `"j2"`}}, 1)
	provExpire(t, app, fixtureCharA, esi.SnapCorpIndustryJobs)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpIndustryJobs); got != corpFetchOK {
		t.Fatalf("delivered mock job sync = %v", got)
	}
	deliveredAssets := []esi.Asset{
		assetItems[0],
		{ItemID: 2, TypeID: step11RawTypeID, Quantity: 250, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG1"},
		{ItemID: 3, TypeID: step11ProductID, Quantity: 10, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG1"},
	}
	assetsEP.setPages(map[int]provPage{1: {body: step11JSON(t, deliveredAssets), etag: `"a2"`}}, 1)
	provExpire(t, app, fixtureCharA, esi.SnapCorpAssets)
	if got := app.fetchCorpKind(ctx, ch, fixtureCorpA, esi.SnapCorpAssets); got != corpFetchOK {
		t.Fatalf("delivered mock asset sync = %v", got)
	}

	summary, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Complete || summary.IncomingUnits != 0 || summary.StockUnits != 780 {
		t.Fatalf("delivered supply summary = %+v, want stock 780 (770+10 once) incoming 0", summary)
	}
	if len(summary.Notes) != 0 {
		t.Fatalf("delivered fresh snapshots produced notes: %+v", summary.Notes)
	}
	before = len(assetsEP.recorded()) + len(jobsEP.recorded())
	lots, notes, _, projections = step11ProjectQueue(t, app, user.ID)
	if len(notes) != 0 {
		t.Fatalf("delivered projection notes: %v", notes)
	}
	if count, qty := step11LotCount(lots, step11ProductID, pipeline.Hangar); count != 1 || qty != 10 {
		t.Fatalf("delivered Widget hangar lots = count %d qty %d, want 1/10: %+v", count, qty, lots)
	}
	if count, qty := step11LotCount(lots, step11ProductID, pipeline.Production); count != 0 || qty != 0 {
		t.Fatalf("delivered Widget incoming lots = count %d qty %d, want none", count, qty)
	}
	projection = step11ProjectionFor(t, projections, jobID)
	step = step11StepFor(t, projection, step11ProductID)
	if step.Live.Requested != 5 || step.Live.AllocatedHangar != 5 || step.Live.AllocatedIncoming != 0 ||
		step.Live.Remaining != 0 || step.Live.Runs != 0 {
		t.Fatalf("delivered Plan step = %+v", step.Live)
	}
	if len(projection.Reservations) != 1 || projection.Reservations[0].SourceKind != pipeline.Hangar ||
		projection.Reservations[0].Quantity != 5 {
		t.Fatalf("delivered reservations = %+v", projection.Reservations)
	}
	if balance := step11Balance(projection.PoolBalances, step11ProductID, step11StationA, pipeline.Hangar); balance.InitialQuantity != 10 ||
		balance.UsedByJob != 5 || balance.RemainingQuantity != 5 {
		t.Fatalf("delivered Widget hangar balance = %+v", balance)
	}
	if balance := step11Balance(projection.PoolBalances, step11ProductID, step11StationA, pipeline.Production); balance.InitialQuantity != 0 {
		t.Fatalf("delivered Widget production balance = %+v", balance)
	}
	page = step3JobPage(t, app, cookie, jobID)
	if got := step10PlanRowNamed(t, page, "Widget"); got.Stock != "(10/0)" {
		t.Fatalf("delivered Plan stock = %q, want (10/0)", got.Stock)
	}
	if got := len(assetsEP.recorded()) + len(jobsEP.recorded()); got != before {
		t.Fatalf("delivered pages made %d mock ESI calls, want 0", got-before)
	}
}

func TestPipelineFinishUsesStockDespiteNewerDeliveries(t *testing.T) {
	ctx := context.Background()
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	step11SeedSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Stock Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	now := time.Now().UTC()
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7101, TypeID: step11ProductID, Quantity: 5, LocationID: step11StationA, LocationType: "station", LocationFlag: "Hangar"},
	}, now.Add(-10*time.Minute))
	job := esi.IndustryJob{
		JobID: 7011, InstallerID: ch.CharacterID, ActivityID: 1,
		BlueprintTypeID: step11RecipeID, ProductTypeID: step11ProductID,
		Runs: 1, Status: "ready", FacilityID: step11StationA, OutputLocationID: step11StationA,
	}
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{job}, now.Add(-2*time.Minute))
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	step11SelectAssetCell(t, app, cookie, "character", ch.CharacterID, fmt.Sprintf("%d:0", step11StationA))
	step11SelectJob(t, app, cookie, "character", ch.CharacterID, "job:7011")
	job.Status = "delivered"
	job.CompletedDate = now.Add(-time.Minute).Format(time.RFC3339Nano)
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{job}, now)
	step8WantJobs(t, app, user.ID, 7011)
	step8WantSummary(t, app, user.ID, 5, 0, true)
	jobID := step11CreateJob(t, app, user.ID, "Covered", pipeline.ProjectionModeStockTarget, 1)
	revision, _ := step3State(t, app, user.ID)
	step3Send(t, app, cookie, url.Values{
		"action": {"finish_covered"}, "revision": {fmt.Sprint(revision)},
		"job_id": {fmt.Sprint(jobID)}, "view": {"plan"}, "group": {"final"},
	}, http.StatusSeeOther)
	var finished int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_line_progress
		WHERE job_id=$1 AND line_key='step' AND status='finished'`, jobID).Scan(&finished); err != nil {
		t.Fatal(err)
	}
	if finished != 1 {
		t.Fatalf("finished %d steps, want 1 covered by existing stock", finished)
	}
}

// TestPipelineStep11RevocationAndExpiredGrants checks that a token-dead
// (expired/revoked refresh token), lost scope or recorded refusal immediately
// removes selected source lots from supply and queue projections without any
// ESI request. Restoring the grant makes the next read see the stored
// snapshots again; there is no stale user-level projection cache.
func TestPipelineStep11RevocationAndExpiredGrants(t *testing.T) {
	ctx := context.Background()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	step11SeedSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Revocation Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySettings(t, app, user.ID)
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7101, TypeID: step11RawTypeID, Quantity: 250, LocationID: step11StationA, LocationType: "station", LocationFlag: "Hangar"},
	}, time.Now().UTC())
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{{
		JobID: 7011, InstallerID: ch.CharacterID, ActivityID: 1,
		BlueprintTypeID: step11RecipeID, ProductTypeID: step11ProductID,
		Runs: 2, Status: "active", FacilityID: step11StationA, OutputLocationID: step11StationA,
		EndDate: "2027-01-02T03:04:05Z",
	}}, time.Now().UTC())
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	step11SelectAssetCell(t, app, cookie, "character", ch.CharacterID, fmt.Sprintf("%d:0", step11StationA))
	step11SelectJob(t, app, cookie, "character", ch.CharacterID, "job:7011")
	step8WantSummary(t, app, user.ID, 770, 10, true)
	jobID := step11CreateJob(t, app, user.ID, "Revocation job", pipeline.ProjectionModeStockTarget, 1)

	lots, _, _, projections := step11ProjectQueue(t, app, user.ID)
	if count, qty := step11LotCount(lots, step11ProductID, pipeline.Production); count != 1 || qty != 10 {
		t.Fatalf("initial incoming lots = %d/%d lots=%+v", count, qty, lots)
	}
	step := step11StepFor(t, step11ProjectionFor(t, projections, jobID), step11ProductID)
	if step.Live.Requested != 5 || step.Live.AllocatedIncoming != 5 || step.Live.Remaining != 0 || step.Live.Runs != 0 {
		t.Fatalf("initial revocation projection step = %+v", step.Live)
	}

	// Expired/revoked OAuth grant: markCharacterTokenDead parks the character
	// as token_dead and clears its stored token pair.
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET link_state='token_dead', access_token='', refresh_token='' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 0 || got.IncomingUnits != 0 || len(got.Notes) == 0 {
		t.Fatalf("token-dead supply summary = %+v", got)
	}
	if !strings.Contains(strings.Join(got.Notes, " "), "unavailable") {
		t.Fatalf("token-dead notes missing unavailable: %v", got.Notes)
	}
	lots, notes, _, projections := step11ProjectQueue(t, app, user.ID)
	if len(lots) != 0 || len(notes) == 0 {
		t.Fatalf("token-dead queue lots=%+v notes=%v", lots, notes)
	}
	step = step11StepFor(t, step11ProjectionFor(t, projections, jobID), step11ProductID)
	if step.Live.Requested != 5 || step.Live.AllocatedIncoming != 0 || step.Live.AllocatedHangar != 0 ||
		step.Live.Remaining != 5 || step.Live.Runs != 1 || step.Live.Output != 5 {
		t.Fatalf("token-dead projection step = %+v", step.Live)
	}
	projection := step11ProjectionFor(t, projections, jobID)
	if len(projection.Reservations) != 0 || len(projection.PoolBalances) != 0 {
		t.Fatalf("token-dead projection retained supply: reservations=%+v balances=%+v",
			projection.Reservations, projection.PoolBalances)
	}
	page := step3JobPage(t, app, cookie, jobID)
	if row := step10PlanRowNamed(t, page, "Widget"); row.Stock != "(0/0)" {
		t.Fatalf("token-dead Plan stock = %q, want (0/0)", row.Stock)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("revoked reads made %d outbound ESI calls", transport.calls.Load())
	}

	// Restoring the grant re-reads the stored snapshots (no stale projection).
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET link_state='ok', access_token='fixture', refresh_token='fixture' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	step8WantSummary(t, app, user.ID, 770, 10, true)

	// Losing only the asset scope hides stock while the independently scoped
	// job feed remains readable and incomplete overall.
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-industry.read_character_jobs.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err = app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 0 || got.IncomingUnits != 10 {
		t.Fatalf("asset-scope-loss summary = %+v", got)
	}
	_, _, _, projections = step11ProjectQueue(t, app, user.ID)
	step = step11StepFor(t, step11ProjectionFor(t, projections, jobID), step11ProductID)
	if step.Live.Requested != 5 || step.Live.AllocatedHangar != 0 || step.Live.AllocatedIncoming != 5 ||
		step.Live.Remaining != 0 || step.Live.Runs != 0 {
		t.Fatalf("asset-scope-loss projection step = %+v", step.Live)
	}

	// A recorded ESI refusal for jobs hides the last good job snapshot too,
	// while the still-granted asset snapshot remains visible.
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO snapshot_fetch_state(character_id,kind,state,detail,attempted_at)
		VALUES($1,$2,$3,$4,now())
		ON CONFLICT(character_id,kind) DO UPDATE SET state=EXCLUDED.state,detail=EXCLUDED.detail,attempted_at=EXCLUDED.attempted_at`,
		ch.CharacterID, esi.SnapIndustryJobs, fetchStateError, forbiddenDetailPrefix+": scope refused"); err != nil {
		t.Fatal(err)
	}
	got, err = app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 770 || got.IncomingUnits != 0 {
		t.Fatalf("job-refusal summary = %+v", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("grant-loss fixture made %d outbound ESI calls", transport.calls.Load())
	}
}

// TestPipelineStep11ExpiredRefusalRetriesThroughMockESI exercises the expired
// grant/refusal safety valve: a settled 401 refusal skips ESI until
// refusalRecheck expires, then fetches through a mock ESI endpoint and makes
// the synced production lot visible to queue supply.
func TestPipelineStep11ExpiredRefusalRetriesThroughMockESI(t *testing.T) {
	ctx := context.Background()
	personal := &provEndpoint{}
	app, _, q := buildCorpTestApp(t, &provTransport{personalJobs: personal})
	step11SeedSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := provSeedChar(t, app, q, user.ID, fixtureCharA, fixtureCorpA, "", provScopeChar)
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	personal.setPages(map[int]provPage{1: {
		status: http.StatusUnauthorized,
		body:   `{"error":"Unauthorized - Token is not valid for any required scope: esi-industry.read_character_jobs.v1"}`,
	}}, 1)
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got == corpFetchOK {
		t.Fatal("scope refusal reported OK")
	}
	summary, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Complete || summary.IncomingUnits != 0 {
		t.Fatalf("refused job summary = %+v", summary)
	}

	job := esi.IndustryJob{
		JobID: 7012, InstallerID: ch.CharacterID, ActivityID: 1,
		BlueprintTypeID: step11RecipeID, ProductTypeID: step11ProductID,
		Runs: 2, Status: "active", FacilityID: step11StationA, OutputLocationID: step11StationA,
		EndDate: "2027-01-02T03:04:05Z",
	}
	personal.setPages(map[int]provPage{1: {body: step11JSON(t, esi.IndustryJobs{job}), etag: `"p-retry"`}}, 1)
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchSkipped {
		t.Fatalf("settled refusal fetch = %v, want skipped", got)
	}
	if got := len(personal.recorded()); got != 1 {
		t.Fatalf("settled refusal made %d mock requests, want 1", got)
	}

	// The refusal recheck window has expired; the next pass retries ESI and
	// stores the verified personal job snapshot.
	if _, err := app.pool.Exec(ctx, `UPDATE snapshot_fetch_state SET attempted_at=now() - interval '25 hours'
		WHERE character_id=$1 AND kind=$2`, ch.CharacterID, esi.SnapIndustryJobs); err != nil {
		t.Fatal(err)
	}
	if got := app.fetchCharKind(ctx, ch, esi.SnapIndustryJobs); got != corpFetchOK {
		t.Fatalf("expired refusal fetch = %v, want OK", got)
	}
	if got := len(personal.recorded()); got != 2 {
		t.Fatalf("expired refusal total mock requests = %d, want 2", got)
	}
	summary, err = app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Complete || summary.IncomingUnits != 10 || summary.StockUnits != 0 {
		t.Fatalf("post-expiry summary = %+v", summary)
	}
	lots, notes, err := app.PipelineQueueSupply(ctx, user.ID)
	if err != nil || len(notes) != 0 || len(lots) != 1 || lots[0].Kind != pipeline.Production ||
		lots[0].Quantity != 10 || len(lots[0].SourceJobs) != 1 || lots[0].SourceJobs[0].JobID != 7012 {
		t.Fatalf("post-expiry queue lots=%+v notes=%v err=%v", lots, notes, err)
	}
}

func step11SaveReprocessing(t *testing.T, app *Application, cookie *http.Cookie, ore, scrap, fee string, switches ...string) {
	t.Helper()
	form := url.Values{"ore_yield": {ore}, "scrap_yield": {scrap}, "fee": {fee}}
	for _, name := range switches {
		form.Set(name, "1")
	}
	if code, body := postForm(t, app, cookie, "/industry/reprocessing/", form); code != http.StatusSeeOther {
		t.Fatalf("save reprocessing settings %v: status %d body %s", form, code, body)
	}
}

// TestPipelineStep11SourceReplacementSettingsAndSDERebuildInvalidateProjection
// swaps account source rules and stored source snapshots, then changes
// reprocessing settings and replaces the stored SDE rows. Queue supply and
// projections must follow the current selection/settings/SDE on every read:
// old lots are released rather than added, and the rendered Plan/Purchase
// totals agree with the fresh calculation.
func TestPipelineStep11SourceReplacementSettingsAndSDERebuildInvalidateProjection(t *testing.T) {
	ctx := context.Background()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	step11SeedSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Projection Invalidation Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySettings(t, app, user.ID)
	now := time.Now().UTC()
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7201, TypeID: step11RawTypeID, Quantity: 250, LocationID: step11StationA, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 7202, TypeID: step11RawTypeID, Quantity: 100, LocationID: step11StationB, LocationType: "station", LocationFlag: "Hangar"},
	}, now)
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 8011, InstallerID: ch.CharacterID, ActivityID: 1, BlueprintTypeID: step11RecipeID,
			ProductTypeID: step11ProductID, Runs: 2, Status: "active", FacilityID: step11StationA,
			OutputLocationID: step11StationA, EndDate: "2027-01-02T03:04:05Z"},
		{JobID: 8012, InstallerID: ch.CharacterID, ActivityID: 1, BlueprintTypeID: step11RecipeID,
			ProductTypeID: step11ProductID, Runs: 4, Status: "active", FacilityID: step11StationB,
			OutputLocationID: step11StationB, EndDate: "2027-01-03T03:04:05Z"},
	}, now)
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)
	step11SelectAssetCell(t, app, cookie, "character", ch.CharacterID, fmt.Sprintf("%d:0", step11StationA))
	step11SelectJob(t, app, cookie, "character", ch.CharacterID, "job:8011")
	step8WantSummary(t, app, user.ID, 770, 10, true)
	jobID := step11CreateJob(t, app, user.ID, "Invalidation job", pipeline.ProjectionModeStockTarget, 5)

	lots, _, _, projections := step11ProjectQueue(t, app, user.ID)
	if count, qty := step11LotCount(lots, step11TritID, pipeline.Hangar); count != 1 || qty != 720 {
		t.Fatalf("initial converted stock = %d/%d lots=%+v", count, qty, lots)
	}
	if count, qty := step11LotCount(lots, step11RawTypeID, pipeline.Hangar); count != 1 || qty != 50 {
		t.Fatalf("initial raw remainder = %d/%d lots=%+v", count, qty, lots)
	}
	projection := step11ProjectionFor(t, projections, jobID)
	step := step11StepFor(t, projection, step11ProductID)
	if step.Live.Requested != 25 || step.Live.AllocatedIncoming != 10 || step.Live.Remaining != 15 ||
		step.Live.Runs != 3 || step.Live.Output != 15 {
		t.Fatalf("initial source step = %+v", step.Live)
	}
	if bought := step11BoughtFor(t, projection, step11TritID); bought.Requested != 300 ||
		bought.AllocatedHangar != 300 || bought.Remaining != 0 {
		t.Fatalf("initial Tritanium bought = %+v", bought)
	}

	// Source rule replacement: uncheck station A and job 8011, check station B
	// and job 8012. Old lots/jobs must disappear rather than add to the pool.
	step11SelectAssetCell(t, app, cookie, "character", ch.CharacterID, fmt.Sprintf("%d:0", step11StationB))
	step11SelectJob(t, app, cookie, "character", ch.CharacterID, "job:8012")
	step8WantSummary(t, app, user.ID, 360, 20, true)
	step8WantJobs(t, app, user.ID, 8012)
	lots, notes, _, projections := step11ProjectQueue(t, app, user.ID)
	if len(notes) != 0 || len(lots) != 2 {
		t.Fatalf("replaced source lots=%+v notes=%v, want exactly two lots", lots, notes)
	}
	if count, qty := step11LotCount(lots, step11TritID, pipeline.Hangar); count != 1 || qty != 360 {
		t.Fatalf("replaced converted stock = %d/%d lots=%+v", count, qty, lots)
	}
	if count, qty := step11LotCount(lots, step11ProductID, pipeline.Production); count != 1 || qty != 20 {
		t.Fatalf("replaced incoming stock = %d/%d lots=%+v", count, qty, lots)
	}
	projection = step11ProjectionFor(t, projections, jobID)
	step = step11StepFor(t, projection, step11ProductID)
	if step.Live.Requested != 25 || step.Live.AllocatedIncoming != 20 || step.Live.Remaining != 5 ||
		step.Live.Runs != 1 || step.Live.Output != 5 {
		t.Fatalf("replaced source step = %+v", step.Live)
	}
	bought := step11BoughtFor(t, projection, step11TritID)
	if bought.Requested != 100 || bought.AllocatedHangar != 100 || bought.Remaining != 0 {
		t.Fatalf("replaced Tritanium bought = %+v", bought)
	}
	balance34 := step11Balance(projection.PoolBalances, step11TritID, step11StationB, pipeline.Hangar)
	if balance34.InitialQuantity != 360 || balance34.UsedByJob != 100 || balance34.RemainingQuantity != 260 {
		t.Fatalf("replaced hangar balance = %+v", balance34)
	}
	balanceProd := step11Balance(projection.PoolBalances, step11ProductID, step11StationB, pipeline.Production)
	if balanceProd.InitialQuantity != 20 || balanceProd.UsedByJob != 20 || balanceProd.RemainingQuantity != 0 {
		t.Fatalf("replaced production balance = %+v", balanceProd)
	}
	var sawHangar, sawProduction bool
	for _, reservation := range projection.Reservations {
		switch reservation.SourceKind {
		case pipeline.Hangar:
			if reservation.TypeID == step11TritID {
				sawHangar = true
				if reservation.SourceLocationID != step11StationB || reservation.Quantity != 100 {
					t.Fatalf("replaced hangar reservation = %+v", reservation)
				}
			}
		case pipeline.Production:
			if reservation.TypeID == step11ProductID {
				sawProduction = true
				if reservation.SourceLocationID != step11StationB || reservation.Quantity != 20 ||
					len(reservation.SourceJobs) != 1 || reservation.SourceJobs[0].JobID != 8012 {
					t.Fatalf("replaced production reservation = %+v", reservation)
				}
			}
		}
	}
	if !sawHangar || !sawProduction {
		t.Fatalf("replaced reservations missing source identity: %+v", projection.Reservations)
	}

	// Source data replacement: a newer stored snapshot for the same selection
	// replaces old quantities instead of accumulating them.
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7203, TypeID: step11RawTypeID, Quantity: 200, LocationID: step11StationB, LocationType: "station", LocationFlag: "Hangar"},
	}, time.Now().UTC())
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 8012, InstallerID: ch.CharacterID, ActivityID: 1, BlueprintTypeID: step11RecipeID,
			ProductTypeID: step11ProductID, Runs: 1, Status: "active", FacilityID: step11StationB,
			OutputLocationID: step11StationB, EndDate: "2027-01-03T03:04:05Z"},
	}, time.Now().UTC())
	step8WantSummary(t, app, user.ID, 720, 5, true)
	lots, _, _, projections = step11ProjectQueue(t, app, user.ID)
	if len(lots) != 2 {
		t.Fatalf("snapshot replacement lots = %+v", lots)
	}
	if count, qty := step11LotCount(lots, step11TritID, pipeline.Hangar); count != 1 || qty != 720 {
		t.Fatalf("snapshot replacement converted = %d/%d", count, qty)
	}
	if count, qty := step11LotCount(lots, step11ProductID, pipeline.Production); count != 1 || qty != 5 {
		t.Fatalf("snapshot replacement incoming = %d/%d", count, qty)
	}
	projection = step11ProjectionFor(t, projections, jobID)
	step = step11StepFor(t, projection, step11ProductID)
	if step.Live.Requested != 25 || step.Live.AllocatedIncoming != 5 || step.Live.Remaining != 20 ||
		step.Live.Runs != 4 || step.Live.Output != 20 {
		t.Fatalf("snapshot replacement step = %+v", step.Live)
	}
	if got := step11BoughtFor(t, projection, step11TritID); got.Requested != 400 ||
		got.AllocatedHangar != 400 || got.Remaining != 0 {
		t.Fatalf("snapshot replacement Tritanium bought = %+v", got)
	}

	// Settings invalidation: disabling ore conversion removes the converted
	// output immediately; re-enabling it at 50% changes the projection again.
	step11SaveReprocessing(t, app, cookie, "50", "50", "0")
	summary, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Complete || summary.StockUnits != 200 || summary.IncomingUnits != 5 {
		t.Fatalf("ore-switch-off summary = %+v", summary)
	}
	lots, _, _, projections = step11ProjectQueue(t, app, user.ID)
	if count, qty := step11LotCount(lots, step11RawTypeID, pipeline.Hangar); count != 1 || qty != 200 {
		t.Fatalf("ore-switch-off raw stock = %d/%d lots=%+v", count, qty, lots)
	}
	if count, qty := step11LotCount(lots, step11TritID, pipeline.Hangar); count != 0 || qty != 0 {
		t.Fatalf("ore-switch-off unexpectedly kept Tritanium = %d/%d", count, qty)
	}
	projection = step11ProjectionFor(t, projections, jobID)
	if got := step11BoughtFor(t, projection, step11TritID); got.Requested != 400 ||
		got.AllocatedHangar != 0 || got.Remaining != 400 {
		t.Fatalf("ore-switch-off Tritanium bought = %+v", got)
	}

	step11SaveReprocessing(t, app, cookie, "50", "50", "0", "ores")
	summary, err = app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Complete || summary.StockUnits != 400 || summary.IncomingUnits != 5 {
		t.Fatalf("ore-switch-on 50%% summary = %+v", summary)
	}
	lots, _, _, projections = step11ProjectQueue(t, app, user.ID)
	if count, qty := step11LotCount(lots, step11TritID, pipeline.Hangar); count != 1 || qty != 400 {
		t.Fatalf("ore-switch-on converted stock = %d/%d lots=%+v", count, qty, lots)
	}
	projection = step11ProjectionFor(t, projections, jobID)
	if got := step11BoughtFor(t, projection, step11TritID); got.Requested != 400 ||
		got.AllocatedHangar != 400 || got.Remaining != 0 {
		t.Fatalf("ore-switch-on Tritanium bought = %+v", got)
	}

	// SDE rebuild: replace the stored reprocessing output, blueprint output
	// quantity/size and material quantity in one transaction, as the importer
	// does. Existing jobs and snapshots must project against the new SDE.
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`DELETE FROM sde_reprocessing WHERE type_id=1230`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES(1230,34,100)`,
		`DELETE FROM sde_blueprint_materials WHERE blueprint_type_id=501`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES(501,34,150)`,
		`UPDATE sde_blueprints SET product_quantity=10,manufacturing_time_seconds=700 WHERE blueprint_type_id=501`,
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatalf("rebuild SDE %q: %v", query, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	summary, err = app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Complete || summary.StockUnits != 100 || summary.IncomingUnits != 10 {
		t.Fatalf("SDE-rebuild summary = %+v", summary)
	}
	lots, _, _, projections = step11ProjectQueue(t, app, user.ID)
	if count, qty := step11LotCount(lots, step11TritID, pipeline.Hangar); count != 1 || qty != 100 {
		t.Fatalf("SDE-rebuild converted stock = %d/%d lots=%+v", count, qty, lots)
	}
	projection = step11ProjectionFor(t, projections, jobID)
	step = step11StepFor(t, projection, step11ProductID)
	if step.Live.Requested != 50 || step.Live.AllocatedIncoming != 10 || step.Live.Remaining != 40 ||
		step.Live.Runs != 4 || step.Live.Output != 40 || step.Live.BatchExcess != 0 {
		t.Fatalf("SDE-rebuild root step = %+v", step.Live)
	}
	if got := step11BoughtFor(t, projection, step11TritID); got.Requested != 600 ||
		got.AllocatedHangar != 100 || got.Remaining != 500 {
		t.Fatalf("SDE-rebuild Tritanium bought = %+v", got)
	}
	_, jobs := step3State(t, app, user.ID)
	targetID := step3Job(t, jobs, jobID).Targets[0].ID
	planBody := step3JobPage(t, app, cookie, jobID)
	lines := step3LinesForTarget(t, planBody, targetID)
	if len(lines) != 1 || lines[0].Seconds != 2800 {
		t.Fatalf("SDE-rebuild Plan line = %+v, want 2800 seconds (4 runs x 700)", lines)
	}
	if row := step10PlanRowNamed(t, planBody, "Widget"); row.Stock != "(0/10)" {
		t.Fatalf("SDE-rebuild Plan stock = %q, want (0/10)", row.Stock)
	}
	purchaseBody := step3JobView(t, app, cookie, jobID, "purchase")
	step10WantPurchase(t, "SDE-rebuild Purchase", purchaseBody, step11TritID, 750, 100, 0, 500)

	// Removing the recipe from the rebuilt SDE fails closed: the old plan is
	// not served from a cache.
	if _, err := app.pool.Exec(ctx, `DELETE FROM sde_blueprints WHERE blueprint_type_id=501`); err != nil {
		t.Fatal(err)
	}
	code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	if code != http.StatusOK || strings.Contains(body, `class="pipeline-line"`) ||
		!strings.Contains(step3Text(body), "unavailable") {
		t.Fatalf("post-removal Plan status=%d staleLines=%v body=%s",
			code, strings.Contains(body, `class="pipeline-line"`), body)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("invalidation pages made %d outbound ESI calls", transport.calls.Load())
	}
}

// TestPipelineStep11MergeDeleteAndConcurrentWrites covers account merge of
// queue, progress, settings, defaults and source rules, queue deletion
// releasing earlier supply, and concurrent writers racing merge/queue or
// source-rule/progress operations. Each subtest is isolated on its own
// disposable database.
func TestPipelineStep11MergeDeleteAndConcurrentWrites(t *testing.T) {
	t.Run("merge-delete-projection", func(t *testing.T) {
		ctx := context.Background()
		transport := &countingTransport{}
		app, _, q := buildCorpTestApp(t, transport)
		step11SeedSDE(t, app)
		kept, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		source, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		chK := seedCharacter(t, q, kept.ID, fixtureCharA, "Kept Pilot")
		chS := seedCharacter(t, q, source.ID, fixtureCharB, "Source Pilot")
		seedPipelineSupplyScopes(t, app, chK.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
		seedPipelineSupplyScopes(t, app, chS.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
		now := time.Now().UTC()
		step8FreshSnapshot(t, q, chK.CharacterID, esi.SnapAssets, []esi.Asset{
			{ItemID: 7301, TypeID: step11TritID, Quantity: 150, LocationID: step11StationA, LocationType: "station", LocationFlag: "Hangar"},
		}, now)
		step8FreshSnapshot(t, q, chS.CharacterID, esi.SnapAssets, []esi.Asset{
			{ItemID: 7302, TypeID: step11TritID, Quantity: 100, LocationID: step11StationA, LocationType: "station", LocationFlag: "Hangar"},
		}, now)
		step8FreshSnapshot(t, q, chS.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{{
			JobID: 9102, InstallerID: chS.CharacterID, ActivityID: 11, BlueprintTypeID: 502,
			ProductTypeID: 602, Runs: 1, Status: "active", FacilityID: step11StationA,
			OutputLocationID: step11StationA, EndDate: "2027-01-02T03:04:05Z",
		}}, now)
		if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_reprocessing_settings
			(user_id,ore_yield,scrap_yield,fee_fraction,ores,compressed_gas,ice,unrefined_reactions,moon_ores)
			VALUES($1,0.25,0.65,0.01,false,false,false,false,false)`, source.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
			(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
			VALUES($1,'blueprint',501,true,7,3,4)`, source.ID); err != nil {
			t.Fatal(err)
		}
		s := pipeline.Store{Pool: app.pool}
		revK, _, err := s.List(ctx, kept.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSourceRules(ctx, kept.ID, revK, "character", chK.CharacterID, false, pipeline.SourceRules{
			Cells: []pipeline.SourceCell{{LocationID: step11StationA, Division: 0}},
		}); err != nil {
			t.Fatal(err)
		}
		revS, _, err := s.List(ctx, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSourceRules(ctx, source.ID, revS, "character", chS.CharacterID, false, pipeline.SourceRules{
			Cells: []pipeline.SourceCell{{LocationID: step11StationA, Division: 0}},
		}); err != nil {
			t.Fatal(err)
		}
		revS, _, err = s.List(ctx, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSourceRules(ctx, source.ID, revS, "character", chS.CharacterID, true, pipeline.SourceRules{
			Jobs: []pipeline.SourceJobRule{{InstallerID: chS.CharacterID, Included: true}},
		}); err != nil {
			t.Fatal(err)
		}
		kJob := step11CreateJob(t, app, kept.ID, "Kept job", pipeline.ProjectionModeStockTarget, 2)
		sJob := step11CreateJob(t, app, source.ID, "Source job", pipeline.ProjectionModeStockTarget, 1)
		sourceLayout := buildPipelineLayout(t, app, source.ID, sJob)
		sourceStep := stepProgressLinesForLayout(t, sourceLayout)[0]
		sourceRev := pipelineQueueRevision(t, s, source.ID)
		if err := s.SetStepState(ctx, source.ID, sourceRev, sJob, sourceStep.StepKey, sourceStep.Signature, "start"); err != nil {
			t.Fatal(err)
		}
		sourceOldRev := pipelineQueueRevision(t, s, source.ID)

		if res, err := app.mergeAccounts(ctx, source.ID, kept.ID); err != nil || res.Characters != 1 {
			t.Fatalf("merge source -> kept: result=%+v err=%v", res, err)
		}
		_, keptJobs, err := s.List(ctx, kept.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(keptJobs) != 2 || keptJobs[0].ID != kJob || keptJobs[1].ID != sJob {
			t.Fatalf("merged job order = %+v, want [%d %d]", keptJobs, kJob, sJob)
		}
		if _, sourceJobs, err := s.List(ctx, source.ID); err != nil || len(sourceJobs) != 0 {
			t.Fatalf("source account kept jobs after merge: jobs=%+v err=%v", sourceJobs, err)
		}
		if _, err := s.CreateValidated(ctx, source.ID, sourceOldRev, pipeline.Definition{
			Name: "Stale source write", Mode: pipeline.ProjectionModeBuildNew,
			Targets: []pipeline.Target{{ProductID: step11ProductID, RecipeKind: "blueprint", RecipeID: step11RecipeID, RunsPerLine: 1, Lines: 1}},
		}); !errors.Is(err, pipeline.ErrConflict) {
			t.Fatalf("stale source revision after merge = %v, want ErrConflict", err)
		}
		if marks := readPipelineProgress(t, app, kept.ID); len(marks[sJob]) != 1 || marks[sJob][0].Status != "started" {
			t.Fatalf("merged progress missing: %+v", marks)
		}
		if marks := readPipelineProgress(t, app, source.ID); len(marks) != 0 {
			t.Fatalf("source account still reads merged progress: %+v", marks)
		}
		settings, err := s.ReprocessingSettings(ctx, kept.ID)
		if err != nil || settings.OreYield != 0.25 || settings.ScrapYield != 0.65 || settings.FeeFraction != 0.01 {
			t.Fatalf("merged settings = %+v err=%v", settings, err)
		}
		var me, te, maxRuns int64
		if err := app.pool.QueryRow(ctx, `SELECT material_efficiency,time_efficiency,max_runs_per_line
			FROM pipeline_blueprint_defaults WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=501`, kept.ID).
			Scan(&me, &te, &maxRuns); err != nil || me != 7 || te != 3 || maxRuns != 4 {
			t.Fatalf("merged blueprint default = %d/%d/%d err=%v", me, te, maxRuns, err)
		}
		sourceRules, err := s.LoadSourceRules(ctx, kept.ID, "character", chS.CharacterID)
		if err != nil || len(sourceRules.Cells) != 1 || len(sourceRules.Jobs) != 1 ||
			sourceRules.Jobs[0].InstallerID != chS.CharacterID || !sourceRules.Jobs[0].Included {
			t.Fatalf("merged source rules = %+v err=%v", sourceRules, err)
		}
		keptRules, err := s.LoadSourceRules(ctx, kept.ID, "character", chK.CharacterID)
		if err != nil || len(keptRules.Cells) != 1 {
			t.Fatalf("kept account's own rules changed = %+v err=%v", keptRules, err)
		}
		summary, err := app.PipelineSupplySummary(ctx, kept.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !summary.Complete || summary.StockUnits != 250 || summary.IncomingUnits != 2 {
			t.Fatalf("merged supply summary = %+v", summary)
		}
		lots, notes, jobs, projections := step11ProjectQueue(t, app, kept.ID)
		if len(notes) != 0 || len(jobs) != 2 || len(lots) != 3 {
			t.Fatalf("merged projection lots=%+v notes=%v jobs=%+v", lots, notes, jobs)
		}
		beforeDelete := step11ProjectionFor(t, projections, kJob)
		afterDelete := step11ProjectionFor(t, projections, sJob)
		if got := step11BoughtFor(t, beforeDelete, step11TritID); got.Requested != 200 ||
			got.AllocatedHangar != 200 || got.Remaining != 0 {
			t.Fatalf("merged first job Tritanium = %+v", got)
		}
		if got := step11BoughtFor(t, afterDelete, step11TritID); got.Requested != 93 ||
			got.AllocatedHangar != 50 || got.Remaining != 43 {
			t.Fatalf("merged second job Tritanium before delete = %+v", got)
		}
		if balance := step11Balance(beforeDelete.PoolBalances, step11TritID, step11StationA, pipeline.Hangar); balance.InitialQuantity != 250 ||
			balance.UsedByJob != 200 || balance.RemainingQuantity != 50 {
			t.Fatalf("merged first-job pool balance = %+v", balance)
		}
		if balance := step11Balance(afterDelete.PoolBalances, step11TritID, step11StationA, pipeline.Hangar); balance.InitialQuantity != 250 ||
			balance.PriorUsed != 200 || balance.UsedByJob != 50 || balance.RemainingQuantity != 0 {
			t.Fatalf("merged second-job pool balance = %+v", balance)
		}

		// Deleting the earlier job releases its 200 Tritanium reservation to
		// the later job; the later job becomes fully stock-covered.
		keptRev, _, err := s.List(ctx, kept.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, kept.ID, keptRev, kJob); err != nil {
			t.Fatal(err)
		}
		lots, notes, jobs, projections = step11ProjectQueue(t, app, kept.ID)
		if len(notes) != 0 || len(jobs) != 1 || jobs[0].ID != sJob || len(lots) != 3 {
			t.Fatalf("post-delete projection jobs=%+v lots=%+v notes=%v", jobs, lots, notes)
		}
		afterDelete = step11ProjectionFor(t, projections, sJob)
		if got := step11BoughtFor(t, afterDelete, step11TritID); got.Requested != 93 ||
			got.AllocatedHangar != 93 || got.Remaining != 0 {
			t.Fatalf("merged second job after delete = %+v", got)
		}
		if balance := step11Balance(afterDelete.PoolBalances, step11TritID, step11StationA, pipeline.Hangar); balance.InitialQuantity != 250 ||
			balance.PriorUsed != 0 || balance.UsedByJob != 93 || balance.RemainingQuantity != 157 {
			t.Fatalf("post-delete pool balance = %+v", balance)
		}
		if summary, err := app.PipelineSupplySummary(ctx, kept.ID); err != nil || !summary.Complete ||
			summary.StockUnits != 250 || summary.IncomingUnits != 2 {
			t.Fatalf("post-delete supply summary = %+v err=%v", summary, err)
		}
		cookie := sessionCookie(t, app, kept.ID, chK.CharacterID, chK.Name)
		if code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d", sJob)); code != http.StatusOK {
			t.Fatalf("remaining job page status %d body %s", code, body)
		}
		if code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d", kJob)); code != http.StatusNotFound {
			t.Fatalf("deleted job page status %d body %s", code, body)
		}
		if transport.calls.Load() != 0 {
			t.Fatalf("merge/delete pages made %d outbound ESI calls", transport.calls.Load())
		}
	})

	t.Run("concurrent-create-and-merge", func(t *testing.T) {
		ctx := context.Background()
		app, _, q := buildCorpTestApp(t, &countingTransport{})
		step11SeedSDE(t, app)
		kept, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		source, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		s := pipeline.Store{Pool: app.pool}
		d := pipeline.Definition{Name: "Concurrent merge", Mode: pipeline.ProjectionModeBuildNew,
			Targets: []pipeline.Target{{ProductID: step11ProductID, RecipeKind: "blueprint", RecipeID: step11RecipeID, RunsPerLine: 1, Lines: 1}}}
		keptJob, err := s.CreateValidated(ctx, kept.ID, 1, d)
		if err != nil {
			t.Fatal(err)
		}
		sourceJob, err := s.CreateValidated(ctx, source.ID, 1, d)
		if err != nil {
			t.Fatal(err)
		}
		sourceRev, _, err := s.List(ctx, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mergeErr, createErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, mergeErr = app.mergeAccounts(ctx, source.ID, kept.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, createErr = s.CreateValidated(ctx, source.ID, sourceRev, d)
		}()
		close(start)
		wg.Wait()
		if mergeErr != nil {
			t.Fatalf("merge failed during concurrent create: %v", mergeErr)
		}
		if createErr != nil && !errors.Is(createErr, pipeline.ErrConflict) {
			t.Fatalf("concurrent source create = %v, want nil or ErrConflict", createErr)
		}
		_, keptJobs, err := s.List(ctx, kept.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantJobs := 2
		if createErr == nil {
			wantJobs = 3
		}
		if len(keptJobs) != wantJobs {
			t.Fatalf("kept jobs after race = %d, want %d: %+v", len(keptJobs), wantJobs, keptJobs)
		}
		seen := map[int64]bool{}
		ids := make([]int64, 0, len(keptJobs))
		for _, job := range keptJobs {
			if seen[job.ID] {
				t.Fatalf("duplicate job %d after merge race: %+v", job.ID, keptJobs)
			}
			seen[job.ID] = true
			ids = append(ids, job.ID)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if !seen[keptJob] || !seen[sourceJob] {
			t.Fatalf("merge race lost original jobs: got=%v", ids)
		}
		if _, sourceJobs, err := s.List(ctx, source.ID); err != nil || len(sourceJobs) != 0 {
			t.Fatalf("source account kept jobs after merge race: %+v err=%v", sourceJobs, err)
		}
		if _, err := s.CreateValidated(ctx, source.ID, sourceRev, d); !errors.Is(err, pipeline.ErrConflict) {
			t.Fatalf("stale source revision after merge race = %v, want ErrConflict", err)
		}
	})

	t.Run("concurrent-source-rule-and-progress", func(t *testing.T) {
		ctx := context.Background()
		app, _, q := buildCorpTestApp(t, &countingTransport{})
		step11SeedSDE(t, app)
		user, err := q.CreateUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ch := seedCharacter(t, q, user.ID, fixtureCharA, "Concurrent Writer")
		jobID := step11CreateJob(t, app, user.ID, "Concurrent job", pipeline.ProjectionModeStockTarget, 1)
		layout := buildPipelineLayout(t, app, user.ID, jobID)
		step := stepProgressLinesForLayout(t, layout)[0]
		s := pipeline.Store{Pool: app.pool}
		rev := pipelineQueueRevision(t, s, user.ID)
		var wg sync.WaitGroup
		var rulesErr, progressErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			rulesErr = s.SaveSourceRules(ctx, user.ID, rev, "character", ch.CharacterID, false, pipeline.SourceRules{
				Cells: []pipeline.SourceCell{{LocationID: step11StationA, Division: 0}},
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			progressErr = s.SetStepState(ctx, user.ID, rev, jobID, step.StepKey, step.Signature, "start")
		}()
		close(start)
		wg.Wait()
		if rulesErr != nil && !errors.Is(rulesErr, pipeline.ErrConflict) {
			t.Fatalf("concurrent source-rule write = %v", rulesErr)
		}
		if progressErr != nil && !errors.Is(progressErr, pipeline.ErrConflict) {
			t.Fatalf("concurrent progress write = %v", progressErr)
		}
		if (rulesErr == nil) == (progressErr == nil) {
			t.Fatalf("concurrent writers expected exactly one success: rules=%v progress=%v", rulesErr, progressErr)
		}
		if got := pipelineQueueRevision(t, s, user.ID); got != rev+1 {
			t.Fatalf("concurrent writers revision = %d, want %d", got, rev+1)
		}
		var rulesCount int
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_id=$2`,
			user.ID, ch.CharacterID).Scan(&rulesCount); err != nil {
			t.Fatal(err)
		}
		if (rulesErr == nil) != (rulesCount == 1) {
			t.Fatalf("source-rule outcome mismatch: err=%v count=%d", rulesErr, rulesCount)
		}
		marks := readPipelineProgress(t, app, user.ID)[jobID]
		if (progressErr == nil) != (len(marks) == 1) {
			t.Fatalf("progress outcome mismatch: err=%v marks=%+v", progressErr, marks)
		}
	})
}
