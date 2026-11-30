//go:build unit

package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type spyUserGroupRateRepo struct {
	UserGroupRateRepository
	called bool
}

func (r *spyUserGroupRateRepo) GetByUserAndGroup(_ context.Context, _, _ int64) (*float64, error) {
	r.called = true
	v := 0.5
	return &v, nil
}

type spyTeamUsageRecorder struct {
	mu     sync.Mutex
	deltas []TeamUsageDailyDelta
}

func (r *spyTeamUsageRecorder) UpsertTeamUsageDaily(_ context.Context, delta TeamUsageDailyDelta) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deltas = append(r.deltas, delta)
	return nil
}

type spyAPIKeyAuthInvalidator struct {
	mu                sync.Mutex
	invalidatedTeam   []int64
	invalidatedMember [][2]int64
}

func (s *spyAPIKeyAuthInvalidator) InvalidateAuthCacheByTeamID(_ context.Context, teamID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidatedTeam = append(s.invalidatedTeam, teamID)
}

func (s *spyAPIKeyAuthInvalidator) InvalidateAuthCacheByTeamAndUserID(_ context.Context, teamID, userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidatedMember = append(s.invalidatedMember, [2]int64{teamID, userID})
}

type mockTeamPreauthRepo struct {
	records map[string]*BalancePreauthorizationRecord
}

func newMockTeamPreauthRepo() *mockTeamPreauthRepo {
	return &mockTeamPreauthRepo{records: make(map[string]*BalancePreauthorizationRecord)}
}

func (m *mockTeamPreauthRepo) PrepareBalancePreauthorization(_ context.Context, cmd *BalancePreauthorizationCommand) (*BalancePreauthorizationRecord, error) {
	rec := &BalancePreauthorizationRecord{
		RequestID:                cmd.RequestID,
		APIKeyID:                 cmd.APIKeyID,
		UserID:                   cmd.UserID,
		TeamID:                   cmd.TeamID,
		AuthorizationFingerprint: cmd.AuthorizationFingerprint,
		HoldAmount:               cmd.HoldAmount,
		Status:                   BalanceSettlementPrepared,
		ExpiresAt:                cmd.ExpiresAt,
	}
	m.records[cmd.RequestID] = rec
	return rec, nil
}

func (m *mockTeamPreauthRepo) MarkBalancePreauthorizationAuthorized(_ context.Context, requestID string, _ int64) error {
	if rec, ok := m.records[requestID]; ok {
		rec.Status = BalanceSettlementAuthorized
	}
	return nil
}

func (m *mockTeamPreauthRepo) BeginBalancePreauthorizationFinalization(_ context.Context, requestID string, _ int64, amount float64, fp string) error {
	if rec, ok := m.records[requestID]; ok {
		rec.Status = BalanceSettlementFinalizationPending
		rec.Amount = amount
		rec.RequestFingerprint = fp
	}
	return nil
}

func (m *mockTeamPreauthRepo) CompleteBalancePreauthorizationSettlement(_ context.Context, requestID string, _ int64) error {
	if rec, ok := m.records[requestID]; ok {
		rec.Status = BalanceSettlementApplied
	}
	return nil
}

func (m *mockTeamPreauthRepo) BeginBalancePreauthorizationRefund(_ context.Context, requestID string, _ int64) error {
	if rec, ok := m.records[requestID]; ok {
		rec.Status = BalanceSettlementRefunded
	}
	return nil
}

func (m *mockTeamPreauthRepo) CompleteBalancePreauthorizationRefund(_ context.Context, requestID string, _ int64) error {
	if rec, ok := m.records[requestID]; ok {
		rec.Status = BalanceSettlementRefunded
	}
	return nil
}

type spyTeamPreauthWallet struct {
	mu               sync.Mutex
	userAuthCalls    int
	teamAuthCalls    int
	teamRefundCalls  int
	teamFinalCalls   int
	lastTeamID       int64
	lastTeamAttempt  string
	lastTeamHold     float64
	lastTeamActual   float64
	teamLiveBalances map[int64]float64
}

func newSpyTeamPreauthWallet(teamBal float64) *spyTeamPreauthWallet {
	return &spyTeamPreauthWallet{
		teamLiveBalances: map[int64]float64{99: teamBal},
	}
}

