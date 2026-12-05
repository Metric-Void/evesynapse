package module

// IsHubTier reports whether a pricing tier speaks from the basis hub's
// market (the engine's estimated value and fill prices, and the retired
// typical family on old appraisals), as opposed to the basis-independent
// estimate, abyssal, copy-median, fallback and build cost tiers.
func IsHubTier(tier string) bool {
	switch tier {
	case AppraisalTierWorth, AppraisalTierFillBuy, AppraisalTierFillSell,
		AppraisalTierRetiredTypical, AppraisalTierRetiredTypicalBuy,
		AppraisalTierRetiredTypicalSplit, AppraisalTierRetiredTypicalSplitSell,
		AppraisalTierRetiredTypicalSplitBuy:
		return true
	}
	return false
}

// IsHubTierIn reports whether any tier in a set is a hub tier.
func IsHubTierIn(tiers map[string]bool) bool {
	for tier, on := range tiers {
		if on && IsHubTier(tier) {
			return true
		}
	}
	return false
}

// TierLabel words a price tier for readers. The hub tiers name their
// hub (short name, such as "Forge"), so a price is never ambiguous
// about its source; the retired typical tiers say so, for appraisals
// saved before they were retired; the basis-independent tiers keep
// their plain labels.
func TierLabel(tier, hub string) string {
	switch tier {
	case AppraisalTierWorth:
		return "Our " + hub + " estimated value"
	case AppraisalTierFillBuy:
		return "Our " + hub + " fill buy price"
	case AppraisalTierFillSell:
		return "Our " + hub + " fill sell price"
	case AppraisalTierRetiredTypical:
		return "Retired " + hub + " typical sell (old appraisal)"
	case AppraisalTierRetiredTypicalBuy:
		return "Retired " + hub + " typical buy (old appraisal)"
	case AppraisalTierRetiredTypicalSplit, AppraisalTierRetiredTypicalSplitSell, AppraisalTierRetiredTypicalSplitBuy:
		return "Retired " + hub + " typical split (old appraisal)"
	case AppraisalTierBuyDepth:
		return "Walked " + hub + " buy orders"
	case AppraisalTierSellDepth:
		return "Walked " + hub + " sell orders"
	case AppraisalTierEstimate:
		return "Estimated sell"
	case AppraisalTierAbyssal:
		return "Our abyssal estimate"
	case AppraisalTierCopyMedian:
		return "Our copy median"
	case AppraisalTierCopyRunsEstimate:
		return "Our copy estimate"
	case AppraisalTierResearchMedian:
		return "Our research median"
	case AppraisalTierBlueprintFormula:
		return "Our blueprint estimate"
	case AppraisalTierFallback:
		return "Fuzzwork aggregate"
	case AppraisalTierOwnSplit:
		return "Halfway between " + hub + " buy and sell"
	case AppraisalTierOwnFallbackSplit:
		return "Halfway between " + hub + " buy and sell, one side from Fuzzwork"
	case AppraisalTierBuildCost:
		return "Build cost"
	}
	return "Not priced"
}
