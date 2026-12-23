package middleware

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	usageInflightInitialDelay      = time.Second
	usageInflightRefreshInterval   = 15 * time.Second
	usageInflightDeleteQueueCap    = 65536
	usageInflightBatchLimit        = 200
	usageInflightWarnInterval      = 30 * time.Second
	usageInflightDeleteMaxAttempts = 3
	usageInflightDeleteRetryBase   = 100 * time.Millisecond
	usageInflightHeapShrinkCap     = 4096
)

// proceedAuthenticated 鉴权已经通过。包一层在途记录，再进入后面的处理。
func proceedAuthenticated(c *gin.Context) {
	if c == nil {
		return
	}
	stop := trackUsageInflight(c)
	defer stop()
	c.Next()
}

func trackUsageInflight(c *gin.Context) func() {
	noop := func() {}
	if c == nil || c.Request == nil || c.Request.Method == http.MethodOptions || skipUsageInflightPath(c.Request.URL.Path) {
		return noop
	}
	userID, apiKeyID, groupID, email := usageInflightIdentity(c)
	if userID <= 0 {
		return noop
	}
	reqCtx := c.Request.Context()
	requestID, _ := reqCtx.Value(ctxkey.ClientRequestID).(string)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID, _ = reqCtx.Value(ctxkey.RequestID).(string)
		requestID = strings.TrimSpace(requestID)
	}
	if requestID == "" {
		return noop
	}
	now := time.Now()
	path := c.Request.URL.Path
	snap := service.UsageInflightSnapshot{
		RequestID:   requestID,
		UserID:      userID,
		APIKeyID:    apiKeyID,
		GroupID:     groupID,
		Email:       email,
		Model:       usageInflightModel(reqCtx),
		Stream:      usageInflightStream(c),
		WebSocket:   strings.EqualFold(c.GetHeader("Upgrade"), "websocket") || strings.Contains(path, "/realtime/"),
		StartedAt:   now,
		InputTokens: usageInflightInputTokens(c),
	}
	if accountID, ok := reqCtx.Value(ctxkey.AccountID).(int64); ok {
		snap.AccountID = accountID
	}
	if teamID, ok := reqCtx.Value(ctxkey.TeamID).(int64); ok && teamID > 0 {
		snap.TeamID = teamID
	} else if value, exists := c.Get(string(ContextKeyTeamID)); exists {
		if tid, ok := value.(int64); ok && tid > 0 {
			snap.TeamID = tid
		}
	}
	snap.ReservedAmount = service.InflightReservationFromContext(reqCtx).Amount()
	fillUsageInflightDisplay(c, &snap)

	state := &usageInflightWriteState{
		ginCtx:      c,
		requestCtx:  reqCtx,
		userID:      userID,
		requestID:   requestID,
		snap:        snap,
		nextFlushAt: now.Add(usageInflightInitialDelay),
	}
	c.Writer = &usageInflightWriter{ResponseWriter: c.Writer, state: state}

	if service.HasUsageInflightStore() && reqCtx.Err() == nil {
		sw := defaultUsageInflightSweeper.shardFor(userID, requestID)
		state.sweeper = sw
		c.Set(service.UsageInflightNotifyKey, state)
		sw.register(state, state.nextFlushAt)
	}

	// closeState 无条件先拿 state.mu.Lock() 再置 closed=true; ginCtx=nil，
	// 严禁无锁短路，确保与 sweeper 的 snapshotLocked() 构成严格 happens-before，
	// 防止 defer stop() 返回后 Gin 复用 *gin.Context 时发生竞态。
	closeState := func() {
		state.mu.Lock()
		alreadyClosed := state.closed
		state.closed = true
		state.closedFlag.Store(true)
		state.ginCtx = nil
		persisted := state.persisted
		sweeper := state.sweeper
		key := service.UsageInflightKey{UserID: state.userID, RequestID: state.requestID}
		state.mu.Unlock()
		if alreadyClosed {
			return
		}
		if sweeper != nil {
			sweeper.unregister(state, key, persisted)
		}
	}

	stopAfterFunc := context.AfterFunc(reqCtx, closeState)
	return func() {
		stopAfterFunc()
		closeState()
	}
}

func skipUsageInflightPath(path string) bool {
	switch {
	case strings.HasSuffix(path, "/usage"), strings.HasSuffix(path, "/usage/me"), strings.HasSuffix(path, "/billing"), strings.HasSuffix(path, "/count_tokens"):
		return true
	case strings.Contains(path, "/models"):
		return true
	default:
		return false
	}
}

