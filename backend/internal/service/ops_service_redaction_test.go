package service

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestIsSensitiveKey_TokenBudgetKeysNotRedacted(t *testing.T) {
	t.Parallel()

	for _, key := range []string{
		"max_tokens",
		"max_output_tokens",
		"max_input_tokens",
		"max_completion_tokens",
		"max_tokens_to_sample",
		"budget_tokens",
		"prompt_tokens",
		"completion_tokens",
		"input_tokens",
		"output_tokens",
		"total_tokens",
		"token_count",
	} {
		if isSensitiveKey(key) {
			t.Fatalf("expected key %q to NOT be treated as sensitive", key)
		}
	}

	for _, key := range []string{
		"authorization",
		"Authorization",
		"access_token",
		"refresh_token",
		"id_token",
		"session_token",
		"token",
		"client_secret",
		"private_key",
		"signature",
	} {
		if !isSensitiveKey(key) {
			t.Fatalf("expected key %q to be treated as sensitive", key)
		}
	}
}

func TestSanitizeAndTrimJSONPayload_PreservesTokenBudgetFields(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"model":"claude-3","max_tokens":123,"thinking":{"type":"enabled","budget_tokens":456},"access_token":"abc","messages":[{"role":"user","content":"hi"}]}`)
	out, _, _ := sanitizeAndTrimJSONPayload(raw, 10*1024)
	if out == "" {
		t.Fatalf("expected non-empty sanitized output")
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("unmarshal sanitized output: %v", err)
	}

	if got, ok := decoded["max_tokens"].(float64); !ok || got != 123 {
		t.Fatalf("expected max_tokens=123, got %#v", decoded["max_tokens"])
	}

	thinking, ok := decoded["thinking"].(map[string]any)
	if !ok || thinking == nil {
		t.Fatalf("expected thinking object to be preserved, got %#v", decoded["thinking"])
	}
	if got, ok := thinking["budget_tokens"].(float64); !ok || got != 456 {
		t.Fatalf("expected thinking.budget_tokens=456, got %#v", thinking["budget_tokens"])
	}

	if got := decoded["access_token"]; got != "[REDACTED]" {
		t.Fatalf("expected access_token to be redacted, got %#v", got)
	}
}

func TestShrinkToEssentials_IncludesThinking(t *testing.T) {
	t.Parallel()

	root := map[string]any{
		"model":      "claude-3",
		"max_tokens": 100,
		"thinking": map[string]any{
			"type":          "enabled",
			"budget_tokens": 200,
		},
		"messages": []any{
			map[string]any{"role": "user", "content": "first"},
			map[string]any{"role": "user", "content": "last"},
		},
	}

	out := shrinkToEssentials(root)
	if _, ok := out["thinking"]; !ok {
		t.Fatalf("expected thinking to be included in essentials: %#v", out)
	}
}

func TestSnapshotHeadersForOps_StripsXOriginAuthCaseInsensitively(t *testing.T) {
	t.Parallel()

	header := http.Header{
		"X-Origin-Auth": []string{"origin-secret-1"},
		"x-origin-auth": []string{"origin-secret-2"},
		"X-ORIGIN-AUTH": []string{"origin-secret-3"},
		"Authorization": []string{"Bearer synthetic"},
		"X-Api-Key":     []string{"key-secret"},
		"X-Request-Id":  []string{"req-123"},
		"Content-Type":  []string{"application/json"},
	}
	snap := SnapshotHeadersForOps(header)
	if snap == nil {
		t.Fatal("expected non-nil snapshot for non-sensitive headers")
	}
	for _, forbidden := range []string{"x-origin-auth", "authorization", "x-api-key"} {
		if _, exists := snap[forbidden]; exists {
			t.Fatalf("credential header %q leaked into ops snapshot: %#v", forbidden, snap)
		}
	}
	if snap["x-request-id"] != "req-123" || snap["content-type"] != "application/json" {
		t.Fatalf("expected safe headers preserved, got %#v", snap)
	}
	if !isSensitiveKey("X-Origin-Auth") || !isSensitiveKey("x-origin-auth") {
		t.Fatal("expected x-origin-auth to be treated as a sensitive JSON key")
	}
}

func TestSanitizeErrorBodyForStorage_NonJSONRedactsBeforeTruncation(t *testing.T) {
	t.Parallel()

	// Build credential fixtures dynamically so static scanners never see literal secrets.
	secretBearer := "Bearer " + strings.Repeat("Z", 32)
	secretSK := "sk-" + strings.Repeat("Q", 28)
	secretJWT := "eyJ" + strings.Repeat("A", 14) + ".eyJ" + strings.Repeat("B", 14) + "." + strings.Repeat("C", 14)
	secretOrigin := "origin-secret-token-987654321"

	t.Run("redacts_headers_tokens_and_preserves_status_code", func(t *testing.T) {
		raw := "HTTP/1.1 401 Unauthorized\r\nstatus code: 401\r\nX-Origin-Auth: " + secretOrigin + "\r\nAuthorization: " + secretBearer + "\r\nbody: token=" + secretSK + " jwt=" + secretJWT
		got, truncated := sanitizeErrorBodyForStorage(raw, 4096)
		if truncated {
			t.Fatalf("expected not truncated, got %q", got)
		}
		for _, leaked := range []string{secretOrigin, strings.Repeat("Z", 12), strings.Repeat("Q", 12), strings.Repeat("A", 10)} {
			if strings.Contains(got, leaked) {
				t.Fatalf("secret %q leaked into non-JSON ops error body: %q", leaked, got)
			}
		}
		if !strings.Contains(got, "status code: 401") {
			t.Fatalf("expected non-secret diagnostic text preserved, got %q", got)
		}
	})

	t.Run("secret_straddling_truncation_boundary_never_leaks_prefix", func(t *testing.T) {
		const maxBytes = 128
		prefix := strings.Repeat("p", maxBytes-14)
		// Place a secret right across maxBytes so truncating BEFORE redaction
		// would slice off the tail and leave the secret prefix unredacted.
		raw := prefix + " x-origin-auth: " + secretOrigin + " " + secretSK
		got, truncated := sanitizeErrorBodyForStorage(raw, maxBytes)
		if !truncated {
			t.Fatalf("expected truncated=true, got %q", got)
		}
		if strings.Contains(got, "origin-secret") || strings.Contains(got, "QQQQ") {
			t.Fatalf("truncation boundary leaked partial secret: %q", got)
		}
	})

	t.Run("unclosed_truncated_json_fragment_redacts_trailing_secret", func(t *testing.T) {
		raw := `{"error":"upstream failed","x-origin-auth":"` + secretOrigin
		got, _ := sanitizeErrorBodyForStorage(raw, 4096)
		if strings.Contains(got, secretOrigin) || strings.Contains(got, "origin-secret") {
			t.Fatalf("unclosed JSON fragment leaked secret: %q", got)
		}
	})

	t.Run("valid_json_keeps_structured_shape", func(t *testing.T) {
		raw := `{"error":{"type":"invalid_request","message":"bad input"},"x-origin-auth":"` + secretOrigin + `","max_tokens":256}`
		got, truncated := sanitizeErrorBodyForStorage(raw, 4096)
		if truncated {
			t.Fatalf("expected not truncated")
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("expected valid JSON preserved, got err=%v body=%q", err, got)
		}
		if parsed["x-origin-auth"] != "[REDACTED]" {
			t.Fatalf("expected x-origin-auth redacted in JSON, got %#v", parsed["x-origin-auth"])
		}
		if parsed["max_tokens"] != float64(256) {
			t.Fatalf("expected max_tokens preserved, got %#v", parsed["max_tokens"])
		}
	})
}
