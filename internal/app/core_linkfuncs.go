package app

import (
	"evesynapse/internal/app/module"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/itemsheet"
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"
)

// =====================================================================
// Name links, one policy, every page
//
// EveSynapse's names exist to be followed. Anywhere a resolved name
// appears it renders as a link to the page that describes it:
//
//   - Items link to the item details page (/items/type/<typeID>/).
//   - The signed-in user's own linked characters link to their
//     character sheet (/character/?character=<id>), everywhere,
//     including kill contexts.
//   - Everyone else links to the public pilot page
//     (/pilot/?character=<id>), in kill contexts too: the pilot
//     page serves any character, settling unknown ones from the
//     worker's queue, so no name ever leaves the site.
//   - Corporations link to the public corporation page
//     (/corporation/?corporation=<id>) and alliances to the public
//     alliance page (/alliance/?alliance=<id>), in every context,
//     kill pages included: only characters change destination in
//     kill contexts, organizations stay in-app.
//   - Solar systems link to the system page (/system/?system=<id>)
//     and NPC stations to the station page
//     (/station/?station=<id>), again in every context. Player
//     structures link to the structure page
//     (/structure/?structure=<id>) once the worker has resolved
//     their name or the app knows their context; while a structure
//     is still just "Structure #<id>", its name stays text.
//
// The helpers are template functions (registered in core_pages.go's
// render) taking the page's ViewerChars set, so templates phrase
// every link identically and the policy lives in exactly one place.
// All of them degrade to plain escaped text when the id is unknown
// (<= 0) or the name unresolved, an unresolvable name stays text
// instead of becoming a dead link.
// =====================================================================

// itemLink renders an item name as a link to its item details
// page. Plain text when either side of the resolution is missing.
func itemLink(typeID int64, name string) template.HTML {
	if typeID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/items/type/%d/">%s</a>`, typeID, html.EscapeString(name)))
}

// templateItemRef is the templates' itemRef: an item for the ui-item
// partial from a type id of any integer type (view models carry int32
// and int64 ids) and a name.
func templateItemRef(typeID any, name string) itemsheet.ItemRef {
	var id int64
	switch v := typeID.(type) {
	case int64:
		id = v
	case int32:
		id = int64(v)
	case int:
		id = int64(v)
	case uint32:
		id = int64(v)
	}
	return itemsheet.NewItemRef(id, name)
}

// publicItemLink is the link the crawler-safe templates use.
// It targets the same Item Database type page as itemLink,
// that page is public, so anonymous readers land on the one
// canonical item page rather than a public twin.
func publicItemLink(typeID int64, name string) template.HTML {
	if typeID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/items/type/%d/">%s</a>`, typeID, html.EscapeString(name)))
}

// itemSublink is itemLink carrying the sublink class: a link
// that sits in a card directly under a header that is itself
// a link (the ship line under a fit card's name) keeps the
// plain secondary tone instead of the title's lighter shade.
func itemSublink(typeID int64, name string) template.HTML {
	if typeID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a class="sublink" href="/items/type/%d/">%s</a>`, typeID, html.EscapeString(name)))
}

// publicItemSublink is itemSublink for the crawler-safe
// templates, the counterpart of publicItemLink.
func publicItemSublink(typeID int64, name string) template.HTML {
	if typeID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a class="sublink" href="/items/type/%d/">%s</a>`, typeID, html.EscapeString(name)))
}

// charLink renders a character name by the link policy above: own
// characters to their sheet, strangers to the public pilot page.
// viewer is the signed-in user's linked-character set (pageData's
// ViewerChars). Plain text when the id is unknown.
func charLink(viewer map[int64]bool, charID int64, name string) template.HTML {
	if charID <= 0 || name == "" || demoInventedPilot(charID) {
		return template.HTML(html.EscapeString(name))
	}
	if viewer[charID] {
		return template.HTML(fmt.Sprintf(`<a href="/character/?character=%d">%s</a>`, charID, html.EscapeString(name)))
	}
	return template.HTML(fmt.Sprintf(`<a href="/pilot/?character=%d">%s</a>`, charID, html.EscapeString(name)))
}

// killCharLink is charLink for kill contexts (killmail listings,
// kill pages). The destination is the same as anywhere else,
// the character's own sheet or the public pilot page, kept as
// its own helper so kill templates name the context they mean.
func killCharLink(viewer map[int64]bool, charID int64, name string) template.HTML {
	return charLink(viewer, charID, name)
}