func usageInflightIdentity(c *gin.Context) (userID, apiKeyID, groupID int64, email string) {
	if c.Request != nil {
		if id, ok := c.Request.Context().Value(ctxkey.UserID).(int64); ok {
			userID = id
		}
		if group, ok := c.Request.Context().Value(ctxkey.Group).(*service.Group); ok && group != nil {
			groupID = group.ID
		}
	}
	if value, exists := c.Get(string(ContextKeyAPIKey)); exists {
		if key, ok := value.(*service.APIKey); ok && key != nil {
			apiKeyID = key.ID
			if userID == 0 {
				userID = key.UserID
			}
			if groupID == 0 && key.GroupID != nil {
				groupID = *key.GroupID
			}
			if key.User != nil {
				email = key.User.Email
			}
		}
	}
	if userID == 0 {
		if value, exists := c.Get(string(ContextKeyUser)); exists {
			if subject, ok := value.(AuthSubject); ok {
				userID = subject.UserID
			}
		}
	}
	return userID, apiKeyID, groupID, email
}

func usageInflightModel(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if model, ok := service.RequestedPublicModelFromContext(ctx); ok {
		return strings.TrimSpace(model)
	}
	model, _ := ctx.Value(ctxkey.Model).(string)
	return strings.TrimSpace(model)
}

func usageInflightStream(c *gin.Context) bool {
	if c.Query("stream") == "true" {
		return true
	}
	return strings.Contains(strings.ToLower(c.GetHeader("Accept")), "text/event-stream")
}

func usageInflightInputTokens(c *gin.Context) int {
	if c.Request != nil && c.Request.ContentLength > 0 {
		return int(c.Request.ContentLength / 4)
	}
	return 0
}

type usageInflightWriteState struct {
	ginCtx        *gin.Context
	requestCtx    context.Context
	userID        int64
	requestID     string
	snap          service.UsageInflightSnapshot
	bytes         atomic.Int64
	firstRecorded atomic.Bool
	closedFlag    atomic.Bool
	persistedFlag atomic.Bool
	metaComplete  atomic.Bool
	streamFlag    atomic.Bool
	first         *int
	closed        bool
	persisted     bool
	dirty         bool
	nextFlushAt   time.Time
	sweeper       *usageInflightSweeper
	mu            sync.Mutex

	// Sweeper-owned scheduling metadata (protected exclusively by sweeper.mu).
	// heapPos is 1-based: 0 means not currently in sweeper.heap, pos >= 1 means
	// sweeper.heap[pos-1] == this state.
	registered       bool
	heapPos          int
	heapDueAt        time.Time
	heapDirtyPending bool
}

// note 只在请求 goroutine 里调。header 也只能在这里读：后台扫表 goroutine 读它，
// 会和 handler 的 Header().Set 撞成 fatal error: concurrent map read and map write，进程直接重启。
//
// padding 为真表示这次写的是网关自己的 SSE 注释心跳（见 isSSEKeepaliveComment）。
// 它由心跳 goroutine 写出，所以这里不读 header；它也不是上游的输出，不记首字、
// 不计字节。否则上游一个字没回的请求会显示成「首字 10 秒、每秒 0.3 个 token」。
func (s *usageInflightWriteState) note(n int, header http.Header, padding bool) {
	if s == nil || n <= 0 || s.closedFlag.Load() {
		return
	}
	if padding {
		s.streamFlag.Store(true)
		return
	}
	s.bytes.Add(int64(n))
	if s.firstRecorded.Load() {
		return
	}

	// Slow path: first non-padding write only (at most once per request).
	s.mu.Lock()
	if s.closed || s.first != nil {
		s.mu.Unlock()
		return
	}
	ms := int(time.Since(s.snap.StartedAt).Milliseconds())
	if ms < 0 {
		ms = 0
	}
	s.first = &ms
	s.firstRecorded.Store(true)
	wakeSweeper := false
	if s.persisted {
		s.dirty = true
		wakeSweeper = true
	}
	if strings.Contains(strings.ToLower(header.Get("Content-Type")), "text/event-stream") {
		s.snap.Stream = true
		s.streamFlag.Store(true)
	}
	sweeper := s.sweeper
	s.mu.Unlock()
	if wakeSweeper && sweeper != nil {
		sweeper.markDirtyAndWake(s)
	}
}

// NotifyMetadataChanged implements service.UsageInflightMetadataNotifier.
func (s *usageInflightWriteState) NotifyMetadataChanged() {
	s.notifyMetadataChanged()
}

// notifyMetadataChanged 在首次落盘缺少关键元数据（Model 或 AccountID）且新上下文已补齐时，
// 立刻唤醒 sweeper 刷新 Redis 快照；未落盘短请求（<1s）或已完整落盘请求走原子快路径，0 锁竞争、0 额外唤醒。
func (s *usageInflightWriteState) notifyMetadataChanged() {
	if s == nil || s.closedFlag.Load() || !s.persistedFlag.Load() || s.metaComplete.Load() {
		return
	}
	s.mu.Lock()
	if s.closed || !s.persisted || s.ginCtx == nil {
		s.mu.Unlock()
		return
	}
	needModel := s.snap.Model == ""
	needAccount := s.snap.AccountID == 0
	if !needModel && !needAccount {
		s.metaComplete.Store(true)
		s.mu.Unlock()
		return
	}
	ctx := s.requestCtx
	if value, ok := s.ginCtx.Get(service.UsageInflightRequestContextKey); ok {
		if current, ok := value.(context.Context); ok {
			ctx = current
		}
	}
	hasNewModel := needModel && usageInflightModel(ctx) != ""
	hasNewAccount := false
	if needAccount && ctx != nil {
		if accountID, ok := ctx.Value(ctxkey.AccountID).(int64); ok && accountID > 0 {
			hasNewAccount = true
		}
	}
	if !hasNewModel && !hasNewAccount {
		s.mu.Unlock()
		return
	}
	alreadyDirty := s.dirty
	s.dirty = true
	sweeper := s.sweeper
	s.mu.Unlock()
	if !alreadyDirty && sweeper != nil {
		sweeper.markDirtyAndWake(s)
	}
}

