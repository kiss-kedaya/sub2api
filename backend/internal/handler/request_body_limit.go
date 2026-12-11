package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// handleRequestBodyReadError handles cancellation and temporary capacity errors
// before callers classify malformed or oversized request bodies.
//
// A read deadline on HTTP/1 also cancels the request context, so a body read
// timeout is left to requestBodyReadFailure (408) instead of being reported as
// a client that went away (499).
func handleRequestBodyReadError(c *gin.Context, reqLog *zap.Logger, err error) bool {
	if err != nil && !pkghttputil.IsRequestBodyReadTimeout(err) && failoverClientGone(c) {
		logRequestBodyReadFailure(reqLog, pkghttputil.DescribeRequestBodyReadFailure(c.Request, err))
		c.Abort()
		return true
	}
	return middleware2.RejectRequestBodyMemoryOverload(c, err)
}

func extractMaxBytesError(err error) (*http.MaxBytesError, bool) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return maxErr, true
	}
	return nil, false
}

func formatBodyLimit(limit int64) string {
	const mb = 1024 * 1024
	if limit >= mb {
		return fmt.Sprintf("%dMB", limit/mb)
	}
	return fmt.Sprintf("%dB", limit)
}

func buildBodyTooLargeMessage(limit int64) string {
	return fmt.Sprintf("Request body too large, limit is %s", formatBodyLimit(limit))
}

// deepSeekChatBodyLimit is the default maximum chat-style request body accepted
// for DeepSeek when gateway.deepseek_chat_max_body_size is not explicitly set.
// Raised from 48MB to 128MB so long-context DeepSeek coding sessions (50-75MB+)
// are no longer rejected locally; operators can override via
// GATEWAY_DEEPSEEK_CHAT_MAX_BODY_SIZE (0 disables the DeepSeek-specific cap).
// Tool routes such as OCR keep their own limits.
//
// Route middleware has already read the body by the time a handler runs, so
// this does not save the upload; it keeps the request from being forwarded and
// held while the provider works on it. It is a variable only so tests can
// shrink it.
var deepSeekChatBodyLimit int64 = 128 << 20

func deepSeekChatBodyLimitForConfig(cfg *config.Config) int64 {
	if cfg == nil {
		return deepSeekChatBodyLimit
	}
	limit := cfg.Gateway.DeepSeekChatMaxBodySize
	if limit <= 0 {
		// Loaded configs have MaxBodySize > 0, so explicit 0 disables the
		// DeepSeek-specific cap in favor of gateway.max_body_size. Bare zero-value
		// &config.Config{} test fixtures leave both 0 and keep the default cap.
		if cfg.Gateway.MaxBodySize > 0 {
			return 0
		}
		return deepSeekChatBodyLimit
	}
	if cfg.Gateway.MaxBodySize > 0 && limit > cfg.Gateway.MaxBodySize {
		return cfg.Gateway.MaxBodySize
	}
	return limit
}

func deepSeekEntryGroup(apiKey *service.APIKey) bool {
	return apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformDeepseek
}

// deepSeekChatBodyTooLargeWithLimit reports whether a chat-style request must
// be rejected before it is forwarded under the given DeepSeek cap. Call it once
// with the declared Content-Length and an empty model (nothing has been read
// yet; only a DeepSeek entry group can decide), and again with the real size
// and the requested model, which also catches smart-route keys whose entry
// group is another platform.
func deepSeekChatBodyTooLargeWithLimit(apiKey *service.APIKey, model string, size, limit int64) bool {
	if limit <= 0 || size <= limit {
		return false
	}
	return deepSeekEntryGroup(apiKey) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "deepseek")
}

func deepSeekChatBodyTooLarge(apiKey *service.APIKey, model string, size int64) bool {
	return deepSeekChatBodyTooLargeWithLimit(apiKey, model, size, deepSeekChatBodyLimit)
}

func readLenientJSONRequestBodyWithPrealloc(req *http.Request, cfg *config.Config) ([]byte, error) {
	return pkghttputil.ReadLenientJSONRequestBodyWithPrealloc(req, gatewayMaxBodySize(cfg))
}

func gatewayMaxBodySize(cfg *config.Config) int64 {
	if cfg == nil {
		return 0
	}
	return cfg.Gateway.MaxBodySize
}