func (w *spyTeamPreauthWallet) AuthorizeLiveBalance(_ context.Context, _ int64, _ string, _, _ float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) TopUpLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) FinalizeLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) RefundLiveBalance(_ context.Context, _ int64, _ string) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) AuthorizeExistingLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) AuthorizeLiveBalanceAtWatermark(_ context.Context, _ int64, _ string, _ float64, _ int64, _ float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) AuthorizeLiveBalanceAtWatermarkIfSafe(_ context.Context, _ int64, _ string, _ float64, _ int64, _ float64, _ bool) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.userAuthCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) GetTeamLiveBalance(_ context.Context, teamID int64) (float64, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	bal, ok := w.teamLiveBalances[teamID]
	return bal, ok, nil
}

func (w *spyTeamPreauthWallet) AuthorizeTeamLiveBalance(_ context.Context, teamID int64, attemptID string, fallbackBalance, holdAmount float64) (LiveBalanceResult, error) {
	return w.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(context.Background(), teamID, attemptID, fallbackBalance, 0, holdAmount, true)
}

func (w *spyTeamPreauthWallet) AuthorizeExistingTeamLiveBalance(_ context.Context, teamID int64, attemptID string, holdAmount float64) (LiveBalanceResult, error) {
	return w.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(context.Background(), teamID, attemptID, 0, 0, holdAmount, false)
}

func (w *spyTeamPreauthWallet) AuthorizeTeamLiveBalanceAtWatermarkIfSafe(_ context.Context, teamID int64, attemptID string, fallbackBalance float64, _ int64, holdAmount float64, allowInit bool) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.teamAuthCalls++
	w.lastTeamID = teamID
	w.lastTeamAttempt = attemptID
	w.lastTeamHold = holdAmount
	bal, ok := w.teamLiveBalances[teamID]
	if !ok && allowInit {
		bal = fallbackBalance
	}
	if bal < holdAmount {
		return LiveBalanceResult{Outcome: LiveBalanceOutcomeInsufficient, AvailableBalance: bal}, nil
	}
	bal -= holdAmount
	w.teamLiveBalances[teamID] = bal
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied, State: LiveBalanceAttemptAuthorized, ReservedAmount: holdAmount, AvailableBalance: bal}, nil
}

func (w *spyTeamPreauthWallet) TopUpTeamLiveBalance(_ context.Context, teamID int64, _ string, targetHoldAmount float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.teamAuthCalls++
	w.lastTeamHold = targetHoldAmount
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied, State: LiveBalanceAttemptAuthorized, ReservedAmount: targetHoldAmount, AvailableBalance: w.teamLiveBalances[teamID]}, nil
}

func (w *spyTeamPreauthWallet) ReadTeamLiveBalanceAttempt(_ context.Context, teamID int64, _ string) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied, State: LiveBalanceAttemptAuthorized, AvailableBalance: w.teamLiveBalances[teamID]}, nil
}

func (w *spyTeamPreauthWallet) FinalizeTeamLiveBalance(_ context.Context, teamID int64, _ string, actualAmount float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.teamFinalCalls++
	w.lastTeamActual = actualAmount
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied, State: LiveBalanceAttemptFinalized, ActualAmount: actualAmount, AvailableBalance: w.teamLiveBalances[teamID]}, nil
}

func (w *spyTeamPreauthWallet) RefundTeamLiveBalance(_ context.Context, teamID int64, _ string) (LiveBalanceResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.teamRefundCalls++
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied, State: LiveBalanceAttemptRefunded, AvailableBalance: w.teamLiveBalances[teamID]}, nil
}

func (w *spyTeamPreauthWallet) AdjustTeamLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

func (w *spyTeamPreauthWallet) InvalidateTeamLiveBalance(_ context.Context, _ int64) error {
	return nil
}

type stubTeamSnapshotReader struct {
	teamSnap LiveBalanceInitializationSnapshot
}

func (s *stubTeamSnapshotReader) LoadLiveBalanceInitializationSnapshot(_ context.Context, _ int64) (LiveBalanceInitializationSnapshot, error) {
	return LiveBalanceInitializationSnapshot{Balance: 999}, nil
}

