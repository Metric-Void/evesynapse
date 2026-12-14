package app

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/tags"
	"evesynapse/internal/tradefees"
)

// charFeeProfile holds one real character's trade-fee inputs:
// Broker Relations, Accounting, and unmodified NPC standings.
// Keeping profiles per character ensures Best mode compares
// real characters rather than combining one character's skills
// with another character's standings.
type charFeeProfile struct {
	id              int64
	name            string
	brokerRelations int
	accounting      int
	standings       map[standingKey]float64
}

// tradeViewer is the fee input for one page render: the real
// per-character fee profiles in scope. An anonymous reader
// gets perfect skills and relations, so the viewer reads
// perfect and no snapshot is consulted. A character whose
// skill or standings snapshot has not landed yet counts as
// untrained with no standings: the worker syncs both kinds in
// its first cycle, so the window is short, and the level-0
// fallback is the honest reading of skills the app has not
// seen.
type tradeViewer struct {
	perfect  bool
	profiles []charFeeProfile
	owners   map[int64]stationOwner
}

// standingKey names one standings row: the kind of thing the
// standing is with (corporation or faction) and its id.
type standingKey struct {
	fromType string
	fromID   int64
}

// stationOwner is what the SDE says about a station's owner:
// the NPC corporation and its faction. known is false for a
// player structure, or a station the SDE has not named an
// owner for yet.
type stationOwner struct {
	corpID    int64
	factionID int64
	known     bool
}

// resolveTradeViewer builds the fee inputs for a render from
// the characters in scope. characters is the account's full
// list; scope picks the ones in play. With no characters (an
// anonymous reader, or an account with none linked) the viewer
// is perfect.
func (app *Application) resolveTradeViewer(ctx context.Context, characters []db.Character, scope charScope) *tradeViewer {
	v := &tradeViewer{
		owners: make(map[int64]stationOwner),
	}
	if len(characters) == 0 {
		v.perfect = true
		return v
	}
	for _, ch := range characters {
		if !scope.has(ch.CharacterID) {
			continue
		}
		prof := charFeeProfile{
			id:        ch.CharacterID,
			name:      ch.Name,
			standings: make(map[standingKey]float64),
		}
		var skills esi.Skills
		if app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapSkills, &skills) {
			for _, s := range skills.Skills {
				switch s.SkillID {
				case tradefees.BrokerRelationsSkill:
					prof.brokerRelations = s.TrainedSkillLevel
				case tradefees.AccountingSkill:
					prof.accounting = s.TrainedSkillLevel
				}
			}
		}
		var standings esi.Standings
		if app.LoadSnapshot(ctx, ch.CharacterID, esi.SnapStandings, &standings) {
			for _, st := range standings {
				key := standingKey{fromType: st.FromType, fromID: st.FromID}
				if st.Standing > prof.standings[key] {
					prof.standings[key] = st.Standing
				}
			}
		}
		v.profiles = append(v.profiles, prof)
	}
	return v
}

// stationOwner resolves a station to its NPC owner, memoized
// per render: the SDE names the corporation, and the
// corporation table names its faction. A station the SDE does
// not know is a player structure (or a station from before the
// owners landed), and reads unknown.
func (app *Application) stationOwner(ctx context.Context, v *tradeViewer, stationID int64) stationOwner {
	if owner, ok := v.owners[stationID]; ok {
		return owner
	}
	owner := stationOwner{}
	if row, err := app.queries.GetSDEStationOwner(ctx, stationID); err == nil && row.CorporationID != 0 {
		owner.corpID = row.CorporationID
		owner.known = true
		if fac, err := app.queries.GetSDENPCCorporationFaction(ctx, row.CorporationID); err == nil {
			owner.factionID = fac.FactionID
		}
	}
	v.owners[stationID] = owner
	return owner
}

