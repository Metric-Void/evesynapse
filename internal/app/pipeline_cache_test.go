package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"evesynapse/internal/esi"
)

func pipelineCacheTestAssetPayload(t *testing.T, assets []esi.Asset) []byte {
	t.Helper()
	payload, err := json.Marshal(assets)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func pipelineCacheTestJobsPayload(t *testing.T, jobs esi.IndustryJobs) []byte {
	t.Helper()
	payload, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestPipelineSnapshotCacheReusesTreeClonesItemsAndInvalidatesOnContentChange(t *testing.T) {
	f := pipelineReuseSetup(t)
	const station = int64(60003760)
	ctx := context.Background()
	fetchedAt := time.Now().UTC().Format(time.RFC3339)
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7100, TypeID: 1230, Quantity: 100, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
	}, fetchedAt)

	first, notice, ok, err := f.app.pipelineOwnerAssetSnapshot(ctx, f.userID, false, f.char.CharacterID)
	if err != nil || !ok || notice != "" {
		t.Fatalf("first asset snapshot ok=%v notice=%q err=%v", ok, notice, err)
	}
	if len(first.Items) != 1 || first.Items[0].Quantity != 100 {
		t.Fatalf("first items = %+v", first.Items)
	}
	// Mutating a returned item must not leak into the cached snapshot.
	first.Items[0].Quantity = 9999

	second, _, ok, err := f.app.pipelineOwnerAssetSnapshot(ctx, f.userID, false, f.char.CharacterID)
	if err != nil || !ok {
		t.Fatalf("second asset snapshot ok=%v err=%v", ok, err)
	}
	if len(second.Items) != 1 || second.Items[0].Quantity != 100 {
		t.Fatalf("cached items were mutated through a caller: %+v", second.Items)
	}
	if second.tree == nil || second.tree != first.tree {
		t.Fatalf("expected the structural tree to be reused across requests")
	}
	entries, bytes := f.app.pipelineCache.stats()
	if entries != 1 || bytes <= 0 {
		t.Fatalf("cache stats entries=%d bytes=%d, want one cached asset snapshot", entries, bytes)
	}

	// Replace the snapshot content while keeping the exact same fetched_at:
	// content-based invalidation must still reparse and replace the entry.
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7100, TypeID: 1230, Quantity: 200, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
	}, fetchedAt)
	third, _, ok, err := f.app.pipelineOwnerAssetSnapshot(ctx, f.userID, false, f.char.CharacterID)
	if err != nil || !ok {
		t.Fatalf("third asset snapshot ok=%v err=%v", ok, err)
	}
	if len(third.Items) != 1 || third.Items[0].Quantity != 200 {
		t.Fatalf("content change not invalidated: %+v", third.Items)
	}
	if third.tree == nil || third.tree == first.tree {
		t.Fatalf("expected a rebuilt tree after snapshot content changed")
	}
	if entries, _ := f.app.pipelineCache.stats(); entries != 1 {
		t.Fatalf("cache entries = %d after replacement, want 1", entries)
	}
}

