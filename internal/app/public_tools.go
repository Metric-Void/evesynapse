package app

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"evesynapse/internal/app/module"
)

// ---------------------------------------------------------------------------
// Public tools access policy (PUBLIC_TOOLS=off, PUBLIC_TOOLS_DISABLED=...).
// By default every public tool is open to anonymous visitors. Private and
// alliance installs can disable all public tools at once or turn them off
// individually: disabled tools require sign-in, disappear from the landing
// page and anonymous navigation, and are omitted from sitemap.xml.
// Signed-in accounts always keep full access to every tool.
// ---------------------------------------------------------------------------

const (
	pubToolDemo        = "demo"
	pubToolFittings    = "fittings"
	pubToolPublicFits  = "public_fits"
	pubToolPlanner     = "planner"
	pubToolPI          = "pi"
	pubToolMarket      = "market"
	pubToolTrends      = "trends"
	pubToolAppraisal   = "appraisal"
	pubToolBaskets     = "baskets"
	pubToolLP          = "lp"
	pubToolContracts   = "contracts"
	pubToolScanner     = "scanner"
	pubToolTradefinder = "tradefinder"
	pubToolIdeas       = "ideas"
	pubToolLeaderboard = "leaderboard"
	pubToolScan        = "scan"
	pubToolMap         = "map"
	pubToolWars        = "wars"
	pubToolIncursions  = "incursions"
	pubToolFW          = "fw"
	pubToolKillboard   = "killboard"
	pubToolItems       = "items"
	pubToolFleets      = "fleets"
	pubToolPlaces      = "places"
	pubToolSearch      = "search"
)

var allPublicToolKeys = []string{
	pubToolDemo,
	pubToolFittings,
	pubToolPublicFits,
	pubToolPlanner,
	pubToolPI,
	pubToolMarket,
	pubToolTrends,
	pubToolAppraisal,
	pubToolBaskets,
	pubToolLP,
	pubToolContracts,
	pubToolScanner,
	pubToolTradefinder,
	pubToolIdeas,
	pubToolLeaderboard,
	pubToolScan,
	pubToolMap,
	pubToolWars,
	pubToolIncursions,
	pubToolFW,
	pubToolKillboard,
	pubToolItems,
	pubToolFleets,
	pubToolPlaces,
	pubToolSearch,
}

var publicToolCanonical = func() map[string][]string {
	m := make(map[string][]string, len(allPublicToolKeys)+10)
	for _, k := range allPublicToolKeys {
		m[k] = []string{k}
	}
	// Aliases and group shorthands.
	m["publicfits"] = []string{pubToolPublicFits}
	m["dscan"] = []string{pubToolScan}
	m["kills"] = []string{pubToolKillboard}
	m["appraise"] = []string{pubToolAppraisal}
	m["fitting"] = []string{pubToolFittings, pubToolPublicFits}
	m["industry"] = []string{pubToolPlanner, pubToolPI}
	m["trading"] = []string{pubToolScanner, pubToolTradefinder, pubToolIdeas, pubToolLeaderboard}
	m["intel"] = []string{pubToolScan, pubToolWars, pubToolIncursions, pubToolFW, pubToolKillboard}
	m["market_all"] = []string{pubToolMarket, pubToolTrends, pubToolAppraisal, pubToolBaskets, pubToolLP, pubToolScanner, pubToolTradefinder, pubToolIdeas, pubToolLeaderboard}
	m["all"] = allPublicToolKeys
	return m
}()

type publicToolsPolicy struct {
	allOff   bool
	disabled map[string]bool
	err      error
}

func loadPublicToolsPolicy(getenv func(string) string) publicToolsPolicy {
	var p publicToolsPolicy
	switch v := strings.ToLower(strings.TrimSpace(getenv("PUBLIC_TOOLS"))); v {
	case "", "on", "1", "true":
	case "off", "0", "false":
		p.allOff = true
	default:
		p.err = fmt.Errorf("PUBLIC_TOOLS: invalid value %q (want on or off)", v)
		return p
	}
	raw := strings.TrimSpace(getenv("PUBLIC_TOOLS_DISABLED"))
	if raw == "" {
		return p
	}
	p.disabled = map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		tok := strings.ToLower(strings.TrimSpace(part))
		if tok == "" {
			continue
		}
		tok = strings.ReplaceAll(tok, "-", "_")
		keys, ok := publicToolCanonical[tok]
		if !ok {
			valid := make([]string, len(allPublicToolKeys))
			copy(valid, allPublicToolKeys)
			sort.Strings(valid)
			p.err = fmt.Errorf("PUBLIC_TOOLS_DISABLED: unknown tool %q (known: %s)", tok, strings.Join(valid, ", "))
			return p
		}
		for _, k := range keys {
			p.disabled[k] = true
		}
	}
	return p
}

