//go:build unit

package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type p02TrackingConcurrencyCache struct {
	concurrencyCacheMock
	mu              sync.Mutex
	activeUserSlots map[string]struct{}
	activeKeySlots  map[string]struct{}
	userAcquires    int
	userReleases    int
	keyAcquires     int
	keyReleases     int
	events          []string
	onEvent         func(string)
}

func newP02TrackingConcurrencyCache(onEvent func(string)) *p02TrackingConcurrencyCache {
	return &p02TrackingConcurrencyCache{
		activeUserSlots: make(map[string]struct{}),
		activeKeySlots:  make(map[string]struct{}),
		onEvent:         onEvent,
	}
}

func (c *p02TrackingConcurrencyCache) record(ev string) {
	c.events = append(c.events, ev)
	if c.onEvent != nil {
		c.onEvent(ev)
	}
}

func (c *p02TrackingConcurrencyCache) AcquireUserSlot(_ context.Context, _ int64, maxConcurrency int, requestID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxConcurrency > 0 && len(c.activeUserSlots) >= maxConcurrency {
		return false, nil
	}
	c.activeUserSlots[requestID] = struct{}{}
	c.userAcquires++
	c.record("acquire_user_slot")
	return true, nil
}

func (c *p02TrackingConcurrencyCache) ReleaseUserSlot(_ context.Context, _ int64, requestID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.activeUserSlots, requestID)
	c.userReleases++
	c.record("release_user_slot")
	return nil
}

func (c *p02TrackingConcurrencyCache) GetUserConcurrency(_ context.Context, _ int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.activeUserSlots), nil
}

func (c *p02TrackingConcurrencyCache) AcquireAccountSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	return true, nil
}

func (c *p02TrackingConcurrencyCache) ReleaseAccountSlot(_ context.Context, _ int64, _ string) error {
	return nil
}

func (c *p02TrackingConcurrencyCache) AcquireAPIKeySlot(_ context.Context, _ int64, maxConcurrency int, requestID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxConcurrency > 0 && len(c.activeKeySlots) >= maxConcurrency {
		return false, nil
	}
	c.activeKeySlots[requestID] = struct{}{}
	c.keyAcquires++
	c.record("acquire_key_slot")
	return true, nil
}

func (c *p02TrackingConcurrencyCache) TrackAPIKeySlot(_ context.Context, _ int64, requestID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activeKeySlots[requestID] = struct{}{}
	c.keyAcquires++
	c.record("track_key_slot")
	return nil
}

func (c *p02TrackingConcurrencyCache) ReleaseAPIKeySlot(_ context.Context, _ int64, requestID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.activeKeySlots, requestID)
	c.keyReleases++
	c.record("release_key_slot")
	return nil
}

func (c *p02TrackingConcurrencyCache) GetAPIKeyConcurrencyBatch(_ context.Context, apiKeyIDs []int64) (map[int64]int, error) {
	res := make(map[int64]int, len(apiKeyIDs))
	for _, id := range apiKeyIDs {
		res[id] = 0
	}
	return res, nil
}

func (c *p02TrackingConcurrencyCache) APIKeySlotTTL() time.Duration {
	return 30 * time.Second
}

func (c *p02TrackingConcurrencyCache) APIKeySlotRefreshInterval() time.Duration {
	return 10 * time.Second
}

func (c *p02TrackingConcurrencyCache) RefreshAPIKeySlot(_ context.Context, _ int64, requestID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.activeKeySlots[requestID]
	return ok, nil
}

func (c *p02TrackingConcurrencyCache) activeUserCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.activeUserSlots)
}

func (c *p02TrackingConcurrencyCache) snapshotCounts() (activeUsers, userAcq, userRel, activeKeys, keyAcq, keyRel int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.activeUserSlots), c.userAcquires, c.userReleases, len(c.activeKeySlots), c.keyAcquires, c.keyReleases
}

type p02FenceAwareBillingCache struct {
	wsBillingAuditCache
	fenceActive atomic.Bool
	onFenceRead func()
}

func (c *p02FenceAwareBillingCache) HasActiveInflightBalanceFence(_ context.Context, _ int64) (bool, error) {
	if c.onFenceRead != nil {
		c.onFenceRead()
	}
	return c.fenceActive.Load(), nil
}