func (s *stubTeamSnapshotReader) LoadLiveTeamBalanceInitializationSnapshot(_ context.Context, _ int64) (LiveBalanceInitializationSnapshot, error) {
	return s.teamSnap, nil
}

func TestBuildUsageBillingFingerprintTeamScope(t *testing.T) {
	t.Parallel()

	personal := &UsageBillingCommand{
		RequestID:   "req-fp-1",
		APIKeyID:    10,
		UserID:      20,
		BalanceCost: 1.25,
	}
	personal.Normalize()
	require.NotContains(t, personal.RequestFingerprint, "|team:")

	zeroTeam := int64(0)
	personalZero := &UsageBillingCommand{
		RequestID:   "req-fp-1",
		APIKeyID:    10,
		UserID:      20,
		TeamID:      &zeroTeam,
		BalanceCost: 1.25,
	}
	personalZero.Normalize()
	require.Equal(t, personal.RequestFingerprint, personalZero.RequestFingerprint)

	teamID := int64(77)
	teamCmd := &UsageBillingCommand{
		RequestID:   "req-fp-1",
		APIKeyID:    10,
		UserID:      20,
		TeamID:      &teamID,
		BalanceCost: 1.25,
	}
	teamCmd.Normalize()
	require.NotEmpty(t, teamCmd.RequestFingerprint)
	require.NotEqual(t, personal.RequestFingerprint, teamCmd.RequestFingerprint)
}

func TestResolveForAPIKeyTeamSkipsPersonalUserGroupRate(t *testing.T) {
	t.Parallel()

	rateRepo := &spyUserGroupRateRepo{}
	resolver := newUserGroupRateResolver(rateRepo, nil, time.Minute, nil, "test")

	teamID := int64(33)
	teamKey := &APIKey{
		ID:     5,
		UserID: 12,
		TeamID: &teamID,
		Team:   &APIKeyTeamContext{ID: 33, Status: TeamStatusActive},
	}
	group := &Group{ID: 8, RateMultiplier: 1.75}

	rate, res := resolver.ResolveForAPIKeyWithSubsiteMeta(context.Background(), teamKey, &User{ID: 12}, group, 12, 8, 1.75)
	require.False(t, rateRepo.called, "team key must NEVER query personal user_group_rates")
	require.InDelta(t, 1.75, rate, 1e-9)
	require.False(t, res.Applied)

	snapRate := resolver.ResolveForAPIKeySnapshotOnly(teamKey, 12, 8, 1.75)
	require.InDelta(t, 1.75, snapRate, 1e-9)
}

func TestFinalizePostUsageBillingTeamUpdatesTeamCacheOnly(t *testing.T) {
	t.Parallel()

	cacheStub := newTeamBillingCacheStub()
	cacheStub.userBalances[12] = 50.0
	cacheStub.teamBalances[44] = 20.0

	cfg := &config.Config{RunMode: config.RunModeStandard}
	bc := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, cfg, nil)
	defer bc.Stop()

	recorder := &spyTeamUsageRecorder{}
	teamID := int64(44)
	apiKey := &APIKey{
		ID:     101,
		UserID: 12,
		TeamID: &teamID,
		Team:   &APIKeyTeamContext{ID: 44, Status: TeamStatusActive},
	}
	newBal := 18.25
	p := &postUsageBillingParams{
		User:   &User{ID: 12, Status: StatusActive},
		APIKey: apiKey,
		Account: &Account{
			ID: 303,
		},
		Cost: &CostBreakdown{
			TotalCost:  2.0,
			ActualCost: 1.75,
		},
	}
	deps := &billingDeps{
		billingCacheService: bc,
		deferredService:     NewDeferredService(nil, nil, time.Minute),
		teamUsageRecorder:   recorder,
		cfg:                 cfg,
	}
	defer deps.deferredService.Stop()

	result := &UsageBillingApplyResult{
		Applied:    true,
		NewBalance: &newBal,
	}
	finalizePostUsageBilling(context.Background(), p, deps, result, false)

	// Allow queued cache write worker a brief moment to flush QueueSetTeamBalance.
	require.Eventually(t, func() bool {
		cacheStub.mu.Lock()
		defer cacheStub.mu.Unlock()
		return cacheStub.teamBalances[44] == 18.25
	}, 2*time.Second, 10*time.Millisecond)

	cacheStub.mu.Lock()
	require.InDelta(t, 50.0, cacheStub.userBalances[12], 1e-9, "personal user balance cache must not be modified")
	cacheStub.mu.Unlock()

	usageLog := &UsageLog{
		UserID:       12,
		APIKeyID:     101,
		TeamID:       &teamID,
		InputTokens:  100,
		OutputTokens: 20,
		TotalCost:    2.0,
		ActualCost:   1.75,
		CreatedAt:    time.Now().UTC(),
	}
	recordTeamUsageDailyBestEffort(context.Background(), deps.teamUsageRecorder, usageLog)
	recorder.mu.Lock()
	require.Len(t, recorder.deltas, 1)
	require.Equal(t, int64(44), recorder.deltas[0].TeamID)
	require.Equal(t, int64(12), recorder.deltas[0].UserID)
	require.InDelta(t, 1.75, recorder.deltas[0].ActualCost, 1e-9)
	recorder.mu.Unlock()
}

