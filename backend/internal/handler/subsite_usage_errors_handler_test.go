//go:build unit

package handler

import (
	"context"
	"database/sql"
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

type stubSubsiteErrOpsRepo struct {
	service.OpsRepository
	listCalls       int
	lastFilter      *service.OpsErrorLogFilter
	listResult      *service.OpsErrorLogList
	detailByID      map[int64]*service.OpsErrorLogDetail
	insertedEntries []*service.OpsInsertErrorLogInput
}

func (r *stubSubsiteErrOpsRepo) ListErrorLogs(_ context.Context, f *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	r.listCalls++
	cp := *f
	r.lastFilter = &cp
	if r.listResult != nil {
		return r.listResult, nil
	}
	return &service.OpsErrorLogList{Page: f.Page, PageSize: f.PageSize}, nil
}

func (r *stubSubsiteErrOpsRepo) GetErrorLogByID(_ context.Context, id int64) (*service.OpsErrorLogDetail, error) {
	if r.detailByID != nil {
		if d, ok := r.detailByID[id]; ok {
			return d, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (r *stubSubsiteErrOpsRepo) InsertErrorLog(_ context.Context, entry *service.OpsInsertErrorLogInput) (int64, error) {
	r.insertedEntries = append(r.insertedEntries, entry)
	return int64(len(r.insertedEntries)), nil
}

func (r *stubSubsiteErrOpsRepo) BatchInsertErrorLogs(_ context.Context, entries []*service.OpsInsertErrorLogInput) (int64, error) {
	r.insertedEntries = append(r.insertedEntries, entries...)
	return int64(len(entries)), nil
}

func TestSubsiteUsageErrorsHandler_SecurityMatrix(t *testing.T) {
	h, _, _, _, _, _, sub := newM1TestHarness(t)
	subA := sub.ID // 77
	subB := int64(88)
	uid := int64(101)
	kid := int64(201)
	gidDist := int64(500)
	gidUnmapped := int64(9999)
	acctDist := int64(7001)
	acctSelf := int64(7002)
	upStatus := 529
	status502 := 502
	dur := 420
	now := time.Now().UTC().Truncate(time.Second)

	distRow := &service.OpsErrorLogDetail{
		OpsErrorLog: service.OpsErrorLog{
			ID:                1001,
			CreatedAt:         now,
			Phase:             "upstream",
			Type:              "upstream_error",
			StatusCode:        502,
			Platform:          "openai",
			Model:             "gpt-5-raw",
			RequestedModel:    "gpt-5",
			UpstreamModel:     "gpt-5-secret-upstream",
			InboundEndpoint:   "/v1/responses",
			UpstreamEndpoint:  "https://relay.kedaya.ai/v1/responses",
			RequestID:         "req-sub-dist-1001",
			UpstreamRequestID: "up-secret-1001",
			Message:           "upstream error at https://api.kedaya.ai 可达鸭 sub2api account #7001",
			UserID:            &uid,
			UserEmail:         "alice@sub.test",
			UserSubsiteID:     &subA,
			APIKeyID:          &kid,
			APIKeyName:        "alice-key",
			AccountID:         &acctDist,
			AccountName:       "main-pool-secret",
			AccountSubsiteID:  nil,
			GroupID:           &gidDist,
			GroupName:         "Main-Pro-Original",
			DurationMs:        &dur,
			ProviderErrorCode: "server_overloaded",
			NetworkErrorType:  "dial_timeout",
		},
		ErrorBody:          `{"error":{"message":"reach ops@kedaya.ai or 可达鸭"}}`,
		UpstreamStatusCode: &upStatus,
		ClientStatusCode:   &status502,
	}
	selfRow := &service.OpsErrorLogDetail{
		OpsErrorLog: service.OpsErrorLog{
			ID:                1002,
			CreatedAt:         now,
			Phase:             "upstream",
			Type:              "upstream_error",
			StatusCode:        503,
			Platform:          "anthropic",
			Model:             "claude-opus-4-5",
			RequestedModel:    "claude-opus-4-5",
			UpstreamModel:     "claude-opus-4-5-own",
			InboundEndpoint:   "/v1/messages",
			UpstreamEndpoint:  "https://own-upstream.example/v1/messages",
			RequestID:         "req-sub-self-1002",
			UpstreamRequestID: "up-own-1002",
			Message:           "provider busy at https://own-upstream.example",
			UserID:            &uid,
			UserEmail:         "alice@sub.test",
			UserSubsiteID:     &subA,
			APIKeyID:          &kid,
			APIKeyName:        "alice-key",
			AccountID:         &acctSelf,
			AccountName:       "SubA Own Account",
			AccountSubsiteID:  &subA,
			GroupID:           &gidUnmapped,
			GroupName:         "RAW_UNMAPPED_PLATFORM_GROUP",
			DurationMs:        &dur,
			ProviderErrorCode: "overloaded_error",
			NetworkErrorType:  "read_timeout",
		},
		ErrorBody:          `{"error":{"message":"quota reached on https://own-upstream.example"}}`,
		UpstreamStatusCode: &upStatus,
		ClientStatusCode:   &status502,
	}
	otherSubRow := &service.OpsErrorLogDetail{
		OpsErrorLog:      service.OpsErrorLog{ID: 2001, CreatedAt: now, StatusCode: 502, UserSubsiteID: &subB},
		ClientStatusCode: &status502,
	}
	mainSiteRow := &service.OpsErrorLogDetail{
		OpsErrorLog:      service.OpsErrorLog{ID: 2002, CreatedAt: now, StatusCode: 502, UserSubsiteID: nil},
		ClientStatusCode: &status502,
	}

	opsRepo := &stubSubsiteErrOpsRepo{
		listResult: &service.OpsErrorLogList{
			Errors:   []*service.OpsErrorLog{&distRow.OpsErrorLog, &selfRow.OpsErrorLog},
			Total:    2,
			Page:     1,
			PageSize: 20,
		},
		detailByID: map[int64]*service.OpsErrorLogDetail{
			1001: distRow,
			1002: selfRow,
			2001: otherSubRow,
			2002: mainSiteRow,
		},
	}
	opsSvc := service.NewOpsService(opsRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetOpsService(opsSvc)

	t.Run("cross-tenant filter IDOR rejected before querying ops_error_logs", func(t *testing.T) {
		opsRepo.listCalls = 0
		// user_id=999 belongs to main site (not sub 77)
		wUser := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?user_id=999", nil)
		require.True(t, wUser.Code == http.StatusForbidden || wUser.Code == http.StatusNotFound, "got %d: %s", wUser.Code, wUser.Body.String())
		// api_key_id=888 does not belong to sub 77
		wKey := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?api_key_id=888", nil)
		require.True(t, wKey.Code == http.StatusForbidden || wKey.Code == http.StatusNotFound, "got %d: %s", wKey.Code, wKey.Body.String())
		// group_id=9999 is not authorized for sub 77
		wGrp := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?group_id=9999", nil)
		require.True(t, wGrp.Code == http.StatusForbidden || wGrp.Code == http.StatusNotFound, "got %d: %s", wGrp.Code, wGrp.Body.String())
		require.Zero(t, opsRepo.listCalls, "opsRepo must not be queried on cross-tenant filter IDOR")
	})

	t.Run("query bounds reject >30d window, inverted window, wildcard request_id, short fuzzy request_id, and clamp page_size", func(t *testing.T) {
		wWide := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?start_date=2026-11-01&end_date=2026-12-10", nil)
		require.Equal(t, http.StatusBadRequest, wWide.Code)

		wInv := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?start_date=2026-12-10&end_date=2026-12-05", nil)
		require.Equal(t, http.StatusBadRequest, wInv.Code)

		wWild := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?request_id=*abc123", nil)
		require.Equal(t, http.StatusBadRequest, wWild.Code)

		wShort := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?start_date=2026-12-01&end_date=2026-12-05&request_id=^ab", nil)
		require.Equal(t, http.StatusBadRequest, wShort.Code)

		opsRepo.listCalls = 0
		// Zero-time boundary normalization (0000-12-31 + 1d == 0001-01-01T00:00:00Z == IsZero) must be rejected
		wZeroEnd := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?start_date=0000-12-30&end_date=0000-12-31&timezone=UTC", nil)
		require.Equal(t, http.StatusBadRequest, wZeroEnd.Code)
		wZeroStart := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?start_date=0001-01-01&end_date=0001-01-02&timezone=UTC", nil)
		require.Equal(t, http.StatusBadRequest, wZeroStart.Code)

		wHugePage := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?page=1000000", nil)
		require.Equal(t, http.StatusBadRequest, wHugePage.Code)
		wPage501 := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?page=501", nil)
		require.Equal(t, http.StatusBadRequest, wPage501.Code)
		require.Zero(t, opsRepo.listCalls, "zero-time or page > 500 must be rejected before querying ops_error_logs")

		wPage500 := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?page=500", nil)
		require.Equal(t, http.StatusOK, wPage500.Code, wPage500.Body.String())
		require.Equal(t, 500, opsRepo.lastFilter.Page)

		wOK := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?page_size=500&query=trgm_attack&account_id=7001&phase=upstream&category=upstream&request_id=^req-sub", nil)
		require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
		require.NotNil(t, opsRepo.lastFilter)
		require.Equal(t, 100, opsRepo.lastFilter.PageSize)
		require.Empty(t, opsRepo.lastFilter.Query)
		require.Nil(t, opsRepo.lastFilter.AccountID)
		require.Empty(t, opsRepo.lastFilter.Phase)
		require.Equal(t, []string{"account_auth", "upstream", "network"}, opsRepo.lastFilter.ErrorPhasesAny)
		require.NotNil(t, opsRepo.lastFilter.UserSubsiteID)
		require.Equal(t, subA, *opsRepo.lastFilter.UserSubsiteID)
		require.True(t, opsRepo.lastFilter.ExcludeCountTokens)
		require.False(t, opsRepo.lastFilter.IncludeRecoveredUpstream)
	})

	t.Run("list returns overlaid group_name and strips distributed internals while keeping self-operated diagnostics", func(t *testing.T) {
		w := runSubsiteHandlerReq(h.ListUsageErrors, sub, http.MethodGet, "/api/v1/subsite-admin/usage/errors?user_id=101&api_key_id=201&group_id=500", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		var resp struct {
			Code int `json:"code"`
			Data struct {
				Items []map[string]any `json:"items"`
				Total int64            `json:"total"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Data.Items, 2)

		// Distributed item: white-label group name overlay, zero upstream/account/brand trace
		distItem := resp.Data.Items[0]
		require.Equal(t, false, distItem["is_self_operated"])
		require.Equal(t, "Subsite Custom Pro", distItem["group_name"])
		for _, k := range []string{"account_id", "account_name", "upstream_model", "upstream_request_id", "provider_error_code", "network_error_type"} {
			_, present := distItem[k]
			require.False(t, present, "distributed list row must omit %s", k)
		}
		distBytes, _ := json.Marshal(distItem)
		for _, bad := range []string{"Main-Pro-Original", "main-pool-secret", "kedaya", "可达鸭", "sub2api"} {
			require.NotContains(t, string(distBytes), bad)
		}

		// Self-operated item: exposes own diagnostics, strips unmapped raw platform group name
		selfItem := resp.Data.Items[1]
		require.Equal(t, true, selfItem["is_self_operated"])
		require.Equal(t, "SubA Own Account", selfItem["account_name"])
		require.Equal(t, "claude-opus-4-5-own", selfItem["upstream_model"])
		require.Equal(t, "up-own-1002", selfItem["upstream_request_id"])
		require.Equal(t, "overloaded_error", selfItem["provider_error_code"])
		require.Equal(t, "read_timeout", selfItem["network_error_type"])
		selfBytes, _ := json.Marshal(selfItem)
		require.NotContains(t, string(selfBytes), "RAW_UNMAPPED_PLATFORM_GROUP")
	})

	t.Run("detail enforces 404 on cross-tenant/main-site IDOR and redacts distributed body", func(t *testing.T) {
		runDetail := func(idParam string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/usage/errors/"+idParam, nil)
			c.Params = gin.Params{{Key: "id", Value: idParam}}
			c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
			h.GetUsageErrorDetail(c)
			return w
		}

		require.Equal(t, http.StatusNotFound, runDetail("2001").Code, "other subsite error must 404")
		require.Equal(t, http.StatusNotFound, runDetail("2002").Code, "main-site error must 404")
		require.Equal(t, http.StatusNotFound, runDetail("99999").Code, "missing error must 404")
		require.Equal(t, http.StatusBadRequest, runDetail("invalid").Code)

		wDist := runDetail("1001")
		require.Equal(t, http.StatusOK, wDist.Code, wDist.Body.String())
		bodyStr := wDist.Body.String()
		for _, bad := range []string{"main-pool-secret", "up-secret-1001", "gpt-5-secret-upstream", "Main-Pro-Original", "kedaya", "可达鸭", "sub2api", "ops@"} {
			require.NotContains(t, bodyStr, bad)
		}
		require.Contains(t, bodyStr, "Subsite Custom Pro")

		wSelf := runDetail("1002")
		require.Equal(t, http.StatusOK, wSelf.Code, wSelf.Body.String())
		require.Contains(t, wSelf.Body.String(), "SubA Own Account")
		require.Contains(t, wSelf.Body.String(), "up-own-1002")
		require.NotContains(t, wSelf.Body.String(), "own-upstream.example")
	})
}

func TestOpsWriteBuilders_PopulateUserSubsiteIDAcrossAllFourPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupOpsErrorLogTestQueue(t, 8)
	subID := int64(77)
	apiKeyWithSub := &service.APIKey{
		ID:   301,
		User: &service.User{ID: 101, SubsiteID: &subID},
	}
	apiKeyMainSite := &service.APIKey{
		ID:   302,
		User: &service.User{ID: 102, SubsiteID: nil},
	}

	ops := service.NewOpsService(&stubSubsiteErrOpsRepo{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// Path 1: Main error middleware
	{
		r := gin.New()
		r.Use(OpsErrorLoggerMiddleware(ops))
		r.POST("/v1/messages", func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyAPIKey), apiKeyWithSub)
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"type": "upstream_error", "message": "boom"}})
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		r.ServeHTTP(w, req)
	}

	// Path 2: Recovered upstream
	{
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), apiKeyWithSub)
		c.Set(service.OpsUpstreamErrorsKey, []*service.OpsUpstreamErrorEvent{{
			AccountID:          55,
			UpstreamStatusCode: 503,
			Message:            "transient error",
		}})
		logOpsRecoveredUpstream(c, ops, http.StatusOK)
	}

	// Path 3: In-band stream error
	{
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), apiKeyWithSub)
		logOpsStreamErrorValue(c, ops, http.StatusOK, service.OpsStreamError{
			IntendedStatus: 502,
			ErrType:        "upstream_error",
			Message:        "stream failed",
		})
	}

	// Main-site apiKey must leave UserSubsiteID nil
	{
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), apiKeyMainSite)
		logOpsStreamErrorValue(c, ops, http.StatusOK, service.OpsStreamError{
			IntendedStatus: 502,
			ErrType:        "upstream_error",
			Message:        "main site stream failed",
		})
	}

	// Drain deterministic test queue (4 entries)
	require.Equal(t, 4, len(opsErrorLogQueue), "expected 4 queued ops entries")
	entries := make([]*service.OpsInsertErrorLogInput, 0, 4)
	for i := 0; i < 4; i++ {
		job := <-opsErrorLogQueue
		entries = append(entries, job.entry)
	}

	subCount := 0
	nilCount := 0
	for _, e := range entries {
		if e.UserSubsiteID != nil && *e.UserSubsiteID == subID {
			subCount++
		} else if e.UserSubsiteID == nil {
			nilCount++
		}
	}
	require.Equal(t, 3, subCount, "expected all 3 middleware/recovered/stream entries to carry UserSubsiteID=77")
	require.Equal(t, 1, nilCount, "expected main-site entry to leave UserSubsiteID nil")

	// Path 4a & 4b: Cyber policy & cyber session blocked builders
	cyberEntry := buildCyberPolicyOpsErrorEntry(cyberPolicyOpsErrorMeta{
		UserID:        101,
		UserSubsiteID: &subID,
		APIKeyID:      301,
		Model:         "gpt-5",
	}, &service.CyberPolicyMark{UpstreamStatus: 200, Message: "blocked"})
	require.NotNil(t, cyberEntry.UserSubsiteID)
	require.Equal(t, subID, *cyberEntry.UserSubsiteID)

	sessionEntry := buildCyberSessionBlockedOpsEntry(cyberPolicyOpsErrorMeta{
		UserID:        101,
		UserSubsiteID: &subID,
		APIKeyID:      301,
		Model:         "gpt-5",
	})
	require.NotNil(t, sessionEntry.UserSubsiteID)
	require.Equal(t, subID, *sessionEntry.UserSubsiteID)

	nilCyberEntry := buildCyberSessionBlockedOpsEntry(cyberPolicyOpsErrorMeta{UserID: 102})
	require.Nil(t, nilCyberEntry.UserSubsiteID)
}
