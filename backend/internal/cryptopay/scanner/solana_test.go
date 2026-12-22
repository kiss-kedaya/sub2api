//go:build unit

package scanner

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	solanago "github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"
)

func testSolPubkey(seed byte) string {
	var b [32]byte
	for i := range b {
		b[i] = seed + byte(i*3+1)
	}
	if b[0] == 0 {
		b[0] = 1
	}
	return solanago.PublicKeyFromBytes(b[:]).String()
}

func testSolSig(seed byte) string {
	var b [64]byte
	for i := range b {
		b[i] = seed + byte(i*5+7)
	}
	return solanago.SignatureFromBytes(b[:]).String()
}

func TestParseSolanaTransactionSPLBatchAndNativeExclusions(t *testing.T) {
	sender := testSolPubkey(1)
	userA := testSolPubkey(2)
	userB := testSolPubkey(3)
	hotWallet := testSolPubkey(4)
	ataA, err := solrpc.DeriveATA(userA, solrpc.USDTMint)
	require.NoError(t, err)
	ataB, err := solrpc.DeriveATA(userB, solrpc.USDCMint)
	require.NoError(t, err)
	blockhash := testSolPubkey(99)
	sig := testSolSig(11)
	bt := int64(1734500100)
	watchedMints := map[string]int{solrpc.USDTMint: 6, solrpc.USDCMint: 6}
	ownWallets := map[string]struct{}{hotWallet: {}}

	t.Run("SPL batch payout to two users preserves Base58 case and assigns distinct deterministic log indices", func(t *testing.T) {
		tx := &solrpc.TransactionResult{
			Slot:      310_000_001,
			BlockTime: &bt,
			Meta: &solrpc.TransactionMeta{
				Err:          nil,
				PreBalances:  []uint64{10_000_000, 0, 0, 0},
				PostBalances: []uint64{9_995_000, 0, 0, 0},
				PreTokenBalances: []solrpc.TokenBalance{
					{AccountIndex: 1, Mint: solrpc.USDTMint, Owner: sender, UITokenAmount: solrpc.UITokenAmount{Amount: "50000000", Decimals: 6}},
					{AccountIndex: 2, Mint: solrpc.USDCMint, Owner: sender, UITokenAmount: solrpc.UITokenAmount{Amount: "30000000", Decimals: 6}},
				},
				PostTokenBalances: []solrpc.TokenBalance{
					{AccountIndex: 1, Mint: solrpc.USDTMint, Owner: sender, UITokenAmount: solrpc.UITokenAmount{Amount: "35000000", Decimals: 6}},
					{AccountIndex: 2, Mint: solrpc.USDCMint, Owner: sender, UITokenAmount: solrpc.UITokenAmount{Amount: "20000000", Decimals: 6}},
					// Newly created ATAs absent from preTokenBalances:
					{AccountIndex: 3, Mint: solrpc.USDTMint, Owner: userA, UITokenAmount: solrpc.UITokenAmount{Amount: "15000000", Decimals: 6}},
					{AccountIndex: 4, Mint: solrpc.USDCMint, Owner: userB, UITokenAmount: solrpc.UITokenAmount{Amount: "10000000", Decimals: 6}},
				},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true, Writable: true},
						{Pubkey: testSolPubkey(20)},
						{Pubkey: testSolPubkey(21)},
						{Pubkey: ataA},
						{Pubkey: ataB},
					},
				},
			},
		}

		deposits, outflows := ParseSolanaTransaction(tx, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}, userB: {}})
		require.Empty(t, outflows)
		require.Len(t, deposits, 2)

		require.Equal(t, "solana", deposits[0].Chain)
		require.Equal(t, sig, deposits[0].TxHash, "Base58 signature case must never be altered")
		require.Equal(t, userA, deposits[0].To)
		require.Equal(t, sender, deposits[0].From)
		require.Equal(t, solrpc.USDTMint, deposits[0].Token)
		require.Equal(t, big.NewInt(15_000_000), deposits[0].Amount)
		require.Equal(t, 31, deposits[0].LogIndex)

		require.Equal(t, userB, deposits[1].To)
		require.Equal(t, solrpc.USDCMint, deposits[1].Token)
		require.Equal(t, big.NewInt(10_000_000), deposits[1].Amount)
		require.Equal(t, 41, deposits[1].LogIndex)
		require.NotEqual(t, deposits[0].LogIndex, deposits[1].LogIndex)
	})

	t.Run("failed tx with meta.err is strictly ignored", func(t *testing.T) {
		tx := &solrpc.TransactionResult{
			Slot: 310_000_002,
			Meta: &solrpc.TransactionMeta{
				Err:          map[string]any{"InstructionError": []any{0, "Custom"}},
				PreBalances:  []uint64{10_000_000, 0},
				PostBalances: []uint64{5_000_000, 5_000_000},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true},
						{Pubkey: userA, Signer: false},
					},
				},
			},
		}
		deps, outs := ParseSolanaTransaction(tx, sig, watchedMints, true, ownWallets, nil)
		require.Empty(t, deps)
		require.Empty(t, outs)
	})

	t.Run("native SOL deposit credited for external sender, excluded for hot wallet / signer / closeAccount rent reclaim", func(t *testing.T) {
		// 1) Valid external SOL deposit.
		validSOL := &solrpc.TransactionResult{
			Slot:      310_000_003,
			BlockTime: &bt,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{5_000_000_000, 0},
				PostBalances: []uint64{3_999_995_000, 1_000_000_000},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true, Writable: true},
						{Pubkey: userA, Signer: false, Writable: true},
					},
				},
			},
		}
		deps, outs := ParseSolanaTransaction(validSOL, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, outs)
		require.Len(t, deps, 1)
		require.Equal(t, NativeToken, deps[0].Token)
		require.Equal(t, big.NewInt(1_000_000_000), deps[0].Amount)
		require.Equal(t, 10, deps[0].LogIndex)

		// 2) Hot wallet fee-payer top-up MUST be excluded.
		hotTopUp := &solrpc.TransactionResult{
			Slot: 310_000_004,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{5_000_000_000, 0},
				PostBalances: []uint64{4_989_995_000, 10_000_000},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: hotWallet, Signer: true, Writable: true},
						{Pubkey: userA, Signer: false, Writable: true},
					},
				},
			},
		}
		deps, _ = ParseSolanaTransaction(hotTopUp, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, deps, "hot wallet SOL top-up must never credit user")

		// 3) ATA closeAccount rent reclaim to deposit address MUST be excluded.
		rentReclaim := &solrpc.TransactionResult{
			Slot: 310_000_005,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{5_000_000, 0, 2_039_280},
				PostBalances: []uint64{4_995_000, 2_039_280, 0},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true},
						{Pubkey: userA, Signer: false},
						{Pubkey: ataA, Signer: false},
					},
					Instructions: []solrpc.ParsedInstruction{
						{
							Program: "spl-token",
							Parsed:  json.RawMessage(`{"type":"closeAccount","info":{"account":"` + ataA + `","destination":"` + userA + `","owner":"` + userA + `"}}`),
						},
					},
				},
			},
		}
		deps, _ = ParseSolanaTransaction(rentReclaim, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, deps, "closeAccount rent reclaim must never credit user")

		// 4) Deposit address as signer (sweep / outbound tx) MUST be excluded from SOL credit AND emits outflow if balance decreased.
		sweepOut := &solrpc.TransactionResult{
			Slot: 310_000_006,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{5_000_000, 1_000_000_000, 0},
				PostBalances: []uint64{4_990_000, 0, 1_000_000_000},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: hotWallet, Signer: true},
						{Pubkey: userA, Signer: true},
						{Pubkey: testSolPubkey(88), Signer: false},
					},
				},
			},
		}
		deps, outs = ParseSolanaTransaction(sweepOut, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, deps)
		require.Len(t, outs, 1)
		require.Equal(t, userA, outs[0].From)
		require.Equal(t, NativeToken, outs[0].Token)
		require.Equal(t, big.NewInt(1_000_000_000), outs[0].Amount)
	})
}

