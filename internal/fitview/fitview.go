package fitview

import (
	"cmp"
	"context"
	"fmt"
	json "github.com/goccy/go-json"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fit"
	"evesynapse/internal/holo"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Fitting simulator UI: the editor on the Fittings page.
//
// The browser keeps a small fit document (ship, item lines, charge
// choices) and posts it to /fittings/simulate/ on every change; the
// server runs the dogma engine (the fit package) over local SDE rows
// and returns the whole workbench as an HTML fragment. Everything
// here reads local tables and snapshots only -- no handler in this
// file ever reaches the network, and the tests pin that with the
// counting transport.
//
// Slot families come from the fitted type's slot effect, the same
// IDs the engine keys on (dgmEffects, verified against the live
// dump): 11 loPower, 12 hiPower, 13 medPower, 2663 rigSlot,
// 3772 subSystem. Drones carry no slot effect; they are the types
// with a drone bandwidth draw. Anything else in a fit document is
// cargo: listed, never simulated.
// ---------------------------------------------------------------------------

// fitSlotFamily names, in editor display order.
const (
	FitFamilyHigh      = "high"
	FitFamilyMedium    = "medium"
	FitFamilyLow       = "low"
	FitFamilyRig       = "rig"
	FitFamilySubsystem = "subsystem"
	FitFamilyDrone     = "drone"
	FitFamilyFighter   = "fighter"
	FitFamilyCargo     = "cargo"
)

// FitSlotEffectByFamily maps picker families to their slot effect.
var FitSlotEffectByFamily = map[string]int64{
	FitFamilyHigh:      fit.EffectHiPower,
	FitFamilyMedium:    fit.EffectMedPower,
	FitFamilyLow:       fit.EffectLoPower,
	FitFamilyRig:       fit.EffectRigSlot,
	FitFamilySubsystem: fit.EffectSubsystemSlot,
}

// Dogma attributes the charge picker reads off a weapon: the five
// charge-group slots and the charge size (dgmAttributeTypes,
// verified against the live dump).
var FitChargeGroupAttrs = []int64{604, 605, 606, 609, 610}

const FitAttrChargeSize = 128

// FitDocItem is one line of a fit document. States carries one
// module state per instance ("", online/active/offline/
// overheated; "" resolves to the type default); len(States) should
// match Qty and is normalized by SanitizeFitDoc.
type FitDocItem struct {
	TypeID int64    `json:"typeId"`
	Qty    int      `json:"qty"`
	States []string `json:"states,omitempty"`
	// Charges is each fitted instance's own loaded charge, in the
	// order States uses; 0 (or a missing entry) loads the type's
	// charge from FitDoc.Charges. Empty while every instance loads
	// the type's charge.
	Charges []int64 `json:"charges,omitempty"`
	// Cargo carries a module, rig, drone or the like in the cargo
	// hold instead of on the hull (a refit set). Items that only
	// ever sit in cargo leave it false.
	Cargo bool `json:"cargo,omitempty"`
	// Active is how many drones of this line are deployed in space
	// (nil = automatic; 0 = recalled to bay).
	Active *int `json:"active,omitempty"`
	// AbilitiesOn and AbilitiesOff switch a fighter line's
	// abilities away from the type's defaults (damage and
	// electronic warfare on, movement off). Empty on anything else.
	AbilitiesOn  []string `json:"abilitiesOn,omitempty"`
	AbilitiesOff []string `json:"abilitiesOff,omitempty"`
	// Blueprint carries copy or research facts parsed from an
	// EFT cargo line annotation (e.g. [BPC, ME 2, TE 4, 4 runs]).
	Blueprint *FitBlueprintFacts `json:"blueprint,omitempty"`
	// AbyssalBase marks a line resolved by stripping a mutaplasmid
	// prefix so callers know its rolls were not read.
	AbyssalBase bool `json:"abyssalBase,omitempty"`
}

// FitBlueprintFacts holds optional blueprint copy or research
// annotations parsed from an EFT cargo line.
type FitBlueprintFacts struct {
	Copy    bool  `json:"copy,omitempty"`
	HasME   bool  `json:"hasMe,omitempty"`
	ME      int64 `json:"me,omitempty"`
	HasTE   bool  `json:"hasTe,omitempty"`
	TE      int64 `json:"te,omitempty"`
	HasRuns bool  `json:"hasRuns,omitempty"`
	Runs    int64 `json:"runs,omitempty"`
}

// FamilyIn is the line's editor family given the types' natural
// families: cargo for a line carried in the hold, else its type's.
func (it FitDocItem) FamilyIn(familyOf map[int64]string) string {
	if it.Cargo {
		return FitFamilyCargo
	}
	return familyOf[it.TypeID]
}

// fitDocLineKey is what makes two lines the same line: the type and
// whether it rides in cargo.
type fitDocLineKey struct {
	typeID      int64
	cargo       bool
	abyssalBase bool
	hasBP       bool
	bp          FitBlueprintFacts
}

// FitDoc is one fitting: the editor's working state and the
// stored shape of a local fitting (local_fittings.items_json).
type FitDoc struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	ShipTypeID  int64           `json:"shipTypeId"`
	Items       []FitDocItem    `json:"items"`
	Charges     map[int64]int64 `json:"charges"` // weapon type -> loaded charge type
	// Implants overrides the pilot's clone slot by slot: slot (1-10)
	// -> implant type, 0 = slot left empty. Slots not listed keep
	// whatever the selected clone has plugged in.
	Implants map[int]int64 `json:"implants,omitempty"`
	// Boosts are fleet boosts acting on the fit (FitFleetBoosts).
	Boosts []FitBoost `json:"boosts,omitempty"`
	// Projected is the modules other ships run on the fit, friendly
	// and hostile (fleet effects, FitProjectedRows).
	Projected []FitProjected `json:"projected,omitempty"`
	// FighterTubes is the ordered list of fighter type IDs loaded into
	// each launch tube (0 = empty tube). nil uses automatic launch order.
	FighterTubes []int64 `json:"fighterTubes,omitempty"`
	// Env is the system the fit is simulated in: a wormhole or
	// incursion effect beacon, or an abyssal weather (FitEnvGroups);
	// 0 for none.
	Env int64 `json:"env,omitempty"`
}

// FitImplantSlots is how many implant slots a clone has.
const FitImplantSlots = 10

// FitAttrImplantness is the dogma attribute naming an implant's slot.
const FitAttrImplantness = 331

// Bounds that keep a hostile or corrupt fit document from
// turning into unbounded engine or rendering work: at most 8
// fitted instances of one type (the widest rack in the game),
// at most 32 fitted instances across a whole fit (8/8/8 racks
// plus 3 rigs plus 5 subsystems is the largest real total),
// and at most 64 per-instance state entries on one line (no
// real line carries more; consumers read missing entries as
// the default state).
const (
	maxFittedPerLine   = 8
	maxFittedPerShip   = 32
	maxFitStateEntries = 64
)

// SanitizeFitDoc normalizes a fit document arriving from the
// browser or storage: sane quantities, duplicate lines folded,
// charges for weapons no longer fitted dropped. When the
// caller passes the engine snapshot, fitted-slot lines are
// also capped at what a hull can actually carry (see the
// bounds above); drones and cargo keep bulk quantities, a
// bay or a hold legitimately stacks high.
func SanitizeFitDoc(doc *FitDoc, snap ...*fit.Snapshot) {
	if doc == nil {
		return
	}
	sanitizeBoosts(doc)
	sanitizeProjected(doc)
	if FitEnvName(doc.Env) == "" {
		doc.Env = 0
	}
	merged := make([]FitDocItem, 0, len(doc.Items))
	index := make(map[fitDocLineKey]int, len(doc.Items))
	for _, it := range doc.Items {
		if it.TypeID <= 0 {
			continue
		}
		if it.Cargo && len(snap) > 0 && snap[0] != nil && FitSlotFamilyOf(snap[0], it.TypeID) == FitFamilyCargo {
			it.Cargo = false // a hold-only type needs no flag
		}
		if it.Cargo {
			it.States = nil // nothing in the hold is active
			it.Active = nil
		}
		sanitizeFighterAbilities(&it)
		if it.Qty < 1 {
			it.Qty = 1
		}
		if it.Qty > 10000 {
			it.Qty = 10000
		}
		if it.Active != nil {
			a := *it.Active
			if a < 0 {
				a = 0
			}
			if a > it.Qty {
				a = it.Qty
			}
			it.Active = &a
		}
		var bpVal FitBlueprintFacts
		if it.Blueprint != nil {
			bpVal = *it.Blueprint
		}
		key := fitDocLineKey{typeID: it.TypeID, cargo: it.Cargo, abyssalBase: it.AbyssalBase, hasBP: it.Blueprint != nil, bp: bpVal}
		if j, ok := index[key]; ok {
			// A second line's own charges follow the first line's
			// instances.
			if len(it.Charges) > 0 {
				for len(merged[j].Charges) < merged[j].Qty && len(merged[j].Charges) < maxFitStateEntries {
					merged[j].Charges = append(merged[j].Charges, 0)
				}
				merged[j].Charges = append(merged[j].Charges, it.Charges...)
			}
			merged[j].Qty += it.Qty
			if merged[j].Qty > 10000 {
				merged[j].Qty = 10000
			}
			continue
		}
		index[key] = len(merged)
		merged = append(merged, it)
		if len(merged) >= 300 {
			break
		}
	}
	doc.Items = merged
	if len(doc.FighterTubes) > 0 {
		if len(doc.FighterTubes) > 16 {
			doc.FighterTubes = doc.FighterTubes[:16]
		}
		carried := make(map[int64]int, len(merged))
		for _, it := range merged {
			if !it.Cargo && it.Qty > 0 {
				carried[it.TypeID] += it.Qty
			}
		}
		var s *fit.Snapshot
		if len(snap) > 0 {
			s = snap[0]
		}
		cleanTubes := make([]int64, len(doc.FighterTubes))
		for i, tid := range doc.FighterTubes {
			if tid <= 0 || carried[tid] <= 0 {
				continue
			}
			cleanTubes[i] = tid
			if s != nil {
				sq := int(math.Round(s.Attrs[tid][fit.AttrFighterSquadronMaxSize]))
				if sq <= 0 {
					sq = 1
				}
				carried[tid] -= sq
			}
		}
		doc.FighterTubes = cleanTubes
	}
	if len(snap) > 0 && snap[0] != nil {
		fittedTotal := 0
		kept := merged[:0]
		for _, it := range merged {
			fam := FitSlotFamilyOf(snap[0], it.TypeID)
			if it.Cargo {
				fam = FitFamilyCargo
			}
			switch fam {
			case FitFamilyHigh, FitFamilyMedium, FitFamilyLow, FitFamilyRig, FitFamilySubsystem:
				if it.Qty > maxFittedPerLine {
					it.Qty = maxFittedPerLine
				}
				if fittedTotal+it.Qty > maxFittedPerShip {
					it.Qty = maxFittedPerShip - fittedTotal
				}
				if it.Qty <= 0 {
					continue // past the ship total: dropped
				}
				fittedTotal += it.Qty
			}
			kept = append(kept, it)
		}
		merged = kept
		doc.Items = merged
	}
	for slot, typeID := range doc.Implants {
		if slot < 1 || slot > FitImplantSlots || typeID < 0 {
			delete(doc.Implants, slot)
		}
	}
	if len(doc.Implants) == 0 {
		doc.Implants = nil
	}
	// Normalize per-instance module states: one entry per
	// instance, unknown values demoted to "" (the default), and
	// all-default arrays dropped so stored docs stay lean.
	for i := range merged {
		it := &merged[i]
		if len(it.States) > it.Qty {
			it.States = it.States[:it.Qty]
		}
		for len(it.States) < it.Qty && len(it.States) < maxFitStateEntries {
			it.States = append(it.States, "")
		}
		allDefault := true
		for j, s := range it.States {
			switch s {
			case "", fit.StateOnline, fit.StateActive, fit.StateOffline, fit.StateOverheated:
			default:
				it.States[j] = ""
				s = ""
			}
			if s != "" {
				allDefault = false
			}
		}
		if allDefault {
			it.States = nil
		}
	}
	if doc.Charges == nil {
		doc.Charges = make(map[int64]int64)
	}
	fitted := make(map[int64]bool, len(merged))
	for _, it := range merged {
		if !it.Cargo {
			fitted[it.TypeID] = true // a weapon in the hold loads nothing
		}
	}
	for weapon := range doc.Charges {
		if !fitted[weapon] || doc.Charges[weapon] <= 0 {
			delete(doc.Charges, weapon)
		}
	}
	// Per-instance charges: one entry per instance at most, an entry
	// naming the type's charge folded to 0, and the list dropped when
	// nothing in it differs from the type's charge. A line whose every
	// instance loads one charge makes that the type's charge.
	for i := range doc.Items {
		it := &doc.Items[i]
		if it.Cargo || len(it.Charges) == 0 {
			it.Charges = nil
			continue
		}
		if len(it.Charges) > it.Qty {
			it.Charges = it.Charges[:it.Qty]
		}
		// Every instance loading its own with no type charge: the
		// most common one (the first, on a tie) becomes the type's,
		// so "the same as the others" names a charge.
		if doc.Charges[it.TypeID] == 0 && len(it.Charges) == it.Qty && !slices.Contains(it.Charges, 0) {
			best, bestN := int64(0), 0
			for _, c := range it.Charges {
				if n := countOf(it.Charges, c); c > 0 && n > bestN {
					best, bestN = c, n
				}
			}
			if best > 0 {
				doc.Charges[it.TypeID] = best
			}
		}
		def := doc.Charges[it.TypeID]
		own := false
		for j, c := range it.Charges {
			if c < 0 || c == def {
				it.Charges[j] = 0
			} else if c > 0 {
				own = true
			}
		}
		if !own {
			it.Charges = nil
			continue
		}
	}
	if len(doc.Name) > 120 {
		doc.Name = doc.Name[:120]
	}
}

func countOf(list []int64, v int64) int {
	n := 0
	for _, x := range list {
		if x == v {
			n++
		}
	}
	return n
}

// ChargeAt is the charge instance i of a line loads: its own, else
// the type's.
func (doc *FitDoc) ChargeAt(it *FitDocItem, i int) int64 {
	if i >= 0 && i < len(it.Charges) && it.Charges[i] > 0 {
		return it.Charges[i]
	}
	return doc.Charges[it.TypeID]
}

// ChargePair is one weapon type loading one charge type.
type ChargePair struct{ Weapon, Charge int64 }

