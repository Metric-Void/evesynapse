package app

// Disposable PostgreSQL fixture for the Step 11 pipeline queue benchmarks.
//
// These helpers deliberately do not call pgtest.FreshDSN (which takes a
// *testing.T): a benchmark needs setup through testing.TB. They start their
// own throwaway embedded PostgreSQL server, migrate a fresh database with the
// production store.Open path, put a pgx QueryTracer on the application pool,
// and seed a realistic mixed pipeline queue through existing SDE/snapshot
// shapes. The benchmark file must be run with PGTEST_DSN unset; the fixture
// refuses to run when it is set so no existing database can be touched.
//
// The synthetic SDE is intentionally compact but has the same shape as the
// real capital-heavy data: 20 jobs, 5 targets per job (100 target rows, one
// capital hull target per job), capital trees with 40 components x 15
// subassemblies x 8 raw materials (641 blueprint nodes per hull, 649 product
// nodes), plus 100,000 selected asset rows and 1,000 unfinished ESI industry
// jobs. Facility selection uses the same stored Raitaru/Sotiyo rig/service
// rows as the Step 2/10 fixtures, so site resolution does real eligibility
// work.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexedwards/scs/pgxstore"
	"github.com/alexedwards/scs/v2"
	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"evesynapse/internal/app/industryfac"
	apppipelines "evesynapse/internal/app/pipelines"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
	"evesynapse/internal/store"
)

const (
	perfStationA = int64(60003760)
	perfStationB = int64(60003761)

	perfRegularHullBase   = int64(800000)
	perfRegularHullCount  = 80
	perfRegularBPBase     = int64(800100)
	perfRegularCompBase   = int64(801000)
	perfRegularCompCount  = 16
	perfRegularCompBPBase = int64(801100)
	perfRawBase           = int64(802000)
	perfRawCount          = 16
	perfCapitalHullBase   = int64(810000)
	perfCapitalHullCount  = 4
	perfCapitalBPBase     = int64(810100)
	perfCapitalCompBase   = int64(811000)
	perfCapitalCompBPBase = int64(811200)
	perfCapitalSubBase    = int64(812000)
	perfCapitalSubBPBase  = int64(815000)
	perfVeldsparType      = int64(1230)
	perfTritaniumType     = int64(34)

	perfCapitalComponents = 40
	perfCapitalSubs       = 15
	perfCapitalRaws       = 8
	perfRegularLines      = 1

	perfAssetTypeCount = perfRegularCompCount + perfRawCount + 16 + 1 // components, raws, some hulls, Veldspar
)

// perfQueryTracer is a pgx QueryTracer that counts statements and keeps a
// small SQL histogram. It is attached to both the pgxpool and database/sql
// handles so the benchmark's query-per-operation metric covers every
// application query, including session loading/saving and render-time shell
// queries.
type perfQueryTracer struct {
	queries atomic.Int64
	mu      sync.Mutex
	bySQL   map[string]int64
}

func newPerfQueryTracer() *perfQueryTracer {
	return &perfQueryTracer{bySQL: map[string]int64{}}
}

func (t *perfQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	t.queries.Add(1)
	if t.mu.TryLock() {
		key := perfNormalizeSQL(d.SQL)
		t.bySQL[key]++
		t.mu.Unlock()
	}
	return ctx
}

func (t *perfQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (t *perfQueryTracer) Count() int64 { return t.queries.Load() }

func (t *perfQueryTracer) Reset() {
	t.queries.Store(0)
	t.mu.Lock()
	t.bySQL = map[string]int64{}
	t.mu.Unlock()
}

func (t *perfQueryTracer) Snapshot() (int64, map[string]int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]int64, len(t.bySQL))
	for k, v := range t.bySQL {
		out[k] = v
	}
	return t.queries.Load(), out
}

// perfNormalizeSQL collapses whitespace and drops sqlc's generated leading
// comment so the histogram groups the same statement shape together.
func perfNormalizeSQL(raw string) string {
	out := make([]byte, 0, len(raw))
	space := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch c {
		case ' ', '\t', '\n', '\r':
			space = true
			continue
		}
		if space && len(out) > 0 {
			out = append(out, ' ')
		}
		space = false
		out = append(out, c)
	}
	s := string(out)
	if len(s) > 180 {
		s = s[:180] + "…"
	}
	return s
}

func perfAfterConnect(_ context.Context, c *pgx.Conn) error {
	c.TypeMap().RegisterType(&pgtype.Type{
		Name:  "timestamptz",
		OID:   pgtype.TimestamptzOID,
		Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
	})
	return nil
}

// perfUserFixture is one seeded account with a unique character, saved
// facilities, selected hangars, asset/job snapshots and a queue of jobs.
type perfUserFixture struct {
	name        string
	app         *Application
	tracer      *perfQueryTracer
	transport   *countingTransport
	userID      int64
	characterID int64
	cookie      *http.Cookie
	jobID       int64
	lastJobID   int64
	jobs        int
	targets     int
	capital     int
	handler     http.Handler
}

// perfEnv owns the disposable server, the traced application and all seeded
// fixture accounts used by the benchmark sub-runs.
type perfEnv struct {
	server    *embeddedpostgres.EmbeddedPostgres
	app       *Application
	tracer    *perfQueryTracer
	transport *countingTransport
	queries   *db.Queries
	users     map[string]*perfUserFixture
	cleanup   []func()
}

func perfRequireSafeEnvironment(tb testing.TB) {
	tb.Helper()
	if os.Getenv("PGTEST_DSN") != "" {
		tb.Fatal("pipeline queue perf benchmarks need a disposable embedded PostgreSQL; unset PGTEST_DSN")
	}
}

