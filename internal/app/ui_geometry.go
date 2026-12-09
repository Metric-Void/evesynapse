package app

import (
	"math"
	"strconv"
	"strings"
)

// geoClass is the class list that sizes or places an element with no
// script and no style attribute (the content security policy forbids
// style attributes): geo.css rebuilds the number from one class per
// digit, so the page lays out the same with JavaScript off. prop is w
// (width) or h (height), both held to 0 to 100 percent; l (left) or t
// (top), in percent; or r, a rotation in degrees about the element's
// own centre, placed on its left/top point. v is the number, kept to a
// tenth; it may be any Go number or a numeric string. "gw gw-t3 gw-u7
// gw-d4" is a width of 37.4%.
//
// Markup that script builds keeps the data-w family of attributes,
// which app.js applies (the build planner's bars).
func geoClass(prop string, v any) string {
	switch prop {
	case "w", "h", "l", "t", "r":
	default:
		return ""
	}
	f, ok := geoNumber(v)
	if !ok {
		return ""
	}
	tenths := int64(math.Round(math.Abs(f) * 10))
	if tenths > 9999 {
		tenths = 9999
	}
	base := "g" + prop
	var b strings.Builder
	b.WriteString(base)
	if f < 0 && tenths > 0 {
		b.WriteString(" " + base + "-n")
	}
	for _, d := range []struct {
		name string
		n    int64
	}{{"h", tenths / 1000}, {"t", tenths / 100 % 10}, {"u", tenths / 10 % 10}, {"d", tenths % 10}} {
		if d.n > 0 {
			b.WriteString(" " + base + "-" + d.name + strconv.FormatInt(d.n, 10))
		}
	}
	return b.String()
}

// geoNumber reads geoClass's value: a float, an integer or a numeric
// string; anything else, or NaN or an infinity, is no value.
func geoNumber(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case int32:
		f = float64(n)
	case uint8:
		f = float64(n)
	case uint32:
		f = float64(n)
	case uint64:
		f = float64(n)
	case string:
		p, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0, false
		}
		f = p
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}
