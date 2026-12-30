//go:build unit

package openaivideo

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type stubViewer struct {
	uploadFn func(ctx context.Context, data []byte, model string) (string, error)
	viewFn   func(ctx context.Context, ref string, start, end, fps float64) ([]string, error)
}

func (s stubViewer) Upload(ctx context.Context, data []byte, model string) (string, error) {
	if s.uploadFn != nil {
		return s.uploadFn(ctx, data, model)
	}
	return "sediment://file_stub", nil
}

func (s stubViewer) View(ctx context.Context, ref string, start, end, fps float64) ([]string, error) {
	if s.viewFn != nil {
		return s.viewFn(ctx, ref, start, end, fps)
	}
	return nil, nil
}

func validHostedVideoRequest(fileID string) []byte {
	return []byte(fmt.Sprintf(`{
		"model": "gpt-5.4",
		"stream": false,
		"tools": [{"type": "video_read", "execution": "server"}],
		"input": [{
			"type": "message",
			"role": "user",
			"content": [
				{"type": "input_text", "text": "What happens in the video?"},
				{"type": "input_video_reference", "execution": "server", "file_id": %q}
			]
		}]
	}`, fileID))
}

func TestReferenceAndRewriteReferenceFileID(t *testing.T) {
	body := validHostedVideoRequest("file-stg-0123456789abcdef0123456789abcdef")

	id, matched, err := Reference(body)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "file-stg-0123456789abcdef0123456789abcdef", id)

	// Rewriting file_id preserves prompt text and model cleanly without ojson.
	rewritten, err := RewriteReferenceFileID(body, id, "file-upstream-999")
	require.NoError(t, err)
	newID, matched, err := Reference(rewritten)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "file-upstream-999", newID)
	require.Equal(t, "What happens in the video?", gjson.GetBytes(rewritten, "input.0.content.0.text").String())
	require.Equal(t, "gpt-5.4", gjson.GetBytes(rewritten, "model").String())

	// Mismatched expectedFileID fails closed.
	_, err = RewriteReferenceFileID(body, "file-stg-other", "file-upstream-999")
	require.Error(t, err)

	// Streaming requests are rejected as unsupported hosted subset.
	streamBody := []byte(`{"model":"gpt-5.4","stream":true,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-stg-1"}]}]}`)
	_, matched, err = Reference(streamBody)
	require.True(t, matched)
	require.Error(t, err)

	// Unrelated custom function named video_read does not match hosted video_read.
	customFn := []byte(`{"model":"gpt-5.4","tools":[{"type":"function","name":"video_read"}],"input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	_, matched, err = Reference(customFn)
	require.False(t, matched)
	require.NoError(t, err)
}

func TestReference_ClientExecutionIsNotHostedBridge(t *testing.T) {
	clientBody := []byte(`{
		"model": "gpt-6.3-astra",
		"stream": true,
		"previous_response_id": "resp_prev",
		"tools": [{"type": "video_read", "execution": "client"}],
		"input": [{
			"type": "message",
			"role": "user",
			"content": [
				{"type": "input_text", "text": "What happens in the clip?"},
				{"type": "input_video_reference", "execution": "client", "video_id": "clip_1"}
			]
		}]
	}`)
	id, matched, err := Reference(clientBody)
	require.NoError(t, err)
	require.False(t, matched)
	require.Empty(t, id)

	// Mixed server/client modes and missing execution must remain fail-closed.
	mixedCases := []string{
		`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip_1"}]}]}`,
		`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-stg-1"}]}]}`,
		`{"model":"gpt-6.3-astra","tools":[{"type":"video_read"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip_1"}]}]}`,
	}
	for _, raw := range mixedCases {
		_, matched, err := Reference([]byte(raw))
		require.True(t, matched, raw)
		require.Error(t, err, raw)
	}
}

