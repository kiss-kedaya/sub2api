package scanner

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
)

const (
	defaultSolanaHotInterval      = 5 * time.Second
	defaultSolanaColdStepInterval = 1500 * time.Millisecond
	defaultSolanaColdBatchSize    = 50
	solanaHotAddressTTL           = 30 * time.Minute
	solanaMaxHotAddresses         = 4096
	solanaDBHotRefreshInterval    = 30 * time.Second
	solanaColdListRefreshInterval = 60 * time.Second
	solanaSignaturesPerQuery      = 20
	solanaMaxProcessedSigs        = 10000
	solanaHotOverlapSkipWindow    = 10 * time.Second
	solanaPassTimeout             = 45 * time.Second
	solanaChainName               = "solana"
)

// SolanaOutflowHandler receives observed finalized outbound balance decreases
// from watched Solana deposit addresses so the wallet security guard can check
// authorization and lock on unauthorized outflows.
type SolanaOutflowHandler func(ctx context.Context, outflow SolanaOutflow) error

type solanaATAPair struct {
	usdtATA string
	usdcATA string
}

type solanaAddrBalance struct {
	initialized  bool
	solLamports  uint64
	usdtRaw      uint64
	usdcRaw      uint64
	lastPolledAt time.Time
}

// SolanaWorker implements a two-tier Free-RPC-safe Solana HD deposit scanner:
//   - Hot Tier (~5s): addresses of users who recently opened DepositInfo (30m),
//     had deposits in the last 24h, or had sweeps in the last 15m.
//   - Cold Ring (paced ~1-2 req/s): continuously walks all assigned Solana HD
//     addresses via adaptive getMultipleAccounts + dataSlice.
//
// Whenever an address exhibits an initial non-zero balance or any balance
// change, it fetches finalized signatures on the owner + USDT ATA + USDC ATA
// and parses finalized v0/v1 transactions into the standard DepositHandler.
type SolanaWorker struct {
	db          *sql.DB
	client      *solrpc.Client
	cursor      *CursorStore
	handler     DepositHandler
	addresses   func(ctx context.Context, chain string) ([]string, error)
	ownWallets  func(ctx context.Context, chain string) ([]string, error)
	beforePass  func(ctx context.Context) error
	onOutflow   SolanaOutflowHandler
	onScanObs   func(DepositScanObservation)
	hotInterval time.Duration
	coldStep    time.Duration
	coldBatch   int
	watchedMint map[string]int
	watchNative bool
	now         func() time.Time

	cancel context.CancelFunc
	done   chan struct{}

	mu            sync.Mutex
	hotUntil      map[string]time.Time
	dbHotAddrs    []string
	dbHotAt       time.Time
	coldAddrs     []string
	coldAddrsAt   time.Time
	coldOffset    int
	ataCache      map[string]solanaATAPair
	balances      map[string]*solanaAddrBalance
	lastSigByAddr map[string]string
	processedSigs map[string]struct{}
	round         uint64
	lastCursor    uint64
}

// NewSolanaWorker builds a two-tier Solana HD scanner worker.
func NewSolanaWorker(
	db *sql.DB,
	pool *rpc.Pool,
	cursor *CursorStore,
	handler DepositHandler,
	addresses func(ctx context.Context, chain string) ([]string, error),
	hotInterval time.Duration,
) *SolanaWorker {
	if hotInterval <= 0 {
		hotInterval = defaultSolanaHotInterval
	}
	return &SolanaWorker{
		db:          db,
		client:      solrpc.NewClient(pool),
		cursor:      cursor,
		handler:     handler,
		addresses:   addresses,
		hotInterval: hotInterval,
		coldStep:    defaultSolanaColdStepInterval,
		coldBatch:   defaultSolanaColdBatchSize,
		watchedMint: map[string]int{
			solrpc.USDTMint: 6,
			solrpc.USDCMint: 6,
		},
		watchNative:   true,
		now:           time.Now,
		hotUntil:      make(map[string]time.Time),
		ataCache:      make(map[string]solanaATAPair),
		balances:      make(map[string]*solanaAddrBalance),
		lastSigByAddr: make(map[string]string),
		processedSigs: make(map[string]struct{}),
	}
}

