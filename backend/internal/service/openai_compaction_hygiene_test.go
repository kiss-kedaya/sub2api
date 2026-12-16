package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
	"unsafe"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func encodeTestS2C2(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write(raw)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	return "s2c2." + base64.RawURLEncoding.EncodeToString(buf.Bytes())
}

func encodeTestOCX1(raw string) string {
	return "ocx1:" + base64.StdEncoding.EncodeToString([]byte(raw))
}

type fakeCompactionWSConn struct {
	written [][]byte
}

func (f *fakeCompactionWSConn) Read(_ context.Context) (coderws.MessageType, []byte, error) {
	return coderws.MessageText, nil, errOpenAIWSConnClosed
}

func (f *fakeCompactionWSConn) Write(_ context.Context, _ coderws.MessageType, payload []byte) error {
	f.written = append(f.written, append([]byte(nil), payload...))
	return nil
}

func (f *fakeCompactionWSConn) Close(_ coderws.StatusCode, _ string) error { return nil }
func (f *fakeCompactionWSConn) CloseNow() error                            { return nil }
func (f *fakeCompactionWSConn) SetReadLimit(_ int64)                       {}

func TestSanitizeOpenAICompactionSSEDataForClient(t *testing.T) {
	t.Run("strips_leaked_metadata_on_output_item_done_and_completed", func(t *testing.T) {
		itemDone := []byte(`{"type":"response.output_item.done","output_index":0,"item":{"id":"cmp_01","type":"compaction","encrypted_content":"gAAAAABabc","internal_chat_message_metadata_passthrough":{"turn_id":"t1"},"metadata":{"turn_id":"t1"}}}`)
		got, changed := sanitizeOpenAICompactionSSEDataForClient(itemDone, "response.output_item.done")
		require.True(t, changed)
		require.Equal(t, "cmp_01", gjson.GetBytes(got, "item.id").String())
		require.Equal(t, "gAAAAABabc", gjson.GetBytes(got, "item.encrypted_content").String())
		require.False(t, gjson.GetBytes(got, "item.internal_chat_message_metadata_passthrough").Exists())
		require.False(t, gjson.GetBytes(got, "item.metadata").Exists())

		completed := []byte(`{"type":"response.completed","response":{"id":"resp_1","metadata":{"keep":"top"},"output":[{"id":"msg_1","type":"message","role":"assistant","metadata":{"keep":"msg"},"content":[{"type":"output_text","text":"compaction metadata"}]},{"id":"cmp_02","type":"compaction_summary","encrypted_content":"gAAAAABxyz","metadata":{"turn_id":"t2"},"internal_chat_message_metadata_passthrough":{"turn_id":"t2"}}]}}`)
		gotCompleted, changed := sanitizeOpenAICompactionSSEDataForClient(completed, "response.completed")
		require.True(t, changed)
		require.Equal(t, "top", gjson.GetBytes(gotCompleted, "response.metadata.keep").String())
		require.Equal(t, "msg", gjson.GetBytes(gotCompleted, "response.output.0.metadata.keep").String())
		require.Equal(t, "compaction metadata", gjson.GetBytes(gotCompleted, "response.output.0.content.0.text").String())
		require.Equal(t, "gAAAAABxyz", gjson.GetBytes(gotCompleted, "response.output.1.encrypted_content").String())
		require.False(t, gjson.GetBytes(gotCompleted, "response.output.1.metadata").Exists())
		require.False(t, gjson.GetBytes(gotCompleted, "response.output.1.internal_chat_message_metadata_passthrough").Exists())
	})

	t.Run("handles_unicode_escaped_type_and_metadata_keys", func(t *testing.T) {
		escaped := []byte(`{"type":"response.output_item.added","item":{"id":"cmp_u","type":"compa\u0063tion","encrypted_content":"gAAAAABu","meta\u0064ata":{"turn_id":"tu"}}}`)
		got, changed := sanitizeOpenAICompactionSSEDataForClient(escaped, "response.output_item.added")
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "item.metadata").Exists())
		require.Equal(t, "gAAAAABu", gjson.GetBytes(got, "item.encrypted_content").String())
	})

	t.Run("zero_copy_fast_path_for_text_deltas", func(t *testing.T) {
		delta := []byte(`{"type":"response.output_text.delta","delta":"compaction metadata \u003cscript\u003e"}`)
		got, changed := sanitizeOpenAICompactionSSEDataForClient(delta, "response.output_text.delta")
		require.False(t, changed)
		require.Equal(t, unsafe.SliceData(delta), unsafe.SliceData(got))
	})

	t.Run("sanitizes_unary_json_compact_sse_bridge_and_ws_write_frame", func(t *testing.T) {
		unary := []byte(`{"id":"resp_c","object":"response","output":[{"id":"cmp_3","type":"compaction","encrypted_content":"gAAAAAB3","internal_chat_message_metadata_passthrough":{"turn_id":"t3"},"metadata":{"turn_id":"t3"}}]}`)
		gotUnary, changed := sanitizeOpenAICompactionResponseJSONForClient(unary)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(gotUnary, "output.0.metadata").Exists())
		require.False(t, gjson.GetBytes(gotUnary, "output.0.internal_chat_message_metadata_passthrough").Exists())

		sseBridge, ok := buildOpenAICompactSSEPayload(unary)
		require.True(t, ok)
		require.NotContains(t, string(sseBridge), "internal_chat_message_metadata_passthrough")
		require.NotContains(t, string(sseBridge), `"metadata"`)
		require.Contains(t, string(sseBridge), "gAAAAAB3")

		rawSSE := []byte("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"cmp_4\",\"type\":\"compaction\",\"encrypted_content\":\"gAAAAAB4\",\"metadata\":{\"turn_id\":\"t4\"}}}\n\n")
		gotRawSSE, rawChanged := sanitizeOpenAICompactionSSEBodyForClient(rawSSE)
		require.True(t, rawChanged)
		require.NotContains(t, string(gotRawSSE), `"metadata"`)
		require.Contains(t, string(gotRawSSE), "gAAAAAB4")

		wsMock := &fakeCompactionWSConn{}
		frameConn := &openAIWSClientFrameConn{conn: wsMock}
		wsPayload := []byte(`{"type":"response.output_item.done","item":{"id":"cmp_ws","type":"compaction","encrypted_content":"gAAAAABws","metadata":{"turn_id":"tws"},"internal_chat_message_metadata_passthrough":{"turn_id":"tws"}}}`)
		require.NoError(t, frameConn.WriteFrame(context.Background(), coderws.MessageText, wsPayload))
		require.Len(t, wsMock.written, 1)
		require.False(t, gjson.GetBytes(wsMock.written[0], "item.metadata").Exists())
		require.False(t, gjson.GetBytes(wsMock.written[0], "item.internal_chat_message_metadata_passthrough").Exists())
		require.Equal(t, "gAAAAABws", gjson.GetBytes(wsMock.written[0], "item.encrypted_content").String())
	})
}

