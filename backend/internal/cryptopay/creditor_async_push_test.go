package cryptopay

import (
	"context"
	"encoding/json"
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
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/stretchr/testify/require"
)

type slowPushNotifier struct {
	delay     time.Duration
	blockCh   chan struct{}
	panicOnce atomic.Bool
	mu        sync.Mutex
	calls     int
	lastGroup string
	hadCancel bool
}

func (n *slowPushNotifier) PushToUser(ctx context.Context, _ int64, _, _, group string) error {
	if n.panicOnce.CompareAndSwap(true, false) {
		panic("simulated notifier panic")
	}
	if n.blockCh != nil {
		select {
		case <-n.blockCh:
		case <-ctx.Done():
			n.mu.Lock()
			n.hadCancel = true
			n.mu.Unlock()
			return ctx.Err()
		}
	}
	if n.delay > 0 {
		select {
		case <-time.After(n.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	n.mu.Lock()
	n.calls++
	n.lastGroup = group
	n.mu.Unlock()
	return nil
}

func (n *slowPushNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.calls
}

func TestDepositCreditorAsyncPushNonBlockingAndGracefulDrain(t *testing.T) {
	creditor, host, req := newCreditTest(t)
	notifier := &slowPushNotifier{delay: 200 * time.Millisecond}
	creditor.SetUserPushNotifier(notifier)

	start := time.Now()
	require.NoError(t, creditor.CreditDeposit(t.Context(), req))
	elapsed := time.Since(start)
	require.Less(t, elapsed, 100*time.Millisecond, "CreditDeposit must not block on slow external push HTTP")
	require.Equal(t, req.CreditUSDT, host.user(req.UserID).Balance)

	// Graceful Close drains all queued notifications and is idempotent.
	creditor.Close()
	creditor.Close()
	require.Equal(t, 1, notifier.count(), "Close must drain queued user push notifications")

	// Enqueue after Close is a safe no-op.
	creditor.enqueueUserPush(req.UserID, "after-close", "body", "group", "deposit")
	require.Equal(t, 1, notifier.count())
}

func TestDepositCreditorAsyncPushQueueFullAndPanicSafety(t *testing.T) {
	blockCh := make(chan struct{})
	notifier := &slowPushNotifier{blockCh: blockCh}
	notifier.panicOnce.Store(true)

	creditor := &DepositCreditor{
		pushCap:     2,
		pushWorkers: 1,
		pushTimeout: 2 * time.Second,
	}
	creditor.SetUserPushNotifier(notifier)

	// First job panics (recovered), second job blocks worker, next 2 fill queue, rest drop non-blockingly.
	start := time.Now()
	for i := 0; i < 10; i++ {
		creditor.enqueueUserPush(int64(i+1), "title", "body", "cryptopay-deposit", "deposit")
	}
	require.Less(t, time.Since(start), 50*time.Millisecond, "full push queue must drop without blocking caller")

	close(blockCh)
	creditor.Close()
	// Worker recovered from job 0's panic and delivered the remaining queued jobs cleanly.
	require.GreaterOrEqual(t, notifier.count(), 1, "worker must survive notifier panic and drain queued pushes")
}

func TestSharedOrderMatcherReusesScannerVerifiedFinalityProof(t *testing.T) {
	var rpcCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpcCalls.Add(1)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_chainId":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x38"}`))
		case "eth_blockNumber":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x6e"}`)) // 110
		case "eth_getBlockByNumber":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"number":"0x64"}}`)) // finalized=100 < 101 (not final)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	token := "0x55d398326f99059ff775485246999027b3197955"
	sharedAddr := "0x1111111111111111111111111111111111111111"
	blockHash := "0x" + strings.Repeat("ab", 32)
	txHash := "0x" + strings.Repeat("cd", 32)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	cfg := makeSharedTestCfg(t, sharedAddr)
	svc := &Service{
		db:     db,
		config: cfg,
		pools:  map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())},
	}
	matcher := newSharedOrderMatcher(svc, cfg, nil)
	tr := scanner.Transfer{
		Chain:          ChainBSC,
		TxHash:         txHash,
		LogIndex:       0,
		From:           "0x2222222222222222222222222222222222222222",
		To:             sharedAddr,
		Token:          token,
		Amount:         big.NewInt(10_000_000),
		BlockNumber:    101,
		BlockHash:      blockHash,
		BlockTimestamp: time.Now().UTC(),
	}

	// Positive: valid scanner finality proof skips redundant verifySharedFinality RPCs (0 RPC calls!).
	// Seed sharedAddrCache once via query, then stop right at BeginTx by returning a sentinel error.
	mock.ExpectQuery(`SELECT lower\(receive_address\), lower\(token_contract\), 1`).
		WillReturnRows(sqlmock.NewRows([]string{"addr", "contract", "active"}).AddRow(sharedAddr, token, 1))
	mock.ExpectBegin().WillReturnError(context.Canceled)
	proofCtx := scanner.WithVerifiedFinality(t.Context(), ChainBSC, 101, blockHash, uint64(requiredSharedConfirmations(ChainBSC, cfg)))
	_, err = matcher.Process(proofCtx, tr, 18)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, rpcCalls.Load(), "valid scanner finality proof must skip redundant live RPC verification")
	require.NoError(t, mock.ExpectationsWereMet())

	// Negative 1: mismatched blockHash must NOT reuse proof and MUST verify live (calls RPC).
	badHashCtx := scanner.WithVerifiedFinality(t.Context(), ChainBSC, 101, "0x"+strings.Repeat("ff", 32), uint64(requiredSharedConfirmations(ChainBSC, cfg)))
	mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 1))
	credited, err := matcher.Process(badHashCtx, tr, 18)
	require.NoError(t, err)
	require.False(t, credited)
	require.Greater(t, rpcCalls.Load(), int64(0), "mismatched blockHash proof must fail closed and verify live")

	// Negative 2: insufficient confirmation depth in proof must NOT bypass requiredSharedConfirmations.
	rpcCalls.Store(0)
	lowConfCtx := scanner.WithVerifiedFinality(t.Context(), ChainBSC, 101, blockHash, uint64(requiredSharedConfirmations(ChainBSC, cfg)-1))
	mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE crypto_shared_orders`).WillReturnResult(sqlmock.NewResult(0, 1))
	credited, err = matcher.Process(lowConfCtx, tr, 18)
	require.NoError(t, err)
	require.False(t, credited)
	require.Greater(t, rpcCalls.Load(), int64(0), "under-confirmed proof must fail closed and verify live")
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression test for [C1]: concurrent depositScanObserver callbacks across all
// 7 EVM chains must never trigger concurrent map writes on history.
type noopNetworkStatusStore struct{}

