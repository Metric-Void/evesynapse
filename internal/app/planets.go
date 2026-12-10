package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Planetary industry page (/planets/): per-character colonies from the
// worker-warmed colonies and layout snapshots.
//
// Extractor expiry, cycle time, quantity per cycle and head counts are
// fixed at pin install in ESI and safe to count down from. Stored
// contents amounts and last_cycle_start are only recalculated when the
// colony is viewed in the game client, so they are never shown; the
// page footnotes why. A character whose login predates the planetary
// scope sees the recorded "not enabled, re-link" state.
// ---------------------------------------------------------------------------

// extractorInfo is one extractor pin distilled for display and
// for the home widget/attention builders: reliable (install-time)
// facts only.
type extractorInfo struct {
	ProductID   int64
	QtyPerCycle int64
	CycleTime   int64 // seconds
	Heads       int
	Expiry      time.Time
	ExpiryOK    bool
	Installed   time.Time // when the extraction program started; zero when the layout has none
}

// layoutExtractors extracts the extractor pins of a colony layout
// (the ones carrying extractor_details), sorted soonest expiry
// first (unknown expiries last).
func layoutExtractors(layout esi.PlanetLayout) []extractorInfo {
	var out []extractorInfo
	for _, pin := range layout.Pins {
		if pin.ExtractorDetails == nil {
			continue
		}
		info := extractorInfo{
			ProductID:   pin.ExtractorDetails.ProductTypeID,
			QtyPerCycle: pin.ExtractorDetails.QtyPerCycle,
			CycleTime:   pin.ExtractorDetails.CycleTime,
			Heads:       len(pin.ExtractorDetails.Heads),
		}
		if t, ok := parseRFC3339(pin.ExpiryTime); ok {
			info.Expiry, info.ExpiryOK = t, true
		}
		if t, ok := parseRFC3339(pin.InstallTime); ok {
			info.Installed = t
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ExpiryOK != out[j].ExpiryOK {
			return out[i].ExpiryOK
		}
		return out[i].Expiry.Before(out[j].Expiry)
	})
	return out
}

// extractorExpiry is the expiry fold over one colony's extractors:
// how many have a known expiry, how many of those have stopped by
// now, and the soonest expiry (ok false when none is known).
type extractorExpiry struct {
	known, stopped int
	soonest        time.Time
	ok             bool
}

// layoutExpiry folds a colony layout's extractor expiries at now.
func layoutExpiry(layout esi.PlanetLayout, now time.Time) extractorExpiry {
	var e extractorExpiry
	for _, ex := range layoutExtractors(layout) {
		if !ex.ExpiryOK {
			continue
		}
		e.known++
		if ex.Expiry.Before(now) {
			e.stopped++
		}
		if !e.ok || ex.Expiry.Before(e.soonest) {
			e.soonest, e.ok = ex.Expiry, true
		}
	}
	return e
}

// loadPlanetLayout decodes one planet's stored layout snapshot.
func (app *Application) loadPlanetLayout(ctx context.Context, characterID, planetID int64) (esi.PlanetLayout, bool) {
	var layout esi.PlanetLayout
	if !app.loadCorpSnapshot(ctx, characterID, esi.PlanetLayoutKind(planetID), &layout) {
		return esi.PlanetLayout{}, false
	}
	return layout, true
}

// piSummary distills one character's PI state for the character
// page and home surfaces: colony count, expired extractor count,
// and the soonest extractor expiry across the warmed layouts.
// Known=false means no colonies snapshot exists yet; a recorded
// scope refusal is reported through NotEnabled instead.
type piSummary struct {
	Known      bool
	NotEnabled bool
	Colonies   int
	Expired    int
	Soonest    time.Time
	SoonestOK  bool
}

// characterPISummary builds the summary from local rows only: the
// colonies snapshot plus whichever layout snapshots have warmed.
func (app *Application) characterPISummary(ctx context.Context, ch db.Character) piSummary {
	var colonies esi.Colonies
	if !app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapPlanets, &colonies) {
		return piSummary{NotEnabled: app.piNotEnabled(ctx, ch)}
	}
	summary := piSummary{Known: true, Colonies: len(colonies)}
	now := time.Now()
	for _, colony := range colonies {
		layout, ok := app.loadPlanetLayout(ctx, ch.CharacterID, colony.PlanetID)
		if !ok {
			continue
		}
		e := layoutExpiry(layout, now)
		summary.Expired += e.stopped
		if e.ok && (!summary.SoonestOK || e.soonest.Before(summary.Soonest)) {
			summary.Soonest, summary.SoonestOK = e.soonest, true
		}
	}
	return summary
}

