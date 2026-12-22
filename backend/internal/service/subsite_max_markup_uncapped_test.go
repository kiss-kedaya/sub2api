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
	lastInput SubsiteAdminConfigUpdateInput
	subsite   *Subsite
}

func (r *maxMarkupSubsiteRepoStub) UpdateSubsiteAdminConfig(_ context.Context, _ int64, input SubsiteAdminConfigUpdateInput) (*Subsite, error) {
	r.lastInput = input
	cp := *r.subsite
	if input.MaxMarkupRatio != nil {
		cp.MaxMarkupRatio = *input.MaxMarkupRatio
	}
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
