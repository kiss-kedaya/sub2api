//go:build unit

package service

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type stubNetTimeoutError struct{}

func (stubNetTimeoutError) Error() string   { return "i/o timeout" }
func (stubNetTimeoutError) Timeout() bool   { return true }
func (stubNetTimeoutError) Temporary() bool { return true }

var _ net.Error = stubNetTimeoutError{}

func TestIsTransientUsageBillingError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"pg deadlock 40P01", &pq.Error{Code: "40P01", Message: "deadlock detected"}, true},
		{"pg serialization 40001", &pq.Error{Code: "40001", Message: "could not serialize access"}, true},
		{"pg lock timeout 55P03", &pq.Error{Code: "55P03", Message: "canceling statement due to lock timeout"}, true},
		{"pg connection exception 08006", &pq.Error{Code: "08006", Message: "connection failure"}, true},
		{"pg too many connections 53300", &pq.Error{Code: "53300", Message: "too many connections"}, true},
		{"pg admin shutdown 57P01", &pq.Error{Code: "57P01", Message: "terminating connection"}, true},
		{"wrapped pg deadlock", fmt.Errorf("apply failed: %w", &pq.Error{Code: "40P01"}), true},
		{"pg unique violation 23505 is permanent", &pq.Error{Code: "23505", Message: "duplicate key"}, false},
		{"pg data exception 22001 is permanent", &pq.Error{Code: "22001", Message: "value too long"}, false},
		{"pg undefined table 42P01 is permanent", &pq.Error{Code: "42P01", Message: "relation missing"}, false},
		{"driver bad conn", driver.ErrBadConn, true},
		{"sql conn done", sql.ErrConnDone, true},
		{"io EOF", io.EOF, true},
		{"io unexpected EOF", io.ErrUnexpectedEOF, true},
		{"syscall ECONNRESET", syscall.ECONNRESET, true},
		{"net error", stubNetTimeoutError{}, true},
		{"wrapped deadlock string", errors.New("pq: deadlock detected"), true},
		{"context canceled", context.Canceled, false},
		{"context deadline exceeded", context.DeadlineExceeded, false},
		{"fingerprint conflict", ErrUsageBillingRequestConflict, false},
		{"request id required", ErrUsageBillingRequestIDRequired, false},
		{"user not found", ErrUserNotFound, false},
		{"generic business error", errors.New("insufficient quota"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isTransientUsageBillingError(tt.err))
		})
	}
}

type flakyUsageBillingRepoStub struct {
	UsageBillingRepository

	mu           sync.Mutex
	errs         []error
	results      []*UsageBillingApplyResult
	calls        int
	fingerprints []string
	costs        []float64
}

func (s *flakyUsageBillingRepoStub) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.calls
	s.calls++
	if cmd != nil {
		cmd.Normalize()
		s.fingerprints = append(s.fingerprints, cmd.RequestFingerprint)
		s.costs = append(s.costs, cmd.BalanceCost)
	}
	if idx < len(s.errs) && s.errs[idx] != nil {
		return nil, s.errs[idx]
	}
	if idx < len(s.results) && s.results[idx] != nil {
		return s.results[idx], nil
	}
	return &UsageBillingApplyResult{Applied: true, BalanceSettlementDeferred: true}, nil
}

func TestApplyUsageBillingWithTransientRetry_PreservesFingerprintAcrossRetries(t *testing.T) {
	repo := &flakyUsageBillingRepoStub{
		errs: []error{
			&pq.Error{Code: "40P01", Message: "deadlock detected"},
			&pq.Error{Code: "55P03", Message: "lock timeout"},
			nil,
		},
	}
	// 9-decimal-place raw ActualCost that quantizes differently from its raw form.
	cost := &CostBreakdown{TotalCost: 0.000078125, ActualCost: 0.000078125}
	usageLog := &UsageLog{
		RequestID:  "req-retry-fp-1",
		UserID:     42,
		APIKeyID:   7,
		AccountID:  9,
		Model:      "claude-sonnet-4",
		ActualCost: 0.000078125,
	}
	params := &postUsageBillingParams{
		Cost:    cost,
		User:    &User{ID: 42, Balance: 100},
		APIKey:  &APIKey{ID: 7, UserID: 42},
		Account: &Account{ID: 9, Type: AccountTypeAPIKey},
	}
	deps := &billingDeps{deferredService: &DeferredService{}}

	applied, attempts, err := applyUsageBillingWithTransientRetry(
		context.Background(),
		usageLog.RequestID,
		usageLog,
		params,
		deps,
		repo,
	)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, 3, attempts)
	require.Equal(t, 3, repo.calls)
	require.Len(t, repo.fingerprints, 3)
	require.Equal(t, repo.fingerprints[0], repo.fingerprints[1], "retry fingerprint must match original raw cost")
	require.Equal(t, repo.fingerprints[0], repo.fingerprints[2], "retry fingerprint must match original raw cost")
	require.InDelta(t, 0.00007813, cost.ActualCost, 1e-12)
	require.InDelta(t, 0.00007813, usageLog.ActualCost, 1e-12)
}

