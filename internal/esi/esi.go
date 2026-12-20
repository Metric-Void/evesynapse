// Package esi is EveSynapse's ESI client: the HTTP layer for CCP's
// ESI API, the per-character snapshot cache (raw ESI payloads stored
// in character_snapshots, served inside ESI's own cache window), and
// the type/group/place name-resolution caches the page handlers read
// from.
//
// The two-tier name-resolution design lives here intact: a network
// tier (ResolveTypeNames, ResolveTypeGroups, ResolveGroupNames,
// PlaceName) that fetches and caches what the local caches lack,
// capped per call, and a cache-only tier (CachedTypeNames,
// CachedTypeGroups, CachedGroupNames, CachedPlaceName) that never
// touches the network, so page renders can never block on ESI.
//
// "Local" now means, in order: the in-process maps, the SDE static
// data tables (sde_types/sde_groups/sde_stations/sde_systems, the
// app's local copy of CCP's data dump, the primary source), then
// the type_names drip-feed table. The network tier still exists
// below all three for anything the SDE lacks (notably
// player-structure names).
//
// The client performs no account logic of its own: turning a
// character row into a usable access token is the caller's job,
// injected at construction (see TokenFunc), so this package never
// imports the web application that hosts it.
package esi

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/memsize"

	// json is goccy/go-json under the standard library's name: it
	// decodes and encodes this package's ESI payloads faster than
	// encoding/json with identical results (TestDecoderParity in
	// decode_parity_test.go).
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
)

// ESI is at https://esi.evetech.net; every request carries a
// descriptive User-Agent (CCP asks third parties to identify
// themselves).
const (
	baseURL = "https://esi.evetech.net"
	// defaultUserAgent identifies a client nobody told its build
	// (tests, mostly). The app sets the real one with SetUserAgent.
	defaultUserAgent = "EveSynapse (+https://github.com/natemsz/evesynapse)"
	// compatibilityDate pins the ESI response shapes every request
	// asks for. CCP replaced versioned routes with compatibility
	// dates: versionless paths plus this header. Bumping it is one
	// line here, plus a pass over the response handling to verify
	// the shapes still match.
	compatibilityDate = "2026-11-01"
)

// SetBulkHTTPClient installs the HTTP client bulk reads
// (FetchRawLong) ride: the same tuned transport as the shared
// client, with the long bulk deadline (see NewBulkHTTPClient).
// Without one, bulk reads ride the shared client and its fast
// deadline. Call it once, before the client is used.
func (c *Client) SetBulkHTTPClient(client *http.Client) {
	c.bulkHTTP = client
}

// bulkClient is the HTTP client a bulk read rides: the installed
// bulk client, or the shared one when none was installed.
func (c *Client) bulkClient() *http.Client {
	if c.bulkHTTP != nil {
		return c.bulkHTTP
	}
	return c.http
}

// SetHistoryHTTPClient installs the HTTP client market history reads
// ride (NewHistoryHTTPClient). Without one they use the shared client.
func (c *Client) SetHistoryHTTPClient(client *http.Client) {
	c.historyHTTP = client
}

// SetUserAgent sets the User-Agent sent with every ESI request.
// CCP asks third-party applications to say what they are and how
// to reach whoever runs them, so that a misbehaving client gets a
// message rather than a block. Call it once, before the client is
// used.
func (c *Client) SetUserAgent(ua string) {
	if ua = strings.TrimSpace(ua); ua != "" {
		c.ua = ua
	}
}

func (c *Client) userAgent() string {
	if c.ua != "" {
		return c.ua
	}
	return defaultUserAgent
}

// Snapshot kinds stored in character_snapshots.
const (
	SnapSkills     = "skills"
	SnapStandings  = "standings"
	SnapSkillqueue = "skillqueue"
	SnapWallet     = "wallet"
	SnapAssets     = "assets"

	// SnapProfile is the public character record (name, birthday,
	// security status, corporation) warmed like every other snapshot so
	// no page ever fetches identity live at render. The endpoint is
	// public, so the payload needs no token; it is still stored per
	// character like the other kinds.
	SnapProfile = "profile"

	// Character: live-state endpoints.
	SnapLocation  = "location"
	SnapShip      = "ship"
	SnapOnline    = "online"
	SnapClones    = "clones"
	SnapImplants  = "implants"
	SnapFittings  = "fittings"
	SnapFatigue   = "fatigue"
	SnapKillmails = "killmails" // recent list (id+hash pairs); details live in killmail_details

	// Corporation: corporation endpoints,
	// stored per viewing character (the character whose token
	// fetched them, against that character's corporation) under
	// corp_* kinds. Journal/transaction kinds are per wallet
	// division: corp_journal_1..7 and corp_txns_1..7 (see
	// CorpJournalKind / CorpTxnsKind).
	SnapCorpInfo           = "corp_info" // GET /corporations/{id}/ (public payload)
	SnapCorpMembers        = "corp_members"
	SnapCorpMemberTracking = "corp_membertracking"
	SnapCorpWallets        = "corp_wallets"
	SnapCorpOrders         = "corp_orders"
	SnapCorpAssets         = "corp_assets"
	SnapCorpDivisions      = "corp_divisions"
	SnapCorpStructures     = "corp_structures"
	SnapCorpContracts      = "corp_contracts"     // the corporation's contracts; items warm into contract_details
	SnapCorpIndustryJobs   = "corp_industry_jobs" // all pages, including completed jobs
	SnapCorpKillmails      = "corp_killmails"     // recent list (id+hash pairs); details share killmail_details

	// Snapshot-kind prefixes for the per-division wallet kinds.
	SnapCorpJournalPrefix = "corp_journal_"
	SnapCorpTxnsPrefix    = "corp_txns_"

	// Economy: character economy
	// endpoints. Journal/transactions are bounded recent windows
	// the worker merges (see fetchJournalWindow/fetchTxnsWindow);
	// contract *items* are not a snapshot at all, they warm into
	// the contract_details table (schema 006), like killmail
	// details.
	SnapWalletJournal = "wallet_journal"
	SnapWalletTxns    = "wallet_txns"
	SnapOrders        = "orders"
	SnapOrdersHistory = "orders_history"
	SnapContracts     = "contracts"
	SnapIndustryJobs  = "industry_jobs"
	SnapBlueprints    = "blueprints"
	SnapMining        = "mining"
	// GET /characters/{id}/loyalty/points/: every corporation's LP
	// balance in one call, cached an hour (schema 114).
	SnapLoyalty = "loyalty_points"

	// Planetary industry: the colonies list, plus one
	// layout snapshot per planet keyed by planet id in the kind
	// (planet_layout_<planet id>), the same suffix keying the
	// corporation wallet divisions use (corp_journal_3).
	SnapPlanets            = "planets"
	SnapPlanetLayoutPrefix = "planet_layout_"

	// Mail: the header list (ESI's 50 most recent), the
	// label set with per-label and total unread counts, the
	// character's mailing lists, and one body snapshot per mail
	// keyed by mail id (mail_body_<mail id>). Mail bodies are
	// immutable once delivered: the worker warms each once.
	SnapMail           = "mail"
	SnapMailLabels     = "mail_labels"
	SnapMailLists      = "mail_lists"
	SnapMailBodyPrefix = "mail_body_"

	// Calendar + contacts: event summaries (the next
	// 50 chronological from now), one detail snapshot and one
	// attendee-list snapshot per event (suffix-keyed like the
	// planet layouts), and the character's contact list.
	SnapCalendar            = "calendar"
	SnapCalendarEventPrefix = "calendar_event_"
	SnapCalendarAttPrefix   = "calendar_attendees_"
	SnapContacts            = "contacts"

	// The corporation roles the character holds (Director and the
	// rest). The ops calendar reads them to decide who may create
	// an op.
	SnapCorpRoles = "corp_roles"

	// Skill plans: the character's five attributes,
	// warmed alongside the skills snapshots, the plan engine
	// times every step against these, so the plans pages must
	// read them from the cache like everything else.
	SnapAttributes = "attributes"
)

// Global snapshot kinds stored in global_snapshots (schema 007):
// the Intel pages' data. Everything here is public
// ESI data, no character token, so it lives in a global store
// rather than the per-character snapshot table. War *details*
// are not a global snapshot; they warm into the war_details
// table like killmail details (see the worker).
const (
	GlobalStatus     = "status"     // GET /status/
	GlobalWars       = "wars"       // GET /wars/ (war ID list)
	GlobalIncursions = "incursions" // GET /incursions/
	GlobalFWSystems  = "fw_systems" // GET /fw/systems/
	GlobalFWStats    = "fw_stats"   // GET /fw/stats/
	GlobalFactions   = "factions"   // from the static data (sde_factions)
	// The map's live layers (schema 073): the last hour's kills
	// and jumps per system, and who holds each null-sec system.
	GlobalSystemKills = "system_kills" // GET /universe/system_kills/
	GlobalSystemJumps = "system_jumps" // GET /universe/system_jumps/
	GlobalSovMap      = "sov_map"      // GET /sovereignty/systems/
	// Live sovereignty contests (the sovereignty tracker).
	GlobalSovCampaigns = "sov_campaigns" // GET /sovereignty/campaigns/
	// CCP's per-route health (GET /meta/status/), holding only
	// the routes CCP does not report as OK. The generic fetch
	// stores payloads whole, so this kind has its own writer
	// (FetchAndStoreRouteStatus) and no globalSnapshotPath entry.
	GlobalRouteStatus = "route_status"
)

// CorpJournalKind is the snapshot kind holding wallet division d's
// journal (d in 1..7).
func CorpJournalKind(division int64) string {
	return SnapCorpJournalPrefix + strconv.FormatInt(division, 10)
}

// CorpTxnsKind is the snapshot kind holding wallet division d's
// transactions (d in 1..7).
func CorpTxnsKind(division int64) string {
	return SnapCorpTxnsPrefix + strconv.FormatInt(division, 10)
}

// PlanetLayoutKind is the snapshot kind holding one planet's
// colony layout (the planet id keying the layout endpoint).
func PlanetLayoutKind(planetID int64) string {
	return SnapPlanetLayoutPrefix + strconv.FormatInt(planetID, 10)
}

// PlanetLayoutPlanetID extracts the planet id from a planet-layout
// snapshot kind; ok=false for any other kind.
func PlanetLayoutPlanetID(kind string) (int64, bool) {
	return kindSuffixID(kind, SnapPlanetLayoutPrefix)
}

// MailBodyKind is the snapshot kind holding one mail's body.
func MailBodyKind(mailID int64) string {
	return SnapMailBodyPrefix + strconv.FormatInt(mailID, 10)
}

// CalendarEventKind is the snapshot kind holding one calendar
// event's detail.
func CalendarEventKind(eventID int64) string {
	return SnapCalendarEventPrefix + strconv.FormatInt(eventID, 10)
}

// CalendarAttendeesKind is the snapshot kind holding one calendar
// event's attendee list.
func CalendarAttendeesKind(eventID int64) string {
	return SnapCalendarAttPrefix + strconv.FormatInt(eventID, 10)
}

// kindSuffixID parses the trailing integer of a suffix-keyed
// snapshot kind ("planet_layout_40123456" → 40123456); anything
// without a positive trailing integer is not a keyed kind.
func kindSuffixID(kind, prefix string) (int64, bool) {
	if !strings.HasPrefix(kind, prefix) {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(kind, prefix), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// ErrErrorLimit marks ESI's error-limit responses (420/429): callers
// (notably the worker) should back off rather than keep hammering.
var ErrErrorLimit = errors.New("ESI error limit")

// StatusError is a non-200 ESI response that isn't the error limit:
// the worker distinguishes 403 (an in-game role or a scope the
// character hasn't granted) from other failures so role-gated
// corporation endpoints can record a "role missing" state instead
// of retrying forever. The message matches the plain format the
// client has always produced, so log output is unchanged.
type StatusError struct {
	Method string // "GET" or "POST"
	Path   string
	Code   int
	Detail string // the "error" text ESI sent with the status, when it sent one
}

func (e *StatusError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("ESI %s %s: status %d: %s", e.Method, e.Path, e.Code, e.Detail)
	}
	return fmt.Sprintf("ESI %s %s: status %d", e.Method, e.Path, e.Code)
}

// IsForbidden reports whether err is an ESI 403.
func IsForbidden(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == http.StatusForbidden
}

// StatusCode returns the HTTP status of a failed ESI call when the
// error carries one (0 otherwise). Lets callers distinguish a
// definitive answer about the request itself (404/422: this ID is
// not that kind of entity) from transient failures worth retrying.
func StatusCode(err error) (int, bool) {
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.Code, true
	}
	return 0, false
}

// TokenFunc returns an access token for the character that is safe
// to use right now (refreshing and persisting a rotated pair first
// when needed). Token values must never be logged.
type TokenFunc func(ctx context.Context, ch db.Character) (string, error)

// Client is the ESI client: HTTP access, the snapshot cache, and the
// in-process name caches (type names, type→group links, group
// names, place names). Construct with New; the zero value is not
// usable.
type Client struct {
	// RetryBackoffs, when set, replaces the waits before read retries
	// (sendRetryBackoffs). Tests set zeros so a failing stand-in costs
	// no sleeping.
	RetryBackoffs []time.Duration

	http     *http.Client
	bulkHTTP *http.Client // bulk reads only (FetchRawLong); see SetBulkHTTPClient
	// historyHTTP carries market history reads (FetchHistoryRaw); see
	// SetHistoryHTTPClient.
	historyHTTP *http.Client
	queries     *db.Queries
	tokens      TokenFunc
	ua          string // User-Agent; see SetUserAgent

	// ESI calls in the trailing day, for the Sync page's
	// calls-per-pilot metric. Buckets by Unix hour; pruned
	// as new calls land.
	callsMu       sync.Mutex
	callsByHour   map[int64]int64
	callsTotal    int64
	callsByFamily map[string]*FamilyCount
	callsByRoute  map[RouteStatus]int64

	// In-process cache of EVE type ID → name (backed by the
	// type_names table).
	typeNamesMu sync.RWMutex
	typeNames   map[int64]string
	// IDs asked for and found unnamed anywhere local
	// (type_name_misses.go); guarded by typeNamesMu.
	typeNameMisses map[int64]struct{}

	// In-process cache of EVE type ID → group ID, populated as a
	// side effect of type fetches; feeds skill-sheet grouping.
	typeGroupsMu sync.RWMutex
	typeGroups   map[int64]int64

	// In-process cache of EVE group ID → name for skill-sheet
	// section headers; group names are stable public data.
	groupNamesMu sync.Mutex
	groupNames   map[int64]string

	// In-process cache of station/system ID → name for asset
	// location titles; both are stable public data.
	placeMu    sync.Mutex
	placeNames map[int64]string

	// IDs ESI has definitively said have no station/system
	// payload (400/404 from GET /universe/stations/{id}/ or
	// /universe/systems/{id}/): a harvested snapshot keeps
	// re-deriving the want from the same stored rows, so without
	// this memory the warm-up pass would re-ask every cycle and
	// spend the shared error budget on a settled answer.
	placeNameMisses map[int64]bool

	// In-process cache of character ID → name, warmed by the
	// worker from killmail details so the killmail list can label
	// victims and final-blow attackers. Public data.
	charNamesMu sync.RWMutex
	charNames   map[int64]string

	// IDs ESI has definitively said are not characters (404/422
	// from GET /characters/{id}/): corporation and alliance IDs
	// share the numeric space and get harvested from ledger
	// payloads, and without this negative cache the worker would
	// re-ask about them every cycle. Stored durably too, and loaded
	// once per process (name_misses.go), so a restart does not
	// re-prove them.
	charNameMisses map[int64]bool

	// Type ids ESI has definitively refused to name, the same way
	// (name_misses.go). nameMissOnce loads both from the table.
	typeIDMissMu sync.Mutex
	typeIDMisses map[int64]bool
	nameMissOnce sync.Once

	// In-process caches of corporation and alliance ID → name,
	// warmed by the worker from war details so the Intel pages
	// can label war parties. Two maps on purpose: corporation
	// and alliance IDs share EVE's numeric space, and the app
	// never compares them cross-wise (see the corp cluster's
	// keying rule). Public data.
	corpNamesMu sync.RWMutex
	corpNames   map[int64]string

	allianceNamesMu sync.RWMutex
	allianceNames   map[int64]string

	// IDs the character, corporation and alliance caches were
	// asked for and did not hold, noted by the Cached* accessors
	// so the app can resolve the names pages actually show (see
	// DrainNameMisses). Kind-agnostic: the bulk names endpoint
	// sorts each ID into its own category. Capped, so a flood of
	// unknown IDs cannot grow it without bound.
	nameMissesMu sync.Mutex
	nameMisses   map[int64]struct{}

	// nameSink, when set, hears every character, corporation and
	// alliance name the caches learn or see change (Store*Name), so
	// the app can keep them in its database (entity_names). Names
	// loaded from that table go in through PrimeName and are not
	// echoed back.
	nameSink func(kind string, id int64, name string)

	// In-process cache of constellation ID → name for the
	// incursions page (constellations aren't in the SDE tables;
	// the IDs sit in their own range, clear of stations/systems).
	constellationNamesMu sync.RWMutex
	constellationNames   map[int64]string

	// In-process cache of PI schematic ID → schematic (name +
	// cycle time) for the planetary-industry pages. Schematics
	// are stable public data; the worker warms the cache from the
	// factory pins in colony layouts, and renders read it
	// cache-only. In-process only, the full schematic universe
	// is ~90 entries, so a restart re-warms in a cycle or two.
	schematicsMu sync.RWMutex
	schematics   map[int64]Schematic

	// In-process cache of player structure ID → name. Unlike the
	// public caches above, structure names live behind an
	// authenticated endpoint, so the durable copy sits in the
	// structure_names table (schema 014) and this map is only a
	// warm tier over it; the worker resolves, pages only read.
	structNamesMu sync.RWMutex
	structNames   map[int64]string

	// ESI error budget: X-Esi-Error-Limit-Remain and
	// X-Esi-Error-Limit-Reset from every response. Updated
	// atomically on each request; workers check ErrorBudgetLow()
	// before spending budget instead of discovering 420s.
	errBudgetMu     sync.RWMutex
	errBudgetRemain int
	errBudgetReset  int64     // unix seconds when the budget resets
	hardLimitAt     time.Time // the latest 420 (HardLimitActive)

	// rates is what is known of ESI's per-character rate limits
	// (ratelimit.go).
	rates rateLimits

	// changes is which characters have had new data stored
	// (changed.go).
	changes changeLog

	// getCache is the GET collapse and ETag cache (getcache.go).
	getCache getCache
}

// New builds a Client. httpClient performs every ESI request (in
// production the tuned NewHTTPClient, never the SSO/JWKS client);
// queries is the sqlc
// handle for the snapshot and type-name tables; tokens supplies
// access tokens for authenticated character endpoints.
func New(httpClient *http.Client, queries *db.Queries, tokens TokenFunc) *Client {
	return &Client{
		http:               httpClient,
		queries:            queries,
		tokens:             tokens,
		typeNames:          make(map[int64]string),
		typeGroups:         make(map[int64]int64),
		groupNames:         make(map[int64]string),
		placeNames:         make(map[int64]string),
		placeNameMisses:    make(map[int64]bool),
		charNames:          make(map[int64]string),
		charNameMisses:     make(map[int64]bool),
		corpNames:          make(map[int64]string),
		allianceNames:      make(map[int64]string),
		constellationNames: make(map[int64]string),
		schematics:         make(map[int64]Schematic),
		structNames:        make(map[int64]string),
	}
}

// ---------------------------------------------------------------------------
// ESI payload types (the slices EveSynapse consumes).
// ---------------------------------------------------------------------------