func TestP02_DeferredUserSlotRelease_AsyncWorkerHoldsSlotUntilBillingCommits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := newP02TrackingConcurrencyCache(nil)
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
	pool := newUsageRecordTestPool(t)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqCtx, cancelReq := context.WithCancel(context.Background())
	ownerCtx, stopOwner := service.WithAPIKeyAdmissionOwner(reqCtx)
	defer stopOwner()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ownerCtx)
	c.Request = req
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 55, UserID: 901, ConcurrencyLimit: 1})

	streamStarted := false
	release, err := helper.AcquireUserSlotWithWaitForBilling(c, 901, 1, true, &streamStarted)
	require.NoError(t, err)
	require.NotNil(t, release)
	require.Equal(t, 1, cache.activeUserCount())

	// Simulate client TCP disconnect mid-stream BEFORE Forward unwinds to submit partial usage.
	// The user slot must remain held until both handler exit and async billing completion.
	cancelReq()
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 1, cache.activeUserCount(), "client disconnect must not release billing user slot prematurely")

	taskStarted := make(chan struct{})
	allowFinish := make(chan struct{})
	submitMandatoryUsageRecordTaskCommon(c.Request.Context(), pool, "test.slot_lease", "test", func(ctx context.Context) {
		close(taskStarted)
		<-allowFinish
	})

	// Handler exits and executes its defer release() while async billing worker is still running.
	release()
	// Calling handler release a second time must be idempotent.
	release()

	select {
	case <-taskStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("async billing task did not start")
	}

	activeUsers, _, userRel, activeKeys, _, keyRel := cache.snapshotCounts()
	require.Equal(t, 1, activeUsers, "user slot must stay held while async billing task is in flight")
	require.Equal(t, 0, userRel)
	require.Equal(t, 1, activeKeys, "API key slot must stay held while async billing task is in flight")
	require.Equal(t, 0, keyRel)

	// Completing the async billing task must release both slots exactly once.
	close(allowFinish)
	require.Eventually(t, func() bool {
		au, _, ur, ak, _, kr := cache.snapshotCounts()
		return au == 0 && ur == 1 && ak == 0 && kr == 1
	}, 2*time.Second, 10*time.Millisecond)
}

func TestP02_DeferredUserSlotRelease_PanicNilAndSyncFallbackNeverLeak(t *testing.T) {
	t.Run("async worker panic still releases user slot", func(t *testing.T) {
		pool := newUsageRecordTestPool(t)
		var releases atomic.Int32
		ctx, handlerRelease := attachDeferredUserSlotRelease(context.Background(), func() {
			releases.Add(1)
		})
		panicked := make(chan struct{})
		submitMandatoryUsageRecordTaskCommon(ctx, pool, "test.panic", "test", func(context.Context) {
			close(panicked)
			panic("boom")
		})
		handlerRelease()
		select {
		case <-panicked:
		case <-time.After(2 * time.Second):
			t.Fatal("panic task did not run")
		}
		require.Eventually(t, func() bool { return releases.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
	})

	t.Run("nil task releases immediately on handler exit", func(t *testing.T) {
		pool := newUsageRecordTestPool(t)
		var releases atomic.Int32
		ctx, handlerRelease := attachDeferredUserSlotRelease(context.Background(), func() {
			releases.Add(1)
		})
		submitMandatoryUsageRecordTaskCommon(ctx, pool, "test.nil", "test", nil)
		require.Equal(t, int32(0), releases.Load())
		handlerRelease()
		require.Equal(t, int32(1), releases.Load())
	})

	t.Run("stopped pool sync fallback and panic release cleanly", func(t *testing.T) {
		pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
			WorkerCount:    1,
			QueueSize:      1,
			TaskTimeout:    time.Second,
			OverflowPolicy: "drop",
		})
		pool.Stop()

		var releases atomic.Int32
		ctx, handlerRelease := attachDeferredUserSlotRelease(context.Background(), func() {
			releases.Add(1)
		})
		var ran atomic.Bool
		submitMandatoryUsageRecordTaskCommon(ctx, pool, "test.stopped", "test", func(context.Context) {
			ran.Store(true)
			require.Equal(t, int32(0), releases.Load(), "slot must stay held during sync fallback")
			panic("sync fallback boom")
		})
		require.True(t, ran.Load())
		require.Equal(t, int32(0), releases.Load(), "handler still holds its ref until defer runs")
		handlerRelease()
		require.Equal(t, int32(1), releases.Load())
	})

	t.Run("nil pool sync fallback holds slot during execution then releases once", func(t *testing.T) {
		var releases atomic.Int32
		ctx, handlerRelease := attachDeferredUserSlotRelease(context.Background(), func() {
			releases.Add(1)
		})
		submitMandatoryUsageRecordTaskCommon(ctx, nil, "test.nilpool", "test", func(context.Context) {
			require.Equal(t, int32(0), releases.Load())
		})
		require.Equal(t, int32(0), releases.Load())
		handlerRelease()
		require.Equal(t, int32(1), releases.Load())
	})
}

