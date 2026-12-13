package streamengine

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// ErrStreamPanic is the base sentinel error delivered when an async SSE reader
// goroutine recovers from a panic. Callers may supply a wrapped subsystem
// sentinel via LinePumpConfig.PanicError so errors.Is(err, ErrStreamPanic)
// stays true while preserving subsystem-specific sentinel checks.
var ErrStreamPanic = errors.New("stream reader panicked")

// ErrStreamIntervalTimeout indicates no upstream SSE line arrived within the
// configured StreamDataIntervalTimeout window.
var ErrStreamIntervalTimeout = errors.New("stream data interval timeout")

// LineSource is satisfied by *bufio.Scanner and custom SSE document scanners.
type LineSource interface {
	Scan() bool
	Bytes() []byte
	Err() error
}

// LineEvent represents a single scanned line or terminal read/panic error
// emitted by a LinePump.
type LineEvent struct {
	Line       []byte
	Err        error
	NeedAck    bool
	RingEndPos uint64
}

// LinePumpConfig configures an async panic-recovering SSE LinePump.
type LinePumpConfig struct {
	Source            LineSource
	Closer            io.Closer
	ScannerBuf        *ScannerBuf64K
	ReleaseOnExit     func()
	QueueSize         int
	ShutdownTimeout   time.Duration
	CanonicalLine     func([]byte) []byte
	NeedAck           func(raw []byte) bool
	AckErrors         bool
	CopyLines         bool
	PanicError        error
	OnPanic           func(recovered any)
	OnShutdownTimeout func()
}

// LinePump runs a single panic-recovering reader goroutine over an SSE
// LineSource, forwarding lines through a bounded channel while tracking
// monotonic upstream read activity and managing pooled scanner/ring buffers.
type LinePump struct {
	events            chan LineEvent
	done              chan struct{}
	scanDone          chan struct{}
	ack               chan struct{}
	ring              *LineRing
	ringConsumed      atomic.Uint64
	startedAt         time.Time
	lastReadElapsed   atomic.Int64
	closer            io.Closer
	shutdownTimeout   time.Duration
	onShutdownTimeout func()
	stopOnce          sync.Once
}

// StartLinePump starts an async SSE scanner goroutine and returns a LinePump.
// Callers must always defer pump.Stop().
func StartLinePump(cfg LinePumpConfig) *LinePump {
	queueSize := cfg.QueueSize
	if queueSize <= 0 {
		queueSize = DefaultQueueSize
	}
	shutdownTimeout := cfg.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = DefaultShutdownTimeout
	}
	panicErr := cfg.PanicError
	if panicErr == nil {
		panicErr = ErrStreamPanic
	}

	p := &LinePump{
		events:            make(chan LineEvent, queueSize),
		done:              make(chan struct{}),
		scanDone:          make(chan struct{}),
		startedAt:         time.Now(),
		closer:            cfg.Closer,
		shutdownTimeout:   shutdownTimeout,
		onShutdownTimeout: cfg.OnShutdownTimeout,
	}
	if cfg.NeedAck != nil || cfg.AckErrors {
		p.ack = make(chan struct{}, 1)
	}
	if !cfg.CopyLines {
		p.ring = GetLineRing()
	}

	sendEvent := func(ev LineEvent) bool {
		select {
		case p.events <- ev:
		case <-p.done:
			return false
		}
		if !ev.NeedAck || p.ack == nil {
			return true
		}
		select {
		case <-p.ack:
			return true
		case <-p.done:
			return false
		}
	}

	go func(scanBuf *ScannerBuf64K, ring *LineRing) {
		defer close(p.scanDone)
		if scanBuf != nil {
			defer PutScannerBuf64K(scanBuf)
		}
		if cfg.ReleaseOnExit != nil {
			defer cfg.ReleaseOnExit()
		}
		defer close(p.events)
		// Must run before close(p.events): LIFO; sending on a closed channel panics.
		defer func() {
			if recovered := recover(); recovered != nil {
				if cfg.OnPanic != nil {
					cfg.OnPanic(recovered)
				}
				_ = sendEvent(LineEvent{Err: panicErr})
			}
		}()

		if cfg.Source == nil {
			return
		}
		var ringWrite uint64
		for cfg.Source.Scan() {
			p.lastReadElapsed.Store(int64(time.Since(p.startedAt)))
			raw := cfg.Source.Bytes()
			needAck := cfg.NeedAck != nil && cfg.NeedAck(raw)
			var (
				line   []byte
				endPos uint64
			)
			if ring != nil {
				line, endPos = ring.CopyLine(raw, needAck, &ringWrite, &p.ringConsumed, cfg.CanonicalLine)
			} else if len(raw) > 0 {
				if cfg.CanonicalLine != nil {
					line = cfg.CanonicalLine(raw)
				}
				if line == nil {
					line = append([]byte(nil), raw...)
				}
			}
			if !sendEvent(LineEvent{Line: line, NeedAck: needAck, RingEndPos: endPos}) {
				return
			}
		}
		if err := cfg.Source.Err(); err != nil {
			_ = sendEvent(LineEvent{Err: err, NeedAck: cfg.AckErrors})
		}
	}(cfg.ScannerBuf, p.ring)

	return p
}

