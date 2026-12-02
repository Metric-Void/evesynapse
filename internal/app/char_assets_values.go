package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Per-location and per-item asset values (schema 119, schema 208).
// The worker folds each character's stored asset snapshot into
// per-place sums (asset_location_values) and per-row entries
// (asset_item_values) priced from ItemPrice (Mark/Sell and Buy)
// plus item-aware abyssal estimates from abyssal_items. Unestimated
// mutated singletons are queued in abyssal_wants under source
// "assets" with the same daily and pending caps as appraisal.
// ---------------------------------------------------------------------------

const (
	assetAbyssalWantsPerDay  = 200
	assetAbyssalWantsPending = 5000
	abyssalWantSourceAssets  = "assets"
	assetPriceTierAbyssal    = "abyssal"
	assetPriceTierPending    = "abyssal_pending"
	assetItemUpsertBatchSize = 500
)

// assetLocValue is one place's fold, before it is stored.
type assetLocValue struct {
	LocationID   int64
	LocationType string
	EstValue     float64
	ValueBuy     float64
	PricedStacks int64
	TotalStacks  int64
	TotalItems   int64
	Ships        int64
	Volume       float64
}

// assetItemFold is one stored matrix or container-card row before upsert.
type assetItemFold struct {
	ItemID          int64
	LocationID      int64
	LocationType    string
	Division        string // ships | items | cans | can_card
	ParentItemID    int64
	AncestorIDs     []int64
	HasChildren     bool
	TypeID          int64
	GroupID         int64
	CategoryID      int64
	MetaGroup       int32
	IsShip          bool
	IsSingleton     bool
	IsBlueprintCopy bool
	IsAbyssal       bool
	Assembled       bool
	Name            string
	TypeName        string
	Quantity        int64
	Volume          float64
	EstValue        float64
	ValueBuy        float64
	HasValue        bool
	HasBuy          bool
	InsideEstValue  float64
	InsideValueBuy  float64
	InsideVolume    float64
	InsideStacks    int32
	InsideUnpriced  int32
	SubSlots        int32
	HighSlots       int32
	MidSlots        int32
	LowSlots        int32
	RigSlots        int32
	CargoStacks     int32
	PriceTier       string
	PriceAsof       time.Time
}

// assetAbyssalLookup holds one batched load of mutated types, stored
// abyssal estimates, and pending dogma fetch wants for an asset set.
type assetAbyssalLookup struct {
	mutated map[int64]bool
	items   map[int64]*db.AbyssalItem
	pending map[int64]bool
}

type assetAbyssalWantCand struct {
	itemID int64
	typeID int64
}

