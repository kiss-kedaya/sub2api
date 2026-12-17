package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestIsModelRateLimited(t *testing.T) {
	now := time.Now()
	future := now.Add(10 * time.Minute).Format(time.RFC3339)
	past := now.Add(-10 * time.Minute).Format(time.RFC3339)

	tests := []struct {
		name           string
		account        *Account
		requestedModel string
		expected       bool
	}{
		{
			name: "official model ID hit - claude-sonnet-4-5",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			expected:       true,
		},
		{
			name: "official model ID hit via mapping - request claude-3-5-sonnet, mapped to claude-sonnet-4-5",
			account: &Account{
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"claude-3-5-sonnet": "claude-sonnet-4-5",
					},
				},
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "claude-3-5-sonnet",
			expected:       true,
		},
		{
			name: "no rate limit - expired",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": past,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			expected:       false,
		},
		{
			name: "no rate limit - no matching key",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"gemini-3-flash": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			expected:       false,
		},
		{
			name:           "no rate limit - unsupported model",
			account:        &Account{},
			requestedModel: "gpt-4",
			expected:       false,
		},
		{
			name:           "no rate limit - empty model",
			account:        &Account{},
			requestedModel: "",
			expected:       false,
		},
		{
			name: "gemini model hit",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"gemini-3-pro-high": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "gemini-3-pro-high",
			expected:       true,
		},
		{
			name: "antigravity platform - gemini-3-pro-preview mapped to gemini-3-pro-high",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"gemini-3-pro-high": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "gemini-3-pro-preview",
			expected:       true,
		},
		{
			name: "antigravity platform - gemini family rate limit blocks mapped preview",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						antigravityGeminiModelRateLimitKey: map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "gemini-3-pro-preview",
			expected:       true,
		},
		{
			name: "antigravity platform - gemini family rate limit does not block claude",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						antigravityGeminiModelRateLimitKey: map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			expected:       false,
		},
		{
			name: "non-antigravity platform - gemini-3-pro-preview NOT mapped",
			account: &Account{
				Platform: PlatformGemini,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"gemini-3-pro-high": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "gemini-3-pro-preview",
			expected:       false, // gemini 平台不走 antigravity 映射
		},
		{
			name: "antigravity platform - claude-opus-4-5-thinking mapped to opus-4-6-thinking",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-opus-4-6-thinking": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "claude-opus-4-5-thinking",
			expected:       true,
		},
		{
			name: "no scope fallback - claude_sonnet should not match",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude_sonnet": map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "claude-3-5-sonnet-20241022",
			expected:       false,
		},
		{
			name: "openai image generation family key blocks image model",
			account: &Account{
				Platform: PlatformOpenAI,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						openAIImageGenerationRateLimitKey: map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "gpt-image-2",
			expected:       true,
		},
		{
			name: "openai image generation family key does not block text model",
			account: &Account{
				Platform: PlatformOpenAI,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						openAIImageGenerationRateLimitKey: map[string]any{
							"rate_limit_reset_at": future,
						},
					},
				},
			},
			requestedModel: "gpt-5.4",
			expected:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.account.isModelRateLimitedWithContext(context.Background(), tt.requestedModel)
			if result != tt.expected {
				t.Errorf("isModelRateLimited(%q) = %v, want %v", tt.requestedModel, result, tt.expected)
			}
		})
	}

}

func TestIsModelRateLimited_OpenAIImageGenerationIntentBlocksTextModelImageTool(t *testing.T) {
	future := time.Now().Add(10 * time.Minute).Format(time.RFC3339)
	account := &Account{
		Platform: PlatformOpenAI,
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				openAIImageGenerationRateLimitKey: map[string]any{
					"rate_limit_reset_at": future,
				},
			},
		},
	}

	require.False(t, account.isModelRateLimitedWithContext(context.Background(), "gpt-5.4"))
	require.True(t, account.isModelRateLimitedWithContext(WithOpenAIImageGenerationIntent(context.Background()), "gpt-5.4"))
}