// Events returns the bounded event channel fed by the scanner goroutine.
func (p *LinePump) Events() <-chan LineEvent {
	if p == nil {
		return nil
	}
	return p.events
}

// QueueLen returns the number of currently buffered unread line events.
func (p *LinePump) QueueLen() int {
	if p == nil {
		return 0
	}
	return len(p.events)
}

// QueueDrained reports whether the buffered event channel currently has no
// waiting items, enabling multi-event batch flushing on bursts.
func (p *LinePump) QueueDrained() bool {
	return p.QueueLen() == 0
}

// Release frees ev's ring slot (if any) and acknowledges backpressure (if required).
func (p *LinePump) Release(ev LineEvent) {
	if p == nil {
		return
	}
	if ev.RingEndPos != 0 {
		p.ringConsumed.Store(ev.RingEndPos)
	}
	if ev.NeedAck {
		p.Ack()
	}
}

// ReleaseRingPos advances the ring consumer cursor to endPos when non-zero.
func (p *LinePump) ReleaseRingPos(endPos uint64) {
	if p != nil && endPos != 0 {
		p.ringConsumed.Store(endPos)
	}
}

// Ack delivers a non-blocking backpressure acknowledgement to the scanner goroutine.
func (p *LinePump) Ack() {
	if p == nil || p.ack == nil {
		return
	}
	select {
	case p.ack <- struct{}{}:
	default:
	}
}

// SinceLastRead returns the monotonic duration elapsed since the most recent
// upstream line was read (or since pump startup if no line has arrived yet).
func (p *LinePump) SinceLastRead() time.Duration {
	if p == nil {
		return 0
	}
	return time.Since(p.startedAt) - time.Duration(p.lastReadElapsed.Load())
}

// TimedOut reports whether at least interval has elapsed without upstream reads.
func (p *LinePump) TimedOut(interval time.Duration) bool {
	return interval > 0 && p.SinceLastRead() >= interval
}

// Stop signals the scanner goroutine to exit, closes Closer (if configured),
// waits up to ShutdownTimeout for scan completion, and returns the pooled
// LineRing only after the scanner goroutine has cleanly exited.
func (p *LinePump) Stop() {
	if p == nil {
		return
	}
	p.stopOnce.Do(func() {
		close(p.done)
		if p.closer != nil {
			_ = p.closer.Close()
		}
		if p.ring == nil && p.onShutdownTimeout == nil {
			return
		}
		select {
		case <-p.scanDone:
			PutLineRing(p.ring)
			return
		default:
		}
		timer := time.NewTimer(p.shutdownTimeout)
		defer StopAndDrainTimer(timer)
		select {
		case <-p.scanDone:
			PutLineRing(p.ring)
		case <-timer.C:
			if p.onShutdownTimeout != nil {
				p.onShutdownTimeout()
			}
		}
	})
}

// PullPump adapts LinePump into a pull-style Next() iterator with an optional
// per-line data-interval timeout (<=0 disables timeout).
type PullPump struct {
	pump     *LinePump
	timer    *time.Timer
	interval time.Duration
	stopOnce sync.Once
}

// StartPullPump starts a panic-recovering pull-based SSE line pump.
func StartPullPump(cfg LinePumpConfig, interval time.Duration) *PullPump {
	cfg.CopyLines = true
	p := &PullPump{
		pump:     StartLinePump(cfg),
		interval: interval,
	}
	if interval > 0 {
		p.timer = time.NewTimer(interval)
	}
	return p
}

// Next blocks until the next line arrives, the stream ends (io.EOF), an error
// or recovered panic occurs, or interval elapses (ErrStreamIntervalTimeout).
func (p *PullPump) Next() (string, error) {
	if p == nil || p.pump == nil {
		return "", io.EOF
	}
	var timeoutCh <-chan time.Time
	if p.timer != nil {
		timeoutCh = p.timer.C
	}
	select {
	case ev, ok := <-p.pump.Events():
		if !ok {
			return "", io.EOF
		}
		p.resetTimer()
		if ev.Err != nil {
			return "", ev.Err
		}
		return string(ev.Line), nil
	case <-timeoutCh:
		return "", ErrStreamIntervalTimeout
	}
}

func (p *PullPump) resetTimer() {
	if p.timer == nil {
		return
	}
	StopAndDrainTimer(p.timer)
	p.timer.Reset(p.interval)
}

