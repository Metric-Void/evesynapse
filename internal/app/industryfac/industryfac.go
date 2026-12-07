// Package industryfac resolves the structures the industry planners
// run jobs in: the pilot's saved refineries and engineering complexes
// (user_industry_facilities), their corporation's refineries, and the
// built-in refinery presets with the median reaction cost index. The
// Reactions tools and the Build Planner share it, so a structure reads
// the same in both.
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

// Groups of refinery options, in the order pickers list them.
const (
	GroupSaved   = "Saved"
	GroupCorp    = "Corp refineries"
	GroupPresets = "Presets"
)

// Option is one refinery a planner can run reactions in.
type Option struct {
	Key         string // s:<saved id>, c:<structure id>, p:<preset key>
	Group       string
	Name        string // the structure's own name, or the preset's label
	Label       string // Name plus a tag: "(default)", "(corp, no rigs)"
	Fac         reactionplan.Facility
	System      string
	SCIKnown    bool
	SCINote     string
	Default     bool // the pilot's saved default
	RigsKnown   bool // false for a corp refinery whose rigs are not on file
	Warn        string
	StructureID int64 // corp refineries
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

func lookupSystem(ctx context.Context, deps module.Deps, systemID int64) sysCacheEntry {
	key := sysCacheKey{deps: deps, systemID: systemID}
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
	if row, err := q.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{SolarSystemID: systemID, Activity: "reaction"}); err == nil {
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
	e := lookupSystem(ctx, deps, systemID)
	o := Option{System: e.name, RigsKnown: true}
	f.Band = e.band
	if override.Valid {
		f.SCI, o.SCIKnown, o.SCINote = override.Float64/100, true, "entered by you"
	} else if e.sciKnown {
		f.SCI, o.SCIKnown, o.SCINote = e.sci, true, o.System+" from ESI"
	}
	if err := f.Validate(); err != nil {
		o.Warn = err.Error()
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

// Refineries lists the refineries a pilot can pick: their saved ones,
// their characters' corporation refineries with a reactor online, then
// the presets.
func Refineries(ctx context.Context, deps module.Deps, userID int64, characterIDs []int64) []Option {
	var out []Option
	for _, r := range Saved(ctx, deps, userID, "reaction") {
		f := reactionplan.Facility{Hull: r.HullTypeID, MERig: reactionplan.ParseRig(r.MeRig), TERig: reactionplan.ParseRig(r.TeRig), Tax: r.FacilityTaxPct / 100}
		o := System(ctx, deps, r.SystemID, f, r.SciOverridePct)
		o.Key, o.Group, o.Name, o.Label, o.Default = "s:"+strconv.FormatInt(r.ID, 10), GroupSaved, r.Name, r.Name, r.IsDefault
		if r.IsDefault {
			o.Label += " (default)"
		}
		out = append(out, o)
	}
	out = append(out, corpRefineries(ctx, deps, characterIDs)...)
	med := Medians(ctx, deps)
	for _, ps := range reactionplan.Presets {
		o := Option{Key: "p:" + ps.Key, Group: GroupPresets, Name: ps.Label(), Label: ps.Label(), Fac: ps.Facility(), RigsKnown: true}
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

// corpRefineries reads the characters' corporation structures for
// refineries with a reaction service online. ESI's structure list
// has no fittings, so their rigs are not on file.
func corpRefineries(ctx context.Context, deps module.Deps, characterIDs []int64) []Option {
	var out []Option
	var ids []int64
	seen := map[int64]bool{}
	for _, id := range characterIDs {
		var structs esi.CorpStructures
		if !deps.LoadCorpSnapshot(ctx, id, esi.SnapCorpStructures, &structs) {
			continue
		}
		for _, s := range structs {
			if seen[s.StructureID] || (s.TypeID != reactionplan.AthanorTypeID && s.TypeID != reactionplan.TataraTypeID) || !reactorOnline(s) {
				continue
			}
			seen[s.StructureID] = true
			ids = append(ids, s.StructureID)
			o := System(ctx, deps, s.SystemID, reactionplan.Facility{Hull: s.TypeID}, sql.NullFloat64{})
			o.Key, o.Group, o.StructureID = "c:"+strconv.FormatInt(s.StructureID, 10), GroupCorp, s.StructureID
			o.Name = s.Name
			if o.Name == "" {
				o.Name = reactionplan.HullName(s.TypeID) + " in " + o.System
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
				out[i].Label = out[i].Name + " (corp, " + corpRigNote(out[i].Fac.MERig, out[i].Fac.TERig) + ")"
			}
		}
	}
	return out
}

func corpRigNote(me, te reactionplan.RigTier) string {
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
		if o.Group == GroupSaved || (o.Group == GroupCorp && o.RigsKnown) {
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
