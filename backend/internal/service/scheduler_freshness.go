package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// SchedulerFreshness is the small durable projection used to validate an
// account copied from the scheduler snapshot. Credentials, proxies, model
// mappings, and ranking fields deliberately remain on the snapshot account.
type SchedulerFreshness struct {
	ID                      int64
	Platform                string
	Type                    string
	Status                  string
	Schedulable             bool
	ExpiresAt               *time.Time
	AutoPauseOnExpired      bool
	RateLimitedAt           *time.Time
	RateLimitResetAt        *time.Time
	OverloadUntil           *time.Time
	TempUnschedulableUntil  *time.Time
	TempUnschedulableReason string
	ParentAccountID         *int64
	PrivacyMode             string
	GroupIDs                []int64
}

// SchedulerFreshnessReader is optional so lightweight repositories and older
// test doubles can keep implementing AccountRepository unchanged.
type SchedulerFreshnessReader interface {
	ReadSchedulerFreshness(ctx context.Context, ids []int64) (map[int64]SchedulerFreshness, error)
}

// SchedulerFreshnessMetricsSnapshot exposes process-local counters used during
// canary rollout. Counters are monotonic and intentionally do not contain
// account IDs or request data.
type SchedulerFreshnessMetricsSnapshot struct {
	RequestTotal         int64
	BatchQueryTotal      int64
	BatchAccountTotal    int64
	BatchDurationMsTotal int64
	ProjectionErrorTotal int64
	FallbackBatchTotal   int64
	FallbackAccountTotal int64
	MissingAccountTotal  int64
	FailedAccountTotal   int64
	ParentCacheHitTotal  int64
	ParentCacheMissTotal int64
	ParentCacheFailTotal int64
}

var schedulerFreshnessMetrics struct {
	requestTotal         atomic.Int64
	batchQueryTotal      atomic.Int64
	batchAccountTotal    atomic.Int64
	batchDurationMsTotal atomic.Int64
	projectionErrors     atomic.Int64
	fallbackBatches      atomic.Int64
	fallbackAccounts     atomic.Int64
	missingAccounts      atomic.Int64
	failedAccounts       atomic.Int64
	parentHits           atomic.Int64
	parentMisses         atomic.Int64
	parentFailures       atomic.Int64
}

func SnapshotSchedulerFreshnessMetrics() SchedulerFreshnessMetricsSnapshot {
	return SchedulerFreshnessMetricsSnapshot{
		RequestTotal:         schedulerFreshnessMetrics.requestTotal.Load(),
		BatchQueryTotal:      schedulerFreshnessMetrics.batchQueryTotal.Load(),
		BatchAccountTotal:    schedulerFreshnessMetrics.batchAccountTotal.Load(),
		BatchDurationMsTotal: schedulerFreshnessMetrics.batchDurationMsTotal.Load(),
		ProjectionErrorTotal: schedulerFreshnessMetrics.projectionErrors.Load(),
		FallbackBatchTotal:   schedulerFreshnessMetrics.fallbackBatches.Load(),
		FallbackAccountTotal: schedulerFreshnessMetrics.fallbackAccounts.Load(),
		MissingAccountTotal:  schedulerFreshnessMetrics.missingAccounts.Load(),
		FailedAccountTotal:   schedulerFreshnessMetrics.failedAccounts.Load(),
		ParentCacheHitTotal:  schedulerFreshnessMetrics.parentHits.Load(),
		ParentCacheMissTotal: schedulerFreshnessMetrics.parentMisses.Load(),
		ParentCacheFailTotal: schedulerFreshnessMetrics.parentFailures.Load(),
	}
}

type schedulerFreshnessContextKey struct{}

// schedulerSnapshotOnlyContextKey marks a normal gateway request as being
// served exclusively from the published scheduler snapshot.  The marker is
// deliberately separate from schedulerFreshnessContextKey: the latter is an
// explicit, opt-in durable revalidation scope used by cold-start/recovery
// paths.  Keeping the two concerns separate lets normal requests retain the
// snapshot data without silently adding a PostgreSQL round trip.
type schedulerSnapshotOnlyContextKey struct{}

