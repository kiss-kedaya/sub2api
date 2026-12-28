//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type provisionalRevokeEnv struct {
	service *PaymentService
	db      *sql.DB
	client  *dbent.Client
	userID  int64
	orderID int64
	chain   string
	txHash  string
	logIdx  int
}

// newProvisionalRevokeEnv builds the minimum real schema: users and
// payment_orders from the ent migrations, plus the raw deposit_transactions
// ledger table this path touches.
func newProvisionalRevokeEnv(t *testing.T, balance, credited float64) *provisionalRevokeEnv {
	t.Helper()
	dsn := fmt.Sprintf("file:provisional_revoke_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, db))))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, EnsurePaymentSQLiteTables(t.Context(), db))
	_, err = db.Exec(`CREATE TABLE deposit_transactions (
		id INTEGER PRIMARY KEY,
		chain TEXT NOT NULL, tx_hash TEXT NOT NULL, log_index INTEGER NOT NULL,
		order_id INTEGER, status TEXT NOT NULL,
		provisional INTEGER NOT NULL DEFAULT 0,
		credited_at TIMESTAMP, revoked_at TIMESTAMP, revoke_reason TEXT,
		UNIQUE(chain, tx_hash, log_index));
	CREATE TABLE IF NOT EXISTS redeem_codes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		code TEXT NULL UNIQUE,
		code_hash TEXT NULL UNIQUE,
		code_prefix TEXT NULL,
		type TEXT NOT NULL DEFAULT 'balance',
		value REAL NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'unused',
		used_by INTEGER NULL,
		used_at TIMESTAMP NULL,
		notes TEXT NULL,
		source_ref TEXT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		expires_at TIMESTAMP NULL,
		group_id INTEGER NULL,
		validity_days INTEGER NOT NULL DEFAULT 30,
		subsite_id INTEGER NULL
	)`)
	require.NoError(t, err)

	user, err := CreateUserSQL(t.Context(), client, &User{Email: "provisional-revoke@example.invalid", PasswordHash: "test-only", Balance: balance})
	require.NoError(t, err)
	now := time.Now().UTC()
	order, err := CreatePaymentOrder(t.Context(), client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       "fixture",
		Amount:         credited,
		PayAmount:      credited,
		FeeRate:        0,
		RechargeCode:   "crypto-fixture",
		OutTradeNo:     "crypto-fixture-out",
		PaymentType:    "crypto",
		PaymentTradeNo: "0xfixture",
		OrderType:      "balance",
		ProviderKey:    testPtr("crypto"),
		Status:         "COMPLETED",
		PaidAt:         &now,
		ExpiresAt:      now,
		ClientIP:       "crypto",
		SrcHost:        "crypto",
	})
	require.NoError(t, err)

	env := &provisionalRevokeEnv{
		service: &PaymentService{entClient: client},
		db:      db, client: client, userID: user.ID, orderID: order.ID,
		chain: "bsc", txHash: "0xinstantcredit", logIdx: 7,
	}
	env.insertDeposit(t, order.ID, "credited", true)
	return env
}

func (e *provisionalRevokeEnv) insertDeposit(t *testing.T, orderID any, status string, provisional bool) {
	t.Helper()
	_, err := e.db.Exec(`INSERT INTO deposit_transactions
		(chain, tx_hash, log_index, order_id, status, provisional, credited_at)
		VALUES ($1,$2,$3,$4,$5,$6,CURRENT_TIMESTAMP)`,
		e.chain, e.txHash, e.logIdx, orderID, status, provisional)
	require.NoError(t, err)
}

func (e *provisionalRevokeEnv) balance(t *testing.T) float64 {
	t.Helper()
	user, err := GetUserByIDSQL(t.Context(), e.client, e.userID)
	require.NoError(t, err)
	return user.Balance
}

