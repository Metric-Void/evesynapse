package app

import (
	"math"
	"reflect"
	"testing"

	"evesynapse/internal/esi"
)

func assetFuzzByte(data []byte, index int) byte {
	if len(data) == 0 {
		return 0
	}
	if index < 0 {
		index = -index
	}
	return data[index%len(data)]
}

func assetFuzzQuantity(b byte) int64 {
	switch int(b) % 10 {
	case 0:
		return math.MinInt64
	case 1:
		return -2
	case 2:
		return -1
	case 3:
		return 0
	case 4:
		return 1
	case 5:
		return 2
	case 6:
		return 3
	case 7:
		return 25
	case 8:
		return math.MaxInt64 - 1
	default:
		return math.MaxInt64
	}
}

var assetFuzzFlags = []string{
	"Hangar", "Unlocked", "Cargo", "AssetSafety", "HiSlot0", "OfficeFolder",
	"CorpSAG1", "CorpSAG3", "CorpSAG7", "HangarAll",
}

func assetFuzzItems(data []byte) []esi.Asset {
	count := 1 + int(assetFuzzByte(data, 0)%8)
	items := make([]esi.Asset, 0, count)
	for i := 0; i < count; i++ {
		itemID := int64(i + 1)
		if assetFuzzByte(data, i+1)%11 == 0 {
			// Duplicate item IDs must be rejected rather than merged.
			itemID = int64(1 + int(assetFuzzByte(data, i+2))%count)
		}
		item := esi.Asset{
			ItemID:          itemID,
			TypeID:          int64(1 + int(assetFuzzByte(data, i+3)%5)),
			Quantity:        assetFuzzQuantity(assetFuzzByte(data, i+4)),
			LocationID:      60003760,
			LocationType:    "station",
			LocationFlag:    "Hangar",
			IsBlueprintCopy: assetFuzzByte(data, i+5)&1 == 1,
		}
		switch assetFuzzByte(data, i+6) % 6 {
		case 0, 1:
			// Parent references another item ID, which may form a cycle or
			// refer to a duplicate/missing item.
			item.LocationID = int64(1 + int(assetFuzzByte(data, i+7))%count)
			item.LocationType = "item"
			item.LocationFlag = assetFuzzFlags[int(assetFuzzByte(data, i+8))%len(assetFuzzFlags)]
		case 2:
			item.LocationID = int64(700000 + int(assetFuzzByte(data, i+7)%3))
			item.LocationType = "item"
			item.LocationFlag = "Unlocked"
		case 3:
			item.LocationFlag = assetFuzzFlags[int(assetFuzzByte(data, i+8))%len(assetFuzzFlags)]
		case 4:
			item.LocationFlag = []string{"CorpSAG1", "CorpSAG2", "CorpSAG3", "CorpSAG4", "CorpSAG5", "CorpSAG6", "CorpSAG7"}[int(assetFuzzByte(data, i+7))%7]
		case 5:
			item.LocationID = 1044752365799
			item.LocationType = "structure"
			item.LocationFlag = "Hangar"
		}
		items = append(items, item)
	}
	return items
}

func assetFuzzMeta() map[int64]pipelineAssetTypeInfo {
	return map[int64]pipelineAssetTypeInfo{
		1: {Known: true, GroupID: 12, CategoryID: 2},  // container
		2: {Known: true, GroupID: 340, CategoryID: 2}, // secure container
		3: {Known: true, GroupID: 25, CategoryID: 6},  // ship
		4: {Known: true, GroupID: 18, CategoryID: 4},  // mineral
		5: {Known: false},                             // unclassified
	}
}

func assetFuzzResolver(data []byte) pipelineSiteVerifier {
	return func(locationID int64) (string, bool) {
		switch locationID {
		case 60003760:
			return "station", true
		case 1044752365799:
			return "structure", true
		case int64(700000 + int(assetFuzzByte(data, 61)%3)):
			return "structure", true
		default:
			return "", false
		}
	}
}

