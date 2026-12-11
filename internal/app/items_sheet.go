package app

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/fitview"
	"evesynapse/internal/holo"
	"evesynapse/internal/htmlsanitize"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// itemSheetView is a type's stats as the item page shows them, built
// from its stored item sheet.
type itemSheetView struct {
	IsShip       bool
	IsStructure  bool
	Slots        []itemsheet.SlotTile
	Bonuses      []itemsheet.BonusBlock
	Resists      []itemsheet.ResistRow
	Sections     []itemSheetSection
	FitsTo       []itemFitsGroup
	Skills       []itemSkillLine
	SkillPilot   string // the signed-in pilot the marks are for; "" when none
	WorkbenchURL string
	Variations   *itemVariationsView
	// ShipPic is a hull's picture for the first slot tile: set only for
	// the info drawer (handleItemSheetJSON), since the item page shows
	// the ship in its own head.
	ShipPic *itemShipPic
}

// itemShipPic is a hull's render and, where the hull has one, its line
// drawing; the page shows the drawing when its viewer turned the 3D
// ship off (itemsheet.css).
type itemShipPic struct {
	Render string
	Still  *holo.View
}

// ResistsView is the sheet's defense layers in the full layout, for
// the shared ui-resists partial.
func (v *itemSheetView) ResistsView() itemsheet.ResistsView {
	return itemsheet.ResistsView{Rows: v.Resists, Full: true}
}

// DirectSkills returns the item's own (depth 0) required skills.
func (v *itemSheetView) DirectSkills() []itemSkillLine {
	var out []itemSkillLine
	for _, s := range v.Skills {
		if s.Depth == 0 {
			out = append(out, s)
		}
	}
	return out
}

// HasDeepSkills reports whether the prerequisite tree is large enough
// to collapse under a disclosure toggle behind the direct skills.
func (v *itemSheetView) HasDeepSkills() bool {
	direct := 0
	for _, s := range v.Skills {
		if s.Depth == 0 {
			direct++
		}
	}
	return len(v.Skills) > direct && len(v.Skills) > 6
}

// itemFitsGroup is one line of "Fits to": the slot it takes, the
// charges or launchers it is used with, or the hulls it is limited to.
type itemFitsGroup struct {
	Label string
	Tags  []itemFitsTag
}

type itemFitsTag struct {
	Label string
	Link  string
}

// itemSkillLine is one required skill with the signed-in pilot's
// mark: Mark is "ok" when trained to the level, "short" when not,
// "" when no pilot's skills are known.
type itemSkillLine struct {
	SkillID int64
	Name    string
	Level   int64
	Depth   int
	Mark    string
	Trained int
}

// itemVariationsView is the compare table of a module's variation
// family, with our own price on each row.
type itemVariationsView struct {
	Columns []string
	Rows    []itemVariationRow
}

type itemVariationRow struct {
	TypeID    int64
	Name      string
	Tier      string
	Values    []itemVariationCell
	Price     string // "" when no tier can price it
	PriceNote string // the tier's provenance and age when not a fresh hub price
	Current   bool
}

// itemVariationCell is one figure of a member, marked against the
// type the table is for: "better" or "worse" by the attribute's own
// direction, "" when equal or either has none.
type itemVariationCell struct {
	Text string
	Cmp  string
}

// variationCmp marks a member's figure against the current type's.
// The dump flags most reductions written as negative percentages
// (CPU need, agility, rate of fire, explosion radius) high-is-good
// although a larger reduction is the better one, so a negative pair
// under that flag compares by size. A booster's side-effect penalty
// is the exception: a larger penalty is the worse one. A booster's
// chance of a side effect is flagged high-is-good too; a higher
// chance is the worse one.
func variationCmp(name string, v, cur float64, highIsGood bool) string {
	if math.IsNaN(v) || math.IsNaN(cur) || v == cur {
		return ""
	}
	if strings.HasPrefix(name, "boosterEffectChance") {
		highIsGood = false
	}
	if highIsGood && v < 0 && cur < 0 && !(strings.HasPrefix(name, "booster") && strings.Contains(name, "Penalty")) {
		highIsGood = false
	}
	if (v > cur) == highIsGood {
		return "better"
	}
	return "worse"
}

