// Adapted from ranxi2001/sub2api @ 9620d315, LGPL-3.0-or-later.
package service

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	apiKeySlotRefreshBatchSize = 200
	apiKeySlotRefreshOpTimeout = 2 * time.Second
)

var errIncompleteAPIKeySlotBatchRefresh = errors.New("incomplete API key slot batch refresh result")

// APIKeySlotRefreshCache is optional so stats-only cache implementations remain
// compatible. The cache owns TTL units and chooses a cadence below its expiry.
type APIKeySlotRefreshCache interface {
	APIKeySlotRefreshInterval() time.Duration
	RefreshAPIKeySlot(context.Context, int64, string) (bool, error)
}

// APIKeySlotRefreshTarget identifies one stats-only tracked API key slot.
type APIKeySlotRefreshTarget struct {
	APIKeyID  int64
	RequestID string
}

// APIKeySlotRefreshResult reports the per-slot outcome of a batched refresh.
type APIKeySlotRefreshResult struct {
	Exists bool
	Err    error
}

// APIKeySlotBatchRefreshCache is an optional extension allowing the shared
// stats-only slot renewer to pipeline refreshes across active requests.
type APIKeySlotBatchRefreshCache interface {
	APIKeySlotRefreshCache
	RefreshAPIKeySlotsBatch(ctx context.Context, targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error)
}

type apiKeySlotRefreshRound struct {
	done        chan struct{}
	cancel      context.CancelFunc
	liveInRound int // protected by apiKeySlotRenewer.mu
}

type apiKeySlotEntry struct {
	cache         APIKeyConcurrencyCache
	refresh       APIKeySlotRefreshCache
	apiKeyID      int64
	requestID     string
	interval      time.Duration
	deleteOnce    func()
	stopAfterFunc func() bool

	// Protected by apiKeySlotRenewer.mu:
	nextRefreshAt time.Time
	inMap         bool
	stopped       bool
	inFlightRound *apiKeySlotRefreshRound
	countedInRnd  bool
	deleteDone    chan struct{}
}

// apiKeySlotRenewer is a zero-value-ready shared lazy sweeper for stats-only
// (maxConcurrency==0) API key slots. It starts on 0->1 registration, exits
// automatically when no active entries remain, and supports explicit Stop().
type apiKeySlotRenewer struct {
	mu              sync.Mutex
	entries         map[*apiKeySlotEntry]struct{}
	running         bool
	stopped         bool
	scheduledWakeAt time.Time
	wakeCh          chan struct{}
	doneCh          chan struct{}
	activeRound     *apiKeySlotRefreshRound
	deleteWG        sync.WaitGroup
}

