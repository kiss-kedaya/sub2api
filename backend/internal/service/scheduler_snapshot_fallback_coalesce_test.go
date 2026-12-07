//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type panickingFallbackRepo struct {
	AccountRepository
}

func (panickingFallbackRepo) ListModelAvailabilityCandidates(context.Context, *int64, []string, bool) ([]Account, error) {
	panic("simulated db panic")
}

func TestSchedulerFallbackPanicConvertedToError(t *testing.T) {
	svc := NewSchedulerSnapshotService(nil, nil, panickingFallbackRepo{}, nil, nil)
	accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.Nil(t, accounts)
	require.Error(t, err)
	require.Contains(t, err.Error(), "simulated db panic")
}

func TestFilterAccountsBySchedulingThresholdCompactsInPlace(t *testing.T) {
	svc := &GatewayService{}
	accounts := []Account{{ID: 1}, {ID: 2}, {ID: 3}}
	filtered := svc.filterAccountsBySchedulingThreshold(context.Background(), accounts)
	require.Equal(t, []int64{1, 2, 3}, []int64{filtered[0].ID, filtered[1].ID, filtered[2].ID})
	require.Same(t, &accounts[0], &filtered[0])
}
