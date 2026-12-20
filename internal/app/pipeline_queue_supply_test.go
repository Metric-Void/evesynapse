package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func TestPipelineQueueSupplyReturnsConvertedLotsWithJobEvidence(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Queue Supply Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySettings(t, app, user.ID)
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7001, TypeID: 1230, Quantity: 250, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(5*time.Minute))
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		{JobID: 81, ActivityID: 1, BlueprintTypeID: 501, ProductTypeID: 601, InstallerID: ch.CharacterID,
			Status: "active", Runs: 3, OutputLocationID: 60003760, EndDate: "2027-01-02T03:04:05Z"},
	}, pipelineSupplyTimeAgo(time.Minute))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
		VALUES($1,'character',$2,$2)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}

	lots, notes, err := app.PipelineQueueSupply(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected source notes: %v", notes)
	}
	if len(lots) != 3 {
		t.Fatalf("converted lots = %+v", lots)
	}
	var converted, raw, incoming bool
	for _, lot := range lots {
		switch {
		case lot.Kind == pipeline.Hangar && lot.TypeID == 34 && lot.Converted && lot.Quantity == 720:
			converted = true
		case lot.Kind == pipeline.Hangar && lot.TypeID == 1230 && !lot.Converted && lot.Quantity == 50:
			raw = true
		case lot.Kind == pipeline.Production && lot.TypeID == 601 && lot.Quantity == 15:
			incoming = true
			if len(lot.SourceJobs) != 1 || lot.SourceJobs[0].JobID != 81 {
				t.Fatalf("incoming provenance = %+v", lot)
			}
			if len(lot.Evidence) != 1 {
				t.Fatalf("incoming evidence = %+v", lot.Evidence)
			}
			evidence := lot.Evidence[0]
			wantEnd, _ := time.Parse(time.RFC3339Nano, "2027-01-02T03:04:05Z")
			if evidence.JobID != 81 || evidence.InstallerID != ch.CharacterID || evidence.Status != "active" ||
				!evidence.EndDate.Equal(wantEnd) || !lot.ETA.Equal(wantEnd) {
				t.Fatalf("incoming evidence = %+v eta=%v", evidence, lot.ETA)
			}
		}
	}
	if !converted || !raw || !incoming {
		t.Fatalf("converted=%v raw=%v incoming=%v lots=%+v", converted, raw, incoming, lots)
	}
	// The raw hangar lots carry no ESI job evidence.
	for _, lot := range lots {
		if lot.Kind == pipeline.Hangar && (len(lot.Evidence) != 0 || !lot.ETA.IsZero()) {
			t.Fatalf("hangar lot has production evidence: %+v", lot)
		}
	}
}

func TestPipelineQueueSupplyPropagatesSourceNotes(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineSupplySDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Stale Queue Supply Pilot")
	seedPipelineSupplyScopes(t, app, ch.CharacterID, "esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	seedPipelineSupplySettings(t, app, user.ID)
	seedPipelineSupplySnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 7001, TypeID: 1230, Quantity: 250, LocationID: 60003760, LocationType: "station", LocationFlag: "Hangar"},
	}, pipelineSupplyTimeAgo(2*time.Hour))
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
		VALUES($1,'character',$2,60003760,0)`, user.ID, ch.CharacterID); err != nil {
		t.Fatal(err)
	}

	lots, notes, err := app.PipelineQueueSupply(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(lots) == 0 {
		t.Fatalf("stale source lost last known lots: %+v", lots)
	}
	foundStale := false
	for _, note := range notes {
		if containsAll(note, "stale", "asset snapshot") {
			foundStale = true
		}
	}
	if !foundStale {
		t.Fatalf("stale note missing: %v", notes)
	}
	stateLots, stateNotes, complete, err := app.PipelineQueueSupplyState(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if complete || len(stateLots) != len(lots) || len(stateNotes) != len(notes) {
		t.Fatalf("incomplete state = complete:%v lots:%d notes:%v err:%v", complete, len(stateLots), stateNotes, err)
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
