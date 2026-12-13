package reprowatcher

// catalog.go owns the market-group tree: it loads the groups and the
// per-group counts of reprocessable types, prunes and renders the
// picker's tree, resolves a checked set to its subtree closure, and
// classifies a type by the family its group descends from (the ore
// families refine at the player's ore rate, compressed gas at the
// player's gas decompression rate, everything else at the scrapmetal
// rate). Compressed gas decompresses rather than reprocesses, but the
// SDE keeps both in one recipe table and the player values both here.

import (
	"context"
	"slices"
	"strings"

	db "evesynapse/internal/db/sqlc"
)

// The families the quick toggles split, and compressed gas: the SDE's
// market groups, keyed by the stable ids the importer lands.
const (
	groupStandardOres  = int64(54)
	groupIceOres       = int64(1855)
	groupMoonOres      = int64(2395)
	groupCompressedGas = int64(2814)
)

const (
	compressedPrefix = "Compressed "
	legacyPrefix     = "Batch Compressed"
)

// familyDepthCap bounds the parent walk; the SDE's tree is a handful
// of levels deep, and a cycle must not spin the loop.
const familyDepthCap = 32

type groupInfo struct {
	id       int64
	parent   int64
	name     string
	own      int64
	subtree  int64
	children []int64
}

type catalog struct {
	groups map[int64]*groupInfo
	roots  []int64
}

func loadCatalog(ctx context.Context, q *db.Queries) (*catalog, error) {
	rows, err := q.ListReproWatcherMarketGroups(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := q.CountReproWatcherTypesByMarketGroup(ctx)
	if err != nil {
		return nil, err
	}
	c := &catalog{groups: make(map[int64]*groupInfo, len(rows))}
	for _, r := range rows {
		c.groups[r.MarketGroupID] = &groupInfo{id: r.MarketGroupID, parent: r.ParentGroupID, name: r.Name}
	}
	for _, r := range counts {
		if g := c.groups[r.MarketGroupID]; g != nil {
			g.own = r.Types
		}
	}
	for _, g := range c.groups {
		if p, ok := c.groups[g.parent]; ok && g.parent != g.id {
			p.children = append(p.children, g.id)
		} else {
			g.parent = 0
			c.roots = append(c.roots, g.id)
		}
	}
	sortKey := func(ids []int64) {
		slices.SortFunc(ids, func(a, b int64) int {
			if n := strings.Compare(c.groups[a].name, c.groups[b].name); n != 0 {
				return n
			}
			return int(a - b)
		})
	}
	sortKey(c.roots)
	for _, g := range c.groups {
		sortKey(g.children)
	}
	for id := range c.groups {
		c.rollUp(id, make(map[int64]bool))
	}
	return c, nil
}

// rollUp is a group's catalog count plus its descendants'. The seen
// set turns a malformed cycle into a stop rather than a stack burst.
func (c *catalog) rollUp(id int64, seen map[int64]bool) int64 {
	g := c.groups[id]
	if g == nil {
		return 0
	}
	if g.subtree != 0 || seen[id] {
		return g.subtree
	}
	seen[id] = true
	total := g.own
	for _, child := range g.children {
		total += c.rollUp(child, seen)
	}
	g.subtree = total
	return total
}

// closure is the given groups plus every descendant, deduplicated and
// sorted; unknown ids drop out.
func (c *catalog) closure(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	stack := make([]int64, 0, len(ids))
	for _, id := range ids {
		if c.groups[id] != nil && !seen[id] {
			seen[id] = true
			stack = append(stack, id)
		}
	}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, id)
		for _, child := range c.groups[id].children {
			if !seen[child] {
				seen[child] = true
				stack = append(stack, child)
			}
		}
	}
	slices.Sort(out)
	return out
}

// descendantOf reports whether id is group (or descends from it).
func (c *catalog) descendantOf(id, group int64) bool {
	for depth := 0; id != 0 && depth <= familyDepthCap; depth++ {
		if id == group {
			return true
		}
		g := c.groups[id]
		if g == nil {
			return false
		}
		id = g.parent
	}
	return false
}

// family classifies a group: ore inside the three ore families, gas
// inside Compressed Gas (which decompresses rather than reprocesses,
// at its own player-set rate).
func (c *catalog) family(id int64) (ore, gas bool) {
	ore = c.descendantOf(id, groupStandardOres) || c.descendantOf(id, groupIceOres) || c.descendantOf(id, groupMoonOres)
	gas = c.descendantOf(id, groupCompressedGas)
	return ore, gas
}

