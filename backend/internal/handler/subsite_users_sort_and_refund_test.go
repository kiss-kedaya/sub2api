//go:build unit

package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type sortAndRefundCaptureSubsiteRepo struct {
	*m1StubSubsiteRepo
	lastUserFilter service.SubsiteUserFilter
	usersList      []service.SubsiteUserSummary
}

func (r *sortAndRefundCaptureSubsiteRepo) ListSubsiteUsers(_ context.Context, _ int64, filter service.SubsiteUserFilter) ([]service.SubsiteUserSummary, *pagination.PaginationResult, error) {
	r.lastUserFilter = filter
	return append([]service.SubsiteUserSummary(nil), r.usersList...), &pagination.PaginationResult{
		Total:    int64(len(r.usersList)),
		Page:     filter.Page,
		PageSize: filter.Limit(),
	}, nil
}

func TestSubsiteAdminHandler_ListUsers_SortParamsAndRefundSerialization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	sub := &service.Subsite{
		ID:          7,
		OwnerUserID: 10,
		Status:      service.SubsiteStatusActive,
		SiteName:    "SortTestSubsite",
	}
	baseRepo := &m1StubSubsiteRepo{
		r1r2HandlerSubsiteRepo: &r1r2HandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{7: sub},
		},
		groupCfgs: make(map[int64]service.SubsiteGroupConfig),
	}
	repo := &sortAndRefundCaptureSubsiteRepo{
		m1StubSubsiteRepo: baseRepo,
		usersList: []service.SubsiteUserSummary{
			{
				ID:             501,
				Email:          "refunded@sub.test",
				Username:       "RefundedUser",
				Status:         service.StatusActive,
				Balance:        60,
				TotalRecharged: 60,
				RefundedAmount: 40,
				FundingBreakdown: service.SubsiteUserFundingBreakdown{
					UserRecharged:  60,
					RefundedAmount: 40,
					TotalFunded:    60,
				},
				CreatedAt: now,
			},
			{
				ID:             502,
				Email:          "clean@sub.test",
				Username:       "CleanUser",
				Status:         service.StatusActive,
				Balance:        100,
				TotalRecharged: 100,
				FundingBreakdown: service.SubsiteUserFundingBreakdown{
					UserRecharged: 100,
					TotalFunded:   100,
				},
				CreatedAt: now,
			},
		},
	}

	settingSvc := service.NewSettingService(&r1r2HandlerSettingRepo{}, &config.Config{})
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteAdminHandler(consoleSvc)

	w := runSubsiteHandlerReq(
		h.ListUsers,
		sub,
		http.MethodGet,
		"/api/v1/subsite-admin/users?page=2&page_size=10&sort_by=total_recharged&sort_order=asc&search=alice&status=active",
		nil,
	)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "total_recharged", repo.lastUserFilter.SortBy)
	require.Equal(t, "asc", repo.lastUserFilter.SortOrder)
	require.Equal(t, "alice", repo.lastUserFilter.Search)
	require.Equal(t, "active", repo.lastUserFilter.Status)
	require.Equal(t, 2, repo.lastUserFilter.Page)
	require.Equal(t, 10, repo.lastUserFilter.PageSize)

	body := w.Body.String()
	// Refunded user serializes net total_recharged + refunded_amount in top-level and funding_breakdown.
	require.Contains(t, body, `"id":501`)
	require.Contains(t, body, `"total_recharged":60,"refunded_amount":40`)
	require.Contains(t, body, `"user_recharged":60,"refunded_amount":40,"total_funded":60`)
	// Clean user omits refunded_amount to keep backward-compatible JSON shape.
	require.Contains(t, body, `"user_recharged":100,"total_funded":100`)
}
