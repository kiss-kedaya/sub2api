//go:build unit

package handler

import (
	"bytes"
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateAPIKeyCreateRequest(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(1)
	positiveDays, maxDays, zeroDays, negativeDays := 1, service.MaxAPIKeyExpiresInDays, 0, -1
	tooLargeDays, overflowDays := service.MaxAPIKeyExpiresInDays+1, 200000000
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{}))
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{Quota: &zero, RateLimit5h: &large, ExpiresInDays: &positiveDays}))
	require.NoError(t, validateAPIKeyCreateRequest(CreateAPIKeyRequest{ExpiresInDays: &maxDays}))

	for _, req := range []CreateAPIKeyRequest{
		{Quota: &negative},
		{Quota: &nan},
		{RateLimit5h: &inf},
		{RateLimit1d: &negative},
		{RateLimit7d: &negative},
		{ExpiresInDays: &zeroDays},
		{ExpiresInDays: &negativeDays},
		{ExpiresInDays: &tooLargeDays},
		{ExpiresInDays: &overflowDays},
	} {
		require.Error(t, validateAPIKeyCreateRequest(req))
	}
}

func TestValidateAPIKeyUpdateRequest(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(-1)
	require.NoError(t, validateAPIKeyUpdateRequest(UpdateAPIKeyRequest{Quota: &zero, RateLimit7d: &large}))

	for _, req := range []UpdateAPIKeyRequest{
		{Quota: &negative},
		{RateLimit5h: &nan},
		{RateLimit1d: &inf},
		{RateLimit7d: &negative},
	} {
		require.Error(t, validateAPIKeyUpdateRequest(req))
	}
}

type apiKeyHandlerRouteTestRepo struct {
	*stubTeamKeyHandlerRepo
}

func (r *apiKeyHandlerRouteTestRepo) ListGroupRoutes(_ context.Context, ids []int64) (map[int64][]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64][]int64, len(ids))
	for _, id := range ids {
		if k, ok := r.keys[id]; ok && len(k.RouteGroupIDs) > 0 {
			out[id] = append([]int64(nil), k.RouteGroupIDs...)
		}
	}
	return out, nil
}

func TestAPIKeyHandlerUpdateRejectsNonPositiveGroupIDsAndAllowsUnbind(t *testing.T) {
	gin.SetMode(gin.TestMode)

	gid := int64(1)
	keyRepo := &apiKeyHandlerRouteTestRepo{stubTeamKeyHandlerRepo: newStubTeamKeyHandlerRepo()}
	keyRepo.keys[82454] = &service.APIKey{
		ID:            82454,
		UserID:        7,
		Name:          "k",
		Key:           "key-existing",
		Status:        service.StatusActive,
		GroupID:       &gid,
		RouteGroupIDs: []int64{1, 2},
	}
	userRepo := &stubTeamKeyUserRepo{users: map[int64]*service.User{7: {ID: 7, Status: service.StatusActive}}}
	groupRepo := &stubTeamKeyGroupRepo{groups: map[int64]*service.Group{
		1: {ID: 1, Name: "g1", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		2: {ID: 2, Name: "g2", Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}}
	apiKeySvc := service.NewAPIKeyService(keyRepo, userRepo, groupRepo, nil, nil, nil, nil)
	h := NewAPIKeyHandler(apiKeySvc, nil)

	router := gin.New()
	router.PUT("/keys/:id", withUserSubject(7), h.Update)

	for _, tc := range []struct {
		name   string
		routes []int64
		body   string
	}{
		{name: "single group_id zero", routes: nil, body: `{"group_id":0}`},
		{name: "single group_id negative", routes: nil, body: `{"group_id":-1}`},
		{name: "smart group_ids zero", routes: []int64{1, 2}, body: `{"group_ids":[0]}`},
		{name: "smart group_ids negative", routes: []int64{1, 2}, body: `{"group_ids":[-1]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyRepo.keys[82454].RouteGroupIDs = append([]int64(nil), tc.routes...)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/keys/82454", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code, "body=%s resp=%s", tc.body, w.Body.String())
			require.Contains(t, w.Body.String(), "API_KEY_GROUP_ID_INVALID")
			require.Equal(t, tc.routes, keyRepo.keys[82454].RouteGroupIDs, "body=%s must preserve existing routes", tc.body)
		})
	}
	keyRepo.keys[82454].RouteGroupIDs = []int64{1, 2}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/keys/82454", bytes.NewBufferString(`{"group_id":null,"group_ids":[]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "resp=%s", w.Body.String())
	require.Empty(t, keyRepo.keys[82454].RouteGroupIDs)
}
