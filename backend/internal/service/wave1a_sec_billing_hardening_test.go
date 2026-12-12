//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBackupService_S3CredentialOriginBinding(t *testing.T) {
	restore := SetAdminOutboundAllowPrivateForTest(false)
	defer restore()
	stubOutboundResolver(t, "93.184.216.34")

	ctx := context.Background()
	repo := newMockSettingRepo()
	var factoryCalls int
	svc := newTestBackupService(repo, &mockDumper{}, newMockObjectStore())
	svc.storeFactory = func(_ context.Context, _ *BackupS3Config) (BackupObjectStore, error) {
		factoryCalls++
		return newMockObjectStore(), nil
	}

	_, err := svc.UpdateS3Config(ctx, BackupS3Config{
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		Region:          "auto",
		Bucket:          "backup-bucket",
		AccessKeyID:     "AKID-1",
		SecretAccessKey: "secret-origin-a",
	})
	require.NoError(t, err)

	// Same origin (case/default-port/path differences) inherits stored secret.
	_, err = svc.UpdateS3Config(ctx, BackupS3Config{
		Endpoint:    "HTTPS://ACCT.R2.CLOUDFLARESTORAGE.COM:443/",
		Region:      "auto",
		Bucket:      "backup-bucket-2",
		AccessKeyID: "AKID-2",
	})
	require.NoError(t, err)
	loaded, err := svc.loadS3Config(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-origin-a", loaded.SecretAccessKey)

	// TestS3Connection on same origin succeeds using stored secret.
	require.NoError(t, svc.TestS3Connection(ctx, BackupS3Config{
		Endpoint:    "https://acct.r2.cloudflarestorage.com:443",
		Bucket:      "backup-bucket-2",
		AccessKeyID: "AKID-2",
	}))
	require.Equal(t, 1, factoryCalls)

	beforeRaw, err := repo.GetValue(ctx, settingKeyBackupS3Config)
	require.NoError(t, err)

	// Changing host, port, scheme, or clearing endpoint without explicit secret must be rejected (400).
	for _, changed := range []string{
		"https://attacker.example.com",
		"https://acct.r2.cloudflarestorage.com:8443",
		"http://acct.r2.cloudflarestorage.com",
		"",
	} {
		t.Run("reject_update_and_test_on_origin_change_"+changed, func(t *testing.T) {
			_, updErr := svc.UpdateS3Config(ctx, BackupS3Config{
				Endpoint:    changed,
				Bucket:      "backup-bucket-2",
				AccessKeyID: "AKID-2",
			})
			require.ErrorIs(t, updErr, ErrS3SecretRequiredOnEndpointChange)
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(updErr))

			testErr := svc.TestS3Connection(ctx, BackupS3Config{
				Endpoint:    changed,
				Bucket:      "backup-bucket-2",
				AccessKeyID: "AKID-2",
			})
			require.ErrorIs(t, testErr, ErrS3SecretRequiredOnEndpointChange)
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(testErr))
		})
	}
	require.Equal(t, 1, factoryCalls, "rejected TestS3Connection must never build a store or send stored credentials")
	afterRaw, err := repo.GetValue(ctx, settingKeyBackupS3Config)
	require.NoError(t, err)
	require.Equal(t, beforeRaw, afterRaw, "rejected UpdateS3Config must leave persisted config unchanged")

	// Providing an explicit new SecretAccessKey allows changing origin.
	_, err = svc.UpdateS3Config(ctx, BackupS3Config{
		Endpoint:        "https://new-storage.example.com",
		Bucket:          "backup-bucket-new",
		AccessKeyID:     "AKID-NEW",
		SecretAccessKey: "secret-origin-b",
	})
	require.NoError(t, err)
	loaded, err = svc.loadS3Config(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-origin-b", loaded.SecretAccessKey)
}