// Disabled reports whether the named public tool is closed to
// anonymous visitors.
func (p publicToolsPolicy) Disabled(tool string) bool {
	if tool == "" {
		return false
	}
	return p.allOff || p.disabled[tool]
}

// Enabled reports whether the named public tool is open to anonymous
// visitors.
func (p publicToolsPolicy) Enabled(tool string) bool {
	return !p.Disabled(tool)
}

// Restricted reports whether any public tool is closed to anonymous visitors.
func (p publicToolsPolicy) Restricted() bool {
	return p.allOff || len(p.disabled) > 0
}

// demoOpen reports whether the shared demo account may be used on
// this install. It is closed when PUBLIC_TOOLS turns the demo off,
// and on any install whose sign-ups are limited by EVE_ALLOWED_*_IDS:
// a private install lets no outsider in, the demo door included.
func (app *Application) demoOpen() bool {
	return app.cfg.publicTools.Enabled(pubToolDemo) && !app.cfg.signUp.restricted()
}

// publicToolForPath maps an HTTP request path to its public tool key,
// or "" when the path is not a public tool (landing, auth, static,
// info pages, signed-in-only routes, or API).
func publicToolForPath(path string) string {
	switch {
	case path == "/auth/demo":
		return pubToolDemo
	case strings.HasPrefix(path, "/fittings/public"), strings.HasPrefix(path, "/fittings/share"):
		return pubToolPublicFits
	case strings.HasPrefix(path, "/fittings"):
		return pubToolFittings
	case strings.HasPrefix(path, "/planner"):
		return pubToolPlanner
	case strings.HasPrefix(path, "/industry/pi"):
		return pubToolPI
	case strings.HasPrefix(path, "/industry/structures"):
		return pubToolMarket
	case strings.HasPrefix(path, "/market/trends"):
		return pubToolTrends
	case strings.HasPrefix(path, "/market/appraise"), strings.HasPrefix(path, "/appraisal"):
		return pubToolAppraisal
	case strings.HasPrefix(path, "/market/baskets"):
		return pubToolBaskets
	case strings.HasPrefix(path, "/market/lp"):
		return pubToolLP
	case strings.HasPrefix(path, "/market/scanner"):
		return pubToolScanner
	case strings.HasPrefix(path, "/market/tradefinder"):
		return pubToolTradefinder
	case strings.HasPrefix(path, "/market/ideas"):
		return pubToolIdeas
	case strings.HasPrefix(path, "/market/leaderboard"):
		return pubToolLeaderboard
	case strings.HasPrefix(path, "/market"):
		return pubToolMarket
	case strings.HasPrefix(path, "/contracts/search"), strings.HasPrefix(path, "/contracts/public"):
		return pubToolContracts
	case strings.HasPrefix(path, "/intel/scan"):
		return pubToolScan
	case strings.HasPrefix(path, "/intel/wars"):
		return pubToolWars
	case strings.HasPrefix(path, "/intel/incursions"):
		return pubToolIncursions
	case strings.HasPrefix(path, "/intel/fw"):
		return pubToolFW
	case strings.HasPrefix(path, "/intel/kills"), strings.HasPrefix(path, "/intel/kill/"),
		strings.HasPrefix(path, "/intel/sov"), strings.HasPrefix(path, "/intel/battle/s/"):
		return pubToolKillboard
	case strings.HasPrefix(path, "/map"):
		return pubToolMap
	case strings.HasPrefix(path, "/items"), strings.HasPrefix(path, "/ships"):
		return pubToolItems
	case strings.HasPrefix(path, "/fleets"):
		return pubToolFleets
	case strings.HasPrefix(path, "/search"):
		return pubToolSearch
	case strings.HasPrefix(path, "/pilot"), strings.HasPrefix(path, "/corporation"),
		strings.HasPrefix(path, "/alliance"), strings.HasPrefix(path, "/system"),
		strings.HasPrefix(path, "/region"), strings.HasPrefix(path, "/station"),
		strings.HasPrefix(path, "/structure"), strings.HasPrefix(path, "/labels"):
		return pubToolPlaces
	default:
		return ""
	}
}

