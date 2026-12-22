//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestAccountIsCircuitBreakerEnabledAndValidation(t *testing.T) {
	var nilAccount *Account
	require.True(t, nilAccount.IsCircuitBreakerEnabled())
	require.True(t, (&Account{}).IsCircuitBreakerEnabled())
	require.True(t, (&Account{Extra: map[string]any{}}).IsCircuitBreakerEnabled())
	require.True(t, (&Account{Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: true}}).IsCircuitBreakerEnabled())
	require.True(t, (&Account{Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: nil}}).IsCircuitBreakerEnabled())
	require.True(t, (&Account{Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: "invalid"}}).IsCircuitBreakerEnabled())
	require.False(t, (&Account{Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: false}}).IsCircuitBreakerEnabled())

	require.NoError(t, ValidateAccountCircuitBreakerExtra(nil))
	require.NoError(t, ValidateAccountCircuitBreakerExtra(map[string]any{}))
	require.NoError(t, ValidateAccountCircuitBreakerExtra(map[string]any{AccountExtraKeyCircuitBreakerEnabled: true}))
	require.NoError(t, ValidateAccountCircuitBreakerExtra(map[string]any{AccountExtraKeyCircuitBreakerEnabled: false}))

	nullable := map[string]any{AccountExtraKeyCircuitBreakerEnabled: nil}
	require.NoError(t, ValidateAccountCircuitBreakerExtra(nullable))
	require.NotContains(t, nullable, AccountExtraKeyCircuitBreakerEnabled)

	require.Error(t, ValidateAccountCircuitBreakerExtra(map[string]any{AccountExtraKeyCircuitBreakerEnabled: "false"}))
	require.Error(t, ValidateAccountCircuitBreakerExtra(map[string]any{AccountExtraKeyCircuitBreakerEnabled: 0}))
}

func TestAccountCircuitBreakerToggleSkipsDisabledAccountAndDoesNotLeakOnFailover(t *testing.T) {
	settings := DefaultAccountCircuitBreakerSettings()
	settings.MinRequests = 5
	settings.Cooldown = time.Minute
	var trips []AccountCircuitTrip
	breaker := NewAccountCircuitBreaker(settings, func(_ context.Context, trip AccountCircuitTrip) error {
		trips = append(trips, trip)
		return nil
	})
	breaker.async = func(f func()) { f() }
	breaker.log = &circuitLogRecorder{}

	disabledCtx := context.WithValue(circuitCtxFor(10, PlatformAnthropic, "single-acct"), ctxkey.AccountCircuitBreakerDisabled, true)
	require.False(t, breaker.WantsAttemptBody(disabledCtx, 10, http.StatusBadRequest))

	for i := 0; i < 20; i++ {
		breaker.ObserveUpstreamAttempt(disabledCtx, 10, http.StatusBadGateway, nil)
	}
	require.False(t, breaker.IsOpen(10))
	require.Empty(t, trips)
	require.Zero(t, breaker.Stats().Observed)

	// Mid-stream HTTP/2 error path also honors the disabled flag.
	breaker.ObserveUpstreamStreamError(disabledCtx, 10, errors.New("stream error: stream ID 7; INTERNAL_ERROR"))
	require.False(t, breaker.IsOpen(10))
	require.Zero(t, breaker.Stats().Observed)

	// Failover safety: disabledCtx is bound to account 10, so observing account 11 MUST still trip account 11.
	for i := 0; i < 5; i++ {
		breaker.ObserveUpstreamAttempt(disabledCtx, 11, http.StatusBadGateway, nil)
	}
	require.True(t, breaker.IsOpen(11))
	require.Len(t, trips, 1)
	require.Equal(t, int64(11), trips[0].AccountID)

	// Cross-replica stale open state clears lazily as soon as the disabled account is observed again.
	enabledCtx := circuitCtxFor(12, PlatformAnthropic, "previously-enabled")
	for i := 0; i < 5; i++ {
		breaker.ObserveUpstreamAttempt(enabledCtx, 12, http.StatusBadGateway, nil)
	}
	require.True(t, breaker.IsOpen(12))
	nowDisabledCtx := context.WithValue(enabledCtx, ctxkey.AccountCircuitBreakerDisabled, true)
	breaker.ObserveUpstreamAttempt(nowDisabledCtx, 12, http.StatusBadGateway, nil)
	require.False(t, breaker.IsOpen(12))
}

