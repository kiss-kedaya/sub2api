//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/dgraph-io/ristretto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHotpathV3_StreamCompatSeedJSONParity(t *testing.T) {
	largeTools := `[{"type":"function","function":{"name":"read_file","description":"` + strings.Repeat("Read project files safely. ", 12000) + `","parameters":{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"number"}}}}}]`
	cases := []struct {
		name string
		raw  string
	}{
		{name: "unsorted_and_dup_keys", raw: `{"b":2,"a":1,"b":3,"nested":{"z":"<tag>&\u2028\u2029","a":[1,2.5,-0,true,false,null]}}`},
		{name: "plain_canonical_string", raw: `"hello world 123"`},
		{name: "escaped_string_and_surrogate", raw: `"line1\nline2\u003c\uD83D\uDE00"`},
		{name: "scientific_notation_normal", raw: `{"small":1e-7,"large":1e25,"zero":0.0}`},
		{name: "float_overflow_fallback", raw: `{"huge":1e400,"a":1}`},
		{name: "invalid_json", raw: `{"broken": [1, 2`},
		{name: "large_300kb_tools", raw: largeTools},
	}
	sc := getCanonScratch()
	defer putCanonScratch(sc)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := appendCompatSeedJSON(nil, tc.raw, sc)
			var got bytes.Buffer
			streamCompatSeedJSONToWriter(tc.raw, sc, &got)
			require.Equal(t, string(want), got.String())

			hWant := getSessionSeedHasher("test:")
			defer putSessionSeedHasher(hWant)
			hWant.writePayloadBytes(want)
			wantCur, wantLeg := hWant.finish()

			hGot := getSessionSeedHasher("test:")
			defer putSessionSeedHasher(hGot)
			streamCompatSeedJSONToSessionHasher(tc.raw, sc, hGot)
			gotCur, gotLeg := hGot.finish()
			require.Equal(t, wantCur, gotCur)
			require.Equal(t, wantLeg, gotLeg)
		})
	}
}

func TestHotpathV3_OpenAISSEDataFrameFlagsParity(t *testing.T) {
	cases := []struct {
		name           string
		payload        string
		wantValid      bool
		wantUsage      bool
		wantStatusErr  bool
		wantData       bool
		wantToolCall   bool
		wantDelta      string
		wantDeltaOK    bool
		wantDeltaNonEm bool
		wantOutputIdx  int
	}{
		{
			name:           "normal_text_delta",
			payload:        `{"type":"response.output_text.delta","item_id":"msg_1","output_index":2,"content_index":0,"delta":"hello world"}`,
			wantValid:      true,
			wantDelta:      "hello world",
			wantDeltaOK:    true,
			wantDeltaNonEm: true,
			wantOutputIdx:  2,
		},
		{
			name:          "empty_delta",
			payload:       `{"type":"response.output_text.delta","output_index":0,"delta":""}`,
			wantValid:     true,
			wantDelta:     "",
			wantDeltaOK:   true,
			wantOutputIdx: 0,
		},
		{
			name:          "absent_delta",
			payload:       `{"type":"response.output_text.done","output_index":1}`,
			wantValid:     true,
			wantDelta:     "",
			wantDeltaOK:   false,
			wantOutputIdx: 1,
		},
		{
			name:           "escaped_delta_fallback",
			payload:        `{"type":"response.output_text.delta","output_index":3,"delta":"line1\nline2"}`,
			wantValid:      true,
			wantDelta:      "line1\nline2",
			wantDeltaOK:    true,
			wantDeltaNonEm: true,
			wantOutputIdx:  3,
		},
		{
			name:           "escaped_key_forces_conservative_fallback",
			payload:        `{"type":"response.output_text.delta","\u0075sage":{"input_tokens":5},"\u0064elta":"hi","output_index":4}`,
			wantValid:      true,
			wantUsage:      true,
			wantStatusErr:  true,
			wantData:       false,
			wantToolCall:   true,
			wantDelta:      "hi",
			wantDeltaOK:    true,
			wantDeltaNonEm: true,
			wantOutputIdx:  4,
		},
		{
			name:          "usage_and_status_nested",
			payload:       `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":10,"output_tokens":5}}}`,
			wantValid:     true,
			wantUsage:     true,
			wantStatusErr: true,
		},
		{
			name:         "tool_calls_key",
			payload:      `{"type":"response.custom","choices":[{"delta":{"tool_calls":[{"function":{"name":"apply_patch"}}]}}]}`,
			wantValid:    true,
			wantToolCall: true,
		},
		{
			name:      "data_image_key",
			payload:   `{"type":"vendor.image","data":[{"url":"https://example.test/a.png"}]}`,
			wantValid: true,
			wantData:  true,
		},
		{
			name:           "string_value_mentioning_usage_not_key",
			payload:        `{"type":"response.output_text.delta","delta":"the usage and tool_calls text"}`,
			wantValid:      true,
			wantDelta:      "the usage and tool_calls text",
			wantDeltaOK:    true,
			wantDeltaNonEm: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frame := parseOpenAISSEDataFrame([]byte(tc.payload), "")
			require.Equal(t, tc.wantValid, frame.validJSON)
			require.Equal(t, tc.wantUsage, frame.mayContainUsage())
			require.Equal(t, tc.wantStatusErr, frame.mayContainStatusOrError())
			require.Equal(t, tc.wantToolCall, frame.mayContainToolCall())
			if tc.wantData {
				require.True(t, openAISSEFrameMayContainImageOutput(frame))
			} else if frame.eventType == "response.output_text.delta" {
				require.False(t, openAISSEFrameMayContainImageOutput(frame))
			}
			gotDelta, gotOK := frame.deltaString()
			require.Equal(t, tc.wantDelta, gotDelta)
			require.Equal(t, tc.wantDeltaOK, gotOK)
			require.Equal(t, tc.wantDeltaNonEm, frame.deltaNonEmpty())
			require.Equal(t, tc.wantOutputIdx, frame.outputIndexInt())
		})
	}
}