// Stop terminates the pull pump and stops its timeout timer.
func (p *PullPump) Stop() {
	if p == nil {
		return
	}
	p.stopOnce.Do(func() {
		if p.timer != nil {
			StopAndDrainTimer(p.timer)
		}
		if p.pump != nil {
			p.pump.Stop()
		}
	})
}

// StopAndDrainTimer stops t and drains a pending tick if t already fired.
func StopAndDrainTimer(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

// IntervalWatchdog manages either a periodic ticker or a resettable timer for
// StreamDataIntervalTimeout monitoring.
type IntervalWatchdog struct {
	interval time.Duration
	ticker   *time.Ticker
	timer    *time.Timer
	ch       <-chan time.Time
}

// NewIntervalTicker starts a periodic ticker watchdog when interval > 0.
func NewIntervalTicker(interval time.Duration) *IntervalWatchdog {
	w := &IntervalWatchdog{interval: interval}
	if interval > 0 {
		w.ticker = time.NewTicker(interval)
		w.ch = w.ticker.C
	}
	return w
}

// NewIntervalTimer starts a resettable one-shot timer watchdog when interval > 0.
func NewIntervalTimer(interval time.Duration) *IntervalWatchdog {
	w := &IntervalWatchdog{interval: interval}
	if interval > 0 {
		w.timer = time.NewTimer(interval)
		w.ch = w.timer.C
	}
	return w
}

// C returns the watchdog channel, or nil when disabled.
func (w *IntervalWatchdog) C() <-chan time.Time {
	if w == nil {
		return nil
	}
	return w.ch
}

// Interval returns the configured timeout duration.
func (w *IntervalWatchdog) Interval() time.Duration {
	if w == nil {
		return 0
	}
	return w.interval
}

// Expired checks sinceLastRead against the watchdog interval. For timer-backed
// watchdogs, when remaining > 0, Expired automatically resets the timer.
func (w *IntervalWatchdog) Expired(sinceLastRead time.Duration) bool {
	if w == nil || w.interval <= 0 {
		return false
	}
	remaining := w.interval - sinceLastRead
	if remaining > 0 {
		if w.timer != nil && w.ch != nil {
			StopAndDrainTimer(w.timer)
			w.timer.Reset(remaining)
		}
		return false
	}
	return true
}

// Rearm resets a timer-backed watchdog after a tick that did not terminate the
// stream. If remaining := interval - sinceLastRead is positive, it schedules
// the timer for remaining; otherwise it rearms for the full configured interval.
// For ticker-backed or stopped watchdogs, Rearm is a no-op.
func (w *IntervalWatchdog) Rearm(sinceLastRead time.Duration) {
	if w == nil || w.timer == nil || w.ch == nil || w.interval <= 0 {
		return
	}
	d := w.interval - sinceLastRead
	if d <= 0 {
		d = w.interval
	}
	StopAndDrainTimer(w.timer)
	w.timer.Reset(d)
}

// ResetInterval rearms a timer-backed watchdog to its full configured interval.
// For ticker-backed or stopped watchdogs, ResetInterval is a no-op.
func (w *IntervalWatchdog) ResetInterval() {
	if w == nil || w.timer == nil || w.ch == nil || w.interval <= 0 {
		return
	}
	StopAndDrainTimer(w.timer)
	w.timer.Reset(w.interval)
}

// Stop halts the underlying ticker or timer.
func (w *IntervalWatchdog) Stop() {
	if w == nil {
		return
	}
	if w.ticker != nil {
		w.ticker.Stop()
	}
	if w.timer != nil {
		StopAndDrainTimer(w.timer)
	}
	w.ch = nil
}

// KeepaliveTimer manages a resettable downstream SSE keepalive timer.
type KeepaliveTimer struct {
	interval time.Duration
	timer    *time.Timer
	ticker   *time.Ticker
	ch       <-chan time.Time
}

// NewKeepaliveTimer creates a resettable timer firing every interval when > 0.
func NewKeepaliveTimer(interval time.Duration) *KeepaliveTimer {
	k := &KeepaliveTimer{interval: interval}
	if interval > 0 {
		k.timer = time.NewTimer(interval)
		k.ch = k.timer.C
	}
	return k
}

// NewKeepaliveTicker creates a ticker-based keepalive schedule when interval > 0.
func NewKeepaliveTicker(interval time.Duration) *KeepaliveTimer {
	k := &KeepaliveTimer{interval: interval}
	if interval > 0 {
		k.ticker = time.NewTicker(interval)
		k.ch = k.ticker.C
	}
	return k
}

// C returns the keepalive channel, or nil when disabled.
func (k *KeepaliveTimer) C() <-chan time.Time {
	if k == nil {
		return nil
	}
	return k.ch
}

// Interval returns the configured keepalive interval.
func (k *KeepaliveTimer) Interval() time.Duration {
	if k == nil {
		return 0
	}
	return k.interval
}

// Disable silences future keepalive ticks without changing the configured interval.
func (k *KeepaliveTimer) Disable() {
	if k == nil {
		return
	}
	k.ch = nil
}

// Reset rearms a timer-backed keepalive for d (defaults to the configured interval).
func (k *KeepaliveTimer) Reset(d time.Duration) {
	if k == nil || k.timer == nil || k.ch == nil {
		return
	}
	if d <= 0 {
		d = k.interval
	}
	StopAndDrainTimer(k.timer)
	k.timer.Reset(d)
}

// ResetInterval rearms a timer-backed keepalive to its full configured interval.
func (k *KeepaliveTimer) ResetInterval() {
	if k == nil {
		return
	}
	k.Reset(k.interval)
}

// Ready checks whether interval has elapsed since lastWriteAt. If not ready on
// a timer-backed keepalive, it automatically rearms for the remaining duration.
func (k *KeepaliveTimer) Ready(lastWriteAt time.Time) bool {
	if k == nil || k.interval <= 0 {
		return false
	}
	elapsed := time.Since(lastWriteAt)
	if elapsed < k.interval {
		if k.timer != nil {
			k.Reset(k.interval - elapsed)
		}
		return false
	}
	return true
}

// Stop releases the underlying timer or ticker.
func (k *KeepaliveTimer) Stop() {
	if k == nil {
		return
	}
	if k.timer != nil {
		StopAndDrainTimer(k.timer)
	}
	if k.ticker != nil {
		k.ticker.Stop()
	}
	k.ch = nil
}

// LoopConfig drives RunLoop over a LinePump with integrated data-interval
// watchdog, keepalive ticks, and optional client-disconnect / grace channels.
type LoopConfig struct {
	Pump                    *LinePump
	Interval                *IntervalWatchdog
	Keepalive               *KeepaliveTimer
	ClientCancelCh          <-chan struct{}
	GraceCh                 func() <-chan time.Time
	CheckQueueBeforeTimeout bool
	BeforeSelect            func()
	// OnLine handles each scanned line. Returning true terminates the loop.
	// Callers are responsible for calling Pump.Release(ev) when finished with ev.Line.
	OnLine func(ev LineEvent, queueDrained bool) (stop bool)
	// OnEOF runs once when the pump channel closes cleanly.
	OnEOF func()
	// OnError runs once when the pump emits a scan error or recovered panic.
	OnError func(err error)
	// OnTimeout runs when the interval watchdog expires without upstream reads.
	// Returning true terminates the loop.
	OnTimeout func() (stop bool)
	// OnKeepalive runs on each keepalive tick.
	OnKeepalive func()
	// OnClientCancel runs once when ClientCancelCh closes. Returning true terminates the loop.
	OnClientCancel func() (stop bool)
	// OnGrace runs when the optional GraceCh fires. Returning true terminates the loop.
	OnGrace func() (stop bool)
}

// RunLoop runs the standard SSE select loop over cfg.Pump until OnLine/OnTimeout/
// OnClientCancel/OnGrace requests stop, or the pump emits EOF or an error.
func RunLoop(cfg LoopConfig) {
	if cfg.Pump == nil {
		return
	}
	clientCancelCh := cfg.ClientCancelCh
	for {
		if cfg.BeforeSelect != nil {
			cfg.BeforeSelect()
		}
		var graceCh <-chan time.Time
		if cfg.GraceCh != nil {
			graceCh = cfg.GraceCh()
		}
		select {
		case ev, ok := <-cfg.Pump.Events():
			if !ok {
				if cfg.OnEOF != nil {
					cfg.OnEOF()
				}
				return
			}
			if ev.Err != nil {
				cfg.Pump.Release(ev)
				if cfg.OnError != nil {
					cfg.OnError(ev.Err)
				}
				return
			}
			if cfg.OnLine != nil && cfg.OnLine(ev, cfg.Pump.QueueDrained()) {
				return
			}

		case <-clientCancelCh:
			clientCancelCh = nil
			if cfg.OnClientCancel != nil && cfg.OnClientCancel() {
				return
			}

		case <-graceCh:
			if cfg.OnGrace != nil && cfg.OnGrace() {
				return
			}

		case <-cfg.Interval.C():
			if cfg.CheckQueueBeforeTimeout && !cfg.Pump.QueueDrained() {
				cfg.Interval.Rearm(cfg.Pump.SinceLastRead())
				continue
			}
			if !cfg.Interval.Expired(cfg.Pump.SinceLastRead()) {
				continue
			}
			if cfg.OnTimeout != nil && cfg.OnTimeout() {
				return
			}
			cfg.Interval.ResetInterval()

		case <-cfg.Keepalive.C():
			if cfg.OnKeepalive != nil {
				cfg.OnKeepalive()
			}
		}
	}
}
