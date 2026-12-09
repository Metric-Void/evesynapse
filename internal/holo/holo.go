// Package holo serves the fitting hologram: every ship hull's mesh and line
// still, baked offline from the EVE client's own files and embedded here,
// brotli-compressed. It picks what a fit shows on the server, a modular
// (T3) ship's configuration included, so the page needs no script to show
// the still and the renderer gets everything it draws from one attribute.
//
// The bake (data/) holds index.json (Index), m/<hash> meshes and
// s/<hash> stills; a file's name is the first 8 bytes of the SHA-256 of
// its content. The baker keeps its own copy of Index, Sub, Hull and the
// rest pose: a change to them is a change to both, and a rebake.
//
// A still is an SVG whose lines are one group, id "h", stroked in
// currentColor, drawn from the rest pose with an orthographic projection.
//
// A mesh is ESH2, positions only (fitholo.js rebuilds the normals and the
// crease lines with a 40 degree crease angle):
//
//	"ESH2"
//	uvarint vertices, uvarint triangles
//	float32 x3 centre, float32 half-size, u8 position bits
//	uvarint code length, codes; uvarint extra length, extra
//	positions: per axis, zigzag residuals as uint16, low bytes then high
//
// A code byte is e<<4|v. e < 15 takes edge e of a 16-entry FIFO of open
// edges (0 the newest) and v says where the third vertex is from; e = 15
// is a triangle sharing no edge, followed by three bytes v. For v: 0 is
// the next new vertex, 1 to 14 slots 0 to 13 of a 32-slot FIFO of recent
// vertices, 15 reads a uvarint u from extra: u < 18 is slot 14+u, else
// the vertex is next-1-(u-18). A vertex reached across an edge (p, q)
// with opposite vertex o is predicted as p+q-o, any other from the
// previous vertex; the residual is stored. A triangle (a, b, c) reached
// across edge (a, b) pushes (c, b, a) and (a, c, b) to the edge FIFO; one
// sharing no edge pushes (b, a, c), (c, b, a) and (a, c, b). New and
// explicitly numbered vertices enter the vertex FIFO, slot hits do not.
// A position is centre + q / (2^(bits-1) - 1) * half-size.
package holo

import (
	"bytes"
	"embed"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	json "github.com/goccy/go-json"

	"evesynapse/internal/logging"
)

//go:embed data
var data embed.FS

// Index is data/index.json, written by the baker.
type Index struct {
	Build      int               `json:"build"`
	Cap        int               `json:"cap"`
	Ships      map[string]string `json:"ships"`      // ship type ID -> hull
	Subsystems map[string]Sub    `json:"subsystems"` // subsystem type ID -> part
	Hulls      map[string]*Hull  `json:"hulls"`
}

// Sub is a T3 subsystem: a part of a modular ship.
type Sub struct {
	Ship string `json:"ship"` // the modular ship's base hull
	Slot int    `json:"slot"` // 1 core, 2 defensive, 3 offensive, 4 propulsion
	Hull string `json:"hull"`
}

// Hull is one baked hull or part.
type Hull struct {
	Mesh  string      `json:"m"`            // mesh file: ESH2, brotli
	Still string      `json:"s"`            // still file: SVG, brotli
	Box   [6]float64  `json:"b"`            // bounds in metres: min xyz, max xyz
	View  [4]int      `json:"v"`            // still viewBox, in still units
	Units float64     `json:"u"`            // still units per metre
	Tris  int         `json:"t"`            // triangles
	Next  *[3]float64 `json:"n,omitempty"`  // where the next part attaches, metres
	Next2 *[2]float64 `json:"n2,omitempty"` // the same, projected, in still units
}

var loadIndex = sync.OnceValue(func() *Index {
	idx := &Index{}
	b, err := data.ReadFile("data/index.json")
	if err == nil {
		err = json.Unmarshal(b, idx)
	}
	if err != nil {
		logging.Errorf("holo: index unreadable, fits show the ship render: %v", err)
		return &Index{}
	}
	return idx
})

