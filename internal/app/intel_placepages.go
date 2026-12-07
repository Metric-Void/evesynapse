package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/intelanalyze"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Solar system, region and station pages (/system/, /region/,
// /station/): where every resolved place name links to. All render
// from stored rows only -- the local SDE (sde_systems,
// sde_stations, sde_regions) plus the distilled activity and
// sovereignty tables the place collector keeps (schema 075) -- so
// there is nothing to warm. An id the SDE does not know settles in
// a not-in-the-star-map state.
// ---------------------------------------------------------------------------

// systemStationLine is one NPC station listed on a system or sibling
// station page, enriched with its owning corporation, LP store offer
// count, and swept market order-book figures when stored.
type systemStationLine struct {
	StationID     int64
	Name          string
	OwnerCorpID   int64
	OwnerCorpName string
	LPOfferCount  int64
	LPStoreURL    string
	OpenOrders    string
	OpenValue     string
}

// systemNeighborLine is one adjacent system connected by a stargate.
type systemNeighborLine struct {
	SystemID    int64
	Name        string
	Security    float64
	RegionID    int64
	Region      string
	CrossRegion bool
}

// systemCostIndexRow is one stored industry cost index activity for a
// solar system.
type systemCostIndexRow struct {
	Label string
	Pct   string
	Rate  float64
}

// stationMarketView is one station's stored order-book totals from
// market_station_leaderboard.
type stationMarketView struct {
	OpenOrders string
	SellOrders string
	BuyOrders  string
	OpenValue  string
	SellValue  string
	BuyValue   string
	TradeWorth string
	UpdatedAge string
}

// placeActivityView is one place's distilled activity figures,
// display-ready: counts comma-grouped, daily averages at one
// decimal, and the average column's label, which names the window
// when the collection behind the figures is under a week.
type placeActivityView struct {
	ShipKills1h, PodKills1h, NPCKills1h, Jumps1h     string
	ShipKills24h, PodKills24h, NPCKills24h, Jumps24h string
	ShipKillsDay, PodKillsDay, NPCKillsDay, JumpsDay string
	AvgLabel                                         string
}

func placeActivityViewOf(ship1, pod1, npc1, jumps1, ship24, pod24, npc24, jumps24 int64, shipDay, podDay, npcDay, jumpsDay float64, hoursCovered int32) *placeActivityView {
	return &placeActivityView{
		ShipKills1h: esi.FormatInt(ship1), PodKills1h: esi.FormatInt(pod1),
		NPCKills1h: esi.FormatInt(npc1), Jumps1h: esi.FormatInt(jumps1),
		ShipKills24h: esi.FormatInt(ship24), PodKills24h: esi.FormatInt(pod24),
		NPCKills24h: esi.FormatInt(npc24), Jumps24h: esi.FormatInt(jumps24),
		ShipKillsDay: formatDayAvg(shipDay), PodKillsDay: formatDayAvg(podDay),
		NPCKillsDay: formatDayAvg(npcDay), JumpsDay: formatDayAvg(jumpsDay),
		AvgLabel: avgWindowLabel(hoursCovered),
	}
}

// avgWindowLabel names the daily-average column for the hours of
// collection behind the figures: a full week needs no qualifier.
func avgWindowLabel(hours int32) string {
	switch {
	case hours >= 7*24:
		return "Daily average"
	case hours >= 48:
		return fmt.Sprintf("Daily average (last %d days)", hours/24)
	case hours >= 24:
		return "Daily average (last day)"
	case hours == 1:
		return "Daily average (last hour)"
	default:
		return fmt.Sprintf("Daily average (last %d hours)", hours)
	}
}

// formatDayAvg renders a daily average at one decimal with the
// whole part comma-grouped, like the counts beside it.
func formatDayAvg(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	whole, frac, _ := strings.Cut(s, ".")
	n, err := strconv.ParseInt(strings.TrimPrefix(whole, "-"), 10, 64)
	if err != nil {
		return s
	}
	out := esi.FormatInt(n) + "." + frac
	if strings.HasPrefix(whole, "-") {
		return "-" + out
	}
	return out
}

