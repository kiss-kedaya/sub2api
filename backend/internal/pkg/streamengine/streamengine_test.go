package streamengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type panicAfterReader struct {
	prefix *strings.Reader
}

func (r *panicAfterReader) Read(p []byte) (int, error) {
	if r.prefix != nil && r.prefix.Len() > 0 {
		return r.prefix.Read(p)
	}
	panic("boom from upstream reader")
}

type blockingReader struct {
	release chan struct{}
	once    sync.Once
}

func (b *blockingReader) Read([]byte) (int, error) {
	<-b.release
	return 0, io.EOF
}

func (b *blockingReader) Close() error {
	b.once.Do(func() { close(b.release) })
	return nil
}

type errAfterReader struct {
	prefix *strings.Reader
	err    error
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if r.prefix != nil && r.prefix.Len() > 0 {
		return r.prefix.Read(p)
	}
	return 0, r.err
}

type failOnWriteWriter struct {
	buf      bytes.Buffer
	writes   int
	failCall int
	failErr  error
}

func (w *failOnWriteWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failCall {
		return 0, w.failErr
	}
	return w.buf.Write(p)
}

func TestResolveTimeoutsAndPersistentExemption(t *testing.T) {
	require.Equal(t, 180*time.Second, ResolveDataIntervalTimeout(180, false))
	require.Equal(t, time.Duration(0), ResolveDataIntervalTimeout(180, true), "persistent mode must exempt StreamDataIntervalTimeout")
	require.Equal(t, time.Duration(0), ResolveDataIntervalTimeout(0, false))
	require.Equal(t, time.Duration(0), ResolveDataIntervalTimeout(-5, false))

	require.Equal(t, 15*time.Second, ResolveKeepaliveInterval(15))
	require.Equal(t, time.Duration(0), ResolveKeepaliveInterval(0))
	require.Equal(t, time.Duration(0), ResolveKeepaliveInterval(-1))

	require.Equal(t, 1024, ResolveMaxLineSize(1024, 500))
	require.Equal(t, 500, ResolveMaxLineSize(0, 500))
}

func TestPoolsAndLineRingWrapAndCap(t *testing.T) {
	buf := GetScannerBuf64K()
	require.NotNil(t, buf)
	require.Equal(t, ScannerBuf64KSize, len(buf[:]))
	PutScannerBuf64K(buf)
	PutScannerBuf64K(nil)

	bw := GetBufWriter4K(&bytes.Buffer{})
	require.NotNil(t, bw)
	PutBufWriter4K(bw)
	PutBufWriter4K(nil)

	r := &LineRing{LargeBuf: make([]byte, 0, LargeLinePoolCap+4096)}
	PutLineRing(r)
	require.Nil(t, r.LargeBuf)

	rSmall := &LineRing{LargeBuf: make([]byte, 32, 8192)}
	PutLineRing(rSmall)
	require.Equal(t, 0, len(rSmall.LargeBuf))
	require.Equal(t, 8192, cap(rSmall.LargeBuf))
	PutLineRing(nil)

	// Exercise ring wrap-around + canonical short-circuit + needAck LargeBuf path.
	ring := GetLineRing()
	defer PutLineRing(ring)
	var writePos uint64
	var consumed atomic.Uint64

	canon, pos := ring.CopyLine([]byte("event: content_block_delta"), false, &writePos, &consumed, CanonicalAnthropicEventLineBytes)
	require.Equal(t, "event: content_block_delta", string(canon))
	require.Equal(t, uint64(0), pos)

	canonOAI, posOAI := ring.CopyLine([]byte("event: response.output_text.delta"), false, &writePos, &consumed, CanonicalOpenAIEventLineBytes)
	require.Equal(t, "event: response.output_text.delta", string(canonOAI))
	require.Equal(t, uint64(0), posOAI)

	chunk := bytes.Repeat([]byte("a"), 1024)
	for i := 0; i < 100; i++ {
		out, endPos := ring.CopyLine(chunk, false, &writePos, &consumed, nil)
		require.Equal(t, chunk, out)
		require.NotZero(t, endPos)
		consumed.Store(endPos)
	}

	ackOut, ackPos := ring.CopyLine([]byte("large-ack-line"), true, &writePos, &consumed, nil)
	require.Equal(t, "large-ack-line", string(ackOut))
	require.Equal(t, uint64(0), ackPos)
}

