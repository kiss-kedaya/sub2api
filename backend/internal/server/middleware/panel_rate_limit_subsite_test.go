//go:build unit

package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPanelRateLimiter_SubsiteSMTPTest_EnforcesUserAndSubsiteLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	allower := &fakePanelAllower{}
	limiter := &PanelRateLimiter{limiter: allower}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		uid := int64(101)
		if c.GetHeader("X-Test-UID") == "102" {
			uid = 102
		}
		c.Set(string(ContextKeyUser), AuthSubject{UserID: uid, Concurrency: 1})
		c.Set(ContextKeySubsiteOwnerSubsite, &service.Subsite{ID: 77, OwnerUserID: uid})
		c.Next()
	})
	r.POST("/smtp/test", limiter.SubsiteSMTPTest(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// 5 requests from user 101 on subsite 77 succeed.
	for i := 0; i < subsiteSMTPTestRPM; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/smtp/test", nil)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
	}

	// 6th request from user 101 is rate-limited (429).
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/smtp/test", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))

	// Different user 102 targeting same subsite 77 is ALSO rate-limited by the per-subsite bucket.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/smtp/test", nil)
	req2.Header.Set("X-Test-UID", "102")
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusTooManyRequests, w2.Code)
}
