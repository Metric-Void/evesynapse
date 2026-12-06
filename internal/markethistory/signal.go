package markethistory

import (
	"database/sql"
	"math"
)

// ValueTrend pairs an item's momentum with where its price stands: the
// trend is VWAP (7d) against VWAP (30d) (the stored ma_trend_pct), the
// gap is the estimated value against recent trades (VWAP (7d)), both
// in percent. The estimated value follows the live book and VWAP (7d)
// lags it, so a positive gap is a price running ahead of what traders
// paid and a negative one a price that has dropped under it.
//
// The gap is judged against the item's own band: one typical daily
// move, its Volatility (30d), never under 2% (the book's own noise).
// Without a volatility figure (under 7 traded days) the band is 5%.
// Band practice in trading (VWAP and Bollinger bands) scales by the
// instrument's volatility for the same reason: 10% is noise on a thin
// module and a breakout on a mineral. Label reads the pair at a glance:
//
//   - Supported: rising, and the value within the band of recent trades.
//   - Stretched: rising, and the value above the band.
//   - Pullback: rising, and the value under the band.
//   - Falling: falling, and the value within the band.
//   - Discount: falling, and the value under the band.
//   - Rebound: falling, and the value above the band.
//   - Range: VWAP (7d) within 2% of VWAP (30d).
//
// The item page's market read, Trends and Trade Ideas all read it, so
// the three never disagree.
type ValueTrend struct {
	Label    string
	Trend    float64 // VWAP (7d) against VWAP (30d), percent
	Gap      float64 // the estimated value against VWAP (7d), percent
	Band     float64 // the gap counted as in line, percent
	HasTrend bool
}

// The band's floor and its stand-in without a volatility figure, and
// the trend that counts as moving, all in percent.
const (
	ValueBandFloor    = 2.0
	ValueBandNoVol    = 5.0
	ValueTrendMinimum = 2.0
)

// ValueBand is the gap counted as in line for an item with the given
// Volatility (30d) (percent; invalid or 0 when there is none).
func ValueBand(volatility sql.NullFloat64) float64 {
	if !volatility.Valid || volatility.Float64 <= 0 {
		return ValueBandNoVol
	}
	return math.Max(ValueBandFloor, volatility.Float64)
}

// ReadValueTrend classifies one item; false without an estimated value
// or recent trades. trend is the stored ma_trend_pct; without it the
// two VWAPs give it. volatility is the item's Volatility (30d).
func ReadValueTrend(value, vwap7, vwap30 float64, trend, volatility sql.NullFloat64) (ValueTrend, bool) {
	if value <= 0 || vwap7 <= 0 {
		return ValueTrend{}, false
	}
	v := ValueTrend{Gap: (value - vwap7) / vwap7 * 100, Trend: trend.Float64, Band: ValueBand(volatility), HasTrend: trend.Valid}
	if !v.HasTrend && vwap30 > 0 {
		v.Trend, v.HasTrend = (vwap7-vwap30)/vwap30*100, true
	}
	above, under := v.Gap > v.Band, v.Gap < -v.Band
	switch {
	case !v.HasTrend:
		v.Label = ""
	case v.Trend >= ValueTrendMinimum && above:
		v.Label = "Stretched"
	case v.Trend >= ValueTrendMinimum && under:
		v.Label = "Pullback"
	case v.Trend >= ValueTrendMinimum:
		v.Label = "Supported"
	case v.Trend <= -ValueTrendMinimum && under:
		v.Label = "Discount"
	case v.Trend <= -ValueTrendMinimum && above:
		v.Label = "Rebound"
	case v.Trend <= -ValueTrendMinimum:
		v.Label = "Falling"
	default:
		v.Label = "Range"
	}
	return v, true
}
