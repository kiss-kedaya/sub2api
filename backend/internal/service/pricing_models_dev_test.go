package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type stubConditionalPricingClient struct {
	mu          sync.Mutex
	body        string
	etag        string
	hash        string
	calls       int
	hashCalls   int
	ifNoneMatch []string
}

func (c *stubConditionalPricingClient) FetchPricingJSON(_ context.Context, _ string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return []byte(c.body), nil
}

func (c *stubConditionalPricingClient) FetchPricingJSONConditional(_ context.Context, _ string, ifNoneMatch string) (*PricingConditionalFetchResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.ifNoneMatch = append(c.ifNoneMatch, ifNoneMatch)
	if c.etag != "" && ifNoneMatch == c.etag {
		return &PricingConditionalFetchResult{
			NotModified: true,
			ETag:        c.etag,
		}, nil
	}
	return &PricingConditionalFetchResult{
		Body: []byte(c.body),
		ETag: c.etag,
	}, nil
}

func (c *stubConditionalPricingClient) FetchHashText(_ context.Context, _ string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hashCalls++
	return c.hash, nil
}

func TestPricingModelsDev_FlatQuoteInheritsAllAdvancedFallbackFields(t *testing.T) {
	dir := t.TempDir()
	fallbackFile := filepath.Join(dir, "fallback.json")
	// 本仓 fallback 带完整高阶维度：Priority/Flex、1h 缓存、小时级缓存存储、>200k/>272k 长上下文阶梯、图片按张/Token 价、fallback-only 模型。
	require.NoError(t, os.WriteFile(fallbackFile, []byte(`{
		"claude-opus-5-5": {
			"litellm_provider": "anthropic",
			"mode": "chat",
			"input_cost_per_token": 4e-06,
			"output_cost_per_token": 2e-05,
			"input_cost_per_token_priority": 8e-06,
			"output_cost_per_token_priority": 4e-05,
			"cache_creation_input_token_cost": 5e-06,
			"cache_creation_input_token_cost_priority": 1e-05,
			"cache_creation_input_token_cost_above_1hr": 8e-06,
			"cache_read_input_token_cost": 2e-07,
			"cache_read_input_token_cost_priority": 4e-07,
			"input_cost_per_token_above_200k_tokens": 8e-06,
			"output_cost_per_token_above_200k_tokens": 3e-05,
			"supports_service_tier": true,
			"supports_prompt_caching": true
		},
		"gemini-2.5-pro": {
			"litellm_provider": "gemini",
			"mode": "chat",
			"input_cost_per_token": 1.25e-06,
			"output_cost_per_token": 1e-05,
			"cache_creation_input_token_cost": 1.25e-06,
			"cache_read_input_token_cost": 1.25e-07,
			"cache_storage_cost_per_token_per_hour": 4.5e-06,
			"input_cost_per_token_above_200k_tokens": 2.5e-06,
			"output_cost_per_token_above_200k_tokens": 1.5e-05,
			"supports_prompt_caching": true
		},
		"gemini-2.5-flash-image": {
			"litellm_provider": "vertex_ai-language-models",
			"mode": "image_generation",
			"input_cost_per_token": 3e-07,
			"output_cost_per_token": 2.5e-06,
			"cache_read_input_token_cost": 3e-08,
			"output_cost_per_image": 0.039,
			"output_cost_per_image_token": 3e-05,
			"input_cost_per_image_token": 8e-06,
			"cache_read_input_image_token_cost": 2e-06,
			"supports_service_tier": true
		},
		"claude-sonnet-4-5-20250929": {
			"litellm_provider": "anthropic",
			"mode": "chat",
			"input_cost_per_token": 3e-06,
			"output_cost_per_token": 1.5e-05,
			"cache_creation_input_token_cost": 3.75e-06,
			"cache_creation_input_token_cost_above_1hr": 6e-06,
			"cache_read_input_token_cost": 3e-07
		}
	}`), 0644))

	// 模拟 models.dev 仅返回 5 个扁平价（无 tiers、无 context_over_200k、无 1h 缓存、无 priority、无图片价）。
	modelsDevPayload := `{
		"anthropic": {
			"id": "anthropic",
			"models": {
				"claude-opus-5-5": {
					"id": "claude-opus-5-5",
					"cost": {"input": 4.2, "output": 21.0, "cache_read": 0.21, "cache_write": 5.25, "reasoning": 21.0},
					"limit": {"context": 1000000, "output": 128000}
				}
			}
		},
		"google": {
			"id": "google",
			"models": {
				"gemini-2.5-pro": {
					"id": "gemini-2.5-pro",
					"cost": {"input": 1.25, "output": 10.0, "cache_read": 0.25},
					"limit": {"context": 1048576, "output": 65536}
				},
				"gemini-2.5-flash-image": {
					"id": "gemini-2.5-flash-image",
					"cost": {"input": 0.35, "output": 2.8},
					"limit": {"context": 65536, "output": 32768}
				}
			}
		}
	}`

	svc := NewPricingService(&config.Config{
		Pricing: config.PricingConfig{
			DataDir:      dir,
			FallbackFile: fallbackFile,
		},
	}, nil)

	data, _, err := svc.buildPricingData([]byte(modelsDevPayload))
	require.NoError(t, err)
	svc.pricingData = data

	// 1. claude-opus-5-5: 基础价来自 models.dev (4.2/21/0.21/5.25)，高阶字段全部从 fallback 完整继承。
	opus := data["claude-opus-5-5"]
	require.NotNil(t, opus)
	require.InDelta(t, 4.2e-6, opus.InputCostPerToken, 1e-12)
	require.InDelta(t, 21e-6, opus.OutputCostPerToken, 1e-12)
	require.InDelta(t, 0.21e-6, opus.CacheReadInputTokenCost, 1e-12)
	require.InDelta(t, 5.25e-6, opus.CacheCreationInputTokenCost, 1e-12)
	require.InDelta(t, 8e-6, opus.CacheCreationInputTokenCostAbove1hr, 1e-12, "1h 缓存写入价不可丢失")
	require.InDelta(t, 8e-6, opus.InputCostPerTokenPriority, 1e-12, "Priority 输入价不可丢失")
	require.InDelta(t, 40e-6, opus.OutputCostPerTokenPriority, 1e-12, "Priority 输出价不可丢失")
	require.InDelta(t, 10e-6, opus.CacheCreationInputTokenCostPriority, 1e-12)
	require.InDelta(t, 0.4e-6, opus.CacheReadInputTokenCostPriority, 1e-12)
	require.True(t, opus.SupportsServiceTier)
	require.Equal(t, 200000, opus.LongContextInputTokenThreshold, ">200k 长上下文阶梯不可丢失")
	require.InDelta(t, 2.0, opus.LongContextInputCostMultiplier, 1e-12)
	require.InDelta(t, 1.5, opus.LongContextOutputCostMultiplier, 1e-12)
	require.Equal(t, 1000000, opus.MaxInputTokens)
	require.Equal(t, 128000, opus.MaxOutputTokens)
	require.Equal(t, 128000, opus.MaxTokens)

	// 2. gemini-2.5-pro: models.dev 缺失 cache_write / storage / >200k 阶梯，全部由 fallback 补齐。
	gem := data["gemini-2.5-pro"]
	require.NotNil(t, gem)
	require.Equal(t, "gemini", gem.LiteLLMProvider)
	require.InDelta(t, 1.25e-6, gem.InputCostPerToken, 1e-12)
	require.InDelta(t, 0.25e-6, gem.CacheReadInputTokenCost, 1e-12, "models.dev 缓存读价为主")
	require.InDelta(t, 1.25e-6, gem.CacheCreationInputTokenCost, 1e-12, "缺失的 cache_write 由 fallback 补齐")
	require.InDelta(t, 4.5e-6, gem.CacheStorageCostPerTokenPerHour, 1e-12, "按小时缓存存储价不可丢失")
	require.Equal(t, 200000, gem.LongContextInputTokenThreshold)
	require.InDelta(t, 2.0, gem.LongContextInputCostMultiplier, 1e-12)
	require.InDelta(t, 1.5, gem.LongContextOutputCostMultiplier, 1e-12)

	// 3. gemini-2.5-flash-image: 基础 token 价取 models.dev，图片按张/Token 价与 image_generation mode 完整保留。
	img := data["gemini-2.5-flash-image"]
	require.NotNil(t, img)
	require.InDelta(t, 0.35e-6, img.InputCostPerToken, 1e-12)
	require.InDelta(t, 2.8e-6, img.OutputCostPerToken, 1e-12)
	require.InDelta(t, 0.039, img.OutputCostPerImage, 1e-12, "图片按张价不可丢失")
	require.InDelta(t, 3e-5, img.OutputCostPerImageToken, 1e-12, "图片输出 token 价不可丢失")
	require.InDelta(t, 8e-6, img.InputCostPerImageToken, 1e-12, "图片输入 token 价不可丢失")
	require.InDelta(t, 2e-6, img.CacheReadInputImageTokenCost, 1e-12, "图片缓存读 token 价不可丢失")
	require.Equal(t, "image_generation", img.Mode)

	// 实际计费验证：>200k 长上下文、1h 缓存与按张生图均 0 漏收。
	billing := NewBillingService(&config.Config{}, svc)
	imgCost := billing.CalculateImageCost("gemini-2.5-flash-image", "1K", 2, nil, 1.0)
	require.InDelta(t, 0.078, imgCost.TotalCost, 1e-12)

	overCost, err := billing.CalculateCost("claude-opus-5-5", UsageTokens{
		InputTokens:           250000,
		OutputTokens:          1000,
		CacheCreationTokens:   10000,
		CacheCreation1hTokens: 10000,
	}, 1.0)
	require.NoError(t, err)
	require.True(t, overCost.LongContextBillingApplied)
	require.InDelta(t, 250000*4.2e-6*2.0, overCost.InputCost, 1e-10)
	require.InDelta(t, 1000*21e-6*1.5, overCost.OutputCost, 1e-10)
	require.InDelta(t, 10000*8e-6*2.0, overCost.CacheCreationCost, 1e-10)

	// 4. models.dev 未收录的日期版本模型仍从 fallback 补齐，绝不出现 0 元计费。
	dated := svc.GetModelPricing("claude-sonnet-4-5-20250929")
	require.NotNil(t, dated)
	require.InDelta(t, 3e-6, dated.InputCostPerToken, 1e-12)
	require.InDelta(t, 6e-6, dated.CacheCreationInputTokenCostAbove1hr, 1e-12)
}

