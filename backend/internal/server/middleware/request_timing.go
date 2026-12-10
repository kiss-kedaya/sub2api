package middleware

import (
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// ConnectionTraceRecorder persists metadata independently of billing.
type ConnectionTraceRecorder interface {
	RecordConnectionTrace(service.ConnectionTrace)
}

// RequestTiming runs before authentication and body pre-read. WebSocket turns
// have a different lifetime and must not be labelled as an HTTP request trace.
func RequestTiming(recorders ...ConnectionTraceRecorder) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := strings.TrimRight(c.Request.URL.Path, "/")
		geminiPath, geminiStream := geminiGenerationTracePath(c.FullPath(), c.Param("modelAction"))
		if c.Request.Method != http.MethodPost || (geminiPath == "" && !strings.HasSuffix(path, "/responses") && !strings.HasSuffix(path, "/responses/compact") && !strings.HasSuffix(path, "/messages") && !strings.HasSuffix(path, "/chat/completions")) {
			c.Next()
			return
		}
		collector := requesttiming.New(time.Now(), c.Request.ContentLength)
		reqCtx := requesttiming.With(c.Request.Context(), collector)
		reqCtx = zerooutputdiag.WithCapture(reqCtx, zerooutputdiag.NewCapture())
		c.Request = c.Request.WithContext(reqCtx)
		c.Request.Body = collector.WrapBody(c.Request.Body)
		writer := &timingWriter{
			ResponseWriter: c.Writer,
			collector:      collector,
			skipOutcome:    geminiPath != "" || len(recorders) == 0 || recorders[0] == nil,
		}
		c.Writer = writer
		if !writer.skipOutcome {
			service.SetStreamOutcomeReporter(c, writer)
		}
		finish := func() {
			service.ClearStreamOutcomeReporter(c)
			writer.mu.Lock()
			if writer.directOutcome.Load() {
				if terminal := writer.directTerminal; terminal != "" {
					requesttiming.Output(c.Request.Context(), false, false, terminal)
					if writer.flushed && writer.flushAt == writer.writes.Load() {
						requesttiming.TerminalFlushed(c.Request.Context(), terminal)
					}
				}
			} else if writer.outcome != nil {
				terminal := writer.outcome.Finish()
				requesttiming.Output(c.Request.Context(), false, false, terminal)
				if writer.flushed && writer.flushAt == writer.writes.Load() {
					requesttiming.TerminalFlushed(c.Request.Context(), terminal)
				}
			}
			writer.mu.Unlock()
			// Copy bounded metadata even before authentication. Never retain headers,
			// bodies, credential values or gin.Context in the async writer.
			key, authenticated := GetAPIKeyFromContext(c)
			if len(recorders) > 0 && recorders[0] != nil && (geminiPath == "" || authenticated) {
				requestID, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
				clientID, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
				accountID, _ := c.Request.Context().Value(ctxkey.AccountID).(int64)
				record := service.ConnectionTrace{RequestID: requestID, ClientRequestID: clientID, AccountID: accountID, Model: connectionMetadata(c.GetString("ops_model"), 256), Path: service.ConnectionPath(path), ClientIP: connectionMetadata(SecurityClientIP(c), 64), UserAgent: connectionMetadata(c.GetHeader("User-Agent"), 512), Stream: geminiStream || c.GetBool("ops_stream")}
				if geminiPath != "" {
					record.Path = geminiPath
				}

				record.Source = "application"
				record.Host = connectionMetadata(c.Request.Host, 255)
				record.Method = connectionMetadata(c.Request.Method, 16)
				record.HTTPVersion = connectionMetadata(c.Request.Proto, 16)
				record.Scheme = "http"
				if c.Request.TLS != nil {
					record.Scheme = "https"
					record.TLSVersion = tls.VersionName(c.Request.TLS.Version)
				}
				if host, _, err := net.SplitHostPort(c.Request.RemoteAddr); err == nil {
					if peer := net.ParseIP(host); peer != nil && peer.IsLoopback() {
						if proto := c.GetHeader("X-Forwarded-Proto"); proto == "https" || proto == "http" {
							record.Scheme = proto
						}
						if record.TLSVersion == "" {
							if v := strings.TrimSpace(c.GetHeader("X-Forwarded-TLS-Version")); v != "" {
								record.TLSVersion = connectionMetadata(v, 32)
							} else if v := strings.TrimSpace(c.GetHeader("X-SSL-Protocol")); v != "" {
								record.TLSVersion = connectionMetadata(v, 32)
							}
						}
					}
				}
				// Diagnostic attribution is independent of authentication. The
				// fallback is populated only by a successful trusted key lookup.
				identitySource := ""
				if authenticated {
					identitySource = "authenticated"
				} else {
					key, _ = GetOpsFallbackAPIKey(c)
					if key != nil {
						identitySource = "recognized_credential"
					}
				}
				if key != nil {
					record.UserID = key.UserID
					if record.UserID == 0 && key.User != nil {
						record.UserID = key.User.ID
					}
					record.APIKeyID = key.ID
					if key.GroupID != nil {
						record.GroupID = *key.GroupID
					}
				}
				rejection := ""
				if reason, ok := GetIngressRejectReason(c); ok {
					switch reason {
					case IngressRejectUserInactive:
						rejection = "USER_INACTIVE"
					case IngressRejectAPIKeyDisabled:
						rejection = "API_KEY_DISABLED"
					case IngressRejectAPIKeyRequired:
						rejection = "API_KEY_REQUIRED"
					case IngressRejectInvalidAPIKey:
						rejection = "INVALID_API_KEY"
					case IngressRejectInvalidAuthRateLimited:
						rejection = "INVALID_AUTH_RATE_LIMITED"
					}
				}
				collector.WhenFinished(func(detail requesttiming.Snapshot) {
					record.TraceID = detail.TraceID
					record.StartedAt = detail.StartedAt
					detail.IdentitySource = identitySource
					detail.AuthRejection = rejection
					record.Detail = detail
					service.PopulateConnectionTraceFromDetail(&record)
					recorders[0].RecordConnectionTrace(record)
				})
			}
			collector.Finish(writer.Status(), c.Request.Context().Err() != nil)
		}
		defer func() {
			panicked := recover()
			if panicked != nil {
				requesttiming.Outcome(c.Request.Context(), "failed", false)
				defer func() { panic(panicked) }()
				if c.GetBool(recoveryActiveKey) {
					c.Set(timingRecoveryFinishKey, finish)
					return
				}
			}
			finish()
		}()
		c.Next()
	}
}

