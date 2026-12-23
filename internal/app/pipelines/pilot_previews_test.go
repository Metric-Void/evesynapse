package pipelines

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func pilotTestUser(t *testing.T, tx pgx.Tx) int64 {
	t.Helper()
	var id int64
	if err := tx.QueryRow(context.Background(), `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("create pilot preview user: %v", err)
	}
	return id
}

func pilotTestSkills(levels map[int64]int) string {
	skills := esi.Skills{TotalSP: 1}
	for id, level := range levels {
		skills.Skills = append(skills.Skills, esi.Skill{SkillID: id, ActiveSkillLevel: level, TrainedSkillLevel: level})
	}
	raw, _ := json.Marshal(skills)
	return string(raw)
}

func pilotTestJobs(jobs esi.IndustryJobs) string {
	raw, _ := json.Marshal(jobs)
	return string(raw)
}

func seedPilotPreviewCharacter(t *testing.T, tx pgx.Tx, userID, characterID int64, name, linkState, scopes string, skills, jobs *string) {
	t.Helper()
	ctx := context.Background()
	if _, err := tx.Exec(ctx, `INSERT INTO characters(character_id,user_id,name,link_state,scopes)
		VALUES($1,$2,$3,$4,$5)`, characterID, userID, name, linkState, scopes); err != nil {
		t.Fatalf("seed preview character %d: %v", characterID, err)
	}
	if skills != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO character_snapshots(character_id,kind,payload,fetched_at)
			VALUES($1,$2,$3,now())`, characterID, esi.SnapSkills, *skills); err != nil {
			t.Fatalf("seed preview skills %d: %v", characterID, err)
		}
	}
	if jobs != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO character_snapshots(character_id,kind,payload,fetched_at)
			VALUES($1,$2,$3,now())`, characterID, esi.SnapIndustryJobs, *jobs); err != nil {
			t.Fatalf("seed preview jobs %d: %v", characterID, err)
		}
	}
}

func seedPilotPreviewSDE(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx := context.Background()
	_, err := tx.Exec(ctx, `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(268,'Production',18),(270,'Science',16),(997,'Ancient Relics',2),(1304,'Decryptors',1)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(3380,'Industry',268,1),(3388,'Advanced Industry',268,1),(45746,'Reactions',268,1),
		(3387,'Mass Production',268,1),(24625,'Advanced Mass Production',268,1),
		(3406,'Laboratory Operation',268,1),(24624,'Advanced Laboratory Operation',268,1),
		(45748,'Mass Reactions',268,1),(45749,'Advanced Mass Reactions',268,1),
		(3402,'Science',270,1),(3395,'Advanced Small Ship Construction',270,1),
		(11441,'Plasma Physics',270,1),(11445,'Minmatar Starship Engineering',270,1),
		(11452,'Mechanical Engineering',270,1),(21791,'Minmatar Encryption Methods',270,1),
		(3408,'Sleeper Encryption Methods',270,1),(30788,'Propulsion Subsystem Technology',270,1),
		(22242,'Capital Ship Construction',268,1),(34201,'Parity Decryptor',1304,1),
		(11400,'Jaguar',324,1),(11401,'Jaguar Blueprint',1,1),
		(93001,'Reaction Product',1,1),(93002,'No Requirement Product',1,1),
		(93003,'Missing Activity Product',1,1),(93004,'Raw Reaction Product',1,1),
		(93005,'Covered Product',1,1),(29984,'Tengu',6,1),(29985,'Tengu Blueprint',1,1),
		(30752,'Intact Hull Section',997,1),(587,'Rifter',25,1),(691,'Rifter Blueprint',1,1)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		(11401,11400,1,120000,false),(46207,93001,1,10800,true),(11402,93002,1,600,false),
		(46299,93004,1,1000,true),(11405,93005,1,2000,false),(29985,29984,1,300000,false),
		(691,587,1,6000,false)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprint_activities(blueprint_type_id,activity,time) VALUES
		(11401,'manufacturing',120000),(46207,'reaction',10800),(11402,'manufacturing',600),
		(46299,'reaction',1000),(11405,'manufacturing',2000),(29985,'manufacturing',300000),
		(691,'invention',63900),(11401,'invention',63900),(30752,'invention',3600)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprint_activity_skills(blueprint_type_id,activity,skill_type_id,level) VALUES
		(11401,'manufacturing',3380,5),(11401,'manufacturing',3395,1),
		(11401,'manufacturing',11445,1),(11401,'manufacturing',11452,1),
		(46207,'reaction',45746,3),(46299,'reaction',45746,1),
		(691,'invention',11445,1),(691,'invention',11452,1),(691,'invention',21791,1),
		(30752,'invention',3408,1),(30752,'invention',11441,1),(30752,'invention',11452,1)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(3395,1982,-1),(11445,1982,-1),(11452,1982,-1),(11441,1982,-1),
		(34201,1112,1.5)
		ON CONFLICT DO NOTHING;`)
	if err != nil {
		t.Fatalf("seed pilot preview SDE: %v", err)
	}
}

func pilotPreviewProjection() *pipeline.JobProjection {
	line := func(stepKey string, seconds int64) pipeline.GrossLine {
		return pipeline.GrossLine{StepKey: stepKey, ProductID: 1, Runs: 1, Output: 1, Seconds: seconds}
	}
	step := func(key string, productID, recipeID int64, kind string) pipeline.Step {
		return pipeline.Step{Key: key, ProductID: productID, RecipeID: recipeID, Kind: kind, Runs: 1, Output: 1}
	}
	raw := &pipeline.UnrefinedBatch{}
	grossSteps := []pipeline.Step{
		step("target:1", 11400, 11401, "blueprint"),
		step("target:2", 93001, 46207, "reaction"),
		step("target:3", 93002, 11402, "blueprint"),
		step("target:4", 93003, 99999, "blueprint"),
		{Key: "target:5", ProductID: 93004, RecipeID: 46299, Kind: "blueprint", Runs: 1, Output: 1, Unrefined: raw},
		step("target:6", 93005, 11405, "blueprint"),
		step("target:7", 93002, 11402, "planetary"),
	}
	liveSteps := append([]pipeline.Step(nil), grossSteps...)
	return &pipeline.JobProjection{
		Gross: pipeline.Layout{
			Steps: grossSteps,
			Lines: []pipeline.GrossLine{
				line("target:1", 120000), line("target:1", 60000),
				line("target:2", 10800), line("target:3", 600),
				line("target:5", 1000), line("target:6", 2000),
			},
			Science: []pipeline.ScienceRequirement{
				{
					StepKey: "target:1", Mode: "invent", ProductID: 11400, RecipeID: 11401,
					OriginID: 691, DecryptorID: 34201,
					BaseProbability: 0.26, Probability: 0.39, ProbabilityMultiplier: 1.5,
					InventionSeconds: 255600, CopySeconds: 120,
				},
				{
					StepKey: "target:3", Mode: "invent", ProductID: 29984, RecipeID: 29985,
					OriginID: 30752, DecryptorID: 0, Relic: true,
					BaseProbability: 0.26, Probability: 0.26, ProbabilityMultiplier: 1,
					InventionSeconds: 7200,
				},
			},
		},
		Live: pipeline.Layout{
			Steps: liveSteps,
			Lines: []pipeline.GrossLine{
				line("target:1", 100000),
				line("target:2", 10800), line("target:3", 600),
				line("target:5", 1000),
			},
		},
		Steps: map[string]pipeline.StepProjection{
			"target:1": {StepKey: "target:1", Live: pipeline.StepSupplyQuantities{Runs: 10}},
			"target:2": {StepKey: "target:2", Live: pipeline.StepSupplyQuantities{Runs: 10}},
			"target:3": {StepKey: "target:3", Live: pipeline.StepSupplyQuantities{Runs: 1}},
			"target:4": {StepKey: "target:4", Live: pipeline.StepSupplyQuantities{Runs: 1}},
			"target:5": {StepKey: "target:5", Live: pipeline.StepSupplyQuantities{Runs: 4}},
			"target:6": {StepKey: "target:6", Live: pipeline.StepSupplyQuantities{Runs: 0}},
		},
	}
}

func TestPilotSortPreviewRowsDurationAscendingThenSlotsDescending(t *testing.T) {
	rows := []pilotPreviewRow{
		{Name: "UnknownDuration", Slots: "slots unknown"},
		{Name: "Slow", Duration: "2 h", durationSeconds: 7200, durationKnown: true, freeSlots: 9, slotsKnown: true},
		{Name: "FastFew", Duration: "1 h", durationSeconds: 3600, durationKnown: true, freeSlots: 1, slotsKnown: true},
		{Name: "FastMany", Duration: "1 h", durationSeconds: 3600, durationKnown: true, freeSlots: 4, slotsKnown: true},
		{Name: "FastUnknownSlots", Duration: "1 h", durationSeconds: 3600, durationKnown: true},
	}
	pilotSortPreviewRows(rows)
	var got []string
	for _, row := range rows {
		got = append(got, row.Name)
	}
	want := "FastMany,FastFew,FastUnknownSlots,Slow,UnknownDuration"
	if strings.Join(got, ",") != want {
		t.Fatalf("sorted pilot order = %q, want %q", strings.Join(got, ","), want)
	}
}

func TestLoadPilotPreviewsProductionReactionsAndAuthorization(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	seedPilotPreviewSDE(t, tx)
	user := pilotTestUser(t, tx)
	otherUser := pilotTestUser(t, tx)

	allScopes := pilotScopeSkills + " " + pilotScopeJobs
	adaSkills := pilotTestSkills(map[int64]int{
		3380: 5, 3388: 4, 3395: 4, 11445: 3, 11452: 5, 11441: 5, 21791: 5, 3408: 4, 30788: 4,
		3387: 5, 24625: 4, 3406: 3, 24624: 2, 45748: 5, 45749: 4, 45746: 5, 3402: 5,
	})
	boSkills := pilotTestSkills(map[int64]int{
		3380: 5, 3388: 5, 3395: 1, 11445: 1, 11452: 1, 11441: 1, 21791: 4, 3408: 1, 30788: 1,
		45746: 5,
	})
	weakSkills := pilotTestSkills(map[int64]int{3380: 5})
	adaJobs := pilotTestJobs(esi.IndustryJobs{
		{JobID: 101, InstallerID: 81000001, ActivityID: 1, Status: "active"},
		{JobID: 101, InstallerID: 81000001, ActivityID: 1, Status: "active"}, // dedup
		{JobID: 102, InstallerID: 81000001, ActivityID: 1, Status: "ready"},
		{JobID: 103, InstallerID: 81000001, ActivityID: 1, Status: "paused"},
		{JobID: 104, InstallerID: 81000001, ActivityID: 1, Status: "delivered"},
		{JobID: 105, InstallerID: 81000001, ActivityID: 9, Status: "active"},
		{JobID: 106, InstallerID: 81000001, ActivityID: 11, Status: "ready"},
		{JobID: 107, InstallerID: 81000001, ActivityID: 8, Status: "active"},
		{JobID: 108, InstallerID: 81000001, ActivityID: 4, Status: "ready"},
		{JobID: 109, InstallerID: 81000001, ActivityID: 5, Status: "delivered"},
	})
	emptyJobs := pilotTestJobs(esi.IndustryJobs{})

	seedPilotPreviewCharacter(t, tx, user, 81000001, "Ada", "ok", allScopes, &adaSkills, &adaJobs)
	seedPilotPreviewCharacter(t, tx, user, 81000002, "Bo", "ok", allScopes, &boSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 81000003, "MissingSkills", "ok", allScopes, nil, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 81000004, "MissingJobs", "ok", allScopes, &boSkills, nil)
	seedPilotPreviewCharacter(t, tx, user, 81000005, "Weak", "ok", allScopes, &weakSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 81000006, "Revoked", "token_dead", allScopes, &adaSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 81000007, "MissingJobsScope", "ok", pilotScopeSkills, &boSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 81000008, "RefusedSkills", "ok", allScopes, &boSkills, &emptyJobs)
	if _, err := tx.Exec(ctx, `INSERT INTO snapshot_fetch_state(character_id,kind,state,detail,attempted_at)
		VALUES(81000008,'skills','error','ESI refused (401): sign in again',now())`); err != nil {
		t.Fatal(err)
	}
	seedPilotPreviewCharacter(t, tx, otherUser, 81000009, "OtherUser", "ok", allScopes, &adaSkills, &emptyJobs)

	projection := pilotPreviewProjection()
	previews, err := loadPilotPreviews(ctx, tx, user, projection, 0.85)
	if err != nil {
		t.Fatal(err)
	}
	// Planetary steps have no industry slot/time preview.
	if _, ok := previews["target:7"]; ok {
		t.Fatal("planetary step unexpectedly has a pilot preview")
	}

	mfg := previews["target:1"]
	if len(mfg.Pilots) != 4 {
		t.Fatalf("manufacturing qualified pilots = %+v, want Ada, Bo, MissingJobs, MissingJobsScope", mfg.Pilots)
	}
	if mfg.Pilots[0].Name != "Ada" || mfg.Pilots[0].Duration != "17 h 17 m" ||
		mfg.Pilots[0].Slots != "7 slots free" || mfg.Pilots[0].Chance != "" {
		t.Fatalf("Ada manufacturing preview = %+v", mfg.Pilots[0])
	}
	if mfg.Pilots[1].Name != "Bo" || mfg.Pilots[1].Duration != "18 h 19 m" || mfg.Pilots[1].Slots != "1 slot free" {
		t.Fatalf("Bo manufacturing preview = %+v", mfg.Pilots[1])
	}
	if mfg.Pilots[2].Name != "MissingJobs" || mfg.Pilots[2].Duration != "18 h 19 m" || mfg.Pilots[2].Slots != "slots unknown" {
		t.Fatalf("MissingJobs preview = %+v", mfg.Pilots[2])
	}
	if mfg.Pilots[3].Name != "MissingJobsScope" || mfg.Pilots[3].Slots != "slots unknown" {
		t.Fatalf("MissingJobsScope preview = %+v", mfg.Pilots[3])
	}
	// Manufacturing time previews sort shortest duration first, then the most
	// relevant free slots, after a known slot feed beats an unknown one.
	names := func(rows []pilotPreviewRow) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.Name)
		}
		return out
	}
	if got := strings.Join(names(mfg.Pilots), ","); got != "Ada,Bo,MissingJobs,MissingJobsScope" {
		t.Fatalf("manufacturing pilot order = %q", got)
	}
	for _, row := range mfg.Pilots {
		if row.Slots != "slots unknown" && !strings.HasSuffix(row.Slots, "slots free") && !strings.HasSuffix(row.Slots, "slot free") {
			t.Fatalf("manufacturing preview slot text is not a free-slot count: %+v", row)
		}
		if strings.Contains(row.Slots, "research") || strings.Contains(row.Slots, "reactions") {
			t.Fatalf("manufacturing preview includes irrelevant slots: %+v", row)
		}
	}
	for _, want := range []string{
		"4 linked pilots qualify.",
		"Skill access failed. Check character authorization and refresh skills. Affected pilots: RefusedSkills.",
		"Skills are unavailable for MissingSkills, so eligibility is unknown.",
		"Jobs scope is not granted for MissingJobsScope. Relink the character to restore jobs.",
		"Jobs data is unavailable for MissingJobs, so remaining slots are unknown.",
	} {
		if !strings.Contains(mfg.Note, want) {
			t.Fatalf("manufacturing note %q missing %q", mfg.Note, want)
		}
	}
	for _, secret := range []string{"Revoked", "OtherUser", "Weak"} {
		if strings.Contains(mfg.Note, secret) {
			t.Fatalf("manufacturing note leaked %q: %q", secret, mfg.Note)
		}
		for _, row := range mfg.Pilots {
			if row.Name == secret {
				t.Fatalf("unauthorized/ineligible pilot %q leaked in preview", secret)
			}
		}
	}

	reaction := previews["target:2"]
	if len(reaction.Pilots) < 2 || reaction.Pilots[0].Name != "Ada" ||
		reaction.Pilots[0].Duration != "2 h 24 m" ||
		reaction.Pilots[0].Slots != "8 slots free" {
		t.Fatalf("reaction preview = %+v", reaction)
	}
	if reaction.Pilots[1].Name != "Bo" || reaction.Pilots[1].Duration != "2 h 24 m" ||
		reaction.Pilots[1].Slots != "1 slot free" {
		t.Fatalf("Bo reaction preview = %+v", reaction.Pilots[1])
	}
	for _, row := range reaction.Pilots {
		if strings.Contains(row.Slots, "manufacturing") || strings.Contains(row.Slots, "research") {
			t.Fatalf("reaction preview includes irrelevant slots: %+v", row)
		}
	}

	raw := previews["target:5"]
	if len(raw.Pilots) == 0 || raw.Pilots[0].Name != "Ada" || raw.Pilots[0].Duration != "13 m 20 s" {
		t.Fatalf("raw reaction preview = %+v", raw)
	}

	unsupported := previews["target:4"]
	if len(unsupported.Pilots) != 0 || !strings.Contains(unsupported.Note, "Skill requirements are unavailable") {
		t.Fatalf("missing activity preview = %+v", unsupported)
	}

	covered := previews["target:6"]
	if len(covered.Pilots) == 0 || covered.Pilots[0].Name != "Bo" || covered.Pilots[0].Duration != "22 m 40 s" ||
		!strings.Contains(covered.Note, "Covered by selected stock or incoming output; duration uses the gross split.") {
		t.Fatalf("covered step preview = %+v", covered)
	}
	if got := strings.Join(names(covered.Pilots), ","); got != "Bo,MissingJobs,MissingJobsScope,Ada,Weak" {
		t.Fatalf("covered pilot order = %q", got)
	}

	noReq := previews["target:3"]
	if len(noReq.Pilots) != 5 || noReq.Pilots[0].Name != "Bo" || noReq.Pilots[0].Duration != "6 m 48 s" ||
		noReq.Pilots[0].Slots != "1 slot free" || noReq.Pilots[3].Name != "Ada" ||
		noReq.Pilots[3].Duration != "7 m 3 s" || noReq.Pilots[3].Slots != "7 slots free" {
		t.Fatalf("supported no-requirement step preview = %+v", noReq)
	}
	if got := strings.Join(names(noReq.Pilots), ","); got != "Bo,MissingJobs,MissingJobsScope,Ada,Weak" {
		t.Fatalf("no-requirement pilot order = %q", got)
	}
	if !strings.Contains(noReq.Note, "5 linked pilots qualify.") || !strings.Contains(noReq.Note, "Skills are unavailable for MissingSkills, so eligibility is unknown.") ||
		!strings.Contains(noReq.Note, "Skill access failed. Check character authorization and refresh skills.") {
		t.Fatalf("no-requirement note = %q", noReq.Note)
	}

	// Invention previews use the origin blueprint's invention activity,
	// correct encryption/science skill formula, decryptor multiplier, and
	// Advanced Industry time factor without letting facility affect chance.
	jaguar := previews["invention:v1;product=11400;recipe=11401;origin=691;decryptor=34201;mode=invent"]
	if len(jaguar.Pilots) != 4 {
		t.Fatalf("Jaguar invention pilots = %+v", jaguar.Pilots)
	}
	if got := strings.Join(names(jaguar.Pilots), ","); got != "Bo,MissingJobs,MissingJobsScope,Ada" {
		t.Fatalf("Jaguar invention pilot order = %q", got)
	}
	jaguarByName := map[string]pilotPreviewRow{}
	for _, row := range jaguar.Pilots {
		jaguarByName[row.Name] = row
	}
	if ada := jaguarByName["Ada"]; ada.Duration != "2 d 5 h inventing + 1 m 20 s copying" ||
		ada.Slots != "4 slots free" || ada.Chance != "54.275%" {
		t.Fatalf("Ada Jaguar invention preview = %+v", ada)
	}
	if bo := jaguarByName["Bo"]; bo.Duration != "2 d 3 h inventing + 1 m 42 s copying" ||
		bo.Slots != "1 slot free" || bo.Chance != "45.5%" {
		t.Fatalf("Bo Jaguar invention preview = %+v", bo)
	}
	for _, row := range jaguar.Pilots {
		if strings.Contains(row.Slots, "manufacturing") || strings.Contains(row.Slots, "reactions") {
			t.Fatalf("invention preview includes irrelevant slots: %+v", row)
		}
	}
	if strings.Contains(jaguar.Note, "Revoked") || strings.Contains(jaguar.Note, "OtherUser") {
		t.Fatalf("invention note leaked unauthorized pilot: %q", jaguar.Note)
	}

	tengu := previews["invention:v1;product=29984;recipe=29985;origin=30752;decryptor=0;mode=invent"]
	if len(tengu.Pilots) != 4 {
		t.Fatalf("Tengu invention pilots = %+v", tengu.Pilots)
	}
	if got := strings.Join(names(tengu.Pilots), ","); got != "Bo,MissingJobs,MissingJobsScope,Ada" {
		t.Fatalf("Tengu invention pilot order = %q", got)
	}
	tenguByName := map[string]pilotPreviewRow{}
	for _, row := range tengu.Pilots {
		tenguByName[row.Name] = row
	}
	if ada := tenguByName["Ada"]; ada.Duration != "1 h 29 m" || ada.Chance != "37.267%" || ada.Slots != "4 slots free" {
		t.Fatalf("Ada T3 invention preview = %+v", ada)
	}
	if bo := tenguByName["Bo"]; bo.Duration != "1 h 26 m" || bo.Chance != "28.383%" || bo.Slots != "1 slot free" {
		t.Fatalf("Bo T3 invention preview = %+v", bo)
	}
}

func TestLoadPilotPreviewsInventionChanceReferenceAndFacilityIndependence(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	seedPilotPreviewSDE(t, tx)
	user := pilotTestUser(t, tx)
	scopes := pilotScopeSkills + " " + pilotScopeJobs
	emptyJobs := pilotTestJobs(esi.IndustryJobs{})
	seedPilotPreviewCharacter(t, tx, user, 82000001, "Oneiros A", "ok", scopes,
		ptrString(pilotTestSkills(map[int64]int{3388: 5, 21791: 1, 11445: 3, 11452: 3})), &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 82000002, "Oneiros B", "ok", scopes,
		ptrString(pilotTestSkills(map[int64]int{3388: 5, 21791: 4, 11445: 4, 11452: 4})), &emptyJobs)

	req := pipeline.ScienceRequirement{
		StepKey: "target:1", Mode: "invent", ProductID: 11400, RecipeID: 11401,
		OriginID: 691, DecryptorID: 34201,
		BaseProbability: 0.26, Probability: 0.39, ProbabilityMultiplier: 1.5,
		InventionSeconds: 3600,
	}
	key := pipeline.InventionOperationKey(req)
	projection := &pipeline.JobProjection{
		Gross: pipeline.Layout{Science: []pipeline.ScienceRequirement{req}},
	}
	previews, err := loadPilotPreviews(ctx, tx, user, projection, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := previews[key]
	if len(got.Pilots) != 2 || got.Pilots[0].Chance != "47.775%" || got.Pilots[1].Chance != "53.3%" {
		t.Fatalf("invention chance reference = %+v", got)
	}
	if got.Pilots[0].Duration != "51 m" || got.Pilots[1].Duration != "51 m" {
		t.Fatalf("invention duration with Advanced Industry V = %+v", got)
	}
	// Same chance and duration under a different facility factor: facility
	// changes time only, never probability.
	facility, err := loadPilotPreviews(ctx, tx, user, projection, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	gotFacility := facility[key]
	if gotFacility.Pilots[0].Chance != "47.775%" || gotFacility.Pilots[1].Chance != "53.3%" {
		t.Fatalf("facility changed invention chance = %+v", gotFacility)
	}
	if gotFacility.Pilots[0].Duration != "25 m 30 s" {
		t.Fatalf("facility-scaled invention duration = %q, want 25 m 30 s", gotFacility.Pilots[0].Duration)
	}
}

func TestLoadPilotPreviewsRefusedSkillsNoteAndStaleJobCapacity(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	seedPilotPreviewSDE(t, tx)
	user := pilotTestUser(t, tx)
	refusedUser := pilotTestUser(t, tx)
	scopes := pilotScopeSkills + " " + pilotScopeJobs
	skills := pilotTestSkills(map[int64]int{3380: 5, 3388: 5})
	emptyJobs := pilotTestJobs(esi.IndustryJobs{})

	seedPilotPreviewCharacter(t, tx, user, 83000001, "Refused", "ok", scopes, &skills, &emptyJobs)
	if _, err := tx.Exec(ctx, `INSERT INTO snapshot_fetch_state(character_id,kind,state,detail,attempted_at)
		VALUES(83000001,'skills','error','ESI refused (401): token rejected',now())`); err != nil {
		t.Fatal(err)
	}
	seedPilotPreviewCharacter(t, tx, user, 83000002, "Stale", "ok", scopes, &skills, &emptyJobs)
	if _, err := tx.Exec(ctx, `UPDATE character_snapshots SET cached_until=now()-interval '1 hour'
		WHERE character_id=83000002 AND kind=$1`, esi.SnapIndustryJobs); err != nil {
		t.Fatal(err)
	}
	// A second account with only refused skill access must not be shown as a
	// qualifying pilot and gets the actionable authorization note.
	seedPilotPreviewCharacter(t, tx, refusedUser, 83000003, "OnlyRefused", "ok", scopes, &skills, &emptyJobs)
	if _, err := tx.Exec(ctx, `INSERT INTO snapshot_fetch_state(character_id,kind,state,detail,attempted_at)
		VALUES(83000003,'skills','error','ESI refused (401): token rejected',now())`); err != nil {
		t.Fatal(err)
	}

	projection := &pipeline.JobProjection{
		Gross: pipeline.Layout{
			Steps: []pipeline.Step{{Key: "s1", ProductID: 93002, RecipeID: 11402, Kind: "blueprint"}},
			Lines: []pipeline.GrossLine{{StepKey: "s1", ProductID: 93002, Runs: 1, Output: 1, Seconds: 600}},
		},
		Live: pipeline.Layout{
			Lines: []pipeline.GrossLine{{StepKey: "s1", ProductID: 93002, Runs: 1, Output: 1, Seconds: 600}},
		},
		Steps: map[string]pipeline.StepProjection{
			"s1": {StepKey: "s1", Live: pipeline.StepSupplyQuantities{Runs: 1}},
		},
	}
	previews, err := loadPilotPreviews(ctx, tx, user, projection, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := previews["s1"]
	if len(got.Pilots) != 1 || got.Pilots[0].Name != "Stale" {
		t.Fatalf("preview pilots = %+v, want only Stale", got.Pilots)
	}
	if got.Pilots[0].Slots != "stale · 1 slot free" {
		t.Fatalf("stale job capacity label = %q", got.Pilots[0].Slots)
	}
	for _, want := range []string{
		"One linked pilot qualifies.",
		"Skill access failed. Check character authorization and refresh skills. Affected pilots: Refused.",
	} {
		if !strings.Contains(got.Note, want) {
			t.Fatalf("preview note %q missing %q", got.Note, want)
		}
	}
	if strings.Contains(got.Note, "last jobs snapshot") || strings.Contains(got.Note, "based on the last") {
		t.Fatalf("stale note duplicated the row's stale marker: %q", got.Note)
	}

	onlyRefused, err := loadPilotPreviews(ctx, tx, refusedUser, projection, 1)
	if err != nil {
		t.Fatal(err)
	}
	refusedPreview := onlyRefused["s1"]
	if len(refusedPreview.Pilots) != 0 ||
		!strings.Contains(refusedPreview.Note, "Skill access failed. Check character authorization and refresh skills.") {
		t.Fatalf("refused-only preview = %+v", refusedPreview)
	}
}

func ptrString(s string) *string { return &s }

func pilotTestCorpMapping(t *testing.T, tx pgx.Tx, characterID, corporationID int64) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `INSERT INTO character_corporations(character_id,corporation_id,updated_at)
		VALUES($1,$2,now()) ON CONFLICT(character_id) DO UPDATE SET corporation_id=EXCLUDED.corporation_id,updated_at=now()`,
		characterID, corporationID); err != nil {
		t.Fatalf("seed corp mapping %d -> %d: %v", characterID, corporationID, err)
	}
}

func pilotTestCorpSnapshot(t *testing.T, tx pgx.Tx, characterID int64, kind, payload string,
	fetchedAt, cachedUntil time.Time, corporationID *int64) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `INSERT INTO character_snapshots
		(character_id,kind,payload,fetched_at,cached_until,corporation_id)
		VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT(character_id,kind) DO UPDATE SET payload=EXCLUDED.payload,
		fetched_at=EXCLUDED.fetched_at,cached_until=EXCLUDED.cached_until,corporation_id=EXCLUDED.corporation_id`,
		characterID, kind, payload, fetchedAt, cachedUntil, corporationID); err != nil {
		t.Fatalf("seed corp snapshot %d/%s: %v", characterID, kind, err)
	}
}

func pilotTestCorpAccess(t *testing.T, tx pgx.Tx, characterID, corporationID int64, kind string, allowed bool) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `INSERT INTO corp_snapshot_access
		(character_id,corporation_id,kind,allowed,checked_at) VALUES($1,$2,$3,$4,now())
		ON CONFLICT(character_id,corporation_id,kind) DO UPDATE SET allowed=EXCLUDED.allowed,checked_at=now()`,
		characterID, corporationID, kind, allowed); err != nil {
		t.Fatalf("seed corp access %d/%d/%s: %v", characterID, corporationID, kind, err)
	}
}

func TestLoadPilotPreviewsIncludesAuthorizedCorpJobsAndDedups(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	seedPilotPreviewSDE(t, tx)
	user := pilotTestUser(t, tx)
	allScopes := pilotScopeSkills + " " + pilotScopeJobs
	corpScopes := allScopes + " esi-industry.read_corporation_jobs.v1"
	emptyJobs := pilotTestJobs(esi.IndustryJobs{})
	a1Skills := pilotTestSkills(map[int64]int{3380: 5, 3388: 5, 3387: 5, 45748: 5})
	baseSkills := pilotTestSkills(map[int64]int{3380: 5})

	seedPilotPreviewCharacter(t, tx, user, 84000001, "A1", "ok", allScopes, &a1Skills,
		ptrString(pilotTestJobs(esi.IndustryJobs{{JobID: 601, InstallerID: 84000001, ActivityID: 1, Status: "active"}})))
	seedPilotPreviewCharacter(t, tx, user, 84000002, "A2", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000003, "B1", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000004, "C1", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000005, "D1", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000006, "E1", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000007, "F1", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000008, "G1", "ok", allScopes, &baseSkills, &emptyJobs)
	seedPilotPreviewCharacter(t, tx, user, 84000009, "UnknownPersonal", "ok", allScopes, &baseSkills, nil)
	// Readers are linked pilots too; they must have working links and the corp jobs scope.
	for i, spec := range []struct {
		id   int64
		name string
	}{{84000020, "ReaderDir"}, {84000021, "ReaderFactory"}, {84000022, "ReaderBadRole"},
		{84000023, "ReaderNoScope"}, {84000024, "ReaderNoAccess"}, {84000025, "ReaderRefused"},
		{84000026, "ReaderMoved"}, {84000027, "ReaderStale"}} {
		scopes := corpScopes
		if spec.name == "ReaderNoScope" {
			scopes = allScopes
		}
		seedPilotPreviewCharacter(t, tx, user, spec.id, spec.name, "ok", scopes, &baseSkills, &emptyJobs)
		_ = i
	}

	// A1's personal snapshot is older than the corporation snapshot. The
	// newer corp observation of job 601 is delivered, so it frees the slot.
	if _, err := tx.Exec(ctx, `UPDATE character_snapshots SET fetched_at=now()-interval '2 hours',
		cached_until=now()+interval '1 hour' WHERE character_id=84000001 AND kind=$1`, esi.SnapIndustryJobs); err != nil {
		t.Fatal(err)
	}

	corpA := int64(98000001)
	corpB := int64(98000002)
	corpC := int64(98000003)
	corpD := int64(98000004)
	corpE := int64(98000005)
	corpF := int64(98000006)
	corpG := int64(98000007)
	otherCorp := int64(98000099)
	now := time.Now().UTC()
	corpJob := func(id, installer, activity int64, status string) esi.IndustryJob {
		return esi.IndustryJob{JobID: id, InstallerID: installer, ActivityID: activity, Status: status}
	}
	corpAJobsOld := pilotTestJobs(esi.IndustryJobs{
		corpJob(601, 84000001, 1, "delivered"),
		corpJob(602, 84000001, 1, "active"),
		corpJob(603, 84000001, 9, "ready"),
		corpJob(604, 84000002, 1, "active"),
		corpJob(605, 99999999, 1, "active"), // coworker, not a linked pilot
		corpJob(606, 84000001, 1, "paused"),
		corpJob(607, 84000001, 1, "delivered"),
		corpJob(608, 84000009, 1, "active"), // linked pilot with no personal jobs snapshot
	})
	corpAJobsNew := pilotTestJobs(esi.IndustryJobs{
		corpJob(602, 84000001, 1, "active"),
		corpJob(604, 84000002, 1, "active"),
	})

	roles := func(list string) string { return `{"roles":[` + list + `]}` }
	setReader := func(id, corpID int64, fetchedAt, cachedUntil time.Time, jobsPayload, rolesPayload string, allowed bool) {
		pilotTestCorpMapping(t, tx, id, corpID)
		pilotTestCorpSnapshot(t, tx, id, esi.SnapCorpRoles, rolesPayload, now.Add(-2*time.Hour), now.Add(time.Hour), nil)
		pilotTestCorpSnapshot(t, tx, id, esi.SnapCorpIndustryJobs, jobsPayload, fetchedAt, cachedUntil, &corpID)
		pilotTestCorpAccess(t, tx, id, corpID, esi.SnapCorpIndustryJobs, allowed)
	}
	setReader(84000020, corpA, now.Add(-time.Hour), now.Add(time.Hour), corpAJobsOld, roles(`"Director"`), true)
	setReader(84000021, corpA, now.Add(-30*time.Minute), now.Add(time.Hour), corpAJobsNew, roles(`"Factory_Manager"`), true)
	setReader(84000022, corpB, now.Add(-time.Hour), now.Add(time.Hour),
		pilotTestJobs(esi.IndustryJobs{corpJob(611, 84000003, 1, "active")}), roles(`"Member"`), true)
	setReader(84000023, corpC, now.Add(-time.Hour), now.Add(time.Hour),
		pilotTestJobs(esi.IndustryJobs{corpJob(612, 84000004, 1, "active")}), roles(`"Director"`), true)
	setReader(84000024, corpD, now.Add(-time.Hour), now.Add(time.Hour),
		pilotTestJobs(esi.IndustryJobs{corpJob(613, 84000005, 1, "active")}), roles(`"Director"`), false)
	setReader(84000025, corpE, now.Add(-time.Hour), now.Add(time.Hour),
		pilotTestJobs(esi.IndustryJobs{corpJob(614, 84000006, 1, "active")}), roles(`"Director"`), true)
	if _, err := tx.Exec(ctx, `INSERT INTO snapshot_fetch_state(character_id,kind,state,detail,attempted_at)
		VALUES(84000025,'corp_industry_jobs','error','ESI refused (401): token rejected',now())`); err != nil {
		t.Fatal(err)
	}
	setReader(84000026, corpF, now.Add(-time.Hour), now.Add(time.Hour),
		pilotTestJobs(esi.IndustryJobs{corpJob(615, 84000007, 1, "active")}), roles(`"Director"`), true)
	if _, err := tx.Exec(ctx, `UPDATE character_corporations SET corporation_id=$2,updated_at=now()
		WHERE character_id=$1`, 84000026, otherCorp); err != nil {
		t.Fatal(err)
	}
	setReader(84000027, corpG, now.Add(-2*time.Hour), now.Add(-time.Hour),
		pilotTestJobs(esi.IndustryJobs{corpJob(616, 84000008, 1, "active")}), roles(`"Director"`), true)

	projection := &pipeline.JobProjection{
		Gross: pipeline.Layout{
			Steps: []pipeline.Step{{Key: "s1", ProductID: 93002, RecipeID: 11402, Kind: "blueprint"}},
			Lines: []pipeline.GrossLine{{StepKey: "s1", ProductID: 93002, Runs: 1, Output: 1, Seconds: 600}},
		},
		Live: pipeline.Layout{
			Lines: []pipeline.GrossLine{{StepKey: "s1", ProductID: 93002, Runs: 1, Output: 1, Seconds: 600}},
		},
		Steps: map[string]pipeline.StepProjection{
			"s1": {StepKey: "s1", Live: pipeline.StepSupplyQuantities{Runs: 1}},
		},
	}
	previews, err := loadPilotPreviews(ctx, tx, user, projection, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := previews["s1"]
	byName := map[string]pilotPreviewRow{}
	for _, row := range got.Pilots {
		byName[row.Name] = row
	}
	if row := byName["A1"]; row.Slots != "4 slots free" {
		t.Fatalf("A1 slots = %q, want merged corp+personal dedup 4 slots free", row.Slots)
	}
	if row := byName["A2"]; row.Slots != "0 slots free" {
		t.Fatalf("A2 slots = %q, want corp-installed job to count in the manufacturing queue", row.Slots)
	}
	for _, name := range []string{"B1", "C1", "D1", "E1", "F1"} {
		row, ok := byName[name]
		if !ok || row.Slots != "1 slot free" {
			t.Fatalf("%s slots = %q, want unauthorized corp job excluded", name, row.Slots)
		}
	}
	if row := byName["G1"]; row.Slots != "stale · 0 slots free" {
		t.Fatalf("G1 stale corp job slots = %q", row.Slots)
	}
	if strings.Contains(got.Note, "last jobs snapshot") {
		t.Fatalf("stale corp note duplicated the row's stale marker: %q", got.Note)
	}
	if row := byName["UnknownPersonal"]; row.Slots != "slots unknown" {
		t.Fatalf("UnknownPersonal slots = %q, want slots unknown despite corp job", row.Slots)
	}
	if !strings.Contains(got.Note, "Jobs data is unavailable for UnknownPersonal, so remaining slots are unknown.") {
		t.Fatalf("unknown personal jobs note missing: %q", got.Note)
	}
}