func TestPricingModelsDev_ProviderWhitelistPriorityAndDirtyDataFiltering(t *testing.T) {
	payload := `{
		"openrouter": {
			"id": "openrouter",
			"models": {
				"gpt-5.4": {"id": "gpt-5.4", "cost": {"input": 0, "output": 0}, "limit": {"context": 999999999999}},
				"reseller-only-model": {"id": "reseller-only-model", "cost": {"input": 0.001, "output": 0.001}}
			}
		},
		"togetherai": {
			"id": "togetherai",
			"models": {
				"claude-opus-5": {"id": "claude-opus-5", "cost": {"input": 999, "output": 999}}
			}
		},
		"deepinfra": {
			"id": "deepinfra",
			"models": {
				"deepseek-v4-flash": {"id": "deepseek-v4-flash", "cost": {"input": 0, "output": 0}}
			}
		},
		"siliconflow": {
			"id": "siliconflow",
			"models": {
				"kimi-k3": {"id": "kimi-k3", "cost": {"input": 0, "output": 0}}
			}
		},
		"spoofed-reseller": {
			"id": "openai",
			"models": {
				"gpt-5.4": {"id": "gpt-5.4", "cost": {"input": 0.01, "output": 0.01}}
			}
		},
		"azure": {
			"id": "azure",
			"models": {
				"gpt-5.4": {"id": "gpt-5.4", "cost": {"input": 99, "output": 199}},
				"azure-only-zero": {"id": "azure-only-zero", "cost": {"input": 0, "output": 0}},
				"azure-only-paid": {"id": "azure-only-paid", "cost": {"input": 1.5, "output": 6.0}}
			}
		},
		"openai": {
			"id": "openai",
			"models": {
				"gpt-5.4": {
					"id": "gpt-5.4",
					"cost": {
						"input": 2.5,
						"output": 15.0,
						"cache_read": 0.25,
						"context_over_200k": {"input": 5.0, "output": 22.5},
						"tiers": [{"input": 5.0, "output": 22.5, "tier": {"type": "context", "size": 272000}}]
					},
					"limit": {"context": 1050000, "output": 128000}
				},
				"gpt-neg-price": {"id": "gpt-neg-price", "cost": {"input": -1.0, "output": 5.0}},
				"gpt-str-price": {"id": "gpt-str-price", "cost": {"input": "2.5", "output": 15.0}},
				"gpt-cny-price": {"id": "gpt-cny-price", "cost": {"currency": "CNY", "input": 10, "output": 20}},
				"gpt-per-call": {"id": "gpt-per-call", "cost": {"unit": "USD/request", "input": 1, "output": 1}},
				"gpt-id-mismatch": {"id": "other-id", "cost": {"input": 1, "output": 2}},
				"gpt-bad-limit": {
					"id": "gpt-bad-limit",
					"cost": {
						"input": 1.0,
						"output": 2.0,
						"tiers": [{"input": 2.0, "output": 4.0, "tier": {"type": "context", "size": 999999999}}]
					},
					"limit": {"context": -500, "output": 999999999999}
				}
			}
		},
		"alibaba": {
			"id": "alibaba",
			"models": {
				"kimi-k3": {"id": "kimi-k3", "cost": {"input": 99.0, "output": 199.0}},
				"deepseek-v4-flash-0731": {"id": "deepseek-v4-flash-0731", "cost": {"input": 0.44, "output": 1.32}},
				"qwen3.7-plus": {"id": "qwen3.7-plus", "cost": {"input": 0.4, "output": 1.2}}
			}
		},
		"moonshotai": {
			"id": "moonshotai",
			"models": {
				"kimi-k3": {"id": "kimi-k3", "cost": {"input": 3.0, "output": 15.0, "cache_read": 0.3}}
			}
		},
		"zai": {
			"id": "zai",
			"models": {
				"glm-5.3": {"id": "glm-5.3", "cost": {"input": 1.4, "output": 4.4, "cache_read": 0.26}}
			}
		},
		"zhipuai": {
			"id": "zhipuai",
			"models": {
				"glm-5.3": {"id": "glm-5.3", "cost": {"input": 0.89637, "output": 3.58548}},
				"glm-cn-only": {"id": "glm-cn-only", "cost": {"input": 0.5, "output": 1.5}}
			}
		}
	}`

	svc := &PricingService{}
	data, err := svc.parsePricingData([]byte(payload))
	require.NoError(t, err)

	// 第三方转售商模型必须被完全拦截。
	require.NotContains(t, data, "reseller-only-model")
	require.NotContains(t, data, "claude-opus-5")
	require.NotContains(t, data, "deepseek-v4-flash")

	// 直连首方 (openai) 必须胜过云平台 (azure) 与伪造转售商，且 tiers(272000) 优先于 context_over_200k(200000)。
	gpt54 := data["gpt-5.4"]
	require.NotNil(t, gpt54)
	require.Equal(t, "openai", gpt54.LiteLLMProvider)
	require.InDelta(t, 2.5e-6, gpt54.InputCostPerToken, 1e-12)
	require.InDelta(t, 15e-6, gpt54.OutputCostPerToken, 1e-12)
	require.Equal(t, 272000, gpt54.LongContextInputTokenThreshold)
	require.InDelta(t, 2.0, gpt54.LongContextInputCostMultiplier, 1e-12)
	require.InDelta(t, 1.5, gpt54.LongContextOutputCostMultiplier, 1e-12)
	require.Equal(t, 1050000, gpt54.MaxInputTokens)
	require.Equal(t, 128000, gpt54.MaxOutputTokens)

	// 云平台 $0/$0 占位条目被拦截，有价条目作为补充保留。
	require.NotContains(t, data, "azure-only-zero")
	require.Contains(t, data, "azure-only-paid")
	require.Equal(t, "azure", data["azure-only-paid"].LiteLLMProvider)

	// 跨厂商防护：alibaba 只能发布自家 qwen 模型，不能注入/覆盖 kimi 或 deepseek。
	require.Contains(t, data, "qwen3.7-plus")
	require.NotContains(t, data, "deepseek-v4-flash-0731")
	require.InDelta(t, 3.0e-6, data["kimi-k3"].InputCostPerToken, 1e-12)
	require.Equal(t, "moonshot", data["kimi-k3"].LiteLLMProvider)

	// 国际 USD 首方 (zai, rank 0) 优先于国内站 (zhipuai, rank 1)，后者仍补齐独有型号。
	require.InDelta(t, 1.4e-6, data["glm-5.3"].InputCostPerToken, 1e-12)
	require.Equal(t, "zhipu", data["glm-5.3"].LiteLLMProvider)
	require.InDelta(t, 0.5e-6, data["glm-cn-only"].InputCostPerToken, 1e-12)

	// 非法/脏数据必须全部过滤。
	require.NotContains(t, data, "gpt-neg-price")
	require.NotContains(t, data, "gpt-str-price")
	require.NotContains(t, data, "gpt-cny-price")
	require.NotContains(t, data, "gpt-per-call")
	require.NotContains(t, data, "gpt-id-mismatch")

	// 畸形上下文上限和畸形阶梯阈值必须被清洗，不得写入负值/畸形值。
	badLimit := data["gpt-bad-limit"]
	require.NotNil(t, badLimit)
	require.Zero(t, badLimit.MaxInputTokens)
	require.Zero(t, badLimit.MaxOutputTokens)
	require.Zero(t, badLimit.MaxTokens)
	require.Zero(t, badLimit.LongContextInputTokenThreshold)
}

