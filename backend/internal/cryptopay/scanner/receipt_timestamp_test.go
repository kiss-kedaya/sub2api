package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/stretchr/testify/require"
)

func TestVerifyCanonicalBlockTimestampCachesFlushesOnReorgAndRejectsMissing(t *testing.T) {
	const (
		blockHashA = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		blockHashB = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		txHash     = "0x1111111111111111111111111111111111111111111111111111111111111111"
	)
	var currentHash atomic.Value
	currentHash.Store(blockHashA)
	var currentTS atomic.Int64
	currentTS.Store(1733400000)
	var omitTS atomic.Bool
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Equal(t, "eth_getBlockByNumber", req.Method)
		h, _ := currentHash.Load().(string)
		blk := map[string]any{
			"number":     "0x64",
			"hash":       h,
			"parentHash": "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		}
		if !omitTS.Load() {
			blk["timestamp"] = "0x" + big.NewInt(currentTS.Load()).Text(16)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": blk})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	cache := newReconcileBatchCache()
	receiptA := &ReceiptCheck{Status: 1, BlockNumber: 100, BlockHash: blockHashA, TxHash: txHash}

	// Missing timestamp fails closed when requireTS=true and does NOT poison cache (L1.3).
	omitTS.Store(true)
	_, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptA, cache, true)
	require.Error(t, err)
	require.Equal(t, int32(1), calls.Load())

	// Restoring timestamp fetches live and populates cache.
	omitTS.Store(false)
	ts1, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptA, cache, true)
	require.NoError(t, err)
	require.Equal(t, time.Unix(1733400000, 0).UTC(), ts1)
	require.Equal(t, int32(2), calls.Load())

	// Cache hit performs zero extra RPCs.
	ts2, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptA, cache, true)
	require.NoError(t, err)
	require.Equal(t, ts1, ts2)
	require.Equal(t, int32(2), calls.Load())

	// Mid-batch reorg flushes cached timestamp and returns new block timestamp.
	currentHash.Store(blockHashB)
	currentTS.Store(1733400012)
	receiptB := &ReceiptCheck{Status: 1, BlockNumber: 100, BlockHash: blockHashB, TxHash: txHash}
	ts3, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptB, cache, true)
	require.NoError(t, err)
	require.Equal(t, time.Unix(1733400012, 0).UTC(), ts3)
	require.Equal(t, int32(3), calls.Load())

	// Conflicting live header WITHOUT timestamp must invalidate cached block B BEFORE returning error
	// and must NOT cache incomplete block A, so a subsequent call for B hits RPC live.
	currentHash.Store(blockHashA)
	omitTS.Store(true)
	_, err = verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptA, cache, true)
	require.Error(t, err)
	require.Equal(t, int32(4), calls.Load())

	omitTS.Store(false)
	currentTS.Store(1733400024)
	_, err = verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptB, cache, true)
	require.ErrorIs(t, err, ErrNonCanonicalBlock)
	require.Equal(t, int32(5), calls.Load())
}

func TestExtractReceiptTransfersSkipsRemovedAndExtractsMultipleLogs(t *testing.T) {
	const (
		txHash    = "0x2222222222222222222222222222222222222222222222222222222222222222"
		blockHash = "0x3333333333333333333333333333333333333333333333333333333333333333"
		tokenAddr = "0x55d398326f99059ff775485246999027b3197955"
		fromAddr  = "0x4444444444444444444444444444444444444444"
		toAddr    = "0x5555555555555555555555555555555555555555"
	)
	padData := func(v int64) string {
		h := big.NewInt(v).Text(16)
		return "0x" + strings.Repeat("0", 64-len(h)) + h
	}
	mkLog := func(idx string, val int64, removed bool) evmLog {
		return evmLog{
			Address: tokenAddr, Topics: []string{transferTopic, padTopic(fromAddr), padTopic(toAddr)},
			Data: padData(val), BlockNumber: "0x1f4", BlockHash: blockHash, TxHash: txHash, LogIndex: idx, Removed: removed,
		}
	}
	receipt := &ReceiptCheck{
		Status: 1, BlockNumber: 500, BlockHash: blockHash, TxHash: txHash,
		Logs: []evmLog{mkLog("0x2", 50020000, false), mkLog("0x3", 50020000, true), mkLog("0x5", 100050000, false)},
	}
	got, err := ExtractReceiptTransfers("bsc", receipt)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, 2, got[0].LogIndex)
	require.Equal(t, "50020000", got[0].Amount.String())
	require.Equal(t, 5, got[1].LogIndex)
	require.Equal(t, "100050000", got[1].Amount.String())
}