// Character is the public character sheet: GET /characters/{id}/
// (returned fields EveSynapse consumes). AllianceID/FactionID are
// 0 when unset; Description is EVE-flavored HTML and is only ever
// rendered sanitized (see sanitizeMailHTML); Title is the
// character's in-corp title, "" for most pilots.
type Character struct {
	Name             string  `json:"name"`
	CorporationID    int64   `json:"corporation_id"`
	AllianceID       int64   `json:"alliance_id"`
	FactionID        int64   `json:"faction_id"`
	Birthday         string  `json:"birthday"` // RFC3339
	SecurityStatus   float64 `json:"security_status"`
	Description      string  `json:"description"`
	Title            string  `json:"corporation_title"`
	CharacterTitleID string  `json:"character_title_id"`
	AchievementScore *int64  `json:"achievement_score"`
}

// UnmarshalJSON reads the corporation title from corporation_title,
// or from title in a sheet stored before ESI renamed the field.
func (c *Character) UnmarshalJSON(b []byte) error {
	type sheet Character
	var raw struct {
		sheet
		LegacyTitle string `json:"title"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*c = Character(raw.sheet)
	if c.Title == "" {
		c.Title = raw.LegacyTitle
	}
	return nil
}

// CorpHistoryEntry is one entry of GET
// /characters/{id}/corporationhistory/ (public): a stint in one
// corporation starting at StartDate.
type CorpHistoryEntry struct {
	CorporationID int64  `json:"corporation_id"`
	StartDate     string `json:"start_date"` // RFC3339
	RecordID      int64  `json:"record_id"`
}

// CorpHistory is the character's employment history, newest
// record last as ESI returns it (callers sort for display).
type CorpHistory []CorpHistoryEntry

// Corporation is GET /corporations/{id}/ (public, unauthenticated).
// Corporation IDs are stable, so responses are cached per the ESI
// Expires header (see the corporation page handler).
type Corporation struct {
	Name          string  `json:"name"`
	Ticker        string  `json:"ticker"`
	MemberCount   int64   `json:"member_count"`
	CEOID         int64   `json:"ceo_id"`
	CreatorID     int64   `json:"creator_id"`
	AllianceID    int64   `json:"alliance_id"` // 0 when not in an alliance
	HomeStationID int64   `json:"home_station_id"`
	TaxRate       float64 `json:"tax_rate"`     // fraction: 0.10 = 10%
	DateFounded   string  `json:"date_founded"` // RFC3339
	Description   string  `json:"description"`  // contains EVE-flavored HTML
	URL           string  `json:"url"`
}

// UnmarshalJSON reads the ISK tax rate from tax_rates.isk, which ESI
// gives in percent, into TaxRate as a fraction. A record stored
// before ESI moved the field carries tax_rate as a fraction already.
func (c *Corporation) UnmarshalJSON(b []byte) error {
	type record Corporation
	var raw struct {
		record
		TaxRates *struct {
			ISK float64 `json:"isk"`
		} `json:"tax_rates"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*c = Corporation(raw.record)
	if raw.TaxRates != nil {
		c.TaxRate = raw.TaxRates.ISK / 100
	}
	return nil
}

// Alliance is GET /alliances/{id}/ (the slice we consume).
type Alliance struct {
	Name                  string `json:"name"`
	Ticker                string `json:"ticker"`
	CreatorID             int64  `json:"creator_id"`
	CreatorCorporationID  int64  `json:"creator_corporation_id"`
	ExecutorCorporationID int64  `json:"executor_corporation_id"` // 0 for NPC-run alliances
	DateFounded           string `json:"date_founded"`            // RFC3339
}

// Station is GET /universe/stations/{id}/ (the slice we consume).
type Station struct {
	Name string `json:"name"`
}

// Skill is one entry of GET /characters/{id}/skills/.
type Skill struct {
	SkillID            int64 `json:"skill_id"`
	SkillpointsInSkill int64 `json:"skillpoints_in_skill"`
	ActiveSkillLevel   int   `json:"active_skill_level"`
	TrainedSkillLevel  int   `json:"trained_skill_level"`
}

// Skills is GET /characters/{id}/skills/.
type Skills struct {
	TotalSP       int64   `json:"total_sp"`
	UnallocatedSP int64   `json:"unallocated_sp"`
	Skills        []Skill `json:"skills"`
}

// Standing is one entry of GET /characters/{id}/standings/:
// the character's unmodified standing with an agent, NPC
// corporation or faction. The fee math reads the corporation
// and faction rows for a station's owner.
type Standing struct {
	FromID   int64   `json:"from_id"`
	FromType string  `json:"from_type"` // agent | corporation | faction
	Standing float64 `json:"standing"`
}

// Standings is GET /characters/{id}/standings/.
type Standings []Standing

// SkillqueueEntry is one entry of GET /characters/{id}/skillqueue/.
// training_start_sp can be null (e.g. for injected skills); the rest are
// always present on live entries.
type SkillqueueEntry struct {
	SkillID         int64  `json:"skill_id"`
	FinishedLevel   int    `json:"finished_level"`
	QueuePosition   int    `json:"queue_position"`
	StartDate       string `json:"start_date"`  // RFC3339, may be empty
	FinishDate      string `json:"finish_date"` // RFC3339, may be empty
	TrainingStartSP *int64 `json:"training_start_sp"`
	LevelStartSP    int64  `json:"level_start_sp"`
	LevelEndSP      int64  `json:"level_end_sp"`
}

// Skillqueue is GET /characters/{id}/skillqueue/.
type Skillqueue []SkillqueueEntry

// Attributes is GET /characters/{id}/attributes/: the five
// training attributes as final values (base + implants, after any
// remap) plus the remap bookkeeping the plan page reports.
// BonusRemaps and the dates are optional in ESI, hence pointers.
type Attributes struct {
	Charisma                 int    `json:"charisma"`
	Intelligence             int    `json:"intelligence"`
	Memory                   int    `json:"memory"`
	Perception               int    `json:"perception"`
	Willpower                int    `json:"willpower"`
	BonusRemaps              *int   `json:"bonus_remaps,omitempty"`
	LastRemapDate            string `json:"last_remap_date,omitempty"`
	AccruedRemapCooldownDate string `json:"accrued_remap_cooldown_date,omitempty"`
}

// Asset is one entry of GET /characters/{id}/assets/. is_blueprint_copy
// is only present on blueprint items; absent decodes as false.
type Asset struct {
	ItemID          int64  `json:"item_id"`
	TypeID          int64  `json:"type_id"`
	Quantity        int64  `json:"quantity"`
	LocationID      int64  `json:"location_id"`
	LocationType    string `json:"location_type"` // station|solar_system|structure|other|item
	LocationFlag    string `json:"location_flag"`
	IsSingleton     bool   `json:"is_singleton"`
	IsBlueprintCopy bool   `json:"is_blueprint_copy"`
}

// Type is the slice of GET /universe/types/{id}/ we consume.
// GroupID feeds skill grouping on the skill sheet; name-only
// consumers simply ignore it.
type Type struct {
	Name        string `json:"name"`
	GroupID     int64  `json:"group_id"`
	Description string `json:"description"` // EVE-flavored text; rendered escaped, never raw
}

// Group is the slice of GET /universe/groups/{id}/ we consume.
type Group struct {
	Name string `json:"name"`
}

// UniverseIDEntry is one group entry of POST /universe/ids/;
// the response carries several groups (characters, corporations,
// inventory_types, ...), of which we consume inventory_types and
// characters.
type UniverseIDEntry struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// UniverseIDs is the slice of POST /universe/ids/ we consume.
type UniverseIDs struct {
	Characters     []UniverseIDEntry `json:"characters"`
	Corporations   []UniverseIDEntry `json:"corporations"`
	Alliances      []UniverseIDEntry `json:"alliances"`
	InventoryTypes []UniverseIDEntry `json:"inventory_types"`
}

// MarketPrice is one row of GET /markets/prices/ (CCP's market
// guide: recent average and the adjusted price used for taxes).
type MarketPrice struct {
	TypeID        int64   `json:"type_id"`
	AveragePrice  float64 `json:"average_price"`
	AdjustedPrice float64 `json:"adjusted_price"`
}

// MarketHistoryDay is one row of GET /markets/{region_id}/history/
// , CCP's daily aggregate for a type in a region. Date is the ESI
// day ("2006-01-02").
type MarketHistoryDay struct {
	Date       string  `json:"date"`
	Average    float64 `json:"average"`
	Highest    float64 `json:"highest"`
	Lowest     float64 `json:"lowest"`
	Volume     int64   `json:"volume"`
	OrderCount int64   `json:"order_count"`
}

// MarketOrder is one order of GET /markets/{region}/orders/.
type MarketOrder struct {
	OrderID      int64   `json:"order_id"`
	TypeID       int64   `json:"type_id"`
	LocationID   int64   `json:"location_id"`
	SystemID     int64   `json:"system_id"`
	IsBuyOrder   bool    `json:"is_buy_order"`
	Price        float64 `json:"price"`
	VolumeTotal  int64   `json:"volume_total"`
	VolumeRemain int64   `json:"volume_remain"`
	MinVolume    int64   `json:"min_volume"`
	Range        string  `json:"range"`
	Issued       string  `json:"issued"`
	Duration     int     `json:"duration"`
}

// ---------------------------------------------------------------------------
// Character live-state payloads.
// ---------------------------------------------------------------------------

// Location is GET /characters/{id}/location/. station_id and
// structure_id are mutually exclusive and both absent in space.
type Location struct {
	SolarSystemID int64 `json:"solar_system_id"`
	StationID     int64 `json:"station_id"`
	StructureID   int64 `json:"structure_id"`
}

// Ship is GET /characters/{id}/ship/.
type Ship struct {
	ShipTypeID int64  `json:"ship_type_id"`
	ShipItemID int64  `json:"ship_item_id"`
	ShipName   string `json:"ship_name"`
}

// Online is GET /characters/{id}/online/.
type Online struct {
	Online     bool   `json:"online"`
	LastLogin  string `json:"last_login"`  // RFC3339
	LastLogout string `json:"last_logout"` // RFC3339
	Logins     int64  `json:"logins"`
}

// CloneHome is the home_location object of GET /characters/{id}/clones/.
type CloneHome struct {
	LocationID   int64  `json:"location_id"`
	LocationType string `json:"location_type"` // station|structure
}

// JumpClone is one jump clone of GET /characters/{id}/clones/.
// Implants are type IDs in slot order.
type JumpClone struct {
	JumpCloneID  int64   `json:"jump_clone_id"`
	LocationID   int64   `json:"location_id"`
	LocationType string  `json:"location_type"` // station|structure
	Name         string  `json:"name"`          // pilot-given clone name, may be empty
	Implants     []int64 `json:"implants"`
}

// Clones is GET /characters/{id}/clones/.
type Clones struct {
	HomeLocation      CloneHome   `json:"home_location"`
	JumpClones        []JumpClone `json:"jump_clones"`
	LastCloneJumpDate string      `json:"last_clone_jump_date"` // RFC3339, may be empty
}

// Implants is GET /characters/{id}/implants/: active implant type
// IDs in slot order.
type Implants []int64

// Fatigue is GET /characters/{id}/fatigue/. All dates RFC3339;
// LastJumpDate may be empty for a character that never jumped.
type Fatigue struct {
	LastJumpDate          string `json:"last_jump_date"`
	JumpFatigueExpireDate string `json:"jump_fatigue_expire_date"`
	LastUpdateDate        string `json:"last_update_date"`
}

// FittingItem is one fitted module/charge of a Fitting.
type FittingItem struct {
	TypeID   int64  `json:"type_id"`
	Quantity int64  `json:"quantity"`
	Flag     string `json:"flag"` // HiSlot0, MedSlot2, DroneBay, Cargo, ...
}

// Fitting is one entry of GET /characters/{id}/fittings/.
type Fitting struct {
	FittingID  int64         `json:"fitting_id"`
	Name       string        `json:"name"`
	ShipTypeID int64         `json:"ship_type_id"`
	Items      []FittingItem `json:"items"`
}

// Fittings is GET /characters/{id}/fittings/.
type Fittings []Fitting

// KillmailRef is one entry of GET /characters/{id}/killmails/recent/:
// an ID plus the hash that unlocks the public detail endpoint.
type KillmailRef struct {
	KillmailID   int64  `json:"killmail_id"`
	KillmailHash string `json:"killmail_hash"`
}

// KillmailVictimItem is one destroyed/dropped item on a killmail
// victim. Quantities are optional in ESI (singletons omit both).
type KillmailVictimItem struct {
	ItemTypeID        int64 `json:"item_type_id"`
	QuantityDestroyed int64 `json:"quantity_destroyed"`
	QuantityDropped   int64 `json:"quantity_dropped"`
}

// KillmailVictim is the victim block of a killmail detail.
type KillmailVictim struct {
	CharacterID   int64                `json:"character_id"` // 0 for NPC victims
	CorporationID int64                `json:"corporation_id"`
	ShipTypeID    int64                `json:"ship_type_id"`
	DamageTaken   int64                `json:"damage_taken"`
	Items         []KillmailVictimItem `json:"items"`
}

// KillmailAttacker is one attacker on a killmail detail.
// CharacterID is 0 for NPC attackers.
type KillmailAttacker struct {
	CharacterID   int64 `json:"character_id"`
	CorporationID int64 `json:"corporation_id"`
	ShipTypeID    int64 `json:"ship_type_id"`
	FinalBlow     bool  `json:"final_blow"`
	DamageDone    int64 `json:"damage_done"`
}

// Killmail is GET /killmails/{id}/{hash}/ (the detail payload).
type Killmail struct {
	KillmailID    int64              `json:"killmail_id"`
	KillmailTime  string             `json:"killmail_time"` // RFC3339
	SolarSystemID int64              `json:"solar_system_id"`
	Victim        KillmailVictim     `json:"victim"`
	Attackers     []KillmailAttacker `json:"attackers"`
}

// ---------------------------------------------------------------------------
// Corporation payloads. Shapes verified
// against CCP's ESI OpenAPI document (components/schemas
// CorporationsCorporationId*). Dates are RFC3339 strings, matching
// the rest of this package.
// ---------------------------------------------------------------------------

// CorpMembers is GET /corporations/{id}/members/: the member
// character IDs (names resolve through the character-name cache).
type CorpMembers []int64

// CorpMemberTracking is one entry of GET
// /corporations/{id}/membertracking/ (Director role in-game).
// Only character_id is guaranteed; the rest fill in as CCP tracks
// the member.
type CorpMemberTracking struct {
	CharacterID int64  `json:"character_id"`
	BaseID      int64  `json:"base_id"`      // home station, 0 when unset
	LocationID  int64  `json:"location_id"`  // current station/system/structure, 0 when unknown
	LogoffDate  string `json:"logoff_date"`  // RFC3339
	LogonDate   string `json:"logon_date"`   // RFC3339, last login
	ShipTypeID  int64  `json:"ship_type_id"` // current ship type, 0 when unknown
	StartDate   string `json:"start_date"`   // RFC3339, when the member joined
}

// CorpMemberTrackings is GET /corporations/{id}/membertracking/.
type CorpMemberTrackings []CorpMemberTracking

// CorpWalletDivision is one entry of GET /corporations/{id}/wallets/.
type CorpWalletDivision struct {
	Division int64   `json:"division"` // 1..7
	Balance  float64 `json:"balance"`
}

// CorpWallets is GET /corporations/{id}/wallets/.
type CorpWallets []CorpWalletDivision

// CorpJournalEntry is one entry of GET
// /corporations/{id}/wallets/{division}/journal/. Only id, date,
// ref_type and description are guaranteed by the spec.
type CorpJournalEntry struct {
	ID              int64   `json:"id"`
	Date            string  `json:"date"` // RFC3339
	RefType         string  `json:"ref_type"`
	Amount          float64 `json:"amount"` // + into the wallet, - out of it
	Balance         float64 `json:"balance"`
	Description     string  `json:"description"`
	Reason          string  `json:"reason"`
	FirstPartyID    int64   `json:"first_party_id"`
	FirstPartyType  string  `json:"first_party_type"` // "character" | "corporation" | "alliance" | …
	SecondPartyID   int64   `json:"second_party_id"`
	SecondPartyType string  `json:"second_party_type"`
	ContextID       int64   `json:"context_id"`
	ContextType     string  `json:"context_id_type"`
}

// CorpJournal is one page of a division journal.
type CorpJournal []CorpJournalEntry

// CorpWalletTransaction is one entry of GET
// /corporations/{id}/wallets/{division}/transactions/.
type CorpWalletTransaction struct {
	TransactionID int64   `json:"transaction_id"`
	Date          string  `json:"date"` // RFC3339
	TypeID        int64   `json:"type_id"`
	LocationID    int64   `json:"location_id"`
	UnitPrice     float64 `json:"unit_price"`
	Quantity      int64   `json:"quantity"`
	ClientID      int64   `json:"client_id"` // counterparty character/corporation
	IsBuy         bool    `json:"is_buy"`
	JournalRefID  int64   `json:"journal_ref_id"`
}

// CorpWalletTransactions is one fetch of a division's transactions.
type CorpWalletTransactions []CorpWalletTransaction

// CorpOrder is one entry of GET /corporations/{id}/orders/ (open
// orders only).
type CorpOrder struct {
	OrderID      int64   `json:"order_id"`
	TypeID       int64   `json:"type_id"`
	LocationID   int64   `json:"location_id"`
	RegionID     int64   `json:"region_id"`
	IsBuyOrder   bool    `json:"is_buy_order"`
	Price        float64 `json:"price"`
	VolumeTotal  int64   `json:"volume_total"`
	VolumeRemain int64   `json:"volume_remain"`
	MinVolume    int64   `json:"min_volume"`
	Range        string  `json:"range"`
	Issued       string  `json:"issued"` // RFC3339
	Duration     int64   `json:"duration"`
	Escrow       float64 `json:"escrow"`
	WalletDiv    int64   `json:"wallet_division"`
	IssuedBy     int64   `json:"issued_by"`
}

// CorpOrders is GET /corporations/{id}/orders/ (all pages merged).
type CorpOrders []CorpOrder

// CorpStructureService is one service module of a CorpStructure.
type CorpStructureService struct {
	Name  string `json:"name"`
	State string `json:"state"` // online|offline|cleanup
}

// CorpStructure is one entry of GET /corporations/{id}/structures/
// (Station Manager role in-game). The payload carries the
// structure's name directly. Optional timers (fuel, reinforce
// transitions, unanchoring) are empty strings when absent; the
// reinforce hours are pointers because 0 is a real hour.
type CorpStructure struct {
	StructureID       int64                  `json:"structure_id"`
	TypeID            int64                  `json:"type_id"`
	SystemID          int64                  `json:"system_id"`
	CorporationID     int64                  `json:"corporation_id"`
	Name              string                 `json:"name"`
	FuelExpires       string                 `json:"fuel_expires"` // RFC3339
	State             string                 `json:"state"`
	StateTimerStart   string                 `json:"state_timer_start"` // RFC3339
	StateTimerEnd     string                 `json:"state_timer_end"`   // RFC3339
	ReinforceHour     *int64                 `json:"reinforce_hour"`    // 0..23, nil when omitted
	NextReinforceHour *int64                 `json:"next_reinforce_hour"`
	NextReinforceAt   string                 `json:"next_reinforce_apply"` // RFC3339
	UnanchorsAt       string                 `json:"unanchors_at"`         // RFC3339
	Services          []CorpStructureService `json:"services"`
}

// CorpStructures is GET /corporations/{id}/structures/ (all pages
// merged).
type CorpStructures []CorpStructure

// CharacterFleet is GET /characters/{id}/fleet/: the fleet a
// character is in right now. ESI answers 404 when it is in none.
type CharacterFleet struct {
	FleetID     int64  `json:"fleet_id"`
	FleetBossID int64  `json:"fleet_boss_id"`
	Role        string `json:"role"`
}

// FleetMember is one entry of GET /fleets/{id}/members/, which only
// the fleet's boss may read.
type FleetMember struct {
	CharacterID   int64  `json:"character_id"`
	ShipTypeID    int64  `json:"ship_type_id"`
	SolarSystemID int64  `json:"solar_system_id"`
	WingID        int64  `json:"wing_id"`
	SquadID       int64  `json:"squad_id"`
	Role          string `json:"role"`
	JoinTime      string `json:"join_time"`
}

// CharacterRoles is GET /characters/{id}/roles/: the corporation
// roles a character holds. Only the corporation-wide list is read.
type CharacterRoles struct {
	Roles []string `json:"roles"`
}

// AssetName is one entry of POST /corporations/{id}/assets/names/:
// the player-given name of a singleton item (a fitted ship, a
// renamed container). CCP reports "None" for items nobody named.
type AssetName struct {
	ItemID int64  `json:"item_id"`
	Name   string `json:"name"`
}

// ---------------------------------------------------------------------------
// Character economy payloads. Shapes
// verified against CCP's ESI OpenAPI document (components/schemas
// CharactersCharacterId*). Dates are RFC3339 strings.
// ---------------------------------------------------------------------------

// WalletJournalEntry is one entry of GET
// /characters/{id}/wallet/journal/ (30 days back, paged by
// ?page=). The stored snapshot is a bounded newest-first window
// merged across pages (see fetchJournalWindow), not one raw page.
type WalletJournalEntry struct {
	ID              int64   `json:"id"`
	Date            string  `json:"date"` // RFC3339
	RefType         string  `json:"ref_type"`
	Amount          float64 `json:"amount"` // + into the wallet, - out of it
	Balance         float64 `json:"balance"`
	Description     string  `json:"description"`
	Reason          string  `json:"reason"`
	FirstPartyID    int64   `json:"first_party_id"`
	FirstPartyType  string  `json:"first_party_type"` // "character" | "corporation" | "alliance" | …
	SecondPartyID   int64   `json:"second_party_id"`
	SecondPartyType string  `json:"second_party_type"`
	ContextID       int64   `json:"context_id"`
	ContextType     string  `json:"context_id_type"`
}

// WalletJournal is the stored journal window.
type WalletJournal []WalletJournalEntry

// WalletTransaction is one entry of GET
// /characters/{id}/wallet/transactions/ (steps backward via
// ?from_id=). The stored snapshot is a bounded newest-first window.
type WalletTransaction struct {
	TransactionID int64   `json:"transaction_id"`
	Date          string  `json:"date"` // RFC3339
	TypeID        int64   `json:"type_id"`
	LocationID    int64   `json:"location_id"`
	UnitPrice     float64 `json:"unit_price"`
	Quantity      int64   `json:"quantity"`
	ClientID      int64   `json:"client_id"` // counterparty character/corporation
	IsBuy         bool    `json:"is_buy"`
	IsPersonal    bool    `json:"is_personal"`
	JournalRefID  int64   `json:"journal_ref_id"`
}

// WalletTransactions is the stored transactions window.
type WalletTransactions []WalletTransaction

// CharOrder is one entry of GET /characters/{id}/orders/ (open).
type CharOrder struct {
	OrderID       int64   `json:"order_id"`
	TypeID        int64   `json:"type_id"`
	LocationID    int64   `json:"location_id"`
	RegionID      int64   `json:"region_id"`
	IsBuyOrder    bool    `json:"is_buy_order"`
	IsCorporation bool    `json:"is_corporation"`
	Price         float64 `json:"price"`
	VolumeTotal   int64   `json:"volume_total"`
	VolumeRemain  int64   `json:"volume_remain"`
	MinVolume     int64   `json:"min_volume"`
	Range         string  `json:"range"`  // "station"|"solarsystem"|"region"|"1".."40"
	Issued        string  `json:"issued"` // RFC3339
	Duration      int64   `json:"duration"`
	Escrow        float64 `json:"escrow"`
}

// CharOrders is GET /characters/{id}/orders/.
type CharOrders []CharOrder

// CharOrderHistoryEntry is one entry of GET
// /characters/{id}/orders/history/: a closed order. State is
// "cancelled"/"expired" per the spec (filled orders appear only
// while CCP retains them, with their final volume_remain).
type CharOrderHistoryEntry struct {
	CharOrder
	State string `json:"state"`
}

// CharOrderHistory is GET /characters/{id}/orders/history/.
type CharOrderHistory []CharOrderHistoryEntry

// LoyaltyBalance is one entry of GET /characters/{id}/loyalty/points/.
type LoyaltyBalance struct {
	CorporationID int64 `json:"corporation_id"`
	LoyaltyPoints int64 `json:"loyalty_points"`
}

// LoyaltyBalances is GET /characters/{id}/loyalty/points/.
type LoyaltyBalances []LoyaltyBalance

// Contract is one entry of GET /characters/{id}/contracts/ (all
// pages merged). AssigneeID is 0 for public contracts; AcceptorID
// is 0 until accepted.
type Contract struct {
	ContractID          int64   `json:"contract_id"`
	IssuerID            int64   `json:"issuer_id"`
	IssuerCorporationID int64   `json:"issuer_corporation_id"`
	AssigneeID          int64   `json:"assignee_id"`
	AcceptorID          int64   `json:"acceptor_id"`
	Type                string  `json:"type"` // item_exchange|auction|courier|loan|unknown
	Status              string  `json:"status"`
	Availability        string  `json:"availability"`
	Title               string  `json:"title"`
	ForCorporation      bool    `json:"for_corporation"`
	Price               float64 `json:"price"`
	Reward              float64 `json:"reward"`
	Buyout              float64 `json:"buyout"`
	Collateral          float64 `json:"collateral"`
	Volume              float64 `json:"volume"` // m3
	StartLocationID     int64   `json:"start_location_id"`
	EndLocationID       int64   `json:"end_location_id"`
	DateIssued          string  `json:"date_issued"`  // RFC3339
	DateExpired         string  `json:"date_expired"` // RFC3339
	DateAccepted        string  `json:"date_accepted"`
	DateCompleted       string  `json:"date_completed"`
	DaysToComplete      int64   `json:"days_to_complete"`
}

// Contracts is GET /characters/{id}/contracts/.
type Contracts []Contract

// ContractItem is one entry of GET
// /characters/{id}/contracts/{contract_id}/items/. A negative
// RawQuantity flags a singleton blueprint: -1 original, -2 copy.
type ContractItem struct {
	RecordID    int64 `json:"record_id"`
	TypeID      int64 `json:"type_id"`
	Quantity    int64 `json:"quantity"`
	RawQuantity int64 `json:"raw_quantity"`
	IsIncluded  bool  `json:"is_included"`
	IsSingleton bool  `json:"is_singleton"`
}

// ContractItems is GET /characters/{id}/contracts/{id}/items/.
type ContractItems []ContractItem

// PublicContract is one entry of GET /contracts/public/{region}/:
// the public route's shape, no status, no assignee, nothing
// about a viewer, because there is none.
type PublicContract struct {
	ContractID          int64   `json:"contract_id"`
	IssuerID            int64   `json:"issuer_id"`
	IssuerCorporationID int64   `json:"issuer_corporation_id"`
	Type                string  `json:"type"` // item_exchange|auction|courier
	Title               string  `json:"title"`
	ForCorporation      bool    `json:"for_corporation"`
	Price               float64 `json:"price"`
	Reward              float64 `json:"reward"`
	Buyout              float64 `json:"buyout"`
	Collateral          float64 `json:"collateral"`
	Volume              float64 `json:"volume"` // m3
	StartLocationID     int64   `json:"start_location_id"`
	EndLocationID       int64   `json:"end_location_id"`
	DateIssued          string  `json:"date_issued"`  // RFC3339
	DateExpired         string  `json:"date_expired"` // RFC3339
	DaysToComplete      int64   `json:"days_to_complete"`
}

// PublicContractItem is one entry of GET
// /contracts/public/items/{contract_id}/. ItemID is set only for
// singleton (unpackaged, unique) items. The blueprint fields are
// pointers because absence is the signal: an original carries
// ME/TE with no runs and no copy flag; a copy adds both; a
// non-blueprint carries none of them.
type PublicContractItem struct {
	RecordID           int64  `json:"record_id"`
	TypeID             int64  `json:"type_id"`
	ItemID             int64  `json:"item_id"`
	Quantity           int64  `json:"quantity"`
	IsIncluded         bool   `json:"is_included"`
	IsBlueprintCopy    bool   `json:"is_blueprint_copy"`
	Runs               *int64 `json:"runs"`
	MaterialEfficiency *int64 `json:"material_efficiency"`
	TimeEfficiency     *int64 `json:"time_efficiency"`
}

// PublicContractBid is one entry of GET
// /contracts/public/bids/{contract_id}/. Bidders are anonymous
// on the public route: an amount and a time, nothing else.
type PublicContractBid struct {
	BidID   int64   `json:"bid_id"`
	Amount  float64 `json:"amount"`
	DateBid string  `json:"date_bid"` // RFC3339
}

// DynamicItem is GET /dogma/dynamic/items/{type}/{item}/: one
// abyssal (mutaplasmid-rolled) item instance, its mutator, the
// type it was rolled from, and its complete attribute set at
// its rolled values. Non-dynamic items answer 404.
type DynamicItem struct {
	CreatedBy       int64                  `json:"created_by"`
	MutatorTypeID   int64                  `json:"mutator_type_id"`
	SourceTypeID    int64                  `json:"source_type_id"`
	DogmaAttributes []DynamicItemAttribute `json:"dogma_attributes"`
}

// DynamicItemAttribute is one rolled attribute of a DynamicItem.
type DynamicItemAttribute struct {
	AttributeID int64   `json:"attribute_id"`
	Value       float64 `json:"value"`
}

// IndustryJob is one entry of GET /characters/{id}/industry/jobs/
// (fetched with include_completed=true).
type IndustryJob struct {
	JobID                int64   `json:"job_id"`
	ActivityID           int64   `json:"activity_id"`
	BlueprintTypeID      int64   `json:"blueprint_type_id"`
	BlueprintID          int64   `json:"blueprint_id"`
	BlueprintLocationID  int64   `json:"blueprint_location_id"`
	OutputLocationID     int64   `json:"output_location_id"`
	FacilityID           int64   `json:"facility_id"`
	StationID            int64   `json:"station_id"`  // facility's NPC station, when one
	LocationID           int64   `json:"location_id"` // corporation endpoint's facility location
	InstallerID          int64   `json:"installer_id"`
	Runs                 int64   `json:"runs"`
	LicensedRuns         int64   `json:"licensed_runs"`
	SuccessfulRuns       int64   `json:"successful_runs"`
	Status               string  `json:"status"`     // active|paused|ready|delivered|cancelled|reverted
	StartDate            string  `json:"start_date"` // RFC3339
	EndDate              string  `json:"end_date"`   // RFC3339
	PauseDate            string  `json:"pause_date"`
	CompletedDate        string  `json:"completed_date"`
	Duration             int64   `json:"duration"` // seconds
	Cost                 float64 `json:"cost"`
	ProductTypeID        int64   `json:"product_type_id"`
	Probability          float64 `json:"probability"`
	CompletedCharacterID int64   `json:"completed_character_id"`
}

// IndustryJobs is GET /characters/{id}/industry/jobs/.
type IndustryJobs []IndustryJob

// OccupiesSlot reports whether a job still holds its installer's slot.
// Finishing the timer does not release it: ready jobs await delivery.
func (j IndustryJob) OccupiesSlot() bool {
	return j.Status == "active" || j.Status == "paused" || j.Status == "ready"
}

// Blueprint is one entry of GET /characters/{id}/blueprints/ (all
// pages merged). ESI semantics: Quantity -1 marks an original
// (BPO), -2 a copy (BPC); Runs -1 means unlimited (originals).
type Blueprint struct {
	ItemID             int64  `json:"item_id"`
	TypeID             int64  `json:"type_id"`
	LocationID         int64  `json:"location_id"`
	LocationFlag       string `json:"location_flag"`
	MaterialEfficiency int64  `json:"material_efficiency"`
	TimeEfficiency     int64  `json:"time_efficiency"`
	Quantity           int64  `json:"quantity"`
	Runs               int64  `json:"runs"`
}

// Blueprints is GET /characters/{id}/blueprints/.
type Blueprints []Blueprint

// MiningEntry is one entry of GET /characters/{id}/mining/ (all
// pages merged): one ore type, one system, one day.
type MiningEntry struct {
	Date          string `json:"date"` // YYYY-MM-DD
	TypeID        int64  `json:"type_id"`
	SolarSystemID int64  `json:"solar_system_id"`
	Quantity      int64  `json:"quantity"`
}

// MiningLedger is GET /characters/{id}/mining/.
type MiningLedger []MiningEntry

// ---------------------------------------------------------------------------
// Intel payloads (all public ESI).
// Shapes verified against CCP's ESI OpenAPI document
// (components/schemas WarsWarIdGet, IncursionsGet, FwSystemsGet,
// FwStatsGet, UniverseFactionsGet, Status,
// UniverseConstellationsConstellationIdGet). Dates are RFC3339
// strings.
// ---------------------------------------------------------------------------

// ServerStatus is GET /status/: Tranquility's vital signs.
type ServerStatus struct {
	Players       int64  `json:"players"`
	ServerVersion string `json:"server_version"`
	StartTime     string `json:"start_time"` // RFC3339
	VIP           bool   `json:"vip"`
}

// WarParty is one side (aggressor/defender) of a war: exactly one
// of CorporationID/AllianceID is set.
type WarParty struct {
	CorporationID int64   `json:"corporation_id"`
	AllianceID    int64   `json:"alliance_id"`
	ISKDestroyed  float64 `json:"isk_destroyed"`
	ShipsKilled   int64   `json:"ships_killed"`
}

// WarAlly is one entry of a war's allies list: exactly one of
// CorporationID/AllianceID is set.
type WarAlly struct {
	CorporationID int64 `json:"corporation_id"`
	AllianceID    int64 `json:"alliance_id"`
}

// War is GET /wars/{war_id}/. Started/Retracted/Finished are
// empty until the war reaches that point; a non-empty Finished
// freezes the payload (the worker never refetches those).
type War struct {
	ID            int64     `json:"id"`
	Aggressor     WarParty  `json:"aggressor"`
	Defender      WarParty  `json:"defender"`
	Allies        []WarAlly `json:"allies"`
	Declared      string    `json:"declared"`  // RFC3339
	Started       string    `json:"started"`   // RFC3339
	Retracted     string    `json:"retracted"` // RFC3339
	Finished      string    `json:"finished"`  // RFC3339
	Mutual        bool      `json:"mutual"`
	OpenForAllies bool      `json:"open_for_allies"`
}

// WarList is GET /wars/: war IDs, most recent first (the worker
// warms details for a bounded head of the list).
type WarList []int64

// Incursion is one entry of GET /incursions/.
type Incursion struct {
	ConstellationID int64   `json:"constellation_id"`
	FactionID       int64   `json:"faction_id"`
	HasBoss         bool    `json:"has_boss"`
	InfestedSystems []int64 `json:"infested_solar_systems"`
	Influence       float64 `json:"influence"` // 0..1
	StagingSystemID int64   `json:"staging_solar_system_id"`
	State           string  `json:"state"` // established|mobilizing|withdrawing
	Type            string  `json:"type"`
}

// Incursions is GET /incursions/.
type Incursions []Incursion

// FWSystem is one entry of GET /fw/systems/. Contested is CCP's
// state label (captured|contested|uncontested|vulnerable); the
// contested percentage pages show is VictoryPoints over
// VictoryPointsThreshold, the ratio the in-game display tracks.
type FWSystem struct {
	SolarSystemID          int64  `json:"solar_system_id"`
	OccupierFactionID      int64  `json:"occupier_faction_id"`
	OwnerFactionID         int64  `json:"owner_faction_id"`
	Contested              string `json:"contested"`
	VictoryPoints          int64  `json:"victory_points"`
	VictoryPointsThreshold int64  `json:"victory_points_threshold"`
}

// FWSystems is GET /fw/systems/.
type FWSystems []FWSystem

// FWPeriod is a yesterday/last-week/total counter block (kills
// and victory points share the shape in /fw/stats/).
type FWPeriod struct {
	Yesterday int64 `json:"yesterday"`
	LastWeek  int64 `json:"last_week"`
	Total     int64 `json:"total"`
}

// FWStat is one faction's entry of GET /fw/stats/.
type FWStat struct {
	FactionID         int64    `json:"faction_id"`
	Pilots            int64    `json:"pilots"`
	SystemsControlled int64    `json:"systems_controlled"`
	Kills             FWPeriod `json:"kills"`
	VictoryPoints     FWPeriod `json:"victory_points"`
}

// FWStats is GET /fw/stats/.
type FWStats []FWStat

// Faction is one faction (the slice EveSynapse consumes), in the
// shape ESI's /universe/factions/ used. The list comes from the
// static data (sde_factions).
type Faction struct {
	FactionID     int64  `json:"faction_id"`
	Name          string `json:"name"`
	CorporationID int64  `json:"corporation_id"` // the faction's NPC corporation, 0 when none
}

// Factions is the faction list stored as the GlobalFactions snapshot.
type Factions []Faction

// SystemKills is GET /universe/system_kills/: the last hour's
// kills per system (only systems with any are listed).
type SystemKills []struct {
	SystemID  int64 `json:"system_id"`
	ShipKills int64 `json:"ship_kills"`
	PodKills  int64 `json:"pod_kills"`
	NPCKills  int64 `json:"npc_kills"`
}

// SystemJumps is GET /universe/system_jumps/: the last hour's
// jumps into each system (only systems with any are listed).
type SystemJumps []struct {
	SystemID  int64 `json:"system_id"`
	ShipJumps int64 `json:"ship_jumps"`
}

// SovMap is GET /sovereignty/systems/: each system's holder. Null-sec
// systems name an alliance (and its holding corporation) when one
// holds them; NPC null-sec and empire space name a faction.
type SovMap []SovSystem

// SovSystem is one system's holder in a SovMap. Fields that do not
// apply are 0: an unallied corporation has no alliance, a faction
// holder has no alliance or corporation, an unclaimed system has
// none of them.
type SovSystem struct {
	SystemID      int64 `json:"system_id"`
	AllianceID    int64 `json:"alliance_id"`
	CorporationID int64 `json:"corporation_id"`
	FactionID     int64 `json:"faction_id"`
	// An alliance claim's detail, read from GET /sovereignty/systems/
	// only (the old flat /sovereignty/map/ payload had none): when
	// the holder took the system, its sovereignty hub and that hub's
	// vulnerability window, whether it is the alliance's capital,
	// and the system's development, the activity defense multiplier
	// (ADM) among it.
	ClaimedSince    time.Time `json:"claimed_since"`
	HubID           int64     `json:"hub_id"`
	VulnStart       time.Time `json:"vuln_start"`
	VulnEnd         time.Time `json:"vuln_end"`
	Capital         bool      `json:"capital"`
	ADM             float64   `json:"adm"`
	MilitaryLevel   int32     `json:"military_level"`
	IndustrialLevel int32     `json:"industrial_level"`
	StrategicLevel  int32     `json:"strategic_level"`
}

// UnmarshalJSON reads GET /sovereignty/systems/, which wraps the
// systems in solar_systems and nests each holder under claim, and
// also the flat array GET /sovereignty/map/ gave, which payloads
// stored before the move still hold.
func (m *SovMap) UnmarshalJSON(b []byte) error {
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '[' {
		var flat []SovSystem
		if err := json.Unmarshal(t, &flat); err != nil {
			return err
		}
		*m = flat
		return nil
	}
	var wrapped struct {
		SolarSystems []struct {
			SolarSystemID int64 `json:"solar_system_id"`
			Claim         struct {
				Alliance *struct {
					AllianceID     int64     `json:"alliance_id"`
					CorporationID  int64     `json:"corporation_id"`
					ClaimedSince   time.Time `json:"claimed_since"`
					SovereigntyHub *struct {
						ID                  int64 `json:"id"`
						VulnerabilityWindow *struct {
							Start time.Time `json:"start"`
							End   time.Time `json:"end"`
						} `json:"vulnerability_window"`
					} `json:"sovereignty_hub"`
					IsCapitalSystem bool `json:"is_capital_system"`
					Development     *struct {
						ActivityDefenseMultiplier float64 `json:"activity_defense_multiplier"`
						MilitaryLevel             int32   `json:"military_level"`
						IndustrialLevel           int32   `json:"industrial_level"`
						StrategicLevel            int32   `json:"strategic_level"`
					} `json:"development"`
				} `json:"alliance"`
				Faction *struct {
					FactionID int64 `json:"faction_id"`
				} `json:"faction"`
			} `json:"claim"`
		} `json:"solar_systems"`
	}
	if err := json.Unmarshal(b, &wrapped); err != nil {
		return err
	}
	out := make(SovMap, 0, len(wrapped.SolarSystems))
	for _, s := range wrapped.SolarSystems {
		row := SovSystem{SystemID: s.SolarSystemID}
		if a := s.Claim.Alliance; a != nil {
			row.AllianceID, row.CorporationID = a.AllianceID, a.CorporationID
			row.ClaimedSince, row.Capital = a.ClaimedSince, a.IsCapitalSystem
			if h := a.SovereigntyHub; h != nil {
				row.HubID = h.ID
				if w := h.VulnerabilityWindow; w != nil {
					row.VulnStart, row.VulnEnd = w.Start, w.End
				}
			}
			if d := a.Development; d != nil {
				row.ADM = d.ActivityDefenseMultiplier
				row.MilitaryLevel, row.IndustrialLevel, row.StrategicLevel = d.MilitaryLevel, d.IndustrialLevel, d.StrategicLevel
			}
		}
		if f := s.Claim.Faction; f != nil {
			row.FactionID = f.FactionID
		}
		out = append(out, row)
	}
	*m = out
	return nil
}

// SovCampaigns is GET /sovereignty/campaigns/: the sovereignty
// contests under way or about to start, each with the structure
// fought over and the defender's and attackers' scores (0 to 1).
type SovCampaigns []SovCampaign

// SovCampaign is one contest in SovCampaigns.
type SovCampaign struct {
	CampaignID      int64     `json:"campaign_id"`
	SystemID        int64     `json:"solar_system_id"`
	ConstellationID int64     `json:"constellation_id"`
	StructureID     int64     `json:"structure_id"`
	EventType       string    `json:"event_type"`
	DefenderID      int64     `json:"defender_id"`
	DefenderScore   float64   `json:"defender_score"`
	AttackersScore  float64   `json:"attackers_score"`
	StartTime       time.Time `json:"start_time"`
}

// Constellation is GET /universe/constellations/{id}/ (the slice
// EveSynapse consumes).
type Constellation struct {
	ConstellationID int64  `json:"constellation_id"`
	Name            string `json:"name"`
	RegionID        int64  `json:"region_id"`
}

// ---------------------------------------------------------------------------
// Planetary industry payloads (auth scope
// esi-planets.manage_planets.v1, the only scope CCP publishes for
// the two colony GETs). Shapes verified against CCP's ESI OpenAPI
// document (components/schemas CharactersCharacterIdPlanets*,
// UniverseSchematicsSchematicIdGet). Dates are RFC3339 strings.
// ---------------------------------------------------------------------------

// Colony is one entry of GET /characters/{id}/planets/.
type Colony struct {
	PlanetID      int64  `json:"planet_id"`
	OwnerID       int64  `json:"owner_id"` // the owning character
	SolarSystemID int64  `json:"solar_system_id"`
	PlanetType    string `json:"planet_type"` // temperate|barren|oceanic|ice|gas|lava|storm|plasma
	NumPins       int64  `json:"num_pins"`
	UpgradeLevel  int64  `json:"upgrade_level"` // command-center upgrade level 0..5
	LastUpdate    string `json:"last_update"`   // RFC3339
}

// Colonies is GET /characters/{id}/planets/.
type Colonies []Colony

// PlanetExtractorHead is one extraction head of an extractor pin.
type PlanetExtractorHead struct {
	HeadID    int64   `json:"head_id"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// PlanetExtractor is the extractor_details object of an extractor
// pin. CycleTime, QtyPerCycle and the head layout are fixed at pin
// install time, so they stay true for the pin's life.
type PlanetExtractor struct {
	ProductTypeID int64                 `json:"product_type_id"`
	CycleTime     int64                 `json:"cycle_time"` // seconds
	QtyPerCycle   int64                 `json:"qty_per_cycle"`
	Heads         []PlanetExtractorHead `json:"heads"`
}

// PlanetFactory is the factory_details object of a factory pin.
type PlanetFactory struct {
	SchematicID int64 `json:"schematic_id"`
}

// PlanetPinContent is one stored commodity of a pin. ESI only
// recalculates amounts when the colony is viewed through the game
// client, so readers must not present them as live truth, the PI
// pages omit them entirely (see planets.go).
type PlanetPinContent struct {
	TypeID int64 `json:"type_id"`
	Amount int64 `json:"amount"`
}

// PlanetPin is one pin of GET /characters/{id}/planets/{planet_id}/.
// ExpiryTime rides the pin itself (extractor pins carry it); it is
// fixed when the extractor program is installed, so expiry
// countdowns computed from it are reliable. LastCycleStart shares
// the contents staleness caveat above.
type PlanetPin struct {
	PinID            int64              `json:"pin_id"`
	TypeID           int64              `json:"type_id"`
	Latitude         float64            `json:"latitude"`     // radians from the north pole
	Longitude        float64            `json:"longitude"`    // radians
	SchematicID      int64              `json:"schematic_id"` // factory pins; mirrors FactoryDetails
	ExpiryTime       string             `json:"expiry_time"`  // RFC3339, extractor pins
	InstallTime      string             `json:"install_time"` // RFC3339
	LastCycleStart   string             `json:"last_cycle_start"`
	ExtractorDetails *PlanetExtractor   `json:"extractor_details"`
	FactoryDetails   *PlanetFactory     `json:"factory_details"`
	Contents         []PlanetPinContent `json:"contents"`
}

// PlanetLink is one link of a colony layout.
type PlanetLink struct {
	SourcePinID      int64 `json:"source_pin_id"`
	DestinationPinID int64 `json:"destination_pin_id"`
	LinkLevel        int64 `json:"link_level"`
}

// PlanetRoute is one commodity route of a colony layout.
type PlanetRoute struct {
	RouteID          int64   `json:"route_id"`
	SourcePinID      int64   `json:"source_pin_id"`
	DestinationPinID int64   `json:"destination_pin_id"`
	ContentTypeID    int64   `json:"content_type_id"`
	Quantity         float64 `json:"quantity"`
	Waypoints        []int64 `json:"waypoints"`
}

// PlanetLayout is GET /characters/{id}/planets/{planet_id}/.
type PlanetLayout struct {
	Pins   []PlanetPin   `json:"pins"`
	Links  []PlanetLink  `json:"links"`
	Routes []PlanetRoute `json:"routes"`
}

// Schematic is one PI schematic's name and cycle time, read from the
// static data (sde_schematics). Factory pins display the schematic
// name and never a guessed input list.
type Schematic struct {
	SchematicName string `json:"schematic_name"`
	CycleTime     int64  `json:"cycle_time"` // seconds per run
}

// ---------------------------------------------------------------------------
// Mail payloads (auth scope esi-mail.read_mail.v1, the
// only mail scope this app requests, no organize/send).
// Shapes verified against CCP's ESI OpenAPI document
// (components/schemas CharactersCharacterIdMail*).
// ---------------------------------------------------------------------------

// MailRecipient is one addressee of a mail header/body.
type MailRecipient struct {
	RecipientID   int64  `json:"recipient_id"`
	RecipientType string `json:"recipient_type"` // alliance|character|corporation|mailing_list
}

// MailHeader is one entry of GET /characters/{id}/mail/ (the 50
// most recent matching headers).
type MailHeader struct {
	MailID     int64           `json:"mail_id"`
	From       int64           `json:"from"` // sender character id
	Subject    string          `json:"subject"`
	Timestamp  string          `json:"timestamp"` // RFC3339
	IsRead     bool            `json:"is_read"`
	Labels     []int64         `json:"labels"` // label ids
	Recipients []MailRecipient `json:"recipients"`
}

// MailHeaders is GET /characters/{id}/mail/.
type MailHeaders []MailHeader

// Mail is GET /characters/{id}/mail/{mail_id}/: one mail with
// body. Body is EVE-flavored HTML; it is never rendered unsanitized
// (see sanitizeMailHTML in mail.go).
type Mail struct {
	From       int64           `json:"from"`
	Subject    string          `json:"subject"`
	Body       string          `json:"body"`
	Timestamp  string          `json:"timestamp"` // RFC3339
	Read       bool            `json:"read"`
	Labels     []int64         `json:"labels"`
	Recipients []MailRecipient `json:"recipients"`
}

// MailLabel is one entry of the label set: a user label with its
// unread count.
type MailLabel struct {
	LabelID     int64  `json:"label_id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	UnreadCount int64  `json:"unread_count"`
}

// MailLabels is GET /characters/{id}/mail/labels/.
type MailLabels struct {
	Labels           []MailLabel `json:"labels"`
	TotalUnreadCount int64       `json:"total_unread_count"`
}

// MailList is one entry of GET /characters/{id}/mail/lists/: a
// mailing list the character belongs to.
type MailList struct {
	MailingListID int64  `json:"mailing_list_id"`
	Name          string `json:"name"`
}

// MailLists is GET /characters/{id}/mail/lists/.
type MailLists []MailList

// ---------------------------------------------------------------------------
// Calendar + contacts payloads (auth scopes
// esi-calendar.read_calendar_events.v1 and
// esi-characters.read_contacts.v1, both long held). Shapes
// verified against CCP's ESI OpenAPI document
// (components/schemas CharactersCharacterIdCalendar* /
// CharactersCharacterIdContactsGet). Dates are RFC3339 strings.
// ---------------------------------------------------------------------------

// CalendarEventSummary is one entry of GET
// /characters/{id}/calendar/ (the next 50 chronological event
// summaries from now).
type CalendarEventSummary struct {
	EventID       int64  `json:"event_id"`
	EventDate     string `json:"event_date"` // RFC3339
	Title         string `json:"title"`
	Importance    int64  `json:"importance"`
	EventResponse string `json:"event_response"` // accepted|declined|tentative|not_responded
}

// CalendarEventSummaries is GET /characters/{id}/calendar/.
type CalendarEventSummaries []CalendarEventSummary

// CalendarEvent is GET /characters/{id}/calendar/{event_id}/.
type CalendarEvent struct {
	EventID    int64  `json:"event_id"`
	Date       string `json:"date"`     // RFC3339
	Duration   int64  `json:"duration"` // minutes
	Importance int64  `json:"importance"`
	OwnerID    int64  `json:"owner_id"`
	OwnerName  string `json:"owner_name"`
	OwnerType  string `json:"owner_type"` // eve_server|corporation|faction|character|alliance
	Response   string `json:"response"`
	Title      string `json:"title"`
	Text       string `json:"text"`
}

// CalendarAttendee is one entry of GET
// /characters/{id}/calendar/{event_id}/attendees/.
type CalendarAttendee struct {
	CharacterID   int64  `json:"character_id"`
	EventResponse string `json:"event_response"` // accepted|declined|tentative|not_responded
}

// CalendarAttendees is GET /characters/{id}/calendar/{event_id}/attendees/.
type CalendarAttendees []CalendarAttendee

// Contact is one entry of GET /characters/{id}/contacts/ (paged;
// the stored snapshot merges every page).
type Contact struct {
	ContactID   int64   `json:"contact_id"`
	ContactType string  `json:"contact_type"` // character|corporation|alliance|faction
	Standing    float64 `json:"standing"`     // -10..10
	IsBlocked   bool    `json:"is_blocked"`
	IsWatched   bool    `json:"is_watched"`
	LabelIDs    []int64 `json:"label_ids"`
}

// Contacts is GET /characters/{id}/contacts/.
type Contacts []Contact

// ---------------------------------------------------------------------------
// HTTP layer.
// ---------------------------------------------------------------------------

// Get performs a GET against ESI and JSON-decodes the response into
// out. The access token is sent as a Bearer header when non-empty and
// is never logged. Errors carry the path and status, nothing sensitive.
func (c *Client) Get(ctx context.Context, accessToken, path string, out any) error {
	body, _, err := c.FetchRaw(ctx, accessToken, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("ESI GET %s: decode: %w", path, err)
	}
	return nil
}

// request is the one place an ESI request is made. Every helper
// below goes through it, so they all identify themselves to CCP
// the same way, all feed the error budget, and all read ESI's
// answers the same way: 420/429 wrap ErrErrorLimit, a status
// outside want is a StatusError, anything else is the body.
//
// payload nil sends no body; accessToken "" sends no Authorization
// header. Token values are never logged; errors carry the method,
// path and status only.
func (c *Client) request(ctx context.Context, method, accessToken, path string, payload any, want ...int) ([]byte, http.Header, error) {
	if method != http.MethodGet {
		body, header, _, err := c.send(ctx, c.http, method, accessToken, path, payload, "", want...)
		return body, header, err
	}
	return c.cachedGet(ctx, accessToken, path, want...)
}

// requestLong is request on the bulk client (FetchRawLong's path):
// the same send, at the bulk deadline instead of the shared
// client's fast one.
func (c *Client) requestLong(ctx context.Context, method, accessToken, path string, payload any, want ...int) ([]byte, http.Header, error) {
	body, header, _, err := c.send(ctx, c.bulkClient(), method, accessToken, path, payload, "", want...)
	return body, header, err
}

// requestDirect is request without the singleflight collapse and
// the ETag cache: straight to send, with the same retry,
// error-budget and rate-limit handling. The snapshot pipeline's
// paginated and windowed fetches ride it, because a per-page ETag
// does not stand for the merged whole and those datasets are
// always downloaded in full (see
// TestPaginatedSnapshotsAreNeverConditional).
func (c *Client) requestDirect(ctx context.Context, method, accessToken, path string, payload any, want ...int) ([]byte, http.Header, error) {
	body, header, _, err := c.send(ctx, c.http, method, accessToken, path, payload, "", want...)
	return body, header, err
}

// send is request with two additions for conditional fetches: it
// sends ifNoneMatch (when not empty) as If-None-Match, and it
// reports which of the wanted statuses came back.
//
// Idempotent reads (GET, HEAD) are retried twice on transport failures
// and 5xx answers, so a transient ESI failure does not cost the dataset
// a whole worker cycle. The wait honors ESI's Retry-After header
// (capped), else backs off 500ms, 1s. Writes are never retried (a
// repeated POST could send a mail twice), and neither are 420/429:
// those wrap ErrErrorLimit, and the worker backs off until the next
// cycle on those by contract.
func (c *Client) send(ctx context.Context, hc *http.Client, method, accessToken, path string, payload any, ifNoneMatch string, want ...int) (body []byte, header http.Header, status int, err error) {
	var raw []byte
	if payload != nil {
		raw, err = json.Marshal(payload)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("ESI %s %s: encode: %w", method, path, err)
		}
	}
	retryable := method == http.MethodGet || method == http.MethodHead
	backoffs := sendRetryBackoffs
	if c.RetryBackoffs != nil {
		backoffs = c.RetryBackoffs
	}
	var attempt int
	for {
		body, header, status, err = c.sendOnce(ctx, hc, method, accessToken, path, raw, ifNoneMatch, want)
		if err == nil || !retryable || attempt >= len(backoffs) {
			return body, header, status, err
		}
		wait, ok := retryWait(err, header, backoffs[attempt])
		if !ok {
			return body, header, status, err
		}
		attempt++
		select {
		case <-ctx.Done():
			return nil, nil, 0, fmt.Errorf("ESI %s %s: %w", method, path, ctx.Err())
		case <-time.After(wait):
		}
	}
}