func perfStartEmbeddedPostgres(tb testing.TB) (string, func()) {
	tb.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("perf embedded postgres port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	runtimeDir := tb.TempDir()
	cfg := embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V16).
		Port(uint32(port)).
		Database("postgres").
		RuntimePath(runtimeDir).
		StartParameters(map[string]string{
			"fsync":              "off",
			"synchronous_commit": "off",
			"full_page_writes":   "off",
		})
	server := embeddedpostgres.NewDatabase(cfg)
	if err := server.Start(); err != nil {
		_ = server.Stop()
		_ = os.RemoveAll(runtimeDir)
		tb.Fatalf("start perf embedded postgres: %v", err)
	}
	stop := func() {
		_ = server.Stop()
		_ = os.RemoveAll(runtimeDir)
	}
	return fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%d/postgres?sslmode=disable", port), stop
}

// perfNewApplication migrates the disposable DSN through the production
// store.Open path and then builds an Application whose pool and SQL handle
// both carry tracer. setupCtx is not used after this call.
func perfNewApplication(tb testing.TB, dsn string, tracer *perfQueryTracer, transport *countingTransport) *Application {
	tb.Helper()
	ctx := context.Background()

	schemaConn, schemaPool, err := store.Open(ctx, dsn)
	if err != nil {
		tb.Fatalf("store.Open perf database: %v", err)
	}
	_ = schemaConn.Close()
	schemaPool.Close()

	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		tb.Fatalf("parse perf pool config: %v", err)
	}
	poolCfg.AfterConnect = perfAfterConnect
	poolCfg.ConnConfig.Tracer = tracer
	poolCfg.MaxConns = int32(store.DefaultPoolSize)
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		tb.Fatalf("open traced perf pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		tb.Fatalf("ping traced perf pool: %v", err)
	}

	sqlCfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		pool.Close()
		tb.Fatalf("parse perf sql config: %v", err)
	}
	sqlCfg.Tracer = tracer
	sqlDB := stdlib.OpenDB(*sqlCfg, stdlib.OptionAfterConnect(perfAfterConnect))
	store.SizePool(sqlDB, store.DefaultPoolSize)
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		pool.Close()
		tb.Fatalf("ping traced perf sql handle: %v", err)
	}

	queries := db.New(pool)
	sessionManager := scs.New()
	sessionManager.Store = pgxstore.New(pool)
	sessionManager.Lifetime = 24 * time.Hour
	sessionManager.Cookie.Name = "evesynapse_session"

	client := esi.New(&http.Client{Transport: transport}, queries,
		func(context.Context, db.Character) (string, error) { return "fixture", nil })
	client.RetryBackoffs = []time.Duration{0, 0}

	app := &Application{
		cfg:           Config{adminCharIDs: map[int64]bool{}, workerTiersOff: true},
		sessions:      sessionManager,
		queries:       queries,
		esi:           client,
		db:            sqlDB,
		pool:          pool,
		prices:        make(map[int64]esi.MarketPrice),
		priorityChars: make(map[int64]bool),
	}
	tb.Cleanup(func() {
		_ = sqlDB.Close()
		pool.Close()
	})
	return app
}

func perfNewEnv(tb testing.TB) *perfEnv {
	tb.Helper()
	perfRequireSafeEnvironment(tb)
	// Keep benchmark output machine-readable; the full router logs one INFO
	// line per request and the embedded server writes lifecycle lines to the
	// process logger.
	_ = logging.Setup("warn", "text", io.Discard)
	dsn, stopServer := perfStartEmbeddedPostgres(tb)
	tb.Cleanup(stopServer)

	env := &perfEnv{
		app:       nil,
		tracer:    newPerfQueryTracer(),
		transport: &countingTransport{},
		users:     map[string]*perfUserFixture{},
	}
	env.app = perfNewApplication(tb, dsn, env.tracer, env.transport)
	env.queries = db.New(env.app.pool)
	perfSeedReferenceSDE(tb, env.app)

	env.users["full"] = perfSeedUser(tb, env, perfUserSpec{
		name: "Perf Full 20 Jobs", characterID: 93100001,
		jobs: 20, targetsPerJob: 5, includeCapital: true,
		assetCount: 100000, esiJobCount: 1000, userID: 1,
	})
	env.users["jobs1"] = perfSeedUser(tb, env, perfUserSpec{
		name: "Perf Scaling 1 Job", characterID: 93100002,
		jobs: 1, targetsPerJob: 5, includeCapital: true,
		assetCount: 100000, esiJobCount: 1000, userID: 2,
	})
	env.users["jobs5"] = perfSeedUser(tb, env, perfUserSpec{
		name: "Perf Scaling 5 Jobs", characterID: 93100003,
		jobs: 5, targetsPerJob: 5, includeCapital: true,
		assetCount: 100000, esiJobCount: 1000, userID: 3,
	})
	env.users["shallow20"] = perfSeedUser(tb, env, perfUserSpec{
		name: "Perf Shallow 20 Jobs", characterID: 93100004,
		jobs: 20, targetsPerJob: 5, includeCapital: false,
		assetCount: 100000, esiJobCount: 1000, userID: 4,
	})
	return env
}

func (e *perfEnv) Close() {
	for i := len(e.cleanup) - 1; i >= 0; i-- {
		e.cleanup[i]()
	}
}

// perfUserSpec describes one fixture account's workload shape.
type perfUserSpec struct {
	name           string
	characterID    int64
	userID         int64 // deterministic ordering hint only; real IDs come from users
	jobs           int
	targetsPerJob  int
	includeCapital bool
	assetCount     int
	esiJobCount    int
}

