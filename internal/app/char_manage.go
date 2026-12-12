package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Character management + header switcher. One account can
// link dozens of characters; these are the tools to run that fleet:
// the /characters/ page (link health, tags, unlink) and the topbar
// switcher that chooses which character the per-character pages
// act on.
// ---------------------------------------------------------------------------

// charactersView is the /characters/ page model.
type charactersView struct {
	Chars         []managedCharacter
	ConfirmUnlink *managedCharacter // set by ?confirm_unlink=<id>
	Linked        int               // characters in the ok state
	Relink        int               // characters needing a fresh sign-in
}

// managedCharacter is one row of the management page.
type managedCharacter struct {
	ID           int64
	Name         string
	PortraitURL  string
	CorpID       int64
	CorpName     string // "" when unknown
	Tags         string
	State        string // link_state as stored
	StateLabel   string // "Linked" | "Re-link needed"
	StateDetail  string // why a re-link is needed ("" when linked)
	PINotEnabled bool   // planetary scope missing on this login; re-link enables PI
	Since        string // link_state_at, when parked
	Snapshots    int    // stored snapshot rows
	Fresh        int    // of those, inside their cache window
	Newest       string // newest fetched_at as an age ("5m ago"), empty when none
	Active       bool   // the session's acting character
}

// portraitURL is the CCP image-server portrait for a character.
func portraitURL(characterID int64, size int) string {
	return fmt.Sprintf("https://images.evetech.net/characters/%d/portrait?size=%d", portraitOf(characterID), size)
}

// switcherEntries builds the header switcher model for the
// signed-in account: every linked character, the acting one
// marked. The acting character is the session's pick when it is
// still linked, else the first linked character, the same
// fallback the per-character pages use. A nil result (signed out,
// dev session, no characters, DB trouble) hides the switcher.
func (app *Application) switcherEntries(ctx context.Context) []switcherEntry {
	return app.switcherEntriesFor(ctx, app.sessionCharacters(ctx))
}

// sessionCharacters lists the characters linked to the signed-in
// account (nil when signed out, on a dev session, or on DB
// trouble). render reads it once for both the switcher and the
// admin check.
type reqUserCharsKey struct{}

type reqUserChars struct {
	userID int64
	loaded bool
	chars  []db.Character
}

// withReqUserChars attaches a request-scoped character cache slot so
// page handlers and fillShell share one ListCharactersByUser read.
func withReqUserChars(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), reqUserCharsKey{}, &reqUserChars{})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (app *Application) userCharacters(ctx context.Context, userID int64) ([]db.Character, error) {
	if userID == 0 {
		return nil, nil
	}
	slot, _ := ctx.Value(reqUserCharsKey{}).(*reqUserChars)
	if slot != nil && slot.loaded && slot.userID == userID {
		return slot.chars, nil
	}
	characters, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if slot != nil {
		slot.userID = userID
		slot.chars = characters
		slot.loaded = true
	}
	return characters, nil
}

func (app *Application) sessionCharacters(ctx context.Context) []db.Character {
	userID := app.userID(ctx)
	if userID == 0 {
		return nil
	}
	characters, err := app.userCharacters(ctx, userID)
	if err != nil {
		return nil
	}
	return characters
}

// switcherEntriesFor builds the switcher model from an account's
// characters.
func (app *Application) switcherEntriesFor(ctx context.Context, characters []db.Character) []switcherEntry {
	if len(characters) == 0 {
		return nil
	}
	acting := app.actingCharacterID(ctx, characters)
	entries := make([]switcherEntry, 0, len(characters))
	for _, ch := range characters {
		entries = append(entries, switcherEntry{
			ID:          ch.CharacterID,
			Name:        ch.Name,
			Tags:        ch.Tags,
			PortraitURL: portraitURL(ch.CharacterID, 32),
			Active:      ch.CharacterID == acting,
			Relink:      !characterSyncs(ch),
		})
	}
	return entries
}

// actingCharacterID resolves the session's acting character
// against the account's linked characters: the session pick when
// still linked, else the first linked character (0 when none).
func (app *Application) actingCharacterID(ctx context.Context, characters []db.Character) int64 {
	if sid := sessionCharID(app.sessions, ctx); sid != 0 {
		for _, ch := range characters {
			if ch.CharacterID == sid {
				return sid
			}
		}
	}
	if len(characters) > 0 {
		return characters[0].CharacterID
	}
	return 0
}