func TestIsModelRateLimited_AntigravityImageDoesNotInheritGeminiFamilyLimit(t *testing.T) {
	require.Equal(t, []string{"gemini-nano-banana-3"}, antigravityModelRateLimitKeys("gemini-nano-banana-3"))
	require.Equal(t, []string{"gemini-3-pro-image"}, antigravityModelRateLimitKeys("gemini-3-pro-image"))
	require.Equal(t, []string{"gemini-2.5-pro", antigravityGeminiModelRateLimitKey}, antigravityModelRateLimitKeys("gemini-2.5-pro"))

	future := time.Now().Add(10 * time.Minute).Format(time.RFC3339)
	account := &Account{
		Platform: PlatformAntigravity,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"gemini-2.5-pro":       "gemini-2.5-pro",
				"gemini-3-pro-image":   "gemini-3-pro-image",
				"gemini-nano-banana-3": "gemini-nano-banana-3",
			},
		},
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				antigravityGeminiModelRateLimitKey: map[string]any{
					"rate_limit_reset_at": future,
				},
			},
		},
	}

	require.True(t, account.isModelRateLimitedWithContext(context.Background(), "gemini-2.5-pro"))
	require.False(t, account.isModelRateLimitedWithContext(context.Background(), "gemini-3-pro-image"))
	require.False(t, account.isModelRateLimitedWithContext(context.Background(), "gemini-nano-banana-3"))

	account.Extra = map[string]any{
		modelRateLimitsKey: map[string]any{
			"gemini-3-pro-image": map[string]any{
				"rate_limit_reset_at": future,
			},
		},
	}
	require.True(t, account.isModelRateLimitedWithContext(context.Background(), "gemini-3-pro-image"))
	require.False(t, account.isModelRateLimitedWithContext(context.Background(), "gemini-2.5-pro"))
	require.False(t, account.isModelRateLimitedWithContext(context.Background(), "gemini-nano-banana-3"))
}

func TestOpenAIModelCooldownSelectionReason(t *testing.T) {
	future := time.Now().Add(10 * time.Minute).Format(time.RFC3339)
	account := &Account{
		Platform:    PlatformOpenAI,
		Status:      StatusActive,
		Schedulable: true,
	}

	tests := []struct {
		name       string
		reason     string
		wantReason string
	}{
		{name: "real rate limit remains retryable", reason: "upstream_429_rate_limit", wantReason: "model_rate_limited"},
		{name: "model not found is terminal", reason: "upstream_404_model_not_found", wantReason: "model_not_supported"},
		{name: "plan gated model is terminal", reason: "upstream_400_codex_plan_gated_model", wantReason: "model_plan_gated"},
		{name: "legacy cooldown without reason remains retryable", reason: "", wantReason: "model_rate_limited"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limit := map[string]any{"rate_limit_reset_at": future}
			if tt.reason != "" {
				limit["reason"] = tt.reason
			}
			account.Extra = map[string]any{
				modelRateLimitsKey: map[string]any{"gpt-5.4-mini": limit},
			}

			got := openAICompatibleAccountEligibilityFailureReasonBeforeProfit(
				context.Background(), account, PlatformOpenAI, "gpt-5.4-mini", false, "",
			)
			require.Equal(t, tt.wantReason, got)

			scheduler := &defaultOpenAIAccountScheduler{}
			compatible, schedulerReason := scheduler.isAccountRequestCompatibleReason(
				context.Background(), account, OpenAIAccountScheduleRequest{
					Platform:       PlatformOpenAI,
					RequestedModel: "gpt-5.4-mini",
				},
			)
			require.False(t, compatible)
			require.Equal(t, tt.wantReason, schedulerReason)
		})
	}
}

