package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/netguard"
)

// Session keys. Values stored via scs are gob-encoded; keep them typed
// consistently (ints for the small local user IDs so GetInt works;
// the acting character ID goes through the int64 helpers below).
const (
	sessionAuthenticated = "authenticated"
	sessionUserID        = "user_id"
	sessionCharacterID   = "character_id"
	sessionCharacterName = "character_name"
	sessionOAuthState    = "oauth_state"
	sessionOAuthVerifier = "oauth_verifier"
	sessionIdentityLogin = "identity_login"
)

// sessionCharID reads the session's acting character ID. EVE IDs
// reach past 32 bits, so they are stored as int64
// (putSessionCharID); the int case serves sessions written before
// that, which age out within sessionLifetime.
func sessionCharID(sm *scs.SessionManager, ctx context.Context) int64 {
	switch v := sm.Get(ctx, sessionCharacterID).(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case int32:
		return int64(v)
	default:
		return 0
	}
}

// putSessionCharID stores the session's acting character ID as an
// int64: int(CharacterID) truncates EVE IDs on 32-bit platforms,
// corrupting which character the session acts as.
func putSessionCharID(sm *scs.SessionManager, ctx context.Context, id int64) {
	sm.Put(ctx, sessionCharacterID, id)
}

// pinSessionCharacter makes id/name the session's acting
// character, except on a hover prefetch. A prefetch changes
// nothing a view would (core_prefetch.go): it still renders the
// requested character's page for the swap cache, but the acting
// character only moves when the pilot actually opens the page.
// Every per-character page and the header switcher pin through
// here so the guard cannot be forgotten at one call site.
func (app *Application) pinSessionCharacter(ctx context.Context, id int64, name string) {
	if isPrefetch(ctx) {
		return
	}
	putSessionCharID(app.sessions, ctx, id)
	app.sessions.Put(ctx, sessionCharacterName, name)
}

// sessionLifetime is how long a sign-in lasts. The session slides
// (see slideSession), so the 30 days only run out after a month
// away, not a day after signing in.
const sessionLifetime = 30 * 24 * time.Hour

