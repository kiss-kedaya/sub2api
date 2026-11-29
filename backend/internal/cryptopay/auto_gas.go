package cryptopay

import (
	"context"
	"log/slog"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	autoGasQueueCapacity = 256
	autoGasWorkerCount   = 1
	autoGasItemTimeout   = 30 * time.Second
)

type autoGasItem struct {
	Chain    string
	Address  string
	Token    string
	Decimals int
}

func autoGasKey(chain, address, token string) string {
	return strings.ToLower(strings.TrimSpace(chain)) + "|" +
		strings.ToLower(strings.TrimSpace(address)) + "|" +
		strings.ToLower(strings.TrimSpace(token))
}

type autoGasBalanceReader interface {
	CurrentBalance(ctx context.Context, chain, address, token string) (*sweeper.AddressBalance, error)
}

type autoGasDispatcher struct {
	svc     *Service
	workers int
	ch      chan autoGasItem

	mu      sync.Mutex
	pending map[string]struct{}
	closed  bool

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newAutoGasDispatcher(svc *Service, workers int) *autoGasDispatcher {
	if workers <= 0 {
		workers = autoGasWorkerCount
	}
	return &autoGasDispatcher{
		svc:     svc,
		workers: workers,
		ch:      make(chan autoGasItem, autoGasQueueCapacity),
		pending: make(map[string]struct{}),
	}
}

func (d *autoGasDispatcher) Start(parent context.Context) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed || d.cancel != nil {
		d.mu.Unlock()
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	d.cancel = cancel
	workers := d.workers
	d.mu.Unlock()

	for i := 0; i < workers; i++ {
		d.wg.Add(1)
		go d.runWorker(ctx)
	}
}

func (d *autoGasDispatcher) Stop() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.closed = true
	cancel := d.cancel
	d.cancel = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	d.wg.Wait()
}

// Enqueue schedules a non-blocking, deduplicated gas pre-top-up check for a
// credited non-native deposit. Deposit scanning never waits on this call.
func (d *autoGasDispatcher) Enqueue(t scanner.Transfer, decimals int, userID int64) bool {
	if d == nil || userID <= 0 || t.Token == scanner.NativeToken || strings.TrimSpace(t.Token) == "" {
		return false
	}
	key := autoGasKey(t.Chain, t.To, t.Token)
	item := autoGasItem{
		Chain:    strings.ToLower(strings.TrimSpace(t.Chain)),
		Address:  strings.TrimSpace(t.To),
		Token:    strings.TrimSpace(t.Token),
		Decimals: decimals,
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.cancel == nil {
		return false
	}
	if _, dup := d.pending[key]; dup {
		return false
	}
	select {
	case d.ch <- item:
		d.pending[key] = struct{}{}
		return true
	default:
		// Queue full: drop quietly without ever blocking deposit scanning.
		return false
	}
}

func (d *autoGasDispatcher) runWorker(ctx context.Context) {
	defer d.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-d.ch:
			key := autoGasKey(item.Chain, item.Address, item.Token)
			d.mu.Lock()
			delete(d.pending, key)
			d.mu.Unlock()

			itemCtx, cancel := context.WithTimeout(ctx, autoGasItemTimeout)
			d.processItem(itemCtx, item)
			cancel()
		}
	}
}

