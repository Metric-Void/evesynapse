package holo

import (
	"strings"
	"testing"
)

// TestBakeIsWhole pins the embedded bake: a hull or subsystem whose
// mesh or still is missing would leave a blank ring with no error, and
// a T3 with all four subsystems fitted must be drawn from four parts.
func TestBakeIsWhole(t *testing.T) {
	idx := loadIndex()
	if len(idx.Ships) < 300 {
		t.Fatalf("index has %d ships, want the whole bake", len(idx.Ships))
	}
	for name, h := range idx.Hulls {
		for _, f := range []string{"data/m/" + h.Mesh, "data/s/" + h.Still} {
			if _, err := data.Open(f); err != nil {
				t.Errorf("hull %s: %v", name, err)
			}
		}
	}
	for _, sub := range idx.Subsystems {
		if idx.Hulls[sub.Hull] == nil {
			t.Errorf("subsystem part %s is not in the bake", sub.Hull)
		}
	}
	// Loki: core, defensive, offensive and propulsion, one of each.
	v := For(29990, []int64{45632, 45595, 45609, 45620})
	if v == nil || len(v.Parts) != 4 {
		t.Fatalf("Loki with four subsystems: %+v, want four parts", v)
	}
	for _, p := range v.Parts {
		if !strings.HasPrefix(p.Mesh, MeshPath) || !strings.HasPrefix(p.Still, StillPath) {
			t.Errorf("part %+v: want mesh and still URLs", p)
		}
	}
}
