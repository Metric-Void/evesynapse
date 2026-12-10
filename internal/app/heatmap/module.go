// Package heatmap is the Sector HMAP module (/market/heatmap/): a hub
// region's market as a treemap of sectors, each item a tile sized by
// trade and colored by how its estimated value moved. Public; reads the
// stored tiles (market_sector_heat) only.
package heatmap

import (
	"context"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/app/sectorheat"
	db "evesynapse/internal/db/sqlc"
)

// Module is this module's registration.
var Module = module.Module{
	ID:            "heatmap",
	Title:         "Sector HMAP",
	Requires:      []string{},
	Scopes:        []module.Scope{},
	EnhanceScopes: []module.Scope{},
	Activities:    []string{"market"},
	Sitemap:       []module.SitemapEntry{{Path: "/market/heatmap/", ChangeFreq: "daily", Priority: "0.7"}},
	Nav: []module.NavSection{{
		Section: "market",
		Entries: []module.NavEntry{
			{Href: "/market/heatmap/", Label: "Sector HMAP", Pages: []string{"market_heatmap.html"}, After: "/market/trends/"},
		},
	}},
	Routes: func(r chi.Router, deps module.Deps) {
		r.With(deps.AnonPages()).Get("/market/heatmap/", func(w http.ResponseWriter, req *http.Request) {
			newPage(deps).handleHeatmap(w, req)
		})
	},
	Pages: []module.Page{
		{Template: "market_heatmap.html", Section: "market"},
	},
}

// PageData is the view model passed to market_heatmap.html.
type PageData struct {
	module.ShellData
	Heatmap *View
}

// Shell returns the embedded ShellData pointer for render.
func (p *PageData) Shell() *module.ShellData { return &p.ShellData }

// page is one request's view of the foundation.
type page struct {
	deps    module.Deps
	queries *db.Queries
}

func newPage(deps module.Deps) *page { return &page{deps: deps, queries: deps.DB()} }

// BuildView builds the page body from the stored tiles, exported so the
// contract tests can build and inspect exactly what the page renders.
func BuildView(ctx context.Context, deps module.Deps, q map[string][]string) *View {
	return newPage(deps).buildView(ctx, q)
}

func (p *page) handleHeatmap(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	// The map's settings (hide=plex, hide=injectors, hide=none) are kept
	// in this browser: the settings form (hs=1) saves them, and a visit
	// whose link names none reads them back (else both are hidden). A link that names them shows
	// them without saving, so a shared link never changes a reader's own.
	if q.Get("hs") == "1" {
		_, _, keys := sectorheat.ParseHide(q)
		params := hideParams(keys)
		cookie := &http.Cookie{Name: hideCookie, Value: strings.Join(params, "."), Path: "/market/", MaxAge: hideCookieAge, HttpOnly: true, SameSite: http.SameSiteLaxMode}
		if params == nil {
			// The default (both hidden) needs no cookie.
			cookie.Value, cookie.MaxAge = "", -1
		}
		http.SetCookie(w, cookie)
	} else if _, named := q["hide"]; !named {
		if c, err := r.Cookie(hideCookie); err == nil && c.Value != "" {
			q["hide"] = strings.Split(c.Value, ".")
		}
	}
	data := &PageData{ShellData: p.deps.PublicShell(ctx), Heatmap: p.buildView(ctx, q)}
	data.HeadMeta = p.deps.HeadMeta(module.PageMeta{
		Title:         "Sector HMAP",
		Description:   "A trade hub's EVE Online market as a heatmap of sectors: the most traded items sized by ISK traded and colored by how their estimated value moved.",
		CanonicalPath: "/market/heatmap/",
		ImagePath:     data.Heatmap.CardPath,
	})
	p.deps.Render(ctx, w, http.StatusOK, "market_heatmap.html", data)
}

// hideCookie keeps the Sector HMAP's hide settings in the browser
// ("plex", "injectors" or "none"; none for the default), for
// hideCookieAge seconds.
const (
	hideCookie    = "hm_hide"
	hideCookieAge = 365 * 24 * 60 * 60
)
