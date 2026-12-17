//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAntigravitySystemIdentityNeutralization(t *testing.T) {
	const task = "\nKeep GPT-5.6, gpt-6 and Claude model ids unchanged."
	openers := []string{
		"You are Codex, based on GPT-5.6.",
		"You are Codex, an agent based on GPT-6.",
		"You are Codex, a coding agent.",
		"You are GPT-6 running in the Codex CLI.",
		"You are Claude Code, Anthropic's official CLI for Claude.",
		"You are a coding agent running in the Codex CLI, a terminal-based coding assistant. Codex CLI is an open source project led by OpenAI.",
	}
	svc := &AntigravityGatewayService{}

	for _, identity := range openers {
		require.Equal(t, "Keep GPT-5.6, gpt-6 and Claude model ids unchanged.", antigravity.NeutralizeSystemIdentity(identity+task))

		for _, model := range []string{"gemini-3.1-pro-high", "claude-sonnet-4-6"} {
			t.Run(model+"/"+identity[:18], func(t *testing.T) {
				req := &apicompat.ResponsesRequest{
					Model:        model,
					Instructions: identity + task,
					Input:        json.RawMessage(`"hi"`),
				}
				anth, err := apicompat.ResponsesToAnthropicRequest(req)
				require.NoError(t, err)
				claudeBody, err := json.Marshal(anth)
				require.NoError(t, err)

				var agClaudeReq antigravity.ClaudeRequest
				require.NoError(t, json.Unmarshal(claudeBody, &agClaudeReq))

				out, err := svc.buildAntigravityCompatGeminiBody(context.Background(), claudeBody, &agClaudeReq, "proj-1", model)
				require.NoError(t, err)

				sysText := strings.Builder{}
				gjson.GetBytes(out, "request.systemInstruction.parts").ForEach(func(_, part gjson.Result) bool {
					_, _ = sysText.WriteString(part.Get("text").String())
					_, _ = sysText.WriteString("\n")
					return true
				})
				joined := sysText.String()
				require.NotContains(t, joined, "Codex CLI")
				require.NotContains(t, joined, "You are Codex")
				require.NotContains(t, joined, "You are Claude Code, Anthropic")
				require.Contains(t, joined, "Keep GPT-5.6, gpt-6 and Claude model ids unchanged.")
			})
		}
	}
}

func TestGeminiImageAccounting_ExcludesThoughtImages(t *testing.T) {
	thoughtOnly := geminiImageResponse(`{"thought":true,"inlineData":{"mimeType":"image/png","data":"` + geminiTestPNG + `"}}`)
	require.Equal(t, 0, countGeminiImageOutputs([]byte(thoughtOnly)))
	require.False(t, geminiPartIsImage(gjson.Parse(`{"thought":true,"inlineData":{"mimeType":"image/png","data":"`+geminiTestPNG+`"}}`)))

	mixed := geminiImageResponse(
		`{"thought":true,"inlineData":{"mimeType":"image/png","data":"` + geminiTestPNG + `"}},` +
			`{"inlineData":{"mimeType":"image/png","data":"` + geminiTestPNG + `"}}`,
	)
	require.Equal(t, 1, countGeminiImageOutputs([]byte(mixed)))
}