// track returns the full stop+delete release and a stop-only pause used by the
// Live transfer: the stats-only member becomes the Live member atomically, so
// any in-flight refresh must be joined without deleting the successor. An
// externally removed member is still recorded as a cleanup exactly once.
func (r *apiKeySlotRenewer) track(ctx context.Context, cache APIKeyConcurrencyCache, apiKeyID int64, requestID string) (release func(), pause func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	deleteOnce := sync.OnceFunc(func() {
		releaseAPIKeySlot(cache, apiKeyID, requestID)
	})
	refresh, ok := cache.(APIKeySlotRefreshCache)
	if !ok {
		return deleteOnce, func() {}
	}
	interval := refresh.APIKeySlotRefreshInterval()
	if interval <= 0 || ctx.Err() != nil {
		return deleteOnce, func() {}
	}

	e := &apiKeySlotEntry{
		cache:         cache,
		refresh:       refresh,
		apiKeyID:      apiKeyID,
		requestID:     requestID,
		interval:      interval,
		nextRefreshAt: time.Now().Add(interval),
		deleteOnce:    deleteOnce,
	}

	onCancel := func() {
		r.mu.Lock()
		e.stopped = true
		r.removeEntryLocked(e)
		roundCancel := r.decrementLiveInRoundLocked(e)
		r.mu.Unlock()
		if roundCancel != nil {
			roundCancel()
		}
	}

	stopAfterFunc := context.AfterFunc(ctx, onCancel)

	r.mu.Lock()
	if r.stopped || e.stopped {
		r.mu.Unlock()
		stopAfterFunc()
		return deleteOnce, func() {}
	}
	e.stopAfterFunc = stopAfterFunc
	if r.entries == nil {
		r.entries = make(map[*apiKeySlotEntry]struct{})
	}
	r.entries[e] = struct{}{}
	e.inMap = true
	if r.wakeCh == nil {
		r.wakeCh = make(chan struct{}, 1)
	}
	if !r.running {
		r.running = true
		doneCh := make(chan struct{})
		r.doneCh = doneCh
		wakeCh := r.wakeCh
		go r.run(wakeCh, doneCh)
	} else if r.scheduledWakeAt.IsZero() || e.nextRefreshAt.Before(r.scheduledWakeAt) {
		r.wakeLocked()
	}
	r.mu.Unlock()

	pause = sync.OnceFunc(func() {
		stopAfterFunc()
		r.mu.Lock()
		e.stopped = true
		r.removeEntryLocked(e)
		roundCancel := r.decrementLiveInRoundLocked(e)
		round := e.inFlightRound
		delDone := e.deleteDone
		r.mu.Unlock()
		if roundCancel != nil {
			roundCancel()
		}
		if round != nil {
			<-round.done
			r.mu.Lock()
			delDone = e.deleteDone
			r.mu.Unlock()
		}
		if delDone != nil {
			<-delDone
		}
	})
	release = sync.OnceFunc(func() {
		pause()
		deleteOnce()
	})
	return release, pause
}

// Stop halts the shared renewer, cancels any in-flight refresh round, and waits
// for the sweeper goroutine and any spawned missing-member cleanups to exit.
func (r *apiKeySlotRenewer) Stop() {
	r.mu.Lock()
	r.stopped = true
	var stopAfterFuncs []func() bool
	for e := range r.entries {
		e.stopped = true
		e.inMap = false
		if e.stopAfterFunc != nil {
			stopAfterFuncs = append(stopAfterFuncs, e.stopAfterFunc)
		}
		delete(r.entries, e)
	}
	r.entries = nil
	var roundCancel context.CancelFunc
	if r.activeRound != nil {
		roundCancel = r.activeRound.cancel
	}
	doneCh := r.doneCh
	r.wakeLocked()
	r.mu.Unlock()

	if roundCancel != nil {
		roundCancel()
	}
	for _, stopAF := range stopAfterFuncs {
		stopAF()
	}
	if doneCh != nil {
		<-doneCh
	}
	r.deleteWG.Wait()
}

