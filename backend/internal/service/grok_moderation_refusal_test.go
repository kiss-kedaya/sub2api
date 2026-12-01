package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIsGrokModerationRefusalFailureRequiresReal403(t *testing.T) {
	body := []byte(`{"error":{"message":"I'm sorry, I can't help with that request. Failed check: SAFETY_CHECK_TYPE"}}`)
	for _, status := range []int{400, 401, 403, 429, 500, 502, 529} {
		err := &UpstreamFailoverError{StatusCode: status, ResponseBody: body}
		require.Equal(t, status == 403, IsGrokModerationRefusalFailure(PlatformGrok, body, err))
	}
	require.False(t, IsGrokModerationRefusalFailure(PlatformGrok, body, nil))
	require.False(t, IsGrokModerationRefusalFailure(PlatformGrok, body, errors.New(string(body))))
	require.True(t, IsGrokModerationRefusalFailure(PlatformGrok, body, errors.New(grokContentPolicyRejectionPrefix+string(body))))
	require.True(t, IsGrokModerationRefusalFailure(PlatformGrok, []byte(`{"status":403,"error":{"message":"I'm sorry, I can't help with that request."}}`), nil))
	require.False(t, IsGrokModerationRefusalFailure(PlatformGrok, []byte(`{"status":500,"error":{"message":"I'm sorry, I can't help with that request."}}`), nil))
	require.False(t, IsGrokModerationRefusalFailure(PlatformOpenAI, body, &UpstreamFailoverError{StatusCode: 403, ResponseBody: body}))
}

func TestGrokAccountSuspensionOverridesRefusalText(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"Your account has been suspended. I'm sorry, I can't help with that request. Failed check: SAFETY_CHECK_TYPE"}}`,
		`{"error":{"code":"account_suspended","message":"I'm sorry, I can't help with that request. Failed check: SAFETY_CHECK_TYPE"}}`,
	} {
		require.False(t, IsGrokModerationRefusalResponse(PlatformGrok, http.StatusForbidden, []byte(body)), body)
		require.False(t, IsGrokModerationRefusalFailure(PlatformGrok, nil, &UpstreamFailoverError{
			StatusCode: http.StatusForbidden, ResponseBody: []byte(body),
		}), body)
	}
}

func TestGrokModerationRefusalProtocolStatusRequiresIntegerJSONNumber(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int
	}{
		{name: "integer status", body: `{"status":403}`, want: http.StatusForbidden},
		{name: "nested integer status", body: `{"response":{"error":{"status_code":403}}}`, want: http.StatusForbidden},
		{name: "string status", body: `{"status":"403"}`},
		{name: "fractional status", body: `{"status":403.0}`},
		{name: "exponent status", body: `{"status":4.03e2}`},
		{name: "boolean status", body: `{"status":true}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, grokModerationRefusalProtocolStatus([]byte(tt.body)))
		})
	}
	for _, body := range []string{
		`{"status":"403","error":{"message":"text is sensitive"}}`,
		`{"status":403.0,"error":{"message":"text is sensitive"}}`,
		`{"status":4.03e2,"error":{"message":"text is sensitive"}}`,
	} {
		require.False(t, IsGrokModerationRefusalFailure(PlatformGrok, []byte(body), nil), body)
	}
}

func TestIsGrokModerationRefusal(t *testing.T) {
	if !IsGrokModerationRefusal(PlatformGrok, []byte(`status_code=403, I'm sorry, I can't help with that request.`)) {
		t.Fatal("expected Grok refusal to match")
	}
	if !IsGrokModerationRefusal(PlatformGrok, []byte(`I'M SORRY, I CAN'T HELP WITH THAT REQUEST.`)) {
		t.Fatal("expected case-insensitive refusal to match")
	}
	if IsGrokModerationRefusal(PlatformGrok, []byte(`I'm sorry`)) {
		t.Fatal("incomplete refusal must not match")
	}
	if IsGrokModerationRefusal(PlatformGrok, []byte(`I'm sorry, I can't help`)) {
		t.Fatal("truncated refusal must not match")
	}
	if IsGrokModerationRefusal(PlatformOpenAI, []byte(`I'm sorry`)) {
		t.Fatal("non-Grok refusal must not match")
	}
	if IsGrokModerationRefusal(PlatformGrok, []byte(`upstream error`)) {
		t.Fatal("ordinary upstream error must not match")
	}
}