func TestImageStorageSettings_S3CredentialOriginBinding(t *testing.T) {
	restore := SetAdminOutboundAllowPrivateForTest(false)
	defer restore()
	stubOutboundResolver(t, "93.184.216.34")

	ctx := context.Background()
	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})

	_, err := svc.Update(ctx, ImageStorageSettings{
		Enabled:         true,
		Bucket:          "img-bucket",
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		AccessKeyID:     "ak-1",
		SecretAccessKey: "img-secret-a",
	})
	require.NoError(t, err)

	// Same origin (canonicalized) preserves secret.
	_, err = svc.Update(ctx, ImageStorageSettings{
		Enabled:     true,
		Bucket:      "img-bucket",
		Endpoint:    "HTTPS://ACCT.R2.CLOUDFLARESTORAGE.COM:443/",
		AccessKeyID: "ak-1",
	})
	require.NoError(t, err)
	require.NoError(t, svc.TestConnection(ctx, ImageStorageSettings{
		Enabled:     true,
		Bucket:      "img-bucket",
		Endpoint:    "https://acct.r2.cloudflarestorage.com",
		AccessKeyID: "ak-1",
	}))
	require.Len(t, *built, 1)

	beforeRaw, err := repo.GetValue(ctx, settingKeyImageStorageConfig)
	require.NoError(t, err)

	for _, changed := range []string{
		"https://attacker.example.com",
		"https://acct.r2.cloudflarestorage.com:9000",
		"http://acct.r2.cloudflarestorage.com",
		"",
	} {
		t.Run("reject_image_storage_origin_change_"+changed, func(t *testing.T) {
			_, updErr := svc.Update(ctx, ImageStorageSettings{
				Enabled:     true,
				Bucket:      "img-bucket",
				Endpoint:    changed,
				AccessKeyID: "ak-1",
			})
			require.ErrorIs(t, updErr, ErrS3SecretRequiredOnEndpointChange)
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(updErr))

			testErr := svc.TestConnection(ctx, ImageStorageSettings{
				Enabled:     true,
				Bucket:      "img-bucket",
				Endpoint:    changed,
				AccessKeyID: "ak-1",
			})
			require.ErrorIs(t, testErr, ErrS3SecretRequiredOnEndpointChange)
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(testErr))
		})
	}
	require.Len(t, *built, 1, "rejected TestConnection must never invoke factory with stored secret")
	afterRaw, err := repo.GetValue(ctx, settingKeyImageStorageConfig)
	require.NoError(t, err)
	require.Equal(t, beforeRaw, afterRaw)

	// Explicit secret allows origin change.
	_, err = svc.Update(ctx, ImageStorageSettings{
		Enabled:         true,
		Bucket:          "img-bucket",
		Endpoint:        "https://new-img.example.com",
		AccessKeyID:     "ak-2",
		SecretAccessKey: "img-secret-b",
	})
	require.NoError(t, err)
}

func TestGeminiMessagesForward_UpstreamReadErrorPreservesPartialBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reqBody := []byte(`{"model":"gemini-2.5-pro","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"write a detailed reply"}]}`)
	target := "/v1/messages"

	t.Run("mid-stream read error after delivered text without usageMetadata bills metered output without fabricating input", func(t *testing.T) {
		sse := `data: {"candidates":[{"content":{"parts":[{"text":"Hello from Gemini streaming response before connection reset."}],"role":"model"}}]}` + "\n\n"
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: sse, err: io.ErrUnexpectedEOF})
		c, rec := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.Forward(context.Background(), c, account, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NotNil(t, res, "mid-stream read error after delivered content must preserve partial result for billing")
		require.True(t, res.IncompleteStream)
		require.False(t, res.ClientDisconnect)
		require.False(t, res.NonBillableUpstreamError)
		require.Greater(t, res.Usage.OutputTokens, 0, "metered output must be preserved for incomplete-stream billing")
		require.Zero(t, res.Usage.InputTokens, "attached client upstream read error must not fabricate client-disconnect input estimate")
		require.Contains(t, rec.Body.String(), "Hello from Gemini")
	})

	t.Run("mid-stream read error after delivered text with usageMetadata preserves reported input and output", func(t *testing.T) {
		sse := `data: {"candidates":[{"content":{"parts":[{"text":"Partial answer"}],"role":"model"}}],"usageMetadata":{"promptTokenCount":80,"candidatesTokenCount":12,"totalTokenCount":92}}` + "\n\n"
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: sse, err: io.ErrUnexpectedEOF})
		c, _ := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.Forward(context.Background(), c, account, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NotNil(t, res)
		require.True(t, res.IncompleteStream)
		require.False(t, res.ClientDisconnect)
		require.Equal(t, 80, res.Usage.InputTokens)
		require.GreaterOrEqual(t, res.Usage.OutputTokens, 12)
	})

	t.Run("read error before any output stays unbilled", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: "", err: io.ErrUnexpectedEOF})
		c, _ := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.Forward(context.Background(), c, account, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.Nil(t, res)
	})
}

type wave1AAuthCacheSpy struct {
	mu      sync.Mutex
	userIDs []int64
}

func (s *wave1AAuthCacheSpy) InvalidateAuthCacheByKey(context.Context, string)      {}
func (s *wave1AAuthCacheSpy) InvalidateAuthCacheByHash(context.Context, string)     {}
func (s *wave1AAuthCacheSpy) InvalidateAuthCacheForAPIKey(context.Context, *APIKey) {}
func (s *wave1AAuthCacheSpy) InvalidateAuthCacheByGroupID(context.Context, int64)   {}

func (s *wave1AAuthCacheSpy) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userIDs = append(s.userIDs, userID)
}

