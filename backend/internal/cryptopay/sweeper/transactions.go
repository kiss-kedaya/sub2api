package sweeper

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

var (
	// ErrGasPayerPending indicates the per-chain gas payer is at its in-flight
	// cap or waiting on an unconfirmed/blocked earlier nonce.
	ErrGasPayerPending = errors.New("gas payer has an unresolved transaction; funding deferred")
	errGasPayerPending = ErrGasPayerPending
	// errGasBudgetInsufficient marks a top-up the operator's native budget
	// cannot cover right now. Waiting for a cheaper quote or a raised budget is
	// not a failed payment, so the caller defers instead of spending an attempt.
	errGasBudgetInsufficient = errors.New("insufficient native gas budget to fund this sweep; it will be retried when the gas budget allows")
	// errGasPayerUnderfunded means the gas wallet cannot pay for the top-up plus
	// its own transfer fee. Signing anyway produced bytes no node accepts
	// ("insufficient funds for gas"); the row then stayed gas_pending with a
	// hash and blocked every other address on the chain, because only a
	// confirmation releases a payer and an unfundable transaction never
	// confirms.
	errGasPayerUnderfunded = errors.New("gas wallet native balance cannot cover another top-up; fund the gas wallet and the sweep will resume")
	// errGasQuoteExceedsBudget is a temporary market condition, not a failure.
	errGasQuoteExceedsBudget = errors.New("RPC gas quote exceeds the configured native funding budget")
	// errForwarderGasUnprofitable defers a Mode 3 forwarder sweep when the
	// estimated operator gas fee exceeds MaxForwarderGasCostRatio of the swept
	// USD value (or when the live native USD price feed is unavailable).
	errForwarderGasUnprofitable = errors.New("forwarder sweep deferred: estimated gas cost exceeds profitability ratio")
	// errForwarderEstimateFailed defers a Mode 3 forwarder sweep when
	// eth_estimateGas fails or reverts so the operator never broadcasts a
	// guaranteed-reverting transaction that burns gas.
	errForwarderEstimateFailed = errors.New("forwarder sweep deferred: preflight gas estimation failed")
	// errForwarderCooldownActive defers a Mode 3 forwarder sweep for an address
	// experiencing repeated estimate/broadcast failures.
	errForwarderCooldownActive = errors.New("forwarder sweep deferred: address in anti-gas-burn failure cooldown")
	// errForwarderDailyCapReached defers Mode 3 sweeps on a chain once the
	// rolling 24-hour operator broadcast cap is reached.
	errForwarderDailyCapReached = errors.New("forwarder sweep deferred: per-chain 24h operator tx cap reached")
)

func (e *Executor) prepareGas(ctx context.Context, pool *rpc.Pool, j *sweepJob, amount, price *big.Int) error {
	if e.gasSequencer != nil || e.config.MaxInFlightGas > 1 {
		return e.prepareAndBroadcastGasSequenced(ctx, pool, j, amount, price)
	}
	// A zero (or negative) top-up cannot help the child and would only produce a
	// signature that validation must reject. Treat it as unfunded, not failed.
	if amount == nil || amount.Sign() <= 0 || price == nil || price.Sign() <= 0 {
		return errGasBudgetInsufficient
	}
	if e.wallet == nil {
		return fmt.Errorf("wallet is not initialized")
	}
	hot, err := e.wallet.HotAddresses(ctx)
	if err != nil {
		return atStep(StepSign, err)
	}
	if !common.IsHexAddress(hot.EVM) || isZeroAddress(hot.EVM) {
		return atStep(StepValidate, fmt.Errorf("wallet returned invalid gas payer"))
	}
	busy, err := e.gasPayerBusy(ctx, j, hot.EVM)
	if err != nil {
		return &persistenceError{err}
	}
	if busy {
		return errGasPayerPending
	}
	// The payer also pays its own transfer fee (21,000 gas on standard chains,
	// Arbitrum L1-in-L2 estimated gas on Arbitrum, plus OP-Stack L1 fee on
	// Base/XLayer). Check it before signing so a drained gas wallet defers
	// instead of leaving an unmineable reservation behind.
	feeCap := gasFeeCapWithHeadroom(price)
	gasLimit := e.estimateGasTopUpLimit(ctx, pool, j.Chain, hot.EVM, j.Address, amount)
	balance, err := pool.Balance(ctx, hot.EVM)
	if err != nil {
		return atStep(StepBalanceRead, err)
	}
	required := new(big.Int).Add(amount, payerNativeTransferFeeForChainWithLimit(j.Chain, feeCap, gasLimit))
	if balance.Cmp(required) < 0 {
		slog.Warn("[cryptopay] gas wallet cannot cover the top-up",
			"job_id", j.ID, "chain", j.Chain,
			"shortfall_wei", new(big.Int).Sub(required, balance).String())
		return errGasPayerUnderfunded
	}
	// The receiving address may be a cold wallet. Its nonce is irrelevant.
	nonce, err := pool.Nonce(ctx, hot.EVM)
	if err != nil {
		return atStep(StepNonce, err)
	}
	idx := j.DerivationIndex
	raw, err := e.wallet.SignEVM(ctx, EVMSignRequest{Index: hot.Index, Kind: "gas", GasIndex: &idx,
		ChainID: ChainIDs[j.Chain], Token: "native", To: j.Address, Amount: amount.String(),
		Nonce: nonce, GasPrice: price.String(), GasFeeCap: feeCap.String(), GasLimit: gasLimit})
	if err != nil {
		return atStep(StepSign, err)
	}
	hash, err := validateSigned(raw, j.Chain, hot.EVM, j.Address, "native", amount, nonce, gasLimit, price)
	if err != nil {
		return atStep(StepSign, err)
	}
	j.GasPayer, j.GasAmount, j.GasNonce = hot.EVM, amount.String(), strconv.FormatUint(nonce, 10)
	j.GasRaw, j.GasHash, j.Status, j.Error = raw, hash, "gas_pending", ""
	return e.saveJob(ctx, j) // autocommit; broadcast is only in settle
}

