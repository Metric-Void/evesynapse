package reprowatcher

// page.go is the request layer: it reads a comparison's settings from
// a saved profile or from the form, runs the comparison over stored
// quotes, and renders the result. The raw Buy/Sell toggle and the
// notices are view state carried in the request; only settings.go's
// struct enters a profile.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

type page struct {
	deps    module.Deps
	queries *db.Queries
}

// demoWriteNotice answers the shared demo's profile writes: the
// comparison itself is read-only and allowed (demo.go's path list),
// but the demo account's data belongs to everyone and no one.
const demoWriteNotice = "The shared demo keeps its sample fleet: saving and deleting profiles is switched off. Run comparisons freely."

type reproPage struct {
	module.ShellData
	Notice   string
	Profiles []profileCard
	View     *settingsView
}

func (r *reproPage) Shell() *module.ShellData { return &r.ShellData }

type profileCard struct {
	ID   int64
	Name string
	URL  string
}

// settingsView is the form's echo: every control prefilled from the
// settings being shown, plus the run that produced the table.
type settingsView struct {
	ProfileID       int64
	Name            string
	Revision        int64
	AllRegions      bool
	Regions         []regionOption
	Locations       []locationChip
	Tree            []groupNode
	Tiers           []toggleOption
	OreEff          string
	ScrapEff        string
	GasEff          string
	TaxPct          string
	CourierISK      string
	CourierM3       string
	CourierValuePct string
	MinTurnover     string
	MinUnits        string
	FilterMode      string
	FilterDays      int
	OutputSide      string
	RawSide         string
	RawDays         int
	Securities      []toggleOption
	Demo            bool
	Run             *runOutcome
}

type regionOption struct {
	ID, Name string
	Selected bool
}

type toggleOption struct {
	Key, Label string
	Checked    bool
}

type locationChip struct {
	ID        int64
	Name      string
	Structure bool
}

func (p *page) show(w http.ResponseWriter, r *http.Request) {
	p.render(w, r, positiveID(r.URL.Query().Get("profile")), http.StatusOK, "")
}