// LoadedChargePairs is every weapon type and charge type pair the fit
// loads, each once, in weapon then charge order.
func (doc *FitDoc) LoadedChargePairs() []ChargePair {
	var out []ChargePair
	add := func(p ChargePair) {
		if p.Charge > 0 && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for w, c := range doc.Charges {
		add(ChargePair{w, c})
	}
	for _, it := range doc.Items {
		if it.Cargo {
			continue
		}
		for _, c := range it.Charges {
			add(ChargePair{it.TypeID, c})
		}
	}
	slices.SortFunc(out, func(a, b ChargePair) int {
		if a.Weapon != b.Weapon {
			return cmp.Compare(a.Weapon, b.Weapon)
		}
		return cmp.Compare(a.Charge, b.Charge)
	})
	return out
}

// LoadedCharges is every charge type the fit loads, the types' and
// the instances' own, each once, in type ID order.
func (doc *FitDoc) LoadedCharges() []int64 {
	var out []int64
	for _, c := range doc.Charges {
		if c > 0 && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	for _, it := range doc.Items {
		if it.Cargo {
			continue
		}
		for _, c := range it.Charges {
			if c > 0 && !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	slices.Sort(out)
	return out
}

// FitLineEngineItems turns one fitted document line into engine lines:
// one per state and own charge its instances share.
func FitLineEngineItems(snap *fit.Snapshot, it FitDocItem) []fit.ItemInput {
	type key struct {
		state  string
		charge int64
	}
	count := make(map[key]int, 2)
	var order []key
	for i := 0; i < it.Qty; i++ {
		k := key{}
		if i < len(it.States) {
			k.state = it.States[i]
		}
		if i < len(it.Charges) {
			k.charge = it.Charges[i]
		}
		if _, ok := count[k]; !ok {
			order = append(order, k)
		}
		count[k]++
	}
	out := make([]fit.ItemInput, 0, len(order))
	abilities := FitFighterAbilitiesOf(snap, it)
	for _, k := range order {
		out = append(out, fit.ItemInput{TypeID: it.TypeID, Quantity: count[k], State: k.state, Charge: k.charge, Abilities: abilities, Active: it.Active})
	}
	return out
}

// FitSlotFamilyOf classifies one type into an editor family using
// the engine snapshot (slot effects first, in the engine's own
// order, then the drone bandwidth draw).
func FitSlotFamilyOf(snap *fit.Snapshot, typeID int64) string {
	switch {
	case snap.HasEffect(typeID, fit.EffectRigSlot):
		return FitFamilyRig
	case snap.HasEffect(typeID, fit.EffectSubsystemSlot):
		return FitFamilySubsystem
	case snap.Attrs[typeID][fit.AttrFighterSquadronMaxSize] > 0:
		return FitFamilyFighter
	case snap.Attrs[typeID][fit.AttrDroneBandwidthUsed] > 0:
		return FitFamilyDrone
	case snap.HasEffect(typeID, fit.EffectHiPower):
		return FitFamilyHigh
	case snap.HasEffect(typeID, fit.EffectMedPower):
		return FitFamilyMedium
	case snap.HasEffect(typeID, fit.EffectLoPower):
		return FitFamilyLow
	}
	return FitFamilyCargo
}

// FitFamilyFitted reports whether the family takes part in the
// simulation (cargo is listed but never fitted).
func FitFamilyFitted(family string) bool {
	return family != FitFamilyCargo
}

// FitSlotChip is one fitted item line in the slot grid. State
// is the uniform resolved state when every instance shares one
// ("" when mixed or stateless), for the state visuals.
// StatesCSV is the comma-joined list of states the line's
// modules may take (slot families only; "" for stateless kinds),
// for the phone racks' tap-to-cycle.
type FitSlotChip struct {
	TypeID    int64
	Name      string
	Qty       int
	State     string
	Sub       []FitTipLine // the first stats from the tooltip, one line under the name
	TipLines  string       // serialized FitTipLine rows for the tooltip
	StatesCSV string
	SubSlot   int64 // a subsystem's slot kind (subSystemSlot), 0 for anything else
	// Drone is a drone line's active-in-space deployment state; nil
	// for anything else.
	Drone *FitDroneChip
	// Fighter is a fighter line's launch report and ability
	// switches; nil for anything else.
	Fighter *FitFighterChip
	// Home is the rack a cargo line's module fits in ("" for a line
	// on the hull, or for a type that only ever sits in cargo), so
	// the editor can drag it back onto its rack.
	Home string
}

// fitAddLabels names what a rack's add line adds.
var fitAddLabels = map[string]string{
	FitFamilyHigh: "a high slot module", FitFamilyMedium: "a mid slot module",
	FitFamilyLow: "a low slot module", FitFamilyRig: "a rig", FitFamilySubsystem: "a subsystem",
}

// EmptyLine is the rack's one line for its free slots:
// "5 free, add a high slot module".
func (g FitSlotGroup) EmptyLine() string {
	what := fitAddLabels[g.Key]
	if what == "" {
		what = "an item"
	}
	return fmt.Sprintf("%d free, add %s", len(g.Empty), what)
}

// FitDroneChip is one drone line's deployment controls and active DPS.
type FitDroneChip struct {
	Active    int
	Carried   int
	Bandwidth string
	DPS       string
	CanInc    bool
}

// FitSlotGroup is one row of the slot grid.
type FitSlotGroup struct {
	Key    string
	Label  string
	Used   int
	Max    int
	HasMax bool
	Over   bool
	Chips  []FitSlotChip
	Empty  []int // the free slots (ordinals); the rack shows one add line for them
	// Limits are the Fighters bay's launch tubes, squadron slots and
	// hangar; nil for every other group.
	Limits []FitFighterLimit
	// FighterDeck is the specialized launch-tube console for the
	// Fighters bay; nil for every other group or hulls without tubes.
	FighterDeck *FitFighterDeck
	// Gauges are the Drones bay's bandwidth and bay bars; nil for
	// every other group.
	Gauges []FitBarRow
	// Note is a bay's own figure beside its heading: the drones in
	// space, the fighters carried, the cargo hold's size. NoteFig is
	// its figure key (data-fit-fig), so an edit's change chip lands
	// on it.
	Note    string
	NoteFig string
	// Fill is a bay's share in use, 0 to 100, for its corner's gauge
	// (the cargo hold's volume, the drones' bandwidth), and Short its
	// fill in few characters for the ring's corner ("281.5/465 m³",
	// "25/25 Mbit"); empty for the racks.
	Fill  float64
	Short string
	// ReadOnly mirrors the workbench's, so the shared group template
	// (fit_workbench.html "fit-group") can drop editing controls.
	ReadOnly bool
}

// FitBayGroup reports whether a group holds a bay's contents (drones,
// cargo) rather than fitted slots: the workbench shows bays under the
// ring on a wide screen, slots beside it.
func FitBayGroup(key string) bool { return key == "drone" || key == "fighter" || key == "cargo" }

// ImplantsEdited reports whether the implant slots differ from
// the clone's own set or need the pilot's attention, which keeps
// the implant list open instead of folded to one line.
func (v *FitSimView) ImplantsEdited() bool {
	for _, s := range v.Implants {
		if s.Overridden || s.Missing {
			return true
		}
	}
	return false
}

// ProjectedModules counts the modules other ships run on the fit.
func (v *FitSimView) ProjectedModules() int {
	n := 0
	for _, p := range v.Projected {
		n += p.Count
	}
	return n
}

// ActiveEffects counts what acts on the fit from outside it: each
// fleet boost, each fleet effect module, and the system effect when
// one is picked.
func (v *FitSimView) ActiveEffects() int {
	n := len(v.Boosts) + v.ProjectedModules()
	if v.Env != 0 {
		n++
	}
	return n
}

// ChargesLoaded and ChargeModules count the fitted modules that
// take charges and how many of them have one loaded, for the ring's
// charges corner ("4/6").
func (v *FitSimView) ChargesLoaded() int { n, _ := v.chargeCounts(); return n }

// ChargeModules counts the fitted modules that take charges.
func (v *FitSimView) ChargeModules() int { _, n := v.chargeCounts(); return n }

func (v *FitSimView) chargeCounts() (loaded, total int) {
	for _, c := range v.ChargeSets {
		if len(c.Each) == 0 {
			total++
			if c.Loaded().ID != 0 {
				loaded++
			}
			continue
		}
		for _, e := range c.Each {
			total++
			if e.ID != 0 {
				loaded++
			}
		}
	}
	return loaded, total
}

// ImplantsUsed counts the filled implant slots.
func (v *FitSimView) ImplantsUsed() int {
	n := 0
	for _, s := range v.Implants {
		if s.TypeID > 0 {
			n++
		}
	}
	return n
}

// SlotGroups are the fitted-slot groups, in order.
func (v *FitSimView) SlotGroups() []FitSlotGroup { return v.GroupsWhere(false) }

// BayGroups are the drone and cargo groups, in order.
func (v *FitSimView) BayGroups() []FitSlotGroup { return v.GroupsWhere(true) }

func (v *FitSimView) GroupsWhere(bays bool) []FitSlotGroup {
	var out []FitSlotGroup
	for _, g := range v.Groups {
		if FitBayGroup(g.Key) == bays {
			g.ReadOnly = v.ReadOnly
			if g.FighterDeck != nil {
				deckCopy := *g.FighterDeck
				deckCopy.ReadOnly = v.ReadOnly
				g.FighterDeck = &deckCopy
			}
			out = append(out, g)
		}
	}
	return out
}

// FitVisualSlot is one slot circle on the in-game-style visual fit.
type FitVisualSlot struct {
	TypeID     int64
	Name       string
	GroupKey   string
	GroupLabel string
	Filled     bool
	Index      int     // position within the family's slot row
	Ordinal    int     // which module of its type this is (0 first)
	X, Y       float64 // center position, percent of the visual box
	CPU        string  // per-module quick-look for the tooltip ("15 tf")
	PG         string  // ("10 MW")
	Meta       string  // ("Tech II")
	Stat       string  // headline effective stat ("Strength 78%")
	TipLines   string  // serialized FitTipLine rows for the rich tooltip
	ChargeID   int64   // loaded charge type, 0 when the weapon is unloaded
	ChargeName string  // loaded charge name for the badge + tooltip
	// TakesCharge marks a module that loads charges, so the ring
	// offers one on an unloaded slot too.
	TakesCharge bool
	// State is the module's resolved state ("" for stateless
	// kinds); ValidStates the states the tooltip may offer;
	// StatesCSV the comma-joined valid list for the data
	// attribute; TipKey ("typeID:ordinal") identifies the
	// instance for state changes.
	State       string
	ValidStates []string
	StatesCSV   string
	TipKey      string
}

// FitVisualView is the ship render with module slots arranged
// around it, in-game style.
type FitVisualView struct {
	ShipID     int64
	ShipName   string
	Slots      []FitVisualSlot
	Separators []FitVisualSep   // ember divider ticks between slot groups
	Labels     []FitVisualLabel // in-ring group captions (HIGH / MID / ...)
	Segs       []FitVisualSeg   // bordered arc segments, one per rendered group
	Holo       *holo.View       // the hull's hologram; nil when not baked
}

// FitVisualSeg is one bordered arc segment behind a slot group: an
// annular sector path (SVG d) in the 0-100 viewBox, precomputed here
// so the template stays declarative.
type FitVisualSeg struct {
	D string
}

// FitVisualSep is one ember divider tick between two rendered slot
// groups, sitting on the slot ring at their shared boundary angle.
// Rot orients the tick's long axis radially (CSS rotate, degrees).
type FitVisualSep struct {
	X, Y float64
	Rot  float64
}

// FitVisualLabel is the in-ring caption for one rendered slot
// group, set in the ember gradient like the app's titles.
type FitVisualLabel struct {
	X, Y float64
	Text string
}

// FitVisualArcs places the five slot families on arcs around the
// ship (screen degrees: 0=east, 90=south, so 270 is straight up):
// highs across the top, mids down the right, lows across the
// bottom, rigs and subsystems sharing the left. The third value
// is the ring radius as a percent of the visual box.
var FitVisualArcs = map[string][3]float64{
	FitFamilyHigh:      {225, 315, 44},
	FitFamilyMedium:    {315, 405, 44},
	FitFamilyLow:       {45, 135, 44},
	FitFamilyRig:       {135, 180, 44},
	FitFamilySubsystem: {180, 225, 44},
}

// FitVisualLabelR is the captions' radius: just inside the slot band
// (radius 44, 4.5 deep), clear of the ship render, which takes the
// middle 56% of the ring (style.css .fit-vship).
const FitVisualLabelR = 35.5

var FitVisualGroupLabels = map[string]string{
	FitFamilyHigh:      "High slot",
	FitFamilyMedium:    "Mid slot",
	FitFamilyLow:       "Low slot",
	FitFamilyRig:       "Rig",
	FitFamilySubsystem: "Subsystem",
}

// FitVisualGroupCaptions are the short in-ring captions, in circular
// order around the ship (the same order as FitVisualArcs).
var FitVisualGroupCaptions = map[string]string{
	FitFamilyHigh:      "HIGH",
	FitFamilyMedium:    "MID",
	FitFamilyLow:       "LOW",
	FitFamilyRig:       "RIG",
	FitFamilySubsystem: "SUBS",
}

// FitVisualGroupOrder is the circular order of slot groups around
// the ship; separators sit at each rendered pair's shared boundary.
var FitVisualGroupOrder = []string{
	FitFamilyHigh,
	FitFamilyMedium,
	FitFamilyLow,
	FitFamilyRig,
	FitFamilySubsystem,
}

// FitVisualMetaName maps the SDE meta group (attribute 1692) to
// the player's vocabulary.
func FitVisualMetaName(group int) string { return itemsheet.MetaTier(group).Label }

// FitVisualNum formats a module CPU/PG figure the way the stat
// panel does: whole numbers stay whole.
func FitVisualNum(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// FitArcPt places a point on the visual's 0-100 box: radius r at
// angle deg (0 = east, positive clockwise in screen coords).
func FitArcPt(r, deg float64) (float64, float64) {
	rad := deg * math.Pi / 180
	return 50 + r*math.Cos(rad), 50 + r*math.Sin(rad)
}

// FitSegPath is the SVG path for one bordered group segment: an
// annular sector from a0 to a1 degrees between radii rIn and rOut.
// Angles run clockwise (screen coords), so the outer arc sweeps
// with flag 1 and the returning inner arc with flag 0.
func FitSegPath(a0, a1, rIn, rOut float64) string {
	x0o, y0o := FitArcPt(rOut, a0)
	x1o, y1o := FitArcPt(rOut, a1)
	x1i, y1i := FitArcPt(rIn, a1)
	x0i, y0i := FitArcPt(rIn, a0)
	large := 0
	if a1-a0 > 180 {
		large = 1
	}
	return fmt.Sprintf("M%.2f,%.2f A%.2f,%.2f 0 %d 1 %.2f,%.2f L%.2f,%.2f A%.2f,%.2f 0 %d 0 %.2f,%.2f Z",
		x0o, y0o, rOut, rOut, large, x1o, y1o, x1i, y1i, rIn, rIn, large, x0i, y0i)
}

// FitMetaGroupID is the SDE attribute carrying the inv meta group.
const FitMetaGroupID = 1692

// FitVisualMetaOf reads the static SDE meta group for a type,
// meta level is a property of the type itself, never modified by
// skills or bonuses, so it comes from the raw snapshot, not the
// effective attribute map. Returns "" when unknown.
func FitVisualMetaOf(snap *fit.Snapshot, eff map[int64]float64, typeID int64) string {
	if snap != nil {
		if a := snap.Attrs[typeID]; a != nil {
			if g, ok := a[FitMetaGroupID]; ok && g != 0 {
				return FitVisualMetaName(int(g))
			}
		}
	}
	if eff != nil {
		if g := eff[FitMetaGroupID]; g != 0 {
			return FitVisualMetaName(int(g))
		}
	}
	return ""
}

// FitTipLine is one label/value row of a module tooltip.
// Class is "" (effective matches base), "good" (effective is
// an improvement on the module's base value) or "bad" (it is
// worse); the client colors the value by it.
type FitTipLine struct {
	Label string
	Value string
	Class string
	Kind  string // the glyph and colour the figure wears (itemsheet.KindForLabel)
}

// FitChipSub is a module row's one-line summary: its first two
// tooltip stats ("Optimal 2.4 km · Falloff 8.4 km").
func FitChipSub(lines []FitTipLine) []FitTipLine {
	var out []FitTipLine
	for _, l := range lines {
		if len(out) == 2 {
			break
		}
		if l.Label != "" && l.Value != "" {
			out = append(out, l)
		}
	}
	return out
}

// FitTipLinesString serializes tooltip rows for the data
// attribute the client renders: "Label|Value|Class" rows
// joined by ";". Labels and values are composed here from
// formatted numbers and units, so they never contain either
// separator.
func FitTipLinesString(lines []FitTipLine) string {
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = l.Label + "|" + l.Value + "|" + l.Class + "|" + l.Kind
	}
	return strings.Join(parts, ";")
}

// FitTipClass colors an effective value against its base:
// higherBetter says which direction counts as an improvement
// (more range is good; less CPU is good). A relative shift
// under half a percent reads as unchanged.
func FitTipClass(eff, base float64, higherBetter bool) string {
	if base == 0 || eff == 0 {
		return ""
	}
	d := (eff - base) / math.Abs(base)
	if math.Abs(d) < 0.005 {
		return ""
	}
	if (d > 0) == higherBetter {
		return "good"
	}
	return "bad"
}

// FitEffAttrsCharge resolves a fitted type's effective attributes
// for a state: the engine's per-state fold when the module is in a
// non-default state, else its resting fold, else the raw SDE row when
// the engine has nothing (snap may be nil). For the modules of a type and
// state loading one charge (0: whichever the type's state key holds).
func FitEffAttrsCharge(res *fit.Result, snap *fit.Snapshot, typeID int64, state string, charge int64) map[int64]float64 {
	eff := res.ItemAttrs[typeID]
	if state != "" {
		if sa := res.StateAttrs[fit.ChargeAttrKey(typeID, state, charge)]; sa != nil {
			eff = sa
		} else if sa := res.StateAttrs[fit.StateAttrKey(typeID, state)]; sa != nil {
			eff = sa
		}
	}
	if eff == nil && snap != nil {
		eff = snap.Attrs[typeID]
	}
	return eff
}

// FitTipCycle is a module's cycle time in seconds from an
// attribute set (duration, falling back to speed, the same
// rule the engine's cycleSeconds applies).
func FitTipCycle(attrs map[int64]float64) float64 {
	if attrs == nil {
		return 0
	}
	if d := attrs[fit.AttrDuration]; d > 0 {
		return d / 1000
	}
	if s := attrs[fit.AttrSpeed]; s > 0 {
		return s / 1000
	}
	return 0
}

// FitTipDamage sums a charge's four damage attributes in an
// attribute set (the engine's damageAttrs, base or folded).
func FitTipDamage(attrs map[int64]float64) float64 {
	if attrs == nil {
		return 0
	}
	return attrs[fit.AttrDamageEM] + attrs[fit.AttrDamageExplosive] +
		attrs[fit.AttrDamageKinetic] + attrs[fit.AttrDamageThermal]
}

// FitTipLines composes a fitted module's tooltip rows from
// its effective attributes against its base (raw SDE) row:
// what the module does with this pilot's skills and hull
// bonuses, colored where that differs from the unmodified
// module. Weapon damage comes from the engine's per-weapon
// record, so the figures are the stats panel's own. Rows
// are ordered the way a pilot reads them, output, reach,
// cost, and capped so the tooltip stays a quick look.
func FitTipLines(res *fit.Result, snap *fit.Snapshot, doc *FitDoc, typeID int64, state string, eff map[int64]float64) []FitTipLine {
	return FitTipLinesCharge(res, snap, typeID, state, doc.Charges[typeID], eff)
}

// FitTipLinesCharge is FitTipLines for modules loading chargeID
// (0: no charge loaded).
func FitTipLinesCharge(res *fit.Result, snap *fit.Snapshot, typeID int64, state string, chargeID int64, eff map[int64]float64) []FitTipLine {
	if eff == nil {
		return nil
	}
	var base map[int64]float64
	if snap != nil {
		base = snap.Attrs[typeID]
	}
	var lines []FitTipLine
	add := func(label, value, class string) {
		if len(lines) < FitTipMaxLines {
			kind := itemsheet.KindForLabel(label)
			if kind == "" && strings.HasPrefix(class, "res-") {
				kind = "bonus" // a resist bonus row
			}
			lines = append(lines, FitTipLine{label, value, class, kind})
		}
	}
	// A subsystem's mark on the hull: the slots and hardpoints it
	// adds, which is what choosing one changes.
	for _, sm := range FitTipSlotMods {
		if n := eff[sm.attr]; n != 0 {
			add(sm.label, fmt.Sprintf("%+d", int(math.Round(n))), "")
		}
	}
	// Resist bonuses (hardeners, invulnerability fields, energized
	// membranes, resist rigs): one row per damage type, tinted in
	// that type's color, the figure as a resistance gain. They are
	// state-folded like everything here, so an overheated hardener
	// shows its heated figures.
	for _, rb := range FitTipResistBonuses {
		if v := eff[rb.attr]; v < 0 {
			class := rb.class
			if c := FitTipClass(-v, -base[rb.attr], true); c != "" {
				class += " " + c
			}
			add(rb.label, "+"+FitVisualNum(-v)+"%", class)
		}
	}
	weapon := snap != nil && (snap.HasEffect(typeID, fit.EffectTurretFitted) || snap.HasEffect(typeID, fit.EffectLauncherFitted))
	if chargeID > 0 {
		key := fit.ChargeAttrKey(typeID, state, chargeID)
		dps, volley := res.WeaponDPS[key], res.WeaponVolley[key]
		if dps == 0 {
			key = fit.StateAttrKey(typeID, state)
			dps, volley = res.WeaponDPS[key], res.WeaponVolley[key]
		}
		if dps == 0 && state != "" {
			if k := fit.ChargeAttrKey(typeID, "", chargeID); res.WeaponDPS[k] > 0 {
				dps, volley = res.WeaponDPS[k], res.WeaponVolley[k]
			}
		}
		if dps == 0 && state != "" {
			// The engine records an unspecified state under
			// the default key; the slot's normalized state
			// may name it ("active").
			dps, volley = res.WeaponDPS[fit.StateAttrKey(typeID, "")], res.WeaponVolley[fit.StateAttrKey(typeID, "")]
		}
		if dps > 0 {
			// The good/bad tint is only exact for turrets:
			// a launcher's folded damage also carries the
			// pilot factor, which a base comparison here
			// cannot separate from the module's own change.
			dpsClass, volleyClass := "", ""
			if snap != nil && snap.HasEffect(typeID, fit.EffectTurretFitted) {
				cb := snap.Attrs[chargeID]
				baseVolley := FitTipDamage(cb) * base[fit.AttrDamageMultiplier]
				if bc := FitTipCycle(base); bc > 0 {
					dpsClass = FitTipClass(dps, baseVolley/bc, true)
				}
				volleyClass = FitTipClass(volley, baseVolley, true)
			}
			add("DPS", FitFmt1(dps), dpsClass)
			add("Volley", FitFmt0(volley), volleyClass)
		}
	}
	if rng := eff[fit.AttrMaxRange]; rng > 0 {
		add("Optimal", FitVisualNum(rng/1000)+" km", FitTipClass(rng, base[fit.AttrMaxRange], true))
	}
	if fall := eff[fit.AttrFalloff]; fall > 0 {
		add("Falloff", FitVisualNum(fall/1000)+" km", FitTipClass(fall, base[fit.AttrFalloff], true))
	}
	if trk := eff[fit.AttrTrackingSpeed]; trk > 0 {
		add("Tracking", FitTipNum3(trk), FitTipClass(trk, base[fit.AttrTrackingSpeed], true))
	}
	if neut := eff[fit.AttrEnergyNeutralizerAmount]; neut > 0 {
		add("Neuts", FitVisualNum(neut)+" GJ", FitTipClass(neut, base[fit.AttrEnergyNeutralizerAmount], true))
	}
	repRate := 0.0 // HP/s while cycling, for the clip line below
	for _, repAttr := range []int64{fit.AttrShieldBonus, fit.AttrArmorDamageAmount} {
		if amt := eff[repAttr]; amt > 0 {
			if mult := eff[fit.AttrChargedArmorDamageMult]; repAttr == fit.AttrArmorDamageAmount && mult > 0 && chargeID > 0 {
				amt *= mult // paste loaded
			}
			if cyc := FitTipCycle(eff); cyc > 0 {
				class := ""
				if bc := FitTipCycle(base); bc > 0 {
					class = FitTipClass(amt/cyc, base[repAttr]/bc, true)
				}
				repRate = amt / cyc
				add("Reps", FitVisualNum(amt/cyc)+" HP/s", class)
				if n := len(lines); n > 0 && lines[n-1].Label == "Reps" {
					lines[n-1].Kind = "repair" // a wrench for repairs
					if repAttr == fit.AttrShieldBonus {
						lines[n-1].Kind = "shieldboost"
					}
				}
			}
			break
		}
	}
	// A module that uses up its loaded charge (ancillary repairers
	// and boosters, capacitor boosters, command bursts): how long a
	// clip lasts, and what it repairs counting the reloads.
	if chargeID > 0 && res != nil {
		clip, ok := res.ChargeClips[fit.ChargeAttrKey(typeID, state, chargeID)]
		if !ok {
			clip, ok = res.ChargeClips[fit.StateAttrKey(typeID, state)]
		}
		if !ok && state != "" {
			clip, ok = res.ChargeClips[fit.StateAttrKey(typeID, "")]
		}
		if ok {
			cycles := fmt.Sprintf("%d cycles", clip.Cycles)
			if clip.Cycles == 1 {
				cycles = "1 cycle"
			}
			if clip.ReloadSecs > 0 {
				cycles += ", then " + FitFmt0(clip.ReloadSecs) + " s reload"
			}
			add("Clip", cycles, "")
			if repRate > 0 && clip.ReloadSecs > 0 {
				add("With reloads", FitVisualNum(repRate*clip.Uptime())+" HP/s", "")
			}
		}
	}
	// A fighter's own speed and signature, and what its propulsion
	// ability makes of them while it runs: the ability effects carry
	// no modifier rows, so the bonus is read off the fighter and
	// applied to its effective figures here.
	if base[fit.AttrFighterSquadronMaxSize] > 0 {
		speed, sig := eff[fit.AttrMaxVelocity], eff[fit.AttrSignatureRadius]
		if speed > 0 {
			add("Speed", FitFmt0(speed)+" m/s", FitTipClass(speed, base[fit.AttrMaxVelocity], true))
		}
		ability := func(label, sigLabel string, effect int64, speedBonus, sigBonus, seconds float64) {
			if speedBonus == 0 || speed <= 0 || snap == nil || !snap.HasEffect(typeID, effect) {
				return // a bonus on a fighter without the ability moves nothing
			}
			v := FitFmt0(speed*(1+speedBonus/100)) + " m/s"
			if seconds > 0 {
				v += " for " + FitFmt0(seconds/1000) + " s"
			}
			add(label, v, "")
			if sigBonus != 0 && sig > 0 {
				add(sigLabel, FitFmt0(sig*(1+sigBonus/100))+" m", "")
			}
		}
		ability("Microwarpdrive", "Signature on MWD", fit.EffectFighterMWD, eff[fit.AttrFighterMWDSpeedBonus], eff[fit.AttrFighterMWDSigBonus], eff[fit.AttrFighterMWDDuration])
		ability("Afterburner", "", fit.EffectFighterAB, eff[fit.AttrFighterABSpeedBonus], 0, eff[fit.AttrFighterABDuration])
		ability("Evasive", "Signature evading", fit.EffectFighterEvasive, eff[fit.AttrFighterEvasiveSpeedBonus], eff[fit.AttrFighterEvasiveSigBonus], eff[fit.AttrFighterEvasiveDuration])
		if d := eff[fit.AttrFighterMJDDistance]; d > 0 && snap != nil && snap.HasEffect(typeID, fit.EffectFighterMJD) {
			add("Jump", FitVisualNum(d/1000)+" km", "")
		}
		if sig > 0 {
			add("Signature", FitFmt0(sig)+" m", FitTipClass(sig, base[fit.AttrSignatureRadius], false))
		}
	}
	if sf := eff[fit.AttrSpeedFactor]; sf != 0 {
		label := "Boost"
		class := FitTipClass(sf, base[fit.AttrSpeedFactor], true)
		if sf < 0 {
			label = "Strength"
			class = FitTipClass(-sf, -base[fit.AttrSpeedFactor], true)
		}
		add(label, FitVisualNum(math.Abs(sf))+"%", class)
	}
	// Passive bonuses: what a damage mod, extender, plate, battery,
	// power relay or cap rig adds to the ship.
	if !weapon {
		if m := eff[fit.AttrDamageMultiplier]; m > 1 {
			add("Damage", "+"+FitVisualNum((m-1)*100)+"%", FitTipClass(m, base[fit.AttrDamageMultiplier], true))
		}
		if m := eff[FitAttrSpeedMultiplier]; m > 0 && m < 1 {
			add("Rate of fire", "+"+FitVisualNum((1-m)*100)+"%", FitTipClass(1-m, 1-base[FitAttrSpeedMultiplier], true))
		}
	}
	if hp := eff[FitAttrCapacityBonus]; hp > 0 {
		add("Shield HP", "+"+FitVisualNum(hp), FitTipClass(hp, base[FitAttrCapacityBonus], true))
	}
	if hp := eff[FitAttrArmorHPBonusAdd]; hp > 0 {
		add("Armor HP", "+"+FitVisualNum(hp), FitTipClass(hp, base[FitAttrArmorHPBonusAdd], true))
	}
	if c := eff[FitAttrCapacitorBonus]; c > 0 {
		add("Capacitor", "+"+FitVisualNum(c)+" GJ", FitTipClass(c, base[FitAttrCapacitorBonus], true))
	}
	if m := eff[FitAttrCapRechargeMult]; m > 0 && m < 1 {
		add("Cap recharge", "−"+FitVisualNum((1-m)*100)+"%", FitTipClass(1-m, 1-base[FitAttrCapRechargeMult], true))
	}
	if m := eff[FitAttrShieldRechargeMult]; m > 0 && m < 1 {
		add("Shield recharge", "−"+FitVisualNum((1-m)*100)+"%", FitTipClass(1-m, 1-base[FitAttrShieldRechargeMult], true))
	}
	if sig := eff[FitAttrSignatureRadiusBonus]; sig > 0 {
		add("Signature", "+"+FitVisualNum(sig)+"%", FitTipClass(sig, base[FitAttrSignatureRadiusBonus], false))
	}
	if capNeed := eff[fit.AttrCapacitorNeed]; capNeed > 0 {
		add("Cap", FitVisualNum(capNeed)+" GJ", FitTipClass(capNeed, base[fit.AttrCapacitorNeed], false))
	}
	if cpu := eff[fit.AttrCPU]; cpu > 0 {
		add("CPU", FitVisualNum(cpu)+" tf", FitTipClass(cpu, base[fit.AttrCPU], false))
	}
	if pg := eff[fit.AttrPower]; pg > 0 {
		add("PG", FitVisualNum(pg)+" MW", FitTipClass(pg, base[fit.AttrPower], false))
	}
	return lines
}

// FitTipMaxLines caps a tooltip: enough for a hardener's four
// resists plus its costs, still a quick look.
const FitTipMaxLines = 12

// Module attributes the tooltip reads that the engine does not name.
const (
	FitAttrCapacitorBonus       = 67   // capacitor battery: capacity added
	FitAttrCapacityBonus        = 72   // shield extender: shield HP added
	FitAttrShieldRechargeMult   = 134  // power diagnostics, rigs
	FitAttrCapRechargeMult      = 144  // cap power relay, cap control circuit
	FitAttrSpeedMultiplier      = 204  // damage mods: rate-of-fire multiplier
	FitAttrSignatureRadiusBonus = 554  // MWD signature bloom
	FitAttrArmorHPBonusAdd      = 1159 // armor plate: armor HP added
)

// FitTipResistBonuses are the four resist-bonus attributes, in EVE's
// own order, with each damage type's color class.
var FitTipResistBonuses = []struct {
	attr  int64
	label string
	class string
}{
	{984, "EM", "res-em"},
	{987, "Thermal", "res-th"},
	{986, "Kinetic", "res-kin"},
	{985, "Explosive", "res-exp"},
}

// FitTipSlotMods are a subsystem's slot and hardpoint modifiers.
var FitTipSlotMods = []struct {
	attr  int64
	label string
}{
	{fit.AttrHiSlotModifier, "High slots"},
	{fit.AttrMedSlotModifier, "Mid slots"},
	{fit.AttrLowSlotModifier, "Low slots"},
	{fit.AttrTurretHardPointModifier, "Turrets"},
	{fit.AttrLauncherHardPointModifier, "Launchers"},
}

// FitTipNum3 formats a small decimal (tracking speeds) with
// up to three decimal places, trailing zeros trimmed.
func FitTipNum3(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// FitBuildVisual shapes the visual fit display from the engine
// result and the document's own lines: one circle per slot,
// filled circles carrying their module, positioned on arcs around
// the ship render. Positions are precomputed here so the template
// stays declarative. snap may be nil (tests); then the tooltip
// figures stay empty.
func FitBuildVisual(res *fit.Result, doc *FitDoc, snap *fit.Snapshot, familyOf map[int64]string, nameOf func(int64) string, supportsSubsystems bool) *FitVisualView {
	v := &FitVisualView{ShipID: doc.ShipTypeID, ShipName: nameOf(doc.ShipTypeID)}
	maxOf := map[string]int{
		FitFamilyHigh:   res.HighSlots,
		FitFamilyMedium: res.MediumSlots,
		FitFamilyLow:    res.LowSlots,
		FitFamilyRig:    res.RigSlots,
	}
	// Fitted modules per family, quantities expanded, doc order.
	// Each placed module carries its resolved state and its
	// per-type ordinal so the tooltip can address the instance.
	type fitPlacedModule struct {
		TypeID  int64
		State   string
		Ordinal int
		Charge  int64 // what this instance loads, 0 for none
	}
	fitted := map[string][]fitPlacedModule{}
	ordinals := map[int64]int{}
	for _, it := range doc.Items {
		fam := it.FamilyIn(familyOf)
		if _, ok := FitVisualArcs[fam]; !ok {
			continue
		}
		// The visual places at most a rack's worth of instances
		// per line and a bounded set per family, whatever the
		// document claims: it renders slots, not quantities.
		n := min(it.Qty, 8)
		for i := 0; i < n && len(fitted[fam]) < 16; i++ {
			st := ""
			if i < len(it.States) {
				st = it.States[i]
			}
			if snap != nil {
				st = fit.NormalizeModuleState(snap, it.TypeID, st)
			}
			fitted[fam] = append(fitted[fam], fitPlacedModule{TypeID: it.TypeID, State: st, Ordinal: ordinals[it.TypeID], Charge: doc.ChargeAt(&it, i)})
			ordinals[it.TypeID]++
		}
	}
	// A strategic cruiser shows its four subsystem slots; any other
	// hull shows only subsystems an import put there.
	maxOf[FitFamilySubsystem] = 0
	if supportsSubsystems {
		maxOf[FitFamilySubsystem] = FitSubsystemSlots
	}
	if n := len(fitted[FitFamilySubsystem]); n > maxOf[FitFamilySubsystem] {
		maxOf[FitFamilySubsystem] = min(n, 8)
	}
	rendered := map[string]bool{}
	for _, fam := range []string{FitFamilyHigh, FitFamilyMedium, FitFamilyLow, FitFamilyRig, FitFamilySubsystem} {
		arc := FitVisualArcs[fam]
		max := maxOf[fam]
		if max <= 0 {
			continue
		}
		if max > 16 {
			max = 16
		}
		rendered[fam] = true
		span := arc[1] - arc[0]
		ids := fitted[fam]
		if len(ids) > max {
			ids = ids[:max]
		}
		for i := 0; i < max; i++ {
			ang := (arc[0] + (float64(i)+0.5)*span/float64(max)) * math.Pi / 180
			s := FitVisualSlot{
				GroupKey:   fam,
				GroupLabel: FitVisualGroupLabels[fam],
				Index:      i,
				X:          50 + arc[2]*math.Cos(ang),
				Y:          50 + arc[2]*math.Sin(ang),
			}
			if i < len(ids) {
				pm := ids[i]
				s.Filled = true
				s.TypeID = pm.TypeID
				s.Name = nameOf(pm.TypeID)
				s.State = pm.State
				s.TipKey = fmt.Sprintf("%d:%d", pm.TypeID, pm.Ordinal)
				s.Ordinal = pm.Ordinal
				if snap != nil {
					if vs := fit.ModuleValidStates(snap, pm.TypeID); len(vs) > 0 {
						s.ValidStates = vs
						s.StatesCSV = strings.Join(vs, ",")
					}
				}
				// Tooltip values are post-dogma: the engine's
				// per-module effective attributes (skills + hull
				// bonuses applied), not raw SDE rows. A module in
				// a non-default state reads its own state's
				// numbers (an overheated module shows heated).
				eff := FitEffAttrsCharge(res, snap, pm.TypeID, pm.State, pm.Charge)
				if eff != nil {
					if cpu := eff[fit.AttrCPU]; cpu > 0 {
						s.CPU = FitVisualNum(cpu) + " tf"
					}
					if pg := eff[fit.AttrPower]; pg > 0 {
						s.PG = FitVisualNum(pg) + " MW"
					}
					s.Meta = FitVisualMetaOf(snap, eff, pm.TypeID)
					// Headline effective stat (post-dogma): web
					// strength and similar speedFactor bonuses
					// show the skill-scaled value, not base.
					if sf := eff[fit.AttrSpeedFactor]; sf != 0 {
						if sf < 0 {
							s.Stat = "Strength " + FitVisualNum(-sf) + "%"
						} else {
							s.Stat = "Boost " + FitVisualNum(sf) + "%"
						}
					}
				}
				// Loaded charge rides the slot as a badge; the
				// tooltip names it too.
				if chID := pm.Charge; chID > 0 {
					s.ChargeID = chID
					s.ChargeName = nameOf(chID)
				}
				s.TipLines = FitTipLinesString(FitTipLinesCharge(res, snap, pm.TypeID, pm.State, pm.Charge, eff))
			}
			v.Slots = append(v.Slots, s)
		}
	}
	// Dividers between rendered groups, on the ring at their
	// shared boundary angle, plus an in-ring caption per group so
	// the rings read as distinct in-game-like sections.
	for i, fam := range FitVisualGroupOrder {
		next := FitVisualGroupOrder[(i+1)%len(FitVisualGroupOrder)]
		arc := FitVisualArcs[fam]
		if rendered[fam] {
			mid := (arc[0] + arc[1]) / 2 * math.Pi / 180
			v.Labels = append(v.Labels, FitVisualLabel{
				X:    50 + FitVisualLabelR*math.Cos(mid),
				Y:    50 + FitVisualLabelR*math.Sin(mid),
				Text: FitVisualGroupCaptions[fam],
			})
		}
		if rendered[fam] && rendered[next] {
			end := arc[1] * math.Pi / 180
			v.Separators = append(v.Separators, FitVisualSep{
				X:   50 + arc[2]*math.Cos(end),
				Y:   50 + arc[2]*math.Sin(end),
				Rot: 90 - arc[1],
			})
		}
		// Bordered arc segment behind the group's slots: the band
		// the slot ring (radius arc[2]) sits inside.
		if rendered[fam] {
			v.Segs = append(v.Segs, FitVisualSeg{
				D: FitSegPath(arc[0], arc[1], arc[2]-4.5, arc[2]+4.5),
			})
		}
	}
	// The hologram in the ring, picked here so a T3 shows the parts
	// it has fitted, with or without the page's script.
	var subsystems []int64
	for _, it := range doc.Items {
		if !it.Cargo && familyOf[it.TypeID] == FitFamilySubsystem {
			subsystems = append(subsystems, it.TypeID)
		}
	}
	v.Holo = holo.For(doc.ShipTypeID, subsystems)
	return v
}

// FitChargeOption is one selectable charge for a weapon group.
type FitChargeOption struct {
	ID       int64
	Name     string
	Selected bool
}

// FitChargeSet is the charge picker for one module type.
type FitChargeSet struct {
	WeaponID   int64
	WeaponName string
	Options    []FitChargeOption
	// Each is every fitted module of the type with what it loads,
	// when there is more than one; Split says at least one loads a
	// charge of its own, Mixed that they do not all load the same.
	Each  []FitChargeInstance
	Split bool
	Mixed bool
}

// FitChargeInstance is one fitted module of a charge-taking type:
// which of its type it is and the charge it loads.
type FitChargeInstance struct {
	Index int
	Num   int // Index counted from 1, for the label
	ID    int64
	Name  string
	Own   bool // loads a charge of its own rather than the type's
}

// Loaded is the selected charge, if any.
func (c FitChargeSet) Loaded() (o FitChargeOption) {
	for _, opt := range c.Options {
		if opt.Selected {
			return opt
		}
	}
	return o
}

// OptionIDs lists the charges the weapon takes, comma-separated, so
// the module search can load one without another round trip.
func (c FitChargeSet) OptionIDs() string {
	ids := make([]string, 0, len(c.Options))
	for _, opt := range c.Options {
		ids = append(ids, strconv.FormatInt(opt.ID, 10))
	}
	return strings.Join(ids, ",")
}

// FitImplantEffect is one stat the plugged-in implants move: the
// value without them, with them, and the change.
type FitImplantEffect struct {
	Label string
	From  string
	To    string
	Delta string
	Good  bool
}

// FitImplantEffects compares the fit computed without implants
// (base) to the fit with them, stat by stat, keeping the stats
// that changed.
func FitImplantEffects(base, with *fit.Result) []FitImplantEffect {
	// The fit's main weapon group (turrets or launchers, the most
	// DPS) carries the reach and application figures: hardwirings for
	// range, tracking and explosions change those, not paper DPS.
	var mainKind string
	var mainType int64
	best := 0.0
	for _, w := range with.Weapons {
		if (w.Kind == fit.ReachTurret || w.Kind == fit.ReachMissile) && w.DPS > best {
			mainKind, mainType, best = w.Kind, w.TypeID, w.DPS
		}
	}
	weapon := func(get func(fit.WeaponReach) float64) func(*fit.Result) float64 {
		return func(r *fit.Result) float64 {
			for _, w := range r.Weapons {
				if w.Kind == mainKind && w.TypeID == mainType {
					return get(w)
				}
			}
			return 0
		}
	}
	km := func(v float64) string {
		if v >= 1000 {
			return FitFmt1(v/1000) + " km"
		}
		return FitFmt0(v) + " m"
	}
	unit := func(f func(float64) string, u string) func(float64) string {
		return func(v float64) string { return f(v) + u }
	}
	stats := []struct {
		label  string
		get    func(*fit.Result) float64
		format func(float64) string
		lower  bool // a smaller number is the better one
	}{
		{"DPS", func(r *fit.Result) float64 { return r.DPS }, FitFmt1, false},
		{"Volley", func(r *fit.Result) float64 { return r.Volley }, FitFmt1, false},
		{"Effective HP", func(r *fit.Result) float64 { return r.EHP.Omni }, FitEHPText, false},
		{"Shield HP", func(r *fit.Result) float64 { return r.ShieldHP }, FitFmt0, false},
		{"Armor HP", func(r *fit.Result) float64 { return r.ArmorHP }, FitFmt0, false},
		{"Hull HP", func(r *fit.Result) float64 { return r.HullHP }, FitFmt0, false},
		{"Shield recharge", func(r *fit.Result) float64 { return r.ShieldRegenPeak }, unit(FitFmt1, " HP/s"), false},
		{"Shield boosting", func(r *fit.Result) float64 { return r.ShieldBoostRate }, unit(FitFmt1, " HP/s"), false},
		{"Armor repair", func(r *fit.Result) float64 { return r.ArmorRepairRate }, unit(FitFmt1, " HP/s"), false},
		{"Capacitor", func(r *fit.Result) float64 { return r.CapacitorCapacity }, unit(FitFmt1, " GJ"), false},
		{"Cap recharge", func(r *fit.Result) float64 { return r.CapacitorPeakRecharge }, unit(FitFmt1, " GJ/s"), false},
		{"Cap use", func(r *fit.Result) float64 { return r.CapacitorDraw }, unit(FitFmt1, " GJ/s"), true},
		{"Powergrid", func(r *fit.Result) float64 { return r.PowergridMax }, unit(FitFmt1, " MW"), false},
		{"CPU", func(r *fit.Result) float64 { return r.CPUMax }, unit(FitFmt1, " tf"), false},
		{"Powergrid used", func(r *fit.Result) float64 { return r.PowergridUsed }, unit(FitFmt1, " MW"), true},
		{"CPU used", func(r *fit.Result) float64 { return r.CPUUsed }, unit(FitFmt1, " tf"), true},
		{"Weapon optimal", weapon(func(w fit.WeaponReach) float64 { return w.Optimal }), km, false},
		{"Weapon falloff", weapon(func(w fit.WeaponReach) float64 { return w.Falloff }), km, false},
		{"Tracking", weapon(func(w fit.WeaponReach) float64 { return w.Tracking }), func(v float64) string { return fmt.Sprintf("%.4f rad/s", v) }, false},
		{"Missile range", weapon(func(w fit.WeaponReach) float64 { return w.Range }), km, false},
		{"Explosion radius", weapon(func(w fit.WeaponReach) float64 { return w.ExplosionRadius }), unit(FitFmt0, " m"), true},
		{"Explosion velocity", weapon(func(w fit.WeaponReach) float64 { return w.ExplosionVelocity }), unit(FitFmt0, " m/s"), false},
		{"Speed", func(r *fit.Result) float64 { return r.Velocity }, unit(FitFmt0, " m/s"), false},
		{"Align time", func(r *fit.Result) float64 { return r.AlignSeconds }, unit(FitFmt1, " s"), true},
		{"Signature radius", func(r *fit.Result) float64 { return r.SignatureRadius }, unit(FitFmt0, " m"), true},
		{"Targeting range", func(r *fit.Result) float64 { return r.MaxTargetRange }, km, false},
		{"Scan resolution", func(r *fit.Result) float64 { return r.ScanResolution }, unit(FitFmt0, " mm"), false},
		{"Sensor strength", func(r *fit.Result) float64 { return r.SensorStrength }, FitFmt1, false},
		{"Drone bandwidth", func(r *fit.Result) float64 { return r.DroneBandwidth }, unit(FitFmt1, " Mbit/s"), false},
		{"Cargo hold", func(r *fit.Result) float64 { return r.CargoCapacity }, unit(FitFmt1, " m³"), false},
	}
	var out []FitImplantEffect
	for _, st := range stats {
		from, to := st.get(base), st.get(with)
		if from == to || from == 0 {
			continue
		}
		pct := (to - from) / from * 100
		if pct > -0.05 && pct < 0.05 {
			continue
		}
		out = append(out, FitImplantEffect{
			Label: st.label,
			From:  st.format(from),
			To:    st.format(to),
			Delta: fmt.Sprintf("%+.1f%%", pct),
			Good:  (to > from) != st.lower,
		})
	}
	return out
}

// FitBarRow is one resource bar (powergrid, CPU).
type FitBarRow struct {
	Label string
	Used  string
	Max   string
	Left  string
	Pct   float64 // bar fill, 0..100
	Over  bool
}

// FitResistRow is one tank layer's line.
type FitResistRow struct {
	Layer     string
	Fig       string // the layer's FitFigure key
	HP        string
	EM        string
	Thermal   string
	Kinetic   string
	Explosive string
	EHP       string
	Resists   []FitResistCell // the four resists in EM, thermal, kinetic, explosive order
}

// ResistRow is the layer as the shared ui-resists partial draws it:
// its hit points and effective hit points under its name.
func (r FitResistRow) ResistRow() itemsheet.ResistRow {
	out := itemsheet.ResistRow{Layer: r.Layer, HP: r.HP + " HP · " + r.EHP + " EHP", Fig: r.Fig}
	for _, c := range r.Resists {
		out.Cells = append(out.Cells, itemsheet.ResistCell{Kind: c.Kind, Pct: c.Pct, Text: c.Text})
	}
	return out
}

// FitResistCell is one resist chip: its damage type (the chip's
// colour), its text and its fill (0..100).
type FitResistCell struct {
	Kind string // "em", "th", "kin", "exp"
	Text string
	Pct  float64
}

// FitTile is one hardpoint tile under the slot ring.
type FitTile struct {
	Label string
	Value string
	Over  bool
}

// FitGauge is one bar of the Fitting card: its glyph (fit-g), the
// figure key an edit's change chip lands on ("" for none), the bar.
type FitGauge struct {
	Glyph string
	Fig   string
	Row   FitBarRow
}

// FitStatsView is the fitting stat panel, preformatted.
type FitStatsView struct {
	Powergrid FitBarRow
	CPU       FitBarRow
	Align     string
	Velocity  string
	Signature string
	Capacitor string // capacity
	CapPeak   string
	CapDraw   string
	CapInject string // capacitor boosters, empty without one
	// CapDrained and CapGiven are other ships' neutralizers and
	// nosferatus taking capacitor and their transmitters giving it;
	// RemoteRep is their remote repair by layer. Each is "" without.
	CapDrained string
	CapGiven   string
	RemoteRep  string
	// The damage-at-range chart (FitRange): its data, the inline
	// sparkline's points and the axis end; empty without damage.
	RangeJSON  string
	RangeSpark string
	RangeEnd   string
	CapState   string
	CapStable  bool
	// CapChip and CapChipLabel are the capacitor in its glance tile:
	// "Stable" or the stable level under "Cap stable", or how
	// long it lasts under "Cap lasts".
	CapChip      string
	CapChipLabel string
	TurretDPS    string
	MissileDPS   string
	DroneDPS     string
	SmartbombDPS string // "" when no smartbomb is fitted
	TotalDPS     string
	SpooledDPS   string // "" without a spool-up weapon
	SpoolTime    string
	SpoolVolley  string // volley at full spool
	SpoolAvg     string // average DPS from the first shot to full spool
	// The figures-over-time chart (FitRamp): its data and the inline
	// sparkline's points; empty without anything that ramps.
	RampJSON  string
	RampSpark string
	// CapJSON is the capacitor chart's data (FitCap); empty when
	// nothing on the fit uses or injects capacitor.
	CapJSON string
	// TankJSON is the tank-under-fire chart's starting data (FitTank:
	// an even mix at the fit's own damage); empty without hit points.
	TankJSON string
	// LockJSON is the lock time modeler's data (FitLock); empty for a
	// fit that cannot lock.
	LockJSON      string
	Breacher      string // "" without a breacher pod loaded
	TurretVolley  string
	MissileVolley string
	DroneVolley   string
	TotalVolley   string
	NeutDrain     string
	NosDrain      string
	CapNosState   string // the capacitor with nosferatu gaining; "" without
	Bomb          string
	Doomsday      string
	// Logistics and mining rows; each "" when the fit does none.
	LogiShield     string
	LogiArmor      string
	LogiArmorSpool string
	LogiArmorAvg   string // average from the first cycle to full ramp
	LogiHull       string
	LogiCap        string
	MineOre        string
	MineIce        string
	MineGas        string
	MineWaste      string
	Tank           []FitResistRow
	EHPOmni        string
	ShieldReg      string
	ShieldBoost    string
	ArmorRep       string
	HullRep        string
	TargetRng      string
	ScanRes        string
	Sensor         string
	LockedTgts     string
	FighterDPS     string // "" on a hull without fighter tubes
	FighterVolley  string
	FighterSalvo   string // "" without a salvo ability launched
	Calibration    string
	CalibOver      bool
	SlotLine       string // "High 3/3 · Medium 2/3 · Low 1/2 · Rigs 0/3"
	SlotsOver      bool
	Tiles          []FitTile // turrets, launchers, calibration under the ring
	// Gauges are the Fitting card's bars under the tiles: powergrid
	// and CPU.
	Gauges   []FitGauge
	Problems []string // why the fit doesn't fit, one short line each
	// Figures is the headline stats as numbers (JSON), so the
	// editor can show what an edit moved and preview a candidate.
	Figures string
	// DamageFrom is where the damage comes from, only the sources
	// that deal any ("missiles 33.1 DPS, 205 volley"); "" without
	// damage. The EHP tile's second line is the layer that repairs
	// the most per second, shield by default since every ship
	// recharges it: TankRate is its rate ("49.1 HP/s"), TankGlyph its
	// glyph name and TankName its name ("armor repair"), for the
	// tooltip and screen readers. HullRepOn says the fit repairs its
	// hull at all, so the row shows only then.
	DamageFrom string
	// DamageMix is the damage by type, the four types in game order,
	// only those the fit deals.
	DamageMix []FitDamageShare
	TankRate  string
	TankGlyph string
	TankName  string
	HullRepOn bool
}

// TankView is the Defense panel's layers in the shared full resist
// layout (ui-resists).
func (v FitStatsView) TankView() itemsheet.ResistsView {
	out := itemsheet.ResistsView{Full: true}
	for _, r := range v.Tank {
		out.Rows = append(out.Rows, r.ResistRow())
	}
	return out
}

// FitFigure is one stat the editor compares between two
// simulations: key matches a data-fit-fig anchor in the stat
// panel, Unit and Dec format the change, Hi says a rise is good.
type FitFigure struct {
	Key  string  `json:"k"`
	V    float64 `json:"v"`
	Unit string  `json:"u"`
	Dec  int     `json:"d"`
	Hi   bool    `json:"hi"`
}

// fitFigures lists the stats an edit can visibly move, in the
// order the stat panel shows them.
func fitFigures(res *fit.Result) []FitFigure {
	fin := func(v float64) float64 {
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return 0
		}
		return v
	}
	f := []FitFigure{
		{"dps", res.DPS, "DPS", 1, true},
		{"volley", res.Volley, "volley", 0, true},
		{"pg", res.PowergridMax - res.PowergridUsed, "MW", 1, true},
		{"cpu", res.CPUMax - res.CPUUsed, "tf", 1, true},
		{"cal", res.CalibrationMax - res.CalibrationUsed, "calibration", 0, true},
		{"cap", res.CapacitorCapacity, "GJ", 0, true},
		{"cappeak", res.CapacitorPeakRecharge, "GJ/s", 1, true},
		{"capuse", res.CapacitorDraw, "GJ/s", 1, false},
		{"capinject", res.CapacitorInjection, "GJ/s", 1, true},
		{"ehp", res.EHP.Omni, "EHP", 0, true},
		{"shieldhp", res.ShieldHP, "HP", 0, true},
		{"armorhp", res.ArmorHP, "HP", 0, true},
		{"hullhp", res.HullHP, "HP", 0, true},
		{"shieldreg", res.ShieldRegenPeak, "HP/s", 1, true},
		{"shieldboost", res.ShieldBoostRate, "HP/s", 1, true},
		{"armorrep", res.ArmorRepairRate, "HP/s", 1, true},
		{"hullrep", res.HullRepairRate, "HP/s", 1, true},
		{"speed", res.Velocity, "m/s", 0, true},
		{"align", res.AlignSeconds, "s", 1, false},
		{"sig", res.SignatureRadius, "m", 0, false},
		{"range", res.MaxTargetRange / 1000, "km", 1, true},
		{"scanres", res.ScanResolution, "mm", 0, true},
		{"sensor", res.SensorStrength, "", 1, true},
		{"locks", res.MaxLockedTargets, "", 0, true},
		{"cargo", res.CargoCapacity, "m³", 1, true},
	}
	for i := range f {
		f[i].V = fin(f[i].V)
	}
	return f
}

// FitMissingSkill is one unmet requirement for the chosen pilot.
type FitMissingSkill struct {
	Name string
	Have int
	Need int
}

// FitSimView is the workbench fragment (and its server-rendered
// first paint inside the Fittings page).
// FitCloneOption is one entry in the editor's Clone dropdown:
// the active clone (ID 0) or one of the pilot's jump clones.
type FitCloneOption struct {
	ID       int64
	Name     string // "Active clone" or the clone's name + location
	Implants int    // implant count, shown in the label
}

// FitImplantSlot is one of the clone's ten implant slots as the
// workbench shows it: what is plugged in (TypeID 0 = empty),
// whether the fit overrides the clone there, and whether the pilot
// lacks the skills to use it.
type FitImplantSlot struct {
	Slot       int
	TypeID     int64
	Name       string
	Overridden bool
	Missing    bool
}

type FitSimView struct {
	// ReadOnly renders the workbench as a mirror (public fit pages):
	// same look, no editing affordances (fit_workbench.html).
	ReadOnly bool
	Cost     *FitCostView
	HasShip  bool
	// ShipStills: the viewer turned the 3D ship off (WithStaticHologram),
	// so pictures of ships on the page, the info drawer's included, are
	// line drawings.
	ShipStills bool
	DataNote   string // ship data still downloading, skills still warming, ...
	ShipID     int64
	ShipName   string
	FitName    string
	PilotID    int64
	PilotLabel string
	StateJSON  string // canonical fit document for the editor script
	// Boosts are the fleet boost picker rows; BuffsActing says what
	// every burst acting on the fit does, the fit's own included.
	Boosts      []FitBoostRow
	BuffsActing []string
	// BoostDefault is the charge a new fleet boost starts with.
	BoostDefault int64
	// Projected is the fleet effect rows (modules other ships run on
	// the fit) and ProjectedChoices the picker that adds one.
	Projected        []FitProjectedRow
	ProjectedChoices []FitProjectedGroup
	// EnvGroups feeds the system effect picker; Env is the chosen
	// environment, EnvName its label, and EnvEffects what it changes
	// on this fit (empty when nothing).
	EnvGroups  []FitEnvGroup
	Env        int64
	EnvName    string
	EnvEffects []FitImplantEffect
	// CloneID is the selected clone (0 = active clone); Clones
	// feeds the Clone dropdown; Implants is the ten slots (clone
	// plus the fit's overrides); ImplantNote covers warming /
	// re-login states.
	CloneID     int64
	Clones      []FitCloneOption
	Implants    []FitImplantSlot
	ImplantNote string
	// ImplantEffects is what the implants change on this fit's stats.
	ImplantEffects  []FitImplantEffect
	Groups          []FitSlotGroup
	Visual          *FitVisualView // in-game-style ship + slot rings
	DroneBWNum      float64        // drone bandwidth (for the fittable filter)
	DroneBayNum     float64        // drone bay m3 (for the fittable filter)
	FighterTubesNum int            // fighter tubes (for the fittable filter)
	// What the hull has left, for the search rows that will not fit.
	CPULeftNum, PGLeftNum, CalLeftNum float64
	// SupportsSubsystems: the hull is a strategic cruiser (SDE
	// group), so the subsystem ring, group, and search family show.
	SupportsSubsystems bool
	// RestrictedJSON maps restricted module type IDs to their
	// requirement label ("Dreadnoughts"), for the client-side
	// add guard and drag highlighting.
	RestrictedJSON string
	ChargeSets     []FitChargeSet
	Stats          *FitStatsView
	Missing        []FitMissingSkill
	Notes          []string // plain-language modeling notes
}

// WithStaticHologram is the view with its hologram as the line still
// only, and ShipStills set, for a viewer who turned the 3D view off. It copies what it
// changes, so a view shared between requests (a stored public fit
// page) is never touched.
func (v *FitSimView) WithStaticHologram() *FitSimView {
	if v == nil {
		return v
	}
	out := *v
	out.ShipStills = true
	if v.Visual != nil && v.Visual.Holo != nil {
		vis, h := *v.Visual, *v.Visual.Holo
		h.Static = true
		vis.Holo = &h
		out.Visual = &vis
	}
	return &out
}

// fitTypeIDs collects every type a fit document touches.
func FitDocTypeIDs(doc *FitDoc) []int64 {
	ids := []int64{doc.ShipTypeID}
	for _, it := range doc.Items {
		ids = append(ids, it.TypeID)
	}
	ids = append(ids, doc.LoadedCharges()...)
	for _, p := range doc.Projected {
		ids = append(ids, p.Type)
	}
	if doc.Env > 0 {
		ids = append(ids, doc.Env)
	}
	return ids
}

// FitPilotLevels resolves the simulate request's pilot levels:
// pilotID 0 is the All-V view (every published skill at V); otherwise the pilot's trained
// skills load from their stored snapshot. The second return is a
// note when the pilot's skill snapshot hasn't landed yet. The
// caller owns pilot labeling and ownership checks.
func (app *Builder) FitPilotLevels(ctx context.Context, pilotID int64, snap *fit.Snapshot, doc *FitDoc) (map[int64]int, string) {
	// Every skill's dogma joins the snapshot, so support skills the
	// fit's items never name still apply.
	allSkills, err := fit.WithAllSkills(ctx, app.queries, snap)
	if err != nil {
		logging.Errorf("fittings sim: load skill dogma: %v", err)
	}
	if pilotID == 0 {
		itemIDs := make([]int64, 0, len(doc.Items))
		for _, it := range doc.Items {
			itemIDs = append(itemIDs, it.TypeID)
		}
		levels := fit.AllVSkillLevels(snap, doc.ShipTypeID, itemIDs)
		for _, id := range allSkills {
			levels[id] = 5
		}
		return levels, ""
	}
	var skills esi.Skills
	if !app.env.LoadSnapshot(ctx, pilotID, esi.SnapSkills, &skills) {
		return map[int64]int{}, "This pilot's skills are still on their way in. The fit below is calculated with no skills applied."
	}
	return ActiveSkillLevels(skills), ""
}

// FitPilotImplants resolves the simulate request's implant set. pilotID
// 0 (All V) has no character and so no implants; cloneID 0 is the
// active clone, otherwise the matching jump clone. Clone labels fall
// back to "Jump clone #<last 4 digits>" when ESI carries no name. Reads
// worker-warmed snapshots only. The second return is the effective
// clone ID (unknown IDs fall back to active); the note covers warming
// and re-login states.
func (app *Builder) FitPilotImplants(ctx context.Context, pilotID, cloneID int64) (ids []int64, effectiveClone int64, clones []FitCloneOption, note string) {
	if pilotID == 0 {
		return nil, 0, nil, ""
	}
	var active esi.Implants
	var jc esi.Clones
	activeOK := app.env.LoadSnapshot(ctx, pilotID, esi.SnapImplants, &active)
	clonesOK := app.env.LoadSnapshot(ctx, pilotID, esi.SnapClones, &jc)
	if !activeOK || !clonesOK {
		if app.env.SnapshotRoleMissing(ctx, pilotID, esi.SnapImplants) {
			return nil, 0, nil, "This character was linked before EveSynapse asked for clone access. Sign in again to enable implants."
		}
		return nil, 0, nil, "This pilot's implant data is still on its way in. The fit below is calculated with no implants applied."
	}
	// Names the pilot gave their clones on the character sheet
	// (ESI has no naming API), so the dropdown reads the same.
	customNames := map[int64]string{}
	if userID := app.env.UserID(ctx); userID != 0 {
		if rows, err := app.queries.ListCloneNames(ctx, db.ListCloneNamesParams{UserID: userID, CharacterID: pilotID}); err != nil {
			logging.Errorf("fittings sim: clone names for character %d: %v", pilotID, err)
		} else {
			for _, r := range rows {
				customNames[r.CloneID] = strings.TrimSpace(r.CustomName)
			}
		}
	}
	clones = []FitCloneOption{{ID: 0, Name: "Active clone", Implants: len(active)}}
	for _, c := range jc.JumpClones {
		name := strings.TrimSpace(c.Name)
		if cn := customNames[c.JumpCloneID]; cn != "" {
			name = cn
		} else if name == "" || name == "Jump clone" {
			// EVE doesn't let players name jump clones, so ESI's
			// name field is usually empty or generic. Fall back to
			// the clone ID's last four digits so the dropdown
			// options stay distinguishable. A real custom name is
			// always kept. The implant count is NOT folded in here:
			// both the workbench template and handleFitClonesJSON
			// append " (n)" themselves, so it appears exactly once.
			name = fmt.Sprintf("Jump clone #%04d", c.JumpCloneID%10000)
		}
		loc := app.env.LocationTitle(ctx, c.LocationID, c.LocationType)
		clones = append(clones, FitCloneOption{
			ID:       c.JumpCloneID,
			Name:     name + " — " + loc,
			Implants: len(c.Implants),
		})
	}
	ids = append(ids, active...)
	for _, c := range jc.JumpClones {
		if cloneID != 0 && c.JumpCloneID == cloneID {
			ids = append([]int64{}, c.Implants...)
			effectiveClone = cloneID
			break
		}
	}
	return ids, effectiveClone, clones, ""
}

// BuildFitSimView runs the engine for one document and pilot and
// shapes the result for the workbench template. pilotID 0 = All V.
// ShipSupportsSubsystems reports whether the hull can fit
// subsystems. The four subsystem slots are a class rule, not a
// hull attribute, so the data-driven signal is the ship's SDE
// group: Strategic Cruiser. No hull list.
func (app *Builder) ShipSupportsSubsystems(ctx context.Context, snap *fit.Snapshot, shipTypeID int64) bool {
	gid, ok := snap.Groups[shipTypeID]
	if !ok || gid == 0 {
		return false
	}
	names := app.env.CachedGroupNames(ctx, []int64{gid})
	return names[gid] == "Strategic Cruiser"
}

func (app *Builder) BuildFitSimView(ctx context.Context, doc *FitDoc, pilotID int64, pilotLabel string, cloneID int64) *FitSimView {
	view := &FitSimView{PilotID: pilotID, FitName: doc.Name}
	state, _ := json.Marshal(doc)
	view.StateJSON = string(state)
	// What the fit costs, the one composition every page shows.
	// (split by part once the lines' families are known, below).
	view.Cost = app.FitCost(ctx, doc, nil)
	if doc.ShipTypeID <= 0 {
		return view
	}

	// The engine's inputs: the pilot's clone and skills, the boosts
	// and the fitted lines (LoadFitRun, shared with the charge
	// drawer's figures).
	run, dataNote := app.LoadFitRun(ctx, doc, pilotID, cloneID)
	view.CloneID = run.Clone
	view.Clones = run.Clones
	view.ImplantNote = run.ImplantNote
	if run.Snap == nil {
		view.DataNote = dataNote
		return view
	}
	view.HasShip = true
	snap, slots, levels, familyOf, engineItems := run.Snap, run.Slots, run.Levels, run.FamilyOf, run.Items
	implantIDs, typeIDs, bursts, fleet := run.Implants, run.TypeIDs, run.Bursts, run.Fleet
	view.SupportsSubsystems = app.ShipSupportsSubsystems(ctx, snap, doc.ShipTypeID)
	view.PilotLabel = pilotLabel
	if run.LevelNote != "" {
		view.DataNote = run.LevelNote
	}
	view.Boosts = run.BoostRows
	if bursts != nil && len(bursts.Charges) > 0 {
		view.BoostDefault = bursts.Charges[0].TypeID
	}
	if len(doc.Boosts) > 0 || len(doc.Projected) > 0 {
		state, _ := json.Marshal(doc) // checked boosts and fleet effects
		view.StateJSON = string(state)
	}
	res := run.Compute(doc, doc.Charges)
	for _, b := range res.Buffs {
		w := FitBuffWord(bursts, b.ID, b.Value)
		switch {
		case b.System:
			w += " (the system's weather)"
		case !b.Fleet:
			w += " (this fit's burst)"
		}
		view.BuffsActing = append(view.BuffsActing, w)
	}
	if len(implantIDs) > 0 {
		base := fit.ComputeProjected(snap, doc.ShipTypeID, engineItems, levels, doc.Charges, nil, fleet, doc.Env, run.Projected)
		view.ImplantEffects = FitImplantEffects(base, res)
	}
	view.EnvGroups, view.Env = FitEnvGroups(), doc.Env
	if doc.Env > 0 {
		view.EnvName = FitEnvName(doc.Env)
		outside := fit.ComputeProjected(snap, doc.ShipTypeID, engineItems, levels, doc.Charges, implantIDs, fleet, 0, run.Projected)
		view.EnvEffects = FitImplantEffects(outside, res)
	}

	// Names for everything the fragment prints.
	names := app.env.CachedTypeNames(ctx, typeIDs)
	nameOf := func(id int64) string {
		if n, ok := names[id]; ok && n != "" {
			return n
		}
		return fmt.Sprintf("Type #%d", id)
	}
	view.ShipID = doc.ShipTypeID
	view.ShipName = nameOf(doc.ShipTypeID)
	view.Projected = FitProjectedRows(snap, doc, nameOf)
	view.ProjectedChoices = app.FitProjectedChoices(ctx)
	for _, s := range slots {
		if s.TypeID > 0 {
			s.Name = nameOf(s.TypeID)
			s.Missing = pilotID != 0 && !FitSkillsMet(snap, s.TypeID, levels)
		}
		view.Implants = append(view.Implants, s)
	}

	view.Groups = FitBuildGroups(res, doc, snap, familyOf, nameOf, view.SupportsSubsystems)
	view.Cost = app.FitCost(ctx, doc, func(id int64) string { return familyOf[id] })
	view.Cost.Multibuy = FitMultibuy(doc, func(id int64) string { return names[id] })
	view.Visual = FitBuildVisual(res, doc, snap, familyOf, nameOf, view.SupportsSubsystems)
	view.DroneBWNum = res.DroneBandwidth
	view.DroneBayNum = res.DroneBayCapacity
	view.FighterTubesNum = res.FighterTubes
	view.CPULeftNum = res.CPUMax - res.CPUUsed
	view.PGLeftNum = res.PowergridMax - res.PowergridUsed
	view.CalLeftNum = res.CalibrationMax - res.CalibrationUsed
	view.ChargeSets = app.FitBuildChargeSets(ctx, doc, snap, nameOf)
	takes := make(map[int64]bool, len(view.ChargeSets))
	for _, cs := range view.ChargeSets {
		takes[cs.WeaponID] = true
	}
	for i := range view.Visual.Slots {
		view.Visual.Slots[i].TakesCharge = view.Visual.Slots[i].Filled && takes[view.Visual.Slots[i].TypeID]
	}
	view.Stats = FitBuildStats(res)
	if rd, js, spark := FitRange(res, nameOf); rd != nil {
		view.Stats.RangeJSON, view.Stats.RangeSpark = js, spark
		view.Stats.RangeEnd = FitFmt1(rd.EndKm) + " km"
	}
	// Implants count toward the pilot's missing skills like modules.
	skillItems := append([]fit.ItemInput{}, engineItems...)
	for _, id := range implantIDs {
		skillItems = append(skillItems, fit.ItemInput{TypeID: id, Quantity: 1})
	}
	view.Missing = FitMissingList(ctx, app, snap, doc, skillItems, levels, pilotID)
	view.Notes = FitPlainNotes(res.Unmodeled, res.UnmodeledBy, nameOf)
	view.RestrictedJSON = app.FitRestrictedJSON(ctx, res.Restricted, nameOf)
	for _, r := range res.Restricted {
		view.Notes = append(view.Notes,
			fmt.Sprintf("%s can only be fitted to %s.", nameOf(r.TypeID), app.FitRestrictionLabel(ctx, r)))
	}
	if len(res.OverGroupLimit) > 0 {
		gids := make([]int64, 0, len(res.OverGroupLimit))
		for _, g := range res.OverGroupLimit {
			gids = append(gids, g.GroupID)
		}
		names := app.env.CachedGroupNames(ctx, gids)
		for _, g := range res.OverGroupLimit {
			name := names[g.GroupID]
			if name == "" {
				name = "module of this group"
			}
			view.Notes = append(view.Notes,
				fmt.Sprintf("Only %d %s can be fitted per ship; %d are fitted.", g.Allowed, name, g.Fitted))
		}
	}
	return view
}

// FitRun is one fit document made ready for the engine for a pilot
// and clone: the snapshot, the pilot's skill levels, the effective
// implants, the boosts acting on it and the fitted lines as engine
// inputs (cargo never reaches the engine). The workbench
// (BuildFitSimView) and the charge drawer (FitChargeStats) both run
// the engine from one, so their figures cannot drift apart.
type FitRun struct {
	Snap        *fit.Snapshot // nil when the ship data could not be read
	TypeIDs     []int64       // the types the snapshot was loaded for
	Items       []fit.ItemInput
	FamilyOf    map[int64]string
	Levels      map[int64]int
	LevelNote   string
	Slots       []FitImplantSlot // the clone's slots after the document's overrides
	Implants    []int64          // what those slots hold
	Clone       int64            // the clone the implants come from
	Clones      []FitCloneOption
	ImplantNote string
	Bursts      *fit.BurstData
	Fleet       []fit.BuffValue
	BoostRows   []FitBoostRow
	Projected   []fit.ProjectedInput // the fleet effects acting on the fit
}

// Compute runs the engine over the prepared fit with charges loaded
// (weapon type -> charge type).
func (r *FitRun) Compute(doc *FitDoc, charges map[int64]int64) *fit.Result {
	return r.ComputeItems(doc, r.Items, charges)
}

// ComputeItems is Compute over other engine inputs for the same fit
// (the run's own, changed).
func (r *FitRun) ComputeItems(doc *FitDoc, items []fit.ItemInput, charges map[int64]int64) *fit.Result {
	return fit.ComputeProjected(r.Snap, doc.ShipTypeID, items, r.Levels, charges, r.Implants, r.Fleet, doc.Env, r.Projected)
}

// LoadFitRun prepares doc for the engine, loading extra types into
// the snapshot alongside the document's own. On the way it bounds
// the document's fitted quantities (SanitizeFitDoc) and checks its
// boosts. When the ship data cannot be read the run has no snapshot
// and the note says why.
func (app *Builder) LoadFitRun(ctx context.Context, doc *FitDoc, pilotID, cloneID int64, extra ...int64) (*FitRun, string) {
	run := &FitRun{}
	if doc.ShipTypeID <= 0 {
		return run, ""
	}
	// Implants resolve before the snapshot load so their SDE
	// types join the bounded type list.
	implantIDs, clone, clones, implantNote := app.FitPilotImplants(ctx, pilotID, cloneID)
	run.Clone, run.Clones, run.ImplantNote = clone, clones, implantNote
	typeIDs := FitDocTypeIDs(doc)
	typeIDs = append(typeIDs, implantIDs...)
	for _, id := range doc.Implants {
		if id > 0 {
			typeIDs = append(typeIDs, id)
		}
	}
	bursts, err := fit.Bursts(ctx, app.queries)
	if err != nil {
		logging.Errorf("fittings sim: load burst data: %v", err)
	}
	typeIDs = append(typeIDs, FitBoostTypeIDs(doc, bursts)...)
	typeIDs = append(typeIDs, extra...)
	run.TypeIDs = typeIDs
	snap, err := fit.LoadSnapshot(ctx, app.queries, typeIDs)
	if err != nil {
		logging.Errorf("fittings sim: load snapshot for ship %d: %v", doc.ShipTypeID, err)
		return run, "Something went wrong reading the ship data. Check the server log."
	}
	if len(snap.Attrs[doc.ShipTypeID]) == 0 {
		return run, "The ship and module data is still downloading. Give it a little while and try again."
	}
	// Bound the document's fitted quantities now that the
	// snapshot can classify its lines: every consumer (engine
	// inputs, slot groups, the visual) trusts the counts it is
	// handed.
	SanitizeFitDoc(doc, snap)

	run.Slots = FitResolveImplantSlots(snap, implantIDs, doc.Implants)
	for _, s := range run.Slots {
		if s.TypeID > 0 {
			run.Implants = append(run.Implants, s.TypeID)
		}
	}
	run.Levels, run.LevelNote = app.FitPilotLevels(ctx, pilotID, snap, doc)

	// Classify the fit's lines; only fitted families reach the
	// engine (cargo is display-only). Modules expand per state:
	// identical modules in different states simulate as separate
	// engine inputs so each binds only its state's categories.
	run.FamilyOf = make(map[int64]string, len(doc.Items))
	run.Items = make([]fit.ItemInput, 0, len(doc.Items))
	for _, it := range doc.Items {
		run.FamilyOf[it.TypeID] = FitSlotFamilyOf(snap, it.TypeID)
		if !FitFamilyFitted(it.FamilyIn(run.FamilyOf)) {
			continue
		}
		run.Items = append(run.Items, FitLineEngineItems(snap, it)...)
	}
	ApplyFighterTubes(run.Items, snap, doc.FighterTubes)
	snap.Bursts = bursts
	run.Bursts = bursts
	run.Fleet, run.BoostRows = FitFleetBoosts(snap, doc, app.fitAllSkillIDs(ctx, snap))
	run.Projected = fitProjectedInputs(snap, doc)
	run.Snap = snap
	return run, ""
}

// FitRestrictionLabel renders a fit.Restriction's requirement in
// plain language: "Dreadnoughts", "the Rorqual", or "X or Y".
func (app *Builder) FitRestrictionLabel(ctx context.Context, r fit.Restriction) string {
	var parts []string
	if len(r.NeedGroup) > 0 {
		gids := make([]int64, 0, len(r.NeedGroup))
		gids = append(gids, r.NeedGroup...)
		names := app.env.CachedGroupNames(ctx, gids)
		for _, g := range r.NeedGroup {
			if n, ok := names[g]; ok && n != "" {
				parts = append(parts, pluralGroup(n))
			}
		}
	}
	for _, t := range r.NeedType {
		names := app.env.CachedTypeNames(ctx, []int64{t})
		if n, ok := names[t]; ok && n != "" {
			parts = append(parts, "the "+n)
		}
	}
	if len(parts) == 0 {
		return "specific ships"
	}
	return strings.Join(parts, " or ")
}

// pluralGroup names a ship group in the plural: "Dreadnoughts",
// "Force Auxiliaries".
func pluralGroup(n string) string {
	if len(n) > 1 && strings.HasSuffix(n, "y") && !strings.ContainsRune("aeiou", rune(n[len(n)-2])) {
		return n[:len(n)-1] + "ies"
	}
	return n + "s"
}

// FitRestrictedJSON builds the client-side restriction map:
// module type ID -> requirement label.
func (app *Builder) FitRestrictedJSON(ctx context.Context, rs []fit.Restriction, nameOf func(int64) string) string {
	if len(rs) == 0 {
		return "{}"
	}
	m := make(map[string]string, len(rs))
	for _, r := range rs {
		m[strconv.FormatInt(r.TypeID, 10)] = app.FitRestrictionLabel(ctx, r)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// EngineItemsAll returns engine inputs plus charge types, for
// requirement gathering (ammo skills count too).
func EngineItemsAll(engineItems []fit.ItemInput, doc *FitDoc) []fit.ItemInput {
	out := append([]fit.ItemInput{}, engineItems...)
	for _, charge := range doc.LoadedCharges() {
		out = append(out, fit.ItemInput{TypeID: charge, Quantity: 1})
	}
	return out
}

// FitResolveImplantSlots lays the clone's implants into their slots
// (by the implantness attribute) and applies the fit's overrides.
// An override naming a type that isn't an implant for that slot is
// ignored, as is a clone implant whose slot the SDE doesn't know.
func FitResolveImplantSlots(snap *fit.Snapshot, clone []int64, overrides map[int]int64) []FitImplantSlot {
	slots := make([]FitImplantSlot, FitImplantSlots)
	for i := range slots {
		slots[i].Slot = i + 1
	}
	slotOf := func(id int64) int {
		return int(snap.Attrs[id][FitAttrImplantness])
	}
	for _, id := range clone {
		if n := slotOf(id); n >= 1 && n <= FitImplantSlots {
			slots[n-1].TypeID = id
		}
	}
	for n, id := range overrides {
		if n < 1 || n > FitImplantSlots || (id > 0 && slotOf(id) != n) {
			continue
		}
		slots[n-1].TypeID = id
		slots[n-1].Overridden = true
	}
	return slots
}

// FitSkillsMet reports whether levels cover every skill requirement
// of typeID the snapshot knows, prerequisites included.
func FitSkillsMet(snap *fit.Snapshot, typeID int64, levels map[int64]int) bool {
	seen := map[int64]bool{}
	queue := []int64{typeID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, req := range snap.Requirements[id] {
			if int64(levels[req.SkillTypeID]) < req.Level {
				return false
			}
			queue = append(queue, req.SkillTypeID)
		}
	}
	return true
}

// FitMissingList names the missing skills for a real pilot (the
// All-V view never misses anything).
func FitMissingList(ctx context.Context, app *Builder, snap *fit.Snapshot, doc *FitDoc, engineItems []fit.ItemInput, levels map[int64]int, pilotID int64) []FitMissingSkill {
	if pilotID == 0 {
		return nil
	}
	need := make(map[int64]int64)
	seenType := map[int64]bool{}
	queue := []int64{doc.ShipTypeID}
	for _, it := range EngineItemsAll(engineItems, doc) {
		queue = append(queue, it.TypeID)
	}
	for len(queue) > 0 {
		typeID := queue[0]
		queue = queue[1:]
		if seenType[typeID] {
			continue
		}
		seenType[typeID] = true
		for _, req := range snap.Requirements[typeID] {
			if need[req.SkillTypeID] < req.Level {
				need[req.SkillTypeID] = req.Level
			}
			queue = append(queue, req.SkillTypeID)
		}
	}
	var ids []int64
	for skillID, lvl := range need {
		if int64(levels[skillID]) < lvl {
			ids = append(ids, skillID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	names := app.env.CachedTypeNames(ctx, ids)
	out := make([]FitMissingSkill, 0, len(ids))
	for _, skillID := range ids {
		name := names[skillID]
		if name == "" {
			name = fmt.Sprintf("Type #%d", skillID)
		}
		out = append(out, FitMissingSkill{Name: name, Have: levels[skillID], Need: int(need[skillID])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FitSubsystemSlots is a strategic cruiser's subsystem count: one
// per kind (the hull's maxSubSystems attribute still says 5 from the
// old five-kind design).
const FitSubsystemSlots = 4

func subsystemCount(chips []FitSlotChip) int {
	n := 0
	for _, c := range chips {
		n += c.Qty
	}
	return n
}

// FitBuildGroups shapes the slot grid from the engine result and
// the document's own lines.
func FitBuildGroups(res *fit.Result, doc *FitDoc, snap *fit.Snapshot, familyOf map[int64]string, nameOf func(int64) string, supportsSubsystems bool) []FitSlotGroup {
	chips := map[string][]FitSlotChip{}
	slotTotals := map[string]int{}
	for _, it := range doc.Items {
		fam := it.FamilyIn(familyOf)
		// Slot families chip at most a rack's worth per line and
		// a bounded total per family, whatever the document
		// claims; bay and cargo lines keep their real counts.
		qty := it.Qty
		if _, isSlot := FitVisualArcs[fam]; isSlot {
			if qty > 8 {
				qty = 8
			}
			if slotTotals[fam]+qty > 16 {
				qty = 16 - slotTotals[fam]
			}
			if qty <= 0 {
				continue
			}
			slotTotals[fam] += qty
		}
		// Uniform resolved state across the line's instances;
		// mixed lines carry "" (no single state to show).
		st, uniform := "", true
		for i := 0; i < qty; i++ {
			s := ""
			if i < len(it.States) {
				s = it.States[i]
			}
			if snap != nil {
				s = fit.NormalizeModuleState(snap, it.TypeID, s)
			}
			if i == 0 {
				st = s
			} else if s != st {
				uniform = false
				break
			}
		}
		if !uniform || FitBayGroup(fam) {
			st = "" // bay items (drones, fighters, cargo) carry no module state
		}
		lineCharge := doc.ChargeAt(&it, 0)
		lines := FitTipLinesCharge(res, snap, it.TypeID, st, lineCharge, FitEffAttrsCharge(res, snap, it.TypeID, st, lineCharge))
		chip := FitSlotChip{TypeID: it.TypeID, Name: nameOf(it.TypeID), Qty: qty, State: st,
			Sub: FitChipSub(lines), TipLines: FitTipLinesString(lines)}
		// The states a fitted line may take, for the phone racks'
		// tap-to-cycle; bay and cargo lines are not fitted, so
		// they carry none.
		if _, isSlot := FitVisualArcs[fam]; isSlot && snap != nil {
			if vs := fit.ModuleValidStates(snap, it.TypeID); len(vs) > 0 {
				chip.StatesCSV = strings.Join(vs, ",")
			}
		}
		if fam == FitFamilyDrone && res != nil {
			for _, dl := range res.DroneLines {
				if dl.TypeID == it.TypeID {
					bwLeft := res.DroneBandwidth - res.DroneBandwidthUsed
					canInc := dl.Active < dl.Carried && res.DronesActive < 5 && (dl.Bandwidth <= 0 || dl.Bandwidth <= bwLeft+1e-9)
					dc := &FitDroneChip{
						Active:    dl.Active,
						Carried:   dl.Carried,
						Bandwidth: FitFmt0(dl.Bandwidth*float64(dl.Active)) + " Mbit",
						CanInc:    canInc,
					}
					if dl.DPS > 0 {
						dc.DPS = FitFmt0(dl.DPS) + " DPS"
					}
					chip.Drone = dc
					break
				}
			}
		}
		if fam == FitFamilyFighter {
			chip.Fighter = fitFighterChip(res, snap, it.TypeID)
		}
		if fam == FitFamilySubsystem && snap != nil {
			chip.SubSlot = int64(snap.Attrs[it.TypeID][fit.AttrSubSystemSlot])
		}
		if it.Cargo && familyOf[it.TypeID] != FitFamilyCargo {
			chip.Home = familyOf[it.TypeID]
		}
		chips[fam] = append(chips[fam], chip)
	}
	for fam := range chips {
		sort.Slice(chips[fam], func(i, j int) bool { return chips[fam][i].Name < chips[fam][j].Name })
	}
	mk := func(key, label string, used, max int, hasMax bool) FitSlotGroup {
		if hasMax && max > 8 {
			max = 8
		}
		g := FitSlotGroup{Key: key, Label: label, Used: used, Max: max, HasMax: hasMax, Chips: chips[key]}
		if hasMax {
			g.Over = used > max
			for i := used; i < max; i++ {
				g.Empty = append(g.Empty, i)
			}
		}
		return g
	}
	droneUsed := 0
	for _, c := range chips[FitFamilyDrone] {
		droneUsed += c.Qty
	}
	fighterCount := 0
	for _, c := range chips[FitFamilyFighter] {
		fighterCount += c.Qty
	}
	cargoCount := 0
	for _, c := range chips[FitFamilyCargo] {
		cargoCount += c.Qty
	}
	groups := []FitSlotGroup{
		mk(FitFamilyHigh, "High slots", res.HighSlotsUsed, res.HighSlots, true),
		mk(FitFamilyMedium, "Mid slots", res.MediumSlotsUsed, res.MediumSlots, true),
		mk(FitFamilyLow, "Low slots", res.LowSlotsUsed, res.LowSlots, true),
		mk(FitFamilyRig, "Rigs", res.RigSlotsUsed, res.RigSlots, true),
	}
	// Subsystems only where they belong: strategic-cruiser hulls.
	// Fitted subsystems still show on any hull so an import never
	// hides modules, but the empty group does not.
	if supportsSubsystems || len(chips[FitFamilySubsystem]) > 0 {
		// A strategic cruiser takes one subsystem of each of the four
		// kinds (core, defensive, offensive, propulsion).
		groups = append(groups, mk(FitFamilySubsystem, "Subsystems", subsystemCount(chips[FitFamilySubsystem]), FitSubsystemSlots, true))
	}
	drones := mk(FitFamilyDrone, "Drones", droneUsed, 0, false)
	drones.Gauges = FitDroneGauges(res)
	drones.Note = fmt.Sprintf("%d in space of %d carried", res.DronesActive, res.DronesFitted)
	// The ring's Drones corner shows the bandwidth in use, or on a
	// hull without any, the fighters carried.
	if res.DroneBandwidth > 0 {
		drones.Fill = math.Min(100, res.DroneBandwidthUsed/res.DroneBandwidth*100)
		drones.Short = fitShortVol(res.DroneBandwidthUsed) + "/" + fitShortVol(res.DroneBandwidth) + " Mbit"
		drones.Over = res.DroneBandwidthUsed > res.DroneBandwidth || res.DroneBayUsed > res.DroneBayCapacity
	} else if res.FighterTubes > 0 {
		drones.Fill = math.Min(100, float64(res.SquadronsLaunched)/float64(res.FighterTubes)*100)
		drones.Short = fmt.Sprintf("%d/%d tubes", res.SquadronsLaunched, res.FighterTubes)
		drones.Over = res.FighterHangarUsed > res.FighterHangarCapacity
	} else if fighterCount > 0 {
		drones.Short = fmt.Sprintf("%d fighters", res.FightersCarried)
	} else if droneUsed > 0 {
		drones.Short = fmt.Sprintf("%d carried", droneUsed)
	}
	groups = append(groups, drones)
	// Fighters only on carriers (or when a fit already lists some).
	if res.FighterTubes > 0 || fighterCount > 0 {
		g := mk(FitFamilyFighter, "Fighters", fighterCount, 0, false)
		g.Limits = FitFighterLimits(res)
		g.FighterDeck = FitFighterDeckView(res, snap, nameOf, false)
		g.Note = fmt.Sprintf("%d/%d tubes · %d carried", res.SquadronsLaunched, res.FighterTubes, res.FightersCarried)
		groups = append(groups, g)
	}
	// The hold's fill, as the game shows it: volume used of capacity.
	cargoUsed := 0.0
	if snap != nil {
		for _, c := range chips[FitFamilyCargo] {
			cargoUsed += snap.Physics[c.TypeID].Volume * float64(c.Qty)
		}
	}
	cargo := mk(FitFamilyCargo, "Cargo", cargoCount, 0, false)
	cargo.Note = FitFmt1(cargoUsed) + " / " + FitFmt1(res.CargoCapacity) + " m³"
	cargo.Over = cargoUsed > res.CargoCapacity
	if res.CargoCapacity > 0 {
		cargo.Fill = math.Min(100, cargoUsed/res.CargoCapacity*100)
	}
	cargo.Short = fitShortVol(cargoUsed) + "/" + fitShortVol(res.CargoCapacity) + " m³"
	cargo.NoteFig = "cargo"
	groups = append(groups, cargo)
	return groups
}

// fitShortVol is a volume in few characters: one decimal under a
// thousand, then thousands (k) and millions (M) to one decimal, a
// trailing ".0" dropped.
func fitShortVol(v float64) string {
	unit := ""
	switch {
	case v >= 1e6:
		v, unit = v/1e6, "M"
	case v >= 1e3:
		v, unit = v/1e3, "k"
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0") + unit
}

// FitChargeCandidates lists the charge types a weapon can load:
// the types in its charge groups, size-matched when the weapon
// declares a charge size.
func (app *Builder) FitChargeCandidates(ctx context.Context, weaponTypeID int64) []db.ListFitChargeTypesRow {
	attrs, err := app.queries.ListSDETypeAttributes(ctx, weaponTypeID)
	if err != nil {
		logging.Errorf("fittings sim: weapon %d attributes: %v", weaponTypeID, err)
		return nil
	}
	var groups []int64
	var size float64
	for _, a := range attrs {
		switch {
		case a.AttributeID == FitAttrChargeSize:
			size = a.Value
		default:
			for _, g := range FitChargeGroupAttrs {
				if a.AttributeID == g && a.Value > 0 {
					groups = append(groups, int64(a.Value))
				}
			}
		}
	}
	if len(groups) == 0 {
		return nil
	}
	rows, err := app.queries.ListFitChargeTypes(ctx, db.ListFitChargeTypesParams{
		GroupIds: groups, ChargeSize: size,
	})
	if err != nil {
		logging.Errorf("fittings sim: charge candidates for %d: %v", weaponTypeID, err)
		return nil
	}
	return rows
}

// FitTakesCharges reports whether a module loads charges: weapons,
// and every other module naming a charge group (ancillary repairers
// and boosters, capacitor boosters, command bursts, scripted
// modules). Read off the snapshot, so no query per module.
func FitTakesCharges(snap *fit.Snapshot, typeID int64) bool {
	if snap == nil {
		return false
	}
	if snap.HasEffect(typeID, fit.EffectTurretFitted) || snap.HasEffect(typeID, fit.EffectLauncherFitted) {
		return true
	}
	for _, g := range FitChargeGroupAttrs {
		if snap.Attrs[typeID][g] > 0 {
			return true
		}
	}
	return false
}

// FitBuildChargeSets builds the per-module charge pickers.
func (app *Builder) FitBuildChargeSets(ctx context.Context, doc *FitDoc, snap *fit.Snapshot, nameOf func(int64) string) []FitChargeSet {
	var sets []FitChargeSet
	seen := map[int64]bool{}
	for _, it := range doc.Items {
		if it.Cargo || seen[it.TypeID] {
			continue
		}
		seen[it.TypeID] = true
		if !FitTakesCharges(snap, it.TypeID) {
			continue
		}
		set := FitChargeSet{WeaponID: it.TypeID, WeaponName: nameOf(it.TypeID)}
		selected := doc.Charges[it.TypeID]
		if n := min(it.Qty, maxFittedPerLine); n > 1 {
			for i := 0; i < n; i++ {
				id := doc.ChargeAt(&it, i)
				own := i < len(it.Charges) && it.Charges[i] > 0
				inst := FitChargeInstance{Index: i, Num: i + 1, ID: id, Own: own}
				if id > 0 {
					inst.Name = nameOf(id)
				}
				set.Each = append(set.Each, inst)
				set.Split = set.Split || own
				set.Mixed = set.Mixed || id != set.Each[0].ID
			}
		}
		for _, row := range app.FitChargeCandidates(ctx, it.TypeID) {
			set.Options = append(set.Options, FitChargeOption{
				ID: row.TypeID, Name: row.Name, Selected: row.TypeID == selected,
			})
		}
		// A charge the candidate query no longer lists (stale
		// fit) still shows, selected, rather than vanishing.
		if selected > 0 {
			found := false
			for _, opt := range set.Options {
				if opt.ID == selected {
					found = true
					break
				}
			}
			if !found {
				set.Options = append([]FitChargeOption{{ID: selected, Name: nameOf(selected), Selected: true}}, set.Options...)
			}
		}
		sets = append(sets, set)
	}
	sort.Slice(sets, func(i, j int) bool { return sets[i].WeaponName < sets[j].WeaponName })
	return sets
}

// FitPlainNotes turns the engine's unmodeled-shape list into a
// few plain-language lines (never the raw engine strings).
func FitPlainNotes(raw []string, by []int64, nameOf func(int64) string) []string {
	var notes []string
	add := func(s string) {
		if slices.Contains(notes, s) {
			return
		}
		notes = append(notes, s)
	}
	// names lists the distinct names of ids, at most three, then
	// "and N more".
	names := func(ids []int64) (string, int) {
		var list []string
		seen := map[string]bool{}
		for _, id := range ids {
			if n := nameOf(id); n != "" && !seen[n] {
				seen[n] = true
				list = append(list, n)
			}
		}
		more := 0
		if len(list) > 3 {
			more = len(list) - 3
			list = list[:3]
		}
		out := strings.Join(list, ", ")
		if more > 0 {
			out += fmt.Sprintf(" and %d more", more)
		}
		return out, len(list) + more
	}
	its := func(n int) string {
		if n > 1 {
			return "their"
		}
		return "its"
	}
	// The engine's no-charge notes carry the weapon's type ID.
	var turrets, launchers []int64
	var misfits []string
	var refused []int64 // weapons whose charge was refused: the misfit line covers them
	generic := false
	for _, s := range raw {
		var id int64
		switch {
		case strings.Contains(s, "does not fit weapon type"):
			var ch, w int64
			if _, err := fmt.Sscanf(s, "charge type %d does not fit weapon type %d", &ch, &w); err == nil {
				misfits = append(misfits, nameOf(ch)+" doesn't fit "+nameOf(w)+", so it isn't loaded.")
				refused = append(refused, w)
			}
		case strings.Contains(s, "has no charge selected"):
			if _, err := fmt.Sscanf(s, "turret type %d", &id); err == nil {
				turrets = append(turrets, id)
			}
		case strings.Contains(s, "has no missile selected"):
			if _, err := fmt.Sscanf(s, "launcher type %d", &id); err == nil {
				launchers = append(launchers, id)
			}
		default:
			generic = true
		}
	}
	turrets = slices.DeleteFunc(turrets, func(id int64) bool { return slices.Contains(refused, id) })
	launchers = slices.DeleteFunc(launchers, func(id int64) bool { return slices.Contains(refused, id) })
	sort.Strings(misfits)
	for _, m := range misfits {
		add(m)
	}
	if who, n := names(turrets); n > 0 {
		add("No ammunition picked for " + who + ", so " + its(n) + " damage isn't counted yet.")
	}
	if who, n := names(launchers); n > 0 {
		add("No missiles picked for " + who + ", so " + its(n) + " damage isn't counted yet.")
	}
	if generic {
		if who, _ := names(by); who != "" {
			add("Some effects of " + who + " aren't fully calculated yet, so those bonuses may be missing.")
		} else {
			add("A few effects on this fit aren't fully calculated yet, so some bonuses may be missing.")
		}
	}
	return notes
}

// FitFmt1 formats with up to one decimal, thousands-grouped.
func FitFmt1(v float64) string {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return "—"
	}
	s := strconv.FormatFloat(v, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return GroupThousandsFit(s)
}

// FitFmt0 formats rounded, thousands-grouped.
func FitFmt0(v float64) string {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return "—"
	}
	return esi.FormatInt(int64(math.Round(v)))
}

// GroupThousandsFit groups the integer part of a decimal string.
func GroupThousandsFit(s string) string {
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	intPart, frac := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		intPart, frac = s[:i], s[i:]
	}
	if len(intPart) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	rest := len(intPart) % 3
	if rest > 0 {
		b.WriteString(intPart[:rest])
	}
	for i := rest; i < len(intPart); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(intPart[i : i+3])
	}
	b.WriteString(frac)
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// FitSeconds renders a duration the way the fitting window does.
func FitSeconds(secs float64) string {
	if secs <= 0 {
		return "over an hour"
	}
	if secs < 60 {
		return fmt.Sprintf("%ds", int(math.Round(secs)))
	}
	m := int(secs) / 60
	s := int(secs) % 60
	return fmt.Sprintf("%dm %02ds", m, s)
}

// FitResist renders a resonance as a resist percentage.
func FitResist(resonance float64) string {
	pct := (1 - resonance) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return FitFmt1(pct) + "%"
}

// FitEHPText renders one EHP figure (infinite shows as a dash).
func FitEHPText(v float64) string {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return "—"
	}
	return FitFmt0(v)
}

// FitBar builds one resource bar row.
func FitBar(label string, used, max float64) FitBarRow {
	row := FitBarRow{Label: label, Used: FitFmt1(used), Max: FitFmt1(max)}
	left := max - used
	row.Left = FitFmt1(left)
	row.Over = used > max && max > 0
	if max > 0 {
		row.Pct = used / max * 100
		if row.Pct > 100 {
			row.Pct = 100
		}
		if row.Pct < 0 {
			row.Pct = 0
		}
	}
	return row
}

// FitDroneGauges are the Drones card's two bars: active bandwidth of
// the ship's, and bay volume of its capacity. Past the limit, even a
// limit of zero, is over.
func FitDroneGauges(res *fit.Result) []FitBarRow {
	bw := FitBar("Bandwidth", res.DroneBandwidthUsed, res.DroneBandwidth)
	bw.Over = res.DroneBandwidthUsed > res.DroneBandwidth
	bw.Max += " Mbit/s"
	bay := FitBar("Bay", res.DroneBayUsed, res.DroneBayCapacity)
	bay.Over = res.DroneBayUsed > res.DroneBayCapacity
	bay.Max += " m³"
	return []FitBarRow{bw, bay}
}

// FitBuildStats preformats the fitting stat panel.
func FitBuildStats(res *fit.Result) *FitStatsView {
	st := &FitStatsView{}
	st.Powergrid = FitBar("Powergrid", res.PowergridUsed, res.PowergridMax)
	st.Powergrid.Used += " MW"
	st.Powergrid.Max += " MW"
	st.Powergrid.Left += " MW"
	st.CPU = FitBar("CPU", res.CPUUsed, res.CPUMax)
	st.CPU.Used += " tf"
	st.CPU.Max += " tf"
	st.CPU.Left += " tf"

	st.Capacitor = FitFmt1(res.CapacitorCapacity) + " GJ"
	st.CapPeak = FitFmt1(res.CapacitorPeakRecharge) + " GJ/s"
	st.CapDraw = FitFmt1(res.CapacitorDraw) + " GJ/s"
	if res.CapacitorInjection > 0 {
		st.CapInject = "+" + FitFmt1(res.CapacitorInjection) + " GJ/s"
	}
	if res.CapDrainRate > 0 {
		st.CapDrained = "-" + FitFmt1(res.CapDrainRate) + " GJ/s"
	}
	if res.CapTransferRate > 0 {
		st.CapGiven = "+" + FitFmt1(res.CapTransferRate) + " GJ/s"
	}
	var reps []string
	for _, r := range []struct {
		layer string
		rate  float64
	}{{"Shield", res.IncomingShieldRate}, {"Armor", res.IncomingArmorRate}, {"Hull", res.IncomingHullRate}} {
		if r.rate > 0 {
			reps = append(reps, r.layer+" "+FitFmt1(r.rate)+" HP/s")
		}
	}
	st.RemoteRep = strings.Join(reps, ", ")
	if res.CapacitorStable {
		st.CapStable = true
		st.CapChipLabel = "Cap stable"
		if res.CapacitorStablePercent >= 99.95 {
			st.CapState = "Stable"
			st.CapChip = "100%"
		} else {
			st.CapState = fmt.Sprintf("Stable at %s%%", FitFmt1(res.CapacitorStablePercent))
			st.CapChip = FitFmt0(res.CapacitorStablePercent) + "%"
		}
	} else {
		st.CapState = "Runs out in " + FitSeconds(res.CapacitorDepletionSecs)
		st.CapChipLabel = "Cap lasts"
		st.CapChip = FitSeconds(res.CapacitorDepletionSecs)
	}

	st.TurretDPS = FitFmt1(res.TurretDPS)
	st.MissileDPS = FitFmt1(res.MissileDPS)
	st.DroneDPS = FitFmt1(res.DroneDPS)
	if res.SmartbombDPS > 0 {
		st.SmartbombDPS = FitFmt1(res.SmartbombDPS)
	}
	st.TotalDPS = FitFmt1(res.DPS)
	if res.BreacherMaxPerSec > 0 {
		st.Breacher = fmt.Sprintf("%s HP/s or %s%% of the target's hit points a second, whichever is lower, for %s",
			FitFmt1(res.BreacherMaxPerSec), FitFmt1(res.BreacherHPPercent), FitSeconds(res.BreacherSeconds))
	}
	if res.SpooledDPS > 0 {
		st.SpooledDPS = FitFmt1(res.SpooledDPS)
		st.SpoolTime = FitSeconds(res.SpoolSeconds)
		st.SpoolVolley = FitFmt1(res.SpooledVolley)
	}
	for _, o := range fitRampOutputs(res) {
		switch o.kind {
		case fit.RampDamage:
			st.SpoolAvg = FitFmt1(fitRampAverage(o))
		case fit.RampArmor:
			st.LogiArmorAvg = FitFmt1(fitRampAverage(o)) + " HP/s"
		}
	}
	if _, js, spark := FitRamp(res); js != "" {
		st.RampJSON, st.RampSpark = js, spark
	}
	_, st.CapJSON = FitCap(res)
	st.TankJSON = FitTankJSON(res)
	st.LockJSON = FitLock(res)

	st.TurretVolley = FitFmt1(res.TurretVolley)
	st.MissileVolley = FitFmt1(res.MissileVolley)
	st.DroneVolley = FitFmt1(res.DroneVolley)
	st.TotalVolley = FitFmt1(res.Volley)
	var from []string
	for _, src := range []struct {
		name        string
		dps, volley float64
	}{
		{"turrets", res.TurretDPS, res.TurretVolley},
		{"missiles", res.MissileDPS, res.MissileVolley},
		{"drones", res.DroneDPS, res.DroneVolley},
		{"fighters", res.FighterDPS, res.FighterVolley},
		{"smartbombs", res.SmartbombDPS, 0},
		{"Breacher pods up to", res.BreacherDPS, 0},
	} {
		if src.dps <= 0 {
			continue
		}
		line := src.name + " " + FitFmt1(src.dps) + " DPS"
		if src.volley > 0 {
			line += ", " + FitFmt0(src.volley) + " volley"
		}
		from = append(from, line)
	}
	st.DamageFrom = strings.Join(from, " · ")
	st.DamageMix = FitDamageShares(res.DPSByType)

	if res.NeutDrainPerSec > 0 {
		st.NeutDrain = fmt.Sprintf("%s GJ/s (%s GJ per cycle)",
			FitFmt1(res.NeutDrainPerSec), FitFmt1(res.NeutDrainPerCycle))
	}
	if res.NosDrainPerSec > 0 {
		st.NosDrain = fmt.Sprintf("%s GJ/s (%s GJ per cycle), yours while the target's capacitor is fuller",
			FitFmt1(res.NosDrainPerSec), FitFmt1(res.NosDrainPerCycle))
		switch {
		case res.CapacitorDraw-res.CapacitorInjection <= 0:
			// Nothing draws: the capacitor holds either way.
		case !res.CapacitorNosStable:
			st.CapNosState = "Runs out in " + FitSeconds(res.CapacitorNosDepletionSecs)
		case res.CapacitorNosPercent >= 99.95:
			st.CapNosState = "Stable"
		default:
			st.CapNosState = "Stable at " + FitFmt1(res.CapacitorNosPercent) + "%"
		}
	}
	if res.BombDamage > 0 {
		st.Bomb = fmt.Sprintf("%s damage in a %s km blast, one bomb every %s",
			FitFmt0(res.BombDamage), FitFmt1(res.BombRadius/1000), FitSeconds(res.BombSeconds))
	}
	if res.DoomsdayDamage > 0 {
		if res.DoomsdayTicks > 1 {
			st.Doomsday = fmt.Sprintf("%s damage a second for %d seconds in a %s km area, every %s",
				FitFmt0(res.DoomsdayDamage), res.DoomsdayTicks, FitFmt1(res.DoomsdayRadius/1000), FitSeconds(res.DoomsdaySeconds))
		} else {
			st.Doomsday = fmt.Sprintf("%s damage to one target, every %s",
				FitFmt0(res.DoomsdayDamage), FitSeconds(res.DoomsdaySeconds))
		}
	}
	hps := func(v float64) string { return FitFmt1(v) + " HP/s" }
	if res.RemoteShieldRate > 0 {
		st.LogiShield = hps(res.RemoteShieldRate)
	}
	if res.RemoteArmorRate > 0 {
		st.LogiArmor = hps(res.RemoteArmorRate)
		if res.RemoteArmorSpooled > 0 {
			st.LogiArmorSpool = fmt.Sprintf("%s at full ramp, after %s", hps(res.RemoteArmorSpooled), FitSeconds(res.RemoteArmorSpoolSeconds))
		}
	}
	if res.RemoteHullRate > 0 {
		st.LogiHull = hps(res.RemoteHullRate)
	}
	if res.RemoteCapRate > 0 {
		st.LogiCap = FitFmt1(res.RemoteCapRate) + " GJ/s"
	}
	perHour := func(v float64) string { return FitFmt0(v*3600) + " m³ an hour" }
	if res.MiningOre > 0 {
		st.MineOre = perHour(res.MiningOre)
	}
	if res.MiningIce > 0 {
		st.MineIce = perHour(res.MiningIce)
	}
	if res.MiningGas > 0 {
		st.MineGas = perHour(res.MiningGas)
	}
	if res.MiningWastePercent > 0 && (res.MiningOre > 0 || res.MiningIce > 0 || res.MiningGas > 0) {
		st.MineWaste = FitFmt1(res.MiningWastePercent) + "% of cycles"
	}

	st.Tank = []FitResistRow{
		{Layer: "Shield", Fig: "shieldhp", HP: FitFmt0(res.ShieldHP),
			EM: FitResist(ResistOf(res, 0, true)), Thermal: FitResist(ResistOf(res, 1, true)),
			Kinetic: FitResist(ResistOf(res, 2, true)), Explosive: FitResist(ResistOf(res, 3, true)),
			EHP: FitEHPText(res.ShieldEHP.Omni)},
		{Layer: "Armor", Fig: "armorhp", HP: FitFmt0(res.ArmorHP),
			EM: FitResist(ResistOf(res, 0, false)), Thermal: FitResist(ResistOf(res, 1, false)),
			Kinetic: FitResist(ResistOf(res, 2, false)), Explosive: FitResist(ResistOf(res, 3, false)),
			EHP: FitEHPText(res.ArmorEHP.Omni)},
	}
	// Hull resists ride the generic resonance attributes in the
	// engine's ShipAttrs; the layer row uses EHP only for resists.
	st.Tank = append(st.Tank, FitResistRow{Layer: "Hull", Fig: "hullhp", HP: FitFmt0(res.HullHP),
		EM: FitResist(res.ShipAttrs[fit.AttrResonanceEM]), Thermal: FitResist(res.ShipAttrs[fit.AttrResonanceThermal]),
		Kinetic: FitResist(res.ShipAttrs[fit.AttrResonanceKinetic]), Explosive: FitResist(res.ShipAttrs[fit.AttrResonanceExplosive]),
		EHP: FitEHPText(res.HullEHP.Omni)})
	st.EHPOmni = FitEHPText(res.EHP.Omni)

	st.ShieldReg = FitFmt1(res.ShieldRegenPeak) + " HP/s"
	st.ShieldBoost = FitFmt1(res.ShieldBoostRate) + " HP/s"
	st.ArmorRep = FitFmt1(res.ArmorRepairRate) + " HP/s"
	st.HullRep = FitFmt1(res.HullRepairRate) + " HP/s"
	st.HullRepOn = res.HullRepairRate > 0
	st.TankName, st.TankRate, st.TankGlyph = tankLine(res)

	st.Velocity = FitFmt0(res.Velocity) + " m/s"
	st.Align = FitFmt1(res.AlignSeconds) + " s"
	st.Signature = FitFmt0(res.SignatureRadius) + " m"

	if res.MaxTargetRange >= 1000 {
		st.TargetRng = FitFmt1(res.MaxTargetRange/1000) + " km"
	} else {
		st.TargetRng = FitFmt0(res.MaxTargetRange) + " m"
	}
	st.ScanRes = FitFmt0(res.ScanResolution) + " mm"
	st.Sensor = FitFmt1(res.SensorStrength)
	st.LockedTgts = FitFmt0(res.MaxLockedTargets)

	if res.FighterTubes > 0 || res.FightersCarried > 0 {
		st.FighterDPS = FitFmt1(res.FighterDPS)
		st.FighterVolley = FitFmt1(res.FighterVolley)
		if res.FighterSalvo > 0 {
			st.FighterSalvo = fmt.Sprintf("%s damage every %s while their charges last", FitFmt0(res.FighterSalvo), FitSeconds(res.FighterSalvoSeconds))
		}
	}

	st.Calibration = fmt.Sprintf("%s / %s", FitFmt0(res.CalibrationUsed), FitFmt0(res.CalibrationMax))
	st.CalibOver = res.CalibrationUsed > res.CalibrationMax && res.CalibrationMax > 0
	st.SlotLine = fmt.Sprintf("High %d/%d · Mid %d/%d · Low %d/%d · Rigs %d/%d",
		res.HighSlotsUsed, res.HighSlots, res.MediumSlotsUsed, res.MediumSlots,
		res.LowSlotsUsed, res.LowSlots, res.RigSlotsUsed, res.RigSlots)
	st.SlotsOver = res.HighSlotsUsed > res.HighSlots || res.MediumSlotsUsed > res.MediumSlots ||
		res.LowSlotsUsed > res.LowSlots || res.RigSlotsUsed > res.RigSlots

	st.Tiles = []FitTile{
		{"Turrets", fmt.Sprintf("%d / %d", res.TurretHardpointsUsed, res.TurretHardpoints), res.TurretHardpointsUsed > res.TurretHardpoints},
		{"Launchers", fmt.Sprintf("%d / %d", res.LauncherHardpointsUsed, res.LauncherHardpoints), res.LauncherHardpointsUsed > res.LauncherHardpoints},
		{"Calibration", st.Calibration, st.CalibOver},
	}
	// The card's bars read "used / max unit", the unit said once.
	pg, cpu := st.Powergrid, st.CPU
	pg.Used, cpu.Used = FitFmt1(res.PowergridUsed), FitFmt1(res.CPUUsed)
	st.Gauges = []FitGauge{{"powergrid", "pg", pg}, {"cpu", "cpu", cpu}}
	layers := [][4]float64{
		{ResistOf(res, 0, true), ResistOf(res, 1, true), ResistOf(res, 2, true), ResistOf(res, 3, true)},
		{ResistOf(res, 0, false), ResistOf(res, 1, false), ResistOf(res, 2, false), ResistOf(res, 3, false)},
		{res.ShipAttrs[fit.AttrResonanceEM], res.ShipAttrs[fit.AttrResonanceThermal], res.ShipAttrs[fit.AttrResonanceKinetic], res.ShipAttrs[fit.AttrResonanceExplosive]},
	}
	for i := range st.Tank {
		for k, kind := range []string{"em", "th", "kin", "exp"} {
			st.Tank[i].Resists = append(st.Tank[i].Resists, FitResistCellOf(kind, layers[i][k]))
		}
	}
	st.Problems = FitProblems(res)
	if b, err := json.Marshal(fitFigures(res)); err == nil {
		st.Figures = string(b)
	}
	return st
}

// tankLine names the layer that repairs the most per second, with its
// rate and glyph. Shield counts its passive recharge and its boosting
// together and wins ties, since every ship recharges its shield.
func tankLine(res *fit.Result) (name, rate, glyph string) {
	shield := res.ShieldRegenPeak + res.ShieldBoostRate
	name, glyph = "shield recharge", "shield"
	if res.ShieldBoostRate > 0 {
		name, glyph = "shield repair", "shieldboost"
	}
	best := shield
	if res.ArmorRepairRate > best {
		best, name, glyph = res.ArmorRepairRate, "armor repair", "repair"
	}
	remote := res.IncomingShieldRate
	if res.HullRepairRate > best {
		best, name, glyph = res.HullRepairRate, "hull repair", "structure"
		remote = res.IncomingHullRate
	} else if res.ArmorRepairRate > shield {
		remote = res.IncomingArmorRate
	}
	// Remote repair counts only on the layer the fit tanks with; on
	// another layer it shows in the Defense panel alone.
	if remote > 0 {
		best += remote
		name += " with remote repair"
	}
	return name, FitFmt1(best) + " HP/s", glyph
}

// FitResistCellOf is one resist chip from a layer resonance.
func FitResistCellOf(kind string, resonance float64) FitResistCell {
	pct := math.Max(0, math.Min(100, (1-resonance)*100))
	return FitResistCell{Kind: kind, Text: FitResist(resonance), Pct: pct}
}

// FitProblems lists what keeps a fit from fitting: resources over
// their output, slots and hardpoints over the hull's count, and
// calibration over the rig budget, one short line each.
func FitProblems(res *fit.Result) []string {
	var out []string
	if res.PowergridMax > 0 && res.PowergridUsed > res.PowergridMax {
		out = append(out, "Powergrid over by "+FitFmt1(res.PowergridUsed-res.PowergridMax)+" MW")
	}
	if res.CPUMax > 0 && res.CPUUsed > res.CPUMax {
		out = append(out, "CPU over by "+FitFmt1(res.CPUUsed-res.CPUMax)+" tf")
	}
	if res.CalibrationMax > 0 && res.CalibrationUsed > res.CalibrationMax {
		out = append(out, "Calibration over by "+FitFmt0(res.CalibrationUsed-res.CalibrationMax))
	}
	for _, s := range []struct {
		label     string
		used, max int
	}{
		{"High slots", res.HighSlotsUsed, res.HighSlots},
		{"Mid slots", res.MediumSlotsUsed, res.MediumSlots},
		{"Low slots", res.LowSlotsUsed, res.LowSlots},
		{"Rig slots", res.RigSlotsUsed, res.RigSlots},
		{"Turret hardpoints", res.TurretHardpointsUsed, res.TurretHardpoints},
		{"Launcher hardpoints", res.LauncherHardpointsUsed, res.LauncherHardpoints},
	} {
		if s.used > s.max {
			out = append(out, fmt.Sprintf("%s %d / %d", s.label, s.used, s.max))
		}
	}
	for _, g := range res.OverGroupLimit {
		out = append(out, fmt.Sprintf("Group limit %d / %d", g.Fitted, g.Allowed))
	}
	return out
}

// ResistOf reads a layer resonance back out of the computed
// ship attributes (shield when shield=true, armor otherwise);
// kind: 0 EM, 1 thermal, 2 kinetic, 3 explosive.
func ResistOf(res *fit.Result, kind int, shield bool) float64 {
	attrs := res.ShipAttrs
	switch {
	case shield && kind == 0:
		return attrs[fit.AttrShieldEM]
	case shield && kind == 1:
		return attrs[fit.AttrShieldThermal]
	case shield && kind == 2:
		return attrs[fit.AttrShieldKinetic]
	case shield && kind == 3:
		return attrs[fit.AttrShieldExplosive]
	case !shield && kind == 0:
		return attrs[fit.AttrArmorEM]
	case !shield && kind == 1:
		return attrs[fit.AttrArmorThermal]
	case !shield && kind == 2:
		return attrs[fit.AttrArmorKinetic]
	default:
		return attrs[fit.AttrArmorExplosive]
	}
}

// ParseFitTags turns the header's comma-separated tags field into
// a clean array: trimmed, deduped, capped.
func ParseFitTags(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for t := range strings.SplitSeq(raw, ",") {
		t = strings.TrimSpace(t)
		if t == "" || seen[strings.ToLower(t)] || len(out) >= 20 {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	return out
}

// fitESISlotCharges pairs each module in a saved EVE fitting with
// the charge sharing its slot flag: item index -> the charge it
// loads, and -1 for the charge itself. Slots holding one item, and
// slots whose items cannot be told apart, are left out.
func (app *Builder) fitESISlotCharges(ctx context.Context, f esi.Fitting) map[int]int64 {
	byFlag := map[string][]int{}
	for i, it := range f.Items {
		if strings.Contains(it.Flag, "Slot") {
			byFlag[it.Flag] = append(byFlag[it.Flag], i)
		}
	}
	var ids []int64
	for _, idx := range byFlag {
		if len(idx) == 2 {
			for _, i := range idx {
				ids = append(ids, f.Items[i].TypeID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	snap, err := fit.LoadSnapshot(ctx, app.queries, ids)
	if err != nil {
		return nil
	}
	out := map[int]int64{}
	for _, idx := range byFlag {
		if len(idx) != 2 {
			continue
		}
		a, b := idx[0], idx[1]
		fa := FitSlotFamilyOf(snap, f.Items[a].TypeID) != FitFamilyCargo
		fb := FitSlotFamilyOf(snap, f.Items[b].TypeID) != FitFamilyCargo
		if fa == fb {
			continue
		}
		if fb {
			a, b = b, a
		}
		out[a], out[b] = f.Items[b].TypeID, -1
	}
	return out
}

// FitDocFromESI turns one saved EVE fitting into an editor
// document. Cargo ammunition that fits exactly one fitted
// weapon group is loaded into that group; the rest stays cargo.
func (app *Builder) FitDocFromESI(ctx context.Context, f esi.Fitting) *FitDoc {
	doc := &FitDoc{Name: f.Name, ShipTypeID: f.ShipTypeID, Charges: map[int64]int64{}}
	// A slot holding two items holds a module and the charge it loads
	// (Save to EVE writes a module's own charge into its slot).
	slotCharge := app.fitESISlotCharges(ctx, f)
	var cargoIDs []int64
	for i, it := range f.Items {
		qty := max(int(it.Quantity), 1)
		inCargo := strings.HasPrefix(it.Flag, "Cargo")
		if c, ok := slotCharge[i]; ok {
			if c < 0 {
				continue // the charge half of a slot: loaded below
			}
			doc.Items = append(doc.Items, FitDocItem{TypeID: it.TypeID, Qty: 1, Charges: []int64{c}})
			continue
		}
		doc.Items = append(doc.Items, FitDocItem{TypeID: it.TypeID, Qty: qty, Cargo: inCargo})
		if inCargo {
			cargoIDs = append(cargoIDs, it.TypeID)
		}
	}
	if len(slotCharge) > 0 {
		SanitizeFitDoc(doc) // fold the slots' charges per type
	}
	if len(cargoIDs) == 0 || len(doc.Items) == 0 {
		return doc
	}

	snap, err := fit.LoadSnapshot(ctx, app.queries, FitDocTypeIDs(doc))
	if err != nil {
		return doc
	}
	SanitizeFitDoc(doc, snap) // hold-only types drop the cargo flag
	var weapons []int64
	seenWeapon := map[int64]bool{}
	for _, it := range doc.Items {
		if it.Cargo || seenWeapon[it.TypeID] {
			continue
		}
		if snap.HasEffect(it.TypeID, fit.EffectTurretFitted) || snap.HasEffect(it.TypeID, fit.EffectLauncherFitted) {
			seenWeapon[it.TypeID] = true
			weapons = append(weapons, it.TypeID)
		}
	}
	for _, cargoID := range cargoIDs {
		var match int64
		matches := 0
		for _, weapon := range weapons {
			for _, row := range app.FitChargeCandidates(ctx, weapon) {
				if row.TypeID == cargoID {
					match = weapon
					matches++
					break
				}
			}
		}
		if matches == 1 {
			doc.Charges[match] = cargoID
		}
	}
	return doc
}

var (
	EftHeaderRe = regexp.MustCompile(`^\[(.+),\s*(.+)\]$`)
	EftQtyRe    = regexp.MustCompile(`^(.*?)\s+x(\d+)$`)
)

// ParseEFT turns pasted EFT text into a fit document. Item names
// resolve against the local type table; anything unresolved is
// reported as a note, never silently dropped. [empty] slot
// lines are accepted and ignored.
var (
	eftBPME        = regexp.MustCompile(`^me[:=]?(\d+)$`)
	eftBPTE        = regexp.MustCompile(`^te[:=]?(\d+)$`)
	eftBPRuns      = regexp.MustCompile(`^(\d+)runs?$`)
	eftBPRunsLabel = regexp.MustCompile(`^runs?[:=]?(\d+)$`)
)

// MutationPrefixes are the words a mutated (abyssal) module's name can
// start with: the generic "Abyssal" and "Mutated", and the six
// mutaplasmid tiers. The appraisal and the EFT import share this list.
var MutationPrefixes = []string{
	"Abyssal ", "Mutated ",
	"Decayed ", "Gravid ", "Unstable ", "Radical ", "Glorified ", "Exigent ",
}

// StripMutationPrefix returns a mutated item's base name: name without
// one leading MutationPrefixes word. ok is false when none leads it.
func StripMutationPrefix(name string) (string, bool) {
	for _, p := range MutationPrefixes {
		if strings.HasPrefix(name, p) && len(name) > len(p) {
			return strings.TrimSpace(name[len(p):]), true
		}
	}
	return "", false
}

// AbyssalBaseNoteSuffix ends the import note for a mutated module
// fitted as its base item, so callers that price the line themselves
// can leave the note out.
const AbyssalBaseNoteSuffix = ", because its rolls are unknown."

func abyssalBaseNote(name, base string) string {
	return fmt.Sprintf("%s: fitted as %s%s", name, base, AbyssalBaseNoteSuffix)
}

func stripEFTBPAnnotation(work string) (string, *FitBlueprintFacts) {
	for _, pair := range [][2]string{{"(", ")"}, {"[", "]"}} {
		if !strings.HasSuffix(work, pair[1]) {
			continue
		}
		open := strings.LastIndex(work, pair[0])
		if open < 0 {
			continue
		}
		inner := work[open+1 : len(work)-1]
		facts := &FitBlueprintFacts{}
		hasFacts, explicitBPO := false, false
		toks := strings.FieldsFunc(strings.ToLower(inner), func(r rune) bool {
			return r == ' ' || r == ',' || r == ';' || r == '\t'
		})
		for i, tok := range toks {
			switch {
			case tok == "bpo":
				hasFacts, explicitBPO, facts.Copy = true, true, false
			case tok == "bpc" || tok == "copy":
				hasFacts, facts.Copy = true, true
			case eftBPME.MatchString(tok):
				facts.ME, _ = strconv.ParseInt(eftBPME.FindStringSubmatch(tok)[1], 10, 64)
				hasFacts, facts.HasME = true, true
			case eftBPTE.MatchString(tok):
				facts.TE, _ = strconv.ParseInt(eftBPTE.FindStringSubmatch(tok)[1], 10, 64)
				hasFacts, facts.HasTE = true, true
			case eftBPRuns.MatchString(tok):
				facts.Runs, _ = strconv.ParseInt(eftBPRuns.FindStringSubmatch(tok)[1], 10, 64)
				hasFacts, facts.HasRuns = true, true
			case eftBPRunsLabel.MatchString(tok):
				facts.Runs, _ = strconv.ParseInt(eftBPRunsLabel.FindStringSubmatch(tok)[1], 10, 64)
				hasFacts, facts.HasRuns = true, true
			case i+1 < len(toks) && (toks[i+1] == "runs" || toks[i+1] == "run"):
				if n, err := strconv.ParseInt(tok, 10, 64); err == nil {
					facts.Runs, hasFacts, facts.HasRuns = n, true, true
				}
			case (tok == "me" || tok == "te" || tok == "runs" || tok == "run") && i+1 < len(toks):
				if n, err := strconv.ParseInt(toks[i+1], 10, 64); err == nil {
					hasFacts = true
					switch tok {
					case "me":
						facts.ME, facts.HasME = n, true
					case "te":
						facts.TE, facts.HasTE = n, true
					default:
						facts.Runs, facts.HasRuns = n, true
					}
				}
			}
		}
		if hasFacts {
			if facts.HasRuns && facts.Runs > 0 && !explicitBPO {
				facts.Copy = true
			}
			return strings.TrimSpace(work[:open]), facts
		}
	}
	return work, nil
}

func (app *Builder) ParseEFT(ctx context.Context, text string) (*FitDoc, []string) {
	// The paste is bounded before any line is read: a real fit
	// is a few dozen lines, so 64 KiB / 500 lines is generous
	// headroom, and anything past it is not a fit. Name lookups
	// are memoized per call, a pasted fit repeats its modules
	// line after line, and each distinct name costs one query.
	if len(text) > 64<<10 {
		text = text[:64<<10]
	}
	doc := &FitDoc{Charges: map[int64]int64{}}
	var notes []string

	memo := make(map[string]db.GetSDETypeByNameRow)
	missed := make(map[string]bool)
	lookup := func(name string) (int64, bool) {
		if row, ok := memo[name]; ok {
			return row.TypeID, true
		}
		if missed[name] {
			return 0, false
		}
		row, err := app.queries.GetSDETypeByName(ctx, name)
		if err != nil {
			missed[name] = true
			return 0, false
		}
		memo[name] = row
		return row.TypeID, true
	}
	// lookupWithTier also reads a mutated module's name as its base
	// item; base is that base name, "" when the name matched as typed.
	lookupWithTier := func(name string) (id int64, base string, ok bool) {
		if id, ok := lookup(name); ok {
			return id, "", true
		}
		if b, ok := StripMutationPrefix(name); ok {
			if id, ok := lookup(b); ok {
				return id, b, true
			}
		}
		return 0, "", false
	}
	seenBase := map[string]bool{}
	noteBase := func(name, base string) {
		if base != "" && !seenBase[name] {
			seenBase[name] = true
			notes = append(notes, abyssalBaseNote(name, base))
		}
	}

	lines := strings.Split(text, "\n")
	if len(lines) > 500 {
		lines = lines[:500]
	}
	idx := 0
	for ; idx < len(lines); idx++ {
		line := strings.TrimSpace(lines[idx])
		if line == "" {
			continue
		}
		m := EftHeaderRe.FindStringSubmatch(line)
		if m == nil {
			notes = append(notes, "That doesn't look like an EFT fit. The first line should read [Ship name, Fit name].")
			return doc, notes
		}
		shipName := strings.TrimSpace(m[1])
		doc.Name = strings.TrimSpace(m[2])
		if id, ok := lookup(shipName); ok {
			doc.ShipTypeID = id
		} else {
			notes = append(notes, fmt.Sprintf("Couldn't find a ship called %q.", shipName))
		}
		idx++
		break
	}

	seenUnknown := map[string]bool{}
	// EFT writes fitted modules one per line; a module with an
	// "x N" count is carried in the cargo hold.
	counted := map[int]bool{}
	for ; idx < len(lines); idx++ {
		line := strings.TrimSpace(lines[idx])
		if line == "" || line == "[empty]" {
			continue
		}
		qty := 1
		hasQty := false
		body := line
		if m := EftQtyRe.FindStringSubmatch(line); m != nil {
			if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
				qty = n
				hasQty = true
				body = strings.TrimSpace(m[1])
			}
		}
		cleanBody, bpFacts := stripEFTBPAnnotation(body)
		if bpFacts != nil {
			if !hasQty {
				if m := EftQtyRe.FindStringSubmatch(cleanBody); m != nil {
					if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
						qty = n
						hasQty = true
						cleanBody = strings.TrimSpace(m[1])
					}
				}
			}
			if id, ok := lookup(cleanBody); ok {
				doc.Items = append(doc.Items, FitDocItem{TypeID: id, Qty: qty, Cargo: true, Blueprint: bpFacts})
				continue
			}
		}
		if id, base, ok := lookupWithTier(body); ok {
			if hasQty {
				counted[len(doc.Items)] = true
			}
			noteBase(body, base)
			doc.Items = append(doc.Items, FitDocItem{TypeID: id, Qty: qty, AbyssalBase: base != ""})
			continue
		}
		// A "Module, Charge" line: the charge is that module's own;
		// SanitizeFitDoc folds a charge every module of the type
		// shares into the type's.
		if cut := strings.LastIndex(body, ", "); cut > 0 {
			if modID, base, ok := lookupWithTier(strings.TrimSpace(body[:cut])); ok {
				if chargeID, ok := lookup(strings.TrimSpace(body[cut+2:])); ok {
					noteBase(strings.TrimSpace(body[:cut]), base)
					item := FitDocItem{TypeID: modID, Qty: qty, AbyssalBase: base != ""}
					if !hasQty { // a counted line is cargo: it loads nothing
						item.Charges = []int64{chargeID}
					}
					doc.Items = append(doc.Items, item)
					continue
				}
			}
		}
		if !seenUnknown[line] {
			seenUnknown[line] = true
			notes = append(notes, "Couldn't place: "+line)
		}
	}
	if len(counted) > 0 {
		if snap, err := fit.LoadSnapshot(ctx, app.queries, FitDocTypeIDs(doc)); err == nil {
			for i := range doc.Items {
				if !counted[i] {
					continue
				}
				switch FitSlotFamilyOf(snap, doc.Items[i].TypeID) {
				case FitFamilyHigh, FitFamilyMedium, FitFamilyLow, FitFamilyRig, FitFamilySubsystem:
					doc.Items[i].Cargo = true
				}
			}
		}
	}
	SanitizeFitDoc(doc)
	return doc, notes
}

// FormatEFT renders a fit document as EFT text: the [Ship,
// Name] header, low/mid/high/rig/subsystem groups in EFT order,
// then drones and cargo with quantities. Loaded ammunition rides
// on its weapon's line ("Module, Charge"), the shape fitting
// tools read back.
func (app *Builder) FormatEFT(ctx context.Context, doc *FitDoc) string {
	docCopy := *doc
	SanitizeFitDoc(&docCopy)
	doc = &docCopy
	if doc.ShipTypeID <= 0 {
		return ""
	}
	names := app.env.CachedTypeNames(ctx, FitDocTypeIDs(doc))
	nameOf := func(id int64) string {
		if n, ok := names[id]; ok && n != "" {
			return n
		}
		return fmt.Sprintf("Type #%d", id)
	}
	fitName := doc.Name
	if fitName == "" {
		fitName = "Unnamed fit"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "[%s, %s]\n", nameOf(doc.ShipTypeID), fitName)

	// Classification needs the dogma snapshot; without it, keep
	// the document order in one block rather than failing.
	familyOf := map[int64]string{}
	if snap, err := fit.LoadSnapshot(ctx, app.queries, FitDocTypeIDs(doc)); err == nil {
		for _, it := range doc.Items {
			familyOf[it.TypeID] = FitSlotFamilyOf(snap, it.TypeID)
		}
	}
	weaponCharge := func(it *FitDocItem, i int) string {
		if charge := doc.ChargeAt(it, i); charge > 0 {
			return ", " + nameOf(charge)
		}
		return ""
	}

	var sections []string
	for _, family := range []string{FitFamilyLow, FitFamilyMedium, FitFamilyHigh, FitFamilyRig, FitFamilySubsystem} {
		var lines []string
		for _, it := range doc.Items {
			if it.FamilyIn(familyOf) != family {
				continue
			}
			for i := 0; i < it.Qty; i++ {
				lines = append(lines, nameOf(it.TypeID)+weaponCharge(&it, i))
			}
		}
		if len(lines) > 0 {
			sections = append(sections, strings.Join(lines, "\n"))
		}
	}
	for _, family := range []string{FitFamilyDrone, FitFamilyFighter, FitFamilyCargo} {
		var lines []string
		for _, it := range doc.Items {
			if it.FamilyIn(familyOf) != family {
				continue
			}
			lines = append(lines, fmt.Sprintf("%s x%d", nameOf(it.TypeID), it.Qty))
		}
		if len(lines) > 0 {
			sections = append(sections, strings.Join(lines, "\n"))
		}
	}
	// Anything unclassified (no snapshot) keeps its place.
	var rest []string
	known := map[string]bool{FitFamilyLow: true, FitFamilyMedium: true, FitFamilyHigh: true,
		FitFamilyRig: true, FitFamilySubsystem: true, FitFamilyDrone: true, FitFamilyFighter: true, FitFamilyCargo: true}
	for _, it := range doc.Items {
		if known[it.FamilyIn(familyOf)] {
			continue
		}
		rest = append(rest, fmt.Sprintf("%s x%d", nameOf(it.TypeID), it.Qty))
	}
	if len(rest) > 0 {
		sections = append(sections, strings.Join(rest, "\n"))
	}
	if len(sections) > 0 {
		b.WriteString(strings.Join(sections, "\n\n"))
		b.WriteString("\n")
	}
	return b.String()
}

// FittingItemRow is one fitted item line.
type FittingItemRow struct {
	Name     string
	TypeID   int64
	Quantity string // thousands-separated
}

// FittingGroup is one slot-category block of a fitting.
type FittingGroup struct {
	Label string
	Items []FittingItemRow
}

// PublicFitSections groups a stored document's items the way the
// saved-fits list does, resolving every name from the local
// caches. Classification needs the dogma snapshot; without it
// every line lands in Other rather than vanishing.
func (app *Builder) PublicFitSections(ctx context.Context, doc *FitDoc) []FittingGroup {
	typeIDs := []int64{doc.ShipTypeID}
	for _, it := range doc.Items {
		typeIDs = append(typeIDs, it.TypeID)
	}
	names := app.env.CachedTypeNames(ctx, typeIDs)
	nameOf := func(typeID int64) string {
		if n, ok := names[typeID]; ok && n != "" {
			return n
		}
		return "Type #" + idString(typeID)
	}
	familyOf := map[int64]string{}
	if snap, err := fit.LoadSnapshot(ctx, app.queries, typeIDs); err == nil && snap != nil {
		for _, id := range typeIDs {
			familyOf[id] = FitSlotFamilyOf(snap, id)
		}
	}
	familyLabel := map[string]string{
		FitFamilyHigh: "High slots", FitFamilyMedium: "Medium slots",
		FitFamilyLow: "Low slots", FitFamilyRig: "Rig slots",
		FitFamilySubsystem: "Subsystem slots", FitFamilyDrone: "Drone bay", FitFamilyFighter: "Fighter bay",
		FitFamilyCargo: "Cargo hold",
	}
	byFamily := map[string][]FittingItemRow{}
	order := []string{}
	for _, it := range doc.Items {
		family := it.FamilyIn(familyOf)
		if _, ok := familyLabel[family]; !ok {
			family = "other"
		}
		if _, ok := byFamily[family]; !ok {
			order = append(order, family)
		}
		byFamily[family] = append(byFamily[family], FittingItemRow{
			Name: nameOf(it.TypeID), TypeID: it.TypeID,
			Quantity: esi.FormatInt(int64(it.Qty)),
		})
	}
	ordered := []string{FitFamilyHigh, FitFamilyMedium, FitFamilyLow, FitFamilyRig, FitFamilySubsystem, FitFamilyDrone, FitFamilyFighter, FitFamilyCargo}
	seen := map[string]bool{}
	var sections []FittingGroup
	for _, family := range ordered {
		items, ok := byFamily[family]
		if !ok {
			continue
		}
		seen[family] = true
		sections = append(sections, FittingGroup{Label: familyLabel[family], Items: items})
	}
	for _, family := range order {
		if seen[family] {
			continue
		}
		sections = append(sections, FittingGroup{Label: "Other", Items: byFamily[family]})
	}
	return sections
}

// FitCostView is what a fit costs, as every page shows it: the
// fitting tool's stats panel, the public fit page and its card, and
// the browser's price filter all read this one composition.
type FitCostView struct {
	Known    bool
	Hull     string // the ship itself
	Parts    string // every line on the hull: modules, rigs, drones, cargo
	Total    string
	TotalRaw float64
	HullRaw  float64
	PartsRaw float64
	Unpriced int // lines no house price source knows (hull included)
	// BuildPriced is true when any part of the total was
	// priced at the build-cost tier (the house order's last
	// resort, my ruling 2026-11-12): pages asterisk the
	// total and label it, so the figure never poses as a
	// market price.
	BuildPriced bool
	// Lines is the total split by part (hull, modules, rigs,
	// drones, cargo), each with its share of the total; empty
	// parts are left out.
	Lines []FitCostLine
	// Multibuy is the fit as the game's multibuy window takes it
	// (FitMultibuy).
	Multibuy string
}

// FitCostLine is one part of a fit's cost.
type FitCostLine struct {
	Key   string // hull, module, rig, drone, cargo
	Label string
	Value string  // compact ISK
	Pct   float64 // share of the total, 0 to 100
	X     float64 // where its bar segment starts, 0 to 100
	Build bool    // the part's value includes build-cost-tier money
}

// HouseValue is one type's price in the house order (the
// application's houseValues: The Forge's own swept price while fresh,
// then the stored estimate, then the labeled outside fallback inside
// its expiry, then the own price however old, then the build cost),
// with which tier spoke and how old it is. Build and Estimate are the
// tiers a fit view marks.
type HouseValue struct {
	Unit     float64
	Tier     string // the appraisal tier name (module.AppraisalTier*)
	AsOf     time.Time
	Build    bool // the build-cost tier spoke
	Estimate bool // the stored estimate spoke
}

// FitUnitPrice is one unit's price for fit valuation: the house
// value (values, from Env.HouseValues), false when no tier prices the
// type. CCP's guide average and adjusted price are never prices here.
func FitUnitPrice(values map[int64]HouseValue, typeID int64) (float64, bool) {
	p, _, ok := FitUnitPriceTier(values, typeID)
	return p, ok
}

// FitUnitPriceTier is FitUnitPrice with the tier reported:
// build is true when the build-cost tier spoke, so a total
// that includes the figure can be asterisked and labeled.
func FitUnitPriceTier(values map[int64]HouseValue, typeID int64) (price float64, build bool, ok bool) {
	if v, ok := values[typeID]; ok && v.Unit > 0 {
		return v.Unit, v.Build, true
	}
	return 0, false, false
}

// FitCost prices a document from the stored price sources: the
// hull plus every item line. Known is false when nothing in it
// is priced (no sweep or estimate stored yet); the browser
// treats a 0 total as unknown.
func (app *Builder) FitCost(ctx context.Context, doc *FitDoc, familyOf func(int64) string) *FitCostView {
	c := &FitCostView{}
	if doc == nil || doc.ShipTypeID == 0 {
		return c
	}
	ids := make([]int64, 0, len(doc.Items)+1)
	ids = append(ids, doc.ShipTypeID)
	for _, it := range doc.Items {
		ids = append(ids, it.TypeID)
	}
	values := app.env.HouseValues(ctx, ids)
	if len(values) == 0 {
		return c
	}
	hullBuild := false
	if p, b, ok := FitUnitPriceTier(values, doc.ShipTypeID); ok {
		c.HullRaw = p
		hullBuild = b
	} else {
		c.Unpriced++
	}
	part := map[string]float64{}
	partBuild := map[string]bool{}
	for _, it := range doc.Items {
		p, b, ok := FitUnitPriceTier(values, it.TypeID)
		if !ok {
			c.Unpriced++
			continue
		}
		v := float64(it.Qty) * p
		c.PartsRaw += v
		key := "other"
		if familyOf != nil {
			key = fitCostPart(familyOf(it.TypeID), it.Cargo)
		}
		part[key] += v
		if b {
			partBuild[key] = true
		}
	}
	c.TotalRaw = c.HullRaw + c.PartsRaw
	c.BuildPriced = hullBuild || len(partBuild) > 0
	if c.TotalRaw > 0 {
		c.Known = true
		c.Hull = esi.FormatISK(c.HullRaw)
		c.Parts = esi.FormatISK(c.PartsRaw)
		c.Total = esi.FormatISK(c.TotalRaw)
		line := func(key, label string, v float64, build bool) {
			if v > 0 {
				x := 0.0
				if n := len(c.Lines); n > 0 {
					x = c.Lines[n-1].X + c.Lines[n-1].Pct
				}
				c.Lines = append(c.Lines, FitCostLine{Key: key, Label: label, Value: humanize.ISKCompact(v), Pct: v * 100 / c.TotalRaw, X: x, Build: build})
			}
		}
		line("hull", "Hull", c.HullRaw, hullBuild)
		line("module", "Modules", part["module"], partBuild["module"])
		line("rig", "Rigs", part["rig"], partBuild["rig"])
		line("drone", "Drones", part["drone"], partBuild["drone"])
		line("cargo", "Cargo", part["cargo"], partBuild["cargo"])
		line("module", "Fittings", part["other"], partBuild["other"])
	}
	return c
}

// FitMultibuy is the fit as the game's multibuy window takes it: one
// "name<TAB>quantity" line per type, the hull first, then every item
// on or in the ship in fit order, a type's lines summed (cargo
// included). Types without a known name are left out.
func FitMultibuy(doc *FitDoc, nameOf func(int64) string) string {
	if doc == nil || doc.ShipTypeID == 0 {
		return ""
	}
	qty := map[int64]int{doc.ShipTypeID: 1}
	order := []int64{doc.ShipTypeID}
	for _, it := range doc.Items {
		if it.Qty <= 0 {
			continue
		}
		if _, seen := qty[it.TypeID]; !seen {
			order = append(order, it.TypeID)
		}
		qty[it.TypeID] += it.Qty
	}
	var b strings.Builder
	for _, id := range order {
		if name := nameOf(id); name != "" {
			b.WriteString(name + "\t" + strconv.Itoa(qty[id]) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// fitCostPart is the cost part a line counts toward.
func fitCostPart(family string, cargo bool) string {
	switch {
	case cargo:
		return "cargo"
	case family == FitFamilyHigh || family == FitFamilyMedium || family == FitFamilyLow || family == FitFamilySubsystem:
		return "module"
	case family == FitFamilyRig:
		return "rig"
	case family == FitFamilyDrone || family == FitFamilyFighter:
		return "drone"
	case family == FitFamilyCargo:
		return "cargo"
	}
	return "other"
}

// FamilyOf reads each line's family back from the view's slot
// groups, for a cost split without the engine (nil for a view
// that has none).
func (v *FitSimView) FamilyOf() func(int64) string {
	if v == nil || len(v.Groups) == 0 {
		return nil
	}
	fam := map[int64]string{}
	for _, g := range v.Groups {
		for _, c := range g.Chips {
			if _, seen := fam[c.TypeID]; !seen {
				fam[c.TypeID] = g.Key
			}
		}
	}
	return func(id int64) string { return fam[id] }
}

// FitDocPrice is FitCost's total, stored on the fit for the
// browser's max-price filter and sorts (0 = unknown). The worker
// makes the same sum in SQL over the same house values whenever
// prices refresh (RepriceLocalFittings).
func (app *Builder) FitDocPrice(ctx context.Context, doc *FitDoc) float64 {
	return app.FitCost(ctx, doc, nil).TotalRaw
}

// Env is what the foundation needs from the application that is not the
// static data: the name caches, stored snapshots, who is asking, and the
// price sources. Core fills it; nothing here reaches the network.
type Env interface {
	CachedTypeNames(ctx context.Context, ids []int64) map[int64]string
	CachedGroupNames(ctx context.Context, ids []int64) map[int64]string
	// LoadSnapshot reads one stored snapshot of a character; false when
	// it is not there yet. It never fetches.
	LoadSnapshot(ctx context.Context, characterID int64, kind string, out any) bool
	// UserID is the signed-in account, 0 when anonymous.
	UserID(ctx context.Context) int64
	LocationTitle(ctx context.Context, id int64, locType string) string
	// SnapshotRoleMissing reports that the last fetch of a snapshot
	// failed because the character was linked without the needed scope.
	SnapshotRoleMissing(ctx context.Context, characterID int64, kind string) bool
	// HouseValues is each of typeIDs' price in the house order, with
	// its tier (empty when nothing is priced yet): fit valuation.
	HouseValues(ctx context.Context, typeIDs []int64) map[int64]HouseValue
}

// Builder builds fit views from a fit document over the static data
// (queries) and the application's stored state (env).
type Builder struct {
	queries *db.Queries
	env     Env
}

// New returns a Builder.
func New(queries *db.Queries, env Env) *Builder { return &Builder{queries: queries, env: env} }

// ActiveSkillLevels is each trained skill's active level.
func ActiveSkillLevels(skills esi.Skills) map[int64]int {
	levels := make(map[int64]int, len(skills.Skills))
	for _, s := range skills.Skills {
		levels[s.SkillID] = s.ActiveSkillLevel
	}
	return levels
}

func idString(id int64) string { return strconv.FormatInt(id, 10) }
