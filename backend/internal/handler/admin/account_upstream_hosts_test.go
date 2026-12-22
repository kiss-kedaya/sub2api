package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountHandlerListUpstreamHosts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("forwards active filters except upstream_host and returns canonical host counts", func(t *testing.T) {
		svc := newStubAdminService()
		svc.upstreamHostSummaries = []service.AccountUpstreamHostSummary{
			{Key: "relay-a.example.com", Host: "relay-a.example.com", IsDefault: false, AccountCount: 5},
			{Key: "relay-b.example.com:8443", Host: "relay-b.example.com:8443", IsDefault: false, AccountCount: 2},
			{Key: service.AccountListUpstreamHostDefaultFilter, Host: "", IsDefault: true, AccountCount: 3},
		}
		h := &AccountHandler{adminService: svc}
		router := gin.New()
		router.GET("/api/v1/admin/accounts/upstream-hosts", h.ListUpstreamHosts)

		req := httptest.NewRequest(
			http.MethodGet,
			"/api/v1/admin/accounts/upstream-hosts?platform=openai&type=apikey&status=active&group=12&search=relay&privacy_mode=__unset__&has_upstream_balance=true&upstream_host=relay-a.example.com",
			nil,
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "private, no-cache", rec.Header().Get("Cache-Control"))
		require.Equal(t, 1, svc.lastListUpstreamHosts.calls)
		require.Equal(t, "openai", svc.lastListUpstreamHosts.platform)
		require.Equal(t, "apikey", svc.lastListUpstreamHosts.accountType)
		require.Equal(t, "active", svc.lastListUpstreamHosts.status)
		require.Equal(t, "relay", svc.lastListUpstreamHosts.search)
		require.Equal(t, int64(12), svc.lastListUpstreamHosts.groupID)
		require.Equal(t, "__unset__", svc.lastListUpstreamHosts.privacyMode)
		require.True(t, svc.lastListUpstreamHosts.hasUpstreamBalance)
		require.Empty(t, svc.lastListUpstreamHosts.upstreamHost)

		var envelope struct {
			Code int                          `json:"code"`
			Data AccountUpstreamHostsResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		require.Equal(t, int64(10), envelope.Data.Total)
		require.Len(t, envelope.Data.Items, 3)
		require.Equal(t, "relay-a.example.com", envelope.Data.Items[0].Key)
		require.Equal(t, int64(5), envelope.Data.Items[0].AccountCount)
		require.True(t, envelope.Data.Items[2].IsDefault)
		require.Equal(t, service.AccountListUpstreamHostDefaultFilter, envelope.Data.Items[2].Key)
	})

	t.Run("supports ungrouped filter and rejects invalid group filter", func(t *testing.T) {
		svc := newStubAdminService()
		svc.upstreamHostSummaries = []service.AccountUpstreamHostSummary{}
		h := &AccountHandler{adminService: svc}
		router := gin.New()
		router.GET("/api/v1/admin/accounts/upstream-hosts", h.ListUpstreamHosts)

		recUngrouped := httptest.NewRecorder()
		router.ServeHTTP(recUngrouped, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/upstream-hosts?group=ungrouped", nil))
		require.Equal(t, http.StatusOK, recUngrouped.Code)
		require.Equal(t, int64(service.AccountListGroupUngrouped), svc.lastListUpstreamHosts.groupID)

		recInvalid := httptest.NewRecorder()
		router.ServeHTTP(recInvalid, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/upstream-hosts?group=-1", nil))
		require.Equal(t, http.StatusBadRequest, recInvalid.Code)

		recBadText := httptest.NewRecorder()
		router.ServeHTTP(recBadText, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/upstream-hosts?group=abc", nil))
		require.Equal(t, http.StatusBadRequest, recBadText.Code)
	})
}