func (p *page) submit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	user := p.deps.UserID(ctx)
	action := r.PostForm.Get("action")
	id := positiveID(r.PostForm.Get("profile_id"))

	// A chip's × button carries the dropped id as its own value, so
	// the click alone says which place to forget (hidden fields would
	// all submit and name the wrong first chip).
	if drop := positiveID(r.PostForm.Get("drop_location")); drop > 0 {
		s, reason := p.settingsFromForm(r)
		if reason == "" {
			s.Locations = slices.DeleteFunc(s.Locations, func(x int64) bool { return x == drop })
		}
		p.renderForm(w, r, id, s, http.StatusOK, reason, profileName(r), 0)
		return
	}

	switch action {
	case "delete":
		if p.deps.SessionIsDemo(ctx) {
			p.render(w, r, id, http.StatusOK, demoWriteNotice)
			return
		}
		revision, _ := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
		n, err := p.queries.DeleteReproWatcherProfile(ctx, db.DeleteReproWatcherProfileParams{
			ID: id, UserID: user, Revision: revision,
		})
		if err != nil {
			p.failed(w, r, err)
			return
		}
		if n == 0 {
			p.render(w, r, id, http.StatusConflict, "That profile changed in another tab; reload before deleting.")
			return
		}
		http.Redirect(w, r, pageURL, http.StatusSeeOther)
		return
	case "save":
		s, reason := p.settingsFromForm(r)
		if reason == "" && p.deps.SessionIsDemo(ctx) {
			p.renderForm(w, r, id, s, http.StatusOK, demoWriteNotice, profileName(r), 0)
			return
		}
		if reason != "" {
			p.renderForm(w, r, id, s, http.StatusUnprocessableEntity, reason, profileName(r), 0)
			return
		}
		raw, err := s.encode()
		if err != nil {
			p.failed(w, r, err)
			return
		}
		if id > 0 {
			revision, _ := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
			n, err := p.queries.UpdateReproWatcherProfile(ctx, db.UpdateReproWatcherProfileParams{
				ID: id, UserID: user, Name: profileName(r), Settings: raw, Revision: revision,
			})
			if err != nil {
				p.failed(w, r, err)
				return
			}
			if n == 0 {
				p.renderForm(w, r, id, s, http.StatusConflict,
					"That profile changed in another tab; reload before saving.", profileName(r), revision)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("%s?profile=%d", pageURL, id), http.StatusSeeOther)
			return
		}
		newID, err := p.queries.CreateReproWatcherProfile(ctx, db.CreateReproWatcherProfileParams{
			UserID: user, Name: profileName(r), Settings: raw,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			p.renderForm(w, r, 0, s, http.StatusUnprocessableEntity,
				"Twenty profiles is the limit; delete one before saving another.", profileName(r), 0)
			return
		}
		if err != nil {
			p.failed(w, r, err)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s?profile=%d", pageURL, newID), http.StatusSeeOther)
		return
	}

	// The remaining actions work on the form's settings in memory.
	s, reason := p.settingsFromForm(r)
	if reason != "" {
		p.renderForm(w, r, id, s, http.StatusUnprocessableEntity, reason, profileName(r), 0)
		return
	}
	switch action {
	case "add_loc":
		// The suggest picker pins the exact id behind a hidden field;
		// typed text without a pick is resolved by exact name.
		raw := strings.TrimSpace(r.PostForm.Get("new_location_id"))
		if raw == "" {
			raw = r.PostForm.Get("new_location")
		}
		resolved, note, err := p.resolveLocationInput(ctx, raw)
		if err != nil {
			p.failed(w, r, err)
			return
		}
		if resolved > 0 && !slices.Contains(s.Locations, resolved) {
			if len(s.Locations) >= maxLocations {
				reason = fmt.Sprintf("Remove a source place before adding another (limit: %d).", maxLocations)
			} else {
				s.Locations = append(s.Locations, resolved)
			}
		}
		if resolved == 0 {
			reason = note
		}
	}
	p.renderForm(w, r, id, s, http.StatusOK, reason, profileName(r), 0)
}

// render loads the profile's stored settings and runs them.
func (p *page) render(w http.ResponseWriter, r *http.Request, id int64, status int, notice string) {
	ctx := r.Context()
	s := defaultSettings()
	var name string
	var revision int64
	if id > 0 {
		prof, err := p.queries.GetReproWatcherProfile(ctx, db.GetReproWatcherProfileParams{ID: id, UserID: p.deps.UserID(ctx)})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			http.NotFound(w, r)
			return
		case err != nil:
			p.failed(w, r, err)
			return
		}
		s, err = decodeSettings(prof.Settings)
		if err != nil {
			p.failed(w, r, err)
			return
		}
		name, revision = prof.Name, prof.Revision
	}
	p.renderForm(w, r, id, s, status, notice, name, revision)
}

// renderForm is the single render path: echo the settings into the
// form, run the comparison, render the template.
func (p *page) renderForm(w http.ResponseWriter, r *http.Request, id int64, s settings, status int, notice, name string, revision int64) {
	ctx := r.Context()
	user := p.deps.UserID(ctx)
	data := &reproPage{ShellData: p.deps.PageShell(ctx), Notice: notice}
	if r.Method == http.MethodPost && revision == 0 {
		// A form round-trip carries the revision in a hidden field.
		revision, _ = strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	}
	if name == "" && r.Method == http.MethodPost {
		name = profileName(r)
	}
	profiles, err := p.queries.ListReproWatcherProfiles(ctx, user)
	if err != nil {
		p.failed(w, r, err)
		return
	}
	for _, prof := range profiles {
		data.Profiles = append(data.Profiles, profileCard{
			ID: prof.ID, Name: prof.Name,
			URL: fmt.Sprintf("%s?profile=%d", pageURL, prof.ID),
		})
	}
	cat, err := loadCatalog(ctx, p.queries)
	if err != nil {
		p.failed(w, r, err)
		return
	}
	view := p.view(ctx, s, cat, id, name, revision)
	view.Demo = p.deps.SessionIsDemo(ctx)
	out, err := p.run(ctx, s, cat)
	if err != nil {
		p.failed(w, r, err)
		return
	}
	out.paginate(pageParam(r))
	view.Run = out
	data.View = view
	p.deps.Render(ctx, w, status, templateName, data)
}

