package marketmaintenance

import (
	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
)

const (
	pageURL      = "/market/maintenance/"
	templateName = "market_maintenance.html"
	marketScope  = "esi-markets.structure_markets.v1"
	ordersScope  = "esi-markets.read_character_orders.v1"
	structScope  = "esi-universe.read_structures.v1"
)

var Module = module.Module{
	ID: "marketmaintenance", Title: "Market Maintenance",
	Requires: []string{},
	Scopes:   []module.Scope{},
	EnhanceScopes: []module.Scope{
		{Scope: marketScope, Unlocks: "Market stock and prices in structures the selected pilot can access."},
		{Scope: ordersScope, Unlocks: "Identify your open sell orders across your linked pilots."},
		{Scope: structScope, Unlocks: "Structure names and same-system price comparisons."},
	},
	Activities: []string{"market"},
	Nav: []module.NavSection{{
		Section: "market",
		Entries: []module.NavEntry{{
			Href: pageURL, Label: "Market Maintenance", Pages: []string{templateName}, After: "/market/restock/",
		}},
	}},
	Pages:      []module.Page{{Template: templateName, Section: "market"}},
	WorkerJobs: []module.WorkerJob{{Name: "market maintenance books", Start: refresh}},
	Routes: func(r chi.Router, deps module.Deps) {
		p := page{deps: deps, queries: deps.DB()}
		r.With(deps.RequireAuth()).Get(pageURL, p.show)
		r.With(deps.RequireAuth()).Get(pageURL+"stations", p.suggestStations)
		r.With(deps.RequireAuth()).Post(pageURL, p.save)
	},
}