func (e *provisionalRevokeEnv) revoke() (*ProvisionalRevocationResult, error) {
	return e.service.RevokeProvisionalDepositCredit(context.Background(), ProvisionalDepositRevocation{
		Chain: e.chain, TxHash: e.txHash, LogIndex: e.logIdx, RevokeReason: "reorg_noncanonical_block",
	})
}

func (e *provisionalRevokeEnv) depositID(t *testing.T) int64 {
	t.Helper()
	var id int64
	require.NoError(t, e.db.QueryRow(`SELECT id FROM deposit_transactions WHERE chain = $1 AND tx_hash = $2 AND log_index = $3`,
		e.chain, e.txHash, e.logIdx).Scan(&id))
	return id
}

type revokeLedgerRow struct {
	userID    int64
	codeType  string
	value     float64
	notes     string
	sourceRef string
	status    string
	codeHash  sql.NullString
}

func (e *provisionalRevokeEnv) userLedger(t *testing.T) []revokeLedgerRow {
	t.Helper()
	rows, err := e.db.Query(`SELECT used_by, type, CAST(value AS REAL), COALESCE(notes,''), COALESCE(source_ref,''), status, code_hash
		FROM redeem_codes WHERE type = 'crypto_revoke' ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []revokeLedgerRow
	for rows.Next() {
		var row revokeLedgerRow
		require.NoError(t, rows.Scan(&row.userID, &row.codeType, &row.value, &row.notes, &row.sourceRef, &row.status, &row.codeHash))
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

// The claw-back must deduct exactly the frozen credited amount once, persist the
// revocation on the deposit row, and write an audit trail.
func TestRevokeProvisionalDepositCreditDeductsExactlyOnce(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 6.7)

	first, err := env.revoke()
	require.NoError(t, err)
	require.True(t, first.Revoked)
	require.Equal(t, env.userID, first.UserID)
	require.InDelta(t, 6.7, first.Amount, 1e-9)
	require.True(t, first.BalanceAfterKnown)
	require.InDelta(t, 3.3, first.BalanceAfter, 1e-9)
	require.False(t, first.Negative)

	var status, reason string
	var revokedAt sql.NullTime
	var provisional bool
	require.NoError(t, env.db.QueryRow(`SELECT status, revoke_reason, revoked_at, provisional FROM deposit_transactions`).
		Scan(&status, &reason, &revokedAt, &provisional))
	require.Equal(t, "reverted", status)
	require.Equal(t, "reorg_noncanonical_block", reason)
	require.True(t, provisional, "the provisional marker stays for reconciliation")
	require.True(t, revokedAt.Valid)

	var audits int
	require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'DEPOSIT_PROVISIONAL_REVOKED'`).Scan(&audits))
	require.Equal(t, 1, audits)

	// The deduction must be visible in the user's balance history ("使用记录 /
	// 余额明细"): one negative crypto_revoke row pointing back at the deposit,
	// written with the same transaction as the balance change.
	ledger := env.userLedger(t)
	require.Len(t, ledger, 1)
	require.Equal(t, env.userID, ledger[0].userID)
	require.Equal(t, RedeemTypeCryptoRevoke, ledger[0].codeType)
	require.InDelta(t, -6.7, ledger[0].value, 1e-9)
	require.Equal(t, "链上充值未最终确认已回滚", ledger[0].notes)
	require.Contains(t, ledger[0].sourceRef, fmt.Sprintf("crypto_deposit:%d:bsc:", env.depositID(t)))
	require.Contains(t, ledger[0].sourceRef, env.txHash)
	require.Equal(t, StatusUsed, ledger[0].status)
	require.False(t, ledger[0].codeHash.Valid, "a synthetic ledger row must not carry a code hash")

	// Second attempt: same identity, same pass, another instance. No money moves.
	second, err := env.revoke()
	require.NoError(t, err)
	require.False(t, second.Revoked)
	require.InDelta(t, 3.3, env.balance(t), 1e-9)
	require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'DEPOSIT_PROVISIONAL_REVOKED'`).Scan(&audits))
	require.Equal(t, 1, audits)
	require.Len(t, env.userLedger(t), 1, "the ledger row is written exactly once")
}

// A user who already spent the provisional credit may go negative: the money
// was paid out, so the deficit is recorded instead of silently ignored.
func TestRevokeProvisionalDepositCreditAllowsNegativeBalance(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 2, 6.7)

	result, err := env.revoke()
	require.NoError(t, err)
	require.True(t, result.Revoked)
	require.True(t, result.Negative)
	require.True(t, result.BalanceAfterKnown)
	require.InDelta(t, -4.7, result.BalanceAfter, 1e-9)
	require.InDelta(t, -4.7, env.balance(t), 1e-9)
	// A negative balance still gets the same negative ledger row: the user can
	// see why the balance went below zero instead of only seeing a smaller number.
	require.NotZero(t, result.LedgerID)
	ledger := env.userLedger(t)
	require.Len(t, ledger, 1)
	require.InDelta(t, -6.7, ledger[0].value, 1e-9)
}

// A confirmation-gated (non-provisional) reorg must keep the manual path: the
// automatic claw-back never touches it.
func TestRevokeProvisionalDepositCreditIgnoresFinalCredits(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 6.7)
	_, err := env.db.Exec(`UPDATE deposit_transactions SET provisional = 0`)
	require.NoError(t, err)

	result, err := env.revoke()
	require.NoError(t, err)
	require.False(t, result.Revoked)
	require.InDelta(t, 10, env.balance(t), 1e-9)
	var status string
	require.NoError(t, env.db.QueryRow(`SELECT status FROM deposit_transactions`).Scan(&status))
	require.Equal(t, "credited", status)
}

// Without a frozen order there is no trustworthy amount to deduct; the claim is
// rolled back and the deposit stays for manual reconciliation.
func TestRevokeProvisionalDepositCreditWithoutFrozenOrderIsManual(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 6.7)
	_, err := env.db.Exec(`UPDATE deposit_transactions SET order_id = NULL`)
	require.NoError(t, err)

	result, err := env.revoke()
	require.NoError(t, err)
	require.False(t, result.Revoked)
	require.InDelta(t, 10, env.balance(t), 1e-9)
	var status string
	var revokedAt sql.NullTime
	require.NoError(t, env.db.QueryRow(`SELECT status, revoked_at FROM deposit_transactions`).Scan(&status, &revokedAt))
	require.Equal(t, "credited", status)
	require.False(t, revokedAt.Valid, "a declined claw-back must not leave a revoked marker")
}

type provisionalRevokeAuthCacheStub struct {
	userIDs []int64
}

func (s *provisionalRevokeAuthCacheStub) InvalidateAuthCacheByKey(context.Context, string)      {}
func (s *provisionalRevokeAuthCacheStub) InvalidateAuthCacheByHash(context.Context, string)     {}
func (s *provisionalRevokeAuthCacheStub) InvalidateAuthCacheForAPIKey(context.Context, *APIKey) {}
func (s *provisionalRevokeAuthCacheStub) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.userIDs = append(s.userIDs, userID)
}
func (s *provisionalRevokeAuthCacheStub) InvalidateAuthCacheByGroupID(context.Context, int64) {}

func TestRevokeProvisionalDepositCreditPostCommitSyncMergeSettlementAuthAndAffiliate(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 6.7)
	cacheStub := &liveBalanceAdjustmentCacheStub{}
	billingCache := &BillingCacheService{
		cache: cacheStub,
		cfg: &config.Config{
			Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true},
		},
	}
	authInvalidator := &provisionalRevokeAuthCacheStub{}
	affRepo := &cappedAccrualRecordingAffiliateRepo{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		reverseReturnAmount:                 1.34,
	}
	env.service.redeemService = &RedeemService{
		billingCacheService:  billingCache,
		authCacheInvalidator: authInvalidator,
	}
	env.service.affiliateService = NewAffiliateService(affRepo, nil, authInvalidator, billingCache)

	res, err := env.revoke()
	require.NoError(t, err)
	require.True(t, res.Revoked)

	// 1. Under merge settlement, negative external adjustment deducts legacy balance cache relatively.
	require.Equal(t, 1, cacheStub.deductCalls)
	require.Equal(t, env.userID, cacheStub.deductUserID)
	require.InDelta(t, 6.7, cacheStub.deductAmount, 1e-9)
	require.Zero(t, cacheStub.invalidateCalls)

	// 2. User API key auth cache is evicted immediately.
	require.Equal(t, []int64{env.userID}, authInvalidator.userIDs)

	// 3. Affiliate invite rebate accrued for the revoked order is reversed with ratio=1.0 and audited.
	require.Equal(t, 1, affRepo.reverseCalls)
	require.Equal(t, env.orderID, affRepo.lastReverseOrderID)
	require.InDelta(t, 1.0, affRepo.lastReverseRatio, 1e-9)
	var rebateAudits int
	require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'AFFILIATE_REBATE_REVERSED'`).Scan(&rebateAudits))
	require.Equal(t, 1, rebateAudits)

	// Second idempotent call must NOT fire any post-commit side effect again.
	second, err := env.revoke()
	require.NoError(t, err)
	require.False(t, second.Revoked)
	require.Equal(t, 1, cacheStub.deductCalls)
	require.Len(t, authInvalidator.userIDs, 1)
	require.Equal(t, 1, affRepo.reverseCalls)
}

