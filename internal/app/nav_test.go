package app

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestSectionTabs: a section's own pages carry its tabs under the
// title, the current page marked, and the sidebar menu renders the
// same links; a page shared by two sections (killmails) is marked in
// the section it is shown under only.
func TestSectionTabs(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	code, body := getPage(t, app, cookie, "/market/ideas/")
	if code != http.StatusOK {
		t.Fatalf("GET /market/ideas/: status %d", code)
	}
	tabs := sectionTabsBlock(t, body)
	// The strip renders above the glass, not inside it: the nav
	// precedes .page-body in the document.
	if tabsAt, bodyAt := strings.Index(body, `<nav class="section-tabs"`), strings.Index(body, `<div class="page-body">`); tabsAt < 0 || bodyAt < 0 || tabsAt > bodyAt {
		t.Error("section tabs render inside .page-body; they belong above the glass, under the title")
	}
	// Trade Ideas sits in Tools & Analysis, one of the market
	// section's three groups: the strip shows the groups, with
	// Tools & Analysis marked, and the sub-row shows the
	// group's pages with Trade Ideas itself marked.
	for _, want := range []string{
		`<a href="/market/">Browse</a>`,
		`<a href="/market/trends/" class="active" aria-current="page">Tools &amp; Analysis</a>`,
		`<a href="/orders/">My Finances</a>`,
	} {
		mustContain(t, "market group tabs", tabs, want)
	}
	if strings.Count(tabs, `class="active"`) != 1 {
		t.Errorf("market group tabs mark %d clusters, want 1", strings.Count(tabs, `class="active"`))
	}
	sub := sectionSubTabsBlock(t, body)
	for _, want := range []string{
		`<a href="/market/trends/">Trends</a>`,
		`<a href="/market/baskets/">Baskets</a>`,
		`<a href="/market/ideas/" class="active" aria-current="page">Trade Ideas</a>`,
		`<a href="/market/scanner/">Spread Scanner</a>`,
		`<a href="/market/tradefinder/">Trade Finder</a>`,
		`<a href="/market/restock/">Restock Planner</a>`,
		`<a href="/market/leaderboard/">Top Stations</a>`,
	} {
		mustContain(t, "market subtabs", sub, want)
	}
	if strings.Count(sub, `class="active"`) != 1 {
		t.Errorf("market subtabs mark %d pages, want 1", strings.Count(sub, `class="active"`))
	}
	// The sidebar renders one market branch: its pages in
	// group order, Browse first, then Tools & Analysis, then
	// My Finances, and no branch for the groups themselves.
	branch := func(category string) string {
		at := strings.Index(body, `data-nav-category="`+category+`"`)
		if at < 0 {
			t.Fatalf("no %s branch in the sidebar", category)
		}
		menu := body[at:]
		if end := strings.Index(menu, "</details>"); end >= 0 {
			menu = menu[:end]
		}
		return menu
	}
	inOrder := func(menu string, hrefs ...string) {
		last := -1
		for _, href := range hrefs {
			at := strings.Index(menu, `href="`+href+`"`)
			if at < 0 {
				t.Errorf("sidebar menu misses %s", href)
				return
			}
			if at < last {
				t.Errorf("sidebar menu renders %s out of order", href)
				return
			}
			last = at
		}
	}
	inOrder(branch("market"), "/market/", "/contracts/search/", "/market/lp/", "/market/trends/", "/market/baskets/", "/market/ideas/", "/market/scanner/", "/market/tradefinder/", "/market/restock/", "/market/leaderboard/", "/orders/", "/contracts/")

	// The corporation strip is grouped: the strip shows the four
	// clusters, and the page itself is marked in the sub-row under
	// its cluster. The corporation killmails page lights People
	// (Killmails is a People page) and Corporation > Killmails
	// in the sub-row, not Pilot > Killmails.
	_, body = getPage(t, app, cookie, "/corporations/killmails/")
	tabs = sectionTabsBlock(t, body)
	for _, want := range []string{
		`<a href="/corporations/" class="active" aria-current="page">People</a>`,
		`<a href="/corporations/wallets/">Assets &amp; Money</a>`,
		`<a href="/doctrines/">Programs</a>`,
		`<a href="/discord/servers">Comms &amp; Admin</a>`,
	} {
		mustContain(t, "corp killmails group tabs", tabs, want)
	}
	if strings.Count(tabs, `class="active"`) != 1 {
		t.Errorf("corp group tabs mark %d clusters, want 1", strings.Count(tabs, `class="active"`))
	}
	sub = sectionSubTabsBlock(t, body)
	mustContain(t, "corp killmails subtabs", sub, `<a href="/corporations/killmails/" class="active" aria-current="page">Killmails</a>`)
	mustContain(t, "corp killmails subtabs", sub, `<a href="/corporations/">Overview</a>`)
	mustContain(t, "corp killmails subtabs", sub, `<a href="/corporations/members/">Members</a>`)
	mustContain(t, "corp killmails subtabs", sub, `<a href="/groups/">Groups</a>`)
	if strings.Count(sub, `class="active"`) != 1 {
		t.Errorf("corp killmails subtabs mark %d pages, want 1", strings.Count(sub, `class="active"`))
	}
	if strings.Contains(body, `<a href="/killmails/" class="active">`) {
		t.Error("Pilot > Killmails marked active on the corporation killmails page")
	}

	// The corporation overview lights People, with its own pages
	// in the sub-row.
	_, body = getPage(t, app, cookie, "/corporations/")
	tabs = sectionTabsBlock(t, body)
	mustContain(t, "corp overview group tabs", tabs, `<a href="/corporations/" class="active" aria-current="page">People</a>`)
	sub = sectionSubTabsBlock(t, body)
	mustContain(t, "corp overview subtabs", sub, `<a href="/corporations/" class="active" aria-current="page">Overview</a>`)
	mustContain(t, "corp overview subtabs", sub, `<a href="/corporations/members/">Members</a>`)
	mustContain(t, "corp overview subtabs", sub, `<a href="/groups/">Groups</a>`)
	mustContain(t, "corp overview subtabs", sub, `<a href="/corporations/killmails/">Killmails</a>`)

	// A page asked for one character passes it to its section's
	// tabs, so switching tabs keeps the pilot; other sections' links
	// stay bare.
	_, body = getPage(t, app, cookie, "/character/?character="+strconv.FormatInt(fixtureCharA, 10))
	tabs = sectionTabsBlock(t, body)
	mustContain(t, "character tabs", tabs, `href="/assets/?character=`+strconv.FormatInt(fixtureCharA, 10)+`"`)
	mustContain(t, "sidebar", body, `<a href="/market/scanner/">Spread Scanner</a>`)

	// Tools holds two pages, the Item Browser and Appraisal, and
	// each page's strip offers the other.
	_, body = getPage(t, app, cookie, "/items/")
	tabs = sectionTabsBlock(t, body)
	mustContain(t, "item browser tabs", tabs, `<a href="/items/" class="active" aria-current="page">Item Browser</a>`)
	mustContain(t, "item browser tabs", tabs, `<a href="/market/appraise/">Appraisal / Multi-Sell</a>`)
}

