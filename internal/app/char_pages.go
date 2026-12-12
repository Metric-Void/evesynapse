package app

import (
	"context"
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/htmlsanitize"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Shared per-character page plumbing. The Character,
// Fittings and Killmails pages all switch characters the way Assets
// and Skills do; the helpers here keep that logic in one place.
// ---------------------------------------------------------------------------

// pickCharacter resolves the character-switcher state for a
// per-character page: the signed-in user's characters, the active
// one (an explicit ?character= the user owns wins, then the session
// character, then the first linked character), and the switcher
// links pointing at path. A nil slice with a nil error means the
// session carries no user or the user has no characters yet.
func (app *Application) pickCharacter(ctx context.Context, r *http.Request) ([]db.Character, db.Character, []assetCharLink, error) {
	userID := app.userID(ctx)
	if userID == 0 {
		// Dev-login sessions carry no user; nothing to show.
		return nil, db.Character{}, nil, nil
	}

	characters, err := app.userCharacters(ctx, userID)
	if err != nil {
		return nil, db.Character{}, nil, err
	}
	if len(characters) == 0 {
		return nil, db.Character{}, nil, nil
	}

	active := characters[0]
	pick := func(id int64) bool {
		for _, ch := range characters {
			if ch.CharacterID == id {
				active = ch
				return true
			}
		}
		return false
	}
	if want, _ := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64); want != 0 && pick(want) {
		// An explicit pick becomes the session's acting
		// character, so the header switcher and every other
		// page agree on who is being viewed. A hover prefetch
		// renders the pick without moving the pin.
		//
		// A view pick (?view=1) is the exception: notification
		// and briefing links carry it, because following news
		// about a character shows that character's page for
		// this view only, the acting character moves only
		// when the pilot picks one in the switcher.
		if !viewPick(r) {
			app.pinSessionCharacter(ctx, active.CharacterID, active.Name)
		}
	} else if sid := sessionCharID(app.sessions, ctx); sid == 0 || !pick(sid) {
		active = characters[0]
	}

	links := make([]assetCharLink, 0, len(characters))
	for _, ch := range characters {
		links = append(links, assetCharLink{
			ID:     ch.CharacterID,
			Name:   ch.Name,
			Active: ch.CharacterID == active.CharacterID,
			Tags:   ch.Tags,
			Image:  portraitURL(ch.CharacterID, 64),
		})
	}
	return characters, active, links, nil
}

// viewPick reports whether the request views a character without
// acting as them: notification and briefing links carry ?view=1
// beside ?character=, so following news about a pilot never moves
// the session's acting character (see pickCharacter).
func viewPick(r *http.Request) bool {
	return r.URL.Query().Get("view") == "1"
}

// locationTitle renders a station, structure, or solar-system
// location the way the character pages show it: the SDE/cache name
// when known, a "#<id>" fallback otherwise. Player
// structures show the name the worker resolved for them once it
// lands (structures.go); until then the same "#<id>" fallback.
func (app *Application) locationTitle(ctx context.Context, id int64, locType string) string {
	if name, ok := app.esi.CachedPlaceName(ctx, id); ok {
		return name
	}
	switch locType {
	case "station":
		app.notePageWantFromContext(ctx, pageWantPlace, id)
		return fmt.Sprintf("Station #%d", id)
	case "structure":
		if name := app.resolvedStructureTitle(ctx, id); name != "" {
			return name
		}
		// Join the background structure-name queue (when this is
		// a page render) so the name lands without a click.
		app.notePageWantFromContext(ctx, pageWantStructure, id)
		return fmt.Sprintf("Structure #%d", id)
	default:
		app.notePageWantFromContext(ctx, pageWantPlace, id)
		return fmt.Sprintf("System #%d", id)
	}
}

// humanDuration (mirrored by plan.js dur: change both) renders a
// duration compactly for "time remaining"
// labels: "2d 3h", "3h 12m", "45m", "<1m". Non-positive durations
// render "<1m"; callers that care check the sign themselves.
func humanDuration(d time.Duration) string { return humanize.Duration(d) }

// ---------------------------------------------------------------------------
// Character page: live state (location/ship/online), jump fatigue,
// clones and implants for one character, all from snapshots the
// worker keeps warm. Every section degrades independently, exactly
// like the home sheet.
// ---------------------------------------------------------------------------

