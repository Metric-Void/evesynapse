package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
)

const defaultScrapYield = 0.5

type ReprocessingSettings struct {
	OreYield, ScrapYield, FeeFraction                      float64
	Ores, CompressedGas, Ice, UnrefinedReactions, MoonOres bool
}

type ReactionChoice struct {
	ProductID     int64 `json:"product_id"`
	NormalFormula int64 `json:"normal_formula_id"`
	RawFormula    int64 `json:"raw_formula_id"`
	UseRaw        bool  `json:"use_raw"`
}

// settingsQuerier is satisfied by both *pgxpool.Pool and pgx.Tx, so the same
// snapshot reads work in a page transaction and in standalone Store calls.
type settingsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func validFraction(n float64) bool {
	return n >= 0 && n <= 1 && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func normalizeReactionChoices(choices []ReactionChoice) []ReactionChoice {
	out := append([]ReactionChoice(nil), choices...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ProductID != out[j].ProductID {
			return out[i].ProductID < out[j].ProductID
		}
		if out[i].NormalFormula != out[j].NormalFormula {
			return out[i].NormalFormula < out[j].NormalFormula
		}
		if out[i].RawFormula != out[j].RawFormula {
			return out[i].RawFormula < out[j].RawFormula
		}
		return !out[i].UseRaw && out[j].UseRaw
	})
	if out == nil {
		out = []ReactionChoice{}
	}
	return out
}

func validateReactionRoutes(routes []ReactionChoice) error {
	seen := make(map[int64]bool, len(routes))
	for _, route := range routes {
		if route.ProductID <= 0 || route.NormalFormula <= 0 || route.RawFormula <= 0 ||
			route.NormalFormula == route.RawFormula || seen[route.ProductID] {
			return fmt.Errorf("invalid reaction route")
		}
		seen[route.ProductID] = true
	}
	return nil
}

