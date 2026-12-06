// Package heatmap is the Sector HMAP module (/market/heatmap/): a hub
// region's market as a treemap of sectors, each item a tile sized by
// trade and colored by how its estimated value moved. Public; reads the
// stored tiles (market_sector_heat) only.
package heatmap

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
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
	data := &PageData{ShellData: p.deps.PublicShell(ctx), Heatmap: p.buildView(ctx, r.URL.Query())}
	data.HeadMeta = p.deps.HeadMeta(module.PageMeta{
		Title:         "Sector HMAP",
		Description:   "A trade hub's EVE Online market as a heatmap of sectors: the most traded items sized by ISK traded and colored by how their estimated value moved.",
		CanonicalPath: "/market/heatmap/",
		ImagePath:     data.Heatmap.CardPath,
	})
	p.deps.Render(ctx, w, http.StatusOK, "market_heatmap.html", data)
}
