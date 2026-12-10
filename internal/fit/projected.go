package fit

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Fleet effects: modules other ships run on the fit, friendly (remote
// repairs, capacitor transfers, remote sensor boosters and tracking
// computers) and hostile (webs, target painters, sensor dampeners,
// tracking and guidance disruptors, neutralizers and nosferatus).
// The game's data gives these effects no modifiers (the client works
// them out in code), so the table below names what each changes.
// The modules work at their own figures: the other ship's skills and
// hull bonuses are left out, and a script loaded in a disruptor or
// dampener is not read.

// ProjectedInput is one kind of module another ship runs on the fit,
// and how many of them.
type ProjectedInput struct {
	TypeID int64
	Count  int
}

// MaxProjectedCount bounds one projected line's count.
const MaxProjectedCount = 50

// The projected effects.
const (
	effectRemoteCapTransmitter = 6184
	effectRemoteHullRepairer   = 6185
	effectRemoteShieldBooster  = 6186
	effectEnergyNeutralizer    = 6187
	effectRemoteArmorRepairer  = 6188
	effectEnergyNosferatu      = 6197
	effectSensorDampener       = 6422
	effectGuidanceDisruptor    = 6423
	effectTrackingDisruptor    = 6424
	effectTargetPainter        = 6425
	effectWebifier             = 6426
	effectRemoteSensorBooster  = 6427
	effectRemoteTrackingComp   = 6428
)

// Attributes the projected effects read or change.
const (
	attrPowerTransferAmount     = 90
	attrEnergyNeutralizerAmount = 97
	attrMaxTargetRangeBonus     = 309
	attrFalloffBonus            = 349
	attrMaxRangeBonus           = 351
	attrMissileVelocityBonus    = 547
	attrScanResolutionBonus     = 566
	attrExplosionDelayBonus     = 596
	attrTrackingSpeedBonus      = 767
	attrAoeVelocityBonus        = 847
	attrAoeCloudSizeBonus       = 848
	attrScanGravPercent         = 1027
	attrScanLadarPercent        = 1028
	attrScanMagnetoPercent      = 1029
	attrScanRadarPercent        = 1030
	skillGunnery                = 3300
	skillMissileLauncherOp      = 3319
)

// projectedMod is one attribute a projected effect changes, by a
// percentage the module carries: on the hull, the fit's turrets or
// its missiles.
type projectedMod struct {
	on         string // "ship", "turrets" or "missiles"
	attr, from int64
}

var projectedMods = map[int64][]projectedMod{
	effectWebifier:      {{"ship", AttrMaxVelocity, AttrSpeedFactor}},
	effectTargetPainter: {{"ship", AttrSignatureRadius, attrSignatureRadiusBonus}},
	effectSensorDampener: {
		{"ship", AttrMaxTargetRange, attrMaxTargetRangeBonus}, {"ship", AttrScanResolution, attrScanResolutionBonus},
	},
	effectRemoteSensorBooster: {
		{"ship", AttrMaxTargetRange, attrMaxTargetRangeBonus}, {"ship", AttrScanResolution, attrScanResolutionBonus},
		{"ship", AttrScanGravimetric, attrScanGravPercent}, {"ship", AttrScanLadar, attrScanLadarPercent},
		{"ship", AttrScanMagnetometric, attrScanMagnetoPercent}, {"ship", AttrScanRadar, attrScanRadarPercent},
	},
	effectTrackingDisruptor: {
		{"turrets", AttrMaxRange, attrMaxRangeBonus}, {"turrets", AttrFalloff, attrFalloffBonus}, {"turrets", AttrTrackingSpeed, attrTrackingSpeedBonus},
	},
	effectRemoteTrackingComp: {
		{"turrets", AttrMaxRange, attrMaxRangeBonus}, {"turrets", AttrFalloff, attrFalloffBonus}, {"turrets", AttrTrackingSpeed, attrTrackingSpeedBonus},
	},
	effectGuidanceDisruptor: {
		{"missiles", attrAoeCloudSize, attrAoeCloudSizeBonus}, {"missiles", attrAoeVelocity, attrAoeVelocityBonus},
		{"missiles", AttrMaxVelocity, attrMissileVelocityBonus}, {"missiles", attrExplosionDelay, attrExplosionDelayBonus},
	},
}

// ProjectedKind says what a module does when another ship runs it on
// the fit: "" for a module that is not a fleet effect, else one of
// shield, armor, hull (remote repair), captransfer, sensorboost,
// trackinglink (friendly), web, paint, damp, trackingdisrupt,
// guidancedisrupt, neut and nos (hostile).
func ProjectedKind(snap *Snapshot, typeID int64) string {
	for _, id := range snap.TypeEffects[typeID] {
		switch id {
		case effectRemoteShieldBooster:
			return "shield"
		case effectRemoteArmorRepairer:
			return "armor"
		case effectRemoteHullRepairer:
			return "hull"
		case effectRemoteCapTransmitter:
			return "captransfer"
		case effectRemoteSensorBooster:
			return "sensorboost"
		case effectRemoteTrackingComp:
			return "trackinglink"
		case effectWebifier:
			return "web"
		case effectTargetPainter:
			return "paint"
		case effectSensorDampener:
			return "damp"
		case effectTrackingDisruptor:
			return "trackingdisrupt"
		case effectGuidanceDisruptor:
			return "guidancedisrupt"
		case effectEnergyNeutralizer:
			return "neut"
		case effectEnergyNosferatu:
			return "nos"
		}
	}
	return ""
}

// ProjectedHostile reports whether a projected kind works against the
// fit.
func ProjectedHostile(kind string) bool {
	switch kind {
	case "web", "paint", "damp", "trackingdisrupt", "guidancedisrupt", "neut", "nos":
		return true
	}
	return false
}

// addProjected builds an entity for each projected line that is a
// fleet effect; the rest are ignored. They sit outside the fit: never
// fitted, never counted, and only their table modifiers bind.
func (f *fitting) addProjected(lines []ProjectedInput) {
	for _, p := range lines {
		if p.TypeID <= 0 || p.Count <= 0 || ProjectedKind(f.snap, p.TypeID) == "" {
			continue
		}
		f.projected = append(f.projected, &entity{
			key:       fmt.Sprintf("projected:%d:%d", p.TypeID, len(f.projected)),
			kind:      entModule,
			typeID:    p.TypeID,
			instances: min(p.Count, MaxProjectedCount),
			base:      cloneAttrMap(f.snap.Attrs[p.TypeID]),
			calc:      map[int64]float64{},
		})
	}
}

// bindProjected binds each projected module's table modifiers, once per
// module so the game's stacking penalties see each copy alongside the
// fit's own modules.
func (f *fitting) bindProjected() {
	for _, src := range f.projected {
		for _, effectID := range f.snap.TypeEffects[src.typeID] {
			for _, pm := range projectedMods[effectID] {
				var targets []*entity
				switch pm.on {
				case "ship":
					targets = []*entity{f.ship}
				case "turrets":
					for _, t := range f.fitted {
						if t.kind == entModule && f.snap.requiresSkill(t.typeID, skillGunnery) {
							targets = append(targets, t)
						}
					}
				case "missiles":
					for _, t := range f.charges {
						if f.snap.requiresSkill(t.typeID, skillMissileLauncherOp) {
							targets = append(targets, t)
						}
					}
				}
				m := Modifier{Func: "ItemModifier", Domain: "targetID", ModifiedAttr: pm.attr, ModifyingAttr: pm.from, Operation: opPostPercent}
				for _, t := range targets {
					for i := 0; i < src.instances; i++ {
						f.apps = append(f.apps, application{source: src, target: t, effectID: effectID, mod: m})
					}
				}
			}
		}
	}
}

// projectedFlows totals what the projected modules move each second:
// remote repair into each layer, capacitor transferred in and drained
// out, and lists their cycles for the capacitor and tank charts.
func (f *fitting) projectedFlows() {
	snap, res := f.snap, f.res
	for _, src := range f.projected {
		cycle := src.get(snap, AttrDuration) / 1000
		if cycle <= 0 {
			continue
		}
		n := float64(src.instances)
		cc := CapCycle{TypeID: src.typeID, Count: src.instances, Cycle: cycle}
		switch ProjectedKind(snap, src.typeID) {
		case "shield":
			cc.Layer, cc.Repair, cc.Remote = RepairShield, n*src.get(snap, AttrShieldBonus), true
			res.IncomingShieldRate += cc.Repair / cycle
		case "armor":
			cc.Layer, cc.Repair, cc.Remote = RepairArmor, n*src.get(snap, AttrArmorDamageAmount), true
			res.IncomingArmorRate += cc.Repair / cycle
		case "hull":
			cc.Layer, cc.Repair, cc.Remote = RepairHull, n*src.get(snap, AttrStructureDamageAmt), true
			res.IncomingHullRate += cc.Repair / cycle
		case "captransfer":
			amt := n * src.get(snap, attrPowerTransferAmount)
			res.CapTransferRate += amt / cycle
			cc.Transfer = amt
		case "neut":
			amt := n * src.get(snap, attrEnergyNeutralizerAmount)
			res.CapDrainRate += amt / cycle
			cc.Drain = amt
		case "nos":
			amt := n * src.get(snap, attrPowerTransferAmount)
			res.CapDrainRate += amt / cycle
			cc.Drain = amt
		}
		if cc.Transfer > 0 || cc.Drain > 0 || cc.Repair > 0 {
			res.CapCycles = append(res.CapCycles, cc)
		}
	}
}

// projectedLabels names the attributes projected modules change, for
// ProjectedWords; the sensor strengths are left out of the words.
var projectedLabels = map[int64]string{
	AttrMaxVelocity:     "speed",
	AttrSignatureRadius: "signature",
	AttrMaxTargetRange:  "lock range",
	AttrScanResolution:  "scan resolution",
	AttrMaxRange:        "optimal",
	AttrFalloff:         "falloff",
	AttrTrackingSpeed:   "tracking",
	attrAoeCloudSize:    "explosion radius",
	attrAoeVelocity:     "explosion velocity",
	attrExplosionDelay:  "flight time",
}

// ProjectedWords says what count of a projected module does to the
// fit at the module's own figures: "+240 HP/s shield", "-60% speed".
func ProjectedWords(snap *Snapshot, typeID int64, count int) string {
	attrs := snap.Attrs[typeID]
	n := float64(max(count, 1))
	cycle := attrs[AttrDuration] / 1000
	rate := func(attr int64) float64 {
		if cycle <= 0 {
			return 0
		}
		return n * attrs[attr] / cycle
	}
	kind := ProjectedKind(snap, typeID)
	switch kind {
	case "shield":
		return fmt.Sprintf("+%s HP/s shield", fmt1(rate(AttrShieldBonus)))
	case "armor":
		return fmt.Sprintf("+%s HP/s armor", fmt1(rate(AttrArmorDamageAmount)))
	case "hull":
		return fmt.Sprintf("+%s HP/s hull", fmt1(rate(AttrStructureDamageAmt)))
	case "captransfer":
		return fmt.Sprintf("+%s GJ/s capacitor", fmt1(rate(attrPowerTransferAmount)))
	case "neut":
		return fmt.Sprintf("-%s GJ/s capacitor", fmt1(rate(attrEnergyNeutralizerAmount)))
	case "nos":
		return fmt.Sprintf("-%s GJ/s capacitor", fmt1(rate(attrPowerTransferAmount)))
	case "":
		return ""
	}
	var parts []string
	for _, effectID := range snap.TypeEffects[typeID] {
		for _, pm := range projectedMods[effectID] {
			label, ok := projectedLabels[pm.attr]
			if pm.on == "missiles" && pm.attr == AttrMaxVelocity {
				label = "missile speed"
			}
			v := attrs[pm.from]
			if !ok || v == 0 {
				continue
			}
			sign := "+"
			if v < 0 {
				sign = "-"
			}
			parts = append(parts, fmt.Sprintf("%s%s%% %s", sign, fmt1(math.Abs(v)), label))
		}
	}
	out := strings.Join(parts, ", ")
	if count > 1 && out != "" {
		out += " each, with stacking penalties"
	}
	return out
}

// fmt1 is v to one decimal place, without a trailing ".0".
func fmt1(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}
