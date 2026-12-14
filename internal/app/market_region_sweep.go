package app

// The region sweep, run on its own lane (runMarketLane), never inside
// the worker's one-minute cycle. Each swept region is read whole
// inside one of ESI's five-minute cache windows, started just after a
// window rolls over, and every page must carry page 1's Last-Modified:
// a page from another window would count some orders twice and miss
// others, so a mixed read is dropped and retried at the next
// rollover. The read book is compared with the region's held book
// (market_hub_book.go) and only the items that changed are written.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// esiWindow is one ESI answer's cache window.
type esiWindow struct {
	lastModified time.Time
	expires      time.Time
}

// windowOf reads an answer's cache window from its headers; zero
// times when ESI sent none.
func windowOf(h http.Header) esiWindow {
	var w esiWindow
	if t, err := http.ParseTime(h.Get("Last-Modified")); err == nil {
		w.lastModified = t
	}
	if t, err := http.ParseTime(h.Get("Expires")); err == nil {
		w.expires = t
	}
	return w
}

const (
	// sweepGateLead lets a region's next sweep start up to a minute
	// before regionSweepGate is up, so the sweep lands on the window
	// rollover that falls at the gate rather than the one after it.
	sweepGateLead = time.Minute
	// sweepStartGrace is how long after a window rolls over a sweep
	// may still start: ESI needs a moment to publish the new copy,
	// and a start this close leaves the whole window for the read.
	sweepStartAfter = 2 * time.Second
	sweepStartGrace = 45 * time.Second
	// outerSweepMinLeft is how much of a window an outer region's
	// read needs left to start in it: a read takes about 4 s.
	outerSweepMinLeft = time.Minute
	// defaultBookWindow is the market order route's cache window,
	// used when ESI's headers do not give one.
	defaultBookWindow = 5 * time.Minute
	// sweepPageTokens is what ESI charges for one successful page.
	sweepPageTokens = 2
	// sweepBudgetWait is how long a region whose read the rate budget
	// cannot cover waits before asking for page 1 again.
	sweepBudgetWait = 30 * time.Second
)

// regionSweepDue reports whether a region may start a sweep now: its
// stats are about its gate old (regionGate) and, for a hub, ESI has
// just rolled the region's book over to a new copy; an outer region
// starts in any window after the one it last read while a minute of
// it is left (outerWindowOpen). A region whose stats are twice the
// gate old starts at once, whatever the window.
func (app *Application) regionSweepDue(ctx context.Context, regionID int64, now time.Time) bool {
	state, err := app.queries.GetMarketFetchState(ctx, regionSweepKind(regionID))
	if err != nil {
		return true // never swept
	}
	return app.sweepDueFrom(regionID, &state, now)
}

// sweepDueFrom is regionSweepDue over a fetch state already read; a
// nil state is a region never swept.
func (app *Application) sweepDueFrom(regionID int64, state *db.MarketFetchState, now time.Time) bool {
	if state == nil {
		return true
	}
	if state.State == fetchStateError {
		return now.Sub(state.AttemptedAt) >= marketFetchErrorGate
	}
	gate := regionGate(regionID)
	age := now.Sub(state.AttemptedAt)
	if age < gate-sweepGateLead {
		return false
	}
	if age >= 2*gate {
		return true
	}
	app.hubBooksMu.RLock()
	w, ok := app.hubWindows[regionID]
	app.hubBooksMu.RUnlock()
	if !ok || w.expires.IsZero() {
		return true
	}
	if storesHubExtras(regionID) {
		return atWindowStart(w, now)
	}
	return outerWindowOpen(w, now)
}

// windowPeriod is how often ESI rolls a route's copy over:
// Expires minus Last-Modified of a window it sent, at least a minute.
func windowPeriod(w esiWindow) time.Duration {
	period := defaultBookWindow
	if !w.lastModified.IsZero() && w.expires.After(w.lastModified) {
		period = w.expires.Sub(w.lastModified)
	}
	if period < time.Minute {
		period = time.Minute
	}
	return period
}