// SetOwnWallets sets the callback returning platform-owned Solana addresses
// (HotWalletSolana + Vault Hot Solana pubkey) excluded from SOL/SPL credits.
func (w *SolanaWorker) SetOwnWallets(fn func(ctx context.Context, chain string) ([]string, error)) {
	w.ownWallets = fn
}

// SetSecurityGuards wires pre-pass security validation and outbound-outflow checks.
func (w *SolanaWorker) SetSecurityGuards(before func(context.Context) error, onOutflow SolanaOutflowHandler) {
	w.beforePass = before
	w.onOutflow = onOutflow
}

// SetDepositScanObserver wires deposit network status observations.
func (w *SolanaWorker) SetDepositScanObserver(fn func(DepositScanObservation)) {
	w.onScanObs = fn
}

// MarkHot promotes a Solana deposit address to the 5-second hot polling tier
// for the next 30 minutes (called when a user loads DepositInfo).
func (w *SolanaWorker) MarkHot(address string) {
	if w == nil {
		return
	}
	addr := strings.TrimSpace(address)
	if addr == "" {
		return
	}
	now := w.now()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hotUntil == nil {
		w.hotUntil = make(map[string]time.Time)
	}
	if len(w.hotUntil) >= solanaMaxHotAddresses {
		for k, exp := range w.hotUntil {
			if !now.Before(exp) {
				delete(w.hotUntil, k)
			}
		}
		if len(w.hotUntil) >= solanaMaxHotAddresses {
			return
		}
	}
	w.hotUntil[addr] = now.Add(solanaHotAddressTTL)
}

// Start launches the hot-tier and cold-ring loops in a background goroutine.
func (w *SolanaWorker) Start() {
	if w == nil || w.client == nil || w.client.Pool() == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.done = make(chan struct{})
	go w.loop(ctx)
}

// Stop terminates the worker and waits for in-flight RPCs to exit.
func (w *SolanaWorker) Stop() {
	if w == nil || w.cancel == nil {
		return
	}
	w.cancel()
	if w.done != nil {
		<-w.done
	}
}

func (w *SolanaWorker) loop(ctx context.Context) {
	defer close(w.done)
	hotTicker := time.NewTicker(w.hotInterval)
	defer hotTicker.Stop()
	coldTicker := time.NewTicker(w.coldStep)
	defer coldTicker.Stop()

	// Run an initial hot pass promptly on startup so cursor & recent deposits land quickly.
	w.runGuardedPass(ctx, func(passCtx context.Context) {
		if err := w.RunHotPass(passCtx); err != nil && passCtx.Err() == nil {
			slog.Warn("[cryptopay] solana hot scan pass failed", "error", rpc.SafeError(err))
		}
	})

	for {
		select {
		case <-ctx.Done():
			return
		case <-hotTicker.C:
			w.runGuardedPass(ctx, func(passCtx context.Context) {
				if err := w.RunHotPass(passCtx); err != nil && passCtx.Err() == nil {
					slog.Warn("[cryptopay] solana hot scan pass failed", "error", rpc.SafeError(err))
				}
			})
		case <-coldTicker.C:
			w.runGuardedPass(ctx, func(passCtx context.Context) {
				if err := w.RunColdStep(passCtx); err != nil && passCtx.Err() == nil {
					slog.Debug("[cryptopay] solana cold ring step skipped/failed", "error", rpc.SafeError(err))
				}
			})
		}
	}
}

func (w *SolanaWorker) runGuardedPass(parent context.Context, fn func(context.Context)) {
	if mode.ReadOnly() || mode.BackgroundJobsDisabled() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, solanaPassTimeout)
	defer cancel()
	if w.beforePass != nil {
		if err := w.beforePass(ctx); err != nil {
			return
		}
	}
	release, locked, err := w.tryAdvisoryLock(ctx)
	if err != nil || !locked {
		return
	}
	defer release()
	fn(ctx)
}

