package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountListSearchMatchesSafeUpstreamURLsAndEscapesLike(t *testing.T) {
	forbiddenTokens := []string{
		"credentials::text",
		"extra::text",
		"credentials_cipher",
		"api_key",
		"access_token",
		"refresh_token",
		"session_key",
		"secret",
		"password",
	}

	expectedPGFields := []string{
		"COALESCE(credentials ->> 'base_url', '')",
		"COALESCE(credentials ->> 'custom_base_url', '')",
		"COALESCE(credentials -> 'api_base_urls' ->> 'chat_completions', '')",
		"COALESCE(credentials -> 'api_base_urls' ->> 'responses', '')",
		"COALESCE(credentials -> 'api_base_urls' ->> 'anthropic', '')",
		"COALESCE(credentials -> 'api_base_urls' ->> 'gemini', '')",
		"COALESCE(extra ->> 'custom_base_url', '')",
		"COALESCE(extra ->> 'upstream_billing_site', '')",
	}

	expectedSQLiteFields := []string{
		"COALESCE(CAST(json_extract(credentials, '$.base_url') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.custom_base_url') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.chat_completions') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.responses') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.anthropic') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.gemini') AS TEXT), '')",
		"COALESCE(CAST(json_extract(extra, '$.custom_base_url') AS TEXT), '')",
		"COALESCE(CAST(json_extract(extra, '$.upstream_billing_site') AS TEXT), '')",
	}

	t.Run("postgres builder escapes wildcards and omits secret fields", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)

		rawSearch := `  https://Relay_100%\.example.com/v1  `
		wb := repo.accountListFilteredBuilder(context.Background(), "", "", "", rawSearch, 0, "")
		sqlStr := wb.whereSQL()

		require.Contains(t, sqlStr, "subsite_id IS NULL")
		require.Contains(t, sqlStr, `LOWER(name) LIKE LOWER($1) ESCAPE '\'`)
		require.Equal(t, []any{`%https://Relay\_100\%\\.example.com/v1%`}, wb.args)
		for _, expr := range expectedPGFields {
			require.Contains(t, sqlStr, `LOWER(`+expr+`) LIKE LOWER($1) ESCAPE '\'`)
		}
		lowerSQL := strings.ToLower(sqlStr)
		for _, forbidden := range forbiddenTokens {
			require.NotContains(t, lowerSQL, forbidden)
		}
	})

	t.Run("sqlite builder uses json_extract and omits secret fields", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)

		wb := repo.accountListFilteredBuilder(context.Background(), "", "", "", "relay.example.com", 0, "")
		sqlStr := wb.whereSQL()

		require.Equal(t, []any{"%relay.example.com%"}, wb.args)
		for _, expr := range expectedSQLiteFields {
			require.Contains(t, sqlStr, `LOWER(`+expr+`) LIKE LOWER($1) ESCAPE '\'`)
		}
		lowerSQL := strings.ToLower(sqlStr)
		for _, forbidden := range forbiddenTokens {
			require.NotContains(t, lowerSQL, forbidden)
		}
	})

	t.Run("positive numeric search matches id name and upstream URLs", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)

		wb := repo.accountListFilteredBuilder(context.Background(), "", "", "", "#8443", 0, "")
		sqlStr := wb.whereSQL()

		require.Equal(t, []any{int64(8443), "%#8443%"}, wb.args)
		require.Contains(t, sqlStr, "(id = $1 OR LOWER(name) LIKE LOWER($2) ESCAPE '\\' OR ")
		require.Contains(t, sqlStr, `LOWER(COALESCE(credentials ->> 'base_url', '')) LIKE LOWER($2) ESCAPE '\'`)
	})

	t.Run("blank search adds no LIKE clause", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)

		wb := repo.accountListFilteredBuilder(context.Background(), "", "", "", "   ", 0, "")
		require.NotContains(t, strings.ToUpper(wb.whereSQL()), "LIKE")
		require.Empty(t, wb.args)
	})

	t.Run("ListWithFilters ListAllWithFilters and subsite list propagate URL search and preserve scopes", func(t *testing.T) {
		var countQuery, listQuery string
		captureSeq := 0
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(_, actual string) error {
			captureSeq++
			if captureSeq%2 == 1 {
				countQuery = actual
			} else {
				listQuery = actual
			}
			return nil
		})))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)
		ctx := service.WithAccountOwnerScope(context.Background(), 7, 0)

		mock.ExpectQuery("count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery("list").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		_, _, err = repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "relay.example.com", 0, "")
		require.NoError(t, err)
		for _, q := range []string{countQuery, listQuery} {
			require.Contains(t, q, "subsite_id IS NULL")
			require.Contains(t, q, `"created_by" =`)
			require.Contains(t, q, `AND (LOWER(name) LIKE LOWER($1) ESCAPE '\' OR LOWER(COALESCE(credentials ->> 'base_url', '')) LIKE LOWER($1) ESCAPE '\'`)
			require.NotContains(t, strings.ToLower(q), "api_key")
		}

		mock.ExpectQuery("all").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		_, err = repo.ListAllWithFilters(ctx, "", "", "", "relay.example.com", 0, "")
		require.NoError(t, err)
		require.Contains(t, countQuery, "subsite_id IS NULL")
		require.Contains(t, countQuery, `"created_by" =`)
		require.Contains(t, countQuery, `COALESCE(credentials -> 'api_base_urls' ->> 'anthropic', '')`)
		require.Contains(t, countQuery, `COALESCE(extra ->> 'custom_base_url', '')`)

		mock.ExpectQuery("subsite count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery("subsite list").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		_, _, err = repo.ListBySubsiteIDWithFilters(context.Background(), 42, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{Search: "relay.example.com"})
		require.NoError(t, err)
		for _, q := range []string{countQuery, listQuery} {
			require.Contains(t, q, "subsite_id = $2")
			require.Contains(t, q, `COALESCE(credentials ->> 'base_url', '')`)
			require.NotContains(t, strings.ToLower(q), "api_key")
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAccountRepositoryListUpstreamHostsWithFilters(t *testing.T) {
	forbiddenTokens := []string{
		"credentials_cipher",
		"api_key",
		"access_token",
		"refresh_token",
		"session_key",
		"password",
	}

	t.Run("postgres enforces subsite_id IS NULL, owner scope, ignores upstream_host, and merges canonical hosts", func(t *testing.T) {
		var capturedSQL string
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(_, actual string) error {
			capturedSQL = actual
			return nil
		})))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)

		ctx := service.WithAccountOwnerScope(context.Background(), 9, 0)
		ctx = service.WithAccountListUpstreamHost(ctx, "relay-a.example.com")
		ctx = service.WithAccountListHasUpstreamBalance(ctx, true)

		mock.ExpectQuery("upstream hosts").WillReturnRows(
			sqlmock.NewRows([]string{"upstream_host", "account_count"}).
				AddRow("relay-b.example.com:8443", 3).
				AddRow("relay-a.example.com", 5).
				AddRow("", 4),
		)

		items, err := repo.ListUpstreamHostsWithFilters(ctx, "openai", "apikey", "active", "relay", 0, "")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		require.Contains(t, capturedSQL, "subsite_id IS NULL")
		require.Contains(t, capturedSQL, `"created_by" =`)
		require.Contains(t, capturedSQL, "GROUP BY 1")
		require.NotContains(t, capturedSQL, "relay-a.example.com")
		lowerSQL := strings.ToLower(capturedSQL)
		for _, forbidden := range forbiddenTokens {
			require.NotContains(t, lowerSQL, forbidden)
		}

		require.Equal(t, []service.AccountUpstreamHostSummary{
			{Key: "relay-a.example.com", Host: "relay-a.example.com", IsDefault: false, AccountCount: 5},
			{Key: "relay-b.example.com:8443", Host: "relay-b.example.com:8443", IsDefault: false, AccountCount: 3},
			{Key: service.AccountListUpstreamHostDefaultFilter, Host: "", IsDefault: true, AccountCount: 4},
		}, items)
	})

	t.Run("sqlite normalizes raw URLs, strips userinfo/paths, and excludes non-http URLs into default bucket", func(t *testing.T) {
		var capturedSQL string
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(_, actual string) error {
			capturedSQL = actual
			return nil
		})))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, db)))
		repo := newAccountRepositoryWithSQL(client, db, nil)

		mock.ExpectQuery("sqlite upstream hosts").WillReturnRows(
			sqlmock.NewRows([]string{"upstream_host", "account_count"}).
				AddRow("https://user:secret@RELAY-A.example.com:443/v1?k=1", 2).
				AddRow("https://relay-a.example.com/v1/responses", 3).
				AddRow("not-a-scheme-url", 1).
				AddRow("", 2),
		)

		items, err := repo.ListUpstreamHostsWithFilters(context.Background(), "", "", "", "", 0, "")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		require.Contains(t, capturedSQL, "subsite_id IS NULL")
		require.Contains(t, capturedSQL, "json_extract(credentials, '$.base_url')")
		require.Contains(t, capturedSQL, "GROUP BY 1")
		require.Equal(t, []service.AccountUpstreamHostSummary{
			{Key: "relay-a.example.com", Host: "relay-a.example.com", IsDefault: false, AccountCount: 5},
			{Key: service.AccountListUpstreamHostDefaultFilter, Host: "", IsDefault: true, AccountCount: 3},
		}, items)
	})
}