// Ship attributes the sheet view moves out of the attribute list: the
// slot strip and the resist grid show them instead.
var (
	shipSlotAttrs = []struct {
		id    int64
		label string
		unit  string
		bay   bool // shown only when the hull has one
	}{
		{14, "High slots", "", false}, {13, "Mid slots", "", false}, {12, "Low slots", "", false},
		{1154, "Rig slots", "", false}, {102, "Turrets", "", false}, {101, "Launchers", "", false},
		{283, "Drone bay", " m3", false}, {1271, "Bandwidth", " Mbit/s", false},
		// Carriers' fighters and every specialty bay and hold a hull can have.
		{2216, "Fighter tubes", "", true}, {0, "Fighter squadrons", "", true},
		{2055, "Fighter hangar", " m3", true}, {912, "Fleet hangar", " m3", true},
		{908, "Maintenance bay", " m3", true}, {3020, "Frigate escape bay", " m3", true},
		{1549, "Fuel bay", " m3", true}, {1556, "Mining hold", " m3", true}, {3136, "Ice hold", " m3", true},
		{1557, "Gas hold", " m3", true}, {1558, "Mineral hold", " m3", true}, {3227, "Asteroid hold", " m3", true},
		{1559, "Salvage hold", " m3", true}, {1573, "Ammo hold", " m3", true},
		{1653, "Planetary commodities hold", " m3", true}, {1646, "Command center hold", " m3", true},
		{5646, "Colony resources hold", " m3", true}, {1560, "Ship hold", " m3", true},
		{1561, "Small ship hold", " m3", true}, {1562, "Medium ship hold", " m3", true},
		{1563, "Large ship hold", " m3", true}, {1564, "Industrial ship hold", " m3", true},
		{5325, "Mobile depot hold", " m3", true}, {2675, "Subsystem hold", " m3", true},
		{2657, "Booster hold", " m3", true}, {2467, "Corpse hold", " m3", true},
		{1804, "Quafe hold", " m3", true}, {5944, "Expedition hold", " m3", true},
	}
	// fighterSquadAttrs are a carrier's squadron limits by size, shown
	// together in the ship sheet's one Fighter squadrons tile (the
	// id 0 entry above), as "4 Heavy / 3 Light".
	fighterSquadAttrs = []struct {
		id   int64
		size string
	}{{2219, "Heavy"}, {2217, "Light"}, {2218, "Support"}}
	structureSlotAttrs = []struct {
		id    int64
		label string
	}{
		{14, "High slots"}, {13, "Mid slots"}, {12, "Low slots"}, {1154, "Rig slots"},
		{2056, "Service slots"}, {101, "Launchers"}, {2216, "Fighter tubes"}, {2055, "Fighter hangar"},
	}
	resistLayers = []struct {
		layer string
		hp    int64
		ids   [4]int64 // em, thermal, kinetic, explosive resonance
	}{
		{"Shield", 263, [4]int64{271, 274, 273, 272}},
		{"Armor", 265, [4]int64{267, 270, 269, 268}},
		{"Hull", 9, [4]int64{113, 110, 109, 111}},
	}
)

// Slot effects, from the dump's dgmEffects: which rack a module takes.
var slotEffects = map[int64]string{
	11: "Low slot", 12: "High slot", 13: "Mid slot",
	2663: "Rig slot", 3772: "Subsystem slot", 6306: "Service slot",
}

// buildItemSheetView is a type's sheet as the item page shows it: the
// static sheet, the acting pilot's skill marks, and for a module its
// variation table with prices (ships and structures are not compared).
func (app *Application) buildItemSheetView(ctx context.Context, typeID int64) *itemSheetView {
	_, v := app.itemSheetCore(ctx, typeID)
	if v == nil {
		return nil
	}
	app.markSheetSkills(ctx, v)
	if !v.IsShip && !v.IsStructure {
		v.Variations = app.itemVariations(ctx, typeID)
	}
	return v
}

