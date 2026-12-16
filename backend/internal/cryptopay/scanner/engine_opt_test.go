package scanner

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
)

func TestPerChainLockKeysAndConcurrentChainIsolation(t *testing.T) {
	chains := []string{"bsc", "ethereum", "polygon", "plasma", "arbitrum", "base", "xlayer", "solana"}
	seen := map[int64]string{
		reconcileLockKey: "reconcile",
		GuardScanLockKey: "guard",
	}
	if scanLockKeyForChain("bsc") != scanLockKey {
		t.Fatalf("bsc must retain legacy scanLockKey for rolling upgrades: got %#x want %#x", scanLockKeyForChain("bsc"), scanLockKey)
	}
	for _, ch := range chains {
		sk := scanLockKeyForChain(ch)
		if prev, dup := seen[sk]; dup {
			t.Fatalf("scan lock key collision between %s and %s: %#x", prev, "scan:"+ch, sk)
		}
		seen[sk] = "scan:" + ch

		rk := replayLockKeyForChain(ch)
		if prev, dup := seen[rk]; dup {
			t.Fatalf("replay lock key collision between %s and %s: %#x", prev, "replay:"+ch, rk)
		}
		seen[rk] = "replay:" + ch
	}

	// Prove slow/stalled plasma cannot block bsc from scanning concurrently.
	plasmaEntered := make(chan struct{})
	releasePlasma := make(chan struct{})
	var plasmaOnce sync.Once

	plasmaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_chainId":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x2611"}`)) // 9745
		case "eth_blockNumber":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x6e"}`)) // 110
		case "eth_getLogs":
			plasmaOnce.Do(func() { close(plasmaEntered) })
			select {
			case <-releasePlasma:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
		}
	}))
	t.Cleanup(plasmaSrv.Close)

	bscFinished := make(chan struct{})
	var bscOnce sync.Once
	bscFix := newRPCFixture(testTransfer())
	bscFix.logs = nil

	pg := &scannerMockPG{}
	db := sql.OpenDB(pg)
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	t.Cleanup(func() { _ = db.Close() })

	tr := testTransfer()
	w := NewWorker(
		db,
		map[string]*rpc.Pool{
			"plasma": rpc.NewPoolWithHTTPClient(plasmaSrv.URL, plasmaSrv.Client()),
			"bsc":    bscFix.pool(t),
		},
		[]ChainConfig{
			{Chain: "plasma", Tokens: []string{tr.Token}, Confirmations: 5, Decimals: map[string]int{tr.Token: 6}},
			{Chain: "bsc", Tokens: []string{tr.Token}, Confirmations: 5, Decimals: map[string]int{tr.Token: 6}},
		},
		NewCursorStore(db),
		&recordingHandler{},
		func(_ context.Context, chain string) ([]string, error) { return []string{tr.To}, nil },
		0,
		2000,
	)
	w.SetDepositScanObserver(func(obs DepositScanObservation) {
		if obs.Chain == "bsc" {
			bscOnce.Do(func() { close(bscFinished) })
		}
	})

	runDone := make(chan error, 1)
	go func() {
		runDone <- w.runOnceFrom(t.Context(), 0, true)
	}()

	select {
	case <-plasmaEntered:
	case <-time.After(3 * time.Second):
		close(releasePlasma)
		t.Fatal("plasma did not enter eth_getLogs")
	}

	// BSC MUST finish completely while plasma is STILL stalled inside eth_getLogs!
	select {
	case <-bscFinished:
	case <-time.After(3 * time.Second):
		close(releasePlasma)
		t.Fatal("slow plasma blocked bsc from finishing concurrently")
	}
	close(releasePlasma)

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("concurrent runOnceFrom failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runOnceFrom did not finish after releasing plasma")
	}
	scannerAssertIdle(t, w, pg, false)
}