// jumpCloneView is one jump clone line of the Character page.
type jumpCloneView struct {
	CloneID     int64        // ESI jump_clone_id, targets rename posts
	Num         int          // 1-based position ("Jump Clone 1")
	Name        string       // ESI clone name, "" when unnamed
	CustomName  string       // pilot-given name from clone_names, "" when none
	DisplayName string       // CustomName, else Name, else "Jump Clone N"
	Location    string       // resolved location title
	LocationID  int64        // ESI location id (station or structure)
	LocType     string       // ESI location type ("station", "structure")
	Implants    []implantRow // implants in slot order; empty = no implants
}

// implantRow is one active-implant line; Slot is 1-based (EVE
// implant slots run 1..10, the ESI array is in slot order).
type implantRow struct {
	Slot   int
	Name   string
	TypeID int64
}

// characterView is the Character page body for one character. Each
// section carries its own Known flag so one missing snapshot dims
// only its own block. Loaded is true when any section loaded;
// Warming marks the cold-start case (no snapshots at all yet).
type characterView struct {
	CharacterID   int64
	CharacterName string
	Loaded        bool
	Warming       bool

	// The head's share controls: the Share pilot card dialog (the
	// large public sheet, cards_pilotshare.go) and the owner's
	// link to their public profile.
	Share            *module.ShareCard
	ShareProfileHref string

	// Skills that finished training, as the notification store
	// last announced them: "Mechanics V" entries, oldest first,
	// pre-joined for the banner at the top of the sheet. "" when
	// nothing finished since the last visit.
	TrainedBanner string
	// TrainedEntries is the same news in structured form: the
	// redesigned banner renders each finish with its own
	// quick-add for the next level.
	TrainedEntries []trainedBannerEntry

	// Status (online snapshot).
	OnlineKnown bool
	Online      bool
	LastLogin   string
	LastLogout  string
	Logins      string

	// Location + ship snapshots.
	LocationKnown bool
	SystemName    string
	SystemID      int64 // links the system name to its page
	SystemSec     string
	RegionID      int64
	RegionName    string
	DockedAt      string   // station/structure title, "" when in space
	DockedClean   string   // title with duplicate system name stripped
	DockedRef     placeRef // DockedAt classified for the link policy (station, structure, or plain text)
	ShipKnown     bool
	ShipTypeName  string
	ShipGroupName string
	ShipTypeID    int64
	ShipName      string

	// Fatigue snapshot.
	FatigueKnown bool
	LastJump     string
	FatigueUntil string
	FatigueLeft  string // human remaining, "ready" once expired

	// Implants + clones snapshots.
	ImplantsKnown    bool
	Implants         []implantRow // active implants in slot order
	ClonesKnown      bool
	HomeLocation     string
	LastCloneJump    string
	LastCloneJumpRaw string // RFC3339, for the cooldown math
	JumpClones       []jumpCloneView

	// Identity: name, birthday, security and corporation, from the
	// worker-warmed profile snapshot, so this page, like every other
	//, renders cache-only.
	IdentityKnown         bool
	PortraitURL           string
	CorpID                int64
	CorpName              string
	CorpTicker            string
	AllianceID            int64
	AllianceName          string
	Birthday              string
	SecurityStatus        string
	CharacterTitle        string
	CorpTitle             template.HTML
	AchievementScoreKnown bool
	AchievementScore      string

	// Wallet snapshot.
	WalletKnown bool
	ISK         string

	// Skills + queue snapshots: the full skill sheet now lives
	// here (the standalone /skills/ page redirects). Groups are
	// per-category, heaviest skill first; the queue carries the
	// training/queued state for the 5-box level indicators.
	SkillsKnown     bool
	TotalSP         string
	UnallocatedSP   string
	TotalSPRaw      int64
	UnallocatedRaw  int64
	SkillsCount     int
	LevelVCount     int
	SkillGroups     []skillGroupSection
	SkillSP         map[int64]int64 // raw trained SP per skill
	SkillLevels     map[int64]int   // trained level per skill
	Catalog         []skillCatalogEntry
	QueueKnown      bool
	Training        string // "Skill V, finishes …", "" = not training
	TrainingFinish  string // raw finish, drives the live countdown
	TrainingLeft    string
	TrainingSkillID int64 // skill currently training, 0 when idle
	TrainingLevel   int   // level currently training
	Queue           []skillQueueRow
	CompletesAt     string // finish time of the last queue entry
	QueueEndRaw     string // RFC3339 finish of the last live queue entry

	// Browse (skill catalog from the SDE graph, with plan
	// quick-add forms); BrowseWarming marks the pre-import state.
	Browse        []browseSkillGroup
	BrowseWarming bool
	Plans         []skillPlanSummary

	// Planetary industry summary: colony count plus
	// the soonest extractor expiry, from the colonies + layout
	// snapshots. PINotEnabled marks the recorded scope refusal.
	PIKnown      bool
	PINotEnabled bool
	PIColonies   int
	PIExpired    int
	PISoonest    string // formatted soonest extractor expiry
	PISoonestIn  string // "in 2d 3h" while it is still ahead

	// Attributes snapshot: the five training attributes, the
	// input to every training-speed figure on the page.
	AttrsKnown bool
	Attrs      esi.Attributes

	// State is the redesigned page's view state parsed from
	// the URL (surface, group, selection, filters, staged
	// plan); Overview is the assembled workspace the template
	// renders. Both are built by char_overview.go.
	State    overviewState
	Overview *overviewView
}

