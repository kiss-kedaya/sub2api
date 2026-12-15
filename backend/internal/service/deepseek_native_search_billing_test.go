//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDeepSeekNativeResponsesWebSearchAndOpenPageHaveNoToolFee(t *testing.T) {
	gin.SetMode(gin.TestMode)

	singleOpenPageJSON := `{
		"id":"resp_ds_page1",
		"object":"response",
		"model":"deepseek-v4.1-flash-1214",
		"status":"completed",
		"output":[
			{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com/a"}},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"summary"}]}
		],
		"usage":{"input_tokens":100,"output_tokens":50}
	}`
	twoOpenPagesSSE := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_ds_page2","status":"in_progress"}}`,
		"",
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com/a"}}}`,
		"",
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"web_search_call","id":"ws_2","status":"completed","action":{"type":"open_page","url":"https://example.com/b"}}}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_ds_page2","status":"completed","output":[{"type":"web_search_call","id":"ws_1","status":"completed"},{"type":"web_search_call","id":"ws_2","status":"completed"}],"usage":{"input_tokens":200,"output_tokens":80}}}`,
		"",
	}, "\n")

	for _, tc := range []struct {
		name        string
		platform    string
		stream      bool
		passthrough bool
		wantCount   int
	}{
		{"deepseek_nonstream_forward_single_open_page", PlatformDeepseek, false, false, 0},
		{"deepseek_nonstream_passthrough_single_open_page", PlatformDeepseek, false, true, 0},
		{"deepseek_stream_forward_two_open_pages", PlatformDeepseek, true, false, 0},
		{"deepseek_stream_passthrough_two_open_pages", PlatformDeepseek, true, true, 0},
		{"openai_nonstream_passthrough_still_counts", PlatformOpenAI, false, true, 1},
		{"openai_stream_passthrough_still_counts", PlatformOpenAI, true, true, 2},
		{"grok_stream_forward_still_counts", PlatformGrok, true, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			svc := &OpenAIGatewayService{
				cfg: &config.Config{Gateway: config.GatewayConfig{
					MaxLineSize: defaultMaxLineSize,
				}},
				toolCorrector: NewCodexToolCorrector(),
			}
			account := &Account{ID: 101, Name: "ds-native-test", Platform: tc.platform, Type: AccountTypeAPIKey}

			if tc.stream {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(twoOpenPagesSSE)),
				}
				if tc.passthrough {
					res, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "deepseek-v4.1-flash-1214", "deepseek-v4.1-flash-1214")
					require.NoError(t, err)
					require.Equal(t, tc.wantCount, res.searchCount)
				} else {
					res, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "deepseek-v4.1-flash-1214", "deepseek-v4.1-flash-1214")
					require.NoError(t, err)
					require.Equal(t, tc.wantCount, res.searchCount)
				}
				return
			}

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(singleOpenPageJSON)),
			}
			if tc.passthrough {
				res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, account, "deepseek-v4.1-flash-1214", "deepseek-v4.1-flash-1214")
				require.NoError(t, err)
				require.Equal(t, tc.wantCount, res.searchCount)
			} else {
				res, err := svc.handleNonStreamingResponse(context.Background(), resp, c, account, "deepseek-v4.1-flash-1214", "deepseek-v4.1-flash-1214")
				require.NoError(t, err)
				require.Equal(t, tc.wantCount, res.searchCount)
			}
		})
	}
}

