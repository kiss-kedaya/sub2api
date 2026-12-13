package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// availableBalanceDeductor is an optional UserRepository capability that
// atomically deducts up to the requested positive amount, clamping at zero and
// returning the amount actually deducted.
type availableBalanceDeductor interface {
	DeductAvailableBalance(ctx context.Context, id int64, amount float64) (float64, error)
}

// LedgerBalanceMode controls how LedgerService mutates users.balance in the
// authoritative database repository. Refund and rollback flows intentionally
// use AdjustBalance or DeductAvailableBalance — never UpdateBalance — so
// positive adjustments never inflate total_recharged.
type LedgerBalanceMode int

const (
	// LedgerBalanceModeStrict mutates balance atomically via UserRepository.AdjustBalance.
	// Negative deltas fail with ErrBalanceNegative when balance is insufficient;
	// positive deltas credit balance without incrementing total_recharged.
	LedgerBalanceModeStrict LedgerBalanceMode = iota
	// LedgerBalanceModeAvailableDebit deducts up to the requested positive amount
	// clamped at zero via availableBalanceDeductor.DeductAvailableBalance.
	LedgerBalanceModeAvailableDebit
)

// LedgerBalanceMutation describes one authoritative user balance change.
type LedgerBalanceMutation struct {
	UserID     int64
	Delta      float64 // signed: negative for debit, positive for credit/release/rollback
	Mode       LedgerBalanceMode
	EventScope string // used to generate an event ID when EventID is empty
	EventID    string // optional explicit event ID for live-wallet sync correlation
}

// LedgerBalanceResult records the actual persisted delta and post-commit sync metadata.
type LedgerBalanceResult struct {
	UserID       int64
	AppliedDelta float64
	EventID      string
	BalanceOld   float64
	BalanceNew   float64
	// DeferredSync is true when the mutation executed inside an open Ent
	// transaction (dbent.TxFromContext(ctx) != nil). Callers must invoke
	// SyncCommittedBalance or pass PostCommitSyncStep to RunPostCommitSettlement
	// after tx.Commit() succeeds.
	DeferredSync bool
}

// PostCommitSyncStep returns a LedgerPostCommitStep that synchronizes the live
// balance cache and evicts the user's API key auth cache after commit.
// When AppliedDelta is zero, the returned step has a nil Run function and is a no-op.
func (r LedgerBalanceResult) PostCommitSyncStep(l *LedgerService, name string) LedgerPostCommitStep {
	if r.UserID <= 0 || r.AppliedDelta == 0 || math.IsNaN(r.AppliedDelta) || math.IsInf(r.AppliedDelta, 0) {
		return LedgerPostCommitStep{}
	}
	stepName := strings.TrimSpace(name)
	if stepName == "" {
		stepName = "ledger-balance-sync"
	}
	return LedgerPostCommitStep{
		Name:    stepName,
		Timeout: liveBalanceAdjustmentTimeout,
		Run: func(ctx context.Context) error {
			l.SyncCommittedBalance(ctx, r.UserID, r.EventID, r.AppliedDelta)
			return nil
		},
	}
}

// LedgerPostCommitStep defines one isolated side effect executed after the
// authoritative database transaction commits (e.g. live wallet cache sync,
// auth cache eviction, affiliate rebate reversal, subsite commission clawback).
type LedgerPostCommitStep struct {
	// Name identifies this step in logs, reports, and failure hooks.
	Name string
	// Timeout bounds the detached money context for this step.
	// Defaults to paymentMoneyContextTimeout when <= 0.
	Timeout time.Duration
	// MaxAttempts bounds retries for transient errors (values <= 1 run once).
	MaxAttempts int
	// RetryDelay is the linear backoff base between retries (attempt * RetryDelay).
	// Defaults to 25ms when MaxAttempts > 1 and RetryDelay <= 0.
	RetryDelay time.Duration
	// Retryable optionally restricts retries to matching errors.
	// When nil, any non-nil error is retried up to MaxAttempts.
	Retryable func(error) bool
	// Run executes the side effect under a detached, bounded money context.
	Run func(ctx context.Context) error
	// OnFailure runs once with the detached money context after all attempts fail,
	// allowing callers to write durable audit logs or enqueue recovery records.
	OnFailure func(ctx context.Context, err error)
}

// LedgerPostCommitFailureHook receives any post-commit settlement step that
// failed after exhausting its retry budget.
type LedgerPostCommitFailureHook func(ctx context.Context, step LedgerPostCommitStep, err error)

// LedgerPostCommitStepResult records the outcome of one post-commit step.
type LedgerPostCommitStepResult struct {
	Name     string
	Attempts int
	Err      error
}