// schedulerSnapshotServiceContextKey carries the request's scheduler snapshot
// owner to lower-level credential/token helpers.  Keeping this private avoids
// widening repository interfaces while allowing those helpers to honor the
// same snapshot-only contract as account selection.
type schedulerSnapshotServiceContextKey struct{}

// schedulerHydratedCacheContextKey stores a lightweight per-request hydrated
// account map so snapshot-only requests (which do not install a durable
// schedulerFreshnessRequest) still reuse an account fetched during sticky
// validation when hydrateSelectedAccount runs milliseconds later.
type schedulerHydratedCacheContextKey struct{}

type schedulerHydratedCache struct {
	mu       sync.Mutex
	accounts map[int64]Account
}

func withSchedulerHydratedCache(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(schedulerHydratedCacheContextKey{}).(*schedulerHydratedCache); ok {
		return ctx
	}
	return context.WithValue(ctx, schedulerHydratedCacheContextKey{}, &schedulerHydratedCache{
		accounts: make(map[int64]Account, 2),
	})
}

func resetSchedulerHydratedCache(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, schedulerHydratedCacheContextKey{}, &schedulerHydratedCache{
		accounts: make(map[int64]Account, 2),
	})
}

func schedulerHydratedCacheFromContext(ctx context.Context) *schedulerHydratedCache {
	if ctx == nil {
		return nil
	}
	cache, _ := ctx.Value(schedulerHydratedCacheContextKey{}).(*schedulerHydratedCache)
	return cache
}

// schedulerFreshnessFallbackContextKey opts a request into the durable
// freshness projection.  It is intentionally private; production callers
// should use the explicit recovery helpers below rather than enabling this on
// the ordinary scheduling path.
type schedulerFreshnessFallbackContextKey struct{}

func withSchedulerSnapshotOnly(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	// An explicitly-created freshness scope (emergency compatibility mode or a
	// focused recovery path) must flow through downstream helpers unchanged.
	// Otherwise the marker would make the strict snapshot API suppress its
	// intended durable fallback.
	// Preserve an explicitly installed, usable durable scope. A disabled or
	// partially constructed state must not suppress the snapshot marker: doing
	// so would let downstream GetAccount helpers silently take their DB fallback.
	if state := schedulerFreshnessFromContext(ctx); state != nil && state.enabled() {
		return ctx
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		return ctx
	}
	return context.WithValue(ctx, schedulerSnapshotOnlyContextKey{}, true)
}

// WithSchedulerSnapshotOnly marks a request as snapshot-authoritative.  The
// gateway router uses this for middleware that runs before a concrete service
// handler (for example composite model-route resolution), so those adapters
// cannot accidentally issue a synchronous PostgreSQL read.
func WithSchedulerSnapshotOnly(ctx context.Context) context.Context {
	return withSchedulerSnapshotOnly(ctx)
}

// WithSchedulerSnapshotContext transfers the immutable scheduler request
// contract to a detached background context.  Usage/billing workers cannot
// inherit the request context directly (the client may cancel it), but losing
// the snapshot marker there would make token-cache misses and shadow-parent
// resolution silently fall back to PostgreSQL.  Only the marker and snapshot
// owner are copied; request-scoped mutable freshness state is intentionally not
// shared across goroutines.
func WithSchedulerSnapshotContext(parent, base context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if parent == nil {
		return base
	}
	if schedulerSnapshotOnlyFromContext(parent) {
		base = withSchedulerSnapshotOnly(base)
	}
	if snapshot := schedulerSnapshotServiceFromContext(parent); snapshot != nil {
		base = withSchedulerSnapshotService(base, snapshot)
	}
	return base
}

func withSchedulerSnapshotService(ctx context.Context, snapshot *SchedulerSnapshotService) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if snapshot == nil {
		return ctx
	}
	if existing, ok := ctx.Value(schedulerSnapshotServiceContextKey{}).(*SchedulerSnapshotService); ok && existing == snapshot {
		return ctx
	}
	return context.WithValue(ctx, schedulerSnapshotServiceContextKey{}, snapshot)
}

func schedulerSnapshotServiceFromContext(ctx context.Context) *SchedulerSnapshotService {
	if ctx == nil {
		return nil
	}
	snapshot, _ := ctx.Value(schedulerSnapshotServiceContextKey{}).(*SchedulerSnapshotService)
	return snapshot
}

