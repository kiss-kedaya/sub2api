//go:build unit

package sweeper

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	solanago "github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func sweepTestSolPubkey(seed byte) string {
	var b [32]byte
	for i := range b {
		b[i] = seed + byte(i*11+5)
	}
	if b[0] == 0 {
		b[0] = 3
	}
	return solanago.PublicKeyFromBytes(b[:]).String()
}

func sweepTestSolSig(seed byte) string {
	var b [64]byte
	for i := range b {
		b[i] = seed + byte(i*13+2)
	}
	return solanago.SignatureFromBytes(b[:]).String()
}

type fakeSolanaWallet struct {
	hotSolana string
	signedTx  string
	signedSig string
	signCalls atomic.Int32
	lastReq   SolanaSignRequest
	mu        sync.Mutex
}

func (f *fakeSolanaWallet) SignEVM(context.Context, EVMSignRequest) (string, error) {
	return "", nil
}

func (f *fakeSolanaWallet) HotAddresses(context.Context) (*HotAddress, error) {
	return &HotAddress{Index: 0, EVM: "0x1111111111111111111111111111111111111111", Solana: f.hotSolana}, nil
}

func (f *fakeSolanaWallet) SignSolanaSweep(_ context.Context, req SolanaSignRequest) (*SolanaSignResult, error) {
	f.signCalls.Add(1)
	f.mu.Lock()
	f.lastReq = req
	f.mu.Unlock()
	return &SolanaSignResult{
		SignedTxBase64: f.signedTx,
		Signature:      f.signedSig,
		FeePayer:       f.hotSolana,
		From:           sweepTestSolPubkey(1),
	}, nil
}

type staticSolBalanceReader struct {
	balances []AddressBalance
}

func (r *staticSolBalanceReader) UnsweptBalances(_ context.Context, _ string) ([]AddressBalance, error) {
	return r.balances, nil
}