// trainedBannerEntry is one finished-training announcement in
// structured form: the skill and level that finished, when, and
// the next level the banner's quick-add stages (0 at level V).
type trainedBannerEntry struct {
	Skill     string
	SkillID   int64  // SDE type id, 0 when the name does not resolve
	Level     string // roman
	LevelNum  int
	When      string // "finished 2h ago"
	NextLevel int    // LevelNum+1, 0 when already at V
	StageHref string // stages NextLevel, built by fillOverview
}

// handleCharacter renders the Character page for one of the
// signed-in user's characters (switchable via ?character=).
func (app *Application) handleCharacter(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)

	_, active, links, err := app.pickCharacter(ctx, r)
	if err != nil {
		logging.Errorf("character: list characters: %v", err)
		data.Error = "Could not load character data; check the server log."
		app.render(ctx, w, http.StatusOK, "character.html", data)
		return
	}
	if links == nil {
		app.render(ctx, w, http.StatusOK, "character.html", data)
		return
	}
	data.CharChars = links

	app.foresightOpened(ctx, app.userID(ctx), foresightSkillsView(active.CharacterID))
	app.applyAccountTheme(ctx, &data.ShellData)
	view := &characterView{CharacterID: active.CharacterID, CharacterName: active.Name}
	view.PortraitURL = portraitURL(active.CharacterID, 128)
	view.Share = pilotShareView(active.CharacterID, active.Name, data.ThemeScheme, data.ThemeVision)
	view.ShareProfileHref = "/pilot/?character=" + strconv.FormatInt(active.CharacterID, 10) + "&view=public"

	// The share dialog shows the public pilot sheet; queue the
	// public record while it is not ready so the sheet resolves
	// instead of serving the fallback image.
	if rec, err := app.queries.GetPilotRecord(ctx, active.CharacterID); err != nil || rec.State != pilotStateReady {
		if werr := app.wantPilot(ctx, active.CharacterID, viewedPriority(ctx)); werr != nil {
			logging.Errorf("character: note pilot want for %d: %v", active.CharacterID, werr)
		}
	}
	view.State = parseOverviewState(r)
	data.CharacterPage = view
	app.fillCharacterView(ctx, active, view)

	app.render(ctx, w, http.StatusOK, "character.html", data)
}

// fillCharacterView loads every Character-page section from the
// snapshot cache. A section whose snapshot can't be produced stays
// dimmed; the rest render.
func (app *Application) fillCharacterView(ctx context.Context, ch db.Character, view *characterView) {
	userID := app.userID(ctx)

	app.fillCharacterStatus(ctx, ch, view)
	app.fillCharacterLocation(ctx, ch, view)
	app.fillCharacterShip(ctx, ch, view)
	app.fillCharacterFatigue(ctx, ch, view)
	app.fillCharacterImplantsAndClones(ctx, ch, view, userID)
	app.fillCharacterIdentity(ctx, ch, view)
	app.fillCharacterWallet(ctx, ch, view)
	trainedByID := app.fillCharacterSkills(ctx, ch, view, userID)
	app.fillCharacterQueue(ctx, ch, view, trainedByID)
	app.fillCharacterTrained(ctx, ch, view, userID)
	app.fillCharacterPI(ctx, ch, view)
	app.fillCharacterAttrs(ctx, ch, view)
	app.fillOverview(ctx, ch, view)
	app.fillCharacterLoaded(ctx, ch, view)
}

// fillCharacterStatus: online state and login history.
func (app *Application) fillCharacterStatus(ctx context.Context, ch db.Character, view *characterView) {
	// Status.
	var online esi.Online
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapOnline, &online) {
		view.OnlineKnown = true
		view.Online = online.Online
		view.LastLogin = formatFinish(online.LastLogin)
		view.LastLogout = formatFinish(online.LastLogout)
		view.Logins = esi.FormatInt(online.Logins)
	}
}