// perfSeedReferenceSDE installs the shared facility/rig/service SDE rows from
// the Step 2/10 fixtures plus this benchmark's synthetic production trees.
func perfSeedReferenceSDE(tb testing.TB, app *Application) {
	tb.Helper()
	ctx := context.Background()
	const facilitySDE = `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1404,'Engineering Complex',65),(1406,'Refinery',65),
		(1415,'Structure Engineering Service Module',66),(1322,'Structure Resource Processing Service Module',66),
		(1824,'Structure Engineering Rig M - Basic Small Ship ME',66),
		(1830,'Structure Engineering Rig M - Advanced Small Ship ME',66),
		(1934,'Structure Composite Reactor Rig M - ME',66),(1936,'Structure Hybrid Reactor Rig M - ME',66),
		(25,'Frigate',6),(324,'Assault Frigate',6),(547,'Carrier',6),(30,'Titan',6),
		(428,'Intermediate Materials',4),(429,'Composite',4),(4932,'Unrefined Mineral',4),
		(974,'Hybrid Polymers',4),(712,'Biochemical Material',4),(4096,'Molecular-Forged Materials',4);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35826,'Azbel',1404,1),(35827,'Sotiyo',1404,1),
		(35835,'Athanor',1406,1),(35836,'Tatara',1406,1),
		(37154,'Standup M-Set Basic Small Ship Manufacturing Material Efficiency I',1824,1),
		(43855,'Standup M-Set Advanced Small Ship Manufacturing Material Efficiency I',1830,1),
		(46486,'Standup M-Set Composite Reactor Material Efficiency I',1934,1),
		(46490,'Standup M-Set Hybrid Reactor Material Efficiency I',1936,1),
		(35878,'Standup Manufacturing Plant I',1415,1),(35881,'Standup Capital Shipyard I',1415,1),
		(35877,'Standup Supercapital Shipyard I',1415,1),
		(45537,'Standup Composite Reactor I',1322,1),
		(45538,'Standup Hybrid Reactor I',1322,1),
		(45539,'Standup Biochemical Reactor I',1322,1),
		(587,'Rifter',25,1),(11400,'Jaguar',324,1),(23757,'Archon',547,1),(11567,'Avatar',30,1),
		(900003,'Composite Product',429,1);
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		(1137,'rigSlots',0),(1547,'rigSize',0),(1132,'upgradeCapacity',0),
		(1153,'upgradeCost',0),(1544,'maxGroupFitted',0),(1298,'canFitShipGroup01',0),
		(1299,'canFitShipGroup02',0),(1300,'canFitShipGroup03',0),
		(1302,'canFitShipType1',0),(1303,'canFitShipType2',0),
		(2600,'strEngMatBonus',1),(2601,'strEngCostBonus',1),(2602,'strEngTimeBonus',1),
		(2721,'strReactionTimeMultiplier',1),(2718,'reactionCompMatMultiplier',0),
		(2056,'serviceSlots',0),(48,'cpuOutput',0),(11,'powerOutput',0),
		(30,'power',0),(50,'cpu',0),(2431,'maxTypeFitted',0),
		(1970,'disallowInHighSec',0),(1074,'disallowInEmpireSpace',0),(2581,'onlineMaxSecurityClass',2),
		(2355,'hiSecModifier',1),(2356,'lowSecModifier',1),(2357,'nullSecModifier',1),
		(1595,'requiresIHubUpgrade',0),(5688,'requiresSovHubUpgrade',0),
		(2594,'attributeEngRigMatBonus',0),(2714,'RefRigMatBonus',0);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,1137,3),(35825,1547,2),(35825,1132,400),(35825,2600,0.99),(35825,2601,0.97),(35825,2602,0.85),(35825,2056,3),(35825,48,12000),(35825,11,800000),
		(35826,1137,3),(35826,1547,3),(35826,1132,400),(35826,2600,0.99),(35826,2601,0.96),(35826,2602,0.8),(35826,2056,5),(35826,48,22000),(35826,11,1800000),
		(35827,1137,3),(35827,1547,4),(35827,1132,400),(35827,2600,0.99),(35827,2601,0.95),(35827,2602,0.7),(35827,2056,6),(35827,48,38000),(35827,11,3000000),(35827,1970,1),
		(35835,1137,3),(35835,1547,2),(35835,1132,400),(35835,2056,3),(35835,48,14000),(35835,11,900000),
		(35836,1137,3),(35836,1547,3),(35836,1132,400),(35836,2056,5),(35836,48,29000),(35836,11,2200000),(35836,2721,0.75),
		(37154,1547,2),(37154,1153,100),(37154,1544,1),(37154,1298,1657),(37154,1299,1404),(37154,1300,1406),(37154,2594,-2),(37154,2355,1),(37154,2356,1.9),(37154,2357,2.1),
		(43855,1547,2),(43855,1153,100),(43855,1544,1),(43855,1298,1657),(43855,1299,1404),(43855,1300,1406),(43855,2594,-2),(43855,2355,1),(43855,2356,1.9),(43855,2357,2.1),
		(46486,1547,2),(46486,1153,100),(46486,1544,1),(46486,1300,1406),(46486,1970,1),(46486,2356,1),(46486,2357,1.1),(46486,2714,-2),
		(46490,1547,2),(46490,1153,100),(46490,1544,1),(46490,1300,1406),(46490,1970,1),(46490,2356,1),(46490,2357,1.1),(46490,2714,-2),
		(35878,30,60000),(35878,50,300),(35878,1298,1657),(35878,1299,1404),(35878,1300,1406),(35878,2431,1),
		(35881,30,80000),(35881,50,600),(35881,1302,35827),(35881,1303,35826),(35881,1970,1),(35881,2581,1),(35881,2431,1),
		(35877,30,120000),(35877,50,1000),(35877,1302,35827),(35877,1074,1),(35877,2581,1),(35877,2431,1),(35877,1595,2009),(35877,5688,81623),
		(45537,30,40000),(45537,50,200),(45537,1298,1406),(45537,1970,1),(45537,2581,1),(45537,2431,1),
		(45538,30,40000),(45538,50,200),(45538,1298,1406),(45538,1970,1),(45538,2581,1),(45538,2431,1),
		(45539,30,40000),(45539,50,200),(45539,1298,1406),(45539,1970,1),(45539,2581,1),(45539,2431,1);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES
		(37154,2663),(37154,6812),(37154,6842),
		(43855,2663),(43855,6818),(43855,6842),
		(46486,2663),(46486,6973),(46486,6976),
		(46490,2663),(46490,6970),(46490,6976),
		(35878,6306),(35881,6306),(35877,6306),
		(45537,6306),(45538,6306),(45539,6306);
		INSERT INTO sde_effects(effect_id,name) VALUES
		(2663,'rigSlot'),(6306,'serviceSlot'),
		(6812,'rigSmallshipManufactureMaterialBonus'),(6818,'rigAdvSmshipManufactureMaterialBonus'),
		(6842,'structureEngineeringRigSecurityModification'),
		(6970,'rigReactionHybMatBonus'),(6973,'rigReactionCompMatBonus'),
		(6976,'structureReactionRigSecurityModification');
		INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES
		(6812,'structureID','ItemModifier',2544,2594,6),
		(6818,'structureID','ItemModifier',2550,2594,6),
		(6842,'itemID','ItemModifier',2593,2358,4),(6842,'itemID','ItemModifier',2594,2358,4),
		(6842,'itemID','ItemModifier',2595,2358,4),(6842,'itemID','ItemModifier',2653,2358,4),
		(6970,'structureID','ItemModifier',2716,2714,6),
		(6973,'structureID','ItemModifier',2718,2714,6),
		(6976,'itemID','ItemModifier',2713,2358,4),(6976,'itemID','ItemModifier',2714,2358,4);
		INSERT INTO sde_industry_filters(filter_id,name) VALUES
		(5,'Small T1 Ships'),(6,'Small T2 Ships'),(16,'Hybrid Reactions'),
		(17,'Biochemical Reactions'),(18,'Composite Reactions');
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES
		(5,'group',25),(6,'group',324),(16,'group',974),(17,'group',712),(17,'group',4096),
		(18,'group',428),(18,'group',429),(18,'group',4932);
		INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES
		(37154,'manufacturing','material',2544,5),(43855,'manufacturing','material',2550,6),
		(46486,'reaction','material',2718,18),(46490,'reaction','material',2716,16);
		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES
		(175,1,'Structure Basic Manufacturing',1,1),(176,1,'Structure Capital Shipyard',1,1),
		(177,1,'Structure Supercapital Shipyard',1,1),
		(182,9,'Standup Composite Reactor',1,1),(183,9,'Standup Hybrid Reactor',1,1),
		(184,9,'Standup Biochemical Reactor',1,1);
		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES
		(35878,175),(35881,176),(35877,176),(35877,177),
		(45537,182),(45538,183),(45539,184);
		INSERT INTO sde_industry_line_details(line_id,member_kind,member_id) VALUES
		(175,'group',25),(175,'group',324),(176,'group',547),(177,'group',30),(177,'group',547),
		(182,'group',428),(182,'group',429),(182,'group',4932),
		(183,'group',974),(184,'group',712),(184,'group',4096);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30000142,'Jita',10000002,0.9),(30002813,'Lowsec',10000002,0.3),
		(30004759,'Nullsec',10000060,-0.4),(31000001,'J123456',10000019,-1)`
	if _, err := app.pool.Exec(ctx, facilitySDE); err != nil {
		tb.Fatalf("seed perf facility SDE: %v", err)
	}

	// This benchmark's extra reference rows: a component/raw material group
	// that manufacturing services can make, market groups for an ore conversion
	// path, and the two selected stations.
	const extraSDE = `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(18,'Mineral',4),(2001,'Manufactured Component',4),(2002,'Synthetic Raw Material',4)
		ON CONFLICT (group_id) DO NOTHING;
		INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
		(1031,0,'Raw Materials'),(54,1031,'Standard Ores'),(518,54,'Veldspar')
		ON CONFLICT (market_group_id) DO NOTHING;
		INSERT INTO sde_type_physics(type_id,volume,portion_size) VALUES
		(1230,0.01,100),(34,0.01,0)
		ON CONFLICT (type_id) DO UPDATE SET volume=EXCLUDED.volume,portion_size=EXCLUDED.portion_size;
		INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (1230,34,400)
		ON CONFLICT (type_id,material_type_id) DO UPDATE SET quantity=EXCLUDED.quantity;
		INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES (5,'group',2001)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_industry_line_details(line_id,member_kind,member_id) VALUES
		(175,'group',2001),(176,'group',2001)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_stations(station_id,name,system_id) VALUES
		(60003760,'Jita IV - Moon 4 - Caldari Navy Assembly Plant',30000142),
		(60003761,'Jita IV - Moon 5 - Caldari Navy Assembly Plant',30000142)
		ON CONFLICT (station_id) DO UPDATE SET name=EXCLUDED.name,system_id=EXCLUDED.system_id`
	if _, err := app.pool.Exec(ctx, extraSDE); err != nil {
		tb.Fatalf("seed perf extra SDE: %v", err)
	}

	perfSeedSyntheticTypes(tb, app)
}