// sectionTabsBlock returns a page's section tab strip.
func sectionTabsBlock(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<nav class="section-tabs"`)
	if start < 0 {
		t.Fatal("no section tabs on the page")
	}
	end := strings.Index(body[start:], "</nav>")
	return body[start : start+end]
}

// sectionSubTabsBlock returns a page's group sub-row.
func sectionSubTabsBlock(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<nav class="section-subtabs"`)
	if start < 0 {
		t.Fatal("no section subtabs on the page")
	}
	end := strings.Index(body[start:], "</nav>")
	return body[start : start+end]
}

// TestSectionGroups pins every group map against the registered
// nav: every page of a grouped section belongs to exactly one
// group, so no page can fall out of the grouped strip (the
// runtime falls back to the flat strip for a page no group
// claims; this test is what keeps that a safety net). It also
// pins the grouped strip's shape: group tabs in map order,
// linking at each group's first page in nav order, with the
// active page's group marked and its pages in the sub-row.
func TestSectionGroups(t *testing.T) {
	for section, groups := range sectionGroups {
		claimed := map[string]string{}
		for _, g := range groups {
			for _, h := range g.Hrefs {
				if other, dup := claimed[h]; dup {
					t.Errorf("%s page %s claimed by both %s and %s", section, h, other, g.Label)
				}
				claimed[h] = g.Label
			}
		}
		for _, e := range sectionNav[section] {
			if _, ok := claimed[e.Href]; !ok {
				t.Errorf("%s page %s belongs to no group", section, e.Href)
			}
		}
	}

	links := navLinksFor("corporation", "corp_wallets.html", 0)
	tabs, sub := sectionTabsGrouped(links, "corporation")
	wantTabs := []navLink{
		{Href: "/corporations/", Label: "People"},
		{Href: "/corporations/wallets/", Label: "Assets & Money", Active: true},
		{Href: "/doctrines/", Label: "Programs"},
		{Href: "/discord/servers", Label: "Comms & Admin"},
	}
	if len(tabs) != len(wantTabs) {
		t.Fatalf("grouped strip has %d tabs, want %d", len(tabs), len(wantTabs))
	}
	for i, want := range wantTabs {
		if tabs[i] != want {
			t.Errorf("group tab %d = %+v, want %+v", i, tabs[i], want)
		}
	}
	wantSub := []string{"/corporations/wallets/", "/corporations/orders/", "/corporations/contracts/", "/corporations/assets/", "/corporations/structures/"}
	if len(sub) != len(wantSub) {
		t.Fatalf("sub-row has %d pages, want %d", len(sub), len(wantSub))
	}
	for i, href := range wantSub {
		if sub[i].Href != href {
			t.Errorf("sub-row page %d = %s, want %s", i, sub[i].Href, href)
		}
	}
	if !sub[0].Active {
		t.Error("the wallets page is not marked in its sub-row")
	}

	// These market sections are ungrouped: each passes through
	// flat, in section order, with no sub-row.
	for _, tc := range []struct {
		section, page string
		want          []navLink
	}{} {
		flat, flatSub := sectionTabsGrouped(navLinksFor(tc.section, tc.page, 0), tc.section)
		if flatSub != nil {
			t.Errorf("%s strip has a sub-row, want none", tc.section)
		}
		if len(flat) != len(tc.want) {
			t.Fatalf("%s strip has %d tabs, want %d", tc.section, len(flat), len(tc.want))
		}
		for i, want := range tc.want {
			if flat[i] != want {
				t.Errorf("%s tab %d = %+v, want %+v", tc.section, i, flat[i], want)
			}
		}
	}

	// The pilot strip: four clusters, the wallet in Assets &
	// Money's sub-row.
	ptabs, psub := sectionTabsGrouped(navLinksFor("pilot", "wallet.html", 0), "pilot")
	wantPTabs := []navLink{
		{Href: "/character/", Label: "Character"},
		{Href: "/skills/plans", Label: "Skills"},
		{Href: "/assets/", Label: "Assets & Money", Active: true},
		{Href: "/mail/", Label: "Comms"},
	}
	if len(ptabs) != len(wantPTabs) {
		t.Fatalf("pilot strip has %d group tabs, want %d", len(ptabs), len(wantPTabs))
	}
	for i, want := range wantPTabs {
		if ptabs[i] != want {
			t.Errorf("pilot group tab %d = %+v, want %+v", i, ptabs[i], want)
		}
	}
	if len(psub) != 2 || psub[0].Href != "/assets/" || psub[1].Href != "/wallet/" || !psub[1].Active {
		t.Errorf("pilot sub-row = %+v, want Assets and the active Wallet", psub)
	}

	// The industry strip: Production, Pipelines, Reactions,
	// Planetary and Settings. Pipelines is its own cluster: the
	// queue and Hangar sources are a different kind of work from a
	// page that reads one order or one job. My Structures lives
	// under Settings in the sidebar and appears as a cross-link in
	// both Production's and Reactions' sub-rows.
	itabs, isub := sectionTabsGrouped(navLinksFor("industry", "planets.html", 0), "industry")
	wantITabs := []navLink{
		{Href: "/industry/", Label: "Production"},
		{Href: "/industry/pipelines/", Label: "Pipelines"},
		{Href: "/industry/reactions/", Label: "Reactions"},
		{Href: "/planets/", Label: "Planetary", Active: true},
		{Href: "/industry/structures/", Label: "Settings"},
	}
	if len(itabs) != len(wantITabs) {
		t.Fatalf("industry strip has %d group tabs, want %d", len(itabs), len(wantITabs))
	}
	for i, want := range wantITabs {
		if itabs[i] != want {
			t.Errorf("industry group tab %d = %+v, want %+v", i, itabs[i], want)
		}
	}
	if len(isub) != 2 || isub[0].Href != "/planets/" || isub[1].Href != "/industry/pi/" || !isub[0].Active {
		t.Errorf("industry sub-row = %+v, want My Colonies (active) and the PI Planner", isub)
	}
	_, prodSub := sectionTabsGrouped(navLinksFor("industry", "industry_jobs.html", 0), "industry")
	if len(prodSub) != 6 || prodSub[4].Href != "/industry/stock-watch/" || prodSub[5].Href != "/industry/structures/" || prodSub[5].Active {
		t.Errorf("production sub-row = %+v, want My Structures appended as a cross-link", prodSub)
	}
	// The Pipelines sub-row carries the queue, the source and settings
	// pages that belong to pipeline work, in nav order, with the
	// blueprint defaults appended after Gas.
	pipeSub := []struct {
		href, label, page string
	}{
		{"/industry/pipelines/", "Pipelines", "pipelines.html"},
		{"/industry/hangars/", "Hangars", "pipeline_hangars.html"},
		{"/industry/pipelines/materials/", "Materials", "pipeline_materials.html"},
		{"/industry/pipelines/gas/", "Gas", "pipeline_gas.html"},
		{"/industry/blueprints/", "Blueprints", "pipeline_blueprints.html"},
	}
	for i, want := range pipeSub {
		tabs, sub := sectionTabsGrouped(navLinksFor("industry", want.page, 0), "industry")
		if len(tabs) != 5 || !tabs[1].Active || tabs[1].Label != "Pipelines" {
			t.Errorf("%s strip = %+v, want the Pipelines group active", want.page, tabs)
			continue
		}
		if len(sub) != len(pipeSub) {
			t.Errorf("%s sub-row has %d pages, want %d: %+v", want.page, len(sub), len(pipeSub), sub)
			continue
		}
		for j, got := range sub {
			if got.Href != pipeSub[j].href || got.Label != pipeSub[j].label || got.Active != (j == i) {
				t.Errorf("%s sub-row page %d = %+v, want %s %q active=%v", want.page, j, got, pipeSub[j].href, pipeSub[j].label, j == i)
			}
		}
	}
	_, rxSub := sectionTabsGrouped(navLinksFor("industry", "reactions.html", 0), "industry")
	if len(rxSub) != 3 || rxSub[2].Href != "/industry/structures/" || rxSub[2].Active {
		t.Errorf("reactions sub-row = %+v, want My Structures appended as a cross-link", rxSub)
	}
	stTabs, stSub := sectionTabsGrouped(navLinksFor("industry", "industry_structures.html", 0), "industry")
	if len(stTabs) != 5 || !stTabs[4].Active || len(stSub) == 0 || stSub[0].Href != "/industry/structures/" || !stSub[0].Active {
		t.Errorf("structures strip = %+v / %+v, want Settings active with My Structures first", stTabs, stSub)
	}
	// The Settings sub-row carries the pipeline's settings pages.
	// The blueprint defaults page moved to Pipelines at /industry/blueprints/;
	// the old pipeline path is a handler only and must not be nav.
	var settings []string
	for _, l := range stSub {
		settings = append(settings, l.Href)
	}
	for _, moved := range []string{"/industry/blueprints/", "/industry/hangars/", "/industry/pipelines/hangars/"} {
		if slices.Contains(settings, moved) {
			t.Errorf("settings sub-row = %v, want %s moved to Pipelines", settings, moved)
		}
	}
	for _, want := range []string{"/industry/reprocessing/", "/industry/unrefined-reactions/"} {
		if !slices.Contains(settings, want) {
			t.Errorf("settings sub-row = %v, want %s", settings, want)
		}
	}
	for _, legacy := range []string{"/industry/pipelines/blueprints/", "/industry/pipelines/reprocessing/", "/industry/pipelines/reactions/"} {
		if slices.Contains(settings, legacy) {
			t.Errorf("settings sub-row = %v, want the old pipeline path %s left to its handler", settings, legacy)
		}
	}

	// The market strip: Browse, Tools & Analysis and My
	// Finances, the trade ideas page in Tools & Analysis's
	// sub-row.
	mtabs, msub := sectionTabsGrouped(navLinksFor("market", "market_tradeideas.html", 0), "market")
	wantMTabs := []navLink{
		{Href: "/market/", Label: "Browse"},
		{Href: "/market/trends/", Label: "Tools & Analysis", Active: true},
		{Href: "/orders/", Label: "My Finances"},
	}
	if len(mtabs) != len(wantMTabs) {
		t.Fatalf("market strip has %d group tabs, want %d", len(mtabs), len(wantMTabs))
	}
	for i, want := range wantMTabs {
		if mtabs[i] != want {
			t.Errorf("market group tab %d = %+v, want %+v", i, mtabs[i], want)
		}
	}
	if len(msub) != 10 || msub[0].Href != "/market/trends/" || msub[3].Href != "/market/ideas/" || msub[7].Href != "/market/maintenance/" || msub[8].Href != "/market/repro-watcher/" || msub[9].Href != "/market/leaderboard/" || !msub[3].Active {
		t.Errorf("market sub-row = %+v, want the ten Tools & Analysis pages with Trade Ideas active", msub)
	}

	// An ungrouped section passes through flat, with no sub-row.
	flat, flatSub := sectionTabsGrouped(navLinksFor("tools", "items.html", 0), "tools")
	if flatSub != nil || len(flat) != len(sectionNav["tools"]) {
		t.Error("the tools strip changed shape under grouping")
	}
}

