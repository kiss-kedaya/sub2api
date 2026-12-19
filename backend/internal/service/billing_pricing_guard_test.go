//go:build unit

package service

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type pricingGuardSettingRepoStub struct {
	values map[string]string
	gets   int
	getCnt atomic.Int64
	onGet  func()
}

func (s *pricingGuardSettingRepoStub) Get(_ context.Context, key string) (*Setting, error) {
	v, ok := s.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}
func (s *pricingGuardSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	s.gets++
	s.getCnt.Add(1)
	if s.onGet != nil {
		s.onGet()
	}
	v, ok := s.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}
func (s *pricingGuardSettingRepoStub) Set(_ context.Context, key, value string) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[key] = value
	return nil
}
func (s *pricingGuardSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (s *pricingGuardSettingRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		if s.values == nil {
			s.values = map[string]string{}
		}
		s.values[k] = v
	}
	return nil
}
func (s *pricingGuardSettingRepoStub) GetAll(_ context.Context) (map[string]string, error) {
	out := make(map[string]string, len(s.values))
	for k, v := range s.values {
		out[k] = v
	}
	return out, nil
}
func (s *pricingGuardSettingRepoStub) Delete(_ context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func TestSettingService_BillingPricingGuardSettings_CacheAndSimpleMode(t *testing.T) {
	ctx := context.Background()
	repo := &pricingGuardSettingRepoStub{
		values: map[string]string{
			SettingKeyBillingPricingGuardSettings: `{"mode":"reject","fallback_policy":"strict","free_models":["free-*"],"group_overrides":{"10":{"mode":"allow_warn","fallback_policy":"mapping_chain"}}}`,
		},
	}

	svc := NewSettingService(repo, &config.Config{})
	got1 := svc.GetBillingPricingGuardSettings(ctx)
	require.Equal(t, BillingPricingGuardModeReject, got1.Mode)
	require.Equal(t, BillingFallbackPolicyStrict, got1.FallbackPolicy)
	require.Equal(t, []string{"free-*"}, got1.FreeModels)
	require.Equal(t, 1, repo.gets)

	// Cached within 5s TTL -> 0 additional DB hits.
	got2 := svc.GetBillingPricingGuardSettings(ctx)
	require.Equal(t, got1, got2)
	require.Equal(t, 1, repo.gets)

	mode10, fb10 := got2.EffectiveForGroup(10)
	require.Equal(t, BillingPricingGuardModeAllowWarn, mode10)
	require.Equal(t, BillingFallbackPolicyMappingChain, fb10)

	// RunModeSimple always returns legacy defaults without hitting DB.
	simpleSvc := NewSettingService(repo, &config.Config{RunMode: config.RunModeSimple})
	simpleGot := simpleSvc.GetBillingPricingGuardSettings(ctx)
	require.Equal(t, BillingPricingGuardModeLegacy, simpleGot.Mode)
	require.Equal(t, BillingFallbackPolicyDefault, simpleGot.FallbackPolicy)
	require.Equal(t, 1, repo.gets)
}

func TestPreRequestPricingGuard_ExplicitFreeVsMissingPriceAndSafetyGates(t *testing.T) {
	ctx := context.Background()
	repo := &pricingGuardSettingRepoStub{
		values: map[string]string{
			SettingKeyBillingPricingGuardSettings: `{"mode":"reject","fallback_policy":"default","free_models":["demo-free-*"],"group_overrides":{"102":{"mode":"allow_warn"},"103":{"mode":"legacy"}}}`,
		},
	}
	settingSvc := NewSettingService(repo, &config.Config{})
	ch := Channel{
		ID:                 5,
		Name:               "guard-test-ch",
		Status:             StatusActive,
		BillingModelSource: BillingModelSourceChannelMapped,
		GroupIDs:           []int64{101, 102, 103, 104},
		ModelPricing: []ChannelModelPricing{
			{
				Platform:    PlatformOpenAI,
				Models:      []string{"explicit-zero-model"},
				BillingMode: BillingModeToken,
				InputPrice:  floatPtrUnit(0),
				OutputPrice: floatPtrUnit(0),
			},
			{
				Platform:    PlatformOpenAI,
				Models:      []string{"broken-per-req"},
				BillingMode: BillingModePerRequest,
				// PerRequestPrice == nil and 0 intervals -> mode_mismatch
			},
			{
				Platform:    PlatformOpenAI,
				Models:      []string{"empty-token-card-1038"},
				BillingMode: BillingModeToken,
				// NULL prices + 0 intervals + not in LiteLLM -> mode_mismatch
			},
			{
				Platform:    PlatformOpenAI,
				Models:      []string{"tiered-image-only-1k"},
				BillingMode: BillingModeImage,
				Intervals: []PricingInterval{
					{TierLabel: "1K", PerRequestPrice: floatPtrUnit(0.04)},
				},
			},
		},
	}
	deps, billingSvc := newResolverTestDeps(t, []Channel{ch}, map[int64]string{
		101: PlatformOpenAI,
		102: PlatformOpenAI,
		103: PlatformOpenAI,
		104: PlatformOpenAI,
	})

	gid101 := int64(101)
	gid102 := int64(102)
	gid103 := int64(103)
	gid104 := int64(104)
	paidKey := &APIKey{ID: 1, GroupID: &gid101, Group: &Group{ID: 101, Platform: PlatformOpenAI, RateMultiplier: 1.0}}
	warnKey := &APIKey{ID: 2, GroupID: &gid102, Group: &Group{ID: 102, Platform: PlatformOpenAI, RateMultiplier: 1.0}}
	legacyKey := &APIKey{ID: 3, GroupID: &gid103, Group: &Group{ID: 103, Platform: PlatformOpenAI, RateMultiplier: 1.0}}
	zeroMultKey := &APIKey{ID: 4, GroupID: &gid104, Group: &Group{ID: 104, Platform: PlatformOpenAI, RateMultiplier: 0.0}}
	subKey := &APIKey{ID: 5, GroupID: &gid101, Group: &Group{ID: 101, Platform: PlatformOpenAI, RateMultiplier: 1.0, SubscriptionType: SubscriptionTypeSubscription}}
	sub := &UserSubscription{ID: 88, GroupID: 101}
	acctNoMap := &Account{ID: 50, Platform: PlatformOpenAI}
	acctMapsToPriced := &Account{
		ID:       51,
		Platform: PlatformOpenAI,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"completely-unknown-model": "gpt-5.4"},
		},
	}

	eval := func(key *APIKey, s *UserSubscription, mapping ChannelMappingResult, acct *Account, model string, kind BillingRequestKind, sizeTier string) PreRequestPricingGuardDecision {
		return EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
			APIKey:          key,
			Subscription:    s,
			Mapping:         mapping,
			Account:         acct,
			RequestedModel:  model,
			RequestKind:     kind,
			SizeTier:        sizeTier,
			Protocol:        PlatformOpenAI,
			SettingService:  settingSvc,
			ChannelService:  deps.ChannelService,
			BillingService:  billingSvc,
			PricingResolver: deps.PricingResolver,
		})
	}

	// 1. Explicit $0 channel pricing -> explicit_free, NEVER rejected!
	dZero := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "explicit-zero-model"}, acctNoMap, "explicit-zero-model", BillingRequestKindToken, "")
	require.True(t, dZero.Allow)
	require.False(t, dZero.Reject)
	require.Equal(t, PricingStatusExplicitFree, dZero.Resolution.PricingStatus)
	require.True(t, dZero.Resolution.ExplicitFree)

	// 2. rate_multiplier == 0 -> explicit_free, NEVER rejected!
	dMult0 := eval(zeroMultKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, acctNoMap, "completely-unknown-model", BillingRequestKindToken, "")
	require.True(t, dMult0.Allow)
	require.Equal(t, PricingStatusExplicitFree, dMult0.Resolution.PricingStatus)

	// 3. free_models allowlist -> explicit_free, NEVER rejected!
	dFreeList := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "demo-free-v1"}, acctNoMap, "demo-free-v1", BillingRequestKindToken, "")
	require.True(t, dFreeList.Allow)
	require.Equal(t, PricingStatusExplicitFree, dFreeList.Resolution.PricingStatus)

	// 4. Subscription group -> NEVER rejected!
	dSub := eval(subKey, sub, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, acctNoMap, "completely-unknown-model", BillingRequestKindToken, "")
	require.True(t, dSub.Allow)
	require.Equal(t, "subscription_covered", dSub.Reason)

	// 5. Group override legacy -> O(1) no-op
	dLegacy := eval(legacyKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, acctNoMap, "completely-unknown-model", BillingRequestKindToken, "")
	require.True(t, dLegacy.Allow)
	require.Equal(t, "legacy_noop", dLegacy.Action)

	// 6. Group override allow_warn -> allows + returns allow_warn
	dWarn := eval(warnKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, acctNoMap, "completely-unknown-model", BillingRequestKindToken, "")
	require.True(t, dWarn.Allow)
	require.False(t, dWarn.Reject)
	require.Equal(t, "allow_warn", dWarn.Action)

	// 7. Pre-selection deferral when fallback != strict: MUST NOT reject pre-selection if selected account maps to a priced model!
	dPre := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, nil, "completely-unknown-model", BillingRequestKindToken, "")
	require.True(t, dPre.Allow)
	require.True(t, dPre.DeferToPostSelection)
	require.False(t, dPre.Reject)

	// Post-selection with account mapping to priced gpt-5.4 -> ALLOWED!
	dPostMapped := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, acctMapsToPriced, "completely-unknown-model", BillingRequestKindToken, "")
	require.True(t, dPostMapped.Allow)
	require.False(t, dPostMapped.Reject)
	require.Equal(t, "gpt-5.4", dPostMapped.Resolution.BillingModel)
	require.True(t, dPostMapped.Resolution.FallbackApplied)

	// Post-selection with account that does NOT map -> REJECTED!
	dPostUnmapped := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"}, acctNoMap, "completely-unknown-model", BillingRequestKindToken, "")
	require.False(t, dPostUnmapped.Allow)
	require.True(t, dPostUnmapped.Reject)
	require.Equal(t, "reject", dPostUnmapped.Action)

	// 8. Mode mismatch (per_request without price/tiers) & empty token card (prod ch#36 #1038) -> mode_mismatch + rejected post-selection!
	dPerReq := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "broken-per-req"}, acctNoMap, "broken-per-req", BillingRequestKindPerRequest, "")
	require.True(t, dPerReq.Reject)
	require.Equal(t, PricingStatusModeMismatch, dPerReq.Resolution.PricingStatus)

	dEmptyCard := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "empty-token-card-1038"}, acctNoMap, "empty-token-card-1038", BillingRequestKindToken, "")
	require.True(t, dEmptyCard.Reject)
	require.Equal(t, PricingStatusModeMismatch, dEmptyCard.Resolution.PricingStatus)

	// 9. Image missing specific size tier (only 1K configured, requesting 4K) -> incomplete_tier!
	dImgMissingTier := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "tiered-image-only-1k"}, acctNoMap, "tiered-image-only-1k", BillingRequestKindImage, "4K")
	require.True(t, dImgMissingTier.Reject)
	require.Equal(t, PricingStatusIncompleteTier, dImgMissingTier.Resolution.PricingStatus)

	// 10. Runtime-resolved: response_model with priced baseline + video/audio/search with valid rule -> NEVER rejected!
	dResp := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceResponse, MappedModel: "gpt-5.4"}, acctNoMap, "gpt-5.4", BillingRequestKindToken, "")
	require.True(t, dResp.Allow)
	require.Equal(t, PricingStatusRuntimeResolved, dResp.Resolution.PricingStatus)

	dVideo := eval(paidKey, nil, ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "grok-imagine-video"}, acctNoMap, "grok-imagine-video", BillingRequestKindVideo, "")
	require.True(t, dVideo.Allow)
	require.Equal(t, PricingStatusRuntimeResolved, dVideo.Resolution.PricingStatus)

	// 11. Degraded pricing catalog -> fail-open (NEVER rejects)!
	ps := NewPricingService(&config.Config{}, nil)
	ps.SetCatalogDegraded(true)
	degradedBilling := NewBillingService(&config.Config{}, ps)
	degradedResolver := NewModelPricingResolver(deps.ChannelService, degradedBilling)
	dDegraded := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey:          paidKey,
		Mapping:         ChannelMappingResult{BillingModelSource: BillingModelSourceChannelMapped, MappedModel: "completely-unknown-model"},
		Account:         acctNoMap,
		RequestedModel:  "completely-unknown-model",
		RequestKind:     BillingRequestKindToken,
		Protocol:        PlatformOpenAI,
		SettingService:  settingSvc,
		ChannelService:  deps.ChannelService,
		BillingService:  degradedBilling,
		PricingResolver: degradedResolver,
	})
	require.True(t, dDegraded.Allow)
	require.False(t, dDegraded.Reject)
	require.Equal(t, "pricing_catalog_degraded", dDegraded.Reason)
}