func TestReadLineLimitedAndAttachScannerBuffer(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader("hello\nworld"), 16)
	line, err := ReadLineStringLimited(br, 64)
	require.NoError(t, err)
	require.Equal(t, "hello\n", line)

	br2 := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 100)+"\n"), 16)
	_, err = ReadLineLimited(br2, 32)
	require.ErrorIs(t, err, bufio.ErrTooLong)

	scanner := bufio.NewScanner(strings.NewReader(strings.Repeat("y", 100) + "\n"))
	scratch := GetScannerBuf64K()
	defer PutScannerBuf64K(scratch)
	AttachScannerBuffer(scanner, scratch[:], 32)
	require.False(t, scanner.Scan())
	require.ErrorIs(t, scanner.Err(), bufio.ErrTooLong)
}

func TestLinePumpPanicRecoveryAndSentinelWrapping(t *testing.T) {
	wrappedSentinel := errors.Join(errors.New("custom subsystem panic"), ErrStreamPanic)
	panicked := atomic.Bool{}

	scanner := bufio.NewScanner(&panicAfterReader{prefix: strings.NewReader("data: first\n")})
	pump := StartLinePump(LinePumpConfig{
		Source:     scanner,
		PanicError: wrappedSentinel,
		OnPanic: func(recovered any) {
			panicked.Store(recovered == "boom from upstream reader")
		},
	})
	defer pump.Stop()

	ev1, ok := <-pump.Events()
	require.True(t, ok)
	require.NoError(t, ev1.Err)
	require.Equal(t, "data: first", string(ev1.Line))
	pump.Release(ev1)

	ev2, ok := <-pump.Events()
	require.True(t, ok)
	require.ErrorIs(t, ev2.Err, ErrStreamPanic)
	require.ErrorIs(t, ev2.Err, wrappedSentinel)
	require.True(t, panicked.Load())

	_, ok = <-pump.Events()
	require.False(t, ok)
}

func TestLinePumpConcurrentAckAndRace(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 64; i++ {
		_, _ = sb.WriteString("event: response.output_text.delta\n")
		_, _ = sb.WriteString("data: ")
		_, _ = sb.WriteString(strings.Repeat("z", 200))
		_, _ = sb.WriteString("\n\n")
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scanBuf := GetScannerBuf64K()
			scanner := bufio.NewScanner(strings.NewReader(sb.String()))
			AttachScannerBuffer(scanner, scanBuf[:], 1024*1024)
			pump := StartLinePump(LinePumpConfig{
				Source:        scanner,
				ScannerBuf:    scanBuf,
				CanonicalLine: CanonicalOpenAIEventLineBytes,
				NeedAck:       func(raw []byte) bool { return len(raw) > 100 },
				AckErrors:     true,
			})
			defer pump.Stop()

			count := 0
			for ev := range pump.Events() {
				require.NoError(t, ev.Err)
				count++
				pump.Release(ev)
			}
			require.Equal(t, 64*3, count)
		}()
	}
	wg.Wait()
}

