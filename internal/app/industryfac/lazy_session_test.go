package industryfac

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestLazySelectionSessionScope(t *testing.T) {
	type testTx struct{ pgx.Tx }
	a, b := &testTx{}, &testTx{}
	ctx := WithLazySelectionSession(t.Context())
	first := SessionFor(ctx, a)
	if first != SessionFor(ctx, a) {
		t.Fatal("same transaction did not reuse facility inputs")
	}
	if first == SessionFor(WithLazySelectionSession(t.Context()), a) {
		t.Fatal("facility inputs escaped request")
	}
	if first == SessionFor(ctx, b) || first == SessionFor(ctx, a) {
		t.Fatal("previous transaction's inputs were retained")
	}
}
