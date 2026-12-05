package app

// The market change feed (schema 106): what moved enough to tell
// someone, detected from the stat pack in the transaction that
// completes each region's sweep (DetectMarketChanges). The Trends
// page lists a region's feed, the item page shows a type's recent
// changes, and the notification pass tells players about changes to
// what they watch (notifyMarketEvents). Every reader takes the stored
// rows as they are.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const (
	// marketChangeKeepDays is how long feed rows are kept.
	marketChangeKeepDays = 30
)

// marketChangeRow is one feed row, display-ready.
type marketChangeRow struct {
	TypeID        int64
	Name          string
	Day           string
	Kind          string
	Label         string
	Detail        string
	Dir           string
	Detected      string
	ISKTradedDay  string
	TradesDay     string
	LowTrades     bool
	SpreadWidened bool
	HubBadge      string
	HubTitle      string
}

// describeMarketChange words one change: its label, the before and
// after, and whether it reads as up or down.
func describeMarketChange(kind string, before, after, pct float64) (label, detail, dir string) {
	switch kind {
	case "price_up", "price_down":
		label = "Price jumped"
		dir = "up"
		if kind == "price_down" {
			label, dir = "Price dropped", "down"
		}
		detail = fmt.Sprintf("7-day average price paid is %s ISK against %s over 30 days (%+.1f%%)", esi.FormatISK(after), esi.FormatISK(before), pct)
	case "supply_down":
		label, dir = "Supply fell", "down"
		detail = fmt.Sprintf("Units for sale went from %s to %s (%+.0f%%)", esi.FormatInt(int64(before)), esi.FormatInt(int64(after)), pct)
	case "spread_wide":
		label, dir = "Spread widened", "up"
		detail = fmt.Sprintf("Gap between the best sell and best buy grew from %.1f%% to %.1f%%", before, after)
	case "buy_gap":
		label, dir = "No real buyers", "down"
		detail = fmt.Sprintf("The best buy order is %s ISK against a value of %s ISK: the buy side is empty while the item trades", esi.FormatISK(after), esi.FormatISK(before))
	default:
		label = kind
	}
	return label, detail, dir
}

// marketChangeKinds are the feed's filter choices.
var marketChangeKinds = []struct{ key, label string }{
	{"", "Everything"}, {"price_up", "Price jumps"}, {"price_down", "Price drops"},
	{"supply_down", "Supply falls"}, {"spread_wide", "Spreads widening"}, {"buy_gap", "No real buyers"},
}

// marketChangesPerPage is how many feed rows one page of the Trends
// change feed shows.
const marketChangesPerPage = 50

// marketChangesForRegionFiltered reads one page (1-based) of a region's
// feed over the last days with the active ISK traded/day and trades/day
// floors enforced in SQL, and how many rows the feed holds in all.
func (app *Application) marketChangesForRegionFiltered(ctx context.Context, regionID int64, kind string, days, page int, minISK, minTrades float64) ([]marketChangeRow, int) {
	if page < 1 {
		page = 1
	}
	since := time.Now().UTC().AddDate(0, 0, -days+1).Format("2006-01-02")
	total, err := app.queries.CountMarketChangesForRegion(ctx, db.CountMarketChangesForRegionParams{
		RegionID: regionID, Since: since, Kind: kind, MinIsk: minISK, MinTrades: minTrades,
	})
	if err != nil {
		logging.Errorf("market changes: count region %d: %v", regionID, err)
		return nil, 0
	}
	rows, err := app.queries.ListMarketChangesForRegion(ctx, db.ListMarketChangesForRegionParams{
		RegionID:  regionID,
		Since:     since,
		Kind:      kind,
		MinIsk:    minISK,
		MinTrades: minTrades,
		RowLimit:  marketChangesPerPage,
		RowOffset: int64((page - 1) * marketChangesPerPage),
	})
	if err != nil {
		logging.Errorf("market changes: region %d: %v", regionID, err)
		return nil, 0
	}
	now := time.Now()
	out := make([]marketChangeRow, 0, len(rows))
	for _, r := range rows {
		label, detail, dir := describeMarketChange(r.Kind, r.Before, r.After, r.Pct)
		hubBadge, hubTitle := hubConfirmBadge(r.ConfirmedHubs)
		out = append(out, marketChangeRow{
			TypeID:        r.TypeID,
			Name:          app.typeNameOrID(ctx, r.TypeID),
			Day:           r.Day,
			Kind:          r.Kind,
			Label:         label,
			Detail:        detail,
			Dir:           dir,
			Detected:      ageText(now, r.DetectedAt),
			ISKTradedDay:  iskCompact(r.IskTraded7d),
			TradesDay:     formatTradesPerDay(r.AvgOrders7d),
			LowTrades:     r.AvgOrders7d < float64(defaultMoversMinTrades),
			SpreadWidened: r.SpreadWidened,
			HubBadge:      hubBadge,
			HubTitle:      hubTitle,
		})
	}
	return out, int(total)
}