func (s *usageInflightWriteState) snapshotLocked() service.UsageInflightSnapshot {
	snap := s.snap
	snap.OutputTokens = int(s.bytes.Load() / 4)
	snap.FirstTokenMs = s.first
	if s.streamFlag.Load() {
		snap.Stream = true
	}
	ctx := s.requestCtx
	if s.ginCtx != nil {
		if value, ok := s.ginCtx.Get(service.UsageInflightRequestContextKey); ok {
			if current, ok := value.(context.Context); ok {
				ctx = current
			}
		}
	}
	if ctx != nil {
		if model := usageInflightModel(ctx); model != "" {
			snap.Model = model
		}
		if accountID, ok := ctx.Value(ctxkey.AccountID).(int64); ok && accountID > 0 {
			snap.AccountID = accountID
		}
		if amount := service.InflightReservationFromContext(ctx).Amount(); amount > 0 {
			snap.ReservedAmount = amount
		}
	}
	refreshUsageInflightDisplay(s.ginCtx, &snap, ctx)
	snap.UpdatedAt = time.Now()
	s.snap = snap
	return snap
}

type usageInflightFlushItem struct {
	state *usageInflightWriteState
	snap  service.UsageInflightSnapshot
}

type usageInflightDeleteItem struct {
	key      service.UsageInflightKey
	attempts int
	readyAt  time.Time
}

type usageInflightRequeueItem struct {
	state *usageInflightWriteState
	dueAt time.Time
}

// usageInflightSweepScratch holds per-sweeper reusable slices owned exclusively
// by the single active run() goroutine (cleared on exit). All per-sweep slices
// are bounded to at most usageInflightBatchLimit items.
type usageInflightSweepScratch struct {
	states          []*usageInflightWriteState
	requeue         []usageInflightRequeueItem
	toSave          []usageInflightFlushItem
	closedStates    []*usageInflightWriteState
	deleteBatch     []usageInflightDeleteItem
	deleteKeys      []service.UsageInflightKey
	snaps           []service.UsageInflightSnapshot
	closedAfterSave []service.UsageInflightKey
}

// usageInflightSweeper 共享懒启停扫表器：0->1 自动启动，active 为空且删除队列排空时自动退出。
// 使用按到期时间排序的侵入式最小堆，单次扫表仅弹出不超过 batch limit 的到期项（O(due * log N)），
// 避免高并发长流下每次扫表拷贝全量 active map 引发锁抖动与 GC 风暴。
type usageInflightSweeper struct {
	mu              sync.Mutex
	heap            []*usageInflightWriteState
	activeCount     int
	deleteQueue     []service.UsageInflightKey
	deleteHead      int
	retryDeletes    []usageInflightDeleteItem
	deleteSet       map[service.UsageInflightKey]struct{}
	running         bool
	scheduledWakeAt time.Time
	sweepScratch    usageInflightSweepScratch
	wakeCh          chan struct{}
	lastWarnAt      atomic.Int64
	deleteDropped   atomic.Uint64
	lastDropWarnAt  atomic.Int64
}

const usageInflightSweeperShards = 16

type usageInflightSweeperPool struct {
	shards [usageInflightSweeperShards]*usageInflightSweeper
}

func newUsageInflightSweeperPool() *usageInflightSweeperPool {
	p := &usageInflightSweeperPool{}
	for i := range p.shards {
		p.shards[i] = newUsageInflightSweeper()
	}
	return p
}

func (p *usageInflightSweeperPool) shardFor(userID int64, requestID string) *usageInflightSweeper {
	// Mix userID and requestID with FNV-1a without allocating.
	h := uint64(14695981039346656037) ^ uint64(userID)
	h *= 1099511628211
	for i := 0; i < len(requestID); i++ {
		h ^= uint64(requestID[i])
		h *= 1099511628211
	}
	return p.shards[h&(usageInflightSweeperShards-1)]
}

func (p *usageInflightSweeperPool) isIdle() bool {
	if p == nil {
		return true
	}
	for _, sw := range p.shards {
		if !sw.isIdle() {
			return false
		}
	}
	return true
}

var defaultUsageInflightSweeper = newUsageInflightSweeperPool()

func newUsageInflightSweeper() *usageInflightSweeper {
	return &usageInflightSweeper{
		wakeCh: make(chan struct{}, 1),
	}
}

