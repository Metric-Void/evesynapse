// Package reactionplan is the reactions engine: EVE reaction math over
// reaction formulas (material and time factors, job fees), chain
// expansion with make or buy per product, batch rounding with excess,
// job splitting and slot filling, and the profit, demand and hauling
// figures. It is pure: no database or HTTP. internal/app/reactions
// feeds it formulas, prices and the pilot's facility.
//
// Reaction formulas cannot be researched: there is no formula ME or
// TE. Materials drop only through the refinery's ME rig, and time
// through the hull, the rig and the Reactions skill.
package reactionplan

import (
	"errors"
	"math"
)

// Category is a formula family, from the product's SDE group.
type Category string

const (
	Simple      Category = "simple"
	Unrefined   Category = "unrefined"
	Composite   Category = "composite"
	Hybrid      Category = "hybrid"
	Biochemical Category = "biochemical"
	Molecular   Category = "molecular"
)

// Categories lists the families in display order.
var Categories = []Category{Composite, Simple, Hybrid, Biochemical, Molecular, Unrefined}

// CategoryOfGroup maps a product's SDE group name to its family; ""
// for a group that is not a reaction product.
func CategoryOfGroup(group string) Category {
	switch group {
	case "Intermediate Materials":
		return Simple
	case "Unrefined Mineral":
		return Unrefined
	case "Composite":
		return Composite
	case "Hybrid Polymers":
		return Hybrid
	case "Biochemical Material":
		return Biochemical
	case "Molecular-Forged Materials":
		return Molecular
	}
	return ""
}

// Label is the family's display name.
func (c Category) Label() string {
	switch c {
	case Simple:
		return "Simple"
	case Unrefined:
		return "Unrefined"
	case Composite:
		return "Composite"
	case Hybrid:
		return "Hybrid Polymer"
	case Biochemical:
		return "Biochemical"
	case Molecular:
		return "Molecular-Forged"
	}
	return ""
}

// Material is one input of a formula: base units per run.
type Material struct {
	TypeID   int64
	Quantity int64
}

// Formula is one reaction formula.
type Formula struct {
	FormulaTypeID   int64
	ProductTypeID   int64
	ProductQuantity int64 // units per run, >= 1
	TimeSeconds     int64 // base seconds per run
	MaxRuns         int64 // runs per job cap; 0 = none
	Category        Category
	Materials       []Material
}

// Refinery hulls (SDE type IDs).
const (
	AthanorTypeID int64 = 35835
	TataraTypeID  int64 = 35836
)

// Reaction skills (SDE type IDs). Reaction slots are 1 + Mass
// Reactions + Advanced Mass Reactions.
const (
	ReactionsSkill            int64 = 45746
	MassReactionsSkill        int64 = 45748
	AdvancedMassReactionSkill int64 = 45749
)

// MaxSlotsPerCharacter is 1 + 5 + 5.
const MaxSlotsPerCharacter = 11

// SCCSurcharge is the SCC surcharge on every industry job's EIV.
const SCCSurcharge = 0.04

// RigTier is a reactor rig tier.
type RigTier string

const (
	RigNone RigTier = "none"
	RigT1   RigTier = "t1"
	RigT2   RigTier = "t2"
)

// ParseRig reads a rig tier; anything unknown is no rig.
func ParseRig(s string) RigTier {
	switch RigTier(s) {
	case RigT1, RigT2:
		return RigTier(s)
	}
	return RigNone
}

// MaterialBonus is the rig's base material reduction (fraction).
func (r RigTier) MaterialBonus() float64 {
	switch r {
	case RigT1:
		return 0.02
	case RigT2:
		return 0.024
	}
	return 0
}

// TimeBonus is the rig's base time reduction (fraction).
func (r RigTier) TimeBonus() float64 {
	switch r {
	case RigT1:
		return 0.20
	case RigT2:
		return 0.24
	}
	return 0
}

// Band is a security band. Reactions run only in low, null and
// wormhole space.
type Band string

const (
	High Band = "high"
	Low  Band = "low"
	Null Band = "null"
	WH   Band = "wh"
)

// ParseBand reads a band; anything unknown is low (the weaker rig
// multiplier, never a better one).
func ParseBand(s string) Band {
	switch Band(s) {
	case High, Null, WH:
		return Band(s)
	}
	return Low
}

// BandOf classifies a system by its true security and whether it is
// a wormhole (J-space) system. High security starts at 0.45 (it
// displays as 0.5).
func BandOf(security float64, wormhole bool) Band {
	switch {
	case wormhole:
		return WH
	case security >= 0.45:
		return High
	case security <= 0:
		return Null
	}
	return Low
}

// IsWormholeSystem reports whether a solar system ID is in J-space.
func IsWormholeSystem(systemID int64) bool {
	return systemID >= 31000000 && systemID < 32000000
}

// Label is the band's display name.
func (b Band) Label() string {
	switch b {
	case High:
		return "Highsec"
	case Null:
		return "Nullsec"
	case WH:
		return "Wormhole"
	}
	return "Lowsec"
}

// RigMultiplier is the rig security multiplier: 1.0 in low, 1.1 in
// null and wormhole space.
func (b Band) RigMultiplier() float64 {
	if b == Null || b == WH {
		return 1.1
	}
	return 1.0
}

// Facility is a refinery as the math sees it.
type Facility struct {
	Hull  int64 // AthanorTypeID or TataraTypeID
	MERig RigTier
	TERig RigTier
	Band  Band
	SCI   float64 // reaction system cost index, fraction
	Tax   float64 // facility tax, fraction
}

