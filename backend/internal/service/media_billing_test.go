//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type mediaJobMemoryRepo struct {
	mu        sync.Mutex
	jobs      map[string]*MediaBillingJob
	applied   int
	applyErr  error
	intentErr error
	balance   float64
}

func cloneMediaTestJob(job *MediaBillingJob) *MediaBillingJob {
	data, _ := json.Marshal(job)
	var result MediaBillingJob
	_ = json.Unmarshal(data, &result)
	return &result
}
func (r *mediaJobMemoryRepo) CreateMediaBillingJob(_ context.Context, job *MediaBillingJob) (*MediaBillingJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jobs == nil {
		r.jobs = make(map[string]*MediaBillingJob)
	}
	if existing := r.jobs[job.ID]; existing != nil {
		return cloneMediaTestJob(existing), nil
	}
	if job.SubscriptionID == nil {
		if r.balance < job.ReservedAmount {
			return nil, ErrBalanceWithholdingFailed
		}
		r.balance -= job.ReservedAmount
	}
	r.jobs[job.ID] = cloneMediaTestJob(job)
	return cloneMediaTestJob(job), nil
}
func (r *mediaJobMemoryRepo) SubmitMediaBillingJob(_ context.Context, id, task string, snapshot json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	j.UpstreamTaskID, j.Snapshot, j.Status = task, snapshot, MediaBillingSubmitted
	j.AvailableAt = time.Now()
	return nil
}
func (r *mediaJobMemoryRepo) GetMediaBillingJob(_ context.Context, user, key int64, task string) (*MediaBillingJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.UserID == user && j.APIKeyID == key && j.UpstreamTaskID == task {
			return cloneMediaTestJob(j), nil
		}
	}
	return nil, ErrMediaBillingJobNotFound
}
func (r *mediaJobMemoryRepo) GetMediaBillingJobByID(_ context.Context, id string) (*MediaBillingJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j := r.jobs[id]; j != nil {
		return cloneMediaTestJob(j), nil
	}
	return nil, ErrMediaBillingJobNotFound
}
func (r *mediaJobMemoryRepo) PrepareMediaBillingIntent(_ context.Context, id string, i *MediaBillingIntent) (*MediaBillingIntent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.intentErr != nil {
		return nil, r.intentErr
	}
	j := r.jobs[id]
	if j.Intent == nil {
		j.Intent = i
		j.Status = MediaBillingReady
		j.Attempts = 0
	}
	return cloneMediaTestJob(j).Intent, nil
}
func (r *mediaJobMemoryRepo) ApplyMediaBillingJob(_ context.Context, id string) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.applyErr != nil {
		return nil, r.applyErr
	}
	j := r.jobs[id]
	if j.Status == MediaBillingBilled || j.Status == MediaBillingDone {
		return &UsageBillingApplyResult{}, nil
	}
	r.applied++
	r.balance += j.ReservedAmount - j.Intent.Command.BalanceCost
	j.Status = MediaBillingBilled
	return &UsageBillingApplyResult{Applied: true}, nil
}
func (r *mediaJobMemoryRepo) FailMediaBillingJob(_ context.Context, id string) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[id]
	if j.Status == MediaBillingFailed {
		return &UsageBillingApplyResult{}, nil
	}
	if j.Intent != nil {
		return nil, ErrUsageBillingRequestConflict
	}
	r.balance += j.ReservedAmount
	j.Status = MediaBillingFailed
	return &UsageBillingApplyResult{Applied: true}, nil
}
func (r *mediaJobMemoryRepo) CompleteMediaBillingJob(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.jobs[id].Status = MediaBillingDone
	return nil
}
func (r *mediaJobMemoryRepo) ListMediaBillingJobs(_ context.Context, limit int) ([]*MediaBillingJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var jobs []*MediaBillingJob
	for _, j := range r.jobs {
		if !j.AvailableAt.After(time.Now()) && (j.Status == MediaBillingSubmitted || j.Status == MediaBillingReady || j.Status == MediaBillingBilled) {
			j.AvailableAt = time.Now().Add(time.Minute)
			jobs = append(jobs, cloneMediaTestJob(j))
			if len(jobs) == limit {
				break
			}
		}
	}
	return jobs, nil
}
func (r *mediaJobMemoryRepo) RetryMediaBillingJob(_ context.Context, id string, delay time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.jobs[id]
	if job.Status == MediaBillingSubmitted || job.Status == MediaBillingReady || job.Status == MediaBillingBilled {
		job.AvailableAt = time.Now().Add(delay)
		job.Attempts++
	}
	return nil
}

