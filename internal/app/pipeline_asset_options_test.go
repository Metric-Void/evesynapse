package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func seedPipelineAssetTypeData(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_groups (group_id,name,category_id) VALUES
			(12,'Cargo Container',2),(340,'Secure Cargo Container',2),(18,'Mineral',4),(25,'Frigate',6)`,
		`INSERT INTO sde_types (type_id,name,group_id) VALUES
			(3293,'Small Standard Container',12),(3467,'Small Secure Container',340),
			(587,'Rifter',25),(34,'Tritanium',18),(35,'Pyerite',18),(36,'Mexallon',18),(27,'Office',0)`,
	} {
		if _, err := app.db.ExecContext(ctx, query); err != nil {
			t.Fatalf("seed asset types: %v", err)
		}
	}
	app.esi.StorePlaceName(60003760, "Jita IV - Moon 4 - Caldari Navy Assembly Plant")
	app.esi.StorePlaceName(60008494, "Amarr VIII (Oris) - Emperor Family Academy")
}

func TestPipelineAssetOptionsPersonalBranchesAndExclusions(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedPipelineAssetTypeData(t, app)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 10, TypeID: 3467, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar", IsSingleton: true},
		{ItemID: 11, TypeID: 34, Quantity: 50, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 12, TypeID: 3293, Quantity: 1, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked", IsSingleton: true},
		{ItemID: 13, TypeID: 34, Quantity: 25, LocationID: 12, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 20, TypeID: 587, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar", IsSingleton: true},
		{ItemID: 21, TypeID: 36, Quantity: 1, LocationID: 20, LocationType: "item", LocationFlag: "HiSlot0"},
		{ItemID: 22, TypeID: 34, Quantity: 999, LocationID: 20, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 30, TypeID: 34, Quantity: 7, LocationID: 60003760, LocationType: "station", LocationFlag: "AssetSafety"},
		{ItemID: 31, TypeID: 34, Quantity: 5, LocationID: 30, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 40, TypeID: 34, Quantity: 2, LocationID: 30000142, LocationType: "solar_system"},
	})
	opts, err := app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || !opts.Ready || opts.FetchedAt.IsZero() {
		t.Fatalf("personal options %+v: %v", opts, err)
	}
	if opts.Unresolved != 1 {
		t.Fatalf("unresolved = %d, want 1 (%+v)", opts.Unresolved, opts)
	}
	if len(opts.Branches) != 3 {
		t.Fatalf("branches = %+v", opts.Branches)
	}
	root, ok := assetOptionBranch(opts.Branches, 60003760, 0)
	if !ok || root.ParentID != 0 || root.Division != 0 || root.Quantity != 88 ||
		root.LocationName != "Jita IV - Moon 4 - Caldari Navy Assembly Plant" {
		t.Fatalf("root branch = %+v (found=%v)", root, ok)
	}
	container, ok := assetOptionBranch(opts.Branches, 60003760, 10)
	if !ok || container.ParentID != 0 || container.Quantity != 77 || container.Name != "Small Secure Container" {
		t.Fatalf("container branch = %+v (found=%v)", container, ok)
	}
	nested, ok := assetOptionBranch(opts.Branches, 60003760, 12)
	if !ok || nested.ParentID != 10 || nested.Quantity != 26 || nested.Name != "Small Standard Container" {
		t.Fatalf("nested branch = %+v (found=%v)", nested, ok)
	}
	// Ship contents, fitted modules, asset safety and nested asset safety
	// descendants are never resolved into selectable stock.
	for _, b := range opts.Branches {
		if b.BranchID == 20 || b.BranchID == 21 || b.BranchID == 30 || b.BranchID == 31 {
			t.Fatalf("excluded asset appeared as branch: %+v", b)
		}
	}
}

func assetOptionBranch(branches []module.PipelineAssetBranch, location, branch int64) (module.PipelineAssetBranch, bool) {
	for _, b := range branches {
		if b.LocationID == location && b.BranchID == branch {
			return b, true
		}
	}
	return module.PipelineAssetBranch{}, false
}

func TestPipelineSelectedStockTypedLotsTimesAndNilFilter(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedPipelineAssetTypeData(t, app)
	const emptyStation = int64(60008494)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 35, Quantity: 5, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 3, TypeID: 36, Quantity: 7, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0),($1,'character',$2,$3,0)`, user.ID, ch.CharacterID, emptyStation); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedStock(ctx, user.ID, nil)
	if err != nil || !got.Complete {
		t.Fatalf("selected stock %+v: %v", got, err)
	}
	if len(got.Lots) != 3 || len(got.StockLots) != 3 {
		t.Fatalf("nil filter lots=%+v stock=%+v", got.Lots, got.StockLots)
	}
	wantTime := mustTime("2026-01-01T00:00:00Z")
	if len(got.AssetTimes) != 2 ||
		!got.AssetTimes[pipelineAssetTimeKey{OwnerID: ch.CharacterID, Corporate: false, LocationID: 60003760}].Equal(wantTime) ||
		!got.AssetTimes[pipelineAssetTimeKey{OwnerID: ch.CharacterID, Corporate: false, LocationID: emptyStation}].Equal(wantTime) {
		t.Fatalf("asset times = %+v", got.AssetTimes)
	}
	seen := map[int64]bool{}
	for i, lot := range got.StockLots {
		if lot.LotID <= 0 || seen[lot.LotID] {
			t.Fatalf("stock lot IDs not stable/unique: %+v", got.StockLots)
		}
		seen[lot.LotID] = true
		if lot.OwnerKind != "character" || lot.OwnerID != ch.CharacterID || lot.SiteID != 60003760 ||
			lot.HangarID != 0 || lot.DivisionID != 0 || lot.Quantity <= 0 || lot.TypeID <= 0 {
			t.Fatalf("stock lot provenance = %+v", got.StockLots[i])
		}
	}
}