func TestIsGrokModerationRefusalResponseRequiresHTTP403(t *testing.T) {
	body := []byte(`{"error":{"message":"text is sensitive"}}`)
	require.True(t, IsGrokModerationRefusalResponse(PlatformGrok, http.StatusForbidden, body))
	require.False(t, IsGrokModerationRefusalResponse(PlatformGrok, http.StatusTooManyRequests, body))
	require.False(t, IsGrokModerationRefusalResponse(PlatformGrok, http.StatusInternalServerError, body))
	require.False(t, IsGrokModerationRefusalResponse(PlatformOpenAI, http.StatusForbidden, body))
}

func TestPrepareGrokModerationRefusalResult(t *testing.T) {
	result := PrepareGrokModerationRefusalResult(nil, "grok-4", GrokModerationRefusalBilledCost(nil))
	if result.Model != "grok-4" || result.UpstreamModel != "grok-4" || result.NonBillableUpstreamError || result.ForcedBillingCost != 0.1 || !result.ForceBalanceBilling {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestGrokModerationRefusalBilledCostUsesGroupOverride(t *testing.T) {
	cases := []struct {
		name  string
		group *Group
		want  float64
	}{
		{"nil group falls back to 0.1", nil, 0.1},
		{"unset override falls back to 0.1", &Group{}, 0.1},
		{"explicit 0 disables", &Group{GrokModerationRefusalPrice: ptrGrokPrice(0)}, 0},
		{"custom price", &Group{GrokModerationRefusalPrice: ptrGrokPrice(0.5)}, 0.5},
		{"negative clamps to 0", &Group{GrokModerationRefusalPrice: ptrGrokPrice(-1)}, 0},
	}
	for _, tc := range cases {
		got := GrokModerationRefusalBilledCost(tc.group)
		if math.Abs(got-tc.want) > 1e-12 {
			t.Fatalf("%s: want=%v got=%v", tc.name, tc.want, got)
		}
	}

	result := PrepareGrokModerationRefusalResult(nil, "grok-4", 0.5)
	if math.Abs(result.ForcedBillingCost-0.5) > 1e-12 || !result.ForceBalanceBilling {
		t.Fatalf("unexpected result: %+v", result)
	}

	disabled := PrepareGrokModerationRefusalResult(nil, "grok-4", 0)
	if disabled.ForcedBillingCost != 0 || disabled.ForceBalanceBilling {
		t.Fatalf("explicit zero must not force billing: %+v", disabled)
	}
}

func TestPrepareGrokModerationRefusalOpenAIResult(t *testing.T) {
	result := PrepareGrokModerationRefusalOpenAIResult(nil, "grok-4.7", 0.25)
	if result.Model != "grok-4.7" || result.UpstreamModel != "grok-4.7" ||
		result.NonBillableUpstreamError || math.Abs(result.ForcedBillingCost-0.25) > 1e-12 || !result.ForceBalanceBilling {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func ptrGrokPrice(v float64) *float64 { return &v }

func TestGrokModerationRefusalPriceSurvivesSnapshotAndCopy(t *testing.T) {
	svc := &APIKeyService{}
	for _, tc := range []struct {
		name     string
		price    *float64
		wantCost float64
	}{
		{name: "nil uses default", price: nil, wantCost: 0.1},
		{name: "explicit zero disables", price: ptrGrokPrice(0), wantCost: 0},
		{name: "custom price", price: ptrGrokPrice(0.25), wantCost: 0.25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := &Group{ID: 25, Platform: PlatformGrok, GrokModerationRefusalPrice: tc.price}
			key := &APIKey{Group: group, GroupID: &group.ID, User: &User{ID: 1}}
			snapshot := svc.snapshotFromAPIKey(t.Context(), key)
			require.NotNil(t, snapshot)
			require.NotNil(t, snapshot.Group)
			require.True(t, snapshot.Group.GrokModerationRefusalConfigLoaded)

			encoded, err := json.Marshal(snapshot)
			require.NoError(t, err)
			var decoded APIKeyAuthSnapshot
			require.NoError(t, json.Unmarshal(encoded, &decoded))

			loaded, used, err := svc.applyAuthCacheEntry("local-auth-fixture", &APIKeyAuthCacheEntry{Snapshot: &decoded})
			require.NoError(t, err)
			require.True(t, used)
			require.NotNil(t, loaded)
			require.NotNil(t, loaded.Group)
			require.Equal(t, tc.price, loaded.Group.GrokModerationRefusalPrice)
			require.InDelta(t, tc.wantCost, GrokModerationRefusalBilledCost(loaded.Group), 1e-12)

			for _, clone := range []*Group{cloneSchedulerGroup(group), cloneGroupForDuplicate(group, "local-copy")} {
				require.Equal(t, tc.price, clone.GrokModerationRefusalPrice)
				require.InDelta(t, tc.wantCost, GrokModerationRefusalBilledCost(clone), 1e-12)
				if tc.price != nil {
					require.NotSame(t, tc.price, clone.GrokModerationRefusalPrice)
				}
			}
		})
	}

	// Rolling upgrade guard: legacy Grok snapshots written before this fix lack
	// grok_moderation_refusal_config_loaded and must miss cache to reload from DB.
	var legacyGrok APIKeyAuthGroupSnapshot
	require.NoError(t, json.Unmarshal([]byte(`{"id":25,"platform":"grok"}`), &legacyGrok))
	require.Nil(t, legacyGrok.GrokModerationRefusalPrice)
	require.False(t, legacyGrok.GrokModerationRefusalConfigLoaded)
	_, used, err := svc.applyAuthCacheEntry("local-auth-fixture", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{Version: apiKeyAuthSnapshotVersion, TeamIdentityLoaded: true, Group: &legacyGrok},
	})
	require.NoError(t, err)
	require.False(t, used, "legacy Grok snapshots without grok_moderation_refusal_config_loaded must reload from DB")

	// Non-Grok snapshots without grok_moderation_refusal_config_loaded remain valid.
	var legacyOpenAI APIKeyAuthGroupSnapshot
	require.NoError(t, json.Unmarshal([]byte(`{"id":1,"platform":"openai"}`), &legacyOpenAI))
	loadedOpenAI, used, err := svc.applyAuthCacheEntry("local-auth-fixture", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{Version: apiKeyAuthSnapshotVersion, TeamIdentityLoaded: true, Group: &legacyOpenAI},
	})
	require.NoError(t, err)
	require.True(t, used)
	require.NotNil(t, loadedOpenAI)

	// Explicit 0 in GrokModerationRefusalPrice counts as a hydrated pricing field.
	require.False(t, groupMediaPricingLooksIncomplete(&Group{GrokModerationRefusalPrice: ptrGrokPrice(0)}))
}

func TestIsGrokPlatformContentPolicyRejection(t *testing.T) {
	if !IsGrokPlatformContentPolicyRejection(PlatformGrok,
		errors.New("grok content policy rejection: text is sensitive")) {
		t.Fatal("expected content policy rejection to match")
	}
	if IsGrokPlatformContentPolicyRejection(PlatformOpenAI,
		errors.New("grok content policy rejection: x")) {
		t.Fatal("non-Grok platform must not match")
	}
	if IsGrokPlatformContentPolicyRejection(PlatformGrok, errors.New("some other error")) {
		t.Fatal("unrelated error must not match")
	}
	if IsGrokPlatformContentPolicyRejection(PlatformGrok, nil) {
		t.Fatal("nil error must not match")
	}
}

func TestIsGlobalIPBlacklistRejection(t *testing.T) {
	require.True(t, IsGlobalIPBlacklistResponse([]byte(`{"message":"blocked by global ip blacklist"}`)))
	require.True(t, IsGlobalIPBlacklistRejection(&UpstreamFailoverError{
		StatusCode:   403,
		ResponseBody: []byte(`{"message":"Blocked by Global IP Blacklist"}`),
	}))
	require.True(t, IsGlobalIPBlacklistRejection(errors.New("upstream rejected: blocked by global ip blacklist")))
	require.False(t, IsGlobalIPBlacklistResponse([]byte(`{"message":"forbidden"}`)))
	require.False(t, IsGlobalIPBlacklistRejection(nil))
}

func TestGrokModerationSessionHashIsolation(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	key := &APIKey{User: &User{ID: 77}}
	require.Empty(t, GrokModerationSessionHash(c, key, []byte(`{"model":"grok-4.7"}`)))
	c.Request.Header.Set("Session_id", "conversation")
	require.Equal(t, GrokModerationSessionHash(c, key, nil), GrokModerationSessionHash(c, &APIKey{UserID: 77}, nil))
	require.NotEqual(t, GrokModerationSessionHash(c, key, nil), GrokModerationSessionHash(c, &APIKey{UserID: 78}, nil))
	require.Empty(t, GrokModerationSessionHash(c, &APIKey{}, nil))
}

func TestGrokModerationSessionHashUsesConversationIdentityNotCacheKey(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	key := &APIKey{UserID: 77}
	first := []byte(`{"model":"grok-4.7","prompt_cache_key":"shared-cache","input":"conversation A"}`)
	second := []byte(`{"model":"grok-4.7","prompt_cache_key":"shared-cache","input":"conversation B"}`)
	require.Empty(t, GrokModerationSessionHash(c, key, first))
	require.Empty(t, GrokModerationSessionHash(c, key, second))
	require.NotEqual(t, grokModerationTranscriptKeys(key, first, true), grokModerationTranscriptKeys(key, second, true),
		"reused prompt_cache_key must not merge unrelated conversation transcripts")

	c.Request.Header.Set(grokConversationIDHeader, "native-conversation")
	grokHash := GrokModerationSessionHash(c, key, []byte(`{"model":"grok-4.7","input":"turn 1"}`))
	nonGrokHash := GrokModerationSessionHash(c, key, []byte(`{"model":"gpt-5.6-sol","input":"turn 2"}`))
	require.NotEmpty(t, grokHash)
	require.Equal(t, grokHash, nonGrokHash, "Grok conversation identity must persist after switching model family")

	c.Request.Header.Del(grokConversationIDHeader)
	previousResponseID := []byte(`{"model":"gpt-5.6-sol","previous_response_id":"resp_0123456789abcdef","input":"continue"}`)
	require.NotEmpty(t, GrokModerationSessionHash(c, key, previousResponseID),
		"response IDs are stable conversation identifiers even after a model switch")
}

func TestGrokModerationTranscriptMatchesContinuationWithoutBlockingSharedGreeting(t *testing.T) {
	key := &APIKey{UserID: 77}
	refused := []byte(`{"model":"grok-4.7","prompt_cache_key":"shared-cache","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"history A"},{"role":"user","content":"refused turn"}]}`)
	continuation := []byte(`{"model":"grok-4.6","prompt_cache_key":"shared-cache","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"history A"},{"role":"user","content":"refused turn"},{"role":"user","content":"continue"}]}`)
	otherConversation := []byte(`{"model":"grok-4.6","prompt_cache_key":"shared-cache","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"history B"},{"role":"user","content":"ordinary request"}]}`)
	written := grokModerationTranscriptKeys(key, refused, true)
	require.NotEmpty(t, written)
	for _, stored := range written {
		require.Contains(t, grokModerationTranscriptKeys(key, continuation, false), stored)
		require.NotContains(t, grokModerationTranscriptKeys(key, otherConversation, false), stored)
		require.NotContains(t, grokModerationTranscriptKeys(&APIKey{UserID: 78}, continuation, false), stored)
	}
}

type fakeFirstTurnBlockStore struct {
	comboCacheAndStore
	scopeStates map[string]CyberSessionScopeState
	scopeCalls  int
	findCalls   int
	setCalls    int
	lastKeys    []string
	lastFP      string
}

var _ GatewayCache = (*fakeFirstTurnBlockStore)(nil)
var _ CyberSessionFirstTurnBlockStore = (*fakeFirstTurnBlockStore)(nil)

func (f *fakeFirstTurnBlockStore) SetCyberSessionBlockedWithFirstTurn(ctx context.Context, scopeKey string, keys []string, firstTurnFP string, ttl time.Duration) error {
	f.setCalls++
	f.lastKeys = append([]string(nil), keys...)
	f.lastFP = firstTurnFP
	if err := f.store.SetCyberSessionBlocked(ctx, scopeKey, keys, ttl); err != nil {
		return err
	}
	if f.scopeStates == nil {
		f.scopeStates = map[string]CyberSessionScopeState{}
	}
	cur := f.scopeStates[scopeKey]
	if firstTurnFP == "" || (cur.Active && !cur.HasCompleteFirstTurnSet) {
		f.scopeStates[scopeKey] = CyberSessionScopeState{Active: true, HasCompleteFirstTurnSet: false}
		return nil
	}
	nextSet := make(map[string]struct{}, len(cur.FirstTurns)+1)
	for k := range cur.FirstTurns {
		nextSet[k] = struct{}{}
	}
	nextSet[firstTurnFP] = struct{}{}
	f.scopeStates[scopeKey] = CyberSessionScopeState{
		Active:                  true,
		HasCompleteFirstTurnSet: true,
		FirstTurns:              nextSet,
	}
	return nil
}

func (f *fakeFirstTurnBlockStore) GetCyberSessionScopeState(_ context.Context, scopeKey string) (CyberSessionScopeState, error) {
	f.scopeCalls++
	return f.scopeStates[scopeKey], nil
}

func (f *fakeFirstTurnBlockStore) FindCyberSessionBlocked(ctx context.Context, keys []string) (string, error) {
	f.findCalls++
	return f.store.FindCyberSessionBlocked(ctx, keys)
}

func TestGrokModerationFirstTurnFastPathSkipsMGETForUnrelatedConversations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &fakeFirstTurnBlockStore{}
	svc := &OpenAIGatewayService{cache: store}
	key := &APIKey{UserID: 3076}
	ctx := context.Background()

	sharedSystem := map[string]string{"role": "system", "content": "You are a relay assistant."}
	refused, err := json.Marshal(map[string]any{
		"model": "grok-4.7",
		"messages": []any{
			sharedSystem,
			map[string]string{"role": "user", "content": "conversation A turn 1"},
			map[string]string{"role": "assistant", "content": "reply A1"},
			map[string]string{"role": "user", "content": "refused prompt"},
		},
	})
	require.NoError(t, err)
	continuation, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-4",
		"messages": []any{
			sharedSystem,
			map[string]string{"role": "user", "content": "conversation A turn 1"},
			map[string]string{"role": "assistant", "content": "reply A1"},
			map[string]string{"role": "user", "content": "refused prompt"},
			map[string]string{"role": "user", "content": "please continue on another model"},
		},
	})
	require.NoError(t, err)
	rewrittenLast, err := json.Marshal(map[string]any{
		"model": "gpt-5.6-sol",
		"messages": []any{
			sharedSystem,
			map[string]string{"role": "user", "content": "conversation A turn 1"},
			map[string]string{"role": "assistant", "content": "reply A1"},
			map[string]string{"role": "user", "content": "rephrased refused prompt"},
		},
	})
	require.NoError(t, err)

	// Build a 256-turn unrelated conversation with the exact same shared system prompt.
	unrelatedMsgs := make([]map[string]string, 0, 256)
	unrelatedMsgs = append(unrelatedMsgs, sharedSystem)
	for i := 0; i < 255; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		unrelatedMsgs = append(unrelatedMsgs, map[string]string{
			"role":    role,
			"content": "unrelated conversation B turn " + strconv.Itoa(i),
		})
	}
	unrelated, err := json.Marshal(map[string]any{
		"model":    "gpt-5.6-sol",
		"messages": unrelatedMsgs,
	})
	require.NoError(t, err)

	// Precompute -> BlockGrokModerationRefusedKeys path must strip marker before storing exact keys.
	precomputed := PrecomputeGrokModerationTranscriptKeys(key, refused)
	require.NotEmpty(t, precomputed)
	svc.BlockGrokModerationRefusedKeys(ctx, key, precomputed)
	require.Equal(t, 1, store.setCalls)
	require.NotEmpty(t, store.lastFP)
	for _, k := range store.lastKeys {
		require.False(t, strings.HasPrefix(k, grokModerationFirstTurnMarkerPrefix), "marker must never be written as a transcript block key")
	}

	// Unrelated 256-turn conversation must miss first-turn filter and make ZERO FindCyberSessionBlocked calls.
	prevMin := bodyTopMinBytes.Swap(1)
	t.Cleanup(func() { bodyTopMinBytes.Store(prevMin) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	require.False(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, key, unrelated))
	require.Equal(t, 0, store.findCalls, "unrelated conversation must not trigger full transcript MGET")

	// System-only / unanchored body must also skip FindCyberSessionBlocked.
	unanchored := []byte(`{"model":"gpt-5.6-sol","messages":[{"role":"system","content":"sys only"}]}`)
	require.False(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, key, unanchored))
	require.Equal(t, 0, store.findCalls)

	// Refused resend, cross-model continuation, and rewritten last turn must all be blocked.
	require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, refused))
	require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, continuation))
	require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, rewrittenLast))
	require.Equal(t, 3, store.findCalls)
}

