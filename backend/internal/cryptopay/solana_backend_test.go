//go:build unit

package cryptopay

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/nativeprice"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	solanago "github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func backendTestSolPubkey(seed byte) string {
	var b [32]byte
	for i := range b {
		b[i] = seed + byte(i*9+5)
	}
	if b[0] == 0 {
		b[0] = 4
	}
	return solanago.PublicKeyFromBytes(b[:]).String()
}

func backendTestSolSig(seed byte) string {
	var b [64]byte
	for i := range b {
		b[i] = seed + byte(i*17+3)
	}
	return solanago.SignatureFromBytes(b[:]).String()
}

func TestNormalizeBase58PreservesCaseAndLowercasesEVM(t *testing.T) {
	solAddr := backendTestSolPubkey(1)
	solSig := backendTestSolSig(2)
	evmAddr := "0xAbCdEf0123456789aBcDeF0123456789AbCdEf01"
	evmHash := "0x" + strings.Repeat("Ab", 32)

	require.Equal(t, solAddr, NormalizeAddress(ChainSolana, " "+solAddr+" "))
	require.NotEqual(t, strings.ToLower(solAddr), NormalizeAddress(ChainSolana, solAddr))
	require.Equal(t, strings.ToLower(evmAddr), NormalizeAddress(ChainBSC, evmAddr))

	require.Equal(t, solSig, NormalizeTxHash(ChainSolana, " "+solSig+" "))
	require.Equal(t, strings.ToLower(evmHash), NormalizeTxHash(ChainBSC, evmHash))

	require.Equal(t, solrpc.USDTMint, NormalizeToken(ChainSolana, solrpc.USDTMint))
	require.Equal(t, scanner.NativeToken, NormalizeToken(ChainSolana, "NATIVE"))
	require.Equal(t, "0x55d398326f99059ff775485246999027b3197955", NormalizeToken(ChainBSC, "0x55D398326f99059fF775485246999027B3197955"))

	// OrderIdentity preserves Base58 signature case sensitivity (distinct case != same order).
	codeA, tradeA := ledger.OrderIdentity(ChainSolana, solSig, 10)
	codeB, tradeB := ledger.OrderIdentity(ChainSolana, strings.ToLower(solSig), 10)
	require.NotEqual(t, codeA, codeB)
	require.NotEqual(t, tradeA, tradeB)
	require.LessOrEqual(t, len(codeA), 32)
	require.LessOrEqual(t, len(tradeA), 64)
}

func TestSolanaConfigTokensPriceFeedAndDepositInfo(t *testing.T) {
	sym, ok := nativeprice.SymbolForChain(ChainSolana)
	require.True(t, ok)
	require.Equal(t, "SOLUSDT", sym)

	cfg, err := NormalizeConfig(CryptoConfig{
		Enabled:             true,
		Chains:              []string{ChainBSC, ChainSolana},
		RPC:                 map[string]string{ChainSolana: "https://api.mainnet-beta.solana.com"},
		ScanIntervalByChain: map[string]int{ChainSolana: 5},
		HotWalletSolana:     backendTestSolPubkey(10),
	})
	require.NoError(t, err)
	require.Equal(t, []string{ChainBSC, ChainSolana}, cfg.EffectiveScanChains())
	require.Equal(t, 1, cfg.Confirmations[ChainSolana])
	require.Equal(t, float64(1), cfg.SweepMinPerAddress[ChainSolana])
	require.Equal(t, 5, cfg.ScanIntervalByChain[ChainSolana])

	// BuildDepositInfo exposes Solana ONLY when RPC is configured.
	solAddr := backendTestSolPubkey(11)
	evmAddr := "0x1111111111111111111111111111111111111111"
	assigned := map[string]string{addresses.FamilyEVM: evmAddr, addresses.FamilySolana: solAddr}

	infoWithRPC := buildDepositInfo(cfg, assigned)
	require.Len(t, infoWithRPC.Chains, 2)
	require.Equal(t, ChainSolana, infoWithRPC.Chains[1].Chain)
	require.Equal(t, solAddr, infoWithRPC.Chains[1].Address)
	require.Equal(t, []string{"SOL", "USDT", "USDC"}, infoWithRPC.Chains[1].Tokens)
	require.True(t, infoWithRPC.Chains[1].Assets[0].Native)
	require.True(t, infoWithRPC.Chains[1].Assets[0].MarketPriced)

	cfgNoRPC := cfg
	cfgNoRPC.RPC = map[string]string{}
	infoWithoutRPC := buildDepositInfo(cfgNoRPC, assigned)
	require.Len(t, infoWithoutRPC.Chains, 1)
	require.Equal(t, ChainBSC, infoWithoutRPC.Chains[0].Chain)
}