func TestOpenAIModelCooldownSelectionReason_GlobalCooldown(t *testing.T) {
	globalReset := time.Now().Add(10 * time.Minute)
	account := &Account{
		Platform:         PlatformOpenAI,
		Status:           StatusActive,
		Schedulable:      true,
		RateLimitResetAt: &globalReset,
	}
	scheduler := &defaultOpenAIAccountScheduler{}

	compatible, reason := scheduler.isAccountRequestCompatibleReason(
		context.Background(), account, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-5.4-mini",
		},
	)

	require.False(t, compatible)
	require.Equal(t, "not_schedulable", reason)
}

func TestIsModelRateLimited_Antigravity_ThinkingAffectsModelKey(t *testing.T) {
	now := time.Now()
	future := now.Add(10 * time.Minute).Format(time.RFC3339)

	account := &Account{
		Platform: PlatformAntigravity,
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				"claude-sonnet-4-5-thinking": map[string]any{
					"rate_limit_reset_at": future,
				},
			},
		},
	}

	ctx := context.WithValue(context.Background(), ctxkey.ThinkingEnabled, true)
	if !account.isModelRateLimitedWithContext(ctx, "claude-sonnet-4-5") {
		t.Errorf("expected model to be rate limited")
	}
}

func TestGetModelRateLimitRemainingTime(t *testing.T) {
	now := time.Now()
	future10m := now.Add(10 * time.Minute).Format(time.RFC3339)
	future5m := now.Add(5 * time.Minute).Format(time.RFC3339)
	past := now.Add(-10 * time.Minute).Format(time.RFC3339)

	tests := []struct {
		name           string
		account        *Account
		requestedModel string
		minExpected    time.Duration
		maxExpected    time.Duration
	}{
		{
			name:           "nil account",
			account:        nil,
			requestedModel: "claude-sonnet-4-5",
			minExpected:    0,
			maxExpected:    0,
		},
		{
			name: "model rate limited - direct hit",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": future10m,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    9 * time.Minute,
			maxExpected:    11 * time.Minute,
		},
		{
			name: "model rate limited - via mapping",
			account: &Account{
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"claude-3-5-sonnet": "claude-sonnet-4-5",
					},
				},
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": future5m,
						},
					},
				},
			},
			requestedModel: "claude-3-5-sonnet",
			minExpected:    4 * time.Minute,
			maxExpected:    6 * time.Minute,
		},
		{
			name: "expired rate limit",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": past,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    0,
			maxExpected:    0,
		},
		{
			name:           "no rate limit data",
			account:        &Account{},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    0,
			maxExpected:    0,
		},
		{
			name: "no scope fallback",
			account: &Account{
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude_sonnet": map[string]any{
							"rate_limit_reset_at": future5m,
						},
					},
				},
			},
			requestedModel: "claude-3-5-sonnet-20241022",
			minExpected:    0,
			maxExpected:    0,
		},
		{
			name: "antigravity platform - claude-opus-4-5-thinking mapped to opus-4-6-thinking",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-opus-4-6-thinking": map[string]any{
							"rate_limit_reset_at": future5m,
						},
					},
				},
			},
			requestedModel: "claude-opus-4-5-thinking",
			minExpected:    4 * time.Minute,
			maxExpected:    6 * time.Minute,
		},
		{
			name: "antigravity platform - gemini family rate limit remaining",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						antigravityGeminiModelRateLimitKey: map[string]any{
							"rate_limit_reset_at": future10m,
						},
					},
				},
			},
			requestedModel: "gemini-3-pro-preview",
			minExpected:    9 * time.Minute,
			maxExpected:    11 * time.Minute,
		},
		{
			name: "antigravity platform - gemini family remaining ignored for claude",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						antigravityGeminiModelRateLimitKey: map[string]any{
							"rate_limit_reset_at": future10m,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    0,
			maxExpected:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.account.GetModelRateLimitRemainingTimeWithContext(context.Background(), tt.requestedModel)
			if result < tt.minExpected || result > tt.maxExpected {
				t.Errorf("GetModelRateLimitRemainingTime() = %v, want between %v and %v", result, tt.minExpected, tt.maxExpected)
			}
		})
	}
}