func (w *SolanaWorker) tryAdvisoryLock(ctx context.Context) (func(), bool, error) {
	if w.db == nil {
		return func() {}, true, nil
	}
	conn, err := w.db.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	lockKey := scanLockKeyForChain(solanaChainName)
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
		return nil, false, err
	}
	if !locked {
		_ = conn.Close()
		return nil, false, nil
	}
	release := func() {
		relCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var unlocked bool
		if err := conn.QueryRowContext(relCtx, `SELECT pg_advisory_unlock($1)`, lockKey).Scan(&unlocked); err != nil || !unlocked {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}
	return release, true, nil
}

// RunHotPass fetches the finalized Solana slot, polls all hot-tier addresses
// (DepositInfo 30m + deposits 24h + sweeps 15m), inspects any changed/non-zero
// balances, and persists the Solana scan cursor so monitoring stays green.
func (w *SolanaWorker) RunHotPass(ctx context.Context) error {
	if w == nil || w.client == nil || w.client.Pool() == nil || len(w.client.Pool().Endpoints()) == 0 {
		return nil
	}
	slot, err := w.client.GetSlot(ctx, solrpc.DefaultCommitment)
	if err != nil {
		w.emitObservation(0, 0, true)
		return fmt.Errorf("solana getSlot: %w", err)
	}

	hotAddrs := w.collectHotAddresses(ctx)
	var pollErr error
	if len(hotAddrs) > 0 {
		pollErr = w.pollAddressBatch(ctx, hotAddrs, false)
	}
	if pollErr != nil {
		w.emitObservation(slot, w.currentCursor(), true)
		return pollErr
	}
	prevCursor := w.currentCursor()
	if w.cursor != nil && slot > 0 {
		if saveErr := w.cursor.Save(ctx, solanaChainName, slot); saveErr != nil {
			w.emitObservation(slot, prevCursor, true)
			return fmt.Errorf("save solana cursor: %w", saveErr)
		}
		w.setCursor(slot)
	}
	w.emitObservation(slot, slot, false)
	return nil
}

// RunColdStep advances the cold ring by one bounded batch of assigned Solana
// HD deposit addresses.
func (w *SolanaWorker) RunColdStep(ctx context.Context) error {
	if w == nil || w.client == nil || w.client.Pool() == nil || len(w.client.Pool().Endpoints()) == 0 {
		return nil
	}
	batch := w.nextColdBatch(ctx)
	if len(batch) == 0 {
		return nil
	}
	return w.pollAddressBatch(ctx, batch, true)
}

func (w *SolanaWorker) currentCursor() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastCursor
}

func (w *SolanaWorker) setCursor(slot uint64) {
	w.mu.Lock()
	if slot > w.lastCursor {
		w.lastCursor = slot
	}
	w.mu.Unlock()
}

func (w *SolanaWorker) emitObservation(head, cursor uint64, failed bool) {
	if w.onScanObs == nil {
		return
	}
	w.mu.Lock()
	w.round++
	round := w.round
	before := w.lastCursor
	if before == 0 {
		before = cursor
	}
	w.mu.Unlock()
	w.onScanObs(DepositScanObservation{
		Chain:           solanaChainName,
		Round:           round,
		At:              w.now().UTC(),
		ConfirmedHead:   head,
		CursorBefore:    before,
		Cursor:          cursor,
		CanMeasure:      head > 0 && cursor > 0,
		Failed:          failed,
		ForwardFailed:   failed,
		NearHeadScanned: !failed && head > 0,
	})
}

func (w *SolanaWorker) collectHotAddresses(ctx context.Context) []string {
	now := w.now()
	seen := make(map[string]struct{})
	var out []string
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		if _, ok := seen[addr]; !ok {
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
	}

	w.mu.Lock()
	for addr, exp := range w.hotUntil {
		if now.Before(exp) {
			add(addr)
		} else {
			delete(w.hotUntil, addr)
		}
	}
	needDBRefresh := w.db != nil && (w.dbHotAt.IsZero() || now.Sub(w.dbHotAt) >= solanaDBHotRefreshInterval)
	cachedDBHot := append([]string(nil), w.dbHotAddrs...)
	w.mu.Unlock()

	if needDBRefresh {
		refreshed, err := w.queryDBHotAddresses(ctx)
		if err == nil {
			w.mu.Lock()
			w.dbHotAddrs = refreshed
			w.dbHotAt = now
			w.mu.Unlock()
			cachedDBHot = refreshed
		}
	}
	for _, addr := range cachedDBHot {
		add(addr)
	}
	sort.Strings(out)
	return out
}

