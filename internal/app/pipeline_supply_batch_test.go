package app

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

type pipelineQueryTracer struct {
	total        atomic.Int64
	siteMetadata atomic.Int64
}

func (t *pipelineQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	t.total.Add(1)
	if strings.Contains(data.SQL, "FROM sde_stations WHERE station_id=ANY") {
		t.siteMetadata.Add(1)
	}
	return ctx
}

func (t *pipelineQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (t *pipelineQueryTracer) reset() {
	t.total.Store(0)
	t.siteMetadata.Store(0)
}

func attachPipelineQueryTracer(t *testing.T, app *Application) *pipelineQueryTracer {
	t.Helper()
	tracer := &pipelineQueryTracer{}
	cfg := app.pool.Config()
	cfg.ConnConfig = cfg.ConnConfig.Copy()
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	app.pool = pool
	app.queries = db.New(pool)
	t.Cleanup(pool.Close)
	return tracer
}

// seedPipelineNewerDeliveriesUser seeds one personal owner whose asset snapshot
// is older than a set of delivered jobs. Every job's OutputLocationID is an
// office item ID; delivered jobs must not require site metadata lookup or add
// supply.
func seedPipelineNewerDeliveriesUser(t *testing.T, app *Application, q *db.Queries, userID, characterID int64, jobBase int64, jobCount int) db.Character {
	t.Helper()
	ctx := context.Background()
	ch := seedCharacter(t, q, userID, characterID, fmt.Sprintf("Newer Deliveries Pilot %d", characterID))
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7000 + characterID, TypeID: 34, Quantity: 5, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(10*time.Minute))
	jobs := make(esi.IndustryJobs, 0, jobCount)
	for i := 0; i < jobCount; i++ {
		jobs = append(jobs, esi.IndustryJob{
			JobID: jobBase + int64(i), ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601,
			InstallerID: ch.CharacterID, Status: "delivered", Runs: 1,
			OutputLocationID: 900000000 + jobBase + int64(i), FacilityID: 60003760,
			CompletedDate: pipelineSupplyTimeAgo(time.Minute),
		})
	}
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, jobs, pipelineSupplyTimeAgo(30*time.Second))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, userID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, userID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestPipelineSupplyManyNewerDeliveriesStayComplete(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	tracer := attachPipelineQueryTracer(t, app)

	singleUser, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const singleCharacterID = int64(90000101)
	singleChar := seedPipelineNewerDeliveriesUser(t, app, q, singleUser.ID, singleCharacterID, 9500, 1)
	tracer.reset()
	single, err := app.PipelineSupplySummary(ctx, singleUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	singleQueries := tracer.total.Load()
	singleSiteQueries := tracer.siteMetadata.Load()
	if singleSiteQueries != 0 {
		t.Fatalf("single delivered job site metadata queries = %d, want 0", singleSiteQueries)
	}
	if !single.Complete || single.StockUnits != 5 || single.IncomingUnits != 0 {
		t.Fatalf("single delivered job summary = %+v", single)
	}
	if len(single.Notes) != 0 {
		t.Fatalf("single delivered job notes = %+v", single.Notes)
	}
	if ids := app.takePriorityCharacters(); len(ids) != 0 {
		t.Fatalf("single delivered job refresh priority = %v, want none (character %d)", ids, singleChar.CharacterID)
	}

	const jobCount = 12
	manyUser, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const manyCharacterID = int64(90000102)
	manyChar := seedPipelineNewerDeliveriesUser(t, app, q, manyUser.ID, manyCharacterID, 9600, jobCount)
	tracer.reset()
	many, err := app.PipelineSupplySummary(ctx, manyUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	manyQueries := tracer.total.Load()
	manySiteQueries := tracer.siteMetadata.Load()
	if manySiteQueries != 0 {
		t.Fatalf("many delivered jobs site metadata queries = %d, want 0", manySiteQueries)
	}
	if manyQueries != singleQueries {
		t.Fatalf("query count grew with delivered jobs: 1 job=%d, %d jobs=%d", singleQueries, jobCount, manyQueries)
	}
	if !many.Complete || many.StockUnits != 5 || many.IncomingUnits != 0 {
		t.Fatalf("many delivered jobs summary = %+v", many)
	}
	if len(many.Notes) != 0 {
		t.Fatalf("many delivered jobs notes = %+v", many.Notes)
	}
	if ids := app.takePriorityCharacters(); len(ids) != 0 {
		t.Fatalf("many delivered jobs refresh priority = %v, want none (character %d)", ids, manyChar.CharacterID)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("supply summary made %d live ESI calls", transport.calls.Load())
	}
}
