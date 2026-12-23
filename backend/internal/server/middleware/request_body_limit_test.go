//go:build unit

package middleware

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPanelRequestBodyLimit_DefaultAndRouteOverrides(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const defaultLimit int64 = 128
	overrides := map[string]int64{
		"POST /api/v1/tickets/attachments": 512,
		"POST /api/v1/admin/accounts/data": 1024,
	}

	router := gin.New()
	v1 := router.Group("/api/v1")
	v1.Use(PanelRequestBodyLimit(defaultLimit, overrides))

	echoLen := func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"limit": maxErr.Limit})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"err": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"bytes": len(body)})
	}

	v1.POST("/auth/login", echoLen)
	v1.POST("/tickets/attachments", echoLen)
	v1.POST("/admin/accounts/data", echoLen)
	v1.PUT("/user/api-keys/:id/secret-seal", RequestBodyLimit(32), echoLen)

	t.Run("regular_route_allows_within_default_limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(bytes.Repeat([]byte("a"), 128)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("regular_route_fast_rejects_oversized_content_length", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(bytes.Repeat([]byte("a"), 129)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Contains(t, rec.Body.String(), "REQUEST_BODY_TOO_LARGE")
	})

	t.Run("regular_route_enforces_max_bytes_reader_on_chunked_unknown_length", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(bytes.Repeat([]byte("a"), 200)))
		req.ContentLength = -1
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	})

	t.Run("relaxed_override_route_accepts_payload_above_default_limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tickets/attachments", bytes.NewReader(bytes.Repeat([]byte("b"), 400)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)

		// Exceeding the route override itself is still rejected.
		tooBig := httptest.NewRequest(http.MethodPost, "/api/v1/tickets/attachments", bytes.NewReader(bytes.Repeat([]byte("b"), 600)))
		tooBigRec := httptest.NewRecorder()
		router.ServeHTTP(tooBigRec, tooBig)
		require.Equal(t, http.StatusRequestEntityTooLarge, tooBigRec.Code)
	})

	t.Run("relaxed_import_route_handles_chunked_large_payload", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(bytes.Repeat([]byte("c"), 900)))
		req.ContentLength = -1
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("tighter_route_limit_still_enforced_inside_default_limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/user/api-keys/7/secret-seal", bytes.NewReader(bytes.Repeat([]byte("s"), 64)))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	})
}

func TestDefaultPanelRequestBodyLimitOverrides_CoversAllLegitimateLargeRoutes(t *testing.T) {
	overrides := DefaultPanelRequestBodyLimitOverrides()
	require.Equal(t, int64(2<<20), DefaultPanelRequestBodyLimit)

	expectedMinLimits := map[string]int64{
		"POST /api/v1/tickets/attachments":                           6 << 20,
		"POST /api/v1/admin/tickets/attachments":                     6 << 20,
		"POST /api/v1/subsite-admin/tickets/attachments":             6 << 20,
		"POST /api/v1/user/aff/payout-account/alipay-qr":             3 << 20,
		"POST /api/v1/subsite-admin/payout-account/alipay-qr":        3 << 20,
		"POST /api/v1/admin/accounts/:id/test":                       16 << 20,
		"POST /api/v1/subsite-admin/self-operated/accounts/:id/test": 16 << 20,
		"POST /api/v1/admin/accounts/data":                           32 << 20,
		"POST /api/v1/admin/proxies/data":                            16 << 20,
		"POST /api/v1/admin/accounts/batch":                          8 << 20,
		"POST /api/v1/admin/accounts/import/codex-session":           8 << 20,
		"PUT /api/v1/admin/settings":                                 4 << 20,
		"PUT /api/v1/subsite-admin/brand":                            4 << 20,
		"POST /api/v1/admin/announcements":                           4 << 20,
		"PUT /api/v1/admin/announcements/:id":                        4 << 20,
		"POST /api/v1/subsite-admin/announcements":                   4 << 20,
		"PUT /api/v1/subsite-admin/announcements/:id":                4 << 20,
	}
	for route, minLimit := range expectedMinLimits {
		got, ok := overrides[route]
		require.True(t, ok, "missing override for legitimate large-body route %s", route)
		require.GreaterOrEqual(t, got, minLimit, "override for %s too small: %d < %d", route, got, minLimit)
	}
}