type fakeSharedHeadObserver struct {
	*recordingHandler
	sharedTo       string
	observeHead    bool
	revertedCalls  []string
	reincludedCall [2]int
	reincludedHit  bool
	reincludedErr  error
	progressCalls  [][2]uint64
}

func (f *fakeSharedHeadObserver) ObserveVerifiedUnconfirmed(context.Context, Transfer, int, uint64, uint64) error {
	return nil
}
func (f *fakeSharedHeadObserver) UpdateConfirmingProgress(_ context.Context, _, _ string, _ int, conf, req uint64) error {
	f.progressCalls = append(f.progressCalls, [2]uint64{conf, req})
	return nil
}
func (f *fakeSharedHeadObserver) OnPendingReverted(_ context.Context, chain, txHash string, logIndex int, reason string) error {
	f.revertedCalls = append(f.revertedCalls, fmt.Sprintf("%s/%s/%d:%s", chain, txHash, logIndex, reason))
	return nil
}
func (f *fakeSharedHeadObserver) OnPendingReincluded(_ context.Context, _, _ string, oldIdx, newIdx int, _ uint64, _ string, _ time.Time) error {
	f.reincludedHit = true
	f.reincludedCall = [2]int{oldIdx, newIdx}
	return f.reincludedErr
}
func (f *fakeSharedHeadObserver) TracksSharedTransfer(_ context.Context, _, to string) bool {
	return strings.EqualFold(to, f.sharedTo)
}
func (f *fakeSharedHeadObserver) ShouldObserveSharedHead(context.Context, string) bool {
	return f.observeHead
}

// Regression test for C1: RBF-dropped / missing-receipt shared-address pending transfers
// transition to reverted after pendingSharedMissingReceiptThreshold and trigger OnPendingReverted.
func TestReconcileSharedPendingMissingReceiptReleasesConfirmingOrder(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.receipt = nil
	w, mock, base := workerFixture(t, fixture)
	obs := &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To}
	w.handler = obs

	for round := 1; round <= pendingSharedMissingReceiptThreshold; round++ {
		oldReason := ""
		if round > 1 {
			oldReason = fmt.Sprintf("%s%d", missingReceiptPrefix, round-1)
		}
		newStatus, newReason := "pending", fmt.Sprintf("%s%d", missingReceiptPrefix, round)
		if round == pendingSharedMissingReceiptThreshold {
			newStatus, newReason = "reverted", "reorg_receipt_missing"
		}
		expectObservation(mock, tr, "1", oldReason)
		expectObservationUpdate(mock, tr, "pending", oldReason, newStatus, newReason).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, w.retryPending(t.Context()))
	}
	require.Len(t, obs.revertedCalls, 1)
	require.Contains(t, obs.revertedCalls[0], "reorg_receipt_missing")
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test: a pending shared deposit that already has order_id IS NOT NULL
// (CreditDeposit committed balance fulfillment before finalization rolled back)
// must NEVER be marked reverted on missing receipts or detach its shared order.
func TestReconcileSharedPendingWithOrderIDNeverRevertsOnMissingReceipt(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.receipt = nil
	w, mock, base := workerFixture(t, fixture)
	obs := &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To}
	w.handler = obs

	for round := 1; round <= pendingSharedMissingReceiptThreshold+1; round++ {
		mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows().AddRow(
			tr.Chain, tr.TxHash, tr.LogIndex, tr.From, tr.To, tr.Token, "1", tr.BlockNumber, tr.BlockHash, "", false, true))
		expectObservationUpdate(mock, tr, "pending", "", "pending", "").WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, w.retryPending(t.Context()))
	}
	require.Empty(t, obs.revertedCalls)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test for H1 & idle SharedOnly observeHead skip.