func TestBalancePreauthorizationTeamRouting(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{
			BalancePreauthorizationEnabled: true,
		},
	}
	wallet := newSpyTeamPreauthWallet(20.0)
	repo := newMockTeamPreauthRepo()
	snap := &stubTeamSnapshotReader{teamSnap: LiveBalanceInitializationSnapshot{Balance: 20.0}}

	svc := &BalancePreauthorizationService{
		cfg:             cfg,
		snapshotReader:  snap,
		wallet:          wallet,
		watermarkWallet: wallet,
		repo:            repo,
	}

	teamID := int64(99)
	guard, err := svc.PreauthorizeDirectPGHoldForTeam(context.Background(), "hold-1", 11, 22, &teamID, 5.0)
	require.NoError(t, err)
	require.NotNil(t, guard)

	wallet.mu.Lock()
	require.Equal(t, 1, wallet.teamAuthCalls)
	require.Zero(t, wallet.userAuthCalls, "team preauth must NEVER call personal user live wallet")
	require.Equal(t, int64(99), wallet.lastTeamID)
	wallet.mu.Unlock()

	rec := repo.records["pg-hold:hold-1"]
	require.NotNil(t, rec)
	require.NotNil(t, rec.TeamID)
	require.Equal(t, int64(99), *rec.TeamID)

	require.NoError(t, guard.Finalize(context.Background(), 2.25, "fp-1"))
	wallet.mu.Lock()
	require.Equal(t, 1, wallet.teamFinalCalls)
	require.Zero(t, wallet.userAuthCalls)
	wallet.mu.Unlock()
}

type stubApplyUsageBillingRepo struct {
	UsageBillingRepository
	res *UsageBillingApplyResult
	err error
}

func (r *stubApplyUsageBillingRepo) Apply(_ context.Context, _ *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	return r.res, r.err
}

type finalizeDeadlineSpyWallet struct {
	*spyTeamPreauthWallet
	mu               sync.Mutex
	finalizeCtxErr   error
	finalizeDeadline time.Time
	finalizeHasDL    bool
}

func (w *finalizeDeadlineSpyWallet) FinalizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, actualAmount float64) (LiveBalanceResult, error) {
	w.mu.Lock()
	w.finalizeCtxErr = ctx.Err()
	w.finalizeDeadline, w.finalizeHasDL = ctx.Deadline()
	w.mu.Unlock()
	return w.spyTeamPreauthWallet.FinalizeTeamLiveBalance(ctx, teamID, attemptID, actualAmount)
}

