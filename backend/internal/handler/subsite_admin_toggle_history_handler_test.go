//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteAdminHandler_ListGroupToggleHistoryFiltersAndScopesTenant(t *testing.T) {
	subID := int64(41)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: 401,
		Status:      service.SubsiteStatusActive,
		SiteName:    "History Site",
	}
	changedAt := time.Date(2026, 12, 16, 8, 30, 0, 0, time.UTC)
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		toggleHistory: []service.SubsiteGroupToggleHistoryEntry{
			{
				ID:          7,
				SubsiteID:   subID,
				GroupID:     12,
				GroupName:   "Claude Core",
				DisplayName: "主力 Claude",
				OldEnabled:  false,
				NewEnabled:  true,
				ChangedAt:   changedAt,
			},
		},
	}
	subsiteSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups/toggle-history?action=listed&search=Claude&page=2&page_size=10", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, subID, repo.toggleHistorySubsiteID)
	require.Equal(t, service.SubsiteGroupToggleActionListed, repo.toggleHistoryFilter.Action)
	require.Equal(t, "Claude", repo.toggleHistoryFilter.Search)
	require.Equal(t, 2, repo.toggleHistoryFilter.Page)
	require.Equal(t, 10, repo.toggleHistoryFilter.PageSize)

	var resp struct {
		Data struct {
			Items    []service.SubsiteGroupToggleHistoryEntry `json:"items"`
			Total    int64                                    `json:"total"`
			Page     int                                      `json:"page"`
			PageSize int                                      `json:"page_size"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 1)
	require.Equal(t, int64(7), resp.Data.Items[0].ID)
	require.Equal(t, int64(12), resp.Data.Items[0].GroupID)
	require.Equal(t, "主力 Claude", resp.Data.Items[0].DisplayName)
	require.Equal(t, int64(1), resp.Data.Total)
	require.Equal(t, 2, resp.Data.Page)
	require.Equal(t, 10, resp.Data.PageSize)
}

func TestSubsiteAdminHandler_ListGroupToggleHistoryRejectsInvalidAction(t *testing.T) {
	subID := int64(42)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: 402,
		Status:      service.SubsiteStatusActive,
		SiteName:    "History Site",
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
	}
	subsiteSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups/toggle-history?action=deleted", nil))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "INVALID_REQUEST")
	require.Zero(t, repo.toggleHistorySubsiteID)
}