func TestPipelineSnapshotCacheIsUserIsolated(t *testing.T) {
	app := &Application{}
	assetA := pipelineCacheTestAssetPayload(t, []esi.Asset{
		{ItemID: 1, TypeID: 1230, Quantity: 10, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	assetB := pipelineCacheTestAssetPayload(t, []esi.Asset{
		{ItemID: 2, TypeID: 1230, Quantity: 20, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	// Same owner ID and kind, different accounts: entries must not be shared.
	if _, err := app.pipelineAssetSnapshotFromPayload(101, true, 555, esi.SnapCorpAssets, assetA); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pipelineAssetSnapshotFromPayload(102, true, 555, esi.SnapCorpAssets, assetB); err != nil {
		t.Fatal(err)
	}
	cachedA, err := app.pipelineAssetSnapshotFromPayload(101, true, 555, esi.SnapCorpAssets, assetA)
	if err != nil {
		t.Fatal(err)
	}
	if len(cachedA.items) != 1 || cachedA.items[0].ItemID != 1 || cachedA.items[0].Quantity != 10 {
		t.Fatalf("account 101 received another account's asset snapshot: %+v", cachedA.items)
	}
	cachedB, err := app.pipelineAssetSnapshotFromPayload(102, true, 555, esi.SnapCorpAssets, assetB)
	if err != nil {
		t.Fatal(err)
	}
	if len(cachedB.items) != 1 || cachedB.items[0].ItemID != 2 || cachedB.items[0].Quantity != 20 {
		t.Fatalf("account 102 asset snapshot = %+v", cachedB.items)
	}
	if entries, _ := app.pipelineCache.stats(); entries != 2 {
		t.Fatalf("cache entries = %d, want one entry per account and snapshot kind", entries)
	}

	jobsA := pipelineCacheTestJobsPayload(t, esi.IndustryJobs{{JobID: 1, Runs: 1}})
	jobsB := pipelineCacheTestJobsPayload(t, esi.IndustryJobs{{JobID: 2, Runs: 2}})
	if _, err := app.pipelineJobSnapshotFromPayload(101, true, 555, esi.SnapCorpIndustryJobs, jobsA); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pipelineJobSnapshotFromPayload(102, true, 555, esi.SnapCorpIndustryJobs, jobsB); err != nil {
		t.Fatal(err)
	}
	gotA, err := app.pipelineJobSnapshotFromPayload(101, true, 555, esi.SnapCorpIndustryJobs, jobsA)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotA) != 1 || gotA[0].JobID != 1 {
		t.Fatalf("account 101 received another account's job snapshot: %+v", gotA)
	}
	if entries, _ := app.pipelineCache.stats(); entries != 4 {
		t.Fatalf("cache entries = %d, want separate asset and job entries", entries)
	}
}

func TestPipelineJobSnapshotCacheClonesAndInvalidatesOnContentChange(t *testing.T) {
	f := pipelineReuseSetup(t)
	ctx := context.Background()
	fetchedAt := time.Now().UTC().Format(time.RFC3339)
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 91, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: f.char.CharacterID,
			Status: "active", Runs: 1, OutputLocationID: 60003760},
	}, fetchedAt)

	_, first, _, ok := f.app.pipelinePersonalJobs(ctx, f.userID, f.char.CharacterID)
	if !ok || len(first) != 1 || first[0].JobID != 91 {
		t.Fatalf("first personal jobs ok=%v jobs=%+v", ok, first)
	}
	first[0].Runs = 999
	_, second, _, ok := f.app.pipelinePersonalJobs(ctx, f.userID, f.char.CharacterID)
	if !ok || len(second) != 1 || second[0].Runs != 1 {
		t.Fatalf("cached jobs were mutated through a caller: %+v", second)
	}

	// Changed content with the same fetched_at must invalidate the parse cache.
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 92, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: f.char.CharacterID,
			Status: "active", Runs: 7, OutputLocationID: 60003760},
	}, fetchedAt)
	_, third, _, ok := f.app.pipelinePersonalJobs(ctx, f.userID, f.char.CharacterID)
	if !ok || len(third) != 1 || third[0].JobID != 92 || third[0].Runs != 7 {
		t.Fatalf("job snapshot content change not invalidated: ok=%v jobs=%+v", ok, third)
	}
}

