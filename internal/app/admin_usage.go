package app

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The Admin Usage tab (/admin/usage/): real human site usage split by
// Combined, Signed up, and Public visitors, minus bots, crawlers, and
// Ranvia-blocked traffic. Answers what people use most, when they visit
// (UTC / EVE time), what features prompt sign-ins, which pages load
// slowest, and where real players encounter errors.
// ---------------------------------------------------------------------------

const (
	usageViewTogether = "together"
	usageViewSigned   = "signed"
	usageViewPublic   = "public"
)

type usageAudienceChoice struct {
	Key    string
	Label  string
	Href   string
	Active bool
}

type usageRouteRow struct {
	Area      string
	Route     string
	Signed    string
	Public    string
	Total     string
	PublicPct string
	Bar       template.HTML
	SignedRaw int64
	PublicRaw int64
	TotalRaw  int64
}

type usageErrorRow struct {
	Area      string
	Route     string
	Signed    string
	Public    string
	Total     string
	Rate      string
	TotalRaw  int64
	SignedRaw int64
	PublicRaw int64
}

type usageSlowRow struct {
	Area   string
	Route  string
	P50    string
	P95    string
	Hits   string
	P95Raw float64
	HitsN  int64
}

type adminUsageView struct {
	Range       string
	Word        string
	Audience    string
	AudienceLbl string
	Links       []analyticsRangeLink
	Audiences   []usageAudienceChoice

	KPIs []analyticsKPI

	TrafficChart template.HTML
	TrafficNote  string

	HourChart template.HTML
	HourNote  string

	TopRoutes []usageRouteRow
	TopNote   string

	SignInBars []analyticsBar
	SignInNote string

	SlowRoutes []usageSlowRow
	SlowNote   string

	ErrorRoutes []usageErrorRow
	ErrorNote   string

	GrowthChart  template.HTML
	GrowthNote   string
	ActivityBars []analyticsBar

	RawTraffic     template.HTML
	RawTrafficNote string

	BotExcluded string
	Cost        string
}

func normalizeUsageAudience(raw string) (key, label string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case usageViewSigned:
		return usageViewSigned, "Signed up"
	case usageViewPublic:
		return usageViewPublic, "Public"
	default:
		return usageViewTogether, "Combined (signed up + public)"
	}
}