// withSchedulerRequestMode chooses the configured request contract. Fully
// wired production services always carry Config, whose default is the strict
// snapshot-only mode. A nil Config is retained as a legacy compatibility mode
// for lightweight direct callers/tests; it is never used by the production
// dependency graph.
func withSchedulerRequestMode(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if snapshot == nil {
		// No scheduler snapshot means the caller is on the legacy repository
		// path; preserve its existing fallback semantics rather than pretending
		// that an in-memory snapshot exists.
		return ctx
	}
	ctx = withSchedulerSnapshotService(ctx, snapshot)
	ctx = withSchedulerHydratedCache(ctx)
	if group, ok := ctx.Value(ctxkey.Group).(*Group); ok && IsGroupContextValid(group) {
		snapshot.seedCachedGroup(group)
	}
	if snapshot != nil && snapshot.requestFreshnessEnabled() {
		return withSchedulerFreshness(ctx, accountRepo, snapshot)
	}
	return withSchedulerSnapshotOnly(ctx)
}

func schedulerSnapshotOnlyFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(schedulerSnapshotOnlyContextKey{}).(bool)
	return marked
}

// withSchedulerFreshnessFallback creates an explicit durable revalidation
// scope.  It is reserved for recovery/cold-start paths and tests that need to
// exercise the projection; normal requests must stay snapshot-only.
func withSchedulerFreshnessFallback(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, ids ...int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, schedulerFreshnessFallbackContextKey{}, true)
	return withSchedulerFreshness(ctx, accountRepo, snapshot, ids...)
}

func schedulerFreshnessFallbackFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(schedulerFreshnessFallbackContextKey{}).(bool)
	return marked
}

type schedulerFreshnessRequest struct {
	mu          sync.Mutex
	accountRepo AccountRepository
	snapshot    *SchedulerSnapshotService
	ids         map[int64]struct{}
	loaded      map[int64]struct{}
	loading     map[int64]chan struct{}
	missing     map[int64]struct{}
	failed      map[int64]struct{}
	accounts    map[int64]SchedulerFreshness
	hydrated    map[int64]Account
}

func withSchedulerFreshness(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, ids ...int64) context.Context {
	ctx = withSchedulerSnapshotService(ctx, snapshot)
	// A request carrying the snapshot-only marker must not lazily create a
	// durable projection.  An already-created state is preserved so explicit
	// recovery scopes can safely flow through normal selection helpers.
	if schedulerSnapshotOnlyFromContext(ctx) && !schedulerFreshnessFallbackFromContext(ctx) && schedulerFreshnessFromContext(ctx) == nil {
		return ctx
	}
	if existing := schedulerFreshnessFromContext(ctx); existing != nil && existing.enabled() {
		existing.addIDs(ids...)
		return ctx
	}
	return newSchedulerFreshnessContext(ctx, accountRepo, snapshot, ids...)
}

// refreshSchedulerFreshness starts a new projection scope while preserving
// the other request context values.  Long-lived WebSocket connections use it
// at the beginning of each turn so a failover within that turn is coalesced,
// without carrying durable account state across the whole connection.
func refreshSchedulerFreshness(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, ids ...int64) context.Context {
	if schedulerSnapshotOnlyFromContext(ctx) && !schedulerFreshnessFallbackFromContext(ctx) {
		// A normal long-lived connection remains snapshot-authoritative on each
		// turn.  Recreating a durable projection here would reintroduce one DB
		// JOIN per turn and defeat the request-path contract.
		return ctx
	}
	return newSchedulerFreshnessContext(ctx, accountRepo, snapshot, ids...)
}

func newSchedulerFreshnessContext(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, ids ...int64) context.Context {
	state := &schedulerFreshnessRequest{
		accountRepo: accountRepo,
		snapshot:    snapshot,
		ids:         make(map[int64]struct{}, len(ids)),
		loaded:      make(map[int64]struct{}, len(ids)),
		loading:     make(map[int64]chan struct{}),
		missing:     make(map[int64]struct{}),
		failed:      make(map[int64]struct{}),
		accounts:    make(map[int64]SchedulerFreshness),
		hydrated:    make(map[int64]Account),
	}
	schedulerFreshnessMetrics.requestTotal.Add(1)
	state.addIDs(ids...)
	return context.WithValue(ctx, schedulerFreshnessContextKey{}, state)
}

