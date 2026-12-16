//go:build unit

package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGroupAndAccountRateFourDecimalPrecision(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("GroupHandler Create and Update preserve 4-decimal rate_multiplier and peak_rate_multiplier", func(t *testing.T) {
		svc := newStubAdminService()
		h := NewGroupHandler(svc, nil, nil)
		disableGroupStepUpForTest(h)

		router := gin.New()
		router.POST("/api/v1/admin/groups", h.Create)
		router.PUT("/api/v1/admin/groups/:id", h.Update)

		recCreate := doGroupRequest(t, router, http.MethodPost, "/api/v1/admin/groups", `{
			"name": "precision-group",
			"platform": "anthropic",
			"subscription_type": "subscription",
			"rate_multiplier": 0.1875,
			"peak_rate_enabled": true,
			"peak_start": "09:00",
			"peak_end": "18:00",
			"peak_rate_multiplier": 0.1685
		}`)
		require.Equal(t, http.StatusOK, recCreate.Code, recCreate.Body.String())
		require.Len(t, svc.createdGroups, 1)
		require.Equal(t, 0.1875, svc.createdGroups[0].RateMultiplier)
		require.NotNil(t, svc.createdGroups[0].PeakRateMultiplier)
		require.Equal(t, 0.1685, *svc.createdGroups[0].PeakRateMultiplier)

		recUpdate := doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/2", `{
			"name": "precision-group",
			"rate_multiplier": 0.1875,
			"peak_rate_multiplier": 0.168
		}`)
		require.Equal(t, http.StatusOK, recUpdate.Code, recUpdate.Body.String())
		require.Len(t, svc.updatedGroups, 1)
		require.NotNil(t, svc.updatedGroups[0].RateMultiplier)
		require.Equal(t, 0.1875, *svc.updatedGroups[0].RateMultiplier)
		require.NotNil(t, svc.updatedGroups[0].PeakRateMultiplier)
		require.Equal(t, 0.168, *svc.updatedGroups[0].PeakRateMultiplier)

		// DTO round-trip preserves 4-decimal values without truncation.
		dtoGroup := dto.GroupFromServiceAdmin(&service.Group{
			ID:                 2,
			Name:               "precision-group",
			Platform:           service.PlatformAnthropic,
			Status:             service.StatusActive,
			RateMultiplier:     0.1875,
			PeakRateMultiplier: 0.1685,
		})
		blob, err := json.Marshal(dtoGroup)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(blob, &decoded))
		require.Equal(t, 0.1875, decoded["rate_multiplier"])
		require.Equal(t, 0.1685, decoded["peak_rate_multiplier"])
	})

	t.Run("AccountHandler Update preserves 3- and 4-decimal upstream_rate_guard max_rate_multiplier", func(t *testing.T) {
		svc := newStubAdminService()
		h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		actorRepo := &totpDemotionActorRepo{}
		h.SetStepUpDependencies(
			service.NewTotpService(actorRepo, nil, &totpDemotionGrantCache{}, nil, nil, nil),
			service.NewUserService(actorRepo, nil, nil, nil),
			service.NewSettingService(&settingHandlerRepoStub{values: map[string]string{
				service.SettingKeyStepUpEnabled: "false",
			}}, nil),
		)

		router := gin.New()
		router.PUT("/api/v1/admin/accounts/:id", h.Update)

		for _, maxRate := range []float64{0.168, 0.1685} {
			body, err := json.Marshal(map[string]any{
				"rate_multiplier": 0.1875,
				"extra": map[string]any{
					service.UpstreamRateGuardExtraKey: map[string]any{
						"enabled":             true,
						"mode":                service.UpstreamRateGuardModeCustom,
						"max_rate_multiplier": maxRate,
						"auto_resume":         true,
					},
				},
			})
			require.NoError(t, err)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/3", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.NotNil(t, svc.lastUpdateAccountInput)
			require.NotNil(t, svc.lastUpdateAccountInput.RateMultiplier)
			require.Equal(t, 0.1875, *svc.lastUpdateAccountInput.RateMultiplier)

			require.NoError(t, service.ValidateUpstreamRateGuardExtra(svc.lastUpdateAccountInput.Extra))
			cfg, ok := service.UpstreamRateGuardConfigFromExtra(svc.lastUpdateAccountInput.Extra)
			require.True(t, ok)
			require.NotNil(t, cfg.MaxRateMultiplier)
			require.Equal(t, maxRate, *cfg.MaxRateMultiplier)
		}
	})
}
