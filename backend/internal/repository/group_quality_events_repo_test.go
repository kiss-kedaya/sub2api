package repository_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestGroupQualityRepository_ChanshuiPublicSummaryIsAllowlisted(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)
	mock.ExpectQuery("(?s)SELECT r.id.*'audit_pass'.*a\\.schedulable IS TRUE").WithArgs(int64(43), 30).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "account_id", "model_id", "status", "error_message", "created_at", "response_text"}).
			AddRow(11, 43, 7, "gpt-6-astra", "audit_pass", "private reason", time.Now(), `{"provider":"chanshui","audit_id":"private-audit","base_url":"https://private.example","verdict":{"total":{"score":100,"max":100},"fingerprint":{"top_model":"gpt-6-astra","api_key":"private-key"},"tools":{"status":"pass","reason":"private prompt"}},"probes":[{"private":"payload"}]}`))
	events, err := repo.ListGroupEvents(context.Background(), 43, 30)
	require.NoError(t, err)
	require.Len(t, events, 1)
	raw, err := json.Marshal(events[0])
	require.NoError(t, err)
	require.Contains(t, string(raw), `"quality_provider":"chanshui"`)
	require.Contains(t, string(raw), `"candidate_model":"gpt-6-astra"`)
	require.Contains(t, string(raw), `"status":"success"`)
	require.NotContains(t, string(raw), "private")
	require.NotContains(t, string(raw), "probes")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_ListGroupEvents(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)
	now := time.Now().UTC()
	columns := []string{"id", "group_id", "account_id", "model_id", "status", "error_message", "created_at", "response_text"}
	mock.ExpectQuery("SELECT r.id, ag.group_id, p.account_id").
		WithArgs(int64(43), 30).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(11, 43, 7, "claude-sonnet-5", "degraded", "feet do not plausibly contact crank pedals", now, "").
			AddRow(10, 43, 7, "claude-sonnet-5", "success", "", now.Add(-time.Minute), ""))

	events, err := repo.ListGroupEvents(context.Background(), 43, 30)
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, int64(11), events[0].ID)
	require.Equal(t, "degraded", events[0].Status)
	require.Equal(t, "claude-sonnet-5", events[0].ModelID)
	require.Contains(t, events[0].ErrorMessage, "crank pedals")
	raw, err := json.Marshal(events[0])
	require.NoError(t, err)
	require.NotContains(t, string(raw), "account_id")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_ListGroupEventsClampsLimit(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)
	mock.ExpectQuery("SELECT r.id, ag.group_id, p.account_id").
		WithArgs(int64(9), 100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "account_id", "model_id", "status", "error_message", "created_at", "response_text"}))

	events, err := repo.ListGroupEvents(context.Background(), 9, 5000)
	require.NoError(t, err)
	require.Empty(t, events)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_GetGroupEventArtworkScoped(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)

	mock.ExpectQuery("SELECT r.response_text").
		WithArgs(int64(43), int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"response_text"}).AddRow("<html></html>"))
	text, err := repo.GetGroupEventArtwork(context.Background(), 43, 11)
	require.NoError(t, err)
	require.Equal(t, "<html></html>", text)

	mock.ExpectQuery("SELECT r.response_text").
		WithArgs(int64(43), int64(999)).
		WillReturnRows(sqlmock.NewRows([]string{"response_text"}))
	_, err = repo.GetGroupEventArtwork(context.Background(), 43, 999)
	require.ErrorIs(t, err, service.ErrGroupQualityEventNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_HidesStoppedAccounts(t *testing.T) {
	// Accounts that stopped being scheduled must not surface in the channel
	// status pages: their stale verdicts are excluded by the queries.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)
	now := time.Now().UTC()

	// Each query must join accounts and require active + schedulable.
	for _, pattern := range []string{
		"SELECT r.id, ag.group_id, p.account_id",
		"SELECT r.response_text",
		"SELECT DISTINCT ON \\(p.account_id\\)",
		"WITH latest AS",
	} {
		mock.ExpectQuery(pattern).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	}

	_, _ = repo.ListGroupEvents(context.Background(), 43, 30)
	_, _ = repo.GetGroupEventArtwork(context.Background(), 43, 1)
	_, _ = repo.ListRecentResults(context.Background(), 43, now.Add(-time.Hour), 50)
	_, _ = repo.ListGroupBuckets(context.Background(), []int64{43}, now.Add(-time.Hour), 300)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_ListGroupBucketsUsesPQArray(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)
	now := time.Now().UTC()
	mock.ExpectQuery("WITH latest AS").
		WithArgs(pq.Array([]int64{43, 44}), sqlmock.AnyArg(), int64(300)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "bucket_start", "checked", "degraded"}).
			AddRow(43, now, 2, 1))

	rows, err := repo.ListGroupBuckets(context.Background(), []int64{43, 44}, now, 300)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(43), rows[0].GroupID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_ListRecentResultsAndBucketsOrdering(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := repository.NewGroupQualityCheckRepository(db)
	now := time.Now().UTC()

	// ListRecentResults must pick the newest verdict per account via CTE latest
	// and sort the outer result set by created_at DESC, id DESC before LIMIT.
	mock.ExpectQuery(`(?s)WITH latest AS \(.*SELECT DISTINCT ON \(p\.account_id\).*ORDER BY p\.account_id, r\.created_at DESC, r\.id DESC.*\).*SELECT id, account_id, status, error_message, latency_ms, created_at\s+FROM latest\s+ORDER BY created_at DESC, id DESC\s+LIMIT \$3`).
		WithArgs(int64(43), now, 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "account_id", "status", "error_message", "latency_ms", "created_at"}).
			AddRow(int64(20), int64(9), "success", "", 120, now))

	results, err := repo.ListRecentResults(context.Background(), 43, now, 50)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, int64(20), results[0].ID)

	// ListGroupBuckets must filter verdict-bearing statuses INSIDE the latest CTE
	// with r.id DESC tie-breaking so failed/inconclusive probes cannot mask verdicts.
	mock.ExpectQuery(`(?s)WITH latest AS \(.*SELECT DISTINCT ON \(ag\.group_id, p\.account_id\).*AND r\.status IN \('success', 'degraded', 'audit_pass', 'audit_fail'\).*ORDER BY ag\.group_id, p\.account_id, r\.created_at DESC, r\.id DESC.*\).*FROM latest\s+GROUP BY group_id, bucket_start`).
		WithArgs(pq.Array([]int64{43}), now, int64(300)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "bucket_start", "checked", "degraded"}).
			AddRow(int64(43), now, 3, 1))

	buckets, err := repo.ListGroupBuckets(context.Background(), []int64{43}, now, 300)
	require.NoError(t, err)
	require.Len(t, buckets, 1)
	require.Equal(t, 3, buckets[0].Checked)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupQualityRepository_ActiveSchedulableOnlyExcludesChanshuiPausedAccounts(t *testing.T) {
	// Every user-facing quality monitor query must restrict results to currently active
	// and schedulable accounts only, excluding quality-paused accounts so stale
	// audit_fail history never pollutes channel quality status or event timelines.
	var seenQueries []string
	matcher := sqlmock.QueryMatcherFunc(func(expectedSQL, actualSQL string) error {
		seenQueries = append(seenQueries, actualSQL)
		if !strings.Contains(actualSQL, expectedSQL) {
			return fmt.Errorf("expected query containing %q, got %s", expectedSQL, actualSQL)
		}
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := repository.NewGroupQualityCheckRepository(db)
	now := time.Now().UTC()

	mock.ExpectQuery("SELECT DISTINCT ON (p.account_id)").
		WithArgs(int64(43), now, 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "account_id", "status", "error_message", "latency_ms", "created_at"}))
	mock.ExpectQuery("ROW_NUMBER() OVER (PARTITION BY group_id").
		WithArgs(pq.Array([]int64{43, 44}), now, 200).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "id", "account_id", "status", "error_message", "latency_ms", "created_at"}))
	mock.ExpectQuery("GROUP BY group_id, bucket_start").
		WithArgs(pq.Array([]int64{43}), now, int64(300)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "bucket_start", "checked", "degraded"}))
	mock.ExpectQuery("SELECT r.id, ag.group_id, p.account_id").
		WithArgs(int64(43), 30).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "account_id", "model_id", "status", "error_message", "created_at", "response_text"}))
	mock.ExpectQuery("SELECT r.response_text").
		WithArgs(int64(43), int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{"response_text"}).AddRow("<html></html>"))

	_, err = repo.ListRecentResults(context.Background(), 43, now, 50)
	require.NoError(t, err)
	batchRepo, ok := repo.(interface {
		ListRecentResultsByGroupIDs(context.Context, []int64, time.Time, int) (map[int64][]*service.GroupQualityCheckResult, error)
	})
	require.True(t, ok, "groupQualityCheckRepository must implement batch ListRecentResultsByGroupIDs")
	_, err = batchRepo.ListRecentResultsByGroupIDs(context.Background(), []int64{43, 44}, now, 200)
	require.NoError(t, err)
	_, err = repo.ListGroupBuckets(context.Background(), []int64{43}, now, 300)
	require.NoError(t, err)
	_, err = repo.ListGroupEvents(context.Background(), 43, 30)
	require.NoError(t, err)
	_, err = repo.GetGroupEventArtwork(context.Background(), 43, 11)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	require.Len(t, seenQueries, 5, "all 5 user-facing quality monitor queries must be audited")
	for i, q := range seenQueries {
		require.Contains(t, q, "a.deleted_at IS NULL", "query #%d must exclude soft-deleted accounts", i)
		require.Contains(t, q, "a.status = 'active'", "query #%d must require active accounts", i)
		require.Contains(t, q, "a.schedulable IS TRUE", "query #%d must require schedulable accounts only", i)
		require.Contains(t, q, "(a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until <= NOW())", "query #%d must exclude temp-unschedulable accounts", i)
		require.NotContains(t, q, "chanshui_quality_pauses", "query #%d must NOT include quality-paused unschedulable accounts", i)
	}
}