// atWindowStart reports whether now falls just after one of the
// rollovers that follow w: ESI rolls a route's copy over at a fixed
// period (windowPeriod), so the rollovers are w's Expires plus whole
// periods.
func atWindowStart(w esiWindow, now time.Time) bool {
	period := windowPeriod(w)
	since := now.Sub(w.expires)
	if since < 0 {
		return false
	}
	phase := since % period
	return phase >= sweepStartAfter && phase <= sweepStartGrace
}

// outerWindowOpen reports whether an outer region whose last read
// came from window w may start in the window now falls in: one after
// w (w itself was read), at least sweepStartAfter past its rollover
// so ESI has published it, and with outerSweepMinLeft of it still to
// run, so the read can finish inside it.
func outerWindowOpen(w esiWindow, now time.Time) bool {
	if now.Before(w.expires) {
		return false
	}
	period := windowPeriod(w)
	phase := now.Sub(w.expires) % period
	return phase >= sweepStartAfter && period-phase >= outerSweepMinLeft
}

// errSweepTorn marks a read whose pages came from two of ESI's
// windows.
var errSweepTorn = errors.New("pages from two cache windows")

// regionSweepOutcome is one region's sweep in a pass: how many pages
// it read successfully and whether ESI's error limit stopped it.
type regionSweepOutcome struct {
	pages   int
	limited bool
}

// sweepRegionStats is the sweep pass: every due region is read and
// stored, side by side, all drawing on the one allowance so ESI's
// error-limit backoff stays shared. It returns how many pages it
// read, and whether ESI cut the pass short.
func (app *Application) sweepRegionStats(ctx context.Context, allowance *fetchBudget) (stored int, limited bool) {
	app.sweepMu.Lock()
	defer app.sweepMu.Unlock()

	var limitHit atomic.Bool
	var claims sweepTokenClaims
	outcomes := make([]regionSweepOutcome, len(sweptRegions))
	var wg sync.WaitGroup
	now := time.Now()
	for i, region := range sweptRegions {
		if app.sweepBackedOff(region.ID, now) {
			continue
		}
		if !app.sweepResumable(region.ID, now) && !app.regionSweepDue(ctx, region.ID, now) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverWorkerPanic("region sweep")
			outcomes[i] = app.sweepRegion(ctx, region.ID, allowance, &limitHit, &claims)
		}()
	}
	wg.Wait()
	for _, outcome := range outcomes {
		stored += outcome.pages
		if outcome.limited {
			limited = true
		}
	}
	return stored, limited
}

// sweepTokenClaims is the rate-limit tokens the regions of one pass
// have set aside, so regions starting together cannot each count the
// same headroom.
type sweepTokenClaims struct {
	mu      sync.Mutex
	claimed int
}

// claim sets aside need tokens if headroom still covers them.
func (c *sweepTokenClaims) claim(headroom, need int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if headroom-c.claimed < need {
		return false
	}
	c.claimed += need
	return true
}

// release gives back tokens claim set aside, once the read they were
// for has finished and the headroom ESI reports has caught up.
func (c *sweepTokenClaims) release(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claimed -= n
}

// sweepPartial is a read that stopped early: the pages it holds all
// came from win, so a later read of the same window needs only the
// rest.
type sweepPartial struct {
	win   esiWindow
	total int
	pages [][]esi.MarketOrder
}

// keepSweepPartial holds an interrupted read. A read with no stated
// window cannot be matched later, and low-RAM mode holds no books.
func (app *Application) keepSweepPartial(regionID int64, win esiWindow, total int, pages [][]esi.MarketOrder) {
	if app.cfg.lowRAMMode || win.lastModified.IsZero() || win.expires.IsZero() {
		return
	}
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	if app.sweepPartials == nil {
		app.sweepPartials = make(map[int64]*sweepPartial)
	}
	app.sweepPartials[regionID] = &sweepPartial{win: win, total: total, pages: pages}
}