// itemSheetCore builds the part of a type's sheet that comes from the
// static data alone: the same for every reader until the next SDE
// import. Skill marks and prices are the item page's additions
// (buildItemSheetView).
func (app *Application) itemSheetCore(ctx context.Context, typeID int64) (*itemsheet.Sheet, *itemSheetView) {
	sh, err := itemsheet.Load(ctx, app.queries, typeID)
	if err != nil {
		if !errors.Is(err, itemsheet.ErrNotFound) {
			logging.Errorf("items: sheet %d: %v", typeID, err)
		}
		return nil, nil
	}
	return sh, app.itemSheetViewFromSheet(ctx, typeID, sh)
}

func (app *Application) itemSheetViewFromSheet(ctx context.Context, typeID int64, sh *itemsheet.Sheet) *itemSheetView {
	if sh == nil {
		return nil
	}
	v := &itemSheetView{
		IsShip:      sh.CategoryID == itemsheet.CategoryShip,
		IsStructure: sh.CategoryID == itemsheet.CategoryStructure,
		Bonuses:     sh.Bonuses,
	}
	moved := map[int64]bool{}

	if v.IsShip {
		v.WorkbenchURL = "/fittings/?ship=" + strconv.FormatInt(typeID, 10)
		for _, s := range shipSlotAttrs {
			if s.id == 0 {
				var parts []string
				for _, q := range fighterSquadAttrs {
					moved[q.id] = true
					if n, ok := sh.Value(q.id); ok && n > 0 {
						parts = append(parts, itemsheet.Number(n)+" "+q.size)
					}
				}
				if len(parts) > 0 {
					v.Slots = append(v.Slots, itemsheet.SlotTile{Label: s.label, Value: strings.Join(parts, " / ")})
				}
				continue
			}
			val, ok := sh.Value(s.id)
			if !ok {
				continue
			}
			moved[s.id] = true
			if s.bay && val <= 0 {
				continue
			}
			v.Slots = append(v.Slots, itemsheet.SlotTile{Label: s.label, Value: itemsheet.Number(val) + s.unit})
		}
	}
	if v.IsStructure {
		// Structures carry rigSlots (1137, unpublished) and upgradeSlotsLeft
		// (1154, published); mark 1137 moved as well so rig slots never repeat.
		moved[1137] = true
		for _, s := range structureSlotAttrs {
			val, ok := sh.Value(s.id)
			if !ok {
				continue
			}
			moved[s.id] = true
			if val <= 0 {
				continue
			}
			text := itemsheet.Number(val)
			if s.id == 2055 {
				text += " m3"
			}
			v.Slots = append(v.Slots, itemsheet.SlotTile{Label: s.label, Value: text})
		}
	}
	if sh.CategoryID == itemsheet.CategorySkill {
		// Skill pages show primary/secondary attributes and rank in the
		// Training panel; drop raw dogma attribute IDs from Attributes.
		moved[180] = true
		moved[181] = true
		moved[275] = true
	}
	if v.IsShip || v.IsStructure {
		for _, l := range resistLayers {
			row := itemsheet.ResistRow{Layer: l.layer}
			if hp, ok := sh.Value(l.hp); ok {
				row.HP = itemsheet.Number(hp) + " HP"
				moved[l.hp] = true
			}
			for i, id := range l.ids {
				res, ok := sh.Value(id)
				if !ok {
					res = 1 // no resistance
				}
				moved[id] = true
				pct := math.Max(0, math.Min(100, (1-res)*100))
				row.Cells = append(row.Cells, itemsheet.ResistCell{Kind: itemsheet.ResistKinds[i], Pct: pct, Text: itemsheet.Number(math.Round(pct*10)/10) + "%"})
			}
			v.Resists = append(v.Resists, row)
		}
	}

	// Fits to: the rack, then what it is used with, then the hulls
	// it is limited to.
	if eff, err := app.queries.ListSDETypeEffects(ctx, typeID); err == nil {
		for _, e := range eff {
			if slot, ok := slotEffects[e.EffectID]; ok {
				v.FitsTo = append(v.FitsTo, itemFitsGroup{Label: "Slot", Tags: []itemFitsTag{{Label: slot}}})
				break
			}
		}
	}
	var uses, hulls []itemFitsTag
	for _, sec := range sh.Sections {
		for _, r := range sec.Rows {
			switch {
			case strings.HasPrefix(r.Name, "chargeGroup"), strings.HasPrefix(r.Name, "launcherGroup"):
				uses = append(uses, itemFitsTag{Label: r.Value, Link: r.Link})
				moved[r.AttributeID] = true
			case strings.HasPrefix(r.Name, "canFitShip"):
				hulls = append(hulls, itemFitsTag{Label: r.Value, Link: r.Link})
				moved[r.AttributeID] = true
			}
		}
	}
	if len(uses) > 0 {
		v.FitsTo = append(v.FitsTo, itemFitsGroup{Label: "Used with", Tags: uses})
	}
	if len(hulls) > 0 {
		v.FitsTo = append(v.FitsTo, itemFitsGroup{Label: "Only fits on", Tags: hulls})
	}

	for _, sec := range sh.Sections {
		kept := itemSheetSection{Title: sec.Title}
		for _, r := range sec.Rows {
			if !moved[r.AttributeID] {
				kept.Rows = append(kept.Rows, itemSheetRow{Row: r, Kind: itemsheet.RowKind(sec.Title, r)})
			}
		}
		if len(kept.Rows) > 0 {
			v.Sections = append(v.Sections, kept)
		}
	}

	for _, l := range sh.Skills {
		v.Skills = append(v.Skills, itemSkillLine{SkillID: l.SkillID, Name: l.Name, Level: l.Level, Depth: l.Depth})
	}
	return v
}

