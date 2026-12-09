package cryptopay

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/notify/bark"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

// DepositCreditor turns an observed deposit into a balance top-up by
// creating a PAID order and reusing the existing fulfillment pipeline.
// The deterministic order identity and existing fulfillment lease make
// interrupted and concurrent attempts safe to resume.
type DepositCreditor struct {
	entClient *dbent.Client
	db        *sql.DB
	payments  *service.PaymentService
	fulfill   func(context.Context, int64) error
	// orderIDGen overrides random order ID generation in tests.
	orderIDGen func() (int64, error)
	// bark is optional: deployments without user notifications leave it nil
	// and every send is a no-op (the client is nil-safe).
	bark *notify.UserBarkService
	// push routes user deposit alerts through the shared NotificationHub
	// (Bark + Feishu + WeCom). Falls back to bark when nil.
	push service.PushNotifier
}

func (c *DepositCreditor) nextOrderID() (int64, error) {
	if c != nil && c.orderIDGen != nil {
		return c.orderIDGen()
	}
	return payment.GenerateRandomOrderID()
}

func NewDepositCreditor(entClient *dbent.Client, payments *service.PaymentService, db *sql.DB) *DepositCreditor {
	return &DepositCreditor{entClient: entClient, db: db, payments: payments, fulfill: payments.ExecuteBalanceFulfillment}
}

// SetBarkNotifier wires the per-user push channel used when a deposit is
// credited. Optional; safe to skip in tests and minimal deployments.
func (c *DepositCreditor) SetBarkNotifier(svc *notify.UserBarkService) {
	c.bark = svc
}

// SetPushNotifier wires the multi-channel user push notifier (Bark, Feishu, WeCom)
// for deposit credit and rollback notifications.
func (c *DepositCreditor) SetPushNotifier(push service.PushNotifier) {
	c.push = push
}

