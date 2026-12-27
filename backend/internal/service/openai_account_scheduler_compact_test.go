package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// TestOpenAIGatewayService_SelectAccountWithScheduler_CompactPrefersSupportedOverUnknown
// 验证 compact 调度时显式支持 (tier=2) 优先于未探测 (tier=1)。
func TestOpenAIGatewayService_SelectAccountWithScheduler_CompactPrefersSupportedOverUnknown(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(91001)
	accounts := []Account{
		{
			ID:          71001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra:       map[string]any{}, // unknown
		},
		{
			ID:          71002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra:       map[string]any{"openai_compact_supported": true}, // tier=2
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4",
		nil,
		OpenAIUpstreamTransportAny,
		true,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(71002), selection.Account.ID, "compact-supported account should win over unknown")
}

// TestOpenAIGatewayService_SelectAccountWithScheduler_CompactRejectsExplicitlyUnsupported
// 验证 force_off / 已探测不支持 (tier=0) 的账号不会被 compact 请求选中。
func TestOpenAIGatewayService_SelectAccountWithScheduler_CompactRejectsExplicitlyUnsupported(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(91002)
	accounts := []Account{
		{
			ID:          71010,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra:       map[string]any{"openai_compact_mode": OpenAICompactModeForceOff},
		},
		{
			ID:          71011,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra:       map[string]any{"openai_compact_supported": false},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4",
		nil,
		OpenAIUpstreamTransportAny,
		true,
	)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrNoAvailableCompactAccounts), "compact-only accounts should rejected explicitly unsupported and return compact error")
	require.Nil(t, selection)
}

func newOpenAICompactionSchedulerTestService(accounts []Account, advanced bool) *OpenAIGatewayService {
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	if advanced {
		svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
	}
	return svc
}

func selectOpenAICompactionSchedulerTestAccount(t *testing.T, svc *OpenAIGatewayService, groupID int64, requireCompact bool) (*AccountSelectionResult, error) {
	t.Helper()
	selection, _, err := svc.SelectAccountWithSchedulerForCapability(
		context.Background(),
		&groupID,
		"",
		"",
		"gpt-5.6-sol",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		requireCompact,
		false,
		false,
	)
	return selection, err
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionIgnoresLegacyCompactProbe(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy_scheduler", true: "advanced_scheduler"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			svc := newOpenAICompactionSchedulerTestService([]Account{{
				ID:          71012,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Extra: map[string]any{
					"openai_compact_supported":   false,
					"openai_responses_supported": true,
				},
			}}, advanced)

			selection, err := selectOpenAICompactionSchedulerTestAccount(t, svc, 91007, false)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, int64(71012), selection.Account.ID)
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionAllowsForceOff(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy_scheduler", true: "advanced_scheduler"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			svc := newOpenAICompactionSchedulerTestService([]Account{{
				ID:          71013,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Extra: map[string]any{
					"openai_compact_mode":        OpenAICompactModeForceOff,
					"openai_responses_supported": true,
				},
			}}, advanced)

			selection, err := selectOpenAICompactionSchedulerTestAccount(t, svc, 91008, false)
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, int64(71013), selection.Account.ID)
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionRequiresResponsesCapability(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy_scheduler", true: "advanced_scheduler"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			svc := newOpenAICompactionSchedulerTestService([]Account{{
				ID:          71014,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Concurrency: 1,
				Extra: map[string]any{
					"openai_compact_mode":        OpenAICompactModeForceOn,
					"openai_responses_supported": false,
				},
			}}, advanced)

			selection, err := selectOpenAICompactionSchedulerTestAccount(t, svc, 91009, false)
			require.ErrorIs(t, err, ErrNoAvailableAccounts)
			require.NotErrorIs(t, err, ErrNoAvailableCompactAccounts)
			require.NotContains(t, err.Error(), "/responses/compact")
			require.Nil(t, selection)
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_LegacyCompactionKeepsCompactEligibility(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy_scheduler", true: "advanced_scheduler"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			svc := newOpenAICompactionSchedulerTestService([]Account{
				{
					ID:          71015,
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Status:      StatusActive,
					Schedulable: true,
					Concurrency: 1,
					Extra: map[string]any{
						"openai_compact_supported":   false,
						"openai_responses_supported": true,
					},
				},
				{
					ID:          71016,
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Status:      StatusActive,
					Schedulable: true,
					Concurrency: 1,
					Extra: map[string]any{
						"openai_compact_mode":        OpenAICompactModeForceOff,
						"openai_responses_supported": true,
					},
				},
			}, advanced)

			selection, err := selectOpenAICompactionSchedulerTestAccount(t, svc, 91010, true)
			require.ErrorIs(t, err, ErrNoAvailableCompactAccounts)
			require.Contains(t, err.Error(), "/responses/compact")
			require.Nil(t, selection)
		})
	}
}

