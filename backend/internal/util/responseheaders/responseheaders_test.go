package responseheaders

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

func TestFilterHeadersDisabledUsesDefaultAllowlist(t *testing.T) {
	src := http.Header{}
	src.Add("Content-Type", "application/json")
	src.Add("X-Request-Id", "req-123")
	src.Add("X-Test", "ok")
	src.Add("Connection", "keep-alive")
	src.Add("Content-Length", "123")

	cfg := config.ResponseHeaderConfig{
		Enabled:     false,
		ForceRemove: []string{"x-request-id"},
	}

	filtered := FilterHeaders(src, CompileHeaderFilter(cfg))
	if filtered.Get("Content-Type") != "application/json" {
		t.Fatalf("expected Content-Type passthrough, got %q", filtered.Get("Content-Type"))
	}
	if filtered.Get("X-Request-Id") != "req-123" {
		t.Fatalf("expected X-Request-Id allowed, got %q", filtered.Get("X-Request-Id"))
	}
	if filtered.Get("X-Test") != "" {
		t.Fatalf("expected X-Test removed, got %q", filtered.Get("X-Test"))
	}
	if filtered.Get("Connection") != "" {
		t.Fatalf("expected Connection to be removed, got %q", filtered.Get("Connection"))
	}
	if filtered.Get("Content-Length") != "" {
		t.Fatalf("expected Content-Length to be removed, got %q", filtered.Get("Content-Length"))
	}
}

func TestFilterHeadersAllowsReasoningIncludedByDefault(t *testing.T) {
	src := http.Header{}
	src.Set("X-Reasoning-Included", "1")

	filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{}))
	if got := filtered.Get("X-Reasoning-Included"); got != "1" {
		t.Fatalf("expected X-Reasoning-Included passthrough, got %q", got)
	}
}

func TestFilterHeadersForceRemoveOverridesReasoningIncluded(t *testing.T) {
	src := http.Header{}
	src.Set("X-Reasoning-Included", "1")

	filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{
		Enabled:     true,
		ForceRemove: []string{"x-reasoning-included"},
	}))
	if got := filtered.Get("X-Reasoning-Included"); got != "" {
		t.Fatalf("expected X-Reasoning-Included removal, got %q", got)
	}
}

func TestFilterHeadersEnabledUsesAllowlist(t *testing.T) {
	src := http.Header{}
	src.Add("Content-Type", "application/json")
	src.Add("X-Extra", "ok")
	src.Add("X-Remove", "nope")
	src.Add("X-Blocked", "nope")

	cfg := config.ResponseHeaderConfig{
		Enabled:           true,
		AdditionalAllowed: []string{"x-extra"},
		ForceRemove:       []string{"x-remove"},
	}

	filtered := FilterHeaders(src, CompileHeaderFilter(cfg))
	if filtered.Get("Content-Type") != "application/json" {
		t.Fatalf("expected Content-Type allowed, got %q", filtered.Get("Content-Type"))
	}
	if filtered.Get("X-Extra") != "ok" {
		t.Fatalf("expected X-Extra allowed, got %q", filtered.Get("X-Extra"))
	}
	if filtered.Get("X-Remove") != "" {
		t.Fatalf("expected X-Remove removed, got %q", filtered.Get("X-Remove"))
	}
	if filtered.Get("X-Blocked") != "" {
		t.Fatalf("expected X-Blocked removed, got %q", filtered.Get("X-Blocked"))
	}
}

