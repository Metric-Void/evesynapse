package markethistory

import "database/sql"

// ValueTrend pairs an item's momentum with its value anchor: the trend
// is VWAP (7d) against VWAP (30d) (the stored ma_trend_pct), the gap is
// recent trades (VWAP (7d)) against the estimated value, both in
// percent. Label reads the pair at a glance:
//
//   - Supported: rising, and recent trades sit at or under the value.
//   - Stretched: rising, and recent trades run over 5% above the value.
//   - Discount: falling, and recent trades run over 5% under the value.
//   - Falling: falling, near or above the value.
//   - Range: VWAP (7d) within 2% of VWAP (30d).
//
// The item page's market read, Trends and Trade Ideas all read it, so
// the three never disagree.
type ValueTrend struct {
	Label    string
	Trend    float64 // VWAP (7d) against VWAP (30d), percent
	Gap      float64 // VWAP (7d) against the estimated value, percent
	HasTrend bool
}

// ReadValueTrend classifies one item; false without an estimated value
// or recent trades. trend is the stored ma_trend_pct; without it the
// two VWAPs give it.
func ReadValueTrend(value, vwap7, vwap30 float64, trend sql.NullFloat64) (ValueTrend, bool) {
	if value <= 0 || vwap7 <= 0 {
		return ValueTrend{}, false
	}
	v := ValueTrend{Gap: (vwap7 - value) / value * 100, Trend: trend.Float64, HasTrend: trend.Valid}
	if !v.HasTrend && vwap30 > 0 {
		v.Trend, v.HasTrend = (vwap7-vwap30)/vwap30*100, true
	}
	switch {
	case !v.HasTrend:
		v.Label = ""
	case v.Trend >= 2 && v.Gap > 5:
		v.Label = "Stretched"
	case v.Trend >= 2:
		v.Label = "Supported"
	case v.Trend <= -2 && v.Gap < -5:
		v.Label = "Discount"
	case v.Trend <= -2:
		v.Label = "Falling"
	default:
		v.Label = "Range"
	}
	return v, true
}
