package service

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type casTestGatewayCache struct {
	stubGatewayCache
	mu         sync.Mutex
	casCalls   int
	casBound   int
	casRefused int
}

func (c *casTestGatewayCache) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionBindings == nil {
		return 0, ErrStickySessionNotFound
	}
	id, ok := c.sessionBindings[sessionHash]
	if !ok || id <= 0 {
		return 0, ErrStickySessionNotFound
	}
	return id, nil
}

func (c *casTestGatewayCache) SetSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionBindings == nil {
		c.sessionBindings = make(map[string]int64)
	}
	c.sessionBindings[sessionHash] = accountID
	return nil
}

func (c *casTestGatewayCache) DeleteSessionAccountID(ctx context.Context, groupID int64, sessionHash string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sessionBindings, sessionHash)
	return nil
}

func (c *casTestGatewayCache) CompareAndBindSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, replaceableAccountIDs []int64, ttl time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.casCalls++
	if c.sessionBindings == nil {
		c.sessionBindings = make(map[string]int64)
	}
	cur := c.sessionBindings[sessionHash]
	if cur == 0 || cur == accountID || slices.Contains(replaceableAccountIDs, cur) {
		c.sessionBindings[sessionHash] = accountID
		c.casBound++
		return true, nil
	}
	c.casRefused++
	return false, nil
}

var _ GatewayStickySessionCompareCache = (*casTestGatewayCache)(nil)

func TestLegacyScheduler_HonorsPreviousResponseIDAffinity(t *testing.T) {
	ctx := context.Background()
	groupID := int64(109)
	accLowPrio := Account{
		ID: 10, Name: "priority-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 10,
		GroupIDs: []int64{groupID},
	}
	accPrevOwner := Account{
		ID: 20, Name: "prev-owner", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 50, Concurrency: 10,
		GroupIDs: []int64{groupID},
	}

	cache := &casTestGatewayCache{}
	store := NewOpenAIWSStateStore(cache)
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	// Explicitly keep advanced scheduler disabled (production legacy path).
	svc := &OpenAIGatewayService{
		cfg:                cfg,
		cache:              cache,
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accLowPrio, accPrevOwner}},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
		openaiWSStateStore: store,
	}

	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_chain_1", accPrevOwner.ID, time.Hour))

	selection, decision, err := svc.SelectAccountWithSchedulerForCapability(
		ctx, &groupID, "resp_chain_1", "sess-prev", "gpt-5.4", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityChatCompletions, false, true, false,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	if selection.ReleaseFunc != nil {
		defer selection.ReleaseFunc()
	}
	require.Equal(t, accPrevOwner.ID, selection.Account.ID, "legacy scheduler must honor previous_response_id affinity ahead of priority-1 account")
	require.True(t, decision.StickyPreviousHit)
	require.Equal(t, openAIAccountScheduleLayerPreviousResponse, decision.Layer)

	// Excluding the previous owner falls through cleanly to Layer 2 priority-1 account.
	selectionFallback, decisionFallback, err := svc.SelectAccountWithSchedulerForCapability(
		ctx, &groupID, "resp_chain_1", "sess-prev", "gpt-5.4", map[int64]struct{}{accPrevOwner.ID: {}},
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityChatCompletions, false, true, false,
	)
	require.NoError(t, err)
	require.NotNil(t, selectionFallback)
	if selectionFallback.ReleaseFunc != nil {
		defer selectionFallback.ReleaseFunc()
	}
	require.Equal(t, accLowPrio.ID, selectionFallback.Account.ID)
	require.False(t, decisionFallback.StickyPreviousHit)
}