// CreditDeposit creates the order and runs fulfillment.
func (c *DepositCreditor) CreditDeposit(ctx context.Context, req ledger.CreditRequest) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	req.TxHash = strings.ToLower(req.TxHash)
	if req.CreditUSDT <= 0 || math.IsNaN(req.CreditUSDT) || math.IsInf(req.CreditUSDT, 0) || req.Amount == nil || req.Amount.Sign() <= 0 || req.Decimals < 0 || req.Decimals > 18 {
		return fmt.Errorf("cryptopay credit: non-positive amount")
	}
	// A native deposit without a settlement price cannot be audited, and must
	// never be booked at the asset-independent multiplier. Fail closed; the
	// ledger leaves the deposit pending. This is enforced at order creation,
	// not on resume: a retry of an existing order uses its frozen amount and
	// must not depend on a fresh quote.
	reminted, err := ledger.ReorgedTransferAlreadyCredited(ctx, c.db, req.Chain, req.TxHash,
		req.LogIndex, req.BlockHash)
	if err != nil {
		return err
	}
	if reminted {
		return ledger.ErrReorgedDuplicateTransfer
	}
	// recharge_code is reused as a redeem code, and redeem_codes.code caps at
	// 32 characters — the raw 77-char "crypto-0x…-logIndex" form made every
	// fulfillment fail. A deterministic 24-hex-char digest of the deposit
	// identity keeps it stable across retries, unique with overwhelming
	// probability, and comfortably inside the limit.
	rechargeCode, outTradeNo := depositOrderIdentity(req.Chain, req.TxHash, req.LogIndex)

	// out_trade_no caps at 64 characters and is unique per order. A single
	// transaction can carry several Transfer logs (batch payouts), so the
	// bare tx hash would make every log after the first collide. Use the
	// same deterministic identity as recharge_code (40 hex chars) and keep
	// the canonical tx hash in payment_trade_no/snapshot for explorer links.
	order, err := c.entClient.PaymentOrder.Query().Where(paymentorder.OutTradeNoEQ(outTradeNo)).Only(ctx)
	if err == nil {
		return c.resume(ctx, req, order, rechargeCode)
	}
	if !dbent.IsNotFound(err) {
		return fmt.Errorf("cryptopay credit: find order: %w", err)
	}

	if req.Token == scanner.NativeToken {
		// New native order: the settlement basis is mandatory. A resumed order
		// never reaches this point — it short-circuits above on out_trade_no.
		price, err := decimal.NewFromString(req.NativePriceUSD)
		if err != nil || price.Sign() <= 0 || req.NativePriceAt.IsZero() {
			return fmt.Errorf("cryptopay credit: native deposit is missing its settlement price")
		}
	}
	// user_email/user_name are required columns (redundant copies so order
	// history survives user deletion); without them every insert fails and
	// the deposit loops in "pending" forever.
	user, err := c.entClient.User.Get(ctx, req.UserID)
	if err != nil {
		return fmt.Errorf("cryptopay credit: load user: %w", err)
	}
	// A user row can legitimately have no username (registered through a
	// provider that returns none, or backfilled without one). An empty string
	// violates the non-null constraint on the order snapshot, which used to
	// fail the whole credit and leave the deposit pending forever — the on-chain
	// money was already there, so the customer saw a deposit that never arrived.
	// Fall back to a deterministic display name; the real value is preserved
	// when present, and this changes only the snapshot copy, never users.
	displayName := strings.TrimSpace(user.Username)
	if displayName == "" {
		displayName = fmt.Sprintf("user-%d", req.UserID)
	}
	paidAt := time.Now()

	// Match the existing balance-order precision once, before persisting.
	// The stored order, rather than a later multiplier, is authoritative on retry.
	// A native credit arrives already truncated to this precision by the ledger;
	// Round is a no-op for it and preserves the stablecoin path.
	creditAmount := decimal.NewFromFloat(req.CreditUSDT).Round(3)
	if creditAmount.Sign() <= 0 {
		return fmt.Errorf("cryptopay credit: amount below balance precision")
	}
	snapshot := map[string]any{
		"currency":   "USD",
		"raw_amount": req.Amount.String(),
		"decimals":   req.Decimals,
		"log_index":  req.LogIndex,
		"chain":      req.Chain,
		"token":      req.Token,
		"from":       req.FromAddr,
		"to":         req.ToAddr,
		"tx":         req.TxHash,
		"block":      req.BlockNum,
	}
	if req.Token == scanner.NativeToken {
		// Freeze the settlement basis in the order itself: "which price, and
		// from when" survives config changes and later audits.
		snapshot["native_price_usd"] = req.NativePriceUSD
		snapshot["native_price_at"] = req.NativePriceAt.UTC().Format(time.RFC3339)
		snapshot["native_price_source"] = req.NativePriceSource
	}
	if rate := strings.TrimSpace(req.CreditRate); rate != "" {
		snapshot["credit_rate"] = rate
		if baseRate := strings.TrimSpace(req.CreditBaseRate); baseRate != "" {
			snapshot["credit_base_rate"] = baseRate
		}
		if !math.IsNaN(req.CreditBonusPercent) && !math.IsInf(req.CreditBonusPercent, 0) && req.CreditBonusPercent > 0 {
			snapshot["credit_bonus_percent"] = req.CreditBonusPercent
		}
		if src := strings.TrimSpace(req.CreditRateSource); src != "" {
			snapshot["credit_rate_source"] = src
		}
		if !req.CreditRateAt.IsZero() {
			snapshot["credit_rate_at"] = req.CreditRateAt.UTC().Format(time.RFC3339)
		}
	}
	paidToken := decimal.NewFromBigInt(req.Amount, -int32(req.Decimals))
	for attempt := 0; attempt < payment.MaxOrderIDAllocationAttempts; attempt++ {
		orderID, genErr := c.nextOrderID()
		if genErr != nil {
			return fmt.Errorf("cryptopay credit: %w", genErr)
		}
		order, err = c.entClient.PaymentOrder.Create().
			SetID(orderID).
			SetUserID(req.UserID).
			SetNillableSubsiteID(user.SubsiteID).
			SetUserEmail(user.Email).
			SetUserName(displayName).
			SetAmount(creditAmount.InexactFloat64()).
			SetPayAmount(paidToken.Round(3).InexactFloat64()).
			SetFeeRate(0).
			SetRechargeCode(rechargeCode).
			SetOutTradeNo(outTradeNo).
			SetPaymentType(payment.TypeCrypto).
			SetPaymentTradeNo(req.TxHash).
			SetOrderType(payment.OrderTypeBalance).
			SetProviderKey(payment.TypeCrypto).
			SetStatus(payment.OrderStatusPaid).
			SetPaidAt(paidAt).
			// expires_at is required; the deposit already happened, so the
			// expiry is moot — anchor it at the paid time.
			SetExpiresAt(paidAt).
			// client_ip / src_host are required origin fields. A chain deposit
			// has no HTTP client, so mark the source as the crypto watcher.
			SetClientIP("crypto").
			SetSrcHost("crypto").
			SetProviderSnapshot(snapshot).
			Save(ctx)
		if err == nil {
			break
		}
		if !dbent.IsConstraintError(err) {
			return fmt.Errorf("cryptopay credit: create order: %w", err)
		}
		// Another scanner may have created the same order concurrently. Load
		// that exact identity; never treat an arbitrary constraint as success.
		existing, reloadErr := c.entClient.PaymentOrder.Query().Where(paymentorder.OutTradeNoEQ(outTradeNo)).Only(ctx)
		if reloadErr == nil {
			order = existing
			break
		}
		if !dbent.IsNotFound(reloadErr) {
			return fmt.Errorf("cryptopay credit: reload concurrent order: %w", reloadErr)
		}
		// If the constraint error came from a colliding random primary key,
		// retry with a fresh random ID; otherwise return the constraint error.
		idExists, idErr := c.entClient.PaymentOrder.Query().Where(paymentorder.IDEQ(orderID)).Exist(ctx)
		if idErr == nil && idExists && attempt+1 < payment.MaxOrderIDAllocationAttempts {
			continue
		}
		return fmt.Errorf("cryptopay credit: create order: %w", err)
	}
	if order == nil {
		return fmt.Errorf("cryptopay credit: create order: exhausted %d order id attempts", payment.MaxOrderIDAllocationAttempts)
	}
	return c.resume(ctx, req, order, rechargeCode)
}

