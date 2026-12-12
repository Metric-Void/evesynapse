package appraise

// The user-selected pricing basis: a hub region, a mode (cost to
// buy, instant sale, split between them, or estimated value), and an
// optional percent modifier. It is part of every stored
// snapshot, it pre-selects from URL parameters so a preset can
// be linked, and the last one used is remembered -- an account
// preference for signed-in users, a signed cookie for
// anonymous ones.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// pricingBasis is the basis as the appraisal tool shapes it:
// hub region id and display name, mode, and percent.
type pricingBasis struct {
	RegionID int64
	HubName  string
	Mode     string
	Percent  float64
}

func (b pricingBasis) toModule() module.AppraisalBasis {
	return module.AppraisalBasis{
		RegionID: b.RegionID,
		Mode:     b.Mode,
		Percent:  b.Percent,
	}
}

// snapshotBasis is the basis as stored in a snapshot. WalkBuyDepth is
// only read: appraisals saved with the old buy-order depth option
// re-price as buy mode, which walks the buy orders now.
type snapshotBasis struct {
	RegionID     int64   `json:"region_id"`
	HubName      string  `json:"hub_name"`
	Mode         string  `json:"mode"`
	Percent      float64 `json:"percent"`
	WalkBuyDepth bool    `json:"walk_buy_depth,omitempty"`
}

func (b pricingBasis) snapshot() snapshotBasis {
	return snapshotBasis{RegionID: b.RegionID, HubName: b.HubName, Mode: b.Mode, Percent: b.Percent}
}

func (s snapshotBasis) basis() pricingBasis {
	b := pricingBasis{RegionID: s.RegionID, HubName: s.HubName, Mode: s.Mode, Percent: s.Percent}
	if s.WalkBuyDepth {
		b.Mode = module.AppraisalModeBuy
	}
	if b.Mode == "" {
		b.Mode = module.AppraisalModeSell
	}
	if b.Percent == 0 {
		b.Percent = 100
	}
	return b
}

// hubOptions is the form's hub picker (field mode, field "hub"): the
// hub regions the market pages use, with the basis's hub selected.
func (app *page) hubOptions(ctx context.Context, sel int64) module.RegionPicker {
	regions := app.deps.MarketRegions()
	ids := make([]int64, 0, len(regions))
	for _, r := range regions {
		ids = append(ids, r.ID)
	}
	return module.RegionPicker{Field: "hub", Value: sel, Label: "Valuation hub", Picks: app.deps.RegionPicks(ctx, ids, sel, nil)}
}

// hubShortName names a hub region for labels: "The Forge" reads as
// "Forge" in "Our Forge estimated value".
func hubShortName(name string) string {
	return strings.TrimPrefix(name, "The ")
}

// parseHubValue reads a hub parameter: a region id, or a hub
// name in any case ("Domain", "the forge", "Jita" for The
// Forge's hub station's region).
func (app *page) parseHubValue(ctx context.Context, raw string) (int64, string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, "", false
	}
	if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if name, ok := app.deps.MarketHubName(id); ok {
			return id, name, true
		}
		return 0, "", false
	}
	switch strings.ToLower(raw) {
	case "jita", "forge", "the forge":
		raw = "The Forge"
	case "amarr":
		raw = "Domain"
	case "dodixie":
		raw = "Sinq Laison"
	case "rens":
		raw = "Heimatar"
	case "hek":
		raw = "Metropolis"
	}
	for _, r := range app.deps.MarketRegions() {
		if strings.EqualFold(r.Name, raw) {
			return r.ID, r.Name, true
		}
	}
	return 0, "", false
}

// clampPercent bounds the percent modifier to its sane range.
func clampPercent(p float64) float64 {
	if p < 50 {
		return 50
	}
	if p > 200 {
		return 200
	}
	return p
}

