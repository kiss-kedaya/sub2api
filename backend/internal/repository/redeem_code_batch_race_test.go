package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestRedeemCodeBatchUpdateRejectsUsedMetadataAndUseChecksUsedColumns(t *testing.T) {
	repo, client := newRedeemCodePaymentBalanceRepo(t)
	ctx := context.Background()

	u, err := service.CreateUserSQL(ctx, client, &service.User{
		Email:        "redeem-meta-guard@example.com",
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	})
	require.NoError(t, err)

	now := time.Now().UTC()

	// Corrupted/partially-updated row: status='unused' while used_by is already populated.
	var withUsedByID int64
	require.NoError(t, scanSingleRow(
		ctx,
		client,
		`INSERT INTO redeem_codes (code, type, value, status, used_by, created_at) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		[]any{"meta-used-by-code", service.RedeemTypeBalance, 10.0, service.StatusUnused, u.ID, now},
		&withUsedByID,
	))

	// Corrupted/partially-updated row: status='unused' while used_at is already populated.
	var withUsedAtID int64
	require.NoError(t, scanSingleRow(
		ctx,
		client,
		`INSERT INTO redeem_codes (code, type, value, status, used_at, created_at) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		[]any{"meta-used-at-code", service.RedeemTypeBalance, 10.0, service.StatusUnused, now, now},
		&withUsedAtID,
	))

	statusUnused := service.StatusUnused
	_, err = repo.BatchUpdate(ctx, []int64{withUsedByID}, service.RedeemCodeBatchUpdateFields{Status: &statusUnused})
	require.ErrorIs(t, err, service.ErrRedeemCodeUsed)

	_, err = repo.BatchUpdate(ctx, []int64{withUsedAtID}, service.RedeemCodeBatchUpdateFields{Status: &statusUnused})
	require.ErrorIs(t, err, service.ErrRedeemCodeUsed)

	// Defense-in-depth: Use() must also refuse rows where used_by or used_at is non-NULL.
	require.ErrorIs(t, repo.Use(ctx, withUsedByID, u.ID), service.ErrRedeemCodeUsed)
	require.ErrorIs(t, repo.Use(ctx, withUsedAtID, u.ID), service.ErrRedeemCodeUsed)

	// Non-sensitive notes update on used rows remains allowed.
	note := "audited-note"
	affected, err := repo.BatchUpdate(ctx, []int64{withUsedAtID, withUsedByID}, service.RedeemCodeBatchUpdateFields{Notes: &note})
	require.NoError(t, err)
	require.Equal(t, int64(2), affected)
}

func TestRedeemCodeBatchUpdatePostgresUsesSortedForUpdateAndAtomicWhere(t *testing.T) {
	ctx := context.Background()

	t.Run("locks sorted IDs with FOR UPDATE and appends atomic used guard", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := NewRedeemCodeRepository(client)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(
			`SELECT id, status, used_by, used_at FROM redeem_codes WHERE id IN ($1,$2) ORDER BY id ASC FOR UPDATE`,
		)).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "used_by", "used_at"}).
				AddRow(int64(10), service.StatusUnused, nil, nil).
				AddRow(int64(20), service.StatusUnused, nil, nil))
		mock.ExpectExec(regexp.QuoteMeta(
			`UPDATE redeem_codes SET status = $1 WHERE id IN ($2,$3) AND status <> $4 AND used_by IS NULL AND used_at IS NULL`,
		)).
			WithArgs(service.StatusUnused, int64(10), int64(20), service.StatusUsed).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectCommit()

		status := service.StatusUnused
		affected, err := repo.BatchUpdate(ctx, []int64{20, 10, 20}, service.RedeemCodeBatchUpdateFields{Status: &status})
		require.NoError(t, err)
		require.Equal(t, int64(2), affected)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns ErrRedeemCodeUsed and rolls back when atomic WHERE matches fewer rows", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		repo := NewRedeemCodeRepository(client)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(
			`SELECT id, status, used_by, used_at FROM redeem_codes WHERE id IN ($1,$2) ORDER BY id ASC FOR UPDATE`,
		)).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "used_by", "used_at"}).
				AddRow(int64(10), service.StatusUnused, nil, nil).
				AddRow(int64(20), service.StatusUnused, nil, nil))
		mock.ExpectExec(regexp.QuoteMeta(
			`UPDATE redeem_codes SET status = $1 WHERE id IN ($2,$3) AND status <> $4 AND used_by IS NULL AND used_at IS NULL`,
		)).
			WithArgs(service.StatusUnused, int64(10), int64(20), service.StatusUsed).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectRollback()

		status := service.StatusUnused
		_, err = repo.BatchUpdate(ctx, []int64{20, 10}, service.RedeemCodeBatchUpdateFields{Status: &status})
		require.ErrorIs(t, err, service.ErrRedeemCodeUsed)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestRedeemCodeBatchUpdateConcurrentWithUseNeverResetsUsedCode(t *testing.T) {
	repo, client := newRedeemCodePaymentBalanceRepo(t)
	ctx := context.Background()

	u, err := service.CreateUserSQL(ctx, client, &service.User{
		Email:        "redeem-race@example.com",
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	})
	require.NoError(t, err)

	statusUnused := service.StatusUnused
	for iter := 0; iter < 12; iter++ {
		code := &service.RedeemCode{
			Code:   "RACECODE" + string(rune('A'+iter)) + "1234567890",
			Type:   service.RedeemTypeBalance,
			Value:  5,
			Status: service.StatusUnused,
		}
		require.NoError(t, repo.Create(ctx, code))

		start := make(chan struct{})
		var useSucceeded atomic.Bool
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			<-start
			if err := repo.Use(ctx, code.ID, u.ID); err == nil {
				useSucceeded.Store(true)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			_, err := repo.BatchUpdate(ctx, []int64{code.ID}, service.RedeemCodeBatchUpdateFields{Status: &statusUnused})
			if err != nil && !errors.Is(err, service.ErrRedeemCodeUsed) {
				// SQLite busy errors under high concurrency are acceptable, other logic errors are not.
				if !isSQLiteBusyErr(err) {
					t.Errorf("unexpected batch update error: %v", err)
				}
			}
		}()

		close(start)
		wg.Wait()

		// If Use() did not win yet (e.g. SQLite busy), redeem it now.
		if !useSucceeded.Load() {
			require.NoError(t, repo.Use(ctx, code.ID, u.ID))
		}

		// Once redeemed, status MUST remain used and BatchUpdate MUST NOT reset it to unused.
		_, err := repo.BatchUpdate(ctx, []int64{code.ID}, service.RedeemCodeBatchUpdateFields{Status: &statusUnused})
		require.ErrorIs(t, err, service.ErrRedeemCodeUsed)

		stored, err := repo.GetByID(ctx, code.ID)
		require.NoError(t, err)
		require.Equal(t, service.StatusUsed, stored.Status)
		require.NotNil(t, stored.UsedBy)
		require.Equal(t, u.ID, *stored.UsedBy)
		require.NotNil(t, stored.UsedAt)

		// Second redemption MUST fail.
		require.ErrorIs(t, repo.Use(ctx, code.ID, u.ID), service.ErrRedeemCodeUsed)
	}
}

func isSQLiteBusyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return errors.Is(err, sql.ErrTxDone) ||
		regexp.MustCompile(`(?i)database is locked|SQLITE_BUSY`).MatchString(msg)
}