// retryWait reports whether a failed read is worth another attempt
// and how long to wait first: transport failures and 500/502/503/504
// answers are, anything else (4xx, the error limit, a canceled
// context) is not. ESI's Retry-After answer, when present, sets the
// wait (capped); without one the caller's backoff stands.
func retryWait(err error, header http.Header, backoff time.Duration) (time.Duration, bool) {
	if se, ok := errors.AsType[*StatusError](err); ok {
		switch se.Code {
		case http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		default:
			return 0, false
		}
	} else if !isTransportError(err) {
		return 0, false
	}
	if wait, ok := parseRetryAfter(header.Get("Retry-After")); ok {
		if wait > maxRetryAfter {
			wait = maxRetryAfter
		}
		return wait, true
	}
	return backoff, true
}

// maxRetryAfter caps the wait ESI can ask for before a retry: the
// worker cycle has its own deadlines, and a minute-plus sleep on
// one dataset would stall everything behind it.
const maxRetryAfter = 10 * time.Second

// sendRetryBackoffs is the wait before each read retry when ESI
// sends no Retry-After. A var so tests can run retries without
// sleeping (the suite is sequential, so overriding with a cleanup
// restore is safe).
var sendRetryBackoffs = []time.Duration{500 * time.Millisecond, time.Second}