// attachMarketChanges fills an item view's recent changes in its region.
func (app *Application) attachMarketChanges(ctx context.Context, item *marketItem) {
	if item == nil || item.Pack == nil {
		return
	}
	rows, err := app.queries.ListMarketChangesForType(ctx, db.ListMarketChangesForTypeParams{RegionID: item.RegionID, TypeID: item.TypeID})
	if err != nil {
		logging.Errorf("market changes: type %d: %v", item.TypeID, err)
		return
	}
	now := time.Now()
	for _, r := range rows {
		label, detail, dir := describeMarketChange(r.Kind, r.Before, r.After, r.Pct)
		item.Pack.Changes = append(item.Pack.Changes, marketChangeRow{
			Day: r.Day, Kind: r.Kind, Label: label, Detail: detail, Dir: dir, Detected: ageText(now, r.DetectedAt),
		})
	}
}

// watchFreshFor is how long ago a stat pack row may have been swept
// and still speak for a watched item; past it the row shows dashes.
const watchFreshFor = 6 * time.Hour

// watchMove is a watched item's estimated value (the engine's Mark) and
// its 7- and 30-day moves against its daily closes (market_value_moves),
// the same measure Trends ranks on: one measure, no fallback; a missing
// figure shows a dash. Watch rows and watch alerts both read it, so the
// number a player sees is the number that alerts them.
type watchMove struct {
	Current          float64
	Chg7, Chg30      float64
	Has7, Has30, Has bool
	// Traded is the traded 7d-vs-30d median move from market history,
	// shown beside the value moves as its own stat; it never alerts.
	Traded    float64
	HasTraded bool
}

func (app *Application) watchMove(ctx context.Context, typeID, regionID int64) watchMove {
	var m watchMove
	s, err := app.queries.GetMarketValueWatch(ctx, db.GetMarketValueWatchParams{RegionID: regionID, TypeID: typeID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("market watch: type %d in region %d: %v", typeID, regionID, err)
		}
		return m
	}
	if s.Mark <= 0 || time.Since(s.SweptAt) >= watchFreshFor {
		return m
	}
	m.Current, m.Has = s.Mark, true
	if s.Chg7d.Valid {
		m.Chg7, m.Has7 = s.Chg7d.Float64, true
	}
	if s.Chg30d.Valid {
		m.Chg30, m.Has30 = s.Chg30d.Float64, true
	}
	if s.MoverChg7v30.Valid {
		m.Traded, m.HasTraded = s.MoverChg7v30.Float64, true
	}
	return m
}

// basketMoveAlertPct is the daily move of a player's own basket, in
// percent, that earns a notification.
const basketMoveAlertPct = 5.0

// notifyMarketEvents: today's change feed rows on the items a player
// watches (each in its watched region), and their own baskets moving
// sharply over a day on complete days. Each is an event, told once.
func (app *Application) notifyMarketEvents(ctx context.Context, c *notifyCollector, userID int64) {
	src := c.source(notifyMarket, userID)
	today := time.Now().UTC().Format("2006-01-02")
	changes, err := app.queries.ListMarketChangesForWatchlist(ctx, db.ListMarketChangesForWatchlistParams{UserID: userID, Since: today})
	if err != nil {
		logging.Errorf("notify: market changes for user %d: %v", userID, err)
	} else {
		for _, ch := range changes {
			label, detail, _ := describeMarketChange(ch.Kind, ch.Before, ch.After, ch.Pct)
			c.add(notifyEvent{
				Kind: notifyMarket, Source: src,
				Key: fmt.Sprintf("mchg|%d|%d|%s|%s", ch.TypeID, ch.RegionID, ch.Day, ch.Kind),
				Title: fmt.Sprintf("%s in %s: %s. %s", app.typeNameOrID(ctx, ch.TypeID), app.marketRegionLabel(ctx, ch.RegionID),
					label, detail),
				URL: fmt.Sprintf("/market/?type=%d&region=%d", ch.TypeID, ch.RegionID),
			})
		}
	}
	baskets, err := app.queries.ListMarketBasketsFor(ctx, userID)
	if err != nil {
		logging.Errorf("notify: baskets for user %d: %v", userID, err)
		return
	}
	for _, b := range baskets {
		if !b.UserID.Valid {
			continue // presets are everyone's; only a player's own baskets alert
		}
		values, err := app.queries.ListMarketBasketValues(ctx, db.ListMarketBasketValuesParams{BasketID: b.ID, Since: time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02")})
		if err != nil || len(values) == 0 || values[len(values)-1].Day != today {
			continue
		}
		chg := basketChange(values, 1)
		if chg.Text == "" {
			continue
		}
		last := values[len(values)-1]
		prev := 0.0
		for i := len(values) - 2; i >= 0; i-- {
			if values[i].PricedItems == values[i].ItemCount && values[i].ValueSell > 0 {
				prev = values[i].ValueSell
				break
			}
		}
		if prev <= 0 || absFloat((last.ValueSell-prev)/prev*100) < basketMoveAlertPct {
			continue
		}
		c.add(notifyEvent{
			Kind: notifyMarket, Source: src,
			Key:   fmt.Sprintf("basket|%d|%s|%s", b.ID, today, chg.Dir),
			Title: fmt.Sprintf("Your basket %s moved %s in a day, to %s ISK", b.Name, chg.Text, esi.FormatISK(last.ValueSell)),
			URL:   fmt.Sprintf("/market/baskets/%d/", b.ID),
		})
	}
}