// loadAssetAbyssals identifies mutated types in typeIDs via
// abyssal_mappings, loads stored abyssal_items estimates for singleton
// assets of those types in one query, and optionally queues unknown
// mutated singletons in abyssal_wants under source "assets".
func (app *Application) loadAssetAbyssals(ctx context.Context, items []esi.Asset, typeIDs []int64, queueWants bool) assetAbyssalLookup {
	al := assetAbyssalLookup{}
	if len(typeIDs) == 0 {
		return al
	}
	resIDs, err := app.queries.ListAbyssalResultingTypeIDs(ctx, typeIDs)
	if err != nil {
		logging.Errorf("assets: list abyssal types: %v", err)
		return al
	}
	if len(resIDs) == 0 {
		return al
	}
	al.mutated = make(map[int64]bool, len(resIDs))
	for _, id := range resIDs {
		al.mutated[id] = true
	}

	seenItem := make(map[int64]bool)
	var mutItems []assetAbyssalWantCand
	var mutIDs []int64
	for _, it := range items {
		if !it.IsSingleton || it.Quantity != 1 || !al.mutated[it.TypeID] || seenItem[it.ItemID] {
			continue
		}
		seenItem[it.ItemID] = true
		mutIDs = append(mutIDs, it.ItemID)
		mutItems = append(mutItems, assetAbyssalWantCand{itemID: it.ItemID, typeID: it.TypeID})
	}
	if len(mutIDs) == 0 {
		return al
	}

	al.items = make(map[int64]*db.AbyssalItem, len(mutIDs))
	if rows, err := app.queries.ListAbyssalItemsByIDs(ctx, mutIDs); err != nil {
		logging.Errorf("assets: list abyssal items: %v", err)
	} else {
		for i := range rows {
			al.items[rows[i].ItemID] = &rows[i]
		}
	}

	var wantCands []assetAbyssalWantCand
	var wantIDs []int64
	al.pending = make(map[int64]bool)
	for _, c := range mutItems {
		ab := al.items[c.itemID]
		if ab == nil {
			wantCands = append(wantCands, c)
			wantIDs = append(wantIDs, c.itemID)
		} else if !ab.EstValue.Valid || ab.EstValue.Float64 <= 0 {
			// Rolls already fetched, waiting on the scoring pass.
			al.pending[c.itemID] = true
		}
	}
	if len(wantCands) == 0 {
		return al
	}
	if queueWants {
		for id, ok := range app.queueAssetAbyssalWants(ctx, wantCands) {
			if ok {
				al.pending[id] = true
			}
		}
	} else if rows, err := app.queries.ListAbyssalWantsByItems(ctx, wantIDs); err == nil {
		for _, row := range rows {
			if row.State == abyssalWantPending {
				al.pending[row.ItemID] = true
			}
		}
	}
	return al
}

// queueAssetAbyssalWants queues unknown owned mutated items under
// source "assets" with the same daily (200) and global pending (5000)
// caps used by the appraisal tool and market API.
func (app *Application) queueAssetAbyssalWants(ctx context.Context, cands []assetAbyssalWantCand) map[int64]bool {
	out := make(map[int64]bool, len(cands))
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.itemID
	}
	wantState := make(map[int64]string)
	if rows, err := app.queries.ListAbyssalWantsByItems(ctx, ids); err == nil {
		for _, row := range rows {
			wantState[row.ItemID] = row.State
		}
	}
	sourceLeft, globalLeft := -1, -1
	now := time.Now().UTC()
	for _, c := range cands {
		if state, ok := wantState[c.itemID]; ok {
			out[c.itemID] = state == abyssalWantPending
			continue
		}
		if sourceLeft < 0 {
			sourceLeft, globalLeft = 0, 0
			if n, err := app.queries.CountAbyssalWantsBySourceSince(ctx, db.CountAbyssalWantsBySourceSinceParams{
				Source: abyssalWantSourceAssets, Since: now.Add(-24 * time.Hour),
			}); err == nil {
				if left := assetAbyssalWantsPerDay - n; left > 0 {
					sourceLeft = int(left)
				}
			}
			if n, err := app.queries.CountPendingAbyssalWants(ctx); err == nil {
				if left := assetAbyssalWantsPending - n; left > 0 {
					globalLeft = int(left)
				}
			}
		}
		if sourceLeft == 0 || globalLeft == 0 {
			continue
		}
		if _, err := app.queries.AddAbyssalWant(ctx, db.AddAbyssalWantParams{
			ItemID: c.itemID, TypeID: c.typeID, KeyID: sql.NullInt64{},
			Source: abyssalWantSourceAssets, RequestedAt: now,
		}); err != nil {
			logging.Errorf("assets: queue abyssal %d: %v", c.itemID, err)
			continue
		}
		sourceLeft--
		globalLeft--
		out[c.itemID] = true
	}
	return out
}

// priceOf returns the unit price for one asset: for a mutated type,
// its stored per-item abyssal estimate (never a market type price);
// for everything else, the type-level ItemPrice callback.
func (al assetAbyssalLookup) priceOf(it esi.Asset, fallback func(int64) (float64, bool)) (float64, bool) {
	if al.mutated[it.TypeID] {
		if it.IsSingleton && it.Quantity == 1 {
			if ab := al.items[it.ItemID]; ab != nil && ab.EstValue.Valid && ab.EstValue.Float64 > 0 {
				return ab.EstValue.Float64, true
			}
		}
		return 0, false
	}
	return fallback(it.TypeID)
}