// sweepPartialPages is the region's held pages for this window and
// page count, or nil; a held read from anything else is dropped.
func (app *Application) sweepPartialPages(regionID int64, win esiWindow, total int) [][]esi.MarketOrder {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	p := app.sweepPartials[regionID]
	if p == nil {
		return nil
	}
	if p.total != total || !p.win.lastModified.Equal(win.lastModified) {
		delete(app.sweepPartials, regionID)
		return nil
	}
	return p.pages
}

func (app *Application) dropSweepPartial(regionID int64) {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	delete(app.sweepPartials, regionID)
}

// sweepResumable reports a held read whose window is still current.
func (app *Application) sweepResumable(regionID int64, now time.Time) bool {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	p := app.sweepPartials[regionID]
	return p != nil && now.Before(p.win.expires)
}

// sweepRegion reads one region's whole book and stores it. A read cut
// short (the allowance, the error limit, a failed page, a mixed
// window) stores nothing; its good pages wait for a resume inside the
// same window. A read goes past page 1 only when the rate budget
// covers every page it still needs.
func (app *Application) sweepRegion(ctx context.Context, regionID int64, allowance *fetchBudget, limitHit *atomic.Bool, claims *sweepTokenClaims) regionSweepOutcome {
	var out regionSweepOutcome
	label := app.regionLogLabel(regionID)
	if !allowance.take() {
		return out
	}
	var (
		first  []esi.MarketOrder
		total  int
		header http.Header
		err    error
	)
	for attempt := 0; attempt < sweepPageAttempts; attempt++ {
		first, total, header, err = app.fetchRegionBookPage(ctx, regionID, 1)
		if !sweepPageRetryable(ctx, err) {
			break
		}
	}
	if err != nil {
		return app.sweepFailed(ctx, regionID, 1, err, limitHit, out)
	}
	out.pages++
	win := windowOf(header)
	app.hubBooksMu.Lock()
	if app.hubWindows == nil {
		app.hubWindows = make(map[int64]esiWindow)
	}
	app.hubWindows[regionID] = win
	app.hubBooksMu.Unlock()
	if total > maxRegionSweepPagesTotal {
		total = maxRegionSweepPagesTotal
	}
	pages := make([][]esi.MarketOrder, total)
	if held := app.sweepPartialPages(regionID, win, total); held != nil {
		copy(pages, held)
	}
	pages[0] = first
	missing := 0
	for _, p := range pages {
		if p == nil {
			missing++
		}
	}
	// held is the tokens this read still claims: each page gives its
	// share back as it lands (ESI's remaining count has taken it by
	// then, so holding it too would count it twice), and the rest goes
	// back once the reads finish, not after the book is stored.
	var held atomic.Int64
	releaseRest := func() {
		if n := held.Swap(0); n > 0 {
			claims.release(int(n))
		}
	}
	defer releaseRest()
	if missing > 0 {
		need := missing * sweepPageTokens
		path := fmt.Sprintf("/markets/%d/orders/", regionID)
		if headroom, known := app.esi.RouteHeadroom(http.MethodGet, path, time.Now()); known {
			if !claims.claim(headroom, need) {
				app.holdSweep(regionID, time.Now().Add(sweepBudgetWait))
				out.limited = true
				logging.Infof("worker: region sweep: %s waits for rate budget: %d pages need %d tokens, %d free", label, missing, need, headroom)
				return out
			}
			held.Store(int64(need))
		}
	}

	errs := make([]error, total)
	var read atomic.Int64
	window := app.sweepWindow(regionID)
	sem := make(chan struct{}, window)
	var wg sync.WaitGroup
	for page := 2; page <= total; page++ {
		if pages[page-1] != nil {
			continue
		}
		if ctx.Err() != nil || limitHit.Load() {
			errs[page-1] = ctx.Err()
			if errs[page-1] == nil {
				errs[page-1] = esi.ErrErrorLimit
			}
			break
		}
		if !allowance.take() {
			logging.Warnf("worker: region sweep: %s stopped at page %d of %d: the pass allowance ran out", label, page, total)
			wg.Wait()
			out.pages += int(read.Load())
			app.keepSweepPartial(regionID, win, total, pages)
			return out
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverWorkerPanic("region sweep page")
			orders, err := app.fetchSweepPage(ctx, regionID, page, win)
			pages[page-1], errs[page-1] = orders, err
			if held.Add(-sweepPageTokens) >= 0 {
				claims.release(sweepPageTokens)
			} else {
				held.Add(sweepPageTokens) // nothing was claimed for it
			}
			if err == nil {
				read.Add(1)
			}
			if errors.Is(err, esi.ErrErrorLimit) {
				limitHit.Store(true)
			}
		}()
	}
	wg.Wait()
	releaseRest()
	out.pages += int(read.Load())
	for i, err := range errs {
		if err != nil {
			app.keepSweepPartial(regionID, win, total, pages)
			return app.sweepFailed(ctx, regionID, i+1, err, limitHit, out)
		}
	}
	app.dropSweepPartial(regionID)
	app.noteSweepPageSuccess(regionID)
	app.noteSweepWindowClean(regionID)

	book := newHubBook(pages)
	book.lastModified, book.expires = win.lastModified, win.expires
	res, err := app.storeRegionBook(ctx, regionID, book, app.heldHubBook(regionID))
	if err != nil {
		logging.Errorf("worker: region sweep: store %s: %v", label, err)
		return out
	}
	app.holdHubBook(regionID, book)
	if err := app.storeMaintenancePublicBooks(ctx, regionID, book); err != nil {
		logging.Errorf("worker: region sweep: store maintenance books for %s: %v", label, err)
	}
	app.noteRegionTypeCount(regionID, len(book.types))
	logging.Infof("worker: region sweep: %s done: %d of %d types written, %d station rows, %d orders over %d pages",
		label, res.written, len(book.types), res.stationRows, book.orders, total)
	app.afterRegionStore(ctx, regionID, res)
	return out
}

