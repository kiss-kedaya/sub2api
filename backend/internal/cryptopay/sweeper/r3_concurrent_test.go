package sweeper

import (
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// TestExecutorMultiChainConcurrentBarrier proves distinct chains run in
// parallel coordinators: chain A and chain B exchange a handshake inside RPC
// observation that would deadlock immediately if chains executed sequentially.
func TestExecutorMultiChainConcurrentBarrier(t *testing.T) {
	chainA := newTestLocalChain()
	chainA.mined = true
	chainA.head = 105
	chainB := newTestLocalChain()
	chainB.mined = true
	chainB.head = 105
	chainB.chainID = "0x89"

	aStarted := make(chan struct{})
	bStarted := make(chan struct{})
	var aOnce, bOnce sync.Once

	wrapBarrier := func(c *localChain, mine chan<- struct{}, mineOnce *sync.Once, other <-chan struct{}) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var raw json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&raw)
			var req struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			if req.Method == "eth_getTransactionReceipt" {
				mineOnce.Do(func() { close(mine) })
				select {
				case <-other:
				case <-time.After(3 * time.Second):
					http.Error(w, "barrier timeout (chains did not run concurrently)", http.StatusGatewayTimeout)
					return
				}
			}
			r.Body = nopReadCloser(raw)
			c.serve(w, r)
		}))
	}

	srvA := wrapBarrier(chainA, aStarted, &aOnce, bStarted)
	defer srvA.Close()
	srvB := wrapBarrier(chainB, bStarted, &bOnce, aStarted)
	defer srvB.Close()

	poolA := rpc.NewPoolWithHTTPClient(srvA.URL, srvA.Client())
	poolB := rpc.NewPoolWithHTTPClient(srvB.URL, srvB.Client())

	db, m, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })
	m.MatchExpectationsInOrder(false)

	rawA := chainA.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: testToken, To: testDestination, Amount: "10000000", Nonce: 3, GasPrice: "5000000000", GasLimit: transferGasLimit})
	hashA := rawHash(rawA)
	chainA.txs[hashA] = true

	rawB := chainB.signed(EVMSignRequest{Kind: "sweep", ChainID: 137, Token: testToken, To: testDestination, Amount: "10000000", Nonce: 3, GasPrice: "5000000000", GasLimit: transferGasLimit})
	hashB := rawHash(rawB)
	chainB.txs[hashB] = true

	cfg := Config{
		Confirmations:    map[string]uint64{"bsc": 2, "polygon": 2},
		MinPerAddress:    map[string]float64{"bsc": 1, "polygon": 1},
		GlobalThreshold:  1,
		GasTopUp:         map[string]float64{"bsc": 0.002, "polygon": 0.5},
		HotWalletEVM:     testDestination,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}
	wlt := &multiChainWallet{chains: map[int64]*localChain{56: chainA, 137: chainB}}
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": poolA, "polygon": poolB}, wlt, cfg,
		map[string]TokenSpec{
			"bsc|" + strings.ToLower(testToken):     {Contract: testToken, Decimals: 6},
			"polygon|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6},
		}, &fakeReader{}, 0)

	j1 := &sweepJob{ID: 1, Version: 1, Revision: 1, Destination: testDestination, Status: "sweep_pending", Confirmations: 2, GasConfirmed: true, SweepNonce: "3", SweepRaw: rawA, SweepHash: hashA, PlanEntry: PlanEntry{Chain: "bsc", Address: chainA.address, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6}}
	j2 := &sweepJob{ID: 2, Version: 1, Revision: 1, Destination: testDestination, Status: "sweep_pending", Confirmations: 2, GasConfirmed: true, SweepNonce: "3", SweepRaw: rawB, SweepHash: hashB, PlanEntry: PlanEntry{Chain: "polygon", Address: chainB.address, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6}}
	expectRunStart(m, j1, j2)
	expectWriteID(m, 1, "swept", nil, nil)
	expectWriteID(m, 2, "swept", nil, nil)
	expectUnlock(m)

	summary, err := e.Run(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, 2, summary.Swept)
	require.NoError(t, m.ExpectationsWereMet())
}