func (e *Executor) estimateGasTopUpLimit(ctx context.Context, pool *rpc.Pool, chain, from, to string, amount *big.Int) uint64 {
	if chain != "arbitrum" {
		return nativeSweepGasLimit
	}
	fallback := arbitrumNativeTopUpGasLimit
	if pool == nil {
		return fallback
	}
	est, err := pool.EstimateGas(ctx, from, to, nil, amount)
	if err != nil || est == 0 {
		return fallback
	}
	buffered := est + est/4
	if buffered < arbitrumNativeTopUpGasLimit {
		buffered = arbitrumNativeTopUpGasLimit
	}
	if buffered > arbitrumMaxSweepGasLimit {
		buffered = arbitrumMaxSweepGasLimit
	}
	return buffered
}

func erc20TransferCalldata(to string, amount *big.Int) []byte {
	data := common.FromHex("0xa9059cbb")
	data = append(data, common.LeftPadBytes(common.HexToAddress(to).Bytes(), 32)...)
	data = append(data, common.LeftPadBytes(amount.Bytes(), 32)...)
	return data
}

func isInsufficientFundsError(err error) bool {
	if err == nil {
		return false
	}
	var failure *rpc.Failure
	if errors.As(err, &failure) && failure.Reason == "insufficient funds for gas" {
		return true
	}
	// Failure.Error() is a fixed phrase and never carries node text: match the
	// classified reason first, then the sanitized Detail() for wordings the
	// classification table does not know yet.
	for _, text := range []string{err.Error(), rpc.DetailOf(err)} {
		msg := strings.ToLower(text)
		if strings.Contains(msg, "insufficient funds") ||
			strings.Contains(msg, "doesn't have enough funds") ||
			strings.Contains(msg, "does not have enough funds") ||
			strings.Contains(msg, "upfront cost exceeds") ||
			strings.Contains(msg, "exceeds the balance") {
			return true
		}
	}
	return false
}

// nativeSweepGasEstimator is the RPC surface the native gas estimator and the
// planner need. *rpc.Pool implements it; planner tests with lighter fakes can
// fall back to the intrinsic reserve.
type nativeSweepGasEstimator interface {
	EstimateGas(ctx context.Context, from, to string, data []byte, value *big.Int) (uint64, error)
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
}

func hasContractCode(ctx context.Context, pool nativeSweepGasEstimator, address string) (bool, error) {
	result, err := pool.Call(ctx, "eth_getCode", []any{address, "latest"})
	if err != nil {
		return false, err
	}
	var code string
	if err := json.Unmarshal(result, &code); err != nil {
		return false, fmt.Errorf("invalid eth_getCode response: %w", err)
	}
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(code)), "0x")
	return trimmed != "", nil
}

// estimateNativeSweepGasLimit estimates the gas limit for a plain native value
// transfer. EIP-7702 delegated destinations (0xef0100...) consume more than
// 21,000 gas (e.g. 21,232), so we call eth_estimateGas with 25% headroom,
// floored at 21,000 and bounded by maxNativeSweepGasLimitForChain. When
// eth_estimateGas fails or the target carries bytecode/delegation, it fails
// closed rather than blindly sending 21,000 to a guaranteed OOG revert.
func (e *Executor) estimateNativeSweepGasLimit(ctx context.Context, pool *rpc.Pool, j *sweepJob) (uint64, error) {
	if pool == nil {
		return 0, fmt.Errorf("sweep refused: no RPC pool for chain")
	}
	return estimateNativeSweepGasLimitFor(ctx, pool, j.Chain, j.Address, j.Destination, j.RawAmount)
}

func estimateNativeSweepGasLimitFor(ctx context.Context, pool nativeSweepGasEstimator, chain, from, destination string, rawAmount *big.Int) (uint64, error) {
	maxLimit := maxNativeSweepGasLimitForChain(chain)
	fallback := nativeTopUpGasLimitForChain(chain)
	value := big.NewInt(1)
	if rawAmount != nil && rawAmount.Sign() > 0 {
		value = rawAmount
	}
	est, err := pool.EstimateGas(ctx, from, destination, nil, value)
	if err != nil && value.Cmp(big.NewInt(1)) > 0 && isInsufficientFundsError(err) {
		// Pre-cap native jobs often hold RawAmount == liveBalance, so nodes
		// checking balance >= value + gas * baseFee reject the full amount.
		est, err = pool.EstimateGas(ctx, from, destination, nil, big.NewInt(1))
	}
	if err != nil || est == 0 {
		hasCode, codeErr := hasContractCode(ctx, pool, destination)
		if codeErr != nil {
			if rpc.IsTransient(codeErr) {
				return 0, fmt.Errorf("sweep refused: native target code check failed: %w", codeErr)
			}
			return 0, fmt.Errorf("sweep refused: native target code check failed")
		}
		if hasCode {
			if err != nil && rpc.IsTransient(err) {
				return 0, fmt.Errorf("sweep refused: native target has bytecode and gas estimation failed: %w", err)
			}
			return 0, fmt.Errorf("sweep refused: native target has bytecode and gas estimation failed")
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "execution reverted") {
			return 0, fmt.Errorf("sweep refused: native gas estimation reverted")
		}
		return fallback, nil
	}
	if est > maxLimit {
		return 0, fmt.Errorf("sweep refused: native sweep estimated gas %d exceeds cap %d", est, maxLimit)
	}
	buffered := est + est/4
	if buffered < nativeSweepGasLimit {
		buffered = nativeSweepGasLimit
	}
	if buffered > maxLimit {
		buffered = maxLimit
	}
	return buffered, nil
}