func (c *catalog) known(id int64) bool { return c.groups[id] != nil }

// toggleWanted reports whether an active quick toggle claims this
// type: inside the family, on the right side of the compressed split.
// Legacy "Batch Compressed …" belongs to neither half; the tree still
// lists it.
func (c *catalog) toggleWanted(s settings, groupID int64, name string) bool {
	for _, t := range toggles {
		if !s.toggleOn(t.Key) || !c.descendantOf(groupID, t.Fam) {
			continue
		}
		if t.Comp {
			if strings.HasPrefix(name, compressedPrefix) && !strings.HasPrefix(name, legacyPrefix) {
				return true
			}
		} else if !strings.Contains(name, "Compressed") {
			return true
		}
	}
	return false
}

// treeType is one leaf candidate for the picker: a published,
// reprocessable type with its group and meta, before the tier trim.
type treeType struct {
	ID, Group, Meta int64
	Name            string
}

// selection is what the picker shows as ticked: explicit market
// groups (a ticked group covers its whole subtree) and individually
// picked types.
type selection struct {
	groups map[int64]bool
	items  map[int64]bool
}

func newSelection(groups, items []int64) selection {
	sel := selection{groups: make(map[int64]bool, len(groups)), items: make(map[int64]bool, len(items))}
	for _, id := range groups {
		sel.groups[id] = true
	}
	for _, id := range items {
		sel.items[id] = true
	}
	return sel
}

// covered reports whether a type's group falls under a ticked group.
func (c *catalog) covered(groupID int64, sel selection) bool {
	for id := groupID; id != 0; {
		if sel.groups[id] {
			return true
		}
		g := c.groups[id]
		if g == nil || g.parent == id {
			return false
		}
		id = g.parent
	}
	return false
}

// leafNode is one type row inside a group.
type leafNode struct {
	ID      int64
	Name    string
	Checked bool
}

// groupNode is one picker-tree row: a group with its (tier-filtered)
// leaf count, how many of them are selected, and its children and
// own items. A branch reads all-selected (checkbox ticked), partly
// selected (indeterminate) or none, so a deep tree stays legible.
type groupNode struct {
	ID       int64
	Name     string
	Types    int64
	Sel      int64
	Checked  bool
	Partial  bool
	Open     bool
	Leaves   []leafNode
	Children []groupNode
}

// tree builds the picker's forest from the whole leaf list. checked
// marks the saved group ticks; pickedItems the saved single picks;
// keepTier trims the tree to the chosen meta tiers, the same filter
// the run compares with. A branch opens where it holds an explicit
// pick (plus the top level), so the tree is never a wall of closed
// rows nor an unasked-for flood.
func (c *catalog) tree(checked, pickedItems []int64, leaves []treeType, keepTier func(meta int64) bool) []groupNode {
	sel := newSelection(checked, pickedItems)
	byGroup := make(map[int64][]treeType, len(leaves))
	for _, t := range leaves {
		if !keepTier(t.Meta) {
			continue
		}
		byGroup[t.Group] = append(byGroup[t.Group], t)
	}
	var build func(id int64, depth int) (groupNode, bool)
	build = func(id int64, depth int) (groupNode, bool) {
		g := c.groups[id]
		if g == nil {
			return groupNode{}, false
		}
		node := groupNode{ID: id, Name: g.name, Open: depth < 1}
		explicit := sel.groups[id]
		for _, t := range byGroup[id] {
			isSel := sel.items[t.ID] || c.covered(id, sel)
			if sel.items[t.ID] {
				explicit = true
			}
			node.Leaves = append(node.Leaves, leafNode{ID: t.ID, Name: t.Name, Checked: isSel})
			node.Types++
			if isSel {
				node.Sel++
			}
		}
		for _, child := range g.children {
			if cn, ok := build(child, depth+1); ok {
				node.Children = append(node.Children, cn)
				node.Types += cn.Types
				node.Sel += cn.Sel
				explicit = explicit || cn.Open
			}
		}
		if node.Types == 0 {
			return groupNode{}, false
		}
		node.Checked = node.Sel == node.Types
		node.Partial = !node.Checked && node.Sel > 0
		node.Open = node.Open || (explicit && node.Types > 0)
		return node, true
	}
	var out []groupNode
	for _, id := range c.roots {
		if node, ok := build(id, 0); ok {
			out = append(out, node)
		}
	}
	return out
}
