package app

import (
	"fmt"

	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
)

// demoFitLine is one line of a demo fit: a type by name, how many,
// where it sits (an ESI flag family: HiSlot, MedSlot, LoSlot,
// RigSlot, DroneBay or Cargo) and the charge a weapon or repairer
// loads ("" for none).
type demoFitLine struct {
	name   string
	qty    int
	slot   string
	charge string
}

// demoFitDef is one of the demo's own fits, defined once: the saved
// fits, the in-game fits, the doctrines and the public Thrasher all
// build from it. Every fit fills its hull's slots, stays inside its
// CPU, power grid and calibration with Sable's skills, and loads its
// weapons; drones only ride hulls with a drone bay.
type demoFitDef struct {
	name, ship string
	lines      []demoFitLine
}

var demoAccountFits = []demoFitDef{
	{"Tama Rifter", "Rifter", []demoFitLine{
		{"200mm AutoCannon II", 3, "HiSlot", "Republic Fleet EMP S"},
		{"1MN Afterburner II", 1, "MedSlot", ""},
		{"Warp Scrambler II", 1, "MedSlot", ""},
		{"Stasis Webifier II", 1, "MedSlot", ""},
		{"Small Ancillary Armor Repairer", 1, "LoSlot", "Nanite Repair Paste"},
		{"200mm Steel Plates II", 1, "LoSlot", ""},
		{"Damage Control II", 1, "LoSlot", ""},
		{"Nanofiber Internal Structure II", 1, "LoSlot", ""},
		{"Small Projectile Burst Aerator I", 1, "RigSlot", ""},
		{"Small Auxiliary Nano Pump I", 1, "RigSlot", ""},
		{"Small Ancillary Current Router I", 1, "RigSlot", ""},
		{"Republic Fleet EMP S", 1000, "Cargo", ""},
		{"Fusion S", 1000, "Cargo", ""},
		{"Nanite Repair Paste", 40, "Cargo", ""},
	}},
	{"Brawl Thrasher", "Thrasher", []demoFitLine{
		{"200mm AutoCannon II", 7, "HiSlot", "Republic Fleet EMP S"},
		{"Small Energy Neutralizer II", 1, "HiSlot", ""},
		{"1MN Afterburner II", 1, "MedSlot", ""},
		{"Warp Scrambler II", 1, "MedSlot", ""},
		{"Medium Shield Extender II", 1, "MedSlot", ""},
		{"Damage Control II", 1, "LoSlot", ""},
		{"Gyrostabilizer II", 1, "LoSlot", ""},
		{"Small Projectile Burst Aerator I", 1, "RigSlot", ""},
		{"Small Core Defense Field Extender I", 2, "RigSlot", ""},
		{"Republic Fleet EMP S", 2000, "Cargo", ""},
		{"Fusion S", 2000, "Cargo", ""},
	}},
	{"Mission Drake", "Drake", []demoFitLine{
		{"Heavy Missile Launcher II", 6, "HiSlot", "Scourge Heavy Missile"},
		{"Salvager I", 1, "HiSlot", ""},
		{"Large Shield Booster II", 1, "MedSlot", ""},
		{"Multispectrum Shield Hardener II", 1, "MedSlot", ""},
		{"Kinetic Shield Hardener II", 1, "MedSlot", ""},
		{"Cap Recharger II", 2, "MedSlot", ""},
		{"10MN Afterburner II", 1, "MedSlot", ""},
		{"Ballistic Control System II", 2, "LoSlot", ""},
		{"Damage Control II", 1, "LoSlot", ""},
		{"Co-Processor II", 1, "LoSlot", ""},
		{"Medium Capacitor Control Circuit I", 2, "RigSlot", ""},
		{"Medium Core Defense Field Extender I", 1, "RigSlot", ""},
		{"Hobgoblin II", 5, "DroneBay", ""},
		{"Scourge Heavy Missile", 3000, "Cargo", ""},
	}},
	{"Fleet Drake", "Drake", []demoFitLine{
		{"Heavy Missile Launcher II", 6, "HiSlot", "Scourge Heavy Missile"},
		{"Small Energy Neutralizer II", 1, "HiSlot", ""},
		{"Large Shield Extender II", 2, "MedSlot", ""},
		{"Multispectrum Shield Hardener II", 2, "MedSlot", ""},
		{"10MN Afterburner II", 1, "MedSlot", ""},
		{"Warp Disruptor II", 1, "MedSlot", ""},
		{"Ballistic Control System II", 2, "LoSlot", ""},
		{"Damage Control II", 1, "LoSlot", ""},
		{"Co-Processor II", 1, "LoSlot", ""},
		{"Medium Core Defense Field Extender I", 3, "RigSlot", ""},
		{"Hobgoblin II", 5, "DroneBay", ""},
		{"Scourge Heavy Missile", 3000, "Cargo", ""},
	}},
	{"Web Vexor", "Vexor", []demoFitLine{
		{"Heavy Electron Blaster II", 4, "HiSlot", "Void M"},
		{"10MN Afterburner II", 1, "MedSlot", ""},
		{"Warp Scrambler II", 1, "MedSlot", ""},
		{"Stasis Webifier II", 1, "MedSlot", ""},
		{"Cap Recharger II", 1, "MedSlot", ""},
		{"Medium Armor Repairer II", 1, "LoSlot", ""},
		{"Damage Control II", 1, "LoSlot", ""},
		{"Multispectrum Energized Membrane II", 1, "LoSlot", ""},
		{"Drone Damage Amplifier II", 2, "LoSlot", ""},
		{"Medium Auxiliary Nano Pump I", 1, "RigSlot", ""},
		{"Medium Trimark Armor Pump I", 2, "RigSlot", ""},
		{"Hammerhead II", 5, "DroneBay", ""},
		{"Hobgoblin II", 5, "DroneBay", ""},
		{"Warrior II", 5, "DroneBay", ""},
		{"Void M", 2000, "Cargo", ""},
		{"Antimatter Charge M", 2000, "Cargo", ""},
	}},
}