func TestGeminiForwardNative_NoPhantomImageFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name    string
		action  string
		reqBody string
		resp    string
	}{
		{
			name:    "countTokens",
			action:  "countTokens",
			reqBody: `{"contents":[{"parts":[{"text":"hi"}]}]}`,
			resp:    `{"totalTokens":5}`,
		},
		{
			name:    "explicit text only",
			action:  "generateContent",
			reqBody: `{"generation_config":{"response_modalities":["TEXT"]},"contents":[{"parts":[{"text":"hi"}]}]}`,
			resp:    geminiImageResponse(`{"text":"hi"}`),
		},
		{
			name:    "NO_IMAGE finishReason",
			action:  "generateContent",
			reqBody: `{"contents":[{"parts":[{"text":"draw"}]}]}`,
			resp:    `{"candidates":[{"finishReason":"NO_IMAGE"}]}`,
		},
		{
			name:    "thought preview image only",
			action:  "generateContent",
			reqBody: `{"contents":[{"parts":[{"text":"draw"}]}]}`,
			resp:    geminiImageResponse(`{"thought":true,"inlineData":{"mimeType":"image/png","data":"` + geminiTestPNG + `"}}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3-pro-image:"+tc.action, strings.NewReader(tc.reqBody))

			upstream := &geminiCompatHTTPUpstreamStub{
				response: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tc.resp)),
				},
			}
			svc := &GeminiMessagesCompatService{
				cfg:          &config.Config{},
				httpUpstream: upstream,
			}
			account := &Account{
				ID:       9509,
				Platform: PlatformGemini,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"api_key": "test-gemini-key",
				},
			}
			res, err := svc.ForwardNative(context.Background(), c, account, "gemini-3-pro-image", tc.action, false, []byte(tc.reqBody))
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Zero(t, res.ImageCount, "native path must not charge phantom image on %s", tc.name)
		})
	}
}

func TestCollectGeminiSSE_RetainsImageChunkOverTrailingText(t *testing.T) {
	t.Run("preserves image parts and merges trailing terminal metadata", func(t *testing.T) {
		imgChunk := `{"candidates":[{"content":{"role":"model","parts":[{"fileData":{"mimeType":"image/png","fileUri":"gs://bucket/cat.png"}}]}}],"usageMetadata":{"promptTokenCount":5}}`
		textChunk := `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello!"}]},"finishReason":"STOP","safetyRatings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"NEGLIGIBLE"}],"groundingMetadata":{"webSearchQueries":["cat"]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4},"modelVersion":"gemini-3-pro-image","responseId":"resp-tail-1"}`
		stream := "data: " + imgChunk + "\n\ndata: " + textChunk + "\n\n"

		collected, usage, _, err := collectGeminiSSEObservedWithLimits(context.Background(), strings.NewReader(stream), false, sseScannerTokenMax, 1<<20, nil)
		require.NoError(t, err)
		require.Equal(t, 4, usage.OutputTokens)

		parts := extractGeminiParts(collected)
		require.Len(t, parts, 2)
		require.Equal(t, "hello!", parts[0]["text"])
		require.Contains(t, parts[1], "fileData")

		// Top-level terminal metadata from trailing chunk must be preserved.
		require.Equal(t, "gemini-3-pro-image", collected["modelVersion"])
		require.Equal(t, "resp-tail-1", collected["responseId"])
		um, ok := collected["usageMetadata"].(map[string]any)
		require.True(t, ok)
		require.EqualValues(t, 4, um["candidatesTokenCount"])

		// candidates[0] terminal fields must be preserved alongside image + merged text.
		cands, ok := collected["candidates"].([]any)
		require.True(t, ok)
		require.Len(t, cands, 1)
		cand0, ok := cands[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "STOP", cand0["finishReason"])
		require.NotNil(t, cand0["safetyRatings"])
		require.NotNil(t, cand0["groundingMetadata"])
	})

	t.Run("three-chunk stream keeps image, candidate terminal, and final usage frame", func(t *testing.T) {
		imgChunk := `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"` + geminiTestPNG + `"}}]}}],"modelVersion":"gemini-3-pro-image"}`
		textChunk := `{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP","safetyRatings":[{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"NEGLIGIBLE"}]}],"responseId":"resp-3chunk"}`
		usageOnlyChunk := `{"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":1300}}`
		stream := "data: " + imgChunk + "\n\ndata: " + textChunk + "\n\ndata: " + usageOnlyChunk + "\n\n"

		collected, usage, _, err := collectGeminiSSEObservedWithLimits(context.Background(), strings.NewReader(stream), false, sseScannerTokenMax, 1<<20, nil)
		require.NoError(t, err)
		require.Equal(t, 1300, usage.OutputTokens)
		parts := extractGeminiParts(collected)
		require.Len(t, parts, 2)
		require.Equal(t, "done", parts[0]["text"])
		require.Contains(t, parts[1], "inlineData")
		require.Equal(t, "gemini-3-pro-image", collected["modelVersion"])
		require.Equal(t, "resp-3chunk", collected["responseId"])
		um, ok := collected["usageMetadata"].(map[string]any)
		require.True(t, ok)
		require.EqualValues(t, 1300, um["candidatesTokenCount"])
		cands, ok := collected["candidates"].([]any)
		require.True(t, ok)
		require.NotEmpty(t, cands)
		cand0, ok := cands[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "STOP", cand0["finishReason"])
		require.NotNil(t, cand0["safetyRatings"])
	})
}

func TestExtractGeminiUsage_ImageOutputTokensVariantsAndSum(t *testing.T) {
	cases := []struct {
		name string
		json string
		want int
	}{
		{
			name: "camelCase single IMAGE",
			json: `{"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1290,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":10},{"modality":"IMAGE","tokenCount":1280}]}}`,
			want: 1280,
		},
		{
			name: "snake_case lowercase modality and token_count",
			json: `{"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3780,"candidates_tokens_details":[{"modality":"image","token_count":3780}]}}`,
			want: 3780,
		},
		{
			name: "multiple IMAGE entries accumulated",
			json: `{"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4000,"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":1200},{"modality":"TEXT","tokenCount":200},{"modality":"Image","token_count":2600}]}}`,
			want: 3800,
		},
		{
			name: "image tokens only frame is valid",
			json: `{"usageMetadata":{"candidates_tokens_details":[{"modality":"IMAGE","token_count":1024}]}}`,
			want: 1024,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := extractGeminiUsage([]byte(tc.json))
			require.NotNil(t, u)
			require.Equal(t, tc.want, u.ImageOutputTokens)
		})
	}
}