func depositOrderIdentity(chain, txHash string, logIndex int) (rechargeCode, outTradeNo string) {
	return ledger.OrderIdentity(chain, txHash, logIndex)
}

func (c *DepositCreditor) resume(ctx context.Context, req ledger.CreditRequest, order *dbent.PaymentOrder, rechargeCode string) error {
	if order.UserID != req.UserID || order.PaymentType != payment.TypeCrypto || order.OrderType != payment.OrderTypeBalance ||
		order.RechargeCode != rechargeCode || !strings.EqualFold(order.PaymentTradeNo, req.TxHash) ||
		order.Amount <= 0 || math.IsNaN(order.Amount) || math.IsInf(order.Amount, 0) {
		return fmt.Errorf("cryptopay credit: existing order identity mismatch")
	}
	for key, want := range map[string]string{"chain": req.Chain, "token": req.Token, "from": req.FromAddr, "to": req.ToAddr, "tx": req.TxHash} {
		got, ok := order.ProviderSnapshot[key].(string)
		if !ok || !strings.EqualFold(got, want) {
			return fmt.Errorf("cryptopay credit: existing order %s mismatch", key)
		}
	}
	if raw, exists := order.ProviderSnapshot["raw_amount"]; exists && raw != req.Amount.String() {
		return fmt.Errorf("cryptopay credit: existing order amount mismatch")
	}
	if c.db == nil {
		return fmt.Errorf("cryptopay credit: ledger database unavailable")
	}
	linked, err := c.db.ExecContext(ctx, `UPDATE deposit_transactions SET order_id = $1
		WHERE chain = $2 AND tx_hash = $3 AND log_index = $4
		  AND (order_id IS NULL OR order_id = $1) AND status IN ('pending', 'credited')`,
		order.ID, req.Chain, req.TxHash, req.LogIndex)
	if err != nil {
		return fmt.Errorf("cryptopay credit: link order: %w", err)
	}
	n, err := linked.RowsAffected()
	if err != nil || n != 1 {
		return fmt.Errorf("cryptopay credit: deposit is missing, resolved or linked to another order")
	}
	if order.Status == payment.OrderStatusCompleted {
		return nil
	}
	if c.fulfill == nil {
		return fmt.Errorf("cryptopay credit: fulfillment unavailable")
	}
	if err := c.fulfill(ctx, order.ID); err != nil {
		return fmt.Errorf("cryptopay credit: fulfillment: %w", err)
	}
	completed, err := c.entClient.PaymentOrder.Get(ctx, order.ID)
	if err != nil {
		return fmt.Errorf("cryptopay credit: verify completion: %w", err)
	}
	if completed.Status != payment.OrderStatusCompleted {
		return fmt.Errorf("cryptopay credit: order has not completed")
	}
	// Notify after the balance landed: a push that arrives before the credit
	// would send users looking at a balance that has not changed yet.
	if c.push != nil {
		if err := c.push.PushToUser(ctx, req.UserID, "充值到账", fmt.Sprintf("余额 +%.3f（%s）", order.Amount, req.TxHash), "deposit"); err != nil {
			// A failed push must never fail the credit that already landed.
			slog.Warn("[cryptopay] deposit push failed", "user", req.UserID, "error", err)
		}
	} else if c.bark != nil {
		if err := c.bark.SendToUser(ctx, req.UserID, bark.Notification{
			Title: "充值到账",
			Body:  fmt.Sprintf("余额 +%.3f（%s）", order.Amount, req.TxHash),
			Group: "deposit",
		}); err != nil {
			// A failed push must never fail the credit that already landed.
			slog.Warn("[cryptopay] deposit push failed", "user", req.UserID, "error", err)
		}
	}
	return nil
}