func TestPersistAccountCircuitTripSkipsWhenAccountDisabledInRepo(t *testing.T) {
	repo, _, breaker, svc, _ := newBreakerSchedFixture(t, time.Minute)
	repo.accountsByID[1].Extra = map[string]any{AccountExtraKeyCircuitBreakerEnabled: false}

	// Simulate an ID-only / cross-replica context without AccountCircuitBreakerDisabled.
	tripAccount(breaker, 1)

	require.Equal(t, 0, repo.callCount(), "persistAccountCircuitTrip must not pause an account with circuit_breaker_enabled=false")
	require.Nil(t, repo.accountsByID[1].TempUnschedulableUntil)
	require.False(t, svc.AccountCircuitOpen(1), "in-memory breaker must be reset when persistence skips a disabled account")
}

func TestOpenAIAPIKeyHealthBreakerRespectsAccountToggle(t *testing.T) {
	encoded, err := json.Marshal(OpenAIAPIKeyHealthBreakerSettings{
		Enabled:          true,
		WindowMinutes:    1,
		FailureThreshold: 3,
		CooldownMinutes:  5,
	})
	require.NoError(t, err)
	settings := NewSettingService(&openAIAPIKeyHealthSettingRepo{value: string(encoded)}, &config.Config{})
	cache := &openAIAPIKeyHealthCacheStub{tripped: true}
	repo := &openAIAPIKeyHealthAccountRepo{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, cache)
	svc.SetSettingService(settings)
	svc.SetOpenAIAPIKeyHealthCache(cache)

	account := openAIHealthPoolAccount()
	account.Extra = map[string]any{AccountExtraKeyCircuitBreakerEnabled: false}

	require.False(t, svc.ObserveOpenAIAPIKeyHealthFailure(context.Background(), account, &UpstreamFailoverError{StatusCode: http.StatusBadGateway}))
	require.Zero(t, cache.recordCalls)
	require.Zero(t, repo.setCalls)
	require.Nil(t, account.TempUnschedulableUntil)
}

type circuitToggleAdminRepoStub struct {
	AccountRepository
	accounts       map[int64]*Account
	clearedIDs     []int64
	bulkUpdatedIDs []int64
}

func (r *circuitToggleAdminRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	copied := *acc
	if acc.Extra != nil {
		copied.Extra = make(map[string]any, len(acc.Extra))
		for k, v := range acc.Extra {
			copied.Extra[k] = v
		}
	}
	return &copied, nil
}

func (r *circuitToggleAdminRepoStub) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	out := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if acc, ok := r.accounts[id]; ok {
			copied := *acc
			out = append(out, &copied)
		}
	}
	return out, nil
}

func (r *circuitToggleAdminRepoStub) Update(_ context.Context, acc *Account) error {
	stored := *acc
	r.accounts[acc.ID] = &stored
	return nil
}

func (r *circuitToggleAdminRepoStub) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	acc, ok := r.accounts[id]
	if !ok {
		return ErrAccountNotFound
	}
	if acc.Extra == nil {
		acc.Extra = map[string]any{}
	}
	for k, v := range updates {
		acc.Extra[k] = v
	}
	return nil
}

func (r *circuitToggleAdminRepoStub) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.bulkUpdatedIDs = append(r.bulkUpdatedIDs, ids...)
	for _, id := range ids {
		if acc, ok := r.accounts[id]; ok && updates.Extra != nil {
			if acc.Extra == nil {
				acc.Extra = map[string]any{}
			}
			for k, v := range updates.Extra {
				acc.Extra[k] = v
			}
		}
	}
	return int64(len(ids)), nil
}

func (r *circuitToggleAdminRepoStub) ClearTempUnschedulable(_ context.Context, id int64) error {
	r.clearedIDs = append(r.clearedIDs, id)
	if acc, ok := r.accounts[id]; ok {
		acc.TempUnschedulableUntil = nil
		acc.TempUnschedulableReason = ""
	}
	return nil
}

