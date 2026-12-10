package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// ---------------------------------------------------------------------------
// The Overview and System tabs keep themselves current. Each wraps its
// body in a refreshing region (data-refresh-url, FRONTEND.md "Refreshing
// regions") whose revision is the newest host sample's minute. The worker
// writes one a minute and the usage rollups land on the same beat, so a
// poll between samples costs one indexed row and an empty 204, and the
// page is rebuilt only when there is something new to show.
// ---------------------------------------------------------------------------

// adminRefreshSeconds is how often an open admin page asks.
const adminRefreshSeconds = 30

// adminLive is what a refreshing admin page carries: where it asks, the
// revision it holds and how often it asks.
type adminLive struct {
	URL   string
	Rev   string
	Every int
}

func (app *Application) adminLiveRev(ctx context.Context) string {
	row, err := app.queries.StatsHostLatest(ctx)
	if err != nil {
		return ""
	}
	return strconv.FormatInt(row.Minute.Unix(), 10)
}

// adminLivePoll reads the current revision. A refreshing region's poll
// that still holds it is answered with 204 here, and done is true.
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

// isAdminLivePoll: the request is a refreshing region's poll, answered
// with the region alone.
func isAdminLivePoll(r *http.Request) bool { return r.URL.Query().Has("rev") }

func newAdminLive(path, rangeKey, rev string) adminLive {
	return adminLive{URL: path + "?range=" + url.QueryEscape(rangeKey), Rev: rev, Every: adminRefreshSeconds}
}