func TestLegacyScheduler_Layer2CASStickyDoesNotClobberConcurrentBinding(t *testing.T) {
	groupID := int64(109)
	accA := Account{
		ID: 100, Name: "acc-a", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 10,
		GroupIDs: []int64{groupID},
	}
	accB := Account{
		ID: 200, Name: "acc-b", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 2, Concurrency: 10,
		GroupIDs: []int64{groupID},
	}
	accC := Account{
		ID: 300, Name: "acc-c", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 3, Concurrency: 10,
		GroupIDs: []int64{groupID},
	}

	cache := &casTestGatewayCache{}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.OpenAIWS.SessionHashDualWriteOld = true
	svc := &OpenAIGatewayService{
		cfg:                cfg,
		cache:              cache,
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accA, accB, accC}},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	// Simulate Request 1 establishing sticky binding on accA (primary + legacy).
	ctx1 := withOpenAILegacySessionHash(context.Background(), "legacy-race")
	require.NoError(t, svc.setStickySessionAccountIDUnlessRebound(ctx1, &groupID, "race-sess", accA.ID, nil, time.Hour))
	require.Equal(t, accA.ID, cache.sessionBindings["openai:race-sess"])
	require.Equal(t, accA.ID, cache.sessionBindings["openai:legacy-race"])

	// Simulate Request 2 that read sticky=0 before Request 1 committed (via prefetched 0)
	// and enters Layer 2 picking accB (with accA excluded only locally or cold race):
	// CAS must NOT clobber accA with accB (nor overwrite legacy key)!
	ctx2 := withOpenAILegacySessionHash(withUpstreamAttempts(context.Background()), "legacy-race")
	setPrefetchedStickyAccount(ctx2, groupID, "openai:race-sess", 0)
	setPrefetchedStickyAccount(ctx2, groupID, "openai:legacy-race", 0)
	// Cold race: no excluded accounts, Layer 2 picks accA first unless accA wasn't chosen;
	// verify direct CAS behavior when Layer 2 selects accB while Redis holds accA.
	require.NoError(t, svc.setStickySessionAccountIDUnlessRebound(ctx2, &groupID, "race-sess", accB.ID, nil, time.Hour))
	require.Equal(t, accA.ID, cache.sessionBindings["openai:race-sess"], "CAS must preserve concurrent healthy sticky binding")
	require.Equal(t, accA.ID, cache.sessionBindings["openai:legacy-race"], "legacy key must not be overwritten when primary CAS loses")
	require.Equal(t, 1, cache.casRefused)

	// Failover path: accA failed (excludedIDs={accA}); Layer 2 picks accB and CAS replaces accA -> accB.
	selFailover, err := svc.selectAccountWithLoadAwareness(
		ctx1, &groupID, PlatformOpenAI, "race-sess", "gpt-5.4",
		map[int64]struct{}{accA.ID: {}}, false, OpenAIEndpointCapabilityChatCompletions, false,
	)
	require.NoError(t, err)
	require.NotNil(t, selFailover)
	if selFailover.ReleaseFunc != nil {
		defer selFailover.ReleaseFunc()
	}
	require.Equal(t, accB.ID, selFailover.Account.ID)
	require.Equal(t, accB.ID, cache.sessionBindings["openai:race-sess"], "failover CAS should replace failed accA with accB")
	require.Equal(t, accB.ID, cache.sessionBindings["openai:legacy-race"])

	// Concurrent second failover: another request that only failed over from accA (excluded={accA})
	// selects accC (excluded={accA, accB} wasn't set, suppose it selected accC with replaceable=[accA]),
	// CAS sees Redis already holds healthy replacement accB and must NOT clobber accB!
	require.NoError(t, svc.setStickySessionAccountIDUnlessRebound(ctx1, &groupID, "race-sess", accC.ID, []int64{accA.ID}, time.Hour))
	require.Equal(t, accB.ID, cache.sessionBindings["openai:race-sess"], "concurrent failover must not clobber already-rebound healthy replacement")
}

type slotCountingConcurrencyCache struct {
	stubConcurrencyCache
	mu           sync.Mutex
	acquireCalls []int64
}

func (c *slotCountingConcurrencyCache) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
	c.mu.Lock()
	c.acquireCalls = append(c.acquireCalls, accountID)
	c.mu.Unlock()
	return true, nil
}

