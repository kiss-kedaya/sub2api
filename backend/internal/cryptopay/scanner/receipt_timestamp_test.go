package scanner

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/stretchr/testify/require"
)

func TestVerifyCanonicalBlockTimestampCachesAndFlushesOnReorg(t *testing.T) {
	const (
		blockHashA = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		blockHashB = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		txHash     = "0x1111111111111111111111111111111111111111111111111111111111111111"
	)
	var currentHash atomic.Value
	currentHash.Store(blockHashA)
	var currentTS atomic.Int64
	currentTS.Store(1733400000)
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Equal(t, "eth_getBlockByNumber", req.Method)
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"number":     "0x64",
				"hash":       currentHash.Load().(string),
				"parentHash": "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
				"timestamp":  "0x" + big.NewInt(currentTS.Load()).Text(16),
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	cache := newReconcileBatchCache()
	receiptA := &ReceiptCheck{Status: 1, BlockNumber: 100, BlockHash: blockHashA, TxHash: txHash}

	// First call fetches from RPC and caches both hash and timestamp.
	ts1, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptA, cache)
	require.NoError(t, err)
	require.Equal(t, time.Unix(1733400000, 0).UTC(), ts1)
	require.Equal(t, int32(1), calls.Load())

	// Second call hits cache with zero extra RPCs.
	ts2, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptA, cache)
	require.NoError(t, err)
	require.Equal(t, ts1, ts2)
	require.Equal(t, int32(1), calls.Load())

	// Simulate mid-batch reorg to blockHashB with new timestamp.
	currentHash.Store(blockHashB)
	currentTS.Store(1733400012)
	receiptB := &ReceiptCheck{Status: 1, BlockNumber: 100, BlockHash: blockHashB, TxHash: txHash}
	ts3, err := verifyCanonicalBlockCachedWithTime(context.Background(), pool, "bsc", receiptB, cache)
	require.NoError(t, err)
	require.Equal(t, time.Unix(1733400012, 0).UTC(), ts3)
	require.Equal(t, int32(2), calls.Load())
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
	receipt := &ReceiptCheck{
		Status:      1,
		BlockNumber: 500,
		BlockHash:   blockHash,
		TxHash:      txHash,
		Logs: []evmLog{
			{
				Address:     tokenAddr,
				Topics:      []string{transferTopic, padTopic(fromAddr), padTopic(toAddr)},
				Data:        padData(50020000),
				BlockNumber: "0x1f4",
				BlockHash:   blockHash,
				TxHash:      txHash,
				LogIndex:    "0x2",
				Removed:     false,
			},
			{
				Address:     tokenAddr,
				Topics:      []string{transferTopic, padTopic(fromAddr), padTopic(toAddr)},
				Data:        padData(50020000),
				BlockNumber: "0x1f4",
				BlockHash:   blockHash,
				TxHash:      txHash,
				LogIndex:    "0x3",
				Removed:     true, // must be skipped
			},
			{
				Address:     tokenAddr,
				Topics:      []string{transferTopic, padTopic(fromAddr), padTopic(toAddr)},
				Data:        padData(100050000),
				BlockNumber: "0x1f4",
				BlockHash:   blockHash,
				TxHash:      txHash,
				LogIndex:    "0x5",
				Removed:     false,
			},
		},
	}

	got, err := ExtractReceiptTransfers("bsc", receipt)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, 2, got[0].LogIndex)
	require.Equal(t, "50020000", got[0].Amount.String())
	require.Equal(t, toAddr, got[0].To)
	require.Equal(t, 5, got[1].LogIndex)
	require.Equal(t, "100050000", got[1].Amount.String())
}