// bestProfileRates evaluates each real character profile in v
// and returns the lowest combined round-trip fee (2*broker + salesTax).
func bestProfileRates(profiles []charFeeProfile, owner stationOwner, useStanding bool) (broker, salesTax float64) {
	if len(profiles) == 0 {
		return tradefees.BrokerFeeRate(0, 0, 0), tradefees.SalesTaxRate(0)
	}
	bestTotal := 1e9
	for i, ch := range profiles {
		var fac, corp float64
		if useStanding && owner.known {
			fac = ch.standings[standingKey{fromType: "faction", fromID: owner.factionID}]
			corp = ch.standings[standingKey{fromType: "corporation", fromID: owner.corpID}]
		}
		b := tradefees.BrokerFeeRate(ch.brokerRelations, fac, corp)
		t := tradefees.SalesTaxRate(ch.accounting)
		total := 2*b + t
		if i == 0 || total < bestTotal-1e-12 || (total <= bestTotal+1e-12 && b < broker) {
			bestTotal = total
			broker, salesTax = b, t
		}
	}
	return broker, salesTax
}

// tradeRatesFor is the broker fee and sales tax for a round
// trip at a station, for a viewer. An Upwell structure does
// not use the NPC formula, and its fee is not on file, so the
// rates fall back to the NPC formula with no standing
// reduction and the figure quoting them is marked estimated.
func (app *Application) tradeRatesFor(ctx context.Context, v *tradeViewer, stationID int64) (broker, salesTax float64, estimated bool) {
	if v == nil || v.perfect {
		return tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax(), false
	}
	owner := app.stationOwner(ctx, v, stationID)
	if !owner.known {
		b, t := bestProfileRates(v.profiles, owner, false)
		return b, t, true
	}
	b, t := bestProfileRates(v.profiles, owner, true)
	return b, t, false
}

// tradeRatesNoStation is the broker fee and sales tax for a
// round trip with no station in play (a global-market type,
// which trades nowhere in particular): the NPC formula at the
// viewer's skill levels with no standing reduction. Not an
// estimate: there is no station fee to be unknown about.
func (app *Application) tradeRatesNoStation(v *tradeViewer) (broker, salesTax float64) {
	if v == nil || v.perfect {
		return tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax()
	}
	return bestProfileRates(v.profiles, stationOwner{}, false)
}

// tradeFeeSelection captures the single-choice trade-fee picker state:
// "active" (default, session's acting character), "best" (best real
// character per station), or "char" (one explicitly chosen character).
type tradeFeeSelection struct {
	mode       string // "active", "best", "char"
	activeID   int64
	activeName string
	charID     int64
	charName   string
	scope      charScope
}

func (s tradeFeeSelection) param() string {
	switch s.mode {
	case "best":
		return "best"
	case "char":
		return strconv.FormatInt(s.charID, 10)
	default:
		return ""
	}
}

func parseTradeFeeSelection(raw string, activeID int64, characters []db.Character) tradeFeeSelection {
	sel := tradeFeeSelection{mode: "active", activeID: activeID}
	for _, ch := range characters {
		if ch.CharacterID == activeID {
			sel.activeName = ch.Name
			break
		}
	}
	raw = strings.TrimSpace(raw)
	switch raw {
	case "":
		if activeID != 0 {
			sel.scope = charScope{ids: []int64{activeID}}
		} else {
			sel.scope = charScope{all: true}
		}
		return sel
	case "best", "all":
		sel.mode = "best"
		sel.scope = charScope{all: true}
		return sel
	}
	if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
		for _, ch := range characters {
			if ch.CharacterID == id {
				sel.mode = "char"
				sel.charID = id
				sel.charName = ch.Name
				sel.scope = charScope{ids: []int64{id}}
				return sel
			}
		}
	}
	// Legacy comma-separated multi-character links: 2+ owned IDs map to
	// "best", 1 owned ID maps to that character. Invalid or unowned
	// single values fall back to the active character.
	if strings.Contains(raw, ",") {
		owned := make(map[int64]string, len(characters))
		for _, ch := range characters {
			owned[ch.CharacterID] = ch.Name
		}
		seen := make(map[int64]bool)
		var matched []int64
		for _, part := range strings.Split(raw, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || id <= 0 || seen[id] {
				continue
			}
			if _, ok := owned[id]; ok {
				seen[id] = true
				matched = append(matched, id)
			}
		}
		if len(matched) >= 2 {
			sel.mode = "best"
			sel.scope = charScope{all: true}
			return sel
		}
		if len(matched) == 1 {
			id := matched[0]
			sel.mode = "char"
			sel.charID = id
			sel.charName = owned[id]
			sel.scope = charScope{ids: []int64{id}}
			return sel
		}
	}
	if activeID != 0 {
		sel.scope = charScope{ids: []int64{activeID}}
	} else {
		sel.scope = charScope{all: true}
	}
	return sel
}