func (sw *usageInflightSweeper) isIdle() bool {
	if sw == nil {
		return true
	}
	sw.mu.Lock()
	idle := !sw.running && sw.activeCount == 0 && len(sw.heap) == 0 && sw.pendingDeleteCountLocked() == 0
	sw.mu.Unlock()
	return idle
}

func usageInflightHeapBefore(a, b *usageInflightWriteState) bool {
	return a.heapDueAt.Before(b.heapDueAt)
}

func (sw *usageInflightSweeper) heapSwapLocked(i, j int) {
	a, b := sw.heap[i], sw.heap[j]
	sw.heap[i], sw.heap[j] = b, a
	b.heapPos = i + 1
	a.heapPos = j + 1
}

func (sw *usageInflightSweeper) heapSiftUpLocked(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !usageInflightHeapBefore(sw.heap[i], sw.heap[parent]) {
			break
		}
		sw.heapSwapLocked(i, parent)
		i = parent
	}
}

func (sw *usageInflightSweeper) heapSiftDownLocked(i int) {
	n := len(sw.heap)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && usageInflightHeapBefore(sw.heap[right], sw.heap[left]) {
			smallest = right
		}
		if !usageInflightHeapBefore(sw.heap[smallest], sw.heap[i]) {
			break
		}
		sw.heapSwapLocked(i, smallest)
		i = smallest
	}
}

func (sw *usageInflightSweeper) heapPushLocked(s *usageInflightWriteState) {
	sw.heap = append(sw.heap, s)
	idx := len(sw.heap) - 1
	s.heapPos = idx + 1
	sw.heapSiftUpLocked(idx)
}

func (sw *usageInflightSweeper) heapPopLocked() *usageInflightWriteState {
	n := len(sw.heap)
	top := sw.heap[0]
	last := sw.heap[n-1]
	sw.heap[n-1] = nil
	sw.heap = sw.heap[:n-1]
	top.heapPos = 0
	if n > 1 {
		sw.heap[0] = last
		last.heapPos = 1
		sw.heapSiftDownLocked(0)
	}
	return top
}

func (sw *usageInflightSweeper) heapRemoveLocked(s *usageInflightWriteState) {
	pos := s.heapPos
	if pos <= 0 {
		return
	}
	idx := pos - 1
	n := len(sw.heap)
	last := sw.heap[n-1]
	sw.heap[n-1] = nil
	sw.heap = sw.heap[:n-1]
	s.heapPos = 0
	if idx < n-1 {
		sw.heap[idx] = last
		last.heapPos = idx + 1
		if idx > 0 && usageInflightHeapBefore(sw.heap[idx], sw.heap[(idx-1)/2]) {
			sw.heapSiftUpLocked(idx)
		} else {
			sw.heapSiftDownLocked(idx)
		}
	}
}

func (sw *usageInflightSweeper) maybeShrinkHeapLocked() {
	if len(sw.heap) == 0 && sw.activeCount == 0 {
		sw.heap = nil
		return
	}
	if cap(sw.heap) > usageInflightHeapShrinkCap && len(sw.heap)*4 <= cap(sw.heap) {
		newCap := max(len(sw.heap)*2, 1024)
		shrunk := make([]*usageInflightWriteState, len(sw.heap), newCap)
		copy(shrunk, sw.heap)
		sw.heap = shrunk
	}
}

func (sw *usageInflightSweeper) wake() {
	select {
	case sw.wakeCh <- struct{}{}:
	default:
	}
}

func (sw *usageInflightSweeper) markDirtyAndWake(state *usageInflightWriteState) {
	if state == nil {
		return
	}
	sw.mu.Lock()
	needWake := false
	if state.registered {
		if state.heapPos > 0 {
			state.heapDueAt = time.Time{}
			sw.heapSiftUpLocked(state.heapPos - 1)
		} else {
			state.heapDirtyPending = true
		}
		needWake = sw.running
	}
	sw.mu.Unlock()
	if needWake {
		sw.wake()
	}
}

func (sw *usageInflightSweeper) resetSweepScratchLocked() {
	clear(sw.sweepScratch.states)
	clear(sw.sweepScratch.requeue)
	clear(sw.sweepScratch.toSave)
	clear(sw.sweepScratch.closedStates)
	clear(sw.sweepScratch.deleteBatch)
	clear(sw.sweepScratch.deleteKeys)
	clear(sw.sweepScratch.snaps)
	clear(sw.sweepScratch.closedAfterSave)
	sw.sweepScratch = usageInflightSweepScratch{}
}

func (sw *usageInflightSweeper) ensureStartedLocked() bool {
	if sw.running {
		return false
	}
	sw.running = true
	go sw.run()
	return true
}

