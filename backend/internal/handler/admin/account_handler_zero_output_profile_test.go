//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubUsageRepoForZeroOutputProfile struct {
	service.UsageLogRepository
	lastAccountID int64
	lastSince     time.Time
	agg           *service.AccountZeroOutputProfileAggregate
	err           error
}

func (s *stubUsageRepoForZeroOutputProfile) GetAccountZeroOutputProfileAggregates(_ context.Context, accountID int64, since time.Time) (*service.AccountZeroOutputProfileAggregate, error) {
	s.lastAccountID = accountID
	s.lastSince = since
	return s.agg, s.err
}

func TestAccountHandler_GetZeroOutputProfile(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("super_admin_fetches_profile_with_default_and_clamped_hours", func(t *testing.T) {
		adminSvc := newStubAdminService()
		adminSvc.getAccountResult = &service.Account{
			ID:       88,
			Name:     "demo-upstream-primary",
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeAPIKey,
			Extra: map[string]any{
				service.AccountExtraZeroOutputClientCancelPolicy: string(service.ZeroOutputPolicyBillAfterAccepted),
				service.AccountExtraRelayKeepaliveEvents:         []string{"response.relay_ready"},
			},
		}
		usageRepo := &stubUsageRepoForZeroOutputProfile{
			agg: &service.AccountZeroOutputProfileAggregate{
				DetectedVendorFingerprint: zerooutputdiag.VendorFingerprintOpenAIOfficial,
				Buckets: []service.AccountZeroOutputProfileBucket{
					{
						Progress:                 zerooutputdiag.UpstreamProgressAccepted,
						Phase:                    service.ZeroOutputPhasePostHeaderClientCancel,
						Count:                    7,
						TotalPreWaiveCost:        0.42,
						SampleUpstreamRequestIDs: []string{"up-req-1", "up-req-2"},
					},
				},
			},
		}
		accountUsageSvc := service.NewAccountUsageService(nil, usageRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		h := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, accountUsageSvc, nil, nil, nil, nil, nil, nil)

		r := gin.New()
		r.GET("/api/v1/admin/accounts/:id/zero-output-profile", func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: middleware.PrimaryAdminUserID})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			h.GetZeroOutputProfile(c)
		})

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/88/zero-output-profile?hours=200", nil)
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, int64(88), usageRepo.lastAccountID)
		require.InDelta(t, 72.0, time.Since(usageRepo.lastSince).Hours(), 0.1, "hours > 72 must clamp to 72")

		var resp struct {
			Code int                              `json:"code"`
			Data service.AccountZeroOutputProfile `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Equal(t, int64(88), resp.Data.AccountID)
		require.Equal(t, string(service.ZeroOutputPolicyBillAfterAccepted), resp.Data.EffectivePolicy)
		require.Equal(t, string(service.ZeroOutputPolicyBillAfterAccepted), resp.Data.ConfiguredPolicy)
		require.Equal(t, string(service.DefaultZeroOutputClientCancelPolicy), resp.Data.DefaultPolicy)
		require.Equal(t, zerooutputdiag.VendorFingerprintOpenAIOfficial, resp.Data.VendorFingerprint)
		require.Equal(t, []string{"response.relay_ready"}, resp.Data.RelayKeepaliveEvents)
		require.Len(t, resp.Data.Buckets, 1)
		require.Equal(t, zerooutputdiag.UpstreamProgressAccepted, resp.Data.Buckets[0].Progress)
		require.Equal(t, int64(7), resp.Data.Buckets[0].Count)
		require.Equal(t, []string{"up-req-1", "up-req-2"}, resp.Data.Buckets[0].SampleUpstreamRequestIDs)
		require.NotEmpty(t, resp.Data.Recommendation)
		require.NotEmpty(t, resp.Data.RecommendationReason)
	})

	t.Run("observer_is_forbidden", func(t *testing.T) {
		h := NewAccountHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		r := gin.New()
		r.GET("/api/v1/admin/accounts/:id/zero-output-profile", func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			h.GetZeroOutputProfile(c)
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/88/zero-output-profile", nil))
		require.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("rejects_invalid_account_id_and_hours", func(t *testing.T) {
		h := NewAccountHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		r := gin.New()
		r.GET("/api/v1/admin/accounts/:id/zero-output-profile", func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: middleware.PrimaryAdminUserID})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			h.GetZeroOutputProfile(c)
		})

		for _, target := range []string{
			"/api/v1/admin/accounts/bad/zero-output-profile",
			"/api/v1/admin/accounts/88/zero-output-profile?hours=0",
			"/api/v1/admin/accounts/88/zero-output-profile?hours=abc",
		} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
			require.Equal(t, http.StatusBadRequest, w.Code, "target=%s", target)
		}
	})
}

func TestAccountHandler_RejectsInvalidZeroOutputExtraOnCreate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewAccountHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.POST("/api/v1/admin/accounts", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: middleware.PrimaryAdminUserID})
		c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
		h.Create(c)
	})

	body, err := json.Marshal(map[string]any{
		"name":        "bad-policy-account",
		"platform":    service.PlatformOpenAI,
		"type":        service.AccountTypeAPIKey,
		"credentials": map[string]any{"api_key": "test-key-value"},
		"extra": map[string]any{
			service.AccountExtraZeroOutputClientCancelPolicy: "invalid_policy",
		},
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSettingHandler_ZeroOutputBillingSettings(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySiteName: "Kedaya Gateway",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"zero_output_client_cancel_default_policy":  "waive_always",
		"zero_output_cancel_guard_enabled":          false,
		"zero_output_cancel_guard_hourly_threshold": 250,
		"zero_output_cancel_guard_ratio_threshold":  0.75,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	require.Equal(t, "waive_always", repo.values[service.SettingKeyZeroOutputClientCancelDefaultPolicy])
	require.Equal(t, "false", repo.values[service.SettingKeyZeroOutputCancelGuardEnabled])
	require.Equal(t, "250", repo.values[service.SettingKeyZeroOutputCancelGuardHourlyThreshold])
	require.Equal(t, "0.75", repo.values[service.SettingKeyZeroOutputCancelGuardRatioThreshold])
	require.Equal(t, "Kedaya Gateway", repo.values[service.SettingKeySiteName], "partial payload must preserve other settings")

	// Reject invalid policy and out-of-range ratio/threshold.
	for _, badPayload := range []map[string]any{
		{"zero_output_client_cancel_default_policy": "never_bill"},
		{"zero_output_cancel_guard_hourly_threshold": 0},
		{"zero_output_cancel_guard_ratio_threshold": 1.5},
	} {
		badRec := doUpdateSettings(t, h, badPayload, nil)
		require.Equal(t, http.StatusBadRequest, badRec.Code, "payload=%v", badPayload)
	}
}

func TestSettingHandler_MaxOutputTokensCapSettings(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySiteName: "Kedaya Gateway",
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"max_output_tokens_cap_enabled": false,
		"max_output_tokens_global_cap":  2000000,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	require.Equal(t, "false", repo.values[service.SettingKeyMaxOutputTokensCapEnabled])
	require.Equal(t, "2000000", repo.values[service.SettingKeyMaxOutputTokensGlobalCap])
	require.Equal(t, "Kedaya Gateway", repo.values[service.SettingKeySiteName], "partial payload must preserve other settings")

	for _, badPayload := range []map[string]any{
		{"max_output_tokens_global_cap": 0},
		{"max_output_tokens_global_cap": 512},
		{"max_output_tokens_global_cap": 20000000},
	} {
		badRec := doUpdateSettings(t, h, badPayload, nil)
		require.Equal(t, http.StatusBadRequest, badRec.Code, "payload=%v", badPayload)
	}
}