// isTransportError reports whether err came from the HTTP transport
// itself (dial, TLS, reset) rather than from ESI answering: only
// then is the attempt known not to have happened.
func isTransportError(err error) bool {
	var se *StatusError
	if errors.As(err, &se) || errors.Is(err, ErrErrorLimit) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	return true
}

// parseRetryAfter reads a Retry-After header value: seconds, or an
// HTTP date. It reports false when the value is missing or junk.
func parseRetryAfter(value string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second, true
	}
	if when, err := http.ParseTime(value); err == nil {
		wait := max(time.Until(when), 0)
		return wait, true
	}
	return 0, false
}

// sendOnce makes one ESI request and reads its answer the one way:
// 420/429 wrap ErrErrorLimit, a status outside want is a StatusError,
// anything else is the body.
func (c *Client) sendOnce(ctx context.Context, hc *http.Client, method, accessToken, path string, raw []byte, ifNoneMatch string, want []int) (body []byte, header http.Header, status int, err error) {
	if retiredStaticRoute(path) {
		return nil, nil, http.StatusNotFound, retiredRouteError(method, path)
	}
	// ESI's limits, seen coming (ratelimit.go): refused here rather
	// than by ESI.
	if err := c.preflight(ctx, method, path, time.Now()); err != nil {
		return nil, nil, 0, err
	}
	c.noteCall()
	defer func() { c.noteCallOutcome(method, path, status, err) }()
	var reqBody io.Reader
	if raw != nil {
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reqBody)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent())
	req.Header.Set("X-Compatibility-Date", compatibilityDate)
	if raw != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("ESI %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	c.trackErrorBudget(resp.Header)
	c.trackRateHeaders(routeOf(method, path), characterFrom(ctx), resp.Header, time.Now())
	body, err = io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("ESI %s %s: read body: %w", method, path, err)
	}
	if len(body) > 8<<20 {
		return nil, nil, 0, fmt.Errorf("ESI %s %s: response body exceeds 8 MiB limit", method, path)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		// One character's budget, not everybody's (ratelimit.go).
		c.noteRateLimited(routeOf(method, path), characterFrom(ctx), resp.Header, time.Now())
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("ESI %s %s: status %d: %w (%w)", method, path, resp.StatusCode, ErrErrorLimit, ErrRateLimited)
	}
	if resp.StatusCode == 420 {
		c.noteHardLimit(time.Now())
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("ESI %s %s: status %d: %w", method, path, resp.StatusCode, ErrErrorLimit)
	}
	if slices.Contains(want, resp.StatusCode) {
		return body, resp.Header, resp.StatusCode, nil
	}
	return nil, resp.Header, resp.StatusCode, &StatusError{Method: method, Path: path, Code: resp.StatusCode, Detail: esiErrorDetail(body)}
}

