package cryptopay

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const (
	SharedOrderStatusPending    = "pending"
	SharedOrderStatusConfirming = "confirming"
	SharedOrderStatusPaid       = "paid"
	SharedOrderStatusExpired    = "expired"
	SharedOrderStatusCancelled  = "cancelled"

	sharedOrderMaxSlotAttempts   = 100
	sharedOrderMaxBaseDecimals   = 2
	sharedOrderConfirmNoteMaxLen = 200

	// Distinct PostgreSQL two-key advisory lock namespaces.
	sharedOrderUserLockNamespace    int32 = 0x43535555 // "CSUU"
	sharedOrderConfirmLockNamespace int32 = 0x43534f43 // "CSOC"

	// Shared-order unmatched/ignored machine reason codes in deposit_transactions.
	SharedDepositReasonUnmatched   = "shared_order_unmatched"
	SharedDepositReasonExpiredLate = "shared_order_expired_late"
	SharedDepositReasonCancelled   = "shared_order_cancelled"
)

var (
	ErrSharedAddressDisabled         = errors.New("shared-address deposit mode is disabled")
	ErrSharedAddressCollision        = errors.New("shared receiving address collides with HD deposit pool, assigned address, or gas wallet")
	ErrSharedOrderInvalid            = errors.New("invalid shared order request")
	ErrSharedOrderNotFound           = errors.New("shared order not found")
	ErrSharedOrderActiveLimit        = errors.New("active shared order limit reached")
	ErrSharedOrderUserCooldown       = errors.New("please wait before creating another shared order")
	ErrSharedOrderSlotsExhausted     = errors.New("all unique amount slots are currently occupied; please try a different amount")
	ErrSharedOrderCannotCancel       = errors.New("shared order cannot be cancelled in its current status")
	ErrSharedRateUnavailable         = errors.New("USDT credit rate is temporarily unavailable")
	ErrSharedOrderAlreadyPaid        = errors.New("shared order is already paid")
	ErrSharedConfirmInvalid          = errors.New("invalid manual confirmation request")
	ErrSharedConfirmTxNotFinal       = errors.New("transaction has not reached final confirmation depth")
	ErrSharedConfirmTransferMismatch = errors.New("on-chain receipt does not contain a matching ERC-20 transfer for this order")
	ErrSharedConfirmAmbiguousLog     = errors.New("receipt contains multiple matching ERC-20 transfers; specify log_index")
	ErrSharedConfirmTxAlreadyUsed    = errors.New("transaction log has already been credited or linked to another order")
	ErrSharedConfirmOwnSender        = errors.New("transfers from system-owned wallets cannot settle shared orders")
	ErrSharedConfirmPreOrderTx       = errors.New("transaction block timestamp precedes order creation")
	ErrSharedConfirmRPCUnavailable   = errors.New("chain RPC verification is unavailable")
	ErrSharedConfirmBusy             = errors.New("another confirmation is already processing this order")
)

// SharedOrderCooldownError wraps ErrSharedOrderUserCooldown with the remaining wait seconds.
type SharedOrderCooldownError struct {
	RetryAfterSeconds int
}

func (e *SharedOrderCooldownError) Error() string {
	return fmt.Sprintf("%s (%ds remaining)", ErrSharedOrderUserCooldown.Error(), e.RetryAfterSeconds)
}

func (e *SharedOrderCooldownError) Unwrap() error { return ErrSharedOrderUserCooldown }

// SharedOrderDTO is the locked API representation for both user and admin shared-order views.
type SharedOrderDTO struct {
	ID                    int64   `json:"id"`
	OrderNo               string  `json:"order_no"`
	UserID                int64   `json:"user_id"`
	UserEmail             string  `json:"user_email,omitempty"`
	Chain                 string  `json:"chain"`
	TokenSymbol           string  `json:"token_symbol"`
	TokenContract         string  `json:"token_contract"`
	ReceiveAddress        string  `json:"receive_address"`
	BaseAmount            string  `json:"base_amount"`
	PayableAmount         string  `json:"payable_amount"`
	CreditRate            string  `json:"credit_rate"`
	CreditBaseRate        string  `json:"credit_base_rate"`
	CreditBonusPercent    string  `json:"credit_bonus_percent"`
	CreditRateSource      string  `json:"credit_rate_source"`
	ExpectedCredit        string  `json:"expected_credit"`
	Status                string  `json:"status"`
	TxHash                string  `json:"tx_hash"`
	LogIndex              int     `json:"log_index"`
	FromAddress           string  `json:"from_address"`
	BlockNumber           int64   `json:"block_number"`
	Confirmations         int     `json:"confirmations"`
	RequiredConfirmations int     `json:"required_confirmations"`
	ManualConfirmNote     string  `json:"manual_confirm_note"`
	ExpiresAt             string  `json:"expires_at"`
	PaidAt                *string `json:"paid_at"`
	CancelledAt           *string `json:"cancelled_at"`
	CreatedAt             string  `json:"created_at"`
	ServerTime            string  `json:"server_time"`
}

// CreateSharedOrderRequest carries the user's requested chain, token symbol and decimal amount string.
type CreateSharedOrderRequest struct {
	Chain  string
	Token  string
	Amount string
}

// UserSharedOrderListResult backs GET /api/v1/crypto/shared-orders.
type UserSharedOrderListResult struct {
	Items      []SharedOrderDTO `json:"items"`
	Total      int64            `json:"total"`
	ServerTime string           `json:"server_time"`
}

// UserActiveSharedOrdersResult backs GET /api/v1/crypto/shared-orders/active.
type UserActiveSharedOrdersResult struct {
	Orders     []SharedOrderDTO `json:"orders"`
	ServerTime string           `json:"server_time"`
}

// AdminSharedOrderFilter scopes GET /api/v1/admin/crypto/shared-orders.
type AdminSharedOrderFilter struct {
	Status   string
	Chain    string
	Search   string
	Page     int
	PageSize int
}

// AdminSharedOrderSummary holds the admin KPI counters for shared-address orders.
type AdminSharedOrderSummary struct {
	PendingCount    int64  `json:"pending_count"`
	ConfirmingCount int64  `json:"confirming_count"`
	PaidCount       int64  `json:"paid_count"`
	ClosedCount     int64  `json:"closed_count"`
	TotalPaidUSDT   string `json:"total_paid_usdt"`
}