// slideSession keeps signed-in sessions alive while the user is
// active: once more than a day of the session's lifetime has
// elapsed, the token is renewed, pushing the deadline back out to
// a full sessionLifetime. Renewing also rotates the cookie token,
// which is why it happens at most once a day rather than on every
// request. The renewed token's cookie is written by LoadAndSave
// when it commits the session at the end of the request.
//
// The notifications icon's own check (notifyBadgePath) is not the
// user being active: a page left open asks on a timer, and that must
// not keep a session alive for ever.
func (app *Application) slideSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if r.URL.Path != notifyBadgePath && app.sessions.GetBool(ctx, sessionAuthenticated) {
			if deadline := app.sessions.Deadline(ctx); !deadline.IsZero() &&
				time.Until(deadline) < app.sessions.Lifetime-24*time.Hour {
				if err := app.sessions.RenewToken(ctx); err != nil {
					logging.Errorf("session: sliding renewal: %v", err)
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// https://login.eveonline.com/.well-known/oauth-authorization-server
const (
	eveIssuer       = "https://login.eveonline.com" // required `iss` claim (URI form)
	eveIssuerHost   = "login.eveonline.com"         // required `iss` claim (bare-host form)
	eveAudience     = "EVE Online"                  // required `aud` member, beside the client_id
	eveDiscoveryURL = "https://login.eveonline.com/.well-known/oauth-authorization-server"
)

// eveScopes is the single source of truth for the scopes requested at
// login: the full read ESI scope set plus the deliberate write
// exceptions below. The list is
// generated from the OAuth2 scope catalog in CCP's ESI OpenAPI document
// (GET https://esi.evetech.net/meta/openapi.json →
// components.securitySchemes), minus every mutating scope, anything
// whose name contains write_, send_, respond_, organize_, manage_ or
// open_window (write_contacts is excluded;
// esi-planets.manage_planets.v1
// is the one deliberate manage exception, see below). The user's
// developer-portal application has the same scopes enabled, so
// SSO grants exactly what is requested here. Already-linked
// characters keep their previously granted scopes until re-linked.
//
// One deliberate write exception: esi-fittings.write_fittings.v1
// IS requested, powering the fitting editor's "Save to EVE" button
// (POST /characters/{id}/fittings/). Characters linked before this
// scope was added get a 403 on that endpoint, which the handler
// reports as "please sign in again" instead of failing silently.
//
// One deliberate exception: esi-ui.open_window.v1 IS requested,
// powering the contract pages' "View in game" button (POST
// /ui/openwindow/contract/). It moves the player's own client
// window and nothing else, no game state changes hands, and
// the developer-portal application has it enabled. Characters
// linked before this scope was added hold no grant for it,
// which the handler reports as "sign in again to enable View in
// game" instead of failing silently.
//
// One deliberate exception: esi-ui.write_waypoint.v1 IS requested
// (optional, under Location and ship), powering the map's "Set
// destination" and "Send route" buttons (POST
// /ui/autopilot/waypoint/). Like open_window it moves only the
// player's own client -- the autopilot's destination and waypoints --
// and the developer-portal application must have it enabled.
// Characters linked before it hold no grant, which the map reports as
// "sign in again to send routes to the game".
//
// One deliberate exception: esi-fleets.write_fleet.v1 is on the list
// but never asked for at sign-up: the fleet_invites module is re-link
// only (moduleDef.RelinkOnly), so a fleet's boss is asked for it when
// they turn on invites from EveSynapse (POST /fleets/{id}/members/,
// fleet_invites.go). The developer portal must have it enabled before
// that re-link can succeed; until then only that re-link fails.
//
// One deliberate exception: esi-planets.manage_planets.v1
// IS requested. CCP publishes no read scope for planetary industry,
// manage_planets is the only scope gating the two colony GETs
// (/characters/{id}/planets and /characters/{id}/planets/{planet_id}),
// and no write endpoint hangs off it in the current ESI surface.
// The app only ever GETs colonies; EVE's consent screen still words
// the grant "manage your planetary installations". Characters linked
// before this scope was added get a 403 on the colonies endpoint,
// which the worker records as "PI not enabled" until they re-link
// (see planets_worker.go).
var eveScopes = []string{
	"esi-alliances.read_contacts.v1",
	"esi-assets.read_assets.v1",
	"esi-assets.read_corporation_assets.v1",
	"esi-calendar.read_calendar_events.v1",
	// Answering in-game events from the calendar page needs
	// respond_calendar_events (PUT
	// /characters/{id}/calendar/{event_id}/). Characters linked
	// before this scope was added are offered a sign-in instead.
	"esi-calendar.respond_calendar_events.v1",
	"esi-characters.read_agents_research.v1",
	"esi-characters.read_blueprints.v1",
	"esi-characters.read_contacts.v1",
	"esi-characters.read_corporation_roles.v1",
	"esi-characters.read_fatigue.v1",
	"esi-characters.read_fw_stats.v1",
	"esi-characters.read_loyalty.v1",
	"esi-characters.read_medals.v1",
	"esi-characters.read_notifications.v1",
	"esi-characters.read_standings.v1",
	"esi-characters.read_titles.v1",
	"esi-clones.read_clones.v1",
	"esi-clones.read_implants.v1",
	"esi-contracts.read_character_contracts.v1",
	"esi-contracts.read_corporation_contracts.v1",
	"esi-corporations.read_blueprints.v1",
	"esi-corporations.read_contacts.v1",
	"esi-corporations.read_container_logs.v1",
	"esi-corporations.read_corporation_membership.v1",
	"esi-corporations.read_divisions.v1",
	"esi-corporations.read_facilities.v1",
	"esi-corporations.read_fw_stats.v1",
	"esi-corporations.read_medals.v1",
	"esi-corporations.read_standings.v1",
	"esi-corporations.read_starbases.v1",
	"esi-corporations.read_structures.v1",
	"esi-corporations.read_titles.v1",
	"esi-corporations.track_members.v1",
	"esi-fittings.read_fittings.v1",
	"esi-fittings.write_fittings.v1",
	"esi-fleets.read_fleet.v1",
	"esi-fleets.write_fleet.v1",
	"esi-industry.read_character_jobs.v1",
	"esi-industry.read_character_mining.v1",
	"esi-industry.read_corporation_jobs.v1",
	"esi-industry.read_corporation_mining.v1",
	"esi-killmails.read_corporation_killmails.v1",
	"esi-killmails.read_killmails.v1",
	"esi-location.read_location.v1",
	"esi-location.read_online.v1",
	"esi-location.read_ship_type.v1",
	"esi-mail.read_mail.v1",
	// Marking mail read needs organize_mail (PUT
	// /characters/{id}/mail/{mail_id}/). Characters linked before
	// this scope was added get a 403, reported as "sign in again".
	"esi-mail.organize_mail.v1",
	// Composing/sending mail needs send_mail (POST
	// /characters/{id}/mail/). Same re-link note as above.
	"esi-mail.send_mail.v1",
	"esi-markets.read_character_orders.v1",
	"esi-markets.read_corporation_orders.v1",
	"esi-markets.structure_markets.v1",
	// The only "manage_" scope requested, see the eveScopes
	// comment: it gates the colony GETs and nothing else.
	"esi-planets.manage_planets.v1",
	"esi-planets.read_customs_offices.v1",
	"esi-search.search_structures.v1",
	"esi-skills.read_skillqueue.v1",
	"esi-skills.read_skills.v1",
	"esi-ui.open_window.v1",
	"esi-ui.write_waypoint.v1",
	"esi-universe.read_structures.v1",
	"esi-wallet.read_character_wallet.v1",
	"esi-wallet.read_corporation_wallets.v1",
	"esi.activity.char:read",
	"esi.cosmetic.char:read",
}

// loginHTTPClient serves the SSO/JWKS calls (auth.go) only. ESI has
// its own tuned client (esi.NewHTTPClient); the two never share. Its
// transport closes a connection whose path went dead (netguard), so
// token refreshes never queue behind one.
var loginHTTPClient = &http.Client{Timeout: 10 * time.Second, Transport: netguard.DefaultTransport()}

// eveOAuthConfig builds the EVE SSO OAuth2 config. The redirect URL must
// match the callback registered for the app at developers.eveonline.com
// character-for-character.
func eveOAuthConfig(cfg Config) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     cfg.eveClientID,
		ClientSecret: cfg.EVEClientSecret(),
		RedirectURL:  cfg.eveCallbackURL,
		Scopes:       eveScopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://login.eveonline.com/v2/oauth/authorize",
			TokenURL: "https://login.eveonline.com/v2/oauth/token",
		},
	}
}