func TestFilterHeadersRejectsPrivateHeadersEvenWhenExplicitlyAllowed(t *testing.T) {
	names := []string{
		"Location", "Content-Location", "WWW-Authenticate", "Proxy-Authenticate",
		"Authentication-Info", "Proxy-Authentication-Info", "Authorization",
		"Proxy-Authorization", "Cookie", "Set-Cookie", "Set-Cookie2", "X-Api-Key",
		"ApiKey", "X-Goog-Api-Key", "X-Auth-Token", "X-Access-Token",
		"X-Provider-Secret", "X-Upstream-Credential", "X-Custom-Key", "Token",
	}
	src := http.Header{}
	for _, name := range names {
		src.Set(name, "private upstream metadata")
	}
	src.Set("X-Request-Id", "req-safe-123")

	for _, enabled := range []bool{false, true} {
		filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{
			Enabled:           enabled,
			AdditionalAllowed: names,
		}))
		for _, name := range names {
			if filtered.Get(name) != "" {
				t.Errorf("private response header %s passed through with filtering enabled=%v", name, enabled)
			}
		}
		if filtered.Get("X-Request-Id") != "req-safe-123" {
			t.Errorf("safe request correlation header was lost with filtering enabled=%v", enabled)
		}
	}
}

func TestFilterHeadersDropsPrivateValuesAndPreservesCodexStatus(t *testing.T) {
	src := http.Header{}
	src.Set("Content-Type", "application/json")
	src.Set("X-Request-Id", "req-safe-123")
	src.Set("X-Reasoning-Included", "1")
	src.Set("X-Codex-Primary-Used-Percent", "12")
	src.Set("X-Codex-Primary-Reset-At", "1800000000")
	src.Set("X-Ratelimit-Remaining-Tokens", "4000")
	src.Set("Retry-After", "30")
	src.Add("X-Diagnostics", "https://provider.example.invalid/private")
	src.Add("X-Diagnostics", "upstream-owner@example.invalid")
	src.Add("X-Diagnostics", "Bearer sk-example-private-test-credential-1234567890")
	src.Add("X-Diagnostics", "ready")
	src.Set("X-Request-Secret", "private metadata")

	filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{
		Enabled: true,
		AdditionalAllowed: []string{
			"x-diagnostics", "x-request-secret", "x-codex-primary-used-percent", "x-codex-primary-reset-at",
		},
	}))
	if got := filtered.Values("X-Diagnostics"); len(got) != 1 || got[0] != "ready" {
		t.Fatal("private upstream diagnostic values were not removed")
	}
	if filtered.Get("X-Request-Secret") != "" {
		t.Fatal("a credential header bypassed the additional allowlist")
	}
	for _, name := range []string{
		"Content-Type", "X-Request-Id", "X-Reasoning-Included", "X-Codex-Primary-Used-Percent",
		"X-Codex-Primary-Reset-At", "X-Ratelimit-Remaining-Tokens", "Retry-After",
	} {
		if filtered.Get(name) != src.Get(name) {
			t.Errorf("safe response header %s was not preserved", name)
		}
	}
}

func TestWriteFilteredHeadersDoesNotExposePrivateMetadata(t *testing.T) {
	src := http.Header{}
	src.Set("Location", "https://provider.example.invalid/private")
	src.Set("WWW-Authenticate", `Bearer realm="provider.example.invalid"`)
	src.Set("X-Request-Id", "req-safe-123")
	dst := http.Header{}
	WriteFilteredHeaders(dst, src, nil)
	if dst.Get("Location") != "" || dst.Get("WWW-Authenticate") != "" {
		t.Fatal("upstream routing or authentication metadata reached the response")
	}
	if dst.Get("X-Request-Id") != "req-safe-123" {
		t.Fatal("safe request correlation was not preserved")
	}
}

func TestFilterHeadersAllowsMshCacheWriteTTLHeaders(t *testing.T) {
	src := http.Header{}
	src.Set("Msh-Usage-Cache-Write-Tokens-5m", "5376")
	src.Set("Msh-Usage-Cache-Write-Tokens-1h", "0")
	src.Set("Msh-Context-Cache-Token-Saved", "14848")

	filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{}))
	for key, want := range map[string]string{
		"Msh-Usage-Cache-Write-Tokens-5m": "5376",
		"Msh-Usage-Cache-Write-Tokens-1h": "0",
		"Msh-Context-Cache-Token-Saved":   "14848",
	} {
		if got := filtered.Get(key); got != want {
			t.Fatalf("expected %s=%q, got %q", key, want, got)
		}
	}
}

