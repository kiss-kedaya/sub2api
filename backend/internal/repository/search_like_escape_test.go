package repository

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Search text must reach PostgreSQL with LIKE wildcards escaped, so "a_b" does not match "axb".
func TestSearchFiltersEscapeLikeWildcards(t *testing.T) {
	const search = `A_b%\`
	const escaped = `%A\_b\%\\%`
	const escapedLower = `%a\_b\%\\%`

	_, args := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{Query: search})
	require.Contains(t, args, escaped)
	_, args = buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{UserQuery: search})
	require.Contains(t, args, escaped)

	_, args, _ = buildOpsSystemLogsWhere(&service.OpsSystemLogFilter{Query: search})
	require.Contains(t, args, escaped)
	_, args, _ = buildOpsSystemLogsCleanupWhere(&service.OpsSystemLogCleanupFilter{Query: search})
	require.Contains(t, args, escaped)

	_, args = buildContentModerationLogWhere(service.ContentModerationLogFilter{Search: search})
	require.Equal(t, []any{escaped, escaped, escaped, escaped, escaped}, args)

	_, args = buildAffiliateRecordWhere(service.AffiliateRecordFilter{Search: search}, "t", []string{"email"})
	require.Equal(t, []any{escapedLower}, args)
}

func TestFilterUsersByAttributesEscapesLikeWildcards(t *testing.T) {
	db, mock := newSQLMock(t)
	mock.ExpectQuery("value ILIKE").
		WithArgs(int64(7), `%a\_b\%\\%`, 1).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}))

	_, err := (&userRepository{sql: db}).filterUsersByAttributes(context.Background(), map[int64]string{7: `a_b%\`})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListBatchImageJobsForOwnerEscapesTaskNameLike(t *testing.T) {
	db, mock := newSQLMock(t)
	mock.ExpectQuery("task_name ILIKE").
		WithArgs(int64(11), int64(22), `%job\_1\%\\%`, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, err := (&batchImageRepository{sql: db}).ListBatchImageJobsForOwner(
		context.Background(),
		11,
		22,
		service.BatchImageJobFilter{TaskNameLike: `job_1%\`},
	)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAffiliateListUsersWithCustomSettingsEscapesLikeWildcards(t *testing.T) {
	for _, tc := range []struct {
		name     string
		search   string
		wantLike string
		wantID   int64
	}{
		{name: "text search with wildcards", search: `A_b%\`, wantLike: `%A\_b\%\\%`},
		{name: "numeric search keeps id and escaped like", search: "42", wantLike: "%42%", wantID: 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := newMockAffiliateRepo(t)
			mock.MatchExpectationsInOrder(false)

			if tc.wantID > 0 {
				mock.ExpectQuery(`SELECT COUNT\(\*\)`).
					WithArgs(tc.wantLike, tc.wantID).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
				mock.ExpectQuery(`SELECT ua\.user_id`).
					WithArgs(tc.wantLike, tc.wantID, 20, 0).
					WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
			} else {
				mock.ExpectQuery(`SELECT COUNT\(\*\)`).
					WithArgs(tc.wantLike).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
				mock.ExpectQuery(`SELECT ua\.user_id`).
					WithArgs(tc.wantLike, 20, 0).
					WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
			}

			_, _, err := repo.ListUsersWithCustomSettings(
				context.Background(),
				service.AffiliateAdminFilter{Page: 1, PageSize: 20, Search: tc.search},
			)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
