//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGeminiTokenCacheKey(t *testing.T) {
	accA := &Account{
		ID: 100,
		Credentials: map[string]any{
			"project_id":    "shared-project-123",
			"refresh_token": "refresh-a",
		},
	}
	accB := &Account{
		ID: 101,
		Credentials: map[string]any{
			"project_id":    "shared-project-123",
			"refresh_token": "refresh-a",
		},
	}
	accARotated := &Account{
		ID: 100,
		Credentials: map[string]any{
			"project_id":    "shared-project-123",
			"refresh_token": "refresh-rotated",
		},
	}
	accNilCreds := &Account{ID: 105, Credentials: nil}

	keyA := GeminiTokenCacheKey(accA)
	keyB := GeminiTokenCacheKey(accB)
	keyARotated := GeminiTokenCacheKey(accARotated)
	keyNil := GeminiTokenCacheKey(accNilCreds)

	require.Contains(t, keyA, "gemini:account:100:")
	require.NotContains(t, keyA, "shared-project-123", "project_id must never be used in cache key")
	require.Contains(t, keyB, "gemini:account:101:")
	require.NotEqual(t, keyA, keyB, "distinct accounts sharing project_id must never collide")
	require.NotEqual(t, keyA, keyARotated, "rotating refresh_token must change credential fingerprint")
	require.Contains(t, keyNil, "gemini:account:105:")
	require.Equal(t, "gemini:account:0", GeminiTokenCacheKey(nil))
}

func TestAntigravityTokenCacheKey(t *testing.T) {
	tests := []struct {
		name     string
		account  *Account
		expected string
	}{
		{
			name: "basic_account",
			account: &Account{
				ID: 200,
			},
			expected: "ag:account:200",
		},
		{
			name: "account_with_project_id_still_uses_account_id",
			account: &Account{
				ID: 201,
				Credentials: map[string]any{
					"project_id": "aicode-consumers",
				},
			},
			expected: "ag:account:201",
		},
		{
			name: "account_with_credentials",
			account: &Account{
				ID: 202,
				Credentials: map[string]any{
					"access_token": "test-token",
				},
			},
			expected: "ag:account:202",
		},
		{
			name: "account_id_zero",
			account: &Account{
				ID: 0,
			},
			expected: "ag:account:0",
		},
		{
			name: "large_account_id",
			account: &Account{
				ID: 9999999999,
			},
			expected: "ag:account:9999999999",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := AntigravityTokenCacheKey(tt.account)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestOpenAITokenCacheKey(t *testing.T) {
	tests := []struct {
		name     string
		account  *Account
		expected string
	}{
		{
			name: "basic_account",
			account: &Account{
				ID: 300,
			},
			expected: "openai:account:300",
		},
		{
			name: "account_with_credentials",
			account: &Account{
				ID: 301,
				Credentials: map[string]any{
					"access_token": "test-token",
				},
			},
			expected: "openai:account:301",
		},
		{
			name: "account_id_zero",
			account: &Account{
				ID: 0,
			},
			expected: "openai:account:0",
		},
		{
			name: "large_account_id",
			account: &Account{
				ID: 9999999999,
			},
			expected: "openai:account:9999999999",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := OpenAITokenCacheKey(tt.account)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestGrokTokenCacheKey(t *testing.T) {
	tests := []struct {
		name     string
		account  *Account
		expected string
	}{
		{
			name: "basic_account",
			account: &Account{
				ID: 350,
			},
			expected: "grok:account:350",
		},
		{
			name: "account_with_email_uses_account_id",
			account: &Account{
				ID: 351,
				Credentials: map[string]any{
					"email": "same-user@example.com",
				},
			},
			expected: "grok:account:351",
		},
		{
			name: "account_id_zero",
			account: &Account{
				ID: 0,
			},
			expected: "grok:account:0",
		},
		{
			name:     "nil_account",
			account:  nil,
			expected: "grok:account:0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := GrokTokenCacheKey(tt.account)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestGrokTokenCacheKeySeparatesAccountsWithSameEmail(t *testing.T) {
	first := &Account{
		ID: 351,
		Credentials: map[string]any{
			"email": "same-user@example.com",
		},
	}
	second := &Account{
		ID: 352,
		Credentials: map[string]any{
			"email": "same-user@example.com",
		},
	}

	require.NotEqual(t, GrokTokenCacheKey(first), GrokTokenCacheKey(second))
}

func TestClaudeTokenCacheKey(t *testing.T) {
	tests := []struct {
		name     string
		account  *Account
		expected string
	}{
		{
			name: "basic_account",
			account: &Account{
				ID: 400,
			},
			expected: "claude:account:400",
		},
		{
			name: "account_with_credentials",
			account: &Account{
				ID: 401,
				Credentials: map[string]any{
					"access_token": "claude-token",
				},
			},
			expected: "claude:account:401",
		},
		{
			name: "account_id_zero",
			account: &Account{
				ID: 0,
			},
			expected: "claude:account:0",
		},
		{
			name: "large_account_id",
			account: &Account{
				ID: 9999999999,
			},
			expected: "claude:account:9999999999",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ClaudeTokenCacheKey(tt.account)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestCacheKeyUniqueness(t *testing.T) {
	// 确保不同平台的缓存键不会冲突
	account := &Account{ID: 123}

	openaiKey := OpenAITokenCacheKey(account)
	claudeKey := ClaudeTokenCacheKey(account)

	require.NotEqual(t, openaiKey, claudeKey, "OpenAI and Claude cache keys should be different")
	require.Contains(t, openaiKey, "openai:")
	require.Contains(t, claudeKey, "claude:")
}
