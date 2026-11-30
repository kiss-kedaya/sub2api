//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type teamBillingCacheStub struct {
	billingCacheWorkerStub
	mu           sync.Mutex
	userBalances map[int64]float64
	teamBalances map[int64]float64
	userInflight map[int64]float64
	teamInflight map[int64]float64
	teamInvalid  []int64
}

func newTeamBillingCacheStub() *teamBillingCacheStub {
	return &teamBillingCacheStub{
		userBalances: make(map[int64]float64),
		teamBalances: make(map[int64]float64),
		userInflight: make(map[int64]float64),
		teamInflight: make(map[int64]float64),
	}
}

func (s *teamBillingCacheStub) GetUserBalance(_ context.Context, userID int64) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.userBalances[userID]; ok {
		return v, nil
	}
	return 0, errors.New("cache miss")
}

func (s *teamBillingCacheStub) SetUserBalance(_ context.Context, userID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userBalances[userID] = balance
	return nil
}

func (s *teamBillingCacheStub) DeductUserBalance(_ context.Context, userID int64, amount float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userBalances[userID] -= amount
	return nil
}

func (s *teamBillingCacheStub) InvalidateUserBalance(_ context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.userBalances, userID)
	return nil
}

func (s *teamBillingCacheStub) GetSubscriptionCache(_ context.Context, _, _ int64) (*SubscriptionCacheData, error) {
	return nil, errors.New("cache miss")
}

func (s *teamBillingCacheStub) SetSubscriptionCache(_ context.Context, _, _ int64, _ *SubscriptionCacheData) error {
	return nil
}

func (s *teamBillingCacheStub) UpdateSubscriptionUsage(_ context.Context, _, _ int64, _ float64) error {
	return nil
}

func (s *teamBillingCacheStub) InvalidateSubscriptionCache(_ context.Context, _, _ int64) error {
	return nil
}

func (s *teamBillingCacheStub) GetAPIKeyRateLimit(_ context.Context, _ int64) (*APIKeyRateLimitCacheData, error) {
	return nil, errors.New("cache miss")
}

func (s *teamBillingCacheStub) SetAPIKeyRateLimit(_ context.Context, _ int64, _ *APIKeyRateLimitCacheData) error {
	return nil
}

func (s *teamBillingCacheStub) UpdateAPIKeyRateLimitUsage(_ context.Context, _ int64, _ float64) error {
	return nil
}

func (s *teamBillingCacheStub) InvalidateAPIKeyRateLimit(_ context.Context, _ int64) error {
	return nil
}

func (s *teamBillingCacheStub) GetTeamBalance(_ context.Context, teamID int64) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.teamBalances[teamID]; ok {
		return v, nil
	}
	return 0, errors.New("team cache miss")
}

func (s *teamBillingCacheStub) SetTeamBalance(_ context.Context, teamID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.teamBalances[teamID] = balance
	return nil
}

func (s *teamBillingCacheStub) SetTeamBalanceIfAbsent(_ context.Context, teamID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.teamBalances[teamID]; !exists {
		s.teamBalances[teamID] = balance
	}
	return nil
}

func (s *teamBillingCacheStub) SetTeamBalanceAtMost(_ context.Context, teamID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, exists := s.teamBalances[teamID]; !exists || balance < cur {
		s.teamBalances[teamID] = balance
	}
	return nil
}

func (s *teamBillingCacheStub) DeductTeamBalance(_ context.Context, teamID int64, amount float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, exists := s.teamBalances[teamID]; exists {
		s.teamBalances[teamID] = cur - amount
	}
	return nil
}

func (s *teamBillingCacheStub) InvalidateTeamBalance(_ context.Context, teamID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.teamBalances, teamID)
	s.teamInvalid = append(s.teamInvalid, teamID)
	return nil
}

func (s *teamBillingCacheStub) ReserveInflightBalance(_ context.Context, userID int64, _ string, amount, balance float64, _ time.Duration) (bool, float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.userInflight[userID] + amount
	if next > balance {
		return false, s.userInflight[userID], nil
	}
	s.userInflight[userID] = next
	return true, next, nil
}

func (s *teamBillingCacheStub) ReleaseInflightBalance(_ context.Context, _ int64, _ string) error {
	return nil
}

