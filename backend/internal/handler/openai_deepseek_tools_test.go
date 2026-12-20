package handler

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestLogDeepSeekToolsRoutingFailure(t *testing.T) {
	groupID := int64(42)
	apiKey := &service.APIKey{
		ID:            7,
		Key:           "secret-should-never-appear-in-logs",
		GroupID:       &groupID,
		RouteGroupIDs: []int64{42, 99},
	}

	tests := []struct {
		name      string
		ctx       context.Context
		err       error
		explicit  bool
		wantLevel zapcore.Level
		wantReas  string
	}{
		{
			name:      "no available accounts warns with identifiers",
			ctx:       context.Background(),
			err:       service.ErrNoAvailableAccounts,
			explicit:  false,
			wantLevel: zap.WarnLevel,
			wantReas:  "no_available_accounts",
		},
		{
			name:      "context canceled logs info",
			ctx:       context.Background(),
			err:       context.Canceled,
			explicit:  true,
			wantLevel: zap.InfoLevel,
			wantReas:  "context_canceled",
		},
		{
			name:      "context deadline exceeded warns",
			ctx:       context.Background(),
			err:       context.DeadlineExceeded,
			explicit:  false,
			wantLevel: zap.WarnLevel,
			wantReas:  "context_deadline_exceeded",
		},
		{
			name:      "other routing error warns",
			ctx:       context.Background(),
			err:       errors.New("catalog unavailable"),
			explicit:  true,
			wantLevel: zap.WarnLevel,
			wantReas:  "routing_failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			logDeepSeekToolsRoutingFailure(zap.New(core), tc.ctx, apiKey, tc.explicit, tc.err)

			entries := logs.FilterMessage("deepseek_tools.routing_prepare_failed").All()
			require.Len(t, entries, 1)
			entry := entries[0]
			require.Equal(t, tc.wantLevel, entry.Level)
			fields := entry.ContextMap()
			require.Equal(t, service.PlatformDeepseek, fields["platform"])
			require.Equal(t, tc.wantReas, fields["reason"])
			require.Equal(t, tc.explicit, fields["has_explicit_model"])
			require.Equal(t, int64(42), fields["group_id"])
			require.Equal(t, []any{int64(42), int64(99)}, fields["candidate_group_ids"])
			require.NotContains(t, entry.ContextMap(), "key")
			require.NotContains(t, entry.Message, apiKey.Key)
			for _, v := range fields {
				if s, ok := v.(string); ok {
					require.NotContains(t, s, apiKey.Key)
				}
			}
		})
	}
}