// TestNavGroupsMirror pins the sidebar's grouped menus against
// the same map the tab strip renders from: each grouped
// section's menu carries its group headings in map order, each
// group's pages in nav order, and every page appears under
// exactly one heading, a grouping that exists in the strip but
// not the menu (or the other way round) fails here. Ungrouped
// sections get no menu groups at all.
func TestNavGroupsMirror(t *testing.T) {
	links := navLinksFor("corporation", "corp_fits.html", 0)
	groups := navGroupsFor(links)["corporation"]
	want := []struct {
		label string
		hrefs []string
	}{
		{"People", []string{"/corporations/", "/corporations/members/", "/corporations/killmails/", "/groups/"}},
		{"Assets & Money", []string{"/corporations/wallets/", "/corporations/orders/", "/corporations/contracts/", "/corporations/assets/", "/corporations/structures/"}},
		{"Programs", []string{"/doctrines/", "/doctrines/fits/", "/srp/"}},
		{"Comms & Admin", []string{"/discord/servers", "/corporations/settings/", "/corporations/asset-settings/"}},
	}
	if len(groups) != len(want) {
		t.Fatalf("sidebar has %d corporation groups, want %d", len(groups), len(want))
	}
	seen := map[string]int{}
	for gi, w := range want {
		g := groups[gi]
		if g.Label != w.label {
			t.Errorf("sidebar group %d = %q, want %q", gi, g.Label, w.label)
		}
		if len(g.Links) != len(w.hrefs) {
			t.Fatalf("sidebar group %q has %d pages, want %d", w.label, len(g.Links), len(w.hrefs))
		}
		for li, href := range w.hrefs {
			if g.Links[li].Href != href {
				t.Errorf("sidebar group %q page %d = %s, want %s", w.label, li, g.Links[li].Href, href)
			}
			seen[href]++
		}
	}
	for _, e := range sectionNav["corporation"] {
		if seen[e.Href] != 1 {
			t.Errorf("corporation page %s appears %d times in the sidebar groups, want 1", e.Href, seen[e.Href])
		}
	}
	// The viewed page is marked inside its group.
	programs := groups[2]
	if !programs.Links[1].Active {
		t.Error("the loadouts page is not marked in the sidebar's Programs group")
	}

	// The sections grouped after corporation carry the same
	// pinning: headings in map order, each group's pages in nav
	// order, every page under exactly one heading, and the
	// viewed page marked inside its group.
	for _, tc := range []struct {
		section string
		page    string
		want    []struct {
			label string
			hrefs []string
		}
		activeGroup, activeLink int
	}{
		{"pilot", "wallet.html", []struct {
			label string
			hrefs []string
		}{
			{"Character", []string{"/character/", "/characters/", "/killmails/"}},
			{"Skills", []string{"/skills/plans", "/skills/templates", "/skills/check"}},
			{"Assets & Money", []string{"/assets/", "/wallet/"}},
			{"Comms", []string{"/mail/", "/calendar/", "/contacts/"}},
		}, 2, 1},
		{"industry", "planets.html", []struct {
			label string
			hrefs []string
		}{
			{"Production", []string{"/industry/", "/industry/jobs/", "/industry/mining/", "/planner/", "/industry/stock-watch/"}},
			{"Pipelines", []string{"/industry/pipelines/", "/industry/hangars/", "/industry/pipelines/materials/", "/industry/pipelines/gas/", "/industry/blueprints/"}},
			{"Reactions", []string{"/industry/reactions/", "/industry/reactions/plan/"}},
			{"Planetary", []string{"/planets/", "/industry/pi/"}},
			{"Settings", []string{"/industry/structures/", "/industry/reprocessing/", "/industry/unrefined-reactions/"}},
		}, 3, 0},
		{"market", "market_tradeideas.html", []struct {
			label string
			hrefs []string
		}{
			{"Browse", []string{"/market/", "/contracts/search/", "/market/lp/"}},
			{"Tools & Analysis", []string{"/market/trends/", "/market/heatmap/", "/market/baskets/", "/market/ideas/", "/market/scanner/", "/market/tradefinder/", "/market/restock/", "/market/maintenance/", "/market/repro-watcher/", "/market/leaderboard/"}},
			{"My Finances", []string{"/orders/", "/contracts/", "/profit/"}},
		}, 1, 3},
		{"intel", "intel_fw.html", []struct {
			label string
			hrefs []string
		}{
			{"Killboard", []string{"/intel/kills/", "/intel/kills/top/", "/intel/battles/"}},
			{"Live intel", []string{"/intel/feed/", "/intel/channels/", "/intel/workbench/", "/intel/scan/"}},
			{"Territory", []string{"/intel/sov/", "/intel/fw/", "/intel/wars/", "/intel/incursions/"}},
		}, 2, 1},
	} {
		sgs := navGroupsFor(navLinksFor(tc.section, tc.page, 0))[tc.section]
		if len(sgs) != len(tc.want) {
			t.Fatalf("sidebar has %d %s groups, want %d", len(sgs), tc.section, len(tc.want))
		}
		seen := map[string]int{}
		for gi, w := range tc.want {
			g := sgs[gi]
			if g.Label != w.label {
				t.Errorf("sidebar %s group %d = %q, want %q", tc.section, gi, g.Label, w.label)
			}
			if len(g.Links) != len(w.hrefs) {
				t.Fatalf("sidebar %s group %q has %d pages, want %d", tc.section, w.label, len(g.Links), len(w.hrefs))
			}
			for li, href := range w.hrefs {
				if g.Links[li].Href != href {
					t.Errorf("sidebar %s group %q page %d = %s, want %s", tc.section, w.label, li, g.Links[li].Href, href)
				}
				seen[href]++
			}
		}
		for _, e := range sectionNav[tc.section] {
			if seen[e.Href] != 1 {
				t.Errorf("%s page %s appears %d times in the sidebar groups, want 1", tc.section, e.Href, seen[e.Href])
			}
		}
		if !sgs[tc.activeGroup].Links[tc.activeLink].Active {
			t.Errorf("the %s page is not marked in its sidebar group", tc.section)
		}
	}

	// No group map, no grouped menu: the short sections stay
	// flat.
	for _, section := range []string{"fitting", "tools"} {
		if _, ok := navGroupsFor(navLinksFor(section, "", 0))[section]; ok {
			t.Errorf("the %s menu gained groups; only mapped sections group", section)
		}
	}

	// The rendered sidebar carries the headings: the corporation
	// menu on a corporation page shows the four labels, in
	// order, with Groups up in People (not down in the flat
	// list's tail where the registry order puts it).
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")
	_, body := getPage(t, app, cookie, "/corporations/killmails/")
	at := strings.Index(body, `data-nav-category="corporation"`)
	if at < 0 {
		t.Fatal("no corporation branch in the sidebar")
	}
	menu := body[at:]
	if end := strings.Index(menu, "</details>"); end >= 0 {
		menu = menu[:end]
	}
	last := -1
	for _, label := range []string{"People", "Assets &amp; Money", "Programs", "Comms &amp; Admin"} {
		i := strings.Index(menu, label+`</p>`)
		if i < 0 {
			t.Errorf("sidebar corporation menu misses the %s heading", label)
			continue
		}
		if i < last {
			t.Errorf("sidebar group heading %s is out of order", label)
		}
		last = i
	}
	peopleAt := strings.Index(menu, `People</p>`)
	assetsAt := strings.Index(menu, `Assets &amp; Money</p>`)
	groupsAt := strings.Index(menu, `href="/groups/"`)
	if peopleAt < 0 || assetsAt < 0 || groupsAt < 0 {
		t.Fatalf("sidebar menu landmarks missing: people %d, assets %d, groups link %d", peopleAt, assetsAt, groupsAt)
	}
	if !(peopleAt < groupsAt && groupsAt < assetsAt) {
		t.Error("the Groups page does not render inside the sidebar's People group")
	}
}

