//go:build unit

package repository

import (
	"context"
	"database/sql"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// TestAffiliateThawFrozenQuota_SharedCTEAndLockOrderingInvariants verifies that
// thawMaturedFrozenQuotaSQL, thawLockedFrozenQuotaSQL, and affiliateUserOverviewSQL
// account for prior settled accruals before subtracting shared refund_reversal pools
// and never introduce extra row locks that could violate L1 -> L2 -> L3 ordering.
func TestAffiliateThawFrozenQuota_SharedCTEAndLockOrderingInvariants(t *testing.T) {
	matured := strings.Join(strings.Fields(thawMaturedFrozenQuotaSQL), " ")
	locked := strings.Join(strings.Fields(thawLockedFrozenQuotaSQL), " ")
	overview := strings.Join(strings.Fields(affiliateUserOverviewSQL), " ")

	for name, sqlText := range map[string]string{
		"matured": matured,
		"locked":  locked,
	} {
		require.Contains(t, sqlText, "order_prior_settled AS", name)
		require.Contains(t, sqlText, "order_reversals_raw AS", name)
		require.Contains(t, sqlText, "unlinked_null_prior_settled AS", name)
		require.Contains(t, sqlText, "unattributed_null_reversals_raw AS", name)
		require.Contains(t, sqlText, "r.created_at >= r0.created_at", name)
		require.Contains(t, sqlText, "p.updated_at >= r0.created_at", name)
		require.NotContains(t, sqlText, "FOR UPDATE", "%s CTE must not acquire extra row locks", name)
		require.NotContains(t, sqlText, "FOR SHARE", "%s CTE must not acquire extra share locks", name)
	}

	// Matured CTE must exclude its own UPDATE RETURNING rows from prior_settled,
	// while locked CTE counts both already-thawed and currently-maturing rows as prior.
	require.Contains(t, matured, "NOT EXISTS (SELECT 1 FROM matured_rows cur WHERE cur.id = user_affiliate_ledger.id)")
	require.Contains(t, matured, "NOT EXISTS (SELECT 1 FROM matured_rows cur WHERE cur.id = ual.id)")
	require.Contains(t, locked, "(frozen_until IS NULL OR frozen_until <= NOW())")
	require.Contains(t, locked, "(ual.frozen_until IS NULL OR ual.frozen_until <= NOW())")

	// Overview SQL must mirror the exact same chronological consumed-reversal math.
	require.Contains(t, overview, "r.created_at >= r0.created_at")
	require.Contains(t, overview, "p.updated_at >= r0.created_at")
	require.Contains(t, overview, "p.frozen_until IS NULL")
	require.Contains(t, overview, "(p.frozen_until IS NULL OR p.frozen_until <= NOW())")
}

// TestAffiliateThawFrozenQuota_PreservesL1L2L3LockOrder verifies that
// TransferQuotaToBalance strictly acquires L1 subsites(FOR SHARE) ->
// L2 user_affiliates(FOR UPDATE) -> L3 user_affiliate_ledger thaw UPDATE ->
// L2 user_affiliates quota move in canonical order.
func TestAffiliateThawFrozenQuota_PreservesL1L2L3LockOrder(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	ctx := context.Background()

	now := time.Now().UTC()
	mock.ExpectBegin()
	// L1: subsites(FOR SHARE)
	mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+ORDER BY id ASC\s+FOR SHARE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
	// Ensure user_affiliates row exists
	mock.ExpectQuery(`SELECT user_id,\s+aff_code`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "aff_code", "aff_code_custom", "aff_rebate_rate_percent",
			"inviter_id", "aff_count", "aff_quota", "aff_frozen_quota",
			"aff_history_quota", "aff_pending_withdrawal", "aff_total_withdrawn",
			"created_at", "updated_at",
		}).AddRow(int64(7), "CODE12345678", false, nil, nil, 1, 4.0, 10.0, 14.0, 0.0, 0.0, now, now))
	// L2: user_affiliates(FOR UPDATE)
	mock.ExpectQuery(`SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"aff_frozen_quota"}).AddRow(10.0))
	// L3: matured_rows UPDATE + prior_settled reversal deduction
	mock.ExpectQuery(`(?s)WITH matured_rows AS.*order_prior_settled AS.*unlinked_null_prior_settled AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(10.0))
	// Read still-locked rows with prior+matured reversal deduction
	mock.ExpectQuery(`(?s)WITH locked_rows AS.*order_prior_settled AS.*unlinked_null_prior_settled AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"still_locked"}).AddRow(0.0))
	// Update already-locked L2 user_affiliates
	mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = aff_quota \+ \$1,\s+aff_frozen_quota = GREATEST\(aff_frozen_quota - \$1, 0\)`).
		WithArgs(10.0, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Claim aff_quota -> empty triggers clean rollback after verifying L1->L2->L3 order
	mock.ExpectQuery(`(?s)WITH claimed AS`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"amount"}))
	mock.ExpectRollback()

	transferred, _, err := repo.TransferQuotaToBalance(ctx, 7)
	require.ErrorIs(t, err, service.ErrAffiliateQuotaEmpty)
	require.Zero(t, transferred)
	require.NoError(t, mock.ExpectationsWereMet())
}

