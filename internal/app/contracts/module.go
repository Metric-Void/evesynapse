// Package contracts is the Contracts module: the character contracts page: courier, item and auction contracts. It reads the
// snapshots core keeps fetched; the fetch itself is core's. It also
// carries the public contract search and detail pages over the
// stored public corpus core sweeps and appraises (search.go).
package contracts

import (
	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"net/http"

	"github.com/go-chi/chi/v5"

	db "evesynapse/internal/db/sqlc"
)

// Module is the Contracts module's registration.
var Module = module.Module{
	ID:       "contracts",
	Title:    "Contracts",
	Requires: []string{},
	// This is the feature's own declaration: the same scopes core's manifest
	// names for the data feed it keeps fetched (a test pins that they agree).
	Scopes: []module.Scope{
		{Scope: "esi-contracts.read_character_contracts.v1", Unlocks: "Courier, item and auction contracts."},
	},
	EnhanceScopes: []module.Scope{
		{Scope: "esi-ui.open_window.v1", Unlocks: "Open a contract in the game client from its page."},
	},
	Snapshots:      []string{esi.SnapContracts},
	BriefingTopics: []module.BriefingTopicDecl{{ID: "contracts", Title: "Contract deadlines"}},
	Activities:     []string{"market"},
	Sitemap:        []module.SitemapEntry{{Path: "/contracts/search/", ChangeFreq: "daily", Priority: "0.7"}},
	Nav: []module.NavSection{
		{
			Section: "market",
			Entries: []module.NavEntry{
				{Href: "/contracts/", Label: "My Contracts", Pages: []string{"contracts.html"}, After: "/orders/"},
			},
		},
		{
			Section: "market",
			Entries: []module.NavEntry{
				{Href: "/contracts/search/", Label: "Contract Search", Pages: []string{"contract_search.html", "contract_detail.html", "abyssal_item.html"}, After: "/market/"},
			},
		},
		{
			Section: "corporation",
			Entries: []module.NavEntry{
				{Href: "/corporations/contracts/", Label: "Contracts", Pages: []string{"corp_contracts.html"}, After: "/corporations/orders/"},
			},
		},
	},
	Routes: func(r chi.Router, deps module.Deps) {
		h := func(f func(*mod, http.ResponseWriter, *http.Request)) http.HandlerFunc {
			return func(w http.ResponseWriter, req *http.Request) { f(newMod(deps), w, req) }
		}
		auth := r.With(deps.RequireAuth())
		auth.Get("/contracts/", h((*mod).handleContracts))
		auth.Get("/corporations/contracts/", h((*mod).handleCorpContracts))
		// The public search and detail pages read the stored
		// corpus only, so they ride the anonymous gate like the
		// other public market surfaces.
		anon := r.With(deps.AnonPages())
		anon.Get("/contracts/search/", h((*mod).handleContractSearch))
		anon.Get("/contracts/search/stream", h((*mod).handleSearchStream))
		anon.Get("/contracts/search/rolls.json", h((*mod).handleRollCatalog))
		anon.Get("/contracts/search/{contractID}/", h((*mod).handleContractDetail))
		anon.Get("/contracts/search/{contractID}/panel", h((*mod).handleContractPanel))
		// A rolled (abyssal) item's own page: the exact roll, read
		// from the same stored corpus as the contract pages.
		anon.Get("/items/abyssal/{itemID}/", h((*mod).handleAbyssalItem))
		// View in game acts as one of the reader's characters,
		// so it is signed-in only.
		auth.Post("/ui/openwindow/contract/{contractID}", h((*mod).handleOpenContractInGame))
	},
	WorkerJobs: []module.WorkerJob{
		{Name: "roll catalog", After: module.AfterMarket, Start: refreshRollCatalog},
	},
	Pages: []module.Page{
		{Template: "contracts.html", Section: "market"},
		{Template: "contract_search.html", Section: "market"},
		{Template: "contract_detail.html", Section: "market"},
		{Template: "abyssal_item.html", Section: "market"},
		{Template: "corp_contracts.html", Section: "corporation"},
	},
}

// PageData is the view model passed to the Contracts templates.
type PageData struct {
	module.ShellData
	Contracts      *contractsView
	ContractsChars []module.CharLink
	Selector       *module.ScopeSelector
	ContractSearch *searchView
	ContractDetail *detailView
	ContractPanel  *panelView
	AbyssalItem    *abyssalItemView
	// The corporation's contracts: the page head and gates in
	// CorpContracts, the list itself in Contracts like the pilot page.
	CorpContracts *corpContractsView
	CorpChars     []module.CharLink
}

// Shell returns the embedded ShellData pointer for render.
func (p *PageData) Shell() *module.ShellData { return &p.ShellData }

// mod is one request's view of the foundation.
type mod struct {
	deps    module.Deps
	queries *db.Queries
}

func newMod(deps module.Deps) *mod { return &mod{deps: deps, queries: deps.DB()} }
