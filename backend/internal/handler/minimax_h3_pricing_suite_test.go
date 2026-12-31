//go:build unit

package handler

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newMiniMaxH3PreUpstreamTestHandler(
	t *testing.T,
	videoModelPrices map[string]map[string]float64,
	modelPricing []service.ChannelModelPricing,
) (*OpenAIGatewayHandler, *service.APIKey, *miniMaxH3StubHTTPUpstream) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{Enabled: false, AllowInsecureHTTP: true, AllowPrivateHosts: true},
		},
	}
	groupID := int64(88)
	account := &service.Account{
		ID:          2101,
		Name:        "minimax-h3-relay",
		Platform:    service.PlatformMiniMax,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{groupID},
		Concurrency: 10,
		Credentials: map[string]any{
			"api_key":       "test-h3-key",
			"base_url":      "https://relay.example/v1",
			"account_mode":  service.AccountModePayG,
			"model_mapping": map[string]any{"MiniMax-H3": "MiniMax-H3"},
		},
	}
	user := &service.User{ID: 55, Balance: 100, Status: service.StatusActive}
	group := &service.Group{
		ID:               groupID,
		Name:             "h3-group",
		Platform:         service.PlatformMiniMax,
		Status:           service.StatusActive,
		Hydrated:         true,
		RateMultiplier:   1.0,
		VideoModelPrices: videoModelPrices,
		ModelPricing:     modelPricing,
	}
	apiKey := &service.APIKey{ID: 188, UserID: user.ID, User: user, GroupID: &groupID, Group: group}
	upstream := &miniMaxH3StubHTTPUpstream{
		responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"video_ok","object":"video","status":"queued"}`)),
			},
		},
	}
	cache := &videoRouteBillingCache{
		bindings: map[string]int64{},
		pending:  map[string][]byte{},
		billed:   map[string]bool{},
	}
	billingSvc := service.NewBillingService(cfg, nil)
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	acctRepo := openAIImagesFailoverAccountRepo{
		accounts: []service.Account{*account},
	}
	resolver := service.NewModelPricingResolver(nil, billingSvc)
	gateway := service.NewOpenAIGatewayService(
		acctRepo,
		nil, nil, nil, nil, nil,
		cache, cfg, nil, nil,
		billingSvc,
		nil, billingCache, upstream, &service.DeferredService{},
		nil, nil, resolver, nil, nil, nil, nil,
	)
	t.Cleanup(gateway.CloseOpenAIWSPool)
	h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(testutil.StubConcurrencyCache{}), billingCache, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	return h, apiKey, upstream
}

func TestMiniMaxH3CreatePreUpstreamRejectionsAndMultipartParity(t *testing.T) {
	runCreate := func(h *OpenAIGatewayHandler, apiKey *service.APIKey, contentType string, body []byte) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", contentType)
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})
		h.MiniMaxH3Videos(c)
		return w
	}

	t.Run("conflicting or unknown resolution rejected 400 before upstream when tiered pricing configured", func(t *testing.T) {
		h, key, upstream := newMiniMaxH3PreUpstreamTestHandler(t, map[string]map[string]float64{
			service.MiniMaxH3PriceFamily: {"480p": 0.01, "768p": 0.02, "1080p": 0.05},
		}, nil)
		w := runCreate(h, key, "application/json", []byte(`{"model":"MiniMax-H3","prompt":"waves","seconds":5,"size":"1344x768","resolution":"1080p"}`))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Empty(t, upstream.requests, "conflicting resolution must be rejected before calling upstream")

		w2 := runCreate(h, key, "application/json", []byte(`{"model":"MiniMax-H3","prompt":"waves","seconds":5,"size":"3840x2160"}`))
		require.Equal(t, http.StatusBadRequest, w2.Code, w2.Body.String())
		require.Empty(t, upstream.requests, "unrecognized size must be rejected before calling upstream")
	})

	t.Run("legacy per_second group without resolution tiers preserves legacy behavior on unknown size", func(t *testing.T) {
		h, key, upstream := newMiniMaxH3PreUpstreamTestHandler(t, map[string]map[string]float64{
			service.MiniMaxH3PriceFamily: {service.MiniMaxH3PerSecond: 0.02},
		}, nil)
		w := runCreate(h, key, "application/json", []byte(`{"model":"MiniMax-H3","prompt":"waves","seconds":5,"size":"3840x2160"}`))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Len(t, upstream.requests, 1)
	})

	t.Run("input_video_prices missing current resolution rejects 400 before upstream for JSON and multipart", func(t *testing.T) {
		reserve := 10
		card := []service.ChannelModelPricing{{
			Platform:    service.PlatformMiniMax,
			Models:      []string{"minimax-h3"},
			BillingMode: service.BillingModeVideo,
			VideoPricing: &service.ChannelVideoPricing{
				InputVideoPrices:         map[string]float64{"480p": 0.01, "768p": 0.03},
				InputVideoReserveSeconds: &reserve,
			},
		}}
		h, key, upstream := newMiniMaxH3PreUpstreamTestHandler(t, map[string]map[string]float64{
			service.MiniMaxH3PriceFamily: {"480p": 0.01, "768p": 0.02, "1080p": 0.05},
		}, card)

		// JSON with reference video at 1080p -> rejected before upstream.
		wJSON := runCreate(h, key, "application/json", []byte(`{"model":"MiniMax-H3","prompt":"waves","seconds":5,"resolution":"1080p","metadata":{"content":[{"type":"video_url","video_url":{"url":"https://vid.example/ref.mp4"},"role":"reference_video"}]}}`))
		require.Equal(t, http.StatusBadRequest, wJSON.Code, wJSON.Body.String())
		require.Contains(t, wJSON.Body.String(), "1080p")
		require.Empty(t, upstream.requests)

		// Multipart with reference video in metadata at 1080p -> rejected before upstream.
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		require.NoError(t, mw.WriteField("model", "MiniMax-H3"))
		require.NoError(t, mw.WriteField("prompt", "waves"))
		require.NoError(t, mw.WriteField("seconds", "5"))
		require.NoError(t, mw.WriteField("size", "1920x1080"))
		require.NoError(t, mw.WriteField("metadata", `{"content":[{"type":"video_url","video_url":{"url":"https://vid.example/ref.mp4"},"role":"base_video"}]}`))
		require.NoError(t, mw.Close())
		wMP := runCreate(h, key, mw.FormDataContentType(), buf.Bytes())
		require.Equal(t, http.StatusBadRequest, wMP.Code, wMP.Body.String())
		require.Empty(t, upstream.requests)

		// Same 1080p request WITHOUT input video -> allowed!
		wNoVid := runCreate(h, key, "application/json", []byte(`{"model":"MiniMax-H3","prompt":"waves","seconds":5,"resolution":"1080p"}`))
		require.Equal(t, http.StatusOK, wNoVid.Code, wNoVid.Body.String())
		require.Len(t, upstream.requests, 1)
	})
}
