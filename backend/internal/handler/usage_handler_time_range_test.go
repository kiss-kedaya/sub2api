package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseUserUsageFiltersSupportsTimestampAndDateRanges(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &UsageHandler{}

	newCtx := func(query string) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/usage?"+query, nil)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 15376})
		return c, rec
	}

	t.Run("exact rolling 24h timestamp bounds include end second without expanding to 48h", func(t *testing.T) {
		c, rec := newCtx("start_date=2026-12-25T21:24:00&end_date=2026-12-26T21:24:00&timezone=Asia/Shanghai")
		parsed, ok := h.parseUserUsageFilters(c, true)
		require.True(t, ok, rec.Body.String())
		require.Equal(t, "2026-12-25T21:24:00+08:00", parsed.StartTime.Format(time.RFC3339))
		require.Equal(t, "2026-12-26T21:24:01+08:00", parsed.EndTime.Format(time.RFC3339))
		require.Equal(t, 24*time.Hour+time.Second, parsed.EndTime.Sub(parsed.StartTime))
	})

	t.Run("legacy date-only bounds stay inclusive full calendar days", func(t *testing.T) {
		c, rec := newCtx("start_date=2026-12-26&end_date=2026-12-26&timezone=Asia/Shanghai")
		parsed, ok := h.parseUserUsageFilters(c, true)
		require.True(t, ok, rec.Body.String())
		require.Equal(t, "2026-12-26T00:00:00+08:00", parsed.StartTime.Format(time.RFC3339))
		require.Equal(t, "2026-12-27T00:00:00+08:00", parsed.EndTime.Format(time.RFC3339))
	})

	t.Run("rejects end_date before start_date", func(t *testing.T) {
		c, rec := newCtx("start_date=2026-12-26T21:24:00&end_date=2026-12-25T21:24:00&timezone=Asia/Shanghai")
		_, ok := h.parseUserUsageFilters(c, true)
		require.False(t, ok)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
