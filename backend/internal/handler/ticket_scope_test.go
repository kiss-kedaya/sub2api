//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseAdminTicketScope_RejectsScopeAllWithSubsiteID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("rejects scope=all combined with subsite_id with 400", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tickets?scope=all&subsite_id=12", nil)

		_, _, ok := parseAdminTicketScope(c)
		require.False(t, ok)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, w.Body.String(), "scope=all")
	})

	t.Run("allows scope=all without subsite_id", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tickets?scope=all", nil)

		scope, subsiteID, ok := parseAdminTicketScope(c)
		require.True(t, ok)
		require.Equal(t, ticket.TicketScopeAll, scope)
		require.Nil(t, subsiteID)
	})

	t.Run("allows scope=subsite with subsite_id", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/tickets?scope=subsite&subsite_id=12", nil)

		scope, subsiteID, ok := parseAdminTicketScope(c)
		require.True(t, ok)
		require.Equal(t, ticket.TicketScopeSubsite, scope)
		require.NotNil(t, subsiteID)
		require.Equal(t, int64(12), *subsiteID)
	})
}
