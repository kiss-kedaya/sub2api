package service

import (
	"bufio"
	"io"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
)

// sseActivityReader updates lastReadAt whenever bytes arrive from the upstream
// body, before any frame-buffering wrapper can hold partial SSE frames.
type sseActivityReader struct {
	r          io.Reader
	lastReadAt *int64
}

func (a *sseActivityReader) Read(p []byte) (int, error) {
	return (&streamengine.ActivityReader{R: a.r, LastReadAt: a.lastReadAt}).Read(p)
}

const (
	sseScannerBuf64KSize = streamengine.ScannerBuf64KSize
	sseScannerTokenMax   = streamengine.ScannerTokenMax

	// openAIImagesSSELineMaxBytes bounds single-line SSE reads for OpenAI image
	// streams (32 MiB accommodates multi-image base64 JSON frames while preventing OOM).
	openAIImagesSSELineMaxBytes = 32 * 1024 * 1024

	// OpenAI /v1/responses 首包之后允许大于 8MiB 的图片 delta，但不能跟 500MiB max_line_size 扩。
	sseScannerTokenMaxOpenAI = sseScannerTokenMax
)

func readSSELineLimited(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	return streamengine.ReadLineLimited(reader, maxBytes)
}

func readSSELineStringLimited(reader *bufio.Reader, maxBytes int) (string, error) {
	return streamengine.ReadLineStringLimited(reader, maxBytes)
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
	streamengine.AttachScannerBuffer(scanner, scratch, maxToken)
}

func attachSSEScannerBufferCapped(scanner *bufio.Scanner, scratch []byte, maxToken, capBytes int) {
	streamengine.AttachScannerBufferCapped(scanner, scratch, maxToken, capBytes)
}

type sseScannerBuf64K = streamengine.ScannerBuf64K

func getSSEScannerBuf64K() *sseScannerBuf64K {
	return streamengine.GetScannerBuf64K()
}

func putSSEScannerBuf64K(buf *sseScannerBuf64K) {
	streamengine.PutScannerBuf64K(buf)
}