// geminiGenerationTracePath keeps the matched route and action, with the model
// and query values omitted from the recorded path.
func geminiGenerationTracePath(route, modelAction string) (string, bool) {
	switch route {
	case "/v1beta/models/*modelAction", "/antigravity/v1beta/models/*modelAction":
	default:
		return "", false
	}
	modelAction = strings.TrimSpace(strings.TrimPrefix(modelAction, "/"))
	model, action, ok := strings.Cut(modelAction, ":")
	if !ok {
		model, action, ok = strings.Cut(modelAction, "/")
	}
	if !ok || model == "" || strings.ContainsAny(model, ":/") {
		return "", false
	}
	switch action {
	case "generateContent", "streamGenerateContent":
		return strings.TrimSuffix(route, "/*modelAction") + "/:model:" + action, action == "streamGenerateContent"
	default:
		return "", false
	}
}

type timingWriter struct {
	skipOutcome    bool
	directOutcome  atomic.Bool
	directTextSeen atomic.Bool
	directTerminal string
	mu             sync.Mutex
	writes         atomic.Int64
	flushAt        int64
	gin.ResponseWriter
	collector   *requesttiming.Collector
	textFlushed bool
	outcome     *requestcapture.OutcomeObserver
	flushed     bool
}

// EnableDirectStreamOutcome opts a streaming handler that already parses SSE
// frames into direct TTFT/terminal reporting, bypassing the per-byte
// OutcomeObserver on Write/WriteString.
func (w *timingWriter) EnableDirectStreamOutcome() bool {
	if w == nil || w.skipOutcome {
		return false
	}
	w.mu.Lock()
	w.directOutcome.Store(true)
	w.outcome = nil
	w.mu.Unlock()
	return true
}