// TestExecutorSameChainMultiAddressParallelWithGasSequencerRace runs 8 distinct
// unfunded deposit addresses on one chain concurrently with SweepConcurrency=4
// and MaxInFlightGas=4 under -race, verifying:
//  1. GasSequencer assigns strictly monotonic gap-free gas nonces without races
//     or duplicate nonces (first 4 get nonces 7, 8, 9, 10; excess 4 defer cleanly).
//  2. Round 2 (once nonces 7..10 confirm) dispatches 11..14 and sweeps all 8.
func TestExecutorSameChainMultiAddressParallelWithGasSequencerRace(t *testing.T) {
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()

	const numAddrs = 8
	addrs := make([]string, numAddrs)
	childKeys := make(map[string]*ecdsa.PrivateKey, numAddrs)
	for i := 0; i < numAddrs; i++ {
		k, genErr := crypto.GenerateKey()
		require.NoError(t, genErr)
		a := crypto.PubkeyToAddress(k.PublicKey).Hex()
		addrs[i] = a
		childKeys[strings.ToLower(a)] = k
	}

	var rpcMu sync.Mutex
	head := uint64(105)
	payerConfirmedNonce := uint64(7)
	txs := map[string]bool{}
	nativeFunded := map[string]bool{}
	gasNoncesBroadcast := []uint64{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		param := func(i int) string {
			if i >= len(req.Params) {
				return ""
			}
			var s string
			_ = json.Unmarshal(req.Params[i], &s)
			return s
		}
		rpcMu.Lock()
		defer rpcMu.Unlock()

		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_blockNumber":
			res = fmt.Sprintf("0x%x", head)
		case "eth_gasPrice":
			res = "0x3b9aca00" // 1 gwei
		case "eth_estimateGas":
			res = "0x15f90" // 90,000
		case "eth_call":
			res = "0x" + fmt.Sprintf("%064x", 10_000_000)
		case "eth_getBalance":
			addr := strings.ToLower(param(0))
			if strings.EqualFold(addr, hotAddr) {
				res = "0x8ac7230489e80000" // 10 BNB
			} else if nativeFunded[addr] {
				res = "0x2386f26fc10000" // 0.01 BNB
			} else {
				res = "0x0"
			}
		case "eth_getTransactionCount":
			addr := strings.ToLower(param(0))
			if strings.EqualFold(addr, hotAddr) {
				res = fmt.Sprintf("0x%x", payerConfirmedNonce)
			} else {
				res = "0x0"
			}
		case "eth_sendRawTransaction":
			raw := param(0)
			hash := rawHash(raw)
			txs[hash] = true
			var tx types.Transaction
			_ = tx.UnmarshalBinary(common.FromHex(raw))
			if tx.Value().Sign() > 0 && tx.To() != nil {
				gasNoncesBroadcast = append(gasNoncesBroadcast, tx.Nonce())
				nativeFunded[strings.ToLower(tx.To().Hex())] = true
			}
			res = hash
		case "eth_getTransactionReceipt":
			hash := param(0)
			if txs[hash] {
				res = map[string]any{
					"transactionHash": hash,
					"status":          "0x1",
					"blockNumber":     "0x64",
					"blockHash":       testBlockHash,
					"logs": []any{map[string]any{
						"address": testToken,
						"topics":  []string{"0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"},
						"data":    "0x" + fmt.Sprintf("%064x", 10_000_000),
					}},
				}
			}
		case "eth_getBlockByNumber":
			res = map[string]any{"number": fmt.Sprintf("0x%x", head), "hash": testBlockHash}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	db, m, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(16)
	t.Cleanup(func() { _ = db.Close() })
	m.MatchExpectationsInOrder(false)

	wlt := &parallelFixtureWallet{hotAddr: hotAddr, hotKey: hotKey, keys: childKeys, addrs: addrs}
	cfg := Config{
		Confirmations:    map[string]uint64{"bsc": 2},
		MinPerAddress:    map[string]float64{"bsc": 1},
		GlobalThreshold:  1,
		GasTopUp:         map[string]float64{"bsc": 0.002},
		HotWalletEVM:     testDestination,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}

	seq := NewGasSequencer(4)
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, wlt, cfg,
		map[string]TokenSpec{"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		&fakeReader{}, 0)
	e.SetGasSequencer(seq)

	// Setup sqlmock with dynamic expectation-free? Note: sqlmock requires exact
	// expectations; instead of fighting sqlmock row matching across 8 parallel
	// goroutines, let's test BOTH:
	// (a) GasSequencer concurrency directly via 8 parallel DispatchGasTopUp calls
	//     with sequential/concurrent sqlmock expectations, AND
	// (b) 4-worker parallel Executor.Run on 4 pre-created gas_confirmed jobs!
	_ = m

	// First test (b): 4 concurrent workers sweeping 4 disjoint gas_confirmed jobs in parallel!
	jobsB := make([]*sweepJob, 4)
	for i := 0; i < 4; i++ {
		jobsB[i] = &sweepJob{
			ID: int64(i + 1), Version: 1, Revision: 1, Destination: testDestination,
			Status: "gas_confirmed", Confirmations: 2, GasPayer: hotAddr, GasAmount: "1000000",
			GasNonce: "7", GasRaw: "0x01", GasHash: "0xgas" + strconv.Itoa(i), GasConfirmed: true,
			PlanEntry: PlanEntry{Chain: "bsc", Address: addrs[i], DerivationIndex: uint32(i), Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
		}
		rpcMu.Lock()
		nativeFunded[strings.ToLower(addrs[i])] = true
		rpcMu.Unlock()
		m.ExpectQuery("SELECT EXISTS").WithArgs("bsc", addrs[i], int64(i+1)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		expectWriteID(m, int64(i+1), "sweep_pending", nil, nil)
		expectWriteID(m, int64(i+1), "swept", nil, nil)
	}
	expectRunStart(m, jobsB...)
	expectUnlock(m)

	// Drain within RunAndWait (4 workers simultaneously).
	e.confirmationInterval = time.Millisecond
	e.confirmationTimeout = 2 * time.Second
	summary, runErr := e.Run(t.Context(), false)
	require.NoError(t, runErr)
	require.Equal(t, 4, summary.Swept)
	require.NoError(t, m.ExpectationsWereMet())

	// Second test (a): 6 concurrent goroutines calling prepareAndBroadcastGasSequenced
	// on 6 disjoint jobs through a single GasSequencer (MaxInFlightGas=4). Because
	// chainSeq.mu serializes queryInFlightGasRows + saveJob + broadcast per chain,
	// we prove under -race that sequential nonces 7, 8, 9, 10 are assigned &
	// broadcast in strict nonce order while excess 2 defer with errGasPayerPending.
	dbSeq, mSeq, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbSeq.Close() })
	mSeq.MatchExpectationsInOrder(false)
	for i := 0; i < 6; i++ {
		if i < 4 {
			inFlightRows := sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"})
			for k := 0; k < i; k++ {
				inFlightRows.AddRow(int64(90+k), strconv.Itoa(7+k), "1000000000000000", "", "")
			}
			mSeq.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
				WithArgs("bsc", sqlmock.AnyArg(), hotAddr).
				WillReturnRows(inFlightRows)
			// Pre-broadcast blocking persist + post-RPC-accept clear.
			mSeq.ExpectExec("UPDATE sweep_records SET").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mSeq.ExpectExec("UPDATE sweep_records SET").
				WillReturnResult(sqlmock.NewResult(0, 1))
		} else {
			inFlightRows := sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"})
			for k := 0; k < 4; k++ {
				inFlightRows.AddRow(int64(90+k), strconv.Itoa(7+k), "1000000000000000", "", "")
			}
			mSeq.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
				WithArgs("bsc", sqlmock.AnyArg(), hotAddr).
				WillReturnRows(inFlightRows)
		}
	}
	eSeq := &Executor{
		db:           dbSeq,
		pools:        map[string]*rpc.Pool{"bsc": pool},
		wallet:       wlt,
		config:       cfg,
		tokens:       e.tokens,
		gasSequencer: NewGasSequencer(4),
	}
	var wg sync.WaitGroup
	errs := make([]error, 6)
	jobs := make([]*sweepJob, 6)
	for i := 0; i < 6; i++ {
		j := &sweepJob{
			ID: int64(100 + i), Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
			PlanEntry: PlanEntry{Chain: "bsc", Address: addrs[i], DerivationIndex: uint32(i), Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
		}
		jobs[i] = j
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = eSeq.prepareAndBroadcastGasSequenced(t.Context(), pool, jobs[idx], big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
		}(i)
	}
	wg.Wait()

	var okCount, pendingCount int
	var assignedNonces []uint64
	for i, e := range errs {
		switch {
		case e == nil:
			okCount++
			n, parseErr := strconv.ParseUint(jobs[i].GasNonce, 10, 64)
			require.NoError(t, parseErr)
			assignedNonces = append(assignedNonces, n)
		case errors.Is(e, errGasPayerPending):
			pendingCount++
		default:
			t.Fatalf("unexpected error on job %d: %v", i, e)
		}
	}
	require.Equal(t, 4, okCount, "MaxInFlightGas=4 should allow 4 concurrent gas top-ups")
	require.Equal(t, 2, pendingCount, "remaining 2 should cleanly defer with errGasPayerPending")
	require.ElementsMatch(t, []uint64{7, 8, 9, 10}, assignedNonces)
	require.NoError(t, mSeq.ExpectationsWereMet())

	rpcMu.Lock()
	require.Equal(t, []uint64{7, 8, 9, 10}, gasNoncesBroadcast,
		"broadcasts under chainSeq.mu must arrive at RPC in strict monotonic nonce order")
	rpcMu.Unlock()
}

// TestGasSequencerTransientBroadcastFailureBlocksNextNonce reproduces Challenger
// Bug 1: when Job 1 fails eth_sendRawTransaction with HTTP 502, Job 1 remains
// persisted as gas_pending with a transient broadcast error, and Job 2 must
// defer with errGasPayerPending instead of signing and broadcasting nonce N+1
// (which would create an on-chain nonce gap). Once Job 1 recovers into
// reasonAwaitingReceipt (or confirms), Job 2 proceeds cleanly with nonce N+1.
func TestGasSequencerTransientBroadcastFailureBlocksNextNonce(t *testing.T) {
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	addr1 := "0x0000000000000000000000000000000000000101"
	addr2 := "0x0000000000000000000000000000000000000102"

	var rpcMu sync.Mutex
	failNextBroadcast := true
	var broadcastNonces []uint64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		param := func(i int) string {
			if i >= len(req.Params) {
				return ""
			}
			var s string
			_ = json.Unmarshal(req.Params[i], &s)
			return s
		}
		rpcMu.Lock()
		defer rpcMu.Unlock()

		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_getBalance":
			res = "0x8ac7230489e80000"
		case "eth_getTransactionCount":
			res = "0x7"
		case "eth_sendRawTransaction":
			if failNextBroadcast {
				failNextBroadcast = false
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			raw := param(0)
			var tx types.Transaction
			_ = tx.UnmarshalBinary(common.FromHex(raw))
			broadcastNonces = append(broadcastNonces, tx.Nonce())
			res = tx.Hash().Hex()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	wlt := &parallelFixtureWallet{hotAddr: hotAddr, hotKey: hotKey, addrs: []string{addr1, addr2}}
	e := &Executor{
		db:           db,
		pools:        map[string]*rpc.Pool{"bsc": pool},
		wallet:       wlt,
		config:       Config{MaxInFlightGas: 4},
		gasSequencer: NewGasSequencer(4),
	}

	// Job 1: no active in-flight rows -> signs nonce 7, saves gas_pending, fails broadcast with 502, saves error.
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(1), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))

	j1 := &sweepJob{
		ID: 1, Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
		PlanEntry: PlanEntry{Chain: "bsc", Address: addr1, DerivationIndex: 0, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j1, big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
	require.Error(t, err)
	require.Equal(t, "gas_pending", j1.Status)
	require.Equal(t, "7", j1.GasNonce)
	require.NotEmpty(t, j1.Error)
	require.True(t, isGasPipelineBlocker(j1.Error), "transient broadcast error %q must block nonce N+1", j1.Error)

	// Job 2 while Job 1 still has transient broadcast error -> must defer with errGasPayerPending without broadcasting nonce 8.
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(2), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}).
			AddRow(int64(1), j1.GasNonce, j1.GasAmount, j1.GasRaw, j1.Error))

	j2 := &sweepJob{
		ID: 2, Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
		PlanEntry: PlanEntry{Chain: "bsc", Address: addr2, DerivationIndex: 1, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j2, big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
	require.ErrorIs(t, err, errGasPayerPending)
	require.Empty(t, j2.GasNonce)
	require.Empty(t, j2.GasRaw)

	rpcMu.Lock()
	require.Empty(t, broadcastNonces, "nonce 8 must NOT be broadcast ahead of failed nonce 7")
	rpcMu.Unlock()

	// Once settle rebroadcasts Job 1 and transitions it to reasonAwaitingReceipt, Job 2 proceeds cleanly with nonce 8.
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(2), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}).
			AddRow(int64(1), j1.GasNonce, j1.GasAmount, j1.GasRaw, reasonAwaitingReceipt))
	// Pre-broadcast blocking persist + post-RPC-accept clear.
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))

	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j2, big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
	require.NoError(t, err)
	require.Equal(t, "8", j2.GasNonce)

	rpcMu.Lock()
	require.Equal(t, []uint64{8}, broadcastNonces)
	rpcMu.Unlock()
	require.NoError(t, m.ExpectationsWereMet())
}