type recordingDepositHandler struct {
	mu       sync.Mutex
	credited []Transfer
}

func (h *recordingDepositHandler) Process(_ context.Context, t Transfer, _ int) (bool, error) {
	h.mu.Lock()
	h.credited = append(h.credited, t)
	h.mu.Unlock()
	return true, nil
}

func (h *recordingDepositHandler) ProcessPending(_ context.Context, _ Transfer, _ int) error {
	return nil
}

func TestSolanaWorkerTwoTierHotPollAndCursorSave(t *testing.T) {
	userAddr := testSolPubkey(42)
	extSender := testSolPubkey(43)
	usdtATA, err := solrpc.DeriveATA(userAddr, solrpc.USDTMint)
	require.NoError(t, err)
	usdcATA, err := solrpc.DeriveATA(userAddr, solrpc.USDCMint)
	require.NoError(t, err)
	txSig := testSolSig(55)
	blockhash := testSolPubkey(77)

	var sigQueriedTargets []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		switch req.Method {
		case "getSlot":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(320_000_100)})
		case "getMultipleAccounts":
			var keys []string
			require.NoError(t, json.Unmarshal(req.Params[0], &keys))
			vals := make([]any, len(keys))
			for i, k := range keys {
				switch k {
				case userAddr:
					vals[i] = map[string]any{"lamports": 0, "owner": solanago.SystemProgramID.String(), "data": []string{"", "base64"}}
				case usdtATA:
					buf := make([]byte, 8)
					binary.LittleEndian.PutUint64(buf, 25_000_000) // 25 USDT
					vals[i] = map[string]any{
						"lamports": 2039280,
						"owner":    solanago.TokenProgramID.String(),
						"data":     []string{base64.StdEncoding.EncodeToString(buf), "base64"},
					}
				case usdcATA:
					vals[i] = nil
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": vals}})
		case "getSignaturesForAddress":
			var target string
			require.NoError(t, json.Unmarshal(req.Params[0], &target))
			mu.Lock()
			sigQueriedTargets = append(sigQueriedTargets, target)
			mu.Unlock()
			if target == usdtATA {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": []map[string]any{
						{"signature": txSig, "slot": 320_000_099, "err": nil, "confirmationStatus": "finalized"},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []any{}})
		case "getTransaction":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"slot": 320_000_099,
					"meta": map[string]any{
						"err":          nil,
						"preBalances":  []uint64{10_000_000, 0},
						"postBalances": []uint64{9_995_000, 0},
						"preTokenBalances": []map[string]any{
							{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "100000000", "decimals": 6}},
						},
						"postTokenBalances": []map[string]any{
							{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "75000000", "decimals": 6}},
							{"accountIndex": 2, "mint": solrpc.USDTMint, "owner": userAddr, "uiTokenAmount": map[string]any{"amount": "25000000", "decimals": 6}},
						},
					},
					"transaction": map[string]any{
						"signatures": []string{txSig},
						"message": map[string]any{
							"recentBlockhash": blockhash,
							"accountKeys": []map[string]any{
								{"pubkey": extSender, "signer": true},
								{"pubkey": testSolPubkey(80), "signer": false},
								{"pubkey": usdtATA, "signer": false},
							},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Query for DB hot addresses returns empty; cursor save persists finalized slot 320_000_100.
	mock.ExpectQuery(`SELECT addr, MAX\(sweep_at\) FROM`).WillReturnRows(sqlmock.NewRows([]string{"addr", "max"}))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("solana", uint64(320_000_100)).
		WillReturnResult(sqlmock.NewResult(1, 1))

	handler := &recordingDepositHandler{}
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	worker := NewSolanaWorker(db, pool, NewCursorStore(db), handler, nil, 5*time.Second)
	worker.MarkHot(userAddr)

	var obs []DepositScanObservation
	worker.SetDepositScanObserver(func(o DepositScanObservation) {
		obs = append(obs, o)
	})

	require.NoError(t, worker.RunHotPass(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	// Observation must report CursorBefore (0) < Cursor (320_000_100) so status never sticks at "unknown".
	require.Len(t, obs, 1)
	require.Equal(t, uint64(0), obs[0].CursorBefore)
	require.Equal(t, uint64(320_000_100), obs[0].Cursor)

	// Verified owner + USDT ATA + USDC ATA were all queried!
	require.ElementsMatch(t, []string{userAddr, usdtATA, usdcATA}, sigQueriedTargets)

	// Verified deposit was credited with exact Base58 signature & mint & recipient!
	require.Len(t, handler.credited, 1)
	dep := handler.credited[0]
	require.Equal(t, "solana", dep.Chain)
	require.Equal(t, txSig, dep.TxHash)
	require.Equal(t, userAddr, dep.To)
	require.Equal(t, solrpc.USDTMint, dep.Token)
	require.Equal(t, big.NewInt(25_000_000), dep.Amount)
	require.Equal(t, uint64(320_000_099), dep.BlockNumber)
}

func TestSolanaParserAuditInvariants(t *testing.T) {
	sender := testSolPubkey(61)
	userA := testSolPubkey(62)
	nonATA := testSolPubkey(63)
	hotWallet := testSolPubkey(64)
	extWSOLAcct := testSolPubkey(65)
	ataA, err := solrpc.DeriveATA(userA, solrpc.USDTMint)
	require.NoError(t, err)
	blockhash := testSolPubkey(66)
	sig := testSolSig(67)
	watchedMints := map[string]int{solrpc.USDTMint: 6, solrpc.USDCMint: 6}
	ownWallets := map[string]struct{}{hotWallet: {}}

	t.Run("rejects non-ATA SPL token account and non-TokenProgram balances", func(t *testing.T) {
		tx := &solrpc.TransactionResult{
			Slot: 330_000_001,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{10_000_000, 0, 0, 0},
				PostBalances: []uint64{9_995_000, 0, 0, 0},
				PreTokenBalances: []solrpc.TokenBalance{
					{AccountIndex: 1, Mint: solrpc.USDTMint, Owner: sender, UITokenAmount: solrpc.UITokenAmount{Amount: "50000000", Decimals: 6}},
				},
				PostTokenBalances: []solrpc.TokenBalance{
					{AccountIndex: 1, Mint: solrpc.USDTMint, Owner: sender, UITokenAmount: solrpc.UITokenAmount{Amount: "20000000", Decimals: 6}},
					// Auxiliary non-ATA owned by userA -> MUST NOT credit (unsweepable)!
					{AccountIndex: 2, Mint: solrpc.USDTMint, Owner: userA, ProgramID: solrpc.TokenProgramID, UITokenAmount: solrpc.UITokenAmount{Amount: "15000000", Decimals: 6}},
					// Wrong token program (Token-2022) even at ATA -> MUST NOT credit!
					{AccountIndex: 3, Mint: solrpc.USDTMint, Owner: userA, ProgramID: "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb", UITokenAmount: solrpc.UITokenAmount{Amount: "15000000", Decimals: 6}},
				},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true},
						{Pubkey: testSolPubkey(68)},
						{Pubkey: nonATA},
						{Pubkey: ataA},
					},
				},
			},
		}
		deps, outs := ParseSolanaTransaction(tx, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, deps)
		require.Empty(t, outs)
	})

	t.Run("credits legitimate external wSOL unwrap closeAccount to deposit address", func(t *testing.T) {
		tx := &solrpc.TransactionResult{
			Slot: 330_000_002,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{5_000_000, 0, 500_000_000},
				PostBalances: []uint64{4_995_000, 500_000_000, 0},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{sig},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true},
						{Pubkey: userA, Signer: false},
						{Pubkey: extWSOLAcct, Signer: false},
					},
					Instructions: []solrpc.ParsedInstruction{
						{
							Program: "spl-token",
							Parsed:  json.RawMessage(`{"type":"closeAccount","info":{"account":"` + extWSOLAcct + `","destination":"` + userA + `","owner":"` + sender + `"}}`),
						},
					},
				},
			},
		}
		deps, outs := ParseSolanaTransaction(tx, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, outs)
		require.Len(t, deps, 1)
		require.Equal(t, NativeToken, deps[0].Token)
		require.Equal(t, big.NewInt(500_000_000), deps[0].Amount)
	})

	t.Run("rejects mismatched transaction signature", func(t *testing.T) {
		tx := &solrpc.TransactionResult{
			Slot: 330_000_003,
			Meta: &solrpc.TransactionMeta{
				PreBalances:  []uint64{5_000_000_000, 0},
				PostBalances: []uint64{3_999_995_000, 1_000_000_000},
			},
			Transaction: solrpc.ParsedTxEnvelope{
				Signatures: []string{testSolSig(99)},
				Message: solrpc.ParsedTxMessage{
					RecentBlockhash: blockhash,
					AccountKeys: []solrpc.ParsedAccountKey{
						{Pubkey: sender, Signer: true},
						{Pubkey: userA, Signer: false},
					},
				},
			},
		}
		deps, outs := ParseSolanaTransaction(tx, sig, watchedMints, true, ownWallets, map[string]struct{}{userA: {}})
		require.Empty(t, deps)
		require.Empty(t, outs)
	})
}