func (s *teamBillingCacheStub) ReserveTeamInflightBalance(_ context.Context, teamID int64, _ string, amount, balance float64, _ time.Duration) (bool, float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.teamInflight[teamID] + amount
	if next > balance {
		return false, s.teamInflight[teamID], nil
	}
	s.teamInflight[teamID] = next
	return true, next, nil
}

func (s *teamBillingCacheStub) ReleaseTeamInflightBalance(_ context.Context, _ int64, _ string) error {
	return nil
}

func (s *teamBillingCacheStub) RenewTeamInflightBalance(_ context.Context, _ int64, _ string, _ time.Duration) (bool, error) {
	return true, nil
}

type teamQuotaRepoFailStub struct {
	UserPlatformQuotaRepository
	called bool
}

func (q *teamQuotaRepoFailStub) GetByUserPlatform(_ context.Context, _ int64, _ string) (*UserPlatformQuotaRecord, error) {
	q.called = true
	limit := 1.0
	return &UserPlatformQuotaRecord{DailyLimitUSD: &limit, DailyUsageUSD: 999}, nil
}

type teamRepoBalanceStub struct {
	TeamRepository
	teams map[int64]*Team
}

func (r *teamRepoBalanceStub) GetTeamByID(_ context.Context, teamID int64) (*Team, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, ErrTeamNotFound
	}
	cp := *t
	return &cp, nil
}

func TestCheckBillingEligibilityTeamGuardsAndIsolation(t *testing.T) {
	t.Parallel()

	cacheStub := newTeamBillingCacheStub()
	cacheStub.userBalances[10] = 999.0 // personal user balance must NOT satisfy team checks
	cacheStub.teamBalances[50] = 25.0

	quotaStub := &teamQuotaRepoFailStub{}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, cfg, quotaStub)
	defer svc.Stop()
	svc.SetTeamRepository(&teamRepoBalanceStub{teams: map[int64]*Team{50: {ID: 50, Status: TeamStatusActive, Balance: 25.0}}})

	teamID := int64(50)
	baseKey := func() *APIKey {
		return &APIKey{
			ID:     7,
			UserID: 10,
			TeamID: &teamID,
			User: &User{
				ID:     10,
				Status: StatusActive,
			},
			Team: &APIKeyTeamContext{
				ID:     50,
				Status: TeamStatusActive,
			},
			TeamMember: &APIKeyTeamMemberContext{
				ID:     1,
				Role:   TeamRoleMember,
				Status: TeamMemberStatusActive,
			},
		}
	}

	ctx := context.Background()

	// 1. Subscription groups are denied for team keys.
	subGroup := &Group{ID: 1, SubscriptionType: SubscriptionTypeSubscription}
	err := svc.CheckBillingEligibility(ctx, baseKey().User, baseKey(), subGroup, nil, "")
	require.ErrorIs(t, err, ErrTeamSubscriptionDenied)

	// 2. Disabled team denied.
	disabledKey := baseKey()
	disabledKey.Team.Status = TeamStatusDisabled
	err = svc.CheckBillingEligibility(ctx, disabledKey.User, disabledKey, nil, nil, "")
	require.ErrorIs(t, err, ErrTeamDisabled)

	// 3. Inactive team member denied.
	inactiveMemberKey := baseKey()
	inactiveMemberKey.TeamMember.Status = TeamMemberStatusSuspended
	err = svc.CheckBillingEligibility(ctx, inactiveMemberKey.User, inactiveMemberKey, nil, nil, "")
	require.ErrorIs(t, err, ErrTeamNotMember)

	// 4. Exhausted team member quota denied.
	quotaExhaustedKey := baseKey()
	quotaExhaustedKey.TeamMember.QuotaLimit = 10
	quotaExhaustedKey.TeamMember.QuotaUsed = 10
	err = svc.CheckBillingEligibility(ctx, quotaExhaustedKey.User, quotaExhaustedKey, nil, nil, "")
	require.ErrorIs(t, err, ErrTeamMemberQuotaExhausted)

	// 5. Exhausted team daily/monthly budget denied.
	budgetExhaustedKey := baseKey()
	limit := 5.0
	now := time.Now()
	budgetExhaustedKey.Team.DailyLimitUSD = &limit
	budgetExhaustedKey.Team.DailyUsageUSD = 5.0
	budgetExhaustedKey.Team.DailyWindowStart = &now
	err = svc.CheckBillingEligibility(ctx, budgetExhaustedKey.User, budgetExhaustedKey, nil, nil, "")
	require.ErrorIs(t, err, ErrTeamBudgetExhausted)

	// 6. Active team key skips personal user_platform_quotas and checks team balance.
	stdGroup := &Group{ID: 2, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeStandard}
	require.NoError(t, svc.CheckBillingEligibility(ctx, baseKey().User, baseKey(), stdGroup, nil, PlatformAnthropic))
	require.False(t, quotaStub.called, "team key must skip user_platform_quotas")

	// 7. Zero team balance fails even though personal userBalances[10]=999.0.
	cacheStub.mu.Lock()
	cacheStub.teamBalances[50] = 0
	cacheStub.mu.Unlock()
	err = svc.CheckBillingEligibility(ctx, baseKey().User, baseKey(), stdGroup, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrInsufficientTeamBalance)
}

