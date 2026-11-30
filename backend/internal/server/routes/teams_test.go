//go:build unit

package routes

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRegisterTeamRoutes_NoGinRoutingConflicts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1")
	h := &handler.Handlers{
		Team:       handler.NewTeamHandler(service.NewTeamService(nil, nil, nil, nil)),
		TeamAPIKey: handler.NewTeamAPIKeyHandler(nil, nil),
	}
	require.NotPanics(t, func() {
		RegisterTeamRoutes(v1, h, nil, nil, nil, nil, nil)
	})
	routes := r.Routes()
	found := map[string]bool{}
	for _, rt := range routes {
		found[rt.Method+" "+rt.Path] = true
	}
	require.True(t, found["GET /api/v1/teams/:id/api-keys"])
	require.True(t, found["POST /api/v1/teams/:id/api-keys"])
	require.True(t, found["PUT /api/v1/teams/:id/api-keys/:key_id"])
	require.True(t, found["DELETE /api/v1/teams/:id/api-keys/:key_id"])
}