// Part is one drawn piece of a ship: the whole hull, or one subsystem.
type Part struct {
	Mesh   string     // mesh URL
	Still  string     // still symbol URL, for <use>
	Offset [3]float64 // where it sits in the ship, metres
	Shift  [2]float64 // the same in the still, still units
}

// View is what a fit's hologram shows.
type View struct {
	Parts []Part
	Box   [6]float64 // the whole ship, metres
	Units float64    // still units per metre
	// Static drops the 3D canvas, leaving the line still: the viewer
	// turned the hologram off. Set per request, never stored.
	Static bool `json:"-"`
}

// RestYaw and RestPitch are the pose the hologram rests at: the ship
// turned so its nose comes toward the viewer's lower right, seen from
// above. The stills are drawn from it and the renderer starts from it.
const (
	RestYaw   = 0.79
	RestPitch = 0.38
)

// Rotate turns a point into view space at the rest pose: x right, y up, z
// toward the viewer. The projection is orthographic.
func Rotate(p [3]float64) [3]float64 {
	sy, cy := math.Sincos(RestYaw)
	sp, cp := math.Sincos(RestPitch)
	x := cy*p[0] + sy*p[2]
	z := -sy*p[0] + cy*p[2]
	return [3]float64{x, cp*p[1] - sp*z, sp*p[1] + cp*z}
}

// MeshPath and StillPath are where Handler serves the files.
const (
	MeshPath  = "/holo/m/"
	StillPath = "/holo/s/"
)

// For returns the hologram of a ship with the given fitted subsystems,
// or nil when the ship has none (a hull newer than the bake).
func For(shipTypeID int64, subsystems []int64) *View {
	idx := loadIndex()
	name, ok := idx.Ships[strconv.FormatInt(shipTypeID, 10)]
	if !ok {
		return nil
	}
	v := &View{}
	fitted := map[int]string{}
	for _, id := range subsystems {
		if sub, ok := idx.Subsystems[strconv.FormatInt(id, 10)]; ok && sub.Ship == name {
			if _, taken := fitted[sub.Slot]; !taken {
				fitted[sub.Slot] = sub.Hull
			}
		}
	}
	if len(fitted) == 0 {
		h := idx.Hulls[name]
		if h == nil {
			return nil
		}
		v.add(h, [3]float64{}, [2]float64{})
		return v.finish()
	}
	// A modular ship is a chain: core, defensive, offensive, propulsion,
	// each attached where the one before says the next goes. An empty
	// slot is left out, placed as its first variant would be, so the
	// parts that are fitted sit where they will in space.
	var off [3]float64
	var shift [2]float64
	for slot := 1; slot <= 4; slot++ {
		hullName, isFitted := fitted[slot]
		if !isFitted {
			hullName = fmt.Sprintf("%s_s%dv1", name, slot)
		}
		h := idx.Hulls[hullName]
		if h == nil {
			break
		}
		if isFitted {
			v.add(h, off, shift)
		}
		if h.Next != nil && h.Next2 != nil {
			for a := 0; a < 3; a++ {
				off[a] += h.Next[a]
			}
			shift[0] += h.Next2[0]
			shift[1] += h.Next2[1]
		}
	}
	return v.finish()
}

func (v *View) add(h *Hull, off [3]float64, shift [2]float64) {
	v.Parts = append(v.Parts, Part{Mesh: MeshPath + h.Mesh + ".esh", Still: StillPath + h.Still + ".svg#h", Offset: off, Shift: shift})
	box := [6]float64{h.Box[0] + off[0], h.Box[1] + off[1], h.Box[2] + off[2], h.Box[3] + off[0], h.Box[4] + off[1], h.Box[5] + off[2]}
	if len(v.Parts) == 1 {
		v.Box, v.Units = box, h.Units
		return
	}
	for a := 0; a < 3; a++ {
		v.Box[a] = math.Min(v.Box[a], box[a])
		v.Box[a+3] = math.Max(v.Box[a+3], box[a+3])
	}
}

func (v *View) finish() *View {
	if len(v.Parts) == 0 {
		return nil
	}
	return v
}