// fillCharacterLocation: the system the character is in and where
// they are docked.
func (app *Application) fillCharacterLocation(ctx context.Context, ch db.Character, view *characterView) {
	// Location.
	var loc esi.Location
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapLocation, &loc) {
		view.LocationKnown = true
		view.SystemName = app.locationTitle(ctx, loc.SolarSystemID, "solar_system")
		if sys, err := app.queries.GetSDESystem(ctx, loc.SolarSystemID); err == nil {
			view.SystemSec = fmt.Sprintf("%.1f", sys.Security)
			// The system name links to its page only while the
			// SDE can render that page; until then it stays text.
			view.SystemID = loc.SolarSystemID
			view.RegionID = sys.RegionID
			if reg, rerr := app.queries.GetSDERegion(ctx, sys.RegionID); rerr == nil && reg.Name != "" {
				view.RegionName = reg.Name
			}
		}
		if loc.StationID > 0 {
			view.DockedAt = app.locationTitle(ctx, loc.StationID, "station")
			view.DockedRef = app.linkPlace(ctx, loc.StationID, view.DockedAt)
		} else if loc.StructureID > 0 {
			view.DockedAt = app.locationTitle(ctx, loc.StructureID, "structure")
			view.DockedRef = app.linkPlace(ctx, loc.StructureID, view.DockedAt)
		}
		if view.DockedAt != "" && view.SystemName != "" {
			trimmed := strings.TrimPrefix(view.DockedAt, view.SystemName+" - ")
			trimmed = strings.TrimPrefix(trimmed, view.SystemName+" ")
			view.DockedClean = trimmed
			view.DockedRef.Name = trimmed
		}
	}
}

// fillCharacterShip: the ship being flown.
func (app *Application) fillCharacterShip(ctx context.Context, ch db.Character, view *characterView) {
	// Ship.
	var ship esi.Ship
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapShip, &ship) {
		view.ShipKnown = true
		view.ShipTypeName = app.typeNameOrID(ctx, ship.ShipTypeID)
		view.ShipTypeID = ship.ShipTypeID
		view.ShipName = ship.ShipName
		if g, err := app.queries.ListTypeGroupNames(ctx, []int64{ship.ShipTypeID}); err == nil && len(g) > 0 {
			view.ShipGroupName = g[0].Name
		}
	}
}

// fillCharacterFatigue: jump fatigue and when it clears.
func (app *Application) fillCharacterFatigue(ctx context.Context, ch db.Character, view *characterView) {
	// Jump fatigue.
	var fatigue esi.Fatigue
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapFatigue, &fatigue) {
		view.FatigueKnown = true
		view.LastJump = formatFinish(fatigue.LastJumpDate)
		view.FatigueUntil = formatFinish(fatigue.JumpFatigueExpireDate)
		if t, err := time.Parse(time.RFC3339, fatigue.JumpFatigueExpireDate); err == nil {
			if left := time.Until(t); left > 0 {
				view.FatigueLeft = humanDuration(left) + " remaining"
			} else {
				view.FatigueLeft = "ready"
			}
		}
	}
}

// fillCharacterImplantsAndClones: the active implants and the jump
// clones with theirs. userID picks whose clone names to show.
func (app *Application) fillCharacterImplantsAndClones(ctx context.Context, ch db.Character, view *characterView, userID int64) {
	// Implants and clones feed one name-resolution pass so implant
	// names come from a single cache lookup.
	var implants esi.Implants
	implantsLoaded := false
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapImplants, &implants) {
		implantsLoaded = true
	}
	var clones esi.Clones
	clonesLoaded := false
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapClones, &clones) {
		clonesLoaded = true
	}

	implantIDs := make([]int64, 0, len(implants))
	implantIDs = append(implantIDs, implants...)
	if clonesLoaded {
		for _, jc := range clones.JumpClones {
			implantIDs = append(implantIDs, jc.Implants...)
		}
	}
	implantNames := app.esi.CachedTypeNames(ctx, implantIDs)
	implantName := func(id int64) string {
		if name, ok := implantNames[id]; ok {
			return name
		}
		return fmt.Sprintf("Type #%d", id)
	}

	if implantsLoaded {
		view.ImplantsKnown = true
		for i, id := range implants {
			view.Implants = append(view.Implants, implantRow{Slot: i + 1, Name: implantName(id), TypeID: id})
		}
	}
	if clonesLoaded {
		view.ClonesKnown = true
		view.HomeLocation = app.locationTitle(ctx, clones.HomeLocation.LocationID, clones.HomeLocation.LocationType)
		view.LastCloneJump = formatFinish(clones.LastCloneJumpDate)
		view.LastCloneJumpRaw = clones.LastCloneJumpDate
		// Pilot-given clone names (ESI has no naming API).
		customNames := map[int64]string{}
		if userID != 0 {
			if rows, err := app.queries.ListCloneNames(ctx, db.ListCloneNamesParams{UserID: userID, CharacterID: ch.CharacterID}); err != nil {
				logging.Errorf("character: clone names for character %d: %v", ch.CharacterID, err)
			} else {
				for _, r := range rows {
					customNames[r.CloneID] = r.CustomName
				}
			}
		}
		for i, jc := range clones.JumpClones {
			jcv := jumpCloneView{
				CloneID:    jc.JumpCloneID,
				Num:        i + 1,
				Name:       jc.Name,
				Location:   app.locationTitle(ctx, jc.LocationID, jc.LocationType),
				LocationID: jc.LocationID,
				LocType:    jc.LocationType,
			}
			if cn, ok := customNames[jc.JumpCloneID]; ok && cn != "" {
				jcv.CustomName = cn
			}
			switch {
			case jcv.CustomName != "":
				jcv.DisplayName = jcv.CustomName
			case jcv.Name != "":
				jcv.DisplayName = jcv.Name
			default:
				jcv.DisplayName = fmt.Sprintf("Jump Clone %d", jcv.Num)
			}
			for i, id := range jc.Implants {
				jcv.Implants = append(jcv.Implants, implantRow{Slot: i + 1, Name: implantName(id), TypeID: id})
			}
			view.JumpClones = append(view.JumpClones, jcv)
		}
	}
}

