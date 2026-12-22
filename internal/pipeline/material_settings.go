package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
)

const (
	materialSourceBuy       = "buy"
	materialSourceSell      = "sell"
	materialSourceEstimated = "estimated"
	materialSourceFixed     = "fixed"
)

// MaterialRule is one complete material costing rule. Source is "buy", "sell",
// "estimated" or "fixed". Fixed is ISK per unit; zero is a valid explicit
// amount when Source is "fixed". Percent is the percentage applied to the
// selected base price. Courier enables the structure courier fee for the
// material.
type MaterialRule struct {
	Source  string
	Fixed   float64
	Percent float64
	Courier bool
}

// MaterialSettings is the account-owned material costing configuration.
// Revision covers both material rules and gas choices. Overrides map material
// type IDs to complete rules; absence means the Default applies. Compressed
// maps normal gas type IDs to their selected compressed type IDs. A stale saved
// gas mapping is surfaced as a negative compressed ID so costing reports it as
// unavailable instead of switching or dropping the choice.
type MaterialSettings struct {
	Revision   int64
	Default    MaterialRule
	Overrides  map[int64]MaterialRule
	Compressed map[int64]int64
}

func defaultMaterialRule() MaterialRule {
	return MaterialRule{Source: materialSourceSell, Percent: 100}
}

func validMaterialRule(rule MaterialRule) error {
	switch rule.Source {
	case materialSourceBuy, materialSourceSell, materialSourceEstimated, materialSourceFixed:
	default:
		return fmt.Errorf("invalid material price source")
	}
	if math.IsNaN(rule.Fixed) || math.IsInf(rule.Fixed, 0) || rule.Fixed < 0 {
		return fmt.Errorf("invalid material fixed price")
	}
	if math.IsNaN(rule.Percent) || math.IsInf(rule.Percent, 0) || rule.Percent < 0 {
		return fmt.Errorf("invalid material percentage")
	}
	return nil
}

// LoadMaterialSettings reads the caller's material rules and gas choices in
// the caller's transaction. Missing settings yield revision 1 and the built-in
// defaults. Stored gas choices are validated against the current SDE catalog:
// a stale or now-unavailable choice is returned with a negative compressed ID.
func (s Store) LoadMaterialSettings(ctx context.Context, tx pgx.Tx, userID int64) (MaterialSettings, error) {
	if userID <= 0 {
		return MaterialSettings{}, ErrNotFound
	}
	out := MaterialSettings{
		Revision:   1,
		Default:    defaultMaterialRule(),
		Overrides:  map[int64]MaterialRule{},
		Compressed: map[int64]int64{},
	}
	var (
		revision int64
		def      MaterialRule
	)
	err := tx.QueryRow(ctx, `SELECT COALESCE(ms.revision,1),
		COALESCE(ms.default_source,'sell'),COALESCE(ms.default_fixed,0),
		COALESCE(ms.default_percent,100),COALESCE(ms.default_courier,FALSE)
		FROM users u LEFT JOIN pipeline_material_settings ms ON ms.user_id=u.id
		WHERE u.id=$1`, userID).Scan(&revision, &def.Source, &def.Fixed, &def.Percent, &def.Courier)
	if errors.Is(err, pgx.ErrNoRows) {
		return MaterialSettings{}, ErrNotFound
	}
	if err != nil {
		return MaterialSettings{}, err
	}
	if err := validMaterialRule(def); err != nil {
		return MaterialSettings{}, fmt.Errorf("invalid stored material default: %w", err)
	}
	out.Revision, out.Default = revision, def

	rows, err := tx.Query(ctx, `SELECT type_id,source,fixed,percent,courier
		FROM pipeline_material_overrides WHERE user_id=$1 ORDER BY type_id`, userID)
	if err != nil {
		return MaterialSettings{}, err
	}
	for rows.Next() {
		var typeID int64
		var rule MaterialRule
		if err := rows.Scan(&typeID, &rule.Source, &rule.Fixed, &rule.Percent, &rule.Courier); err != nil {
			rows.Close()
			return MaterialSettings{}, err
		}
		if typeID <= 0 {
			rows.Close()
			return MaterialSettings{}, fmt.Errorf("invalid stored material override type")
		}
		if err := validMaterialRule(rule); err != nil {
			rows.Close()
			return MaterialSettings{}, fmt.Errorf("invalid stored material override: %w", err)
		}
		out.Overrides[typeID] = rule
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return MaterialSettings{}, err
	}

	stored := make(map[int64]int64)
	rows, err = tx.Query(ctx, `SELECT gas_type_id,compressed_type_id
		FROM pipeline_gas_choices WHERE user_id=$1 ORDER BY gas_type_id`, userID)
	if err != nil {
		return MaterialSettings{}, err
	}
	for rows.Next() {
		var normalID, compressedID int64
		if err := rows.Scan(&normalID, &compressedID); err != nil {
			rows.Close()
			return MaterialSettings{}, err
		}
		if normalID <= 0 || compressedID <= 0 || normalID == compressedID {
			rows.Close()
			return MaterialSettings{}, fmt.Errorf("invalid stored gas choice")
		}
		stored[normalID] = compressedID
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return MaterialSettings{}, err
	}
	if len(stored) > 0 {
		catalog, err := s.GasCatalog(ctx, tx)
		if err != nil {
			return MaterialSettings{}, err
		}
		out.Compressed = resolveSavedGasChoices(stored, catalog)
	}
	return out, nil
}