// provenance returns the abyssal price tier and timestamp for one
// mutated singleton asset, or ("", zero) for ordinary items.
func (al assetAbyssalLookup) provenance(it esi.Asset) (string, time.Time) {
	if !al.mutated[it.TypeID] || !it.IsSingleton || it.Quantity != 1 {
		return "", time.Time{}
	}
	if ab := al.items[it.ItemID]; ab != nil && ab.EstValue.Valid && ab.EstValue.Float64 > 0 {
		if ab.ScoredAt.Valid {
			return assetPriceTierAbyssal, ab.ScoredAt.Time
		}
		return assetPriceTierAbyssal, ab.FetchedAt
	}
	if al.pending[it.ItemID] {
		return assetPriceTierPending, time.Time{}
	}
	return "", time.Time{}
}

// formatAssetPriceNote words the sub-label for an abyssal price or
// pending roll request in plain English.
func formatAssetPriceNote(tier string, asof time.Time, now time.Time) string {
	switch tier {
	case assetPriceTierAbyssal:
		if !asof.IsZero() {
			return "abyssal estimate · " + agoLabel(now.Sub(asof))
		}
		return "abyssal estimate"
	case assetPriceTierPending:
		return "Rolls requested"
	default:
		return ""
	}
}

// foldAssetLocationValues groups one character's asset rows by the
// place each is really in (the location of its outermost
// container) and values them. Every row filed under a place counts
// toward its stacks, items and value, fitted modules and cargo
// included; ships and volume count top-level rows only, a fitted
// ship being one hangar entry whose own volume is its size.
//
// The lookups come in as functions so the math is testable without
// a database: isShip decides the ship rows, price values one unit
// of an asset (item-aware for mutated singletons), and volume gives
// one unit's m3.
func foldAssetLocationValues(items []esi.Asset, isShip func(typeID int64) bool, price func(it esi.Asset) (float64, bool), volume func(typeID int64) float64) []assetLocValue {
	byID := make(map[int64]esi.Asset, len(items))
	for _, it := range items {
		byID[it.ItemID] = it
	}
	// placeOf walks the containment chain to the outermost item,
	// whose location is the place. The walk is bounded the same
	// way the page's nesting is (assetNestMax), so a damaged or
	// looping snapshot still folds somewhere harmless.
	placeOf := func(it esi.Asset) (int64, string, bool) {
		cur := it
		top := true
		for depth := 0; depth < assetNestMax; depth++ {
			parent, inside := byID[cur.LocationID]
			if !inside || parent.ItemID == cur.ItemID {
				break
			}
			top = false
			cur = parent
		}
		return cur.LocationID, cur.LocationType, top
	}

	byLoc := make(map[int64]*assetLocValue)
	var order []int64
	for _, it := range items {
		locID, locType, _ := placeOf(it)
		row, ok := byLoc[locID]
		if !ok {
			row = &assetLocValue{LocationID: locID, LocationType: locType}
			byLoc[locID] = row
			order = append(order, locID)
		}
		row.TotalStacks++
		row.TotalItems += it.Quantity
		if unit, ok := price(it); ok {
			row.PricedStacks++
			row.EstValue += unit * float64(it.Quantity)
		}
	}
	// Ships and volume are properties of the top level: what sits
	// directly in the place.
	for _, it := range items {
		locID, _, top := placeOf(it)
		if !top {
			continue
		}
		row := byLoc[locID]
		if isShip(it.TypeID) {
			row.Ships++
		}
		row.Volume += volume(it.TypeID) * float64(it.Quantity)
	}
	out := make([]assetLocValue, 0, len(order))
	for _, locID := range order {
		out = append(out, *byLoc[locID])
	}
	return out
}