// fillCharacterIdentity: birthday, security status and corporation.
func (app *Application) fillCharacterIdentity(ctx context.Context, ch db.Character, view *characterView) {
	// Identity: name, birthday, security and corporation, a plain read
	// of the worker-warmed profile snapshot. The corporation name
	// resolves from the cached corp record (warmed by the worker),
	// falling back to the recorded corp id.
	var profile esi.Character
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapProfile, &profile) {
		view.IdentityKnown = true
		if len(profile.Birthday) >= 10 {
			view.Birthday = profile.Birthday[:10]
		}
		view.SecurityStatus = fmt.Sprintf("%.2f", profile.SecurityStatus)
		view.CorpTitle = htmlsanitize.Title(profile.Title)
		if titleID := strings.ToLower(strings.TrimSpace(profile.CharacterTitleID)); titleID != "" {
			if name, err := app.queries.GetSDECharacterTitle(ctx, titleID); err == nil {
				view.CharacterTitle = strings.TrimSpace(name)
			}
		}
		if profile.AchievementScore != nil {
			view.AchievementScoreKnown = true
			view.AchievementScore = esi.FormatInt(*profile.AchievementScore)
		}
		corpID := profile.CorporationID
		if corpID == 0 {
			if mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID); err == nil {
				corpID = mapping.CorporationID
			}
		}
		if corpID > 0 {
			view.CorpID = corpID
			// The worker warms this character's own corp_info
			// snapshot, so the name is a local read; fall back
			// to the recorded id until it lands.
			var info esi.Corporation
			if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpInfo, &info) && info.Name != "" {
				view.CorpName = info.Name
				view.CorpTicker = info.Ticker
			} else {
				view.CorpName = fmt.Sprintf("Corporation #%d", corpID)
			}
		}
		if profile.AllianceID > 0 {
			view.AllianceID = profile.AllianceID
			if name, ok := app.resolvedAllianceName(ctx, profile.AllianceID); ok {
				view.AllianceName = name
			}
		}
	}
}

// fillCharacterWallet: the wallet balance.
func (app *Application) fillCharacterWallet(ctx context.Context, ch db.Character, view *characterView) {
	// Wallet.
	var balance float64
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapWallet, &balance) {
		view.WalletKnown = true
		view.ISK = esi.FormatISK(balance)
	}
}

