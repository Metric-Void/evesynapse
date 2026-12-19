// Package industryfac resolves the structures the industry planners
// and Profit Analysis run jobs in: the pilot's saved refineries and
// engineering complexes (user_industry_facilities), their
// corporation's refineries and engineering complexes, and the
// built-in refinery presets with the median reaction cost index. The
// Reactions tools, the Build Planner, My Structures and Profit share
// it, so a structure reads the same everywhere.
package industryfac

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
)

// Engineering complex hulls (SDE type IDs).
const (
	RaitaruTypeID int64 = 35825
	AzbelTypeID   int64 = 35826
	SotiyoTypeID  int64 = 35827
)

// IsRefinery reports whether hull is a refinery (Athanor or Tatara).
func IsRefinery(hull int64) bool {
	return hull == reactionplan.AthanorTypeID || hull == reactionplan.TataraTypeID
}

// IsComplex reports whether hull is an engineering complex
// (Raitaru, Azbel or Sotiyo).
func IsComplex(hull int64) bool {
	return hull == RaitaruTypeID || hull == AzbelTypeID || hull == SotiyoTypeID
}

// HullName names a refinery or engineering complex hull.
func HullName(hull int64) string {
	switch hull {
	case RaitaruTypeID:
		return "Raitaru"
	case AzbelTypeID:
		return "Azbel"
	case SotiyoTypeID:
		return "Sotiyo"
	default:
		return reactionplan.HullName(hull)
	}
}

// ManufacturingSecMult is the SDE security multiplier for Standup
// manufacturing rigs (attributes 2355/2356/2357).
func ManufacturingSecMult(band reactionplan.Band) float64 {
	switch band {
	case reactionplan.Null, reactionplan.WH:
		return 2.1
	case reactionplan.Low:
		return 1.9
	default:
		return 1.0
	}
}

// ManufacturingFactors returns the effective material, time and job
// cost multipliers for an engineering complex hull and its rig tiers
// in a security band (matching EVE's SDE role bonuses and rig
// security scaling). Non-complex hulls return 1, 1, 1.
func ManufacturingFactors(hull int64, me, te reactionplan.RigTier, band reactionplan.Band) (matFactor, timeFactor, costFactor float64) {
	switch hull {
	case RaitaruTypeID:
		matFactor, timeFactor, costFactor = 0.99, 0.85, 0.97
	case AzbelTypeID:
		matFactor, timeFactor, costFactor = 0.99, 0.80, 0.96
	case SotiyoTypeID:
		matFactor, timeFactor, costFactor = 0.99, 0.70, 0.95
	default:
		return 1, 1, 1
	}
	sec := ManufacturingSecMult(band)
	matFactor *= 1 - me.MaterialBonus()*sec
	timeFactor *= 1 - te.TimeBonus()*sec
	return matFactor, timeFactor, costFactor
}

// MaterialBonusPct is the effective material reduction percentage
// (0 to 50) for a refinery or engineering complex with the given ME
// rig in a security band. Used by My Structures and Profit Analysis.
func MaterialBonusPct(hull int64, me reactionplan.RigTier, band reactionplan.Band) float64 {
	if IsRefinery(hull) {
		f := reactionplan.Facility{Hull: hull, MERig: me, Band: band}
		return (1 - f.MaterialFactor()) * 100
	}
	if IsComplex(hull) {
		mat, _, _ := ManufacturingFactors(hull, me, reactionplan.RigNone, band)
		return (1 - mat) * 100
	}
	return 0
}

// Groups of facility options, in the order pickers list them.
const (
	GroupSaved         = "Saved"
	GroupCorp          = "Corp refineries"
	GroupCorpComplexes = "Corp complexes"
	GroupPresets       = "Presets"
)

// Option is one structure a planner or ledger can run jobs in.
type Option struct {
	Key         string // s:<saved id>, c:<structure id>, p:<preset key>
	Group       string
	Activity    string // "reaction" or "manufacturing"
	Name        string // the structure's own name, or the preset's label
	Label       string // Name plus a tag: "(default)", "(corp, no rigs)"
	Fac         reactionplan.Facility
	SystemID    int64
	System      string
	SCIKnown    bool
	SCINote     string
	SCIOverride sql.NullFloat64
	Default     bool // the pilot's saved default
	RigsKnown   bool // false for a corp structure whose rigs are not on file
	Warn        string
	SavedID     int64  // saved user_industry_facilities.id
	StructureID int64  // ESI location ID when this user facility is mapped
	RigFitMode  string // "legacy" (tier estimates) or "exact" (slot IDs)
	ExactFit    bool
}

