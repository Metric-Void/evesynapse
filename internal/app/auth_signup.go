package app

// ---------------------------------------------------------------------------
// Sign-up and ongoing membership policy. By default anyone who can reach
// the site and sign in with EVE gets an account, and from then on the
// worker syncs every character they link. EVE_ALLOWED_CHARACTER_IDS,
// EVE_ALLOWED_CORPORATION_IDS and EVE_ALLOWED_ALLIANCE_IDS limit who may
// create an account.
//
// When EVE_ALLOWED_ENFORCE is set (park, block, or remove), existing
// accounts are also verified against those same lists using ESI's public
// POST /characters/affiliation/ endpoint. Enforcement strictly separates
// a transient ESI error (never revokes, parks, or removes an account)
// from verified loss of affiliation (ESI returned HTTP 200 with a valid
// corporation_id > 0 for every character on the account and none remain
// on any allowed list).
// ---------------------------------------------------------------------------

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

var (
	// errSignUpNotAllowed: the instance limits who may sign up or keep
	// access and this character/account is not on any of its lists.
	errSignUpNotAllowed = errors.New("this character may not create an account on this instance")
	// errSignUpUnverified: the character's corporation and
	// alliance could not be looked up, so the lists could not be
	// checked. The sign-up is refused rather than waved through.
	errSignUpUnverified = errors.New("the character's corporation could not be checked")
	// errSignUpPaused: an admin has paused new sign-ups from the
	// Admin page (admin_switches.go).
	errSignUpPaused = errors.New("new sign-ups are paused on this instance")
)

type esiAffiliation struct {
	CharacterID   int64 `json:"character_id"`
	CorporationID int64 `json:"corporation_id"`
	AllianceID    int64 `json:"alliance_id"`
}

type affiliationCheckResult int

const (
	// affiliationUnverified: ESI errored, timed out, or omitted a
	// character. Existing accounts must NEVER be parked, blocked, or
	// removed on an unverified result.
	affiliationUnverified affiliationCheckResult = iota
	// affiliationAllowed: at least one character on the account is
	// explicitly allowed (character list, verified admin, or current
	// corp/alliance on the allowlist).
	affiliationAllowed
	// affiliationRevoked: ESI returned a complete, valid affiliation
	// record (corporation_id > 0) for every character on the account
	// and none remain on any allowed list (e.g. member left corp, or
	// corp was kicked from the allowed alliance).
	affiliationRevoked
)

const (
	affiliationBatchSize    = 500
	allowEnforceCheckPeriod = time.Hour
)

// fetchAffiliationsBatch calls public ESI POST /characters/affiliation/
// in bounded chunks and returns the verified map of characterID -> affiliation.
// Any transport/HTTP/decode error aborts and returns err so callers
// treat the check as unverified rather than assuming lost membership.
func (app *Application) fetchAffiliationsBatch(ctx context.Context, ids []int64) (map[int64]esiAffiliation, error) {
	out := make(map[int64]esiAffiliation, len(ids))
	for start := 0; start < len(ids); start += affiliationBatchSize {
		end := start + affiliationBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		var batch []esiAffiliation
		if err := app.esi.PostJSON(ctx, "/characters/affiliation/", ids[start:end], &batch); err != nil {
			return nil, err
		}
		for _, a := range batch {
			if a.CharacterID > 0 && a.CorporationID > 0 {
				out[a.CharacterID] = a
			}
		}
	}
	return out, nil
}

func (p signUpPolicy) allowsAffiliation(charID int64, aff esiAffiliation) bool {
	if p.characterIDs[charID] {
		return true
	}
	if aff.CorporationID > 0 && p.corporationIDs[aff.CorporationID] {
		return true
	}
	if aff.AllianceID > 0 && p.allianceIDs[aff.AllianceID] {
		return true
	}
	return false
}