func (r *mediaJobMemoryRepo) ReconcileMediaBillingJob(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.jobs[id]
	if job == nil {
		return ErrMediaBillingJobNotFound
	}
	if job.Kind == MediaBillingKindGrokVideo && job.Status == MediaBillingSubmitted && job.Intent == nil {
		job.Status = MediaBillingReconciliation
	}
	return nil
}

func (r *mediaJobMemoryRepo) AbandonMediaBillingJob(_ context.Context, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.jobs[id]
	if job == nil {
		return false, ErrMediaBillingJobNotFound
	}
	if job.Status == MediaBillingReady && job.Intent != nil {
		job.Attempts++
		job.AvailableAt = time.Now().Add(24 * time.Hour)
		return true, nil
	}
	return false, nil
}

type mediaUsageMemoryRepo struct {
	UsageLogRepository
	mu   sync.Mutex
	logs map[string]*UsageLog
}

type mediaAccountRepo struct {
	AccountRepository
	account *Account
}

func (r mediaAccountRepo) GetByID(context.Context, int64) (*Account, error) { return r.account, nil }

func (r *mediaUsageMemoryRepo) Create(_ context.Context, log *UsageLog) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logs == nil {
		r.logs = make(map[string]*UsageLog)
	}
	_, exists := r.logs[log.RequestID]
	copyLog := *log
	r.logs[log.RequestID] = &copyLog
	return !exists, nil
}

func newMediaBillingServiceTest(t *testing.T) (*OpenAIGatewayService, *mediaJobMemoryRepo, *OpenAIRecordUsageInput, GrokVideoPendingBilling) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	repo := &mediaJobMemoryRepo{balance: 100}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageBillingRepoStub{}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	// The usage fixture starts the ticket loop. Stop it before replacing the
	// configuration and dependencies for this deterministic recovery test.
	svc.StopOpenAICodexTicketHarvester()
	t.Cleanup(svc.CloseOpenAIWSPool)
	svc.cfg = cfg
	svc.billingService = NewBillingService(cfg, nil)
	svc.mediaBillingJobs = repo
	svc.usageLogRepo = &mediaUsageMemoryRepo{}
	group := &Group{ID: 17, Platform: PlatformGrok, Status: StatusActive, Hydrated: true, RateMultiplier: 2,
		VideoRateIndependent: true, VideoRateMultiplier: 3, VideoModelPrices: map[string]map[string]float64{VideoPriceFamilyGrokImagineVideo: {"720p": 0.2}}}
	key := &APIKey{ID: 71, UserID: 42, User: &User{ID: 42}, GroupID: &group.ID, Group: group}
	input := &OpenAIRecordUsageInput{Result: &OpenAIForwardResult{Model: "grok-imagine-video", BillingModel: "grok-imagine-video"},
		APIKey: key, User: key.User, Account: &Account{ID: 17001, Platform: PlatformGrok, Type: AccountTypeAPIKey}, PricingAt: time.Now()}
	pending := GrokVideoPendingBilling{GroupID: 17, BindingGroupID: 9, Model: "grok-imagine-video", BillingModel: "grok-imagine-video", VideoResolution: "720p", VideoDurationSeconds: 6, CreatedAt: time.Now().Format(time.RFC3339Nano)}
	return svc, repo, input, pending
}