func TestNormalizeOpenAICompactionInputMetadata(t *testing.T) {
	body := []byte(`{"model":"gpt-6.3-astra","metadata":{"top":"keep"},"input":[{"type":"message","role":"user","metadata":{"msg":"keep"},"content":"hi"},{"type":"compaction","id":"cmp_in","encrypted_content":"gAAAAABin","metadata":{"turn_id":"t1"},"internal_chat_message_metadata_passthrough":{"turn_id":"t1"}}]}`)

	oauthOut, oauthChanged, err := normalizeOpenAIOAuthResponsesCompatibilityBody(body)
	require.NoError(t, err)
	require.True(t, oauthChanged)
	require.Equal(t, "keep", gjson.GetBytes(oauthOut, "metadata.top").String())
	require.Equal(t, "keep", gjson.GetBytes(oauthOut, "input.0.metadata.msg").String())
	require.False(t, gjson.GetBytes(oauthOut, "input.1.metadata").Exists())
	require.False(t, gjson.GetBytes(oauthOut, "input.1.internal_chat_message_metadata_passthrough").Exists())
	require.Equal(t, "gAAAAABin", gjson.GetBytes(oauthOut, "input.1.encrypted_content").String())

	// Also verify API-key accounts get compaction input metadata stripped via
	// normalizeOpenAIResponsesCompatibilityBody.
	apiKeyAcc := &Account{ID: 10, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	apiOut, apiChanged, err := normalizeOpenAIResponsesCompatibilityBody(body, apiKeyAcc, false, false)
	require.NoError(t, err)
	require.True(t, apiChanged)
	require.Equal(t, "keep", gjson.GetBytes(apiOut, "metadata.top").String())
	require.Equal(t, "keep", gjson.GetBytes(apiOut, "input.0.metadata.msg").String())
	require.False(t, gjson.GetBytes(apiOut, "input.1.metadata").Exists())
	require.False(t, gjson.GetBytes(apiOut, "input.1.internal_chat_message_metadata_passthrough").Exists())
}

func TestDetectAndInspectOpenAISyntheticCompaction(t *testing.T) {
	s2c2Val := encodeTestS2C2(t, []byte(`{"summary":"ok"}`))
	ocx1Val := encodeTestOCX1("## Current progress\nok")

	prefix, ok := detectOpenAISyntheticCompactionPrefix(s2c2Val)
	require.True(t, ok)
	require.Equal(t, "s2c2.", prefix)

	prefix, ok = detectOpenAISyntheticCompactionPrefix(ocx1Val)
	require.True(t, ok)
	require.Equal(t, "ocx1:", prefix)

	for _, native := range []string{"gAAAAABp5s-native-fernet", "enc_123", "blob", ""} {
		_, synthetic := detectOpenAISyntheticCompactionPrefix(native)
		require.False(t, synthetic, "must not flag %q as synthetic", native)
	}

	sseS2C2 := []byte(`{"type":"response.output_item.done","item":{"id":"cmp_s2","type":"compaction","encrypted_content":"` + s2c2Val + `"}}`)
	match, found := inspectOpenAISyntheticCompactionInSSEFrame(sseS2C2, "response.output_item.done")
	require.True(t, found)
	require.Equal(t, "s2c2.", match.Prefix)
	require.Equal(t, "cmp_s2", match.ItemID)

	jsonOCX1 := []byte(`{"id":"resp_o","output":[{"id":"cmp_o","type":"compaction","encrypted_content":"` + ocx1Val + `"}]}`)
	match, found = inspectOpenAISyntheticCompactionInJSON(jsonOCX1)
	require.True(t, found)
	require.Equal(t, "ocx1:", match.Prefix)
	require.Equal(t, "cmp_o", match.ItemID)

	// Compact probe extra updates record synthetic warning without marking unsupported.
	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	synUpdates := buildOpenAICompactProbeExtraUpdates(&http.Response{StatusCode: http.StatusOK}, jsonOCX1, nil, true, now)
	require.Equal(t, true, synUpdates["openai_compact_supported"])
	require.Equal(t, "ocx1:", synUpdates["openai_compact_synthetic_prefix"])
	require.Contains(t, synUpdates["openai_compact_last_error"], "ocx1:")

	nativeJSON := []byte(`{"id":"resp_n","output":[{"id":"cmp_n","type":"compaction","encrypted_content":"gAAAAABnative"}]}`)
	nativeUpdates := buildOpenAICompactProbeExtraUpdates(&http.Response{StatusCode: http.StatusOK}, nativeJSON, nil, true, now)
	require.Equal(t, true, nativeUpdates["openai_compact_supported"])
	require.Equal(t, "", nativeUpdates["openai_compact_synthetic_prefix"])
	require.Equal(t, "", nativeUpdates["openai_compact_last_error"])
}

func TestOpenAISyntheticCompactionSIWCSchedulingAndNonFlapping(t *testing.T) {
	// compaction_trigger extracts NativeCompaction only (not UnsupportedInput).
	v2CompactBody := []byte(`{"model":"gpt-6.3-astra","stream":true,"input":[{"type":"message","role":"user","content":"hi"},{"type":"compaction_trigger"}]}`)
	require.Equal(t, OpenAISIWCCapabilityNativeCompaction, ExtractOpenAISIWCRequiredCapabilities(v2CompactBody))

	// Normal follow-up turn carrying a compaction history item requires mask 0.
	normalBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"compaction","encrypted_content":"gAAAAAB1"},{"type":"message","role":"user","content":"continue"}]}`)
	require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractOpenAISIWCRequiredCapabilities(normalBody))

	// Unrelated SIWC error never infers NativeCompaction from reqMask.
	inferred := inferOpenAISIWCUnsupportedCapabilities(
		OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityItemReference,
		[]byte(`{"error":{"code":"codex_unsupported_capability","message":"item_reference is not supported"}}`),
	)
	require.Zero(t, inferred&OpenAISIWCCapabilityNativeCompaction)
	require.NotZero(t, inferred&OpenAISIWCCapabilityItemReference)

	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(119)
	const sessionHash = "compaction-sticky-session"
	const cacheKey = "openai:" + sessionHash

	accSynthetic := Account{
		ID:          34910,
		Name:        "synthetic",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accNative := Account{
		ID:          34999,
		Name:        "native",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accountRepo := &multimodalSchedulerTestRepo{
		schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accSynthetic, accNative}},
		extraRepo:                      newMultimodalProbeTestAccountRepo(accSynthetic, accNative),
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	cache := newStubSIWCRedisGatewayCache(map[string]int64{cacheKey: accSynthetic.ID})
	svc := &OpenAIGatewayService{
		accountRepo:      accountRepo,
		cache:            cache,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}

	// Mark accSynthetic as synthetic compaction.
	svc.RecordOpenAISyntheticCompaction(context.Background(), &accSynthetic, "gpt-6.2-sol", "gpt-6.2-sol", openAISyntheticCompactionMatch{
		Prefix: "s2c2.", ItemID: "cmp_1", EncryptedLen: 200,
	})
	require.Equal(t, OpenAISIWCCapabilityNativeCompaction, svc.lookupAccountSIWCUnsupportedMask(context.Background(), accSynthetic.ID))
	require.Equal(t, uint32(OpenAISIWCCapabilityNativeCompaction), cache.siwcMap[accSynthetic.ID])

	// ObserveOpenAISIWCCapabilitySuccess must NOT clear NativeCompaction on HTTP 200
	// (prevents flapping on mixed pools), while still clearing unrelated bits.
	svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityItemReference, time.Now())
	compactCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityItemReference)
	svc.ObserveOpenAISIWCCapabilitySuccess(compactCtx, &accSynthetic)
	remaining := svc.lookupAccountSIWCUnsupportedMask(context.Background(), accSynthetic.ID)
	require.NotZero(t, remaining&OpenAISIWCCapabilityNativeCompaction, "NativeCompaction must not self-clear on HTTP 200")
	require.Zero(t, remaining&OpenAISIWCCapabilityItemReference, "other SIWC bits should still self-heal")

	// End-to-end scheduler preference: explicit v2 compact evicts sticky accSynthetic
	// and routes to priority-50 accNative.
	v2Ctx := WithOpenAISIWCRequiredCapabilities(context.Background(), v2CompactBody)
	selCompact, _, err := svc.SelectAccountWithScheduler(v2Ctx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
	require.NoError(t, err)
	require.Equal(t, accNative.ID, selCompact.Account.ID)

	// Legacy compact mask also prefers accNative over priority-1 accSynthetic.
	legacyCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction)
	selLegacy, _, err := svc.SelectAccountWithScheduler(legacyCtx, &groupID, "", "fresh-legacy-compact", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
	require.NoError(t, err)
	require.Equal(t, accNative.ID, selLegacy.Account.ID)

	// Normal non-compact turn still routes to priority-1 accSynthetic.
	normalCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), normalBody)
	selNormal, _, err := svc.SelectAccountWithScheduler(normalCtx, &groupID, "", "fresh-normal", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accSynthetic.ID, selNormal.Account.ID)

	// Fail-open when EVERY account in the group is marked synthetic (never 503).
	svc.RecordOpenAISyntheticCompaction(context.Background(), &accNative, "gpt-6.2-sol", "gpt-6.2-sol", openAISyntheticCompactionMatch{
		Prefix: "ocx1:", ItemID: "cmp_2", EncryptedLen: 150,
	})
	selFailOpen, _, err := svc.SelectAccountWithScheduler(v2Ctx, &groupID, "", "fresh-fail-open", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
	require.NoError(t, err)
	require.NotNil(t, selFailOpen.Account)

	// Explicit probe clear removes NativeCompaction without erasing AudioVideo.
	svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityAudioVideo, time.Now())
	cache.siwcMap[accSynthetic.ID] = uint32(OpenAISIWCCapabilityNativeCompaction | OpenAISIWCCapabilityAudioVideo)
	svc.ClearOpenAISyntheticCompaction(context.Background(), accSynthetic.ID)
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, svc.lookupAccountSIWCUnsupportedMask(context.Background(), accSynthetic.ID))
	require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[accSynthetic.ID])
}

func TestOpenAISyntheticCompactionReactiveRecoveryAndGzipBombDefense(t *testing.T) {
	s2c2Summary := "## Current progress\nToken: ALPHA-99\n保持中文上下文"
	s2c2Payload, err := json.Marshal(map[string]any{
		"summary": s2c2Summary,
		"carry":   []any{map[string]any{"role": "user", "content": "old"}},
	})
	require.NoError(t, err)
	s2c2Encrypted := encodeTestS2C2(t, s2c2Payload)
	ocx1Encrypted := encodeTestOCX1("## Current progress\nToken: BETA-42\x00\x07")

	t.Run("account_failover_does_not_mutate_synthetic_compaction_proactively", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"compaction","id":"cmp_1","encrypted_content":"` + s2c2Encrypted + `"},{"type":"message","role":"user","content":"what is token?"}]}`)
		out, changed, err := SanitizeOpenAIAccountFailoverEncryptedContent(body)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, s2c2Encrypted, gjson.GetBytes(out, "input.0.encrypted_content").String())
	})

	t.Run("reactive_strip_recovers_s2c2_and_ocx1_into_assistant_summary_messages", func(t *testing.T) {
		reqBody := map[string]any{
			"model": "gpt-6.3-astra",
			"input": []any{
				map[string]any{"type": "compaction", "id": "cmp_s2", "encrypted_content": s2c2Encrypted},
				map[string]any{"type": "compaction_summary", "id": "cmp_ox", "encrypted_content": ocx1Encrypted},
				map[string]any{"type": "compaction", "id": "cmp_native", "encrypted_content": "gAAAAABopaque"},
				map[string]any{"type": "message", "role": "user", "content": "what are the tokens?"},
			},
		}
		require.True(t, stripOpenAIUnhydratableEncryptedContent(reqBody))
		input, ok := reqBody["input"].([]any)
		require.True(t, ok)
		require.Len(t, input, 3, "s2c2 and ocx1 recover to messages, opaque native drops, user message kept")

		first, ok := input[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "message", first["type"])
		require.Equal(t, "assistant", first["role"])
		_, hasEnc := first["encrypted_content"]
		require.False(t, hasEnc)
		firstContent := first["content"].([]any)[0].(map[string]any)
		require.Equal(t, "output_text", firstContent["type"])
		require.Contains(t, firstContent["text"], "ALPHA-99")
		require.Contains(t, firstContent["text"], "保持中文上下文")

		second := input[1].(map[string]any)
		secondText := second["content"].([]any)[0].(map[string]any)["text"].(string)
		require.Contains(t, secondText, "BETA-42")
		require.NotContains(t, secondText, "\x00")
		require.NotContains(t, secondText, "\x07")
	})

	t.Run("lineage_raw_and_replay_paths_recover_deterministically", func(t *testing.T) {
		raw := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"compaction","id":"cmp_1","encrypted_content":"` + s2c2Encrypted + `"},{"type":"message","role":"user","content":"next"}]}`)
		digests := collectOpenAIEncryptedContentDigestsRaw(raw)
		require.Len(t, digests, 1)
		invalid := map[string]struct{}{digests[0]: {}}

		rebuilt, count, err := stripOpenAIInvalidEncryptedContentRaw(raw, invalid)
		require.NoError(t, err)
		require.Equal(t, 1, count)
		require.Equal(t, "message", gjson.GetBytes(rebuilt, "input.0.type").String())
		require.Equal(t, "assistant", gjson.GetBytes(rebuilt, "input.0.role").String())
		require.Contains(t, gjson.GetBytes(rebuilt, "input.0.content.0.text").String(), "ALPHA-99")

		replayItems := []json.RawMessage{
			json.RawMessage(`{"type":"compaction","id":"cmp_1","encrypted_content":"` + ocx1Encrypted + `"}`),
			json.RawMessage(`{"type":"message","role":"user","content":"next"}`),
		}
		oxInvalid := map[string]struct{}{openAIEncryptedContentDigest(ocx1Encrypted): {}}
		nextReplay, replayCount := stripOpenAIInvalidEncryptedContentFromReplayItems(replayItems, oxInvalid)
		require.Equal(t, 1, replayCount)
		require.Len(t, nextReplay, 2)
		require.Equal(t, "message", gjson.GetBytes(nextReplay[0], "type").String())
		require.Contains(t, gjson.GetBytes(nextReplay[0], "content.0.text").String(), "BETA-42")
	})

	t.Run("gzip_bomb_and_malformed_payloads_safely_fall_back_to_drop", func(t *testing.T) {
		// 5 MiB of zeros compresses to ~5 KiB, well under raw cap, but exceeds
		// maxSyntheticCompactionDecodedBytes (128 KiB).
		bomb := encodeTestS2C2(t, bytes.Repeat([]byte("A"), 5<<20))
		require.Less(t, len(bomb), maxSyntheticCompactionRawBytes)
		_, ok := decodeOpenAISyntheticCompactionSummary(bomb)
		require.False(t, ok, "gzip bomb must be rejected")

		badCases := []string{
			bomb,
			"s2c2.not-valid-base64!!!",
			"s2c2." + base64.RawURLEncoding.EncodeToString([]byte("not-gzip")),
			encodeTestS2C2(t, []byte(`not json`)),
			encodeTestS2C2(t, []byte(`{"summary":"   "}`)),
			"ocx1:" + base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0xfd}),
			"ocx1:" + strings.Repeat("A", maxSyntheticCompactionRawBytes+16),
			"gAAAAABofficial-opaque",
		}
		for _, tc := range badCases {
			next, changed, keep := sanitizeEncryptedReasoningInputItem(map[string]any{
				"type":              "compaction",
				"encrypted_content": tc,
			}, true)
			require.True(t, changed)
			require.False(t, keep, "malformed/oversized payload must fall back to drop")
			require.Nil(t, next)
		}
	})
}
