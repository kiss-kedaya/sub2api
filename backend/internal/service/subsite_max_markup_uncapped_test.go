//go:build unit

package service

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

type maxMarkupSubsiteRepoStub struct {
	SubsiteRepository
	lastInput  SubsiteAdminConfigUpdateInput
	subsite    *Subsite
	createdSub *Subsite
	nextID     int64
}

func (r *maxMarkupSubsiteRepoStub) UpdateSubsiteAdminConfig(_ context.Context, _ int64, input SubsiteAdminConfigUpdateInput) (*Subsite, error) {
	r.lastInput = input
	cp := *r.subsite
	if input.MaxMarkupRatio != nil {
		cp.MaxMarkupRatio = *input.MaxMarkupRatio
	}
	return &cp, nil
}

func (r *maxMarkupSubsiteRepoStub) GetLatestApplicationByUserID(context.Context, int64) (*SubsiteApplication, error) {
	return nil, ErrSubsiteApplicationNotFound
}

func (r *maxMarkupSubsiteRepoStub) CreateSubsite(_ context.Context, sub *Subsite) error {
	r.nextID++
	sub.ID = r.nextID
	cp := *sub
	r.createdSub = &cp
	return nil
}

func (r *maxMarkupSubsiteRepoStub) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return &SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (r *maxMarkupSubsiteRepoStub) ListDomainsBySubsiteID(context.Context, int64) ([]SubsiteDomain, error) {
	return []SubsiteDomain{}, nil
}

func (r *maxMarkupSubsiteRepoStub) CountUsersBySubsiteIDs(context.Context, []int64) (map[int64]int64, error) {
	return map[int64]int64{}, nil
}

func (r *maxMarkupSubsiteRepoStub) GetSubsiteByID(_ context.Context, _ int64) (*Subsite, error) {
	if r.createdSub == nil {
		return nil, ErrSubsiteNotFound
	}
	cp := *r.createdSub
	return &cp, nil
}

type maxMarkupOwnerUserRepoStub struct {
	UserRepository
	owner *User
}

func (r *maxMarkupOwnerUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	if r.owner == nil || r.owner.ID != id {
		return nil, ErrUserNotFound
	}
	cp := *r.owner
	return &cp, nil
}

func TestSubsitePricing_MaxMarkupRatioUncapped(t *testing.T) {
	// ComputeSubsiteEffectiveRate enforces floor only and ignores legacy maxMarkupRatio.
	require.Equal(t, 50.0, ComputeSubsiteEffectiveRate(1.5, 50.0, 3.0))
	require.Equal(t, 1.5, ComputeSubsiteEffectiveRate(1.5, 0.5, 3.0))

	repo := &maxMarkupSubsiteRepoStub{
		subsite: &Subsite{ID: 7, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)

	// Values > 20.0 (previously rejected by obsolete 1.0..20.0 cap) must now be accepted.
	for _, ratio := range []float64{0.5, 3.0, 25.0, 250.5, 999999.0} {
		v := ratio
		updated, err := svc.AdminUpdateSubsiteConfig(context.Background(), 7, SubsiteAdminConfigUpdateInput{
			MaxMarkupRatio: &v,
		})
		require.NoError(t, err, "ratio=%v should be accepted", ratio)
		require.Equal(t, ratio, updated.MaxMarkupRatio)
	}

	// Omitted MaxMarkupRatio remains nil and preserves existing stored value.
	updated, err := svc.AdminUpdateSubsiteConfig(context.Background(), 7, SubsiteAdminConfigUpdateInput{})
	require.NoError(t, err)
	require.Nil(t, repo.lastInput.MaxMarkupRatio)
	require.Equal(t, 3.0, updated.MaxMarkupRatio)

	// Non-positive, non-finite, and PG NUMERIC(12,6) overflow values are still rejected.
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1), 1000000} {
		v := bad
		_, err := svc.AdminUpdateSubsiteConfig(context.Background(), 7, SubsiteAdminConfigUpdateInput{
			MaxMarkupRatio: &v,
		})
		require.Error(t, err, "bad ratio=%v must be rejected", bad)
	}
}

func TestSubsiteConsole_AdminCreateSubsite_MaxMarkupRatioUncapped(t *testing.T) {
	ctx := context.Background()
	repo := &maxMarkupSubsiteRepoStub{}
	userRepo := &maxMarkupOwnerUserRepoStub{
		owner: &User{ID: 88, Email: "owner@example.com", Username: "owner", Status: StatusActive},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	freezeDays := 7

	// 1. Omitted (0) defaults to SubsiteDefaultMaxMarkupRatio (3.0).
	view, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
		OwnerUserID:          88,
		SiteName:             "DefaultSub",
		RebateMode:           SubsiteRebateModeHybrid,
		CommissionFreezeDays: &freezeDays,
	})
	require.NoError(t, err)
	require.Equal(t, SubsiteDefaultMaxMarkupRatio, view.Subsite.MaxMarkupRatio)

	// 2. Uncapped positive values > 20.0 (and < 1.0) up to PG NUMERIC(12,6) ceiling succeed.
	for _, ratio := range []float64{0.5, 25.0, 250.5, 999999.0} {
		view, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
			OwnerUserID:          88,
			SiteName:             "UncappedSub",
			RebateMode:           SubsiteRebateModeHybrid,
			MaxMarkupRatio:       ratio,
			CommissionFreezeDays: &freezeDays,
		})
		require.NoError(t, err, "create ratio=%v should be accepted", ratio)
		require.Equal(t, ratio, view.Subsite.MaxMarkupRatio)
	}

	// 3. Negative, non-finite, and PG overflow (> 999999) values are rejected.
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), 1000000} {
		_, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
			OwnerUserID:          88,
			SiteName:             "BadSub",
			RebateMode:           SubsiteRebateModeHybrid,
			MaxMarkupRatio:       bad,
			CommissionFreezeDays: &freezeDays,
		})
		require.Error(t, err, "create bad ratio=%v must be rejected", bad)
		require.Contains(t, err.Error(), "max_markup_ratio must be a positive number <= 999999")
	}
}
