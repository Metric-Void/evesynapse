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
	KindTime          = "time"
	KindHeat          = "heat"
	KindSkill         = "skill"
	KindEwar          = "ewar"
	KindCharge        = "charge"
	KindMeta          = "meta"
	KindRestrict      = "restrict"
	KindMining        = "mining"
	KindMiscellaneous = "miscellaneous"
)

// Kinds lists every kind, in the order base.html defines its glyphs.
var Kinds = []string{
	KindShield, KindArmor, KindStructure, KindBonus, KindShieldBoost, KindRepair,
	KindCapacitor, KindTargeting, KindNavigation, KindWeapon, KindDrones, KindFitting,
	KindCPU, KindPowergrid, KindCalibration, KindOptimal, KindFalloff, KindTracking,
	KindTime, KindHeat, KindSkill, KindEwar, KindCharge, KindMeta, KindRestrict, KindMining,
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
	"chargedArmorDamageMultiplier":  KindRepair,
	"shieldBonus":                   KindShieldBoost,
	"shieldBoostMultiplier":         KindShieldBoost,
	"displayShieldBoostMultiplier":  KindShieldBoost,
	"shieldBonusDurationBonus":      KindShieldBoost,
	// Cycle, reload and delay times, and how long a booster lasts.
	"duration": KindTime, "reloadTime": KindTime, "durationBonus": KindTime,
	"durationSkillBonus": KindTime, "moduleReactivationDelay": KindTime,
	"covertOpsAndReconOpsCloakModuleDelay": KindTime, "boosterDuration": KindTime,
	"boosterLastInjectionDatetime": KindTime, "buffDuration": KindTime,
	"iceHarvestCycleBonus": KindTime, "attributeEngRigTimeBonus": KindTime,
	// Heat: the damage a module takes and every overload bonus.
	"heatDamage": KindHeat, "overloadSelfDurationBonus": KindHeat, "overloadRofBonus": KindHeat,
	"overloadDamageModifier": KindHeat, "overloadHardeningBonus": KindHeat,
	"overloadSpeedFactorBonus": KindHeat, "overloadRangeBonus": KindHeat,
	"overloadECMStrengthBonus": KindHeat, "overloadArmorDamageAmount": KindHeat,
	"overloadShieldBonus": KindHeat, "overloadTrackingModuleStrengthBonus": KindHeat,
	"overloadSensorModuleStrengthBonus": KindHeat,
	// What a pilot trains: the skill heat needs, implant attribute
	// modifiers.
	"requiredThermoDynamicsSkill": KindSkill,
	"willpowerBonus":              KindSkill, "perceptionBonus": KindSkill, "intelligenceBonus": KindSkill,
	"memoryBonus": KindSkill, "charismaBonus": KindSkill,
	// Electronic warfare strengths (the resistances and jammer,
	// scrambler and neutralizer figures come by category).
	"scanSkillEwStrengthBonus": KindEwar, "ecmStrengthBonusPercent": KindEwar, "ecmRangeBonus": KindEwar,
	"ecmJamDuration": KindEwar, "ecmBurstRange": KindEwar,
	// Charges: what a weapon loads and how it uses them.
	"chargeSize": KindCharge, "chargeRate": KindCharge, "launcherGroup": KindCharge,
	"launcherGroup2": KindCharge, "chargeGroup1": KindCharge, "chargeGroup2": KindCharge,
	"chargeGroup3": KindCharge, "chargeGroup4": KindCharge, "chargeGroup5": KindCharge,
	"crystalVolatilityChance": KindCharge, "crystalVolatilityDamage": KindCharge,
	"crystalsGetDamaged": KindCharge, "consumptionType": KindCharge, "consumptionQuantity": KindCharge,
	// Tech and meta level.
	"techLevel": KindMeta, "metaLevelOld": KindMeta,
	// Where and how an item may be used.
	"disallowRepeatingActivation": KindRestrict, "disallowDocking": KindRestrict,
	"disallowInHighSec": KindRestrict, "disallowTethering": KindRestrict,
	"disallowActivateOnWarp": KindRestrict, "disallowActivateInForcefield": KindRestrict,
	"fitsToShipType": KindRestrict, "boosterMaxCharAgeHours": KindRestrict, "maxTypeFitted": KindRestrict,
	// Slots an item takes.
	"rigSize": KindFitting, "implantness": KindFitting, "boosterness": KindFitting,
	"upgradeCapacity": KindCalibration,
	// Bonuses that read as the figure they change.
	"damageMultiplierBonus": KindWeapon, "speedMultiplier": KindWeapon, "rofBonus": KindWeapon,
	"maxRangeBonus": KindOptimal, "rangeSkillBonus": KindOptimal, "empFieldRange": KindOptimal,
	"proximityRange": KindOptimal, "explosionDelayBonus": KindOptimal, "maxFlightTimeBonus": KindOptimal,
	"missileVelocityBonus": KindOptimal,
	"falloffBonus":         KindFalloff, "trackingSpeedBonus": KindTracking,
	"maxTargetRangeBonus": KindTargeting, "scanResolutionBonus": KindTargeting,
	"maxLockedTargetsBonus": KindTargeting, "maxDirectionalScanRange": KindTargeting,
	"scanStrengthBonus": KindTargeting, "structureRigMaxTargetRangeBonus": KindTargeting,
	"structureRigScanResBonus": KindTargeting, "structureRigMaxTargetBonus": KindTargeting,
	"scanGravimetricStrengthPercent": KindTargeting, "scanLadarStrengthPercent": KindTargeting,
	"scanMagnetometricStrengthPercent": KindTargeting, "scanRadarStrengthPercent": KindTargeting,
	"speedBoostFactor": KindNavigation, "massAddition": KindNavigation, "agilityBonus": KindNavigation,
	"agilityMultiplier": KindNavigation, "velocityBonus": KindNavigation, "implantBonusVelocity": KindNavigation,
	"maxVelocityModifier": KindNavigation, "WarpSBonus": KindNavigation, "shipRoleBonusWarpSpeed": KindNavigation,
	"signatureRadiusAdd": KindNavigation, "aoeCloudSizeBonus": KindNavigation, "aoeVelocityBonus": KindNavigation,
	"jumpDriveRange": KindNavigation, "jumpDriveConsumptionType": KindNavigation,
	"jumpDriveConsumptionAmount": KindNavigation, "jumpFatigueMultiplier": KindNavigation,
	"unfitCapCost": KindCapacitor, "jumpDriveCapacitorNeed": KindCapacitor, "rechargeratebonus": KindCapacitor,
	"powerNeedBonus": KindPowergrid, "maxTractorVelocity": KindNavigation, "maxGangModules": KindFitting,
	"powerOutputMultiplier": KindPowergrid, "powerEngineeringOutputBonus": KindPowergrid,
	"structureHPMultiplier": KindStructure, "conversionRigHPCapBonus": KindBonus,
	"emDamageResistanceBonus": KindBonus, "thermalDamageResistanceBonus": KindBonus,
	"kineticDamageResistanceBonus": KindBonus, "explosiveDamageResistanceBonus": KindBonus,
	"passiveThermicDamageResistanceBonus": KindBonus, "passiveKineticDamageResistanceBonus": KindBonus,
	"refiningYieldMultiplier":     KindMining,
	"signatureRadiusBonusPercent": KindNavigation, "consumptionQuantityBonusPercentage": KindCharge,
	// Probe scanning.
	"baseScanRange": KindTargeting, "baseSensorStrength": KindTargeting,
	"baseMaxScanDeviation": KindTargeting, "rangeFactor": KindTargeting,
	// A booster's side effects read as the figure they cut.
	"boosterShieldBoostAmountPenalty": KindShieldBoost, "boosterArmorHPPenalty": KindArmor,
	"boosterArmorRepairAmountPenalty": KindRepair, "boosterShieldCapacityPenalty": KindShield,
	"boosterTurretOptimalRangePenalty": KindOptimal, "boosterTurretTrackingPenalty": KindTracking,
	"boosterTurretFalloffPenalty": KindFalloff, "boosterAOEVelocityPenalty": KindNavigation,
	"boosterMissileVelocityPenalty": KindOptimal, "boosterMissileAOECloudPenalty": KindNavigation,
	"boosterCapacitorCapacityPenalty": KindCapacitor, "boosterMaxVelocityPenalty": KindNavigation,
}

