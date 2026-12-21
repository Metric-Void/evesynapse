package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// pipelineAssetSnapshotReadTracer counts actual asset snapshot payload reads
// by snapshot kind argument, independent of other character_snapshots queries
// such as job feeds.
type pipelineAssetSnapshotReadTracer struct {
	assets atomic.Int64
}

func (t *pipelineAssetSnapshotReadTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "payload") && len(data.Args) >= 2 {
		if kind, ok := data.Args[1].(string); ok && (kind == esi.SnapAssets || kind == esi.SnapCorpAssets) {
			t.assets.Add(1)
		}
	}
	return ctx
}

func (t *pipelineAssetSnapshotReadTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func attachPipelineAssetSnapshotTracer(t *testing.T, app *Application) *pipelineAssetSnapshotReadTracer {
	t.Helper()
	tracer := &pipelineAssetSnapshotReadTracer{}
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

type pipelineReuseFixture struct {
	app    *Application
	q      *db.Queries
	userID int64
	char   db.Character
}

func pipelineReuseSetup(t *testing.T, extraStations ...int64) pipelineReuseFixture {
	t.Helper()
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	seedPipelineSupplySDE(t, app)
	ctx := context.Background()
	for _, stationID := range extraStations {
		if _, err := app.pool.Exec(ctx, `INSERT INTO sde_stations(station_id,name,system_id)
			VALUES($1,'Reuse Test Station',30000142) ON CONFLICT (station_id) DO NOTHING`, stationID); err != nil {
			t.Fatal(err)
		}
	}
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Reuse Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySettings(t, app, user.ID)
	return pipelineReuseFixture{app: app, q: q, userID: user.ID, char: ch}
}

func (f pipelineReuseFixture) selectPersonal(t *testing.T, sourceLocation int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,$3,0)`, f.userID, f.char.CharacterID, sourceLocation); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, f.userID, f.char.CharacterID); err != nil {
		t.Fatal(err)
	}
}

func TestPipelineConvertedSupplyReusesAuthorizedAssetSnapshotForOfficeJobSite(t *testing.T) {
	f := pipelineReuseSetup(t)
	const station = int64(60003760)
	const officeID = int64(1049588189963)
	f.selectPersonal(t, station)
	now := time.Now().UTC()
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7001, TypeID: 1230, Quantity: 250, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: officeID, TypeID: 27, Quantity: 1, LocationID: station, LocationType: "station", LocationFlag: "OfficeFolder"},
	}, now.Format(time.RFC3339))
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 81, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: f.char.CharacterID,
			Status: "active", Runs: 2, OutputLocationID: officeID, EndDate: "2027-01-02T03:04:05Z"},
	}, now.Format(time.RFC3339))
	tracer := attachPipelineAssetSnapshotTracer(t, f.app)
	pool, err := f.app.pipelineConvertedSupply(context.Background(), f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Complete || len(pool.Jobs.ProductionLots) != 1 {
		t.Fatalf("converted supply complete=%v notes=%v lots=%+v", pool.Complete, pool.Notes, pool.Jobs.ProductionLots)
	}
	if got := pool.Jobs.ProductionLots[0].Lot.LocationID; got != station {
		t.Fatalf("office job site = %d, want %d", got, station)
	}
	if got := tracer.assets.Load(); got != 1 {
		t.Fatalf("asset snapshot reads = %d, want 1 reused read", got)
	}
}

func TestPipelineConvertedSupplySkipsAssetIndexWhenJobSitesAreIndependent(t *testing.T) {
	f := pipelineReuseSetup(t)
	const station = int64(60003760)
	f.selectPersonal(t, station)
	now := time.Now().UTC()
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7002, TypeID: 1230, Quantity: 100, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
	}, now.Format(time.RFC3339))
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 82, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: f.char.CharacterID,
			Status: "ready", Runs: 1, FacilityID: station, OutputLocationID: station, EndDate: "2027-01-02T03:04:05Z"},
	}, now.Format(time.RFC3339))
	tracer := attachPipelineAssetSnapshotTracer(t, f.app)
	pool, err := f.app.pipelineConvertedSupply(context.Background(), f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Complete || len(pool.Jobs.ProductionLots) != 1 {
		t.Fatalf("converted supply complete=%v notes=%v lots=%+v", pool.Complete, pool.Notes, pool.Jobs.ProductionLots)
	}
	if got := pool.Jobs.ProductionLots[0].Lot.LocationID; got != station {
		t.Fatalf("independent job site = %d, want %d", got, station)
	}
	if got := tracer.assets.Load(); got != 1 {
		t.Fatalf("asset snapshot reads = %d, want only selected stock read", got)
	}
}

func TestPipelineConvertedSupplyAssetItemCollisionStillUsesAssetResolution(t *testing.T) {
	f := pipelineReuseSetup(t, 60003761)
	const stationA = int64(60003760)
	const stationB = int64(60003761)
	f.selectPersonal(t, stationB)
	now := time.Now().UTC()
	// Pathological collision: an asset item ID equals a known station ID. The
	// asset item must win as before and resolve through its own root, never
	// treating the item ID itself as the physical site.
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: stationA, TypeID: 120, Quantity: 1, LocationID: stationB, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 7003, TypeID: 1230, Quantity: 100, LocationID: stationB, LocationType: "station", LocationFlag: "Hangar"},
	}, now.Format(time.RFC3339))
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 83, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: f.char.CharacterID,
			Status: "active", Runs: 1, FacilityID: stationA, OutputLocationID: stationA, EndDate: "2027-01-02T03:04:05Z"},
	}, now.Format(time.RFC3339))
	tracer := attachPipelineAssetSnapshotTracer(t, f.app)
	pool, err := f.app.pipelineConvertedSupply(context.Background(), f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Complete || len(pool.Jobs.ProductionLots) != 1 {
		t.Fatalf("converted supply complete=%v notes=%v lots=%+v", pool.Complete, pool.Notes, pool.Jobs.ProductionLots)
	}
	if got := pool.Jobs.ProductionLots[0].Lot.LocationID; got != stationB {
		t.Fatalf("colliding asset item site = %d, want physical root %d", got, stationB)
	}
	if got := tracer.assets.Load(); got != 1 {
		t.Fatalf("asset snapshot reads = %d, want 1 reused read", got)
	}
}

func TestPipelineConvertedSupplyReuseIsOwnerScoped(t *testing.T) {
	f := pipelineReuseSetup(t, 60003761)
	const stationA = int64(60003760)
	const stationB = int64(60003761)
	const officeID = int64(1049588189964)
	other := seedCharacter(t, f.q, f.userID, fixtureCharB, "Other Reuse Pilot")
	seedPipelineSupplyScopes(t, f.app, other.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	ctx := context.Background()
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,$3,0)`, f.userID, f.char.CharacterID, stationA); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, f.userID, other.CharacterID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7010, TypeID: 1230, Quantity: 100, LocationID: stationA, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: officeID, TypeID: 27, Quantity: 1, LocationID: stationA, LocationType: "station", LocationFlag: "OfficeFolder"},
	}, now.Format(time.RFC3339))
	seedPipelineSupplySnapshot(t, f.q, other.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: officeID, TypeID: 27, Quantity: 1, LocationID: stationB, LocationType: "station", LocationFlag: "OfficeFolder"},
	}, now.Format(time.RFC3339))
	seedPipelineSupplySnapshot(t, f.q, other.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 84, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: other.CharacterID,
			Status: "active", Runs: 1, OutputLocationID: officeID, EndDate: "2027-01-02T03:04:05Z"},
	}, now.Format(time.RFC3339))
	tracer := attachPipelineAssetSnapshotTracer(t, f.app)
	pool, err := f.app.pipelineConvertedSupply(ctx, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Complete || len(pool.Jobs.ProductionLots) != 1 {
		t.Fatalf("converted supply complete=%v notes=%v lots=%+v", pool.Complete, pool.Notes, pool.Jobs.ProductionLots)
	}
	if got := pool.Jobs.ProductionLots[0].Lot.LocationID; got != stationB {
		t.Fatalf("job owner site = %d, want its own snapshot station %d", got, stationB)
	}
	if got := tracer.assets.Load(); got != 2 {
		t.Fatalf("asset snapshot reads = %d, want selected owner plus job owner fallback", got)
	}
}
