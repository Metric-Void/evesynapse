package app

import (
	"context"
	"database/sql"
	"sort"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	json "github.com/goccy/go-json"
)

// myCorporationJobs reads only snapshots belonging to this account's
// linked characters. A permitted reader can supply jobs for another
// selected installer, but no other corporation member's jobs enter My Jobs.
// No ESI requests are made while rendering the page.
func (app *Application) myCorporationJobs(ctx context.Context, characters []db.Character, selected map[int64]db.Character) ([]scopedJob, []string) {
	if len(selected) == 0 {
		return nil, nil
	}
	snapshots := map[int64]db.GetVerifiedCorpSnapshotRow{}
	corps := map[int64]int64{}
	reasons := map[int64]string{}
	for _, ch := range characters {
		mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID)
		if err != nil {
			reasons[ch.CharacterID] = "corporation membership is still syncing"
			continue
		}
		corpID := mapping.CorporationID
		corps[ch.CharacterID] = corpID
		if npcCorporation(corpID) {
			continue // NPC corporations do not have player corporation jobs.
		}
		if kindExcludedByGrants(scopeSet(ch.Scopes), esi.SnapCorpIndustryJobs) {
			reasons[ch.CharacterID] = "grant esi-industry.read_corporation_jobs.v1 by re-linking this character"
			continue
		}
		// Refused access must not resurrect an older cached payload.
		state, detail, _ := app.corpKindState(ctx, ch.CharacterID, esi.SnapCorpIndustryJobs)
		if state == fetchStateRoleMissing {
			reasons[ch.CharacterID] = "needs the Factory Manager or Director role in-game"
			continue
		}
		if state == fetchStateError && refusalDetail(detail) {
			reasons[ch.CharacterID] = detail
			continue
		}
		if permitted, _ := app.corpKindRolePermitted(ctx, ch.CharacterID, corpID, esi.SnapCorpIndustryJobs); !permitted {
			reasons[ch.CharacterID] = "needs the Factory Manager or Director role in-game"
			continue
		}
		access, err := app.queries.GetCorpSnapshotAccess(ctx, db.GetCorpSnapshotAccessParams{
			CharacterID: ch.CharacterID, CorporationID: corpID, Kind: esi.SnapCorpIndustryJobs,
		})
		if err != nil || !access.Allowed {
			reasons[ch.CharacterID] = "access is not verified"
			continue
		}
		snap, err := app.queries.GetVerifiedCorpSnapshot(ctx, db.GetVerifiedCorpSnapshotParams{
			CharacterID: ch.CharacterID, CorporationID: sql.NullInt64{Int64: corpID, Valid: true}, Kind: esi.SnapCorpIndustryJobs,
		})
		if err != nil || !validAccountCorpPayload(esi.SnapCorpIndustryJobs, []byte(snap.Payload)) {
			reasons[ch.CharacterID] = "still syncing"
			continue
		}
		// Several permitted alts may hold the same corporation list.
		// Decode only the newest one, not one full array per pilot.
		if old, ok := snapshots[corpID]; !ok || snap.FetchedAt.After(old.FetchedAt) {
			snapshots[corpID] = snap
		}
	}

	ids := make([]int64, 0, len(snapshots))
	for corpID := range snapshots {
		ids = append(ids, corpID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	loaded := map[int64]bool{}
	var out []scopedJob
	for _, corpID := range ids {
		snap := snapshots[corpID]
		var jobs esi.IndustryJobs
		if json.Unmarshal([]byte(snap.Payload), &jobs) != nil {
			continue
		}
		loaded[corpID] = true
		for _, j := range jobs {
			owner, ok := selected[j.InstallerID]
			if !ok {
				continue
			}
			out = append(out, scopedJob{IndustryJob: j, owner: owner, corporation: true, fetchedAt: snap.FetchedAt})
		}
	}

	var notes []string
	for _, ch := range characters {
		if _, ok := selected[ch.CharacterID]; !ok {
			continue
		}
		corpID := corps[ch.CharacterID]
		if loaded[corpID] || (corpID != 0 && npcCorporation(corpID)) {
			continue
		}
		reason := reasons[ch.CharacterID]
		if reason == "" {
			reason = "snapshot could not be read"
		}
		notes = append(notes, ch.Name+": corporation jobs "+reason+". Slot usage may be incomplete.")
	}
	return out, notes
}

// appendMyJob deduplicates personal and corporation snapshots by ESI's
// globally unique job ID. Prefer the newest snapshot's state and costs,
// retaining the fact that it was installed for a corporation.
func appendMyJob(jobs []scopedJob, seen map[int64]int, job scopedJob) []scopedJob {
	if i, ok := seen[job.JobID]; ok && job.JobID > 0 {
		corporation := jobs[i].corporation || job.corporation
		if !job.fetchedAt.Before(jobs[i].fetchedAt) {
			jobs[i] = job
		}
		jobs[i].corporation = corporation
		return jobs
	}
	if job.JobID > 0 {
		seen[job.JobID] = len(jobs)
	}
	return append(jobs, job)
}

func industryJobFacility(j esi.IndustryJob) int64 {
	if j.LocationID != 0 {
		return j.LocationID // Corporation endpoint's location_id, not facility_id.
	}
	if j.FacilityID != 0 {
		return j.FacilityID
	}
	return j.StationID
}