// LedgerPostCommitReport summarizes the outcomes of RunPostCommitSettlement.
type LedgerPostCommitReport struct {
	Steps []LedgerPostCommitStepResult
}

// HasErrors reports whether any post-commit step failed.
func (r LedgerPostCommitReport) HasErrors() bool {
	for _, step := range r.Steps {
		if step.Err != nil {
			return true
		}
	}
	return false
}

// Err returns the combined errors of all failed post-commit steps, or nil if all succeeded.
func (r LedgerPostCommitReport) Err() error {
	var errs []error
	for _, step := range r.Steps {
		if step.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", step.Name, step.Err))
		}
	}
	return errors.Join(errs...)
}

// LedgerServiceOptions configures a LedgerService. Resolver functions allow
// parent services constructed as struct literals in tests to lazily resolve
// collaborators without duplicating inline balance/cache plumbing.
type LedgerServiceOptions struct {
	UserRepo              UserRepository
	UserRepoResolver      func() UserRepository
	BillingCache          *BillingCacheService
	BillingCacheResolver  func() *BillingCacheService
	AuthCacheInvalidator  APIKeyAuthCacheInvalidator
	AuthCacheResolver     func() APIKeyAuthCacheInvalidator
	OnPostCommitStepError LedgerPostCommitFailureHook
}

// LedgerService is the single authoritative coordinator for user balance
// mutations, committed live-wallet cache synchronization, API key auth-cache
// invalidation, and detached post-commit settlement step orchestration.
type LedgerService struct {
	userRepo             UserRepository
	userRepoResolver     func() UserRepository
	billingCache         *BillingCacheService
	billingCacheResolver func() *BillingCacheService
	authCacheInvalidator APIKeyAuthCacheInvalidator
	authCacheResolver    func() APIKeyAuthCacheInvalidator
	onStepFailure        LedgerPostCommitFailureHook
	syncLiveBalanceFn    func(cache *BillingCacheService, userID int64, eventID string, delta float64)
}

// NewLedgerService creates a LedgerService with directly injected collaborators.
func NewLedgerService(
	userRepo UserRepository,
	billingCache *BillingCacheService,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
) *LedgerService {
	return NewLedgerServiceWithOptions(LedgerServiceOptions{
		UserRepo:             userRepo,
		BillingCache:         billingCache,
		AuthCacheInvalidator: authCacheInvalidator,
	})
}

// NewLedgerServiceWithOptions creates a LedgerService from explicit options.
func NewLedgerServiceWithOptions(opts LedgerServiceOptions) *LedgerService {
	return &LedgerService{
		userRepo:             opts.UserRepo,
		userRepoResolver:     opts.UserRepoResolver,
		billingCache:         opts.BillingCache,
		billingCacheResolver: opts.BillingCacheResolver,
		authCacheInvalidator: opts.AuthCacheInvalidator,
		authCacheResolver:    opts.AuthCacheResolver,
		onStepFailure:        opts.OnPostCommitStepError,
		syncLiveBalanceFn:    syncCommittedLiveBalanceAdjustment,
	}
}

func (l *LedgerService) resolveUserRepo() UserRepository {
	if l == nil {
		return nil
	}
	if l.userRepo != nil {
		return l.userRepo
	}
	if l.userRepoResolver != nil {
		return l.userRepoResolver()
	}
	return nil
}

func (l *LedgerService) resolveBillingCache() *BillingCacheService {
	if l == nil {
		return nil
	}
	if l.billingCache != nil {
		return l.billingCache
	}
	if l.billingCacheResolver != nil {
		return l.billingCacheResolver()
	}
	return nil
}

func (l *LedgerService) resolveAuthCacheInvalidator() APIKeyAuthCacheInvalidator {
	if l == nil {
		return nil
	}
	if l.authCacheInvalidator != nil {
		return l.authCacheInvalidator
	}
	if l.authCacheResolver != nil {
		return l.authCacheResolver()
	}
	return nil
}