func TestComputeBillingPricingDiagFlags_AndNonRegression(t *testing.T) {
	// Missing price stamps DiagFlagPricingMissing (1024)
	fMiss := ComputeBillingPricingDiagFlags(BillingModelResolutionResult{PricingStatus: PricingStatusMissingPrice}, ErrModelPricingUnavailable, false)
	require.Equal(t, DiagFlagPricingMissing, fMiss)

	// Explicit free stamps DiagFlagExplicitFree (512)
	fFree := ComputeBillingPricingDiagFlags(BillingModelResolutionResult{PricingStatus: PricingStatusExplicitFree, ExplicitFree: true}, nil, false)
	require.Equal(t, DiagFlagExplicitFree, fFree)

	// Fallback stamps DiagFlagBillingFallback (2048)
	fFb := ComputeBillingPricingDiagFlags(BillingModelResolutionResult{PricingStatus: PricingStatusOK, FallbackApplied: true}, nil, false)
	require.Equal(t, DiagFlagBillingFallback, fFb)

	// Mode mismatch / incomplete tier stamps DiagFlagPricingIncomplete (4096)
	fInc := ComputeBillingPricingDiagFlags(BillingModelResolutionResult{PricingStatus: PricingStatusIncompleteTier}, nil, false)
	require.Equal(t, DiagFlagPricingIncomplete, fInc)

	// Non-regression: DiagFlagZeroOutputWaived (2) and RequestTypeClaudeRefusal (6) / RequestTypeUpstreamZeroOutput (7)
	// remain preserved alongside extra pricing flags.
	ul := &UsageLog{RequestType: RequestTypeClaudeRefusal}
	populateUsageLogDiagnosticMetadata(usageLogDiagMetadataInput{
		UsageLog:       ul,
		Decision:       zeroOutputWaiveDecision{WaiveUser: true},
		ClaudeRefusal:  true,
		ExtraDiagFlags: DiagFlagBillingFallback,
	})
	require.Equal(t, RequestTypeClaudeRefusal, ul.RequestType)
	require.NotZero(t, ul.DiagFlags&DiagFlagZeroOutputWaived)
	require.NotZero(t, ul.DiagFlags&DiagFlagPolicyRefusal)
	require.NotZero(t, ul.DiagFlags&DiagFlagBillingFallback)
}

