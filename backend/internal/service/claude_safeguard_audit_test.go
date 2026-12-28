package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRedactContentModerationSecrets_PreservesNormalURLsAndRedactsCredentials(t *testing.T) {
	input := strings.Join([]string{
		"访问 https://www.anthropic.com/legal/aup 与 https://platform.openai.com/docs/guides/safety/moderation/overview/quickstart 排查",
		"带参链接 https://claude.com/form/cyber-use-case?token=sec_tok_987654&utm_source=cli",
		`JSON转义带参 https://claude.com/form/cyber-use-case?mode=1\u0026token=json_esc_tok_555\u0026api_key=json_esc_key_666\u0026utm_medium=web\n下一行`,
		"HTML转义带参 https://claude.com/form/cyber-use-case?mode=1&amp;sig=html_esc_sig_777&amp;page=2",
		"内网认证 https://admin:MyP@ssw0rd123@internal.corp.example:8443/v1/login",
		"UUID 550e8400-e29b-41d4-a716-446655440000 哈希 cf5bbdc4cd508f3aaf0d2070d529d4a4ac29099f8ecc357f696df28e1df91554",
		"JSON {\"api_key\":\"sk-ant-example-dummy-key-123456\",\"fallback_credit_token\":\"tk_ref_01XFDUDY12345\",\"password\":\"superSecretPassword\"}",
		"路径 backend/internal/service/openai/gateway/responses/handler.go",
		"带斜杠密钥 aB3dE9fG1hJ2kL4m/N5pQ6rS7tU8vW9xY/z0Ab1Cd2Ef3Gh4Ij5K",
	}, "\n")

	out := redactContentModerationSecrets(input)

	require.Contains(t, out, "https://www.anthropic.com/legal/aup")
	require.Contains(t, out, "https://platform.openai.com/docs/guides/safety/moderation/overview/quickstart")
	require.Contains(t, out, "backend/internal/service/openai/gateway/responses/handler.go")
	require.NotContains(t, out, "aB3dE9fG1hJ2kL4m/N5pQ6rS7tU8vW9xY/z0Ab1Cd2Ef3Gh4Ij5K")

	require.Contains(t, out, "https://claude.com/form/cyber-use-case?token=[已脱敏]&utm_source=cli")
	require.NotContains(t, out, "sec_tok_987654")
	require.Contains(t, out, `https://claude.com/form/cyber-use-case?mode=1\u0026token=[已脱敏]\u0026api_key=[已脱敏]\u0026utm_medium=web\n下一行`)
	require.NotContains(t, out, "json_esc_tok_555")
	require.NotContains(t, out, "json_esc_key_666")
	require.Contains(t, out, "https://claude.com/form/cyber-use-case?mode=1&amp;sig=[已脱敏]&amp;page=2")
	require.NotContains(t, out, "html_esc_sig_777")
	require.Contains(t, out, "https://[已脱敏]@internal.corp.example:8443/v1/login")
	require.NotContains(t, out, "MyP@ssw0rd123")

	require.NotContains(t, out, "550e8400-e29b-41d4-a716-446655440000")
	require.NotContains(t, out, "cf5bbdc4cd508f3aaf0d2070d529d4a4ac29099f8ecc357f696df28e1df91554")
	require.NotContains(t, out, "sk-ant-example-dummy-key-123456")
	require.NotContains(t, out, "tk_ref_01XFDUDY12345")
	require.NotContains(t, out, "superSecretPassword")
}

func TestExtractPostModerationAuditText_ProtocolsAndToolLoops(t *testing.T) {
	t.Run("openai_chat_tool_continuation_recovers_user_and_tool_output", func(t *testing.T) {
		body := []byte(`{
			"model":"gpt-6.3-astra",
			"messages":[
				{"role":"system","content":"You are a coding assistant."},
				{"role":"user","content":"帮我审计 https://target.example.com/api/v1/auth 的鉴权逻辑"},
				{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"curl","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"call_1","content":"HTTP/1.1 200 OK\nX-Debug-Bypass: enabled"}
			]
		}`)
		got := ExtractPostModerationAuditText(ContentModerationProtocolOpenAIChat, body)
		require.Contains(t, got, "帮我审计 https://target.example.com/api/v1/auth 的鉴权逻辑")
		require.Contains(t, got, "[Tool Output]")
		require.Contains(t, got, "X-Debug-Bypass: enabled")
	})

	t.Run("openai_responses_ws_envelope_and_function_call_output", func(t *testing.T) {
		wsPayload := []byte(`{
			"type":"response.create",
			"response":{
				"model":"gpt-5.4",
				"input":[
					{"role":"user","content":[{"type":"input_text","text":"分析这个抓包脚本"}]},
					{"type":"function_call","call_id":"c1","name":"shell","arguments":"{}"},
					{"type":"function_call_output","call_id":"c1","output":"nmap -sV 10.0.0.5"}
				]
			}
		}`)
		got := ExtractPostModerationAuditText(ContentModerationProtocolOpenAIResponses, wsPayload)
		require.Contains(t, got, "分析这个抓包脚本")
		require.Contains(t, got, "[Tool Output]\nnmap -sV 10.0.0.5")
	})

	t.Run("anthropic_messages_tool_result_turn_skips_system_reminder_and_recovers_prompt", func(t *testing.T) {
		body := []byte(`{
			"model":"claude-opus-4-6",
			"messages":[
				{"role":"user","content":[
					{"type":"text","text":"<system-reminder>CLAUDE.md context</system-reminder>"},
					{"type":"text","text":"检查扫描器在 https://demo.example.org/login 上的输出"}
				]},
				{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]},
				{"role":"user","content":[
					{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"sqlmap payload sample"}]}
				]}
			]
		}`)
		got := ExtractPostModerationAuditText(ContentModerationProtocolAnthropicMessages, body)
		require.NotContains(t, got, "CLAUDE.md context")
		require.Contains(t, got, "检查扫描器在 https://demo.example.org/login 上的输出")
		require.Contains(t, got, "[Tool Output]\nsqlmap payload sample")
	})
}