// ViewBox is the still's viewBox: the ship centred in a square with a
// margin, the frame the renderer's rest pose matches.
func (v *View) ViewBox() string {
	cx, cy, side := v.frame()
	return fmt.Sprintf("%.1f %.1f %.1f %.1f", cx-side/2, cy-side/2, side, side)
}

// frame is the square the ship is drawn in, in still units: centred on
// the projected centre of its box, as wide as its bounding sphere, so it
// stays inside the round frame at any angle the hologram turns to. The
// renderer frames the same way.
func (v *View) frame() (cx, cy, side float64) {
	c := [3]float64{(v.Box[0] + v.Box[3]) / 2, (v.Box[1] + v.Box[4]) / 2, (v.Box[2] + v.Box[5]) / 2}
	r := Rotate(c)
	d := math.Sqrt(math.Pow(v.Box[3]-v.Box[0], 2) + math.Pow(v.Box[4]-v.Box[1], 2) + math.Pow(v.Box[5]-v.Box[2], 2))
	return r[0] * v.Units, -r[1] * v.Units, d * v.Units
}

// Translate is a part's still transform.
func (p Part) Translate() string {
	return fmt.Sprintf("translate(%.1f %.1f)", p.Shift[0], p.Shift[1])
}

// Data is the renderer's input, for a data attribute: each part's mesh and
// offset, the ship's bounds and the rest pose. fitholo.js mirrors the
// shape as its HoloData typedef: change both together.
func (v *View) Data() string {
	type part struct {
		M string     `json:"m"`
		O [3]float64 `json:"o"`
	}
	out := struct {
		P []part     `json:"p"`
		B [6]float64 `json:"b"`
		R [2]float64 `json:"r"`
	}{R: [2]float64{RestYaw, RestPitch}}
	// Millimetres are plenty, and keep sums such as 32.105000000000004
	// out of the page.
	mm := func(x float64) float64 { return math.Round(x*1000) / 1000 }
	for i, x := range v.Box {
		out.B[i] = mm(x)
	}
	for _, p := range v.Parts {
		out.P = append(out.P, part{M: p.Mesh, O: [3]float64{mm(p.Offset[0]), mm(p.Offset[1]), mm(p.Offset[2])}})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

var fileName = regexp.MustCompile(`^/holo/([ms])/([0-9a-f]{16})\.(esh|svg)$`)

// Handler serves the baked files. Names are content hashes, so a file
// never changes under its name and is cached for good. Browsers that take
// brotli (all of them over HTTPS) get the embedded bytes as they are.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := fileName.FindStringSubmatch(r.URL.Path)
		if m == nil || (m[1] == "m") != (m[3] == "esh") {
			http.NotFound(w, r)
			return
		}
		body, err := data.ReadFile("data/" + m[1] + "/" + m[2])
		if err != nil {
			http.NotFound(w, r)
			return
		}
		etag := `"` + m[2] + `"`
		h := w.Header()
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("ETag", etag)
		h.Set("Vary", "Accept-Encoding")
		if m[1] == "m" {
			h.Set("Content-Type", "application/octet-stream")
		} else {
			h.Set("Content-Type", "image/svg+xml")
		}
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if acceptsBrotli(r.Header.Get("Accept-Encoding")) {
			h.Set("Content-Encoding", "br")
			h.Set("Content-Length", strconv.Itoa(len(body)))
			w.Write(body)
			return
		}
		plain, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body)))
		if err != nil {
			http.Error(w, "unreadable hologram file", http.StatusInternalServerError)
			return
		}
		h.Set("Content-Length", strconv.Itoa(len(plain)))
		w.Write(plain)
	})
}

func acceptsBrotli(header string) bool {
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.TrimSpace(name) != "br" {
			continue
		}
		for _, p := range strings.Split(params, ";") {
			if k, val, ok := strings.Cut(strings.TrimSpace(p), "="); ok && strings.TrimSpace(k) == "q" {
				q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
				return err == nil && q > 0
			}
		}
		return true
	}
	return false
}