func TestInvalidateTeamBalanceAndReserveTeamInflight(t *testing.T) {
	t.Parallel()

	cacheStub := newTeamBillingCacheStub()
	cacheStub.userBalances[10] = 100.0
	cacheStub.teamBalances[88] = 6.0

	cfg := &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{
			InflightReservation: config.InflightReservationConfig{
				Enabled:    true,
				TTLSeconds: 30,
			},
		},
	}
	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, cfg, nil)
	defer svc.Stop()

	ctx := context.Background()
	require.NoError(t, svc.InvalidateTeamBalance(ctx, 88))
	require.Equal(t, []int64{88}, cacheStub.teamInvalid)

	// Restore balance and test reserveAdmission routes to team inflight cache.
	cacheStub.mu.Lock()
	cacheStub.teamBalances[88] = 6.0
	cacheStub.mu.Unlock()

	teamID := int64(88)
	user := &User{ID: 10, Status: StatusActive}
	apiKey := &APIKey{
		ID:     9,
		UserID: 10,
		TeamID: &teamID,
		User:   user,
		Team:   &APIKeyTeamContext{ID: 88, Status: TeamStatusActive},
		TeamMember: &APIKeyTeamMemberContext{
			ID: 1, Role: TeamRoleAdmin, Status: TeamMemberStatusActive,
		},
	}

	res, err := svc.reserveAdmission(ctx, user, apiKey, nil, nil, 4.5, false)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.InDelta(t, 4.5, res.BalanceAmount(), 1e-9)

	cacheStub.mu.Lock()
	require.InDelta(t, 4.5, cacheStub.teamInflight[88], 1e-9)
	require.Zero(t, cacheStub.userInflight[10], "personal inflight cache must not be touched for team key")
	cacheStub.mu.Unlock()

	_, err = svc.reserveAdmission(ctx, user, apiKey, nil, nil, 2.0, false)
	require.ErrorIs(t, err, ErrInsufficientTeamBalance)
}

type teamBalanceGenCacheStub struct {
	*teamBillingCacheStub
	gens map[int64]int64
}

func newTeamBalanceGenCacheStub() *teamBalanceGenCacheStub {
	return &teamBalanceGenCacheStub{
		teamBillingCacheStub: newTeamBillingCacheStub(),
		gens:                 make(map[int64]int64),
	}
}

func (s *teamBalanceGenCacheStub) GetTeamBalanceGeneration(_ context.Context, teamID int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gens[teamID], nil
}

func (s *teamBalanceGenCacheStub) BumpTeamBalanceGeneration(_ context.Context, teamID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gens[teamID]++
	return nil
}

func (s *teamBalanceGenCacheStub) SetTeamBalanceIfAbsentAtGeneration(_ context.Context, teamID int64, balance float64, expectedGen int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gens[teamID] != expectedGen {
		return nil
	}
	if _, exists := s.teamBalances[teamID]; !exists {
		s.teamBalances[teamID] = balance
	}
	return nil
}

func (s *teamBalanceGenCacheStub) InvalidateTeamBalance(_ context.Context, teamID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gens[teamID]++
	delete(s.teamBalances, teamID)
	s.teamInvalid = append(s.teamInvalid, teamID)
	return nil
}