func TestHotpathV3_NormalizeStrictChatDeveloperRolesFastParity(t *testing.T) {
	acct := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "unescaped_developer_fast_path",
			body: `{"model":"deepseek-chat","messages":[{"role":"developer","content":"be concise"},{"role":"user","content":"hi"},{"role":"developer","content":"extra"}],"id":9007199254740993}`,
			want: `{"model":"deepseek-chat","messages":[{"role":"system","content":"be concise"},{"role":"user","content":"hi"},{"role":"system","content":"extra"}],"id":9007199254740993}`,
		},
		{
			name: "escaped_developer_fallback",
			body: `{"model":"deepseek-chat","messages":[{"role":"\u0064eveloper","content":"be concise"}]}`,
			want: `{"model":"deepseek-chat","messages":[{"role":"system","content":"be concise"}]}`,
		},
		{
			name: "null_role_preserved",
			body: `{"model":"deepseek-chat","messages":[{"role":null,"content":"x"},{"role":"developer","content":"y"}]}`,
			want: `{"model":"deepseek-chat","messages":[{"role":null,"content":"x"},{"role":"system","content":"y"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := []byte(tc.body)
			snapshot := bytes.Clone(orig)
			got, err := normalizeStrictChatDeveloperRoles(acct, "https://api.deepseek.com/v1/chat/completions", orig)
			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(got))
			require.Equal(t, snapshot, orig, "must not mutate caller slice")
		})
	}
}

func TestHotpathV3_StripAnthropicMessageOutputConfigSingleSplice(t *testing.T) {
	t.Run("top_level_only_is_noop", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5","output_config":{"effort":"high"},"messages":[{"role":"user","content":"hello"}]}`)
		got, changed := stripAnthropicMessageOutputConfigUnlessBeta(body, "")
		require.False(t, changed)
		require.Equal(t, string(body), string(got))
	})

	t.Run("empty_system_removed_and_user_stripped", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5","output_config":{"effort":"high"},"messages":[{"role":"system","content":"","output_config":{"effort":"low"}},{"role":"system","content":"keep me","output_config":{"effort":"low"}},{"role":"user","content":"hi","output_config":{"effort":"medium"}}]}`)
		got, changed := stripAnthropicMessageOutputConfigUnlessBeta(body, "")
		require.True(t, changed)
		require.JSONEq(t, `{"model":"claude-opus-5","output_config":{"effort":"high"},"messages":[{"role":"system","content":"keep me"},{"role":"user","content":"hi"}]}`, string(got))
	})

	t.Run("malformed_messages_array_is_noop", func(t *testing.T) {
		body := []byte(`{"messages":[{"role":"user","output_config":{"effort":"low"},}]}`)
		got, changed := stripAnthropicMessageOutputConfigUnlessBeta(body, "")
		require.False(t, changed)
		require.Equal(t, string(body), string(got))
	})
}