func TestRecordUsage_MarksPricingIncompleteWhenTokenBilledImageMissingTokens(t *testing.T) {
	const model = "gemini-nano-banana-3"
	groupID := int64(9455)
	imagePrice := 0.00012 // $120 / 1M image output tokens
	inputPrice := 0.000002
	outputPrice := 0.000012

	chRepo := &domesticPricingChannelRepoStub{
		channels: []Channel{
			{
				ID:       1,
				Name:     "token-image-ch",
				Status:   StatusActive,
				GroupIDs: []int64{groupID},
				ModelPricing: []ChannelModelPricing{
					{
						Platform:         PlatformGemini,
						Models:           []string{model},
						BillingMode:      BillingModeToken,
						InputPrice:       &inputPrice,
						OutputPrice:      &outputPrice,
						ImageOutputPrice: &imagePrice,
					},
				},
			},
		},
		groupPlatforms: map[int64]string{groupID: PlatformGemini},
	}
	chSvc := NewChannelService(chRepo, nil, nil, nil, nil)
	billingSvc := NewBillingService(&config.Config{}, nil)
	resolver := NewModelPricingResolver(chSvc, billingSvc)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := &GatewayService{
		cfg:             &config.Config{RunMode: config.RunModeSimple},
		billingService:  billingSvc,
		channelService:  chSvc,
		resolver:        resolver,
		usageLogRepo:    usageRepo,
		deferredService: &DeferredService{},
	}

	user := &User{ID: 101}
	group := &Group{ID: groupID, Platform: PlatformGemini, RateMultiplier: 1.0}
	apiKey := &APIKey{ID: 202, UserID: user.ID, GroupID: &groupID, Group: group}
	account := &Account{ID: 303, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	t.Run("observed image with zero image_output_tokens flags DiagFlagPricingIncomplete", func(t *testing.T) {
		usageRepo.lastLog = nil
		err := svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:     "req-missing-img-tok",
				Model:         model,
				UpstreamModel: model,
				ImageCount:    1,
				Usage: ClaudeUsage{
					InputTokens:       100,
					OutputTokens:      50,
					ImageOutputTokens: 0,
				},
				Duration: time.Second,
			},
			APIKey:  apiKey,
			User:    user,
			Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, usageRepo.lastLog)
		require.NotZero(t, usageRepo.lastLog.DiagFlags&DiagFlagPricingIncomplete, "expected DiagFlagPricingIncomplete when image observed but ImageOutputTokens==0")
	})

	t.Run("observed image with positive image_output_tokens does not flag", func(t *testing.T) {
		usageRepo.lastLog = nil
		err := svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:     "req-ok-img-tok",
				Model:         model,
				UpstreamModel: model,
				ImageCount:    1,
				Usage: ClaudeUsage{
					InputTokens:       100,
					OutputTokens:      3780,
					ImageOutputTokens: 3780,
				},
				Duration: time.Second,
			},
			APIKey:  apiKey,
			User:    user,
			Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, usageRepo.lastLog)
		require.Zero(t, usageRepo.lastLog.DiagFlags&DiagFlagPricingIncomplete)
	})

	t.Run("zero-multiplier free group does not flag DiagFlagPricingIncomplete", func(t *testing.T) {
		usageRepo.lastLog = nil
		zeroGroup := &Group{ID: groupID, Platform: PlatformGemini, RateMultiplier: 0}
		zeroKey := &APIKey{ID: 203, UserID: user.ID, GroupID: &groupID, Group: zeroGroup}
		err := svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:     "req-zero-mult-img",
				Model:         model,
				UpstreamModel: model,
				ImageCount:    1,
				Usage: ClaudeUsage{
					InputTokens:       100,
					OutputTokens:      50,
					ImageOutputTokens: 0,
				},
				Duration: time.Second,
			},
			APIKey:  zeroKey,
			User:    user,
			Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, usageRepo.lastLog)
		require.Zero(t, usageRepo.lastLog.DiagFlags&DiagFlagPricingIncomplete)
	})

	t.Run("explicit free model does not flag DiagFlagPricingIncomplete", func(t *testing.T) {
		usageRepo.lastLog = nil
		freeSvc := &GatewayService{
			cfg:             svc.cfg,
			billingService:  billingSvc,
			channelService:  chSvc,
			resolver:        resolver,
			usageLogRepo:    usageRepo,
			deferredService: &DeferredService{},
			settingService: NewSettingService(&gatewayTTLSettingRepo{
				data: map[string]string{
					SettingKeyBillingPricingGuardSettings: `{"mode":"allow_warn","free_models":["` + model + `"]}`,
				},
			}, nil),
		}
		err := freeSvc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:     "req-explicit-free-img",
				Model:         model,
				UpstreamModel: model,
				ImageCount:    1,
				Usage: ClaudeUsage{
					InputTokens:       100,
					OutputTokens:      50,
					ImageOutputTokens: 0,
				},
				Duration: time.Second,
			},
			APIKey:  apiKey,
			User:    user,
			Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, usageRepo.lastLog)
		require.NotZero(t, usageRepo.lastLog.DiagFlags&DiagFlagExplicitFree)
		require.Zero(t, usageRepo.lastLog.DiagFlags&DiagFlagPricingIncomplete)
	})
}