// AdminSharedOrderListResult backs GET /api/v1/admin/crypto/shared-orders.
type AdminSharedOrderListResult struct {
	Items    []SharedOrderDTO        `json:"items"`
	Total    int64                   `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
	Summary  AdminSharedOrderSummary `json:"summary"`
}

// AdminConfirmSharedOrderRequest carries strict inputs for manual on-chain settlement.
type AdminConfirmSharedOrderRequest struct {
	TxHash   string
	LogIndex *int
	Note     string
}

// parseSharedBaseAmount strictly parses a positive decimal amount with at most 2 decimal places.
func parseSharedBaseAmount(raw string) (decimal.Decimal, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "eE+ \t\r\n") {
		return decimal.Zero, ErrSharedOrderInvalid
	}
	d, err := decimal.NewFromString(trimmed)
	if err != nil || d.Sign() <= 0 {
		return decimal.Zero, ErrSharedOrderInvalid
	}
	if !d.Equal(d.Round(sharedOrderMaxBaseDecimals)) {
		return decimal.Zero, ErrSharedOrderInvalid
	}
	return d, nil
}

// decimalAmountToRawUnits converts an exact decimal token amount into exact integer base units
// (amount * 10^decimals) using big.Int with zero float64 conversion.
func decimalAmountToRawUnits(amount decimal.Decimal, decimals int) (*big.Int, error) {
	if decimals < 0 || decimals > 18 {
		return nil, fmt.Errorf("invalid token decimals %d", decimals)
	}
	shifted := amount.Shift(int32(decimals))
	if !shifted.IsInteger() || shifted.Sign() <= 0 {
		return nil, fmt.Errorf("amount %s cannot be represented exactly with %d decimals", amount.String(), decimals)
	}
	raw := shifted.BigInt()
	if raw == nil || raw.Sign() <= 0 {
		return nil, fmt.Errorf("non-positive raw units for amount %s", amount.String())
	}
	return raw, nil
}

// formatSharedPayableAmount renders NUMERIC(38,18) payable amounts cleanly with at least
// 2 fractional digits (e.g. "50.100000000000000000" -> "50.10", "50.0030000..." -> "50.003").
func formatSharedPayableAmount(raw string) string {
	trimmed := trimDecimalZeros(strings.TrimSpace(raw))
	if trimmed == "" {
		return "0.00"
	}
	parts := strings.SplitN(trimmed, ".", 2)
	if len(parts) == 1 {
		return parts[0] + ".00"
	}
	frac := parts[1]
	for len(frac) < 2 {
		frac += "0"
	}
	return parts[0] + "." + frac
}

// generateSharedOrderNo mints a 128-bit CSPRNG order identifier ("CSU" + 32 uppercase hex chars).
func generateSharedOrderNo() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate shared order_no: %w", err)
	}
	return "CSU" + strings.ToUpper(hex.EncodeToString(buf[:])), nil
}

// allocateSharedOrderSlot picks a unique non-zero suffix offset in [1..maxAttempts]
// starting from a CSPRNG seed so attackers cannot request arbitrary observed mempool amounts.
func allocateSharedOrderSlot(
	baseAmount decimal.Decimal,
	stepStr string,
	tokenDecimals int,
	occupied map[string]struct{},
	startSeed int,
) (payableAmount decimal.Decimal, payableRaw *big.Int, err error) {
	stepDec, parseErr := decimal.NewFromString(strings.TrimSpace(stepStr))
	if parseErr != nil || stepDec.Sign() <= 0 {
		return decimal.Zero, nil, fmt.Errorf("%w: invalid amount_step", ErrSharedOrderInvalid)
	}
	if startSeed < 0 {
		startSeed = 0
	}
	startSeed %= sharedOrderMaxSlotAttempts
	for i := 0; i < sharedOrderMaxSlotAttempts; i++ {
		offset := ((startSeed + i) % sharedOrderMaxSlotAttempts) + 1
		candidate := baseAmount.Add(stepDec.Mul(decimal.NewFromInt(int64(offset))))
		rawUnits, convErr := decimalAmountToRawUnits(candidate, tokenDecimals)
		if convErr != nil {
			return decimal.Zero, nil, convErr
		}
		if _, taken := occupied[rawUnits.String()]; !taken {
			return candidate, rawUnits, nil
		}
	}
	return decimal.Zero, nil, ErrSharedOrderSlotsExhausted
}

func randomSlotStart() (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(sharedOrderMaxSlotAttempts))
	if err != nil {
		return 0, fmt.Errorf("csprng slot start: %w", err)
	}
	return int(n.Int64()), nil
}

func sharedOrderSlotLockKey(chain, receiveAddress, tokenContract string) string {
	return strings.ToLower(strings.TrimSpace(chain)) + "|" +
		strings.ToLower(strings.TrimSpace(receiveAddress)) + "|" +
		strings.ToLower(strings.TrimSpace(tokenContract))
}

func foldLockID(id int64) int32 {
	folded := uint64(id)
	return int32((folded ^ (folded >> 32)) & 0x7fffffff)
}

func validSharedOrderStatus(status string) bool {
	switch status {
	case SharedOrderStatusPending, SharedOrderStatusConfirming, SharedOrderStatusPaid, SharedOrderStatusExpired, SharedOrderStatusCancelled:
		return true
	default:
		return false
	}
}

// CheckSharedAddressCollisions rejects any configured shared receive_address that collides
// with crypto_address_pool, deposit_addresses, or the HD gas wallet (HotIndex=0).
func (s *Service) CheckSharedAddressCollisions(ctx context.Context, sa *CryptoSharedAddressConfig) error {
	if s == nil || sa == nil || len(sa.Chains) == 0 {
		return nil
	}
	addrSet := make(map[string]struct{}, len(sa.Chains))
	addrs := make([]string, 0, len(sa.Chains))
	for _, entry := range sa.Chains {
		addr := strings.ToLower(strings.TrimSpace(entry.ReceiveAddress))
		if addr == "" {
			continue
		}
		if _, seen := addrSet[addr]; !seen {
			addrSet[addr] = struct{}{}
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 {
		return nil
	}
	if s.wallet != nil {
		if hot, err := s.HotAddresses(ctx); err == nil && hot != nil {
			if gas := strings.ToLower(strings.TrimSpace(hot.EVM)); gas != "" {
				if _, hit := addrSet[gas]; hit {
					return ErrSharedAddressCollision
				}
			}
		}
	}
	if s.db != nil {
		var collides bool
		err := s.db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM crypto_address_pool WHERE lower(address) = ANY($1)
				UNION ALL
				SELECT 1 FROM deposit_addresses WHERE lower(address) = ANY($1)
			)`, pq.Array(addrs)).Scan(&collides)
		if err != nil {
			return fmt.Errorf("check shared address collisions: %w", err)
		}
		if collides {
			return ErrSharedAddressCollision
		}
	}
	return nil
}

// isOwnSharedSender reports whether fromAddress belongs to our HD pool/assignments,
// hot/gas wallets, or matches the shared receive address itself.
func (s *Service) isOwnSharedSender(ctx context.Context, chain, fromAddress, receiveAddress string) (bool, error) {
	from := strings.ToLower(strings.TrimSpace(fromAddress))
	if from == "" {
		return false, nil
	}
	if receiveAddress != "" && strings.EqualFold(from, strings.TrimSpace(receiveAddress)) {
		return true, nil
	}
	if s == nil {
		return false, nil
	}
	for _, own := range s.ownWalletAddresses(ctx) {
		if strings.EqualFold(from, own) {
			return true, nil
		}
	}
	if s.addresses != nil {
		resolver := newAddressResolver(s.addresses)
		isOwn, err := resolver.IsOwnAddress(ctx, chain, from)
		if err != nil {
			return false, err
		}
		if isOwn {
			return true, nil
		}
	}
	return false, nil
}

