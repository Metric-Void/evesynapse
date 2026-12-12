package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/tags"
)

// assetOwner is a character or a corporation; its kind is always part of
// its identity, even if EVE ever assigns the same number to both kinds.
type assetOwner struct {
	Kind  string
	ID    int64
	Name  string
	Tags  string
	Image string
}

func (app *Application) enabledCorpAssetOwners(ctx context.Context, userID int64) []assetOwner {
	rows, err := app.queries.ListUserCorpAssetSettings(ctx, userID)
	if err != nil {
		logging.Errorf("assets: corporation settings for user %d: %v", userID, err)
		return nil
	}
	mine := make(map[int64]bool)
	for _, id := range app.playerCorps(ctx, userID) {
		mine[id] = true
	}
	var owners []assetOwner
	for _, row := range rows {
		if !row.Enabled || !mine[row.CorporationID] {
			continue
		}
		name := app.corpDisplayName(ctx, row.CorporationID)
		var ticker string
		if snap, ok, _ := app.accountCorpSnapshotFor(ctx, userID, row.CorporationID, esi.SnapCorpInfo); ok {
			var info esi.Corporation
			if json.Unmarshal(snap.Payload, &info) == nil {
				ticker = info.Ticker
			}
		}
		owners = append(owners, assetOwner{
			Kind: "corp", ID: row.CorporationID, Name: name, Tags: ticker,
			Image: fmt.Sprintf("https://images.evetech.net/corporations/%d/logo?size=64", row.CorporationID),
		})
	}
	return owners
}

func (o assetOwner) token() string {
	id := strconv.FormatInt(o.ID, 10)
	if o.Kind == "corp" {
		return "corp:" + id
	}
	return id
}

func characterAssetOwners(chars []db.Character) []assetOwner {
	out := make([]assetOwner, 0, len(chars))
	for _, ch := range chars {
		out = append(out, assetOwner{Kind: "character", ID: ch.CharacterID, Name: ch.Name, Tags: ch.Tags, Image: portraitURL(ch.CharacterID, 64)})
	}
	return out
}

type ownerScope struct {
	all bool
	ids map[string]bool
}

func parseOwnerScope(raw string, offered []assetOwner) ownerScope {
	switch raw {
	case "", "all":
		return ownerScope{all: true}
	case "none":
		return ownerScope{ids: map[string]bool{}}
	}
	wanted := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		wanted[strings.TrimSpace(part)] = true
	}
	picked := make(map[string]bool)
	for _, owner := range offered {
		if wanted[owner.token()] {
			picked[owner.token()] = true
		}
	}
	// An invalid explicit scope must never expand to All.
	return ownerScope{ids: picked}
}

func (s ownerScope) has(owner assetOwner) bool {
	return s.all || s.ids[owner.token()]
}

func (s ownerScope) param(offered []assetOwner) string {
	if s.all {
		return ""
	}
	var selected []string
	for _, owner := range offered {
		if s.ids[owner.token()] {
			selected = append(selected, owner.token())
		}
	}
	if len(selected) == 0 {
		return "none"
	}
	return strings.Join(selected, ",")
}

// buildOwnerScopeSelector has the same link-based interaction as the
// character selector, without changing its behavior on other pages.
func buildOwnerScopeSelector(owners []assetOwner, scope ownerScope, href func(string) string) assetScopeSelector {
	sel := assetScopeSelector{All: scope.all}
	all := ""
	if scope.all {
		all = "none"
	}
	sel.AllHref = href(all)
	var names []string
	for _, owner := range owners {
		selected := scope.has(owner)
		if selected {
			names = append(names, owner.Name)
		}
		next := ownerScope{ids: make(map[string]bool, len(owners))}
		for _, other := range owners {
			if scope.has(other) != (other.token() == owner.token()) {
				next.ids[other.token()] = true
			}
		}
		sel.Chars = append(sel.Chars, assetCharOption{
			ID: owner.ID, Name: owner.Name, Image: owner.Image, Tags: tags.Split(owner.Tags), TagsText: owner.Tags,
			Checked: selected, ToggleHref: href(next.param(owners)), OnlyHref: href(owner.token()),
		})
	}
	switch {
	case scope.all:
		sel.Label = "All owners"
	case len(names) == 0:
		sel.Label = "No owners"
	case len(names) <= 2:
		sel.Label = strings.Join(names, ", ")
	default:
		sel.Label = fmt.Sprintf("%d owners", len(names))
	}
	return sel
}
