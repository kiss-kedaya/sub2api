package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/shopspring/decimal"
)

const (
	defaultUserPushQueueSize    = 256
	defaultUserPushWorkers      = 4
	defaultUserPushTimeout      = 10 * time.Second
	defaultUserPushCloseTimeout = 10 * time.Second
)

type userPushJob struct {
	notifier UserPushNotifier
	userID   int64
	title    string
	body     string
	group    string
	kind     string
}

// DepositCreditor turns an observed deposit into a balance top-up by
// creating a PAID order through BalanceOrderHost and reusing the host's
// fulfillment pipeline. Deterministic order identity and the host fulfillment
// lease make interrupted and concurrent attempts safe to resume.
type DepositCreditor struct {
	host    BalanceOrderHost
	db      *sql.DB
	fulfill func(context.Context, int64) error
	// orderIDGen overrides random order ID generation in tests.
	orderIDGen func() (int64, error)
	// userPush delivers per-user credit and revocation alerts via a bounded
	// asynchronous worker pool so slow Bark/Feishu HTTP calls never block
	// crediting or scanner loops. Optional.
	pushMu           sync.Mutex
	userPush         UserPushNotifier
	pushQueue        chan userPushJob
	pushCtx          context.Context
	pushCancel       context.CancelFunc
	pushWG           sync.WaitGroup
	pushStarted      bool
	pushClosed       bool
	pushTimeout      time.Duration
	pushCloseTimeout time.Duration
	pushCap          int
	pushWorkers      int
}

func NewDepositCreditor(host BalanceOrderHost, db *sql.DB) *DepositCreditor {
	return &DepositCreditor{host: host, db: db}
}

func (c *DepositCreditor) nextOrderID() (int64, error) {
	if c != nil && c.orderIDGen != nil {
		return c.orderIDGen()
	}
	if c == nil || c.host == nil {
		return 0, fmt.Errorf("balance order host unavailable")
	}
	return c.host.GenerateBalanceOrderID()
}

// SetUserPushNotifier wires the per-user notification port used after a
// deposit credit or provisional rollback commits. Optional; nil stays silent.
func (c *DepositCreditor) SetUserPushNotifier(push UserPushNotifier) {
	if c == nil {
		return
	}
	c.pushMu.Lock()
	c.userPush = push
	c.pushMu.Unlock()
}

func (c *DepositCreditor) enqueueUserPush(userID int64, title, body, group, kind string) {
	if c == nil || userID <= 0 {
		return
	}
	c.pushMu.Lock()
	notifier := c.userPush
	if notifier == nil || c.pushClosed {
		c.pushMu.Unlock()
		return
	}
	if !c.pushStarted {
		queueCap := c.pushCap
		if queueCap <= 0 {
			queueCap = defaultUserPushQueueSize
		}
		workers := c.pushWorkers
		if workers <= 0 {
			workers = defaultUserPushWorkers
		}
		timeout := c.pushTimeout
		if timeout <= 0 {
			timeout = defaultUserPushTimeout
		}
		c.pushQueue = make(chan userPushJob, queueCap)
		c.pushCtx, c.pushCancel = context.WithCancel(context.Background())
		c.pushStarted = true
		for range workers {
			c.pushWG.Add(1)
			go c.runUserPushWorker(c.pushCtx, c.pushQueue, timeout)
		}
	}
	job := userPushJob{
		notifier: notifier,
		userID:   userID,
		title:    title,
		body:     body,
		group:    group,
		kind:     kind,
	}
	select {
	case c.pushQueue <- job:
	default:
		slog.Warn("[cryptopay] user push queue full; dropping notification", "kind", kind, "user", userID)
	}
	c.pushMu.Unlock()
}

func (c *DepositCreditor) runUserPushWorker(parentCtx context.Context, queue <-chan userPushJob, timeout time.Duration) {
	defer c.pushWG.Done()
	for job := range queue {
		if parentCtx.Err() != nil {
			return
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Warn("[cryptopay] user push panicked", "kind", job.kind, "user", job.userID, "panic", r)
				}
			}()
			pushCtx, cancel := context.WithTimeout(parentCtx, timeout)
			defer cancel()
			if err := job.notifier.PushToUser(pushCtx, job.userID, job.title, job.body, job.group); err != nil {
				slog.Warn("[cryptopay] "+job.kind+" push failed", "user", job.userID, "error", err)
			}
		}()
	}
}

