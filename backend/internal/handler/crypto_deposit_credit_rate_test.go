//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubCreditRatePreviewer struct {
	called       int
	modeOverride string
	refresh      bool
	preview      cryptopay.CreditRatePreview
}

func (s *stubCreditRatePreviewer) CreditRatePreview(_ context.Context, modeOverride string, refresh bool) cryptopay.CreditRatePreview {
	s.called++
	s.modeOverride = modeOverride
	s.refresh = refresh
	return s.preview
}

func TestCryptoDepositHandlerGetCreditRate(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("rejects unauthenticated requests with private no-store cache headers", func(t *testing.T) {
		h := &CryptoDepositHandler{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/crypto/credit-rate", nil)

		h.GetCreditRate(c)

		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, "no-cache", w.Header().Get("Pragma"))
	})

	t.Run("returns graceful disabled payload when service is nil", func(t *testing.T) {
		h := &CryptoDepositHandler{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/crypto/credit-rate", nil)

		h.GetCreditRate(c)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		var resp struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Equal(t, false, resp.Data["enabled"])
	})

	t.Run("returns only safe public rate fields without leaking internal breakdown or secrets", func(t *testing.T) {
		base := 6.66
		eff := 6.66
		okx := 6.67
		binance := 6.65
		stub := &stubCreditRatePreviewer{
			preview: cryptopay.CreditRatePreview{
				Mode:               cryptopay.CreditRateModeOKXC2C,
				ConfiguredMode:     cryptopay.CreditRateModeOKXC2C,
				CustomRate:         6.7,
				BonusPercent:       0,
				BaseRate:           &base,
				EffectiveRate:      &eff,
				OKXRate:            &okx,
				BinanceRate:        &binance,
				OKXSampleCount:     5,
				BinanceSampleCount: 5,
				Source:             cryptopay.CreditRateModeOKXC2C,
				Cached:             true,
				CacheTTLSeconds:    600,
				ObservedAt:         "2026-12-25T16:00:00Z",
				ExpiresAt:          "2026-12-25T16:10:00Z",
				SampleCount:        10,
				TotalOrders:        40,
				SamplePrices:       []string{"6.67", "6.66"},
			},
		}
		h := &CryptoDepositHandler{ratePreviewer: stub}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/crypto/credit-rate?refresh=1&mode=custom", nil)

		h.GetCreditRate(c)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, 1, stub.called)
		require.Equal(t, "", stub.modeOverride, "user endpoint must ignore mode query overrides")
		require.False(t, stub.refresh, "user endpoint must never trigger live upstream cache bust")

		var resp struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Equal(t, true, resp.Data["enabled"])
		require.Equal(t, "okx_c2c", resp.Data["mode"])
		require.Equal(t, "okx_c2c", resp.Data["source"])
		require.InDelta(t, 6.66, resp.Data["base_rate"], 1e-9)
		require.InDelta(t, 6.66, resp.Data["effective_rate"], 1e-9)
		require.InDelta(t, 0.0, resp.Data["bonus_percent"], 1e-9)
		require.Equal(t, "2026-12-25T16:00:00Z", resp.Data["observed_at"])
		require.InDelta(t, 6.7, resp.Data["custom_rate"], 1e-9)

		// Internal admin-only fields must never appear in the public user response.
		for _, forbidden := range []string{
			"okx_rate",
			"binance_rate",
			"okx_sample_count",
			"binance_sample_count",
			"sample_prices",
			"sample_count",
			"total_orders",
			"expires_at",
			"configured_mode",
			"cached",
			"cache_ttl_seconds",
		} {
			_, present := resp.Data[forbidden]
			require.False(t, present, "unexpected internal field leaked: %s", forbidden)
		}
	})

	t.Run("sanitizes URLs and secrets out of error field", func(t *testing.T) {
		stub := &stubCreditRatePreviewer{
			preview: cryptopay.CreditRatePreview{
				Mode:   cryptopay.CreditRateModeOKXC2C,
				Source: cryptopay.CreditRateModeOKXC2C,
				Error:  "fetch https://private-mirror.internal/feed?api_key=secret123 failed",
			},
		}
		h := &CryptoDepositHandler{ratePreviewer: stub}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/crypto/credit-rate", nil)

		h.GetCreditRate(c)

		require.Equal(t, http.StatusOK, w.Code)
		body := w.Body.String()
		require.NotContains(t, body, "private-mirror.internal")
		require.NotContains(t, body, "secret123")
		require.Contains(t, body, "[url]")
	})
}