// systemPageView is the /system/ page body.
type systemPageView struct {
	SystemID        int64
	State           string // "ready" | "missing"
	Name            string
	Security        float64 // shown EVE-style by secStatus
	SecurityBand    string  // "High-sec" | "Low-sec" | "Null-sec" | "Wormhole"
	ConstellationID int64
	Constellation   string
	RegionID        int64
	Region          string
	Neighbors       []systemNeighborLine
	CostIndices     []systemCostIndexRow
	CostIndicesAge  string
	Stations        []systemStationLine
	HasStationOwner bool
	HasStationLP    bool
	HasStationMkt   bool
	MarketOrders    string
	MarketValue     string
	// Activity is the distilled activity block; nil until the
	// collector has figures for the system.
	Activity *placeActivityView
	// The sovereignty holder, one of the three kinds ESI reports:
	// an alliance (linked), a corporation (linked), or a faction
	// (name text). All zero/empty when the system is unclaimed or
	// collection has not reached it.
	SovAllianceID   int64
	SovAllianceName string
	SovCorpID       int64
	SovCorpName     string
	SovFactionName  string
	// Kills is the system's most recent public kills, newest
	// first, at most systemKillsShown. Camp is set while a gate
	// camp is running in the system.
	Kills []killRow
	Camp  *systemCampView
	// Reports is the intel reported about this system in the
	// channels the page's reader can access, grouped by channel,
	// newest first. Empty for signed-out readers.
	Reports []systemReportGroup
}

// systemCampView is the gate camp flag on a system page: the
// map card's camp (map_system.go) in display form. Tip carries
// the detail the mouseover shows: who holds the gate, where in
// the system the kills cluster, the kills behind the flag, the
// window, what the campers fly, and the recurring crew.
type systemCampView struct {
	Group     string
	Href      string // the camp's group on the killboard
	Kills     int
	Pilots    int
	SinceText string // "30 min ago"
	Celestial string // "Stargate (Hrokkur)" when the camp sits on one
	Tip       string
}

// systemReportGroup is one channel's reports about a system.
type systemReportGroup struct {
	ChannelID   int64
	ChannelName string
	Reports     []reportView
}

// stationPageView is the /station/ page body.
type stationPageView struct {
	StationID       int64
	State           string // "ready" | "missing"
	Name            string
	SystemID        int64
	System          string
	Security        float64
	SecurityBand    string
	HasSecurity     bool
	ConstellationID int64
	Constellation   string
	RegionID        int64
	Region          string
	OwnerCorpID     int64
	OwnerCorpName   string
	OwnerLogoURL    string
	LPOfferCount    int64
	LPStoreURL      string
	Market          *stationMarketView
	CostIndices     []systemCostIndexRow
	CostIndicesAge  string
	SystemActivity  *placeActivityView
	Camp            *systemCampView
	OtherStations   []systemStationLine
	OtherHasOwner   bool
	OtherHasLP      bool
	OtherHasMarket  bool
}

// handleSystemPage renders one solar system's SDE record.
func (app *Application) handleSystemPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("system"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	data.System = app.loadSystemView(ctx, id)
	if s := data.System; s != nil && s.State == "ready" {
		desc := s.Name
		if s.Region != "" {
			desc += " in " + s.Region
		}
		desc += ": security, activity, stations and market presence. EveSynapse EVE Online universe data."
		data.HeadMeta = app.HeadMeta(module.PageMeta{Title: s.Name, Description: desc, CanonicalPath: "/system/",
			ImagePath: "/system/card.png?system=" + strconv.FormatInt(id, 10)})
	}
	app.render(ctx, w, http.StatusOK, "system.html", data)
}

// regionSystemLine is one system listed on a region page.
type regionSystemLine struct {
	SystemID int64
	Name     string
	Security float64
	// Trailing-24h activity from the distilled stats, formatted;
	// "0" until collection reaches the system.
	Kills24h string
	Jumps24h string
}

// regionSovLine is one holder in a region's sovereignty
// breakdown: an alliance, a corporation, or a faction, with how
// many of the region's systems it holds.
type regionSovLine struct {
	AllianceID   int64
	AllianceName string
	CorpID       int64
	CorpName     string
	FactionName  string
	SystemsLabel string // "12 systems" / "1 system"
}

// regionSovBreakdownLimit bounds the holders a region page lists.
const regionSovBreakdownLimit = 10

func sovSystemsLabel(n int64) string {
	if n == 1 {
		return "1 system"
	}
	return esi.FormatInt(n) + " systems"
}

// regionHubLine is one top market hub (station or resolved structure)
// in a region, read from market_station_leaderboard.
type regionHubLine struct {
	StationID   int64
	StructureID int64
	Name        string
	OpenOrders  string
	SellValue   string
	BuyValue    string
	OpenValue   string
}

// regionPageView is the /region/ page body.
type regionPageView struct {
	RegionID int64
	State    string // "ready" | "missing"
	Name     string
	Systems  []regionSystemLine
	// How the region's systems split by security band.
	High, Low, Null int
	// Activity is the region-wide distilled block; nil until the
	// collector has figures for the region.
	Activity *placeActivityView
	// Sov is the sovereignty breakdown, largest holders first,
	// bounded by regionSovBreakdownLimit; SovTruncated says
	// whether more holders exist beyond the list.
	Sov          []regionSovLine
	SovTruncated bool
	// TopHubs are the region's busiest trading stations/structures,
	// bounded to 5 rows from market_station_leaderboard.
	TopHubs []regionHubLine
}