func TestBillingCacheService_TeamBalanceSeedRaceProtectedByGeneration(t *testing.T) {
	t.Parallel()

	cacheStub := newTeamBalanceGenCacheStub()
	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{
		RunMode: config.RunModeStandard,
	}, nil)
	defer svc.Stop()

	ctx := context.Background()
	const teamID = int64(77)

	// 1. Local invalidation after slow DB load started prevents writing stale balance.
	localGen := svc.currentLocalTeamBalanceGen(teamID)
	require.NoError(t, svc.InvalidateTeamBalance(ctx, teamID))
	svc.setTeamBalanceCacheIfAbsentAtGeneration(ctx, teamID, 12.34, localGen, 0, true)
	_, err := cacheStub.GetTeamBalance(ctx, teamID)
	require.Error(t, err, "stale read-through write must be dropped after local invalidation")

	// 2. Remote generation bump (another instance invalidated Redis) prevents writing stale balance.
	localGen = svc.currentLocalTeamBalanceGen(teamID)
	redisGen, err := cacheStub.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	require.NoError(t, cacheStub.BumpTeamBalanceGeneration(ctx, teamID))
	svc.setTeamBalanceCacheIfAbsentAtGeneration(ctx, teamID, 56.78, localGen, redisGen, true)
	_, err = cacheStub.GetTeamBalance(ctx, teamID)
	require.Error(t, err, "stale read-through write must be dropped after Redis generation bump")

	// 3. Matching local and Redis generation allows initial seed.
	localGen = svc.currentLocalTeamBalanceGen(teamID)
	redisGen, err = cacheStub.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	svc.setTeamBalanceCacheIfAbsentAtGeneration(ctx, teamID, 99.5, localGen, redisGen, true)
	got, err := cacheStub.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 99.5, got, 1e-9)
}

type teamGenErrorCacheStub struct {
	*teamBalanceGenCacheStub
	genErr       error
	deductErr    error
	deductCalls  int
	invalidCalls int
}

func (s *teamGenErrorCacheStub) GetTeamBalanceGeneration(ctx context.Context, teamID int64) (int64, error) {
	if s.genErr != nil {
		return 0, s.genErr
	}
	return s.teamBalanceGenCacheStub.GetTeamBalanceGeneration(ctx, teamID)
}

func (s *teamGenErrorCacheStub) DeductTeamBalance(ctx context.Context, teamID int64, amount float64) error {
	s.mu.Lock()
	s.deductCalls++
	err := s.deductErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.teamBalanceGenCacheStub.DeductTeamBalance(ctx, teamID, amount)
}

func (s *teamGenErrorCacheStub) InvalidateTeamBalance(ctx context.Context, teamID int64) error {
	err := s.teamBalanceGenCacheStub.InvalidateTeamBalance(ctx, teamID)
	s.mu.Lock()
	s.invalidCalls++
	s.mu.Unlock()
	return err
}

