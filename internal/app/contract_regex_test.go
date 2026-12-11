package app

// The public contract search's item-regex mode: PostgreSQL ARE on the
// item type name, case-sensitive unless the pattern asks for (?i).

import (
	"context"
	"database/sql"
	"net/url"
	"strings"
	"testing"
	"time"
)

func seedContractRegexCorpus(t *testing.T, conn *sql.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	exec(`INSERT INTO sde_regions (region_id, name) VALUES (10000002, 'The Forge')`)
	exec(`INSERT INTO sde_systems (system_id, name, region_id) VALUES (30000142, 'Jita', 10000002)`)
	exec(`INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Jita IV - Moon 4 - Caldari Navy Assembly Plant', 30000142)`)
	exec(`INSERT INTO sde_types (type_id, name) VALUES (9001, 'Lif'), (9003, 'LIF'), (9002, 'Amplifier')`)

	rows := []struct {
		id, typ int64
		title   string
	}{
		{9301, 9001, "Plain Lif"},
		{9302, 9003, "Plain LIF"},
		{9303, 9002, "Plain Amplifier"},
	}
	for i, r := range rows {
		exec(`INSERT INTO pub_contracts (contract_id, region_id, type, title, price, start_location_id,
			date_issued, date_expired, items_state, first_seen, last_seen)
			VALUES ($1, 10000002, 'item_exchange', $2, 1000000, 60003760, $3, $4, 'stored', $3, $3)`,
			r.id, r.title, now.Add(-time.Hour), now.Add(7*24*time.Hour))
		exec(`INSERT INTO pub_contract_items (record_id, contract_id, type_id, quantity, is_included)
			VALUES ($1, $2, $3, 1, true)`, i+1, r.id, r.typ)
	}
}

func TestContractSearchItemRegex(t *testing.T) {
	app, conn, _ := buildCorpTestApp(t, &countingTransport{})
	seedContractRegexCorpus(t, conn)

	search := func(query string) string {
		t.Helper()
		code, body := getAnon(t, app, "/contracts/search/?"+query)
		if code != 200 {
			t.Fatalf("status %d for %s", code, query)
		}
		return body
	}

	// Plain search is an insensitive substring, so all three match by
	// "lif" (Amplifier contains it).
	body := search("q_item=lif")
	mustContain(t, "plain contract search", body, "Plain Lif", "Plain LIF", "Plain Amplifier")

	// Regex is exact and case-sensitive by default.
	body = search("item_regex=1&q_item=" + url.QueryEscape("^Lif$"))
	mustContain(t, "anchored regex", body, "Plain Lif", "Item regex", "item_regex=1")
	if strings.Contains(body, "Plain LIF") || strings.Contains(body, "Plain Amplifier") {
		t.Fatal("case-sensitive regex matched another item")
	}

	// Lowercase pattern does not match the capitalised type.
	body = search("item_regex=1&q_item=" + url.QueryEscape("^lif$"))
	mustContain(t, "case-sensitive regex", body, "No public contracts match")
	if strings.Contains(body, "Plain Lif") {
		t.Fatal("lowercase regex matched a capitalised name")
	}

	// (?i) opts into case-insensitivity, still without substring matches.
	body = search("item_regex=1&q_item=" + url.QueryEscape("(?i)^lif$"))
	mustContain(t, "inline flag regex", body, "Plain Lif", "Plain LIF")
	if strings.Contains(body, "Plain Amplifier") {
		t.Fatal("regex matched a substring instead of the exact name")
	}

	// An invalid pattern fails before the search and explains itself.
	body = search("item_regex=1&q_item=" + url.QueryEscape("["))
	mustContain(t, "invalid contract regex", body, "Invalid regular expression", "PostgreSQL")
	if strings.Contains(body, `class="cs-table"`) {
		t.Fatal("invalid regex rendered the result table")
	}
}
