package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// BlueprintDefaultScope describes one supported scoped default rule. Kind is
// "blueprint" or "reaction" for group scopes, and empty for the mixed
// catch-all scope.
type BlueprintDefaultScope struct {
	Key  string
	Name string
	Kind string
}

// BlueprintDefaultChange is one exact or scoped default mutation returned by
// ListBlueprintDefaultRules or submitted to SaveBlueprintDefaults. Scope is
// empty for an exact recipe default and otherwise a group key including
// "all". Remove deletes the row instead of saving it.
type BlueprintDefaultChange struct {
	Default BlueprintDefault
	Scope   string
	Token   string
	Remove  bool
}

const (
	blueprintDefaultScopeAll               = "all"
	blueprintDefaultScopeUnrefinedReaction = "unrefined_reaction"
	blueprintDefaultScopeBasicReaction     = "basic_reaction"
	blueprintDefaultScopeAdvancedReaction  = "advanced_reaction"
	blueprintDefaultScopeGas               = "gas"
	blueprintDefaultScopeFuel              = "fuel"
	blueprintDefaultScopeComponents        = "components"
	blueprintDefaultScopeManufacturing     = "manufacturing"
)

var blueprintDefaultScopes = []BlueprintDefaultScope{
	{Key: blueprintDefaultScopeAll, Name: "All blueprints and formulas", Kind: ""},
	{Key: blueprintDefaultScopeUnrefinedReaction, Name: "Unrefined reactions", Kind: "reaction"},
	{Key: blueprintDefaultScopeBasicReaction, Name: "Basic reactions", Kind: "reaction"},
	{Key: blueprintDefaultScopeAdvancedReaction, Name: "Advanced reactions", Kind: "reaction"},
	{Key: blueprintDefaultScopeGas, Name: "Gas reactions", Kind: "reaction"},
	{Key: blueprintDefaultScopeFuel, Name: "Fuel blocks", Kind: "blueprint"},
	{Key: blueprintDefaultScopeComponents, Name: "Components", Kind: "blueprint"},
	{Key: blueprintDefaultScopeManufacturing, Name: "Other manufacturing", Kind: "blueprint"},
}

// BlueprintDefaultScopes returns the supported scoped default definitions in
// display order. The returned slice is a copy.
func BlueprintDefaultScopes() []BlueprintDefaultScope {
	return append([]BlueprintDefaultScope(nil), blueprintDefaultScopes...)
}

func blueprintDefaultScopeByKey(key string) (BlueprintDefaultScope, bool) {
	for _, scope := range blueprintDefaultScopes {
		if scope.Key == key {
			return scope, true
		}
	}
	return BlueprintDefaultScope{}, false
}

func blueprintDefaultScopeOrder(key string) int {
	for i, scope := range blueprintDefaultScopes {
		if scope.Key == key {
			return i
		}
	}
	return len(blueprintDefaultScopes)
}

type blueprintDefaultRule struct {
	Scope   string           `json:"scope"`
	Default BlueprintDefault `json:"default"`
}

func normalizeScopedBlueprintDefault(d BlueprintDefault) BlueprintDefault {
	d.RecipeKind = ""
	d.RecipeID = 0
	return d
}

func normalizeBlueprintDefaultRules(rules []blueprintDefaultRule) []blueprintDefaultRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]blueprintDefaultRule, 0, len(rules))
	seen := make(map[string]bool, len(rules))
	for _, rule := range rules {
		scope := strings.TrimSpace(rule.Scope)
		if _, ok := blueprintDefaultScopeByKey(scope); !ok || seen[scope] {
			continue
		}
		seen[scope] = true
		out = append(out, blueprintDefaultRule{
			Scope:   scope,
			Default: normalizeScopedBlueprintDefault(rule.Default),
		})
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		return blueprintDefaultScopeOrder(out[i].Scope) < blueprintDefaultScopeOrder(out[j].Scope)
	})
	return out
}