// TestOpenAIGatewayService_SelectAccountWithScheduler_CompactRequiresResponsesCapability
// prevents a confirmed Chat Completions-only API key from silently dropping the
// compaction trigger through the Responses-to-Chat fallback.
func TestOpenAIGatewayService_SelectAccountWithScheduler_CompactRequiresResponsesCapability(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(91005)
	accounts := []Account{{
		ID:          71050,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Extra: map[string]any{
			"openai_compact_supported":   true,
			"openai_responses_supported": false,
		},
	}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		true,
		false,
		false,
	)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrNoAvailableAccounts))
	require.Nil(t, selection)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_CompactSkipsChatOnlyAccount(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(91006)
	accounts := []Account{
		{
			ID:          71060,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			Extra: map[string]any{
				"openai_compact_supported":   true,
				"openai_responses_supported": false,
			},
		},
		{
			ID:          71061,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra: map[string]any{
				"openai_compact_supported":   true,
				"openai_responses_supported": true,
			},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.6-sol",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityResponses,
		true,
		false,
		false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(71061), selection.Account.ID)
}

// TestOpenAIGatewayService_SelectAccountWithScheduler_CompactFallsBackToUnknown
// 验证当没有"已知支持"账号时，compact 请求会回退到"未探测"账号。
func TestOpenAIGatewayService_SelectAccountWithScheduler_CompactFallsBackToUnknown(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(91003)
	accounts := []Account{
		{
			ID:          71020,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra:       map[string]any{"openai_compact_supported": false}, // tier=0
		},
		{
			ID:          71021,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Extra:       map[string]any{}, // unknown -> tier=1
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithScheduler(
		ctx,
		&groupID,
		"",
		"",
		"gpt-5.4",
		nil,
		OpenAIUpstreamTransportAny,
		true,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(71021), selection.Account.ID, "unknown account should be picked when no supported account available")
}

// TestOpenAIGatewayService_SelectAccountWithScheduler_CompactAllowsGrok verifies
// that OpenAI-compatible compact routing does not reject Grok accounts.
func TestOpenAIGatewayService_SelectAccountWithScheduler_CompactAllowsGrok(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(91004)
	accounts := []Account{
		{
			ID:          71030,
			Platform:    PlatformGrok,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			Credentials: map[string]any{
				"model_mapping": map[string]any{"grok-4.5": "grok-4.5"},
			},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, _, err := svc.SelectAccountWithSchedulerForCapability(
		ctx,
		&groupID,
		"",
		"",
		"grok-4.5",
		nil,
		OpenAIUpstreamTransportAny,
		OpenAIEndpointCapabilityChatCompletions,
		true,
		false,
		true,
		PlatformGrok,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, int64(71030), selection.Account.ID)
}

// TestOpenAICompactSupportTier 验证 tier 分类逻辑。
func TestOpenAICompactSupportTier(t *testing.T) {
	tests := []struct {
		name    string
		account *Account
		want    int
	}{
		{name: "nil", account: nil, want: 0},
		{name: "non openai", account: &Account{Platform: PlatformAnthropic}, want: 0},
		{name: "grok", account: &Account{Platform: PlatformGrok}, want: 2},
		{name: "openai unknown", account: &Account{Platform: PlatformOpenAI, Extra: map[string]any{}}, want: 1},
		{name: "openai supported", account: &Account{Platform: PlatformOpenAI, Extra: map[string]any{"openai_compact_supported": true}}, want: 2},
		{name: "openai unsupported", account: &Account{Platform: PlatformOpenAI, Extra: map[string]any{"openai_compact_supported": false}}, want: 0},
		{name: "force on", account: &Account{Platform: PlatformOpenAI, Extra: map[string]any{"openai_compact_mode": OpenAICompactModeForceOn}}, want: 2},
		{name: "force off overrides probe true", account: &Account{Platform: PlatformOpenAI, Extra: map[string]any{"openai_compact_mode": OpenAICompactModeForceOff, "openai_compact_supported": true}}, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := openAICompactSupportTier(tt.account); got != tt.want {
				t.Fatalf("openAICompactSupportTier(...) = %d, want %d", got, tt.want)
			}
		})
	}
}

func newNativeCompactionSchedulerModes(t *testing.T, accounts []Account, cache GatewayCache) []struct {
	name string
	svc  *OpenAIGatewayService
} {
	t.Helper()
	makeSvc := func(loadBatch, advanced bool) *OpenAIGatewayService {
		cfg := &config.Config{}
		cfg.Gateway.Scheduling.LoadBatchEnabled = loadBatch
		svc := &OpenAIGatewayService{
			accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
			cache:              cache,
			cfg:                cfg,
			concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
		}
		if advanced {
			svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
		}
		return svc
	}
	return []struct {
		name string
		svc  *OpenAIGatewayService
	}{
		{name: "legacy_no_load_batch", svc: makeSvc(false, false)},
		{name: "legacy_load_batch", svc: makeSvc(true, false)},
		{name: "advanced_scheduler", svc: makeSvc(true, true)},
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionV2ExcludesUnsupportedAndPrefersSupported(t *testing.T) {
	groupID := int64(109)
	accounts := []Account{
		{
			ID:          35078,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   false,
				"openai_responses_supported": true,
			},
		},
		{
			ID:          34763,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_responses_supported": true,
			},
		},
		{
			ID:          35073,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   true,
				"openai_responses_supported": true,
			},
		},
	}

	for _, mode := range newNativeCompactionSchedulerModes(t, accounts, &schedulerTestGatewayCache{}) {
		t.Run(mode.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()

			// Normal /v1/responses turn still allows priority-0 compact-unsupported account.
			normalSel, _, err := mode.svc.SelectAccountWithSchedulerForCapability(
				context.Background(),
				&groupID,
				"",
				"",
				"gpt-6.3-astra",
				map[int64]struct{}{34763: {}, 35073: {}},
				OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityResponses,
				false,
				false,
				false,
			)
			require.NoError(t, err)
			require.NotNil(t, normalSel)
			require.Equal(t, int64(35078), normalSel.Account.ID)

			// Native remote compaction v2 must skip compact_supported=false (prio 0)
			// and prefer confirmed compact_supported=true (tier 2) over unknown (tier 1).
			compactCtx := WithOpenAINativeCompactionRequired(context.Background())
			compactSel, _, err := mode.svc.SelectAccountWithSchedulerForCapability(
				compactCtx,
				&groupID,
				"",
				"",
				"gpt-6.3-astra",
				nil,
				OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityResponses,
				false,
				false,
				false,
			)
			require.NoError(t, err)
			require.NotNil(t, compactSel)
			require.Equal(t, int64(35073), compactSel.Account.ID)
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionV2EvictsStickyUnsupportedAccount(t *testing.T) {
	groupID := int64(109)
	const sessionHash = "codex-session-sticky-35078"
	const stickyKey = "openai:" + sessionHash

	accounts := []Account{
		{
			ID:          35078,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   false,
				"openai_responses_supported": true,
			},
		},
		{
			ID:          35073,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   true,
				"openai_responses_supported": true,
			},
		},
	}

	for _, mode := range []struct {
		name      string
		loadBatch bool
		advanced  bool
	}{
		{name: "legacy_no_load_batch", loadBatch: false, advanced: false},
		{name: "legacy_load_batch", loadBatch: true, advanced: false},
		{name: "advanced_scheduler", loadBatch: true, advanced: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			cache := &schedulerTestGatewayCache{
				sessionBindings: map[string]int64{stickyKey: 35078},
			}
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = mode.loadBatch
			svc := &OpenAIGatewayService{
				accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
				cache:              cache,
				cfg:                cfg,
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}
			if mode.advanced {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
			}

			compactCtx := WithOpenAINativeCompactionRequired(context.Background())
			sel, dec, err := svc.SelectAccountWithSchedulerForCapability(
				compactCtx,
				&groupID,
				"",
				sessionHash,
				"gpt-6.3-astra",
				nil,
				OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityResponses,
				false,
				false,
				false,
			)
			require.NoError(t, err)
			require.NotNil(t, sel)
			require.Equal(t, int64(35073), sel.Account.ID, "native compaction v2 must evict sticky compact-unsupported account")
			require.False(t, dec.StickySessionHit)
			require.Equal(t, int64(35073), cache.sessionBindings[stickyKey], "sticky binding should move to compact-capable account")

			// Profit-control sticky preservation must yield for tier-0 compact-unsupported
			// owners while keeping tier-2 supported owners pinned.
			require.True(t, svc.stickySessionShouldYieldToFailover(compactCtx, 35078))
			require.False(t, svc.stickySessionShouldYieldToFailover(compactCtx, 35073))
		})
	}
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionV2AllUnsupportedReturnsCompactError(t *testing.T) {
	groupID := int64(109)
	accounts := []Account{
		{
			ID:          72001,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 10,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   false,
				"openai_responses_supported": true,
			},
		},
		{
			ID:          72002,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 10,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_mode":        OpenAICompactModeForceOff,
				"openai_responses_supported": true,
			},
		},
	}

	for _, mode := range newNativeCompactionSchedulerModes(t, accounts, &schedulerTestGatewayCache{}) {
		t.Run(mode.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			sel, _, err := mode.svc.SelectAccountWithSchedulerForCapability(
				WithOpenAINativeCompactionRequired(context.Background()),
				&groupID,
				"",
				"",
				"gpt-6.3-astra",
				nil,
				OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityResponses,
				false,
				false,
				false,
			)
			require.ErrorIs(t, err, ErrNoAvailableCompactAccounts)
			require.Nil(t, sel)
		})
	}
}

func TestOpenAIGatewayService_CheckOpenAIWSHTTPBridgeStickyRebind_NativeCompactionSkipsUnsupported(t *testing.T) {
	groupID := int64(109)
	const sessionHash = "ws-bridge-compact-rebind"
	const stickyKey = "openai:" + sessionHash
	current := &Account{
		ID:          35073,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			"openai_compact_supported":   true,
			"openai_responses_supported": true,
		},
	}
	targetUnsupported := Account{
		ID:          35078,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Extra: map[string]any{
			"openai_compact_supported":   false,
			"openai_responses_supported": true,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = OpenAIWSIngressModeHTTPBridge
	svc := &OpenAIGatewayService{
		accountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{*current, targetUnsupported}},
		cache:       &schedulerTestGatewayCache{sessionBindings: map[string]int64{stickyKey: targetUnsupported.ID}},
		cfg:         cfg,
	}

	// Normal turn can rebind to targetUnsupported; native compaction turn must refuse.
	movedNormal, okNormal := svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		context.Background(),
		&groupID,
		PlatformOpenAI,
		sessionHash,
		current,
		"gpt-6.3-astra",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress,
		OpenAIEndpointCapabilityResponses,
	)
	require.True(t, okNormal)
	require.Equal(t, targetUnsupported.ID, movedNormal)

	movedCompact, okCompact := svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		WithOpenAINativeCompactionRequired(context.Background()),
		&groupID,
		PlatformOpenAI,
		sessionHash,
		current,
		"gpt-6.3-astra",
		nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress,
		OpenAIEndpointCapabilityResponses,
	)
	require.False(t, okCompact)
	require.Zero(t, movedCompact)
}

