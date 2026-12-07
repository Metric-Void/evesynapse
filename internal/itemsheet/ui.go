package itemsheet

import (
	"strconv"

	"evesynapse/internal/eveimg"
)

// The shared item and attribute views: what the item_components.html
// partials (ui-item, ui-attr-row, ui-resists, ui-item-stats) render on
// any page, drawer, tooltip or card.

// ItemRef is one item as a page shows it: icon, name, link, quantity
// and tier, rendered by the ui-item partial.
type ItemRef struct {
	TypeID int64
	Name   string
	Href   string // the item's page; "" renders the name as plain text
	// Size is the icon's size: xs (16px), sm (24px), md (28px, the
	// default: table rows) or lg (56px: inspector heads).
	Size      string
	NoIcon    bool // name only
	Truncate  bool // one line, ellipsis past the cell's width
	UseRender bool // the 3D render (ships, drones) instead of the icon
	UseBP     bool // the blueprint image (/bp) for category 9 types
	Qty       int64
	QtyPrefix bool   // "5 x Name" instead of "Name x5"
	Sub       string // a second line under the name
	// MetaTier is the tier pip's class key (MetaTier(group).Key):
	// t2, t3, storyline, faction, officer, deadspace, abyssal or bpc;
	// "" and t1 show none.
	MetaTier    string
	FallbackSrc string // the picture when the image server has none; /static/img/item.svg when ""
	// Step is the console level the name link moves to (data-l-step:
	// in or out), "" for an ordinary link.
	Step string
}

// SizeClass is the ui-item size modifier, md when Size is not one of
// the known sizes.
func (r ItemRef) SizeClass() string {
	switch r.Size {
	case "xs", "sm", "lg":
		return r.Size
	}
	return "md"
}

// Px is the icon's drawn size in CSS pixels.
func (r ItemRef) Px() int {
	switch r.SizeClass() {
	case "xs":
		return 16
	case "sm":
		return 24
	case "lg":
		return 56
	}
	return 28
}

// Src is the icon's address on the image server, at the smallest size
// the server offers that covers the drawn size on a 2x screen.
func (r ItemRef) Src() string {
	size := 32
	if r.Px() > 16 {
		size = 64
	}
	if r.UseBP {
		return eveimg.TypeBlueprint(r.TypeID, size)
	}
	if r.UseRender {
		return eveimg.TypeRender(r.TypeID, size)
	}
	return eveimg.TypeIcon(r.TypeID, size)
}

// Fallback is the picture shown when the image server has none.
func (r ItemRef) Fallback() string {
	if r.FallbackSrc != "" {
		return r.FallbackSrc
	}
	return "/static/img/item.svg"
}

// QtyText is the quantity as the row shows it, "" for none: "5 x"
// before the name with QtyPrefix, else "x5" after it.
func (r ItemRef) QtyText() string {
	if r.Qty <= 0 {
		return ""
	}
	n := Number(float64(r.Qty))
	if r.QtyPrefix {
		return n + " x"
	}
	return "x" + n
}

// Pip reports whether the tier shows a pip.
func (r ItemRef) Pip() bool { return r.MetaTier != "" && r.MetaTier != "t1" }

// NewItemRef is an item at the default size (md), linked nowhere; the
// templates' itemRef. The builders below return a changed copy, so a
// template can chain them: (itemRef .TypeID .Name).Sized "sm".Link .Href
func NewItemRef(typeID int64, name string) ItemRef { return ItemRef{TypeID: typeID, Name: name} }

// Sized sets the icon size: xs, sm, md or lg.
func (r ItemRef) Sized(size string) ItemRef { r.Size = size; return r }

// Link sets the item's page.
func (r ItemRef) Link(href string) ItemRef { r.Href = href; return r }

// ItemPage links the item to its in-app item page.
func (r ItemRef) ItemPage() ItemRef {
	if r.TypeID > 0 {
		r.Href = "/items/type/" + strconv.FormatInt(r.TypeID, 10) + "/"
	}
	return r
}

// Stepped makes the name link a console level step (data-l-step).
func (r ItemRef) Stepped(step string) ItemRef { r.Step = step; return r }

// Trunc keeps the name on one line with an ellipsis.
func (r ItemRef) Trunc() ItemRef { r.Truncate = true; return r }

// Plain drops the icon.
func (r ItemRef) Plain() ItemRef { r.NoIcon = true; return r }

// Render uses the type's 3D render instead of its icon.
func (r ItemRef) Render() ItemRef { r.UseRender = true; return r }

// Blueprint uses the type's blueprint image (/bp) instead of /icon.
func (r ItemRef) Blueprint() ItemRef { r.UseBP = true; return r }

// Count sets the quantity, shown "x5" after the name.
func (r ItemRef) Count(qty int64) ItemRef { r.Qty = qty; return r }

// CountFirst sets the quantity, shown "5 x" before the name.
func (r ItemRef) CountFirst(qty int64) ItemRef { r.Qty, r.QtyPrefix = qty, true; return r }

// WithSub sets the sub-line under the name.
func (r ItemRef) WithSub(sub string) ItemRef { r.Sub = sub; return r }

// Tier sets the tier pip by its key (MetaTier(group).Key).
func (r ItemRef) Tier(key string) ItemRef { r.MetaTier = key; return r }

// AttrRow is one attribute or figure row: the kind's glyph and colour,
// the label, the value, and for a value changed from its base (an
// abyssal roll, a fitted bonus) the base and the change, good or bad.
// A resist row instead carries its Layer and four cells.
type AttrRow struct {
	Label     string
	Value     string
	Link      string // the value's page, "" for none
	BaseValue string
	Delta     string
	Changed   bool
	Good      bool
	Kind      string
	Layer     string
	Resists   []ResistCell
	// RollPct is where a mutated item's roll landed in its
	// mutaplasmid's band, 0 to 100 with 100 the best end; HasRoll
	// when it is known (Rolled rows).
	RollPct int
	HasRoll bool
}

// ResistRow is one defense layer: its hit points and four resists.
type ResistRow struct {
	Layer string
	HP    string
	Cells []ResistCell
	// Fig is the layer's figure key on the fitting workbench
	// (data-fit-fig, read by fit.js to mark a change); "" for none.
	Fig string
}

// ResistCell is one damage type's resist: Kind is em, th, kin or exp
// (the res-* classes), Pct fills its bar, Text is the figure and
// BaseText the base figure when it changed.
type ResistCell struct {
	Kind     string
	Pct      float64
	Text     string
	BaseText string
}

// SlotTile is one slot count: "High" and "8".
type SlotTile struct {
	Label string
	Value string
}

// ItemStatsView is the compact stats block every inspector shows
// (ui-item-stats): a ship's slots and defense resists, a module's slot
// and top rows, a charge's or drone's top rows.
type ItemStatsView struct {
	Slots   []SlotTile
	Resists []ResistRow
	Slot    string
	Lines   []AttrRow
}

// Kind is the layer's kind for its glyph and colour: shield, armor or
// structure.
func (r ResistRow) Kind() string {
	switch r.Layer {
	case "Shield":
		return KindShield
	case "Armor":
		return KindArmor
	}
	return KindStructure
}

// ResistsView is what the ui-resists partial renders: the layers, in
// the compact layout (tooltips, inspectors) or Full (item sheets,
// fitting).
type ResistsView struct {
	Rows []ResistRow
	Full bool
}

// ResistsView is the block's resists in the compact layout.
func (v ItemStatsView) ResistsView() ResistsView { return ResistsView{Rows: v.Resists} }