// esiErrorDetail pulls the human-readable "error" text out of an ESI
// error body ({"error": "..."}), shortened, or "" when there is none.
func esiErrorDetail(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	detail := strings.TrimSpace(e.Error)
	if r := []rune(detail); len(r) > 200 {
		detail = string(r[:200]) + "…"
	}
	return detail
}

// fetchIfChanged GETs path, offering ESI the ETag of the copy
// already stored (etag; "" when there is none, which makes this an
// ordinary fetch). When that copy is still current ESI answers 304
// Not Modified with no body and notModified is true: the caller
// keeps what it has and only renews its cache window from the
// headers. A 304 is not an error and does not count against the
// error limit.
func (c *Client) fetchIfChanged(ctx context.Context, accessToken, path, etag string) (body []byte, header http.Header, notModified bool, err error) {
	want := []int{http.StatusOK}
	if etag != "" {
		want = append(want, http.StatusNotModified)
	}
	body, header, status, err := c.send(ctx, c.http, http.MethodGet, accessToken, path, nil, etag, want...)
	if err != nil {
		return nil, header, false, err
	}
	if status == http.StatusNotModified {
		return nil, header, true, nil
	}
	return body, header, false, nil
}

// cacheWindowEnd is when a response stops being current: its
// Expires header, else the max-age in its Cache-Control, else
// five minutes from now when ESI sent neither.
func cacheWindowEnd(header http.Header) time.Time {
	if exp := header.Get("Expires"); exp != "" {
		if t, err := http.ParseTime(exp); err == nil {
			return t
		}
	}
	for part := range strings.SplitSeq(header.Get("Cache-Control"), ",") {
		part = strings.TrimSpace(part)
		if v, ok := strings.CutPrefix(part, "max-age="); ok {
			if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
				return time.Now().Add(time.Duration(secs) * time.Second)
			}
		}
	}
	return time.Now().Add(5 * time.Minute)
}

// FetchRaw GETs path from ESI and returns the raw body and response
// headers (Expires drives snapshot bookkeeping). Non-200 statuses are
// errors; 420/429 wrap ErrErrorLimit.
func (c *Client) FetchRaw(ctx context.Context, accessToken, path string) ([]byte, http.Header, error) {
	return c.request(ctx, http.MethodGet, accessToken, path, nil, http.StatusOK)
}

// FetchRawLong is FetchRaw for bulk reads: the same request, error
// budget and retry contract, but riding the bulk client
// (SetBulkHTTPClient) so a large page on a slow route gets the long
// bulk deadline and its own connections instead of the shared
// client's 10s fast failure. Small calls must keep FetchRaw; this
// path is for the large bodies: the region sweep's whole-book pages
// and the /markets/prices/ guide.
func (c *Client) FetchRawLong(ctx context.Context, accessToken, path string) ([]byte, http.Header, error) {
	return c.requestLong(ctx, http.MethodGet, accessToken, path, nil, http.StatusOK)
}

// FetchHistoryRaw GETs one market history path over the history
// client (SetHistoryHTTPClient), outside the shared cache: the walk
// reads every pair once a day and nothing else asks for the body, so
// caching it would only push live entries out. The error budget and
// retry contract are FetchRaw's.
func (c *Client) FetchHistoryRaw(ctx context.Context, path string) ([]byte, http.Header, error) {
	hc := c.historyHTTP
	if hc == nil {
		hc = c.http
	}
	body, header, _, err := c.send(ctx, hc, http.MethodGet, "", path, nil, "", http.StatusOK)
	return body, header, err
}

// FetchRawOnce is one plain GET outside the shared cache: for bulk
// reads of immutable documents (a killmail by id and hash) that no
// other reader will ask for again, so they never push live entries
// out of the bounded cache.
func (c *Client) FetchRawOnce(ctx context.Context, path string) ([]byte, http.Header, error) {
	return c.fetchRawDirect(ctx, "", path)
}

// fetchRawDirect is FetchRaw without the singleflight collapse
// and the ETag cache: one plain GET, always downloaded in full.
// Only the snapshot pipeline's paginated and windowed fetches
// use it (fetchAllPages, fetchJournalWindow, fetchTxnsWindow);
// every other reader wants the cache.
func (c *Client) fetchRawDirect(ctx context.Context, accessToken, path string) ([]byte, http.Header, error) {
	return c.requestDirect(ctx, http.MethodGet, accessToken, path, nil, http.StatusOK)
}

// trackErrorBudget records ESI's X-Esi-Error-Limit-Remain/Reset
// headers. Called on every response, in request;
// workers consult ErrorBudgetLow before spending budget.
func (c *Client) trackErrorBudget(h http.Header) {
	remainStr := h.Get("X-Esi-Error-Limit-Remain")
	resetStr := h.Get("X-Esi-Error-Limit-Reset")
	if remainStr == "" && resetStr == "" {
		return
	}
	c.errBudgetMu.Lock()
	defer c.errBudgetMu.Unlock()
	if remainStr != "" {
		if n, err := strconv.Atoi(remainStr); err == nil {
			c.errBudgetRemain = n
		}
	}
	if resetStr != "" {
		if n, err := strconv.Atoi(resetStr); err == nil {
			c.errBudgetReset = time.Now().Unix() + int64(n)
		}
	}
}

// hardLimitHold is how long after a 420 everything stays held: ESI's
// error-limit window is a minute.
const hardLimitHold = time.Minute

// noteHardLimit records a 420: the whole application's error limit.
func (c *Client) noteHardLimit(now time.Time) {
	c.errBudgetMu.Lock()
	c.hardLimitAt = now
	c.errBudgetMu.Unlock()
}

// HardLimitActive reports whether ESI's application-wide error limit
// is in force: a 420 within the last minute, or an error budget nearly
// spent. A rate limit (429, or a bucket held at its reserve) is about
// one group of routes for one character and is not this: work outside
// that bucket should carry on.
func (c *Client) HardLimitActive(now time.Time) bool {
	c.errBudgetMu.RLock()
	at := c.hardLimitAt
	c.errBudgetMu.RUnlock()
	if !at.IsZero() && now.Sub(at) < hardLimitHold {
		return true
	}
	return c.ErrorBudgetLow()
}

// ErrorBudgetLow reports whether ESI's error budget is exhausted or
// nearly so. Workers should check this before spending fetch budget
// and back off until the reset time instead of discovering 420s.
func (c *Client) ErrorBudgetLow() bool {
	c.errBudgetMu.RLock()
	defer c.errBudgetMu.RUnlock()
	// Never observed a budget header yet: not low.
	if c.errBudgetReset == 0 {
		return false
	}
	// Budget already reset: not low.
	if time.Now().Unix() >= c.errBudgetReset {
		return false
	}
	return c.errBudgetRemain <= 5
}

// ErrorBudgetStatus returns the last observed remain count and reset
// time for status displays. Zero values mean no header seen yet.
func (c *Client) ErrorBudgetStatus() (remain int, resetUnix int64) {
	c.errBudgetMu.RLock()
	defer c.errBudgetMu.RUnlock()
	return c.errBudgetRemain, c.errBudgetReset
}

// PostJSON POSTs payload as JSON to a public ESI endpoint and
// decodes the 200 response into out. Used by POST /universe/ids/
// for exact name → ID resolution and POST /characters/affiliation/;
// no token, the endpoints are public.
func (c *Client) PostJSON(ctx context.Context, path string, payload any, out any) error {
	body, _, err := c.request(ctx, http.MethodPost, "", path, payload, http.StatusOK)
	if err != nil {
		return err
	}
	return decodeESI(http.MethodPost, path, body, out)
}

// PostJSONAuthed is the authenticated-write path: POST with a
// bearer token to an endpoint that answers 201 Created (saving a
// fitting, sending a mail). A 403 surfaces as StatusError so
// callers can tell a missing scope from a bad payload.
//
// The response is decoded into out; pass nil when the caller has
// no use for it. What a 201 carries differs by endpoint, an object
// for a new fitting, a bare number for a new mail, and a caller
// that does not need it should not fail on its shape.
func (c *Client) PostJSONAuthed(ctx context.Context, accessToken, path string, payload any, out any) error {
	body, _, err := c.request(ctx, http.MethodPost, accessToken, path, payload, http.StatusCreated)
	if err != nil {
		return err
	}
	return decodeESI(http.MethodPost, path, body, out)
}

// PostAuthedNoContent is the authenticated-write path for
// endpoints that answer a bare success with no body (the
// /ui/openwindow/ routes answer 204 No Content): any 2xx is
// success, and a 403 surfaces as StatusError so callers can
// tell a missing scope from a bad request. Kept separate from
// PostJSONAuthed, whose callers are promised a 201 with a body
// shape they may decode.
func (c *Client) PostAuthedNoContent(ctx context.Context, accessToken, path string, payload any) error {
	_, _, err := c.request(ctx, http.MethodPost, accessToken, path, payload,
		http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent)
	return err
}

// PutJSONAuthed is the PUT counterpart of PostJSONAuthed (Issue 26:
// PUT /characters/{id}/mail/{mail_id}/ to mark mail read). Any 2xx
// is success; a 403 surfaces as StatusError so callers can tell a
// missing scope from a bad payload.
func (c *Client) PutJSONAuthed(ctx context.Context, accessToken, path string, payload any) error {
	_, _, err := c.request(ctx, http.MethodPut, accessToken, path, payload,
		http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent)
	return err
}

// decodeESI unmarshals a response body into out (nil: the caller
// does not want it).
func decodeESI(method, path string, body []byte, out any) error {
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("ESI %s %s: decode: %w", method, path, err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Per-character snapshot cache.
// ---------------------------------------------------------------------------

// snapshotPath maps a snapshot kind to its ESI path for a character.
func snapshotPath(characterID int64, kind string) string {
	switch kind {
	case SnapProfile:
		return fmt.Sprintf("/characters/%d/", characterID)
	case SnapSkills:
		return fmt.Sprintf("/characters/%d/skills/", characterID)
	case SnapStandings:
		return fmt.Sprintf("/characters/%d/standings/", characterID)
	case SnapSkillqueue:
		return fmt.Sprintf("/characters/%d/skillqueue/", characterID)
	case SnapAttributes:
		return fmt.Sprintf("/characters/%d/attributes/", characterID)
	case SnapWallet:
		return fmt.Sprintf("/characters/%d/wallet/", characterID)
	case SnapAssets:
		return fmt.Sprintf("/characters/%d/assets/", characterID)
	case SnapLocation:
		return fmt.Sprintf("/characters/%d/location/", characterID)
	case SnapShip:
		return fmt.Sprintf("/characters/%d/ship/", characterID)
	case SnapOnline:
		return fmt.Sprintf("/characters/%d/online/", characterID)
	case SnapClones:
		return fmt.Sprintf("/characters/%d/clones/", characterID)
	case SnapImplants:
		return fmt.Sprintf("/characters/%d/implants/", characterID)
	case SnapFittings:
		return fmt.Sprintf("/characters/%d/fittings/", characterID)
	case SnapCorpRoles:
		return fmt.Sprintf("/characters/%d/roles/", characterID)
	case SnapFatigue:
		return fmt.Sprintf("/characters/%d/fatigue/", characterID)
	case SnapKillmails:
		return fmt.Sprintf("/characters/%d/killmails/recent/", characterID)
	case SnapWalletJournal:
		return fmt.Sprintf("/characters/%d/wallet/journal/", characterID)
	case SnapWalletTxns:
		return fmt.Sprintf("/characters/%d/wallet/transactions/", characterID)
	case SnapOrders:
		return fmt.Sprintf("/characters/%d/orders/", characterID)
	case SnapOrdersHistory:
		return fmt.Sprintf("/characters/%d/orders/history/", characterID)
	case SnapContracts:
		return fmt.Sprintf("/characters/%d/contracts/", characterID)
	case SnapIndustryJobs:
		return fmt.Sprintf("/characters/%d/industry/jobs/?include_completed=true", characterID)
	case SnapBlueprints:
		return fmt.Sprintf("/characters/%d/blueprints/", characterID)
	case SnapMining:
		return fmt.Sprintf("/characters/%d/mining/", characterID)
	case SnapLoyalty:
		return fmt.Sprintf("/characters/%d/loyalty/points/", characterID)
	case SnapPlanets:
		return fmt.Sprintf("/characters/%d/planets/", characterID)
	case SnapMail:
		return fmt.Sprintf("/characters/%d/mail/", characterID)
	case SnapMailLabels:
		return fmt.Sprintf("/characters/%d/mail/labels/", characterID)
	case SnapMailLists:
		return fmt.Sprintf("/characters/%d/mail/lists/", characterID)
	case SnapCalendar:
		return fmt.Sprintf("/characters/%d/calendar/", characterID)
	case SnapContacts:
		return fmt.Sprintf("/characters/%d/contacts/", characterID)
	}
	// Suffix-keyed kinds: the entity id travels in the kind
	// (planet_layout_<planet id>, mail_body_<mail id>,
	// calendar_event_<event id>, calendar_attendees_<event id>).
	if planetID, ok := kindSuffixID(kind, SnapPlanetLayoutPrefix); ok {
		return fmt.Sprintf("/characters/%d/planets/%d/", characterID, planetID)
	}
	if mailID, ok := kindSuffixID(kind, SnapMailBodyPrefix); ok {
		return fmt.Sprintf("/characters/%d/mail/%d/", characterID, mailID)
	}
	if eventID, ok := kindSuffixID(kind, SnapCalendarEventPrefix); ok {
		return fmt.Sprintf("/characters/%d/calendar/%d/", characterID, eventID)
	}
	if eventID, ok := kindSuffixID(kind, SnapCalendarAttPrefix); ok {
		return fmt.Sprintf("/characters/%d/calendar/%d/attendees/", characterID, eventID)
	}
	return ""
}

// SnapshotFresh reports whether the snapshot's cached_until is still in
// the future. A missing expiry counts as stale.
func SnapshotFresh(snap db.CharacterSnapshot) bool {
	return CacheWindowOpen(snap.CachedUntil)
}

// CacheWindowOpen reports whether a stored cached_until is still in
// the future. It is SnapshotFresh for readers that hold only a
// snapshot's bookkeeping, not the snapshot.
func CacheWindowOpen(cachedUntil sql.NullTime) bool {
	return cachedUntil.Valid && time.Now().Before(cachedUntil.Time)
}

// FetchAndStoreSnapshot fetches the kind's ESI path with a valid token
// and stores the raw payload, honoring the response Expires header as
// cached_until (fallback: now + 5 minutes when ESI doesn't send one).
//
// Every dataset is fetched conditionally: ESI is offered the ETag
// the stored copy came with (one per page for a paginated set,
// page 1's for the newest-first wallet windows), and when nothing
// has changed it answers 304 with no body. The payload then stays
// as it is, only its cache window is renewed, and the character is
// not marked changed, so nothing downstream recomputes.
func (c *Client) FetchAndStoreSnapshot(ctx context.Context, ch db.Character, kind string) error {
	_, _, err := c.refreshSnapshot(ctx, ch, kind, true)
	return err
}

// refreshSnapshot is FetchAndStoreSnapshot for callers that want
// the outcome: the fresh payload, or notModified when ESI said the
// stored one is still current (the payload is then not returned;
// the caller already has it or does not need it). conditional false
// forces a full download, for a stored copy that turned out to be
// unusable, which a 304 would only confirm.
func (c *Client) refreshSnapshot(ctx context.Context, ch db.Character, kind string, conditional bool) (body []byte, notModified bool, err error) {
	path := snapshotPath(ch.CharacterID, kind)
	if path == "" {
		return nil, false, fmt.Errorf("unknown snapshot kind %q", kind)
	}

	token, err := c.tokens(ctx, ch)
	if err != nil {
		return nil, false, err
	}

	// Every dataset is fetched conditionally against the ETag the
	// stored copy came with: one ETag for a single response, one per
	// page for a paginated set, and page 1's for the newest-first
	// wallet windows. An unchanged answer renews the window only.
	etag := ""
	if conditional {
		etag = c.storedSnapshotETag(ctx, ch.CharacterID, kind)
	}
	var header http.Header
	newETag := ""
	switch kind {
	case SnapAssets, SnapContracts, SnapBlueprints, SnapMining, SnapContacts:
		// Paginated; the stored snapshot is the merged array so
		// downstream code sees one flat list.
		body, header, newETag, notModified, err = c.fetchAllPagesIfChanged(ctx, token, path, etag)
	case SnapWalletJournal:
		// Paginated, but only a bounded recent window is stored.
		body, header, newETag, notModified, err = c.fetchJournalWindow(ctx, token, path, etag)
	case SnapWalletTxns:
		// Steps backward via from_id; bounded recent window.
		body, header, newETag, notModified, err = c.fetchTxnsWindow(ctx, token, path, etag)
	default:
		body, header, notModified, err = c.fetchIfChanged(ctx, token, path, etag)
		if err == nil {
			newETag = header.Get("ETag")
		}
	}
	if err != nil {
		return nil, false, err
	}

	now := time.Now().UTC()
	cachedUntil := cacheWindowEnd(header).UTC()
	if notModified {
		if err := c.keepSnapshot(ctx, ch.CharacterID, kind, now, cachedUntil); err != nil {
			return nil, false, err
		}
		return nil, true, nil
	}

	if err := c.queries.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: ch.CharacterID,
		Kind:        kind,
		Payload:     string(body),
		FetchedAt:   now,
		CachedUntil: sql.NullTime{Time: cachedUntil, Valid: true},
		Etag:        newETag,
	}); err != nil {
		return nil, false, fmt.Errorf("store %s snapshot for character %d: %w", kind, ch.CharacterID, err)
	}
	c.changes.note(ch.CharacterID)
	return body, false, nil
}

// storedSnapshotETag is the ETag the stored snapshot came with, or
// "" when there is no snapshot, it has none, or it cannot be read
// , every one of which simply means "fetch it in full".
func (c *Client) storedSnapshotETag(ctx context.Context, characterID int64, kind string) string {
	etag, err := c.queries.GetSnapshotETag(ctx, db.GetSnapshotETagParams{CharacterID: characterID, Kind: kind})
	if err != nil {
		return ""
	}
	return etag
}

// keepSnapshot renews the cache window of a snapshot ESI reported
// unchanged, leaving its payload and ETag as they are.
func (c *Client) keepSnapshot(ctx context.Context, characterID int64, kind string, now, cachedUntil time.Time) error {
	n, err := c.queries.TouchSnapshot(ctx, db.TouchSnapshotParams{
		FetchedAt:   now,
		CachedUntil: sql.NullTime{Time: cachedUntil, Valid: true},
		CharacterID: characterID,
		Kind:        kind,
	})
	if err != nil {
		return fmt.Errorf("renew %s snapshot for character %d: %w", kind, characterID, err)
	}
	if n == 0 {
		// The row went away between the request and the answer (the
		// character was unlinked). There is nothing to renew.
		return fmt.Errorf("renew %s snapshot for character %d: the snapshot is gone", kind, characterID)
	}
	return nil
}