func lockMaterialSettings(ctx context.Context, tx pgx.Tx, userID, revision int64) error {
	if userID <= 0 || revision <= 0 {
		return fmt.Errorf("invalid owner or revision")
	}
	var owner int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO pipeline_material_settings(user_id) VALUES($1)
		ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
		return err
	}
	var current int64
	if err := tx.QueryRow(ctx, `SELECT revision FROM pipeline_material_settings WHERE user_id=$1`, userID).Scan(&current); err != nil {
		return err
	}
	if current != revision {
		return ErrConflict
	}
	return nil
}

// SaveMaterialRule writes the default rule (typeID 0) or one type override.
// A nil rule resets the default to the built-in values or removes an override
// so it inherits the default again. It delegates to SaveMaterialRules so
// single and batch edits share validation, locking and revision handling.
func (s Store) SaveMaterialRule(ctx context.Context, userID, revision, typeID int64, rule *MaterialRule) error {
	return s.SaveMaterialRules(ctx, userID, revision, map[int64]*MaterialRule{typeID: rule})
}

// SaveMaterialRules atomically applies several material rule edits in one
// transaction with one revision increment. Empty batches are rejected. Map key
// 0 edits the default (nil resets it); positive keys edit type overrides and a
// nil value removes the override so it inherits the default again. Ownership,
// revision, rule values and published override types are validated in the
// transaction; any invalid, empty or stale batch rolls back without changing
// saved rules or the revision.
func (s Store) SaveMaterialRules(ctx context.Context, userID, revision int64, rules map[int64]*MaterialRule) error {
	if userID <= 0 {
		return ErrNotFound
	}
	if revision <= 0 {
		return fmt.Errorf("invalid revision")
	}
	if len(rules) == 0 {
		return fmt.Errorf("no material rule changes")
	}
	for typeID, rule := range rules {
		if typeID < 0 {
			return fmt.Errorf("invalid material rule request")
		}
		if rule != nil {
			if err := validMaterialRule(*rule); err != nil {
				return err
			}
		}
	}
	return mapQueueConflict(s.saveMaterialRules(ctx, userID, revision, rules))
}

