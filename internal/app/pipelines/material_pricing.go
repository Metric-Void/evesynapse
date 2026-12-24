package pipelines

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
	"evesynapse/internal/piplan"
)

// A pricing snapshot belongs to one selected job and the transaction that
// projected it. No calculation below reads the database or changes supply.
type materialPricing struct {
	settings    pipeline.MaterialSettings
	buy, sell   map[int64]scienceQuote
	names       map[int64]string
	volumes     map[int64]float64
	rates       map[int64]courierRate
	piFees      pipeline.PIFees
	inventionID int64
	// estimated holds fresh The Forge Mark quotes, loaded only when a selected
	// material rule uses the estimated source.
	estimated map[int64]forgeQuote
}

type courierRate struct{ isk, m3, percent float64 }

// This key only exists inside pricing. Zero still means an unknown
// destination, not a planet. Never assign this key to a facility or lot.
const planetaryPricingSiteID int64 = -1

func materialPricingDestination(siteID int64, consumer pipeline.Step, science bool) int64 {
	if !science && consumer.Kind == "planetary" {
		return planetaryPricingSiteID
	}
	return siteID
}

type materialBatch struct {
	TypeID, Quantity      int64
	Unit, Total           float64
	BaseUnit, CourierUnit float64
	CustomsUnit           float64
	CourierIncluded       bool
	Source, Issue         string
	Updated               time.Time
}