func TestBillingCacheService_TeamBalanceSeedSkipsOnGenReadErrorAndGuardsLocalGenZero(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. GetTeamBalanceGeneration error skips cache seeding so stale DB balance cannot overwrite Redis.
	errStub := &teamGenErrorCacheStub{
		teamBalanceGenCacheStub: newTeamBalanceGenCacheStub(),
		genErr:                  errors.New("redis gen read timeout"),
	}
	svcErr := NewBillingCacheService(errStub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	svcErr.SetTeamRepository(&teamRepoBalanceStub{teams: map[int64]*Team{55: {ID: 55, Status: TeamStatusActive, Balance: 88.0}}})
	bal, err := svcErr.GetTeamBalance(ctx, 55)
	require.NoError(t, err)
	require.InDelta(t, 88.0, bal, 1e-9)
	svcErr.Stop()
	_, cacheErr := errStub.GetTeamBalance(ctx, 55)
	require.Error(t, cacheErr, "cache must remain unseeded when GetTeamBalanceGeneration fails")

	// 2. Non-authoritative team seed with localGen=0 and hasRedisTeamGen=false must still be fenced by local gen bump.
	plainStub := newTeamBillingCacheStub()
	svcPlain := NewBillingCacheService(plainStub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer svcPlain.Stop()

	require.Zero(t, svcPlain.currentLocalTeamBalanceGen(91))
	require.NoError(t, svcPlain.InvalidateTeamBalance(ctx, 91))
	svcPlain.setTeamBalanceCacheIfAbsentAtGeneration(ctx, 91, 123.45, 0, 0, false)
	_, cacheErr = plainStub.GetTeamBalance(ctx, 91)
	require.Error(t, cacheErr, "local invalidation from 0 -> 1 must drop stale localGen=0 seed")

	// Also verify cacheWriteSetTeamBalance task with localTeamBalGen=0, hasRedisTeamGen=false goes through generation guard.
	require.Zero(t, svcPlain.currentLocalTeamBalanceGen(92))
	require.NoError(t, svcPlain.InvalidateTeamBalance(ctx, 92))
	require.True(t, svcPlain.enqueueCacheWrite(cacheWriteTask{
		kind:            cacheWriteSetTeamBalance,
		teamID:          92,
		balance:         200.0,
		localTeamBalGen: 0,
		hasRedisTeamGen: false,
	}))
	svcPlain.Stop()
	_, cacheErr = plainStub.GetTeamBalance(ctx, 92)
	require.Error(t, cacheErr, "queued localGen=0 task without Redis gen must be dropped after local invalidation")
}

func TestSyncCommittedTeamLiveBalanceAdjustment_InvalidatesInsteadOfDoubleDeductingOnRetry(t *testing.T) {
	t.Parallel()

	stub := &teamGenErrorCacheStub{
		teamBalanceGenCacheStub: newTeamBalanceGenCacheStub(),
		deductErr:               errors.New("ambiguous redis write timeout"),
	}
	stub.teamBalances[33] = 100.0
	svc := NewBillingCacheService(stub, nil, nil, nil, nil, nil, &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true},
	}, nil)
	defer svc.Stop()

	syncCommittedTeamLiveBalanceAdjustment(svc, 33, "team_withdraw:1", -60.0)

	require.Equal(t, 1, stub.deductCalls, "relative DeductTeamBalanceCache must run at most once")
	require.Equal(t, 1, stub.invalidCalls, "retry after ambiguous error must fall back to InvalidateTeamBalance")
	_, err := stub.GetTeamBalance(context.Background(), 33)
	require.Error(t, err, "team balance cache key must be invalidated after fallback")
}

type teamAtMostGenCacheStub struct {
	*teamBalanceGenCacheStub
	beforeSetAtMost func(teamID int64)
}

func (s *teamAtMostGenCacheStub) SetTeamBalanceAtMostAtGeneration(_ context.Context, teamID int64, balance float64, expectedGen int64) error {
	if s.beforeSetAtMost != nil {
		s.beforeSetAtMost(teamID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gens[teamID] != expectedGen {
		return nil
	}
	if cur, exists := s.teamBalances[teamID]; !exists || balance < cur {
		s.teamBalances[teamID] = balance
	}
	return nil
}

type teamEffectiveBalanceRepoStub struct {
	*teamRepoBalanceStub
	effectiveBalances map[int64]float64
}

func (r *teamEffectiveBalanceRepoStub) GetTeamEffectiveBalance(_ context.Context, teamID int64) (float64, error) {
	if v, ok := r.effectiveBalances[teamID]; ok {
		return v, nil
	}
	return 0, ErrTeamNotFound
}

func TestDeductTeamBalanceCacheRelative_InvalidatesInsteadOfDoubleDeductingOnAmbiguousError(t *testing.T) {
	t.Parallel()

	stub := &teamGenErrorCacheStub{
		teamBalanceGenCacheStub: newTeamBalanceGenCacheStub(),
		deductErr:               errors.New("ambiguous redis write timeout"),
	}
	stub.teamBalances[41] = 100.0
	svc := NewBillingCacheService(stub, nil, nil, nil, nil, nil, &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{
			InflightReservation:           config.InflightReservationConfig{Enabled: true},
			BalanceMergeSettlementEnabled: true,
		},
	}, nil)
	defer svc.Stop()

	svc.deductTeamBalanceCacheRelative(context.Background(), 41, 60.0, "service.test")

	require.Eventually(t, func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return stub.invalidCalls == 1
	}, 2*time.Second, 10*time.Millisecond)
	require.Equal(t, 1, stub.deductCalls, "ambiguous sync deduct must never queue another relative deduction")
	_, err := stub.GetTeamBalance(context.Background(), 41)
	require.Error(t, err, "team balance cache key must be invalidated to reconcile safely")
}