func (s *wave1AAuthCacheSpy) calls() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int64, len(s.userIDs))
	copy(out, s.userIDs)
	return out
}

func (s *wave1AAuthCacheSpy) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userIDs = nil
}

type wave1ATotalRechargedTrackingRepo struct {
	*transactionalBalanceUserRepo
	mu                 sync.Mutex
	updateBalanceCalls int
	adjustBalanceCalls int
}

func (r *wave1ATotalRechargedTrackingRepo) UpdateBalance(ctx context.Context, id int64, delta float64) error {
	r.mu.Lock()
	r.updateBalanceCalls++
	r.mu.Unlock()
	return r.transactionalBalanceUserRepo.UpdateBalance(ctx, id, delta)
}

func (r *wave1ATotalRechargedTrackingRepo) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	r.mu.Lock()
	r.adjustBalanceCalls++
	r.mu.Unlock()
	return r.transactionalBalanceUserRepo.AdjustBalance(ctx, id, delta)
}

func (r *wave1ATotalRechargedTrackingRepo) DeductAvailableBalance(ctx context.Context, id int64, amount float64) (float64, error) {
	change, err := r.transactionalBalanceUserRepo.AdjustBalance(ctx, id, -amount)
	if err != nil {
		return 0, err
	}
	return change.Old - change.New, nil
}

func TestPaymentRefund_AuthCacheInvalidationAndRollbackAdjustBalance(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user := newTransactionalBalanceUser(t, client, 100)
	_, err := client.User.UpdateOneID(user.ID).SetTotalRecharged(100).Save(ctx)
	require.NoError(t, err)

	inst, err := client.PaymentProviderInstance.Create().
		SetProviderKey("stripe").
		SetName("stripe-wave1a").
		SetConfig(`{}`).
		SetSupportedTypes("stripe").
		SetEnabled(true).
		SetRefundEnabled(true).
		Save(ctx)
	require.NoError(t, err)

	authSpy := &wave1AAuthCacheSpy{}
	userRepo := &wave1ATotalRechargedTrackingRepo{
		transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client},
	}
	svc := &PaymentService{
		entClient:    client,
		userRepo:     userRepo,
		loadBalancer: &captureLoadBalancer{},
		redeemService: &RedeemService{
			authCacheInvalidator: authSpy,
		},
	}

	// 1. RollbackRefund calls AdjustBalance (NOT UpdateBalance) and invalidates AuthCache.
	rbPlan := &RefundPlan{
		OrderID:         901,
		Order:           &dbent.PaymentOrder{ID: 901, UserID: user.ID, UpdatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		RefundAmount:    15,
		GatewayAmount:   15,
		Reason:          "rollback test",
		DeductionType:   payment.DeductionTypeBalance,
		BalanceToDeduct: 15,
	}
	require.True(t, svc.RollbackRefund(ctx, rbPlan, errors.New("gw down")))
	require.Zero(t, userRepo.updateBalanceCalls, "RollbackRefund must not call UpdateBalance (which inflates total_recharged)")
	require.Equal(t, 1, userRepo.adjustBalanceCalls)
	require.Equal(t, []int64{user.ID}, authSpy.calls())
	afterRB, err := client.User.Get(ctx, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 115.0, afterRB.Balance, 1e-9)
	require.InDelta(t, 100.0, afterRB.TotalRecharged, 1e-9)

	// 2. ExecuteRefund invalidates AuthCache after deducting balance.
	authSpy.reset()
	order1, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserName(user.Username).
		SetUserEmail(user.Email).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("WAVE1A-EXEC-1").
		SetOrderType(payment.OrderTypeBalance).
		SetPaymentType(payment.TypeStripe).
		SetPaymentTradeNo("pi_wave1a_exec_1").
		SetStatus(OrderStatusCompleted).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetOutTradeNo("wave1a-exec-1").
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetProviderInstanceID(strconv.FormatInt(inst.ID, 10)).
		Save(ctx)
	require.NoError(t, err)

	restore := replacePaymentProviderFactoryForTest(t, &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re-wave1a-1"},
		},
	})
	defer restore()

	plan1, early, err := svc.PrepareRefund(ctx, order1.ID, 20, "exec refund", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	res1, err := svc.ExecuteRefund(ctx, plan1)
	require.NoError(t, err)
	require.True(t, res1.Success)
	require.Equal(t, []int64{user.ID}, authSpy.calls())

	// 3. finalizePendingRefundSuccessWithDeduction invalidates AuthCache when deducting at finalization.
	authSpy.reset()
	order2, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserName(user.Username).
		SetUserEmail(user.Email).
		SetAmount(30).
		SetPayAmount(30).
		SetFeeRate(0).
		SetRechargeCode("WAVE1A-PEND-OK").
		SetRefundAmount(30).
		SetOrderType(payment.OrderTypeBalance).
		SetPaymentType(payment.TypeStripe).
		SetPaymentTradeNo("pi_wave1a_pend_ok").
		SetStatus(OrderStatusRefundPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetOutTradeNo("wave1a-pending-ok").
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetProviderInstanceID(strconv.FormatInt(inst.ID, 10)).
		Save(ctx)
	require.NoError(t, err)
	finPlan := svc.refundFinalizePlan(order2)
	finPlan.BalanceToDeduct = 30
	res2, err := svc.finalizePendingRefundSuccessWithDeduction(ctx, finPlan, true)
	require.NoError(t, err)
	require.True(t, res2.Success)
	require.Equal(t, []int64{user.ID}, authSpy.calls())

	// 4. finalizeRefundFailed invalidates AuthCache when releasing retained balance deduction.
	authSpy.reset()
	order3, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserName(user.Username).
		SetUserEmail(user.Email).
		SetAmount(25).
		SetPayAmount(25).
		SetFeeRate(0).
		SetRechargeCode("WAVE1A-PEND-FAIL").
		SetRefundAmount(25).
		SetOrderType(payment.OrderTypeBalance).
		SetPaymentType(payment.TypeStripe).
		SetPaymentTradeNo("pi_wave1a_pend_fail").
		SetStatus(OrderStatusRefundPending).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetOutTradeNo("wave1a-pending-fail").
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetProviderInstanceID(strconv.FormatInt(inst.ID, 10)).
		Save(ctx)
	require.NoError(t, err)
	pendingAudit, err := client.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(order3.ID, 10)).
		SetAction("REFUND_PENDING").
		SetDetail(`{"deductionState":"retained","balanceDeducted":25}`).
		SetOperator("admin").
		Save(ctx)
	require.NoError(t, err)
	res3, err := svc.finalizeRefundFailed(ctx, order3, refundPendingAuditDetail{
		AuditID:         pendingAudit.ID,
		DeductionState:  refundDeductionStateRetained,
		BalanceDeducted: 25,
	}, errors.New("provider rejected"))
	require.NoError(t, err)
	require.False(t, res3.Success)
	require.Equal(t, []int64{user.ID}, authSpy.calls())
}