// handleRegionPage renders one region's SDE record: its systems.
func (app *Application) handleRegionPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("region"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data.Region = app.loadRegionView(ctx, id)
	if v := data.Region; v != nil && v.State == "ready" {
		data.HeadMeta = app.HeadMeta(module.PageMeta{
			Title:         v.Name,
			Description:   v.Name + ": its systems, security and activity across the region. EveSynapse EVE Online universe data.",
			CanonicalPath: "/region/",
			ImagePath:     "/region/card.png?region=" + strconv.FormatInt(id, 10),
		})
	}
	app.render(ctx, w, http.StatusOK, "region.html", data)
}

// loadRegionView builds the region page from the SDE tables.
func (app *Application) loadRegionView(ctx context.Context, id int64) *regionPageView {
	view := &regionPageView{RegionID: id, State: "missing"}
	region, err := app.queries.GetSDERegion(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("region page: read region %d: %v", id, err)
		}
		return view
	}
	view.State = "ready"
	view.Name = region.Name
	systems, err := app.queries.ListRegionSystemsWithActivity(ctx, id)
	if err != nil {
		logging.Errorf("region page: list systems for region %d: %v", id, err)
		return view
	}
	for _, sys := range systems {
		view.Systems = append(view.Systems, regionSystemLine{
			SystemID: sys.SystemID, Name: sys.Name, Security: sys.Security,
			Kills24h: esi.FormatInt(sys.ShipKills24h), Jumps24h: esi.FormatInt(sys.Jumps24h),
		})
		switch _, tier := secRound(sys.Security); {
		case tier >= 5:
			view.High++
		case tier >= 1:
			view.Low++
		default:
			view.Null++
		}
	}

	if stats, aerr := app.queries.GetRegionActivityStats(ctx, id); aerr == nil {
		view.Activity = placeActivityViewOf(
			stats.ShipKills1h, stats.PodKills1h, stats.NpcKills1h, stats.Jumps1h,
			stats.ShipKills24h, stats.PodKills24h, stats.NpcKills24h, stats.Jumps24h,
			stats.ShipKillsDay, stats.PodKillsDay, stats.NpcKillsDay, stats.JumpsDay,
			stats.HoursCovered)
	} else if !errors.Is(aerr, pgx.ErrNoRows) {
		logging.Errorf("region page: read activity for region %d: %v", id, aerr)
	}

	holders, herr := app.queries.ListRegionSovereigntyBreakdown(ctx, db.ListRegionSovereigntyBreakdownParams{
		RegionID: id, Lim: regionSovBreakdownLimit + 1,
	})
	if herr != nil {
		logging.Errorf("region page: sovereignty breakdown for region %d: %v", id, herr)
		return view
	}
	if len(holders) > regionSovBreakdownLimit {
		view.SovTruncated = true
		holders = holders[:regionSovBreakdownLimit]
	}
	for _, h := range holders {
		line := regionSovLine{SystemsLabel: sovSystemsLabel(h.Systems)}
		switch {
		case h.AllianceID > 0:
			line.AllianceID = h.AllianceID
			line.AllianceName = app.allianceDisplayName(ctx, h.AllianceID)
		case h.CorporationID > 0:
			line.CorpID = h.CorporationID
			line.CorpName = app.corpDisplayName(ctx, h.CorporationID)
		case h.FactionID > 0:
			line.FactionName = h.FactionName
			if line.FactionName == "" {
				line.FactionName = fmt.Sprintf("Faction #%d", h.FactionID)
			}
		default:
			continue
		}
		view.Sov = append(view.Sov, line)
	}

	if hubs, lberr := app.queries.ListMarketStationLeaderboardByValue(ctx, db.ListMarketStationLeaderboardByValueParams{
		RegionIds: []int64{id}, RowLimit: 5,
	}); lberr == nil {
		for _, h := range hubs {
			if h.OpenOrders <= 0 {
				continue
			}
			line := regionHubLine{
				OpenOrders: esi.FormatInt(h.OpenOrders),
				SellValue:  iskCompact(h.SellValue),
				BuyValue:   iskCompact(h.BuyValue),
				OpenValue:  iskCompact(h.OpenValue),
			}
			if isStructureID(h.LocationID) {
				if sn, serr := app.queries.GetStructureName(ctx, h.LocationID); serr == nil && sn.Name != "" {
					line.Name = sn.Name
					if app.structureLinkable(ctx, h.LocationID) {
						line.StructureID = h.LocationID
					}
				} else {
					line.Name = fmt.Sprintf("Player structure #%d", h.LocationID)
				}
			} else if st, serr := app.queries.GetSDEStation(ctx, h.LocationID); serr == nil && st.Name != "" {
				line.StationID = h.LocationID
				line.Name = st.Name
			} else {
				line.Name = fmt.Sprintf("Station #%d", h.LocationID)
			}
			view.TopHubs = append(view.TopHubs, line)
		}
	} else {
		logging.Errorf("region page: top hubs for region %d: %v", id, lberr)
	}
	return view
}

