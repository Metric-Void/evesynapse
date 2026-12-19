package store

import (
	"context"
	"database/sql"
	"testing"

	"evesynapse/internal/pgtest"
)

// A tier-only facility saved before the courier columns (253), the
// exact-rig step (263), the service-assumption step (264) and the
// auto-eligibility flag (266) must come forward as an estimate: legacy
// fit mode, unknown services, neutral courier values. The upgrade may
// not invent rig or service fittings the user never saved, and it must
// leave everything the user did save untouched.
func TestIndustryFacilityLegacyRowUpgrade(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var userID, facilityID int64
	const mappedStructure = int64(1045037234052)
	if err := conn.QueryRow(`INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	// A pre-courier, pre-263 row: tier-only rigs (T2/T1), a saved tax,
	// an SCI override, the default for its activity, and a
	// mapping onto a corp structure. Only columns that existed then.
	if err := conn.QueryRow(`INSERT INTO user_industry_facilities
		(user_id, name, structure_id, system_id, hull_type_id, activity,
		 me_rig, te_rig, facility_tax_pct, sci_override_pct, is_default)
		VALUES ($1, 'Legacy Refinery', $2, 30004759, 35835, 'reaction',
		        't2', 't1', 2, 3, TRUE)
		RETURNING id`, userID, mappedStructure).Scan(&facilityID); err != nil {
		t.Fatal(err)
	}
	// Rewind to that install: no courier or fit-mode columns, no rig
	// or service child tables, and the record forgets the four steps.
	if _, err := conn.Exec(`ALTER TABLE user_industry_facilities
		DROP COLUMN courier_isk, DROP COLUMN courier_m3,
		DROP COLUMN courier_jita_sell_pct, DROP COLUMN rig_fit_mode,
		DROP COLUMN service_fit_mode, DROP COLUMN eligible_for_auto;
		DROP TABLE industry_facility_services;
		DROP TABLE industry_facility_rigs;
		DELETE FROM schema_migrations WHERE version IN (253, 263, 264, 266)`); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	conn.Close()

	// The normal startup migrator must replay the forgotten steps from
	// the embedded schema, exactly like a server booting on an old box.
	conn, pool, err = Open(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen to upgrade: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	var replayed int
	if err := conn.QueryRow(`SELECT count(*) FROM schema_migrations
		WHERE (version, name) IN ((253, 'industry_reference_data'),
			(263, 'industry_exact_rigs'), (264, 'industry_service_assumptions'),
			(266, 'industry_facility_auto_eligibility'))`).Scan(&replayed); err != nil {
		t.Fatal(err)
	}
	if replayed != 4 {
		t.Fatalf("replayed %d of the 4 forgotten steps", replayed)
	}

	var (
		storedUser, systemID, hullID   int64
		activity                       string
		taxPct                         float64
		meRig, teRig                   string
		isDefault                      bool
		structureID                    sql.NullInt64
		sciOverride                    sql.NullFloat64
		courierISK, courierM3, jitaPct float64
		rigMode, serviceMode           string
		eligible                       bool
	)
	err = conn.QueryRow(`SELECT user_id, system_id, hull_type_id, activity, me_rig, te_rig, is_default, structure_id,
			facility_tax_pct, sci_override_pct,
			courier_isk, courier_m3, courier_jita_sell_pct,
			rig_fit_mode, service_fit_mode, eligible_for_auto
		FROM user_industry_facilities WHERE id = $1`, facilityID).Scan(
		&storedUser, &systemID, &hullID, &activity, &meRig, &teRig, &isDefault, &structureID,
		&taxPct, &sciOverride,
		&courierISK, &courierM3, &jitaPct,
		&rigMode, &serviceMode, &eligible)
	if err != nil {
		t.Fatal(err)
	}
	if rigMode != "legacy" || serviceMode != "unknown" {
		t.Errorf("tier-only row upgraded to rig_fit_mode %q service_fit_mode %q, want legacy/unknown", rigMode, serviceMode)
	}
	if courierISK != 0 || courierM3 != 1 || jitaPct != 0 {
		t.Errorf("courier values are not neutral: isk %v m3 %v jita sell pct %v, want 0 1 0", courierISK, courierM3, jitaPct)
	}
	if !eligible {
		t.Error("existing facility was made ineligible for automatic selection by the upgrade")
	}
	if systemID != 30004759 || hullID != 35835 || activity != "reaction" {
		t.Errorf("refinery identity changed: system %d hull %d activity %q", systemID, hullID, activity)
	}
	if storedUser != userID || meRig != "t2" || teRig != "t1" || !isDefault ||
		structureID.Int64 != mappedStructure || !structureID.Valid ||
		taxPct != 2 || !sciOverride.Valid || sciOverride.Float64 != 3 {
		t.Errorf("saved values changed: user %d (want %d) rigs %s/%s default %t structure %v tax %v sci %v",
			storedUser, userID, meRig, teRig, isDefault, structureID, taxPct, sciOverride)
	}

	// The new child tables exist but stay empty: a tier-only row is an
	// estimate, and exact fittings cannot be reconstructed from it.
	var rigs, services int
	if err := conn.QueryRow(`SELECT
		(SELECT count(*) FROM industry_facility_rigs WHERE facility_id = $1),
		(SELECT count(*) FROM industry_facility_services WHERE facility_id = $1)`,
		facilityID).Scan(&rigs, &services); err != nil {
		t.Fatal(err)
	}
	if rigs != 0 || services != 0 {
		t.Errorf("upgrade fabricated %d rig and %d service rows for the legacy facility", rigs, services)
	}
}
