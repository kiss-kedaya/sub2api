//go:build unit

package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type asyncVideoBillingRepo struct {
	service.UsageBillingRepository
	applied chan string
	err     error
}

func (r *asyncVideoBillingRepo) Apply(_ context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
	r.applied <- cmd.RequestID
	return &service.UsageBillingApplyResult{}, r.err
}

type asyncVideoBindings struct {
	grokMediaSlotBindings
	released chan error
}

func (b *asyncVideoBindings) ReleaseGrokVideoBilled(ctx context.Context, key string) error {
	err := ctx.Err()
	if _, ok := ctx.Deadline(); !ok {
		err = errors.New("claim cleanup must have a deadline")
	}
	if err == nil {
		delete(b.billed, key)
	}
	b.released <- err
	return err
}

func TestGrokMediaBillingMandatoryAndDetachedRelease(t *testing.T) {
	for _, tc := range []struct {
		name    string
		full    bool
		timeout time.Duration
	}{
		{name: "full queue falls back inline", full: true, timeout: time.Second},
		{name: "failed write releases claim after task deadline", timeout: time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
				WorkerCount: 1, QueueSize: 1, OverflowPolicy: "drop", TaskTimeout: tc.timeout,
			})
			t.Cleanup(pool.Stop)
			billing := &asyncVideoBillingRepo{applied: make(chan string, 2)}
			if tc.full {
				started, release := make(chan struct{}), make(chan struct{})
				t.Cleanup(func() { close(release) })
				pool.Submit(func(context.Context) { close(started); <-release })
				<-started
				require.False(t, pool.Submit(func(context.Context) {}).Dropped())
			} else {
				billing.err = errors.New("billing write failed")
			}
			bindings := &asyncVideoBindings{released: make(chan error, 1)}
			cfg := &config.Config{}
			logs := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
			gateway := service.NewOpenAIGatewayService(nil, logs, billing, nil, nil, nil, bindings, cfg, nil, nil,
				service.NewBillingService(cfg, nil), nil, nil, nil, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
			h := &OpenAIGatewayHandler{gatewayService: gateway, usageRecordWorkerPool: pool}
			c, _ := grokMediaSlotContext(t.Context(), false)
			key, _ := middleware.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			key.Group.RateMultiplier = 1
			subject, _ := middleware.GetAuthSubjectFromContext(c)
			account := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
			taskID := "video-task-1"
			bill := &service.OpenAIForwardResult{
				RequestID:            service.StableGrokVideoBillingRequestID(taskID),
				ResponseID:           taskID,
				Model:                "grok-imagine-video",
				BillingModel:         "grok-imagine-video",
				VideoCount:           1,
				VideoResolution:      "480p",
				VideoDurationSeconds: 8,
			}
			claimed, err := gateway.ClaimGrokVideoBilling(t.Context(), taskID, subject.UserID, key.ID)
			require.NoError(t, err)
			require.True(t, claimed)
			require.Len(t, bindings.billed, 1)

			require.NoError(t, recordGrokMediaUsage(c, h, zap.NewNop(), key, subject, nil, account, bill, bill.Model, nil, taskID))
			if tc.full {
				require.Len(t, billing.applied, 1, "a claimed video bill must not be dropped when pool is full")
				require.Equal(t, service.StableGrokVideoBillingRequestID(taskID), <-billing.applied)
				require.Len(t, logs.created, 1)
				return
			}
			select {
			case err := <-bindings.released:
				require.NoError(t, err)
				require.Empty(t, bindings.billed, "failed billing must clear the actual claim key")
			case <-time.After(3 * time.Second):
				t.Fatal("claim not released after failed billing")
			}
		})
	}
}
