package industryfac

import (
	"context"
	"reflect"
	"strconv"
	"strings"

	"evesynapse/internal/industryrules"
	"github.com/jackc/pgx/v5"
)

// SelectionSession holds request- or transaction-local cached reads for saved
// facility selection. It is created for one transaction that does not edit
// facility selection inputs and is never shared between requests or
// transactions. Callers that want to share the
// preloaded facilities, product classifications and SDE facts across several
// resolutions in the same snapshot attach it to their context with
// WithSelectionSession. Without an attached session every public resolver uses
// a short-lived session for that call only.
type SelectionSession struct {
	tx pgx.Tx

	users   map[int64]*userSelectionState
	details map[int64]*siteDetailState

	products          map[int64]productCacheEntry
	hullRestrictions  map[hullBandKey]hullRestrictionCacheEntry
	serviceFits       map[serviceFitKey]serviceFitCacheEntry
	serviceLines      map[serviceLineKey]serviceLineCacheEntry
	sovereignties     map[int64]sovereigntyCacheEntry
	manufacturingHull map[int64]hullFactorsCacheEntry
	reactionHull      map[int64]reactionHullCacheEntry
	exactFactors      map[exactFactorKey]exactFactorCacheEntry
	rigCatalogs       map[rigCatalogKey]rigCatalogCacheEntry
	rigValidations    map[rigValidationKey]rigValidationCacheEntry
	inventionHulls    map[int64]inventionHullCacheEntry
	systemCostIndices map[costIndexKey]costIndexCacheEntry

	industryFilters       map[int64]*industryrules.Filter
	industryFiltersErr    error
	industryFiltersLoaded bool
}

type selectionSessionKey struct{}

// WithLazySelectionSession lets a serial operation whose store opens its own
// transaction share the same read cache across resolver callbacks. Never use
// this context concurrently or for writes to facilities or SDE data. Changing
// a job's facility *choice* is safe: it is an argument, not a cached input.
func WithLazySelectionSession(ctx context.Context) context.Context {
	return context.WithValue(ctx, selectionSessionKey{}, new(lazySelectionSession))
}

type lazySelectionSession struct{ current *SelectionSession }

// NewSelectionSession creates an empty cache bound to tx. It must only be used
// with that transaction (or its read-only snapshot) and is discarded with the
// request.
func NewSelectionSession(tx pgx.Tx) *SelectionSession {
	return &SelectionSession{
		tx:                tx,
		users:             map[int64]*userSelectionState{},
		details:           map[int64]*siteDetailState{},
		products:          map[int64]productCacheEntry{},
		hullRestrictions:  map[hullBandKey]hullRestrictionCacheEntry{},
		serviceFits:       map[serviceFitKey]serviceFitCacheEntry{},
		serviceLines:      map[serviceLineKey]serviceLineCacheEntry{},
		sovereignties:     map[int64]sovereigntyCacheEntry{},
		manufacturingHull: map[int64]hullFactorsCacheEntry{},
		reactionHull:      map[int64]reactionHullCacheEntry{},
		exactFactors:      map[exactFactorKey]exactFactorCacheEntry{},
		rigCatalogs:       map[rigCatalogKey]rigCatalogCacheEntry{},
		rigValidations:    map[rigValidationKey]rigValidationCacheEntry{},
		inventionHulls:    map[int64]inventionHullCacheEntry{},
		systemCostIndices: map[costIndexKey]costIndexCacheEntry{},
	}
}

// WithSelectionSession attaches a request/transaction-local selection cache
// to ctx. Callers must attach the same session only for the transaction it was
// created with and for the duration of that transaction.
func WithSelectionSession(ctx context.Context, session *SelectionSession) context.Context {
	if session == nil {
		return ctx
	}
	return context.WithValue(ctx, selectionSessionKey{}, session)
}

// SessionFor returns the attached session for tx, initializes a lazy one,
// or falls back to a call-local session when no matching cache is available.
func SessionFor(ctx context.Context, tx pgx.Tx) *SelectionSession {
	switch session := ctx.Value(selectionSessionKey{}).(type) {
	case *SelectionSession:
		if session != nil && sameTx(session.tx, tx) {
			return session
		}
	case *lazySelectionSession:
		if session.current == nil || !sameTx(session.current.tx, tx) {
			session.current = NewSelectionSession(tx)
		}
		return session.current
	}
	return NewSelectionSession(tx)
}

