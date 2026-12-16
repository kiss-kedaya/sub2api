package cryptopayhost

import (
	"context"
	"database/sql"
	"errors"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"math/big"
	_ "modernc.org/sqlite"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stubSettingRepo struct {
	service.SettingRepository
	val string
	err error
}

func (r stubSettingRepo) GetValue(context.Context, string) (string, error) {
	return r.val, r.err
}

func TestSettingStoreReadOnlyAndErrorTranslation(t *testing.T) {
	t.Run("read-only mode blocks writes and CAS before touching settings", func(t *testing.T) {
		t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
		t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "false")
		store := NewSettingStore(nil)
		require.False(t, store.UsesPrimarySettingsTable())
		require.ErrorIs(t, store.SetCryptoSetting(t.Context(), cryptopay.SettingKeyCryptoConfig, "{}"), cryptopay.ErrReadOnly)
		_, err := store.CompareAndSwapCryptoSetting(t.Context(), cryptopay.SettingKeyCryptoConfig, nil, "{}")
		require.ErrorIs(t, err, cryptopay.ErrReadOnly)
	})

	t.Run("not found and atomic unavailable translate to cryptopay sentinels", func(t *testing.T) {
		t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
		settings := service.NewSettingService(stubSettingRepo{err: service.ErrSettingNotFound}, nil)
		store := NewSettingStore(settings)
		require.True(t, store.UsesPrimarySettingsTable())

		_, err := store.GetCryptoSetting(t.Context(), cryptopay.SettingKeyCryptoConfig)
		require.ErrorIs(t, err, cryptopay.ErrSettingNotFound)
		require.ErrorIs(t, err, service.ErrSettingNotFound)

		_, err = store.GetCryptoSettingUncached(t.Context(), cryptopay.SettingKeyCryptoConfig)
		require.ErrorIs(t, err, cryptopay.ErrAtomicSettingUnavailable)
		require.ErrorIs(t, err, service.ErrAtomicSettingUnavailable)
	})
}

func TestExtractMasterKeyRequiresPersistentFlag(t *testing.T) {
	key := strings.Repeat("ab", 32)
	require.Empty(t, ExtractMasterKey(nil))
	require.Empty(t, ExtractMasterKey(&config.Config{
		Totp: config.TotpConfig{EncryptionKey: key, EncryptionKeyPersistent: false},
	}))
	require.Equal(t, key, ExtractMasterKey(&config.Config{
		Totp: config.TotpConfig{EncryptionKey: key, EncryptionKeyPersistent: true},
	}))
}

type recordingPush struct {
	mu    sync.Mutex
	calls int
	title string
	body  string
	err   error
}

func (p *recordingPush) PushToUser(_ context.Context, _ int64, title, body, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.title = title
	p.body = body
	return p.err
}

func (p *recordingPush) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestUserPushAdapterRoutingAndNilSafety(t *testing.T) {
	// Typed-nil PushAdapter must not panic when BuildRuntime guards it, and
	// explicit nil push + nil bark stays a safe no-op.
	var nilAdapter *notify.PushAdapter
	var push cryptopay.UserPushNotifier
	if nilAdapter != nil {
		push = nilAdapter
	}
	require.NoError(t, NewUserPushAdapter(push, nil).PushToUser(t.Context(), 1, "t", "b", "deposit"))

	rec := &recordingPush{}
	require.NoError(t, NewUserPushAdapter(rec, nil).PushToUser(t.Context(), 7, "充值到账", "余额 +10.000", "deposit"))
	require.Equal(t, 1, rec.calls)
	require.Equal(t, "充值到账", rec.title)
	require.Contains(t, rec.body, "+10.000")

	recErr := &recordingPush{err: errors.New("push failed")}
	require.ErrorContains(t, NewUserPushAdapter(recErr, nil).PushToUser(t.Context(), 7, "t", "b", "deposit"), "push failed")
}

// fulfillingEntHost wraps EntBalanceOrderHost with an atomic SQLite
// fulfillment transition matching PaymentService.ExecuteBalanceFulfillment.
type fulfillingEntHost struct {
	*EntBalanceOrderHost
	idGen func() (int64, error)
}

func (h *fulfillingEntHost) GenerateBalanceOrderID() (int64, error) {
	if h.idGen != nil {
		return h.idGen()
	}
	return h.EntBalanceOrderHost.GenerateBalanceOrderID()
}

func (h *fulfillingEntHost) ExecuteBalanceFulfillment(ctx context.Context, orderID int64) error {
	o, err := service.GetPaymentOrderByID(ctx, h.entClient, orderID)
	if err != nil || o.Status == payment.OrderStatusCompleted {
		return err
	}
	if _, err := service.AddUserBalanceSQL(ctx, h.entClient, o.UserID, o.Amount, false); err != nil {
		return err
	}
	_, err = h.entClient.ExecContext(ctx, `UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3`, payment.OrderStatusCompleted, time.Now().UTC(), orderID)
	return err
}