func schedulerFreshnessFromContext(ctx context.Context) *schedulerFreshnessRequest {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(schedulerFreshnessContextKey{}).(*schedulerFreshnessRequest)
	return state
}

func (r *schedulerFreshnessRequest) enabled() bool {
	return r != nil && r.snapshot != nil && r.accountRepo != nil
}

// schedulerHydratedAccount returns a private copy of an account that was
// already loaded from the scheduler snapshot during this request. Selection
// commonly validates a sticky account before the final result is built; the
// final hydration step must not read the same snapshot entry again.
func schedulerHydratedAccount(ctx context.Context, accountID int64) (*Account, bool) {
	return lookupSchedulerHydratedAccount(ctx, accountID, false)
}

func schedulerHydratedAccountReadOnly(ctx context.Context, accountID int64) (*Account, bool) {
	return lookupSchedulerHydratedAccount(ctx, accountID, true)
}

func lookupSchedulerHydratedAccount(ctx context.Context, accountID int64, readOnly bool) (*Account, bool) {
	if accountID <= 0 {
		return nil, false
	}
	materialize := func(account *Account) *Account {
		if readOnly {
			cp := *account
			return &cp
		}
		clone := cloneSnapshotAccount(account)
		return &clone
	}
	if state := schedulerFreshnessFromContext(ctx); state != nil && state.enabled() {
		state.mu.Lock()
		account, ok := state.hydrated[accountID]
		state.mu.Unlock()
		if ok {
			return materialize(&account), true
		}
	}
	if cache := schedulerHydratedCacheFromContext(ctx); cache != nil {
		cache.mu.Lock()
		account, ok := cache.accounts[accountID]
		cache.mu.Unlock()
		if ok {
			return materialize(&account), true
		}
	}
	return nil, false
}

func rememberSchedulerHydratedAccount(ctx context.Context, account *Account) {
	storeSchedulerHydratedAccount(ctx, account, false)
}

// rememberSchedulerHydratedAccountReadOnly caches an immutable read-only
// snapshot view within the request without deep-cloning its JSON maps; final
// selection hydration still returns an isolated clone via schedulerHydratedAccount.
func rememberSchedulerHydratedAccountReadOnly(ctx context.Context, account *Account) {
	storeSchedulerHydratedAccount(ctx, account, true)
}

func storeSchedulerHydratedAccount(ctx context.Context, account *Account, readOnly bool) {
	if account == nil || account.ID <= 0 {
		return
	}
	materialize := func() Account {
		if readOnly {
			return *account
		}
		return cloneSnapshotAccount(account)
	}
	if state := schedulerFreshnessFromContext(ctx); state != nil && state.enabled() {
		stored := materialize()
		state.mu.Lock()
		state.hydrated[account.ID] = stored
		state.mu.Unlock()
		return
	}
	if cache := schedulerHydratedCacheFromContext(ctx); cache != nil {
		stored := materialize()
		cache.mu.Lock()
		if cache.accounts == nil {
			cache.accounts = make(map[int64]Account, 2)
		}
		cache.accounts[account.ID] = stored
		cache.mu.Unlock()
	}
}

// withSchedulerFreshnessAccounts extends an existing request projection (or
// creates one) with a candidate pool and its known shadow parents. Calling
// prime before the candidate loop keeps snapshot validation to one batch.
func withSchedulerFreshnessAccounts(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, accounts []Account) context.Context {
	state := schedulerFreshnessFromContext(ctx)
	if state == nil {
		if schedulerSnapshotOnlyFromContext(ctx) && !schedulerFreshnessFallbackFromContext(ctx) {
			return ctx
		}
		ctx = withSchedulerFreshness(ctx, accountRepo, snapshot)
		state = schedulerFreshnessFromContext(ctx)
	}
	if state == nil || !state.enabled() {
		return ctx
	}
	for i := range accounts {
		state.addAccount(&accounts[i])
	}
	state.prime(ctx)
	return ctx
}

