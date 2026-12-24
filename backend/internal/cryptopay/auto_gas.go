package cryptopay

import (
	"context"
	"errors"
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
)

const (
	autoGasQueueCapacity     = 256
	autoGasWorkerCount       = 1
	autoGasItemTimeout       = 30 * time.Second
	autoGasMaxPendingRetries = 5
	autoGasRetryBaseDelay    = 15 * time.Second
	autoGasRetryMaxDelay     = 4 * time.Minute
)

type autoGasItem struct {
	Chain    string
	Address  string
	Token    string
	Decimals int
	Attempt  int
}

func autoGasKey(chain, address, token string) string {
	return strings.ToLower(strings.TrimSpace(chain)) + "|" +
		NormalizeAddress(chain, address) + "|" +
		NormalizeToken(chain, token)
}

type autoGasBalanceReader interface {
	CurrentBalance(ctx context.Context, chain, address, token string) (*sweeper.AddressBalance, error)
}

type autoGasDispatcher struct {
	svc            *Service
	workers        int
	ch             chan autoGasItem
	retryBaseDelay time.Duration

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
		svc:            svc,
		workers:        workers,
		ch:             make(chan autoGasItem, autoGasQueueCapacity),
		retryBaseDelay: autoGasRetryBaseDelay,
		pending:        make(map[string]struct{}),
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
// credited non-native EVM deposit. Solana sweeps use the Vault Hot Wallet as
// feePayer so child deposit addresses never need gas top-ups.
func (d *autoGasDispatcher) Enqueue(t scanner.Transfer, decimals int, userID int64) bool {
	if d == nil || userID <= 0 || t.Token == scanner.NativeToken || strings.TrimSpace(t.Token) == "" || !IsEVMChain(strings.ToLower(strings.TrimSpace(t.Chain))) {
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
			retryPending := d.processItem(itemCtx, item)
			cancel()
			if retryPending {
				d.scheduleRetry(ctx, item)
			}
		}
	}
}

func (d *autoGasDispatcher) scheduleRetry(ctx context.Context, item autoGasItem) {
	if d == nil || ctx.Err() != nil || item.Attempt >= autoGasMaxPendingRetries {
		return
	}
	base := d.retryBaseDelay
	if base <= 0 {
		base = autoGasRetryBaseDelay
	}
	delay := base << item.Attempt
	if delay > autoGasRetryMaxDelay {
		delay = autoGasRetryMaxDelay
	}
	next := item
	next.Attempt++
	key := autoGasKey(next.Chain, next.Address, next.Token)

	d.mu.Lock()
	if d.closed || d.cancel == nil {
		d.mu.Unlock()
		return
	}
	if _, dup := d.pending[key]; dup {
		d.mu.Unlock()
		return
	}
	d.pending[key] = struct{}{}
	d.wg.Add(1)
	d.mu.Unlock()

	go func() {
		defer d.wg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			d.mu.Lock()
			delete(d.pending, key)
			d.mu.Unlock()
			return
		case <-timer.C:
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed || d.cancel == nil {
			delete(d.pending, key)
			return
		}
		select {
		case d.ch <- next:
		default:
			delete(d.pending, key)
		}
	}()
}

func (d *autoGasDispatcher) processItem(ctx context.Context, item autoGasItem) (retryPending bool) {
	if d.svc == nil || ctx.Err() != nil {
		return false
	}
	if mode.ReadOnly() || !mode.InstanceEnabled() {
		return false
	}
	cfg := d.svc.Config()
	if !cfg.Enabled || !cfg.AutoGasOnDepositOn() {
		return false
	}
	if !slices.Contains(cfg.Chains, item.Chain) {
		return false
	}
	if err := cfg.ValidateSweepReady(); err != nil {
		return false
	}
	if err := sweeper.GasBudgetCoversGasFloor(sweeper.Config{GasTopUp: cfg.GasTopUp}, item.Chain); err != nil {
		return false
	}

	d.svc.mu.RLock()
	exec := d.svc.executor
	addrSvc := d.svc.addresses
	wlt := d.svc.wallet
	db := d.svc.db
	d.svc.mu.RUnlock()
	if exec == nil || addrSvc == nil || db == nil {
		return false
	}
	if wlt != nil {
		if err := d.svc.checkWalletActivity(ctx); err != nil {
			return false
		}
	}

	family, err := addresses.FamilyForChain(item.Chain)
	if err != nil || family != "evm" {
		return false
	}
	assignment, err := addrSvc.LookupAny(ctx, family, item.Address)
	if err != nil || assignment == nil || assignment.UserID <= 0 || !addresses.IsCreditableStatus(assignment.Status) {
		return false
	}
	// Always skip per-address gas top-ups for create2_forwarder contracts even
	// if evm_forwarder was later disabled (fail closed on lookup error).
	if assignment.AddressKind == addresses.AddressKindCreate2Forwarder {
		return false
	}
	if kind, kErr := addrSvc.LookupAddressKind(ctx, family, item.Address); kErr != nil || kind == addresses.AddressKindCreate2Forwarder {
		return false
	}

	var reader autoGasBalanceReader = newBalanceReader(db, sweepDecimalsByAsset())
	bal, err := reader.CurrentBalance(ctx, item.Chain, item.Address, item.Token)
	if err != nil || bal == nil || bal.Raw == nil || bal.Raw.Sign() <= 0 {
		return false
	}
	amountDec := rawToDecimalFloat(bal.Raw, bal.Decimals)
	minPerAddr := cfg.SweepMinPerAddress[item.Chain]
	if amountDec < minPerAddr {
		return false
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
			// unsealForAutoGas, AuthorizeSweep, and DispatchGasTopUp so a
			// concurrent LockSigner() cannot wipe dataKey mid-flight.
			if !d.svc.sweepMu.TryLock() {
				return
			}
			defer d.svc.sweepMu.Unlock()
			if ctx.Err() != nil {
				return
			}
			cleanup, unsealErr := d.svc.unsealForAutoGas(ctx)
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
		if errors.Is(dispatchErr, sweeper.ErrGasPayerPending) {
			slog.Info("[cryptopay] auto-gas pre-topup deferred: gas payer at in-flight cap",
				"chain", item.Chain, "address", item.Address, "token", item.Token,
				"attempt", item.Attempt+1)
			return true
		}
		slog.Warn("[cryptopay] auto-gas pre-topup skipped",
			"chain", item.Chain, "address", item.Address, "token", item.Token,
			"error", rpc.SafeError(dispatchErr))
		return false
	}
	if dispatched {
		slog.Info("[cryptopay] auto-gas pre-topup dispatched",
			"chain", item.Chain, "address", item.Address, "token", item.Token)
	}
	return false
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
