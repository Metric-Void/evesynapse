package app

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func loadPIFeesForTest(t *testing.T, app *Application, userID int64) pipeline.PIFees {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	fees, err := pipeline.LoadPIFees(ctx, tx, userID)
	if err != nil {
		t.Fatalf("load PI fees for user %d: %v", userID, err)
	}
	return fees
}

func TestIndustryStructurePIFeesSaveAndLoad(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := sessionCookie(t, app, owner.ID, 0, "")
	otherCookie := sessionCookie(t, app, other.ID, 0, "")

	// A missing row yields zero fees with a 1 m³ denominator in both the view
	// and the shared loader.
	defaults := pipeline.PIFees{CourierM3: 1}
	if got := loadPIFeesForTest(t, app, owner.ID); got != defaults {
		t.Fatalf("default PI fees = %+v, want %+v", got, defaults)
	}
	if view := app.buildIndustryStructuresView(ctx, owner.ID, url.Values{}); view.PIFees != defaults {
		t.Fatalf("default view PI fees = %+v, want %+v", view.PIFees, defaults)
	}

	// Save valid settings through the real router.
	form := url.Values{
		"customs_pct": {"10.5"},
		"courier_isk": {"500"},
		"courier_m3":  {"100"},
		"courier_pct": {"2.25"},
	}
	if code, body := postForm(t, app, ownerCookie, "/industry/structures/pi-fees", form); code != http.StatusSeeOther {
		t.Fatalf("save PI fees status %d %s", code, body)
	}
	want := pipeline.PIFees{CustomsPct: 10.5, CourierISK: 500, CourierM3: 100, CourierPct: 2.25}
	if got := loadPIFeesForTest(t, app, owner.ID); got != want {
		t.Fatalf("saved PI fees = %+v, want %+v", got, want)
	}
	if view := app.buildIndustryStructuresView(ctx, owner.ID, url.Values{}); view.PIFees != want {
		t.Fatalf("reloaded view PI fees = %+v, want %+v", view.PIFees, want)
	}
	if code, body := getPage(t, app, ownerCookie, "/industry/structures/"); code != http.StatusOK ||
		!strings.Contains(body, `name="customs_pct"`) || !strings.Contains(body, `value="10.5"`) ||
		!strings.Contains(body, `name="courier_isk"`) || !strings.Contains(body, `value="500"`) ||
		!strings.Contains(body, `name="courier_m3"`) || !strings.Contains(body, `value="100"`) ||
		!strings.Contains(body, `name="courier_pct"`) || !strings.Contains(body, `value="2.25"`) {
		t.Fatalf("PI fees form did not render saved values: status %d %s", code, body)
	}

	// Another account has independent defaults and its own row.
	if got := loadPIFeesForTest(t, app, other.ID); got != defaults {
		t.Fatalf("other account inherited PI fees: %+v", got)
	}
	otherForm := url.Values{
		"customs_pct": {"1"},
		"courier_isk": {"2"},
		"courier_m3":  {"3"},
		"courier_pct": {"4"},
	}
	if code, body := postForm(t, app, otherCookie, "/industry/structures/pi-fees", otherForm); code != http.StatusSeeOther {
		t.Fatalf("other save PI fees status %d %s", code, body)
	}
	if got := loadPIFeesForTest(t, app, other.ID); got != (pipeline.PIFees{CustomsPct: 1, CourierISK: 2, CourierM3: 3, CourierPct: 4}) {
		t.Fatalf("other saved PI fees = %+v", got)
	}
	if got := loadPIFeesForTest(t, app, owner.ID); got != want {
		t.Fatalf("other account save changed owner PI fees: %+v", got)
	}

	// Updating overwrites the owner's row in place.
	update := url.Values{
		"customs_pct": {"100"},
		"courier_isk": {"0"},
		"courier_m3":  {"0.000001"},
		"courier_pct": {"0"},
	}
	if code, body := postForm(t, app, ownerCookie, "/industry/structures/pi-fees", update); code != http.StatusSeeOther {
		t.Fatalf("update PI fees status %d %s", code, body)
	}
	updated := pipeline.PIFees{CustomsPct: 100, CourierISK: 0, CourierM3: 0.000001, CourierPct: 0}
	if got := loadPIFeesForTest(t, app, owner.ID); got != updated {
		t.Fatalf("updated PI fees = %+v, want %+v", got, updated)
	}

	// Blank fields keep the documented default assumptions.
	blank := url.Values{"customs_pct": {""}, "courier_isk": {""}, "courier_m3": {""}, "courier_pct": {""}}
	if code, body := postForm(t, app, ownerCookie, "/industry/structures/pi-fees", blank); code != http.StatusSeeOther {
		t.Fatalf("blank PI fees status %d %s", code, body)
	}
	if got := loadPIFeesForTest(t, app, owner.ID); got != defaults {
		t.Fatalf("blank PI fees = %+v, want %+v", got, defaults)
	}
	if code, body := postForm(t, app, ownerCookie, "/industry/structures/pi-fees", form); code != http.StatusSeeOther {
		t.Fatalf("restore PI fees status %d %s", code, body)
	}
}