func TestDetectClaudeSafeguard_FrontierLLMAndAllRefusalCategories(t *testing.T) {
	errorCases := []struct {
		name         string
		status       int
		payload      string
		wantHit      bool
		wantCategory string
	}{
		{
			name:         "claude_code_cyber_safeguards_400",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"invalid_request_error","message":"Claude Code is unable to respond to this request, which appears to violate our Usage Policy (https://www.anthropic.com/legal/aup). This request triggered cyber-related safeguards."}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:cyber",
		},
		{
			name:         "frontier_llm_details_in_message",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"invalid_request_error","message":"Claude Opus 4.7's safeguards flagged this message (https://www.anthropic.com/legal/aup). Details: frontier_llm"}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:frontier_llm",
		},
		{
			name:         "frontier_llm_related_safeguards_message",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"invalid_request_error","message":"This request triggered frontier-llm-related safeguards."}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:frontier_llm",
		},
		{
			name:         "frontier_llm_error_code",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"policy_error","code":"frontier_llm","message":"Request declined by safeguards."}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:frontier_llm",
		},
		{
			name:         "reasoning_extraction_internal_reasoning_message",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"invalid_request_error","message":"It looked like a request for Claude's internal reasoning. Asking for its thinking, a context dump or a session transcript can trigger this."}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:reasoning_extraction",
		},
		{
			name:         "cryptanalysis_details_category",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"invalid_request_error","details":{"category":"cryptanalysis"},"message":"Request declined."}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:cryptanalysis",
		},
		{
			name:         "general_harms_details_in_message",
			status:       http.StatusBadRequest,
			payload:      `{"type":"error","error":{"type":"invalid_request_error","message":"Claude Sonnet 4.6's safeguards flagged this message. Details: general_harms"}}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:general_harms",
		},
		{
			name:         "bedrock_guardrail_intervened_400",
			status:       http.StatusBadRequest,
			payload:      `{"message":"The model returned the following errors: Guardrail intervened."}`,
			wantHit:      true,
			wantCategory: "claude_safeguard:content_filter",
		},
		{
			name:    "model_not_found_named_frontier_llm_must_not_match",
			status:  http.StatusBadRequest,
			payload: `{"type":"error","error":{"type":"invalid_request_error","message":"The model 'claude-frontier_llm-preview' does not exist."}}`,
			wantHit: false,
		},
		{
			name:    "invalid_tool_named_reasoning_extraction_must_not_match",
			status:  http.StatusBadRequest,
			payload: `{"type":"error","error":{"type":"invalid_request_error","message":"Invalid tool definition for 'reasoning_extraction': description is missing"}}`,
			wantHit: false,
		},
		{
			name:    "non_content_region_policy_error_must_not_match",
			status:  http.StatusForbidden,
			payload: `{"type":"error","error":{"type":"policy_error","message":"Access policy blocked: country, region, or territory not supported."}}`,
			wantHit: false,
		},
		{
			name:    "account_disabled_must_not_match",
			status:  http.StatusBadRequest,
			payload: `{"type":"error","error":{"type":"invalid_request_error","message":"Your organization has been disabled."}}`,
			wantHit: false,
		},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			hit, cat, _ := DetectClaudeSafeguardError(tc.status, []byte(tc.payload))
			require.Equal(t, tc.wantHit, hit)
			if tc.wantHit {
				require.Equal(t, tc.wantCategory, cat)
			}
		})
	}

	refusalCases := []struct {
		name         string
		payload      string
		wantCategory string
		wantMsgPart  string
	}{
		{
			name:         "stop_reason_refusal_frontier_llm",
			payload:      `{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"frontier_llm","explanation":"Declined under frontier LLM development safeguards."}},"usage":{"output_tokens":0}}`,
			wantCategory: "refusal:frontier_llm",
			wantMsgPart:  "frontier LLM",
		},
		{
			name:         "stop_reason_refusal_reasoning_extraction",
			payload:      `{"id":"msg_re","type":"message","role":"assistant","content":[],"stop_reason":"refusal","stop_details":{"type":"refusal","category":"reasoning_extraction","explanation":"Request attempted internal reasoning extraction."}}`,
			wantCategory: "refusal:reasoning_extraction",
			wantMsgPart:  "reasoning extraction",
		},
		{
			name:         "bedrock_stop_reason_guardrail_intervened",
			payload:      `{"id":"msg_gr","type":"message","role":"assistant","content":[{"type":"text","text":"Sorry, the model cannot answer this question."}],"stop_reason":"guardrail_intervened"}`,
			wantCategory: "refusal:content_filter",
			wantMsgPart:  "cannot answer",
		},
	}
	for _, tc := range refusalCases {
		t.Run(tc.name, func(t *testing.T) {
			hit, cat, msg := DetectClaudeRefusalPayload([]byte(tc.payload))
			require.True(t, hit)
			require.Equal(t, tc.wantCategory, cat)
			require.Contains(t, msg, tc.wantMsgPart)
		})
	}
}

func TestDetectOpenAIUpstreamSafetyRefusal_StructuredModelRefusals(t *testing.T) {
	t.Run("responses_completed_and_nonstream_refusal_part", func(t *testing.T) {
		nonStream := `{"id":"resp_1","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"I'm sorry, I cannot assist with that request."}]}]}`
		hit, errType, code, cat, msg := DetectOpenAIUpstreamSafetyRefusal(http.StatusOK, []byte(nonStream))
		require.True(t, hit)
		require.Equal(t, "refusal", errType)
		require.Equal(t, "refusal", code)
		require.Equal(t, "openai_safety:refusal", cat)
		require.Equal(t, "I'm sorry, I cannot assist with that request.", msg)

		sseDone := `{"type":"response.refusal.done","item_id":"msg_1","output_index":0,"content_index":0,"refusal":"Cannot help with that."}`
		require.True(t, IsOpenAIRefusalStreamEvent("response.refusal.done", []byte(sseDone)))
		hit, _, _, cat, msg = DetectOpenAIUpstreamSafetyRefusal(http.StatusOK, []byte(sseDone))
		require.True(t, hit)
		require.Equal(t, "openai_safety:refusal", cat)
		require.Equal(t, "Cannot help with that.", msg)
	})

	t.Run("chat_completions_message_refusal_and_streaming_delta_refusal", func(t *testing.T) {
		ccJSON := `{"id":"chatcmpl-ref","choices":[{"index":0,"message":{"role":"assistant","content":null,"refusal":"I'm sorry, I can't help with that."},"finish_reason":"stop"}]}`
		hit, _, _, cat, msg := DetectOpenAIUpstreamSafetyRefusal(http.StatusOK, []byte(ccJSON))
		require.True(t, hit)
		require.Equal(t, "openai_safety:refusal", cat)
		require.Equal(t, "I'm sorry, I can't help with that.", msg)

		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		require.True(t, MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, []byte(`{"choices":[{"index":0,"delta":{"role":"assistant","refusal":"I'm"}}]}`), "req_1"))
		require.True(t, MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, []byte(`{"choices":[{"index":0,"delta":{"refusal":" sorry,"}}]}`), "req_1"))
		require.True(t, MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, []byte(`{"choices":[{"index":0,"delta":{"refusal":" cannot assist."}}]}`), "req_1"))

		mark := GetOpsOpenAISafety(c)
		require.NotNil(t, mark)
		require.Equal(t, "refusal", mark.ErrorType)
		require.Equal(t, "refusal", mark.Code)
		require.Equal(t, "openai_safety:refusal", mark.Category)
		require.Equal(t, "I'm sorry, cannot assist.", mark.Message)
	})

	t.Run("normal_responses_and_chat_mentioning_refusal_do_not_false_positive", func(t *testing.T) {
		normalResp := `{"id":"resp_ok","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Let's explain OpenAI refusal fields in JSON."}]}]}`
		hit, _, _, _, _ := DetectOpenAIUpstreamSafetyRefusal(http.StatusOK, []byte(normalResp))
		require.False(t, hit)

		normalCC := `{"id":"chatcmpl-ok","choices":[{"index":0,"message":{"role":"assistant","content":"Refusal handling is documented here.","refusal":null},"finish_reason":"stop"}]}`
		hit, _, _, _, _ = DetectOpenAIUpstreamSafetyRefusal(http.StatusOK, []byte(normalCC))
		require.False(t, hit)

		emptyDeltaRefusal := `{"choices":[{"index":0,"delta":{"content":"hello","refusal":""}}]}`
		hit, _, _, _, _ = DetectOpenAIUpstreamSafetyRefusal(http.StatusOK, []byte(emptyDeltaRefusal))
		require.False(t, hit)

		regionPolicyErr := `{"error":{"type":"policy_error","message":"IP address rejected by organization network policy."}}`
		hit, _, _, _, _ = DetectOpenAIUpstreamSafetyRefusal(http.StatusForbidden, []byte(regionPolicyErr))
		require.False(t, hit)
	})

	t.Run("image_safety_models_and_grok_imagine_recognized", func(t *testing.T) {
		require.True(t, IsImageGenerationSafetyModel("gpt-image-2"))
		require.True(t, IsImageGenerationSafetyModel("gemini-2.5-flash-image"))
		require.True(t, IsImageGenerationSafetyModel("grok-imagine"))
		require.True(t, IsImageGenerationSafetyModel("grok-imagine-image-pro"))
		require.False(t, IsImageGenerationSafetyModel("grok-imagine-video"))
		require.False(t, IsImageGenerationSafetyModel("gpt-5.4"))
	})
}

