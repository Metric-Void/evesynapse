package app

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"

	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Live regions: pending states that fill themselves in. A page rendered
// while data is still warming carries a live region (data-live-region +
// data-poll-url + data-poll-state); app.js polls the fragment endpoint
// and swaps the section in when its state leaves pending, then stops.
// Without JavaScript the pending text and a manual reload remain.
//
// Every fragment renders from stored rows only, so polling is cheap.
// ---------------------------------------------------------------------------

// renderFragment executes one named define from a page template
// (history-section and trader-section in market.html, pilot-fragment
// in pilot.html, type-description in items.html) with the same
// link helpers the full pages use.
func (app *Application) renderFragment(w http.ResponseWriter, page, define string, data any) {
	app.renderFragmentStatus(w, http.StatusOK, page, define, data)
}

// renderFragmentStatus is renderFragment with a status of the caller's
// choosing (the planner answers a refused move with a 409 and the editor
// carrying the reason).
func (app *Application) renderFragmentStatus(w http.ResponseWriter, status int, page, define string, data any) {
	buf, err := executeFragment(page, define, data)
	if err != nil {
		logging.Errorf("%v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// executeFragment renders one define of a page's template set, with
// the shared partials every fragment may call, into a buffer: the
// fragment handlers write it out, the live feeds (livefeed.go) send
// it down a stream.
func executeFragment(page, define string, data any) (*bytes.Buffer, error) {
	ts, err := parsedTemplate(&fragmentTemplates, "fragment", page, "templates/balancechart.html", "templates/walletflow.html", "templates/charselector.html", "templates/fit_workbench.html", "templates/item_components.html", "templates/locked.html", "templates/sectiontabs.html", "templates/historysection.html", "templates/abyssalhowto.html", "templates/contractcards.html", "templates/fleetparts.html", "templates/pager.html", "templates/chain_map.html")
	if err != nil {
		return nil, fmt.Errorf("parse fragment template %s: %w", page, err)
	}
	buf := new(bytes.Buffer)
	if err := ts.ExecuteTemplate(buf, define, data); err != nil {
		return nil, fmt.Errorf("execute fragment %s/%s: %w", page, define, err)
	}
	return buf, nil
}

// handleMarketHistoryFragment re-renders just the price-history
// section of the market item view from stored rows.
func (app *Application) handleMarketHistoryFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	typeID, terr := strconv.ParseInt(q.Get("type"), 10, 64)
	regionID, rerr := strconv.ParseInt(q.Get("region"), 10, 64)
	if terr != nil || typeID <= 0 || rerr != nil {
		http.Error(w, "bad history fragment request", http.StatusBadRequest)
		return
	}
	if _, ok := app.marketRegionName(ctx, regionID); !ok {
		regionID = defaultMarketRegion
	}
	regionName, _ := app.marketRegionName(ctx, regionID)
	item := &marketItem{TypeID: typeID, RegionID: regionID, RegionName: regionName, Anonymous: app.userID(ctx) == 0}
	if q.Get("page") == "item" {
		item.HistoryPage = "item"
	}
	app.vizSetup(ctx, item, q.Get("range"))
	// The poll URL carries the page's scope, so the re-rendered
	// section quotes the same viewer as the page.
	viewer, feeSel, _ := app.tradeFeeViewerForRequest(ctx, q)
	item.ScopeParam = feeSel.param()
	app.attachHistory(ctx, item, typeID, regionID, app.userID(ctx), viewer)
	app.renderFragment(w, "market.html", "history-section", item)
}

// handleMarketTraderFragment re-renders just the trading
// snapshot of the market item view from stored rows, so the
// averages fill in alongside the chart instead of waiting for
// a manual refresh. Hub-station best prices come from stored
// market_station_stats inside attachHistory, never from the
// query string.
func (app *Application) handleMarketTraderFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	typeID, terr := strconv.ParseInt(q.Get("type"), 10, 64)
	regionID, rerr := strconv.ParseInt(q.Get("region"), 10, 64)
	if terr != nil || typeID <= 0 || rerr != nil {
		http.Error(w, "bad trader fragment request", http.StatusBadRequest)
		return
	}
	if _, ok := app.marketRegionName(ctx, regionID); !ok {
		regionID = defaultMarketRegion
	}
	regionName, _ := app.marketRegionName(ctx, regionID)
	item := &marketItem{TypeID: typeID, RegionID: regionID, RegionName: regionName, Anonymous: app.userID(ctx) == 0}
	if q.Get("page") == "item" {
		item.HistoryPage = "item"
	}
	app.vizSetup(ctx, item, q.Get("range"))
	// The poll URL carries the page's scope, so the re-rendered
	// margin quotes the same viewer as the page.
	viewer, feeSel, _ := app.tradeFeeViewerForRequest(ctx, q)
	item.ScopeParam = feeSel.param()
	app.attachHistory(ctx, item, typeID, regionID, app.userID(ctx), viewer)
	app.renderFragment(w, "market.html", "trader-section", item)
}

// handlePilotFragment re-renders just the pilot record, head and
// employment history (the pilot-fragment define), from the
// pilot_records queue. One of the viewer's own characters
// gets a settled pointer to the full sheet (the page itself
// redirects; the fragment cannot), unless the request carries
// the owner's public view (view=public), which polls for the
// real record like any stranger's page.
func (app *Application) handlePilotFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad pilot fragment request", http.StatusBadRequest)
		return
	}
	own := app.isOwnCharacter(ctx, id)
	preview := own && r.URL.Query().Get("view") == "public"
	if own && !preview {
		view := &pilotView{CharacterID: id, State: "ready", Name: "Your character"}
		app.renderFragment(w, "pilot.html", "pilot-own-fragment", view)
		return
	}
	view := app.loadPilotView(ctx, id)
	if preview {
		view.OwnerPreview = true
	}
	app.renderFragment(w, "pilot.html", "pilot-fragment", view)
}

// handleItemDescriptionFragment re-renders just an item's
// description block from the type_details queue.
func (app *Application) handleItemDescriptionFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	typeID, err := strconv.ParseInt(r.URL.Query().Get("type"), 10, 64)
	if err != nil || typeID <= 0 {
		http.Error(w, "bad description fragment request", http.StatusBadRequest)
		return
	}
	state, description := app.itemDescription(ctx, typeID)
	app.renderFragment(w, "items.html", "type-description", &itemTypeDetail{
		ID: typeID, DescState: state, Description: description,
	})
}