// basisFromValues reads hub/mode/pct parameters over a base
// basis: any parameter present and valid overrides its field.
func (app *page) basisFromValues(ctx context.Context, base pricingBasis, q url.Values) pricingBasis {
	out := base
	if raw := q.Get("hub"); raw != "" {
		if id, name, ok := app.parseHubValue(ctx, raw); ok {
			out.RegionID, out.HubName = id, name
		}
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("mode"))) {
	case module.AppraisalModeSell, module.AppraisalModeBuy, module.AppraisalModeSplit, module.AppraisalModeMark:
		out.Mode = strings.ToLower(strings.TrimSpace(q.Get("mode")))
	}
	if raw := strings.TrimSpace(q.Get("pct")); raw != "" {
		if p, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil && p > 0 {
			out.Percent = clampPercent(p)
		}
	}
	// A link from before buy mode walked the buy orders asked for the
	// walk with depth=1.
	if vals, ok := q["depth"]; ok && len(vals) > 0 {
		if v := strings.ToLower(strings.TrimSpace(vals[len(vals)-1])); v == "1" || v == "true" || v == "on" {
			out.Mode = module.AppraisalModeBuy
		}
	}
	if out.Mode == "" {
		out.Mode = module.AppraisalModeSell
	}
	if out.Percent == 0 {
		out.Percent = 100
	}
	if out.RegionID == 0 {
		out.RegionID = app.deps.DefaultMarketRegion()
		if name, ok := app.deps.MarketHubName(out.RegionID); ok {
			out.HubName = name
		}
	}
	if out.HubName == "" {
		if name, ok := app.deps.MarketHubName(out.RegionID); ok {
			out.HubName = name
		}
	}
	return out
}

func (app *page) defaultBasis(ctx context.Context) pricingBasis {
	id := app.deps.DefaultMarketRegion()
	name, _ := app.deps.MarketHubName(id)
	return pricingBasis{RegionID: id, HubName: name, Mode: module.AppraisalModeSell, Percent: 100}
}

// rememberedBasis is the last-used basis: the account
// preference when signed in, the basis cookie when not.
func (app *page) rememberedBasis(ctx context.Context, r *http.Request, userID int64) pricingBasis {
	if userID > 0 {
		if pref, err := app.queries.GetUserAppraisalPref(ctx, userID); err == nil {
			return app.basisFromValues(ctx, app.defaultBasis(ctx), url.Values{
				"hub":  {strconv.FormatInt(pref.HubRegion, 10)},
				"mode": {pref.Mode},
				"pct":  {strconv.FormatFloat(pref.Percent, 'f', -1, 64)},
			})
		}
		return app.defaultBasis(ctx)
	}
	if c, err := r.Cookie(anonBasisCookie); err == nil && c.Value != "" {
		if secret, err := app.anonHistorySecret(ctx); err == nil {
			if payload, ok := module.VerifySignedValue(secret, c.Value); ok {
				parts := strings.Split(payload, "|")
				if len(parts) == 3 {
					return app.basisFromValues(ctx, app.defaultBasis(ctx), url.Values{
						"hub": {parts[0]}, "mode": {parts[1]}, "pct": {parts[2]},
					})
				}
			}
		}
	}
	return app.defaultBasis(ctx)
}

