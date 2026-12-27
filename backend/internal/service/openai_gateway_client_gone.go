package service

import (
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// A client that leaves after its request was dispatched upstream leaves no usage
// report behind, because the response was never read (the upstream is canceled the
// moment the client goes). Billing policy (owner decision 2026-11-06, see
// incomplete_request_usage.go): the input that was sent is billed from the
// request-body estimate, 95% of it priced as cache read; no output is invented. A
// request the upstream rejected with an error status, or one that never left the
// gateway (errOpenAIRequestNotSent), is not billed.
//
// It returns nil when the request body cannot be estimated, so nothing is recorded.
func newClientGoneOpenAIForwardResult(
	c *gin.Context,
	account *Account,
	requestBody []byte,
	originalModel, billingModel, upstreamModel string,
	reasoningEffort *string,
	stream bool,
	startTime time.Time,
) *OpenAIForwardResult {
	return newClientGoneOpenAIForwardResultWithPartial(
		c, account, requestBody, originalModel, billingModel, upstreamModel, reasoningEffort, stream, startTime, nil, 0, false,
	)
}

func newClientGoneOpenAIForwardResultForProtocol(
	c *gin.Context,
	account *Account,
	requestBody []byte,
	originalModel, billingModel, upstreamModel string,
	reasoningEffort *string,
	stream bool,
	startTime time.Time,
	protocol incompleteRequestProtocol,
) *OpenAIForwardResult {
	return newClientGoneOpenAIForwardResultWithPartialForProtocol(
		c, account, requestBody, originalModel, billingModel, upstreamModel, reasoningEffort, stream, startTime, nil, 0, false, protocol,
	)
}

func newClientGoneOpenAIForwardResultWithPartial(
	c *gin.Context,
	account *Account,
	requestBody []byte,
	originalModel, billingModel, upstreamModel string,
	reasoningEffort *string,
	stream bool,
	startTime time.Time,
	partialUsage *OpenAIUsage,
	outputEstimate int,
	hasTerminal bool,
	respHeaders ...http.Header,
) *OpenAIForwardResult {
	protocol := incompleteProtocolForEndpoint(GetActualOpenAIUpstreamEndpoint(c))
	if protocol == incompleteProtocolAuto && c != nil && c.Request != nil && c.Request.URL != nil {
		protocol = incompleteProtocolForEndpoint(c.Request.URL.Path)
	}
	return newClientGoneOpenAIForwardResultWithPartialForProtocol(
		c, account, requestBody, originalModel, billingModel, upstreamModel, reasoningEffort, stream, startTime, partialUsage, outputEstimate, hasTerminal, protocol, respHeaders...,
	)
}

func newClientGoneOpenAIForwardResultWithPartialForProtocol(
	c *gin.Context,
	account *Account,
	requestBody []byte,
	originalModel, billingModel, upstreamModel string,
	reasoningEffort *string,
	stream bool,
	startTime time.Time,
	partialUsage *OpenAIUsage,
	outputEstimate int,
	hasTerminal bool,
	protocol incompleteRequestProtocol,
	respHeaders ...http.Header,
) *OpenAIForwardResult {
	var usage OpenAIUsage
	if partialUsage != nil {
		usage = *partialUsage
	}
	outputCap := resolveIncompleteOutputTokenCap(
		extractRequestedMaxOutputTokensForProtocol(requestBody, protocol),
		resolveModelMaxOutputTokens(nil, account, upstreamModel, originalModel),
	)
	hasFinalOutput := hasTerminal && partialUsage != nil && partialUsage.OutputTokens > 0
	filledOutput, rawOutput, effectiveCap, _ := fillIncompleteStreamUsageWithCapForContext(openAIRequestContext(c), &usage, outputEstimate, requestBody, 0, false, outputCap, hasFinalOutput, protocol, upstreamModel, billingModel, originalModel)
	if !openAIUsageHasTokens(&usage) {
		return nil
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("model", strings.TrimSpace(upstreamModel)),
		zap.Bool("stream", stream),
		zap.Int("estimated_output_tokens", filledOutput),
		zap.Int("estimated_input_tokens", usage.InputTokens),
		zap.Int("estimated_cache_read_tokens", usage.CacheReadInputTokens),
	}
	if filledOutput > 0 && rawOutput > filledOutput && effectiveCap > 0 {
		fields = append(fields,
			zap.Int("estimated_output_tokens_raw", rawOutput),
			zap.Int("estimated_output_tokens_cap", effectiveCap),
		)
	}
	logger.L().With(fields...).Warn("openai_usage.client_gone_estimated")
	res := &OpenAIForwardResult{
		Usage:                usage,
		Model:                originalModel,
		BillingModel:         billingModel,
		UpstreamModel:        upstreamModel,
		UpstreamEndpoint:     GetActualOpenAIUpstreamEndpoint(c),
		ServiceTier:          resolvedOpenAIUpstreamServiceTier(c, extractOpenAIServiceTierFromBody(c, requestBody)),
		ReasoningEffort:      reasoningEffort,
		Stream:               stream,
		Duration:             time.Since(startTime),
		ClientDisconnect:     true,
		ImageCountUnmeasured: true,
	}
	if len(respHeaders) > 0 && respHeaders[0] != nil {
		// Preserve upstream headers so usage_logs.upstream_request_id is
		// populated without overwriting res.RequestID with untrusted upstream
		// header prefixes that could collide with billing dedup IDs.
		res.UpstreamHeaders = respHeaders[0]
	}
	return res
}