func TestAuthService_FirstBindInvalidatesAuthCache(t *testing.T) {
	ctx := context.Background()
	dbName := fmt.Sprintf("file:wave1a_first_bind_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS user_provider_default_grants (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	provider_type TEXT NOT NULL,
	grant_reason TEXT NOT NULL DEFAULT 'first_bind',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(user_id, provider_type, grant_reason)
)`)
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	settingRepo := newMockSettingRepo()
	require.NoError(t, settingRepo.Set(ctx, SettingKeyAuthSourceDefaultEmailBalance, "5.0"))
	require.NoError(t, settingRepo.Set(ctx, SettingKeyAuthSourceDefaultEmailGrantOnFirstBind, "true"))
	settingSvc := NewSettingService(settingRepo, &config.Config{})

	authSpy := &wave1AAuthCacheSpy{}
	svc := NewAuthService(client, nil, nil, nil, &config.Config{}, settingSvc, nil, nil, nil, nil, nil, nil, nil)
	svc.SetAuthCacheInvalidator(authSpy)

	u1, err := client.User.Create().
		SetEmail("firstbind-1@example.test").
		SetUsername("fb1").
		SetPasswordHash("hash").
		SetBalance(1.0).
		SetRole(RoleUser).
		SetStatus(StatusActive).
		Save(ctx)
	require.NoError(t, err)

	// Path 1: standalone transaction commits and invalidates AuthCache.
	require.NoError(t, svc.ApplyProviderDefaultSettingsOnFirstBind(ctx, u1.ID, "email"))
	require.Equal(t, []int64{u1.ID}, authSpy.calls())
	gotU1, err := client.User.Get(ctx, u1.ID)
	require.NoError(t, err)
	require.InDelta(t, 6.0, gotU1.Balance, 1e-9)

	// Path 2: existing transaction invalidates AuthCache via OnCommit hook.
	authSpy.reset()
	u2, err := client.User.Create().
		SetEmail("firstbind-2@example.test").
		SetUsername("fb2").
		SetPasswordHash("hash").
		SetBalance(2.0).
		SetRole(RoleUser).
		SetStatus(StatusActive).
		Save(ctx)
	require.NoError(t, err)

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	require.NoError(t, svc.ApplyProviderDefaultSettingsOnFirstBind(txCtx, u2.ID, "email"))
	require.Empty(t, authSpy.calls(), "AuthCache must not be invalidated before transaction commits")
	require.NoError(t, tx.Commit())
	require.Equal(t, []int64{u2.ID}, authSpy.calls(), "AuthCache must be invalidated once transaction commits")
}