func TestGrokModerationFirstTurnNonStandardPrefixesAndLegacyFallbackNeverBypass(t *testing.T) {
	ctx := context.Background()
	key := &APIKey{UserID: 7055}

	t.Run("assistant before first user matches preLatestUserKey via safe fallback", func(t *testing.T) {
		store := &fakeFirstTurnBlockStore{}
		svc := &OpenAIGatewayService{cache: store}
		refused := []byte(`{"model":"grok-4.7","messages":[{"role":"assistant","content":"opening"},{"role":"user","content":"bad"}]}`)
		rewritten := []byte(`{"model":"gpt-5.6-sol","messages":[{"role":"assistant","content":"opening"},{"role":"user","content":"different"}]}`)

		svc.BlockGrokModerationRefusedRequest(ctx, nil, key, refused)
		require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, rewritten))
	})

	t.Run("string input refused then wrapped as bare array string falls back safely", func(t *testing.T) {
		store := &fakeFirstTurnBlockStore{}
		svc := &OpenAIGatewayService{cache: store}
		refused := []byte(`{"model":"grok-4.7","input":"forbidden seed"}`)
		wrapped := []byte(`{"model":"gpt-5.6-sol","input":["forbidden seed",{"role":"user","content":"follow up"}]}`)

		svc.BlockGrokModerationRefusedRequest(ctx, nil, key, refused)
		require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, refused))
		require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, wrapped))
	})

	t.Run("legacy scope without complete first-turn set always runs full lookup", func(t *testing.T) {
		store := &fakeFirstTurnBlockStore{}
		svc := &OpenAIGatewayService{cache: store}
		refused := []byte(`{"model":"grok-4.7","messages":[{"role":"user","content":"legacy turn"}]}`)

		// Simulate old v2.4.11 write (legacy scope without first-turn set).
		rawKeys := grokModerationTranscriptKeys(key, refused, true)
		require.NoError(t, store.SetCyberSessionBlocked(ctx, grokModerationTranscriptScope(key), rawKeys, time.Hour))
		store.scopeStates = map[string]CyberSessionScopeState{
			grokModerationTranscriptScope(key): {Active: true, HasCompleteFirstTurnSet: false},
		}

		require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, nil, key, refused))
		require.Equal(t, 1, store.findCalls)
	})

	t.Run("first-turn fingerprint parity across envelopes, escaped keys, and key reordering", func(t *testing.T) {
		prevMin := bodyTopMinBytes.Swap(1)
		t.Cleanup(func() { bodyTopMinBytes.Store(prevMin) })
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		cases := []struct {
			name string
			a    string
			b    string
		}{
			{
				name: "reordered keys and whitespace",
				a:    `{"instructions":"be concise","messages":[{"role":"system","content":"S"},{"content":"hello","role":"user"},{"role":"assistant","content":"A"}]}`,
				b:    `{ "messages" : [ { "content": "S", "role": "system" }, { "role": "user", "content": "hello" }, { "role": "assistant", "content": "DIFFERENT" } ], "instructions": "be concise" }`,
			},
			{
				name: "websocket response.create envelope",
				a:    `{"type":"response.create","response":{"instructions":"ws","input":[{"role":"user","content":"u1"},{"role":"assistant","content":"a1"}]}}`,
				b:    `{"instructions":"ws","input":[{"role":"user","content":"u1"},{"role":"assistant","content":"a2"}]}`,
			},
			{
				name: "escaped top-level key",
				a:    `{"\u006dessages":[{"role":"user","content":"escaped"},{"role":"assistant","content":"a1"}]}`,
				b:    `{"messages":[{"role":"user","content":"escaped"},{"role":"assistant","content":"a2"}]}`,
			},
			{
				name: "responses input_text anchor",
				a:    `{"input":[{"type":"input_text","text":"anchor text"},{"type":"output_text","text":"out1"}]}`,
				b:    `{"input":[{"text":"anchor text","type":"input_text"},{"type":"output_text","text":"out2"}]}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, fpWriteA := grokModerationWritePlan(key, []byte(tc.a))
				require.NotEmpty(t, fpWriteA)
				fpLookupA, needFullA := deriveOpenAICyberTranscriptFirstTurn(c, key.UserID, []byte(tc.a))
				require.False(t, needFullA)
				require.Equal(t, fpWriteA, fpLookupA)

				fpLookupB, needFullB := deriveOpenAICyberTranscriptFirstTurn(c, key.UserID, []byte(tc.b))
				require.False(t, needFullB)
				require.Equal(t, fpWriteA, fpLookupB)
			})
		}
	})
}

func BenchmarkGrokModerationFirstTurnVsFull_256Turns(b *testing.B) {
	gin.SetMode(gin.TestMode)
	key := &APIKey{UserID: 3076}
	msgs := make([]map[string]string, 0, 256)
	msgs = append(msgs, map[string]string{"role": "system", "content": strings.Repeat("system instruction rule ", 40)})
	for i := 0; i < 255; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, map[string]string{
			"role":    role,
			"content": strings.Repeat("turn payload text "+strconv.Itoa(i)+" ", 30),
		})
	}
	body, err := json.Marshal(map[string]any{"model": "gpt-5.6-sol", "messages": msgs})
	require.NoError(b, err)

	b.Run("full_256turn_grokModerationTranscriptKeys", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			keys := grokModerationTranscriptKeys(key, body, false)
			if len(keys) == 0 {
				b.Fatal("empty keys")
			}
		}
	})

	b.Run("first_turn_fingerprint_cold", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			fp, needFull := deriveOpenAICyberTranscriptFirstTurn(nil, key.UserID, body)
			if needFull || fp == "" {
				b.Fatal("unexpected fallback")
			}
		}
	})

	b.Run("first_turn_fingerprint_warm_RequestBodyTop", func(b *testing.B) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		_ = RequestBodyTop(c, body).Get("model")
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			fp, needFull := deriveOpenAICyberTranscriptFirstTurn(c, key.UserID, body)
			if needFull || fp == "" {
				b.Fatal("unexpected fallback")
			}
		}
	})
}
