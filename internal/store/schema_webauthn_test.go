package store

import (
	"context"
	"testing"

	"evesynapse/internal/pgtest"
)

// Old credential rows survive the additive migration. Their missing
// flags cannot be reconstructed, so the default preserves the old
// device-bound behavior until a backup-eligible key is re-enrolled.
func TestWebAuthnCredentialFlagsMigration(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var userID, credentialID int64
	if err := conn.QueryRow(`INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`INSERT INTO webauthn_credentials
		(user_id, credential_id, public_key, sign_count, name)
		VALUES ($1, 'legacy-key'::bytea, 'legacy-public-key'::bytea, 7, 'Existing key')
		RETURNING id`, userID).Scan(&credentialID); err != nil {
		t.Fatal(err)
	}
	// Rewind just the new step to represent a pre-fix database.
	if _, err := conn.Exec(`ALTER TABLE webauthn_credentials DROP COLUMN credential_flags;
		DELETE FROM schema_migrations WHERE name = 'webauthn_credential_flags'`); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	conn.Close()

	// The normal startup migrator must apply the new step exactly once.
	for range 2 {
		conn, pool, err = Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var flags int
		var count int64
		var name string
		err = conn.QueryRow(`SELECT credential_flags, sign_count, name
			FROM webauthn_credentials WHERE id = $1`, credentialID).Scan(&flags, &count, &name)
		if err != nil || flags != 0 || count != 7 || name != "Existing key" {
			t.Fatalf("legacy credential changed: flags %d count %d name %q, err %v", flags, count, name, err)
		}
		pool.Close()
		conn.Close()
	}
}