// CreateSharedOrder allocates a unique payable amount on the configured shared address
// and persists a pending order using exact decimal/big.Int arithmetic and PG advisory locks.
func (s *Service) CreateSharedOrder(ctx context.Context, userID int64, req CreateSharedOrderRequest) (*SharedOrderDTO, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil {
		return nil, ErrSharedAddressDisabled
	}
	if userID <= 0 {
		return nil, ErrSharedOrderInvalid
	}
	cfg := s.Config()
	if !cfg.SharedAddressEnabled() {
		return nil, ErrSharedAddressDisabled
	}
	sa := cfg.SharedAddress
	chain := strings.ToLower(strings.TrimSpace(req.Chain))
	if !IsEVMChain(chain) {
		return nil, fmt.Errorf("%w: unsupported chain", ErrSharedOrderInvalid)
	}
	chainCfg, ok := sa.Chains[chain]
	if !ok || !chainCfg.Enabled || !validEVMAddress(chainCfg.ReceiveAddress) {
		return nil, fmt.Errorf("%w: chain is not enabled for shared-address deposits", ErrSharedOrderInvalid)
	}
	tok, tokOK := resolveSharedChainToken(chain, req.Token)
	if !tokOK {
		return nil, fmt.Errorf("%w: unsupported token", ErrSharedOrderInvalid)
	}
	tokenEnabled := false
	for _, allowed := range chainCfg.Tokens {
		if strings.EqualFold(allowed, tok.Symbol) {
			tokenEnabled = true
			break
		}
	}
	if !tokenEnabled {
		return nil, fmt.Errorf("%w: token is not enabled on this chain", ErrSharedOrderInvalid)
	}

	baseAmount, err := parseSharedBaseAmount(req.Amount)
	if err != nil {
		return nil, err
	}
	minDec := decimal.NewFromFloat(sa.MinAmount)
	maxDec := decimal.NewFromFloat(sa.MaxAmount)
	if baseAmount.LessThan(minDec) || baseAmount.GreaterThan(maxDec) {
		return nil, fmt.Errorf("%w: amount must be between %g and %g", ErrSharedOrderInvalid, sa.MinAmount, sa.MaxAmount)
	}

	// Resolve fresh credit rate quote BEFORE acquiring DB transaction/locks (fail-closed on OKX outage).
	rateCtx, cancelRate := context.WithTimeout(ctx, usdtRatePreviewTimeout)
	rateQuote, rateErr := s.liveCreditRateProvider(cfg).Quote(rateCtx)
	cancelRate()
	if rateErr != nil {
		if errors.Is(rateErr, usdtrate.ErrUnavailable) {
			return nil, fmt.Errorf("%w: %v", ErrSharedRateUnavailable, rateErr)
		}
		return nil, fmt.Errorf("%w: %v", ErrSharedRateUnavailable, rateErr)
	}
	if rateQuote.Rate.Sign() <= 0 {
		return nil, ErrSharedRateUnavailable
	}
	creditBaseRate := rateQuote.BaseRate
	if creditBaseRate.Sign() <= 0 {
		creditBaseRate = rateQuote.Rate
	}
	creditRateAt := rateQuote.At.UTC()
	if creditRateAt.IsZero() {
		creditRateAt = time.Now().UTC()
	}
	creditRateSource := strings.TrimSpace(rateQuote.Source)
	if creditRateSource == "" {
		creditRateSource = cfg.EffectiveCreditRateMode()
	}
	bonusDec := decimal.NewFromFloat(rateQuote.BonusPercent).Round(creditBonusPrecisionScale)
	if bonusDec.Sign() < 0 {
		bonusDec = decimal.Zero
	}

	startSeed, err := randomSlotStart()
	if err != nil {
		return nil, err
	}
	orderNo, err := generateSharedOrderNo()
	if err != nil {
		return nil, err
	}

	requiredConf := cfg.Confirmations[chain]
	if requiredConf <= 0 {
		requiredConf = DefaultCryptoConfig().Confirmations[chain]
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin shared order tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Lock ordering invariant: ALWAYS acquire per-user lock before per-slot lock (deadlock-free).
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1, $2)`,
		sharedOrderUserLockNamespace, foldLockID(userID)); err != nil {
		return nil, fmt.Errorf("acquire user shared order lock: %w", err)
	}
	lockKey := sharedOrderSlotLockKey(chain, chainCfg.ReceiveAddress, tok.Contract)
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, lockKey); err != nil {
		return nil, fmt.Errorf("acquire slot shared order lock: %w", err)
	}

	var dbNow time.Time
	if err := tx.QueryRowContext(ctx, `SELECT NOW()`).Scan(&dbNow); err != nil {
		return nil, fmt.Errorf("read db clock: %w", err)
	}
	dbNow = dbNow.UTC()

	// Expire overdue pending rows for this user and for this slot.
	if _, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'expired', updated_at = NOW()
		 WHERE status = 'pending'
		   AND expires_at <= NOW()
		   AND (
		       user_id = $1
		       OR (chain = $2 AND lower(receive_address) = lower($3) AND lower(token_contract) = lower($4))
		   )`, userID, chain, chainCfg.ReceiveAddress, tok.Contract); err != nil {
		return nil, fmt.Errorf("expire overdue shared orders: %w", err)
	}

	var activeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*)
		  FROM crypto_shared_orders
		 WHERE user_id = $1 AND status IN ('pending', 'confirming')`, userID).Scan(&activeCount); err != nil {
		return nil, fmt.Errorf("count active shared orders: %w", err)
	}
	if activeCount >= sa.MaxActiveOrdersPerUser {
		return nil, ErrSharedOrderActiveLimit
	}

	if sa.UserCooldownSeconds > 0 {
		var lastClosed sql.NullTime
		if err := tx.QueryRowContext(ctx, `
			SELECT MAX(COALESCE(cancelled_at, expires_at))
			  FROM crypto_shared_orders
			 WHERE user_id = $1 AND status IN ('expired', 'cancelled')`, userID).Scan(&lastClosed); err != nil {
			return nil, fmt.Errorf("check user shared order cooldown: %w", err)
		}
		if lastClosed.Valid {
			readyAt := lastClosed.Time.UTC().Add(time.Duration(sa.UserCooldownSeconds) * time.Second)
			if dbNow.Before(readyAt) {
				remaining := int(math.Ceil(readyAt.Sub(dbNow).Seconds()))
				if remaining < 1 {
					remaining = 1
				}
				return nil, &SharedOrderCooldownError{RetryAfterSeconds: remaining}
			}
		}
	}

	var subsiteID sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT subsite_id FROM users WHERE id = $1`, userID).Scan(&subsiteID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("load user subsite: %w", err)
	}

	// Fetch all occupied raw unit slots (active OR still inside slot-reuse cooldown).
	rows, err := tx.QueryContext(ctx, `
		SELECT payable_raw_units::text
		  FROM crypto_shared_orders
		 WHERE chain = $1
		   AND lower(receive_address) = lower($2)
		   AND lower(token_contract) = lower($3)
		   AND (status IN ('pending', 'confirming') OR cooldown_until > NOW())`,
		chain, chainCfg.ReceiveAddress, tok.Contract)
	if err != nil {
		return nil, fmt.Errorf("load occupied shared slots: %w", err)
	}
	occupied := make(map[string]struct{})
	for rows.Next() {
		var rawStr string
		if scanErr := rows.Scan(&rawStr); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan occupied shared slot: %w", scanErr)
		}
		occupied[strings.TrimSpace(rawStr)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	payableAmount, payableRaw, err := allocateSharedOrderSlot(baseAmount, sa.AmountStep, tok.Decimals, occupied, startSeed)
	if err != nil {
		return nil, err
	}

	expectedCredit := payableAmount.Mul(rateQuote.Rate).Round(3)
	if expectedCredit.Sign() <= 0 {
		return nil, fmt.Errorf("%w: expected credit below precision", ErrSharedOrderInvalid)
	}

	expiresAt := dbNow.Add(time.Duration(sa.OrderTTLMinutes) * time.Minute)
	cooldownUntil := expiresAt.Add(time.Duration(sa.SlotReuseCooldownMinutes) * time.Minute)
	receiveAddr := strings.ToLower(strings.TrimSpace(chainCfg.ReceiveAddress))
	tokenContract := strings.ToLower(strings.TrimSpace(tok.Contract))

	var id int64
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `
		INSERT INTO crypto_shared_orders (
			order_no, user_id, subsite_id, chain, token_symbol, token_contract, token_decimals,
			receive_address, base_amount, payable_amount, payable_raw_units,
			credit_rate, credit_base_rate, credit_bonus_percent, credit_rate_source, credit_rate_at,
			expected_credit, status, required_confirmations, expires_at, cooldown_until
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11::numeric,
			$12, $13, $14, $15, $16,
			$17, 'pending', $18, $19, $20
		)
		RETURNING id, created_at`,
		orderNo, userID, subsiteID, chain, tok.Symbol, tokenContract, tok.Decimals,
		receiveAddr, baseAmount.String(), payableAmount.String(), payableRaw.String(),
		rateQuote.Rate.String(), creditBaseRate.String(), bonusDec.String(), creditRateSource, creditRateAt,
		expectedCredit.String(), requiredConf, expiresAt, cooldownUntil,
	).Scan(&id, &createdAt)
	if err != nil {
		return nil, fmt.Errorf("insert shared order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit shared order: %w", err)
	}

	return &SharedOrderDTO{
		ID:                    id,
		OrderNo:               orderNo,
		UserID:                userID,
		Chain:                 chain,
		TokenSymbol:           tok.Symbol,
		TokenContract:         tokenContract,
		ReceiveAddress:        receiveAddr,
		BaseAmount:            trimDecimalZeros(baseAmount.String()),
		PayableAmount:         formatSharedPayableAmount(payableAmount.String()),
		CreditRate:            trimDecimalZeros(rateQuote.Rate.String()),
		CreditBaseRate:        trimDecimalZeros(creditBaseRate.String()),
		CreditBonusPercent:    trimDecimalZeros(bonusDec.String()),
		CreditRateSource:      creditRateSource,
		ExpectedCredit:        trimDecimalZeros(expectedCredit.String()),
		Status:                SharedOrderStatusPending,
		TxHash:                "",
		LogIndex:              -1,
		FromAddress:           "",
		BlockNumber:           0,
		Confirmations:         0,
		RequiredConfirmations: requiredConf,
		ManualConfirmNote:     "",
		ExpiresAt:             expiresAt.UTC().Format(time.RFC3339),
		PaidAt:                nil,
		CancelledAt:           nil,
		CreatedAt:             createdAt.UTC().Format(time.RFC3339),
		ServerTime:            dbNow.UTC().Format(time.RFC3339),
	}, nil
}

