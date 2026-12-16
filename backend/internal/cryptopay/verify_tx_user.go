package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"golang.org/x/sync/singleflight"
)

// User-initiated deposit transaction verification status values.
const (
	UserTxVerifyStatusCredited        = "credited"
	UserTxVerifyStatusProvisional     = "provisional"
	UserTxVerifyStatusPending         = "pending"
	UserTxVerifyStatusAlreadyCredited = "already_credited"
	UserTxVerifyStatusNotFoundYet     = "not_found_yet"
	UserTxVerifyStatusBelowMin        = "below_min"
	UserTxVerifyStatusAboveMax        = "above_max"

	userTxVerifyMinInterval     = 3 * time.Second
	userTxVerifyWindow          = time.Minute
	userTxVerifyMaxPerWindow    = 20
	userTxVerifyMaxTrackedUsers = 8192
	userTxVerifyNegCacheTTL     = 3 * time.Second
	userTxVerifyMaxNegCacheSize = 8192
	userTxVerifySecCacheTTL     = 30 * time.Second
	userTxVerifyMaxSecCacheSize = 4096
	userTxVerifyRPCTimeout      = 12 * time.Second
	userTxVerifySecurityTimeout = 10 * time.Second
	userTxVerifyProcessTimeout  = 20 * time.Second
	userTxVerifyReadBackTimeout = 5 * time.Second
)

var (
	ErrUserTxVerifyUnavailable    = errors.New("deposit transaction verification is unavailable")
	ErrUserTxVerifyDisabled       = errors.New("crypto deposit channel is disabled")
	ErrUserTxVerifyInvalid        = errors.New("invalid deposit transaction verification request")
	ErrUserTxVerifyInvalidChain   = errors.New("unsupported or disabled deposit chain")
	ErrUserTxVerifyInvalidTxHash  = errors.New("invalid transaction hash")
	ErrUserTxVerifySecurityLocked = errors.New("deposit verification is refused while the wallet security lock is active")
	ErrUserTxVerifyRPCUnavailable = errors.New("blockchain rpc is temporarily unavailable")
)

// UserTxVerifyRateLimitError signals that the caller hit the per-user verify-tx rate limit.
type UserTxVerifyRateLimitError struct {
	RetryAfterSeconds int
}

func (e *UserTxVerifyRateLimitError) Error() string {
	return fmt.Sprintf("deposit verification rate limited; retry after %ds", e.RetryAfterSeconds)
}

// UserDepositTxVerifyRequest is the user-supplied input for POST /api/v1/crypto/deposits/verify-tx.
type UserDepositTxVerifyRequest struct {
	Chain  string `json:"chain"`
	TxHash string `json:"tx_hash"`
}

// UserDepositTxVerifyResult is the sanitized user-facing verification outcome.
// It never reveals transactions or addresses that do not belong to the caller.
type UserDepositTxVerifyResult struct {
	Status                string  `json:"status"`
	Chain                 string  `json:"chain"`
	TxHash                string  `json:"tx_hash"`
	Token                 string  `json:"token,omitempty"`
	Amount                string  `json:"amount,omitempty"`
	Credited              float64 `json:"credited,omitempty"`
	Provisional           bool    `json:"provisional,omitempty"`
	Confirmations         uint64  `json:"confirmations,omitempty"`
	RequiredConfirmations uint64  `json:"required_confirmations,omitempty"`
	MinAmount             float64 `json:"min_amount,omitempty"`
	Reason                string  `json:"reason,omitempty"`
}

type verifiedTxSnapshot struct {
	notFound    bool
	pool        *rpc.Pool
	blockNumber uint64
	blockHash   string
	blockTime   time.Time
	head        uint64
	final       bool
	transfers   []scanner.Transfer
}

type userTxVerifyRateEntry struct {
	lastAt     time.Time
	timestamps []time.Time
}

type userTxVerifyState struct {
	rateMu sync.Mutex
	rates  map[int64]*userTxVerifyRateEntry

	negMu    sync.Mutex
	negCache map[string]time.Time

	secMu    sync.Mutex
	secCache map[string]time.Time

	receiptSF singleflight.Group
	secSF     singleflight.Group

	// Optional seams for deterministic unit tests; production leaves them nil.
	now                func() time.Time
	fetchVerifiedTx    func(ctx context.Context, chain string, chainCfg scanner.ChainConfig, txHash string) (*verifiedTxSnapshot, error)
	securityRangeCheck func(ctx context.Context, pool *rpc.Pool, chainCfg scanner.ChainConfig, block uint64) error
	newProcessor       func(cfg CryptoConfig) userTxVerifyProcessor
}