func TestReconcileSharedReincludedLogIndexAndIdleObserveSkip(t *testing.T) {
	tr := testTransfer()
	tr.LogIndex = 2
	fixture := newRPCFixture(tr)
	// Canonical receipt has the same tx reincluded at logIndex 5 with valid timestamp.
	fixture.receipt = map[string]any{
		"status": "0x1", "blockNumber": "0x64", "blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
		"logs": []any{map[string]any{
			"address": tr.Token, "topics": []string{transferTopic, padTopic(tr.From), padTopic(tr.To)},
			"data": fmt.Sprintf("0x%064x", tr.Amount), "blockNumber": "0x64", "blockHash": tr.BlockHash,
			"transactionHash": tr.TxHash, "logIndex": "0x5", "removed": false,
		}},
	}
	fixture.blocks = map[uint64]any{
		100: map[string]any{
			"number": "0x64", "hash": tr.BlockHash, "parentHash": "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
			"timestamp": "0x67518c00",
		},
	}
	w, mock, base := workerFixture(t, fixture)
	obs := &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To, observeHead: false}
	w.handler = obs
	w.chains[0].SharedOnly = true

	// Idle SharedOnly chain must skip observeHead with zero eth_getLogs RPCs.
	require.NoError(t, w.observeHead(t.Context(), w.pools[tr.Chain], w.chains[0], 110))
	require.Equal(t, 0, fixture.callCount("eth_getLogs"))

	// Reconcile relocates logIndex 2 -> 5 and notifies OnPendingReincluded before Process.
	// If OnPendingReincluded fails, deposit_transactions MUST NOT move to log 5 so next pass retries.
	obs.reincludedErr = errors.New("shared order update failed")
	expectObservation(mock, tr, "1", "")
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM payment_orders`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	require.Error(t, w.retryPending(t.Context()))
	require.Empty(t, base.processed)

	// Next pass retries OnPendingReincluded, moves deposit_transactions to log 5, and settles.
	obs.reincludedErr = nil
	expectObservation(mock, tr, "1", "")
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM payment_orders`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`UPDATE deposit_transactions\s+SET log_index`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, w.retryPending(t.Context()))
	require.True(t, obs.reincludedHit)
	require.Equal(t, [2]int{2, 5}, obs.reincludedCall)
	require.Len(t, base.processed, 1)
	require.Equal(t, 5, base.processed[0].LogIndex)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test for live canonical header re-check after finality before crediting:
// if a chain reorgs between initial check and finality while a lagging RPC returned
// the old receipt, processTransfer must defer rather than credit the non-canonical block.
func TestProcessTransferRechecksCanonicalAfterFinalityBeforeCredit(t *testing.T) {
	tr := testTransfer()
	reorgedHash := "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	var blockCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		var result any
		switch req.Method {
		case "eth_getTransactionReceipt":
			blkHex := fmt.Sprintf("0x%x", tr.BlockNumber)
			result = map[string]any{
				"status": "0x1", "blockNumber": blkHex, "blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
				"logs": []any{map[string]any{
					"address": tr.Token, "topics": []string{transferTopic, padTopic(tr.From), padTopic(tr.To)},
					"data": fmt.Sprintf("0x%064x", tr.Amount), "blockNumber": blkHex, "blockHash": tr.BlockHash,
					"transactionHash": tr.TxHash, "logIndex": fmt.Sprintf("0x%x", tr.LogIndex), "removed": false,
				}},
			}
		case "eth_getBlockByNumber":
			var tag string
			_ = json.Unmarshal(req.Params[0], &tag)
			switch tag {
			case "finalized", "safe":
				result = map[string]any{"number": "0x6e", "hash": reorgedHash}
			default:
				h := tr.BlockHash
				if blockCalls.Add(1) >= 2 {
					h = reorgedHash // reorg happened before final credit!
				}
				result = map[string]any{
					"number": fmt.Sprintf("0x%x", tr.BlockNumber), "hash": h,
					"parentHash": "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
					"timestamp":  "0x67518c00",
				}
			}
		case "eth_blockNumber":
			result = "0x70"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	h := &recordingHandler{}
	w := &Worker{handler: h}
	chain := ChainConfig{Chain: tr.Chain, Tokens: []string{tr.Token}, Decimals: map[string]int{tr.Token: 6}, Confirmations: 3}
	require.NoError(t, w.processTransfer(t.Context(), pool, chain, tr, 6))
	require.Empty(t, h.processed, "reorged non-canonical transfer must NEVER be credited")
	require.Len(t, h.pending, 1, "reorged transfer must be deferred to pending")
	require.GreaterOrEqual(t, blockCalls.Load(), int32(2))
}

// Regression test for Major #2: a linked pending deposit (order_id IS NOT NULL)
// whose receipt/block is non-canonical or reverted must NEVER revert status,
// must NOT call OnPendingReverted, and MUST rotate last_attempt_at so it leaves
// the head of the 50-row retryPending page.
func TestReconcileLinkedPendingRevertRotatesLastAttemptWithoutReverting(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	// Make canonical block hash differ -> reconcile tries pending -> reverted (reorg_noncanonical_block).
	fixture.blocks = map[uint64]any{
		tr.BlockNumber: map[string]any{
			"number":     fmt.Sprintf("0x%x", tr.BlockNumber),
			"hash":       "0x" + strings.Repeat("ee", 32),
			"parentHash": "0x" + strings.Repeat("cc", 32),
			"timestamp":  "0x67518c00",
		},
	}
	w, mock, base := workerFixture(t, fixture)
	obs := &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To}
	w.handler = obs

	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows().AddRow(
		tr.Chain, tr.TxHash, tr.LogIndex, tr.From, tr.To, tr.Token, "1", tr.BlockNumber, tr.BlockHash, "", false, true))
	// Conditional revert with order_id IS NULL affects 0 rows because order_id IS NOT NULL.
	mock.ExpectExec(`(?s)UPDATE deposit_transactions.*AND order_id IS NULL`).
		WithArgs("reverted", "reorg_noncanonical_block", tr.Chain, tr.TxHash, tr.LogIndex, "pending", "").
		WillReturnResult(sqlmock.NewResult(0, 0))
	// Fallback rotation advances last_attempt_at while keeping status='pending'.
	mock.ExpectExec(`(?s)UPDATE deposit_transactions\s+SET last_attempt_at = NOW\(\)\s+WHERE chain = \$1 AND tx_hash = \$2 AND log_index = \$3\s+AND status = 'pending' AND order_id IS NOT NULL`).
		WithArgs(tr.Chain, tr.TxHash, tr.LogIndex).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.retryPending(t.Context()))
	require.Empty(t, obs.revertedCalls, "linked pending row must NOT trigger OnPendingReverted")
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test for Major #6: a linked pending deposit (order_id IS NOT NULL)
// reincluded at the SAME (chain, tx_hash, log_index) in a different canonical block
// refreshes block_number/block_hash and invokes Process so recovery finishes.
func TestReconcileLinkedPendingSameLogIndexReincludedRefreshesBlockAndProcesses(t *testing.T) {
	tr := testTransfer()
	newBlockNum := tr.BlockNumber + 2
	newBlockHash := "0x" + strings.Repeat("dd", 32)
	fixture := newRPCFixture(tr)
	blkHex := fmt.Sprintf("0x%x", newBlockNum)
	fixture.receipt = map[string]any{
		"status": "0x1", "blockNumber": blkHex, "blockHash": newBlockHash, "transactionHash": tr.TxHash,
		"logs": []any{map[string]any{
			"address": tr.Token, "topics": []string{transferTopic, padTopic(tr.From), padTopic(tr.To)},
			"data": fmt.Sprintf("0x%064x", tr.Amount), "blockNumber": blkHex, "blockHash": newBlockHash,
			"transactionHash": tr.TxHash, "logIndex": fmt.Sprintf("0x%x", tr.LogIndex), "removed": false,
		}},
	}
	fixture.head = fmt.Sprintf("0x%x", newBlockNum+20)
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", newBlockNum+10)}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", newBlockNum+10)}
	fixture.blocks = map[uint64]any{
		newBlockNum: map[string]any{
			"number": blkHex, "hash": newBlockHash,
			"parentHash": "0x" + strings.Repeat("cc", 32),
			"timestamp":  "0x67518c00",
		},
	}
	w, mock, base := workerFixture(t, fixture)
	obs := &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To}
	w.handler = obs

	// Linked pending row (order_id IS NOT NULL => hasOrderID=true) with stale old blockNumber/blockHash.
	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows().AddRow(
		tr.Chain, tr.TxHash, tr.LogIndex, tr.From, tr.To, tr.Token, "1", tr.BlockNumber, tr.BlockHash, "", false, true))
	// Same-logIndex reinclusion updates block_number/block_hash with CAS on old (block_number, block_hash).
	mock.ExpectExec(`UPDATE deposit_transactions SET block_number = \$1, block_hash = \$2, last_attempt_at = NOW\(\) WHERE chain = \$3 AND tx_hash = \$4 AND log_index = \$5 AND status = 'pending' AND reason = \$6 AND block_number = \$7 AND block_hash = \$8$`).
		WithArgs(newBlockNum, newBlockHash, tr.Chain, tr.TxHash, tr.LogIndex, "", tr.BlockNumber, tr.BlockHash).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.retryPending(t.Context()))
	require.True(t, obs.reincludedHit)
	require.Equal(t, [2]int{tr.LogIndex, tr.LogIndex}, obs.reincludedCall)
	require.Len(t, base.processed, 1)
	require.Equal(t, newBlockNum, base.processed[0].BlockNumber)
	require.Equal(t, newBlockHash, base.processed[0].BlockHash)
	require.NoError(t, mock.ExpectationsWereMet())

	// CAS miss (RowsAffected=0, e.g. concurrent manual confirm already moved row to block C):
	// skips OnPendingReincluded and skips Process so next pass retries with the newer observation.
	obs.reincludedHit = false
	base.processed = nil
	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows().AddRow(
		tr.Chain, tr.TxHash, tr.LogIndex, tr.From, tr.To, tr.Token, "1", tr.BlockNumber, tr.BlockHash, "", false, true))
	mock.ExpectExec(`UPDATE deposit_transactions SET block_number = \$1, block_hash = \$2, last_attempt_at = NOW\(\) WHERE chain = \$3 AND tx_hash = \$4 AND log_index = \$5 AND status = 'pending' AND reason = \$6 AND block_number = \$7 AND block_hash = \$8$`).
		WithArgs(newBlockNum, newBlockHash, tr.Chain, tr.TxHash, tr.LogIndex, "", tr.BlockNumber, tr.BlockHash).
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, w.retryPending(t.Context()))
	require.False(t, obs.reincludedHit, "CAS miss must not call OnPendingReincluded with stale block")
	require.Empty(t, base.processed, "CAS miss must skip Process and defer to next pass")
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test for Minor #1: a pending transfer reincluded in a newer canonical block
// that has NOT reached finality must compute confirmation progress from receipt.BlockNumber
// instead of stale p.blockNumber so UI/confirming progress never reports inflated confirmations.
func TestReconcileNonFinalReincludedUsesReceiptBlockForProgress(t *testing.T) {
	tr := testTransfer() // block 101
	newBlockNum := tr.BlockNumber + 4
	newBlockHash := "0x" + strings.Repeat("ee", 32)
	fixture := newRPCFixture(tr)
	blkHex := fmt.Sprintf("0x%x", newBlockNum)
	fixture.receipt = map[string]any{
		"status": "0x1", "blockNumber": blkHex, "blockHash": newBlockHash, "transactionHash": tr.TxHash,
		"logs": []any{map[string]any{
			"address": tr.Token, "topics": []string{transferTopic, padTopic(tr.From), padTopic(tr.To)},
			"data": fmt.Sprintf("0x%064x", tr.Amount), "blockNumber": blkHex, "blockHash": newBlockHash,
			"transactionHash": tr.TxHash, "logIndex": fmt.Sprintf("0x%x", tr.LogIndex), "removed": false,
		}},
	}
	// Head is only 1 block above newBlockNum (106 vs 105), but 5 blocks above old p.blockNumber (101)!
	headNum := newBlockNum + 1
	fixture.head = fmt.Sprintf("0x%x", headNum)
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", tr.BlockNumber)}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", tr.BlockNumber)}
	fixture.blocks = map[uint64]any{
		newBlockNum: map[string]any{
			"number": blkHex, "hash": newBlockHash,
			"parentHash": "0x" + strings.Repeat("cc", 32),
			"timestamp":  "0x67518c00",
		},
	}
	w, mock, base := workerFixture(t, fixture)
	w.liveProgress = true
	w.noteHead(tr.Chain, headNum)
	obs := &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To}
	w.handler = obs

	expectObservation(mock, tr, "1", "")
	expectObservationUpdate(mock, tr, "pending", "", "pending", "").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE deposit_transactions SET confirmations = \$1.*status = 'pending'`).
		WithArgs(int64(1), tr.Chain, tr.TxHash, tr.LogIndex).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.retryPending(t.Context()))
	require.Empty(t, base.processed)
	require.Equal(t, [][2]uint64{{1, 5}}, obs.progressCalls, "must report 1/5 from receipt.BlockNumber, not 5/5 from stale p.blockNumber")
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test for Minor #2: observeHead verifies canonical blocks live (nil cache)
// before provisional credit so a mid-pass reorg between two transfers in the same block
// cannot reuse a stale cached header from the first transfer.
func TestObserveHeadProvisionalVerifiesCanonicalBlockLiveWithoutCache(t *testing.T) {
	tr1 := headTransfer()
	tr2 := headTransfer()
	tr2.TxHash = "0x" + strings.Repeat("22", 32)
	tr2.LogIndex = tr1.LogIndex + 1

	reorgHash := "0x" + strings.Repeat("99", 32)
	var blockCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		blkHex := fmt.Sprintf("0x%x", tr1.BlockNumber)
		mkLog := func(tr Transfer) map[string]any {
			return map[string]any{
				"address": tr.Token, "topics": []string{transferTopic, padTopic(tr.From), padTopic(tr.To)},
				"data": fmt.Sprintf("0x%064x", tr.Amount), "blockNumber": blkHex, "blockHash": tr.BlockHash,
				"transactionHash": tr.TxHash, "logIndex": fmt.Sprintf("0x%x", tr.LogIndex), "removed": false,
			}
		}
		var result any
		switch req.Method {
		case "eth_getLogs":
			result = []any{mkLog(tr1), mkLog(tr2)}
		case "eth_getTransactionReceipt":
			var txHash string
			_ = json.Unmarshal(req.Params[0], &txHash)
			tr := tr1
			if strings.EqualFold(txHash, tr2.TxHash) {
				tr = tr2
			}
			result = map[string]any{
				"status": "0x1", "blockNumber": blkHex, "blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
				"logs": []any{mkLog(tr)},
			}
		case "eth_getBlockByNumber":
			h := tr1.BlockHash
			if blockCalls.Add(1) >= 2 {
				h = reorgHash // block reorged before tr2 provisional check!
			}
			result = map[string]any{
				"number": blkHex, "hash": h,
				"parentHash": "0x" + strings.Repeat("cc", 32),
				"timestamp":  "0x67518c00",
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	instant := newInstantLedger()
	w := &Worker{
		db:           db,
		pools:        map[string]*rpc.Pool{tr1.Chain: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())},
		chains:       []ChainConfig{{Chain: tr1.Chain, Tokens: []string{tr1.Token}, Decimals: map[string]int{tr1.Token: 6}, Confirmations: 5}},
		handler:      instant,
		liveProgress: true,
		maxRange:     2000,
		addresses:    func(context.Context, string) ([]string, error) { return []string{tr1.To}, nil },
	}
	// tr1 credits provisionally (recording full confirmations); tr2 fails live canonical check and stays pending.
	mock.ExpectExec(`(?s)UPDATE deposit_transactions SET confirmations = \$1.*status = 'credited'`).
		WithArgs(int64(5), tr1.Chain, tr1.TxHash, tr1.LogIndex).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE deposit_transactions SET confirmations = \$1.*status = 'pending'`).
		WithArgs(int64(2), tr2.Chain, tr2.TxHash, tr2.LogIndex).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.observeHead(t.Context(), w.pools[tr1.Chain], w.chains[0], 110))
	require.Equal(t, int32(2), blockCalls.Load(), "each transfer must verify canonical block live without batch cache")
	require.Equal(t, 1, instant.provisionalCredits, "only canonical tr1 may credit provisionally; reorged tr2 must stay pending")
	require.Equal(t, "credited", instant.statusFor(tr1))
	require.Equal(t, "pending", instant.statusFor(tr2))
	require.NoError(t, mock.ExpectationsWereMet())
}