func TestWorkingPool_ConcurrencyAndMemoryBudget(t *testing.T) {
	pool := NewWorkingPool(1024, 2)

	l1, err := pool.AcquireWorkingLease()
	require.NoError(t, err)
	l2, err := pool.AcquireWorkingLease()
	require.NoError(t, err)
	_, err = pool.AcquireWorkingLease()
	var memErr MemoryLimitError
	require.ErrorAs(t, err, &memErr)
	require.Equal(t, 2, pool.ActiveReads())

	require.NoError(t, l1.AddFrameBytes(600))
	require.NoError(t, l2.SetDocBytes(400))
	require.Equal(t, int64(1000), pool.WorkingUsed())

	// Exceeding remaining 24 bytes fails closed with MemoryLimitError.
	err = l2.AddReadBytes(100)
	require.ErrorAs(t, err, &memErr)

	l1.ReleaseAll()
	l2.ReleaseAll()
	require.Equal(t, int64(0), pool.WorkingUsed())
	require.Equal(t, 0, pool.ActiveReads())
}

func TestRun_MultiTurnReplayEncryptedReasoningAndUsageAggregation(t *testing.T) {
	frameURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte("fake-jpeg"))
	pool := NewWorkingPool(DefaultMaxWorkingBytes, 4)
	lease, err := pool.AcquireWorkingLease()
	require.NoError(t, err)
	defer lease.ReleaseAll()

	fileID := "file-stg-aaaabbbbccccddddeeeeffff00001111"
	ctx := WithWorkingLease(WithFileWithName(context.Background(), fileID, "demo.mp4", []byte("mp4-data")), lease)

	var (
		uploadCalls int
		viewCalls   int
		round       int
	)
	viewer := stubViewer{
		uploadFn: func(ctx context.Context, data []byte, model string) (string, error) {
			uploadCalls++
			require.Equal(t, []byte("mp4-data"), data)
			require.Equal(t, "gpt-5.4", model)
			return "sediment://file_demo", nil
		},
		viewFn: func(ctx context.Context, ref string, start, end, fps float64) ([]string, error) {
			viewCalls++
			require.Equal(t, "sediment://file_demo", ref)
			return []string{frameURL}, nil
		},
	}

	out, err := Run(ctx, validHostedVideoRequest(fileID), viewer, func(turnPayload []byte, turn *Turn) ([]byte, error) {
		require.NoError(t, turn.Prepare(ctx, turnPayload))
		round++
		if round == 1 {
			require.Equal(t, "video_read", gjson.GetBytes(turnPayload, "tool_choice.name").String())
			require.Contains(t, gjson.GetBytes(turnPayload, "include").Raw, "reasoning.encrypted_content")
			return []byte(`{
				"id": "resp_turn_1",
				"status": "completed",
				"model": "gpt-5.4",
				"output": [
					{"id": "rs_drop", "type": "reasoning", "summary": [{"type": "summary_text", "text": "plain"}]},
					{"id": "rs_keep", "type": "reasoning", "encrypted_content": "enc_blob_1"},
					{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "video_read", "arguments": "{\"start\":0,\"end\":4,\"fps\":1}", "status": "completed"}
				],
				"usage": {
					"input_tokens": 1000,
					"output_tokens": 50,
					"input_tokens_details": {"cached_tokens": 200},
					"output_tokens_details": {"reasoning_tokens": 20}
				}
			}`), nil
		}
		// Round 2: verify encrypted reasoning kept (without id), unencrypted reasoning dropped, and input_image appended.
		inputRaw := gjson.GetBytes(turnPayload, "input").Raw
		require.Equal(t, "reasoning", gjson.GetBytes(turnPayload, "input.1.type").String())
		require.Equal(t, "enc_blob_1", gjson.GetBytes(turnPayload, "input.1.encrypted_content").String())
		require.False(t, gjson.GetBytes(turnPayload, "input.1.id").Exists())
		require.NotContains(t, inputRaw, `"rs_keep"`)
		require.NotContains(t, inputRaw, `"rs_drop"`)
		require.Contains(t, inputRaw, frameURL)

		return []byte(`{
			"id": "resp_turn_2",
			"status": "completed",
			"model": "gpt-5.4",
			"output": [
				{"id": "msg_1", "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "A cat jumps onto a table."}]}
			],
			"usage": {
				"input_tokens": 2500,
				"output_tokens": 80,
				"input_tokens_details": {"cached_tokens": 500},
				"output_tokens_details": {"reasoning_tokens": 10}
			}
		}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, uploadCalls)
	require.Equal(t, 1, viewCalls)
	require.Equal(t, 2, round)

	// Final response synthesizes video_read_call before assistant message and aggregates usage.
	require.Equal(t, "video_read_call", gjson.GetBytes(out, "output.0.type").String())
	require.Equal(t, "call_1", gjson.GetBytes(out, "output.0.call_id").String())
	require.Equal(t, "message", gjson.GetBytes(out, "output.1.type").String())
	require.Equal(t, int64(3500), gjson.GetBytes(out, "usage.input_tokens").Int())
	require.Equal(t, int64(130), gjson.GetBytes(out, "usage.output_tokens").Int())
	require.Equal(t, int64(700), gjson.GetBytes(out, "usage.input_tokens_details.cached_tokens").Int())
	require.Equal(t, int64(30), gjson.GetBytes(out, "usage.output_tokens_details.reasoning_tokens").Int())
	require.Equal(t, "video_read", gjson.GetBytes(out, "tools.0.type").String())
	require.Equal(t, "server", gjson.GetBytes(out, "tools.0.execution").String())
}

func TestRun_FrameBudgetExceededAndModerationAbort(t *testing.T) {
	fileID := "file-stg-11112222333344445555666677778888"
	ctx := WithFile(context.Background(), fileID, []byte("mp4-data"))

	t.Run("frame budget exceeded returns TurnError", func(t *testing.T) {
		oversizedFrame := "data:image/jpeg;base64," + string(make([]byte, DefaultMaxTurnFrameBytes+1))
		viewer := stubViewer{
			viewFn: func(context.Context, string, float64, float64, float64) ([]string, error) {
				return []string{oversizedFrame}, nil
			},
		}
		_, err := Run(ctx, validHostedVideoRequest(fileID), viewer, func(turnPayload []byte, turn *Turn) ([]byte, error) {
			require.NoError(t, turn.Prepare(ctx, turnPayload))
			return []byte(`{"id":"r1","status":"completed","output":[{"type":"function_call","call_id":"c1","name":"video_read","arguments":"{\"start\":0,\"end\":2,\"fps\":1}","status":"completed"}]}`), nil
		})
		var turnErr TurnError
		require.ErrorAs(t, err, &turnErr)
		require.Contains(t, turnErr.Error(), "frame budget")
	})

	t.Run("frame moderator block returns ModerationError", func(t *testing.T) {
		modCtx := WithFrameModerator(ctx, func(context.Context, []string) error {
			return NewModerationError(403, "blocked frame")
		})
		viewer := stubViewer{
			viewFn: func(context.Context, string, float64, float64, float64) ([]string, error) {
				return []string{"data:image/jpeg;base64,AAAA"}, nil
			},
		}
		_, err := Run(modCtx, validHostedVideoRequest(fileID), viewer, func(turnPayload []byte, turn *Turn) ([]byte, error) {
			require.NoError(t, turn.Prepare(modCtx, turnPayload))
			return []byte(`{"id":"r1","status":"completed","output":[{"type":"function_call","call_id":"c1","name":"video_read","arguments":"{\"start\":0,\"end\":2,\"fps\":1}","status":"completed"}]}`), nil
		})
		var modErr ModerationError
		require.ErrorAs(t, err, &modErr)
		require.Equal(t, 403, modErr.StatusCode())
		require.True(t, IsAccountNeutralError(err))
	})
}