type zeroCostSummaryOpsRepoStub struct {
	OpsRepository
	snapshot     *BillingAnomalySnapshot
	summaryCalls int
	lastGroupID  *int64
	summaryItems []BillingZeroCostSummaryItem
	createdEvent *OpsAlertEvent
}

func (s *zeroCostSummaryOpsRepoStub) ListAlertRules(context.Context) ([]*OpsAlertRule, error) {
	return []*OpsAlertRule{{
		ID:            9,
		Name:          "Zero Cost Spike",
		Enabled:       true,
		Severity:      "P0",
		MetricType:    OpsMetricBillingZeroCostRequestsDelta,
		Operator:      ">",
		Threshold:     10,
		WindowMinutes: 5,
	}}, nil
}
func (s *zeroCostSummaryOpsRepoStub) GetLatestSystemMetrics(context.Context, int) (*OpsSystemMetricsSnapshot, error) {
	return nil, nil
}
func (s *zeroCostSummaryOpsRepoStub) GetBillingAnomalySnapshot(context.Context, time.Time, time.Time) (*BillingAnomalySnapshot, error) {
	return s.snapshot, nil
}
func (s *zeroCostSummaryOpsRepoStub) GetActiveAlertEvent(context.Context, int64) (*OpsAlertEvent, error) {
	return nil, nil
}
func (s *zeroCostSummaryOpsRepoStub) GetLatestAlertEvent(context.Context, int64) (*OpsAlertEvent, error) {
	return nil, nil
}
func (s *zeroCostSummaryOpsRepoStub) CreateAlertEvent(_ context.Context, ev *OpsAlertEvent) (*OpsAlertEvent, error) {
	cp := *ev
	cp.ID = 100
	s.createdEvent = &cp
	return &cp, nil
}
func (s *zeroCostSummaryOpsRepoStub) UpsertJobHeartbeat(context.Context, *OpsUpsertJobHeartbeatInput) error {
	return nil
}
func (s *zeroCostSummaryOpsRepoStub) GetTopZeroCostModels(_ context.Context, _, _ time.Time, groupID *int64, limit int) ([]BillingZeroCostSummaryItem, error) {
	s.summaryCalls++
	s.lastGroupID = groupID
	if limit > len(s.summaryItems) {
		return s.summaryItems, nil
	}
	return s.summaryItems[:limit], nil
}

