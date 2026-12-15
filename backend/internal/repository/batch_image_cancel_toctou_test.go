//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestBatchImageRepository_CancelUnsubmittedBatchImageJob(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)

	t.Run("cancels atomically only when created or uploading and provider_job_name is null", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &batchImageRepository{db: db, sql: db}

		mock.ExpectBegin()
		mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE batch_image_jobs")+`.*`+
			regexp.QuoteMeta("SET status = 'cancelled'")+`.*`+
			regexp.QuoteMeta("WHERE batch_id = $1")+`.*`+
			regexp.QuoteMeta("AND status IN ('created', 'uploading')")+`.*`+
			regexp.QuoteMeta("AND provider_job_name IS NULL")).
			WithArgs("imgbatch_unsubmitted", now).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)`+regexp.QuoteMeta("INSERT INTO batch_image_events")).
			WithArgs("imgbatch_unsubmitted", "job_cancelled", sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		cancelled, err := repo.CancelUnsubmittedBatchImageJob(context.Background(), "imgbatch_unsubmitted", service.BatchImageTransitionOptions{
			EventType:    "job_cancelled",
			EventPayload: map[string]any{"batch_id": "imgbatch_unsubmitted"},
			Now:          &now,
		})
		require.NoError(t, err)
		require.True(t, cancelled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns false without appending event when concurrent submit already set provider_job_name", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &batchImageRepository{db: db, sql: db}

		mock.ExpectBegin()
		mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE batch_image_jobs")+`.*`+
			regexp.QuoteMeta("AND status IN ('created', 'uploading')")+`.*`+
			regexp.QuoteMeta("AND provider_job_name IS NULL")).
			WithArgs("imgbatch_raced", now).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		cancelled, err := repo.CancelUnsubmittedBatchImageJob(context.Background(), "imgbatch_raced", service.BatchImageTransitionOptions{
			EventType:    "job_cancelled",
			EventPayload: map[string]any{"batch_id": "imgbatch_raced"},
			Now:          &now,
		})
		require.NoError(t, err)
		require.False(t, cancelled)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