type userTxVerifyProcessor interface {
	Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error)
	ProcessProvisional(ctx context.Context, t scanner.Transfer, decimals int) (bool, error)
	ProcessPending(ctx context.Context, t scanner.Transfer, decimals int) error
}

func (st *userTxVerifyState) clock() time.Time {
	if st != nil && st.now != nil {
		return st.now()
	}
	return time.Now()
}

// allowUser enforces 1 request / 3s AND 20 requests / 1 minute per userID.
func (st *userTxVerifyState) allowUser(userID int64) (bool, int) {
	now := st.clock()
	st.rateMu.Lock()
	defer st.rateMu.Unlock()
	if st.rates == nil {
		st.rates = make(map[int64]*userTxVerifyRateEntry, 64)
	}
	cutoff := now.Add(-userTxVerifyWindow)
	if len(st.rates) >= userTxVerifyMaxTrackedUsers {
		for uid, entry := range st.rates {
			if entry == nil || entry.lastAt.Before(cutoff) {
				delete(st.rates, uid)
			}
		}
	}
	entry := st.rates[userID]
	if entry == nil {
		if len(st.rates) >= userTxVerifyMaxTrackedUsers {
			return false, int(userTxVerifyMinInterval / time.Second)
		}
		entry = &userTxVerifyRateEntry{}
		st.rates[userID] = entry
	}
	if !entry.lastAt.IsZero() {
		if elapsed := now.Sub(entry.lastAt); elapsed < userTxVerifyMinInterval {
			return false, ceilSeconds(userTxVerifyMinInterval - elapsed)
		}
	}
	kept := entry.timestamps[:0]
	for _, ts := range entry.timestamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	entry.timestamps = kept
	if len(entry.timestamps) >= userTxVerifyMaxPerWindow {
		wait := entry.timestamps[0].Add(userTxVerifyWindow).Sub(now)
		return false, ceilSeconds(wait)
	}
	entry.lastAt = now
	entry.timestamps = append(entry.timestamps, now)
	return true, 0
}

func ceilSeconds(d time.Duration) int {
	if d <= 0 {
		return 1
	}
	sec := int((d + time.Second - 1) / time.Second)
	if sec < 1 {
		return 1
	}
	return sec
}

func (st *userTxVerifyState) isNegCached(key string) bool {
	now := st.clock()
	st.negMu.Lock()
	defer st.negMu.Unlock()
	exp, ok := st.negCache[key]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(st.negCache, key)
		return false
	}
	return true
}

func (st *userTxVerifyState) putNegCache(key string) {
	now := st.clock()
	st.negMu.Lock()
	defer st.negMu.Unlock()
	if st.negCache == nil {
		st.negCache = make(map[string]time.Time, 64)
	}
	if len(st.negCache) >= userTxVerifyMaxNegCacheSize {
		for k, exp := range st.negCache {
			if !now.Before(exp) {
				delete(st.negCache, k)
			}
		}
		if len(st.negCache) >= userTxVerifyMaxNegCacheSize {
			st.negCache = make(map[string]time.Time, 64)
		}
	}
	st.negCache[key] = now.Add(userTxVerifyNegCacheTTL)
}

func (st *userTxVerifyState) isSecCached(key string) bool {
	now := st.clock()
	st.secMu.Lock()
	defer st.secMu.Unlock()
	exp, ok := st.secCache[key]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(st.secCache, key)
		return false
	}
	return true
}

func (st *userTxVerifyState) putSecCache(key string) {
	now := st.clock()
	st.secMu.Lock()
	defer st.secMu.Unlock()
	if st.secCache == nil {
		st.secCache = make(map[string]time.Time, 64)
	}
	if len(st.secCache) >= userTxVerifyMaxSecCacheSize {
		for k, exp := range st.secCache {
			if !now.Before(exp) {
				delete(st.secCache, k)
			}
		}
		if len(st.secCache) >= userTxVerifyMaxSecCacheSize {
			st.secCache = make(map[string]time.Time, 64)
		}
	}
	st.secCache[key] = now.Add(userTxVerifySecCacheTTL)
}

// normalizeUserVerifyTxHash strictly validates ^0x[0-9a-fA-F]{64}$ (rejecting
// uppercase 0X, wrong length, non-hex characters, or the zero hash) and returns
// the canonical lowercase hash.
func normalizeUserVerifyTxHash(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 66 || s[0] != '0' || s[1] != 'x' {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return "", false
		}
	}
	lowered := strings.ToLower(s)
	if scanner.IsZeroHash(lowered) {
		return "", false
	}
	return lowered, true
}