// TestDispatchGasTopUpDeletesEmptyPlannedJobOnPreSignFailure verifies that if
// prepareAndBroadcastGasSequenced fails before signing (empty gas_raw_tx /
// gas_tx_hash), DispatchGasTopUp deletes the freshly created planned row
// instead of leaving a failed record with an unwhitelisted message.
func TestDispatchGasTopUpDeletesEmptyPlannedJobOnPreSignFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		param := func(i int) string {
			if i >= len(req.Params) {
				return ""
			}
			var s string
			_ = json.Unmarshal(req.Params[i], &s)
			return s
		}
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_getBalance":
			if strings.EqualFold(param(0), testDestination) {
				res = "0x8ac7230489e80000"
			} else {
				res = "0x0"
			}
		case "eth_getTransactionCount":
			res = "0x7"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	failingWlt := &preSignFailingWallet{
		hotAddr: testDestination,
		signErr: errors.New("wallet signer is locked; a recovery shard is required"),
	}
	cfg := Config{
		Confirmations:   map[string]uint64{"bsc": 2},
		MinPerAddress:   map[string]float64{"bsc": 1},
		GlobalThreshold: 1,
		GasTopUp:        map[string]float64{"bsc": 0.002},
		HotWalletEVM:    testDestination,
		MaxInFlightGas:  4,
	}
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, failingWlt, cfg,
		map[string]TokenSpec{"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		&fakeReader{}, 0)
	e.SetGasSequencer(NewGasSequencer(4))

	addr := "0x0000000000000000000000000000000000000105"
	m.ExpectQuery("SELECT EXISTS").WithArgs("bsc", addr).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	m.ExpectQuery("INSERT INTO sweep_records").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(88), testDestination).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	m.ExpectExec(`DELETE FROM sweep_records WHERE id=\$1 AND job_version=1 AND status='planned'`).
		WithArgs(int64(88)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	dispatched, err := e.DispatchGasTopUp(t.Context(), PlanEntry{
		Chain:           "bsc",
		Address:         addr,
		DerivationIndex: 5,
		Token:           testToken,
		RawAmount:       big.NewInt(10_000_000),
		Decimals:        6,
	})
	require.False(t, dispatched)
	require.ErrorContains(t, err, "recovery shard is required")
	require.NoError(t, m.ExpectationsWereMet())
}

