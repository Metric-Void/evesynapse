package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// ---------------------------------------------------------------------------
// The Overview and System tabs are live pages on the shared live stream
// (livefeed.go, window.esLive). The stats flush publishes one "sample"
// event on the admin feed each minute, once that minute's rows are
// committed. An open page then fetches its own render of the body with
// the revision it holds, the newest host sample's minute: the handler
// answers 204 when that is still current, before building anything.
// ---------------------------------------------------------------------------

// adminLiveFeed names the admin pages' broadcast feed.
const adminLiveFeed = "admin"

// adminLive is what a live admin page carries: where it fetches its
// body and the revision it holds.
type adminLive struct {
	URL string
	Rev string
}

func (app *Application) adminLiveRev(ctx context.Context) string {
	row, err := app.queries.StatsHostLatest(ctx)
	if err != nil {
		return ""
	}
	return strconv.FormatInt(row.Minute.Unix(), 10)
}

// adminLivePoll reads the current revision. A live page's fetch that
// still holds it is answered with 204 here, and done is true.
func (app *Application) adminLivePoll(w http.ResponseWriter, r *http.Request) (rev string, done bool) {
	rev = app.adminLiveRev(r.Context())
	q := r.URL.Query()
	if q.Has("rev") && q.Get("rev") == rev {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return rev, true
	}
	return rev, false
}

// isAdminLivePoll: the request is a live page's fetch, answered with the
// page body alone.
func isAdminLivePoll(r *http.Request) bool { return r.URL.Query().Has("rev") }

func newAdminLive(path, rangeKey, rev string) adminLive {
	return adminLive{URL: path + "?range=" + url.QueryEscape(rangeKey), Rev: rev}
}

// handleAdminStream is GET /admin/stream: the admin feed, one event a
// minute.
func (app *Application) handleAdminStream(w http.ResponseWriter, r *http.Request) {
	app.LiveFeed(adminLiveFeed).Serve(w, r, nil)
}