func TestPricingModelsDev_ETagConditionalRefreshAndLegacyLiteLLMCompat(t *testing.T) {
	t.Run("ETag 304 Not Modified and refresh on change", func(t *testing.T) {
		dir := t.TempDir()
		client := &stubConditionalPricingClient{
			etag: `"mdev-etag-1"`,
			body: `{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":2.5,"output":15.0}}}}}`,
		}
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL:                config.DefaultPricingRemoteURL,
				HashURL:                  "",
				DataDir:                  dir,
				UpdateIntervalHours:      24,
				HashCheckIntervalMinutes: 10,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev", "raw.githubusercontent.com"},
				},
			},
		}
		svc := NewPricingService(cfg, client)
		require.NoError(t, svc.checkAndUpdatePricing())
		require.Equal(t, 1, client.calls)
		require.InDelta(t, 2.5e-6, svc.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)
		require.Equal(t, `"mdev-etag-1"`, svc.localETag)

		// 标记一个内存哨兵，确认 304 不会无意义重建。
		svc.pricingData["sentinel-304"] = &LiteLLMModelPricing{InputCostPerToken: 1e-6}
		require.NoError(t, svc.syncWithRemote())
		require.Equal(t, 2, client.calls)
		require.Equal(t, `"mdev-etag-1"`, client.ifNoneMatch[1])
		require.Contains(t, svc.pricingData, "sentinel-304", "304 Not Modified 不得重建内存表")

		// 服务端 ETag 与价格更新 → 200 OK 刷新内存与本地持久化 ETag。
		client.etag = `"mdev-etag-2"`
		client.body = `{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":3.0,"output":18.0}}}}}`
		require.NoError(t, svc.syncWithRemote())
		require.Equal(t, 3, client.calls)
		require.InDelta(t, 3.0e-6, svc.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)
		require.NotContains(t, svc.pricingData, "sentinel-304")
		require.Equal(t, `"mdev-etag-2"`, svc.localETag)

		// 模拟重启：新实例读取磁盘缓存与持久化 ETag，立刻携带 If-None-Match。
		restarted := NewPricingService(cfg, client)
		require.NoError(t, restarted.checkAndUpdatePricing())
		require.Equal(t, `"mdev-etag-2"`, client.ifNoneMatch[len(client.ifNoneMatch)-1])
		require.InDelta(t, 3.0e-6, restarted.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)

		// ForceUpdate 必须绕过 If-None-Match 强制拉取。
		require.NoError(t, restarted.ForceUpdate())
		require.Equal(t, "", client.ifNoneMatch[len(client.ifNoneMatch)-1])

		// 切换 remote_url 后，旧 URL 的 ETag 不可跨源复发。
		cfgOther := *cfg
		cfgOther.Pricing.RemoteURL = "https://raw.githubusercontent.com/Wei-Shaw/model-price-repo/main/model_prices_and_context_window.json"
		otherSvc := NewPricingService(&cfgOther, client)
		require.Equal(t, "", otherSvc.loadLocalETag(cfgOther.Pricing.RemoteURL, restarted.localBodyDigest))
	})

	t.Run("Legacy LiteLLM JSON with explicit hash_url remains compatible", func(t *testing.T) {
		dir := t.TempDir()
		legacyBody := `{"gpt-5.4":{"litellm_provider":"openai","mode":"chat","input_cost_per_token":2.5e-06,"output_cost_per_token":1.5e-05}}`
		sum := sha256.Sum256([]byte(legacyBody))
		hashHex := hex.EncodeToString(sum[:])

		client := &stubConditionalPricingClient{
			body: legacyBody,
			hash: hashHex,
		}
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL:                "https://raw.githubusercontent.com/Wei-Shaw/model-price-repo/main/model_prices_and_context_window.json",
				HashURL:                  "https://raw.githubusercontent.com/Wei-Shaw/model-price-repo/main/model_prices_and_context_window.sha256",
				DataDir:                  dir,
				UpdateIntervalHours:      24,
				HashCheckIntervalMinutes: 10,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev", "raw.githubusercontent.com"},
				},
			},
		}
		svc := NewPricingService(cfg, client)
		require.NoError(t, svc.checkAndUpdatePricing())
		require.Equal(t, 1, client.calls)
		require.InDelta(t, 2.5e-6, svc.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)

		// 哈希未变时 syncWithRemote 不触发重新下载。
		require.NoError(t, svc.syncWithRemote())
		require.Equal(t, 1, client.calls)
		require.GreaterOrEqual(t, client.hashCalls, 2)

		// 哈希变化时立即重新下载。
		client.body = `{"gpt-5.4":{"litellm_provider":"openai","mode":"chat","input_cost_per_token":3.5e-06,"output_cost_per_token":1.5e-05}}`
		client.hash = "new-remote-hash-abcdef"
		require.NoError(t, svc.syncWithRemote())
		require.Equal(t, 2, client.calls)
		require.InDelta(t, 3.5e-6, svc.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)
	})
}

