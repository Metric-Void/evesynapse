package pipeline

import (
	"context"
	"os"
	"testing"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

// TestMain wires the package's database tests to the shared embedded
// Postgres, started lazily by the first pgtest.FreshDSN call. Pure planning
// and progress-helper tests never call FreshDSN and stay database-free.
func TestMain(m *testing.M) {
	os.Exit(pgtest.TestMainWithTemplate(m, func(dsn string) error {
		conn, pool, err := store.Open(context.Background(), dsn)
		if err != nil {
			return err
		}
		conn.Close()
		pool.Close()
		return nil
	}))
}