// handleStationPage renders one NPC station's SDE record.
func (app *Application) handleStationPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("station"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	data.Station = app.loadStationView(ctx, id)
	if v := data.Station; v != nil && v.State == "ready" {
		data.HeadMeta = app.HeadMeta(module.PageMeta{
			Title:         v.Name,
			Description:   v.Name + ": station services, market and activity. EveSynapse EVE Online universe data.",
			CanonicalPath: "/station/",
		})
	}
	app.render(ctx, w, http.StatusOK, "station.html", data)
}

// loadSystemView builds the render model for a system page from
// the SDE tables and stored activity/industry/market summaries. Cache-only.
func (app *Application) loadSystemView(ctx context.Context, id int64) *systemPageView {
	view := &systemPageView{SystemID: id, State: "missing"}

	sys, err := app.queries.GetSDESystemDetail(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("system page: read system %d: %v", id, err)
		}
		return view
	}

	view.State = "ready"
	view.Name = sys.Name
	view.Security = sys.Security
	view.SecurityBand = securityBandLabel(sys.RegionID, sys.Security)
	view.ConstellationID = sys.ConstellationID
	view.RegionID = sys.RegionID
	if sys.ConstellationID > 0 {
		if c, cerr := app.queries.GetSDEConstellation(ctx, sys.ConstellationID); cerr == nil {
			view.Constellation = c.Name
		}
	}
	if region, rerr := app.queries.GetSDERegion(ctx, sys.RegionID); rerr == nil {
		view.Region = region.Name
	}

	if neighbors, nerr := app.queries.ListSDESystemNeighbors(ctx, id); nerr == nil {
		for _, n := range neighbors {
			view.Neighbors = append(view.Neighbors, systemNeighborLine{
				SystemID:    n.SystemID,
				Name:        n.Name,
				Security:    n.Security,
				RegionID:    n.RegionID,
				Region:      n.RegionName,
				CrossRegion: n.RegionID > 0 && n.RegionID != sys.RegionID,
			})
		}
	} else {
		logging.Errorf("system page: neighbors for system %d: %v", id, nerr)
	}

	view.CostIndices, view.CostIndicesAge = app.loadSystemCostIndices(ctx, id)

	var totalOrders int64
	var totalValue float64
	view.Stations, view.HasStationOwner, view.HasStationLP, view.HasStationMkt, totalOrders, totalValue = app.loadSystemStationLines(ctx, id, sys.RegionID, 0)
	if totalOrders > 0 {
		view.MarketOrders = esi.FormatInt(totalOrders)
	}
	if totalValue > 0 {
		view.MarketValue = iskCompact(totalValue)
	}

	if stats, aerr := app.queries.GetSystemActivityStats(ctx, id); aerr == nil {
		view.Activity = placeActivityViewOf(
			stats.ShipKills1h, stats.PodKills1h, stats.NpcKills1h, stats.Jumps1h,
			stats.ShipKills24h, stats.PodKills24h, stats.NpcKills24h, stats.Jumps24h,
			stats.ShipKillsDay, stats.PodKillsDay, stats.NpcKillsDay, stats.JumpsDay,
			stats.HoursCovered)
	} else if !errors.Is(aerr, pgx.ErrNoRows) {
		logging.Errorf("system page: read activity for system %d: %v", id, aerr)
	}

	if sov, verr := app.queries.GetSystemSovereignty(ctx, id); verr == nil {
		switch {
		case sov.AllianceID > 0:
			view.SovAllianceID = sov.AllianceID
			view.SovAllianceName = app.allianceDisplayName(ctx, sov.AllianceID)
		case sov.CorporationID > 0:
			view.SovCorpID = sov.CorporationID
			view.SovCorpName = app.corpDisplayName(ctx, sov.CorporationID)
		case sov.FactionID > 0:
			view.SovFactionName = sov.FactionName
			if view.SovFactionName == "" {
				view.SovFactionName = fmt.Sprintf("Faction #%d", sov.FactionID)
			}
		}
	} else if !errors.Is(verr, pgx.ErrNoRows) {
		logging.Errorf("system page: read sovereignty for system %d: %v", id, verr)
	}

	names := app.newKillNames(ctx)
	now := time.Now().UTC()
	stream, kerr := app.queries.ListKillsBySystem(ctx, db.ListKillsBySystemParams{
		SystemID: id, BeforeTime: now.Add(time.Hour), BeforeID: 1 << 62, MaxRows: systemKillsFetch,
	})
	if kerr != nil {
		logging.Errorf("system page: recent kills for system %d: %v", id, kerr)
	} else {
		offered := make([]systemKill, len(stream))
		for i, k := range stream {
			offered[i] = systemKill{kill: k}
		}
		// A first-party kill source joins here when one exists:
		// its kills are offered as their own source and win the
		// merge below against the stream's row of the same kill.
		for _, k := range mergeSystemKills(systemKillsShown, offered) {
			view.Kills = append(view.Kills, names.row(k))
		}
		if camp := app.mapSystemCamp(ctx, names, id, now, stream); camp != nil {
			view.Camp = systemCampViewOf(camp, now)
		}
	}
	view.Reports = app.systemIntelReports(ctx, names, id)
	return view
}

