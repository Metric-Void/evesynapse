// Package humanize holds the small wording helpers every page and
// module shares: pure text, no store, no config.
package humanize

import (
	"fmt"
	"strconv"
	"time"
)

// Duration (mirrored by plan.js dur: change both) renders a duration
// compactly for "time remaining" labels: "2d 3h", "3h 12m", "45m",
// "<1m". Non-positive durations render "<1m"; callers that care check
// the sign themselves.
func Duration(d time.Duration) string {
	if d < time.Minute {
		return "<1m"
	}
	days := int(d / (24 * time.Hour))
	hours := int((d % (24 * time.Hour)) / time.Hour)
	mins := int((d % time.Hour) / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// PluralSuffix is "" for one and "s" otherwise.
func PluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Rank renders an SDE skill rank (always integral in practice): "3x".
func Rank(rank float64) string {
	if rank == float64(int64(rank)) {
		return fmt.Sprintf("%dx", int64(rank))
	}
	return fmt.Sprintf("%.1fx", rank)
}

// Finish writes an ESI timestamp the way pages show times: "2006-01-02
// 15:04 UTC", the input unchanged when it is not a timestamp, "" when empty.
func Finish(raw string) string {
	if raw == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC().Format("2006-01-02 15:04 UTC")
	}
	return raw
}

// Clip cuts a string to at most max characters, adding an ellipsis.
func Clip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// Plural is "1 order", "2 orders": the count and the word, pluralised.
func Plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// ISKCompact writes an ISK amount short, the one compact form every
// page uses: "312.40 M", "1.27 B", "940.00 K", always two decimals,
// a no-break space, then the unit (so the two never wrap apart);
// under 1,000 it is the whole number. The browser
// mirrors it as EveSynapseContent.iskCompact in app.js.
func ISKCompact(v float64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	out := strconv.FormatFloat(v, 'f', 0, 64)
	for _, u := range []struct {
		div    float64
		suffix string
	}{{1e12, "T"}, {1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		// 999,996 is "1.00M", never "1000.00K": a figure that rounds
		// up to a whole unit takes that unit.
		if v >= u.div*0.999995 {
			out = strconv.FormatFloat(v/u.div, 'f', 2, 64) + "\u00a0" + u.suffix
			break
		}
	}
	if neg && out != "0" {
		return "-" + out
	}
	return out
}

// ISKCompactSigned writes an ISK change in the compact form with its
// sign: "+820.50M", "-1.74B", and "0" for no change.
func ISKCompactSigned(v float64) string {
	if v > 0 {
		return "+" + ISKCompact(v)
	}
	return ISKCompact(v)
}