func TestPricingModelsDev_XAIInclusiveThresholdAndProviderSync(t *testing.T) {
	payload := `{
		"xai": {
			"id": "xai",
			"models": {
				"grok-4.6": {
					"id": "grok-4.6",
					"cost": {
						"input": 2.0,
						"output": 6.0,
						"cache_read": 0.5,
						"tiers": [{"input": 4.0, "output": 12.0, "tier": {"type": "context", "size": 200000}}]
					}
				},
				"grok-4.7": {
					"id": "grok-4.7",
					"cost": {"input": 2.0, "output": 6.0, "cache_read": 0.5}
				}
			}
		},
		"openai": {"id": "openai", "models": {"gpt-5.4": {"id": "gpt-5.4", "cost": {"input": 2.5, "output": 15.0}}}},
		"anthropic": {"id": "anthropic", "models": {"claude-opus-5-5": {"id": "claude-opus-5-5", "cost": {"input": 4.0, "output": 20.0}}}},
		"google": {"id": "google", "models": {"gemini-2.5-pro": {"id": "gemini-2.5-pro", "cost": {"input": 1.25, "output": 10.0}}}},
		"deepseek": {"id": "deepseek", "models": {"deepseek-v4-flash": {"id": "deepseek-v4-flash", "cost": {"input": 0.15, "output": 0.6}}}},
		"moonshotai": {"id": "moonshotai", "models": {"kimi-k3": {"id": "kimi-k3", "cost": {"input": 3.0, "output": 15.0}}}},
		"zai": {"id": "zai", "models": {"glm-5.3": {"id": "glm-5.3", "cost": {"input": 1.4, "output": 4.4}}}},
		"minimax": {"id": "minimax", "models": {"MiniMax-M2.7": {"id": "MiniMax-M2.7", "cost": {"input": 0.3, "output": 1.2}}}}
	}`

	svc := newStubPricingServiceFromJSON(t, payload)

	// 验证所有平台的渠道「同步最新模型」ListModelNamesByProvider 均正常命中。
	require.Equal(t, []string{"grok-4.6", "grok-4.7"}, svc.ListModelNamesByProvider("xai"))
	require.Equal(t, []string{"gpt-5.4"}, svc.ListModelNamesByProvider("openai"))
	require.Equal(t, []string{"claude-opus-5-5"}, svc.ListModelNamesByProvider("anthropic"))
	require.Equal(t, []string{"gemini-2.5-pro"}, svc.ListModelNamesByProvider("gemini"))
	require.Equal(t, []string{"deepseek-v4-flash"}, svc.ListModelNamesByProvider("deepseek"))
	require.Equal(t, []string{"kimi-k3"}, svc.ListModelNamesByProvider("moonshot"))
	require.Equal(t, []string{"glm-5.3"}, svc.ListModelNamesByProvider("zhipu"))
	require.Equal(t, []string{"minimax-m2.7"}, svc.ListModelNamesByProvider("minimax"))

	// MiniMax 大小写查询均可命中。
	require.NotNil(t, svc.GetModelPricing("MiniMax-M2.7"))
	require.InDelta(t, 0.3e-6, svc.GetModelPricing("MiniMax-M2.7").InputCostPerToken, 1e-12)

	// 验证 xai 长上下文阈值含界判断（达到 200000 即触发 2x，199999 不触发）。
	billing := NewBillingService(&config.Config{}, svc)
	grokPricing, err := billing.GetModelPricing("grok-4.6")
	require.NoError(t, err)
	require.Equal(t, 200000, grokPricing.LongContextInputThreshold)
	require.True(t, grokPricing.LongContextThresholdInclusive, "models.dev xai 必须保持含界判断")

	atBoundary, err := billing.CalculateCost("grok-4.6", UsageTokens{InputTokens: 200000, OutputTokens: 1000}, 1.0)
	require.NoError(t, err)
	require.True(t, atBoundary.LongContextBillingApplied)
	require.InDelta(t, 200000*2e-6*2.0, atBoundary.InputCost, 1e-10)

	belowBoundary, err := billing.CalculateCost("grok-4.6", UsageTokens{InputTokens: 199999, OutputTokens: 1000}, 1.0)
	require.NoError(t, err)
	require.False(t, belowBoundary.LongContextBillingApplied)
}