// TestBlueprintDefaultsNavIsCanonical pins where the pipeline blueprint
// defaults page lives in the nav: /industry/blueprints/ under the label
// Blueprints, in Industry's Pipelines group after Gas, marked when it is
// the page shown, and mirrored by the quick jump palette. The old pipeline
// path stays a handler for shared links and must not be a nav destination,
// so it appears neither in sectionNav nor in the palette.
func TestBlueprintDefaultsNavIsCanonical(t *testing.T) {
	const canonical, legacy, gas = "/industry/blueprints/", "/industry/pipelines/blueprints/", "/industry/pipelines/gas/"
	var entry *navEntry
	gasAt, blueAt := -1, -1
	for i := range sectionNav["industry"] {
		e := sectionNav["industry"][i]
		if e.Href == legacy {
			t.Errorf("the industry nav still lists %s; it is a handler only", legacy)
		}
		if e.Href == gas {
			gasAt = i
		}
		if e.Href == canonical {
			entry = &sectionNav["industry"][i]
			blueAt = i
		}
	}
	if entry == nil {
		t.Fatalf("the industry nav has no %s entry", canonical)
	}
	if gasAt < 0 || blueAt <= gasAt {
		t.Errorf("industry nav puts %s at %d, want after %s at %d", canonical, blueAt, gas, gasAt)
	}
	if entry.Label != "Blueprints" {
		t.Errorf("%s is labelled %q, want Blueprints", canonical, entry.Label)
	}
	if !slices.Contains(entry.Pages, "pipeline_blueprints.html") {
		t.Errorf("%s covers %v, want pipeline_blueprints.html", canonical, entry.Pages)
	}

	// The page is marked active where it sits: under Pipelines, in the
	// strip's sub-row and in the sidebar's grouped menu.
	links := navLinksFor("industry", "pipeline_blueprints.html", 0)["industry"]
	var active *navLink
	for i := range links {
		if links[i].Active {
			active = &links[i]
		}
	}
	if active == nil || active.Href != canonical {
		t.Errorf("industry links = %+v, want %s marked active", links, canonical)
	}
	groups := navGroupsFor(navLinksFor("industry", "pipeline_blueprints.html", 0))["industry"]
	if len(groups) == 0 {
		t.Fatal("the industry menu is not grouped")
	}
	var inPipelines, inSettings, marked bool
	for _, g := range groups {
		for _, l := range g.Links {
			if l.Href != canonical {
				continue
			}
			switch g.Label {
			case "Pipelines":
				inPipelines, marked = true, l.Active
			case "Settings":
				inSettings = true
			}
		}
	}
	if !inPipelines {
		t.Errorf("sidebar groups = %+v, want %s under Pipelines", groups, canonical)
	}
	if !marked {
		t.Errorf("%s is not marked active in the sidebar's Pipelines group", canonical)
	}
	if inSettings {
		t.Errorf("sidebar groups = %+v, want %s moved out of Settings", groups, canonical)
	}

	// The palette lists the canonical page and not the legacy path.
	jsBytes, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	js := string(jsBytes)
	start := strings.Index(js, "var quickJumpPages = [")
	if start < 0 {
		t.Fatal("quickJumpPages block not found in app.js")
	}
	end := strings.Index(js[start:], "];")
	if end < 0 {
		t.Fatal("quickJumpPages block end not found in app.js")
	}
	block := js[start : start+end]
	if !strings.Contains(block, `url: "`+canonical+`"`) {
		t.Errorf("the palette misses %s", canonical)
	}
	if !strings.Contains(block, `url: "`+gas+`"`) {
		t.Errorf("the palette misses %s", gas)
	}
	if gasAt, blueAt := strings.Index(block, `url: "`+gas+`"`), strings.Index(block, `url: "`+canonical+`"`); gasAt < 0 || blueAt <= gasAt {
		t.Errorf("the palette puts %s at %d, want after %s at %d", canonical, blueAt, gas, gasAt)
	}
	if strings.Contains(block, `url: "`+legacy+`"`) {
		t.Errorf("the palette still lists the handler-only %s", legacy)
	}
}

