package scanner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

func TestChainPauseDelayGrowsAndIsCapped(t *testing.T) {
	interval := 5 * time.Second
	if got := chainPauseDelay(0, interval); got != 0 {
		t.Fatalf("no failures, no delay: %v", got)
	}
	if got := chainPauseDelay(1, interval); got != 0 {
		t.Fatalf("the first failure is not delayed (scanAll already retries once): %v", got)
	}
	within := func(got, want time.Duration) bool { // +-20% jitter
		return got >= want-want/5 && got <= want+want/5
	}
	for failures, want := range map[int]time.Duration{2: 5 * time.Second, 3: 10 * time.Second, 4: 20 * time.Second, 5: 40 * time.Second} {
		for i := 0; i < 50; i++ {
			if got := chainPauseDelay(failures, interval); !within(got, want) {
				t.Fatalf("failures=%d delay=%v, want about %v", failures, got, want)
			}
		}
	}
	for _, failures := range []int{6, 7, 20, 1000} {
		for i := 0; i < 50; i++ {
			if got := chainPauseDelay(failures, interval); !within(got, maxChainPause) {
				t.Fatalf("failures=%d delay=%v must stay near the %v cap", failures, got, maxChainPause)
			}
		}
	}
	if got := chainPauseDelay(3, 0); got == 0 {
		t.Fatal("a worker without an interval still paces stalled chains")
	}
}