// demoFitTypeNames is every hull, module, charge and drone the demo's
// own fits name, for the seed's one-pass type lookup.
func demoFitTypeNames() []string {
	var out []string
	for _, f := range demoAccountFits {
		out = append(out, f.ship)
		for _, l := range f.lines {
			out = append(out, l.name)
			if l.charge != "" {
				out = append(out, l.charge)
			}
		}
	}
	return out
}

// demoFitByName finds one of the demo's own fits by name.
func demoFitByName(name string) (demoFitDef, bool) {
	for _, f := range demoAccountFits {
		if f.name == name {
			return f, true
		}
	}
	return demoFitDef{}, false
}

// demoFitDoc is a demo fit as the editor stores it: the fitted lines,
// drones and cargo, and each weapon's or repairer's loaded charge.
// A type the static data lacks is left out. ok is false for an
// unknown fit or hull.
func (s *demoSeed) demoFitDoc(name string) (doc fitview.FitDoc, ok bool) {
	f, found := demoFitByName(name)
	ship := s.typeID(f.ship)
	if !found || ship == 0 {
		return doc, false
	}
	doc = fitview.FitDoc{Name: f.name, ShipTypeID: ship, Charges: map[int64]int64{}}
	for _, l := range f.lines {
		id := s.typeID(l.name)
		if id == 0 {
			continue
		}
		doc.Items = append(doc.Items, fitview.FitDocItem{TypeID: id, Qty: l.qty})
		if c := s.typeID(l.charge); l.charge != "" && c != 0 {
			doc.Charges[id] = c
		}
	}
	return doc, true
}

// demoFitESI is a demo fit as the game's fitting service lists it:
// one flag per fitted instance (HiSlot0, MedSlot1, ...), drones in
// the DroneBay and the rest in Cargo.
func (s *demoSeed) demoFitESI(fittingID int64, name string) (esi.Fitting, bool) {
	f, found := demoFitByName(name)
	ship := s.typeID(f.ship)
	if !found || ship == 0 {
		return esi.Fitting{}, false
	}
	out := esi.Fitting{FittingID: fittingID, Name: f.name, ShipTypeID: ship}
	next := map[string]int{}
	for _, l := range f.lines {
		id := s.typeID(l.name)
		if id == 0 {
			continue
		}
		switch l.slot {
		case "DroneBay", "Cargo":
			out.Items = append(out.Items, esi.FittingItem{TypeID: id, Quantity: int64(l.qty), Flag: l.slot})
		default:
			for range l.qty {
				out.Items = append(out.Items, esi.FittingItem{TypeID: id, Quantity: 1, Flag: fmt.Sprintf("%s%d", l.slot, next[l.slot])})
				next[l.slot]++
			}
		}
	}
	return out, true
}
