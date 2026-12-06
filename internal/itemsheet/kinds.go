package itemsheet

import "strings"

// The one registry of how an attribute or figure is drawn: its kind
// names the glyph (the fg-<kind> symbols in base.html) and the colour
// (the k-<kind> classes) it wears on every surface: the fitting
// workbench, its tooltips, the item sheet, the inspectors. The
// fitting views (internal/fitview) and the item sheet (internal/app)
// both read these tables; neither keeps a copy.

// Kinds of figure, one per fg-* glyph.
const (
	KindShield        = "shield"
	KindArmor         = "armor"
	KindStructure     = "structure"
	KindBonus         = "bonus"
	KindShieldBoost   = "shieldboost"
	KindRepair        = "repair"
	KindCapacitor     = "capacitor"
	KindTargeting     = "targeting"
	KindNavigation    = "navigation"
	KindWeapon        = "weapon"
	KindDrones        = "drones"
	KindFitting       = "fitting"
	KindCPU           = "cpu"
	KindPowergrid     = "powergrid"
	KindCalibration   = "calibration"
	KindOptimal       = "optimal"
	KindFalloff       = "falloff"
	KindTracking      = "tracking"
	KindMiscellaneous = "miscellaneous"
)

// Kinds lists every kind, in the order base.html defines its glyphs.
var Kinds = []string{
	KindShield, KindArmor, KindStructure, KindBonus, KindShieldBoost, KindRepair,
	KindCapacitor, KindTargeting, KindNavigation, KindWeapon, KindDrones, KindFitting,
	KindCPU, KindPowergrid, KindCalibration, KindOptimal, KindFalloff, KindTracking,
	KindMiscellaneous,
}

// labelKinds maps a computed figure's label (the fitting views'
// stat rows and tooltips) to its kind.
var labelKinds = map[string]string{
	"DPS": KindWeapon, "Volley": KindWeapon, "Rate of fire": KindWeapon, "Damage": KindWeapon,
	"Optimal": KindOptimal, "Falloff": KindFalloff, "Tracking": KindTracking,
	"Neuts": KindCapacitor, "Cap": KindCapacitor, "Capacitor": KindCapacitor, "Cap recharge": KindCapacitor,
	"Armor HP": KindArmor, "Shield HP": KindShield, "Shield recharge": KindShield,
	"Armor repair": KindRepair, "Shield boosting": KindShieldBoost,
	"Boost": KindNavigation, "Strength": KindNavigation, "Signature": KindNavigation,
	"Speed": KindNavigation, "Microwarpdrive": KindNavigation, "Afterburner": KindNavigation,
	"Evasive": KindNavigation, "Jump": KindNavigation, "Signature on MWD": KindNavigation, "Signature evading": KindNavigation,
	"CPU": KindCPU, "PG": KindPowergrid, "Powergrid": KindPowergrid, "Calibration": KindCalibration,
	"High slots": KindFitting, "Mid slots": KindFitting, "Low slots": KindFitting,
	"Turrets": KindFitting, "Launchers": KindFitting,
}

// KindForLabel is the kind of a computed figure by its label, "" when
// it has none.
func KindForLabel(label string) string { return labelKinds[label] }

// attributeKinds maps an SDE attribute name to its kind where the
// attribute has a glyph of its own rather than its sheet section's:
// fitting costs, range, falloff and tracking, a charge's effect on its
// weapon, repairs and shield boosts.
var attributeKinds = map[string]string{
	// Fitting costs.
	"cpu": KindCPU, "power": KindPowergrid, "upgradeCost": KindCalibration,
	"maxRange": KindOptimal, "falloff": KindFalloff, "trackingSpeed": KindTracking,
	// A charge's effect on its weapon: range, falloff and tracking
	// as the weapon's own; a missile's reach (flight time) as range,
	// its explosion as the signature and speed it hits.
	"weaponRangeMultiplier":   KindOptimal,
	"fallofMultiplier":        KindFalloff,
	"trackingSpeedMultiplier": KindTracking,
	"explosionDelay":          KindOptimal,
	"aoeCloudSize":            KindNavigation,
	"aoeVelocity":             KindNavigation,
	// Repairs read as a wrench, shield boosts as a shield with a plus.
	"armorDamageAmount":             KindRepair,
	"structureDamageAmount":         KindRepair,
	"repairBonus":                   KindRepair,
	"armorDamageAmountBonus":        KindRepair,
	"displayArmorDamageAmountBonus": KindRepair,
	"overloadArmorDamageAmount":     KindRepair,
	"chargedArmorDamageMultiplier":  KindRepair,
	"shieldBonus":                   KindShieldBoost,
	"shieldBoostMultiplier":         KindShieldBoost,
	"displayShieldBoostMultiplier":  KindShieldBoost,
	"overloadShieldBonus":           KindShieldBoost,
	"shieldBonusDurationBonus":      KindShieldBoost,
}

// KindForAttribute is the kind an SDE attribute (by name) has of its
// own, "" when it takes its section's.
func KindForAttribute(name string) string { return attributeKinds[name] }

// FittingCostKind is the kind of a Fitting-section attribute that is a
// fitting cost (CPU, powergrid, calibration), "" for any other.
func FittingCostKind(name string) string {
	switch name {
	case "cpu", "power", "upgradeCost":
		return attributeKinds[name]
	}
	return ""
}

// RowKind is the kind a sheet row is drawn as: the attribute's own
// (KindForAttribute), else its label's (KindForLabel, the fitted
// figures' kinds), else its section's, lower-cased (the sheet's
// sections are named after kinds: Shield, Armor, Capacitor ...).
func RowKind(section string, row Row) string {
	if k := KindForAttribute(row.Name); k != "" {
		return k
	}
	if k := KindForLabel(row.Label); k != "" {
		return k
	}
	return strings.ToLower(section)
}

// ResistKinds are the four damage types in game order, as the res-*
// classes name them: EM, thermal, kinetic, explosive.
var ResistKinds = [4]string{"em", "th", "kin", "exp"}

// Tier is an item's meta tier: Key names its class (meta-<key>) and
// Label is the player's word for it.
type Tier struct {
	Key   string
	Label string
}

// MetaTier is the tier of an SDE meta group (attribute 1692): Tech I
// for none or one it does not know.
func MetaTier(group int) Tier {
	switch group {
	case 2, 53:
		return Tier{"t2", "Tech II"}
	case 3:
		return Tier{"storyline", "Storyline"}
	case 4, 52:
		return Tier{"faction", "Faction"}
	case 5:
		return Tier{"officer", "Officer"}
	case 6:
		return Tier{"deadspace", "Deadspace"}
	case 14:
		return Tier{"t3", "Tech III"}
	case 15:
		return Tier{"abyssal", "Abyssal"}
	default:
		return Tier{"t1", "Tech I"}
	}
}
