package app

import "net/url"

// pageTab is one tab of a page's tab bar (the "ui-tabbar" partial in
// sectiontabs.html, FRONTEND.md "Tabs"). Href is the page itself with
// ?<param>=<key>, so the tab works as a plain link with JavaScript
// off and can be shared; Panel is the id of the panel it shows, so
// app.js switches panels in place without a reload.
type pageTab struct {
	Key   string
	Label string
	Href  string
	Panel string
	On    bool
	Solo  bool // the page's only tab: no bar, so its panel is plain content
}

// pageTabs is a page's tab bar. The page renders every panel and
// hides all but the one that is On, so a shared link opens straight
// on its tab.
type pageTabs struct {
	Label string // the tablist's accessible name
	Param string // the query parameter naming the tab
	Tabs  []pageTab
}

// pageTabDef names one tab: its key in the URL and its label.
type pageTabDef struct{ Key, Label string }

// buildPageTabs lays out the tabs in order. The first tab is the
// page's default and its link carries no parameter, so the page has
// one address for it. active names the tab to show; an empty or
// unknown key shows the first. idPrefix keeps panel ids unique on
// the page.
func buildPageTabs(label, base, param, idPrefix, active string, defs []pageTabDef) *pageTabs {
	if len(defs) == 0 {
		return nil
	}
	known := false
	for _, d := range defs {
		if d.Key == active {
			known = true
		}
	}
	if !known {
		active = defs[0].Key
	}
	t := &pageTabs{Label: label, Param: param}
	for i, d := range defs {
		href := base
		if i > 0 {
			href = base + "?" + param + "=" + url.QueryEscape(d.Key)
		}
		t.Tabs = append(t.Tabs, pageTab{Key: d.Key, Label: d.Label, Href: href, Panel: idPrefix + d.Key, On: d.Key == active, Solo: len(defs) == 1})
	}
	return t
}

// Bar reports whether the page shows a tab bar: one tab is just the
// page, so it renders without one.
func (t *pageTabs) Bar() bool { return t != nil && len(t.Tabs) > 1 }

// Panel returns the tab with this key, nil when the page has none,
// so a template wraps a panel in {{with $tabs.Panel "key"}}.
func (t *pageTabs) Panel(key string) *pageTab {
	if t == nil {
		return nil
	}
	for i := range t.Tabs {
		if t.Tabs[i].Key == key {
			return &t.Tabs[i]
		}
	}
	return nil
}

// Has reports whether the page has a tab with this key.
func (t *pageTabs) Has(key string) bool { return t.Panel(key) != nil }