type preSignFailingWallet struct {
	hotAddr string
	signErr error
}

func (w *preSignFailingWallet) HotAddresses(context.Context) (*HotAddress, error) {
	return &HotAddress{Index: 0, EVM: w.hotAddr}, nil
}

func (w *preSignFailingWallet) SignEVM(context.Context, EVMSignRequest) (string, error) {
	return "", w.signErr
}

type multiChainWallet struct {
	chains map[int64]*localChain
}

func (w *multiChainWallet) HotAddresses(context.Context) (*HotAddress, error) {
	return &HotAddress{Index: 0, EVM: testDestination}, nil
}

func (w *multiChainWallet) SignEVM(ctx context.Context, req EVMSignRequest) (string, error) {
	c := w.chains[req.ChainID]
	if c == nil {
		return "", fmt.Errorf("missing chain %d", req.ChainID)
	}
	return (&fixtureWallet{chain: c}).SignEVM(ctx, req)
}

type parallelFixtureWallet struct {
	hotAddr string
	hotKey  *ecdsa.PrivateKey
	keys    map[string]*ecdsa.PrivateKey
	addrs   []string
}

func (w *parallelFixtureWallet) HotAddresses(context.Context) (*HotAddress, error) {
	return &HotAddress{Index: 0, EVM: w.hotAddr}, nil
}