func TestHotpathV3_TouchLastUsedSchedulerL1Debounce(t *testing.T) {
	var scheduled atomic.Int64
	svc := &APIKeyService{
		lastUsedScheduler: func(keyID int64) {
			scheduled.Add(1)
		},
	}

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				require.NoError(t, svc.TouchLastUsed(context.Background(), 777))
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, scheduled.Load(), "L1 debounce should schedule once per window even under concurrency")
}

type authCacheL2CountingStub struct {
	APIKeyCache
	entry     *APIKeyAuthCacheEntry
	getCalls  atomic.Int64
	gateStart chan struct{}
	gateOpen  chan struct{}
	once      sync.Once
}

func (c *authCacheL2CountingStub) GetAuthCache(ctx context.Context, key string) (*APIKeyAuthCacheEntry, error) {
	n := c.getCalls.Add(1)
	if n == 1 && c.gateStart != nil {
		c.once.Do(func() { close(c.gateStart) })
		<-c.gateOpen
	}
	return c.entry, nil
}
func (c *authCacheL2CountingStub) SetAuthCache(ctx context.Context, key string, entry *APIKeyAuthCacheEntry, ttl time.Duration) error {
	return nil
}
func (c *authCacheL2CountingStub) DeleteAuthCache(ctx context.Context, key string) error { return nil }
func (c *authCacheL2CountingStub) PublishAuthCacheInvalidation(ctx context.Context, cacheKey string) error {
	return nil
}
func (c *authCacheL2CountingStub) SubscribeAuthCacheInvalidation(ctx context.Context, handler func(cacheKey string)) error {
	return nil
}

func TestHotpathV3_GetByKeySingleflightCoalescesL2Redis(t *testing.T) {
	l1, err := ristretto.NewCache(&ristretto.Config{NumCounters: 1000, MaxCost: 1000, BufferItems: 64})
	require.NoError(t, err)
	defer l1.Close()

	key := "test-hotpath-v3-auth-key-01"
	groupID := int64(7)
	l2 := &authCacheL2CountingStub{
		gateStart: make(chan struct{}),
		gateOpen:  make(chan struct{}),
		entry: &APIKeyAuthCacheEntry{
			Snapshot: &APIKeyAuthSnapshot{
				Version:            apiKeyAuthSnapshotVersion,
				APIKeyID:           101,
				UserID:             202,
				GroupID:            &groupID,
				TeamIdentityLoaded: true,
				Status:             StatusActive,
				User:               APIKeyAuthUserSnapshot{ID: 202, Status: StatusActive},
				Group: &APIKeyAuthGroupSnapshot{
					ID:               groupID,
					Platform:         PlatformOpenAI,
					Status:           StatusActive,
					VideoModelPrices: map[string]map[string]float64{"grok-imagine-video": {"720p": 0.2}},
				},
			},
		},
	}

	svc := &APIKeyService{
		cache:       l2,
		authCacheL1: l1,
		authCfg: apiKeyAuthCacheConfig{
			l1Size:       1000,
			l1TTL:        15 * time.Second,
			l2TTL:        time.Minute,
			singleflight: true,
		},
	}

	const workers = 12
	var wg sync.WaitGroup
	results := make([]*APIKey, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.GetByKey(context.Background(), key)
		}(i)
	}
	<-l2.gateStart
	time.Sleep(15 * time.Millisecond)
	close(l2.gateOpen)
	wg.Wait()

	require.EqualValues(t, 1, l2.getCalls.Load(), "singleflight must coalesce L2 Redis reads on L1 miss")
	wantHash := svc.authCacheKey(key)
	for i := 0; i < workers; i++ {
		require.NoError(t, errs[i])
		require.NotNil(t, results[i])
		require.Equal(t, wantHash, results[i].KeyHash)
		require.NotNil(t, results[i].Group)
		require.Equal(t, 0.2, results[i].Group.VideoModelPrices[VideoPriceFamilyGrokImagineVideo]["720p"])
	}

	// Second call hits L1 cleanly with precomputed hash & normalized VideoModelPrices.
	l1.Wait()
	got, err := svc.GetByKey(context.Background(), key)
	require.NoError(t, err)
	require.Equal(t, wantHash, got.KeyHash)
	require.EqualValues(t, 1, l2.getCalls.Load())
}

