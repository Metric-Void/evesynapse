package discord

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	dc "evesynapse/internal/discord"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Connecting a Discord account (internal/discord). A signed-in user is
// sent to Discord, approves, and comes back with a code; the code is
// traded for the account's id and name, which are stored against the
// EveSynapse account. That is all that is kept: the Discord token is
// used once and dropped, so nothing here can act as the user on
// Discord.
//
// The link is what the Discord features hang off: notifications as
// direct messages (discord_notify.go) and roles in the servers the
// bot is in (discord_roles.go, discord_servers.go).
// ---------------------------------------------------------------------------

// sessionDiscordState holds the sign-in's single-use state value.
const sessionDiscordState = "discord_oauth_state"

// sessionDiscordVerifier holds the sign-in's single-use PKCE
// verifier: stored when the sign-in starts, spent when it returns.
const sessionDiscordVerifier = "discord_oauth_verifier"

// discordCanLink reports whether "Connect Discord" is offered.
func (app *mod) discordCanLink() bool {
	return app.discord != nil && app.discord.Config().CanLink()
}

// discordLinkFor returns the account's link, if it has one.
func (app *mod) discordLinkFor(r *http.Request, userID int64) (db.DiscordLink, bool) {
	link, err := app.queries.GetDiscordLink(r.Context(), userID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("discord: link of user %d: %v", userID, err)
		}
		return db.DiscordLink{}, false
	}
	return link, true
}

// discordSettingsPath is where the Discord section lives, and where
// its actions come back to.
const discordSettingsPath = "/settings#notifications"

func (app *mod) handleDiscordConnect(w http.ResponseWriter, r *http.Request) {
	app.sessions.Remove(r.Context(), sessionDiscordInstall)
	if !app.discordCanLink() {
		app.flash(r.Context(), "Discord is not set up on this server.")
		http.Redirect(w, r, discordSettingsPath, http.StatusSeeOther)
		return
	}
	state, err := module.NewOAuthState()
	if err != nil {
		logging.Errorf("discord: generate state: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	verifier, err := dc.NewVerifier()
	if err != nil {
		logging.Errorf("discord: generate PKCE verifier: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	app.sessions.Put(r.Context(), sessionDiscordState, state)
	app.sessions.Put(r.Context(), sessionDiscordVerifier, verifier)
	http.Redirect(w, r, app.discord.AuthURL(state, dc.CodeChallenge(verifier)), http.StatusFound)
}

func (app *mod) handleDiscordCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	back := app.flashBack(w, r, discordSettingsPath)
	userID := app.userID(ctx)

	// State is single-use: read it, clear it, then constant-time compare.
	want := app.sessions.GetString(ctx, sessionDiscordState)
	app.sessions.Remove(ctx, sessionDiscordState)
	owner := app.sessions.PopString(ctx, sessionDiscordInstall)
	got := q.Get("state")
	if want == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		logging.Warnf("discord callback: state mismatch")
		back("Connecting Discord did not complete. Please try again.")
		return
	}
	if !app.discordCanLink() || userID == 0 {
		back("Discord is not set up on this server.")
		return
	}
	// The user pressed Cancel on Discord's page, or Discord refused.
	// Only the error code is logged.
	if derr := q.Get("error"); derr != "" {
		logging.Warnf("discord callback: Discord returned error=%s", derr)
		back("Discord was not connected.")
		return
	}
	code := q.Get("code")
	if code == "" {
		back("Discord was not connected.")
		return
	}
	// The PKCE verifier is single-use like the state: read it, clear
	// it, and never exchange a code without it. A return whose
	// session holds none did not start at the connect or install
	// handlers (or its verifier was already spent).
	verifier := app.sessions.PopString(ctx, sessionDiscordVerifier)
	if verifier == "" {
		logging.Warnf("discord callback: missing PKCE verifier")
		back("Connecting Discord did not complete. Please try again.")
		return
	}
	// A director coming back from adding the bot to a server
	// (discord_servers.go) lands here too.
	if owner != "" {
		app.discordFinishInstall(w, r, userID, owner, code, verifier)
		return
	}
	account, token, err := app.discord.Identify(ctx, code, verifier)
	if err != nil {
		logging.Errorf("discord callback: identify for user %d: %v", userID, err)
		back("Discord could not confirm the account. Please try again.")
		return
	}

	tx, err := app.db.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		qtx := app.queries.WithTx(tx)
		if err = qtx.DeleteOtherDiscordLinks(ctx, db.DeleteOtherDiscordLinksParams{DiscordID: account.ID, UserID: userID}); err == nil {
			err = qtx.UpsertDiscordLink(ctx, db.UpsertDiscordLinkParams{
				UserID: userID, DiscordID: account.ID, Username: module.Clip(account.DisplayName(), 100), LinkedAt: time.Now().UTC(),
			})
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		logging.Errorf("discord callback: store link for user %d: %v", userID, err)
		back("The Discord account could not be saved; check the server log.")
		return
	}
	// The token is kept so that the account can be added to its
	// corporation's servers later too (discord_join.go). Anything
	// noted about servers it was not in is dropped, so that the next
	// pass looks again and adds it.
	if err := app.discordStoreToken(ctx, userID, token); err != nil {
		logging.Errorf("discord callback: store token of user %d: %v", userID, err)
	}
	if err := app.queries.DeleteDiscordNonMemberGrants(ctx, account.ID); err != nil {
		logging.Errorf("discord callback: forget lookups of user %d: %v", userID, err)
	}
	back("Discord connected as " + account.DisplayName() + ".")
}

func (app *mod) handleDiscordDisconnect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	if userID != 0 {
		// The roles EveSynapse gave are taken back first, while the
		// account they were given to is still known.
		app.discordDropRoles(ctx, userID)
		if err := app.queries.DeleteDiscordLink(ctx, userID); err != nil {
			logging.Errorf("discord: remove link of user %d: %v", userID, err)
			app.flash(ctx, "The Discord account could not be disconnected; check the server log.")
			http.Redirect(w, r, discordSettingsPath, http.StatusSeeOther)
			return
		}
		app.flash(ctx, "Discord disconnected.")
	}
	http.Redirect(w, r, discordSettingsPath, http.StatusSeeOther)
}