func userConfirmationsAt(head, block, required uint64) uint64 {
	if head <= block {
		return 0
	}
	depth := head - block
	if required > 0 && depth > required {
		return required
	}
	return depth
}

// VerifyUserDepositTx lets an authenticated user submit a transaction hash on
// an enabled HD EVM chain to immediately verify and credit their own deposit
// without waiting for the full-address scanner cycle.
//
// Security invariants:
//   - Only transfers to the caller's own active assigned HD EVM address and
//     trusted watched token contracts are considered.
//   - Non-existent, unmined, reverted, unwatched, or third-party transactions
//     all collapse to the identical neutral "not_found_yet" response (zero IDOR).
//   - Any crediting path (both 0-conf provisional and final) runs a single-block
//     [block, block] outflow security check first and executes exclusively through
//     the standard ledger.Ledger + DepositCreditor pipeline (preserving unique
//     keys, out_trade_no idempotency, provisional locking, and PR #1222 guards).
func (s *Service) VerifyUserDepositTx(ctx context.Context, userID int64, req UserDepositTxVerifyRequest) (*UserDepositTxVerifyResult, error) {
	if s == nil || s.db == nil || s.creditor == nil || s.addresses == nil {
		return nil, ErrUserTxVerifyUnavailable
	}
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if userID <= 0 {
		return nil, ErrUserTxVerifyInvalid
	}

	chain := strings.ToLower(strings.TrimSpace(req.Chain))
	txHash, validHash := normalizeUserVerifyTxHash(req.TxHash)
	if !validHash {
		return nil, ErrUserTxVerifyInvalidTxHash
	}

	if err := s.userVerifySecurityGate(ctx); err != nil {
		return nil, err
	}

	cfg := s.freshConfig(ctx)
	if !cfg.Enabled {
		return nil, ErrUserTxVerifyDisabled
	}
	if !IsEVMChain(chain) || !slices.Contains(cfg.Chains, chain) {
		return nil, ErrUserTxVerifyInvalidChain
	}

	confDepth, okConf := cfg.Confirmations[chain]
	if !okConf || confDepth < 0 {
		confDepth = DefaultCryptoConfig().Confirmations[chain]
	}
	scanSpan, okSpan := cfg.ScanRange[chain]
	if !okSpan || scanSpan <= 0 {
		scanSpan = DefaultCryptoConfig().ScanRange[chain]
	}
	chainCfg, ok := chainScanConfig(chain, confDepth, scanSpan, cfg.ScanConcurrency[chain])
	if !ok {
		return nil, ErrUserTxVerifyInvalidChain
	}

	// Enforce per-user throttling before touching DB/RPC for transaction lookup.
	if allowed, retryAfter := s.userVerify.allowUser(userID); !allowed {
		return nil, &UserTxVerifyRateLimitError{RetryAfterSeconds: retryAfter}
	}

	// Strict ownership boundary: load only THIS caller's active HD EVM addresses.
	ownAddrs, err := s.loadUserActiveEVMAddresses(ctx, userID)
	if err != nil {
		slog.Warn("[cryptopay] user tx verify failed to load caller addresses", "user_id", userID, "cause", rpc.SafeError(err))
		return nil, ErrUserTxVerifyUnavailable
	}
	neutral := &UserDepositTxVerifyResult{
		Status: UserTxVerifyStatusNotFoundYet,
		Chain:  chain,
		TxHash: txHash,
	}
	if len(ownAddrs) == 0 {
		return neutral, nil
	}

	// Fast DB short-circuit for already-resolved transfers belonging to this user.
	existingRows, err := s.loadUserTxDepositRows(ctx, userID, chain, txHash, ownAddrs, nil)
	if err != nil {
		slog.Warn("[cryptopay] user tx verify pre-check failed", "user_id", userID, "chain", chain, "tx", txHash, "cause", rpc.SafeError(err))
		return nil, ErrUserTxVerifyUnavailable
	}
	if res, done := summarizeExistingUserTxRows(existingRows, chain, txHash, chainCfg.Confirmations, cfg.CreditMinAmount); done {
		if res.Status == UserTxVerifyStatusAlreadyCredited {
			s.notifyUserCredited(userID)
		}
		return res, nil
	}

	// Chain-level negative cache & singleflight keyed by (chain, tx_hash).
	// Shared data contains only public receipt/block observations; ownership
	// filtering happens strictly outside singleflight per caller.
	flightKey := chain + "|" + txHash
	if s.userVerify.isNegCached(flightKey) {
		return neutral, nil
	}

	snapshot, err := s.loadVerifiedTxSnapshot(ctx, flightKey, chain, chainCfg, txHash)
	if err != nil {
		return nil, err
	}
	if snapshot == nil || snapshot.notFound {
		return neutral, nil
	}

	// Exclude platform own-wallet senders (sweeps/gas top-ups) and filter
	// strictly to watched ERC-20 transfers destined for THIS user's active HD address.
	ownSenders := make(map[string]struct{}, 4)
	for _, addr := range s.ownWalletAddresses(ctx) {
		ownSenders[strings.ToLower(addr)] = struct{}{}
	}
	type matchedTransfer struct {
		transfer scanner.Transfer
		decimals int
	}
	var matched []matchedTransfer
	var matchedLogs []int
	for _, tr := range snapshot.transfers {
		if tr.Amount == nil || tr.Amount.Sign() <= 0 {
			continue
		}
		if _, isOwnSender := ownSenders[strings.ToLower(tr.From)]; isOwnSender {
			continue
		}
		decimals, watched := watchedTokenDecimals(chain, tr.Token)
		if !watched || strings.EqualFold(tr.Token, scanner.NativeToken) {
			continue
		}
		if _, ownedByCaller := ownAddrs[strings.ToLower(tr.To)]; !ownedByCaller {
			continue
		}
		tr.BlockTimestamp = snapshot.blockTime
		matched = append(matched, matchedTransfer{transfer: tr, decimals: decimals})
		matchedLogs = append(matchedLogs, tr.LogIndex)
	}
	if len(matched) == 0 {
		// Crucial anti-IDOR invariant: a valid tx for another user or an
		// unsupported token looks identical to an unmined/non-existent tx.
		return neutral, nil
	}

	confs := userConfirmationsAt(snapshot.head, snapshot.blockNumber, chainCfg.Confirmations)
	if snapshot.final && confs < chainCfg.Confirmations {
		confs = chainCfg.Confirmations
	}

	// Any credit (final or 0-conf provisional) MUST pass single-block [block, block]
	// outflow security scanning first. Failure fails closed to pending-only.
	wantCredit := snapshot.final || cfg.InstantCreditOn()
	securityOK := false
	if wantCredit {
		secErr := s.runUserVerifySingleBlockSecurity(ctx, snapshot.pool, chainCfg, snapshot.blockNumber, snapshot.blockHash)
		if secErr != nil {
			if errors.Is(secErr, wallet.ErrSecurityLocked) || errors.Is(secErr, ErrUserTxVerifySecurityLocked) || s.securityPaused.Load() {
				return nil, ErrUserTxVerifySecurityLocked
			}
			slog.Warn("[cryptopay] user tx verify single-block security check unavailable; deferring to pending",
				"user_id", userID, "chain", chain, "tx", txHash, "block", snapshot.blockNumber, "cause", rpc.SafeError(secErr))
		} else {
			securityOK = true
		}
	}

	processor := s.buildUserVerifyProcessor(cfg)
	processCtx, cancelProcess := context.WithTimeout(context.WithoutCancel(ctx), userTxVerifyProcessTimeout)
	defer cancelProcess()

	newlyCredited := 0
	var lastProcessErr error
	for _, item := range matched {
		if snapshot.final && securityOK {
			credited, pErr := processor.Process(processCtx, item.transfer, item.decimals)
			if pErr != nil {
				lastProcessErr = pErr
				slog.Warn("[cryptopay] user tx verify final credit attempt failed",
					"user_id", userID, "chain", chain, "tx", txHash, "log_index", item.transfer.LogIndex, "cause", rpc.SafeError(pErr))
				continue
			}
			if credited {
				newlyCredited++
				s.updateUserVerifyConfirmations(processCtx, chain, txHash, item.transfer.LogIndex, "credited", chainCfg.Confirmations)
			}
			continue
		}
		if cfg.InstantCreditOn() && securityOK {
			credited, pErr := processor.ProcessProvisional(processCtx, item.transfer, item.decimals)
			if pErr != nil {
				lastProcessErr = pErr
				slog.Warn("[cryptopay] user tx verify provisional credit attempt failed",
					"user_id", userID, "chain", chain, "tx", txHash, "log_index", item.transfer.LogIndex, "cause", rpc.SafeError(pErr))
				if !errors.Is(pErr, usdtrate.ErrUnavailable) {
					continue
				}
			}
			if credited {
				newlyCredited++
				s.updateUserVerifyConfirmations(processCtx, chain, txHash, item.transfer.LogIndex, "credited", confs)
				continue
			}
			s.updateUserVerifyConfirmations(processCtx, chain, txHash, item.transfer.LogIndex, "pending", confs)
			continue
		}
		// Confirmation-gated path (instant credit off, or security scan failed closed).
		if pErr := processor.ProcessPending(processCtx, item.transfer, item.decimals); pErr != nil {
			lastProcessErr = pErr
			slog.Warn("[cryptopay] user tx verify record pending failed",
				"user_id", userID, "chain", chain, "tx", txHash, "log_index", item.transfer.LogIndex, "cause", rpc.SafeError(pErr))
			continue
		}
		s.updateUserVerifyConfirmations(processCtx, chain, txHash, item.transfer.LogIndex, "pending", confs)
	}

	readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), userTxVerifyReadBackTimeout)
	defer cancelRead()
	afterRows, readErr := s.loadUserTxDepositRows(readCtx, userID, chain, txHash, ownAddrs, matchedLogs)
	if readErr != nil {
		slog.Warn("[cryptopay] user tx verify read-back failed", "user_id", userID, "chain", chain, "tx", txHash, "cause", rpc.SafeError(readErr))
		if newlyCredited > 0 {
			s.notifyUserCredited(userID)
		}
		return nil, ErrUserTxVerifyUnavailable
	}
	if len(afterRows) == 0 {
		if lastProcessErr != nil {
			if errors.Is(lastProcessErr, mode.ErrReadOnly) {
				return nil, lastProcessErr
			}
			return nil, ErrUserTxVerifyUnavailable
		}
		return neutral, nil
	}

	result := buildUserVerifyResultFromRows(afterRows, chain, txHash, confs, chainCfg.Confirmations, cfg.CreditMinAmount, newlyCredited)
	if result.Status == UserTxVerifyStatusCredited || result.Status == UserTxVerifyStatusProvisional || result.Status == UserTxVerifyStatusAlreadyCredited {
		s.notifyUserCredited(userID)
	}
	return result, nil
}