// Close stops accepting new user push jobs and gracefully drains any queued
// notifications up to a bounded deadline before canceling remaining in-flight
// HTTP calls so Service.Close never hangs indefinitely. Safe to call multiple
// times or on nil.
func (c *DepositCreditor) Close() {
	if c == nil {
		return
	}
	c.pushMu.Lock()
	if c.pushClosed {
		c.pushMu.Unlock()
		return
	}
	c.pushClosed = true
	started := c.pushStarted
	cancel := c.pushCancel
	closeTimeout := c.pushCloseTimeout
	if closeTimeout <= 0 {
		closeTimeout = defaultUserPushCloseTimeout
	}
	if started {
		close(c.pushQueue)
	}
	c.pushMu.Unlock()
	if !started {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.pushWG.Wait()
	}()
	timer := time.NewTimer(closeTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		slog.Warn("[cryptopay] user push drain timed out; canceling remaining pushes", "timeout", closeTimeout.String())
		if cancel != nil {
			cancel()
		}
		// Give workers a brief moment to observe context cancellation cleanly.
		grace := time.NewTimer(500 * time.Millisecond)
		defer grace.Stop()
		select {
		case <-done:
		case <-grace.C:
		}
		return
	}
	if cancel != nil {
		cancel()
	}
}

// CreditDeposit creates the order and runs fulfillment.
func (c *DepositCreditor) CreditDeposit(ctx context.Context, req ledger.CreditRequest) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if c == nil || c.host == nil {
		return fmt.Errorf("cryptopay credit: balance order host unavailable")
	}
	req.TxHash = NormalizeTxHash(req.Chain, req.TxHash)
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
	order, found, err := c.host.FindBalanceOrderByOutTradeNo(ctx, outTradeNo)
	if err != nil {
		return fmt.Errorf("cryptopay credit: find order: %w", err)
	}
	if found && order != nil {
		return c.resume(ctx, req, order, rechargeCode)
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
	user, err := c.host.LoadBalanceOrderUser(ctx, req.UserID)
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
	for attempt := 0; attempt < MaxOrderIDAllocationAttempts; attempt++ {
		orderID, genErr := c.nextOrderID()
		if genErr != nil {
			return fmt.Errorf("cryptopay credit: %w", genErr)
		}
		order, err = c.host.CreateBalanceOrder(ctx, CreateBalanceOrderRequest{
			ID:               orderID,
			UserID:           req.UserID,
			SubsiteID:        user.SubsiteID,
			UserEmail:        user.Email,
			UserName:         displayName,
			Amount:           creditAmount.InexactFloat64(),
			PayAmount:        paidToken.Round(3).InexactFloat64(),
			FeeRate:          0,
			RechargeCode:     rechargeCode,
			OutTradeNo:       outTradeNo,
			PaymentType:      BalanceOrderPaymentTypeCrypto,
			PaymentTradeNo:   req.TxHash,
			OrderType:        BalanceOrderTypeBalance,
			ProviderKey:      BalanceOrderPaymentTypeCrypto,
			Status:           BalanceOrderStatusPaid,
			PaidAt:           paidAt,
			ExpiresAt:        paidAt,
			ClientIP:         "crypto",
			SrcHost:          "crypto",
			ProviderSnapshot: snapshot,
		})
		if err == nil {
			break
		}
		if !errors.Is(err, ErrBalanceOrderConstraint) {
			return fmt.Errorf("cryptopay credit: create order: %w", err)
		}
		// Another scanner may have created the same order concurrently. Load
		// that exact identity; never treat an arbitrary constraint as success.
		existing, reloadFound, reloadErr := c.host.FindBalanceOrderByOutTradeNo(ctx, outTradeNo)
		if reloadErr != nil {
			return fmt.Errorf("cryptopay credit: reload concurrent order: %w", reloadErr)
		}
		if reloadFound && existing != nil {
			order = existing
			break
		}
		// If the constraint error came from a colliding random primary key,
		// retry with a fresh random ID; otherwise return the constraint error.
		idExists, idErr := c.host.BalanceOrderIDExists(ctx, orderID)
		if idErr == nil && idExists && attempt+1 < MaxOrderIDAllocationAttempts {
			continue
		}
		return fmt.Errorf("cryptopay credit: create order: %w", err)
	}
	if order == nil {
		return fmt.Errorf("cryptopay credit: create order: exhausted %d order id attempts", MaxOrderIDAllocationAttempts)
	}
	return c.resume(ctx, req, order, rechargeCode)
}