const sharedOrderSelectColumns = `
	o.id, o.order_no, o.user_id, o.chain, o.token_symbol, o.token_contract,
	o.receive_address, o.base_amount::text, o.payable_amount::text,
	o.credit_rate::text, o.credit_base_rate::text, o.credit_bonus_percent::text,
	o.credit_rate_source, o.expected_credit::text, o.status,
	o.tx_hash, o.log_index, o.from_address, o.block_number,
	o.confirmations, o.required_confirmations, o.manual_confirm_note,
	o.expires_at, o.paid_at, o.cancelled_at, o.created_at`

func scanSharedOrderDTO(scannerRow interface{ Scan(...any) error }, includeEmail bool, serverTime string) (SharedOrderDTO, error) {
	var dto SharedOrderDTO
	var expiresAt, createdAt time.Time
	var paidAt, cancelledAt sql.NullTime
	var userEmail string
	var err error
	if includeEmail {
		err = scannerRow.Scan(
			&dto.ID, &dto.OrderNo, &dto.UserID, &dto.Chain, &dto.TokenSymbol, &dto.TokenContract,
			&dto.ReceiveAddress, &dto.BaseAmount, &dto.PayableAmount,
			&dto.CreditRate, &dto.CreditBaseRate, &dto.CreditBonusPercent,
			&dto.CreditRateSource, &dto.ExpectedCredit, &dto.Status,
			&dto.TxHash, &dto.LogIndex, &dto.FromAddress, &dto.BlockNumber,
			&dto.Confirmations, &dto.RequiredConfirmations, &dto.ManualConfirmNote,
			&expiresAt, &paidAt, &cancelledAt, &createdAt, &userEmail,
		)
	} else {
		err = scannerRow.Scan(
			&dto.ID, &dto.OrderNo, &dto.UserID, &dto.Chain, &dto.TokenSymbol, &dto.TokenContract,
			&dto.ReceiveAddress, &dto.BaseAmount, &dto.PayableAmount,
			&dto.CreditRate, &dto.CreditBaseRate, &dto.CreditBonusPercent,
			&dto.CreditRateSource, &dto.ExpectedCredit, &dto.Status,
			&dto.TxHash, &dto.LogIndex, &dto.FromAddress, &dto.BlockNumber,
			&dto.Confirmations, &dto.RequiredConfirmations, &dto.ManualConfirmNote,
			&expiresAt, &paidAt, &cancelledAt, &createdAt,
		)
	}
	if err != nil {
		return dto, err
	}
	if includeEmail {
		dto.UserEmail = userEmail
	}
	dto.BaseAmount = trimDecimalZeros(dto.BaseAmount)
	dto.PayableAmount = formatSharedPayableAmount(dto.PayableAmount)
	dto.CreditRate = trimDecimalZeros(dto.CreditRate)
	dto.CreditBaseRate = trimDecimalZeros(dto.CreditBaseRate)
	dto.CreditBonusPercent = trimDecimalZeros(dto.CreditBonusPercent)
	dto.ExpectedCredit = trimDecimalZeros(dto.ExpectedCredit)
	dto.ExpiresAt = expiresAt.UTC().Format(time.RFC3339)
	dto.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	dto.ServerTime = serverTime
	if paidAt.Valid {
		s := paidAt.Time.UTC().Format(time.RFC3339)
		dto.PaidAt = &s
	}
	if cancelledAt.Valid {
		s := cancelledAt.Time.UTC().Format(time.RFC3339)
		dto.CancelledAt = &s
	}
	return dto, nil
}

func (s *Service) dbServerTime(ctx context.Context) string {
	if s != nil && s.db != nil {
		var now time.Time
		if err := s.db.QueryRowContext(ctx, `SELECT NOW()`).Scan(&now); err == nil {
			return now.UTC().Format(time.RFC3339)
		}
	}
	return time.Now().UTC().Format(time.RFC3339)
}

func (s *Service) expireUserOverdueSharedOrders(ctx context.Context, userID int64) {
	if s == nil || s.db == nil || mode.ReadOnly() {
		return
	}
	_, _ = s.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'expired', updated_at = NOW()
		 WHERE user_id = $1 AND status = 'pending' AND expires_at <= NOW()`, userID)
}

// ExpireOverdueSharedOrders sweeps expired pending shared orders globally.
func (s *Service) ExpireOverdueSharedOrders(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil || mode.ReadOnly() {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'expired', updated_at = NOW()
		 WHERE status = 'pending' AND expires_at <= NOW()`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetActiveSharedOrders returns the caller's current pending/confirming shared orders.
func (s *Service) GetActiveSharedOrders(ctx context.Context, userID int64) (*UserActiveSharedOrdersResult, error) {
	if s == nil || s.db == nil {
		return &UserActiveSharedOrdersResult{Orders: []SharedOrderDTO{}, ServerTime: time.Now().UTC().Format(time.RFC3339)}, nil
	}
	s.expireUserOverdueSharedOrders(ctx, userID)
	serverTime := s.dbServerTime(ctx)
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+sharedOrderSelectColumns+`
		  FROM crypto_shared_orders o
		 WHERE o.user_id = $1 AND o.status IN ('pending', 'confirming')
		 ORDER BY o.created_at DESC, o.id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list active shared orders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	orders := make([]SharedOrderDTO, 0)
	for rows.Next() {
		dto, scanErr := scanSharedOrderDTO(rows, false, serverTime)
		if scanErr != nil {
			return nil, scanErr
		}
		orders = append(orders, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &UserActiveSharedOrdersResult{Orders: orders, ServerTime: serverTime}, nil
}

// ListUserSharedOrders lists the caller's recent shared orders with pagination and optional status filter.
func (s *Service) ListUserSharedOrders(ctx context.Context, userID int64, status string, limit, offset int) (*UserSharedOrderListResult, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status != "" && !validSharedOrderStatus(status) {
		return nil, fmt.Errorf("%w: invalid status filter", ErrSharedOrderInvalid)
	}
	if s == nil || s.db == nil {
		return &UserSharedOrderListResult{Items: []SharedOrderDTO{}, Total: 0, ServerTime: time.Now().UTC().Format(time.RFC3339)}, nil
	}
	s.expireUserOverdueSharedOrders(ctx, userID)
	serverTime := s.dbServerTime(ctx)

	where := " WHERE o.user_id = $1"
	args := []any{userID}
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" AND o.status = $%d", len(args))
	}

	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM crypto_shared_orders o`+where, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count user shared orders: %w", err)
	}

	query := `SELECT ` + sharedOrderSelectColumns + ` FROM crypto_shared_orders o` + where +
		fmt.Sprintf(" ORDER BY o.created_at DESC, o.id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("list user shared orders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]SharedOrderDTO, 0)
	for rows.Next() {
		dto, scanErr := scanSharedOrderDTO(rows, false, serverTime)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &UserSharedOrderListResult{Items: items, Total: total, ServerTime: serverTime}, nil
}