func TestIndustryStructurePIFeesValidationAndAuth(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")

	base := url.Values{
		"customs_pct": {"5"},
		"courier_isk": {"100"},
		"courier_m3":  {"10"},
		"courier_pct": {"1"},
	}
	if code, body := postForm(t, app, cookie, "/industry/structures/pi-fees", base); code != http.StatusSeeOther {
		t.Fatalf("seed PI fees status %d %s", code, body)
	}
	valid := pipeline.PIFees{CustomsPct: 5, CourierISK: 100, CourierM3: 10, CourierPct: 1}

	for _, tc := range []struct {
		name  string
		field string
		value string
	}{
		{"negative customs", "customs_pct", "-1"},
		{"customs above 100", "customs_pct", "100.01"},
		{"infinite customs", "customs_pct", "+Inf"},
		{"negative infinite customs", "customs_pct", "-Inf"},
		{"NaN customs", "customs_pct", "NaN"},
		{"not a number customs", "customs_pct", "abc"},
		{"negative courier ISK", "courier_isk", "-1"},
		{"infinite courier ISK", "courier_isk", "+Inf"},
		{"NaN courier ISK", "courier_isk", "NaN"},
		{"zero courier volume", "courier_m3", "0"},
		{"negative courier volume", "courier_m3", "-1"},
		{"infinite courier volume", "courier_m3", "+Inf"},
		{"NaN courier volume", "courier_m3", "NaN"},
		{"negative courier percent", "courier_pct", "-1"},
		{"infinite courier percent", "courier_pct", "+Inf"},
		{"NaN courier percent", "courier_pct", "NaN"},
	} {
		invalid := url.Values{}
		for k, v := range base {
			invalid[k] = append([]string(nil), v...)
		}
		invalid.Set(tc.field, tc.value)
		if code, body := postForm(t, app, cookie, "/industry/structures/pi-fees", invalid); code != http.StatusSeeOther {
			t.Errorf("%s status %d %s", tc.name, code, body)
		}
		if got := loadPIFeesForTest(t, app, user.ID); got != valid {
			t.Errorf("%s overwrote saved PI fees: %+v", tc.name, got)
		}
	}

	// A submitted boundary value must remain finite and persisted exactly.
	if code, body := postForm(t, app, cookie, "/industry/structures/pi-fees", url.Values{
		"customs_pct": {"0"},
		"courier_isk": {"0"},
		"courier_m3":  {"0.000001"},
		"courier_pct": {"0"},
	}); code != http.StatusSeeOther {
		t.Fatalf("zero-boundary PI fees status %d %s", code, body)
	}
	if got := loadPIFeesForTest(t, app, user.ID); got.CustomsPct != 0 || got.CourierISK != 0 ||
		math.Abs(got.CourierM3-0.000001) > 1e-12 || got.CourierPct != 0 {
		t.Fatalf("zero-boundary PI fees = %+v", got)
	}

	// POST is auth-protected and unauthenticated callers change nothing.
	before := loadPIFeesForTest(t, app, user.ID)
	req := httptest.NewRequest(http.MethodPost, "/industry/structures/pi-fees", strings.NewReader(base.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("unauthenticated PI fees POST = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := loadPIFeesForTest(t, app, user.ID); got != before {
		t.Fatalf("unauthenticated POST changed PI fees: %+v", got)
	}
}

func TestPipelineLoadPIFeesInvalidOwner(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := pipeline.LoadPIFees(ctx, tx, 0); err == nil {
		t.Fatal("LoadPIFees accepted a zero owner")
	}
	if err := pipeline.SavePIFees(ctx, tx, 0, pipeline.PIFees{CourierM3: 1}); err == nil {
		t.Fatal("SavePIFees accepted a zero owner")
	}
}