type assetFoldMeta struct {
	isShip     func(int64) bool
	isAbyssal  func(int64) bool
	priceMark  func(esi.Asset) (float64, bool)
	priceBuy   func(esi.Asset) (float64, bool)
	provenance func(esi.Asset) (string, time.Time)
	volume     func(int64) float64
	groupID    func(int64) int64
	categoryID func(int64) int64
	metaGroup  func(int64) int32
	typeName   func(int64) string
	givenName  func(int64) string
}

// foldAssetItemValues folds one character's asset snapshot into the
// per-row table the Assets page sorts, filters, and pages in SQL:
// top-level ships (carrying their full subtree value and loadout),
// top-level plain stacks, top-level non-empty station containers,
// and stacks inside station containers. Items inside ships are
// excluded as standalone rows because they ride the ship's row.
func foldAssetItemValues(items []esi.Asset, m assetFoldMeta) []assetItemFold {
	byID := make(map[int64]esi.Asset, len(items))
	children := make(map[int64][]esi.Asset)
	for _, it := range items {
		byID[it.ItemID] = it
	}
	for _, it := range items {
		if _, inside := byID[it.LocationID]; inside && it.LocationID != it.ItemID {
			children[it.LocationID] = append(children[it.LocationID], it)
		}
	}

	placeOf := func(it esi.Asset) (int64, string, []esi.Asset) {
		cur := it
		var containers []esi.Asset
		for depth := 0; depth < assetNestMax; depth++ {
			parent, inside := byID[cur.LocationID]
			if !inside || parent.ItemID == cur.ItemID {
				break
			}
			containers = append([]esi.Asset{parent}, containers...)
			cur = parent
		}
		return cur.LocationID, cur.LocationType, containers
	}

	type subStats struct {
		markVal     float64
		buyVal      float64
		markPriced  int
		buyPriced   int
		totalStacks int
		insideVol   float64
	}
	subtree := func(root esi.Asset) subStats {
		type node struct {
			it    esi.Asset
			depth int
		}
		var st subStats
		stack := []node{{root, 0}}
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			st.totalStacks++
			if n.depth > 0 {
				st.insideVol += m.volume(n.it.TypeID) * float64(n.it.Quantity)
			}
			if unit, ok := m.priceMark(n.it); ok {
				st.markPriced++
				st.markVal += unit * float64(n.it.Quantity)
			}
			if unit, ok := m.priceBuy(n.it); ok {
				st.buyPriced++
				st.buyVal += unit * float64(n.it.Quantity)
			}
			if n.depth < assetNestMax {
				for _, child := range children[n.it.ItemID] {
					stack = append(stack, node{child, n.depth + 1})
				}
			}
		}
		return st
	}

	out := make([]assetItemFold, 0, len(items))
	for _, it := range items {
		locID, locType, containers := placeOf(it)
		if len(containers) > 0 && m.isShip(containers[0].TypeID) {
			continue
		}
		isShip := m.isShip(it.TypeID)
		kids := children[it.ItemID]
		hasChildren := len(kids) > 0

		var parentItemID int64
		var ancestorIDs []int64
		if len(containers) > 0 {
			parentItemID = containers[len(containers)-1].ItemID
			ancestorIDs = make([]int64, len(containers))
			for i, c := range containers {
				ancestorIDs[i] = c.ItemID
			}
		}

		division := "items"
		switch {
		case len(containers) > 0:
			division = "cans"
		case isShip:
			division = "ships"
		case hasChildren:
			division = "can_card"
		}

		name := m.typeName(it.TypeID)
		typeName := ""
		if given := m.givenName(it.ItemID); given != "" {
			typeName = name
			name = given
		}

		row := assetItemFold{
			ItemID:          it.ItemID,
			LocationID:      locID,
			LocationType:    locType,
			Division:        division,
			ParentItemID:    parentItemID,
			AncestorIDs:     ancestorIDs,
			HasChildren:     hasChildren,
			TypeID:          it.TypeID,
			GroupID:         m.groupID(it.TypeID),
			CategoryID:      m.categoryID(it.TypeID),
			MetaGroup:       m.metaGroup(it.TypeID),
			IsShip:          isShip,
			IsSingleton:     it.IsSingleton,
			IsBlueprintCopy: it.IsBlueprintCopy,
			IsAbyssal:       m.isAbyssal(it.TypeID),
			Assembled:       isShip && it.IsSingleton && it.Quantity == 1,
			Name:            name,
			TypeName:        typeName,
			Quantity:        it.Quantity,
			Volume:          m.volume(it.TypeID) * float64(it.Quantity),
		}

		ownMUnit, ownMOK := m.priceMark(it)
		ownBUnit, ownBOK := m.priceBuy(it)
		ownM := ownMUnit * float64(it.Quantity)
		ownB := ownBUnit * float64(it.Quantity)

		switch {
		case division == "ships":
			st := subtree(it)
			row.EstValue = st.markVal
			row.HasValue = st.markPriced > 0
			row.ValueBuy = st.buyVal
			row.HasBuy = st.buyPriced > 0
			row.InsideStacks = int32(st.totalStacks - 1)
			for _, kid := range kids {
				switch assetFlagFamily(kid.LocationFlag) {
				case "sub":
					row.SubSlots += int32(kid.Quantity)
				case "high":
					row.HighSlots += int32(kid.Quantity)
				case "mid":
					row.MidSlots += int32(kid.Quantity)
				case "low":
					row.LowSlots += int32(kid.Quantity)
				case "rig":
					row.RigSlots += int32(kid.Quantity)
				default:
					row.CargoStacks++
				}
			}
		case !isShip && hasChildren:
			st := subtree(it)
			insideM := st.markVal
			insidePriced := st.markPriced
			if ownMOK {
				insideM -= ownM
				insidePriced--
			}
			insideB := st.buyVal
			if ownBOK {
				insideB -= ownB
			}
			insideStacks := st.totalStacks - 1
			row.InsideEstValue = insideM
			row.InsideValueBuy = insideB
			row.InsideVolume = st.insideVol
			row.InsideStacks = int32(insideStacks)
			row.InsideUnpriced = int32(insideStacks - insidePriced)
			if division == "can_card" {
				row.EstValue = insideM
				row.HasValue = insidePriced > 0 && insideM > 0
				row.ValueBuy = insideB
				row.HasBuy = insideB > 0
			} else {
				row.EstValue = ownM
				row.HasValue = ownMOK
				row.ValueBuy = ownB
				row.HasBuy = ownBOK
			}
		default:
			row.EstValue = ownM
			row.HasValue = ownMOK
			row.ValueBuy = ownB
			row.HasBuy = ownBOK
			if m.provenance != nil {
				row.PriceTier, row.PriceAsof = m.provenance(it)
			}
		}

		out = append(out, row)
	}
	return out
}