// view prefills every control from the settings being shown.
func (p *page) view(ctx context.Context, s settings, cat *catalog, id int64, name string, revision int64) *settingsView {
	v := &settingsView{
		ProfileID:       id,
		Name:            name,
		Revision:        revision,
		AllRegions:      s.AllRegions,
		OreEff:          formatRate(s.OreEff),
		ScrapEff:        formatRate(s.ScrapEff),
		GasEff:          formatRate(s.GasEff),
		TaxPct:          formatRate(s.TaxPct),
		CourierISK:      formatRate(s.CourierISK),
		CourierM3:       formatRate(s.CourierM3),
		CourierValuePct: formatRate(s.CourierValuePct),
		MinTurnover:     formatMinimumTurnover(s.MinTurnover),
		MinUnits:        formatMinimumUnits(s.MinUnits),
		FilterMode:      s.FilterMode,
		FilterDays:      s.FilterDays,
		OutputSide:      s.OutputSide,
		RawSide:         s.RawSide,
		RawDays:         quoteDays(s.RawSide),
	}
	selected := map[int64]bool{}
	for _, id := range s.Regions {
		selected[id] = true
	}
	// The picker lists every swept region; the run only uses the ones
	// still swept, so a retired selection shows unchecked.
	for _, id := range p.deps.MarketAllRegions(ctx) {
		label, _ := p.deps.MarketRegionName(ctx, id)
		v.Regions = append(v.Regions, regionOption{
			ID: strconv.FormatInt(id, 10), Name: label, Selected: selected[id],
		})
	}
	placeMemo := map[int64]module.PlaceRef{}
	for _, id := range s.Locations {
		ref := p.deps.StationRef(ctx, placeMemo, id)
		label := ref.Name
		if label == "" {
			label = fmt.Sprintf("#%d", id)
		}
		v.Locations = append(v.Locations, locationChip{ID: id, Name: label, Structure: module.IsStructureID(id)})
	}
	for _, t := range tiers {
		v.Tiers = append(v.Tiers, toggleOption{Key: t.Key, Label: t.Label, Checked: s.tierOn(t.Key)})
	}
	for _, band := range allBands {
		v.Securities = append(v.Securities, toggleOption{
			Key: band, Label: bandLabels[band], Checked: slices.Contains(s.Securities, band),
		})
	}
	leaves, err := p.queries.ListReproWatcherTreeTypes(ctx)
	if err != nil {
		// A tree that failed to load leaves the picker empty; the run
		// and the rest of the form still render.
		logging.Errorf("repro watcher: tree types: %v", err)
	}
	treeTypes := make([]treeType, 0, len(leaves))
	for _, r := range leaves {
		treeTypes = append(treeTypes, treeType{ID: r.TypeID, Group: r.MarketGroupID, Meta: r.MetaGroupID, Name: r.Name})
	}
	v.Tree = cat.tree(s.Groups, s.Items, treeTypes, func(meta int64) bool { return s.tierOn(tierKey(meta)) })
	return v
}

