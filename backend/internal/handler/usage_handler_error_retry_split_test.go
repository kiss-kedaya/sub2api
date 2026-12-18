//go:build unit

package handler

import (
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

type retrySplitHandlerOpsRepo struct {
	service.OpsRepository
	list   *service.OpsErrorLogList
	detail map[int64]*service.OpsErrorLogDetail
}

func (r *retrySplitHandlerOpsRepo) ListErrorLogs(_ context.Context, _ *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	return r.list, nil
}

func (r *retrySplitHandlerOpsRepo) GetErrorLogByID(_ context.Context, id int64) (*service.OpsErrorLogDetail, error) {
	if d, ok := r.detail[id]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, service.ErrOpsDisabled
}

func TestUsageHandler_ErrorRetrySplitListAndAttemptDetailAndUAKIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	uid := int64(7)
	teamID := int64(55)
	teamKeyID := int64(10)
	personalKeyID := int64(11)
	dur := 1000
	now := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)

	eventsJSON, err := json.Marshal([]*service.OpsUpstreamErrorEvent{
		{
			AtUnixMs:             now.Add(-600 * time.Millisecond).UnixMilli(),
			UpstreamStatusCode:   http.StatusTooManyRequests,
			Kind:                 "failover",
			Message:              "Number of request tokens has exceeded your rate limit",
			UpstreamResponseBody: `{"error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your rate limit"}}`,
		},
		{
			AtUnixMs:             now.UnixMilli(),
			UpstreamStatusCode:   http.StatusBadRequest,
			Kind:                 "http_error",
			Message:              "invalid request",
			UpstreamResponseBody: `{"error":{"type":"invalid_request_error","message":"invalid request"}}`,
		},
	})
	require.NoError(t, err)

	opsRepo := &retrySplitHandlerOpsRepo{
		list: &service.OpsErrorLogList{
			Errors: []*service.OpsErrorLog{{
				ID:              1001,
				CreatedAt:       now,
				Phase:           "upstream",
				StatusCode:      http.StatusBadRequest,
				Platform:        service.PlatformAnthropic,
				Model:           "claude-sonnet-4-5",
				InboundEndpoint: "/v1/messages",
				RequestID:       "req_handler_1001",
				UserID:          &uid,
				APIKeyID:        &personalKeyID,
				APIKeyName:      "PersonalKey",
				DurationMs:      &dur,
				UpstreamErrors:  string(eventsJSON),
			}},
			Total:    1,
			Page:     1,
			PageSize: 20,
		},
		detail: map[int64]*service.OpsErrorLogDetail{
			1001: {
				OpsErrorLog: service.OpsErrorLog{
					ID:              1001,
					CreatedAt:       now,
					Phase:           "upstream",
					StatusCode:      http.StatusBadRequest,
					Platform:        service.PlatformAnthropic,
					Model:           "claude-sonnet-4-5",
					InboundEndpoint: "/v1/messages",
					RequestID:       "req_handler_1001",
					UserID:          &uid,
					APIKeyID:        &personalKeyID,
					APIKeyName:      "PersonalKey",
					DurationMs:      &dur,
				},
				UpstreamErrors: string(eventsJSON),
			},
			1002: {
				OpsErrorLog: service.OpsErrorLog{
					ID:             1002,
					CreatedAt:      now,
					Phase:          "upstream",
					StatusCode:     http.StatusBadRequest,
					Platform:       service.PlatformAnthropic,
					Model:          "claude-sonnet-4-5",
					RequestID:      "req_team_1002",
					UserID:         &uid,
					APIKeyID:       &teamKeyID,
					APIKeyName:     "TeamKey",
					UpstreamErrors: string(eventsJSON),
				},
				UpstreamErrors: string(eventsJSON),
			},
		},
	}

	apiKeyRepo := &uakTestAPIKeyRepo{
		keys: map[int64]*service.APIKey{
			teamKeyID:     {ID: teamKeyID, UserID: uid, TeamID: &teamID, Name: "TeamKey", Status: service.StatusActive},
			personalKeyID: {ID: personalKeyID, UserID: uid, Name: "PersonalKey", Status: service.StatusActive},
		},
	}
	apiKeySvc := service.NewAPIKeyService(apiKeyRepo, nil, nil, nil, nil, nil, nil)
	opsSvc := service.NewOpsService(opsRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	opsSvc.SetAPIKeyService(apiKeySvc)
	settingSvc := service.NewSettingService(uakTestSettingRepo{}, nil)
	h := NewUsageHandler(nil, apiKeySvc, opsSvc, settingSvc)

	doReq := func(target string, paramID string, asPersonalAPIKey bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, target, nil)
		if paramID != "" {
			c.Params = gin.Params{{Key: "id", Value: paramID}}
		}
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: uid})
		if asPersonalAPIKey {
			c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
		} else {
			c.Set("auth_method", service.AuditAuthMethodJWT)
		}
		if paramID == "" {
			h.ListErrors(c)
		} else {
			h.GetErrorDetail(c)
		}
		return w
	}

	// 1. List expands into 2 rows sharing id=1001 and request_id="req_handler_1001".
	wList := doReq("/api/v1/usage/errors", "", false)
	require.Equal(t, http.StatusOK, wList.Code)
	var listResp struct {
		Data struct {
			Items []service.UserErrorRequest `json:"items"`
			Total int                        `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wList.Body.Bytes(), &listResp))
	require.Equal(t, 1, listResp.Data.Total)
	require.Len(t, listResp.Data.Items, 2)
	require.Equal(t, "1001:2", listResp.Data.Items[0].RowKey)
	require.Equal(t, http.StatusBadRequest, listResp.Data.Items[0].StatusCode)
	require.Equal(t, "req_handler_1001", listResp.Data.Items[0].RequestID)
	require.Equal(t, "1001:1", listResp.Data.Items[1].RowKey)
	require.Equal(t, http.StatusTooManyRequests, listResp.Data.Items[1].StatusCode)
	require.Equal(t, "req_handler_1001", listResp.Data.Items[1].RequestID)

	// 2. ?attempt=1 returns 429 detail.
	wAtt1 := doReq("/api/v1/usage/errors/1001?attempt=1", "1001", false)
	require.Equal(t, http.StatusOK, wAtt1.Code)
	var att1Resp struct {
		Data service.UserErrorRequestDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAtt1.Body.Bytes(), &att1Resp))
	require.Equal(t, http.StatusTooManyRequests, att1Resp.Data.StatusCode)
	require.Equal(t, 1, att1Resp.Data.AttemptIndex)
	require.Equal(t, 2, att1Resp.Data.AttemptTotal)
	require.Contains(t, att1Resp.Data.ErrorBody, "Number of request tokens has exceeded your rate limit")

	// 3. ?attempt=2 returns 400 detail.
	wAtt2 := doReq("/api/v1/usage/errors/1001?attempt=2", "1001", false)
	require.Equal(t, http.StatusOK, wAtt2.Code)
	var att2Resp struct {
		Data service.UserErrorRequestDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAtt2.Body.Bytes(), &att2Resp))
	require.Equal(t, http.StatusBadRequest, att2Resp.Data.StatusCode)
	require.Equal(t, 2, att2Resp.Data.AttemptIndex)
	require.Contains(t, att2Resp.Data.ErrorBody, "invalid request")

	// 4. ?attempt=101 and ?attempt=999 return 404 OPS_ERROR_NOT_FOUND (never clamped to 100).
	for _, over := range []string{"101", "999"} {
		wOver := doReq("/api/v1/usage/errors/1001?attempt="+over, "1001", false)
		require.Equal(t, http.StatusNotFound, wOver.Code, "attempt=%s", over)
	}

	// 5. Invalid attempt query params rejected with 400.
	for _, bad := range []string{"0", "-1", "abc"} {
		wBad := doReq("/api/v1/usage/errors/1001?attempt="+bad, "1001", false)
		require.Equal(t, http.StatusBadRequest, wBad.Code, "attempt=%s", bad)
	}

	// 6. Personal API key (uak_) cannot access team key error detail even with ?attempt=1.
	wTeamDenied := doReq("/api/v1/usage/errors/1002?attempt=1", "1002", true)
	require.Equal(t, http.StatusNotFound, wTeamDenied.Code)
	wPersonalOK := doReq("/api/v1/usage/errors/1001?attempt=1", "1001", true)
	require.Equal(t, http.StatusOK, wPersonalOK.Code)
}
