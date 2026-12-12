//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestDiagnoseModelAvailabilityForPlatform_NoModel_AlwaysAvailable(t *testing.T) {
	repo := &mockAccountRepoForPlatform{accounts: nil, accountsByID: map[int64]*Account{}}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool, "empty model must return HasAccountsInPool=true so caller stays on 503")
	require.True(t, diag.HasModelSupport, "empty model must return HasModelSupport=true so caller stays on 503")
}

func TestDiagnoseModelAvailabilityForPlatform_EmptyPlatform_AlwaysAvailable(t *testing.T) {
	repo := &mockAccountRepoForPlatform{accounts: nil, accountsByID: map[int64]*Account{}}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", "")

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "empty platform must fall back to {true,true} so caller stays on 503")
}

func TestDiagnoseModelAvailabilityForPlatform_NilReceiver(t *testing.T) {
	var svc *GatewayService

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport)
}

func TestDiagnoseModelAvailabilityForPlatform_NoAccountsInPool(t *testing.T) {
	repo := &mockAccountRepoForPlatform{accounts: nil, accountsByID: map[int64]*Account{}}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", PlatformOpenAI)

	require.False(t, diag.HasAccountsInPool)
	require.False(t, diag.HasModelSupport, "no accounts means no support; caller stays on 503 (empty-pool branch)")
}

func TestDiagnoseModelAvailabilityForPlatform_ExplicitMappingMatches(t *testing.T) {
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"gpt-5.1-codex-mini": "gpt-5.1-codex-mini"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport)
}

func TestDiagnoseModelAvailabilityForPlatform_EmptyMappingAllowsAll(t *testing.T) {
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true /* no ModelMapping = allow all */},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasModelSupport, "empty model_mapping must be treated as 'allow all' (Account.IsModelSupported semantics)")
}

func TestDiagnoseModelAvailabilityForPlatform_WildcardMappingMatches(t *testing.T) {
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"*": "gpt-5"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasModelSupport, "wildcard mapping must classify the request as 'serviceable'")
}

func TestDiagnoseModelAvailabilityForPlatform_NoMatchingModel_ReturnsNotFoundSignal(t *testing.T) {
	groupID := int64(42)
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				AccountGroups: []AccountGroup{
					{GroupID: groupID},
				},
				Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5": "gpt-5"}},
			},
			{
				ID:          2,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				AccountGroups: []AccountGroup{
					{GroupID: groupID},
				},
				Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5-mini": "gpt-5-mini"}},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool, "group has OpenAI accounts")
	require.False(t, diag.HasModelSupport, "no account mapping admits the requested model — handler should return 404")
}

