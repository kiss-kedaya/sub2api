//go:build unit

package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type wsStickyMultiAccountRepo struct {
	service.AccountRepository
	accounts []service.Account
}

func (r *wsStickyMultiAccountRepo) ListSchedulableByGroupID(_ context.Context, _ int64) ([]service.Account, error) {
	return append([]service.Account(nil), r.accounts...), nil
}

func (r *wsStickyMultiAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, _ string) ([]service.Account, error) {
	return append([]service.Account(nil), r.accounts...), nil
}

func (r *wsStickyMultiAccountRepo) ListSchedulableByPlatform(_ context.Context, _ string) ([]service.Account, error) {
	return append([]service.Account(nil), r.accounts...), nil
}

func (r *wsStickyMultiAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			cp := r.accounts[i]
			return &cp, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

type wsStickyMapCache struct {
	service.GatewayCache
	mu       sync.Mutex
	bindings map[string]int64
}

func (c *wsStickyMapCache) GetSessionAccountID(_ context.Context, _ int64, sessionHash string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.bindings[sessionHash]
	if !ok || id <= 0 {
		return 0, service.ErrStickySessionNotFound
	}
	return id, nil
}

func (c *wsStickyMapCache) SetSessionAccountID(_ context.Context, _ int64, sessionHash string, accountID int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bindings == nil {
		c.bindings = make(map[string]int64)
	}
	c.bindings[sessionHash] = accountID
	return nil
}

func (c *wsStickyMapCache) RefreshSessionTTL(_ context.Context, _ int64, _ string, _ time.Duration) error {
	return nil
}

func (c *wsStickyMapCache) DeleteSessionAccountID(_ context.Context, _ int64, sessionHash string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.bindings, sessionHash)
	return nil
}

func (c *wsStickyMapCache) IsSessionBlocked(_ context.Context, _ int64, _ string) (bool, error) {
	return false, nil
}

func (c *wsStickyMapCache) CompareAndBindSessionAccountID(_ context.Context, _ int64, sessionHash string, accountID int64, replaceable []int64, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bindings == nil {
		c.bindings = make(map[string]int64)
	}
	cur := c.bindings[sessionHash]
	if cur == 0 || cur == accountID || slices.Contains(replaceable, cur) {
		c.bindings[sessionHash] = accountID
		return true, nil
	}
	return false, nil
}

var _ service.GatewayStickySessionCompareCache = (*wsStickyMapCache)(nil)

func TestResponsesWebSocket_SyncsLegacyHashAndRebindsHTTPBridgeOnTurn2(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const groupID int64 = 1090
	const sessionID = "codex-dual-ws-session-1"
	primaryHash := service.DeriveSessionHashFromSeed(sessionID)
	legacySum := sha256.Sum256([]byte(sessionID))
	legacyHash := hex.EncodeToString(legacySum[:])

	var upstreamMu sync.Mutex
	var upstreamHits []string
	upstreamA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamHits = append(upstreamHits, "A")
		upstreamMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_a_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"from-A\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
	}))
	defer upstreamA.Close()

	upstreamB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamHits = append(upstreamHits, "B")
		upstreamMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_b_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"from-B\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
	}))
	defer upstreamB.Close()

	accA := service.Account{
		ID: 34939, Name: "acc-a", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Priority: 50, Concurrency: 5,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "test-key-a", "base_url": upstreamA.URL + "/v1"},
		Extra:       map[string]any{"openai_apikey_responses_websockets_v2_mode": service.OpenAIWSIngressModeHTTPBridge},
	}
	accB := service.Account{
		ID: 34749, Name: "acc-b", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Priority: 1, Concurrency: 5,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "test-key-b", "base_url": upstreamB.URL + "/v1"},
		Extra:       map[string]any{"openai_apikey_responses_websockets_v2_mode": service.OpenAIWSIngressModeHTTPBridge},
	}

	// Seed ONLY the legacy sha256 key pointing to accA (priority=50, worse than accB priority=1).
	// If ResponsesWebSocket failed to sync legacyHash onto ctx, selection would miss sticky and pick accB!
	stickyCache := &wsStickyMapCache{
		bindings: map[string]int64{
			"openai:" + legacyHash: accA.ID,
		},
	}

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Security.URLAllowlist.AllowPrivateHosts = true
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = service.OpenAIWSIngressModeHTTPBridge
	cfg.Gateway.OpenAIWS.SessionHashReadOldFallback = true
	cfg.Gateway.OpenAIWS.SessionHashDualWriteOld = true
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 5
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 5

	admissionCfg := *cfg
	admissionCfg.RunMode = config.RunModeSimple
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admissionCfg, nil)
	t.Cleanup(billingCache.Stop)

	concurrency := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	concurrencyService := service.NewConcurrencyService(concurrency)

	gateway := service.NewOpenAIGatewayService(
		&wsStickyMultiAccountRepo{accounts: []service.Account{accA, accB}},
		&wsGoneUsageRepo{},
		&wsGoneBillingRepo{},
		nil, nil, nil,
		stickyCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCache,
		&wsGoneHTTPUpstream{client: &http.Client{}},
		&service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil,
	)
	h := NewOpenAIGatewayHandler(gateway, concurrencyService, billingCache, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)

	gid := groupID
	apiKey := &service.APIKey{
		ID: 65118, UserID: 1001, Key: "fixture-ws-sticky", GroupID: &gid,
		User:  &service.User{ID: 1001, Status: service.StatusActive, Balance: 100},
		Group: &service.Group{ID: gid, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1},
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 5})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)

	srv := httptest.NewServer(router)
	defer srv.Close()

	dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/openai/v1/responses"
	conn, _, err := coderws.Dial(dialCtx, wsURL, &coderws.DialOptions{
		HTTPHeader: http.Header{"session_id": []string{sessionID}},
	})
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	// Turn 1: must hit accA via legacyHash read fallback AND bind primaryHash to accA.
	turn1 := []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"turn 1"}]}`)
	require.NoError(t, conn.Write(dialCtx, coderws.MessageText, turn1))
	_, resp1, err := conn.Read(dialCtx)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(resp1, "type").String())
	require.Equal(t, "resp_a_1", gjson.GetBytes(resp1, "response.id").String())

	stickyCache.mu.Lock()
	require.Equal(t, accA.ID, stickyCache.bindings["openai:"+primaryHash], "Turn 1 must populate primaryHash via synced ctx")
	// Now simulate another connection/request moving canonical sticky in Redis to healthy sibling accB!
	stickyCache.bindings["openai:"+primaryHash] = accB.ID
	stickyCache.bindings["openai:"+legacyHash] = accB.ID
	stickyCache.mu.Unlock()

	// Turn 2 on the stale WS connection pinned to accA:
	// HTTP-bridge BeforeTurn must detect canonical sticky moved to accB and close with 1013 TryAgainLater
	// BEFORE calling upstream A again!
	turn2 := []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"turn 1"},{"role":"assistant","content":"from-A"},{"role":"user","content":"turn 2"}]}`)
	require.NoError(t, conn.Write(dialCtx, coderws.MessageText, turn2))
	_, _, readErr := conn.Read(dialCtx)
	require.Error(t, readErr)
	require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(readErr), "stale HTTP-bridge WS must ask client to reconnect on sticky move")

	upstreamMu.Lock()
	require.Equal(t, []string{"A"}, upstreamHits, "must not send Turn 2 to stale account A once canonical sticky moved to B")
	upstreamMu.Unlock()
}