func (noopNetworkStatusStore) load(context.Context, []string) (map[string]networkStatusSnapshot, error) {
	return nil, nil
}
func (noopNetworkStatusStore) save(context.Context, string, networkStatusSnapshot, time.Duration) error {
	return nil
}

func TestDepositNetworkMonitorObserverConcurrentMapSafety(t *testing.T) {
	now := time.Now()
	mon := newDepositNetworkMonitor(noopNetworkStatusStore{}, func() time.Time { return now })
	obs := mon.observer("fp-concurrent-test")
	require.NotNil(t, obs)

	var wg sync.WaitGroup
	for _, chain := range evmChains {
		ch := chain
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := uint64(1); r <= 50; r++ {
				obs(scanner.DepositScanObservation{
					Chain:         ch,
					Round:         r,
					At:            now.Add(time.Duration(r) * time.Second),
					ConfirmedHead: 1000 + r,
					CursorBefore:  999 + r,
					Cursor:        1000 + r,
					CanMeasure:    true,
				})
			}
		}()
	}
	wg.Wait()
}

// Regression test for [m1]: DepositCreditor.Close bounds drain time and cancels
// hung external HTTP pushes so Service.Close never stalls indefinitely.
func TestDepositCreditorCloseTimeoutCancelsHungPush(t *testing.T) {
	blockCh := make(chan struct{})
	defer close(blockCh)
	notifier := &slowPushNotifier{blockCh: blockCh}
	creditor := &DepositCreditor{
		pushCap:          4,
		pushWorkers:      1,
		pushTimeout:      10 * time.Second,
		pushCloseTimeout: 80 * time.Millisecond,
	}
	creditor.SetUserPushNotifier(notifier)
	creditor.enqueueUserPush(42, "hung", "body", "cryptopay-deposit", "deposit")

	start := time.Now()
	creditor.Close()
	require.Less(t, time.Since(start), time.Second, "Close must enforce bounded drain timeout")
	notifier.mu.Lock()
	canceled := notifier.hadCancel
	notifier.mu.Unlock()
	require.True(t, canceled, "Close timeout must cancel in-flight push context")
}