// corpSnapshotPath maps a corporation snapshot kind to its ESI
// path for a corporation, reporting whether the endpoint paginates
// (assets/orders/structures merge every page into one stored
// array, exactly like character assets) and whether the kind is
// known at all. The journal/transactions kinds carry their wallet
// division as a suffix (corp_journal_3). Everything else is a
// single fetch: the killmail list page shows the most recent
// entries first, and journal/transactions pages render "recent"
// views, so page 1 is the whole story for both.
func corpSnapshotPath(corporationID int64, kind string) (path string, paginated bool, ok bool) {
	switch kind {
	case SnapCorpInfo:
		return fmt.Sprintf("/corporations/%d/", corporationID), false, true
	case SnapCorpMembers:
		return fmt.Sprintf("/corporations/%d/members/", corporationID), false, true
	case SnapCorpMemberTracking:
		return fmt.Sprintf("/corporations/%d/membertracking/", corporationID), false, true
	case SnapCorpWallets:
		return fmt.Sprintf("/corporations/%d/wallets/", corporationID), false, true
	case SnapCorpOrders:
		return fmt.Sprintf("/corporations/%d/orders/", corporationID), true, true
	case SnapCorpAssets:
		return fmt.Sprintf("/corporations/%d/assets/", corporationID), true, true
	case SnapCorpDivisions:
		return fmt.Sprintf("/corporations/%d/divisions/", corporationID), false, true
	case SnapCorpStructures:
		return fmt.Sprintf("/corporations/%d/structures/", corporationID), true, true
	case SnapCorpContracts:
		return fmt.Sprintf("/corporations/%d/contracts/", corporationID), true, true
	case SnapCorpIndustryJobs:
		return fmt.Sprintf("/corporations/%d/industry/jobs/?include_completed=true", corporationID), true, true
	case SnapCorpKillmails:
		return fmt.Sprintf("/corporations/%d/killmails/recent/", corporationID), false, true
	}
	if division, found := parseDivisionKind(kind, SnapCorpJournalPrefix); found {
		return fmt.Sprintf("/corporations/%d/wallets/%d/journal/", corporationID, division), false, true
	}
	if division, found := parseDivisionKind(kind, SnapCorpTxnsPrefix); found {
		return fmt.Sprintf("/corporations/%d/wallets/%d/transactions/", corporationID, division), false, true
	}
	return "", false, false
}

// CorpSnapshotNeedsProvenance identifies the corp datasets used by personal
// accounting. Old per-character snapshots cannot establish which corporation
// supplied their payload and must be refreshed before these uses read them.
func CorpSnapshotNeedsProvenance(kind string) bool {
	switch kind {
	case SnapCorpAssets, SnapCorpWallets, SnapCorpDivisions, SnapCorpStructures, SnapCorpInfo, SnapCorpIndustryJobs:
		return true
	default:
		return false
	}
}

// parseDivisionKind extracts the wallet division (1..7) from a
// per-division snapshot kind ("corp_journal_3"); anything outside
// 1..7 or unparseable is not a division kind.
func parseDivisionKind(kind, prefix string) (int64, bool) {
	if !strings.HasPrefix(kind, prefix) {
		return 0, false
	}
	d, err := strconv.ParseInt(strings.TrimPrefix(kind, prefix), 10, 64)
	if err != nil || d < 1 || d > 7 {
		return 0, false
	}
	return d, true
}

// FetchAndStoreCorpSnapshot is FetchAndStoreSnapshot for the
// corporation endpoints: the payload is fetched with ch's access
// token against ch's corporation and stored under ch's character
// ID + kind (corp data rides the per-character snapshot table,
// see the SnapCorp* kind comments). A 403 comes back as a
// StatusError (see IsForbidden): the caller records the missing
// in-game role and leaves the cache untouched.
func (c *Client) FetchAndStoreCorpSnapshot(ctx context.Context, ch db.Character, corporationID, membershipGeneration int64, kind string) error {
	path, paginated, known := corpSnapshotPath(corporationID, kind)
	if !known {
		return fmt.Errorf("unknown corp snapshot kind %q", kind)
	}

	token, err := c.tokens(ctx, ch)
	if err != nil {
		return err
	}

	// Single-response datasets are fetched conditionally, like the
	// character ones (see FetchAndStoreSnapshot).
	var body []byte
	var header http.Header
	notModified := false
	etag := ""
	started := time.Now().UTC()
	stored := ""
	verified := CorpSnapshotNeedsProvenance(kind)
	corp := sql.NullInt64{Int64: corporationID, Valid: true}
	if verified {
		if snap, err := c.queries.GetVerifiedCorpSnapshot(ctx, db.GetVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, Kind: kind, CorporationID: corp,
		}); err == nil && ValidCorpSnapshotPayload(kind, []byte(snap.Payload)) {
			stored = snap.Etag
		}
	} else {
		stored = c.storedSnapshotETag(ctx, ch.CharacterID, kind)
	}
	if paginated {
		body, header, etag, notModified, err = c.fetchAllPagesIfChanged(ctx, token, path, stored)
	} else {
		body, header, notModified, err = c.fetchIfChanged(ctx, token, path, stored)
		if err == nil {
			etag = header.Get("ETag")
		}
	}
	if err != nil {
		return err
	}
	if !notModified && !ValidCorpSnapshotPayload(kind, body) {
		return fmt.Errorf("ESI GET %s: invalid %s payload", path, kind)
	}

	now := time.Now().UTC()
	cachedUntil := cacheWindowEnd(header).UTC()
	if notModified {
		if verified {
			n, err := c.queries.TouchVerifiedCorpSnapshot(ctx, db.TouchVerifiedCorpSnapshotParams{
				CharacterID: ch.CharacterID, Kind: kind, CorporationID: corp, Etag: stored,
				MembershipGeneration: membershipGeneration, FetchedAt: started, CachedUntil: sql.NullTime{Time: cachedUntil, Valid: true},
			})
			if err != nil {
				return fmt.Errorf("renew verified %s snapshot: %w", kind, err)
			}
			if n == 0 {
				return fmt.Errorf("renew verified %s snapshot: source changed", kind)
			}
			return nil
		}
		return c.keepSnapshot(ctx, ch.CharacterID, kind, now, cachedUntil)
	}

	if verified {
		n, err := c.queries.UpsertVerifiedCorpSnapshot(ctx, db.UpsertVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, Kind: kind, CorporationID: corp,
			MembershipGeneration: membershipGeneration,
			Payload:              string(body), FetchedAt: started,
			CachedUntil: sql.NullTime{Time: cachedUntil, Valid: true}, Etag: etag,
		})
		if err != nil {
			return fmt.Errorf("store verified %s snapshot for character %d: %w", kind, ch.CharacterID, err)
		}
		if n == 0 {
			return fmt.Errorf("store verified %s snapshot for character %d: source changed", kind, ch.CharacterID)
		}
		c.changes.note(ch.CharacterID)
		return nil
	}

	if err := c.queries.UpsertSnapshot(ctx, db.UpsertSnapshotParams{
		CharacterID: ch.CharacterID,
		Kind:        kind,
		Payload:     string(body),
		FetchedAt:   now,
		CachedUntil: sql.NullTime{Time: cachedUntil, Valid: true},
		Etag:        etag,
	}); err != nil {
		return fmt.Errorf("store %s snapshot for character %d: %w", kind, ch.CharacterID, err)
	}
	c.changes.note(ch.CharacterID)
	return nil
}