// ApplyBalanceMutation applies one authoritative user balance mutation.
//
// When ctx is not bound to an active Ent transaction, live wallet sync and
// API key auth cache invalidation execute immediately after the repository
// write succeeds. When ctx carries an active Ent transaction, sync is deferred
// (DeferredSync=true) so Redis/auth caches are never mutated before tx.Commit().
func (l *LedgerService) ApplyBalanceMutation(ctx context.Context, req LedgerBalanceMutation) (LedgerBalanceResult, error) {
	if l == nil {
		return LedgerBalanceResult{}, errors.New("ledger service is unavailable")
	}
	if req.UserID <= 0 {
		return LedgerBalanceResult{}, errors.New("ledger balance mutation user id must be positive")
	}
	if math.IsNaN(req.Delta) || math.IsInf(req.Delta, 0) {
		return LedgerBalanceResult{}, errors.New("ledger balance mutation delta is invalid")
	}
	if req.Delta == 0 {
		return LedgerBalanceResult{UserID: req.UserID}, nil
	}
	userRepo := l.resolveUserRepo()
	if userRepo == nil {
		return LedgerBalanceResult{}, errors.New("ledger user repository is unavailable")
	}

	eventID := strings.TrimSpace(req.EventID)
	if eventID == "" {
		scope := strings.TrimSpace(req.EventScope)
		if scope == "" {
			scope = "ledger-balance"
		}
		eventID = newLiveBalanceAdjustmentEventID(scope)
	}

	inTx := dbent.TxFromContext(ctx) != nil
	result := LedgerBalanceResult{
		UserID:       req.UserID,
		EventID:      eventID,
		DeferredSync: inTx,
	}

	switch req.Mode {
	case LedgerBalanceModeAvailableDebit:
		if req.Delta >= 0 {
			return LedgerBalanceResult{}, errors.New("available balance debit requires a negative delta")
		}
		deductor, ok := userRepo.(availableBalanceDeductor)
		if !ok {
			return LedgerBalanceResult{}, errors.New("user repository does not support available balance deduction")
		}
		deducted, err := deductor.DeductAvailableBalance(ctx, req.UserID, -req.Delta)
		if err != nil {
			return LedgerBalanceResult{}, err
		}
		if deducted > 0 && !math.IsNaN(deducted) && !math.IsInf(deducted, 0) {
			result.AppliedDelta = -deducted
		}
	case LedgerBalanceModeStrict:
		change, err := userRepo.AdjustBalance(ctx, req.UserID, req.Delta)
		if err != nil {
			return LedgerBalanceResult{}, err
		}
		result.BalanceOld = change.Old
		result.BalanceNew = change.New
		if req.Delta < 0 {
			deducted := change.Old - change.New
			if deducted > 0 && !math.IsNaN(deducted) && !math.IsInf(deducted, 0) {
				result.AppliedDelta = -deducted
			}
		} else {
			credited := change.New - change.Old
			if credited <= 0 || math.IsNaN(credited) || math.IsInf(credited, 0) {
				credited = req.Delta
			}
			result.AppliedDelta = credited
		}
	default:
		return LedgerBalanceResult{}, fmt.Errorf("unsupported ledger balance mode: %d", req.Mode)
	}

	if !inTx && result.AppliedDelta != 0 {
		l.SyncCommittedBalance(ctx, result.UserID, result.EventID, result.AppliedDelta)
	}
	return result, nil
}

// DebitBalanceStrict atomically deducts amount via AdjustBalance, returning
// ErrBalanceNegative when the user's balance is insufficient.
func (l *LedgerService) DebitBalanceStrict(ctx context.Context, userID int64, amount float64, eventScope string) (LedgerBalanceResult, error) {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return LedgerBalanceResult{}, errors.New("ledger strict debit amount must be positive")
	}
	return l.ApplyBalanceMutation(ctx, LedgerBalanceMutation{
		UserID:     userID,
		Delta:      -amount,
		Mode:       LedgerBalanceModeStrict,
		EventScope: eventScope,
	})
}

// DebitAvailableBalance atomically deducts up to amount clamped at zero via
// DeductAvailableBalance.
func (l *LedgerService) DebitAvailableBalance(ctx context.Context, userID int64, amount float64, eventScope string) (LedgerBalanceResult, error) {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return LedgerBalanceResult{}, errors.New("ledger available debit amount must be positive")
	}
	return l.ApplyBalanceMutation(ctx, LedgerBalanceMutation{
		UserID:     userID,
		Delta:      -amount,
		Mode:       LedgerBalanceModeAvailableDebit,
		EventScope: eventScope,
	})
}

// CreditBalanceAdjustment atomically credits amount via AdjustBalance (never
// UpdateBalance, so total_recharged is never inflated by rollbacks or releases).
func (l *LedgerService) CreditBalanceAdjustment(ctx context.Context, userID int64, amount float64, eventScope string) (LedgerBalanceResult, error) {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return LedgerBalanceResult{}, errors.New("ledger credit adjustment amount must be positive")
	}
	return l.ApplyBalanceMutation(ctx, LedgerBalanceMutation{
		UserID:     userID,
		Delta:      amount,
		Mode:       LedgerBalanceModeStrict,
		EventScope: eventScope,
	})
}

