package pricing

import "time"

const (
	// OwnFreshWindow is how long our own microstructure row outranks an
	// outside aggregate fallback.
	OwnFreshWindow = 3 * time.Hour

	// OutsideFallbackHardExpiry is the strict expiry after which an outside
	// aggregate fallback stops speaking (honest gap / stale own floor rule).
	OutsideFallbackHardExpiry = 48 * time.Hour
)

// FallbackInputs carries optional pre-resolved candidates for one (region, type)
// pair in EveSynapse's strict source order (never CCP guide average):
//  1. RegionMicro: requested region's microstructure (or Global PLEX 19000001)
//  2. HubMicro:    The Forge hub microstructure fallback for non-hub regions
//  3. ContractEst: our own contract-derived estimate (TrueValue est_sell,
//     abyssal estimate, BPC/researched BPO median)
//  4. OutsideFB:   labeled outside aggregate fallback (Fuzzwork, 48h expiry)
//  5. BuildCost:   our own bottom-up build cost for untraded manufacturables
type FallbackInputs struct {
	RegionID    int32
	TypeID      int32
	RegionMicro *ItemPrice
	HubMicro    *ItemPrice
	ContractEst *ItemPrice
	OutsideFB   *ItemPrice
	BuildCost   *ItemPrice
}

// ResolveFallback resolves one canonical ItemPrice following the house source
// order with the floor rule (a stale own row still speaks with Confidence=low
// when the outside fallback is absent or expired).
func ResolveFallback(in FallbackInputs, now time.Time) (ItemPrice, bool) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	isFreshOwn := func(p *ItemPrice) bool {
		return p != nil && hasUsablePrice(*p) && now.Sub(p.UpdatedAt) < OwnFreshWindow
	}
	applyContractHandoff := func(p *ItemPrice, est ItemPrice) {
		p.SellRef = est.SellRef
		p.Mark = est.Mark
		p.MarkUnconstrained = est.UnconstrainedMark()
		if p.SellRef > 0 && p.BuyRef > p.SellRef {
			if p.RawBestBuy > 0 && p.RawBestBuy <= p.SellRef {
				p.BuyRef = p.RawBestBuy
			} else {
				p.BuyRef = p.SellRef
			}
		}
		p.Source = SourceContractHistory
		p.NoMarket = true
		p.Confidence = ConfidenceFallback
		p.Evidence = est.Evidence
		p.Samples = est.Samples
		p.Note = est.Note
		p.UpdatedAt = est.UpdatedAt
	}
	if isFreshOwn(in.RegionMicro) {
		p := *in.RegionMicro
		p.Source = SourceRegionMicrostructure
		p.Evidence = EvidenceOrderBook
		if p.NoMarket && in.ContractEst != nil && hasUsablePrice(*in.ContractEst) {
			applyContractHandoff(&p, *in.ContractEst)
		}
		return p, true
	}
	if isFreshOwn(in.HubMicro) {
		p := *in.HubMicro
		p.RegionID = in.RegionID
		p.Source = SourceHubMicrostructure
		p.Evidence = EvidenceOrderBook
		if p.NoMarket && in.ContractEst != nil && hasUsablePrice(*in.ContractEst) {
			applyContractHandoff(&p, *in.ContractEst)
			return p, true
		}
		if p.Confidence == ConfidenceHigh {
			p.Confidence = ConfidenceMedium
		}
		return p, true
	}
	if in.ContractEst != nil && hasUsablePrice(*in.ContractEst) {
		p := *in.ContractEst
		p.RegionID = in.RegionID
		p.Source = SourceContractHistory
		p.NoMarket = true
		p.Confidence = ConfidenceFallback
		return p, true
	}
	// An own row whose orders are gone but whose trades are on record
	// (HMid, kept until the history expires) speaks before any outside
	// aggregate: our own record of real sales beats a third party's
	// figure (Nate 2026-12-03, Mark vs trades on prod).
	if in.RegionMicro != nil && in.RegionMicro.HMid > 0 && hasUsablePrice(*in.RegionMicro) {
		p := *in.RegionMicro
		p.Source = SourceRegionMicrostructure
		p.Confidence = ConfidenceLow
		p.Evidence = EvidenceOrderBook
		return p, true
	}
	if in.OutsideFB != nil && hasUsablePrice(*in.OutsideFB) && now.Sub(in.OutsideFB.UpdatedAt) < OutsideFallbackHardExpiry {
		p := *in.OutsideFB
		p.RegionID = in.RegionID
		p.Source = SourceOutsideFallback
		p.Confidence = ConfidenceFallback
		p.Evidence = EvidenceEstimate
		return p, true
	}
	// Floor rule: stale own microstructure speaks with its real UpdatedAt.
	if in.RegionMicro != nil && hasUsablePrice(*in.RegionMicro) {
		p := *in.RegionMicro
		p.Source = SourceRegionMicrostructure
		p.Confidence = ConfidenceLow
		p.Evidence = EvidenceOrderBook
		return p, true
	}
	if in.HubMicro != nil && hasUsablePrice(*in.HubMicro) {
		p := *in.HubMicro
		p.RegionID = in.RegionID
		p.Source = SourceHubMicrostructure
		p.Confidence = ConfidenceLow
		p.Evidence = EvidenceOrderBook
		return p, true
	}
	if in.BuildCost != nil && hasUsablePrice(*in.BuildCost) {
		p := *in.BuildCost
		p.RegionID = in.RegionID
		p.Source = SourceBuildCost
		p.Confidence = ConfidenceFallback
		p.Evidence = EvidenceEstimate
		return p, true
	}
	return ItemPrice{}, false
}

