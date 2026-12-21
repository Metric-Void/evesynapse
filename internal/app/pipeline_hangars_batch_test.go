package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func batchOwnerPrefix(kind string, id int64) string {
	return kind + "." + strconv.FormatInt(id, 10) + "."
}

func batchAppendNodes(vals url.Values, kind string, id int64, visible, included []string) {
	prefix := batchOwnerPrefix(kind, id)
	for _, key := range visible {
		vals.Add(prefix+"visible_node", key)
	}
	for _, key := range included {
		vals.Add(prefix+"included_node", key)
	}
}

func batchRevision(t *testing.T, app *Application, userID int64) int64 {
	t.Helper()
	rev := step8Revision(t, app, userID)
	if rev <= 0 {
		t.Fatalf("queue revision = %d, want positive", rev)
	}
	return rev
}

func TestPipelineHangarsBatchAtomicSaveHTTP(t *testing.T) {
	app, transport, q, ownerID, otherID := step8Setup(t)
	ctx := context.Background()
	pilotA := step8Character(t, app, q, ownerID, fixtureCharA, "Pilot A",
		"esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1 esi-assets.read_corporation_assets.v1")
	pilotB := step8Character(t, app, q, ownerID, fixtureCharB, "Pilot B", "esi-assets.read_assets.v1")
	step8CorpMapping(t, app, q, pilotA.CharacterID, fixtureCorpA, "Director")
	now := time.Now().UTC()
	step8FreshSnapshot(t, q, pilotA.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: 34, Quantity: 10, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: 34, Quantity: 15, LocationID: step8StationTwo, LocationType: "station", LocationFlag: "Hangar"},
	}, now)
	step8FreshSnapshot(t, q, pilotB.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 3, TypeID: 34, Quantity: 20, LocationID: step8Station, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 4, TypeID: 34, Quantity: 25, LocationID: step8StationTwo, LocationType: "station", LocationFlag: "Hangar"},
	}, now)
	step8FreshSnapshot(t, q, pilotA.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		pipelineTestJob(101, pilotA.CharacterID, 46212, 16682, 9, 1, "active", step8Station),
		pipelineTestJob(102, pilotA.CharacterID, 46212, 16682, 9, 2, "ready", step8Station),
	}, now)
	seedVerifiedCorpAssets(t, q, pilotA.CharacterID, fixtureCorpA, []esi.Asset{
		{ItemID: 1, TypeID: 27, Quantity: 1, LocationID: step8Station, LocationType: "station", LocationFlag: "OfficeFolder"},
		{ItemID: 301, TypeID: 34, Quantity: 60, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG3"},
		{ItemID: 302, TypeID: 34, Quantity: 40, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG5"},
	})
	cookie := sessionCookie(t, app, ownerID, pilotA.CharacterID, pilotA.Name)

	// Legacy single-owner saves still work and seed the baseline across the
	// three owners.
	formA, _ := step8FormFor(t, app, cookie, "character", pilotA.CharacterID, "assets")
	step8Post(t, app, cookie, formA.values(strconv.FormatInt(step8Station, 10)+":0"), http.StatusSeeOther)
	formAJobs, _ := step8FormFor(t, app, cookie, "character", pilotA.CharacterID, "jobs")
	step8Post(t, app, cookie, formAJobs.values("job:101"), http.StatusSeeOther)
	formB, _ := step8FormFor(t, app, cookie, "character", pilotB.CharacterID, "assets")
	step8Post(t, app, cookie, formB.values(strconv.FormatInt(step8Station, 10)+":0"), http.StatusSeeOther)
	corpForm, _ := step8FormFor(t, app, cookie, "corporation", fixtureCorpA, "assets")
	step8Post(t, app, cookie, corpForm.values("60003760:3"), http.StatusSeeOther)
	if got := strings.TrimSpace(step8SourceState(t, app, otherID)); got != "" {
		t.Fatalf("other account had source rows before batch: %s", got)
	}

	body := step8Get(t, app, cookie)
	formA = step8FindForm(t, body, "character", pilotA.CharacterID, "assets")
	formAJobs = step8FindForm(t, body, "character", pilotA.CharacterID, "jobs")
	corpForm = step8FindForm(t, body, "corporation", fixtureCorpA, "assets")
	beforeRev := batchRevision(t, app, ownerID)
	batch := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(beforeRev, 10)},
	}
	batch.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"assets", "1")
	batchAppendNodes(batch, "character", pilotA.CharacterID, formA.Visible, []string{strconv.FormatInt(step8StationTwo, 10) + ":0"})
	// Both sources of the same owner share owner-scoped node field names; the
	// server partitions them by key syntax.
	batch.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"jobs", "1")
	batchAppendNodes(batch, "character", pilotA.CharacterID, formAJobs.Visible, []string{"job:102"})
	batch.Set(batchOwnerPrefix("corporation", fixtureCorpA)+"assets", "1")
	batchAppendNodes(batch, "corporation", fixtureCorpA, corpForm.Visible, []string{"60003760:5"})

	code, resp := postForm(t, app, cookie, step8Hangars, batch)
	if code != http.StatusSeeOther {
		t.Fatalf("batch save status %d body %s", code, resp)
	}
	if got := batchRevision(t, app, ownerID); got != beforeRev+1 {
		t.Fatalf("batch revision = %d, want exactly one increment to %d", got, beforeRev+1)
	}
	store := pipeline.Store{Pool: app.pool}
	rulesA, err := store.LoadSourceRules(ctx, ownerID, "character", pilotA.CharacterID)
	if err != nil {
		t.Fatalf("load pilotA rules: %v", err)
	}
	if len(rulesA.Cells) != 1 || rulesA.Cells[0].LocationID != step8StationTwo || rulesA.Cells[0].Division != 0 {
		t.Fatalf("pilotA asset cells after batch = %+v", rulesA.Cells)
	}
	if len(rulesA.IncludedJobs) != 1 || rulesA.IncludedJobs[0] != 102 || len(rulesA.ExcludedJobs) != 0 {
		t.Fatalf("pilotA job state after batch = included %v excluded %v", rulesA.IncludedJobs, rulesA.ExcludedJobs)
	}
	rulesB, err := store.LoadSourceRules(ctx, ownerID, "character", pilotB.CharacterID)
	if err != nil || len(rulesB.Cells) != 1 || rulesB.Cells[0].LocationID != step8Station {
		t.Fatalf("untouched pilotB rules changed: %+v err=%v", rulesB, err)
	}
	corpRules, err := store.LoadSourceRules(ctx, ownerID, "corporation", fixtureCorpA)
	if err != nil || len(corpRules.Cells) != 1 || corpRules.Cells[0].Division != 5 {
		t.Fatalf("corp rules after batch = %+v err=%v", corpRules, err)
	}
	if got := strings.TrimSpace(step8SourceState(t, app, otherID)); got != "" {
		t.Fatalf("batch wrote another account: %s", got)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("batch save made %d outbound ESI calls", transport.calls.Load())
	}

	// A source marker with no fields and non-scoped legacy clear defaults are
	// no-ops: nothing is cleared and revision does not move.
	stateBefore := step8SourceState(t, app, ownerID)
	revBefore := batchRevision(t, app, ownerID)
	for _, noop := range []url.Values{
		{
			"action":   {"batch"},
			"revision": {strconv.FormatInt(revBefore, 10)},
			batchOwnerPrefix("character", pilotB.CharacterID) + "assets": {"1"},
		},
		{
			"action":   {"batch"},
			"revision": {strconv.FormatInt(revBefore, 10)},
			"clear":    {"1"},
		},
	} {
		if code, resp := postForm(t, app, cookie, step8Hangars, noop); code != http.StatusSeeOther {
			t.Fatalf("marker-only no-op status %d body %s", code, resp)
		}
	}
	if got := step8SourceState(t, app, ownerID); got != stateBefore {
		t.Fatalf("no-op batch changed source state:\n%s\nwant:\n%s", got, stateBefore)
	}
	if got := batchRevision(t, app, ownerID); got != revBefore {
		t.Fatalf("no-op batch changed revision %d -> %d", revBefore, got)
	}

	// Explicit clear_jobs clears only that owner/source, preserving its asset
	// side and every unrelated owner.
	clearJobs := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore, 10)},
	}
	clearJobs.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"jobs", "1")
	clearJobs.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"clear_jobs", "1")
	if code, resp := postForm(t, app, cookie, step8Hangars, clearJobs); code != http.StatusSeeOther {
		t.Fatalf("batch clear_jobs status %d body %s", code, resp)
	}
	rulesA, err = store.LoadSourceRules(ctx, ownerID, "character", pilotA.CharacterID)
	if err != nil || len(rulesA.Cells) != 1 || rulesA.Cells[0].LocationID != step8StationTwo ||
		len(rulesA.IncludedJobs) != 0 || len(rulesA.ExcludedJobs) != 0 || len(rulesA.Jobs) != 0 {
		t.Fatalf("clear_jobs touched assets or left jobs: %+v err=%v", rulesA, err)
	}
	corpRules, err = store.LoadSourceRules(ctx, ownerID, "corporation", fixtureCorpA)
	if err != nil || len(corpRules.Cells) != 1 || corpRules.Cells[0].Division != 5 {
		t.Fatalf("clear_jobs touched corporation: %+v err=%v", corpRules, err)
	}
	rulesB, err = store.LoadSourceRules(ctx, ownerID, "character", pilotB.CharacterID)
	if err != nil || len(rulesB.Cells) != 1 || rulesB.Cells[0].LocationID != step8Station {
		t.Fatalf("clear_jobs touched pilotB: %+v err=%v", rulesB, err)
	}

	// One invalid owner/source rejects the whole batch atomically and leaves
	// both the valid change and revision untouched.
	revBefore = batchRevision(t, app, ownerID)
	stateBefore = step8SourceState(t, app, ownerID)
	atomicFail := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore, 10)},
	}
	atomicFail.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"assets", "1")
	batchAppendNodes(atomicFail, "character", pilotB.CharacterID, formB.Visible, []string{strconv.FormatInt(step8StationTwo, 10) + ":0"})
	atomicFail.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"assets", "1")
	atomicFail.Add(batchOwnerPrefix("character", pilotA.CharacterID)+"visible_node", "60003799:0")
	atomicFail.Add(batchOwnerPrefix("character", pilotA.CharacterID)+"included_node", "60003799:0")
	if code, resp := postForm(t, app, cookie, step8Hangars, atomicFail); code != http.StatusBadRequest {
		t.Fatalf("atomic invalid batch status %d body %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != stateBefore {
		t.Fatalf("rejected batch changed state:\n%s\nwant:\n%s", got, stateBefore)
	}
	if got := batchRevision(t, app, ownerID); got != revBefore {
		t.Fatalf("rejected batch changed revision %d -> %d", revBefore, got)
	}

	stale := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore-1, 10)},
	}
	stale.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"assets", "1")
	stale.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"clear_assets", "1")
	if code, resp := postForm(t, app, cookie, step8Hangars, stale); code != http.StatusConflict {
		t.Fatalf("stale batch status %d body %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != stateBefore {
		t.Fatalf("stale batch changed state:\n%s", got)
	}
	if got := batchRevision(t, app, ownerID); got != revBefore {
		t.Fatalf("stale batch changed revision %d -> %d", revBefore, got)
	}

	// Malformed or ambiguous clear paths reject the whole batch too, even
	// when paired with an otherwise valid change for another owner/source.
	ambiguousClear := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore, 10)},
	}
	ambiguousClear.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"assets", "1")
	batchAppendNodes(ambiguousClear, "character", pilotB.CharacterID, formB.Visible, []string{strconv.FormatInt(step8StationTwo, 10) + ":0"})
	ambiguousClear.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"assets", "1")
	ambiguousClear.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"jobs", "1")
	ambiguousClear.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"clear", "1")
	missingMarkerClear := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore, 10)},
	}
	missingMarkerClear.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"assets", "1")
	batchAppendNodes(missingMarkerClear, "character", pilotB.CharacterID, formB.Visible, []string{strconv.FormatInt(step8StationTwo, 10) + ":0"})
	missingMarkerClear.Set(batchOwnerPrefix("character", pilotA.CharacterID)+"clear_jobs", "1")
	for _, badClear := range []url.Values{ambiguousClear, missingMarkerClear} {
		if code, resp := postForm(t, app, cookie, step8Hangars, badClear); code != http.StatusBadRequest {
			t.Fatalf("invalid batch clear status %d body %s", code, resp)
		}
		if got := step8SourceState(t, app, ownerID); got != stateBefore {
			t.Fatalf("invalid batch clear changed state:\n%s\nwant:\n%s", got, stateBefore)
		}
		if got := batchRevision(t, app, ownerID); got != revBefore {
			t.Fatalf("invalid batch clear changed revision %d -> %d", revBefore, got)
		}
	}

	// Revoking pilotB's asset access preserves saved cells. A legacy empty
	// cell post must not default-clear them, and a batch may only remove saved
	// keys (not add unseen ones) while access is unavailable.
	if _, err := app.pool.Exec(ctx, `UPDATE characters SET scopes='' WHERE character_id=$1`, pilotB.CharacterID); err != nil {
		t.Fatal(err)
	}
	revBefore = batchRevision(t, app, ownerID)
	stateBefore = step8SourceState(t, app, ownerID)
	legacyEmpty := url.Values{
		"revision":   {strconv.FormatInt(revBefore, 10)},
		"owner_kind": {"character"},
		"owner_id":   {strconv.FormatInt(pilotB.CharacterID, 10)},
		"source":     {"assets"},
	}
	if code, resp := postForm(t, app, cookie, step8Hangars, legacyEmpty); code != http.StatusSeeOther {
		t.Fatalf("legacy empty revoked asset post status %d body %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != stateBefore {
		t.Fatalf("legacy empty revoked post cleared saved cells:\n%s\nwant:\n%s", got, stateBefore)
	}

	revBefore = batchRevision(t, app, ownerID)
	stateBefore = step8SourceState(t, app, ownerID)
	revokedNew := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore, 10)},
	}
	revokedNew.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"assets", "1")
	revokedNew.Add(batchOwnerPrefix("character", pilotB.CharacterID)+"visible_node", strconv.FormatInt(step8StationTwo, 10)+":0")
	revokedNew.Add(batchOwnerPrefix("character", pilotB.CharacterID)+"included_node", strconv.FormatInt(step8StationTwo, 10)+":0")
	if code, resp := postForm(t, app, cookie, step8Hangars, revokedNew); code != http.StatusBadRequest {
		t.Fatalf("revoked new batch key status %d body %s", code, resp)
	}
	if got := step8SourceState(t, app, ownerID); got != stateBefore {
		t.Fatalf("rejected revoked batch changed state:\n%s", got)
	}
	if got := batchRevision(t, app, ownerID); got != revBefore {
		t.Fatalf("rejected revoked batch changed revision %d -> %d", revBefore, got)
	}

	// Explicitly unchecking the saved dormant node is allowed while revoked
	// and only affects that owner/source.
	revokedClear := url.Values{
		"action":   {"batch"},
		"revision": {strconv.FormatInt(revBefore, 10)},
	}
	revokedClear.Set(batchOwnerPrefix("character", pilotB.CharacterID)+"assets", "1")
	revokedClear.Add(batchOwnerPrefix("character", pilotB.CharacterID)+"visible_node", strconv.FormatInt(step8Station, 10)+":0")
	if code, resp := postForm(t, app, cookie, step8Hangars, revokedClear); code != http.StatusSeeOther {
		t.Fatalf("revoked dormant clear status %d body %s", code, resp)
	}
	rulesB, err = store.LoadSourceRules(ctx, ownerID, "character", pilotB.CharacterID)
	if err != nil || len(rulesB.Cells) != 0 {
		t.Fatalf("dormant clear left pilotB cells: %+v err=%v", rulesB, err)
	}
	rulesA, err = store.LoadSourceRules(ctx, ownerID, "character", pilotA.CharacterID)
	if err != nil || len(rulesA.Cells) != 1 || rulesA.Cells[0].LocationID != step8StationTwo {
		t.Fatalf("dormant clear touched pilotA: %+v err=%v", rulesA, err)
	}
	if transport.calls.Load() != 0 {
		t.Fatalf("batch HTTP test made %d outbound ESI calls", transport.calls.Load())
	}
}