// planetDisplayName renders a colony planet: the resolved name
// when the cache has one (in-process place cache, then the
// durable planet_names table), the id fallback until
// then. An unresolved id is noted as a want so the worker
// resolves it in the background; the page never waits on it.
// Every PI surface, colonies page, home widget, attention and
// briefing lines, renders planets through here.
func (app *Application) planetDisplayName(ctx context.Context, planetID int64) string {
	if name, ok := app.esi.CachedPlanetName(ctx, planetID); ok && name != "" {
		return name
	}
	app.notePlanetIDs(ctx, planetID)
	return fmt.Sprintf("Planet #%d", planetID)
}

// ---------------------------------------------------------------------------
// View models.
// ---------------------------------------------------------------------------

// extractorRow is one extractor line of a colony.
type extractorRow struct {
	Product       string
	ProductTypeID int64
	Qty           string
	Cycle         string
	Heads         int
	Expires       string // formatted expiry
	FinishRaw     string // RFC3339, drives the live countdown
	Left          string // "in 2d 3h" while running
	Expired       bool
}

// factoryRow is one factory line of a colony.
type factoryRow struct {
	Schematic string
	PinType   string
	PinTypeID int64
	Cycle     string // schematic cycle time, when the cache has it
}

// colonyRow is one colony block: planet identity plus the
// distilled extractor/factory detail of its warmed layout.
type colonyRow struct {
	Planet        string
	System        string
	SystemRef     placeRef // System classified for the link policy
	Type          string   // planet type, display-cased
	Upgrade       int64
	Pins          int64
	Updated       string // last_update, formatted
	LayoutWarming bool   // colonies row known, layout not yet
	Extractors    []extractorRow
	Factories     []factoryRow
	Others        string // tally of the remaining pins by type
	// The colony card and its inspector (My Colonies):
	Key        string // "owner-planet", the inspector's ?colony= value
	Owner      string
	OwnerID    int64
	TypeKey    string // lowercase planet type, for the badge's tone
	Image      string // the planet type's image
	Href       string
	On         bool
	Soonest    *extractorRow // the extractor whose program ends first
	Schematics string        // what the factories make, joined
	// SimHref opens the colony as it runs now in the PI Planner's
	// colony view (piplanner.HandleViewColony).
	SimHref string
}

// planetsView is the Planets page body for one character.
type planetsView struct {
	CharacterName string
	Colonies      econSectionState
	Rows          []colonyRow
	Selector      assetScopeSelector
	Notes         []string
	Warming       []string
	Insp          *colonyRow
	CloseHref     string
	Depth         int
	Multi         bool // several characters in scope: cards name the owner
	Expired       int  // extractors whose program has ended
	Ending        int  // extractors ending within a day
}

func (app *Application) handlePlanets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)

	characters, active, links, err := app.pickCharacter(ctx, r)
	if err != nil {
		logging.Errorf("planets: list characters: %v", err)
		data.Error = "Could not load planetary industry data; check the server log."
		app.render(ctx, w, http.StatusOK, "planets.html", data)
		return
	}
	if links == nil {
		app.render(ctx, w, http.StatusOK, "planets.html", data)
		return
	}
	data.PlanetsChars = links
	_ = active

	q := r.URL.Query()
	scope := parseCharScope(q.Get("scope"), characters)
	pick := q.Get("colony")
	href := func(scope charScope, colony string) string {
		v := url.Values{}
		v.Set("scope", scope.param())
		v.Set("colony", colony)
		return withQuery("/planets/", v)
	}
	view := &planetsView{}
	data.Planets = view
	view.Selector = buildScopeSelector(characters, scope, func(raw string) string { return href(parseCharScope(raw, characters), "") })
	now := time.Now()
	scoped := 0
	for _, ch := range characters {
		if !scope.has(ch.CharacterID) {
			continue
		}
		scoped++
		state, rows := app.colonyRowsFor(ctx, ch, now)
		switch {
		case state.Note != "":
			view.Notes = append(view.Notes, ch.Name+": "+state.Note)
		case state.Warming:
			view.Warming = append(view.Warming, ch.Name)
		}
		for _, row := range rows {
			row.Href = href(scope, row.Key)
			row.On = row.Key == pick
			for _, ex := range row.Extractors {
				if ex.Expired {
					view.Expired++
				} else if ex.FinishRaw != "" {
					if t, err := time.Parse(time.RFC3339, ex.FinishRaw); err == nil && t.Sub(now) < 24*time.Hour {
						view.Ending++
					}
				}
			}
			view.Rows = append(view.Rows, row)
		}
	}
	view.Multi = scoped > 1
	if len(view.Rows) > 0 || scoped == 0 {
		view.Colonies = econSectionState{Loaded: true}
	} else if len(view.Notes) == 0 && len(view.Warming) > 0 {
		view.Colonies = econSectionState{Warming: true}
	}
	// System, then planet: the way a pilot scans a PI alt.
	sort.SliceStable(view.Rows, func(i, j int) bool {
		if view.Rows[i].System != view.Rows[j].System {
			return view.Rows[i].System < view.Rows[j].System
		}
		return view.Rows[i].Planet < view.Rows[j].Planet
	})
	view.Depth = 1
	view.CloseHref = href(scope, "")
	for i := range view.Rows {
		if view.Rows[i].On {
			view.Insp = &view.Rows[i]
			view.Depth = 2
		}
	}

	app.render(ctx, w, http.StatusOK, "planets.html", data)
}

