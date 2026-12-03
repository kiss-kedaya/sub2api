package service

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cespare/xxhash/v2"
)

const (
	defaultGatewayAsyncWriteWorkers   = 64
	defaultGatewayAsyncWriteQueueSize = 4096
	gatewayAsyncWriteTimeout          = 2 * time.Second
	gatewayAsyncDropLogInterval       = 5 * time.Second
)

func stickySessionShardKey(groupID int64, sessionHash string) string {
	if sessionHash == "" {
		return ""
	}
	return strconv.FormatInt(groupID, 10) + ":" + sessionHash
}

// GatewaySessionTTLBinding describes one sticky-session key and its TTL for
// pipelined multi-key writes (e.g. OpenAI primary + legacy dual-write).
type GatewaySessionTTLBinding struct {
	SessionHash string
	AccountID   int64
	TTL         time.Duration
}

// GatewaySessionTTLRefresh describes one sticky-session key and its refreshed
// TTL for pipelined multi-key EXPIRE calls.
type GatewaySessionTTLRefresh struct {
	SessionHash string
	TTL         time.Duration
}

type gatewayStickySessionBatchWriteCache interface {
	SetSessionAccountIDsWithTTLs(ctx context.Context, groupID int64, entries []GatewaySessionTTLBinding) error
	RefreshSessionTTLs(ctx context.Context, groupID int64, entries []GatewaySessionTTLRefresh) error
	DeleteSessionAccountIDs(ctx context.Context, groupID int64, sessionHashes []string) error
}

type gatewayFailedSessionsBatchCache interface {
	InvalidateFailedSessionsBatch(ctx context.Context, groupID, userID int64, sessionHashes []string, accountID int64) error
}

type gatewayFailedUserAccountsBatchCache interface {
	FailedUserAccountsBatch(ctx context.Context, groupIDs []int64, userID int64) (map[int64][]int64, error)
}

type gatewayPrefetchCache interface {
	PrefetchSessionAndFailedAccounts(
		ctx context.Context,
		stickyGroupID int64,
		sessionHashes []string,
		failedGroupIDs []int64,
		userID int64,
	) (map[string]int64, map[int64][]int64, error)
}

// gatewayAsyncWritePool runs best-effort gateway cache writes (sticky session
// TTL refresh, sticky bindings, deletes, failed-affinity markers) on a bounded
// sharded worker pool so cross-region Redis RTTs never stall request forwarding
// or HTTP/2 stream completion, while writes sharing the same shard key execute
// strictly in FIFO order.
//
// Zero-value safe: when Enable has not been called (unit tests), DispatchOrSync
// and DispatchOrSyncKeyed execute inline so assertions stay deterministic.
type gatewayAsyncWritePool struct {
	mu        sync.RWMutex
	lanes     []chan func()
	drainDone chan struct{}
	started   bool
	stopped   bool
	wg        sync.WaitGroup

	rr            atomic.Uint64
	droppedCount  atomic.Uint64
	lastDropLogNs atomic.Int64
}

// Enable starts the bounded sharded background worker pool. Safe to call multiple times.
func (p *gatewayAsyncWritePool) Enable(workers, queueSize int) {
	if p == nil {
		return
	}
	if workers <= 0 {
		workers = defaultGatewayAsyncWriteWorkers
	}
	if queueSize <= 0 {
		queueSize = defaultGatewayAsyncWriteQueueSize
	}
	laneCap := queueSize / workers
	if laneCap < 64 {
		laneCap = 64
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started || p.stopped {
		return
	}
	lanes := make([]chan func(), workers)
	for i := range workers {
		q := make(chan func(), laneCap)
		lanes[i] = q
		p.wg.Add(1)
		go func(lane <-chan func()) {
			defer p.wg.Done()
			for fn := range lane {
				if fn == nil {
					continue
				}
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							slog.Error("gateway async cache write panic", "panic", recovered)
						}
					}()
					fn()
				}()
			}
		}(q)
	}
	p.lanes = lanes
	p.drainDone = make(chan struct{})
	p.started = true
}

// DispatchOrSync executes fn synchronously using callerCtx when the async pool
// has not been enabled (unit tests), returning its error. Once enabled, fn is
// queued non-blockingly onto a round-robin lane.
func (p *gatewayAsyncWritePool) DispatchOrSync(callerCtx context.Context, label string, fn func(context.Context) error) error {
	return p.DispatchOrSyncKeyed(callerCtx, "", label, fn)
}

// DispatchOrSyncKeyed routes operations sharing the same non-empty shardKey
// onto the same single-consumer FIFO lane so Set/Refresh/Delete/Invalidate for
// one sticky session can never execute out of order.
func (p *gatewayAsyncWritePool) DispatchOrSyncKeyed(callerCtx context.Context, shardKey, label string, fn func(context.Context) error) error {
	if fn == nil {
		return nil
	}
	if p == nil {
		return fn(callerCtx)
	}
	p.mu.RLock()
	started := p.started
	stopped := p.stopped
	lanes := p.lanes
	if !started {
		p.mu.RUnlock()
		return fn(callerCtx)
	}
	if stopped || len(lanes) == 0 {
		p.mu.RUnlock()
		return nil
	}
	var idx uint64
	if shardKey != "" {
		idx = xxhash.Sum64String(shardKey) % uint64(len(lanes))
	} else {
		idx = (p.rr.Add(1) - 1) % uint64(len(lanes))
	}
	q := lanes[idx]
	task := func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), gatewayAsyncWriteTimeout)
		defer cancel()
		_ = fn(bgCtx)
	}
	select {
	case q <- task:
		p.mu.RUnlock()
		return nil
	default:
		p.mu.RUnlock()
	}
	p.logDrop(label)
	return nil
}

func (p *gatewayAsyncWritePool) logDrop(label string) {
	p.droppedCount.Add(1)
	now := time.Now().UnixNano()
	last := p.lastDropLogNs.Load()
	if now-last < int64(gatewayAsyncDropLogInterval) {
		return
	}
	if !p.lastDropLogNs.CompareAndSwap(last, now) {
		return
	}
	dropped := p.droppedCount.Swap(0)
	if dropped > 0 {
		slog.Warn("gateway async cache write queue full, dropped best-effort writes",
			"latest_op", label,
			"dropped", dropped,
			"window", gatewayAsyncDropLogInterval.String(),
		)
	}
}

// Stop closes all worker lanes and waits for in-flight writes to drain, bounded
// by ctx. Concurrent Stop callers all wait on the shared drainDone channel.
func (p *gatewayAsyncWritePool) Stop(ctx context.Context) {
	if p == nil {
		return
	}
	p.mu.Lock()
	done := p.drainDone
	if !p.stopped {
		p.stopped = true
		lanes := p.lanes
		p.lanes = nil
		for _, q := range lanes {
			if q != nil {
				close(q)
			}
		}
		if done != nil {
			go func() {
				p.wg.Wait()
				close(done)
			}()
		}
	}
	p.mu.Unlock()

	if done == nil {
		return
	}
	if ctx == nil {
		<-done
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}