// markSheetSkills marks each required skill, for a signed-in account,
// against the acting pilot's stored skills.
func (app *Application) markSheetSkills(ctx context.Context, v *itemSheetView) {
	chars := app.sessionCharacters(ctx)
	if len(chars) == 0 {
		return
	}
	pilot := app.actingCharacterID(ctx, chars)
	var skills esi.Skills
	if pilot == 0 || !app.loadCorpSnapshot(ctx, pilot, esi.SnapSkills, &skills) {
		return
	}
	levels := fitview.ActiveSkillLevels(skills)
	for _, ch := range chars {
		if ch.CharacterID == pilot {
			v.SkillPilot = ch.Name
		}
	}
	for i := range v.Skills {
		l := &v.Skills[i]
		l.Trained = levels[l.SkillID]
		l.Mark = "short"
		if int64(l.Trained) >= l.Level {
			l.Mark = "ok"
		}
	}
}

// itemVariations reads the stored compare table of the type's
// variation family and prices each member in the house order (own
// swept orders, own estimates, the labeled outside fallback, else no
// price). Nil when the type has no family.
func (app *Application) itemVariations(ctx context.Context, typeID int64) *itemVariationsView {
	rows, err := app.queries.ListItemVariationRows(ctx, typeID)
	if err != nil {
		logging.Errorf("items: variations %d: %v", typeID, err)
		return nil
	}
	if len(rows) < 2 {
		return nil
	}
	cols, err := app.queries.ListItemVariationColumns(ctx, typeID)
	if err != nil {
		logging.Errorf("items: variation columns %d: %v", typeID, err)
		return nil
	}
	view := &itemVariationsView{}
	for _, c := range cols {
		view.Columns = append(view.Columns, c.DisplayName)
	}
	lines := make([]module.AppraisalLine, 0, len(rows))
	for _, r := range rows {
		lines = append(lines, module.AppraisalLine{TypeID: r.TypeID, Quantity: 1})
	}
	prices := map[int64]module.AppraisedLine{}
	if res, err := app.AppraiseLines(ctx, lines); err == nil {
		for _, l := range res.Lines {
			prices[l.TypeID] = l
		}
	} else {
		logging.Errorf("items: variation prices %d: %v", typeID, err)
	}
	now := time.Now()
	cur := make([]float64, len(cols))
	for i := range cur {
		cur[i] = math.NaN()
	}
	for _, r := range rows {
		if r.TypeID == typeID {
			copy(cur, r.Vals)
		}
	}
	for _, r := range rows {
		row := itemVariationRow{TypeID: r.TypeID, Name: r.Name, Tier: r.MetaGroupName, Current: r.TypeID == typeID}
		for i, c := range cols {
			if i >= len(r.Vals) || math.IsNaN(r.Vals[i]) {
				row.Values = append(row.Values, itemVariationCell{})
				continue
			}
			cell := itemVariationCell{Text: itemsheet.FormatValue(c.UnitID, c.UnitName, r.Vals[i])}
			if !row.Current {
				cell.Cmp = variationCmp(c.Name, r.Vals[i], cur[i], c.HighIsGood != 0)
			}
			row.Values = append(row.Values, cell)
		}
		if p, ok := prices[r.TypeID]; ok && p.Priced {
			row.Price = esi.FormatISK(p.UnitPrice)
			row.PriceNote = variationPriceNote(p, now)
		}
		view.Rows = append(view.Rows, row)
	}
	return view
}

