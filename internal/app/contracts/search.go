package contracts

// ---------------------------------------------------------------------------
// Public contract search and detail: pages over the stored
// public corpus core sweeps (schema 055) and appraises
// (schema 056). Everything here is a stored read -- no ESI, no
// pricing math at render: the appraisal columns the worker
// stamped are displayed as they stand, coverage and tier mix
// included, because a number without its basis is how price
// tools lie.
//
// The search is anonymous (the corpus is public data; the
// pages ride the anonymous gate like the other public market
// surfaces) and bounded: filters and sorts run in SQL with a
// limit, and each result page reads its contracts' lines in
// one follow-up query.
//
// Courier contents are private by design -- ESI refuses the
// items route for them -- so courier rows and pages show the
// route and the economics only, never an items placeholder.
// ---------------------------------------------------------------------------

import (
	"context"
	"errors"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/itemsheet"
	"fmt"
	json "github.com/goccy/go-json"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

// openWindowScope is the enhancement scope this module
// declares for View in game (see module.go).
const openWindowScope = "esi-ui.open_window.v1"

// searchPageSize is the results page: bounded, and the count
// line tells the reader how much more the filters hold.
const searchPageSize = 50

// searchPageCap bounds paging depth: filters narrow the corpus
// far sooner than anyone pages this deep.
const searchPageCap = 40

// searchFilters is the parsed filter form. Numeric bands use
// -1 for off -- except the two timestamps, where the generated
// query takes a plain time: zero means "no lower bound" and
// the far sentinel "no upper bound" (see searchParams).
type searchFilters struct {
	Types      []string
	RegionIDs  []int64
	TitleQ     string
	ItemQ      string
	ItemRegex  bool   // ItemQ is a PostgreSQL regular expression
	ItemTypeID int64  // 0 off, else contracts holding exactly this type (item pages deep-link it)
	ItemDir    string // offered | wanted | either
	IssuerQ    string
	ForCorp    int64 // -1 any, 0 pilots, 1 corporations
	PriceMin   float64
	PriceMax   float64
	BuyoutMax  float64
	PlaceQ     string
	PlaceEndQ  string
	RewardMin  float64
	RewardMax  float64
	CollatMax  float64
	VolumeMin  float64
	VolumeMax  float64
	DaysMax    int64
	// CourierActive: any courier-drawer filter is set, which
	// (as in the mockup's filter model) narrows the search to
	// courier contracts alone.
	CourierActive bool
	BPActive      bool
	BPMode        string // any | bpo | bpc
	MEMin         int64
	TEMin         int64
	RunsMin       int64
	IssuedHrs     int64 // -1 off
	ExpiringHrs   int64 // -1 off
	DealsOnly     bool
	// Exclusion filters: contracts at player structures
	// outside the stored public set, multi-item offers,
	// and a minimum start-system security (SecMin is the
	// floor on the rounded status, -1 off).
	ExcludeUndockable bool
	ExcludeMulti      bool
	SecMin            float64
	// Abyssal filters (schema 057): all off unless AbActive.
	AbActive   bool
	AbFamily   string
	AbSize     string
	AbScoreMin float64 // -1 off, else 0..1
	AbQuality  string  // "" | "75" | "90": the "one roll at least" preset, a score floor
	AbSourceQ  string
	AbEstMin   float64
	AbEstMax   float64
	AbAttrKey  string  // attribute id as text, "" off
	AbAttrMin  float64 // one named roll's percentile floor (URL-only)
	AbPosMin   float64 // -1 off, else 0..1: the primary roll's percentile floor
	// Roll slider bands: per-attribute percentile bounds
	// (0..1 fractions) from the drawer's rollmin_<id> /
	// rollmax_<id> inputs. A side is present only when its
	// map holds the attribute; buildSearchView prunes ids
	// no mutaplasmid can roll before either map is read.
	AbRollMin map[int64]float64
	AbRollMax map[int64]float64
	Sort      string
	Page      int
}

var searchSorts = []struct{ Key, Label string }{
	{"newest", "Newest first"},
	{"deal_asc", "Best deal % (discount vs our value)"},
	{"margin_desc", "Highest net spread (ISK)"},
	{"price_asc", "Price, low to high"},
	{"price_desc", "Price, high to low"},
	{"value_desc", "Cost to buy, high to low"},
	{"expiry_asc", "Ending soonest"},
	{"reward_desc", "Courier reward, high to low"},
	{"reward_m3_desc", "Courier reward per m3"},
	{"score_desc", "Abyssal score, high to low"},
}

// DealMaxRatio is the deal line: a contract asking at or under this
// share of what its items cost to buy now is priced under our
// numbers. The
// contract search queries hold the same line in SQL.
const DealMaxRatio = 0.85

// dealEvidenceNote returns the plain-English reason an under-85% contract
// shows as "Estimated deal" rather than "Deal".
func dealEvidenceNote(evidence string) string {
	switch evidence {
	case pricing.EvidenceAskOnly:
		return "Valued from contract asks"
	case pricing.EvidenceEstimate:
		return "Valued from estimates"
	default:
		return ""
	}
}

func validSort(key string) bool {
	for _, s := range searchSorts {
		if s.Key == key {
			return true
		}
	}
	return false
}

// parseISKAmount reads a typed ISK figure: plain digits,
// commas, and the k/m/b suffixes traders type ("1.5b",
// "250m"). ok is false for anything else; the filter treats
// unparseable input as unset rather than guessing.
func parseISKAmount(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if s == "" {
		return 0, false
	}
	mult := 1.0
	switch last := s[len(s)-1]; {
	case last == 'b' || last == 'B':
		mult, s = 1e9, s[:len(s)-1]
	case last == 'm' || last == 'M':
		mult, s = 1e6, s[:len(s)-1]
	case last == 'k' || last == 'K':
		mult, s = 1e3, s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v * mult, true
}

func iskBand(q url.Values, key string) float64 {
	if v, ok := parseISKAmount(q.Get(key)); ok {
		return v
	}
	return -1
}

func intOr(q url.Values, key string, off int64) int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(q.Get(key)), 10, 64); err == nil {
		return v
	}
	return off
}

func parseSearchFilters(q url.Values) searchFilters {
	f := searchFilters{
		ItemDir:  "either",
		ForCorp:  -1,
		PriceMin: -1, PriceMax: -1, BuyoutMax: -1,
		RewardMin: -1, RewardMax: -1, CollatMax: -1,
		VolumeMin: -1, VolumeMax: -1, DaysMax: -1,
		BPMode: "any", MEMin: -1, TEMin: -1, RunsMin: -1,
		IssuedHrs: -1, ExpiringHrs: -1,
		AbScoreMin: -1, AbEstMin: -1, AbEstMax: -1, AbPosMin: -1,
		SecMin: -1,
		Sort:   "newest", Page: 1,
	}
	for _, t := range q["type"] {
		switch t {
		case "item_exchange", "auction", "courier":
			f.Types = append(f.Types, t)
		}
	}
	for _, rs := range q["region"] {
		if id, err := strconv.ParseInt(rs, 10, 64); err == nil && id > 0 {
			f.RegionIDs = append(f.RegionIDs, id)
		}
	}
	f.TitleQ = strings.TrimSpace(q.Get("q_title"))
	f.ItemQ = strings.TrimSpace(q.Get("q_item"))
	f.ItemRegex = strings.TrimSpace(q.Get("item_regex")) == "1"
	if v := intOr(q, "item_type", 0); v > 0 {
		f.ItemTypeID = v
	}
	switch q.Get("item_dir") {
	case "offered", "wanted":
		f.ItemDir = q.Get("item_dir")
	}
	f.IssuerQ = strings.TrimSpace(q.Get("q_issuer"))
	switch q.Get("for_corp") {
	case "0":
		f.ForCorp = 0
	case "1":
		f.ForCorp = 1
	}
	f.PriceMin = iskBand(q, "price_min")
	f.PriceMax = iskBand(q, "price_max")
	f.BuyoutMax = iskBand(q, "buyout_max")
	f.PlaceQ = strings.TrimSpace(q.Get("place"))
	f.PlaceEndQ = strings.TrimSpace(q.Get("place_end"))
	f.RewardMin = iskBand(q, "reward_min")
	f.RewardMax = iskBand(q, "reward_max")
	f.CollatMax = iskBand(q, "collateral_max")
	if v, ok := parseISKAmount(q.Get("volume_min")); ok {
		f.VolumeMin = v
	}
	if v, ok := parseISKAmount(q.Get("volume_max")); ok {
		f.VolumeMax = v
	}
	f.DaysMax = intOr(q, "days_max", -1)
	f.CourierActive = f.PlaceEndQ != "" || f.RewardMin >= 0 || f.RewardMax >= 0 ||
		f.CollatMax >= 0 || f.VolumeMin >= 0 || f.VolumeMax >= 0 || f.DaysMax >= 0
	switch q.Get("bp") {
	case "bpo", "bpc":
		f.BPMode = q.Get("bp")
	}
	f.MEMin = intOr(q, "me_min", -1)
	f.TEMin = intOr(q, "te_min", -1)
	f.RunsMin = intOr(q, "runs_min", -1)
	f.BPActive = f.BPMode != "any" || f.MEMin >= 0 || f.TEMin >= 0 || f.RunsMin >= 0
	f.IssuedHrs = intOr(q, "issued_hrs", -1)
	f.ExpiringHrs = intOr(q, "expiring_hrs", -1)
	f.DealsOnly = q.Get("deals") == "1"
	f.ExcludeUndockable = q.Get("exclude_undockable") == "1"
	f.ExcludeMulti = q.Get("exclude_multi") == "1"
	// The security floor steps in tenths across [-1, 1];
	// anything unparseable or below -0.95 is simply off.
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("sec_min")), 64); err == nil {
		v = math.Round(v*10) / 10
		if v > 1 {
			v = 1
		}
		if v > -1 {
			f.SecMin = v
		}
	}
	// Abyssal filters: family slug, minimum roll score,
	// source module name, estimate band, and one attribute's
	// minimum percentile.
	f.AbFamily = strings.TrimSpace(q.Get("family"))
	if len(f.AbFamily) > 64 {
		f.AbFamily = f.AbFamily[:64]
	}
	if v := intOr(q, "score_min", -1); v >= 0 && v <= 100 {
		f.AbScoreMin = float64(v) / 100
	}
	// "One roll at least" is the mockup's quality preset; in
	// its filter model it tests the roll score itself (Solid
	// 75+, God Roll 90+), so it folds into the score floor.
	switch q.Get("quality") {
	case "75", "90":
		f.AbQuality = q.Get("quality")
		preset, _ := strconv.ParseFloat(f.AbQuality, 64)
		if preset/100 > f.AbScoreMin {
			f.AbScoreMin = preset / 100
		}
	}
	f.AbSize = strings.TrimSpace(q.Get("module_size"))
	f.AbSourceQ = strings.TrimSpace(q.Get("source_q"))
	if f.AbSourceQ != "" && f.AbSize == "" {
		if sz := detectModuleSize(f.AbSourceQ); sz != "" {
			f.AbSize = sz
		}
	}
	f.AbEstMin = iskBand(q, "est_min")
	f.AbEstMax = iskBand(q, "est_max")
	if v := intOr(q, "attr", -1); v >= 0 {
		f.AbAttrKey = strconv.FormatInt(v, 10)
		if p := intOr(q, "attr_min", -1); p >= 0 && p <= 100 {
			f.AbAttrMin = float64(p) / 100
		}
	}
	if v := intOr(q, "pos_min", -1); v >= 0 && v <= 100 {
		f.AbPosMin = float64(v) / 100
	}
	f.AbRollMin, f.AbRollMax = parseRollBands(q)
	f.AbActive = f.AbFamily != "" || f.AbSize != "" || f.AbScoreMin >= 0 || f.AbSourceQ != "" ||
		f.AbEstMin >= 0 || f.AbEstMax >= 0 || f.AbAttrKey != "" || f.AbPosMin >= 0 ||
		len(f.AbRollMin) > 0 || len(f.AbRollMax) > 0
	if s := q.Get("sort"); validSort(s) {
		f.Sort = s
	}
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		f.Page = p
	}
	if f.Page > searchPageCap {
		f.Page = searchPageCap
	}
	return f
}