// usageAreaLabel turns a route pattern into a plain-English feature name.
func usageAreaLabel(route string) string {
	switch {
	case route == "/":
		return "Home / Landing"
	case strings.HasPrefix(route, "/market/trends"):
		return "Market Trends"
	case strings.HasPrefix(route, "/market/baskets"):
		return "Market Baskets"
	case strings.HasPrefix(route, "/market/lp"):
		return "LP Store"
	case strings.HasPrefix(route, "/market/ideas"):
		return "Trade Ideas"
	case strings.HasPrefix(route, "/market/scanner"):
		return "Market Scanner"
	case strings.HasPrefix(route, "/market/tradefinder"):
		return "Trade Finder"
	case strings.HasPrefix(route, "/market/restock"):
		return "Market Restock"
	case strings.HasPrefix(route, "/market/heatmap"):
		return "Sector Heatmap"
	case strings.HasPrefix(route, "/market/leaderboard"):
		return "Market Leaderboard"
	case strings.HasPrefix(route, "/market"):
		return "Market Browser"
	case strings.HasPrefix(route, "/items"):
		return "Item Database"
	case strings.HasPrefix(route, "/contracts/search"):
		return "Contract Search"
	case strings.HasPrefix(route, "/contracts"):
		return "Contracts"
	case strings.HasPrefix(route, "/appraisal"):
		return "Appraisal"
	case strings.HasPrefix(route, "/fittings/public"):
		return "Public Fittings"
	case strings.HasPrefix(route, "/fittings"):
		return "Fitting Workbench"
	case strings.HasPrefix(route, "/doctrines"):
		return "Doctrines"
	case strings.HasPrefix(route, "/fleets"):
		return "Fleets"
	case strings.HasPrefix(route, "/srp"):
		return "SRP"
	case strings.HasPrefix(route, "/map"):
		return "Universe Map"
	case strings.HasPrefix(route, "/intel/kills"), strings.HasPrefix(route, "/kill"):
		return "Killboard"
	case strings.HasPrefix(route, "/intel/battles"):
		return "Battle Reports"
	case strings.HasPrefix(route, "/intel/sov"):
		return "Sovereignty"
	case strings.HasPrefix(route, "/intel"):
		return "Intel"
	case strings.HasPrefix(route, "/pilot"):
		return "Pilot Profile"
	case strings.HasPrefix(route, "/system"), strings.HasPrefix(route, "/region"), strings.HasPrefix(route, "/station"):
		return "Place Pages"
	case strings.HasPrefix(route, "/planner"):
		return "Build Planner"
	case strings.HasPrefix(route, "/industry/pi"), strings.HasPrefix(route, "/planets"):
		return "Planetary Industry"
	case strings.HasPrefix(route, "/industry"):
		return "Industry"
	case strings.HasPrefix(route, "/reactions"):
		return "Reactions"
	case strings.HasPrefix(route, "/profit"):
		return "Profit Ledger"
	case strings.HasPrefix(route, "/corporations"):
		return "Corporations"
	case strings.HasPrefix(route, "/character"), strings.HasPrefix(route, "/characters"), strings.HasPrefix(route, "/skills"):
		return "Characters & Skills"
	case strings.HasPrefix(route, "/assets"):
		return "Assets"
	case strings.HasPrefix(route, "/wallet"):
		return "Wallet"
	case strings.HasPrefix(route, "/orders"):
		return "My Orders"
	case strings.HasPrefix(route, "/mail"):
		return "Mail"
	case strings.HasPrefix(route, "/calendar"):
		return "Calendar"
	case strings.HasPrefix(route, "/contacts"):
		return "Contacts"
	case strings.HasPrefix(route, "/notifications"):
		return "Notifications"
	case strings.HasPrefix(route, "/settings"):
		return "Settings"
	case strings.HasPrefix(route, "/search"):
		return "Site Search"
	case strings.HasPrefix(route, "/about"), strings.HasPrefix(route, "/changelog"), strings.HasPrefix(route, "/license"):
		return "Info & Changelog"
	default:
		return route
	}
}

func (app *Application) handleAdminUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)
	rangeKey := r.URL.Query().Get("range")
	audienceKey := r.URL.Query().Get("audience")
	data.AdminUsage = app.buildAdminUsage(ctx, rangeKey, audienceKey)
	data.SectionTabs = adminTabs("usage")
	sub := make([]analyticsRangeLink, len(data.AdminUsage.Links))
	copy(sub, data.AdminUsage.Links)
	tabs := adminRangeTabs("/admin/usage/", sub)
	if data.AdminUsage.Audience != usageViewTogether {
		for i := range tabs {
			tabs[i].Href += "&audience=" + data.AdminUsage.Audience
		}
	}
	data.SectionSubTabs = tabs
	app.render(ctx, w, http.StatusOK, "admin_usage.html", data)
}

