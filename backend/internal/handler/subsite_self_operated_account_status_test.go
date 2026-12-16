//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func (r *m2HandlerAccountRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok || acc == nil {
		return service.ErrAccountNotFound
	}
	if acc.Extra == nil {
		acc.Extra = make(map[string]any, len(updates))
	}
	for k, v := range updates {
		acc.Extra[k] = v
	}
	return nil
}

func TestSubsiteSelfOperatedAccount_StatusDTOWhiteLabelAndPoolMode(t *testing.T) {
	h, subsite, accRepo, _, _, _, _ := newM2TestHandlerEnv(t)

	futureRate := time.Now().UTC().Add(15 * time.Minute)
	futureOverload := time.Now().UTC().Add(10 * time.Minute)
	futureTemp := time.Now().UTC().Add(20 * time.Minute)
	acc := accRepo.accounts[10]
	acc.Status = service.StatusError
	acc.Schedulable = false
	acc.ErrorMessage = "Sub2API proxy http://ops:secret@10.254.0.9:8080 failed on kedaya.ai via chanshui 掺水"
	acc.RateLimitResetAt = &futureRate
	acc.OverloadUntil = &futureOverload
	acc.TempUnschedulableUntil = &futureTemp
	acc.TempUnschedulableReason = `{"message":"Sub2API temp block from kedaya.ai"}`
	acc.Credentials["pool_mode"] = true
	acc.Credentials["pool_mode_retry_count"] = 2
	acc.Extra = map[string]any{
		service.UpstreamBillingProbeEnabledExtraKey:    true,
		service.UpstreamBillingRateSyncEnabledExtraKey: true,
		service.UpstreamBillingProbeExtraKey: map[string]any{
			"status":                    "failed",
			"upstream_kind":             service.UpstreamKindSub2API,
			"last_error":                "Sub2API billing endpoint error on kedaya.ai",
			"rate_sync_rejected_reason": "Sub2API spike blocked by kedaya.ai",
			"rate_sync_rejected_value":  9.5,
			"data": map[string]any{
				"object":                    "sub2api.key_billing",
				"billing_scope":             "token",
				"resolved_rate_multiplier":  1.2,
				"effective_rate_multiplier": 1.2,
			},
			"balance": map[string]any{
				"status":     "failed",
				"source":     service.UpstreamBalanceSourceSub2APIUsage,
				"last_error": "kedaya.ai balance timeout",
				"data": map[string]any{
					"plan_name": "Sub2API Enterprise on kedaya.ai",
					"remaining": 42.5,
					"unit":      "USD",
				},
			},
		},
		service.ModelWhitelistAutoSyncStateExtraKey: map[string]any{
			"consecutive_failures": 2,
			"last_error":           "Sub2API catalog fetch error on kedaya.ai",
		},
		service.OpenAIMultimodalLastErrorExtraKey: "Sub2API multimodal error via kedaya.ai",
		"quality_pauses": map[string]any{
			"forged": map[string]any{"reason": "client spoofed"},
		},
		service.UpstreamBalanceAlertStateExtraKey: map[string]any{
			"alerting":   true,
			"last_error": "Sub2API smtp failed on kedaya.ai",
		},
		service.UpstreamBalancePauseExtraKey: map[string]any{
			"at":        time.Now().UTC().Format(time.RFC3339),
			"threshold": 5.0,
			"balance":   2.5,
			"unit":      "USD",
		},
		service.UpstreamRateGuardExtraKey: map[string]any{
			"enabled":     true,
			"mode":        service.UpstreamRateGuardModeSellingPrice,
			"auto_resume": true,
		},
		service.UpstreamRateGuardPauseExtraKey: map[string]any{
			"reason":        service.UpstreamRateGuardReasonSellingPrice,
			"upstream_rate": 3.0,
			"threshold":     1.5,
		},
		service.ChanshuiQualityPausesExtraKey: map[string]any{
			"plan_1": map[string]any{
				"reason": "chanshui 掺水 detected via https://chanshui.dev/api/v1/audits",
			},
		},
	}

	assertWhiteLabelClean := func(body string) {
		t.Helper()
		lowerBody := strings.ToLower(body)
		for _, forbidden := range []string{
			"sub2api",
			"sub2api.key_billing",
			"sub2api_usage",
			"kedaya.ai",
			"chanshui",
			"掺水",
			"ops:secret",
			"10.254.0.9",
			"chanshui_quality_pauses",
			"client spoofed",
		} {
			require.NotContains(t, lowerBody, strings.ToLower(forbidden), "subsite response must not leak %q: %s", forbidden, body)
		}
	}

	// 1. GET list returns rich status fields, pool_mode, neutral quality_pauses, and white-label redacted text.
	c, w := makeSubsiteGinCtx(http.MethodGet, "/api/v1/subsite-admin/self-operated/accounts?page=1&page_size=20", nil, subsite, subsite.OwnerUserID)
	h.ListSelfOperatedAccounts(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertWhiteLabelClean(w.Body.String())

	var listResp struct {
		Data struct {
			Items []struct {
				ID                     int64          `json:"id"`
				Status                 string         `json:"status"`
				Schedulable            bool           `json:"schedulable"`
				PoolMode               bool           `json:"pool_mode"`
				ErrorMessage           string         `json:"error_message"`
				RateLimitResetAt       *time.Time     `json:"rate_limit_reset_at"`
				OverloadUntil          *time.Time     `json:"overload_until"`
				TempUnschedulableUntil *time.Time     `json:"temp_unschedulable_until"`
				Extra                  map[string]any `json:"extra"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 1)
	item := listResp.Data.Items[0]
	require.Equal(t, int64(10), item.ID)
	require.True(t, item.PoolMode)
	require.False(t, item.Schedulable)
	require.NotNil(t, item.RateLimitResetAt)
	require.NotNil(t, item.OverloadUntil)
	require.NotNil(t, item.TempUnschedulableUntil)
	require.Equal(t, true, item.Extra[service.UpstreamBillingRateSyncEnabledExtraKey])
	require.Equal(t, true, item.Extra[service.UpstreamBillingProbeEnabledExtraKey])
	require.Contains(t, item.Extra, "quality_pauses")
	require.NotContains(t, item.Extra, service.ChanshuiQualityPausesExtraKey)
	require.Contains(t, item.Extra, service.UpstreamRateGuardExtraKey)
	require.Contains(t, item.Extra, service.UpstreamRateGuardPauseExtraKey)
	require.Contains(t, item.Extra, service.UpstreamBalancePauseExtraKey)

	// 2. GET single account returns identical white-label redacted fields & pool_mode.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/api/v1/subsite-admin/self-operated/accounts/10", nil, subsite, subsite.OwnerUserID)
	c.Params = append(c.Params, gin.Param{Key: "id", Value: "10"})
	h.GetSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertWhiteLabelClean(w.Body.String())
	require.Contains(t, w.Body.String(), `"pool_mode":true`)
	require.Contains(t, w.Body.String(), `"quality_pauses"`)
	require.Contains(t, w.Body.String(), `"upstream_kind":"standard_relay"`)
	require.Contains(t, w.Body.String(), `"source":"standard_usage"`)

	// 3. GET upstream-billing-rates also scrubs free-text errors, balance.data, and brand kinds/sources.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/api/v1/subsite-admin/self-operated/accounts/upstream-billing-rates?page=1&page_size=20", nil, subsite, subsite.OwnerUserID)
	h.GetSelfOperatedAccountUpstreamBillingRates(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertWhiteLabelClean(w.Body.String())
	require.Contains(t, w.Body.String(), `"upstream_kind":"standard_relay"`)
	require.Contains(t, w.Body.String(), `"source":"standard_usage"`)

	// 4. Cross-tenant isolation: another subsite owner cannot inspect account 10.
	foreignSubsite := &service.Subsite{ID: 999, OwnerUserID: 999, Status: service.SubsiteStatusActive}
	c, w = makeSubsiteGinCtx(http.MethodGet, "/api/v1/subsite-admin/self-operated/accounts/10", nil, foreignSubsite, foreignSubsite.OwnerUserID)
	c.Params = append(c.Params, gin.Param{Key: "id", Value: "10"})
	h.GetSelfOperatedAccount(c)
	require.NotEqual(t, http.StatusOK, w.Code)
}

func TestSubsiteSelfOperatedAccount_BatchUpdateProbeAndRateSync(t *testing.T) {
	h, subsite, accRepo, _, _, _, _ := newM2TestHandlerEnv(t)

	// Add a second non-apikey self-operated account owned by the same subsite.
	subID := subsite.ID
	accRepo.accounts[19] = &service.Account{
		ID:          19,
		Name:        "Owned Upstream Relay",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeUpstream,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		SubsiteID:   &subID,
		Credentials: map[string]any{"api_key": "local-test-val"},
	}

	// 1. Conflicting rate_sync_enabled=true + probe_enabled=false is rejected with 400.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
		"ids":    []int64{10},
		"action": "batch_update",
		"updates": map[string]any{
			"probe_enabled":     false,
			"rate_sync_enabled": true,
		},
	}, subsite, subsite.OwnerUserID)
	h.BatchSelfOperatedAccounts(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE")

	// 2. Conflicting rate_sync_enabled=true + manual rate_multiplier is rejected with 409.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
		"ids":    []int64{10},
		"action": "batch_update",
		"updates": map[string]any{
			"rate_sync_enabled": true,
			"rate_multiplier":   2.5,
		},
	}, subsite, subsite.OwnerUserID)
	h.BatchSelfOperatedAccounts(c)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "UPSTREAM_BILLING_RATE_SYNC_CONFLICT")

	// 3. Batch enable rate_sync_enabled=true across [10 (apikey), 19 (upstream), 20 (foreign)]:
	//    only 10 succeeds (with probe_enabled auto-enabled); 19 and 20 fail per-item.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
		"ids":    []int64{10, 19, 20},
		"action": "batch_update",
		"updates": map[string]any{
			"rate_sync_enabled": true,
		},
	}, subsite, subsite.OwnerUserID)
	h.BatchSelfOperatedAccounts(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, true, accRepo.accounts[10].Extra[service.UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, true, accRepo.accounts[10].Extra[service.UpstreamBillingRateSyncEnabledExtraKey])

	var batchResp struct {
		Data struct {
			SuccessIDs []int64 `json:"success_ids"`
			FailedIDs  []int64 `json:"failed_ids"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &batchResp))
	require.Equal(t, []int64{10}, batchResp.Data.SuccessIDs)
	require.ElementsMatch(t, []int64{19, 20}, batchResp.Data.FailedIDs)

	// 4. Turning probe_enabled=false via batch_update auto-disables rate_sync_enabled.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
		"ids":    []int64{10},
		"action": "batch_update",
		"updates": map[string]any{
			"probe_enabled": false,
		},
	}, subsite, subsite.OwnerUserID)
	h.BatchSelfOperatedAccounts(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, false, accRepo.accounts[10].Extra[service.UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, accRepo.accounts[10].Extra[service.UpstreamBillingRateSyncEnabledExtraKey])

	// 5. PUT /upstream-billing-probe with enabled=false reports rate_sync_enabled=false cleanly.
	accRepo.accounts[10].Extra[service.UpstreamBillingProbeEnabledExtraKey] = true
	accRepo.accounts[10].Extra[service.UpstreamBillingRateSyncEnabledExtraKey] = true
	c, w = makeSubsiteGinCtx(http.MethodPut, "/api/v1/subsite-admin/self-operated/accounts/10/upstream-billing-probe", map[string]any{
		"enabled": false,
	}, subsite, subsite.OwnerUserID)
	c.Params = append(c.Params, gin.Param{Key: "id", Value: "10"})
	h.SetSelfOperatedAccountUpstreamBillingProbeEnabled(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"enabled":false`)
	require.Contains(t, w.Body.String(), `"rate_sync_enabled":false`)
	require.Equal(t, false, accRepo.accounts[10].Extra[service.UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, accRepo.accounts[10].Extra[service.UpstreamBillingRateSyncEnabledExtraKey])
}

func TestSubsiteSelfOperatedAccount_ValidatesRateGuardAndStripsServerPauseMarkers(t *testing.T) {
	h, subsite, accRepo, _, _, _, _ := newM2TestHandlerEnv(t)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	// 1. Invalid upstream_rate_guard is rejected on Create.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts", map[string]any{
		"name":     "Bad Rate Guard",
		"platform": service.PlatformOpenAI,
		"type":     service.AccountTypeAPIKey,
		"credentials": map[string]any{
			"api_key":  "local-test-val",
			"base_url": "https://api.openai.example",
		},
		"extra": map[string]any{
			service.UpstreamRateGuardExtraKey: map[string]any{
				"enabled": true,
				"mode":    "invalid_mode",
			},
		},
	}, subsite, subsite.OwnerUserID)
	h.CreateSelfOperatedAccount(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "UPSTREAM_RATE_GUARD_INVALID")

	// 2. Valid upstream_rate_guard persists on Create, while forged server pause markers are stripped.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts", map[string]any{
		"name":     "Guarded Key",
		"platform": service.PlatformOpenAI,
		"type":     service.AccountTypeAPIKey,
		"credentials": map[string]any{
			"api_key":  "local-test-val",
			"base_url": "https://api.openai.example",
		},
		"extra": map[string]any{
			service.UpstreamRateGuardExtraKey: map[string]any{
				"enabled":             true,
				"mode":                service.UpstreamRateGuardModeCustom,
				"max_rate_multiplier": 2.0,
				"auto_resume":         true,
			},
			service.UpstreamRateGuardPauseExtraKey: map[string]any{"reason": "forged"},
			service.ChanshuiQualityPausesExtraKey:  map[string]any{"1": map[string]any{"reason": "forged"}},
			"quality_pauses":                       map[string]any{"forged": map[string]any{"reason": "forged"}},
			accounttimer.ManualOffExtraKey:         map[string]any{"source": "forged"},
		},
	}, subsite, subsite.OwnerUserID)
	h.CreateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	stored := accRepo.accounts[resp.Data.ID]
	require.NotNil(t, stored)
	cfg, ok := service.UpstreamRateGuardConfigFromExtra(stored.Extra)
	require.True(t, ok)
	require.True(t, cfg.Enabled)
	require.Equal(t, service.UpstreamRateGuardModeCustom, cfg.Mode)
	require.NotContains(t, stored.Extra, service.UpstreamRateGuardPauseExtraKey)
	require.NotContains(t, stored.Extra, service.ChanshuiQualityPausesExtraKey)
	require.NotContains(t, stored.Extra, "quality_pauses")
	require.NotContains(t, stored.Extra, accounttimer.ManualOffExtraKey)

	// 3. PUT with extra: {} preserves existing server-owned chanshui_quality_pauses.
	existingQualityPauses := map[string]any{
		"plan_7": map[string]any{"reason": "quality degraded"},
	}
	stored.Extra[service.ChanshuiQualityPausesExtraKey] = existingQualityPauses
	idStr := fmt.Sprintf("%d", resp.Data.ID)
	c, w = makeSubsiteGinCtx(http.MethodPut, "/api/v1/subsite-admin/self-operated/accounts/"+idStr, map[string]any{
		"name":  "Guarded Key Renamed",
		"extra": map[string]any{},
	}, subsite, subsite.OwnerUserID)
	c.Params = append(c.Params, gin.Param{Key: "id", Value: idStr})
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored = accRepo.accounts[resp.Data.ID]
	require.Equal(t, existingQualityPauses, stored.Extra[service.ChanshuiQualityPausesExtraKey],
		"PUT with empty extra must preserve server-owned chanshui_quality_pauses")
	require.NotContains(t, stored.Extra, "quality_pauses")

	// 4. PUT with forged client "quality_pauses" strips the forged key while preserving server pauses.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/api/v1/subsite-admin/self-operated/accounts/"+idStr, map[string]any{
		"name": "Guarded Key Forged Attempt",
		"extra": map[string]any{
			"quality_pauses": map[string]any{"forged": map[string]any{"reason": "spoofed"}},
		},
	}, subsite, subsite.OwnerUserID)
	c.Params = append(c.Params, gin.Param{Key: "id", Value: idStr})
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored = accRepo.accounts[resp.Data.ID]
	require.NotContains(t, stored.Extra, "quality_pauses", "client-supplied quality_pauses must never persist")
	require.Equal(t, existingQualityPauses, stored.Extra[service.ChanshuiQualityPausesExtraKey])
	require.NotContains(t, w.Body.String(), "spoofed")
	require.Contains(t, w.Body.String(), `"plan_7"`)
}
