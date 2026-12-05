package piplanner_test

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/app/piplanner"
	"evesynapse/internal/apptest"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pgtest"
	"evesynapse/internal/piplan"
	"evesynapse/internal/store"
)

func TestMain(m *testing.M) {
	os.Exit(pgtest.TestMainWithTemplate(m, func(dsn string) error {
		conn, pool, err := store.Open(context.Background(), dsn)
		if err != nil {
			return err
		}
		conn.Close()
		pool.Close()
		return nil
	}))
}

// TestPIPlannerRendersChain: the PI Planner page renders the full
// simulator from local data (no outbound calls), with the chain
// map, requirements and the colony planner's goal form for a P2
// pick, and pre-fills planet types from the character's colonies.
func TestPIPlannerRendersChain(t *testing.T) {
	transport := &apptest.CountingTransport{}
	rig := apptest.Build(t, transport)
	q := rig.Queries()
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	apptest.SeedCharacter(t, q, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	// Colonies on Gas + Storm: Coolant (Water+Electrolytes) needs
	// Aqueous Liquids + Ionic Solutions, both on Gas, covered.
	apptest.SeedSnapshot(t, q, apptest.FixtureCharA, esi.SnapPlanets, esi.Colonies{
		{PlanetID: 401, SolarSystemID: 30000142, PlanetType: "gas", UpgradeLevel: 5, NumPins: 10},
		{PlanetID: 402, SolarSystemID: 30000142, PlanetType: "storm", UpgradeLevel: 5, NumPins: 8},
	})
	cookie := apptest.SessionCookie(t, rig, user.ID, apptest.FixtureCharA, "Fixture Ceo")

	code, body := apptest.GetPage(t, rig, cookie, "/industry/pi/?product=Coolant&amount=240")
	if code != http.StatusOK {
		t.Fatalf("pi planner: status %d", code)
	}
	apptest.MustContain(t, "/industry/pi/", body,
		"PI Planner",
		"Production map",
		"Coolant",
		"Colony plan",
		`id="pi-goal"`,
		"Covered",
		// The live-coverage hooks pi.js drives: the verdict
		// element's id and each raw's planet sources.
		`id="pi-coverage"`,
		`data-pi-planets="Gas"`,
	)
	if got := transport.Calls.Load(); got != 0 {
		t.Fatalf("handler made %d outbound calls, want 0", got)
	}

	// Uncovered pick with explicit planets reports the gap.
	code, body = apptest.GetPage(t, rig, cookie, "/industry/pi/?product=Coolant&planets=Lava")
	if code != http.StatusOK {
		t.Fatalf("pi planner uncovered: status %d", code)
	}
	apptest.MustContain(t, "/industry/pi/ uncovered", body, "Not covered", "Missing:")

	// A product just picked (cover=1) ticks the planet types it
	// needs, whatever was ticked before and whatever is owned.
	code, body = apptest.GetPage(t, rig, cookie, "/industry/pi/?product=Coolant&planets=Lava&cover=1")
	if code != http.StatusOK {
		t.Fatalf("pi planner cover: status %d", code)
	}
	for _, p := range piplan.PlanetTypes {
		want := false
		for _, m := range piplan.MinimalPlanets("Coolant") {
			want = want || m == p
		}
		box := `name="planets" value="` + p + `" checked`
		if got := strings.Contains(body, box); got != want {
			t.Errorf("cover=1: %s ticked = %v, want %v (Coolant needs %v)", p, got, want, piplan.MinimalPlanets("Coolant"))
		}
	}
	apptest.MustContain(t, "/industry/pi/ cover", body, "Covered", `id="pi-wrap"`,
		// Every chain input names where it is made: the target's
		// factory line, and a raw's or P1's ticked planet type.
		`<small class="pi-on">factory on any planet</small>`,
		`<small class="pi-on">on `+piplan.MinimalPlanets("Coolant")[0],
		// Planet types that could supply the chain stay marked.
		`can-supply" data-pi-node="`)
}

// TestPIPlannerDefaults: bare /industry/pi/ opens on the default
// P4 target with a complete plan (no character required beyond login).
func TestPIPlannerDefaults(t *testing.T) {
	transport := &apptest.CountingTransport{}
	rig := apptest.Build(t, transport)
	q := rig.Queries()
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	apptest.SeedCharacter(t, q, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	cookie := apptest.SessionCookie(t, rig, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	code, body := apptest.GetPage(t, rig, cookie, "/industry/pi/")
	if code != http.StatusOK {
		t.Fatalf("pi planner default: status %d", code)
	}
	apptest.MustContain(t, "/industry/pi/ default", body, "Broadcast Node", "Wetware Mainframe", "High-Tech")
}

// TestPIPlannerVolumesComeFromTheSDE: the page takes each
// commodity's volume from the imported SDE, and the engine's
// built-in figure only where the SDE has none.
func TestPIPlannerVolumesComeFromTheSDE(t *testing.T) {
	transport := &apptest.CountingTransport{}
	rig := apptest.Build(t, transport)
	conn, q := rig.DB(), rig.Queries()
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	apptest.SeedCharacter(t, q, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	// An SDE in which Coolant takes 2 m3 a unit, unlike the built-in 0.75.
	for _, stmt := range []string{
		`INSERT INTO sde_types (type_id, name) VALUES (9832, 'Coolant') ON CONFLICT (type_id) DO UPDATE SET name = excluded.name`,
		`INSERT INTO sde_type_physics (type_id, mass, volume, capacity) VALUES (9832, 0, 2, 0)
			ON CONFLICT (type_id) DO UPDATE SET volume = excluded.volume`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed SDE: %v", err)
		}
	}
	volumes := piplanner.VolumesByName(ctx, rig.Deps())
	if volumes["Coolant"] != 2 {
		t.Fatalf("Coolant volume from the SDE = %v, want 2", volumes["Coolant"])
	}
	if _, ok := volumes["Water"]; ok {
		t.Fatalf("a commodity the SDE does not carry got a volume: %v", volumes["Water"])
	}
	cookie := apptest.SessionCookie(t, rig, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	code, body := apptest.GetPage(t, rig, cookie, "/industry/pi/?product=Coolant&amount=240")
	if code != http.StatusOK {
		t.Fatalf("pi planner: status %d", code)
	}
	// 240 Coolant at the SDE's 2 m3; 1,920 Water at the built-in 0.19.
	apptest.MustContain(t, "/industry/pi/", body, "480.0 m³", "364.8 m³")
}

// TestPIPlannerPricesInTheHouseOrder: a PI commodity prices at The
// Forge's swept typical sell, never at the guide's average, and the
// strip says where the prices come from and how fresh they are.
func TestPIPlannerPricesInTheHouseOrder(t *testing.T) {
	transport := &apptest.CountingTransport{}
	rig := apptest.Build(t, transport)
	conn, q := rig.DB(), rig.Queries()
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	apptest.SeedCharacter(t, q, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_types (type_id, name) VALUES (9832, 'Coolant') ON CONFLICT (type_id) DO UPDATE SET name = excluded.name`); err != nil {
		t.Fatalf("seed SDE: %v", err)
	}
	// The guide's average says 9,999; the Forge sweep says 7,777.
	if err := q.UpsertGuidePrice(ctx, db.UpsertGuidePriceParams{TypeID: 9832, AdjustedPrice: 9999, AveragePrice: 9999}); err != nil {
		t.Fatalf("seed guide price: %v", err)
	}
	if err := q.UpsertGuidePricesMeta(ctx, db.UpsertGuidePricesMetaParams{FetchedAt: time.Now().UTC(), CachedUntil: time.Now().Add(24 * time.Hour).UTC()}); err != nil {
		t.Fatalf("seed guide meta: %v", err)
	}
	cookie := apptest.SessionCookie(t, rig, user.ID, apptest.FixtureCharA, "Fixture Ceo")
	_, body := apptest.GetPage(t, rig, cookie, "/industry/pi/?product=Coolant&amount=10")
	if strings.Contains(body, "9,999") {
		t.Error("PI planner priced Coolant at the guide's average")
	}
	apptest.MustContain(t, "/industry/pi/ guide only", body, "No prices yet")

	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
		RegionID: 10000002, TypeID: 9832, BestSell: 7777, TypicalSell: 7777, SellOrders: 5, SellVolume: 1000,
		UpdatedAt: time.Now().Add(-12 * time.Minute),
	}); err != nil {
		t.Fatalf("seed forge stat: %v", err)
	}
	// The engine's row the Forge sweep writes beside the stats row: a
	// stats row alone is no price.
	if _, err := conn.ExecContext(ctx, `INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
		h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
		ask_best, bid_best, ask, bid)
		VALUES (10000002, 9832, 0, 7777, 7777, 0, 7777, 7777, 0, 7777, 0.5, 0.5, 0.5, 5, 0, 100, 'medium', 'region_microstructure', $1, 7777, 0, 7777, 0)`,
		time.Now().Add(-12*time.Minute)); err != nil {
		t.Fatalf("seed forge engine price: %v", err)
	}
	code, body := apptest.GetPage(t, rig, cookie, "/industry/pi/?product=Coolant&amount=10")
	if code != http.StatusOK {
		t.Fatalf("pi planner: status %d", code)
	}
	apptest.MustContain(t, "/industry/pi/ forge", body, "7,777", "Prices from The Forge, updated 12 minutes ago")
	if strings.Contains(body, "9,999") {
		t.Error("PI planner priced Coolant at the guide's average with a Forge price on file")
	}
}