func sameTx(a, b pgx.Tx) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	switch va.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Ptr, reflect.Slice, reflect.UnsafePointer:
		return va.Pointer() == vb.Pointer()
	default:
		return va.Type().Comparable() && a == b
	}
}

type userSelectionState struct {
	sitesLoaded bool
	sites       []savedSite
	byID        map[int64]savedSite
}

type siteDetailState struct {
	servicesLoaded bool
	serviceIDs     []int64
	serviceNames   []string
	rigsLoaded     bool
	rigs           []FacilityRigEvidence
	fittedRigs     []FittedRig
}

func (s *SelectionSession) userState(userID int64) *userSelectionState {
	state := s.users[userID]
	if state == nil {
		state = &userSelectionState{byID: map[int64]savedSite{}}
		s.users[userID] = state
	}
	return state
}

func (s *SelectionSession) detailState(facilityID int64) *siteDetailState {
	state := s.details[facilityID]
	if state == nil {
		state = &siteDetailState{}
		s.details[facilityID] = state
	}
	return state
}

func uniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (s *SelectionSession) loadSavedSite(ctx context.Context, userID, facilityID int64) (savedSite, error) {
	state := s.userState(userID)
	if site, ok := state.byID[facilityID]; ok {
		return site, nil
	}
	if state.sitesLoaded {
		return savedSite{}, pgx.ErrNoRows
	}
	row := s.tx.QueryRow(ctx, `SELECT `+savedSiteColumns+`
		FROM user_industry_facilities f
		LEFT JOIN sde_systems s ON s.system_id=f.system_id
		WHERE f.user_id=$1 AND f.id=$2`, userID, facilityID)
	site, err := scanSavedSite(row.Scan)
	if err == nil {
		state.byID[facilityID] = site
	}
	return site, err
}