// applySchedulerFreshnessForRequest runs the compatibility projection only
// when a caller explicitly installed a freshness state (for example via the
// emergency request_freshness_enabled switch). Snapshot-only requests carry no
// state, so this is a branch-only no-op and cannot reach PostgreSQL.
func applySchedulerFreshnessForRequest(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, accounts []Account) []Account {
	state := schedulerFreshnessFromContext(ctx)
	if state == nil || !state.enabled() {
		return accounts
	}
	withSchedulerFreshnessAccounts(ctx, accountRepo, snapshot, accounts)
	return applySchedulerFreshnessAccounts(ctx, accounts)
}

// applySchedulerFreshnessAccounts overlays a preloaded request projection and
// excludes records that disappeared or could not be verified. It is called
// before downstream cache prefetches so they never revive an invalid snapshot
// candidate through a later per-account lookup.
func applySchedulerFreshnessAccounts(ctx context.Context, accounts []Account) []Account {
	state := schedulerFreshnessFromContext(ctx)
	if state == nil || !state.enabled() || len(accounts) == 0 {
		return accounts
	}
	filtered := make([]Account, 0, len(accounts))
	for i := range accounts {
		fresh, ok := state.apply(ctx, &accounts[i])
		if !ok {
			continue
		}
		filtered = append(filtered, *fresh)
	}
	return filtered
}

func withSchedulerFreshnessAccountPtrs(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, accounts []*Account) context.Context {
	state := schedulerFreshnessFromContext(ctx)
	if state == nil {
		if schedulerSnapshotOnlyFromContext(ctx) && !schedulerFreshnessFallbackFromContext(ctx) {
			return ctx
		}
		ctx = withSchedulerFreshness(ctx, accountRepo, snapshot)
		state = schedulerFreshnessFromContext(ctx)
	}
	if state == nil || !state.enabled() {
		return ctx
	}
	for _, account := range accounts {
		state.addAccount(account)
	}
	state.prime(ctx)
	return ctx
}

// applySchedulerFreshnessForRequestPtrs is the zero-value-copy pointer-slice
// equivalent of applySchedulerFreshnessForRequest. Cached *Account targets are
// never mutated; state.apply returns a request-scoped copy when needed.
func applySchedulerFreshnessForRequestPtrs(ctx context.Context, accountRepo AccountRepository, snapshot *SchedulerSnapshotService, accounts []*Account) []*Account {
	state := schedulerFreshnessFromContext(ctx)
	if state == nil || !state.enabled() || len(accounts) == 0 {
		return accounts
	}
	withSchedulerFreshnessAccountPtrs(ctx, accountRepo, snapshot, accounts)
	filtered := make([]*Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		fresh, ok := state.apply(ctx, account)
		if !ok {
			continue
		}
		filtered = append(filtered, fresh)
	}
	return filtered
}

func (r *schedulerFreshnessRequest) addIDs(ids ...int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if id > 0 {
			r.ids[id] = struct{}{}
		}
	}
}

func (r *schedulerFreshnessRequest) addAccount(account *Account) {
	if account == nil {
		return
	}
	r.addIDs(account.ID)
	if account.ParentAccountID != nil {
		r.addIDs(*account.ParentAccountID)
	}
}

func (r *schedulerFreshnessRequest) prime(ctx context.Context) {
	if !r.enabled() {
		return
	}
	for {
		r.mu.Lock()
		ids := make([]int64, 0, len(r.ids))
		waiters := make([]chan struct{}, 0)
		for id := range r.ids {
			if _, ok := r.loaded[id]; ok {
				continue
			}
			if done, ok := r.loading[id]; ok {
				waiters = append(waiters, done)
				continue
			}
			done := make(chan struct{})
			r.loading[id] = done
			ids = append(ids, id)
		}
		r.mu.Unlock()

		if len(ids) > 0 {
			r.loadBatch(ctx, ids)
		}
		for _, done := range waiters {
			select {
			case <-done:
			case <-ctx.Done():
				return
			}
		}
		return
	}
}

