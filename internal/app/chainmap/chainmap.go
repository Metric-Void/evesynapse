// Package chainmap holds the shared server-rendered view model for
// multi-stage production and reaction chain maps. Both the Reaction
// Planner and the Build Planner populate Map and render it through
// templates/chain_map.html and static/chainmap.css.
package chainmap

// Map is one multi-stage chain rendered left-to-right (target first,
// inputs to the right) on wide containers and stacked vertically on
// narrow containers.
type Map struct {
	Interactive bool // enables click-path highlighting via data-cmap-* attributes
	Stages      []Stage
}

// Stage is one depth column of the chain map.
type Stage struct {
	Depth int
	Label string
	Dense bool
	Cards []Card
}

// Card is one item node inside a Stage.
type Card struct {
	TypeID     int64
	Name       string
	CatKey     string // optional category color key (reactions)
	Chip       string // BUILD | REACT | BUY | HAVE
	Tone       string // build | buy | have | risk
	ToggleHref string
	ToggleTo   string
	Flag       string // optional status flag (e.g. RUNNING)
	Cost       string
	Meta       string
	Note       string // optional secondary line (e.g. "Feeds Ferrogel")
	LinkHref   string // optional cross-planner link
	LinkLabel  string
	LinkClass  string // optional extra classes (e.g. "cmap-rx-link cmap-rx-free")
	LinkTitle  string
	FeedsIDs   string // comma-separated parent type IDs
	UsesIDs    string // comma-separated input type IDs
	W          string // bar width percent (applied via data-w)
	BarTone    string // "" (build) | buy | risk
	HideBar    bool
}
