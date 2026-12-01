package app

// Market baskets (schema 103): named lists of types priced in one hub
// region, the presets and each player's own. A basket's value per day
// is stored (market_basket_values_daily) from the stat pack: today's
// value inside the transaction that completes the region's sweep, and
// its whole history from the stored daily rows when its contents
// change. Pages read those rows, never re-pricing a basket themselves.

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	db "evesynapse/internal/db/sqlc"
)

const (
	// basketMaxItems bounds one basket's contents.
	basketMaxItems = 200
	// basketMaxPerUser bounds how many baskets one player keeps.
	basketMaxPerUser = 25
	basketNameMax    = 60
	// basketMaxQuantity bounds one type's quantity in a basket: far
	// past any real stack, and low enough that summing a basket's
	// lines can never overflow the quantity column.
	basketMaxQuantity = 1_000_000_000_000_000
	// basketValueKeepDays is how long the house-order unit values of
	// basket types are kept: the longest change (30 days) and a margin.
	basketValueKeepDays = 35
)

// refreshBasketValues prices every basket in regionID in the house
// order for day, after the region's sweep has committed and the stat
// pack holds its rows (afterRegionStore): each basket type's unit value
// is stored for the day (schema 203), any basket without house history
// is rebuilt from those stored values, today's basket values are
// written from them, values past the window are pruned, and the
// baskets' stored figures are derived, in one transaction.
func (app *Application) refreshBasketValues(ctx context.Context, regionID int64, day string) error {
	types, err := app.queries.ListMarketBasketTypesForRegion(ctx, regionID)
	if err != nil || len(types) == 0 {
		return err
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := app.storeBasketTypeValues(ctx, tx, regionID, types, day); err != nil {
		return err
	}
	q := db.New(tx)
	fresh, err := q.ListMarketBasketsWithoutHistory(ctx, regionID)
	if err != nil {
		return err
	}
	since := day
	before := day
	if t, err := time.Parse("2006-01-02", day); err == nil {
		since = basketDay(t.AddDate(0, 0, -bookTrendDays))
		before = basketDay(t.AddDate(0, 0, -basketValueKeepDays))
	}
	for _, id := range fresh {
		if _, err := q.RebuildMarketBasketValues(ctx, db.RebuildMarketBasketValuesParams{BasketID: id, Since: since}); err != nil {
			return err
		}
	}
	if _, err := q.RefreshMarketBasketValuesForRegion(ctx, db.RefreshMarketBasketValuesForRegionParams{RegionID: regionID, Day: day}); err != nil {
		return err
	}
	if err := q.PruneMarketBasketTypeValues(ctx, db.PruneMarketBasketTypeValuesParams{RegionID: regionID, Before: before}); err != nil {
		return err
	}
	ids, err := q.ListMarketBasketIDsForRegion(ctx, regionID)
	if err != nil {
		return err
	}
	if err := storeBasketFigures(ctx, tx, ids, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// storeBasketTypeValues stores day's house-order unit values for
// typeIDs in regionID: the sell side as the appraisal's sell mode
// gives it (resolveAppraisalSell: worth first) and the buy side as its
// buy mode without quantities (resolveAppraisalBuy), read through the
// stat pack (the global book for a type the region does not carry).
// A side with no price is stored NULL.
func (app *Application) storeBasketTypeValues(ctx context.Context, tx db.DBTX, regionID int64, typeIDs []int64, day string) error {
	if len(typeIDs) == 0 {
		return nil
	}
	packs, err := app.loadStatPacks(ctx, regionID, typeIDs)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	nan := math.NaN()
	ids := make([]int64, 0, len(typeIDs))
	sells := make([]float64, 0, len(typeIDs))
	buys := make([]float64, 0, len(typeIDs))
	for _, id := range typeIDs {
		sell, buy := nan, nan
		if p := packs[id]; p != nil {
			if v := resolveAppraisalSell(p.Own, p.Estimate, p.Fallback, now); v.ok && v.unit > 0 {
				sell = v.unit
			}
			if v := resolveAppraisalBuy(p.Own, p.Fallback, now); v.ok && v.unit > 0 {
				buy = v.unit
			}
		}
		ids, sells, buys = append(ids, id), append(sells, sell), append(buys, buy)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO market_basket_type_values_daily (region_id, type_id, day, unit_sell, unit_buy)
		SELECT $1, u.t, $2, NULLIF(u.s, 'NaN'), NULLIF(u.b, 'NaN')
		FROM unnest($3::bigint[], $4::float8[], $5::float8[]) AS u(t, s, b)
		ON CONFLICT (region_id, type_id, day) DO UPDATE SET
			unit_sell = excluded.unit_sell, unit_buy = excluded.unit_buy`,
		regionID, day, ids, sells, buys); err != nil {
		return fmt.Errorf("basket type values: %w", err)
	}
	return nil
}

// basketLine is one pasted line resolved or not.
type basketLine struct {
	Name     string
	Quantity int64
}

// parseBasketLines reads one item per line: a name, optionally
// followed by a quantity ("Tritanium 1000", "Tritanium x1000",
// "Tritanium\t1,000"). A line with no quantity counts one.
func parseBasketLines(text string) []basketLine {
	var out []basketLine
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		name, qty := line, int64(1)
		if i := strings.LastIndexFunc(line, unicode.IsSpace); i > 0 {
			tok := strings.TrimLeft(strings.TrimSpace(line[i:]), "xX×")
			tok = strings.ReplaceAll(tok, ",", "")
			if n, err := strconv.ParseInt(tok, 10, 64); err == nil && n > 0 {
				name, qty = strings.TrimSpace(line[:i]), n
			}
		}
		if qty > basketMaxQuantity {
			qty = basketMaxQuantity
		}
		if name != "" {
			out = append(out, basketLine{Name: name, Quantity: qty})
		}
		if len(out) > basketMaxItems {
			break
		}
	}
	return out
}

// saveBasketItems resolves pasted lines and replaces a basket's items
// and value history in one transaction. It returns the names it could
// not resolve.
func (app *Application) saveBasketItems(ctx context.Context, basketID int64, lines []basketLine) (unknown []string, err error) {
	if len(lines) > basketMaxItems {
		return nil, fmt.Errorf("a basket holds at most %d items", basketMaxItems)
	}
	names := make([]string, 0, len(lines))
	for _, l := range lines {
		names = append(names, strings.ToLower(l.Name))
	}
	resolved, err := app.queries.ResolveTypeNamesExact(ctx, names)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]int64, len(resolved))
	for _, r := range resolved {
		ids[strings.ToLower(r.Name)] = r.TypeID
	}
	merged := map[int64]int64{}
	var order []int64
	for _, l := range lines {
		id, ok := ids[strings.ToLower(l.Name)]
		if !ok {
			unknown = append(unknown, l.Name)
			continue
		}
		if _, seen := merged[id]; !seen {
			order = append(order, id)
		}
		merged[id] += l.Quantity
		if merged[id] > basketMaxQuantity {
			merged[id] = basketMaxQuantity
		}
	}
	if err := app.replaceBasketItems(ctx, basketID, order, merged); err != nil {
		return nil, err
	}
	return unknown, nil
}

// basketItemQty is one type and quantity the basket builder picked.
type basketItemQty struct {
	TypeID   int64
	Quantity int64
}

// saveBasketItemsByID replaces a basket's items from picked types,
// merging repeats with the same saturation the pasted-line path
// applies.
func (app *Application) saveBasketItemsByID(ctx context.Context, basketID int64, items []basketItemQty) error {
	if len(items) > basketMaxItems {
		return fmt.Errorf("a basket holds at most %d items", basketMaxItems)
	}
	merged := map[int64]int64{}
	var order []int64
	for _, it := range items {
		if it.TypeID <= 0 {
			continue
		}
		qty := it.Quantity
		if qty < 1 {
			qty = 1
		}
		if _, seen := merged[it.TypeID]; !seen {
			order = append(order, it.TypeID)
		}
		merged[it.TypeID] += qty
		if merged[it.TypeID] > basketMaxQuantity {
			merged[it.TypeID] = basketMaxQuantity
		}
	}
	return app.replaceBasketItems(ctx, basketID, order, merged)
}

// replaceBasketItems swaps a basket's contents and rebuilds its
// value history in one transaction.
func (app *Application) replaceBasketItems(ctx context.Context, basketID int64, order []int64, merged map[int64]int64) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := app.queries.WithTx(tx)
	if err := qtx.DeleteMarketBasketItems(ctx, basketID); err != nil {
		return err
	}
	for _, id := range order {
		if err := qtx.InsertMarketBasketItem(ctx, db.InsertMarketBasketItemParams{BasketID: basketID, TypeID: id, Quantity: merged[id]}); err != nil {
			return err
		}
	}
	if err := app.priceBasketToday(ctx, tx, qtx, basketID); err != nil {
		return err
	}
	if err := qtx.DeleteMarketBasketValues(ctx, basketID); err != nil {
		return err
	}
	if _, err := qtx.RebuildMarketBasketValues(ctx, db.RebuildMarketBasketValuesParams{BasketID: basketID, Since: basketDay(time.Now().AddDate(0, 0, -bookTrendDays))}); err != nil {
		return err
	}
	if err := storeBasketFigures(ctx, tx, []int64{basketID}, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// basketDay is the stored day key for t.
func basketDay(t time.Time) string { return t.UTC().Format("2006-01-02") }

// priceBasketToday stores today's house-order unit values for one
// basket's types in its region, so a basket created or edited between
// sweeps shows today's value at once rather than at the next sweep.
func (app *Application) priceBasketToday(ctx context.Context, tx db.DBTX, qtx *db.Queries, basketID int64) error {
	b, err := qtx.GetMarketBasket(ctx, basketID)
	if err != nil {
		return err
	}
	items, err := qtx.ListMarketBasketItemsForBaskets(ctx, []int64{basketID})
	if err != nil {
		return err
	}
	typeIDs := make([]int64, 0, len(items))
	for _, it := range items {
		typeIDs = append(typeIDs, it.TypeID)
	}
	return app.storeBasketTypeValues(ctx, tx, b.RegionID, typeIDs, basketDay(time.Now()))
}

// rebuildBasketValues replaces one basket's value history and its
// stored figures from its region's stored rows, in one transaction.
func (app *Application) rebuildBasketValues(ctx context.Context, basketID int64) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := app.queries.WithTx(tx)
	if err := app.priceBasketToday(ctx, tx, qtx, basketID); err != nil {
		return err
	}
	if err := qtx.DeleteMarketBasketValues(ctx, basketID); err != nil {
		return err
	}
	if _, err := qtx.RebuildMarketBasketValues(ctx, db.RebuildMarketBasketValuesParams{BasketID: basketID, Since: basketDay(time.Now().AddDate(0, 0, -bookTrendDays))}); err != nil {
		return err
	}
	if err := storeBasketFigures(ctx, tx, []int64{basketID}, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
