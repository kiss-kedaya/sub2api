//go:build unit

package sweeper

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	solanago "github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
	sqlite "modernc.org/sqlite"
)

func sweepTestSolKeypair(seed byte) (solanago.PrivateKey, string) {
	var s [ed25519.SeedSize]byte
	for i := range s {
		s[i] = seed + byte(i*17+3)
	}
	priv := solanago.PrivateKey(ed25519.NewKeyFromSeed(s[:]))
	return priv, priv.PublicKey().String()
}

func sweepTestSolPubkey(seed byte) string {
	_, pub := sweepTestSolKeypair(seed)
	return pub
}

func buildRealSignedSolanaSweepTx(
	t *testing.T,
	hotPriv, depPriv solanago.PrivateKey,
	req SolanaSignRequest,
) (rawB64, sig string) {
	t.Helper()
	hotPub := hotPriv.PublicKey()
	depPub := depPriv.PublicKey()
	destPub := solanago.MustPublicKeyFromBase58(req.To)
	bh := solanago.MustHashFromBase58(req.RecentBlockhash)

	var ixs []solanago.Instruction
	if isNativeToken(req.Token) {
		data := make([]byte, 12)
		binary.LittleEndian.PutUint32(data[0:4], 2)
		binary.LittleEndian.PutUint64(data[4:12], req.Amount)
		ixs = append(ixs, solanago.NewInstruction(solanago.SystemProgramID, solanago.AccountMetaSlice{
			solanago.Meta(depPub).WRITE().SIGNER(),
			solanago.Meta(destPub).WRITE(),
		}, data))
	} else {
		mintPub := solanago.MustPublicKeyFromBase58(req.Token)
		srcATA, _, err := solanago.FindAssociatedTokenAddress(depPub, mintPub)
		require.NoError(t, err)
		destATA, _, err := solanago.FindAssociatedTokenAddress(destPub, mintPub)
		require.NoError(t, err)
		if req.CreateDestATA {
			ixs = append(ixs, solanago.NewInstruction(solanago.SPLAssociatedTokenAccountProgramID, solanago.AccountMetaSlice{
				solanago.Meta(hotPub).WRITE().SIGNER(),
				solanago.Meta(destATA).WRITE(),
				solanago.Meta(destPub),
				solanago.Meta(mintPub),
				solanago.Meta(solanago.SystemProgramID),
				solanago.Meta(solanago.TokenProgramID),
			}, []byte{1}))
		}
		data := make([]byte, 10)
		data[0] = 12
		binary.LittleEndian.PutUint64(data[1:9], req.Amount)
		data[9] = req.Decimals
		ixs = append(ixs, solanago.NewInstruction(solanago.TokenProgramID, solanago.AccountMetaSlice{
			solanago.Meta(srcATA).WRITE(),
			solanago.Meta(mintPub),
			solanago.Meta(destATA).WRITE(),
			solanago.Meta(depPub).SIGNER(),
		}, data))
		if req.CloseSourceATA {
			ixs = append(ixs, solanago.NewInstruction(solanago.TokenProgramID, solanago.AccountMetaSlice{
				solanago.Meta(srcATA).WRITE(),
				solanago.Meta(hotPub).WRITE(),
				solanago.Meta(depPub).SIGNER(),
			}, []byte{9}))
		}
	}

	tx, err := solanago.NewTransaction(ixs, bh, solanago.TransactionPayer(hotPub))
	require.NoError(t, err)
	sigs, err := tx.Sign(func(key solanago.PublicKey) *solanago.PrivateKey {
		switch key {
		case hotPub:
			k := hotPriv
			return &k
		case depPub:
			k := depPriv
			return &k
		default:
			return nil
		}
	})
	require.NoError(t, err)
	raw, err := tx.MarshalBinary()
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(raw), sigs[0].String()
}

type fakeSolanaWallet struct {
	t             *testing.T
	hotPriv       solanago.PrivateKey
	depPriv       solanago.PrivateKey
	destLock      string
	signCalls     atomic.Int32
	guardCalls    atomic.Int32
	guardErr      error
	lastReq       SolanaSignRequest
	lastSignedRaw string
	lastSignedSig string
	mu            sync.Mutex
}