// GetUserSharedOrder loads one order strictly scoped to userID (returns ErrSharedOrderNotFound otherwise).
func (s *Service) GetUserSharedOrder(ctx context.Context, userID, orderID int64) (*SharedOrderDTO, error) {
	if s == nil || s.db == nil || userID <= 0 || orderID <= 0 {
		return nil, ErrSharedOrderNotFound
	}
	if !mode.ReadOnly() {
		_, _ = s.db.ExecContext(ctx, `
			UPDATE crypto_shared_orders
			   SET status = 'expired', updated_at = NOW()
			 WHERE id = $1 AND user_id = $2 AND status = 'pending' AND expires_at <= NOW()`, orderID, userID)
	}
	serverTime := s.dbServerTime(ctx)
	row := s.db.QueryRowContext(ctx, `
		SELECT `+sharedOrderSelectColumns+`
		  FROM crypto_shared_orders o
		 WHERE o.id = $1 AND o.user_id = $2`, orderID, userID)
	dto, err := scanSharedOrderDTO(row, false, serverTime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user shared order: %w", err)
	}
	return &dto, nil
}

func (s *Service) effectiveSlotReuseCooldownMinutes() int {
	cfg := s.Config()
	if cfg.SharedAddress != nil && cfg.SharedAddress.SlotReuseCooldownMinutes >= minSharedSlotReuseCooldownMinutes {
		return cfg.SharedAddress.SlotReuseCooldownMinutes
	}
	return DefaultSharedSlotReuseCooldownMinutes
}

// CancelUserSharedOrder cancels a user's own pending order (refusing confirming/paid/expired/cancelled with 409).
func (s *Service) CancelUserSharedOrder(ctx context.Context, userID, orderID int64) (*SharedOrderDTO, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || userID <= 0 || orderID <= 0 {
		return nil, ErrSharedOrderNotFound
	}
	cooldownMin := s.effectiveSlotReuseCooldownMinutes()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin cancel shared order tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	var expiresAt, dbNow time.Time
	err = tx.QueryRowContext(ctx, `
		SELECT status, expires_at, NOW()
		  FROM crypto_shared_orders
		 WHERE id = $1 AND user_id = $2
		 FOR UPDATE`, orderID, userID).Scan(&status, &expiresAt, &dbNow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock user shared order: %w", err)
	}
	if status == SharedOrderStatusPending && !dbNow.Before(expiresAt) {
		_, _ = tx.ExecContext(ctx, `UPDATE crypto_shared_orders SET status = 'expired', updated_at = NOW() WHERE id = $1 AND status = 'pending'`, orderID)
		_ = tx.Commit()
		return nil, ErrSharedOrderCannotCancel
	}
	if status != SharedOrderStatusPending {
		return nil, ErrSharedOrderCannotCancel
	}

	cooldownUntil := dbNow.UTC().Add(time.Duration(cooldownMin) * time.Minute)
	row := tx.QueryRowContext(ctx, `
		UPDATE crypto_shared_orders o
		   SET status = 'cancelled',
		       cancelled_at = $3,
		       cooldown_until = $4,
		       updated_at = NOW()
		 WHERE o.id = $1 AND o.user_id = $2 AND o.status = 'pending'
		 RETURNING `+sharedOrderSelectColumns,
		orderID, userID, dbNow.UTC(), cooldownUntil)
	dto, err := scanSharedOrderDTO(row, false, dbNow.UTC().Format(time.RFC3339))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderCannotCancel
	}
	if err != nil {
		return nil, fmt.Errorf("cancel user shared order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit cancel shared order: %w", err)
	}
	return &dto, nil
}