// refreshAssetLocationValues folds a character's stored asset
// snapshot into asset_location_values and asset_item_values when the
// snapshot has advanced past the last fold, when asset_item_values
// is not yet populated, or when a pending abyssal item was scored.
func (app *Application) refreshAssetLocationValues(ctx context.Context, ch db.Character) {
	app.foldAssetLocationValues(ctx, ch, false)
}

// foldAssetLocationValues runs the fold for one character. With
// force set, the snapshot watermark is skipped so a one-time
// backfill can re-fold existing snapshots after a schema or pricing
// change.
func (app *Application) foldAssetLocationValues(ctx context.Context, ch db.Character, force bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: esi.SnapAssets})
	if err != nil {
		return // no asset snapshot yet, nothing to fold
	}
	if !force {
		latest, err := app.queries.GetAssetLocationValueLatest(ctx, db.GetAssetLocationValueLatestParams{
			UserID: ch.UserID, CharacterID: ch.CharacterID,
		})
		if err == nil && !snap.FetchedAt.After(latest) {
			hasRows, hErr := app.queries.HasAssetItemValuesForCharacter(ctx, db.HasAssetItemValuesForCharacterParams{
				UserID: ch.UserID, CharacterID: ch.CharacterID,
			})
			newlyScored, sErr := app.queries.HasNewlyScoredAssetAbyssals(ctx, db.HasNewlyScoredAssetAbyssalsParams{
				UserID: ch.UserID, CharacterID: ch.CharacterID,
			})
			if hErr == nil && hasRows && sErr == nil && !newlyScored {
				return // the stored folds already cover this snapshot
			}
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("worker: asset values watermark for character %d: %v", ch.CharacterID, err)
			return
		}
	}

	var items []esi.Asset
	if err := json.Unmarshal([]byte(snap.Payload), &items); err != nil {
		logging.Errorf("worker: asset values decode for character %d: %v", ch.CharacterID, err)
		return
	}

	typeIDs := make([]int64, 0, len(items))
	seen := make(map[int64]bool, len(items))
	var singles []int64
	for _, it := range items {
		if !seen[it.TypeID] {
			seen[it.TypeID] = true
			typeIDs = append(typeIDs, it.TypeID)
		}
		if it.IsSingleton {
			singles = append(singles, it.ItemID)
		}
	}
	itemPrices, err := app.GetItemPrices(ctx, defaultMarketRegion, typeIDs)
	if err != nil {
		logging.Errorf("worker: asset values prices for character %d: %v", ch.CharacterID, err)
	}
	abyssals := app.loadAssetAbyssals(ctx, items, typeIDs, !app.isDemoUser(ctx, ch.UserID))

	typeMark := func(typeID int64) (float64, bool) {
		ip, ok := itemPrices[typeID]
		if !ok {
			return 0, false
		}
		v := ip.Mark
		if v <= 0 {
			v = ip.Sell
		}
		return v, v > 0
	}
	typeBuy := func(typeID int64) (float64, bool) {
		ip, ok := itemPrices[typeID]
		if !ok || ip.Buy <= 0 {
			return 0, false
		}
		return ip.Buy, true
	}
	priceMark := func(it esi.Asset) (float64, bool) {
		return abyssals.priceOf(it, typeMark)
	}
	priceBuy := func(it esi.Asset) (float64, bool) {
		return abyssals.priceOf(it, typeBuy)
	}

	shipSet := make(map[int64]bool)
	if ids, err := app.queries.ListSDEShipTypeIDs(ctx, typeIDs); err != nil {
		logging.Errorf("worker: asset values ship types for character %d: %v", ch.CharacterID, err)
	} else {
		for _, id := range ids {
			shipSet[id] = true
		}
	}
	volumes := make(map[int64]float64)
	if rows, err := app.queries.ListSDETypePhysicsByIDs(ctx, typeIDs); err != nil {
		logging.Errorf("worker: asset values volumes for character %d: %v", ch.CharacterID, err)
	} else {
		for _, row := range rows {
			volumes[row.TypeID] = row.Volume
		}
	}
	metaGroups := make(map[int64]int32)
	if rows, err := app.queries.ListAssetTypeMetaGroups(ctx, typeIDs); err != nil {
		logging.Errorf("worker: asset values meta groups for character %d: %v", ch.CharacterID, err)
	} else {
		for _, row := range rows {
			metaGroups[row.TypeID] = int32(row.Value)
		}
	}
	categories := make(map[int64]int64)
	if rows, err := app.queries.ListSDETypeCategories(ctx, typeIDs); err != nil {
		logging.Errorf("worker: asset values categories for character %d: %v", ch.CharacterID, err)
	} else {
		for _, row := range rows {
			categories[row.TypeID] = row.CategoryID
		}
	}
	typeNames := app.esi.CachedTypeNames(ctx, typeIDs)
	groupIDs := app.esi.CachedTypeGroups(ctx, typeIDs)
	givenNames := make(map[int64]string)
	if len(singles) > 0 {
		if rows, err := app.queries.ListItemNamesByIDs(ctx, singles); err != nil {
			logging.Errorf("worker: asset values item names for character %d: %v", ch.CharacterID, err)
		} else {
			for _, row := range rows {
				if row.Name != "" {
					givenNames[row.ItemID] = row.Name
				}
			}
		}
	}

	folded := foldAssetLocationValues(items,
		func(typeID int64) bool { return shipSet[typeID] },
		priceMark,
		func(typeID int64) float64 { return volumes[typeID] })
	foldedBuy := foldAssetLocationValues(items,
		func(typeID int64) bool { return shipSet[typeID] },
		priceBuy,
		func(typeID int64) float64 { return volumes[typeID] })
	buyByLoc := make(map[int64]float64, len(foldedBuy))
	for _, b := range foldedBuy {
		buyByLoc[b.LocationID] = b.EstValue
	}

	itemRows := foldAssetItemValues(items, assetFoldMeta{
		isShip:     func(id int64) bool { return shipSet[id] },
		isAbyssal:  func(id int64) bool { return abyssals.mutated[id] },
		priceMark:  priceMark,
		priceBuy:   priceBuy,
		provenance: abyssals.provenance,
		volume:     func(id int64) float64 { return volumes[id] },
		groupID:    func(id int64) int64 { return groupIDs[id] },
		categoryID: func(id int64) int64 { return categories[id] },
		metaGroup:  func(id int64) int32 { return metaGroups[id] },
		typeName: func(id int64) string {
			if n, ok := typeNames[id]; ok {
				return n
			}
			return fmt.Sprintf("Type #%d", id)
		},
		givenName: func(itemID int64) string { return givenNames[itemID] },
	})

	now := time.Now().UTC()
	keep := make([]int64, 0, len(folded))
	for _, row := range folded {
		if err := app.queries.UpsertAssetLocationValue(ctx, db.UpsertAssetLocationValueParams{
			UserID: ch.UserID, CharacterID: ch.CharacterID,
			LocationID: row.LocationID, LocationType: row.LocationType,
			EstValue: row.EstValue, ValueBuy: buyByLoc[row.LocationID], PricedStacks: row.PricedStacks,
			TotalStacks: row.TotalStacks, TotalItems: row.TotalItems,
			Ships: row.Ships, Volume: row.Volume, ComputedAt: now,
		}); err != nil {
			logging.Errorf("worker: asset values store for character %d: %v", ch.CharacterID, err)
			return
		}
		keep = append(keep, row.LocationID)
	}
	if len(keep) == 0 {
		err = app.queries.DeleteAssetLocationValuesForCharacter(ctx, db.DeleteAssetLocationValuesForCharacterParams{
			UserID: ch.UserID, CharacterID: ch.CharacterID,
		})
	} else {
		err = app.queries.DeleteAssetLocationValuesExcept(ctx, db.DeleteAssetLocationValuesExceptParams{
			UserID: ch.UserID, CharacterID: ch.CharacterID, KeepLocationIds: keep,
		})
	}
	if err != nil {
		logging.Errorf("worker: asset values sweep for character %d: %v", ch.CharacterID, err)
	}

	if err := app.storeAssetItemValues(ctx, ch.UserID, ch.CharacterID, itemRows, now); err != nil {
		logging.Errorf("worker: asset item values store for character %d: %v", ch.CharacterID, err)
	}
}