func assetFuzzRules(data []byte, corporate bool) pipelineAssetRules {
	location := int64(60003760)
	if assetFuzzByte(data, 62)&1 == 1 {
		location = 1044752365799
	}
	rules := pipelineAssetRules{
		Hangars:   map[pipelineHangarKey]bool{{LocationID: location, Division: 0}: true},
		Overrides: make(map[int64]map[int64]bool),
	}
	if corporate {
		for division := int32(1 + assetFuzzByte(data, 63)%7); division <= 7; division++ {
			if assetFuzzByte(data, int(division)+63)&1 == 1 || division == 3 {
				rules.Hangars[pipelineHangarKey{LocationID: location, Division: division}] = true
			}
		}
	} else {
		rules.Overrides[location] = map[int64]bool{
			int64(1 + int(assetFuzzByte(data, 64)%8)): assetFuzzByte(data, 65)&1 == 1,
		}
	}
	return rules
}

func assetFuzzCheckResolution(t *testing.T, result pipelineAssetResolution, corporate bool) {
	t.Helper()
	if result.Unresolved < 0 {
		t.Fatalf("negative unresolved count: %+v", result)
	}
	type branchKey struct {
		locationID int64
		division   int32
		branchID   int64
	}
	seenBranch := make(map[branchKey]bool)
	for _, branch := range result.Branches {
		if branch.LocationID <= 0 || branch.Quantity < 0 {
			t.Fatalf("invalid branch: %+v", branch)
		}
		key := branchKey{branch.LocationID, branch.Division, branch.BranchID}
		if seenBranch[key] {
			t.Fatalf("duplicate branch for %+v", key)
		}
		seenBranch[key] = true
		if corporate {
			if branch.Division < 1 || branch.Division > 7 || branch.BranchID != 0 || branch.ParentID != 0 {
				t.Fatalf("invalid corporate branch: %+v", branch)
			}
		} else if branch.Division != 0 {
			t.Fatalf("personal branch with division: %+v", branch)
		}
	}
	seenLot := make(map[int64]bool)
	for _, lot := range result.Lots {
		if lot.Asset.ItemID <= 0 || lot.Asset.Quantity <= 0 || lot.SiteID <= 0 || seenLot[lot.Asset.ItemID] {
			t.Fatalf("invalid or duplicate asset lot: %+v", lot)
		}
		seenLot[lot.Asset.ItemID] = true
		if lot.Corporate != corporate || lot.OwnerID != 42 || (corporate && (lot.Division < 1 || lot.Division > 7)) ||
			(!corporate && lot.Division != 0) {
			t.Fatalf("invalid asset lot ownership: %+v", lot)
		}
	}
}

func assetFuzzCycle() []esi.Asset {
	const count = 4
	items := make([]esi.Asset, 0, count)
	for i := 0; i < count; i++ {
		items = append(items, esi.Asset{
			ItemID: int64(i + 1), TypeID: 4, Quantity: 1,
			LocationID: int64(1 + (i+1)%count), LocationType: "item", LocationFlag: "Hangar",
		})
	}
	return items
}

func assetFuzzDeepChain() []esi.Asset {
	items := make([]esi.Asset, 0, assetNestMax+1)
	for i := 0; i <= assetNestMax; i++ {
		locationID := int64(60003760)
		locationType := "station"
		if i > 0 {
			locationID = int64(i)
			locationType = "item"
		}
		items = append(items, esi.Asset{
			ItemID: int64(i + 1), TypeID: 1, Quantity: 1,
			LocationID: locationID, LocationType: locationType, LocationFlag: "Hangar",
		})
	}
	return items
}