func (r *schedulerFreshnessRequest) loadBatch(ctx context.Context, ids []int64) {
	started := time.Now()
	schedulerFreshnessMetrics.batchQueryTotal.Add(1)
	schedulerFreshnessMetrics.batchAccountTotal.Add(int64(len(ids)))
	var (
		fresh map[int64]SchedulerFreshness
		err   error
	)
	reader, supportsProjection := r.accountRepo.(SchedulerFreshnessReader)
	if supportsProjection {
		fresh, err = reader.ReadSchedulerFreshness(ctx, ids)
	}
	if !supportsProjection || fresh == nil || err != nil {
		if supportsProjection && err != nil {
			schedulerFreshnessMetrics.projectionErrors.Add(1)
		}
		schedulerFreshnessMetrics.fallbackBatches.Add(1)
		schedulerFreshnessMetrics.fallbackAccounts.Add(int64(len(ids)))
		// Compatibility fallback: one request-level GetByIDs attempt. Do not
		// fan this failure back out into one GetByID per candidate.
		accounts, fallbackErr := schedulerFreshnessGetByIDs(ctx, r.accountRepo, ids)
		if fallbackErr == nil {
			fresh = make(map[int64]SchedulerFreshness, len(accounts))
			for _, account := range accounts {
				if account != nil {
					fresh[account.ID] = schedulerFreshnessFromAccount(account)
				}
			}
			err = nil
		} else {
			err = fallbackErr
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if err != nil {
			r.failed[id] = struct{}{}
			schedulerFreshnessMetrics.failedAccounts.Add(1)
		} else if value, ok := fresh[id]; ok {
			r.accounts[id] = value
		} else {
			r.missing[id] = struct{}{}
			schedulerFreshnessMetrics.missingAccounts.Add(1)
		}
		r.loaded[id] = struct{}{}
		done := r.loading[id]
		delete(r.loading, id)
		if done != nil {
			close(done)
		}
	}
	schedulerFreshnessMetrics.batchDurationMsTotal.Add(time.Since(started).Milliseconds())
}

func schedulerFreshnessGetByIDs(ctx context.Context, repo AccountRepository, ids []int64) (accounts []*Account, err error) {
	if repo == nil {
		return nil, fmt.Errorf("account repository unavailable")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			accounts = nil
			err = fmt.Errorf("account repository GetByIDs unavailable: %v", recovered)
		}
	}()
	return repo.GetByIDs(ctx, ids)
}

func schedulerFreshnessFromAccount(account *Account) SchedulerFreshness {
	return SchedulerFreshness{
		ID:                      account.ID,
		Platform:                account.Platform,
		Type:                    account.Type,
		Status:                  account.Status,
		Schedulable:             account.Schedulable,
		ExpiresAt:               account.ExpiresAt,
		AutoPauseOnExpired:      account.AutoPauseOnExpired,
		RateLimitedAt:           account.RateLimitedAt,
		RateLimitResetAt:        account.RateLimitResetAt,
		OverloadUntil:           account.OverloadUntil,
		TempUnschedulableUntil:  account.TempUnschedulableUntil,
		TempUnschedulableReason: account.TempUnschedulableReason,
		ParentAccountID:         account.ParentAccountID,
		PrivacyMode:             account.getExtraString("privacy_mode"),
		GroupIDs:                append([]int64(nil), account.GroupIDs...),
	}
}