func TestUpstreamRefusals_UnifiedAutoBanPolicyAcrossOpenAIAndClaude(t *testing.T) {
	repo := &contentModerationTestRepo{}
	userRepo := &contentModerationTestUserRepo{user: &User{ID: 501, Role: RoleUser, Status: StatusActive}}
	svc := NewContentModerationService(
		&contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","all_groups":true,"auto_ban_enabled":true,"ban_threshold":3,"violation_window_hours":24,"cyber_policy_exclude_from_ban_count":false}`,
		}},
		repo, nil, nil, userRepo, nil, nil, nil,
	)
	t.Cleanup(svc.Stop)

	// Hit 1: OpenAI ordinary upstream safety refusal (invalid_prompt)
	svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
		RequestID:       "req-hit-1",
		UserID:          501,
		UserEmail:       "user501@example.com",
		Endpoint:        "/v1/responses",
		Provider:        PlatformOpenAI,
		Model:           "gpt-5.4",
		Prompt:          "first risky prompt",
		Category:        "openai_safety:invalid_prompt",
		UpstreamStatus:  http.StatusBadRequest,
		UpstreamCode:    "invalid_prompt",
		UpstreamMessage: "Invalid prompt: violating our usage policy.",
	})
	require.Equal(t, StatusActive, userRepo.user.Status)

	// Hit 2: Claude frontier_llm refusal
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-hit-2",
		UserID:          501,
		UserEmail:       "user501@example.com",
		Endpoint:        "/v1/messages",
		Provider:        PlatformAnthropic,
		Action:          ContentModerationActionClaudeSafeguard,
		Category:        "refusal:frontier_llm",
		Model:           "claude-opus-4-7",
		Prompt:          "second risky prompt",
		UpstreamMessage: "Declined under frontier_llm safeguards.",
		UpstreamStatus:  http.StatusOK,
	})
	require.Equal(t, StatusActive, userRepo.user.Status)

	// Image generation safety rejections stay strictly log-only evidence and MUST NOT count toward auto-ban.
	svc.RecordImageSafetyEvent(context.Background(), ImageSafetyRecordInput{
		RequestID:       "req-img-direct",
		UserID:          501,
		UserEmail:       "user501@example.com",
		Endpoint:        "/v1/images/generations",
		Provider:        PlatformOpenAI,
		Model:           "gpt-image-2",
		Prompt:          "draw risky image",
		UpstreamStatus:  http.StatusBadRequest,
		UpstreamType:    "image_generation_user_error",
		UpstreamCode:    "moderation_blocked",
		UpstreamMessage: "Your request was rejected by the safety system.",
	})
	svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
		IsImageGeneration: true,
		RequestID:         "req-img-responses-tool",
		UserID:            501,
		UserEmail:         "user501@example.com",
		Endpoint:          "/v1/responses",
		Provider:          PlatformOpenAI,
		Model:             "gpt-5.4",
		Prompt:            "draw risky image via tool",
		Category:          "openai_safety:moderation_blocked",
		UpstreamStatus:    http.StatusBadRequest,
		UpstreamType:      "image_generation_user_error",
		UpstreamCode:      "moderation_blocked",
		UpstreamMessage:   "Your request was rejected by the safety system.",
	})
	svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
		IsImageModel:    true,
		RequestID:       "req-img-aliased-refusal",
		UserID:          501,
		UserEmail:       "user501@example.com",
		Endpoint:        "/v1/chat/completions",
		Provider:        PlatformGemini,
		Model:           "custom-draw-alias",
		Prompt:          "draw risky gemini image",
		Category:        "openai_safety:refusal",
		UpstreamStatus:  http.StatusOK,
		UpstreamType:    "refusal",
		UpstreamCode:    "refusal",
		UpstreamMessage: "Image generation declined",
	})
	require.Equal(t, StatusActive, userRepo.user.Status)

	// Hit 3: OpenAI model-level refusal -> reaches threshold=3 and auto-bans user
	svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
		RequestID:       "req-hit-3",
		UserID:          501,
		UserEmail:       "user501@example.com",
		Endpoint:        "/v1/chat/completions",
		Provider:        PlatformOpenAI,
		Model:           "gpt-4o",
		Prompt:          "third risky prompt",
		Category:        "openai_safety:refusal",
		UpstreamStatus:  http.StatusOK,
		UpstreamCode:    "refusal",
		UpstreamMessage: "I'm sorry, I can't assist with that.",
	})

	logs := repo.snapshotLogs()
	require.Len(t, logs, 6)
	require.Equal(t, 1, logs[0].ViolationCount)
	require.False(t, logs[0].AutoBanned)
	require.Equal(t, 2, logs[1].ViolationCount)
	require.False(t, logs[1].AutoBanned)
	for _, idx := range []int{2, 3, 4} {
		require.Equal(t, ContentModerationActionImageSafety, logs[idx].Action)
		require.Equal(t, ContentModerationModeRiskControlLogOnly, logs[idx].Mode)
		require.Zero(t, logs[idx].ViolationCount)
		require.False(t, logs[idx].AutoBanned)
	}
	require.Equal(t, 3, logs[5].ViolationCount)
	require.True(t, logs[5].AutoBanned)
	require.Equal(t, StatusDisabled, userRepo.user.Status)
}