type p02WSObserveLedger struct {
	service.UsageBillingRepository
	cache        *p02FenceAwareBillingCache
	concurrency  *p02TrackingConcurrencyCache
	firstSettled chan struct{}
	once         sync.Once
	onApply      func(call int32, activeUserSlots int)
	applyCalls   atomic.Int32
}

func (l *p02WSObserveLedger) Apply(_ context.Context, _ *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
	call := l.applyCalls.Add(1)
	active := l.concurrency.activeUserCount()
	if l.onApply != nil {
		l.onApply(call, active)
	}
	defer l.once.Do(func() { close(l.firstSettled) })
	balance := 10.0
	_ = l.cache.SetUserBalance(context.Background(), 0, balance)
	return &service.UsageBillingApplyResult{Applied: true, NewBalance: &balance}, nil
}

func runP02WSFenceAndSlotOrderTest(t *testing.T, activateFenceBeforeTurn2 bool) (events []string, activeDuringTurn1Apply int, finalActive int, upstreamTurns int32, secondErr error) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	var (
		eventsMu sync.Mutex
		logEvent = func(ev string) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		}
	)

	var upTurns atomic.Int32
	upstreamErr := make(chan error, 1)
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			upstreamErr <- err
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for turn := 1; turn <= 2; turn++ {
			readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
			_, _, readErr := conn.Read(readCtx)
			cancelRead()
			if readErr != nil {
				if turn == 2 {
					upstreamErr <- nil
					return
				}
				upstreamErr <- readErr
				return
			}
			upTurns.Add(1)
			response := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_p02_ws_%d","model":"gpt-5.1","usage":{"input_tokens":2,"output_tokens":1}}}`, turn)
			writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
			writeErr := conn.Write(writeCtx, coderws.MessageText, []byte(response))
			cancelWrite()
			if writeErr != nil {
				upstreamErr <- writeErr
				return
			}
		}
		upstreamErr <- nil
	}))
	defer upstreamServer.Close()

	groupID := int64(4211)
	userID := int64(1711)
	group := &service.Group{ID: groupID, Name: "ws-p02-audit", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	cache := &p02FenceAwareBillingCache{
		wsBillingAuditCache: wsBillingAuditCache{balance: 10},
		onFenceRead:         func() { logEvent("check_fence") },
	}
	concurrency := newP02TrackingConcurrencyCache(logEvent)
	var observedActive atomic.Int32
	ledger := &p02WSObserveLedger{
		cache:        cache,
		concurrency:  concurrency,
		firstSettled: make(chan struct{}),
		onApply: func(call int32, active int) {
			logEvent(fmt.Sprintf("apply_usage_%d", call))
			if call == 1 {
				observedActive.Store(int32(active))
			}
		},
	}

	accountRepo := &openAIWSUsageHandlerAccountRepoStub{account: service.Account{
		ID: 9911, Name: "openai-ws-p02-audit", Platform: service.PlatformOpenAI,
		Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{
			"api_key": "test-key", "base_url": upstreamServer.URL,
			"model_mapping": map[string]any{"gpt-5.1": "gpt-5.1"},
		},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
			"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModePassthrough,
		},
	}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Billing.BalancePreauthorizationEnabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Security.URLAllowlist.AllowPrivateHosts = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	billingCache := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	defer billingCache.Stop()
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
	gateway := service.NewOpenAIGatewayService(
		accountRepo, usageRepo, ledger, nil, nil, nil, nil, cfg, nil, nil,
		service.NewBillingService(cfg, nil), nil, billingCache, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil,
	)
	h := &OpenAIGatewayHandler{
		gatewayService:      gateway,
		billingCacheService: billingCache,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(concurrency), SSEPingFormatNone, time.Second),
	}
	apiKey := &service.APIKey{
		ID: 1811, UserID: userID, GroupID: &groupID, Group: group,
		User: &service.User{ID: userID, Status: service.StatusActive, Balance: 10, Concurrency: 1},
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", h.ResponsesWebSocket)
	handlerServer := httptest.NewServer(router)
	defer handlerServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	client, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = client.CloseNow() }()

	writeTurn := func(payload string) {
		writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelWrite()
		require.NoError(t, client.Write(writeCtx, coderws.MessageText, []byte(payload)))
	}
	readTurn := func() error {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelRead()
		_, _, readErr := client.Read(readCtx)
		return readErr
	}

	writeTurn(`{"type":"response.create","model":"gpt-5.1","input":"first"}`)
	require.NoError(t, readTurn())
	select {
	case <-ledger.firstSettled:
	case <-time.After(3 * time.Second):
		t.Fatal("first WebSocket turn did not finish billing")
	}
	// Wait for AfterTurn's post-settleTurn cleanup to release turn 1's slot.
	require.Eventually(t, func() bool {
		return concurrency.activeUserCount() == 0
	}, 2*time.Second, 10*time.Millisecond, "turn 1 slot must be released after settleTurn completes")

	if activateFenceBeforeTurn2 {
		cache.fenceActive.Store(true)
	}
	writeTurn(`{"type":"response.create","model":"gpt-5.1","input":"second"}`)
	secondErr = readTurn()
	if !activateFenceBeforeTurn2 {
		_ = client.Close(coderws.StatusNormalClosure, "done")
	}
	select {
	case serverErr := <-upstreamErr:
		require.NoError(t, serverErr)
	case <-time.After(3 * time.Second):
		t.Fatal("upstream websocket did not finish")
	}
	require.Eventually(t, func() bool {
		return concurrency.activeUserCount() == 0
	}, 2*time.Second, 10*time.Millisecond)

	eventsMu.Lock()
	copied := append([]string(nil), events...)
	eventsMu.Unlock()
	return copied, int(observedActive.Load()), concurrency.activeUserCount(), upTurns.Load(), secondErr
}