// settingsFromForm parses the settings form; the second return is a
// human message when a control carried nonsense.
func (p *page) settingsFromForm(r *http.Request) (settings, string) {
	s := defaultSettings()
	s.Regions, s.Groups, s.Items, s.Tiers, s.Locations = nil, nil, nil, nil, nil
	if r.PostForm.Get("all_regions") == "1" {
		s.AllRegions = true
	}
	for _, raw := range r.PostForm["regions"] {
		if id := positiveID(raw); id > 0 {
			s.Regions = append(s.Regions, id)
		}
	}
	for _, raw := range r.PostForm["locations"] {
		if id := positiveID(raw); id > 0 {
			s.Locations = append(s.Locations, id)
		}
	}
	s.Locations = sortedUnique(s.Locations)
	if len(s.Locations) > maxLocations {
		s.Locations = s.Locations[:maxLocations]
	}
	for _, raw := range r.PostForm["groups"] {
		if id := positiveID(raw); id > 0 {
			s.Groups = append(s.Groups, id)
		}
	}
	s.Groups = sortedUnique(s.Groups)
	if len(s.Groups) > maxGroups {
		s.Groups = s.Groups[:maxGroups]
	}
	for _, raw := range r.PostForm["items"] {
		if id := positiveID(raw); id > 0 {
			s.Items = append(s.Items, id)
		}
	}
	s.Items = sortedUnique(s.Items)
	s.Tiers = formValues(r, "tiers")
	if len(s.Tiers) == 0 {
		return s, "Tick at least one tier: with no tiers chosen there is nothing to compare."
	}
	s.Securities = filterBands(r.PostForm["securities"])
	if len(s.Securities) == 0 {
		return s, "Tick at least one security band: with none ticked no source place can qualify."
	}
	var err error
	if s.OreEff, err = percent(r.PostForm.Get("ore_eff")); err != nil {
		return s, "Ore efficiency: " + err.Error() + "."
	}
	if s.ScrapEff, err = percent(r.PostForm.Get("scrap_eff")); err != nil {
		return s, "Scrapmetal efficiency: " + err.Error() + "."
	}
	if s.GasEff, err = percent(r.PostForm.Get("gas_eff")); err != nil {
		return s, "Gas decompression efficiency: " + err.Error() + "."
	}
	if s.TaxPct, err = percent(r.PostForm.Get("tax_pct")); err != nil {
		return s, "Reprocessing tax: " + err.Error() + "."
	}
	if s.CourierISK, err = nonneg(r.PostForm.Get("courier_isk")); err != nil {
		return s, "Courier ISK: " + err.Error() + "."
	}
	if s.CourierM3, err = nonneg(r.PostForm.Get("courier_m3")); err != nil {
		return s, "Courier per-volume basis: " + err.Error() + "."
	}
	if s.CourierValuePct, err = percent(r.PostForm.Get("courier_value_pct")); err != nil {
		return s, "Courier percent of value: " + err.Error() + "."
	}
	if s.MinTurnover, err = optionalNonneg(r.PostForm.Get("min_turnover")); err != nil {
		return s, "Minimum regional turnover: " + err.Error() + "."
	}
	if s.MinUnits, err = optionalNonnegInt(r.PostForm.Get("min_units")); err != nil {
		return s, "Minimum regional units: " + err.Error() + "."
	}
	s.FilterMode = normalizeFilterMode(r.PostForm.Get("filter_mode"))
	s.FilterDays = 7
	switch strings.TrimSpace(r.PostForm.Get("filter_days")) {
	case "1":
		s.FilterDays = 1
	case "7":
		s.FilterDays = 7
	case "30":
		s.FilterDays = 30
	}
	if s.CourierISK > 0 && s.CourierM3 <= 0 {
		s.CourierISK = 0
		return s, "A courier ISK rate needs its per-cubic-metre basis; the volume fee was dropped."
	}
	s.OutputSide = sideSell
	if side := r.PostForm.Get("output_side"); validQuoteSide(side) {
		s.OutputSide = side
	}
	s.RawSide = sideSell
	if side := r.PostForm.Get("raw_side"); validQuoteSide(side) {
		s.RawSide = side
	}
	if s.AllRegions {
		s.Regions = nil
	} else if len(s.Regions) == 0 && len(s.Locations) == 0 && r.PostForm.Get("action") != "add_loc" {
		return s, "Pick at least one source region or one source place."
	}
	p.normalizeSelection(r.Context(), &s)
	if len(s.Items) > maxItems {
		s.Items = s.Items[:maxItems]
	}
	return s, ""
}

// normalizeSelection slims what the tree submits before it is stored:
// a ticked group whose ancestor is also ticked is implied and drops
// out, and a single-picked item goes too when a ticked group already
// covers it or it is no longer a published reprocessable type. The
// picker cascades a group tick to every descendant, so both happen
// constantly.
func (p *page) normalizeSelection(ctx context.Context, s *settings) {
	if len(s.Groups) == 0 && len(s.Items) == 0 {
		return
	}
	cat, err := loadCatalog(ctx, p.queries)
	if err != nil {
		logging.Errorf("repro watcher: normalize selection: %v", err)
		return
	}
	checked := make(map[int64]bool, len(s.Groups))
	for _, id := range s.Groups {
		checked[id] = true
	}
	minimal := make([]int64, 0, len(s.Groups))
	for _, id := range s.Groups {
		implied := false
		cur := cat.groups[id]
		for depth := 0; cur != nil && depth <= familyDepthCap; depth++ {
			parent, ok := cat.groups[cur.parent]
			if !ok || cur.parent == cur.id {
				break
			}
			if checked[parent.id] {
				implied = true
				break
			}
			cur = parent
		}
		if !implied {
			minimal = append(minimal, id)
		}
	}
	s.Groups = minimal
	if len(s.Items) == 0 {
		return
	}
	cov := cat.closure(s.Groups)
	covered := make(map[int64]bool, len(cov))
	for _, id := range cov {
		covered[id] = true
	}
	rows, err := p.queries.ListReproWatcherCatalogByTypes(ctx, s.Items)
	if err != nil {
		logging.Errorf("repro watcher: check picked items: %v", err)
		return
	}
	keep := make([]int64, 0, len(rows))
	for _, row := range rows {
		if !covered[row.MarketGroupID] {
			keep = append(keep, row.TypeID)
		}
	}
	s.Items = keep
}