// handleEVELogin starts the EVE SSO flow: it stores a random state in
// the session and redirects to CCP's authorize page. Also used by the
// "Link another character" button, the callback attaches the character
// to whichever account the session already holds.
func (app *Application) handleEVELogin(w http.ResponseWriter, r *http.Request) {
	if !app.cfg.SSOConfigured() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "EVE SSO is not configured yet: set EVE_CLIENT_ID / EVE_CLIENT_SECRET (see .env.example).")
		return
	}

	cfg := eveOAuthConfig(app.cfg)
	// A choice from the chooser (/auth/link): the features and extra
	// permissions by id. The server works the scopes out from the
	// declarations (never from scope strings sent by the browser), and a
	// link asks only for a subset of what the developer portal allows.
	if choice, ok := app.linkChoiceFromQuery(r.URL.Query()); ok {
		if choice.empty() {
			// A submitted choice with everything unticked: the chooser
			// again at zero. Never the full link, that is only for a
			// request with no choice in it at all.
			target := "/auth/link?submitted=1"
			if cid := r.URL.Query().Get("character"); cid != "" {
				target += "&character=" + url.QueryEscape(cid)
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		res, err := app.resolveLinkLenient(choice)
		if err != nil {
			http.Error(w, "Unknown feature or permission", http.StatusBadRequest)
			return
		}
		scopes := res.Scopes
		if id, perr := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64); perr == nil && id > 0 {
			// Linking more onto a character asks for what it already
			// granted too, so a grant never narrows.
			for _, ch := range app.sessionCharacters(r.Context()) {
				if ch.CharacterID == id {
					scopes = mergeScopes(scopes, strings.Fields(ch.Scopes))
				}
			}
		}
		cfg.Scopes = scopes
		if userID := app.userID(r.Context()); userID != 0 {
			app.rememberLink(r.Context(), userID, choice)
		} else if blob, err := json.Marshal(choice); err == nil {
			app.sessions.Put(r.Context(), sessionLinkChoice, string(blob))
		}
		// The sign-up theme step rides the same way: stored now for
		// a signed-in account, waiting in the session for a new one.
		// A theme never blocks a sign-up: an unreadable one is
		// simply not carried.
		if _, present := r.URL.Query()["tscheme"]; present {
			if prefs, ok := signupThemePrefs(r.URL.Query().Get("tscheme"), r.URL.Query().Get("ttype")); ok {
				if userID := app.userID(r.Context()); userID != 0 {
					if err := app.storeThemePrefs(r.Context(), userID, prefs); err != nil {
						logging.Errorf("link: store theme for user %d: %v", userID, err)
					}
				} else if blob, err := json.Marshal(prefs); err == nil {
					app.sessions.Put(r.Context(), sessionThemeChoice, string(blob))
				}
			}
		}
	} else {
		// No choice: every feature this build has, as before the chooser.
		cfg.Scopes = app.requestableScopes()
	}
	// A targeted re-link (?module=&character=) asks for the module's
	// missing scopes on top of the character's existing grants.
	if id := r.URL.Query().Get("module"); id != "" {
		scopes, ok := app.relinkScopesFor(r, id)
		if !ok {
			http.Error(w, "Unknown module or character", http.StatusBadRequest)
			return
		}
		cfg.Scopes = scopes
		// A re-link asked for from a page (a fleet that wants its
		// permissions) comes back to it.
		if next := r.URL.Query().Get("next"); next != "" && safeReturnPath(next) {
			app.sessions.Put(r.Context(), sessionReturnTo, next)
		}
	}
	// A signed-in player linking with no character named is adding
	// one: if EVE hands back a character already on the account, the
	// player is told how to pick another (auth_confirm.go).
	if app.userID(r.Context()) != 0 && r.URL.Query().Get("character") == "" && r.URL.Query().Get("module") == "" {
		app.sessions.Put(r.Context(), sessionLinkIntent, "add")
	} else {
		app.sessions.Remove(r.Context(), sessionLinkIntent)
	}
	app.sessions.PopString(r.Context(), sessionIdentityLogin)
	app.sessions.Remove(r.Context(), sessionPilotEntry)
	app.authorizeRedirect(w, r, cfg)
}