func loadReactionChoices(ctx context.Context, q settingsQuerier, userID int64) ([]ReactionChoice, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	rows, err := q.Query(ctx, `SELECT product_type_id,normal_formula_id,raw_formula_id,use_raw
		FROM pipeline_reaction_routes WHERE user_id=$1 ORDER BY product_type_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReactionChoice{}
	for rows.Next() {
		var c ReactionChoice
		if err := rows.Scan(&c.ProductID, &c.NormalFormula, &c.RawFormula, &c.UseRaw); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return normalizeReactionChoices(out), nil
}

// ReactionChoices returns stored preferences without pretending that their
// formula IDs are still valid in the current SDE. Callers must revalidate.
func (s Store) ReactionChoices(ctx context.Context, userID int64) ([]ReactionChoice, error) {
	return loadReactionChoices(ctx, s.Pool, userID)
}

func loadReprocessingSettings(ctx context.Context, q settingsQuerier, userID int64) (ReprocessingSettings, error) {
	if userID <= 0 {
		return ReprocessingSettings{}, ErrNotFound
	}
	out := ReprocessingSettings{OreYield: defaultScrapYield, ScrapYield: defaultScrapYield}
	err := q.QueryRow(ctx, `SELECT ore_yield,scrap_yield,fee_fraction,ores,compressed_gas,ice,unrefined_reactions,moon_ores
		FROM pipeline_reprocessing_settings WHERE user_id=$1`, userID).Scan(&out.OreYield, &out.ScrapYield,
		&out.FeeFraction, &out.Ores, &out.CompressedGas, &out.Ice, &out.UnrefinedReactions, &out.MoonOres)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	return out, err
}

// LoadReprocessingSettings reads an owner's settings inside the caller's
// transaction, including for read-only settings pages and copied-default
// previews. A missing row yields the documented default assumptions.
func LoadReprocessingSettings(ctx context.Context, tx pgx.Tx, userID int64) (ReprocessingSettings, error) {
	return loadReprocessingSettings(ctx, tx, userID)
}

func (s Store) ReprocessingSettings(ctx context.Context, userID int64) (ReprocessingSettings, error) {
	return loadReprocessingSettings(ctx, s.Pool, userID)
}

func (s Store) SaveReprocessingSettings(ctx context.Context, userID int64, in ReprocessingSettings) error {
	if userID <= 0 || !validFraction(in.OreYield) || !validFraction(in.ScrapYield) || !validFraction(in.FeeFraction) {
		return fmt.Errorf("invalid reprocessing settings")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var owner int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO pipeline_reprocessing_settings(user_id,ore_yield,scrap_yield,fee_fraction,ores,compressed_gas,ice,unrefined_reactions,moon_ores)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(user_id) DO UPDATE SET
		ore_yield=EXCLUDED.ore_yield,scrap_yield=EXCLUDED.scrap_yield,fee_fraction=EXCLUDED.fee_fraction,
		ores=EXCLUDED.ores,compressed_gas=EXCLUDED.compressed_gas,ice=EXCLUDED.ice,
		unrefined_reactions=EXCLUDED.unrefined_reactions,moon_ores=EXCLUDED.moon_ores`,
		userID, in.OreYield, in.ScrapYield, in.FeeFraction, in.Ores, in.CompressedGas, in.Ice, in.UnrefinedReactions, in.MoonOres)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func reactionPairMatches(choice ReactionChoice, pair ReactionPair) bool {
	return choice.ProductID == pair.ProductID && choice.NormalFormula == pair.NormalFormula && choice.RawFormula == pair.RawFormula
}

// SaveReactionChoice validates both alternatives against one SDE snapshot.
// Existing choices are not silently replaced when the SDE changes, and an
// ambiguous product (more than one published candidate) cannot be written.
func (s Store) SaveReactionChoice(ctx context.Context, userID, productID, normalFormula, rawFormula int64, useRaw bool) error {
	if userID <= 0 || productID <= 0 || normalFormula <= 0 || rawFormula <= 0 || normalFormula == rawFormula {
		return fmt.Errorf("invalid reaction selection")
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var owner int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	pairs, err := DiscoverReactionPairs(ctx, tx)
	if err != nil {
		return err
	}
	var candidates []ReactionPair
	for _, p := range pairs {
		if p.ProductID == productID {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) > 1 {
		return fmt.Errorf("%w: multiple reaction pairs require review", ErrConflict)
	}
	choice := ReactionChoice{ProductID: productID, NormalFormula: normalFormula, RawFormula: rawFormula, UseRaw: useRaw}
	if len(candidates) != 1 || !reactionPairMatches(choice, candidates[0]) {
		return fmt.Errorf("reaction pair is unavailable")
	}
	_, err = tx.Exec(ctx, `INSERT INTO pipeline_reaction_routes(user_id,product_type_id,normal_formula_id,raw_formula_id,use_raw)
		VALUES($1,$2,$3,$4,$5) ON CONFLICT(user_id,product_type_id) DO UPDATE SET
		normal_formula_id=EXCLUDED.normal_formula_id,raw_formula_id=EXCLUDED.raw_formula_id,use_raw=EXCLUDED.use_raw`,
		userID, productID, normalFormula, rawFormula, useRaw)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveReactionChoices atomically saves the complete displayed catalog of
// unambiguous products. Duplicate, incomplete, stale or tampered choices are
// rejected before any write. Products with more than one published candidate
// are ambiguous: they are returned by discovery for callers to flag and are
// rejected if selected, while an existing stored choice is never switched.
func (s Store) SaveReactionChoices(ctx context.Context, userID int64, choices []ReactionChoice) error {
	if userID <= 0 {
		return ErrNotFound
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var owner int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	pairs, err := DiscoverReactionPairs(ctx, tx)
	if err != nil {
		return err
	}
	expected := make(map[int64][]ReactionPair, len(pairs))
	for _, pair := range pairs {
		expected[pair.ProductID] = append(expected[pair.ProductID], pair)
	}
	seen := make(map[int64]bool, len(choices))
	valid := make([]ReactionChoice, 0, len(choices))
	for _, choice := range choices {
		if choice.ProductID <= 0 || choice.NormalFormula <= 0 || choice.RawFormula <= 0 ||
			choice.NormalFormula == choice.RawFormula || seen[choice.ProductID] {
			return fmt.Errorf("%w: duplicate or invalid reaction choice", ErrConflict)
		}
		candidates, ok := expected[choice.ProductID]
		if !ok {
			return fmt.Errorf("%w: reaction pair is unavailable", ErrConflict)
		}
		if len(candidates) > 1 {
			return fmt.Errorf("%w: multiple reaction pairs require review", ErrConflict)
		}
		if !reactionPairMatches(choice, candidates[0]) {
			return fmt.Errorf("%w: reaction pair is unavailable", ErrConflict)
		}
		seen[choice.ProductID] = true
		valid = append(valid, choice)
	}
	for productID, candidates := range expected {
		if len(candidates) == 1 && !seen[productID] {
			return fmt.Errorf("%w: reaction choices are incomplete", ErrConflict)
		}
	}
	for _, choice := range valid {
		_, err := tx.Exec(ctx, `INSERT INTO pipeline_reaction_routes(user_id,product_type_id,normal_formula_id,raw_formula_id,use_raw)
			VALUES($1,$2,$3,$4,$5) ON CONFLICT(user_id,product_type_id) DO UPDATE SET
			normal_formula_id=EXCLUDED.normal_formula_id,raw_formula_id=EXCLUDED.raw_formula_id,use_raw=EXCLUDED.use_raw`,
			userID, choice.ProductID, choice.NormalFormula, choice.RawFormula, choice.UseRaw)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
