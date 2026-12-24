package cryptopay

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	solanago "github.com/gagliardetto/solana-go"
	"github.com/shopspring/decimal"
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
	// 2s negative cache stays strictly shorter than the 3s per-user cooldown so
	// a legitimate user retrying right after cooldown never hits their own stale miss.
	userTxVerifyNegCacheTTL     = 2 * time.Second
	userTxVerifyMaxNegCacheSize = 8192
	userTxVerifySecCacheTTL     = 30 * time.Second
	userTxVerifyMaxSecCacheSize = 4096
	userTxVerifyMaxInflightRPC  = 16
	userTxVerifyRPCTimeout      = 12 * time.Second
	userTxVerifySecurityTimeout = 10 * time.Second
	userTxVerifyProcessTimeout  = 20 * time.Second
	userTxVerifyReadBackTimeout = 5 * time.Second

	walletSecuritySettingKey = "crypto.wallet.security.v1"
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

// UserTxVerifyRateLimitError signals that the caller hit per-user or global verify-tx throttling.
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
	notFound       bool
	pool           *rpc.Pool
	blockNumber    uint64
	blockHash      string
	blockTime      time.Time
	head           uint64
	final          bool
	transfers      []scanner.Transfer
	solanaOutflows []scanner.SolanaOutflow
}

type userTxVerifyRateEntry struct {
	lastAt     time.Time
	timestamps []time.Time
}

type cachedVerifyRPCPool struct {
	rawRPC string
	pool   *rpc.Pool
}