func TestPipelineSnapshotCachePreservesFreshSelectionAndClassification(t *testing.T) {
	f := pipelineReuseSetup(t)
	ctx := context.Background()
	const station = int64(60003760)
	const containerType = int64(9000)
	const containerItem = int64(8000)
	const childItem = int64(8001)
	f.selectPersonal(t, station)
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(18,'Mineral',4),(12,'Cargo Container',2) ON CONFLICT (group_id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,group_id,market_group_id,published)
		VALUES($1,'Test Container',12,0,1)`, containerType); err != nil {
		t.Fatal(err)
	}
	seedPipelineSupplySnapshot(t, f.q, f.char.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: containerItem, TypeID: containerType, Quantity: 1, LocationID: station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: childItem, TypeID: 1230, Quantity: 50, LocationID: containerItem, LocationType: "item", LocationFlag: "Hangar"},
	}, time.Now().UTC().Format(time.RFC3339))

	stock, err := f.app.pipelineSelectedStock(ctx, f.userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stock.StockLots) != 2 {
		t.Fatalf("container children not selected on first pass: %+v", stock.StockLots)
	}
	if entries, _ := f.app.pipelineCache.stats(); entries != 1 {
		t.Fatalf("cache entries = %d, want one cached asset snapshot", entries)
	}

	// Source selection changes (a branch override) must apply to the cached
	// tree on the next request without reparsing or caching the resolution.
	if _, err := f.app.pool.Exec(ctx, `INSERT INTO pipeline_asset_branches
		(user_id,owner_kind,owner_id,location_id,branch_id,included)
		VALUES($1,'character',$2,$3,$4,false)`, f.userID, f.char.CharacterID, station, containerItem); err != nil {
		t.Fatal(err)
	}
	stock, err = f.app.pipelineSelectedStock(ctx, f.userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stock.StockLots) != 0 {
		t.Fatalf("branch exclusion was not applied to cached snapshot: %+v", stock.StockLots)
	}
	if _, err := f.app.pool.Exec(ctx, `DELETE FROM pipeline_asset_branches WHERE user_id=$1`, f.userID); err != nil {
		t.Fatal(err)
	}

	// SDE classification changes must also apply to the same cached snapshot:
	// the parent is now a known non-container, so its child is unresolved.
	if _, err := f.app.pool.Exec(ctx, `UPDATE sde_types SET group_id=18 WHERE type_id=$1`, containerType); err != nil {
		t.Fatal(err)
	}
	stock, err = f.app.pipelineSelectedStock(ctx, f.userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stock.StockLots) != 1 || stock.StockLots[0].TypeID != containerType {
		t.Fatalf("updated SDE classification was not applied to cached snapshot: %+v", stock.StockLots)
	}
	if entries, _ := f.app.pipelineCache.stats(); entries != 1 {
		t.Fatalf("cache entries = %d after fresh selection/classification passes, want 1", entries)
	}
}

func TestPipelineSnapshotCacheIsBounded(t *testing.T) {
	app := &Application{}
	app.pipelineCache.maxEntries = 2
	app.pipelineCache.maxBytes = 1 << 20
	for i := int64(1); i <= 3; i++ {
		payload := pipelineCacheTestAssetPayload(t, []esi.Asset{
			{ItemID: i, TypeID: 1230, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		})
		if _, err := app.pipelineAssetSnapshotFromPayload(i, false, i, esi.SnapAssets, payload); err != nil {
			t.Fatal(err)
		}
	}
	entries, bytes := app.pipelineCache.stats()
	if entries != 2 || bytes > app.pipelineCache.maxBytes {
		t.Fatalf("entry-bound cache stats entries=%d bytes=%d, want 2 entries within %d bytes", entries, bytes, app.pipelineCache.maxBytes)
	}

	byteApp := &Application{}
	byteApp.pipelineCache.maxEntries = 64
	byteApp.pipelineCache.maxBytes = pipelineSnapshotCacheEntryOverhead + pipelineAssetSnapshotBytesPerItem
	payload := pipelineCacheTestAssetPayload(t, []esi.Asset{
		{ItemID: 10, TypeID: 1230, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	for i := int64(1); i <= 2; i++ {
		if _, err := byteApp.pipelineAssetSnapshotFromPayload(i, false, i, esi.SnapAssets, payload); err != nil {
			t.Fatal(err)
		}
	}
	if entries, bytes := byteApp.pipelineCache.stats(); entries != 1 || bytes > byteApp.pipelineCache.maxBytes {
		t.Fatalf("byte-bound cache stats entries=%d bytes=%d, want 1 entry within %d bytes", entries, bytes, byteApp.pipelineCache.maxBytes)
	}
}

func TestPipelineSnapshotCacheDisabledInLowRAMMode(t *testing.T) {
	app := &Application{cfg: Config{lowRAMMode: true}}
	payload := pipelineCacheTestAssetPayload(t, []esi.Asset{
		{ItemID: 1, TypeID: 1230, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	})
	if _, err := app.pipelineAssetSnapshotFromPayload(1, false, 1, esi.SnapAssets, payload); err != nil {
		t.Fatal(err)
	}
	if entries, bytes := app.pipelineCache.stats(); entries != 0 || bytes != 0 {
		t.Fatalf("low-RAM cache stats entries=%d bytes=%d, want disabled", entries, bytes)
	}
}