// parseRollBands reads the roll sliders' bounds:
// rollmin_<attribute id> and rollmax_<attribute id>, each a
// percentile 0..100. Values clamp to the percentile range;
// an unparseable value or a malformed attribute id drops
// that one bound, never the search.
func parseRollBands(q url.Values) (mins, maxs map[int64]float64) {
	mins, maxs = map[int64]float64{}, map[int64]float64{}
	for k := range q {
		var dst map[int64]float64
		var suffix string
		switch {
		case strings.HasPrefix(k, "rollmin_"):
			dst, suffix = mins, strings.TrimPrefix(k, "rollmin_")
		case strings.HasPrefix(k, "rollmax_"):
			dst, suffix = maxs, strings.TrimPrefix(k, "rollmax_")
		default:
			continue
		}
		id, err := strconv.ParseInt(suffix, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		raw := strings.TrimSpace(q.Get(k))
		if raw == "" {
			continue
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		dst[id] = v / 100
	}
	return mins, maxs
}

// rollBandsJSON flattens the slider bounds into the search
// queries' single JSONB argument: attribute id (as text) to
// [min, max] percentiles, an unset side reading as the
// range end. No bands marshals as the empty object the SQL
// treats as off.
func (f searchFilters) rollBandsJSON() []byte {
	if len(f.AbRollMin) == 0 && len(f.AbRollMax) == 0 {
		return []byte("{}")
	}
	bands := map[int64][2]float64{}
	for id, mn := range f.AbRollMin {
		b := [2]float64{mn, 1}
		if mx, ok := f.AbRollMax[id]; ok {
			b[1] = mx
		}
		bands[id] = b
	}
	for id, mx := range f.AbRollMax {
		if _, ok := bands[id]; !ok {
			bands[id] = [2]float64{0, mx}
		}
	}
	for id, b := range bands {
		if b[0] > b[1] {
			bands[id] = [2]float64{b[1], b[0]}
		}
	}
	raw, err := json.Marshal(bands)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

// searchParams maps the parsed filters onto the sqlc pair
// (search + count share every filter argument).
func (f searchFilters) params(now time.Time) (sp db.SearchPublicContractsParams, cp db.CountPublicContractsSearchParams) {
	issuedAfter := time.Time{}
	if f.IssuedHrs >= 0 {
		issuedAfter = now.Add(-time.Duration(f.IssuedHrs) * time.Hour)
	}
	expiringBefore := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if f.ExpiringHrs >= 0 {
		expiringBefore = now.Add(time.Duration(f.ExpiringHrs) * time.Hour)
	}
	sp = db.SearchPublicContractsParams{
		Types: f.Types, RegionIds: f.RegionIDs, TitleQ: f.TitleQ,
		ItemQ: f.ItemQ, ItemRegex: f.ItemRegex, ItemType: f.ItemTypeID, ItemDir: f.ItemDir, IssuerQ: f.IssuerQ, ForCorp: f.ForCorp,
		PriceMin: f.PriceMin, PriceMax: f.PriceMax, BuyoutMax: f.BuyoutMax,
		PlaceQ: f.PlaceQ, PlaceEndQ: f.PlaceEndQ,
		RewardMin: f.RewardMin, RewardMax: f.RewardMax, CollateralMax: f.CollatMax,
		VolumeMin: f.VolumeMin, VolumeMax: f.VolumeMax, DaysMax: f.DaysMax,
		CourierActive: f.CourierActive,
		BpActive:      f.BPActive, BpMode: f.BPMode, MeMin: f.MEMin, TeMin: f.TEMin, RunsMin: f.RunsMin,
		IssuedAfter: issuedAfter, ExpiringBefore: expiringBefore, DealsOnly: f.DealsOnly,
		ExcludeUndockable: f.ExcludeUndockable, ExcludeMulti: f.ExcludeMulti, SecMin: f.SecMin,
		AbyssalActive: f.AbActive, AbFamily: f.AbFamily, AbScoreMin: f.AbScoreMin,
		AbSourceQ: f.effectiveSourceQ(), AbEstMin: f.AbEstMin, AbEstMax: f.AbEstMax,
		AbAttrKey: f.AbAttrKey, AbAttrMin: f.AbAttrMin, AbPosMin: f.AbPosMin,
		AbRollBands: f.rollBandsJSON(),
		Sort:        f.Sort, MaxRows: searchPageSize, RowOffset: int64((f.Page - 1) * searchPageSize),
	}
	if sp.Types == nil {
		sp.Types = []string{}
	}
	if sp.RegionIds == nil {
		sp.RegionIds = []int64{}
	}
	cp = db.CountPublicContractsSearchParams{
		Types: sp.Types, RegionIds: sp.RegionIds, TitleQ: sp.TitleQ,
		ItemQ: sp.ItemQ, ItemRegex: sp.ItemRegex, ItemType: sp.ItemType, ItemDir: sp.ItemDir, IssuerQ: sp.IssuerQ, ForCorp: sp.ForCorp,
		PriceMin: sp.PriceMin, PriceMax: sp.PriceMax, BuyoutMax: sp.BuyoutMax,
		PlaceQ: sp.PlaceQ, PlaceEndQ: sp.PlaceEndQ,
		RewardMin: sp.RewardMin, RewardMax: sp.RewardMax, CollateralMax: sp.CollateralMax,
		VolumeMin: sp.VolumeMin, VolumeMax: sp.VolumeMax, DaysMax: sp.DaysMax,
		CourierActive: sp.CourierActive,
		BpActive:      sp.BpActive, BpMode: sp.BpMode, MeMin: sp.MeMin, TeMin: sp.TeMin, RunsMin: sp.RunsMin,
		IssuedAfter: sp.IssuedAfter, ExpiringBefore: sp.ExpiringBefore, DealsOnly: sp.DealsOnly,
		ExcludeUndockable: sp.ExcludeUndockable, ExcludeMulti: sp.ExcludeMulti, SecMin: sp.SecMin,
		AbyssalActive: sp.AbyssalActive, AbFamily: sp.AbFamily, AbScoreMin: sp.AbScoreMin,
		AbSourceQ: sp.AbSourceQ, AbEstMin: sp.AbEstMin, AbEstMax: sp.AbEstMax,
		AbAttrKey: sp.AbAttrKey, AbAttrMin: sp.AbAttrMin, AbPosMin: sp.AbPosMin,
		AbRollBands: sp.AbRollBands,
	}
	return sp, cp
}

// invalidItemRegex reports PostgreSQL's invalid-regular-expression
// error (SQLSTATE 2201B), which Go's parser may not have caught because
// the two dialects differ.
func invalidItemRegex(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "2201B" {
		return pgErr.Message, true
	}
	return "", false
}

// effectiveSourceQ returns the search query string for the source module name.
// When an explicit original module or substring is given, it is used directly;
// when only a size is selected, standard keyword patterns are used.
func (f searchFilters) effectiveSourceQ() string {
	if f.AbSourceQ != "" {
		return f.AbSourceQ
	}
	if f.AbSize == "" {
		return ""
	}
	switch f.AbFamily {
	case "propulsion_module":
		switch f.AbSize {
		case "Small":
			return "1MN"
		case "Medium":
			return "10MN"
		case "Large":
			return "100MN"
		case "Capital":
			return "10000MN"
		}
	case "armor_plate":
		switch f.AbSize {
		case "Small":
			return "100mm"
		case "Medium":
			return "400mm"
		case "Large":
			return "1600mm"
		}
	default:
		return f.AbSize
	}
	return f.AbSize
}

// pageURL rebuilds the search URL for another page, filters
// intact.
func (f searchFilters) pageURL(q url.Values, page int) string {
	next := url.Values{}
	for k, vs := range q {
		if k == "page" {
			continue
		}
		for _, v := range vs {
			next.Add(k, v)
		}
	}
	if page > 1 {
		next.Set("page", strconv.Itoa(page))
	}
	if enc := next.Encode(); enc != "" {
		return "/contracts/search/?" + enc
	}
	return "/contracts/search/"
}

// --- display helpers -------------------------------------------------------

// tierLabel words a stored price tier for readers.
func tierLabel(tier string) string {
	return module.TierLabel(tier, "Forge")
}

// tierMixLabel words the stored tier mix stamp ("typical:4,
// fallback:1") for the appraisal summary.
func tierMixLabel(mix string) string {
	if mix == "" {
		return ""
	}
	var parts []string
	for seg := range strings.SplitSeq(mix, ",") {
		kv := strings.SplitN(seg, ":", 2)
		if len(kv) != 2 {
			continue
		}
		parts = append(parts, kv[1]+" × "+tierLabel(kv[0]))
	}
	return strings.Join(parts, ", ")
}

// countdownText words the time until a timestamp: "3d 2h",
// "5h 12m", "12m", or "expired".
func countdownText(until time.Time, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "expired"
	}
	days := int(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int(d / time.Hour)
	d -= time.Duration(hours) * time.Hour
	mins := int(d / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// formatShortISK writes a contract figure in the house compact form
// with its unit: "205.00M ISK", "940 ISK".
func formatShortISK(v float64) string {
	return humanize.ISKCompact(v) + " ISK"
}

// expiryText words the time until expiry for a result row:
// whole days while a day or more remains, then hours, then
// minutes -- "Expires in 13 days", "Expires in 5 hours",
// "Expired" once it has passed.
func expiryText(until time.Time, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "Expired"
	}
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("Expires in %s", humanize.Plural(int(d/(24*time.Hour)), "day"))
	case d >= time.Hour:
		return fmt.Sprintf("Expires in %s", humanize.Plural(int(d/time.Hour), "hour"))
	default:
		mins := max(int(d/time.Minute), 1)
		return fmt.Sprintf("Expires in %s", humanize.Plural(mins, "min"))
	}
}

// blueprintSuffix words a line's blueprint facts the way
// the results table appends them to the item name --
// "Original • ME 10 / TE 20", "Copy • 50 Runs • ME 10 /
// TE 20" -- "" for a plain item line.
func blueprintSuffix(it db.PubContractItem) string {
	if !it.MaterialEfficiency.Valid {
		return ""
	}
	kind := "Original"
	if it.IsBlueprintCopy {
		kind = "Copy"
	}
	s := kind + " • "
	if it.IsBlueprintCopy && it.Runs.Valid && it.Runs.Int64 > 0 {
		s += fmt.Sprintf("%d Runs • ", it.Runs.Int64)
	}
	return s + fmt.Sprintf("ME %d / TE %d", it.MaterialEfficiency.Int64, it.TimeEfficiency.Int64)
}

// BlueprintCategoryID is the SDE category blueprint types
// live in; reaction formulas are in it too.
const BlueprintCategoryID = 9

// SkinCategoryID is the SDE category permanent SKIN types
// live in.
const SkinCategoryID = 91

// ItemPlaceholderPath is the app-served picture that stands in
// for a type the image server has no picture of at all. The
// assets templates name it as their data-fallback-src, so a
// picture that fails for any other reason lands here too.
const ItemPlaceholderPath = "/static/img/item.svg"

// TypeCategoryIconURL is the picture URL of one type on the
// surfaces that know the type's SDE category but hold no
// contract line (asset rows, LP store requirements, and the
// like). The category decides what the image server actually
// serves: blueprint-category types serve /bp, SKIN-category
// types serve nothing at all (no /icon, /render, /bp or /bpc),
// so the app placeholder stands in, and every other type
// serves /icon. The app stores no skin-to-hull mapping, so a
// SKIN never borrows its hull's picture. Callers that lead
// with a ship /render keep doing so; this is the URL for
// everything that is not a ship render.
func TypeCategoryIconURL(typeID, categoryID int64, size int) string {
	switch categoryID {
	case BlueprintCategoryID:
		return fmt.Sprintf("https://images.evetech.net/types/%d/bp?size=%d", typeID, size)
	case SkinCategoryID:
		return ItemPlaceholderPath
	}
	return fmt.Sprintf("https://images.evetech.net/types/%d/icon?size=%d", typeID, size)
}

// renderCategories are the SDE categories whose types have a 3D
// model, and so a /render on the image server: ships, drones,
// deployables, starbases, structures and fighters. Every other
// type serves an icon only and answers 400 to /render.
var renderCategories = map[int64]bool{6: true, 18: true, 22: true, 23: true, 65: true, 87: true}

// TypeArtURLs is the large picture for a type whose SDE category
// is known: the render for a type that has a model, with its icon
// as the fallback the page swaps in should the render be missing;
// for everything else the category's own icon (TypeCategoryIconURL)
// and no fallback. A type of unknown category (0) asks for the icon.
func TypeArtURLs(typeID, categoryID int64, size int) (src, fallback string) {
	if renderCategories[categoryID] {
		return eveimg.TypeRender(typeID, size),
			fmt.Sprintf("https://images.evetech.net/types/%d/icon?size=%d", typeID, size)
	}
	return TypeCategoryIconURL(typeID, categoryID, size), ""
}

// blueprintNote words a line's blueprint facts, "" for a plain
// item line.
func blueprintNote(it db.PubContractItem) string {
	if !it.MaterialEfficiency.Valid {
		return ""
	}
	kind := "BPO"
	if it.IsBlueprintCopy {
		kind = "BPC"
	}
	note := fmt.Sprintf("%s · ME %d · TE %d", kind, it.MaterialEfficiency.Int64, it.TimeEfficiency.Int64)
	if it.Runs.Valid && it.Runs.Int64 > 0 {
		note += fmt.Sprintf(" · %d run", it.Runs.Int64)
		if it.Runs.Int64 != 1 {
			note += "s"
		}
	}
	return note
}

// --- search page -----------------------------------------------------------

// searchLine is one contents line on a result row: every
// line the contract carries, in stored order.
type searchLine struct {
	Name string
	Qty  string
	// BPSuffix is the blueprint facts appended to the name
	// ("Original • ME 10 / TE 20"), "" for a plain line.
	BPSuffix string
	// RollTag is an abyssal line's score tag appended to
	// the name ("Roll 94/100"), "" for a plain line.
	RollTag string
}

// searchRow is one result, display-ready.
type searchRow struct {
	ContractID int64
	RegionID   int64
	TypeLabel  string
	Title      string
	Courier    bool
	Offered    []searchLine
	Wanted     []searchLine
	// The contents cell shows at most five lines,
	// offered first, then wanted. ShownOffered and
	// ShownWanted are the visible head; the cell never
	// renders the remainder -- the "And N more items"
	// line under the head is a control that toggles
	// the row's drawer, where the full contents list.
	// ExtraCount is the number of lines past the cap.
	ShownOffered []searchLine
	ShownWanted  []searchLine
	ExtraCount   int
	// The contents pill: at most one per row -- the abyssal
	// pill when a mutated line carries a score, else the
	// first blueprint line's pill, else the courier pill.
	BPPillKind  string // "BPO" | "BPC", "" when no blueprint line
	BPPillSpecs string // "ME 10% / TE 20%"
	// Price block: exchanges show the ask, auctions the
	// standing bid (or starting price), couriers the reward.
	PriceLabel          string
	Price               string
	Buyout              string // auction buyout, short format, "" when none
	Value               string // what buying the offered items on the market costs now (cost to buy), the estimated value before that is stored; "" until appraised
	EstValue            string // the offered items' estimated value, beside the cost to buy
	ValueNote           string // "collateral" / "Not appraised yet"
	PricedText          string // "priced N of M lines", appraised rows
	IsDeal              bool
	IsEstimatedDeal     bool
	DealPct             int    // discount percent against our value, when IsDeal or IsEstimatedDeal
	DealEvidenceNote    string // plain-English reason when IsEstimatedDeal
	Spread              string // "+N" ISK the value beats the ask by, "-N" when it falls short, "" when none
	SpreadNeg           bool   // the spread is a shortfall, painted in the negative tone
	PricedLine          int64
	TotalLine           int64
	Location            module.PlaceRef
	LocationIsStructure bool
	LocationNotPublic   bool
	Abyssal             *rowAbyssal
	Reward              string
	Collateral          string
	VolumeText          string // courier pill: "58,500 m³"
	IskPerM3            string // courier pill: reward per m3, no separators
	IssuerName          string
	IssuerID            int64
	IssuerCorp          bool
	RegionName          string
	SecText             string
	SecTier             int
	SecKnown            bool
	ExpiresText         string
	IssuedAgo           string
	CopyText            string // the EVE Notepad contract link
}

type regionOption struct {
	ID       int64
	Name     string
	Selected bool
}

type familyOption struct {
	Slug     string
	Label    string
	Selected bool
}

type attrOption struct {
	Key      string // attribute id as text
	Name     string
	Selected bool
}

// rollSlider is one attribute's pair of percentile bounds
// in the abyssal drawer: the range/number slider pairs the
// template prints. The drawer carries a slider for every
// rollable attribute; Visible marks the ones the render
// shows (and the form submits): the family in scope's set,
// plus any attribute carrying a band outside that set, so
// an active band is never invisible. The rest render
// hidden and disabled, and contracts.js re-derives the
// same split in place when the family pick changes.
// Min/Max are whole percentiles; a side the search left
// unset renders empty.
// rollMetaMark is a tick mark on a roll slider indicating
// where a base module variant sits in the attribute's roll range.
type rollMetaMark struct {
	Label      string  `json:"label"`
	Percentile int     `json:"pct"`
	Value      float64 `json:"val"`
	Formatted  string  `json:"fmt"`
}

// rollAttrMeta carries the range span, unit, and meta marks
// for one attribute in a module family.
type rollAttrMeta struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Unit      string         `json:"unit"`
	MinVal    float64        `json:"min_val"`
	MaxVal    float64        `json:"max_val"`
	Worst     float64        `json:"worst"`
	Best      float64        `json:"best"`
	HighGood  bool           `json:"high_good"`
	RangeText string         `json:"range_text"`
	Marks     []rollMetaMark `json:"marks"`
}

type rollSlider struct {
	ID        int64
	Name      string
	Min       int
	Max       int
	MinSet    bool
	MaxSet    bool
	Visible   bool
	Unit      string
	MinVal    float64
	MaxVal    float64
	Worst     float64
	Best      float64
	HighGood  bool
	RangeText string
	Marks     []rollMetaMark
}

// rollFamilyGroup is one family's entry in the roll slider
// catalog the page carries as JSON (the #plan-data
// pattern): the attributes its mutaplasmids roll, heaviest
// scoring weight first, along with their value ranges, meta marks,
// and available module sizes and source modules.
type rollFamilyGroup struct {
	Family     string                    `json:"family"`
	Attrs      []int64                   `json:"attrs"`
	Meta       []rollAttrMeta            `json:"meta,omitempty"`
	Sizes      []string                  `json:"sizes,omitempty"`
	Modules    map[string][]string       `json:"modules,omitempty"`
	MetaBySize map[string][]rollAttrMeta `json:"meta_by_size,omitempty"`
}

// rowAbyssal is a result row's mutated-line summary for
// its contents pill: the stored roll score and the primary
// roll's position. The rolls themselves render inline in
// the expansion drawer and in full on the contract page.
type rowAbyssal struct {
	Score       int // roll score 0..100, valid when HasScore
	HasScore    bool
	Position    string // the primary roll's position ("Top 3%" / "Bottom 30%"), valid when HasPosition
	HasPosition bool
}

// filterChip is one active-filter pill over the results:
// its label, and the search URL with that one filter removed.
type filterChip struct {
	Label     string
	URL       string
	Highlight bool
}

type searchView struct {
	Filters      searchFilters
	ItemTypeName string // resolved name for the item_type filter's chip, "" when unset
	Raw          url.Values
	Echo         map[string]string // first raw value per form field
	TypeSet      map[string]bool   // checked contract types
	Regions      []regionOption
	Families     []familyOption
	Sizes        []string
	SourceMods   []string
	AttrOpts     []attrOption
	// RollSliders are the abyssal drawer's per-attribute
	// percentile bands, one per rollable attribute;
	// RollAttrNames names every rollable attribute for the
	// band chips. RollCatalogURL is where contracts.js reads
	// the per-family slider catalog (JSON, versioned).
	RollSliders    []rollSlider
	RollAttrNames  map[int64]string
	RollCatalogURL string
	Sorts          []struct{ Key, Label string }
	Rows           []searchRow
	RegexError     string // item regex failed to compile; no search ran
	Total          int64
	TotalText      string
	Page           int
	Pages          int
	PrevURL        string
	NextURL        string
	HasRows        bool
	// Redesign furniture: active-filter chips, per-drawer
	// active counts, the drawer the page opens with, and the
	// quick-hunt preset URLs.
	Chips []filterChip
	// Live marks the unfiltered first page, newest first: the one
	// listing the live feed (live.go) keeps current.
	Live         bool
	BPCount      int
	AbCount      int
	CourierCount int
	OpenDrawer   string // "", "blueprints", "abyssal", "couriers"
	// Sortable column headers: each header links at the
	// current search (page reset) under its own next sort
	// key, and carries the chevron its state shows -- the
	// idle double arrow, or the live direction.
	PriceSortURL string
	PriceChev    string // "↕" idle, "↓" price_desc, "↑" price_asc
	PriceSorted  bool
	ValueSortURL string
	ValueChev    string // "↕" idle, "↓" while either value sort is live
	ValueSorted  bool
	// SecMinText is the security floor as the slider
	// prints it, one decimal ("-1.0" reads as off).
	SecMinText    string
	HuntJita      string
	HuntAbyssal   string
	HuntBlueprint string
	HuntCourier   string
}

func (app *mod) handleContractSearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Every render of this page runs the search (the default
	// listing included), so every render ticks the Admin
	// analytics Activity counter.
	app.deps.NoteActivity(module.ActivityContractSearch)
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.ContractSearch = app.buildSearchView(ctx, r.URL.Query())
	data.SubTabNote = app.sweepNote(ctx)
	app.deps.Render(ctx, w, http.StatusOK, "contract_search.html", data)
}

// sweepNote words the subtab row's corpus telemetry: the
// freshest contract sweep stamp and the stored live
// corpus size -- "ESI Sweep: 12 minutes ago • 48,912
// Public Contracts Indexed". Stored reads only; a failed
// read, an unswept corpus or an empty one shows nothing
// rather than a guess.
func (app *mod) sweepNote(ctx context.Context) string {
	stats, err := app.queries.GetPublicContractCorpusStats(ctx)
	if err != nil || stats.LastSweepAt.IsZero() || stats.OpenContracts == 0 {
		return ""
	}
	return fmt.Sprintf("ESI Sweep: %s • %s Public Contracts Indexed",
		app.deps.AgeText(stats.LastSweepAt), esi.FormatInt(stats.OpenContracts))
}

func (app *mod) buildSearchView(ctx context.Context, q url.Values) *searchView {
	f := parseSearchFilters(q)
	now := time.Now().UTC()
	view := &searchView{Filters: f, Raw: q, Sorts: searchSorts, Page: f.Page,
		Echo: map[string]string{}, TypeSet: map[string]bool{}, Live: unfilteredSearch(q)}
	for k, vs := range q {
		if len(vs) > 0 {
			view.Echo[k] = vs[0]
		}
	}
	for _, t := range f.Types {
		view.TypeSet[t] = true
	}
	if f.ItemRegex && f.ItemQ != "" {
		// Fail fast on a pattern Go cannot parse; PostgreSQL's ARE is
		// checked again below if it rejects a dialect Go accepted.
		if _, err := regexp.Compile(f.ItemQ); err != nil {
			view.RegexError = err.Error()
		}
	}
	if f.ItemTypeID > 0 {
		// The filter names an SDE type: the SDE row is the
		// name of record; the shared name cache is the
		// fallback for a type the local SDE lacks.
		if t, err := app.queries.GetSDEType(ctx, f.ItemTypeID); err == nil && t.Name != "" {
			view.ItemTypeName = t.Name
		} else {
			view.ItemTypeName = app.deps.TypeNameOrID(ctx, f.ItemTypeID)
		}
	}

	regionRows, err := app.queries.ListPublicContractRegions(ctx)
	if err != nil {
		logging.Errorf("contract search: regions: %v", err)
	}
	selected := map[int64]bool{}
	for _, id := range f.RegionIDs {
		selected[id] = true
	}
	regionNames := map[int64]string{}
	for _, rr := range regionRows {
		name := rr.RegionName
		if name == "" {
			name = fmt.Sprintf("Region #%d", rr.RegionID)
		}
		regionNames[rr.RegionID] = name
		view.Regions = append(view.Regions, regionOption{ID: rr.RegionID, Name: name, Selected: selected[rr.RegionID]})
	}

	// Abyssal filter options: the families the corpus holds,
	// and the attributes any family scores.
	if fams, err := app.queries.ListAbyssalFamilies(ctx); err == nil {
		for _, fam := range fams {
			view.Families = append(view.Families, familyOption{
				Slug: fam, Label: abyssalFamilyLabel(fam), Selected: fam == f.AbFamily,
			})
		}
	}
	if attrIDs, err := app.queries.ListAbyssalWeightAttributeIDs(ctx); err == nil && len(attrIDs) > 0 {
		names := map[int64]string{}
		if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, attrIDs); err == nil {
			for _, row := range rows {
				names[row.AttributeID] = row.Name
			}
		}
		for _, id := range attrIDs {
			name := names[id]
			if name == "" {
				name = fmt.Sprintf("Attribute #%d", id)
			}
			key := strconv.FormatInt(id, 10)
			view.AttrOpts = append(view.AttrOpts, attrOption{Key: key, Name: name, Selected: key == f.AbAttrKey})
		}
	}

	// Roll sliders: the attributes on offer are the ones
	// some mutaplasmid can actually move (schema 055
	// ranges). Bands naming anything else are pruned here,
	// before the chips and the search read the maps (the
	// view's Filters share them), so a hand-typed id can
	// neither filter nor render.
	if rollIDs, err := app.queries.ListAbyssalRollAttributeIDs(ctx); err == nil {
		rollable := make(map[int64]bool, len(rollIDs))
		for _, id := range rollIDs {
			rollable[id] = true
		}
		for id := range f.AbRollMin {
			if !rollable[id] {
				delete(f.AbRollMin, id)
			}
		}
		for id := range f.AbRollMax {
			if !rollable[id] {
				delete(f.AbRollMax, id)
			}
		}
		names := map[int64]string{}
		if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, rollIDs); err == nil {
			for _, row := range rows {
				names[row.AttributeID] = attrDisplayName(row.AttributeID, row.Name)
			}
		}
		view.RollAttrNames = names
		// Fetch meta variants and attribute bounds for each family, overall and per size.
		familyMeta := map[string]map[int64]*rollAttrMeta{}
		familyMetaBySize := map[string]map[string]map[int64]*rollAttrMeta{}
		familySizes := map[string][]string{}
		familyModules := map[string]map[string][]string{}

		if rows, err := app.familyMetaVariants(ctx); err == nil {
			type varEntry struct {
				name string
				val  float64
				size string
			}
			type attrAccum struct {
				unitID   int64
				highGood bool
				minMult  float64
				maxMult  float64
				sdeName  string
				variants []varEntry
			}
			accum := map[string]map[int64]*attrAccum{}
			accumBySize := map[string]map[string]map[int64]*attrAccum{}
			familySizesSet := map[string]map[string]bool{}
			familyModulesSet := map[string]map[string]map[string]bool{}

			for _, r := range rows {
				fMap := accum[r.Family]
				if fMap == nil {
					fMap = map[int64]*attrAccum{}
					accum[r.Family] = fMap
				}
				a := fMap[r.AttributeID]
				if a == nil {
					a = &attrAccum{
						unitID:   r.UnitID,
						highGood: r.HighIsGood != 0,
						minMult:  r.MinMult,
						maxMult:  r.MaxMult,
						sdeName:  r.AttrSdeName,
					}
					fMap[r.AttributeID] = a
				}
				if r.MinMult < a.minMult {
					a.minMult = r.MinMult
				}
				if r.MaxMult > a.maxMult {
					a.maxMult = r.MaxMult
				}
				sz := detectModuleSize(r.SourceName)
				a.variants = append(a.variants, varEntry{name: r.SourceName, val: r.BaseValue, size: sz})

				if sz != "" {
					if familySizesSet[r.Family] == nil {
						familySizesSet[r.Family] = map[string]bool{}
					}
					familySizesSet[r.Family][sz] = true

					if accumBySize[r.Family] == nil {
						accumBySize[r.Family] = map[string]map[int64]*attrAccum{}
					}
					if accumBySize[r.Family][sz] == nil {
						accumBySize[r.Family][sz] = map[int64]*attrAccum{}
					}
					sAttr := accumBySize[r.Family][sz][r.AttributeID]
					if sAttr == nil {
						sAttr = &attrAccum{
							unitID:   r.UnitID,
							highGood: r.HighIsGood != 0,
							minMult:  r.MinMult,
							maxMult:  r.MaxMult,
							sdeName:  r.AttrSdeName,
						}
						accumBySize[r.Family][sz][r.AttributeID] = sAttr
					}
					if r.MinMult < sAttr.minMult {
						sAttr.minMult = r.MinMult
					}
					if r.MaxMult > sAttr.maxMult {
						sAttr.maxMult = r.MaxMult
					}
					sAttr.variants = append(sAttr.variants, varEntry{name: r.SourceName, val: r.BaseValue, size: sz})
				}

				if familyModulesSet[r.Family] == nil {
					familyModulesSet[r.Family] = map[string]map[string]bool{}
				}
				if familyModulesSet[r.Family][sz] == nil {
					familyModulesSet[r.Family][sz] = map[string]bool{}
				}
				familyModulesSet[r.Family][sz][r.SourceName] = true
			}

			buildMetaFromAccum := func(attrID int64, a *attrAccum) *rollAttrMeta {
				if a == nil || len(a.variants) == 0 {
					return nil
				}
				unit := attrUnitSymbol(attrID, a.unitID, a.sdeName)
				attrName := names[attrID]
				if attrName == "" {
					attrName = attrDisplayName(attrID, a.sdeName)
				}

				minBase := a.variants[0].val
				maxBase := a.variants[0].val
				for _, v := range a.variants {
					if v.val < minBase {
						minBase = v.val
					}
					if v.val > maxBase {
						maxBase = v.val
					}
				}

				var worst, best float64
				if a.highGood {
					worst = minBase * a.minMult
					best = maxBase * a.maxMult
				} else {
					worst = maxBase * a.maxMult
					best = minBase * a.minMult
				}

				minVal := math.Min(worst, best)
				maxVal := math.Max(worst, best)
				rangeText := fmt.Sprintf("%s – %s", formatRollVal(minVal, unit), formatRollVal(maxVal, unit))

				markMap := map[int]*rollMetaMark{}
				var markPcts []int
				span := best - worst
				for _, v := range a.variants {
					var pct int
					if span != 0 {
						pct = min(max(int(math.Round((v.val-worst)/span*100)), 0), 100)
					} else {
						pct = 50
					}
					lbl := variantShortLabel(v.name)
					if existing, ok := markMap[pct]; ok {
						if !strings.Contains(existing.Label, lbl) {
							existing.Label += " / " + lbl
						}
					} else {
						markPcts = append(markPcts, pct)
						markMap[pct] = &rollMetaMark{
							Label:      lbl,
							Percentile: pct,
							Value:      v.val,
							Formatted:  formatRollVal(v.val, unit),
						}
					}
				}
				sort.Ints(markPcts)
				var marks []rollMetaMark
				for _, pct := range markPcts {
					marks = append(marks, *markMap[pct])
				}

				return &rollAttrMeta{
					ID:        attrID,
					Name:      attrName,
					Unit:      unit,
					MinVal:    minVal,
					MaxVal:    maxVal,
					Worst:     worst,
					Best:      best,
					HighGood:  a.highGood,
					RangeText: rangeText,
					Marks:     marks,
				}
			}

			sizeOrder := map[string]int{
				"Small": 1, "Medium": 2, "Large": 3, "X-Large": 4, "Capital": 5,
			}

			for fam, aMap := range accum {
				familyMeta[fam] = map[int64]*rollAttrMeta{}
				for attrID, a := range aMap {
					if meta := buildMetaFromAccum(attrID, a); meta != nil {
						familyMeta[fam][attrID] = meta
					}
				}

				if sMap, ok := accumBySize[fam]; ok {
					familyMetaBySize[fam] = map[string]map[int64]*rollAttrMeta{}
					for sz, szAttrMap := range sMap {
						familyMetaBySize[fam][sz] = map[int64]*rollAttrMeta{}
						for attrID, a := range szAttrMap {
							if meta := buildMetaFromAccum(attrID, a); meta != nil {
								familyMetaBySize[fam][sz][attrID] = meta
							}
						}
					}
				}

				if szSet, ok := familySizesSet[fam]; ok && len(szSet) > 0 {
					var sizes []string
					for sz := range szSet {
						sizes = append(sizes, sz)
					}
					sort.Slice(sizes, func(i, j int) bool {
						ri, rj := sizeOrder[sizes[i]], sizeOrder[sizes[j]]
						if ri != rj {
							return ri < rj
						}
						return sizes[i] < sizes[j]
					})
					familySizes[fam] = sizes
				}

				if modMap, ok := familyModulesSet[fam]; ok {
					familyModules[fam] = map[string][]string{}
					for sz, namesMap := range modMap {
						var list []string
						for name := range namesMap {
							list = append(list, name)
						}
						sort.Strings(list)
						familyModules[fam][sz] = list
					}
				}
			}
		}

		sliderFor := func(id int64) rollSlider {
			name := names[id]
			if name == "" {
				name = fmt.Sprintf("Attribute #%d", id)
			}
			s := rollSlider{ID: id, Name: name}
			if v, ok := f.AbRollMin[id]; ok {
				s.Min, s.MinSet = int(math.Round(v*100)), true
			}
			if v, ok := f.AbRollMax[id]; ok {
				s.Max, s.MaxSet = int(math.Round(v*100)), true
			}
			var meta *rollAttrMeta
			if f.AbSize != "" && familyMetaBySize[f.AbFamily] != nil && familyMetaBySize[f.AbFamily][f.AbSize] != nil {
				meta = familyMetaBySize[f.AbFamily][f.AbSize][id]
			}
			if meta == nil && familyMeta[f.AbFamily] != nil {
				meta = familyMeta[f.AbFamily][id]
			}
			if meta != nil {
				s.Unit = meta.Unit
				s.MinVal = meta.MinVal
				s.MaxVal = meta.MaxVal
				s.Worst = meta.Worst
				s.Best = meta.Best
				s.HighGood = meta.HighGood
				s.RangeText = meta.RangeText
				s.Marks = meta.Marks
			}
			return s
		}

		// The slider catalog: every family's rollable
		// attributes, heaviest weight first, from one
		// grouped pass over the same rows the per-family
		// query reads. The page carries it as JSON so
		// picking a family can swap the visible sliders
		// without a submit.
		byFamily := map[string][]int64{}
		if rows, err := app.queries.ListAbyssalFamilyRollAttributesAll(ctx); err == nil {
			for _, row := range rows {
				byFamily[row.Family] = append(byFamily[row.Family], row.AttributeID)
			}
		}
		famSlugs := make([]string, 0, len(byFamily))
		for slug := range byFamily {
			famSlugs = append(famSlugs, slug)
		}
		sort.Strings(famSlugs)
		catalog := make([]rollFamilyGroup, 0, len(famSlugs))
		for _, slug := range famSlugs {
			var metas []rollAttrMeta
			if fm, ok := familyMeta[slug]; ok {
				for _, attrID := range byFamily[slug] {
					if m, okM := fm[attrID]; okM {
						metas = append(metas, *m)
					}
				}
			}
			metaBySize := map[string][]rollAttrMeta{}
			if fmb, ok := familyMetaBySize[slug]; ok {
				for sz, szMetaMap := range fmb {
					var szMetas []rollAttrMeta
					for _, attrID := range byFamily[slug] {
						if m, okM := szMetaMap[attrID]; okM {
							szMetas = append(szMetas, *m)
						}
					}
					metaBySize[sz] = szMetas
				}
			}
			catalog = append(catalog, rollFamilyGroup{
				Family:     slug,
				Attrs:      byFamily[slug],
				Meta:       metas,
				Sizes:      familySizes[slug],
				Modules:    familyModules[slug],
				MetaBySize: metaBySize,
			})
		}
		view.Sizes = familySizes[f.AbFamily]
		if f.AbFamily != "" {
			if f.AbSize != "" && familyModules[f.AbFamily] != nil {
				view.SourceMods = familyModules[f.AbFamily][f.AbSize]
			} else if familyModules[f.AbFamily] != nil {
				var allMods []string
				for _, list := range familyModules[f.AbFamily] {
					allMods = append(allMods, list...)
				}
				sort.Strings(allMods)
				view.SourceMods = allMods
			}
		}
		if payload, err := json.Marshal(catalog); err == nil {
			view.RollCatalogURL = "/contracts/search/rolls.json?v=" + app.storeRollCatalog(payload)
		}

		// The family in scope's own rollable attributes,
		// heaviest weight first. The grouped pass normally
		// answers this; if it failed, the per-family read
		// still can.
		famAttrs := byFamily[f.AbFamily]
		if f.AbFamily != "" && famAttrs == nil {
			if rows, err := app.queries.ListAbyssalFamilyRollAttributes(ctx, f.AbFamily); err == nil {
				for _, row := range rows {
					famAttrs = append(famAttrs, row.AttributeID)
				}
			}
		}

		// The visible split the render ships: the family in
		// scope leads, then any banded attribute outside
		// that set, so an active band is never invisible.
		// Every remaining rollable attribute renders after
		// them, hidden and disabled, for contracts.js to
		// swap in when the family pick changes.
		visible := map[int64]bool{}
		ordered := []int64{}
		add := func(id int64) {
			if !visible[id] {
				visible[id] = true
				ordered = append(ordered, id)
			}
		}
		for _, id := range famAttrs {
			add(id)
		}
		extraSeen := map[int64]bool{}
		extra := []int64{}
		for _, banded := range []map[int64]float64{f.AbRollMin, f.AbRollMax} {
			for id := range banded {
				if !visible[id] && !extraSeen[id] {
					extraSeen[id] = true
					extra = append(extra, id)
				}
			}
		}
		slices.Sort(extra)
		for _, id := range extra {
			add(id)
		}
		for _, id := range ordered {
			s := sliderFor(id)
			s.Visible = true
			view.RollSliders = append(view.RollSliders, s)
		}
		for _, id := range rollIDs {
			if !visible[id] {
				view.RollSliders = append(view.RollSliders, sliderFor(id))
			}
		}
	}

	app.buildSearchFurniture(view, f, q, regionNames)

	// Sortable headers: the price header alternates
	// direction on the effective price (the ask, or the
	// reward for a courier -- the same figure the price
	// sorts already order by); the value header alternates
	// the metric, net ISK spread then discount percent.
	// Both ride the one sort parameter, so the URL stays
	// the only state.
	sortURL := func(key string) string {
		next := url.Values{}
		for k, vs := range q {
			if k == "page" || k == "sort" {
				continue
			}
			for _, v := range vs {
				next.Add(k, v)
			}
		}
		next.Set("sort", key)
		return "/contracts/search/?" + next.Encode()
	}
	priceNext := "price_desc"
	view.PriceChev = "↕"
	switch f.Sort {
	case "price_desc":
		priceNext, view.PriceChev, view.PriceSorted = "price_asc", "↓", true
	case "price_asc":
		view.PriceChev, view.PriceSorted = "↑", true
	}
	view.PriceSortURL = sortURL(priceNext)
	valueNext := "margin_desc"
	view.ValueChev = "↕"
	switch f.Sort {
	case "margin_desc":
		valueNext, view.ValueChev, view.ValueSorted = "deal_asc", "↓", true
	case "deal_asc":
		view.ValueChev, view.ValueSorted = "↓", true
	}
	view.ValueSortURL = sortURL(valueNext)
	view.SecMinText = fmt.Sprintf("%.1f", f.SecMin)

	if view.RegexError != "" {
		return view
	}
	sp, cp := f.params(now)
	total, err := app.queries.CountPublicContractsSearch(ctx, cp)
	if err != nil {
		if msg, ok := invalidItemRegex(err); ok {
			view.RegexError = msg
			return view
		}
		logging.Errorf("contract search: count: %v", err)
		return view
	}
	view.Total = total
	view.TotalText = esi.FormatInt(total)
	view.Pages = max(int((total+searchPageSize-1)/searchPageSize), 1)
	if f.Page > 1 {
		view.PrevURL = f.pageURL(q, f.Page-1)
	}
	if f.Page < view.Pages && f.Page < searchPageCap {
		view.NextURL = f.pageURL(q, f.Page+1)
	}

	rows, err := app.queries.SearchPublicContracts(ctx, sp)
	if err != nil {
		if msg, ok := invalidItemRegex(err); ok {
			view.RegexError = msg
			return view
		}
		logging.Errorf("contract search: rows: %v", err)
		return view
	}
	if len(rows) == 0 {
		return view
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ContractID)
	}
	items, err := app.queries.ListPublicContractItemsForContracts(ctx, ids)
	if err != nil {
		logging.Errorf("contract search: items: %v", err)
		items = nil
	}
	byContract := map[int64][]db.PubContractItem{}
	typeIDs := map[int64]bool{}
	for _, it := range items {
		byContract[it.ContractID] = append(byContract[it.ContractID], it)
		typeIDs[it.TypeID] = true
	}
	names := map[int64]string{}
	for id := range typeIDs {
		names[id] = app.deps.TypeNameOrID(ctx, id)
	}
	abData := app.pageAbyssalData(ctx, items)
	structIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		structIDs = append(structIDs, row.StartLocationID)
		if row.Type == "courier" {
			structIDs = append(structIDs, row.EndLocationID)
		}
	}
	pubStructs, pubKnown := app.publicStructureSet(ctx, structIDs...)
	memo := map[int64]module.PlaceRef{}
	for _, row := range rows {
		sr := app.searchRow(ctx, memo, row, byContract[row.ContractID], names, regionNames, abData, now)
		sr.LocationIsStructure, sr.LocationNotPublic = structureNotice(row.StartLocationID, row.EndLocationID, row.Type == "courier", pubStructs, pubKnown)
		view.Rows = append(view.Rows, sr)
	}
	view.HasRows = len(view.Rows) > 0
	return view
}

