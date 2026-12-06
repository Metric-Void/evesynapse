package itemsheet

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	db "evesynapse/internal/db/sqlc"
)

// The one way a mutated (abyssal) item's rolls are read and shown:
// the stored rolls and percentiles parsed once, each roll drawn as an
// AttrRow with its kind's glyph and colour, the source module's value
// as its base, the change and whether it is good, and where it landed
// in the mutaplasmid's band. The contracts pages, the Assets inspector
// and appraisals all read it; the ui-rolls partial draws it compact
// (no bars: appraisal lines, item rows, tooltips) or full (with the
// band position bars: the contract pages).

// Rolled is one mutated item as every surface shows it.
type Rolled struct {
	ItemID        int64
	SourceTypeID  int64
	SourceName    string
	MutatorTypeID int64
	MutatorName   string
	Score         float64 // 0..1, valid when HasScore
	HasScore      bool
	// Rows are the rolls: the attributes the mutaplasmid moves (or,
	// for an item not yet scored, the ones that differ from the
	// source module), in the sheet's order.
	Rows []AttrRow
	// Derived are figures the scorer works out from the rolls (DPS,
	// repair per second), each with its band position.
	Derived []AttrRow
}

// ScoreText is the roll score as a figure, "84 / 100", "" unscored.
func (r *Rolled) ScoreText() string {
	if r == nil || !r.HasScore {
		return ""
	}
	return ScoreText(r.Score)
}

// ScoreTag is the roll score as a tag beside a name, "Roll 84/100",
// "" unscored.
func (r *Rolled) ScoreTag() string {
	if r == nil || !r.HasScore {
		return ""
	}
	return ScoreTag(r.Score)
}

// ScoreText is a 0..1 roll score as "84 / 100".
func ScoreText(score float64) string { return fmt.Sprintf("%d / 100", scorePoints(score)) }

// ScoreTag is a 0..1 roll score as "Roll 84/100".
func ScoreTag(score float64) string { return fmt.Sprintf("Roll %d/100", scorePoints(score)) }

func scorePoints(score float64) int { return int(score*100 + 0.5) }

// RollsView is what the ui-rolls partial renders: the rows, with the
// band position bars when Full.
type RollsView struct {
	Rows []AttrRow
	Full bool
}

// Compact is the rolls without bars.
func (r *Rolled) Compact() RollsView {
	if r == nil {
		return RollsView{}
	}
	return RollsView{Rows: r.Rows}
}

// Full is the rolls with their band position bars.
func (r *Rolled) Full() RollsView {
	if r == nil {
		return RollsView{}
	}
	return RollsView{Rows: r.Rows, Full: true}
}

// Changed is the rolls that moved off the source module's value
// (a compact list drops the ones that landed on it).
func (r *Rolled) Changed() RollsView {
	if r == nil {
		return RollsView{}
	}
	out := RollsView{}
	for _, row := range r.Rows {
		if row.Changed {
			out.Rows = append(out.Rows, row)
		}
	}
	return out
}

// DerivedView is the derived figures with their band position bars.
func (r *Rolled) DerivedView() RollsView {
	if r == nil {
		return RollsView{}
	}
	return RollsView{Rows: r.Derived, Full: true}
}

// ParseRolls reads a stored abyssal item's attributes (ESI's dynamic
// item list, [{attribute_id, value}]) as attribute id to value.
func ParseRolls(raw []byte) (map[int64]float64, error) {
	var rows []struct {
		AttributeID int64   `json:"attribute_id"`
		Value       float64 `json:"value"`
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make(map[int64]float64, len(rows))
	for _, r := range rows {
		out[r.AttributeID] = r.Value
	}
	return out, nil
}

// ParsePercentiles reads a stored item's roll percentiles ({"attrId":
// 0..1}, direction-adjusted so 1 is the best end of the band). It
// holds exactly the attributes the mutaplasmid moves; nil when the
// item is not scored yet.
func ParsePercentiles(raw []byte) map[int64]float64 {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]float64
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	out := make(map[int64]float64, len(m))
	for k, v := range m {
		var id int64
		if _, err := fmt.Sscan(k, &id); err == nil && id > 0 {
			out[id] = v
		}
	}
	return out
}

