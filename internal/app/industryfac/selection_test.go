package industryfac

import (
	"testing"

	"evesynapse/internal/industryrules"
)

func TestCanonicalSecurityBandAndClass(t *testing.T) {
	for _, band := range []string{"wh", "wormhole"} {
		canonical, ok := canonicalSecurityBand(band)
		if !ok || canonical != "wh" {
			t.Fatalf("canonicalSecurityBand(%q) = %q, %v", band, canonical, ok)
		}
		class, ok := securityClassForBand(band)
		if !ok || class != 0 {
			t.Fatalf("securityClassForBand(%q) = %d, %v", band, class, ok)
		}
	}
	for band, want := range map[string]int{"high": 2, "low": 1, "null": 0} {
		class, ok := securityClassForBand(band)
		if !ok || class != want {
			t.Fatalf("securityClassForBand(%q) = %d, %v; want %d", band, class, ok, want)
		}
	}
	if _, ok := canonicalSecurityBand("unknown"); ok {
		t.Fatal("unknown band accepted")
	}
}

func TestBetterAutoCandidateOrder(t *testing.T) {
	candidate := func(id int64, material, time float64, isDefault bool) autoCandidate {
		return autoCandidate{
			site:  savedSite{FacilityID: id, IsDefault: isDefault},
			exact: ExactFactors{Factors: industryrules.Factors{Material: material, Time: time, Cost: 1}},
		}
	}
	base := candidate(2, 0.98, 0.9, false)
	betterMaterial := candidate(5, 0.97, 0.99, false)
	betterTime := candidate(4, 0.98, 0.8, false)
	defaultTie := candidate(3, 0.98, 0.9, true)
	lowerID := candidate(1, 0.98, 0.9, false)
	if !betterAutoCandidate(betterMaterial, base) {
		t.Fatal("material factor did not win")
	}
	if !betterAutoCandidate(betterTime, base) {
		t.Fatal("time factor tie break failed")
	}
	if !betterAutoCandidate(defaultTie, base) {
		t.Fatal("saved default tie break failed")
	}
	if !betterAutoCandidate(lowerID, base) {
		t.Fatal("stable ID tie break failed")
	}
	if betterAutoCandidate(base, betterMaterial) {
		t.Fatal("worse material factor won")
	}
}
