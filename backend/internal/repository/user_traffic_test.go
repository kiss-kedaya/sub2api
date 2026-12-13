package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestTrafficResolvesOwnerUserIDForAPIKeyOnlyFilterIncludingSoftDeleted(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	eventTime := start.Add(15 * time.Minute)

	mock.ExpectBegin()
	// Strict regex ensures deleted_at IS NULL is NOT added, so soft-deleted/revoked keys still resolve their owner.
	mock.ExpectQuery(`^SELECT user_id FROM api_keys WHERE id = \$1$`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))

	// Summary trend query must include both resolved user_id and api_key_id.
	mock.ExpectQuery(`(?s)FROM user_traffic_hourly .* AND user_id=\$6 AND api_key_id=\$7 .* FROM user_traffic_events .* AND user_id=\$6 AND api_key_id=\$7`).
		WithArgs("2026-12-13 10:00 +00:00", start, end, start, end, int64(7), int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"label", "upload_bytes", "download_bytes", "requests"}).
			AddRow("2026-12-13 10:00 +00:00", int64(120), int64(340), int64(2)))

	// RecordedSince query must include resolved user_id so it hits user_traffic_events_user_cursor_idx.
	mock.ExpectQuery(`^SELECT MIN\(started_at\) FROM user_traffic_events WHERE TRUE AND user_id=\$1 AND api_key_id=\$2$`).
		WithArgs(int64(7), int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(eventTime))

	// Details query must include resolved user_id and api_key_id.
	mock.ExpectQuery(`(?s)SELECT event_id,user_id,api_key_id,group_id,request_id,COALESCE\(client_request_id,''\),endpoint,method,\s*started_at,finished_at,upload_bytes,download_bytes,status_code,outcome,request_complete,measurement_version\s*FROM user_traffic_events WHERE started_at >= \$1 AND started_at < \$2 AND user_id=\$3 AND api_key_id=\$4 ORDER BY started_at DESC,event_id DESC LIMIT \$5`).
		WithArgs(start, end, int64(7), int64(42), 21).
		WillReturnRows(sqlmock.NewRows([]string{
			"event_id", "user_id", "api_key_id", "group_id", "request_id", "client_request_id",
			"endpoint", "method", "started_at", "finished_at", "upload_bytes", "download_bytes",
			"status_code", "outcome", "request_complete", "measurement_version",
		}).AddRow(
			"00000000-0000-0000-0000-000000000042", int64(7), int64(42), int64(3), "req-1", "",
			"/v1/messages", "POST", eventTime, eventTime.Add(time.Second), int64(120), int64(340),
			200, "completed", true, 1,
		))

	mock.ExpectCommit()

	report, err := repo.Traffic(context.Background(), service.TrafficFilter{
		APIKeyID:    42,
		Start:       start,
		End:         end,
		Period:      "day",
		Granularity: "hour",
		Page:        1,
		PageSize:    20,
		Location:    time.UTC,
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	require.EqualValues(t, 2, report.Requests)
	require.EqualValues(t, 120, report.UploadBytes)
	require.EqualValues(t, 340, report.DownloadBytes)
	require.EqualValues(t, 460, report.TotalBytes)
	require.NotNil(t, report.RecordedSince)
	require.True(t, report.RecordedSince.Equal(eventTime))
	require.Len(t, report.Trend, 1)
	require.Len(t, report.Items, 1)
	require.Equal(t, int64(7), report.Items[0].UserID)
	require.Equal(t, int64(42), report.Items[0].APIKeyID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTrafficReturnsEmptyReportWhenAPIKeyNotFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT user_id FROM api_keys WHERE id = \$1$`).
		WithArgs(int64(999)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectCommit()

	report, err := repo.Traffic(context.Background(), service.TrafficFilter{
		APIKeyID:    999,
		Start:       start,
		End:         end,
		Period:      "day",
		Granularity: "hour",
		Page:        2,
		PageSize:    20,
		Location:    time.UTC,
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	require.NotNil(t, report.Items)
	require.Empty(t, report.Items)
	require.NotNil(t, report.Trend)
	require.Empty(t, report.Trend)
	require.Zero(t, report.Requests)
	require.Zero(t, report.UploadBytes)
	require.Zero(t, report.DownloadBytes)
	require.Zero(t, report.TotalBytes)
	require.Nil(t, report.RecordedSince)
	require.Equal(t, 2, report.Page)
	require.Equal(t, 20, report.PageSize)
	require.Equal(t, "day", report.Period)
	require.Equal(t, "UTC", report.Timezone)
	require.Equal(t, 1, report.MeasurementVersion)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTrafficSkipsOwnerLookupWhenUserIDAlreadyProvided(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)FROM user_traffic_events WHERE started_at >= \$1 AND started_at < \$2 AND user_id=\$3 AND api_key_id=\$4`).
		WithArgs(start, end, int64(7), int64(42), 21).
		WillReturnRows(sqlmock.NewRows([]string{
			"event_id", "user_id", "api_key_id", "group_id", "request_id", "client_request_id",
			"endpoint", "method", "started_at", "finished_at", "upload_bytes", "download_bytes",
			"status_code", "outcome", "request_complete", "measurement_version",
		}))
	mock.ExpectCommit()

	report, err := repo.Traffic(context.Background(), service.TrafficFilter{
		UserID:      7,
		APIKeyID:    42,
		Start:       start,
		End:         end,
		Period:      "day",
		Granularity: "hour",
		Page:        1,
		PageSize:    20,
		Location:    time.UTC,
		View:        "details",
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	require.Empty(t, report.Items)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTrafficPropagatesOwnerLookupError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	dbErr := errors.New("api_keys lookup failed")

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT user_id FROM api_keys WHERE id = \$1$`).
		WithArgs(int64(42)).
		WillReturnError(dbErr)
	mock.ExpectRollback()

	report, err := repo.Traffic(context.Background(), service.TrafficFilter{
		APIKeyID:    42,
		Start:       start,
		End:         end,
		Period:      "day",
		Granularity: "hour",
		Page:        1,
		PageSize:    20,
		Location:    time.UTC,
	})
	require.ErrorIs(t, err, dbErr)
	require.Nil(t, report)
	require.NoError(t, mock.ExpectationsWereMet())
}