func TestHeadStageFailedOnlyMatchesTheHeadLookup(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"head", stageErr("polygon", "head", 0, 0, boom), true},
		{"head joined with others", errors.Join(stageErr("polygon", "security", 1, 2, boom), stageErr("polygon", "head", 0, 0, boom)), true},
		{"deposit", stageErr("polygon", "deposit", 1, 2, boom), false},
		{"security", stageErr("polygon", "security", 1, 2, boom), false},
	} {
		if got := headStageFailed(tc.err); got != tc.want {
			t.Errorf("%s: headStageFailed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// chainAt builds the per-pass coverage a scan of `polygon` leaves behind: the
// cursor it started from and the head it saw.
func chainAt(w *Worker, head, startCursor uint64) ChainConfig {
	w.noteHead("polygon", head)
	w.noteCursor("polygon", startCursor)
	return ChainConfig{Chain: "polygon", Confirmations: 5}
}

func TestForwardStalledNeedsPendingWorkAndNoProgress(t *testing.T) {
	w := &Worker{}
	chain := chainAt(w, 1000, 100) // confirmed head 995, cursor 100: 895 blocks waiting
	if !w.forwardStalled(chain) {
		t.Fatal("blocks were waiting and the cursor did not move")
	}
	w.noteCursor("polygon", 150) // the pass moved it, then failed later
	if w.forwardStalled(chain) {
		t.Fatal("a pass that advanced the cursor is progress, not a stall")
	}

	caughtUp := &Worker{}
	chain = chainAt(caughtUp, 1000, 995) // nothing beyond the cursor
	if caughtUp.forwardStalled(chain) {
		t.Fatal("a caught-up chain has nothing to stall on")
	}

	blind := &Worker{} // never learned its head or cursor this pass
	if blind.forwardStalled(ChainConfig{Chain: "polygon", Confirmations: 5}) {
		t.Fatal("without evidence of waiting work there is no stall")
	}
}

func TestNoteChainPassPausesAfterRepeatedStallsOnly(t *testing.T) {
	w := &Worker{interval: 5 * time.Second}
	chain := chainAt(w, 1000, 100)
	now := time.Date(2026, 11, 24, 2, 0, 0, 0, time.UTC)
	stalled := stageErr("polygon", "deposit", 101, 200, errors.New("rpc down"))

	w.noteChainPass(chain, stalled, now)
	if _, paused := w.forwardPause("polygon", now); paused {
		t.Fatal("one stall must not pause the forward scan")
	}
	w.noteChainPass(chain, stalled, now)
	if _, paused := w.forwardPause("polygon", now); !paused {
		t.Fatal("the second consecutive stall must pause it")
	}
	if _, paused := w.forwardPause("polygon", now.Add(2*time.Minute)); paused {
		t.Fatal("a pause is bounded by the cap and must lapse")
	}
	if _, paused := w.forwardPause("bsc", now); paused {
		t.Fatal("pausing one chain must not touch another")
	}
	// A batch-level security failure that holds the cursor is a stall too, whatever its stage label says.
	other := &Worker{interval: 5 * time.Second}
	chain = chainAt(other, 1000, 100)
	for i := 0; i < 2; i++ {
		other.noteChainPass(chain, stageErr("polygon", "security", 101, 200, errors.New("guard unavailable")), now)
	}
	if _, paused := other.forwardPause("polygon", now); !paused {
		t.Fatal("a security-stage failure that froze the cursor must pause the chain")
	}
	// recovery clears the streak completely, so the next stall starts from zero again
	w.noteChainPass(chain, nil, now)
	w.noteChainPass(chain, stalled, now)
	if _, paused := w.forwardPause("polygon", now); paused {
		t.Fatal("a successful pass must reset the stall streak")
	}
}

func TestNoteChainPassIgnoresFailuresThatLeftTheCursorFree(t *testing.T) {
	now := time.Now()
	// caught up: head-window and replay failures are not a stall
	w := &Worker{interval: 5 * time.Second}
	chain := chainAt(w, 1000, 995)
	for i := 0; i < 6; i++ {
		w.noteChainPass(chain, stageErr("polygon", "replay", 1, 2, errors.New("late replay failed")), now)
		w.noteChainPass(chain, stageErr("polygon", "security", 1, 2, errors.New("head window failed")), now)
	}
	if _, paused := w.forwardPause("polygon", now); paused {
		t.Fatal("failures on a chain with nothing to move must never pause it")
	}
	// work was waiting but the pass moved the cursor before failing: progress
	progressed := &Worker{interval: 5 * time.Second}
	chain = chainAt(progressed, 1000, 100)
	progressed.noteCursor("polygon", 300)
	for i := 0; i < 6; i++ {
		progressed.noteChainPass(chain, stageErr("polygon", "deposit", 301, 400, errors.New("timed out after progress")), now)
	}
	if _, paused := progressed.forwardPause("polygon", now); paused {
		t.Fatal("a pass that advanced the cursor must not be treated as a stall")
	}
	// a failed head lookup says nothing about the forward scan: the pass never reached it
	blind := &Worker{interval: 5 * time.Second}
	for i := 0; i < 6; i++ {
		blind.noteChainPass(ChainConfig{Chain: "polygon", Confirmations: 5}, stageErr("polygon", "head", 0, 0, errors.New("no head")), now)
	}
	if _, paused := blind.forwardPause("polygon", now); paused {
		t.Fatal("head lookup failures alone must never pause the forward scan")
	}
}

// The Polygon incident: a rate limited head call about once a minute renewed the
// pause on every tick, so the pause never lapsed and the forward scan - which the
// head stage does not feed - starved for hours. A failed head lookup is neutral: it
// must leave an active pause exactly as it is and let it lapse on schedule.
func TestHeadLookupFailuresDoNotRenewAnActivePause(t *testing.T) {
	w := &Worker{interval: 5 * time.Second}
	chain := chainAt(w, 1000, 100)
	now := time.Date(2026, 11, 24, 2, 0, 0, 0, time.UTC)
	stalled := stageErr("polygon", "deposit", 101, 200, errors.New("rpc down"))
	w.noteChainPass(chain, stalled, now)
	w.noteChainPass(chain, stalled, now)
	w.replayMu.Lock()
	before := *w.chainPause["polygon"]
	w.replayMu.Unlock()

	for i := 0; i < 30; i++ {
		headFailure := stageErr("polygon", "head", 0, 0, errors.New("HTTP 429"))
		w.noteChainPass(chain, headFailure, now.Add(time.Duration(i)*time.Second))
		w.noteChainPass(chain, errors.Join(headFailure, stageErr("polygon", "observe", 0, 0, errors.New("429"))), now.Add(time.Duration(i)*time.Second))
	}
	w.replayMu.Lock()
	after := *w.chainPause["polygon"]
	w.replayMu.Unlock()
	if after != before {
		t.Fatalf("head lookup failures changed the pause: %+v -> %+v", before, after)
	}
	if _, paused := w.forwardPause("polygon", before.next.Add(time.Millisecond)); paused {
		t.Fatal("the pause must lapse on schedule however often the head lookup fails meanwhile")
	}
	// a real forward stall after the pause lapsed still counts, as before
	w.noteChainPass(chain, stalled, before.next.Add(time.Second))
	w.replayMu.Lock()
	renewed := *w.chainPause["polygon"]
	w.replayMu.Unlock()
	if renewed.failures != before.failures+1 {
		t.Fatalf("a genuine forward stall must still extend the streak: %+v -> %+v", before, renewed)
	}
}

// A pass whose forward scan was skipped on purpose made no attempt: it must not
// count as one more failure (that would run the delay up to the cap within five
// ticks) and must not clear the pause either.
func TestSkippedForwardAttemptsDoNotChangeThePause(t *testing.T) {
	w := &Worker{interval: 5 * time.Second}
	chain := chainAt(w, 1000, 100)
	now := time.Date(2026, 11, 24, 2, 0, 0, 0, time.UTC)
	stalled := stageErr("polygon", "deposit", 101, 200, errors.New("rpc down"))
	w.noteChainPass(chain, stalled, now)
	w.noteChainPass(chain, stalled, now)
	w.replayMu.Lock()
	before := *w.chainPause["polygon"]
	w.replayMu.Unlock()

	skipped := stageErr("polygon", "deposit", 101, 995, &chainPausedError{failures: 2, wait: 3 * time.Second})
	for i := 0; i < 10; i++ {
		w.noteChainPass(chain, skipped, now.Add(time.Duration(i)*time.Second))
	}
	w.replayMu.Lock()
	after := *w.chainPause["polygon"]
	w.replayMu.Unlock()
	if after != before {
		t.Fatalf("skipped attempts changed the pause: %+v -> %+v", before, after)
	}
}

// End to end through the real pass loop. A chain whose forward scan keeps failing
// without moving the cursor stops spending requests on the forward batches, but
// its head stage still runs every pass and says so, manual scans always run, and
// one healthy pass resets everything.
func TestStalledForwardScanBacksOffWhileHeadStageAndManualScansKeepRunning(t *testing.T) {
	pg := &scannerMockPG{}
	w, fixture := scannerLockFixture(t, pg)
	setFailure := func(method string) {
		fixture.mu.Lock()
		fixture.httpFail = method
		fixture.mu.Unlock()
	}
	setFailure("eth_getLogs") // every forward batch is answered with HTTP 503
	timer := context.WithValue(t.Context(), periodicPassKey{}, true)

	for i := 0; i < 2; i++ {
		if err := w.RunOnce(timer); err == nil {
			t.Fatal("the failing forward scan must surface")
		}
	}
	logsWhileStalling := fixture.callCount("eth_getLogs")
	if logsWhileStalling == 0 {
		t.Fatal("the first attempts must really try the forward batches")
	}
	if _, paused := w.forwardPause("bsc", time.Now()); !paused {
		t.Fatal("two stalled passes must pause the forward scan")
	}

	// A timer pass now skips the forward batches - no more getLogs - but still
	// reads the head and reports the skipped attempt, so the chain stays visible
	// as failing instead of going quiet.
	headsBefore := fixture.callCount("eth_blockNumber")
	err := w.RunOnce(timer)
	var skipped *chainPausedError
	if !errors.As(err, &skipped) {
		t.Fatalf("a skipped forward attempt must be reported, got %v", err)
	}
	if got := fixture.callCount("eth_getLogs"); got != logsWhileStalling {
		t.Fatalf("a paused forward scan must not spend getLogs requests: %d -> %d", logsWhileStalling, got)
	}
	if fixture.callCount("eth_blockNumber") <= headsBefore {
		t.Fatal("the head stage must keep running while the forward scan waits")
	}

	// A manual scan is an operator asking to try now.
	if err := w.RunOnce(t.Context()); err == nil {
		t.Fatal("the manual scan runs and hits the failure")
	}
	if got := fixture.callCount("eth_getLogs"); got <= logsWhileStalling {
		t.Fatalf("manual scans must bypass the pause: getLogs %d -> %d", logsWhileStalling, got)
	}

	// Once the pause lapses and the node answers again, one pass clears everything.
	setFailure("")
	w.replayMu.Lock()
	w.chainPause["bsc"].next = time.Now().Add(-time.Second)
	w.replayMu.Unlock()
	if err := w.RunOnce(timer); err != nil {
		t.Fatalf("healthy pass: %v", err)
	}
	if _, paused := w.forwardPause("bsc", time.Now()); paused {
		t.Fatal("a successful pass must clear the pause")
	}
	w.replayMu.Lock()
	_, tracked := w.chainPause["bsc"]
	w.replayMu.Unlock()
	if tracked {
		t.Fatal("a successful pass must drop the chain's stall record")
	}
}

func TestAuthQuotaPauseDelayGrowsToFiveMinutesAndSuppressesRateLimitRetry(t *testing.T) {
	if got := authQuotaPauseDelay(0); got != 0 {
		t.Fatalf("failures=0: got %v, want 0", got)
	}
	within := func(got, want time.Duration) bool {
		return got >= want-want/5 && got <= want+want/5
	}
	for failures, want := range map[int]time.Duration{
		1: 30 * time.Second,
		2: time.Minute,
		3: 2 * time.Minute,
		4: 4 * time.Minute,
		5: maxAuthQuotaChainPause,
		9: maxAuthQuotaChainPause,
	} {
		for i := 0; i < 30; i++ {
			if got := authQuotaPauseDelay(failures); !within(got, want) {
				t.Fatalf("failures=%d delay=%v, want about %v", failures, got, want)
			}
		}
	}

	// Quota-exhausted HTTP 429 must NOT trigger scanAll's immediate 3s burst retry.
	quotaErr := &rpc.Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Quota: true}
	if isRateLimitedScan(quotaErr) {
		t.Fatal("quota-exhausted 429 must not trigger immediate burst retry")
	}
	burstErr := &rpc.Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Quota: false}
	if !isRateLimitedScan(burstErr) {
		t.Fatal("ordinary burst 429 must still trigger immediate retry")
	}
	if !isAuthOrQuotaError(quotaErr) {
		t.Fatal("quota 429 must classify as auth/quota error")
	}
	if !isAuthOrQuotaError(&rpc.Failure{Kind: "http", HTTPStatus: http.StatusForbidden}) {
		t.Fatal("HTTP 403 must classify as auth/quota error")
	}
	if isAuthOrQuotaError(burstErr) {
		t.Fatal("ordinary burst 429 must not classify as persistent auth/quota error")
	}
}

func TestAuthQuotaPauseThrottlesHeadOutflowObserveWhileAllowingManualScans(t *testing.T) {
	pg := &scannerMockPG{}
	w, fixture := scannerLockFixture(t, pg)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	// Simulate persistent HTTP 403 on head outflow / eth_getLogs (like plasma).
	securityCalls := 0
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		securityCalls++
		return &rpc.Failure{Kind: "http", HTTPStatus: http.StatusForbidden}
	})

	timer := context.WithValue(t.Context(), periodicPassKey{}, true)
	if err := w.RunOnce(timer); err == nil {
		t.Fatal("expected HTTP 403 failure on first periodic pass")
	}
	if _, paused := w.authQuotaPauseState("bsc", now); !paused {
		t.Fatal("HTTP 403 must activate authQuotaPause immediately")
	}
	headsAfterFirst := fixture.callCount("eth_blockNumber")
	logsAfterFirst := fixture.callCount("eth_getLogs")
	secAfterFirst := securityCalls

	// Next periodic pass within pause window skips head, outflow, observeHead, and forward completely.
	now = now.Add(5 * time.Second)
	err := w.RunOnce(timer)
	var authPaused *authQuotaPausedError
	if !errors.As(err, &authPaused) {
		t.Fatalf("expected authQuotaPausedError on throttled periodic pass, got %v", err)
	}
	if fixture.callCount("eth_blockNumber") != headsAfterFirst ||
		fixture.callCount("eth_getLogs") != logsAfterFirst ||
		securityCalls != secAfterFirst {
		t.Fatalf("paused periodic pass must not probe head/outflow/logs: heads %d->%d logs %d->%d sec %d->%d",
			headsAfterFirst, fixture.callCount("eth_blockNumber"),
			logsAfterFirst, fixture.callCount("eth_getLogs"),
			secAfterFirst, securityCalls)
	}

	// Manual scan still bypasses authQuotaPause so operators can verify immediately.
	if err := w.RunOnce(t.Context()); err == nil {
		t.Fatal("manual scan should run and see the 403")
	}
	if fixture.callCount("eth_blockNumber") <= headsAfterFirst {
		t.Fatal("manual scan must bypass authQuotaPause")
	}

	// Once pause expires and RPC recovers, authQuotaPause clears cleanly.
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	now = now.Add(maxAuthQuotaChainPause + time.Minute)
	if err := w.RunOnce(timer); err != nil {
		t.Fatalf("recovered periodic pass failed: %v", err)
	}
	if _, paused := w.authQuotaPauseState("bsc", now); paused {
		t.Fatal("healthy periodic pass must clear authQuotaPause")
	}
}