func (sw *usageInflightSweeper) registerLocked(state *usageInflightWriteState, nextFlushAt time.Time) {
	if state == nil {
		return
	}
	if state.registered {
		state.heapDueAt = nextFlushAt
		if state.heapPos > 0 {
			idx := state.heapPos - 1
			if idx > 0 && usageInflightHeapBefore(sw.heap[idx], sw.heap[(idx-1)/2]) {
				sw.heapSiftUpLocked(idx)
			} else {
				sw.heapSiftDownLocked(idx)
			}
		}
		return
	}
	state.registered = true
	state.heapDirtyPending = false
	state.heapDueAt = nextFlushAt
	sw.activeCount++
	sw.heapPushLocked(state)
}

func (sw *usageInflightSweeper) register(state *usageInflightWriteState, nextFlushAt time.Time) {
	sw.mu.Lock()
	sw.registerLocked(state, nextFlushAt)
	startedNow := sw.ensureStartedLocked()
	needWake := !startedNow && (sw.scheduledWakeAt.IsZero() || nextFlushAt.Before(sw.scheduledWakeAt))
	sw.mu.Unlock()
	if needWake {
		sw.wake()
	}
}

func (sw *usageInflightSweeper) unregister(state *usageInflightWriteState, key service.UsageInflightKey, enqueueDelete bool) {
	sw.mu.Lock()
	becameEmpty := false
	if state != nil && state.registered {
		state.registered = false
		state.heapDirtyPending = false
		sw.heapRemoveLocked(state)
		sw.activeCount--
		becameEmpty = sw.activeCount == 0
		sw.maybeShrinkHeapLocked()
	}
	dropped := uint64(0)
	needWake := becameEmpty && sw.running
	if enqueueDelete {
		if sw.enqueueDeleteLocked(key) {
			dropped = 1
		}
		startedNow := sw.ensureStartedLocked()
		needWake = !startedNow
	}
	sw.mu.Unlock()
	if dropped > 0 {
		sw.recordDeleteDrop(dropped)
	}
	if needWake {
		sw.wake()
	}
}

func (sw *usageInflightSweeper) enqueueDeletes(keys []service.UsageInflightKey) {
	if len(keys) == 0 {
		return
	}
	sw.mu.Lock()
	dropped := uint64(0)
	for _, key := range keys {
		if sw.enqueueDeleteLocked(key) {
			dropped++
		}
	}
	startedNow := sw.ensureStartedLocked()
	sw.mu.Unlock()
	if dropped > 0 {
		sw.recordDeleteDrop(dropped)
	}
	if !startedNow {
		sw.wake()
	}
}

func (sw *usageInflightSweeper) pendingDeleteCountLocked() int {
	return (len(sw.deleteQueue) - sw.deleteHead) + len(sw.retryDeletes)
}

func (sw *usageInflightSweeper) enqueueDeleteLocked(key service.UsageInflightKey) bool {
	if key.UserID <= 0 || key.RequestID == "" {
		return false
	}
	if sw.deleteSet != nil {
		if _, dup := sw.deleteSet[key]; dup {
			return false
		}
	}
	if sw.pendingDeleteCountLocked() >= usageInflightDeleteQueueCap {
		return true
	}
	if sw.deleteSet == nil {
		sw.deleteSet = make(map[service.UsageInflightKey]struct{})
	}
	sw.deleteSet[key] = struct{}{}
	sw.deleteQueue = append(sw.deleteQueue, key)
	return false
}

func (sw *usageInflightSweeper) requeueFailedDeletes(items []usageInflightDeleteItem, now time.Time) {
	if len(items) == 0 {
		return
	}
	sw.mu.Lock()
	dropped := uint64(0)
	for _, item := range items {
		nextAttempts := item.attempts + 1
		if nextAttempts >= usageInflightDeleteMaxAttempts {
			continue
		}
		if item.key.UserID <= 0 || item.key.RequestID == "" {
			continue
		}
		if sw.deleteSet != nil {
			if _, dup := sw.deleteSet[item.key]; dup {
				continue
			}
		}
		if sw.pendingDeleteCountLocked() >= usageInflightDeleteQueueCap {
			dropped++
			continue
		}
		if sw.deleteSet == nil {
			sw.deleteSet = make(map[service.UsageInflightKey]struct{})
		}
		sw.deleteSet[item.key] = struct{}{}
		sw.retryDeletes = append(sw.retryDeletes, usageInflightDeleteItem{
			key:      item.key,
			attempts: nextAttempts,
			readyAt:  now.Add(time.Duration(nextAttempts) * usageInflightDeleteRetryBase),
		})
	}
	sw.mu.Unlock()
	if dropped > 0 {
		sw.recordDeleteDrop(dropped)
	}
}

func (sw *usageInflightSweeper) nextDeleteWakeLocked(now time.Time) (time.Time, bool) {
	if len(sw.deleteQueue)-sw.deleteHead > 0 {
		return now, true
	}
	if len(sw.retryDeletes) == 0 {
		return time.Time{}, false
	}
	earliest := sw.retryDeletes[0].readyAt
	for _, item := range sw.retryDeletes[1:] {
		if item.readyAt.Before(earliest) {
			earliest = item.readyAt
		}
	}
	if !earliest.After(now) {
		return now, true
	}
	return earliest, true
}