func (r *apiKeySlotRenewer) wakeLocked() {
	if r.wakeCh == nil {
		return
	}
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

func (r *apiKeySlotRenewer) removeEntryLocked(e *apiKeySlotEntry) {
	if !e.inMap {
		return
	}
	delete(r.entries, e)
	e.inMap = false
	if len(r.entries) == 0 {
		r.entries = nil
		r.wakeLocked()
	}
}

func (r *apiKeySlotRenewer) decrementLiveInRoundLocked(e *apiKeySlotEntry) context.CancelFunc {
	if !e.countedInRnd || e.inFlightRound == nil {
		return nil
	}
	e.countedInRnd = false
	e.inFlightRound.liveInRound--
	if e.inFlightRound.liveInRound == 0 {
		return e.inFlightRound.cancel
	}
	return nil
}

func (r *apiKeySlotRenewer) collectDueOrExit(now time.Time) ([]*apiKeySlotEntry, time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scheduledWakeAt = time.Time{}
	if r.stopped || len(r.entries) == 0 {
		r.running = false
		return nil, time.Time{}, true
	}
	var due []*apiKeySlotEntry
	var nextWake time.Time
	for e := range r.entries {
		if e.stopped {
			delete(r.entries, e)
			e.inMap = false
			continue
		}
		if !now.Before(e.nextRefreshAt) {
			due = append(due, e)
		} else if nextWake.IsZero() || e.nextRefreshAt.Before(nextWake) {
			nextWake = e.nextRefreshAt
		}
	}
	if len(r.entries) == 0 {
		r.entries = nil
		r.running = false
		return nil, time.Time{}, true
	}
	if len(due) == 0 && !nextWake.IsZero() {
		r.scheduledWakeAt = nextWake
	}
	return due, nextWake, false
}

func (r *apiKeySlotRenewer) run(wakeCh <-chan struct{}, doneCh chan struct{}) {
	defer close(doneCh)

	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	defer stopTimer()

	for {
		due, nextWake, shouldExit := r.collectDueOrExit(time.Now())
		if shouldExit {
			return
		}
		if len(due) > 0 {
			r.refreshDueEntries(due)
			continue
		}
		wait := time.Until(nextWake)
		if wait <= 0 {
			continue
		}
		if timer == nil {
			timer = time.NewTimer(wait)
		} else {
			stopTimer()
			timer.Reset(wait)
		}
		select {
		case <-timer.C:
		case <-wakeCh:
			stopTimer()
		}
	}
}

func sameRefreshCache(a, b APIKeySlotRefreshCache) bool {
	if a == nil || b == nil {
		return a == b
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

func (r *apiKeySlotRenewer) refreshDueEntries(due []*apiKeySlotEntry) {
	// Entries on a ConcurrencyService share one cache; group by refresh cache
	// defensively so mixed caches (if ever injected) never mix batches.
	for i := 0; i < len(due); {
		refresh := due[i].refresh
		j := i + 1
		for j < len(due) && sameRefreshCache(due[j].refresh, refresh) {
			j++
		}
		group := due[i:j]
		i = j

		if batchCache, ok := refresh.(APIKeySlotBatchRefreshCache); ok {
			for start := 0; start < len(group); start += apiKeySlotRefreshBatchSize {
				end := min(start+apiKeySlotRefreshBatchSize, len(group))
				if !r.executeBatchRound(batchCache, group[start:end]) {
					return
				}
			}
			continue
		}

		for _, e := range group {
			if !r.executeSingleRound(e) {
				return
			}
		}
	}
}

func (r *apiKeySlotRenewer) startRound(candidates []*apiKeySlotEntry) (context.Context, *apiKeySlotRefreshRound, []*apiKeySlotEntry, bool) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return nil, nil, nil, false
	}
	live := make([]*apiKeySlotEntry, 0, len(candidates))
	for _, e := range candidates {
		if e.stopped {
			continue
		}
		live = append(live, e)
	}
	if len(live) == 0 {
		return nil, nil, nil, true
	}
	roundCtx, roundCancel := context.WithCancel(context.Background())
	round := &apiKeySlotRefreshRound{
		done:        make(chan struct{}),
		cancel:      roundCancel,
		liveInRound: len(live),
	}
	for _, e := range live {
		e.inFlightRound = round
		e.countedInRnd = true
		e.nextRefreshAt = now.Add(e.interval)
	}
	r.activeRound = round
	return roundCtx, round, live, true
}

func (r *apiKeySlotRenewer) executeBatchRound(batchCache APIKeySlotBatchRefreshCache, candidates []*apiKeySlotEntry) bool {
	roundCtx, round, live, keepGoing := r.startRound(candidates)
	if !keepGoing || len(live) == 0 {
		return keepGoing
	}

	targets := make([]APIKeySlotRefreshTarget, len(live))
	for i, e := range live {
		targets[i] = APIKeySlotRefreshTarget{
			APIKeyID:  e.apiKeyID,
			RequestID: e.requestID,
		}
	}
	opCtx, opCancel := context.WithTimeout(roundCtx, apiKeySlotRefreshOpTimeout)
	results, batchErr := batchCache.RefreshAPIKeySlotsBatch(opCtx, targets)
	opCancel()

	r.completeRound(round, live, results, batchErr)
	return true
}

func (r *apiKeySlotRenewer) executeSingleRound(e *apiKeySlotEntry) bool {
	roundCtx, round, live, keepGoing := r.startRound([]*apiKeySlotEntry{e})
	if !keepGoing || len(live) == 0 {
		return keepGoing
	}

	opCtx, opCancel := context.WithTimeout(roundCtx, apiKeySlotRefreshOpTimeout)
	exists, err := e.refresh.RefreshAPIKeySlot(opCtx, e.apiKeyID, e.requestID)
	opCancel()

	r.completeRound(round, live, []APIKeySlotRefreshResult{{Exists: exists, Err: err}}, nil)
	return true
}

func (r *apiKeySlotRenewer) completeRound(round *apiKeySlotRefreshRound, live []*apiKeySlotEntry, results []APIKeySlotRefreshResult, batchErr error) {
	doneNow := time.Now()
	type asyncDelete struct {
		fn   func()
		done chan struct{}
	}
	var asyncDeletes []asyncDelete
	var stopAfterFuncs []func() bool

	allZeroResults := len(results) > 0
	for _, r := range results {
		if r.Exists || r.Err != nil {
			allZeroResults = false
			break
		}
	}

	r.mu.Lock()
	if r.activeRound == round {
		r.activeRound = nil
	}
	for i, e := range live {
		if e.inFlightRound == round {
			e.inFlightRound = nil
		}
		if e.countedInRnd {
			e.countedInRnd = false
			round.liveInRound--
		}
		if e.stopped {
			continue
		}
		var res APIKeySlotRefreshResult
		if i < len(results) {
			res = results[i]
			if batchErr != nil && allZeroResults {
				res.Err = batchErr
			}
		} else if batchErr != nil {
			res.Err = batchErr
		} else {
			res.Err = errIncompleteAPIKeySlotBatchRefresh
		}
		if res.Err != nil {
			logger.LegacyPrintf("service.concurrency", "Warning: failed to refresh api key slot for %d (req=%s): %v", e.apiKeyID, e.requestID, res.Err)
			if doneNow.After(e.nextRefreshAt) {
				e.nextRefreshAt = doneNow.Add(e.interval)
			}
			continue
		}
		if !res.Exists {
			// A manually removed or expired member must never be recreated.
			e.stopped = true
			r.removeEntryLocked(e)
			if e.stopAfterFunc != nil {
				stopAfterFuncs = append(stopAfterFuncs, e.stopAfterFunc)
			}
			delDone := make(chan struct{})
			e.deleteDone = delDone
			r.deleteWG.Add(1)
			asyncDeletes = append(asyncDeletes, asyncDelete{fn: e.deleteOnce, done: delDone})
			continue
		}
		if doneNow.After(e.nextRefreshAt) {
			e.nextRefreshAt = doneNow.Add(e.interval)
		}
	}
	r.mu.Unlock()

	round.cancel()
	for _, stopAF := range stopAfterFuncs {
		stopAF()
	}
	for _, item := range asyncDeletes {
		go func(del asyncDelete) {
			defer r.deleteWG.Done()
			defer close(del.done)
			del.fn()
		}(item)
	}
	close(round.done)
}

func releaseAPIKeySlot(cache APIKeyConcurrencyCache, apiKeyID int64, requestID string) {
	// An ambiguous write or delete is safe to compensate with the same exact ID.
	// Bound the entire cleanup, including backoff, independently of the request.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		opCtx, stop := context.WithTimeout(ctx, time.Second)
		err = cache.ReleaseAPIKeySlot(opCtx, apiKeyID, requestID)
		stop()
		if err == nil {
			return
		}
		if attempt < 2 {
			timer := time.NewTimer(time.Duration(attempt+1) * 100 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	logger.LegacyPrintf("service.concurrency", "Warning: failed to release api key slot for %d (req=%s) after bounded retries: %v", apiKeyID, requestID, err)
}
