package contracts

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// The rolled item page (/items/abyssal/{itemID}/): one mutated item,
// the exact roll, as the stored corpus knows it. Its rolls and our
// estimate (the contract page's abyssal panel), our estimate over
// time beside every ask it was listed at (abyssal_item_values_daily
// and abyssal_sightings), and every contract it was seen in with how
// each ended. Read from stored rows only, like the contract pages.

// abyssalItemView is the page's model.
type abyssalItemView struct {
	Found  bool
	ItemID int64
	TypeID int64
	Name   string
	Panel  *abyssalPanel
	Chart  *abyssalChart
	// Listings is every contract the item was seen in, newest first
	// (at most 100); Open the ones still listed with a contract page.
	Listings []abyssalListing
	Open     []abyssalListing
	// LeftEarly is true when a listing left early, which the list's
	// footnote explains.
	LeftEarly bool
	LastSold  *abyssalListing
	LastAsk   *abyssalListing
	// FirstSeen and LastSeen word the item's time in the corpus.
	FirstSeen, LastSeen string
	// SimilarHref is contract search for other rolls of the module.
	SimilarHref string
}

// abyssalListing is one contract the item was seen in.
type abyssalListing struct {
	ContractID int64
	Href       string // the contract page, "" once the contract is no longer stored
	Kind       string // "Item exchange" or "Auction"
	Price      string // the ask (an auction's starting bid), formatted ISK
	Region     string
	Listed     string // when it was first seen
	Ended      string // when it left, "" while listed
	Status     string // Listed now, Sold, Left early, Expired
	StatusKey  string // open, sold, gone, expired: the status chip's class
	Open       bool
}

// abyssalItemDate is how the page dates a listing.
const abyssalItemDate = "Jan 2, 2006"

func (app *mod) handleAbyssalItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	id, err := strconv.ParseInt(chi.URLParam(r, "itemID"), 10, 64)
	if err != nil || id <= 0 {
		data.AbyssalItem = &abyssalItemView{}
		app.deps.Render(ctx, w, http.StatusNotFound, "abyssal_item.html", data)
		return
	}
	view, ok := app.buildAbyssalItemView(ctx, id, time.Now().UTC())
	data.AbyssalItem = view
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	app.deps.Render(ctx, w, status, "abyssal_item.html", data)
}

// buildAbyssalItemView reads one rolled item's stored rows: ok is false
// when the corpus has no such item.
func (app *mod) buildAbyssalItemView(ctx context.Context, itemID int64, now time.Time) (*abyssalItemView, bool) {
	view := &abyssalItemView{ItemID: itemID}
	ab, err := app.queries.GetAbyssalItem(ctx, itemID)
	if err != nil {
		return view, false
	}
	view.Found = true
	view.TypeID = ab.TypeID
	view.Name = app.deps.TypeNameOrID(ctx, ab.TypeID)
	view.Panel = app.abyssalPanel(ctx, ab)
	view.SimilarHref = "/contracts/search/?q_item=" + url.QueryEscape(view.Name)

	days, err := app.queries.ListAbyssalItemValuesDaily(ctx, db.ListAbyssalItemValuesDailyParams{
		ItemID: itemID, Since: now.AddDate(-1, 0, 0),
	})
	if err != nil {
		logging.Errorf("abyssal item %d: value history: %v", itemID, err)
	}
	rows, err := app.queries.ListAbyssalItemListings(ctx, itemID)
	if err != nil {
		logging.Errorf("abyssal item %d: listings: %v", itemID, err)
	}

	regions := map[int64]string{}
	regionName := func(id int64) string {
		if name, ok := regions[id]; ok {
			return name
		}
		name := fmt.Sprintf("Region #%d", id)
		if reg, err := app.queries.GetSDERegion(ctx, id); err == nil && reg.Name != "" {
			name = reg.Name
		}
		regions[id] = name
		return name
	}
	var asks []abyssalChartAsk
	for _, row := range rows {
		l := abyssalListing{
			ContractID: row.ContractID,
			Kind:       "Item exchange",
			Price:      esi.FormatISK(row.Price) + " ISK",
			Region:     regionName(row.RegionID),
			Listed:     row.FirstSeenAt.Format(abyssalItemDate),
		}
		if row.ContractType == "auction" {
			l.Kind = "Auction"
		}
		if row.Stored {
			l.Href = fmt.Sprintf("/contracts/search/%d/", row.ContractID)
		}
		switch {
		case !row.DepartedAt.Valid:
			l.Status, l.StatusKey, l.Open = "Listed now", "open", true
		case row.SoldAt.Valid:
			l.Status, l.StatusKey = "Sold", "sold"
			l.Ended = row.SoldAt.Time.Format(abyssalItemDate)
		case row.DepartKind.String == "vanished":
			l.Status, l.StatusKey = "Left early", "gone"
			view.LeftEarly = true
			l.Ended = row.DepartedAt.Time.Format(abyssalItemDate)
		default:
			l.Status, l.StatusKey = "Expired", "expired"
			l.Ended = row.DepartedAt.Time.Format(abyssalItemDate)
		}
		view.Listings = append(view.Listings, l)
		if l.Open && l.Href != "" {
			view.Open = append(view.Open, l)
		}
		if row.ContractType == "item_exchange" && row.Price > 0 {
			asks = append(asks, abyssalChartAsk{At: row.FirstSeenAt, Price: row.Price, Sold: row.SoldAt.Valid})
			if view.LastAsk == nil {
				ask := l
				view.LastAsk = &ask
			}
			if view.LastSold == nil && row.SoldAt.Valid {
				sold := l
				view.LastSold = &sold
			}
		}
	}
	if n := len(rows); n > 0 {
		view.FirstSeen = rows[n-1].FirstSeenAt.Format(abyssalItemDate)
		view.LastSeen = app.deps.AgeText(rows[0].LastSeenAt)
	}

	chartDays := make([]abyssalChartDay, 0, len(days))
	for _, d := range days {
		cd := abyssalChartDay{At: d.Day, Value: d.Value}
		if d.RangeLow.Valid && d.RangeHigh.Valid {
			cd.RangeLo, cd.RangeHi = d.RangeLow.Float64, d.RangeHigh.Float64
		}
		chartDays = append(chartDays, cd)
	}
	if c, ok := buildAbyssalChart(chartDays, asks, now); ok {
		view.Chart = c
	}
	return view, true
}