// SyncCommittedBalance synchronizes the committed balance delta to the live
// balance cache and evicts the user's API key auth cache under a detached
// bounded context.
func (l *LedgerService) SyncCommittedBalance(ctx context.Context, userID int64, eventID string, delta float64) {
	if l == nil || userID <= 0 || delta == 0 || math.IsNaN(delta) || math.IsInf(delta, 0) {
		return
	}
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		eventID = newLiveBalanceAdjustmentEventID("ledger-balance-sync")
	}
	syncFn := l.syncLiveBalanceFn
	if syncFn == nil {
		syncFn = syncCommittedLiveBalanceAdjustment
	}
	syncFn(l.resolveBillingCache(), userID, eventID, delta)
	l.InvalidateUserAuthCache(ctx, userID)
}

// InvalidateUserAuthCache evicts cached API key auth entries for userID using
// a detached bounded context so caller disconnects never leave stale balances.
func (l *LedgerService) InvalidateUserAuthCache(ctx context.Context, userID int64) {
	if l == nil || userID <= 0 {
		return
	}
	invalidator := l.resolveAuthCacheInvalidator()
	if invalidator == nil {
		return
	}
	cacheCtx, cancel := detachPaymentMoneyContext(ctx, liveBalanceAdjustmentTimeout)
	defer cancel()
	invalidator.InvalidateAuthCacheByUserID(cacheCtx, userID)
}

// RunPostCommitSettlement executes post-commit settlement steps in order.
//
// Each step runs under a detached, bounded money context so inbound request
// cancellations never abort already-committed settlement work, and a failure
// in one step never prevents subsequent steps from running. Failed steps
// invoke their per-step durable OnFailure hook as well as the service-level
// OnPostCommitStepError hook after exhausting bounded retries.
func (l *LedgerService) RunPostCommitSettlement(ctx context.Context, steps ...LedgerPostCommitStep) LedgerPostCommitReport {
	report := LedgerPostCommitReport{
		Steps: make([]LedgerPostCommitStepResult, 0, len(steps)),
	}
	for _, step := range steps {
		if step.Run == nil {
			continue
		}
		stepName := strings.TrimSpace(step.Name)
		if stepName == "" {
			stepName = "unnamed-post-commit-step"
		}
		timeout := step.Timeout
		if timeout <= 0 {
			timeout = paymentMoneyContextTimeout
		}
		maxAttempts := step.MaxAttempts
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		retryDelay := step.RetryDelay
		if retryDelay <= 0 {
			retryDelay = 25 * time.Millisecond
		}

		stepCtx, cancel := detachPaymentMoneyContext(ctx, timeout)
		var (
			stepErr  error
			attempts int
		)
	attemptLoop:
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			attempts = attempt
			stepErr = step.Run(stepCtx)
			if stepErr == nil {
				break
			}
			if attempt >= maxAttempts {
				break
			}
			if step.Retryable != nil && !step.Retryable(stepErr) {
				break
			}
			delay := time.Duration(attempt) * retryDelay
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-stepCtx.Done():
				timer.Stop()
				break attemptLoop
			}
		}

		if stepErr != nil {
			slog.Warn("ledger post-commit settlement step failed",
				"step", stepName,
				"attempts", attempts,
				"error", stepErr,
			)
			if step.OnFailure != nil || (l != nil && l.onStepFailure != nil) {
				hookCtx := stepCtx
				hookCancel := func() {}
				needFreshHookCtx := hookCtx.Err() != nil
				if !needFreshHookCtx {
					if deadline, ok := hookCtx.Deadline(); ok && time.Until(deadline) < liveBalanceAdjustmentTimeout {
						needFreshHookCtx = true
					}
				}
				if needFreshHookCtx {
					// Step exhausted (or nearly exhausted) its deadline; mint a fresh
					// bounded detached context so durable audit/outbox hooks still succeed.
					hookCtx, hookCancel = context.WithTimeout(context.WithoutCancel(stepCtx), liveBalanceAdjustmentTimeout)
				}
				if step.OnFailure != nil {
					step.OnFailure(hookCtx, stepErr)
				}
				if l != nil && l.onStepFailure != nil {
					l.onStepFailure(hookCtx, step, stepErr)
				}
				hookCancel()
			}
		}
		cancel()

		report.Steps = append(report.Steps, LedgerPostCommitStepResult{
			Name:     stepName,
			Attempts: attempts,
			Err:      stepErr,
		})
	}
	return report
}