func (sw *usageInflightSweeper) popDeleteBatch(now time.Time, limit int) []usageInflightDeleteItem {
	return sw.popDeleteBatchInto(now, limit, nil)
}

func (sw *usageInflightSweeper) popDeleteBatchInto(now time.Time, limit int, dst []usageInflightDeleteItem) []usageInflightDeleteItem {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if limit <= 0 || sw.pendingDeleteCountLocked() <= 0 {
		return dst[:0]
	}
	batch := dst[:0]
	if len(sw.retryDeletes) > 0 {
		kept := sw.retryDeletes[:0]
		for _, item := range sw.retryDeletes {
			if len(batch) < limit && !item.readyAt.After(now) {
				batch = append(batch, item)
				delete(sw.deleteSet, item.key)
				continue
			}
			kept = append(kept, item)
		}
		clear(sw.retryDeletes[len(kept):])
		if len(kept) == 0 {
			sw.retryDeletes = nil
		} else {
			sw.retryDeletes = kept
		}
	}
	freshPending := len(sw.deleteQueue) - sw.deleteHead
	if remLimit := limit - len(batch); remLimit > 0 && freshPending > 0 {
		n := min(freshPending, remLimit)
		batch = slices.Grow(batch, n)
		for _, key := range sw.deleteQueue[sw.deleteHead : sw.deleteHead+n] {
			batch = append(batch, usageInflightDeleteItem{key: key})
			delete(sw.deleteSet, key)
		}
		clear(sw.deleteQueue[sw.deleteHead : sw.deleteHead+n])
		sw.deleteHead += n
		if sw.deleteHead >= len(sw.deleteQueue) {
			sw.deleteQueue = nil
			sw.deleteHead = 0
		} else if sw.deleteHead >= usageInflightBatchLimit && sw.deleteHead*2 >= len(sw.deleteQueue) {
			rem := len(sw.deleteQueue) - sw.deleteHead
			copy(sw.deleteQueue[:rem], sw.deleteQueue[sw.deleteHead:])
			clear(sw.deleteQueue[rem:])
			sw.deleteQueue = sw.deleteQueue[:rem]
			sw.deleteHead = 0
		}
	}
	if sw.pendingDeleteCountLocked() == 0 {
		sw.deleteSet = nil
	}
	return batch
}

func (sw *usageInflightSweeper) collectDueAndCheckExit(now time.Time) ([]usageInflightFlushItem, time.Time, bool) {
	sw.mu.Lock()
	sw.scheduledWakeAt = time.Time{}
	if sw.activeCount == 0 && sw.pendingDeleteCountLocked() == 0 {
		sw.heap = nil
		sw.resetSweepScratchLocked()
		sw.running = false
		sw.mu.Unlock()
		return nil, time.Time{}, true
	}
	if len(sw.heap) == 0 {
		delWake, hasDel := sw.nextDeleteWakeLocked(now)
		if hasDel && delWake.After(now) {
			sw.scheduledWakeAt = delWake
			sw.mu.Unlock()
			return nil, delWake, false
		}
		sw.mu.Unlock()
		return nil, now, false
	}
	if sw.heap[0].heapDueAt.After(now) {
		delWake, hasDel := sw.nextDeleteWakeLocked(now)
		if hasDel && !delWake.After(now) {
			sw.mu.Unlock()
			return nil, now, false
		}
		wake := sw.heap[0].heapDueAt
		if hasDel && delWake.Before(wake) {
			wake = delWake
		}
		sw.scheduledWakeAt = wake
		sw.mu.Unlock()
		return nil, wake, false
	}

	states := sw.sweepScratch.states[:0]
	if cap(states) < usageInflightBatchLimit && len(sw.heap) > cap(states) {
		states = make([]*usageInflightWriteState, 0, min(len(sw.heap), usageInflightBatchLimit))
	}
	for len(sw.heap) > 0 && len(states) < usageInflightBatchLimit && !sw.heap[0].heapDueAt.After(now) {
		states = append(states, sw.heapPopLocked())
	}
	sw.mu.Unlock()

	clear(sw.sweepScratch.toSave)
	toSave := sw.sweepScratch.toSave[:0]
	if cap(toSave) < len(states) {
		toSave = make([]usageInflightFlushItem, 0, len(states))
	}
	closedStates := sw.sweepScratch.closedStates[:0]
	requeue := sw.sweepScratch.requeue[:0]
	if cap(requeue) < len(states) {
		requeue = make([]usageInflightRequeueItem, 0, len(states))
	}
	for _, s := range states {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			closedStates = append(closedStates, s)
			continue
		}
		due := (!s.persisted && !now.Before(s.nextFlushAt)) || (s.persisted && (s.dirty || !now.Before(s.nextFlushAt)))
		if due {
			s.persisted = true
			s.persistedFlag.Store(true)
			s.dirty = false
			s.nextFlushAt = now.Add(usageInflightRefreshInterval)
			snap := s.snapshotLocked()
			if snap.Model != "" && snap.AccountID > 0 {
				s.metaComplete.Store(true)
			}
			nextAt := s.nextFlushAt
			s.mu.Unlock()
			toSave = append(toSave, usageInflightFlushItem{state: s, snap: snap})
			requeue = append(requeue, usageInflightRequeueItem{state: s, dueAt: nextAt})
			continue
		}
		nextAt := s.nextFlushAt
		s.mu.Unlock()
		requeue = append(requeue, usageInflightRequeueItem{state: s, dueAt: nextAt})
	}
	clear(states)
	sw.sweepScratch.states = states[:0]

	sw.mu.Lock()
	for _, s := range closedStates {
		if s.registered {
			s.registered = false
			s.heapDirtyPending = false
			sw.activeCount--
		}
	}
	clear(closedStates)
	sw.sweepScratch.closedStates = closedStates[:0]

	for _, item := range requeue {
		s := item.state
		if !s.registered {
			continue
		}
		dueAt := item.dueAt
		if s.heapDirtyPending {
			s.heapDirtyPending = false
			dueAt = time.Time{}
		}
		s.heapDueAt = dueAt
		sw.heapPushLocked(s)
	}
	clear(requeue)
	sw.sweepScratch.requeue = requeue[:0]
	sw.maybeShrinkHeapLocked()

	if len(toSave) > 0 {
		sw.sweepScratch.toSave = toSave
		var nextWake time.Time
		if len(sw.heap) > 0 {
			if !sw.heap[0].heapDueAt.After(now) {
				nextWake = now
			} else {
				nextWake = sw.heap[0].heapDueAt
			}
		}
		sw.mu.Unlock()
		return toSave, nextWake, false
	}

	sw.sweepScratch.toSave = toSave[:0]
	if sw.activeCount == 0 && sw.pendingDeleteCountLocked() == 0 {
		sw.heap = nil
		sw.resetSweepScratchLocked()
		sw.running = false
		sw.mu.Unlock()
		return nil, time.Time{}, true
	}
	delWake, hasDel := sw.nextDeleteWakeLocked(now)
	if hasDel && !delWake.After(now) {
		sw.mu.Unlock()
		return nil, now, false
	}
	var wake time.Time
	if len(sw.heap) > 0 {
		wake = sw.heap[0].heapDueAt
		if !wake.After(now) {
			sw.mu.Unlock()
			return nil, now, false
		}
	}
	if hasDel && (wake.IsZero() || delWake.Before(wake)) {
		wake = delWake
	}
	if wake.IsZero() {
		sw.mu.Unlock()
		return nil, now, false
	}
	sw.scheduledWakeAt = wake
	sw.mu.Unlock()
	return nil, wake, false
}