func (w *SolanaWorker) queryDBHotAddresses(ctx context.Context) ([]string, error) {
	if w.db == nil {
		return nil, nil
	}
	rows, err := w.db.QueryContext(ctx, `
		SELECT DISTINCT addr FROM (
			SELECT to_address AS addr
			  FROM deposit_transactions
			 WHERE chain = 'solana' AND created_at > NOW() - INTERVAL '24 hours'
			UNION
			SELECT from_address AS addr
			  FROM sweep_records
			 WHERE chain = 'solana' AND updated_at > NOW() - INTERVAL '15 minutes'
		) h WHERE addr <> '' LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSpace(addr); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, rows.Err()
}

func (w *SolanaWorker) nextColdBatch(ctx context.Context) []string {
	if w.addresses == nil {
		return nil
	}
	now := w.now()
	w.mu.Lock()
	needRefresh := len(w.coldAddrs) == 0 || now.Sub(w.coldAddrsAt) >= solanaColdListRefreshInterval
	w.mu.Unlock()

	if needRefresh {
		addrs, err := w.addresses(ctx, solanaChainName)
		if err != nil {
			return nil
		}
		clean := make([]string, 0, len(addrs))
		seen := make(map[string]struct{}, len(addrs))
		for _, a := range addrs {
			trimmed := strings.TrimSpace(a)
			if trimmed == "" {
				continue
			}
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				clean = append(clean, trimmed)
			}
		}
		sort.Strings(clean)
		w.mu.Lock()
		w.coldAddrs = clean
		w.coldAddrsAt = now
		if w.coldOffset >= len(w.coldAddrs) {
			w.coldOffset = 0
		}
		w.mu.Unlock()
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.coldAddrs) == 0 {
		return nil
	}
	batchSize := w.coldBatch
	if batchSize <= 0 {
		batchSize = defaultSolanaColdBatchSize
	}
	if batchSize > len(w.coldAddrs) {
		batchSize = len(w.coldAddrs)
	}
	start := w.coldOffset
	end := start + batchSize
	var batch []string
	if end <= len(w.coldAddrs) {
		batch = append(batch, w.coldAddrs[start:end]...)
		w.coldOffset = end % len(w.coldAddrs)
	} else {
		batch = append(batch, w.coldAddrs[start:]...)
		rem := end - len(w.coldAddrs)
		batch = append(batch, w.coldAddrs[:rem]...)
		w.coldOffset = rem % len(w.coldAddrs)
	}
	return batch
}

func (w *SolanaWorker) atasFor(owner string) (solanaATAPair, error) {
	w.mu.Lock()
	pair, ok := w.ataCache[owner]
	w.mu.Unlock()
	if ok {
		return pair, nil
	}
	usdtATA, err := solrpc.DeriveATA(owner, solrpc.USDTMint)
	if err != nil {
		return solanaATAPair{}, err
	}
	usdcATA, err := solrpc.DeriveATA(owner, solrpc.USDCMint)
	if err != nil {
		return solanaATAPair{}, err
	}
	pair = solanaATAPair{usdtATA: usdtATA, usdcATA: usdcATA}
	w.mu.Lock()
	if w.ataCache == nil {
		w.ataCache = make(map[string]solanaATAPair)
	}
	w.ataCache[owner] = pair
	w.mu.Unlock()
	return pair, nil
}

func (w *SolanaWorker) pollAddressBatch(ctx context.Context, rawAddrs []string, skipRecentlyPolled bool) error {
	now := w.now()
	owners := make([]string, 0, len(rawAddrs))
	atas := make([]string, 0, len(rawAddrs)*2)
	pairs := make([]solanaATAPair, 0, len(rawAddrs))

	for _, raw := range rawAddrs {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		if skipRecentlyPolled {
			w.mu.Lock()
			st := w.balances[addr]
			recent := st != nil && !st.lastPolledAt.IsZero() && now.Sub(st.lastPolledAt) < solanaHotOverlapSkipWindow
			w.mu.Unlock()
			if recent {
				continue
			}
		}
		pair, err := w.atasFor(addr)
		if err != nil {
			continue
		}
		owners = append(owners, addr)
		pairs = append(pairs, pair)
		atas = append(atas, pair.usdtATA, pair.usdcATA)
	}
	if len(owners) == 0 {
		return nil
	}

	// 1. Poll SOL lamports with zero account data transferred (dataSlice 0,0).
	solInfos, err := w.client.GetMultipleAccounts(ctx, owners, solrpc.MultipleAccountsOptions{
		Commitment: solrpc.DefaultCommitment,
		DataSlice:  &solrpc.DataSlice{Offset: 0, Length: 0},
	})
	if err != nil {
		return fmt.Errorf("solana poll SOL accounts: %w", err)
	}

	// 2. Poll USDT + USDC ATA raw balances with 8-byte dataSlice at offset 64.
	ataInfos, err := w.client.GetMultipleAccounts(ctx, atas, solrpc.MultipleAccountsOptions{
		Commitment: solrpc.DefaultCommitment,
		DataSlice:  &solrpc.DataSlice{Offset: solrpc.SPLTokenAmountOffset, Length: solrpc.SPLTokenAmountLength},
	})
	if err != nil {
		return fmt.Errorf("solana poll SPL ATAs: %w", err)
	}

	type changedAddr struct {
		owner     string
		pair      solanaATAPair
		sol       uint64
		usdt      uint64
		usdc      uint64
		decreased bool
	}
	var toInspect []changedAddr

	for i, owner := range owners {
		var solBal uint64
		if solInfos[i] != nil {
			solBal = solInfos[i].Lamports
		}
		usdtBal, _ := solrpc.DecodeSPLTokenAmount(ataInfos[i*2])
		usdcBal, _ := solrpc.DecodeSPLTokenAmount(ataInfos[i*2+1])

		w.mu.Lock()
		st := w.balances[owner]
		if st == nil {
			st = &solanaAddrBalance{}
			w.balances[owner] = st
		}
		needsInspect := false
		decreased := false
		if !st.initialized {
			if solBal > 0 || usdtBal > 0 || usdcBal > 0 {
				needsInspect = true
			} else {
				st.initialized = true
				st.lastPolledAt = now
			}
		} else {
			if solBal != st.solLamports || usdtBal != st.usdtRaw || usdcBal != st.usdcRaw {
				needsInspect = true
				if solBal < st.solLamports || usdtBal < st.usdtRaw || usdcBal < st.usdcRaw {
					decreased = true
				}
			} else {
				st.lastPolledAt = now
			}
		}
		w.mu.Unlock()

		if needsInspect {
			toInspect = append(toInspect, changedAddr{
				owner:     owner,
				pair:      pairs[i],
				sol:       solBal,
				usdt:      usdtBal,
				usdc:      usdcBal,
				decreased: decreased,
			})
		}
	}

	if len(toInspect) == 0 {
		return nil
	}

	ownSet := w.loadOwnWalletSet(ctx)
	var firstErr error
	for _, item := range toInspect {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := w.inspectAddressTransactions(ctx, item.owner, item.pair, ownSet); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			slog.Warn("[cryptopay] solana address tx inspection failed; will retry on next poll",
				"address", item.owner, "decreased", item.decreased, "error", rpc.SafeError(err))
			continue
		}
		// Only commit the new snapshot AFTER inspection succeeds so transient
		// errors retry on the next pass without dropping a deposit.
		w.mu.Lock()
		st := w.balances[item.owner]
		if st == nil {
			st = &solanaAddrBalance{}
			w.balances[item.owner] = st
		}
		st.initialized = true
		st.solLamports = item.sol
		st.usdtRaw = item.usdt
		st.usdcRaw = item.usdc
		st.lastPolledAt = w.now()
		w.mu.Unlock()
	}
	return firstErr
}

func (w *SolanaWorker) loadOwnWalletSet(ctx context.Context) map[string]struct{} {
	out := make(map[string]struct{}, 4)
	if w.ownWallets == nil {
		return out
	}
	addrs, err := w.ownWallets(ctx, solanaChainName)
	if err != nil {
		return out
	}
	for _, a := range addrs {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

func (w *SolanaWorker) inspectAddressTransactions(
	ctx context.Context,
	owner string,
	pair solanaATAPair,
	ownWallets map[string]struct{},
) error {
	// Query finalized signatures on ALL THREE: owner address, USDT ATA, USDC ATA.
	// SPL transfers to an ATA often omit the wallet owner from accountKeys.
	targets := []string{owner, pair.usdtATA, pair.usdcATA}
	bySig := make(map[string]solrpc.SignatureInfo)
	newestPerTarget := make(map[string]string, len(targets))

	for _, target := range targets {
		w.mu.Lock()
		until := w.lastSigByAddr[target]
		w.mu.Unlock()
		sigs, err := w.client.GetSignaturesForAddress(ctx, target, solrpc.SignaturesOptions{
			Limit:      solanaSignaturesPerQuery,
			Until:      until,
			Commitment: solrpc.DefaultCommitment,
		})
		if err != nil {
			return fmt.Errorf("getSignaturesForAddress(%s): %w", target, err)
		}
		if len(sigs) > 0 && strings.TrimSpace(sigs[0].Signature) != "" {
			newestPerTarget[target] = strings.TrimSpace(sigs[0].Signature)
		}
		for _, info := range sigs {
			sig := strings.TrimSpace(info.Signature)
			if sig == "" || info.Err != nil {
				continue
			}
			if _, exists := bySig[sig]; !exists {
				bySig[sig] = info
			}
		}
	}

	if len(bySig) > 0 {
		ordered := make([]solrpc.SignatureInfo, 0, len(bySig))
		for _, info := range bySig {
			ordered = append(ordered, info)
		}
		// Process oldest finalized transactions first.
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].Slot != ordered[j].Slot {
				return ordered[i].Slot < ordered[j].Slot
			}
			return ordered[i].Signature < ordered[j].Signature
		})

		watched := map[string]struct{}{owner: {}}
		for _, info := range ordered {
			sig := strings.TrimSpace(info.Signature)
			sigKey := owner + "|" + sig
			if w.isSigProcessed(sigKey) {
				continue
			}
			tx, err := w.client.GetTransaction(ctx, sig, solrpc.DefaultCommitment)
			if err != nil {
				return fmt.Errorf("getTransaction(%s): %w", sig, err)
			}
			if tx == nil || tx.Meta == nil || tx.Meta.Err != nil {
				continue
			}
			deposits, outflows := ParseSolanaTransaction(tx, sig, w.watchedMint, w.watchNative, ownWallets, watched)
			// Check outbound security guard BEFORE crediting new deposits.
			if w.onOutflow != nil {
				for _, out := range outflows {
					if err := w.onOutflow(ctx, out); err != nil {
						return err
					}
				}
			}
			if w.handler != nil {
				for _, dep := range deposits {
					decimals := 9
					if dep.Token != NativeToken {
						if d, ok := w.watchedMint[dep.Token]; ok {
							decimals = d
						} else {
							decimals = 6
						}
					}
					if _, err := w.handler.Process(ctx, dep, decimals); err != nil {
						return fmt.Errorf("credit solana deposit %s: %w", sig, err)
					}
				}
			}
			w.markSigProcessed(sigKey)
		}
	}

	w.mu.Lock()
	if w.lastSigByAddr == nil {
		w.lastSigByAddr = make(map[string]string)
	}
	for target, newest := range newestPerTarget {
		w.lastSigByAddr[target] = newest
	}
	w.mu.Unlock()
	return nil
}

func (w *SolanaWorker) isSigProcessed(sig string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.processedSigs[sig]
	return ok
}

func (w *SolanaWorker) markSigProcessed(sig string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.processedSigs == nil {
		w.processedSigs = make(map[string]struct{})
	}
	if len(w.processedSigs) >= solanaMaxProcessedSigs {
		w.processedSigs = make(map[string]struct{}, 64)
	}
	w.processedSigs[sig] = struct{}{}
}