// sqliteAffiliateThawHarness executes the exact PostgreSQL CTE/overview semantics
// against an in-memory SQLite database so multi-period thaw + partial reversal
// arithmetic is verified end-to-end on real SQL rows, not mocked constants.
type sqliteAffiliateThawHarness struct {
	db *sql.DB
}

func newSQLiteAffiliateThawHarness(t *testing.T) *sqliteAffiliateThawHarness {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ddl := `
CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    email TEXT NOT NULL DEFAULT '',
    username TEXT NOT NULL DEFAULT ''
);
CREATE TABLE user_affiliates (
    user_id INTEGER PRIMARY KEY,
    aff_code TEXT NOT NULL DEFAULT 'TESTCODE',
    aff_rebate_rate_percent REAL NULL,
    aff_count INTEGER NOT NULL DEFAULT 0,
    aff_quota REAL NOT NULL DEFAULT 0,
    aff_frozen_quota REAL NOT NULL DEFAULT 0,
    aff_history_quota REAL NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE user_affiliate_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    action TEXT NOT NULL,
    amount REAL NOT NULL,
    source_user_id INTEGER NULL,
    source_order_id INTEGER NULL,
    wallet_target TEXT NOT NULL DEFAULT 'affiliate',
    frozen_until INTEGER NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE subsite_owner_funding_rebates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_user_id INTEGER NOT NULL,
    affiliate_ledger_id INTEGER NULL,
    reversed_rebate REAL NOT NULL DEFAULT 0
);
CREATE TABLE payment_audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id TEXT NOT NULL,
    action TEXT NOT NULL,
    detail TEXT NOT NULL DEFAULT '{}'
);`
	_, err = db.Exec(ddl)
	require.NoError(t, err)
	return &sqliteAffiliateThawHarness{db: db}
}

var sqliteAdminRebateCaseRe = regexp.MustCompile(`(?s)CASE\s+WHEN left\(btrim\(pal\.detail\), 1\) = '\{'\s+THEN NULLIF\(pal\.detail::jsonb->>'reversed_rebate', ''\)\s+ELSE NULL\s+END`)

func adaptAffiliateSQLToSQLite(pgSQL string) string {
	s := pgSQL
	s = strings.ReplaceAll(s, "NOW()", "$2")
	s = strings.ReplaceAll(s, "::double precision", "")
	s = strings.ReplaceAll(s, "::bigint", "")
	s = strings.ReplaceAll(s, "::integer", "")
	s = strings.ReplaceAll(s, "::text", "")
	s = strings.ReplaceAll(s, "::numeric", "")
	s = strings.ReplaceAll(s, "GREATEST(", "MAX(")
	s = strings.ReplaceAll(s, "LEAST(", "MIN(")
	s = sqliteAdminRebateCaseRe.ReplaceAllString(s, `CAST(json_extract(pal.detail, '$.reversed_rebate') AS REAL)`)
	return s
}

