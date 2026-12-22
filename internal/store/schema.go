package store

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// The schema, one embedded file per step in schema_pg/. schemaSteps
// discovers and orders them numerically by their filename prefix, and
// migrateSchema applies whichever a database is missing, each in one
// transaction, recording it in schema_migrations. A new schema change
// is simply the next numbered .sql file in schema_pg/.

//go:embed schema_pg/*.sql
var schemaPGFS embed.FS

//go:embed schema_pg_baseline.sql
var schemaPGBaseline string

// schemaBaselineVersion is the highest schema_pg step folded into
// schema_pg_baseline.sql. Fresh databases apply the baseline snapshot
// in one transaction and record every step up to this version, then
// run any newer numbered steps on top. Existing databases skip the
// baseline completely and replay only the numbered steps they are
// missing.
const schemaBaselineVersion = 241

// legacyProbes counts the objects steps 1–6 create. They exist for
// databases that predate schema_migrations: a step whose objects are
// already there is recorded as applied instead of being run again.
// Steps added from 7 onward leave legacyProbe empty; the record alone
// decides.
var legacyProbes = map[int]string{
	// The baseline carries the sessions table too (pgxstore does not
	// create it).
	1: `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'users'`,
	2: `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'market_station_leaderboard'`,
	3: `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'local_fittings' AND column_name = 'is_public'`,
	4: `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'industry_cost_indices'`,
	5: `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'restock_targets'`,
	6: `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'clone_names'`,
}

// schemaStep is one numbered file in schema_pg. Steps apply in
// version order, each exactly once per database; schema_migrations
// records which ones have landed.
type schemaStep struct {
	version int
	name    string
	script  string
	// legacyProbe counts the objects the step creates. It exists
	// for databases that predate schema_migrations: a step whose
	// objects are already there is recorded as applied instead of
	// being run again. Steps added from here on leave it empty,
	// the record alone decides.
	legacyProbe string
}

// schemaSteps discovers every numbered .sql file in schema_pg/ and
// returns them sorted numerically by version prefix. Gaps in numbering
// (for example 128 and 190) are preserved as-is.
var schemaSteps = sync.OnceValue(func() []schemaStep {
	entries, err := fs.ReadDir(schemaPGFS, "schema_pg")
	if err != nil {
		panic(fmt.Sprintf("schema: read embedded schema_pg: %v", err))
	}
	steps := make([]schemaStep, 0, len(entries))
	seen := make(map[int]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, rest, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			panic(fmt.Sprintf("schema: migration file %q missing numeric prefix", entry.Name()))
		}
		version, err := strconv.Atoi(prefix)
		if err != nil || version <= 0 {
			panic(fmt.Sprintf("schema: invalid version prefix in %q: %v", entry.Name(), err))
		}
		if prev, dup := seen[version]; dup {
			panic(fmt.Sprintf("schema: duplicate version %d in %q and %q", version, prev, entry.Name()))
		}
		seen[version] = entry.Name()
		raw, err := schemaPGFS.ReadFile("schema_pg/" + entry.Name())
		if err != nil {
			panic(fmt.Sprintf("schema: read %q: %v", entry.Name(), err))
		}
		steps = append(steps, schemaStep{
			version:     version,
			name:        strings.TrimSuffix(rest, ".sql"),
			script:      string(raw),
			legacyProbe: legacyProbes[version],
		})
	}
	slices.SortFunc(steps, func(a, b schemaStep) int {
		return cmp.Compare(a.version, b.version)
	})
	return steps
})