// gatePublicTools enforces PUBLIC_TOOLS / PUBLIC_TOOLS_DISABLED for
// anonymous requests while leaving signed-in sessions untouched.
func (app *Application) gatePublicTools(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A demo session opened before the demo was closed ends
		// here, on its next request, instead of living on.
		if !app.demoOpen() && app.sessions.GetBool(r.Context(), sessionAuthenticated) && app.sessionIsDemo(r.Context()) {
			_ = app.sessions.Destroy(r.Context())
			if isPageRequest(r) {
				http.Redirect(w, r, "/?error=demooff", http.StatusSeeOther)
				return
			}
		}
		if !app.cfg.publicTools.Restricted() {
			next.ServeHTTP(w, r)
			return
		}
		if app.sessions.GetBool(r.Context(), sessionAuthenticated) {
			next.ServeHTTP(w, r)
			return
		}
		tool := publicToolForPath(r.URL.Path)
		if !app.cfg.publicTools.Disabled(tool) {
			next.ServeHTTP(w, r)
			return
		}
		if tool == pubToolDemo {
			http.Redirect(w, r, "/?error=demooff", http.StatusSeeOther)
			return
		}
		if isPageRequest(r) {
			app.rememberReturnTo(r)
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		http.Error(w, "Sign in required", http.StatusUnauthorized)
	})
}

// isPageRequest reports whether a request is a browser page load,
// which can follow a redirect, rather than a fetch or a form post.
func isPageRequest(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.Contains(r.Header.Get("Accept"), "text/html") ||
		(r.Method == http.MethodGet && r.Header.Get("Accept") == "")
}

// filterAnonNavLinks removes disabled public tools from anonymous
// navigation strips so visitors never see links to closed tools.
func filterAnonNavLinks(bySection map[string][]module.NavLink, policy publicToolsPolicy) map[string][]module.NavLink {
	if !policy.Restricted() {
		return bySection
	}
	out := make(map[string][]module.NavLink, len(bySection))
	for sec, links := range bySection {
		var kept []module.NavLink
		for _, l := range links {
			if tool := publicToolForPath(l.Href); policy.Disabled(tool) {
				continue
			}
			kept = append(kept, l)
		}
		if len(kept) > 0 {
			out[sec] = kept
		}
	}
	return out
}

// landingPublicTools drives visibility of individual tools, tool
// groups, the Tools menu/modal, and the Demo buttons on landing.html.
type landingPublicTools struct {
	Demo        bool
	Fittings    bool
	PublicFits  bool
	Planner     bool
	PI          bool
	Market      bool
	Trends      bool
	Appraisal   bool
	Baskets     bool
	LP          bool
	Contracts   bool
	Scanner     bool
	Tradefinder bool
	Ideas       bool
	Leaderboard bool
	Scan        bool
	Map         bool
	Wars        bool
	Incursions  bool
	FW          bool
	Killboard   bool
	Items       bool

	HasFittingGroup bool
	HasMarketGroup  bool
	HasTradingGroup bool
	HasIntelGroup   bool
	AnyTools        bool
}

func buildLandingPublicTools(p publicToolsPolicy) landingPublicTools {
	t := landingPublicTools{
		Demo:        p.Enabled(pubToolDemo),
		Fittings:    p.Enabled(pubToolFittings),
		PublicFits:  p.Enabled(pubToolPublicFits),
		Planner:     p.Enabled(pubToolPlanner),
		PI:          p.Enabled(pubToolPI),
		Market:      p.Enabled(pubToolMarket),
		Trends:      p.Enabled(pubToolTrends),
		Appraisal:   p.Enabled(pubToolAppraisal),
		Baskets:     p.Enabled(pubToolBaskets),
		LP:          p.Enabled(pubToolLP),
		Contracts:   p.Enabled(pubToolContracts),
		Scanner:     p.Enabled(pubToolScanner),
		Tradefinder: p.Enabled(pubToolTradefinder),
		Ideas:       p.Enabled(pubToolIdeas),
		Leaderboard: p.Enabled(pubToolLeaderboard),
		Scan:        p.Enabled(pubToolScan),
		Map:         p.Enabled(pubToolMap),
		Wars:        p.Enabled(pubToolWars),
		Incursions:  p.Enabled(pubToolIncursions),
		FW:          p.Enabled(pubToolFW),
		Killboard:   p.Enabled(pubToolKillboard),
		Items:       p.Enabled(pubToolItems),
	}
	t.HasFittingGroup = t.Fittings || t.PublicFits || t.Planner || t.PI
	t.HasMarketGroup = t.Market || t.Trends || t.Appraisal || t.Baskets || t.LP || t.Contracts
	t.HasTradingGroup = t.Scanner || t.Tradefinder || t.Ideas || t.Leaderboard
	t.HasIntelGroup = t.Scan || t.Map || t.Wars || t.Incursions || t.FW || t.Killboard || t.Items
	t.AnyTools = t.HasFittingGroup || t.HasMarketGroup || t.HasTradingGroup || t.HasIntelGroup
	return t
}
