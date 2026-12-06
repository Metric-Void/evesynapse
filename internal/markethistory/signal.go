package markethistory

import "database/sql"

// ValueTrend pairs an item's momentum with where its price stands: the
// trend is VWAP (7d) against VWAP (30d) (the stored ma_trend_pct), the
// gap is the estimated value against recent trades (VWAP (7d)), both
// in percent. The estimated value follows the live book and VWAP (7d)
// lags it, so a positive gap is a price running ahead of what traders
// paid and a negative one a price that has dropped under it. Label
// reads the pair at a glance:
//
//   - Supported: rising, and the value is no more than 5% above recent trades.
//   - Stretched: rising, and the value runs over 5% above recent trades.
//   - Discount: falling, and the value sits over 5% under recent trades.
//   - Falling: falling, the value near or above recent trades.
//   - Range: VWAP (7d) within 2% of VWAP (30d).
//
// The item page's market read, Trends and Trade Ideas all read it, so
// the three never disagree.
type ValueTrend struct {
	Label    string
	Trend    float64 // VWAP (7d) against VWAP (30d), percent
	Gap      float64 // the estimated value against VWAP (7d), percent
	HasTrend bool
}

// ReadValueTrend classifies one item; false without an estimated value
// or recent trades. trend is the stored ma_trend_pct; without it the
// two VWAPs give it.
func ReadValueTrend(value, vwap7, vwap30 float64, trend sql.NullFloat64) (ValueTrend, bool) {
	if value <= 0 || vwap7 <= 0 {
		return ValueTrend{}, false
	}
	v := ValueTrend{Gap: (value - vwap7) / vwap7 * 100, Trend: trend.Float64, HasTrend: trend.Valid}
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