func (e *Executor) resolveSweepGasLimit(ctx context.Context, pool *rpc.Pool, j *sweepJob) (uint64, error) {
	if e.isNativeSweep(j.Chain, j.Token) {
		return e.estimateNativeSweepGasLimit(ctx, pool, j)
	}
	return e.estimateSweepGasLimit(ctx, pool, j), nil
}

func (e *Executor) estimateSweepGasLimit(ctx context.Context, pool *rpc.Pool, j *sweepJob) uint64 {
	if e.isNativeSweep(j.Chain, j.Token) {
		limit, err := e.estimateNativeSweepGasLimit(ctx, pool, j)
		if err != nil {
			return 0
		}
		return limit
	}
	fallback := defaultTransferGasLimitForChain(j.Chain)
	if pool == nil || j.RawAmount == nil || j.RawAmount.Sign() <= 0 {
		return fallback
	}
	est, err := pool.EstimateGas(ctx, j.Address, j.Token, erc20TransferCalldata(j.Destination, j.RawAmount), nil)
	if err != nil || est == 0 {
		return fallback
	}
	buffered := est + est/4
	if buffered < transferGasLimit {
		buffered = transferGasLimit
	}
	maxLimit := maxSweepGasLimitForChain(j.Chain)
	if buffered > maxLimit {
		buffered = maxLimit
	}
	return buffered
}

func (e *Executor) prepareSweepWithGasLimit(ctx context.Context, pool *rpc.Pool, j *sweepJob, price *big.Int, gasLimit uint64) error {
	if e.wallet == nil {
		return atStep(StepValidate, fmt.Errorf("wallet is not initialized"))
	}
	nonce, err := e.sweepNonce(ctx, pool, j)
	if err != nil {
		return atStep(StepNonce, err)
	}
	if gasLimit == 0 {
		gasLimit, err = e.resolveSweepGasLimit(ctx, pool, j)
		if err != nil {
			return atStep(StepGasPrice, err)
		}
	}
	feeCap := gasFeeCapWithHeadroom(price)
	raw, err := e.wallet.SignEVM(ctx, EVMSignRequest{Index: j.DerivationIndex, Kind: "sweep",
		ChainID: ChainIDs[j.Chain], Token: j.Token, To: j.Destination, Amount: j.RawAmount.String(),
		Nonce: nonce, GasPrice: price.String(), GasFeeCap: feeCap.String(), GasLimit: gasLimit})
	if err != nil {
		return atStep(StepSign, err)
	}
	hash, err := validateSigned(raw, j.Chain, j.Address, j.Destination, j.Token,
		j.RawAmount, nonce, gasLimit, price)
	if err != nil {
		return atStep(StepSign, err)
	}
	j.SweepNonce, j.SweepRaw, j.SweepHash = strconv.FormatUint(nonce, 10), raw, hash
	j.Status, j.Error = "sweep_pending", ""
	j.preFundGas = false
	return e.saveJob(ctx, j)
}

