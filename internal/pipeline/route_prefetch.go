package pipeline

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// RouteProductPrefetcher is an optional request/transaction-local hook that
// lets a caller batch product-classification lookups for the routes discovered
// while loading a job definition. It must use only the supplied transaction
// snapshot and must not keep the callback or its cache beyond the request.
type RouteProductPrefetcher func(ctx context.Context, tx pgx.Tx, userID int64, routes []Route) error

type routeProductPrefetcherKey struct{}

// WithRouteProductPrefetcher attaches an optional per-request prefetch hook to
// ctx. Callers that do not attach one keep the existing per-resolution reads.
func WithRouteProductPrefetcher(ctx context.Context, prefetcher RouteProductPrefetcher) context.Context {
	if prefetcher == nil {
		return ctx
	}
	return context.WithValue(ctx, routeProductPrefetcherKey{}, prefetcher)
}

func prefetchRouteProducts(ctx context.Context, tx pgx.Tx, userID int64, routes []Route) error {
	if len(routes) == 0 {
		return nil
	}
	prefetcher, _ := ctx.Value(routeProductPrefetcherKey{}).(RouteProductPrefetcher)
	if prefetcher == nil {
		return nil
	}
	return prefetcher(ctx, tx, userID, routes)
}