func loadMaterialPricing(ctx context.Context, tx pgx.Tx, store pipeline.Store, userID, inventionID int64) (*materialPricing, error) {
	settings, err := store.LoadMaterialSettings(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	// POCO tax is independent of the material's optional courier rule.
	piFees, err := pipeline.LoadPIFees(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	p := &materialPricing{settings: settings, inventionID: inventionID, piFees: piFees}
	needRates := settings.Default.Courier
	for _, rule := range settings.Overrides {
		needRates = needRates || rule.Courier
	}
	if !needRates {
		return p, nil
	}
	rows, err := tx.Query(ctx, `SELECT id,courier_isk,courier_m3,courier_jita_sell_pct
		FROM user_industry_facilities WHERE user_id=$1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	p.rates = make(map[int64]courierRate)
	for rows.Next() {
		var id int64
		var rate courierRate
		if err := rows.Scan(&id, &rate.isk, &rate.m3, &rate.percent); err != nil {
			return nil, err
		}
		p.rates[id] = rate
	}
	return p, rows.Err()
}

func (p *materialPricing) ruleFor(typeID int64) pipeline.MaterialRule {
	if rule, ok := p.settings.Overrides[typeID]; ok {
		return rule
	}
	return p.settings.Default
}

// quoteNeeds splits the requested types into the market reads actually needed
// by their selected rules. Courier percentage always uses Jita Sell, even for
// a Buy, Fixed or Estimated base price.
func (p *materialPricing) quoteNeeds(ids map[int64]bool) (sell, buy, estimated []int64) {
	sellSet, buySet, estimatedSet := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	for id := range ids {
		if id <= 0 {
			continue
		}
		rule := p.ruleFor(id)
		switch rule.Source {
		case "sell":
			if rule.Percent != 0 || rule.Courier {
				sellSet[id] = true
			}
		case "buy":
			if rule.Percent != 0 {
				buySet[id] = true
			}
			if rule.Courier {
				sellSet[id] = true
			}
		case "estimated":
			if rule.Percent != 0 {
				estimatedSet[id] = true
			}
			if rule.Courier {
				sellSet[id] = true
			}
		case "fixed":
			if rule.Courier {
				sellSet[id] = true
			}
		}
	}
	return sortedScienceIDs(sellSet), sortedScienceIDs(buySet), sortedScienceIDs(estimatedSet)
}

// unit prices the actual item shipped. The collateral component always uses
// the unmodified Jita Sell quote, even for fixed-price purchases or The Forge
// Mark estimates.
func (p *materialPricing) unit(typeID, siteID int64) materialBatch {
	rule := p.ruleFor(typeID)
	b := materialBatch{TypeID: typeID, Quantity: 1}
	if !profitFinite(rule.Percent) || rule.Percent < 0 {
		b.Issue = "invalid material percentage"
		return b
	}
	var price float64
	var updated time.Time
	switch rule.Source {
	case "sell":
		b.Source = "Jita IV-4 best sell"
		if rule.Percent != 0 {
			quote, ok := p.sell[typeID]
			if !ok || !finitePositive(quote.price) {
				b.Issue = "missing Jita IV-4 best sell quote"
				return b
			}
			price, updated = quote.price, quote.updated
		}
	case "buy":
		b.Source = "Jita IV-4 best buy"
		if rule.Percent != 0 {
			quote, ok := p.buy[typeID]
			if !ok || !finitePositive(quote.price) {
				b.Issue = "missing Jita IV-4 best buy quote"
				return b
			}
			price, updated = quote.price, quote.updated
		}
	case "estimated":
		b.Source = "The Forge Mark"
		if rule.Percent != 0 {
			quote, ok := p.estimated[typeID]
			if !ok || !quote.HasMark || !finitePositive(quote.Mark) {
				b.Issue = "missing The Forge Mark quote"
				return b
			}
			if !quote.Fresh {
				b.Issue = "stale The Forge Mark quote"
				return b
			}
			price, updated = quote.Mark, quote.Effective
			if updated.IsZero() {
				updated = quote.Updated
			}
		}
	case "fixed":
		b.Source = "Fixed Price"
		if !profitFinite(rule.Fixed) || rule.Fixed < 0 {
			b.Issue = "invalid fixed price"
			return b
		}
		price = rule.Fixed
	default:
		b.Issue = "unknown material price source"
		return b
	}
	if rule.Percent != 0 {
		b.Unit = price * (rule.Percent / 100)
		b.BaseUnit = b.Unit
		b.Updated = updated
	}
	if rule.Percent != 100 {
		b.Source += fmt.Sprintf(" × %g%%", rule.Percent)
	}
	if siteID == planetaryPricingSiteID && p.piFees.CustomsPct != 0 {
		commodity, known := piplan.AllCommodities[p.names[typeID]]
		if !known {
			b.Issue = "missing PI import taxable value"
			return b
		}
		b.CustomsUnit = commodity.TaxValue * (p.piFees.CustomsPct / 100) * 0.5
		b.Unit += b.CustomsUnit
		b.Source += " + PI import tax"
	}
	if rule.Courier {
		b.CourierIncluded = true
		b.Source += " + courier"
		r, ok := p.rates[siteID]
		if siteID == planetaryPricingSiteID {
			r, ok = courierRate{p.piFees.CourierISK, p.piFees.CourierM3, p.piFees.CourierPct}, true
		}
		if !ok || !profitFinite(r.isk) || !profitFinite(r.percent) || r.isk < 0 || r.percent < 0 ||
			(r.isk != 0 && (!profitFinite(r.m3) || r.m3 <= 0)) {
			b.Issue = "missing or invalid destination courier rates"
			return b
		}
		if r.isk != 0 {
			vol, known := p.volumes[typeID]
			if !known || !profitFinite(vol) || vol < 0 {
				b.Issue = "missing material volume for courier"
				return b
			}
			courier := vol * (r.isk / r.m3)
			b.Unit += courier
			b.CourierUnit += courier
		}
		if r.percent != 0 {
			sell, ok := p.sell[typeID]
			if !ok || !finitePositive(sell.price) {
				b.Issue = "missing Jita IV-4 best sell quote for courier"
				return b
			}
			courier := sell.price * (r.percent / 100)
			b.Unit += courier
			b.CourierUnit += courier
			b.Updated = olderQuoteTime(b.Updated, sell.updated)
		}
	}
	if !profitFinite(b.Unit) || b.Unit < 0 {
		b.Issue = "invalid material unit cost"
	}
	b.Total = b.Unit
	return b
}

// olderQuoteTime combines the timestamps of independent price components.
// The result is only as fresh as the oldest known input; an unavailable
// timestamp does not erase a known one.
func olderQuoteTime(a, b time.Time) time.Time {
	switch {
	case a.IsZero():
		return b
	case b.IsZero():
		return a
	case b.Before(a):
		return b
	default:
		return a
	}
}

// Call once per material and destination, after aggregating the demand.
// Gross demand and residual demand round independently.
func (p *materialPricing) batch(typeID, siteID, quantity int64) materialBatch {
	if quantity < 0 {
		return materialBatch{TypeID: typeID, Issue: "negative material quantity"}
	}
	if compressed, selected := p.settings.Compressed[typeID]; selected {
		if compressed <= 0 {
			return materialBatch{TypeID: typeID, Quantity: quantity, Issue: "gas mapping unavailable; review Gas settings"}
		}
		q, err := pipeline.CompressedGasRequired(quantity)
		if err != nil {
			return materialBatch{TypeID: compressed, Issue: err.Error()}
		}
		typeID, quantity = compressed, q
	}
	b := p.unit(typeID, siteID)
	b.Quantity = quantity
	b.Total = float64(quantity) * b.Unit
	if b.Issue == "" && !profitFinite(b.Total) {
		b.Issue = "material cost overflow"
	}
	return b
}