// fillCharacterSkills: the skill sheet and, for a signed-in user, the
// browse catalog. It returns each trained skill's level, which the
// queue section marks its rows with.
func (app *Application) fillCharacterSkills(ctx context.Context, ch db.Character, view *characterView, userID int64) map[int64]int {
	// Skills: the full sheet (per-category groups) now lives on
	// this page; the builders in char_skills.go do the heavy lifting
	// against a throwaway skillsView, and this block copies the
	// results onto the character view.
	var skills esi.Skills
	trainedByID := map[int64]int{}
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapSkills, &skills) {
		sv := &skillsView{CharacterName: ch.Name, CharacterID: ch.CharacterID}
		app.fillSkillSections(ctx, sv, skills)
		view.SkillsKnown = true
		view.TotalSP = sv.TotalSP
		view.UnallocatedSP = sv.UnallocatedSP
		view.TotalSPRaw = skills.TotalSP
		view.UnallocatedRaw = skills.UnallocatedSP
		view.SkillsCount = sv.SkillsKnown
		view.LevelVCount = sv.LevelVCount
		view.SkillGroups = sv.Groups
		view.SkillSP = sv.SkillSP
		for _, s := range skills.Skills {
			trainedByID[s.SkillID] = s.TrainedSkillLevel
		}
		view.SkillLevels = trainedByID
		// Browse catalog (plan quick-add) rides along when the
		// user is known.
		if userID != 0 {
			bv := &skillsView{CharacterName: ch.Name, CharacterID: ch.CharacterID}
			app.fillBrowse(ctx, bv, ch, skills, userID)
			view.Browse = bv.Browse
			view.BrowseWarming = bv.BrowseWarming
			view.Plans = bv.Plans
			view.Catalog = bv.Catalog
		}
	}
	return trainedByID
}

// fillCharacterQueue: the skill queue and what is training now.
func (app *Application) fillCharacterQueue(ctx context.Context, ch db.Character, view *characterView, trainedByID map[int64]int) {
	// Queue: the live queue's table plus the currently-training
	// line (its first entry; skillqueue_live.go). An empty queue is
	// a valid state: QueueKnown true, Training "". Rows are enriched with trained levels
	// and training/queued state for the 5-box indicators, and the
	// matching group rows get the same markers.
	var queue esi.Skillqueue
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapSkillqueue, &queue) {
		view.QueueKnown = true
		now := time.Now()
		qv := &skillsView{}
		app.fillQueue(ctx, qv, queue, now)
		view.Queue = qv.Queue
		view.Training = qv.Training
		view.CompletesAt = qv.CompletesAt
		queued := map[int64]int{}
		// The levels still to train, per skill, from the live queue.
		pending := pendingLevels{}
		for _, r := range view.Queue {
			pending.add(r.SkillID, r.LevelNum)
		}
		for i := range view.Queue {
			row := &view.Queue[i]
			row.TrainedLvl = max(pending.trainedBelow(row.SkillID, row.LevelNum), trainedByID[row.SkillID])
			if row.Num == 1 {
				row.State = "training"
				view.TrainingSkillID = row.SkillID
				view.TrainingLevel = row.LevelNum
			} else {
				row.State = "queued"
			}
			queued[row.SkillID] = row.LevelNum
		}
		for gi := range view.SkillGroups {
			for si := range view.SkillGroups[gi].Skills {
				sr := &view.SkillGroups[gi].Skills[si]
				// Same lag in the skill list: the level below the
				// lowest one still queued has finished.
				if trained, ok := pending.trained(sr.TypeID); ok {
					sr.TrainedLvl = max(sr.TrainedLvl, trained)
				}
				switch {
				case sr.TypeID == view.TrainingSkillID && view.TrainingSkillID != 0:
					sr.NextState = "training"
					sr.NextLvl = view.TrainingLevel
				case queued[sr.TypeID] > 0:
					sr.NextState = "queued"
					sr.NextLvl = queued[sr.TypeID]
				}
			}
		}
		// The head is live, so it finishes after now (or has no
		// date at all, a paused queue).
		if head := queueHead(queue, now); head != nil {
			if t, err := time.Parse(time.RFC3339, head.FinishDate); err == nil {
				view.TrainingFinish = t.UTC().Format(time.RFC3339)
				view.TrainingLeft = "in " + humanDuration(t.Sub(now))
			}
		}
		if live := liveSkillqueue(queue, now); len(live) > 0 {
			view.QueueEndRaw = live[len(live)-1].FinishDate
		}
	}
}

// trainedBannerWindow is how long a skill notification that was
// just marked read still counts as news on the sheet. Following
// the notification's link marks its kind read during the redirect,
// so the arrival itself would fall outside an unread-only rule.
const trainedBannerWindow = 10 * time.Minute

// fillCharacterTrained: the "trained since your last visit"
// banner. Its rows are the notification store's skill events for
// this pilot: unread ones, plus ones read within the window (the
// click-through that brought the visitor here just marked them).
// The queue view leaves finished entries out on purpose; this is
// where they are announced.
// recentTrainedNotes lists one pilot's current trained-skill
// notifications, oldest first: the banner's entries and the
// dismissal's keys both derive from these.
func (app *Application) recentTrainedNotes(ctx context.Context, userID, charID int64) ([]db.Notification, error) {
	rows, err := app.queries.ListRecentSkillNotifications(ctx, db.ListRecentSkillNotificationsParams{
		UserID: userID, CharacterID: charID, Kind: notifySkill,
		ReadSince: sql.NullTime{Time: time.Now().UTC().Add(-trainedBannerWindow), Valid: true}, RowLimit: 10,
	})
	if err != nil {
		return nil, err
	}
	// Rows arrive newest first; the banner reads in the order the
	// skills finished, so walk them backwards.
	notes := make([]db.Notification, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		notes = append(notes, rows[i])
	}
	return notes, nil
}

