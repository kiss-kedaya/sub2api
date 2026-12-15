//go:build unit

package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestH3_BoundedJSONValidationRejectsDeepNestingWithoutStackOverflow(t *testing.T) {
	deep := []byte(strings.Repeat("[", 25000) + "1" + strings.Repeat("]", 25000))
	deepObj := []byte(`{"model":"gpt-5","a":` + strings.Repeat("[", 25000) + "1" + strings.Repeat("]", 25000) + `}`)

	require.False(t, ValidJSONBytes(deep))
	require.False(t, ValidJSONString(string(deep)))
	require.False(t, ValidJSONBytes(deepObj))
	require.False(t, (BodyTop{body: deepObj}).Valid())
	require.False(t, (BodyTop{body: deepObj, idx: &bodyTopIndex{body: deepObj}}).Valid())

	_, parseErr := ParseGatewayRequest(NewRequestBodyRef(deepObj), domain.PlatformAnthropic)
	require.Error(t, parseErr)

	require.Empty(t, extractContentModerationInput(ContentModerationProtocolOpenAIResponses, deepObj, true).Text)
	require.Empty(t, ExtractContentModerationLastUserTurn(ContentModerationProtocolOpenAIResponses, deepObj))

	_, _, dsErr := prepareDeepSeekHostedSearchRequestWithToolInjection(deepObj, true)
	require.Error(t, dsErr)

	_, seedanceErr := ParseSeedanceRequest(deepObj)
	require.Error(t, seedanceErr)

	require.Error(t, validateOpenAIWSFrameConflicts(deepObj))
	require.False(t, isOpenAIUnsupportedMultimodalInputError(http.StatusBadRequest, deepObj))
	require.Equal(t, deepObj, RewriteRequestedModelResponse(deepObj, "openai", "gpt-5"))

	s := &OpenAIGatewayService{}
	_, wsPayloadErr := s.buildOpenAIWSCreatePayloadRaw(deepObj, nil)
	require.Error(t, wsPayloadErr)

	pres := newLiveModelPresentation(&LiveCallRecord{RequestedModel: "gpt-realtime"})
	require.NoError(t, pres.observeClient(deepObj))

	// Grok media & TTS/STT ingress paths also reject deep nesting without stack overflow.
	require.Empty(t, ParseGrokMediaRequest("application/json", deepObj).Model)
	require.Empty(t, GrokTTSText(deepObj))
}

func TestH3_AnthropicSIWCMultimodalRecursionDepthCapped(t *testing.T) {
	// Build a deeply nested tool_result chain (> maxOpenAISIWCContentNestingDepth=8).
	buildNested := func(depth int) []byte {
		var b strings.Builder
		_, _ = b.WriteString(`{"messages":[{"role":"user","content":[`)
		for i := 0; i < depth; i++ {
			_, _ = b.WriteString(`{"type":"tool_result","content":[`)
		}
		_, _ = b.WriteString(`{"type":"image","source":{"type":"base64","data":"AA=="}}`)
		for i := 0; i < depth; i++ {
			_, _ = b.WriteString(`]}`)
		}
		_, _ = b.WriteString(`]}]}`)
		return []byte(b.String())
	}

	// Shallow nesting within cap still detects multimodal capability.
	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractAnthropicOpenAIMultimodalCapabilities(buildNested(3)))
	// Nesting past cap stops cleanly without quadratic blowup.
	require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractAnthropicOpenAIMultimodalCapabilities(buildNested(200)))
}

func TestH3_NeedsOpenAIResponsesClientToolAdaptationDepthCappedAndScoped(t *testing.T) {
	deepNest := strings.Repeat("[", 250) + `{"type":"custom","name":"deep"}` + strings.Repeat("]", 250)

	// Deep nesting inside unrelated top-level field ("metadata") plus escaped key to exercise fallback.
	metaBody := []byte(`{"model":"gpt-5","tools":[{"type":"function","name":"run"}],"\u006detadata":` + deepNest + `}`)
	require.False(t, needsOpenAIResponsesClientToolAdaptation(metaBody))

	// Deep nesting beyond maxClientToolAdaptDepth inside "input" stops safely without quadratic recursion.
	inputBody := []byte(`{"model":"gpt-5","tools":[{"type":"function","name":"run"}],"\u0069nput":` + deepNest + `}`)
	require.False(t, needsOpenAIResponsesClientToolAdaptation(inputBody))

	// Legitimate adaptable tool within depth cap with escaped key still returns true.
	validEscaped := []byte(`{"model":"gpt-5","\u0074ools":[{"\u0074ype":"custom","name":"exec"}]}`)
	require.True(t, needsOpenAIResponsesClientToolAdaptation(validEscaped))
}

func TestH4_ParseGatewayRequestAndWSModelLengthCap(t *testing.T) {
	okModel := strings.Repeat("m", MaxGatewayModelNameLength)
	okBody := []byte(`{"model":"` + okModel + `","messages":[{"role":"user","content":"hi"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(okBody), domain.PlatformAnthropic)
	require.NoError(t, err)
	require.Equal(t, okModel, parsed.Model)

	tooLongModel := strings.Repeat("m", MaxGatewayModelNameLength+1)
	tooLongBody := []byte(`{"model":"` + tooLongModel + `","messages":[{"role":"user","content":"hi"}]}`)
	_, err = ParseGatewayRequest(NewRequestBodyRef(tooLongBody), domain.PlatformAnthropic)
	require.ErrorIs(t, err, ErrModelNameTooLong)

	// Escaped representation exceeding raw budget also rejected without full allocation.
	escapedLong := `{"model":"` + strings.Repeat(`\u0061`, MaxGatewayModelNameLength+2) + `"}`
	_, err = ParseGatewayRequest(NewRequestBodyRef([]byte(escapedLong)), domain.PlatformAnthropic)
	require.ErrorIs(t, err, ErrModelNameTooLong)

	// WS frame model length check covers model, response.model, and session.model.
	for _, field := range []string{
		`{"type":"response.create","model":"` + tooLongModel + `"}`,
		`{"type":"response.create","response":{"model":"` + tooLongModel + `"}}`,
		`{"type":"session.update","session":{"model":"` + tooLongModel + `"}}`,
	} {
		err := validateOpenAIWSFrameConflicts([]byte(field))
		require.Error(t, err)
		require.ErrorIs(t, err, ErrModelNameTooLong)
	}
}

func TestH4_BillingFallbackWarnSeenBoundedAndTruncated(t *testing.T) {
	bs := NewBillingService(nil, nil)

	// Feed > maxFallbackWarnSeen distinct long fallback-matched model names.
	longPadding := strings.Repeat("x", 300)
	for i := 0; i < maxFallbackWarnSeen+200; i++ {
		model := fmt.Sprintf("claude-sonnet-4-5-%05d-%s\ninjected", i, longPadding)
		pricing, err := bs.GetModelPricing(model)
		require.NoError(t, err)
		require.NotNil(t, pricing)
	}

	require.True(t, bs.fallbackWarnCapLogged.Load(), "cap suppression flag should be set after exceeding maxFallbackWarnSeen")
	require.LessOrEqual(t, bs.fallbackWarnSeenCount.Load(), int64(maxFallbackWarnSeen))

	entries := 0
	bs.fallbackWarnSeen.Range(func(k, _ any) bool {
		key, ok := k.(string)
		require.True(t, ok)
		require.LessOrEqual(t, len(key), maxFallbackWarnKeyLength, "stored warn key must be truncated to <=128 bytes")
		entries++
		return true
	})
	require.Equal(t, maxFallbackWarnSeen, entries)
}