// RevokeProvisionalDeposit claws back an instant (provisional) credit after the
// chain invalidated the transaction (reorg, revert, replacement or a missing
// receipt). Returns revoked=true only when this call is the one that clawed the
// balance back (or the identity had already been revoked, which is a no-op).
// A false result leaves the deposit credited for the legacy manual-
// reconciliation path: never deduct money we cannot attribute to a frozen order.
func (c *DepositCreditor) RevokeProvisionalDeposit(ctx context.Context, chain, txHash string, logIndex int, reason string) (bool, error) {
	if c == nil || c.payments == nil {
		return false, nil
	}
	if err := mode.CheckWritable(); err != nil {
		return false, err
	}
	result, err := c.payments.RevokeProvisionalDepositCredit(ctx, service.ProvisionalDepositRevocation{
		Chain:        chain,
		TxHash:       txHash,
		LogIndex:     logIndex,
		RevokeReason: reason,
	})
	if err != nil {
		return false, err
	}
	if result == nil || !result.Revoked {
		return false, nil
	}
	// Notify after the balance moved; a push that arrives first would send the
	// user looking at a balance that has not changed yet.
	if result.UserID > 0 {
		body := fmt.Sprintf("一笔充值未最终确认，已回滚 %.3f（%s）。请重新转账或联系客服", result.Amount, strings.ToLower(txHash))
		if c.push != nil {
			if err := c.push.PushToUser(ctx, result.UserID, "充值回滚", body, "deposit"); err != nil {
				slog.Warn("[cryptopay] provisional revoke push failed", "user", result.UserID, "error", err)
			}
		} else if c.bark != nil {
			if err := c.bark.SendToUser(ctx, result.UserID, bark.Notification{
				Title: "充值回滚",
				Body:  body,
				Group: "deposit",
			}); err != nil {
				slog.Warn("[cryptopay] provisional revoke push failed", "user", result.UserID, "error", err)
			}
		}
	}
	return true, nil
}