func TestOpsAlertEvaluator_TopZeroCostSummaryOnlyQueriesWhenFiring(t *testing.T) {
	// 1. Healthy tick (delta = 0 <= 10): MUST NOT call GetTopZeroCostModels!
	healthyRepo := &zeroCostSummaryOpsRepoStub{
		snapshot: &BillingAnomalySnapshot{
			MeteredRequests:                1000,
			ZeroCostRequests:               0,
			PreviousWindowZeroCostRequests: 0,
		},
		summaryItems: []BillingZeroCostSummaryItem{{Model: "mystery-model", GroupID: 12, Count: 42}},
	}
	evalHealthy := &OpsAlertEvaluatorService{
		opsRepo:       healthyRepo,
		ruleStates:    map[int64]*opsAlertRuleState{},
		metricDetails: map[int64]string{},
	}
	evalHealthy.evaluateOnce(time.Minute)
	require.Equal(t, 0, healthyRepo.summaryCalls, "healthy ticks must never query GetTopZeroCostModels")
	require.Nil(t, healthyRepo.createdEvent)

	// 2. Firing tick (delta = 50 > 10): MUST call GetTopZeroCostModels once and include top_unpriced detail!
	firingRepo := &zeroCostSummaryOpsRepoStub{
		snapshot: &BillingAnomalySnapshot{
			MeteredRequests:                1000,
			ZeroCostRequests:               50,
			PreviousWindowZeroCostRequests: 0,
		},
		summaryItems: []BillingZeroCostSummaryItem{
			{Model: "mystery-model", GroupID: 12, Count: 35},
			{Model: "empty-card-model", GroupID: 36, Count: 15},
		},
	}
	evalFiring := &OpsAlertEvaluatorService{
		opsRepo:       firingRepo,
		ruleStates:    map[int64]*opsAlertRuleState{},
		metricDetails: map[int64]string{},
	}
	evalFiring.evaluateOnce(time.Minute)
	require.Equal(t, 1, firingRepo.summaryCalls, "firing tick must enrich alert with bounded top-3 summary")
	require.NotNil(t, firingRepo.createdEvent)
	require.Contains(t, firingRepo.createdEvent.Description, "top_unpriced=mystery-model(group=12):35, empty-card-model(group=36):15")
}

