package module

import (
	"context"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/go-chi/chi/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/humanize"
	"evesynapse/internal/pricing"
	"evesynapse/internal/standing"
)

// NavEntry is one page in a section's nav: its link, its label, and
// the template files that count as being on it.
type NavEntry struct {
	Href  string
	Label string
	Pages []string
	// After is the Href of the entry this one follows in its section;
	// empty (or not found) appends it. It keeps a module's page where
	// the menu always had it.
	After string
}

// NavSection associates nav entries with a category section key (e.g. "industry").
type NavSection struct {
	Section string
	Entries []NavEntry
}

// SuggestItem is one row of the shared autocomplete feed the front end
// reads (see FRONTEND.md); core's other search boxes answer with the
// same shape.
type SuggestItem struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Label   string `json:"label,omitempty"`
	Kind    string `json:"kind,omitempty"`
	URL     string `json:"url,omitempty"`
	Value   string `json:"value,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// RegionOption is one market region the pages offer.
type RegionOption struct {
	ID   int64
	Name string
}

// ScopeSelectorChar is one row of the character scope checklist:
// the character, its custom tags, and the URLs that toggle it in
// or out of the scope, or scope the page to it alone. The
// charselectormulti template reads these fields.
type ScopeSelectorChar struct {
	ID         int64
	Name       string
	Image      string
	Tags       []string // the character's custom tags, split for chips
	TagsText   string   // the stored tag string, for the search filter
	Checked    bool
	ToggleHref string
	OnlyHref   string
}

// ScopeSelector is the character scope control: a button naming
// the current selection over a searchable checklist of the
// account's characters. The charselectormulti template reads
// these fields. Nil when the page has no signed-in viewer.
type ScopeSelector struct {
	Label      string // "All characters", selected names, or "N characters"
	All        bool
	AllHref    string // the reset: every character in scope
	Chars      []ScopeSelectorChar
	FeeMode    bool // single-choice trade-fee picker (Active / Best / specific character)
	ActiveOn   bool
	ActiveName string
	ActiveHref string
	BestOn     bool
	BestHref   string
	Info       string // optional (i) hover text explaining what this tool calculates
}

// TradePricer resolves net-trade rates for one page render:
// the broker fee and sales tax a round trip pays at a station,
// for the characters in the page's scope. One pricer serves a
// whole render: the viewer resolves once, the station owner
// lookups memoize per station.
type TradePricer interface {
	// Rates returns the broker fee and sales tax for a round
	// trip at stationID, as fractions (0.03 is 3%). Estimated
	// is true when the station's fee is not on file (an Upwell
	// structure, or a station the SDE has not named an owner
	// for): the rates then fall back to the NPC formula with no
	// standing reduction, and the figure quoting them should
	// say so.
	Rates(ctx context.Context, stationID int64) (broker, salesTax float64, estimated bool)
	// ScopeControl is the character scope picker for this
	// viewer, or nil when the page has no signed-in viewer.
	ScopeControl() *ScopeSelector
}

// QueryValue is the first value of a query parameter, trimmed.
func QueryValue(q map[string][]string, key string) string {
	if vs, ok := q[key]; ok && len(vs) > 0 {
		return strings.TrimSpace(vs[0])
	}
	return ""
}

// NamedChoice is one pickable thing a page offers: an id, its name,
// and whether it is the one chosen.
type NamedChoice struct {
	ID       int64
	Name     string
	Selected bool
}

// PublicFitsPath is where the public fits browser lives.
const PublicFitsPath = "/fittings/public/"

// PublicFitBody is what the fitting side derives from a public fit for
// its page. Sections and Sim are the fitting view types, carried
// opaquely: the template reads them, the module never does.
type PublicFitBody struct {
	PriceKnown bool
	PriceRaw   float64
	PriceTotal string
	// PriceBuildPriced: part of the total was priced at the
	// build-cost tier, so the price line is asterisked.
	PriceBuildPriced bool
	Sections         any
	Sim              any
	EFT              string
	// Preparing: the stored page for this version of the fit is not
	// built yet (the worker builds it within a cycle or two).
	Preparing bool
}

// PublicFitCard is one fit on the browser, a ship's item page or the fit page
// header: stored aggregates only, never a per-render computation.
type PublicFitCard struct {
	ID          int64
	Name        string
	Ship        string
	ShipTypeID  int64
	Hull        string
	Author      string
	AuthorID    int64 // the author's character, 0 where the page doesn't show it
	Mine        bool
	Stars       float64
	StarCount   int64
	Views       int64
	Price       float64
	PriceKnown  bool
	PriceLine   string
	Tags        []string
	Updated     time.Time
	UpdatedLine string
	FitURL      string
	// OpenToolURL opens the fit in the simulator (own fits via
	// ?local=, others via ?public=): the doctrine keepers' flow.
	OpenToolURL string
	// AddField names this card’s hidden input on the keeper’s
	// add-to-doctrine form: fit (a saved fit) for own fits, public
	// otherwise.
	AddField string
}

// PublicFitCardOf renders one list row; tags decode from the stored
// document.
func PublicFitCardOf(row db.ListPublicFitsRow, userID int64) PublicFitCard {
	id := strconv.FormatInt(row.ID, 10)
	card := PublicFitCard{
		ID: row.ID, Name: row.Name, Ship: row.ShipName, ShipTypeID: row.ShipTypeID,
		Hull: row.Hull, Author: row.AuthorName, Mine: userID > 0 && row.UserID == userID,
		Views: row.ViewCount, Price: row.TotalPrice, PriceKnown: row.TotalPrice > 0,
		Updated: row.UpdatedAt, UpdatedLine: row.UpdatedAt.UTC().Format(time.RFC3339),
		FitURL: PublicFitsPath + "fit/" + id + "/",
	}
	if card.Mine {
		// A public fit is a saved fit made public: the author's own
		// adds to a doctrine as one of their saved fits.
		card.OpenToolURL = "/fittings/?local=" + id
		card.AddField = "fit"
	} else {
		card.OpenToolURL = "/fittings/?public=" + id
		card.AddField = "public"
	}
	if card.PriceKnown {
		card.PriceLine = esi.FormatISK(row.TotalPrice) + " ISK"
	}
	if card.Ship == "" {
		card.Ship = "Type #" + strconv.FormatInt(row.ShipTypeID, 10)
	}
	if row.RatingCount > 0 {
		card.Stars = float64(row.RatingSum) / float64(row.RatingCount)
		card.StarCount = row.RatingCount
	}
	var doc struct {
		Tags []string `json:"tags,omitempty"`
	}
	if json.Unmarshal([]byte(row.ItemsJson), &doc) == nil {
		card.Tags = doc.Tags
	}
	return card
}

// WalletDivisionCount is how many wallet divisions a corporation has.
const WalletDivisionCount = 7

// WalletDivisionLabel names a wallet division the way the client does:
// division 1 is the master wallet.
func WalletDivisionLabel(division int64) string {
	if division == 1 {
		return "Master Wallet"
	}
	return fmt.Sprintf("Division %d", division)
}

// CorpSectionState is the empty-state triage every corporation section
// renders from: data loaded, still warming, refused for want of an
// in-game role, or never fed because the character granted none of the
// scopes that feed the section.
type CorpSectionState struct {
	Loaded      bool
	Warming     bool   // no snapshot yet and no refusal recorded
	Forbidden   bool   // ESI answered 403 on the last attempt
	RoleMissing string // role label when Forbidden named one ("" = label-less)
	// NoFeeder: no snapshot, no refusal, and the character granted none
	// of the scopes of the module that reads this kind, so no fetch
	// could ever feed it. AddScopesURL is the targeted re-link that
	// asks for that module's scopes (the role opt-in), the way locked
	// features offer theirs.
	NoFeeder     bool
	AddScopesURL string
	// FetchedAt is when the loaded snapshot was read from ESI.
	FetchedAt time.Time
}

// SnapshotAge is EconSectionState.SnapshotAge for a corporation page.
func (s CorpSectionState) SnapshotAge() string {
	return EconSectionState{FetchedAt: s.FetchedAt}.SnapshotAge()
}

// CorpViewBase carries what every corporation subpage header renders:
// the viewing character, the corporation’s display title, and the ids
// the switcher and sub-nav links need. Embedded in each subpage’s view.
type CorpViewBase struct {
	CharacterName string
	CharacterID   int64 // active character (switcher + sub-nav links)
	CorpID        int64
	CorpTitle     string // "Name [TICKER]", or "Corporation #<id>" until corp_info lands
	MemberCount   string // member count from corp_info, "" when unknown
}

// CorpPageSelection is PickCorpPage’s result: the switcher state plus the
// selected character’s corporation.
type CorpPageSelection struct {
	Active db.Character
	Links  []CharLink
	Base   CorpViewBase
}

// Character link state and scopes the modules ask about.
const (
	LinkStateOK   = "ok"
	MailSendScope = "esi-mail.send_mail.v1"
)

// CharacterHasScope reports whether a linked character granted a scope.
func CharacterHasScope(ch db.Character, scope string) bool {
	for _, s := range strings.Fields(ch.Scopes) {
		if s == scope {
			return true
		}
	}
	return false
}

// Op timing the corporation modules match losses and fits to.
const (
	// OpCaptureLead and OpCaptureTail are how far around an op’s own
	// times a fleet or a loss still counts as the op’s.
	OpCaptureLead = 15 * time.Minute
	OpCaptureTail = 15 * time.Minute
	// OpMaxDuration is the longest an op can run, in minutes.
	OpMaxDuration = 24 * 60
	// AttendanceFleet is the attendance source for what the fleet reported.
	AttendanceFleet = "fleet"
)

// OpEnd is when an op is over.
func OpEnd(op db.Op) time.Time {
	return op.StartsAt.Add(time.Duration(op.DurationMinutes) * time.Minute)
}

// OpURL is an op’s page.
func OpURL(id int64) string { return fmt.Sprintf("/fleets/%d/", id) }

// CorpAddress is a corporation page’s address for one corporation.
func CorpAddress(path string, corp int64) string {
	if corp == 0 {
		return path
	}
	return path + "?corporation=" + strconv.FormatInt(corp, 10)
}

// CorpActor is how an account acts for a corporation: the character of
// its that is in the corporation, and one that can send EVE mail.
type CorpActor struct {
	CharacterID int64
	Mailer      *db.Character
}

// DoctrineFitView is one fit of a doctrine on a page.
type DoctrineFitView struct {
	ID         int64
	Name       string
	Ship       string
	ShipTypeID int64
	Role       string
	Note       string
	EFT        string // the fit as text the game imports; the doctrine's own page only
}

// DoctrineURL is a doctrine's page.
func DoctrineURL(id int64) string { return "/doctrines/" + strconv.FormatInt(id, 10) }

// Who can read a doctrine (doctrines.visibility). Stored: never rename.
const (
	DoctrineMembers = "members"
	DoctrinePublic  = "public"
)

// EconSectionState is the empty-state triage the economy sections render
// from: data loaded, still warming, or why it is absent.
type EconSectionState struct {
	Loaded  bool
	Warming bool   // no snapshot yet and no failure recorded
	Note    string // why the data is absent, when not warming
	// FetchedAt is when the loaded snapshot was read from ESI.
	FetchedAt time.Time
}

// SnapshotAge says how old a snapshot is the way page heads phrase
// it: "Updated 9 minutes ago"; "" when the time is unknown.
func (s EconSectionState) SnapshotAge() string {
	if s.FetchedAt.IsZero() {
		return ""
	}
	return "Updated " + AgoText(time.Since(s.FetchedAt))
}

// AgoText phrases how long ago something happened: "just now",
// "1 minute ago", "9 minutes ago", "3 hours ago", "2 days ago".
func AgoText(d time.Duration) string {
	unit := func(n int, word string) string {
		if n == 1 {
			return "1 " + word + " ago"
		}
		return strconv.Itoa(n) + " " + word + "s ago"
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return unit(int(d/time.Minute), "minute")
	case d < 48*time.Hour:
		return unit(int(d/time.Hour), "hour")
	default:
		return unit(int(d/(24*time.Hour)), "day")
	}
}

// Scopes and op answers the pilot pages ask about.
const (
	MailOrganizeScope    = "esi-mail.organize_mail.v1"
	CalendarRespondScope = "esi-calendar.respond_calendar_events.v1"
	OpYes                = "yes"
	OpMaybe              = "maybe"
	OpNo                 = "no"
)

// ErrMailToken is what sending a mail answers when the character’s token
// could not be made good.
var ErrMailToken = errors.New("mail: no usable token")

// RelinkNotice is what a reader is told when a character lacks the scope
// an action needs.
func RelinkNotice(name, what string) string {
	return name + " was linked before EveSynapse asked for permission to " + what + ". Sign in again to grant it."
}

// ParseRFC3339 reads an ESI timestamp; false when it is empty or not one.
func ParseRFC3339(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	return t, err == nil
}

// OrderRangeLabel renders an order range readably: the ESI enum is
// "station", "solarsystem", "region" or a jump count.
func OrderRangeLabel(r string) string {
	switch r {
	case "station":
		return "Station"
	case "solarsystem":
		return "System"
	case "region":
		return "Region"
	case "":
		return ""
	default:
		return r + " jumps"
	}
}

// Appraisal price tiers: which step of the house price order
// spoke for a line. The strings are stored on priced rows, so
// they are data, not display text; pages word them for readers.
const (
	// AppraisalTierRetiredTypical: the retired typical sell (the
	// region's order median, retired 2026-12-04). Nothing prices at it
	// now; the value is kept so appraisals saved before then still word
	// their lines.
	AppraisalTierRetiredTypical = "typical"
	// AppraisalTierWorth: the engine's estimated value (Mark) at the
	// basis hub.
	AppraisalTierWorth = "worth"
	// AppraisalTierFillBuy: the engine's depth-weighted Ask at the basis
	// hub (Ask: the average price walking the hub's sell orders over a
	// typical fill). The stored value keeps its old name.
	AppraisalTierFillBuy = "best_sell"
	// AppraisalTierFillSell: the engine's depth-weighted Bid at the basis
	// hub (Bid: the average price walking the hub's usable buy orders
	// over a typical fill).
	AppraisalTierFillSell = "fill_sell"
	// AppraisalTierEstimate: the stored true-value estimated sell.
	AppraisalTierEstimate = "estimate"
	// AppraisalTierAbyssal: the stored abyssal estimate of one
	// mutated item, from its rolls (schema 057).
	AppraisalTierAbyssal = "abyssal"
	// AppraisalTierCopyMedian: the stored median ask of
	// single-copy contracts for a blueprint copy's type and
	// runs (schema 061) -- the only tier a copy may price
	// from, because every type-level price for a blueprint
	// type is its original's price.
	AppraisalTierCopyMedian = "copy_median"
	// AppraisalTierCopyRunsEstimate: a copy whose run count has
	// no stored median, priced from the type's nearest stored run
	// counts (CopyRunsEstimate).
	AppraisalTierCopyRunsEstimate = "copy_runs_estimate"
	// AppraisalTierResearchMedian: the stored median of
	// single-blueprint contracts for a researched original's type
	// at its exact material and time efficiency.
	AppraisalTierResearchMedian = "research_median"
	// AppraisalTierBlueprintFormula: a blueprint copy or researched
	// original priced by the calibrated formula fallback when no
	// stored contract median or copy runs estimate exists.
	AppraisalTierBlueprintFormula = "blueprint_formula"
	// AppraisalTierFallback: the labeled Fuzzwork aggregate,
	// inside its hard expiry, with its as-of stamp.
	AppraisalTierFallback = "fallback"
	// AppraisalTierBuildCost: the stored true-value build
	// cost, the last resort (my ruling, 2026-11-12): it
	// speaks only when no market, estimate or fallback price
	// exists, and every figure it touches is asterisked and
	// labeled as build cost where it is shown.
	AppraisalTierBuildCost = "build_cost"
	// AppraisalTierUnpriced: no tier could price the line.
	AppraisalTierUnpriced = "unpriced"
	// The retired typical tiers of the other pricing modes (the typical
	// buy, or split between the two typicals): kept only so appraisals
	// saved before 2026-12-04 still word their lines.
	AppraisalTierRetiredTypicalBuy       = "typical_buy"
	AppraisalTierRetiredTypicalSplit     = "typical_split"
	AppraisalTierRetiredTypicalSplitSell = "typical_split_sell"
	AppraisalTierRetiredTypicalSplitBuy  = "typical_split_buy"
	// AppraisalTierOwnSplit: a split price averaging two of our own
	// figures from different tiers, such as the sell estimate and the
	// typical buy. AppraisalTierOwnFallbackSplit: a split price with
	// the Fuzzwork fallback as one half.
	AppraisalTierOwnSplit         = "own_split"
	AppraisalTierOwnFallbackSplit = "own_fallback_split"
	// AppraisalTierBuyDepth: valued by walking open buy orders from
	// highest price down for the line's quantity (buy mode, and the
	// buy half of split): what an instant sale gets.
	AppraisalTierBuyDepth = "buy_depth"
	// AppraisalTierSellDepth: valued by walking open sell orders from
	// lowest price up for the line's quantity (CostToBuy): what the
	// units cost to buy now.
	AppraisalTierSellDepth = "sell_depth"
)

// BookLevel is one open order on one side of a book: its price and
// the units it still holds.
type BookLevel struct {
	Price  float64
	Volume int64
}

// Appraisal pricing modes for AppraisalBasis.
const (
	AppraisalModeSell  = "sell"
	AppraisalModeBuy   = "buy"
	AppraisalModeSplit = "split"
	AppraisalModeMark  = "mark"
)

// SRPLossValuation is the replacement-cost valuation for an SRP claim, using
// clamped Sell plus source/confidence metadata so reviewers see when a spike
// was clamped.
type SRPLossValuation struct {
	LossValue   float64
	Source      string
	Confidence  string
	Clamped     bool
	ClampedNote string
}

// AppraisalBasis is a user-selected pricing basis: the hub
// region whose figures speak first, the side (sell is worth, buy
// walks the buy orders for each line's quantity, split averages the
// two), and a percent modifier applied on top of the selected price.
// CostToBuy instead walks the sell orders for each line's quantity,
// whatever the mode. The zero value is the house default: the
// default region, sell, 100%.
type AppraisalBasis struct {
	RegionID  int64   // hub region; 0 means the default region
	Mode      string  // AppraisalModeSell, Buy or Split; "" means sell
	Percent   float64 // 100 means no modifier
	CostToBuy bool    // walk the sell orders for each line's quantity
}

// AppraisalLine is one line handed to the appraisal core: a
// type, a quantity, the singleton item id when the line is one
// unique item (0 otherwise), and which side of an exchange it
// sits on. The core API carries no contract fields by design:
// callers pass lines in, totals come out.
//
// A blueprint copy line carries its copy facts: the core
// prices a copy ONLY from the stored copy medians (schema
// 061), never from the type-level order -- a copy is not its
// original, and every market price for a blueprint type is
// the original's. Runs is the copy's remaining runs (0 when
// the caller does not know them: no median is keyed without
// runs, so the line stays unpriced). The efficiency figures
// ride along for the callers that word them; the median
// lookup keys on type and runs alone.
type AppraisalLine struct {
	TypeID   int64
	Quantity int64
	ItemID   int64
	Included bool // false: the want side of an exchange

	BlueprintCopy      bool // the line is a blueprint copy, not an original
	Runs               int64
	MaterialEfficiency int64
	TimeEfficiency     int64
}

// AppraisedLine is one line after pricing: the unit price its
// tier gave (0 when unpriced), the line value, the tier, and
// when that tier's figure was current.
// AskEvidence is what live public contracts ask for a type no
// house tier prices: the lowest and highest single-item ask and
// how many contracts ask. Asks are what sellers want, not what
// anything sold for, so no total, sort or estimate reads them.
type AskEvidence struct {
	Low, High float64
	Count     int64
}

// AbyssalWant is one mutated item to have its rolls fetched.
type AbyssalWant struct {
	ItemID int64
	TypeID int64
}

type abyssalRequesterKey struct{}

// WithAbyssalRequester marks ctx with who is asking for abyssal roll
// lookups ("u:<account>" signed in, "ip:<address>" signed out), the
// key their lookup allowance is kept under (in memory only).
func WithAbyssalRequester(ctx context.Context, requester string) context.Context {
	return context.WithValue(ctx, abyssalRequesterKey{}, requester)
}

// AbyssalRequesterFrom returns the requester WithAbyssalRequester set,
// or "".
func AbyssalRequesterFrom(ctx context.Context) string {
	s, _ := ctx.Value(abyssalRequesterKey{}).(string)
	return s
}

// Note words the asks for the line beside an unpriced item, with
// the warning that they are not a price.
func (a AskEvidence) Note() string {
	span := humanize.ISKCompact(a.Low)
	if hi := humanize.ISKCompact(a.High); hi != span {
		span += " to " + hi
	}
	verb := "ask"
	if a.Count == 1 {
		verb = "asks"
	}
	return fmt.Sprintf("%s %s %s ISK. Asking prices only, not a price: do not rely on them.",
		humanize.Plural(int(a.Count), "live contract"), verb, span)
}

type AppraisedLine struct {
	TypeID    int64
	Quantity  int64
	ItemID    int64
	Included  bool
	UnitPrice float64
	LineValue float64
	Tier      string
	AsOf      time.Time
	Priced    bool
	// SourceRegionID is the region whose swept book spoke
	// for a hub-priced line when it differs from the
	// pricing basis's region: a global-market type (PLEX)
	// priced at a hub speaks from the global market's book,
	// and readers word its provenance from this, never from
	// the hub's name. Zero when the basis region's own book
	// (or a basis-independent tier) spoke.
	SourceRegionID int64
	// ResearchUnmatched: a researched original (ME or TE above zero)
	// that no stored research median or formula covers: it stays
	// unpriced, never priced at the unresearched original's figure (an
	// improved blueprint is not the base); readers say so.
	ResearchUnmatched bool
	// SampleCount is how many listings the stored copy median,
	// research median, or contract estimate behind the price
	// stands on; zero for every other tier.
	SampleCount int64
	// EstimateBasis words a stored estimate's provenance
	// (for example "from 19 contract asks"); empty otherwise.
	EstimateBasis string
	// DepthNote describes how a walked line filled (buy mode, split,
	// CostToBuy, or slippage warning); empty otherwise.
	DepthNote string
	// Unified microstructure primitives for side-by-side display & badges.
	BuyPrice    float64
	SellPrice   float64
	MarkPrice   float64
	RawBestBuy  float64
	RawBestSell float64
	FlowAlpha   float64
	Confidence  string
	Source      string
	// Evidence ranks the strength of the data behind the price
	// (order_book, confirmed_sale, likely_sale, ask_only, estimate);
	// empty when unpriced.
	Evidence    string
	SlippagePct float64
}

// Appraisal is a priced line list: the lines, the offered and
// wanted totals, and the priced-line coverage of each side (a
// total over 7 of 9 lines says so, here and wherever it is
// stored onward).
type Appraisal struct {
	Lines         []AppraisedLine
	OfferedValue  float64
	WantValue     float64
	PricedOffered int
	OfferedLines  int
	PricedWanted  int
	WantedLines   int
}

// FetchGate is the library seam between the fetch pipeline and a module
// that can answer a fetch from elsewhere (the swarm). Core asks every
// registered gate before it spends ESI on a name, record, structure or
// market history. A gate only ever delays or replaces a fetch: it never
// cancels one, and any failure of a gate (an error, a panic) is read as
// "fetch normally" (core recovers and answers false).
type FetchGate interface {
	// Defer says this fetch should wait for a peer this time. kind is one
	// of the FetchKind values and key names the thing (an id, or
	// "region/type" for a market history).
	Defer(ctx context.Context, deps Deps, kind, key string, now time.Time) bool
	// UrgentHistory serves one due market history from elsewhere before
	// the urgent drain spends ESI; true means it was applied and the ESI
	// fetch may be skipped.
	UrgentHistory(ctx context.Context, deps Deps, regionID, typeID int64) bool
}

// What a fetch is of: the kinds a gate is asked about.
const (
	FetchKindHistory     = "market_history"
	FetchKindTypeName    = "type_name"
	FetchKindCorporation = "corporation_record"
	FetchKindAlliance    = "alliance_record"
	FetchKindStructure   = "structure_name"
)

// MarketKey is one (region, type) pair to warm.
type MarketKey struct {
	RegionID int64
	TypeID   int64
}

// MarketFetchKind is the fetch-state kind of one market key.
func MarketFetchKind(prefix string, key MarketKey) string {
	return prefix + "_" + strconv.FormatInt(key.RegionID, 10) + "_" + strconv.FormatInt(key.TypeID, 10)
}

// Fetch bookkeeping constants shared by the data feed and the modules.
const (
	FetchStateOK           = "ok"
	OrgStateReady          = "ready"
	HistoryPublishHourUTC  = 11 // ESI publishes a day of market history at downtime, about 11:05 UTC
	HistoryPublishMinute   = 30 // asked after 11:30 UTC, the new day is in the answer
	StructureRenameWindow  = 30 * 24 * time.Hour
	StructureMissingWindow = 30 * 24 * time.Hour // a 403/404 structure is asked again after a month
	StructureScope         = "esi-universe.read_structures.v1"
	// WantViewed is the priority of a want a page view noted.
	WantViewed int64 = 3
)

// CorporationRecordPayload is the stored public record behind a corporation
// page: the corporation profile, with the alliance's name and ticker baked
// in when the corporation belongs to one.
type CorporationRecordPayload struct {
	Corp     esi.Corporation `json:"corp"`
	Alliance esi.Alliance    `json:"alliance"`
}

// AllianceMemberCorp is one member corporation of an alliance; Name is
// baked when the drain could resolve it, "" until then.
type AllianceMemberCorp struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// AllianceRecordPayload is the stored public record behind an alliance
// page: the alliance profile plus its member corporations.
type AllianceRecordPayload struct {
	Alliance     esi.Alliance         `json:"alliance"`
	Corporations []AllianceMemberCorp `json:"corporations"`
}

// DecodeCorpPayload reads a stored corporation record: the app's
// {"corp":{...},"alliance":{...}}, or a bare ESI corporation a peer sent.
func DecodeCorpPayload(raw string) (CorporationRecordPayload, bool) {
	var p CorporationRecordPayload
	if err := json.Unmarshal([]byte(raw), &p); err == nil && p.Corp.Name != "" {
		return p, true
	}
	var bare esi.Corporation
	if err := json.Unmarshal([]byte(raw), &bare); err == nil && bare.Name != "" {
		return CorporationRecordPayload{Corp: bare}, true
	}
	return CorporationRecordPayload{}, false
}

// decodeAlliancePayload is decodeCorpPayload for alliance records: the
// app's {"alliance":{...},"corporations":[...]}, or a bare ESI alliance.
func DecodeAlliancePayload(raw string) (AllianceRecordPayload, bool) {
	var p AllianceRecordPayload
	if err := json.Unmarshal([]byte(raw), &p); err == nil && p.Alliance.Name != "" {
		return p, true
	}
	var bare esi.Alliance
	if err := json.Unmarshal([]byte(raw), &bare); err == nil && bare.Name != "" {
		return AllianceRecordPayload{Alliance: bare}, true
	}
	return AllianceRecordPayload{}, false
}

// StructureIDThreshold is where player-structure ids begin: far above the
// station and system ranges.
const StructureIDThreshold = int64(1_000_000_000_000)

// IsStructureID reports whether a bare location id is in the
// player-structure range.
func IsStructureID(id int64) bool { return id > StructureIDThreshold }

// StructureSourceRank orders name provenance: ESI truth always outranks
// the community tier, so a lower-trust name never overwrites a better one.
func StructureSourceRank(source string) int {
	switch source {
	case esi.StructureSourceESI:
		return 3
	case esi.StructureSourceCorp:
		return 2
	case esi.StructureSourceCommunity:
		return 1
	}
	return 0
}

// BriefingTopicDecl declares a family of briefing lines the module
// owns: core's briefing builder produces those lines only when the
// module is built in. The builder stays core's, reading the shared
// snapshots; the declaration is only the gate.
type BriefingTopicDecl struct {
	ID    string
	Title string
}

// NotifyKindDecl declares a kind of notification the module owns: core
// offers it in the settings, produces it and shows it in the bell only when
// the module is built in. After names the kind it follows in the settings.
type NotifyKindDecl struct {
	ID       string
	Title    string
	Standing bool
	Account  bool
	Feature  string
	After    string
}

// Cycle is what a worker-cycle job is given: the fetch allowance left,
// the characters this cycle works, and the time.
type Cycle struct {
	Budget     Budget
	Characters []db.Character
	Now        time.Time
}

// Budget is the cycle's fetch allowance.
type Budget interface {
	// Take spends one fetch, reporting whether it was available.
	Take() bool
	// Exhausted reports that none is left.
	Exhausted() bool
}

// CyclePhase is where in the worker cycle a CycleJob runs.
type CyclePhase string

const (
	// BeforePublicData runs the job ahead of the public-data passes.
	BeforePublicData CyclePhase = "before public data"
	// AfterPublicData runs it right after them.
	AfterPublicData CyclePhase = "after public data"
)

// CycleJob is a pass that runs inside the worker cycle under the cycle’s
// own accounting: it is timed under its Name, guarded like a pass, and
// reports what it stored and whether ESI limited it. Describe is how a
// limit is worded in the log.
type CycleJob struct {
	Name     string
	Describe string
	At       CyclePhase
	Run      func(ctx context.Context, deps Deps, c Cycle) (stored int, limited bool)
}

// PageSection is a block a module contributes to a core page (the admin
// page, the sync page): rendered to HTML, with an anchor and a title for
// the page’s own jump links.
type PageSection struct {
	Anchor string
	Title  string
	Render func(ctx context.Context, deps Deps) template.HTML
}

// Page declares a template file rendered by the module, its default section,
// and any client scripts that must be loaded for it.
type Page struct {
	Template string
	Section  string
	Scripts  []string
}

// CalendarFleet is one fleet as the calendar shows it.
type CalendarFleet struct {
	ID        int64
	Title     string
	StartsAt  time.Time
	Cancelled bool
	// Answer is the account's own sign-up answer, if it has given one.
	Answer string
}

// VerifiedPilot is a character proved through EVE sign-in by someone
// with no account here.
type VerifiedPilot struct {
	CharacterID int64
	Name        string
}

// PlaceRef is a place's title with the ids it can link by (see the
// core link policy: station, then structure, then system, otherwise
// plain text).
type PlaceRef struct {
	Name        string
	StationID   int64
	StructureID int64
	SystemID    int64
}

// Scope is one ESI scope a module wants, with what granting it adds,
// in words the player reads on the sign-up and re-link screens.
type Scope struct {
	Scope   string
	Unlocks string
}

// SitemapRow is one stored page a module lists in sitemap.xml.
type SitemapRow struct {
	Path       string
	LastMod    string // 2006-01-02, "" when unknown
	ChangeFreq string
	Priority   string
}

// SitemapEntry is one public page a module adds to sitemap.xml.
type SitemapEntry struct {
	Path       string // e.g. "/industry/pi/"
	ChangeFreq string
	Priority   string
}

// JobPhase is where in the worker cycle a module job runs: the cycle's
// structure is core's, and a job names the pass it follows.
type JobPhase string

const (
	// AfterMarket runs the job after the market data pass.
	AfterMarket JobPhase = "market"
	// AfterGuidePrices runs it right after the market guide refresh,
	// ahead of the character pass.
	AfterGuidePrices JobPhase = "guide"
	// AfterNotifications runs it last, with everything the cycle
	// fetched already stored and this cycle's notifications made.
	AfterNotifications JobPhase = "notifications"
)

// WorkerJob is a pass a module runs in the worker cycle, under its own
// name and its own panic guard (one job failing leaves the others
// running). Start is called once per cycle at its phase. A job with
// slow work that must not hold the cycle starts it with Deps.Background
// and returns; a job that is meant to run in the cycle, as a bounded
// pass does, simply does its work before it returns.
type WorkerJob struct {
	Name  string
	After JobPhase // AfterMarket when empty
	Start func(ctx context.Context, deps Deps)
}

// NotifyEvent is one notification offered for delivery.
type NotifyEvent struct {
	Kind        string
	CharacterID int64 // 0 for an account-level event
	Title       string
	URL         string
}

// NotifyMessage is a notification as it is sent outside the site: the
// notifier has already condensed a burst (a few are sent one by one,
// many as a single line with a count).
type NotifyMessage struct {
	Title string
	Body  string
	URL   string // a site path; Deps.SiteURL makes it a full address
}

// Notification is one batch of new notifications for one account.
type Notification struct {
	Events   []NotifyEvent
	Messages []NotifyMessage
}

// Deliverer sends a Notification to the account through one channel.
//
// Delivery is a fan-out: the notifier offers every notification to
// every registered Deliverer, in registration order. Each Deliverer
// honors the account's own preferences for its channel (an account that
// has not asked for it gets nothing from it). The result says whether
// THIS channel delivered it; it is information for logs and
// diagnostics. A true never stops the others, and nothing is
// first-claim-wins: the top bar, browser push and every module channel
// each deliver the same notification independently. A failure loses
// nothing, because the notification is already stored in the top bar.
type Deliverer func(ctx context.Context, deps Deps, userID int64, n Notification) (delivered bool)

// SettingsSection is a module's contribution to the notification
// settings page.
type SettingsSection struct {
	// Channel renders inside the settings form, under the per-kind
	// table (an "also send these by <channel>" box). Nil means none.
	Channel func(ctx context.Context, deps Deps, r *http.Request, userID int64) template.HTML
	// Account renders below the form as a section of its own (connect
	// or disconnect the channel's account). Nil means none.
	Account func(ctx context.Context, deps Deps, r *http.Request, userID int64) template.HTML
	// Save is called when the form is saved, with the submitted values;
	// an error makes the save report failure.
	Save func(ctx context.Context, deps Deps, userID int64, form url.Values) error
}

// WhoChoice is one thing a rule can be about: Value is "kind" or
// "kind:ref".
type WhoChoice struct {
	Value, Label string
}

// FleetSRP is one fleet as its Ship Replacement tab sees it, for the
// person looking. Pilots are the characters they can claim for: an
// account's, or a verified pilot's one. Member reads members-only
// records, and a pilot's public corporation never counts for it.
type FleetSRP struct {
	Op        db.Op
	Owner     standing.Owner
	OwnerName string
	UserID    int64
	Pilots    []NamedChoice
	Member    bool
	Handles   bool
	Tabs      []NavLink
}

// RegionPick is one region in a region picker (the regionselector
// partial). Note is the short line beside its name ("Trade hub,
// Jita"); Tags are extra words typing may match ("hub jita"). Href is
// the option's address in link mode; field mode ignores it.
type RegionPick struct {
	ID         int64
	Name       string
	Note, Tags string
	Href       string
	Active     bool
}

// RegionPicker is a region picker's data. With Field empty it is in
// link mode: each option is a link. With Field set it is in field
// mode: each option fills the hidden input named Field (with the id
// FieldID when a script reads it), which starts at Value, inside the
// page's form. Label names the picker's box for screen readers when a
// page carries more than one ("Buy in"); it defaults to "Market
// region". Submit marks the field data-autosubmit, so a pick submits
// the form. A pick with ID 0 (the "Anywhere" option) sets the field
// empty.
type RegionPicker struct {
	Field   string
	FieldID string
	Value   int64
	Label   string
	Submit  bool
	Picks   []RegionPick
}

// OwnerOption is one corporation or alliance in an owner chooser.
type OwnerOption struct {
	ID     int64
	Name   string
	Active bool
	// Param and Value are what the option's link sets in the address.
	Param, Value string
	// Href, when set, is the option's whole address instead, for a page
	// that keeps other choices (a time span) when the owner changes.
	Href string
}

// DiscordConfig is the Discord access an install has: the sign-in
// application and the bot. HTTP and BaseURL are test injections.
type DiscordConfig struct {
	ClientID     string
	ClientSecret string
	BotToken     string
	HTTP         *http.Client
	BaseURL      string
}

// ModelConfig is the access a module has to the configured language
// model. MetaKey holds MODEL_API_KEY: a Google AI Studio key (AQ. or AIza)
// selects Gemini, any other key Meta's Muse Wonder, and no key Gemma on
// Cloudflare Workers AI. GeminiModel holds GEMINI_MODEL, the Gemini
// model to ask (empty means the default). HTTP, MetaAPIBase and
// GeminiAPIBase are test injections; nil and empty mean the real endpoints.
type ModelConfig struct {
	MetaKey             string
	GeminiModel         string
	CloudflareAccountID string
	CloudflareToken     string
	HTTP                *http.Client
	MetaAPIBase         string
	GeminiAPIBase       string
}

// Configured reports whether a model can be asked at all: a model API
// key (Gemini or Meta), or both Cloudflare credentials.
func (c ModelConfig) Configured() bool {
	return c.MetaKey != "" || (c.CloudflareAccountID != "" && c.CloudflareToken != "")
}

// UsesGemini reports whether Gemini answers: MODEL_API_KEY is a Google
// AI Studio key, free or paid tier. AI Studio issues AQ. keys since
// May 2026; older keys start with AIza.
func (c ModelConfig) UsesGemini() bool {
	return strings.HasPrefix(c.MetaKey, "AQ.") || strings.HasPrefix(c.MetaKey, "AIza")
}

// UsesMeta reports whether Muse Wonder answers: MODEL_API_KEY is set
// and is not a Google AI Studio key.
func (c ModelConfig) UsesMeta() bool { return c.MetaKey != "" && !c.UsesGemini() }

// SuggestPool represents a search or quick-jump suggestion pool.
type SuggestPool struct {
	Name string
}

// NavLink is one rendered nav link for category menus and section tab strips.
type NavLink struct {
	Href   string
	Label  string
	Active bool
}

// NavGroup is one labelled cluster of a grouped section's links:
// the sidebar menu renders a grouped section as clusters under
// their headings, mirroring the section's tab strip.
type NavGroup struct {
	Label string
	Icon  template.HTML
	Links []NavLink
}

// SwitcherEntry is one linked character in the header switcher.
type SwitcherEntry struct {
	ID          int64
	Name        string
	Tags        string
	PortraitURL string
	Active      bool
	Relink      bool
}

// CharLink is one entry in a character picker or switcher.
// Href, when set, is the pick's destination; empty means the
// picker's default ?character= link. Image, when set, is the
// entry's portrait or logo, shown at the row's right edge.
type CharLink struct {
	ID     int64
	Name   string
	Active bool
	Tags   string
	Href   string
	Image  string
}

// BottomNavItem is one slot in the phone bottom bar: a section
// landing link, or the Sections button (Sheet true, no Href) that
// opens the sections sheet.
type BottomNavItem struct {
	Label   string
	Href    string
	Section string
	Active  bool
	Sheet   bool
}

// BottomSection is one section row of the phone menu: the
// section's landing link (the row's no-JS target) and a one-line
// summary of what the section holds. A Direct section has one page,
// so its row goes there instead of opening a screen of one row.
type BottomSection struct {
	Label   string
	Href    string
	Section string
	Active  bool
	Summary string
	Direct  bool
}

// ShellData holds all the layout, session, nav, and shell state
// needed by base.html and shared partials.
type ShellData struct {
	Version      string
	AssetVersion string
	// BuildHash is the SHA-256 of the running binary, the same
	// hash the release's signed manifest publishes for it; it
	// rides in the footer line's "view hash" pop-up. It is
	// filled from the app's startup build identity
	// (core_build.go); handlers never set it.
	BuildHash string
	// BuildHashShort is BuildHash's first nine characters, the
	// part the footer line itself prints. Filled wherever
	// BuildHash is.
	BuildHashShort string
	// StatusPage is the configured public status page's URL
	// (STATUS_PAGE_ORIGIN), linked from the footer as Service
	// Health. Empty when no status page is configured, and the
	// footer offers no link then.
	StatusPage    string
	LoggedIn      bool
	IsAdmin       bool
	Demo          bool // the session is the shared demo account (demo.go)
	CharacterName string
	SSOConfigured bool
	AutoRefresh   bool
	NavState      string
	Notice        string
	Error         string
	Section       string
	NavPage       string
	// NavAs is the page whose place in the menus this one takes, when
	// it serves another section's work: the public fits browser picking
	// fits for a doctrine sits under Doctrines. NavPage still names the
	// page itself, since its sheets and scripts load by that name.
	NavAs    string
	Scripts  []string
	HeadMeta template.HTML
	Switcher []SwitcherEntry
	// SheetSwitcher is the phone sheet's character grid: the
	// switcher capped to the grid's cells (nav.go's
	// sheetSwitcherCap), with the pilots past the cap counted in
	// SheetMoreCount for the grid's overflow tile. The full
	// Switcher still feeds the header and sidebar switchers.
	SheetSwitcher  []SwitcherEntry
	SheetMoreCount int
	ViewerChars    map[int64]bool
	Notify         any
	NotifyPoll     int
	NotifyPrompt   any
	NotifySettings any
	NavLinks       map[string][]NavLink
	NavGroups      map[string][]NavGroup
	SectionTabs    []NavLink
	SectionSubTabs []NavLink
	// AdminNav is the sidebar's Admin menu, one link per Admin
	// tab; set for administrators only.
	AdminNav       []NavLink
	BottomNav      []BottomNavItem
	BottomSections []BottomSection
	// SubTabNote is a quiet right-aligned readout a page
	// may set for its subtab row (today: the contract
	// search's sweep telemetry). Empty shows nothing.
	SubTabNote   string
	NavCharacter int64
	// AxonPaired says the account has a paired EveSynapse Axon
	// device, so the Intel menu links to Axon's fixed local
	// address. Set by the shell fill; a device being paired says
	// nothing about whether it is running right now.
	AxonPaired bool
	// The account theme (ui_theme.go), rendered onto <html> by
	// base.html so a signed-in load paints it on any device.
	// ThemeAccount says the render is a signed-in one; ThemeStored
	// says the account has a saved theme, carried by ThemeScheme,
	// ThemeTier, ThemeBackdrop and ThemeVision (the colour-blind
	// mode). All unset is the anonymous
	// render, where the browser's local choice rules as before.
	ThemeScheme    string
	ThemeTier      string
	ThemeBackdrop  string
	ThemeVision    string
	ThemeStarsOnly bool
	ThemeAccount   bool
	ThemeStored    bool
	// Banners is the administrators' global notices this render
	// shows above the page body (notices.go); nil when none.
	Banners any
}

// Shell returns a pointer to the embedded ShellData so that
// any struct embedding ShellData satisfies the shellProvider interface.
func (s *ShellData) Shell() *ShellData {
	return s
}

// Deps is the narrow foundation interface consumed by module packages.
// Modules consume this interface, never the concrete Application struct.
// Activity kinds counted by the Admin analytics recorder.
const (
	ActivityContractSearch = "contract_search"
	// ActivitySwarmBytes sums response bytes served to swarm
	// peers, not occurrences.
	ActivitySwarmBytes = "swarm_bytes"
)

// SparkKey names one priced figure's history: a type in a region.
type SparkKey struct{ RegionID, TypeID int64 }

// PriceSpark is one figure's stored 30-day price line twice over:
// Card for the hover (sparkFig), Line drawn small for a trend column.
type PriceSpark struct {
	Card template.HTML
	Line template.HTML
}

// TheForgeRegionID is the house price region: the pricing engine's
// default hub, so a figure priced from its book keys its hover card here.
const TheForgeRegionID int64 = 10000002

// LiveFeed is one named Server-Sent Events broadcast: Serve holds a
// stream open for one browser (onOpen runs once the subscriber is
// counted, so a feed's producer can start on its first viewer),
// Publish sends one event to every open stream without blocking,
// and Subscribers says how many are open.
type LiveFeed interface {
	Serve(w http.ResponseWriter, r *http.Request, onOpen func())
	Publish(event string, payload []byte)
	Subscribers() int
}

type Deps interface {
	DB() *db.Queries
	StockInventory(ctx context.Context, userID int64, corporate bool, ownerID int64, tracked map[int64]bool) (StockInventory, error)
	// PipelineJobInstallers lists installers visible in an authorized stored
	// snapshot. It never borrows another account's corporation access.
	PipelineJobInstallers(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]PipelineInstaller, bool, error)
	// PipelineAssetOptions lists selectable asset branches and quantities
	// from an authorized stored snapshot.
	PipelineAssetOptions(ctx context.Context, userID int64, corporate bool, ownerID int64) (PipelineAssetOptions, error)
	// NoteActivity ticks one analytics event counter (a contract
	// search, a sign-in) for the Admin page's Activity panel.
	NoteActivity(kind string)
	// NoteActivityN adds n to one analytics counter; the swarm's
	// bytes-served counter uses it with byte counts.
	NoteActivityN(kind string, n int64)
	ValuationPrices(ctx context.Context) map[int64]esi.MarketPrice
	// SRPLossValue values a loss at current replacement cost (clamped Sell)
	// and reports Source/Confidence and spike-clamp status for SRP review.
	SRPLossValue(ctx context.Context, killmailID int64, payload string) SRPLossValuation
	// GetItemPrices returns canonical precomputed ItemPrice rows for a bounded
	// set of types in regionID.
	GetItemPrices(ctx context.Context, regionID int64, typeIDs []int64) (map[int64]pricing.ItemPrice, error)
	// GetBlueprintPrices returns canonical prices for a bounded batch of
	// blueprint copy or researched-original keys with full RAM and
	// LOW_RAM_MODE=1 parity.
	GetBlueprintPrices(ctx context.Context, keys []pricing.BlueprintKey) (map[pricing.BlueprintKey]pricing.ItemPrice, error)
	// WalkBooks executes deterministic Layer 1 order-book walks for a batch.
	WalkBooks(ctx context.Context, regionID int64, side string, qtys map[int64]int64) (map[int64]pricing.BookWalkResult, error)
	// HouseValues is each of typeIDs' price in the house order, with
	// its tier and as-of (the appraisal tool's sell order: own
	// fresh, estimate, outside fallback, own stale, build cost):
	// what fits and the planners price from. A bounded read.
	HouseValues(ctx context.Context, typeIDs []int64) map[int64]fitview.HouseValue
	// TrueValues is the stored true-value estimated sell per
	// type (thin types only).
	TrueValues(ctx context.Context) map[int64]float64
	// AskEvidence is the live single-item contract asks behind a
	// type the true-value pass could not price: shown beside the
	// gap with a warning, never used as a price. ok is false when
	// the type is priced or nobody is asking.
	AskEvidence(ctx context.Context, typeID int64) (AskEvidence, bool)
	// QueueAbyssalWants queues mutated items for the worker's dogma
	// fetch under source, for userID (0 when signed out), within the
	// queue's limits. It returns the item IDs now pending: newly
	// queued or already waiting.
	QueueAbyssalWants(ctx context.Context, source string, userID int64, wants []AbyssalWant) map[int64]bool
	// ReadAbyssalItems reads unknown mutated items' rolls from ESI
	// and scores them within wait, inside the requester's lookup
	// allowance (AbyssalRequesterFrom) and ESI's error budget. It maps
	// each item read to whether its score landed in time; callers
	// queue the rest.
	ReadAbyssalItems(ctx context.Context, wants []AbyssalWant, wait time.Duration) map[int64]bool
	// AbyssalRequester names who is asking in r: the signed-in account,
	// else the visitor's address (kept in memory only).
	AbyssalRequester(r *http.Request) string
	// EstimateBasis returns the plain-English provenance behind a
	// stored estimate (sample count and source), or "" when none.
	EstimateBasis(ctx context.Context, typeID int64) string
	LoadCorpSnapshot(ctx context.Context, characterID int64, kind string, out any) bool
	// IndustryJobs reads selected linked pilots' personal and corporation
	// jobs using the current account's access. It never calls ESI.
	IndustryJobs(ctx context.Context, characterIDs []int64) IndustryJobsState
	PINotEnabled(ctx context.Context, ch db.Character) bool
	PublicShell(ctx context.Context) ShellData
	PickCharacter(ctx context.Context, r *http.Request, path string) ([]db.Character, db.Character, []CharLink, error)
	CharacterScope(characters []db.Character, raw string, href func(string) string) (ScopeSelector, []int64)
	Render(ctx context.Context, w http.ResponseWriter, status int, page string, data any)
	AnonPages() func(http.Handler) http.Handler
	// AnonSim is the tighter per-address allowance for pages whose
	// result can be large (the simulator, the build planner).
	AnonSim() func(http.Handler) http.Handler
	// RequireAuth guards a route group for signed-in accounts.
	RequireAuth() func(http.Handler) http.Handler

	// UserID is the signed-in user's id, 0 when anonymous.
	UserID(ctx context.Context) int64
	// LoadGlobalSnapshot reads one public-data snapshot (wars,
	// incursions, ...) the worker keeps warm; false until it exists.
	LoadGlobalSnapshot(ctx context.Context, kind string, out any) bool
	// UserCorporationIDs is every corporation the user's characters
	// belong to.
	UserCorporationIDs(ctx context.Context, userID int64) map[int64]bool
	// OrgLink renders an alliance or corporation as a link to its page.
	OrgLink(ctx context.Context, corporationID, allianceID int64) template.HTML
	// SystemRef is a solar system's title with its link ids.
	SystemRef(ctx context.Context, systemID int64) PlaceRef
	// SystemSecurity is a solar system's stored security status the
	// way pages show it: the one-decimal text and the color tier of
	// the .sec-pill (the fleet overview's location badge). known is
	// false when the SDE has no row for the system.
	SystemSecurity(ctx context.Context, systemID int64) (text string, tier int, known bool)
	// SystemRegion is a solar system's region name from the stored
	// SDE (sde_systems joined to sde_regions); known is false when
	// the SDE has no system row or no name for its region.
	SystemRegion(ctx context.Context, systemID int64) (name string, known bool)
	// ConstellationName reads the worker-warmed constellation name cache.
	ConstellationName(id int64) (string, bool)
	// FormatFinish writes an ESI timestamp the way pages show times.
	FormatFinish(ts string) string
	// HumanizeEnum turns an ESI snake_case enum into words.
	HumanizeEnum(s string) string
	// WarDetailWindow is how many of the newest wars the worker keeps
	// details warm for.
	WarDetailWindow() int

	// ModelConfig is the configured language model's access.
	ModelConfig() ModelConfig
	// Background runs fn in a goroutine the application waits for on
	// shutdown.
	Background(fn func())
	// TypeName is an item's name from the name caches, falling back to
	// the local static data; "Type #id" when unknown.
	TypeName(ctx context.Context, typeID int64) string
	// StationRef resolves an order location to its title and link ids
	// (memo keeps a render to one resolution per location).
	StationRef(ctx context.Context, memo map[int64]PlaceRef, locationID int64) PlaceRef
	// SpreadDefaults are the core-owned default minimum spread (percent)
	// and row cap for reading the stored spread statistics: shared data,
	// the same numbers whichever module or page reads them.
	SpreadDefaults() (minSpreadPct float64, rowCap int)
	// PriceSparks is the price hover card for each listed (region,
	// type) figure, read from the stat pack's stored 30-day line
	// (one bounded read per region); none when the reader has hover
	// cards switched off or the region keeps no daily history.
	PriceSparks(ctx context.Context, keys []SparkKey) map[SparkKey]template.HTML
	// PriceSparkLines is the same stored line for a table that draws
	// it in a trend column of its own: the line for every signed-in
	// reader, the card only when hover cards are on.
	PriceSparkLines(ctx context.Context, keys []SparkKey) map[SparkKey]PriceSpark

	// --- names, sessions and shared feeds (the build planner reads these) ---

	// CachedTypeNames and CachedPlaceName are cache-only name reads.
	CachedTypeNames(ctx context.Context, ids []int64) map[int64]string
	CachedPlaceName(ctx context.Context, id int64) (string, bool)
	// NotePlaceWant asks the worker to resolve a place the page lacked.
	NotePlaceWant(ctx context.Context, id int64)
	// SessionCharacterID is the session's acting character, 0 when none.
	SessionCharacterID(ctx context.Context) int64
	// SlotSkillIDs resolves the industry slot skills' type ids by name.
	SlotSkillIDs(ctx context.Context) map[string]int64
	// WriteSuggest answers with the shared autocomplete shape.
	WriteSuggest(w http.ResponseWriter, rows []SuggestItem)
	// ServeCSV writes a CSV download the way every export does.
	ServeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string)

	// --- skills and fragments (the skill plans module reads these) ---------

	// SkillsViewOpened tells the foresight that this account opened the
	// character's skills views, so their snapshots stay warm.
	SkillsViewOpened(ctx context.Context, userID, characterID int64)
	// LiveSkillqueue is the queue entries still to train at now.
	LiveSkillqueue(queue esi.Skillqueue, now time.Time) esi.Skillqueue
	// RenderFragmentStatus answers with one named template of a page
	// file (the live-region swap), at the given status.
	RenderFragmentStatus(w http.ResponseWriter, status int, page, define string, data any)

	// --- market data the market pages share ---------------------------------

	// MarketRegions is the regions the market pages offer, in menu order;
	// DefaultMarketRegion is the one a page starts on, MarketRegionName
	// names any region the market knows.
	MarketRegions() []RegionOption
	// MarketHubStation is a hub region's main trade station:
	// the one market an appraisal in that region centers on.
	MarketHubStation(regionID int64) (int64, bool)
	// TradePricer resolves net-trade rates for a page render:
	// the broker fee and sales tax a round trip pays, for the
	// characters in the page's scope (the ?scope= parameter).
	// Anonymous readers get perfect skills and relations.
	// The path is the page's own, for the scope control's links.
	TradePricer(ctx context.Context, q map[string][]string, path string) TradePricer
	DefaultMarketRegion() int64
	// GlobalMarketRegion is ESI's global market region, the
	// one market that is not a place: global-market types
	// (PLEX) trade there instead of in any hub region.
	GlobalMarketRegion() int64
	// MarketRegionName names a region the market may show; false for any
	// other region. MarketHubName names a trade hub or the global
	// market, for pages that work only there; false for any other
	// region.
	MarketRegionName(ctx context.Context, id int64) (string, bool)
	MarketHubName(id int64) (string, bool)
	// MarketHubRegion reports whether id is a trade hub, excluding the global market.
	MarketHubRegion(id int64) bool
	// MarketAllRegions lists every region the market sweeps for
	// items: the trade hubs, then every other K-space region.
	// RegionPicks builds a region picker's options for ids (hubs
	// first, then by name), current active, href giving each link in
	// link mode (nil in field mode; RegionHref builds one).
	MarketAllRegions(ctx context.Context) []int64
	// MarketCombinedRegions lists the market's made-up regions,
	// Universe and Trade hubs, where this instance builds them (none in
	// low-RAM mode).
	MarketCombinedRegions() []int64
	RegionPicks(ctx context.Context, ids []int64, current int64, href func(regionID int64) string) []RegionPick
	// QueueHistoryWant asks the worker for a type's price history in a
	// region at the page-want priority; nothing is fetched here.
	QueueHistoryWant(ctx context.Context, regionID, typeID int64) error
	// AgeText says how long ago a stored row was written: "12 minutes ago".
	AgeText(t time.Time) string
	// TypeNameOrID is an item's name from the name caches, "Type #id"
	// when unknown (and the page wants it resolved).
	TypeNameOrID(ctx context.Context, typeID int64) string

	// --- stored state and the game's API, for the fitting tool ----------------

	// StoredSnapshot reads one stored snapshot of a character; an error
	// when none is stored.
	StoredSnapshot(ctx context.Context, ch db.Character, kind string, out any) error
	// RenderFragment answers with one named template of a page file.
	RenderFragment(w http.ResponseWriter, page, define string, data any)
	// ExecuteFragment renders one named template of a page file
	// into a string, for a live feed to send.
	ExecuteFragment(page, define string, data any) (string, error)
	// LiveFeed is the named Server-Sent Events broadcast every
	// caller with the same name shares (livefeed.go).
	LiveFeed(name string) LiveFeed
	// SuggestTypes is the shared item search over the stored types; pool
	// narrows it ("market" for anything sold).
	SuggestTypes(ctx context.Context, query, pool string, limit int64) []SuggestItem
	// CorrectSearch is a query with its misspellings fixed against
	// the static data names (items, systems, regions), for a search
	// that found nothing as typed; ok is false when nothing changed.
	CorrectSearch(query string) (string, bool)
	// AccessToken is a valid access token for one of the account's
	// characters, refreshed if it was about to lapse.
	AccessToken(ctx context.Context, ch db.Character) (string, error)
	FetchStructureSellOrders(ctx context.Context, ch db.Character, structureID int64) ([]esi.MarketOrder, time.Time, error)
	// PostESI posts JSON to an authenticated game API path and decodes
	// the answer into out; a refusal is an *esi.StatusError.
	PostESI(ctx context.Context, token, path string, body, out any) error
	// PostESINoContent posts with a token where success is a bare
	// 2xx with no body to decode (the /ui/openwindow/ routes
	// answer 204); a refusal is an *esi.StatusError.
	PostESINoContent(ctx context.Context, token, path string, body any) error
	// AppraiseLines prices a line list against the house price
	// order from stored data only (the pricing engine's Forge
	// prices from our own swept orders, then the stored
	// true-value estimated sell, then the labeled outside
	// fallback inside its expiry, else unpriced). No ESI, no
	// guide average, ever.
	AppraiseLines(ctx context.Context, lines []AppraisalLine) (Appraisal, error)
	// AppraiseLinesWithBasis prices like AppraiseLines under a
	// user-selected basis: the hub region's engine prices and
	// walked orders in the chosen mode, with the percent modifier applied on
	// top. Copy-median and abyssal-estimate lines keep their
	// basis independence; only the percent modifier reaches
	// them. Stored reads only, like AppraiseLines.
	AppraiseLinesWithBasis(ctx context.Context, lines []AppraisalLine, basis AppraisalBasis) (Appraisal, error)
	// SellOrderDepth is the sell side of typeIDs' books in regionID
	// (the global market's for global-market types the region lacks),
	// lowest price first: the held book at any age, else the stored
	// top orders. A type with nothing on sale is absent.
	SellOrderDepth(ctx context.Context, regionID int64, typeIDs []int64) (map[int64][]BookLevel, error)
	// RefreshSnapshot fetches and stores one snapshot of a character now.
	RefreshSnapshot(ctx context.Context, ch db.Character, kind string) error

	// ModuleEnabled reports whether another module is compiled in, for the
	// surfaces that only make sense with it.
	ModuleEnabled(id string) bool
	// StorePublicFitPageNow builds a public fit’s stored page now, on its
	// owner’s request.
	StorePublicFitPageNow(ctx context.Context, fitID int64)
	// DoctrineFitDoc reads one of a corporation’s doctrine fits the
	// account may use, as a fit document.
	DoctrineFitDoc(ctx context.Context, userID, fitID int64) (*fitview.FitDoc, bool)
	// KillFitEFT is a public kill's lost fitting as EFT text, the
	// text the kill page's Copy fit gives; false for a kill that is
	// not public or whose full killmail is no longer kept.
	KillFitEFT(ctx context.Context, killID int64) (string, bool)

	// --- the corporation foundation (core keeps the access model and the feed) ---

	// CorpSection resolves the display state of one corporation snapshot
	// kind: loaded, still warming, or refused for want of an in-game role.
	CorpSection(ctx context.Context, characterID int64, kind string, out any) CorpSectionState
	// PickCorpPage resolves a corporation sub-page: the account’s active
	// character, its switcher, and its corporation’s display identity.
	// ok=false means the session has no user or no characters yet.
	PickCorpPage(ctx context.Context, r *http.Request) (CorpPageSelection, bool, error)
	// CorpStructureNames maps structure ids to the names in the stored
	// structures snapshot.
	CorpStructureNames(ctx context.Context, characterID int64) map[int64]string
	// CorpLocationTitle titles an order or asset location.
	CorpLocationTitle(ctx context.Context, locationID int64, structureNames map[int64]string) string
	// LinkPlaceMemo links a location by the core link policy, memoised
	// per render.
	LinkPlaceMemo(ctx context.Context, memo map[int64]PlaceRef, locationID int64, title string) PlaceRef
	// ResolvedStructureTitle is a player structure’s resolved name, "".
	ResolvedStructureTitle(ctx context.Context, structureID int64) string
	// TxnCounterparty names the other side of a wallet transaction.
	TxnCounterparty(ctx context.Context, id int64) (name string, isChar, isCorp bool)
	// CorpAssetTree groups stored corporate assets for the two-pane browser.
	CorpAssetTree(ctx context.Context, items []esi.Asset, structures map[int64]string, divisions []esi.CorpDivision, characterID int64, pick, search string, useRegex bool, page int) CorpAssetBrowser
	// OrderHealthText says how an order’s price stands against the market.
	OrderHealthText(myPrice float64, status string, stationBest, regionBest float64) (string, bool)
	// CorpDisplayName and OwnerPermits are the access model the
	// corporation modules ask.
	CorpDisplayName(ctx context.Context, corpID int64) string
	OwnerPermits(ctx context.Context, st standing.Standing, owner standing.Owner, permission string) bool
	// OwnerCorporations lists the corporations an owner covers.
	OwnerCorporations(ctx context.Context, o standing.Owner) []int64
	// LocationTitle: a cache-only name.
	LocationTitle(ctx context.Context, id int64, locType string) string

	// DoctrineFitViews reads the fits of some doctrines, by doctrine id.
	DoctrineFitViews(ctx context.Context, doctrineIDs []int64) map[int64][]DoctrineFitView
	// --- the pilot pages: economy and comms ----------------------------------

	// EconSection resolves one stored economy section’s display state: a
	// decoded snapshot wins; otherwise the recorded fetch state decides
	// between the warming note and the failure note.
	EconSection(ctx context.Context, characterID int64, kind string, out any) EconSectionState
	// CalendarFleets lists the fleets an account can see in a span, with
	// its own answer on each.
	CalendarFleets(ctx context.Context, userID int64, from, to time.Time) []CalendarFleet
	// CanPlanFleets reports whether an account can plan a fleet for any
	// owner.
	CanPlanFleets(ctx context.Context, userID int64) bool
	// RelinkURL is the address that re-links a character for one module’s
	// scopes.
	RelinkURL(moduleID string, characterID int64) string
	// CharLinkHTML links a character by the core link policy.
	CharLinkHTML(ctx context.Context, characterID int64, name string) template.HTML
	// NoteCharacterWant asks the worker to resolve a character’s name.
	NoteCharacterWant(ctx context.Context, characterID int64)
	// MarkMailReadLocally records a mail as read in the stored headers.
	MarkMailReadLocally(ctx context.Context, characterID, mailID int64)
	// AttachWalletGraph and WalletFlow build the wallet page’s balance
	// history and the home wallet-flow cells for one character; the results
	// are read by the wallet template only.
	AttachWalletGraph(ctx context.Context, userID, characterID int64, journal esi.WalletJournal, journalLoaded bool, rangeKey string) any
	WalletFlow(ctx context.Context, ch db.Character) any
	// EmptyWalletGraph is the settled-empty balance history.
	EmptyWalletGraph() any
	AllianceDisplayName(ctx context.Context, allianceID int64) string
	// ResolvedCharacterName is a character’s name from every local tier;
	// settled says the local tiers have a final answer.
	ResolvedCharacterName(ctx context.Context, characterID int64) (name string, settled bool)
	CharacterLabelPending(ctx context.Context, characterID int64) bool
	CachedCharacterName(id int64) (string, bool)
	CachedCorpName(id int64) (string, bool)
	// LinkPlace links a location by the core link policy.
	LinkPlace(ctx context.Context, locationID int64, title string) PlaceRef
	EconLocationTitle(ctx context.Context, locationID int64) string
	// RewriteSnapshot edits one stored snapshot in place (what an action
	// that succeeded in the game changes locally, ahead of the next fetch).
	RewriteSnapshot(ctx context.Context, characterID int64, kind string, edit func(payload string) (string, bool))
	// PutESI and PostESIPublic write to the game’s API: an authenticated
	// PUT, and an unauthenticated POST (name lookups).
	PutESI(ctx context.Context, token, path string, body any) error
	PostESIPublic(ctx context.Context, path string, body, out any) error
	// --- the fetch seam: what a module that shares fetched data (the swarm) may ask ---

	// HistoryDueAmong, RecordMarketFetchAt, HistoryCandidates and
	// FetchMarketHistory are the market history bookkeeping; NoteStructureIDs,
	// WantCorporation and WantAlliance queue what pages want resolved.
	// HistoryDueAmong returns, in order, up to limit of the candidates
	// whose history fetch is due under HistoryCurrent, reading the fetch
	// states in bulk.
	HistoryDueAmong(ctx context.Context, candidates []MarketKey, limit int) []MarketKey
	RecordMarketFetchAt(ctx context.Context, kind, state, detail string, at time.Time)
	HistoryCandidates(ctx context.Context) ([]MarketKey, error)
	FetchMarketHistory(ctx context.Context, key MarketKey) ([]esi.MarketHistoryDay, error)
	// ReloadMarketHistory reads a pair's stored history back into the
	// app's in-memory copy after a write that went around it.
	ReloadMarketHistory(ctx context.Context, regionID, typeID int64)
	NoteStructureIDs(ctx context.Context, ids ...int64)
	WantCorporation(ctx context.Context, id, closeness int64) error
	WantAlliance(ctx context.Context, id, closeness int64) error
	// ESIGet reads a public ESI path (unauthenticated) into out;
	// FetchStructure reads a structure with a character’s token.
	ESIGet(ctx context.Context, path string, out any) error
	FetchStructure(ctx context.Context, ch db.Character, id int64) (esi.UniverseStructure, error)
	// The type-name cache the swarm keeps in step with its peers.
	LearnTypeName(id int64, name string)
	ForgetTypeName(id int64)
	MissingTypeNames(limit int) []int64
	NoteTypeNameMiss(id int64)
	// NoteSearchRecord reports a corporation or alliance record
	// stored outside the search index's own store paths (a swarm
	// apply), so the record is searchable from the moment it
	// lands: kind is "corporation" or "alliance".
	NoteSearchRecord(kind string, id int64, state, payload string)
	// PublicOrigin is this install’s public address, "" when it has none.
	PublicOrigin() string
	// RequireAdmin guards a route group for administrators.
	RequireAdmin() func(http.Handler) http.Handler

	// CorpActorFor is how an account acts for a corporation.
	CorpActorFor(ctx context.Context, userID, corp int64) CorpActor
	// SendEVEMail sends an in-game mail from one of the account’s
	// characters; ESIRefusalDetail says why the game refused one.
	SendEVEMail(ctx context.Context, from db.Character, recipientID int64, recipientType, subject, body string, approvedCost int) error
	ESIRefusalDetail(err error) string

	// --- the fit foundation -------------------------------------------------

	// FitBuilder builds fit views (document, EFT, simulation) from the
	// foundation package, over core's stored state.
	FitBuilder() *fitview.Builder
	// FitHologram says whether the viewer wants the fitting hologram in
	// 3D; off, the ring shows the hull's line drawing only.
	FitHologram(ctx context.Context) bool

	// --- public fit upkeep: the work that keeps anonymous renders stored-only ---

	// RefreshPublicFitPages builds the stored pages that are missing or
	// out of date and reports how many it built; FlushFitViews writes the
	// views counted since the last flush. Both are the fitting side’s to
	// do, run by the public fits module’s worker jobs.
	RefreshPublicFitPages(ctx context.Context) int
	FlushFitViews(ctx context.Context)

	// --- public fits (the fitting side keeps the fit-derived parts) ---------

	// DoctrineChosenFor reads the "for" of an address: the doctrine a
	// keeper is choosing fits for, nil unless the account keeps it.
	DoctrineChosenFor(ctx context.Context, userID int64, raw string) *NamedChoice
	// FleetRoles is the fleet-role taxonomy a fit’s tags are matched to.
	FleetRoles() []string
	// FitViewsPending counts a view of a public fit (a prefetch is not a
	// view) and returns the views not yet written to its row.
	FitViewsPending(ctx context.Context, fitID int64) int64
	// PublicFitBody is the fit-derived part of a public fit’s page: its
	// price, and the stored module groups, read-only simulation and EFT.
	PublicFitBody(ctx context.Context, fitID int64, updatedAt time.Time, itemsJSON string, shipTypeID int64) PublicFitBody
	// PublicPageURL makes a site path an absolute address, "" when the
	// install has no public address.
	PublicPageURL(path string) string
	// HeadMeta composes a PageMeta into the escaped head block
	// (description, canonical, Open Graph, twitter card, any
	// structured data) via the one shared mechanism.
	HeadMeta(meta PageMeta) template.HTML

	// --- the session, pages and the site ---------------------------------

	// Sessions is the session manager (OAuth state, flash messages).
	Sessions() *scs.SessionManager
	// Flash leaves a message for the next page this session renders.
	Flash(ctx context.Context, msg string)
	// FlashBack is how a form handler answers: leave a message and go
	// back to path.
	FlashBack(w http.ResponseWriter, r *http.Request, path string) func(string)
	// SiteURL makes a site path a full address for a message read
	// outside the site.
	SiteURL(path string) string
	// PageShell is the shell state of a signed-in page.
	PageShell(ctx context.Context) ShellData
	// SessionIsDemo reports whether the session belongs to the shared
	// demo account, for a module that allows the demo's reads but
	// refuses its own stored writes (demo.go).
	SessionIsDemo(ctx context.Context) bool
	// Fragment renders one named template of a page file to HTML, for a
	// section a module contributes to a core page.
	Fragment(page, define string, data any) (template.HTML, error)
	// PGPool is the database pool, for the few places that need a
	// transaction.
	PGPool() *pgxpool.Pool
	// SealToken and OpenToken encrypt and decrypt a stored token.
	SealToken(plain string, userID int64, field string) (string, error)
	OpenToken(sealed string, userID int64, field string) (string, error)
	// DiscordConfig is this install's Discord access.
	DiscordConfig() DiscordConfig

	// --- standing: the corporation/alliance foundation --------------------

	// StandingFor works an account's standing out from stored data.
	StandingFor(ctx context.Context, userID int64) (standing.Standing, error)
	// ManageableOwners lists the corporations and alliances an account
	// may manage things for (it directs them).
	ManageableOwners(ctx context.Context, userID int64) []standing.Owner
	// GroupOwners lists the owners whose groups an account may keep:
	// its ManageableOwners and the communities it leads or is an admin of.
	GroupOwners(ctx context.Context, userID int64) []standing.Owner
	// VerifiedPilot is the session's verified pilot: someone who proved
	// a character through EVE sign-in and has no account. Nothing it
	// reports grants the right to manage anything.
	VerifiedPilot(ctx context.Context) (VerifiedPilot, bool)
	// OwnerName is how an owner is shown.
	OwnerName(ctx context.Context, o standing.Owner) string
	// CorpAlliance is a corporation's alliance and that alliance's
	// executor corporation (0, 0 when none or not fetched yet).
	CorpAlliance(ctx context.Context, corpID int64) (allianceID, executorCorpID int64)
	// WhoChoices lists what a rule of an owner's can be about, RuleWho
	// says in words who a stored rule is about, ParseRuleWho checks a
	// submitted choice against the owner.
	WhoChoices(ctx context.Context, owner standing.Owner) []WhoChoice
	RuleWho(ctx context.Context, owner standing.Owner, rule standing.Rule) string
	ParseRuleWho(ctx context.Context, owner standing.Owner, raw string) (kind, ref string, ok bool)
	// PickOwner chooses which of the offered owners a page is about
	// (from the address), with the chooser's options.
	PickOwner(ctx context.Context, r *http.Request, offered []standing.Owner) (standing.Owner, []OwnerOption, bool)
	// DoctrineOwners lists the player corporations, alliances and
	// communities an account belongs to, whose doctrines it can read.
	DoctrineOwners(ctx context.Context, userID int64) []standing.Owner
	// ReadsDoctrine reports whether the session can read a doctrine: a
	// public one, one of an owner the account belongs to, or a
	// community's when a verified pilot is an active member. A pilot's
	// public corporation and alliance never count here.
	ReadsDoctrine(ctx context.Context, userID int64, owner standing.Owner, visibility string) bool
	// HoldsProgramme reports whether a standing runs an owner's programme
	// by position, the people who can hand it to someone else.
	HoldsProgramme(ctx context.Context, st standing.Standing, owner standing.Owner, permission string) bool
	// OwnerActorFor is the account's character that acts for an owner,
	// 0 when it has none there.
	OwnerActorFor(ctx context.Context, userID int64, owner standing.Owner) int64
	// FleetSRPFor is one fleet for its Ship Replacement tab; false when
	// the session is not someone the tab opens for. RenderFleetHidden
	// answers that case with the page a hidden fleet gets.
	FleetSRPFor(ctx context.Context, opID int64) (FleetSRP, bool)
	RenderFleetHidden(w http.ResponseWriter, r *http.Request)
	// FleetsVisible says which of some fleets the session can see by
	// their ordinary access rules. A share link does not count.
	FleetsVisible(ctx context.Context, ops []db.Op) map[int64]bool
	// KillmailPayload is a stored killmail as ESI JSON, from a pilot's
	// own killmails or the killboard, with its hash. A killboard row
	// whose detail is gone has no item list.
	KillmailPayload(ctx context.Context, killmailID int64) (payload, hash string, ok bool)
	// SnapshotFleetsOfDoctrine stores the doctrine on every fleet flying
	// it that has started, so an edit made now cannot change them.
	SnapshotFleetsOfDoctrine(ctx context.Context, doctrineID int64) error
	// ResolvedCorpName and DisplayCharacter are cache-only names.
	ResolvedCorpName(ctx context.Context, corpID int64) (string, bool)
	DisplayCharacter(ctx context.Context, characterID int64) string

	// PipelineSupplySummary reads the account's selected authorized hangars
	// and industry job feeds, applies one non-recursive conversion pass and
	// reports physical and incoming pools separately. It never calls ESI.
	PipelineSupplySummary(ctx context.Context, userID int64) (PipelineSupplySummary, error)
}

// Module is the registration contract exposed by every build-selectable module.
//
// A module declares what it needs from the build and from the player,
// all five explicitly (an empty list is written as an empty list, not
// left out): ID and Title, Requires (the modules it depends on),
// Scopes (the ESI scopes it cannot function without) and EnhanceScopes
// (optional scopes, each with the extra feature it unlocks). The build
// tool reads Requires; sign-up, the locked-state notices and the
// scope manifest read Scopes and EnhanceScopes, so no scope list lives
// anywhere else.
type Module struct {
	ID            string
	Title         string
	Requires      []string
	Scopes        []Scope
	EnhanceScopes []Scope
	// Activities names the kinds of play the module serves ("pilots",
	// "market", "industry", "corporation", "fitting"): the sign-up asks
	// players what they want to do and turns the answers into modules
	// from these declarations, with no list of its own to drift.
	Activities []string
	Nav        []NavSection
	Routes     func(r chi.Router, deps Deps)
	WorkerJobs []WorkerJob
	// Deliverers are the module's notification channels (see Deliverer).
	Deliverers []Deliverer
	// NotifySettings contributes to the notification settings page.
	NotifySettings *SettingsSection
	Suggest        []SuggestPool
	// Sitemap lists the module's public pages, so a build without the
	// module leaves them out of sitemap.xml.
	Sitemap []SitemapEntry
	// NotifyKinds are what the module adds to the notifications; the
	// producers stay core's, reading the shared snapshots, but nothing is
	// shown for a module not built in. (Home widgets declare the module
	// they need themselves: homeWidgetDef.Requires in core.)
	NotifyKinds []NotifyKindDecl
	// BriefingTopics are the briefing line families the module owns;
	// core's briefing builder reads them from this declaration.
	BriefingTopics []BriefingTopicDecl
	// FetchGates are asked before the fetch pipeline spends ESI.
	FetchGates []FetchGate
	// CycleJobs run inside the worker cycle at a named phase.
	CycleJobs []CycleJob
	// AdminSections and SyncSections add blocks to those two pages.
	AdminSections []PageSection
	SyncSections  []PageSection
	// LinkExtras are optional permissions the module offers at sign-up
	// only when its own settings call for them (the shared cache offers
	// the structures permission only on a server that has the cache on).
	// They are never a feature of their own.
	LinkExtras func(deps Deps) []Scope
	// Init runs once the application is built and its store is open; an
	// error stops the start (a module whose settings are wrong says so
	// before serving anything).
	Init func(deps Deps) error
	// Snapshots lists the snapshot kinds (or kind prefixes) the module
	// reads, so the worker and the sync page can tie a stored kind to the
	// module that shows it.
	Snapshots []string
	// SitemapRows adds pages read from the database (the top public
	// fits, for one); called when the sitemap is built.
	SitemapRows func(ctx context.Context, deps Deps) ([]SitemapRow, error)
	Pages       []Page
}

// HistoryPublishedAt is the latest moment at or before now by which
// ESI has published a new day of market history: HistoryPublishHourUTC
// and HistoryPublishMinute, every day.
func HistoryPublishedAt(now time.Time) time.Time {
	now = now.UTC()
	at := time.Date(now.Year(), now.Month(), now.Day(), HistoryPublishHourUTC, HistoryPublishMinute, 0, 0, time.UTC)
	if now.Before(at) {
		at = at.AddDate(0, 0, -1)
	}
	return at
}

// HistoryCurrent reports whether a history fetch made at attempted
// still holds every day ESI has published by now. The day changes
// once, at publish, so a pair is fetched at most once a day and
// never sits a day behind; a fixed age gate could miss the publish
// by up to a day.
func HistoryCurrent(attempted, now time.Time) bool {
	return !attempted.Before(HistoryPublishedAt(now))
}
