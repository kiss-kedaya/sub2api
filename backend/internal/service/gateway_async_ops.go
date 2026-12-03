package service

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultGatewayAsyncWriteWorkers   = 64
	defaultGatewayAsyncWriteQueueSize = 4096
	gatewayAsyncWriteTimeout          = 2 * time.Second
	gatewayAsyncDropLogInterval       = 5 * time.Second
)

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
// TTL refresh, sticky bindings, failed-affinity markers) on a bounded worker
// pool so cross-region Redis RTTs never stall request forwarding or HTTP/2
// stream completion.
//
// Zero-value safe: when Enable has not been called (unit tests), DispatchOrSync
// executes inline so assertions stay deterministic.
type gatewayAsyncWritePool struct {
	mu      sync.RWMutex
	queue   chan func()
	started bool
	stopped bool
	wg      sync.WaitGroup

	droppedCount  atomic.Uint64
	lastDropLogNs atomic.Int64
}

// Enable starts the bounded background worker pool. Safe to call multiple times.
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
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started || p.stopped {
		return
	}
	q := make(chan func(), queueSize)
	p.queue = q
	p.started = true
	for range workers {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for fn := range q {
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
		}()
	}
}

// DispatchOrSync executes fn synchronously using callerCtx when the async pool
// has not been enabled (unit tests), returning its error. Once enabled, fn is
// queued non-blockingly and runs with a detached bounded timeout context; when
// the queue is full, best-effort writes are dropped with throttled logging
// rather than stalling the request hot path.
func (p *gatewayAsyncWritePool) DispatchOrSync(callerCtx context.Context, label string, fn func(context.Context) error) error {
	if fn == nil {
		return nil
	}
	if p == nil {
		return fn(callerCtx)
	}
	p.mu.RLock()
	started := p.started
	stopped := p.stopped
	q := p.queue
	if !started {
		p.mu.RUnlock()
		return fn(callerCtx)
	}
	if stopped || q == nil {
		p.mu.RUnlock()
		return nil
	}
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

// Stop closes the queue and waits for in-flight writes to drain, bounded by ctx.
func (p *gatewayAsyncWritePool) Stop(ctx context.Context) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	q := p.queue
	p.queue = nil
	if q != nil {
		close(q)
	}
	p.mu.Unlock()

	if q == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}