func TestPipelinePersonalBranchOverrideMostSpecificWins(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedPipelineAssetTypeData(t, app)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 10, TypeID: 3467, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar", IsSingleton: true},
		{ItemID: 11, TypeID: 34, Quantity: 50, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 12, TypeID: 3293, Quantity: 1, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked", IsSingleton: true},
		{ItemID: 13, TypeID: 34, Quantity: 25, LocationID: 12, LocationType: "item", LocationFlag: "Unlocked"},
	})
	if _, err := conn.ExecContext(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	ids := func() map[int64]bool {
		t.Helper()
		got, err := app.pipelineSelectedStock(ctx, user.ID, nil)
		if err != nil || !got.Complete {
			t.Fatalf("selected stock %+v: %v", got, err)
		}
		out := map[int64]bool{}
		for _, lot := range got.Lots {
			if out[lot.ItemID] {
				t.Fatalf("duplicate selected item %d", lot.ItemID)
			}
			out[lot.ItemID] = true
		}
		return out
	}
	if got := ids(); len(got) != 5 || !got[1] || !got[10] || !got[11] || !got[12] || !got[13] {
		t.Fatalf("root selection = %v", got)
	}
	// Excluding the container removes its whole subtree from the selected
	// root branch.
	if _, err := conn.ExecContext(ctx, `INSERT INTO pipeline_asset_branches(user_id,owner_kind,owner_id,location_id,branch_id,included)
		VALUES($1,'character',$2,60003760,10,false)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 1 || !got[1] {
		t.Fatalf("container exclusion = %v", got)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE pipeline_asset_branches SET included=true
		WHERE user_id=$1 AND owner_id=$2 AND location_id=60003760 AND branch_id=10`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO pipeline_asset_branches(user_id,owner_kind,owner_id,location_id,branch_id,included)
		VALUES($1,'character',$2,60003760,12,false)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	// The nested container exclusion wins over the selected parent.
	if got := ids(); len(got) != 3 || got[12] || got[13] || !got[1] || !got[10] || !got[11] {
		t.Fatalf("nested exclusion = %v", got)
	}
	// With the root deselected, a selected nested branch still includes its
	// own container and contents, once.
	if _, err := conn.ExecContext(ctx, `DELETE FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_id=$2`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE pipeline_asset_branches SET included=true
		WHERE user_id=$1 AND owner_id=$2 AND location_id=60003760 AND branch_id=12`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE pipeline_asset_branches SET included=false
		WHERE user_id=$1 AND owner_id=$2 AND location_id=60003760 AND branch_id=10`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 2 || !got[12] || !got[13] || got[11] || got[1] {
		t.Fatalf("nested selection without root = %v", got)
	}
	// The override location contributes a selected asset timestamp.
	got, err := app.pipelineSelectedStock(ctx, user.ID, nil)
	if err != nil || !got.Complete {
		t.Fatalf("selected stock %+v: %v", got, err)
	}
	if _, ok := got.AssetTimes[pipelineAssetTimeKey{OwnerID: ch.CharacterID, Corporate: false, LocationID: 60003760}]; !ok {
		t.Fatalf("override location missing asset time: %+v", got.AssetTimes)
	}
}

func TestPipelineAssetOptionsCorporateMatrixAndSelection(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Director")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_corporation_assets.v1 esi-corporations.read_divisions.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedPipelineAssetTypeData(t, app)
	if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Director"}})
	assets := []esi.Asset{
		{ItemID: 1, TypeID: 27, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "OfficeFolder"},
		{ItemID: 10, TypeID: 3467, Quantity: 1, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG3", IsSingleton: true},
		{ItemID: 11, TypeID: 34, Quantity: 400, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 12, TypeID: 3293, Quantity: 1, LocationID: 10, LocationType: "item", LocationFlag: "Unlocked", IsSingleton: true},
		{ItemID: 13, TypeID: 34, Quantity: 25, LocationID: 12, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 20, TypeID: 587, Quantity: 1, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG3", IsSingleton: true},
		{ItemID: 21, TypeID: 36, Quantity: 1, LocationID: 20, LocationType: "item", LocationFlag: "HiSlot0"},
		{ItemID: 22, TypeID: 34, Quantity: 999, LocationID: 20, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 30, TypeID: 35, Quantity: 70, LocationID: 60003760, LocationType: "station", LocationFlag: "CorpHangar4"},
		{ItemID: 40, TypeID: 34, Quantity: 9, LocationID: 60003760, LocationType: "station", LocationFlag: "CorpDeliveries"},
	}
	payload, err := json.Marshal(assets)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	mapping, err := q.GetCharacterCorporation(ctx, ch.CharacterID)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: fixtureCorpA, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: esi.SnapCorpAssets, FetchedAt: now, Payload: string(payload),
	}); err != nil || n != 1 {
		t.Fatalf("verified assets %d: %v", n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpAssets, Allowed: true, CheckedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	divisions, _ := json.Marshal(esi.CorpDivisions{Hangar: []esi.CorpDivision{{Division: 3, Name: "Hangar Three"}}})
	if n, err := q.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: fixtureCorpA, Valid: true},
		MembershipGeneration: mapping.MembershipGeneration, Kind: esi.SnapCorpDivisions, FetchedAt: now, Payload: string(divisions),
	}); err != nil || n != 1 {
		t.Fatalf("verified divisions %d: %v", n, err)
	}
	if err := q.SetCorpSnapshotAccess(ctx, db.SetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, MembershipGeneration: mapping.MembershipGeneration,
		Kind: esi.SnapCorpDivisions, Allowed: true, CheckedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	opts, err := app.PipelineAssetOptions(ctx, user.ID, true, fixtureCorpA)
	if err != nil || !opts.Ready || opts.Unresolved != 1 {
		t.Fatalf("corp options %+v: %v", opts, err)
	}
	if len(opts.Branches) != 7 {
		t.Fatalf("corp matrix branches = %+v", opts.Branches)
	}
	quantities := map[int32]int64{}
	for _, b := range opts.Branches {
		if b.LocationID != 60003760 || b.BranchID != 0 || b.ParentID != 0 {
			t.Fatalf("corp branch identity = %+v", b)
		}
		quantities[b.Division] = b.Quantity
		if b.Division == 3 && !strings.Contains(b.Name, "Hangar Three") {
			t.Fatalf("division custom name = %+v", b)
		}
	}
	if quantities[3] != 428 || quantities[4] != 70 {
		t.Fatalf("division quantities = %+v", quantities)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'corporation',$2,60003760,3)`, user.ID, fixtureCorpA); err != nil {
		t.Fatal(err)
	}
	got, err := app.pipelineSelectedStock(ctx, user.ID, nil)
	if err != nil || !got.Complete || len(got.Lots) != 5 || len(got.StockLots) != 5 {
		t.Fatalf("corp selected stock lots=%+v stock=%+v err=%v", got.Lots, got.StockLots, err)
	}
	for _, lot := range got.StockLots {
		if lot.OwnerKind != "corporation" || lot.OwnerID != fixtureCorpA || lot.SiteID != 60003760 ||
			lot.HangarID != 0 || lot.DivisionID != 3 {
			t.Fatalf("corp stock lot = %+v", lot)
		}
	}
	if at := got.AssetTimes[pipelineAssetTimeKey{OwnerID: fixtureCorpA, Corporate: true, LocationID: 60003760, Division: 3}]; !at.Equal(now) {
		t.Fatalf("corp asset time = %v, want %v", at, now)
	}
}

func TestPipelineAssetOptionsRejectsCyclesDuplicatesAndMissingGrants(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	seedPipelineAssetTypeData(t, app)
	// Missing personal scope and verified snapshot.
	opts, err := app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || opts.Ready || opts.Notice == "" || len(opts.Branches) != 0 {
		t.Fatalf("missing personal grants = %+v err=%v", opts, err)
	}
	// Missing corporation grants.
	if opts, err = app.PipelineAssetOptions(ctx, user.ID, true, fixtureCorpA); err != nil || opts.Ready ||
		opts.Notice == "" || len(opts.Branches) != 0 {
		t.Fatalf("missing corporation grants = %+v err=%v", opts, err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 1, TypeID: 34, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	opts, err = app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || opts.Ready || opts.Notice == "" || len(opts.Branches) != 0 {
		t.Fatalf("duplicate item snapshot = %+v err=%v", opts, err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if got, err := app.pipelineSelectedStock(ctx, user.ID, nil); err != nil || got.Complete || len(got.Lots) != 0 {
		t.Fatalf("duplicate item snapshot accepted %+v err=%v", got, err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 1, LocationID: 2, LocationType: "item", LocationFlag: "Unlocked"},
		{ItemID: 2, TypeID: 34, Quantity: 1, LocationID: 1, LocationType: "item", LocationFlag: "Unlocked"},
	})
	opts, err = app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || opts.Ready || opts.Notice == "" || len(opts.Branches) != 0 {
		t.Fatalf("cyclic snapshot = %+v err=%v", opts, err)
	}
}

func TestPipelineAssetOptionsOrphanItemLocationsRequireKnownData(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedPipelineAssetTypeData(t, app)
	const knownStation = int64(60003761)
	const knownStructure = int64(1044752365799)
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_stations (station_id,name,system_id) VALUES ($1,'Known Station',30000142)`, knownStation); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO structure_context (structure_id,owner_corporation_id,system_id,type_id,updated_at)
		VALUES ($1,1,30000142,0,now())`, knownStructure); err != nil {
		t.Fatal(err)
	}
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 5, LocationID: 60009999, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 34, Quantity: 6, LocationID: 1099999999999, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 3, TypeID: 34, Quantity: 7, LocationID: 777, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 4, TypeID: 34, Quantity: 8, LocationID: knownStation, LocationType: "item", LocationFlag: "Hangar"},
		{ItemID: 5, TypeID: 34, Quantity: 9, LocationID: knownStructure, LocationType: "item", LocationFlag: "Hangar"},
	})
	opts, err := app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || !opts.Ready || opts.Unresolved != 3 {
		t.Fatalf("orphan location options = %+v err=%v", opts, err)
	}
	if len(opts.Branches) != 2 {
		t.Fatalf("verified location branches = %+v", opts.Branches)
	}
	known := map[int64]int64{}
	for _, branch := range opts.Branches {
		known[branch.LocationID] = branch.Quantity
	}
	if known[knownStation] != 8 || known[knownStructure] != 9 {
		t.Fatalf("verified location quantities = %+v", known)
	}
	for _, unknown := range []int64{60009999, 1099999999999, 777} {
		if _, ok := known[unknown]; ok {
			t.Fatalf("orphan location %d was accepted as a site", unknown)
		}
	}
	// The legacy pure helper retains numeric compatibility for old unit
	// fixtures when no stored-place verifier is supplied.
	lots, err := pipelineHangarLots(42, false, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 5, LocationID: 60009999, LocationType: "item", LocationFlag: "Hangar"},
	}, map[pipelineHangarKey]bool{{LocationID: 60009999}: true}, nil)
	if err != nil || len(lots) != 1 || lots[0].Lot.Quantity != 5 {
		t.Fatalf("legacy pure helper compatibility = %+v err=%v", lots, err)
	}
}

func TestPipelineAssetOptionsFailsClosedOnUnknownParentAndOverflow(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='esi-assets.read_assets.v1' WHERE character_id=$1`, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	seedPipelineAssetTypeData(t, app)
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		// Type 999999 has no SDE classification row. Its child must not be
		// counted as container or ship cargo.
		{ItemID: 20, TypeID: 999999, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 21, TypeID: 34, Quantity: 500, LocationID: 20, LocationType: "item", LocationFlag: "Cargo"},
	})
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	opts, err := app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || !opts.Ready || opts.Unresolved != 2 {
		t.Fatalf("unknown parent options = %+v err=%v", opts, err)
	}
	if len(opts.Branches) != 1 || opts.Branches[0].Quantity != 10 {
		t.Fatalf("unknown parent counted as stock: %+v", opts.Branches)
	}
	stock, err := app.pipelineSelectedStock(ctx, user.ID, nil)
	if err != nil || !stock.Complete || len(stock.Lots) != 1 || stock.Lots[0].ItemID != 1 {
		t.Fatalf("unknown parent selected stock = %+v err=%v", stock, err)
	}

	// Quantity sums that would exceed int64 are rejected rather than wrapping
	// into an invalid negative balance.
	seedSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: math.MaxInt64, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 35, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	opts, err = app.PipelineAssetOptions(ctx, user.ID, false, ch.CharacterID)
	if err != nil || opts.Ready || opts.Notice == "" || len(opts.Branches) != 0 {
		t.Fatalf("overflow options = %+v err=%v", opts, err)
	}
	stock, err = app.pipelineSelectedStock(ctx, user.ID, nil)
	if err != nil || stock.Complete || len(stock.Lots) != 0 || len(stock.Notes) == 0 {
		t.Fatalf("overflow stock = %+v err=%v", stock, err)
	}
}