func (r *schedulerFreshnessRequest) apply(ctx context.Context, account *Account) (*Account, bool) {
	if account == nil {
		return nil, false
	}
	if !r.enabled() {
		return account, true
	}
	r.addAccount(account)
	r.prime(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, failed := r.failed[account.ID]; failed {
		return nil, false
	}
	fresh, ok := r.accounts[account.ID]
	if !ok {
		return nil, false
	}
	clone := *account
	clone.Platform = fresh.Platform
	clone.Type = fresh.Type
	clone.Status = fresh.Status
	clone.Schedulable = fresh.Schedulable
	clone.ExpiresAt = fresh.ExpiresAt
	clone.AutoPauseOnExpired = fresh.AutoPauseOnExpired
	clone.RateLimitedAt = fresh.RateLimitedAt
	clone.RateLimitResetAt = fresh.RateLimitResetAt
	clone.OverloadUntil = fresh.OverloadUntil
	clone.TempUnschedulableUntil = fresh.TempUnschedulableUntil
	clone.TempUnschedulableReason = fresh.TempUnschedulableReason
	clone.ParentAccountID = fresh.ParentAccountID
	clone.GroupIDs = append([]int64(nil), fresh.GroupIDs...)
	// Group membership is refreshed from durable state, but per-group ranking
	// (account_groups.priority) remains a snapshot ranking field. Preserve the
	// snapshot priority for surviving memberships instead of zeroing it, so
	// request-freshness validation does not drop per-group scheduling order.
	existingGroups := make(map[int64]AccountGroup, len(account.AccountGroups))
	for _, ag := range account.AccountGroups {
		if ag.GroupID > 0 {
			existingGroups[ag.GroupID] = ag
		}
	}
	clone.AccountGroups = make([]AccountGroup, 0, len(clone.GroupIDs))
	for _, groupID := range clone.GroupIDs {
		if ag, ok := existingGroups[groupID]; ok {
			ag.AccountID = clone.ID
			clone.AccountGroups = append(clone.AccountGroups, ag)
			continue
		}
		clone.AccountGroups = append(clone.AccountGroups, AccountGroup{AccountID: clone.ID, GroupID: groupID})
	}
	if clone.Extra != nil {
		clone.Extra = copyAccountJSONMap(clone.Extra)
	}
	if clone.Extra == nil {
		clone.Extra = make(map[string]any)
	}
	delete(clone.Extra, "privacy_mode")
	if fresh.PrivacyMode != "" {
		clone.Extra["privacy_mode"] = fresh.PrivacyMode
	}
	return &clone, true
}

func copyAccountJSONMap(values map[string]any) map[string]any {
	copyValues := make(map[string]any, len(values))
	for key, value := range values {
		copyValues[key] = value
	}
	return copyValues
}

func schedulerFreshnessLookup(ctx context.Context, accountID int64) *Account {
	account, _ := schedulerFreshnessLookupResult(ctx, accountID)
	return account
}

// schedulerFreshnessLookupResult distinguishes an unavailable projection from
// a request projection that positively knows an account is missing or failed.
// Callers must not fall back to GetByID after the latter.
func schedulerFreshnessLookupResult(ctx context.Context, accountID int64) (*Account, bool) {
	state := schedulerFreshnessFromContext(ctx)
	if state == nil || !state.enabled() || accountID <= 0 {
		return nil, false
	}
	state.addIDs(accountID)
	state.prime(ctx)
	state.mu.Lock()
	fresh, ok := state.accounts[accountID]
	_, failed := state.failed[accountID]
	state.mu.Unlock()
	if failed || !ok {
		schedulerFreshnessMetrics.parentMisses.Add(1)
		if failed {
			schedulerFreshnessMetrics.parentFailures.Add(1)
		}
		return nil, true
	}
	schedulerFreshnessMetrics.parentHits.Add(1)
	// Parent-health checks only consume the durable projection. Returning it
	// directly avoids rehydrating the same shared parent for every shadow.
	return schedulerFreshnessAccount(fresh), true
}

func schedulerFreshnessAccount(fresh SchedulerFreshness) *Account {
	account := &Account{
		ID:                      fresh.ID,
		Platform:                fresh.Platform,
		Type:                    fresh.Type,
		Status:                  fresh.Status,
		Schedulable:             fresh.Schedulable,
		ExpiresAt:               fresh.ExpiresAt,
		AutoPauseOnExpired:      fresh.AutoPauseOnExpired,
		RateLimitedAt:           fresh.RateLimitedAt,
		RateLimitResetAt:        fresh.RateLimitResetAt,
		OverloadUntil:           fresh.OverloadUntil,
		TempUnschedulableUntil:  fresh.TempUnschedulableUntil,
		TempUnschedulableReason: fresh.TempUnschedulableReason,
		ParentAccountID:         fresh.ParentAccountID,
	}
	account.GroupIDs = append([]int64(nil), fresh.GroupIDs...)
	account.AccountGroups = make([]AccountGroup, 0, len(account.GroupIDs))
	for _, groupID := range account.GroupIDs {
		account.AccountGroups = append(account.AccountGroups, AccountGroup{AccountID: account.ID, GroupID: groupID})
	}
	if fresh.PrivacyMode != "" {
		account.Extra = map[string]any{"privacy_mode": fresh.PrivacyMode}
	}
	return account
}
