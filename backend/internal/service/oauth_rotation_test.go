//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// inFlightRotation simulates a provider that invalidates the old refresh token
// as soon as the call begins: canceling the caller mid-flight must not abort
// saving the rotated credentials.
type inFlightRotation struct {
	refreshAPIExecutorStub
	clientLeft func(context.Context)
}

func (e *inFlightRotation) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	e.clientLeft(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.refreshAPIExecutorStub.Refresh(ctx, account)
}

type contextBoundGrokCredentialRepo struct {
	*refreshAPIAccountRepo
}

func (r contextBoundGrokCredentialRepo) UpdateGrokOAuthCredentialsIfUnchanged(
	ctx context.Context,
	id int64,
	expected map[string]any,
	proxyID *int64,
	credentials map[string]any,
) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return r.refreshAPIAccountRepo.UpdateGrokOAuthCredentialsIfUnchanged(ctx, id, expected, proxyID, credentials)
}

func TestOAuthRotationInFlightKeepsADeadline(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), time.Minute)
	want, _ := parent.Deadline()
	cancel()

	ctx, stop := detachOAuthRotationContext(parent)
	defer stop()
	require.NoError(t, ctx.Err())
	got, ok := ctx.Deadline()
	require.True(t, ok)
	require.Equal(t, want, got)

	ctx, stop = detachOAuthRotationContext(context.Background())
	defer stop()
	got, ok = ctx.Deadline()
	require.True(t, ok)
	require.WithinDuration(t, time.Now().Add(defaultRefreshAttemptTimeout), got, time.Second)
}

func TestOAuthRotationInFlightOutlivesClientCancel(t *testing.T) {
	expiring := time.Now().Add(time.Second).Format(time.RFC3339)
	account := &Account{
		ID:          701,
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token":  "old-at",
			"refresh_token": "old-rt",
			"expires_at":    expiring,
		},
	}
	stored := snapshotOAuthRefreshAccount(account)
	repo := contextBoundGrokCredentialRepo{&refreshAPIAccountRepo{account: stored}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	executor := &inFlightRotation{
		clientLeft: func(context.Context) { cancel() },
		refreshAPIExecutorStub: refreshAPIExecutorStub{
			needsRefresh: true,
			credentials: map[string]any{
				"access_token":  "fresh-at",
				"refresh_token": "rotated-rt",
				"expires_at":    time.Now().Add(2 * time.Hour).Format(time.RFC3339),
			},
		},
	}

	res, err := NewOAuthRefreshAPI(repo, nil).RefreshIfNeeded(ctx, account, executor, 3*time.Minute)
	require.NoError(t, err)
	require.True(t, res.Refreshed)
	require.Equal(t, 1, executor.refreshCalls)
	require.Equal(t, "fresh-at", repo.account.GetCredential("access_token"))
	require.Equal(t, "rotated-rt", repo.account.GetCredential("refresh_token"))
}

func TestOAuthRotationPreCanceledCallerDoesNotStartRefresh(t *testing.T) {
	account := &Account{
		ID:          702,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token":  "old-at",
			"refresh_token": "old-rt",
			"expires_at":    time.Now().Add(time.Second).Format(time.RFC3339),
		},
	}
	repo := &refreshAPIAccountRepo{account: snapshotOAuthRefreshAccount(account)}
	executor := &refreshAPIExecutorStub{
		needsRefresh: true,
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewOAuthRefreshAPI(repo, nil).RefreshIfNeeded(ctx, account, executor, 3*time.Minute)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, executor.refreshCalls)
}