type fakeSharedRequiredConfObserver struct {
	*fakeSharedHeadObserver
	requiredByChain map[string]uint64
	observedConfs   [][2]uint64
}

func (f *fakeSharedRequiredConfObserver) SharedRequiredConfirmations(chain string) uint64 {
	return f.requiredByChain[chain]
}

func (f *fakeSharedRequiredConfObserver) ObserveVerifiedUnconfirmed(_ context.Context, _ Transfer, _ int, conf, req uint64) error {
	f.observedConfs = append(f.observedConfs, [2]uint64{conf, req})
	return nil
}

// Regression test for Major #1: when HD mode uses confirmations=0 on Ethereum while
// a draining shared order is tracked, processTransfer enforces the shared minimum (64)
// for shared transfers while still allowing HD transfers at 0 confirmations.
func TestScannerEnforcesSharedRequiredConfirmationsWhenHDConfirmationsZero(t *testing.T) {
	tr := testTransfer()
	tr.Chain = "ethereum"
	tr.BlockNumber = 1000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		blkHex := fmt.Sprintf("0x%x", tr.BlockNumber)
		var result any
		switch req.Method {
		case "eth_getTransactionReceipt":
			result = map[string]any{
				"status": "0x1", "blockNumber": blkHex, "blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
				"logs": []any{map[string]any{
					"address": tr.Token, "topics": []string{transferTopic, padTopic(tr.From), padTopic(tr.To)},
					"data": fmt.Sprintf("0x%064x", tr.Amount), "blockNumber": blkHex, "blockHash": tr.BlockHash,
					"transactionHash": tr.TxHash, "logIndex": fmt.Sprintf("0x%x", tr.LogIndex), "removed": false,
				}},
			}
		case "eth_getBlockByNumber":
			var tag string
			_ = json.Unmarshal(req.Params[0], &tag)
			if tag == "safe" {
				result = map[string]any{"number": fmt.Sprintf("0x%x", tr.BlockNumber+10), "hash": tr.BlockHash}
			} else {
				result = map[string]any{
					"number": blkHex, "hash": tr.BlockHash,
					"parentHash": "0x" + strings.Repeat("cc", 32),
					"timestamp":  "0x67518c00",
				}
			}
		case "eth_blockNumber":
			// Only 10 confirmations on top of block 1000 (far below ETH shared minimum 64).
			result = fmt.Sprintf("0x%x", tr.BlockNumber+10)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	base := &recordingHandler{}
	obs := &fakeSharedRequiredConfObserver{
		fakeSharedHeadObserver: &fakeSharedHeadObserver{recordingHandler: base, sharedTo: tr.To},
		requiredByChain:        map[string]uint64{"ethereum": 64},
	}
	w := &Worker{handler: obs}
	w.noteHead("ethereum", tr.BlockNumber+10)
	chain := ChainConfig{Chain: "ethereum", Tokens: []string{tr.Token}, Decimals: map[string]int{tr.Token: 6}, Confirmations: 0}

	// Shared transfer at 10 confs MUST NOT settle (Process not called), MUST observe confirming 10/64 and record pending.
	require.NoError(t, w.processTransfer(t.Context(), pool, chain, tr, 6))
	require.Empty(t, base.processed, "draining shared transfer at 10 confs must not settle below ETH 64 confs")
	require.Len(t, base.pending, 1)
	require.Equal(t, [][2]uint64{{10, 64}}, obs.observedConfs)

	// HD transfer (different recipient) on the same chain with Confirmations=0 still settles immediately.
	obs.sharedTo = "0x" + strings.Repeat("99", 20)
	require.NoError(t, w.processTransfer(t.Context(), pool, chain, tr, 6))
	require.Len(t, base.processed, 1)
}
