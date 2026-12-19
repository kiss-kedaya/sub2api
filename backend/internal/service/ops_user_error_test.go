package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMapUserErrorCategory(t *testing.T) {
	cases := []struct {
		phase, etype, want string
	}{
		{"auth", "authentication_error", "auth"},
		{"request", "rate_limit_error", "rate_limit"},
		{"request", "billing_error", "quota"},
		{"request", "subscription_error", "quota"},
		{"request", "invalid_request_error", "invalid_request"},
		{"routing", "api_error", "service_unavailable"},
		{"account_auth", "upstream_error", "upstream"},
		{"upstream", "upstream_error", "upstream"},
		{"network", "api_error", "upstream"},
		{"internal", "api_error", "internal"},
		{"weird", "weird", "other"},
	}
	for _, c := range cases {
		if got := MapUserErrorCategory(c.phase, c.etype); got != c.want {
			t.Errorf("MapUserErrorCategory(%q,%q)=%q want %q", c.phase, c.etype, got, c.want)
		}
	}
}

func TestCategoryToFilter(t *testing.T) {
	phases, types := CategoryToFilter("rate_limit")
	if len(types) != 1 || types[0] != "rate_limit_error" || len(phases) != 0 {
		t.Fatalf("rate_limit => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("auth")
	if len(phases) != 1 || phases[0] != "auth" || len(types) != 0 {
		t.Fatalf("auth => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("service_unavailable")
	if len(phases) != 1 || phases[0] != "routing" || len(types) != 0 {
		t.Fatalf("service_unavailable => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("upstream")
	if len(phases) != 3 || phases[0] != "account_auth" || phases[1] != "upstream" || phases[2] != "network" || len(types) != 0 {
		t.Fatalf("upstream => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("internal")
	if len(phases) != 1 || phases[0] != "internal" || len(types) != 0 {
		t.Fatalf("internal => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("quota")
	if len(types) != 2 || types[0] != "billing_error" || types[1] != "subscription_error" || len(phases) != 0 {
		t.Fatalf("quota => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("invalid_request")
	if len(types) != 1 || types[0] != "invalid_request_error" || len(phases) != 0 {
		t.Fatalf("invalid_request => phases=%v types=%v", phases, types)
	}
	phases, types = CategoryToFilter("other")
	if len(phases) != 0 || len(types) != 0 {
		t.Fatalf("other => phases=%v types=%v", phases, types)
	}
}

func TestToUserErrorRequest_RedactsSensitiveFields(t *testing.T) {
	src := &OpsErrorLog{
		ID:              123,
		CreatedAt:       time.Unix(0, 0).UTC(),
		Model:           "m",
		RequestedModel:  "rm",
		InboundEndpoint: "/v1/chat/completions",
		StatusCode:      429,
		Platform:        "openai",
		Phase:           "request",
		Type:            "rate_limit_error",
		Message:         "rate limit exceeded",
		APIKeyName:      "my-key",
		APIKeyDeleted:   true,
	}
	out := ToUserErrorRequest(src)
	if out.ID != 123 {
		t.Errorf("want ID=123, got %d", out.ID)
	}
	if out.Model != "rm" {
		t.Errorf("want requested_model preferred, got %q", out.Model)
	}
	if out.Category != "rate_limit" {
		t.Errorf("category=%q", out.Category)
	}
	if out.StatusCode != 429 || out.InboundEndpoint != "/v1/chat/completions" || out.Platform != "openai" {
		t.Errorf("basic fields wrong: %+v", out)
	}
	if out.Message != "rate limit exceeded" {
		t.Errorf("want message=%q, got %q", "rate limit exceeded", out.Message)
	}
	if out.KeyName != "my-key" {
		t.Errorf("want key_name=my-key, got %q", out.KeyName)
	}
	if !out.KeyDeleted {
		t.Error("want key_deleted=true")
	}
}

func TestToUserErrorRequestDetail_WhitelistAndRedacts(t *testing.T) {
	uid := int64(42)
	upstreamStatus := 503
	src := &OpsErrorLogDetail{
		OpsErrorLog: OpsErrorLog{
			ID:               999,
			CreatedAt:        time.Unix(1000, 0).UTC(),
			Model:            "gpt-4",
			RequestedModel:   "gpt-4-turbo",
			InboundEndpoint:  "/v1/chat/completions",
			StatusCode:       502,
			Platform:         "openai",
			Phase:            "upstream",
			Type:             "api_error",
			Message:          "upstream error",
			UserID:           &uid,
			UserEmail:        "secret@example.com",
			ClientIP:         func() *string { s := "1.2.3.4"; return &s }(),
			UpstreamEndpoint: "https://api.openai.com/v1/chat/completions",
			UserAgent:        "codex_cli_rs/0.125.0",
			GroupName:        "grp-a",
			Stream:           true,
		},
		ErrorBody:          `{"error":{"message":"upstream failed","type":"server_error"}}`,
		UpstreamStatusCode: &upstreamStatus,
	}

	out := ToUserErrorRequestDetail(src)
	if out == nil {
		t.Fatal("expected non-nil detail")
	}

	// 基础字段正确映射
	if out.ID != 999 {
		t.Errorf("want ID=999, got %d", out.ID)
	}
	if out.Message != "upstream error" {
		t.Errorf("want message=%q, got %q", "upstream error", out.Message)
	}
	if out.ErrorBody != src.ErrorBody {
		t.Errorf("ErrorBody mismatch")
	}
	if out.UpstreamStatusCode == nil || *out.UpstreamStatusCode != 503 {
		t.Errorf("UpstreamStatusCode mismatch")
	}

	// client_ip / user_agent / group_name / stream 经产品决策开放（与用量明细口径对齐）
	if out.ClientIP != "1.2.3.4" {
		t.Errorf("want client_ip=1.2.3.4, got %q", out.ClientIP)
	}
	if out.UserAgent != "codex_cli_rs/0.125.0" {
		t.Errorf("want user_agent=codex_cli_rs/0.125.0, got %q", out.UserAgent)
	}
	if out.GroupName != "grp-a" {
		t.Errorf("want group_name=grp-a, got %q", out.GroupName)
	}
	if !out.Stream {
		t.Errorf("want stream=true")
	}

	// 序列化后不含敏感字段
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	raw := string(b)
	for _, forbidden := range []string{"user_email", "upstream_endpoint"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("sensitive field %q leaked in JSON output: %s", forbidden, raw)
		}
	}
}

func TestToUserErrorRequestDetail_Nil(t *testing.T) {
	if out := ToUserErrorRequestDetail(nil); out != nil {
		t.Errorf("expected nil for nil input, got %+v", out)
	}
}

func TestToUserErrorRequest_RedactsHistoricalMessageWithoutChangingOwnedFields(t *testing.T) {
	clientIP := "192.0.2.25"
	requestType := int16(2)
	src := &OpsErrorLog{
		ID:              789,
		CreatedAt:       time.Unix(1000, 0).UTC(),
		Model:           "model-test",
		InboundEndpoint: "/v1/responses",
		StatusCode:      403,
		Phase:           "upstream",
		Type:            "api_error",
		Message: "request refused by https://provider.example.invalid/private for upstream-owner@example.invalid " +
			"using Bearer sk-example-private-test-credential-1234567890",
		APIKeyName:  "my-own-key",
		ClientIP:    &clientIP,
		GroupName:   "my-group",
		RequestType: &requestType,
		Stream:      true,
		UserAgent:   "client-test/1.0",
	}
	originalMessage := src.Message
	out := ToUserErrorRequest(src)
	if out == nil {
		t.Fatal("expected a user error view")
	}
	for _, private := range []string{"provider.example.invalid", "upstream-owner@example.invalid", "sk-example-private-test-credential-1234567890"} {
		if strings.Contains(out.Message, private) {
			t.Fatal("historical error message exposed private upstream data")
		}
	}
	if !strings.Contains(out.Message, "request refused") {
		t.Fatal("safe error context was discarded")
	}
	if out.StatusCode != src.StatusCode || out.Category != "upstream" || out.ID != src.ID ||
		out.Model != src.Model || out.InboundEndpoint != src.InboundEndpoint ||
		out.ClientIP != clientIP || out.KeyName != src.APIKeyName || out.GroupName != src.GroupName ||
		out.RequestType != src.RequestType || out.Stream != src.Stream || out.UserAgent != src.UserAgent {
		t.Fatal("user-owned request attributes or status changed during redaction")
	}
	if src.Message != originalMessage {
		t.Fatal("redaction mutated the stored operator error")
	}
}

func TestToUserErrorRequestDetail_RedactsHistoricalBodyAtReadBoundary(t *testing.T) {
	status := 403
	cases := []struct {
		name string
		body string
	}{
		{
			name: "json",
			body: `{"error":{"message":"upstream denied https://provider.example.invalid/private for upstream-owner@example.invalid","type":"permission_error","api_key":"sk-example-private-test-credential-1234567890"}}`,
		},
		{
			name: "html",
			body: `<html><body>upstream denied https://provider.example.invalid/private for upstream-owner@example.invalid using Bearer sk-example-private-test-credential-1234567890</body></html>`,
		},
		{
			name: "malformed json",
			body: `{"error":{"message":"upstream denied https://provider.example.invalid/private for upstream-owner@example.invalid using Bearer sk-example-private-test-credential-1234567890`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := &OpsErrorLogDetail{
				OpsErrorLog: OpsErrorLog{
					ID:         789,
					StatusCode: status,
					Phase:      "upstream",
					Type:       "api_error",
					Message:    "upstream denied",
				},
				ErrorBody:          tc.body,
				UpstreamStatusCode: &status,
			}
			out := ToUserErrorRequestDetail(src)
			if out == nil {
				t.Fatal("expected a user detail view")
			}
			for _, private := range []string{"provider.example.invalid", "upstream-owner@example.invalid", "sk-example-private-test-credential-1234567890"} {
				if strings.Contains(out.ErrorBody, private) {
					t.Fatal("historical error body exposed private upstream data")
				}
			}
			if json.Valid([]byte(tc.body)) && !json.Valid([]byte(out.ErrorBody)) {
				t.Fatal("redaction corrupted an upstream JSON error")
			}
			if out.StatusCode != status || out.UpstreamStatusCode == nil || *out.UpstreamStatusCode != status {
				t.Fatal("redaction changed the upstream status")
			}
			if src.ErrorBody != tc.body || src.Message != "upstream denied" {
				t.Fatal("redaction mutated the stored operator error")
			}
		})
	}
}

func TestSanitizeSubsiteErrorBody_StripsDistributedFieldsFromSSEDataFrames(t *testing.T) {
	t.Run("single_line_sse_data_frame", func(t *testing.T) {
		body := "event: error\n" +
			`data: {"type":"error","upstream_request_id":"req-secret-123","account_id":88,"error":{"type":"api_error","message":"overloaded","provider_error_code":"overloaded_error","upstream_model":"claude-opus-4-6","api_key_prefix":"pref_abc"}}` +
			"\n\ndata: [DONE]\n"

		got := SanitizeSubsiteErrorBodyForTenant(body, false)
		for _, forbidden := range []string{
			"upstream_request_id",
			"req-secret-123",
			"account_id",
			"provider_error_code",
			"overloaded_error",
			"upstream_model",
			"claude-opus-4-6",
			"api_key_prefix",
			"pref_abc",
		} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("distributed SSE body leaked %q: %s", forbidden, got)
			}
		}
		if !strings.Contains(got, "event: error") || !strings.Contains(got, "overloaded") || !strings.Contains(got, "data: [DONE]") {
			t.Fatalf("safe SSE structure lost: %s", got)
		}
	})

	t.Run("multiline_sse_data_continuation", func(t *testing.T) {
		body := "event: error\r\n" +
			"data: {\"error\":{\r\n" +
			"data: \"upstream_request_id\":\"req-multi-99\",\r\n" +
			"data: \"account_name\":\"internal-pool-1\",\r\n" +
			"data: \"message\":\"upstream busy\"}}\r\n\r\n"

		got := SanitizeSubsiteErrorBodyForTenant(body, false)
		for _, forbidden := range []string{"upstream_request_id", "req-multi-99", "account_name", "internal-pool-1"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("multiline SSE body leaked %q: %s", forbidden, got)
			}
		}
		if !strings.Contains(got, "upstream busy") {
			t.Fatalf("safe error message lost: %s", got)
		}
	})

	t.Run("multiline_sse_with_comments_event_fields_and_json_scalar_line", func(t *testing.T) {
		body := "event: error\n" +
			"data: {\"error\":{\n" +
			": keep-alive comment\n" +
			"id: evt-77\n" +
			"data: \"upstream_request_id\":\n" +
			"data: \"req-multi-99\"\n" +
			"data: ,\"account_name\":\"internal-pool-1\",\n" +
			"data: \"message\":\"upstream busy\"}}\n\n" +
			"data: [DONE]\n"

		got := SanitizeSubsiteErrorBodyForTenant(body, false)
		for _, forbidden := range []string{"upstream_request_id", "req-multi-99", "account_name", "internal-pool-1"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("multiline SSE with comments/scalar line leaked %q: %s", forbidden, got)
			}
		}
		for _, kept := range []string{"event: error", ": keep-alive comment", "id: evt-77", "upstream busy", "data: [DONE]"} {
			if !strings.Contains(got, kept) {
				t.Fatalf("expected SSE line %q to be preserved: %s", kept, got)
			}
		}
	})

	t.Run("adjacent_single_line_sse_frames_without_blank_separator", func(t *testing.T) {
		body := "data: {\"error\":{\"upstream_request_id\":\"req-adj-1\",\"message\":\"first err\"}}\n" +
			"data: {\"error\":{\"provider_error_code\":\"overloaded_2\",\"message\":\"second err\"}}\n"

		got := SanitizeSubsiteErrorBodyForTenant(body, false)
		for _, forbidden := range []string{"upstream_request_id", "req-adj-1", "provider_error_code", "overloaded_2"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("adjacent SSE frames leaked %q: %s", forbidden, got)
			}
		}
		if !strings.Contains(got, "first err") || !strings.Contains(got, "second err") {
			t.Fatalf("expected both safe messages preserved: %s", got)
		}
	})

	t.Run("self_operated_keeps_safe_diagnostics", func(t *testing.T) {
		body := `data: {"error":{"message":"overloaded","upstream_request_id":"req-self-1","provider_error_code":"overloaded_error"}}`
		got := SanitizeSubsiteErrorBodyForTenant(body, true)
		if !strings.Contains(got, "req-self-1") || !strings.Contains(got, "overloaded_error") {
			t.Fatalf("self-operated SSE body should retain own upstream diagnostics: %s", got)
		}
	})

	t.Run("with_status_preserves_sse_framing_and_applies_status", func(t *testing.T) {
		body := "event: error\n" +
			`data: {"type":"error","upstream_request_id":"req-sse-status","account_id":12,"error":{"type":"new_api_error","message":"kedaya.ai overloaded"}}` +
			"\n\ndata: [DONE]\n"

		got := SanitizeSubsiteErrorBodyForTenantWithStatus(body, false, 429)
		for _, forbidden := range []string{"upstream_request_id", "req-sse-status", "account_id", "kedaya.ai"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("status-aware SSE body leaked %q: %s", forbidden, got)
			}
		}
		for _, kept := range []string{"event: error\n", "data: ", `"type":"rate_limit_error"`, "data: [DONE]"} {
			if !strings.Contains(got, kept) {
				t.Fatalf("expected SSE output to keep %q, got: %s", kept, got)
			}
		}
	})
}