func TestLegacyScheduler_FailedWSHandshakeDoesNotPolluteHTTPStickyBinding(t *testing.T) {
	for _, loadBatchEnabled := range []bool{true, false} {
		name := "load_batch_on"
		if !loadBatchEnabled {
			name = "load_batch_off"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			groupID := int64(109)
			// Mirror production Group 109/119: multiple HTTP-only API-key accounts with ws_mode="off".
			accA := Account{
				ID: 34749, Name: "http-only-a", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Status: StatusActive, Schedulable: true, Priority: 4, Concurrency: 100,
				GroupIDs: []int64{groupID},
				Extra: map[string]any{
					"openai_apikey_responses_websockets_v2_mode":    OpenAIWSIngressModeOff,
					"openai_apikey_responses_websockets_v2_enabled": false,
				},
			}
			accB := Account{
				ID: 34939, Name: "http-only-b", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Status: StatusActive, Schedulable: true, Priority: 5, Concurrency: 100,
				GroupIDs: []int64{groupID},
				Extra: map[string]any{
					"openai_apikey_responses_websockets_v2_mode":    OpenAIWSIngressModeOff,
					"openai_apikey_responses_websockets_v2_enabled": false,
				},
			}

			cache := &casTestGatewayCache{}
			concCache := &slotCountingConcurrencyCache{}
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.LoadBatchEnabled = loadBatchEnabled
			cfg.Gateway.OpenAIWS.Enabled = true
			cfg.Gateway.OpenAIWS.APIKeyEnabled = true
			cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
			cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = false

			svc := &OpenAIGatewayService{
				cfg:                cfg,
				cache:              cache,
				accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accA, accB}},
				concurrencyService: NewConcurrencyService(concCache),
			}

			sessionHash := "codex-session-65118"
			// Turn 1 (HTTP): establishes sticky binding on accA.
			sel1, _, err := svc.SelectAccountWithSchedulerForCapability(
				ctx, &groupID, "", sessionHash, "gpt-6.2-sol", nil,
				OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, false, true, false,
			)
			require.NoError(t, err)
			require.NotNil(t, sel1)
			require.Equal(t, accA.ID, sel1.Account.ID)
			if sel1.ReleaseFunc != nil {
				sel1.ReleaseFunc()
			}
			require.Equal(t, accA.ID, cache.sessionBindings["openai:"+sessionHash])

			// Simulate 5 consecutive Codex turns: each tries WS upgrade first (fails because all accounts
			// have ws_mode=off), then falls back to HTTP /v1/responses.
			for turn := 2; turn <= 6; turn++ {
				beforeAcquires := len(concCache.acquireCalls)
				beforeCAS := cache.casCalls

				wsSel, _, wsErr := svc.SelectAccountWithSchedulerForCapability(
					ctx, &groupID, "", sessionHash, "gpt-6.2-sol", nil,
					OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityResponses, false, true, false,
				)
				require.ErrorIs(t, wsErr, ErrNoAvailableAccounts, "turn %d failed WS upgrade must return ErrNoAvailableAccounts", turn)
				require.Nil(t, wsSel)
				require.Equal(t, beforeAcquires, len(concCache.acquireCalls), "failed WS upgrade must not acquire/release slots on incompatible accounts")
				require.Equal(t, beforeCAS, cache.casCalls, "failed WS upgrade must not mutate Redis sticky via CAS")
				require.Equal(t, accA.ID, cache.sessionBindings["openai:"+sessionHash], "failed WS upgrade must preserve existing HTTP sticky account")

				httpSel, _, httpErr := svc.SelectAccountWithSchedulerForCapability(
					ctx, &groupID, "", sessionHash, "gpt-6.2-sol", nil,
					OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityResponses, false, true, false,
				)
				require.NoError(t, httpErr)
				require.NotNil(t, httpSel)
				require.Equal(t, accA.ID, httpSel.Account.ID, "turn %d HTTP fallback must stay pinned to accA without A<->B ping-pong", turn)
				if httpSel.ReleaseFunc != nil {
					httpSel.ReleaseFunc()
				}
			}
		})
	}
}