func TestIndependentRecentReplayLoopAndSevereLagFastForward(t *testing.T) {
	// Part 1: severe-lag fast-forward (e.g. Plasma 84,193 blocks behind) fast-forwards
	// cleanly to mainCursor - recentReplayWindow + 1 and records security-gaps atomically.
	for _, unfinished := range []bool{true, false} {
		name := "finished_lag"
		prev := recentReplayState{Through: 100, Next: 101, After: -1}
		if unfinished {
			name = "unfinished_lag"
			prev = recentReplayState{Through: 500, Next: 101, After: -1}
		}
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			w := &Worker{
				db:      db,
				cursor:  NewCursorStore(db),
				handler: &recordingHandler{},
			}
			w.SetRecentReplayConfig(time.Second, 2000, 100)

			encoded, err := json.Marshal(prev)
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery(`SELECT last_signature, updated_at`).
				WithArgs(recentReplayPrefix + "plasma").
				WillReturnRows(sqlmock.NewRows([]string{"last_signature", "updated_at"}).AddRow(string(encoded), time.Now().Add(-time.Hour)))

			// M1 hysteresis: lag > 2000 jumps to through - window/2 + 1 = 83501 (not the 82501 cliff).
			wantNext := uint64(84500 - 2000/2 + 1) // 83501
			wantState := recentReplayState{Through: 84500, Next: wantNext, After: -1}
			wantGapsJSON, _ := json.Marshal([]securityGap{{From: 101, To: wantNext - 1}})

			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1 FOR UPDATE`).
				WithArgs(SecurityGapPrefix + "plasma").
				WillReturnRows(sqlmock.NewRows([]string{"last_signature"}))
			mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
				WithArgs(SecurityGapPrefix+"plasma", int64(wantNext-1), string(wantGapsJSON)).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
				WithArgs(recentReplayPrefix+"plasma", int64(wantNext-1), replayStateArgument{wantState}).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			got, err := w.prepareRecentReplay(t.Context(), "plasma", 84500, 100, []string{testTransfer().To})
			if err != nil {
				t.Fatalf("prepareRecentReplay severe-lag fast-forward failed: %v", err)
			}
			if got == nil || *got != wantState {
				t.Fatalf("got state=%+v want=%+v", got, wantState)
			}
			if !w.securityGapsOverlap("plasma", 101, wantNext-1) {
				t.Fatal("fast-forward did not record in-memory security gap for skipped replay blocks")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}

	// Part 2: runChainRecentReplay uses replayLockKeyForChain("plasma"), so holding
	// scanLockKeyForChain("plasma") does NOT block the independent replay worker.
	t.Run("replay_lock_independent_of_forward_scan_lock", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(4)

		plasmaFix := newRPCFixture(testTransfer())
		plasmaFix.chainID = "0x2611"
		plasmaFix.logs = nil
		tr := testTransfer()
		w := NewWorker(
			db,
			map[string]*rpc.Pool{"plasma": plasmaFix.pool(t)},
			[]ChainConfig{{Chain: "plasma", Tokens: []string{tr.Token}, Confirmations: 5, Decimals: map[string]int{tr.Token: 6}}},
			NewCursorStore(db),
			&recordingHandler{},
			func(context.Context, string) ([]string, error) { return []string{tr.To}, nil },
			0,
			2000,
		)
		w.recentReplay = true

		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WithArgs(replayLockKeyForChain("plasma")).
			WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT last_block`).WithArgs("plasma").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
		// No existing replay state -> saves fresh window [1, 105] and replays cleanly.
		mock.ExpectQuery(`SELECT last_signature, updated_at`).WithArgs(recentReplayPrefix + "plasma").
			WillReturnRows(sqlmock.NewRows([]string{"last_signature", "updated_at"}))
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
			WithArgs(recentReplayPrefix+"plasma", int64(0), replayStateArgument{recentReplayState{Through: 105, Next: 1, After: -1}}).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
			WithArgs(recentReplayPrefix+"plasma", int64(50), replayStateArgument{recentReplayState{Through: 105, Next: 51, After: -1}}).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
			WithArgs(recentReplayPrefix+"plasma", int64(100), replayStateArgument{recentReplayState{Through: 105, Next: 101, After: -1}}).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
			WithArgs(recentReplayPrefix+"plasma", int64(105), replayStateArgument{recentReplayState{Through: 105, Next: 106, After: -1}}).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WithArgs(replayLockKeyForChain("plasma")).
			WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		if err := w.runChainRecentReplay(t.Context(), w.chains[0]); err != nil {
			t.Fatalf("runChainRecentReplay failed: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEventDrivenReconcileWakeupAvoidsPollIntervalWait(t *testing.T) {
	reconcileRan := make(chan struct{}, 4)
	pg := &scannerMockPG{
		beforeWork: func(_ context.Context, step string) error {
			if step == "pending" {
				select {
				case reconcileRan <- struct{}{}:
				default:
				}
			}
			return nil
		},
	}
	w, _ := scannerLockFixture(t, pg)
	w.interval = time.Hour
	w.chains = nil // Prevent chain loop from running; isolate direct reconcileWakeCh wakeup.
	w.Start()
	t.Cleanup(w.Stop)

	// Multiple rapid wakeups coalesce cleanly into cap-1 buffered channel without blocking.
	start := time.Now()
	w.wakeReconcile()
	w.wakeReconcile()
	w.wakeReconcile()

	select {
	case <-reconcileRan:
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("reconcile wakeup took %v, expected milliseconds", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reconcileWakeCh did not wake runReconcileLoop immediately")
	}
}

func TestBSCZeroConfBug1ObserveHeadCoversOutflowSecurityAndCreditsImmediately(t *testing.T) {
	t.Run("credits_immediately_with_single_unfiltered_getLogs", func(t *testing.T) {
		tr := headTransfer() // block 108 on bsc, head=110, confirmations=5 -> window [106, 110] (5 blocks <= 32)
		recipients := splitRecipients(250)
		recipients[42] = tr.To
		outflowWatched := splitRecipients(250)

		var logCalls atomic.Int64
		var unfilteredTopicsSeen atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			var result any
			switch req.Method {
			case "eth_chainId":
				result = "0x38"
			case "eth_blockNumber":
				result = "0x6e" // 110
			case "eth_getLogs":
				logCalls.Add(1)
				var filter getLogsParams
				if len(req.Params) == 1 && json.Unmarshal(req.Params[0], &filter) == nil && len(filter.Topics) == 1 {
					unfilteredTopicsSeen.Add(1)
				}
				result = []evmLog{logFor(tr)}
			case "eth_getTransactionReceipt":
				result = map[string]any{
					"status": "0x1", "blockNumber": fmt.Sprintf("0x%x", tr.BlockNumber),
					"blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
					"logs": []evmLog{logFor(tr)},
				}
			case "eth_getBlockByNumber":
				result = map[string]any{
					"number": fmt.Sprintf("0x%x", tr.BlockNumber),
					"hash":   tr.BlockHash,
				}
			default:
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		}))
		t.Cleanup(srv.Close)

		w, mock, _ := workerFixture(t, newRPCFixture(tr))
		w.pools["bsc"] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		instant := newInstantLedger()
		w.handler = instant
		w.liveProgress = true
		w.addresses = func(context.Context, string) ([]string, error) { return recipients, nil }

		var secRan bool
		w.SetSecurityGuards(nil, func(ctx context.Context, s *EVMScanner, _ *rpc.Pool, cfg ChainConfig, from, to uint64) error {
			secRan = true
			if from != 106 || to != 110 {
				t.Errorf("unexpected security range [%d,%d], want [106,110]", from, to)
			}
			// Outflow scan uses the SAME EVMScanner instance as observeHead's deposit scan!
			_, err := s.ScanOutgoingRange(ctx, cfg.Chain, from, to, cfg.Tokens, outflowWatched)
			return err
		})
		// markCreditedConfirmations updates credited row confirmations.
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations = \$1`).
			WithArgs(int64(5), "bsc", tr.TxHash, tr.LogIndex).WillReturnResult(sqlmock.NewResult(0, 1))

		// Simulate observeConfiguredHead calling observeHead BEFORE scanChainObserved's head security window.
		if err := w.observeHead(t.Context(), w.pools["bsc"], w.chains[0], 110); err != nil {
			t.Fatalf("observeHead failed: %v", err)
		}
		if !secRan {
			t.Fatal("observeHead did not execute outflow security before provisional credit")
		}
		if !w.securityCovered("bsc", tr.BlockNumber) {
			t.Fatal("observeHead did not mark securityCovered after outflow security succeeded")
		}
		if instant.provisionalCredits != 1 {
			t.Fatalf("BSC 0-conf deposit failed to credit immediately on pass 1: provisionalCredits=%d", instant.provisionalCredits)
		}
		if got := logCalls.Load(); got != 1 || unfilteredTopicsSeen.Load() != 1 {
			t.Fatalf("expected 1 shared unfiltered eth_getLogs serving both outflow security and deposits, got calls=%d unfiltered=%d",
				got, unfilteredTopicsSeen.Load())
		}
	})

	t.Run("fail_closed_when_security_unavailable_or_locked", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			secErr  error
			wantErr bool
		}{
			{"transient_rpc_503_leaves_pending_only", &rpc.Failure{Kind: "http", HTTPStatus: http.StatusServiceUnavailable}, false},
			{"wallet_security_lock_aborts_fail_closed", errors.New("unauthorized outflow detected"), true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr := headTransfer()
				fixture := newRPCFixture(tr)
				w, mock, _ := workerFixture(t, fixture)
				instant := newInstantLedger()
				w.handler = instant
				w.liveProgress = true
				w.SetSecurityGuards(nil, func(context.Context, *EVMScanner, *rpc.Pool, ChainConfig, uint64, uint64) error {
					return tc.secErr
				})
				if !tc.wantErr {
					mock.ExpectExec(`(?s)UPDATE deposit_transactions SET confirmations = \$1.*status = 'pending'`).
						WithArgs(int64(2), "bsc", tr.TxHash, tr.LogIndex).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				err := w.observeHead(t.Context(), w.pools["bsc"], w.chains[0], 110)
				if (err != nil) != tc.wantErr {
					t.Fatalf("observeHead err=%v wantErr=%v", err, tc.wantErr)
				}
				if instant.provisionalCredits != 0 {
					t.Fatalf("security failure must NEVER credit 0-conf deposit: provisionalCredits=%d", instant.provisionalCredits)
				}
				if w.securityCovered("bsc", tr.BlockNumber) {
					t.Fatal("failed security scan falsely marked securityCovered")
				}
			})
		}
	})
}

func TestUnfilteredGetLogsSingleCallDualMatchAndFailSafeFallback(t *testing.T) {
	depositAddrs := splitRecipients(500)
	securityAddrs := make([]string, 500)
	for i := range securityAddrs {
		securityAddrs[i] = fmt.Sprintf("0x%040x", 0x9000+i+1)
	}
	depLog := splitLog(0, 105, depositAddrs[333])
	outLog := evmLog{
		Address:     splitToken,
		Topics:      []string{transferTopic, padTopic(securityAddrs[444]), padTopic("0x9999999999999999999999999999999999999999")},
		Data:        fmt.Sprintf("0x%064x", 2000),
		BlockNumber: "0x6a", // 106
		TxHash:      "0x" + strings.Repeat("ab", 32),
		LogIndex:    "0x1",
		BlockHash:   "0x" + strings.Repeat("55", 32),
	}
	noiseLog := splitLog(2, 107, "0x8888888888888888888888888888888888888888")

	t.Run("single_unfiltered_rpc_matches_both_to_and_from", func(t *testing.T) {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string          `json:"method"`
				Params []getLogsParams `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "eth_blockNumber" {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
				return
			}
			calls.Add(1)
			if len(req.Params) != 1 || len(req.Params[0].Topics) != 1 {
				t.Errorf("expected unfiltered topics=[TransferTopic], got %+v", req.Params)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []evmLog{depLog, outLog, noiseLog}})
		}))
		t.Cleanup(srv.Close)

		s := NewEVMScanner(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
		outflows, err := s.ScanOutgoingRange(t.Context(), "bsc", 101, 110, []string{splitToken}, securityAddrs)
		if err != nil {
			t.Fatalf("ScanOutgoingRange failed: %v", err)
		}
		deposits, err := s.ScanRange(t.Context(), "bsc", 101, 110, []string{splitToken}, depositAddrs)
		if err != nil {
			t.Fatalf("ScanRange failed: %v", err)
		}
		if len(outflows) != 1 || !strings.EqualFold(outflows[0].From, securityAddrs[444]) {
			t.Fatalf("outflows mismatch: %+v", outflows)
		}
		if len(deposits) != 1 || !strings.EqualFold(deposits[0].To, depositAddrs[333]) {
			t.Fatalf("deposits mismatch: %+v", deposits)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 single shared unfiltered eth_getLogs call, got %d", calls.Load())
		}

		// Also verify ScanDualRange on a fresh scanner does both in 1 RPC.
		calls.Store(0)
		s2 := NewEVMScanner(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
		dualDep, dualOut, err := s2.ScanDualRange(t.Context(), "bsc", 101, 110, []string{splitToken}, depositAddrs, securityAddrs)
		if err != nil {
			t.Fatalf("ScanDualRange failed: %v", err)
		}
		if len(dualDep) != 1 || len(dualOut) != 1 || calls.Load() != 1 {
			t.Fatalf("ScanDualRange mismatch: deps=%d outs=%d calls=%d", len(dualDep), len(dualOut), calls.Load())
		}
	})

	t.Run("oversize_unfiltered_failsafe_falls_back_to_sharded_with_zero_misses", func(t *testing.T) {
		var unfilteredRejects, shardedCalls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string          `json:"method"`
				Params []getLogsParams `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "eth_blockNumber" {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
				return
			}
			filter := req.Params[0]
			if len(filter.Topics) == 1 {
				unfilteredRejects.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": 1,
					"error": map[string]any{"code": -32005, "message": "query returned more than 10000 results"},
				})
				return
			}
			shardedCalls.Add(1)
			// Return matching log only for the batch containing target address.
			matched := []evmLog{}
			if len(filter.Topics) == 3 {
				for _, topic := range filter.Topics[2] {
					if s, ok := topic.(string); ok && strings.EqualFold(s, padTopic(depositAddrs[333])) {
						matched = append(matched, depLog)
					}
				}
			} else if len(filter.Topics) == 2 {
				for _, topic := range filter.Topics[1] {
					if s, ok := topic.(string); ok && strings.EqualFold(s, padTopic(securityAddrs[444])) {
						matched = append(matched, outLog)
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
		}))
		t.Cleanup(srv.Close)

		s := NewEVMScanner(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
		deposits, err := s.ScanRange(t.Context(), "bsc", 101, 110, []string{splitToken}, depositAddrs)
		if err != nil {
			t.Fatalf("fail-safe fallback for deposits failed: %v", err)
		}
		outflows, err := s.ScanOutgoingRange(t.Context(), "bsc", 101, 110, []string{splitToken}, securityAddrs)
		if err != nil {
			t.Fatalf("fail-safe fallback for outflows failed: %v", err)
		}
		if len(deposits) != 1 || !strings.EqualFold(deposits[0].To, depositAddrs[333]) {
			t.Fatalf("fallback missed deposit: %+v", deposits)
		}
		if len(outflows) != 1 || !strings.EqualFold(outflows[0].From, securityAddrs[444]) {
			t.Fatalf("fallback missed outflow: %+v", outflows)
		}
		// M5: unfilteredUnsupportedTTL remembers the rejecting endpoint after ScanRange,
		// so ScanOutgoingRange jumps straight to sharded batches (1 unfiltered reject total, not 2!).
		if unfilteredRejects.Load() != 1 || shardedCalls.Load() != 6 { // 3 batches for deposits + 3 batches for outflows
			t.Fatalf("expected 1 unfiltered reject + 6 sharded calls, got rejects=%d sharded=%d",
				unfilteredRejects.Load(), shardedCalls.Load())
		}
	})
}

func TestParentHashHeadSecurityDedupAndReorgFullRescan(t *testing.T) {
	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = nil
	fixture.head = "0x6e" // 110
	fixture.blocks = map[uint64]any{
		110: map[string]any{"number": "0x6e", "hash": hashOf("A", 110), "parentHash": hashOf("A", 109)},
		111: map[string]any{"number": "0x6f", "hash": hashOf("A", 111), "parentHash": hashOf("A", 110)},
		112: map[string]any{"number": "0x70", "hash": hashOf("A", 112), "parentHash": hashOf("A", 111)},
		// Block 113 arrives on Fork B whose parentHash is B-112 != A-112 (reorg!)
		113: map[string]any{"number": "0x71", "hash": hashOf("B", 113), "parentHash": hashOf("B", 112)},
	}

	w, mock, _ := workerFixture(t, fixture)
	w.liveProgress = false
	w.recentReplay = false
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	var secRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		secRanges = append(secRanges, [2]uint64{from, to})
		return nil
	})

	runPass := func(cursor uint64) {
		t.Helper()
		w.resetChainPassCoverage("bsc")
		mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(cursor))
		if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
			t.Fatalf("scanChain failed: %v", err)
		}
	}

	// Pass 1 (head=110): full scan [1, 110].
	runPass(105)
	if len(secRanges) != 1 || secRanges[0] != [2]uint64{1, 110} {
		t.Fatalf("pass 1 = %v, want [[1 110]]", secRanges)
	}

	// Pass 2 (head=112, continuous A-110 <- A-111 <- A-112): delta [111, 112] only!
	now = now.Add(3 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x70" // 112
	fixture.mu.Unlock()
	runPass(107)
	if len(secRanges) != 2 || secRanges[1] != [2]uint64{111, 112} {
		t.Fatalf("pass 2 = %v, want delta [111 112]", secRanges)
	}
	if !w.securityCovered("bsc", 110) || !w.securityCovered("bsc", 112) {
		t.Fatal("delta pass lost security coverage")
	}

	// Pass 3 (head=113, broken parentHash B-112 != A-112): MUST trigger immediate full-window rescan [1, 113]!
	now = now.Add(3 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x71" // 113
	fixture.mu.Unlock()
	runPass(108)
	if len(secRanges) != 3 || secRanges[2] != [2]uint64{1, 113} {
		t.Fatalf("reorg pass = %v, want full-window rescan [1 113]", secRanges)
	}
}

func TestScannerJSONRPCBatchVerificationAndFallback(t *testing.T) {
	tr := testTransfer()
	makeBatchAwareServer := func(t *testing.T, rejectBatch bool) (*rpc.Pool, *atomic.Int64) {
		t.Helper()
		var httpPosts atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpPosts.Add(1)
			body, _ := io.ReadAll(r.Body)
			trimmed := bytes.TrimSpace(body)
			w.Header().Set("Content-Type", "application/json")
			handleOne := func(raw json.RawMessage) map[string]any {
				var req struct {
					ID     any               `json:"id"`
					Method string            `json:"method"`
					Params []json.RawMessage `json:"params"`
				}
				_ = json.Unmarshal(raw, &req)
				var res any
				switch req.Method {
				case "eth_chainId":
					res = "0x38"
				case "eth_blockNumber":
					res = "0x6e" // 110
				case "eth_getTransactionReceipt":
					res = map[string]any{
						"status": "0x1", "blockNumber": fmt.Sprintf("0x%x", tr.BlockNumber),
						"blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
						"logs": []evmLog{logFor(tr)},
					}
				case "eth_getBlockByNumber":
					var tag string
					if len(req.Params) > 0 {
						_ = json.Unmarshal(req.Params[0], &tag)
					}
					if tag == "finalized" || tag == "safe" {
						res = map[string]any{"number": "0x6e"}
					} else {
						res = map[string]any{
							"number": fmt.Sprintf("0x%x", tr.BlockNumber),
							"hash":   tr.BlockHash,
						}
					}
				}
				return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res}
			}
			if len(trimmed) > 0 && trimmed[0] == '[' {
				if rejectBatch {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"batch not supported"}}`))
					return
				}
				var batch []json.RawMessage
				_ = json.Unmarshal(trimmed, &batch)
				out := make([]map[string]any, len(batch))
				for i, item := range batch {
					out[i] = handleOne(item)
				}
				_ = json.NewEncoder(w).Encode(out)
				return
			}
			_ = json.NewEncoder(w).Encode(handleOne(trimmed))
		}))
		t.Cleanup(srv.Close)
		p := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		p.SetAutoBatch(true)
		return p, &httpPosts
	}

	t.Run("batch_compresses_processTransfer_to_2_RTTs_and_VerifyObserved_to_1_RTT", func(t *testing.T) {
		pool, posts := makeBatchAwareServer(t, false)
		if err := VerifyObservedTransfer(t.Context(), pool, tr); err != nil {
			t.Fatalf("VerifyObservedTransfer batch failed: %v", err)
		}
		if got := posts.Load(); got != 1 {
			t.Fatalf("VerifyObservedTransfer expected 1 batched HTTP RTT, got %d", got)
		}

		posts.Store(0)
		w, _, handler := workerFixture(t, newRPCFixture(tr))
		w.pools["bsc"] = pool
		if err := w.processTransfer(t.Context(), pool, w.chains[0], tr, 6); err != nil {
			t.Fatalf("processTransfer batch failed: %v", err)
		}
		if len(handler.processed) != 1 {
			t.Fatalf("expected 1 credited transfer, got %d", len(handler.processed))
		}
		// 1 batch (receipt+block+finalized+head) + 1 live post-finality canonical recheck = 2 HTTP RTTs (down from 5)!
		if got := posts.Load(); got != 2 {
			t.Fatalf("processTransfer expected 2 HTTP RTTs (batch + live canonical recheck), got %d", got)
		}
	})

	t.Run("transparent_fallback_when_node_rejects_batch", func(t *testing.T) {
		pool, _ := makeBatchAwareServer(t, true)
		w, _, handler := workerFixture(t, newRPCFixture(tr))
		w.pools["bsc"] = pool
		if err := w.processTransfer(t.Context(), pool, w.chains[0], tr, 6); err != nil {
			t.Fatalf("processTransfer batch fallback failed: %v", err)
		}
		if len(handler.processed) != 1 {
			t.Fatalf("fallback failed to credit transfer: got %d", len(handler.processed))
		}
	})
}