// FetchCorpAssetNames resolves player-given names for corporation
// asset items via POST /corporations/{id}/assets/names/ (ESI
// accepts at most 1,000 item IDs per call; the worker bounds its
// per-cycle batches). The endpoint needs the Director role,
// like the corporation assets list itself.
func (c *Client) FetchCorpAssetNames(ctx context.Context, ch db.Character, corporationID int64, itemIDs []int64) ([]AssetName, error) {
	token, err := c.tokens(ctx, ch)
	if err != nil {
		return nil, err
	}
	var out []AssetName
	path := fmt.Sprintf("/corporations/%d/assets/names/", corporationID)
	body, _, err := c.request(ctx, http.MethodPost, token, path, itemIDs, http.StatusOK)
	if err != nil {
		return nil, err
	}
	if err := decodeESI(http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FetchCharacterAssetNames resolves player-given names for a
// character's own asset items (ships, renamed containers) via
// POST /characters/{id}/assets/names/. ESI accepts at most 1,000 item
// IDs per call and rejects the whole batch when one of them is not
// the character's.
func (c *Client) FetchCharacterAssetNames(ctx context.Context, ch db.Character, itemIDs []int64) ([]AssetName, error) {
	token, err := c.tokens(ctx, ch)
	if err != nil {
		return nil, err
	}
	var out []AssetName
	path := fmt.Sprintf("/characters/%d/assets/names/", ch.CharacterID)
	body, _, err := c.request(ctx, http.MethodPost, token, path, itemIDs, http.StatusOK)
	if err != nil {
		return nil, err
	}
	if err := decodeESI(http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// pagedETagPrefix marks a stored ETag that lists one ETag per page
// of a paginated dataset, newline separated, in page order.
const pagedETagPrefix = "pages:"

// encodePagedETags packs per-page ETags for storage; "" when any
// page came without one (the dataset is then fetched in full).
func encodePagedETags(etags []string) string {
	if slices.Contains(etags, "") {
		return ""
	}
	return pagedETagPrefix + strings.Join(etags, "\n")
}

// decodePagedETags unpacks encodePagedETags; nil for anything else.
func decodePagedETags(stored string) []string {
	if !strings.HasPrefix(stored, pagedETagPrefix) {
		return nil
	}
	return strings.Split(strings.TrimPrefix(stored, pagedETagPrefix), "\n")
}

// fetchAllPagesIfChanged GETs every page of a paginated ESI endpoint
// (page count from the X-Pages header of the first response),
// offering ESI each page's stored ETag; with none stored it is a
// plain read of every page. When every page answers 304 and the page count is the
// one stored, the dataset is unchanged: notModified is true and no
// body is returned. Once a page has changed, the rest are asked in
// full, and pages that answered 304 are read again for the merge.
// It returns the merged array, page 1's headers and the per-page
// ETags to store.
func (c *Client) fetchAllPagesIfChanged(ctx context.Context, token, path, stored string) (body []byte, header http.Header, etag string, notModified bool, err error) {
	prev := decodePagedETags(stored)
	ifNoneMatch := func(page int, changed bool) string {
		if changed || page > len(prev) {
			return ""
		}
		return prev[page-1]
	}
	pageBody, header, nm, err := c.fetchIfChanged(ctx, token, path, ifNoneMatch(1, false))
	if err != nil {
		return nil, nil, "", false, err
	}
	if !nm {
		if err := validatePagedPage(path, pageBody); err != nil {
			return nil, nil, "", false, err
		}
	}
	pages := 1
	if xp := header.Get("X-Pages"); xp != "" {
		if n, aerr := strconv.Atoi(xp); aerr == nil && n > 1 {
			pages = n
		}
	}
	// Each page arrives capped at 8MB, and the pages together are
	// capped too, counted as they arrive: a runaway page count (or
	// a lying X-Pages) must not balloon memory for one dataset.
	const maxMergedBytes = 64 << 20
	total := len(pageBody)
	tooBig := func() error {
		return fmt.Errorf("ESI GET %s: merged pages exceed %d bytes", path, maxMergedBytes)
	}
	bodies := make([][]byte, pages)
	etags := make([]string, pages)
	unchanged := make([]bool, pages)
	bodies[0], etags[0], unchanged[0] = pageBody, header.Get("ETag"), nm
	if nm {
		etags[0] = prev[0]
	}
	changed := !nm || pages != len(prev)
	for page := 2; page <= pages; page++ {
		b, h, nm, err := c.fetchIfChanged(ctx, token, withPageParam(path, page), ifNoneMatch(page, changed))
		if err != nil {
			return nil, nil, "", false, err
		}
		if !nm {
			if err := validatePagedPage(path, b); err != nil {
				return nil, nil, "", false, err
			}
		}
		bodies[page-1], etags[page-1], unchanged[page-1] = b, h.Get("ETag"), nm
		if total += len(b); total > maxMergedBytes {
			return nil, nil, "", false, tooBig()
		}
		if nm {
			etags[page-1] = prev[page-1]
		} else {
			changed = true
		}
	}
	if !changed {
		return nil, header, stored, true, nil
	}
	for i := range bodies {
		if !unchanged[i] {
			continue
		}
		p := path
		if i > 0 {
			p = withPageParam(path, i+1)
		}
		b, h, err := c.fetchRawDirect(ctx, token, p)
		if err != nil {
			return nil, nil, "", false, err
		}
		if err := validatePagedPage(path, b); err != nil {
			return nil, nil, "", false, err
		}
		bodies[i], etags[i] = b, h.Get("ETag")
		if total += len(b); total > maxMergedBytes {
			return nil, nil, "", false, tooBig()
		}
	}
	if pages == 1 {
		return bodies[0], header, encodePagedETags(etags), false, nil
	}
	merged := []json.RawMessage{}
	for _, b := range bodies {
		var entries []json.RawMessage
		if err := json.Unmarshal(b, &entries); err != nil {
			return nil, nil, "", false, fmt.Errorf("ESI GET %s: decode page: %w", path, err)
		}
		merged = append(merged, entries...)
	}
	combined, err := json.Marshal(merged)
	if err != nil {
		return nil, nil, "", false, fmt.Errorf("ESI GET %s: merge pages: %w", path, err)
	}
	return combined, header, encodePagedETags(etags), false, nil
}

// validatePagedPage rejects an empty, null, or non-array page before it can
// be merged into (or replace) a stored paginated snapshot. A valid empty
// array ("[]") remains a complete, valid page.
func validatePagedPage(path string, body []byte) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return fmt.Errorf("ESI GET %s: decode page: expected JSON array", path)
	}
	return nil
}

// withPageParam sets the page query parameter on an ESI path,
// keeping any parameters already there. Appending "?page=" blindly
// breaks the day a paginated kind carries its own query string.
func withPageParam(path string, page int) string {
	if strings.Contains(path, "?") {
		return path + "&page=" + strconv.Itoa(page)
	}
	return path + "?page=" + strconv.Itoa(page)
}

// ---------------------------------------------------------------------------
// Windowed fetches. The wallet journal pages forward via
// X-Pages; wallet transactions step backward via from_id. Both are
// stored as one bounded newest-first window so the snapshot stays
// small and the page renders from one flat list.
// ---------------------------------------------------------------------------

const (
	// maxJournalEntries bounds the stored journal window.
	maxJournalEntries = 300
	// maxJournalPages bounds one journal refresh (each page holds
	// up to 1,000 entries, so the window normally fills on page 1).
	maxJournalPages = 3
	// maxTxnEntries bounds the stored transactions window.
	maxTxnEntries = 300
	// maxTxnRequests bounds the from_id steps in one refresh.
	maxTxnRequests = 3
)

// fetchJournalWindow GETs journal pages (newest first) until the
// window is full or the endpoint runs out of pages, and returns
// the merged array, the first response's headers and its ETag.
// Page 1 is asked with the stored ETag: the journal is newest
// first, so an unchanged page 1 means nothing was added, and the
// stored window stands (notModified).
func (c *Client) fetchJournalWindow(ctx context.Context, token, path, etag string) ([]byte, http.Header, string, bool, error) {
	merged := []json.RawMessage{}
	var firstHeader http.Header
	firstETag := ""
	for page := 1; page <= maxJournalPages; page++ {
		var (
			body   []byte
			header http.Header
			err    error
		)
		if page == 1 {
			var nm bool
			body, header, nm, err = c.fetchIfChanged(ctx, token, path, etag)
			if err != nil {
				return nil, nil, "", false, err
			}
			if nm {
				return nil, header, etag, true, nil // nothing newer than the stored window
			}
			firstHeader, firstETag = header, header.Get("ETag")
		} else {
			body, header, err = c.fetchRawDirect(ctx, token, withPageParam(path, page))
			if err != nil {
				return nil, nil, "", false, err
			}
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(body, &entries); err != nil {
			return nil, nil, "", false, fmt.Errorf("ESI GET %s: decode page: %w", path, err)
		}
		merged = append(merged, entries...)
		if len(merged) >= maxJournalEntries {
			break
		}
		pages := 1
		if xp := header.Get("X-Pages"); xp != "" {
			if n, aerr := strconv.Atoi(xp); aerr == nil && n > 1 {
				pages = n
			}
		}
		if page >= pages {
			break
		}
	}
	if len(merged) > maxJournalEntries {
		merged = merged[:maxJournalEntries]
	}
	combined, err := json.Marshal(merged)
	if err != nil {
		return nil, nil, "", false, fmt.Errorf("ESI GET %s: merge pages: %w", path, err)
	}
	return combined, firstHeader, firstETag, false, nil
}

// fetchTxnsWindow GETs wallet transactions newest-first, stepping
// backward with from_id (each response covers the transactions
// older than the given one) until the window is full or the
// endpoint runs dry, at most maxTxnRequests calls. The first call
// is asked with the stored ETag, like the journal's page 1.
func (c *Client) fetchTxnsWindow(ctx context.Context, token, path, etag string) ([]byte, http.Header, string, bool, error) {
	merged := []json.RawMessage{}
	var firstHeader http.Header
	firstETag := ""
	var fromID int64
	for call := range maxTxnRequests {
		var (
			body   []byte
			header http.Header
			err    error
		)
		if call == 0 {
			var nm bool
			body, header, nm, err = c.fetchIfChanged(ctx, token, path, etag)
			if err != nil {
				return nil, nil, "", false, err
			}
			if nm {
				return nil, header, etag, true, nil // nothing newer than the stored window
			}
			firstHeader, firstETag = header, header.Get("ETag")
		} else {
			body, _, err = c.fetchRawDirect(ctx, token, fmt.Sprintf("%s?from_id=%d", path, fromID))
			if err != nil {
				return nil, nil, "", false, err
			}
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(body, &entries); err != nil {
			return nil, nil, "", false, fmt.Errorf("ESI GET %s: decode page: %w", path, err)
		}
		if len(entries) == 0 {
			break
		}
		merged = append(merged, entries...)
		if len(merged) >= maxTxnEntries {
			break
		}
		// Step from the oldest transaction just seen.
		var last struct {
			TransactionID int64 `json:"transaction_id"`
		}
		if err := json.Unmarshal(entries[len(entries)-1], &last); err != nil || last.TransactionID <= 0 {
			break
		}
		fromID = last.TransactionID
	}
	if len(merged) > maxTxnEntries {
		merged = merged[:maxTxnEntries]
	}
	combined, err := json.Marshal(merged)
	if err != nil {
		return nil, nil, "", false, fmt.Errorf("ESI GET %s: merge pages: %w", path, err)
	}
	return combined, firstHeader, firstETag, false, nil
}

// FetchContractItems GETs one contract's item list with the
// character's token. Contract items are immutable once posted, so
// the worker warms them into the contract_details store once and
// pages render from there (see internal/app/schema 006).
func (c *Client) FetchContractItems(ctx context.Context, ch db.Character, contractID int64) ([]byte, error) {
	token, err := c.tokens(ctx, ch)
	if err != nil {
		return nil, err
	}
	body, _, err := c.FetchRaw(ctx, token, fmt.Sprintf("/characters/%d/contracts/%d/items/", ch.CharacterID, contractID))
	return body, err
}

// FetchCorpContractItems is FetchContractItems for a contract the
// character's corporation is party to, read through the corporation
// endpoint with the character's token.
func (c *Client) FetchCorpContractItems(ctx context.Context, ch db.Character, corporationID, contractID int64) ([]byte, error) {
	token, err := c.tokens(ctx, ch)
	if err != nil {
		return nil, err
	}
	body, _, err := c.FetchRaw(ctx, token, fmt.Sprintf("/corporations/%d/contracts/%d/items/", corporationID, contractID))
	return body, err
}

// GetCached returns ESI data for (character, kind), decoded into out.
// A snapshot whose cached_until is in the future is served as-is;
// otherwise a live fetch refreshes it. If the fetch fails but a
// snapshot exists, the stale snapshot is served (and logged). The
// fresh fetch goes through the token func, so expired access tokens
// are renewed transparently.
func (c *Client) GetCached(ctx context.Context, ch db.Character, kind string, out any) error {
	if snapshotPath(ch.CharacterID, kind) == "" {
		return fmt.Errorf("unknown snapshot kind %q", kind)
	}

	snap, serr := c.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: kind})
	haveSnap := serr == nil
	if serr != nil && !errors.Is(serr, pgx.ErrNoRows) {
		logging.Errorf("esi: read %s snapshot for character %d: %v", kind, ch.CharacterID, serr)
	}

	// A stored copy that does not decode is unusable: it has to be
	// downloaded again in full, not merely confirmed as unchanged.
	storedUsable := haveSnap
	if haveSnap && SnapshotFresh(snap) {
		if err := json.Unmarshal([]byte(snap.Payload), out); err == nil {
			return nil
		} else {
			logging.Warnf("esi: decode cached %s for character %d: %v (refetching)", kind, ch.CharacterID, err)
			storedUsable = false
		}
	}

	body, notModified, err := c.refreshSnapshot(ctx, ch, kind, storedUsable)
	if err != nil {
		if haveSnap {
			logging.Warnf("esi: %s fetch for character %d failed (%v); serving stale snapshot", kind, ch.CharacterID, err)
			if derr := json.Unmarshal([]byte(snap.Payload), out); derr == nil {
				return nil
			}
		}
		return err
	}
	if notModified {
		// ESI confirmed the copy read above is still current.
		body = []byte(snap.Payload)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("ESI %s for character %d: decode: %w", kind, ch.CharacterID, err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Global public-data store (Intel cluster). The datasets here are
// public ESI, no character token, so they live in the
// global_snapshots table under the same cache contract as the
// per-character snapshots (raw payload + Expires as cached_until,
// 5-minute fallback). Handlers read the table directly and never
// call this: only the worker fetches.
// ---------------------------------------------------------------------------

// globalSnapshotPath maps a global snapshot kind to its ESI path.
func globalSnapshotPath(kind string) string {
	switch kind {
	case GlobalStatus:
		return "/status/"
	case GlobalWars:
		return "/wars/"
	case GlobalIncursions:
		return "/incursions/"
	case GlobalFWSystems:
		return "/fw/systems/"
	case GlobalFWStats:
		return "/fw/stats/"
	case GlobalFactions:
		return "/universe/factions/"
	case GlobalSystemKills:
		return "/universe/system_kills/"
	case GlobalSystemJumps:
		return "/universe/system_jumps/"
	case GlobalSovMap:
		return "/sovereignty/systems/"
	case GlobalSovCampaigns:
		return "/sovereignty/campaigns/"
	}
	return ""
}

// GlobalSnapshotFresh reports whether the stored global payload
// is still inside its ESI cache window.
func GlobalSnapshotFresh(snap db.GlobalSnapshot) bool {
	return time.Now().Before(snap.CachedUntil)
}

// FetchAndStoreGlobalSnapshot fetches the kind's public ESI path
// (no token) and stores the raw payload, honoring the response
// Expires header as cached_until (fallback: now + 5 minutes when
// ESI doesn't send one). It mirrors FetchAndStoreSnapshot's
// bookkeeping for the per-character store.
//
// Like the character datasets, it is fetched conditionally: when
// ESI answers that the stored copy (by its ETag) is still current,
// only the cache window is renewed.
func (c *Client) FetchAndStoreGlobalSnapshot(ctx context.Context, kind string) error {
	if kind == GlobalFactions {
		return c.storeFactionsSnapshot(ctx)
	}
	path := globalSnapshotPath(kind)
	if path == "" {
		return fmt.Errorf("unknown global snapshot kind %q", kind)
	}

	etag := ""
	if stored, err := c.queries.GetGlobalSnapshot(ctx, kind); err == nil {
		etag = stored.Etag
	}
	body, header, notModified, err := c.fetchIfChanged(ctx, "", path, etag)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	cachedUntil := cacheWindowEnd(header).UTC()
	if notModified {
		n, err := c.queries.TouchGlobalSnapshot(ctx, db.TouchGlobalSnapshotParams{
			FetchedAt:   now,
			CachedUntil: cachedUntil,
			Kind:        kind,
		})
		if err != nil {
			return fmt.Errorf("renew global snapshot %s: %w", kind, err)
		}
		if n == 0 {
			return fmt.Errorf("renew global snapshot %s: the snapshot is gone", kind)
		}
		return nil
	}

	if err := c.queries.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
		Kind:        kind,
		Payload:     string(body),
		FetchedAt:   now,
		CachedUntil: cachedUntil,
		Etag:        header.Get("ETag"),
	}); err != nil {
		return fmt.Errorf("store global snapshot %s: %w", kind, err)
	}
	return nil
}

// MetaRoute is one route's health in the GET /meta/status
// payload. Status is "OK", "Degraded" or "Recovering".
type MetaRoute struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Status string `json:"status"`
}

// MetaStatus is the GET /meta/status payload: the health of
// every ESI route, as CCP reports it.
type MetaStatus struct {
	Routes []MetaRoute `json:"routes"`
}

// UnhealthyRoutes returns the routes CCP does not report as OK.
func (m MetaStatus) UnhealthyRoutes() []MetaRoute {
	bad := make([]MetaRoute, 0, len(m.Routes))
	for _, r := range m.Routes {
		if r.Status != "OK" {
			bad = append(bad, r)
		}
	}
	return bad
}

// metaStatusPath is the path of CCP's per-route health report.
const metaStatusPath = "/meta/status/"

// FetchAndStoreRouteStatus fetches GET /meta/status and stores
// the routes CCP does not report as OK under GlobalRouteStatus,
// in the MetaStatus shape. An all-OK report stores an empty
// list, clearing any earlier problems. Like the other global
// fetches it is conditional on the stored copy's ETag, and a
// failed fetch stores nothing, so the last known states stand.
func (c *Client) FetchAndStoreRouteStatus(ctx context.Context) error {
	etag := ""
	if stored, err := c.queries.GetGlobalSnapshot(ctx, GlobalRouteStatus); err == nil {
		etag = stored.Etag
	}
	body, header, notModified, err := c.fetchIfChanged(ctx, "", metaStatusPath, etag)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	cachedUntil := cacheWindowEnd(header).UTC()
	if notModified {
		n, err := c.queries.TouchGlobalSnapshot(ctx, db.TouchGlobalSnapshotParams{
			FetchedAt:   now,
			CachedUntil: cachedUntil,
			Kind:        GlobalRouteStatus,
		})
		if err != nil {
			return fmt.Errorf("renew route status: %w", err)
		}
		if n == 0 {
			return fmt.Errorf("renew route status: the snapshot is gone")
		}
		return nil
	}

	var meta MetaStatus
	if err := json.Unmarshal(body, &meta); err != nil {
		return fmt.Errorf("ESI %s: decode: %w", metaStatusPath, err)
	}
	payload, err := json.Marshal(MetaStatus{Routes: meta.UnhealthyRoutes()})
	if err != nil {
		return fmt.Errorf("encode route status: %w", err)
	}
	if err := c.queries.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
		Kind:        GlobalRouteStatus,
		Payload:     string(payload),
		FetchedAt:   now,
		CachedUntil: cachedUntil,
		Etag:        header.Get("ETag"),
	}); err != nil {
		return fmt.Errorf("store route status: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Type-name resolution: skill/item IDs -> display names. The network
// tier (ResolveTypeNames, ResolveTypeGroups, ResolveGroupNames,
// TypeName, PlaceName) fetches and caches what the local caches
// lack, capped per call; the cache-only tier (CachedTypeNames,
// CachedTypeGroups, CachedGroupNames, CachedPlaceName) consults the
// in-process maps and the type_names table ONLY, never the network
//, so page renders can't block on ESI. Misses are simply absent
// (or reported unknown), and the worker's warm-up pass fills the
// gaps.
// ---------------------------------------------------------------------------

// maxTypeNameLookups bounds the number of ESI /universe/types lookups a
// single ResolveTypeNames call will make; anything beyond is left as
// "Type #<id>" until a later render.
const maxTypeNameLookups = 60

// TypeName returns the display name for one EVE type ID, consulting
// the in-process map, then the SDE tables, then the type_names
// table, then ESI (public endpoint, unauthenticated). Falls back
// to "Type #<id>".
func (c *Client) TypeName(ctx context.Context, id int64) string {
	names := c.ResolveTypeNames(ctx, []int64{id})
	if name, ok := names[id]; ok {
		return name
	}
	return fmt.Sprintf("Type #%d", id)
}

// dedupePositiveIDs returns positive IDs in first-seen order.
func dedupePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	todo := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		todo = append(todo, id)
	}
	return todo
}

// lookupCached splits deduplicated positive IDs into cache hits and misses
// while holding mu.
func lookupCached[V any](mu sync.Locker, cache map[int64]V, ids []int64) (map[int64]V, []int64) {
	todo := dedupePositiveIDs(ids)
	out := make(map[int64]V, len(todo))
	var missing []int64
	mu.Lock()
	for _, id := range todo {
		if v, ok := cache[id]; ok {
			out[id] = v
		} else {
			missing = append(missing, id)
		}
	}
	mu.Unlock()
	return out, missing
}

// ResolveTypeNames resolves a batch of type IDs. Cached names
// (memory, then the SDE tables, then the type_names table) are
// returned for everything requested; uncached IDs are fetched from
// ESI, at most maxTypeNameLookups per call, and persisted. Names
// that can't be resolved are simply absent from the result.
func (c *Client) ResolveTypeNames(ctx context.Context, ids []int64) map[int64]string {
	out, missing := lookupCached(c.typeNamesMu.RLocker(), c.typeNames, ids)

	// The SDE tables are the primary source; the type_names
	// drip-feed table is only a fallback overlay now.
	var unstored []int64
	for _, id := range missing {
		if row, ok := c.sdeType(ctx, id); ok && row.Name != "" {
			out[id] = row.Name
		} else {
			unstored = append(unstored, id)
		}
	}

	var fetch []int64
	for _, id := range unstored {
		if name, err := c.queries.GetTypeName(ctx, id); err == nil && name != "" {
			out[id] = name
			c.typeNamesMu.Lock()
			c.typeNames[id] = name
			c.typeNamesMu.Unlock()
		} else {
			fetch = append(fetch, id)
		}
	}

	lookups := 0
	for _, id := range fetch {
		if lookups >= maxTypeNameLookups {
			break
		}
		lookups++
		var t Type
		if err := c.Get(ctx, "", fmt.Sprintf("/universe/types/%d/", id), &t); err != nil {
			logging.Errorf("esi: type name lookup %d: %v", id, err)
			continue
		}
		if t.Name == "" {
			continue
		}
		out[id] = t.Name
		c.StoreTypeName(ctx, id, t)
	}
	for _, id := range fetch {
		if _, ok := out[id]; !ok {
			c.noteTypeNameMiss(id)
		}
	}
	return out
}

// StoreTypeName records a fetched type in the in-process caches and
// the type_names table. The group ID rides along on the same
// /universe/types payload, so name and group are stored together.
func (c *Client) StoreTypeName(ctx context.Context, id int64, t Type) {
	if t.Name != "" {
		c.typeNamesMu.Lock()
		c.typeNames[id] = t.Name
		delete(c.typeNameMisses, id)
		c.typeNamesMu.Unlock()
		if err := c.queries.UpsertTypeName(ctx, db.UpsertTypeNameParams{TypeID: id, Name: t.Name}); err != nil {
			logging.Errorf("esi: persist type name %d: %v", id, err)
		}
	}
	if t.GroupID > 0 {
		c.typeGroupsMu.Lock()
		c.typeGroups[id] = t.GroupID
		c.typeGroupsMu.Unlock()
	}
}

// cacheType records a name (and its group link, when known) in the
// in-process caches only. Unlike StoreTypeName it writes nothing to
// the type_names table, SDE-derived names already live in
// sde_types.
func (c *Client) cacheType(id int64, name string, groupID int64) {
	if name != "" {
		c.typeNamesMu.Lock()
		c.typeNames[id] = name
		c.typeNamesMu.Unlock()
	}
	if groupID > 0 {
		c.typeGroupsMu.Lock()
		c.typeGroups[id] = groupID
		c.typeGroupsMu.Unlock()
	}
}

// ---------------------------------------------------------------------------
// SDE lookups: the local static-data tables are the primary name
// source now. Every helper treats a miss (or no import yet) as a
// plain "not found", the type_names table and the network tier
// remain below as fallback.
// ---------------------------------------------------------------------------

// sdeType looks one type up in sde_types, filling the in-process
// caches (name + group link) on a hit.
func (c *Client) sdeType(ctx context.Context, id int64) (db.SdeType, bool) {
	row, err := c.queries.GetSDEType(ctx, id)
	if err != nil {
		return db.SdeType{}, false
	}
	c.cacheType(row.TypeID, row.Name, row.GroupID)
	return row, true
}

// sdeGroupName looks one group up in sde_groups, filling the
// in-process group-name cache on a hit.
func (c *Client) sdeGroupName(ctx context.Context, id int64) (string, bool) {
	row, err := c.queries.GetSDEGroup(ctx, id)
	if err != nil || row.Name == "" {
		return "", false
	}
	c.StoreGroupName(id, row.Name)
	return row.Name, true
}

// sdePlaceName looks a station or system ID up in the SDE tables
// (stations first, asset locations are usually stations; the ID
// spaces don't collide in practice), filling the place cache on a
// hit.
func (c *Client) sdePlaceName(ctx context.Context, id int64) (string, bool) {
	if row, err := c.queries.GetSDEStation(ctx, id); err == nil && row.Name != "" {
		c.StorePlaceName(id, row.Name)
		return row.Name, true
	}
	if row, err := c.queries.GetSDESystem(ctx, id); err == nil && row.Name != "" {
		c.StorePlaceName(id, row.Name)
		return row.Name, true
	}
	return "", false
}

// maxTypeGroupLookups bounds the number of ESI /universe/types
// lookups a single ResolveTypeGroups call will make.
const maxTypeGroupLookups = 60

// ResolveTypeGroups resolves type ID → group ID for a batch of
// types, from the in-process cache first (populated as a side
// effect of ResolveTypeNames fetches), then the SDE tables, then
// ESI, bounded per call. Types whose group can't be resolved are
// absent from the result.
func (c *Client) ResolveTypeGroups(ctx context.Context, ids []int64) map[int64]int64 {
	out, missing := lookupCached(c.typeGroupsMu.RLocker(), c.typeGroups, ids)

	var fetch []int64
	for _, id := range missing {
		if row, ok := c.sdeType(ctx, id); ok && row.GroupID > 0 {
			out[id] = row.GroupID
		} else {
			fetch = append(fetch, id)
		}
	}

	lookups := 0
	for _, id := range fetch {
		if lookups >= maxTypeGroupLookups {
			break
		}
		lookups++
		var t Type
		if err := c.Get(ctx, "", fmt.Sprintf("/universe/types/%d/", id), &t); err != nil {
			logging.Errorf("esi: type group lookup %d: %v", id, err)
			continue
		}
		if t.GroupID <= 0 {
			continue
		}
		out[id] = t.GroupID
		c.typeGroupsMu.Lock()
		c.typeGroups[id] = t.GroupID
		c.typeGroupsMu.Unlock()
	}
	return out
}

// maxGroupNameLookups bounds the number of ESI /universe/groups
// lookups a single ResolveGroupNames call will make.
const maxGroupNameLookups = 40

// ResolveGroupNames resolves skill-group ID → display name from the
// in-process cache, then the SDE tables, then GET
// /universe/groups/{id}/ (public), capped per call. This is the
// network tier, page renders use CachedGroupNames instead;
// unresolved groups are absent from the result and the caller
// falls back to "Group #<id>".
func (c *Client) ResolveGroupNames(ctx context.Context, ids []int64) map[int64]string {
	out, missing := lookupCached(&c.groupNamesMu, c.groupNames, ids)

	var fetch []int64
	for _, id := range missing {
		if name, ok := c.sdeGroupName(ctx, id); ok {
			out[id] = name
		} else {
			fetch = append(fetch, id)
		}
	}

	lookups := 0
	for _, id := range fetch {
		if lookups >= maxGroupNameLookups {
			break
		}
		lookups++
		var g Group
		if err := c.Get(ctx, "", fmt.Sprintf("/universe/groups/%d/", id), &g); err != nil {
			logging.Errorf("skills: group name lookup %d: %v", id, err)
			continue
		}
		if g.Name == "" {
			continue
		}
		out[id] = g.Name
		c.groupNamesMu.Lock()
		c.groupNames[id] = g.Name
		c.groupNamesMu.Unlock()
	}
	return out
}

// PlaceName resolves a station or solar-system ID to its name,
// consulting the in-process cache, then the SDE tables, then
// public ESI (successes cached in-process, the data is stable).
// This is the network tier: renders use CachedPlaceName instead;
// the market page's interactive order lookups still come here.
func (c *Client) PlaceName(ctx context.Context, path string, id int64, fallback string) string {
	c.placeMu.Lock()
	name, ok := c.placeNames[id]
	c.placeMu.Unlock()
	if ok {
		return name
	}

	// The SDE table matching the path's collection.
	if strings.Contains(path, "/stations/") {
		if row, err := c.queries.GetSDEStation(ctx, id); err == nil && row.Name != "" {
			c.StorePlaceName(id, row.Name)
			return row.Name
		}
	} else if strings.Contains(path, "/systems/") {
		if row, err := c.queries.GetSDESystem(ctx, id); err == nil && row.Name != "" {
			c.StorePlaceName(id, row.Name)
			return row.Name
		}
	}

	var place Station
	if err := c.Get(ctx, "", path, &place); err != nil {
		logging.Errorf("assets: place lookup %s: %v", path, err)
		return fallback
	}
	if place.Name == "" {
		return fallback
	}

	c.placeMu.Lock()
	c.placeNames[id] = place.Name
	c.placeMu.Unlock()
	return place.Name
}

// ---------------------------------------------------------------------------
// Cache-only resolution: the render-path tier. These consult the
// in-process maps, the SDE tables, and the type_names table ONLY,
// never the network.
// ---------------------------------------------------------------------------

// CachedTypeNames resolves type IDs from the in-process map, then
// the SDE tables, then the type_names table. Zero network.
// Unresolved IDs are absent.
func (c *Client) CachedTypeNames(ctx context.Context, ids []int64) map[int64]string {
	out := make(map[int64]string, len(ids))

	seen := make(map[int64]bool, len(ids))
	var todo []int64
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		todo = append(todo, id)
	}

	c.typeNamesMu.RLock()
	var missing []int64
	for _, id := range todo {
		if name, ok := c.typeNames[id]; ok {
			out[id] = name
		} else if _, missed := c.typeNameMisses[id]; !missed {
			missing = append(missing, id)
		}
	}
	c.typeNamesMu.RUnlock()

	var unstored []int64
	for _, id := range missing {
		if row, ok := c.sdeType(ctx, id); ok && row.Name != "" {
			out[id] = row.Name
		} else {
			unstored = append(unstored, id)
		}
	}

	for _, id := range unstored {
		if name, err := c.queries.GetTypeName(ctx, id); err == nil && name != "" {
			out[id] = name
			c.typeNamesMu.Lock()
			c.typeNames[id] = name
			delete(c.typeNameMisses, id)
			c.typeNamesMu.Unlock()
		} else {
			c.noteTypeNameMiss(id)
		}
	}
	return out
}

// CachedTypeName is the single-ID form of CachedTypeNames; it
// returns "" when the ID isn't cached yet.
func (c *Client) CachedTypeName(ctx context.Context, id int64) string {
	if names := c.CachedTypeNames(ctx, []int64{id}); names != nil {
		return names[id]
	}
	return ""
}