func TestHotpathV3_AnthropicPassthroughFastPathAndRingRace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var sse strings.Builder
	_, _ = sse.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":42}}}\n\n")
	_, _ = sse.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	for i := 0; i < 64; i++ {
		fmt.Fprintf(&sse, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"chunk_%d_cc_sess_run \"}}\n\n", i)
	}
	_, _ = sse.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
	_, _ = sse.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":128}}\n\n")
	_, _ = sse.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")

	svc := &GatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				StreamDataIntervalTimeout: 30,
				StreamKeepaliveInterval:   15,
			},
		},
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sse.String())),
	}
	acct := &Account{ID: 9, Name: "anthropic-pass", Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, acct, time.Now(), "claude-sonnet-4-6")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, 42, res.usage.InputTokens)
	require.Equal(t, 128, res.usage.OutputTokens)
	body := rec.Body.String()
	require.Contains(t, body, "chunk_0_sessions_run")
	require.Contains(t, body, "chunk_63_sessions_run")
	require.NotContains(t, body, "cc_sess_")
}

type trackingFlushResponseWriter struct {
	header       http.Header
	status       int
	buf          bytes.Buffer
	flushedBytes int
}

func (w *trackingFlushResponseWriter) Header() http.Header { return w.header }
func (w *trackingFlushResponseWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}
func (w *trackingFlushResponseWriter) WriteHeader(code int) { w.status = code }
func (w *trackingFlushResponseWriter) Flush()               { w.flushedBytes = w.buf.Len() }

func TestHotpathV3_AnthropicPassthroughFlushesBeforeReadError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &GatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				StreamDataIntervalTimeout: 30,
				StreamKeepaliveInterval:   15,
			},
		},
	}
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_err\",\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":5}}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"b\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"c\"}}\n\n",
		))
		_ = pw.CloseWithError(errors.New("upstream reset"))
	}()

	rec := &trackingFlushResponseWriter{header: make(http.Header)}
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       pr,
	}
	acct := &Account{ID: 11, Name: "anthropic-flush-err", Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, acct, time.Now(), "claude-sonnet-4-6")
	require.Error(t, err)
	require.Greater(t, rec.buf.Len(), 0)
	require.Equal(t, rec.buf.Len(), rec.flushedBytes, "all written SSE bytes must be flushed before returning read error")
}

type hotpathV3StickyCacheStub struct {
	GatewayCache
	accountID int64
}

func (c *hotpathV3StickyCacheStub) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	return c.accountID, nil
}
func (c *hotpathV3StickyCacheStub) SetSessionAccountID(context.Context, int64, string, int64, time.Duration) error {
	return nil
}
func (c *hotpathV3StickyCacheStub) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}
func (c *hotpathV3StickyCacheStub) DeleteSessionAccountID(context.Context, int64, string) error {
	return nil
}

