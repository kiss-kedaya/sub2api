//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_ReverseCommission_OnlyDeductsUserFrozenAndAvoidsMoneyCreation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	// Scenario:
	//   Subsite wallet has frozen_commission=$60 (User A=$10, User B=$50), debt_balance=$0.
	//   User A refunds -> ReverseCommissionForUserOrderAtomic(maxReverse=$25).
	// Expected:
	//   1. Ledger rows are locked BEFORE subsite_wallets (matches ThawDueCommissionsAtomic lock order).
	//   2. Only User A's $10 ledger row is reversed (reversedFromFrozen=$10).
	//   3. frozen_commission drops $60 -> $50 (leaving User B's $50 intact!).
	//   4. Remaining $15 shortfall goes to debt_balance ($0 -> $15).
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(1), service.SubsiteLedgerSourceRefundReversal, "refund:ord-99", int64(101), int64(99), "-25.00000000", "25.00000000", service.SubsiteLedgerStatusReversed, "order refund").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(500)))

	// Ledger locked FIRST (ORDER BY id ASC FOR UPDATE)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, spread_amount::text, reversed_amount::text`)).
		WithArgs(int64(1), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}).
			AddRow(int64(10), "10.00000000", "0.00000000"))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`)).
		WithArgs("10.00000000", service.SubsiteLedgerStatusReversed, int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Shortfall ($15 remaining) checks already-thawed ledger rows before locking wallet
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, spread_amount::text, reversed_amount::text`)).
		WithArgs(int64(1), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}).
			AddRow(int64(11), "15.00000000", "0.00000000"))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`)).
		WithArgs("15.00000000", int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Wallet locked SECOND (prevents AB-BA deadlock against ThawDueCommissionsAtomic)
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen_commission", "available_commission", "debt_balance"}).
			AddRow("60.00000000", "0.00000000", "0.00000000"))

	// Critical assertion: frozen becomes 50.00000000 (NOT 35.00000000!) and debt becomes 15.00000000 (strictly reversedFromThawed)
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
		WithArgs("50.00000000", "0.00000000", "15.00000000", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err := repo.ReverseCommissionForUserOrderAtomic(ctx, 1, 101, 99, decimal.NewFromInt(25), time.Time{}, "refund:ord-99", "order refund")
	require.NoError(t, err)
	require.True(t, reversed.Equal(decimal.NewFromInt(25)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_IssueRedeemCodesAtomic_DualWritesRedeemCodeHashes(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	code := service.RedeemCode{
		Code:         "SUBSITE-TEST-CODE-1234",
		Notes:        "subsite issued",
		ValidityDays: 45,
	}
	code.EnsureCodeHash()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(7), service.SubsiteLedgerSourceRedeemCodeIssue, "issue:ref-1", int64(50), "-10.00000000", service.SubsiteLedgerStatusSettled, "batch1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(50)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("100.00000000", "0.00000000", false))
	mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
		WithArgs(int64(50)).
		WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
		WithArgs(int64(50)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`)).
		WithArgs("10.00000000", int64(50)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO redeem_codes`)).
		WithArgs(code.CodeHash, code.CodePrefix, service.RedeemTypeBalance, "10.00000000", service.StatusUnused, "subsite issued", "subsite:7:fund:balance:issue:ref-1", (*time.Time)(nil), 45, int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(9001), now))
	// Must dual-write redeem_code_hashes in the exact same transaction
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO redeem_code_hashes (redeem_code_id, code_hash, code_prefix, created_at, updated_at)`)).
		WithArgs(int64(9001), code.CodeHash, code.CodePrefix, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	input := service.SubsiteIssueRedeemCodesInput{
		SubsiteID:          7,
		OwnerUserID:        50,
		UnitValue:          decimal.NewFromInt(10),
		Codes:              []service.RedeemCode{code},
		FundingSource:      "balance",
		DailyTransferLimit: decimal.NewFromInt(1000),
		Note:               "batch1",
		RefID:              "issue:ref-1",
	}
	require.NoError(t, repo.IssueSubsiteRedeemCodesAtomic(ctx, input))
	require.Equal(t, int64(9001), input.Codes[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_RevokeUnusedRedeemCode_CommissionDecrementsTotalWithdrawn(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	// Invalid refund target must be rejected immediately
	_, err = repo.RevokeUnusedSubsiteRedeemCodeAtomic(ctx, 7, 50, 9001, "invalid_target", "rev:1")
	require.Error(t, err)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value::text, COALESCE(source_ref, '') FROM redeem_codes`)).
		WithArgs(int64(9001), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"value", "source_ref"}).AddRow("10.00000000", "subsite:7:fund:commission:issue-1"))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance' AND status = 'unused'`)).
		WithArgs(int64(9001), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).
			AddRow("20.00000000", "25.00000000", "0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
		WithArgs("30.00000000", "15.00000000", "0.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(7), service.SubsiteLedgerSourceRedeemCodeRevoke, "rev:9001", int64(50), "10.00000000", service.SubsiteLedgerStatusSettled, "revoke unused code #9001").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	refunded, err := repo.RevokeUnusedSubsiteRedeemCodeAtomic(ctx, 7, 50, 9001, "commission", "rev:9001")
	require.NoError(t, err)
	require.True(t, refunded.Equal(decimal.NewFromInt(10)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ListSubsitePaymentOrders_EnforcesUserSubsiteJoin(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	cols := []string{
		"id", "subsite_id", "user_id", "user_email", "user_name",
		"out_trade_no", "order_type", "payment_type", "currency",
		"amount", "pay_amount", "fee_rate",
		"status", "refund_amount", "refund_reason", "refund_at",
		"force_refund", "refund_requested_at", "refund_request_reason", "refund_requested_by",
		"plan_id", "subscription_group_id", "subscription_days",
		"expires_at", "paid_at", "completed_at", "failed_at", "failed_reason", "created_at",
	}

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM payment_orders po JOIN users u ON u\.id = po\.user_id WHERE po\.subsite_id = \$1 AND u\.subsite_id = \$1 AND u\.role <> 'admin' AND po\.user_id <> \(SELECT owner_user_id FROM subsites WHERE id = \$1\)`).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(`FROM payment_orders po\s+JOIN users u ON u\.id = po\.user_id\s+WHERE po\.subsite_id = \$1 AND u\.subsite_id = \$1 AND u\.role <> 'admin' AND po\.user_id <> \(SELECT owner_user_id FROM subsites WHERE id = \$1\)\s+ORDER BY po\.created_at DESC, po\.id DESC`).
		WithArgs(int64(9), 20, 0).
		WillReturnRows(sqlmock.NewRows(cols))

	items, page, err := repo.ListSubsitePaymentOrders(ctx, 9, service.SubsiteOrderFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Empty(t, items)
	require.Equal(t, int64(0), page.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_P0_3_TicketPreviewTruncatesByRunesValidUTF8(t *testing.T) {
	// 150 Chinese characters = 450 UTF-8 bytes; byte slicing [:120] used to produce invalid UTF-8
	// on mixed ASCII+CJK strings (SQLSTATE 22021). Verify rune truncation keeps valid UTF-8.
	mixed := "A" + strings.Repeat("中文工单测试消息", 20) // 1 + 160 = 161 runes
	preview := truncateSubsiteTicketPreview(mixed, 120)
	require.True(t, utf8.ValidString(preview), "preview MUST be valid UTF-8")
	require.Equal(t, 120, len([]rune(preview)))

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO support_ticket_user_locks`)).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id FROM support_ticket_user_locks WHERE user_id = $1 FOR UPDATE`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(10)))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets WHERE user_id = \$1`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_rate_limits`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_tickets`)).
		WithArgs(int64(10), int64(1), "中文主题", "normal", sqlmock.AnyArg(), preview).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_messages`)).
		WithArgs(int64(77), int64(10), mixed).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE support_tickets SET last_message_id = $1, last_message_preview = $2`)).
		WithArgs(int64(88), preview, int64(77)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// GetSubsiteTicketDetail post-commit queries
	now := time.Now().UTC()
	mock.ExpectQuery(regexp.QuoteMeta(`FROM support_tickets t`)).
		WithArgs(int64(77), int64(1), int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "subsite_id", "subject", "contact", "category", "priority", "status",
			"assignee_id", "user_name", "user_email", "created_at", "updated_at", "last_message_at",
			"last_message_preview", "last_message_id",
		}).AddRow(int64(77), int64(10), int64(1), "中文主题", "", "other", "normal", "open", nil, "owner", "o@e.test", now, now, now, preview, int64(88)))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM support_ticket_messages m`)).
		WithArgs(int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "author_id", "author_role", "sender_name", "content", "event_data", "created_at"}).
			AddRow(int64(88), int64(10), "user", "owner", mixed, []byte("{}"), now))

	detail, err := repo.CreateSubsiteOwnerTicket(context.Background(), 1, 10, "中文主题", mixed, "normal")
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.True(t, utf8.ValidString(detail.Ticket.LastMessagePreview))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_P0_5_ReverseCommissionUpdatesThawedRowsPreventingDoubleDebt(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	since := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	// User has $0 frozen and $15 already thawed on ledger row #20 created after since.
	// Reversing $15 MUST apply created_at >= $3 to both queries, update reversed_amount on row #20
	// (so SumUserEarnedSpreadSince sees $0 remaining and a second refund cannot double-stack debt_balance)
	// and add $15 to debt_balance.
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(1), service.SubsiteLedgerSourceRefundReversal, "refund:ord-55:ev:1", int64(101), int64(55), "-15.00000000", "15.00000000", service.SubsiteLedgerStatusReversed, "partial refund").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(600)))

	// Frozen rows -> empty (must filter created_at >= $3, funding_scope = 'personal', and usage source_types)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'frozen' AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(1), int64(101), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}))

	// Thawed rows -> row #20 has $15 unreversed (must filter created_at >= $3, funding_scope = 'personal', and usage source_types)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'thawed' AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(1), int64(101), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}).
			AddRow(int64(20), "15.00000000", "0.00000000"))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`)).
		WithArgs("15.00000000", int64(20)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen_commission", "available_commission", "debt_balance"}).AddRow("0.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
		WithArgs("0.00000000", "0.00000000", "15.00000000", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err := repo.ReverseCommissionForUserOrderAtomic(context.Background(), 1, 101, 55, decimal.NewFromInt(15), since, "refund:ord-55:ev:1", "partial refund")
	require.NoError(t, err)
	require.True(t, reversed.Equal(decimal.NewFromInt(15)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ReverseCommission_ConcurrentRefundCapsUnderLockAndSinceCutoff(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)
	since := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)

	// Case 1: Concurrent refund already consumed all frozen+thawed rows -> MUST reverse $0,
	// rewrite reversal audit row to 0, and NEVER touch subsite_wallets (zero double-debt!).
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(1), service.SubsiteLedgerSourceRefundReversal, "refund:ord-56:ev:1", int64(101), int64(56), "-25.00000000", "25.00000000", service.SubsiteLedgerStatusReversed, "concurrent").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(601)))
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'frozen' AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(1), int64(101), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}))
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'thawed' AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(1), int64(101), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET spread_amount = $1, reversed_amount = $2 WHERE id = $3`)).
		WithArgs("0.00000000", "0.00000000", int64(601)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err := repo.ReverseCommissionForUserOrderAtomic(context.Background(), 1, 101, 56, decimal.NewFromInt(25), since, "refund:ord-56:ev:1", "concurrent")
	require.NoError(t, err)
	require.True(t, reversed.IsZero())
	require.NoError(t, mock.ExpectationsWereMet())

	// Case 2: Concurrent refund left only $5 unreversed on thawed row -> debt increases ONLY by $5 (NEVER $25!).
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(1), service.SubsiteLedgerSourceRefundReversal, "refund:ord-57:ev:1", int64(101), int64(57), "-25.00000000", "25.00000000", service.SubsiteLedgerStatusReversed, "partial-remaining").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(602)))
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'frozen' AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(1), int64(101), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}))
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND status = 'thawed' AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(1), int64(101), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}).
			AddRow(int64(25), "15.00000000", "10.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`)).
		WithArgs("15.00000000", int64(25)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET spread_amount = $1, reversed_amount = $2 WHERE id = $3`)).
		WithArgs("-5.00000000", "5.00000000", int64(602)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen_commission", "available_commission", "debt_balance"}).AddRow("0.00000000", "0.00000000", "10.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
		WithArgs("0.00000000", "0.00000000", "15.00000000", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err = repo.ReverseCommissionForUserOrderAtomic(context.Background(), 1, 101, 57, decimal.NewFromInt(25), since, "refund:ord-57:ev:1", "partial-remaining")
	require.NoError(t, err)
	require.True(t, reversed.Equal(decimal.NewFromInt(5)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_UpdateDomainDNSVerified_BlocksDisabledOrRevokedTOCTOU(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)
	now := time.Now().UTC()

	// Concurrent admin disable/revoke causes WHERE id = $3 AND status NOT IN ('disabled', 'revoked')
	// to match 0 rows and return ErrSubsiteDomainNotVerified without re-enabling the domain.
	mock.ExpectExec(regexp.QuoteMeta(`WHERE id = $3 AND status NOT IN ('disabled', 'revoked')`)).
		WithArgs(now, service.SubsiteDomainStatusDNSVerified, int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err = repo.UpdateDomainDNSVerified(context.Background(), 42, now, service.SubsiteDomainStatusDNSVerified)
	require.ErrorIs(t, err, service.ErrSubsiteDomainNotVerified)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_P1_9_ListSubsiteRedeemCodesExpiredAndUnusedFilters(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	cols := []string{"id", "code_prefix", "type", "value", "status", "used_by", "used_by_email", "used_at", "notes", "source_ref", "subsite_id", "created_at", "expires_at"}

	// status == "expired"
	mock.ExpectQuery(regexp.QuoteMeta(`rc.status = 'unused' AND rc.expires_at IS NOT NULL AND rc.expires_at < NOW()`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta(`rc.status = 'unused' AND rc.expires_at IS NOT NULL AND rc.expires_at < NOW()`)).
		WithArgs(int64(5), 20, 0).
		WillReturnRows(sqlmock.NewRows(cols))
	_, _, err = repo.ListSubsiteRedeemCodes(ctx, 5, service.SubsiteRedeemCodeFilter{
		Status:           "expired",
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)

	// status == "unused" excludes expired rows
	mock.ExpectQuery(regexp.QuoteMeta(`rc.status = 'unused' AND (rc.expires_at IS NULL OR rc.expires_at >= NOW())`)).
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta(`rc.status = 'unused' AND (rc.expires_at IS NULL OR rc.expires_at >= NOW())`)).
		WithArgs(int64(5), 20, 0).
		WillReturnRows(sqlmock.NewRows(cols))
	_, _, err = repo.ListSubsiteRedeemCodes(ctx, 5, service.SubsiteRedeemCodeFilter{
		Status:           "unused",
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_P2_2_CloseSubsiteAtomicSingleTxExcludesAdmins(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)
	now := time.Now().UTC()

	mock.ExpectBegin()
	// UPDATE subsites ... RETURNING executes INSIDE the transaction so no post-commit read can fail.
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE subsites s`)).
		WithArgs(service.SubsiteStatusClosed, "violation", int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "owner_user_id", "email", "username", "status",
			"site_name", "site_subtitle", "logo_url", "contact_url", "footer_text",
			"model_plaza_description", "show_main_announcements", "show_self_operated_monitor", "show_rate_change_hints", "usage_ranking_public_enabled",
			"api_key_platform_order", "channel_status_group_order", "default_smart_routing_enabled",
			"auto_approve_domains", "allow_online_balance_clawback",
			"rebate_mode", "main_site_aff_policy", "invite_rebate_enabled", "invite_rebate_rate_percent",
			"max_markup_ratio", "commission_freeze_days", "daily_transfer_limit", "group_auto_sync_rule",
			"admin_note", "approved_at", "approved_by", "suspended_at", "closed_at", "created_at", "updated_at",
		}).AddRow(int64(3), int64(30), "o@e.test", "o", service.SubsiteStatusClosed,
			"Site", "", "", "", "", "", true, true, true, false, []byte(`[]`), []byte(`[]`), false, false, false,
			service.SubsiteRebateModeSpreadOnly, service.SubsiteMainSiteAffPolicyKeepMainSite, false, nil, 3.0, 7, 1000.0, []byte(`{}`),
			"violation", nil, nil, nil, now, now, now))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_domains`)).
		WithArgs(int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND deleted_at IS NULL AND role <> 'admin' AND status <> 'disabled'`)).
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(201)).AddRow(int64(202)))
	mock.ExpectCommit()

	sub, disabledIDs, err := repo.CloseSubsiteAtomic(context.Background(), 3, 1, "violation", true)
	require.NoError(t, err)
	require.Equal(t, service.SubsiteStatusClosed, sub.Status)
	require.Equal(t, []int64{201, 202}, disabledIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_P2_3_TransferFromOwnerToSubUserLocksUsersInAscendingIDOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))

	// OwnerUserID=900 > TargetUserID=100 -> MUST lock (100, 900) in ascending ID order!
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id IN ($1, $2) AND deleted_at IS NULL ORDER BY id ASC FOR UPDATE`)).
		WithArgs(int64(100), int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)).AddRow(int64(900)))

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(100), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(7), service.SubsiteLedgerSourceSubUserTransfer, "xfer:1", int64(100), service.SubsiteCommissionFundingScopeBalance, "-10.00000000", service.SubsiteLedgerStatusSettled, "topup").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(701)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("50.00000000", "0.00000000", false))
	mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
		WithArgs(int64(900)).
		WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`)).
		WithArgs("10.00000000", int64(900)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL`)).
		WithArgs("10.00000000", int64(100), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = repo.TransferFromOwnerToSubUserAtomic(context.Background(), service.SubsiteOwnerTransferInput{
		SubsiteID:          7,
		OwnerUserID:        900,
		TargetUserID:       100,
		Amount:             decimal.NewFromInt(10),
		FundingSource:      "balance",
		DailyTransferLimit: decimal.NewFromInt(1000),
		Note:               "topup",
		RefID:              "xfer:1",
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_TransferFromOwnerToSubUserAtomic_CommissionPersistsFundingScope(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
		WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
		WithArgs(int64(100), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(7), service.SubsiteLedgerSourceSubUserTransfer, "subsite-xfer-comm:7:100:c1", int64(100), service.SubsiteCommissionFundingScopeCommission, "-25.00000000", service.SubsiteLedgerStatusSettled, "comm topup").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(709)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text`)).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("100.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET available_commission = $1, total_withdrawn = $2, updated_at = NOW() WHERE subsite_id = $3`)).
		WithArgs("75.00000000", "25.00000000", int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL`)).
		WithArgs("25.00000000", int64(100), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = repo.TransferFromOwnerToSubUserAtomic(context.Background(), service.SubsiteOwnerTransferInput{
		SubsiteID:          7,
		OwnerUserID:        900,
		TargetUserID:       100,
		Amount:             decimal.NewFromInt(25),
		FundingSource:      "commission",
		DailyTransferLimit: decimal.NewFromInt(1000),
		Note:               "comm topup",
		RefID:              "subsite-xfer-comm:7:100:c1",
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_M1_ReverseAndRevokeAutoOffsetAvailableAndDebt(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	// Part A: Reverse $15 from thawed ledger when wallet has available_commission=$10, debt_balance=$2.
	// Expect available_commission drops $10 -> $0 and remaining $5 adds to debt_balance ($2 -> $7).
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(1), service.SubsiteLedgerSourceRefundReversal, "refund:ord-m1", int64(101), int64(88), "-15.00000000", "15.00000000", service.SubsiteLedgerStatusReversed, "m1 reversal").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(701)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, spread_amount::text, reversed_amount::text`)).
		WithArgs(int64(1), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, spread_amount::text, reversed_amount::text`)).
		WithArgs(int64(1), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}).
			AddRow(int64(31), "15.00000000", "0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`)).
		WithArgs("15.00000000", int64(31)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen_commission", "available_commission", "debt_balance"}).
			AddRow("0.00000000", "10.00000000", "2.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
		WithArgs("0.00000000", "0.00000000", "7.00000000", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err := repo.ReverseCommissionForUserOrderAtomic(ctx, 1, 101, 88, decimal.NewFromInt(15), time.Time{}, "refund:ord-m1", "m1 reversal")
	require.NoError(t, err)
	require.True(t, reversed.Equal(decimal.NewFromInt(15)))

	// Part B: Revoke unused $10 redeem code back to commission when wallet has available=$0, total_withdrawn=$12, debt=$7.
	// Expect debt drops $7 -> $0, remaining $3 credits available ($0 -> $3), total_withdrawn drops $12 -> $2.
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT value::text, COALESCE(source_ref, '') FROM redeem_codes`)).
		WithArgs(int64(9002), int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"value", "source_ref"}).AddRow("10.00000000", "subsite:1:fund:commission:issue-2"))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance' AND status = 'unused'`)).
		WithArgs(int64(9002), int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text`)).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"available_commission", "total_withdrawn", "debt_balance"}).
			AddRow("0.00000000", "12.00000000", "7.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
		WithArgs("3.00000000", "2.00000000", "0.00000000", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(1), service.SubsiteLedgerSourceRedeemCodeRevoke, "rev:9002", int64(50), "10.00000000", service.SubsiteLedgerStatusSettled, "revoke unused code #9002").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	refunded, err := repo.RevokeUnusedSubsiteRedeemCodeAtomic(ctx, 1, 50, 9002, "commission", "rev:9002")
	require.NoError(t, err)
	require.True(t, refunded.Equal(decimal.NewFromInt(10)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_B5_ReplyClosedTicketRejected(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT t.user_id, t.status`)).
		WithArgs(int64(55), int64(2), int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "status"}).AddRow(int64(201), "closed"))
	mock.ExpectRollback()

	msg, err := repo.ReplySubsiteTicket(context.Background(), 2, 20, 55, "reply on closed ticket")
	require.Nil(t, msg)
	require.ErrorIs(t, err, service.ErrSubsiteTicketClosed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_N3_SetSubsiteUserAllowedGroupsPreservesNonDistributableExclusiveGroups(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET restrict_public_groups = $1, updated_at = NOW()`)).
		WithArgs(true, int64(101), int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`AND g.subsite_distributable = FALSE`)).
		WithArgs(int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`FOR SHARE OF g`)).
		WithArgs(int64(101), int64(10), int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.SetSubsiteUserAllowedGroups(context.Background(), 3, 101, []int64{10, 10, 0}, true))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ExclusiveGroupIsolationAndRevocation(t *testing.T) {
	t.Run("GetUserAllowedGroupIDs returns sorted group IDs", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectQuery(regexp.QuoteMeta(`SELECT group_id FROM user_allowed_groups WHERE user_id = $1 ORDER BY group_id ASC`)).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"group_id"}).AddRow(int64(10)).AddRow(int64(25)))

		got, err := repo.GetUserAllowedGroupIDs(context.Background(), 42)
		require.NoError(t, err)
		require.Equal(t, []int64{10, 25}, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListDistributableGroups and ListAllGroupsForSubsiteAdmin scan is_exclusive", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectQuery(regexp.QuoteMeta(`subsite_distributable, is_exclusive,`)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "description", "platform", "status", "subscription_type",
				"rate_multiplier", "subsite_distributable", "is_exclusive", "subsite_min_rate_multiplier",
				"allow_image_generation", "allow_batch_image_generation", "image_rate_independent", "image_rate_multiplier",
				"image_price_1k", "image_price_2k", "image_price_4k",
			}).AddRow(int64(99), "VIP", "desc", "anthropic", "active", "standard", 1.0, true, true, 1.2, false, false, false, 1.0, nil, nil, nil))

		dist, err := repo.ListDistributableGroups(context.Background())
		require.NoError(t, err)
		require.Len(t, dist, 1)
		require.True(t, dist[0].IsExclusive)
		require.InDelta(t, 1.2, dist[0].FloorRateMultiplier, 1e-9)

		mock.ExpectQuery(regexp.QuoteMeta(`owner_uag.user_id = s.owner_user_id`)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "description", "platform", "status", "subscription_type",
				"rate_multiplier", "subsite_distributable", "is_exclusive", "subsite_min_rate_multiplier",
				"allow_image_generation", "allow_batch_image_generation", "image_rate_independent", "image_rate_multiplier",
				"image_price_1k", "image_price_2k", "image_price_4k", "active_subsites_count",
			}).AddRow(int64(99), "VIP", "desc", "anthropic", "active", "standard", 1.0, true, true, nil, false, false, false, 1.0, nil, nil, nil, int64(1)))

		all, err := repo.ListAllGroupsForSubsiteAdmin(context.Background())
		require.NoError(t, err)
		require.Len(t, all, 1)
		require.True(t, all[0].IsExclusive)
		require.Equal(t, int64(1), all[0].ActiveSubsitesCount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RevokeUnauthorizedExclusiveGroupsForSubsite disables configs and removes grants regardless of restrict_public_groups", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`AND g.subsite_distributable = TRUE`)).
			WithArgs(sqlmock.AnyArg(), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_group_configs`)).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`AND u.role <> 'admin'`)).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(501)).AddRow(int64(501)).AddRow(int64(502)))
		mock.ExpectCommit()

		revoked, err := repo.RevokeUnauthorizedExclusiveGroupsForSubsite(context.Background(), 7, []int64{88, 88, 0})
		require.NoError(t, err)
		require.Equal(t, []int64{501, 502}, revoked)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RevokeUnauthorizedExclusiveGroupsForSubsite with nil groupIDs reconciles all unauthorized distributable exclusive groups", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`AND g.subsite_distributable = TRUE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_group_configs`)).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`AND u.role <> 'admin'`)).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(503)))
		mock.ExpectCommit()

		revoked, err := repo.RevokeUnauthorizedExclusiveGroupsForSubsite(context.Background(), 7, nil)
		require.NoError(t, err)
		require.Equal(t, []int64{503}, revoked)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RevokeUnauthorizedExclusiveGroupOnSubsites preserves non-distributable exclusive groups and cleans up distributable ones", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		// Non-distributable exclusive group -> early return without touching platform-assigned grants
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT is_exclusive, subsite_distributable FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(77)).
			WillReturnRows(sqlmock.NewRows([]string{"is_exclusive", "subsite_distributable"}).AddRow(true, false))
		mock.ExpectCommit()

		revokedNonDist, err := repo.RevokeUnauthorizedExclusiveGroupOnSubsites(context.Background(), 77)
		require.NoError(t, err)
		require.Nil(t, revokedNonDist)

		// Distributable exclusive group -> revokes configs and all non-admin subsite members regardless of restrict_public_groups
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT is_exclusive, subsite_distributable FROM groups WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(88)).
			WillReturnRows(sqlmock.NewRows([]string{"is_exclusive", "subsite_distributable"}).AddRow(true, true))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_group_configs sgc`)).
			WithArgs(int64(88)).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectQuery(regexp.QuoteMeta(`AND u.role <> 'admin'`)).
			WithArgs(int64(88)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(601)).AddRow(int64(602)))
		mock.ExpectCommit()

		revoked, err := repo.RevokeUnauthorizedExclusiveGroupOnSubsites(context.Background(), 88)
		require.NoError(t, err)
		require.Equal(t, []int64{601, 602}, revoked)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_CumulativeRatioAtomicReversal(t *testing.T) {
	// Two 25% refunds on a 100 order with 8 spread:
	// First at cumulativeRatio=0.25 -> 2.00; second at cumulativeRatio=0.50 seeing live 6.00 unreversed + 2.00 prior -> 2.00 (total 4.00, not 4.67).
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)

	// Refund #2 runs after Refund #1 already reversed 2.00 out of 8.00 spread on order 99.
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`)).
		WithArgs(service.SubsiteLedgerSourceRefundReversal, "ref-cum-2").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, spread_amount::text, reversed_amount::text`)).
		WithArgs(int64(7), int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "spread_amount", "reversed_amount"}).
			AddRow(int64(501), service.SubsiteLedgerStatusFrozen, "8.00000000", "2.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(reversed_amount), 0)::text`)).
		WithArgs(int64(7), int64(88), int64(99), service.SubsiteLedgerSourceRefundReversal).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("2.00000000"))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(int64(7), service.SubsiteLedgerSourceRefundReversal, "ref-cum-2", int64(88), int64(99), "-2.00000000", "2.00000000", service.SubsiteLedgerStatusReversed, "order #99").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(602)))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`)).
		WithArgs("4.00000000", service.SubsiteLedgerStatusFrozen, int64(501)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("6.00000000", "0.00000000", "0.00000000"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
		WithArgs("4.00000000", "0.00000000", "0.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	reversed, err := repo.ReverseCommissionForUserOrderByCumulativeRatioAtomic(
		context.Background(), 7, 88, 99, decimal.RequireFromString("0.5"), decimal.NewFromInt(25), time.Time{}, "ref-cum-2", "order #99",
	)
	require.NoError(t, err)
	require.True(t, reversed.Equal(decimal.NewFromInt(2)), "cumulative 50% after prior 2.00 must reverse 2.00, not 2.67")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_DebtOffsetOnReversalAndCodeRevocation(t *testing.T) {
	t.Run("reverse commission clears existing debt against remaining available", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceRefundReversal, "rev-debt-1", int64(88), int64(99), "-1.00000000", "1.00000000", service.SubsiteLedgerStatusReversed, "test").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(500)))
		// Frozen rows: none
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, spread_amount::text, reversed_amount::text`)).
			WithArgs(int64(7), int64(88)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}))
		// Thawed rows: 1.00000000
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, spread_amount::text, reversed_amount::text`)).
			WithArgs(int64(7), int64(88)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "spread_amount", "reversed_amount"}).AddRow(int64(501), "1.00000000", "0.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`)).
			WithArgs("1.00000000", int64(501)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("0.00000000", "10.00000000", "2.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
			WithArgs("0.00000000", "7.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		reversed, err := repo.ReverseCommissionForUserOrderAtomic(context.Background(), 7, 88, 99, decimal.NewFromInt(1), time.Time{}, "rev-debt-1", "test")
		require.NoError(t, err)
		require.True(t, reversed.Equal(decimal.NewFromInt(1)))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("revoke unused code clears remaining debt against available", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value::text, COALESCE(source_ref, '') FROM redeem_codes`)).
			WithArgs(int64(66), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"value", "source_ref"}).AddRow("2.00000000", "subsite:7:fund:commission:issue-66"))
		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM redeem_codes WHERE id = $1 AND subsite_id = $2 AND type = 'balance' AND status = 'unused'`)).
			WithArgs(int64(66), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT available_commission::text, total_withdrawn::text, debt_balance::text`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"avail", "withdrawn", "debt"}).AddRow("10.00000000", "5.00000000", "7.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
			WithArgs("5.00000000", "3.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		refunded, err := repo.RevokeUnusedSubsiteRedeemCodeAtomic(context.Background(), 7, 100, 66, "commission", "revoke-66")
		require.NoError(t, err)
		require.True(t, refunded.Equal(decimal.NewFromInt(2)))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_DeleteOwnerDomainAtomicAndDistributionRevoke(t *testing.T) {
	t.Run("DeleteOwnerDomainAtomic blocks concurrently disabled domain", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM subsite_domains`)).
			WithArgs(int64(12), int64(3), service.SubsiteDomainStatusDisabled, service.SubsiteDomainStatusRevoked).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM subsite_domains WHERE id = $1 AND subsite_id = $2`)).
			WithArgs(int64(12), int64(3)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.SubsiteDomainStatusDisabled))

		err = repo.DeleteOwnerDomainAtomic(context.Background(), 3, 12)
		require.ErrorIs(t, err, service.ErrSubsiteDomainDisabledCannotDelete)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpdateGroupSubsiteDistributionWithRevoke disables subscription group and revokes owner grants", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_distributable, COALESCE(subscription_type, '')`)).
			WithArgs(int64(51)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_distributable", "subscription_type"}).AddRow(true, service.SubscriptionTypeSubscription))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE groups`)).
			WithArgs(false, (*float64)(nil), int64(51)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`DELETE FROM user_allowed_groups uag`)).
			WithArgs(int64(51)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(701)).AddRow(int64(702)))
		mock.ExpectCommit()

		revoked, err := repo.UpdateGroupSubsiteDistributionWithRevoke(context.Background(), 51, false, nil)
		require.NoError(t, err)
		require.Equal(t, []int64{701, 702}, revoked)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_UpdateSubsiteAdminConfig_UpdatesSiteName(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewSubsiteRepository(db)

	now := time.Now().UTC()
	newName := "Updated Subsite"
	mode := service.SubsiteRebateModeHybrid
	autoApprove := true

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsites SET updated_at = NOW(), site_name = $1, rebate_mode = $2, auto_approve_domains = $3 WHERE id = $4`)).
		WithArgs(newName, mode, autoApprove, int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsites s`)).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "owner_user_id", "email", "username", "status",
			"site_name", "site_subtitle", "logo_url", "contact_url", "footer_text",
			"model_plaza_description", "show_main_announcements", "show_self_operated_monitor", "show_rate_change_hints", "usage_ranking_public_enabled",
			"api_key_platform_order", "channel_status_group_order", "default_smart_routing_enabled",
			"auto_approve_domains", "allow_online_balance_clawback",
			"rebate_mode", "main_site_aff_policy", "invite_rebate_enabled", "invite_rebate_rate_percent",
			"max_markup_ratio", "commission_freeze_days",
			"daily_transfer_limit", "group_auto_sync_rule", "admin_note",
			"approved_at", "approved_by", "suspended_at", "closed_at",
			"created_at", "updated_at",
		}).AddRow(
			int64(9), int64(42), "owner@example.test", "owner42", service.SubsiteStatusActive,
			newName, "", "", "", "", "",
			true, true, true, false, []byte(`[]`), []byte(`[]`), false, autoApprove, false,
			mode, service.SubsiteMainSiteAffPolicyKeepMainSite, true, nil, 3.0, 7,
			1000.0, []byte(`{}`), "",
			nil, nil, nil, nil,
			now, now,
		))

	updated, err := repo.UpdateSubsiteAdminConfig(context.Background(), 9, service.SubsiteAdminConfigUpdateInput{
		SiteName:           &newName,
		RebateMode:         &mode,
		AutoApproveDomains: &autoApprove,
	})
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, newName, updated.SiteName)
	require.Equal(t, mode, updated.RebateMode)
	require.True(t, updated.AutoApproveDomains)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_SelfApply_DualThresholdDebitAndRefundIdempotency(t *testing.T) {
	now := time.Now().UTC()
	appCols := []string{
		"id", "user_id", "email", "username", "site_name", "apply_reason", "status", "qualification_type",
		"threshold_snapshot", "total_recharged_snapshot", "fee_amount", "fee_paid_at", "fee_ref_id",
		"fee_refunded_at", "refund_ref_id", "subsite_id", "reviewed_by", "reviewed_at", "review_note",
		"created_at", "updated_at",
	}

	t.Run("cumulative_recharge >= threshold waives fee without debiting balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
				AddRow(int64(10), service.StatusActive, nil, "5.00000000", "0.00000000", "1000.00000000", false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(10)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_applications`)).
			WithArgs(int64(10), "VIP站", "高并发接入", service.SubsiteApplicationStatusPending, service.SubsiteQualificationCumulativeRecharge,
				"1000.00000000", "1000.00000000", "0.00000000", nil, nil).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(71)))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_applications a`)).
			WithArgs(int64(71)).
			WillReturnRows(sqlmock.NewRows(appCols).AddRow(
				int64(71), int64(10), "vip@example.test", "vip", "VIP站", "高并发接入",
				service.SubsiteApplicationStatusPending, service.SubsiteQualificationCumulativeRecharge,
				1000.0, 1000.0, 0.0, nil, "", nil, "", nil, nil, nil, "", now, now,
			))
		mock.ExpectCommit()

		app, err := repo.CreateSubsiteApplicationAtomic(context.Background(), service.SubmitSubsiteApplicationAtomicInput{
			UserID:            10,
			SiteName:          "VIP站",
			ApplyReason:       "高并发接入",
			MinTotalRecharged: decimal.NewFromInt(1000),
			BalanceFee:        decimal.NewFromInt(188),
			FeeRefID:          "subsite-app-fee:10:abc",
		})
		require.NoError(t, err)
		require.Equal(t, service.SubsiteQualificationCumulativeRecharge, app.QualificationType)
		require.Equal(t, 0.0, app.FeeAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("total_recharged < threshold atomically debits spendable balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
				AddRow(int64(11), service.StatusActive, nil, "300.00000000", "50.00000000", "250.00000000", false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL AND balance_disabled = FALSE AND balance >= $1`)).
			WithArgs("188.00000000", int64(11)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_applications`)).
			WithArgs(int64(11), "Fee站", "推广分站", service.SubsiteApplicationStatusPending, service.SubsiteQualificationBalanceFee,
				"1000.00000000", "250.00000000", "188.00000000", sqlmock.AnyArg(), "subsite-app-fee:11:xyz").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(72)))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_applications a`)).
			WithArgs(int64(72)).
			WillReturnRows(sqlmock.NewRows(appCols).AddRow(
				int64(72), int64(11), "fee@example.test", "fee", "Fee站", "推广分站",
				service.SubsiteApplicationStatusPending, service.SubsiteQualificationBalanceFee,
				1000.0, 250.0, 188.0, &now, "subsite-app-fee:11:xyz", nil, "", nil, nil, nil, "", now, now,
			))
		mock.ExpectCommit()

		app, err := repo.CreateSubsiteApplicationAtomic(context.Background(), service.SubmitSubsiteApplicationAtomicInput{
			UserID:            11,
			SiteName:          "Fee站",
			ApplyReason:       "推广分站",
			MinTotalRecharged: decimal.NewFromInt(1000),
			BalanceFee:        decimal.NewFromInt(188),
			FeeRefID:          "subsite-app-fee:11:xyz",
		})
		require.NoError(t, err)
		require.Equal(t, service.SubsiteQualificationBalanceFee, app.QualificationType)
		require.InDelta(t, 188.0, app.FeeAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("insufficient spendable balance fails closed without overdraft", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(12)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
				AddRow(int64(12), service.StatusActive, nil, "150.00000000", "50.00000000", "0.00000000", false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(12)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(12)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectRollback()

		_, err = repo.CreateSubsiteApplicationAtomic(context.Background(), service.SubmitSubsiteApplicationAtomicInput{
			UserID:            12,
			SiteName:          "Poor",
			ApplyReason:       "Need",
			MinTotalRecharged: decimal.NewFromInt(1000),
			BalanceFee:        decimal.NewFromInt(188),
			FeeRefID:          "subsite-app-fee:12:xyz",
		})
		require.ErrorIs(t, err, service.ErrSubsiteInsufficientBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("max fee exceeded rejects with ErrSubsiteApplyTermsChanged before debiting", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(14)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
			WithArgs(int64(14)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
				AddRow(int64(14), service.StatusActive, nil, "500.00000000", "0.00000000", "900.00000000", false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(14)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		zeroMax := decimal.Zero
		_, err = repo.CreateSubsiteApplicationAtomic(context.Background(), service.SubmitSubsiteApplicationAtomicInput{
			UserID:            14,
			SiteName:          "FeeRaised",
			ApplyReason:       "Expected free",
			MinTotalRecharged: decimal.NewFromInt(1000),
			BalanceFee:        decimal.NewFromInt(188),
			MaxFeeAmount:      &zeroMax,
			FeeRefID:          "subsite-app-fee:14:xyz",
		})
		require.ErrorIs(t, err, service.ErrSubsiteApplyTermsChanged)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unique index conflict maps to ErrSubsiteApplicationPending and rolls back fee debit", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(13)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
			WithArgs(int64(13)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
				AddRow(int64(13), service.StatusActive, nil, "500.00000000", "0.00000000", "100.00000000", false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(13)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(13)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(13)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL AND balance_disabled = FALSE AND balance >= $1`)).
			WithArgs("188.00000000", int64(13)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_applications`)).
			WillReturnError(&pq.Error{Code: "23505"})
		mock.ExpectRollback()

		_, err = repo.CreateSubsiteApplicationAtomic(context.Background(), service.SubmitSubsiteApplicationAtomicInput{
			UserID:            13,
			SiteName:          "Dup",
			ApplyReason:       "Dup",
			MinTotalRecharged: decimal.NewFromInt(1000),
			BalanceFee:        decimal.NewFromInt(188),
			FeeRefID:          "subsite-app-fee:13:dup",
		})
		require.ErrorIs(t, err, service.ErrSubsiteApplicationPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RejectOrCloseApplicationAtomic aligns users->subsite_applications lock order, refunds fee once, and rejects repeat", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		// 1. Unlocked user_id lookup (must NOT contain FOR UPDATE).
		mock.ExpectQuery(`^SELECT user_id FROM subsite_applications WHERE id = \$1$`).
			WithArgs(int64(72)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(11)))
		// 2. Lock users BEFORE locking subsite_applications FOR UPDATE.
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)))
		// 3. Lock subsite_applications FOR UPDATE.
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id, status, fee_amount::text, fee_refunded_at FROM subsite_applications WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(72)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "status", "fee_amount", "fee_refunded_at"}).
				AddRow(int64(11), service.SubsiteApplicationStatusPending, "188.00000000", nil))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_applications`)).
			WithArgs(int64(72), service.SubsiteApplicationStatusRejected, "subsite-app-refund:72", int64(1), "资料不符合").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users`)).
			WithArgs("188.00000000", int64(11)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_applications a`)).
			WithArgs(int64(72)).
			WillReturnRows(sqlmock.NewRows(appCols).AddRow(
				int64(72), int64(11), "fee@example.test", "fee", "Fee站", "推广分站",
				service.SubsiteApplicationStatusRejected, service.SubsiteQualificationBalanceFee,
				1000.0, 250.0, 188.0, &now, "subsite-app-fee:11:xyz", &now, "subsite-app-refund:72",
				nil, int64(1), &now, "资料不符合", now, now,
			))
		mock.ExpectCommit()

		app, refunded, err := repo.RejectOrCloseApplicationAtomic(context.Background(), 72, 1, service.SubsiteApplicationStatusRejected, "资料不符合", "subsite-app-refund:72")
		require.NoError(t, err)
		require.True(t, refunded.Equal(decimal.NewFromInt(188)))
		require.Equal(t, service.SubsiteApplicationStatusRejected, app.Status)
		require.NotNil(t, app.FeeRefundedAt)

		// Second attempt sees status != pending and returns ErrSubsiteApplicationNotPending without mutating users.
		mock.ExpectBegin()
		mock.ExpectQuery(`^SELECT user_id FROM subsite_applications WHERE id = \$1$`).
			WithArgs(int64(72)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(11)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id, status, fee_amount::text, fee_refunded_at FROM subsite_applications WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(72)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "status", "fee_amount", "fee_refunded_at"}).
				AddRow(int64(11), service.SubsiteApplicationStatusRejected, "188.00000000", &now))
		mock.ExpectRollback()

		_, refunded2, err := repo.RejectOrCloseApplicationAtomic(context.Background(), 72, 1, service.SubsiteApplicationStatusClosed, "重复关闭", "subsite-app-refund:72")
		require.ErrorIs(t, err, service.ErrSubsiteApplicationNotPending)
		require.True(t, refunded2.IsZero())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ApproveApplicationAtomic aligns users->subsite_applications->subsites lock order and rejects disabled user", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo := NewSubsiteRepository(db)

		// 1. Disabled user locks L1 subsites -> subsite teams->team_members -> L6 users (matching UpdateSubsiteStatus)
		// and is rejected with ErrUserNotActive before locking subsite_applications.
		mock.ExpectBegin()
		mock.ExpectQuery(`^SELECT user_id FROM subsite_applications WHERE id = \$1$`).
			WithArgs(int64(73)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(15)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(15)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(15)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(15)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(15)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(15), service.StatusDisabled))
		mock.ExpectRollback()

		_, _, err = repo.ApproveApplicationAtomic(context.Background(), 73, 1, "disabled check", nil)
		require.ErrorIs(t, err, service.ErrUserNotActive)
		require.NoError(t, mock.ExpectationsWereMet())

		// 2. Active user follows strict lock order: unlocked lookup -> subsites FOR UPDATE -> teams FOR UPDATE -> team_members FOR UPDATE -> users FOR UPDATE -> subsite_applications FOR UPDATE.
		mock.ExpectBegin()
		mock.ExpectQuery(`^SELECT user_id FROM subsite_applications WHERE id = \$1$`).
			WithArgs(int64(74)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(16)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(16)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(16)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(16)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(16)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(16), service.StatusActive))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id, site_name, status FROM subsite_applications WHERE id = $1 FOR UPDATE`)).
			WithArgs(int64(74)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "site_name", "status"}).
				AddRow(int64(16), "Active Partner", service.SubsiteApplicationStatusPending))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsites`)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(201), now, now))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(201)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO subsite_payout_accounts.*FROM user_payout_accounts upa.*ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(201), int64(16)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM teams WHERE owner_user_id = $1 AND subsite_id IS NOT NULL AND deleted_at IS NULL LIMIT 1 FOR UPDATE`)).
			WithArgs(int64(16)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_members tm`)).
			WithArgs(int64(16)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE api_keys k`)).
			WithArgs(int64(16)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE team_invitations ti`)).
			WithArgs(int64(16)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)UPDATE users u\s+SET subsite_id = NULL, updated_at = NOW\(\).*RETURNING prev\.subsite_id`).
			WithArgs(int64(16)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_applications`)).
			WithArgs(int64(74), service.SubsiteApplicationStatusApproved, int64(201), int64(1), "welcome").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_applications a`)).
			WithArgs(int64(74)).
			WillReturnRows(sqlmock.NewRows(appCols).AddRow(
				int64(74), int64(16), "active@example.test", "active16", "Active Partner", "Growth plan",
				service.SubsiteApplicationStatusApproved, service.SubsiteQualificationCumulativeRecharge,
				1000.0, 1500.0, 0.0, nil, "", nil, "", int64(201), int64(1), &now, "welcome", now, now,
			))
		mock.ExpectCommit()

		approvedApp, createdSub, err := repo.ApproveApplicationAtomic(context.Background(), 74, 1, "welcome", nil)
		require.NoError(t, err)
		require.Equal(t, service.SubsiteApplicationStatusApproved, approvedApp.Status)
		require.Equal(t, int64(201), createdSub.ID)
		require.Equal(t, service.SubsiteStatusActive, createdSub.Status)
		require.Equal(t, service.SubsiteRebateModeHybrid, createdSub.RebateMode)
		require.True(t, createdSub.AutoApproveDomains)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CreateSubsite rejects user with pending application", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT t\.id\s+FROM teams t.*ORDER BY t\.id ASC\s+FOR UPDATE`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(`(?s)SELECT tm\.id\s+FROM team_members tm.*FOR UPDATE`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(72)))
		mock.ExpectRollback()

		err = repo.CreateSubsite(context.Background(), &service.Subsite{OwnerUserID: 11, SiteName: "Direct"})
		require.ErrorIs(t, err, service.ErrSubsiteApplicationPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListDistributableGroups and ListAllGroupsForSubsiteAdmin preserve discounted wholesale floor rates", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectQuery(`FROM groups`).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "description", "platform", "status", "subscription_type",
				"rate_multiplier", "subsite_distributable", "is_exclusive", "subsite_min_rate_multiplier",
				"allow_image_generation", "allow_batch_image_generation", "image_rate_independent", "image_rate_multiplier",
				"image_price_1k", "image_price_2k", "image_price_4k",
			}).AddRow(int64(10), "Discount Pool", "", "anthropic", "active", "standard", 0.30, true, false, 0.24, false, false, false, 1.0, nil, nil, nil).
				AddRow(int64(11), "Low Rate Pool", "", "openai", "active", "standard", 0.02, true, false, 0.016, true, false, true, 1.5, 0.04, 0.08, 0.16))

		distGroups, err := repo.ListDistributableGroups(context.Background())
		require.NoError(t, err)
		require.Len(t, distGroups, 2)
		require.InDelta(t, 0.24, distGroups[0].FloorRateMultiplier, 1e-9)
		require.InDelta(t, 0.016, distGroups[1].FloorRateMultiplier, 1e-9)
		require.True(t, distGroups[1].AllowImageGeneration)
		require.True(t, distGroups[1].ImageRateIndependent)
		require.InDelta(t, 1.5, distGroups[1].ImageRateMultiplier, 1e-9)
		require.NotNil(t, distGroups[1].ImagePrice1K)
		require.InDelta(t, 0.04, *distGroups[1].ImagePrice1K, 1e-9)

		mock.ExpectQuery(`FROM groups g`).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "description", "platform", "status", "subscription_type",
				"rate_multiplier", "subsite_distributable", "is_exclusive", "subsite_min_rate_multiplier",
				"allow_image_generation", "allow_batch_image_generation", "image_rate_independent", "image_rate_multiplier",
				"image_price_1k", "image_price_2k", "image_price_4k", "active_subsites_count",
			}).AddRow(int64(10), "Discount Pool", "", "anthropic", "active", "standard", 0.30, true, false, 0.24, false, false, false, 1.0, nil, nil, nil, int64(2)))

		adminGroups, err := repo.ListAllGroupsForSubsiteAdmin(context.Background())
		require.NoError(t, err)
		require.Len(t, adminGroups, 1)
		require.InDelta(t, 0.24, adminGroups[0].FloorRateMultiplier, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ActivateDomainIfNotDisabled rejects disabled/revoked and distinguishes missing rows", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		checkedAt := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

		// 1. Active/dns_verified domain activates atomically
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_domains`)).
			WithArgs(service.SubsiteCertStatusPendingCert, "", checkedAt, int64(301)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, repo.ActivateDomainIfNotDisabled(context.Background(), 301, service.SubsiteCertStatusPendingCert, "", checkedAt))

		// 2. Concurrently disabled domain returns ErrSubsiteDomainNotVerified without reactivating
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_domains`)).
			WithArgs(service.SubsiteCertStatusPendingCert, "", checkedAt, int64(302)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM subsite_domains WHERE id = $1`)).
			WithArgs(int64(302)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.SubsiteDomainStatusDisabled))
		err = repo.ActivateDomainIfNotDisabled(context.Background(), 302, service.SubsiteCertStatusPendingCert, "", checkedAt)
		require.ErrorIs(t, err, service.ErrSubsiteDomainNotVerified)

		// 3. Missing domain row returns ErrSubsiteDomainNotFound
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_domains`)).
			WithArgs(service.SubsiteCertStatusPendingCert, "", checkedAt, int64(303)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM subsite_domains WHERE id = $1`)).
			WithArgs(int64(303)).
			WillReturnError(sql.ErrNoRows)
		err = repo.ActivateDomainIfNotDisabled(context.Background(), 303, service.SubsiteCertStatusPendingCert, "", checkedAt)
		require.ErrorIs(t, err, service.ErrSubsiteDomainNotFound)

		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// M13: CreditFrozenCommissionAtomic persists funding_scope ('team' vs 'personal'),
// and personal refund spread queries (SumUserEarnedSpreadSince & cumulative-ratio
// reversal) strictly filter funding_scope = 'personal'.
func TestSubsiteRepo_FundingScopeIsolatesTeamCreditsFromPersonalRefunds(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	// 1. Team-funded commission writes funding_scope = 'team'.
	uid := int64(50)
	gid := int64(10)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT status FROM subsites WHERE id = $1 FOR SHARE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.SubsiteStatusActive))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
		WithArgs(
			int64(7), service.SubsiteLedgerSourceUsage, "req-team-1", &uid, &gid, (*int64)(nil),
			service.SubsiteCommissionFundingScopeTeam,
			"2.00000000", "1.00000000", "1.00000000",
			service.SubsiteLedgerStatusFrozen, sqlmock.AnyArg(), (*time.Time)(nil), "",
		).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, total_earned::text, debt_balance::text`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "earned", "debt"}).AddRow("0", "0", "0", "0"))
	mock.ExpectQuery(`(?s)SELECT EXISTS \(.*subsite_commission_ledger.*payment_orders`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets`)).
		WithArgs("1.00000000", "0.00000000", "1.00000000", "0.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT usage_subsite_hourly_hour_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly_invalidations \(subsite_id, bucket_start, tx_xid, updated_at\).*pg_current_xact_id\(\)`).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`RELEASE SAVEPOINT usage_subsite_hourly_hour_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	inserted, err := repo.CreditFrozenCommissionAtomic(ctx, service.SubsiteCommissionCreditInput{
		SubsiteID:    7,
		SourceType:   service.SubsiteLedgerSourceUsage,
		SourceRefID:  "req-team-1",
		UserID:       &uid,
		GroupID:      &gid,
		FundingScope: service.SubsiteCommissionFundingScopeTeam,
		BilledAmount: decimal.NewFromInt(2),
		PlatformCost: decimal.NewFromInt(1),
		SpreadAmount: decimal.NewFromInt(1),
		FreezeDays:   7,
	})
	require.NoError(t, err)
	require.True(t, inserted)

	// 2. SumUserEarnedSpreadSince must filter funding_scope = 'personal'.
	since := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger.*AND funding_scope = 'personal'`).
		WithArgs(int64(7), int64(50), since).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("3.50000000"))

	earned, err := repo.SumUserEarnedSpreadSince(ctx, 7, 50, since)
	require.NoError(t, err)
	require.Equal(t, "3.50000000", earned.StringFixed(8))

	// 3. Cumulative-ratio refund reversal also filters funding_scope = 'personal'.
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`)).
		WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-88:ratio").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE subsite_id = $1 AND user_id = $2 AND funding_scope = 'personal' AND source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool') AND spread_amount > 0 AND status IN ('frozen', 'thawed') AND spread_amount > reversed_amount AND created_at >= $3`)).
		WithArgs(int64(7), int64(50), since).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "spread_amount", "reversed_amount"}))
	mock.ExpectRollback()

	rev, err := repo.ReverseCommissionForUserOrderByCumulativeRatioAtomic(ctx, 7, 50, 88, decimal.NewFromFloat(0.5), decimal.NewFromInt(20), since, "refund:ord-88:ratio", "ratio refund")
	require.NoError(t, err)
	require.True(t, rev.IsZero())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_GetSubsiteTicketDetail_LoadsAttachmentsAndImageOnly(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	mock.ExpectQuery(regexp.QuoteMeta(`FROM support_tickets t`)).
		WithArgs(int64(77), int64(1), int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "subsite_id", "subject", "contact", "category", "priority", "status",
			"assignee_id", "user_name", "user_email", "created_at", "updated_at", "last_message_at",
			"last_message_preview", "last_message_id",
		}).AddRow(int64(77), int64(101), int64(1), "带图工单", "", "other", "normal", "open", nil, "user1", "u1@e.test", now, now, now, "[图片]", int64(88)))

	mock.ExpectQuery(regexp.QuoteMeta(`FROM support_ticket_messages m`)).
		WithArgs(int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "author_id", "author_role", "sender_name", "content", "event_data", "created_at"}).
			AddRow(int64(88), int64(101), "user", "user1", service.TicketImageOnlyContent, []byte(`{"has_attachments":true,"image_only":true}`), now))

	mock.ExpectQuery(regexp.QuoteMeta(`FROM support_ticket_attachments`)).
		WithArgs(int64(77), pq.Array([]int64{88})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_id", "message_id", "file_name", "content_type", "size_bytes", "width", "height", "created_at"}).
			AddRow(int64(501), int64(77), int64(88), "screen.png", "image/png", 1024, 320, 200, now))

	detail, err := repo.GetSubsiteTicketDetail(context.Background(), 1, 10, 77)
	require.NoError(t, err)
	require.Len(t, detail.Messages, 1)
	require.True(t, detail.Messages[0].ImageOnly)
	require.Len(t, detail.Messages[0].Attachments, 1)
	require.Equal(t, int64(501), detail.Messages[0].Attachments[0].ID)
	require.Equal(t, "screen.png", detail.Messages[0].Attachments[0].FileName)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_GetSubsiteTicketAttachment_EnforcesSubsiteIsolation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	attRepo, ok := NewSubsiteRepository(db).(service.SubsiteTicketAttachmentRepository)
	require.True(t, ok, "subsiteRepository must implement SubsiteTicketAttachmentRepository")
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	// Same-subsite read succeeds
	mock.ExpectQuery(`(?s)FROM support_ticket_attachments a.*JOIN support_tickets t.*AND t\.subsite_id = \$3`).
		WithArgs(int64(501), int64(77), int64(1), int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ticket_id", "message_id", "file_name", "content_type", "size_bytes", "width", "height", "created_at", "data",
		}).AddRow(int64(501), int64(77), int64(88), "screen.png", "image/png", 4, 1, 1, now, []byte("PNG!")))

	got, err := attRepo.GetSubsiteTicketAttachment(context.Background(), 1, 10, 77, 501)
	require.NoError(t, err)
	require.Equal(t, int64(501), got.ID)
	require.Equal(t, []byte("PNG!"), got.Data)

	// Cross-subsite read returns ErrTicketAttachmentNotFound
	mock.ExpectQuery(`(?s)FROM support_ticket_attachments a.*JOIN support_tickets t.*AND t\.subsite_id = \$3`).
		WithArgs(int64(501), int64(77), int64(2), int64(20)).
		WillReturnError(sql.ErrNoRows)

	_, err = attRepo.GetSubsiteTicketAttachment(context.Background(), 2, 20, 77, 501)
	require.ErrorIs(t, err, service.ErrTicketAttachmentNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ReplySubsiteTicketWithAttachments_RollsBackOnUnauthorizedAttachmentIDOR(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	attRepo, ok := NewSubsiteRepository(db).(service.SubsiteTicketAttachmentRepository)
	require.True(t, ok)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT t\.user_id, t\.status.*FROM support_tickets t.*FOR UPDATE OF t`).
		WithArgs(int64(77), int64(2), int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "status"}).AddRow(int64(202), "open"))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_messages`)).
		WithArgs(int64(77), int64(20), "admin", "reply with stolen att", `{"has_attachments":true}`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(99), now))
	// Attachment belongs to another uploader -> 0 rows updated -> must fail and roll back tx
	mock.ExpectExec(`(?s)UPDATE support_ticket_attachments.*SET ticket_id = \$1, message_id = \$2.*WHERE id = ANY\(\$3\).*AND uploader_id = \$4.*AND message_id IS NULL.*AND ticket_id IS NULL`).
		WithArgs(int64(77), int64(99), pq.Array([]int64{501}), int64(20)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	_, err = attRepo.ReplySubsiteTicketWithAttachments(context.Background(), 2, 20, 77, "reply with stolen att", []int64{501}, false)
	require.ErrorIs(t, err, service.ErrTicketAttachmentInvalid)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_CreateSubsiteOwnerTicketWithAttachments_RollsBackOnIDOR(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	attRepo, ok := NewSubsiteRepository(db).(service.SubsiteTicketAttachmentRepository)
	require.True(t, ok)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO support_ticket_user_locks`)).
		WithArgs(int64(20)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id FROM support_ticket_user_locks WHERE user_id = $1 FOR UPDATE`)).
		WithArgs(int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(20)))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets WHERE user_id = \$1`).
		WithArgs(int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_rate_limits`)).
		WithArgs(int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_tickets`)).
		WithArgs(int64(20), int64(2), "subject", "normal", sqlmock.AnyArg(), service.TicketImageOnlyContent).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_messages`)).
		WithArgs(int64(88), int64(20), service.TicketImageOnlyContent, `{"has_attachments":true,"image_only":true}`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(199)))
	mock.ExpectExec(`(?s)UPDATE support_ticket_attachments.*SET ticket_id = \$1, message_id = \$2.*WHERE id = ANY\(\$3\).*AND uploader_id = \$4.*AND message_id IS NULL.*AND ticket_id IS NULL`).
		WithArgs(int64(88), int64(199), pq.Array([]int64{701}), int64(20)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	_, err = attRepo.CreateSubsiteOwnerTicketWithAttachments(context.Background(), 2, 20, "subject", service.TicketImageOnlyContent, "normal", []int64{701}, true)
	require.ErrorIs(t, err, service.ErrTicketAttachmentInvalid)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_UploadAndDeletePendingSubsiteTicketAttachment(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	attRepo, ok := NewSubsiteRepository(db).(service.SubsiteTicketAttachmentRepository)
	require.True(t, ok)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	// 1) Successful upload (cleanup runs before tx so quota rejection cannot roll it back)
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM support_ticket_attachments`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_rate_limits`)).
		WithArgs(int64(10), "write", 60).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_ticket_attachments.*created_at >= clock_timestamp\(\) - INTERVAL '24 hours'`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_attachments`)).
		WithArgs(int64(10), "shot.png", "image/png", 4, 2, 2, "abc", []byte("PNG!")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(601), now))
	mock.ExpectCommit()

	att, err := attRepo.UploadSubsiteTicketAttachment(context.Background(), 1, 10, service.TicketAttachmentRecord{
		FileName: "shot.png", ContentType: "image/png", SizeBytes: 4, Width: 2, Height: 2, SHA256: "abc", Data: []byte("PNG!"),
	})
	require.NoError(t, err)
	require.Equal(t, int64(601), att.ID)

	// 2) Pending quota exceeded (>= 30) returns ErrTicketRateLimit and rolls back without undoing cleanup
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM support_ticket_attachments`)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO support_ticket_rate_limits`)).
		WithArgs(int64(10), "write", 60).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_ticket_attachments.*created_at >= clock_timestamp\(\) - INTERVAL '24 hours'`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(service.TicketMaxPendingAttachmentsPerUser))
	mock.ExpectRollback()

	_, err = attRepo.UploadSubsiteTicketAttachment(context.Background(), 1, 10, service.TicketAttachmentRecord{
		FileName: "shot2.png", ContentType: "image/png", SizeBytes: 4, Width: 2, Height: 2, SHA256: "def", Data: []byte("PNG!"),
	})
	require.ErrorIs(t, err, service.ErrTicketRateLimit)

	// 3) Delete pending attachment scopes strictly by uploader_id and unbound state
	mock.ExpectExec(`(?s)DELETE FROM support_ticket_attachments.*WHERE id = \$1 AND uploader_id = \$2 AND message_id IS NULL AND ticket_id IS NULL`).
		WithArgs(int64(601), int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, attRepo.DeletePendingSubsiteTicketAttachment(context.Background(), 1, 10, 601))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ReverseTeamInjectedCommissionForUserOrderAtomic(t *testing.T) {
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("no_team_injection_skips_reversal", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`)).
			WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-91:team-injected").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM team_wallet_ledger l.*INNER JOIN teams t ON t\.id = l\.team_id`).
			WithArgs(int64(50), int64(7), since).
			WillReturnRows(sqlmock.NewRows([]string{"team_id", "net_injected", "earliest_deposit"}))
		mock.ExpectRollback()

		rev, err := repo.ReverseTeamInjectedCommissionForUserOrderAtomic(
			context.Background(), 7, 50, 91, decimal.NewFromInt(1), decimal.NewFromInt(100), since, "refund:ord-91:team-injected", "team injected refund", true,
		)
		require.NoError(t, err)
		require.True(t, rev.IsZero())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("reverses_team_scope_commission_bounded_by_net_injection", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		depositAt := since.Add(time.Minute)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`)).
			WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-92:team-injected").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM team_wallet_ledger l.*INNER JOIN teams t ON t\.id = l\.team_id`).
			WithArgs(int64(50), int64(7), since).
			WillReturnRows(sqlmock.NewRows([]string{"team_id", "net_injected", "earliest_deposit"}).AddRow(int64(55), "30.00000000", depositAt))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger l.*l\.funding_scope = 'team'.*unnest\(\$2::bigint\[\], \$3::timestamptz\[\]\).*l\.note = \('team:' \|\| ti\.team_id::text\).*FROM usage_logs ul.*FOR UPDATE`).
			WithArgs(int64(7), pq.Array([]int64{55}), pq.Array([]time.Time{depositAt})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "spread_amount", "reversed_amount"}).
				AddRow(int64(701), service.SubsiteLedgerStatusFrozen, "40.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(CASE WHEN created_at >= \$5 THEN reversed_amount ELSE 0 END\), 0\)::text,.*COALESCE\(SUM\(CASE WHEN \$4 > 0 AND order_id = \$4 THEN reversed_amount ELSE 0 END\), 0\)::text.*FROM subsite_commission_ledger.*funding_scope = 'team'`).
			WithArgs(int64(7), int64(50), service.SubsiteLedgerSourceRefundReversal, int64(92), since.UTC()).
			WillReturnRows(sqlmock.NewRows([]string{"total", "order"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceRefundReversal, "refund:ord-92:team-injected", int64(50), int64(92), service.SubsiteCommissionFundingScopeTeam, "-30.00000000", "30.00000000", service.SubsiteLedgerStatusReversed, "team injected refund").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`)).
			WithArgs("30.00000000", service.SubsiteLedgerStatusFrozen, int64(701)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("40.00000000", "0.00000000", "0.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
			WithArgs("10.00000000", "0.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		rev, err := repo.ReverseTeamInjectedCommissionForUserOrderAtomic(
			context.Background(), 7, 50, 92, decimal.NewFromInt(1), decimal.NewFromInt(100), since, "refund:ord-92:team-injected", "team injected refund", true,
		)
		require.NoError(t, err)
		require.Equal(t, "30.00000000", rev.StringFixed(8))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("replay_subtracts_persisted_personal_reversal_from_refund_cap", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)

		// When personal reversal already consumed the full $40 refund cap, replaying the
		// suffixed ":team" ref must return 0 without reversing any team commission.
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`)).
			WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-93:team").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(reversed_amount\), 0\)::text.*FROM subsite_commission_ledger.*WHERE source_type = \$1 AND source_ref_id = \$2`).
			WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-93").
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("40.00000000"))
		mock.ExpectRollback()

		rev, err := repo.ReverseTeamInjectedCommissionForUserOrderAtomic(
			context.Background(), 7, 50, 93, decimal.NewFromInt(1), decimal.NewFromInt(40), since, "refund:ord-93:team", "replay cap", true,
		)
		require.NoError(t, err)
		require.True(t, rev.IsZero())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("per_team_cutoffs_and_cross_order_principal_cap", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.MatchExpectationsInOrder(true)
		repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
		require.True(t, ok)
		depA := since.Add(1 * time.Hour)
		depB := since.Add(3 * time.Hour)

		// Total net injected across team 55 + 56 is 30.00; prior order already reversed 10.20;
		// new order (94) at 75% ratio would want min(29.8*0.75=22.35, 30*0.75=22.5), but
		// remainingPrincipal (30 - 10.2 = 19.8) caps reversal strictly at 19.80.
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_commission_ledger WHERE source_type = $1 AND source_ref_id = $2`)).
			WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-94:team").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(reversed_amount\), 0\)::text.*FROM subsite_commission_ledger.*WHERE source_type = \$1 AND source_ref_id = \$2`).
			WithArgs(service.SubsiteLedgerSourceRefundReversal, "refund:ord-94").
			WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM team_wallet_ledger l.*INNER JOIN teams t ON t\.id = l\.team_id`).
			WithArgs(int64(50), int64(7), since).
			WillReturnRows(sqlmock.NewRows([]string{"team_id", "net_injected", "earliest_deposit"}).
				AddRow(int64(55), "10.00000000", depA).
				AddRow(int64(56), "20.00000000", depB))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger l.*unnest\(\$2::bigint\[\], \$3::timestamptz\[\]\)`).
			WithArgs(int64(7), pq.Array([]int64{55, 56}), pq.Array([]time.Time{depA, depB})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "spread_amount", "reversed_amount"}).
				AddRow(int64(702), service.SubsiteLedgerStatusFrozen, "40.00000000", "10.20000000"))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(CASE WHEN created_at >= \$5 THEN reversed_amount ELSE 0 END\), 0\)::text,.*FROM subsite_commission_ledger.*funding_scope = 'team'`).
			WithArgs(int64(7), int64(50), service.SubsiteLedgerSourceRefundReversal, int64(94), since.UTC()).
			WillReturnRows(sqlmock.NewRows([]string{"total", "order"}).AddRow("10.20000000", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceRefundReversal, "refund:ord-94:team", int64(50), int64(94), service.SubsiteCommissionFundingScopeTeam, "-19.80000000", "19.80000000", service.SubsiteLedgerStatusReversed, "cross order cap").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(802)))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`)).
			WithArgs("30.00000000", service.SubsiteLedgerStatusFrozen, int64(702)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("29.80000000", "0.00000000", "0.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsite_wallets SET frozen_commission = $1, available_commission = $2, debt_balance = $3, updated_at = NOW() WHERE subsite_id = $4`)).
			WithArgs("10.00000000", "0.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		rev, err := repo.ReverseTeamInjectedCommissionForUserOrderAtomic(
			context.Background(), 7, 50, 94, decimal.RequireFromString("0.75"), decimal.NewFromInt(100), since, "refund:ord-94:team", "cross order cap", true,
		)
		require.NoError(t, err)
		require.Equal(t, "19.80000000", rev.StringFixed(8))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_ListSubsitePaymentOrders_FiltersAndCommissionReversal(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-24 * time.Hour)
	end := now.Add(time.Hour)
	uid := int64(42)
	longSearch := strings.Repeat("a", 150)
	cappedPattern := "%" + strings.Repeat("a", 128) + "%"

	cols := []string{
		"id", "subsite_id", "user_id", "user_email", "user_name",
		"out_trade_no", "order_type", "payment_type", "currency",
		"amount", "pay_amount", "fee_rate",
		"status", "refund_amount", "refund_reason", "refund_at",
		"force_refund", "refund_requested_at", "refund_request_reason", "refund_requested_by",
		"plan_id", "subscription_group_id", "subscription_days",
		"expires_at", "paid_at", "completed_at", "failed_at", "failed_reason", "created_at",
	}

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM payment_orders po JOIN users u ON u\.id = po\.user_id WHERE .*po\.status = \$2.*po\.payment_type = \$3.*po\.order_type = \$4.*po\.user_id = \$5.*po\.created_at >= \$6.*po\.created_at < \$7.*po\.out_trade_no ILIKE \$8`).
		WithArgs(int64(9), "PARTIALLY_REFUNDED", "alipay", "balance", uid, start, end, cappedPattern).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

	mock.ExpectQuery(`(?s)FROM payment_orders po\s+JOIN users u ON u\.id = po\.user_id\s+WHERE .*ORDER BY po\.created_at DESC, po\.id DESC`).
		WithArgs(int64(9), "PARTIALLY_REFUNDED", "alipay", "balance", uid, start, end, cappedPattern, 20, 0).
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			int64(501), int64(9), uid, "alice@sub.test", "Alice",
			"sub2_ord_501", "balance", "alipay", "CNY",
			100.0, 100.0, 0.0,
			"PARTIALLY_REFUNDED", 40.0, "partial", now,
			false, nil, nil, nil,
			nil, nil, nil,
			now.Add(time.Hour), now, now, nil, nil, now,
		))

	mock.ExpectQuery(`(?s)SELECT order_id, COALESCE\(SUM\(reversed_amount\), 0\)::double precision\s+FROM subsite_commission_ledger`).
		WithArgs(int64(9), service.SubsiteLedgerSourceRefundReversal, pq.Array([]int64{501})).
		WillReturnRows(sqlmock.NewRows([]string{"order_id", "reversed"}).AddRow(int64(501), 12.5))

	mock.ExpectQuery(`(?s)SELECT id, order_id, action, detail, created_at\s+FROM payment_audit_logs`).
		WithArgs(pq.Array([]string{"501"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail", "created_at"}).
			AddRow(int64(7001), "501", "REFUND_SUCCESS", `{"refundAmount":40}`, now))

	items, page, err := repo.ListSubsitePaymentOrders(ctx, 9, service.SubsiteOrderFilter{
		Status:           "partially_refunded",
		PaymentType:      "alipay",
		OrderType:        "balance",
		UserID:           &uid,
		StartTime:        &start,
		EndTime:          &end,
		Search:           longSearch,
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, items, 1)
	require.Equal(t, int64(501), items[0].ID)
	require.Equal(t, "Alice", items[0].UserName)
	require.InDelta(t, 40.0, items[0].RefundAmount, 1e-9)
	require.InDelta(t, 40.0, items[0].SettledRefundAmount, 1e-9)
	require.Equal(t, "approved", items[0].RefundDecision)
	require.InDelta(t, 12.5, items[0].SubsiteCommissionReversed, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ListSubsitePaymentOrders_KeysetCursorPagination(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()
	cursorAt := time.Date(2026, 12, 3, 12, 0, 0, 123456000, time.UTC)
	cursorID := int64(8100)
	olderAt := cursorAt.Add(-time.Minute)

	cols := []string{
		"id", "subsite_id", "user_id", "user_email", "user_name",
		"out_trade_no", "order_type", "payment_type", "currency",
		"amount", "pay_amount", "fee_rate",
		"status", "refund_amount", "refund_reason", "refund_at",
		"force_refund", "refund_requested_at", "refund_request_reason", "refund_requested_by",
		"plan_id", "subscription_group_id", "subscription_days",
		"expires_at", "paid_at", "completed_at", "failed_at", "failed_reason", "created_at",
	}

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM payment_orders po JOIN users u ON u\.id = po\.user_id WHERE .*po\.status = \$2`).
		WithArgs(int64(9), "COMPLETED").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(101)))

	mock.ExpectQuery(`(?s)FROM payment_orders po\s+JOIN users u ON u\.id = po\.user_id\s+WHERE .*AND \(po\.created_at, po\.id\) < \(\$3, \$4\)\s+ORDER BY po\.created_at DESC, po\.id DESC\s+LIMIT \$5 OFFSET \$6`).
		WithArgs(int64(9), "COMPLETED", cursorAt, cursorID, 100, 0).
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			int64(8099), int64(9), int64(42), "alice@sub.test", "Alice",
			"ord_8099", "balance", "stripe", "USD",
			20.0, 20.0, 0.0,
			"COMPLETED", 0.0, nil, nil,
			false, nil, nil, nil,
			nil, nil, nil,
			olderAt.Add(time.Hour), olderAt, olderAt, nil, nil, olderAt,
		))

	mock.ExpectQuery(`(?s)SELECT order_id, COALESCE\(SUM\(reversed_amount\), 0\)::double precision\s+FROM subsite_commission_ledger`).
		WithArgs(int64(9), service.SubsiteLedgerSourceRefundReversal, pq.Array([]int64{8099})).
		WillReturnRows(sqlmock.NewRows([]string{"order_id", "reversed"}))

	mock.ExpectQuery(`(?s)SELECT id, order_id, action, detail, created_at\s+FROM payment_audit_logs`).
		WithArgs(pq.Array([]string{"8099"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail", "created_at"}))

	items, page, err := repo.ListSubsitePaymentOrders(ctx, 9, service.SubsiteOrderFilter{
		Status:           "completed",
		BeforeCreatedAt:  &cursorAt,
		BeforeID:         &cursorID,
		PaginationParams: pagination.PaginationParams{Page: 3, PageSize: 100},
	})
	require.NoError(t, err)
	require.Equal(t, int64(101), page.Total)
	require.Len(t, items, 1)
	require.Equal(t, int64(8099), items[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_GetSubsitePaymentOrderByID_TenantIsolationAndDetails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("invalid ids return ErrSubsiteOrderNotFound without querying DB", func(t *testing.T) {
		got, err := repo.GetSubsitePaymentOrderByID(ctx, 0, 10, 501)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteOrderNotFound)

		got, err = repo.GetSubsitePaymentOrderByID(ctx, 9, 0, 501)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteOrderNotFound)

		got, err = repo.GetSubsitePaymentOrderByID(ctx, 9, 10, 0)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteOrderNotFound)
	})

	t.Run("foreign/admin/owner/missing order maps sql.ErrNoRows to ErrSubsiteOrderNotFound", func(t *testing.T) {
		mock.ExpectQuery(`(?s)FROM payment_orders po\s+JOIN users u ON u\.id = po\.user_id\s+WHERE po\.id = \$1\s+AND po\.subsite_id = \$2\s+AND u\.subsite_id = \$2\s+AND u\.role <> 'admin'\s+AND po\.user_id <> \$3`).
			WithArgs(int64(999), int64(9), int64(10)).
			WillReturnError(sql.ErrNoRows)

		got, err := repo.GetSubsitePaymentOrderByID(ctx, 9, 10, 999)
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteOrderNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("owned customer order populates balance, role, and commission reversed", func(t *testing.T) {
		cols := []string{
			"id", "subsite_id", "user_id", "user_email", "user_name",
			"out_trade_no", "order_type", "payment_type", "currency",
			"amount", "pay_amount", "fee_rate",
			"status", "refund_amount", "refund_reason", "refund_at",
			"force_refund", "refund_requested_at", "refund_request_reason", "refund_requested_by",
			"plan_id", "subscription_group_id", "subscription_days",
			"expires_at", "paid_at", "completed_at", "failed_at", "failed_reason", "created_at",
			"balance", "role",
		}
		mock.ExpectQuery(`(?s)FROM payment_orders po\s+JOIN users u ON u\.id = po\.user_id\s+WHERE po\.id = \$1\s+AND po\.subsite_id = \$2\s+AND u\.subsite_id = \$2\s+AND u\.role <> 'admin'\s+AND po\.user_id <> \$3`).
			WithArgs(int64(501), int64(9), int64(10)).
			WillReturnRows(sqlmock.NewRows(cols).AddRow(
				int64(501), int64(9), int64(42), "alice@sub.test", "Alice",
				"sub2_ord_501", "subscription", "stripe", "USD",
				50.0, 50.0, 0.0,
				"COMPLETED", 0.0, nil, nil,
				false, nil, nil, nil,
				int64(3), int64(7), 30,
				now.Add(time.Hour), now, now, nil, nil, now,
				77.25, "user",
			))
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(reversed_amount\), 0\)::double precision\s+FROM subsite_commission_ledger`).
			WithArgs(int64(9), service.SubsiteLedgerSourceRefundReversal, int64(501)).
			WillReturnRows(sqlmock.NewRows([]string{"reversed"}).AddRow(4.75))

		mock.ExpectQuery(`(?s)SELECT id, order_id, action, detail, created_at\s+FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"501"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail", "created_at"}).
				AddRow(int64(7002), "501", "REFUND_REJECTED", `{"reason":"not eligible"}`, now))

		got, err := repo.GetSubsitePaymentOrderByID(ctx, 9, 10, 501)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.NotNil(t, got.SubsiteID)
		require.Equal(t, int64(9), *got.SubsiteID)
		require.NotNil(t, got.UserBalance)
		require.InDelta(t, 77.25, *got.UserBalance, 1e-9)
		require.Equal(t, "user", got.UserRole)
		require.NotNil(t, got.PlanID)
		require.Equal(t, int64(3), *got.PlanID)
		require.NotNil(t, got.SubscriptionGroupID)
		require.Equal(t, int64(7), *got.SubscriptionGroupID)
		require.NotNil(t, got.SubscriptionDays)
		require.Equal(t, 30, *got.SubscriptionDays)
		require.InDelta(t, 4.75, got.SubsiteCommissionReversed, 1e-9)
		require.Equal(t, "rejected", got.RefundDecision)
		require.NotNil(t, got.RefundRejectedAt)
		require.NotNil(t, got.RefundRejectReason)
		require.Equal(t, "not eligible", *got.RefundRejectReason)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_GetSubsiteUserUnsettledPersonalSettlements(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	val, err := repo.GetSubsiteUserUnsettledPersonalSettlements(ctx, 0, 42)
	require.NoError(t, err)
	require.Zero(t, val)

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+JOIN users AS u ON u\.id = s\.user_id\s+WHERE s\.user_id = \$1\s+AND u\.subsite_id = \$2\s+AND s\.team_id IS NULL\s+AND s\.status IN \(0, 1, 2, 3\)`).
		WithArgs(int64(42), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(18.75))

	val, err = repo.GetSubsiteUserUnsettledPersonalSettlements(ctx, 9, 42)
	require.NoError(t, err)
	require.InDelta(t, 18.75, val, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheKey_GateOwnerSubsiteScope(t *testing.T) {
	key := usageStatsCacheKey{
		Filters: &usageFiltersFingerprint{
			UserSubsiteID: 77,
			UserID:        101,
		},
	}
	require.Equal(t, "s77", key.gateOwner())
	require.True(t, key.endUserScoped())

	keySubsiteWide := usageStatsCacheKey{
		Filters: &usageFiltersFingerprint{
			UserSubsiteID: 77,
		},
	}
	require.Equal(t, "s77", keySubsiteWide.gateOwner())
	require.True(t, keySubsiteWide.endUserScoped())
}

func TestSubsiteRepo_BalanceDebitSubtractsUnsettledPersonalSettlements(t *testing.T) {
	ctx := context.Background()

	t.Run("TransferFromOwnerToSubUserAtomic rejects when unsettled settlements exhaust owner balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
			WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id IN ($1, $2) AND deleted_at IS NULL ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(100), int64(900)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)).AddRow(int64(900)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(100), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubUserTransfer, "xfer:unsettled", int64(100), service.SubsiteCommissionFundingScopeBalance, "-10.00000000", service.SubsiteLedgerStatusSettled, "topup").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(702)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("100.00000000", "0.00000000", false))
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("95.00000000"))
		mock.ExpectRollback()

		err = repo.TransferFromOwnerToSubUserAtomic(ctx, service.SubsiteOwnerTransferInput{
			SubsiteID:          7,
			OwnerUserID:        900,
			TargetUserID:       100,
			Amount:             decimal.NewFromInt(10),
			FundingSource:      "balance",
			DailyTransferLimit: decimal.NewFromInt(1000),
			Note:               "topup",
			RefID:              "xfer:unsettled",
		})
		require.ErrorIs(t, err, service.ErrSubsiteInsufficientBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("IssueSubsiteRedeemCodesAtomic rejects when unsettled settlements exhaust owner balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		code := service.RedeemCode{
			CodeHash:   "hash-unsettled-1",
			CodePrefix: "SUBUNSET",
			Type:       service.RedeemTypeBalance,
			Value:      100,
			Status:     service.StatusUnused,
			Notes:      "subsite issued",
		}
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
			WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceRedeemCodeIssue, "issue:unsettled", int64(50), "-100.00000000", service.SubsiteLedgerStatusSettled, "batch-unsettled").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(802)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(50)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("100.00000000", "0.00000000", false))
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(50)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(50)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("100.00000000"))
		mock.ExpectRollback()

		err = repo.IssueSubsiteRedeemCodesAtomic(ctx, service.SubsiteIssueRedeemCodesInput{
			SubsiteID:          7,
			OwnerUserID:        50,
			UnitValue:          decimal.NewFromInt(100),
			Codes:              []service.RedeemCode{code},
			FundingSource:      "balance",
			DailyTransferLimit: decimal.NewFromInt(1000),
			Note:               "batch-unsettled",
			RefID:              "issue:unsettled",
		})
		require.ErrorIs(t, err, service.ErrSubsiteInsufficientBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CreateSubsiteApplicationAtomic rejects when unsettled settlements exhaust applicant balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(15)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
			WithArgs(int64(15)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
				AddRow(int64(15), service.StatusActive, nil, "100.00000000", "0.00000000", "0.00000000", false))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
			WithArgs(int64(15)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(15)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = \$1\s+AND s\.team_id IS NULL`).
			WithArgs(int64(15)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("100.00000000"))
		mock.ExpectRollback()

		_, err = repo.CreateSubsiteApplicationAtomic(ctx, service.SubmitSubsiteApplicationAtomicInput{
			UserID:            15,
			SiteName:          "DoubleSpend",
			ApplyReason:       "Unsettled queue",
			MinTotalRecharged: decimal.NewFromInt(1000),
			BalanceFee:        decimal.NewFromInt(100),
			FeeRefID:          "subsite-app-fee:15:unsettled",
		})
		require.ErrorIs(t, err, service.ErrSubsiteInsufficientBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
