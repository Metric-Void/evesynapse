package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	apppipelines "evesynapse/internal/app/pipelines"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const (
	materialCostProductID       = int64(92201)
	materialCostBlueprintID     = int64(91201)
	materialCostPartID          = int64(93201)
	materialCostGasID           = int64(30401)
	materialCostCompressedGasID = int64(62501)
)

func materialCostLoadSettings(t *testing.T, app *Application, userID int64) pipeline.MaterialSettings {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	settings, err := (pipeline.Store{Pool: app.pool}).LoadMaterialSettings(ctx, tx, userID)
	if err != nil {
		t.Fatalf("load material settings for user %d: %v", userID, err)
	}
	return settings
}

func materialCostFacility(t *testing.T, app *Application, userID int64, name string,
	stationID int64, courierISK, courierM3, courierPct float64) int64 {
	t.Helper()
	facilityID := insertSelectionFacility(t, app, userID, name, selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true,
		[]industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := app.pool.Exec(context.Background(), `UPDATE user_industry_facilities
		SET structure_id=$1, facility_tax_pct=0, sci_override_pct=0,
		    courier_isk=$2, courier_m3=$3, courier_jita_sell_pct=$4
		WHERE id=$5 AND user_id=$6`,
		stationID, courierISK, courierM3, courierPct, facilityID, userID); err != nil {
		t.Fatalf("configure facility %s: %v", name, err)
	}
	return facilityID
}

func materialCostSeedSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
		 (1032,0,'Gas Clouds Materials'),(2814,1032,'Compressed Gas')
		 ON CONFLICT (market_group_id) DO NOTHING`,
		`INSERT INTO sde_types(type_id,name,group_id,market_group_id,published) VALUES
		 (91201,'Epic Cost Hull Blueprint',25,0,1),
		 (92201,'Epic Cost Hull',25,0,1),
		 (93201,'Epic Cost Alloy',25,0,1),
		 (30401,'Epic Gas',25,0,1),
		 (62501,'Compressed Epic Gas',25,2814,1)
		 ON CONFLICT (type_id) DO NOTHING`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES (91201,92201,1,600,false)
		 ON CONFLICT (blueprint_type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91201,93201,3),(91201,30401,5)
		 ON CONFLICT (blueprint_type_id,material_type_id) DO NOTHING`,
		`INSERT INTO sde_compressible_types(type_id,compressed_type_id) VALUES (30401,62501)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_type_physics(type_id,portion_size,volume) VALUES
		 (93201,1,2),(30401,1,1),(62501,1,0.1)
		 ON CONFLICT (type_id) DO UPDATE SET portion_size=EXCLUDED.portion_size,volume=EXCLUDED.volume`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (62501,30401,1)
		 ON CONFLICT (type_id,material_type_id) DO NOTHING`,
		`INSERT INTO market_station_stats(location_id,region_id,type_id,best_buy,best_sell,updated_at) VALUES
		 (60003760,10000002,92201,4000,5000,now()),
		 (60003760,10000002,93201,100,130,now()),
		 (60003760,10000002,30401,80,100,now()),
		 (60003760,10000002,62501,180,250,now())
		 ON CONFLICT (location_id,type_id) DO UPDATE SET
		 best_buy=EXCLUDED.best_buy,best_sell=EXCLUDED.best_sell,updated_at=EXCLUDED.updated_at`,
		`INSERT INTO market_item_prices(region_id,type_id,buy,sell,mark,raw_best_buy,raw_best_sell,
		 h_sell,h_buy,h_mid,flow_alpha,sell_trust,buy_trust,sell_near_orders,buy_near_orders,
		 daily_volume_14d,confidence,source,updated_at)
		 VALUES (10000002,62501,0,0,200,0,0,0,0,0,0,0,0,0,0,0,'test','test',now())
		 ON CONFLICT (region_id,type_id) DO UPDATE SET
		 mark=EXCLUDED.mark,updated_at=EXCLUDED.updated_at`,
		`INSERT INTO market_region_sweeps(region_id,swept_at) VALUES (10000002,now())
		 ON CONFLICT (region_id) DO UPDATE SET swept_at=EXCLUDED.swept_at`,
		`INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES
		 (93201,0,0),(30401,0,0)
		 ON CONFLICT (type_id) DO UPDATE SET adjusted_price=EXCLUDED.adjusted_price`,
	} {
		if _, err := app.pool.Exec(ctx, statement); err != nil {
			t.Fatalf("seed material cost SDE/prices: %v\n%s", err, statement)
		}
	}
}

func materialCostProfitText(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<dl class="pipeline-profit`)
	if start < 0 {
		t.Fatal("Profit summary missing from page")
	}
	fragment := body[start:]
	if _, after, ok := strings.Cut(fragment, ">"); ok {
		fragment = after
	} else {
		t.Fatal("Profit summary <dl> malformed")
	}
	if end := strings.Index(fragment, "</dl>"); end >= 0 {
		fragment = fragment[:end]
	} else {
		t.Fatal("Profit summary <dl> unterminated")
	}
	return step3Text(fragment)
}

