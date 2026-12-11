package marketmaintenance

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
)

const maxMultibuyBytes = 24576

var multibuyQuantity = regexp.MustCompile(`^(?:[0-9]+|[0-9]{1,3}(?:,[0-9]{3})+)$`)

type multibuyLine struct {
	name string
	qty  int64
	line int
}

func parseMultibuy(text string) ([]multibuyLine, error) {
	if len(text) > maxMultibuyBytes {
		return nil, errors.New("The Multibuy list is too large.")
	}
	var items []multibuyLine
	for i, raw := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(items) == 500 {
			return nil, errors.New("A Multibuy import can contain at most 500 lines.")
		}
		split := strings.LastIndexFunc(line, unicode.IsSpace)
		if split < 0 {
			return nil, fmt.Errorf("Line %d: enter an item name followed by a whole, positive quantity.", i+1)
		}
		token := strings.TrimSpace(line[split:])
		qty, err := strconv.ParseInt(strings.ReplaceAll(token, ",", ""), 10, 64)
		if err != nil || qty <= 0 || !multibuyQuantity.MatchString(token) {
			return nil, fmt.Errorf("Line %d: enter an item name followed by a whole, positive quantity.", i+1)
		}
		items = append(items, multibuyLine{name: strings.TrimSpace(line[:split]), qty: qty, line: i + 1})
	}
	if len(items) == 0 {
		return nil, errors.New("Paste at least one Multibuy line.")
	}
	return items, nil
}

// Serialize target edits with imports, so the additions and the profile's
// target limit are checked against the latest committed quantities.
func (p *page) editTargets(ctx context.Context, profileID, userID int64, edit func(*db.Queries) error) error {
	return pgx.BeginFunc(ctx, p.deps.PGPool(), func(tx pgx.Tx) error {
		q := p.queries.WithTx(tx)
		if _, err := q.LockMarketMaintenanceProfile(ctx, db.LockMarketMaintenanceProfileParams{
			ID: profileID, UserID: userID,
		}); err != nil {
			return err
		}
		return edit(q)
	})
}

// A Multibuy input error can be shown to the user; storage errors are logged
// and use the page's ordinary failure response.
type importError string

func (e importError) Error() string { return string(e) }

func (p *page) importMultibuy(ctx context.Context, profileID, userID int64, text string) error {
	lines, err := parseMultibuy(text)
	if err != nil {
		return importError(err.Error())
	}
	names := make(map[string]int64)
	additions := make(map[int64]int64)
	var types []int64
	for _, line := range lines {
		key := strings.ToLower(line.name)
		id := names[key]
		if id == 0 {
			item, err := p.queries.GetSDETypeByName(ctx, line.name)
			if errors.Is(err, pgx.ErrNoRows) {
				return importError(fmt.Sprintf("Line %d: unknown item %q.", line.line, line.name))
			}
			if err != nil {
				return err
			}
			id = item.TypeID
			names[key] = id
		}
		if additions[id] == 0 {
			types = append(types, id)
			if len(types) > 100 {
				return importError("A profile can track at most 100 item types.")
			}
		}
		if line.qty > math.MaxInt64-additions[id] {
			return importError(fmt.Sprintf("Line %d: the combined quantity is too large.", line.line))
		}
		additions[id] += line.qty
	}

	return p.editTargets(ctx, profileID, userID, func(q *db.Queries) error {
		targets, err := q.ListMarketMaintenanceTargets(ctx, db.ListMarketMaintenanceTargetsParams{ID: profileID, UserID: userID})
		if err != nil {
			return err
		}
		current := make(map[int64]int64, len(targets))
		for _, target := range targets {
			current[target.TypeID] = target.TargetQty
		}
		totalTypes := len(targets)
		for _, id := range types {
			existing, found := current[id]
			if !found {
				totalTypes++
			}
			if totalTypes > 100 {
				return importError("This import would put the profile over its 100 item type limit.")
			}
			if additions[id] > math.MaxInt64-existing {
				return importError("Adding these quantities would make a saved target too large.")
			}
			changed, err := q.SaveMarketMaintenanceTarget(ctx, db.SaveMarketMaintenanceTargetParams{
				ProfileID: profileID, UserID: userID, TypeID: id, TargetQty: existing + additions[id],
			})
			if err != nil {
				return err
			}
			if changed == 0 {
				return importError("An item is no longer available. No targets were changed.")
			}
		}
		return nil
	})
}

func (p *profileView) multibuyExports() {
	var targets, shortfalls strings.Builder
	for _, row := range p.Rows {
		if !row.ItemKnown {
			continue
		}
		if row.TargetQty > 0 {
			fmt.Fprintf(&targets, "%s\t%d\n", row.Name, row.TargetQty)
			p.MissingShortfall = p.MissingShortfall || !row.MarketKnown
		}
		if row.ShortfallQty > 0 {
			fmt.Fprintf(&shortfalls, "%s\t%d\n", row.Name, row.ShortfallQty)
			p.StaleShortfall = p.StaleShortfall || row.MarketPending
		}
	}
	p.MultibuyTargets = strings.TrimSuffix(targets.String(), "\n")
	p.MultibuyShortfall = strings.TrimSuffix(shortfalls.String(), "\n")
}