// variationPriceNote names where a price came from when it is not a
// fresh hub price, with its age.
func variationPriceNote(p module.AppraisedLine, now time.Time) string {
	age := ""
	if !p.AsOf.IsZero() {
		age = humanize.Duration(now.Sub(p.AsOf)) + " old"
	}
	switch p.Tier {
	case module.AppraisalTierRetiredTypical, module.AppraisalTierWorth, module.AppraisalTierFillBuy, module.AppraisalTierFillSell:
		if now.Sub(p.AsOf) >= fallbackOwnFresh {
			return "Forge price, " + age
		}
		return ""
	case module.AppraisalTierEstimate:
		if age != "" {
			return "Estimate, " + age
		}
		return "Estimate"
	case module.AppraisalTierBuildCost:
		return "Build cost"
	case module.AppraisalTierFallback:
		return "Fuzzwork, " + age
	}
	return ""
}

// itemSheetTopRows caps the sheet rows a tooltip shows.
const itemSheetTopRows = 6

// itemSheetJSON is a type's static sheet for the fitting workbench:
// the rows a tooltip shows and the full sheet the info drawer shows,
// rendered by the item page's own partial.
type itemSheetJSON struct {
	ID    int64             `json:"id"`
	Name  string            `json:"name"`
	Group string            `json:"group,omitempty"`
	URL   string            `json:"url"`
	Top   []itemSheetTopRow `json:"top"`
	HTML  template.HTML     `json:"html"`
	// Compare is set when the type has variations, levels or
	// strengths to compare (/items/compare/{id}.json).
	Compare bool `json:"compare,omitempty"`
}

type itemSheetTopRow struct {
	Label     string   `json:"k"`
	Value     string   `json:"v"`
	Section   string   `json:"s,omitempty"` // the sheet section, for the row's glyph and colour
	Layer     string   `json:"l,omitempty"` // a folded resist line: structure, armor, shield or bonus
	Res       []string `json:"r,omitempty"` // its EM, thermal, kinetic, explosive figures
	BaseRes   []string `json:"-"`           // base resist figures when an overlay changed any cell
	BaseValue string   `json:"-"`           // base formatted value when an overlay changed this row
	Delta     string   `json:"-"`           // percentage change against BaseValue
	Changed   bool     `json:"-"`
	Good      bool     `json:"-"`
}

// handleItemSheetJSON serves GET /items/sheet/{typeID}.json. The
// sheet comes from the static data only, so it is the same for every
// reader until the next SDE import or release: the ETag names both,
// and browsers keep it a day.
// itemSheetAbout is the info drawer's last panel: a type's physical
// facts and its description, so a type with no stats still says
// what it is.
type itemSheetAbout struct {
	Facts       []itemsheet.AttrRow
	Description template.HTML
}