// perfSeedSyntheticTypes bulk-loads the regular and capital blueprint trees.
// The capital shape mirrors seedCapSDE (40 components x 15 subassemblies x 8
// raws = 641 blueprints / 649 product nodes) but stays below the pipeline's
// 2000-product-node limit. Four distinct capital hulls are seeded so two jobs
// rarely share the same tree; each job uses only one of them.
func perfSeedSyntheticTypes(tb testing.TB, app *Application) {
	tb.Helper()
	ctx := context.Background()

	type typeRow struct {
		id        int64
		name      string
		groupID   int64
		published int64
	}
	type bpRow struct {
		id, product, quantity, seconds int64
		reaction                       bool
	}
	type matRow struct {
		bp, material, quantity int64
	}
	type physicsRow struct {
		id      int64
		volume  float64
		portion int64
	}

	var types []typeRow
	var bps []bpRow
	var mats []matRow
	var physics []physicsRow

	addProduct := func(id int64, name string, groupID int64, volume float64) {
		types = append(types, typeRow{id: id, name: name, groupID: groupID, published: 1})
		physics = append(physics, physicsRow{id: id, volume: volume})
	}
	addBlueprint := func(bpID, productID, quantity, seconds int64, productName string) {
		types = append(types, typeRow{id: bpID, name: productName + " Blueprint", groupID: 0, published: 1})
		bps = append(bps, bpRow{id: bpID, product: productID, quantity: quantity, seconds: seconds})
	}
	addMaterial := func(bpID, materialID, quantity int64) {
		mats = append(mats, matRow{bp: bpID, material: materialID, quantity: quantity})
	}

	for i := 0; i < perfRawCount; i++ {
		addProduct(perfRawBase+int64(i), fmt.Sprintf("Perf Raw Material %02d", i), 2002, 0.1)
	}
	for c := 0; c < perfRegularCompCount; c++ {
		addProduct(perfRegularCompBase+int64(c), fmt.Sprintf("Perf Regular Component %02d", c), 2001, 100)
		compBP := perfRegularCompBPBase + int64(c)
		addBlueprint(compBP, perfRegularCompBase+int64(c), 1, 120, fmt.Sprintf("Perf Regular Component %02d", c))
		for k := 0; k < 3; k++ {
			addMaterial(compBP, perfRawBase+int64((c*3+k)%perfRawCount), 10)
		}
	}
	for h := 0; h < perfCapitalHullCount; h++ {
		hullID := perfCapitalHullBase + int64(h)
		hullBP := perfCapitalBPBase + int64(h)
		addProduct(hullID, fmt.Sprintf("Perf Capital Hull %d", h), 547, 50000)
		addBlueprint(hullBP, hullID, 1, 3600, fmt.Sprintf("Perf Capital Hull %d", h))
		for i := 0; i < perfCapitalComponents; i++ {
			compID := perfCapitalCompBase + int64(h*perfCapitalComponents+i)
			compBP := perfCapitalCompBPBase + int64(h*perfCapitalComponents+i)
			addMaterial(hullBP, compID, 1)
			addProduct(compID, fmt.Sprintf("Perf Capital Component %d-%02d", h, i), 2001, 500)
			addBlueprint(compBP, compID, 1, 600, fmt.Sprintf("Perf Capital Component %d-%02d", h, i))
			for j := 0; j < perfCapitalSubs; j++ {
				subID := perfCapitalSubBase + int64(h*perfCapitalComponents*perfCapitalSubs+i*perfCapitalSubs+j)
				subBP := perfCapitalSubBPBase + int64(h*perfCapitalComponents*perfCapitalSubs+i*perfCapitalSubs+j)
				addMaterial(compBP, subID, 1)
				addProduct(subID, fmt.Sprintf("Perf Capital Subassembly %d-%02d-%02d", h, i, j), 2001, 50)
				addBlueprint(subBP, subID, 1, 60, fmt.Sprintf("Perf Capital Subassembly %d-%02d-%02d", h, i, j))
				for k := 0; k < perfCapitalRaws; k++ {
					addMaterial(subBP, perfRawBase+int64((i*15+j+k*2)%perfRawCount), 10)
				}
			}
		}
	}
	for i := 0; i < perfRegularHullCount; i++ {
		hullID := perfRegularHullBase + int64(i)
		hullBP := perfRegularBPBase + int64(i)
		addProduct(hullID, fmt.Sprintf("Perf Regular Hull %02d", i), 25, 2500)
		addBlueprint(hullBP, hullID, 1, 600, fmt.Sprintf("Perf Regular Hull %02d", i))
		for k := 0; k < 2; k++ {
			addMaterial(hullBP, perfRegularCompBase+int64((i*2+k)%perfRegularCompCount), int64(4+k))
		}
	}

	copyTypes := make([][]any, 0, len(types))
	for _, row := range types {
		copyTypes = append(copyTypes, []any{row.id, row.name, row.groupID, int64(0), row.published})
	}
	if _, err := app.pool.CopyFrom(ctx, pgx.Identifier{"sde_types"},
		[]string{"type_id", "name", "group_id", "market_group_id", "published"},
		pgx.CopyFromRows(copyTypes)); err != nil {
		tb.Fatalf("copy perf sde_types: %v", err)
	}
	copyBPs := make([][]any, 0, len(bps))
	for _, row := range bps {
		copyBPs = append(copyBPs, []any{row.id, row.product, row.quantity, row.seconds, row.reaction})
	}
	if _, err := app.pool.CopyFrom(ctx, pgx.Identifier{"sde_blueprints"},
		[]string{"blueprint_type_id", "product_type_id", "product_quantity", "manufacturing_time_seconds", "is_reaction"},
		pgx.CopyFromRows(copyBPs)); err != nil {
		tb.Fatalf("copy perf sde_blueprints: %v", err)
	}
	copyMats := make([][]any, 0, len(mats))
	for _, row := range mats {
		copyMats = append(copyMats, []any{row.bp, row.material, row.quantity})
	}
	if _, err := app.pool.CopyFrom(ctx, pgx.Identifier{"sde_blueprint_materials"},
		[]string{"blueprint_type_id", "material_type_id", "quantity"},
		pgx.CopyFromRows(copyMats)); err != nil {
		tb.Fatalf("copy perf sde_blueprint_materials: %v", err)
	}
	copyPhysics := make([][]any, 0, len(physics))
	for _, row := range physics {
		copyPhysics = append(copyPhysics, []any{row.id, row.volume, row.portion})
	}
	if _, err := app.pool.CopyFrom(ctx, pgx.Identifier{"sde_type_physics"},
		[]string{"type_id", "volume", "portion_size"},
		pgx.CopyFromRows(copyPhysics)); err != nil {
		tb.Fatalf("copy perf sde_type_physics: %v", err)
	}

	// Seed the station market quotes so the Purchase/Plan science rows carry
	// real prices instead of rendering as unavailable.
	nowText := time.Now().UTC().Format(time.RFC3339)
	if _, err := app.pool.Exec(ctx, `INSERT INTO market_station_stats
		(location_id,region_id,type_id,best_sell,best_buy,updated_at)
		SELECT $1,$2,type_id,
		       CASE WHEN type_id < 802000 THEN 1000 WHEN type_id < 810000 THEN 1000000 ELSE 100000000 END,
		       CASE WHEN type_id < 802000 THEN 900 WHEN type_id < 810000 THEN 900000 ELSE 90000000 END,
		       $3
		FROM sde_types
		WHERE type_id BETWEEN 800000 AND 817500
		ON CONFLICT (location_id,type_id) DO UPDATE SET
			best_sell=EXCLUDED.best_sell,best_buy=EXCLUDED.best_buy,updated_at=EXCLUDED.updated_at`,
		perfStationA, 10000002, nowText); err != nil {
		tb.Fatalf("seed perf market quotes: %v", err)
	}
}

