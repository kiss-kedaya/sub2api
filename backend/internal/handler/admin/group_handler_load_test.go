package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type groupLoadAdminServiceStub struct {
	*stubAdminService
}

func (s *groupLoadAdminServiceStub) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	for i := range s.groups {
		if s.groups[i].ID == id {
			g := s.groups[i]
			return &g, nil
		}
	}
	return nil, service.ErrGroupNotFound
}

func TestGroupHandlerGetLoadReturnsTopFiveUsersForGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.SetUsageInflightStore(&userLoadInflightStore{rows: []service.UsageInflightSnapshot{
		{RequestID: "g3-u1-1", UserID: 1, Email: "alice@example.com", GroupID: 3, Model: "claude-opus-4-6"},
		{RequestID: "g3-u1-2", UserID: 1, Email: "alice@example.com", GroupID: 3, Model: "claude-sonnet-4-6"},
		{RequestID: "g3-u1-3", UserID: 1, Email: "alice@example.com", GroupID: 3, Model: "claude-opus-4-6"},
		{RequestID: "g3-u2-1", UserID: 2, Email: "", GroupID: 3, Model: "gpt-5"},
		{RequestID: "g3-u2-2", UserID: 2, Email: "", GroupID: 3, Model: "gpt-5-mini"},
		{RequestID: "g3-u3-1", UserID: 3, Email: "carol@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "g3-u3-2", UserID: 3, Email: "carol@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "g3-u4-1", UserID: 4, Email: "dave@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "g3-u5-1", UserID: 5, Email: "erin@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "g3-u6-1", UserID: 6, Email: "frank@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "g9-other", UserID: 99, Email: "other@example.com", GroupID: 9, Model: "gpt-5"},
	}})
	t.Cleanup(func() { service.SetUsageInflightStore(nil) })

	svc := &groupLoadAdminServiceStub{
		stubAdminService: &stubAdminService{
			groups: []service.Group{{ID: 3, Name: "Claude Pool"}},
			users:  []service.User{{ID: 2, Email: "bob@example.com"}},
		},
	}
	h := NewGroupHandler(svc, nil, nil)
	router := gin.New()
	router.GET("/groups/:id/load", h.GetLoad)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/groups/3/load", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))

	var body struct {
		Data GroupLoadResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, int64(3), body.Data.GroupID)
	require.Equal(t, 10, body.Data.TotalInflight)
	require.Equal(t, 6, body.Data.ActiveUserCount)
	require.Len(t, body.Data.TopUsers, 5)

	require.Equal(t, int64(1), body.Data.TopUsers[0].UserID)
	require.Equal(t, "alice@example.com", body.Data.TopUsers[0].Email)
	require.Equal(t, 3, body.Data.TopUsers[0].Inflight)
	require.Equal(t, []string{"claude-opus-4-6", "claude-sonnet-4-6"}, body.Data.TopUsers[0].Models)

	// User 2 had blank email in snapshot and is backfilled via adminService.GetUser.
	require.Equal(t, int64(2), body.Data.TopUsers[1].UserID)
	require.Equal(t, "bob@example.com", body.Data.TopUsers[1].Email)
	require.Equal(t, 2, body.Data.TopUsers[1].Inflight)
	require.Equal(t, []string{"gpt-5", "gpt-5-mini"}, body.Data.TopUsers[1].Models)

	require.Equal(t, int64(3), body.Data.TopUsers[2].UserID)
	require.Equal(t, int64(4), body.Data.TopUsers[3].UserID)
	require.Equal(t, int64(5), body.Data.TopUsers[4].UserID)
}

func TestGroupHandlerGetLoadValidatesInputAndMode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &groupLoadAdminServiceStub{
		stubAdminService: &stubAdminService{groups: []service.Group{{ID: 3, Name: "Claude Pool"}}},
	}
	h := NewGroupHandler(svc, nil, nil)
	router := gin.New()
	router.GET("/groups/:id/load", h.GetLoad)

	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/groups/nope/load", nil))
	require.Equal(t, http.StatusBadRequest, badRec.Code)

	zeroRec := httptest.NewRecorder()
	router.ServeHTTP(zeroRec, httptest.NewRequest(http.MethodGet, "/groups/0/load", nil))
	require.Equal(t, http.StatusBadRequest, zeroRec.Code)

	missingRec := httptest.NewRecorder()
	router.ServeHTTP(missingRec, httptest.NewRequest(http.MethodGet, "/groups/404/load", nil))
	require.Equal(t, http.StatusNotFound, missingRec.Code)

	simpleH := NewGroupHandlerWithConfig(svc, nil, nil, &config.Config{RunMode: config.RunModeSimple})
	simpleRouter := gin.New()
	simpleRouter.GET("/groups/:id/load", simpleH.GetLoad)
	simpleRec := httptest.NewRecorder()
	simpleRouter.ServeHTTP(simpleRec, httptest.NewRequest(http.MethodGet, "/groups/3/load", nil))
	require.Equal(t, http.StatusForbidden, simpleRec.Code)
}