func TestDiagnoseModelAvailabilityForPlatform_RateLimitedSupportingAccountRemainsConfigured(t *testing.T) {
	groupID := int64(42)
	cooldownUntil := time.Now().Add(time.Hour)
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:                     1,
				Platform:               PlatformAnthropic,
				Status:                 StatusActive,
				Schedulable:            true,
				RateLimitResetAt:       &cooldownUntil,
				OverloadUntil:          &cooldownUntil,
				TempUnschedulableUntil: &cooldownUntil,
				AccountGroups:          []AccountGroup{{GroupID: groupID}},
				Credentials: map[string]any{
					"model_mapping": map[string]any{"claude-opus-4-8": "claude-opus-4-8"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	require.False(t, repo.accounts[0].IsSchedulable(), "test account must be excluded from normal scheduling while cooling down")
	svc := &GatewayService{
		accountRepo:       repo,
		cfg:               testConfig(),
		schedulerSnapshot: &SchedulerSnapshotService{}, // diagnosis must bypass the transient-only snapshot
	}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4-8", PlatformAnthropic)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "a configured model remains supported while every matching account is temporarily cooling down")
}

func TestOpenAIDiagnoseModelAvailabilityForPlatform_RateLimitedSupportingAccountRemainsConfigured(t *testing.T) {
	groupID := int64(43)
	cooldownUntil := time.Now().Add(time.Hour)
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:                     2,
				Platform:               PlatformOpenAI,
				Status:                 StatusActive,
				Schedulable:            true,
				RateLimitResetAt:       &cooldownUntil,
				OverloadUntil:          &cooldownUntil,
				TempUnschedulableUntil: &cooldownUntil,
				AccountGroups:          []AccountGroup{{GroupID: groupID}},
				Credentials: map[string]any{
					"model_mapping": map[string]any{"claude-opus-4-8": "claude-opus-4-8"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	require.False(t, repo.accounts[0].IsSchedulable(), "test account must be excluded from normal scheduling while cooling down")
	svc := &OpenAIGatewayService{
		accountRepo:       repo,
		cfg:               testConfig(),
		schedulerSnapshot: &SchedulerSnapshotService{}, // diagnosis must bypass the transient-only snapshot
	}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4-8", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "OpenAI-compatible diagnosis must keep transiently limited supporting accounts in the configured pool")
}

func TestDiagnoseModelAvailabilityForPlatform_WrongPlatformFiltersOut(t *testing.T) {
	// Group has only Anthropic accounts; user routes to OpenAI gateway.
	// Diagnosis must NOT see Anthropic accounts (listSchedulableAccounts filters
	// by platform), so HasAccountsInPool is false and the caller stays on 503.
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformAnthropic,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4-5": "claude-sonnet-4-5"}},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", PlatformOpenAI)

	require.False(t, diag.HasAccountsInPool, "OpenAI route must not see Anthropic accounts in pool")
	require.False(t, diag.HasModelSupport)
}

type bucketSnapshotCacheStub struct {
	SchedulerCache
	snapshots map[SchedulerBucket][]*Account
}

func (c *bucketSnapshotCacheStub) GetSnapshot(_ context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	if c == nil {
		return nil, false, nil
	}
	accounts, ok := c.snapshots[bucket]
	if !ok {
		return nil, false, nil
	}
	return accounts, true, nil
}

func TestOpenAIDiagnoseModelAvailability_SnapshotOnlyRetainsTempUnschedulableAccount(t *testing.T) {
	groupID := int64(43)
	cooldownUntil := time.Now().Add(time.Minute)
	otherActive := &Account{
		ID:          30772,
		Platform:    PlatformOpenAI,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-6.2-astra": "gpt-6.2-astra"},
		},
	}
	coolingSupporting := &Account{
		ID:                     34749,
		Platform:               PlatformOpenAI,
		Status:                 StatusActive,
		Schedulable:            true,
		TempUnschedulableUntil: &cooldownUntil,
		RateLimitResetAt:       &cooldownUntil,
		OverloadUntil:          &cooldownUntil,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"gpt-6.2-astra": "gpt-6.2-astra",
				"gpt-6.3-astra": "gpt-6.3-astra",
			},
		},
	}
	require.False(t, coolingSupporting.IsSchedulable(), "cooling account must be excluded from active scheduling")

	bucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	cache := &bucketSnapshotCacheStub{
		snapshots: map[SchedulerBucket][]*Account{
			bucket: {otherActive, coolingSupporting},
		},
	}
	snapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	svc := &OpenAIGatewayService{
		cfg:               testConfig(),
		schedulerSnapshot: snapshot,
	}

	ctx := WithSchedulerSnapshotOnly(context.Background())

	// Normal scheduling must still exclude the cooling account.
	schedulable, _, err := snapshot.ListSchedulableAccountsSnapshot(ctx, &groupID, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, schedulable, 1)
	require.Equal(t, int64(30772), schedulable[0].ID)

	// Diagnosis must retain the persistently configured cooling account so the
	// handler emits 503/429 instead of a bogus 404 model_not_found.
	diag := svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, "gpt-6.3-astra", PlatformOpenAI)
	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "snapshot-only diagnosis must retain transiently unschedulable supporting account")

	// For a genuinely unsupported model, AvailableModels still advertises
	// configured models from cooling accounts rather than hiding them.
	missingDiag := svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, "gpt-9.9-nonexistent", PlatformOpenAI)
	require.True(t, missingDiag.HasAccountsInPool)
	require.False(t, missingDiag.HasModelSupport)
	require.Equal(t, []string{"gpt-6.2-astra", "gpt-6.3-astra"}, missingDiag.AvailableModels)

	// Unnormalized OpenAI-compatible platform input resolves the same bucket.
	normDiag := svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, "gpt-6.3-astra", " ")
	require.True(t, normDiag.HasAccountsInPool)
	require.True(t, normDiag.HasModelSupport)
}