func TestPullPumpTimeoutAndPanic(t *testing.T) {
	t.Run("idle timeout", func(t *testing.T) {
		body := &blockingReader{release: make(chan struct{})}
		scanner := bufio.NewScanner(body)
		pump := StartPullPump(LinePumpConfig{
			Source: scanner,
			Closer: body,
		}, 25*time.Millisecond)
		defer pump.Stop()

		_, err := pump.Next()
		require.ErrorIs(t, err, ErrStreamIntervalTimeout)
	})

	t.Run("panic recovery", func(t *testing.T) {
		scanner := bufio.NewScanner(&panicAfterReader{})
		pump := StartPullPump(LinePumpConfig{
			Source: scanner,
		}, time.Second)
		defer pump.Stop()

		_, err := pump.Next()
		require.ErrorIs(t, err, ErrStreamPanic)
	})
}

func TestRunLoopWatchdogKeepaliveAndClientCancel(t *testing.T) {
	t.Run("keepalive and interval timeout", func(t *testing.T) {
		body := &blockingReader{release: make(chan struct{})}
		scanner := bufio.NewScanner(body)
		pump := StartLinePump(LinePumpConfig{Source: scanner, Closer: body})
		defer pump.Stop()

		watchdog := NewIntervalTicker(40 * time.Millisecond)
		defer watchdog.Stop()
		keepalive := NewKeepaliveTimer(15 * time.Millisecond)
		defer keepalive.Stop()

		keepalives := 0
		timedOut := false
		lastWrite := time.Now()

		RunLoop(LoopConfig{
			Pump:      pump,
			Interval:  watchdog,
			Keepalive: keepalive,
			OnKeepalive: func() {
				if keepalive.Ready(lastWrite) {
					keepalives++
					lastWrite = time.Now()
					keepalive.ResetInterval()
				}
			},
			OnTimeout: func() bool {
				timedOut = true
				return true
			},
		})
		require.True(t, timedOut)
		require.GreaterOrEqual(t, keepalives, 1)
	})

	t.Run("client cancel stops loop", func(t *testing.T) {
		body := &blockingReader{release: make(chan struct{})}
		scanner := bufio.NewScanner(body)
		pump := StartLinePump(LinePumpConfig{Source: scanner, Closer: body})
		defer pump.Stop()

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(15 * time.Millisecond)
			cancel()
		}()

		canceled := false
		RunLoop(LoopConfig{
			Pump:           pump,
			ClientCancelCh: ctx.Done(),
			OnClientCancel: func() bool {
				canceled = true
				return true
			},
		})
		require.True(t, canceled)
	})

	t.Run("one-shot interval timer rearms across queued skip and non-stopping timeout", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		defer func() { _ = pr.Close() }()

		scanner := bufio.NewScanner(pr)
		pump := StartLinePump(LinePumpConfig{Source: scanner, Closer: pr, QueueSize: 32})
		defer pump.Stop()

		const totalLines = 12
		go func() {
			for i := 0; i < totalLines; i++ {
				if _, err := io.WriteString(pw, "data: chunk\n"); err != nil {
					return
				}
			}
			// Keep pw open so the stream stalls after queued lines drain.
		}()

		require.Eventually(t, func() bool {
			return pump.QueueLen() >= totalLines
		}, time.Second, 2*time.Millisecond)

		watchdog := NewIntervalTimer(15 * time.Millisecond)
		defer watchdog.Stop()

		linesSeen := 0
		timeoutCalls := 0
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLoop(LoopConfig{
				Pump:                    pump,
				Interval:                watchdog,
				CheckQueueBeforeTimeout: true,
				OnLine: func(ev LineEvent, _ bool) bool {
					linesSeen++
					pump.Release(ev)
					// Pace line consumption so the one-shot timer fires while lines remain queued.
					time.Sleep(4 * time.Millisecond)
					return false
				},
				OnTimeout: func() bool {
					timeoutCalls++
					// First timeout continues (must rearm timer); second timeout stops loop.
					return timeoutCalls >= 2
				},
			})
		}()

		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("RunLoop stalled: one-shot IntervalWatchdog was not rearmed")
		}
		require.Equal(t, totalLines, linesSeen)
		require.Equal(t, 2, timeoutCalls)
	})

	t.Run("AckErrors releases scanner goroutine before OnError", func(t *testing.T) {
		readErr := errors.New("upstream stream reset")
		scanner := bufio.NewScanner(&errAfterReader{
			prefix: strings.NewReader("data: first\n"),
			err:    readErr,
		})
		pump := StartLinePump(LinePumpConfig{
			Source:    scanner,
			AckErrors: true,
		})
		defer pump.Stop()

		var gotErr error
		scanExitedDuringOnError := false
		linesSeen := 0
		RunLoop(LoopConfig{
			Pump: pump,
			OnLine: func(ev LineEvent, _ bool) bool {
				linesSeen++
				pump.Release(ev)
				return false
			},
			OnError: func(err error) {
				gotErr = err
				// Because RunLoop releases ev before invoking OnError, the scanner
				// goroutine must finish without waiting for pump.Stop().
				select {
				case <-pump.scanDone:
					scanExitedDuringOnError = true
				case <-time.After(500 * time.Millisecond):
				}
			},
		})
		require.Equal(t, 1, linesSeen)
		require.ErrorIs(t, gotErr, readErr)
		require.True(t, scanExitedDuringOnError, "scanner goroutine should not remain parked on ack during OnError")
	})
}