// dropParamURL rebuilds the search URL without the given
// parameters (drops: key -> value to remove, "" removes every
// value of the key), back on page 1.
func dropParamURL(q url.Values, drops map[string]string) string {
	next := url.Values{}
	for k, vs := range q {
		if k == "page" {
			continue
		}
		for _, v := range vs {
			if dv, ok := drops[k]; ok && (dv == "" || dv == v) {
				continue
			}
			next.Add(k, v)
		}
	}
	if enc := next.Encode(); enc != "" {
		return "/contracts/search/?" + enc
	}
	return "/contracts/search/"
}

// buildSearchFurniture fills the redesign's view furniture:
// active-filter chips, the per-drawer active counts, which
// drawer (if any) opens with the page, and the quick-hunt
// preset URLs. Every chip and hunt is a plain GET URL, so
// each one applies its filters server-side exactly like a
// form submit.
func (app *mod) buildSearchFurniture(view *searchView, f searchFilters, q url.Values, regionNames map[int64]string) {
	add := func(label string, highlight bool, drops map[string]string) {
		view.Chips = append(view.Chips, filterChip{Label: label, URL: dropParamURL(q, drops), Highlight: highlight})
	}
	if f.DealsOnly {
		add("Deals ≤ 85%", true, map[string]string{"deals": ""})
	}
	for _, id := range f.RegionIDs {
		name := regionNames[id]
		if name == "" {
			name = fmt.Sprintf("Region #%d", id)
		}
		add("Region: "+name, false, map[string]string{"region": strconv.FormatInt(id, 10)})
	}
	typeLabels := map[string]string{"item_exchange": "Item exchange", "auction": "Auction", "courier": "Courier"}
	for _, t := range f.Types {
		add("Type: "+typeLabels[t], false, map[string]string{"type": t})
	}
	if f.ItemQ != "" {
		label := fmt.Sprintf("Item: %q", f.ItemQ)
		if f.ItemRegex {
			label = fmt.Sprintf("Item regex: %q", f.ItemQ)
		}
		add(label, false, map[string]string{"q_item": "", "item_regex": ""})
	}
	if f.ItemTypeID > 0 {
		name := view.ItemTypeName
		if name == "" {
			name = fmt.Sprintf("Type #%d", f.ItemTypeID)
		}
		add("Item: "+name, false, map[string]string{"item_type": ""})
	}
	if f.ItemDir != "either" {
		label := "Side: Offered"
		if f.ItemDir == "wanted" {
			label = "Side: Wanted"
		}
		add(label, false, map[string]string{"item_dir": ""})
	}
	if f.TitleQ != "" {
		add(fmt.Sprintf("Title: %q", f.TitleQ), false, map[string]string{"q_title": ""})
	}
	if f.IssuerQ != "" {
		add(fmt.Sprintf("Issuer: %q", f.IssuerQ), false, map[string]string{"q_issuer": ""})
	}
	if f.ForCorp == 0 {
		add("Issued by: Pilots", false, map[string]string{"for_corp": ""})
	} else if f.ForCorp == 1 {
		add("Issued by: Corporations", false, map[string]string{"for_corp": ""})
	}
	if f.PlaceQ != "" {
		add(fmt.Sprintf("Location: %q", f.PlaceQ), false, map[string]string{"place": ""})
	}
	if f.PriceMin >= 0 {
		add("Price ≥ "+view.Echo["price_min"], false, map[string]string{"price_min": ""})
	}
	if f.PriceMax >= 0 {
		add("Price ≤ "+view.Echo["price_max"], false, map[string]string{"price_max": ""})
	}
	if f.BuyoutMax >= 0 {
		add("Buyout ≤ "+view.Echo["buyout_max"], false, map[string]string{"buyout_max": ""})
	}
	if f.IssuedHrs >= 0 {
		add(fmt.Sprintf("Issued within %dh", f.IssuedHrs), false, map[string]string{"issued_hrs": ""})
	}
	if f.ExpiringHrs >= 0 {
		add(fmt.Sprintf("Expiring within %dh", f.ExpiringHrs), false, map[string]string{"expiring_hrs": ""})
	}
	if f.ExcludeUndockable {
		add("Exclude: un-dockable citadels", false, map[string]string{"exclude_undockable": ""})
	}
	if f.ExcludeMulti {
		add("Exclude: multi-item contracts", false, map[string]string{"exclude_multi": ""})
	}
	if f.SecMin > -1 {
		add(fmt.Sprintf("Sec ≥ %.1f", f.SecMin), false, map[string]string{"sec_min": ""})
	}
	// Blueprint drawer.
	if f.BPMode == "bpo" {
		add("Blueprints: Originals", false, map[string]string{"bp": ""})
		view.BPCount++
	} else if f.BPMode == "bpc" {
		add("Blueprints: Copies", false, map[string]string{"bp": ""})
		view.BPCount++
	}
	if f.MEMin >= 0 {
		add(fmt.Sprintf("Min ME: %d", f.MEMin), false, map[string]string{"me_min": ""})
		view.BPCount++
	}
	if f.TEMin >= 0 {
		add(fmt.Sprintf("Min TE: %d", f.TEMin), false, map[string]string{"te_min": ""})
		view.BPCount++
	}
	if f.RunsMin >= 0 {
		add(fmt.Sprintf("Min runs: %d", f.RunsMin), false, map[string]string{"runs_min": ""})
		view.BPCount++
	}
	// Abyssal drawer.
	if f.AbFamily != "" {
		add("Family: "+abyssalFamilyLabel(f.AbFamily), false, map[string]string{"family": "", "module_size": "", "source_q": ""})
		view.AbCount++
	}
	if f.AbSize != "" {
		add("Size: "+f.AbSize, false, map[string]string{"module_size": "", "source_q": ""})
		view.AbCount++
	}
	if f.AbSourceQ != "" {
		add(fmt.Sprintf("Source: %q", f.AbSourceQ), false, map[string]string{"source_q": ""})
		view.AbCount++
	}
	if raw := view.Echo["score_min"]; raw != "" {
		add("Roll score ≥ "+raw, false, map[string]string{"score_min": ""})
		view.AbCount++
	}
	if f.AbQuality == "75" {
		add("One roll at least: Solid (75+)", false, map[string]string{"quality": ""})
		view.AbCount++
	} else if f.AbQuality == "90" {
		add("One roll at least: God Roll (90+)", false, map[string]string{"quality": ""})
		view.AbCount++
	}
	if f.AbEstMin >= 0 {
		add("Estimate ≥ "+view.Echo["est_min"], false, map[string]string{"est_min": ""})
		view.AbCount++
	}
	if f.AbEstMax >= 0 {
		add("Estimate ≤ "+view.Echo["est_max"], false, map[string]string{"est_max": ""})
		view.AbCount++
	}
	if raw := view.Echo["pos_min"]; raw != "" {
		add("Roll position ≥ "+raw+"%", false, map[string]string{"pos_min": ""})
		view.AbCount++
	}
	if f.AbAttrKey != "" {
		name := f.AbAttrKey
		for _, ao := range view.AttrOpts {
			if ao.Key == f.AbAttrKey {
				name = ao.Name
			}
		}
		add(fmt.Sprintf("Roll: %s ≥ %s%%", name, view.Echo["attr_min"]), false, map[string]string{"attr": "", "attr_min": ""})
		view.AbCount++
	}
	// Roll slider bands: one chip per banded attribute,
	// naming the bounds the search actually carries.
	{
		ids := []int64{}
		seen := map[int64]bool{}
		for id := range f.AbRollMin {
			seen[id] = true
			ids = append(ids, id)
		}
		for id := range f.AbRollMax {
			if !seen[id] {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range ids {
			name := view.RollAttrNames[id]
			if name == "" {
				name = fmt.Sprintf("Attribute #%d", id)
			}
			mn, hasMin := f.AbRollMin[id]
			mx, hasMax := f.AbRollMax[id]
			var label string
			switch {
			case hasMin && hasMax:
				label = fmt.Sprintf("Roll: %s %d–%d%%", name, int(math.Round(mn*100)), int(math.Round(mx*100)))
			case hasMin:
				label = fmt.Sprintf("Roll: %s ≥ %d%%", name, int(math.Round(mn*100)))
			default:
				label = fmt.Sprintf("Roll: %s ≤ %d%%", name, int(math.Round(mx*100)))
			}
			key := strconv.FormatInt(id, 10)
			add(label, false, map[string]string{"rollmin_" + key: "", "rollmax_" + key: ""})
			view.AbCount++
		}
	}
	// Courier drawer.
	if f.PlaceEndQ != "" {
		add(fmt.Sprintf("Deliver to: %q", f.PlaceEndQ), false, map[string]string{"place_end": ""})
		view.CourierCount++
	}
	if f.RewardMin >= 0 {
		add("Reward ≥ "+view.Echo["reward_min"], false, map[string]string{"reward_min": ""})
		view.CourierCount++
	}
	if f.RewardMax >= 0 {
		add("Reward ≤ "+view.Echo["reward_max"], false, map[string]string{"reward_max": ""})
		view.CourierCount++
	}
	if f.CollatMax >= 0 {
		add("Collateral ≤ "+view.Echo["collateral_max"], false, map[string]string{"collateral_max": ""})
		view.CourierCount++
	}
	if f.VolumeMin >= 0 {
		add("Volume ≥ "+view.Echo["volume_min"]+" m³", false, map[string]string{"volume_min": ""})
		view.CourierCount++
	}
	if f.VolumeMax >= 0 {
		add("Volume ≤ "+view.Echo["volume_max"]+" m³", false, map[string]string{"volume_max": ""})
		view.CourierCount++
	}
	if f.DaysMax >= 0 {
		add(fmt.Sprintf("Days ≤ %d", f.DaysMax), false, map[string]string{"days_max": ""})
		view.CourierCount++
	}
	if f.Sort != "newest" {
		label := f.Sort
		for _, s := range searchSorts {
			if s.Key == f.Sort {
				label = s.Label
			}
		}
		add("Sort: "+label, false, map[string]string{"sort": ""})
	}

	// Drawer the page opens with: an explicit spec parameter
	// (the quick hunts set it), else the first drawer holding
	// active filters.
	switch q.Get("spec") {
	case "blueprints", "abyssal", "couriers":
		view.OpenDrawer = q.Get("spec")
	default:
		switch {
		case view.BPCount > 0:
			view.OpenDrawer = "blueprints"
		case view.AbCount > 0:
			view.OpenDrawer = "abyssal"
		case view.CourierCount > 0:
			view.OpenDrawer = "couriers"
		}
	}

	// Quick hunts: presets that set their fields and search
	// in one action.
	var forgeID int64
	for id, name := range regionNames {
		if name == "The Forge" {
			forgeID = id
		}
	}
	jita := url.Values{"deals": {"1"}, "sort": {"deal_asc"}}
	if forgeID > 0 {
		jita.Set("region", strconv.FormatInt(forgeID, 10))
	}
	view.HuntJita = "/contracts/search/?" + jita.Encode()
	view.HuntAbyssal = "/contracts/search/?" + url.Values{
		"quality": {"75"}, "spec": {"abyssal"}}.Encode()
	view.HuntBlueprint = "/contracts/search/?" + url.Values{
		"me_min": {"10"}, "spec": {"blueprints"}}.Encode()
	view.HuntCourier = "/contracts/search/?" + url.Values{
		"type": {"courier"}, "spec": {"couriers"}}.Encode()
}

func (app *mod) searchRow(ctx context.Context, memo map[int64]module.PlaceRef, row db.SearchPublicContractsRow, items []db.PubContractItem, names map[int64]string, regionNames map[int64]string, abData *pageAbyssalData, now time.Time) searchRow {
	out := searchRow{
		ContractID:  row.ContractID,
		RegionID:    row.RegionID,
		Title:       row.Title,
		Location:    app.deps.LinkPlaceMemo(ctx, memo, row.StartLocationID, app.deps.EconLocationTitle(ctx, row.StartLocationID)),
		ExpiresText: expiryText(row.DateExpired, now),
		IssuedAgo:   app.deps.AgeText(row.DateIssued),
	}
	// The security pill reads the location's system: the
	// place ref carries it directly for system locations;
	// station locations resolve through the station's row.
	secSystem := out.Location.SystemID
	if secSystem == 0 && out.Location.StationID > 0 {
		if st, err := app.queries.GetSDEStation(ctx, out.Location.StationID); err == nil {
			secSystem = st.SystemID
		}
	}
	if secSystem > 0 {
		if text, tier, known := app.deps.SystemSecurity(ctx, secSystem); known {
			out.SecText, out.SecTier, out.SecKnown = text, tier, true
		}
	}
	switch row.Type {
	case "auction":
		out.TypeLabel = "Auction"
	case "courier":
		out.TypeLabel = "Courier"
		out.Courier = true
	default:
		out.TypeLabel = "Item exchange"
	}
	if name, ok := regionNames[row.RegionID]; ok {
		out.RegionName = name
	} else {
		out.RegionName = fmt.Sprintf("Region #%d", row.RegionID)
	}
	// Issuer: a for-corporation contract is issued by the
	// corporation; otherwise by the character.
	if row.ForCorporation {
		if name := app.deps.CorpDisplayName(ctx, row.IssuerCorporationID); name != "" {
			out.IssuerName, out.IssuerID, out.IssuerCorp = name, row.IssuerCorporationID, true
		}
	}
	if out.IssuerName == "" {
		if name := app.deps.DisplayCharacter(ctx, row.IssuerID); name != "" {
			out.IssuerName, out.IssuerID = name, row.IssuerID
		} else {
			out.IssuerName, out.IssuerID = fmt.Sprintf("Character #%d", row.IssuerID), row.IssuerID
		}
	}

	offered, wanted, pricedWanted := 0, 0, 0
	for _, it := range items {
		line := searchLine{Name: names[it.TypeID], Qty: esi.FormatInt(it.Quantity),
			BPSuffix: blueprintSuffix(it)}
		// A mutated line carries its roll score in its name,
		// the way the appraisal drawer shows it.
		if abData != nil && it.ItemID.Valid {
			if ab, ok := abData.items[it.ItemID.Int64]; ok && ab.Score.Valid {
				line.RollTag = fmt.Sprintf("Roll %d/100", int(ab.Score.Float64*100+0.5))
			}
		}
		if it.IsIncluded {
			offered++
			if it.MaterialEfficiency.Valid && out.BPPillKind == "" {
				out.BPPillKind = "BPO"
				if it.IsBlueprintCopy {
					out.BPPillKind = "BPC"
				}
				out.BPPillSpecs = fmt.Sprintf("ME %d%% / TE %d%%",
					it.MaterialEfficiency.Int64, it.TimeEfficiency.Int64)
			}
			out.Offered = append(out.Offered, line)
		} else {
			wanted++
			if it.PriceTier != "" && it.PriceTier != module.AppraisalTierUnpriced {
				pricedWanted++
			}
			out.Wanted = append(out.Wanted, line)
		}
	}

	// Split the contents at the cell cap: five lines
	// visible, offered before wanted; the rest of the
	// lines only count toward the more-line -- the
	// drawer carries the full list, not the cell.
	const maxCellLines = 5
	headLines := func(lines []searchLine, budget int) []searchLine {
		if len(lines) <= budget {
			return lines
		}
		return lines[:budget]
	}
	out.ShownOffered = headLines(out.Offered, maxCellLines)
	out.ShownWanted = headLines(out.Wanted, maxCellLines-len(out.ShownOffered))
	out.ExtraCount = len(out.Offered) + len(out.Wanted) -
		len(out.ShownOffered) - len(out.ShownWanted)

	// The row's mutated-line summary: the first offered
	// singleton the corpus knows, if any.
	if abData != nil {
		for _, it := range items {
			if !it.IsIncluded || !it.ItemID.Valid {
				continue
			}
			if ab, ok := abData.items[it.ItemID.Int64]; ok && ab.Family != "" {
				out.Abyssal = app.rowAbyssalFor(ctx, ab, abData)
				break
			}
		}
	}

	// effPrice is the figure the price column shows, for
	// the spread below: the reward for a courier, the
	// standing bid (or start) for an auction, the ask else.
	effPrice := row.Price
	switch row.Type {
	case "courier":
		out.PriceLabel = "Reward"
		out.Price = formatShortISK(row.Reward)
		out.Reward = formatShortISK(row.Reward)
		out.Collateral = formatShortISK(row.Collateral)
		out.VolumeText = fmt.Sprintf("%s m³", esi.FormatInt(int64(row.Volume)))
		if row.Volume > 0 {
			out.IskPerM3 = strconv.FormatInt(int64(row.Reward/row.Volume+0.5), 10)
		}
		effPrice = row.Reward
	case "auction":
		if row.BidCount > 0 {
			out.PriceLabel = "Current Bid"
			out.Price = formatShortISK(row.TopBid)
			effPrice = row.TopBid
		} else {
			out.PriceLabel = "Starting Price"
			out.Price = formatShortISK(row.Price)
		}
		if row.Buyout > 0 {
			out.Buyout = formatShortISK(row.Buyout)
		}
	default:
		out.PriceLabel = "Price"
		out.Price = formatShortISK(row.Price)
	}

	if row.PricedAt.Valid && row.TotalLines > 0 {
		// The figure itself only renders once at least one
		// line is priced -- an appraisal that priced nothing
		// shows its coverage note, not a hollow 0.00.
		// The deal measure is the cost to buy the same items on the
		// market (offered_cost, the walked sell orders, or the
		// estimated value where there is no real market); the
		// estimated value shows beside it. A contract not yet
		// re-appraised for the cost shows its value alone.
		offered, wantValue := row.OfferedValue, row.WantValue
		if row.OfferedCost.Valid && row.OfferedCost.Float64 > 0 {
			offered = row.OfferedCost.Float64
			if row.WantCost.Valid {
				wantValue = row.WantCost.Float64
			}
			if row.PricedLines > 0 {
				out.EstValue = formatShortISK(row.OfferedValue)
			}
		}
		if row.PricedLines > 0 {
			out.Value = formatShortISK(offered)
		}
		out.PricedLine, out.TotalLine = row.PricedLines, row.TotalLines
		out.PricedText = fmt.Sprintf("priced %d of %d lines", row.PricedLines, row.TotalLines)
		if row.PricedLines == row.TotalLines && row.DealRatio.Valid {
			pct := int(row.DealRatio.Float64*100 + 0.5)
			if row.DealRatio.Float64 <= DealMaxRatio {
				if pricing.IsStrongDealEvidence(row.DealEvidence) {
					out.IsDeal = true
					out.DealPct = 100 - pct
				} else if note := dealEvidenceNote(row.DealEvidence); note != "" {
					out.IsEstimatedDeal = true
					out.DealPct = 100 - pct
					out.DealEvidenceNote = note
				}
			}
		}
		// The spread is the offered value over everything the
		// buyer hands over: the ask plus, on an exchange, the
		// valued wanted side -- the same effective cost the
		// deal ratio judges. A wanted side that is not fully
		// priced leaves the true cost unknowable, so no spread
		// shows rather than one that omits real cost.
		cost, costKnown := effPrice, true
		if row.Type == "item_exchange" && wanted > 0 {
			if pricedWanted < wanted {
				costKnown = false
			} else {
				cost += wantValue
			}
		}
		if !out.Courier && costKnown && offered > cost {
			out.Spread = "+" + formatShortISK(offered-cost)
		} else if !out.Courier && costKnown && row.PricedLines > 0 && offered < cost {
			// A shortfall shows too, in the negative
			// tone: the value column's honesty runs both
			// ways. (PricedLines guards the unpriced row,
			// whose stored value is no figure at all.)
			out.Spread = "-" + formatShortISK(cost-offered)
			out.SpreadNeg = true
		}
	}
	if out.Courier {
		// A courier's cargo is private and never appraised;
		// the figure in the value column is its collateral,
		// labeled as itself.
		out.Value = formatShortISK(row.Collateral)
		out.ValueNote = "collateral"
	} else if out.Value == "" && out.PricedText == "" {
		out.ValueNote = "Not appraised yet"
	}

	// The EVE Notepad link for the row's copy button.
	label := row.Title
	if label == "" {
		label = out.TypeLabel
	}
	label = strings.NewReplacer("<", "", ">", "").Replace(label)
	out.CopyText = fmt.Sprintf("<url=contract:%d//%d>%s [%d]</url>",
		row.RegionID, row.ContractID, label, row.ContractID)
	return out
}

// --- abyssal display -------------------------------------------------------

// pageAbyssalData is the search page's stored abyssal facts:
// the page's mutated items and their families' weights
// (for the pill's primary-roll position).
type pageAbyssalData struct {
	items   map[int64]db.AbyssalItem
	weights map[string][]db.AbyssalFamilyWeight
}

func (app *mod) pageAbyssalData(ctx context.Context, items []db.PubContractItem) *pageAbyssalData {
	var ids []int64
	for _, it := range items {
		if it.ItemID.Valid {
			ids = append(ids, it.ItemID.Int64)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := app.queries.ListAbyssalItemsByIDs(ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil
	}
	data := &pageAbyssalData{
		items:   map[int64]db.AbyssalItem{},
		weights: map[string][]db.AbyssalFamilyWeight{},
	}
	families := map[string]bool{}
	for _, row := range rows {
		data.items[row.ItemID] = row
		if row.Family != "" {
			families[row.Family] = true
		}
	}
	if len(families) > 0 {
		fams := make([]string, 0, len(families))
		for fam := range families {
			fams = append(fams, fam)
		}
		if wrows, err := app.queries.ListAbyssalFamilyWeightsByFamilies(ctx, fams); err == nil {
			for _, w := range wrows {
				data.weights[w.Family] = append(data.weights[w.Family], w)
			}
		}
	}
	return data
}

// abyssalPositionText words a primary roll's direction-
// adjusted percentile (0..1, 1 = the best roll its
// mutaplasmid could produce) as the share of the band the
// roll sits in. Above the median that share is the elite
// fraction above the roll ("Top 3%"); at or below the
// median it is the fraction at or below it ("Bottom
// 30%") -- a weak roll never gets to wear the word "top".
func abyssalPositionText(p float64) string {
	pct := int(p*100 + 0.5)
	if pct > 50 {
		return fmt.Sprintf("Top %d%%", 100-pct)
	}
	return fmt.Sprintf("Bottom %d%%", pct)
}

// rowAbyssalFor reads one stored abyssal row for a search
// result's pill: the roll score, and the primary roll's
// position -- the best percentile among the family's
// heaviest non-penalty rolls, the same rolls the position
// filter tests.
func (app *mod) rowAbyssalFor(ctx context.Context, ab db.AbyssalItem, data *pageAbyssalData) *rowAbyssal {
	out := &rowAbyssal{}
	if ab.Score.Valid {
		out.Score = int(ab.Score.Float64*100 + 0.5)
		out.HasScore = true
	}
	pcts := itemsheet.ParsePercentiles(ab.Percentiles)
	maxW := 0.0
	for _, w := range data.weights[ab.Family] {
		if !w.PenaltyOnly && w.Weight > maxW {
			maxW = w.Weight
		}
	}
	if maxW > 0 {
		best := -1.0
		for _, w := range data.weights[ab.Family] {
			if w.PenaltyOnly || w.Weight != maxW {
				continue
			}
			if p, ok := pcts[w.AttributeID]; ok && p > best {
				best = p
			}
		}
		if best >= 0 {
			out.Position = abyssalPositionText(best)
			out.HasPosition = true
		}
	}
	return out
}

// abyssalFamilyLabel prettifies a family slug for the filter
// list ("warp_scrambler" -> "Warp Scrambler").
func abyssalFamilyLabel(slug string) string {
	parts := strings.Split(slug, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// capAttrDisplayName: fitting costs get their plain-words
// names; everything else gets its display name.
func capAttrDisplayName(attrID int64, sdeName string) string {
	switch attrID {
	case 50:
		return "CPU fitting cost"
	case 30:
		return "Powergrid fitting cost"
	}
	return attrDisplayName(attrID, sdeName)
}

// attrDisplayName words an SDE dogma attribute name for
// display: camelCase becomes spaced, capitalized words
// ("damageMultiplier" -> "Damage Multiplier",
// "capacitorNeed" -> "Capacitor Need"); known abbreviations
// keep their capitals ("cpu" -> "CPU"). Display only -- the
// stored name, and everything keyed on it, is untouched.
func attrDisplayName(attrID int64, sdeName string) string {
	if name := itemsheet.ShortRollLabel(attrID); name != "" {
		return name
	}
	if sdeName == "" {
		return fmt.Sprintf("Attribute #%d", attrID)
	}
	if sdeName == "cpu" {
		return "CPU"
	}
	var b strings.Builder
	for i, r := range sdeName {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	words := strings.Split(b.String(), " ")
	for i, w := range words {
		switch w {
		case "Em":
			words[i] = "EM"
		case "Hp":
			words[i] = "HP"
		}
	}
	out := strings.Join(words, " ")
	return strings.ToUpper(out[:1]) + out[1:]
}

func attrUnitSymbol(attrID, unitID int64, sdeName string) string {
	switch attrID {
	case 50:
		return "tf"
	case 30:
		return "MW"
	case 6:
		return "GJ"
	case 73, 1795:
		return "s"
	case 64, 204, 213:
		return "x"
	case 68, 84, 1159:
		return "HP"
	case 67, 90, 97:
		return "GJ"
	case 77:
		return "m³"
	case 54, 459:
		return "m"
	case 20, 767, 351, 349, 1255, 974, 975, 976, 977, 2267, 2335, 2336, 2337, 2338:
		return "%"
	case 796:
		return "kg"
	}
	// The SDE's unit ids (itemsheet names them): an id whose value
	// reads as no plain unit (resonance, group, type, size class,
	// relative or real percent) gets none rather than a wrong one.
	switch unitID {
	case 105:
		return "%"
	case 104:
		return "x"
	case 114:
		return "GJ"
	case 120:
		return "pts"
	case 30:
		return "MW"
	case 50:
		return "tf"
	default:
		return ""
	}
}

func formatRollVal(v float64, unit string) string {
	if unit == "x" {
		return fmt.Sprintf("%.2fx", v)
	}
	formatted := formatAttrValue(v)
	if unit == "" {
		return formatted
	}
	if unit == "%" {
		return formatted + "%"
	}
	return formatted + " " + unit
}

func detectModuleSize(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "x-large") || strings.Contains(lower, "xlarge") || strings.Contains(lower, "xl "):
		return "X-Large"
	case strings.Contains(lower, "capital") || strings.Contains(lower, "10000mn") || strings.Contains(lower, "50000mn"):
		return "Capital"
	case strings.Contains(lower, "large") || strings.Contains(lower, "heavy") ||
		strings.Contains(lower, "100mn") || strings.Contains(lower, "500mn") ||
		strings.Contains(lower, "800mm") || strings.Contains(lower, "1600mm") ||
		strings.HasPrefix(lower, "corpus ") || strings.HasPrefix(lower, "gist ") ||
		strings.Contains(lower, "core x-type") || strings.Contains(lower, "core a-type") ||
		strings.Contains(lower, "core b-type") || strings.Contains(lower, "core c-type"):
		return "Large"
	case strings.Contains(lower, "medium") || strings.Contains(lower, "10mn") ||
		strings.Contains(lower, "50mn") || strings.Contains(lower, "200mm") ||
		strings.Contains(lower, "400mm") || strings.HasPrefix(lower, "corpum ") ||
		strings.HasPrefix(lower, "gistum ") || strings.HasPrefix(lower, "corelum "):
		return "Medium"
	case strings.Contains(lower, "small") || strings.Contains(lower, "micro") ||
		strings.Contains(lower, "1mn") || strings.Contains(lower, "5mn") ||
		strings.Contains(lower, "50mm") || strings.Contains(lower, "100mm") ||
		strings.HasPrefix(lower, "corpii ") || strings.HasPrefix(lower, "gistii ") ||
		strings.HasPrefix(lower, "coreli "):
		return "Small"
	}
	return ""
}

func variantShortLabel(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "compact"):
		return "Compact"
	case strings.Contains(lower, "enduring"):
		return "Enduring"
	case strings.Contains(lower, "scoped"):
		return "Scoped"
	case strings.Contains(lower, "ample"):
		return "Ample"
	case strings.Contains(lower, "restrained"):
		return "Restrained"
	case strings.Contains(lower, "precise"):
		return "Precise"
	case strings.Contains(lower, "republic fleet"):
		return "Republic Fleet"
	case strings.Contains(lower, "caldari navy"):
		return "Caldari Navy"
	case strings.Contains(lower, "federation navy"):
		return "Fed Navy"
	case strings.Contains(lower, "imperial navy"):
		return "Imp Navy"
	case strings.Contains(lower, "dark blood"):
		return "Dark Blood"
	case strings.Contains(lower, "true sansha"):
		return "True Sansha"
	case strings.Contains(lower, "dread guristas"):
		return "Dread Guristas"
	case strings.Contains(lower, "shadow serpentis"):
		return "Shadow Serp"
	case strings.Contains(lower, "domination"):
		return "Domination"
	case strings.Contains(lower, "a-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "A-Type"
	case strings.Contains(lower, "b-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "B-Type"
	case strings.Contains(lower, "c-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "C-Type"
	case strings.Contains(lower, "x-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "X-Type"
	case strings.Contains(lower, "modified") || strings.Contains(name, "'s"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "'s") {
				return w
			}
		}
		return "Officer"
	case strings.HasSuffix(name, " II") || strings.Contains(name, " II "):
		return "Tech II"
	case strings.HasSuffix(name, " I") || strings.Contains(name, " I "):
		return "Tech I"
	}
	return name
}

// --- detail page -----------------------------------------------------------

type detailLine struct {
	Name   string
	TypeID int64
	ItemID int64 // the physical item's ID, 0 when the line is not a singleton
	Qty    string
	QtyNum int64  // the raw quantity, for surfaces that print it unseparated
	Group  string // the type's SDE group name, for the appraisal drawer's chip
	Note   string // blueprint facts
	// Blueprint marks a blueprint line (its icon is the /bp
	// picture: blueprints have no /icon), BPCopy a copy.
	Blueprint, BPCopy bool
	UnitPrice         string
	LineValue         string
	// Tier is the line's stored appraisal tier key and
	// LineValueNum its stored figure: the expansion drawer
	// phrases the basis from these, the detail page from
	// the worded fields above.
	Tier         string
	LineValueNum float64
	TierLabel    string
	TierNote     string // provenance as-of, fallback only spoken aloud
	// AskNote words the live contract asks behind an unpriced
	// line, with the warning that they are not a price.
	AskNote string
	Abyssal *abyssalPanel
}

type abyssalPanel struct {
	SourceName    string
	SourceTypeID  int64
	MutatorName   string
	MutatorTypeID int64
	// Rolled is the item's rolls, its derived figures and score as
	// every surface shows them (itemsheet.Rolled, ui-rolls).
	Rolled      *itemsheet.Rolled
	HasScore    bool
	ScoreText   string // "87 / 100"
	HasEstimate bool
	Estimate    string
	EstLow      string
	EstHigh     string
	// The stored range as figures, for surfaces that
	// format it themselves (the drawer's telemetry head).
	EstLowNum    float64
	EstHighNum   float64
	HasRange     bool
	BasisLabel   string // what the estimate rests on
	ScoredNote   string // "Scored 3h ago"
	CapNote      string // the capping attribute, in plain words
	Recreation   string // rolling another this good, priced
	Accuracy     string // the family's backtest, or why there is none yet
	NoEstimate   string // why there is no figure, when there is none
	ContextPrice string // the source module's own price, context only
	ContextTier  string
}

type bidRow struct {
	Amount string
	When   string
}

type viewInGameState struct {
	Visible bool // signed in
	Enabled bool // some linked character holds the scope
	Note    string
	Relink  string // sign-in-again URL when not enabled
}

type detailView struct {
	// Panel is the appraisal cards the drawer shows, in their
	// full form, for the contract page.
	Panel *panelView

	Found      bool
	ContractID int64
	TypeLabel  string
	Title      string
	StateNote  string // items private / still gathering
	Offered    []detailLine
	Wanted     []detailLine
	HasWanted  bool

	OfferedValue  string
	WantValue     string
	OfferedBuy    string // instant-flip floor at clamped buy prices
	WantBuy       string
	OfferedCost   string // what the offered items cost to buy now, the deal's basis
	CoverageNote  string
	TierMix       string
	AppraisedNote string

	PriceLabel       string
	Price            string
	Buyout           string
	DealNote         string
	IsDeal           bool
	IsEstimatedDeal  bool
	DealEvidenceNote string

	TopBid string
	// TopBidNum is the standing bid as a figure, for the
	// expansion drawer's summary arithmetic.
	TopBidNum float64
	HasTopBid bool
	BidCount  int64
	Bids      []bidRow

	Reward     string
	Collateral string
	Volume     string
	Days       int64

	IssuerName string
	IssuerID   int64
	IssuerCorp bool
	CorpName   string
	CorpID     int64
	HasCorp    bool

	Location            module.PlaceRef
	Dropoff             module.PlaceRef
	LocationIsStructure bool
	LocationNotPublic   bool
	HasRoute            bool
	RegionName          string
	IssuedNote          string
	ExpiresNote         string
	LastSeenNote        string

	ViewInGame viewInGameState
}

func (app *mod) handleContractDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "contractID"), 10, 64)
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	if err != nil || id <= 0 {
		data.ContractDetail = &detailView{}
		app.deps.Render(ctx, w, http.StatusNotFound, "contract_detail.html", data)
		return
	}
	view, ok := app.buildDetailView(ctx, id)
	if !ok {
		data.ContractDetail = &detailView{}
		app.deps.Render(ctx, w, http.StatusNotFound, "contract_detail.html", data)
		return
	}
	if row, err := app.queries.GetPublicContract(ctx, id); err == nil {
		view.Panel = app.panelFromDetail(view, row, pinSearch{}, true)
	}
	data.ContractDetail = view
	app.deps.Render(ctx, w, http.StatusOK, "contract_detail.html", data)
}

// ---- inline expansion panel ----

// panelLine is one line of the expansion's appraisal
// drawer: the item, its quantity and side, its SDE group
// chip, and the basis phrase the drawer prints at the
// line's right.
type panelLine struct {
	Name   string
	TypeID int64
	Qty    string // raw, unseparated, as the drawer prints it
	Side   string // "Offered" | "Wanted"
	Group  string // SDE group name for the chip, "" when unknown
	BPNote string // blueprint facts ("Copy · ME 10 · TE 20 · 40 runs"), "" for non-blueprints
	// Href is a rolled (abyssal) line's own item page, "" for a line
	// whose name links to its type's page.
	Href string
	// QtyText is Qty with separators for the contract page;
	// Blueprint and BPCopy pick the line's icon and tier pip.
	QtyText           string
	Blueprint, BPCopy bool
	RollTag           string // "Roll 94/100" for a scored abyssal line
	// AbItemID is an abyssal line's item ID when the drawer
	// carries a telemetry card for it: the roll tag picks it.
	AbItemID int64
	// AbTier marks a line priced at the abyssal tier, whose
	// basis phrase carries the pricing explainer.
	AbTier bool
	// BasisText is the line's appraisal phrase ("Swept
	// Forge Typical: 5.12B ISK", "Outside Aggregate Est:
	// ...", "Not priced"); BasisAmber marks the phrases
	// that are not our own swept figures. BasisNote is a
	// copy-median line's sample basis, "" for other tiers.
	BasisText  string
	BasisNote  string
	BasisAmber bool
	// Basis and Value are BasisText's two halves, the source's
	// words and the figure, for the contract page's columns.
	Basis, Value string
	// ValueNum and QtyNum are the figures behind Value and
	// QtyText, so the page can merge repeated lines.
	ValueNum float64
	QtyNum   int64
	// ShowBasis is false on the contract page when the line's
	// source is the list's common one, named once in its head.
	ShowBasis bool
	Priced    bool
	Abyssal   *abyssalPanel
	// Matched marks the line the reader's item search
	// matched, pinned to the head of the drawer's list
	// (see pinMatchedLines).
	Matched bool
}

// telemetryView is one abyssal line's mutaplasmid card in
// the drawer: the item it belongs to, its stored estimate
// range and every rolled attribute that moved. A contract
// carries one per abyssal line; the line's roll tag picks
// which one shows.
// panelSide is one side of a contract's item list on its page.
type panelSide struct {
	Key, Heading string
	Lines        []panelLine
	Count        int // the contract's lines on this side, before merging
}

// panelSides splits the lines into what the reader gets and what
// they give; a contract that wants nothing has one list, Items.
func panelSides(lines []panelLine, wants bool) ([]panelSide, string) {
	got := panelSide{Key: "offered", Heading: "Items"}
	give := panelSide{Key: "wanted", Heading: "You give"}
	if wants {
		got.Heading = "You get"
	}
	// The source most priced lines share is named once, in the
	// list head, and only the lines priced another way say so.
	count, priced, common := map[string]int{}, 0, ""
	for _, l := range lines {
		if l.Priced {
			priced++
			count[l.Basis]++
			if count[l.Basis] > count[common] {
				common = l.Basis
			}
		}
	}
	if count[common]*2 < priced || priced < 2 {
		common = ""
	}
	for _, l := range lines {
		l.ShowBasis = l.Basis != common
		side := &got
		if l.Side == "Wanted" {
			side = &give
		}
		side.Lines = mergeRepeatedLine(side.Lines, l)
		side.Count++
	}
	var out []panelSide
	for _, s := range []panelSide{got, give} {
		if len(s.Lines) > 0 {
			out = append(out, s)
		}
	}
	return out, common
}

// mergeRepeatedLine adds l to lines, folding it into an earlier
// line of the same item priced the same way (a fitted ship's five
// launchers read as one line of five; ten copies with the same ME,
// TE and runs as one line of ten). Abyssal items, each its own
// roll, and the reader's matched line keep their own rows.
func mergeRepeatedLine(lines []panelLine, l panelLine) []panelLine {
	plain := func(x panelLine) bool {
		return x.Abyssal == nil && x.AbItemID == 0 && !x.Matched
	}
	if plain(l) {
		for i := range lines {
			m := &lines[i]
			if plain(*m) && m.TypeID == l.TypeID && m.BPNote == l.BPNote && m.Basis == l.Basis && m.BasisNote == l.BasisNote && m.Priced == l.Priced {
				m.QtyNum += l.QtyNum
				m.QtyText = esi.FormatInt(m.QtyNum)
				if m.Priced {
					m.ValueNum += l.ValueNum
					m.Value = formatShortISK(m.ValueNum)
				}
				return lines
			}
		}
	}
	return append(lines, l)
}

type telemetryView struct {
	ItemID   int64               // the physical item ID, 0 when unknown
	Name     string              // the mutated module's name
	RollTag  string              // "Roll 86/100", "" when unscored
	EstRange string              // "180.0M – 240.0M ISK", "" when no range is stored
	Rolls    itemsheet.RollsView // the rolls with their band bars
	// Full is the contract page's card: every roll (not only
	// the ones that moved) and the stored panel's words.
	Full  bool
	Panel *abyssalPanel
}

// panelView is the row-expansion fragment: the line-by-line
// appraisal drawer -- the appraisal card, the telemetry or
// execution-summary card, and the notepad link. Built from
// the same stored reads as the detail page -- nothing is
// computed here that the detail page would not show.
type panelView struct {
	ContractID  int64
	IssuerText  string // "Issuer One (Pilot)"
	SourceLabel string // the valuation source the appraisal stands on
	StateNote   string
	Lines       []panelLine
	// Sides is the contract page's item list: the offered lines,
	// then the wanted ones, each under its heading.
	Sides []panelSide
	// CommonBasis is the value source most of the page's priced
	// lines share, named once in the list head; "" when none does.
	CommonBasis string
	Telemetry   []telemetryView // one per abyssal line that carries rolls or a range
	// Full marks the contract page's use of the cards (every
	// roll and the estimate's words on each telemetry card).
	Full bool
	// SingleCol is true on the contract page when there are no
	// telemetry cards, so the line appraisal card spans the full width.
	SingleCol bool
	// The execution summary (the right card when there is
	// no telemetry): the effective ask, our value, and the
	// spread between them where both are honestly known.
	SumAsking    string
	SumValue     string // cost to buy the offered items on the market (the estimated value before that is stored)
	SumEstValue  string // the offered items' estimated value, beside the cost to buy
	SumSpread    string // "930.0M ISK (16.7%)", "" when not computable
	SumSpreadNeg bool   // the spread is a shortfall, painted in the negative tone
	CopyText     string
}

// pinSearch is the item context of the search that led
// to a drawer: the typed item text, an exact type (item
// pages deep-link it), and the side the search matched.
// The panel request carries it from the results page's
// own URL; the pin is decided here, server-side, with
// the same matching the search SQL runs.
type pinSearch struct {
	ItemQ      string
	ItemTypeID int64
	ItemDir    string // offered | wanted | either
}

func (p pinSearch) active() bool { return p.ItemQ != "" || p.ItemTypeID > 0 }

func (p pinSearch) matches(l panelLine) bool {
	switch p.ItemDir {
	case "offered":
		if l.Side != "Offered" {
			return false
		}
	case "wanted":
		if l.Side != "Wanted" {
			return false
		}
	}
	if p.ItemTypeID > 0 {
		return l.TypeID == p.ItemTypeID
	}
	return strings.Contains(strings.ToLower(l.Name), strings.ToLower(p.ItemQ))
}

// pinMatchedLines moves the lines the item search
// matched to the head of the drawer's list, marked
// Matched, every other line keeping its place -- the
// reader sees why this contract surfaced before anything
// else inside it. No item context, or no match, returns
// the list exactly as built.
func pinMatchedLines(lines []panelLine, pin pinSearch) []panelLine {
	if !pin.active() {
		return lines
	}
	var head, tail []panelLine
	for _, l := range lines {
		if pin.matches(l) {
			l.Matched = true
			head = append(head, l)
		} else {
			tail = append(tail, l)
		}
	}
	if len(head) == 0 {
		return lines
	}
	return append(head, tail...)
}

func (app *mod) buildPanelView(ctx context.Context, id int64, pin pinSearch) (*panelView, bool) {
	dv, ok := app.buildDetailView(ctx, id)
	if !ok {
		return nil, false
	}
	row, err := app.queries.GetPublicContract(ctx, id)
	if err != nil {
		return nil, false
	}
	return app.panelFromDetail(dv, row, pin, false), true
}

// panelFromDetail builds the appraisal cards from a built
// detail view: the drawer's (full false) and the contract
// page's (full true, every roll and the estimate's words).
func (app *mod) panelFromDetail(dv *detailView, row db.PubContract, pin pinSearch, full bool) *panelView {
	id := dv.ContractID
	out := &panelView{ContractID: id, StateNote: dv.StateNote, Full: full}
	// The drawer omits the private-cargo note: the
	// summary card already sets the courier's reward
	// against its collateral, so the empty appraisal
	// card needs no explanation. (The detail page,
	// which has no summary card, keeps the note.)
	if row.ItemsState == "private" {
		out.StateNote = ""
	}
	issuerKind := "Pilot"
	if dv.IssuerCorp {
		issuerKind = "Corporation"
	}
	out.IssuerText = fmt.Sprintf("%s (%s)", dv.IssuerName, issuerKind)

	tiers := map[string]bool{}
	addLines := func(lines []detailLine, side string) {
		for _, l := range lines {
			pl := panelLine{
				Name: l.Name, TypeID: l.TypeID, Qty: strconv.FormatInt(l.QtyNum, 10),
				Side: side, Group: l.Group, BPNote: l.Note, Abyssal: l.Abyssal,
				Priced: l.LineValue != "", QtyText: l.Qty, QtyNum: l.QtyNum, Blueprint: l.Blueprint, BPCopy: l.BPCopy,
			}
			if l.Abyssal != nil && l.Abyssal.HasScore {
				pl.RollTag = l.Abyssal.Rolled.ScoreTag()
			}
			if l.Abyssal != nil && l.ItemID > 0 {
				pl.Href = fmt.Sprintf("/items/abyssal/%d/", l.ItemID)
			}
			// Each abyssal line with rolls or a range gets its
			// own telemetry card, in line order.
			if a := l.Abyssal; a != nil && ((a.Rolled != nil && len(a.Rolled.Rows) > 0) || a.HasRange) {
				out.Telemetry = append(out.Telemetry, telemetryCard(l, pl.RollTag, full))
				pl.AbItemID = l.ItemID
			}
			pl.AbTier = l.Tier == module.AppraisalTierAbyssal
			// The basis phrase, in plain words: the
			// typical tier is the typical Jita price, the
			// abyssal model's lines price as the abyssal
			// typical (the card header credits the model
			// too), the copy corpus and the stored
			// estimates under their own words, the outside
			// aggregate named as itself, and an honest
			// blank where nothing priced the line.
			switch {
			case !pl.Priced:
				pl.BasisText = "Not priced"
				pl.BasisAmber = true
				pl.BasisNote = l.AskNote
			case l.Tier == module.AppraisalTierFallback:
				pl.BasisText = "Outside Aggregate Est: " + formatShortISK(l.LineValueNum)
				pl.BasisAmber = true
			case l.Tier == module.AppraisalTierCopyMedian:
				pl.BasisText = "Our copy median: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierCopyRunsEstimate:
				pl.BasisText = "Our copy estimate: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierResearchMedian:
				pl.BasisText = "Our research median: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierBlueprintFormula:
				pl.BasisText = "Our blueprint estimate: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierBuildCost:
				pl.BasisText = "Build cost: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierEstimate:
				pl.BasisText = "Estimated sell: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierAbyssal:
				pl.BasisText = "Our abyssal estimate: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierWorth:
				pl.BasisText = "Forge estimated value: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierFillBuy:
				pl.BasisText = "Forge Ask, depth-weighted: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierFillSell:
				pl.BasisText = "Forge Bid, depth-weighted: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierFallback:
				pl.BasisText = "Fuzzwork aggregate: " + formatShortISK(l.LineValueNum)
			default:
				pl.BasisText = module.TierLabel(l.Tier, "Forge") + ": " + formatShortISK(l.LineValueNum)
			}
			if pl.Priced {
				pl.Value, pl.ValueNum = formatShortISK(l.LineValueNum), l.LineValueNum
				pl.Basis = strings.TrimSuffix(pl.BasisText, ": "+pl.Value)
			} else {
				pl.Basis = pl.BasisText
			}
			if l.Tier != "" && l.Tier != module.AppraisalTierUnpriced {
				tiers[l.Tier] = true
			}
			out.Lines = append(out.Lines, pl)
		}
	}
	addLines(dv.Offered, "Offered")
	addLines(dv.Wanted, "Wanted")
	out.SingleCol = full && len(out.Telemetry) == 0
	out.Lines = pinMatchedLines(out.Lines, pin)
	out.Sides, out.CommonBasis = panelSides(out.Lines, len(dv.Wanted) > 0)
	out.SourceLabel = drawerSourceLabel(row.Type, tiers)

	// The execution summary: the effective cost (the reward
	// for a courier, the standing bid for an auction, else
	// the price -- plus a fully priced wanted side on an
	// exchange, the same cost the deal ratio judges), our
	// value where one is stored, and the spread over that
	// cost. A courier's summary sets its reward against
	// its collateral and shows no spread: collateral
	// minus reward is not a deal figure.
	effAsk := row.Price
	switch row.Type {
	case "courier":
		effAsk = row.Reward
		out.SumValue = formatShortISK(row.Collateral)
	case "auction":
		if dv.HasTopBid {
			effAsk = dv.TopBidNum
		}
	}
	// The full cost the buyer hands over: the ask plus the
	// valued wanted side. A wanted side that is not fully
	// priced leaves the true cost unknowable, so the asking
	// line falls back to the ISK alone and no spread shows
	// rather than one that omits real cost.
	// The deal measure is the cost to buy the same items on the market
	// (offered_cost; the estimated value before it is stored).
	offered, wantValue := row.OfferedValue, row.WantValue
	hasCost := row.OfferedCost.Valid && row.OfferedCost.Float64 > 0
	if hasCost {
		offered = row.OfferedCost.Float64
		if row.WantCost.Valid {
			wantValue = row.WantCost.Float64
		}
	}
	cost, costKnown := effAsk, true
	if row.Type != "courier" && len(dv.Wanted) > 0 {
		for _, l := range dv.Wanted {
			if l.LineValue == "" {
				costKnown = false
				break
			}
		}
		if costKnown {
			cost += wantValue
		}
	}
	if costKnown {
		out.SumAsking = formatShortISK(cost)
	} else {
		out.SumAsking = formatShortISK(effAsk)
	}
	if row.Type != "courier" && row.PricedAt.Valid && row.PricedLines > 0 {
		out.SumValue = formatShortISK(offered)
		if hasCost {
			out.SumEstValue = formatShortISK(row.OfferedValue)
		}
		if costKnown && offered != cost {
			// The spread runs both ways: a value under
			// the cost is a shortfall, signed and painted
			// in the negative tone, never quietly dropped.
			spread := offered - cost
			figure := formatShortISK(spread)
			if spread < 0 {
				figure = "-" + formatShortISK(-spread)
				out.SumSpreadNeg = true
			}
			if offered > 0 {
				out.SumSpread = fmt.Sprintf("%s (%.1f%%)", figure, spread/offered*100)
			} else {
				out.SumSpread = figure
			}
		}
	}

	label := row.Title
	if label == "" {
		label = dv.TypeLabel
	}
	label = strings.NewReplacer("<", "", ">", "").Replace(label)
	out.CopyText = fmt.Sprintf("<url=contract:%d//%d>%s [%d]</url>",
		row.RegionID, row.ContractID, label, row.ContractID)
	return out
}

// telemetryCard builds one abyssal line's mutaplasmid card:
// the same stored rolls the detail page renders (only the
// attributes the mutaplasmid moves; abyssalPanel), the compact
// drawer further dropping a roll that landed exactly on its
// base value.
func telemetryCard(l detailLine, rollTag string, full bool) telemetryView {
	a := l.Abyssal
	tv := telemetryView{ItemID: l.ItemID, Name: l.Name, RollTag: rollTag, Full: full}
	if full {
		tv.Panel = a
	}
	if a.HasRange {
		low := strings.TrimSuffix(formatShortISK(a.EstLowNum), " ISK")
		tv.EstRange = low + " – " + formatShortISK(a.EstHighNum)
	}
	if full {
		tv.Rolls = a.Rolled.Full()
	} else {
		tv.Rolls = a.Rolled.Changed()
		tv.Rolls.Full = true
	}
	return tv
}

// drawerSourceLabel names the valuation source the drawer
// header credits, from the tiers the contract's lines were
// priced under: our own sweep heads the list, then the
// copy corpus, the abyssal model (credited on its own when
// no swept typical stands beside it), stored estimates,
// and the outside aggregate. A courier's appraisal is its
// hauling rate.
func drawerSourceLabel(contractType string, tiers map[string]bool) string {
	if contractType == "courier" {
		return "Route Hauling Rate"
	}
	var parts []string
	hubPriced := module.IsHubTierIn(tiers)
	if hubPriced {
		parts = append(parts, "Forge Sweep")
	}
	if tiers[module.AppraisalTierCopyMedian] || tiers[module.AppraisalTierCopyRunsEstimate] {
		parts = append(parts, "Copy Medians")
	}
	if tiers[module.AppraisalTierResearchMedian] {
		parts = append(parts, "Research Medians")
	}
	if tiers[module.AppraisalTierBlueprintFormula] {
		parts = append(parts, "Blueprint Estimates")
	}
	if tiers[module.AppraisalTierAbyssal] && !hubPriced {
		parts = append(parts, "Abyssal Neural Model")
	}
	if tiers[module.AppraisalTierEstimate] {
		parts = append(parts, "Stored Estimates")
	}
	if tiers[module.AppraisalTierFallback] {
		parts = append(parts, "Outside Aggregate")
	}
	return strings.Join(parts, " + ")
}

// handleContractPanel answers the row expansion: one
// contract's appraisal fragment, rendered without the base
// layout. Stored reads only, one contract per fetch.
func (app *mod) handleContractPanel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "contractID"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	// The search context rides the panel request from the
	// results page's URL, so the drawer can pin the line
	// the search matched (see pinMatchedLines).
	q := r.URL.Query()
	pin := pinSearch{ItemQ: strings.TrimSpace(q.Get("q_item")), ItemDir: "either"}
	if v, err := strconv.ParseInt(strings.TrimSpace(q.Get("item_type")), 10, 64); err == nil && v > 0 {
		pin.ItemTypeID = v
	}
	switch q.Get("item_dir") {
	case "offered", "wanted":
		pin.ItemDir = q.Get("item_dir")
	}
	view, ok := app.buildPanelView(ctx, id, pin)
	if !ok {
		http.NotFound(w, r)
		return
	}
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.ContractPanel = view
	app.deps.RenderFragmentStatus(w, http.StatusOK, "contract_search.html", "contractpanel", data)
}

func (app *mod) buildDetailView(ctx context.Context, contractID int64) (*detailView, bool) {
	c, err := app.queries.GetPublicContract(ctx, contractID)
	if err != nil {
		return nil, false
	}
	now := time.Now().UTC()
	v := &detailView{Found: true, ContractID: contractID, Title: c.Title, Days: c.DaysToComplete}
	switch c.Type {
	case "auction":
		v.TypeLabel = "Auction"
	case "courier":
		v.TypeLabel = "Courier"
	default:
		v.TypeLabel = "Item exchange"
	}
	if reg, err := app.queries.GetSDERegion(ctx, c.RegionID); err == nil && reg.Name != "" {
		v.RegionName = reg.Name
	} else {
		v.RegionName = fmt.Sprintf("Region #%d", c.RegionID)
	}
	memo := map[int64]module.PlaceRef{}
	v.Location = app.deps.LinkPlaceMemo(ctx, memo, c.StartLocationID, app.deps.EconLocationTitle(ctx, c.StartLocationID))
	endLoc := int64(0)
	if c.Type == "courier" {
		endLoc = c.EndLocationID
		v.Dropoff = app.deps.LinkPlaceMemo(ctx, memo, c.EndLocationID, app.deps.EconLocationTitle(ctx, c.EndLocationID))
		v.HasRoute = true
		v.Reward = esi.FormatISK(c.Reward)
		v.Collateral = esi.FormatISK(c.Collateral)
		v.Volume = fmt.Sprintf("%s m3", esi.FormatInt(int64(c.Volume)))
	}
	pubStructs, pubKnown := app.publicStructureSet(ctx, c.StartLocationID, endLoc)
	v.LocationIsStructure, v.LocationNotPublic = structureNotice(c.StartLocationID, endLoc, c.Type == "courier", pubStructs, pubKnown)
	v.IssuedNote = c.DateIssued.Format("Jan 2, 2006, 3:04 PM") + " (" + app.deps.AgeText(c.DateIssued) + ")"
	v.ExpiresNote = c.DateExpired.Format("Jan 2, 2006, 3:04 PM") + " (" + countdownText(c.DateExpired, now) + " left)"
	v.LastSeenNote = "Last seen by our sweep " + app.deps.AgeText(c.LastSeen)

	// Issuer block: the issuing character, and the
	// corporation when the contract is for one.
	if name := app.deps.DisplayCharacter(ctx, c.IssuerID); name != "" {
		v.IssuerName = name
	} else {
		v.IssuerName = fmt.Sprintf("Character #%d", c.IssuerID)
	}
	v.IssuerID = c.IssuerID
	if c.ForCorporation || c.IssuerCorporationID > 0 {
		v.HasCorp = true
		v.CorpID = c.IssuerCorporationID
		v.IssuerCorp = c.ForCorporation
		if name := app.deps.CorpDisplayName(ctx, c.IssuerCorporationID); name != "" {
			v.CorpName = name
		} else {
			v.CorpName = fmt.Sprintf("Corporation #%d", c.IssuerCorporationID)
		}
	}

	switch c.Type {
	case "auction":
		v.PriceLabel = "Starting price"
		v.Price = esi.FormatISK(c.Price)
		if c.Buyout > 0 {
			v.Buyout = esi.FormatISK(c.Buyout)
		}
	case "courier":
		v.PriceLabel = "Reward"
		v.Price = esi.FormatISK(c.Reward)
	default:
		v.PriceLabel = "Asking price"
		v.Price = esi.FormatISK(c.Price)
	}

	// Lines and appraisal.
	switch c.ItemsState {
	case "private":
		v.StateNote = "Courier cargo is private. The game does not publish what a courier contract carries, so there is no contents list to show."
	case "pending":
		v.StateNote = "Our sweep has the contract but has not gathered its contents yet."
	case "parked":
		v.StateNote = "Our sweep could not read this contract's contents list, so there is no contents list to show."
	case "gone":
		v.StateNote = "The contents list is no longer available."
	}
	items, err := app.queries.ListPublicContractItems(ctx, contractID)
	if err != nil {
		logging.Errorf("contract detail: items %d: %v", contractID, err)
		items = nil
	}
	// Abyssal membership for the singleton lines, in one read.
	var abyssal map[int64]db.AbyssalItem
	{
		var itemIDs []int64
		for _, it := range items {
			if it.ItemID.Valid {
				itemIDs = append(itemIDs, it.ItemID.Int64)
			}
		}
		if len(itemIDs) > 0 {
			rows, err := app.queries.ListAbyssalItemsByIDs(ctx, itemIDs)
			if err != nil {
				logging.Errorf("contract detail: abyssal %d: %v", contractID, err)
			}
			abyssal = map[int64]db.AbyssalItem{}
			for _, row := range rows {
				abyssal[row.ItemID] = row
			}
		}
	}
	itemTypeIDs := make([]int64, 0, len(items))
	seenType := map[int64]bool{}
	for _, it := range items {
		if !seenType[it.TypeID] {
			seenType[it.TypeID] = true
			itemTypeIDs = append(itemTypeIDs, it.TypeID)
		}
	}
	// The SDE group each line's type sits in, in one read:
	// the appraisal drawer's per-line chip names it.
	groups := map[int64]string{}
	if grows, err := app.queries.ListTypeGroupNames(ctx, itemTypeIDs); err == nil {
		for _, row := range grows {
			groups[row.TypeID] = row.Name
		}
	}
	// Unified blueprint valuation notes for any blueprint-priced lines,
	// read once per render through GetBlueprintPrices.
	var bpPrices map[pricing.BlueprintKey]pricing.ItemPrice
	{
		var bpKeys []pricing.BlueprintKey
		for _, it := range items {
			switch it.PriceTier {
			case module.AppraisalTierCopyMedian,
				module.AppraisalTierCopyRunsEstimate,
				module.AppraisalTierResearchMedian,
				module.AppraisalTierBlueprintFormula:
				if k, ok := blueprintKeyForContractItem(it); ok {
					bpKeys = append(bpKeys, k)
				}
			}
		}
		if len(bpKeys) > 0 {
			var err error
			bpPrices, err = app.deps.GetBlueprintPrices(ctx, bpKeys)
			if err != nil {
				logging.Errorf("contract detail: blueprint prices %d: %v", contractID, err)
			}
		}
	}
	pricedWanted := 0
	for _, it := range items {
		line := app.detailLine(ctx, it, abyssal, bpPrices, groups)
		if it.IsIncluded {
			v.Offered = append(v.Offered, line)
		} else {
			v.Wanted = append(v.Wanted, line)
			if it.PriceTier != "" && it.PriceTier != module.AppraisalTierUnpriced {
				pricedWanted++
			}
		}
	}
	v.HasWanted = len(v.Wanted) > 0
	if c.PricedAt.Valid {
		v.AppraisedNote = "Appraised " + c.PricedAt.Time.Format("Jan 2, 3:04 PM")
		v.TierMix = tierMixLabel(c.TierMix)
		if c.TotalLines > 0 {
			v.OfferedValue = esi.FormatISK(c.OfferedValue)
		}
		if c.WantValue > 0 {
			v.WantValue = esi.FormatISK(c.WantValue)
		}
		if c.OfferedBuy.Valid && c.OfferedBuy.Float64 > 0 {
			v.OfferedBuy = esi.FormatISK(c.OfferedBuy.Float64)
		}
		if c.WantBuy.Valid && c.WantBuy.Float64 > 0 {
			v.WantBuy = esi.FormatISK(c.WantBuy.Float64)
		}
		if c.OfferedCost.Valid && c.OfferedCost.Float64 > 0 {
			v.OfferedCost = esi.FormatISK(c.OfferedCost.Float64)
		}
		var cov []string
		if c.TotalLines > 0 {
			cov = append(cov, fmt.Sprintf("offered side priced %d of %d lines", c.PricedLines, c.TotalLines))
		}
		if len(v.Wanted) > 0 {
			cov = append(cov, fmt.Sprintf("wanted side priced %d of %d lines", pricedWanted, len(v.Wanted)))
		}
		v.CoverageNote = strings.Join(cov, " · ")
		if c.DealRatio.Valid {
			pct := int(c.DealRatio.Float64*100 + 0.5)
			if pct > 100 {
				v.DealNote = fmt.Sprintf("Asking %d%% above what the items cost to buy now", pct-100)
			} else {
				v.DealNote = fmt.Sprintf("Asking %d%% of what the items cost to buy now", pct)
			}
			if c.DealRatio.Float64 <= DealMaxRatio {
				if pricing.IsStrongDealEvidence(c.DealEvidence) {
					v.IsDeal = true
				} else if note := dealEvidenceNote(c.DealEvidence); note != "" {
					v.IsEstimatedDeal = true
					v.DealEvidenceNote = note
				}
			}
		}
	}

	// Auction bids.
	if c.Type == "auction" {
		bids, err := app.queries.ListPublicContractBids(ctx, contractID)
		if err != nil {
			logging.Errorf("contract detail: bids %d: %v", contractID, err)
		}
		sort.Slice(bids, func(i, j int) bool {
			if bids[i].Amount != bids[j].Amount {
				return bids[i].Amount > bids[j].Amount
			}
			return bids[i].DateBid.After(bids[j].DateBid)
		})
		v.BidCount = int64(len(bids))
		for _, b := range bids {
			v.Bids = append(v.Bids, bidRow{
				Amount: esi.FormatISK(b.Amount),
				When:   b.DateBid.Format("Jan 2, 3:04 PM") + " (" + app.deps.AgeText(b.DateBid) + ")",
			})
		}
		if len(bids) > 0 {
			v.TopBid = esi.FormatISK(bids[0].Amount)
			v.TopBidNum = bids[0].Amount
			v.HasTopBid = true
		}
	}

	v.ViewInGame = app.viewInGameState(ctx)
	return v, true
}

// publicStructureSet looks up which of the given player structure IDs
// appear in public_structures in one batched read.
func (app *mod) publicStructureSet(ctx context.Context, ids ...int64) (map[int64]bool, bool) {
	seen := map[int64]bool{}
	var query []int64
	for _, id := range ids {
		if module.IsStructureID(id) && !seen[id] {
			seen[id] = true
			query = append(query, id)
		}
	}
	if len(query) == 0 {
		return nil, false
	}
	rows, err := app.queries.ListPublicStructureIDsIn(ctx, query)
	if err != nil {
		logging.Errorf("contracts: public structures lookup: %v", err)
		return nil, false
	}
	out := make(map[int64]bool, len(rows))
	for _, id := range rows {
		out[id] = true
	}
	return out, true
}

func structureNotice(startID, endID int64, isCourier bool, pub map[int64]bool, pubKnown bool) (isStruct, notPublic bool) {
	startStruct := module.IsStructureID(startID)
	endStruct := isCourier && module.IsStructureID(endID)
	isStruct = startStruct || endStruct
	if !isStruct || !pubKnown {
		return isStruct, false
	}
	notPublic = (startStruct && !pub[startID]) || (endStruct && !pub[endID])
	return isStruct, notPublic
}

func blueprintKeyForContractItem(it db.PubContractItem) (pricing.BlueprintKey, bool) {
	var me, te int16
	if it.MaterialEfficiency.Valid {
		me = int16(it.MaterialEfficiency.Int64)
	}
	if it.TimeEfficiency.Valid {
		te = int16(it.TimeEfficiency.Int64)
	}
	if it.IsBlueprintCopy {
		if !it.Runs.Valid || it.Runs.Int64 <= 0 {
			return pricing.BlueprintKey{}, false
		}
		return pricing.BlueprintKey{
			TypeID: int32(it.TypeID),
			IsCopy: true,
			Runs:   int32(min(it.Runs.Int64, math.MaxInt32)),
			ME:     me,
			TE:     te,
		}, true
	}
	if me > 0 || te > 0 {
		return pricing.BlueprintKey{
			TypeID: int32(it.TypeID),
			IsCopy: false,
			Runs:   0,
			ME:     me,
			TE:     te,
		}, true
	}
	return pricing.BlueprintKey{}, false
}

func (app *mod) detailLine(ctx context.Context, it db.PubContractItem, abyssal map[int64]db.AbyssalItem, bpPrices map[pricing.BlueprintKey]pricing.ItemPrice, groups map[int64]string) detailLine {
	line := detailLine{
		Name:   app.deps.TypeNameOrID(ctx, it.TypeID),
		TypeID: it.TypeID,
		Qty:    esi.FormatInt(it.Quantity),
		QtyNum: it.Quantity,
		Group:  groups[it.TypeID],
		Note:   blueprintNote(it),
	}
	line.Blueprint, line.BPCopy = it.MaterialEfficiency.Valid, it.IsBlueprintCopy
	if it.ItemID.Valid {
		line.ItemID = it.ItemID.Int64
	}
	if it.PriceTier != "" {
		line.Tier = it.PriceTier
		if it.LineValue.Valid {
			line.LineValueNum = it.LineValue.Float64
		}
		line.TierLabel = tierLabel(it.PriceTier)
		if it.UnitPrice.Valid {
			line.UnitPrice = esi.FormatISK(it.UnitPrice.Float64)
		}
		if it.LineValue.Valid {
			line.LineValue = esi.FormatISK(it.LineValue.Float64)
		}
		if it.PriceAsof.Valid && !it.PriceAsof.Time.IsZero() {
			line.TierNote = "as of " + app.deps.AgeText(it.PriceAsof.Time)
		}
		switch it.PriceTier {
		case module.AppraisalTierCopyMedian,
			module.AppraisalTierCopyRunsEstimate,
			module.AppraisalTierResearchMedian,
			module.AppraisalTierBlueprintFormula:
			if k, ok := blueprintKeyForContractItem(it); ok {
				if bp, ok := bpPrices[k]; ok && bp.Note != "" {
					if line.TierNote != "" {
						line.TierNote = bp.Note + " · " + line.TierNote
					} else {
						line.TierNote = bp.Note
					}
				}
			}
		case module.AppraisalTierEstimate:
			if basis := app.deps.EstimateBasis(ctx, it.TypeID); basis != "" {
				if line.TierNote != "" {
					line.TierNote = basis + " · " + line.TierNote
				} else {
					line.TierNote = basis
				}
			}
		}
	}
	if it.ItemID.Valid {
		if ab, ok := abyssal[it.ItemID.Int64]; ok {
			line.Abyssal = app.abyssalPanel(ctx, ab)
		}
	}
	if line.LineValue == "" && line.Abyssal == nil {
		if asks, ok := app.deps.AskEvidence(ctx, it.TypeID); ok {
			line.AskNote = asks.Note()
		}
	}
	return line
}

// abyssalPanel builds a mutated item's display from its
// stored row: every attribute its mutaplasmid rolled, with its value, the
// source module's base value, which way the roll went, and
// where the roll sits in the band its mutaplasmid could
// produce -- then the stored score and estimate with their
// spread, basis and cap, all computed by core's scoring pass
// and read here as they stand. The source module's own price
// rides along as context only.
func (app *mod) abyssalPanel(ctx context.Context, ab db.AbyssalItem) *abyssalPanel {
	panel := &abyssalPanel{
		SourceName:    app.deps.TypeNameOrID(ctx, ab.SourceTypeID),
		SourceTypeID:  ab.SourceTypeID,
		MutatorName:   app.deps.TypeNameOrID(ctx, ab.MutatorTypeID),
		MutatorTypeID: ab.MutatorTypeID,
	}
	// The rolls, derived figures and score through the shared model
	// (itemsheet.LoadRolled): only the attributes the mutaplasmid
	// moves, or for an item not yet scored the ones that differ from
	// its source module, each with its kind, base, change and band.
	rolled := itemsheet.LoadRolled(ctx, app.queries, []db.AbyssalItem{ab}, nil)[ab.ItemID]
	if rolled == nil {
		logging.Errorf("contract detail: abyssal attributes %d could not be read", ab.ItemID)
		return panel
	}
	rolled.SourceName, rolled.MutatorName = panel.SourceName, panel.MutatorName
	panel.Rolled = rolled
	if rolled.HasScore {
		panel.HasScore = true
		panel.ScoreText = rolled.ScoreText()
	}
	pcts := itemsheet.ParsePercentiles(ab.Percentiles)
	names := map[int64]db.ListSDEAttributeTypesByIDsRow{}
	if ab.CapAttributeID > 0 {
		if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, []int64{ab.CapAttributeID}); err == nil {
			for _, row := range rows {
				names[row.AttributeID] = row
			}
		}
	}
	if ab.ScoredAt.Valid {
		panel.ScoredNote = "Scored " + app.deps.AgeText(ab.ScoredAt.Time)
	}
	if ab.EstValue.Valid {
		panel.HasEstimate = true
		panel.Estimate = strings.TrimSuffix(formatShortISK(ab.EstValue.Float64), " ISK")
		if ab.EstLow.Valid {
			panel.EstLow = strings.TrimSuffix(formatShortISK(ab.EstLow.Float64), " ISK")
			panel.EstLowNum = ab.EstLow.Float64
		}
		if ab.EstHigh.Valid {
			panel.EstHigh = strings.TrimSuffix(formatShortISK(ab.EstHigh.Float64), " ISK")
			panel.EstHighNum = ab.EstHigh.Float64
		}
		panel.HasRange = ab.EstLow.Valid && ab.EstHigh.Valid
		switch ab.EstBasis {
		case "ladder":
			panel.BasisLabel = app.ladderBasisLabel(ctx, ab)
		case "corpus":
			if ab.EstScope == "module" {
				panel.BasisLabel = fmt.Sprintf("from %d current and recent listings of this module", ab.EstComps)
			} else {
				panel.BasisLabel = fmt.Sprintf("from %d current and recent listings of similar modules", ab.EstComps)
			}
		case "curve":
			panel.BasisLabel = "score curve (few listings)"
		case "prior":
			panel.BasisLabel = "the base module's price and the rolls alone"
		}
	} else if ab.Score.Valid {
		panel.NoEstimate = "No estimate: the base module has no price of its own and too few listings of its kind exist to price the rolls against, so this item shows its rolls and score without an ISK figure rather than a guess."
	} else if len(pcts) > 0 {
		panel.NoEstimate = "Not scored: this family has no scoring weights yet, so the item shows its rolls and where each one sits in its range, with no score and no ISK figure."
	}
	if ab.CapAttributeID > 0 {
		name := ""
		if at, ok := names[ab.CapAttributeID]; ok {
			name = at.Name
		}
		name = capAttrDisplayName(ab.CapAttributeID, name)
		if ab.CapKind == "fitting" {
			panel.CapNote = fmt.Sprintf("Held back by: %s. A fitting cost that far above the base module's makes the module hard to fit at all, so the score and the estimate are capped no matter how well the rest rolled.", name)
		} else {
			panel.CapNote = fmt.Sprintf("Held back by: %s. That roll is one this module is bought for, and it landed near the bottom of its range, so the score and the estimate are capped no matter how well the rest rolled.", name)
		}
	}
	if ab.RecreationCost.Valid && ab.RecreationAttempts.Valid {
		panel.Recreation = fmt.Sprintf("Rolling another this good takes about %s attempts on average on the cheapest base and mutaplasmid -- around %s ISK at current prices, after reselling the misses.",
			formatAttempts(ab.RecreationAttempts.Float64), esi.FormatISK(ab.RecreationCost.Float64))
	}
	if ab.EstValue.Valid && ab.Family != "" {
		panel.Accuracy = app.abyssalAccuracyNote(ctx, ab.Family)
	}
	// Source context: what the unmutated module prices at
	// through the same house order. Display only.
	if res, err := app.deps.AppraiseLines(ctx, []module.AppraisalLine{
		{TypeID: ab.SourceTypeID, Quantity: 1, Included: true},
	}); err == nil && len(res.Lines) == 1 && res.Lines[0].Priced {
		panel.ContextPrice = esi.FormatISK(res.Lines[0].UnitPrice)
		panel.ContextTier = tierLabel(res.Lines[0].Tier)
	}
	return panel
}

// ladderBasisLabel words a ladder estimate: where the item sits
// among its family's ordinary modules, by name, and the market
// factor when listings moved it.
func (app *mod) ladderBasisLabel(ctx context.Context, ab db.AbyssalItem) string {
	name := func(id int64) string { return app.deps.TypeNameOrID(ctx, id) }
	var out string
	switch {
	case ab.EstScope == "between" && ab.LadderLoTypeID > 0 && ab.LadderHiTypeID == -1:
		// The perfect-roll rung (abyssal.go, abyssalPerfectRungID).
		out = fmt.Sprintf("past %s, the strongest ordinary module of its kind, priced toward what a perfect roll would cost to make", name(ab.LadderLoTypeID))
	case ab.EstScope == "between" && ab.LadderLoTypeID > 0 && ab.LadderHiTypeID > 0:
		out = fmt.Sprintf("placed between %s and %s on the ladder of ordinary modules", name(ab.LadderLoTypeID), name(ab.LadderHiTypeID))
	case ab.EstScope == "above" && ab.LadderLoTypeID > 0:
		out = fmt.Sprintf("above %s, the strongest ordinary module of its kind", name(ab.LadderLoTypeID))
	case ab.EstScope == "below" && ab.LadderHiTypeID > 0:
		out = fmt.Sprintf("below %s, the weakest ordinary module of its kind", name(ab.LadderHiTypeID))
	case ab.LadderLoTypeID > 0 || ab.LadderHiTypeID > 0:
		id := ab.LadderLoTypeID
		if id == 0 {
			id = ab.LadderHiTypeID
		}
		out = fmt.Sprintf("measured against %s, the only priced module of its kind", name(id))
	default:
		out = "placed on the ladder of ordinary modules"
	}
	switch {
	case ab.MarketBasis == "learned":
		out += fmt.Sprintf("; a correction learned from this kind's clean listings and sales adjusts it ×%.2f", ab.MarketCalib)
	case math.Abs(ab.MarketCalib-1) >= 0.01:
		out += fmt.Sprintf("; clean contract listings adjust it ×%.2f", ab.MarketCalib)
	}
	return out
}

// abyssalAccuracyNote words a family's backtest: how far off the
// estimate typically was on newer listings it never saw, or that
// the family is still too thin to test.
func (app *mod) abyssalAccuracyNote(ctx context.Context, family string) string {
	fit, err := app.queries.GetAbyssalFamilyFit(ctx, family)
	if err != nil {
		return ""
	}
	sales := ""
	if fit.SalesN > 0 {
		sales = fmt.Sprintf(", %d of them confirmed sales", fit.SalesN)
	}
	if !fit.MaeLadder.Valid {
		return fmt.Sprintf("Accuracy not yet measured: %d clean listings of this kind so far%s. The figure rests on the ladder alone until there are enough to test it on.", fit.Comps, sales)
	}
	mae := fit.MaeLadder.Float64
	how := "ladder and market factor"
	if fit.UseModel && fit.MaeModel.Valid {
		mae, how = fit.MaeModel.Float64, "learned correction"
	}
	return fmt.Sprintf("Tested on the %d newest of %d clean listings of this kind%s, priced without them: the %s was typically within ±%d%%.",
		fit.HoldoutN, fit.Comps, sales, how, int((math.Exp(mae)-1)*100+0.5))
}

// formatAttempts words an expected-attempts figure:
// whole numbers once they are big, one decimal while small.
func formatAttempts(v float64) string {
	if v >= 100 {
		return esi.FormatInt(int64(v + 0.5))
	}
	if v >= 10 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

// formatAttrValue renders a dogma attribute value compactly:
// integers whole, fractions to two places.
func formatAttrValue(v float64) string {
	if v == float64(int64(v)) {
		return esi.FormatInt(int64(v))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}

// viewInGameState works out what the detail page's View in
// game control should say for this reader: hidden signed out,
// live when one of their characters holds the scope, and an
// honest sign-in-again note when every grant predates it --
// never a button that silently does nothing.
func (app *mod) viewInGameState(ctx context.Context) viewInGameState {
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		return viewInGameState{}
	}
	state := viewInGameState{Visible: true}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil || len(chars) == 0 {
		state.Note = "Link a character to open contracts in the game client."
		return state
	}
	for _, ch := range chars {
		if module.CharacterHasScope(ch, openWindowScope) {
			state.Enabled = true
			return state
		}
	}
	state.Note = "Your characters were linked before EveSynapse could open contracts in the game."
	state.Relink = app.deps.RelinkURL("contracts", chars[0].CharacterID)
	return state
}

// handleOpenContractInGame posts ESI's open-window call for
// the contract as one of the reader's characters holding the
// scope (the session character when it qualifies, else the
// first that does). A reader whose grants all predate the
// scope gets the sign-in-again flash, never a silent failure.
func (app *mod) handleOpenContractInGame(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	detailURL := "/contracts/search/"
	id, err := strconv.ParseInt(chi.URLParam(r, "contractID"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, detailURL, http.StatusSeeOther)
		return
	}
	detailURL = fmt.Sprintf("/contracts/search/%d/", id)
	userID := app.deps.UserID(ctx)
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("openwindow: characters for user %d: %v", userID, err)
		app.deps.FlashBack(w, r, "That did not go through. Please try again.")
		return
	}
	var chosen *db.Character
	sessionID := app.deps.SessionCharacterID(ctx)
	for i := range chars {
		if module.CharacterHasScope(chars[i], openWindowScope) {
			if chars[i].CharacterID == sessionID {
				chosen = &chars[i]
				break
			}
			if chosen == nil {
				chosen = &chars[i]
			}
		}
	}
	if chosen == nil {
		app.deps.FlashBack(w, r, "None of your linked characters can open contracts in the game yet. Sign in again to grant EveSynapse permission to open windows in your game client.")
		http.Redirect(w, r, detailURL, http.StatusSeeOther)
		return
	}
	token, err := app.deps.AccessToken(ctx, *chosen)
	if err != nil {
		logging.Errorf("openwindow: token for character %d: %v", chosen.CharacterID, err)
		app.deps.FlashBack(w, r, "That did not go through. Please try again.")
		return
	}
	path := fmt.Sprintf("/ui/openwindow/contract/?contract_id=%d", id)
	if err := app.deps.PostESINoContent(ctx, token, path, nil); err != nil {
		var se *esi.StatusError
		if errors.As(err, &se) && se.Code == http.StatusForbidden {
			app.deps.FlashBack(w, r, "The game says this character cannot open windows for EveSynapse. Sign in again to grant that permission.")
		} else {
			logging.Errorf("openwindow: contract %d as %d: %v", id, chosen.CharacterID, err)
			app.deps.FlashBack(w, r, "The game did not answer. The contract was not opened.")
		}
		http.Redirect(w, r, detailURL, http.StatusSeeOther)
		return
	}
	app.deps.FlashBack(w, r, "Opening that contract in your game client now.")
	http.Redirect(w, r, detailURL, http.StatusSeeOther)
}