var (
	// ErrHighsec: reactions cannot run in high security space.
	ErrHighsec = errors.New("reactions cannot run in high security space")
	// ErrNotRefinery: only an Athanor or a Tatara runs reactions.
	ErrNotRefinery = errors.New("only an Athanor or a Tatara runs reactions")
	// ErrUnsupportedFacility: an exact facility fitting could not resolve
	// product-specific reaction factors for the target.
	ErrUnsupportedFacility = errors.New("exact facility cannot resolve this reaction product")
)

// Validate reports why the facility cannot run reactions, or nil.
func (f Facility) Validate() error {
	if f.Hull != AthanorTypeID && f.Hull != TataraTypeID {
		return ErrNotRefinery
	}
	if f.Band == High {
		return ErrHighsec
	}
	return nil
}

// HullTimeFactor is the hull's reaction time factor: Tatara 0.75.
func (f Facility) HullTimeFactor() float64 {
	if f.Hull == TataraTypeID {
		return 0.75
	}
	return 1
}

// MaterialFactor is 1 - rigME x band multiplier.
func (f Facility) MaterialFactor() float64 {
	return 1 - f.MERig.MaterialBonus()*f.Band.RigMultiplier()
}

// TimeFactor is hull x (1 - 4% per Reactions level) x (1 - rigTE x
// band multiplier).
func (f Facility) TimeFactor(reactionsLevel int) float64 {
	if reactionsLevel < 0 {
		reactionsLevel = 0
	}
	if reactionsLevel > 5 {
		reactionsLevel = 5
	}
	return f.HullTimeFactor() * (1 - 0.04*float64(reactionsLevel)) * (1 - f.TERig.TimeBonus()*f.Band.RigMultiplier())
}

// FeeRate is the job cost rate on EIV: SCI + facility tax + SCC.
func (f Facility) FeeRate() float64 {
	return f.SCI + f.Tax + SCCSurcharge
}

// round2 drops float noise the way the game does before rounding up
// (100 x 0.976 must be 97.6, not 97.60000000000001).
func round2(x float64) float64 {
	return math.Round(x*100) / 100
}

// Quantity is one job's input units: max(runs, ceil(base x runs x
// factor)). Rounding is per job, so splitting a batch can add units.
func Quantity(base, runs int64, materialFactor float64) int64 {
	if base <= 0 || runs <= 0 {
		return 0
	}
	q := int64(math.Ceil(round2(float64(base) * float64(runs) * materialFactor)))
	if q < runs {
		q = runs
	}
	return q
}

// Seconds is one job's duration.
func Seconds(baseSeconds, runs int64, timeFactor float64) int64 {
	if baseSeconds <= 0 || runs <= 0 {
		return 0
	}
	return int64(math.Ceil(round2(float64(baseSeconds) * float64(runs) * timeFactor)))
}

// EIV is the estimated item value of runs of a formula: base input
// quantities at CCP adjusted prices (the job fee basis). CCP publishes
// 0 for some inputs, and 0 is what the game charges for them; ok is
// false only when an input has no adjusted price on file at all.
func EIV(f *Formula, runs int64, adjusted map[int64]float64) (eiv float64, ok bool) {
	ok = true
	for _, m := range f.Materials {
		p, has := adjusted[m.TypeID]
		if !has || p < 0 {
			ok = false
			continue
		}
		eiv += p * float64(m.Quantity) * float64(runs)
	}
	return eiv, ok
}

// JobFee is the job cost for runs of a formula in a facility.
func JobFee(f *Formula, runs int64, fac Facility, adjusted map[int64]float64) (float64, bool) {
	eiv, ok := EIV(f, runs, adjusted)
	return eiv * fac.FeeRate(), ok
}

// HullName names a refinery hull.
func HullName(id int64) string {
	switch id {
	case AthanorTypeID:
		return "Athanor"
	case TataraTypeID:
		return "Tatara"
	}
	return "Refinery"
}

// Preset is a built-in refinery for a pilot with no saved one.
type Preset struct {
	Key  string
	Hull int64
	Rig  RigTier
	Band Band
}

// Presets are the built-in refineries, the first the default.
var Presets = []Preset{
	{"tatara-null", TataraTypeID, RigT2, Null},
	{"athanor-null", AthanorTypeID, RigT1, Null},
	{"tatara-low", TataraTypeID, RigT2, Low},
	{"athanor-low", AthanorTypeID, RigT1, Low},
	{"tatara-wh", TataraTypeID, RigT2, WH},
}

// PresetByKey finds a preset; ok is false for an unknown key.
func PresetByKey(key string) (Preset, bool) {
	for _, p := range Presets {
		if p.Key == key {
			return p, true
		}
	}
	return Preset{}, false
}

// Facility is the preset as a facility, without its cost index.
func (p Preset) Facility() Facility {
	return Facility{Hull: p.Hull, MERig: p.Rig, TERig: p.Rig, Band: p.Band}
}

// Label names the preset ("Nullsec Tatara, T2 rigs").
func (p Preset) Label() string {
	rig := "no"
	switch p.Rig {
	case RigT1:
		rig = "T1"
	case RigT2:
		rig = "T2"
	}
	return p.Band.Label() + " " + HullName(p.Hull) + ", " + rig + " rigs"
}

func Slots(massReactions, advancedMassReactions int) int {
	clamp := func(n int) int { return max(0, min(5, n)) }
	return 1 + clamp(massReactions) + clamp(advancedMassReactions)
}