func TestOpenAIGatewayService_SelectAccountWithScheduler_NativeCompactionV2BypassesUnsupportedPreviousResponseID(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	ctx := context.Background()
	groupID := int64(109)
	accounts := []Account{
		{
			ID:          35078,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   false,
				"openai_responses_supported": true,
			},
		},
		{
			ID:          35073,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Extra: map[string]any{
				"openai_compact_supported":   true,
				"openai_responses_supported": true,
			},
		},
	}

	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy_scheduler", true: "advanced_scheduler"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = true
			svc := &OpenAIGatewayService{
				accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
				cache:              &schedulerTestGatewayCache{},
				cfg:                cfg,
				concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
			}
			if advanced {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
			}
			store := svc.getOpenAIWSStateStore()
			require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_native_v2_prev", 35078, time.Hour))

			sel, dec, err := svc.SelectAccountWithSchedulerForCapability(
				WithOpenAINativeCompactionRequired(ctx),
				&groupID,
				"resp_native_v2_prev",
				"",
				"gpt-6.3-astra",
				nil,
				OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityResponses,
				false,
				false,
				false,
			)
			require.NoError(t, err)
			require.NotNil(t, sel)
			require.Equal(t, int64(35073), sel.Account.ID)
			require.False(t, dec.StickyPreviousHit)

			// Preserve previous_response_id mapping for non-compaction turns.
			boundID, err := store.GetResponseAccount(ctx, groupID, "resp_native_v2_prev")
			require.NoError(t, err)
			require.Equal(t, int64(35078), boundID)
		})
	}
}

