package sweeper

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	sqlite "modernc.org/sqlite"
)

func signSweep(t *testing.T, gasLimit uint64) string {
	t.Helper()
	_, _, chain, entry := setupExecutor(t)
	return chain.signed(EVMSignRequest{Index: 42, Kind: "sweep", ChainID: 56, Token: entry.Token,
		To: testDestination, Amount: "10000000", Nonce: 3, GasPrice: "1", GasLimit: gasLimit})
}

func TestShouldRetrySweepRevertOnlyForLegacyLimit(t *testing.T) {
	legacy := signSweep(t, legacyTransferGasLimit)
	if !shouldRetrySweepRevert(false, legacy) {
		t.Fatal("a transfer signed with the legacy limit must be retried once")
	}
	current := signSweep(t, transferGasLimit)
	if shouldRetrySweepRevert(false, current) {
		t.Fatal("a retry that already used the larger limit must go to manual review")
	}
	if shouldRetrySweepRevert(true, legacy) {
		t.Fatal("gas top-ups must never be auto-retried")
	}
	if shouldRetrySweepRevert(false, "") {
		t.Fatal("undecodable bytes must not be retried automatically")
	}
}

func TestGasLimitMatchesLegacyAndCurrent(t *testing.T) {
	if !gasLimitMatches(legacyTransferGasLimit, 0) || !gasLimitMatches(transferGasLimit, 0) {
		t.Fatal("both legacy and current sweep limits must validate")
	}
	if gasLimitMatches(12345, 0) {
		t.Fatal("an arbitrary gas limit must not validate")
	}
	if !gasLimitMatches(21000, 21000) || gasLimitMatches(21001, 21000) {
		t.Fatal("exact matching must stay strict for gas top-ups")
	}
	if !gasLimitMatchesForAsset("bsc", "native", 21000, 0) ||
		!gasLimitMatchesForAsset("bsc", "native", 26540, 0) ||
		!gasLimitMatchesForAsset("ethereum", "native", 60000, 0) {
		t.Fatal("native sweep limits within [21000, 60000] must validate")
	}
	if gasLimitMatchesForAsset("bsc", "native", 20999, 0) ||
		gasLimitMatchesForAsset("bsc", "native", 60001, 0) ||
		gasLimitMatchesForAsset("ethereum", "native", 65000, 0) {
		t.Fatal("native sweep limits outside [21000, 60000] must be rejected on non-Arbitrum chains")
	}
	if !gasLimitMatchesForAsset("arbitrum", "native", 150000, 0) ||
		gasLimitMatchesForAsset("arbitrum", "native", 1000001, 0) {
		t.Fatal("arbitrum native sweep ceiling mismatch")
	}
	if !gasLimitMatchesForAsset("bsc", testToken, 90000, 0) ||
		gasLimitMatchesForAsset("bsc", testToken, 26540, 0) ||
		gasLimitMatchesForAsset("bsc", testToken, 200001, 0) {
		t.Fatal("ERC-20 sweep limits must stay strict within [65000, 200000]")
	}
}

