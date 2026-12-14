//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeCodexInputModalitiesAllowsAudioAndVideo(t *testing.T) {
	got := normalizeCodexInputModalities([]string{"text", "IMAGE", "audio", "video", "audio", "unknown", ""})
	require.Equal(t, []string{"text", "image", "audio", "video"}, got)
}

func TestModelPricingGPT63AstraIncludesVideoModality(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "resources", "model-pricing", "model_prices_and_context_window.json"))
	require.NoError(t, err)
	modalities := gjson.GetBytes(raw, `gpt-6\.3-astra.supported_modalities`).Array()
	var values []string
	for _, m := range modalities {
		values = append(values, m.String())
	}
	require.Contains(t, values, "audio")
	require.Contains(t, values, "video")
}

func TestEstimateIncompleteResponsesInputExcludesAudioAndVideoBase64(t *testing.T) {
	largeB64 := strings.Repeat("QUFBQUFBQUFBQUFB", 4096) // ~64KB base64 payload
	audioBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[` +
		`{"type":"input_text","text":"Describe this audio clip."},` +
		`{"type":"input_audio","audio_url":"data:audio/wav;base64,` + largeB64 + `"}` +
		`]}]}`)
	videoBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[` +
		`{"type":"input_text","text":"Describe this video clip."},` +
		`{"type":"input_video","video_url":"data:video/mp4;base64,` + largeB64 + `"}` +
		`]}]}`)

	audioTokens, err := estimateIncompleteResponsesInput(audioBody, "gpt-6.3-astra")
	require.NoError(t, err)
	require.Greater(t, audioTokens, 0)
	require.Less(t, audioTokens, 200, "raw audio base64 must not inflate token estimate")

	videoTokens, err := estimateIncompleteResponsesInput(videoBody, "gpt-6.3-astra")
	require.NoError(t, err)
	require.Greater(t, videoTokens, 0)
	require.Less(t, videoTokens, 200, "raw video base64 must not inflate token estimate")
}

func TestIsOpenAIPersistentRequestAndFirstOutputTimeout(t *testing.T) {
	require.True(t, isOpenAIPersistentRequest([]byte(`{"model":"gpt-6.3-astra","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`), "gpt-6.3-astra"))
	require.True(t, isOpenAIPersistentRequest([]byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"disabled"}}`), "gpt-6.3-astra"))
	require.False(t, isOpenAIPersistentRequest([]byte(`{"model":"gpt-6.3-astra","reasoning":{"experimental":{"persistent":null}}}`), "gpt-6.3-astra"))
	require.False(t, isOpenAIPersistentRequest([]byte(`{"model":"gpt-5.4","reasoning":{"effort":"disabled"}}`), "gpt-5.4"))
	require.False(t, isOpenAIPersistentRequest([]byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"high"}}`), "gpt-6.3-astra"))

	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIFirstOutputTimeoutSeconds:           90,
				OpenAIHighEffortFirstOutputTimeoutSeconds: 600,
			},
		},
	}
	require.Equal(t, 600*time.Second, svc.openAIFirstOutputTimeout("persistent"))
	require.Equal(t, 600*time.Second, svc.openAIFirstOutputTimeout("max"))
	require.Equal(t, 90*time.Second, svc.openAIFirstOutputTimeout("medium"))
}

func TestPersistentStreamExemptFromStreamDataIntervalTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pr, pw := io.Pipe()
	go func() {
		time.Sleep(1200 * time.Millisecond)
		_, _ = pw.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_persist_1\",\"model\":\"gpt-6.3-astra\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":2}}}\n\n"))
		_ = pw.Close()
	}()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	markOpenAIPersistentContext(c, []byte(`{"model":"gpt-6.3-astra","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`), "gpt-6.3-astra")

	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				StreamDataIntervalTimeout: 1, // 1s would fail without persistent exemption
			},
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pr,
	}
	account := &Account{ID: 10, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	res, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, account, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra", "persistent")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, "resp_persist_1", res.responseID)
}