func TestOpenAIGatewayService_NativeCompactionV2DoesNotFilterNonOpenAIPlatform(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	groupID := int64(99)
	accounts := []Account{
		{
			ID:          35071,
			Platform:    PlatformDeepseek,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    0,
			GroupIDs:    []int64{groupID},
		},
	}

	compactCtx := WithOpenAINativeCompactionRequired(context.Background())
	for _, mode := range newNativeCompactionSchedulerModes(t, accounts, &schedulerTestGatewayCache{}) {
		t.Run(mode.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			sel, _, err := mode.svc.SelectAccountWithSchedulerForCapability(
				compactCtx,
				&groupID,
				"",
				"sess-ds-1",
				"deepseek-chat",
				nil,
				OpenAIUpstreamTransportAny,
				OpenAIEndpointCapabilityChatCompletions,
				false,
				false,
				false,
				PlatformDeepseek,
			)
			require.NoError(t, err)
			require.NotNil(t, sel)
			require.Equal(t, int64(35071), sel.Account.ID, "non-OpenAI platform must not be blocked by OpenAI compact capability tier")

			require.False(t, mode.svc.stickySessionShouldYieldToFailover(compactCtx, 35071))
		})
	}

	// Direct scheduler Select with RequireCompactCapability=true must also ignore
	// tier=0 previous_response_id even when context flag is absent.
	openaiGroup := int64(109)
	openaiAccounts := []Account{
		{
			ID:          35078,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    0,
			GroupIDs:    []int64{openaiGroup},
			Extra: map[string]any{
				"openai_compact_supported":   false,
				"openai_responses_supported": true,
			},
		},
		{
			ID:          35073,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 100,
			Priority:    1,
			GroupIDs:    []int64{openaiGroup},
			Extra: map[string]any{
				"openai_compact_supported":   true,
				"openai_responses_supported": true,
			},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: openaiAccounts},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	store := svc.getOpenAIWSStateStore()
	require.NoError(t, store.BindResponseAccount(context.Background(), openaiGroup, "resp_direct_select", 35078, time.Hour))
	sched := &defaultOpenAIAccountScheduler{service: svc, stats: newOpenAIAccountRuntimeStats()}
	sel, dec, err := sched.Select(context.Background(), OpenAIAccountScheduleRequest{
		GroupID:                  &openaiGroup,
		Platform:                 PlatformOpenAI,
		PreviousResponseID:       "resp_direct_select",
		RequestedModel:           "gpt-6.3-astra",
		RequiredTransport:        OpenAIUpstreamTransportAny,
		RequiredCapability:       OpenAIEndpointCapabilityResponses,
		RequireCompactCapability: true,
	})
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.Equal(t, int64(35073), sel.Account.ID)
	require.False(t, dec.StickyPreviousHit)
}