func (h *sqliteAffiliateThawHarness) seedUser(t *testing.T, userID int64, quota, frozen, history float64) {
	t.Helper()
	_, err := h.db.Exec(`INSERT INTO users (id, email, username) VALUES (?, 'u@example.com', 'u')`, userID)
	require.NoError(t, err)
	_, err = h.db.Exec(`INSERT INTO user_affiliates (user_id, aff_quota, aff_frozen_quota, aff_history_quota) VALUES (?, ?, ?, ?)`, userID, quota, frozen, history)
	require.NoError(t, err)
}

func (h *sqliteAffiliateThawHarness) insertLedger(t *testing.T, userID int64, action string, amount float64, orderID *int64, frozenUntil *int64) int64 {
	return h.insertLedgerAt(t, userID, action, amount, orderID, frozenUntil, 50, 50)
}

func (h *sqliteAffiliateThawHarness) insertLedgerAt(t *testing.T, userID int64, action string, amount float64, orderID *int64, frozenUntil *int64, createdAt, updatedAt int64) int64 {
	t.Helper()
	res, err := h.db.Exec(
		`INSERT INTO user_affiliate_ledger (user_id, action, amount, source_order_id, wallet_target, frozen_until, created_at, updated_at) VALUES (?, ?, ?, ?, 'affiliate', ?, ?, ?)`,
		userID, action, amount, orderID, frozenUntil, createdAt, updatedAt,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func (h *sqliteAffiliateThawHarness) queryOverviewAvailable(t *testing.T, userID, nowTS int64) float64 {
	t.Helper()
	q := adaptAffiliateSQLToSQLite(affiliateUserOverviewSQL)
	var (
		uid          int64
		email, uname string
		code         string
		rate         float64
		hasCustom    bool
		affCount     int
		rebatedCount int
		available    float64
		history      float64
	)
	err := h.db.QueryRow(q, userID, nowTS).Scan(&uid, &email, &uname, &code, &rate, &hasCustom, &affCount, &rebatedCount, &available, &history)
	require.NoError(t, err)
	return roundAffiliateQuota(available)
}

// runThaw mirrors thawFrozenQuotaTxLocked using the exact generated
// thawMaturedFrozenQuotaSQL and thawLockedFrozenQuotaSQL formulas (splitting
// PostgreSQL's UPDATE..RETURNING CTE into pre-UPDATE SELECT + UPDATE to match
// PostgreSQL's CTE MVCC snapshot semantics in SQLite).
func (h *sqliteAffiliateThawHarness) runThaw(t *testing.T, userID, nowTS int64) float64 {
	t.Helper()
	tx, err := h.db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	var currentFrozen float64
	require.NoError(t, tx.QueryRow(`SELECT aff_frozen_quota FROM user_affiliates WHERE user_id = ?`, userID).Scan(&currentFrozen))

	maturedSelectCTE := strings.Replace(
		thawMaturedFrozenQuotaSQL,
		`    UPDATE user_affiliate_ledger
    SET frozen_until = NULL, updated_at = NOW()
    WHERE user_id = $1
      AND action = 'accrue'
      AND wallet_target = 'affiliate'
      AND frozen_until IS NOT NULL
      AND frozen_until <= NOW()
    RETURNING id, source_order_id, amount`,
		`    SELECT id, source_order_id, amount
    FROM user_affiliate_ledger
    WHERE user_id = $1
      AND action = 'accrue'
      AND wallet_target = 'affiliate'
      AND frozen_until IS NOT NULL
      AND frozen_until <= NOW()`,
		1,
	)
	require.NotEqual(t, thawMaturedFrozenQuotaSQL, maturedSelectCTE, "expected UPDATE..RETURNING CTE in thawMaturedFrozenQuotaSQL")

	var netMatured float64
	require.NoError(t, tx.QueryRow(adaptAffiliateSQLToSQLite(maturedSelectCTE), userID, nowTS).Scan(&netMatured))

	_, err = tx.Exec(`
UPDATE user_affiliate_ledger
SET frozen_until = NULL, updated_at = ?2
WHERE user_id = ?1
  AND action = 'accrue'
  AND wallet_target = 'affiliate'
  AND frozen_until IS NOT NULL
  AND frozen_until <= ?2`, userID, nowTS)
	require.NoError(t, err)

	netMatured = roundAffiliateQuota(netMatured)
	if netMatured <= 0 || currentFrozen <= 0 {
		require.NoError(t, tx.Commit())
		return 0
	}

	var stillLockedNet float64
	require.NoError(t, tx.QueryRow(adaptAffiliateSQLToSQLite(thawLockedFrozenQuotaSQL), userID, nowTS).Scan(&stillLockedNet))

	releasableCap := roundAffiliateQuota(math.Max(currentFrozen-roundAffiliateQuota(stillLockedNet), 0))
	thawed := roundAffiliateQuota(math.Min(netMatured, releasableCap))
	if thawed > 0 {
		_, err = tx.Exec(`
UPDATE user_affiliates
SET aff_quota = aff_quota + ?1,
    aff_frozen_quota = MAX(aff_frozen_quota - ?1, 0),
    updated_at = ?3
WHERE user_id = ?2`, thawed, userID, nowTS)
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())
	return thawed
}

func (h *sqliteAffiliateThawHarness) balances(t *testing.T, userID int64) (quota, frozen float64) {
	t.Helper()
	require.NoError(t, h.db.QueryRow(`SELECT aff_quota, aff_frozen_quota FROM user_affiliates WHERE user_id = ?`, userID).Scan(&quota, &frozen))
	return roundAffiliateQuota(quota), roundAffiliateQuota(frozen)
}

func int64Ptr(v int64) *int64 { return &v }

func TestAffiliateThawFrozenQuota_MultiPeriodPartialReversalNoDoubleDeduct(t *testing.T) {
	const (
		tBefore = int64(100)
		t1      = int64(200)
		tMid    = int64(250)
		t2      = int64(300)
		t3      = int64(400)
	)

	t.Run("same order across two periods with partial reversal smaller than period 1 never double-deducts", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		h.seedUser(t, 7, 0, 14, 14) // 10 + 10 accrued - 6 reversed = 14 frozen
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(100), int64Ptr(t1))
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(100), int64Ptr(t2))
		h.insertLedger(t, 7, "refund_reversal", -6, int64Ptr(100), nil)

		require.InDelta(t, 0.0, h.queryOverviewAvailable(t, 7, tBefore), 1e-9)
		require.InDelta(t, 4.0, h.queryOverviewAvailable(t, 7, t1), 1e-9)

		thawed1 := h.runThaw(t, 7, t1)
		require.InDelta(t, 4.0, thawed1, 1e-9)
		q, f := h.balances(t, 7)
		require.InDelta(t, 4.0, q, 1e-9)
		require.InDelta(t, 10.0, f, 1e-9)
		require.InDelta(t, 4.0, h.queryOverviewAvailable(t, 7, tMid), 1e-9)

		// Period 2 must NOT re-deduct the 6 reversal already absorbed in period 1.
		require.InDelta(t, 14.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		thawed2 := h.runThaw(t, 7, t2)
		require.InDelta(t, 10.0, thawed2, 1e-9)
		q, f = h.balances(t, 7)
		require.InDelta(t, 14.0, q, 1e-9)
		require.Zero(t, f, "no commission may remain trapped in aff_frozen_quota")
	})

	t.Run("same order across two periods with partial reversal exceeding period 1 carries only remainder into period 2", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		h.seedUser(t, 7, 0, 6, 6) // 10 + 10 accrued - 14 reversed = 6 frozen
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(101), int64Ptr(t1))
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(101), int64Ptr(t2))
		h.insertLedger(t, 7, "refund_reversal", -14, int64Ptr(101), nil)

		require.InDelta(t, 0.0, h.queryOverviewAvailable(t, 7, t1), 1e-9)
		thawed1 := h.runThaw(t, 7, t1)
		require.Zero(t, thawed1)
		q, f := h.balances(t, 7)
		require.Zero(t, q)
		require.InDelta(t, 6.0, f, 1e-9)

		// Only 14 - 10 = 4 reversal remains for Period 2 -> Period 2 thaws 10 - 4 = 6.
		require.InDelta(t, 6.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		thawed2 := h.runThaw(t, 7, t2)
		require.InDelta(t, 6.0, thawed2, 1e-9)
		q, f = h.balances(t, 7)
		require.InDelta(t, 6.0, q, 1e-9)
		require.Zero(t, f)
	})

	t.Run("unlinked null-order accruals across two periods do not double-deduct unattributed reversal", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		h.seedUser(t, 7, 0, 14, 14) // 10 + 10 unlinked accrued - 6 unattributed reversal = 14
		h.insertLedger(t, 7, "accrue", 10, nil, int64Ptr(t1))
		h.insertLedger(t, 7, "accrue", 10, nil, int64Ptr(t2))
		h.insertLedger(t, 7, "refund_reversal", -6, nil, nil)

		require.InDelta(t, 4.0, h.queryOverviewAvailable(t, 7, t1), 1e-9)
		require.InDelta(t, 4.0, h.runThaw(t, 7, t1), 1e-9)

		require.InDelta(t, 14.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t2), 1e-9)
		q, f := h.balances(t, 7)
		require.InDelta(t, 14.0, q, 1e-9)
		require.Zero(t, f)
	})

	t.Run("three periods with sequential partial reversals preserve exact fund conservation and keep locked periods protected", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		h.seedUser(t, 7, 0, 24, 24) // 10 + 10 + 10 accrued - 6 reversed = 24 frozen
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(200), int64Ptr(t1))
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(200), int64Ptr(t2))
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(200), int64Ptr(t3))
		h.insertLedger(t, 7, "refund_reversal", -6, int64Ptr(200), nil)

		// Period 1: thaws 4, leaving 20 frozen (10 for T2 + 10 for T3).
		require.InDelta(t, 4.0, h.queryOverviewAvailable(t, 7, t1), 1e-9)
		require.InDelta(t, 4.0, h.runThaw(t, 7, t1), 1e-9)

		// Second partial reversal (-8) occurs at tMid (after T1, before T2), deducted from aff_frozen_quota (20 -> 12).
		h.insertLedgerAt(t, 7, "refund_reversal", -8, int64Ptr(200), nil, tMid, tMid)
		_, err := h.db.Exec(`UPDATE user_affiliates SET aff_frozen_quota = 12, aff_history_quota = 16 WHERE user_id = 7`)
		require.NoError(t, err)

		// Period 2: Row 3 (10) is still locked -> overview & thaw release only 12 - 10 = 2.
		require.InDelta(t, 6.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		require.InDelta(t, 2.0, h.runThaw(t, 7, t2), 1e-9)
		q, f := h.balances(t, 7)
		require.InDelta(t, 6.0, q, 1e-9)
		require.InDelta(t, 10.0, f, 1e-9)

		// Period 3: Row 3 matures -> releases remaining 10 -> total 16 = 30 - 14.
		require.InDelta(t, 16.0, h.queryOverviewAvailable(t, 7, t3), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t3), 1e-9)
		q, f = h.balances(t, 7)
		require.InDelta(t, 16.0, q, 1e-9)
		require.Zero(t, f)
	})

	t.Run("Counterexample A: old settled unlinked accrual does NOT absorb later unattributed reversal and starve unrelated maturing order", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		// Old settled U0 (+100, frozen_until=NULL, settled at t=10),
		// locked U1 (+10, T3), unrelated O1 (order=200, +10, T2 < T3).
		// Before T2 (at t=150 > 10), U1 gets unattributed -10 reversal (frozen drops 20 -> 10, 100% belongs to O1).
		h.seedUser(t, 7, 0, 10, 110)
		h.insertLedgerAt(t, 7, "accrue", 100, nil, nil, 10, 10)
		h.insertLedgerAt(t, 7, "accrue", 10, nil, int64Ptr(t3), 50, 50)
		h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(200), int64Ptr(t2), 50, 50)
		h.insertLedgerAt(t, 7, "refund_reversal", -10, nil, nil, 150, 150)

		// At T2: U1's -10 reversal (t=150 > U0.updated_at=10) still zeroes U1's still_locked_net,
		// so O1 MUST thaw its full $10 instead of being starved to $0!
		require.InDelta(t, 10.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t2), 1e-9)
		q, f := h.balances(t, 7)
		require.InDelta(t, 10.0, q, 1e-9)
		require.Zero(t, f)

		// At T3: U1 matures but cannot resurrect the reversed $10.
		require.InDelta(t, 10.0, h.queryOverviewAvailable(t, 7, t3), 1e-9)
		require.Zero(t, h.runThaw(t, 7, t3))
		q, f = h.balances(t, 7)
		require.InDelta(t, 10.0, q, 1e-9)
		require.Zero(t, f)
	})

	t.Run("Counterexample B: post-thaw partial refunds on multi-period order never starve unrelated order or trap aff_frozen_quota", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		// Order 100: Row 1 (+10, T1) + Row 2 (+10, T3).
		// Order 200: Row 3 (+10, T2), T1(200) < T2(300) < T3(400).
		h.seedUser(t, 7, 0, 30, 30)
		h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(100), int64Ptr(t1), 10, 10)
		row2ID := h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(100), int64Ptr(t3), 10, 10)
		h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(200), int64Ptr(t2), 10, 10)

		// At T1: Row 1 thaws cleanly (updated_at=T1=200, aff_quota=10, aff_frozen_quota=20).
		require.InDelta(t, 10.0, h.queryOverviewAvailable(t, 7, t1), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t1), 1e-9)
		q, f := h.balances(t, 7)
		require.InDelta(t, 10.0, q, 1e-9)
		require.InDelta(t, 20.0, f, 1e-9)

		// At T1.5 (250 > T1): Order 100 partial refund -6 takes frozen first (aff_frozen_quota 20 -> 14).
		h.insertLedgerAt(t, 7, "refund_reversal", -6, int64Ptr(100), nil, tMid, tMid)
		_, err := h.db.Exec(`UPDATE user_affiliates SET aff_frozen_quota = 14, aff_history_quota = 24 WHERE user_id = 7`)
		require.NoError(t, err)

		// At T2 (300): Order 200 matures! Row 1 (updated_at=200 < 250) MUST NOT mask the -6 reversal,
		// so Order 100 Row 2 still_locked_net = 4, releasableCap = 14 - 4 = 10, Order 200 thaws full $10!
		require.InDelta(t, 20.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t2), 1e-9)
		q, f = h.balances(t, 7)
		require.InDelta(t, 20.0, q, 1e-9)
		require.InDelta(t, 4.0, f, 1e-9)

		// At T2.5 (350): Order 100 2nd partial refund -4 takes remaining 4 from frozen and clears Row 2's frozen_until.
		h.insertLedgerAt(t, 7, "refund_reversal", -4, int64Ptr(100), nil, 350, 350)
		_, err = h.db.Exec(`UPDATE user_affiliates SET aff_frozen_quota = 0, aff_history_quota = 20 WHERE user_id = 7`)
		require.NoError(t, err)
		_, err = h.db.Exec(`UPDATE user_affiliate_ledger SET frozen_until = NULL, updated_at = 350 WHERE id = ?`, row2ID)
		require.NoError(t, err)

		// Final state: aff_quota = 20, aff_frozen_quota = 0 (zero trapped funds!).
		q, f = h.balances(t, 7)
		require.InDelta(t, 20.0, q, 1e-9)
		require.Zero(t, f)
		require.InDelta(t, 20.0, h.queryOverviewAvailable(t, 7, t3), 1e-9)
	})

	t.Run("carryover reversal plus post-thaw second reversal computes exact Lindley suffix debt across three periods", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		// Order 250: Row 1 (+10, T1), Row 2 (+10, T2), Row 3 (+10, T3).
		// r1 = -14 at t=50 (< T1) -> aff_frozen_quota = 16.
		h.seedUser(t, 7, 0, 16, 16)
		h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(250), int64Ptr(t1), 10, 10)
		h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(250), int64Ptr(t2), 10, 10)
		h.insertLedgerAt(t, 7, "accrue", 10, int64Ptr(250), int64Ptr(t3), 10, 10)
		h.insertLedgerAt(t, 7, "refund_reversal", -14, int64Ptr(250), nil, 50, 50)

		// At T1: Row 1 absorbs 10 of r1 (4 carries over), thaws 0.
		require.Zero(t, h.queryOverviewAvailable(t, 7, t1))
		require.Zero(t, h.runThaw(t, 7, t1))

		// At T1.5 (250): r2 = -3 -> aff_frozen_quota drops 16 -> 13; unconsumed debt entering T2 = 4 + 3 = 7.
		h.insertLedgerAt(t, 7, "refund_reversal", -3, int64Ptr(250), nil, tMid, tMid)
		_, err := h.db.Exec(`UPDATE user_affiliates SET aff_frozen_quota = 13, aff_history_quota = 13 WHERE user_id = 7`)
		require.NoError(t, err)

		// At T2: Row 2 (10) minus unconsumed 7 = 3; Row 3 stays locked (10) -> thaws 3.
		require.InDelta(t, 3.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		require.InDelta(t, 3.0, h.runThaw(t, 7, t2), 1e-9)
		q, f := h.balances(t, 7)
		require.InDelta(t, 3.0, q, 1e-9)
		require.InDelta(t, 10.0, f, 1e-9)

		// At T3: Row 3 thaws full 10 -> total 13 = 30 - 17, aff_frozen_quota = 0.
		require.InDelta(t, 13.0, h.queryOverviewAvailable(t, 7, t3), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t3), 1e-9)
		q, f = h.balances(t, 7)
		require.InDelta(t, 13.0, q, 1e-9)
		require.Zero(t, f)
	})

	t.Run("fully reversed legacy frozen row still cannot resurrect or unlock another locked order early", func(t *testing.T) {
		h := newSQLiteAffiliateThawHarness(t)
		h.seedUser(t, 7, 0, 10, 10) // Order 1 (10) fully reversed, Order 2 (10) still locked
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(301), int64Ptr(t1))
		h.insertLedger(t, 7, "refund_reversal", -10, int64Ptr(301), nil)
		h.insertLedger(t, 7, "accrue", 10, int64Ptr(302), int64Ptr(t2))

		require.Zero(t, h.queryOverviewAvailable(t, 7, t1))
		require.Zero(t, h.runThaw(t, 7, t1))
		q, f := h.balances(t, 7)
		require.Zero(t, q)
		require.InDelta(t, 10.0, f, 1e-9)

		require.InDelta(t, 10.0, h.queryOverviewAvailable(t, 7, t2), 1e-9)
		require.InDelta(t, 10.0, h.runThaw(t, 7, t2), 1e-9)
		q, f = h.balances(t, 7)
		require.InDelta(t, 10.0, q, 1e-9)
		require.Zero(t, f)
	})
}