// FuzzActualAssetParentResolutionBounded exercises the pure asset-parent tree
// and resolver without any database access. It covers cyclic, duplicate,
// missing-parent and over-deep containment as well as invalid quantities,
// personal/corporate rules and strict/unclassified parent behavior.
func FuzzActualAssetParentResolutionBounded(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	f.Add([]byte{0xff, 0x00, 0x80, 0x7f, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
	f.Add([]byte{7, 0, 1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 6, 0, 7, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 2048 {
			data = data[:2048]
		}
		// A closed parent ring and a chain past assetNestMax must always be
		// rejected by tree construction and by both resolver passes.
		cycle := assetFuzzCycle()
		cycleBefore := append([]esi.Asset(nil), cycle...)
		if _, err := newPipelineAssetTree(cycle); err == nil {
			t.Fatalf("cyclic asset parents accepted: %+v", cycle)
		}
		for _, corporate := range []bool{false, true} {
			if _, err := pipelineResolveAssets(42, corporate, cycle, assetFuzzMeta(),
				pipelineAssetRules{}, nil, assetFuzzResolver(data), true); err == nil {
				t.Fatalf("resolver accepted cyclic asset parents corporate=%v", corporate)
			}
		}
		if !reflect.DeepEqual(cycle, cycleBefore) {
			t.Fatalf("cycle validation mutated input items")
		}
		deep := assetFuzzDeepChain()
		if _, err := newPipelineAssetTree(deep); err == nil {
			t.Fatalf("over-deep asset parent chain accepted: depth=%d limit=%d", len(deep), assetNestMax)
		}
		duplicate := []esi.Asset{
			{ItemID: 1, TypeID: 4, Quantity: 1, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
			{ItemID: 1, TypeID: 4, Quantity: 2, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
		}
		if _, err := newPipelineAssetTree(duplicate); err == nil {
			t.Fatalf("duplicate asset parent/item IDs accepted")
		}

		items := assetFuzzItems(data)
		itemsBefore := append([]esi.Asset(nil), items...)
		meta := assetFuzzMeta()
		metaBefore := make(map[int64]pipelineAssetTypeInfo, len(meta))
		for typeID, info := range meta {
			metaBefore[typeID] = info
		}
		verify := assetFuzzResolver(data)
		tree, treeErr := newPipelineAssetTree(items)
		if treeErr == nil {
			again, err := newPipelineAssetTree(items)
			if err != nil || !reflect.DeepEqual(tree, again) {
				t.Fatalf("asset tree not deterministic: err=%v", err)
			}
			for _, id := range []int64{1, 2, 3, 4, 5} {
				children := tree.Children[id]
				for i := 1; i < len(children); i++ {
					if children[i-1].ItemID > children[i].ItemID {
						t.Fatalf("unsorted asset children for parent %d: %+v", id, children)
					}
				}
			}
		}
		for _, corporate := range []bool{false, true} {
			rules := assetFuzzRules(data, corporate)
			for _, strict := range []bool{true, false} {
				result, err := pipelineResolveAssets(42, corporate, items, meta, rules, nil, verify, strict)
				if treeErr != nil {
					if err == nil {
						t.Fatalf("invalid asset tree accepted by resolver corporate=%v strict=%v items=%+v", corporate, strict, items)
					}
					continue
				}
				if err != nil {
					// Quantity overflow is a valid rejection for bounded
					// extreme-value inputs.
					continue
				}
				assetFuzzCheckResolution(t, result, corporate)
				again, err := pipelineResolveAssets(42, corporate, items, meta, rules, nil, verify, strict)
				if err != nil || !reflect.DeepEqual(result, again) {
					t.Fatalf("asset resolution not deterministic corporate=%v strict=%v err=%v", corporate, strict, err)
				}
			}
		}
		if !reflect.DeepEqual(items, itemsBefore) || !reflect.DeepEqual(meta, metaBefore) {
			t.Fatalf("asset resolution mutated input items or metadata")
		}
		// Missing grants never select stock.
		emptyRules := pipelineAssetRules{Hangars: map[pipelineHangarKey]bool{}}
		for _, corporate := range []bool{false, true} {
			result, err := pipelineResolveAssets(42, corporate, items, meta, emptyRules, nil, verify, true)
			if treeErr == nil && err == nil && len(result.Lots) != 0 {
				t.Fatalf("missing grants selected lots corporate=%v: %+v", corporate, result.Lots)
			}
		}
	})
}
