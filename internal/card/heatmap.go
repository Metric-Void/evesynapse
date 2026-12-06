package card

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// HeatTile is one item on a Sector HMAP card. X, Y, W and H are
// fractions (0 to 1) of its sector's tile area. Step is the color step,
// -6 to 6 (0 flat); HasValue false paints it as no figure.
type HeatTile struct {
	Name, Value string
	Step        int
	HasValue    bool
	Shock       bool
	X, Y, W, H  float64
}

// HeatSector is one sector box on a Sector HMAP card, placed in
// fractions of the map area, with its label and its move.
type HeatSector struct {
	Label, Change string
	Dir           int // 1 up, -1 down, 0 flat
	X, Y, W, H    float64
	Tiles         []HeatTile
}

// Heatmap is the Sector HMAP's share card: the theme's header (mark,
// wordmark, rule), the map under it, and a caption beside the
// evesynapse.app footer naming the region, the coloring and the time.
type Heatmap struct {
	Theme   string
	Caption string
	Sectors []HeatSector
}

// The heat colors: a rise steps toward heatUp, a fall toward heatDown,
// from the palette's panel color.
var (
	heatUp   = color.NRGBA{0x3c, 0xb3, 0x71, 0xff}
	heatDown = color.NRGBA{0xd2, 0x4d, 0x43, 0xff}
	heatGold = color.NRGBA{0xe8, 0xb0, 0x4a, 0xff}
)

// The map's box on the card, under the header rule and over the footer.
const (
	heatTop    = ruleY + 18
	heatBottom = footBase - 30
	heatHead   = 20.0 // a sector's label band
)

// The map area's size on the card and its sectors' label band, in
// pixels: the box a caller lays its sectors out in.
const (
	HeatAreaW = float64(W) - 2*margin
	HeatAreaH = heatBottom - heatTop
	HeatHead  = heatHead
)

// HeatmapPNG draws a Sector HMAP card on a pooled canvas and encodes it.
func HeatmapPNG(h Heatmap) ([]byte, error) {
	img := canvasPool.Get().(*image.RGBA)
	defer canvasPool.Put(img)
	renderHeatmap(img, h)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: pngBuffers}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderHeatmap(img *image.RGBA, h Heatmap) {
	pal := PaletteFor(h.Theme)
	copy(img.Pix, baseFor(h.Theme, pal).Pix)
	tag := newText(display, tagCap, 4.5)
	tag.draw(img, W-margin-tag.width("SECTOR HMAP"), headMidY+tagCap/2, "SECTOR HMAP", pal.Hi)

	x0, x1 := margin, float64(W)-margin
	mw, mh := x1-x0, heatBottom-heatTop
	head := newText(display, 12, 2)
	name := newText(body, 13, 0)
	fig := newText(display, 15, 0)
	for _, s := range h.Sectors {
		sx0, sy0 := x0+s.X*mw, heatTop+s.Y*mh
		sx1, sy1 := sx0+s.W*mw, sy0+s.H*mh
		fill(img, rect(sx0+1, sy0+1, sx1-1, sy1-1), solid(alpha(pal.Panel, .92)))
		if sx1-sx0 > 60 {
			head.draw(img, sx0+6, sy0+15, head.fit(strings.ToUpper(s.Label), sx1-sx0-70), pal.Hi)
			if s.Change != "" {
				col := pal.Muted
				switch s.Dir {
				case 1:
					col = heatUp
				case -1:
					col = heatDown
				}
				head.draw(img, sx1-6-head.width(s.Change), sy0+15, s.Change, col)
			}
		}
		ty0 := sy0 + heatHead
		tw, th := sx1-sx0-2, sy1-ty0-1
		for _, t := range s.Tiles {
			bx0, by0 := sx0+1+t.X*tw, ty0+t.Y*th
			bx1, by1 := bx0+t.W*tw, by0+t.H*th
			fill(img, rect(bx0+1, by0+1, bx1-1, by1-1), solid(heatColor(pal, t)))
			if t.Shock {
				fill(img, rect(bx0+1, by0+1, bx1-1, by0+3), solid(heatGold))
				fill(img, rect(bx0+1, by1-3, bx1-1, by1-1), solid(heatGold))
				fill(img, rect(bx0+1, by0+1, bx0+3, by1-1), solid(heatGold))
				fill(img, rect(bx1-3, by0+1, bx1-1, by1-1), solid(heatGold))
			}
			w, hh := bx1-bx0, by1-by0
			cx, cy := (bx0+bx1)/2, (by0+by1)/2
			switch {
			case w >= 80 && hh >= 40 && fig.width(t.Value)+10 <= w:
				n := name.fit(t.Name, w-10)
				name.draw(img, cx-name.width(n)/2, cy-2, n, pal.TextBright)
				if t.Value != "" {
					fig.draw(img, cx-fig.width(t.Value)/2, cy+17, t.Value, pal.TextBright)
				}
			case hh >= 22 && t.Value != "" && fig.width(t.Value)+10 <= w:
				fig.draw(img, cx-fig.width(t.Value)/2, cy+6, t.Value, pal.TextBright)
			}
		}
	}

	foot := newText(body, footCap, 0)
	foot.draw(img, margin, footBase, "evesynapse.app", pal.Muted2)
	if h.Caption != "" {
		capT := newText(body, footCap, 0)
		c := capT.fit(h.Caption, float64(W)-2*margin-foot.width("evesynapse.app")-40)
		capT.draw(img, float64(W)-margin-capT.width(c), footBase, c, pal.Muted)
	}
}

// heatColor is a tile's fill: its step's share of the way from the
// panel to the rise or fall color.
func heatColor(pal Palette, t HeatTile) color.NRGBA {
	if !t.HasValue || t.Step == 0 {
		return mix(pal.Panel, pal.Muted2, .12)
	}
	share := []float64{0, .22, .33, .45, .58, .7, .84}
	step := t.Step
	if step < 0 {
		step = -step
	}
	if step > 6 {
		step = 6
	}
	if t.Step > 0 {
		return mix(pal.Panel, heatUp, share[step])
	}
	return mix(pal.Panel, heatDown, share[step])
}
