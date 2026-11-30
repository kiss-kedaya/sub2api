package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountHandlerList_MultiGroupSchedulerAndCodexSettingOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	adminSvc := newStubAdminService()
	cfg := &config.Config{}
	cfg.Gateway.OpenAICodexTicket = config.OpenAICodexTicketConfig{Enabled: true, Models: []string{"codex-mini"}}
	settingRepo := &settingHandlerRepoStub{values: map[string]string{service.SettingKeyOpenAICodexTicketEnabled: "true"}}
	settingSvc := service.NewSettingService(settingRepo, cfg)

	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.cfg = cfg
	handler.SetCodexTicketSettings(settingSvc)
	router.GET("/api/v1/admin/accounts", handler.List)

	now := time.Now().UTC()
	g1, g2 := int64(41), int64(42)
	adminSvc.accounts = []service.Account{
		{
			ID:          201,
			Name:        "openai-a",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 10,
			Priority:    1,
			AccountGroups: []service.AccountGroup{
				{AccountID: 201, GroupID: g1, Priority: 1, Group: &service.Group{ID: g1, Name: "g1"}},
				{AccountID: 201, GroupID: g2, Priority: 2, Group: &service.Group{ID: g2, Name: "g2"}},
			},
			GroupIDs:  []int64{g1, g2},
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:          202,
			Name:        "openai-b",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 10,
			Priority:    10,
			AccountGroups: []service.AccountGroup{
				{AccountID: 202, GroupID: g2, Priority: 1, Group: &service.Group{ID: g2, Name: "g2"}},
			},
			GroupIDs:  []int64{g2},
			CreatedAt: now,
			UpdatedAt: now,
		},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?page=1&page_size=20&platform=openai&include_scheduler_score=1", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var payload struct {
		Data struct {
			Items []struct {
				ID              int64 `json:"id"`
				SchedulerScores []struct {
					GroupID *int64 `json:"group_id"`
				} `json:"scheduler_scores"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Len(t, payload.Data.Items, 2)
	require.Len(t, payload.Data.Items[0].SchedulerScores, 2)
	require.Equal(t, g1, *payload.Data.Items[0].SchedulerScores[0].GroupID)
	require.Equal(t, g2, *payload.Data.Items[0].SchedulerScores[1].GroupID)
}

func TestPaymentHandlerGetOrderDetail_NilServiceDoesNotPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := NewPaymentHandler(nil, nil)
	router.GET("/api/v1/admin/payment/orders/:id", h.GetOrderDetail)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/payment/orders/123", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
}