func TestPipelineResolveCorporateOfficeOrphanLocationIsUnresolved(t *testing.T) {
	items := []esi.Asset{
		{ItemID: 1, TypeID: 27, Quantity: 1, LocationID: 60009999, LocationType: "item", LocationFlag: "OfficeFolder"},
		{ItemID: 2, TypeID: 34, Quantity: 12, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG3"},
	}
	rules := pipelineAssetRules{Hangars: map[pipelineHangarKey]bool{{LocationID: 60009999, Division: 3}: true}}
	resolved, err := pipelineResolveAssets(99, true, items, map[int64]pipelineAssetTypeInfo{}, rules, nil,
		func(int64) (string, bool) { return "", false }, true)
	if err != nil || resolved.Unresolved != 1 || len(resolved.Lots) != 0 {
		t.Fatalf("orphan corporate office = %+v err=%v", resolved, err)
	}
	for _, branch := range resolved.Branches {
		if branch.LocationID != 60009999 || branch.Quantity != 0 {
			t.Fatalf("orphan office branch = %+v", branch)
		}
	}
	if _, _, ok := pipelineSiteLocation(60009999, "item", nil); ok {
		t.Fatal("orphan item location accepted without a verifier")
	}
	if _, kind, ok := pipelineSiteLocation(1044752365799, "item", func(int64) (string, bool) { return "structure", true }); !ok || kind != "structure" {
		t.Fatal("verified structure location rejected")
	}
}