func (s *Service) userVerifySecurityGate(ctx context.Context) error {
	if err := s.depositConfirmGate(ctx); err != nil {
		if errors.Is(err, ErrDepositConfirmSecurityLocked) {
			return ErrUserTxVerifySecurityLocked
		}
		return ErrUserTxVerifyUnavailable
	}
	return nil
}

func (s *Service) loadUserActiveEVMAddresses(ctx context.Context, userID int64) (map[string]struct{}, error) {
	rows, err := s.addresses.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Family == addresses.FamilyEVM && row.Status == "active" && strings.TrimSpace(row.Address) != "" {
			out[strings.ToLower(strings.TrimSpace(row.Address))] = struct{}{}
		}
	}
	return out, nil
}

type userTxDepositRow struct {
	logIndex      int
	token         string
	amount        string
	status        string
	reason        string
	confirmations int64
	provisional   bool
	revokedAt     sql.NullTime
	credited      float64
}

func (s *Service) loadUserTxDepositRows(
	ctx context.Context,
	userID int64,
	chain, txHash string,
	ownAddrs map[string]struct{},
	logIndices []int,
) ([]userTxDepositRow, error) {
	if len(ownAddrs) == 0 {
		return nil, nil
	}
	sortedAddrs := make([]string, 0, len(ownAddrs))
	for addr := range ownAddrs {
		sortedAddrs = append(sortedAddrs, addr)
	}
	slices.Sort(sortedAddrs)
	args := []any{chain, txHash, userID}
	addrPlaceholders := make([]string, 0, len(sortedAddrs))
	for _, addr := range sortedAddrs {
		args = append(args, addr)
		addrPlaceholders = append(addrPlaceholders, fmt.Sprintf("$%d", len(args)))
	}
	query := `
		SELECT d.log_index, d.token, d.amount::text, d.status, COALESCE(d.reason, ''),
		       d.confirmations, d.provisional, d.revoked_at, COALESCE(o.amount, 0)
		  FROM deposit_transactions d
		  LEFT JOIN payment_orders o ON o.id = d.order_id AND o.user_id = $3
		 WHERE d.chain = $1 AND d.tx_hash = $2 AND lower(d.to_address) IN (` + strings.Join(addrPlaceholders, ", ") + `)`
	if len(logIndices) > 0 {
		logPlaceholders := make([]string, 0, len(logIndices))
		for _, idx := range logIndices {
			args = append(args, idx)
			logPlaceholders = append(logPlaceholders, fmt.Sprintf("$%d", len(args)))
		}
		query += ` AND d.log_index IN (` + strings.Join(logPlaceholders, ", ") + `)`
	}
	query += ` ORDER BY d.log_index ASC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []userTxDepositRow
	for rows.Next() {
		var r userTxDepositRow
		if err := rows.Scan(&r.logIndex, &r.token, &r.amount, &r.status, &r.reason,
			&r.confirmations, &r.provisional, &r.revokedAt, &r.credited); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func summarizeExistingUserTxRows(
	rows []userTxDepositRow,
	chain, txHash string,
	requiredConfs uint64,
	minAmount float64,
) (*UserDepositTxVerifyResult, bool) {
	if len(rows) == 0 {
		return nil, false
	}
	// If any row is still pending, proceed to live RPC verification so we can
	// immediately credit it if now final or 0-conf eligible.
	for _, r := range rows {
		if r.status == "pending" {
			return nil, false
		}
	}
	var creditedSum float64
	var anyCredited, anyProvisional bool
	var maxConfs uint64
	var firstToken, firstAmount string
	for _, r := range rows {
		if r.status == "credited" && !r.revokedAt.Valid {
			anyCredited = true
			creditedSum += r.credited
			if r.provisional {
				anyProvisional = true
			}
			if r.confirmations > 0 && uint64(r.confirmations) > maxConfs {
				maxConfs = uint64(r.confirmations)
			}
			if firstToken == "" {
				firstToken = tokenSymbol(chain, r.token)
				firstAmount = trimDecimalZeros(r.amount)
			}
		}
	}
	if anyCredited {
		if !anyProvisional && maxConfs < requiredConfs {
			maxConfs = requiredConfs
		}
		return &UserDepositTxVerifyResult{
			Status:                UserTxVerifyStatusAlreadyCredited,
			Chain:                 chain,
			TxHash:                txHash,
			Token:                 firstToken,
			Amount:                firstAmount,
			Credited:              creditedSum,
			Provisional:           anyProvisional,
			Confirmations:         maxConfs,
			RequiredConfirmations: requiredConfs,
		}, true
	}
	for _, r := range rows {
		if r.status == "ignored" && r.reason == ledger.ReasonBelowMin {
			return &UserDepositTxVerifyResult{
				Status:    UserTxVerifyStatusBelowMin,
				Chain:     chain,
				TxHash:    txHash,
				Token:     tokenSymbol(chain, r.token),
				Amount:    trimDecimalZeros(r.amount),
				MinAmount: minAmount,
				Reason:    r.reason,
			}, true
		}
	}
	for _, r := range rows {
		if r.status == "ignored" && r.reason == ledger.ReasonAboveMax {
			return &UserDepositTxVerifyResult{
				Status: UserTxVerifyStatusAboveMax,
				Chain:  chain,
				TxHash: txHash,
				Token:  tokenSymbol(chain, r.token),
				Amount: trimDecimalZeros(r.amount),
				Reason: r.reason,
			}, true
		}
	}
	// Revoked / reverted / dead_letter rows are terminal blacklists; return neutral.
	return &UserDepositTxVerifyResult{
		Status: UserTxVerifyStatusNotFoundYet,
		Chain:  chain,
		TxHash: txHash,
	}, true
}

func buildUserVerifyResultFromRows(
	rows []userTxDepositRow,
	chain, txHash string,
	liveConfs, requiredConfs uint64,
	minAmount float64,
	newlyCredited int,
) *UserDepositTxVerifyResult {
	var creditedSum float64
	var anyCredited, anyProvisional, anyPending bool
	var firstCreditedToken, firstCreditedAmount string
	var firstPendingToken, firstPendingAmount string
	var belowMinRow, aboveMaxRow *userTxDepositRow
	for i := range rows {
		r := &rows[i]
		switch {
		case r.status == "credited" && !r.revokedAt.Valid:
			anyCredited = true
			creditedSum += r.credited
			if r.provisional {
				anyProvisional = true
			}
			if firstCreditedToken == "" {
				firstCreditedToken = tokenSymbol(chain, r.token)
				firstCreditedAmount = trimDecimalZeros(r.amount)
			}
		case r.status == "pending":
			anyPending = true
			if firstPendingToken == "" {
				firstPendingToken = tokenSymbol(chain, r.token)
				firstPendingAmount = trimDecimalZeros(r.amount)
			}
		case r.status == "ignored" && r.reason == ledger.ReasonBelowMin && belowMinRow == nil:
			belowMinRow = r
		case r.status == "ignored" && r.reason == ledger.ReasonAboveMax && aboveMaxRow == nil:
			aboveMaxRow = r
		}
	}
	if anyCredited {
		status := UserTxVerifyStatusAlreadyCredited
		if newlyCredited > 0 {
			if anyProvisional {
				status = UserTxVerifyStatusProvisional
			} else {
				status = UserTxVerifyStatusCredited
			}
		}
		confs := liveConfs
		if !anyProvisional && confs < requiredConfs {
			confs = requiredConfs
		}
		return &UserDepositTxVerifyResult{
			Status:                status,
			Chain:                 chain,
			TxHash:                txHash,
			Token:                 firstCreditedToken,
			Amount:                firstCreditedAmount,
			Credited:              creditedSum,
			Provisional:           anyProvisional,
			Confirmations:         confs,
			RequiredConfirmations: requiredConfs,
		}
	}
	if anyPending {
		return &UserDepositTxVerifyResult{
			Status:                UserTxVerifyStatusPending,
			Chain:                 chain,
			TxHash:                txHash,
			Token:                 firstPendingToken,
			Amount:                firstPendingAmount,
			Confirmations:         liveConfs,
			RequiredConfirmations: requiredConfs,
		}
	}
	if belowMinRow != nil {
		return &UserDepositTxVerifyResult{
			Status:    UserTxVerifyStatusBelowMin,
			Chain:     chain,
			TxHash:    txHash,
			Token:     tokenSymbol(chain, belowMinRow.token),
			Amount:    trimDecimalZeros(belowMinRow.amount),
			MinAmount: minAmount,
			Reason:    belowMinRow.reason,
		}
	}
	if aboveMaxRow != nil {
		return &UserDepositTxVerifyResult{
			Status: UserTxVerifyStatusAboveMax,
			Chain:  chain,
			TxHash: txHash,
			Token:  tokenSymbol(chain, aboveMaxRow.token),
			Amount: trimDecimalZeros(aboveMaxRow.amount),
			Reason: aboveMaxRow.reason,
		}
	}
	return &UserDepositTxVerifyResult{
		Status: UserTxVerifyStatusNotFoundYet,
		Chain:  chain,
		TxHash: txHash,
	}
}

func (s *Service) loadVerifiedTxSnapshot(
	ctx context.Context,
	flightKey, chain string,
	chainCfg scanner.ChainConfig,
	txHash string,
) (*verifiedTxSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Detach from a single caller's cancellation so concurrent waiters sharing
	// the singleflight key are not aborted if one caller closes its tab.
	resCh := s.userVerify.receiptSF.DoChan(flightKey, func() (any, error) {
		rpcCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), userTxVerifyRPCTimeout)
		defer cancel()
		var snap *verifiedTxSnapshot
		var err error
		if s.userVerify.fetchVerifiedTx != nil {
			snap, err = s.userVerify.fetchVerifiedTx(rpcCtx, chain, chainCfg, txHash)
		} else {
			snap, err = s.fetchVerifiedTxOnChain(rpcCtx, chain, chainCfg, txHash)
		}
		if err == nil && snap != nil && snap.notFound {
			s.userVerify.putNegCache(flightKey)
		}
		return snap, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-resCh:
		if res.Err != nil {
			return nil, res.Err
		}
		snap, _ := res.Val.(*verifiedTxSnapshot)
		return snap, nil
	}
}

func (s *Service) fetchVerifiedTxOnChain(
	ctx context.Context,
	chain string,
	chainCfg scanner.ChainConfig,
	txHash string,
) (*verifiedTxSnapshot, error) {
	basePool, err := s.depositPool(chain)
	if err != nil {
		return nil, ErrUserTxVerifyRPCUnavailable
	}
	pool, err := scanner.VerifiedChainPool(ctx, basePool, chain)
	if err != nil {
		slog.Warn("[cryptopay] user tx verify chain pool verification failed", "chain", chain, "cause", rpc.SafeError(err))
		return nil, ErrUserTxVerifyRPCUnavailable
	}
	receipt, err := scanner.VerifyTransaction(ctx, pool, txHash)
	if err != nil {
		if errors.Is(err, scanner.ErrReceiptNotFound) || errors.Is(err, scanner.ErrTransactionReverted) {
			return &verifiedTxSnapshot{notFound: true}, nil
		}
		slog.Warn("[cryptopay] user tx verify receipt lookup failed", "chain", chain, "tx", txHash, "cause", rpc.SafeError(err))
		return nil, ErrUserTxVerifyRPCUnavailable
	}
	blockTime, err := scanner.VerifyCanonicalBlockTimestamp(ctx, pool, receipt)
	if err != nil {
		if errors.Is(err, scanner.ErrNonCanonicalBlock) {
			return &verifiedTxSnapshot{notFound: true}, nil
		}
		slog.Warn("[cryptopay] user tx verify canonical block check failed", "chain", chain, "tx", txHash, "cause", rpc.SafeError(err))
		return nil, ErrUserTxVerifyRPCUnavailable
	}
	transfers, err := scanner.ExtractReceiptTransfers(chain, receipt)
	if err != nil {
		return &verifiedTxSnapshot{notFound: true}, nil
	}
	head, headErr := pool.BlockNumber(ctx)
	if headErr != nil {
		head = receipt.BlockNumber
	}
	final, finalErr := scanner.TransactionIsFinalForChain(ctx, pool, chain, receipt.BlockNumber, chainCfg.Confirmations)
	if finalErr != nil {
		// Fail closed on finality: never claim final when safe/finalized check failed.
		final = false
	}
	return &verifiedTxSnapshot{
		pool:        pool,
		blockNumber: receipt.BlockNumber,
		blockHash:   receipt.BlockHash,
		blockTime:   blockTime,
		head:        head,
		final:       final,
		transfers:   transfers,
	}, nil
}

func (s *Service) runUserVerifySingleBlockSecurity(
	ctx context.Context,
	pool *rpc.Pool,
	chainCfg scanner.ChainConfig,
	blockNumber uint64,
	blockHash string,
) error {
	if s.securityPaused.Load() {
		return ErrUserTxVerifySecurityLocked
	}
	secKey := chainCfg.Chain + "|" + strconv.FormatUint(blockNumber, 10) + "|" + strings.ToLower(strings.TrimSpace(blockHash))
	if blockHash != "" && s.userVerify.isSecCached(secKey) {
		return nil
	}
	resCh := s.userVerify.secSF.DoChan(secKey, func() (any, error) {
		if s.securityPaused.Load() {
			return nil, ErrUserTxVerifySecurityLocked
		}
		secCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), userTxVerifySecurityTimeout)
		defer cancel()
		var err error
		if s.userVerify.securityRangeCheck != nil {
			err = s.userVerify.securityRangeCheck(secCtx, pool, chainCfg, blockNumber)
		} else {
			if pool == nil {
				return nil, ErrUserTxVerifyRPCUnavailable
			}
			err = s.scanWalletOutflows(secCtx, scanner.NewEVMScanner(pool), pool, chainCfg, blockNumber, blockNumber)
		}
		if err == nil && blockHash != "" && !s.securityPaused.Load() {
			s.userVerify.putSecCache(secKey)
		}
		return nil, err
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case res := <-resCh:
		return res.Err
	}
}

func (s *Service) buildUserVerifyProcessor(cfg CryptoConfig) userTxVerifyProcessor {
	if s.userVerify.newProcessor != nil {
		return s.userVerify.newProcessor(cfg)
	}
	led := ledger.New(s.db, s.creditor, newAddressResolver(s.addresses),
		cfg.CreditMinAmount, cfg.CreditMaxAmount, cfg.CreditMultiplier)
	led.SetNativePricer(s.liveNativePricer())
	led.SetCreditRateProvider(s.liveCreditRateProvider(cfg))
	led.SetInstantCredit(cfg.InstantCreditOn(), cfg.InstantCreditMinAmount)
	led.SetCreditedNotifier(func(_ context.Context, t scanner.Transfer, decimals int, uid int64, _ float64, _ bool) {
		s.notifyUserCredited(uid)
		s.mu.RLock()
		disp := s.autoGas
		s.mu.RUnlock()
		disp.Enqueue(t, decimals, uid)
	})
	return led
}

func (s *Service) updateUserVerifyConfirmations(ctx context.Context, chain, txHash string, logIndex int, status string, confirmations uint64) {
	if s == nil || s.db == nil {
		return
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE deposit_transactions SET confirmations = $1
		WHERE chain = $2 AND tx_hash = $3 AND log_index = $4 AND status = $5 AND confirmations <> $1`,
		int64(confirmations), chain, strings.ToLower(txHash), logIndex, status); err != nil {
		slog.Warn("[cryptopay] user tx verify confirmations update skipped",
			"chain", chain, "tx", txHash, "log_index", logIndex, "cause", rpc.SafeError(err))
	}
}