func (s Store) saveMaterialRules(ctx context.Context, userID, revision int64, rules map[int64]*MaterialRule) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockMaterialSettings(ctx, tx, userID, revision); err != nil {
		return err
	}

	type overrideUpsert struct {
		typeID int64
		rule   MaterialRule
	}
	var (
		upserts  []overrideUpsert
		removals []int64
	)
	defaultRule, hasDefault := rules[0]
	for typeID, rule := range rules {
		if typeID == 0 {
			continue
		}
		if rule == nil {
			removals = append(removals, typeID)
			continue
		}
		upserts = append(upserts, overrideUpsert{typeID: typeID, rule: *rule})
	}
	sort.Slice(removals, func(i, j int) bool { return removals[i] < removals[j] })
	sort.Slice(upserts, func(i, j int) bool { return upserts[i].typeID < upserts[j].typeID })

	if hasDefault {
		selected := defaultMaterialRule()
		if defaultRule != nil {
			selected = *defaultRule
		}
		if _, err := tx.Exec(ctx, `UPDATE pipeline_material_settings SET
			default_source=$2,default_fixed=$3,default_percent=$4,default_courier=$5
			WHERE user_id=$1`,
			userID, selected.Source, selected.Fixed, selected.Percent, selected.Courier); err != nil {
			return err
		}
	}
	if len(upserts) > 0 {
		typeIDs := make([]int64, len(upserts))
		for i := range upserts {
			typeIDs[i] = upserts[i].typeID
		}
		rows, err := tx.Query(ctx, `SELECT type_id FROM sde_types
			WHERE type_id=ANY($1::bigint[]) AND published=1`, typeIDs)
		if err != nil {
			return err
		}
		available := make(map[int64]bool, len(typeIDs))
		for rows.Next() {
			var typeID int64
			if err := rows.Scan(&typeID); err != nil {
				rows.Close()
				return err
			}
			available[typeID] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, upsert := range upserts {
			if !available[upsert.typeID] {
				return fmt.Errorf("material type is unavailable")
			}
		}
		sources := make([]string, len(upserts))
		fixed := make([]float64, len(upserts))
		percents := make([]float64, len(upserts))
		couriers := make([]bool, len(upserts))
		for i, upsert := range upserts {
			sources[i] = upsert.rule.Source
			fixed[i] = upsert.rule.Fixed
			percents[i] = upsert.rule.Percent
			couriers[i] = upsert.rule.Courier
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_material_overrides
			(user_id,type_id,source,fixed,percent,courier)
			SELECT $1,selected.type_id,selected.source,selected.fixed,selected.percent,selected.courier
			FROM unnest($2::bigint[],$3::text[],$4::double precision[],$5::double precision[],$6::boolean[])
				AS selected(type_id,source,fixed,percent,courier)
			ON CONFLICT (user_id,type_id) DO UPDATE SET
			source=EXCLUDED.source,fixed=EXCLUDED.fixed,percent=EXCLUDED.percent,courier=EXCLUDED.courier`,
			userID, typeIDs, sources, fixed, percents, couriers); err != nil {
			return err
		}
	}
	if len(removals) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM pipeline_material_overrides
			WHERE user_id=$1 AND type_id=ANY($2::bigint[])`, userID, removals); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_material_settings SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveGasChoices atomically replaces every displayed normal gas type's choice.
// Zero means uncompressed; a positive value must match the current valid
// catalog pair. Incomplete, unknown, disabled or stale choices are rejected
// before any write.
func (s Store) SaveGasChoices(ctx context.Context, userID, revision int64, choices map[int64]int64) error {
	if userID <= 0 {
		return ErrNotFound
	}
	if revision <= 0 {
		return fmt.Errorf("invalid revision")
	}
	return mapQueueConflict(s.saveGasChoices(ctx, userID, revision, choices))
}

func (s Store) saveGasChoices(ctx context.Context, userID, revision int64, choices map[int64]int64) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := lockMaterialSettings(ctx, tx, userID, revision); err != nil {
		return err
	}
	catalog, err := s.GasCatalog(ctx, tx)
	if err != nil {
		return err
	}
	if err := validateGasChoices(catalog, choices); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pipeline_gas_choices WHERE user_id=$1`, userID); err != nil {
		return err
	}
	normalIDs := make([]int64, 0, len(choices))
	for typeID, compressedID := range choices {
		if compressedID > 0 {
			normalIDs = append(normalIDs, typeID)
		}
	}
	if len(normalIDs) > 0 {
		sort.Slice(normalIDs, func(i, j int) bool { return normalIDs[i] < normalIDs[j] })
		compressedIDs := make([]int64, len(normalIDs))
		for i, typeID := range normalIDs {
			compressedIDs[i] = choices[typeID]
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pipeline_gas_choices(user_id,gas_type_id,compressed_type_id)
			SELECT $1,normal_id,compressed_id
			FROM unnest($2::bigint[],$3::bigint[]) AS selected(normal_id,compressed_id)`,
			userID, normalIDs, compressedIDs); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE pipeline_material_settings SET revision=revision+1 WHERE user_id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
