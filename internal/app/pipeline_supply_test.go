package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func seedPipelineSupplySDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
		 (1031,0,'Raw Materials'),(54,1031,'Standard Ores'),(518,54,'Veldspar')`,
		`INSERT INTO sde_types(type_id,name,group_id,market_group_id,published) VALUES
		 (1230,'Veldspar',18,518,1),(34,'Tritanium',18,0,1),
		 (501,'Widget Blueprint',0,0,1),(601,'Widget',0,0,1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (501,601,5,600,false)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (1230,100)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (1230,34,400)`,
		`INSERT INTO sde_stations(station_id,name,system_id) VALUES (60003760,'Jita IV - Moon 4',30000142)`,
	} {
		if _, err := app.pool.Exec(ctx, statement); err != nil {
			t.Fatalf("seed pipeline supply SDE: %v", err)
		}
	}
}

func seedPipelineSupplySnapshot(t *testing.T, q *db.Queries, characterID int64, kind string, payload any, fetchedAt string) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertSnapshot(context.Background(), db.UpsertSnapshotParams{
		CharacterID: characterID,
		Kind:        kind,
		Payload:     string(b),
		FetchedAt:   mustTime(fetchedAt),
		CachedUntil: mustNullTime("2999-01-01T00:00:00Z"),
	}); err != nil {
		t.Fatalf("seed pipeline supply snapshot %s: %v", kind, err)
	}
}

func pipelineSupplyTimeAgo(d time.Duration) string {
	return time.Now().UTC().Add(-d).Format(time.RFC3339)
}

func seedPipelineSupplyScopes(t *testing.T, app *Application, characterID int64, scopes string) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), `UPDATE characters SET scopes=$1 WHERE character_id=$2`, scopes, characterID); err != nil {
		t.Fatal(err)
	}
}

func seedPipelineSupplySettings(t *testing.T, app *Application, userID int64) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), `INSERT INTO pipeline_reprocessing_settings
		(user_id,ore_yield,scrap_yield,fee_fraction,ores,compressed_gas,ice,unrefined_reactions,moon_ores)
		VALUES($1,0.9,0.5,0,true,false,false,false,false)`, userID); err != nil {
		t.Fatal(err)
	}
}

func TestPipelineSupplySummarySeparatesAuthorizedPoolsAndConvertsOnce(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Hangar Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySettings(t, app, user.ID)
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7001, TypeID: 1230, Quantity: 250, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(5*time.Minute))
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 81, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 3, OutputLocationID: 60003760},
	}, pipelineSupplyTimeAgo(time.Minute))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}

	stock, err := app.pipelineSelectedStock(ctx, user.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stock.StockLots) != 1 {
		t.Fatalf("selected stock lots = %+v", stock.StockLots)
	}
	lot := stock.StockLots[0]
	if lot.LotID != 7001 || lot.OwnerKind != "character" || lot.OwnerID != ch.CharacterID ||
		lot.SiteID != 60003760 || lot.DivisionID != 0 || lot.TypeID != 1230 || lot.Quantity != 250 {
		t.Fatalf("stock lot identity = %+v", lot)
	}
	jobs, err := app.pipelineSelectedJobs(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.ProductionLots) != 1 {
		t.Fatalf("selected production lots = %+v", jobs.ProductionLots)
	}
	prod := jobs.ProductionLots[0]
	if prod.JobID != 81 || prod.OwnerKind != "character" || prod.OwnerID != ch.CharacterID ||
		prod.Lot.TypeID != 601 || prod.Lot.LocationID != 60003760 || prod.Lot.Kind != pipeline.Production ||
		prod.Lot.Quantity != 15 {
		t.Fatalf("production lot identity = %+v", prod)
	}

	pool, err := app.pipelineConvertedSupply(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Complete || len(pool.Lots) != 3 {
		t.Fatalf("verified converted pool = %+v", pool)
	}
	var stockLots, incomingLots int
	for _, lot := range pool.Lots {
		switch lot.Kind {
		case pipeline.Hangar:
			stockLots++
		case pipeline.Production:
			incomingLots++
		}
	}
	if stockLots != 2 || incomingLots != 1 {
		t.Fatalf("verified pool kinds stock=%d incoming=%d lots=%+v", stockLots, incomingLots, pool.Lots)
	}

	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 250 Veldspar at 90% ore yield becomes 720 Tritanium + 50 raw Veldspar;
	// three manufacturing runs yield 15 Widgets in the separate incoming pool.
	if !got.Complete || got.StockUnits != 770 || got.IncomingUnits != 15 {
		t.Fatalf("summary = %+v", got)
	}
	if got.StockUnits+got.IncomingUnits == got.StockUnits {
		t.Fatalf("pools were mixed: %+v", got)
	}
	for _, note := range got.Notes {
		if strings.Contains(note, "stale") || strings.Contains(note, "suppressed") || strings.Contains(note, "unavailable") {
			t.Fatalf("unexpected note on clean summary: %q", note)
		}
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummarySuppressesOverlapWithNewerAssets(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Overlap Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	jobAt := pipelineSupplyTimeAgo(2 * time.Minute)
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7002, TypeID: 34, Quantity: 5, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(time.Minute))
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 91, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 2, OutputLocationID: 60003760},
	}, jobAt)
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}

	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 5 || got.IncomingUnits != 0 {
		t.Fatalf("overlap summary = %+v", got)
	}
	found := false
	for _, note := range got.Notes {
		if strings.Contains(note, "overlaps newer selected assets") && strings.Contains(note, "suppressed") {
			found = true
		}
		if strings.Contains(note, "stale") {
			t.Fatalf("fresh overlap fixtures reported stale: %+v", got.Notes)
		}
	}
	if !found {
		t.Fatalf("overlap note missing: %+v", got.Notes)
	}
	if ids := app.takePriorityCharacters(); len(ids) != 1 || ids[0] != ch.CharacterID {
		t.Fatalf("worker refresh priority = %v, want [%d]", ids, ch.CharacterID)
	}
	if !app.activity.boosted(ch.CharacterID, esi.SnapIndustryJobs, mustTime(jobAt), time.Now().UTC()) {
		t.Fatal("worker freshness boost was not requested for the stale job source")
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("overlap summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummaryOverlapMatchesOwnerAtSameSite(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := seedCharacter(t, q, user.ID, fixtureCharA, "Owner A")
	b := seedCharacter(t, q, user.ID, fixtureCharB, "Owner B")
	seedPipelineSupplyScopes(t, app, a.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplyScopes(t, app, b.CharacterID, "esi-assets.read_assets.v1")
	// Both owners select the same station hangar. B's newer snapshot must not
	// suppress A's still-fresh incoming job.
	seedPipelineSupplySnapshot(t, q, a.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7101, TypeID: 34, Quantity: 7, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(4*time.Minute))
	seedPipelineSupplySnapshot(t, q, b.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7102, TypeID: 34, Quantity: 5, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(10*time.Second))
	seedPipelineSupplySnapshot(t, q, a.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 711, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: a.CharacterID,
			Status: "active", Runs: 2, OutputLocationID: 60003760},
	}, pipelineSupplyTimeAgo(2*time.Minute))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0),($1,'character',$3,60003760,0)`, user.ID, a.CharacterID, b.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, a.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || got.StockUnits != 12 || got.IncomingUnits != 10 {
		t.Fatalf("same-site owner separation summary = %+v", got)
	}
	if len(got.Notes) != 0 {
		t.Fatalf("same-site other owner caused notes: %+v", got.Notes)
	}
	if ids := app.takePriorityCharacters(); len(ids) != 0 {
		t.Fatalf("same-site other owner triggered refresh: %v", ids)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineJobAssetTimeMatchesOwnerKindAndSite(t *testing.T) {
	now := time.Now().UTC()
	jobAt := now.Add(-2 * time.Minute)
	ownOld := now.Add(-3 * time.Minute)
	otherNewer := now.Add(-time.Minute)
	job := pipelineSelectedJob{OwnerID: 42, SnapshotCorporate: false, FetchedAt: jobAt}
	stock := pipelineStockSnapshot{AssetTimes: map[pipelineAssetTimeKey]time.Time{
		{OwnerID: 42, Corporate: false, LocationID: 60003760, Division: 0}: ownOld,
		{OwnerID: 43, Corporate: false, LocationID: 60003760, Division: 0}: otherNewer,
		{OwnerID: 42, Corporate: true, LocationID: 60003760, Division: 3}:  otherNewer,
		{OwnerID: 42, Corporate: false, LocationID: 60003761, Division: 0}: otherNewer,
	}}
	at, ok := pipelineJobAssetTime(stock, job, 60003760)
	if !ok || !at.Equal(ownOld) || pipelineJobOverlapsNewerAssets(stock, job, 60003760) {
		t.Fatalf("matching owner/kind/site time=%v ok=%v overlap=%v", at, ok, pipelineJobOverlapsNewerAssets(stock, job, 60003760))
	}
	stock.AssetTimes[pipelineAssetTimeKey{OwnerID: 42, Corporate: false, LocationID: 60003760, Division: 0}] = otherNewer
	if !pipelineJobOverlapsNewerAssets(stock, job, 60003760) {
		t.Fatal("own newer asset time did not overlap")
	}
	corpJob := pipelineSelectedJob{OwnerID: 42, SnapshotCorporate: true, FetchedAt: jobAt}
	stock.AssetTimes[pipelineAssetTimeKey{OwnerID: 42, Corporate: true, LocationID: 60003760, Division: 3}] = ownOld
	if pipelineJobOverlapsNewerAssets(stock, corpJob, 60003760) {
		t.Fatal("corporate job overlapped older own asset record")
	}
	stock.AssetTimes[pipelineAssetTimeKey{OwnerID: 42, Corporate: true, LocationID: 60003760, Division: 3}] = otherNewer
	if !pipelineJobOverlapsNewerAssets(stock, corpJob, 60003760) {
		t.Fatal("corporate job did not overlap its own division site")
	}
}

func TestPipelineSupplySummaryFlagsDeliveryGapAndRejectsMismatch(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Delivery Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7003, TypeID: 34, Quantity: 5, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(10*time.Minute))
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 92, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "delivered", Runs: 2, OutputLocationID: 60003760, CompletedDate: pipelineSupplyTimeAgo(time.Minute)},
		{JobID: 93, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 999, InstallerID: ch.CharacterID,
			Status: "ready", Runs: 1, OutputLocationID: 60003760},
	}, pipelineSupplyTimeAgo(30*time.Second))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}

	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 5 || got.IncomingUnits != 0 {
		t.Fatalf("delivery/mismatch summary = %+v", got)
	}
	deliveryNote, mismatchNote := false, false
	for _, note := range got.Notes {
		if strings.Contains(note, "delivery may not yet be visible in assets") {
			deliveryNote = true
		}
		if strings.Contains(note, "production output is unavailable") {
			mismatchNote = true
		}
		if strings.Contains(note, "stale") {
			t.Fatalf("fresh delivery fixtures reported stale: %+v", got.Notes)
		}
	}
	if !deliveryNote || !mismatchNote {
		t.Fatalf("expected delivery and mismatch notes, got %+v", got.Notes)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummaryDeliveredOfficeUsesKnownFacilitySite(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Office Delivery Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7004, TypeID: 34, Quantity: 5, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(10*time.Minute))
	// OutputLocationID is an office item ID, not the station. FacilityID and
	// StationID independently identify the physical site.
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 96, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "delivered", Runs: 1, OutputLocationID: 987654321, FacilityID: 60003760, StationID: 60003760,
			CompletedDate: pipelineSupplyTimeAgo(time.Minute)},
	}, pipelineSupplyTimeAgo(30*time.Second))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 5 || got.IncomingUnits != 0 {
		t.Fatalf("office delivery summary = %+v", got)
	}
	found := false
	for _, note := range got.Notes {
		if strings.Contains(note, "delivery may not yet be visible in assets") {
			found = true
		}
	}
	if !found {
		t.Fatalf("office delivery note missing: %+v", got.Notes)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummaryStaleInputsKeepLastKnownCounts(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Stale Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7005, TypeID: 34, Quantity: 10, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(2*time.Hour))
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 97, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 2, OutputLocationID: 60003760},
	}, pipelineSupplyTimeAgo(10*time.Minute))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 10 || got.IncomingUnits != 10 {
		t.Fatalf("stale summary must keep last known counts: %+v", got)
	}
	notes := strings.Join(got.Notes, " | ")
	if !strings.Contains(notes, "asset snapshot is stale (older than 1 hour)") ||
		!strings.Contains(notes, "last known stock counts shown") ||
		!strings.Contains(notes, "job snapshot is stale (older than 5 minutes)") ||
		!strings.Contains(notes, "last known production counts shown") {
		t.Fatalf("stale notes missing: %+v", got.Notes)
	}
	if strings.Contains(notes, "suppressed") {
		t.Fatalf("stale inputs were suppressed rather than kept: %+v", got.Notes)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummaryIgnoresScienceAndTerminalHistoricalStaleness(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "History Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-industry.read_character_jobs.v1")
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 981, ActivityID: 8, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 1, OutputLocationID: 60003760},
		{JobID: 982, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "delivered", Runs: 2, OutputLocationID: 60003760, CompletedDate: pipelineSupplyTimeAgo(48 * time.Hour)},
		{JobID: 983, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "cancelled", Runs: 2, OutputLocationID: 60003760},
	}, pipelineSupplyTimeAgo(10*time.Minute))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || got.StockUnits != 0 || got.IncomingUnits != 0 {
		t.Fatalf("science/terminal history summary = %+v", got)
	}
	for _, note := range got.Notes {
		if strings.Contains(note, "stale") || strings.Contains(note, "unavailable") || strings.Contains(note, "paused") {
			t.Fatalf("science/terminal history produced noise note: %q", note)
		}
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummaryFlagsMissingPermission(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "No Scope Pilot")
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || got.StockUnits != 0 || got.IncomingUnits != 0 || len(got.Notes) == 0 {
		t.Fatalf("missing permission summary = %+v", got)
	}
	if !strings.Contains(strings.Join(got.Notes, " "), "unavailable") {
		t.Fatalf("missing permission note = %+v", got.Notes)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSupplySummaryJobOnlyCorpProductionWithoutAssets(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Corp Production Reader")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-industry.read_corporation_jobs.v1")
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		{JobID: 95, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 3, OutputLocationID: 60003760},
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'corporation',$2,$3)`, user.ID, fixtureCorpA, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || got.StockUnits != 0 || got.IncomingUnits != 15 {
		t.Fatalf("job-only corp summary = %+v", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("summary made %d live ESI calls", transport.calls.Load())
	}
}

func TestPipelineSelectedJobsNewestDeliveredSuppressesActiveLot(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Duplicate Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID,
		"esi-industry.read_character_jobs.v1 esi-industry.read_corporation_jobs.v1")
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 94, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 2, OutputLocationID: 60003760},
	}, pipelineSupplyTimeAgo(10*time.Minute))
	seedVerifiedCorpJobs(t, q, ch.CharacterID, fixtureCorpA, esi.IndustryJobs{
		{JobID: 94, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "delivered", Runs: 2, OutputLocationID: 60003760},
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2),($1,'corporation',$3,$2)`, user.ID, ch.CharacterID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	selected, err := app.pipelineSelectedJobs(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !selected.Complete || len(selected.Jobs) != 1 || selected.Jobs[0].Status != "delivered" ||
		len(selected.ProductionLots) != 0 {
		t.Fatalf("deduplicated production selection = %+v", selected)
	}
	got, err := app.PipelineSupplySummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.IncomingUnits != 0 || got.StockUnits != 0 {
		t.Fatalf("delivered duplicate counted: %+v", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("selection/summary made %d live ESI calls", transport.calls.Load())
	}
}