func TestWriteFilteredHeadersReplacesExistingAndDeduplicatesXRequestID(t *testing.T) {
	t.Run("replaces RequestLogger default without duplicate header", func(t *testing.T) {
		dst := http.Header{}
		dst.Set("X-Request-Id", "e66dc7ac-0844-4e7b-8310-21c292462a0b")
		src := http.Header{}
		src.Set("X-Request-Id", "384f0c79-64df-458c-89f4-d7e7ecb544d6")

		WriteFilteredHeaders(dst, src, nil)
		vals := dst.Values("X-Request-Id")
		if len(vals) != 1 || vals[0] != "384f0c79-64df-458c-89f4-d7e7ecb544d6" {
			t.Fatalf("expected single replaced X-Request-Id, got %v", vals)
		}
	})

	t.Run("collapses multiple upstream X-Request-Id headers into one", func(t *testing.T) {
		dst := http.Header{}
		dst.Set("X-Request-Id", "local-default-id")
		src := http.Header{}
		src.Add("X-Request-Id", "upstream-first-id")
		src.Add("X-Request-Id", "upstream-second-id")

		WriteFilteredHeaders(dst, src, nil)
		vals := dst.Values("X-Request-Id")
		if len(vals) != 1 || vals[0] != "upstream-first-id" {
			t.Fatalf("expected single upstream X-Request-Id, got %v", vals)
		}
	})

	t.Run("collapses comma-joined single upstream X-Request-Id header into one", func(t *testing.T) {
		dst := http.Header{}
		dst.Set("X-Request-Id", "local-default-id")
		src := http.Header{}
		src.Set("X-Request-Id", "e6c82ae9-7fcd-4dec-b1e6-983f03a80e24, e248ffcb-6290-4248-b171-f98dd3e7e32a")

		WriteFilteredHeaders(dst, src, nil)
		vals := dst.Values("X-Request-Id")
		if len(vals) != 1 || vals[0] != "e6c82ae9-7fcd-4dec-b1e6-983f03a80e24" {
			t.Fatalf("expected single collapsed X-Request-Id, got %v", vals)
		}
	})

	t.Run("preserves existing X-Request-Id when upstream omits it", func(t *testing.T) {
		dst := http.Header{}
		dst.Set("X-Request-Id", "4276cee5-69e9-497a-9318-f99c84625bac")
		src := http.Header{"Content-Type": {"application/json"}}

		WriteFilteredHeaders(dst, src, nil)
		vals := dst.Values("X-Request-Id")
		if len(vals) != 1 || vals[0] != "4276cee5-69e9-497a-9318-f99c84625bac" {
			t.Fatalf("expected existing X-Request-Id preserved, got %v", vals)
		}
	})
}