// sweepFailed settles a read that stopped on a failed page: the error
// limit stops every region's read; a mixed window waits for the next
// rollover; a shutdown is nobody's failure; any other failure
// enters the region's backoff.
func (app *Application) sweepFailed(ctx context.Context, regionID int64, page int, err error, limitHit *atomic.Bool, out regionSweepOutcome) regionSweepOutcome {
	label := app.regionLogLabel(regionID)
	switch {
	case errors.Is(err, esi.ErrErrorLimit):
		limitHit.Store(true)
		out.limited = true
		logging.Warnf("worker: region sweep: %s cut short by ESI error limit on page %d", label, page)
	case ctx.Err() != nil:
		// shutting down: not the region's failure
	case errors.Is(err, errSweepTorn):
		logging.Warnf("worker: region sweep: %s page %d came from a newer cache window; reading again at the next rollover", label, page)
	default:
		wait := app.noteSweepPageFailure(regionID, time.Now())
		logging.Errorf("worker: region sweep: %s page %d: %v (next try in %s)", label, page, err, shortDuration(wait))
	}
	return out
}

// sweepPageAttempts is how many times one page is asked for before
// the read gives up on it: a slow or failed page is retried at once,
// inside the same window, rather than losing the whole read.
const sweepPageAttempts = 3

// sweepPageRetryable reports whether a failed page read is worth
// asking for again within the read: not the error limit, not a page
// past the book's end, not a shutdown.
func sweepPageRetryable(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() == nil && !errors.Is(err, esi.ErrErrorLimit) && !sweepPageMissing(err)
}

// fetchSweepPage reads one page past page 1 of a read, retrying a
// transient failure, and checks it came from the read's window: a
// page from another window, or a page past the book's end (the book
// shrank as a new window began), is errSweepTorn.
func (app *Application) fetchSweepPage(ctx context.Context, regionID int64, page int, win esiWindow) ([]esi.MarketOrder, error) {
	var (
		orders []esi.MarketOrder
		h      http.Header
		err    error
	)
	for attempt := 0; attempt < sweepPageAttempts; attempt++ {
		orders, _, h, err = app.fetchRegionBookPage(ctx, regionID, page)
		if !sweepPageRetryable(ctx, err) {
			break
		}
	}
	switch {
	case err != nil && sweepPageMissing(err):
		return nil, errSweepTorn
	case err != nil:
		return nil, err
	case !windowOf(h).lastModified.Equal(win.lastModified):
		return nil, errSweepTorn
	}
	return orders, nil
}

