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

	"github.com/Wei-Shaw/sub2api/internal/config"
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
		require.Same(t, unsafe.SliceData(delta), unsafe.SliceData(got))
	})

	t.Run("sanitizes_cancelled_snapshot_and_multiline_sse_data", func(t *testing.T) {
		cancelled := []byte(`{"type":"response.cancelled","response":{"id":"resp_cancel","output":[{"id":"cmp_c","type":"compaction","encrypted_content":"gAAAAABc","metadata":{"turn_id":"tc"}}]}}`)
		gotCancelled, changed := sanitizeOpenAICompactionSSEDataForClient(cancelled, "response.cancelled")
		require.True(t, changed)
		require.False(t, gjson.GetBytes(gotCancelled, "response.output.0.metadata").Exists())
		require.Equal(t, "gAAAAABc", gjson.GetBytes(gotCancelled, "response.output.0.encrypted_content").String())

		// Split JSON across two data: lines inside one SSE event.
		splitSSE := []byte("event: response.output_item.done\n" +
			"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"cmp_split\",\"type\":\"compaction\",\n" +
			"data: \"encrypted_content\":\"gAAAAABsplit\",\"metadata\":{\"turn_id\":\"ts\"}}}\n\n")
		gotSplit, splitChanged := sanitizeOpenAICompactionSSEBodyForClient(splitSSE)
		require.True(t, splitChanged)
		require.NotContains(t, string(gotSplit), `"metadata"`)
		require.Contains(t, string(gotSplit), "gAAAAABsplit")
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

	// Bare output_item.added placeholder without encrypted_content must not
	// report native payload confirmation or wipe openai_compact_synthetic_prefix.
	placeholderSSE := []byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"cmp_add\",\"type\":\"compaction\"}}\n\n")
	require.False(t, openAICompactProbeHasNativeEncryptedContent(placeholderSSE))
	placeholderUpdates := buildOpenAICompactProbeExtraUpdates(&http.Response{StatusCode: http.StatusOK}, placeholderSSE, nil, true, now)
	require.Equal(t, true, placeholderUpdates["openai_compact_supported"])
	_, clearedPrefix := placeholderUpdates["openai_compact_synthetic_prefix"]
	require.False(t, clearedPrefix, "placeholder without encrypted_content must not clear synthetic prefix")

	nativeJSON := []byte(`{"id":"resp_n","output":[{"id":"cmp_n","type":"compaction","encrypted_content":"gAAAAABnative"}]}`)
	require.True(t, openAICompactProbeHasNativeEncryptedContent(nativeJSON))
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

	// Explicit compaction_trigger rejection still records NativeCompaction without poisoning Multimodal.
	inferredTrigger := inferOpenAISIWCUnsupportedCapabilities(
		OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityMultimodal,
		[]byte(`{"error":{"code":"codex_unsupported_capability","message":"Unsupported input item type: compaction_trigger"}}`),
	)
	require.Equal(t, OpenAISIWCCapabilityNativeCompaction, inferredTrigger)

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

	// Multi-replica Redis RMW: sibling replica's AudioVideo/Multimodal bit in
	// Redis must be preserved (and merged locally) when this replica writes NativeCompaction.
	cache.siwcMap[accSynthetic.ID] = uint32(OpenAISIWCCapabilityAudioVideo)
	svc.RecordOpenAISyntheticCompaction(context.Background(), &accSynthetic, "gpt-6.2-sol", "gpt-6.2-sol", openAISyntheticCompactionMatch{
		Prefix: "s2c2.", ItemID: "cmp_1", EncryptedLen: 200,
	})
	require.Equal(t, OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityAudioVideo, svc.lookupAccountSIWCUnsupportedMask(context.Background(), accSynthetic.ID))
	require.Equal(t, uint32(OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityAudioVideo), cache.siwcMap[accSynthetic.ID])

	// ObserveOpenAISIWCCapabilitySuccess must NOT clear NativeCompaction on HTTP 200
	// (prevents flapping on mixed pools), while still clearing unrelated bits.
	svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityItemReference, time.Now())
	compactCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityItemReference)
	svc.ObserveOpenAISIWCCapabilitySuccess(compactCtx, &accSynthetic)
	remaining := svc.lookupAccountSIWCUnsupportedMask(context.Background(), accSynthetic.ID)
	require.NotZero(t, remaining&OpenAISIWCCapabilityNativeCompaction, "NativeCompaction must not self-clear on HTTP 200")
	require.Zero(t, remaining&OpenAISIWCCapabilityItemReference, "other SIWC bits should still self-heal")

	// Active sticky session already living on accSynthetic MUST stay on its
	// encrypted-history & prompt-cache owner during compaction instead of being
	// evicted mid-conversation onto another vendor (which causes 400/409
	// account-bound encrypted-history failures).
	v2Ctx := WithOpenAISIWCRequiredCapabilities(context.Background(), v2CompactBody)
	selStickyCompact, _, err := svc.SelectAccountWithScheduler(v2Ctx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
	require.NoError(t, err)
	require.Equal(t, accSynthetic.ID, selStickyCompact.Account.ID)
	require.Equal(t, accSynthetic.ID, cache.sessionBindings[cacheKey], "soft NativeCompaction preference must not delete active sticky binding")

	// Hard SIWC capabilities (e.g. AudioVideo) MUST still evict sticky off
	// accSynthetic even when combined with NativeCompaction.
	hardAndCompactCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityAudioVideo)
	selHardEvict, _, err := svc.SelectAccountWithScheduler(hardAndCompactCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
	require.NoError(t, err)
	require.Equal(t, accNative.ID, selHardEvict.Account.ID)

	// Fresh / unpinned v2 compact still prefers clean accNative over priority-1 accSynthetic.
	selFreshV2, _, err := svc.SelectAccountWithScheduler(v2Ctx, &groupID, "", "fresh-v2-compact", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
	require.NoError(t, err)
	require.Equal(t, accNative.ID, selFreshV2.Account.ID)

	// Legacy compact mask also prefers accNative over priority-1 accSynthetic when unpinned.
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
		firstContentSlice, ok := first["content"].([]any)
		require.True(t, ok)
		require.Len(t, firstContentSlice, 1)
		firstContent, ok := firstContentSlice[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "output_text", firstContent["type"])
		require.Contains(t, firstContent["text"], "ALPHA-99")
		require.Contains(t, firstContent["text"], "保持中文上下文")

		second, ok := input[1].(map[string]any)
		require.True(t, ok)
		secondContentSlice, ok := second["content"].([]any)
		require.True(t, ok)
		require.Len(t, secondContentSlice, 1)
		secondPart, ok := secondContentSlice[0].(map[string]any)
		require.True(t, ok)
		secondText, ok := secondPart["text"].(string)
		require.True(t, ok)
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
			"ocx1:YQ=====",
			"ocx1:YQ=A",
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
		// Valid padded ("YQ==") and unpadded ("YQ") base64 remain accepted.
		sPadded, okPadded := decodeOpenAISyntheticCompactionSummary("ocx1:YQ==")
		require.True(t, okPadded)
		require.Equal(t, "a", sPadded)
		sUnpadded, okUnpadded := decodeOpenAISyntheticCompactionSummary("ocx1:YQ")
		require.True(t, okUnpadded)
		require.Equal(t, "a", sUnpadded)
	})

	t.Run("per_request_budget_caps_multi_item_bomb_amplification", func(t *testing.T) {
		items := make([]any, 0, 20)
		for i := 0; i < 12; i++ {
			items = append(items, map[string]any{
				"type":              "compaction",
				"id":                "cmp_many",
				"encrypted_content": s2c2Encrypted,
			})
		}
		items = append(items, map[string]any{"type": "message", "role": "user", "content": "final"})
		reqBody := map[string]any{"model": "gpt-6.3-astra", "input": items}
		require.True(t, stripOpenAIUnhydratableEncryptedContent(reqBody))
		out, ok := reqBody["input"].([]any)
		require.True(t, ok)
		// Only maxSyntheticCompactionRecoveryItemsReq (4) items recovered; remaining 8 dropped, plus 1 user message = 5.
		require.Len(t, out, maxSyntheticCompactionRecoveryItemsReq+1)
		firstOut, ok := out[0].(map[string]any)
		require.True(t, ok)
		lastOut, ok := out[len(out)-1].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "message", firstOut["type"])
		require.Equal(t, "user", lastOut["role"])
	})
}