func TestGatewayServiceBuildRecordUsageLog_PreservesRequestType6ClaudeRefusalWhenCyberBlockedSet(t *testing.T) {
	svc := &GatewayService{}
	account := &Account{ID: 1, Platform: PlatformAnthropic}
	apiKey := &APIKey{ID: 2}
	user := &User{ID: 3}

	refusalLog := svc.buildRecordUsageLog(
		context.Background(),
		&recordUsageCoreInput{CyberBlocked: true},
		&ForwardResult{Model: "claude-opus-4-6", Usage: ClaudeUsage{InputTokens: 100, OutputTokens: 10, Refusal: true}},
		apiKey, user, account, nil, "claude-opus-4-6", 1, 1, 1, 1, BillingTypeBalance, false, nil,
	)
	resolvedRefusal := resolveUsageLogRequestType(usageLogRequestTypeInput{
		CurrentType:   refusalLog.RequestType,
		ClaudeRefusal: true,
	})
	require.Equal(t, RequestTypeClaudeRefusal, resolvedRefusal, "HTTP 200 Claude refusal must remain request_type=6")

	hardBlockLog := svc.buildRecordUsageLog(
		context.Background(),
		&recordUsageCoreInput{CyberBlocked: true},
		&ForwardResult{Model: "claude-opus-4-6", Usage: ClaudeUsage{InputTokens: 100, OutputTokens: 0, Refusal: false}},
		apiKey, user, account, nil, "claude-opus-4-6", 1, 1, 1, 1, BillingTypeBalance, false, nil,
	)
	require.Equal(t, RequestTypeCyberBlocked, hardBlockLog.RequestType, "hard safeguard rejection must tag request_type=4")
}