// M11 + Minor C: When UsageBillingRepository.Apply persists team_usage_daily inside the
// dedup transaction (TeamUsageDailyRecorded=true), applyUsageBilling must NOT call the
// standalone recorder again; on duplicate retry (Applied=false), guard.Finalize still runs
// with an independent live deadline even if caller ctx is already cancelled.
func TestApplyUsageBilling_TeamDailyInTxNoDoubleCountAndIndependentFinalizeDeadline(t *testing.T) {
	t.Parallel()

	teamID := int64(77)
	recorder := &spyTeamUsageRecorder{}
	deferred := NewDeferredService(nil, nil, time.Minute)
	defer deferred.Stop()

	deps := &billingDeps{
		deferredService:   deferred,
		teamUsageRecorder: recorder,
		cfg:               &config.Config{RunMode: config.RunModeStandard},
	}
	makeParams := func() (*UsageLog, *postUsageBillingParams) {
		usageLog := &UsageLog{
			UserID:       12,
			APIKeyID:     101,
			TeamID:       &teamID,
			InputTokens:  100,
			OutputTokens: 20,
			TotalCost:    2.0,
			ActualCost:   1.5,
			CreatedAt:    time.Now().UTC(),
		}
		p := &postUsageBillingParams{
			User: &User{ID: 12, Status: StatusActive},
			APIKey: &APIKey{
				ID:     101,
				UserID: 12,
				TeamID: &teamID,
				Team:   &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive},
			},
			Account: &Account{ID: 303},
			Cost:    &CostBreakdown{TotalCost: 2.0, ActualCost: 1.5},
		}
		return usageLog, p
	}

	// Case 1: Apply persisted team_usage_daily in-tx -> standalone recorder skipped (zero double-count).
	newBal := 18.5
	repoInTx := &stubApplyUsageBillingRepo{
		res: &UsageBillingApplyResult{
			Applied:                true,
			TeamUsageDailyRecorded: true,
			NewBalance:             &newBal,
		},
	}
	u1, p1 := makeParams()
	applied, err := applyUsageBilling(context.Background(), "req-in-tx-1", u1, p1, deps, repoInTx)
	require.NoError(t, err)
	require.True(t, applied)
	recorder.mu.Lock()
	require.Empty(t, recorder.deltas, "standalone best-effort recorder must not double-count when Apply recorded team_usage_daily in-tx")
	recorder.mu.Unlock()

	// Case 2: Duplicate retry (Applied=false) with cancelled caller ctx -> recorder stays silent
	// AND preauth guard.Finalize runs with an independent live deadline.
	wallet := &finalizeDeadlineSpyWallet{spyTeamPreauthWallet: newSpyTeamPreauthWallet(20.0)}
	wallet.teamLiveBalances[teamID] = 20.0
	preauthRepo := newMockTeamPreauthRepo()
	preauthSvc := &BalancePreauthorizationService{
		cfg:             &config.Config{RunMode: config.RunModeStandard, Billing: config.BillingConfig{BalancePreauthorizationEnabled: true}},
		snapshotReader:  &stubTeamSnapshotReader{teamSnap: LiveBalanceInitializationSnapshot{Balance: 20.0}},
		wallet:          wallet,
		watermarkWallet: wallet,
		repo:            preauthRepo,
	}
	guard, err := preauthSvc.PreauthorizeDirectPGHoldForTeam(context.Background(), "req-dup-finalize", 101, 12, &teamID, 5.0)
	require.NoError(t, err)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ctxWithGuard := context.WithValue(cancelledCtx, balancePreauthorizationContextKey{}, guard)

	repoDup := &stubApplyUsageBillingRepo{
		res: &UsageBillingApplyResult{Applied: false},
	}
	u2, p2 := makeParams()
	applied, err = applyUsageBilling(ctxWithGuard, "req-dup-finalize", u2, p2, deps, repoDup)
	require.NoError(t, err)
	require.False(t, applied)

	wallet.mu.Lock()
	require.Equal(t, 1, wallet.teamFinalCalls, "duplicate Apply must still finalize Redis preauth hold")
	require.NoError(t, wallet.finalizeCtxErr, "guard.Finalize must receive a detached live context")
	require.True(t, wallet.finalizeHasDL && wallet.finalizeDeadline.After(time.Now()), "guard.Finalize must receive an independent future deadline")
	wallet.mu.Unlock()

	recorder.mu.Lock()
	require.Empty(t, recorder.deltas)
	recorder.mu.Unlock()
}

type noopUsageLogRepo struct {
	UsageLogRepository
}

func (r *noopUsageLogRepo) Create(_ context.Context, _ *UsageLog) (bool, error) {
	return true, nil
}