func (sw *usageInflightSweeper) run() {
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
		batch := sw.popDeleteBatchInto(time.Now(), usageInflightBatchLimit, sw.sweepScratch.deleteBatch[:0])
		if len(batch) > 0 {
			keys := slices.Grow(sw.sweepScratch.deleteKeys[:0], len(batch))
			for _, item := range batch {
				keys = append(keys, item.key)
			}
			if err := service.DeleteUsageInflightBatch(context.Background(), keys); err != nil {
				sw.warnThrottled("delete_batch", err)
				sw.requeueFailedDeletes(batch, time.Now())
			}
			clear(keys)
			sw.sweepScratch.deleteKeys = keys[:0]
		}
		clear(batch)
		sw.sweepScratch.deleteBatch = batch[:0]

		toSave, nextWake, shouldExit := sw.collectDueAndCheckExit(time.Now())
		if shouldExit {
			return
		}

		if len(toSave) > 0 {
			snaps := slices.Grow(sw.sweepScratch.snaps[:0], len(toSave))
			for _, item := range toSave {
				snaps = append(snaps, item.snap)
			}
			if err := service.SaveUsageInflightBatch(context.Background(), snaps); err != nil {
				sw.warnThrottled("save_batch", err)
			}
			// 防幽灵行复活硬红线：SaveBatch 返回后逐条加锁重检 state.closed，
			// 已关闭者补入删除队列（独立于 closeState 的防双删逻辑）。
			closedAfterSave := sw.sweepScratch.closedAfterSave[:0]
			for _, item := range toSave {
				item.state.mu.Lock()
				closed := item.state.closed
				item.state.mu.Unlock()
				if closed {
					closedAfterSave = append(closedAfterSave, service.UsageInflightKey{
						UserID:    item.snap.UserID,
						RequestID: item.snap.RequestID,
					})
				}
			}
			if len(closedAfterSave) > 0 {
				sw.enqueueDeletes(closedAfterSave)
			}
			clear(toSave)
			sw.sweepScratch.toSave = toSave[:0]
			clear(snaps)
			sw.sweepScratch.snaps = snaps[:0]
			clear(closedAfterSave)
			sw.sweepScratch.closedAfterSave = closedAfterSave[:0]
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
		case <-sw.wakeCh:
			stopTimer()
		}
	}
}