func TestRevokeProvisionalDepositCreditInvalidatesLegacyBalanceCacheWhenMergeDisabled(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 6.7)
	cacheStub := &liveBalanceAdjustmentCacheStub{}
	billingCache := &BillingCacheService{
		cache: cacheStub,
		cfg: &config.Config{
			Billing: config.BillingConfig{BalanceMergeSettlementEnabled: false},
		},
	}
	authInvalidator := &provisionalRevokeAuthCacheStub{}
	env.service.redeemService = &RedeemService{
		billingCacheService:  billingCache,
		authCacheInvalidator: authInvalidator,
	}

	res, err := env.revoke()
	require.NoError(t, err)
	require.True(t, res.Revoked)
	require.Equal(t, 1, cacheStub.invalidateCalls)
	require.Zero(t, cacheStub.deductCalls)
	require.Equal(t, []int64{env.userID}, authInvalidator.userIDs)
}

func TestRevokeProvisionalDepositCreditDeletedUserStillReversesAffiliateRebate(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 6.7)
	_, err := env.db.Exec(`UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, env.userID)
	require.NoError(t, err)

	cacheStub := &liveBalanceAdjustmentCacheStub{}
	billingCache := &BillingCacheService{cache: cacheStub}
	authInvalidator := &provisionalRevokeAuthCacheStub{}
	affRepo := &cappedAccrualRecordingAffiliateRepo{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		reverseReturnAmount:                 1.34,
	}
	env.service.redeemService = &RedeemService{
		billingCacheService:  billingCache,
		authCacheInvalidator: authInvalidator,
	}
	env.service.affiliateService = NewAffiliateService(affRepo, nil, authInvalidator, billingCache)

	res, err := env.revoke()
	require.NoError(t, err)
	require.True(t, res.Revoked)
	require.False(t, res.BalanceAfterKnown)
	require.Zero(t, cacheStub.invalidateCalls)
	require.Zero(t, cacheStub.deductCalls)
	require.Empty(t, authInvalidator.userIDs)
	require.Equal(t, 1, affRepo.reverseCalls)
	require.Equal(t, env.orderID, affRepo.lastReverseOrderID)
}

func TestRevokeProvisionalDepositCreditSubsiteCommissionCaptureAndMainSiteIsolation(t *testing.T) {
	subID := int64(7)

	t.Run("subsite order captures order.SubsiteID inside revoke tx and reverses commission", func(t *testing.T) {
		env := newProvisionalRevokeEnv(t, 20, 10)
		_, err := env.db.Exec(`UPDATE payment_orders SET subsite_id = $1 WHERE id = $2`, subID, env.orderID)
		require.NoError(t, err)

		subRepo := &mainHostCompatSubsiteRepo{
			wlSubsiteRepoStub: &wlSubsiteRepoStub{
				m3StubSubsiteRepo: &m3StubSubsiteRepo{
					subsites: map[int64]*Subsite{
						subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive},
					},
					userSubsite:  map[int64]*int64{},
					earnedSpread: decimal.NewFromInt(10),
				},
			},
		}
		env.service.SetSubsiteService(NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil))

		res, err := env.revoke()
		require.NoError(t, err)
		require.True(t, res.Revoked)
		require.Len(t, subRepo.reverseCalls, 1)
		require.Equal(t, subID, subRepo.reverseCalls[0].subsiteID)
		require.Equal(t, env.orderID, subRepo.reverseCalls[0].orderID)

		var revAudits int
		require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'SUBSITE_COMMISSION_REVERSED'`).Scan(&revAudits))
		require.Equal(t, 1, revAudits)
	})

	t.Run("records SUBSITE_COMMISSION_REVERSED and SUBSITE_COMMISSION_REVERSAL_FAILED when reconciliation fails after reversal commits", func(t *testing.T) {
		env := newProvisionalRevokeEnv(t, 20, 10)
		_, err := env.db.Exec(`UPDATE payment_orders SET subsite_id = $1 WHERE id = $2`, subID, env.orderID)
		require.NoError(t, err)

		subRepo := &mainHostCompatSubsiteRepo{
			wlSubsiteRepoStub: &wlSubsiteRepoStub{
				m3StubSubsiteRepo: &m3StubSubsiteRepo{
					subsites: map[int64]*Subsite{
						subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid},
					},
					userSubsite:  map[int64]*int64{},
					earnedSpread: decimal.NewFromInt(10),
				},
			},
		}
		affRepo := &optionAAffiliateRepoStub{
			paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
			commDropErr:                         errors.New("reconcile transient error"),
		}
		affSvc := NewAffiliateService(affRepo, nil, nil, nil)
		env.service.SetSubsiteService(NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, affSvc))

		res, err := env.revoke()
		require.NoError(t, err)
		require.True(t, res.Revoked)

		var revAudits, failAudits int
		require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'SUBSITE_COMMISSION_REVERSED'`).Scan(&revAudits))
		require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'SUBSITE_COMMISSION_REVERSAL_FAILED'`).Scan(&failAudits))
		require.Equal(t, 1, revAudits, "committed commission reversal MUST be audited even when reconciliation returns an error")
		require.Equal(t, 1, failAudits, "reconciliation error MUST also be audited separately")
	})

	t.Run("main-site order (order.SubsiteID == NULL) never claws back migrated user's subsite", func(t *testing.T) {
		env := newProvisionalRevokeEnv(t, 20, 10)
		subRepo := &mainHostCompatSubsiteRepo{
			wlSubsiteRepoStub: &wlSubsiteRepoStub{
				m3StubSubsiteRepo: &m3StubSubsiteRepo{
					subsites: map[int64]*Subsite{
						subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive},
					},
					userSubsite:  map[int64]*int64{env.userID: &subID},
					earnedSpread: decimal.NewFromInt(10),
				},
			},
		}
		env.service.SetSubsiteService(NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil))

		res, err := env.revoke()
		require.NoError(t, err)
		require.True(t, res.Revoked)
		require.Empty(t, subRepo.reverseCalls, "main-site order with NULL subsite_id must NOT fall back to user's post-migration subsite")
	})

	t.Run("unknown order metadata logs SUBSITE_COMMISSION_REVERSAL_FAILED instead of silently skipping", func(t *testing.T) {
		env := newProvisionalRevokeEnv(t, 20, 10)
		subRepo := &mainHostCompatSubsiteRepo{
			wlSubsiteRepoStub: &wlSubsiteRepoStub{
				m3StubSubsiteRepo: &m3StubSubsiteRepo{
					subsites: map[int64]*Subsite{
						subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive},
					},
				},
			},
		}
		env.service.SetSubsiteService(NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil))

		// Pass a non-existent orderID with orderMetaKnown=false to simulate lookup failure.
		env.service.reverseSubsiteCommissionForProvisionalRevoke(
			context.Background(), 999999, env.userID, nil, time.Time{}, false, 10, env.chain, env.txHash, env.logIdx,
		)
		require.Empty(t, subRepo.reverseCalls)

		var failAudits int
		require.NoError(t, env.db.QueryRow(`SELECT COUNT(*) FROM payment_audit_logs WHERE action = 'SUBSITE_COMMISSION_REVERSAL_FAILED' AND order_id = '999999'`).Scan(&failAudits))
		require.Equal(t, 1, failAudits)
	})
}