// handleEVELoginIdentity starts the plain login: an EVE SSO round
// trip that asks for no scopes at all, so it proves only who the
// pilot is. The callback (finishIdentityLogin) lands a character
// that is already linked on its existing account and leaves its
// stored tokens and granted scopes untouched, logging in must
// never widen or narrow what sign-up chose. A character with no
// account yet is sent to the chooser to sign up properly.
func (app *Application) handleEVELoginIdentity(w http.ResponseWriter, r *http.Request) {
	if !app.cfg.SSOConfigured() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "EVE SSO is not configured yet: set EVE_CLIENT_ID / EVE_CLIENT_SECRET (see .env.example).")
		return
	}
	cfg := eveOAuthConfig(app.cfg)
	cfg.Scopes = nil
	app.sessions.Remove(r.Context(), sessionPilotEntry)
	app.sessions.Put(r.Context(), sessionIdentityLogin, "1")
	app.authorizeRedirect(w, r, cfg)
}

// finishIdentityLogin completes a plain login after the callback
// has verified who the character is. Anything that is not a plain
// return to an existing, healthy link is handed to the flow that
// handles it: the chooser for a sign-up or an owner change, the
// full re-link for a dead token. Stored tokens and scopes are
// never touched here.
func (app *Application) finishIdentityLogin(w http.ResponseWriter, r *http.Request, characterID int64, characterName, ownerHash string) {
	ctx := r.Context()
	userID, target := app.identityLogin(ctx, characterID, ownerHash)
	// A sign-in waiting on /auth/confirm (the player chose to add it
	// to an existing account) goes back there once signed in.
	waiting := app.pendingLinkWaiting(ctx, characterID)
	switch {
	case target == "/auth/link" && waiting:
		app.flash(ctx, characterName+" is not on an EveSynapse account either. Sign in with a character that is, or create a new account.")
		http.Redirect(w, r, "/auth/confirm", http.StatusSeeOther)
		return
	case target == "/auth/link":
		app.flash(ctx, characterName+" is not on an EveSynapse account yet. If your account uses a different character, sign in with that one. Otherwise pick what you want to use EveSynapse for below to create one.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	case target != "":
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if waiting {
		app.sessions.Put(ctx, sessionReturnTo, "/auth/confirm")
	}
	logging.Infof("sso: identity login for character %d (%s) on user %d", characterID, characterName, userID)
	app.markCharacterPriority(characterID)
	if err := app.sessions.RenewToken(ctx); err != nil {
		logging.Errorf("sso identity login: renew session token: %v", err)
	}
	app.sessions.Put(ctx, sessionAuthenticated, true)
	app.sessions.Put(ctx, sessionUserID, int(userID))
	putSessionCharID(app.sessions, ctx, characterID)
	app.sessions.Put(ctx, sessionCharacterName, characterName)
	app.recorder().tick(statsEventSignIn)
	app.armSecondFactor(ctx, userID)
	http.Redirect(w, r, app.signInTarget(ctx), http.StatusSeeOther)
}

// relinkScopesFor resolves a targeted re-link request: the module must
// be known to the scope surfaces (manifest or module declaration) and the character must be linked to the session's
// account. ok is false otherwise, so one cannot probe other accounts'
// characters.
func (app *Application) relinkScopesFor(r *http.Request, moduleID string) (scopes []string, ok bool) {
	m, found := relinkModule(moduleID)
	if !found || len(m.Scopes) == 0 {
		return nil, false
	}
	characterID, err := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64)
	if err != nil {
		return nil, false
	}
	for _, ch := range app.sessionCharacters(r.Context()) {
		if ch.CharacterID == characterID {
			return relinkScopes(ch.Scopes, m), true
		}
	}
	return nil, false
}

// relinkModule is what a targeted re-link for id asks for: a module's
// declaration, or the fleet's permissions, which are scopes of other
// features asked for together and nothing more.
func relinkModule(id string) (moduleDef, bool) {
	if id != fleetPilotModule {
		return moduleByID(id)
	}
	m := moduleDef{ID: fleetPilotModule}
	for _, s := range fleetPilotScopes {
		m.Scopes = append(m.Scopes, scopeUse{Scope: s})
	}
	return m, true
}

// newOAuthState returns 32 random bytes hex-encoded (64 chars).
func newOAuthState() (string, error) {
	return module.NewOAuthState()
}

// newPKCEVerifier returns a fresh PKCE code_verifier (RFC 7636):
// 32 random bytes, base64url-encoded without padding, 43
// characters, inside the RFC's 43–128 range and drawn from its
// unreserved set.
func newPKCEVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// pkceChallenge derives the S256 code_challenge for a verifier:
// base64url(SHA-256(verifier)), no padding (RFC 7636 §4.2).
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorizeRedirect starts an SSO round trip for cfg: it stores a
// fresh single-use state and PKCE verifier in the session and
// redirects to CCP's authorize page, carrying the state and the
// verifier's S256 challenge. The callback requires the verifier
// before it will exchange the code (handleEVECallback), so an
// authorize redirect that did not start here cannot complete.
func (app *Application) authorizeRedirect(w http.ResponseWriter, r *http.Request, cfg *oauth2.Config) {
	state, err := newOAuthState()
	if err != nil {
		logging.Errorf("sso: generate state: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	verifier, err := newPKCEVerifier()
	if err != nil {
		logging.Errorf("sso: generate PKCE verifier: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	app.sessions.Put(r.Context(), sessionOAuthState, state)
	app.sessions.Put(r.Context(), sessionOAuthVerifier, verifier)
	http.Redirect(w, r, cfg.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", pkceChallenge(verifier)),
		oauth2.SetAuthURLParam("code_challenge_method", "S256")), http.StatusFound)
}

// handleEVECallback completes the flow: state check, code exchange,
// JWT verification against CCP's JWKS, then account/character
// persistence and session sign-in. Failures bounce home with a short
// ?error= code that the home page turns into a friendly message; the
// real error goes to the server log only. Tokens, codes and the client
// secret are never logged and never shown to the browser.
func (app *Application) handleEVECallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	fail := func(code string) {
		http.Redirect(w, r, "/?error="+code, http.StatusSeeOther)
	}

	// CCP-side failure (e.g. the player clicked Cancel: error=
	// access_denied). Only the error code is logged, never the code.
	if cerr := q.Get("error"); cerr != "" {
		logging.Warnf("sso callback: CCP returned error=%s", cerr)
		fail("denied")
		return
	}
	if !app.cfg.SSOConfigured() {
		fail("unconfigured")
		return
	}

	// State is single-use: read it, clear it, then constant-time compare.
	want := app.sessions.GetString(ctx, sessionOAuthState)
	app.sessions.Remove(ctx, sessionOAuthState)
	got := q.Get("state")
	if want == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		logging.Warnf("sso callback: state mismatch")
		fail("state")
		return
	}

	code := q.Get("code")
	if code == "" {
		logging.Warnf("sso callback: missing authorization code")
		fail("denied")
		return
	}

	// The PKCE verifier is single-use like the state: read it,
	// clear it, and never exchange without it. A callback whose
	// session holds no verifier did not start at authorizeRedirect
	// (or its verifier was already spent).
	verifier := app.sessions.GetString(ctx, sessionOAuthVerifier)
	app.sessions.Remove(ctx, sessionOAuthVerifier)
	if verifier == "" {
		logging.Warnf("sso callback: missing PKCE verifier")
		fail("exchange")
		return
	}

	// The exchange runs on the shared SSO client (10s timeout),
	// like the refresh path: the default client would wait forever
	// on a hung CCP.
	exchangeCtx := context.WithValue(ctx, oauth2.HTTPClient, loginHTTPClient)
	token, err := eveOAuthConfig(app.cfg).Exchange(exchangeCtx, code,
		oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		logging.Warnf("sso callback: token exchange failed: %v", err)
		fail("exchange")
		return
	}
	// From here on `token` holds the access/refresh tokens: never log it.

	characterID, characterName, grantedScopes, ownerHash, err := app.verifyAccessToken(ctx, token.AccessToken)
	if err != nil {
		logging.Warnf("sso callback: access token verification failed: %v", err)
		fail("verify")
		return
	}

	// A plain login ends here: it never links, never stores the
	// (scopeless) token, and never creates an account.
	if app.sessions.GetString(ctx, sessionIdentityLogin) != "" {
		app.sessions.Remove(ctx, sessionIdentityLogin)
		if app.sessions.PopString(ctx, sessionPilotEntry) != "" {
			app.finishPilotSignIn(w, r, characterID, characterName, ownerHash)
			return
		}
		app.finishIdentityLogin(w, r, characterID, characterName, ownerHash)
		return
	}

	in := linkCharacterInput{
		CharacterID:  characterID,
		Name:         characterName,
		Scopes:       grantedScopes,
		OwnerHash:    ownerHash,
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		TokenExpiry:  sql.NullTime{Time: token.Expiry.UTC(), Valid: !token.Expiry.IsZero()},
	}

	app.routeVerifiedSignIn(w, r, in)
}

// handleSignOut destroys the session server-side and expires the cookie.
func (app *Application) handleSignOut(w http.ResponseWriter, r *http.Request) {
	if err := app.sessions.Destroy(r.Context()); err != nil {
		logging.Errorf("sign out: destroy session: %v", err)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// DevLoginEnabled reports whether the config opted into the
// dev-only sign-in stub (DEV_LOGIN=1). The /dev-login route itself
// lives in internal/devtools and is only registered by the dev
// entrypoint (cmd/evesynapse-dev); the release binary never
// registers it.
func DevLoginEnabled(app *Application) bool {
	return app.cfg.devLogin
}

// DevSignIn marks the session authenticated as the dev stub user,
// without EVE SSO. Called only by the dev-only /dev-login route
// (internal/devtools): never enable it on a deployment anyone else can
// reach.
//
// A plain function, not a method of Application, on purpose: templates
// reach types by reflection, so the linker keeps every exported method
// in every binary, while a function nothing in the release build calls
// is dropped.
func DevSignIn(ctx context.Context, app *Application) {
	app.sessions.Put(ctx, sessionAuthenticated, true)
	app.sessions.Put(ctx, sessionCharacterName, "Dev Capsuleer (stub)")
}

// ---------------------------------------------------------------------------
// Access-token (JWT) verification against CCP's published keys.
// ---------------------------------------------------------------------------

// jwksCache lazily resolves CCP's JWKS URI from the discovery document
// and caches the RSA public keys by kid, refreshing when an unknown kid
// shows up (key rotation).
type jwksCache struct {
	mu      sync.Mutex
	jwksURI string
	keys    map[string]*rsa.PublicKey
}

func (c *jwksCache) keyFor(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key, ok := c.keys[kid]; ok {
		return key, nil
	}
	if err := c.refreshLocked(ctx); err != nil {
		return nil, err
	}
	key, ok := c.keys[kid]
	if !ok {
		return nil, fmt.Errorf("no JWKS key for kid %q", kid)
	}
	return key, nil
}

// refreshLocked fetches the discovery document (once) and the JWKS.
// Callers must hold c.mu.
func (c *jwksCache) refreshLocked(ctx context.Context) error {
	if c.jwksURI == "" {
		uri, err := fetchJWKSURI(ctx)
		if err != nil {
			return err
		}
		c.jwksURI = uri
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.jwksURI, nil)
	if err != nil {
		return err
	}
	resp, err := loginHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch JWKS: status %d", resp.StatusCode)
	}

	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return fmt.Errorf("decode JWKS: %w", err)
	}

	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		pub, err := publicKeyFromJWK(k.N, k.E)
		if err != nil {
			return fmt.Errorf("parse JWKS key %q: %w", k.Kid, err)
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return errors.New("JWKS contained no RSA keys")
	}
	c.keys = keys
	return nil
}

func fetchJWKSURI(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, eveDiscoveryURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := loginHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch discovery document: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch discovery document: status %d", resp.StatusCode)
	}
	var doc struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", fmt.Errorf("decode discovery document: %w", err)
	}
	if doc.JWKSURI == "" {
		return "", errors.New("discovery document has no jwks_uri")
	}
	return doc.JWKSURI, nil
}

