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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/Wei-Shaw/sub2api/internal/payment"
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
	sharedAddrCacheTTL           = 15 * time.Second

	sharedOrderUserLockNamespace    int32 = 0x43535555 // "CSUU"
	sharedOrderConfirmLockNamespace int32 = 0x43534f43 // "CSOC"

	SharedDepositReasonUnmatched   = "shared_order_unmatched"
	SharedDepositReasonExpiredLate = "shared_order_expired_late"
	SharedDepositReasonCancelled   = "shared_order_cancelled"
)

var (
	ErrSharedAddressDisabled         = errors.New("shared-address deposit mode is disabled")
	ErrSharedAddressCollision        = errors.New("shared receiving address collides with HD deposit pool, assigned address, or gas wallet")
	ErrSharedActiveOrdersNeedRPC     = errors.New("cannot remove RPC endpoints for chains with active shared orders")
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

// SharedOrderCooldownError wraps ErrSharedOrderUserCooldown with remaining wait seconds.
type SharedOrderCooldownError struct{ RetryAfterSeconds int }

func (e *SharedOrderCooldownError) Error() string {
	return fmt.Sprintf("%s (%ds remaining)", ErrSharedOrderUserCooldown.Error(), e.RetryAfterSeconds)
}
func (e *SharedOrderCooldownError) Unwrap() error { return ErrSharedOrderUserCooldown }

// SharedOrderDTO is the locked API contract for both user and admin shared-order views.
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
	ServerTime            string  `json:"server_time,omitempty"`
}

type CreateSharedOrderRequest struct {
	Chain  string
	Token  string
	Amount string
}

type UserSharedOrderListResult struct {
	Items      []SharedOrderDTO `json:"items"`
	Total      int64            `json:"total"`
	ServerTime string           `json:"server_time"`
}

type UserActiveSharedOrdersResult struct {
	Orders     []SharedOrderDTO `json:"orders"`
	ServerTime string           `json:"server_time"`
}

type AdminSharedOrderFilter struct {
	Status   string
	Chain    string
	Search   string
	Page     int
	PageSize int
}

type AdminSharedOrderSummary struct {
	PendingCount    int64  `json:"pending_count"`
	ConfirmingCount int64  `json:"confirming_count"`
	PaidCount       int64  `json:"paid_count"`
	ClosedCount     int64  `json:"closed_count"`
	TotalPaidUSDT   string `json:"total_paid_usdt"`
}