// evaluateAccountAffiliation decides whether an account still qualifies
// under the allowlist given a freshly fetched affiliation map. Every
// non-allowlisted character must have a verified affiliation record
// before returning affiliationRevoked; any missing record yields
// affiliationUnverified so a partial or failed ESI call never revokes.
func (app *Application) evaluateAccountAffiliation(chars []db.Character, affs map[int64]esiAffiliation) affiliationCheckResult {
	policy := app.cfg.signUp
	if !policy.restricted() {
		return affiliationAllowed
	}
	if len(chars) == 0 {
		return affiliationUnverified
	}
	// Admins and characters explicitly listed by ID always qualify
	// without needing a corp/alliance lookup.
	for _, ch := range chars {
		if policy.characterIDs[ch.CharacterID] || app.adminHolds(ch) {
			return affiliationAllowed
		}
	}
	if len(policy.corporationIDs) == 0 && len(policy.allianceIDs) == 0 {
		return affiliationRevoked
	}
	allVerified := true
	for _, ch := range chars {
		aff, ok := affs[ch.CharacterID]
		if !ok || aff.CorporationID <= 0 {
			allVerified = false
			continue
		}
		if policy.allowsAffiliation(ch.CharacterID, aff) {
			return affiliationAllowed
		}
	}
	if !allVerified {
		return affiliationUnverified
	}
	return affiliationRevoked
}

// checkAccountAffiliation verifies one account's current membership
// against EVE_ALLOWED_*_IDS using a fresh public ESI lookup.
func (app *Application) checkAccountAffiliation(ctx context.Context, chars []db.Character) affiliationCheckResult {
	policy := app.cfg.signUp
	if !policy.restricted() {
		return affiliationAllowed
	}
	if len(chars) == 0 {
		return affiliationUnverified
	}
	for _, ch := range chars {
		if policy.characterIDs[ch.CharacterID] || app.adminHolds(ch) {
			return affiliationAllowed
		}
	}
	if len(policy.corporationIDs) == 0 && len(policy.allianceIDs) == 0 {
		return affiliationRevoked
	}
	ids := make([]int64, len(chars))
	for i, ch := range chars {
		ids[i] = ch.CharacterID
	}
	affs, err := app.fetchAffiliationsBatch(ctx, ids)
	if err != nil {
		logging.Warnf("auth: affiliation check failed (keeping account unchanged): %v", err)
		return affiliationUnverified
	}
	return app.evaluateAccountAffiliation(chars, affs)
}

// mayCreateAccount reports whether a sign-in by characterID may
// create a new account: nil when it may, errSignUpPaused,
// errSignUpNotAllowed or errSignUpUnverified when it may not.
func (app *Application) mayCreateAccount(ctx context.Context, characterID int64, ownerHash string) error {
	if app.signUpsPaused() && !app.adminMaySignUp(characterID, ownerHash) {
		return errSignUpPaused
	}
	policy := app.cfg.signUp
	if !policy.restricted() {
		return nil
	}
	// The administrators the operator named are always welcome.
	if policy.characterIDs[characterID] || app.adminMaySignUp(characterID, ownerHash) {
		return nil
	}
	if len(policy.corporationIDs) == 0 && len(policy.allianceIDs) == 0 {
		return errSignUpNotAllowed
	}

	affs, err := app.fetchAffiliationsBatch(ctx, []int64{characterID})
	if err != nil {
		return fmt.Errorf("%w: %v", errSignUpUnverified, err)
	}
	aff, ok := affs[characterID]
	if !ok {
		return fmt.Errorf("%w: the lookup returned nothing for character %d", errSignUpUnverified, characterID)
	}
	if policy.allowsAffiliation(characterID, aff) {
		return nil
	}
	return errSignUpNotAllowed
}

// maybeEnforceAllowedMemberships runs the worker's periodic membership
// check at most once per hour when EVE_ALLOWED_ENFORCE is enabled.
func (app *Application) maybeEnforceAllowedMemberships(ctx context.Context) {
	if !app.cfg.signUp.enforcing() {
		return
	}
	now := time.Now()
	app.allowCheckMu.Lock()
	due := app.lastAllowCheck.IsZero() || now.Sub(app.lastAllowCheck) >= allowEnforceCheckPeriod
	if due {
		app.lastAllowCheck = now
	}
	app.allowCheckMu.Unlock()
	if !due {
		return
	}
	app.enforceAllowedMemberships(ctx)
}