func TestGrokVideoDurableBillingRecoversWithoutClientPolling(t *testing.T) {
	svc, repo, input, pending := newMediaBillingServiceTest(t)
	ctx := context.Background()
	job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
	require.NoError(t, err)
	require.InDelta(t, 3.6, job.ReservedAmount, 1e-8)
	require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_background", pending))
	// A separate gateway instance has only durable job data, as after a restart.
	upstream := &httpUpstreamRecorder{responses: []*http.Response{{StatusCode: http.StatusOK,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"status":"done","video":{"url":"https://vidgen.x.ai/test.mp4","duration":6}}`))}}}
	account := newOpenAIRejectedFieldTestAccount()
	account.ID = input.Account.ID
	account.Platform = PlatformGrok
	restarted := &OpenAIGatewayService{cfg: svc.cfg, mediaBillingJobs: repo, usageLogRepo: svc.usageLogRepo,
		accountRepo: mediaAccountRepo{account: account}, httpUpstream: upstream}
	job, err = repo.GetMediaBillingJob(ctx, 42, 71, "task_background")
	require.NoError(t, err)
	restarted.recoverMediaBillingJobs(ctx)
	require.Len(t, upstream.requests, 1, "background recovery must query the upstream without a client request")
	require.Equal(t, 1, repo.applied)
	require.InDelta(t, 96.4, repo.balance, 1e-8)
	stored, err := repo.GetMediaBillingJobByID(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, MediaBillingDone, stored.Status)
	require.Equal(t, int64(17), *stored.Intent.Usage.GroupID)
	require.Equal(t, "grok-video:task_background", stored.Intent.Command.RequestID)
	require.NoError(t, restarted.SettleGrokVideoBillingJob(ctx, job, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 6}))
	require.Equal(t, 1, repo.applied)
}

func TestGrokVideoDurableBillingFreezesPricesAndRetriesFailure(t *testing.T) {
	svc, repo, input, pending := newMediaBillingServiceTest(t)
	ctx := context.Background()
	job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
	require.NoError(t, err)
	require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_frozen", pending))
	input.APIKey.Group.VideoModelPrices[VideoPriceFamilyGrokImagineVideo]["720p"] = 0.001
	input.APIKey.Group.VideoRateMultiplier = 0.07
	job, err = repo.GetMediaBillingJob(ctx, 42, 71, "task_frozen")
	require.NoError(t, err)
	repo.applyErr = errors.New("ledger temporarily unavailable")
	require.Error(t, svc.SettleGrokVideoBillingJob(ctx, job, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 6}))
	stored, err := repo.GetMediaBillingJobByID(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, MediaBillingReady, stored.Status)
	require.InDelta(t, 3.6, stored.Intent.Command.BalanceCost, 1e-8)
	repo.applyErr = nil
	require.NoError(t, svc.settleMediaBillingJob(ctx, stored, nil))
	require.Equal(t, 1, repo.applied)
}

func TestGrokVideoDurableBillingRefundsKnownFailureOnce(t *testing.T) {
	svc, repo, input, pending := newMediaBillingServiceTest(t)
	job, err := svc.CreateGrokVideoBillingJob(context.Background(), input, pending)
	require.NoError(t, err)
	require.NoError(t, svc.FailGrokVideoBillingJob(context.Background(), job))
	require.NoError(t, svc.FailGrokVideoBillingJob(context.Background(), job))
	require.InDelta(t, 100, repo.balance, 1e-8)
}

func TestMediaBillingRecoveryDrainsMultipleReadyJobs(t *testing.T) {
	svc, repo, _, _ := newMediaBillingServiceTest(t)
	ctx := context.Background()
	for _, id := range []string{"image:first", "image:second"} {
		_, err := repo.CreateMediaBillingJob(ctx, &MediaBillingJob{
			ID: id, Kind: MediaBillingKindImage, Status: MediaBillingReady,
			Intent: &MediaBillingIntent{Command: UsageBillingCommand{RequestID: id, BalanceCost: 2}, Usage: UsageLog{RequestID: id}},
		})
		require.NoError(t, err)
	}
	svc.recoverMediaBillingJobs(ctx)
	require.Equal(t, 2, repo.applied)
	require.InDelta(t, 96, repo.balance, 1e-8)
	for _, id := range []string{"image:first", "image:second"} {
		job, err := repo.GetMediaBillingJobByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, job.Status)
	}
}

func TestGrokVideoDoesNotPublishBeforeBilling(t *testing.T) {
	body := []byte(`{"model":"grok-imagine-video"}`)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"status":"done","video":{"url":"https://vidgen.x.ai/test.mp4","duration":6}}`))}}}
	svc := newOpenAIRejectedFieldTestService(upstream)
	account := newOpenAIRejectedFieldTestAccount()
	account.Platform = PlatformGrok
	c := newOpenAIRejectedFieldTestContext(body)
	ctx := ContextWithGrokMediaBeforePublish(context.Background(), func(context.Context, *OpenAIForwardResult) error { return errors.New("billing failed") })
	_, err := svc.ForwardGrokMedia(ctx, c, account, GrokMediaEndpointVideoStatus, "task_order", nil, "")
	require.Error(t, err)
	require.False(t, c.Writer.Written())
	require.Equal(t, -1, c.Writer.Size())
}