func TestApplyUsageBillingWithTransientRetry_DoesNotRetryNonTransientError(t *testing.T) {
	repo := &flakyUsageBillingRepoStub{
		errs: []error{&pq.Error{Code: "23505", Message: "duplicate key"}},
	}
	usageLog := &UsageLog{RequestID: "req-perm-1", UserID: 42, APIKeyID: 7, AccountID: 9}
	params := &postUsageBillingParams{
		Cost:    &CostBreakdown{TotalCost: 1.0, ActualCost: 1.0},
		User:    &User{ID: 42},
		APIKey:  &APIKey{ID: 7, UserID: 42},
		Account: &Account{ID: 9, Type: AccountTypeAPIKey},
	}

	applied, attempts, err := applyUsageBillingWithTransientRetry(
		context.Background(),
		usageLog.RequestID,
		usageLog,
		params,
		&billingDeps{deferredService: &DeferredService{}},
		repo,
	)
	require.Error(t, err)
	require.False(t, applied)
	require.Equal(t, 1, attempts)
	require.Equal(t, 1, repo.calls)
}

func TestApplyUsageBillingWithTransientRetry_SkipsRetryWhenPreauthorized(t *testing.T) {
	fixture := newPreauthorizationFixture()
	handlerGuard, err := fixture.service.Preauthorize(context.Background(), balancePreauthorizationTestRequest())
	require.NoError(t, err)
	workerGuard, ok := handlerGuard.TransferToWorker()
	require.True(t, ok)

	usageLog, params, deps := guardedUsageBillingParams(0.02)
	deadlockErr := &pq.Error{Code: "40P01", Message: "deadlock detected"}
	repo := &flakyUsageBillingRepoStub{errs: []error{deadlockErr}}
	ctx := ContextWithBalancePreauthorizationGuard(context.Background(), workerGuard)

	applied, attempts, err := applyUsageBillingWithTransientRetry(ctx, "request-1", usageLog, params, deps, repo)
	require.ErrorIs(t, err, deadlockErr)
	require.False(t, applied)
	require.Equal(t, 1, attempts)
	require.Equal(t, 1, repo.calls, "preauthorized requests must not retry after guard.Finalize")
}

func TestApplyUsageBillingWithTransientRetry_AmbiguousCommitDedupDoesNotMaskFailure(t *testing.T) {
	// Attempt 1 fails with io.EOF (ambiguous commit); attempt 2 hits dedup (Applied=false, err=nil),
	// meaning attempt 1 committed on PG without running finalizePostUsageBilling.
	// The retry helper must surface an error wrapping io.EOF instead of reporting success.
	repo := &flakyUsageBillingRepoStub{
		errs: []error{io.EOF, nil},
		results: []*UsageBillingApplyResult{
			nil,
			{Applied: false},
		},
	}
	usageLog := &UsageLog{RequestID: "req-ambiguous-commit-1", UserID: 42, APIKeyID: 7, AccountID: 9}
	params := &postUsageBillingParams{
		Cost:    &CostBreakdown{TotalCost: 1.5, ActualCost: 1.5},
		User:    &User{ID: 42, Balance: 50},
		APIKey:  &APIKey{ID: 7, UserID: 42},
		Account: &Account{ID: 9, Type: AccountTypeAPIKey},
	}

	applied, attempts, err := applyUsageBillingWithTransientRetry(
		context.Background(),
		usageLog.RequestID,
		usageLog,
		params,
		&billingDeps{deferredService: &DeferredService{}},
		repo,
	)
	require.ErrorIs(t, err, io.EOF)
	require.False(t, applied)
	require.Equal(t, 2, attempts)
	require.Equal(t, 2, repo.calls)
}