func (app *Application) fillCharacterTrained(ctx context.Context, ch db.Character, view *characterView, userID int64) {
	notes, err := app.recentTrainedNotes(ctx, userID, ch.CharacterID)
	if err != nil {
		logging.Errorf("character: trained banner for %d: %v", ch.CharacterID, err)
		return
	}
	titles := make([]string, 0, len(notes))
	for _, n := range notes {
		titles = append(titles, n.Title)
	}
	// A dismissal hides only the entries it covered: skip the
	// dismissed titles, and prune dismissal keys whose
	// notifications are no longer recent. Later finishes still
	// announce, and the click-through window above is untouched.
	dismissed := map[string]bool{}
	if keys, err := app.queries.ListTrainedBannerDismissals(ctx, db.ListTrainedBannerDismissalsParams{
		UserID: userID, CharacterID: ch.CharacterID,
	}); err != nil {
		logging.Errorf("character: trained banner dismissals for %d: %v", ch.CharacterID, err)
	} else if len(keys) > 0 {
		present := map[string]bool{}
		for _, title := range titles {
			present[title] = true
		}
		for _, key := range keys {
			if !present[key] {
				if derr := app.queries.DeleteTrainedBannerDismissal(ctx, db.DeleteTrainedBannerDismissalParams{
					UserID: userID, CharacterID: ch.CharacterID, EntryKey: key,
				}); derr != nil {
					logging.Errorf("character: trained banner prune for %d: %v", ch.CharacterID, derr)
				}
				continue
			}
			dismissed[key] = true
		}
	}
	// The same finish announced twice (re-announced after ageing
	// out) shows once.
	seen := map[string]bool{}
	entries := make([]string, 0, len(titles))
	now := time.Now()
	for _, n := range notes {
		if dismissed[n.Title] {
			continue
		}
		entry, ok := trainedEntry(ch.Name, n.Title)
		if !ok || seen[entry] {
			continue
		}
		seen[entry] = true
		entries = append(entries, entry)
		// The structured twin: skill name and level split back
		// out of the pinned "<skill> <level>" entry, the finish
		// time from the notification's own clock, and the SDE id
		// resolved against the catalog for the quick-add.
		be := trainedBannerEntry{When: "finished " + agoLabel(now.Sub(n.CreatedAt))}
		if j := strings.LastIndexByte(entry, ' '); j > 0 {
			be.Skill = entry[:j]
			be.Level = entry[j+1:]
			be.LevelNum = romanLevelNum(be.Level)
		}
		if be.LevelNum > 0 && be.LevelNum < 5 {
			be.NextLevel = be.LevelNum + 1
		}
		for _, cat := range view.Catalog {
			if cat.Name == be.Skill {
				be.SkillID = cat.TypeID
				break
			}
		}
		view.TrainedEntries = append(view.TrainedEntries, be)
	}
	view.TrainedBanner = strings.Join(entries, " · ")
}

// agoLabel renders how long ago a finish landed, the banner's
// "(finished 2h ago)" phrasing: "just now" inside a minute.
func agoLabel(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return humanDuration(d) + " ago"
}

// romanLevelNum reads a roman skill level (I..V) back to its
// number; 0 for anything else.
func romanLevelNum(s string) int {
	switch s {
	case "I":
		return 1
	case "II":
		return 2
	case "III":
		return 3
	case "IV":
		return 4
	case "V":
		return 5
	}
	return 0
}

// trainedEntry reads one skill notification's title, in the
// producer's pinned format "<char> finished training <skill>
// <level>" (notifySkillEvents), and returns the banner's
// "<skill> <level>". Anything else is not a skill event's title.
func trainedEntry(charName, title string) (string, bool) {
	rest, ok := strings.CutPrefix(title, charName+" finished training ")
	if !ok {
		return "", false
	}
	// The remainder is "<skill> <level>": the skill may contain
	// spaces, the level never does.
	i := strings.LastIndexByte(rest, ' ')
	if i <= 0 || i == len(rest)-1 {
		return "", false
	}
	switch rest[i+1:] {
	case "I", "II", "III", "IV", "V":
		return rest, true
	}
	return "", false
}