// resolveLocationInput turns the location box's content into an id:
// a number is taken as-is (structures validated against the public
// list later, at run time), a name must match exactly, as typed or as
// the picker suggests it.
func (p *page) resolveLocationInput(ctx context.Context, raw string) (int64, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, "Type a station name or structure ID to add it.", nil
	}
	if id := positiveID(raw); id > 0 {
		if module.IsStructureID(id) {
			if _, err := p.queries.GetReproWatcherPublicStructure(ctx, id); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return 0, fmt.Sprintf("Structure #%d is not on CCP's public docking list.", id), nil
				}
				return 0, "", err
			}
			return id, "", nil
		}
		if _, err := p.queries.GetSDEStation(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, fmt.Sprintf("Station #%d is not in the SDE.", id), nil
			}
			return 0, "", err
		}
		return id, "", nil
	}
	if len(raw) < 2 || len(raw) > 180 {
		return 0, "A station name needs between 2 and 180 characters.", nil
	}
	stations, err := p.queries.SuggestReproWatcherStations(ctx, raw)
	if err != nil {
		return 0, "", err
	}
	for _, st := range stations {
		if strings.EqualFold(raw, st.Name) {
			return st.StationID, "", nil
		}
	}
	structures, err := p.queries.SuggestReproWatcherStructures(ctx, raw)
	if err != nil {
		return 0, "", err
	}
	for _, st := range structures {
		if strings.EqualFold(raw, st.Name) {
			return st.StructureID, "", nil
		}
	}
	return 0, fmt.Sprintf("No station or public structure is named exactly %q. Pick one from the suggestions.", raw), nil
}

func (p *page) suggestLocations(w http.ResponseWriter, r *http.Request) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	rows := []module.SuggestItem{}
	if len(term) >= 2 && len(term) <= 180 {
		ctx := r.Context()
		stations, err := p.queries.SuggestReproWatcherStations(ctx, term)
		if err != nil {
			p.failed(w, r, err)
			return
		}
		for _, st := range stations {
			rows = append(rows, module.SuggestItem{ID: st.StationID, Name: st.Name, Kind: "station"})
		}
		structures, err := p.queries.SuggestReproWatcherStructures(ctx, term)
		if err != nil {
			p.failed(w, r, err)
			return
		}
		for _, st := range structures {
			rows = append(rows, module.SuggestItem{ID: st.StructureID, Name: st.Name, Kind: "public structure"})
		}
	}
	p.deps.WriteSuggest(w, rows)
}

func (p *page) failed(w http.ResponseWriter, r *http.Request, err error) {
	logging.Errorf("repro watcher: %v", err)
	http.Error(w, "The Repro Watcher is temporarily unavailable.", http.StatusInternalServerError)
}

func profileName(r *http.Request) string {
	name := strings.TrimSpace(r.PostForm.Get("name"))
	if name == "" {
		name = "Repro profile"
	}
	runes := []rune(name)
	if len(runes) > 80 {
		name = string(runes[:80])
	}
	return name
}

func formValues(r *http.Request, key string) []string {
	out := make([]string, 0, len(r.PostForm[key]))
	for _, v := range r.PostForm[key] {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func positiveID(raw string) int64 {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// pageParam is the page a results request asked for: a POST carries
// it from the in-page pager's form, a GET (a profile or a saved link)
// from ?page. Missing or nonsense is the first page; runOutcome clamps
// a page beyond the end.
func pageParam(r *http.Request) int {
	raw := r.PostForm.Get("page")
	if raw == "" {
		raw = r.URL.Query().Get("page")
	}
	page, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || page < 1 {
		return 1
	}
	return page
}