func (r *staticSolBalanceReader) CurrentBalance(_ context.Context, chain, address, token string) (*AddressBalance, error) {
	for i := range r.balances {
		if r.balances[i].Chain == chain && r.balances[i].Address == address && r.balances[i].Token == token {
			cp := r.balances[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func TestSolanaSweeperPersistsBeforeBroadcastAndSweepsSPLUSDT(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")

	depAddr := sweepTestSolPubkey(1)
	destAddr := sweepTestSolPubkey(2)
	hotSol := sweepTestSolPubkey(3)
	txSig := sweepTestSolSig(7)
	rawB64 := base64.StdEncoding.EncodeToString([]byte("signed-solana-usdt-sweep-tx"))
	blockhash := sweepTestSolPubkey(9)
	srcATA, err := solrpc.DeriveATA(depAddr, solrpc.USDTMint)
	require.NoError(t, err)
	destATA, err := solrpc.DeriveATA(destAddr, solrpc.USDTMint)
	require.NoError(t, err)

	var sent atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		switch req.Method {
		case "getSlot":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(320_000_000)})
		case "getMultipleAccounts":
			var keys []string
			require.NoError(t, json.Unmarshal(req.Params[0], &keys))
			vals := make([]any, len(keys))
			for i, k := range keys {
				if k == srcATA {
					buf := make([]byte, 8)
					binary.LittleEndian.PutUint64(buf, 50_000_000) // exact 50 USDT -> closeSourceATA=true
					vals[i] = map[string]any{
						"lamports": 2039280,
						"owner":    solanago.TokenProgramID.String(),
						"data":     []string{base64.StdEncoding.EncodeToString(buf), "base64"},
					}
				} else if k == destATA {
					vals[i] = nil // dest ATA missing -> createDestATA=true
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": vals}})
		case "getBalance":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": uint64(100_000_000)}})
		case "getLatestBlockhash":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"value": map[string]any{"blockhash": blockhash, "lastValidBlockHeight": uint64(310_000_500)}},
			})
		case "sendTransaction":
			sent.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": txSig})
		case "getSignatureStatuses":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"value": []any{map[string]any{"slot": 320_000_005, "err": nil, "confirmationStatus": "finalized"}},
				},
			})
		}
	}))
	defer srv.Close()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Persist sweep_pending BEFORE sendTransaction, then promote to swept.
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WithArgs(int64(77), "sweep_pending", "", "1", "", "", "", "", "", false, "310000500", rawB64, txSig, int64(0)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WithArgs(int64(77), "swept", "", "1", "", "", "", "", "", false, "310000500", rawB64, txSig, int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	walletFake := &fakeSolanaWallet{hotSolana: hotSol, signedTx: rawB64, signedSig: txSig}
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	reader := &staticSolBalanceReader{
		balances: []AddressBalance{{
			Chain: "solana", Address: depAddr, DerivationIndex: 7,
			Token: solrpc.USDTMint, Raw: big.NewInt(50_000_000), Decimals: 6,
		}},
	}
	exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{
		HotWalletSolana: destAddr,
		Confirmations:   map[string]uint64{"solana": 1},
		MinPerAddress:   map[string]float64{"solana": 1},
	}, map[string]TokenSpec{
		tokenSpecKey("solana", solrpc.USDTMint): {Contract: solrpc.USDTMint, Decimals: 6, Native: false},
	}, reader, 0)

	job := &sweepJob{
		PlanEntry: PlanEntry{
			Chain: "solana", Address: depAddr, DerivationIndex: 7,
			Token: solrpc.USDTMint, RawAmount: big.NewInt(50_000_000), Decimals: 6,
		},
		ID: 77, Version: 1, Destination: destAddr, Status: "planned", Confirmations: 1,
	}

	out, err := exec.resumeSolana(context.Background(), pool, job)
	require.NoError(t, err)
	require.True(t, sent.Load())
	require.Equal(t, "swept", out.Status)
	require.Equal(t, txSig, out.SweepTxHash)
	require.Equal(t, int32(1), walletFake.signCalls.Load())
	require.True(t, walletFake.lastReq.CreateDestATA, "missing dest ATA should trigger CreateIdempotent")
	require.True(t, walletFake.lastReq.CloseSourceATA, "full balance sweep should close source ATA to reclaim rent")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSolanaSweeperCrashRecoveryNeverDoubleSigns(t *testing.T) {
	depAddr := sweepTestSolPubkey(11)
	destAddr := sweepTestSolPubkey(12)
	hotSol := sweepTestSolPubkey(13)
	txSig := sweepTestSolSig(14)
	rawB64 := base64.StdEncoding.EncodeToString([]byte("persisted-before-crash"))

	t.Run("resumes finalized sweep_pending to swept without re-signing or rebroadcasting", func(t *testing.T) {
		var sendCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "sendTransaction":
				sendCalls.Add(1)
			case "getSignatureStatuses":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": []any{map[string]any{"slot": 321_000_000, "err": nil, "confirmationStatus": "finalized"}}},
				})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(88), "swept", "", "1", "", "", "", "", "", false, "310000100", rawB64, txSig, int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		walletFake := &fakeSolanaWallet{hotSolana: hotSol}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{HotWalletSolana: destAddr}, nil, nil, 0)
		job := &sweepJob{
			PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: NativeToken, RawAmount: big.NewInt(1_000_000_000), Decimals: 9},
			ID:        88, Revision: 1, Version: 1, Destination: destAddr, Status: "sweep_pending",
			Confirmations: 1, SweepNonce: "310000100", SweepRaw: rawB64, SweepHash: txSig,
		}

		out, err := exec.resumeSolana(context.Background(), pool, job)
		require.NoError(t, err)
		require.Equal(t, "swept", out.Status)
		require.Zero(t, walletFake.signCalls.Load(), "must NEVER re-sign an already persisted sweep")
		require.Zero(t, sendCalls.Load(), "must NEVER rebroadcast an already finalized sweep")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("expires sweep_pending ONLY after getSignatureStatuses=nil AND getBlockHeight > lastValidBlockHeight", func(t *testing.T) {
		var statusChecks atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "getSignatureStatuses":
				statusChecks.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": []any{nil}},
				})
			case "getBlockHeight":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": uint64(310_000_101), // strictly > lastValidBlockHeight 310000100
				})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(89), "failed", "stale pending released: solana blockhash expired", "1", "", "", "", "", "", false, "310000100", rawB64, txSig, int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		walletFake := &fakeSolanaWallet{hotSolana: hotSol}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{HotWalletSolana: destAddr}, nil, nil, 0)
		job := &sweepJob{
			PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: NativeToken, RawAmount: big.NewInt(1_000_000_000), Decimals: 9},
			ID:        89, Revision: 1, Version: 1, Destination: destAddr, Status: "sweep_pending",
			Confirmations: 1, SweepNonce: "310000100", SweepRaw: rawB64, SweepHash: txSig,
		}

		out, err := exec.resumeSolana(context.Background(), pool, job)
		require.NoError(t, err)
		require.Equal(t, "failed", out.Status)
		require.Contains(t, out.Error, "solana blockhash expired")
		require.Equal(t, int32(2), statusChecks.Load(), "must re-verify signature status after proving block height passed")
		require.Zero(t, walletFake.signCalls.Load())
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