type AdminSharedOrderListResult struct {
	Items    []SharedOrderDTO        `json:"items"`
	Total    int64                   `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
	Summary  AdminSharedOrderSummary `json:"summary"`
}

type AdminConfirmSharedOrderRequest struct {
	TxHash   string
	LogIndex *int
	Note     string
}

// sharedChainAddrCache holds per-chain active/recent shared receive addresses and
// token contracts with a short TTL so scanner hot paths do O(1) zero-PG lookups.
type sharedChainAddrCache struct {
	mu      sync.RWMutex
	entries map[string]sharedChainAddrState
}

type sharedChainAddrState struct {
	expiresAt   time.Time
	activeCount int
	addrs       map[string]struct{}
	addrTokens  map[string]struct{} // "lower(addr)|lower(contract)"
}

func (s *Service) invalidateSharedAddrCache(chain string) {
	if s == nil {
		return
	}
	s.sharedAddrCache.mu.Lock()
	defer s.sharedAddrCache.mu.Unlock()
	if chain == "" {
		s.sharedAddrCache.entries = nil
		return
	}
	delete(s.sharedAddrCache.entries, strings.ToLower(strings.TrimSpace(chain)))
}

func (s *Service) sharedChainState(ctx context.Context, cfg CryptoConfig, chain string) (sharedChainAddrState, error) {
	chain = strings.ToLower(strings.TrimSpace(chain))
	now := time.Now()
	if s != nil {
		s.sharedAddrCache.mu.RLock()
		if cached, ok := s.sharedAddrCache.entries[chain]; ok && now.Before(cached.expiresAt) {
			s.sharedAddrCache.mu.RUnlock()
			return cached, nil
		}
		s.sharedAddrCache.mu.RUnlock()
	}

	state := sharedChainAddrState{
		expiresAt:  now.Add(sharedAddrCacheTTL),
		addrs:      make(map[string]struct{}),
		addrTokens: make(map[string]struct{}),
	}
	if cfg.SharedAddress != nil {
		if entry, ok := cfg.SharedAddress.Chains[chain]; ok && validEVMAddress(entry.ReceiveAddress) {
			addr := strings.ToLower(strings.TrimSpace(entry.ReceiveAddress))
			state.addrs[addr] = struct{}{}
			if entry.Enabled {
				for _, sym := range entry.Tokens {
					if tok, tokOK := resolveSharedChainToken(chain, sym); tokOK {
						state.addrTokens[addr+"|"+strings.ToLower(tok.Contract)] = struct{}{}
					}
				}
			}
		}
	}
	if s != nil && s.db != nil && cfg.SharedAddress != nil {
		rows, err := s.db.QueryContext(ctx, `
			SELECT lower(receive_address), lower(token_contract), 1
			  FROM crypto_shared_orders
			 WHERE chain = $1 AND status IN ('pending', 'confirming')
			UNION ALL
			SELECT lower(receive_address), lower(token_contract), 0
			  FROM crypto_shared_orders
			 WHERE chain = $1
			   AND status NOT IN ('pending', 'confirming')
			   AND expires_at >= NOW() - INTERVAL '125 minutes'
			   AND GREATEST(cooldown_until, expires_at + INTERVAL '15 minutes') >= NOW()`, chain)
		if err != nil {
			return state, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var addr, contract string
			var active int
			if scanErr := rows.Scan(&addr, &contract, &active); scanErr != nil {
				return state, scanErr
			}
			if validEVMAddress(addr) {
				state.addrs[addr] = struct{}{}
				if contract != "" {
					state.addrTokens[addr+"|"+contract] = struct{}{}
				}
				state.activeCount += active
			}
		}
		if err := rows.Err(); err != nil {
			return state, err
		}
	}
	if s != nil {
		s.sharedAddrCache.mu.Lock()
		if s.sharedAddrCache.entries == nil {
			s.sharedAddrCache.entries = make(map[string]sharedChainAddrState)
		}
		s.sharedAddrCache.entries[chain] = state
		s.sharedAddrCache.mu.Unlock()
	}
	return state, nil
}

// CheckActiveSharedOrderRPCs rejects saving a config that removes all usable RPC
// endpoints for any EVM chain that still has pending or confirming shared orders.
func (s *Service) CheckActiveSharedOrderRPCs(ctx context.Context, cfg CryptoConfig) error {
	if s == nil || s.db == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT chain FROM crypto_shared_orders WHERE status IN ('pending', 'confirming')`)
	if err != nil {
		return fmt.Errorf("query active shared order chains for rpc check: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var missing []string
	for rows.Next() {
		var chain string
		if err := rows.Scan(&chain); err != nil {
			return fmt.Errorf("scan active shared order chain for rpc check: %w", err)
		}
		chain = strings.ToLower(strings.TrimSpace(chain))
		if IsEVMChain(chain) && !hasConfiguredRPCEndpoint(cfg.RPC[chain]) {
			missing = append(missing, chain)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate active shared order chains for rpc check: %w", err)
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("%w: %s", ErrSharedActiveOrdersNeedRPC, strings.Join(missing, ", "))
	}
	return nil
}

// activeSharedOrderChains returns EVM chains that still have in-flight pending/confirming
// orders and configured RPC so disabling shared_address never strands active orders.
func (s *Service) activeSharedOrderChains(ctx context.Context, cfg CryptoConfig) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT chain FROM crypto_shared_orders WHERE status IN ('pending', 'confirming')`)
	if err != nil {
		return nil, fmt.Errorf("query active shared order chains: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var chain string
		if err := rows.Scan(&chain); err != nil {
			return nil, fmt.Errorf("scan active shared order chain: %w", err)
		}
		chain = strings.ToLower(strings.TrimSpace(chain))
		if IsEVMChain(chain) && hasConfiguredRPCEndpoint(cfg.RPC[chain]) {
			out = append(out, chain)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active shared order chains: %w", err)
	}
	return out, nil
}

func parseSharedBaseAmount(raw string) (decimal.Decimal, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "eE+ \t\r\n") {
		return decimal.Zero, ErrSharedOrderInvalid
	}
	d, err := decimal.NewFromString(trimmed)
	if err != nil || d.Sign() <= 0 || !d.Equal(d.Round(sharedOrderMaxBaseDecimals)) {
		return decimal.Zero, ErrSharedOrderInvalid
	}
	return d, nil
}

func decimalAmountToRawUnits(amount decimal.Decimal, decimals int) (*big.Int, error) {
	if decimals < 0 || decimals > 18 {
		return nil, fmt.Errorf("invalid token decimals %d", decimals)
	}
	shifted := amount.Shift(int32(decimals))
	if !shifted.IsInteger() || shifted.Sign() <= 0 {
		return nil, fmt.Errorf("amount %s cannot be represented with %d decimals", amount.String(), decimals)
	}
	raw := shifted.BigInt()
	if raw == nil || raw.Sign() <= 0 {
		return nil, fmt.Errorf("non-positive raw units for amount %s", amount.String())
	}
	return raw, nil
}

func formatSharedPayableAmount(raw string) string {
	trimmed := trimDecimalZeros(strings.TrimSpace(raw))
	if trimmed == "" {
		return "0.00"
	}
	parts := strings.SplitN(trimmed, ".", 2)
	if len(parts) == 1 {
		return parts[0] + ".00"
	}
	for len(parts[1]) < 2 {
		parts[1] += "0"
	}
	return parts[0] + "." + parts[1]
}

func generateSharedOrderNo() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate shared order_no: %w", err)
	}
	return "CSU" + strings.ToUpper(hex.EncodeToString(buf[:])), nil
}

func allocateSharedOrderSlot(
	baseAmount decimal.Decimal, stepStr string, tokenDecimals int, occupied map[string]struct{}, startSeed int,
) (decimal.Decimal, *big.Int, error) {
	stepDec, err := decimal.NewFromString(strings.TrimSpace(stepStr))
	if err != nil || stepDec.Sign() <= 0 {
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
	u := uint64(id)
	return int32((u ^ (u >> 32)) & 0x7fffffff)
}

func validSharedOrderStatus(status string) bool {
	switch status {
	case SharedOrderStatusPending, SharedOrderStatusConfirming, SharedOrderStatusPaid, SharedOrderStatusExpired, SharedOrderStatusCancelled:
		return true
	}
	return false
}

// CheckSharedAddressCollisions rejects any shared receive_address colliding with
// crypto_address_pool, deposit_addresses, or the HD gas wallet (HotIndex=0).
func (s *Service) CheckSharedAddressCollisions(ctx context.Context, sa *CryptoSharedAddressConfig) error {
	if s == nil || sa == nil || len(sa.Chains) == 0 {
		return nil
	}
	addrSet := make(map[string]struct{}, len(sa.Chains))
	addrs := make([]string, 0, len(sa.Chains))
	for _, entry := range sa.Chains {
		if addr := strings.ToLower(strings.TrimSpace(entry.ReceiveAddress)); addr != "" {
			if _, seen := addrSet[addr]; !seen {
				addrSet[addr] = struct{}{}
				addrs = append(addrs, addr)
			}
		}
	}
	if len(addrs) == 0 {
		return nil
	}
	if s.wallet != nil {
		hot, err := s.HotAddresses(ctx)
		if err != nil {
			if !errors.Is(err, wallet.ErrWalletNotConfigured) && !errors.Is(err, wallet.ErrShardsNotConfigured) && !errors.Is(err, mode.ErrReadOnly) {
				return fmt.Errorf("check gas wallet collision: %w", err)
			}
		} else if hot != nil {
			if _, hit := addrSet[strings.ToLower(strings.TrimSpace(hot.EVM))]; hit {
				return ErrSharedAddressCollision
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
		return newAddressResolver(s.addresses).IsOwnAddress(ctx, chain, from)
	}
	return false, nil
}

// CreateSharedOrder allocates a unique payable amount and persists a pending order in 3 PG round-trips.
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
	cfg := s.freshConfig(ctx)
	if !cfg.SharedAddressEnabled() {
		return nil, ErrSharedAddressDisabled
	}
	sa := cfg.SharedAddress
	chain := strings.ToLower(strings.TrimSpace(req.Chain))
	chainCfg, ok := sa.Chains[chain]
	if !IsEVMChain(chain) || !ok || !chainCfg.Enabled || !validEVMAddress(chainCfg.ReceiveAddress) {
		return nil, fmt.Errorf("%w: chain is not enabled for shared-address deposits", ErrSharedOrderInvalid)
	}
	tok, tokOK := resolveSharedChainToken(chain, req.Token)
	tokenEnabled := false
	if tokOK {
		for _, allowed := range chainCfg.Tokens {
			if strings.EqualFold(allowed, tok.Symbol) {
				tokenEnabled = true
				break
			}
		}
	}
	if !tokenEnabled {
		return nil, fmt.Errorf("%w: token is not enabled on this chain", ErrSharedOrderInvalid)
	}
	baseAmount, err := parseSharedBaseAmount(req.Amount)
	if err != nil {
		return nil, err
	}
	if baseAmount.LessThan(decimal.NewFromFloat(sa.MinAmount)) || baseAmount.GreaterThan(decimal.NewFromFloat(sa.MaxAmount)) {
		return nil, fmt.Errorf("%w: amount must be between %g and %g", ErrSharedOrderInvalid, sa.MinAmount, sa.MaxAmount)
	}

	rateCtx, cancelRate := context.WithTimeout(ctx, usdtRatePreviewTimeout)
	rateQuote, rateErr := s.liveCreditRateProvider(cfg).Quote(rateCtx)
	cancelRate()
	if rateErr != nil || rateQuote.Rate.Sign() <= 0 {
		return nil, fmt.Errorf("%w: %v", ErrSharedRateUnavailable, rateErr)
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

	// Q1a: Unconditionally acquire sequential per-user -> per-slot advisory xact locks (deadlock-free).
	receiveAddr := strings.ToLower(strings.TrimSpace(chainCfg.ReceiveAddress))
	tokenContract := strings.ToLower(strings.TrimSpace(tok.Contract))
	lockKey := sharedOrderSlotLockKey(chain, receiveAddr, tokenContract)
	var lockAck sql.NullString
	if err := tx.QueryRowContext(ctx, `
		WITH u_lock AS MATERIALIZED (SELECT pg_advisory_xact_lock($1, $2))
		SELECT pg_advisory_xact_lock(hashtext($3))::text FROM u_lock`,
		sharedOrderUserLockNamespace, foldLockID(userID), lockKey).Scan(&lockAck); err != nil {
		return nil, fmt.Errorf("acquire shared order locks: %w", err)
	}
	// Q1b: Expire overdue pending rows under a fresh post-lock MVCC snapshot.
	if _, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'expired', updated_at = NOW()
		 WHERE status = 'pending'
		   AND expires_at <= NOW()
		   AND (user_id = $1 OR (chain = $2 AND lower(receive_address) = lower($3) AND lower(token_contract) = lower($4)))`,
		userID, chain, receiveAddr, tokenContract); err != nil {
		return nil, fmt.Errorf("expire overdue shared orders: %w", err)
	}

	// Q2: Single indexed CTE snapshot of clock, active count, user cooldown, subsite, and occupied raw units.
	var dbNow time.Time
	var activeCount int
	var lastClosed sql.NullTime
	var subsiteID sql.NullInt64
	var occupiedRaw pq.StringArray
	if err := tx.QueryRowContext(ctx, `
		WITH busy AS (
			SELECT payable_raw_units::text AS raw_u
			  FROM crypto_shared_orders
			 WHERE chain = $2 AND lower(receive_address) = lower($3) AND lower(token_contract) = lower($4)
			   AND status IN ('pending', 'confirming')
			UNION
			SELECT payable_raw_units::text AS raw_u
			  FROM crypto_shared_orders
			 WHERE chain = $2 AND lower(receive_address) = lower($3) AND lower(token_contract) = lower($4)
			   AND cooldown_until > NOW()
		)
		SELECT NOW(),
		       (SELECT COUNT(*) FROM crypto_shared_orders WHERE user_id = $1 AND status IN ('pending', 'confirming')),
		       (SELECT MAX(COALESCE(cancelled_at, expires_at)) FROM crypto_shared_orders WHERE user_id = $1 AND status IN ('expired', 'cancelled')),
		       (SELECT subsite_id FROM users WHERE id = $1),
		       COALESCE((SELECT array_agg(raw_u) FROM busy), ARRAY[]::text[])`,
		userID, chain, receiveAddr, tokenContract).Scan(&dbNow, &activeCount, &lastClosed, &subsiteID, &occupiedRaw); err != nil {
		return nil, fmt.Errorf("load shared order creation snapshot: %w", err)
	}
	dbNow = dbNow.UTC()
	if activeCount >= sa.MaxActiveOrdersPerUser {
		return nil, ErrSharedOrderActiveLimit
	}
	if sa.UserCooldownSeconds > 0 && lastClosed.Valid {
		readyAt := lastClosed.Time.UTC().Add(time.Duration(sa.UserCooldownSeconds) * time.Second)
		if dbNow.Before(readyAt) {
			return nil, &SharedOrderCooldownError{RetryAfterSeconds: max(1, int(math.Ceil(readyAt.Sub(dbNow).Seconds())))}
		}
	}
	occupied := make(map[string]struct{}, len(occupiedRaw))
	for _, rawStr := range occupiedRaw {
		occupied[strings.TrimSpace(rawStr)] = struct{}{}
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

	// Q3: Insert pending order.
	var id int64
	var createdAt time.Time
	if err := tx.QueryRowContext(ctx, `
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
		) RETURNING id, created_at`,
		orderNo, userID, subsiteID, chain, tok.Symbol, tokenContract, tok.Decimals,
		receiveAddr, baseAmount.String(), payableAmount.String(), payableRaw.String(),
		rateQuote.Rate.String(), creditBaseRate.String(), bonusDec.String(), creditRateSource, creditRateAt,
		expectedCredit.String(), requiredConf, expiresAt, cooldownUntil,
	).Scan(&id, &createdAt); err != nil {
		return nil, fmt.Errorf("insert shared order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit shared order: %w", err)
	}
	s.invalidateSharedAddrCache(chain)

	return &SharedOrderDTO{
		ID: id, OrderNo: orderNo, UserID: userID, Chain: chain,
		TokenSymbol: tok.Symbol, TokenContract: tokenContract, ReceiveAddress: receiveAddr,
		BaseAmount: trimDecimalZeros(baseAmount.String()), PayableAmount: formatSharedPayableAmount(payableAmount.String()),
		CreditRate: trimDecimalZeros(rateQuote.Rate.String()), CreditBaseRate: trimDecimalZeros(creditBaseRate.String()),
		CreditBonusPercent: trimDecimalZeros(bonusDec.String()), CreditRateSource: creditRateSource,
		ExpectedCredit: trimDecimalZeros(expectedCredit.String()), Status: SharedOrderStatusPending,
		LogIndex: -1, RequiredConfirmations: requiredConf,
		ExpiresAt: expiresAt.Format(time.RFC3339), CreatedAt: createdAt.UTC().Format(time.RFC3339),
		ServerTime: dbNow.Format(time.RFC3339),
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

func scanSharedOrderDTO(row interface{ Scan(...any) error }, includeEmail bool, extraDest ...any) (SharedOrderDTO, time.Time, error) {
	var dto SharedOrderDTO
	var expiresAt, createdAt time.Time
	var paidAt, cancelledAt sql.NullTime
	var userEmail string
	dest := make([]any, 0, 29)
	dest = append(dest,
		&dto.ID, &dto.OrderNo, &dto.UserID, &dto.Chain, &dto.TokenSymbol, &dto.TokenContract,
		&dto.ReceiveAddress, &dto.BaseAmount, &dto.PayableAmount,
		&dto.CreditRate, &dto.CreditBaseRate, &dto.CreditBonusPercent,
		&dto.CreditRateSource, &dto.ExpectedCredit, &dto.Status,
		&dto.TxHash, &dto.LogIndex, &dto.FromAddress, &dto.BlockNumber,
		&dto.Confirmations, &dto.RequiredConfirmations, &dto.ManualConfirmNote,
		&expiresAt, &paidAt, &cancelledAt, &createdAt,
	)
	if includeEmail {
		dest = append(dest, &userEmail)
	}
	dest = append(dest, extraDest...)
	if err := row.Scan(dest...); err != nil {
		return dto, time.Time{}, err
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
	if paidAt.Valid {
		s := paidAt.Time.UTC().Format(time.RFC3339)
		dto.PaidAt = &s
	}
	if cancelledAt.Valid {
		s := cancelledAt.Time.UTC().Format(time.RFC3339)
		dto.CancelledAt = &s
	}
	return dto, expiresAt.UTC(), nil
}

// ExpireOverdueSharedOrders expires overdue pending orders and releases stale confirming
// orders (>10m past expires_at) whose linked deposit_transactions row is no longer pending/credited.
func (s *Service) ExpireOverdueSharedOrders(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil || mode.ReadOnly() {
		return 0, nil
	}
	res1, err := s.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'expired', updated_at = NOW()
		 WHERE status = 'pending' AND expires_at <= NOW()`)
	if err != nil {
		return 0, err
	}
	n1, _ := res1.RowsAffected()

	res2, err := s.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders o
		   SET status = 'expired',
		       tx_hash = '', log_index = -1, from_address = '',
		       block_number = 0, block_hash = '', block_timestamp = NULL,
		       confirmations = 0, updated_at = NOW()
		 WHERE o.status = 'confirming'
		   AND o.expires_at <= NOW() - INTERVAL '10 minutes'
		   AND NOT EXISTS (
		       SELECT 1 FROM deposit_transactions d
		        WHERE d.chain = o.chain AND d.tx_hash = lower(o.tx_hash) AND d.log_index = o.log_index
		          AND d.status IN ('pending', 'credited')
		   )`)
	if err != nil {
		return n1, err
	}
	n2, _ := res2.RowsAffected()
	if n1+n2 > 0 {
		s.invalidateSharedAddrCache("")
	}
	return n1 + n2, nil
}

// GetActiveSharedOrders returns the caller's active orders in 1 read-only SELECT.
func (s *Service) GetActiveSharedOrders(ctx context.Context, userID int64) (*UserActiveSharedOrdersResult, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	if s == nil || s.db == nil {
		return &UserActiveSharedOrdersResult{Orders: []SharedOrderDTO{}, ServerTime: nowStr}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+sharedOrderSelectColumns+`, NOW()
		  FROM crypto_shared_orders o
		 WHERE o.user_id = $1
		   AND ((o.status = 'pending' AND o.expires_at > NOW()) OR o.status = 'confirming')
		 ORDER BY o.created_at DESC, o.id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list active shared orders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	orders := make([]SharedOrderDTO, 0)
	for rows.Next() {
		var dbNow time.Time
		dto, _, scanErr := scanSharedOrderDTO(rows, false, &dbNow)
		if scanErr != nil {
			return nil, scanErr
		}
		nowStr = dbNow.UTC().Format(time.RFC3339)
		orders = append(orders, dto)
	}
	return &UserActiveSharedOrdersResult{Orders: orders, ServerTime: nowStr}, rows.Err()
}

// ListUserSharedOrders lists the caller's orders in 1 read-only SELECT using COUNT(*) OVER().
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
	nowStr := time.Now().UTC().Format(time.RFC3339)
	if s == nil || s.db == nil {
		return &UserSharedOrderListResult{Items: []SharedOrderDTO{}, Total: 0, ServerTime: nowStr}, nil
	}

	where := " WHERE o.user_id = $1"
	args := []any{userID}
	switch status {
	case "":
	case SharedOrderStatusPending:
		where += " AND o.status = 'pending' AND o.expires_at > NOW()"
	case SharedOrderStatusExpired:
		where += " AND (o.status = 'expired' OR (o.status = 'pending' AND o.expires_at <= NOW()))"
	default:
		args = append(args, status)
		where += fmt.Sprintf(" AND o.status = $%d", len(args))
	}

	query := `SELECT ` + sharedOrderSelectColumns + `, COUNT(*) OVER(), NOW() FROM crypto_shared_orders o` + where +
		fmt.Sprintf(" ORDER BY o.created_at DESC, o.id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("list user shared orders: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]SharedOrderDTO, 0)
	var total int64
	for rows.Next() {
		var dbNow time.Time
		dto, expiresAt, scanErr := scanSharedOrderDTO(rows, false, &total, &dbNow)
		if scanErr != nil {
			return nil, scanErr
		}
		if dto.Status == SharedOrderStatusPending && !dbNow.UTC().Before(expiresAt) {
			dto.Status = SharedOrderStatusExpired
		}
		nowStr = dbNow.UTC().Format(time.RFC3339)
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 && offset > 0 {
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM crypto_shared_orders o`+where, args...).Scan(&total)
	}
	return &UserSharedOrderListResult{Items: items, Total: total, ServerTime: nowStr}, nil
}

// GetUserSharedOrder loads one order scoped to userID in 1 read-only SELECT (lazy-expiring only if overdue).
func (s *Service) GetUserSharedOrder(ctx context.Context, userID, orderID int64) (*SharedOrderDTO, error) {
	if s == nil || s.db == nil || userID <= 0 || orderID <= 0 {
		return nil, ErrSharedOrderNotFound
	}
	var dbNow time.Time
	row := s.db.QueryRowContext(ctx, `
		SELECT `+sharedOrderSelectColumns+`, NOW()
		  FROM crypto_shared_orders o
		 WHERE o.id = $1 AND o.user_id = $2`, orderID, userID)
	dto, expiresAt, err := scanSharedOrderDTO(row, false, &dbNow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user shared order: %w", err)
	}
	dbNow = dbNow.UTC()
	dto.ServerTime = dbNow.Format(time.RFC3339)
	if dto.Status == SharedOrderStatusPending && !dbNow.Before(expiresAt) {
		dto.Status = SharedOrderStatusExpired
		if !mode.ReadOnly() {
			_, _ = s.db.ExecContext(ctx, `
				UPDATE crypto_shared_orders SET status = 'expired', updated_at = NOW()
				 WHERE id = $1 AND status = 'pending' AND expires_at <= NOW()`, orderID)
			s.invalidateSharedAddrCache(dto.Chain)
		}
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

// CancelUserSharedOrder cancels the user's own pending order (409 if confirming/paid/expired).
func (s *Service) CancelUserSharedOrder(ctx context.Context, userID, orderID int64) (*SharedOrderDTO, error) {
	if userID <= 0 || orderID <= 0 {
		return nil, ErrSharedOrderNotFound
	}
	return s.cancelSharedOrder(ctx, orderID, userID, 0, "")
}

// AdminCancelSharedOrder cancels a pending shared order on behalf of an administrator.
func (s *Service) AdminCancelSharedOrder(ctx context.Context, adminID, orderID int64, note string) (*SharedOrderDTO, error) {
	if adminID <= 0 || orderID <= 0 {
		return nil, ErrSharedOrderInvalid
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > sharedOrderConfirmNoteMaxLen {
		return nil, fmt.Errorf("%w: note exceeds %d characters", ErrSharedOrderInvalid, sharedOrderConfirmNoteMaxLen)
	}
	return s.cancelSharedOrder(ctx, orderID, 0, adminID, note)
}

func (s *Service) cancelSharedOrder(ctx context.Context, orderID, userID, adminID int64, note string) (*SharedOrderDTO, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil {
		return nil, ErrSharedOrderNotFound
	}
	cooldownMin := s.effectiveSlotReuseCooldownMinutes()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin cancel shared order tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var status, chain string
	var expiresAt, dbNow time.Time
	lockSQL := `SELECT status, chain, expires_at, NOW() FROM crypto_shared_orders WHERE id = $1`
	lockArgs := []any{orderID}
	if userID > 0 {
		lockSQL += ` AND user_id = $2`
		lockArgs = append(lockArgs, userID)
	}
	err = tx.QueryRowContext(ctx, lockSQL+` FOR UPDATE`, lockArgs...).Scan(&status, &chain, &expiresAt, &dbNow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock shared order: %w", err)
	}
	dbNow = dbNow.UTC()
	if status == SharedOrderStatusPending && !dbNow.Before(expiresAt.UTC()) {
		_, _ = tx.ExecContext(ctx, `UPDATE crypto_shared_orders SET status = 'expired', updated_at = NOW() WHERE id = $1 AND status = 'pending'`, orderID)
		_ = tx.Commit()
		s.invalidateSharedAddrCache(chain)
		return nil, ErrSharedOrderCannotCancel
	}
	if status != SharedOrderStatusPending {
		return nil, ErrSharedOrderCannotCancel
	}

	// GREATEST guarantees cancelling early NEVER shortens the original expires_at + cooldown window.
	cooldownUntil := dbNow.Add(time.Duration(cooldownMin) * time.Minute)
	if _, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'cancelled',
		       cancelled_at = $2,
		       cooldown_until = GREATEST(cooldown_until, $3),
		       manual_confirm_note = CASE WHEN $4 <> '' THEN $4 ELSE manual_confirm_note END,
		       updated_at = NOW()
		 WHERE id = $1 AND status = 'pending'`, orderID, dbNow, cooldownUntil, note); err != nil {
		return nil, fmt.Errorf("cancel shared order: %w", err)
	}
	includeEmail := adminID > 0
	selectSQL := `SELECT ` + sharedOrderSelectColumns
	if includeEmail {
		selectSQL += `, COALESCE(u.email, '') FROM crypto_shared_orders o LEFT JOIN users u ON u.id = o.user_id WHERE o.id = $1`
	} else {
		selectSQL += ` FROM crypto_shared_orders o WHERE o.id = $1`
	}
	dto, _, err := scanSharedOrderDTO(tx.QueryRowContext(ctx, selectSQL, orderID), includeEmail)
	if err != nil {
		return nil, err
	}
	dto.ServerTime = dbNow.Format(time.RFC3339)
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit cancel shared order: %w", err)
	}
	s.invalidateSharedAddrCache(chain)
	if adminID > 0 {
		slog.Info("[cryptopay] admin cancelled shared order", "admin_id", adminID, "order_id", orderID, "order_no", dto.OrderNo)
	}
	return &dto, nil
}

// AdminListSharedOrders returns paginated orders + summary in 2 read-only queries.
func (s *Service) AdminListSharedOrders(ctx context.Context, filter AdminSharedOrderFilter) (*AdminSharedOrderListResult, error) {
	page := max(filter.Page, 1)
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
			Items: []SharedOrderDTO{}, Page: page, PageSize: pageSize,
			Summary: AdminSharedOrderSummary{TotalPaidUSDT: "0.00"},
		}, nil
	}

	baseWhere := " WHERE 1=1"
	baseArgs := []any{}
	needsUserJoin := false
	if chain != "" {
		baseArgs = append(baseArgs, chain)
		baseWhere += fmt.Sprintf(" AND o.chain = $%d", len(baseArgs))
	}
	if search != "" {
		upper := strings.ToUpper(search)
		lower := strings.ToLower(search)
		switch {
		case strings.HasPrefix(upper, "CSU"):
			baseArgs = append(baseArgs, upper+"%")
			baseWhere += fmt.Sprintf(" AND o.order_no LIKE $%d", len(baseArgs))
		case strings.HasPrefix(lower, "0x"):
			baseArgs = append(baseArgs, lower+"%")
			idx := len(baseArgs)
			baseWhere += fmt.Sprintf(" AND (lower(o.tx_hash) LIKE $%d OR lower(o.receive_address) LIKE $%d)", idx, idx)
		case isAllDigits(search):
			if uid, err := strconv.ParseInt(search, 10, 64); err == nil {
				baseArgs = append(baseArgs, uid)
				baseWhere += fmt.Sprintf(" AND o.user_id = $%d", len(baseArgs))
			} else {
				baseWhere += " AND 1=0"
			}
		default:
			needsUserJoin = true
			baseArgs = append(baseArgs, "%"+search+"%", search+"%")
			idx := len(baseArgs) - 1
			baseWhere += fmt.Sprintf(" AND (COALESCE(u.email, '') ILIKE $%d OR CAST(o.payable_amount AS TEXT) LIKE $%d)", idx, idx+1)
		}
	}

	// Q1: Summary counts + total_paid_usdt + NOW() (skipping LEFT JOIN users when unnecessary).
	summaryFrom := " FROM crypto_shared_orders o"
	if needsUserJoin {
		summaryFrom += " LEFT JOIN users u ON u.id = o.user_id"
	}
	var summary AdminSharedOrderSummary
	var expiredCount, cancelledCount int64
	var rawTotalPaid string
	var dbNow time.Time
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE o.status = 'pending' AND o.expires_at > NOW()),
		       COUNT(*) FILTER (WHERE o.status = 'confirming'),
		       COUNT(*) FILTER (WHERE o.status = 'paid'),
		       COUNT(*) FILTER (WHERE o.status = 'expired' OR (o.status = 'pending' AND o.expires_at <= NOW())),
		       COUNT(*) FILTER (WHERE o.status = 'cancelled'),
		       COALESCE(SUM(o.payable_amount) FILTER (WHERE o.status = 'paid'), 0)::text,
		       NOW()`+summaryFrom+baseWhere, baseArgs...).Scan(
		&summary.PendingCount, &summary.ConfirmingCount, &summary.PaidCount,
		&expiredCount, &cancelledCount, &rawTotalPaid, &dbNow); err != nil {
		return nil, fmt.Errorf("shared orders summary: %w", err)
	}
	summary.ClosedCount = expiredCount + cancelledCount
	summary.TotalPaidUSDT = formatSharedPayableAmount(rawTotalPaid)

	var total int64
	listWhere := baseWhere
	listArgs := append([]any(nil), baseArgs...)
	switch status {
	case "":
		total = summary.PendingCount + summary.ConfirmingCount + summary.PaidCount + summary.ClosedCount
	case SharedOrderStatusPending:
		total = summary.PendingCount
		listWhere += " AND o.status = 'pending' AND o.expires_at > NOW()"
	case SharedOrderStatusConfirming:
		total = summary.ConfirmingCount
		listWhere += " AND o.status = 'confirming'"
	case SharedOrderStatusPaid:
		total = summary.PaidCount
		listWhere += " AND o.status = 'paid'"
	case SharedOrderStatusExpired:
		total = expiredCount
		listWhere += " AND (o.status = 'expired' OR (o.status = 'pending' AND o.expires_at <= NOW()))"
	case SharedOrderStatusCancelled:
		total = cancelledCount
		listWhere += " AND o.status = 'cancelled'"
	}

	// Q2: Page rows.
	items := make([]SharedOrderDTO, 0)
	if total > 0 {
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
		dbNowUTC := dbNow.UTC()
		for rows.Next() {
			dto, expiresAt, scanErr := scanSharedOrderDTO(rows, true)
			if scanErr != nil {
				return nil, scanErr
			}
			if dto.Status == SharedOrderStatusPending && !dbNowUTC.Before(expiresAt) {
				dto.Status = SharedOrderStatusExpired
			}
			items = append(items, dto)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return &AdminSharedOrderListResult{Items: items, Total: total, Page: page, PageSize: pageSize, Summary: summary}, nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

const sharedOrderSettlementColumns = `
	id, order_no, user_id, chain, token_symbol, token_contract, token_decimals,
	receive_address, payable_amount::text, payable_raw_units::text,
	credit_rate::text, credit_base_rate::text, credit_bonus_percent::text,
	credit_rate_source, credit_rate_at, expected_credit::text, status,
	tx_hash, log_index, required_confirmations, expires_at, created_at`

type sharedOrderSettlementRow struct {
	id, userID                           int64
	orderNo, chain, tokenSymbol          string
	tokenContract, receiveAddress        string
	tokenDecimals, logIndex              int
	requiredConfirmations                int
	payableAmount, payableRawUnits       string
	creditRate, creditBaseRate           string
	creditBonusPercent, creditRateSource string
	expectedCredit, status, txHash       string
	creditRateAt, expiresAt, createdAt   time.Time
}

func scanSettlementRow(row interface{ Scan(...any) error }) (sharedOrderSettlementRow, error) {
	var r sharedOrderSettlementRow
	err := row.Scan(
		&r.id, &r.orderNo, &r.userID, &r.chain, &r.tokenSymbol, &r.tokenContract, &r.tokenDecimals,
		&r.receiveAddress, &r.payableAmount, &r.payableRawUnits,
		&r.creditRate, &r.creditBaseRate, &r.creditBonusPercent,
		&r.creditRateSource, &r.creditRateAt, &r.expectedCredit, &r.status,
		&r.txHash, &r.logIndex, &r.requiredConfirmations, &r.expiresAt, &r.createdAt,
	)
	return r, err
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
// and settles the shared order via DepositCreditor.CreditDeposit using its frozen rate.
func (s *Service) AdminConfirmSharedOrder(ctx context.Context, adminID, orderID int64, req AdminConfirmSharedOrderRequest) (*SharedOrderDTO, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil || s.creditor == nil {
		return nil, ErrSharedConfirmRPCUnavailable
	}
	txHash := strings.ToLower(strings.TrimSpace(req.TxHash))
	note := strings.TrimSpace(req.Note)
	if adminID <= 0 || orderID <= 0 || !canonicalTxHash(txHash) || (req.LogIndex != nil && *req.LogIndex < 0) || utf8.RuneCountInString(note) > sharedOrderConfirmNoteMaxLen {
		return nil, ErrSharedConfirmInvalid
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

	order, err := scanSettlementRow(s.db.QueryRowContext(ctx, `SELECT `+sharedOrderSettlementColumns+` FROM crypto_shared_orders WHERE id = $1`, orderID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSharedOrderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load shared order: %w", err)
	}
	if order.status == SharedOrderStatusPaid {
		return nil, ErrSharedOrderAlreadyPaid
	}
	watchedDecimals, watched := watchedTokenDecimals(order.chain, order.tokenContract)
	wantRaw, ok := new(big.Int).SetString(strings.TrimSpace(order.payableRawUnits), 10)
	if !IsEVMChain(order.chain) || !watched || strings.EqualFold(order.tokenContract, scanner.NativeToken) || watchedDecimals != order.tokenDecimals || !ok || wantRaw.Sign() <= 0 {
		return nil, ErrSharedConfirmInvalid
	}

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
		if errors.Is(err, scanner.ErrTransactionReverted) || errors.Is(err, scanner.ErrReceiptNotFound) {
			return nil, ErrSharedConfirmTransferMismatch
		}
		return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
	}
	blockTime, err := scanner.VerifyCanonicalBlockTimestamp(verifyCtx, pool, receipt)
	if err != nil {
		if errors.Is(err, scanner.ErrNonCanonicalBlock) {
			return nil, ErrSharedConfirmTransferMismatch
		}
		return nil, fmt.Errorf("%w: %v", ErrSharedConfirmRPCUnavailable, err)
	}
	if blockTime.Before(order.createdAt.UTC().Truncate(time.Second)) {
		return nil, ErrSharedConfirmPreOrderTx
	}

	requiredConf := order.requiredConfirmations
	if requiredConf <= 0 {
		requiredConf = s.Config().Confirmations[order.chain]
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
		if !strings.EqualFold(tr.Token, order.tokenContract) || !strings.EqualFold(tr.To, order.receiveAddress) ||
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
	if own, err := s.isOwnSharedSender(ctx, order.chain, transfer.From, order.receiveAddress); err != nil {
		return nil, fmt.Errorf("check own sender: %w", err)
	} else if own {
		return nil, ErrSharedConfirmOwnSender
	}

	depositTxID, alreadyCredited, err := s.claimSharedManualConfirm(ctx, order, transfer, requiredConf, adminID, note)
	if err != nil {
		return nil, err
	}
	processCtx, cancelProcess := context.WithTimeout(context.WithoutCancel(ctx), depositConfirmProcessTimeout)
	defer cancelProcess()
	if alreadyCredited {
		s.invalidateSharedAddrCache(order.chain)
	} else if err := s.creditBoundSharedOrder(processCtx, order, transfer, depositTxID, requiredConf); err != nil {
		return nil, err
	}

	var dbNow time.Time
	dto, _, err := scanSharedOrderDTO(s.db.QueryRowContext(processCtx, `
		SELECT `+sharedOrderSelectColumns+`, COALESCE(u.email, ''), NOW()
		  FROM crypto_shared_orders o
		  LEFT JOIN users u ON u.id = o.user_id
		 WHERE o.id = $1`, order.id), true, &dbNow)
	if err != nil {
		return nil, err
	}
	dto.ServerTime = dbNow.UTC().Format(time.RFC3339)
	slog.Info("[cryptopay] admin manually confirmed shared order",
		"admin_id", adminID, "order_id", order.id, "order_no", order.orderNo,
		"chain", order.chain, "tx_hash", transfer.TxHash, "log_index", transfer.LogIndex,
		"note", cleanText(note, sharedOrderConfirmNoteMaxLen))
	return &dto, nil
}

func (s *Service) claimSharedManualConfirm(
	ctx context.Context, order sharedOrderSettlementRow, transfer scanner.Transfer,
	requiredConf int, adminID int64, note string,
) (int64, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, fmt.Errorf("begin manual shared claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var otherOrderID int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3 AND id <> $4`,
		order.chain, transfer.TxHash, transfer.LogIndex, order.id).Scan(&otherOrderID)
	if err == nil {
		return 0, false, ErrSharedConfirmTxAlreadyUsed
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, fmt.Errorf("check shared order tx uniqueness: %w", err)
	}

	// If overriding an existing different tx binding (e.g. RBF-dropped 0-conf tx1), lock and
	// mark the superseded deposit_transactions row reverted atomically before touching the order.
	if order.txHash != "" && (!strings.EqualFold(order.txHash, transfer.TxHash) || order.logIndex != transfer.LogIndex) {
		var oldDepID int64
		var oldDepStatus string
		var oldDepOrderID sql.NullInt64
		oldErr := tx.QueryRowContext(ctx, `
			SELECT id, status, order_id
			  FROM deposit_transactions
			 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
			 FOR UPDATE`, order.chain, order.txHash, order.logIndex).Scan(&oldDepID, &oldDepStatus, &oldDepOrderID)
		if oldErr == nil {
			if oldDepStatus == "credited" || oldDepOrderID.Valid {
				return 0, false, ErrSharedOrderAlreadyPaid
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE deposit_transactions
				   SET status = 'reverted', reason = 'superseded_by_manual_confirm', last_attempt_at = NOW()
				 WHERE id = $1 AND status <> 'credited' AND order_id IS NULL`, oldDepID); err != nil {
				return 0, false, fmt.Errorf("supersede prior shared deposit: %w", err)
			}
		} else if !errors.Is(oldErr, sql.ErrNoRows) {
			return 0, false, fmt.Errorf("lock prior shared deposit: %w", oldErr)
		}
	}

	amountStr := decimal.NewFromBigInt(transfer.Amount, -int32(order.tokenDecimals)).String()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO deposit_transactions
		    (chain, tx_hash, log_index, from_address, to_address, token, amount, block_number, block_hash, status, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', 'manual_shared_confirm')
		ON CONFLICT (chain, tx_hash, log_index) DO NOTHING`,
		order.chain, transfer.TxHash, transfer.LogIndex,
		transfer.From, transfer.To, transfer.Token, amountStr,
		transfer.BlockNumber, transfer.BlockHash); err != nil {
		return 0, false, fmt.Errorf("insert deposit_transactions for manual shared confirm: %w", err)
	}

	var depID int64
	var depStatus, depReason, depTo, depToken, depAmount, depBlockHash, paymentOrderStatus string
	var depBlockNum uint64
	var depOrderID sql.NullInt64
	var depCreditedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `
		SELECT id, status, COALESCE(reason, ''), to_address, token, amount::text,
		       block_number, block_hash, order_id, credited_at,
		       COALESCE((SELECT po.status FROM payment_orders po WHERE po.id = deposit_transactions.order_id), '')
		  FROM deposit_transactions
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3
		 FOR UPDATE`, order.chain, transfer.TxHash, transfer.LogIndex).
		Scan(&depID, &depStatus, &depReason, &depTo, &depToken, &depAmount,
			&depBlockNum, &depBlockHash, &depOrderID, &depCreditedAt, &paymentOrderStatus); err != nil {
		return 0, false, fmt.Errorf("lock deposit_transactions for manual shared confirm: %w", err)
	}
	if !strings.EqualFold(depTo, order.receiveAddress) {
		return 0, false, ErrSharedConfirmTxAlreadyUsed
	}
	finalizeFulfilled := func() (int64, bool, error) {
		if !depOrderID.Valid || !strings.EqualFold(order.txHash, transfer.TxHash) || order.logIndex != transfer.LogIndex ||
			!sharedDepositMatchesTransfer(depTo, depToken, depAmount, depBlockNum, depBlockHash, transfer, order.tokenDecimals) {
			return 0, false, ErrSharedConfirmTxAlreadyUsed
		}
		if depStatus == "pending" {
			if _, err := tx.ExecContext(ctx, `
				UPDATE deposit_transactions
				   SET status = 'credited', provisional = FALSE, confirmations = $2,
				       credited_at = COALESCE(credited_at, CURRENT_TIMESTAMP),
				       last_attempt_at = NOW()
				 WHERE id = $1 AND status = 'pending' AND order_id IS NOT NULL`,
				depID, requiredConf); err != nil {
				return 0, false, fmt.Errorf("finalize already-fulfilled shared deposit: %w", err)
			}
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE crypto_shared_orders
			   SET status = 'paid',
			       payment_order_id = COALESCE($2, payment_order_id),
			       deposit_tx_id = CASE WHEN $3 > 0 THEN $3 ELSE deposit_tx_id END,
			       confirmations = CASE WHEN $4 > confirmations THEN $4 ELSE confirmations END,
			       required_confirmations = CASE WHEN $4 > required_confirmations THEN $4 ELSE required_confirmations END,
			       manual_confirmed_by = $5, manual_confirm_note = $6,
			       paid_at = COALESCE(paid_at, NOW()),
			       updated_at = NOW()
			 WHERE id = $1 AND status <> 'paid'
			   AND lower(tx_hash) = lower($7) AND log_index = $8`,
			order.id, depOrderID, depID, requiredConf, adminID, note, order.txHash, order.logIndex)
		if err != nil {
			return 0, false, fmt.Errorf("finalize already-credited shared order: %w", err)
		}
		if affected, err := res.RowsAffected(); err != nil {
			return 0, false, err
		} else if affected != 1 {
			return 0, false, ErrSharedOrderAlreadyPaid
		}
		if err := tx.Commit(); err != nil {
			return 0, false, fmt.Errorf("commit already-credited shared order finalization: %w", err)
		}
		return depID, true, nil
	}
	switch depStatus {
	case "pending":
		if depOrderID.Valid {
			if !strings.EqualFold(order.txHash, transfer.TxHash) || order.logIndex != transfer.LogIndex ||
				!sharedDepositMatchesTransfer(depTo, depToken, depAmount, depBlockNum, depBlockHash, transfer, order.tokenDecimals) {
				return 0, false, ErrSharedConfirmTxAlreadyUsed
			}
			if paymentOrderStatus == payment.OrderStatusCompleted {
				return finalizeFulfilled()
			}
		}
	case "ignored":
		if depOrderID.Valid || depCreditedAt.Valid || (depReason != SharedDepositReasonUnmatched && depReason != SharedDepositReasonExpiredLate && depReason != SharedDepositReasonCancelled) {
			return 0, false, ErrSharedConfirmTxAlreadyUsed
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'pending', reason = 'manual_shared_confirm',
			       from_address = $2, token = $5, amount = $6,
			       block_number = $3, block_hash = $4, last_attempt_at = NOW()
			 WHERE id = $1 AND status = 'ignored' AND order_id IS NULL AND credited_at IS NULL`,
			depID, strings.ToLower(transfer.From), transfer.BlockNumber, transfer.BlockHash,
			strings.ToLower(transfer.Token), amountStr); err != nil {
			return 0, false, fmt.Errorf("reopen ignored shared deposit: %w", err)
		}
	case "reverted":
		if depOrderID.Valid || depCreditedAt.Valid || depReason != "reorg_receipt_missing" {
			return 0, false, ErrSharedConfirmTxAlreadyUsed
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'pending', reason = 'manual_shared_confirm',
			       from_address = $2, to_address = $3, token = $4, amount = $5,
			       block_number = $6, block_hash = $7, last_attempt_at = NOW()
			 WHERE id = $1 AND status = 'reverted' AND reason = 'reorg_receipt_missing'
			   AND order_id IS NULL AND credited_at IS NULL`,
			depID, strings.ToLower(transfer.From), strings.ToLower(transfer.To),
			strings.ToLower(transfer.Token), amountStr, transfer.BlockNumber, transfer.BlockHash); err != nil {
			return 0, false, fmt.Errorf("reopen missing-receipt shared deposit: %w", err)
		}
	case "credited":
		// If this exact already-bound transfer was credited on the ledger but the
		// shared order failed to finalize to 'paid', finish the order without a second credit.
		return finalizeFulfilled()
	default:
		return 0, false, ErrSharedConfirmTxAlreadyUsed
	}

	// CAS against the exact prior (tx_hash, log_index) binding we validated/superseded above.
	res, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET tx_hash = $2, log_index = $3, from_address = $4,
		       block_number = $5, block_hash = $6, block_timestamp = $7,
		       confirmations = $8,
		       required_confirmations = CASE WHEN $8 > required_confirmations THEN $8 ELSE required_confirmations END,
		       deposit_tx_id = $9, manual_confirmed_by = $10, manual_confirm_note = $11,
		       updated_at = NOW()
		 WHERE id = $1
		   AND status IN ('pending', 'confirming', 'expired', 'cancelled')
		   AND lower(tx_hash) = lower($12)
		   AND log_index = $13`,
		order.id, transfer.TxHash, transfer.LogIndex, transfer.From,
		transfer.BlockNumber, transfer.BlockHash, transfer.BlockTimestamp.UTC(),
		requiredConf, depID, adminID, note, order.txHash, order.logIndex)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			return 0, false, ErrSharedConfirmTxAlreadyUsed
		}
		return 0, false, fmt.Errorf("bind shared order tx: %w", err)
	}
	if affected, err := res.RowsAffected(); err != nil {
		return 0, false, err
	} else if affected != 1 {
		return 0, false, ErrSharedOrderAlreadyPaid
	}
	if err := tx.Commit(); err != nil {
		return 0, false, fmt.Errorf("commit manual shared claim: %w", err)
	}
	return depID, false, nil
}

func (s *Service) creditBoundSharedOrder(
	ctx context.Context, order sharedOrderSettlementRow, transfer scanner.Transfer, depositTxID int64, requiredConf int,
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

	if err := s.creditor.CreditDeposit(ctx, ledger.CreditRequest{
		UserID: order.userID, Chain: order.chain,
		TxHash: strings.ToLower(transfer.TxHash), LogIndex: transfer.LogIndex, BlockHash: transfer.BlockHash,
		Token: strings.ToLower(order.tokenContract), Amount: new(big.Int).Set(transfer.Amount), Decimals: order.tokenDecimals,
		CreditUSDT: creditUSDT, FromAddr: strings.ToLower(transfer.From), ToAddr: strings.ToLower(order.receiveAddress),
		BlockNum: transfer.BlockNumber, CreditRate: trimDecimalZeros(order.creditRate),
		CreditBaseRate: trimDecimalZeros(order.creditBaseRate), CreditBonusPercent: bonusFloat,
		CreditRateSource: order.creditRateSource, CreditRateAt: order.creditRateAt.UTC(),
	}); err != nil {
		return fmt.Errorf("credit shared order %d: %w", order.id, err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin finalize shared order tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var paymentOrderID sql.NullInt64
	if err := tx.QueryRowContext(ctx, `
		UPDATE deposit_transactions
		   SET status = 'credited', provisional = FALSE, confirmations = $4,
		       credited_at = COALESCE(credited_at, CURRENT_TIMESTAMP)
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3 AND status IN ('pending', 'credited')
		 RETURNING order_id`,
		order.chain, strings.ToLower(transfer.TxHash), transfer.LogIndex, requiredConf).Scan(&paymentOrderID); err != nil {
		return fmt.Errorf("finalize shared deposit_transactions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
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
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit finalize shared order: %w", err)
	}
	s.invalidateSharedAddrCache(order.chain)
	return nil
}
