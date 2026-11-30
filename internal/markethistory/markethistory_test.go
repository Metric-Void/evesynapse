package markethistory

// First tests for the pure history math: the change figures, the
// axis formatting, the chart geometry, and the trader snapshot.
// Everything here is a pure function over stored rows, so the
// tests are too, no database, no network.

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/tradefees"
)

func historyRows(days ...string) []db.MarketHistory {
	rows := make([]db.MarketHistory, len(days))
	for i, day := range days {
		rows[i] = db.MarketHistory{
			RegionID: 10000002, TypeID: 34, Date: day,
			Average: 100 + float64(i)*10, Highest: 110 + float64(i)*10,
			Lowest: 90 + float64(i)*10, Volume: 1000 + int64(i)*100,
			OrderCount: 50,
		}
	}
	return rows
}

func TestChangePct(t *testing.T) {
	rows := historyRows(
		"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04",
		"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08",
	)
	// Latest is 170; the day nearest 7 back (Jan 1, avg 100) is
	// the base: +70%.
	pct, ok := ChangePct(rows, 7)
	if !ok || pct < 69.99 || pct > 70.01 {
		t.Fatalf("ChangePct 7-day = %v, %v; want ~70, true", pct, ok)
	}
	// Too little history, and nothing near the target, both
	// report false rather than inventing a figure.
	if _, ok := ChangePct(rows[:1], 7); ok {
		t.Fatal("one row reported a change")
	}
	// Jan 1 and Jan 8 only, asking for 3 days: the target is Jan
	// 5, four days from the only candidate, past tolerance.
	sparse := []db.MarketHistory{rows[0], rows[len(rows)-1]}
	if _, ok := ChangePct(sparse, 3); ok {
		t.Fatal("a change bridged a hole past tolerance")
	}
}

func TestFormatChange(t *testing.T) {
	if got := FormatChangePct(8.24); got != "+8.2%" {
		t.Fatalf("FormatChangePct(8.24) = %q", got)
	}
	if got := FormatChangePct(-3.04); got != "-3.0%" {
		t.Fatalf("FormatChangePct(-3.04) = %q", got)
	}
	if got := ChangeDirection(8.2); got != "up 8.2%" {
		t.Fatalf("ChangeDirection(8.2) = %q", got)
	}
	if got := ChangeDirection(-3); got != "down 3.0%" {
		t.Fatalf("ChangeDirection(-3) = %q", got)
	}
}