const (
	// systemKillsShown is how many of a system's most recent
	// kills its page lists.
	systemKillsShown = 5
	// systemKillsFetch is how deep each kill source is read for
	// the merge: deep enough that duplicates between sources
	// cannot push a shown kill out, and the depth the map card
	// already reads for one system.
	systemKillsFetch = 40
	// systemReportsMax bounds the intel reports a system page
	// lists across every channel its reader can access.
	systemReportsMax = 10
)

// systemKill is one kill offered to a system page by one source:
// the killboard's ingested stream today, first-party kill data
// when EveSynapse has its own.
type systemKill struct {
	kill db.Kill
	// firstParty marks EveSynapse's own record of the kill. On a
	// duplicate it is the row the page stands behind.
	firstParty bool
}

// mergeSystemKills folds every source's kills into one list,
// newest first (killmail time, then id, the killboard's own
// order), at most limit long. A killmail offered by more than
// one source appears once: the first-party row wins; between
// rows of the same standing the first source to offer it keeps
// it.
func mergeSystemKills(limit int, sources ...[]systemKill) []db.Kill {
	byID := map[int64]db.Kill{}
	party := map[int64]bool{}
	for _, src := range sources {
		for _, sk := range src {
			id := sk.kill.KillmailID
			if _, seen := byID[id]; !seen || (sk.firstParty && !party[id]) {
				byID[id] = sk.kill
				party[id] = sk.firstParty
			}
		}
	}
	out := make([]db.Kill, 0, len(byID))
	for _, k := range byID {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].KillmailTime.Equal(out[j].KillmailTime) {
			return out[i].KillmailTime.After(out[j].KillmailTime)
		}
		return out[i].KillmailID > out[j].KillmailID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// systemCampViewOf renders the map card's camp for the page: the
// flag's line and its mouseover detail, from the same facts the
// card shows (map_system.go).
func systemCampViewOf(c *mapSystemCamp, now time.Time) *systemCampView {
	v := &systemCampView{
		Group: c.Group, Href: c.Href, Kills: c.Kills, Pilots: c.Pilots,
		SinceText: ageText(now, time.Unix(c.Since, 0).UTC()),
		Celestial: c.Celestial,
	}
	ships := make([]string, len(c.Ships))
	for i, s := range c.Ships {
		ships[i] = fmt.Sprintf("%s ×%d", s.Name, s.N)
	}
	since := time.Unix(c.Since, 0).UTC().Format("15:04")
	place := ""
	if c.Celestial != "" {
		place = " on the " + c.Celestial
	}
	switch {
	case c.Group != "" && len(ships) > 0:
		v.Tip = fmt.Sprintf("Gate camp by %s%s: %d kills in the last hour (first at %s EVE), %d pilots. Flying %s.",
			c.Group, place, c.Kills, since, c.Pilots, strings.Join(ships, ", "))
	case c.Group != "":
		v.Tip = fmt.Sprintf("Gate camp by %s%s: %d kills in the last hour (first at %s EVE), %d pilots.",
			c.Group, place, c.Kills, since, c.Pilots)
	default:
		v.Tip = fmt.Sprintf("Gate camp%s: %d kills in the last hour (first at %s EVE), %d pilots.",
			place, c.Kills, since, c.Pilots)
	}
	if c.Spread {
		v.Tip += " Kills are spread across the system."
	}
	if len(c.Crew) > 0 {
		v.Tip += " Recurring crew: " + strings.Join(c.Crew, ", ") + "."
	}
	return v
}

// systemIntelReports lists the intel reported about a system in
// the channels the page's reader can access -- the channels'
// own access check (accessibleChannels over the reader's intel
// identity), never a second one. A signed-out reader has no
// identity and sees none.
//
// Gate readings are bilateral, so the list holds the system's
// own reports and the gate-linked ones filed under the far
// system whose reading names this system as its gate, merged
// newest first under the same page bound. A gate-linked clear
// is phrased from this side: the anchor system named, its
// side stated.
func (app *Application) systemIntelReports(ctx context.Context, names *killNames, systemID int64) []systemReportGroup {
	id := app.intelIdentity(ctx)
	chans := app.accessibleChannels(ctx, id)
	if len(chans) == 0 {
		return nil
	}
	ids := make([]int64, len(chans))
	nameOf := make(map[int64]string, len(chans))
	for i, c := range chans {
		ids[i] = c.ID
		nameOf[c.ID] = c.Name
	}
	rows, err := app.queries.ListIntelReportsBySystem(ctx, db.ListIntelReportsBySystemParams{
		ChannelIds: ids, SystemID: systemID, MaxRows: systemReportsMax,
	})
	if err != nil {
		logging.Errorf("system page: intel reports for system %d: %v", systemID, err)
		return nil
	}
	gateRows, err := app.queries.ListIntelReportsByGateSystem(ctx, db.ListIntelReportsByGateSystemParams{
		ChannelIds: ids, SystemID: systemID, MaxRows: systemReportsMax,
	})
	if err != nil {
		logging.Errorf("system page: gate reports for system %d: %v", systemID, err)
	}
	type sysReport struct {
		row db.ListIntelReportsBySystemRow
		far bool // filed under the far system, about this one's gate
	}
	all := make([]sysReport, 0, len(rows)+len(gateRows))
	for _, r := range rows {
		all = append(all, sysReport{row: r})
	}
	for _, r := range gateRows {
		all = append(all, sysReport{row: db.ListIntelReportsBySystemRow(r), far: true})
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].row.SeenAt.Equal(all[j].row.SeenAt) {
			return all[i].row.SeenAt.After(all[j].row.SeenAt)
		}
		return all[i].row.ID > all[j].row.ID
	})
	if len(all) > systemReportsMax {
		all = all[:systemReportsMax]
	}
	now := time.Now()
	var groups []systemReportGroup
	at := map[int64]int{}
	for _, sr := range all {
		r := sr.row
		rv := reportView{ID: r.ID, Channel: r.ChannelID, SystemID: r.SystemID, Reporter: r.Reporter, Text: r.Text,
			Hostiles: r.Hostiles, Clear: r.Clear, ScanID: r.ScanID, Source: r.Source, At: r.SeenAt.Unix(), Time: r.SeenAt,
			Ago: ageText(now, r.SeenAt), Mine: r.AuthorUserID == id.userID, NoDoors: true}
		sys := names.system(r.SystemID)
		rv.SystemName = sys.Name
		rv.SecText, rv.SecTier = secRound(sys.Security)
		applyAnalysis(&rv, r.Kind, r.Analysis, names)
		if sr.far && r.Kind == intelanalyze.KindClear && rv.GateID == systemID {
			// From this side the reading names the anchor
			// system and states its side: "The Teonusude
			// side is clear".
			rv.Text = "The " + rv.SystemName + " side is clear"
		}
		gi, ok := at[r.ChannelID]
		if !ok {
			groups = append(groups, systemReportGroup{ChannelID: r.ChannelID, ChannelName: nameOf[r.ChannelID]})
			gi = len(groups) - 1
			at[r.ChannelID] = gi
		}
		groups[gi].Reports = append(groups[gi].Reports, rv)
	}
	return groups
}