func TestLegacyScheduler_WSSucceedsOnCompatiblePeerAndRebindsSticky(t *testing.T) {
	ctx := context.Background()
	groupID := int64(109)
	accHTTPOnly := Account{
		ID: 34749, Name: "http-only", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 100,
		GroupIDs: []int64{groupID},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_mode":    OpenAIWSIngressModeOff,
			"openai_apikey_responses_websockets_v2_enabled": false,
		},
	}
	accWSCapable := Account{
		ID: 35001, Name: "ws-capable", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 5, Concurrency: 100,
		GroupIDs: []int64{groupID},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_mode":    OpenAIWSIngressModeCtxPool,
			"openai_apikey_responses_websockets_v2_enabled": true,
		},
	}

	cache := &casTestGatewayCache{
		stubGatewayCache: stubGatewayCache{
			sessionBindings: map[string]int64{"openai:ws-upgrade-sess": accHTTPOnly.ID},
		},
	}
	concCache := &slotCountingConcurrencyCache{}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true

	svc := &OpenAIGatewayService{
		cfg:                cfg,
		cache:              cache,
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accHTTPOnly, accWSCapable}},
		concurrencyService: NewConcurrencyService(concCache),
	}

	sel, _, err := svc.SelectAccountWithSchedulerForCapability(
		ctx, &groupID, "", "ws-upgrade-sess", "gpt-6.2-sol", nil,
		OpenAIUpstreamTransportResponsesWebsocketV2Ingress, OpenAIEndpointCapabilityResponses, false, true, false,
	)
	require.NoError(t, err)
	require.NotNil(t, sel)
	if sel.ReleaseFunc != nil {
		defer sel.ReleaseFunc()
	}
	require.Equal(t, accWSCapable.ID, sel.Account.ID)
	require.Equal(t, []int64{accWSCapable.ID}, concCache.acquireCalls, "must skip incompatible sticky accHTTPOnly without acquiring its slot")
	require.Equal(t, accWSCapable.ID, cache.sessionBindings["openai:ws-upgrade-sess"], "successful WS selection should rebind sticky to the chosen WS-capable account")
}

func TestLegacyScheduler_FailedImageCapabilityDoesNotPolluteStickyBinding(t *testing.T) {
	ctx := context.Background()
	groupID := int64(109)
	accA := Account{
		ID: 401, Name: "oauth-a", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 100,
		GroupIDs: []int64{groupID},
	}
	accB := Account{
		ID: 402, Name: "oauth-b", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, Priority: 2, Concurrency: 100,
		GroupIDs: []int64{groupID},
	}

	cache := &casTestGatewayCache{
		stubGatewayCache: stubGatewayCache{
			sessionBindings: map[string]int64{"openai:img-sess": accA.ID},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	svc := &OpenAIGatewayService{
		cfg:                cfg,
		cache:              cache,
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accA, accB}},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}

	sel, _, err := svc.selectAccountWithSchedulerOnce(
		ctx, &groupID, "", "img-sess", "gpt-image-1", nil,
		OpenAIUpstreamTransportAny, "", OpenAIImagesCapabilityAPIKey, false, PlatformOpenAI, true, false,
	)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, sel)
	require.Equal(t, accA.ID, cache.sessionBindings["openai:img-sess"], "failed image capability selection must not overwrite or delete existing sticky binding")
}

func TestAdvancedScheduler_FailedWSHandshakePreservesHTTPStickyBinding(t *testing.T) {
	ctx := context.Background()
	groupID := int64(109)
	accA := Account{
		ID: 501, Name: "adv-http-a", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 1, Concurrency: 100,
		GroupIDs: []int64{groupID},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_mode":    OpenAIWSIngressModeOff,
			"openai_apikey_responses_websockets_v2_enabled": false,
		},
	}
	accB := Account{
		ID: 502, Name: "adv-http-b", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true, Priority: 2, Concurrency: 100,
		GroupIDs: []int64{groupID},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_mode":    OpenAIWSIngressModeOff,
			"openai_apikey_responses_websockets_v2_enabled": false,
		},
	}

	cache := &casTestGatewayCache{
		stubGatewayCache: stubGatewayCache{
			sessionBindings: map[string]int64{"openai:adv-ws-sess": accA.ID},
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = false

	svc := &OpenAIGatewayService{
		cfg:                cfg,
		cache:              cache,
		accountRepo:        stubOpenAIAccountRepo{accounts: []Account{accA, accB}},
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{}),
	}
	scheduler := &defaultOpenAIAccountScheduler{service: svc, stats: newOpenAIAccountRuntimeStats()}

	sel, _, err := scheduler.Select(ctx, OpenAIAccountScheduleRequest{
		GroupID:            &groupID,
		Platform:           PlatformOpenAI,
		SessionHash:        "adv-ws-sess",
		StickyAccountID:    accA.ID,
		RequestedModel:     "gpt-6.2-sol",
		RequiredTransport:  OpenAIUpstreamTransportResponsesWebsocketV2Ingress,
		RequiredCapability: OpenAIEndpointCapabilityResponses,
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, sel)
	require.Equal(t, accA.ID, cache.sessionBindings["openai:adv-ws-sess"], "advanced scheduler must not delete HTTP sticky binding on failed WS handshake")
}