func perfSeedUser(tb testing.TB, env *perfEnv, spec perfUserSpec) *perfUserFixture {
	tb.Helper()
	ctx := context.Background()
	app := env.app
	user, err := env.queries.CreateUser(ctx)
	if err != nil {
		tb.Fatalf("create perf user %s: %v", spec.name, err)
	}
	farFuture := time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)
	ch, err := env.queries.UpsertCharacter(ctx, db.UpsertCharacterParams{
		CharacterID: spec.characterID, UserID: user.ID, Name: spec.name + " Pilot",
		AccessToken: "fixture", RefreshToken: "fixture",
		TokenExpiry: sql.NullTime{Time: farFuture, Valid: true}, LinkState: "ok",
	})
	if err != nil {
		tb.Fatalf("create perf character %d: %v", spec.characterID, err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes=$1 WHERE character_id=$2`,
		"esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1", ch.CharacterID); err != nil {
		tb.Fatalf("set perf scopes: %v", err)
	}

	perfSeedFacilities(tb, env, user.ID)
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,$3,0),($1,'character',$2,$4,0)`,
		user.ID, ch.CharacterID, perfStationA, perfStationB); err != nil {
		tb.Fatalf("seed perf hangar sources: %v", err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		tb.Fatalf("seed perf job sources: %v", err)
	}
	if err := (pipeline.Store{Pool: app.pool}).SaveReprocessingSettings(ctx, user.ID,
		pipeline.ReprocessingSettings{OreYield: 0.9, ScrapYield: 0.5, Ores: true}); err != nil {
		tb.Fatalf("seed perf reprocessing settings: %v", err)
	}

	perfSeedAssetSnapshot(tb, env, user.ID, ch.CharacterID, spec.assetCount)
	perfSeedJobSnapshot(tb, env, user.ID, ch.CharacterID, spec.esiJobCount)

	store := pipeline.Store{Pool: app.pool, ResolveSite: apppipelines.ResolveSite}
	jobID, jobs, targets, capitals := perfSeedQueue(tb, env, store, user.ID, spec)
	_, listedJobs, err := store.List(ctx, user.ID)
	if err != nil {
		tb.Fatalf("list perf queue for %s: %v", spec.name, err)
	}
	if len(listedJobs) != spec.jobs || listedJobs[0].ID != jobID {
		tb.Fatalf("perf queue for %s = %d jobs (first %d), want %d jobs (first %d)",
			spec.name, len(listedJobs), listedJobs[0].ID, spec.jobs, jobID)
	}
	lastJobID := listedJobs[len(listedJobs)-1].ID
	cookie := perfSessionCookie(tb, app, user.ID, ch.CharacterID, ch.Name)
	handler := app.Handler()
	return &perfUserFixture{
		name: spec.name, app: app, tracer: env.tracer, transport: env.transport,
		userID: user.ID, characterID: ch.CharacterID, cookie: cookie,
		jobID: jobID, lastJobID: lastJobID, jobs: jobs, targets: targets, capital: capitals, handler: handler,
	}
}

func perfSeedFacilities(tb testing.TB, env *perfEnv, userID int64) {
	tb.Helper()
	// A high-sec Raitaru makes regular hulls/components. Two low-sec capital
	// capable structures make the automatic site ranking and picker options
	// non-trivial for the capital tree and its components.
	regularRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	perfInsertFacility(tb, env, userID, "Perf Raitaru Jita", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", true, true, regularRig, []int64{35878}, true)
	perfInsertFacility(tb, env, userID, "Perf Sotiyo Lowsec", selectionLowsec,
		industryfac.SotiyoTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35881}, true)
	perfInsertFacility(tb, env, userID, "Perf Azbel Lowsec", selectionLowsec,
		industryfac.AzbelTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35881}, true)
}