func (sw *usageInflightSweeper) warnThrottled(op string, err error) {
	now := time.Now().UnixNano()
	last := sw.lastWarnAt.Load()
	if now-last < int64(usageInflightWarnInterval) {
		return
	}
	if !sw.lastWarnAt.CompareAndSwap(last, now) {
		return
	}
	fields := []zap.Field{zap.String("op", op)}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	logger.L().Warn("usage_inflight_sweeper_warning", fields...)
}

func (sw *usageInflightSweeper) recordDeleteDrop(n uint64) {
	if n == 0 {
		return
	}
	sw.deleteDropped.Add(n)
	now := time.Now().UnixNano()
	last := sw.lastDropWarnAt.Load()
	if now-last < int64(usageInflightWarnInterval) {
		return
	}
	if !sw.lastDropWarnAt.CompareAndSwap(last, now) {
		return
	}
	dropped := sw.deleteDropped.Swap(0)
	if dropped > 0 {
		logger.L().Warn("usage_inflight_sweeper_warning",
			zap.String("op", "delete_queue_full"),
			zap.Uint64("dropped", dropped),
			zap.Int("queue_cap", usageInflightDeleteQueueCap),
		)
	}
}

type usageInflightWriter struct {
	gin.ResponseWriter
	state *usageInflightWriteState
}

func (w *usageInflightWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *usageInflightWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	w.state.note(n, w.Header(), isSSEKeepaliveComment(data))
	return n, err
}

func (w *usageInflightWriter) WriteString(data string) (int, error) {
	n, err := w.ResponseWriter.WriteString(data)
	w.state.note(n, w.Header(), isSSEKeepaliveComment(data))
	return n, err
}

// isSSEKeepaliveComment 识别一次只含 SSE 注释行的短写入（": keepalive\n\n" 这类）：
// 每一行都以冒号开头或是空行。注释行后面跟着 data:/event: 的写入是真实事件，
// 不算心跳；长度上限把碰巧以冒号开头的二进制分片排除在外。
func isSSEKeepaliveComment[T ~string | ~[]byte](data T) bool {
	if len(data) == 0 || len(data) > 64 || data[0] != ':' || data[len(data)-1] != '\n' {
		return false
	}
	lineStart := true
	for i := 0; i < len(data); i++ {
		switch {
		case data[i] == '\n':
			lineStart = true
		case data[i] == '\r':
		case lineStart && data[i] != ':':
			return false
		default:
			lineStart = false
		}
	}
	return true
}

// fillUsageInflightDisplay 建快照时在请求 goroutine 里调一次。
// 客户端 IP 要读 Request.Header，只能在这里算：gateway_bedrock 等路径会在请求中途改它。
func fillUsageInflightDisplay(c *gin.Context, snap *service.UsageInflightSnapshot) {
	if c == nil || snap == nil {
		return
	}
	if value, exists := c.Get(string(ContextKeyAPIKey)); exists {
		if key, ok := value.(*service.APIKey); ok && key != nil {
			if name := strings.TrimSpace(key.Name); name != "" {
				snap.APIKeyName = name
			}
		}
	}
	refreshUsageInflightDisplay(c, snap, c.Request.Context())
	if snap.InboundEndpoint == "" && c.Request != nil && c.Request.URL != nil {
		snap.InboundEndpoint = strings.TrimSpace(c.Request.URL.Path)
	}
	if addr := strings.TrimSpace(ip.GetClientIP(c)); addr != "" {
		snap.IPAddress = addr
	}
}

// refreshUsageInflightDisplay 会在定时器 goroutine 里跑，handler 此时还在写 gin.Context。
// 只读带锁的 c.Get 和已发布的 context，不能读取 handler 正在替换的 c.Request。
func refreshUsageInflightDisplay(c *gin.Context, snap *service.UsageInflightSnapshot, ctx context.Context) {
	if c == nil || snap == nil {
		return
	}
	if v, ok := c.Get("_gateway_inbound_endpoint"); ok {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			snap.InboundEndpoint = strings.TrimSpace(s)
		}
	}
	if endpoint := strings.TrimSpace(service.GetActualOpenAIUpstreamEndpoint(c)); endpoint != "" {
		snap.UpstreamEndpoint = endpoint
	} else if v, ok := c.Get("_gateway_actual_upstream_endpoint"); ok {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			snap.UpstreamEndpoint = strings.TrimSpace(s)
		}
	}
	if ctx != nil {
		if group, ok := ctx.Value(ctxkey.Group).(*service.Group); ok && group != nil {
			snap.GroupID = group.ID
			snap.GroupName = strings.TrimSpace(group.Name)
		}
		if accountID, ok := ctx.Value(ctxkey.AccountID).(int64); ok && accountID > 0 {
			// Clear the old name on an ID-only failover selection.
			snap.AccountID = accountID
			snap.AccountName, _ = ctx.Value(ctxkey.AccountName).(string)
		}
		if effort := service.RequestedReasoningEffortFromContext(ctx); effort != nil {
			snap.ReasoningEffort = *effort
		}
	}
}