func TestDeepSeekNativeSearchBillingDefenseInDepth(t *testing.T) {
	billing := newTestBillingService()
	dsGroup := &Group{
		ID:                  36,
		Platform:            PlatformDeepseek,
		RateMultiplier:      0.30,
		ToolRateIndependent: true,
		ToolRateMultiplier:  0.30,
	}
	dsKey := &APIKey{ID: 77, GroupID: &dsGroup.ID, Group: dsGroup}
	dsAccount := &Account{ID: 901, Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
	tokens := UsageTokens{InputTokens: 1000, OutputTokens: 500}

	baseline, err := billing.CalculateCost("gpt-5.1", tokens, 0.30)
	require.NoError(t, err)

	t.Run("OpenAI calculateOpenAIRecordUsageCost ignores unbilled native DeepSeek SearchCount", func(t *testing.T) {
		openAI := &OpenAIGatewayService{billingService: billing}
		cost, calcErr := openAI.calculateOpenAIRecordUsageCost(
			context.Background(),
			&OpenAIForwardResult{SearchCount: 2, FixedToolBilling: false},
			dsKey,
			[]string{"gpt-5.1"},
			0.30, 0.30, 0.30, 0.30,
			tokens, "", boolPtr(false), time.Time{},
		)
		require.NoError(t, calcErr)
		require.InDelta(t, baseline.TotalCost, cost.TotalCost, 1e-12)
		require.InDelta(t, baseline.ActualCost, cost.ActualCost, 1e-12)
	})

	t.Run("OpenAI RecordUsage settles tokens only for native DeepSeek even on composite group", func(t *testing.T) {
		logs, settlement := &openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageBillingRepoStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, settlement, nil, nil, nil)
		compGroup := &Group{ID: 500, Platform: PlatformComposite, RateMultiplier: 0.30, ToolRateIndependent: true, ToolRateMultiplier: 0.30}
		usage := OpenAIUsage{InputTokens: 1000, OutputTokens: 500}
		want := expectedOpenAICost(t, svc, "gpt-5.1", usage, 0.30)

		require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:        "ds-native-composite",
				Model:            "gpt-5.1",
				Usage:            usage,
				SearchCount:      2,
				FixedToolBilling: false,
			},
			APIKey:  &APIKey{ID: 78, GroupID: &compGroup.ID, Group: compGroup},
			User:    &User{ID: 88},
			Account: dsAccount,
		}))
		require.Equal(t, 1, logs.calls)
		require.InDelta(t, want.TotalCost, logs.lastLog.TotalCost, 1e-12)
		require.InDelta(t, QuantizeUsageBillingAmount(want.ActualCost), logs.lastLog.ActualCost, 1e-12)
		require.InDelta(t, logs.lastLog.ActualCost, settlement.lastCmd.BalanceCost, 1e-12)
	})

	t.Run("Gateway calculateRecordUsageCost ignores unbilled native DeepSeek SearchCount but bills Anthropic", func(t *testing.T) {
		gateway := &GatewayService{billingService: billing}
		dsCost := gateway.calculateRecordUsageCost(context.Background(), &ForwardResult{
			Model:            "claude-sonnet-4",
			SearchCount:      2,
			FixedToolBilling: false,
			Usage:            ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
		}, dsKey, "claude-sonnet-4", 0.30, 0.30, time.Time{})
		claudeBaseline, bErr := billing.CalculateCost("claude-sonnet-4", tokens, 0.30)
		require.NoError(t, bErr)
		require.InDelta(t, claudeBaseline.TotalCost, dsCost.TotalCost, 1e-12)
		require.InDelta(t, claudeBaseline.ActualCost, dsCost.ActualCost, 1e-12)

		// Anthropic account/group still charges native web_search_requests.
		antGroup := &Group{ID: 53, Platform: PlatformAnthropic, RateMultiplier: 1.0}
		antKey := &APIKey{ID: 79, GroupID: &antGroup.ID, Group: antGroup}
		antCost := gateway.calculateRecordUsageCost(context.Background(), &ForwardResult{
			Model:       "claude-sonnet-4",
			SearchCount: 2,
			Usage:       ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
		}, antKey, "claude-sonnet-4", 1.0, 1.0, time.Time{})
		antBaseline, aErr := billing.CalculateCost("claude-sonnet-4", tokens, 1.0)
		require.NoError(t, aErr)
		require.InDelta(t, antBaseline.TotalCost+0.01, antCost.TotalCost, 1e-12)
		require.InDelta(t, antBaseline.ActualCost+0.01, antCost.ActualCost, 1e-12)
	})

	t.Run("anthropicNativeSearchCount zeros DeepSeek and preserves Claude", func(t *testing.T) {
		require.Equal(t, 0, anthropicNativeSearchCount(&Account{Platform: PlatformDeepseek}, 3))
		require.Equal(t, 3, anthropicNativeSearchCount(&Account{Platform: PlatformAnthropic}, 3))
		require.Equal(t, 0, anthropicNativeSearchCount(&Account{Platform: PlatformAnthropic}, 0))
	})

	t.Run("DeepSeek hosted bridge (FixedToolBilling=true) still charges search and fetch", func(t *testing.T) {
		openAI := &OpenAIGatewayService{billingService: billing}
		cost, calcErr := openAI.calculateOpenAIRecordUsageCost(
			context.Background(),
			&OpenAIForwardResult{SearchCount: 1, FetchCount: 1, FixedToolBilling: true},
			dsKey,
			[]string{"gpt-5.1"},
			0.30, 0.30, 0.30, 0.30,
			tokens, "", boolPtr(false), time.Time{},
		)
		require.NoError(t, calcErr)
		// 2 tool calls * 0.005 base = +0.010 total, * 0.30 toolMultiplier = +0.003 actual
		require.InDelta(t, baseline.TotalCost+0.010, cost.TotalCost, 1e-12)
		require.InDelta(t, baseline.ActualCost+0.003, cost.ActualCost, 1e-12)
	})

	t.Run("OpenAI native Anthropic /v1/messages result zeros DeepSeek SearchCount while keeping Kimi/Claude", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": {"req-native-anth"}}}
		usage := &ClaudeUsage{InputTokens: 50, OutputTokens: 20, WebSearchRequests: 2}

		dsRes := svc.nativeAnthropicStreamResult(c, resp, dsAccount, usage, nil, false, "deepseek-flash", "deepseek-flash", "deepseek-flash", nil, time.Now())
		require.Zero(t, dsRes.SearchCount)

		kimiRes := svc.nativeAnthropicStreamResult(c, resp, &Account{ID: 902, Platform: PlatformKimi, Type: AccountTypeAPIKey}, usage, nil, false, "kimi-k2", "kimi-k2", "kimi-k2", nil, time.Now())
		require.Equal(t, 2, kimiRes.SearchCount)
	})

	t.Run("partialStreamUsageResultForAccount ignores DeepSeek WebSearchRequests when zero tokens observed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": {"req-partial"}}}
		sr := &streamingResult{usage: &ClaudeUsage{WebSearchRequests: 1}}

		require.Nil(t, partialStreamUsageResultForAccount(c, resp, dsAccount, sr, "deepseek-flash", "deepseek-flash", time.Now(), io.ErrUnexpectedEOF))
		antPartial := partialStreamUsageResultForAccount(c, resp, &Account{ID: 903, Platform: PlatformAnthropic}, sr, "claude-sonnet-4", "claude-sonnet-4", time.Now(), io.ErrUnexpectedEOF)
		require.NotNil(t, antPartial)
		require.Equal(t, 1, antPartial.SearchCount)
	})

	t.Run("legacy applyDeepSeekSearchResults propagates billable search count and FixedToolBilling", func(t *testing.T) {
		upstream := &hostedSearchUpstream{
			searchResponse: `{"results":[{"title":"Example","url":"https://example.com","snippet":"ok"}]}`,
		}
		svc, c, _, account, _ := hostedSearchFixture(t, upstream, false, "auto", false)
		svc.cfg = &config.Config{Gateway: config.GatewayConfig{DeepSeekResponseCompatEnabled: true}}
		respBody := hostedSearchResponse("resp_compat_search", 10, 2, hostedSearchCall())
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(respBody))),
		}
		res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, account, "deepseek-chat", "deepseek-chat")
		require.NoError(t, err)
		require.Equal(t, 1, res.searchCount)
		require.True(t, res.fixedToolBilling)
	})
}