func hasUsablePrice(p ItemPrice) bool {
	return p.Mark > 0 || p.SellRef > 0 || p.BuyRef > 0
}

// FromContractHistory builds an ItemPrice for a contract-derived estimate
// (thin hull/module, abyssal roll, BPC copy median, or researched BPO median).
func FromContractHistory(regionID, typeID int32, estSell float64, updatedAt time.Time) ItemPrice {
	return ItemPrice{
		RegionID:          regionID,
		TypeID:            typeID,
		BuyRef:            0,
		SellRef:           estSell,
		Mark:              estSell,
		MarkUnconstrained: estSell,
		FlowAlpha:         0.5,
		Confidence:        ConfidenceFallback,
		Source:            SourceContractHistory,
		NoMarket:          true,
		UpdatedAt:         updatedAt.UTC(),
	}
}

// FromOutsideFallback builds an ItemPrice from a labeled 48h outside aggregate
// fallback row (Fuzzwork). Never used as an input to Layer 2/3 math.
func FromOutsideFallback(regionID, typeID int32, sell, buy float64, sourceAsOf time.Time) ItemPrice {
	if buy > 0 && sell > 0 && buy > sell {
		buy = sell
	}
	mark := sell
	switch {
	case sell > 0 && buy > 0:
		mark = (sell + buy) / 2.0
	case buy > 0:
		mark = buy
	}
	return ItemPrice{
		RegionID:          regionID,
		TypeID:            typeID,
		BuyRef:            buy,
		SellRef:           sell,
		Mark:              mark,
		MarkUnconstrained: mark,
		FlowAlpha:         0.5,
		Confidence:        ConfidenceFallback,
		Source:            SourceOutsideFallback,
		Evidence:          EvidenceEstimate,
		UpdatedAt:         sourceAsOf.UTC(),
	}
}

// FromBuildCost builds an ItemPrice from a bottom-up manufacturing cost when no
// market or contract estimate exists.
func FromBuildCost(regionID, typeID int32, buildCost float64, updatedAt time.Time) ItemPrice {
	return ItemPrice{
		RegionID:          regionID,
		TypeID:            typeID,
		BuyRef:            0,
		SellRef:           buildCost,
		Mark:              buildCost,
		MarkUnconstrained: buildCost,
		FlowAlpha:         0.5,
		Confidence:        ConfidenceFallback,
		Source:            SourceBuildCost,
		Evidence:          EvidenceEstimate,
		UpdatedAt:         updatedAt.UTC(),
	}
}