func TestVideoUnitAmountsRoundOnlyAfterMultiplication(t *testing.T) {
	i := MediaBillingIntent{RawAmounts: [5]float64{0.000000015, 0, 0.000000015, 0, 0}}
	result := scaleVideoMediaIntent(i, 6, 6)
	require.Equal(t, 0.00000009, result.Command.BalanceCost)
	require.Equal(t, result.Command.BalanceCost, result.Usage.ActualCost)
}

type mediaNotificationUserRepo struct {
	UserRepository
	user *User
	err  error
}

func (r mediaNotificationUserRepo) GetByID(context.Context, int64) (*User, error) {
	return r.user, r.err
}

func TestMediaBillingNotificationsUseCurrentPreferencesAndFrozenRate(t *testing.T) {
	svc, _, _, _ := newMediaBillingServiceTest(t)
	notifications, _ := newBalanceNotifyServiceForTest()
	svc.balanceNotifyService = notifications
	user := &User{ID: 42, Email: "billing@example.test", Status: StatusActive, BalanceNotifyEnabled: true}
	account := &Account{ID: 17001, Type: AccountTypeAPIKey, Extra: map[string]any{
		"quota_notify_daily_enabled": true, "quota_notify_daily_threshold": 10.0,
	}}
	svc.userRepo, svc.accountRepo = mediaNotificationUserRepo{user: user}, mediaAccountRepo{account: account}
	rate := 2.0
	job := &MediaBillingJob{ID: "image:notification", GroupID: 17, Intent: &MediaBillingIntent{
		Command: UsageBillingCommand{UserID: 42, APIKeyID: 71, AccountID: 17001, AccountType: AccountTypeAPIKey},
		Usage:   UsageLog{ActualCost: 3, TotalCost: 4, AccountRateMultiplier: &rate},
	}}
	params := svc.mediaBillingPostUsageParams(context.Background(), job)
	require.True(t, notifications.canNotifyBalance(params.User), "a media charge must retain the user's notification opt-in")
	dims := buildQuotaDimsFromState(params.Account, &AccountQuotaState{DailyUsed: 95, DailyLimit: 100})
	require.True(t, dims[0].enabled)
	cost := params.Cost.TotalCost * params.AccountRateMultiplier
	require.Equal(t, 8.0, cost, "quota alerts use the frozen billing rate")
	require.True(t, crossedDownward(100-(dims[0].currentUsed-cost), 100-dims[0].currentUsed, 10))
	user.BalanceNotifyEnabled = false
	require.False(t, notifications.canNotifyBalance(svc.mediaBillingPostUsageParams(context.Background(), job).User))
	payload, err := json.Marshal(job.Intent)
	require.NoError(t, err)
	require.NotContains(t, string(payload), "billing@example.test", "notification lookup must not enrich the stored intent")
}

func TestMediaBillingNotificationLookupFailureDoesNotChangeCharge(t *testing.T) {
	svc, _, _, _ := newMediaBillingServiceTest(t)
	svc.balanceNotifyService, _ = newBalanceNotifyServiceForTest()
	svc.userRepo = mediaNotificationUserRepo{err: errors.New("temporary lookup failure")}
	job := &MediaBillingJob{ID: "image:notification-failure", Intent: &MediaBillingIntent{
		Command: UsageBillingCommand{UserID: 42}, Usage: UsageLog{ActualCost: 3},
	}}
	params := svc.mediaBillingPostUsageParams(context.Background(), job)
	require.Equal(t, 3.0, params.Cost.ActualCost)
	require.Equal(t, int64(42), params.User.ID)
	require.False(t, params.User.BalanceNotifyEnabled)
}

