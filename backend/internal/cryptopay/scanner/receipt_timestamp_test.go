package scanner

import (
	"context"
	"encoding/json"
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
		blk := map[string]any{
			"number":     "0x64",
			"hash":       currentHash.Load().(string),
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
}

func (f *fakeSharedHeadObserver) ObserveVerifiedUnconfirmed(context.Context, Transfer, int, uint64, uint64) error {
	return nil
}
func (f *fakeSharedHeadObserver) UpdateConfirmingProgress(context.Context, string, string, int, uint64, uint64) error {
	return nil
}
func (f *fakeSharedHeadObserver) OnPendingReverted(_ context.Context, chain, txHash string, logIndex int, reason string) error {
	f.revertedCalls = append(f.revertedCalls, fmt.Sprintf("%s/%s/%d:%s", chain, txHash, logIndex, reason))
	return nil
}
func (f *fakeSharedHeadObserver) OnPendingReincluded(_ context.Context, _, _ string, oldIdx, newIdx int, _ uint64, _ string, _ time.Time) error {
	f.reincludedHit = true
	f.reincludedCall = [2]int{oldIdx, newIdx}
	return nil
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