func TestOpenAIResponseStickyTTLForPersistentAndBackground(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{cfg: &config.Config{}}

	t.Run("normal request keeps default 1h", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		markOpenAIPersistentContext(c, []byte(`{"model":"gpt-6.3-astra","input":"hi"}`), "gpt-6.3-astra")
		require.Equal(t, time.Hour, svc.openAIResponseStickyTTLForContext(c))
	})
	t.Run("background true extends to 25h", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		markOpenAIPersistentContext(c, []byte(`{"model":"gpt-6.3-astra","background":true,"input":"hi"}`), "gpt-6.3-astra")
		require.Equal(t, 25*time.Hour, svc.openAIResponseStickyTTLForContext(c))
	})
	t.Run("reasoning.experimental.persistent extends to 25h and resets on non-persistent retry", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		markOpenAIPersistentContext(c, []byte(`{"model":"gpt-6.3-astra","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`), "gpt-6.3-astra")
		require.Equal(t, 25*time.Hour, svc.openAIResponseStickyTTLForContext(c))
		require.True(t, isOpenAIPersistentRequestContext(c))

		// Simulate failover to a non-GPT-6.3 account on the same gin.Context.
		markOpenAIPersistentContext(c, []byte(`{"model":"gpt-5.4","reasoning":{"effort":"disabled"}}`), "gpt-5.4")
		require.False(t, isOpenAIPersistentRequestContext(c))
		require.Equal(t, time.Hour, svc.openAIResponseStickyTTLForContext(c))
	})
}