// Medians: the median reaction cost index per security band over the
// systems that run reactions, read once an hour per application.
type medianEntry struct {
	at time.Time
	m  map[reactionplan.Band]float64
}

var (
	medianMu    sync.Mutex
	medianCache = map[module.Deps]medianEntry{}
)

// Medians returns the cached reaction cost index medians.
func Medians(ctx context.Context, deps module.Deps) map[reactionplan.Band]float64 {
	medianMu.Lock()
	defer medianMu.Unlock()
	cached, ok := medianCache[deps]
	if ok && time.Since(cached.at) < time.Hour {
		return cached.m
	}
	rows, err := deps.DB().ListReactionCostIndexMedians(ctx)
	if err != nil {
		logging.Errorf("industryfac: reaction cost index medians: %v", err)
		if ok {
			return cached.m
		}
		return map[reactionplan.Band]float64{}
	}
	out := make(map[reactionplan.Band]float64, len(rows))
	for _, r := range rows {
		out[reactionplan.ParseBand(r.Band)] = r.Median
	}
	medianCache[deps] = medianEntry{at: time.Now(), m: out}
	return out
}

const systemTTL = 15 * time.Minute

type sysCacheKey struct {
	deps     module.Deps
	systemID int64
	activity string
}

type sysCacheEntry struct {
	at       time.Time
	name     string
	band     reactionplan.Band
	sci      float64
	sciKnown bool
}

var (
	sysMu    sync.Mutex
	sysCache = map[sysCacheKey]sysCacheEntry{}
)

func lookupSystem(ctx context.Context, deps module.Deps, systemID int64, activity string) sysCacheEntry {
	if activity == "" {
		activity = "reaction"
	}
	key := sysCacheKey{deps: deps, systemID: systemID, activity: activity}
	sysMu.Lock()
	if e, ok := sysCache[key]; ok && time.Since(e.at) < systemTTL {
		sysMu.Unlock()
		return e
	}
	sysMu.Unlock()

	e := sysCacheEntry{
		at:   time.Now(),
		name: "System " + strconv.FormatInt(systemID, 10),
		band: reactionplan.BandOf(0, reactionplan.IsWormholeSystem(systemID)),
	}
	q := deps.DB()
	if sys, err := q.GetSDESystem(ctx, systemID); err == nil {
		e.name = sys.Name
		e.band = reactionplan.BandOf(sys.Security, reactionplan.IsWormholeSystem(systemID))
	}
	if row, err := q.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{SolarSystemID: systemID, Activity: activity}); err == nil {
		e.sci, e.sciKnown = row.CostIndex, true
	}

	sysMu.Lock()
	if len(sysCache) > 512 {
		cutoff := time.Now().Add(-systemTTL)
		for k, v := range sysCache {
			if v.at.Before(cutoff) {
				delete(sysCache, k)
			}
		}
	}
	sysCache[key] = e
	sysMu.Unlock()
	return e
}

// System fills a facility's band and reaction cost index from its
// system; override (a percent) stands in for the index.
func System(ctx context.Context, deps module.Deps, systemID int64, f reactionplan.Facility, override sql.NullFloat64) Option {
	return SystemForActivity(ctx, deps, systemID, "reaction", f, override)
}

// SystemForActivity fills a facility's band and cost index for
// activity ("reaction" or "manufacturing") from its system; override
// (a percent) stands in for the index.
func SystemForActivity(ctx context.Context, deps module.Deps, systemID int64, activity string, f reactionplan.Facility, override sql.NullFloat64) Option {
	e := lookupSystem(ctx, deps, systemID, activity)
	o := Option{SystemID: systemID, System: e.name, Activity: activity, SCIOverride: override, RigsKnown: true}
	f.Band = e.band
	if override.Valid {
		f.SCI, o.SCIKnown, o.SCINote = override.Float64/100, true, "entered by you"
	} else if e.sciKnown {
		f.SCI, o.SCIKnown, o.SCINote = e.sci, true, o.System+" from ESI"
	}
	if activity == "reaction" {
		if err := f.Validate(); err != nil {
			o.Warn = err.Error()
		}
	}
	o.Fac = f
	return o
}

// Saved lists a pilot's saved structures for one activity
// ("reaction" or "manufacturing"), defaults first.
func Saved(ctx context.Context, deps module.Deps, userID int64, activity string) []db.UserIndustryFacility {
	if userID == 0 {
		return nil
	}
	rows, err := deps.DB().ListUserIndustryFacilities(ctx, userID)
	if err != nil {
		logging.Errorf("industryfac: saved structures for user %d: %v", userID, err)
		return nil
	}
	var out []db.UserIndustryFacility
	for _, r := range rows {
		if r.Activity == activity {
			out = append(out, r)
		}
	}
	return out
}