// sweepPageMissing reports a 404: past page 1 it means the book
// ended earlier than page 1 said.
func sweepPageMissing(err error) bool {
	status, ok := esi.StatusCode(err)
	return ok && status == http.StatusNotFound
}

// fetchRegionBookPage reads one page of a region's whole book (no
// type filter) with its headers, and reports the total page count
// from X-Pages. The read rides the ESI client's bulk path: a
// whole-book page is the one payload large enough that a slow route
// needs the long deadline, not the shared client's fast failure.
func (app *Application) fetchRegionBookPage(ctx context.Context, regionID int64, page int) ([]esi.MarketOrder, int, http.Header, error) {
	path := fmt.Sprintf("/markets/%d/orders/?order_type=all&page=%d", regionID, page)
	body, header, err := app.esi.FetchRawLong(ctx, "", path)
	if err != nil {
		return nil, 0, header, err
	}
	totalPages := 1
	if raw := header.Get("X-Pages"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n > 0 {
			totalPages = n
		}
	}
	var orders []esi.MarketOrder
	if err := json.Unmarshal(body, &orders); err != nil {
		return nil, 0, header, fmt.Errorf("region book page: decode: %w", err)
	}
	return orders, totalPages, header, nil
}

// afterRegionStore runs the in-memory and derived refreshes a stored
// sweep feeds: the stat pack learns the written rows, and the
// industry recipe values reprice from them. A sweep that wrote
// nothing changes neither, but the stat pack still records when it
// ran (schema 198).
func (app *Application) afterRegionStore(ctx context.Context, regionID int64, res regionStoreResult) {
	app.noteStatPackSweep(regionID, res.sweptAt)
	if app.priceStore != nil && app.isIndexedPricingRegion(regionID) && (len(res.itemPrices) > 0 || len(res.gone) > 0 || res.full) {
		app.priceStore.patchMicrostructure(regionID, res.itemPrices, res.gone, res.full)
	}
	if res.written == 0 && len(res.gone) == 0 {
		return
	}
	switch {
	case !statPackRegion(regionID):
		app.publishWatchedStatRows(ctx, regionID, res.changed)
	case res.full:
		app.refreshStatPackRegion(ctx, regionID)
	default:
		app.refreshStatPackTypes(ctx, regionID, res.changed, res.gone)
	}
	app.refreshIndustryRecipeValues(ctx, regionID, res.changed, res.gone, res.full, time.Now())
	// Basket values (schema 203) read the stat pack just refreshed, so
	// they are priced in the house order after the sweep commits.
	if storesHubExtras(regionID) {
		if err := app.refreshBasketValues(ctx, regionID, basketDay(res.sweptAt)); err != nil {
			logging.Errorf("worker: basket values after sweep of %s: %v", marketRegionLabel(regionID), err)
		}
	}
}

// publishWatchedStatRows sends a region's written rows to the live
// market streams watching them, for a region the stat pack does not
// hold: only the items a stream watches are read back.
func (app *Application) publishWatchedStatRows(ctx context.Context, regionID int64, changed []int64) {
	var watched []int64
	for _, typeID := range changed {
		if app.marketLive.hasSubscriber(regionID, typeID) {
			watched = append(watched, typeID)
		}
	}
	if len(watched) == 0 {
		return
	}
	rows, err := app.queries.ListMarketRegionStatsForTypes(ctx, db.ListMarketRegionStatsForTypesParams{RegionID: regionID, Column2: watched})
	if err != nil {
		logging.Warnf("worker: live rows for %s: %v", marketRegionLabel(regionID), err)
		return
	}
	for _, r := range rows {
		app.publishMarketStatRow(db.MarketRegionStat(r))
	}
}