func (app *Application) buildAdminUsage(ctx context.Context, rangeKey, rawAudience string) *adminUsageView {
	var totals analyticsTotals
	now := time.Now()
	if t, err := app.queries.AdminTotals(ctx, db.AdminTotalsParams{DayAgo: now.Add(-24 * time.Hour), WeekAgo: now.Add(-7 * 24 * time.Hour)}); err == nil {
		totals = analyticsTotals{Accounts: t.Accounts, Characters: t.Characters, Parked: t.Parked, SeenToday: t.SeenToday, OK: true}
	}
	b := app.newAnalyticsBuild(ctx, rangeKey, totals)
	audKey, audLbl := normalizeUsageAudience(rawAudience)

	v := &adminUsageView{
		Range:       b.rng.Key,
		Word:        b.rng.Word,
		Audience:    audKey,
		AudienceLbl: audLbl,
	}
	for _, r := range analyticsRanges {
		v.Links = append(v.Links, analyticsRangeLink{Key: r.Key, Label: r.Label, Active: r.Key == b.rng.Key})
	}
	for _, choice := range []struct{ key, label string }{
		{usageViewTogether, "Combined"},
		{usageViewSigned, "Signed up"},
		{usageViewPublic, "Public"},
	} {
		href := "/admin/usage/?range=" + b.rng.Key
		if choice.key != usageViewTogether {
			href += "&audience=" + choice.key
		}
		v.Audiences = append(v.Audiences, usageAudienceChoice{
			Key: choice.key, Label: choice.label, Href: href, Active: choice.key == audKey,
		})
	}

	// 1. Audience totals (signed, public, bot, signin) and real user errors.
	var signedViews, publicViews, botViews, signInStarts int64
	var signedErrs, publicErrs int64
	b.queries++
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageAudienceTotalsHours(ctx, db.StatsUsageAudienceTotalsHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				switch r.Audience {
				case usageAudienceSigned:
					signedViews, signedErrs = r.Requests, r.Errors
				case usageAudiencePublic:
					publicViews, publicErrs = r.Requests, r.Errors
				case usageAudienceBot:
					botViews = r.Requests
				case usageAudienceSignIn:
					signInStarts = r.Requests
				}
			}
		} else {
			logging.Errorf("admin usage: audience totals: %v", err)
		}
	} else {
		if rows, err := app.queries.StatsUsageAudienceTotalsMinutes(ctx, db.StatsUsageAudienceTotalsMinutesParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				switch r.Audience {
				case usageAudienceSigned:
					signedViews, signedErrs = r.Requests, r.Errors
				case usageAudiencePublic:
					publicViews, publicErrs = r.Requests, r.Errors
				case usageAudienceBot:
					botViews = r.Requests
				case usageAudienceSignIn:
					signInStarts = r.Requests
				}
			}
		} else {
			logging.Errorf("admin usage: audience totals: %v", err)
		}
	}
	humanTotal := signedViews + publicViews
	humanErrs := signedErrs + publicErrs

	// Active accounts and 7d growth rate.
	var active24h, active7d, active30d int64
	b.queries += 3
	if n, err := app.queries.StatsActiveAccountsWindow(ctx, b.now.Add(-24*time.Hour)); err == nil {
		active24h = n
	}
	if n, err := app.queries.StatsActiveAccountsWindow(ctx, b.now.Add(-7*24*time.Hour)); err == nil {
		active7d = n
	}
	if n, err := app.queries.StatsActiveAccountsWindow(ctx, b.now.Add(-30*24*time.Hour)); err == nil {
		active30d = n
	}
	var signups7d, signupsPrev7d int64
	b.queries += 2
	if n, err := app.queries.StatsSignupsCountWindow(ctx, db.StatsSignupsCountWindowParams{
		FromTs: b.now.Add(-7 * 24 * time.Hour), ToTs: b.now,
	}); err == nil {
		signups7d = n
	}
	if n, err := app.queries.StatsSignupsCountWindow(ctx, db.StatsSignupsCountWindowParams{
		FromTs: b.now.Add(-14 * 24 * time.Hour), ToTs: b.now.Add(-7 * 24 * time.Hour),
	}); err == nil {
		signupsPrev7d = n
	}

	growthSub := fmt.Sprintf("%s in prior 7d", esi.FormatInt(signupsPrev7d))
	if signupsPrev7d > 0 {
		delta := float64(signups7d-signupsPrev7d) * 100 / float64(signupsPrev7d)
		growthSub = fmt.Sprintf("%+.0f%% vs prior 7d (%s)", delta, esi.FormatInt(signupsPrev7d))
	} else if signups7d > 0 {
		growthSub = "first new accounts in 14d"
	}

	v.KPIs = append(v.KPIs,
		analyticsKPI{
			Label: "Human page views · " + b.rng.Word,
			Value: esi.FormatInt(humanTotal),
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s signed up (%s) · %s public (%s)", esi.FormatInt(signedViews), pctText(signedViews, humanTotal), esi.FormatInt(publicViews), pctText(publicViews, humanTotal)))),
		},
		analyticsKPI{
			Label: "Active accounts",
			Value: esi.FormatInt(active24h) + " / 24h",
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s in 7d · %s in 30d", esi.FormatInt(active7d), esi.FormatInt(active30d)))),
		},
		analyticsKPI{
			Label: "New accounts · 7d",
			Value: esi.FormatInt(signups7d),
			Sub:   template.HTML(template.HTMLEscapeString(growthSub)),
		},
		analyticsKPI{
			Label: "Sign-in starts · " + b.rng.Word,
			Value: esi.FormatInt(signInStarts),
			Sub:   template.HTML("EVE SSO login clicks from site pages"),
		},
		analyticsKPI{
			Label: "Real user errors · " + b.rng.Word,
			Value: esi.FormatInt(humanErrs),
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s of human views (%s signed · %s public)", pctText(humanErrs, humanTotal), esi.FormatInt(signedErrs), esi.FormatInt(publicErrs)))),
		},
		analyticsKPI{
			Label: "Bots & blocked excluded",
			Value: esi.FormatInt(botViews),
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s of raw page traffic filtered out", pctText(botViews, humanTotal+botViews)))),
		},
	)
	if botViews > 0 {
		v.BotExcluded = fmt.Sprintf("Excluded %s bot, crawler, unmatched-probe, and Ranvia-blocked requests (%s of total page traffic) from every human figure below.",
			esi.FormatInt(botViews), pctText(botViews, humanTotal+botViews))
	} else {
		v.BotExcluded = "Bots, crawlers, unmatched probes, and Ranvia-blocked requests (403/429) are recorded separately so they never pollute human usage."
	}

	// 2. Human traffic over time (signed vs public stacked bars).
	buckets := int(b.to.Sub(b.from).Seconds()) / int(b.rng.Step)
	if buckets > 0 {
		series := [][]int64{make([]int64, buckets), make([]int64, buckets)}
		var anySeries bool
		b.queries++
		addBucket := func(ts time.Time, aud string, reqs int64) {
			idx := int(ts.Sub(b.from).Seconds()) / int(b.rng.Step)
			if idx < 0 || idx >= buckets {
				return
			}
			if aud == usageAudienceSigned && (audKey == usageViewTogether || audKey == usageViewSigned) {
				series[0][idx] += reqs
				anySeries = true
			} else if aud == usageAudiencePublic && (audKey == usageViewTogether || audKey == usageViewPublic) {
				series[1][idx] += reqs
				anySeries = true
			}
		}
		if b.rng.Hourly {
			if rows, err := app.queries.StatsUsageSeriesHours(ctx, db.StatsUsageSeriesHoursParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(b.rng.Step)}); err == nil {
				for _, r := range rows {
					addBucket(r.Bucket, r.Audience, r.Requests)
				}
			}
		} else {
			if rows, err := app.queries.StatsUsageSeriesMinutes(ctx, db.StatsUsageSeriesMinutesParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(b.rng.Step)}); err == nil {
				for _, r := range rows {
					addBucket(r.Bucket, r.Audience, r.Requests)
				}
			}
		}
		if anySeries {
			dates := make([]string, buckets)
			for i := 0; i < buckets; i++ {
				ts := b.from.Add(time.Duration(i) * time.Duration(b.rng.Step) * time.Second)
				dates[i] = adminTipDate(ts)
			}
			xTicks := [3]string{
				adminTimeTick(b.from, b.rng.Hourly),
				adminTimeTick(b.from.Add(b.to.Sub(b.from)/2), b.rng.Hourly),
				adminTimeTick(b.to, b.rng.Hourly),
			}
			var barSeries []adminBarSeries
			if audKey == usageViewTogether || audKey == usageViewSigned {
				barSeries = append(barSeries, adminBarSeries{Label: "Signed up", BarClass: "an-s2", SwatchClass: "an-sw-a", Values: series[0]})
			}
			if audKey == usageViewTogether || audKey == usageViewPublic {
				barSeries = append(barSeries, adminBarSeries{Label: "Public", BarClass: "an-ph-warming", SwatchClass: "an-sw-c", Values: series[1]})
			}
			v.TrafficChart = stackedBarsChartSVG(barSeries, 1180, 200, dates, xTicks, audLbl, esi.FormatInt)
		} else {
			v.TrafficNote = "No human page views recorded in this window yet. Counts fill in within a minute as people browse the site."
		}
	}

	// 3. Usage by UTC hour of day (EVE time, 00..23).
	hourSeries := [][]int64{make([]int64, 24), make([]int64, 24)}
	var anyHour bool
	b.queries++
	addHour := func(h int32, aud string, reqs int64) {
		if h < 0 || h >= 24 {
			return
		}
		if aud == usageAudienceSigned && (audKey == usageViewTogether || audKey == usageViewSigned) {
			hourSeries[0][h] += reqs
			anyHour = true
		} else if aud == usageAudiencePublic && (audKey == usageViewTogether || audKey == usageViewPublic) {
			hourSeries[1][h] += reqs
			anyHour = true
		}
	}
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageByHourOfDayHours(ctx, db.StatsUsageByHourOfDayHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				addHour(r.UtcHour, r.Audience, r.Requests)
			}
		}
	} else {
		if rows, err := app.queries.StatsUsageByHourOfDayMinutes(ctx, db.StatsUsageByHourOfDayMinutesParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				addHour(r.UtcHour, r.Audience, r.Requests)
			}
		}
	}
	if anyHour {
		hDates := make([]string, 24)
		for h := 0; h < 24; h++ {
			hDates[h] = fmt.Sprintf("%02d:00 UTC (EVE time)", h)
		}
		var hSeries []adminBarSeries
		if audKey == usageViewTogether || audKey == usageViewSigned {
			hSeries = append(hSeries, adminBarSeries{Label: "Signed up", BarClass: "an-s2", SwatchClass: "an-sw-a", Values: hourSeries[0]})
		}
		if audKey == usageViewTogether || audKey == usageViewPublic {
			hSeries = append(hSeries, adminBarSeries{Label: "Public", BarClass: "an-ph-warming", SwatchClass: "an-sw-c", Values: hourSeries[1]})
		}
		v.HourChart = stackedBarsChartSVG(hSeries, 560, 155, hDates, [3]string{"00:00", "12:00 UTC", "23:00"}, "by hour of day", esi.FormatInt)
		peakH, peakN := 0, int64(0)
		for h := 0; h < 24; h++ {
			if n := hourSeries[0][h] + hourSeries[1][h]; n > peakN {
				peakH, peakN = h, n
			}
		}
		v.HourNote = fmt.Sprintf("Human page views by UTC (EVE time) hour, 00:00 to 23:00. Busiest hour: %02d:00 UTC (%s views).", peakH, esi.FormatInt(peakN))
	} else {
		v.HourNote = "No hourly distribution data in this window yet."
	}

	// 4. Top pages & features for the selected audience.
	type topRow struct {
		route              string
		signed, pub, total int64
	}
	var tops []topRow
	b.queries++
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageTopRoutesHours(ctx, db.StatsUsageTopRoutesHoursParams{
			FromTs: b.from, ToTs: b.to, Audience: audKey, Lim: 25,
		}); err == nil {
			for _, r := range rows {
				tops = append(tops, topRow{r.RouteGroup, r.SignedRequests, r.PublicRequests, r.TotalRequests})
			}
		}
	} else {
		if rows, err := app.queries.StatsUsageTopRoutesMinutes(ctx, db.StatsUsageTopRoutesMinutesParams{
			FromTs: b.from, ToTs: b.to, Audience: audKey, Lim: 25,
		}); err == nil {
			for _, r := range rows {
				tops = append(tops, topRow{r.RouteGroup, r.SignedRequests, r.PublicRequests, r.TotalRequests})
			}
		}
	}
	if len(tops) > 0 {
		maxN := tops[0].total
		for _, r := range tops {
			v.TopRoutes = append(v.TopRoutes, usageRouteRow{
				Area:      usageAreaLabel(r.route),
				Route:     r.route,
				Signed:    esi.FormatInt(r.signed),
				Public:    esi.FormatInt(r.pub),
				Total:     esi.FormatInt(r.total),
				PublicPct: pctText(r.pub, r.signed+r.pub),
				Bar:       barSVG(barPct(r.total, maxN)),
				SignedRaw: r.signed,
				PublicRaw: r.pub,
				TotalRaw:  r.total,
			})
		}
	} else {
		v.TopNote = "No human page views recorded for this audience in the window yet."
	}

	// 5. Sign-in entry pages ("What features do people sign up for the most?").
	b.queries++
	type signRow struct {
		route string
		n     int64
	}
	var signRows []signRow
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageSignInRoutesHours(ctx, db.StatsUsageSignInRoutesHoursParams{FromTs: b.from, ToTs: b.to, Lim: 12}); err == nil {
			for _, r := range rows {
				signRows = append(signRows, signRow{r.RouteGroup, r.Requests})
			}
		}
	} else {
		if rows, err := app.queries.StatsUsageSignInRoutesMinutes(ctx, db.StatsUsageSignInRoutesMinutesParams{FromTs: b.from, ToTs: b.to, Lim: 12}); err == nil {
			for _, r := range rows {
				signRows = append(signRows, signRow{r.RouteGroup, r.Requests})
			}
		}
	}
	if len(signRows) > 0 {
		maxN := signRows[0].n
		for _, r := range signRows {
			v.SignInBars = append(v.SignInBars, analyticsBar{
				Name:  usageAreaLabel(r.route),
				Pct:   barPct(r.n, maxN),
				Value: esi.FormatInt(r.n),
				Bar:   barSVG(barPct(r.n, maxN)),
			})
		}
		v.SignInNote = "Pages visitors were on when they clicked Sign in with EVE (from next or Referer)."
	} else {
		v.SignInNote = "No sign-in entry pages recorded in this window yet."
	}

	// 6. Slowest pages (p50 and p95 from duration histograms, matched pages only).
	durByRoute := map[string][]int64{}
	b.queries++
	addDur := func(route string, bucket int16, hits int64) {
		if isUsageNoisePath(route, route) {
			return
		}
		if bucket < 0 || int(bucket) >= len(statsDurationEdgesMs)+1 {
			return
		}
		h := durByRoute[route]
		if h == nil {
			h = make([]int64, len(statsDurationEdgesMs)+1)
			durByRoute[route] = h
		}
		h[bucket] += hits
	}
	if b.rng.Hourly {
		if rows, err := app.queries.StatsSlowRoutesHours(ctx, db.StatsSlowRoutesHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				addDur(r.RouteGroup, r.Bucket, r.Hits)
			}
		}
	} else {
		if rows, err := app.queries.StatsSlowRoutesMinutes(ctx, db.StatsSlowRoutesMinutesParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				addDur(r.RouteGroup, r.Bucket, r.Hits)
			}
		}
	}
	for route, hits := range durByRoute {
		var tot int64
		for _, n := range hits {
			tot += n
		}
		if tot < 3 {
			continue
		}
		p50, ok50 := statsPercentileMs(hits, 50)
		p95, ok95 := statsPercentileMs(hits, 95)
		if !ok50 || !ok95 {
			continue
		}
		v.SlowRoutes = append(v.SlowRoutes, usageSlowRow{
			Area:   usageAreaLabel(route),
			Route:  route,
			P50:    msText(p50),
			P95:    msText(p95),
			Hits:   esi.FormatInt(tot),
			P95Raw: p95,
			HitsN:  tot,
		})
	}
	sort.Slice(v.SlowRoutes, func(i, j int) bool {
		if v.SlowRoutes[i].P95Raw != v.SlowRoutes[j].P95Raw {
			return v.SlowRoutes[i].P95Raw > v.SlowRoutes[j].P95Raw
		}
		return v.SlowRoutes[i].HitsN > v.SlowRoutes[j].HitsN
	})
	if len(v.SlowRoutes) > 15 {
		v.SlowRoutes = v.SlowRoutes[:15]
	}
	if len(v.SlowRoutes) == 0 {
		v.SlowNote = "Not enough timed page views in this window yet (routes need at least 3 hits)."
	} else {
		v.SlowNote = "Matched page routes ranked by p95 response time (excludes static assets, API, live streams, and unmatched bot probes)."
	}

	// 7. Real user errors by route (free of Ranvia 403/429 and bot probes).
	b.queries++
	type errRow struct {
		route            string
		signed, pub, tot int64
		reqs             int64
	}
	var errRows []errRow
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageErrorRoutesHours(ctx, db.StatsUsageErrorRoutesHoursParams{FromTs: b.from, ToTs: b.to, Lim: 15}); err == nil {
			for _, r := range rows {
				errRows = append(errRows, errRow{r.RouteGroup, r.SignedErrors, r.PublicErrors, r.TotalErrors, r.TotalRequests})
			}
		}
	} else {
		if rows, err := app.queries.StatsUsageErrorRoutesMinutes(ctx, db.StatsUsageErrorRoutesMinutesParams{FromTs: b.from, ToTs: b.to, Lim: 15}); err == nil {
			for _, r := range rows {
				errRows = append(errRows, errRow{r.RouteGroup, r.SignedErrors, r.PublicErrors, r.TotalErrors, r.TotalRequests})
			}
		}
	}
	for _, r := range errRows {
		v.ErrorRoutes = append(v.ErrorRoutes, usageErrorRow{
			Area:      usageAreaLabel(r.route),
			Route:     r.route,
			Signed:    esi.FormatInt(r.signed),
			Public:    esi.FormatInt(r.pub),
			Total:     esi.FormatInt(r.tot),
			Rate:      pctText(r.tot, r.reqs),
			TotalRaw:  r.tot,
			SignedRaw: r.signed,
			PublicRaw: r.pub,
		})
	}
	if len(v.ErrorRoutes) == 0 {
		v.ErrorNote = "No real-user 4xx/5xx errors recorded on matched pages in this window."
	} else {
		v.ErrorNote = "4xx and 5xx answers served to real human visitors on matched routes (excludes bot blocks, crawlers, and unmatched probes)."
	}

	// 8. Account growth, feature activity, and full raw HTTP status traffic.
	tmp := &analyticsView{}
	b.growth(tmp)
	b.activitySection(tmp)
	tmp.finishBars()
	v.GrowthChart = tmp.GrowthChart
	v.GrowthNote = tmp.GrowthNote
	v.ActivityBars = tmp.ActivityBars

	raw := b.traffic()
	if raw.total > 0 && raw.buckets > 0 {
		rDates := make([]string, raw.buckets)
		for i := 0; i < raw.buckets; i++ {
			ts := b.from.Add(time.Duration(i) * time.Duration(b.rng.Step) * time.Second)
			rDates[i] = adminTipDate(ts)
		}
		rTicks := [3]string{
			adminTimeTick(b.from, b.rng.Hourly),
			adminTimeTick(b.from.Add(b.to.Sub(b.from)/2), b.rng.Hourly),
			adminTimeTick(b.to, b.rng.Hourly),
		}
		mix := fmt.Sprintf("Total %s · 2xx %s · 3xx %s · 4xx %s · 5xx %s",
			esi.FormatInt(raw.total),
			pctText(raw.byClass[2], raw.total), pctText(raw.byClass[3], raw.total),
			pctText(raw.byClass[4], raw.total), pctText(raw.byClass[5], raw.total))
		v.RawTraffic = stackedBarsChartSVG([]adminBarSeries{
			{Label: "2xx served", BarClass: "an-s2", SwatchClass: "an-sw-a", Values: raw.series[0]},
			{Label: "3xx redirect", BarClass: "an-s3", SwatchClass: "an-sw-muted", Values: raw.series[1]},
			{Label: "4xx client", BarClass: "an-s4", SwatchClass: "an-sw-b", Values: raw.series[2]},
			{Label: "5xx server", BarClass: "an-s5", SwatchClass: "an-sw-d", Values: raw.series[3]},
		}, 1180, 175, rDates, rTicks, mix, esi.FormatInt)
		v.RawTrafficNote = "All HTTP responses served by the instance (including static assets, API calls, bots, and Ranvia 403/429 blocks), separated from human usage above."
	} else {
		v.RawTrafficNote = "No HTTP traffic recorded in this window yet."
	}

	v.Cost = fmt.Sprintf("Usage tab: %d queries, %d ms to build.", b.queries, time.Since(b.started).Milliseconds())
	return v
}