// Refineries lists the legacy tier refineries a pilot can pick: their saved
// user-defined facilities, then the presets. Saved exact refineries are
// omitted so tier-only consumers (such as the Home widget) never flatten
// them; use ProductRefineries where product-specific factors are resolved.
// Detected corporation structures are separate read-only observations used
// only as ESI location mappings.
func Refineries(ctx context.Context, deps module.Deps, userID int64, characterIDs []int64) []Option {
	return refineries(ctx, deps, userID, characterIDs, false)
}

// ProductRefineries lists the same refineries as Refineries plus saved exact
// refineries, in one saved read. Exact options carry their saved ID and
// neutral tier fields; consumers must resolve product-specific factors per
// product with ResolveEligibleExact instead of reading the tier fields.
func ProductRefineries(ctx context.Context, deps module.Deps, userID int64, characterIDs []int64) []Option {
	return refineries(ctx, deps, userID, characterIDs, true)
}

func refineries(ctx context.Context, deps module.Deps, userID int64, characterIDs []int64, includeExact bool) []Option {
	var out []Option
	seen := map[int64]bool{}
	for _, r := range Saved(ctx, deps, userID, "reaction") {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		exact := r.RigFitMode == "exact"
		if exact && !includeExact {
			continue
		}
		meRig, teRig := reactionplan.ParseRig(r.MeRig), reactionplan.ParseRig(r.TeRig)
		if exact {
			// Exact rig slots must never be presented as legacy ME/TE tiers.
			meRig, teRig = reactionplan.RigNone, reactionplan.RigNone
		}
		f := reactionplan.Facility{Hull: r.HullTypeID, MERig: meRig, TERig: teRig, Tax: r.FacilityTaxPct / 100}
		o := SystemForActivity(ctx, deps, r.SystemID, "reaction", f, r.SciOverridePct)
		o.Key, o.Group, o.Name, o.Label, o.Default = "s:"+strconv.FormatInt(r.ID, 10), GroupSaved, r.Name, r.Name, r.IsDefault
		o.SavedID = r.ID
		o.RigFitMode = r.RigFitMode
		o.ExactFit = exact
		if r.StructureID.Valid {
			o.StructureID = r.StructureID.Int64
		}
		if exact {
			o.Label += " (exact rig fit)"
		}
		if r.IsDefault {
			o.Label += " (default)"
		}
		out = append(out, o)
	}
	med := Medians(ctx, deps)
	for _, ps := range reactionplan.Presets {
		o := Option{Key: "p:" + ps.Key, Group: GroupPresets, Activity: "reaction", Name: ps.Label(), Label: ps.Label(), Fac: ps.Facility(), RigsKnown: true}
		m, ok := med[ps.Band]
		if !ok {
			m, ok = med[reactionplan.Null]
		}
		if ok {
			o.Fac.SCI, o.SCIKnown = m, true
			o.SCINote = "median " + ps.Band.Label() + " system with reaction jobs"
		}
		out = append(out, o)
	}
	return out
}

// Complexes lists the engineering complexes a pilot can pick for
// manufacturing: their saved user-defined facilities only. Detected
// corporation structures are separate read-only ESI observations.
func Complexes(ctx context.Context, deps module.Deps, userID int64, characterIDs []int64) []Option {
	var out []Option
	for _, r := range Saved(ctx, deps, userID, "manufacturing") {
		f := reactionplan.Facility{Hull: r.HullTypeID, MERig: reactionplan.ParseRig(r.MeRig), TERig: reactionplan.ParseRig(r.TeRig), Tax: r.FacilityTaxPct / 100}
		o := SystemForActivity(ctx, deps, r.SystemID, "manufacturing", f, r.SciOverridePct)
		o.Key, o.Group, o.Name, o.Label, o.Default = "s:"+strconv.FormatInt(r.ID, 10), GroupSaved, r.Name, r.Name, r.IsDefault
		o.SavedID = r.ID
		o.RigFitMode = r.RigFitMode
		o.ExactFit = r.RigFitMode == "exact"
		if r.StructureID.Valid {
			o.StructureID = r.StructureID.Int64
		}
		if r.IsDefault {
			o.Label += " (default)"
		}
		out = append(out, o)
	}
	return out
}

// CorpRefineries reads the characters' corporation structures for
// refineries with a reaction service online. Its rigs are observation data
// only and must never be copied into a user-defined facility mapping.
func CorpRefineries(ctx context.Context, deps module.Deps, characterIDs []int64) []Option {
	return corpStructures(ctx, deps, characterIDs, "reaction")
}

