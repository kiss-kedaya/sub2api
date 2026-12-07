package service

import (
	"bufio"
	"io"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// sseActivityReader updates lastReadAt whenever bytes arrive from the upstream
// body, before any frame-buffering wrapper can hold partial SSE frames.
type sseActivityReader struct {
	r          io.Reader
	lastReadAt *int64
}

func (a *sseActivityReader) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 && a.lastReadAt != nil {
		atomic.StoreInt64(a.lastReadAt, time.Now().UnixNano())
	}
	return n, err
}

const sseScannerBuf64KSize = 64 * 1024

// Bound scanner growth without rejecting normal base64 image events. All SSE
// routes can carry media, including passthrough and client-tool restoration.
const sseScannerTokenMax = 16 * 1024 * 1024

// openAIImagesSSELineMaxBytes bounds single-line SSE reads for OpenAI image
// streams (32 MiB accommodates multi-image base64 JSON frames while preventing OOM).
const openAIImagesSSELineMaxBytes = 32 * 1024 * 1024

// OpenAI /v1/responses 首包之后允许大于 8MiB 的图片 delta，但不能跟 500MiB max_line_size 扩。
const sseScannerTokenMaxOpenAI = sseScannerTokenMax

// readSSELineLimited reads a single '\n'-terminated SSE line up to maxBytes.
// Unlike bufio.Reader.ReadString/ReadBytes, it loops ReadSlice('\n') and fails
// immediately with bufio.ErrTooLong once accumulated bytes exceed maxBytes.
func readSSELineLimited(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	if reader == nil {
		return nil, io.EOF
	}
	if maxBytes <= 0 {
		maxBytes = sseScannerTokenMax
	}
	var buf []byte
	for {
		frag, err := reader.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return nil, bufio.ErrTooLong
		}
		if len(frag) > 0 {
			if err != bufio.ErrBufferFull && len(buf) == 0 {
				out := make([]byte, len(frag))
				copy(out, frag)
				return out, err
			}
			buf = append(buf, frag...)
		}
		if err != bufio.ErrBufferFull {
			return buf, err
		}
	}
}

func readSSELineStringLimited(reader *bufio.Reader, maxBytes int) (string, error) {
	line, err := readSSELineLimited(reader, maxBytes)
	if len(line) == 0 {
		return "", err
	}
	// readSSELineLimited always returns a freshly owned slice, so hand it over
	// without a second allocation/copy.
	return unsafe.String(unsafe.SliceData(line), len(line)), err
}

// resolveGeminiSSELineLimit returns the effective single-line byte cap for
// Gemini SSE readers: respects a smaller configured gateway.max_line_size
// while keeping the 16 MiB upper cap (sseScannerTokenMax) against OOM.
func resolveGeminiSSELineLimit(cfg *config.Config) int {
	if cfg != nil && cfg.Gateway.MaxLineSize > 0 && cfg.Gateway.MaxLineSize < sseScannerTokenMax {
		return cfg.Gateway.MaxLineSize
	}
	return sseScannerTokenMax
}

func attachSSEScannerBuffer(scanner *bufio.Scanner, scratch []byte, maxToken int) {
	attachSSEScannerBufferCapped(scanner, scratch, maxToken, sseScannerTokenMax)
}

func attachSSEScannerBufferCapped(scanner *bufio.Scanner, scratch []byte, maxToken, capBytes int) {
	if scanner == nil {
		return
	}
	if capBytes <= 0 {
		capBytes = sseScannerTokenMax
	}
	if maxToken <= 0 || maxToken > capBytes {
		maxToken = capBytes
	}
	if cap(scratch) == 0 {
		initial := 64 * 1024
		if initial > maxToken {
			initial = maxToken
		}
		scratch = make([]byte, 0, initial)
	}
	// Buffer 把 cap(buf) 当初始缓冲长度。cap 大于 maxToken 时，短于 cap 的超长行不会触发 ErrTooLong。
	if cap(scratch) > maxToken {
		scratch = scratch[:0:maxToken]
	} else {
		scratch = scratch[:0]
	}
	scanner.Buffer(scratch, maxToken)
}

type sseScannerBuf64K [sseScannerBuf64KSize]byte

var sseScannerBuf64KPool = sync.Pool{
	New: func() any {
		return new(sseScannerBuf64K)
	},
}

func getSSEScannerBuf64K() *sseScannerBuf64K {
	v := sseScannerBuf64KPool.Get()
	buf, ok := v.(*sseScannerBuf64K)
	if !ok || buf == nil {
		return new(sseScannerBuf64K)
	}
	return buf
}

func putSSEScannerBuf64K(buf *sseScannerBuf64K) {
	if buf == nil {
		return
	}
	sseScannerBuf64KPool.Put(buf)
}