func TestFilterHeadersAllowsAnthropicRequestIDAndRateLimitHeadersByDefault(t *testing.T) {
	src := http.Header{}
	src.Set("Request-Id", "req_011Cabc123")
	src.Set("Anthropic-Ratelimit-Requests-Limit", "1000")
	src.Set("Anthropic-Ratelimit-Requests-Remaining", "999")
	src.Set("Anthropic-Ratelimit-Requests-Reset", "2026-12-02T12:00:00Z")
	src.Set("Anthropic-Ratelimit-Tokens-Limit", "400000")
	src.Set("Anthropic-Ratelimit-Tokens-Remaining", "399000")
	src.Set("Anthropic-Ratelimit-Tokens-Reset", "2026-12-02T12:00:00Z")
	src.Set("Anthropic-Ratelimit-Input-Tokens-Limit", "320000")
	src.Set("Anthropic-Ratelimit-Input-Tokens-Remaining", "319500")
	src.Set("Anthropic-Ratelimit-Input-Tokens-Reset", "2026-12-02T12:00:00Z")
	src.Set("Anthropic-Ratelimit-Output-Tokens-Limit", "80000")
	src.Set("Anthropic-Ratelimit-Output-Tokens-Remaining", "79500")
	src.Set("Anthropic-Ratelimit-Output-Tokens-Reset", "2026-12-02T12:00:00Z")
	src.Set("Anthropic-Organization-Id", "org_upstream_private")

	filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{}))
	for _, key := range []string{
		"Request-Id",
		"Anthropic-Ratelimit-Requests-Limit",
		"Anthropic-Ratelimit-Requests-Remaining",
		"Anthropic-Ratelimit-Requests-Reset",
		"Anthropic-Ratelimit-Tokens-Limit",
		"Anthropic-Ratelimit-Tokens-Remaining",
		"Anthropic-Ratelimit-Tokens-Reset",
		"Anthropic-Ratelimit-Input-Tokens-Limit",
		"Anthropic-Ratelimit-Input-Tokens-Remaining",
		"Anthropic-Ratelimit-Input-Tokens-Reset",
		"Anthropic-Ratelimit-Output-Tokens-Limit",
		"Anthropic-Ratelimit-Output-Tokens-Remaining",
		"Anthropic-Ratelimit-Output-Tokens-Reset",
	} {
		if got := filtered.Get(key); got != src.Get(key) {
			t.Fatalf("expected %s=%q, got %q", key, src.Get(key), got)
		}
	}
	if got := filtered.Get("Anthropic-Organization-Id"); got != "" {
		t.Fatalf("Anthropic-Organization-Id must not be globally allowlisted, got %q", got)
	}

	blocked := CompileHeaderFilter(config.ResponseHeaderConfig{
		Enabled:     true,
		ForceRemove: []string{"request-id", "anthropic-ratelimit-tokens-remaining", "anthropic-organization-id"},
	})
	if !blocked.IsForceRemoved("Anthropic-Organization-Id") {
		t.Fatal("expected IsForceRemoved to match case-insensitively")
	}
	var nilFilter *CompiledHeaderFilter
	if nilFilter.IsForceRemoved("request-id") {
		t.Fatal("nil filter must not report force removed")
	}
	filteredBlocked := FilterHeaders(src, blocked)
	if filteredBlocked.Get("Request-Id") != "" {
		t.Fatalf("expected ForceRemove to block Request-Id, got %q", filteredBlocked.Get("Request-Id"))
	}
	if filteredBlocked.Get("Anthropic-Ratelimit-Tokens-Remaining") != "" {
		t.Fatalf("expected ForceRemove to block Anthropic-Ratelimit-Tokens-Remaining, got %q", filteredBlocked.Get("Anthropic-Ratelimit-Tokens-Remaining"))
	}
}

func TestWriteFilteredHeadersDeduplicatesRequestID(t *testing.T) {
	dst := http.Header{}
	dst.Set("Request-Id", "req_local")
	src := http.Header{}
	src.Add("Request-Id", "req_upstream_1")
	src.Add("Request-Id", "req_upstream_2")

	WriteFilteredHeaders(dst, src, nil)
	vals := dst.Values("Request-Id")
	if len(vals) != 1 || vals[0] != "req_upstream_1" {
		t.Fatalf("expected single upstream Request-Id, got %v", vals)
	}
}

func TestFilterHeadersAllowsCodexModelsETagAndOpenAIModelByDefault(t *testing.T) {
	src := http.Header{}
	src.Set("X-Models-Etag", `"etag-codex-v0180"`)
	src.Set("Openai-Model", "gpt-6.3-astra")

	filtered := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{}))
	if got := filtered.Get("X-Models-Etag"); got != `"etag-codex-v0180"` {
		t.Fatalf("expected X-Models-Etag passthrough, got %q", got)
	}
	if got := filtered.Get("Openai-Model"); got != "gpt-6.3-astra" {
		t.Fatalf("expected Openai-Model passthrough, got %q", got)
	}

	blocked := FilterHeaders(src, CompileHeaderFilter(config.ResponseHeaderConfig{
		Enabled:     true,
		ForceRemove: []string{"x-models-etag", "openai-model"},
	}))
	if got := blocked.Get("X-Models-Etag"); got != "" {
		t.Fatalf("expected ForceRemove to block X-Models-Etag, got %q", got)
	}
	if got := blocked.Get("Openai-Model"); got != "" {
		t.Fatalf("expected ForceRemove to block Openai-Model, got %q", got)
	}
}