// BlueprintDefaultToken returns a deterministic optimistic-concurrency token
// covering the complete saved row, or its absence when d is nil.
func BlueprintDefaultToken(d *BlueprintDefault) string {
	var payload struct {
		Present            bool   `json:"present"`
		RecipeKind         string `json:"recipe_kind"`
		RecipeID           int64  `json:"recipe_id"`
		MakeProduct        bool   `json:"make_product"`
		MaterialEfficiency int32  `json:"material_efficiency"`
		TimeEfficiency     int32  `json:"time_efficiency"`
		MaxRunsPerLine     int64  `json:"max_runs_per_line"`
		DecryptorTypeID    *int64 `json:"decryptor_type_id"`
		OriginID           *int64 `json:"origin_id"`
		FacilityID         *int64 `json:"facility_id"`
	}
	if d != nil {
		payload.Present = true
		payload.RecipeKind = d.RecipeKind
		payload.RecipeID = d.RecipeID
		payload.MakeProduct = d.MakeProduct
		payload.MaterialEfficiency = d.MaterialEfficiency
		payload.TimeEfficiency = d.TimeEfficiency
		payload.MaxRunsPerLine = d.MaxRunsPerLine
		payload.DecryptorTypeID = d.DecryptorTypeID
		payload.OriginID = d.OriginID
		payload.FacilityID = d.FacilityID
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func loadBlueprintDefaultForUpdate(ctx context.Context, tx pgx.Tx, userID int64, kind string, recipeID int64) (*BlueprintDefault, error) {
	var d BlueprintDefault
	err := tx.QueryRow(ctx, `SELECT recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,
		max_runs_per_line,decryptor_type_id,origin_id,facility_id FROM pipeline_blueprint_defaults
		WHERE user_id=$1 AND recipe_kind=$2 AND recipe_id=$3`, userID, kind, recipeID).Scan(
		&d.RecipeKind, &d.RecipeID, &d.MakeProduct, &d.MaterialEfficiency, &d.TimeEfficiency,
		&d.MaxRunsPerLine, &d.DecryptorTypeID, &d.OriginID, &d.FacilityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func loadScopedBlueprintDefaultForUpdate(ctx context.Context, tx pgx.Tx, userID int64, scope string) (*BlueprintDefault, error) {
	var d BlueprintDefault
	err := tx.QueryRow(ctx, `SELECT make_product,material_efficiency,time_efficiency,max_runs_per_line,
		decryptor_type_id,origin_id,facility_id FROM pipeline_blueprint_default_rules
		WHERE user_id=$1 AND scope=$2`, userID, scope).Scan(
		&d.MakeProduct, &d.MaterialEfficiency, &d.TimeEfficiency,
		&d.MaxRunsPerLine, &d.DecryptorTypeID, &d.OriginID, &d.FacilityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.RecipeKind = ""
	d.RecipeID = 0
	return &d, nil
}

func loadScopedBlueprintDefaults(ctx context.Context, q settingsQuerier, userID int64) ([]blueprintDefaultRule, error) {
	rows, err := q.Query(ctx, `SELECT scope,make_product,material_efficiency,time_efficiency,max_runs_per_line,
		decryptor_type_id,origin_id,facility_id FROM pipeline_blueprint_default_rules
		WHERE user_id=$1 ORDER BY scope`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []blueprintDefaultRule
	for rows.Next() {
		var rule blueprintDefaultRule
		if err := rows.Scan(&rule.Scope, &rule.Default.MakeProduct, &rule.Default.MaterialEfficiency,
			&rule.Default.TimeEfficiency, &rule.Default.MaxRunsPerLine, &rule.Default.DecryptorTypeID,
			&rule.Default.OriginID, &rule.Default.FacilityID); err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return normalizeBlueprintDefaultRules(out), nil
}

func validBlueprintDefaultShape(d BlueprintDefault) bool {
	return (d.RecipeKind == "blueprint" || d.RecipeKind == "reaction") &&
		d.RecipeID > 0 &&
		d.MaterialEfficiency >= 0 && d.MaterialEfficiency <= 10 &&
		d.TimeEfficiency >= 0 && d.TimeEfficiency <= 20 &&
		d.MaxRunsPerLine > 0 &&
		(d.FacilityID == nil || *d.FacilityID > 0) &&
		(d.DecryptorTypeID == nil || *d.DecryptorTypeID > 0) &&
		(d.OriginID == nil || *d.OriginID > 0) &&
		(d.RecipeKind != "reaction" || (d.MaterialEfficiency == 0 && d.TimeEfficiency == 0 &&
			d.DecryptorTypeID == nil && d.OriginID == nil))
}

func validScopedBlueprintDefaultShape(scope BlueprintDefaultScope, d BlueprintDefault) bool {
	if d.MaterialEfficiency < 0 || d.MaterialEfficiency > 10 ||
		d.TimeEfficiency < 0 || d.TimeEfficiency > 20 ||
		d.MaxRunsPerLine <= 0 ||
		(d.FacilityID != nil && *d.FacilityID <= 0) ||
		(d.DecryptorTypeID != nil && *d.DecryptorTypeID <= 0) ||
		(d.OriginID != nil && *d.OriginID <= 0) {
		return false
	}
	if scope.Kind == "reaction" && (d.MaterialEfficiency != 0 || d.TimeEfficiency != 0 ||
		d.DecryptorTypeID != nil || d.OriginID != nil) {
		return false
	}
	return true
}

func (s Store) validateExactBlueprintDefaultInTx(ctx context.Context, tx pgx.Tx, userID int64, d BlueprintDefault) error {
	var productID int64
	err := tx.QueryRow(ctx, `SELECT b.product_type_id
		FROM sde_blueprints b JOIN sde_types t ON t.type_id=b.blueprint_type_id AND t.published=1
		WHERE b.blueprint_type_id=$1 AND b.is_reaction=$2`, d.RecipeID, d.RecipeKind == "reaction").Scan(&productID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("recipe is not a published %s", d.RecipeKind)
	}
	if err != nil {
		return err
	}
	if productID <= 0 {
		return fmt.Errorf("recipe product unavailable")
	}
	var valid bool
	if d.FacilityID != nil {
		if *d.FacilityID <= 0 {
			return fmt.Errorf("invalid facility")
		}
		activity := "manufacturing"
		if d.RecipeKind == "reaction" {
			activity = "reaction"
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_industry_facilities WHERE id=$1 AND user_id=$2 AND activity=$3)`,
			*d.FacilityID, userID, activity).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("facility is not owned by this account or configured for the activity")
		}
		if s.ResolveSite != nil {
			site, err := s.ResolveSite(ctx, tx, userID,
				Route{ProductID: productID, Kind: d.RecipeKind, RecipeID: d.RecipeID}, *d.FacilityID, 0)
			if err != nil {
				return fmt.Errorf("facility is not eligible for this recipe: %w", err)
			}
			if site.Review || site.ID != *d.FacilityID {
				reason := strings.TrimSpace(site.Explanation)
				if reason == "" {
					reason = "facility is not eligible for this recipe"
				}
				return fmt.Errorf("facility is not eligible for this recipe: %s", reason)
			}
		}
	}
	if d.DecryptorTypeID != nil {
		if *d.DecryptorTypeID <= 0 {
			return fmt.Errorf("invalid decryptor")
		}
		inventable, err := publishedInventableBlueprint(ctx, tx, d.RecipeID)
		if err != nil {
			return err
		}
		valid = inventable
		if valid {
			valid, err = publishedDecryptorType(ctx, tx, *d.DecryptorTypeID)
			if err != nil {
				return err
			}
		}
		if !valid {
			return fmt.Errorf("decryptor or invention route unavailable")
		}
	}
	if d.OriginID != nil {
		if *d.OriginID <= 0 {
			return fmt.Errorf("invalid invention origin")
		}
		valid, err := publishedInventionOrigin(ctx, tx, d.RecipeID, *d.OriginID)
		if err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("invention origin unavailable for this blueprint")
		}
	}
	return nil
}

func (s Store) validateScopedBlueprintDefaultInTx(ctx context.Context, tx pgx.Tx, userID int64, scope BlueprintDefaultScope, d BlueprintDefault) error {
	if d.FacilityID != nil {
		if *d.FacilityID <= 0 {
			return fmt.Errorf("invalid facility")
		}
		var activity string
		err := tx.QueryRow(ctx, `SELECT activity FROM user_industry_facilities WHERE id=$1 AND user_id=$2`,
			*d.FacilityID, userID).Scan(&activity)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("facility is not owned by this account")
		}
		if err != nil {
			return err
		}
		switch scope.Kind {
		case "reaction":
			if activity != "reaction" {
				return fmt.Errorf("facility activity does not match this formula default")
			}
		case "blueprint":
			if activity != "manufacturing" {
				return fmt.Errorf("facility activity does not match this blueprint default")
			}
		default:
			if activity != "manufacturing" && activity != "reaction" {
				return fmt.Errorf("facility activity does not match this default")
			}
		}
	}
	if d.DecryptorTypeID != nil {
		if *d.DecryptorTypeID <= 0 {
			return fmt.Errorf("invalid decryptor")
		}
		valid, err := publishedDecryptorType(ctx, tx, *d.DecryptorTypeID)
		if err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("decryptor unavailable")
		}
	}
	if d.OriginID != nil {
		if *d.OriginID <= 0 {
			return fmt.Errorf("invalid invention origin")
		}
		var valid bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sde_invention i
			JOIN sde_types t ON t.type_id=i.blueprint_type_id AND t.published=1
			WHERE i.blueprint_type_id=$1)`, *d.OriginID).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("invention origin unavailable")
		}
	}
	return nil
}

// SaveBlueprintDefault validates ownership and current SDE evidence before
// storing a preference. Existing jobs retain their copied snapshot.
func (s Store) SaveBlueprintDefault(ctx context.Context, userID int64, d BlueprintDefault) error {
	return s.SaveBlueprintDefaultWithToken(ctx, userID, d, "")
}

// SaveBlueprintDefaultWithToken saves a blueprint/formula default after
// checking the deterministic per-row token under the user lock. An empty
// expectedToken preserves legacy callers; a stale non-empty token returns
// ErrConflict without writing.
func (s Store) SaveBlueprintDefaultWithToken(ctx context.Context, userID int64, d BlueprintDefault, expectedToken string) error {
	if userID <= 0 || !validBlueprintDefaultShape(d) {
		return fmt.Errorf("invalid blueprint settings")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if expectedToken != "" {
		current, err := loadBlueprintDefaultForUpdate(ctx, tx, userID, d.RecipeKind, d.RecipeID)
		if err != nil {
			return err
		}
		if expectedToken != BlueprintDefaultToken(current) {
			return ErrConflict
		}
	}
	if err := s.validateExactBlueprintDefaultInTx(ctx, tx, userID, d); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults(user_id,recipe_kind,recipe_id,make_product,
		material_efficiency,time_efficiency,max_runs_per_line,decryptor_type_id,origin_id,facility_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT(user_id,recipe_kind,recipe_id) DO UPDATE SET make_product=EXCLUDED.make_product,
		material_efficiency=EXCLUDED.material_efficiency,time_efficiency=EXCLUDED.time_efficiency,
		max_runs_per_line=EXCLUDED.max_runs_per_line,decryptor_type_id=EXCLUDED.decryptor_type_id,
		origin_id=EXCLUDED.origin_id,facility_id=EXCLUDED.facility_id`,
		userID, d.RecipeKind, d.RecipeID, d.MakeProduct, d.MaterialEfficiency, d.TimeEfficiency,
		d.MaxRunsPerLine, d.DecryptorTypeID, d.OriginID, d.FacilityID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type normalizedBlueprintDefaultChange struct {
	scope    string
	scopeDef BlueprintDefaultScope
	kind     string
	recipeID int64
	d        BlueprintDefault
	token    string
	remove   bool
}

func normalizeBlueprintDefaultChanges(changes []BlueprintDefaultChange) ([]normalizedBlueprintDefaultChange, error) {
	if len(changes) == 0 {
		return nil, fmt.Errorf("invalid blueprint settings")
	}
	out := make([]normalizedBlueprintDefaultChange, 0, len(changes))
	seen := make(map[string]bool, len(changes))
	for _, change := range changes {
		scopeKey := strings.TrimSpace(change.Scope)
		item := normalizedBlueprintDefaultChange{
			scope: scopeKey, d: change.Default, token: change.Token, remove: change.Remove,
		}
		if scopeKey == "" {
			if change.Remove {
				if (change.Default.RecipeKind != "blueprint" && change.Default.RecipeKind != "reaction") ||
					change.Default.RecipeID <= 0 {
					return nil, ErrNotFound
				}
			} else if !validBlueprintDefaultShape(change.Default) {
				return nil, fmt.Errorf("invalid blueprint settings")
			}
			item.kind = change.Default.RecipeKind
			item.recipeID = change.Default.RecipeID
			key := "exact:" + item.kind + ":" + fmt.Sprintf("%d", item.recipeID)
			if seen[key] {
				return nil, fmt.Errorf("duplicate blueprint default change")
			}
			seen[key] = true
		} else {
			scope, ok := blueprintDefaultScopeByKey(scopeKey)
			if !ok {
				return nil, fmt.Errorf("invalid blueprint default scope")
			}
			item.scopeDef = scope
			if !change.Remove {
				item.d = normalizeScopedBlueprintDefault(change.Default)
				if !validScopedBlueprintDefaultShape(scope, item.d) {
					return nil, fmt.Errorf("invalid blueprint settings")
				}
			}
			key := "scope:" + scopeKey
			if seen[key] {
				return nil, fmt.Errorf("duplicate blueprint default change")
			}
			seen[key] = true
		}
		out = append(out, item)
	}
	return out, nil
}

// SaveBlueprintDefaults applies several exact and scoped default additions,
// updates and removals in one transaction. Every change is validated under
// the account lock; a stale non-empty token returns ErrConflict and rolls back
// every change in the batch.
func (s Store) SaveBlueprintDefaults(ctx context.Context, userID int64, changes []BlueprintDefaultChange) error {
	if userID <= 0 {
		return ErrNotFound
	}
	normalized, err := normalizeBlueprintDefaultChanges(changes)
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	for _, change := range normalized {
		var current *BlueprintDefault
		if change.scope == "" {
			current, err = loadBlueprintDefaultForUpdate(ctx, tx, userID, change.kind, change.recipeID)
		} else {
			current, err = loadScopedBlueprintDefaultForUpdate(ctx, tx, userID, change.scope)
		}
		if err != nil {
			return err
		}
		if change.token != "" && change.token != BlueprintDefaultToken(current) {
			return ErrConflict
		}
		if change.remove {
			var tag pgconn.CommandTag
			if change.scope == "" {
				tag, err = tx.Exec(ctx, `DELETE FROM pipeline_blueprint_defaults
					WHERE user_id=$1 AND recipe_kind=$2 AND recipe_id=$3`,
					userID, change.kind, change.recipeID)
			} else {
				tag, err = tx.Exec(ctx, `DELETE FROM pipeline_blueprint_default_rules
					WHERE user_id=$1 AND scope=$2`, userID, change.scope)
			}
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrNotFound
			}
			continue
		}
		if change.scope == "" {
			if err := s.validateExactBlueprintDefaultInTx(ctx, tx, userID, change.d); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults(user_id,recipe_kind,recipe_id,make_product,
				material_efficiency,time_efficiency,max_runs_per_line,decryptor_type_id,origin_id,facility_id)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
				ON CONFLICT(user_id,recipe_kind,recipe_id) DO UPDATE SET make_product=EXCLUDED.make_product,
				material_efficiency=EXCLUDED.material_efficiency,time_efficiency=EXCLUDED.time_efficiency,
				max_runs_per_line=EXCLUDED.max_runs_per_line,decryptor_type_id=EXCLUDED.decryptor_type_id,
				origin_id=EXCLUDED.origin_id,facility_id=EXCLUDED.facility_id`,
				userID, change.d.RecipeKind, change.d.RecipeID, change.d.MakeProduct,
				change.d.MaterialEfficiency, change.d.TimeEfficiency, change.d.MaxRunsPerLine,
				change.d.DecryptorTypeID, change.d.OriginID, change.d.FacilityID)
		} else {
			if err := s.validateScopedBlueprintDefaultInTx(ctx, tx, userID, change.scopeDef, change.d); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO pipeline_blueprint_default_rules(user_id,scope,make_product,
				material_efficiency,time_efficiency,max_runs_per_line,decryptor_type_id,origin_id,facility_id)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT(user_id,scope) DO UPDATE SET make_product=EXCLUDED.make_product,
				material_efficiency=EXCLUDED.material_efficiency,time_efficiency=EXCLUDED.time_efficiency,
				max_runs_per_line=EXCLUDED.max_runs_per_line,decryptor_type_id=EXCLUDED.decryptor_type_id,
				origin_id=EXCLUDED.origin_id,facility_id=EXCLUDED.facility_id`,
				userID, change.scope, change.d.MakeProduct, change.d.MaterialEfficiency,
				change.d.TimeEfficiency, change.d.MaxRunsPerLine, change.d.DecryptorTypeID,
				change.d.OriginID, change.d.FacilityID)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s Store) ListBlueprintDefaults(ctx context.Context, userID int64) ([]BlueprintDefault, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	rows, err := s.Pool.Query(ctx, `SELECT recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,
		max_runs_per_line,decryptor_type_id,origin_id,facility_id FROM pipeline_blueprint_defaults
		WHERE user_id=$1 ORDER BY recipe_kind,recipe_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlueprintDefault
	for rows.Next() {
		var d BlueprintDefault
		if err := rows.Scan(&d.RecipeKind, &d.RecipeID, &d.MakeProduct, &d.MaterialEfficiency, &d.TimeEfficiency,
			&d.MaxRunsPerLine, &d.DecryptorTypeID, &d.OriginID, &d.FacilityID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListBlueprintDefaultRules returns every exact default (Scope empty) followed
// by every scoped rule, each with its optimistic-concurrency token. Exact rows
// retain their existing recipe ordering; scoped rules follow the canonical
// BlueprintDefaultScopes order.
func (s Store) ListBlueprintDefaultRules(ctx context.Context, userID int64) ([]BlueprintDefaultChange, error) {
	if userID <= 0 {
		return nil, ErrNotFound
	}
	exact, err := s.ListBlueprintDefaults(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]BlueprintDefaultChange, 0, len(exact)+len(blueprintDefaultScopes))
	for i := range exact {
		d := exact[i]
		out = append(out, BlueprintDefaultChange{
			Default: d,
			Token:   BlueprintDefaultToken(&d),
		})
	}
	rules, err := loadScopedBlueprintDefaults(ctx, s.Pool, userID)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		d := normalizeScopedBlueprintDefault(rule.Default)
		out = append(out, BlueprintDefaultChange{
			Scope:   rule.Scope,
			Default: d,
			Token:   BlueprintDefaultToken(&d),
		})
	}
	return out, nil
}

func (s Store) DeleteBlueprintDefault(ctx context.Context, userID int64, kind string, recipeID int64) error {
	return s.DeleteBlueprintDefaultWithToken(ctx, userID, kind, recipeID, "")
}

// DeleteBlueprintDefaultWithToken deletes a blueprint/formula default after
// checking the deterministic per-row token under the user lock. An empty
// expectedToken preserves legacy callers; a stale token returns ErrConflict.
func (s Store) DeleteBlueprintDefaultWithToken(ctx context.Context, userID int64, kind string, recipeID int64, expectedToken string) error {
	if userID <= 0 || recipeID <= 0 || (kind != "blueprint" && kind != "reaction") {
		return ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if expectedToken != "" {
		current, err := loadBlueprintDefaultForUpdate(ctx, tx, userID, kind, recipeID)
		if err != nil {
			return err
		}
		if expectedToken != BlueprintDefaultToken(current) {
			return ErrConflict
		}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM pipeline_blueprint_defaults WHERE user_id=$1 AND recipe_kind=$2 AND recipe_id=$3`,
		userID, kind, recipeID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
