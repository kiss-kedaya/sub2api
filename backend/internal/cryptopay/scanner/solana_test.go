//go:build unit

package scanner

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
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
	mock.ExpectQuery(`SELECT DISTINCT addr FROM`).WillReturnRows(sqlmock.NewRows([]string{"addr"}))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("solana", uint64(320_000_100)).
		WillReturnResult(sqlmock.NewResult(1, 1))

	handler := &recordingDepositHandler{}
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	worker := NewSolanaWorker(db, pool, NewCursorStore(db), handler, nil, 5*time.Second)
	worker.MarkHot(userAddr)

	require.NoError(t, worker.RunHotPass(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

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
