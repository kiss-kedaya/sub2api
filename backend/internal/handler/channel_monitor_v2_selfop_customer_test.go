package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubMonitorV2GroupAuthorizer struct {
	groups []service.Group
}

func (s *stubMonitorV2GroupAuthorizer) GetAvailableGroups(_ context.Context, _ int64) ([]service.Group, error) {
	return append([]service.Group(nil), s.groups...), nil
}

func TestChannelMonitorV2Handler_ScopeFilterRespectsShowSelfOperatedMonitor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sub72 := int64(72)
	groups := []service.Group{
		{ID: 10, Name: "Distributed Claude", Platform: service.PlatformAnthropic, SubsiteID: nil},
		{ID: 901, Name: "Self Grok", Platform: service.PlatformGrok, SubsiteID: &sub72},
	}

	h := &ChannelMonitorV2Handler{
		apiKeyService: &stubMonitorV2GroupAuthorizer{groups: groups},
	}

	t.Run("includes self-operated group in ExtraAllowedGroupIDs when enabled", func(t *testing.T) {
		show := true
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitor-v2/dimensions", nil)
		req = req.WithContext(service.WithSubsiteTenant(req.Context(), &service.SubsiteTenant{
			ID:                      sub72,
			Status:                  service.SubsiteStatusActive,
			Domain:                  "sub72.example.test",
			DomainStatus:            service.SubsiteDomainStatusActive,
			ShowSelfOperatedMonitor: &show,
		}))
		c.Request = req
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 4933})

		var filter service.ChannelMonitorV2Filter
		displayNames, ok := h.scopeFilterWithDisplayNames(c, &filter, false)
		require.True(t, ok)
		require.True(t, filter.RestrictGroups)
		require.NotNil(t, filter.SubsiteID)
		require.Equal(t, sub72, *filter.SubsiteID)
		require.Equal(t, []int64{10}, filter.AllowedGroupIDs)
		require.Equal(t, []int64{901}, filter.ExtraAllowedGroupIDs)
		require.Equal(t, []string{service.PlatformGrok}, filter.ExtraAllowedPlatforms)
		require.Equal(t, "Distributed Claude", displayNames[10])
		require.Equal(t, "Self Grok", displayNames[901])
	})

	t.Run("hides self-operated group when show_self_operated_monitor is false", func(t *testing.T) {
		show := false
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitor-v2/dimensions?group_id=901", nil)
		req = req.WithContext(service.WithSubsiteTenant(req.Context(), &service.SubsiteTenant{
			ID:                      sub72,
			Status:                  service.SubsiteStatusActive,
			Domain:                  "sub72.example.test",
			DomainStatus:            service.SubsiteDomainStatusActive,
			ShowSelfOperatedMonitor: &show,
		}))
		c.Request = req
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 4933})

		var filter service.ChannelMonitorV2Filter
		displayNames, ok := h.scopeFilterWithDisplayNames(c, &filter, false)
		require.True(t, ok)
		require.Equal(t, []int64{10}, filter.AllowedGroupIDs)
		require.Empty(t, filter.ExtraAllowedGroupIDs)
		require.Empty(t, filter.ExtraAllowedPlatforms)
		require.NotContains(t, displayNames, int64(901))

		// Quality endpoint also rejects disabled self-operated group with 403.
		_, authOK := h.authorizedQualityGroup(c)
		require.False(t, authOK)
		require.Equal(t, http.StatusForbidden, w.Code)
	})
}