func (app *Application) handleItemSheetJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	typeID, err := strconv.ParseInt(strings.TrimSuffix(chi.URLParam(r, "file"), ".json"), 10, 64)
	if err != nil || typeID <= 0 || !strings.HasSuffix(chi.URLParam(r, "file"), ".json") {
		http.NotFound(w, r)
		return
	}
	stamp, _ := app.sdeMeta(ctx, "imported_at")
	etag := `"` + strings.NewReplacer(":", "", "-", "").Replace(stamp) + "-" + sdeImportVersion + "-" + appVersion + `"`
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	sh, v := app.itemSheetCore(ctx, typeID)
	if v == nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Del("ETag")
		http.NotFound(w, r)
		return
	}
	if v.IsShip {
		v.ShipPic = &itemShipPic{Render: eveimg.TypeRender(typeID, 256), Still: holo.For(typeID, nil)}
	}
	out := itemSheetJSON{ID: sh.TypeID, Name: sh.Name, Group: sh.GroupName, URL: "/items/type/" + strconv.FormatInt(sh.TypeID, 10) + "/", Top: sheetTopRows(v)}
	html, err := app.Fragment("itemsheet.html", "item-sheet", v)
	if err != nil {
		logging.Errorf("items: sheet json %d: %v", typeID, err)
		http.Error(w, "That item's details couldn't be read.", http.StatusInternalServerError)
		return
	}
	about := itemSheetAbout{Description: htmlsanitize.Sanitize(app.sdeTypeDescription(ctx, typeID))}
	if ph, err := app.queries.ListSDETypePhysicsByIDs(ctx, []int64{typeID}); err == nil && len(ph) > 0 {
		for _, f := range itemPhysFacts(ph[0], sh.CategoryID, v.IsShip) {
			about.Facts = append(about.Facts, itemsheet.AttrRow{Label: f.Label, Value: f.Value})
		}
	}
	if len(about.Facts) > 0 || about.Description != "" {
		more, err := app.Fragment("itemsheet.html", "item-sheet-about", about)
		if err != nil {
			logging.Errorf("items: sheet json %d about: %v", typeID, err)
		}
		html += more
	}
	out.HTML = html
	if !v.IsShip {
		// Hulls are not compared, as on the item page.
		if has, err := app.queries.HasItemVariations(ctx, typeID); err == nil {
			out.Compare = has
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(out)
}

// itemCompareJSON is a type's compare table for the info drawer's
// Compare tab: its variations, implant levels or booster strengths
// with our own prices, rendered by the item page's own partial.
type itemCompareJSON struct {
	ID   int64         `json:"id"`
	Rows int           `json:"rows"`
	HTML template.HTML `json:"html"`
}

// handleItemCompareJSON serves GET /items/compare/{typeID}.json.
// Prices move with every market sweep, so browsers keep it five
// minutes; a type with nothing to compare is a 404.
func (app *Application) handleItemCompareJSON(w http.ResponseWriter, r *http.Request) {
	file := chi.URLParam(r, "file")
	typeID, err := strconv.ParseInt(strings.TrimSuffix(file, ".json"), 10, 64)
	if err != nil || typeID <= 0 || !strings.HasSuffix(file, ".json") {
		http.NotFound(w, r)
		return
	}
	v := app.itemVariations(r.Context(), typeID)
	if v == nil {
		http.NotFound(w, r)
		return
	}
	html, err := app.Fragment("itemsheet.html", "item-compare", v)
	if err != nil {
		logging.Errorf("items: compare json %d: %v", typeID, err)
		http.Error(w, "That item's comparison couldn't be read.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(itemCompareJSON{ID: typeID, Rows: len(v.Rows), HTML: html})
}

// itemSheetSection is one attribute section of the sheet, each row
// with the kind it is drawn as.
type itemSheetSection struct {
	Title string
	Rows  []itemSheetRow
}

// itemSheetRow is one attribute row and its kind: the glyph and
// colour (fg-*, k-*) it wears in the sheet, its tooltip rows and the
// inspectors (itemsheet.RowKind).
type itemSheetRow struct {
	itemsheet.Row
	Kind string
}

// Attr is the row as the shared ui-attr-row partial draws it.
func (r itemSheetRow) Attr() itemsheet.AttrRow {
	return itemsheet.AttrRow{Label: r.Label, Value: r.Value, Link: r.Link, BaseValue: r.BaseValue, Delta: r.Delta,
		Changed: r.Changed, Good: r.Good, Kind: r.Kind}
}

// sheetTopRows is the start of a type's sheet as a tooltip shows it:
// the first rows after the Fitting section (the tooltip states CPU
// and powergrid already), without a module's own hitpoints, its tech
// and meta level (the tier says those) or its skill rows (the drawer
// lists them), and with a layer's four
// "<Layer> <Kind> Damage Resistance" rows folded into one line in EM,
// thermal, kinetic, explosive order. Zero figures are left out.
func sheetTopRows(v *itemSheetView) []itemSheetTopRow {
	top := []itemSheetTopRow{}
	folded := map[string]*[4]string{}
	foldedBase := map[string]*[4]string{}
	at := map[string]int{}
	for _, sec := range v.Sections {
		if sec.Title == "Fitting" {
			continue
		}
		for _, row := range sec.Rows {
			if (row.Name == "hp" && !v.IsShip) || row.Name == "techLevel" || row.Name == "metaLevelOld" || strings.HasPrefix(row.Name, "requiredSkill") {
				continue
			}
			if zeroFigure(row.Value) && !row.Changed {
				continue
			}
			if m := resistLabel.FindStringSubmatch(row.Label); m != nil {
				layer, key := m[1]+" resists", strings.ToLower(m[1])
				if m[1] == "" {
					layer, key = "Resist bonus", "bonus"
				}
				if folded[layer] == nil {
					if len(top) >= itemSheetTopRows && !row.Changed {
						continue
					}
					folded[layer] = &[4]string{"0", "0", "0", "0"}
					at[layer] = len(top)
					top = append(top, itemSheetTopRow{Label: layer, Layer: key})
				}
				fig := strings.TrimSuffix(row.Value, "%")
				if m[1] == "" {
					// A lower damage multiplier is a resistance gain.
					fig = "+" + strings.TrimPrefix(fig, "-")
				}
				idx := resistKindOrder[m[2]]
				folded[layer][idx] = fig
				if row.Changed && row.BaseValue != "" {
					if foldedBase[layer] == nil {
						foldedBase[layer] = &[4]string{}
					}
					bfig := strings.TrimSuffix(row.BaseValue, "%")
					if m[1] == "" {
						bfig = "+" + strings.TrimPrefix(bfig, "-")
					}
					foldedBase[layer][idx] = bfig
				}
				continue
			}
			if len(top) < itemSheetTopRows || row.Changed {
				top = append(top, itemSheetTopRow{
					Label:     row.Label,
					Value:     row.Value,
					Section:   row.Kind,
					BaseValue: row.BaseValue,
					Delta:     row.Delta,
					Changed:   row.Changed,
					Good:      row.Good,
				})
			}
		}
	}
	for layer, vals := range folded {
		top[at[layer]].Value = strings.Join(vals[:], " / ") + "%"
		top[at[layer]].Res = vals[:]
		if bvals := foldedBase[layer]; bvals != nil {
			top[at[layer]].BaseRes = bvals[:]
		}
	}
	return top
}

var (
	resistLabel     = regexp.MustCompile(`^(?:(Structure|Armor|Shield) )?(EM|Thermal|Kinetic|Explosive) Damage Resistance(?: Bonus)?$`)
	resistKindOrder = map[string]int{"EM": 0, "Thermal": 1, "Kinetic": 2, "Explosive": 3}
)

// buildItemBasicStats builds a compact stat summary from a type's stored
// item sheet (1 primary-key read from sde_item_sheets), reusing itemSheetCore
// and sheetTopRows so inspectors stay consistent with Item Details and the
// fitting tool.
func (app *Application) buildItemBasicStats(ctx context.Context, typeID int64) *itemsheet.ItemStatsView {
	return app.buildItemBasicStatsWithValues(ctx, typeID, nil)
}

// buildItemBasicStatsWithValues builds compact inspector stats for typeID,
// applying per-item rolled attribute values through itemsheet.Sheet.WithValues
// when overlay is non-empty.
func (app *Application) buildItemBasicStatsWithValues(ctx context.Context, typeID int64, overlay map[int64]float64) *itemsheet.ItemStatsView {
	return app.buildItemBasicStatsFromSheet(ctx, typeID, app.loadItemSheet(ctx, typeID), overlay)
}

// loadItemSheet loads typeID's sheet, nil when the type has none.
func (app *Application) loadItemSheet(ctx context.Context, typeID int64) *itemsheet.Sheet {
	if typeID <= 0 {
		return nil
	}
	sh, err := itemsheet.Load(ctx, app.queries, typeID)
	if err != nil {
		if !errors.Is(err, itemsheet.ErrNotFound) {
			logging.Errorf("items: sheet %d: %v", typeID, err)
		}
		return nil
	}
	return sh
}

// buildItemBasicStatsFromSheet is buildItemBasicStatsWithValues on an
// already loaded sheet, which it never changes (the overlay works on a
// copy), so one base sheet can serve several items in a render.
func (app *Application) buildItemBasicStatsFromSheet(ctx context.Context, typeID int64, sh *itemsheet.Sheet, overlay map[int64]float64) *itemsheet.ItemStatsView {
	if typeID <= 0 || sh == nil {
		return nil
	}
	if len(overlay) > 0 {
		sh = sh.WithValues(overlay)
	}
	v := app.itemSheetViewFromSheet(ctx, typeID, sh)
	if v == nil {
		return nil
	}
	out := &itemsheet.ItemStatsView{}
	if v.IsShip {
		out.Slots = v.Slots
		out.Resists = v.Resists
		for _, row := range sheetTopRows(v) {
			if len(row.Res) > 0 {
				continue
			}
			out.Lines = append(out.Lines, itemsheet.AttrRow{
				Label: row.Label, Value: row.Value,
				BaseValue: row.BaseValue, Delta: row.Delta, Changed: row.Changed, Good: row.Good,
				Kind: row.Section,
			})
			if len(out.Lines) >= 4 && !row.Changed {
				break
			}
		}
	} else {
		for _, fg := range v.FitsTo {
			if fg.Label == "Slot" && len(fg.Tags) > 0 {
				out.Slot = fg.Tags[0].Label
				break
			}
		}
		for _, sec := range v.Sections {
			if sec.Title != "Fitting" {
				continue
			}
			for _, row := range sec.Rows {
				kind := itemsheet.FittingCostKind(row.Name)
				if kind == "" || (zeroFigure(row.Value) && !row.Changed) {
					continue
				}
				out.Lines = append(out.Lines, itemsheet.AttrRow{
					Label: row.Label, Value: row.Value,
					BaseValue: row.BaseValue, Delta: row.Delta, Changed: row.Changed, Good: row.Good,
					Kind: kind,
				})
			}
		}
		for _, row := range sheetTopRows(v) {
			if len(row.Res) == 4 && row.Layer != "" {
				cells := make([]itemsheet.ResistCell, 4)
				for i, raw := range row.Res {
					n, _ := strconv.ParseFloat(strings.TrimPrefix(raw, "+"), 64)
					pct := math.Min(100, math.Abs(n))
					txt := raw
					if !strings.HasPrefix(txt, "+") {
						txt = strconv.FormatFloat(math.Round(math.Abs(n)*10)/10, 'f', -1, 64)
					}
					baseTxt := ""
					if i < len(row.BaseRes) && row.BaseRes[i] != "" {
						baseTxt = row.BaseRes[i]
						if !strings.HasPrefix(baseTxt, "+") {
							bn, _ := strconv.ParseFloat(baseTxt, 64)
							baseTxt = strconv.FormatFloat(math.Round(math.Abs(bn)*10)/10, 'f', -1, 64)
						}
					}
					cells[i] = itemsheet.ResistCell{Kind: itemsheet.ResistKinds[i], Pct: pct, Text: txt, BaseText: baseTxt}
				}
				label := row.Label
				switch row.Layer {
				case "shield":
					label = "Shield"
				case "armor":
					label = "Armor"
				case "structure":
					label = "Hull"
				case "bonus":
					label = "Resists"
				}
				out.Lines = append(out.Lines, itemsheet.AttrRow{
					Label: label, Layer: row.Layer, Resists: cells,
				})
				continue
			}
			out.Lines = append(out.Lines, itemsheet.AttrRow{
				Label: row.Label, Value: row.Value,
				BaseValue: row.BaseValue, Delta: row.Delta, Changed: row.Changed, Good: row.Good,
				Kind: row.Section,
			})
		}
	}
	if len(out.Slots) == 0 && len(out.Resists) == 0 && out.Slot == "" && len(out.Lines) == 0 {
		return nil
	}
	return out
}

// zeroFigure reports a formatted sheet value that says nothing: "0",
// "0%", "0 HP" and the like.
func zeroFigure(v string) bool {
	num, _, _ := strings.Cut(strings.TrimSuffix(v, "%"), " ")
	f, err := strconv.ParseFloat(num, 64)
	return err == nil && f == 0
}
