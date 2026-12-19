package reactions

import (
	"context"
	"errors"
	"sync"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/reactionplan"
	"github.com/jackc/pgx/v5"
)

// resolveEligibleExactReaction is the one place Reactions asks industryfac
// for a saved exact reaction facility's product-specific factors, including
// service, hull, security and fitting eligibility checks.
func resolveEligibleExactReaction(ctx context.Context, tx pgx.Tx, userID, facilityID, productID int64) (industryfac.ExactFactors, error) {
	return industryfac.ResolveEligibleExact(ctx, tx, userID, facilityID, productID, "reaction")
}

// exactReactionFacility resolves saved exact reaction factors per product
// inside one repeatable-read transaction and caches the answers for a render.
// A resolver failure is an unsupported product (returned as false), never a
// reason to fall back to the saved legacy tier labels.
type exactReactionFacility struct {
	ctx        context.Context
	deps       module.Deps
	userID     int64
	facilityID int64

	mu     sync.Mutex
	tx     pgx.Tx
	cache  map[int64]exactReactionEntry
	closed bool
}

type exactReactionEntry struct {
	factor reactionplan.ProductFactor
	ok     bool
}

func newExactReactionFacility(ctx context.Context, deps module.Deps, userID, facilityID int64) *exactReactionFacility {
	if userID <= 0 || facilityID <= 0 {
		return nil
	}
	return &exactReactionFacility{
		ctx: ctx, deps: deps, userID: userID, facilityID: facilityID,
		cache: map[int64]exactReactionEntry{},
	}
}

// FactorForProduct implements reactionplan.ProductFacility.
func (e *exactReactionFacility) FactorForProduct(productTypeID int64) (reactionplan.ProductFactor, bool) {
	if e == nil || productTypeID <= 0 {
		return reactionplan.ProductFactor{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if entry, ok := e.cache[productTypeID]; ok {
		return entry.factor, entry.ok
	}
	entry := exactReactionEntry{}
	if !e.closed {
		entry = e.resolveLocked(productTypeID)
	}
	e.cache[productTypeID] = entry
	return entry.factor, entry.ok
}

func (e *exactReactionFacility) resolveLocked(productTypeID int64) exactReactionEntry {
	if e.tx == nil {
		tx, err := e.deps.PGPool().BeginTx(e.ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			logging.Errorf("reactions: exact facility %d transaction: %v", e.facilityID, err)
			return exactReactionEntry{}
		}
		e.tx = tx
	}
	exact, err := resolveEligibleExactReaction(e.ctx, e.tx, e.userID, e.facilityID, productTypeID)
	if err == nil {
		factor := reactionplan.ProductFactor{Material: exact.Factors.Material, Time: exact.Factors.Time}
		if factor.Material > 0 && factor.Time > 0 {
			return exactReactionEntry{factor: factor, ok: true}
		}
		err = reactionplan.ErrUnsupportedFacility
	}
	// Product/service eligibility failures are expected safe omissions for an
	// exact facility; only unexpected resolver or data errors are logged.
	var ineligible *industryfac.FacilityEligibilityError
	if !errors.As(err, &ineligible) {
		logging.Errorf("reactions: exact facility %d product %d: %v", e.facilityID, productTypeID, err)
	}
	return exactReactionEntry{}
}

// Close rolls back the read transaction at the end of a render.
func (e *exactReactionFacility) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	if e.tx != nil {
		_ = e.tx.Rollback(context.Background())
		e.tx = nil
	}
}