// rememberBasis stores the basis just used.
func (app *page) rememberBasis(ctx context.Context, w http.ResponseWriter, r *http.Request, userID int64, b pricingBasis) {
	if userID > 0 {
		if err := app.queries.UpsertUserAppraisalPref(ctx, db.UpsertUserAppraisalPrefParams{
			UserID: userID, HubRegion: b.RegionID, Mode: b.Mode, Percent: b.Percent,
		}); err != nil {
			logging.Errorf("appraisal: remember basis: %v", err)
		}
		return
	}
	secret, err := app.anonHistorySecret(ctx)
	if err != nil {
		logging.Errorf("appraisal: basis secret: %v", err)
		return
	}
	payload := fmt.Sprintf("%d|%s|%s", b.RegionID, b.Mode, strconv.FormatFloat(b.Percent, 'f', -1, 64))
	http.SetCookie(w, &http.Cookie{
		Name:     anonBasisCookie,
		Value:    module.SignValue(secret, payload),
		Path:     "/",
		MaxAge:   int(anonAppraisalTTL / time.Second),
		HttpOnly: true,
		Secure:   module.RequestIsSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// anonBasisCookie names the remembered-basis cookie.
const anonBasisCookie = "evesynapse-appraisal-basis"

// basisModeLong is the pricing mode's full label, the words
// the form's basis select uses: the workbench's cards name
// the basis with them ("The Forge • Cost to buy").
func basisModeLong(mode string) string {
	switch mode {
	case module.AppraisalModeBuy:
		return "Instant sale"
	case module.AppraisalModeSplit:
		return "Split"
	case module.AppraisalModeMark:
		return "Estimated value"
	default:
		return "Cost to buy"
	}
}

// tierLabelWithBasis words a price tier for readers, naming
// the hub for the hub-priced tiers so a price is never
// ambiguous about its source. The basis-independent tiers
// keep their plain labels.
func tierLabelWithBasis(tier string, b pricingBasis) string {
	hub := hubShortName(b.HubName)
	if hub == "" {
		hub = "Forge"
	}
	return module.TierLabel(tier, hub)
}

// label formats the short basis headline for the hero card and saved
// list ("The Forge • Cost to buy" or "The Forge • Instant sale").
func (b pricingBasis) label() string {
	return b.HubName + " • " + basisModeLong(b.Mode)
}

// tierLabelForLine words one priced line's tier: a hub-priced line
// that spoke from a book other than the basis hub's -- the
// global market's, the only other book the pricing core ever
// speaks from -- names that market instead of the hub, so a
// line's stated source is never a hub the type does not
// trade in. Every other line words as tierLabelWithBasis.
func tierLabelForLine(tier string, b pricingBasis, sourceRegionID int64) string {
	if sourceRegionID == 0 || sourceRegionID == b.RegionID || (!module.IsHubTier(tier) && tier != module.AppraisalTierBuyDepth && tier != module.AppraisalTierSellDepth && tier != module.AppraisalTierOwnSplit) {
		return tierLabelWithBasis(tier, b)
	}
	switch tier {
	case module.AppraisalTierWorth:
		return "Our global PLEX market estimated value"
	case module.AppraisalTierFillBuy:
		return "Our global PLEX market Ask, depth-weighted"
	case module.AppraisalTierFillSell:
		return "Our global PLEX market Bid, depth-weighted"
	case module.AppraisalTierRetiredTypical, module.AppraisalTierRetiredTypicalBuy,
		module.AppraisalTierRetiredTypicalSplit, module.AppraisalTierRetiredTypicalSplitSell, module.AppraisalTierRetiredTypicalSplitBuy:
		return "Retired global PLEX market price (old appraisal)"
	case module.AppraisalTierBuyDepth:
		return "Walked global PLEX buy orders"
	case module.AppraisalTierSellDepth:
		return "Walked global PLEX sell orders"
	case module.AppraisalTierOwnSplit:
		return "Global PLEX market Split"
	}
	return tierLabelWithBasis(tier, b)
}

// basisText words the whole basis for the share page: hub,
// mode, and the modifier when one is set.
func (b pricingBasis) basisText() string {
	hub := b.HubName
	if hub == "" {
		hub = "The Forge"
	}
	at := ""
	if b.Percent != 100 && b.Percent != 0 {
		at = fmt.Sprintf(" at %s%%", strconv.FormatFloat(b.Percent, 'f', -1, 64))
	}
	switch b.Mode {
	case module.AppraisalModeBuy:
		return fmt.Sprintf("Priced as an instant sale into the open buy orders in %s%s, highest price first; units past them are left unpriced.", hub, at)
	case module.AppraisalModeSplit:
		return fmt.Sprintf("Priced halfway between buying and selling in %s%s: the cost of buying each line from the sell orders and the instant sale into the buy orders.", hub, at)
	case module.AppraisalModeMark:
		return fmt.Sprintf("Priced at the estimated value in %s%s: where the item trades, kept inside the best buy and best sell.", hub, at)
	}
	return fmt.Sprintf("Priced as the cost of buying each line from the sell orders in %s%s, cheapest first; an item with no real market there takes its estimated value.", hub, at)
}