// TestPipelineSettingsNavIsCanonical pins the reprocessing and unrefined
// reaction settings pages at their canonical industry paths, in the
// Settings group, active there, and mirrored by the quick jump palette.
// The old pipeline paths stay handlers only and appear in neither the nav
// nor the palette.
func TestPipelineSettingsNavIsCanonical(t *testing.T) {
	wants := []struct {
		canonical, legacy, label, page string
	}{
		{"/industry/reprocessing/", "/industry/pipelines/reprocessing/", "Reprocessing Settings", "pipeline_reprocessing.html"},
		{"/industry/unrefined-reactions/", "/industry/pipelines/reactions/", "Unrefined Reactions", "pipeline_reactions.html"},
	}
	jsBytes, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	js := string(jsBytes)
	start := strings.Index(js, "var quickJumpPages = [")
	if start < 0 {
		t.Fatal("quickJumpPages block not found in app.js")
	}
	end := strings.Index(js[start:], "];")
	if end < 0 {
		t.Fatal("quickJumpPages block end not found in app.js")
	}
	block := js[start : start+end]

	for _, w := range wants {
		var entry *navEntry
		for i := range sectionNav["industry"] {
			e := sectionNav["industry"][i]
			if e.Href == w.legacy {
				t.Errorf("the industry nav still lists %s; it is a handler only", w.legacy)
			}
			if e.Href == w.canonical {
				entry = &sectionNav["industry"][i]
			}
		}
		if entry == nil {
			t.Fatalf("the industry nav has no %s entry", w.canonical)
		}
		if entry.Label != w.label {
			t.Errorf("%s is labelled %q, want %q", w.canonical, entry.Label, w.label)
		}
		if !slices.Contains(entry.Pages, w.page) {
			t.Errorf("%s covers %v, want %s", w.canonical, entry.Pages, w.page)
		}
		links := navLinksFor("industry", w.page, 0)["industry"]
		var active *navLink
		for i := range links {
			if links[i].Active {
				active = &links[i]
			}
		}
		if active == nil || active.Href != w.canonical {
			t.Errorf("industry links for %s = %+v, want %s active", w.page, links, w.canonical)
		}
		groups := navGroupsFor(navLinksFor("industry", w.page, 0))["industry"]
		var inSettings, marked bool
		for _, g := range groups {
			if g.Label != "Settings" {
				continue
			}
			for _, l := range g.Links {
				if l.Href == w.canonical {
					inSettings, marked = true, l.Active
				}
			}
		}
		if !inSettings || !marked {
			t.Errorf("sidebar groups for %s = %+v, want %s active under Settings", w.page, groups, w.canonical)
		}
		if !strings.Contains(block, `url: "`+w.canonical+`"`) {
			t.Errorf("the palette misses %s", w.canonical)
		}
		if strings.Contains(block, `url: "`+w.legacy+`"`) {
			t.Errorf("the palette still lists the handler-only %s", w.legacy)
		}
	}
}