// C2 regression: catalogDegraded clears on 200 download and successful hash-match sync.
type c2PricingRemoteStub struct {
	hash string
	data []byte
	err  error
}

func (c *c2PricingRemoteStub) FetchPricingJSON(context.Context, string) ([]byte, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.data, nil
}
func (c *c2PricingRemoteStub) FetchHashText(context.Context, string) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	return c.hash, nil
}

func TestPricingService_CatalogDegradedRecoveryOn200AndHashMatch(t *testing.T) {
	dir := t.TempDir()
	validJSON := []byte(`{"gpt-5.4":{"input_cost_per_token":0.000002,"output_cost_per_token":0.00001}}`)
	remote := &c2PricingRemoteStub{hash: "abc12345hash", data: validJSON}
	cfg := &config.Config{
		Pricing: config.PricingConfig{
			DataDir:   dir,
			RemoteURL: "https://example.com/pricing.json",
			HashURL:   "https://example.com/pricing.sha256",
		},
	}
	ps := NewPricingService(cfg, remote)

	// 1. Degraded -> 200 download succeeds -> catalogDegraded MUST clear!
	ps.SetCatalogDegraded(true)
	require.True(t, ps.IsCatalogDegraded())
	require.NoError(t, ps.downloadPricingDataWithCondition(false))
	require.False(t, ps.IsCatalogDegraded(), "200 download with non-empty catalog must clear catalogDegraded")

	// 2. Degraded again -> hash matches existing loaded catalog -> syncWithRemote MUST clear!
	ps.SetCatalogDegraded(true)
	require.True(t, ps.IsCatalogDegraded())
	require.NoError(t, ps.syncWithRemote())
	require.False(t, ps.IsCatalogDegraded(), "successful remote hash-match must clear catalogDegraded when pricingData non-empty")
}