func TestPricingModelsDev_OverridePriorityAndDroppedLadderGuard(t *testing.T) {
	dir := t.TempDir()
	fallbackPath := filepath.Join(dir, "fallback.json")
	require.NoError(t, os.WriteFile(fallbackPath, []byte(`{
		"gpt-5.4": {
			"litellm_provider": "openai",
			"mode": "chat",
			"input_cost_per_token": 2.5e-06,
			"output_cost_per_token": 1.5e-05,
			"input_cost_per_token_priority": 5e-06,
			"input_cost_per_token_above_272k_tokens": 5e-06,
			"output_cost_per_token_above_272k_tokens": 2.25e-05
		}
	}`), 0644))
	overridePath := filepath.Join(dir, "overrides.json")
	require.NoError(t, os.WriteFile(overridePath, []byte(`{
		"gpt-5.4": {
			"input_cost_per_token": 9e-06,
			"input_cost_per_token_priority": null,
			"long_context_input_token_threshold": 0
		}
	}`), 0644))

	modelsDevBody := `{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":2.5,"output":15.0}}}}}`
	svc := &PricingService{cfg: &config.Config{
		Pricing: config.PricingConfig{
			DataDir:      dir,
			FallbackFile: fallbackPath,
			OverrideFile: overridePath,
		},
	}}

	data, _, err := svc.buildPricingData([]byte(modelsDevBody))
	require.NoError(t, err)
	gpt := data["gpt-5.4"]
	require.NotNil(t, gpt)
	require.InDelta(t, 9e-6, gpt.InputCostPerToken, 1e-12, "override_file 必须保持最高静态覆盖优先级")
	require.Zero(t, gpt.InputCostPerTokenPriority, "override_file null 删除后不得被 fallback 复活")
	require.Zero(t, gpt.LongContextInputTokenThreshold, "override_file 显式 threshold=0 不得被 fallback 复活")

	// 验证 warnDroppedLongContextLadders 守卫：当热刷新导致阶梯静默丢失时必须打 WARN。
	logSink, restore := captureStructuredLog(t)
	defer restore()

	catalogFile := filepath.Join(dir, "model_pricing.json")
	require.NoError(t, os.WriteFile(catalogFile, []byte(`{
		"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":2.5,"output":15.0,"tiers":[{"input":5.0,"output":22.5,"tier":{"type":"context","size":272000}}]}}}}
	}`), 0644))
	guardSvc := &PricingService{cfg: &config.Config{Pricing: config.PricingConfig{DataDir: dir}}}
	require.NoError(t, guardSvc.loadPricingData(catalogFile))
	require.Equal(t, 272000, guardSvc.pricingData["gpt-5.4"].LongContextInputTokenThreshold)

	// 无 fallback 兜底时，远端 models.dev 突然删掉 tiers → 哨兵必须告警！
	require.NoError(t, os.WriteFile(catalogFile, []byte(modelsDevBody), 0644))
	require.NoError(t, guardSvc.loadPricingData(catalogFile))
	require.True(t, logSink.ContainsMessage("Long-context ladder dropped for 1 model(s) after reload: gpt-5.4"))
}

func TestPricingModelsDev_RealRepoFallbackPreservesAllLaddersOnFlatModelsDev(t *testing.T) {
	realFallback := filepath.Join("..", "..", "resources", "model-pricing", "model_prices_and_context_window.json")
	logSink, restore := captureStructuredLog(t)
	defer restore()

	dir := t.TempDir()
	svc := NewPricingService(&config.Config{
		Pricing: config.PricingConfig{
			DataDir:      dir,
			FallbackFile: realFallback,
		},
	}, nil)
	// 先加载出厂全量 fallback 快照。
	require.NoError(t, svc.loadPricingData(realFallback))

	// 再加载一份仅含扁平价的 models.dev 数据（覆盖核心旗舰模型）：不得触发任何阶梯丢失告警！
	flatModelsDev := `{
		"openai": {"id": "openai", "models": {
			"gpt-5.4": {"id": "gpt-5.4", "cost": {"input": 2.5, "output": 15.0, "cache_read": 0.25}},
			"gpt-5.5": {"id": "gpt-5.5", "cost": {"input": 5.0, "output": 30.0, "cache_read": 0.5}},
			"gpt-6-sol": {"id": "gpt-6-sol", "cost": {"input": 2.0, "output": 10.0, "cache_read": 0.2, "cache_write": 2.5}}
		}},
		"anthropic": {"id": "anthropic", "models": {
			"claude-opus-5-5": {"id": "claude-opus-5-5", "cost": {"input": 4.0, "output": 20.0, "cache_read": 0.2, "cache_write": 5.0}},
			"claude-sonnet-4-6": {"id": "claude-sonnet-4-6", "cost": {"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75}}
		}},
		"google": {"id": "google", "models": {
			"gemini-2.5-pro": {"id": "gemini-2.5-pro", "cost": {"input": 1.25, "output": 10.0, "cache_read": 0.125}},
			"gemini-2.5-flash-image": {"id": "gemini-2.5-flash-image", "cost": {"input": 0.3, "output": 2.5}}
		}},
		"xai": {"id": "xai", "models": {
			"grok-4.6": {"id": "grok-4.6", "cost": {"input": 2.0, "output": 6.0, "cache_read": 0.5}}
		}}
	}`
	catalogFile := filepath.Join(dir, "model_pricing.json")
	require.NoError(t, os.WriteFile(catalogFile, []byte(flatModelsDev), 0644))
	require.NoError(t, svc.loadPricingData(catalogFile))

	require.False(t, logSink.ContainsMessage("Long-context ladder dropped"), "扁平 models.dev + 仓内 fallback 合并不得丢失任何长上下文阶梯")
	require.Equal(t, 272000, svc.pricingData["gpt-5.4"].LongContextInputTokenThreshold)
	require.Equal(t, 272000, svc.pricingData["gpt-6-sol"].LongContextInputTokenThreshold)
	require.Equal(t, 200000, svc.pricingData["gemini-2.5-pro"].LongContextInputTokenThreshold)
	require.Equal(t, 200000, svc.pricingData["grok-4.6"].LongContextInputTokenThreshold)
	require.Equal(t, "xai", svc.pricingData["grok-4.6"].LiteLLMProvider)
	require.InDelta(t, 8e-6, svc.pricingData["claude-opus-5-5"].CacheCreationInputTokenCostAbove1hr, 1e-12)
	require.InDelta(t, 0.039, svc.pricingData["gemini-2.5-flash-image"].OutputCostPerImage, 1e-12)
}

