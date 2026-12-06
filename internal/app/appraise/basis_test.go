package appraise

import (
	"testing"

	"evesynapse/internal/app/module"
)

func TestPricingBasisLabelsAndClamp(t *testing.T) {
	domain := pricingBasis{RegionID: 10000043, HubName: "Domain", Mode: module.AppraisalModeBuy, Percent: 90}
	if got := tierLabelWithBasis(module.AppraisalTierFillSell, domain); got != "Our Domain Bid, depth-weighted" {
		t.Errorf("buy label = %q", got)
	}
	if got := tierLabelWithBasis(module.AppraisalTierRetiredTypicalSplitSell, domain); got != "Retired Domain split price (old appraisal)" {
		t.Errorf("retired split label = %q", got)
	}
	if got := tierLabelWithBasis(module.AppraisalTierEstimate, domain); got != "Estimated sell" {
		t.Errorf("estimate label = %q, want its basis-independent label", got)
	}
	if got := domain.basisText(); got != "Priced as an instant sale into the open buy orders in Domain at 90%, highest price first; units past them are left unpriced." {
		t.Errorf("basis text = %q", got)
	}
	forge := pricingBasis{RegionID: 10000002, HubName: "The Forge", Mode: module.AppraisalModeSell, Percent: 100}
	if got := tierLabelWithBasis(module.AppraisalTierFillBuy, forge); got != "Our Forge Ask, depth-weighted" {
		t.Errorf("forge label = %q", got)
	}
	if got := tierLabelWithBasis(module.AppraisalTierWorth, forge); got != "Our Forge estimated value" {
		t.Errorf("forge worth label = %q", got)
	}
	if got := forge.basisText(); got != "Priced as the cost of buying each line from the sell orders in The Forge, cheapest first; an item with no real market there takes its estimated value." {
		t.Errorf("default basis text = %q", got)
	}
	if clampPercent(10) != 50 || clampPercent(500) != 200 || clampPercent(90) != 90 {
		t.Error("percent clamp must bound to 50-200 and pass sane values through")
	}
	// A stored snapshot round-trips its basis; an old snapshot
	// without one reads as the default basis.
	b := forge.snapshot().basis()
	if b.RegionID != 10000002 || b.Mode != "sell" || b.Percent != 100 {
		t.Errorf("snapshot basis round-trip = %+v", b)
	}
	if old := (snapshotBasis{}).basis(); old.Mode != "sell" || old.Percent != 100 {
		t.Errorf("empty snapshot basis = %+v, want the sell/100 default", old)
	}
}