// M1 + M3 regressions: multi-group Key Routes deferral & real user/subsite effective rate multiplier.
func TestPreRequestPricingGuard_MultiGroupDeferralAndEffectiveUserRate(t *testing.T) {
	ctx := context.Background()
	settingSvc := NewSettingService(&pricingGuardSettingRepoStub{}, &config.Config{})
	settingSvc.publishBillingPricingGuardSettings(BillingPricingGuardSettings{
		Mode:           BillingPricingGuardModeLegacy,
		FallbackPolicy: BillingFallbackPolicyStrict,
		GroupOverrides: map[int64]BillingPricingGuardGroupOverride{
			10: {Mode: BillingPricingGuardModeReject, FallbackPolicy: BillingFallbackPolicyStrict},
			20: {Mode: BillingPricingGuardModeLegacy},
		},
	})
	deps, billingSvc := newResolverTestDeps(t, nil, nil)

	gReject := &Group{ID: 10, Platform: PlatformOpenAI, RateMultiplier: 1.0}
	gLegacy := &Group{ID: 20, Platform: PlatformOpenAI, RateMultiplier: 1.0}
	gLegacy2 := &Group{ID: 30, Platform: PlatformOpenAI, RateMultiplier: 1.0}
	gZero := &Group{ID: 10, Platform: PlatformOpenAI, RateMultiplier: 0.0}
	acct := &Account{ID: 1, Platform: PlatformOpenAI}

	// M1a: Multi-group key starting on reject+strict group 10 with candidate group 20 MUST defer pre-selection!
	keyA := &APIKey{ID: 1, GroupID: &gReject.ID, Group: gReject, RouteGroupIDs: []int64{10, 20}}
	dA := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: keyA, Mapping: ChannelMappingResult{MappedModel: "unpriced-m1"},
		RequestedModel: "unpriced-m1", Protocol: PlatformOpenAI,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dA.Allow)
	require.True(t, dA.DeferToPostSelection)
	require.False(t, dA.Reject)

	// M1b: Multi-group key starting on legacy group 20 with reject candidate group 10 MUST STILL defer pre-selection!
	keyB := &APIKey{ID: 2, GroupID: &gLegacy.ID, Group: gLegacy, RouteGroupIDs: []int64{20, 10}}
	dB := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: keyB, Mapping: ChannelMappingResult{MappedModel: "unpriced-m1"},
		RequestedModel: "unpriced-m1", Protocol: PlatformOpenAI,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dB.Allow)
	require.True(t, dB.DeferToPostSelection)

	// M1c: Multi-group key where ALL candidate groups are legacy -> fast O(1) legacy_noop (no defer).
	keyAllLegacy := &APIKey{ID: 3, GroupID: &gLegacy.ID, Group: gLegacy, RouteGroupIDs: []int64{20, 30}}
	dAllLegacy := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: keyAllLegacy, Mapping: ChannelMappingResult{MappedModel: "unpriced-m1"},
		RequestedModel: "unpriced-m1", Protocol: PlatformOpenAI,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.Equal(t, "legacy_noop", dAllLegacy.Action)
	require.False(t, dAllLegacy.DeferToPostSelection)

	// M3a: User custom 0x rate overrides paid group 1.0x -> explicit_free, NEVER rejected!
	zeroRate := 0.0
	dUserFree := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey:  &APIKey{ID: 4, GroupID: &gReject.ID, Group: gReject},
		Account: acct, Mapping: ChannelMappingResult{MappedModel: "unpriced-m3"},
		RequestedModel: "unpriced-m3", Protocol: PlatformOpenAI, RateMultiplier: &zeroRate,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dUserFree.Allow)
	require.False(t, dUserFree.Reject)
	require.Equal(t, PricingStatusExplicitFree, dUserFree.Resolution.PricingStatus)

	// M3b: User custom 1.5x rate overrides 0x group -> NOT explicit_free, rejected on unpriced model!
	posRate := 1.5
	dUserPaid := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey:  &APIKey{ID: 5, GroupID: &gZero.ID, Group: gZero},
		Account: acct, Mapping: ChannelMappingResult{MappedModel: "unpriced-m3"},
		RequestedModel: "unpriced-m3", Protocol: PlatformOpenAI, RateMultiplier: &posRate,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dUserPaid.Reject)
	require.Equal(t, PricingStatusMissingPrice, dUserPaid.Resolution.PricingStatus)
	_ = gLegacy2
}

// M4 regression: LogBillingPricingMissing clamps model <= 256B and saturates without flushing active windows.
func TestLogBillingPricingMissing_ClampAndNoFlushOnSaturation(t *testing.T) {
	pricingMissingLogMu.Lock()
	orig := pricingMissingLogEntries
	pricingMissingLogEntries = make(map[pricingMissingLogKey]int64)
	pricingMissingLogMu.Unlock()
	t.Cleanup(func() {
		pricingMissingLogMu.Lock()
		pricingMissingLogEntries = orig
		pricingMissingLogMu.Unlock()
	})

	longModel := "m" + string(make([]byte, 400))
	clamped := clampBillingLogModel(longModel)
	require.LessOrEqual(t, len(clamped), billingPricingMissingLogMaxModelBytes)

	// Pre-populate 2048 active entries including a legitimate key.
	now := time.Now().UnixNano()
	legitKey := pricingMissingLogKey{groupID: 7, model: "legit-model"}
	pricingMissingLogMu.Lock()
	pricingMissingLogEntries[legitKey] = now
	for i := 1; i < billingPricingMissingLogMaxKeys; i++ {
		pricingMissingLogEntries[pricingMissingLogKey{groupID: 99, model: "spam-" + time.Duration(i).String()}] = now
	}
	pricingMissingLogMu.Unlock()

	// Triggering a 2049th random model MUST saturate without wiping legitKey!
	LogBillingPricingMissing("test", 99, 1, 1, "attacker-overflow-2049", PricingStatusMissingPrice, "")

	pricingMissingLogMu.Lock()
	_, legitStillPresent := pricingMissingLogEntries[legitKey]
	sizeAfterOverflow := len(pricingMissingLogEntries)
	pricingMissingLogMu.Unlock()

	require.True(t, legitStillPresent, "active throttle window must NOT be flushed on cap saturation")
	require.Equal(t, billingPricingMissingLogMaxKeys, sizeAfterOverflow)
}