// loadStationView builds the render model for a station page from
// stored SDE, LP store, market leaderboard, industry cost index, and
// system activity tables. Cache-only (zero outbound ESI calls).
func (app *Application) loadStationView(ctx context.Context, id int64) *stationPageView {
	view := &stationPageView{StationID: id, State: "missing"}

	st, err := app.queries.GetSDEStationDetail(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("station page: read station %d: %v", id, err)
		}
		return view
	}

	view.State = "ready"
	view.Name = st.Name
	view.SystemID = st.SystemID
	view.OwnerCorpID = st.CorporationID
	if st.CorporationID > 0 {
		view.OwnerLogoURL = fmt.Sprintf("https://images.evetech.net/corporations/%d/logo?size=128", st.CorporationID)
		if lp, lerr := app.queries.GetLPStoreCorp(ctx, st.CorporationID); lerr == nil {
			if lp.Name != "" {
				view.OwnerCorpName = lp.Name
			}
			if lp.OfferCount > 0 {
				view.LPOfferCount = lp.OfferCount
				view.LPStoreURL = "/market/lp/?corp=" + strconv.FormatInt(st.CorporationID, 10)
			}
		}
		if view.OwnerCorpName == "" {
			if name, ok := app.resolvedCorpName(ctx, st.CorporationID); ok && name != "" {
				view.OwnerCorpName = name
			}
		}
	}

	if sys, serr := app.queries.GetSDESystemDetail(ctx, st.SystemID); serr == nil {
		view.System = sys.Name
		view.Security = sys.Security
		view.SecurityBand = securityBandLabel(sys.RegionID, sys.Security)
		view.HasSecurity = true
		view.ConstellationID = sys.ConstellationID
		view.RegionID = sys.RegionID
		if sys.ConstellationID > 0 {
			if c, cerr := app.queries.GetSDEConstellation(ctx, sys.ConstellationID); cerr == nil {
				view.Constellation = c.Name
			}
		}
		if region, rerr := app.queries.GetSDERegion(ctx, sys.RegionID); rerr == nil {
			view.Region = region.Name
		}
		if lb, lerr := app.queries.GetMarketStationLeaderboardByLocation(ctx, db.GetMarketStationLeaderboardByLocationParams{
			RegionID: sys.RegionID, LocationID: id,
		}); lerr == nil && lb.OpenOrders > 0 {
			view.Market = stationMarketViewOf(lb, time.Now().UTC())
		} else if lerr != nil && !errors.Is(lerr, pgx.ErrNoRows) {
			logging.Errorf("station page: market leaderboard %d: %v", id, lerr)
		}
		view.CostIndices, view.CostIndicesAge = app.loadSystemCostIndices(ctx, st.SystemID)
		if stats, aerr := app.queries.GetSystemActivityStats(ctx, st.SystemID); aerr == nil {
			view.SystemActivity = placeActivityViewOf(
				stats.ShipKills1h, stats.PodKills1h, stats.NpcKills1h, stats.Jumps1h,
				stats.ShipKills24h, stats.PodKills24h, stats.NpcKills24h, stats.Jumps24h,
				stats.ShipKillsDay, stats.PodKillsDay, stats.NpcKillsDay, stats.JumpsDay,
				stats.HoursCovered)
		} else if !errors.Is(aerr, pgx.ErrNoRows) {
			logging.Errorf("station page: system activity %d: %v", st.SystemID, aerr)
		}
		view.OtherStations, view.OtherHasOwner, view.OtherHasLP, view.OtherHasMarket, _, _ = app.loadSystemStationLines(ctx, st.SystemID, sys.RegionID, id)
	}
	return view
}