func perfInsertFacility(tb testing.TB, env *perfEnv, userID int64, name string, systemID, hullID int64,
	activity string, isDefault, eligibleAuto bool, rigs []industryfac.FittedRig, services []int64, assumedServices bool) int64 {
	tb.Helper()
	ctx := context.Background()
	var id int64
	if err := env.app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity,is_default,eligible_for_auto)
		VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		userID, name, systemID, hullID, activity, isDefault, eligibleAuto).Scan(&id); err != nil {
		tb.Fatalf("insert perf facility %s: %v", name, err)
	}
	tx, err := env.app.pool.Begin(ctx)
	if err != nil {
		tb.Fatalf("begin perf facility %s: %v", name, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if rigs != nil {
		if err := industryfac.SaveExactRigFit(ctx, tx, userID, id, rigs); err != nil {
			tb.Fatalf("save perf rigs for %s: %v", name, err)
		}
	}
	if assumedServices {
		if err := industryfac.SaveAssumedServices(ctx, tx, userID, id, services); err != nil {
			tb.Fatalf("save perf services for %s: %v", name, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		tb.Fatalf("commit perf facility %s: %v", name, err)
	}
	return id
}

func perfAssetTypes() []int64 {
	types := make([]int64, 0, perfAssetTypeCount)
	for i := 0; i < perfRegularCompCount; i++ {
		types = append(types, perfRegularCompBase+int64(i))
	}
	for i := 0; i < perfRawCount; i++ {
		types = append(types, perfRawBase+int64(i))
	}
	for i := 0; i < 16; i++ {
		types = append(types, perfRegularHullBase+int64(i))
	}
	types = append(types, perfVeldsparType)
	return types
}

func perfSeedAssetSnapshot(tb testing.TB, env *perfEnv, userID, characterID int64, count int) {
	tb.Helper()
	ctx := context.Background()
	assetTypes := perfAssetTypes()
	assets := make([]esi.Asset, 0, count)
	for i := 0; i < count; i++ {
		location := perfStationA
		if i%2 == 1 {
			location = perfStationB
		}
		typeID := assetTypes[i%len(assetTypes)]
		quantity := int64(10 + (i*7)%491)
		if i%10 == 0 {
			// Every tenth asset is a Veldspar stack, exercising the
			// reprocessing conversion path (each stack is a complete portion
			// multiple so it converts cleanly).
			typeID = perfVeldsparType
			quantity = int64(100 * (1 + i%5))
		}
		assets = append(assets, esi.Asset{
			ItemID: int64(100_000_000) + characterID*1_000_000 + int64(i), TypeID: typeID, Quantity: quantity,
			LocationID: location, LocationType: "station", LocationFlag: "Hangar",
		})
	}
	payload, err := json.Marshal(assets)
	if err != nil {
		tb.Fatalf("marshal perf assets: %v", err)
	}
	now := time.Now().UTC()
	if err := env.queries.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: characterID, Kind: esi.SnapAssets, Payload: string(payload),
		FetchedAt: now, CachedUntil: sql.NullTime{Time: time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
	}); err != nil {
		tb.Fatalf("upsert perf asset snapshot (%d rows, %d bytes): %v", count, len(payload), err)
	}
}

func perfSeedJobSnapshot(tb testing.TB, env *perfEnv, userID, characterID int64, count int) {
	tb.Helper()
	ctx := context.Background()
	jobs := make([]esi.IndustryJob, 0, count)
	now := time.Now().UTC()
	for i := 0; i < count; i++ {
		compIndex := i % perfRegularCompCount
		blueprintID := perfRegularCompBPBase + int64(compIndex)
		productID := perfRegularCompBase + int64(compIndex)
		output := perfStationA
		if i%3 == 0 {
			output = perfStationB
		}
		status := "active"
		switch i % 7 {
		case 5:
			status = "ready"
		case 6:
			status = "paused"
		}
		jobs = append(jobs, esi.IndustryJob{
			JobID: int64(700_000_000) + int64(i), ActivityID: 1,
			BlueprintTypeID: blueprintID, ProductTypeID: productID,
			InstallerID: characterID, FacilityID: output, OutputLocationID: output,
			Runs: int64(1 + i%5), Status: status,
			StartDate: now.Add(-time.Duration(i+1) * time.Second).Format(time.RFC3339),
			EndDate:   now.Add(time.Duration(i+1) * time.Minute).Format(time.RFC3339),
		})
	}
	payload, err := json.Marshal(jobs)
	if err != nil {
		tb.Fatalf("marshal perf ESI jobs: %v", err)
	}
	if err := env.queries.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: characterID, Kind: esi.SnapIndustryJobs, Payload: string(payload),
		FetchedAt: now, CachedUntil: sql.NullTime{Time: time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
	}); err != nil {
		tb.Fatalf("upsert perf ESI job snapshot (%d rows, %d bytes): %v", count, len(payload), err)
	}
}

// perfRegularTarget returns the target identity for one of the 80 shallow
// regular hulls (a root plus two shared components plus raw leaves).
func perfRegularTarget(i int) (productID, recipeID int64) {
	i %= perfRegularHullCount
	return perfRegularHullBase + int64(i), perfRegularBPBase + int64(i)
}

func perfCapitalTarget(h int) (productID, recipeID int64) {
	h %= perfCapitalHullCount
	return perfCapitalHullBase + int64(h), perfCapitalBPBase + int64(h)
}

// perfCopiedDefaults builds the job's copied blueprint-default snapshot. Make
// is set for every blueprint in the job's closure so the capital tree expands
// through all 40 x 15 x 8 levels; MaxRunsPerLine/ME/TE mirror a real saved
// blueprint default rather than zero fallbacks.
func perfCopiedDefaults(tb testing.TB, capitalHull int, regularTargets []int) json.RawMessage {
	tb.Helper()
	seen := map[int64]bool{}
	var recipes []int64
	add := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			recipes = append(recipes, id)
		}
	}
	for _, i := range regularTargets {
		i %= perfRegularHullCount
		add(perfRegularBPBase + int64(i))
		for k := 0; k < 2; k++ {
			add(perfRegularCompBPBase + int64((i*2+k)%perfRegularCompCount))
		}
	}
	if capitalHull >= 0 {
		h := capitalHull % perfCapitalHullCount
		add(perfCapitalBPBase + int64(h))
		for i := 0; i < perfCapitalComponents; i++ {
			add(perfCapitalCompBPBase + int64(h*perfCapitalComponents+i))
		}
		for j := 0; j < perfCapitalComponents*perfCapitalSubs; j++ {
			add(perfCapitalSubBPBase + int64(h*perfCapitalComponents*perfCapitalSubs+j))
		}
	}
	sort.Slice(recipes, func(i, j int) bool { return recipes[i] < recipes[j] })
	defaults := make([]pipeline.BlueprintDefault, 0, len(recipes))
	for _, id := range recipes {
		defaults = append(defaults, pipeline.BlueprintDefault{
			RecipeKind: "blueprint", RecipeID: id, MakeProduct: true,
			MaterialEfficiency: 8, TimeEfficiency: 12, MaxRunsPerLine: 1000,
		})
	}
	raw, err := json.Marshal(struct {
		Blueprints []pipeline.BlueprintDefault `json:"blueprints"`
	}{Blueprints: defaults})
	if err != nil {
		tb.Fatalf("marshal perf copied defaults: %v", err)
	}
	return raw
}