// CachedTypeGroups resolves type ID → group ID from the in-process
// cache, then the SDE tables (populated by network fetches the
// worker performs, for anything the SDE lacks).
func (c *Client) CachedTypeGroups(ctx context.Context, ids []int64) map[int64]int64 {
	out := make(map[int64]int64, len(ids))
	c.typeGroupsMu.RLock()
	var missing []int64
	for _, id := range ids {
		if gid, ok := c.typeGroups[id]; ok {
			out[id] = gid
		} else {
			missing = append(missing, id)
		}
	}
	c.typeGroupsMu.RUnlock()
	for _, id := range missing {
		if row, ok := c.sdeType(ctx, id); ok && row.GroupID > 0 {
			out[id] = row.GroupID
		}
	}
	return out
}

// CachedGroupNames resolves group ID → name from the in-process
// cache, then the SDE tables.
func (c *Client) CachedGroupNames(ctx context.Context, ids []int64) map[int64]string {
	out := make(map[int64]string, len(ids))
	c.groupNamesMu.Lock()
	var missing []int64
	for _, id := range ids {
		if name, ok := c.groupNames[id]; ok {
			out[id] = name
		} else {
			missing = append(missing, id)
		}
	}
	c.groupNamesMu.Unlock()
	for _, id := range missing {
		if name, ok := c.sdeGroupName(ctx, id); ok {
			out[id] = name
		}
	}
	return out
}

// CachedPlaceName resolves a station/system ID from the in-process
// place-name cache, then the SDE tables.
func (c *Client) CachedPlaceName(ctx context.Context, id int64) (string, bool) {
	c.placeMu.Lock()
	name, ok := c.placeNames[id]
	c.placeMu.Unlock()
	if ok {
		return name, true
	}
	return c.sdePlaceName(ctx, id)
}

// StoreGroupName records a group name in the in-process cache (the
// worker's warm-up pass stores fetched group names this way).
func (c *Client) StoreGroupName(id int64, name string) {
	c.groupNamesMu.Lock()
	c.groupNames[id] = name
	c.groupNamesMu.Unlock()
}

// StorePlaceName records a station/system name in the in-process
// cache (the worker's warm-up pass stores fetched place names this
// way).
func (c *Client) StorePlaceName(id int64, name string) {
	c.placeMu.Lock()
	c.placeNames[id] = name
	c.placeMu.Unlock()
}

// PlaceNameMissed reports whether ESI has already definitively
// answered that this ID has no station/system payload (see
// placeNameMisses).
func (c *Client) PlaceNameMissed(id int64) bool {
	c.placeMu.Lock()
	defer c.placeMu.Unlock()
	return c.placeNameMisses[id]
}

// StorePlaceNameMiss records a definitive "no such place" answer
// for an ID so the warm-up pass skips it from now on.
func (c *Client) StorePlaceNameMiss(id int64) {
	c.placeMu.Lock()
	c.placeNameMisses[id] = true
	c.placeMu.Unlock()
}

// ---------------------------------------------------------------------------
// Player structure names. GET /universe/structures/{id}/ is
// authenticated-only (an unauthenticated call answers 401), so the
// two tiers differ from the public caches above: FetchStructure is
// the network tier and runs in the worker with a linked character's
// token; CachedStructureName is the render tier, in-process map
// then the durable structure_names table, and never fetches.
// ---------------------------------------------------------------------------

// UniverseStructure is GET /universe/structures/{structure_id}/
// (authenticated; needs esi-universe.read_structures.v1).
type UniverseStructure struct {
	Name          string `json:"name"`
	OwnerID       int64  `json:"owner_id"`
	SolarSystemID int64  `json:"solar_system_id"`
	TypeID        int64  `json:"type_id"`
}

// StructureState values for the structure_names table (schema
// 014), shared with the app layer's queue bookkeeping.
const (
	StructurePending  = "pending"
	StructureResolved = "resolved"
	StructureMissing  = "missing"
)

// StructureSource values for the structure_names.source column
// (schema 023): where a cached name came from. ESI truth, the
// authenticated lookup or a corporation structure list, always
// outranks the community tier; the app layer enforces that order
// when storing. Community is plumbed but inactive: no dataset
// ships yet, and no name is ever invented to fill the tier.
const (
	StructureSourceESI       = "esi"
	StructureSourceCorp      = "corp"
	StructureSourceCommunity = "community"
)

// FetchStructure resolves one structure id with a character's
// token (network tier). A 403 means the token can see the
// structure exists but not its name (no docking access); 404
// means it is gone. One character's 403 is not the final word,
// callers try every eligible character and record a negative
// answer only once the whole set has answered no.
func (c *Client) FetchStructure(ctx context.Context, ch db.Character, structureID int64) (UniverseStructure, error) {
	token, err := c.tokens(ctx, ch)
	if err != nil {
		return UniverseStructure{}, err
	}
	var out UniverseStructure
	if err := c.Get(ctx, token, fmt.Sprintf("/universe/structures/%d/", structureID), &out); err != nil {
		return UniverseStructure{}, err
	}
	return out, nil
}

// CachedStructureName answers from the in-process cache, then the
// durable structure_names table. Render tier: never fetches.
func (c *Client) CachedStructureName(ctx context.Context, structureID int64) (string, bool) {
	c.structNamesMu.RLock()
	name, ok := c.structNames[structureID]
	c.structNamesMu.RUnlock()
	if ok {
		return name, true
	}
	row, err := c.queries.GetStructureName(ctx, structureID)
	if err != nil || row.State != StructureResolved || row.Name == "" {
		return "", false
	}
	c.StoreStructureName(structureID, row.Name)
	return row.Name, true
}

// StoreStructureName records a resolved name in the in-process
// cache (the app layer persists it in structure_names).
func (c *Client) StoreStructureName(structureID int64, name string) {
	c.structNamesMu.Lock()
	c.structNames[structureID] = name
	c.structNamesMu.Unlock()
}

// ---------------------------------------------------------------------------
// Planet names come from the static data (sde_celestials) and never
// change, so resolution is cheap and durable: FetchPlanet reads the
// static data (worker only), CachedPlanetName is the render tier,
// in-process place cache, then the durable planet_names table.
// ---------------------------------------------------------------------------

// UniversePlanet is one planet as the static data names it. Only the
// name feeds the app today; system_id and type_id ride along for
// future surfaces.
type UniversePlanet struct {
	Name     string `json:"name"`
	PlanetID int64  `json:"planet_id"`
	SystemID int64  `json:"system_id"`
	TypeID   int64  `json:"type_id"`
}

// PlanetState values for the planet_names table (schema 025),
// shared with the app layer's queue bookkeeping.
const (
	PlanetPending  = "pending"
	PlanetResolved = "resolved"
	PlanetMissing  = "missing"
)

// FetchPlanet resolves one planet id (network tier; the endpoint
// is public, so no token is involved). A 404 means the id is not
// a planet, colony planet ids always exist, so callers treat a
// 404 as a rare negative and back it off rather than failing.
func (c *Client) FetchPlanet(ctx context.Context, planetID int64) (UniversePlanet, error) {
	row, err := c.queries.GetSDECelestial(ctx, planetID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UniversePlanet{}, staticMiss("planet", planetID)
		}
		return UniversePlanet{}, err
	}
	return UniversePlanet{Name: row.Name, PlanetID: planetID, SystemID: row.SystemID, TypeID: row.TypeID}, nil
}

// CachedPlanetName answers from the in-process place cache (the
// worker's warm passes store planet names there), then the
// durable planet_names table. Render tier: never fetches.
func (c *Client) CachedPlanetName(ctx context.Context, planetID int64) (string, bool) {
	c.placeMu.Lock()
	name, ok := c.placeNames[planetID]
	c.placeMu.Unlock()
	if ok {
		return name, true
	}
	row, err := c.queries.GetPlanetName(ctx, planetID)
	if err != nil || row.State != PlanetResolved || row.Name == "" {
		return "", false
	}
	c.StorePlaceName(planetID, row.Name)
	return row.Name, true
}

// StorePlanetName records a resolved planet name in the
// in-process place cache (the app layer persists it in
// planet_names).
func (c *Client) StorePlanetName(planetID int64, name string) {
	c.StorePlaceName(planetID, name)
}

// ---------------------------------------------------------------------------
// Character-name resolution: killmail victims and final-blow
// attackers. Same two tiers as places: CharacterName is the network
// tier (public GET /characters/{id}/), CachedCharacterName is the
// render tier and never touches the network, the worker warms the
// cache from killmail details.
// ---------------------------------------------------------------------------

// CharacterName resolves a character ID to its name, consulting the
// in-process cache then public ESI (successes cached in-process).
// This is the network tier; renders use CachedCharacterName.
func (c *Client) CharacterName(ctx context.Context, id int64) (string, error) {
	if name, ok := c.CachedCharacterName(id); ok {
		return name, nil
	}
	if c.CharacterNameMissed(id) {
		return "", fmt.Errorf("character %d: not a character (remembered answer)", id)
	}
	var ch Character
	if err := c.Get(ctx, "", fmt.Sprintf("/characters/%d/", id), &ch); err != nil {
		// A 404/422 here is definitive, the ID belongs to some
		// other entity kind (or nothing), so remember it instead
		// of letting the caller re-ask every cycle.
		if code, ok := StatusCode(err); ok && (code == http.StatusNotFound || code == 422) {
			c.StoreCharacterNameMiss(id)
		}
		return "", err
	}
	if ch.Name == "" {
		return "", fmt.Errorf("character %d: empty name", id)
	}
	c.StoreCharacterName(id, ch.Name)
	return ch.Name, nil
}

// CachedCharacterName resolves a character ID from the in-process
// cache only. Zero network. A miss is noted for the app's
// resolution pass (see DrainNameMisses).
func (c *Client) CachedCharacterName(id int64) (string, bool) {
	c.charNamesMu.RLock()
	name, ok := c.charNames[id]
	c.charNamesMu.RUnlock()
	if !ok {
		c.noteNameMiss(id)
	}
	return name, ok
}

// StoreCharacterName records a character name in the in-process
// cache (the worker's warm-up pass stores fetched names this way).
func (c *Client) StoreCharacterName(id int64, name string) {
	c.charNamesMu.Lock()
	changed := c.charNames[id] != name
	c.charNames[id] = name
	c.charNamesMu.Unlock()
	c.heardName(NameCharacter, id, name, changed)
}

// CharacterNameMissed reports whether ESI has already definitively
// answered that this ID is not a character (see charNameMisses).
func (c *Client) CharacterNameMissed(id int64) bool {
	c.loadNameMisses()
	c.charNamesMu.RLock()
	defer c.charNamesMu.RUnlock()
	return c.charNameMisses[id]
}

// StoreCharacterNameMiss records a definitive "not a character"
// answer for an ID so the warm-up pass skips it from now on, in
// process and in the durable table (name_misses.go).
func (c *Client) StoreCharacterNameMiss(id int64) {
	c.loadNameMisses()
	c.charNamesMu.Lock()
	known := c.charNameMisses[id]
	c.charNameMisses[id] = true
	c.charNamesMu.Unlock()
	if !known {
		c.storeNameMiss(nameMissCharacter, id)
	}
}

// ---------------------------------------------------------------------------
// Organization and constellation names: war parties and
// incursion constellations. Same two tiers as character names,
// the Cached* accessors never touch the network; the worker warms
// the caches from war details and the incursions snapshot.
// ---------------------------------------------------------------------------

// CachedCorpName resolves a corporation ID from the in-process
// cache only. Zero network. A miss is noted for the app's
// resolution pass (see DrainNameMisses).
func (c *Client) CachedCorpName(id int64) (string, bool) {
	c.corpNamesMu.RLock()
	name, ok := c.corpNames[id]
	c.corpNamesMu.RUnlock()
	if !ok {
		c.noteNameMiss(id)
	}
	return name, ok
}

// StoreCorpName records a corporation name in the in-process
// cache (the worker's warm-up pass stores fetched names this way).
func (c *Client) StoreCorpName(id int64, name string) {
	c.corpNamesMu.Lock()
	changed := c.corpNames[id] != name
	c.corpNames[id] = name
	c.corpNamesMu.Unlock()
	c.heardName(NameCorporation, id, name, changed)
}

// CachedAllianceName resolves an alliance ID from the in-process
// cache only. Zero network. A miss is noted for the app's
// resolution pass (see DrainNameMisses).
func (c *Client) CachedAllianceName(id int64) (string, bool) {
	c.allianceNamesMu.RLock()
	name, ok := c.allianceNames[id]
	c.allianceNamesMu.RUnlock()
	if !ok {
		c.noteNameMiss(id)
	}
	return name, ok
}

// StoreAllianceName records an alliance name in the in-process
// cache.
func (c *Client) StoreAllianceName(id int64, name string) {
	c.allianceNamesMu.Lock()
	changed := c.allianceNames[id] != name
	c.allianceNames[id] = name
	c.allianceNamesMu.Unlock()
	c.heardName(NameAlliance, id, name, changed)
}

// nameMissRegistryCap bounds the miss registry: past it, new
// notes are dropped rather than letting the set grow without
// bound. A pass drains up to 1000 IDs per bulk call, so the cap
// is generous next to any real page's needs.
const nameMissRegistryCap = 10000

// noteNameMiss records an ID a name cache was asked for and did
// not hold, so the app can resolve the names pages show.
func (c *Client) noteNameMiss(id int64) {
	if id <= 0 {
		return
	}
	c.nameMissesMu.Lock()
	if c.nameMisses == nil {
		c.nameMisses = map[int64]struct{}{}
	}
	if len(c.nameMisses) < nameMissRegistryCap {
		c.nameMisses[id] = struct{}{}
	}
	c.nameMissesMu.Unlock()
}

// NameMissesPending reports whether any cache miss is waiting
// for the app's resolution pass.
func (c *Client) NameMissesPending() bool {
	c.nameMissesMu.Lock()
	defer c.nameMissesMu.Unlock()
	return len(c.nameMisses) > 0
}

// DrainNameMisses takes the noted cache-miss IDs and clears the
// registry. The caller resolves them through the bulk names
// path; an ID that stays unresolved is noted again the next
// time a page asks for it.
func (c *Client) DrainNameMisses() []int64 {
	c.nameMissesMu.Lock()
	defer c.nameMissesMu.Unlock()
	if len(c.nameMisses) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(c.nameMisses))
	for id := range c.nameMisses {
		ids = append(ids, id)
	}
	c.nameMisses = nil
	return ids
}

// The kinds of name the caches hold, as entity_names stores them.
const (
	NameCharacter   = "character"
	NameCorporation = "corporation"
	NameAlliance    = "alliance"
)

// SetNameSink registers the listener for learned names (see
// nameSink). Set once at startup, before the worker runs.
func (c *Client) SetNameSink(sink func(kind string, id int64, name string)) {
	c.nameSink = sink
}

// heardName passes a new or changed name to the sink.
func (c *Client) heardName(kind string, id int64, name string, changed bool) {
	if changed && name != "" && c.nameSink != nil {
		c.nameSink(kind, id, name)
	}
}

// NameCacheCounts reports how many character, corporation and
// alliance names the client holds in memory.
func (c *Client) NameCacheCounts() (characters, corporations, alliances int) {
	c.charNamesMu.RLock()
	characters = len(c.charNames)
	c.charNamesMu.RUnlock()
	c.corpNamesMu.RLock()
	corporations = len(c.corpNames)
	c.corpNamesMu.RUnlock()
	c.allianceNamesMu.RLock()
	alliances = len(c.allianceNames)
	c.allianceNamesMu.RUnlock()
	return characters, corporations, alliances
}

// NameCacheBytes is the estimated memory the three name caches hold
// (memsize's sampled estimate), for the admin memory breakdown.
func (c *Client) NameCacheBytes() int64 {
	var n int64
	c.charNamesMu.RLock()
	n += memsize.Of(c.charNames)
	c.charNamesMu.RUnlock()
	c.corpNamesMu.RLock()
	n += memsize.Of(c.corpNames)
	c.corpNamesMu.RUnlock()
	c.allianceNamesMu.RLock()
	n += memsize.Of(c.allianceNames)
	c.allianceNamesMu.RUnlock()
	return n
}

// PrimeName puts a stored name into its cache without telling the
// sink: the startup load from entity_names.
func (c *Client) PrimeName(kind string, id int64, name string) {
	switch kind {
	case NameCharacter:
		c.charNamesMu.Lock()
		c.charNames[id] = name
		c.charNamesMu.Unlock()
	case NameCorporation:
		c.corpNamesMu.Lock()
		c.corpNames[id] = name
		c.corpNamesMu.Unlock()
	case NameAlliance:
		c.allianceNamesMu.Lock()
		c.allianceNames[id] = name
		c.allianceNamesMu.Unlock()
	}
}

// CachedConstellationName resolves a constellation ID from the
// in-process cache only. Zero network.
func (c *Client) CachedConstellationName(id int64) (string, bool) {
	c.constellationNamesMu.RLock()
	defer c.constellationNamesMu.RUnlock()
	name, ok := c.constellationNames[id]
	return name, ok
}

// StoreConstellationName records a constellation name in the
// in-process cache.
func (c *Client) StoreConstellationName(id int64, name string) {
	c.constellationNamesMu.Lock()
	c.constellationNames[id] = name
	c.constellationNamesMu.Unlock()
}

// ---------------------------------------------------------------------------
// PI schematics: same two tiers as the name caches, FetchSchematic
// reads the static data (sde_schematics) for the worker's warm-up
// pass; CachedSchematic is the render tier and never touches the
// database or the network.
// ---------------------------------------------------------------------------

// FetchSchematic reads one schematic from the static data and caches
// it; one the static data lacks answers as not found.
func (c *Client) FetchSchematic(ctx context.Context, id int64) (Schematic, error) {
	row, err := c.queries.GetSDESchematic(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Schematic{}, staticMiss("schematic", id)
		}
		return Schematic{}, err
	}
	s := Schematic{SchematicName: row.Name, CycleTime: row.CycleTime}
	c.StoreSchematic(id, s)
	return s, nil
}

// CachedSchematic resolves a schematic ID from the in-process
// cache only. Zero network.
func (c *Client) CachedSchematic(id int64) (Schematic, bool) {
	c.schematicsMu.RLock()
	defer c.schematicsMu.RUnlock()
	s, ok := c.schematics[id]
	return s, ok
}

// StoreSchematic records a fetched schematic in the in-process
// cache (the worker's warm-up pass stores schematics this way).
func (c *Client) StoreSchematic(id int64, s Schematic) {
	c.schematicsMu.Lock()
	c.schematics[id] = s
	c.schematicsMu.Unlock()
}

// ---------------------------------------------------------------------------
// Display helpers shared by the page handlers.
// ---------------------------------------------------------------------------

// FormatISK renders a wallet balance with thousands separators and two
// decimals, e.g. 1234567.891 -> "1,234,567.89".
func FormatISK(balance float64) string {
	neg := balance < 0
	if neg {
		balance = -balance
	}
	whole := int64(balance)
	cents := int64((balance-float64(whole))*100 + 0.5)
	if cents == 100 {
		whole++
		cents = 0
	}
	s := groupThousands(strconv.FormatInt(whole, 10))
	if neg {
		s = "-" + s
	}
	return fmt.Sprintf("%s.%02d", s, cents)
}

// FormatInt renders an integer with thousands separators.
func FormatInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := groupThousands(strconv.FormatInt(n, 10))
	if neg {
		return "-" + s
	}
	return s
}

func groupThousands(digits string) string {
	n := len(digits)
	if n <= 3 {
		return digits
	}
	var b []byte
	lead := n % 3
	if lead > 0 {
		b = append(b, digits[:lead]...)
	}
	for i := lead; i < n; i += 3 {
		if len(b) > 0 {
			b = append(b, ',')
		}
		b = append(b, digits[i:i+3]...)
	}
	return string(b)
}

// RomanLevel renders a skill level the EVE way (I..V).
func RomanLevel(level int) string {
	switch level {
	case 1:
		return "I"
	case 2:
		return "II"
	case 3:
		return "III"
	case 4:
		return "IV"
	case 5:
		return "V"
	default:
		return strconv.Itoa(level)
	}
}