// ParseDerived reads a stored item's derived figures
// ([{key, label, value, pct}]) as rows with their band position.
func ParseDerived(raw []byte) []AttrRow {
	if len(raw) == 0 {
		return nil
	}
	var rows []struct {
		Label string  `json:"label"`
		Value float64 `json:"value"`
		Pct   float64 `json:"pct"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil
	}
	out := make([]AttrRow, 0, len(rows))
	for _, d := range rows {
		out = append(out, AttrRow{Label: d.Label, Value: Number(d.Value), Kind: KindForLabel(d.Label),
			RollPct: int(d.Pct*100 + 0.5), HasRoll: true, Changed: true, Good: true})
	}
	return out
}

// BuildRolls is the rolls as rows: the source module's sheet with the
// rolled values laid over it, keeping the attributes the percentiles
// name (the mutaplasmid's), or with no percentiles the ones that moved
// off the base. Each row takes its kind (RowKind), the short roll name
// (RollLabel) and its band position; fb covers rolls the sheet does not
// show. src may be nil.
func BuildRolls(src *Sheet, rolls, pcts map[int64]float64, fb RollFallback) []AttrRow {
	if len(rolls) == 0 {
		return nil
	}
	keep := func(id int64, changed bool) (int, bool, bool) {
		p, inBand := pcts[id]
		if len(pcts) > 0 {
			return int(math.Round(p * 100)), inBand, inBand
		}
		return 0, false, changed
	}
	var out []AttrRow
	seen := map[int64]bool{}
	if sh := src.WithValues(rolls); sh != nil {
		for _, sec := range sh.Sections {
			for _, row := range sec.Rows {
				if _, rolled := rolls[row.AttributeID]; !rolled || seen[row.AttributeID] {
					continue
				}
				pct, hasRoll, ok := keep(row.AttributeID, row.Changed)
				if !ok {
					continue
				}
				seen[row.AttributeID] = true
				ar := AttrRow{
					Label: RollLabel(row.AttributeID, row.Label), Value: row.Value, Link: row.Link,
					BaseValue: row.BaseValue, Delta: row.Delta, Changed: row.Changed, Good: row.Good || !row.Changed,
					Kind: RowKind(sec.Title, row), RollPct: pct, HasRoll: hasRoll,
				}
				out = append(out, ar)
			}
		}
	}
	// Rolled attributes the sheet does not show (a hidden category,
	// or no sheet at all): from the source type's raw values and the
	// attribute's dogma name, in attribute order.
	var rest []int64
	for id := range rolls {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i] < rest[j] })
	for _, id := range rest {
		v := rolls[id]
		bv, hasBase := fb.Base[id]
		changed := hasBase && math.Abs(v-bv) > 1e-6*math.Max(1, math.Abs(bv))
		pct, hasRoll, ok := keep(id, changed)
		if !ok {
			continue
		}
		meta := fb.Meta[id]
		ar := AttrRow{Label: RollLabel(id, meta.Name), Value: Number(v), Kind: KindForAttribute(meta.Name),
			Changed: changed, Good: true, RollPct: pct, HasRoll: hasRoll}
		if hasBase && changed {
			ar.BaseValue = Number(bv)
			if bv != 0 {
				d := (v - bv) / math.Abs(bv) * 100
				ar.Delta = fmt.Sprintf("%+.1f%%", d)
				ar.Good = (d > 0) == meta.HighIsGood
			} else {
				ar.Good = (v > 0) == meta.HighIsGood
			}
		}
		out = append(out, ar)
	}
	return out
}

// RollFallback is what BuildRolls needs for a rolled attribute the
// source sheet does not show: the source type's raw values and each
// attribute's dogma name and direction.
type RollFallback struct {
	Base map[int64]float64
	Meta map[int64]AttrMeta
}

// AttrMeta is an attribute's dogma name and whether more is better.
type AttrMeta struct {
	Name       string
	HighIsGood bool
}

// RolledQuerier is the reads LoadRolled needs: the sheet's, plus the
// batched dogma reads for the fallback.
type RolledQuerier interface {
	Querier
	ListSDETypeAttributesByIDs(ctx context.Context, typeIds []int64) ([]db.SdeTypeAttribute, error)
	ListSDEAttributeTypesByIDs(ctx context.Context, attributeIds []int64) ([]db.ListSDEAttributeTypesByIDsRow, error)
}

// LoadRolled builds the Rolled view of stored abyssal items, keyed by
// item id: one read for the attributes' dogma names, one for the
// source modules' raw values, and each source module's sheet loaded
// once however many items share it. name resolves a type's name (the
// source module and the mutaplasmid); nil leaves the names empty.
func LoadRolled(ctx context.Context, q RolledQuerier, items []db.AbyssalItem, name func(int64) string) map[int64]*Rolled {
	out := make(map[int64]*Rolled, len(items))
	if len(items) == 0 {
		return out
	}
	rollsOf := make(map[int64]map[int64]float64, len(items))
	attrSet, srcSet := map[int64]bool{}, map[int64]bool{}
	for _, ab := range items {
		rolls, err := ParseRolls(ab.Attributes)
		if err != nil {
			continue
		}
		rollsOf[ab.ItemID] = rolls
		for id := range rolls {
			attrSet[id] = true
		}
		srcSet[ab.SourceTypeID] = true
	}
	fb := RollFallback{Base: map[int64]float64{}, Meta: map[int64]AttrMeta{}}
	baseBySrc := map[int64]map[int64]float64{}
	if ids := setKeys(attrSet); len(ids) > 0 {
		if rows, err := q.ListSDEAttributeTypesByIDs(ctx, ids); err == nil {
			for _, r := range rows {
				fb.Meta[r.AttributeID] = AttrMeta{Name: r.Name, HighIsGood: r.HighIsGood != 0}
			}
		}
	}
	if ids := setKeys(srcSet); len(ids) > 0 {
		if rows, err := q.ListSDETypeAttributesByIDs(ctx, ids); err == nil {
			for _, r := range rows {
				if baseBySrc[r.TypeID] == nil {
					baseBySrc[r.TypeID] = map[int64]float64{}
				}
				baseBySrc[r.TypeID][r.AttributeID] = r.Value
			}
		}
	}
	sheets := map[int64]*Sheet{}
	for _, ab := range items {
		rolls, ok := rollsOf[ab.ItemID]
		if !ok {
			continue
		}
		src, loaded := sheets[ab.SourceTypeID]
		if !loaded {
			src, _ = Load(ctx, q, ab.SourceTypeID)
			sheets[ab.SourceTypeID] = src
		}
		r := &Rolled{ItemID: ab.ItemID, SourceTypeID: ab.SourceTypeID, MutatorTypeID: ab.MutatorTypeID,
			Derived: ParseDerived(ab.DerivedStats)}
		if name != nil {
			r.SourceName, r.MutatorName = name(ab.SourceTypeID), name(ab.MutatorTypeID)
		}
		itemFB := RollFallback{Base: baseBySrc[ab.SourceTypeID], Meta: fb.Meta}
		r.Rows = BuildRolls(src, rolls, ParsePercentiles(ab.Percentiles), itemFB)
		if ab.Score.Valid {
			r.Score, r.HasScore = ab.Score.Float64, true
		}
		out[ab.ItemID] = r
	}
	return out
}

func setKeys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// rollLabels are the short names traders use for the attributes
// mutaplasmids move; the contract search's roll filters use the same.
var rollLabels = map[int64]string{
	6: "Capacitor Need", 9: "Structure HP", 20: "Velocity Bonus", 30: "Powergrid",
	37: "Max Velocity", 50: "CPU", 54: "Optimal Range", 64: "Damage Multiplier",
	67: "Capacitor Capacity", 68: "Shield Boost Amount", 72: "Cargo Capacity Bonus",
	73: "Cycle Time", 77: "Mining Yield", 84: "Armor Repair Amount", 90: "Energy Transfer Amount",
	97: "Energy Neutralized", 99: "Smartbomb Range", 114: "EM Damage", 116: "Explosive Damage",
	117: "Kinetic Damage", 118: "Thermal Damage", 158: "Falloff", 160: "Tracking Speed",
	204: "Rate of Fire Bonus", 213: "Missile Damage Bonus", 263: "Shield Capacity",
	265: "Armor HP", 349: "Falloff Bonus", 351: "Optimal Range Bonus", 459: "Drone Control Range",
	554: "Signature Radius Bonus", 767: "Tracking Speed Bonus", 796: "Mass Addition",
	847: "Explosion Velocity Bonus", 848: "Explosion Radius Bonus",
	974: "Hull EM Resistance", 975: "Hull Explosive Resistance", 976: "Hull Kinetic Resistance",
	977: "Hull Thermal Resistance", 983: "Signature Radius Penalty", 1159: "Armor HP Bonus",
	1255: "Drone Damage Bonus", 1795: "Reload Time", 2044: "Falloff Effectiveness",
	2267: "Energy Warfare Resistance", 2306: "Siege Missile Damage", 2307: "Siege Turret Damage",
	2335: "Fighter Shield Capacity", 2336: "Fighter Velocity", 2337: "Fighter Rate of Fire",
	2338: "Fighter Shield Recharge", 2346: "Siege Duration Reduction", 2347: "Siege Repair Amount",
	3153: "Mining Waste Volume", 3154: "Mining Waste Probability",
	5967: "Mining Critical Chance", 5969: "Mining Critical Yield",
}

// ShortRollLabel is an attribute's short roll name, "" when it has none.
func ShortRollLabel(attributeID int64) string { return rollLabels[attributeID] }

// RollLabel is an attribute's short roll name, else fallback (the
// sheet's label) with a dogma name's camel case split into words.
func RollLabel(attributeID int64, fallback string) string {
	if name := rollLabels[attributeID]; name != "" {
		return name
	}
	if fallback == "" {
		return fmt.Sprintf("Attribute #%d", attributeID)
	}
	if strings.ContainsRune(fallback, ' ') {
		return fallback
	}
	var b strings.Builder
	for i, r := range fallback {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return strings.ToUpper(b.String()[:1]) + b.String()[1:]
}