func TestChainMonitorProbesSolanaViaGetSlot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Equal(t, "getSlot", req.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(322_445_566)})
	}))
	defer srv.Close()

	mon := &chainMonitor{
		newPool: func(endpoint string) *rpc.Pool {
			return rpc.NewPoolWithHTTPClient(endpoint, srv.Client())
		},
	}
	probe := mon.probeNodeForChain(ChainSolana, srv.URL, 0)
	require.True(t, probe.Answered)
	require.True(t, probe.HasHead)
	require.Equal(t, uint64(322_445_566), probe.Head)
	require.Empty(t, probe.ErrorKind)
}

func TestVerifyUserDepositTxSolanaValidInvalidAndIDOR(t *testing.T) {
	userAAddr := backendTestSolPubkey(21)
	userBAddr := backendTestSolPubkey(22)
	extSender := backendTestSolPubkey(23)
	ataA, err := solrpc.DeriveATA(userAAddr, solrpc.USDTMint)
	require.NoError(t, err)
	txSig := backendTestSolSig(24)
	blockhash := backendTestSolPubkey(25)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		switch req.Method {
		case "getSlot":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(325_000_010)})
		case "getTransaction":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"slot":      325_000_005,
					"blockTime": 1734510000,
					"meta": map[string]any{
						"err":          nil,
						"preBalances":  []uint64{10_000_000, 0, 0},
						"postBalances": []uint64{9_995_000, 0, 0},
						"preTokenBalances": []map[string]any{
							{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "40000000", "decimals": 6}},
						},
						"postTokenBalances": []map[string]any{
							{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "20000000", "decimals": 6}},
							{"accountIndex": 2, "mint": solrpc.USDTMint, "owner": userAAddr, "uiTokenAmount": map[string]any{"amount": "20000000", "decimals": 6}},
						},
					},
					"transaction": map[string]any{
						"signatures": []string{txSig},
						"message": map[string]any{
							"recentBlockhash": blockhash,
							"accountKeys": []map[string]any{
								{"pubkey": extSender, "signer": true},
								{"pubkey": backendTestSolPubkey(81), "signer": false},
								{"pubkey": ataA, "signer": false},
							},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.Chains = []string{ChainBSC, ChainSolana}
	cfg.Confirmations[ChainSolana] = 1
	cfg.RPC[ChainSolana] = srv.URL

	byUser := map[int64][]addresses.Assignment{
		10: {{ID: 1, UserID: 10, Family: addresses.FamilySolana, Address: userAAddr, Status: "active"}},
		20: {{ID: 2, UserID: 20, Family: addresses.FamilySolana, Address: userBAddr, Status: "active"}},
	}

	t.Run("invalid Base58 signatures rejected before rate limit or DB", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, byUser, cfg)
		for _, bad := range []string{
			"",
			"0x" + strings.Repeat("ab", 32),
			"short-sig",
			strings.ToLower(txSig), // lowercased Base58 is not a canonical valid 64-byte sig
		} {
			_, verifyErr := s.VerifyUserDepositTx(context.Background(), 10, UserDepositTxVerifyRequest{
				Chain:  ChainSolana,
				TxHash: bad,
			})
			require.ErrorIs(t, verifyErr, ErrUserTxVerifyInvalidTxHash, "sig=%q", bad)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("valid finalized SPL USDT tx credits owner with exact Base58 case preserved", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, byUser, cfg)
		s.pools[ChainSolana] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.now = func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) }

		expectSecurityUnlocked(mock)
		// Pre-check DB rows (empty).
		mock.ExpectQuery(`SELECT d\.log_index, d\.token`).
			WithArgs(ChainSolana, txSig, int64(10), userAAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		// Update confirmations preserves exact Base58 txSig!
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations = \$1`).
			WithArgs(int64(1), ChainSolana, txSig, 21, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Read-back returns credited row.
		mock.ExpectQuery(`SELECT d\.log_index, d\.token`).
			WithArgs(ChainSolana, txSig, int64(10), userAAddr, 21).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				21, solrpc.USDTMint, "20", "credited", "", int64(1), false, nil, 134.0,
				int64(325_000_005), blockhash, int64(5001), extSender, userAAddr,
			))

		res, verifyErr := s.VerifyUserDepositTx(context.Background(), 10, UserDepositTxVerifyRequest{
			Chain:  ChainSolana,
			TxHash: txSig,
		})
		require.NoError(t, verifyErr)
		require.Equal(t, UserTxVerifyStatusCredited, res.Status)
		require.Equal(t, txSig, res.TxHash)
		require.Equal(t, "USDT", res.Token)
		require.Equal(t, "20", res.Amount)
		require.Equal(t, 1, proc.processCalls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("IDOR guard: another user querying user A's valid Solana tx receives neutral not_found_yet", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, byUser, cfg)
		s.pools[ChainSolana] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`SELECT d\.log_index, d\.token`).
			WithArgs(ChainSolana, txSig, int64(20), userBAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))

		res, verifyErr := s.VerifyUserDepositTx(context.Background(), 20, UserDepositTxVerifyRequest{
			Chain:  ChainSolana,
			TxHash: txSig,
		})
		require.NoError(t, verifyErr)
		require.Equal(t, UserTxVerifyStatusNotFoundYet, res.Status)
		require.Zero(t, proc.processCalls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("verify-tx checks Solana outflows and fails closed when security locks", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, byUser, cfg)
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		var seenOutflows []scanner.SolanaOutflow
		s.userVerify.solanaOutflowCheck = func(_ context.Context, out scanner.SolanaOutflow) error {
			seenOutflows = append(seenOutflows, out)
			return wallet.ErrSecurityLocked
		}
		s.userVerify.fetchVerifiedTx = func(context.Context, string, scanner.ChainConfig, string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 325_000_010,
				blockHash:   blockhash,
				head:        325_000_011,
				final:       true,
				transfers: []scanner.Transfer{{
					Chain: ChainSolana, TxHash: txSig, LogIndex: 21,
					From: extSender, To: userAAddr, Token: solrpc.USDTMint,
					Amount: big.NewInt(20_000_000), BlockNumber: 325_000_010, BlockHash: blockhash,
				}},
				solanaOutflows: []scanner.SolanaOutflow{
					// External sender outflow must NOT trigger our wallet outflow guard.
					{
						Signature: txSig, From: extSender, To: userAAddr,
						Token: solrpc.USDTMint, Amount: big.NewInt(20_000_000), Slot: 325_000_010,
					},
					// Watched deposit address outflow MUST invoke outflow guard and lock!
					{
						Signature: txSig, From: userAAddr, To: backendTestSolPubkey(92),
						Token: solrpc.USDTMint, Amount: big.NewInt(5_000_000), Slot: 325_000_010,
					},
				},
			}, nil
		}

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`SELECT d\.log_index, d\.token`).
			WithArgs(ChainSolana, txSig, int64(10), userAAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))

		_, verifyErr := s.VerifyUserDepositTx(context.Background(), 10, UserDepositTxVerifyRequest{
			Chain:  ChainSolana,
			TxHash: txSig,
		})
		require.ErrorIs(t, verifyErr, ErrUserTxVerifySecurityLocked)
		require.Len(t, seenOutflows, 1, "must invoke outflow guard only for watched deposit address")
		require.Equal(t, userAAddr, seenOutflows[0].From)
		require.Zero(t, proc.processCalls)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestOwnSolanaWalletAddressesStrictCachesAndFailsClosed(t *testing.T) {
	hotCfg := backendTestSolPubkey(85)
	gasPub := backendTestSolPubkey(86)

	// Cached hotResolver returns HotWalletSolana + cached gas pubkey without querying DB/wallet.
	s := &Service{
		config: CryptoConfig{HotWalletSolana: hotCfg},
		wallet: wallet.New(nil),
	}
	s.hotResolver = &hotAddressResolver{svc: s, solanaValue: gasPub}
	got, err := s.ownSolanaWalletAddressesStrict(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{hotCfg, gasPub}, got)

	// When hotResolver is uncached and wallet fails to resolve Solana address,
	// ownSolanaWalletAddressesStrict MUST fail closed (non-nil error).
	s.hotResolver.reset()
	_, err = s.ownSolanaWalletAddressesStrict(context.Background())
	require.Error(t, err)
}

func TestHandleSolanaOutflowNeverTrustsSweepRecordsAndDisablesChannel(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Even if sweep_records had a matching row, handleSolanaOutflow MUST NOT query
	// sweep_records (sqlmock will fail immediately if any sweep_records query runs!).
	w := wallet.New(db)
	s := &Service{db: db, wallet: w}
	outflow := scanner.SolanaOutflow{
		Signature: backendTestSolSig(88),
		From:      backendTestSolPubkey(89),
		To:        backendTestSolPubkey(90),
		Token:     solrpc.USDTMint,
		Amount:    big.NewInt(10_000_000),
		Slot:      350_000_001,
	}
	err = s.handleSolanaOutflow(context.Background(), outflow)
	require.ErrorIs(t, err, wallet.ErrSecurityLocked)
	require.NoError(t, mock.ExpectationsWereMet())
}