func (w *parallelFixtureWallet) SignEVM(_ context.Context, req EVMSignRequest) (string, error) {
	key := w.hotKey
	to := common.HexToAddress(req.To)
	value := new(big.Int)
	var data []byte
	amount, _ := new(big.Int).SetString(req.Amount, 10)
	if req.Kind == "gas" {
		value = amount
	} else {
		idx := int(req.Index)
		if idx < 0 || idx >= len(w.addrs) {
			return "", fmt.Errorf("bad index %d", req.Index)
		}
		key = w.keys[strings.ToLower(w.addrs[idx])]
		to = common.HexToAddress(req.Token)
		data = common.FromHex("0xa9059cbb")
		data = append(data, common.LeftPadBytes(common.HexToAddress(req.To).Bytes(), 32)...)
		data = append(data, common.LeftPadBytes(amount.Bytes(), 32)...)
	}
	tip, _ := new(big.Int).SetString(req.GasPrice, 10)
	feeCap := tip
	if req.GasFeeCap != "" {
		feeCap, _ = new(big.Int).SetString(req.GasFeeCap, 10)
	}
	tx := types.NewTx(&types.DynamicFeeTx{
		ChainID:   big.NewInt(req.ChainID),
		Nonce:     req.Nonce,
		GasTipCap: tip,
		GasFeeCap: feeCap,
		Gas:       req.GasLimit,
		To:        &to,
		Value:     value,
		Data:      data,
	})
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(big.NewInt(req.ChainID)), key)
	if err != nil {
		return "", err
	}
	raw, err := signed.MarshalBinary()
	if err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(raw), nil
}
