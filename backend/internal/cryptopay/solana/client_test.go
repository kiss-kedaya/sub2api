//go:build unit

package solana

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solanago "github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func makeSolanaPubkey(seed byte) string {
	var b [32]byte
	for i := range b {
		b[i] = seed + byte(i)
	}
	if b[0] == 0 {
		b[0] = 1
	}
	return solanago.PublicKeyFromBytes(b[:]).String()
}

func TestGetMultipleAccountsAdaptiveBatchingAndNoAuthCooldown(t *testing.T) {
	var batchSizes []int
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Equal(t, "getMultipleAccounts", req.Method)
		var keys []string
		require.NoError(t, json.Unmarshal(req.Params[0], &keys))
		calls.Add(1)
		batchSizes = append(batchSizes, len(keys))

		// Simulate publicnode: HTTP 403 on >20, HTTP 400 on >10, 200 OK on <=10.
		if len(keys) > 20 {
			http.Error(w, "batch too large", http.StatusForbidden)
			return
		}
		if len(keys) > 10 {
			http.Error(w, "max 10 accounts", http.StatusBadRequest)
			return
		}

		values := make([]any, len(keys))
		for i := range keys {
			buf := make([]byte, 8)
			binary.LittleEndian.PutUint64(buf, uint64(1_000_000+i))
			values[i] = map[string]any{
				"lamports":   2039280,
				"owner":      solanago.TokenProgramID.String(),
				"data":       []string{base64.StdEncoding.EncodeToString(buf), "base64"},
				"executable": false,
				"rentEpoch":  0,
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"value": values},
		})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	client := NewClient(pool)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	client.now = func() time.Time { return now }

	pubkeys := make([]string, 25)
	for i := range pubkeys {
		pubkeys[i] = makeSolanaPubkey(byte(i + 1))
	}

	infos, err := client.GetMultipleAccounts(context.Background(), pubkeys, MultipleAccountsOptions{
		Commitment: DefaultCommitment,
		DataSlice:  &DataSlice{Offset: SPLTokenAmountOffset, Length: SPLTokenAmountLength},
	})
	require.NoError(t, err)
	require.Len(t, infos, 25)
	// First call tried 25 (403 -> shrink to 20), then 20 (400 -> shrink to 10), then 10 + 10 + 5!
	require.Equal(t, []int{25, 20, 10, 10, 5}, batchSizes)
	require.Equal(t, MinAccountsBatch, client.CachedBatchLimit(srv.URL))

	amt, ok := DecodeSPLTokenAmount(infos[0])
	require.True(t, ok)
	require.Equal(t, uint64(1_000_000), amt)

	// Second call immediately uses cached limit 10 without hitting 403/400 again!
	batchSizes = nil
	infos2, err := client.GetMultipleAccounts(context.Background(), pubkeys[:15], MultipleAccountsOptions{
		Commitment: DefaultCommitment,
		DataSlice:  &DataSlice{Offset: SPLTokenAmountOffset, Length: SPLTokenAmountLength},
	})
	require.NoError(t, err)
	require.Len(t, infos2, 15)
	require.Equal(t, []int{10, 5}, batchSizes)

	// After 10m TTL expiry, cached limit resets to DefaultMaxAccountsBatch.
	now = now.Add(AdaptiveBatchLimitTTL + time.Second)
	require.Equal(t, DefaultMaxAccountsBatch, client.CachedBatchLimit(srv.URL))
}