func TestOpenAIDiagnoseModelAvailability_SnapshotOnlyExcludesDisabledOrNonSchedulableAccount(t *testing.T) {
	groupID := int64(43)
	activeOther := &Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-6.2-astra": "gpt-6.2-astra"},
		},
	}
	disabledSupporting := &Account{
		ID:          2,
		Platform:    PlatformOpenAI,
		Status:      StatusDisabled,
		Schedulable: true,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"},
		},
	}
	unschedulableSupporting := &Account{
		ID:          3,
		Platform:    PlatformOpenAI,
		Status:      StatusActive,
		Schedulable: false,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"},
		},
	}
	bucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	cache := &bucketSnapshotCacheStub{
		snapshots: map[SchedulerBucket][]*Account{
			bucket: {activeOther, disabledSupporting, unschedulableSupporting},
		},
	}
	snapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	svc := &OpenAIGatewayService{
		cfg:               testConfig(),
		schedulerSnapshot: snapshot,
	}

	diag := svc.DiagnoseModelAvailabilityForPlatform(WithSchedulerSnapshotOnly(context.Background()), &groupID, "gpt-6.3-astra", PlatformOpenAI)
	require.True(t, diag.HasAccountsInPool)
	require.False(t, diag.HasModelSupport, "permanently disabled or schedulable=false accounts must not suppress 404")
	require.Equal(t, []string{"gpt-6.2-astra"}, diag.AvailableModels)
}

func TestGatewayDiagnoseModelAvailability_SnapshotOnlyRetainsCoolingAndHonorsContextPredicate(t *testing.T) {
	groupID := int64(53)
	cooldownUntil := time.Now().Add(time.Minute)
	otherActive := &Account{
		ID:          10,
		Platform:    PlatformAnthropic,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"claude-haiku-4-5": "claude-haiku-4-5"},
		},
	}
	coolingSupporting := &Account{
		ID:                     11,
		Platform:               PlatformAnthropic,
		Status:                 StatusActive,
		Schedulable:            true,
		TempUnschedulableUntil: &cooldownUntil,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"claude-opus-4-6": "claude-opus-4-6"},
		},
	}
	bucket := SchedulerBucket{GroupID: groupID, Platform: PlatformAnthropic, Mode: SchedulerModeMixed}
	cache := &bucketSnapshotCacheStub{
		snapshots: map[SchedulerBucket][]*Account{
			bucket: {otherActive, coolingSupporting},
		},
	}
	snapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	svc := &GatewayService{
		cfg:               testConfig(),
		schedulerSnapshot: snapshot,
	}

	diag := svc.DiagnoseModelAvailabilityForPlatform(WithSchedulerSnapshotOnly(context.Background()), &groupID, "claude-opus-4-6", PlatformAnthropic)
	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "GatewayService snapshot-only diagnosis must retain cooling supporting accounts")

	// Cold snapshot miss stays conservative (503) rather than flipping to 404.
	coldGroup := int64(999)
	coldDiag := svc.DiagnoseModelAvailabilityForPlatform(WithSchedulerSnapshotOnly(context.Background()), &coldGroup, "claude-opus-4-6", PlatformAnthropic)
	require.True(t, coldDiag.HasAccountsInPool)
	require.True(t, coldDiag.HasModelSupport)

	// Thinking-mode context predicate parity on mixed Antigravity account:
	// mapping only admits non-thinking claude-sonnet-4-5, so thinking=false
	// matches while thinking=true reports unsupported.
	antigravityGroup := int64(54)
	mixedAntigravity := &Account{
		ID:          12,
		Platform:    PlatformAntigravity,
		Status:      StatusActive,
		Schedulable: true,
		Extra:       map[string]any{"mixed_scheduling": true},
		Credentials: map[string]any{
			"model_mapping": map[string]any{"claude-sonnet-4-5": "claude-sonnet-4-5"},
		},
	}
	cache.snapshots[SchedulerBucket{GroupID: antigravityGroup, Platform: PlatformAnthropic, Mode: SchedulerModeMixed}] = []*Account{mixedAntigravity}

	noThinkingCtx := WithSchedulerSnapshotOnly(context.WithValue(context.Background(), ctxkey.ThinkingEnabled, false))
	noThinkingDiag := svc.DiagnoseModelAvailabilityForPlatform(noThinkingCtx, &antigravityGroup, "claude-sonnet-4-5", PlatformAnthropic)
	require.True(t, noThinkingDiag.HasAccountsInPool)
	require.True(t, noThinkingDiag.HasModelSupport)

	thinkingCtx := WithSchedulerSnapshotOnly(context.WithValue(context.Background(), ctxkey.ThinkingEnabled, true))
	thinkingDiag := svc.DiagnoseModelAvailabilityForPlatform(thinkingCtx, &antigravityGroup, "claude-sonnet-4-5", PlatformAnthropic)
	require.True(t, thinkingDiag.HasAccountsInPool)
	require.False(t, thinkingDiag.HasModelSupport, "snapshot-only diagnosis must honor isModelConfiguredByAccountWithContext for thinking mode")
}