func TestApplyUsageBillingWithTransientRetry_FirstAttemptDuplicateRemainsCleanSuccess(t *testing.T) {
	repo := &flakyUsageBillingRepoStub{
		results: []*UsageBillingApplyResult{{Applied: false}},
	}
	usageLog := &UsageLog{RequestID: "req-normal-dup-1", UserID: 42, APIKeyID: 7, AccountID: 9}
	params := &postUsageBillingParams{
		Cost:    &CostBreakdown{TotalCost: 1.5, ActualCost: 1.5},
		User:    &User{ID: 42, Balance: 50},
		APIKey:  &APIKey{ID: 7, UserID: 42},
		Account: &Account{ID: 9, Type: AccountTypeAPIKey},
	}

	applied, attempts, err := applyUsageBillingWithTransientRetry(
		context.Background(),
		usageLog.RequestID,
		usageLog,
		params,
		&billingDeps{deferredService: &DeferredService{}},
		repo,
	)
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, 1, attempts)
	require.Equal(t, 1, repo.calls)
}

func TestRecordUsageCore_TransientRetryAndStructuredRecoveryLog(t *testing.T) {
	newGateway := func(repo UsageBillingRepository, logRepo UsageLogRepository) *GatewayService {
		cfg := &config.Config{}
		return &GatewayService{
			cfg:              cfg,
			billingService:   NewBillingService(cfg, nil),
			usageBillingRepo: repo,
			usageLogRepo:     logRepo,
			deferredService:  &DeferredService{},
		}
	}
	newInput := func(reqID string) *recordUsageCoreInput {
		return &recordUsageCoreInput{
			Result: &ForwardResult{
				RequestID: reqID,
				Model:     "claude-sonnet-4",
				Usage: ClaudeUsage{
					InputTokens:  1000,
					OutputTokens: 500,
				},
			},
			APIKey:    &APIKey{ID: 77, UserID: 42},
			User:      &User{ID: 42, Balance: 50},
			Account:   &Account{ID: 9, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
			PricingAt: time.Now(),
		}
	}

	t.Run("recovers from transient 40P01 and 40001 without error log", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		repo := &flakyUsageBillingRepoStub{
			errs: []error{
				&pq.Error{Code: "40P01", Message: "deadlock detected"},
				&pq.Error{Code: "40001", Message: "could not serialize access"},
				nil,
			},
		}
		logRepo := &mediaUsageMemoryRepo{}
		svc := newGateway(repo, logRepo)

		err := svc.recordUsageCore(context.Background(), newInput("req-transient-recover"))
		require.NoError(t, err)
		require.Equal(t, 3, repo.calls)
		require.Empty(t, buf.String())
	})

	t.Run("still retries when caller request ctx is already cancelled", func(t *testing.T) {
		repo := &flakyUsageBillingRepoStub{
			errs: []error{
				&pq.Error{Code: "40P01", Message: "deadlock detected"},
				nil,
			},
		}
		svc := newGateway(repo, &mediaUsageMemoryRepo{})

		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		err := svc.recordUsageCore(cancelledCtx, newInput("req-cancelled-ctx-retry"))
		require.NoError(t, err)
		require.Equal(t, 2, repo.calls)
	})

	t.Run("logs full billing-recovery metadata at slog.Error when retries exhaust", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		lockErr := &pq.Error{Code: "55P03", Message: "lock timeout"}
		repo := &flakyUsageBillingRepoStub{
			errs: []error{lockErr, lockErr, lockErr},
		}
		svc := newGateway(repo, &mediaUsageMemoryRepo{})

		err := svc.recordUsageCore(context.Background(), newInput("req-exhausted-log"))
		require.ErrorIs(t, err, lockErr)
		require.Equal(t, 3, repo.calls)

		logged := buf.String()
		require.Contains(t, logged, "usage_billing_apply_failed")
		require.Contains(t, logged, "request_id=req-exhausted-log")
		require.Contains(t, logged, "user_id=42")
		require.Contains(t, logged, "api_key_id=77")
		require.Contains(t, logged, "actual_cost=")
		require.Contains(t, logged, "deduction_key=77:req-exhausted-log")
		require.Contains(t, logged, "attempts=3")
		require.Contains(t, logged, "transient=true")
	})
}