func TestHotpathV3_SnapshotReadOnlySelectionIsolationRace(t *testing.T) {
	openaiAcct := Account{
		ID:          9101,
		Name:        "openai-snap",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 10,
		Credentials: map[string]any{"api_key": "k-openai", "_token_version": int64(10)},
		Extra:       map[string]any{"origin": "immutable"},
	}
	geminiAcct := Account{
		ID:          9102,
		Name:        "gemini-snap",
		Platform:    PlatformGemini,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 10,
		Credentials: map[string]any{"api_key": "k-gemini", "_token_version": int64(10)},
		Extra:       map[string]any{"origin": "immutable"},
	}

	snapCache := &openAISnapshotCacheStub{
		snapshotAccounts: []*Account{&openaiAcct},
		accountsByID: map[int64]*Account{
			openaiAcct.ID: &openaiAcct,
			geminiAcct.ID: &geminiAcct,
		},
	}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.RequestFreshnessEnabled = false
	snapshot := NewSchedulerSnapshotService(snapCache, nil, nil, nil, cfg)
	snapshot.accountSnapshotCacheTTL.Store(int64(time.Minute))

	openaiSvc := &OpenAIGatewayService{
		cache:             &hotpathV3StickyCacheStub{accountID: openaiAcct.ID},
		schedulerSnapshot: snapshot,
		cfg:               cfg,
	}
	openaiSched := newDefaultOpenAIAccountScheduler(openaiSvc, newOpenAIAccountRuntimeStats())
	geminiSvc := &GeminiMessagesCompatService{
		cache:             &hotpathV3StickyCacheStub{accountID: geminiAcct.ID},
		schedulerSnapshot: snapshot,
		cfg:               cfg,
	}

	ctx := withSchedulerSnapshotService(withSchedulerSnapshotOnly(context.Background()), snapshot)
	// Warm accountSnapshotCache so read-only snapshot hits return shallow copies.
	warm1, err := snapshot.getAccountSnapshotReadOnly(ctx, openaiAcct.ID)
	require.NoError(t, err)
	require.NotNil(t, warm1)
	warm2, err := snapshot.getAccountSnapshotReadOnly(ctx, geminiAcct.ID)
	require.NoError(t, err)
	require.NotNil(t, warm2)

	// Verify CheckTokenVersion never leaks read-only snapshot when !isStale,
	// and returns an isolated clone when isStale.
	nonStaleLatest, isStale := CheckTokenVersion(ctx, &Account{
		ID:          openaiAcct.ID,
		Credentials: map[string]any{"_token_version": int64(10)},
	}, nil)
	require.False(t, isStale)
	require.Nil(t, nonStaleLatest)

	staleLatest, isStale := CheckTokenVersion(ctx, &Account{
		ID:          openaiAcct.ID,
		Credentials: map[string]any{"_token_version": int64(5)},
	}, nil)
	require.True(t, isStale)
	require.NotNil(t, staleLatest)
	staleLatest.Credentials["mutated_by_token_check"] = true

	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				acc1, err := openaiSvc.SelectAccountForModelWithExclusions(ctx, nil, "sess-openai", "gpt-5", nil)
				require.NoError(t, err)
				require.NotNil(t, acc1)
				acc1.Extra["mut_sticky"] = worker*100 + i
				acc1.Credentials["mut_sticky"] = worker*100 + i

				selSticky, _, err := openaiSched.Select(ctx, OpenAIAccountScheduleRequest{
					Platform:        PlatformOpenAI,
					SessionHash:     "sess-sched",
					StickyAccountID: openaiAcct.ID,
					RequestedModel:  "gpt-5",
				})
				require.NoError(t, err)
				require.NotNil(t, selSticky)
				require.NotNil(t, selSticky.Account)
				selSticky.Account.Extra["mut_sched_sticky"] = worker*100 + i
				selSticky.Account.Credentials["mut_sched_sticky"] = worker*100 + i

				selLB, _, err := openaiSched.Select(ctx, OpenAIAccountScheduleRequest{
					Platform:       PlatformOpenAI,
					RequestedModel: "gpt-5",
				})
				require.NoError(t, err)
				require.NotNil(t, selLB)
				require.NotNil(t, selLB.Account)
				selLB.Account.Extra["mut_sched_lb"] = worker*100 + i
				selLB.Account.Credentials["mut_sched_lb"] = worker*100 + i

				accGemini, err := geminiSvc.SelectAccountForModelWithExclusions(ctx, nil, "sess-gemini", "gemini-2.5-pro", nil)
				require.NoError(t, err)
				require.NotNil(t, accGemini)
				accGemini.Extra["mut_gemini"] = worker*100 + i
				accGemini.Credentials["mut_gemini"] = worker*100 + i
			}
		}(g)
	}
	wg.Wait()

	cachedOpenAI, err := snapshot.getAccountSnapshotReadOnly(ctx, openaiAcct.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"origin": "immutable"}, cachedOpenAI.Extra)
	require.NotContains(t, cachedOpenAI.Credentials, "mut_sticky")
	require.NotContains(t, cachedOpenAI.Credentials, "mut_sched_sticky")
	require.NotContains(t, cachedOpenAI.Credentials, "mut_sched_lb")
	require.NotContains(t, cachedOpenAI.Credentials, "mutated_by_token_check")

	cachedGemini, err := snapshot.getAccountSnapshotReadOnly(ctx, geminiAcct.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"origin": "immutable"}, cachedGemini.Extra)
	require.NotContains(t, cachedGemini.Credentials, "mut_gemini")
}

