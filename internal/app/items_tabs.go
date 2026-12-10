package app

import (
	"net/url"
	"strconv"
)

// Item page kinds. Each names what a visitor looking the item up most
// likely came for, which the page's first tab (Overview) shows; the
// rest of the page files under the other tabs.
const (
	itemKindAbyssal   = "abyssal"   // mutaplasmids and abyssal modules: roll ranges
	itemKindBlueprint = "blueprint" // blueprints and reaction formulas: the recipe
	itemKindSkill     = "skill"     // skill books: the training profile and unlocks
	itemKindPI        = "pi"        // planetary commodities: the chain
	itemKindOre       = "ore"       // ore and ice: what it reprocesses into
	itemKindHull      = "hull"      // ships and structures: slots, bonuses, defense, skills
	itemKindGear      = "gear"      // modules, charges, drones, implants: the whole stat sheet
	itemKindMarket    = "market"    // everything else: prices and price history
)

// pageKind picks the item's kind from the sections its page holds.
func (d *itemTypeDetail) pageKind() string {
	switch {
	case d.Abyssal != nil && (d.Abyssal.IsMutator || d.Abyssal.IsResult):
		return itemKindAbyssal
	case d.Recipe != nil && d.Recipe.IsPrimary:
		return itemKindBlueprint
	case d.SkillProfile != nil:
		return itemKindSkill
	case d.PI != nil:
		return itemKindPI
	case d.Reprocess != nil && d.Reprocess.IsPrimary:
		return itemKindOre
	case d.IsShip || (d.Sheet != nil && d.Sheet.IsStructure):
		return itemKindHull
	case d.Sheet.hasRows() && (d.Sheet.gearLike() || !d.OnMarket):
		return itemKindGear
	}
	return itemKindMarket
}

// gearLike reports whether a sheet describes something fitted or
// used (slots, bonuses, fitting rules, skills, a variation table),
// rather than only listing a commodity's attributes.
func (v *itemSheetView) gearLike() bool {
	return len(v.Slots) > 0 || len(v.Bonuses) > 0 || len(v.Resists) > 0 ||
		len(v.FitsTo) > 0 || len(v.Skills) > 0 || v.Variations != nil
}

// hasRows reports whether a sheet renders anything at all: the
// static data gives some types (blueprints, many commodities) a
// sheet with nothing in it.
func (v *itemSheetView) hasRows() bool {
	return v != nil && (v.gearLike() || len(v.Sections) > 0)
}

// HullAttrs reports whether a hull's sheet has rows for the
// Attributes tab: its attribute list or its variation table. The
// rest of the sheet sits on Overview.
func (d *itemTypeDetail) HullAttrs() bool {
	return d.Sheet != nil && (len(d.Sheet.Sections) > 0 || d.Sheet.Variations != nil)
}

// Insured reports whether a ship has CCP's insurance figures to show.
func (d *itemTypeDetail) Insured() bool {
	return d.IsShip && (d.AveragePrice != "" || d.AdjustedPrice != "")
}

// layoutTabs sets the page's kind and its tabs, each present only
// when its panel has rows to show: an item group a section does not
// apply to gets no tab for it. The tab comes from ?tab=; a link
// that pages one section, or picks a chart range, without naming a
// tab opens the tab that section sits in, so those links keep
// working with JavaScript off.
func (d *itemTypeDetail) layoutTabs(q url.Values) {
	d.Kind = d.pageKind()
	abyssalSource := d.Abyssal != nil && d.Abyssal.IsSource
	defs := []pageTabDef{{"overview", "Overview"}}
	attrs := false
	switch d.Kind {
	case itemKindHull:
		attrs = d.HullAttrs()
	case itemKindGear:
	case itemKindAbyssal:
		attrs = d.Sheet.hasRows()
	default:
		attrs = d.Sheet.hasRows() || abyssalSource
	}
	if attrs {
		defs = append(defs, pageTabDef{"attributes", "Attributes"})
	}
	if d.Kind != itemKindMarket && (len(d.Hubs) > 0 || d.HistoryView != nil || d.Insured()) {
		defs = append(defs, pageTabDef{"market", "Market"})
	}
	// Industry holds the recipe and reprocessing unless Overview
	// leads with them.
	if (d.Recipe != nil && d.Kind != itemKindBlueprint) || (d.Reprocess != nil && d.Kind != itemKindOre) ||
		len(d.UsedInReactions) > 0 || d.UsedInSection != nil {
		defs = append(defs, pageTabDef{"industry", "Industry"})
	}
	if len(d.ShipFits) > 0 {
		defs = append(defs, pageTabDef{"fits", "Fits"})
	}
	if d.LPOffers != nil {
		defs = append(defs, pageTabDef{"lp", "LP Store"})
	}

	active := q.Get("tab")
	if active == "" {
		switch {
		case q.Has("used_page"):
			active = "industry"
		case q.Has("lp_page"):
			active = "lp"
		case q.Has("compat_page"), q.Has("sources_page"):
			if d.Kind != itemKindAbyssal && d.Kind != itemKindGear {
				active = "attributes"
			}
		case q.Has("range"):
			active = "market"
		}
	}
	base := "/items/type/" + strconv.FormatInt(d.ID, 10) + "/"
	d.Tabs = buildPageTabs("Item details", base, "tab", "ib-tab-", active, defs)
}