func TestFormatCompactAxisNumber(t *testing.T) {
	for in, want := range map[float64]string{
		950: "950", 12345: "12.3K", 123456: "123K",
		3400000: "3.4M", 2500000000: "2.5B", 1500000000000: "1.5T",
	} {
		if got := FormatCompactAxisNumber(in); got != want {
			t.Errorf("FormatCompactAxisNumber(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestSummarize(t *testing.T) {
	if _, ok := Summarize(nil); ok {
		t.Fatal("no rows summarized")
	}
	stats, ok := Summarize(historyRows("2026-01-01", "2026-01-02", "2026-01-03"))
	if !ok {
		t.Fatal("three rows did not summarize")
	}
	if stats.Days != 3 || stats.LastDay != "2026-01-03" {
		t.Fatalf("summary = %+v", stats)
	}
	for name, field := range map[string]string{"Min": stats.Min, "Max": stats.Max, "Mean": stats.Mean, "Latest": stats.Latest} {
		if field == "" {
			t.Errorf("%s rendered empty", name)
		}
	}
}

func TestBuildPriceChart(t *testing.T) {
	if _, ok := BuildPriceChart(nil); ok {
		t.Fatal("no rows charted")
	}
	// One row: a lone centered dot, no polyline, one date tick.
	one, ok := BuildPriceChart(historyRows("2026-01-05"))
	if !ok {
		t.Fatal("one row did not chart")
	}
	if one.Points != "" {
		t.Fatalf("one row drew a polyline %q", one.Points)
	}
	if len(one.Dots) != 1 || one.Dots[0].X != ChartWidth/2 {
		t.Fatalf("one row dots = %+v", one.Dots)
	}
	if len(one.Bars) != 1 || len(one.DateTicks) != 1 || one.From != one.To {
		t.Fatalf("one row chart = %+v", one)
	}

	// Several rows: a polyline through every dot, one bar per
	// day with volume, newest-first recents.
	rows := historyRows("2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05")
	chart, ok := BuildPriceChart(rows)
	if !ok {
		t.Fatal("five rows did not chart")
	}
	if len(chart.Dots) != 5 || len(strings.Fields(chart.Points)) != 5 {
		t.Fatalf("dots = %d, polyline points = %q", len(chart.Dots), chart.Points)
	}
	if len(chart.Bars) != 5 {
		t.Fatalf("bars = %d, want one per day", len(chart.Bars))
	}
	if chart.From != "2026-01-01" || chart.To != "2026-01-05" {
		t.Fatalf("labels span %q to %q", chart.From, chart.To)
	}
	if len(chart.Recent) != 5 || chart.Recent[0].Date != "2026-01-05" {
		t.Fatalf("recents = %+v, want newest first", chart.Recent)
	}
	if len(chart.PriceTicks) != 3 || len(chart.VolumeTicks) != 3 {
		t.Fatalf("ticks = %d price, %d volume", len(chart.PriceTicks), len(chart.VolumeTicks))
	}
	// A zero-volume day has no bar but still has its dot.
	rows[2].Volume = 0
	chart, _ = BuildPriceChart(rows)
	if len(chart.Bars) != 4 || len(chart.Dots) != 5 {
		t.Fatalf("zero-volume day: %d bars, %d dots", len(chart.Bars), len(chart.Dots))
	}
}

// TestSmoothPathPassesThroughPoints pins the chart smoothing:
// the Bezier path passes through every plotted data point, so
// the curve never moves off the data it draws. It also pins
// that the area closes at the price band's bottom edge and
// that the 7-day average appears once eight days exist.
func TestSmoothPathPassesThroughPoints(t *testing.T) {
	rows := historyRows(
		"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04",
		"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08",
		"2026-01-09", "2026-01-10",
	)
	chart, ok := BuildPriceChart(rows)
	if !ok {
		t.Fatal("ten rows did not chart")
	}
	if chart.SmoothPath == "" || chart.AreaPath == "" || chart.MA7Path == "" {
		t.Fatalf("smooth=%q area=%q ma7=%q, want all three", chart.SmoothPath, chart.AreaPath, chart.MA7Path)
	}
	// Every endpoint of the smooth path is a plotted dot.
	got := pathEndpoints(t, chart.SmoothPath)
	if len(got) != len(chart.Dots) {
		t.Fatalf("smooth path has %d endpoints, want %d (one per dot)", len(got), len(chart.Dots))
	}
	for i, p := range got {
		if p.X != float64(chart.Dots[i].X) || p.Y != float64(chart.Dots[i].Y) {
			t.Fatalf("smooth path point %d = %v, want dot %v", i, p, chart.Dots[i])
		}
	}
	// The area closes at the price band's bottom edge.
	if !strings.HasSuffix(chart.AreaPath, fmt.Sprintf(",%d Z", chart.BaseY)) {
		t.Fatalf("area path %q does not close at BaseY %d", chart.AreaPath, chart.BaseY)
	}
	// The 7-day average needs eight days for two points.
	short, _ := BuildPriceChart(rows[:7])
	if short.MA7Path != "" {
		t.Fatalf("seven rows drew a 7-day average %q", short.MA7Path)
	}
	// One row: a lone dot, no smooth path, no area, no average.
	one, _ := BuildPriceChart(rows[:1])
	if one.SmoothPath != "" || one.AreaPath != "" || one.MA7Path != "" {
		t.Fatalf("one row drew smooth=%q area=%q ma7=%q", one.SmoothPath, one.AreaPath, one.MA7Path)
	}
}

// pathEndpoints returns the data points a smooth path passes
// through: the M point, then the last pair of each C command.
func pathEndpoints(t *testing.T, path string) []chartPoint {
	t.Helper()
	fields := strings.Fields(path)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "M") {
		t.Fatalf("path %q does not start with M", path)
	}
	pts := []chartPoint{parseChartPoint(t, strings.TrimPrefix(fields[0], "M"))}
	rest := fields[1:]
	if len(rest)%3 != 0 {
		t.Fatalf("path %q has %d fields after M, want a multiple of 3", path, len(rest))
	}
	for i := 0; i < len(rest); i += 3 {
		if !strings.HasPrefix(rest[i], "C") {
			t.Fatalf("path segment %q does not start with C", rest[i])
		}
		pts = append(pts, parseChartPoint(t, rest[i+2]))
	}
	return pts
}

func parseChartPoint(t *testing.T, s string) chartPoint {
	t.Helper()
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		t.Fatalf("point %q is not x,y", s)
	}
	x, err := strconv.ParseFloat(parts[0], 64)
	if err != nil {
		t.Fatalf("point %q x: %v", s, err)
	}
	y, err := strconv.ParseFloat(parts[1], 64)
	if err != nil {
		t.Fatalf("point %q y: %v", s, err)
	}
	return chartPoint{X: x, Y: y}
}

func TestWindow(t *testing.T) {
	if _, _, ok := Window(nil, 7); ok {
		t.Fatal("no rows windowed")
	}
	rows := historyRows("2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05")
	price, vol, ok := Window(rows, 3)
	if !ok {
		t.Fatal("three-day window did not compute")
	}
	// Newest three days: averages 120, 130, 140; volumes 1200, 1300, 1400.
	if price != 130 || vol != 1300 {
		t.Fatalf("window = (%v, %v), want (130, 1300)", price, vol)
	}
}

func TestBuildTraderStats(t *testing.T) {
	stats := BuildTraderStats(historyRows("2026-01-01", "2026-01-02"), PaidAverages{Avg7: 120, Avg30: 115}, ForgeRegionID, 110, 100, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax())
	if stats.Avg7 == "" || stats.Avg30 == "" || stats.AvgVol7 == "" {
		t.Fatalf("snapshot = %+v, want computed windows", stats)
	}
	// Net margin at perfect rates: buy 100 costs 101, sell 110
	// returns 105.19, so 4.19/105.19 = 4.0%.
	if stats.MarginPct != "4.0%" {
		t.Fatalf("margin = %q, want 4.0%%", stats.MarginPct)
	}
	// No live book: the margin stays blank, never invented.
	if stats := BuildTraderStats(historyRows("2026-01-01"), PaidAverages{}, ForgeRegionID, 0, 0, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax()); stats.MarginPct != "" {
		t.Fatalf("margin without a book = %q", stats.MarginPct)
	}
}

func TestSparkline(t *testing.T) {
	rows := []db.MarketHistory{
		{Date: "2026-10-13", Average: 5},
		{Date: "2026-10-14", Average: 7},
		{Date: "2026-10-15", Average: 6},
	}
	points, area, ok := Sparkline(rows)
	if !ok {
		t.Fatal("Sparkline: ok = false for three usable rows")
	}
	if !strings.HasPrefix(points, "0.0,25.0") || !strings.Contains(points, "50.0,3.0") || !strings.HasSuffix(points, "100.0,14.0") {
		t.Errorf("Sparkline points = %q, want the low at left, peak mid, close right", points)
	}
	if !strings.HasSuffix(area, "100,28 0,28") {
		t.Errorf("Sparkline area = %q, want it closed along the bottom", area)
	}
	if _, _, ok := Sparkline(rows[:1]); ok {
		t.Error("Sparkline: ok = true for a single row")
	}
	flat, _, ok := Sparkline([]db.MarketHistory{{Average: 5}, {Average: 5}})
	if !ok || !strings.Contains(flat, "0.0,25.0 100.0,25.0") {
		t.Errorf("Sparkline flat = %q ok=%v, want a level line", flat, ok)
	}
}