// killPageLink renders the "View kill" link for one killmail,
// to the site's own kill page. An unknown id degrades to empty.
func killPageLink(killmailID int64) template.HTML {
	if killmailID <= 0 {
		return ""
	}
	return template.HTML(fmt.Sprintf(`<a href="/intel/kill/%d/">View kill</a>`, killmailID))
}

// corpLink renders a corporation name as a link to the public
// corporation page. Plain text when either side is missing.
func corpLink(corpID int64, name string) template.HTML {
	if corpID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/corporation/?corporation=%d">%s</a>`, corpID, html.EscapeString(name)))
}

// allianceLink renders an alliance name as a link to the public
// alliance page. Plain text when either side is missing.
func allianceLink(allianceID int64, name string) template.HTML {
	if allianceID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/alliance/?alliance=%d">%s</a>`, allianceID, html.EscapeString(name)))
}

// systemLink renders a solar-system name as a link to the system
// page. Plain text when either side is missing.
func systemLink(systemID int64, name string) template.HTML {
	if systemID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/system/?system=%d">%s</a>`, systemID, html.EscapeString(name)))
}

// regionLink renders a region name as a link to the region page.
// Plain text when either side is missing.
func regionLink(regionID int64, name string) template.HTML {
	if regionID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/region/?region=%d">%s</a>`, regionID, html.EscapeString(name)))
}

// secRound is a security status as EVE shows it: one decimal, with
// anything above 0.0 and under 0.05 shown as 0.1 (it is still
// high enough to count as low-sec, not null). tier is the color
// step, 0 (null) to 10 (1.0).
func secRound(sec float64) (text string, tier int) {
	r := math.Round(sec*10) / 10
	if sec > 0 && sec < 0.05 {
		r = 0.1
	}
	if r <= 0 {
		return fmt.Sprintf("%.1f", r), 0
	}
	return fmt.Sprintf("%.1f", r), int(math.Round(r * 10))
}

// mapSecTiers is the security color steps, 1.0 down to null: the
// map's legend, whose swatches the canvas reads its colors from.
func mapSecTiers() []int { return []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0} }

// pctWidthClass maps a 0..1 fraction to the shared pw-N width
// class (the .pw-0 to .pw-100 utilities in style.css). Bar fills
// use it because the CSP allows no inline styles: any bar on any
// page sizes its fill this way.
func pctWidthClass(frac float64) string {
	n := int(math.Round(frac * 100))
	if n < 0 {
		n = 0
	}
	if n > 100 {
		n = 100
	}
	return fmt.Sprintf("pw-%d", n)
}

// secStatus renders a security status in its in-game color.
func secStatus(sec float64) template.HTML {
	text, tier := secRound(sec)
	return template.HTML(fmt.Sprintf(`<span class="sec sec-%d">%s</span>`, tier, text))
}

// signClass is "neg" for a formatted amount below zero, "pos" for one
// above, "" for zero or blank: red and green in the money columns.
func signClass(amount string) string {
	a := strings.TrimSpace(amount)
	switch {
	case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "−"):
		return "neg"
	case strings.Trim(a, "0.,+ ") == "":
		return ""
	}
	return "pos"
}

// stationLink renders an NPC station name as a link to the
// station page. Plain text when either side is missing.
func stationLink(stationID int64, name string) template.HTML {
	if stationID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/station/?station=%d">%s</a>`, stationID, html.EscapeString(name)))
}

// structureLink renders a player structure's resolved name as a
// link to the structure page. Plain text when either side is
// missing, callers pass the id only once resolution has landed,
// so an unresolved "Structure #<id>" stays text.
func structureLink(structureID int64, name string) template.HTML {
	if structureID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/structure/?structure=%d">%s</a>`, structureID, html.EscapeString(name)))
}

// placeRef is one rendered location: its display title (resolved
// with the usual fallbacks) plus the page it links to when the
// location is a kind the link policy covers, StationID for an
// NPC station, SystemID for a solar system, StructureID for a
// player structure whose name or context the app holds, all 0
// for containers and unresolved ids, which stay text.
type placeRef = module.PlaceRef

// placeLink renders a placeRef by the policy: station wins, then
// structure, then system, otherwise the plain title.
func placeLink(ref placeRef) template.HTML {
	if ref.StationID > 0 {
		return stationLink(ref.StationID, ref.Name)
	}
	if ref.StructureID > 0 {
		return structureLink(ref.StructureID, ref.Name)
	}
	if ref.SystemID > 0 {
		return systemLink(ref.SystemID, ref.Name)
	}
	return template.HTML(html.EscapeString(ref.Name))
}

