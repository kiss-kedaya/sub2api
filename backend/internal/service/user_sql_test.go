//go:build unit

package service

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newUserSQLTestClient(t *testing.T) *dbent.Client {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	db, err := stdsql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, db))))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestValidateUserSignupSource(t *testing.T) {
	for _, valid := range []string{"email", "linuxdo", "wechat", "oidc", "github", "google", "dingtalk"} {
		require.NoError(t, ValidateUserSignupSource(valid))
	}
	require.Error(t, ValidateUserSignupSource("unknown"))
	require.Error(t, ValidateUserSignupSource(""))
}

func TestUserSQL_CRUDSoftDeleteAndProjections(t *testing.T) {
	ctx := context.Background()
	client := newUserSQLTestClient(t)

	// CreateUserSQL applies schema defaults.
	u1, err := CreateUserSQL(ctx, client, &User{
		Email:        "Alice@Example.com",
		PasswordHash: "hash-1",
		Username:     "alice",
		Balance:      12.5,
		SubsiteID:    UserPtr[int64](7),
	})
	require.NoError(t, err)
	require.Greater(t, u1.ID, int64(0))
	require.Equal(t, RoleUser, u1.Role)
	require.Equal(t, StatusActive, u1.Status)
	require.Equal(t, 5, u1.Concurrency)
	require.Equal(t, "email", u1.SignupSource)
	require.True(t, u1.BalanceNotifyEnabled)

	// InsertUserRowSQL preserves explicit 0 concurrency verbatim.
	u2, err := InsertUserRowSQL(ctx, client, &User{
		Email:        "bob@example.com",
		PasswordHash: "hash-2",
		Role:         RoleAdmin,
		Status:       StatusActive,
		Concurrency:  0,
	})
	require.NoError(t, err)
	require.Equal(t, 0, u2.Concurrency)
	require.Equal(t, RoleAdmin, u2.Role)

	// Normalized email lookup is case/whitespace insensitive.
	found, err := FindUsersByNormalizedEmailSQL(ctx, client, "  alice@example.com ")
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, u1.ID, found[0].ID)

	// Balance, concurrency, username, signup source, and login timestamps.
	n, err := AddUserBalanceSQL(ctx, client, u1.ID, 10.0, true)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	n, err = AddUserBalanceDecimalSQL(ctx, client, u1.ID, decimal.RequireFromString("1.23456789"), false)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	n, err = AddUserBalanceDecimalSQL(ctx, client, u1.ID, decimal.RequireFromString("2.00000001"), true)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	_, err = AddUserBalanceDecimalSQL(ctx, nil, u1.ID, decimal.NewFromInt(1), false)
	require.Error(t, err)
	n, err = AddUserConcurrencySQL(ctx, client, u1.ID, 3)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	require.NoError(t, UpdateUserUsernameSQL(ctx, client, u1.ID, "alice_v2"))
	require.NoError(t, UpdateUserSignupSourceSQL(ctx, client, u1.ID, "wechat"))
	require.Error(t, UpdateUserSignupSourceSQL(ctx, client, u1.ID, "invalid"))
	loginAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	require.NoError(t, TouchUserLoginSQL(ctx, client, u1.ID, loginAt))

	reloaded, err := GetUserByIDSQL(ctx, client, u1.ID)
	require.NoError(t, err)
	require.InDelta(t, 25.7345679, reloaded.Balance, 1e-8)
	require.InDelta(t, 12.00000001, reloaded.TotalRecharged, 1e-8)
	require.Equal(t, 8, reloaded.Concurrency)
	require.Equal(t, "alice_v2", reloaded.Username)
	require.Equal(t, "wechat", reloaded.SignupSource)
	require.NotNil(t, reloaded.LastLoginAt)
	require.NotNil(t, reloaded.LastActiveAt)
	require.True(t, reloaded.LastLoginAt.Equal(loginAt))

	// Batch / projection loaders.
	byID, err := ListUsersByIDsSQL(ctx, client, []int64{u1.ID, u2.ID, u1.ID})
	require.NoError(t, err)
	require.Len(t, byID, 2)

	compact, err := ListUsersByIDsCompactSQL(ctx, client, []int64{u1.ID, u2.ID})
	require.NoError(t, err)
	require.Equal(t, "alice_v2", compact[u1.ID].Username)

	authProj, err := ListUsersByIDsAuthProjectionSQL(ctx, client, []int64{u1.ID})
	require.NoError(t, err)
	require.NotNil(t, authProj[u1.ID].SubsiteID)
	require.Equal(t, int64(7), *authProj[u1.ID].SubsiteID)

	// Soft delete hides row by default, SkipSoftDelete still sees it, then hard delete removes it.
	affected, err := SoftDeleteUserByIDSQL(ctx, client, u1.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)

	_, err = GetUserByIDSQL(ctx, client, u1.ID)
	require.True(t, IsUserSQLNotFound(err))

	count, err := CountUsersSQL(ctx, client)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	deletedRow, err := GetUserByIDSQL(mixins.SkipSoftDelete(ctx), client, u1.ID)
	require.NoError(t, err)
	require.NotNil(t, deletedRow.DeletedAt)

	affected, err = SoftDeleteUserByIDSQL(mixins.SkipSoftDelete(ctx), client, u1.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)

	_, err = GetUserByIDSQL(mixins.SkipSoftDelete(ctx), client, u1.ID)
	require.True(t, IsUserSQLNotFound(err))

	// Hook interception works and cleans up cleanly.
	boom := errors.New("hook blocked")
	restore := SetUserCreateHookForTest(func(_ context.Context, _ *User) error {
		return boom
	})
	_, err = CreateUserSQL(ctx, client, &User{Email: "blocked@example.com", PasswordHash: "h"})
	require.ErrorIs(t, err, boom)
	restore()
}