// planetTypeIDs maps ESI's planet type enum to the planet's item
// type, for its image.
var planetTypeIDs = map[string]int64{
	"temperate": 11, "ice": 12, "gas": 13, "oceanic": 2014,
	"lava": 2015, "barren": 2016, "storm": 2017, "plasma": 2063,
}

// colonyRowsFor reads one character's colonies (and each colony's
// stored layout) into display rows, and says why when it cannot.
func (app *Application) colonyRowsFor(ctx context.Context, ch db.Character, now time.Time) (econSectionState, []colonyRow) {
	var colonies esi.Colonies
	if !app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapPlanets, &colonies) {
		if app.piNotEnabled(ctx, ch) {
			return econSectionState{Note: "Planetary industry is not enabled for this character yet. Sign in again to re-link and approve the planetary scope. EVE's consent screen calls it “manage your planetary installations”; EveSynapse only ever reads your colonies."}, nil
		}
		if state, _, found := app.corpKindState(ctx, ch.CharacterID, esi.SnapPlanets); found && state == fetchStateError {
			note := "Colony data could not be loaded."
			if app.isAdmin(ctx) {
				note = "Colony data could not be loaded. See the Sync page for status."
			}
			return econSectionState{Note: note}, nil
		}
		return econSectionState{Warming: true}, nil
	}
	rows := make([]colonyRow, 0, len(colonies))
	for _, colony := range colonies {
		row := colonyRow{
			Planet:  app.planetDisplayName(ctx, colony.PlanetID),
			System:  app.locationTitle(ctx, colony.SolarSystemID, "solar_system"),
			Type:    displayPlanetType(colony.PlanetType),
			TypeKey: colony.PlanetType,
			Upgrade: colony.UpgradeLevel,
			Pins:    colony.NumPins,
			Updated: formatFinish(colony.LastUpdate),
			Owner:   ch.Name,
			OwnerID: ch.CharacterID,
			Key:     strconv.FormatInt(ch.CharacterID, 10) + "-" + strconv.FormatInt(colony.PlanetID, 10),
			SimHref: "/industry/pi/colony-view?character=" + strconv.FormatInt(ch.CharacterID, 10) + "&planet=" + strconv.FormatInt(colony.PlanetID, 10),
		}
		if id, ok := planetTypeIDs[colony.PlanetType]; ok {
			row.Image = "https://images.evetech.net/types/" + strconv.FormatInt(id, 10) + "/icon?size=64"
		}
		row.SystemRef = app.linkPlace(ctx, colony.SolarSystemID, row.System)
		layout, ok := app.loadPlanetLayout(ctx, ch.CharacterID, colony.PlanetID)
		if !ok {
			row.LayoutWarming = true
			rows = append(rows, row)
			continue
		}
		row.Extractors, row.Factories, row.Others = app.colonyLayoutRows(ctx, layout, now)
		for i := range row.Extractors {
			ex := &row.Extractors[i]
			if row.Soonest == nil || (ex.FinishRaw != "" && (row.Soonest.FinishRaw == "" || ex.FinishRaw < row.Soonest.FinishRaw)) {
				row.Soonest = ex
			}
		}
		var made []string
		seen := map[string]bool{}
		for _, f := range row.Factories {
			if !seen[f.Schematic] {
				seen[f.Schematic] = true
				made = append(made, f.Schematic)
			}
		}
		row.Schematics = strings.Join(made, ", ")
		rows = append(rows, row)
	}
	return econSectionState{Loaded: true}, rows
}

