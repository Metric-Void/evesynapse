package reprowatcher

import (
	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
)

const (
	pageURL      = "/market/repro-watcher/"
	templateName = "market_repro_watcher.html"
)

var Module = module.Module{
	ID: "reprowatcher", Title: "Repro Watcher",
	Requires:      []string{},
	Scopes:        []module.Scope{},
	EnhanceScopes: []module.Scope{},
	Activities:    []string{"market"},
	Nav: []module.NavSection{{
		Section: "market",
		Entries: []module.NavEntry{{
			Href: pageURL, Label: "Repro Watcher", Pages: []string{templateName},
			After: "/market/maintenance/",
		}},
	}},
	Pages: []module.Page{{Template: templateName, Section: "market"}},
	Routes: func(r chi.Router, deps module.Deps) {
		p := page{deps: deps, queries: deps.DB()}
		r.With(deps.RequireAuth()).Get(pageURL, p.show)
		r.With(deps.RequireAuth()).Get(pageURL+"locations", p.suggestLocations)
		r.With(deps.RequireAuth()).Get(pageURL+"orders", p.orders)
		r.With(deps.RequireAuth()).Post(pageURL, p.submit)
	},
}