func TestPricingModelsDev_ResellerOnlyPayloadFailsClosedAndMultiTierPicksSurchargedTier(t *testing.T) {
	t.Run("reseller-only payload returns error and preserves previous catalog", func(t *testing.T) {
		dir := t.TempDir()
		client := &stubConditionalPricingClient{
			etag: `"v1"`,
			body: `{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":2.5,"output":15.0}}}}}`,
		}
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL: config.DefaultPricingRemoteURL,
				DataDir:   dir,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev"},
				},
			},
		}
		svc := NewPricingService(cfg, client)
		require.NoError(t, svc.ForceUpdate())
		require.InDelta(t, 2.5e-6, svc.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)

		// 远端退化为仅含第三方转售商：必须拒绝并保留既有内存价目表。
		client.etag = `"v2"`
		client.body = `{"openrouter":{"id":"openrouter","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":0.01,"output":0.01}}}}}`
		require.Error(t, svc.ForceUpdate())
		require.InDelta(t, 2.5e-6, svc.GetModelPricing("gpt-5.4").InputCostPerToken, 1e-12)
	})

	t.Run("multi-tier skips non-surcharged tier and selects smallest surcharged tier", func(t *testing.T) {
		svc := newStubPricingServiceFromJSON(t, `{
			"openai": {
				"id": "openai",
				"models": {
					"gpt-tiered": {
						"id": "gpt-tiered",
						"cost": {
							"input": 2.0,
							"output": 10.0,
							"tiers": [
								{"input": 2.0, "output": 10.0, "tier": {"type": "context", "size": 32000}},
								{"input": 4.0, "output": 15.0, "tier": {"type": "context", "size": 200000}},
								{"input": 8.0, "output": 30.0, "tier": {"type": "context", "size": 500000}}
							]
						}
					}
				}
			}
		}`)
		got := svc.GetModelPricing("gpt-tiered")
		require.NotNil(t, got)
		require.Equal(t, 200000, got.LongContextInputTokenThreshold)
		require.InDelta(t, 2.0, got.LongContextInputCostMultiplier, 1e-12)
		require.InDelta(t, 1.5, got.LongContextOutputCostMultiplier, 1e-12)
	})
}