func TestQueueSetTeamBalance_FencedAgainstDepositAndStaleDB(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheStub := &teamAtMostGenCacheStub{teamBalanceGenCacheStub: newTeamBalanceGenCacheStub()}
	repoStub := &teamRepoBalanceStub{
		teams: map[int64]*Team{
			61: {ID: 61, Status: TeamStatusActive, Balance: 9.0},
			62: {ID: 62, Status: TeamStatusActive, Balance: 109.0},
		},
	}
	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	svc.SetTeamRepository(repoStub)

	// Case 1: Remote generation bump before worker flushes must drop queued balance 9.0.
	// Synchronize the worker after QueueSetTeamBalance captures the initial generation
	// so the bump deterministically lands before the fenced write executes.
	workerEntered := make(chan struct{})
	releaseWorker := make(chan struct{})
	cacheStub.beforeSetAtMost = func(int64) {
		close(workerEntered)
		<-releaseWorker
	}
	svc.QueueSetTeamBalance(61, 9.0)
	<-workerEntered
	require.NoError(t, cacheStub.BumpTeamBalanceGeneration(ctx, 61))
	close(releaseWorker)
	svc.Stop()
	_, err := cacheStub.GetTeamBalance(ctx, 61)
	require.Error(t, err, "stale QueueSetTeamBalance must not write into empty key after remote invalidation")

	// Case 2: Deposit raised DB balance to 109 before QueueSetTeamBalance ran -> worker DB reconciliation drops 9.0.
	cacheStub2 := &teamAtMostGenCacheStub{teamBalanceGenCacheStub: newTeamBalanceGenCacheStub()}
	svc2 := NewBillingCacheService(cacheStub2, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	svc2.SetTeamRepository(repoStub)
	svc2.QueueSetTeamBalance(62, 9.0)
	svc2.Stop()
	_, err = cacheStub2.GetTeamBalance(ctx, 62)
	require.Error(t, err, "QueueSetTeamBalance must not overwrite/restore 9.0 when DB balance already rose to 109.0")
}

func TestGetTeamBalance_MergeSettlementExcludesUnsettledChargesAfterInvalidation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheStub := newTeamBalanceGenCacheStub()
	cacheStub.teamBalances[71] = 70.0
	repoStub := &teamEffectiveBalanceRepoStub{
		teamRepoBalanceStub: &teamRepoBalanceStub{
			teams: map[int64]*Team{
				71: {ID: 71, Status: TeamStatusActive, Balance: 110.0}, // 100 initial + 10 deposit, 30 still unsettled
			},
		},
		effectiveBalances: map[int64]float64{
			71: 80.0, // 110 - 30 unsettled
		},
	}
	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true},
	}, nil)
	svc.SetTeamRepository(repoStub)
	defer svc.Stop()

	syncCommittedTeamLiveBalanceAdjustment(svc, 71, "team_deposit:1", 10.0)
	bal, err := svc.GetTeamBalance(ctx, 71)
	require.NoError(t, err)
	require.InDelta(t, 80.0, bal, 1e-9)
}

type hookedTeamBalanceRepoStub struct {
	TeamRepository
	mu        sync.Mutex
	balances  map[int64]float64
	effective map[int64]float64
	onRead    func(teamID int64)
}

