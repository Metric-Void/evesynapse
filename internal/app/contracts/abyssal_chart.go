package contracts

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/esi"
	"evesynapse/internal/markethistory"
)

// The rolled item page's value chart: our estimate over the days it
// was scored (a line, with its likely range as a band) and every ask
// the item was listed at (dots, a sale filled in), on one time axis.
// The estimate history starts with schema 240, so a young item has a
// single estimate point; its asks go back to its first listing. The
// chart is drawn at the house chart size with SVG labels, like the
// balance chart, and carries hover columns for the shared tooltip.

// abyssalChartMinSpan keeps a chart with one day of data from
// squeezing to a point: the axis covers at least this long.
const abyssalChartMinSpan = 14 * 24 * time.Hour

// abyssalChartLogRatio is the spread (highest over lowest figure)
// past which the value axis turns logarithmic: an ask fifty times the
// estimate would otherwise flatten everything else onto the floor.
const abyssalChartLogRatio = 8.0

// abyssalChartDay is one day of our estimate.
type abyssalChartDay struct {
	At               time.Time
	Value            float64
	RangeLo, RangeHi float64 // 0 when the day stored no range
}

// abyssalChartAsk is one listing of the item: when it was first seen,
// its ask, and whether it sold.
type abyssalChartAsk struct {
	At    time.Time
	Price float64
	Sold  bool
}

type abyssalChartDot struct{ X, Y int }

type abyssalChartWhisker struct{ X, Y1, Y2 int }

type abyssalChartHit struct {
	X, W  int
	Date  string
	Label string
	Rows  string // JSON [[label, value, swatch class]] for the shared tooltip
}

type abyssalChart struct {
	Width, Height int
	Label         string
	Line          string // the estimate's polyline, "" under two days
	Band          string // the likely range's polygon, "" without two ranged days
	EstDots       []abyssalChartDot
	Whisker       *abyssalChartWhisker // one estimate day's likely range
	Asks          []abyssalChartDot
	Sales         []abyssalChartDot
	Ticks         []markethistory.AxisTick
	DateTicks     []markethistory.DateTick
	Hits          []abyssalChartHit
	LogScale      bool
	HasEst        bool
	HasRange      bool
	HasAsks       bool
	HasSales      bool
	// Table is the chart's visually hidden twin: date, what, ISK.
	Table [][3]string
}

