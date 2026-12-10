package app

import (
	"fmt"
	"html/template"
	"strings"
	"sync/atomic"

	json "github.com/goccy/go-json"
)

// ---------------------------------------------------------------------------
// SVG chart builders for the Admin section. Every chart rides the
// site's shared .pchart frame (style.css + app.js) so fills/strokes
// follow the account's theme tokens, axis labels auto-scale cleanly
// with stroke knockout, and hover/scrub tooltips + synced crosshairs
// match the rest of EveSynapse. No chart ever carries a hex color.
// ---------------------------------------------------------------------------

func svgF(v float64) string { return fmt.Sprintf("%.1f", v) }

type adminChartSeries struct {
	Label       string
	LineClass   string // e.g. "an-line-a" (area fill uses LineClass + "-fill")
	SwatchClass string // e.g. "an-sw-a"
	Values      []float64
	Format      func(float64) string
	Fill        bool // draw soft area fill under the line
}

type adminBarSeries struct {
	Label       string
	BarClass    string // e.g. "an-s2"
	SwatchClass string // e.g. "an-sw-a"
	Values      []int64
}

type adminSegPart struct {
	Label       string
	Value       string
	Share       string
	Detail      string
	SwatchClass string
	X           float64
	Pct         float64
}

// buildSegParts converts raw byte/count parts into proportional SVG
// segments with matching color swatch keys for both the bar and table.
func buildSegParts(total int64, raw []struct {
	label, detail, swatch string
	n                     int64
}) []adminSegPart {
	if total <= 0 {
		return nil
	}
	var out []adminSegPart
	var x float64
	for _, r := range raw {
		n := max(int64(0), r.n)
		pct := float64(n) * 100 / float64(total)
		if x+pct > 100 {
			pct = max(0, 100-x)
		}
		out = append(out, adminSegPart{
			Label:       r.label,
			Value:       humanBytes(n),
			Share:       pctText(n, total),
			Detail:      r.detail,
			SwatchClass: r.swatch,
			X:           x,
			Pct:         pct,
		})
		x += pct
	}
	return out
}