// AdminListSharedOrders returns paginated shared orders with user email and KPI summary.
func (s *Service) AdminListSharedOrders(ctx context.Context, filter AdminSharedOrderFilter) (*AdminSharedOrderListResult, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	status := strings.ToLower(strings.TrimSpace(filter.Status))
	if status != "" && !validSharedOrderStatus(status) {
		return nil, fmt.Errorf("%w: invalid status filter", ErrSharedOrderInvalid)
	}
	chain := strings.ToLower(strings.TrimSpace(filter.Chain))
	if chain != "" && !IsEVMChain(chain) {
		return nil, fmt.Errorf("%w: invalid chain filter", ErrSharedOrderInvalid)
	}
	search := strings.TrimSpace(filter.Search)

	if s == nil || s.db == nil {
		return &AdminSharedOrderListResult{
			Items:    []SharedOrderDTO{},
			Page:     page,
			PageSize: pageSize,
			Summary:  AdminSharedOrderSummary{TotalPaidUSDT: "0.00"},
		}, nil
	}
	if _, err := s.ExpireOverdueSharedOrders(ctx); err != nil {
		slog.Warn("[cryptopay] expire overdue shared orders before admin list failed", "error", err)
	}
	serverTime := s.dbServerTime(ctx)

	baseWhere := " WHERE 1=1"
	baseArgs := []any{}
	if chain != "" {
		baseArgs = append(baseArgs, chain)
		baseWhere += fmt.Sprintf(" AND o.chain = $%d", len(baseArgs))
	}
	if search != "" {
		baseArgs = append(baseArgs, "%"+search+"%")
		idx := len(baseArgs)
		baseWhere += fmt.Sprintf(` AND (
			o.order_no ILIKE $%d
			OR o.tx_hash ILIKE $%d
			OR o.receive_address ILIKE $%d
			OR CAST(o.user_id AS TEXT) = $%d
			OR CAST(o.payable_amount AS TEXT) ILIKE $%d
			OR COALESCE(u.email, '') ILIKE $%d
		)`, idx, idx, idx, idx+1, idx, idx)
		baseArgs = append(baseArgs, search)
	}

	var summary AdminSharedOrderSummary
	var rawTotalPaid string
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE o.status = 'pending'),
		       COUNT(*) FILTER (WHERE o.status = 'confirming'),
		       COUNT(*) FILTER (WHERE o.status = 'paid'),
		       COUNT(*) FILTER (WHERE o.status IN ('expired', 'cancelled')),
		       COALESCE(SUM(o.payable_amount) FILTER (WHERE o.status = 'paid'), 0)::text
		  FROM crypto_shared_orders o
		  LEFT JOIN users u ON u.id = o.user_id`+baseWhere, baseArgs...).Scan(
		&summary.PendingCount, &summary.ConfirmingCount, &summary.PaidCount, &summary.ClosedCount, &rawTotalPaid)
	if err != nil {
		return nil, fmt.Errorf("shared orders summary: %w", err)
	}
	summary.TotalPaidUSDT = formatSharedPayableAmount(rawTotalPaid)

	listWhere := baseWhere
	listArgs := append([]any(nil), baseArgs...)
	if status != "" {
		listArgs = append(listArgs, status)
		listWhere += fmt.Sprintf(" AND o.status = $%d", len(listArgs))
	}

	var total int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		  FROM crypto_shared_orders o
		  LEFT JOIN users u ON u.id = o.user_id`+listWhere, listArgs...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count admin shared orders: %w", err)
	}

	offset := (page - 1) * pageSize
	query := `SELECT ` + sharedOrderSelectColumns + `, COALESCE(u.email, '')
		  FROM crypto_shared_orders o
		  LEFT JOIN users u ON u.id = o.user_id` + listWhere +
		fmt.Sprintf(" ORDER BY o.id DESC LIMIT $%d OFFSET $%d", len(listArgs)+1, len(listArgs)+2)
	rows, err := s.db.QueryContext(ctx, query, append(listArgs, pageSize, offset)...)
	if err != nil {
		return nil, fmt.Errorf("list admin shared orders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]SharedOrderDTO, 0)
	for rows.Next() {
		dto, scanErr := scanSharedOrderDTO(rows, true, serverTime)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &AdminSharedOrderListResult{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Summary:  summary,
	}, nil
}

// AdminCancelSharedOrder cancels a pending shared order on behalf of an administrator.
func (s *Service) AdminCancelSharedOrder(ctx context.Context, adminID, orderID int64, note string) (*SharedOrderDTO, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || adminID <= 0 || orderID <= 0 {
		return nil, ErrSharedOrderInvalid
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > sharedOrderConfirmNoteMaxLen {
		return nil, fmt.Errorf("%w: note exceeds %d characters", ErrSharedOrderInvalid, sharedOrderConfirmNoteMaxLen)
	}
	cooldownMin := s.effectiveSlotReuseCooldownMinutes()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin admin cancel shared order tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	var dbNow time.Time
	err = tx.QueryRowContext(ctx, `SELECT status, NOW() FROM crypto_shared_orders WHERE id = $1 FOR UPDATE`, orderID).Scan(&status, &dbNow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock admin shared order: %w", err)
	}
	if status != SharedOrderStatusPending {
		return nil, ErrSharedOrderCannotCancel
	}
	cooldownUntil := dbNow.UTC().Add(time.Duration(cooldownMin) * time.Minute)
	if _, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'cancelled',
		       cancelled_at = $2,
		       cooldown_until = $3,
		       manual_confirm_note = CASE WHEN $4 <> '' THEN $4 ELSE manual_confirm_note END,
		       updated_at = NOW()
		 WHERE id = $1 AND status = 'pending'`, orderID, dbNow.UTC(), cooldownUntil, note); err != nil {
		return nil, fmt.Errorf("admin cancel shared order: %w", err)
	}
	row := tx.QueryRowContext(ctx, `
		SELECT `+sharedOrderSelectColumns+`, COALESCE(u.email, '')
		  FROM crypto_shared_orders o
		  LEFT JOIN users u ON u.id = o.user_id
		 WHERE o.id = $1`, orderID)
	dto, err := scanSharedOrderDTO(row, true, dbNow.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	slog.Info("[cryptopay] admin cancelled shared order", "admin_id", adminID, "order_id", orderID, "order_no", dto.OrderNo)
	return &dto, nil
}

type sharedOrderSettlementRow struct {
	id                    int64
	orderNo               string
	userID                int64
	chain                 string
	tokenSymbol           string
	tokenContract         string
	tokenDecimals         int
	receiveAddress        string
	payableAmount         string
	payableRawUnits       string
	creditRate            string
	creditBaseRate        string
	creditBonusPercent    string
	creditRateSource      string
	creditRateAt          time.Time
	expectedCredit        string
	status                string
	txHash                string
	logIndex              int
	requiredConfirmations int
	expiresAt             time.Time
	createdAt             time.Time
}

func (s *Service) trySharedOrderConfirmLock(ctx context.Context, orderID int64) (func() error, error) {
	if s.db == nil {
		return nil, errors.New("database unavailable")
	}
	if s.db.Stats().MaxOpenConnections == 1 {
		return nil, errors.New("shared order confirmation requires at least two database connections")
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("shared order lock connection: %w", err)
	}
	discard := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`,
		sharedOrderConfirmLockNamespace, foldLockID(orderID)).Scan(&locked); err != nil {
		discard()
		return nil, fmt.Errorf("acquire shared order lock: %w", err)
	}
	if !locked {
		return nil, conn.Close()
	}
	return func() error {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var unlocked bool
		err := conn.QueryRowContext(cleanup, `SELECT pg_advisory_unlock($1, $2)`,
			sharedOrderConfirmLockNamespace, foldLockID(orderID)).Scan(&unlocked)
		if err != nil || !unlocked {
			discard()
			if err == nil {
				err = errors.New("shared order advisory lock was not held")
			}
			return err
		}
		return conn.Close()
	}, nil
}

// AdminConfirmSharedOrder verifies a live on-chain finalized ERC-20 transfer via RPC
// (receipt, canonical block, block timestamp, finality, official contract, exact recipient
// and raw uint256 value, non-own sender, and global (chain, tx_hash, log_index) dedup)
// and settles the shared order through DepositCreditor.CreditDeposit using its frozen rate.
func (s *Service) AdminConfirmSharedOrder(ctx context.Context, adminID, orderID int64, req AdminConfirmSharedOrderRequest) (*SharedOrderDTO, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || s.creditor == nil {
		return nil, ErrSharedConfirmRPCUnavailable
	}
	if adminID <= 0 || orderID <= 0 {
		return nil, ErrSharedConfirmInvalid
	}
	txHash := strings.ToLower(strings.TrimSpace(req.TxHash))
	if !canonicalTxHash(txHash) {
		return nil, fmt.Errorf("%w: tx_hash must be a valid 0x-prefixed 32-byte hex hash", ErrSharedConfirmInvalid)
	}
	if req.LogIndex != nil && *req.LogIndex < 0 {
		return nil, fmt.Errorf("%w: log_index must be non-negative", ErrSharedConfirmInvalid)
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > sharedOrderConfirmNoteMaxLen {
		return nil, fmt.Errorf("%w: note exceeds %d characters", ErrSharedConfirmInvalid, sharedOrderConfirmNoteMaxLen)
	}

	release, err := s.trySharedOrderConfirmLock(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if release == nil {
		return nil, ErrSharedConfirmBusy
	}
	defer func() {
		if relErr := release(); relErr != nil {
			slog.Warn("[cryptopay] shared order confirm lock release failed", "order_id", orderID, "error", relErr)
		}
	}()

	order, err := s.loadSharedOrderForSettlement(ctx, orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load shared order: %w", err)
	}
	if order.status == SharedOrderStatusPaid {
		return nil, ErrSharedOrderAlreadyPaid
	}
	if !IsEVMChain(order.chain) {
		return nil, ErrSharedConfirmInvalid
	}
	watchedDecimals, watched := watchedTokenDecimals(order.chain, order.tokenContract)
	if !watched || strings.EqualFold(order.tokenContract, scanner.NativeToken) || watchedDecimals != order.tokenDecimals {
		return nil, fmt.Errorf("%w: order token contract is not on the official allowlist", ErrSharedConfirmInvalid)
	}
	wantRaw, ok := new(big.Int).SetString(strings.TrimSpace(order.payableRawUnits), 10)
	if !ok || wantRaw.Sign() <= 0 {
		return nil, fmt.Errorf("%w: invalid stored payable_raw_units", ErrSharedConfirmInvalid)
	}

	// Mandatory live RPC verification (never skipped).
	basePool, err := s.depositPool(order.chain)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
	}
	verifyCtx, cancelVerify := context.WithTimeout(ctx, depositConfirmVerifyTimeout)
	defer cancelVerify()
	pool, err := scanner.VerifiedChainPool(verifyCtx, basePool, order.chain)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
	}
	receipt, err := scanner.VerifyTransaction(verifyCtx, pool, txHash)
	if err != nil {
		switch {
		case errors.Is(err, scanner.ErrTransactionReverted):
			return nil, fmt.Errorf("%w: transaction reverted on chain", ErrSharedConfirmTransferMismatch)
		case errors.Is(err, scanner.ErrReceiptNotFound):
			return nil, fmt.Errorf("%w: transaction receipt not found on chain", ErrSharedConfirmTransferMismatch)
		default:
			return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
		}
	}
	blockTime, err := scanner.VerifyCanonicalBlockTimestamp(verifyCtx, pool, receipt)
	if err != nil {
		if errors.Is(err, scanner.ErrNonCanonicalBlock) {
			return nil, fmt.Errorf("%w: receipt block is not canonical", ErrSharedConfirmTransferMismatch)
		}
		return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
	}
	if blockTime.IsZero() {
		return nil, fmt.Errorf("%w: block timestamp missing from RPC header", ErrSharedConfirmRPCUnavailable)
	}
	if blockTime.Before(order.createdAt.UTC().Truncate(time.Second)) {
		return nil, ErrSharedConfirmPreOrderTx
	}

	requiredConf := order.requiredConfirmations
	if requiredConf <= 0 {
		cfg := s.Config()
		requiredConf = cfg.Confirmations[order.chain]
		if requiredConf <= 0 {
			requiredConf = DefaultCryptoConfig().Confirmations[order.chain]
		}
	}
	final, err := scanner.TransactionIsFinalForChain(verifyCtx, pool, order.chain, receipt.BlockNumber, uint64(requiredConf))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
	}
	if !final {
		return nil, ErrSharedConfirmTxNotFinal
	}

	transfers, err := scanner.ExtractReceiptTransfers(order.chain, receipt)
	if err != nil {
		return nil, ErrSharedConfirmTransferMismatch
	}
	var matched []scanner.Transfer
	for _, tr := range transfers {
		if !strings.EqualFold(tr.Token, order.tokenContract) ||
			!strings.EqualFold(tr.To, order.receiveAddress) ||
			tr.Amount == nil || tr.Amount.Cmp(wantRaw) != 0 {
			continue
		}
		if req.LogIndex != nil && tr.LogIndex != *req.LogIndex {
			continue
		}
		tr.BlockTimestamp = blockTime
		tr.Decimals = order.tokenDecimals
		matched = append(matched, tr)
	}
	if len(matched) == 0 {
		return nil, ErrSharedConfirmTransferMismatch
	}
	if len(matched) > 1 {
		return nil, ErrSharedConfirmAmbiguousLog
	}
	transfer := matched[0]

	ownSender, err := s.isOwnSharedSender(ctx, order.chain, transfer.From, order.receiveAddress)
	if err != nil {
		return nil, fmt.Errorf("check own sender: %w", err)
	}
	if ownSender {
		return nil, ErrSharedConfirmOwnSender
	}

	// Atomically claim the global (chain, tx_hash, log_index) across deposit_transactions & crypto_shared_orders.
	depositTxID, err := s.claimSharedManualConfirm(ctx, order, transfer, requiredConf, adminID, note)
	if err != nil {
		return nil, err
	}

	// Credit balance using the order's frozen rate & expected_credit via the existing fulfillment pipeline.
	processCtx, cancelProcess := context.WithTimeout(context.WithoutCancel(ctx), depositConfirmProcessTimeout)
	defer cancelProcess()
	if err := s.creditBoundSharedOrder(processCtx, order, transfer, depositTxID, requiredConf); err != nil {
		return nil, err
	}

	serverTime := s.dbServerTime(processCtx)
	row := s.db.QueryRowContext(processCtx, `
		SELECT `+sharedOrderSelectColumns+`, COALESCE(u.email, '')
		  FROM crypto_shared_orders o
		  LEFT JOIN users u ON u.id = o.user_id
		 WHERE o.id = $1`, order.id)
	dto, err := scanSharedOrderDTO(row, true, serverTime)
	if err != nil {
		return nil, err
	}
	slog.Info("[cryptopay] admin manually confirmed shared order",
		"admin_id", adminID, "order_id", order.id, "order_no", order.orderNo,
		"chain", order.chain, "tx_hash", transfer.TxHash, "log_index", transfer.LogIndex,
		"note", cleanText(note, sharedOrderConfirmNoteMaxLen))
	return &dto, nil
}

func (s *Service) loadSharedOrderForSettlement(ctx context.Context, orderID int64) (sharedOrderSettlementRow, error) {
	var r sharedOrderSettlementRow
	err := s.db.QueryRowContext(ctx, `
		SELECT id, order_no, user_id, chain, token_symbol, token_contract, token_decimals,
		       receive_address, payable_amount::text, payable_raw_units::text,
		       credit_rate::text, credit_base_rate::text, credit_bonus_percent::text,
		       credit_rate_source, credit_rate_at, expected_credit::text, status,
		       tx_hash, log_index, required_confirmations, expires_at, created_at
		  FROM crypto_shared_orders
		 WHERE id = $1`, orderID).Scan(
		&r.id, &r.orderNo, &r.userID, &r.chain, &r.tokenSymbol, &r.tokenContract, &r.tokenDecimals,
		&r.receiveAddress, &r.payableAmount, &r.payableRawUnits,
		&r.creditRate, &r.creditBaseRate, &r.creditBonusPercent,
		&r.creditRateSource, &r.creditRateAt, &r.expectedCredit, &r.status,
		&r.txHash, &r.logIndex, &r.requiredConfirmations, &r.expiresAt, &r.createdAt,
	)
	return r, err
}

func (s *Service) claimSharedManualConfirm(
	ctx context.Context,
	order sharedOrderSettlementRow,
	transfer scanner.Transfer,
	requiredConf int,
	adminID int64,
	note string,
) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin manual shared claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Ensure no other shared order already claims this (chain, tx_hash, log_index).
	var otherOrderID int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3 AND id <> $4`,
		order.chain, transfer.TxHash, transfer.LogIndex, order.id).Scan(&otherOrderID)
	if err == nil {
		return 0, ErrSharedConfirmTxAlreadyUsed
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("check shared order tx uniqueness: %w", err)
	}

	// Ensure or reopen deposit_transactions row for (chain, tx_hash, log_index).
	amountStr := decimal.NewFromBigInt(transfer.Amount, -int32(order.tokenDecimals)).String()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO deposit_transactions
		    (chain, tx_hash, log_index, from_address, to_address, token, amount, block_number, block_hash, status, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', 'manual_shared_confirm')
		ON CONFLICT (chain, tx_hash, log_index) DO NOTHING`,
		order.chain, transfer.TxHash, transfer.LogIndex,
		transfer.From, transfer.To, transfer.Token, amountStr,
		transfer.BlockNumber, transfer.BlockHash)
	if err != nil {
		return 0, fmt.Errorf("insert deposit_transactions for manual shared confirm: %w", err)
	}

	var depID int64
	var depStatus, depReason, depTo string
	var depOrderID sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT id, status, COALESCE(reason, ''), to_address, order_id
		  FROM deposit_transactions
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3
		 FOR UPDATE`,
		order.chain, transfer.TxHash, transfer.LogIndex).Scan(&depID, &depStatus, &depReason, &depTo, &depOrderID)
	if err != nil {
		return 0, fmt.Errorf("lock deposit_transactions for manual shared confirm: %w", err)
	}
	if !strings.EqualFold(depTo, order.receiveAddress) {
		return 0, ErrSharedConfirmTxAlreadyUsed
	}
	switch depStatus {
	case "pending":
		if depOrderID.Valid && (!strings.EqualFold(order.txHash, transfer.TxHash) || order.logIndex != transfer.LogIndex) {
			return 0, ErrSharedConfirmTxAlreadyUsed
		}
	case "ignored":
		if depOrderID.Valid || (depReason != SharedDepositReasonUnmatched && depReason != SharedDepositReasonExpiredLate && depReason != SharedDepositReasonCancelled) {
			return 0, ErrSharedConfirmTxAlreadyUsed
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'pending', reason = 'manual_shared_confirm', last_attempt_at = NOW()
			 WHERE id = $1 AND status = 'ignored' AND order_id IS NULL`, depID); err != nil {
			return 0, fmt.Errorf("reopen ignored shared deposit: %w", err)
		}
	default:
		// credited / reverted / dead_letter can never be manually re-credited.
		return 0, ErrSharedConfirmTxAlreadyUsed
	}

	// Bind tx onto crypto_shared_orders WITHOUT altering status (avoids colliding with
	// uq_crypto_shared_orders_active_slot when confirming an expired/cancelled order,
	// while uq_crypto_shared_orders_tx_log enforces global uniqueness on the tx log).
	res, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET tx_hash = $2,
		       log_index = $3,
		       from_address = $4,
		       block_number = $5,
		       block_hash = $6,
		       block_timestamp = $7,
		       confirmations = $8,
		       required_confirmations = CASE WHEN $8 > required_confirmations THEN $8 ELSE required_confirmations END,
		       deposit_tx_id = $9,
		       manual_confirmed_by = $10,
		       manual_confirm_note = $11,
		       updated_at = NOW()
		 WHERE id = $1
		   AND status IN ('pending', 'confirming', 'expired', 'cancelled')
		   AND (tx_hash = '' OR (lower(tx_hash) = lower($2) AND log_index = $3))`,
		order.id, transfer.TxHash, transfer.LogIndex, transfer.From,
		transfer.BlockNumber, transfer.BlockHash, transfer.BlockTimestamp.UTC(),
		requiredConf, depID, adminID, note)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			return 0, ErrSharedConfirmTxAlreadyUsed
		}
		return 0, fmt.Errorf("bind shared order tx: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != 1 {
		return 0, ErrSharedOrderAlreadyPaid
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit manual shared claim: %w", err)
	}
	return depID, nil
}

// creditBoundSharedOrder credits the user via DepositCreditor.CreditDeposit using the order's
// frozen rate and expected_credit, then transitions deposit_transactions -> credited and
// crypto_shared_orders -> paid (without triggering autoGas).
func (s *Service) creditBoundSharedOrder(
	ctx context.Context,
	order sharedOrderSettlementRow,
	transfer scanner.Transfer,
	depositTxID int64,
	requiredConf int,
) error {
	expectedDec, err := decimal.NewFromString(strings.TrimSpace(order.expectedCredit))
	if err != nil || expectedDec.Sign() <= 0 {
		return fmt.Errorf("invalid frozen expected_credit on shared order %d", order.id)
	}
	creditUSDT, _ := expectedDec.Round(3).Float64()
	if creditUSDT <= 0 || math.IsNaN(creditUSDT) || math.IsInf(creditUSDT, 0) {
		return fmt.Errorf("shared order %d credit below balance precision", order.id)
	}
	var bonusFloat float64
	if bonusDec, parseErr := decimal.NewFromString(strings.TrimSpace(order.creditBonusPercent)); parseErr == nil && bonusDec.Sign() > 0 {
		bonusFloat, _ = bonusDec.Float64()
	}

	req := ledger.CreditRequest{
		UserID:             order.userID,
		Chain:              order.chain,
		TxHash:             strings.ToLower(transfer.TxHash),
		LogIndex:           transfer.LogIndex,
		BlockHash:          transfer.BlockHash,
		Token:              strings.ToLower(order.tokenContract),
		Amount:             new(big.Int).Set(transfer.Amount),
		Decimals:           order.tokenDecimals,
		CreditUSDT:         creditUSDT,
		FromAddr:           strings.ToLower(transfer.From),
		ToAddr:             strings.ToLower(order.receiveAddress),
		BlockNum:           transfer.BlockNumber,
		CreditRate:         trimDecimalZeros(order.creditRate),
		CreditBaseRate:     trimDecimalZeros(order.creditBaseRate),
		CreditBonusPercent: bonusFloat,
		CreditRateSource:   order.creditRateSource,
		CreditRateAt:       order.creditRateAt.UTC(),
	}
	if err := s.creditor.CreditDeposit(ctx, req); err != nil {
		return fmt.Errorf("credit shared order %d: %w", order.id, err)
	}

	// Mark deposit_transactions credited (provisional=false) and read back linked payment_order_id.
	var paymentOrderID sql.NullInt64
	err = s.db.QueryRowContext(ctx, `
		UPDATE deposit_transactions
		   SET status = 'credited',
		       provisional = FALSE,
		       confirmations = $4,
		       credited_at = COALESCE(credited_at, CURRENT_TIMESTAMP)
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3 AND status IN ('pending', 'credited')
		 RETURNING order_id`,
		order.chain, strings.ToLower(transfer.TxHash), transfer.LogIndex, requiredConf).Scan(&paymentOrderID)
	if err != nil {
		return fmt.Errorf("finalize shared deposit_transactions: %w", err)
	}

	if _, err := s.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'paid',
		       payment_order_id = COALESCE($2, payment_order_id),
		       deposit_tx_id = CASE WHEN $3 > 0 THEN $3 ELSE deposit_tx_id END,
		       confirmations = $4,
		       paid_at = COALESCE(paid_at, NOW()),
		       updated_at = NOW()
		 WHERE id = $1 AND status <> 'paid'`,
		order.id, paymentOrderID, depositTxID, requiredConf); err != nil {
		return fmt.Errorf("finalize shared order paid: %w", err)
	}
	return nil
}

