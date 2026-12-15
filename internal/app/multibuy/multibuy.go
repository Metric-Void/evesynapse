package multibuy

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

const MaxBytes = 24576

var multibuyQuantity = regexp.MustCompile(`^(?:[0-9]+|[0-9]{1,3}(?:,[0-9]{3})+)$`)

// ParseQuantity accepts a positive whole quantity with optional thousands separators.
func ParseQuantity(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	qty, err := strconv.ParseInt(strings.ReplaceAll(text, ",", ""), 10, 64)
	return qty, err == nil && qty > 0 && multibuyQuantity.MatchString(text)
}

type multibuyLine struct {
	name string
	qty  int64
	line int
}

func parseMultibuy(text string) ([]multibuyLine, error) {
	if len(text) > MaxBytes {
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
		qty, ok := ParseQuantity(line[split:])
		if !ok {
			return nil, fmt.Errorf("Line %d: enter an item name followed by a whole, positive quantity.", i+1)
		}
		items = append(items, multibuyLine{name: strings.TrimSpace(line[:split]), qty: qty, line: i + 1})
	}
	if len(items) == 0 {
		return nil, errors.New("Paste at least one Multibuy line.")
	}
	return items, nil
}

// A Multibuy input error can be shown to the user; storage errors are logged
// and use the page's ordinary failure response.
type InputError string

func (e InputError) Error() string { return string(e) }

// Resolve combines duplicate item names into additions keyed by SDE type ID.
func Resolve(ctx context.Context, q *db.Queries, text string) ([]int64, map[int64]int64, error) {
	lines, err := parseMultibuy(text)
	if err != nil {
		return nil, nil, InputError(err.Error())
	}
	names := make(map[string]int64)
	additions := make(map[int64]int64)
	var types []int64
	for _, line := range lines {
		key := strings.ToLower(line.name)
		id := names[key]
		if id == 0 {
			item, err := q.GetSDETypeByName(ctx, line.name)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, InputError(fmt.Sprintf("Line %d: unknown item %q.", line.line, line.name))
			}
			if err != nil {
				return nil, nil, err
			}
			id = item.TypeID
			names[key] = id
		}
		if additions[id] == 0 {
			types = append(types, id)
			if len(types) > 100 {
				return nil, nil, InputError("A profile can track at most 100 item types.")
			}
		}
		if line.qty > math.MaxInt64-additions[id] {
			return nil, nil, InputError(fmt.Sprintf("Line %d: the combined quantity is too large.", line.line))
		}
		additions[id] += line.qty
	}
	return types, additions, nil
}

func WriteLine(b *strings.Builder, name string, qty int64) {
	fmt.Fprintf(b, "%s\t%d\n", name, qty)
}