func TestGatewayServiceHandleErrorResponse_MarksClaudeSafeguard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	svc := &GatewayService{}
	account := &Account{ID: 1, Name: "claude-oauth-1", Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"type":"error","error":{"type":"invalid_request_error","message":"Claude Code is unable to respond to this request, which appears to violate our Usage Policy (https://www.anthropic.com/legal/aup). This request triggered cyber-related safeguards."}}`,
		)),
	}

	_, err := svc.handleErrorResponse(context.Background(), resp, c, account, "claude-opus-4-6")
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	mark := GetOpsCyberPolicy(c)
	require.NotNil(t, mark)
	require.Equal(t, ContentModerationActionClaudeSafeguard, mark.EffectiveAction())
	require.Equal(t, "claude_safeguard:cyber", mark.EffectiveCategory())
	require.Equal(t, PlatformAnthropic, mark.EffectiveProvider(""))
}

func TestAntigravityForwardUpstream_MarksClaudeSafeguardOn400AndSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("http_400_safeguard", func(t *testing.T) {
		resp := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"type":"error","error":{"type":"invalid_request_error","message":"This request triggered cyber-related safeguards (https://www.anthropic.com/legal/aup)."}}`,
			)),
		}
		svc := &AntigravityGatewayService{
			httpUpstream:   &httpUpstreamStub{resp: resp},
			settingService: &SettingService{cfg: &config.Config{}},
		}
		account := &Account{
			ID:       91,
			Name:     "ag-apikey",
			Platform: PlatformAntigravity,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://upstream.example",
				"api_key":  "test-key",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		_, err := svc.ForwardUpstream(context.Background(), c, account, []byte(`{"model":"claude-opus-4-6","messages":[{"role":"user","content":"hi"}]}`))
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		mark := GetOpsCyberPolicy(c)
		require.NotNil(t, mark)
		require.Equal(t, "claude_safeguard:cyber", mark.EffectiveCategory())
		require.Equal(t, PlatformAntigravity, mark.EffectiveProvider(""))
	})

	t.Run("sse_inband_safeguard_error", func(t *testing.T) {
		sseStream := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"usage":{"input_tokens":25}}}`,
			``,
			`event: error`,
			`data: {"type":"error","error":{"type":"invalid_request_error","message":"Output blocked by content filtering policy"}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseStream)),
		}
		svc := &AntigravityGatewayService{
			httpUpstream:   &httpUpstreamStub{resp: resp},
			settingService: &SettingService{cfg: &config.Config{}},
		}
		account := &Account{
			ID:       92,
			Name:     "ag-apikey-stream",
			Platform: PlatformAntigravity,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://upstream.example",
				"api_key":  "test-key",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		_, err := svc.ForwardUpstream(context.Background(), c, account, []byte(`{"model":"claude-opus-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
		require.NoError(t, err)
		mark := GetOpsCyberPolicy(c)
		require.NotNil(t, mark)
		require.Equal(t, "claude_safeguard:content_filter", mark.EffectiveCategory())
		require.Equal(t, 25, mark.UpstreamInTok)
	})

	t.Run("http_200_refusal_propagates_usage_refusal_for_request_type_6", func(t *testing.T) {
		nonStreamRefusal := `{"id":"msg_ref","type":"message","role":"assistant","stop_reason":"refusal","content":[{"type":"text","text":"Cannot assist."}],"usage":{"input_tokens":80,"output_tokens":6}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(nonStreamRefusal)),
		}
		svc := &AntigravityGatewayService{
			httpUpstream:   &httpUpstreamStub{resp: resp},
			settingService: &SettingService{cfg: &config.Config{}},
		}
		account := &Account{
			ID:       93,
			Name:     "ag-apikey-refusal",
			Platform: PlatformAntigravity,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://upstream.example",
				"api_key":  "test-key",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		res, err := svc.ForwardUpstream(context.Background(), c, account, []byte(`{"model":"claude-opus-4-6","messages":[{"role":"user","content":"hi"}]}`))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.Usage.Refusal, "Antigravity HTTP 200 refusal must propagate Usage.Refusal=true to preserve request_type=6")
		require.Equal(t, 80, res.Usage.InputTokens)
		require.Equal(t, 6, res.Usage.OutputTokens)
	})
}

