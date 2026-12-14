package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequestTypeUpstreamZeroOutput(t *testing.T) {
	require.Equal(t, int16(7), int16(RequestTypeUpstreamZeroOutput), "枚举值已写入库，不能改")
	require.True(t, RequestTypeUpstreamZeroOutput.IsValid())
	require.Equal(t, RequestTypeUpstreamZeroOutput, RequestTypeUpstreamZeroOutput.Normalize())
	require.Equal(t, "upstream_zero_output", RequestTypeUpstreamZeroOutput.String())
	require.Equal(t, RequestTypeUpstreamZeroOutput, RequestTypeFromInt16(7), "读库时 7 不能被归一成 unknown")

	for _, input := range []string{"upstream_zero_output", "UPSTREAM_ZERO_OUTPUT", "  upstream_zero_output  "} {
		rt, err := ParseUsageRequestType(input)
		require.NoError(t, err, input)
		require.Equal(t, RequestTypeUpstreamZeroOutput, rt, input)
	}

	_, err := ParseUsageRequestType("zero_output")
	require.Error(t, err, "只认 upstream_zero_output，不认别名")
	_, err = ParseUsageRequestType("bad")
	require.ErrorContains(t, err, "upstream_zero_output", "非法值的提示里要列出新类型")
}

// 上游零输出与 stream 正交：legacy 字段沿用调用方给的真实值，不被推导覆盖。
func TestRequestTypeUpstreamZeroOutputKeepsLegacyStreamFields(t *testing.T) {
	for _, wantStream := range []bool{true, false} {
		stream, ws := ApplyLegacyRequestFields(RequestTypeUpstreamZeroOutput, wantStream, false)
		require.Equal(t, wantStream, stream)
		require.False(t, ws)

		u := &UsageLog{RequestType: RequestTypeUpstreamZeroOutput, Stream: wantStream}
		require.Equal(t, RequestTypeUpstreamZeroOutput, u.EffectiveRequestType())
		u.SyncRequestTypeAndLegacyFields()
		require.Equal(t, RequestTypeUpstreamZeroOutput, u.RequestType)
		require.Equal(t, wantStream, u.Stream, "上游零输出不覆盖真实 stream 字段")
		require.False(t, u.OpenAIWSMode)
	}
}

// 在途请求还没有结束结果：按上游零输出筛选在途面板必须是空，不能误命中流式/同步请求。
func TestInflightRequestTypeMatchesUpstreamZeroOutputNeverMatches(t *testing.T) {
	for _, row := range []UsageInflightSnapshot{{Stream: true}, {Stream: false}, {WebSocket: true}} {
		require.False(t, inflightRequestTypeMatches(row, RequestTypeUpstreamZeroOutput))
	}
}

func TestResolveUsageLogRequestType_PriorityAndGuards(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   usageLogRequestTypeInput
		want RequestType
	}{
		{
			name: "sync_accepted_zero_output_promotes_to_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeUnknown,
				Stream:            false,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-1",
			},
			want: RequestTypeUpstreamZeroOutput,
		},
		{
			name: "stream_accepted_zero_output_promotes_to_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeStream,
				Stream:            true,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-2",
			},
			want: RequestTypeUpstreamZeroOutput,
		},
		{
			name: "claude_refusal_has_higher_priority_than_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeSync,
				Stream:            false,
				ClaudeRefusal:     true,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-3",
			},
			want: RequestTypeClaudeRefusal,
		},
		{
			name: "policy_refusal_billed_promotes_to_6_over_7",
			in: usageLogRequestTypeInput{
				CurrentType:         RequestTypeStream,
				Stream:              true,
				PolicyRefusalBilled: true,
				OutputTokens:        0,
				UpstreamRequestID:   "gemini-block-1",
			},
			want: RequestTypeClaudeRefusal,
		},
		{
			name: "cyber_blocked_beats_policy_refusal_billed",
			in: usageLogRequestTypeInput{
				CurrentType:         RequestTypeCyberBlocked,
				Stream:              false,
				PolicyRefusalBilled: true,
				OutputTokens:        0,
				UpstreamRequestID:   "cyber-block-1",
			},
			want: RequestTypeCyberBlocked,
		},
		{
			name: "existing_claude_refusal_never_overwritten_by_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeClaudeRefusal,
				Stream:            true,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-4",
			},
			want: RequestTypeClaudeRefusal,
		},
		{
			name: "cyber_blocked_never_overwritten_by_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeCyberBlocked,
				Stream:            false,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-5",
			},
			want: RequestTypeCyberBlocked,
		},
		{
			name: "live_never_overwritten_by_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeLive,
				Stream:            true,
				OutputTokens:      0,
				UpstreamRequestID: "goog-live-1",
			},
			want: RequestTypeLive,
		},
		{
			name: "ws_v2_explicit_never_overwritten_by_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeWSV2,
				Stream:            true,
				OpenAIWSMode:      true,
				OutputTokens:      0,
				UpstreamRequestID: "ws-id",
			},
			want: RequestTypeWSV2,
		},
		{
			name: "ws_v2_from_legacy_never_overwritten_by_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeUnknown,
				Stream:            true,
				OpenAIWSMode:      true,
				OutputTokens:      0,
				UpstreamRequestID: "ws-id",
			},
			want: RequestTypeUnknown,
		},
		{
			name: "client_disconnect_with_upstream_id_not_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeUnknown,
				Stream:            false,
				ClientDisconnect:  true,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-6",
			},
			want: RequestTypeUnknown,
		},
		{
			name: "client_disconnect_without_upstream_id_not_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeUnknown,
				Stream:            true,
				ClientDisconnect:  true,
				OutputTokens:      0,
				UpstreamRequestID: "",
			},
			want: RequestTypeUnknown,
		},
		{
			name: "missing_upstream_request_id_not_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeUnknown,
				Stream:            false,
				OutputTokens:      0,
				UpstreamRequestID: "   ",
			},
			want: RequestTypeUnknown,
		},
		{
			name: "positive_output_tokens_not_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeSync,
				Stream:            false,
				OutputTokens:      1,
				UpstreamRequestID: "oneapi-req-7",
			},
			want: RequestTypeSync,
		},
		{
			name: "non_billable_upstream_error_not_7",
			in: usageLogRequestTypeInput{
				CurrentType:              RequestTypeUnknown,
				Stream:                   false,
				NonBillableUpstreamError: true,
				OutputTokens:             0,
				UpstreamRequestID:        "oneapi-req-8",
			},
			want: RequestTypeUnknown,
		},
		{
			name: "non_token_output_like_image_or_embeddings_not_7",
			in: usageLogRequestTypeInput{
				CurrentType:       RequestTypeUnknown,
				Stream:            false,
				OutputTokens:      0,
				UpstreamRequestID: "oneapi-req-9",
				HasNonTokenOutput: true,
			},
			want: RequestTypeUnknown,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, resolveUsageLogRequestType(tc.in))
		})
	}
}