func TestIsAuthOrQuotaErrorUnwrapsSingleWrappedJoinedErrors(t *testing.T) {
	joinedWith403 := fmt.Errorf("wrapped: %w", errors.Join(
		&rpc.Failure{Kind: "http", HTTPStatus: http.StatusServiceUnavailable},
		&rpc.Failure{Kind: "http", HTTPStatus: http.StatusForbidden},
	))
	if !isAuthOrQuotaError(joinedWith403) {
		t.Fatal("single-error wrapper around errors.Join containing HTTP 403 must match")
	}

	joinedWithQuota := fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", errors.Join(
		errors.New("other"),
		&rpc.Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Quota: true},
	)))
	if !isAuthOrQuotaError(joinedWithQuota) {
		t.Fatal("nested single-error wrappers around errors.Join containing quota 429 must match")
	}

	joinedTransient := fmt.Errorf("wrapped: %w", errors.Join(
		&rpc.Failure{Kind: "http", HTTPStatus: http.StatusServiceUnavailable},
		&rpc.Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Quota: false},
	))
	if isAuthOrQuotaError(joinedTransient) {
		t.Fatal("joined transient errors without auth/quota leaf must not match")
	}
}

func TestObserveHeadAuthQuotaFailurePreservesPauseAcrossPeriodicPass(t *testing.T) {
	cases := []struct {
		name       string
		chain      string
		chainIDHex string
		headHex    string
		wantRunErr bool
	}{
		// Caught up (last_block=100, head=105, confirmations=5 => confirmed=100):
		// observeHead fails with 403 while forward scan has nothing to do (returns nil).
		{name: "non-bsc caught up", chain: "polygon", chainIDHex: "0x89", headHex: "0x69", wantRunErr: false},
		{name: "bsc caught up", chain: "bsc", chainIDHex: "0x38", headHex: "0x69", wantRunErr: false},
		// Backlog on BSC (head=110 => confirmed=105 > 100): both observeConfiguredHead
		// and forward eth_getLogs see 403, yet pause failure counter must increment once.
		{name: "bsc backlog single count", chain: "bsc", chainIDHex: "0x38", headHex: "0x6e", wantRunErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var failLogs atomic.Bool
			failLogs.Store(true)
			var headCalls, logCalls atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Method string `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch req.Method {
				case "eth_chainId":
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":%q}`, tc.chainIDHex)
				case "eth_blockNumber":
					headCalls.Add(1)
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":%q}`, tc.headHex)
				case "eth_getLogs":
					logCalls.Add(1)
					if failLogs.Load() {
						http.Error(w, "forbidden", http.StatusForbidden)
						return
					}
					_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
				default:
					_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
				}
			}))
			defer srv.Close()

			pg := &scannerMockPG{}
			db := sql.OpenDB(pg)
			db.SetMaxOpenConns(2)
			db.SetMaxIdleConns(2)
			t.Cleanup(func() { _ = db.Close() })

			tr := testTransfer()
			pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
			w := NewWorker(db, map[string]*rpc.Pool{tc.chain: pool},
				[]ChainConfig{{Chain: tc.chain, Tokens: []string{tr.Token}, Confirmations: 5}},
				NewCursorStore(db), &recordingHandler{},
				func(context.Context, string) ([]string, error) { return []string{tr.To}, nil }, 0, 0)
			w.liveProgress = true
			now := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
			w.clock = func() time.Time { return now }

			timer := context.WithValue(t.Context(), periodicPassKey{}, true)
			err := w.RunOnce(timer)
			if tc.wantRunErr && err == nil {
				t.Fatal("expected scan error when forward scan fails")
			}
			if !tc.wantRunErr && err != nil {
				t.Fatalf("expected best-effort observe failure not to fail caught-up pass, got %v", err)
			}
			if logCalls.Load() == 0 {
				t.Fatal("expected observeHead to invoke eth_getLogs")
			}

			pauseState, paused := w.authQuotaPauseState(tc.chain, now)
			if !paused {
				t.Fatal("auth/quota failure in observeHead must preserve authQuotaPause through noteChainPass")
			}
			if pauseState.failures != 1 {
				t.Fatalf("expected failures=1 (never double-counted), got %d", pauseState.failures)
			}

			// Next periodic pass within pause window must be throttled with zero RPC traffic.
			headsBefore := headCalls.Load()
			logsBefore := logCalls.Load()
			now = now.Add(5 * time.Second)
			err = w.RunOnce(timer)
			var authPaused *authQuotaPausedError
			if !errors.As(err, &authPaused) {
				t.Fatalf("expected authQuotaPausedError on throttled pass, got %v", err)
			}
			if headCalls.Load() != headsBefore || logCalls.Load() != logsBefore {
				t.Fatalf("throttled pass must not call RPC: head %d->%d logs %d->%d",
					headsBefore, headCalls.Load(), logsBefore, logCalls.Load())
			}

			// Once pause expires and RPC recovers, a healthy pass clears authQuotaPause.
			// Replace the pool to simulate the endpoint's wall-clock 5m hard cooldown
			// having lapsed alongside w.clock advancing past maxAuthQuotaChainPause.
			failLogs.Store(false)
			w.pools[tc.chain] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
			now = now.Add(maxAuthQuotaChainPause + time.Minute)
			if err := w.RunOnce(timer); err != nil {
				t.Fatalf("recovered pass failed: %v", err)
			}
			if _, paused := w.authQuotaPauseState(tc.chain, now); paused {
				t.Fatal("healthy pass without auth/quota failures must clear authQuotaPause")
			}
		})
	}
}
