//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserRepositoryCreatePreservesGitHubAndGoogleSignupSource(t *testing.T) {
	repo, _ := newUserEntRepo(t)
	ctx := context.Background()

	cases := []struct {
		name  string
		email string
		input string
		want  string
	}{
		{name: "github", email: "gh-src@example.com", input: "github", want: "github"},
		{name: "google", email: "gg-src@example.com", input: "google", want: "google"},
		{name: "github mixed case", email: "gh-case@example.com", input: "  GitHub ", want: "github"},
		{name: "google mixed case", email: "gg-case@example.com", input: " GOOGLE ", want: "google"},
		{name: "linuxdo", email: "ld-src@example.com", input: "linuxdo", want: "linuxdo"},
		{name: "dingtalk", email: "dt-src@example.com", input: "dingtalk", want: "dingtalk"},
		{name: "empty defaults to email", email: "empty-src@example.com", input: "", want: "email"},
		{name: "unknown defaults to email", email: "bad-src@example.com", input: "unknown_provider", want: "email"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := &service.User{
				Email:        tc.email,
				Username:     tc.email,
				PasswordHash: "hash",
				Role:         service.RoleUser,
				Status:       service.StatusActive,
				SignupSource: tc.input,
			}
			require.NoError(t, repo.Create(ctx, u))
			require.Equal(t, tc.want, u.SignupSource)

			reloaded, err := repo.GetByID(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, tc.want, reloaded.SignupSource)
			// Verify default BalanceNotifyEnabled stays true in DB for zero-value callers.
			require.True(t, reloaded.BalanceNotifyEnabled)
		})
	}
}

func TestUserRepositoryUpdateReusesTxFromContext(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	u := &service.User{
		Email:        "update-tx-reuse@example.com",
		Username:     "before-tx",
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, u))

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	u.Username = "inside-tx-rolled-back"
	require.NoError(t, repo.Update(txCtx, u, service.UserUpdateFields{Username: true}))

	// Visible inside the outer transaction.
	inTx, err := repo.GetByID(txCtx, u.ID)
	require.NoError(t, err)
	require.Equal(t, "inside-tx-rolled-back", inTx.Username)

	// Rolling back the outer transaction MUST revert repo.Update.
	require.NoError(t, tx.Rollback())

	afterRollback, err := repo.GetByID(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, "before-tx", afterRollback.Username)
}

func TestUserRepositoryListWithFiltersAPIKeySearchExcludesSoftDeletedKeys(t *testing.T) {
	repo, client := newUserEntRepo(t)
	ctx := context.Background()

	_, err := client.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS user_subscriptions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		group_id INTEGER NOT NULL,
		starts_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		expires_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		status TEXT NOT NULL DEFAULT 'active',
		daily_usage_usd REAL NOT NULL DEFAULT 0,
		weekly_usage_usd REAL NOT NULL DEFAULT 0,
		monthly_usage_usd REAL NOT NULL DEFAULT 0,
		daily_window_start TIMESTAMP NULL,
		weekly_window_start TIMESTAMP NULL,
		monthly_window_start TIMESTAMP NULL,
		assigned_by INTEGER NULL,
		assigned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		notes TEXT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		deleted_at TIMESTAMP NULL
	)`)
	require.NoError(t, err)

	activeUser := &service.User{
		Email:        "active-key-owner@example.com",
		Username:     "active-key-owner",
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, activeUser))

	deletedKeyUser := &service.User{
		Email:        "deleted-key-owner@example.com",
		Username:     "deleted-key-owner",
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, deletedKeyUser))

	now := time.Now().UTC()
	_, err = client.ExecContext(
		ctx,
		`INSERT INTO api_keys (user_id, key, key_prefix, name, status, created_at, updated_at, deleted_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6, NULL)`,
		activeUser.ID, nil, "tokpref-live99", "active-key", service.StatusActive, now,
	)
	require.NoError(t, err)

	// Soft-deleted API key preserves key_prefix (as Delete/DeleteWithAudit does) while deleted_at IS NOT NULL.
	_, err = client.ExecContext(
		ctx,
		`INSERT INTO api_keys (user_id, key, key_prefix, name, status, created_at, updated_at, deleted_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6, $7)`,
		deletedKeyUser.ID, nil, "tokpref-gone88", "deleted-key", service.StatusActive, now, now,
	)
	require.NoError(t, err)

	liveUsers, pageLive, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, service.UserListFilters{
		Search: "tokpref-live99",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), pageLive.Total)
	require.Len(t, liveUsers, 1)
	require.Equal(t, activeUser.ID, liveUsers[0].ID)

	deletedUsers, pageDeleted, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, service.UserListFilters{
		Search: "tokpref-gone88",
	})
	require.NoError(t, err)
	require.Equal(t, int64(0), pageDeleted.Total)
	require.Empty(t, deletedUsers)
}