// enforceAllowedMemberships checks every non-demo, non-admin account
// against EVE_ALLOWED_*_IDS. Only verified affiliation loss triggers
// park, block, or remove; any ESI error leaves accounts untouched.
// Accounts that rejoin an allowed corp/alliance are restored to ok.
func (app *Application) enforceAllowedMemberships(ctx context.Context) {
	policy := app.cfg.signUp
	if !policy.enforcing() {
		return
	}
	allChars, err := app.queries.ListAllCharacters(ctx)
	if err != nil {
		logging.Errorf("auth enforce: list characters: %v", err)
		return
	}
	byUser := map[int64][]db.Character{}
	var lookupIDs []int64
	seenID := map[int64]bool{}
	for _, ch := range allChars {
		if app.isDemoUser(ctx, ch.UserID) {
			continue
		}
		byUser[ch.UserID] = append(byUser[ch.UserID], ch)
		if !seenID[ch.CharacterID] {
			seenID[ch.CharacterID] = true
			lookupIDs = append(lookupIDs, ch.CharacterID)
		}
	}
	if len(byUser) == 0 {
		return
	}

	var affs map[int64]esiAffiliation
	if len(policy.corporationIDs) > 0 || len(policy.allianceIDs) > 0 {
		affs, err = app.fetchAffiliationsBatch(ctx, lookupIDs)
		if err != nil {
			// Failed ESI call: never park, block, or remove anyone.
			logging.Warnf("auth enforce: affiliation lookup failed; skipping pass: %v", err)
			return
		}
	}

	now := time.Now().UTC()
	for userID, chars := range byUser {
		if app.adminAmong(chars) {
			continue
		}
		switch app.evaluateAccountAffiliation(chars, affs) {
		case affiliationAllowed:
			// Restore characters parked by an earlier enforcement pass
			// if the member rejoined an allowed corp or alliance.
			for _, ch := range chars {
				if ch.LinkState != linkStateNotAllowed {
					continue
				}
				if err := app.queries.SetCharacterLinkState(ctx, db.SetCharacterLinkStateParams{
					LinkState:   linkStateOK,
					LinkStateAt: sql.NullTime{},
					CharacterID: ch.CharacterID,
				}); err != nil {
					logging.Errorf("auth enforce: restore character %d: %v", ch.CharacterID, err)
				}
			}
		case affiliationRevoked:
			switch policy.enforce {
			case enforcePark, enforceBlock:
				for _, ch := range chars {
					if ch.LinkState != "" && ch.LinkState != linkStateOK {
						continue
					}
					if err := app.queries.SetCharacterLinkState(ctx, db.SetCharacterLinkStateParams{
						LinkState:   linkStateNotAllowed,
						LinkStateAt: timeSet(now),
						CharacterID: ch.CharacterID,
					}); err != nil {
						logging.Errorf("auth enforce: park character %d: %v", ch.CharacterID, err)
					}
				}
				logging.Infof("auth enforce (%s): account %d lost allowed affiliation (%d characters parked)", policy.enforce, userID, len(chars))
			case enforceRemove:
				if _, err := app.queries.DeleteUser(ctx, userID); err != nil {
					logging.Errorf("auth enforce: remove account %d: %v", userID, err)
				} else {
					logging.Infof("auth enforce (remove): removed account %d after verified affiliation loss", userID)
				}
			}
		case affiliationUnverified:
			logging.Warnf("auth enforce: incomplete affiliation response for account %d; leaving unchanged", userID)
		}
	}
}

// accountBlockedByPolicy reports whether an already-signed-in account
// should be signed out under EVE_ALLOWED_ENFORCE=block: every character
// on the account is parked as not_allowed and none is an admin.
func (app *Application) accountBlockedByPolicy(ctx context.Context, userID int64) bool {
	if !app.cfg.signUp.enforcing() || app.cfg.signUp.enforce != enforceBlock {
		return false
	}
	if userID == 0 || app.isDemoUser(ctx, userID) {
		return false
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil || len(chars) == 0 {
		return false
	}
	if app.adminAmong(chars) {
		return false
	}
	for _, ch := range chars {
		if ch.LinkState != linkStateNotAllowed {
			return false
		}
	}
	return true
}