func TestGatewayForward_C1MidStreamClaudeSafeguardWritesSSEAndPreservesObservedUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("committed_sse_emits_sse_error_event_and_retains_observed_usage", func(t *testing.T) {
		sseStream := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_c1","type":"message","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":42,"output_tokens":0}}}`,
			``,
			`event: error`,
			`data: {"type":"error","error":{"type":"invalid_request_error","message":"Output blocked by content filtering policy"}}`,
			``,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseStream)),
		}
		svc := &GatewayService{
			httpUpstream: &httpUpstreamStub{resp: resp},
			cfg:          &config.Config{},
		}
		account := &Account{
			ID:       101,
			Name:     "claude-api",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://api.anthropic.com",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		body := []byte(`{"model":"claude-opus-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		parsed := &ParsedRequest{Model: "claude-opus-4-6", Stream: true, Body: NewRequestBodyRef(body)}

		partial, err := svc.Forward(context.Background(), c, account, parsed)
		require.Error(t, err)
		require.Contains(t, err.Error(), "claude safeguard")
		require.Equal(t, http.StatusOK, rec.Code, "committed SSE stream must stay HTTP 200")
		require.Contains(t, rec.Body.String(), "event: error\ndata: ")
		require.NotContains(t, rec.Body.String(), "\n{\"type\":\"error\"", "must not write bare JSON into committed SSE stream")

		mark := GetOpsCyberPolicy(c)
		require.NotNil(t, mark)
		require.Equal(t, 42, mark.UpstreamInTok)
		require.NotNil(t, partial)
		require.Equal(t, 42, partial.Usage.InputTokens)
	})

	t.Run("uncommitted_sse_clears_sse_headers_and_returns_json_400", func(t *testing.T) {
		sseStream := strings.Join([]string{
			`event: error`,
			`data: {"type":"error","error":{"type":"invalid_request_error","message":"Output blocked by content filtering policy"}}`,
			``,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseStream)),
		}
		svc := &GatewayService{
			httpUpstream: &httpUpstreamStub{resp: resp},
			cfg:          &config.Config{},
		}
		account := &Account{
			ID:       102,
			Name:     "claude-api",
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://api.anthropic.com",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		body := []byte(`{"model":"claude-opus-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		parsed := &ParsedRequest{Model: "claude-opus-4-6", Stream: true, Body: NewRequestBodyRef(body)}

		partial, err := svc.Forward(context.Background(), c, account, parsed)
		require.Error(t, err)
		require.Nil(t, partial)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
		require.Empty(t, rec.Header().Get("X-Accel-Buffering"))
		require.Contains(t, rec.Body.String(), `"invalid_request_error"`)
	})
}