func TestEVMReconcilerNeverDeadLettersSolanaAndSolanaRetryPendingRecovers(t *testing.T) {
	t.Run("EVM reconcileOne skips solana without dead-lettering", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		w := &Worker{db: db}
		solObs := depositObservation{
			chain: "solana", txHash: testSolSig(70), logIndex: 21,
			from: testSolPubkey(71), to: testSolPubkey(72), token: solrpc.USDTMint,
			amount: "25", blockNumber: 330_000_010, status: "pending",
		}
		// No UPDATE deposit_transactions SET status = 'dead_letter' may occur!
		require.NoError(t, w.reconcile(context.Background(), []depositObservation{solObs}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("SolanaWorker.RetryPending recovers pending deposit via finalized getTransaction", func(t *testing.T) {
		userAddr := testSolPubkey(73)
		extSender := testSolPubkey(74)
		usdtATA, err := solrpc.DeriveATA(userAddr, solrpc.USDTMint)
		require.NoError(t, err)
		txSig := testSolSig(75)
		blockhash := testSolPubkey(76)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Method == "getTransaction" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"slot": 330_000_020,
						"meta": map[string]any{
							"err":          nil,
							"preBalances":  []uint64{10_000_000, 0, 0},
							"postBalances": []uint64{9_995_000, 0, 0},
							"preTokenBalances": []map[string]any{
								{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "40000000", "decimals": 6}},
							},
							"postTokenBalances": []map[string]any{
								{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "25000000", "decimals": 6}},
								{"accountIndex": 2, "mint": solrpc.USDTMint, "owner": userAddr, "uiTokenAmount": map[string]any{"amount": "15000000", "decimals": 6}},
							},
						},
						"transaction": map[string]any{
							"signatures": []string{txSig},
							"message": map[string]any{
								"recentBlockhash": blockhash,
								"accountKeys": []map[string]any{
									{"pubkey": extSender, "signer": true},
									{"pubkey": testSolPubkey(77), "signer": false},
									{"pubkey": usdtATA, "signer": false},
								},
							},
						},
					},
				})
			}
		}))
		defer srv.Close()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`SELECT tx_hash, log_index, to_address, token`).WillReturnRows(
			sqlmock.NewRows([]string{"tx_hash", "log_index", "to_address", "token", "reason"}).
				AddRow(txSig, 21, userAddr, solrpc.USDTMint, "rate_unavailable"),
		)

		handler := &recordingDepositHandler{}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		worker := NewSolanaWorker(db, pool, nil, handler, nil, 5*time.Second)

		require.NoError(t, worker.RetryPending(context.Background()))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, handler.credited, 1)
		require.Equal(t, txSig, handler.credited[0].TxHash)
		require.Equal(t, big.NewInt(15_000_000), handler.credited[0].Amount)
	})
}

