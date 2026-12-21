//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerBalanceNotifySettingStub struct {
	data map[string]string
}

func (s *handlerBalanceNotifySettingStub) Get(_ context.Context, key string) (*service.Setting, error) {
	v, ok := s.data[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: v}, nil
}
func (s *handlerBalanceNotifySettingStub) GetValue(_ context.Context, key string) (string, error) {
	v, ok := s.data[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}
func (s *handlerBalanceNotifySettingStub) Set(context.Context, string, string) error { return nil }
func (s *handlerBalanceNotifySettingStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.data[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (s *handlerBalanceNotifySettingStub) SetMultiple(context.Context, map[string]string) error {
	return nil
}
func (s *handlerBalanceNotifySettingStub) GetAll(context.Context) (map[string]string, error) {
	return s.data, nil
}
func (s *handlerBalanceNotifySettingStub) Delete(context.Context, string) error { return nil }

func newBalanceNotifyTestRouter(h *UserHandler, userID int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID})
		c.Next()
	})
	r.PUT("/api/v1/user", h.UpdateProfile)
	r.GET("/api/v1/user/balance-notify/status", h.GetBalanceNotifyStatus)
	return r
}

func TestUserHandler_BalanceNotifyValidationAndStatus(t *testing.T) {
	repo := &userHandlerRepoStub{
		user: &service.User{
			ID:                         42,
			Email:                      "alice@example.com",
			Username:                   "alice",
			Status:                     service.StatusActive,
			Balance:                    15.5,
			TotalRecharged:             200,
			BalanceNotifyEnabled:       true,
			BalanceNotifyThresholdType: "fixed",
		},
	}
	settings := &handlerBalanceNotifySettingStub{
		data: map[string]string{
			service.SettingKeyBalanceLowNotifyEnabled:         "true",
			service.SettingKeyBalanceLowNotifyThreshold:       "10",
			service.SettingKeyBalanceLowNotifyCooldownMinutes: "15", // clamped to 30
			service.SettingKeyBalanceLowNotifyRunwayEnabled:   "true",
			service.SettingKeyBalanceLowNotifyRunwayTiers:     "60,30,20,10,5",
		},
	}
	balSvc := service.NewBalanceNotifyService(nil, settings, nil)
	balSvc.SetUserReader(repo)
	h := NewUserHandler(service.NewUserService(repo, nil, nil, nil), nil, nil, nil, nil, nil)
	h.SetBalanceNotifyService(balSvc)
	router := newBalanceNotifyTestRouter(h, 42)

	// Negative threshold rejected with 400.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/user", bytes.NewBufferString(`{"balance_notify_threshold":-5}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Invalid threshold type rejected with 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/user", bytes.NewBufferString(`{"balance_notify_threshold_type":"bogus"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Percentage > 100 rejected with 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/user", bytes.NewBufferString(`{"balance_notify_threshold_type":"percentage","balance_notify_threshold":120}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Switching threshold_type alone to percentage when stored threshold is > 100 must be rejected.
	high := 150.0
	repo.user.BalanceNotifyThresholdType = "fixed"
	repo.user.BalanceNotifyThreshold = &high
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/user", bytes.NewBufferString(`{"balance_notify_threshold_type":"percentage"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	repo.user.BalanceNotifyThreshold = nil

	// Valid percentage update succeeds.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/user", bytes.NewBufferString(`{"balance_notify_threshold_type":"percentage","balance_notify_threshold":10}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "percentage", repo.user.BalanceNotifyThresholdType)
	require.NotNil(t, repo.user.BalanceNotifyThreshold)
	require.Equal(t, 10.0, *repo.user.BalanceNotifyThreshold)

	// GET status returns Cache-Control: private, no-store and computed effective threshold (10% of 200 = 20).
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/balance-notify/status", nil)
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))

	var envelope struct {
		Data struct {
			Balance            float64   `json:"balance"`
			ThresholdType      string    `json:"threshold_type"`
			EffectiveThreshold float64   `json:"effective_threshold"`
			CooldownMinutes    int       `json:"cooldown_minutes"`
			RunwayTiers        []int     `json:"runway_tiers"`
			UpdatedAt          time.Time `json:"updated_at"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.Equal(t, 15.5, envelope.Data.Balance)
	require.Equal(t, "percentage", envelope.Data.ThresholdType)
	require.Equal(t, 20.0, envelope.Data.EffectiveThreshold)
	require.Equal(t, 30, envelope.Data.CooldownMinutes)
	require.Equal(t, []int{60, 30, 20, 10, 5}, envelope.Data.RunwayTiers)
	require.False(t, envelope.Data.UpdatedAt.IsZero())
}