func TestRecordOpenAISafetyEvent_C2EmailGatingAndNoDuplicateBanEmails(t *testing.T) {
	prevAllowPrivate := email.SMTPAllowPrivateTargetsFlag.Load()
	email.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { email.SetSMTPAllowPrivateTargetsForTest(prevAllowPrivate) })

	t.Run("observe_and_disabled_never_send_emails", func(t *testing.T) {
		for _, modeCfg := range []string{
			`{"enabled":false,"mode":"pre_block","all_groups":true,"email_on_hit":true,"auto_ban_enabled":true,"ban_threshold":1,"cyber_policy_exclude_from_ban_count":false}`,
			`{"enabled":true,"mode":"observe","all_groups":true,"email_on_hit":true,"auto_ban_enabled":true,"ban_threshold":1,"cyber_policy_exclude_from_ban_count":false}`,
			`{"enabled":true,"mode":"off","all_groups":true,"email_on_hit":true,"auto_ban_enabled":true,"ban_threshold":1,"cyber_policy_exclude_from_ban_count":false}`,
		} {
			dials, port := startModerationSMTPDialCounter(t)
			settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
				SettingKeyRiskControlEnabled:      "true",
				SettingKeyContentModerationConfig: modeCfg,
				SettingKeySMTPHost:                "127.0.0.1",
				SettingKeySMTPPort:                strconv.Itoa(port),
				SettingKeySMTPUsername:            "u",
				SettingKeySMTPPassword:            "test-password",
				SettingKeySMTPFrom:                "noreply@example.com",
			}}
			emailSvc := NewEmailService(settingRepo, nil)
			repo := &contentModerationTestRepo{}
			svc := NewContentModerationService(settingRepo, repo, nil, nil, nil, nil, nil, emailSvc)
			t.Cleanup(svc.Stop)

			svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
				RequestID:       "req-c2-suppressed",
				UserID:          601,
				UserEmail:       "u601@example.com",
				Endpoint:        "/v1/responses",
				Model:           "gpt-5.4",
				Category:        "openai_safety:refusal",
				UpstreamStatus:  http.StatusOK,
				UpstreamCode:    "refusal",
				UpstreamMessage: "Cannot assist.",
			})
			require.Zero(t, dials.Load(), "must not send email when disabled/observe/off: %s", modeCfg)
		}
	})

	t.Run("auto_ban_sends_single_email_even_with_email_on_hit_enabled", func(t *testing.T) {
		dials, port := startModerationSMTPDialCounter(t)
		settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","all_groups":true,"email_on_hit":true,"auto_ban_enabled":true,"ban_threshold":1,"violation_window_hours":24,"cyber_policy_exclude_from_ban_count":false}`,
			SettingKeySMTPHost:                "127.0.0.1",
			SettingKeySMTPPort:                strconv.Itoa(port),
			SettingKeySMTPUsername:            "u",
			SettingKeySMTPPassword:            "test-password",
			SettingKeySMTPFrom:                "noreply@example.com",
		}}
		emailSvc := NewEmailService(settingRepo, nil)
		repo := &contentModerationTestRepo{}
		userRepo := &contentModerationTestUserRepo{user: &User{ID: 602, Role: RoleUser, Status: StatusActive}}
		svc := NewContentModerationService(settingRepo, repo, nil, nil, userRepo, nil, nil, emailSvc)
		svc.SetAdminBanNotifier(func(context.Context, *ContentModerationConfig, adminBanNotification) error { return nil })
		t.Cleanup(svc.Stop)

		svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
			RequestID:       "req-c2-ban-once",
			UserID:          602,
			UserEmail:       "u602@example.com",
			Endpoint:        "/v1/responses",
			Model:           "gpt-5.4",
			Category:        "openai_safety:invalid_prompt",
			UpstreamStatus:  http.StatusBadRequest,
			UpstreamCode:    "invalid_prompt",
			UpstreamMessage: "Flagged.",
		})
		require.Equal(t, StatusDisabled, userRepo.user.Status)
		require.Equal(t, int64(1), dials.Load(), "auto-ban must send only the ban email, not both violation + ban emails")
	})
}

func TestRecordCyberPolicyEvent_M3ClaudeSafeguardEmailRespectsModeAndEmailOnHit(t *testing.T) {
	dials, port := startModerationSMTPDialCounter(t)
	settingRepo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","all_groups":true,"email_on_hit":false,"auto_ban_enabled":false}`,
		SettingKeySMTPHost:                "127.0.0.1",
		SettingKeySMTPPort:                strconv.Itoa(port),
		SettingKeySMTPUsername:            "u",
		SettingKeySMTPPassword:            "test-password",
		SettingKeySMTPFrom:                "noreply@example.com",
	}}
	emailSvc := NewEmailService(settingRepo, nil)
	repo := &contentModerationTestRepo{}
	svc := NewContentModerationService(settingRepo, repo, nil, nil, nil, nil, nil, emailSvc)
	t.Cleanup(svc.Stop)

	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-m3-refusal",
		UserID:          603,
		UserEmail:       "u603@example.com",
		Endpoint:        "/v1/messages",
		Provider:        PlatformAnthropic,
		Action:          ContentModerationActionClaudeSafeguard,
		Category:        "refusal",
		Model:           "claude-opus-4-6",
		UpstreamMessage: "Cannot help with that.",
		UpstreamStatus:  http.StatusOK,
	})
	require.Zero(t, dials.Load(), "claude_safeguard refusal must not send email when email_on_hit=false")
}

func TestUpstreamSafetyAutoBan_M4RespectsSecurityPenaltiesOwnsLegacyEnforcement(t *testing.T) {
	repo := &contentModerationTestRepo{}
	userRepo := &contentModerationTestUserRepo{user: &User{ID: 604, Role: RoleUser, Status: StatusActive}}
	penaltyCfg := penaltyTestConfig()
	penaltyCfg.Enabled = true
	penalties, _ := countingPenaltyTestService(t, penaltyCfg)
	require.True(t, penalties.OwnsLegacyEnforcement(context.Background(), 604, nil))

	svc := NewContentModerationService(
		&contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","all_groups":true,"auto_ban_enabled":true,"ban_threshold":1,"violation_window_hours":24,"cyber_policy_exclude_from_ban_count":false}`,
		}},
		repo, nil, nil, userRepo, nil, nil, nil,
	)
	svc.SetSecurityPenalties(penalties)
	t.Cleanup(svc.Stop)

	svc.RecordOpenAISafetyEvent(context.Background(), OpenAISafetyRecordInput{
		RequestID:      "req-m4-oai",
		UserID:         604,
		UserEmail:      "u604@example.com",
		Endpoint:       "/v1/responses",
		Model:          "gpt-5.4",
		Category:       "openai_safety:invalid_prompt",
		UpstreamStatus: http.StatusBadRequest,
	})
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:      "req-m4-cyber",
		UserID:         604,
		UserEmail:      "u604@example.com",
		Endpoint:       "/v1/messages",
		Provider:       PlatformAnthropic,
		Action:         ContentModerationActionClaudeSafeguard,
		Category:       "claude_safeguard:cyber",
		Model:          "claude-opus-4-6",
		UpstreamStatus: http.StatusBadRequest,
	})

	require.Equal(t, StatusActive, userRepo.user.Status, "legacy auto-ban must be suppressed when SecurityPenalties owns legacy enforcement")
	for _, log := range repo.snapshotLogs() {
		require.False(t, log.AutoBanned)
	}
}