func TestFrameBoundaryAndTTFTTracker(t *testing.T) {
	t.Run("discards uncommitted buffer before writing error frame", func(t *testing.T) {
		var buf bytes.Buffer
		fb := NewFrameBoundary(SSEEventBufferCap)
		wrote, err := fb.WriteOrBufferLineWithNewline(&buf, []byte("event: content_block_delta\n"), true)
		require.NoError(t, err)
		require.False(t, wrote)
		require.True(t, fb.HasBuffered())

		wrote, err = fb.WriteOrBufferLineWithNewline(&buf, []byte("data: {\"partial\":\n"), true)
		require.NoError(t, err)
		require.False(t, wrote)
		require.Empty(t, buf.String())

		err = fb.WriteErrorFrame(&buf, nil, "event: error\ndata: {\"type\":\"error\"}\n\n")
		require.NoError(t, err)
		require.Equal(t, "event: error\ndata: {\"type\":\"error\"}\n\n", buf.String())
		require.False(t, fb.HasBuffered())
		require.False(t, fb.InPartialEvent())
	})

	t.Run("closes spilled open event with newline before error frame", func(t *testing.T) {
		rec := httptest.NewRecorder()
		fb := NewFrameBoundary(SSEEventBufferCap)
		require.NoError(t, fb.WriteSingleLine(rec, "event: message_start"))
		require.NoError(t, fb.WriteSingleLine(rec, `data: {"type":"message_start"}`))
		require.True(t, fb.InPartialEvent())

		err := fb.WriteErrorFrame(rec, rec, FormatOpenAIErrorSSE("stream_timeout", "timed out", true))
		require.NoError(t, err)
		require.False(t, fb.InPartialEvent())

		body := rec.Body.String()
		require.True(t, strings.Contains(body, `data: {"type":"message_start"}`+"\n\nevent: error\ndata: "), "error frame must land on a clean \\n\\n boundary: %q", body)
	})

	t.Run("split-write overflow preserves inPartialEvent and bufferedCommitted on write 2 failure", func(t *testing.T) {
		write2Err := errors.New("downstream broken pipe on line 2")
		w := &failOnWriteWriter{failCall: 2, failErr: write2Err}
		fb := NewFrameBoundary(32)

		wrote, bufferedCommitted, err := fb.WriteOrBufferLineWithNewlineDetail(w, []byte("event: delta\n"), true)
		require.NoError(t, err)
		require.False(t, wrote)
		require.False(t, bufferedCommitted)
		require.True(t, fb.HasBuffered())

		// 13 + 25 = 38 > 32 forces the two-write overflow path: write #1 flushes
		// eventBuf cleanly, write #2 fails.
		wrote, bufferedCommitted, err = fb.WriteOrBufferLineWithNewlineDetail(w, []byte("data: 0123456789abcdef01\n"), false)
		require.ErrorIs(t, err, write2Err)
		require.True(t, wrote)
		require.True(t, bufferedCommitted)
		require.False(t, fb.HasBuffered())
		require.True(t, fb.InPartialEvent(), "successful write #1 must mark inPartialEvent even if write #2 fails")
		require.Equal(t, "event: delta\n", w.buf.String())

		// Subsequent error frame or DiscardOrClose must still terminate the open event with '\n'.
		var closeBuf bytes.Buffer
		err = fb.WriteErrorFrame(&closeBuf, nil, "event: error\ndata: {}\n\n")
		require.NoError(t, err)
		require.Equal(t, "\nevent: error\ndata: {}\n\n", closeBuf.String())
		require.False(t, fb.InPartialEvent())

		// Write #1 failure must NOT claim bufferedCommitted or inPartialEvent.
		write1Err := errors.New("downstream broken pipe on line 1")
		wFail1 := &failOnWriteWriter{failCall: 1, failErr: write1Err}
		fb2 := NewFrameBoundary(32)
		_, _, err = fb2.WriteOrBufferLineWithNewlineDetail(wFail1, []byte("event: delta\n"), true)
		require.NoError(t, err)
		wrote, bufferedCommitted, err = fb2.WriteOrBufferLineWithNewlineDetail(wFail1, []byte("data: 0123456789abcdef01\n"), false)
		require.ErrorIs(t, err, write1Err)
		require.True(t, wrote)
		require.False(t, bufferedCommitted)
		require.False(t, fb2.InPartialEvent())
	})

	t.Run("ttft tracker marks only once", func(t *testing.T) {
		start := time.Unix(1000, 0)
		ttft := NewTTFTTracker(start)
		require.False(t, ttft.Recorded())
		require.Nil(t, ttft.MillisecondsPtr())

		require.True(t, ttft.MarkAt(start.Add(42*time.Millisecond)))
		require.False(t, ttft.MarkAt(start.Add(99*time.Millisecond)))
		require.True(t, ttft.Recorded())

		v, ok := ttft.Value()
		require.True(t, ok)
		require.Equal(t, 42, v)
		ptr := ttft.MillisecondsPtr()
		require.NotNil(t, ptr)
		require.Equal(t, 42, *ptr)
	})

	t.Run("headers and line extraction helpers", func(t *testing.T) {
		h := make(http.Header)
		WriteSSEHeaders(h)
		require.Equal(t, "text/event-stream", h.Get("Content-Type"))
		require.Equal(t, "no-cache", h.Get("Cache-Control"))
		require.Equal(t, "keep-alive", h.Get("Connection"))
		require.Equal(t, "no", h.Get("X-Accel-Buffering"))

		d, ok := ExtractSSEDataLine("data: {\"a\":1}")
		require.True(t, ok)
		require.Equal(t, `{"a":1}`, d)
		d2, ok := ExtractSSEDataLine("data:{\"a\":1}")
		require.True(t, ok)
		require.Equal(t, `{"a":1}`, d2)

		ev, ok := ExtractSSEEventLine("event: response.completed ")
		require.True(t, ok)
		require.Equal(t, "response.completed", ev)

		db, ok := ExtractSSEDataLineBytes([]byte("data: [DONE]"))
		require.True(t, ok)
		require.Equal(t, "[DONE]", string(db))

		eb, ok := ExtractSSEEventLineBytes([]byte("event: error "))
		require.True(t, ok)
		require.Equal(t, "error", string(eb))

		anthErr := string(FormatAnthropicErrorSSE("stream_timeout", "idle"))
		require.True(t, strings.HasPrefix(anthErr, "event: error\ndata: "))
		require.True(t, strings.HasSuffix(anthErr, "\n\n"))
		require.Contains(t, anthErr, `"stream_timeout"`)
	})
}