func TestDiagnoseModelAvailability_SnapshotOnlyIgnoresRuntimeModelPause(t *testing.T) {
	cooldownUntil := time.Now().Add(time.Minute)

	// OpenAI: sole supporting account has both a global local_reasoning_model_pauses
	// entry for gpt-6.3-astra and an active cooldown. Scheduling must reject it
	// via IsModelSupported, while diagnosis must still report HasModelSupport=true
	// so the gateway emits 503 instead of 404 model_not_found.
	openAIGroup := int64(43)
	pausedOpenAI := &Account{
		ID:                     34749,
		Platform:               PlatformOpenAI,
		Status:                 StatusActive,
		Schedulable:            true,
		TempUnschedulableUntil: &cooldownUntil,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"},
		},
		Extra: map[string]any{
			LocalQualityModelPausesKey: map[string]any{
				"plan-1": map[string]any{
					"model":    "gpt-6.3-astra",
					"group_id": float64(0),
				},
			},
		},
	}
	require.False(t, pausedOpenAI.IsModelSupported("gpt-6.3-astra"), "scheduling must remain pause-aware")
	require.True(t, pausedOpenAI.isModelConfigured("gpt-6.3-astra"), "configured support check must ignore runtime model pauses")

	anthropicGroup := int64(53)
	pausedAnthropic := &Account{
		ID:                     34750,
		Platform:               PlatformAnthropic,
		Status:                 StatusActive,
		Schedulable:            true,
		TempUnschedulableUntil: &cooldownUntil,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"claude-opus-4-6": "claude-opus-4-6"},
		},
		Extra: map[string]any{
			LocalQualityModelPausesKey: map[string]any{
				"plan-2": map[string]any{
					"model":    "claude-opus-4-6",
					"group_id": float64(0),
				},
			},
		},
	}
	require.False(t, pausedAnthropic.IsModelSupported("claude-opus-4-6"), "Anthropic scheduling must remain pause-aware")

	cache := &bucketSnapshotCacheStub{
		snapshots: map[SchedulerBucket][]*Account{
			{GroupID: openAIGroup, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}:      {pausedOpenAI},
			{GroupID: anthropicGroup, Platform: PlatformAnthropic, Mode: SchedulerModeMixed}: {pausedAnthropic},
		},
	}
	snapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	ctx := WithSchedulerSnapshotOnly(context.Background())

	openAISvc := &OpenAIGatewayService{cfg: testConfig(), schedulerSnapshot: snapshot}
	openAIDiag := openAISvc.DiagnoseModelAvailabilityForPlatform(ctx, &openAIGroup, "gpt-6.3-astra", PlatformOpenAI)
	require.True(t, openAIDiag.HasAccountsInPool)
	require.True(t, openAIDiag.HasModelSupport, "OpenAI diagnosis must not turn runtime model pauses into 404")

	gatewaySvc := &GatewayService{cfg: testConfig(), schedulerSnapshot: snapshot}
	anthropicDiag := gatewaySvc.DiagnoseModelAvailabilityForPlatform(ctx, &anthropicGroup, "claude-opus-4-6", PlatformAnthropic)
	require.True(t, anthropicDiag.HasAccountsInPool)
	require.True(t, anthropicDiag.HasModelSupport, "Anthropic diagnosis must not turn runtime model pauses into 404")
}