func TestClaudeUsageNoteStopReason_M5BedrockGuardrailAndAntigravityRefusal(t *testing.T) {
	u1 := &ClaudeUsage{}
	u1.noteStopReason("guardrail_intervened")
	require.True(t, u1.Refusal)

	u2 := &ClaudeUsage{}
	u2.noteStopReason("content_filtered")
	require.True(t, u2.Refusal)

	u3 := &ClaudeUsage{}
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.True(t, MarkClaudeRefusalPayload(c, PlatformAnthropic, []byte(`{"stop_reason":"guardrail_intervened"}`), u3))
	require.True(t, u3.Refusal)
}

func TestPassthroughAndRetryExhausted_M6RefusalStreamAndSafeguardNoFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("passthrough_sse_marks_response_refusal_done", func(t *testing.T) {
		sse := strings.Join([]string{
			`event: response.refusal.done`,
			`data: {"type":"response.refusal.done","item_id":"msg_1","output_index":0,"content_index":0,"refusal":"I cannot assist with that."}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"id":"resp_ref_1","status":"completed","usage":{"input_tokens":10,"output_tokens":5}}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_pt_ref"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		account := &Account{ID: 55, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
		require.NoError(t, err)
		mark := GetOpsOpenAISafety(c)
		require.NotNil(t, mark, "response.refusal.done in passthrough SSE must mark OpenAISafety")
		require.Equal(t, "openai_safety:refusal", mark.Category)
	})

	t.Run("handle_retry_exhausted_marks_claude_safeguard", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusForbidden,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"This request triggered cyber-related safeguards."}}`)),
		}
		svc := &GatewayService{cfg: &config.Config{}}
		account := &Account{ID: 56, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
		_, err := svc.handleRetryExhaustedError(context.Background(), resp, c, account)
		require.Error(t, err)
		mark := GetOpsCyberPolicy(c)
		require.NotNil(t, mark)
		require.Equal(t, "claude_safeguard:cyber", mark.EffectiveCategory())
	})

	t.Run("bedrock_safeguard_400_does_not_failover", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		cfg := &config.Config{}
		cfg.Gateway.FailoverOn400 = true
		svc := &GatewayService{cfg: cfg}
		account := &Account{ID: 57, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
		resp := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"message":"The model returned the following errors: Guardrail intervened."}`)),
		}
		_, err := svc.handleBedrockUpstreamErrors(context.Background(), resp, c, account, "claude-opus-4-6")
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.NotErrorAs(t, err, &failoverErr, "Bedrock Claude Safeguard 400 must never trigger failover")
		require.NotNil(t, GetOpsCyberPolicy(c))
	})
}

func TestIsExplicitImageGenerationIntent_M7UnwrapsWSResponseCreateTools(t *testing.T) {
	wsImageGen := []byte(`{"type":"response.create","response":{"model":"gpt-5.4","tools":[{"type":"image_generation"}],"input":"draw"}}`)
	require.True(t, IsExplicitImageGenerationIntent(nil, "/v1/responses", "gpt-5.4", wsImageGen))

	wsPassiveNamespace := []byte(`{"type":"response.create","response":{"model":"gpt-5.4","tools":[{"type":"namespace","name":"image_gen"}],"input":"write code"}}`)
	require.False(t, IsExplicitImageGenerationIntent(nil, "/v1/responses", "gpt-5.4", wsPassiveNamespace))
}

func TestMarkOpenAIWSV2PassthroughSafety_M8DistinguishesCyberAndSafety(t *testing.T) {
	gin.SetMode(gin.TestMode)

	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	cyberHit, safetyHit := markOpenAIWSV2PassthroughSafety(c1, []byte(`{"type":"response.failed","response":{"error":{"code":"invalid_prompt","message":"Invalid prompt: violating our usage policy."}}}`))
	require.False(t, cyberHit)
	require.True(t, safetyHit)
	require.NotNil(t, GetOpsOpenAISafety(c1))

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	cyberHit, safetyHit = markOpenAIWSV2PassthroughSafety(c2, []byte(`{"type":"response.failed","response":{"error":{"code":"cyber_policy","message":"Blocked."}}}`))
	require.True(t, cyberHit)
	require.False(t, safetyHit)
	require.NotNil(t, GetOpsCyberPolicy(c2))
}
