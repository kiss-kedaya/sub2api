package repository

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestR4AccountOpsProjectionIncludesRefreshEligibility(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	mock.ExpectQuery(`SELECT .*proxy_id.*subsite_id.*status, schedulable FROM accounts`).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "credentials_cipher", "proxy_id", "subsite_id", "extra", "session_window_end", "status", "schedulable"}).AddRow(int64(9101), "synthetic-active", service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"api_key":"synthetic-r4-key"}`), nil, nil, nil, []byte(`{}`), nil, service.StatusActive, true))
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
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectQuery(`SELECT .*proxy_id.*subsite_id.*FROM accounts WHERE deleted_at IS NULL AND subsite_id IS NULL`).WillReturnRows(
		sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "credentials_cipher", "proxy_id", "subsite_id", "extra", "session_window_end", "status", "schedulable"}).
			AddRow(int64(9102), "synthetic-proxied", service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"api_key":"synthetic-r4-key","base_url":"https://shared.example.invalid/v1"}`), nil, int64(42), nil, []byte(`{}`), nil, service.StatusActive, true).
			AddRow(int64(9103), "synthetic-subsite-leaked", service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"api_key":"synthetic-r4-key"}`), nil, int64(42), int64(77), []byte(`{}`), nil, service.StatusActive, true),
	)
	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT .*FROM proxies WHERE deleted_at IS NULL AND id IN \(\$1\)`).WithArgs(int64(42)).WillReturnRows(
		sqlmock.NewRows([]string{
			"id", "name", "protocol", "host", "port",
			"username", "password", "password_cipher", "status",
			"expires_at", "fallback_mode", "backup_proxy_id", "expiry_warn_days",
			"subsite_id", "created_at", "updated_at",
		}).AddRow(int64(42), "p1", "http", "proxy.example.invalid", 8080, "", "", nil, service.StatusActive, nil, "", nil, 0, nil, now, now),
	)

	repo := newAccountRepositoryWithSQL(client, db, nil)
	accounts, err := repo.ListAccountOpsSnapshots(context.Background(), []int64{9102, 9103})
	require.NoError(t, err)
	require.Len(t, accounts, 1, "subsite self-operated accounts must never enter main-site AccountOps snapshots")
	require.Equal(t, int64(9102), accounts[0].ID)
	require.NotNil(t, accounts[0].ProxyID)
	require.Equal(t, int64(42), *accounts[0].ProxyID)
	require.NotNil(t, accounts[0].Proxy)
	require.Equal(t, int64(42), accounts[0].Proxy.ID)
	require.Equal(t, "http://proxy.example.invalid:8080", accounts[0].Proxy.URL())
	require.NoError(t, mock.ExpectationsWereMet())
}