func BenchmarkHotpathV3_RestoreToolNamesInBytes(b *testing.B) {
	chunk := []byte(`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"The quick brown fox jumps over the lazy dog without tool rewrites."}}`)
	b.ReportAllocs()
	b.SetBytes(int64(len(chunk)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := restoreToolNamesInBytes(chunk, nil)
		if len(out) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkHotpathV3_SkipSafeJSONStringRun(b *testing.B) {
	payload := append([]byte(`"`), bytes.Repeat([]byte("ordinary ascii json prompt text for swar scanning 0123456789 "), 1024)...)
	payload = append(payload, '"')
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		end := skipSafeJSONStringRun(payload, 1)
		if end != len(payload)-1 {
			b.Fatalf("unexpected end %d", end)
		}
	}
}

func BenchmarkHotpathV3_AccountLoadBatchCacheKey(b *testing.B) {
	accounts := make([]AccountWithConcurrency, 64)
	for i := range accounts {
		accounts[i] = AccountWithConcurrency{ID: int64(1000 + i*7), MaxConcurrency: 5}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if k := accountLoadBatchCacheKey(accounts); k == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkHotpathV3_NormalizeStrictChatDeveloperRoles(b *testing.B) {
	var sb strings.Builder
	_, _ = sb.WriteString(`{"model":"deepseek-chat","messages":[{"role":"developer","content":"system rules"}`)
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&sb, `,{"role":"user","content":%q},{"role":"assistant","content":%q}`,
			strings.Repeat("user turn prompt text ", 30),
			strings.Repeat("assistant response text ", 30),
		)
	}
	_, _ = sb.WriteString(`],"stream":true}`)
	body := []byte(sb.String())
	acct := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := normalizeStrictChatDeveloperRoles(acct, "https://api.deepseek.com/v1/chat/completions", body)
		if err != nil || len(out) == 0 {
			b.Fatalf("unexpected err=%v", err)
		}
	}
}

func BenchmarkHotpathV3_StripAnthropicMessageOutputConfig(b *testing.B) {
	var sb strings.Builder
	_, _ = sb.WriteString(`{"model":"claude-opus-5","output_config":{"effort":"high"},"messages":[{"role":"system","content":"","output_config":{"effort":"low"}}`)
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&sb, `,{"role":"user","content":%q},{"role":"assistant","content":%q}`,
			strings.Repeat("user turn prompt text ", 30),
			strings.Repeat("assistant response text ", 30),
		)
	}
	_, _ = sb.WriteString(`]}`)
	body := []byte(sb.String())
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, changed := stripAnthropicMessageOutputConfigUnlessBeta(body, "")
		if !changed || len(out) == 0 {
			b.Fatal("expected rewrite")
		}
	}
}

func BenchmarkHotpathV3_AnthropicPassthroughSSEStream(b *testing.B) {
	gin.SetMode(gin.TestMode)
	var sb strings.Builder
	_, _ = sb.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_bench\",\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":500}}}\n\n")
	_, _ = sb.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&sb, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Token %d streaming content for passthrough benchmark.\"}}\n\n", i)
	}
	_, _ = sb.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
	_, _ = sb.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":400}}\n\n")
	_, _ = sb.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	streamPayload := []byte(sb.String())

	svc := &GatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				StreamDataIntervalTimeout: 30,
				StreamKeepaliveInterval:   15,
			},
		},
	}
	acct := &Account{ID: 10, Name: "anthropic-bench", Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	b.ReportAllocs()
	b.SetBytes(int64(len(streamPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c, _ := gin.CreateTestContext(&discardFlushResponseWriter{header: make(http.Header)})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewReader(streamPayload)),
		}
		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, acct, time.Now(), "claude-sonnet-4-6")
		if err != nil || res == nil || res.usage.OutputTokens != 400 {
			b.Fatalf("unexpected err=%v res=%+v", err, res)
		}
	}
}