func TestReconcileBug2FastChainCooldownRPCErrorBackoffAndConcurrency(t *testing.T) {
	t.Run("rpc_error_backoff_only_on_errors_and_clears_on_success", func(t *testing.T) {
		tr := testTransfer()
		tr.Chain = "polygon"
		obs := depositObservation{
			chain: "polygon", txHash: tr.TxHash, logIndex: tr.LogIndex,
			from: tr.From, to: tr.To, token: tr.Token, amount: "1",
			blockNumber: tr.BlockNumber, blockHash: tr.BlockHash, status: "pending",
		}
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		w := &Worker{clock: func() time.Time { return now }}

		// Healthy pending observation is never backed off.
		if w.inReconcileRPCBackoff(obs, now) {
			t.Fatal("fresh pending observation must not be in RPC error backoff")
		}
		// 1st RPC error -> 5s backoff.
		w.noteReconcileRPCError(obs, now)
		if !w.inReconcileRPCBackoff(obs, now.Add(4*time.Second)) {
			t.Fatal("1st RPC error should back off for 5s")
		}
		if w.inReconcileRPCBackoff(obs, now.Add(5*time.Second)) {
			t.Fatal("1st RPC error backoff should expire at 5s")
		}
		// 2nd RPC error -> 10s backoff.
		w.noteReconcileRPCError(obs, now.Add(5*time.Second))
		if !w.inReconcileRPCBackoff(obs, now.Add(14*time.Second)) {
			t.Fatal("2nd RPC error should back off for 10s")
		}
		// RPC recovery clears backoff immediately.
		w.clearReconcileRPCError(obs)
		if w.inReconcileRPCBackoff(obs, now.Add(6*time.Second)) {
			t.Fatal("clearReconcileRPCError did not clear backoff immediately")
		}
	})

	t.Run("concurrent_reconcile_singleflight_under_race", func(t *testing.T) {
		token := testTransfer().Token
		fromAddr := testTransfer().From
		toAddr := testTransfer().To
		blkHashEth := "0x" + strings.Repeat("71", 32)
		blkHashBSC := "0x" + strings.Repeat("81", 32)

		var ethHeads, ethSafes, ethBlocks atomic.Int64
		var bscHeads, bscFins, bscBlocks atomic.Int64

		makeChainRPC := func(chainIDHex, blkHash string, heads, tags, blocks *atomic.Int64, receipts map[string]any) *rpc.Pool {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Method string            `json:"method"`
					Params []json.RawMessage `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				w.Header().Set("Content-Type", "application/json")
				var res any
				switch req.Method {
				case "eth_chainId":
					res = chainIDHex
				case "eth_blockNumber":
					heads.Add(1)
					time.Sleep(15 * time.Millisecond) // widen overlap window to prove singleflight
					res = "0x3e8"
				case "eth_getTransactionReceipt":
					var h string
					_ = json.Unmarshal(req.Params[0], &h)
					res = receipts[h]
				case "eth_getBlockByNumber":
					var tag string
					_ = json.Unmarshal(req.Params[0], &tag)
					if tag == "safe" || tag == "finalized" {
						tags.Add(1)
						time.Sleep(15 * time.Millisecond)
						res = map[string]any{"number": "0x3e8"}
					} else {
						blocks.Add(1)
						time.Sleep(15 * time.Millisecond)
						res = map[string]any{"number": tag, "hash": blkHash}
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
			}))
			t.Cleanup(srv.Close)
			return rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		}

		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		mock.MatchExpectationsInOrder(false)

		ethReceipts := map[string]any{}
		bscReceipts := map[string]any{}
		var obs []depositObservation
		for i := range 6 {
			ethTx := fmt.Sprintf("0x%064x", 0x3000+i)
			ethTr := Transfer{Chain: "ethereum", TxHash: ethTx, LogIndex: 0, From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000), BlockNumber: 101, BlockHash: blkHashEth}
			ethReceipts[ethTx] = map[string]any{"status": "0x1", "blockNumber": "0x65", "blockHash": blkHashEth, "transactionHash": ethTx, "logs": []evmLog{logFor(ethTr)}}
			obs = append(obs, depositObservation{chain: "ethereum", txHash: ethTx, logIndex: 0, from: fromAddr, to: toAddr, token: token, amount: "1", blockNumber: 101, blockHash: blkHashEth, status: "pending"})
			expectObservationUpdate(mock, ethTr, "pending", "", "pending", "").WillReturnResult(sqlmock.NewResult(0, 1))

			bscTx := fmt.Sprintf("0x%064x", 0x4000+i)
			bscTr := Transfer{Chain: "bsc", TxHash: bscTx, LogIndex: 0, From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000), BlockNumber: 201, BlockHash: blkHashBSC}
			bscReceipts[bscTx] = map[string]any{"status": "0x1", "blockNumber": "0xc9", "blockHash": blkHashBSC, "transactionHash": bscTx, "logs": []evmLog{logFor(bscTr)}}
			obs = append(obs, depositObservation{chain: "bsc", txHash: bscTx, logIndex: 0, from: fromAddr, to: toAddr, token: token, amount: "1", blockNumber: 201, blockHash: blkHashBSC, status: "pending"})
			expectObservationUpdate(mock, bscTr, "pending", "", "pending", "").WillReturnResult(sqlmock.NewResult(0, 1))
		}

		handler := &recordingHandler{}
		w := &Worker{
			db:      db,
			handler: handler,
			pools: map[string]*rpc.Pool{
				"ethereum": makeChainRPC("0x1", blkHashEth, &ethHeads, &ethSafes, &ethBlocks, ethReceipts),
				"bsc":      makeChainRPC("0x38", blkHashBSC, &bscHeads, &bscFins, &bscBlocks, bscReceipts),
			},
			chains: []ChainConfig{
				{Chain: "ethereum", Tokens: []string{token}, Confirmations: 12, Decimals: map[string]int{token: 6}},
				{Chain: "bsc", Tokens: []string{token}, Confirmations: 5, Decimals: map[string]int{token: 6}},
			},
		}
		if err := w.reconcile(t.Context(), obs); err != nil {
			t.Fatalf("concurrent reconcile failed: %v", err)
		}
		if len(handler.processed) != 12 {
			t.Fatalf("expected 12 credited transfers, got %d", len(handler.processed))
		}
		if ethHeads.Load() != 1 || ethSafes.Load() != 1 || ethBlocks.Load() != 1 {
			t.Fatalf("ethereum singleflight missed: heads=%d safes=%d blocks=%d, want 1,1,1",
				ethHeads.Load(), ethSafes.Load(), ethBlocks.Load())
		}
		if bscHeads.Load() != 1 || bscFins.Load() != 1 || bscBlocks.Load() != 1 {
			t.Fatalf("bsc singleflight missed: heads=%d finalized=%d blocks=%d, want 1,1,1",
				bscHeads.Load(), bscFins.Load(), bscBlocks.Load())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

// Regression test for [C2]: unfiltered eth_getLogs MUST verify syncWitness even
// when len(logs) > 0, and MUST refuse silently truncated responses (>= threshold)
// by falling back to sharded 200-address filters.
func TestUnfilteredGetLogsLagWitnessAndSilentTruncationFallback(t *testing.T) {
	depositAddrs := splitRecipients(500)
	depLog := splitLog(0, 105, depositAddrs[333])

	t.Run("lagging_node_with_non_empty_logs_is_rejected_by_syncWitness", func(t *testing.T) {
		var headProbes atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string          `json:"method"`
				Params []getLogsParams `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "eth_blockNumber" {
				headProbes.Add(1)
				// Node only synced to block 105, missing blocks 106..110!
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x69"}`)) // 105 < 110
				return
			}
			if len(req.Params) == 1 && len(req.Params[0].Topics) == 1 {
				// Non-empty answer from earlier block 105 — old code skipped syncWitness!
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []evmLog{depLog}})
				return
			}
			// Also fail sharded fallback with empty/stale so ScanRange must return an error.
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []evmLog{}})
		}))
		t.Cleanup(srv.Close)

		s := NewEVMScanner(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
		if _, err := s.ScanRange(t.Context(), "bsc", 101, 110, []string{splitToken}, depositAddrs); err == nil {
			t.Fatal("lagging node returning non-empty unfiltered logs must fail syncWitness")
		}
		if headProbes.Load() == 0 {
			t.Fatal("unfiltered eth_getLogs did not probe syncWitness when len(logs) > 0")
		}
	})

	t.Run("silent_truncation_threshold_falls_back_to_sharded_batches", func(t *testing.T) {
		prevCap := unfilteredGetLogsMaxResults
		unfilteredGetLogsMaxResults = 5
		t.Cleanup(func() { unfilteredGetLogsMaxResults = prevCap })

		var unfilteredCalls, shardedCalls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string          `json:"method"`
				Params []getLogsParams `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "eth_blockNumber" {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
				return
			}
			filter := req.Params[0]
			if len(filter.Topics) == 1 {
				unfilteredCalls.Add(1)
				// Return 5 noise logs (reaching truncation threshold) missing depLog!
				noise := make([]evmLog, 5)
				for i := range noise {
					noise[i] = splitLog(i, 102, fmt.Sprintf("0x%040x", 0xaaaa+i))
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": noise})
				return
			}
			shardedCalls.Add(1)
			matched := []evmLog{}
			for _, topic := range filter.Topics[2] {
				if s, ok := topic.(string); ok && strings.EqualFold(s, padTopic(depositAddrs[333])) {
					matched = append(matched, depLog)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
		}))
		t.Cleanup(srv.Close)

		s := NewEVMScanner(rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()))
		got, err := s.ScanRange(t.Context(), "bsc", 101, 110, []string{splitToken}, depositAddrs)
		if err != nil {
			t.Fatalf("truncation fallback failed: %v", err)
		}
		if len(got) != 1 || !strings.EqualFold(got[0].To, depositAddrs[333]) {
			t.Fatalf("truncation fallback lost real deposit: %+v", got)
		}
		if unfilteredCalls.Load() != 1 || shardedCalls.Load() != 3 {
			t.Fatalf("expected 1 truncated unfiltered + 3 sharded calls, got unfiltered=%d sharded=%d",
				unfilteredCalls.Load(), shardedCalls.Load())
		}
	})
}

// Regression test for [C3]: mid-batch reorg while CallBatch is in flight must
// NOT write pre-reorg batch header/finality into cache and MUST re-verify live.
func TestBatchVerifyTransferWithFinalityMidBatchReorgEpochSafety(t *testing.T) {
	tr := testTransfer()
	forkBHash := "0x" + strings.Repeat("ee", 32)
	cache := newReconcileBatchCache()
	var batchFired atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		trimmed := bytes.TrimSpace(body)
		w.Header().Set("Content-Type", "application/json")
		if len(trimmed) > 0 && trimmed[0] == '[' {
			// Simulate a concurrent worker detecting a reorg mid-flight!
			cache.mu.Lock()
			cache.chainLocked("bsc").resetForReorg()
			cache.mu.Unlock()
			batchFired.Store(true)
			var batch []struct {
				ID     any               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(trimmed, &batch)
			out := make([]map[string]any, len(batch))
			for i, req := range batch {
				var res any
				switch req.Method {
				case "eth_getTransactionReceipt":
					res = map[string]any{
						"status": "0x1", "blockNumber": fmt.Sprintf("0x%x", tr.BlockNumber),
						"blockHash": tr.BlockHash, "transactionHash": tr.TxHash,
						"logs": []evmLog{logFor(tr)},
					}
				case "eth_getBlockByNumber":
					var tag string
					_ = json.Unmarshal(req.Params[0], &tag)
					if tag == "finalized" {
						res = map[string]any{"number": "0x6e"}
					} else {
						// Stale pre-reorg fork A hash returned in the batch!
						res = map[string]any{"number": fmt.Sprintf("0x%x", tr.BlockNumber), "hash": tr.BlockHash}
					}
				case "eth_blockNumber":
					res = "0x6e"
				}
				out[i] = map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res}
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		// Live post-reorg single-call verification sees Fork B hash (stale tr.BlockHash is non-canonical!).
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(trimmed, &req)
		res := any(map[string]any{"number": fmt.Sprintf("0x%x", tr.BlockNumber), "hash": forkBHash})
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(srv.Close)

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	pool.SetAutoBatch(true)
	_, _, _, final, verifyErr := batchVerifyTransferWithFinality(t.Context(), pool, "bsc", tr.TxHash, tr.BlockNumber, 5, false, cache)
	if !batchFired.Load() {
		t.Fatal("test did not exercise CallBatch path")
	}
	if !errors.Is(verifyErr, ErrNonCanonicalBlock) || final {
		t.Fatalf("mid-batch reorg must reject pre-reorg batch hash as ErrNonCanonicalBlock: final=%v err=%v", final, verifyErr)
	}
}

// Regression test for [C4]: confirmed heights in processScanRange MUST always
// run securityRange even if runHeadSecurityWindow already verified [1, head].
func TestProcessScanRangeAlwaysRunsSecurityRangeAtConfirmedHeights(t *testing.T) {
	hashOf := func(n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("c4-%d", n))))
	}
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = nil
	fixture.head = "0x6e" // 110
	fixture.blocks = map[uint64]any{
		110: map[string]any{"number": "0x6e", "hash": hashOf(110), "parentHash": hashOf(109)},
	}
	w, mock, _ := workerFixture(t, fixture)
	w.liveProgress = false
	w.recentReplay = false

	var secRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		secRanges = append(secRanges, [2]uint64{from, to})
		return nil
	})
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(100))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).WithArgs("bsc", int64(105)).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
		t.Fatalf("scanChain failed: %v", err)
	}
	// Must invoke securityRange BOTH for head window [1,110] AND for confirmed [101,105]!
	if len(secRanges) != 2 || secRanges[0] != [2]uint64{1, 110} || secRanges[1] != [2]uint64{101, 105} {
		t.Fatalf("confirmed range [101,105] skipped securityRange: got %v", secRanges)
	}
}

// Regression test for [M1]: an older small gap overlapping [previous+1, through]
// must NOT swallow unrecorded blocks when fast-forwarding a lagging replay.
func TestPrepareRecentReplayOldSmallGapDoesNotSwallowUnrecordedBlocks(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	w := &Worker{
		db:      db,
		cursor:  NewCursorStore(db),
		handler: &recordingHandler{},
	}
	w.SetRecentReplayConfig(time.Second, 2000, 100)
	// Seed an old tiny gap [101, 110] — leaves [111, 83500] unrecorded!
	w.noteSecurityGaps("plasma", []securityGap{{From: 101, To: 110}})

	prev := recentReplayState{Through: 100, Next: 101, After: -1}
	encoded, _ := json.Marshal(prev)
	mock.ExpectQuery(`SELECT last_signature, updated_at`).
		WithArgs(recentReplayPrefix + "plasma").
		WillReturnRows(sqlmock.NewRows([]string{"last_signature", "updated_at"}).AddRow(string(encoded), time.Now().Add(-time.Hour)))

	wantNext := uint64(84500 - 2000/2 + 1) // 83501
	wantState := recentReplayState{Through: 84500, Next: wantNext, After: -1}
	oldGapsJSON, _ := json.Marshal([]securityGap{{From: 101, To: 110}})
	mergedGapsJSON, _ := json.Marshal([]securityGap{{From: 101, To: wantNext - 1}})

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1 FOR UPDATE`).
		WithArgs(SecurityGapPrefix + "plasma").
		WillReturnRows(sqlmock.NewRows([]string{"last_signature"}).AddRow(string(oldGapsJSON)))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs(SecurityGapPrefix+"plasma", int64(wantNext-1), string(mergedGapsJSON)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs(recentReplayPrefix+"plasma", int64(wantNext-1), replayStateArgument{wantState}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	got, err := w.prepareRecentReplay(t.Context(), "plasma", 84500, 100, []string{testTransfer().To})
	if err != nil {
		t.Fatalf("prepareRecentReplay failed: %v", err)
	}
	if got == nil || *got != wantState {
		t.Fatalf("got=%+v want=%+v", got, wantState)
	}
	if !w.blockInRecordedSecurityGap("plasma", 50000) {
		t.Fatal("unrecorded gap block 50000 was swallowed")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Regression test for [M2]: acquireLockSlot keeps concurrent session advisory
// locks below db.MaxOpenConnections so business queries never deadlock.
func TestAdvisoryLockSlotBoundsBelowMaxOpenConns(t *testing.T) {
	pg := &scannerMockPG{}
	db := sql.OpenDB(pg)
	db.SetMaxOpenConns(3) // limit = 3 - max(1, 0) = 2 (reserves 1 conn for SQL)
	t.Cleanup(func() { _ = db.Close() })
	w := &Worker{db: db}

	rel1, err := w.acquireLockSlot(t.Context())
	if err != nil {
		t.Fatalf("slot 1 failed: %v", err)
	}
	rel2, err := w.acquireLockSlot(t.Context())
	if err != nil {
		rel1()
		t.Fatalf("slot 2 failed: %v", err)
	}
	shortCtx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if _, err := w.acquireLockSlot(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		rel1()
		rel2()
		t.Fatalf("3rd concurrent lock slot should wait below MaxOpenConns=3, got %v", err)
	}
	rel1()
	rel3, err := w.acquireLockSlot(t.Context())
	if err != nil {
		rel2()
		t.Fatalf("slot after release failed: %v", err)
	}
	rel2()
	rel3()
}

// Regression test for [M3]: retryPending excludes RPC-backed-off chains and
// individual backed-off observations from LIMIT 50 so healthy chains never starve.
func TestRetryPendingExcludesBackedOffChainsAndRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	w := &Worker{db: db, clock: func() time.Time { return now }}
	w.noteReconcileChainRPCError("plasma", now)
	w.noteReconcileRPCError(depositObservation{
		chain: "bsc", txHash: "0x" + strings.Repeat("aa", 32), logIndex: 2, status: "pending",
	}, now)

	mock.ExpectQuery(`(?s)WHERE status = 'pending'.*AND NOT \(chain = ANY\(\$1\)\).*AND NOT \(\(chain \|\| '\|' \|\| lower\(tx_hash\) \|\| '\|' \|\| log_index::text\) = ANY\(\$2\)\).*LIMIT 50`).
		WithArgs(`{"plasma"}`, fmt.Sprintf(`{"bsc|0x%s|2"}`, strings.Repeat("aa", 32))).
		WillReturnRows(observationRows())

	if err := w.retryPending(t.Context()); err != nil {
		t.Fatalf("retryPending failed: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Regression test for [M4] & [m3]: doFlight isolates leader cancellation from
// healthy followers, separates requireTS keys, and cleans up on panic.
func TestReconcileBatchCacheDoFlightIndependentCtxAndPanicCleanup(t *testing.T) {
	cache := newReconcileBatchCache()
	started := make(chan struct{})
	release := make(chan struct{})
	var leaderCalls atomic.Int64

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	leaderErrCh := make(chan error, 1)
	go func() {
		_, _, err := cache.doFlight(leaderCtx, "head:bsc", func(callCtx context.Context) (any, error) {
			leaderCalls.Add(1)
			close(started)
			select {
			case <-release:
				return uint64(999), nil
			case <-callCtx.Done():
				return nil, callCtx.Err()
			}
		})
		leaderErrCh <- err
	}()
	<-started

	followerValCh := make(chan any, 1)
	followerErrCh := make(chan error, 1)
	go func() {
		v, _, err := cache.doFlight(t.Context(), "head:bsc", func(context.Context) (any, error) {
			leaderCalls.Add(1)
			return uint64(0), nil
		})
		followerValCh <- v
		followerErrCh <- err
	}()
	time.Sleep(15 * time.Millisecond)

	// Cancel leader ONLY; healthy follower MUST still receive the shared result!
	cancelLeader()
	if err := <-leaderErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected leader context.Canceled, got %v", err)
	}
	close(release)
	if err := <-followerErrCh; err != nil {
		t.Fatalf("healthy follower was aborted by leader cancel: %v", err)
	}
	if got := <-followerValCh; got != uint64(999) {
		t.Fatalf("follower val = %v, want 999", got)
	}
	if leaderCalls.Load() != 1 {
		t.Fatalf("expected single shared flight, got %d", leaderCalls.Load())
	}

	// Panic inside flight must recover and unblock cleanly via defer without deadlock.
	_, _, panicErr := cache.doFlight(t.Context(), "panic:key", func(context.Context) (any, error) {
		panic("boom")
	})
	if panicErr == nil || !strings.Contains(panicErr.Error(), "boom") {
		t.Fatalf("expected recovered panic error, got %v", panicErr)
	}
}