func TestReasoningEffortPolicyAndTelemetryForPersistentMode(t *testing.T) {
	expBody := []byte(`{"model":"gpt-6.3-astra","background":true,"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"input":"hi"}`)
	cliBody := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"disabled"},"input":"hi"}`)

	t.Run("telemetry extracts canonical persistent", func(t *testing.T) {
		e1 := extractOpenAIReasoningEffortFromBody(nil, expBody, "gpt-6.3-astra")
		require.NotNil(t, e1)
		require.Equal(t, "persistent", *e1)
		require.Equal(t, "persistent", explicitRequestedReasoningEffortFromBody(nil, expBody))

		e2 := extractOpenAIReasoningEffortFromBody(nil, cliBody, "gpt-6.3-astra")
		require.NotNil(t, e2)
		require.Equal(t, "persistent", *e2)
		require.Equal(t, "persistent", explicitRequestedReasoningEffortFromBody(nil, cliBody))
	})

	t.Run("empty policy stays permissive and never injects reasoning.effort", func(t *testing.T) {
		out, changed, err := ApplyReasoningEffortPolicy(expBody, "", nil, "")
		require.NoError(t, err)
		require.False(t, changed)
		require.False(t, gjson.GetBytes(out, "reasoning.effort").Exists())
		require.True(t, gjson.GetBytes(out, "reasoning.experimental.persistent").Exists())

		out2, changed2, err := ApplyReasoningEffortPolicy(cliBody, "", nil, "")
		require.NoError(t, err)
		require.False(t, changed2)
		require.Equal(t, "disabled", gjson.GetBytes(out2, "reasoning.effort").String())
	})

	t.Run("max=persistent allows both without mutating wire shape", func(t *testing.T) {
		out, changed, err := ApplyReasoningEffortPolicy(expBody, "persistent", nil, ReasoningEffortOverLimitDeny)
		require.NoError(t, err)
		require.False(t, changed)
		require.False(t, gjson.GetBytes(out, "reasoning.effort").Exists())

		out2, changed2, err := ApplyReasoningEffortPolicy(cliBody, "persistent", nil, ReasoningEffortOverLimitDeny)
		require.NoError(t, err)
		require.False(t, changed2)
		require.Equal(t, "disabled", gjson.GetBytes(out2, "reasoning.effort").String())
	})

	t.Run("max=high denies persistent when overLimit=deny", func(t *testing.T) {
		_, _, err := ApplyReasoningEffortPolicy(expBody, "high", nil, ReasoningEffortOverLimitDeny)
		var overLimit *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimit)
		require.Equal(t, "persistent", overLimit.Requested)
		require.Equal(t, "high", overLimit.Max)

		_, _, err2 := ApplyReasoningEffortPolicy(cliBody, "high", nil, ReasoningEffortOverLimitDeny)
		var overLimit2 *ReasoningEffortOverLimitError
		require.ErrorAs(t, err2, &overLimit2)
		require.Equal(t, "persistent", overLimit2.Requested)
		require.Equal(t, "high", overLimit2.Max)
	})

	t.Run("max=high downgrades persistent without leaving experimental.persistent alongside effort", func(t *testing.T) {
		out, changed, err := ApplyReasoningEffortPolicy(expBody, "high", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "high", gjson.GetBytes(out, "reasoning.effort").String())
		require.False(t, gjson.GetBytes(out, "reasoning.experimental.persistent").Exists())

		out2, changed2, err := ApplyReasoningEffortPolicy(cliBody, "high", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed2)
		require.Equal(t, "high", gjson.GetBytes(out2, "reasoning.effort").String())
	})

	t.Run("mapping persistent to deny rejects both shapes", func(t *testing.T) {
		mappings := []ReasoningEffortMapping{{From: "persistent", To: ReasoningEffortMappingDeny}}
		_, _, err := ApplyReasoningEffortPolicy(expBody, "", mappings, "")
		var denied *ReasoningEffortMappingDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "persistent", denied.Requested)

		_, _, err2 := ApplyReasoningEffortPolicy(cliBody, "", mappings, "")
		var denied2 *ReasoningEffortMappingDeniedError
		require.ErrorAs(t, err2, &denied2)
		require.Equal(t, "persistent", denied2.Requested)
	})

	t.Run("GPT-6.3 CLI disabled stays persistent and is not hijacked by disabled or unknown fallback mappings", func(t *testing.T) {
		mappings := []ReasoningEffortMapping{
			{From: "disabled", To: "low"},
			{From: ReasoningEffortSourceUnknown, To: "low"},
		}
		// GPT-6.3 reasoning.effort="disabled" maps via canonical "persistent", so neither
		// "disabled" nor "*" should hijack it.
		out, changed, err := ApplyReasoningEffortPolicy(cliBody, "", mappings, "")
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, "disabled", gjson.GetBytes(out, "reasoning.effort").String())

		// Non-GPT-6.3 reasoning.effort="disabled" still hits the explicit "disabled" mapping.
		nonGPT63 := []byte(`{"model":"gpt-5.4","reasoning":{"effort":"disabled"},"input":"hi"}`)
		out2, changed2, err := ApplyReasoningEffortPolicy(nonGPT63, "", mappings, "")
		require.NoError(t, err)
		require.True(t, changed2)
		require.Equal(t, "low", gjson.GetBytes(out2, "reasoning.effort").String())

		// Explicit persistent -> remove cleans both experimental.persistent and CLI disabled shapes.
		removeMappings := []ReasoningEffortMapping{{From: "persistent", To: ReasoningEffortMappingRemove}}
		out3, changed3, err := ApplyReasoningEffortPolicy(expBody, "", removeMappings, "")
		require.NoError(t, err)
		require.True(t, changed3)
		require.False(t, gjson.GetBytes(out3, "reasoning").Exists())

		out4, changed4, err := ApplyReasoningEffortPolicy(cliBody, "", removeMappings, "")
		require.NoError(t, err)
		require.True(t, changed4)
		require.False(t, gjson.GetBytes(out4, "reasoning").Exists())
	})

	t.Run("mapping target persistent is rejected and never emitted on wire", func(t *testing.T) {
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "high", To: "persistent"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "cannot be used as a mapping target")

		// Even if a legacy persisted mapping somehow reached ApplyReasoningEffortPolicy,
		// it must never emit invalid reasoning.effort="persistent" on the wire.
		highBody := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"high"},"input":"hi"}`)
		out, changed, err := ApplyReasoningEffortPolicy(highBody, "", []ReasoningEffortMapping{
			{From: "high", To: "persistent"},
		}, "")
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, "high", gjson.GetBytes(out, "reasoning.effort").String())
	})
}

func TestCodexCLIVersionBumpedTo01773(t *testing.T) {
	require.Equal(t, "0.177.3", codexCLIVersion)
}

func TestAntigravityForwardUpstreamPopulatesUpstreamModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	respJSON := `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":5,"output_tokens":2}}`
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(respJSON)),
	}}
	svc := &AntigravityGatewayService{
		httpUpstream:   upstream,
		settingService: &SettingService{cfg: &config.Config{}},
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody, err := json.Marshal(map[string]any{
		"model":      "claude-sonnet-4",
		"max_tokens": 16,
		"stream":     false,
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
	})
	require.NoError(t, err)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(string(reqBody)))

	account := &Account{
		ID: 701,
		Credentials: map[string]any{
			"base_url": "https://upstream.example",
			"api_key":  "test-key",
		},
	}
	res, err := svc.ForwardUpstream(context.Background(), c, account, reqBody)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, "claude-sonnet-4", res.Model)
	require.Equal(t, "claude-sonnet-4", res.UpstreamModel)
}
