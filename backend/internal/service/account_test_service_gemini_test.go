//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCreateGeminiTestPayload_ImageModel(t *testing.T) {
	t.Parallel()

	payload := createGeminiTestPayload("gemini-2.5-flash-image", "draw a tiny robot")

	var parsed struct {
		Contents []struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"contents"`
		GenerationConfig struct {
			ResponseModalities []string `json:"responseModalities"`
			ImageConfig        struct {
				AspectRatio string `json:"aspectRatio"`
			} `json:"imageConfig"`
		} `json:"generationConfig"`
	}

	require.NoError(t, json.Unmarshal(payload, &parsed))
	require.Len(t, parsed.Contents, 1)
	require.Len(t, parsed.Contents[0].Parts, 1)
	require.Equal(t, "draw a tiny robot", parsed.Contents[0].Parts[0].Text)
	require.Equal(t, []string{"TEXT", "IMAGE"}, parsed.GenerationConfig.ResponseModalities)
	require.Equal(t, "1:1", parsed.GenerationConfig.ImageConfig.AspectRatio)
}

func TestCreateGeminiTestPayload_CustomNanoBananaImageModel(t *testing.T) {
	t.Parallel()

	payload := createGeminiTestPayload("gemini-nano-banana-2.1", "")

	var parsed struct {
		Contents []struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"contents"`
		GenerationConfig struct {
			ResponseModalities []string `json:"responseModalities"`
		} `json:"generationConfig"`
	}

	require.NoError(t, json.Unmarshal(payload, &parsed))
	require.Len(t, parsed.Contents, 1)
	require.Len(t, parsed.Contents[0].Parts, 1)
	require.Equal(t, defaultGeminiImageTestPrompt, parsed.Contents[0].Parts[0].Text)
	require.Equal(t, []string{"TEXT", "IMAGE"}, parsed.GenerationConfig.ResponseModalities)
}

func TestAccountTestService_TestAccountConnection_CustomGeminiRelayUsesNativeImageTest(t *testing.T) {
	prevAllowPrivate := accountTestAllowPrivateTargets.Load()
	SetAccountTestAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prevAllowPrivate) })

	account := &Account{
		ID:          77,
		Name:        "gemini-custom-relay",
		Platform:    PlatformGemini,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://custom-relay.example.com/v1beta",
		},
	}
	repo := &mockAccountRepoForGemini{accountsByID: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"QUJD\"}}]},\"finishReason\":\"STOP\"}]}\n\n",
		)),
	}}
	svc := &AccountTestService{
		accountRepo:  repo,
		httpUpstream: upstream,
		cfg:          &config.Config{},
	}
	c, recorder := newTestContext()

	err := svc.TestAccountConnection(c, account.ID, "gemini-nano-banana-2.1", "draw a cat", AccountTestModeDefault)
	require.NoError(t, err)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t,
		"https://custom-relay.example.com/v1beta/models/gemini-nano-banana-2.1:streamGenerateContent?alt=sse",
		upstream.lastReq.URL.String(),
	)
	require.Equal(t, "test-key-must-not-leak", upstream.lastReq.Header.Get("x-goog-api-key"))
	require.Equal(t, "draw a cat", gjson.GetBytes(upstream.lastBody, "contents.0.parts.0.text").String())
	require.Equal(t, "IMAGE", gjson.GetBytes(upstream.lastBody, "generationConfig.responseModalities.1").String())

	body := recorder.Body.String()
	require.Contains(t, body, "\"type\":\"image\"")
	require.Contains(t, body, "data:image/png;base64,QUJD")
	require.Contains(t, body, "\"type\":\"test_complete\"")
}

func TestProcessGeminiStream_EmitsImageEvent(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	ctx, recorder := newTestContext()
	svc := &AccountTestService{}

	stream := strings.NewReader("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"},{\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"QUJD\"}}]}}]}\n\ndata: [DONE]\n\n")

	err := svc.processGeminiStream(ctx, stream)
	require.NoError(t, err)

	body := recorder.Body.String()
	require.Contains(t, body, "\"type\":\"content\"")
	require.Contains(t, body, "\"text\":\"ok\"")
	require.Contains(t, body, "\"type\":\"image\"")
	require.Contains(t, body, "\"image_url\":\"data:image/png;base64,QUJD\"")
	require.Contains(t, body, "\"mime_type\":\"image/png\"")
}

func TestAccountTestService_GeminiNativeUsesGetGeminiBaseURL(t *testing.T) {
	prevAllowPrivate := accountTestAllowPrivateTargets.Load()
	SetAccountTestAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prevAllowPrivate) })

	svc := &AccountTestService{
		cfg:                 &config.Config{},
		geminiTokenProvider: NewGeminiTokenProvider(nil, nil, nil),
	}
	payload := createGeminiTestPayload("gemini-2.5-flash", "hi")

	// 1. API Key with api_base_urls.gemini prefers native gemini override over generic base_url.
	apiKeyAcc := &Account{
		ID:       81,
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key",
			"base_url": "https://generic.example.com/v1",
			"api_base_urls": map[string]any{
				"gemini": "https://native-gemini.example.com/custom",
			},
		},
	}
	reqAPI, err := svc.buildGeminiAPIKeyRequest(context.Background(), apiKeyAcc, "gemini-2.5-flash", payload)
	require.NoError(t, err)
	require.Equal(t,
		"https://native-gemini.example.com/custom/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse",
		reqAPI.URL.String(),
	)

	// 2. OAuth account ignores credentials.base_url and stays locked to official AIStudioBaseURL.
	oauthAcc := &Account{
		ID:       82,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "oauth-tok",
			"base_url":     "https://attacker.example.com",
		},
	}
	reqOAuth, err := svc.buildGeminiOAuthRequest(context.Background(), oauthAcc, "gemini-2.5-flash", payload)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(reqOAuth.URL.String(), "https://generativelanguage.googleapis.com/"),
		"OAuth Gemini test request must stay pinned to AIStudioBaseURL, got: %s", reqOAuth.URL.String())
}