func tradeFeeInfoForPath(path string) string {
	switch {
	case strings.HasPrefix(path, "/market/scanner"):
		return "Used for net station-trading margins (Broker Relations, Accounting, and unmodified corp + faction standings with each station's NPC owner). Best skills & standing picks the single lowest-fee character per station."
	case strings.HasPrefix(path, "/market/tradefinder"):
		return "Used for net hauling margins (destination sell broker fee on sell orders and sales tax using the destination station's owning NPC corp + faction standings). Best skills & standing picks the lowest-fee character per station."
	case strings.HasPrefix(path, "/reactions"):
		return "Used for reaction slots, running jobs, and market fees (Broker Relations, Accounting, and hub standings). Multi-character mode evaluates each character's own skills and standings rather than combining across characters."
	default:
		return "Used for broker fees and sales tax on spreads and book history at the hub station (Broker Relations, Accounting, and unmodified corp + faction standings). Global PLEX uses skills only."
	}
}

func buildTradeFeeAssetSelector(characters []db.Character, sel tradeFeeSelection, info string, href func(scope string) string) assetScopeSelector {
	out := assetScopeSelector{
		FeeMode:    true,
		ActiveOn:   sel.mode == "active",
		ActiveName: sel.activeName,
		ActiveHref: href(""),
		BestOn:     sel.mode == "best",
		BestHref:   href("best"),
		Info:       info,
		All:        sel.mode == "best",
		AllHref:    href("best"),
	}
	switch sel.mode {
	case "best":
		out.Label = "Best skills & standing"
	case "char":
		out.Label = sel.charName
	default:
		if sel.activeName != "" {
			out.Label = "Active: " + sel.activeName
		} else {
			out.Label = "Active character"
		}
	}
	for _, ch := range characters {
		idStr := strconv.FormatInt(ch.CharacterID, 10)
		checked := sel.mode == "char" && sel.charID == ch.CharacterID
		out.Chars = append(out.Chars, assetCharOption{
			ID:         ch.CharacterID,
			Name:       ch.Name,
			Image:      portraitURL(ch.CharacterID, 64),
			Tags:       tags.Split(ch.Tags),
			TagsText:   ch.Tags,
			Checked:    checked,
			ToggleHref: href(idStr),
			OnlyHref:   href(idStr),
		})
	}
	return out
}

// tradeViewerForRequest resolves the fee inputs for a render
// from the request: the signed-in user's active character by
// default, "best" for best real character per station, or a
// specific character ID; perfect rates when anonymous.
func (app *Application) tradeViewerForRequest(ctx context.Context, q url.Values) (*tradeViewer, charScope, []db.Character) {
	viewer, sel, characters := app.tradeFeeViewerForRequest(ctx, q)
	return viewer, sel.scope, characters
}

func (app *Application) tradeFeeViewerForRequest(ctx context.Context, q url.Values) (*tradeViewer, tradeFeeSelection, []db.Character) {
	userID := app.UserID(ctx)
	var characters []db.Character
	if userID != 0 {
		if chars, err := app.queries.ListCharactersByUser(ctx, userID); err == nil {
			characters = chars
		}
	}
	var activeID int64
	if userID != 0 && len(characters) > 0 {
		activeID = app.actingCharacterID(ctx, characters)
	}
	var raw string
	if q != nil {
		raw = q.Get("scope")
	}
	sel := parseTradeFeeSelection(raw, activeID, characters)
	return app.resolveTradeViewer(ctx, characters, sel.scope), sel, characters
}

