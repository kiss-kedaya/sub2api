//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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

func TestPassthroughLifecycle_AliasScopedScalarRuleMatchesClientModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancelControl := context.WithCancelCause(context.Background())
	defer cancelControl(context.Canceled)

	account := passthroughLifecycleAccount()
	account.Credentials["model_mapping"] = map[string]any{"public": "gpt-5.5"}
	account.Extra["openai_passthrough"] = true

	upstream := newStagedPassthroughConn()
	server, serverErr := startPassthroughLifecycleServerWithHooks(
		t,
		controlCtx,
		newPassthroughLifecycleService(passthroughLifecycleConfig(), upstream),
		account,
		func(c *gin.Context) *OpenAIWSIngressHooks {
			return &OpenAIWSIngressHooks{
				ReasoningEffortMappings: []ReasoningEffortMapping{{
					From: "high", To: ReasoningEffortMappingDeny, MatchType: domain.ReasoningEffortMatchExact, Model: "public",
				}},
				MapRequestModel: func(_ int, originalModel string) (string, error) {
					if originalModel == "public" {
						return "gpt-5.5", nil
					}
					return originalModel, nil
				},
			}
		},
	)
	defer server.Close()

	clientConn := dialPassthroughLifecycleClientWithPayload(t, server,
		`{"type":"response.create","model":"public","input":"hi","stream":false}`)
	defer func() { _ = clientConn.CloseNow() }()

	// First turn allowed; wait for upstream write then send alias-scoped high effort.
	first := requirePassthroughUpstreamWrite(t, upstream, 3*time.Second)
	require.Equal(t, "gpt-5.5", gjson.GetBytes(first, "model").String())
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_scalar_1","model":"gpt-5.5","usage":{"input_tokens":1,"output_tokens":1}}}`)
	event, err := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"public","reasoning":{"effort":"high"},"input":"next","stream":false}`))
	cancelWrite()
	require.NoError(t, err)

	_, readErr := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	var websocketCloseErr coderws.CloseError
	require.ErrorAs(t, readErr, &websocketCloseErr)
	require.Equal(t, coderws.StatusPolicyViolation, websocketCloseErr.Code)
	select {
	case err := <-serverErr:
		var closeErr *OpenAIWSClientCloseError
		require.ErrorAs(t, err, &closeErr)
		require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
	case <-time.After(3 * time.Second):
		t.Fatal("alias-scoped scalar rule did not reject follow-up")
	}
	select {
	case payload := <-upstream.writes:
		t.Fatalf("denied follow-up must not reach upstream: %s", string(payload))
	default:
	}
}

func TestPassthroughLifecycle_GPT63PersistentFollowUpOmittingModelDenied(t *testing.T) {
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
		`{"type":"response.create","model":"public","input":"hi","stream":false}`)
	defer func() { _ = clientConn.CloseNow() }()

	first := requirePassthroughUpstreamWrite(t, upstream, 3*time.Second)
	require.Equal(t, "gpt-6.3-astra", gjson.GetBytes(first, "model").String())
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_followup_1","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`)
	event, err := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err = clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"input":"next","stream":false}`))
	cancelWrite()
	require.NoError(t, err)

	_, readErr := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	var websocketCloseErr coderws.CloseError
	require.ErrorAs(t, readErr, &websocketCloseErr)
	require.Equal(t, coderws.StatusPolicyViolation, websocketCloseErr.Code)
	select {
	case err := <-serverErr:
		var closeErr *OpenAIWSClientCloseError
		require.ErrorAs(t, err, &closeErr)
		require.Equal(t, coderws.StatusPolicyViolation, closeErr.StatusCode())
	case <-time.After(3 * time.Second):
		t.Fatal("passthrough follow-up persistent denial did not exit")
	}
	select {
	case payload := <-upstream.writes:
		t.Fatalf("denied follow-up must not reach upstream: %s", string(payload))
	default:
	}
}

func TestPassthroughLifecycle_FirstFramePolicyBeforeLegacyConversionValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	controlCtx, cancelControl := context.WithCancelCause(context.Background())
	defer cancelControl(context.Canceled)

	account := passthroughLifecycleAccount()
	account.Type = AccountTypeOAuth
	account.Credentials = map[string]any{"access_token": "test-token"}
	account.Extra["openai_passthrough"] = true
	account.Extra["openai_oauth_responses_websockets_v2_mode"] = OpenAIWSIngressModePassthrough

	upstream := newStagedPassthroughConn()
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_legacy_pt","model":"gpt-6.1-sol","usage":{"input_tokens":1,"output_tokens":1}}}`)
	cfg := passthroughLifecycleConfig()
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	server, serverErr := startPassthroughLifecycleServerWithHooks(
		t,
		controlCtx,
		newPassthroughLifecycleService(cfg, upstream),
		account,
		func(c *gin.Context) *OpenAIWSIngressHooks {
			return &OpenAIWSIngressHooks{
				ReasoningEffortMappings: []ReasoningEffortMapping{{From: "minimal", To: "low"}},
			}
		},
	)
	defer server.Close()

	clientConn := dialPassthroughLifecycleClientWithPayload(t, server,
		`{"type":"response.create","model":"gpt-6.1-sol","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"minimal","stream":false}`)
	defer func() { _ = clientConn.CloseNow() }()

	var forwarded []byte
	select {
	case forwarded = <-upstream.writes:
	case err := <-serverErr:
		t.Fatalf("passthrough failed before upstream write: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("passthrough request was not forwarded upstream")
	}
	require.Equal(t, "low", gjson.GetBytes(forwarded, "reasoning.effort").String())
	event, err := readPassthroughLifecycleFrame(t, clientConn, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	require.NoError(t, clientConn.Close(coderws.StatusNormalClosure, "done"))
	select {
	case <-serverErr:
	case <-time.After(3 * time.Second):
		t.Fatal("passthrough legacy conversion policy test did not exit")
	}
}