func TestGetTransactionAlwaysPassesMaxSupportedVersion1(t *testing.T) {
	var seenVersion float64
	var seenEncoding string
	var seenCommitment string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Equal(t, "getTransaction", req.Method)
		var sig string
		require.NoError(t, json.Unmarshal(req.Params[0], &sig))
		var cfg map[string]any
		require.NoError(t, json.Unmarshal(req.Params[1], &cfg))
		seenVersion, _ = cfg["maxSupportedTransactionVersion"].(float64)
		seenEncoding, _ = cfg["encoding"].(string)
		seenCommitment, _ = cfg["commitment"].(string)

		if sig == "missing" {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"slot":      310000123,
				"blockTime": 1734500000,
				"meta": map[string]any{
					"err":          nil,
					"fee":          5000,
					"preBalances":  []uint64{100000, 0},
					"postBalances": []uint64{90000, 5000},
				},
				"transaction": map[string]any{
					"signatures": []string{sig},
					"message": map[string]any{
						"recentBlockhash": makeSolanaPubkey(99),
						"accountKeys": []map[string]any{
							{"pubkey": makeSolanaPubkey(1), "signer": true, "writable": true},
							{"pubkey": makeSolanaPubkey(2), "signer": false, "writable": true},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
	tx, err := client.GetTransaction(context.Background(), "SomeMixedCaseBase58Sig", "")
	require.NoError(t, err)
	require.NotNil(t, tx)
	require.Equal(t, float64(1), seenVersion, "MUST always pass maxSupportedTransactionVersion: 1")
	require.Equal(t, "jsonParsed", seenEncoding)
	require.Equal(t, "finalized", seenCommitment)
	require.Equal(t, uint64(310000123), tx.Slot)
	require.Equal(t, "SomeMixedCaseBase58Sig", tx.Transaction.Signatures[0])

	missing, err := client.GetTransaction(context.Background(), "missing", "finalized")
	require.NoError(t, err)
	require.Nil(t, missing)
}

func TestDeriveATAAndDecodeSPLTokenAmount(t *testing.T) {
	owner := makeSolanaPubkey(7)
	usdtATA, err := DeriveATA(owner, USDTMint)
	require.NoError(t, err)
	usdcATA, err := DeriveATA(owner, USDCMint)
	require.NoError(t, err)
	require.NotEqual(t, usdtATA, usdcATA)
	require.NotEqual(t, owner, usdtATA)

	// Re-deriving must be deterministic and exact Base58.
	again, err := DeriveATA(owner, USDTMint)
	require.NoError(t, err)
	require.Equal(t, usdtATA, again)

	// Invalid owner rejected.
	_, err = DeriveATA("not-a-pubkey", USDTMint)
	require.Error(t, err)

	// Wrong program owner rejected by DecodeSPLTokenAmount.
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, 55_000_000)
	dataJSON, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(buf), "base64"})
	amt, ok := DecodeSPLTokenAmount(&AccountInfo{
		Owner: solanago.SystemProgramID.String(),
		Data:  dataJSON,
	})
	require.False(t, ok)
	require.Zero(t, amt)

	// Valid TokenProgram owner with 8-byte dataSlice decoded accurately.
	amt, ok = DecodeSPLTokenAmount(&AccountInfo{
		Owner: solanago.TokenProgramID.String(),
		Data:  dataJSON,
	})
	require.True(t, ok)
	require.Equal(t, uint64(55_000_000), amt)

	// Full 165-byte SPL token account data also decoded accurately at offset 64..72.
	full := make([]byte, 165)
	binary.LittleEndian.PutUint64(full[64:72], 987_654_321)
	fullJSON, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(full), "base64"})
	amt, ok = DecodeSPLTokenAmount(&AccountInfo{
		Owner: solanago.TokenProgramID.String(),
		Data:  fullJSON,
	})
	require.True(t, ok)
	require.Equal(t, uint64(987_654_321), amt)
	_ = fmt.Sprintf("verified %s", usdtATA)
}

func TestGetTransactionRejectsMismatchedSignature(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID int `json:"id"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"slot": 310000125,
				"meta": map[string]any{"err": nil},
				"transaction": map[string]any{
					"signatures": []string{"DifferentSpoofedSignature"},
					"message":    map[string]any{"recentBlockhash": makeSolanaPubkey(99), "accountKeys": []any{}},
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
	tx, err := client.GetTransaction(context.Background(), "RequestedBase58Sig", "finalized")
	require.Error(t, err)
	require.Nil(t, tx)
}

func TestDecodeSPLTokenAccountForSweepDetectsFrozenState(t *testing.T) {
	// 45-byte slice covering [64..108] inclusive: [0:8] amount, [44] AccountState.
	sliceBuf := make([]byte, SPLTokenSweepSliceLength)
	binary.LittleEndian.PutUint64(sliceBuf[:8], 75_000_000)
	sliceBuf[SPLTokenStateOffset-SPLTokenSweepSliceOffset] = SPLTokenStateFrozen
	frozenJSON, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(sliceBuf), "base64"})

	amt, frozen, ok := DecodeSPLTokenAccountForSweep(&AccountInfo{Owner: TokenProgramID, Data: frozenJSON})
	require.True(t, ok)
	require.Equal(t, uint64(75_000_000), amt)
	require.True(t, frozen, "AccountState==2 at offset 108 must be flagged frozen")

	// Initialized state (1) is not frozen.
	sliceBuf[SPLTokenStateOffset-SPLTokenSweepSliceOffset] = 1
	initJSON, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(sliceBuf), "base64"})
	amt, frozen, ok = DecodeSPLTokenAccountForSweep(&AccountInfo{Owner: TokenProgramID, Data: initJSON})
	require.True(t, ok)
	require.Equal(t, uint64(75_000_000), amt)
	require.False(t, frozen)

	// Full 165-byte buffer also detects frozen byte at offset 108.
	full := make([]byte, 165)
	binary.LittleEndian.PutUint64(full[64:72], 12_345_678)
	full[108] = SPLTokenStateFrozen
	fullJSON, _ := json.Marshal([]string{base64.StdEncoding.EncodeToString(full), "base64"})
	amt, frozen, ok = DecodeSPLTokenAccountForSweep(&AccountInfo{Owner: TokenProgramID, Data: fullJSON})
	require.True(t, ok)
	require.Equal(t, uint64(12_345_678), amt)
	require.True(t, frozen)
}
