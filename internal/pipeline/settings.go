package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

type ReprocessingSettings struct {
	OreYield, ScrapYield, FeeFraction                      float64
	Ores, CompressedGas, Ice, UnrefinedReactions, MoonOres bool
}

type ReactionChoice struct {
	ProductID, NormalFormula, RawFormula int64
	UseRaw                               bool
}

// ReactionChoices returns stored preferences without pretending that their
// formula IDs are still valid in the current SDE. Callers must revalidate.
func (s Store) ReactionChoices(ctx context.Context, userID int64) ([]ReactionChoice, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	rows, err := s.Pool.Query(ctx, `SELECT product_type_id,normal_formula_id,raw_formula_id,use_raw
		FROM pipeline_reaction_routes WHERE user_id=$1 ORDER BY product_type_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReactionChoice
	for rows.Next() {
		var c ReactionChoice
		if err := rows.Scan(&c.ProductID, &c.NormalFormula, &c.RawFormula, &c.UseRaw); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s Store) ReprocessingSettings(ctx context.Context, userID int64) (ReprocessingSettings, error) {
	if userID <= 0 {
		return ReprocessingSettings{}, ErrNotFound
	}
	out := ReprocessingSettings{OreYield: .5, ScrapYield: .5}
	err := s.Pool.QueryRow(ctx, `SELECT ore_yield,scrap_yield,fee_fraction,ores,compressed_gas,ice,unrefined_reactions,moon_ores
		FROM pipeline_reprocessing_settings WHERE user_id=$1`, userID).Scan(&out.OreYield, &out.ScrapYield,
		&out.FeeFraction, &out.Ores, &out.CompressedGas, &out.Ice, &out.UnrefinedReactions, &out.MoonOres)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	return out, err
}

func (s Store) SaveReprocessingSettings(ctx context.Context, userID int64, in ReprocessingSettings) error {
	valid := func(n float64) bool { return n >= 0 && n <= 1 && !math.IsNaN(n) && !math.IsInf(n, 0) }
	if userID <= 0 || !valid(in.OreYield) || !valid(in.ScrapYield) || !valid(in.FeeFraction) {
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

// SaveReactionChoice validates both alternatives against one SDE snapshot.
// Existing choices are not silently replaced when the SDE changes.
func (s Store) SaveReactionChoice(ctx context.Context, userID, productID, normalFormula, rawFormula int64, useRaw bool) error {
	if userID <= 0 || productID <= 0 || normalFormula <= 0 || rawFormula <= 0 {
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
	found := false
	for _, p := range pairs {
		if p.ProductID == productID && p.NormalFormula == normalFormula && p.RawFormula == rawFormula {
			found = true
			break
		}
	}
	if !found {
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

// SaveReactionChoices atomically saves the complete displayed catalog.
// A changed catalog or duplicate product requires the user to reload.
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
	if len(pairs) != len(choices) {
		return ErrConflict
	}
	expected := make(map[int64]ReactionPair, len(pairs))
	for _, pair := range pairs {
		if _, exists := expected[pair.ProductID]; exists {
			return fmt.Errorf("multiple reaction pairs require review")
		}
		expected[pair.ProductID] = pair
	}
	for _, choice := range choices {
		pair, ok := expected[choice.ProductID]
		if !ok || pair.NormalFormula != choice.NormalFormula || pair.RawFormula != choice.RawFormula {
			return ErrConflict
		}
		delete(expected, choice.ProductID)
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