// Decode and verify the signed bytes, rather than trusting a wallet/RPC hash.
// This also detects seed/index changes before any funds can be spent.
func validateSigned(raw, chain, from, to, token string, amount *big.Int, nonce, gas uint64, price *big.Int) (string, error) {
	encoded, err := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
	if err != nil {
		return "", fmt.Errorf("invalid signed transaction encoding: %w", err)
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(encoded); err != nil {
		return "", fmt.Errorf("invalid signed transaction: %w", err)
	}
	chainID := ChainIDs[chain]
	if chainID <= 0 || tx.ChainId().Cmp(big.NewInt(chainID)) != 0 ||
		tx.Nonce() != nonce || !gasLimitMatchesForAsset(chain, token, tx.Gas(), gas) || tx.To() == nil ||
		!common.IsHexAddress(from) || !common.IsHexAddress(to) || amount == nil || amount.Sign() <= 0 ||
		(tx.Type() != types.DynamicFeeTxType && tx.Type() != types.LegacyTxType) {
		return "", fmt.Errorf("signed transaction does not match reserved chain/nonce/gas")
	}
	sender, err := types.Sender(types.LatestSignerForChainID(big.NewInt(chainID)), &tx)
	if err != nil || sender != common.HexToAddress(from) {
		return "", fmt.Errorf("signed transaction sender does not match reserved payer")
	}
	maxFeeCap := gasFeeCapWithHeadroom(price)
	if tx.GasFeeCap().Sign() <= 0 || tx.GasTipCap().Cmp(tx.GasFeeCap()) > 0 ||
		(price != nil && (tx.GasFeeCap().Cmp(price) < 0 || tx.GasFeeCap().Cmp(maxFeeCap) > 0)) {
		return "", fmt.Errorf("signed transaction fee does not match request")
	}
	if token == "native" {
		if *tx.To() != common.HexToAddress(to) || tx.Value().Cmp(amount) != 0 || len(tx.Data()) != 0 {
			return "", fmt.Errorf("signed gas payment differs from reserved payment")
		}
	} else {
		if !common.IsHexAddress(token) || amount.BitLen() > 256 {
			return "", fmt.Errorf("invalid reserved token/amount")
		}
		data := common.FromHex("0xa9059cbb")
		data = append(data, common.LeftPadBytes(common.HexToAddress(to).Bytes(), 32)...)
		data = append(data, common.LeftPadBytes(amount.Bytes(), 32)...)
		if *tx.To() != common.HexToAddress(token) || tx.Value().Sign() != 0 || !bytes.Equal(tx.Data(), data) {
			return "", fmt.Errorf("signed token transfer differs from immutable plan")
		}
	}
	return tx.Hash().Hex(), nil
}

type receiptState int

const (
	receiptAbsent receiptState = iota
	receiptWaiting
	receiptConfirmed
	receiptReverted
)

// Receipt observation reasons. This is the complete diagnostic vocabulary for
// "why did a mined sweep not advance": the durable payment record is redacted
// (rpc.SafeRecordedError collapses anything it cannot classify into one
// sentence), so the only place the real cause can survive is a structured log
// with a fixed reason. Keep every value short, stable and free of node text.
const (
	reasonReceiptConfirmed  = "receipt_confirmed"
	reasonReceiptAbsent     = "receipt_absent"
	reasonReceiptIncomplete = "receipt_incomplete"
	reasonReceiptReverted   = "receipt_reverted"
	reasonCanonicalMismatch = "canonical_mismatch"
	reasonCanonicalUnread   = "canonical_unreadable"
	reasonDepthShort        = "depth_insufficient"
	reasonFinalityPending   = "finality_pending"
	reasonFinalityMissing   = "finality_unavailable"
	reasonRPCFailure        = "rpc_failure"
)

// observeTransaction logs one receipt observation. It never receives an
// endpoint URL, a credential or raw node text: rpc.HostOf keeps only the
// hostname and rpc.DetailOf sanitises the node's own words before they are
// logged, which is why the same fields cannot enter the payment record.
func observeTransaction(chain, hash, reason string, attrs ...any) {
	fields := []any{"chain", chain, "tx_hash", hash, "reason", reason}
	slog.Info("[cryptopay] sweep receipt observation", append(fields, attrs...)...)
}

// logRPCFailure records the classified failure that made an observation
// inconclusive. Without it every RPC-shaped failure looks identical to the
// generic sentence that reaches the database.
func logRPCFailure(chain, hash, reason string, err error) {
	slog.Warn("[cryptopay] sweep receipt observation failed",
		"chain", chain, "tx_hash", hash, "reason", reason,
		"category", rpc.CategoryOf(err), "endpoint_host", rpc.HostOf(err),
		"detail", rpc.DetailOf(err), "error", rpc.SafeError(err))
}

// maxObservationAttempts bounds how many endpoints one positive-evidence search
// may ask. A negative answer is only believed after every allowed attempt, so
// one endpoint that lags, prunes or lies cannot veto a receipt another endpoint
// already has. Three is enough to survive one lagging and one failing node
// without turning every poll into a pool-wide scan; rotation advances the start
// index on each call, so consecutive attempts land on different endpoints.
const maxObservationAttempts = 3

func observationAttempts(pool *rpc.Pool) int {
	n := len(pool.Endpoints())
	switch {
	case n <= 0:
		return 1
	case n > maxObservationAttempts:
		return maxObservationAttempts
	}
	return n
}

// rotateFallbackPeers returns the fallback peers of ordered (excluding first)
// starting at a rotating offset shared across observations. A fixed-size window
// of a stable latency order would otherwise keep asking the same failing peers
// and never reach a healthy peer later in the list. The first observation keeps
// the latency order; later ones advance the start by one peer.
func rotateFallbackPeers(ordered []string, first string, pool *rpc.Pool) []string {
	peers := make([]string, 0, len(ordered))
	for _, ep := range ordered {
		if ep != first {
			peers = append(peers, ep)
		}
	}
	if len(peers) <= 1 {
		return peers
	}
	offset := pool.NextFallbackRotation(len(peers))
	if offset <= 0 {
		return peers
	}
	out := make([]string, 0, len(peers))
	out = append(out, peers[offset:]...)
	out = append(out, peers[:offset]...)
	return out
}

// Durable phrases for an observation that is not (yet) a confirmation. Both are
// recognised by rpc.SafeRecordedError, so a payment record keeps the reason
// instead of collapsing it into the generic operation sentence.
var (
	errReceiptIncomplete = errors.New("incomplete or mismatched receipt")
	errNotCanonical      = errors.New("receipt block is no longer canonical")
)

// receiptFields is the part of a receipt that decides confirmation.
type receiptFields struct {
	Status      string
	BlockNumber string
	BlockHash   string
}

// readReceipt asks the full pool first via CallEndpoint (1 RPC call when mined,
// preserving 3s stall-escape hedging and full failover). Only when that answer
// is JSON null or an incomplete receipt does it query up to
// maxObservationAttempts-1 distinct remaining peers via single-attempt
// CallEndpointOnce (preserving enforcedChainID + independent verification
// without 3x15s per-node retry stalls) so a single lagging/blind node cannot
// veto a receipt a peer already has.
// absent is true only when at least one endpoint answered JSON null and no
// attempted endpoint errored.
func readReceipt(ctx context.Context, pool *rpc.Pool, chain, hash string) (receiptFields, bool, bool, error) {
	parseReceipt := func(result []byte) (receiptFields, bool, bool) {
		if len(result) == 0 || string(result) == "null" {
			return receiptFields{}, false, true
		}
		var r struct {
			Hash        string `json:"transactionHash"`
			Status      string `json:"status"`
			BlockNumber string `json:"blockNumber"`
			BlockHash   string `json:"blockHash"`
		}
		if err := json.Unmarshal(result, &r); err != nil {
			observeTransaction(chain, hash, reasonReceiptIncomplete, "cause", "undecodable receipt")
			return receiptFields{}, false, false
		}
		if !strings.EqualFold(r.Hash, hash) || len(r.BlockHash) != 66 ||
			(r.Status != "0x1" && r.Status != "0x0") {
			observeTransaction(chain, hash, reasonReceiptIncomplete, "cause", "hash or status mismatch")
			return receiptFields{}, false, false
		}
		return receiptFields{Status: r.Status, BlockNumber: r.BlockNumber, BlockHash: r.BlockHash}, true, false
	}

	result, firstEP, err := pool.CallEndpoint(ctx, "eth_getTransactionReceipt", []any{hash})
	if err != nil {
		return receiptFields{}, false, false, err
	}
	fields, ok, isNull := parseReceipt(result)
	if ok {
		return fields, true, false, nil
	}
	absent := isNull
	attempts := observationAttempts(pool)
	if attempts <= 1 {
		return receiptFields{}, false, absent, nil
	}
	ordered, ordErr := pool.OrderedEndpoints()
	if ordErr != nil {
		return receiptFields{}, false, false, ordErr
	}
	// tried bounds the DISTINCT endpoints asked, counting the initial
	// CallEndpoint and every peer that errored: otherwise an all-failing pool is
	// scanned end to end on every poll instead of stopping at maxObservationAttempts.
	// The window rotates across observations so a healthy peer behind
	// persistently failing ones is still reached on a later poll.
	tried := 1
	var lastErr error
	for _, ep := range rotateFallbackPeers(ordered, firstEP, pool) {
		if tried >= attempts {
			break
		}
		tried++
		res, callErr := pool.CallEndpointOnce(ctx, ep, "eth_getTransactionReceipt", []any{hash})
		if callErr != nil {
			lastErr = callErr
			if ctx.Err() != nil {
				return receiptFields{}, false, false, callErr
			}
			continue
		}
		peerFields, peerOK, nullResp := parseReceipt(res)
		if peerOK {
			return peerFields, true, false, nil
		}
		if nullResp {
			absent = true
		}
	}
	if lastErr != nil {
		return receiptFields{}, false, false, lastErr
	}
	return receiptFields{}, false, absent, nil
}

// canonicalBlock asks the full pool first via CallEndpoint (1 RPC call on
// match, preserving 3s stall-escape hedging and full failover). Only when that
// answer is null or a mismatched hash does it check up to
// maxObservationAttempts-1 distinct remaining peers via single-attempt
// CallEndpointOnce so one lagging/blind node cannot falsely mark a mined block
// non-canonical or stall for 45s on a blackhole peer.
func canonicalBlock(ctx context.Context, pool *rpc.Pool, chain, hash string, receipt receiptFields, block uint64) (bool, error) {
	checkHeader := func(raw []byte, logMismatch bool) bool {
		var header struct {
			Hash string `json:"hash"`
		}
		if err := json.Unmarshal(raw, &header); err != nil {
			observeTransaction(chain, hash, reasonCanonicalUnread, "block", block)
			return false
		}
		if strings.EqualFold(header.Hash, receipt.BlockHash) {
			return true
		}
		if logMismatch {
			observeTransaction(chain, hash, reasonCanonicalMismatch, "block", block,
				"receipt_block_hash", receipt.BlockHash, "canonical_block_hash", header.Hash)
		}
		return false
	}

	attempts := observationAttempts(pool)
	canonical, firstEP, err := pool.CallEndpoint(ctx, "eth_getBlockByNumber", []any{receipt.BlockNumber, false})
	if err != nil {
		return false, err
	}
	if checkHeader(canonical, attempts <= 1) {
		return true, nil
	}
	if attempts <= 1 {
		return false, errNotCanonical
	}
	ordered, ordErr := pool.OrderedEndpoints()
	if ordErr != nil {
		return false, ordErr
	}
	// tried bounds the DISTINCT endpoints asked, counting the initial
	// CallEndpoint and every peer that errored, so an all-failing pool stops at
	// maxObservationAttempts instead of being scanned end to end. The window
	// rotates across observations so a healthy peer behind persistently failing
	// ones is still reached on a later poll.
	tried := 1
	var lastErr error
	var mismatchRaw []byte
	for _, ep := range rotateFallbackPeers(ordered, firstEP, pool) {
		if tried >= attempts {
			break
		}
		tried++
		raw, callErr := pool.CallEndpointOnce(ctx, ep, "eth_getBlockByNumber", []any{receipt.BlockNumber, false})
		if callErr != nil {
			lastErr = callErr
			if ctx.Err() != nil {
				return false, callErr
			}
			continue
		}
		if checkHeader(raw, false) {
			return true, nil
		}
		mismatchRaw = raw
	}
	if lastErr != nil {
		return false, lastErr
	}
	if len(mismatchRaw) > 0 {
		checkHeader(mismatchRaw, true)
	}
	return false, errNotCanonical
}

type runBlockCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	heads map[string]cachedHead
	tags  map[string]cachedTagHeight
}