func TestEntBalanceOrderHostEndToEndCreditCollisionAndIdempotency(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, db))))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsurePaymentSQLiteTables(t.Context(), db))
	_, err = db.Exec(`CREATE TABLE deposit_transactions (
		chain TEXT, tx_hash TEXT, log_index INTEGER, order_id INTEGER,
		from_address TEXT, to_address TEXT, token TEXT, amount NUMERIC,
		status TEXT, block_hash TEXT DEFAULT 'original-block',
		provisional INTEGER NOT NULL DEFAULT 0, credited_at TIMESTAMP, revoked_at TIMESTAMP, revoke_reason TEXT,
		UNIQUE(chain, tx_hash, log_index))`)
	require.NoError(t, err)

	ctx := t.Context()
	subID := int64(42)
	u, err := service.CreateUserSQL(ctx, client, &service.User{Email: "ent-bridge@example.invalid", PasswordHash: "test-only", Username: "", SubsiteID: service.UserPtr[int64](subID)})
	require.NoError(t, err)

	// Seed an unrelated order to exercise random primary-key collision retry.
	const collidingID int64 = 5_555_555_555
	_, err = service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
		ID:             collidingID,
		UserID:         u.ID,
		UserEmail:      u.Email,
		UserName:       "existing",
		Amount:         10,
		PayAmount:      10,
		FeeRate:        0,
		RechargeCode:   "EXISTING-BRIDGE",
		OutTradeNo:     "sub2_existing_bridge",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         payment.OrderStatusCompleted,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "example.invalid",
	})
	require.NoError(t, err)

	var genCalls atomic.Int32
	host := &fulfillingEntHost{
		EntBalanceOrderHost: NewEntBalanceOrderHost(client, nil),
		idGen: func() (int64, error) {
			if genCalls.Add(1) == 1 {
				return collidingID, nil
			}
			return payment.GenerateRandomOrderID()
		},
	}
	push := &recordingPush{}
	creditor := cryptopay.NewDepositCreditor(host, db)
	creditor.SetUserPushNotifier(push)
	t.Cleanup(creditor.Close)

	req := cryptopay.CreditRequest{
		UserID:           u.ID,
		Chain:            "bsc",
		TxHash:           "0xbridgefixture",
		LogIndex:         3,
		BlockHash:        "original-block",
		Token:            "0xtoken",
		Amount:           big.NewInt(10_000_000),
		Decimals:         6,
		CreditUSDT:       67,
		FromAddr:         "0xfrom",
		ToAddr:           "0xto",
		CreditRate:       "6.7",
		CreditRateSource: cryptopay.CreditRateModeCustom,
		CreditRateAt:     time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	}
	_, err = db.ExecContext(ctx, `INSERT INTO deposit_transactions(chain,tx_hash,log_index,from_address,to_address,token,amount,status,block_hash)
		VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8)`, req.Chain, req.TxHash, req.LogIndex,
		req.FromAddr, req.ToAddr, req.Token, "10", req.BlockHash)
	require.NoError(t, err)

	require.NoError(t, creditor.CreditDeposit(ctx, req))
	require.Equal(t, int32(2), genCalls.Load(), "must retry past colliding random order ID")
	require.Eventually(t, func() bool { return push.count() == 1 }, 2*time.Second, 5*time.Millisecond)

	// Second call resumes idempotently without minting another order or balance.
	require.NoError(t, creditor.CreditDeposit(ctx, req))
	creditor.Close()
	require.Equal(t, 1, push.count())

	_, outTradeNo := cryptopay.OrderIdentity(req.Chain, req.TxHash, req.LogIndex)
	order, err := service.GetPaymentOrderByOutTradeNo(ctx, client, outTradeNo)
	require.NoError(t, err)
	require.GreaterOrEqual(t, order.ID, payment.RandomOrderIDMin)
	require.LessOrEqual(t, order.ID, payment.RandomOrderIDMax)
	require.Equal(t, payment.OrderStatusCompleted, order.Status)
	require.NotNil(t, order.SubsiteID)
	require.Equal(t, subID, *order.SubsiteID)
	require.Equal(t, "6.7", order.ProviderSnapshot["credit_rate"])
	gotUser, err := service.GetUserByIDSQL(ctx, client, u.ID)
	require.NoError(t, err)
	require.Equal(t, 67.0, gotUser.Balance)

	// Nil PaymentService provisional revoke stays a safe (false, nil) no-op.
	revoked, err := creditor.RevokeProvisionalDeposit(ctx, req.Chain, req.TxHash, req.LogIndex, "reorg")
	require.NoError(t, err)
	require.False(t, revoked)
}

func TestBuildRuntimeWithNilOptionalDependenciesAvoidsTypedNilLeaks(t *testing.T) {
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	t.Setenv("SUB2API_DISABLE_BACKGROUND_JOBS", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")

	rt := BuildRuntime(RuntimeDeps{})
	require.NotNil(t, rt.Service)
	require.NotNil(t, rt.Addresses)
	t.Cleanup(rt.Service.Close)

	// NotifyEvent must stay a safe no-op when Settings and Email are nil
	// (no typed-nil EmailSender or non-nil empty SettingStore wrapper).
	rt.Service.NotifyEvent(t.Context(), cryptopay.EventSignerSetup, map[string]any{"vault_version": 3})
}