func TestGetRateLimitRemainingTime(t *testing.T) {
	now := time.Now()
	future15m := now.Add(15 * time.Minute).Format(time.RFC3339)
	future5m := now.Add(5 * time.Minute).Format(time.RFC3339)

	tests := []struct {
		name           string
		account        *Account
		requestedModel string
		minExpected    time.Duration
		maxExpected    time.Duration
	}{
		{
			name:           "nil account",
			account:        nil,
			requestedModel: "claude-sonnet-4-5",
			minExpected:    0,
			maxExpected:    0,
		},
		{
			name: "model rate limited - 15 minutes",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": future15m,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    14 * time.Minute,
			maxExpected:    16 * time.Minute,
		},
		{
			name: "only model rate limited",
			account: &Account{
				Platform: PlatformAntigravity,
				Extra: map[string]any{
					modelRateLimitsKey: map[string]any{
						"claude-sonnet-4-5": map[string]any{
							"rate_limit_reset_at": future5m,
						},
					},
				},
			},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    4 * time.Minute,
			maxExpected:    6 * time.Minute,
		},
		{
			name: "neither rate limited",
			account: &Account{
				Platform: PlatformAntigravity,
			},
			requestedModel: "claude-sonnet-4-5",
			minExpected:    0,
			maxExpected:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.account.GetRateLimitRemainingTimeWithContext(context.Background(), tt.requestedModel)
			if result < tt.minExpected || result > tt.maxExpected {
				t.Errorf("GetRateLimitRemainingTime() = %v, want between %v and %v", result, tt.minExpected, tt.maxExpected)
			}
		})
	}
}

func TestIsModelRateLimited_AnthropicFableFamilyKey(t *testing.T) {
	now := time.Now()
	future := now.Add(48 * time.Hour).Format(time.RFC3339)

	account := &Account{
		Platform: PlatformAnthropic,
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				anthropicFableRateLimitKey: map[string]any{
					"rate_limit_reset_at": future,
				},
			},
		},
	}

	tests := []struct {
		requestedModel string
		expected       bool
	}{
		{"claude-fable-5", true},
		{"claude-fable-5[1m]", true},      // 家族 key 覆盖变体
		{"Claude-Fable-5-20260601", true}, // 大小写不敏感
		{"claude-sonnet-4-6", false},      // 其他模型不受影响
		{"claude-opus-4-8", false},
	}

	for _, tc := range tests {
		t.Run(tc.requestedModel, func(t *testing.T) {
			got := account.isModelRateLimitedWithContext(context.Background(), tc.requestedModel)
			require.Equal(t, tc.expected, got)
			remaining := account.GetModelRateLimitRemainingTimeWithContext(context.Background(), tc.requestedModel)
			require.Equal(t, tc.expected, remaining > 0)
		})
	}
}

func TestIsAnthropicFableModel(t *testing.T) {
	require.True(t, isAnthropicFableModel("claude-fable-5"))
	require.True(t, isAnthropicFableModel("claude-fable-5[1m]"))
	require.True(t, isAnthropicFableModel("Claude-Fable-5"))
	require.False(t, isAnthropicFableModel("claude-sonnet-4-6"))
	require.False(t, isAnthropicFableModel(""))
}