type cachedHead struct {
	height uint64
	at     time.Time
}

type cachedTagHeight struct {
	height uint64
	ok     bool
	at     time.Time
}

func newRunBlockCache(ttl time.Duration) *runBlockCache {
	if ttl <= 0 {
		return nil
	}
	return &runBlockCache{
		ttl:   ttl,
		heads: make(map[string]cachedHead),
		tags:  make(map[string]cachedTagHeight),
	}
}

func (c *runBlockCache) maxBlockNumber(ctx context.Context, pool *rpc.Pool, chain string) (uint64, error) {
	if c == nil {
		return pool.MaxBlockNumber(ctx)
	}
	now := time.Now()
	c.mu.Lock()
	if entry, ok := c.heads[chain]; ok && now.Sub(entry.at) <= c.ttl {
		c.mu.Unlock()
		return entry.height, nil
	}
	c.mu.Unlock()
	head, err := pool.MaxBlockNumber(ctx)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.heads[chain] = cachedHead{height: head, at: time.Now()}
	c.mu.Unlock()
	return head, nil
}

func (c *runBlockCache) maxBlockTagHeight(ctx context.Context, pool *rpc.Pool, chain, tag string) (uint64, bool, error) {
	if c == nil {
		return pool.MaxBlockTagHeight(ctx, tag)
	}
	key := chain + "|" + tag
	now := time.Now()
	c.mu.Lock()
	if entry, ok := c.tags[key]; ok && now.Sub(entry.at) <= c.ttl {
		c.mu.Unlock()
		return entry.height, entry.ok, nil
	}
	c.mu.Unlock()
	height, ok, err := pool.MaxBlockTagHeight(ctx, tag)
	if err != nil {
		return 0, false, err
	}
	c.mu.Lock()
	c.tags[key] = cachedTagHeight{height: height, ok: ok, at: time.Now()}
	c.mu.Unlock()
	return height, ok, nil
}