func TestPipelineMaterialCostSettingsRenderInPurchaseAndProfitHTTP(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedFacilitySelectionSDE(t, app)
	step10SeedSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ownerID := user.ID
	ch := step8Character(t, app, q, ownerID, fixtureCharA, "Epic Cost Pilot",
		"esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	materialCostSeedSDE(t, app)

	// Two manufacturing sites with different courier rates: Site A charges
	// 500 ISK per 100 m³ plus 2% Jita sell; Site B has zero courier terms.
	facA := materialCostFacility(t, app, ownerID, "Epic Cost Site A", step10StationA, 500, 100, 2)
	facB := materialCostFacility(t, app, ownerID, "Epic Cost Site B", step10StationB, 0, 1, 0)

	// Stored account settings: fixed price for the alloy, The Forge Mark
	// estimate for compressed gas, with courier enabled on both overrides.
	store := pipeline.Store{Pool: app.pool}
	settings := materialCostLoadSettings(t, app, ownerID)
	revision := settings.Revision
	partRule := pipeline.MaterialRule{Source: "fixed", Fixed: 100, Percent: 100, Courier: true}
	if err := store.SaveMaterialRule(ctx, ownerID, revision, materialCostPartID, &partRule); err != nil {
		t.Fatalf("save fixed alloy rule: %v", err)
	}
	revision++
	gasRule := pipeline.MaterialRule{Source: "estimated", Percent: 100, Courier: true}
	if err := store.SaveMaterialRule(ctx, ownerID, revision, materialCostCompressedGasID, &gasRule); err != nil {
		t.Fatalf("save estimated compressed gas rule: %v", err)
	}
	revision++
	if err := store.SaveGasChoices(ctx, ownerID, revision, map[int64]int64{
		materialCostGasID: materialCostCompressedGasID,
	}); err != nil {
		t.Fatalf("save compressed gas choice: %v", err)
	}
	revision++
	stored := materialCostLoadSettings(t, app, ownerID)
	if stored.Revision != revision || stored.Overrides[materialCostPartID] != partRule ||
		stored.Overrides[materialCostCompressedGasID] != gasRule ||
		stored.Compressed[materialCostGasID] != materialCostCompressedGasID {
		t.Fatalf("stored material settings = %+v, want revision %d with overrides %+v", stored, revision, stored.Overrides)
	}

	// Selected physical stock: two alloy units at Site A cover most of that
	// site's alloy need. The job has two targets at the two facilities, each
	// consuming 3 alloy and 5 normal gas units.
	seedPipelineSupplySettings(t, app, ownerID)
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 99001, TypeID: materialCostPartID, Quantity: 2,
			LocationID: step10StationA, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(5*time.Minute))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources
		(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,$3,0)`, ownerID, ch.CharacterID, step10StationA); err != nil {
		t.Fatalf("select hangar source: %v", err)
	}

	siteStore := pipeline.Store{Pool: app.pool, ResolveSite: apppipelines.ResolveSite}
	queueRevision, _, err := siteStore.List(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := siteStore.CreateValidated(ctx, ownerID, queueRevision, pipeline.Definition{
		Name: "Epic 5.1 material cost", Mode: "build_new",
		Targets: []pipeline.Target{
			{ProductID: materialCostProductID, RecipeKind: "blueprint", RecipeID: materialCostBlueprintID,
				RunsPerLine: 1, Lines: 1, FacilityID: &facA},
			{ProductID: materialCostProductID, RecipeKind: "blueprint", RecipeID: materialCostBlueprintID,
				RunsPerLine: 1, Lines: 1, FacilityID: &facB},
		},
	})
	if err != nil {
		t.Fatalf("create material cost job: %v", err)
	}
	// Keep the selected job as a saved plan so the HTTP page exercises the
	// Epic 5.1 saved-plan projection path while still sharing the post-queue
	// remaining stock.
	if queueRevision, _, err = siteStore.List(ctx, ownerID); err != nil {
		t.Fatal(err)
	}
	if err := siteStore.SetJobQueued(ctx, ownerID, queueRevision, jobID, false); err != nil {
		t.Fatalf("move material cost job to saved plans: %v", err)
	}

	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)
	planBody := step3JobView(t, app, cookie, jobID, "plan")
	purchaseBody := step3JobView(t, app, cookie, jobID, "purchase")

	if strings.Contains(purchaseBody, `role="alert" class="err"`) {
		t.Fatalf("Purchase page rendered a plan error")
	}
	if !strings.Contains(purchaseBody, "Saved plans share the remaining stock and reserve nothing.") {
		t.Fatal("saved-plans stock explanation missing from selected job page")
	}
	if !strings.Contains(purchaseBody, "Saved plan") {
		t.Fatal("selected saved plan marker missing from page")
	}

	// Profit always prices gross material demand, even when stock covers the
	// purchase: alloy 3×(100 + 2×500/100 + 130×2%) + 3×100 = 637.80; compressed
	// gas at each separate destination rounds 5 -> 6: 6×(200 + 0.1×5 + 250×2%) +
	// 6×200 = 2,433.00. Job fees are zero (zero adjusted prices and cost
	// index); output value is two hulls × 5,000 = 10,000.00.
	wantProfit := "Cost 3,070.80 ISK Value 10,000.00 ISK Profit 6,929.20 ISK Rate 225.65%"
	for label, body := range map[string]string{"plan": planBody, "purchase": purchaseBody} {
		got := materialCostProfitText(t, body)
		if got != wantProfit {
			t.Fatalf("%s Profit summary = %q, want %q", label, got, wantProfit)
		}
	}

	// Purchase shows both the gross total including covered stock and the
	// stock-adjusted remaining spend. Gross alloy = 3×112.60 + 3×100 = 637.80,
	// remaining = 1×112.60 + 3×100 = 412.60. Compressed gas has no stock, so
	// its gross and remaining are both 2,433.00 (6×205.50 + 6×200.00).
	// Gross total = 3,070.80; remaining spend = 2,845.60.
	purchasePageText := step3Text(purchaseBody)
	for _, want := range []string{
		"Gross total (includes stock): 3,070.80 ISK",
		"Remaining spend: 2,845.60 ISK",
	} {
		if !strings.Contains(purchasePageText, want) {
			t.Fatalf("Purchase page missing %q", want)
		}
	}
	for _, want := range []string{
		"1,233.00 ISK", "205.50 ISK",
		"1,200.00 ISK", "200.00 ISK",
		"637.80 ISK", "412.60 ISK", "112.60 ISK", "300.00 ISK",
		"2,433.00 ISK",
	} {
		if !strings.Contains(purchaseBody, want) {
			t.Fatalf("Purchase page missing %q", want)
		}
	}
	alloy, ok := step10PurchaseItemFor(t, purchaseBody, materialCostPartID)
	if !ok {
		t.Fatalf("Purchase alloy row missing: %+v", step10PurchaseItems(t, purchaseBody))
	}
	gas, ok := step10PurchaseItemFor(t, purchaseBody, materialCostGasID)
	if !ok {
		t.Fatalf("Purchase gas row missing: %+v", step10PurchaseItems(t, purchaseBody))
	}
	if alloy.Name != "Epic Cost Alloy" || gas.Name != "Epic Gas" {
		t.Fatalf("Purchase rows names = alloy %q gas %q", alloy.Name, gas.Name)
	}
	if got := alloy.Values["gross"]; got != "6" {
		t.Fatalf("alloy gross no-stock = %q, want 6", got)
	}
	if got := alloy.Values["onhand"]; got != "2" {
		t.Fatalf("alloy on hand = %q, want 2", got)
	}
	if got := alloy.Values["total"]; got != "637.80 ISK" {
		t.Fatalf("alloy gross total cost = %q, want 637.80 ISK", got)
	}
	if got := alloy.Values["remaining"]; got != "412.60 ISK" {
		t.Fatalf("alloy remaining spend = %q, want 412.60 ISK", got)
	}
	if got := alloy.Values["unit"]; got != "106.30 ISK" {
		t.Fatalf("alloy unit cost = %q, want 106.30 ISK", got)
	}
	if got := alloy.Values["volume"]; got != "8 m³" {
		t.Fatalf("alloy volume = %q, want 8 m³", got)
	}
	if got := gas.Values["gross"]; got != "10" {
		t.Fatalf("gas gross no-stock = %q, want 10", got)
	}
	if got := gas.Values["net"]; !strings.Contains(got, "10") || !strings.Contains(got, "Buy 12 Compressed Epic Gas") {
		t.Fatalf("gas net/buy = %q, want normal 10 with 12 compressed purchasable", got)
	}
	if got := gas.Values["unit"]; got != "202.75 ISK" {
		t.Fatalf("gas unit cost = %q, want 202.75 ISK", got)
	}
	if got := gas.Values["total"]; got != "2,433.00 ISK" {
		t.Fatalf("gas gross total cost = %q, want 2,433.00 ISK", got)
	}
	if got := gas.Values["remaining"]; got != "2,433.00 ISK" {
		t.Fatalf("gas remaining spend = %q, want 2,433.00 ISK", got)
	}
	if got := gas.Values["volume"]; got != "1.2 m³" {
		t.Fatalf("gas volume = %q, want 1.2 m³", got)
	}

	// Mixed fixed + The Forge Mark sources are labelled explicitly, and the
	// Unit Cost tooltips show price age, courier components and destination
	// breakdowns, including the stocked alloy units in the gross cost.
	// Pricing must be in the Unit Cost tooltip while consumers and reductions
	// stay on the name tooltip.
	alloyNameTip, alloyCostTip := step10PurchaseTips(t, alloy)
	gasNameTip, gasCostTip := step10PurchaseTips(t, gas)
	nameTips := alloyNameTip + gasNameTip
	costTips := alloyCostTip + gasCostTip
	if nameTips == "" || costTips == "" {
		t.Fatalf("Purchase tooltips missing: alloy=%+v gas=%+v", alloy, gas)
	}
	for _, want := range []string{
		"Epic Cost Site A", "Epic Cost Site B",
	} {
		if !strings.Contains(costTips, want) {
			t.Fatalf("Purchase Unit Cost tooltip missing destination %q", want)
		}
	}
	for _, want := range []string{
		"Fixed Price + courier", "The Forge Mark + courier",
		"100.00 ISK + 12.60 ISK courier",
		"200.00 ISK + 5.50 ISK courier",
		"pipeline-purchase-tip-source",
		"pipeline-purchase-tip-meta", "Price age",
		"Gross cost by destination",
	} {
		if !strings.Contains(costTips, want) {
			t.Fatalf("Purchase Unit Cost tooltip missing pricing %q", want)
		}
		if strings.Contains(nameTips, want) {
			t.Fatalf("Purchase name tooltip unexpectedly kept pricing %q", want)
		}
	}
	for _, unwanted := range []string{
		"Price source", "pipeline-purchase-tip-issue",
		"pipeline-purchase-tip-meta", "Price age",
		"Remaining cost by destination", "pipeline-purchase-consumers pipeline-purchase-breakdown",
	} {
		if strings.Contains(nameTips, unwanted) {
			t.Fatalf("Purchase name tooltip unexpectedly contains pricing marker %q", unwanted)
		}
	}
	for _, item := range []struct {
		label string
		item  step10PurchaseItem
	}{
		{"alloy", alloy}, {"gas", gas},
	} {
		nameTip, costTip := step10PurchaseTips(t, item.item)
		if !strings.Contains(nameTip, ">Consumers<") {
			t.Fatalf("%s Purchase name tooltip missing consumers table", item.label)
		}
		if strings.Contains(costTip, ">Consumers<") || strings.Contains(costTip, "pipeline-purchase-tip-reasons") {
			t.Fatalf("%s Purchase Unit Cost tooltip kept consumer/reduction content: %s", item.label, costTip)
		}
		step10WantPurchaseUnitTooltip(t, item.label, item.item)
	}
	if !strings.Contains(alloyNameTip, "pipeline-purchase-tip-reasons") {
		t.Fatalf("alloy Purchase name tooltip missing reduction info: %s", alloyNameTip)
	}
	// Multibuy export uses the purchasable compressed type and per-site rounded
	// quantity, not the normal gas quantity.
	wantMultibuy := []string{"Compressed Epic Gas\t12", "Epic Cost Alloy\t4"}
	lines := step10MultibuyLines(t, purchaseBody)
	if strings.Join(lines, "\n") != strings.Join(wantMultibuy, "\n") {
		t.Fatalf("multibuy lines = %v, want %v", lines, wantMultibuy)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("material cost page made %d outbound ESI requests", calls)
	}
}
