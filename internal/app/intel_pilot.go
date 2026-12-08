package app

import (
	"context"
	"database/sql"
	"evesynapse/internal/htmlsanitize"
	"fmt"
	json "github.com/goccy/go-json"
	"html/template"
	"net/http"
	"strconv"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Public pilot page (/pilot/): what EveSynapse shows for a
// character who is NOT one of the signed-in user's linked
// characters, the destination every resolved stranger name links
// to (wallet counterparties, contract issuers, mail senders, …).
//
// Everything on it is public ESI data: the character profile
// (name, corporation, alliance, faction, birthday, security
// status, description, title) and the employment history. These
// pilots have no token relationship with this instance, so they
// cannot live in character_snapshots (keyed on linked characters
// with a foreign key): the page is backed by the pilot_records
// queue instead. Viewing a pilot without a record notes a
// 'pending' row; the worker drains those from ESI's public
// endpoints inside the cycle budget and stores one assembled
// payload (corp/alliance/faction names baked in, so renders never
// chase names). Ready records go stale after a week and refresh
// in the background, the page keeps showing the last known
// record meanwhile. An ESI 404 settles as 'missing'.
//
// This file is the page. The worker's side (draining the queue,
// noting who the deployment's data mentions) is intel_pilot_worker.go.
// ---------------------------------------------------------------------------

// Pilot record states (pilot_records.state).
const (
	pilotStatePending = "pending"
	pilotStateReady   = "ready"
	pilotStateMissing = "missing"
)

// Drain bounds: a handful of strangers per cycle is plenty,
// these are lookups a human just asked for, not fleet sync.
const (
	pilotStaleAfter             = 7 * 24 * time.Hour
	maxPilotDrainsPerCycle      = 50
	maxPilotNameResolutions     = 3 // per pass; one ESI name lookup each
	pilotNameWantRetryDelay     = 15 * time.Minute
	maxHistoryCorpNamesPerDrain = 12
	maxTypeDetailsPerCycle      = 80
	// maxOrbitPilotsPerCycle bounds how many newly seen
	// counterparties one cycle notes for proactive warming; the
	// queue drains a few per cycle (and viewed pilots outrank
	// the orbit), so a big roster converges over a few cycles.
	maxOrbitPilotsPerCycle = 500
)

// pilotPayload is the stored public record: the profile, the
// corporation/alliance payloads, the faction's display name, and
// the employment history with names baked in, oldest stint first.
type pilotPayload struct {
	Profile     esi.Character     `json:"profile"`
	Corp        esi.Corporation   `json:"corp"`
	Alliance    esi.Alliance      `json:"alliance"`
	FactionName string            `json:"faction_name"`
	History     []pilotHistoryRow `json:"history"`
}

// pilotHistoryRow is one employment stint; End is the next
// stint's start, "" while the stint is current.
type pilotHistoryRow struct {
	CorpID   int64  `json:"corp_id"`
	CorpName string `json:"corp_name"`
	Start    string `json:"start"` // RFC3339, as ESI sent it
	End      string `json:"end"`
}

type pilotHistoryView struct {
	CorpID   int64
	CorpName string
	From     string
	To       string // "Present" for the current stint
}

// pilotView is the /pilot/ page body.
type pilotView struct {
	CharacterID    int64
	State          string // "loading" | "missing" | "ready"
	OwnerPreview   bool   // the owner is viewing their own public page (view=public)
	PortraitURL    string
	Name           string
	Title          template.HTML
	CorpID         int64
	CorpLine       string // name [ticker], "" when unknown
	AllianceID     int64
	AllianceLine   string
	FactionName    string
	Security       string
	Birthday       string
	HasDescription bool
	Description    template.HTML // sanitized, same rules as mail bodies
	History        []pilotHistoryView
}

// handlePilot renders a stranger's public record. One of the
// viewer's own characters redirects to its full sheet instead,
// unless the owner asked for the public view (view=public).
func (app *Application) handlePilot(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Own characters belong on their full character sheet. The
	// exception is an explicit view=public, which the character
	// sheet's share block links to: the owner sees the public
	// page exactly as anyone else does, with a note saying so.
	own := app.isOwnCharacter(ctx, id)
	preview := own && r.URL.Query().Get("view") == "public"
	if own && !preview {
		http.Redirect(w, r, "/character/?character="+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}

	app.markGuessHit(ctx, pageWantPilot, id, 0)
	data.Pilot = app.loadPilotView(ctx, id)
	if data.Pilot != nil && preview {
		data.Pilot.OwnerPreview = true
	}
	pname := ""
	if data.Pilot != nil {
		pname = data.Pilot.Name
	}
	data.PilotIntel = app.loadPilotIntel(ctx, id, pname)
	data.PilotFleet = app.fleetRecord(ctx, "character", id)
	// Viewing the profile offers the pilot to the history
	// backfill, like meeting them in a reading does: the pass
	// completes their activity aggregates and brings their
	// participations into the kills store.
	app.notePilotsEncountered([]int64{id})
	if data.Pilot != nil && data.Pilot.State == "loading" {
		// loadPilotView queued the record; this only tells the
		// sync indicator the page waits on it.
		app.registerPageWant(ctx, pageWantPilot, id, 0)
	}
	if v := data.Pilot; v != nil && v.State == "ready" {
		data.HeadMeta = app.HeadMeta(module.PageMeta{
			Title:         v.Name,
			Description:   v.Name + ": corporation, security status and employment history on the public pilot record. EveSynapse EVE Online universe data.",
			CanonicalPath: "/pilot/",
			ImagePath:     "/pilot/card.png?character=" + strconv.FormatInt(id, 10),
		})
	}
	status := http.StatusOK
	if data.Pilot != nil && data.Pilot.State == "unknown" {
		status = http.StatusNotFound
	}
	app.render(ctx, w, status, "pilot.html", data)
}

// isOwnCharacter reports whether id is one of the signed-in
// user's linked characters.
func (app *Application) isOwnCharacter(ctx context.Context, id int64) bool {
	userID := app.userID(ctx)
	if userID == 0 {
		return false
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return false
	}
	for _, ch := range chars {
		if ch.CharacterID == id {
			return true
		}
	}
	return false
}

// loadPilotView builds the render model for a stranger's record
// from the pilot_records queue, noting (and bumping) the want
// when no settled record exists. Cache-only; shared by the page
// and its live-region fragment.
func (app *Application) loadPilotView(ctx context.Context, id int64) *pilotView {
	view := &pilotView{CharacterID: id, PortraitURL: portraitURL(id, 128), State: "loading"}

	rec, err := app.queries.GetPilotRecord(ctx, id)
	switch {
	case err == nil && rec.State == pilotStateReady && rec.Payload != "":
		if built, ok := buildPilotView(id, rec.Payload); ok {
			view = built
		} else {
			// Corrupt payload: requeue rather than strand the
			// page on the loading state forever.
			logging.Warnf("pilot: unreadable payload for %d; requeueing", id)
			if serr := app.setPilotRecord(ctx, db.SetPilotRecordParams{
				CharacterID: id, Payload: "", State: pilotStatePending, FetchedAt: sql.NullTime{},
			}); serr != nil {
				logging.Errorf("pilot: requeue %d: %v", id, serr)
			}
		}
	case err == nil && rec.State == pilotStateMissing:
		view.State = "missing"
	case !plausibleCharacterID(id) && (err != nil || rec.State != pilotStatePending):
		// Not a player character's ID and nothing queued for it:
		// there is nothing to wait for.
		view.State = "unknown"
	default:
		// No record yet, a pending one, or a read error: the want
		// is noted once so the worker fills it on a coming cycle.
		app.notePilotView(ctx, id, rec, err)
	}

	return view
}

// buildPilotView turns a stored payload into the render model.
func buildPilotView(id int64, payload string) (*pilotView, bool) {
	var p pilotPayload
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return nil, false
	}
	view := &pilotView{
		CharacterID: id,
		State:       "ready",
		PortraitURL: portraitURL(id, 128),
		Name:        p.Profile.Name,
		Title:       htmlsanitize.Title(p.Profile.Title),
		FactionName: p.FactionName,
	}
	if p.Corp.Name != "" {
		view.CorpID = p.Profile.CorporationID
		view.CorpLine = p.Corp.Name
		if p.Corp.Ticker != "" {
			view.CorpLine += " [" + p.Corp.Ticker + "]"
		}
	}
	if p.Alliance.Name != "" {
		view.AllianceID = p.Profile.AllianceID
		view.AllianceLine = p.Alliance.Name
		if p.Alliance.Ticker != "" {
			view.AllianceLine += " [" + p.Alliance.Ticker + "]"
		}
	}
	view.Security = fmt.Sprintf("%.2f", p.Profile.SecurityStatus)
	if t, err := time.Parse(time.RFC3339, p.Profile.Birthday); err == nil {
		view.Birthday = t.UTC().Format("2006-01-02")
	}
	if p.Profile.Description != "" {
		view.HasDescription = true
		view.Description = htmlsanitize.SanitizeLinked(htmlsanitize.DecodeEVEEscapes(p.Profile.Description), htmlsanitize.EVELinkPath)
	}
	view.History = buildPilotHistoryViews(p)
	return view, true
}

// reconcilePilotHistory repairs two real-world ESI quirks on stored
// employment histories so a pilot's previous corporation never appears
// as their current ("Present") stint:
//
//  1. Same-minute corp switches stored before RecordID tie-breaking:
//     when the final stints share an identical Start timestamp and one
//     of them matches Profile.CorporationID, place the current corp last.
//  2. Independent ESI cache lag between /characters/{id}/ and
//     /characters/{id}/corporationhistory/: when the final stint still
//     differs from Profile.CorporationID, mark that stale stint as ended
//     and append the current corporation from the profile.
func reconcilePilotHistory(p pilotPayload) []pilotHistoryRow {
	if len(p.History) == 0 {
		return nil
	}
	stints := make([]pilotHistoryRow, len(p.History))
	copy(stints, p.History)
	curCorp := p.Profile.CorporationID
	if curCorp <= 0 {
		return stints
	}
	last := len(stints) - 1
	if stints[last].CorpID == curCorp {
		return stints
	}

	// Case 1: repair already-stored same-minute tie-break inversions.
	lastStart := stints[last].Start
	if lastStart != "" {
		for i := last - 1; i >= 0 && stints[i].Start == lastStart; i-- {
			if stints[i].CorpID == curCorp {
				cur := stints[i]
				copy(stints[i:last], stints[i+1:last+1])
				stints[last] = cur
				stints[last-1].End = lastStart
				stints[last].End = ""
				return stints
			}
		}
	}

	// Case 2: ESI corporationhistory has not caught up to the profile's
	// current corporation yet. Close the previous stint honestly and
	// append the current corporation so history agrees with the profile.
	stints[last].End = "ended"
	stints = append(stints, pilotHistoryRow{
		CorpID:   curCorp,
		CorpName: p.Corp.Name,
		Start:    "",
		End:      "",
	})
	return stints
}

func buildPilotHistoryViews(p pilotPayload) []pilotHistoryView {
	stints := reconcilePilotHistory(p)
	out := make([]pilotHistoryView, 0, len(stints))
	for _, stint := range stints {
		row := pilotHistoryView{CorpID: stint.CorpID, CorpName: stint.CorpName, To: "Present"}
		if row.CorpName == "" {
			// An unresolved stint stays plain text rather than
			// linking a placeholder label at the corporation page.
			row.CorpName = "Unknown corporation"
			row.CorpID = 0
		}
		if stint.Start == "" {
			row.From = "Recent"
		} else if t, err := time.Parse(time.RFC3339, stint.Start); err == nil {
			row.From = t.UTC().Format("2006-01-02")
		}
		switch stint.End {
		case "":
			row.To = "Present"
		case "ended":
			row.To = "Ended"
		default:
			if t, err := time.Parse(time.RFC3339, stint.End); err == nil {
				row.To = t.UTC().Format("2006-01-02")
			}
		}
		out = append(out, row)
	}
	return out
}