func securityBandLabel(regionID int64, sec float64) string {
	if regionID >= 11000000 {
		return "Wormhole"
	}
	_, tier := secRound(sec)
	switch {
	case tier >= 5:
		return "High-sec"
	case tier >= 1:
		return "Low-sec"
	default:
		return "Null-sec"
	}
}

var costIndexOrder = []struct {
	key   string
	label string
}{
	{"manufacturing", "Manufacturing"},
	{"reaction", "Reactions"},
	{"invention", "Invention"},
	{"copying", "Copying"},
	{"researching_material_efficiency", "Material efficiency"},
	{"researching_time_efficiency", "Time efficiency"},
}

func (app *Application) loadSystemCostIndices(ctx context.Context, systemID int64) ([]systemCostIndexRow, string) {
	rows, err := app.queries.ListIndustryCostIndicesForSystem(ctx, systemID)
	if err != nil {
		logging.Errorf("place page: cost indices for system %d: %v", systemID, err)
		return nil, ""
	}
	if len(rows) == 0 {
		return nil, ""
	}
	byAct := make(map[string]float64, len(rows))
	var freshest time.Time
	for _, r := range rows {
		byAct[r.Activity] = r.CostIndex
		if r.FetchedAt.After(freshest) {
			freshest = r.FetchedAt
		}
	}
	out := make([]systemCostIndexRow, 0, len(costIndexOrder))
	for _, act := range costIndexOrder {
		v, ok := byAct[act.key]
		if !ok {
			continue
		}
		out = append(out, systemCostIndexRow{
			Label: act.label,
			Pct:   fmt.Sprintf("%.2f%%", v*100),
			Rate:  v,
		})
	}
	age := ""
	if !freshest.IsZero() {
		age = ageText(time.Now().UTC(), freshest)
	}
	return out, age
}

