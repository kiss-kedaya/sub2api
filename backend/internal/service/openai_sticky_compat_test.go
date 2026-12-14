package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestGetStickySessionAccountID_FallbackToLegacyKey(t *testing.T) {
	beforeFallbackTotal, beforeFallbackHit, _ := openAIStickyCompatStats()

	cache := &stubGatewayCache{
		sessionBindings: map[string]int64{
			"openai:legacy-hash": 42,
		},
	}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashReadOldFallback: true,
				},
			},
		},
	}

	ctx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	accountID, err := svc.getStickySessionAccountID(ctx, nil, "new-hash")
	require.NoError(t, err)
	require.Equal(t, int64(42), accountID)

	afterFallbackTotal, afterFallbackHit, _ := openAIStickyCompatStats()
	require.Equal(t, beforeFallbackTotal+1, afterFallbackTotal)
	require.Equal(t, beforeFallbackHit+1, afterFallbackHit)
}

func TestSetStickySessionAccountID_DualWriteOldEnabled(t *testing.T) {
	_, _, beforeDualWriteTotal := openAIStickyCompatStats()

	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashDualWriteOld: true,
				},
			},
		},
	}

	ctx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	err := svc.setStickySessionAccountID(ctx, nil, "new-hash", 9, openaiStickySessionTTL)
	require.NoError(t, err)
	require.Equal(t, int64(9), cache.sessionBindings["openai:new-hash"])
	require.Equal(t, int64(9), cache.sessionBindings["openai:legacy-hash"])

	_, _, afterDualWriteTotal := openAIStickyCompatStats()
	require.Equal(t, beforeDualWriteTotal+1, afterDualWriteTotal)
}

func TestSetStickySessionAccountID_DualWriteOldDisabled(t *testing.T) {
	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	svc := &OpenAIGatewayService{
		cache: cache,
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIWS: config.GatewayOpenAIWSConfig{
					SessionHashDualWriteOld: false,
				},
			},
		},
	}

	ctx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	err := svc.setStickySessionAccountID(ctx, nil, "new-hash", 9, openaiStickySessionTTL)
	require.NoError(t, err)
	require.Equal(t, int64(9), cache.sessionBindings["openai:new-hash"])
	_, exists := cache.sessionBindings["openai:legacy-hash"]
	require.False(t, exists)
}

func TestSnapshotOpenAICompatibilityFallbackMetrics(t *testing.T) {
	before := SnapshotOpenAICompatibilityFallbackMetrics()

	ctx := context.WithValue(context.Background(), ctxkey.ThinkingEnabled, true)
	_, _ = ThinkingEnabledFromContext(ctx)

	after := SnapshotOpenAICompatibilityFallbackMetrics()
	require.GreaterOrEqual(t, after.MetadataLegacyFallbackTotal, before.MetadataLegacyFallbackTotal+1)
	require.GreaterOrEqual(t, after.MetadataLegacyFallbackThinkingEnabledTotal, before.MetadataLegacyFallbackThinkingEnabledTotal+1)
}

func TestCopyOpenAILegacySessionHashContext(t *testing.T) {
	type unrelatedKey struct{}
	src := context.WithValue(withOpenAILegacySessionHash(context.Background(), "legacy-sha256"), unrelatedKey{}, "turn1-only")
	dst := context.Background()

	copied := CopyOpenAILegacySessionHashContext(dst, src)
	require.Equal(t, "legacy-sha256", openAILegacySessionHashFromContext(copied))
	require.Nil(t, copied.Value(unrelatedKey{}), "must not copy unrelated per-turn context values")
}

func TestCheckOpenAIWSHTTPBridgeStickyRebind(t *testing.T) {
	groupID := int64(109)
	accA := Account{
		ID: 34939, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 10,
		GroupIDs: []int64{groupID},
		Extra:    map[string]any{"openai_apikey_responses_websockets_v2_mode": OpenAIWSIngressModeHTTPBridge},
	}
	accB := Account{
		ID: 34749, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 10,
		GroupIDs: []int64{groupID},
		Extra:    map[string]any{"openai_apikey_responses_websockets_v2_mode": OpenAIWSIngressModeHTTPBridge},
	}
	accOtherGroup := Account{
		ID: 34799, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 10,
		GroupIDs: []int64{999},
		Extra:    map[string]any{"openai_apikey_responses_websockets_v2_mode": OpenAIWSIngressModeHTTPBridge},
	}
	accStatefulWS := Account{
		ID: 34888, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Concurrency: 10,
		GroupIDs: []int64{groupID},
		Extra:    map[string]any{"openai_apikey_responses_websockets_v2_mode": OpenAIWSIngressModePassthrough},
	}

	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = OpenAIWSIngressModeHTTPBridge

	cache := &stubGatewayCache{sessionBindings: map[string]int64{
		"openai:sess-1": accB.ID,
	}}
	svc := &OpenAIGatewayService{
		cfg:         cfg,
		cache:       cache,
		accountRepo: stubOpenAIAccountRepo{accounts: []Account{accA, accB, accOtherGroup, accStatefulWS}},
	}

	// Even if request-scoped prefetch snapshot still cached accA from turn 1,
	// live check must read accB from cache and trigger reconnect.
	ctx := withUpstreamAttempts(context.Background())
	setPrefetchedStickyAccount(ctx, groupID, "openai:sess-1", accA.ID)

	movedID, shouldReconnect := svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		ctx, &groupID, PlatformOpenAI, "sess-1", &accA, "gpt-5.4", nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityChatCompletions,
	)
	require.True(t, shouldReconnect)
	require.Equal(t, accB.ID, movedID)

	// Excluded target must not trigger reconnect bounce.
	_, shouldReconnect = svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		ctx, &groupID, PlatformOpenAI, "sess-1", &accA, "gpt-5.4",
		map[int64]struct{}{accB.ID: {}},
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityChatCompletions,
	)
	require.False(t, shouldReconnect)

	// Stateful upstream WS mode must never be disturbed.
	_, shouldReconnect = svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		ctx, &groupID, PlatformOpenAI, "sess-1", &accStatefulWS, "gpt-5.4", nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityChatCompletions,
	)
	require.False(t, shouldReconnect)

	// Sticky pointing to an account in another group must not trigger reconnect.
	cache.sessionBindings["openai:sess-1"] = accOtherGroup.ID
	_, shouldReconnect = svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		ctx, &groupID, PlatformOpenAI, "sess-1", &accA, "gpt-5.4", nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityChatCompletions,
	)
	require.False(t, shouldReconnect)

	// Same account stays connected without reconnect.
	cache.sessionBindings["openai:sess-1"] = accA.ID
	_, shouldReconnect = svc.CheckOpenAIWSHTTPBridgeStickyRebind(
		ctx, &groupID, PlatformOpenAI, "sess-1", &accA, "gpt-5.4", nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityChatCompletions,
	)
	require.False(t, shouldReconnect)
}