// handleCharacters renders the management page: link health,
// freshness, tags, and unlink for every character on the account.
func (app *Application) handleCharacters(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)

	userID := app.userID(ctx)
	if userID == 0 {
		// Dev-login sessions carry no user; nothing to manage.
		data.CharactersPage = &charactersView{}
		app.render(ctx, w, http.StatusOK, "characters.html", data)
		return
	}

	characters, err := app.userCharacters(ctx, userID)
	if err != nil {
		logging.Errorf("characters: list for user %d: %v", userID, err)
		data.Error = "Could not load your characters; check the server log."
		app.render(ctx, w, http.StatusOK, "characters.html", data)
		return
	}

	view := &charactersView{}
	acting := app.actingCharacterID(ctx, characters)
	confirmID, _ := strconv.ParseInt(r.URL.Query().Get("confirm_unlink"), 10, 64)
	for _, ch := range characters {
		row := app.managedCharacterRow(ctx, ch, acting)
		if row.State == linkStateOK {
			view.Linked++
		} else {
			view.Relink++
		}
		if confirmID != 0 && ch.CharacterID == confirmID {
			confirm := row
			view.ConfirmUnlink = &confirm
		}
		view.Chars = append(view.Chars, row)
	}
	data.CharactersPage = view
	app.render(ctx, w, http.StatusOK, "characters.html", data)
}

// managedCharacterRow assembles one management row: corporation
// and freshness come from local rows only (the worker-resolved
// corp mapping and the corp-info snapshot, the snapshot table).
func (app *Application) managedCharacterRow(ctx context.Context, ch db.Character, acting int64) managedCharacter {
	row := managedCharacter{
		ID:          ch.CharacterID,
		Name:        ch.Name,
		PortraitURL: portraitURL(ch.CharacterID, 64),
		Tags:        ch.Tags,
		State:       ch.LinkState,
		Newest:      "—",
		Active:      ch.CharacterID == acting,
	}
	switch ch.LinkState {
	case linkStateTokenDead:
		row.StateLabel = "Sign in again"
		row.StateDetail = "The saved EVE sign-in for this character stopped working. Sign the character in again to resume syncing."
	case linkStateOwnerChanged:
		row.StateLabel = "Re-link needed"
		row.StateDetail = "This character changed EVE accounts since it was linked. Sign it in again to confirm you control it; syncing is paused until then."
	case linkStateNotAllowed:
		row.StateLabel = "Sync paused"
		row.StateDetail = "No character on this account belongs to an allowed corporation or alliance for this instance."
	default:
		row.StateLabel = "Linked"
	}
	if ch.LinkStateAt.Valid {
		row.Since = rfc3339(ch.LinkStateAt.Time)
	}

	if mapping, err := app.queries.GetCharacterCorporation(ctx, ch.CharacterID); err == nil {
		row.CorpID = mapping.CorporationID
		row.CorpName = fmt.Sprintf("Corporation #%d", mapping.CorporationID)
		var info struct {
			Name string `json:"name"`
		}
		if app.loadCorpSnapshot(ctx, ch.CharacterID, esi.SnapCorpInfo, &info) && info.Name != "" {
			row.CorpName = info.Name
		}
	}

	// Planetary industry enablement: the link itself
	// is healthy, but its scope grant predates the planetary
	// scope, so colonies stay dark until a fresh sign-in.
	row.PINotEnabled = app.piNotEnabled(ctx, ch)

	snaps, err := app.queries.ListSnapshotMetaByCharacter(ctx, ch.CharacterID)
	if err == nil {
		row.Snapshots = len(snaps)
		var newest time.Time
		for _, snap := range snaps {
			if esi.CacheWindowOpen(snap.CachedUntil) {
				row.Fresh++
			}
			if snap.FetchedAt.After(newest) {
				newest = snap.FetchedAt
			}
		}
		if !newest.IsZero() {
			row.Newest = agoLabel(time.Since(newest))
		}
	}
	return row
}

