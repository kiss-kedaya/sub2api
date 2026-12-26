//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type subsiteRateSignalRepoStub struct {
	advSubsiteRepo
	historyBySubsite map[int64][]GroupRateChange
	historyErr       error
	userRatesErr     error
	historyCalls     int
	gotSubsiteID     int64
	gotGroupIDs      []int64
	gotSince         time.Time
}

func (r *subsiteRateSignalRepoStub) ListUserGroupRatesBySubsiteID(ctx context.Context, subsiteID int64) ([]SubsiteUserGroupRate, error) {
	if r.userRatesErr != nil {
		return nil, r.userRatesErr
	}
	return r.advSubsiteRepo.ListUserGroupRatesBySubsiteID(ctx, subsiteID)
}

func (r *subsiteRateSignalRepoStub) ListSubsiteGroupRateChangesSince(_ context.Context, subsiteID int64, groupIDs []int64, since time.Time) ([]GroupRateChange, error) {
	r.historyCalls++
	r.gotSubsiteID = subsiteID
	r.gotGroupIDs = append([]int64(nil), groupIDs...)
	r.gotSince = since
	if r.historyErr != nil {
		return nil, r.historyErr
	}
	allowed := make(map[int64]struct{}, len(groupIDs))
	for _, id := range groupIDs {
		allowed[id] = struct{}{}
	}
	var out []GroupRateChange
	for _, row := range r.historyBySubsite[subsiteID] {
		if _, ok := allowed[row.GroupID]; !ok {
			continue
		}
		if row.ChangedAt.Before(since) {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func TestGetGroupSignals_SubsiteTenantIsolatedRateHistory(t *testing.T) {
	const old = 30 * 24 * time.Hour
	subA := int64(55)
	subB := int64(56)
	userA := int64(505)
	userB := int64(506)

	t.Run("distributed subsite rate change reads subsite history only and never queries wholesale history", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {
						{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8},
						{SubsiteID: subA, GroupID: 2, Enabled: true, RateMultiplier: 0.9},
					},
				},
				userSubsite: map[int64]*int64{userA: &subA},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {
					rateSignalRow(10, 1, 1.5, 1.8, 2*time.Hour),
					rateSignalRow(11, 2, 1.1, 0.9, time.Hour),
				},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{
				// Platform wholesale history must NEVER be queried or exposed for distributed groups.
				rateSignalRow(1, 1, 0.8, 1.0, time.Hour),
			},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			{ID: 1, RateMultiplier: 1.8, CreatedAt: rateSignalNow.Add(-old)},
			{ID: 2, RateMultiplier: 0.9, CreatedAt: rateSignalNow.Add(-old)},
		}
		got := svc.GetGroupSignals(context.Background(), userA, groups, rateSignalNow)

		require.Zero(t, groupRepo.calls, "must never query platform group_rate_history for distributed groups")
		require.Equal(t, 1, subRepo.historyCalls)
		require.Equal(t, subA, subRepo.gotSubsiteID)
		require.ElementsMatch(t, []int64{1, 2}, subRepo.gotGroupIDs)
		require.Equal(t, rateSignalNow.Add(-GroupRateChangeWindow), subRepo.gotSince)

		require.NotNil(t, got[1].RecentRateChange)
		require.Equal(t, GroupRateUp, got[1].RecentRateChange.Direction)
		require.InDelta(t, 0.3, got[1].RecentRateChange.Delta, 1e-9)
		require.InDelta(t, 1.5, got[1].RecentRateChange.PreviousRate, 1e-9)

		require.NotNil(t, got[2].RecentRateChange)
		require.Equal(t, GroupRateDown, got[2].RecentRateChange.Direction)
		require.InDelta(t, 0.2, got[2].RecentRateChange.Delta, 1e-9)
		require.InDelta(t, 1.1, got[2].RecentRateChange.PreviousRate, 1e-9)
	})

	t.Run("mixed distributed and self-operated groups query isolated sources strictly by ownership", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {
						{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8},
					},
				},
				userSubsite: map[int64]*int64{userA: &subA},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {
					rateSignalRow(20, 1, 1.4, 1.8, 3*time.Hour),
				},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{
				rateSignalRow(1, 1, 0.8, 1.0, time.Hour),
				rateSignalRow(30, 101, 1.2, 0.95, 2*time.Hour),
			},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			{ID: 1, RateMultiplier: 1.8, CreatedAt: rateSignalNow.Add(-old)},
			{ID: 101, SubsiteID: &subA, RateMultiplier: 0.95, CreatedAt: rateSignalNow.Add(-old)},
		}
		got := svc.GetGroupSignals(context.Background(), userA, groups, rateSignalNow)

		require.Equal(t, 1, subRepo.historyCalls)
		require.Equal(t, []int64{1}, subRepo.gotGroupIDs)
		require.Equal(t, 1, groupRepo.calls)
		require.Equal(t, []int64{101}, groupRepo.gotIDs, "platform group_rate_history must ONLY be queried for self-operated group IDs")

		require.NotNil(t, got[1].RecentRateChange)
		require.Equal(t, GroupRateUp, got[1].RecentRateChange.Direction)
		require.InDelta(t, 1.4, got[1].RecentRateChange.PreviousRate, 1e-9)

		require.NotNil(t, got[101].RecentRateChange)
		require.Equal(t, GroupRateDown, got[101].RecentRateChange.Direction)
		require.InDelta(t, 0.25, got[101].RecentRateChange.Delta, 1e-9)
		require.InDelta(t, 1.2, got[101].RecentRateChange.PreviousRate, 1e-9)
	})

	t.Run("cross-subsite isolation hides other subsite distributed and self-operated history", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
					subB: {ID: subB, OwnerUserID: 2, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8}},
					subB: {{SubsiteID: subB, GroupID: 1, Enabled: true, RateMultiplier: 1.8}},
				},
				userSubsite: map[int64]*int64{userB: &subB},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				// Only subA edited group 1; subB has no history rows.
				subA: {rateSignalRow(40, 1, 1.4, 1.8, time.Hour)},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{
				rateSignalRow(41, 101, 1.2, 0.95, time.Hour),
			},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			{ID: 1, RateMultiplier: 1.8, CreatedAt: rateSignalNow.Add(-old)},
			// Foreign self-operated group owned by subA must never be queried for subB viewer.
			{ID: 101, SubsiteID: &subA, RateMultiplier: 0.95, CreatedAt: rateSignalNow.Add(-old)},
		}
		got := svc.GetGroupSignals(context.Background(), userB, groups, rateSignalNow)

		require.Zero(t, groupRepo.calls, "foreign self-operated group must never trigger group_rate_history lookup")
		require.Equal(t, subB, subRepo.gotSubsiteID)
		require.Empty(t, got)
	})

	t.Run("personal L2 override in subsite_user_group_rates suppresses rate hints for that group only", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {
						{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8},
						{SubsiteID: subA, GroupID: 2, Enabled: true, RateMultiplier: 1.6},
					},
				},
				userRates: map[int64][]SubsiteUserGroupRate{
					subA: {
						{SubsiteID: subA, UserID: userA, GroupID: 1, RateMultiplier: 1.3},
						{SubsiteID: subA, UserID: userA, GroupID: 101, RateMultiplier: 0.7},
					},
				},
				userSubsite: map[int64]*int64{userA: &subA},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {
					rateSignalRow(50, 1, 1.5, 1.8, time.Hour),
					rateSignalRow(51, 2, 1.4, 1.6, time.Hour),
				},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{
				rateSignalRow(52, 101, 1.0, 1.2, time.Hour),
			},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			{ID: 1, RateMultiplier: 1.3, CreatedAt: rateSignalNow.Add(-2 * time.Hour)},
			{ID: 2, RateMultiplier: 1.6, CreatedAt: rateSignalNow.Add(-old)},
			{ID: 101, SubsiteID: &subA, RateMultiplier: 0.7, CreatedAt: rateSignalNow.Add(-2 * time.Hour)},
		}
		got := svc.GetGroupSignals(context.Background(), userA, groups, rateSignalNow)

		require.True(t, got[1].IsNew)
		require.Nil(t, got[1].LaunchRate, "L2 personal rate hides launch rate")
		require.Nil(t, got[1].RecentRateChange, "L2 personal rate hides group base rate change")

		require.NotNil(t, got[2].RecentRateChange, "sibling group without L2 override keeps hint")
		require.InDelta(t, 1.4, got[2].RecentRateChange.PreviousRate, 1e-9)

		require.True(t, got[101].IsNew)
		require.Nil(t, got[101].LaunchRate)
		require.Nil(t, got[101].RecentRateChange, "L2 personal rate on self-operated group hides rate change")
	})

	t.Run("fails closed when subsite user rate lookup fails", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8}},
				},
				userSubsite: map[int64]*int64{userA: &subA},
			},
			userRatesErr: errors.New("subsite user rates unavailable"),
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {rateSignalRow(60, 1, 1.5, 1.8, time.Hour)},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{rateSignalRow(61, 101, 1.0, 1.2, time.Hour)},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			{ID: 1, RateMultiplier: 1.8, CreatedAt: rateSignalNow.Add(-old)},
			{ID: 101, SubsiteID: &subA, RateMultiplier: 1.2, CreatedAt: rateSignalNow.Add(-old)},
		}
		got := svc.GetGroupSignals(context.Background(), userA, groups, rateSignalNow)
		require.Zero(t, subRepo.historyCalls)
		require.Zero(t, groupRepo.calls)
		require.Empty(t, got)
	})

	t.Run("withholds un-overlaid wholesale rate and floor-clamped stale history", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {
						{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8},
						{SubsiteID: subA, GroupID: 2, Enabled: true, RateMultiplier: 1.5},
					},
				},
				userSubsite: map[int64]*int64{userA: &subA},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {
					rateSignalRow(70, 2, 1.2, 1.5, time.Hour),
				},
			},
		}
		svc := &APIKeyService{
			groupRepo:      &rateSignalGroupRepo{},
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			// Group 1 passed with un-overlaid wholesale 1.0 (< gCfg 1.8) while <24h old -> LaunchRate MUST be nil.
			{ID: 1, RateMultiplier: 1.0, CreatedAt: rateSignalNow.Add(-2 * time.Hour)},
			// Group 2 clamped by floor hike to 2.0 while subsite history new_rate is 1.5 -> stale hint withheld.
			{ID: 2, RateMultiplier: 2.0, CreatedAt: rateSignalNow.Add(-old)},
		}
		got := svc.GetGroupSignals(context.Background(), userA, groups, rateSignalNow)
		require.True(t, got[1].IsNew)
		require.Nil(t, got[1].LaunchRate, "must not expose un-overlaid wholesale rate as LaunchRate")
		require.Nil(t, got[1].RecentRateChange)
		require.NotContains(t, got, int64(2), "floor-clamped mismatch must withhold stale rate-change hint")
	})

	t.Run("supports anonymous tenant-domain viewer with zero wholesale leak", func(t *testing.T) {
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8}},
				},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {rateSignalRow(80, 1, 1.5, 1.8, time.Hour)},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{rateSignalRow(1, 1, 0.8, 1.0, time.Hour)},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}
		tenantCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
			ID:           subA,
			Status:       SubsiteStatusActive,
			Domain:       "partner.example.com",
			DomainStatus: SubsiteDomainStatusActive,
		})
		got := svc.GetGroupSignals(tenantCtx, 0, []Group{
			{ID: 1, RateMultiplier: 1.8, CreatedAt: rateSignalNow.Add(-old)},
		}, rateSignalNow)
		require.Zero(t, groupRepo.calls)
		require.NotNil(t, got[1].RecentRateChange)
		require.Equal(t, GroupRateUp, got[1].RecentRateChange.Direction)
		require.InDelta(t, 1.5, got[1].RecentRateChange.PreviousRate, 1e-9)
	})

	t.Run("hides recent_rate_change and skips history queries when subsite disables show_rate_change_hints", func(t *testing.T) {
		hide := false
		subRepo := &subsiteRateSignalRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive, ShowRateChangeHints: &hide},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subA: {{SubsiteID: subA, GroupID: 1, Enabled: true, RateMultiplier: 1.8}},
				},
				userSubsite: map[int64]*int64{userA: &subA},
			},
			historyBySubsite: map[int64][]GroupRateChange{
				subA: {rateSignalRow(90, 1, 0.96, 1.8, time.Hour)},
			},
		}
		groupRepo := &rateSignalGroupRepo{
			rows: []GroupRateChange{
				rateSignalRow(91, 101, 1.2, 0.95, time.Hour),
			},
		}
		svc := &APIKeyService{
			groupRepo:      groupRepo,
			subsiteService: NewSubsiteService(subRepo, nil, nil, nil, nil, nil),
		}

		groups := []Group{
			{ID: 1, RateMultiplier: 1.8, CreatedAt: rateSignalNow.Add(-old)},
			{ID: 101, SubsiteID: &subA, RateMultiplier: 0.95, CreatedAt: rateSignalNow.Add(-2 * time.Hour)},
		}

		// Authenticated subsite user
		gotUser := svc.GetGroupSignals(context.Background(), userA, groups, rateSignalNow)
		require.Zero(t, subRepo.historyCalls, "must skip subsite rate history query when show_rate_change_hints=false")
		require.Zero(t, groupRepo.calls, "must skip self-operated rate history query when show_rate_change_hints=false")
		require.NotContains(t, gotUser, int64(1), "distributed group must not emit recent_rate_change")
		require.True(t, gotUser[101].IsNew, "new-group badge remains available")
		require.Nil(t, gotUser[101].RecentRateChange, "self-operated group must not emit recent_rate_change")
		require.Nil(t, gotUser[101].LaunchRate, "must not emit launch_rate from suppressed rate history")

		// Anonymous active subsite domain viewer
		tenantCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
			ID:           subA,
			Status:       SubsiteStatusActive,
			Domain:       "partner.example.com",
			DomainStatus: SubsiteDomainStatusActive,
		})
		gotAnon := svc.GetGroupSignals(tenantCtx, 0, groups, rateSignalNow)
		require.Zero(t, subRepo.historyCalls)
		require.Zero(t, groupRepo.calls)
		require.NotContains(t, gotAnon, int64(1))
		require.Nil(t, gotAnon[101].RecentRateChange)
	})
}