func (app *Application) loadSystemStationLines(ctx context.Context, systemID, regionID, excludeStationID int64) (
	lines []systemStationLine, hasOwner, hasLP, hasMarket bool, totalOrders int64, totalValue float64,
) {
	stations, err := app.queries.ListSDEStationsWithOwnerBySystem(ctx, systemID)
	if err != nil {
		logging.Errorf("place page: list stations for system %d: %v", systemID, err)
		return nil, false, false, false, 0, 0
	}
	if len(stations) == 0 {
		return nil, false, false, false, 0, 0
	}
	stationIDs := make([]int64, 0, len(stations))
	corpIDs := make([]int64, 0, len(stations))
	seenCorp := map[int64]bool{}
	for _, st := range stations {
		if st.StationID == excludeStationID {
			continue
		}
		stationIDs = append(stationIDs, st.StationID)
		if st.CorporationID > 0 && !seenCorp[st.CorporationID] {
			seenCorp[st.CorporationID] = true
			corpIDs = append(corpIDs, st.CorporationID)
		}
	}
	if len(stationIDs) == 0 {
		return nil, false, false, false, 0, 0
	}

	lpByCorp := map[int64]db.ListLPStoreCorpsByIDsRow{}
	if len(corpIDs) > 0 {
		if lpRows, lerr := app.queries.ListLPStoreCorpsByIDs(ctx, corpIDs); lerr == nil {
			for _, r := range lpRows {
				lpByCorp[r.CorporationID] = r
			}
		}
	}

	lbByStation := map[int64]db.ListMarketStationLeaderboardByLocationsRow{}
	if regionID > 0 {
		if lbRows, merr := app.queries.ListMarketStationLeaderboardByLocations(ctx, db.ListMarketStationLeaderboardByLocationsParams{
			RegionID: regionID, LocationIds: stationIDs,
		}); merr == nil {
			for _, r := range lbRows {
				lbByStation[r.LocationID] = r
			}
		}
	}

	for _, st := range stations {
		if st.StationID == excludeStationID {
			continue
		}
		line := systemStationLine{
			StationID:   st.StationID,
			Name:        st.Name,
			OwnerCorpID: st.CorporationID,
		}
		if lp, ok := lpByCorp[st.CorporationID]; ok {
			if lp.Name != "" {
				line.OwnerCorpName = lp.Name
			}
			if lp.OfferCount > 0 {
				line.LPOfferCount = lp.OfferCount
				line.LPStoreURL = "/market/lp/?corp=" + strconv.FormatInt(st.CorporationID, 10)
				hasLP = true
			}
		}
		if line.OwnerCorpName == "" && st.CorporationID > 0 {
			if name, ok := app.resolvedCorpName(ctx, st.CorporationID); ok && name != "" {
				line.OwnerCorpName = name
			}
		}
		if line.OwnerCorpName != "" {
			hasOwner = true
		}
		if lb, ok := lbByStation[st.StationID]; ok && lb.OpenOrders > 0 {
			line.OpenOrders = esi.FormatInt(lb.OpenOrders)
			line.OpenValue = iskCompact(lb.OpenValue)
			totalOrders += lb.OpenOrders
			totalValue += lb.OpenValue
			hasMarket = true
		}
		lines = append(lines, line)
	}
	return lines, hasOwner, hasLP, hasMarket, totalOrders, totalValue
}

func stationMarketViewOf(lb db.MarketStationLeaderboard, now time.Time) *stationMarketView {
	v := &stationMarketView{
		OpenOrders: esi.FormatInt(lb.OpenOrders),
		SellOrders: esi.FormatInt(lb.SellOrders),
		BuyOrders:  esi.FormatInt(lb.BuyOrders),
		OpenValue:  iskCompact(lb.OpenValue),
		SellValue:  iskCompact(lb.SellValue),
		BuyValue:   iskCompact(lb.BuyValue),
	}
	if lb.TradeWorth > 0 {
		v.TradeWorth = iskCompact(lb.TradeWorth)
	}
	if !lb.UpdatedAt.IsZero() {
		v.UpdatedAge = ageText(now, lb.UpdatedAt)
	}
	return v
}

// linkPlace classifies a rendered location title for the name policy:
// an NPC station links to the station page, a solar system to the
// system page, and a player structure to the structure page once there
// is a resolved name or stored context to show. Anything else stays
// plain text, so a link never lands on a page that cannot render.
// Cache-only.
func (app *Application) linkPlace(ctx context.Context, locationID int64, title string) placeRef {
	ref := placeRef{Name: title}
	if locationID <= 0 {
		return ref
	}
	if isStructureID(locationID) {
		if app.structureLinkable(ctx, locationID) {
			ref.StructureID = locationID
		}
		return ref
	}
	if locationID > 1_000_000_000 {
		return ref
	}
	if row, err := app.queries.GetSDEStation(ctx, locationID); err == nil && row.Name != "" {
		ref.StationID = locationID
		return ref
	}
	if row, err := app.queries.GetSDESystem(ctx, locationID); err == nil && row.Name != "" {
		ref.SystemID = locationID
	}
	return ref
}

// linkPlaceMemo is linkPlace with a per-render memo: row-building
// loops that touch the same locations repeatedly (corp orders,
// assets, killmails) resolve each location once instead of
// re-querying the SDE tables per row.
func (app *Application) linkPlaceMemo(ctx context.Context, memo map[int64]placeRef, locationID int64, title string) placeRef {
	if ref, ok := memo[locationID]; ok {
		return ref
	}
	ref := app.linkPlace(ctx, locationID, title)
	memo[locationID] = ref
	return ref
}