type userTxVerifyState struct {
	rateMu sync.Mutex
	rates  map[int64]*userTxVerifyRateEntry

	negMu    sync.Mutex
	negCache map[string]time.Time

	secMu    sync.Mutex
	secCache map[string]time.Time

	poolMu         sync.Mutex
	delegatedPools map[string]cachedVerifyRPCPool

	inflightRPC    atomic.Int32
	maxInflightRPC int32 // defaults to userTxVerifyMaxInflightRPC when <= 0

	receiptSF singleflight.Group
	secSF     singleflight.Group

	// Optional seams for deterministic unit tests; production leaves them nil.
	now                func() time.Time
	fetchVerifiedTx    func(ctx context.Context, chain string, chainCfg scanner.ChainConfig, txHash string) (*verifiedTxSnapshot, error)
	securityRangeCheck func(ctx context.Context, pool *rpc.Pool, chainCfg scanner.ChainConfig, block uint64) error
	solanaOutflowCheck func(ctx context.Context, out scanner.SolanaOutflow) error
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

func (st *userTxVerifyState) tryAcquireRPCSlot() bool {
	limit := st.maxInflightRPC
	if limit <= 0 {
		limit = userTxVerifyMaxInflightRPC
	}
	for {
		cur := st.inflightRPC.Load()
		if cur >= limit {
			return false
		}
		if st.inflightRPC.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (st *userTxVerifyState) releaseRPCSlot() {
	st.inflightRPC.Add(-1)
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

// normalizeUserVerifySolanaSignature strictly decodes a canonical Base58 Solana
// transaction signature (exact 64 bytes, non-zero) and preserves original casing.
func normalizeUserVerifySolanaSignature(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 64 || len(s) > 100 {
		return "", false
	}
	sig, err := solanago.SignatureFromBase58(s)
	if err != nil || sig.IsZero() {
		return "", false
	}
	if sig.String() != s {
		return "", false
	}
	return s, true
}

func normalizeUserVerifyTxHashForChain(chain, raw string) (string, bool) {
	if chain == ChainSolana {
		return normalizeUserVerifySolanaSignature(raw)
	}
	return normalizeUserVerifyTxHash(raw)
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
//   - Per-user rate limit executes right after pure in-memory format checks,
//     before acquiring wallet mutexes or querying PostgreSQL/RPC.
//   - Wallet security lock always checks PostgreSQL crypto.wallet.security.v1
//     directly (even when a v3 shard vault is sealed with st.Ready == false).
//   - Only transfers to the caller's own active assigned HD EVM address and
//     trusted watched token contracts are considered; all non-owned / unmined /
//     reverted transactions return identical neutral "not_found_yet" (zero IDOR).
//   - Final crediting re-verifies canonical block header AFTER finality check
//     (matching scanner/worker.go) to block multi-node fork races.
//   - Existing unlinked pending rows whose canonical block/log shifted on reorg
//     are CAS-updated before crediting so recheckCredited never claws back valid funds.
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

	// Pure in-memory format validation before consuming rate limit or touching locks/DB.
	chain := strings.ToLower(strings.TrimSpace(req.Chain))
	if !KnownChain(chain) {
		return nil, ErrUserTxVerifyInvalidChain
	}
	txHash, validHash := normalizeUserVerifyTxHashForChain(chain, req.TxHash)
	if !validHash {
		return nil, ErrUserTxVerifyInvalidTxHash
	}

	// Enforce per-user throttling BEFORE wallet lock / PG security / config DB reads
	// so spam cannot contend on wallet.Manager.mu or hammer PostgreSQL.
	if allowed, retryAfter := s.userVerify.allowUser(userID); !allowed {
		return nil, &UserTxVerifyRateLimitError{RetryAfterSeconds: retryAfter}
	}

	if err := s.userVerifySecurityGate(ctx); err != nil {
		return nil, err
	}

	cfg := s.freshConfig(ctx)
	if !cfg.Enabled {
		return nil, ErrUserTxVerifyDisabled
	}
	if !slices.Contains(cfg.Chains, chain) {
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

	// Strict ownership boundary: load only THIS caller's active HD addresses for the chain family.
	var ownAddrs map[string]struct{}
	var err error
	if chain == ChainSolana {
		ownAddrs, err = s.loadUserActiveSolanaAddresses(ctx, userID)
	} else {
		ownAddrs, err = s.loadUserActiveEVMAddresses(ctx, userID)
	}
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

	// Load any existing DB rows for this caller & tx_hash so we can:
	//   1) CAS-sync pending rows whose canonical block/log shifted on reorg,
	//   2) skip redundant processing for individual logs already settled in DB,
	//   3) gracefully fall back to already_credited if RPC is temporarily down
	//      or the old receipt was pruned.
	// Crucially, we NEVER short-circuit BEFORE checking the on-chain receipt:
	// a multi-log batch transaction may have one already-credited or below_min
	// log in DB alongside another unscanned valid transfer to the same user.
	existingRows, err := s.loadUserTxDepositRows(ctx, userID, chain, txHash, ownAddrs, nil)
	if err != nil {
		slog.Warn("[cryptopay] user tx verify pre-check failed", "user_id", userID, "chain", chain, "tx", txHash, "cause", rpc.SafeError(err))
		return nil, ErrUserTxVerifyUnavailable
	}

	// Chain-level negative cache & singleflight keyed by (chain, tx_hash).
	// Shared data contains only public receipt/block observations; ownership
	// filtering happens strictly outside singleflight per caller.
	flightKey := chain + "|" + txHash
	if s.userVerify.isNegCached(flightKey) {
		if res, ok := summarizeAlreadyCreditedUserTxRows(existingRows, chain, txHash, chainCfg.Confirmations); ok {
			s.notifyUserCredited(userID)
			return res, nil
		}
		return neutral, nil
	}

	snapshot, err := s.loadVerifiedTxSnapshot(ctx, flightKey, chain, chainCfg, cfg, txHash)
	if err != nil {
		if res, ok := summarizeAlreadyCreditedUserTxRows(existingRows, chain, txHash, chainCfg.Confirmations); ok {
			s.notifyUserCredited(userID)
			return res, nil
		}
		return nil, err
	}
	if snapshot == nil || snapshot.notFound {
		if res, ok := summarizeAlreadyCreditedUserTxRows(existingRows, chain, txHash, chainCfg.Confirmations); ok {
			s.notifyUserCredited(userID)
			return res, nil
		}
		return neutral, nil
	}

	// Exclude platform own-wallet senders (sweeps/gas top-ups) and filter
	// strictly to watched transfers destined for THIS user's active HD address.
	ownSenders := make(map[string]struct{}, 4)
	if chain == ChainSolana {
		ownList, ownErr := s.ownSolanaWalletAddressesStrict(ctx)
		if ownErr != nil {
			slog.Warn("[cryptopay] user tx verify failed to resolve own solana wallets", "tx", txHash, "cause", rpc.SafeError(ownErr))
			return nil, ErrUserTxVerifyUnavailable
		}
		for _, addr := range ownList {
			ownSenders[addr] = struct{}{}
		}
	} else {
		for _, addr := range s.ownWalletAddresses(ctx) {
			ownSenders[strings.ToLower(addr)] = struct{}{}
		}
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
		if _, isOwnSender := ownSenders[NormalizeAddress(chain, tr.From)]; isOwnSender {
			continue
		}
		decimals, watched := watchedTokenDecimals(chain, tr.Token)
		if !watched {
			continue
		}
		// EVM verify-tx remains ERC-20 only (native ETH/BNB goes through block/txlist);
		// Solana verify-tx supports SPL USDT/USDC AND native SOL.
		if chain != ChainSolana && strings.EqualFold(tr.Token, scanner.NativeToken) {
			continue
		}
		if _, ownedByCaller := ownAddrs[NormalizeAddress(chain, tr.To)]; !ownedByCaller {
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

	// Determine which matched logs still need ledger processing vs are already
	// settled in DB (credited non-revoked, or ignored on the same canonical block).
	settledByLog := make(map[int]userTxDepositRow, len(existingRows))
	for _, r := range existingRows {
		if r.status == "credited" && !r.revokedAt.Valid {
			settledByLog[r.logIndex] = r
		} else if r.status == "ignored" && r.blockNumber == int64(snapshot.blockNumber) && EqualTxHash(chain, r.blockHash, snapshot.blockHash) {
			settledByLog[r.logIndex] = r
		}
	}
	var toProcess []matchedTransfer
	for _, item := range matched {
		if _, settled := settledByLog[item.transfer.LogIndex]; !settled {
			toProcess = append(toProcess, item)
		}
	}
	if len(toProcess) == 0 {
		matchedExisting := make([]userTxDepositRow, 0, len(matchedLogs))
		for _, idx := range matchedLogs {
			if row, ok := settledByLog[idx]; ok {
				matchedExisting = append(matchedExisting, row)
			}
		}
		result := buildUserVerifyResultFromRows(matchedExisting, chain, txHash, confs, chainCfg.Confirmations, cfg.CreditMinAmount, 0)
		if result.Status == UserTxVerifyStatusAlreadyCredited {
			s.notifyUserCredited(userID)
		}
		return result, nil
	}

	// Any credit (final or 0-conf provisional) MUST pass single-block [block, block]
	// outflow security scanning bound to this verified canonical block first.
	// Transient scanner failure fails closed to pending-only.
	wantCredit := snapshot.final || cfg.InstantCreditOn()
	securityOK := false
	if wantCredit {
		if chain == ChainSolana {
			// Solana tx is already fetched at finalized commitment with meta.err == nil.
			if s.securityPaused.Load() {
				return nil, ErrUserTxVerifySecurityLocked
			}
			solanaSecOK := true
			for _, out := range snapshot.solanaOutflows {
				if out.Amount == nil || out.Amount.Sign() <= 0 {
					continue
				}
				_, isPlatformDeposit := ownAddrs[out.From]
				if !isPlatformDeposit && s.addresses != nil {
					if assigned, lookErr := s.addresses.LookupAny(ctx, addresses.FamilySolana, out.From); lookErr == nil && assigned != nil {
						isPlatformDeposit = true
					}
				}
				if !isPlatformDeposit {
					continue
				}
				checkOutflow := s.handleSolanaOutflow
				if s.userVerify.solanaOutflowCheck != nil {
					checkOutflow = s.userVerify.solanaOutflowCheck
				}
				if outErr := checkOutflow(ctx, out); outErr != nil {
					if errors.Is(outErr, wallet.ErrSecurityLocked) || s.securityPaused.Load() {
						return nil, ErrUserTxVerifySecurityLocked
					}
					slog.Warn("[cryptopay] user tx verify solana outflow guard unavailable; deferring to pending",
						"user_id", userID, "tx", txHash, "from", out.From, "cause", rpc.SafeError(outErr))
					solanaSecOK = false
					break
				}
			}
			securityOK = solanaSecOK
		} else {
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
	}

	processor := s.buildUserVerifyProcessor(cfg)
	processCtx, cancelProcess := context.WithTimeout(context.WithoutCancel(ctx), userTxVerifyProcessTimeout)
	defer cancelProcess()

	newlyCredited := 0
	var lastProcessErr error
	for _, item := range toProcess {
		// If an earlier scan recorded this transfer as pending at a now-orphaned
		// block/log_index, CAS-sync its canonical (block_number, block_hash, log_index)
		// before crediting so recheckCredited will never falsely claw back valid funds.
		canCreditItem, syncErr := s.syncReincludedPendingRow(processCtx, existingRows, item.transfer, item.decimals)
		if syncErr != nil {
			lastProcessErr = syncErr
			slog.Warn("[cryptopay] user tx verify pending reorg sync failed",
				"user_id", userID, "chain", chain, "tx", txHash, "log_index", item.transfer.LogIndex, "cause", rpc.SafeError(syncErr))
			continue
		}
		if !canCreditItem {
			// A prior linked/conflicting order exists on the old log identity; leave
			// untouched for reconcile/manual reconciliation instead of minting twice.
			continue
		}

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

// userVerifySecurityGate enforces BOTH in-memory/wallet security status AND
// persisted PostgreSQL crypto.wallet.security.v1 lock state. When the managed
// wallet has security monitoring active, depositConfirmGate -> WalletSecurity ->
// wallet.Status authoritatively verifies crypto.wallet.security.v1 (including
// sealed v3 vaults via the lightweight updated_at:xmin cache probe). When the
// wallet is nil or lacks a security key, checkPersistedWalletSecurityLock
// provides direct fail-closed fallback protection.
func (s *Service) userVerifySecurityGate(ctx context.Context) error {
	if s.securityPaused.Load() {
		return ErrUserTxVerifySecurityLocked
	}
	if s.wallet == nil || !s.wallet.SecurityMonitoringActive() {
		if err := s.checkPersistedWalletSecurityLock(ctx); err != nil {
			return err
		}
	}
	if err := s.depositConfirmGate(ctx); err != nil {
		if errors.Is(err, ErrDepositConfirmSecurityLocked) {
			return ErrUserTxVerifySecurityLocked
		}
		return ErrUserTxVerifyUnavailable
	}
	return nil
}

func (s *Service) checkPersistedWalletSecurityLock(ctx context.Context) error {
	if s == nil || s.db == nil {
		return ErrUserTxVerifyUnavailable
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, walletSecuritySettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		slog.Warn("[cryptopay] user tx verify failed to read persisted wallet security lock", "cause", rpc.SafeError(err))
		return ErrUserTxVerifyUnavailable
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	locked, parseErr := parseWalletSecurityLocked(raw)
	if parseErr != nil {
		slog.Warn("[cryptopay] user tx verify persisted wallet security snapshot unreadable; failing closed", "cause", parseErr)
		return ErrUserTxVerifySecurityLocked
	}
	if locked {
		return ErrUserTxVerifySecurityLocked
	}
	return nil
}

func parseWalletSecurityLocked(raw string) (bool, error) {
	var envelope struct {
		Payload json.RawMessage `json:"payload"`
		Locked  *bool           `json:"locked"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return true, err
	}
	if len(envelope.Payload) > 0 {
		var payload struct {
			Locked bool `json:"locked"`
		}
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			return true, err
		}
		return payload.Locked, nil
	}
	if envelope.Locked != nil {
		return *envelope.Locked, nil
	}
	return true, errors.New("wallet security snapshot missing payload")
}

func (s *Service) loadUserActiveEVMAddresses(ctx context.Context, userID int64) (map[string]struct{}, error) {
	rows, err := s.addresses.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Family == addresses.FamilyEVM && addresses.IsCreditableStatus(row.Status) && strings.TrimSpace(row.Address) != "" {
			out[strings.ToLower(strings.TrimSpace(row.Address))] = struct{}{}
		}
	}
	return out, nil
}

func (s *Service) loadUserActiveSolanaAddresses(ctx context.Context, userID int64) (map[string]struct{}, error) {
	rows, err := s.addresses.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Family == addresses.FamilySolana && addresses.IsCreditableStatus(row.Status) && strings.TrimSpace(row.Address) != "" {
			out[strings.TrimSpace(row.Address)] = struct{}{}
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
	blockNumber   int64
	blockHash     string
	orderID       sql.NullInt64
	fromAddress   string
	toAddress     string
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
	var query string
	if chain == ChainSolana {
		query = `
		SELECT d.log_index, d.token, d.amount::text, d.status, COALESCE(d.reason, ''),
		       d.confirmations, d.provisional, d.revoked_at, COALESCE(o.amount, 0),
		       d.block_number, COALESCE(d.block_hash, ''), d.order_id,
		       d.from_address, d.to_address
		  FROM deposit_transactions d
		  LEFT JOIN payment_orders o ON o.id = d.order_id AND o.user_id = $3
		 WHERE d.chain = $1 AND d.tx_hash = $2 AND d.to_address IN (` + strings.Join(addrPlaceholders, ", ") + `)`
	} else {
		query = `
		SELECT d.log_index, d.token, d.amount::text, d.status, COALESCE(d.reason, ''),
		       d.confirmations, d.provisional, d.revoked_at, COALESCE(o.amount, 0),
		       d.block_number, COALESCE(d.block_hash, ''), d.order_id,
		       lower(d.from_address), lower(d.to_address)
		  FROM deposit_transactions d
		  LEFT JOIN payment_orders o ON o.id = d.order_id AND o.user_id = $3
		 WHERE d.chain = $1 AND d.tx_hash = $2 AND lower(d.to_address) IN (` + strings.Join(addrPlaceholders, ", ") + `)`
	}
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
		if err := rows.Scan(
			&r.logIndex, &r.token, &r.amount, &r.status, &r.reason,
			&r.confirmations, &r.provisional, &r.revokedAt, &r.credited,
			&r.blockNumber, &r.blockHash, &r.orderID, &r.fromAddress, &r.toAddress,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// syncReincludedPendingRow ensures a previously observed pending row whose
// canonical block/log_index shifted after a chain reorg is CAS-updated before
// crediting (matching scanner/reconcile.go:242-291). Returns canCredit=false
// only when a prior linked/deterministic order conflicts and requires reconcile.
func (s *Service) syncReincludedPendingRow(
	ctx context.Context,
	existingRows []userTxDepositRow,
	transfer scanner.Transfer,
	decimals int,
) (bool, error) {
	if len(existingRows) == 0 {
		return true, nil
	}
	// Case 1: existing row at the exact same log_index.
	for i := range existingRows {
		r := &existingRows[i]
		if r.logIndex != transfer.LogIndex {
			continue
		}
		if r.status != "pending" {
			return true, nil
		}
		if r.blockNumber == int64(transfer.BlockNumber) && strings.EqualFold(r.blockHash, transfer.BlockHash) {
			return true, nil
		}
		if r.orderID.Valid {
			// Linked pending order on a stale block: let reconcile handle safely.
			return false, nil
		}
		result, err := s.db.ExecContext(ctx,
			`UPDATE deposit_transactions
			    SET block_number = $1, block_hash = $2, last_attempt_at = NOW()
			  WHERE chain = $3 AND tx_hash = $4 AND log_index = $5
			    AND status = 'pending' AND COALESCE(reason, '') = $6 AND order_id IS NULL
			    AND block_number = $7 AND COALESCE(block_hash, '') = $8`,
			int64(transfer.BlockNumber), transfer.BlockHash,
			transfer.Chain, NormalizeTxHash(transfer.Chain, transfer.TxHash), r.logIndex,
			r.reason, r.blockNumber, r.blockHash,
		)
		if err != nil {
			return false, fmt.Errorf("sync reincluded pending block: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		if affected <= 0 {
			// Row changed concurrently (e.g. scanner already moved/credited it); skip to read-back.
			return false, nil
		}
		r.blockNumber = int64(transfer.BlockNumber)
		r.blockHash = transfer.BlockHash
		return true, nil
	}

	// Case 2: no row at transfer.LogIndex, check if a unique unlinked pending row
	// for the exact same (from, to, token, amount) exists at an older log_index
	// with a stale block (tx re-mined at a shifted log_index after reorg).
	wantAmount := decimal.NewFromBigInt(transfer.Amount, -int32(decimals))
	var matchRow *userTxDepositRow
	matchCount := 0
	for i := range existingRows {
		r := &existingRows[i]
		if r.status != "pending" {
			continue
		}
		if r.blockNumber == int64(transfer.BlockNumber) && strings.EqualFold(r.blockHash, transfer.BlockHash) {
			continue
		}
		if !EqualAddress(transfer.Chain, r.fromAddress, transfer.From) ||
			!EqualAddress(transfer.Chain, r.toAddress, transfer.To) ||
			!EqualToken(transfer.Chain, r.token, transfer.Token) {
			continue
		}
		rowDec, decErr := decimal.NewFromString(strings.TrimSpace(r.amount))
		if decErr != nil || !rowDec.Equal(wantAmount) {
			continue
		}
		matchRow = r
		matchCount++
	}
	if matchCount == 0 {
		return true, nil
	}
	if matchCount > 1 || matchRow.orderID.Valid {
		// Ambiguous batch logs or already linked order: defer to reconcile.
		return false, nil
	}
	_, oldTradeNo := ledger.OrderIdentity(transfer.Chain, NormalizeTxHash(transfer.Chain, transfer.TxHash), matchRow.logIndex)
	var oldOrderExists bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM payment_orders WHERE out_trade_no = $1)`, oldTradeNo,
	).Scan(&oldOrderExists); err != nil {
		return false, fmt.Errorf("check prior order before relocating pending log: %w", err)
	}
	if oldOrderExists {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx,
		`UPDATE deposit_transactions
		    SET log_index = $1, block_number = $2, block_hash = $3, last_attempt_at = NOW()
		  WHERE chain = $4 AND tx_hash = $5 AND log_index = $6
		    AND status = 'pending' AND COALESCE(reason, '') = $7 AND order_id IS NULL
		    AND block_number = $8 AND COALESCE(block_hash, '') = $9`,
		transfer.LogIndex, int64(transfer.BlockNumber), transfer.BlockHash,
		transfer.Chain, NormalizeTxHash(transfer.Chain, transfer.TxHash), matchRow.logIndex,
		matchRow.reason, matchRow.blockNumber, matchRow.blockHash,
	)
	if err != nil {
		return false, fmt.Errorf("relocate reincluded pending log: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected <= 0 {
		return false, nil
	}
	matchRow.logIndex = transfer.LogIndex
	matchRow.blockNumber = int64(transfer.BlockNumber)
	matchRow.blockHash = transfer.BlockHash
	return true, nil
}

// aggregateRowAmounts sums token amounts across rows when every row shares the
// same display token symbol; otherwise falls back to the first row's amount.
func aggregateRowAmounts(chain string, rows []userTxDepositRow) (symbol, amount string) {
	if len(rows) == 0 {
		return "", ""
	}
	firstSym := tokenSymbol(chain, rows[0].token)
	sum := decimal.Zero
	sameToken := true
	for _, r := range rows {
		if tokenSymbol(chain, r.token) != firstSym {
			sameToken = false
			break
		}
		d, err := decimal.NewFromString(strings.TrimSpace(r.amount))
		if err != nil {
			sameToken = false
			break
		}
		sum = sum.Add(d)
	}
	if sameToken {
		return firstSym, trimDecimalZeros(sum.String())
	}
	return firstSym, trimDecimalZeros(rows[0].amount)
}

// summarizeAlreadyCreditedUserTxRows provides a read-only DB fallback ONLY when
// on-chain RPC is unavailable or an old receipt has been pruned, and every
// recorded row for this caller is already credited (no pending/ignored rows).
func summarizeAlreadyCreditedUserTxRows(
	rows []userTxDepositRow,
	chain, txHash string,
	requiredConfs uint64,
) (*UserDepositTxVerifyResult, bool) {
	if len(rows) == 0 {
		return nil, false
	}
	var creditedRows []userTxDepositRow
	var creditedSum float64
	var anyProvisional bool
	var maxConfs uint64
	for _, r := range rows {
		if r.status != "credited" || r.revokedAt.Valid {
			return nil, false
		}
		creditedRows = append(creditedRows, r)
		creditedSum += r.credited
		if r.provisional {
			anyProvisional = true
		}
		if r.confirmations > 0 && uint64(r.confirmations) > maxConfs {
			maxConfs = uint64(r.confirmations)
		}
	}
	if len(creditedRows) == 0 {
		return nil, false
	}
	if !anyProvisional && maxConfs < requiredConfs {
		maxConfs = requiredConfs
	}
	sym, amt := aggregateRowAmounts(chain, creditedRows)
	return &UserDepositTxVerifyResult{
		Status:                UserTxVerifyStatusAlreadyCredited,
		Chain:                 chain,
		TxHash:                txHash,
		Token:                 sym,
		Amount:                amt,
		Credited:              creditedSum,
		Provisional:           anyProvisional,
		Confirmations:         maxConfs,
		RequiredConfirmations: requiredConfs,
	}, true
}

func buildUserVerifyResultFromRows(
	rows []userTxDepositRow,
	chain, txHash string,
	liveConfs, requiredConfs uint64,
	minAmount float64,
	newlyCredited int,
) *UserDepositTxVerifyResult {
	var creditedRows []userTxDepositRow
	var pendingRows []userTxDepositRow
	var creditedSum float64
	var anyProvisional bool
	var belowMinRow, aboveMaxRow *userTxDepositRow
	for i := range rows {
		r := &rows[i]
		switch {
		case r.status == "credited" && !r.revokedAt.Valid:
			creditedRows = append(creditedRows, *r)
			creditedSum += r.credited
			if r.provisional {
				anyProvisional = true
			}
		case r.status == "pending":
			pendingRows = append(pendingRows, *r)
		case r.status == "ignored" && r.reason == ledger.ReasonBelowMin && belowMinRow == nil:
			belowMinRow = r
		case r.status == "ignored" && r.reason == ledger.ReasonAboveMax && aboveMaxRow == nil:
			aboveMaxRow = r
		}
	}
	if len(creditedRows) > 0 {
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
		sym, amt := aggregateRowAmounts(chain, creditedRows)
		return &UserDepositTxVerifyResult{
			Status:                status,
			Chain:                 chain,
			TxHash:                txHash,
			Token:                 sym,
			Amount:                amt,
			Credited:              creditedSum,
			Provisional:           anyProvisional,
			Confirmations:         confs,
			RequiredConfirmations: requiredConfs,
		}
	}
	if len(pendingRows) > 0 {
		sym, amt := aggregateRowAmounts(chain, pendingRows)
		return &UserDepositTxVerifyResult{
			Status:                UserTxVerifyStatusPending,
			Chain:                 chain,
			TxHash:                txHash,
			Token:                 sym,
			Amount:                amt,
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

func (s *Service) verifyDepositPool(chain string, cfg CryptoConfig) (*rpc.Pool, error) {
	if shared := s.livePool(chain); shared != nil && len(shared.Endpoints()) > 0 {
		return shared, nil
	}
	rawRPC := strings.TrimSpace(cfg.RPC[chain])
	if rawRPC == "" {
		return nil, errDepositNoRPC
	}
	// Delegated instances have empty s.pools; cache one read-only pool per chain
	// keyed by raw RPC config so 429 cooldowns and backoff survive across requests
	// and rebuild cleanly whenever the configured endpoint list changes.
	s.userVerify.poolMu.Lock()
	defer s.userVerify.poolMu.Unlock()
	if s.userVerify.delegatedPools == nil {
		s.userVerify.delegatedPools = make(map[string]cachedVerifyRPCPool, 8)
	}
	if cached, ok := s.userVerify.delegatedPools[chain]; ok && cached.rawRPC == rawRPC && cached.pool != nil {
		return cached.pool, nil
	}
	pool := rpc.NewPool(rawRPC)
	s.userVerify.delegatedPools[chain] = cachedVerifyRPCPool{rawRPC: rawRPC, pool: pool}
	return pool, nil
}

func (s *Service) loadVerifiedTxSnapshot(
	ctx context.Context,
	flightKey, chain string,
	chainCfg scanner.ChainConfig,
	cfg CryptoConfig,
	txHash string,
) (*verifiedTxSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Detach from a single caller's cancellation so concurrent waiters sharing
	// the singleflight key are not aborted if one caller closes its tab.
	resCh := s.userVerify.receiptSF.DoChan(flightKey, func() (any, error) {
		if !s.userVerify.tryAcquireRPCSlot() {
			return nil, &UserTxVerifyRateLimitError{RetryAfterSeconds: 2}
		}
		defer s.userVerify.releaseRPCSlot()

		rpcCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), userTxVerifyRPCTimeout)
		defer cancel()
		var snap *verifiedTxSnapshot
		var err error
		if s.userVerify.fetchVerifiedTx != nil {
			snap, err = s.userVerify.fetchVerifiedTx(rpcCtx, chain, chainCfg, txHash)
		} else {
			snap, err = s.fetchVerifiedTxOnChain(rpcCtx, chain, chainCfg, cfg, txHash)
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
	cfg CryptoConfig,
	txHash string,
) (*verifiedTxSnapshot, error) {
	basePool, err := s.verifyDepositPool(chain, cfg)
	if err != nil {
		return nil, ErrUserTxVerifyRPCUnavailable
	}
	if chain == ChainSolana {
		solClient := solrpc.NewClient(basePool)
		tx, txErr := solClient.GetTransaction(ctx, txHash, solrpc.DefaultCommitment)
		if txErr != nil {
			slog.Warn("[cryptopay] user tx verify solana getTransaction failed", "tx", txHash, "cause", rpc.SafeError(txErr))
			return nil, ErrUserTxVerifyRPCUnavailable
		}
		if tx == nil || tx.Meta == nil || tx.Meta.Err != nil {
			return &verifiedTxSnapshot{notFound: true}, nil
		}
		watchedMints := make(map[string]int, 2)
		for _, tok := range watchedTokens[ChainSolana] {
			if !tok.Native && tok.Contract != "" {
				watchedMints[tok.Contract] = tok.Decimals
			}
		}
		ownList, ownErr := s.ownSolanaWalletAddressesStrict(ctx)
		if ownErr != nil {
			slog.Warn("[cryptopay] user tx verify failed to resolve own solana wallets", "tx", txHash, "cause", rpc.SafeError(ownErr))
			return nil, ErrUserTxVerifyUnavailable
		}
		ownSet := make(map[string]struct{}, len(ownList))
		for _, a := range ownList {
			ownSet[a] = struct{}{}
		}
		transfers, outflows := scanner.ParseSolanaTransaction(tx, txHash, watchedMints, true, ownSet, nil)
		var blockTime time.Time
		if tx.BlockTime != nil && *tx.BlockTime > 0 {
			blockTime = time.Unix(*tx.BlockTime, 0).UTC()
		}
		head := tx.Slot
		if slot, slotErr := solClient.GetSlot(ctx, solrpc.DefaultCommitment); slotErr == nil && slot > head {
			head = slot
		}
		return &verifiedTxSnapshot{
			pool:           basePool,
			blockNumber:    tx.Slot,
			blockHash:      strings.TrimSpace(tx.Transaction.Message.RecentBlockhash),
			blockTime:      blockTime,
			head:           head,
			final:          true,
			transfers:      transfers,
			solanaOutflows: outflows,
		}, nil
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
	if finalErr == nil && final {
		// Re-verify canonical block header AFTER finality check (mirroring
		// scanner/worker.go:2414-2422) so a multi-node RPC polling fork race can
		// never permanently credit an orphan block with provisional=false.
		recheckTime, recheckErr := scanner.VerifyCanonicalBlockTimestamp(ctx, pool, receipt)
		if recheckErr != nil {
			if errors.Is(recheckErr, scanner.ErrNonCanonicalBlock) {
				return &verifiedTxSnapshot{notFound: true}, nil
			}
			slog.Warn("[cryptopay] user tx verify post-finality canonical check failed; deferring finality",
				"chain", chain, "tx", txHash, "cause", rpc.SafeError(recheckErr))
			final = false
		} else {
			blockTime = recheckTime
		}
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
		int64(confirmations), chain, NormalizeTxHash(chain, txHash), logIndex, status); err != nil {
		slog.Warn("[cryptopay] user tx verify confirmations update skipped",
			"chain", chain, "tx", txHash, "log_index", logIndex, "cause", rpc.SafeError(err))
	}
}