func TestP02_OpenAIWS_Turn2DekkerOrderAndAfterTurnPostSettleRelease(t *testing.T) {
	t.Run("AfterTurn holds user slot across settleTurn and releases before turn 2", func(t *testing.T) {
		events, activeDuringApply, finalActive, upTurns, secondErr := runP02WSFenceAndSlotOrderTest(t, false)
		require.NoError(t, secondErr)
		require.Equal(t, int32(2), upTurns)
		require.Equal(t, 1, activeDuringApply, "user slot must remain held while turn 1 settleTurn applies usage billing")
		require.Equal(t, 0, finalActive)

		apply1Idx := indexOfEvent(events, "apply_usage_1", 0)
		require.NotEqual(t, -1, apply1Idx, "events=%v", events)
		rel1Idx := indexOfEvent(events, "release_user_slot", apply1Idx+1)
		require.NotEqual(t, -1, rel1Idx, "turn 1 slot release must happen AFTER apply_usage_1; events=%v", events)
		acq2Idx := indexOfEvent(events, "acquire_user_slot", rel1Idx+1)
		require.NotEqual(t, -1, acq2Idx, "turn 2 must acquire user slot after turn 1 release; events=%v", events)
		fence2Idx := indexOfEvent(events, "check_fence", acq2Idx+1)
		require.NotEqual(t, -1, fence2Idx, "turn 2 Dekker barrier requires acquire_user_slot BEFORE check_fence; events=%v", events)
	})

	t.Run("Turn 2 acquires user slot BEFORE CheckBillingEligibility and releases immediately on fence reject", func(t *testing.T) {
		events, activeDuringApply, finalActive, upTurns, secondErr := runP02WSFenceAndSlotOrderTest(t, true)
		require.Error(t, secondErr)
		require.Equal(t, int32(1), upTurns, "turn 2 must be rejected before reaching upstream")
		require.Equal(t, 1, activeDuringApply)
		require.Equal(t, 0, finalActive, "rejected turn 2 must immediately release its newly acquired user slot")
		if status := coderws.CloseStatus(secondErr); status != -1 {
			require.Equal(t, coderws.StatusPolicyViolation, status)
			require.Contains(t, strings.ToLower(secondErr.Error()), "billing check failed")
		}

		apply1Idx := indexOfEvent(events, "apply_usage_1", 0)
		require.NotEqual(t, -1, apply1Idx, "events=%v", events)
		rel1Idx := indexOfEvent(events, "release_user_slot", apply1Idx+1)
		require.NotEqual(t, -1, rel1Idx, "events=%v", events)
		acq2Idx := indexOfEvent(events, "acquire_user_slot", rel1Idx+1)
		require.NotEqual(t, -1, acq2Idx, "turn 2 must acquire user slot before fence check; events=%v", events)
		fence2Idx := indexOfEvent(events, "check_fence", acq2Idx+1)
		require.NotEqual(t, -1, fence2Idx, "turn 2 must check fence AFTER acquiring user slot; events=%v", events)
		rel2Idx := indexOfEvent(events, "release_user_slot", fence2Idx+1)
		require.NotEqual(t, -1, rel2Idx, "turn 2 must release its user slot after fence rejection; events=%v", events)
	})
}