func TestSettingService_BillingPricingGuardSettings_SingleflightCoalescesConcurrentRefresh(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once

	repo := &pricingGuardSettingRepoStub{
		values: map[string]string{
			SettingKeyBillingPricingGuardSettings: `{"mode":"allow_warn","fallback_policy":"mapping_chain"}`,
		},
		onGet: func() {
			startOnce.Do(func() { close(started) })
			<-release
		},
	}

	svc := NewSettingService(repo, &config.Config{})
	const callers = 16
	results := make([]BillingPricingGuardSettings, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = svc.GetBillingPricingGuardSettings(context.Background())
		}(i)
	}

	<-started
	// Give sibling goroutines time to join the in-flight singleflight call.
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	require.Equal(t, int64(1), repo.getCnt.Load(), "concurrent TTL-expired reads must coalesce into a single DB query")
	for i := 0; i < callers; i++ {
		require.Equal(t, BillingPricingGuardModeAllowWarn, results[i].Mode)
		require.Equal(t, BillingFallbackPolicyMappingChain, results[i].FallbackPolicy)
	}
}

func TestSettingService_BillingPricingGuardSettings_CancelledCallerUnblocksWhileRefreshFinishes(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once

	repo := &pricingGuardSettingRepoStub{
		values: map[string]string{
			SettingKeyBillingPricingGuardSettings: `{"mode":"reject","fallback_policy":"strict"}`,
		},
		onGet: func() {
			startOnce.Do(func() { close(started) })
			<-release
		},
	}

	svc := NewSettingService(repo, &config.Config{})
	bgDone := make(chan BillingPricingGuardSettings, 1)
	go func() {
		bgDone <- svc.GetBillingPricingGuardSettings(context.Background())
	}()
	<-started

	// A caller whose context is cancelled must stop waiting without cancelling the shared DB refresh.
	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	gotCancelled := svc.GetBillingPricingGuardSettings(shortCtx)
	require.Equal(t, BillingPricingGuardModeLegacy, gotCancelled.Mode)

	close(release)
	gotLive := <-bgDone
	require.Equal(t, BillingPricingGuardModeReject, gotLive.Mode)
	require.Equal(t, BillingFallbackPolicyStrict, gotLive.FallbackPolicy)
	require.Equal(t, int64(1), repo.getCnt.Load())
}