func (r *hookedTeamBalanceRepoStub) GetTeamByID(_ context.Context, teamID int64) (*Team, error) {
	if r.onRead != nil {
		r.onRead(teamID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	bal, ok := r.balances[teamID]
	if !ok {
		return nil, ErrTeamNotFound
	}
	return &Team{ID: teamID, Status: TeamStatusActive, Balance: bal}, nil
}

func (r *hookedTeamBalanceRepoStub) GetTeamEffectiveBalance(_ context.Context, teamID int64) (float64, error) {
	if r.onRead != nil {
		r.onRead(teamID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if bal, ok := r.effective[teamID]; ok {
		return bal, nil
	}
	if bal, ok := r.balances[teamID]; ok {
		return bal, nil
	}
	return 0, ErrTeamNotFound
}

// M5: GetTeamBalance singleflight key includes local & Redis generation so a slow
// pre-invalidation DB load never serves its stale result to a post-invalidation caller.
func TestGetTeamBalance_SingleflightDoesNotSharePreInvalidationLoad(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheStub := newTeamBalanceGenCacheStub()
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstMu sync.Mutex
	firstBlocked := false

	repo := &hookedTeamBalanceRepoStub{
		balances: map[int64]float64{101: 100.0},
	}
	repo.onRead = func(teamID int64) {
		firstMu.Lock()
		isFirst := !firstBlocked
		if isFirst {
			firstBlocked = true
		}
		firstMu.Unlock()
		if isFirst {
			close(firstEntered)
			<-releaseFirst
		}
	}

	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	svc.SetTeamRepository(repo)

	firstDone := make(chan float64, 1)
	go func() {
		bal, err := svc.GetTeamBalance(ctx, 101)
		if err == nil {
			firstDone <- bal
		}
	}()

	<-firstEntered

	// Invalidate while first DB load is in flight and update DB to post-withdrawal 20.0.
	repo.mu.Lock()
	repo.balances[101] = 20.0
	repo.mu.Unlock()
	require.NoError(t, svc.InvalidateTeamBalance(ctx, 101))

	// Post-invalidation caller MUST run in the new generation and observe 20.0 (not 100.0).
	bal2, err := svc.GetTeamBalance(ctx, 101)
	require.NoError(t, err)
	require.InDelta(t, 20.0, bal2, 1e-9)

	close(releaseFirst)
	<-firstDone
	svc.Stop()

	cached, err := cacheStub.GetTeamBalance(ctx, 101)
	require.NoError(t, err)
	require.InDelta(t, 20.0, cached, 1e-9, "pre-invalidation load must not overwrite cache with stale 100.0")
}

// M6: setTeamBalanceCacheAtMost captures Redis generation BEFORE reading PG so a
// concurrent deposit + invalidation during the DB read rejects the stale exhausted balance.
func TestSetTeamBalanceCacheAtMost_FencedByGenerationCapturedBeforeDBRead(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheStub := &teamAtMostGenCacheStub{teamBalanceGenCacheStub: newTeamBalanceGenCacheStub()}

	// Case 1: Remote generation bumps while DB read is in progress -> stale 0.0 must be dropped.
	var bumpOnce sync.Once
	repo := &hookedTeamBalanceRepoStub{
		balances: map[int64]float64{102: 0.0, 103: 0.0},
		onRead: func(teamID int64) {
			if teamID == 102 {
				bumpOnce.Do(func() {
					_ = cacheStub.BumpTeamBalanceGeneration(ctx, 102)
				})
			}
		},
	}
	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	svc.SetTeamRepository(repo)
	defer svc.Stop()

	svc.setTeamBalanceCacheAtMost(ctx, 102, 0.0)
	_, err := cacheStub.GetTeamBalance(ctx, 102)
	require.Error(t, err, "stale 0.0 must be dropped when Redis generation bumped between DB read and publish")

	// Case 2: Unchanged generation publishes synchronously.
	svc.setTeamBalanceCacheAtMost(ctx, 103, 0.0)
	got, err := cacheStub.GetTeamBalance(ctx, 103)
	require.NoError(t, err)
	require.InDelta(t, 0.0, got, 1e-9)
}

type flakyTeamInvalidationCacheStub struct {
	*teamBalanceGenCacheStub
	genErr           error
	deductErr        error
	failInvalidCount int
	deductCalls      int
	invalidCalls     int
}

func (s *flakyTeamInvalidationCacheStub) GetTeamBalanceGeneration(ctx context.Context, teamID int64) (int64, error) {
	s.mu.Lock()
	err := s.genErr
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return s.teamBalanceGenCacheStub.GetTeamBalanceGeneration(ctx, teamID)
}

func (s *flakyTeamInvalidationCacheStub) DeductTeamBalance(ctx context.Context, teamID int64, amount float64) error {
	s.mu.Lock()
	s.deductCalls++
	err := s.deductErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.teamBalanceGenCacheStub.DeductTeamBalance(ctx, teamID, amount)
}

func (s *flakyTeamInvalidationCacheStub) InvalidateTeamBalance(ctx context.Context, teamID int64) error {
	s.mu.Lock()
	s.invalidCalls++
	if s.failInvalidCount > 0 {
		s.failInvalidCount--
		s.mu.Unlock()
		return errors.New("redis unavailable")
	}
	s.mu.Unlock()
	return s.teamBalanceGenCacheStub.InvalidateTeamBalance(ctx, teamID)
}

// M7: QueueSetTeamBalance on GetTeamBalanceGeneration failure skips unfenced write
// AND schedules retryable reconciliation invalidation so stale 100.0 is evicted.
func TestQueueSetTeamBalance_GenReadFailureSchedulesReconcileInvalidation(t *testing.T) {
	t.Parallel()

	stub := &flakyTeamInvalidationCacheStub{
		teamBalanceGenCacheStub: newTeamBalanceGenCacheStub(),
		genErr:                  errors.New("redis gen timeout"),
	}
	stub.teamBalances[104] = 100.0

	svc := NewBillingCacheService(stub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer svc.Stop()

	svc.QueueSetTeamBalance(104, 40.0)

	require.Eventually(t, func() bool {
		_, err := stub.GetTeamBalance(context.Background(), 104)
		return err != nil
	}, 2*time.Second, 10*time.Millisecond, "stale cached 100.0 must be evicted via reconciliation invalidation when gen read fails")
}

// M8: deductTeamBalanceCacheRelative with teamRepo wired reconciles from effective DB
// balance via generation-fenced SetTeamBalanceAtMostAtGeneration instead of subtracting
// a blind relative delta over a post-charge cache fill (40 stays 40, never -20).
func TestDeductTeamBalanceCacheRelative_WithTeamRepoDoesNotDoubleDeductPostChargeFill(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheStub := &teamAtMostGenCacheStub{teamBalanceGenCacheStub: newTeamBalanceGenCacheStub()}
	// Another request already seeded the post-charge effective balance 40.0 into Redis.
	cacheStub.teamBalances[105] = 40.0
	repoStub := &teamEffectiveBalanceRepoStub{
		teamRepoBalanceStub: &teamRepoBalanceStub{
			teams: map[int64]*Team{105: {ID: 105, Status: TeamStatusActive, Balance: 100.0}},
		},
		effectiveBalances: map[int64]float64{105: 40.0},
	}

	svc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true},
	}, nil)
	svc.SetTeamRepository(repoStub)
	defer svc.Stop()

	svc.deductTeamBalanceCacheRelative(ctx, 105, 60.0, "service.test")

	got, err := cacheStub.GetTeamBalance(ctx, 105)
	require.NoError(t, err)
	require.InDelta(t, 40.0, got, 1e-9, "post-charge cache fill of 40 must NOT be double-deducted to -20")
}

// M9 + M10: Async cacheWriteDeductTeamBalance failure schedules reconciliation invalidation
// (never retries relative deduct), and transient InvalidateTeamBalance failures retry with
// bounded backoff via the reconciler until Redis recovers and deletes stale cache.
func TestAsyncDeductAndFailedInvalidationRetryViaReconciler(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	stub := &flakyTeamInvalidationCacheStub{
		teamBalanceGenCacheStub: newTeamBalanceGenCacheStub(),
		deductErr:               errors.New("redis deduct timeout"),
		failInvalidCount:        2, // first 2 invalidations fail, 3rd succeeds
	}
	stub.teamBalances[106] = 100.0

	svc := NewBillingCacheService(stub, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer svc.Stop()

	require.True(t, svc.enqueueCacheWrite(cacheWriteTask{
		kind:   cacheWriteDeductTeamBalance,
		teamID: 106,
		amount: 60.0,
	}))

	require.Eventually(t, func() bool {
		_, err := stub.GetTeamBalance(ctx, 106)
		return err != nil
	}, 3*time.Second, 20*time.Millisecond, "reconciler must retry failed invalidation until stale 100.0 is removed")

	stub.mu.Lock()
	require.Equal(t, 1, stub.deductCalls, "failed async relative deduct must NEVER be retried")
	require.GreaterOrEqual(t, stub.invalidCalls, 3, "failed invalidation must retry until Redis recovers")
	stub.mu.Unlock()
}