func indexOfEvent(events []string, target string, from int) int {
	for i := from; i < len(events); i++ {
		if events[i] == target {
			return i
		}
	}
	return -1
}

type p02CachedPatchFenceCache struct {
	cachedBillingReservationCache
	fenceActive atomic.Bool
	onFenceRead func()
}

func (c *p02CachedPatchFenceCache) HasActiveInflightBalanceFence(_ context.Context, _ int64) (bool, error) {
	if c.onFenceRead != nil {
		c.onFenceRead()
	}
	return c.fenceActive.Load(), nil
}

func TestP02_GeminiCachedContentsPatch_AcquiresUserSlotBeforeBillingCheck(t *testing.T) {
	t.Run("active fence rejects TTL extension after acquiring user slot and releases without double-acquiring API key slot", func(t *testing.T) {
		env := newCachedBillingEnv(t, 500, 900)
		env.apiKey.ConcurrencyLimit = 1
		env.seed(time.Now().Add(time.Hour))

		var (
			mu     sync.Mutex
			events []string
			logEv  = func(ev string) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}
		)
		concCache := newP02TrackingConcurrencyCache(logEv)
		env.h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(concCache), SSEPingFormatNone, 0)

		fenceCache := &p02CachedPatchFenceCache{
			cachedBillingReservationCache: cachedBillingReservationCache{balance: 500},
			onFenceRead:                   func() { logEv("check_fence") },
		}
		fenceCache.fenceActive.Store(true)
		bcs := service.NewBillingCacheService(fenceCache, &cachedBillingUserRepo{balance: 500}, nil, nil, nil, nil, &config.Config{}, nil)
		t.Cleanup(bcs.Stop)
		env.h.billingCacheService = bcs

		rec := env.serve(http.MethodPatch, "/v1beta/cachedContents/abc?updateMask=ttl", `{"ttl":"86400s"}`,
			gin.Params{{Key: "cacheID", Value: "abc"}}, func(c *gin.Context) {
				ownerCtx, stopOwner := service.WithAPIKeyAdmissionOwner(c.Request.Context())
				defer stopOwner()
				c.Request = c.Request.WithContext(ownerCtx)
				env.h.GeminiCachedContentsPatch(c)
			})
		wantStatus, _, _, _ := billingErrorDetails(service.ErrInsufficientBalance)
		require.Equal(t, wantStatus, rec.Code)
		require.Equal(t, 0, env.upstream.methodCalls(http.MethodPatch), "fenced PATCH must not reach upstream")

		activeUsers, userAcq, userRel, activeKeys, keyAcq, keyRel := concCache.snapshotCounts()
		require.Equal(t, 0, activeUsers, "user slot must be released on fence rejection")
		require.Equal(t, 1, userAcq, "PATCH must acquire user slot")
		require.Equal(t, 1, userRel)
		require.Equal(t, 0, activeKeys, "API key slot must be released on fence rejection")
		require.Equal(t, 1, keyAcq, "PATCH must acquire API key slot exactly once (no double acquisition)")
		require.Equal(t, 1, keyRel)

		mu.Lock()
		copied := append([]string(nil), events...)
		mu.Unlock()
		acqUserIdx := indexOfEvent(copied, "acquire_user_slot", 0)
		fenceIdx := indexOfEvent(copied, "check_fence", 0)
		relUserIdx := indexOfEvent(copied, "release_user_slot", 0)
		require.NotEqual(t, -1, acqUserIdx, "events=%v", copied)
		require.NotEqual(t, -1, fenceIdx, "events=%v", copied)
		require.NotEqual(t, -1, relUserIdx, "events=%v", copied)
		require.Less(t, acqUserIdx, fenceIdx, "Dekker barrier: user slot must be acquired BEFORE billing/fence check; events=%v", copied)
		require.Less(t, fenceIdx, relUserIdx, "user slot must remain held during billing/fence check and release after; events=%v", copied)
	})

	t.Run("clear fence holds user slot across PATCH TTL extension and releases on return", func(t *testing.T) {
		env := newCachedBillingEnv(t, 500, 900)
		env.apiKey.ConcurrencyLimit = 1
		env.seed(time.Now().Add(time.Hour))

		concCache := newP02TrackingConcurrencyCache(nil)
		env.h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(concCache), SSEPingFormatNone, 0)

		rec := env.serve(http.MethodPatch, "/v1beta/cachedContents/abc?updateMask=ttl", `{"ttl":"86400s"}`,
			gin.Params{{Key: "cacheID", Value: "abc"}}, func(c *gin.Context) {
				ownerCtx, stopOwner := service.WithAPIKeyAdmissionOwner(c.Request.Context())
				defer stopOwner()
				c.Request = c.Request.WithContext(ownerCtx)
				env.h.GeminiCachedContentsPatch(c)
			})
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 1, env.upstream.methodCalls(http.MethodPatch))

		activeUsers, userAcq, userRel, activeKeys, keyAcq, keyRel := concCache.snapshotCounts()
		require.Equal(t, 0, activeUsers)
		require.Equal(t, 1, userAcq)
		require.Equal(t, 1, userRel)
		require.Equal(t, 0, activeKeys)
		require.Equal(t, 1, keyAcq)
		require.Equal(t, 1, keyRel)
	})
}

