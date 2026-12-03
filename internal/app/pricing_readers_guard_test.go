package app

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestPriceReadersUseTheirFigure keeps every page on the price that
// answers its question (pricing v2, Nate 2026-12-02). The engine's
// BuyRef and SellRef are history-blended references that can sit
// inside the spread: nobody can trade at them, so they serve joke-order
// checks, guards and carry-forward, never a price a page shows or a
// tool sums. A page shows Value (Mark), the executable Ask and Bid,
// the best orders (AskBest, BidBest) or a book walk; "typical" names
// only the trimmed order-book median of the market statistics.
//
// Three checks, each failing CI with the file and line:
//   - a Go file outside blendedRefReaders reads .SellRef or .BuyRef;
//   - a query outside blendedRefQueries reads the blended sell or buy
//     column of market_item_prices or market_item_price_daily;
//   - Go or SQL puts an engine figure under a "typical" name.
//
// An allowlist entry with no reader left fails too, so the lists only
// shrink. Entries marked pending belong to the tool audit PR that
// switches that reader; it deletes them.
func TestPriceReadersUseTheirFigure(t *testing.T) {
	blendedRefReaders := map[string]string{
		"internal/pricing/":             "the engine computes and checks them",
		"internal/app/pricing_store.go": "store merges, price tiers and the cold-start bootstrap",
		// Pending: the tool audit PR named deletes the entry.
		"internal/app/market_baskets.go":       "pending: trends and baskets",
		"internal/app/market_baskets_api.go":   "pending: trends and baskets",
		"internal/app/market_beaten.go":        "pending: trading tools",
		"internal/app/appraisal.go":            "pending: appraisal and contracts",
		"internal/app/truevalue.go":            "pending: appraisal and contracts",
		"internal/app/truevalue_worker.go":     "pending: appraisal and contracts",
		"internal/app/buildplanner/payload.go": "pending: industry",
		"internal/app/piplanner/piplanner.go":  "pending: industry",
		"internal/app/profit_industry.go":      "pending: industry",
		"internal/app/profit_lp.go":            "pending: industry",
		"internal/app/profit_page.go":          "pending: industry",
		"internal/app/char_assets_values.go":   "pending: worth",
		"internal/app/char_assets_matrix.go":   "pending: worth",
		"internal/app/char_assets_panes.go":    "pending: worth",
		"internal/app/killboard.go":            "pending: worth",
		"internal/app/killfeed.go":             "pending: worth",
	}
	blendedRefQueries := map[string]string{
		"queries_pricing.sql":                       "the engine's own store",
		"ListAnyRegionMicrostructurePricesForTypes": "pending: appraisal and contracts",
		"ListMarketBasketOutsideMovers":             "pending: trends and baskets",
		"InsertMarketMoversRankedForRegion":         "pending: trends and baskets",
		"ListRankedMarketMovers":                    "pending: trends and baskets",
		"ListScannerOpportunities":                  "pending: trading tools",
		"ListTradefinderRoutes":                     "pending: trading tools",
		"ListTradefinderPendingRoutes":              "pending: trading tools",
		"ListLPRequirementPrices":                   "pending: industry",
		"RefreshLPOfferValues":                      "pending: industry",
		"RefreshLPOfferValuesForTypes":              "pending: industry",
	}

	root := filepath.Join("..", "..")
	blendedRead := regexp.MustCompile(`\.(SellRef|BuyRef)\b`)
	engineFigure := `\.(Mark|Ask|Bid|AskBest|BidBest|SellRef|BuyRef)\b`
	goTypicalFromEngine := regexp.MustCompile(`Typical\w*\s*(:|=)[^=].*` + engineFigure)
	sqlTypicalFromEngine := regexp.MustCompile(`(?i)\b\w+\.(mark|sell|buy|ask|bid|ask_best|bid_best)\b.*\bAS\s+typical_`)
	sqlBlendedColumn := regexp.MustCompile(`(?i)\b(\w+\.)?(sell|buy)\b`)
	sqlLiteral := regexp.MustCompile(`'[^']*'`)

	var problems []string
	usedReaders := map[string]bool{}
	allowedReader := func(rel string) (string, bool) {
		for k := range blendedRefReaders {
			if rel == k || (strings.HasSuffix(k, "/") && strings.HasPrefix(rel, k)) {
				return k, true
			}
		}
		return "", false
	}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/db/sqlc/") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(raw), "\n") {
			code := line
			if c := strings.Index(code, "//"); c >= 0 {
				code = code[:c]
			}
			if blendedRead.MatchString(code) {
				if k, ok := allowedReader(rel); ok {
					usedReaders[k] = true
				} else {
					problems = append(problems, rel+":"+strconv.Itoa(i+1)+": reads the blended SellRef/BuyRef; show Mark, Ask, Bid, the best orders or a walk")
				}
			}
			if _, pending := allowedReader(rel); goTypicalFromEngine.MatchString(code) && !pending {
				problems = append(problems, rel+":"+strconv.Itoa(i+1)+": puts an engine figure under a Typical name; typical is the trimmed book median only")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk sources: %v", err)
	}

	usedQueries := map[string]bool{}
	queryFiles, _ := filepath.Glob(filepath.Join(root, "internal", "db", "query", "*.sql"))
	for _, path := range queryFiles {
		file := filepath.Base(path)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		name, body, start := "", []string{}, 0
		flush := func() {
			if name == "" {
				return
			}
			text := strings.Join(body, "\n")
			pending := blendedRefQueries[file] != "" || blendedRefQueries[name] != ""
			for j, line := range body {
				if sqlTypicalFromEngine.MatchString(line) && !pending {
					problems = append(problems, file+":"+strconv.Itoa(start+j+1)+": "+name+" puts an engine figure under a typical_ name")
				}
			}
			if !strings.Contains(text, "market_item_price") || !sqlBlendedColumn.MatchString(text) {
				return
			}
			switch {
			case blendedRefQueries[file] != "":
				usedQueries[file] = true
			case blendedRefQueries[name] != "":
				usedQueries[name] = true
			default:
				problems = append(problems, file+": "+name+" reads the blended sell/buy columns of market_item_prices; select mark, ask, bid, ask_best or bid_best")
			}
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "-- name:") {
				flush()
				name, body, start = strings.Fields(line)[2], nil, i+1
				continue
			}
			if c := strings.Index(line, "--"); c >= 0 {
				line = line[:c]
			}
			body = append(body, sqlLiteral.ReplaceAllString(line, "''"))
		}
		flush()
	}

	for k, why := range blendedRefReaders {
		if !usedReaders[k] {
			problems = append(problems, "blendedRefReaders lists "+k+" ("+why+") but it no longer reads SellRef/BuyRef: delete the entry")
		}
	}
	for k, why := range blendedRefQueries {
		if !usedQueries[k] {
			problems = append(problems, "blendedRefQueries lists "+k+" ("+why+") but it no longer reads the blended columns: delete the entry")
		}
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}