func BenchmarkHotpathV3_StreamRawChatCompletionsAsync(b *testing.B) {
	gin.SetMode(gin.TestMode)
	var sb strings.Builder
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&sb, "data: {\"id\":\"chatcmpl_1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-5\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"chunk %d payload text \"},\"finish_reason\":null}]}\n\n", i)
	}
	_, _ = sb.WriteString("data: {\"id\":\"chatcmpl_1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-5\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":500,\"total_tokens\":600}}\n\n")
	_, _ = sb.WriteString("data: [DONE]\n\n")
	streamPayload := []byte(sb.String())

	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				StreamDataIntervalTimeout: 30,
				StreamKeepaliveInterval:   15,
			},
		},
	}
	acct := rawChatCompletionsTestAccount()
	b.ReportAllocs()
	b.SetBytes(int64(len(streamPayload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c, _ := gin.CreateTestContext(&discardFlushResponseWriter{header: make(http.Header)})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewReader(streamPayload)),
		}
		res, err := svc.streamRawChatCompletions(c, resp, acct, "gpt-5", "gpt-5", "gpt-5", nil, nil, time.Now(), 256)
		if err != nil || res == nil || res.Usage.OutputTokens != 500 {
			b.Fatalf("unexpected err=%v res=%+v", err, res)
		}
	}
}

func BenchmarkHotpathV3_APIKeyGetByKeyAndTouchL1(b *testing.B) {
	l1, err := ristretto.NewCache(&ristretto.Config{NumCounters: 1000, MaxCost: 1000, BufferItems: 64})
	require.NoError(b, err)
	defer l1.Close()

	key := "test-hotpath-v3-bench-key-" + strconv.Itoa(42)
	groupID := int64(5)
	svc := &APIKeyService{
		authCacheL1:       l1,
		lastUsedScheduler: func(int64) {},
		authCfg: apiKeyAuthCacheConfig{
			l1Size:       1000,
			l1TTL:        time.Minute,
			singleflight: true,
		},
	}
	entry := &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{
			Version:            apiKeyAuthSnapshotVersion,
			APIKeyID:           42,
			UserID:             99,
			GroupID:            &groupID,
			TeamIdentityLoaded: true,
			Status:             StatusActive,
			User:               APIKeyAuthUserSnapshot{ID: 99, Status: StatusActive},
			Group: &APIKeyAuthGroupSnapshot{
				ID:                         groupID,
				Platform:                   PlatformOpenAI,
				Status:                     StatusActive,
				VideoModelPrices:           map[string]map[string]float64{VideoPriceFamilyGrokImagineVideo: {"720p": 0.2}},
				videoModelPricesNormalized: true,
			},
		},
	}
	svc.setAuthCacheL1(svc.authCacheKey(key), entry)
	l1.Wait()
	_ = svc.TouchLastUsed(context.Background(), 42)

	b.Run("GetByKey_L1Hit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			got, err := svc.GetByKey(context.Background(), key)
			if err != nil || got == nil {
				b.Fatalf("unexpected err=%v", err)
			}
		}
	})

	b.Run("TouchLastUsed_L1Debounced", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := svc.TouchLastUsed(context.Background(), 42); err != nil {
				b.Fatal(err)
			}
		}
	})
}

type discardFlushResponseWriter struct {
	header http.Header
	status int
}

func (w *discardFlushResponseWriter) Header() http.Header         { return w.header }
func (w *discardFlushResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardFlushResponseWriter) WriteHeader(code int)        { w.status = code }
func (w *discardFlushResponseWriter) Flush()                      {}

var _ json.Marshaler = (*json.RawMessage)(nil)
