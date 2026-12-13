package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupOCRPriceEntityProjection(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	groupRepo := newGroupRepositoryWithSQL(client, repo.sql)
	ctx := context.Background()

	for i, price := range []*float64{nil, func() *float64 { v := 0.0; return &v }(), func() *float64 { v := 2.5; return &v }()} {
		in := &service.Group{
			Name:               fmt.Sprintf("ocr-%d", i),
			Platform:           service.PlatformOpenAI,
			Status:             service.StatusActive,
			SubscriptionType:   service.SubscriptionTypeStandard,
			RateMultiplier:     1.0,
			OCRPricePer1kPages: price,
		}
		require.NoError(t, groupRepo.Create(ctx, in))
		group, err := groupRepo.GetByID(ctx, in.ID)
		require.NoError(t, err)
		require.Equal(t, price, group.OCRPricePer1kPages)
	}
}

func TestDeepSeekToolsUpstreamProfileHasNoShorterHeaderTimer(t *testing.T) {
	svc := &httpUpstreamService{}
	settings := svc.applyProfilePoolSettings(poolSettings{responseHeaderTimeout: time.Second}, service.HTTPUpstreamProfileDeepSeekTools)
	require.Zero(t, settings.responseHeaderTimeout)
	transport, err := buildUpstreamTransport(settings, nil, upstreamProtocolModeDefault)
	require.NoError(t, err)
	require.Zero(t, transport.ResponseHeaderTimeout)
	transport.CloseIdleConnections()
}