// fillCharacterAttrs: the character's five training attributes,
// the input to the page's training-speed figures.
func (app *Application) fillCharacterAttrs(ctx context.Context, ch db.Character, view *characterView) {
	var attrs esi.Attributes
	if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapAttributes, &attrs) {
		view.AttrsKnown = true
		view.Attrs = attrs
	}
}

// fillCharacterPI: the planetary industry summary.
func (app *Application) fillCharacterPI(ctx context.Context, ch db.Character, view *characterView) {
	// Planetary industry summary: colonies + soonest extractor
	// expiry from the PI snapshots (worker-warmed; the section
	// links to the full colonies page).
	pi := app.characterPISummary(ctx, ch)
	view.PIKnown = pi.Known
	view.PINotEnabled = pi.NotEnabled
	view.PIColonies = pi.Colonies
	view.PIExpired = pi.Expired
	if pi.SoonestOK {
		view.PISoonest = formatFinish(pi.Soonest.UTC().Format(time.RFC3339))
		if left := time.Until(pi.Soonest); left > 0 {
			view.PISoonestIn = "in " + humanDuration(left)
		}
	}
}

// fillCharacterLoaded: whether any section produced data and, when
// none did, whether that is because the worker is still warming
// this character.
func (app *Application) fillCharacterLoaded(ctx context.Context, ch db.Character, view *characterView) {
	view.Loaded = view.OnlineKnown || view.LocationKnown || view.ShipKnown ||
		view.FatigueKnown || view.ImplantsKnown || view.ClonesKnown ||
		view.IdentityKnown || view.WalletKnown || view.SkillsKnown || view.QueueKnown ||
		view.PIKnown || view.PINotEnabled
	if !view.Loaded {
		// No section produced data: cold start (worker still
		// importing this character's live-state snapshots) gets
		// the warming copy, anything else the generic note.
		sectionKinds := map[string]bool{
			esi.SnapLocation: true, esi.SnapShip: true, esi.SnapOnline: true,
			esi.SnapClones: true, esi.SnapImplants: true, esi.SnapFatigue: true,
			esi.SnapProfile: true, esi.SnapWallet: true, esi.SnapSkills: true,
			esi.SnapSkillqueue: true,
		}
		if snaps, err := app.queries.ListSnapshotMetaByCharacter(ctx, ch.CharacterID); err == nil {
			any := false
			for _, snap := range snaps {
				if sectionKinds[snap.Kind] {
					any = true
					break
				}
			}
			view.Warming = !any
		}
	}
}

// typeNameOrID resolves one type ID from the local caches, falling
// back to the "Type #<id>" placeholder.
func (app *Application) typeNameOrID(ctx context.Context, id int64) string {
	if name := app.esi.CachedTypeName(ctx, id); name != "" {
		return name
	}
	// A type the SDE lacks can still be named by its ESI type
	// payload; on a page that becomes a current-page want.
	app.notePageWantFromContext(ctx, pageWantTypeDescription, id)
	return fmt.Sprintf("Type #%d", id)
}

// ---------------------------------------------------------------------------
// Clone renaming: ESI exposes no custom clone names, so the sheet
// stores pilot-given labels in clone_names (keyed by the ESI
// jump_clone_id). An empty name clears the stored label.
// ---------------------------------------------------------------------------

// handleCloneRename stores or clears a pilot-given name for one of
// the signed-in user's jump clones, then returns to the character
// sheet's clones section.
func (app *Application) handleCloneRename(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/character/", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	cloneID, _ := strconv.ParseInt(r.FormValue("clone"), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}

	// The clone must belong to a character this user owns.
	owned := false
	if characters, err := app.queries.ListCharactersByUser(ctx, userID); err == nil {
		for _, ch := range characters {
			if ch.CharacterID == characterID {
				owned = true
				break
			}
		}
	} else {
		logging.Errorf("character: rename clone list characters for user %d: %v", userID, err)
	}
	back := fmt.Sprintf("/character/?character=%d&surface=clones&clone=%d", characterID, cloneID)
	if !owned || characterID == 0 || cloneID == 0 {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	if name == "" {
		if err := app.queries.DeleteCloneName(ctx, db.DeleteCloneNameParams{
			UserID: userID, CharacterID: characterID, CloneID: cloneID,
		}); err != nil {
			logging.Errorf("character: delete clone name: %v", err)
		}
	} else if err := app.queries.UpsertCloneName(ctx, db.UpsertCloneNameParams{
		UserID: userID, CharacterID: characterID, CloneID: cloneID, CustomName: name,
	}); err != nil {
		logging.Errorf("character: upsert clone name: %v", err)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
