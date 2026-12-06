// Package reactions is the Reactions module: a screener that ranks
// every reaction formula by what one slot earns in a day, a chain
// planner that expands a target into its reactions with make or buy
// per product, job splitting, running jobs and stock netted, and the
// saved structures (refineries and engineering complexes) the
// planners share. The math is internal/reactionplan (pure); this
// package reads the formulas, prices, snapshots and saved structures
// and shapes the pages.
package reactions

import (
	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
)

const (
	screenerPath   = "/industry/reactions/"
	plannerPath    = "/industry/reactions/plan/"
	structuresPath = "/industry/structures/"
)

// Module is the Reactions registration.
var Module = module.Module{
	ID:       "reactions",
	Title:    "Reactions",
	Requires: []string{},
	// The screener and planner work for anyone, signed in or not.
	Scopes: []module.Scope{},
	EnhanceScopes: []module.Scope{
		{Scope: "esi-skills.read_skills.v1", Unlocks: "Your reaction slots and Reactions skill set job counts and times."},
		{Scope: "esi-industry.read_character_jobs.v1", Unlocks: "Running reaction jobs are netted out of the plan."},
		{Scope: "esi-assets.read_assets.v1", Unlocks: "Your stock is netted against the shopping list."},
		{Scope: "esi-corporations.read_structures.v1", Unlocks: "Your corporation's refineries appear as facilities."},
	},
	Sitemap: []module.SitemapEntry{
		{Path: screenerPath, ChangeFreq: "daily", Priority: "0.8"},
		{Path: plannerPath, ChangeFreq: "daily", Priority: "0.7"},
	},
	Activities: []string{"industry"},
	Nav: []module.NavSection{{
		Section: "industry",
		Entries: []module.NavEntry{
			{Href: screenerPath, Label: "Reaction Screener", Pages: []string{"reactions.html"}, After: "/planner/"},
			{Href: plannerPath, Label: "Reaction Planner", Pages: []string{"reactions_plan.html"}, After: screenerPath},
			{Href: structuresPath, Label: "My Structures", Pages: []string{"reactions_structures.html"}, After: plannerPath},
		},
	}},
	Routes: func(r chi.Router, deps module.Deps) {
		r.With(deps.AnonPages()).Get(screenerPath, handleScreener(deps))
		r.With(deps.AnonPages()).Get(plannerPath, handlePlanner(deps))
		r.With(deps.AnonPages()).Get(structuresPath, handleStructures(deps))
		r.With(deps.RequireAuth()).Post(structuresPath, handleStructureSave(deps))
		r.With(deps.RequireAuth()).Post(structuresPath+"delete", handleStructureDelete(deps))
	},
	Pages: []module.Page{
		{Template: "reactions.html", Section: "industry"},
		{Template: "reactions_plan.html", Section: "industry"},
		{Template: "reactions_structures.html", Section: "industry"},
	},
}

// PageData is the view model the three Reactions pages share.
type PageData struct {
	module.ShellData
	Ctx        *pageCtx
	Screener   *screenerView
	Planner    *plannerView
	Structures *structuresView
}

// Shell returns the embedded ShellData pointer for render.
func (p *PageData) Shell() *module.ShellData { return &p.ShellData }
