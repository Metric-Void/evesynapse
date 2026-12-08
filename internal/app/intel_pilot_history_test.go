package app

import (
	"context"
	"testing"

	"evesynapse/internal/esi"
)

func TestPilotHistorySameMinuteTieBreakByRecordID(t *testing.T) {
	stub := &pilotStub{
		profile: `{"name":"Quick Switcher","corporation_id":98000001,"birthday":"2020-01-01T00:00:00Z"}`,
		// ESI returns newest first: pilot dropped into NPC corp (record 101)
		// and joined New Corp (record 102) in the same minute.
		history: `[
			{"corporation_id":98000001,"record_id":102,"start_date":"2026-06-22T13:27:00Z"},
			{"corporation_id":1000172,"record_id":101,"start_date":"2026-06-22T13:27:00Z"},
			{"corporation_id":98000002,"record_id":100,"start_date":"2024-01-01T00:00:00Z"}
		]`,
		corps: map[int64]string{
			98000001: `{"name":"New Corp","ticker":"NEW","member_count":10,"ceo_id":1,"tax_rate":0.1}`,
			1000172:  `{"name":"Pator Tech School","ticker":"PTS","member_count":500,"ceo_id":1,"tax_rate":0.1}`,
			98000002: `{"name":"Old Corp","ticker":"OLD","member_count":5,"ceo_id":1,"tax_rate":0.1}`,
		},
	}
	app, _, q := buildCorpTestApp(t, stub)
	ctx := context.Background()
	if err := app.wantPilot(ctx, 93300050, wantViewed); err != nil {
		t.Fatalf("wantPilot: %v", err)
	}
	drained, limited := app.refreshPilotRecords(ctx, &fetchBudget{left: 50})
	if limited || drained != 1 {
		t.Fatalf("refreshPilotRecords: drained=%d limited=%v, want 1/false", drained, limited)
	}
	rec, err := q.GetPilotRecord(ctx, 93300050)
	if err != nil {
		t.Fatalf("GetPilotRecord: %v", err)
	}
	view, ok := buildPilotView(93300050, rec.Payload)
	if !ok {
		t.Fatal("buildPilotView returned false")
	}
	if len(view.History) != 3 {
		t.Fatalf("history len=%d, want 3: %+v", len(view.History), view.History)
	}
	last := view.History[2]
	if last.CorpID != 98000001 || last.CorpName != "New Corp" || last.To != "Present" {
		t.Errorf("last stint = %+v, want New Corp (98000001) To=Present", last)
	}
	mid := view.History[1]
	if mid.CorpID != 1000172 || mid.To != "2026-06-22" {
		t.Errorf("middle stint = %+v, want Pator Tech School (1000172) To=2026-06-22", mid)
	}
}

func TestPilotHistoryReconcilesStaleESICacheAndStoredInversions(t *testing.T) {
	t.Run("stale ESI history closes previous corp and appends current corp", func(t *testing.T) {
		p := pilotPayload{
			Profile: esi.Character{Name: "Mover", CorporationID: 98000099},
			Corp:    esi.Corporation{Name: "Current Alliance Corp"},
			History: []pilotHistoryRow{
				{CorpID: 98000001, CorpName: "Previous Corp", Start: "2025-01-01T00:00:00Z", End: ""},
			},
		}
		got := buildPilotHistoryViews(p)
		if len(got) != 2 {
			t.Fatalf("len=%d, want 2: %+v", len(got), got)
		}
		if got[0].CorpID != 98000001 || got[0].To != "Ended" {
			t.Errorf("previous stint = %+v, want To=Ended (never Present)", got[0])
		}
		if got[1].CorpID != 98000099 || got[1].CorpName != "Current Alliance Corp" || got[1].From != "Recent" || got[1].To != "Present" {
			t.Errorf("current stint = %+v, want Current Alliance Corp From=Recent To=Present", got[1])
		}
	})

	t.Run("stored same-minute inversion is repaired on render", func(t *testing.T) {
		p := pilotPayload{
			Profile: esi.Character{Name: "Inverted", CorporationID: 98563624},
			Corp:    esi.Corporation{Name: "Lynx Inc."},
			History: []pilotHistoryRow{
				{CorpID: 98563624, CorpName: "Lynx Inc.", Start: "2026-06-22T13:27:00Z", End: "2026-06-22T13:27:00Z"},
				{CorpID: 1000172, CorpName: "Pator Tech School", Start: "2026-06-22T13:27:00Z", End: ""},
			},
		}
		got := buildPilotHistoryViews(p)
		if len(got) != 2 {
			t.Fatalf("len=%d, want 2: %+v", len(got), got)
		}
		if got[0].CorpID != 1000172 || got[0].To != "2026-06-22" {
			t.Errorf("first stint = %+v, want Pator Tech School To=2026-06-22", got[0])
		}
		if got[1].CorpID != 98563624 || got[1].To != "Present" {
			t.Errorf("last stint = %+v, want Lynx Inc. To=Present", got[1])
		}
	})
}