func (s *SelectionSession) loadUserSavedSites(ctx context.Context, userID int64) ([]savedSite, error) {
	state := s.userState(userID)
	if state.sitesLoaded {
		return state.sites, nil
	}
	rows, err := s.tx.Query(ctx, `SELECT `+savedSiteColumns+`
		FROM user_industry_facilities f
		LEFT JOIN sde_systems s ON s.system_id=f.system_id
		WHERE f.user_id=$1
		ORDER BY f.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sites []savedSite
	for rows.Next() {
		site, err := scanSavedSite(rows.Scan)
		if err != nil {
			return nil, err
		}
		sites = append(sites, site)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	state.sitesLoaded = true
	state.sites = sites
	for _, site := range sites {
		state.byID[site.FacilityID] = site
	}
	return sites, nil
}

// HasSavedFacilityActivity reports whether the account has at least one saved
// facility configured for activity, using the same per-user preload as
// automatic selection. It preserves the early check that avoids product/SDE
// classification when an account has no site for the activity at all.
func (s *SelectionSession) HasSavedFacilityActivity(ctx context.Context, userID int64, activity string) (bool, error) {
	sites, err := s.loadUserSavedSites(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, site := range sites {
		if site.Activity == activity {
			return true, nil
		}
	}
	return false, nil
}

// SavedFacilityName returns a saved facility's name for the account, using the
// preloaded sites when available. A missing/unowned facility returns
// pgx.ErrNoRows like the direct lookup did.
func (s *SelectionSession) SavedFacilityName(ctx context.Context, userID, facilityID int64) (string, error) {
	site, err := s.loadSavedSite(ctx, userID, facilityID)
	if err != nil {
		return "", err
	}
	return site.Name, nil
}

func (s *SelectionSession) ensureServices(ctx context.Context, facilityIDs []int64) error {
	var missing []int64
	for _, id := range uniquePositiveIDs(facilityIDs) {
		if !s.detailState(id).servicesLoaded {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	rows, err := s.tx.Query(ctx, `SELECT s.facility_id,s.service_type_id,COALESCE(t.name,'')
		FROM industry_facility_services s
		LEFT JOIN sde_types t ON t.type_id=s.service_type_id
		WHERE s.facility_id=ANY($1::bigint[])
		ORDER BY s.facility_id,s.slot`, missing)
	if err != nil {
		return err
	}
	defer rows.Close()
	type services struct {
		ids   []int64
		names []string
	}
	loaded := map[int64]*services{}
	for rows.Next() {
		var facilityID, serviceID int64
		var name string
		if err := rows.Scan(&facilityID, &serviceID, &name); err != nil {
			return err
		}
		entry := loaded[facilityID]
		if entry == nil {
			entry = &services{}
			loaded[facilityID] = entry
		}
		entry.ids = append(entry.ids, serviceID)
		entry.names = append(entry.names, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range missing {
		state := s.detailState(id)
		state.servicesLoaded = true
		entry := loaded[id]
		if entry != nil {
			state.serviceIDs = entry.ids
			state.serviceNames = entry.names
		} else {
			state.serviceIDs = nil
			state.serviceNames = nil
		}
	}
	return nil
}

func (s *SelectionSession) ensureRigs(ctx context.Context, facilityIDs []int64) error {
	var missing []int64
	for _, id := range uniquePositiveIDs(facilityIDs) {
		if !s.detailState(id).rigsLoaded {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	rows, err := s.tx.Query(ctx, `SELECT r.facility_id,r.slot,r.rig_type_id,COALESCE(t.name,'')
		FROM industry_facility_rigs r
		LEFT JOIN sde_types t ON t.type_id=r.rig_type_id
		WHERE r.facility_id=ANY($1::bigint[])
		ORDER BY r.facility_id,r.slot`, missing)
	if err != nil {
		return err
	}
	defer rows.Close()
	type rigs struct {
		evidence []FacilityRigEvidence
		fitted   []FittedRig
	}
	loaded := map[int64]*rigs{}
	for rows.Next() {
		var facilityID, slot, rigTypeID int64
		var name string
		if err := rows.Scan(&facilityID, &slot, &rigTypeID, &name); err != nil {
			return err
		}
		entry := loaded[facilityID]
		if entry == nil {
			entry = &rigs{}
			loaded[facilityID] = entry
		}
		entry.evidence = append(entry.evidence, FacilityRigEvidence{Slot: int(slot), TypeID: rigTypeID, Name: name})
		entry.fitted = append(entry.fitted, FittedRig{Slot: slot, TypeID: rigTypeID})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range missing {
		state := s.detailState(id)
		state.rigsLoaded = true
		entry := loaded[id]
		if entry != nil {
			state.rigs = entry.evidence
			state.fittedRigs = entry.fitted
		} else {
			state.rigs = nil
			state.fittedRigs = nil
		}
	}
	return nil
}

func (s *SelectionSession) preloadServicesForSites(ctx context.Context, sites []savedSite) error {
	ids := make([]int64, 0, len(sites))
	for _, site := range sites {
		ids = append(ids, site.FacilityID)
	}
	return s.ensureServices(ctx, ids)
}

func (s *SelectionSession) siteServices(ctx context.Context, site savedSite) ([]int64, []string, error) {
	if err := s.ensureServices(ctx, []int64{site.FacilityID}); err != nil {
		return nil, nil, err
	}
	state := s.detailState(site.FacilityID)
	return append([]int64(nil), state.serviceIDs...), append([]string(nil), state.serviceNames...), nil
}

func (s *SelectionSession) siteRigs(ctx context.Context, site savedSite) ([]FacilityRigEvidence, error) {
	if err := s.ensureRigs(ctx, []int64{site.FacilityID}); err != nil {
		return nil, err
	}
	state := s.detailState(site.FacilityID)
	return append([]FacilityRigEvidence(nil), state.rigs...), nil
}

func (s *SelectionSession) siteFittedRigs(ctx context.Context, site savedSite) ([]FittedRig, error) {
	if err := s.ensureRigs(ctx, []int64{site.FacilityID}); err != nil {
		return nil, err
	}
	state := s.detailState(site.FacilityID)
	return append([]FittedRig(nil), state.fittedRigs...), nil
}

type productCacheEntry struct {
	product industryrules.Product
	err     error
}

func (s *SelectionSession) selectionProduct(ctx context.Context, productID int64) (industryrules.Product, error) {
	if entry, ok := s.products[productID]; ok {
		return entry.product, entry.err
	}
	var product industryrules.Product
	err := s.tx.QueryRow(ctx, `SELECT t.type_id,t.group_id,g.category_id
		FROM sde_types t JOIN sde_groups g ON g.group_id=t.group_id
		WHERE t.type_id=$1 AND t.published=1`, productID).
		Scan(&product.TypeID, &product.GroupID, &product.CategoryID)
	s.products[productID] = productCacheEntry{product: product, err: err}
	return product, err
}

// PrefetchProducts loads product classifications for all requested IDs in one
// query, caching the same rows selectionProduct reads. Published types absent
// from the result are cached as pgx.ErrNoRows so later resolutions handle a
// missing classification identically without another query. Only explicitly
// requested product IDs are read; the SDE is never loaded wholesale.
func (s *SelectionSession) PrefetchProducts(ctx context.Context, productIDs []int64) error {
	missing := make([]int64, 0, len(productIDs))
	seen := make(map[int64]bool, len(productIDs))
	for _, id := range productIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := s.products[id]; ok {
			continue
		}
		missing = append(missing, id)
	}
	if len(missing) == 0 {
		return nil
	}
	rows, err := s.tx.Query(ctx, `SELECT t.type_id,t.group_id,g.category_id
		FROM sde_types t JOIN sde_groups g ON g.group_id=t.group_id
		WHERE t.type_id=ANY($1::bigint[]) AND t.published=1`, missing)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := make(map[int64]industryrules.Product, len(missing))
	for rows.Next() {
		var product industryrules.Product
		if err := rows.Scan(&product.TypeID, &product.GroupID, &product.CategoryID); err != nil {
			return err
		}
		found[product.TypeID] = product
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range missing {
		if product, ok := found[id]; ok {
			s.products[id] = productCacheEntry{product: product}
		} else {
			s.products[id] = productCacheEntry{err: pgx.ErrNoRows}
		}
	}
	return nil
}

type hullBandKey struct {
	hullID int64
	band   string
}

type hullRestrictionCacheEntry struct {
	denied bool
	reason string
	err    error
}

type serviceFitKey struct {
	hullID   int64
	band     string
	services string
}

type serviceFitCacheEntry struct {
	hull  industryrules.ServiceFitHull
	items []industryrules.ServiceFitItem
	err   error
}

type serviceLineKey struct {
	serviceID  int64
	activityID int64
}

type serviceLineDetail struct {
	lineID int64
	kind   *string
	member *int64
}

type serviceLineCacheEntry struct {
	details []serviceLineDetail
	err     error
}

type sovereigntyCacheEntry struct {
	required bool
	err      error
}

type hullFactorsCacheEntry struct {
	hull industryrules.Factors
	err  error
}

type reactionHullCacheEntry struct {
	time float64
	err  error
}

type exactFactorKey struct {
	userID     int64
	facilityID int64
	productID  int64
	activity   string
}

type exactFactorCacheEntry struct {
	exact ExactFactors
	err   error
}

type rigCatalogKey struct {
	band string
	rigs string
}

type rigCatalogCacheEntry struct {
	modifiers []industryrules.Modifier
	err       error
}

type rigValidationKey struct {
	hullID int64
	rigs   string
}

type rigValidationCacheEntry struct {
	err error
}

func joinInt64s(ids []int64) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}

func fittedRigKey(rigs []FittedRig) string {
	var b strings.Builder
	for i, rig := range rigs {
		if i > 0 {
			b.WriteByte(';')
		}
		b.WriteString(strconv.FormatInt(rig.Slot, 10))
		b.WriteByte(':')
		b.WriteString(strconv.FormatInt(rig.TypeID, 10))
	}
	return b.String()
}

func cloneBoolMap(in map[int64]bool) map[int64]bool {
	if in == nil {
		return nil
	}
	out := make(map[int64]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneServiceFitItems(hull industryrules.ServiceFitHull, items []industryrules.ServiceFitItem) (industryrules.ServiceFitHull, []industryrules.ServiceFitItem) {
	if items == nil {
		return hull, nil
	}
	out := make([]industryrules.ServiceFitItem, len(items))
	for i, item := range items {
		copied := item
		if item.SecurityAllowed != nil {
			value := *item.SecurityAllowed
			copied.SecurityAllowed = &value
		}
		copied.AllowedTypes = cloneBoolMap(item.AllowedTypes)
		copied.AllowedGroups = cloneBoolMap(item.AllowedGroups)
		out[i] = copied
	}
	return hull, out
}