func TestAdminUpdateAccountDisablingCircuitBreakerClearsOnlyCircuitBreakerPause(t *testing.T) {
	until := time.Now().Add(5 * time.Minute)
	cbAccount := &Account{
		ID:                      301,
		Name:                    "vibe-coding",
		Platform:                PlatformAnthropic,
		Type:                    AccountTypeAPIKey,
		Status:                  StatusActive,
		Schedulable:             true,
		TempUnschedulableUntil:  &until,
		TempUnschedulableReason: "circuit_breaker: 100.0% of 20 upstream attempts failed in 5m",
	}
	manualAccount := &Account{
		ID:                      302,
		Name:                    "manual-paused",
		Platform:                PlatformAnthropic,
		Type:                    AccountTypeAPIKey,
		Status:                  StatusActive,
		Schedulable:             true,
		TempUnschedulableUntil:  &until,
		TempUnschedulableReason: "operator custom rule",
	}
	repo := &circuitToggleAdminRepoStub{
		accounts: map[int64]*Account{
			301: cbAccount,
			302: manualAccount,
		},
	}
	type resetCall struct {
		accountID  int64
		clearCache bool
	}
	var resetCalls []resetCall
	svc := &adminServiceImpl{accountRepo: repo}
	svc.SetAccountCircuitBreakerResetter(func(_ context.Context, accountID int64, clearCache bool) {
		resetCalls = append(resetCalls, resetCall{accountID: accountID, clearCache: clearCache})
	})

	// Invalid type rejected cleanly before DB write.
	_, err := svc.UpdateAccount(context.Background(), 301, &UpdateAccountInput{
		Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: "no"},
	})
	require.Error(t, err)
	require.Empty(t, repo.clearedIDs)

	// Disabling circuit breaker on a circuit-breaker-paused account immediately clears temp_unschedulable.
	updated, err := svc.UpdateAccount(context.Background(), 301, &UpdateAccountInput{
		Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: false},
	})
	require.NoError(t, err)
	require.False(t, updated.IsCircuitBreakerEnabled())
	require.Nil(t, updated.TempUnschedulableUntil)
	require.Equal(t, []int64{301}, repo.clearedIDs)
	require.Equal(t, []resetCall{{accountID: 301, clearCache: true}}, resetCalls)

	// Disabling circuit breaker on a manually paused account preserves the manual pause while resetting breaker memory.
	updatedManual, err := svc.UpdateAccount(context.Background(), 302, &UpdateAccountInput{
		Extra: map[string]any{AccountExtraKeyCircuitBreakerEnabled: false},
	})
	require.NoError(t, err)
	require.False(t, updatedManual.IsCircuitBreakerEnabled())
	require.NotNil(t, updatedManual.TempUnschedulableUntil)
	require.Equal(t, "operator custom rule", updatedManual.TempUnschedulableReason)
	require.Equal(t, []int64{301}, repo.clearedIDs)
	require.Equal(t, []resetCall{
		{accountID: 301, clearCache: true},
		{accountID: 302, clearCache: false},
	}, resetCalls)
}

func TestAdminBulkUpdateDisablingCircuitBreakerClearsActiveCircuitBreakerPauses(t *testing.T) {
	until := time.Now().Add(5 * time.Minute)
	healthStateBytes, err := json.Marshal(&TempUnschedState{
		UntilUnix:      until.Unix(),
		MatchedKeyword: openAIAPIKeyHealthBreakerReason,
	})
	require.NoError(t, err)

	repo := &circuitToggleAdminRepoStub{
		accounts: map[int64]*Account{
			401: {
				ID:                      401,
				Platform:                PlatformOpenAI,
				Type:                    AccountTypeAPIKey,
				Status:                  StatusActive,
				Schedulable:             true,
				TempUnschedulableUntil:  &until,
				TempUnschedulableReason: string(healthStateBytes),
			},
		},
	}
	var resetIDs []int64
	svc := &adminServiceImpl{accountRepo: repo}
	svc.SetAccountCircuitBreakerResetter(func(_ context.Context, accountID int64, clearCache bool) {
		require.True(t, clearCache)
		resetIDs = append(resetIDs, accountID)
	})

	res, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{401},
		Extra:      map[string]any{AccountExtraKeyCircuitBreakerEnabled: false},
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Success)
	require.Equal(t, []int64{401}, repo.clearedIDs)
	require.Equal(t, []int64{401}, resetIDs)
}
