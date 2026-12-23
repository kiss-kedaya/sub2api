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

func TestPanelRateLimiter_DatacenterIPBlock_EnforcesPerKeyAndPerUserLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	allower := &fakePanelAllower{}
	limiter := &PanelRateLimiter{limiter: allower}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 55, Concurrency: 1})
		c.Next()
	})
	r.POST("/keys/:id/block-datacenter-ips", limiter.DatacenterIPBlock(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// First request for key 10 succeeds.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/keys/10/block-datacenter-ips", nil))
	require.Equal(t, http.StatusOK, w.Code)

	// Immediate second request for the SAME key 10 hits per-key cooldown (429).
	wDup := httptest.NewRecorder()
	r.ServeHTTP(wDup, httptest.NewRequest(http.MethodPost, "/keys/10/block-datacenter-ips", nil))
	require.Equal(t, http.StatusTooManyRequests, wDup.Code)

	// Different keys succeed up to the user's fixed RPM cap, then 429.
	// Note: the duplicate call above consumed 1 slot of the user RPM bucket before per-key rejection.
	okCount := 1
	for id := 11; id <= 25; id++ {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/keys/"+string(rune('a'+id-11))+"/block-datacenter-ips", nil))
		if rec.Code == http.StatusOK {
			okCount++
		} else {
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			break
		}
	}
	require.LessOrEqual(t, okCount, datacenterIPBlockRPM)
}
