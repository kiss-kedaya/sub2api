package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRespondChannelSyncUpstreamTimePricing_SkipsAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v1/admin/channels/pricing/sync-upstream-time-pricing",
		bytes.NewBufferString(`{"platform":"openai","group_ids":[1]}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")

	RespondChannelSyncUpstreamTimePricing(c, nil, nil)

	require.True(t, middleware.IsAuditSkipped(c), "read-only upstream time pricing sync must call middleware.SkipAudit")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}