// TestHangarsNavInPipelines pins the hangar source page under Industry's
// Pipelines group as Hangars. The canonical URL stays /industry/hangars/,
// the legacy path remains a handler only (absent from the nav and the
// palette), and the page is active in the sidebar's Pipelines group.
func TestHangarsNavInPipelines(t *testing.T) {
	const canonical, legacy = "/industry/hangars/", "/industry/pipelines/hangars/"
	var entry *navEntry
	for i := range sectionNav["industry"] {
		e := sectionNav["industry"][i]
		if e.Href == legacy {
			t.Errorf("the industry nav lists the handler-only %s", legacy)
		}
		if e.Href == canonical {
			entry = &sectionNav["industry"][i]
		}
	}
	if entry == nil {
		t.Fatalf("the industry nav has no %s entry", canonical)
	}
	if entry.Label != "Hangars" {
		t.Errorf("%s is labelled %q, want Hangars", canonical, entry.Label)
	}
	if !slices.Contains(entry.Pages, "pipeline_hangars.html") {
		t.Errorf("%s covers %v, want pipeline_hangars.html", canonical, entry.Pages)
	}

	links := navLinksFor("industry", "pipeline_hangars.html", 0)["industry"]
	var active *navLink
	for i := range links {
		if links[i].Active {
			active = &links[i]
		}
	}
	if active == nil || active.Href != canonical || active.Label != "Hangars" {
		t.Errorf("industry links = %+v, want %s (Hangars) active", links, canonical)
	}
	groups := navGroupsFor(navLinksFor("industry", "pipeline_hangars.html", 0))["industry"]
	var inPipelines, inSettings, marked bool
	for _, g := range groups {
		for _, l := range g.Links {
			if l.Href != canonical {
				continue
			}
			switch g.Label {
			case "Pipelines":
				inPipelines, marked = true, l.Active
			case "Settings":
				inSettings = true
			}
		}
	}
	if !inPipelines || !marked {
		t.Errorf("sidebar groups = %+v, want %s active under Pipelines", groups, canonical)
	}
	if inSettings {
		t.Errorf("sidebar groups = %+v, want %s moved out of Settings", groups, canonical)
	}

	jsBytes, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	js := string(jsBytes)
	start := strings.Index(js, "var quickJumpPages = [")
	if start < 0 {
		t.Fatal("quickJumpPages block not found in app.js")
	}
	end := strings.Index(js[start:], "];")
	if end < 0 {
		t.Fatal("quickJumpPages block end not found in app.js")
	}
	block := js[start : start+end]
	if !strings.Contains(block, `{ name: "Hangars", url: "`+canonical+`" }`) {
		t.Errorf("the palette misses %s as Hangars", canonical)
	}
	if strings.Contains(block, `url: "`+legacy+`"`) {
		t.Errorf("the palette still lists the handler-only %s", legacy)
	}
}

