package repository

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestR4AccountOpsProjectionIncludesRefreshEligibility(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	mock.ExpectQuery(`SELECT .*proxy_id.*status, schedulable FROM accounts`).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "credentials_cipher", "proxy_id", "extra", "session_window_end", "status", "schedulable"}).AddRow(int64(9101), "synthetic-active", service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"api_key":"synthetic-r4-key"}`), nil, nil, []byte(`{}`), nil, service.StatusActive, true))
	repo := newAccountRepositoryWithSQL(client, db, nil)
	accounts, err := repo.ListAccountOpsSnapshots(context.Background(), []int64{9101})
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.True(t, accounts[0].IsActive())
	require.True(t, accounts[0].Schedulable)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountOpsProjectionHydratesProxyForWalletIdentity(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectQuery(`SELECT .*proxy_id.*FROM accounts`).WillReturnRows(
		sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "credentials_cipher", "proxy_id", "extra", "session_window_end", "status", "schedulable"}).
			AddRow(int64(9102), "synthetic-proxied", service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"api_key":"synthetic-r4-key","base_url":"https://shared.example.invalid/v1"}`), nil, int64(42), []byte(`{}`), nil, service.StatusActive, true),
	)
	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT .*FROM proxies WHERE deleted_at IS NULL AND id IN \(\$1\)`).WithArgs(int64(42)).WillReturnRows(
		sqlmock.NewRows([]string{
			"id", "name", "protocol", "host", "port",
			"username", "password", "password_cipher", "status",
			"expires_at", "fallback_mode", "backup_proxy_id", "expiry_warn_days",
			"created_at", "updated_at",
		}).AddRow(int64(42), "p1", "http", "proxy.example.invalid", 8080, "", "", nil, service.StatusActive, nil, "", nil, 0, now, now),
	)

	repo := newAccountRepositoryWithSQL(client, db, nil)
	accounts, err := repo.ListAccountOpsSnapshots(context.Background(), []int64{9102})
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.NotNil(t, accounts[0].ProxyID)
	require.Equal(t, int64(42), *accounts[0].ProxyID)
	require.NotNil(t, accounts[0].Proxy)
	require.Equal(t, int64(42), accounts[0].Proxy.ID)
	require.Equal(t, "http://proxy.example.invalid:8080", accounts[0].Proxy.URL())
	require.NoError(t, mock.ExpectationsWereMet())
}
