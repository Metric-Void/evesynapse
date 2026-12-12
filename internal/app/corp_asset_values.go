package app

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// foldCorpAssetValues counts each inventory stack once under the physical
// hangar it belongs to. Offices and unresolvable stacks are excluded.
func foldCorpAssetValues(items []esi.Asset, priceMark, priceBuy func(esi.Asset) (float64, bool)) []db.InsertCorpAssetLocationValueParams {
	places := corpAssetPlaces(items)
	rows := map[corpAssetPlace]*db.InsertCorpAssetLocationValueParams{}
	for _, item := range items {
		place, ok := places[item.ItemID]
		if !ok {
			continue
		}
		row := rows[place]
		if row == nil {
			row = &db.InsertCorpAssetLocationValueParams{LocationID: place.LocationID, LocationType: place.LocationType, Division: place.Division}
			rows[place] = row
		}
		row.TotalStacks++
		row.TotalItems += item.Quantity
		if price, ok := priceMark(item); ok {
			row.EstValue += price * float64(item.Quantity)
			row.PricedStacks++
		}
		if price, ok := priceBuy(item); ok {
			row.ValueBuy += price * float64(item.Quantity)
		}
	}
	out := make([]db.InsertCorpAssetLocationValueParams, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	return out
}

func corpAssetPayloadHash(payload string) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(payload)))
}

// refreshCorpAssetValues runs after the corporation worker pass. Folds are
// independent of account preferences and are replaced transactionally only
// while the verified source payload remains unchanged.
func (app *Application) refreshCorpAssetValues(ctx context.Context, ch db.Character, corpID int64) {
	access, err := app.queries.GetCorpSnapshotAccess(ctx, db.GetCorpSnapshotAccessParams{
		CharacterID: ch.CharacterID, CorporationID: corpID, Kind: esi.SnapCorpAssets,
	})
	if err != nil || !access.Allowed {
		return
	}
	snap, err := app.queries.GetVerifiedCorpSnapshot(ctx, db.GetVerifiedCorpSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true}, Kind: esi.SnapCorpAssets,
	})
	if err != nil {
		return
	}
	hash := corpAssetPayloadHash(snap.Payload)
	if fold, err := app.queries.GetCorpAssetFold(ctx, db.GetCorpAssetFoldParams{CharacterID: ch.CharacterID, CorporationID: corpID}); err == nil &&
		fold.PayloadHash == hash && time.Since(fold.ComputedAt) < time.Hour {
		return
	}
	var items []esi.Asset
	if err := json.Unmarshal([]byte(snap.Payload), &items); err != nil || !validAccountCorpPayload(esi.SnapCorpAssets, []byte(snap.Payload)) {
		return
	}
	typeIDs := assetTypeIDs(items)
	prices, err := app.GetItemPrices(ctx, defaultMarketRegion, typeIDs)
	if err != nil {
		logging.Errorf("corp asset values: prices for corporation %d: %v", corpID, err)
		return
	}
	abyssals := app.loadAssetAbyssals(ctx, items, typeIDs, app.abyssalWantRequester(ctx, ch.UserID))
	mark := func(it esi.Asset) (float64, bool) {
		return abyssals.priceOf(it, func(id int64) (float64, bool) {
			p, ok := prices[id]
			return p.Mark, ok && p.Mark > 0
		})
	}
	buy := func(it esi.Asset) (float64, bool) {
		return abyssals.priceOf(it, func(id int64) (float64, bool) {
			p, ok := prices[id]
			return p.Bid, ok && p.Bid > 0
		})
	}
	rows := foldCorpAssetValues(items, mark, buy)
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	q := app.queries.WithTx(tx)
	payload, err := q.LockCorpAssetSnapshot(ctx, db.LockCorpAssetSnapshotParams{
		CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true},
	})
	if err != nil || corpAssetPayloadHash(payload) != hash {
		return
	}
	if err := q.DeleteCorpAssetLocationValues(ctx, db.DeleteCorpAssetLocationValuesParams{CharacterID: ch.CharacterID, CorporationID: corpID}); err != nil {
		logging.Errorf("corp asset values: clear old fold: %v", err)
		return
	}
	for _, row := range rows {
		row.CharacterID, row.CorporationID = ch.CharacterID, corpID
		if err := q.InsertCorpAssetLocationValue(ctx, row); err != nil {
			logging.Errorf("corp asset values: store fold: %v", err)
			return
		}
	}
	if err := q.UpsertCorpAssetFold(ctx, db.UpsertCorpAssetFoldParams{
		CharacterID: ch.CharacterID, CorporationID: corpID, PayloadHash: hash, ComputedAt: time.Now().UTC(),
	}); err != nil {
		logging.Errorf("corp asset values: store marker: %v", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("corp asset values: commit fold: %v", err)
	}
}