func (e *Executor) checkReceipt(ctx context.Context, pool *rpc.Pool, chain, hash string, required uint64) (receiptState, error) {
	return checkReceiptWithCache(ctx, e.blockCache, pool, chain, hash, required)
}

// No polling loops: a pending job returns control to the rest of the group.
// Missing confirmation policy permits observation, never finalization.
func checkReceipt(ctx context.Context, pool *rpc.Pool, chain, hash string, required uint64) (receiptState, error) {
	return checkReceiptWithCache(ctx, nil, pool, chain, hash, required)
}

func checkReceiptWithCache(ctx context.Context, cache *runBlockCache, pool *rpc.Pool, chain, hash string, required uint64) (receiptState, error) {
	receipt, found, absent, err := readReceipt(ctx, pool, chain, hash)
	if err != nil {
		logRPCFailure(chain, hash, reasonRPCFailure, err)
		return receiptWaiting, err
	}
	if !found {
		if absent {
			observeTransaction(chain, hash, reasonReceiptAbsent, "attempts", observationAttempts(pool))
			return receiptAbsent, nil
		}
		// Only malformed answers: no endpoint proved absence and none supplied
		// a usable receipt, so the outcome is inconclusive rather than missing.
		logRPCFailure(chain, hash, reasonReceiptIncomplete, fmt.Errorf("no usable receipt from any endpoint"))
		return receiptWaiting, errReceiptIncomplete
	}
	block, err := strconv.ParseUint(strings.TrimPrefix(receipt.BlockNumber, "0x"), 16, 64)
	if err != nil {
		observeTransaction(chain, hash, reasonReceiptIncomplete, "cause", "undecodable block number")
		return receiptWaiting, err
	}
	agreed, err := canonicalBlock(ctx, pool, chain, hash, receipt, block)
	if err != nil {
		if errors.Is(err, errNotCanonical) {
			return receiptWaiting, err
		}
		logRPCFailure(chain, hash, reasonRPCFailure, err)
		return receiptWaiting, err
	}
	if !agreed {
		// Every allowed endpoint failed to return a block header at this
		// height. Nothing proved the receipt wrong; say the read was empty.
		logRPCFailure(chain, hash, reasonCanonicalUnread, fmt.Errorf("no canonical header for block"))
		return receiptWaiting, errReceiptIncomplete
	}
	head, err := cache.maxBlockNumber(ctx, pool, chain)
	if err != nil {
		logRPCFailure(chain, hash, reasonRPCFailure, err)
		return receiptWaiting, err
	}
	if required == 0 || head < block || head-block < required {
		observeTransaction(chain, hash, reasonDepthShort, "block", block,
			"head", head, "depth", depthOf(head, block), "required", required)
		return receiptWaiting, nil
	}
	// Depth is measured from a head that can itself be reorged, so it is not
	// finality. When the chain exposes a finality tag the mined block must also
	// be behind it; a chain or endpoint that cannot serve a tag keeps the depth
	// rule instead of failing the confirmation for ever.
	finality := blockIsFinalWithCache(ctx, cache, pool, chain, block)
	if !finality.Available {
		// When confirmation relies solely on depth (no finality tag available),
		// refresh the live head instead of trusting a cached head that could
		// predate a chain reorg.
		if cache != nil {
			freshHead, hErr := pool.MaxBlockNumber(ctx)
			if hErr != nil {
				logRPCFailure(chain, hash, reasonRPCFailure, hErr)
				return receiptWaiting, hErr
			}
			head = freshHead
			cache.mu.Lock()
			cache.heads[chain] = cachedHead{height: freshHead, at: time.Now()}
			cache.mu.Unlock()
			if head < block || head-block < required {
				observeTransaction(chain, hash, reasonDepthShort, "block", block,
					"head", head, "depth", depthOf(head, block), "required", required)
				return receiptWaiting, nil
			}
		}
		observeTransaction(chain, hash, reasonFinalityMissing, "block", block,
			"head", head, "depth", depthOf(head, block), "required", required,
			"finality_tags", strings.Join(finalityTags(chain), ","))
	}
	if !finality.Final {
		observeTransaction(chain, hash, reasonFinalityPending, "block", block,
			"head", head, "depth", depthOf(head, block), "required", required,
			"finality_tag", finality.Tag, "finality_height", finality.Height)
		return receiptWaiting, nil
	}
	if receipt.Status == "0x0" {
		observeTransaction(chain, hash, reasonReceiptReverted, "block", block)
		return receiptReverted, nil
	}
	observeTransaction(chain, hash, reasonReceiptConfirmed, "block", block,
		"head", head, "depth", depthOf(head, block), "required", required)
	return receiptConfirmed, nil
}