func (d *autoGasDispatcher) processItem(ctx context.Context, item autoGasItem) {
	if d.svc == nil || ctx.Err() != nil {
		return
	}
	if mode.ReadOnly() || !service.CryptoInstanceEnabled() {
		return
	}
	cfg := d.svc.Config()
	if !cfg.Enabled || !cfg.AutoGasOnDepositOn() {
		return
	}
	if !slices.Contains(cfg.Chains, item.Chain) {
		return
	}
	if err := cfg.ValidateSweepReady(); err != nil {
		return
	}
	if err := sweeper.GasBudgetCoversGasFloor(sweeper.Config{GasTopUp: cfg.GasTopUp}, item.Chain); err != nil {
		return
	}

	d.svc.mu.RLock()
	exec := d.svc.executor
	addrSvc := d.svc.addresses
	wlt := d.svc.wallet
	db := d.svc.db
	d.svc.mu.RUnlock()
	if exec == nil || addrSvc == nil || db == nil {
		return
	}
	if wlt != nil {
		if err := d.svc.checkWalletActivity(ctx); err != nil {
			return
		}
	}

	family, err := addresses.FamilyForChain(item.Chain)
	if err != nil || family != "evm" {
		return
	}
	assignment, err := addrSvc.LookupAny(ctx, family, item.Address)
	if err != nil || assignment == nil || assignment.UserID <= 0 || assignment.Status != "active" {
		return
	}

	var reader autoGasBalanceReader = newBalanceReader(db, sweepDecimalsByAsset())
	bal, err := reader.CurrentBalance(ctx, item.Chain, item.Address, item.Token)
	if err != nil || bal == nil || bal.Raw == nil || bal.Raw.Sign() <= 0 {
		return
	}
	amountDec := rawToDecimalFloat(bal.Raw, bal.Decimals)
	minPerAddr := cfg.SweepMinPerAddress[item.Chain]
	if amountDec < minPerAddr {
		return
	}

	entry := sweeper.PlanEntry{
		Chain:           item.Chain,
		Address:         item.Address,
		DerivationIndex: bal.DerivationIndex,
		Token:           item.Token,
		RawAmount:       new(big.Int).Set(bal.Raw),
		AmountDecimal:   amountDec,
		Decimals:        bal.Decimals,
	}

	var dispatched bool
	var dispatchErr error
	func() {
		runCtx := ctx
		if wlt != nil {
			// Non-blocking TryLock avoids deadlocking against reloadLocked/Stop
			// (which holds sweepMu while calling autoGas.Stop). Acquiring
			// sweepMu unconditionally when wlt != nil wraps SignerLocked,
			// unsealForRun, AuthorizeSweep, and DispatchGasTopUp so a
			// concurrent LockSigner() cannot wipe dataKey mid-flight.
			if !d.svc.sweepMu.TryLock() {
				return
			}
			defer d.svc.sweepMu.Unlock()
			if ctx.Err() != nil {
				return
			}
			cleanup, unsealErr := d.svc.unsealForRun(ctx, false, "")
			if unsealErr != nil {
				slog.Debug("[cryptopay] auto-gas skipped: signer locked without auto share",
					"chain", item.Chain, "address", item.Address, "error", rpc.SafeError(unsealErr))
				return
			}
			if cleanup != nil {
				defer cleanup()
			}
			authorized, revoke, authErr := wlt.AuthorizeSweep(ctx)
			if authErr != nil {
				slog.Debug("[cryptopay] auto-gas skipped: sweep authorization unavailable",
					"chain", item.Chain, "address", item.Address, "error", rpc.SafeError(authErr))
				return
			}
			defer revoke()
			runCtx = authorized
		}
		dispatched, dispatchErr = exec.DispatchGasTopUp(runCtx, entry)
	}()

	if dispatchErr != nil {
		slog.Warn("[cryptopay] auto-gas pre-topup skipped",
			"chain", item.Chain, "address", item.Address, "token", item.Token,
			"error", rpc.SafeError(dispatchErr))
		return
	}
	if dispatched {
		slog.Info("[cryptopay] auto-gas pre-topup dispatched",
			"chain", item.Chain, "address", item.Address, "token", item.Token)
	}
}

func rawToDecimalFloat(raw *big.Int, decimals int) float64 {
	if raw == nil || raw.Sign() <= 0 {
		return 0
	}
	value := new(big.Float).SetInt(raw)
	divisor := new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))
	value.Quo(value, divisor)
	out, _ := value.Float64()
	return out
}