func formatTipRows(rows [][3]string) string {
	b, err := json.Marshal(rows)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// multiAreaChartSVG renders one or more overlaid line/area series in
// the site's native .pchart frame with horizontal gridlines, scaled
// left Y-axis ticks, non-overlapping reference line label, bottom
// X-axis labels, and interactive hover/scrub tooltips with synced
// crosshairs (via data-bucket).
func multiAreaChartSVG(
	series []adminChartSeries,
	maxVal float64,
	width, height float64,
	ref *float64,
	refLabel string,
	yFmt func(float64) string,
	buckets []string, // sync key per point (e.g. RFC3339 or minute index)
	dates []string, // tooltip heading per point
	xTicks [3]string, // left, center, right bottom axis labels
	legendNote string,
) template.HTML {
	if len(series) == 0 || maxVal <= 0 {
		return ""
	}
	n := len(series[0].Values)
	if n == 0 {
		return ""
	}
	const topPad, bottomPad = 14.0, 20.0
	plotH := height - topPad - bottomPad
	xAt := func(i int) float64 {
		if n == 1 {
			return width / 2
		}
		return float64(i) * width / float64(n-1)
	}
	yAt := func(v float64) float64 {
		if v < 0 {
			v = 0
		}
		if v > maxVal {
			v = maxVal
		}
		return topPad + plotH*(1-v/maxVal)
	}

	var sb strings.Builder
	sb.WriteString(`<div class="pchart an-chart" data-chart-scrub="true">`)
	hasLegend := legendNote != ""
	for _, s := range series {
		if s.Label != "" {
			hasLegend = true
			break
		}
	}
	if hasLegend {
		sb.WriteString(`<div class="chart-legend">`)
		for _, s := range series {
			if s.Label == "" {
				continue
			}
			fmt.Fprintf(&sb, `<span class="legend-item"><span class="legend-swatch %s" aria-hidden="true"></span>%s</span>`,
				s.SwatchClass, template.HTMLEscapeString(s.Label))
		}
		if legendNote != "" {
			fmt.Fprintf(&sb, `<span class="legend-note">%s</span>`, template.HTMLEscapeString(legendNote))
		}
		sb.WriteString(`</div>`)
	}

	fmt.Fprintf(&sb, `<svg viewBox="0 0 %s %s" width="100%%" role="img">`, svgF(width), svgF(height))

	// Horizontal gridlines and left Y-axis labels.
	for _, frac := range []float64{0, 0.5, 1} {
		gy := topPad + plotH*(1-frac)
		fmt.Fprintf(&sb, `<line x1="0" y1="%s" x2="%s" y2="%s" class="an-grid"/>`, svgF(gy), svgF(width), svgF(gy))
		if yFmt != nil && frac > 0 {
			ly := gy - 3
			if ly < 11 {
				ly = gy + 11
			}
			fmt.Fprintf(&sb, `<text x="4" y="%s" class="chart-axis-label">%s</text>`,
				svgF(ly), template.HTMLEscapeString(yFmt(maxVal*frac)))
		}
	}

	// Area fills first (back to front), then crisp strokes on top so
	// an overlaid app series stays sharp above the host series.
	for _, s := range series {
		if len(s.Values) != n || !s.Fill {
			continue
		}
		var line strings.Builder
		for i, v := range s.Values {
			verb := "L"
			if i == 0 {
				verb = "M"
			}
			fmt.Fprintf(&line, "%s%s,%s ", verb, svgF(xAt(i)), svgF(yAt(v)))
		}
		fmt.Fprintf(&sb, `<path d="%sL%s,%s L%s,%s Z" class="%s-fill"/>`,
			line.String(), svgF(xAt(n-1)), svgF(topPad+plotH), svgF(xAt(0)), svgF(topPad+plotH), s.LineClass)
	}
	for _, s := range series {
		if len(s.Values) != n {
			continue
		}
		var line strings.Builder
		for i, v := range s.Values {
			verb := "L"
			if i == 0 {
				verb = "M"
			}
			fmt.Fprintf(&line, "%s%s,%s ", verb, svgF(xAt(i)), svgF(yAt(v)))
		}
		fmt.Fprintf(&sb, `<path d="%s" fill="none" class="%s"/>`, line.String(), s.LineClass)
	}

	// Optional dashed reference line with non-overlapping right label.
	if ref != nil && *ref > 0 && *ref <= maxVal {
		ry := yAt(*ref)
		fmt.Fprintf(&sb, `<line x1="0" y1="%s" x2="%s" y2="%s" class="an-ref"/>`, svgF(ry), svgF(width), svgF(ry))
		if refLabel != "" {
			ly := ry - 4
			if ly < topPad+10 {
				ly = ry + 12
			}
			fmt.Fprintf(&sb, `<text x="%s" y="%s" class="chart-axis-label an-ref-t" text-anchor="end">%s</text>`,
				svgF(width-4), svgF(ly), template.HTMLEscapeString(refLabel))
		}
	}

	// Bottom X-axis time ticks.
	baseY := height - 3
	if xTicks[0] != "" {
		fmt.Fprintf(&sb, `<text x="4" y="%s" class="chart-axis-label chart-date-tick" text-anchor="start">%s</text>`,
			svgF(baseY), template.HTMLEscapeString(xTicks[0]))
	}
	if xTicks[1] != "" {
		fmt.Fprintf(&sb, `<text x="%s" y="%s" class="chart-axis-label chart-date-tick" text-anchor="middle">%s</text>`,
			svgF(width/2), svgF(baseY), template.HTMLEscapeString(xTicks[1]))
	}
	if xTicks[2] != "" {
		fmt.Fprintf(&sb, `<text x="%s" y="%s" class="chart-axis-label chart-date-tick" text-anchor="end">%s</text>`,
			svgF(width-4), svgF(baseY), template.HTMLEscapeString(xTicks[2]))
	}

	// Interactive hover/scrub columns (capped at ~120 hit columns so
	// dense 24h charts stay compact in HTML while scrubbing smoothly).
	step := 1
	if n > 120 {
		step = (n + 119) / 120
	}
	slotW := width / float64(max(1, (n+step-1)/step))
	for i := 0; i < n; i += step {
		cx := xAt(i)
		hx := cx - slotW/2
		hw := slotW
		if hx < 0 {
			hw += hx
			hx = 0
		}
		if hx+hw > width {
			hw = width - hx
		}
		dateLbl := ""
		if i < len(dates) {
			dateLbl = dates[i]
		}
		bkt := ""
		if i < len(buckets) {
			bkt = buckets[i]
		}
		rows := make([][3]string, 0, len(series))
		for _, s := range series {
			if i >= len(s.Values) {
				continue
			}
			val := fmt.Sprintf("%.2f", s.Values[i])
			if s.Format != nil {
				val = s.Format(s.Values[i])
			}
			rows = append(rows, [3]string{s.Label, val, s.SwatchClass})
		}
		fmt.Fprintf(&sb, `<rect class="cdot pf-hit" x="%s" y="%s" width="%s" height="%s" tabindex="0" data-date="%s" data-tip-rows="%s"`,
			svgF(hx), svgF(topPad), svgF(hw), svgF(plotH),
			template.HTMLEscapeString(dateLbl), template.HTMLEscapeString(formatTipRows(rows)))
		if bkt != "" {
			fmt.Fprintf(&sb, ` data-bucket="%s"`, template.HTMLEscapeString(bkt))
		}
		sb.WriteString(`/>`)
	}

	sb.WriteString(`</svg><div class="ctip" hidden></div></div>`)
	return template.HTML(sb.String())
}

// areaChartSVG keeps the single-series helper working for existing
// callers, routed through multiAreaChartSVG so every area chart uses
// the same .pchart styling and theme fills.
func areaChartSVG(values []float64, maxVal float64, lineClass string, width, height float64, ref *float64, refLabel, topRight, bottomRight string) template.HTML {
	swatch := "an-sw-a"
	if lineClass == "an-line-b" {
		swatch = "an-sw-b"
	} else if lineClass == "an-line-c" {
		swatch = "an-sw-c"
	}
	yFmt := func(v float64) string {
		if topRight != "" && maxVal > 0 && v >= maxVal*0.99 {
			return topRight
		}
		return fmt.Sprintf("%.1f", v)
	}
	return multiAreaChartSVG(
		[]adminChartSeries{{
			Label:       bottomRight,
			LineClass:   lineClass,
			SwatchClass: swatch,
			Values:      values,
			Fill:        true,
		}},
		maxVal, width, height, ref, refLabel, yFmt, nil, nil, [3]string{"", "", bottomRight}, "",
	)
}

// stackedBarsChartSVG renders stacked vertical bars inside the native
// .pchart frame with legend, horizontal gridlines, left Y-axis ticks,
// bottom X-axis ticks, and interactive hover tooltips.
func stackedBarsChartSVG(
	series []adminBarSeries,
	width, height float64,
	dates []string,
	xTicks [3]string,
	legendNote string,
	valFmt func(int64) string,
) template.HTML {
	if len(series) == 0 || len(series[0].Values) == 0 {
		return ""
	}
	buckets := len(series[0].Values)
	var maxTotal int64
	totals := make([]int64, buckets)
	for _, s := range series {
		for b, n := range s.Values {
			if b < buckets {
				totals[b] += n
			}
		}
	}
	for _, t := range totals {
		if t > maxTotal {
			maxTotal = t
		}
	}
	if maxTotal == 0 {
		return ""
	}
	const topPad, bottomPad = 14.0, 20.0
	plotH := height - topPad - bottomPad
	slot := width / float64(buckets)
	barW := slot * 0.80

	var sb strings.Builder
	sb.WriteString(`<div class="pchart an-chart" data-chart-scrub="true">`)
	hasLegend := legendNote != ""
	for _, s := range series {
		if s.Label != "" {
			hasLegend = true
			break
		}
	}
	if hasLegend {
		sb.WriteString(`<div class="chart-legend">`)
		for _, s := range series {
			if s.Label == "" {
				continue
			}
			fmt.Fprintf(&sb, `<span class="legend-item"><span class="legend-swatch %s" aria-hidden="true"></span>%s</span>`,
				s.SwatchClass, template.HTMLEscapeString(s.Label))
		}
		if legendNote != "" {
			fmt.Fprintf(&sb, `<span class="legend-note">%s</span>`, template.HTMLEscapeString(legendNote))
		}
		sb.WriteString(`</div>`)
	}

	fmt.Fprintf(&sb, `<svg viewBox="0 0 %s %s" width="100%%" role="img">`, svgF(width), svgF(height))
	for _, frac := range []float64{0, 0.5, 1} {
		gy := topPad + plotH*(1-frac)
		fmt.Fprintf(&sb, `<line x1="0" y1="%s" x2="%s" y2="%s" class="an-grid"/>`, svgF(gy), svgF(width), svgF(gy))
		if frac > 0 {
			lbl := fmt.Sprintf("%d", int64(float64(maxTotal)*frac+0.5))
			if valFmt != nil {
				lbl = valFmt(int64(float64(maxTotal)*frac + 0.5))
			}
			ly := gy - 3
			if ly < 11 {
				ly = gy + 11
			}
			fmt.Fprintf(&sb, `<text x="4" y="%s" class="chart-axis-label">%s</text>`, svgF(ly), template.HTMLEscapeString(lbl))
		}
	}

	for b := 0; b < buckets; b++ {
		x := float64(b)*slot + (slot-barW)/2
		y := topPad + plotH
		for _, s := range series {
			if b >= len(s.Values) || s.Values[b] == 0 {
				continue
			}
			h := float64(s.Values[b]) / float64(maxTotal) * plotH
			y -= h
			fmt.Fprintf(&sb, `<rect x="%s" y="%s" width="%s" height="%s" class="%s"/>`,
				svgF(x), svgF(y), svgF(barW), svgF(h), s.BarClass)
		}
	}

	// Bottom X-axis labels.
	baseY := height - 3
	if xTicks[0] != "" {
		fmt.Fprintf(&sb, `<text x="4" y="%s" class="chart-axis-label chart-date-tick" text-anchor="start">%s</text>`,
			svgF(baseY), template.HTMLEscapeString(xTicks[0]))
	}
	if xTicks[1] != "" {
		fmt.Fprintf(&sb, `<text x="%s" y="%s" class="chart-axis-label chart-date-tick" text-anchor="middle">%s</text>`,
			svgF(width/2), svgF(baseY), template.HTMLEscapeString(xTicks[1]))
	}
	if xTicks[2] != "" {
		fmt.Fprintf(&sb, `<text x="%s" y="%s" class="chart-axis-label chart-date-tick" text-anchor="end">%s</text>`,
			svgF(width-4), svgF(baseY), template.HTMLEscapeString(xTicks[2]))
	}

	// Interactive hover columns per bucket.
	for b := 0; b < buckets; b++ {
		dateLbl := ""
		if b < len(dates) {
			dateLbl = dates[b]
		}
		rows := make([][3]string, 0, len(series))
		for _, s := range series {
			var n int64
			if b < len(s.Values) {
				n = s.Values[b]
			}
			val := fmt.Sprintf("%d", n)
			if valFmt != nil {
				val = valFmt(n)
			}
			rows = append(rows, [3]string{s.Label, val, s.SwatchClass})
		}
		fmt.Fprintf(&sb, `<rect class="cdot pf-hit" x="%s" y="%s" width="%s" height="%s" tabindex="0" data-date="%s" data-tip-rows="%s"/>`,
			svgF(float64(b)*slot), svgF(topPad), svgF(slot), svgF(plotH),
			template.HTMLEscapeString(dateLbl), template.HTMLEscapeString(formatTipRows(rows)))
	}

	sb.WriteString(`</svg><div class="ctip" hidden></div></div>`)
	return template.HTML(sb.String())
}

// stackedBarsSVG keeps existing callers working cleanly.

// barGradientSeq keeps each meter's gradient id unique within
// the page (an SVG url(#id) reference resolves document-wide).
var barGradientSeq atomic.Int64

// barSVG renders one horizontal meter: a track rect and a
// gradient-filled rect whose width is pure geometry, so the
// markup needs no inline style. The gradient runs danger to
// accent via CSS stop classes, exactly the fill the meter has
// always had.
func barSVG(pct float64) template.HTML {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	id := fmt.Sprintf("anbg%d", barGradientSeq.Add(1))
	return template.HTML(fmt.Sprintf(
		`<svg viewBox="0 0 100 10" preserveAspectRatio="none" class="an-bar-svg" role="img"><defs><linearGradient id="%s" x1="0" y1="0" x2="1" y2="0"><stop offset="0" class="an-grad-a"/><stop offset="1" class="an-grad-b"/></linearGradient></defs><rect x="0" y="0" width="100" height="10" class="an-bar-bg"/><rect x="0" y="0" width="%s" height="10" fill="url(#%s)"/></svg>`,
		id, svgF(pct), id))
}

// phaseBarSVG renders the worker-cycle phase split as one SVG
// bar of proportional segments; the widths are geometry and the
// segment classes carry the fills (the same classes tint the
// legend swatches).
func phaseBarSVG(segs []analyticsPhaseSeg) template.HTML {
	if len(segs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(`<svg viewBox="0 0 1000 22" preserveAspectRatio="none" class="an-phase-svg" role="img">`)
	x := 0.0
	for _, s := range segs {
		w := s.Pct * 10
		if w <= 0 {
			continue
		}
		fmt.Fprintf(&sb, `<rect x="%s" y="0" width="%s" height="22" class="%s"/>`, svgF(x), svgF(w), s.Class)
		x += w
	}
	sb.WriteString(`</svg>`)
	return template.HTML(sb.String())
}

// barsSVG renders simple vertical bars (growth) inside the native
// .pchart frame.
func barsSVG(values []int64, class string, width, height float64, dates []string, xTicks [3]string) template.HTML {
	if len(values) == 0 {
		return ""
	}
	return stackedBarsChartSVG([]adminBarSeries{{
		Label:       "New accounts",
		BarClass:    class,
		SwatchClass: "an-sw-a",
		Values:      values,
	}}, width, height, dates, xTicks, "per day", nil)
}