// tradePricer is the module TradePricer for one render: the
// viewer plus the scope control for the page.
type tradePricer struct {
	app      *Application
	viewer   *tradeViewer
	selector *module.ScopeSelector
}

func (p *tradePricer) Rates(ctx context.Context, stationID int64) (broker, salesTax float64, estimated bool) {
	return p.app.tradeRatesFor(ctx, p.viewer, stationID)
}

func (p *tradePricer) ScopeControl() *module.ScopeSelector {
	return p.selector
}

// TradePricer resolves net-trade rates for a module page
// render, for the characters in the page's scope. Anonymous
// readers get perfect skills and relations.
func (app *Application) TradePricer(ctx context.Context, q map[string][]string, path string) module.TradePricer {
	info := tradeFeeInfoForPath(path)
	if strings.HasPrefix(path, "/reactions") {
		// Reactions aggregates slots and jobs across multiple characters,
		// so it keeps the multi-character checklist while still evaluating
		// each real character's own skills and standings for fees.
		userID := app.UserID(ctx)
		var characters []db.Character
		if userID != 0 {
			if chars, err := app.queries.ListCharactersByUser(ctx, userID); err == nil {
				characters = chars
			}
		}
		var raw string
		if vs := q["scope"]; len(vs) > 0 {
			raw = vs[0]
		}
		scope := parseCharScope(raw, characters)
		p := &tradePricer{app: app, viewer: app.resolveTradeViewer(ctx, characters, scope)}
		if userID != 0 {
			sel := buildScopeSelector(characters, scope, func(sc string) string {
				return scopeHref(q, path, sc)
			})
			p.selector = &module.ScopeSelector{
				Label: sel.Label, All: sel.All, AllHref: sel.AllHref, Info: info,
			}
			for _, c := range sel.Chars {
				p.selector.Chars = append(p.selector.Chars, module.ScopeSelectorChar{
					ID: c.ID, Name: c.Name, Image: c.Image, Tags: c.Tags,
					TagsText: c.TagsText, Checked: c.Checked,
					ToggleHref: c.ToggleHref, OnlyHref: c.OnlyHref,
				})
			}
		}
		return p
	}

	viewer, sel, characters := app.tradeFeeViewerForRequest(ctx, url.Values(q))
	p := &tradePricer{app: app, viewer: viewer}
	if app.UserID(ctx) != 0 {
		aset := buildTradeFeeAssetSelector(characters, sel, info, func(sc string) string {
			return scopeHref(q, path, sc)
		})
		p.selector = &module.ScopeSelector{
			Label:      aset.Label,
			All:        aset.All,
			AllHref:    aset.AllHref,
			FeeMode:    aset.FeeMode,
			ActiveOn:   aset.ActiveOn,
			ActiveName: aset.ActiveName,
			ActiveHref: aset.ActiveHref,
			BestOn:     aset.BestOn,
			BestHref:   aset.BestHref,
			Info:       aset.Info,
		}
		for _, c := range aset.Chars {
			p.selector.Chars = append(p.selector.Chars, module.ScopeSelectorChar{
				ID: c.ID, Name: c.Name, Image: c.Image, Tags: c.Tags,
				TagsText: c.TagsText, Checked: c.Checked,
				ToggleHref: c.ToggleHref, OnlyHref: c.OnlyHref,
			})
		}
	}
	return p
}

// scopeHref builds a link to a page with the given scope value
// ("" for default), keeping the page's other query parameters.
func scopeHref(q map[string][]string, path, scope string) string {
	v := url.Values{}
	for k, vals := range q {
		for _, val := range vals {
			v.Add(k, val)
		}
	}
	if scope == "" {
		v.Del("scope")
	} else {
		v.Set("scope", scope)
	}
	return withQuery(path, v)
}
