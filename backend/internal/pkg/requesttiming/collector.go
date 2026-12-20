// Package requesttiming records bounded, request-local observations. It never
// retains request/response bodies, headers, URLs, or raw error messages.
package requesttiming

import (
	"context"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/transportdiag"
	"github.com/google/uuid"
)

type key struct{}
type Span struct {
	Name    string  `json:"name"`
	StartMS float64 `json:"start_ms"`
	EndMS   float64 `json:"end_ms"`
	Attempt int     `json:"attempt,omitempty"`
}
type Attempt struct {
	Route           transportdiag.Route `json:"route"`
	Terminal        string              `json:"terminal,omitempty"`
	CleanupCanceled bool                `json:"cleanup_canceled,omitempty"`
	Kind            string              `json:"kind"`
	Parent          int                 `json:"parent,omitempty"`
	Number          int                 `json:"number"`
	AccountID       int64               `json:"account_id"`
	ProxyID         int64               `json:"proxy_id,omitempty"`
	StartMS         float64             `json:"start_ms"`
	EndMS           *float64            `json:"end_ms"`
	Status          int                 `json:"status"`
	Error           string              `json:"error,omitempty"`
	TLSVersion      string              `json:"tls_version,omitempty"`
	Reused          *bool               `json:"reused,omitempty"`
	RequestBytes    int64               `json:"request_bytes"`
	ResponseBytes   int64               `json:"response_bytes"`
	BodyEOF         bool                `json:"body_eof,omitempty"`
	Events          map[string]float64  `json:"events,omitempty"`
}
type Snapshot struct {
	IdentitySource    string             `json:"identity_source,omitempty"`
	AuthRejection     string             `json:"auth_rejection,omitempty"`
	Routes            []RouteObservation `json:"routes,omitempty"`
	Outcome           string             `json:"outcome,omitempty"`
	ClientDisconnect  bool               `json:"client_disconnect,omitempty"`
	Version           int                `json:"version"`
	TraceID           string             `json:"trace_id,omitempty"`
	StartedAt         time.Time          `json:"started_at,omitzero"`
	TotalMS           float64            `json:"total_ms"`
	Status            int                `json:"status"`
	Canceled          bool               `json:"canceled,omitempty"`
	Truncated         bool               `json:"truncated,omitempty"`
	BodyBytes         int64              `json:"body_bytes,omitempty"`
	BodyExpected      int64              `json:"body_expected,omitempty"`
	BodyComplete      bool               `json:"body_complete,omitempty"`
	BodyReadMS        float64            `json:"body_read_ms,omitempty"`
	DownstreamBytes   int64              `json:"downstream_bytes"`
	DownstreamWriteMS float64            `json:"downstream_write_ms,omitempty"`
	DownstreamError   bool               `json:"downstream_error,omitempty"`
	TTFTMode          string             `json:"ttft_mode,omitempty"`
	Terminal          string             `json:"terminal,omitempty"`
	TerminalFlushed   string             `json:"terminal_flushed,omitempty"`
	Events            map[string]float64 `json:"events,omitempty"`
	Spans             []Span             `json:"spans,omitempty"`
	Attempts          []Attempt          `json:"attempts,omitempty"`
}
type Collector struct {
	mu        sync.Mutex
	start     time.Time
	data      Snapshot
	finished  bool
	callbacks []func(Snapshot)
}