// colonyLayoutRows distills one layout into display rows: the
// extractors (with expiry state), the factories (schematic names
// from the warmed schematic cache, ESI exposes no input/output
// bill for a schematic, so none is invented), and a tally of the
// remaining pins by type.
func (app *Application) colonyLayoutRows(ctx context.Context, layout esi.PlanetLayout, now time.Time) ([]extractorRow, []factoryRow, string) {
	var extractors []extractorRow
	for _, ex := range layoutExtractors(layout) {
		row := extractorRow{
			Product:       app.typeNameOrID(ctx, ex.ProductID),
			ProductTypeID: ex.ProductID,
			Qty:           esi.FormatInt(ex.QtyPerCycle),
			Cycle:         humanDuration(time.Duration(ex.CycleTime) * time.Second),
			Heads:         ex.Heads,
		}
		if ex.ExpiryOK {
			row.Expires = formatFinish(ex.Expiry.UTC().Format(time.RFC3339))
			row.FinishRaw = ex.Expiry.UTC().Format(time.RFC3339)
			if ex.Expiry.Before(now) {
				row.Expired = true
			} else {
				row.Left = "in " + humanDuration(time.Until(ex.Expiry))
			}
		}
		extractors = append(extractors, row)
	}

	var factories []factoryRow
	tally := make(map[string]int)
	for _, pin := range layout.Pins {
		switch {
		case pin.ExtractorDetails != nil:
			// Already rendered above.
		case pin.FactoryDetails != nil || pin.SchematicID > 0:
			schematicID := pin.SchematicID
			if pin.FactoryDetails != nil && pin.FactoryDetails.SchematicID > 0 {
				schematicID = pin.FactoryDetails.SchematicID
			}
			row := factoryRow{PinType: app.typeNameOrID(ctx, pin.TypeID), PinTypeID: pin.TypeID}
			if schematic, ok := app.esi.CachedSchematic(schematicID); ok && schematic.SchematicName != "" {
				row.Schematic = schematic.SchematicName
				if schematic.CycleTime > 0 {
					row.Cycle = humanDuration(time.Duration(schematic.CycleTime) * time.Second)
				}
			} else {
				row.Schematic = fmt.Sprintf("Schematic #%d", schematicID)
			}
			factories = append(factories, row)
		default:
			tally[app.typeNameOrID(ctx, pin.TypeID)]++
		}
	}
	sort.Slice(factories, func(i, j int) bool { return factories[i].Schematic < factories[j].Schematic })

	var others []string
	if len(tally) > 0 {
		names := make([]string, 0, len(tally))
		for name := range tally {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if tally[name] > 1 {
				others = append(others, fmt.Sprintf("%s ×%d", name, tally[name]))
			} else {
				others = append(others, name)
			}
		}
	}
	return extractors, factories, strings.Join(others, " · ")
}

// displayPlanetType renders ESI's lowercase planet-type enum the
// way the game capitalizes it.
func displayPlanetType(raw string) string {
	if raw == "" {
		return ""
	}
	return strings.ToUpper(raw[:1]) + raw[1:]
}

// piNotEnabled reports whether PI is dark for this character
// because its login lacks the planetary scope: known recorded
// grants without the scope settle it on their own (the planner
// never fetches, so no refusal is recorded); with grants
// unrecorded, a recorded colonies refusal says so. A character
// that re-linked (scope present) is never flagged.
func (app *Application) piNotEnabled(ctx context.Context, ch db.Character) bool {
	if characterHasScope(ch, planetScope) {
		return false
	}
	if len(scopeSet(ch.Scopes)) > 0 {
		// The recorded grants are known and do not include the
		// scope: PI is not enabled for this login, and the planner
		// never asks ESI about it (kind_scopes.go), so no refusal
		// record is needed to say so.
		return true
	}
	// Grants unrecorded: only a recorded refusal says.
	state, detail, found := app.corpKindState(ctx, ch.CharacterID, esi.SnapPlanets)
	return found && state == fetchStateError && strings.HasPrefix(detail, piScopeDetail)
}
