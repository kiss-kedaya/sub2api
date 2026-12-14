package service

import (
	"container/list"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

var (
	errInvalidTimingWheelArgs = errors.New("timing wheel interval and numSlots must be positive and execute must be non-nil")
	errTimingWheelNilKey      = errors.New("timing wheel key must not be nil")
	errTimingWheelStopped     = errors.New("timing wheel is stopped")
)

type timingWheelExecute func(key, value any)

type timingWheelEntry struct {
	key    any
	value  any
	circle int64
}

type timingWheelLocation struct {
	pos  int
	elem *list.Element
}

type timingWheelDueTask struct {
	key   any
	value any
}

// hashedTimingWheel is a concurrency-safe, stdlib-only hashed timing wheel
// supporting arbitrary delays via a per-entry rounds (circle) counter.
type hashedTimingWheel struct {
	interval time.Duration
	numSlots int
	execute  timingWheelExecute

	mu         sync.Mutex
	slots      []*list.List
	timers     map[any]*timingWheelLocation
	currentPos int
	stopped    bool

	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
}

func newHashedTimingWheel(interval time.Duration, numSlots int, execute timingWheelExecute) (*hashedTimingWheel, error) {
	if interval <= 0 || numSlots <= 0 || execute == nil {
		return nil, errInvalidTimingWheelArgs
	}
	slots := make([]*list.List, numSlots)
	for i := range slots {
		slots[i] = list.New()
	}
	tw := &hashedTimingWheel{
		interval: interval,
		numSlots: numSlots,
		execute:  execute,
		slots:    slots,
		timers:   make(map[any]*timingWheelLocation),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go tw.run()
	return tw, nil
}

func (tw *hashedTimingWheel) run() {
	defer close(tw.doneCh)
	ticker := time.NewTicker(tw.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			tw.onTick()
		case <-tw.stopCh:
			return
		}
	}
}

func (tw *hashedTimingWheel) onTick() {
	var due []timingWheelDueTask

	tw.mu.Lock()
	if tw.stopped {
		tw.mu.Unlock()
		return
	}
	tw.currentPos = (tw.currentPos + 1) % tw.numSlots
	slot := tw.slots[tw.currentPos]
	for elem := slot.Front(); elem != nil; {
		next := elem.Next()
		entry, ok := elem.Value.(*timingWheelEntry)
		if !ok {
			slot.Remove(elem)
			elem = next
			continue
		}
		if entry.circle > 0 {
			entry.circle--
			elem = next
			continue
		}
		slot.Remove(elem)
		if loc, ok := tw.timers[entry.key]; ok && loc.elem == elem {
			delete(tw.timers, entry.key)
		}
		due = append(due, timingWheelDueTask{key: entry.key, value: entry.value})
		elem = next
	}
	tw.mu.Unlock()

	for _, task := range due {
		go tw.runTask(task.key, task.value)
	}
}

func (tw *hashedTimingWheel) runTask(key, value any) {
	defer func() {
		if r := recover(); r != nil {
			logger.LegacyPrintf("service.timing_wheel", "[TimingWheel] task %v panicked: %v\n%s", key, r, debug.Stack())
		}
	}()
	tw.execute(key, value)
}

func (tw *hashedTimingWheel) getPositionAndCircleLocked(delay time.Duration) (pos int, circle int64) {
	steps := int64(delay / tw.interval)
	if steps < 1 {
		steps = 1
	}
	numSlots := int64(tw.numSlots)
	circle = (steps - 1) / numSlots
	pos = int((int64(tw.currentPos) + steps) % numSlots)
	return pos, circle
}

func (tw *hashedTimingWheel) SetTimer(key, value any, delay time.Duration) error {
	if key == nil {
		return errTimingWheelNilKey
	}

	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.stopped {
		return errTimingWheelStopped
	}

	if existing, ok := tw.timers[key]; ok {
		tw.slots[existing.pos].Remove(existing.elem)
		delete(tw.timers, key)
	}

	pos, circle := tw.getPositionAndCircleLocked(delay)
	elem := tw.slots[pos].PushBack(&timingWheelEntry{
		key:    key,
		value:  value,
		circle: circle,
	})
	tw.timers[key] = &timingWheelLocation{pos: pos, elem: elem}
	return nil
}

func (tw *hashedTimingWheel) RemoveTimer(key any) error {
	if key == nil {
		return errTimingWheelNilKey
	}

	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.stopped {
		return errTimingWheelStopped
	}
	if existing, ok := tw.timers[key]; ok {
		tw.slots[existing.pos].Remove(existing.elem)
		delete(tw.timers, key)
	}
	return nil
}

func (tw *hashedTimingWheel) Stop() {
	tw.stopOnce.Do(func() {
		tw.mu.Lock()
		tw.stopped = true
		for i := range tw.slots {
			tw.slots[i].Init()
		}
		clear(tw.timers)
		tw.mu.Unlock()
		close(tw.stopCh)
	})
	<-tw.doneCh
}

var newTimingWheel = newHashedTimingWheel

// TimingWheelService wraps an internal stdlib hashed timing wheel for task scheduling.
type TimingWheelService struct {
	tw        *hashedTimingWheel
	stopOnce  sync.Once
	recMu     sync.Mutex
	recurring map[string]*atomic.Bool
}

// NewTimingWheelService creates a new TimingWheelService instance.
func NewTimingWheelService() (*TimingWheelService, error) {
	// 1 second tick, 3600 slots = 1 hour per revolution; longer delays use rounds counter.
	// execute function: runs func() type tasks.
	tw, err := newTimingWheel(1*time.Second, 3600, func(key, value any) {
		if fn, ok := value.(func()); ok {
			fn()
		}
	})
	if err != nil {
		return nil, fmt.Errorf("创建 timing wheel 失败: %w", err)
	}
	return &TimingWheelService{
		tw:        tw,
		recurring: make(map[string]*atomic.Bool),
	}, nil
}

// Start starts the timing wheel.
func (s *TimingWheelService) Start() {
	logger.LegacyPrintf("service.timing_wheel", "%s", "[TimingWheel] Started")
}

// Stop stops the timing wheel.
func (s *TimingWheelService) Stop() {
	if s == nil || s.tw == nil {
		return
	}
	s.stopOnce.Do(func() {
		s.recMu.Lock()
		for k, cancelled := range s.recurring {
			cancelled.Store(true)
			delete(s.recurring, k)
		}
		s.recMu.Unlock()

		s.tw.Stop()
		logger.LegacyPrintf("service.timing_wheel", "%s", "[TimingWheel] Stopped")
	})
}

// Schedule schedules a one-time task.
func (s *TimingWheelService) Schedule(name string, delay time.Duration, fn func()) {
	if s == nil || s.tw == nil || fn == nil {
		return
	}
	s.recMu.Lock()
	s.cancelRecurringTokenLocked(name)
	err := s.tw.SetTimer(name, fn, delay)
	s.recMu.Unlock()
	if err != nil {
		logger.LegacyPrintf("service.timing_wheel", "[TimingWheel] SetTimer failed for %q: %v", name, err)
	}
}

// ScheduleRecurring schedules a recurring task.
func (s *TimingWheelService) ScheduleRecurring(name string, interval time.Duration, fn func()) {
	if s == nil || s.tw == nil || fn == nil {
		return
	}
	cancelled := &atomic.Bool{}
	var schedule func()
	schedule = func() {
		if cancelled.Load() {
			return
		}
		fn()
		s.recMu.Lock()
		if cancelled.Load() {
			s.recMu.Unlock()
			return
		}
		err := s.tw.SetTimer(name, schedule, interval)
		s.recMu.Unlock()
		if err != nil && !cancelled.Load() {
			logger.LegacyPrintf("service.timing_wheel", "[TimingWheel] recurring SetTimer failed for %q: %v", name, err)
		}
	}

	s.recMu.Lock()
	if prev, ok := s.recurring[name]; ok {
		prev.Store(true)
	}
	s.recurring[name] = cancelled
	err := s.tw.SetTimer(name, schedule, interval)
	if err != nil {
		cancelled.Store(true)
		if s.recurring[name] == cancelled {
			delete(s.recurring, name)
		}
	}
	s.recMu.Unlock()
	if err != nil {
		logger.LegacyPrintf("service.timing_wheel", "[TimingWheel] initial SetTimer failed for %q: %v", name, err)
	}
}

// Cancel cancels a scheduled task.
func (s *TimingWheelService) Cancel(name string) {
	if s == nil || s.tw == nil {
		return
	}
	s.recMu.Lock()
	s.cancelRecurringTokenLocked(name)
	_ = s.tw.RemoveTimer(name)
	s.recMu.Unlock()
}

func (s *TimingWheelService) cancelRecurringTokenLocked(name string) {
	if prev, ok := s.recurring[name]; ok {
		prev.Store(true)
		delete(s.recurring, name)
	}
}