// DisableDirectStreamOutcome restores OutcomeObserver parsing when a streaming
// attempt exits before committing stream output (for example, pre-output
// failover or an early JSON error response).
func (w *timingWriter) DisableDirectStreamOutcome() {
	if w == nil || w.skipOutcome {
		return
	}
	w.mu.Lock()
	if w.directTerminal == "" {
		w.directOutcome.Store(false)
		w.directTextSeen.Store(false)
	}
	w.mu.Unlock()
}

// MarkStreamTextDelta records that a complete nonempty Responses text delta
// frame has been produced so the next successful Flush records
// first_output_flush.
func (w *timingWriter) MarkStreamTextDelta() {
	if w == nil || !w.directOutcome.Load() {
		return
	}
	w.directTextSeen.Store(true)
}

// ReportStreamTerminal records the terminal outcome reported directly by the
// streaming handler.
func (w *timingWriter) ReportStreamTerminal(terminal string) {
	if w == nil || !w.directOutcome.Load() || terminal == "" {
		return
	}
	w.mu.Lock()
	w.directTerminal = terminal
	w.mu.Unlock()
}

func (w *timingWriter) Write(p []byte) (int, error) {
	start := time.Now()
	n, err := w.ResponseWriter.Write(p)
	w.collector.Written(start, n, err, false)
	if n <= 0 {
		return n, err
	}
	if w.directOutcome.Load() {
		w.writes.Add(1)
		return n, err
	}
	if w.skipOutcome {
		return n, err
	}
	w.mu.Lock()
	w.writes.Add(1)
	if w.outcome == nil {
		w.outcome = requestcapture.NewOutcomeObserver(w.Header().Get("Content-Type"))
	}
	w.outcome.Write(p[:n])
	w.mu.Unlock()
	return n, err
}
func (w *timingWriter) WriteString(s string) (int, error) {
	start := time.Now()
	n, err := w.ResponseWriter.WriteString(s)
	w.collector.Written(start, n, err, false)
	if n <= 0 {
		return n, err
	}
	if w.directOutcome.Load() {
		w.writes.Add(1)
		return n, err
	}
	if w.skipOutcome {
		return n, err
	}
	w.mu.Lock()
	w.writes.Add(1)
	if w.outcome == nil {
		w.outcome = requestcapture.NewOutcomeObserver(w.Header().Get("Content-Type"))
	}
	w.outcome.WriteString(s[:n])
	w.mu.Unlock()
	return n, err
}
func (w *timingWriter) Flush() { _ = w.FlushError() }
func (w *timingWriter) FlushError() error {
	start := time.Now()
	writes := w.writes.Load()
	w.mu.Lock()
	hasText := !w.textFlushed && ((w.outcome != nil && w.outcome.TextDeltaSeen()) || w.directTextSeen.Load())
	w.mu.Unlock()

	err := http.NewResponseController(w.ResponseWriter).Flush()
	flushedAt := time.Now()
	w.collector.Written(start, 0, err, err == nil)
	if err == nil {
		w.mu.Lock()
		w.flushed = true
		w.flushAt = writes
		if hasText && !w.textFlushed {
			w.collector.ResponseTextFlushed(flushedAt)
			w.textFlushed = true
		}
		w.mu.Unlock()
	}
	return err
}
func (w *timingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Bound untrusted display metadata by bytes without producing invalid UTF-8.
func connectionMetadata(value string, limit int) string {
	value = strings.ToValidUTF8(value, "")
	if len(value) > limit {
		value = strings.ToValidUTF8(value[:limit], "")
	}
	return value
}

const timingRecoveryFinishKey = "sub2api.request_timing.recovery_finish"

func finishTimingAfterRecovery(c *gin.Context) {
	if value, ok := c.Get(timingRecoveryFinishKey); ok {
		if finish, ok := value.(func()); ok {
			finish()
		}
		c.Set(timingRecoveryFinishKey, nil)
	}
}
