package cryptopay

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

// ChainStatus reports every chain's scan position and node health for the admin
// "node status" page. It is strictly read-only: it never writes the database or
// the configuration, never triggers a scan and never touches a cursor. Each call
// also marks the page as being watched, which keeps the sampling ticker alive
// for the next chainWatchWindow.
func (s *Service) ChainStatus(ctx context.Context) (*ChainStatusReport, error) {
	if s == nil {
		return nil, errors.New("crypto service unavailable")
	}
	s.monitor().touch(s.chainStatusTick)
	return s.buildChainStatus(ctx, false)
}

// chainStatusTick is the ticker body: build the report only for its sampling side
// effect (primary head & sample window), without counting as page activity and
// without probing idle backup endpoints.
func (s *Service) chainStatusTick(ctx context.Context) {
	_, _ = s.buildChainStatus(ctx, true)
}

func (s *Service) buildChainStatus(ctx context.Context, backgroundTick bool) (*ChainStatusReport, error) {
	mon := s.monitor()
	mon.init()
	plans := s.chainPlans()
	s.mu.RLock()
	pools := s.pools
	s.mu.RUnlock()

	var (
		cursors    map[string]chainCursor
		pending    map[string]int64
		cursorErr  error
		pendingErr error
	)
	chainGens := make(map[string]uint64, len(plans))
	for _, plan := range plans {
		chainGens[plan.Chain] = mon.chainGeneration(plan.Chain)
	}
	if len(plans) > 0 {
		cursors, cursorErr = s.readChainCursors(ctx)
		pending, pendingErr = s.readChainPending(ctx)
	}
	now := mon.now()

	chains := make([]ChainStatus, len(plans))
	errs := make([]error, len(plans))
	var wg sync.WaitGroup
	for i, plan := range plans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			chains[i], errs[i] = s.chainStatusFor(ctx, plan, pools[plan.Chain], backgroundTick, chainGens[plan.Chain], cursors, cursorErr != nil, pending, pendingErr != nil, now)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	sortChainStatuses(chains)
	return &ChainStatusReport{
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Summary:     summarizeChains(chains),
		Chains:      chains,
	}, nil
}

func (s *Service) chainStatusFor(
	ctx context.Context, plan chainPlan, livePool *rpc.Pool, backgroundTick bool, gen uint64,
	cursors map[string]chainCursor, cursorFailed bool,
	pending map[string]int64, pendingFailed bool, now time.Time,
) (ChainStatus, error) {
	mon := s.monitor()
	probes, err := mon.probeWithPool(ctx, plan.Chain, uint64(chainlistIDs[plan.Chain]), plan.Endpoints, livePool, backgroundTick)
	if err != nil {
		return ChainStatus{}, err
	}
	in := chainAssembleInput{
		Plan: plan, Probes: probes, SlowAfter: mon.slowAfter,
		CursorFailed: cursorFailed, Now: now,
	}
	if !cursorFailed {
		if c, ok := cursors[plan.Chain]; ok {
			in.Cursor = &c
		}
		if plan.Enabled {
			in.MissingFor = mon.cursorMissingFor(plan.Chain, in.Cursor != nil)
		}
	}
	if !pendingFailed {
		in.Pending, in.PendingKnown = pending[plan.Chain], true
	}
	if head, ok := bestProbeHead(probes); ok && in.Cursor != nil {
		mon.recordIfGen(plan.Chain, gen, in.Cursor.Block, head)
	}
	in.Window = mon.window(plan.Chain)
	st := assembleChainStatus(in)
	// The traffic counters live in the RPC client, not in the probe, so they are
	// attached after the pure assembly and leave every existing field untouched.
	for i := range st.Nodes {
		if i >= len(plan.Endpoints) {
			break
		}
		if traffic, ok := rpc.EndpointTrafficFor(plan.Endpoints[i]); ok {
			st.Nodes[i].Traffic = &traffic
		}
	}
	return st, nil
}

// ChainProgress reports one chain's scan position: the best node head, the
// confirmed height and how many confirmed blocks the cursor has not covered. The
// backfill job reports the same numbers through this method rather than keeping
// a second copy. Read-only; it reuses passive live-pool telemetry or queries
// only the fastest healthy primary (failing over only on error) instead of
// probing all backup nodes.
func (s *Service) ChainProgress(ctx context.Context, chain string) (*ChainProgress, error) {
	if s == nil {
		return nil, ErrChainNotConfigured
	}
	var plan *chainPlan
	for _, p := range s.chainPlans() {
		if p.Chain == chain {
			plan = &p
			break
		}
	}
	if plan == nil || len(plan.Endpoints) == 0 {
		return nil, ErrChainNotConfigured
	}
	s.mu.RLock()
	livePool := s.pools[chain]
	s.mu.RUnlock()
	head, ok, err := s.monitor().probeHeadOnly(ctx, chain, uint64(chainlistIDs[chain]), plan.Endpoints, livePool)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrChainHeadUnavailable
	}
	cursors, err := s.readChainCursors(ctx)
	if err != nil {
		return nil, err
	}
	confirmed := confirmedHeadOf(head, uint64(max(plan.Confirmations, 0)))
	out := &ChainProgress{Chain: chain, Head: head, ConfirmedHead: confirmed}
	if c, ok := cursors[chain]; ok {
		out.Cursor, out.CursorKnown = c.Block, true
	}
	out.Unscanned = unscannedOf(confirmed, out.Cursor)
	return out, nil
}