func TestOpenAICompactionSinglePassStripAndCacheInvariants(t *testing.T) {
	t.Run("single_pass_strips_500_compaction_items_linearly", func(t *testing.T) {
		var sb strings.Builder
		_, _ = sb.WriteString(`{"model":"gpt-6.3-astra","input":[`)
		for i := 0; i < 500; i++ {
			if i > 0 {
				_ = sb.WriteByte(',')
			}
			_, _ = sb.WriteString(`{"type":"compaction","id":"cmp_x","encrypted_content":"gAAAAABpayload","metadata":{"turn_id":"t"},"internal_chat_message_metadata_passthrough":{"turn_id":"t"}}`)
		}
		_, _ = sb.WriteString(`]}`)
		body := []byte(sb.String())

		out, changed, err := sanitizeOpenAICompactionInputMetadataBodyCtx(nil, body)
		require.NoError(t, err)
		require.True(t, changed)
		require.NotContains(t, string(out), `"metadata"`)
		require.NotContains(t, string(out), `"internal_chat_message_metadata_passthrough"`)
		require.Equal(t, 500, len(gjson.GetBytes(out, "input").Array()))
	})

	t.Run("auto_detect_off_log_throttle_does_not_hide_redis_bits", func(t *testing.T) {
		c := newOpenAISIWCCapabilityCache(time.Hour)
		now := time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC)
		_, sync1, log1 := c.recordSyntheticCompaction(42, false, now, time.Minute)
		require.False(t, sync1)
		require.True(t, log1)
		_, sync2, log2 := c.recordSyntheticCompaction(42, false, now.Add(10*time.Second), time.Minute)
		require.False(t, sync2)
		require.False(t, log2)
		// Capability lookup must still report cache miss (hit=false), not a confirmed Redis miss.
		_, hit := c.get(42, now.Add(10*time.Second))
		require.False(t, hit)
	})

	t.Run("unrelated_failure_does_not_renew_native_compaction_expiry", func(t *testing.T) {
		c := newOpenAISIWCCapabilityCache(time.Hour)
		t0 := time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC)
		c.recordSyntheticCompaction(99, true, t0, time.Minute)
		// 59 minutes later, an unrelated AudioVideo failure arrives.
		c.recordUnsupported(99, OpenAISIWCCapabilityAudioVideo, t0.Add(59*time.Minute))
		// At t0+61m, NativeCompaction must have expired while AudioVideo remains active.
		mask, hit := c.get(99, t0.Add(61*time.Minute))
		require.True(t, hit)
		require.Equal(t, OpenAISIWCCapabilityAudioVideo, mask)
	})

	t.Run("pinned_file_context_excludes_native_compaction_veto_only", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		acc := &Account{ID: 777, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
		svc.getOpenAISIWCCapabilityCache().recordUnsupported(acc.ID, OpenAISIWCCapabilityNativeCompaction, time.Now())

		compactCtx := svc.withOpenAISIWCCapabilityGate(WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction))
		vetoed, _ := svc.openAISIWCCapabilityVetoReason(compactCtx, acc)
		require.True(t, vetoed)

		pinnedCtx := withoutOpenAISIWCCapabilityMask(compactCtx, OpenAISIWCCapabilityNativeCompaction)
		vetoedPinned, _ := svc.openAISIWCCapabilityVetoReason(pinnedCtx, acc)
		require.False(t, vetoedPinned, "pinned file owner must not be rejected solely for NativeCompaction")

		// Other capabilities (e.g. VideoRead) still veto on the pinned context.
		svc.getOpenAISIWCCapabilityCache().recordUnsupported(acc.ID, OpenAISIWCCapabilityVideoRead, time.Now())
		videoCompactCtx := svc.withOpenAISIWCCapabilityGate(WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityVideoRead))
		pinnedVideoCtx := withoutOpenAISIWCCapabilityMask(videoCompactCtx, OpenAISIWCCapabilityNativeCompaction)
		vetoedVideo, _ := svc.openAISIWCCapabilityVetoReason(pinnedVideoCtx, acc)
		require.True(t, vetoedVideo, "pinned file must still enforce non-compaction capabilities")
	})

	t.Run("advanced_scheduler_and_profit_control_keep_sticky_owner_on_native_compaction", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

		groupID := int64(109)
		const stickyHash = "adv-compact-sticky"
		const stickyKey = "openai:" + stickyHash

		accSynthetic := Account{
			ID:          34763,
			Name:        "primary-synthetic",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    5,
			Concurrency: 100,
			GroupIDs:    []int64{groupID},
		}
		accNative := Account{
			ID:          30772,
			Name:        "backup-native",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    500000,
			Concurrency: 100,
			GroupIDs:    []int64{groupID},
		}
		accountRepo := &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accSynthetic, accNative}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accSynthetic, accNative),
		}
		settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
			values: map[string]string{
				openAIAdvancedSchedulerSettingKey:           "true",
				SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
			},
		}
		cache := newStubSIWCRedisGatewayCache(map[string]int64{stickyKey: accSynthetic.ID})
		svc := &OpenAIGatewayService{
			accountRepo:      accountRepo,
			cache:            cache,
			rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
		}
		svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityNativeCompaction, time.Now())

		compactCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction)
		selSticky, dec, err := svc.SelectAccountWithScheduler(compactCtx, &groupID, "", stickyHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accSynthetic.ID, selSticky.Account.ID)
		require.True(t, dec.StickySessionHit)
		require.Equal(t, accSynthetic.ID, cache.sessionBindings[stickyKey])

		// Profit-control sticky preservation must not yield solely for NativeCompaction.
		gatedCompactCtx := svc.withOpenAISIWCCapabilityGate(compactCtx)
		require.False(t, svc.stickySessionShouldYieldToFailover(gatedCompactCtx, accSynthetic.ID))

		// Fresh unpinned compaction in advanced scheduler still prefers clean accNative.
		selFresh, _, err := svc.SelectAccountWithScheduler(compactCtx, &groupID, "", "adv-fresh-compact", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accNative.ID, selFresh.Account.ID)

		// Hard SIWC capability (VideoRead) still evicts sticky in advanced scheduler and profit control.
		svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityVideoRead, time.Now())
		hardCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction|OpenAISIWCCapabilityVideoRead)
		require.True(t, svc.stickySessionShouldYieldToFailover(svc.withOpenAISIWCCapabilityGate(hardCtx), accSynthetic.ID))
		selHard, _, err := svc.SelectAccountWithScheduler(hardCtx, &groupID, "", stickyHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accNative.ID, selHard.Account.ID)
	})

	t.Run("legacy_load_batch_layer1_sticky_keeps_owner_on_native_compaction", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

		groupID := int64(109)
		const stickyHash = "lb-compact-sticky"
		const stickyKey = "openai:" + stickyHash

		accSynthetic := Account{
			ID:          34763,
			Name:        "primary-synthetic",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    5,
			Concurrency: 100,
			GroupIDs:    []int64{groupID},
		}
		accNative := Account{
			ID:          30772,
			Name:        "backup-native",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    500000,
			Concurrency: 100,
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
		cache := newStubSIWCRedisGatewayCache(map[string]int64{stickyKey: accSynthetic.ID})
		concurrencySvc := NewConcurrencyService(&schedulerTestConcurrencyCache{})
		svc := &OpenAIGatewayService{
			accountRepo:        accountRepo,
			cache:              cache,
			concurrencyService: concurrencySvc,
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					Scheduling: config.GatewaySchedulingConfig{
						LoadBatchEnabled: true,
					},
				},
			},
			rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
		}
		svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityNativeCompaction, time.Now())

		compactCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction)
		selSticky, _, err := svc.SelectAccountWithScheduler(compactCtx, &groupID, "", stickyHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accSynthetic.ID, selSticky.Account.ID)
		require.Equal(t, accSynthetic.ID, cache.sessionBindings[stickyKey], "Layer 1 load-batch sticky must not be deleted for NativeCompaction")
		if selSticky.ReleaseFunc != nil {
			selSticky.ReleaseFunc()
		}

		// Fresh unpinned compact in load-batch mode still prefers clean accNative.
		selFresh, _, err := svc.SelectAccountWithScheduler(compactCtx, &groupID, "", "lb-fresh-compact", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accNative.ID, selFresh.Account.ID)
		if selFresh.ReleaseFunc != nil {
			selFresh.ReleaseFunc()
		}
	})

	t.Run("sticky_weighted_primary_fallback_and_previous_response_keep_owner_on_native_compaction", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

		groupID := int64(109)
		const stickyHash = "sw-compact-sticky"
		const stickyKey = "openai:" + stickyHash
		const prevRespID = "resp_prev_compact_owner"

		accSynthetic := Account{
			ID:          34763,
			Name:        "primary-synthetic",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    5,
			Concurrency: 100,
			GroupIDs:    []int64{groupID},
		}
		accNative := Account{
			ID:          30772,
			Name:        "backup-native",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Priority:    500000,
			Concurrency: 100,
			GroupIDs:    []int64{groupID},
		}
		accountRepo := &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accSynthetic, accNative}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accSynthetic, accNative),
		}
		settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
			values: map[string]string{
				openAIAdvancedSchedulerSettingKey:                      "true",
				SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled: "true",
				SettingKeyOpenAICapabilityAutoDetectEnabled:            "true",
			},
		}
		cache := newStubSIWCRedisGatewayCache(map[string]int64{stickyKey: accSynthetic.ID})
		wsStore := NewOpenAIWSStateStore(nil)
		require.NoError(t, wsStore.BindResponseAccount(context.Background(), groupID, prevRespID, accSynthetic.ID, time.Hour))
		concurrencySvc := NewConcurrencyService(&schedulerTestConcurrencyCache{})
		svc := &OpenAIGatewayService{
			accountRepo:        accountRepo,
			cache:              cache,
			concurrencyService: concurrencySvc,
			openaiWSStateStore: wsStore,
			rateLimitService:   &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
		}
		svc.getOpenAISIWCCapabilityCache().recordUnsupported(accSynthetic.ID, OpenAISIWCCapabilityNativeCompaction, time.Now())

		compactCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityNativeCompaction)

		// 1. StickyWeighted primary selection keeps sticky accSynthetic through fresh + DB rechecks.
		selWeighted, decWeighted, err := svc.SelectAccountWithScheduler(compactCtx, &groupID, "", stickyHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accSynthetic.ID, selWeighted.Account.ID)
		require.True(t, decWeighted.StickySessionHit)
		require.Equal(t, accSynthetic.ID, cache.sessionBindings[stickyKey])
		if selWeighted.ReleaseFunc != nil {
			selWeighted.ReleaseFunc()
		}

		// 2. tryFallbackToWeightedSticky keeps accSynthetic and MUST NOT delete sticky binding.
		sched, ok := svc.getOpenAIAccountScheduler(compactCtx).(*defaultOpenAIAccountScheduler)
		require.True(t, ok)
		gatedCompactCtx := svc.withOpenAISIWCCapabilityGate(compactCtx)
		fbSel, err := sched.tryFallbackToWeightedSticky(gatedCompactCtx, &OpenAIAccountScheduleRequest{
			GroupID:         &groupID,
			Platform:        PlatformOpenAI,
			SessionHash:     stickyHash,
			StickyAccountID: accSynthetic.ID,
			StickyWeighted:  true,
			RequestedModel:  "gpt-6.3-astra",
			RequireCompact:  true,
		})
		require.NoError(t, err)
		require.NotNil(t, fbSel)
		require.Equal(t, accSynthetic.ID, fbSel.Account.ID)
		require.Equal(t, accSynthetic.ID, cache.sessionBindings[stickyKey], "tryFallbackToWeightedSticky must not delete active sticky binding for NativeCompaction")
		if fbSel.ReleaseFunc != nil {
			fbSel.ReleaseFunc()
		}

		// 3. previous_response_id owner selection (non-movable) keeps accSynthetic on NativeCompaction.
		settingRepo.values[SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled] = "false"
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		selPrev, decPrev, err := svc.SelectAccountWithScheduler(compactCtx, &groupID, prevRespID, "", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, true)
		require.NoError(t, err)
		require.Equal(t, accSynthetic.ID, selPrev.Account.ID)
		require.True(t, decPrev.StickyPreviousHit)
		if selPrev.ReleaseFunc != nil {
			selPrev.ReleaseFunc()
		}
	})
}