// listActiveSharedOrderReceiveAddresses returns distinct receive addresses of in-flight or
// recently expired (within 15m) shared orders on chain so rotating the admin shared address
// never orphans in-flight payments.
func (s *Service) listActiveSharedOrderReceiveAddresses(ctx context.Context, chain string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT lower(receive_address)
		  FROM crypto_shared_orders
		 WHERE chain = $1
		   AND (
		       status IN ('pending', 'confirming')
		       OR expires_at >= NOW() - INTERVAL '15 minutes'
		   )`, chain)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var addr string
		if scanErr := rows.Scan(&addr); scanErr != nil {
			return nil, scanErr
		}
		if validEVMAddress(addr) {
			out = append(out, addr)
		}
	}
	return out, rows.Err()
}

// isSharedOrderReceiveAddress checks whether (chain, toAddress) is a currently configured
// shared receiving address or belongs to an in-flight / recently expired shared order.
func (s *Service) isSharedOrderReceiveAddress(ctx context.Context, cfg CryptoConfig, chain, toAddress string) (bool, error) {
	to := strings.ToLower(strings.TrimSpace(toAddress))
	if to == "" {
		return false, nil
	}
	if cfg.SharedAddress != nil {
		if entry, ok := cfg.SharedAddress.Chains[chain]; ok && strings.EqualFold(strings.TrimSpace(entry.ReceiveAddress), to) {
			return true, nil
		}
	}
	if s == nil || s.db == nil || cfg.SharedAddress == nil {
		return false, nil
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			  FROM crypto_shared_orders
			 WHERE chain = $1
			   AND lower(receive_address) = lower($2)
			   AND (status IN ('pending', 'confirming') OR expires_at >= NOW() - INTERVAL '15 minutes')
		)`, chain, to).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}