// categoryKinds maps an SDE attribute category to the kind its
// attributes take when they have none of their own: the categories the
// sheet shows under Miscellaneous that still hold one kind of figure.
var categoryKinds = map[int64]string{
	21: KindNavigation, // signature radius and target painters
	22: KindCapacitor,  // energy neutralizers and transfers
	25: KindEwar,       // ECM jammers
	27: KindEwar,       // warp scramblers and disruptors
	28: KindNavigation, // speed factor and stasis webifiers
	36: KindEwar,       // resistances to electronic warfare
	51: KindMining,     // mining yield, residue and crystals
	52: KindHeat,       // heat and its damage
}

// KindForAttribute is the kind an SDE attribute (by name) has of its
// own, "" when it takes its section's.
func KindForAttribute(name string) string { return attributeKinds[name] }

// KindForAttributeCategory resolves an attribute's glyph kind from its
// name first, then its SDE attribute category, falling back to
// KindMiscellaneous.
func KindForAttributeCategory(name string, categoryID int64) string {
	if k := KindForAttribute(name); k != "" {
		return k
	}
	if k := categoryKinds[categoryID]; k != "" {
		return k
	}
	switch categoryID {
	case 1:
		return KindFitting
	case 2:
		return KindShield
	case 3:
		return KindArmor
	case 4:
		return KindStructure
	case 5:
		return KindCapacitor
	case 6:
		return KindTargeting
	case 10, 38:
		return KindDrones
	case 17:
		return KindNavigation
	case 29, 30:
		return KindWeapon
	case 37:
		return KindBonus
	}
	return KindMiscellaneous
}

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
// figures' kinds), else its category's (categoryKinds), else its section's, lower-cased (the sheet's
// sections are named after kinds: Shield, Armor, Capacitor ...).
func RowKind(section string, row Row) string {
	if k := KindForAttribute(row.Name); k != "" {
		return k
	}
	if k := KindForLabel(row.Label); k != "" {
		return k
	}
	if k := categoryKinds[row.category]; k != "" {
		return k
	}
	switch section {
	case "Electronic Warfare":
		return KindEwar
	case "Jump Drive":
		return KindNavigation
	case "Overheating":
		return KindHeat
	case "Bonuses":
		return KindBonus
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