func TestRevokeProvisionalDepositCreditDetailedProportionalOwnerRefundAudit(t *testing.T) {
	env := newProvisionalRevokeEnv(t, 10, 10)
	subID := int64(10)
	cacheStub := &liveBalanceAdjustmentCacheStub{}
	billingCache := &BillingCacheService{
		cache: cacheStub,
		cfg: &config.Config{
			Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true},
		},
	}
	authInvalidator := &provisionalRevokeAuthCacheStub{}
	affRepo := &detailedReversalRecordingAffiliateRepo{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		result: AffiliateRebateReversalDetail{
			InviterID:               700,
			SubsiteID:               &subID,
			OwnerUserID:             900,
			Accrued:                 10.0,
			TotalReversed:           10.0,
			BalanceDeducted:         10.0,
			OwnerCommissionRefunded: 1.0,
			OwnerBalanceRefunded:    1.0,
		},
	}
	env.service.redeemService = &RedeemService{
		billingCacheService:  billingCache,
		authCacheInvalidator: authInvalidator,
	}
	env.service.affiliateService = NewAffiliateService(affRepo, nil, authInvalidator, billingCache)

	res, err := env.revoke()
	require.NoError(t, err)
	require.True(t, res.Revoked)
	require.Equal(t, 1, affRepo.calls)
	require.Equal(t, env.orderID, affRepo.lastOrder)
	require.InDelta(t, 1.0, affRepo.lastRatio, 1e-9)

	// Audit log captures full debt deduction and strictly proportional owner refund breakdown.
	var detailRaw string
	require.NoError(t, env.db.QueryRow(`SELECT detail FROM payment_audit_logs WHERE action = 'AFFILIATE_REBATE_REVERSED'`).Scan(&detailRaw))
	var auditDetail map[string]any
	require.NoError(t, json.Unmarshal([]byte(detailRaw), &auditDetail))
	require.Equal(t, "crypto_provisional_revoke", auditDetail["source"])
	require.InDelta(t, 10.0, auditDetail["amount"], 1e-9)
	require.InDelta(t, 10.0, auditDetail["balanceDeducted"], 1e-9)
	require.InDelta(t, 1.0, auditDetail["ownerCommissionRefunded"], 1e-9)
	require.InDelta(t, 1.0, auditDetail["ownerBalanceRefunded"], 1e-9)
	require.Equal(t, float64(700), auditDetail["inviterID"])
	require.Equal(t, float64(10), auditDetail["subsiteID"])

	// Auth cache evicted for depositor, inviter (negative balance debt), and subsite owner (+1.0 refund).
	require.Contains(t, authInvalidator.userIDs, env.userID)
	require.Contains(t, authInvalidator.userIDs, int64(700))
	require.Contains(t, authInvalidator.userIDs, int64(900))
}
