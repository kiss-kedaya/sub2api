package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestParsePositiveSearchID(t *testing.T) {
	cases := []struct {
		raw    string
		wantID int64
		wantOK bool
	}{
		{raw: "1", wantID: 1, wantOK: true},
		{raw: "#1", wantID: 1, wantOK: true},
		{raw: "12345", wantID: 12345, wantOK: true},
		{raw: "#12345", wantID: 12345, wantOK: true},
		{raw: "  #42  ", wantID: 42, wantOK: true},
		{raw: "  99  ", wantID: 99, wantOK: true},
		{raw: "007", wantID: 7, wantOK: true},
		{raw: "#007", wantID: 7, wantOK: true},
		{raw: "# 12", wantID: 12, wantOK: true},
		{raw: "#\u00A042001", wantID: 42001, wantOK: true},
		{raw: "＃42001", wantID: 42001, wantOK: true},
		{raw: "＃ ４２００１", wantID: 42001, wantOK: true},
		{raw: "４２００１", wantID: 42001, wantOK: true},
		{raw: "\u200B#42001\uFEFF", wantID: 42001, wantOK: true},
		{raw: "\u200E42001\u200F", wantID: 42001, wantOK: true},
		{raw: "id:42001", wantID: 42001, wantOK: true},
		{raw: "ID:42001", wantID: 42001, wantOK: true},
		{raw: "id：42001", wantID: 42001, wantOK: true},
		{raw: "ID： ４２００１", wantID: 42001, wantOK: true},
		{raw: "id 42001", wantID: 42001, wantOK: true},
		{raw: "ID   42001", wantID: 42001, wantOK: true},
		{raw: "id : 42001", wantID: 42001, wantOK: true},
		{raw: "", wantID: 0, wantOK: false},
		{raw: "   ", wantID: 0, wantOK: false},
		{raw: "#", wantID: 0, wantOK: false},
		{raw: "＃", wantID: 0, wantOK: false},
		{raw: "id", wantID: 0, wantOK: false},
		{raw: "id:", wantID: 0, wantOK: false},
		{raw: "id：", wantID: 0, wantOK: false},
		{raw: "id123", wantID: 0, wantOK: false},
		{raw: "idea", wantID: 0, wantOK: false},
		{raw: "id:0", wantID: 0, wantOK: false},
		{raw: "id:-1", wantID: 0, wantOK: false},
		{raw: "id:+12", wantID: 0, wantOK: false},
		{raw: "id:12a", wantID: 0, wantOK: false},
		{raw: "0", wantID: 0, wantOK: false},
		{raw: "#0", wantID: 0, wantOK: false},
		{raw: "000", wantID: 0, wantOK: false},
		{raw: "-1", wantID: 0, wantOK: false},
		{raw: "#-1", wantID: 0, wantOK: false},
		{raw: "+12", wantID: 0, wantOK: false},
		{raw: "#+12", wantID: 0, wantOK: false},
		{raw: "##12", wantID: 0, wantOK: false},
		{raw: "＃＃12", wantID: 0, wantOK: false},
		{raw: "12 34", wantID: 0, wantOK: false},
		{raw: "12a", wantID: 0, wantOK: false},
		{raw: "#12a", wantID: 0, wantOK: false},
		{raw: "12.3", wantID: 0, wantOK: false},
		{raw: "999999999999999999999999", wantID: 0, wantOK: false},
		{raw: "user@example.com", wantID: 0, wantOK: false},
	}
	for _, tc := range cases {
		gotID, gotOK := parsePositiveSearchID(tc.raw)
		require.Equal(t, tc.wantOK, gotOK, "raw=%q", tc.raw)
		require.Equal(t, tc.wantID, gotID, "raw=%q", tc.raw)
	}
}

