package reprowatcher

// catalog.go owns the market-group tree: it loads the groups and the
// per-group counts of reprocessable types, prunes and renders the
// picker's tree, resolves a checked set to its subtree closure, and
// classifies a type by the family its group descends from (the ore
// families refine at the player's ore rate, compressed gas at the
// fixed decompression rate, everything else at the scrapmetal rate).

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
// inside Compressed Gas.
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

// groupNode is one picker-tree row: a group with its subtree count and
// children. Pruned to subtrees that hold reprocessable types.
type groupNode struct {
	ID       int64
	Name     string
	Types    int64
	Checked  bool
	Open     bool
	Children []groupNode
}

// tree builds the picker's forest. checked marks the saved selection;
// a branch opens where it holds a checked group, plus the two top
// levels so the tree is never a wall of closed rows.
func (c *catalog) tree(checked []int64) []groupNode {
	set := make(map[int64]bool, len(checked))
	for _, id := range checked {
		set[id] = true
	}
	var build func(id int64, depth int) (groupNode, bool)
	build = func(id int64, depth int) (groupNode, bool) {
		g := c.groups[id]
		if g == nil || g.subtree <= 0 {
			return groupNode{}, false
		}
		node := groupNode{ID: id, Name: g.name, Types: g.subtree, Checked: set[id], Open: depth < 1}
		for _, child := range g.children {
			if cn, ok := build(child, depth+1); ok {
				node.Children = append(node.Children, cn)
				node.Open = node.Open || cn.Open || cn.Checked
			}
		}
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