// publicKeyFromJWK builds an RSA public key from the base64url modulus
// and exponent of a JWK.
func publicKeyFromJWK(nB64, eB64 string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil {
		return nil, fmt.Errorf("decode modulus: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil {
		return nil, fmt.Errorf("decode exponent: %w", err)
	}
	eBig := new(big.Int).SetBytes(eBytes)
	if !eBig.IsInt64() || eBig.Int64() <= 0 || eBig.Int64() > (1<<31) {
		return nil, errors.New("exponent out of range")
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: int(eBig.Int64()),
	}, nil
}

// verifyAccessToken validates an EVE SSO access token (RS256 JWT)
// against CCP's JWKS and extracts the character it belongs to. It
// makes the four checks the ESI docs require of an EVE JWT:
// signature (RS256, pinned kid), issuer, expiry, and audience. It
// returns the character ID, the character name from the `name` claim,
// the granted scopes (from the `scp` claim), and the character owner
// hash from the `owner` claim (empty when CCP didn't send one).
func (app *Application) verifyAccessToken(ctx context.Context, accessToken string) (characterID int64, characterName, scopes, ownerHash string, err error) {
	claims := jwt.MapClaims{}
	_, err = jwt.ParseWithClaims(accessToken, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method %v", t.Header["alg"])
		}
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("token header has no kid")
		}
		return app.jwks.keyFor(ctx, kid)
	}, jwt.WithValidMethods([]string{"RS256"}))
	if err != nil {
		return 0, "", "", "", err
	}

	// The issuer is the SSO host, bare or as a URI: CCP sends
	// either form, and both name the same login server.
	iss, err := claims.GetIssuer()
	if err != nil || (iss != eveIssuer && iss != eveIssuerHost) {
		return 0, "", "", "", fmt.Errorf("unexpected issuer %q", iss)
	}

	// Expiry is checked explicitly rather than trusted to the JWT
	// library's defaults: an access token without a valid expiry
	// is not a token this app accepts.
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil || !time.Now().Before(exp.Time) {
		return 0, "", "", "", errors.New("token is expired or has no expiry")
	}

	// The audience must name this app (its client_id) and EVE
	// Online: a token minted for another client is not ours to
	// accept, even signed by the same keys.
	aud, err := claims.GetAudience()
	if err != nil {
		return 0, "", "", "", fmt.Errorf("read aud claim: %w", err)
	}
	if !audContains(aud, app.cfg.eveClientID) || !audContains(aud, eveAudience) {
		return 0, "", "", "", errors.New("token audience is not this application")
	}

	sub, err := claims.GetSubject()
	if err != nil {
		return 0, "", "", "", fmt.Errorf("read sub claim: %w", err)
	}
	// sub looks like "CHARACTER:EVE:123456789".
	parts := strings.Split(sub, ":")
	if len(parts) != 3 || parts[0] != "CHARACTER" || parts[1] != "EVE" {
		return 0, "", "", "", fmt.Errorf("unexpected sub claim format")
	}
	characterID, err = strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return 0, "", "", "", fmt.Errorf("parse character id from sub: %w", err)
	}

	characterName, _ = claims["name"].(string)
	// The owner hash identifies the EVE account currently owning
	// the character; it changes when the character is transferred.
	ownerHash, _ = claims["owner"].(string)

	switch scp := claims["scp"].(type) {
	case string:
		scopes = strings.TrimSpace(scp)
	case []string:
		scopes = strings.Join(scp, " ")
	case []any:
		granted := make([]string, 0, len(scp))
		for _, s := range scp {
			if str, ok := s.(string); ok && str != "" {
				granted = append(granted, str)
			}
		}
		scopes = strings.Join(granted, " ")
	}
	return characterID, characterName, scopes, ownerHash, nil
}

// audContains reports whether want is one of the token's audiences.
// An empty want never matches: with no client_id configured there
// is no audience this app may accept.
func audContains(aud jwt.ClaimStrings, want string) bool {
	if want == "" {
		return false
	}
	for _, a := range aud {
		if a == want {
			return true
		}
	}
	return false
}