// perfSeedQueue creates the account's ordered pipeline jobs. For the full
// mixed queue this is 20 jobs x 5 targets = 100 target rows, one capital hull
// per job, with alternating build_new/stock_target modes.
func perfSeedQueue(tb testing.TB, env *perfEnv, store pipeline.Store, userID int64, spec perfUserSpec) (jobID int64, jobs, targets, capitals int) {
	tb.Helper()
	ctx := context.Background()
	targets = spec.jobs * spec.targetsPerJob
	if spec.includeCapital {
		capitals = spec.jobs
	}
	for j := 0; j < spec.jobs; j++ {
		var targetsForJob []pipeline.Target
		var regularTargets []int
		capitalHull := -1
		if spec.includeCapital {
			productID, recipeID := perfCapitalTarget(j)
			capitalHull = j % perfCapitalHullCount
			targetsForJob = append(targetsForJob, pipeline.Target{
				ProductID: productID, RecipeKind: "blueprint", RecipeID: recipeID,
				RunsPerLine: 1, Lines: perfRegularLines,
			})
		}
		regularCount := spec.targetsPerJob
		if spec.includeCapital {
			regularCount--
		}
		for k := 0; k < regularCount; k++ {
			idx := (j*regularCount + k) % perfRegularHullCount
			productID, recipeID := perfRegularTarget(idx)
			regularTargets = append(regularTargets, idx)
			runs := int64(1 + (j+k)%3)
			lines := int64(1 + (j+k)%2)
			targetsForJob = append(targetsForJob, pipeline.Target{
				ProductID: productID, RecipeKind: "blueprint", RecipeID: recipeID,
				RunsPerLine: runs, Lines: lines,
			})
		}
		mode := pipeline.ProjectionModeBuildNew
		if j%5 == 4 {
			mode = pipeline.ProjectionModeStockTarget
		}
		rev, _, err := store.List(ctx, userID)
		if err != nil {
			tb.Fatalf("list perf queue before job %d: %v", j, err)
		}
		id, err := store.Create(ctx, userID, rev, pipeline.Definition{
			Name: fmt.Sprintf("Perf job %02d", j+1), Mode: mode,
			Defaults: perfCopiedDefaults(tb, capitalHull, regularTargets),
			Targets:  targetsForJob,
		})
		if err != nil {
			tb.Fatalf("create perf job %d: %v", j, err)
		}
		if jobID == 0 {
			jobID = id
		}
	}
	return jobID, spec.jobs, targets, capitals
}

func perfSessionCookie(tb testing.TB, app *Application, userID, characterID int64, name string) *http.Cookie {
	tb.Helper()
	ctx, err := app.sessions.Load(context.Background(), "")
	if err != nil {
		tb.Fatalf("perf session load: %v", err)
	}
	app.sessions.Put(ctx, sessionAuthenticated, true)
	app.sessions.Put(ctx, sessionUserID, int(userID))
	putSessionCharID(app.sessions, ctx, characterID)
	app.sessions.Put(ctx, sessionCharacterName, name)
	token, _, err := app.sessions.Commit(ctx)
	if err != nil {
		tb.Fatalf("perf session commit: %v", err)
	}
	return &http.Cookie{Name: "evesynapse_session", Value: token, Path: "/"}
}