func TestSolanaWorkerNullGetTxRetriesPaginationAndSweepInvalidation(t *testing.T) {
	userAddr := testSolPubkey(81)
	extSender := testSolPubkey(82)
	usdtATA, err := solrpc.DeriveATA(userAddr, solrpc.USDTMint)
	require.NoError(t, err)
	usdcATA, err := solrpc.DeriveATA(userAddr, solrpc.USDCMint)
	require.NoError(t, err)
	blockhash := testSolPubkey(83)

	// Generate 52 distinct signatures (> solanaSignaturesPerQuery=50) to test Before pagination.
	allSigs := make([]string, 52)
	for i := range allSigs {
		allSigs[i] = testSolSig(byte(100 + i))
	}
	targetSig := allSigs[51] // oldest tx on page 2!
	var returnNull atomic.Bool
	returnNull.Store(true)
	var page2Queried atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		switch req.Method {
		case "getSlot":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(340_000_100)})
		case "getMultipleAccounts":
			var keys []string
			require.NoError(t, json.Unmarshal(req.Params[0], &keys))
			vals := make([]any, len(keys))
			for i, k := range keys {
				switch k {
				case userAddr:
					vals[i] = map[string]any{"lamports": 0, "owner": solanago.SystemProgramID.String(), "data": []string{"", "base64"}}
				case usdtATA:
					buf := make([]byte, 8)
					binary.LittleEndian.PutUint64(buf, 10_000_000)
					vals[i] = map[string]any{
						"lamports": 2039280, "owner": solanago.TokenProgramID.String(),
						"data": []string{base64.StdEncoding.EncodeToString(buf), "base64"},
					}
				case usdcATA:
					vals[i] = nil
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": vals}})
		case "getSignaturesForAddress":
			var target string
			var cfg map[string]any
			require.NoError(t, json.Unmarshal(req.Params[0], &target))
			require.NoError(t, json.Unmarshal(req.Params[1], &cfg))
			if target != usdtATA {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []any{}})
				return
			}
			before, _ := cfg["before"].(string)
			until, _ := cfg["until"].(string)
			if until == allSigs[0] {
				// After sweep invalidation: simulate equal-value redeposit!
				redepSig := testSolSig(201)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": []map[string]any{{"signature": redepSig, "slot": 340_000_200, "err": nil}},
				})
				return
			}
			if before == "" {
				page1 := make([]map[string]any, 50)
				for i := 0; i < 50; i++ {
					page1[i] = map[string]any{"signature": allSigs[i], "slot": uint64(340_000_099 - i), "err": map[string]any{"Err": "noop"}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": page1})
				return
			}
			if before == allSigs[49] {
				page2Queried.Store(true)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": []map[string]any{
						{"signature": allSigs[50], "slot": 340_000_049, "err": map[string]any{"Err": "noop"}},
						{"signature": targetSig, "slot": 340_000_048, "err": nil},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []any{}})
		case "getTransaction":
			var sig string
			require.NoError(t, json.Unmarshal(req.Params[0], &sig))
			if returnNull.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": nil})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"slot": 340_000_048,
					"meta": map[string]any{
						"err":          nil,
						"preBalances":  []uint64{10_000_000, 0, 0},
						"postBalances": []uint64{9_995_000, 0, 0},
						"preTokenBalances": []map[string]any{
							{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "50000000", "decimals": 6}},
						},
						"postTokenBalances": []map[string]any{
							{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "40000000", "decimals": 6}},
							{"accountIndex": 2, "mint": solrpc.USDTMint, "owner": userAddr, "uiTokenAmount": map[string]any{"amount": "10000000", "decimals": 6}},
						},
					},
					"transaction": map[string]any{
						"signatures": []string{sig},
						"message": map[string]any{
							"recentBlockhash": blockhash,
							"accountKeys": []map[string]any{
								{"pubkey": extSender, "signer": true},
								{"pubkey": testSolPubkey(84), "signer": false},
								{"pubkey": usdtATA, "signer": false},
							},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	handler := &recordingDepositHandler{}
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	worker := NewSolanaWorker(nil, pool, nil, handler, nil, 5*time.Second)
	worker.MarkHot(userAddr)

	// Pass 1: lagging RPC returns JSON null for getTransaction -> MUST fail retryably
	// and MUST NOT advance balances or lastSigByAddr!
	err = worker.RunHotPass(context.Background())
	require.Error(t, err, "null getTransaction must return retryable error")
	require.True(t, page2Queried.Load(), "must paginate with Before across >50 signatures")
	require.Empty(t, handler.credited)

	// Pass 2: RPC now returns the finalized tx -> deposit on page 2 is recovered!
	returnNull.Store(false)
	require.NoError(t, worker.RunHotPass(context.Background()))
	require.Len(t, handler.credited, 1)
	require.Equal(t, targetSig, handler.credited[0].TxHash)

	// Pass 3: Balance still reads 10 USDT (equal-sweep + equal-redeposit).
	// After InvalidateAddressSnapshot, worker MUST inspect signatures and credit redeposit!
	worker.InvalidateAddressSnapshot(userAddr)
	require.NoError(t, worker.RunHotPass(context.Background()))
	require.Len(t, handler.credited, 2, fmt.Sprintf("expected equal-value redeposit after sweep invalidation, got %d", len(handler.credited)))
}

type failingDepositHandler struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (h *failingDepositHandler) Process(_ context.Context, _ Transfer, _ int) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	return false, h.err
}

