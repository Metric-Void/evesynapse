package module

// IsTypicalTier reports whether a pricing tier speaks from a swept
// region row (worth, best sell and the typical family), as opposed to
// the basis-independent estimate, abyssal, copy-median, fallback and
// build cost tiers.
func IsTypicalTier(tier string) bool {
	switch tier {
	case AppraisalTierWorth, AppraisalTierBestSell,
		AppraisalTierTypical, AppraisalTierTypicalBuy,
		AppraisalTierTypicalSplit, AppraisalTierTypicalSplitSell,
		AppraisalTierTypicalSplitBuy:
		return true
	}
	return false
}

// TierLabel words a price tier for readers. The typical family
// names its hub (short name, such as "Forge") and its side, so a
// price is never ambiguous about its source; the basis-independent
// tiers keep their plain labels.
func TierLabel(tier, hub string) string {
	switch tier {
	case AppraisalTierWorth:
		return "Our " + hub + " market price (Mark)"
	case AppraisalTierBestSell:
		return "Our " + hub + " best sell"
	case AppraisalTierTypical:
		return "Our " + hub + " typical (sell)"
	case AppraisalTierTypicalBuy:
		return "Our " + hub + " typical (buy)"
	case AppraisalTierTypicalSplit:
		return "Our " + hub + " typical (split)"
	case AppraisalTierTypicalSplitSell:
		return "Our " + hub + " typical (split, sell side only)"
	case AppraisalTierTypicalSplitBuy:
		return "Our " + hub + " typical (split, buy side only)"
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
		return "Our own price"
	case AppraisalTierOwnFallbackSplit:
		return "Our own price with Fuzzwork"
	case AppraisalTierBuildCost:
		return "Build cost"
	}
	return "Not priced"
}