func New(start time.Time, expected int64) *Collector {
	return &Collector{start: start, data: Snapshot{Version: 1, TraceID: uuid.NewString(), StartedAt: start, BodyExpected: expected, Events: map[string]float64{}, Spans: []Span{}, Attempts: []Attempt{}}}
}
func With(ctx context.Context, c *Collector) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, key{}, c)
}
func From(ctx context.Context) *Collector {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(key{}).(*Collector)
	return c
}
func (c *Collector) offset(t time.Time) float64 {
	return float64(t.Sub(c.start)) / float64(time.Millisecond)
}
func (c *Collector) event(name string, t time.Time) {
	if _, ok := c.data.Events[name]; !ok {
		c.data.Events[name] = c.offset(t)
	}
}
func Mark(ctx context.Context, name string) {
	c := From(ctx)
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.finished {
		c.event(name, time.Now())
	}
}
func Observe(ctx context.Context, name string) func() {
	c := From(ctx)
	if c == nil {
		return func() {}
	}
	start := time.Now()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.finished {
				return
			}
			if len(c.data.Spans) >= 256 {
				c.data.Truncated = true
				return
			}
			c.data.Spans = append(c.data.Spans, Span{Name: name, StartMS: c.offset(start), EndMS: c.offset(time.Now())})
		})
	}
}
func Output(ctx context.Context, semantic, visible bool, terminal string) {
	c := From(ctx)
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return
	}
	now := time.Now()
	if tr, ok := ctx.Value(attemptKey{}).(*Trace); ok && tr.c == c {
		for index := tr.index; index >= 0; {
			a := &c.data.Attempts[index]
			if semantic {
				if _, exists := a.Events["first_semantic"]; !exists {
					a.Events["first_semantic"] = c.offset(now)
				}
			}
			if visible {
				if _, exists := a.Events["first_visible"]; !exists {
					a.Events["first_visible"] = c.offset(now)
				}
			}
			if terminal != "" {
				a.Events["terminal"] = c.offset(now)
				a.Terminal = terminal
			}
			index = a.Parent - 1
		}
	}
	if semantic {
		c.event("first_semantic", now)
	}
	if visible {
		c.event("first_visible", now)
	}
	if terminal != "" {
		c.data.Terminal = terminal
		c.event("terminal", now)
	}
}
func Mode(ctx context.Context, mode string) {
	c := From(ctx)
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.finished {
		c.data.TTFTMode = mode
	}
}
func (c *Collector) snapshot() Snapshot {
	d := c.data
	d.Routes = append([]RouteObservation(nil), d.Routes...)
	d.Events = cloneEvents(d.Events)
	d.Spans = append([]Span{}, d.Spans...)
	d.Attempts = append([]Attempt{}, d.Attempts...)
	for i := range d.Attempts {
		d.Attempts[i].Events = cloneEvents(d.Attempts[i].Events)
	}
	return d
}
func cloneEvents(src map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// WhenFinished works in either order: the billing worker can bind a persisted
// usage record before or after the HTTP middleware has completed.
func (c *Collector) WhenFinished(fn func(Snapshot)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.finished {
		if len(c.callbacks) < 8 {
			c.callbacks = append(c.callbacks, fn)
		} else {
			c.data.Truncated = true
		}
		c.mu.Unlock()
		return
	}
	d := c.snapshot()
	c.mu.Unlock()
	fn(d)
}
func (c *Collector) Finish(status int, canceled bool) {
	c.mu.Lock()
	if c.finished {
		c.mu.Unlock()
		return
	}
	c.finished = true
	c.data.TotalMS = c.offset(time.Now())
	c.data.Status = status
	c.data.Canceled = canceled
	callbacks := c.callbacks
	c.callbacks = nil
	d := c.snapshot()
	c.mu.Unlock()
	for _, fn := range callbacks {
		fn(d)
	}
}

func Outcome(ctx context.Context, result string, disconnected bool) {
	c := From(ctx)
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.finished {
		c.data.Outcome = result
		c.data.ClientDisconnect = disconnected
	}
}

// CurrentProgress returns the latest downstream bytes written and whether any
// upstream attempt recorded request_written, without finalizing the collector.
func (c *Collector) CurrentProgress() (downstreamBytes int64, requestWritten bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	downstreamBytes = c.data.DownstreamBytes
	for i := len(c.data.Attempts) - 1; i >= 0; i-- {
		if _, ok := c.data.Attempts[i].Events["request_written"]; ok {
			requestWritten = true
			break
		}
		if c.data.Attempts[i].Status > 0 {
			requestWritten = true
			break
		}
	}
	return downstreamBytes, requestWritten
}

// ElapsedMs returns the elapsed milliseconds since the collector started.
func (c *Collector) ElapsedMs() int64 {
	if c == nil {
		return 0
	}
	ms := time.Since(c.start).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

// CurrentTransportError returns the latest non-cleanup transport error recorded
// across upstream attempts, without finalizing the collector.
func (c *Collector) CurrentTransportError() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.data.Attempts) - 1; i >= 0; i-- {
		a := c.data.Attempts[i]
		if a.CleanupCanceled {
			continue
		}
		if a.Error != "" {
			return a.Error
		}
	}
	return ""
}

// LastAttemptUpstreamLatencyMs returns the header-wait (or attempt duration) in
// milliseconds from the latest upstream attempt, if recorded.
func (c *Collector) LastAttemptUpstreamLatencyMs() (int64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.data.Attempts) - 1; i >= 0; i-- {
		a := c.data.Attempts[i]
		if hdr, ok := a.Events["response_headers"]; ok && hdr >= a.StartMS {
			return int64(hdr - a.StartMS), true
		}
		if a.EndMS != nil && *a.EndMS >= a.StartMS {
			return int64(*a.EndMS - a.StartMS), true
		}
	}
	return 0, false
}
