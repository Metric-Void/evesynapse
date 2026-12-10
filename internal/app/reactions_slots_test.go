package app

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/reactionplan"
)

// Production-shaped regression: empty/personal job snapshots do not
// represent the reaction slots occupied by corporation-owned jobs.
func TestReactionPagesCountCorporationSlots(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	installer := seedCharacter(t, q, user.ID, fixtureCharA, "Reaction installer")
	reader := seedCharacter(t, q, user.ID, fixtureCharB, "Linked factory manager")
	for _, ch := range []db.Character{installer, reader} {
		if err := q.UpsertCharacterCorporation(ctx, db.UpsertCharacterCorporationParams{
			CharacterID: ch.CharacterID, CorporationID: fixtureCorpA, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{Roles: []string{"Factory_Manager"}})
	seedSnapshot(t, q, installer.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	seedSnapshot(t, q, installer.CharacterID, esi.SnapSkills, esi.Skills{Skills: []esi.Skill{
		{SkillID: reactionplan.ReactionsSkill, TrainedSkillLevel: 5, ActiveSkillLevel: 5},
		{SkillID: reactionplan.MassReactionsSkill, TrainedSkillLevel: 5, ActiveSkillLevel: 5},
		{SkillID: reactionplan.AdvancedMassReactionSkill, TrainedSkillLevel: 4, ActiveSkillLevel: 4},
	}})
	seedSnapshot(t, q, reader.CharacterID, esi.SnapSkills, esi.Skills{})
	seedSnapshot(t, q, reader.CharacterID, esi.SnapIndustryJobs, `[]`)
	var jobs esi.IndustryJobs
	for id := int64(1); id <= 9; id++ {
		status := "active"
		if id == 8 {
			status = "paused"
		} else if id == 9 {
			status = "ready"
		}
		jobs = append(jobs, esi.IndustryJob{
			JobID: id, InstallerID: installer.CharacterID, ActivityID: 11,
			Status: status, ProductTypeID: 900003, Runs: 10,
			EndDate: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		})
	}
	// A duplicate in the personal list must not consume a second slot.
	seedSnapshot(t, q, installer.CharacterID, esi.SnapIndustryJobs, jobs[:1])
	jobs = append(jobs,
		esi.IndustryJob{JobID: 10, InstallerID: installer.CharacterID, ActivityID: 11, Status: "delivered"},
		esi.IndustryJob{JobID: 11, InstallerID: installer.CharacterID, ActivityID: 1, Status: "active"},
		esi.IndustryJob{JobID: 12, InstallerID: reader.CharacterID, ActivityID: 9, Status: "active"},
		esi.IndustryJob{JobID: 13, InstallerID: fixtureMember, ActivityID: 9, Status: "active"},
	)
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpIndustryJobs, jobs)
	cookie := sessionCookie(t, app, user.ID, installer.CharacterID, installer.Name)
	for _, path := range []string{"/industry/reactions/", "/industry/reactions/plan/"} {
		target := fmt.Sprintf("%s?scope=%d", path, installer.CharacterID)
		code, body := getPage(t, app, cookie, target)
		if code != http.StatusOK {
			t.Fatalf("%s: status %d", target, code)
		}
		mustContain(t, target, html.UnescapeString(body), "1/10 free", "free of 10 reaction slots", "9 running")
		if strings.Contains(body, `class="rx-chip-name">Linked factory manager</span>`) {
			t.Fatalf("%s included the out-of-scope reader in the selected pilot counts", target)
		}
	}
	// No selection: both linked installers count, but not the coworker.
	code, body := getPage(t, app, cookie, "/industry/reactions/?scope=all")
	if code != http.StatusOK {
		t.Fatalf("all pilots: %d", code)
	}
	mustContain(t, "all reaction pilots", html.UnescapeString(body), "free of 11 reaction slots", "10 running")
	// The inspected production pilot has Mass Reactions V, Advanced III:
	// nine corporation reactions fill all nine available slots.
	seedSnapshot(t, q, installer.CharacterID, esi.SnapSkills, esi.Skills{Skills: []esi.Skill{
		{SkillID: reactionplan.ReactionsSkill, TrainedSkillLevel: 4, ActiveSkillLevel: 4},
		{SkillID: reactionplan.MassReactionsSkill, TrainedSkillLevel: 5, ActiveSkillLevel: 5},
		{SkillID: reactionplan.AdvancedMassReactionSkill, TrainedSkillLevel: 3, ActiveSkillLevel: 3},
	}})
	_, body = getPage(t, app, cookie, fmt.Sprintf("/industry/reactions/?scope=%d", installer.CharacterID))
	mustContain(t, "fully occupied production-shaped pilot", body, "0/9 free", "free of 9 reaction slots", "9 running")
	// A revoked role hides old cached jobs and warns about partial counts.
	seedSnapshot(t, q, reader.CharacterID, esi.SnapCorpRoles, esi.CharacterRoles{})
	_, body = getPage(t, app, cookie, fmt.Sprintf("/industry/reactions/?scope=%d", installer.CharacterID))
	mustContain(t, "revoked corporation reader", body, "Slot usage may be incomplete")
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("reaction handlers made %d outbound calls", got)
	}
}
