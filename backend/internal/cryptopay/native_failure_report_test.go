package cryptopay

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/explorer"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
)

// A provider failure is reported at most once a minute per chain, as before; a
// missing explorer key (which only an operator can fix) at most once a quarter of
// an hour, but still repeated: without it the native outflow monitor is not running.
func TestNativeFailureReporterThrottlesAMissingKeyHarderThanAnOutage(t *testing.T) {
	logs := captureLogs(t)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	report := newNativeFailureReporter(func() time.Time { return now })
	count := func() int { return strings.Count(logs.String(), "native txlist scan incomplete") }

	outage := fmt.Errorf("native txlist scan bsc: %w", errors.New("boom"))
	for i := 0; i < 10; i++ { // ten polls over 50 seconds: one line
		report("bsc", outage)
		now = now.Add(5 * time.Second)
	}
	if count() != 1 {
		t.Fatalf("outage lines in 50s = %d, want 1", count())
	}
	now = now.Add(time.Minute)
	report("bsc", outage)
	if count() != 2 {
		t.Fatalf("outage lines after a minute = %d, want 2", count())
	}

	base := count()
	missing := fmt.Errorf("native txlist scan eth: %w", explorer.ErrNoAPIKey)
	report("eth", missing)
	for i := 0; i < 84; i++ { // polls every 10s for 14 minutes
		now = now.Add(10 * time.Second)
		report("eth", missing)
	}
	if got := count() - base; got != 1 {
		t.Fatalf("missing-key lines in 14 minutes = %d, want 1", got)
	}
	if !strings.Contains(logs.String(), "no explorer API key configured") {
		t.Fatalf("the line must still say why:\n%s", logs.String())
	}
	now = now.Add(time.Minute) // 15 minutes since the first line
	report("eth", missing)
	if got := count() - base; got != 2 {
		t.Fatalf("missing-key lines after a quarter of an hour = %d, want 2: the gap must stay visible", got)
	}
	for i := 0; i < 84; i++ {
		now = now.Add(10 * time.Second)
		report("eth", missing)
	}
	if got := count() - base; got != 2 {
		t.Fatalf("missing-key lines in the next 14 minutes = %d, want still 2", got)
	}
	now = now.Add(time.Minute)
	report("eth", missing)
	if got := count() - base; got != 3 {
		t.Fatalf("missing-key lines after half an hour = %d, want 3", got)
	}
	// The same applies to a chain with no explorer endpoint at all.
	report("polygon", fmt.Errorf("native txlist scan polygon: %w", explorer.ErrNoEndpoint))
	now = now.Add(10 * time.Minute)
	report("polygon", fmt.Errorf("native txlist scan polygon: %w", explorer.ErrNoEndpoint))
	if got := count() - base; got != 4 {
		t.Fatalf("lines = %d, want 4", got)
	}
	// Chains are throttled independently.
	report("bsc", outage)
	if got := count() - base; got != 5 {
		t.Fatalf("lines = %d, want 5: another chain's failure must not be swallowed", got)
	}
}

// The reminder interval is a decision: an hour was too long for a gap that means a
// security monitor is not running.
func TestNativeConfigGapIsRepeatedEveryQuarterOfAnHour(t *testing.T) {
	if nativeConfigGapReportEvery != 15*time.Minute {
		t.Fatalf("nativeConfigGapReportEvery = %v, want 15 minutes", nativeConfigGapReportEvery)
	}
}

func TestShouldSkipNativeTxListPollInKeylessBlocksMode(t *testing.T) {
	logs := captureLogs(t)
	svc := &Service{pools: map[string]*rpc.Pool{ChainEthereum: rpc.NewPool("")}}
	chainCfgs := []scanner.ChainConfig{{Chain: ChainEthereum, Native: true, NativeDecimals: 18}}

	blocksKeyless := CryptoConfig{NativeScan: NativeScanBlocks, ExplorerAPIKey: "   "}
	if !shouldSkipNativeTxListPoll(blocksKeyless) {
		t.Fatal("blocks mode without explorer API key must skip txlist poll")
	}
	poll := svc.newNativePoll(blocksKeyless, chainCfgs, nil, nil, nil)
	if len(poll.chains) != 0 {
		t.Fatalf("expected no active txlist chains in keyless blocks mode, got %+v", poll.chains)
	}
	if !strings.Contains(logs.String(), "native txlist outflow poll skipped") || strings.Contains(logs.String(), "native txlist scan incomplete") {
		t.Fatalf("expected one warning without incomplete error spam, got:\n%s", logs.String())
	}

	// Explicit txlist mode without a key must keep polling so the gap stays visible as an ERROR.
	txlistKeyless := CryptoConfig{NativeScan: NativeScanTxList, ExplorerAPIKey: ""}
	if shouldSkipNativeTxListPoll(txlistKeyless) {
		t.Fatal("explicit txlist mode must not skip poll")
	}
	pollTxList := svc.newNativePoll(txlistKeyless, chainCfgs, nil, nil, nil)
	if len(pollTxList.chains) != 1 || pollTxList.outflowOnly {
		t.Fatalf("expected txlist mode chain preserved with outflowOnly=false, got chains=%d outflowOnly=%v", len(pollTxList.chains), pollTxList.outflowOnly)
	}

	// Blocks mode WITH an explorer key preserves outflowOnly=true monitoring.
	blocksWithKey := CryptoConfig{NativeScan: NativeScanBlocks, ExplorerAPIKey: "configured-key"}
	if shouldSkipNativeTxListPoll(blocksWithKey) {
		t.Fatal("blocks mode with explorer API key must preserve outflow-only poll")
	}
	pollKeyed := svc.newNativePoll(blocksWithKey, chainCfgs, nil, nil, nil)
	if len(pollKeyed.chains) != 1 || !pollKeyed.outflowOnly {
		t.Fatalf("expected keyed blocks mode outflowOnly=true, got chains=%d outflowOnly=%v", len(pollKeyed.chains), pollKeyed.outflowOnly)
	}
}