// handleCharacterSwitch sets the session's acting character (the
// header switcher's target). Ownership is verified against the
// account; the browser returns to the page it came from.
func (app *Application) handleCharacterSwitch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	characterID, _ := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64)
	var switched int64
	if userID != 0 && characterID != 0 {
		if ch, err := app.queries.GetCharacter(ctx, characterID); err == nil && ch.UserID == userID {
			app.pinSessionCharacter(ctx, characterID, ch.Name)
			switched = characterID
		}
	}
	target := "/"
	if ref := r.Header.Get("Referer"); ref != "" {
		if u, err := url.Parse(ref); err == nil &&
			(u.Host == "" || u.Host == r.Host) &&
			safeLocalNext(u.Path) &&
			!strings.ContainsAny(u.RawQuery, "\r\n") {
			target = u.Path
			if u.Path == "/map/" {
				target = mapAfterSwitch(ctx, app, u.Query(), switched)
			} else if u.RawQuery != "" {
				target += "?" + u.RawQuery
			}
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// mapAfterSwitch is where the map reopens after a character switch:
// the same layers, data and route, but centred on the newly active
// character's last known system rather than the old place and view.
func mapAfterSwitch(ctx context.Context, app *Application, q url.Values, characterID int64) string {
	q.Del("region")
	q.Del("system")
	q.Del("view")
	var loc esi.Location
	if characterID != 0 && app.loadCorpSnapshot(ctx, characterID, esi.SnapLocation, &loc) && isKSpaceSystem(loc.SolarSystemID) {
		q.Set("system", strconv.FormatInt(loc.SolarSystemID, 10))
	}
	if len(q) == 0 {
		return "/map/"
	}
	return "/map/?" + q.Encode()
}

// handleCharacterTags saves one character's free-text tags.
func (app *Application) handleCharacterTags(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	if userID == 0 {
		http.Redirect(w, r, "/characters/", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/characters/", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character_id"), 10, 64)
	tags := normalizeTags(r.FormValue("tags"))
	if characterID != 0 {
		if err := app.queries.SetCharacterTags(ctx, db.SetCharacterTagsParams{
			Tags:        tags,
			CharacterID: characterID,
			UserID:      userID,
		}); err != nil {
			logging.Errorf("characters: set tags for character %d: %v", characterID, err)
		}
	}
	http.Redirect(w, r, "/characters/", http.StatusSeeOther)
}

// normalizeTags tidies a free-text tag string: trims, collapses
// runs of whitespace, and caps the length so the switcher stays
// readable.
func normalizeTags(raw string) string {
	tags := strings.Join(strings.Fields(raw), " ")
	if len(tags) > 140 {
		tags = strings.TrimSpace(tags[:140])
	}
	return tags
}

// handleCharacterUnlink removes a character from the account: the
// character row (and with it, by cascade, its snapshots, fetch
// state, corp mapping and detail stores) is deleted. The confirm
// step lives on the management page (?confirm_unlink=<id>); this
// POST is the destructive half. The confirm form's revoke box
// (ticked by default) asks for full disconnection as well: the
// character's refresh token is revoked at CCP before the local
// delete, best-effort, never blocking the unlink. If the
// character was the acting one, the session falls back to the
// first remaining character, or to a clean empty state when it
// was the last one.
func (app *Application) handleCharacterUnlink(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	if userID == 0 {
		http.Redirect(w, r, "/characters/", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/characters/", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character_id"), 10, 64)
	if characterID == 0 {
		http.Redirect(w, r, "/characters/", http.StatusSeeOther)
		return
	}

	// Full disconnection when the confirm form's revoke box was
	// ticked: revoke the character's refresh token at CCP before
	// its local rows go. Only for a character this account owns,
	// the delete below no-ops on anyone else's, and their token is
	// never ours to revoke.
	if _, revoke := r.Form["revoke_token"]; revoke {
		if ch, err := app.queries.GetCharacter(ctx, characterID); err != nil {
			logging.Errorf("characters: unlink revoke: load character %d for user %d: %v", characterID, userID, err)
		} else if ch.UserID == userID {
			app.revokeCharacterTokenAtCCP(ctx, ch)
		}
	}

	if err := app.queries.DeleteCharacter(ctx, db.DeleteCharacterParams{
		CharacterID: characterID,
		UserID:      userID,
	}); err != nil {
		logging.Errorf("characters: unlink character %d for user %d: %v", characterID, userID, err)
		http.Redirect(w, r, "/characters/", http.StatusSeeOther)
		return
	}
	logging.Infof("characters: user %d unlinked character %d (tokens and snapshots deleted)", userID, characterID)

	// Acting-character fallback: only when the removed character
	// was the session's pick.
	if sessionCharID(app.sessions, ctx) == characterID {
		remaining, err := app.queries.ListCharactersByUser(ctx, userID)
		if err == nil && len(remaining) > 0 {
			putSessionCharID(app.sessions, ctx, remaining[0].CharacterID)
			app.sessions.Put(ctx, sessionCharacterName, remaining[0].Name)
		} else {
			putSessionCharID(app.sessions, ctx, 0)
			app.sessions.Put(ctx, sessionCharacterName, "")
		}
	}
	http.Redirect(w, r, "/characters/", http.StatusSeeOther)
}