func TestModelRateLimit_OpenAIUpstreamModelCooldownParity(t *testing.T) {
	future := time.Now().Add(10 * time.Minute).Format(time.RFC3339)

	t.Run("oauth normalized mapping matches upstream model cooldown", func(t *testing.T) {
		account := &Account{
			ID:          93301,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"astra-alias": "openai/gpt-6.2-astra",
					"gpt-6.2-sol": "gpt-6.2-sol",
				},
			},
			Extra: map[string]any{
				modelRateLimitsKey: map[string]any{
					"gpt-6.2-astra": map[string]any{
						"rate_limit_reset_at": future,
						"reason":              "upstream_503_overloaded",
					},
				},
			},
		}

		require.True(t, account.isModelRateLimitedWithContext(context.Background(), "astra-alias"))
		require.False(t, account.IsSchedulableForModel("astra-alias"))
		require.Greater(t, account.GetModelRateLimitRemainingTime("astra-alias"), time.Duration(0))
		reason, active := account.activeModelRateLimitReasonWithContext(context.Background(), "astra-alias")
		require.True(t, active)
		require.Equal(t, "upstream_503_overloaded", reason)
		require.True(t, account.IsSchedulableForModel("gpt-6.2-sol"))
	})

	t.Run("oauth legacy mapped key cooldown still hits", func(t *testing.T) {
		account := &Account{
			ID:          93302,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"astra-alias": "openai/gpt-6.2-astra",
				},
			},
			Extra: map[string]any{
				modelRateLimitsKey: map[string]any{
					"openai/gpt-6.2-astra": map[string]any{
						"rate_limit_reset_at": future,
					},
				},
			},
		}

		require.True(t, account.isModelRateLimitedWithContext(context.Background(), "astra-alias"))
		require.False(t, account.IsSchedulableForModel("astra-alias"))
	})

	t.Run("apikey passthrough matches actual upstream model cooldown", func(t *testing.T) {
		account := &Account{
			ID:          93303,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-6.2-astra": "gpt-6.2-sol",
					"gpt-6.2-sol":   "gpt-6.2-sol",
				},
			},
			Extra: map[string]any{
				"openai_passthrough": true,
				modelRateLimitsKey: map[string]any{
					"gpt-6.2-astra": map[string]any{
						"rate_limit_reset_at": future,
						"reason":              "upstream_429_rate_limit",
					},
				},
			},
		}

		require.True(t, account.isModelRateLimitedWithContext(context.Background(), "gpt-6.2-astra"))
		require.False(t, account.IsSchedulableForModel("gpt-6.2-astra"))
		require.True(t, account.IsSchedulableForModel("gpt-6.2-sol"))
	})

	t.Run("apikey passthrough compact checks compact upstream model not ordinary cooled model", func(t *testing.T) {
		account := &Account{
			ID:          93304,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-6.2-astra": "gpt-6.2-sol",
					"gpt-6.2-sol":   "gpt-6.2-sol",
				},
				"compact_model_mapping": map[string]any{
					"gpt-6.2-astra": "gpt-6.2-sol",
				},
			},
			Extra: map[string]any{
				"openai_passthrough":         true,
				"openai_compact_mode":        OpenAICompactModeForceOn,
				"openai_responses_supported": true,
				modelRateLimitsKey: map[string]any{
					"gpt-6.2-astra": map[string]any{
						"rate_limit_reset_at": future,
						"reason":              "upstream_429_rate_limit",
					},
				},
			},
		}

		// Ordinary Responses forwards gpt-6.2-astra, so cooldown on gpt-6.2-astra blocks it.
		require.False(t, account.IsSchedulableForModelWithContext(context.Background(), "gpt-6.2-astra"))

		// Legacy /responses/compact forwards gpt-6.2-sol, so cooldown only on gpt-6.2-astra must not reject it.
		compactCtx := WithOpenAIForwardModel(context.Background(), "gpt-6.2-astra", true)
		require.True(t, account.IsSchedulableForModelWithContext(compactCtx, "gpt-6.2-astra"))

		scheduler := &defaultOpenAIAccountScheduler{}
		ok, reason := scheduler.isAccountRequestCompatibleReason(context.Background(), account, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-6.2-astra",
			RequireCompact: true,
		})
		require.True(t, ok, "compact scheduler check should allow account when only ordinary model is cooled, got reason=%s", reason)

		okOrdinary, reasonOrdinary := scheduler.isAccountRequestCompatibleReason(context.Background(), account, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-6.2-astra",
			RequireCompact: false,
		})
		require.False(t, okOrdinary)
		require.Equal(t, "model_rate_limited", reasonOrdinary)

		// Cooling the compact target model gpt-6.2-sol must reject compact admission.
		cooledTarget := *account
		setAccountModelRateLimitSnapshot(&cooledTarget, "gpt-6.2-sol", time.Now().Add(10*time.Minute), "upstream_429_rate_limit", time.Now())
		require.False(t, cooledTarget.IsSchedulableForModelWithContext(compactCtx, "gpt-6.2-astra"))
		okTarget, reasonTarget := scheduler.isAccountRequestCompatibleReason(context.Background(), &cooledTarget, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-6.2-astra",
			RequireCompact: true,
		})
		require.False(t, okTarget)
		require.Equal(t, "model_rate_limited", reasonTarget)
	})

	t.Run("apikey passthrough compact respects gateway compact fallback model", func(t *testing.T) {
		account := &Account{
			ID:          93305,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-6.2-astra": "gpt-6.2-sol",
					"gpt-6.2-sol":   "gpt-6.2-sol",
				},
			},
			Extra: map[string]any{
				"openai_passthrough":         true,
				"openai_compact_mode":        OpenAICompactModeForceOn,
				"openai_responses_supported": true,
				modelRateLimitsKey: map[string]any{
					"gpt-6.2-astra": map[string]any{
						"rate_limit_reset_at": future,
						"reason":              "upstream_429_rate_limit",
					},
				},
			},
		}

		scheduler := &defaultOpenAIAccountScheduler{
			service: &OpenAIGatewayService{
				cfg: &config.Config{
					Gateway: config.GatewayConfig{OpenAICompactModel: "gpt-6.2-sol"},
				},
			},
		}
		ok, reason := scheduler.isAccountRequestCompatibleReason(context.Background(), account, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-6.2-astra",
			RequireCompact: true,
		})
		require.True(t, ok, "compact fallback model gpt-6.2-sol is healthy, got reason=%s", reason)
	})

	t.Run("copilot sdk compact skips compact mapping and fallback model", func(t *testing.T) {
		account := &Account{
			ID:          93306,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"compact_model_mapping": map[string]any{
					"gpt-6.2-astra": "gpt-6.2-sol",
				},
			},
			Extra: map[string]any{
				"openai_copilot_sdk":         true,
				"openai_compact_mode":        OpenAICompactModeForceOn,
				"openai_responses_supported": true,
				modelRateLimitsKey: map[string]any{
					"gpt-6.2-sol": map[string]any{
						"rate_limit_reset_at": future,
						"reason":              "upstream_429_rate_limit",
					},
				},
			},
		}

		scheduler := &defaultOpenAIAccountScheduler{
			service: &OpenAIGatewayService{
				cfg: &config.Config{
					Gateway: config.GatewayConfig{OpenAICompactModel: "gpt-6.2-sol"},
				},
			},
		}
		compactCtx := WithOpenAIForwardModel(context.Background(), "gpt-6.2-astra", true)
		require.True(t, account.IsSchedulableForModelWithContext(compactCtx, "gpt-6.2-astra"))
		ok, reason := scheduler.isAccountRequestCompatibleReason(compactCtx, account, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-6.2-astra",
			RequireCompact: true,
		})
		require.True(t, ok, "copilot sdk forwards requested model unchanged and must not be blocked by fallback cooldown, got reason=%s", reason)

		// Cooling the actually forwarded requested model gpt-6.2-astra still blocks Copilot.
		cooledReq := *account
		setAccountModelRateLimitSnapshot(&cooledReq, "gpt-6.2-astra", time.Now().Add(10*time.Minute), "upstream_429_rate_limit", time.Now())
		require.False(t, cooledReq.IsSchedulableForModelWithContext(compactCtx, "gpt-6.2-astra"))
		okReq, reasonReq := scheduler.isAccountRequestCompatibleReason(compactCtx, &cooledReq, OpenAIAccountScheduleRequest{
			Platform:       PlatformOpenAI,
			RequestedModel: "gpt-6.2-astra",
			RequireCompact: true,
		})
		require.False(t, okReq)
		require.Equal(t, "model_rate_limited", reasonReq)
	})
}