// depthOf reports how many blocks a mined transaction is buried under. It is
// only used for diagnostics; a negative value cannot occur because callers
// check head >= block first.
func depthOf(head, block uint64) uint64 {
	if head < block {
		return 0
	}
	return head - block
}

// finalityTags lists the block tags that prove finality, strongest first. BSC's
// safe tag is only its justified head, so it is never used there.
func finalityTags(chain string) []string {
	if chain == "bsc" {
		return []string{"finalized"}
	}
	return []string{"finalized", "safe"}
}

// finalityOutcome is the result of asking the chain where its finality tag is.
// Available is false when no configured endpoint serves any tag for this chain:
// the caller then keeps the configured depth rule, which is the policy that
// governed confirmation before the tag check existed. Reason is the fixed
// diagnostic phrase to log, never node text.
type finalityOutcome struct {
	Final     bool
	Available bool
	Tag       string
	Height    uint64
}

// blockIsFinal reports whether the chain considers a block final.
//
// It never fails the caller. A chain that does not expose a finality tag, a
// provider that rejects the tag, and a provider that answers with something
// that does not decode all mean the same thing for confirmation: this endpoint
// cannot contribute finality evidence, so the receipt, its canonical block and
// the configured depth remain the whole rule. Before this change a single such
// endpoint made every confirmation check return an error, which the durable
// record redacted to one sentence and the job never advanced: on 2026-11-13 a
// BSC sweep stayed at sweep_pending for five hours and 13,182 confirmations.
func blockIsFinal(ctx context.Context, pool *rpc.Pool, chain string, block uint64) finalityOutcome {
	return blockIsFinalWithCache(ctx, nil, pool, chain, block)
}

func blockIsFinalWithCache(ctx context.Context, cache *runBlockCache, pool *rpc.Pool, chain string, block uint64) finalityOutcome {
	tags := finalityTags(chain)
	var lastPending finalityOutcome
	for _, tag := range tags {
		height, ok, err := cache.maxBlockTagHeight(ctx, pool, chain, tag)
		if err != nil {
			// An endpoint that cannot serve the tag is not a verdict on the
			// payment. Keep the reason for the log and try the next tag.
			slog.Warn("[cryptopay] finality tag unavailable; keeping the depth rule",
				"chain", chain, "tag", tag, "block", block,
				"category", rpc.CategoryOf(err), "endpoint_host", rpc.HostOf(err),
				"detail", rpc.DetailOf(err), "error", rpc.SafeError(err))
			continue
		}
		if ok {
			if block <= height {
				return finalityOutcome{Final: true, Available: true, Tag: tag, Height: height}
			}
			// On non-BSC chains where finalized lags behind safe (e.g. L1
			// finality takes 12-20m), fall back to "safe" instead of stalling.
			lastPending = finalityOutcome{Final: false, Available: true, Tag: tag, Height: height}
		}
	}
	if lastPending.Available {
		return lastPending
	}
	return finalityOutcome{Final: true}
}

func (e *Executor) broadcastSigned(ctx context.Context, pool *rpc.Pool, raw string) (string, error) {
	if guard, ok := e.wallet.(interface {
		GuardSweepBroadcast(context.Context, func() (string, error)) (string, error)
	}); ok {
		return guard.GuardSweepBroadcast(ctx, func() (string, error) { return pool.SendRawTransaction(ctx, raw) })
	}
	if guard, ok := e.wallet.(interface{ ValidateSweepAuthorization(context.Context) error }); ok {
		if guardErr := guard.ValidateSweepAuthorization(ctx); guardErr != nil {
			return "", guardErr
		}
	}
	return pool.SendRawTransaction(ctx, raw)
}