// buildAbyssalChart draws the estimate days and the asks; ok is false
// when there is nothing to draw.
func buildAbyssalChart(days []abyssalChartDay, asks []abyssalChartAsk, now time.Time) (*abyssalChart, bool) {
	if len(days) == 0 && len(asks) == 0 {
		return nil, false
	}
	c := &abyssalChart{
		Width: markethistory.ChartWidth, Height: markethistory.ChartHeight,
		Label:  "Our estimate and the item's asks over time",
		HasEst: len(days) > 0, HasAsks: len(asks) > 0,
	}
	// The time axis: first figure to today, at least the minimum span.
	end := now.UTC()
	start := end
	lo, hi := math.Inf(1), math.Inf(-1)
	see := func(v float64) {
		if v > 0 {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	for _, d := range days {
		if d.At.Before(start) {
			start = d.At
		}
		see(d.Value)
		see(d.RangeLo)
		see(d.RangeHi)
	}
	for _, a := range asks {
		if a.At.Before(start) {
			start = a.At
		}
		see(a.Price)
	}
	if math.IsInf(lo, 1) {
		return nil, false
	}
	if end.Sub(start) < abyssalChartMinSpan {
		start = end.Add(-abyssalChartMinSpan)
	}
	// Keep the first and last figures off the edges: the value labels
	// sit over the left of the plot, and a dot on the edge loses half
	// of itself to the clip.
	first, last := start, end
	lead := end.Sub(start) / 8
	start, end = start.Add(-lead), end.Add(lead/4)
	c.LogScale = hi/lo > abyssalChartLogRatio
	// The value axis, padded so nothing sits on an edge.
	scale := func(v float64) float64 { return v }
	if c.LogScale {
		scale = math.Log10
	}
	sLo, sHi := scale(lo), scale(hi)
	if sHi-sLo < 1e-9 {
		pad := math.Max(math.Abs(sLo)*0.05, 1e-6)
		sLo, sHi = sLo-pad, sHi+pad
	}
	pad := (sHi - sLo) * 0.08
	sLo, sHi = sLo-pad, sHi+pad
	if !c.LogScale && sLo < 0 {
		sLo = 0
	}
	const inset = 6
	top := markethistory.ChartPadTop
	plotH := markethistory.ChartHeight - markethistory.ChartPadTop - markethistory.ChartPadBottom
	bottom := top + plotH
	span := end.Sub(start).Seconds()
	x := func(t time.Time) int {
		frac := t.Sub(start).Seconds() / span
		return inset + int(math.Round(frac*float64(c.Width-1-2*inset)))
	}
	y := func(v float64) int {
		frac := (scale(v) - sLo) / (sHi - sLo)
		return bottom - int(math.Round(frac*float64(plotH)))
	}
	unscale := func(s float64) float64 {
		if c.LogScale {
			return math.Pow(10, s)
		}
		return s
	}
	tick := func(s float64, class string) markethistory.AxisTick {
		v := unscale(s)
		yy := bottom - int(math.Round((s-sLo)/(sHi-sLo)*float64(plotH)))
		return markethistory.AxisTick{Label: markethistory.FormatCompactAxisNumber(v) + " ISK", Y: yy, LabelY: yy + 3, Class: class}
	}
	c.Ticks = []markethistory.AxisTick{tick(sHi-pad, ""), tick((sLo+sHi)/2, "tick-mid"), tick(sLo+pad, "")}

	// The estimate: a line through the days, the range as a band.
	var line, upper, lower []string
	for _, d := range days {
		px, py := x(d.At), y(d.Value)
		line = append(line, fmt.Sprintf("%d,%d", px, py))
		if d.RangeLo > 0 && d.RangeHi > 0 {
			upper = append(upper, fmt.Sprintf("%d,%d", px, y(d.RangeHi)))
			lower = append([]string{fmt.Sprintf("%d,%d", px, y(d.RangeLo))}, lower...)
		}
	}
	if len(line) > 1 {
		c.Line = strings.Join(line, " ")
	} else if len(days) == 1 {
		d := days[0]
		c.EstDots = []abyssalChartDot{{X: x(d.At), Y: y(d.Value)}}
		// One day's likely range is a whisker through its dot.
		if d.RangeLo > 0 && d.RangeHi > 0 {
			c.Whisker = &abyssalChartWhisker{X: x(d.At), Y1: y(d.RangeHi), Y2: y(d.RangeLo)}
			c.HasRange = true
		}
	}
	if len(upper) > 1 {
		c.Band = strings.Join(append(upper, lower...), " ")
		c.HasRange = true
	}
	for _, a := range asks {
		if a.Price <= 0 {
			continue
		}
		dot := abyssalChartDot{X: x(a.At), Y: y(a.Price)}
		if a.Sold {
			c.Sales = append(c.Sales, dot)
			c.HasSales = true
		} else {
			c.Asks = append(c.Asks, dot)
		}
	}

	// Hover columns: one per day that has a figure, reaching halfway
	// to its neighbours, each reading out everything on that day.
	type dayRows struct {
		at   time.Time
		rows [][3]string
	}
	byDay := map[string]*dayRows{}
	add := func(t time.Time, row [3]string) {
		k := t.UTC().Format(markethistory.DateLayout)
		if byDay[k] == nil {
			byDay[k] = &dayRows{at: t}
		}
		byDay[k].rows = append(byDay[k].rows, row)
	}
	isk := func(v float64) string { return esi.FormatISK(v) + " ISK" }
	for _, d := range days {
		add(d.At, [3]string{"Our estimate", isk(d.Value), "ai-sw-est"})
	}
	for _, a := range asks {
		if a.Sold {
			add(a.At, [3]string{"Listed, sold", isk(a.Price), "ai-sw-sold"})
		} else {
			add(a.At, [3]string{"Listed at", isk(a.Price), "ai-sw-ask"})
		}
	}
	keys := make([]string, 0, len(byDay))
	for k := range byDay {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	centers := make([]int, len(keys))
	for i, k := range keys {
		centers[i] = x(byDay[k].at)
	}
	for i, k := range keys {
		left, right := 0, c.Width
		if i > 0 {
			left = (centers[i-1] + centers[i]) / 2
		}
		if i < len(keys)-1 {
			right = (centers[i] + centers[i+1]) / 2
		}
		if right-left < 4 {
			left, right = centers[i]-2, centers[i]+2
		}
		rows := make([][]string, 0, len(byDay[k].rows))
		var said []string
		for _, r := range byDay[k].rows {
			rows = append(rows, []string{r[0], r[1], r[2]})
			said = append(said, r[0]+" "+r[1])
			c.Table = append(c.Table, [3]string{k, r[0], r[1]})
		}
		blob, _ := json.Marshal(rows)
		c.Hits = append(c.Hits, abyssalChartHit{
			X: left, W: right - left, Date: k, Rows: string(blob),
			Label: k + ": " + strings.Join(said, ", "),
		})
	}
	c.DateTicks = []markethistory.DateTick{
		{Label: first.Format(markethistory.DateLayout), X: x(first), Anchor: "middle"},
		{Label: last.Format(markethistory.DateLayout), X: x(last), Anchor: "end"},
	}
	return c, true
}