func (h *failingDepositHandler) ProcessPending(_ context.Context, _ Transfer, _ int) error {
	return nil
}

func TestSolanaWorkerCursorAdvancementOnRateUnavailableOnly(t *testing.T) {
	newHarness := func(t *testing.T, processErr error) (*SolanaWorker, *failingDepositHandler, *atomic.Int32, string, string, string) {
		t.Helper()
		userAddr := testSolPubkey(101)
		extSender := testSolPubkey(102)
		usdtATA, err := solrpc.DeriveATA(userAddr, solrpc.USDTMint)
		require.NoError(t, err)
		txSig := testSolSig(105)
		blockhash := testSolPubkey(106)

		var getTxCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     int               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Method {
			case "getSlot":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": uint64(350_000_100)})
			case "getMultipleAccounts":
				var keys []string
				require.NoError(t, json.Unmarshal(req.Params[0], &keys))
				vals := make([]any, len(keys))
				for i, k := range keys {
					switch k {
					case userAddr:
						vals[i] = map[string]any{"lamports": 0, "owner": solanago.SystemProgramID.String(), "data": []string{"", "base64"}}
					case usdtATA:
						buf := make([]byte, 8)
						binary.LittleEndian.PutUint64(buf, 15_000_000)
						vals[i] = map[string]any{
							"lamports": 2039280,
							"owner":    solanago.TokenProgramID.String(),
							"data":     []string{base64.StdEncoding.EncodeToString(buf), "base64"},
						}
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"value": vals}})
			case "getSignaturesForAddress":
				var target string
				require.NoError(t, json.Unmarshal(req.Params[0], &target))
				if target == usdtATA {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0", "id": req.ID,
						"result": []map[string]any{
							{"signature": txSig, "slot": 350_000_099, "err": nil, "confirmationStatus": "finalized"},
						},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": []any{}})
			case "getTransaction":
				getTxCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"slot": 350_000_099,
						"meta": map[string]any{
							"err":          nil,
							"preBalances":  []uint64{10_000_000, 0, 0},
							"postBalances": []uint64{9_995_000, 0, 0},
							"preTokenBalances": []map[string]any{
								{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "50000000", "decimals": 6}},
							},
							"postTokenBalances": []map[string]any{
								{"accountIndex": 1, "mint": solrpc.USDTMint, "owner": extSender, "uiTokenAmount": map[string]any{"amount": "35000000", "decimals": 6}},
								{"accountIndex": 2, "mint": solrpc.USDTMint, "owner": userAddr, "uiTokenAmount": map[string]any{"amount": "15000000", "decimals": 6}},
							},
						},
						"transaction": map[string]any{
							"signatures": []string{txSig},
							"message": map[string]any{
								"recentBlockhash": blockhash,
								"accountKeys": []map[string]any{
									{"pubkey": extSender, "signer": true},
									{"pubkey": testSolPubkey(107), "signer": false},
									{"pubkey": usdtATA, "signer": false},
								},
							},
						},
					},
				})
			}
		}))
		t.Cleanup(srv.Close)

		handler := &failingDepositHandler{err: processErr}
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		worker := NewSolanaWorker(nil, pool, nil, handler, nil, 5*time.Second)
		worker.MarkHot(userAddr)
		return worker, handler, &getTxCalls, userAddr, usdtATA, txSig
	}

	t.Run("usdtrate.ErrUnavailable advances signature cursor and avoids burning getTransaction quota", func(t *testing.T) {
		rateErr := fmt.Errorf("credit rate unavailable: %w", usdtrate.ErrUnavailable)
		worker, handler, getTxCalls, userAddr, usdtATA, txSig := newHarness(t, rateErr)

		require.NoError(t, worker.RunHotPass(context.Background()))
		require.Equal(t, int32(1), getTxCalls.Load())
		require.Equal(t, 1, handler.calls)

		worker.mu.Lock()
		gotCursor := worker.lastSigByAddr[usdtATA]
		_, sigProcessed := worker.processedSigs[userAddr+"|"+txSig]
		worker.mu.Unlock()
		require.Equal(t, txSig, gotCursor, "signature cursor must advance on usdtrate.ErrUnavailable")
		require.True(t, sigProcessed, "signature must be marked processed after pending row persisted")

		// Second pass must NOT re-fetch getTransaction because cursor and balance snapshot advanced.
		require.NoError(t, worker.RunHotPass(context.Background()))
		require.Equal(t, int32(1), getTxCalls.Load(), "must not burn getTransaction RPC quota during rate outage")
	})

	t.Run("generic DB or handler error does NOT advance signature cursor and retries on next pass", func(t *testing.T) {
		dbErr := errors.New("database connection lost")
		worker, handler, getTxCalls, userAddr, usdtATA, txSig := newHarness(t, dbErr)

		err := worker.RunHotPass(context.Background())
		require.Error(t, err)
		require.ErrorIs(t, err, dbErr)
		require.Equal(t, int32(1), getTxCalls.Load())
		require.Equal(t, 1, handler.calls)

		worker.mu.Lock()
		gotCursor := worker.lastSigByAddr[usdtATA]
		_, sigProcessed := worker.processedSigs[userAddr+"|"+txSig]
		worker.mu.Unlock()
		require.Empty(t, gotCursor, "generic error must NEVER advance signature cursor")
		require.False(t, sigProcessed, "generic error must NEVER mark signature processed")

		// Once DB recovers, next pass retries and succeeds.
		handler.mu.Lock()
		handler.err = nil
		handler.mu.Unlock()
		require.NoError(t, worker.RunHotPass(context.Background()))
		require.Equal(t, int32(2), getTxCalls.Load())

		worker.mu.Lock()
		gotCursor = worker.lastSigByAddr[usdtATA]
		worker.mu.Unlock()
		require.Equal(t, txSig, gotCursor)
	})
}
