package pricing

import (
	"fmt"
	"strconv"
	"time"
)

// NoMarketNote leads every no-real-market note; a page that also lists
// the true value's basis skips it when the note already says it.
const NoMarketNote = "No real market"

// ValueNote is the engine's one wording of why an item's estimated value
// (Mark) is what it is, when that needs saying: no real market (and what
// the value rests on), an NPC seeded price, or our own record of trades
// standing in for an empty book. Every page shows this note through the
// one price hover (Nate 2026-12-03: no page writes its own). "" when the
// value is the ordinary book and history figure.
func ValueNote(p ItemPrice) string {
	switch {
	case p.Seeded:
		return "NPC seeded price: a fixed price CCP sells at"
	case p.Source == SourceContractHistory:
		return NoMarketNote + ": estimated value " + contractBasis(p) + verifiedAgo(p.UpdatedAt, time.Now())
	case p.NoMarket:
		return NoMarketNote + ": estimated value from the order book and its history"
	case p.Source == SourceRegionMicrostructure && p.RawBestSell <= 0 && p.HMid > 0:
		return "Nothing listed now: estimated value from recent market trades"
	}
	return ""
}

// contractBasis words what a contract-history value rests on.
func contractBasis(p ItemPrice) string {
	n := p.Samples
	var kind string
	switch p.Evidence {
	case EvidenceConfirmedSale:
		kind = "recorded contract sale"
	case EvidenceLikelySale:
		kind = "likely contract sale"
	case EvidenceAskOnly:
		kind = "contract listing"
	default:
		return "from contract evidence"
	}
	if n <= 0 {
		return "from " + kind + "s"
	}
	if n != 1 {
		kind += "s"
	}
	return "from " + strconv.Itoa(n) + " " + kind
}

// verifiedAgo words how old the newest evidence behind a contract
// estimate is, once it is two days or more: a rare item keeps its last
// verified estimate when its evidence ages, and says so. "" otherwise.
func verifiedAgo(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	days := int(now.Sub(at).Hours() / 24)
	if days < 2 {
		return ""
	}
	return ", last verified " + strconv.Itoa(days) + " days ago"
}

// BookNote is the note that rides with a no-market item's price in a
// tool that would otherwise trade the book: the hub's orders exist but
// are not its price. bestBuy and bestSell are the hub's best orders
// (AskBest, BidBest); 0 leaves that side out.
func BookNote(bestBuy, bestSell float64) string {
	var parts []string
	if bestBuy > 0 {
		parts = append(parts, "best buy order "+ShortISK(bestBuy))
	}
	if bestSell > 0 {
		parts = append(parts, "listed at "+ShortISK(bestSell))
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return "At the hub: " + parts[0]
	}
	return "At the hub: " + parts[0] + ", " + parts[1]
}

// JoinNotes joins non-empty notes into one, in order.
func JoinNotes(notes ...string) string {
	out := ""
	for _, n := range notes {
		if n == "" {
			continue
		}
		if out != "" {
			out += ". "
		}
		out += n
	}
	return out
}

// ShortISK formats an ISK figure compactly for a note: 1.97B, 400M,
// 12.5K, 950.
func ShortISK(v float64) string {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	trim := func(x float64, unit string) string {
		s := strconv.FormatFloat(x, 'f', 2, 64)
		for len(s) > 0 && s[len(s)-1] == '0' {
			s = s[:len(s)-1]
		}
		if len(s) > 0 && s[len(s)-1] == '.' {
			s = s[:len(s)-1]
		}
		return s + unit + " ISK"
	}
	switch {
	case abs >= 1e12:
		return trim(v/1e12, "T")
	case abs >= 1e9:
		return trim(v/1e9, "B")
	case abs >= 1e6:
		return trim(v/1e6, "M")
	case abs >= 1e3:
		return trim(v/1e3, "K")
	}
	return fmt.Sprintf("%.2f ISK", v)
}