func newSQLiteEntClientForSearchIDTest(t *testing.T) (*dbent.Client, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1&_pragma=foreign_keys(1)", t.Name()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(4)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS account_groups (
			account_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			priority INTEGER NOT NULL DEFAULT 50,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (account_id, group_id)
		);
		CREATE TABLE IF NOT EXISTS proxies (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			protocol TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			username TEXT NULL,
			password TEXT NULL,
			password_cipher TEXT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			expires_at DATETIME NULL,
			fallback_mode TEXT NOT NULL DEFAULT 'none',
			backup_proxy_id INTEGER NULL,
			expiry_warn_days INTEGER NOT NULL DEFAULT 7,
			subsite_id INTEGER NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
		CREATE TABLE IF NOT EXISTS user_allowed_groups (
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (user_id, group_id)
		);
		CREATE TABLE IF NOT EXISTS user_subscriptions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			starts_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			daily_window_start DATETIME NULL,
			weekly_window_start DATETIME NULL,
			monthly_window_start DATETIME NULL,
			daily_usage_usd REAL NOT NULL DEFAULT 0,
			weekly_usage_usd REAL NOT NULL DEFAULT 0,
			monthly_usage_usd REAL NOT NULL DEFAULT 0,
			assigned_by INTEGER NULL,
			assigned_at DATETIME NOT NULL,
			notes TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
	`)
	require.NoError(t, err)
	return client, db
}

func TestUserRepositoryListWithFilters_IDSearchExactFirstAndLastUsedAtOrder(t *testing.T) {
	client, db := newSQLiteEntClientForSearchIDTest(t)
	repo := newUserRepositoryWithSQL(client, db)
	ctx := context.Background()

	// Create target user (ID 1) whose email does NOT contain "1", plus multiple
	// users whose emails contain "1" and sort alphabetically before "zzz@example.com".
	target, err := service.CreateUserSQL(ctx, client, &service.User{Email: "zzz-target@example.com", Username: "target", PasswordHash: "test-hash"})
	require.NoError(t, err)

	targetIDStr := fmt.Sprintf("%d", target.ID)
	for i := 0; i < 5; i++ {
		_, createErr := service.CreateUserSQL(ctx, client, &service.User{Email: fmt.Sprintf("aaa-%d-contains-%s@example.com", i, targetIDStr), Username: fmt.Sprintf("other-%d", i), PasswordHash: "test-hash"})
		require.NoError(t, createErr)
	}

	noExtra := false
	// Search with bare ID and small page limit: exact ID MUST be first.
	users, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  2,
		SortBy:    "email",
		SortOrder: "asc",
	}, service.UserListFilters{
		Search:               " " + targetIDStr + " ",
		IncludeSubscriptions: &noExtra,
		IncludeAllowedGroups: &noExtra,
	})
	require.NoError(t, err)
	require.EqualValues(t, 6, page.Total)
	require.Len(t, users, 2)
	require.Equal(t, target.ID, users[0].ID, "exact ID match must be prioritized ahead of email matches")

	// Search with #ID prefix: finds target even though no email contains "#<id>".
	usersHash, pageHash, err := repo.ListWithFilters(ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  10,
		SortBy:    "email",
		SortOrder: "asc",
	}, service.UserListFilters{
		Search:               "#" + targetIDStr,
		IncludeSubscriptions: &noExtra,
		IncludeAllowedGroups: &noExtra,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, pageHash.Total)
	require.Len(t, usersHash, 1)
	require.Equal(t, target.ID, usersHash[0].ID)

	// Verify userLastUsedAtOrderSQL uses equal range bounds and composite ordering
	// on idx_usage_logs_user_created(user_id, created_at) rather than equality or MAX(created_at).
	orderSQL := userLastUsedAtOrderSQL(pagination.SortOrderDesc)
	require.Contains(t, orderSQL, "WHERE ul.user_id BETWEEN users.id AND users.id ORDER BY ul.user_id DESC, ul.created_at DESC LIMIT 1")
	require.Contains(t, orderSQL, "DESC NULLS LAST, users.id DESC")
	require.NotContains(t, orderSQL, "MAX(created_at)")
	ascOrderSQL := userLastUsedAtOrderSQL(pagination.SortOrderAsc)
	require.Contains(t, ascOrderSQL, "WHERE ul.user_id BETWEEN users.id AND users.id ORDER BY ul.user_id DESC, ul.created_at DESC LIMIT 1")
	require.Contains(t, ascOrderSQL, "ASC NULLS FIRST, users.id ASC")
}

func TestAccountRepositoryListWithFilters_IDSearchExactFirstAndSubsiteScope(t *testing.T) {
	client, db := newSQLiteEntClientForSearchIDTest(t)
	repo := &accountRepository{client: client, sql: db}
	ctx := context.Background()

	target := &service.Account{
		Name:        "zzz-primary",
		Platform:    "openai",
		Type:        "apikey",
		Status:      service.StatusActive,
		Schedulable: true,
		Credentials: map[string]any{},
	}
	require.NoError(t, repo.Create(ctx, target))

	targetIDStr := fmt.Sprintf("%d", target.ID)
	for i := 0; i < 4; i++ {
		require.NoError(t, repo.Create(ctx, &service.Account{
			Name:        fmt.Sprintf("aaa-acc-%d-ref-%s", i, targetIDStr),
			Platform:    "openai",
			Type:        "apikey",
			Status:      service.StatusActive,
			Schedulable: true,
			Credentials: map[string]any{},
		}))
	}

	// Self-operated accounts in two different subsites to verify tenant isolation.
	sub10 := int64(10)
	sub20 := int64(20)
	sub10Acc := &service.Account{
		Name:        "sub10-zzz",
		Platform:    "anthropic",
		Type:        "apikey",
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub10,
		Credentials: map[string]any{},
	}
	require.NoError(t, repo.Create(ctx, sub10Acc))
	require.NoError(t, repo.Create(ctx, &service.Account{
		Name:        fmt.Sprintf("sub10-aaa-%d", sub10Acc.ID),
		Platform:    "anthropic",
		Type:        "apikey",
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub10,
		Credentials: map[string]any{},
	}))
	sub20Acc := &service.Account{
		Name:        "sub20-secret",
		Platform:    "anthropic",
		Type:        "apikey",
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub20,
		Credentials: map[string]any{},
	}
	require.NoError(t, repo.Create(ctx, sub20Acc))

	// Main list search with bare ID and small page size: exact ID first.
	accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  2,
		SortBy:    "name",
		SortOrder: "asc",
	}, "", "", "", targetIDStr, 0, "")
	require.NoError(t, err)
	require.EqualValues(t, 5, page.Total)
	require.Len(t, accounts, 2)
	require.Equal(t, target.ID, accounts[0].ID)

	// Main list search with #ID prefix.
	accountsHash, pageHash, err := repo.ListWithFilters(ctx, pagination.PaginationParams{
		Page:     1,
		PageSize: 10,
	}, "", "", "", "#"+targetIDStr, 0, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, pageHash.Total)
	require.Len(t, accountsHash, 1)
	require.Equal(t, target.ID, accountsHash[0].ID)

	// Subsite-scoped search: exact ID first for subsite 10, cannot match subsite 20's ID.
	sub10List, _, err := repo.ListBySubsiteID(ctx, 10, pagination.PaginationParams{
		Page:     1,
		PageSize: 1,
		SortBy:   "name",
	}, "", "", "", fmt.Sprintf("%d", sub10Acc.ID))
	require.NoError(t, err)
	require.Len(t, sub10List, 1)
	require.Equal(t, sub10Acc.ID, sub10List[0].ID)

	crossSub, _, err := repo.ListBySubsiteID(ctx, 10, pagination.PaginationParams{
		Page:     1,
		PageSize: 10,
	}, "", "", "", fmt.Sprintf("#%d", sub20Acc.ID))
	require.NoError(t, err)
	require.Empty(t, crossSub, "subsite ID search must never cross subsite boundaries")

	// ListAllSelfOperated finds sub20Acc by #ID.
	allSelf, _, err := repo.ListAllSelfOperated(ctx, nil, pagination.PaginationParams{
		Page:     1,
		PageSize: 10,
	}, "", "", "", fmt.Sprintf("#%d", sub20Acc.ID))
	require.NoError(t, err)
	require.Len(t, allSelf, 1)
	require.Equal(t, sub20Acc.ID, allSelf[0].ID)
}

func TestRedeemCodeRepositoryListWithFilters_UserIDSearchAndBoundedCount(t *testing.T) {
	repo, client := newRedeemCodePaymentBalanceRepo(t)
	ctx := context.Background()

	u, err := service.CreateUserSQL(ctx, client, &service.User{Email: "redeemer@example.com", PasswordHash: "test-hash"})
	require.NoError(t, err)
	other, err := service.CreateUserSQL(ctx, client, &service.User{Email: "someone-else@example.com", PasswordHash: "test-hash"})
	require.NoError(t, err)

	now := time.Now().UTC()
	require.NoError(t, repo.Create(ctx, &service.RedeemCode{
		Code:   "AAAA1111BBBB2222CCCC3333DDDD4444",
		Type:   service.RedeemTypeBalance,
		Value:  10,
		Status: service.StatusUsed,
		UsedBy: &u.ID,
		UsedAt: &now,
	}))
	require.NoError(t, repo.Create(ctx, &service.RedeemCode{
		Code:   "EEEE5555FFFF66660000777711118888",
		Type:   service.RedeemTypeBalance,
		Value:  20,
		Status: service.StatusUsed,
		UsedBy: &other.ID,
		UsedAt: &now,
	}))

	params := pagination.PaginationParams{Page: 1, PageSize: 20}
	for _, query := range []string{fmt.Sprintf("%d", u.ID), fmt.Sprintf("#%d", u.ID), "redeemer@example.com"} {
		items, page, listErr := repo.ListWithFilters(ctx, params, "", "", query)
		require.NoError(t, listErr, "query=%q", query)
		require.EqualValues(t, 1, page.Total, "query=%q", query)
		require.Len(t, items, 1, "query=%q", query)
		require.Equal(t, "AAAA1111", items[0].CodePrefix, "query=%q", query)
	}

	// Verify bounded count SQL shape on Postgres dialect (no unbounded count, no EXISTS subquery).
	countSQL, countArgs := redeemCodeBoundedCountSQL("used_by IN ($1)", []any{u.ID}, boundedListCountLimit(0, 20))
	require.Contains(t, countSQL, "SELECT COUNT(*) FROM (SELECT 1 FROM redeem_codes WHERE used_by IN ($1) LIMIT $2) AS _c")
	require.NotContains(t, strings.ToUpper(countSQL), "EXISTS")
	require.Equal(t, []any{u.ID, 10001}, countArgs)
}

func TestAffiliateRepositoryListUsersWithCustomSettings_IDSearchSQL(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	mock.MatchExpectationsInOrder(false)
	ctx := context.Background()

	mock.ExpectQuery(`SELECT COUNT\(\*\).*u\.id = \$2 OR u\.email ILIKE \$1 OR u\.username ILIKE \$1`).
		WithArgs("%#42%", int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(`(?s)SELECT ua\.user_id.*u\.id = \$2 OR u\.email ILIKE \$1 OR u\.username ILIKE \$1.*ORDER BY \(u\.id = \$2\) DESC, ua\.updated_at DESC, ua\.user_id DESC\s+LIMIT \$3 OFFSET \$4`).
		WithArgs("%#42%", int64(42), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "email", "username", "aff_code", "aff_code_custom", "aff_rebate_rate_percent", "aff_count",
		}).AddRow(int64(42), "vip@example.com", "vip", "VIP42", true, 15.0, 3))

	entries, total, err := repo.ListUsersWithCustomSettings(ctx, service.AffiliateAdminFilter{
		Page:     1,
		PageSize: 20,
		Search:   "#42",
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, entries, 1)
	require.Equal(t, int64(42), entries[0].UserID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepositoryIDSearchSQL(t *testing.T) {
	ctx := context.Background()

	t.Run("ListSubsites matches subsite id or owner_user_id", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := &subsiteRepository{db: db}

		mock.ExpectQuery("x").
			WithArgs("%#15%", int64(15)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").
			WithArgs("%#15%", int64(15), 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		_, page, err := repo.ListSubsites(ctx, service.SubsiteListFilter{
			Search:           "#15",
			PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
		})
		require.NoError(t, err)
		require.Zero(t, page.Total)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured.queries, 2)
		require.Contains(t, captured.queries[0], "s.id = $2 OR s.owner_user_id = $2")
		require.Contains(t, captured.queries[1], "ORDER BY (s.id = $2) DESC, (s.owner_user_id = $2) DESC, s.id DESC")
	})

	t.Run("ListSubsiteUsers matches u.id with subsite_id scope", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := &subsiteRepository{db: db}

		mock.ExpectQuery("x").
			WithArgs(int64(9), "%#77%", int64(77)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").
			WithArgs(int64(9), "%#77%", int64(77), 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		_, page, err := repo.ListSubsiteUsers(ctx, 9, service.SubsiteUserFilter{
			Search:           "#77",
			PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
		})
		require.NoError(t, err)
		require.Zero(t, page.Total)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured.queries, 2)
		require.Contains(t, captured.queries[0], "u.subsite_id = $1 AND u.deleted_at IS NULL AND (u.id = $3")
		require.Contains(t, captured.queries[1], "ORDER BY (u.id = $3) DESC, u.id DESC")
	})

	t.Run("SearchSubsiteUsageUsers supports #ID and exact-ID-first order", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := &subsiteRepository{db: db}

		mock.ExpectQuery("x").
			WithArgs(int64(9), "%#88%", int64(88), 30).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "username", "deleted_at"}).
				AddRow(int64(88), "u88@example.com", "u88", nil))

		items, err := repo.SearchSubsiteUsageUsers(ctx, 9, "#88", 30)
		require.NoError(t, err)
		require.Len(t, items, 1)
		require.Equal(t, int64(88), items[0].ID)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Contains(t, captured.last(), "subsite_id = $1 AND (id = $3")
		require.Contains(t, captured.last(), "ORDER BY (id = $3) DESC, id DESC")
	})
}

func TestUpstreamMonitorAndChannelOperations_IDSearchSQL(t *testing.T) {
	ctx := context.Background()

	t.Run("UpstreamMonitor ListAccounts and ListAccountsForExport", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := NewUpstreamMonitorRepository(db)

		mock.ExpectQuery("x").
			WithArgs("", "", "", "#55", "", int64(55), int64(0)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery("x").
			WithArgs("", "", "", "#55", "", int64(55), int64(0), 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery("x").
			WithArgs("", "", "", "#55", "", int64(55), int64(0), 100).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		_, total, err := repo.ListAccounts(ctx, service.UpstreamMonitorFilter{Search: " #55 ", Page: 1, PageSize: 20})
		require.NoError(t, err)
		require.EqualValues(t, 1, total)

		_, err = repo.ListAccountsForExport(ctx, service.UpstreamMonitorFilter{Search: "#55"}, 100)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured.queries, 3)
		require.Contains(t, captured.queries[0], "($6::bigint > 0 AND a.id = $6::bigint)")
		require.Contains(t, captured.queries[1], "ORDER BY (v.id = $6::bigint) DESC,")
		require.Contains(t, captured.queries[2], "ORDER BY (v.id = $6::bigint) DESC,")
	})

	t.Run("ChannelOperationsCatalog uses indexed integer a.id predicate", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := &channelRepository{db: db}

		mock.ExpectBegin()
		mock.ExpectQuery("x").WithArgs(int64(3)).
			WillReturnRows(sqlmock.NewRows([]string{"operations_revision"}).AddRow(int64(1)))
		mock.ExpectQuery("x").WithArgs(int64(3), "").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").WithArgs(int64(3), "", 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "members"}))
		mock.ExpectQuery("x").WithArgs(int64(3), "#66", "all", int64(0), int64(66)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").WithArgs(int64(3), "#66", "all", int64(0), int64(66), 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectCommit()

		_, err := repo.ChannelOperationsCatalog(ctx, 3, service.ChannelOperationsQuery{
			Search:       " #66 ",
			Membership:   "all",
			Page:         1,
			PageSize:     20,
			UpstreamPage: 1,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured.queries, 5)
		require.NotContains(t, captured.queries[3], "a.id::text")
		require.Contains(t, captured.queries[3], "($5::bigint>0 AND a.id=$5::bigint)")
		require.Contains(t, captured.queries[4], "ORDER BY (a.id=$5::bigint) DESC, a.id LIMIT $6 OFFSET $7")
	})
}
