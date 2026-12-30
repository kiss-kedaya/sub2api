//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWSPassthroughUsageMeta_InitFromFirstFrame_MappedModelCandidate(t *testing.T) {
	body := []byte(`{"type":"response.create","model":"sol","reasoning":{"effort":"max"}}`)

	meta := newOpenAIWSPassthroughUsageMeta("sol", body)
	meta.initFromFirstFrame(body, "gpt-5.6-sol")

	got := meta.reasoningEffort.Load()
	require.NotNil(t, got, "reasoning effort should be set")
	require.Equal(t, "max", *got, "mapped model gpt-5.6-sol should preserve max")
}

func TestWSPassthroughUsageMeta_InitFromFirstFrame_NonGPT56FallsBackToXHigh(t *testing.T) {
	body := []byte(`{"type":"response.create","model":"gpt-5.4","reasoning":{"effort":"max"}}`)

	meta := newOpenAIWSPassthroughUsageMeta("gpt-5.4", body)
	meta.initFromFirstFrame(body, "gpt-5.4")
	meta.captureRequestedReasoningEffort(body, "gpt-5.4")

	got := meta.reasoningEffort.Load()
	require.NotNil(t, got)
	require.Equal(t, "xhigh", *got, "non-5.6 model should normalize max to xhigh")
	requested := meta.requestedReasoningEffort.Load()
	require.NotNil(t, requested)
	require.Equal(t, "max", *requested, "usage should keep the pre-mapping requested effort")
}

func TestWSPassthroughUsageMeta_UpdateFromResponseCreate_MappedModelCandidate(t *testing.T) {
	body := []byte(`{"type":"response.create","model":"sol","reasoning":{"effort":"max"}}`)

	meta := newOpenAIWSPassthroughUsageMeta("sol", body)
	meta.updateFromResponseCreate(body, "gpt-5.6-sol", "sol")

	got := meta.reasoningEffort.Load()
	require.NotNil(t, got)
	require.Equal(t, "max", *got, "mapped model should preserve max on multi-turn update")
}

func TestWSPassthroughUsageMeta_GPT63PersistentAndDowngradedAlias(t *testing.T) {
	original := []byte(`{"type":"response.create","model":"public","reasoning":{"effort":"disabled"}}`)
	downgraded := []byte(`{"type":"response.create","model":"gpt-6.3-astra","reasoning":{"effort":"high"}}`)

	meta := newOpenAIWSPassthroughUsageMeta("public", original)
	meta.initFromFirstFrame(downgraded, "gpt-6.3-astra")
	meta.captureRequestedReasoningEffort(original, "gpt-6.3-astra")

	require.NotNil(t, meta.requestedReasoningEffort.Load())
	require.Equal(t, "persistent", *meta.requestedReasoningEffort.Load())
	require.NotNil(t, meta.reasoningEffort.Load())
	require.Equal(t, "high", *meta.reasoningEffort.Load())

	// Unbounded follow-up turn omitting model with experimental.persistent
	followUp := []byte(`{"type":"response.create","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`)
	meta.captureRequestedReasoningEffort(followUp, "gpt-6.3-astra", "public")
	meta.updateFromResponseCreate(followUp, "gpt-6.3-astra", "public")

	require.NotNil(t, meta.requestedReasoningEffort.Load())
	require.Equal(t, "persistent", *meta.requestedReasoningEffort.Load())
	require.NotNil(t, meta.reasoningEffort.Load())
	require.Equal(t, "persistent", *meta.reasoningEffort.Load())

	// Follow-up turn without explicit effort mapped to suffix model must NOT leak admin suffix into requested effort.
	plainFollowUp := []byte(`{"type":"response.create","model":"public","input":"hi"}`)
	meta.captureRequestedReasoningEffort(plainFollowUp, "gpt-5.4-max", "public")
	require.Nil(t, meta.requestedReasoningEffort.Load())
}

func TestPassthroughLifecycle_GPT63PersistentAliasAndFollowUpDenied(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancelControl := context.WithCancelCause(context.Background())
	defer cancelControl(context.Canceled)

	account := passthroughLifecycleAccount()
	account.Credentials["model_mapping"] = map[string]any{"public": "gpt-6.3-astra"}
	account.Extra["openai_passthrough"] = true

	upstream := newStagedPassthroughConn()
	server, serverErr := startPassthroughLifecycleServerWithHooks(
		t,
		controlCtx,
		newPassthroughLifecycleService(passthroughLifecycleConfig(), upstream),
		account,
		func(c *gin.Context) *OpenAIWSIngressHooks {
			return &OpenAIWSIngressHooks{
				MaxReasoningEffort:          "high",
				MaxReasoningEffortOverLimit: ReasoningEffortOverLimitDeny,
				MapRequestModel: func(_ int, originalModel string) (string, error) {
					if originalModel == "public" {
						return "gpt-6.3-astra", nil
					}
					return originalModel, nil
				},
			}
		},
	)
	defer server.Close()

	clientConn := dialPassthroughLifecycleClientWithPayload(t, server,
		`{"type":"response.create","model":"public","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"stream":false}`)
	defer func() { _ = clientConn.CloseNow() }()

	select {
	case err := <-serverErr:
		var closeErr *OpenAIWSClientCloseError
		require.ErrorAs(t, err, &closeErr)
		require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
	case <-time.After(3 * time.Second):
		t.Fatal("passthrough alias denial did not exit")
	}
	select {
	case payload := <-upstream.writes:
		t.Fatalf("persistent request must not reach upstream: %s", string(payload))
	default:
	}
}
