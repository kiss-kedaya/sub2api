//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type diagGroupRepoStub struct {
	service.GroupRepository
	groups []service.Group
}

func (s *diagGroupRepoStub) ListActive(context.Context) ([]service.Group, error) {
	return s.groups, nil
}
func (s *diagGroupRepoStub) GetByID(_ context.Context, id int64) (*service.Group, error) {
	for i := range s.groups {
		if s.groups[i].ID == id {
			cp := s.groups[i]
			return &cp, nil
		}
	}
	return nil, service.ErrGroupNotFound
}

type diagAccountRepoStub struct {
	service.AccountRepository
	accounts []service.Account
}

func (s *diagAccountRepoStub) ListSchedulable(context.Context) ([]service.Account, error) {
	return s.accounts, nil
}
func (s *diagAccountRepoStub) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			cp := s.accounts[i]
			return &cp, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

func TestChannelBillingDiagnosticsHandlers_SkipAuditAndRedaction(t *testing.T) {
	gin.SetMode(gin.TestMode)

	secretValue := "INTERNAL_UPSTREAM_TOKEN_NEVER_RETURN_7777"
	groups := []service.Group{{
		ID:             12,
		Name:           "anth-main",
		Platform:       service.PlatformAnthropic,
		Status:         service.StatusActive,
		RateMultiplier: 1.0,
	}}
	accounts := []service.Account{{
		ID:          88,
		Name:        "anth-acc-1",
		Platform:    service.PlatformAnthropic,
		Status:      service.StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{12},
		Credentials: map[string]any{
			"api_key": secretValue,
			"model_mapping": map[string]any{
				"public-alias": "claude-sonnet-4",
			},
		},
	}}

	billingSvc := service.NewBillingService(&config.Config{}, nil)
	resolver := service.NewModelPricingResolver(nil, billingSvc)
	integritySvc := service.NewPricingIntegrityService(
		nil,
		&diagGroupRepoStub{groups: groups},
		&diagAccountRepoStub{accounts: accounts},
		billingSvc,
		resolver,
		nil,
	)

	h := NewChannelHandler(nil, billingSvc, nil)
	h.SetPricingIntegrityService(integritySvc)

	// 1. POST /api/v1/admin/channels/billing-preview marks SkipAudit and redacts credentials.
	skipAuditObserved := false
	r := gin.New()
	r.POST("/api/v1/admin/channels/billing-preview", func(c *gin.Context) {
		h.PreviewBillingResolution(c)
		skipAuditObserved = middleware.IsAuditSkipped(c)
	})
	r.GET("/api/v1/admin/channels/pricing/integrity", h.PricingIntegrity)

	body, err := json.Marshal(map[string]any{
		"group_id":        12,
		"account_id":      88,
		"requested_model": "public-alias",
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/billing-preview", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, skipAuditObserved, "billing-preview must call middleware.SkipAudit(c)")
	require.NotContains(t, rec.Body.String(), secretValue)
	require.Contains(t, rec.Body.String(), `"upstream_model":"claude-sonnet-4"`)

	// 2. GET /api/v1/admin/channels/pricing/integrity redacts credentials.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/admin/channels/pricing/integrity?platform=anthropic", nil)
	r.ServeHTTP(rec2, req2)

	require.Equal(t, http.StatusOK, rec2.Code)
	require.NotContains(t, rec2.Body.String(), secretValue)
	require.Contains(t, rec2.Body.String(), `"mapped_model":"claude-sonnet-4"`)
}