func TestResponsesWebSocket_ModelNotFoundRetryPreservesHealthyBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const groupID int64 = 1091
	const sessionID = "codex-ws-model-404-session-1"
	primaryHash := service.DeriveSessionHashFromSeed(sessionID)

	var upstreamMu sync.Mutex
	var upstreamHits []string
	upstreamA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamHits = append(upstreamHits, "A")
		upstreamMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":{"type":"invalid_request_error","code":"model_not_found","param":"model","message":"The requested model does not exist"}}`)
	}))
	defer upstreamA.Close()

	upstreamB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamHits = append(upstreamHits, "B")
		upstreamMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_b_ws_404\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"from-B\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
	}))
	defer upstreamB.Close()

	accA := service.Account{
		ID: 44001, Name: "acc-a", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Priority: 1, Concurrency: 5,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "test-key-a", "base_url": upstreamA.URL + "/v1"},
		Extra:       map[string]any{"openai_apikey_responses_websockets_v2_mode": service.OpenAIWSIngressModeHTTPBridge},
	}
	accB := service.Account{
		ID: 44002, Name: "acc-b", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Priority: 10, Concurrency: 5,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "test-key-b", "base_url": upstreamB.URL + "/v1"},
		Extra:       map[string]any{"openai_apikey_responses_websockets_v2_mode": service.OpenAIWSIngressModeHTTPBridge},
	}

	stickyCache := &wsStickyMapCache{
		bindings: map[string]int64{
			"openai:" + primaryHash: accA.ID,
		},
	}

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Security.URLAllowlist.AllowPrivateHosts = true
	cfg.Gateway.MaxAccountSwitches = 1
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = service.OpenAIWSIngressModeHTTPBridge
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 5
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 5

	admissionCfg := *cfg
	admissionCfg.RunMode = config.RunModeSimple
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admissionCfg, nil)
	t.Cleanup(billingCache.Stop)

	concurrency := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	concurrencyService := service.NewConcurrencyService(concurrency)

	gateway := service.NewOpenAIGatewayService(
		&wsStickyMultiAccountRepo{accounts: []service.Account{accA, accB}},
		&wsGoneUsageRepo{},
		&wsGoneBillingRepo{},
		nil, nil, nil,
		stickyCache,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCache,
		&wsGoneHTTPUpstream{client: &http.Client{}},
		&service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil,
	)
	h := NewOpenAIGatewayHandler(gateway, concurrencyService, billingCache, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)

	gid := groupID
	apiKey := &service.APIKey{
		ID: 65119, UserID: 1002, Key: "fixture-ws-model-404", GroupID: &gid,
		User:  &service.User{ID: 1002, Status: service.StatusActive, Balance: 100},
		Group: &service.Group{ID: gid, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1},
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 5})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)

	srv := httptest.NewServer(router)
	defer srv.Close()

	dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/openai/v1/responses"
	conn, _, err := coderws.Dial(dialCtx, wsURL, &coderws.DialOptions{
		HTTPHeader: http.Header{"session_id": []string{sessionID}},
	})
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()

	turn1 := []byte(`{"type":"response.create","model":"gpt-other-model","input":[{"role":"user","content":"turn 1"}]}`)
	require.NoError(t, conn.Write(dialCtx, coderws.MessageText, turn1))
	_, resp1, err := conn.Read(dialCtx)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(resp1, "type").String())
	require.Equal(t, "resp_b_ws_404", gjson.GetBytes(resp1, "response.id").String())

	upstreamMu.Lock()
	require.Contains(t, upstreamHits, "A")
	require.Contains(t, upstreamHits, "B")
	upstreamMu.Unlock()

	stickyCache.mu.Lock()
	bound := stickyCache.bindings["openai:"+primaryHash]
	stickyCache.mu.Unlock()
	require.Equal(t, accA.ID, bound, "ResponsesWebSocket ungated retry after request-scoped model_not_found must not overwrite healthy binding A")
}