func (f *fakeSolanaWallet) SignEVM(context.Context, EVMSignRequest) (string, error) {
	return "", nil
}

func (f *fakeSolanaWallet) HotAddresses(context.Context) (*HotAddress, error) {
	return &HotAddress{Index: 0, EVM: "0x1111111111111111111111111111111111111111", Solana: f.hotPriv.PublicKey().String()}, nil
}

func (f *fakeSolanaWallet) SolanaDestination() string {
	return f.destLock
}

func (f *fakeSolanaWallet) GuardSweepBroadcast(_ context.Context, send func() (string, error)) (string, error) {
	f.guardCalls.Add(1)
	if f.guardErr != nil {
		return "", f.guardErr
	}
	return send()
}

func (f *fakeSolanaWallet) SignSolanaSweep(_ context.Context, req SolanaSignRequest) (*SolanaSignResult, error) {
	f.signCalls.Add(1)
	rawB64, sig := buildRealSignedSolanaSweepTx(f.t, f.hotPriv, f.depPriv, req)
	f.mu.Lock()
	f.lastReq = req
	f.lastSignedRaw = rawB64
	f.lastSignedSig = sig
	f.mu.Unlock()
	return &SolanaSignResult{
		SignedTxBase64: rawB64,
		Signature:      sig,
		FeePayer:       f.hotPriv.PublicKey().String(),
		From:           f.depPriv.PublicKey().String(),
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

func encodeSPLSweepSlice(amount uint64, state byte) []string {
	buf := make([]byte, solrpc.SPLTokenSweepSliceLength)
	binary.LittleEndian.PutUint64(buf[:8], amount)
	buf[solrpc.SPLTokenStateOffset-solrpc.SPLTokenSweepSliceOffset] = state
	return []string{base64.StdEncoding.EncodeToString(buf), "base64"}
}

func TestSolanaSweeperPersistsBeforeBroadcastAndSweepsSPLUSDT(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")

	depPriv, depAddr := sweepTestSolKeypair(1)
	_, destAddr := sweepTestSolKeypair(2)
	hotPriv, _ := sweepTestSolKeypair(3)
	blockhash := sweepTestSolPubkey(9)
	srcATA, err := solrpc.DeriveATA(depAddr, solrpc.USDTMint)
	require.NoError(t, err)
	destATA, err := solrpc.DeriveATA(destAddr, solrpc.USDTMint)
	require.NoError(t, err)

	expectedRaw, expectedSig := buildRealSignedSolanaSweepTx(t, hotPriv, depPriv, SolanaSignRequest{
		Index: 7, Token: solrpc.USDTMint, Decimals: 6, To: destAddr,
		Amount: 50_000_000, RecentBlockhash: blockhash, CreateDestATA: true, CloseSourceATA: true,
	})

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
				switch k {
				case srcATA:
					vals[i] = map[string]any{
						"lamports": 2039280,
						"owner":    solanago.TokenProgramID.String(),
						"data":     encodeSPLSweepSlice(50_000_000, 1), // exact 50 USDT, initialized
					}
				case destATA:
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
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": expectedSig})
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
		WithArgs(int64(77), "sweep_pending", "", "1", "", "", "", "", "", false, "310000500", expectedRaw, expectedSig, int64(0)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WithArgs(int64(77), "swept", "", "1", "", "", "", "", "", false, "310000500", expectedRaw, expectedSig, int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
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

	var sweptAddr string
	exec.SetOnSolanaSwept(func(addr string) { sweptAddr = addr })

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
	require.Equal(t, int32(1), walletFake.guardCalls.Load(), "broadcast MUST run inside GuardSweepBroadcast")
	require.Equal(t, "swept", out.Status)
	require.Equal(t, expectedSig, out.SweepTxHash)
	require.Equal(t, depAddr, sweptAddr, "onSolanaSwept callback must fire to invalidate scanner snapshot")
	require.Equal(t, int32(1), walletFake.signCalls.Load())
	require.True(t, walletFake.lastReq.CreateDestATA, "missing dest ATA should trigger CreateIdempotent")
	require.True(t, walletFake.lastReq.CloseSourceATA, "full balance sweep should close source ATA to reclaim rent")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSolanaSweeperCrashRecoveryNeverDoubleSigns(t *testing.T) {
	depPriv, depAddr := sweepTestSolKeypair(11)
	_, destAddr := sweepTestSolKeypair(12)
	hotPriv, _ := sweepTestSolKeypair(13)
	blockhash := sweepTestSolPubkey(15)
	rawB64, txSig := buildRealSignedSolanaSweepTx(t, hotPriv, depPriv, SolanaSignRequest{
		Index: 1, Token: NativeToken, Decimals: 9, To: destAddr,
		Amount: 1_000_000_000, RecentBlockhash: blockhash,
	})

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

		walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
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

		walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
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

	t.Run("refuses replay of tampered persisted SweepRaw and marks manual_review without broadcasting", func(t *testing.T) {
		var sendCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "getSignatureStatuses":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{nil}}})
			case "getBlockHeight":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(310_000_050)})
			case "sendTransaction":
				sendCalls.Add(1)
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		tamperedRaw := base64.StdEncoding.EncodeToString([]byte("tampered-payload"))
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

		walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{HotWalletSolana: destAddr}, map[string]TokenSpec{
			tokenSpecKey("solana", NativeToken): {Contract: NativeToken, Decimals: 9, Native: true},
		}, nil, 0)
		job := &sweepJob{
			PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: NativeToken, RawAmount: big.NewInt(1_000_000_000), Decimals: 9},
			ID:        90, Revision: 1, Version: 1, Destination: destAddr, Status: "sweep_pending",
			Confirmations: 1, SweepNonce: "310000100", SweepRaw: tamperedRaw, SweepHash: txSig,
		}

		out, err := exec.resumeSolana(context.Background(), pool, job)
		require.Error(t, err)
		require.Equal(t, "manual_review", out.Status)
		require.Zero(t, sendCalls.Load(), "tampered bytes must NEVER be broadcast")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSolanaSweeperRentDustFrozenSPLAndPlannerNativeUSD(t *testing.T) {
	t.Run("native SOL rent-exempt dust trap adjusts unsigned amount to full liveLamports down to 0", func(t *testing.T) {
		depPriv, depAddr := sweepTestSolKeypair(21)
		_, destAddr := sweepTestSolKeypair(22)
		hotPriv, _ := sweepTestSolKeypair(23)
		blockhash := sweepTestSolPubkey(24)

		planned := uint64(1_000_000_000)
		live := uint64(1_000_500_000) // remainder 500,000 < 890,880 rent-exempt minimum!
		expectedRaw, expectedSig := buildRealSignedSolanaSweepTx(t, hotPriv, depPriv, SolanaSignRequest{
			Index: 4, Token: NativeToken, Decimals: 9, To: destAddr, Amount: live, RecentBlockhash: blockhash,
		})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "getBalance":
				var who string
				require.NoError(t, json.Unmarshal(req.Params[0], &who))
				bal := uint64(50_000_000) // hot wallet
				if who == depAddr {
					bal = live
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": bal}})
			case "getLatestBlockhash":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": map[string]any{"blockhash": blockhash, "lastValidBlockHeight": uint64(310_000_999)}},
				})
			case "sendTransaction":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": expectedSig})
			case "getSignatureStatuses":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": []any{map[string]any{"slot": 325_000_001, "err": nil, "confirmationStatus": "finalized"}}},
				})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// 1. CAS UPDATE persists adjusted full liveLamports (1.0005 SOL) before signing.
		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(91), amountString(new(big.Int).SetUint64(live), 9), "1000500000", int64(0)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// 2. Persist sweep_pending with revision=1.
		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(91), "sweep_pending", "", "1", "", "", "", "", "", false, "310000999", expectedRaw, expectedSig, int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// 3. Promote to swept with revision=2.
		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(91), "swept", "", "1", "", "", "", "", "", false, "310000999", expectedRaw, expectedSig, int64(2)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		reader := &staticSolBalanceReader{
			balances: []AddressBalance{{
				Chain: "solana", Address: depAddr, DerivationIndex: 4,
				Token: NativeToken, Raw: new(big.Int).SetUint64(planned), Decimals: 9,
			}},
		}
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{
			HotWalletSolana: destAddr,
			Confirmations:   map[string]uint64{"solana": 1},
			MinPerAddress:   map[string]float64{"solana": 5},
			NativePriceUSD:  func(context.Context, string) (float64, error) { return 150.0, nil },
		}, map[string]TokenSpec{
			tokenSpecKey("solana", NativeToken): {Contract: NativeToken, Decimals: 9, Native: true},
		}, reader, 0)

		job := &sweepJob{
			PlanEntry: PlanEntry{
				Chain: "solana", Address: depAddr, DerivationIndex: 4,
				Token: NativeToken, RawAmount: new(big.Int).SetUint64(planned), Decimals: 9,
			},
			ID: 91, Version: 1, Destination: destAddr, Status: "planned", Confirmations: 1,
		}
		out, err := exec.resumeSolana(context.Background(), pool, job)
		require.NoError(t, err)
		require.Equal(t, "swept", out.Status)
		require.Equal(t, live, walletFake.lastReq.Amount, "must sweep full liveLamports down to 0 to avoid rent trap")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("frozen SPL source ATA refused BEFORE signing or burning hot-wallet fees", func(t *testing.T) {
		depPriv, depAddr := sweepTestSolKeypair(31)
		_, destAddr := sweepTestSolKeypair(32)
		hotPriv, _ := sweepTestSolKeypair(33)
		srcATA, err := solrpc.DeriveATA(depAddr, solrpc.USDTMint)
		require.NoError(t, err)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Method == "getMultipleAccounts" {
				var keys []string
				require.NoError(t, json.Unmarshal(req.Params[0], &keys))
				vals := make([]any, len(keys))
				for i, k := range keys {
					if k == srcATA {
						vals[i] = map[string]any{
							"lamports": 2039280,
							"owner":    solanago.TokenProgramID.String(),
							"data":     encodeSPLSweepSlice(20_000_000, solrpc.SPLTokenStateFrozen),
						}
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": vals}})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

		walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{
			HotWalletSolana: destAddr,
			Confirmations:   map[string]uint64{"solana": 1},
			MinPerAddress:   map[string]float64{"solana": 1},
		}, map[string]TokenSpec{
			tokenSpecKey("solana", solrpc.USDTMint): {Contract: solrpc.USDTMint, Decimals: 6, Native: false},
		}, nil, 0)

		job := &sweepJob{
			PlanEntry: PlanEntry{
				Chain: "solana", Address: depAddr, DerivationIndex: 2,
				Token: solrpc.USDTMint, RawAmount: big.NewInt(20_000_000), Decimals: 6,
			},
			ID: 92, Version: 1, Destination: destAddr, Status: "planned", Confirmations: 1,
		}
		out, err := exec.resumeSolana(context.Background(), pool, job)
		require.Error(t, err)
		require.Contains(t, strings.ToLower(err.Error()), "frozen")
		require.Equal(t, "pending", out.Status)
		require.Zero(t, walletFake.signCalls.Load(), "frozen account must never invoke signer")
	})

	t.Run("Planner converts native SOL to USD and fails closed when price unavailable", func(t *testing.T) {
		depAddr := sweepTestSolPubkey(41)
		reader := &staticSolBalanceReader{
			balances: []AddressBalance{{
				Chain: "solana", Address: depAddr, DerivationIndex: 1,
				Token: NativeToken, Raw: big.NewInt(100_000_000), Decimals: 9, // 0.1 SOL
			}},
		}
		// At $150/SOL, 0.1 SOL = $15 >= $5 min and >= $10 global threshold!
		p := NewPlanner(nil, reader, Config{
			GlobalThreshold: 10,
			MinPerAddress:   map[string]float64{"solana": 5},
			NativePriceUSD:  func(context.Context, string) (float64, error) { return 150.0, nil },
		}, nil)
		plan, err := p.BuildPlan(context.Background())
		require.NoError(t, err)
		require.Len(t, plan.Entries, 1)
		require.InDelta(t, 15.0, plan.TotalUSD, 0.001)

		// When NativePriceUSD fails or is nil, native balance is skipped safely (fail closed).
		pFail := NewPlanner(nil, reader, Config{
			GlobalThreshold: 10,
			MinPerAddress:   map[string]float64{"solana": 5},
			NativePriceUSD:  func(context.Context, string) (float64, error) { return 0, errors.New("feed down") },
		}, nil)
		planFail, err := pFail.BuildPlan(context.Background())
		require.NoError(t, err)
		require.Empty(t, planFail.Entries)
		require.Zero(t, planFail.TotalUSD)
	})
}

func TestExecutorReconcileSolanaPendingAndExpired(t *testing.T) {
	depPriv, depAddr := sweepTestSolKeypair(51)
	_, destAddr := sweepTestSolKeypair(52)
	hotPriv, _ := sweepTestSolKeypair(53)
	blockhash := sweepTestSolPubkey(54)
	rawB64, txSig := buildRealSignedSolanaSweepTx(t, hotPriv, depPriv, SolanaSignRequest{
		Index: 1, Token: NativeToken, Decimals: 9, To: destAddr,
		Amount: 500_000_000, RecentBlockhash: blockhash,
	})

	t.Run("Reconcile confirms finalized Solana sweep_pending without calling eth_chainId", func(t *testing.T) {
		var sawEthChainID atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "eth_chainId":
				sawEthChainID.Store(true)
				w.WriteHeader(http.StatusBadRequest)
			case "getSlot":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(350_000_000)})
			case "getSignatureStatuses":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": []any{map[string]any{"slot": 350_000_000, "err": nil, "confirmationStatus": "finalized"}}},
				})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT id, chain, from_address`).WithArgs(int64(101)).WillReturnRows(
			sqlmock.NewRows([]string{
				"id", "chain", "from_address", "to_address", "token", "raw_amount",
				"decimals", "derivation_index", "status", "error", "job_version", "revision",
				"required_confirmations", "gas_payer", "gas_amount", "gas_nonce", "gas_raw_tx",
				"gas_tx_hash", "gas_confirmed", "sweep_nonce", "sweep_raw_tx", "sweep_tx_hash",
			}).AddRow(
				int64(101), "solana", depAddr, destAddr, NativeToken, "500000000",
				9, int64(1), "sweep_pending", "", 1, int64(1),
				int64(1), "", "", "", "",
				"", false, "350000050", rawB64, txSig,
			),
		)
		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(101), "swept", "", "1", "", "", "", "", "", false, "350000050", rawB64, txSig, int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}, Config{
			HotWalletSolana: destAddr,
			Confirmations:   map[string]uint64{"solana": 1},
		}, nil, nil, 0)

		res, err := exec.Reconcile(context.Background(), 101)
		require.NoError(t, err)
		require.False(t, sawEthChainID.Load(), "Solana reconcile MUST NEVER call EVM eth_chainId")
		require.Equal(t, ReconcileConfirmed, res.Action)
		require.Equal(t, "swept", res.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSolanaSweeperInvalidLastValidBlockHeight(t *testing.T) {
	depPriv, depAddr := sweepTestSolKeypair(41)
	_, destAddr := sweepTestSolKeypair(42)
	hotPriv, _ := sweepTestSolKeypair(43)
	blockhash := sweepTestSolPubkey(44)
	rawB64, txSig := buildRealSignedSolanaSweepTx(t, hotPriv, depPriv, SolanaSignRequest{
		Index: 1, Token: NativeToken, Decimals: 9, To: destAddr, Amount: 500_000_000, RecentBlockhash: blockhash,
	})

	t.Run("executeSolana rejects lastValidBlockHeight=0 before signing", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "getBalance":
				var who string
				require.NoError(t, json.Unmarshal(req.Params[0], &who))
				bal := uint64(50_000_000)
				if who == depAddr {
					bal = 1_000_000_000
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": bal}})
			case "getLatestBlockhash":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": map[string]any{"blockhash": blockhash, "lastValidBlockHeight": uint64(0)}},
				})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

		walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{
			HotWalletSolana: destAddr,
		}, map[string]TokenSpec{
			tokenSpecKey("solana", NativeToken): {Contract: NativeToken, Decimals: 9, Native: true},
		}, nil, 0)
		job := &sweepJob{
			PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: NativeToken, RawAmount: big.NewInt(500_000_000), Decimals: 9, DerivationIndex: 1},
			ID:        201, Revision: 1, Version: 1, Destination: destAddr, Status: "planned", Confirmations: 1,
		}

		out, err := exec.resumeSolana(context.Background(), pool, job)
		require.Error(t, err)
		require.Equal(t, "pending", out.Status)
		require.Zero(t, walletFake.signCalls.Load())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	for _, nonce := range []string{"0", "not-a-number"} {
		t.Run("settleSolanaSweep moves invalid sweep_nonce="+nonce+" to manual_review", func(t *testing.T) {
			var heightCalls, sendCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				switch req.Method {
				case "getSignatureStatuses":
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{nil}}})
				case "getBlockHeight":
					heightCalls.Add(1)
				case "sendTransaction":
					sendCalls.Add(1)
				}
			}))
			defer srv.Close()

			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

			walletFake := &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}
			pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
			exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, walletFake, Config{HotWalletSolana: destAddr}, nil, nil, 0)
			job := &sweepJob{
				PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: NativeToken, RawAmount: big.NewInt(500_000_000), Decimals: 9},
				ID:        202, Revision: 1, Version: 1, Destination: destAddr, Status: "sweep_pending",
				Confirmations: 1, SweepNonce: nonce, SweepRaw: rawB64, SweepHash: txSig,
			}

			out, err := exec.settleSolanaSweep(context.Background(), solrpc.NewClient(pool), job)
			require.Error(t, err)
			require.Equal(t, "manual_review", out.Status)
			require.NotEmpty(t, out.Error)
			require.Zero(t, heightCalls.Load())
			require.Zero(t, sendCalls.Load())
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run("reconcileSolanaSweep moves invalid sweep_nonce="+nonce+" to manual_review", func(t *testing.T) {
			var heightCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				switch req.Method {
				case "getSignatureStatuses":
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{nil}}})
				case "getBlockHeight":
					heightCalls.Add(1)
				}
			}))
			defer srv.Close()

			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

			pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
			exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}, Config{
				HotWalletSolana: destAddr,
				Confirmations:   map[string]uint64{"solana": 1},
			}, nil, nil, 0)
			job := &sweepJob{
				PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: NativeToken, RawAmount: big.NewInt(500_000_000), Decimals: 9},
				ID:        203, Revision: 1, Version: 1, Destination: destAddr, Status: "sweep_pending",
				Confirmations: 1, SweepNonce: nonce, SweepRaw: rawB64, SweepHash: txSig,
			}

			out := &ReconcileResult{JobID: job.ID, Chain: job.Chain, Status: job.Status}
			res, err := exec.reconcileSolanaSweep(context.Background(), pool, job, out)
			require.NoError(t, err)
			require.Equal(t, ReconcileObserved, res.Action)
			require.Equal(t, "manual_review", res.Status)
			require.Contains(t, res.Message, "lastValidBlockHeight")
			require.Zero(t, heightCalls.Load())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSolanaRevertedSweepCircuitBreakerAndExpiredBlockhash(t *testing.T) {
	registerSweeperSQLiteNowOnce.Do(func() {
		_ = sqlite.RegisterScalarFunction("NOW", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			return time.Now().UTC().Format(time.RFC3339Nano), nil
		})
	})

	newSolanaSweepSQLite := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		_, err = db.Exec(`CREATE TABLE sweep_records (
			id INTEGER PRIMARY KEY,
			chain TEXT NOT NULL,
			from_address TEXT NOT NULL,
			to_address TEXT NOT NULL DEFAULT '',
			token TEXT NOT NULL,
			amount TEXT NOT NULL DEFAULT '0',
			raw_amount TEXT NOT NULL DEFAULT '0',
			token_decimals INTEGER NOT NULL DEFAULT 6,
			derivation_index INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			job_version INTEGER NOT NULL DEFAULT 1,
			revision INTEGER NOT NULL DEFAULT 0,
			confirmations_required TEXT NOT NULL DEFAULT '1',
			gas_payer TEXT NOT NULL DEFAULT '',
			gas_amount TEXT NOT NULL DEFAULT '',
			gas_nonce TEXT NOT NULL DEFAULT '',
			gas_raw_tx TEXT NOT NULL DEFAULT '',
			gas_tx_hash TEXT NOT NULL DEFAULT '',
			gas_confirmed BOOLEAN NOT NULL DEFAULT 0,
			sweep_nonce TEXT NOT NULL DEFAULT '',
			sweep_raw_tx TEXT NOT NULL DEFAULT '',
			sweep_tx_hash TEXT NOT NULL DEFAULT '',
			updated_at TEXT
		)`)
		require.NoError(t, err)
		return db
	}

	insertSolJob := func(t *testing.T, db *sql.DB, id int64, depAddr, destAddr, token, rawB64, sig string) *sweepJob {
		t.Helper()
		_, err := db.Exec(`INSERT INTO sweep_records
			(id, chain, from_address, to_address, token, amount, raw_amount, token_decimals, derivation_index,
			 status, error, job_version, revision, confirmations_required, sweep_nonce, sweep_raw_tx, sweep_tx_hash)
			VALUES (?, 'solana', ?, ?, ?, '1', '1000000', 6, 1, 'sweep_pending', '', 1, 1, '1', '310000100', ?, ?)`,
			id, depAddr, destAddr, token, rawB64, sig)
		require.NoError(t, err)
		return &sweepJob{
			PlanEntry: PlanEntry{
				Chain: "solana", Address: depAddr, DerivationIndex: 1,
				Token: token, RawAmount: big.NewInt(1_000_000), Decimals: 6,
			},
			ID: id, Revision: 1, Version: 1, Destination: destAddr,
			Status: "sweep_pending", Confirmations: 1,
			SweepNonce: "310000100", SweepRaw: rawB64, SweepHash: sig,
		}
	}

	depPriv, depAddr := sweepTestSolKeypair(61)
	_, destAddr := sweepTestSolKeypair(62)
	hotPriv, _ := sweepTestSolKeypair(63)
	blockhash := sweepTestSolPubkey(64)
	rawB64, txSig := buildRealSignedSolanaSweepTx(t, hotPriv, depPriv, SolanaSignRequest{
		Index: 1, Token: solrpc.USDTMint, Decimals: 6, To: destAddr,
		Amount: 1_000_000, RecentBlockhash: blockhash,
	})

	t.Run("expired blockhashes do NOT increment revert count; 1st revert replans; 2nd consecutive revert pauses manual_review", func(t *testing.T) {
		db := newSolanaSweepSQLite(t)
		var mode atomic.Int32 // 0 = expired blockhash, 1 = on-chain revert, 2 = post-height recheck revert
		var statusCallCount atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "getSignatureStatuses":
				n := statusCallCount.Add(1)
				switch mode.Load() {
				case 0:
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{nil}}})
				case 1:
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{map[string]any{"slot": 321_000_000, "err": map[string]any{"InstructionError": []any{0, "Custom"}}, "confirmationStatus": "finalized"}}}})
				case 2:
					if n == 1 {
						_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{nil}}})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": []any{map[string]any{"slot": 321_000_001, "err": map[string]any{"InstructionError": []any{0, "Custom"}}, "confirmationStatus": "finalized"}}}})
					}
				}
			case "getBlockHeight":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(310_000_200)})
			}
		}))
		defer srv.Close()

		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}, Config{
			HotWalletSolana: destAddr,
			Confirmations:   map[string]uint64{"solana": 1},
		}, nil, nil, 0)
		solClient := solrpc.NewClient(pool)

		// Two expired blockhash jobs must release as failed without consuming the revert budget.
		mode.Store(0)
		for _, id := range []int64{1, 2} {
			expJob := insertSolJob(t, db, id, depAddr, destAddr, solrpc.USDTMint, rawB64, txSig)
			out, err := exec.settleSolanaSweep(context.Background(), solClient, expJob)
			require.NoError(t, err)
			require.Equal(t, "failed", out.Status)
			require.Contains(t, out.Error, "solana blockhash expired")
		}

		// 1st on-chain revert (after two expired blockhashes) MUST still release once for replan.
		mode.Store(1)
		rev1 := insertSolJob(t, db, 3, depAddr, destAddr, solrpc.USDTMint, rawB64, txSig)
		out1, err := exec.settleSolanaSweep(context.Background(), solClient, rev1)
		require.NoError(t, err)
		require.Equal(t, "failed", out1.Status)
		require.Contains(t, out1.Error, "reverted transfer released for replan")

		// 2nd consecutive on-chain revert via post-height recheck MUST pause in manual_review.
		statusCallCount.Store(0)
		mode.Store(2)
		rev2 := insertSolJob(t, db, 4, depAddr, destAddr, solrpc.USDTMint, rawB64, txSig)
		out2, err := exec.settleSolanaSweep(context.Background(), solClient, rev2)
		require.NoError(t, err)
		require.Equal(t, "manual_review", out2.Status)
		require.Contains(t, out2.Error, "paused after 2 consecutive reverted transfers")

		var dbStatus, dbErr string
		require.NoError(t, db.QueryRow(`SELECT status, error FROM sweep_records WHERE id=4`).Scan(&dbStatus, &dbErr))
		require.Equal(t, "manual_review", dbStatus)
		require.Contains(t, dbErr, "paused after 2 consecutive reverted transfers")
	})

	t.Run("observeSolanaSweep and reconcileSolanaSweep enforce consecutive-2-revert circuit breaker", func(t *testing.T) {
		db := newSolanaSweepSQLite(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Method == "getSignatureStatuses" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"value": []any{map[string]any{"slot": 321_000_000, "err": "AccountFrozen", "confirmationStatus": "finalized"}}},
				})
			}
		}))
		defer srv.Close()

		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		exec := NewExecutor(db, map[string]*rpc.Pool{"solana": pool}, &fakeSolanaWallet{t: t, hotPriv: hotPriv, depPriv: depPriv, destLock: destAddr}, Config{
			HotWalletSolana: destAddr,
			Confirmations:   map[string]uint64{"solana": 1},
		}, nil, nil, 0)
		solClient := solrpc.NewClient(pool)

		// 1st revert through observeSolanaSweep releases once for replan.
		obsJob := insertSolJob(t, db, 10, depAddr, destAddr, solrpc.USDTMint, rawB64, txSig)
		outObs, err := exec.observeSolanaSweep(context.Background(), solClient, obsJob)
		require.NoError(t, err)
		require.Equal(t, "failed", outObs.Status)
		require.Contains(t, outObs.Error, "reverted transfer released for replan")

		// 2nd consecutive revert through reconcileSolanaSweep pauses in manual_review.
		recJob := insertSolJob(t, db, 11, depAddr, destAddr, solrpc.USDTMint, rawB64, txSig)
		res := &ReconcileResult{JobID: recJob.ID, Chain: recJob.Chain, Status: recJob.Status}
		outRec, err := exec.reconcileSolanaSweep(context.Background(), pool, recJob, res)
		require.NoError(t, err)
		require.Equal(t, ReconcileObserved, outRec.Action)
		require.Equal(t, "manual_review", outRec.Status)
		require.Contains(t, outRec.Message, "paused after 2 consecutive reverted transfers")
	})

	t.Run("sets manual_review BEFORE invoking handleRevertedManualReview and fails closed if saveJob fails", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectExec(`UPDATE sweep_records SET`).
			WithArgs(int64(30), "manual_review", confirmedRevertedTransferError, "1", "", "", "", "", "", false, "310000100", rawB64, txSig, int64(1)).
			WillReturnError(errors.New("db write failed"))

		exec := NewExecutor(db, nil, nil, Config{HotWalletSolana: destAddr}, nil, nil, 0)
		job := &sweepJob{
			PlanEntry: PlanEntry{Chain: "solana", Address: depAddr, Token: solrpc.USDTMint, RawAmount: big.NewInt(1_000_000), Decimals: 6},
			ID:        30, Revision: 1, Version: 1, Destination: destAddr, Status: "sweep_pending",
			Confirmations: 1, SweepNonce: "310000100", SweepRaw: rawB64, SweepHash: txSig,
		}
		out, err := exec.handleSolanaRevertedSweep(context.Background(), job)
		require.Error(t, err)
		require.Equal(t, "pending", out.Status)
		require.Equal(t, "sweep_pending", job.Status, "failed saveJob must not leave mutated manual_review in memory")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