func depositOrderIdentity(chain, txHash string, logIndex int) (rechargeCode, outTradeNo string) {
	return ledger.OrderIdentity(chain, txHash, logIndex)
}

func (c *DepositCreditor) resume(ctx context.Context, req ledger.CreditRequest, order *BalanceOrder, rechargeCode string) error {
	if order.UserID != req.UserID || order.PaymentType != BalanceOrderPaymentTypeCrypto || order.OrderType != BalanceOrderTypeBalance ||
		order.RechargeCode != rechargeCode || !EqualTxHash(req.Chain, order.PaymentTradeNo, req.TxHash) ||
		order.Amount <= 0 || math.IsNaN(order.Amount) || math.IsInf(order.Amount, 0) {
		return fmt.Errorf("cryptopay credit: existing order identity mismatch")
	}
	for key, want := range map[string]string{"chain": req.Chain, "token": req.Token, "from": req.FromAddr, "to": req.ToAddr, "tx": req.TxHash} {
		got, ok := order.ProviderSnapshot[key].(string)
		matched := ok && strings.EqualFold(got, want)
		if ok && isSolanaChainOrFamily(req.Chain) && key != "chain" {
			if key == "token" {
				matched = EqualToken(req.Chain, got, want)
			} else {
				matched = strings.TrimSpace(got) == strings.TrimSpace(want)
			}
		}
		if !matched {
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
	if order.Status == BalanceOrderStatusCompleted {
		return nil
	}
	if err := c.runFulfillment(ctx, order.ID); err != nil {
		return fmt.Errorf("cryptopay credit: fulfillment: %w", err)
	}
	completed, err := c.host.GetBalanceOrder(ctx, order.ID)
	if err != nil {
		return fmt.Errorf("cryptopay credit: verify completion: %w", err)
	}
	if completed == nil || completed.Status != BalanceOrderStatusCompleted {
		return fmt.Errorf("cryptopay credit: order has not completed")
	}
	// Notify asynchronously after the balance landed: a push that arrives before
	// the credit would send users looking at a balance that has not changed yet,
	// and slow Bark/Feishu endpoints must never block crediting or scanning.
	c.enqueueUserPush(req.UserID, "充值到账", fmt.Sprintf("余额 +%.3f（%s）", order.Amount, req.TxHash), "deposit", "deposit")
	return nil
}

func (c *DepositCreditor) runFulfillment(ctx context.Context, orderID int64) error {
	if c.fulfill != nil {
		return c.fulfill(ctx, orderID)
	}
	if c.host == nil {
		return fmt.Errorf("fulfillment unavailable")
	}
	return c.host.ExecuteBalanceFulfillment(ctx, orderID)
}

// RevokeProvisionalDeposit claws back an instant (provisional) credit after the
// chain invalidated the transaction (reorg, revert, replacement or a missing
// receipt). Returns revoked=true only when this call is the one that clawed the
// balance back (or the identity had already been revoked, which is a no-op).
// A false result leaves the deposit credited for the legacy manual-
// reconciliation path: never deduct money we cannot attribute to a frozen order.
func (c *DepositCreditor) RevokeProvisionalDeposit(ctx context.Context, chain, txHash string, logIndex int, reason string) (bool, error) {
	if c == nil || c.host == nil {
		return false, nil
	}
	if err := mode.CheckWritable(); err != nil {
		return false, err
	}
	result, err := c.host.RevokeProvisionalDepositCredit(ctx, ProvisionalDepositRevocation{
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
	// Notify asynchronously after the balance moved; a push that arrives first
	// would send the user looking at a balance that has not changed yet.
	if result.UserID > 0 {
		body := fmt.Sprintf("一笔充值未最终确认，已回滚 %.3f（%s）。请重新转账或联系客服", result.Amount, NormalizeTxHash(chain, txHash))
		c.enqueueUserPush(result.UserID, "充值回滚", body, "deposit", "provisional revoke")
	}
	return true, nil
}
