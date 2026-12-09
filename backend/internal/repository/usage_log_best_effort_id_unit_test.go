//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageLogRepositoryFlushBestEffortBatch_BackfillsIDsAndHandlesConflict(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var captured []string
	db, mock := newSQLCapturingMock(t, &captured)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.clock = func() time.Time { return now }

	log1 := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "req-insert-1", Model: "gpt-5.4", CreatedAt: now}
	log1Dup := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "req-insert-1", Model: "gpt-5.4", CreatedAt: now}
	logConflict := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "req-conflict", Model: "gpt-5.4", CreatedAt: now}
	logNoReqID := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "", Model: "gpt-5.4", CreatedAt: now}

	mock.ExpectQuery("INSERT INTO usage_logs").
		WillReturnRows(sqlmock.NewRows([]string{"id", "request_id", "api_key_id"}).
			AddRow(int64(501), "req-insert-1", int64(2)).
			AddRow(int64(503), nil, int64(2)))

	ch1 := make(chan error, 1)
	ch1Dup := make(chan error, 1)
	chConflict := make(chan error, 1)
	chNoReqID := make(chan error, 1)

	repo.flushBestEffortBatch(db, []usageLogBestEffortRequest{
		{log: log1, prepared: prepareUsageLogInsert(log1), apiKeyID: 2, resultCh: ch1},
		{log: log1Dup, prepared: prepareUsageLogInsert(log1Dup), apiKeyID: 2, resultCh: ch1Dup},
		{log: logConflict, prepared: prepareUsageLogInsert(logConflict), apiKeyID: 2, resultCh: chConflict},
		{log: logNoReqID, prepared: prepareUsageLogInsert(logNoReqID), apiKeyID: 2, resultCh: chNoReqID},
	})

	require.NoError(t, <-ch1)
	require.NoError(t, <-ch1Dup)
	require.NoError(t, <-chConflict)
	require.NoError(t, <-chNoReqID)
	require.NoError(t, mock.ExpectationsWereMet())

	require.Len(t, captured, 1)
	require.True(t, strings.Contains(captured[0], "RETURNING id, request_id, api_key_id"))
	require.Equal(t, int64(501), log1.ID)
	require.Equal(t, int64(501), log1Dup.ID)
	require.Zero(t, logConflict.ID, "ON CONFLICT DO NOTHING row must safely leave ID=0")
	require.Equal(t, int64(503), logNoReqID.ID)
}

func TestUsageLogRepositoryFlushBestEffortBatch_SingleFallbackBackfillsIDAndHandlesConflict(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.clock = func() time.Time { return now }

	logInserted := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "req-fb-ok", Model: "gpt-5.4", CreatedAt: now}
	logConflict := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "req-fb-dup", Model: "gpt-5.4", CreatedAt: now}

	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).WillReturnError(errors.New("synthetic batch failure"))
	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(601)))
	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
		WillReturnRows(sqlmock.NewRows([]string{"id"})) // sql.ErrNoRows on conflict

	chInserted := make(chan error, 1)
	chConflict := make(chan error, 1)

	repo.flushBestEffortBatch(db, []usageLogBestEffortRequest{
		{log: logInserted, prepared: prepareUsageLogInsert(logInserted), apiKeyID: 2, resultCh: chInserted},
		{log: logConflict, prepared: prepareUsageLogInsert(logConflict), apiKeyID: 2, resultCh: chConflict},
	})

	require.NoError(t, <-chInserted)
	require.NoError(t, <-chConflict)
	require.NoError(t, mock.ExpectationsWereMet())

	require.Equal(t, int64(601), logInserted.ID)
	require.Zero(t, logConflict.ID)
}

func TestUsageLogRepositoryCreateBestEffort_CanceledContextNoDataRace(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.clock = func() time.Time { return now }
	// Use a manually driven channel so we control exact interleaving between
	// caller ctx cancellation and batcher completion.
	repo.bestEffortBatchOnce.Do(func() {})
	repo.bestEffortBatchCh = make(chan usageLogBestEffortRequest, 4)

	logEntry := &service.UsageLog{
		UserID:    1,
		APIKeyID:  2,
		AccountID: 3,
		RequestID: "req-race-cancel",
		Model:     "gpt-5.4",
		CreatedAt: now,
	}

	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "request_id", "api_key_id"}).
			AddRow(int64(701), "req-race-cancel", int64(2)))

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	var createErr error
	go func() {
		defer wg.Done()
		createErr = repo.CreateBestEffort(ctx, logEntry)
	}()

	req := <-repo.bestEffortBatchCh
	cancel()
	wg.Wait()
	require.True(t, service.IsUsageLogCreateDropped(createErr))

	// Mutate logEntry.ID concurrently with flushBestEffortBatch to prove -race safety.
	var flushWG sync.WaitGroup
	flushWG.Add(1)
	go func() {
		defer flushWG.Done()
		repo.flushBestEffortBatch(db, []usageLogBestEffortRequest{req})
	}()
	logEntry.ID = 999
	flushWG.Wait()

	require.Equal(t, int64(999), logEntry.ID, "batcher must not overwrite caller log.ID after caller canceled")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExecUsageLogInsertNoResult_ConflictReturnsZeroNoError(t *testing.T) {
	db, mock := newSQLMock(t)
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:    1,
		APIKeyID:  2,
		AccountID: 3,
		RequestID: "req-single-conflict",
		Model:     "gpt-5.4",
		CreatedAt: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	})

	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
		WithArgs(anySliceToDriverValues(prepared.args)...).
		WillReturnError(sql.ErrNoRows)

	id, err := execUsageLogInsertNoResult(context.Background(), db, prepared)
	require.NoError(t, err)
	require.Zero(t, id)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogRepositoryFlushBestEffortBatch_IncompleteReturningScanRecoversNonBlankAndPropagatesNullErr(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.clock = func() time.Time { return now }

	logNonBlank := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "req-partial-scan", Model: "gpt-5.4", CreatedAt: now}
	logNullReq := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "", Model: "gpt-5.4", CreatedAt: now}

	// Simulate Postgres returning one row before rows.Next encounters a row error.
	rows := sqlmock.NewRows([]string{"id", "request_id", "api_key_id"}).
		AddRow(int64(801), "req-partial-scan", int64(2)).
		AddRow(int64(802), nil, int64(2)).
		RowError(1, errors.New("connection reset mid-returning"))
	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).WillReturnRows(rows)

	// Nonblank request_id must run idempotent single-row fallback (no caching of
	// unconfirmed batch state); NULL request_id must NOT replay and must return err.
	mock.ExpectQuery(`(?s)INSERT INTO usage_logs`).
		WillReturnRows(sqlmock.NewRows([]string{"id"})) // conflict if batch committed

	chNonBlank := make(chan error, 1)
	chNullReq := make(chan error, 1)
	repo.flushBestEffortBatch(db, []usageLogBestEffortRequest{
		{log: logNonBlank, prepared: prepareUsageLogInsert(logNonBlank), apiKeyID: 2, resultCh: chNonBlank},
		{log: logNullReq, prepared: prepareUsageLogInsert(logNullReq), apiKeyID: 2, resultCh: chNullReq},
	})

	require.NoError(t, <-chNonBlank)
	require.Zero(t, logNonBlank.ID, "conflict fallback must not adopt an unconfirmed rolled-back batch ID")
	require.ErrorContains(t, <-chNullReq, "connection reset mid-returning")
	require.Zero(t, logNullReq.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}