// CorpComplexes reads the characters' corporation structures for
// engineering complexes with a manufacturing service online. Its rigs are
// observation data only and must not be copied into a user-defined facility.
func CorpComplexes(ctx context.Context, deps module.Deps, characterIDs []int64) []Option {
	return corpStructures(ctx, deps, characterIDs, "manufacturing")
}

func corpStructures(ctx context.Context, deps module.Deps, characterIDs []int64, activity string) []Option {
	var out []Option
	var ids []int64
	seen := map[int64]bool{}
	group := GroupCorp
	if activity == "manufacturing" {
		group = GroupCorpComplexes
	}
	for _, id := range characterIDs {
		var structs esi.CorpStructures
		if !deps.LoadCorpSnapshot(ctx, id, esi.SnapCorpStructures, &structs) {
			continue
		}
		for _, s := range structs {
			if seen[s.StructureID] {
				continue
			}
			if activity == "reaction" {
				if !IsRefinery(s.TypeID) || !reactorOnline(s) {
					continue
				}
			} else {
				if !IsComplex(s.TypeID) || !manufacturingOnline(s) {
					continue
				}
			}
			seen[s.StructureID] = true
			ids = append(ids, s.StructureID)
			o := SystemForActivity(ctx, deps, s.SystemID, activity, reactionplan.Facility{Hull: s.TypeID}, sql.NullFloat64{})
			o.Key, o.Group, o.StructureID = "c:"+strconv.FormatInt(s.StructureID, 10), group, s.StructureID
			o.Name = s.Name
			if o.Name == "" {
				o.Name = HullName(s.TypeID) + " in " + o.System
			}
			o.RigsKnown = false
			o.Label = o.Name + " (corp, no rigs)"
			out = append(out, o)
		}
	}
	if len(ids) > 0 {
		if rows, err := deps.DB().ListCorpStructureRigs(ctx, ids); err == nil {
			byID := make(map[int64]db.CorpStructureRig, len(rows))
			for _, r := range rows {
				byID[r.StructureID] = r
			}
			for i := range out {
				r, ok := byID[out[i].StructureID]
				if !ok || !r.RigsKnown {
					continue
				}
				out[i].Fac.MERig = reactionplan.ParseRig(r.MeRig)
				out[i].Fac.TERig = reactionplan.ParseRig(r.TeRig)
				out[i].RigsKnown = true
				out[i].Label = out[i].Name + " (corp, " + CorpRigNote(out[i].Fac.MERig, out[i].Fac.TERig) + ")"
			}
		}
	}
	return out
}

// CorpRigNote formats a detected ME/TE rig pair for dropdown labels.
func CorpRigNote(me, te reactionplan.RigTier) string {
	lbl := func(t reactionplan.RigTier) string {
		switch t {
		case reactionplan.RigT2:
			return "T2"
		case reactionplan.RigT1:
			return "T1"
		default:
			return "none"
		}
	}
	switch {
	case me == reactionplan.RigNone && te == reactionplan.RigNone:
		return "unrigged"
	case me == te:
		return lbl(me) + " rigs"
	case me == reactionplan.RigNone:
		return lbl(te) + " TE"
	case te == reactionplan.RigNone:
		return lbl(me) + " ME"
	default:
		return lbl(me) + " ME / " + lbl(te) + " TE"
	}
}

// reactorOnline reports whether a corp structure has a reaction
// service online.
func reactorOnline(s esi.CorpStructure) bool {
	for _, sv := range s.Services {
		if strings.Contains(strings.ToLower(sv.Name), "reaction") && strings.EqualFold(sv.State, "online") {
			return true
		}
	}
	return false
}

// manufacturingOnline reports whether a corp structure has a
// manufacturing service online.
func manufacturingOnline(s esi.CorpStructure) bool {
	for _, sv := range s.Services {
		if strings.Contains(strings.ToLower(sv.Name), "manufacturing") && strings.EqualFold(sv.State, "online") {
			return true
		}
	}
	return false
}

// Pick returns the index of the option keyed key, else the default:
// the saved default, then any saved refinery, then a corp refinery
// whose rigs are on file, then the first preset. A corp refinery
// without its rigs is never the default: it would read as unrigged.
func Pick(opts []Option, key string) int {
	key = strings.TrimSpace(key)
	for i, o := range opts {
		if key != "" && o.Key == key {
			return i
		}
	}
	for i, o := range opts {
		if o.Default {
			return i
		}
	}
	for i, o := range opts {
		if o.Group == GroupSaved || ((o.Group == GroupCorp || o.Group == GroupCorpComplexes) && o.RigsKnown) {
			return i
		}
	}
	for i, o := range opts {
		if o.Key == "p:"+reactionplan.Presets[0].Key {
			return i
		}
	}
	return len(opts) - 1
}