func TestRevertedManualReviewCircuitBreaker(t *testing.T) {
	revertedMsg := "confirmed transaction reverted; automatic replacement/funding refused"

	t.Run("first revert releases once for replan", func(t *testing.T) {
		e, mock, _, entry := setupExecutor(t)
		entry.Token = NativeToken
		job := &sweepJob{ID: 101, PlanEntry: entry, Version: 1, Revision: 3, Status: "manual_review", Error: revertedMsg}
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM sweep_records`).
			WithArgs("bsc", entry.Address, NativeToken, int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectExec(`UPDATE sweep_records SET status='failed', error=\$2, updated_at=NOW\(\) WHERE id=\$1 AND status='manual_review'`).
			WithArgs(int64(101), "stale pending released: reverted transfer released for replan").
			WillReturnResult(sqlmock.NewResult(0, 1))
		out, err := e.resume(t.Context(), job)
		if err != nil || out.Status != "failed" || !strings.Contains(out.Error, "reverted transfer released") {
			t.Fatalf("first revert should release once: out=%+v err=%v", out, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("repeated reverts pause in manual_review without self-releasing", func(t *testing.T) {
		e, mock, _, entry := setupExecutor(t)
		entry.Token = NativeToken
		job := &sweepJob{ID: 102, PlanEntry: entry, Version: 1, Revision: 3, Status: "manual_review", Error: revertedMsg}
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM sweep_records`).
			WithArgs("bsc", entry.Address, NativeToken, int64(102)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		wantErr := "sweep refused: paused after 2 consecutive reverted transfers; manual review required before retry"
		if got := rpc.SafeRecordedError(wantErr); got != wantErr {
			t.Fatalf("paused error was redacted by SafeRecordedError: got=%q want=%q", got, wantErr)
		}
		mock.ExpectExec(`UPDATE sweep_records SET status='manual_review', error=\$2, updated_at=NOW\(\) WHERE id=\$1 AND status='manual_review'`).
			WithArgs(int64(102), wantErr).
			WillReturnResult(sqlmock.NewResult(0, 1))
		out, err := e.resume(t.Context(), job)
		if err != nil || out.Status != "manual_review" || out.Error != wantErr {
			t.Fatalf("repeated revert must pause in manual_review: out=%+v err=%v", out, err)
		}
		if strings.Contains(out.Error, "confirmed transaction reverted") {
			t.Fatalf("paused error must not self-release: %q", out.Error)
		}
		// Next resume pass sees manual_review without "confirmed transaction reverted" -> no DB write at all.
		out2, err2 := e.resume(t.Context(), job)
		if err2 != nil || out2.Status != "manual_review" || out2.Error != wantErr {
			t.Fatalf("subsequent resume must stay paused without DB write: out=%+v err=%v", out2, err2)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("revert count query failure fails closed", func(t *testing.T) {
		e, mock, _, entry := setupExecutor(t)
		entry.Token = NativeToken
		job := &sweepJob{ID: 103, PlanEntry: entry, Version: 1, Revision: 3, Status: "manual_review", Error: revertedMsg}
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM sweep_records`).
			WithArgs("bsc", entry.Address, NativeToken, int64(103)).
			WillReturnError(errors.New("db timeout"))
		out, err := e.resume(t.Context(), job)
		if err == nil || out.Status != "manual_review" {
			t.Fatalf("DB failure must fail closed in manual_review: out=%+v err=%v", out, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

var registerSweeperSQLiteNowOnce sync.Once

func TestHandleRevertedManualReviewExcludesEstimateGasFailures(t *testing.T) {
	registerSweeperSQLiteNowOnce.Do(func() {
		_ = sqlite.RegisterScalarFunction("NOW", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			return time.Now().UTC().Format(time.RFC3339Nano), nil
		})
	})

	newSweepDB := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.Exec(`CREATE TABLE sweep_records (
			id INTEGER PRIMARY KEY,
			chain TEXT NOT NULL,
			from_address TEXT NOT NULL,
			token TEXT NOT NULL,
			status TEXT NOT NULL,
			error TEXT,
			updated_at TEXT
		)`); err != nil {
			t.Fatal(err)
		}
		return db
	}

	const (
		confirmedReverted = "confirmed transaction reverted; automatic replacement/funding refused"
		releasedReverted  = "stale pending released: reverted transfer released for replan"
		estimateGasErr    = "sweep refused: native gas estimation reverted"
		pausedErr         = "sweep refused: paused after 2 consecutive reverted transfers; manual review required before retry"
		gasTopUpReverted  = "confirmed gas top-up reverted; automatic replacement/funding refused"
	)

	cases := []struct {
		name  string
		prior []struct {
			id     int64
			status string
			err    string
		}
		wantStatus string
	}{
		{
			name: "estimateGas failure paused text and gas top-up revert do not consume revert streak",
			prior: []struct {
				id     int64
				status string
				err    string
			}{
				{1, "failed", estimateGasErr},
				{2, "manual_review", pausedErr},
				{3, "manual_review", gasTopUpReverted},
			},
			wantStatus: "failed",
		},
		{
			name: "prior released revert plus current confirmed revert pauses in manual_review",
			prior: []struct {
				id     int64
				status string
				err    string
			}{
				{1, "failed", releasedReverted},
			},
			wantStatus: "manual_review",
		},
		{
			name: "swept record resets prior revert streak",
			prior: []struct {
				id     int64
				status string
				err    string
			}{
				{1, "failed", releasedReverted},
				{2, "swept", ""},
				{3, "failed", estimateGasErr},
			},
			wantStatus: "failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newSweepDB(t)
			entry := PlanEntry{Chain: "bsc", Address: "0xAbCd", Token: NativeToken}
			for _, p := range tc.prior {
				if _, err := db.Exec(`INSERT INTO sweep_records(id, chain, from_address, token, status, error) VALUES (?, 'bsc', '0xabcd', 'native', ?, ?)`,
					p.id, p.status, p.err); err != nil {
					t.Fatal(err)
				}
			}
			const currentID int64 = 10
			if _, err := db.Exec(`INSERT INTO sweep_records(id, chain, from_address, token, status, error) VALUES (?, 'bsc', '0xAbCd', 'native', 'manual_review', ?)`,
				currentID, confirmedReverted); err != nil {
				t.Fatal(err)
			}

			e := &Executor{db: db}
			job := &sweepJob{ID: currentID, PlanEntry: entry, Version: 1, Revision: 1, Status: "manual_review", Error: confirmedReverted}
			out, err := e.resume(t.Context(), job)
			if err != nil {
				t.Fatalf("resume returned unexpected error: %v", err)
			}
			if out.Status != tc.wantStatus {
				t.Fatalf("status = %q (err=%q), want %q", out.Status, out.Error, tc.wantStatus)
			}
		})
	}
}
