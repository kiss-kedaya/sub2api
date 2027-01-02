package service

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/stretchr/testify/require"
)

func TestNormalizeGrokSnapshotWindowResets_BackfillsExpiredRetryAfterBoundary(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 30, 0, time.UTC)
	updatedAt := now.Add(-20 * time.Second)
	retryAfter := 10
	expectedBoundary := updatedAt.Add(time.Duration(retryAfter) * time.Second)
	zero := int64(0)
	nonZero := int64(5)
	existingUnix := updatedAt.Add(-5 * time.Second).Unix()
	existingAt := time.Unix(existingUnix, 0).UTC().Format(time.RFC3339)

	t.Run("exhausted window without reset receives expired retry boundary", func(t *testing.T) {
		snapshot := &xai.QuotaSnapshot{
			UpdatedAt:         updatedAt.Format(time.RFC3339),
			RetryAfterSeconds: &retryAfter,
			Requests:          &xai.QuotaWindow{Remaining: &zero},
			Tokens:            &xai.QuotaWindow{Remaining: &nonZero},
		}

		resetAt, limited := grokRateLimitResetAt(snapshot, now)
		require.False(t, limited)
		normalizeGrokSnapshotWindowResets(snapshot, resetAt, limited, now)

		require.NotNil(t, snapshot.Requests.ResetUnix)
		require.Equal(t, expectedBoundary.Unix(), *snapshot.Requests.ResetUnix)
		require.Equal(t, expectedBoundary.Format(time.RFC3339), snapshot.Requests.ResetAt)
		require.Nil(t, snapshot.Tokens.ResetUnix, "non-exhausted window must remain untouched")
		require.Empty(t, snapshot.Tokens.ResetAt)
	})

	t.Run("does not overwrite window that already has reset", func(t *testing.T) {
		snapshot := &xai.QuotaSnapshot{
			UpdatedAt:         updatedAt.Format(time.RFC3339),
			RetryAfterSeconds: &retryAfter,
			Requests:          &xai.QuotaWindow{Remaining: &zero, ResetUnix: &existingUnix, ResetAt: existingAt},
			Tokens:            &xai.QuotaWindow{Remaining: &zero},
		}

		normalizeGrokSnapshotWindowResets(snapshot, time.Time{}, false, now)

		require.NotNil(t, snapshot.Requests.ResetUnix)
		require.Equal(t, existingUnix, *snapshot.Requests.ResetUnix)
		require.Equal(t, existingAt, snapshot.Requests.ResetAt)
		require.NotNil(t, snapshot.Tokens.ResetUnix)
		require.Equal(t, expectedBoundary.Unix(), *snapshot.Tokens.ResetUnix)
		require.Equal(t, expectedBoundary.Format(time.RFC3339), snapshot.Tokens.ResetAt)
	})

	t.Run("ignores non-expired retry boundary when not limited", func(t *testing.T) {
		futureRetry := 60
		snapshot := &xai.QuotaSnapshot{
			UpdatedAt:         updatedAt.Format(time.RFC3339),
			RetryAfterSeconds: &futureRetry,
			Requests:          &xai.QuotaWindow{Remaining: &zero},
		}

		normalizeGrokSnapshotWindowResets(snapshot, time.Time{}, false, now)

		require.Nil(t, snapshot.Requests.ResetUnix)
		require.Empty(t, snapshot.Requests.ResetAt)
	})

	t.Run("limited path still normalizes via resetAt", func(t *testing.T) {
		futureReset := now.Add(45 * time.Second)
		snapshot := &xai.QuotaSnapshot{
			UpdatedAt:         now.Format(time.RFC3339),
			RetryAfterSeconds: &retryAfter,
			Requests:          &xai.QuotaWindow{Remaining: &zero},
		}

		normalizeGrokSnapshotWindowResets(snapshot, futureReset, true, now)

		require.NotNil(t, snapshot.Requests.ResetUnix)
		require.Equal(t, futureReset.Unix(), *snapshot.Requests.ResetUnix)
		require.Equal(t, futureReset.UTC().Format(time.RFC3339), snapshot.Requests.ResetAt)
	})
}
