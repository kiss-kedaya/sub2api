package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type searchIDFallbackSubsiteRepo struct {
	SubsiteRepository
	users []SubsiteUserSummary
	rates []SubsiteUserInviteRate
}

func (r *searchIDFallbackSubsiteRepo) ListSubsiteUsers(_ context.Context, subsiteID int64, filter SubsiteUserFilter) ([]SubsiteUserSummary, *pagination.PaginationResult, error) {
	kw := strings.ToLower(strings.TrimSpace(filter.Search))
	out := make([]SubsiteUserSummary, 0)
	for _, u := range r.users {
		if u.SubsiteID != subsiteID {
			continue
		}
		// Deliberately only match email/username to verify SearchOwnerUsageUsers'
		// fallback path resolves exact IDs via GetSubsiteUserByID.
		if kw != "" && !strings.Contains(strings.ToLower(u.Email), kw) && !strings.Contains(strings.ToLower(u.Username), kw) {
			continue
		}
		out = append(out, u)
	}
	if filter.PageSize > 0 && len(out) > filter.PageSize {
		out = out[:filter.PageSize]
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: 1, PageSize: filter.PageSize, Pages: 1}, nil
}

func (r *searchIDFallbackSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	for _, u := range r.users {
		if u.ID == userID && u.SubsiteID == subsiteID {
			cp := u
			return &cp, nil
		}
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *searchIDFallbackSubsiteRepo) ListSubsiteUserInviteRates(_ context.Context, subsiteID int64, params pagination.PaginationParams) ([]SubsiteUserInviteRate, *pagination.PaginationResult, error) {
	out := make([]SubsiteUserInviteRate, 0)
	for _, rt := range r.rates {
		if rt.SubsiteID == subsiteID {
			out = append(out, rt)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func TestSubsiteConsoleService_IDSearchFallbackAndAffiliateRates(t *testing.T) {
	const subID int64 = 10
	const otherSubID int64 = 20
	repo := &searchIDFallbackSubsiteRepo{
		users: []SubsiteUserSummary{
			{ID: 42, Email: "target@example.com", Username: "target", Status: StatusActive, SubsiteID: subID},
			{ID: 142, Email: "u42@example.com", Username: "other42", Status: StatusActive, SubsiteID: subID},
			{ID: 99, Email: "other-tenant@example.com", Username: "other", Status: StatusActive, SubsiteID: otherSubID},
		},
		rates: []SubsiteUserInviteRate{
			{SubsiteID: subID, UserID: 142, RatePercent: 15},
			{SubsiteID: subID, UserID: 42, RatePercent: 15},
		},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	svc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	sub := &Subsite{ID: subID}
	ctx := context.Background()

	// Fallback SearchOwnerUsageUsers: "#42" finds user 42 first; "42" prioritizes exact ID 42 ahead of email-matched 142.
	byHash, err := svc.SearchOwnerUsageUsers(ctx, sub, " #42 ", 10)
	require.NoError(t, err)
	require.Len(t, byHash, 1)
	require.Equal(t, int64(42), byHash[0].ID)

	byBare, err := svc.SearchOwnerUsageUsers(ctx, sub, "42", 10)
	require.NoError(t, err)
	require.Len(t, byBare, 2)
	require.Equal(t, int64(42), byBare[0].ID)
	require.Equal(t, int64(142), byBare[1].ID)

	// Cross-subsite ID must not leak.
	cross, err := svc.SearchOwnerUsageUsers(ctx, sub, "#99", 10)
	require.NoError(t, err)
	require.Empty(t, cross)

	// ListOwnerAffiliateUserRates configuredOnly: "#42" matches user 42; "42" puts exact 42 before 142.
	ratesHash, pageHash, err := svc.ListOwnerAffiliateUserRates(ctx, sub, SubsiteUserFilter{
		Search:           "#42",
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	}, true)
	require.NoError(t, err)
	require.EqualValues(t, 1, pageHash.Total)
	require.Len(t, ratesHash, 1)
	require.Equal(t, int64(42), ratesHash[0].UserID)

	ratesBare, pageBare, err := svc.ListOwnerAffiliateUserRates(ctx, sub, SubsiteUserFilter{
		Search:           "42",
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	}, true)
	require.NoError(t, err)
	require.EqualValues(t, 2, pageBare.Total)
	require.Len(t, ratesBare, 2)
	require.Equal(t, int64(42), ratesBare[0].UserID)
}