func TestGrokVideoDurableBilling_DurationTiersAndSeedanceSettlement(t *testing.T) {
	ctx := context.Background()

	t.Run("mixed per_second default plus exact duration_tier honors tier at reserve and settle", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		rate := 7.0
		perSecCNY := 0.35 // ¥0.35/s -> $0.05/s
		hailuoPricing := ChannelModelPricing{
			Platform:        PlatformOpenAI,
			Models:          []string{"hailuo-02"},
			BillingMode:     BillingModeVideo,
			PricingCurrency: PricingCurrencyCNY,
			CNYExchangeRate: &rate,
			PerRequestPrice: &perSecCNY,
			Intervals:       []PricingInterval{{TierLabel: "768p", PerRequestPrice: &perSecCNY, SortOrder: 0}},
			VideoPricing: &ChannelVideoPricing{
				Unit: ChannelVideoUnitPerSecond,
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "768p", DurationSeconds: 6, Price: 2.10 - 0.14, Unit: ChannelVideoUnitPerRequest}, // ¥1.96 -> $0.28 flat (vs 6*0.05 = $0.30)
				},
			},
		}
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = []ChannelModelPricing{hailuoPricing}
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "hailuo-02", BillingModel: "hailuo-02"}

		pending := GrokVideoPendingBilling{
			GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "hailuo-02", BillingModel: "hailuo-02",
			VideoResolution: "768p", VideoDurationSeconds: 6,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.InDelta(t, 0.28, job.ReservedAmount, 1e-8, "6s duration_tier ($0.28) must override 6*$0.05=$0.30")
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_hailuo_6s", pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_hailuo_6s")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 6}))
		require.InDelta(t, 100-0.28, repo.balance, 1e-8, "settlement at 6s must bill the exact frozen 6s tier")

		// A second job settling at 8s (no 8s tier) must fall back to 8 * $0.05 = $0.40.
		job2, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job2, "task_hailuo_8s", pending))
		stored2, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_hailuo_8s")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored2, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 8}))
		require.InDelta(t, 100-0.28-0.40, repo.balance, 1e-8, "settlement at non-tier 8s must scale per-second fallback")
	})

	t.Run("Seedance duration_tiers-only card accepts submission and settles actual upstream duration tier", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		rate := 7.0
		seedancePricing := ChannelModelPricing{
			Platform:        PlatformOpenAI,
			Models:          []string{"doubao-seedance-1-0-pro"},
			BillingMode:     BillingModeVideo,
			PricingCurrency: PricingCurrencyCNY,
			CNYExchangeRate: &rate,
			VideoPricing: &ChannelVideoPricing{
				Unit: ChannelVideoUnitPerRequest,
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "720p", DurationSeconds: 5, Price: 1.40, Unit: ChannelVideoUnitPerRequest},  // $0.20
					{Resolution: "720p", DurationSeconds: 10, Price: 2.80, Unit: ChannelVideoUnitPerRequest}, // $0.40
				},
			},
		}
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = []ChannelModelPricing{seedancePricing}
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "doubao-seedance-1-0-pro", BillingModel: "doubao-seedance-1-0-pro"}

		pending := GrokVideoPendingBilling{
			Provider: VideoProviderSeedance,
			GroupID:  input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "doubao-seedance-1-0-pro", BillingModel: "doubao-seedance-1-0-pro",
			VideoResolution: "720p", VideoDurationSeconds: 5,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err, "duration_tiers-only Seedance card must not be rejected because 1s probe is zero")
		require.InDelta(t, 0.20, job.ReservedAmount, 1e-8)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_seedance_10s", pending))

		// Upstream actually returned a 10s video instead of submitted 5s: must settle the frozen 10s tier ($0.40).
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_seedance_10s")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 10}))
		require.InDelta(t, 100-0.40, repo.balance, 1e-8, "settlement at 10s must bill frozen 10s tier ($0.40), not 5s ($0.20)")

		// Audit M3: unmatched 8s completion on a strict tier-only card when video
		// succeeded MUST NEVER refund via FailGrokVideoBillingJob; settle using the
		// nearest valid configured tier (10s = $0.40) and emit a structured Warn log.
		sink, cleanupLog := captureStructuredLog(t)
		defer cleanupLog()
		jobUnmatched, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, jobUnmatched, "task_seedance_8s_unmatched", pending))
		storedUnmatched, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_seedance_8s_unmatched")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, storedUnmatched, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 8}))
		settledJob, err := repo.GetMediaBillingJobByID(ctx, jobUnmatched.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, settledJob.Status, "completed video with unmatched strict tier must settle as MediaBillingDone, never refund")
		require.InDelta(t, 100-0.40-0.40, repo.balance, 1e-8, "unmatched 8s must settle at nearest valid tier (10s=$0.40)")
		require.True(t, sink.ContainsMessageAtLevel("media_billing.strict_duration_tier_unmatched_fallback", "warn"))
		// Idempotent repeat settlement must not double-charge.
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, settledJob, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 8}))
		require.InDelta(t, 100-0.40-0.40, repo.balance, 1e-8)
	})

	t.Run("explicitly free Seedance resolution tier passes admission and bills zero", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		zero := 0.0
		one := 1.0
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = []ChannelModelPricing{{
			Platform:        PlatformOpenAI,
			Models:          []string{"doubao-seedance-1-0-pro"},
			BillingMode:     BillingModeVideo,
			PricingCurrency: PricingCurrencyUSD,
			PerRequestPrice: &one,
			Intervals:       []PricingInterval{{TierLabel: "720p", PerRequestPrice: &zero, SortOrder: 0}},
			VideoPricing:    &ChannelVideoPricing{Unit: ChannelVideoUnitPerSecond},
		}}
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "doubao-seedance-1-0-pro", BillingModel: "doubao-seedance-1-0-pro"}
		pending := GrokVideoPendingBilling{
			Provider: VideoProviderSeedance, GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "doubao-seedance-1-0-pro", BillingModel: "doubao-seedance-1-0-pro",
			VideoResolution: "720p", VideoDurationSeconds: 5,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.Equal(t, 0.0, job.ReservedAmount)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_seedance_free_720p", pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_seedance_free_720p")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 5}))
		require.InDelta(t, 100.0, repo.balance, 1e-8)
	})

	t.Run("dense Grok duration tiers keep fallback probes within 15s bound and bill 2s fallback accurately", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		one := 1.0
		tiers := make([]ChannelVideoDurationTier, 0, 10)
		for _, d := range []int{1, 6, 8, 9, 10, 11, 12, 13, 14, 15} {
			tiers = append(tiers, ChannelVideoDurationTier{DurationSeconds: d, Price: 1.0, Unit: ChannelVideoUnitPerRequest})
		}
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = []ChannelModelPricing{{
			Platform:        PlatformOpenAI,
			Models:          []string{"kling-v2"},
			BillingMode:     BillingModeVideo,
			PricingCurrency: PricingCurrencyUSD,
			PerRequestPrice: &one,
			VideoPricing:    &ChannelVideoPricing{Unit: ChannelVideoUnitPerSecond, DurationTiers: tiers},
		}}
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "kling-v2", BillingModel: "kling-v2"}
		pending := GrokVideoPendingBilling{
			GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "kling-v2", BillingModel: "kling-v2",
			VideoResolution: "720p", VideoDurationSeconds: 6,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.InDelta(t, 1.0, job.ReservedAmount, 1e-8)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_dense_2s", pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_dense_2s")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 2}))
		require.InDelta(t, 100-2.0, repo.balance, 1e-8, "2s fallback must charge 2 * $1/s = $2, not clamped $1 tier")
	})

	t.Run("Seedance 60s group video override honors 60s provider ceiling instead of clamping to 15s", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		p720 := 0.10
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoPrice720P = &p720
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = nil
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "doubao-seedance-1-0-pro", BillingModel: "doubao-seedance-1-0-pro"}
		pending := GrokVideoPendingBilling{
			Provider: VideoProviderSeedance, GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "doubao-seedance-1-0-pro", BillingModel: "doubao-seedance-1-0-pro",
			VideoResolution: "720p", VideoDurationSeconds: 60,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		// Add a channel video card so AsyncVideoTokenBilled is false and group override runs.
		one := 0.20
		ch := Channel{
			ID: 55, Name: "seedance-ch", Status: StatusActive, GroupIDs: []int64{input.APIKey.Group.ID},
			ModelPricing: []ChannelModelPricing{{
				Platform: PlatformOpenAI, Models: []string{"doubao-seedance-1-0-pro"},
				BillingMode: BillingModeVideo, PerRequestPrice: &one,
			}},
		}
		chSvc := NewChannelService(&domesticPricingChannelRepoStub{
			channels:       []Channel{ch},
			groupPlatforms: map[int64]string{input.APIKey.Group.ID: PlatformOpenAI},
		}, nil, nil, nil, nil)
		svc.resolver = NewModelPricingResolver(chSvc, svc.billingService)
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.InDelta(t, 6.0, job.ReservedAmount, 1e-8, "60s Seedance group override at $0.10/s must reserve $6.00, not clamped $1.50")
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_seedance_60s_group", pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_seedance_60s_group")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 60}))
		require.InDelta(t, 100-6.0, repo.balance, 1e-8)
	})

	t.Run("free group VideoPrice720P=0 acts as valid fallback alongside channel duration tier", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		zero := 0.0
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoPrice720P = &zero
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = nil
		ch := Channel{
			ID: 56, Name: "kling-ch", Status: StatusActive, GroupIDs: []int64{input.APIKey.Group.ID},
			ModelPricing: []ChannelModelPricing{{
				Platform: PlatformOpenAI, Models: []string{"kling-v2"},
				BillingMode: BillingModeVideo,
				VideoPricing: &ChannelVideoPricing{
					Unit: ChannelVideoUnitPerRequest,
					DurationTiers: []ChannelVideoDurationTier{
						{Resolution: "720p", DurationSeconds: 6, Price: 2.0, Unit: ChannelVideoUnitPerRequest},
					},
				},
			}},
		}
		chSvc := NewChannelService(&domesticPricingChannelRepoStub{
			channels:       []Channel{ch},
			groupPlatforms: map[int64]string{input.APIKey.Group.ID: PlatformOpenAI},
		}, nil, nil, nil, nil)
		svc.resolver = NewModelPricingResolver(chSvc, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "kling-v2", BillingModel: "kling-v2"}
		pending := GrokVideoPendingBilling{
			GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "kling-v2", BillingModel: "kling-v2",
			VideoResolution: "720p", VideoDurationSeconds: 6,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.Equal(t, 0.0, job.ReservedAmount)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_free_group_8s", pending))
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_free_group_8s")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 8}))
		doneJob, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, doneJob.Status)
		require.InDelta(t, 100.0, repo.balance, 1e-8)
	})

	t.Run("shadowed group VideoPrice720P does not mask strict unmatched duration tier on group ModelPricing card", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		shadowed720 := 0.10
		p1080 := 0.50
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoPrice720P = &shadowed720
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = []ChannelModelPricing{{
			Platform: PlatformOpenAI, Models: []string{"kling-v2"},
			BillingMode: BillingModeVideo,
			Intervals:   []PricingInterval{{TierLabel: "1080p", PerRequestPrice: &p1080, SortOrder: 0}},
			VideoPricing: &ChannelVideoPricing{
				Unit: ChannelVideoUnitPerRequest,
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "720p", DurationSeconds: 6, Price: 2.0, Unit: ChannelVideoUnitPerRequest},
				},
			},
		}}
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "kling-v2", BillingModel: "kling-v2"}
		pending := GrokVideoPendingBilling{
			GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "kling-v2", BillingModel: "kling-v2",
			VideoResolution: "720p", VideoDurationSeconds: 6,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}
		job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.InDelta(t, 2.0, job.ReservedAmount, 1e-8)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_shadowed_group_8s", pending))
		// Audit M3: shadowed group VideoPrice720P stays ignored, and unmatched 8s on
		// a strict 6s-only card settles at the frozen/nearest 6s tier ($2.00) with a
		// Warn log instead of refunding a completed video to $0.
		sink, cleanupLog := captureStructuredLog(t)
		defer cleanupLog()
		stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_shadowed_group_8s")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 8}))
		settledJob, err := repo.GetMediaBillingJobByID(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, settledJob.Status)
		require.InDelta(t, 100.0-2.0, repo.balance, 1e-8)
		require.True(t, sink.ContainsMessageAtLevel("media_billing.strict_duration_tier_unmatched_fallback", "warn"))
	})
}