func (app *Application) storeAssetItemValues(ctx context.Context, userID, charID int64, rows []assetItemFold, now time.Time) error {
	if len(rows) == 0 {
		return app.queries.DeleteAssetItemValuesForCharacter(ctx, db.DeleteAssetItemValuesForCharacterParams{
			UserID: userID, CharacterID: charID,
		})
	}
	for start := 0; start < len(rows); start += assetItemUpsertBatchSize {
		end := min(start+assetItemUpsertBatchSize, len(rows))
		batch := rows[start:end]
		n := len(batch)
		p := db.UpsertAssetItemValuesBatchParams{
			UserID:            userID,
			CharacterID:       charID,
			ComputedAt:        now,
			ItemIds:           make([]int64, n),
			LocationIds:       make([]int64, n),
			LocationTypes:     make([]string, n),
			Divisions:         make([]string, n),
			ParentItemIds:     make([]int64, n),
			AncestorCsvs:      make([]string, n),
			HasChildrens:      make([]bool, n),
			TypeIds:           make([]int64, n),
			GroupIds:          make([]int64, n),
			CategoryIds:       make([]int64, n),
			MetaGroups:        make([]int32, n),
			IsShips:           make([]bool, n),
			IsSingletons:      make([]bool, n),
			IsBlueprintCopies: make([]bool, n),
			IsAbyssals:        make([]bool, n),
			Assembleds:        make([]bool, n),
			Names:             make([]string, n),
			TypeNames:         make([]string, n),
			Quantities:        make([]int64, n),
			Volumes:           make([]float64, n),
			EstValues:         make([]float64, n),
			ValueBuys:         make([]float64, n),
			HasValues:         make([]bool, n),
			HasBuys:           make([]bool, n),
			InsideEstValues:   make([]float64, n),
			InsideValueBuys:   make([]float64, n),
			InsideVolumes:     make([]float64, n),
			InsideStackss:     make([]int32, n),
			InsideUnpriceds:   make([]int32, n),
			SubSlotss:         make([]int32, n),
			HighSlotss:        make([]int32, n),
			MidSlotss:         make([]int32, n),
			LowSlotss:         make([]int32, n),
			RigSlotss:         make([]int32, n),
			CargoStackss:      make([]int32, n),
			PriceTiers:        make([]string, n),
			PriceAsofUnixs:    make([]int64, n),
		}
		for i, r := range batch {
			p.ItemIds[i] = r.ItemID
			p.LocationIds[i] = r.LocationID
			p.LocationTypes[i] = r.LocationType
			p.Divisions[i] = r.Division
			p.ParentItemIds[i] = r.ParentItemID
			if len(r.AncestorIDs) > 0 {
				parts := make([]string, len(r.AncestorIDs))
				for j, id := range r.AncestorIDs {
					parts[j] = strconv.FormatInt(id, 10)
				}
				p.AncestorCsvs[i] = strings.Join(parts, ",")
			}
			p.HasChildrens[i] = r.HasChildren
			p.TypeIds[i] = r.TypeID
			p.GroupIds[i] = r.GroupID
			p.CategoryIds[i] = r.CategoryID
			p.MetaGroups[i] = r.MetaGroup
			p.IsShips[i] = r.IsShip
			p.IsSingletons[i] = r.IsSingleton
			p.IsBlueprintCopies[i] = r.IsBlueprintCopy
			p.IsAbyssals[i] = r.IsAbyssal
			p.Assembleds[i] = r.Assembled
			p.Names[i] = r.Name
			p.TypeNames[i] = r.TypeName
			p.Quantities[i] = r.Quantity
			p.Volumes[i] = r.Volume
			p.EstValues[i] = r.EstValue
			p.ValueBuys[i] = r.ValueBuy
			p.HasValues[i] = r.HasValue
			p.HasBuys[i] = r.HasBuy
			p.InsideEstValues[i] = r.InsideEstValue
			p.InsideValueBuys[i] = r.InsideValueBuy
			p.InsideVolumes[i] = r.InsideVolume
			p.InsideStackss[i] = r.InsideStacks
			p.InsideUnpriceds[i] = r.InsideUnpriced
			p.SubSlotss[i] = r.SubSlots
			p.HighSlotss[i] = r.HighSlots
			p.MidSlotss[i] = r.MidSlots
			p.LowSlotss[i] = r.LowSlots
			p.RigSlotss[i] = r.RigSlots
			p.CargoStackss[i] = r.CargoStacks
			p.PriceTiers[i] = r.PriceTier
			if !r.PriceAsof.IsZero() {
				p.PriceAsofUnixs[i] = r.PriceAsof.UTC().Unix()
			}
		}
		if err := app.queries.UpsertAssetItemValuesBatch(ctx, p); err != nil {
			return err
		}
	}
	return app.queries.DeleteAssetItemValuesOlder(ctx, db.DeleteAssetItemValuesOlderParams{
		UserID: userID, CharacterID: charID, FoldAt: now,
	})
}