// skillLevel renders the in-game 5-box skill level indicator:
// five small squares, filled for trained levels (gold when the
// skill is fully trained to V), blue-pulsing for the level
// currently training, darker blue for queued levels, dark for
// untrained. trained is 0-5, next is the training/queued level
// (0 when none), state is "training", "queued", or "".
func skillLevel(trained, next int, state string) template.HTML {
	if trained < 0 {
		trained = 0
	}
	if trained > 5 {
		trained = 5
	}
	label := fmt.Sprintf("Level %d of 5", trained)
	switch state {
	case "training":
		if next >= 1 && next <= 5 {
			label += fmt.Sprintf(", training level %d", next)
		}
	case "queued":
		if next >= 1 && next <= 5 {
			label += fmt.Sprintf(", level %d queued", next)
		}
	}
	var b strings.Builder
	b.WriteString(`<span class="lvl" role="img" aria-label="`)
	b.WriteString(html.EscapeString(label))
	b.WriteString(`">`)
	for i := 1; i <= 5; i++ {
		cls := ""
		switch {
		case state == "training" && i == next:
			cls = ` class="training"`
		case state == "queued" && i > trained && i <= next:
			cls = ` class="queued"`
		case i <= trained:
			if trained >= 5 {
				cls = ` class="on max"`
			} else {
				cls = ` class="on"`
			}
		}
		b.WriteString("<i")
		b.WriteString(cls)
		b.WriteString("></i>")
	}
	b.WriteString(`</span>`)
	return template.HTML(b.String())
}

// linkFuncMap is the template function set carrying the link
// policy; core_pages.go registers it for every render.
func linkFuncMap() template.FuncMap {
	return template.FuncMap{
		// moduleOn: whether an optional module is compiled into this
		// build, for the core links that lead to its pages.
		"moduleOn":          moduleCompiledIn,
		"assetsBase":        assetsBase,
		"fullWallpapers":    fullWallpapers,
		"itemLink":          itemLink,
		"publicItemLink":    publicItemLink,
		"itemSublink":       itemSublink,
		"publicItemSublink": publicItemSublink,
		"charLink":          charLink,
		"killCharLink":      killCharLink,
		"killPageLink":      killPageLink,
		"corpLink":          corpLink,
		"allianceLink":      allianceLink,
		"systemLink":        systemLink,
		"regionLink":        regionLink,
		"secStatus":         secStatus,
		"mapSecTiers":       mapSecTiers,
		"stationLink":       stationLink,
		"structureLink":     structureLink,
		"placeLink":         placeLink,
		"skillLevel":        skillLevel,
		// Not a link: a type's 3D render on the image server.
		"typeRender": eveimg.TypeRender,
		"typeIcon":   eveimg.TypeIcon,
		// An item for the ui-item partial (item_components.html), with
		// chainable options: (itemRef .TypeID .Name).Sized "sm".ItemPage
		"itemRef": templateItemRef,
		// Not a link: a character's portrait on the image server (a
		// demo character wears its stand-in's, demo_portraits.go).
		"portrait": portraitOfAny,
		// Not links: a formatted ISK amount in the house money
		// format (see core_iskfig.go).
		"iskFig":  iskFig,
		"iskHero": iskHero,
		// Not a link: a listed price wrapped in its hover card
		// (sparkline.go) when it has one, the bare figure otherwise.
		"sparkFig":         sparkFig,
		"sparkFigFallback": sparkFigFallback,
		// Not a link: the classes that size or place an element
		// without script (ui_geometry.go, geo.css).
		"geo": geoClass,
		// Not a link: an amount's sign as a class, "neg" or "pos".
		"signClass": signClass,
		// Not a link: how a stored time is written out (core_timestamps.go).
		"rfc3339": rfc3339,
		// Not a link: a whole number with thousands separators (the
		// battle report's cards).
		"battleNum": battleNum,
		// Not a link: the colour class of a part in a fleet (DPS,
		// Logistics...), shared by fleets and doctrines.
		"roleClass": fleetRoleClass,
		// Not a link: a fleet report's party table with its column
		// headings, for the one row template both tables share.
		"fleetTableHead": func(t fleetPartyTable, a, b, c string) fleetTableWithHead {
			return fleetTableWithHead{Table: t, A: a, B: b, C: c}
		},
	}
}
