package industryfac

import "evesynapse/internal/reactionplan"

// canonicalSecurityBand normalizes the security band strings used across the
// facility resolvers. reactionplan.BandOf returns "wh" for wormhole systems;
// callers occasionally pass "wormhole". Both name the same band and must not
// silently fall back to a universal or empire-only interpretation.
func canonicalSecurityBand(band string) (string, bool) {
	switch band {
	case "high", "low", "null":
		return band, true
	case "wh", "wormhole":
		return "wh", true
	default:
		return "", false
	}
}

// securityClassForBand returns the SDE onlineMaxSecurityClass threshold for a
// band. SDE attribute 2581 encodes 0=nullsec, 1=lowsec, 2=highsec; wormholes
// behave like null security space for this restriction.
func securityClassForBand(band string) (int, bool) {
	canonical, ok := canonicalSecurityBand(band)
	if !ok {
		return 0, false
	}
	switch canonical {
	case "high":
		return 2, true
	case "low":
		return 1, true
	default:
		return 0, true
	}
}

// bandLabel returns the human-readable band label for explanations.
func bandLabel(band string) string {
	canonical, ok := canonicalSecurityBand(band)
	if !ok {
		return band
	}
	return reactionplan.ParseBand(canonical).Label()
}