// TestMaterialsAndGasNavInPipelines pins Materials and Gas under
// Industry's Pipelines group, in order after Hangars, active there,
// and mirrored by the quick jump palette.
func TestMaterialsAndGasNavInPipelines(t *testing.T) {
	wants := []struct {
		href, label, page string
	}{
		{"/industry/pipelines/materials/", "Materials", "pipeline_materials.html"},
		{"/industry/pipelines/gas/", "Gas", "pipeline_gas.html"},
	}

	jsBytes, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	js := string(jsBytes)
	start := strings.Index(js, "var quickJumpPages = [")
	if start < 0 {
		t.Fatal("quickJumpPages block not found in app.js")
	}
	end := strings.Index(js[start:], "];")
	if end < 0 {
		t.Fatal("quickJumpPages block end not found in app.js")
	}
	block := js[start : start+end]

	for _, w := range wants {
		var entry *navEntry
		for i := range sectionNav["industry"] {
			if sectionNav["industry"][i].Href == w.href {
				entry = &sectionNav["industry"][i]
				break
			}
		}
		if entry == nil {
			t.Fatalf("the industry nav has no %s entry", w.href)
		}
		if entry.Label != w.label {
			t.Errorf("%s is labelled %q, want %q", w.href, entry.Label, w.label)
		}
		if !slices.Contains(entry.Pages, w.page) {
			t.Errorf("%s covers %v, want %s", w.href, entry.Pages, w.page)
		}

		links := navLinksFor("industry", w.page, 0)["industry"]
		var active *navLink
		for i := range links {
			if links[i].Active {
				active = &links[i]
			}
		}
		if active == nil || active.Href != w.href || active.Label != w.label {
			t.Errorf("industry links for %s = %+v, want %s (%s) active", w.page, links, w.href, w.label)
		}
		groups := navGroupsFor(navLinksFor("industry", w.page, 0))["industry"]
		var inPipelines, marked bool
		for _, g := range groups {
			if g.Label != "Pipelines" {
				continue
			}
			for _, l := range g.Links {
				if l.Href == w.href {
					inPipelines, marked = true, l.Active
				}
			}
		}
		if !inPipelines || !marked {
			t.Errorf("sidebar groups for %s = %+v, want %s active under Pipelines", w.page, groups, w.href)
		}
		if !strings.Contains(block, `{ name: "`+w.label+`", url: "`+w.href+`" }`) {
			t.Errorf("the palette misses %s as %s", w.href, w.label)
		}
	}
}
