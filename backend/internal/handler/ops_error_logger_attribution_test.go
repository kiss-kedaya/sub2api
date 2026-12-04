package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestKeyPrefix(t *testing.T) {
	if got := keyPrefix("sk-3f2a9c7e", 8); got != "sk-3f2a9" {
		t.Errorf("keyPrefix=%q want %q", got, "sk-3f2a9")
	}
	if got := keyPrefix("abc", 8); got != "abc" {
		t.Errorf("short key should be returned as-is, got %q", got)
	}
}

func TestAPIKeyDisplayPrefix(t *testing.T) {
	t.Run("nil returns empty", func(t *testing.T) {
		if got := apiKeyDisplayPrefix(nil); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
	t.Run("persisted key_prefix preferred", func(t *testing.T) {
		got := apiKeyDisplayPrefix(&service.APIKey{KeyPrefix: "kp-12345"})
		if got != "kp-12345" {
			t.Fatalf("got %q, want %q", got, "kp-12345")
		}
	})
	t.Run("plaintext key fallback when long enough", func(t *testing.T) {
		got := apiKeyDisplayPrefix(&service.APIKey{Key: "test-key-prefix-value"})
		if got != "test-key" {
			t.Fatalf("got %q, want %q", got, "test-key")
		}
	})
	t.Run("empty key_prefix and key returns empty without recursion", func(t *testing.T) {
		if got := apiKeyDisplayPrefix(&service.APIKey{}); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
	t.Run("short plaintext key without key_prefix returns empty without recursion", func(t *testing.T) {
		if got := apiKeyDisplayPrefix(&service.APIKey{Key: "short"}); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}