func TestP02_PreserveDeferredUserSlotRelease_AcrossWSRequestContextRebuilds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pool := newUsageRecordTestPool(t)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	outerCtx := context.Background()
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil).WithContext(outerCtx)

	var turn1Released atomic.Int32
	turn1Release := wrapDeferredWSUserRelease(c, func() { turn1Released.Add(1) })
	require.NotNil(t, turn1Release)
	require.NotNil(t, deferredUserSlotReleaseFromContext(c.Request.Context()))

	// Simulate WS pricing/admission/BeforeRequest/proxyCallCtx rebuilding c.Request from outerCtx.
	type markerKey struct{}
	rebuiltCtx := context.WithValue(outerCtx, markerKey{}, "turn1-rebuilt")
	setWSRequestContextPreservingSlotLease(c, rebuiltCtx)
	require.Equal(t, "turn1-rebuilt", c.Request.Context().Value(markerKey{}))
	require.NotNil(t, deferredUserSlotReleaseFromContext(c.Request.Context()),
		"rebuilding c.Request from outer WS ctx must preserve the active deferred user-slot lease")

	// Submitting an async billing task using the rebuilt c.Request.Context() must retain turn 1's slot.
	taskStarted := make(chan struct{})
	allowFinish := make(chan struct{})
	submitMandatoryUsageRecordTaskCommon(c.Request.Context(), pool, "test.ws_preserve", "test", func(context.Context) {
		close(taskStarted)
		<-allowFinish
	})
	turn1Release()

	select {
	case <-taskStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("async task did not start")
	}
	require.Equal(t, int32(0), turn1Released.Load(), "slot must stay held while async task runs after WS ctx rebuild")

	close(allowFinish)
	require.Eventually(t, func() bool {
		return turn1Released.Load() == 1
	}, 2*time.Second, 10*time.Millisecond)

	// Turn 2 attaching a fresh lease must replace Turn 1's lease and survive subsequent rebuilds.
	var turn2Released atomic.Int32
	turn2Release := wrapDeferredWSUserRelease(c, func() { turn2Released.Add(1) })
	setWSRequestContextPreservingSlotLease(c, context.WithValue(outerCtx, markerKey{}, "turn2-rebuilt"))
	require.Equal(t, "turn2-rebuilt", c.Request.Context().Value(markerKey{}))

	turn2Lease := deferredUserSlotReleaseFromContext(c.Request.Context())
	require.NotNil(t, turn2Lease)
	extraRef := turn2Lease.retain()
	require.NotNil(t, extraRef, "Turn 2 lease must be active and retainable after rebuild")
	turn2Release()
	require.Equal(t, int32(0), turn2Released.Load())
	extraRef()
	require.Equal(t, int32(1), turn2Released.Load())
}