// M12: On Claude fallback billing, subsite metadata (FloorRate / EligibleForSpread) must
// still be resolved against billingGroup even when adjustClaudeFallbackMultiplier returns
// the exact same effective multiplier as apiKey.Group.
func TestGatewayService_ClaudeFallbackResolvesSubsiteMetaWhenMultiplierUnchanged(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	subID := int64(88)
	primaryGID := int64(10)
	fallbackGID := int64(20)
	teamID := int64(44)
	userID := int64(501)

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 880, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
		},
		distGroups: []SubsiteDistributableGroup{
			// Primary group floor = 1.0, fallback billing group floor = 1.25.
			{ID: primaryGID, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: fallbackGID, RateMultiplier: 1.25, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			// Both groups share the EXACT SAME effective multiplier 1.5!
			subID: {
				{SubsiteID: subID, GroupID: primaryGID, Enabled: true, RateMultiplier: 1.5},
				{SubsiteID: subID, GroupID: fallbackGID, Enabled: true, RateMultiplier: 1.5},
			},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	billingSvc := NewBillingService(nil, nil)
	deferred := NewDeferredService(nil, nil, time.Minute)
	defer deferred.Stop()

	newBal := 90.0
	gw := &GatewayService{
		cfg:                   &config.Config{RunMode: config.RunModeStandard},
		billingService:        billingSvc,
		usageLogRepo:          &noopUsageLogRepo{},
		usageBillingRepo:      &stubApplyUsageBillingRepo{res: &UsageBillingApplyResult{Applied: true, TeamUsageDailyRecorded: true, NewBalance: &newBal}},
		deferredService:       deferred,
		subsiteService:        subSvc,
		userGroupRateResolver: newUserGroupRateResolver(nil, nil, time.Minute, nil, "test"),
	}
	gw.userGroupRateResolver.SetSubsiteService(subSvc)

	primaryGroup := &Group{ID: primaryGID, Platform: PlatformOpenAI, RateMultiplier: 1.0, Status: StatusActive}
	inputPrice := 1.0
	outputPrice := 1.0
	fallbackGroup := &Group{
		ID:             fallbackGID,
		Platform:       PlatformGrok,
		RateMultiplier: 1.25,
		Status:         StatusActive,
		ModelPricing: []ChannelModelPricing{{
			Platform:    PlatformGrok,
			Models:      []string{"claude-sonnet-4-5"},
			BillingMode: BillingModeToken,
			InputPrice:  &inputPrice,
			OutputPrice: &outputPrice,
		}},
	}

	apiKey := &APIKey{
		ID:      701,
		UserID:  userID,
		TeamID:  &teamID,
		GroupID: &primaryGID,
		Group:   primaryGroup,
		Team:    &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive, SubsiteID: &subID},
	}
	user := &User{ID: userID, Status: StatusActive, SubsiteID: &subID}
	account := &Account{ID: 901, Platform: PlatformGrok, Type: AccountTypeAPIKey}

	anchoredCtx := WithClaudePricingAnchor(ctx, fallbackGroup, true)
	err := gw.RecordUsage(anchoredCtx, &RecordUsageInput{
		Result: &ForwardResult{
			RequestID: "req-m12-claude-fallback",
			Model:     "claude-sonnet-4-5",
			Usage: ClaudeUsage{
				InputTokens:  1000,
				OutputTokens: 500,
			},
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})
	require.NoError(t, err)

	require.Len(t, subRepo.creditCalls, 1, "subsite spread commission must be recorded")
	credit := subRepo.creditCalls[0]
	// BaseCost * 1.5 = BilledAmount; fallbackGroup floor is 1.25 (NOT primaryGroup floor 1.0).
	// Therefore SpreadAmount / BilledAmount must equal (1.5 - 1.25) / 1.5 = 1/6, NOT (1.5 - 1.0) / 1.5 = 1/3!
	billedF, _ := credit.BilledAmount.Float64()
	spreadF, _ := credit.SpreadAmount.Float64()
	platformF, _ := credit.PlatformCost.Float64()
	require.Greater(t, billedF, 0.0)
	require.InDelta(t, 1.25/1.5, platformF/billedF, 1e-6, "PlatformCost must use billingGroup's 1.25 floor, not apiKey.Group's 1.0 floor")
	require.InDelta(t, 0.25/1.5, spreadF/billedF, 1e-6, "SpreadAmount must use billingGroup's 1.25 floor, not apiKey.Group's 1.0 floor")
}