func TestPreRequestPricingGuard_DefaultMappedModelFallback(t *testing.T) {
	ctx := context.Background()
	settingSvc := NewSettingService(&pricingGuardSettingRepoStub{}, &config.Config{})
	settingSvc.publishBillingPricingGuardSettings(BillingPricingGuardSettings{
		Mode:           BillingPricingGuardModeReject,
		FallbackPolicy: BillingFallbackPolicyStrict,
	})
	deps, billingSvc := newResolverTestDeps(t, nil, nil)
	group := &Group{ID: 10, Platform: PlatformOpenAI, RateMultiplier: 1.0}
	key := &APIKey{ID: 1, GroupID: &group.ID, Group: group}
	noChannelMapping := ChannelMappingResult{Mapped: false, MappedModel: "unpriced-alias", BillingModelSource: BillingModelSourceChannelMapped}

	// Pre-selection: defaultMappedModel ("gpt-5.4", priced) resolves instead of unpriced alias.
	dPre := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: key, Mapping: noChannelMapping, RequestedModel: "unpriced-alias",
		DefaultMappedModel: "gpt-5.4", Protocol: PlatformOpenAI,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dPre.Allow)
	require.False(t, dPre.Reject)
	require.True(t, dPre.DeferToPostSelection, "pre-selection default must be re-checked after account selection")
	require.Equal(t, "gpt-5.4", dPre.Resolution.BillingModel)

	// Post-selection with account having no mapping: defaultMappedModel still applies.
	dNoAcctMap := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: key, Account: &Account{ID: 1, Platform: PlatformOpenAI}, Mapping: noChannelMapping,
		RequestedModel: "unpriced-alias", DefaultMappedModel: "gpt-5.4", Protocol: PlatformOpenAI,
		SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dNoAcctMap.Allow)
	require.False(t, dNoAcctMap.Reject)
	require.False(t, dNoAcctMap.DeferToPostSelection)

	// Post-selection account mapping to an unpriced model must reject for both
	// channel_mapped and empty (no channel association) billing sources.
	for _, source := range []string{BillingModelSourceChannelMapped, ""} {
		mapping := ChannelMappingResult{Mapped: false, MappedModel: "unpriced-alias", BillingModelSource: source}
		dAcctMapUnpriced := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
			APIKey: key,
			Account: &Account{
				ID: 2, Platform: PlatformOpenAI,
				Credentials: map[string]any{"model_mapping": map[string]any{"unpriced-alias": "still-unpriced"}},
			},
			Mapping: mapping, RequestedModel: "unpriced-alias", DefaultMappedModel: "gpt-5.4",
			Protocol: PlatformOpenAI, SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
		})
		require.True(t, dAcctMapUnpriced.Reject, "source=%q", source)
		require.Equal(t, "still-unpriced", dAcctMapUnpriced.Resolution.BillingModel, "source=%q", source)

		// Matching account mapping to a priced model still resolves as priced.
		dAcctMapPriced := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
			APIKey: key,
			Account: &Account{
				ID: 4, Platform: PlatformOpenAI,
				Credentials: map[string]any{"model_mapping": map[string]any{"unpriced-alias": "gpt-5.4"}},
			},
			Mapping: mapping, RequestedModel: "unpriced-alias", DefaultMappedModel: "gpt-5.4",
			Protocol: PlatformOpenAI, SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
		})
		require.True(t, dAcctMapPriced.Allow, "source=%q", source)
		require.False(t, dAcctMapPriced.Reject, "source=%q", source)

		// Passthrough filter matching reqModel keeps the requested model for billing.
		dPassthroughDefaultSource := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
			APIKey: key,
			Account: &Account{
				ID: 5, Platform: PlatformOpenAI,
				Credentials: map[string]any{"model_mapping": map[string]any{"unpriced-alias": "gpt-5.4"}},
				Extra:       map[string]any{"openai_passthrough": true, "openai_passthrough_model_filter": true},
			},
			Mapping: mapping, RequestedModel: "unpriced-alias", DefaultMappedModel: "gpt-5.4",
			Protocol: PlatformOpenAI, SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
		})
		require.True(t, dPassthroughDefaultSource.Reject, "source=%q", source)
		require.Equal(t, "unpriced-alias", dPassthroughDefaultSource.Resolution.BillingModel, "source=%q", source)
	}

	// Post-selection with upstream billing source: account mapping takes precedence over defaultMappedModel.
	upstreamMapping := ChannelMappingResult{Mapped: false, MappedModel: "unpriced-alias", BillingModelSource: BillingModelSourceUpstream}
	dAcctMapWins := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: key,
		Account: &Account{
			ID: 2, Platform: PlatformOpenAI,
			Credentials: map[string]any{"model_mapping": map[string]any{"unpriced-alias": "still-unpriced"}},
		},
		Mapping: upstreamMapping, RequestedModel: "unpriced-alias", DefaultMappedModel: "gpt-5.4",
		Protocol: PlatformOpenAI, SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dAcctMapWins.Reject)

	// Post-selection with passthrough model filter matching reqModel: reqModel wins over defaultMappedModel.
	dPassthrough := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: key,
		Account: &Account{
			ID: 3, Platform: PlatformOpenAI,
			Credentials: map[string]any{"model_mapping": map[string]any{"unpriced-alias": "gpt-5.4"}},
			Extra:       map[string]any{"openai_passthrough": true, "openai_passthrough_model_filter": true},
		},
		Mapping: upstreamMapping, RequestedModel: "unpriced-alias", DefaultMappedModel: "gpt-5.4",
		Protocol: PlatformOpenAI, SettingService: settingSvc, BillingService: billingSvc, PricingResolver: deps.PricingResolver,
	})
	require.True(t, dPassthrough.Reject)
}

func TestNewOpenAIUpstreamFailoverError_ModelMissingDoesNotOverrideFinancialError(t *testing.T) {
	body := []byte(`{"error":{"code":"model_not_found","message":"insufficient_quota: credit balance is too low"}}`)
	require.True(t, IsUpstreamFinancialError(http.StatusBadRequest, body))
	fe := newOpenAIUpstreamFailoverError(http.StatusBadRequest, nil, body, "", false)
	require.NotEqual(t, GatewayFailureStageRequestCompatibility, fe.Stage)
	require.NotEqual(t, GatewayFailureScopeRequest, fe.Scope)
}