// schemaMigrationsDDL is the record of applied steps. It lives
// here rather than in schema_pg because it has to exist before any
// step can be recorded.
const schemaMigrationsDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`

// migrateSchema applies every schema step the database is missing,
// in order. Fresh databases take the single-transaction baseline fast
// path through schemaBaselineVersion and then apply any newer steps;
// existing databases skip the baseline and replay only missing steps.
func migrateSchema(ctx context.Context, conn *sql.DB) error {
	if err := prepareSchema(ctx, conn); err != nil {
		return fmt.Errorf("schema bootstrap: %w", err)
	}
	return migrateSchemaSteps(ctx, conn)
}

func migrateSchemaSteps(ctx context.Context, conn *sql.DB) error {
	recorded, err := loadRecordedSchemaVersions(ctx, conn)
	if err != nil {
		return fmt.Errorf("schema: load recorded versions: %w", err)
	}
	for _, step := range schemaSteps() {
		if recorded[step.version] {
			continue
		}
		if err := applySchemaStep(ctx, conn, step); err != nil {
			return fmt.Errorf("schema step %03d (%s): %w", step.version, step.name, err)
		}
	}
	return nil
}

func loadRecordedSchemaVersions(ctx context.Context, conn *sql.DB) (map[int]bool, error) {
	rows, err := conn.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	recorded := make(map[int]bool)
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		recorded[v] = true
	}
	return recorded, rows.Err()
}

// prepareSchema loads the baseline on an empty database and reconciles
// historical migration numbers on an existing database. It holds the
// migration lock so records are ready before any process reads the
// applied versions.
func prepareSchema(ctx context.Context, conn *sql.DB) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(1165387091)`); err != nil {
		return err
	}
	// Create the ledger under the lock: concurrent first starts must
	// not race CREATE TABLE IF NOT EXISTS in the system catalogs.
	if _, err := tx.ExecContext(ctx, schemaMigrationsDDL); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	var recorded int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&recorded); err != nil {
		return err
	}
	if recorded > 0 {
		if err := reconcileSchemaVersions(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	var existingUsers int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'users'`,
	).Scan(&existingUsers); err != nil {
		return err
	}
	if existingUsers > 0 {
		return tx.Commit()
	}

	for _, stmt := range splitSchemaStatements(schemaPGBaseline) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("baseline (v%03d): %w", schemaBaselineVersion, err)
		}
	}
	for _, step := range schemaSteps() {
		if step.version > schemaBaselineVersion {
			break
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, step.version, step.name,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func reconcileSchemaVersions(ctx context.Context, tx *sql.Tx) error {
	// Move records in dependency order to free reused versions. Match
	// by name as well as version so upstream records stay in place.
	for _, migration := range []struct {
		oldVersion, newVersion int
		name                   string
	}{
		{237, 250, "webauthn_credential_flags"},
		{241, 250, "webauthn_credential_flags"},
		{238, 251, "market_maintenance"},
		{242, 251, "market_maintenance"},
		{245, 241, "mark_unconstrained"},
		{247, 248, "corp_asset_values"},
		{246, 247, "corp_snapshot_provenance"},
		{245, 246, "corp_asset_settings"},
	} {
		if _, err := tx.ExecContext(ctx,
			`UPDATE schema_migrations SET version = $1 WHERE version = $2 AND name = $3`,
			migration.newVersion, migration.oldVersion, migration.name,
		); err != nil {
			return fmt.Errorf("renumber %s migration: %w", migration.name, err)
		}
	}
	return nil
}

// applySchemaStep lands one step atomically: its statements and
// its schema_migrations row commit together or not at all (DDL is
// transactional in Postgres). A step that fails halfway therefore
// leaves nothing behind for the next boot to mistake for a
// finished schema, it simply runs again. The advisory lock keeps
// two processes starting at the same moment (the server and a
// maintenance run) from applying the same step twice; it is
// released with the transaction.
func applySchemaStep(ctx context.Context, conn *sql.DB, step schemaStep) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op once committed

	// Migrations run DDL and one-time backfills that may outlast a
	// server-wide statement_timeout; clear it for this transaction only.
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
		return err
	}

	// 1165387091 is "EveS" in ASCII (0x45766553): an arbitrary
	// key this app alone takes.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(1165387091)`); err != nil {
		return err
	}
	var recorded int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = $1`, step.version,
	).Scan(&recorded); err != nil {
		return err
	}
	if recorded > 0 {
		return tx.Commit()
	}

	present := 0
	if step.legacyProbe != "" {
		if err := tx.QueryRowContext(ctx, step.legacyProbe).Scan(&present); err != nil {
			return err
		}
	}
	if present == 0 {
		for _, stmt := range splitSchemaStatements(step.script) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, step.version, step.name,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// splitSchemaStatements cuts a schema script into its statements (the
// pgx stdlib driver executes one statement at a time). The split is
// lexically aware: semicolons inside string literals, quoted
// identifiers, comments, and dollar-quoted function bodies do not end a
// statement, and comments are stripped.
func splitSchemaStatements(script string) []string {
	var stmts []string
	var cur strings.Builder
	flush := func() {
		if stmt := strings.TrimSpace(cur.String()); stmt != "" {
			stmts = append(stmts, stmt)
		}
		cur.Reset()
	}
	i, n := 0, len(script)
	for i < n {
		c := script[i]
		switch {
		case c == ';':
			flush()
			i++
		case c == '\'':
			i = copyQuoted(&cur, script, i, '\'', isEscapeStringPrefix(script, i))
		case c == '"':
			i = copyQuoted(&cur, script, i, '"', false)
		case c == '-' && i+1 < n && script[i+1] == '-':
			// Line comment to the end of the line; the newline that
			// ends it is not skipped, so the tokens around it cannot fuse.
			j := i + 2
			for j < n && script[j] != '\n' {
				j++
			}
			i = j
		case c == '/' && i+1 < n && script[i+1] == '*':
			// Block comment, which nests in Postgres; a space
			// stays behind for the same reason as above.
			depth := 1
			j := i + 2
			for j < n && depth > 0 {
				if script[j] == '/' && j+1 < n && script[j+1] == '*' {
					depth++
					j += 2
				} else if script[j] == '*' && j+1 < n && script[j+1] == '/' {
					depth--
					j += 2
				} else {
					j++
				}
			}
			cur.WriteByte(' ')
			i = j
		case c == '$':
			if end, ok := scanDollarQuote(script, i); ok {
				cur.WriteString(script[i:end])
				i = end
			} else {
				cur.WriteByte(c) // a $1 parameter, not a quote
				i++
			}
		default:
			cur.WriteByte(c)
			i++
		}
	}
	flush()
	return stmts
}

// copyQuoted copies a '- or "-quoted span starting at script[i]
// (the opening quote) into cur and returns the index past it. A
// doubled quote is an escaped quote; with escapes (E'...' strings)
// a backslash escapes the next byte too. An unterminated span
// copies to the end and lets Postgres report the error.
func copyQuoted(cur *strings.Builder, script string, i int, quote byte, escapes bool) int {
	j, n := i+1, len(script)
	for j < n {
		if escapes && script[j] == '\\' {
			j += 2
			continue
		}
		if script[j] == quote {
			if j+1 < n && script[j+1] == quote {
				j += 2
				continue
			}
			j++
			break
		}
		j++
	}
	if j > n {
		j = n
	}
	cur.WriteString(script[i:j])
	return j
}

// isEscapeStringPrefix reports whether the quote at script[i] opens
// an E'...' escape string: an E immediately before it that is not
// itself part of a longer identifier.
func isEscapeStringPrefix(script string, i int) bool {
	if i == 0 || (script[i-1] != 'e' && script[i-1] != 'E') {
		return false
	}
	if i >= 2 && isIdentByte(script[i-2]) {
		return false
	}
	return true
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// scanDollarQuote matches the dollar-quoted body starting at
// script[i] (the opening $) and returns the index past its closing
// tag. It reports false when the $ opens no quote (a $1 parameter)
// or the body never closes (copied literally; Postgres reports it).
func scanDollarQuote(script string, i int) (int, bool) {
	j, n := i+1, len(script)
	if j < n && script[j] >= '0' && script[j] <= '9' {
		return 0, false // $1: a parameter (tags never start with a digit)
	}
	for j < n && script[j] != '$' {
		if !isDollarTagByte(script[j]) {
			return 0, false
		}
		j++
	}
	if j >= n {
		return 0, false
	}
	tag := script[i : j+1]
	end := strings.Index(script[j+1:], tag)
	if end < 0 {
		return 0, false
	}
	return j + 1 + end + len(tag), true
}

func isDollarTagByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