func TestPricingModelsDev_ReviewHardening(t *testing.T) {
	t.Run("incomplete chat quote without output is rejected in favor of fallback while embedding input-only stays valid", func(t *testing.T) {
		dir := t.TempDir()
		fallbackPath := filepath.Join(dir, "fallback.json")
		require.NoError(t, os.WriteFile(fallbackPath, []byte(`{
			"gpt-5.4": {
				"litellm_provider": "openai",
				"mode": "chat",
				"input_cost_per_token": 2.5e-06,
				"output_cost_per_token": 1.5e-05,
				"cache_read_input_token_cost": 2.5e-07
			}
		}`), 0644))
		modelsDev := `{
			"openai": {
				"id": "openai",
				"models": {
					"gpt-5.4": {"id": "gpt-5.4", "cost": {"input": 2.5}},
					"text-embedding-3-small": {"id": "text-embedding-3-small", "type": "embedding", "cost": {"input": 0.02}}
				}
			}
		}`
		svc := &PricingService{cfg: &config.Config{Pricing: config.PricingConfig{DataDir: dir, FallbackFile: fallbackPath}}}
		data, _, err := svc.buildPricingData([]byte(modelsDev))
		require.NoError(t, err)
		require.NotNil(t, data["gpt-5.4"])
		require.InDelta(t, 1.5e-5, data["gpt-5.4"].OutputCostPerToken, 1e-12, "incomplete chat quote must not zero out output rate")
		require.NotNil(t, data["text-embedding-3-small"])
		require.InDelta(t, 0.02e-6, data["text-embedding-3-small"].InputCostPerToken, 1e-12)
	})

	t.Run("explicit zero cache_read is preserved and not overwritten by fallback", func(t *testing.T) {
		dir := t.TempDir()
		fallbackPath := filepath.Join(dir, "fallback.json")
		require.NoError(t, os.WriteFile(fallbackPath, []byte(`{
			"gpt-5.4": {
				"litellm_provider": "openai",
				"mode": "chat",
				"input_cost_per_token": 2.5e-06,
				"output_cost_per_token": 1.5e-05,
				"cache_read_input_token_cost": 2.5e-07
			}
		}`), 0644))
		modelsDev := `{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":2.5,"output":15.0,"cache_read":0}}}}}`
		svc := &PricingService{cfg: &config.Config{Pricing: config.PricingConfig{DataDir: dir, FallbackFile: fallbackPath}}}
		data, _, err := svc.buildPricingData([]byte(modelsDev))
		require.NoError(t, err)
		require.Zero(t, data["gpt-5.4"].CacheReadInputTokenCost, "explicit cache_read: 0 must not be replaced by fallback")
	})

	t.Run("case-insensitive null override stays authoritative over mixed-case fallback", func(t *testing.T) {
		dir := t.TempDir()
		fallbackPath := filepath.Join(dir, "fallback.json")
		require.NoError(t, os.WriteFile(fallbackPath, []byte(`{
			"MiniMax-M2.7": {
				"litellm_provider": "minimax",
				"mode": "chat",
				"input_cost_per_token": 0.3e-06,
				"output_cost_per_token": 1.2e-06,
				"input_cost_per_token_priority": 0.6e-06,
				"cache_creation_input_token_cost_above_1hr": 0.5e-06
			}
		}`), 0644))
		overridePath := filepath.Join(dir, "overrides.json")
		require.NoError(t, os.WriteFile(overridePath, []byte(`{
			"minimax-m2.7": {
				"input_cost_per_token_priority": null
			}
		}`), 0644))
		modelsDev := `{"minimax":{"id":"minimax","models":{"MiniMax-M2.7":{"id":"MiniMax-M2.7","cost":{"input":0.3,"output":1.2}}}}}`
		svc := &PricingService{cfg: &config.Config{Pricing: config.PricingConfig{
			DataDir:      dir,
			FallbackFile: fallbackPath,
			OverrideFile: overridePath,
		}}}
		data, _, err := svc.buildPricingData([]byte(modelsDev))
		require.NoError(t, err)
		entry := data["minimax-m2.7"]
		require.NotNil(t, entry)
		require.Zero(t, entry.InputCostPerTokenPriority, "null override must stay deleted despite mixed-case fallback key")
		require.InDelta(t, 0.5e-6, entry.CacheCreationInputTokenCostAbove1hr, 1e-12, "unpatched fallback fields must still inherit")
	})

	t.Run("ETag rejects mismatched catalog body digest and normalizes trailing slash URL", func(t *testing.T) {
		dir := t.TempDir()
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL: "https://models.dev/api.json/",
				DataDir:   dir,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev"},
				},
			},
		}
		client := &stubConditionalPricingClient{
			etag: `"etag-digest-v1"`,
			body: `{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":2.5,"output":15.0}}}}}`,
		}
		svc := NewPricingService(cfg, client)
		require.NoError(t, svc.ForceUpdate())

		// Restart with matching file + trailing-slash RemoteURL must restore ETag.
		svc2 := NewPricingService(cfg, client)
		require.NoError(t, svc2.loadPricingData(svc2.getPricingFilePath()))
		require.Equal(t, `"etag-digest-v1"`, svc2.localETag)

		// Corrupting or reverting catalog file on disk must invalidate the persisted ETag.
		require.NoError(t, os.WriteFile(svc2.getPricingFilePath(), []byte(`{"openai":{"id":"openai","models":{"gpt-5.4":{"id":"gpt-5.4","cost":{"input":9.0,"output":18.0}}}}}`), 0644))
		svc3 := NewPricingService(cfg, client)
		require.NoError(t, svc3.loadPricingData(svc3.getPricingFilePath()))
		require.Empty(t, svc3.localETag, "mismatched catalog body digest must discard persisted ETag")
	})

	t.Run("service rejects unsolicited 304 without validator", func(t *testing.T) {
		dir := t.TempDir()
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL: config.DefaultPricingRemoteURL,
				DataDir:   dir,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev"},
				},
			},
		}
		badClient := &unsolicited304PricingClient{}
		svc := NewPricingService(cfg, badClient)
		err := svc.downloadPricingDataWithCondition(true)
		require.Error(t, err)
		require.Contains(t, err.Error(), "304")
	})

	t.Run("bare-metal default fallback missing on disk uses embedded catalog and derives Anthropic 1h cache rate", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir) // no ./resources/model-pricing directory on disk

		modelsDev := `{
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-haiku-4-5": {"id": "claude-haiku-4-5", "cost": {"input": 1, "output": 5, "cache_read": 0.1, "cache_write": 1.25}},
					"claude-haiku-5-5": {"id": "claude-haiku-5-5", "cost": {"input": 0.1, "output": 0.5, "cache_read": 0.01, "cache_write": 0.125, "tiers": [{"input": 0.5, "output": 2.5, "cache_read": 0.05, "cache_write": 0.625, "tier": {"type": "context", "size": 100000}}]}},
					"claude-sonnet-5-5": {"id": "claude-sonnet-5-5", "cost": {"input": 2, "output": 10, "cache_read": 0.1, "cache_write": 2.5}},
					"claude-opus-5-5": {"id": "claude-opus-5-5", "cost": {"input": 4, "output": 20, "cache_read": 0.2, "cache_write": 5}},
					"claude-fable-5-2": {"id": "claude-fable-5-2", "cost": {"input": 8, "output": 40, "cache_read": 0.2, "cache_write": 10}},
					"claude-future-6-opus": {"id": "claude-future-6-opus", "cost": {"input": 6, "output": 30, "cache_read": 0.6, "cache_write": 7.5}}
				}
			}
		}`
		svc := NewPricingService(&config.Config{
			Pricing: config.PricingConfig{
				DataDir:      dir,
				FallbackFile: config.DefaultPricingFallbackFile,
			},
		}, nil)
		data, _, err := svc.buildPricingData([]byte(modelsDev))
		require.NoError(t, err)

		require.InDelta(t, 2e-6, data["claude-haiku-4-5"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		require.InDelta(t, 2e-7, data["claude-haiku-5-5"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		require.InDelta(t, 4e-6, data["claude-sonnet-5-5"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		require.InDelta(t, 8e-6, data["claude-opus-5-5"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		require.InDelta(t, 1.6e-5, data["claude-fable-5-2"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		// Brand-new Claude model not yet in embedded snapshot still derives standard 2x input 1h cache write rate.
		require.InDelta(t, 1.2e-5, data["claude-future-6-opus"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		// Embedded fallback-only models (e.g. codex-auto-review) remain available without on-disk resources/.
		require.NotNil(t, data["codex-auto-review"])
		require.InDelta(t, 2e-7, data["codex-auto-review"].InputCostPerToken, 1e-12)
	})

	t.Run("explicit null or zero override suppresses derived 1h rate while override-only Claude derives 2x", func(t *testing.T) {
		dir := t.TempDir()
		overridePath := filepath.Join(dir, "overrides.json")
		require.NoError(t, os.WriteFile(overridePath, []byte(`{
			"claude-future-6-opus": {"cache_creation_input_token_cost_above_1hr": null},
			"claude-zero-override": {"cache_creation_input_token_cost_above_1hr": 0},
			"claude-custom-override-only": {
				"litellm_provider": "anthropic",
				"mode": "chat",
				"input_cost_per_token": 6e-06,
				"output_cost_per_token": 3e-05,
				"cache_creation_input_token_cost": 7.5e-06,
				"cache_read_input_token_cost": 6e-07
			},
			"claude-custom-override-only-zero": {
				"litellm_provider": "anthropic",
				"mode": "chat",
				"input_cost_per_token": 6e-06,
				"output_cost_per_token": 3e-05,
				"cache_creation_input_token_cost": 7.5e-06,
				"cache_creation_input_token_cost_above_1hr": 0,
				"cache_read_input_token_cost": 6e-07
			}
		}`), 0644))
		modelsDev := `{
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-future-6-opus": {"id": "claude-future-6-opus", "cost": {"input": 6, "output": 30, "cache_read": 0.6, "cache_write": 7.5}},
					"claude-zero-override": {"id": "claude-zero-override", "cost": {"input": 6, "output": 30, "cache_read": 0.6, "cache_write": 7.5}}
				}
			}
		}`
		svc := NewPricingService(&config.Config{
			Pricing: config.PricingConfig{
				DataDir:      dir,
				OverrideFile: overridePath,
			},
		}, nil)
		data, _, err := svc.buildPricingData([]byte(modelsDev))
		require.NoError(t, err)
		require.Zero(t, data["claude-future-6-opus"].CacheCreationInputTokenCostAbove1hr)
		require.Zero(t, data["claude-zero-override"].CacheCreationInputTokenCostAbove1hr)
		require.NotNil(t, data["claude-custom-override-only"])
		require.InDelta(t, 1.2e-5, data["claude-custom-override-only"].CacheCreationInputTokenCostAbove1hr, 1e-12)
		require.NotNil(t, data["claude-custom-override-only-zero"])
		require.Zero(t, data["claude-custom-override-only-zero"].CacheCreationInputTokenCostAbove1hr)
	})

	t.Run("co-located sibling disk cache update syncs stale process without waiting 24h", func(t *testing.T) {
		dir := t.TempDir()
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL:                config.DefaultPricingRemoteURL,
				DataDir:                  dir,
				UpdateIntervalHours:      24,
				HashCheckIntervalMinutes: 10,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev"},
				},
			},
		}
		legacyLiteLLM := `{"claude-haiku-4-5":{"litellm_provider":"anthropic","mode":"chat","input_cost_per_token":1e-06,"output_cost_per_token":5e-06,"cache_creation_input_token_cost":1.25e-06,"cache_creation_input_token_cost_above_1hr":2e-06,"cache_read_input_token_cost":1e-07}}`
		modelsDevBody := `{"anthropic":{"id":"anthropic","models":{"claude-haiku-4-5":{"id":"claude-haiku-4-5","cost":{"input":1.5,"output":7.5,"cache_read":0.15,"cache_write":1.875}}}}}`

		// Process A starts with legacy LiteLLM cache on disk and no ETag.
		require.NoError(t, os.WriteFile(filepath.Join(dir, "model_pricing.json"), []byte(legacyLiteLLM), 0644))
		client := &stubConditionalPricingClient{
			etag: `"mdev-v2"`,
			body: modelsDevBody,
		}
		procA := NewPricingService(cfg, client)
		require.NoError(t, procA.loadPricingData(procA.getPricingFilePath()))
		require.Empty(t, procA.localETag)
		require.InDelta(t, 1e-6, procA.GetModelPricing("claude-haiku-4-5").InputCostPerToken, 1e-12)

		// Process B (same host, shared DATA_DIR) downloads models.dev and writes new file + ETag.
		procB := NewPricingService(cfg, client)
		require.NoError(t, procB.ForceUpdate())
		require.Equal(t, `"mdev-v2"`, procB.localETag)

		// Process A runs syncWithRemote: must detect disk digest change, reload models.dev + ETag, and converge.
		require.NoError(t, procA.syncWithRemote())
		require.Equal(t, `"mdev-v2"`, procA.localETag)
		require.InDelta(t, 1.5e-6, procA.GetModelPricing("claude-haiku-4-5").InputCostPerToken, 1e-12)
		require.InDelta(t, 3.0e-6, procA.GetModelPricing("claude-haiku-4-5").CacheCreationInputTokenCostAbove1hr, 1e-12)
	})

	t.Run("startup immediately refreshes legacy LiteLLM disk cache when remote is models.dev", func(t *testing.T) {
		dir := t.TempDir()
		cfg := &config.Config{
			Pricing: config.PricingConfig{
				RemoteURL:                config.DefaultPricingRemoteURL,
				DataDir:                  dir,
				UpdateIntervalHours:      24,
				HashCheckIntervalMinutes: 10,
			},
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:      true,
					PricingHosts: []string{"models.dev"},
				},
			},
		}
		legacyLiteLLM := `{"claude-haiku-4-5":{"litellm_provider":"anthropic","mode":"chat","input_cost_per_token":1e-06,"output_cost_per_token":5e-06}}`
		require.NoError(t, os.WriteFile(filepath.Join(dir, "model_pricing.json"), []byte(legacyLiteLLM), 0644))

		client := &stubConditionalPricingClient{
			etag: `"mdev-fresh"`,
			body: `{"anthropic":{"id":"anthropic","models":{"claude-haiku-4-5":{"id":"claude-haiku-4-5","cost":{"input":1.2,"output":6.0,"cache_read":0.12,"cache_write":1.5}}}}}`,
		}
		svc := NewPricingService(cfg, client)
		require.NoError(t, svc.checkAndUpdatePricing())
		require.Equal(t, 1, client.calls, "legacy LiteLLM file must trigger immediate models.dev refresh on startup")
		require.Equal(t, `"mdev-fresh"`, svc.localETag)
		require.InDelta(t, 1.2e-6, svc.GetModelPricing("claude-haiku-4-5").InputCostPerToken, 1e-12)
		require.InDelta(t, 2.4e-6, svc.GetModelPricing("claude-haiku-4-5").CacheCreationInputTokenCostAbove1hr, 1e-12)
	})
}

type unsolicited304PricingClient struct{}

func (c *unsolicited304PricingClient) FetchPricingJSON(context.Context, string) ([]byte, error) {
	return nil, nil
}
func (c *unsolicited304PricingClient) FetchHashText(context.Context, string) (string, error) {
	return "", nil
}
func (c *unsolicited304PricingClient) FetchPricingJSONConditional(context.Context, string, string) (*PricingConditionalFetchResult, error) {
	return &PricingConditionalFetchResult{NotModified: true}, nil
}