// settle only rebroadcasts identical persisted bytes, and only after a
// successful receipt query says absent. RPC failures never authorize a new tx.
func (e *Executor) settle(ctx context.Context, pool *rpc.Pool, j *sweepJob, gas bool, required uint64) (bool, error) {
	raw, hash, nonceStr := j.SweepRaw, j.SweepHash, j.SweepNonce
	// A zero limit validates against the asset's safe range: legacy 21,000 and
	// dynamic EIP-7702 native sweeps (up to maxNativeSweepGasLimitForChain) stay
	// verifiable, while non-Arbitrum gas top-ups remain pinned to exact 21,000.
	from, to, token, amount, limit := j.Address, j.Destination, j.Token, j.RawAmount, uint64(0)
	if gas {
		raw, hash, nonceStr = j.GasRaw, j.GasHash, j.GasNonce
		from, to, token, limit = j.GasPayer, j.Address, "native", nativeSweepGasLimit
		if j.Chain == "arbitrum" {
			// Arbitrum native top-ups carry dynamic L1-in-L2 gas limits.
			limit = 0
		}
		amount, _ = new(big.Int).SetString(j.GasAmount, 10)
	}
	nonce, err := strconv.ParseUint(nonceStr, 10, 64)
	if err == nil {
		var actual string
		actual, err = validateSigned(raw, j.Chain, from, to, token, amount, nonce, limit, nil)
		if err == nil && !strings.EqualFold(hash, actual) {
			err = fmt.Errorf("persisted transaction hash does not match signed bytes")
		}
	}
	if err != nil {
		j.Status = "manual_review"
		_, saveErr := e.jobError(ctx, j, atStep(StepValidate, err))
		return false, saveErr
	}
	step := StepReceipt
	state, err := e.checkReceipt(ctx, pool, j.Chain, hash, required)
	if err == nil && state == receiptAbsent && (!gas || !j.gasJustBroadcast) {
		step = StepBroadcast
		var returned string
		returned, err = e.broadcastSigned(ctx, pool, raw)
		if rpc.IsAlreadyKnown(err) {
			// The node holds these exact bytes already: same outcome as a send.
			returned, err = hash, nil
		}
		if err == nil && !strings.EqualFold(returned, hash) {
			err = fmt.Errorf("broadcast returned a different transaction hash; outcome unknown")
		}
		if err == nil {
			step = StepReceipt
			state, err = e.checkReceipt(ctx, pool, j.Chain, hash, required)
		}
	}
	if gas {
		j.gasJustBroadcast = false
	}
	if err == nil {
		state, err = e.waitForReceipt(ctx, pool, j.Chain, hash, required, state)
	}
	if err != nil {
		err = atStep(step, err)
		j.Error = j.decorateError(rpc.SafeError(err))
		// A timeout is persisted as an observation, never as a status change:
		// saveJob only bumps the revision here, so a transport failure cannot
		// move the job to failed by itself.
		return false, joinErrors(err, e.saveJob(ctx, j))
	}
	if state == receiptReverted {
		if shouldRetrySweepRevert(gas, j.SweepRaw) && !e.isNativeSweep(j.Chain, j.Token) {
			// The legacy 65k limit is below what some stablecoin transfers
			// need. Re-sign once with the larger limit instead of parking the
			// job for manual review; the retried tx is distinguishable because
			// it carries the new gas limit.
			j.Status = "gas_confirmed"
			j.SweepRaw, j.SweepHash, j.SweepNonce = "", "", ""
			j.Error = "sweep reverted under the legacy gas limit; retrying with a larger limit"
			return false, e.saveJob(ctx, j)
		}
		j.Status, j.Error = "manual_review", "confirmed transaction reverted; automatic replacement/funding refused"
		return false, e.saveJob(ctx, j)
	}
	if state != receiptConfirmed {
		j.Error = j.decorateError(reasonAwaitingReceipt)
		return false, e.saveJob(ctx, j)
	}
	if gas {
		j.GasConfirmed, j.Status = true, "gas_confirmed"
		if j.isPreFundGas() {
			j.Error = preFundGasPrefix + reasonPreFundedGasReady
		} else {
			j.Error = ""
		}
	} else {
		j.Status = "swept"
		j.Error = ""
		j.preFundGas = false
	}
	if err := e.saveJob(ctx, j); err != nil {
		return false, err
	}
	return true, nil
}

// gasLimitMatches validates the gas field of a signed transaction. A zero
// expected value accepts the legacy and current sweep limits (used for bytes
// signed before the limit was raised); every other caller keeps exact equality.
func gasLimitMatches(actual, expected uint64) bool {
	if expected == 0 {
		return actual >= legacyTransferGasLimit && actual <= defaultMaxSweepGasLimit
	}
	return actual == expected
}

func gasLimitMatchesForAsset(chain, token string, actual, expected uint64) bool {
	if expected == 0 {
		if token == "native" {
			return actual >= nativeSweepGasLimit && actual <= maxNativeSweepGasLimitForChain(chain)
		}
		return actual >= legacyTransferGasLimit && actual <= maxSweepGasLimitForChain(chain)
	}
	return actual == expected
}

// signedGasLimit decodes the gas limit stored in persisted raw bytes.
func signedGasLimit(raw string) uint64 {
	encoded, err := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
	if err != nil {
		return 0
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(encoded); err != nil {
		return 0
	}
	return tx.Gas()
}

// shouldRetrySweepRevert reports whether a reverted token transfer was signed
// with the legacy gas limit and therefore deserves one automatic retry with the
// larger limit. Gas top-ups and retries that already used the new limit stay in
// manual review.
func shouldRetrySweepRevert(gas bool, raw string) bool {
	if gas {
		return false
	}
	limit := signedGasLimit(raw)
	return limit > 0 && limit <= legacyTransferGasLimit
}
