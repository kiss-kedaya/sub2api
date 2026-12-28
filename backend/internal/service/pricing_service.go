package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	modelpricing "github.com/Wei-Shaw/sub2api/resources/model-pricing"
	"go.uber.org/zap"
)

var (
	openAIModelDatePattern = regexp.MustCompile(`-\d{8}$`)
	// aboveTierPricePattern 匹配 LiteLLM 长上下文绝对价字段名
	// （input_cost_per_token_above_272k_tokens / output_cost_per_token_above_200k_tokens 等）。
	// 带 _flex/_priority 服务档后缀的变体与 cache 侧字段不参与阈值/倍率折算。
	aboveTierPricePattern = regexp.MustCompile(`^(input|output)_cost_per_token_above_(\d+)k_tokens$`)
	// cacheTierPricePattern 匹配 cache 侧的长上下文绝对价字段名
	// （cache_creation_input_token_cost_above_200k_tokens、cache_read_input_token_cost_above_272k_tokens_priority、
	// cache_creation_input_token_cost_above_1hr_above_200k_tokens 等）。
	// 组 1 为基础价字段名主干，组 2 为 1h 缓存时长段（可为空），组 3 为服务档后缀（可为空）。
	cacheTierPricePattern = regexp.MustCompile(`^(cache_(?:creation|read)_input_token_cost)(_above_1hr)?_above_\d+k_tokens((?:_[a-z]+)?)$`)
	// Official GPT Image 2.5 token rates (2026-09-08):
	// https://developers.openai.com/api/docs/pricing#image-generation-models
	openAIGPTImage25FallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:            5e-06,
		CacheReadInputTokenCost:      1.25e-06,
		InputCostPerImageToken:       8e-06,
		CacheReadInputImageTokenCost: 2e-06,
		OutputCostPerImageToken:      3e-05,
		LiteLLMProvider:              "openai",
		Mode:                         "image_generation",
		SupportsPromptCaching:        true,
	}
	openAIGPT54FallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:       2.5e-06, // $2.5 per MTok
		OutputCostPerToken:      1.5e-05, // $15 per MTok
		CacheReadInputTokenCost: 2.5e-07, // $0.25 per MTok
		LiteLLMProvider:         "openai",
		Mode:                    "chat",
		SupportsPromptCaching:   true,
	}
	// GPT-6 Sol: $2/MTok input, $10/MTok output; priority 2x; long-context threshold 272k.
	openAIGPT6SolFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   2e-06,
		InputCostPerTokenPriority:           4e-06,
		OutputCostPerToken:                  1e-05,
		OutputCostPerTokenPriority:          2e-05,
		CacheCreationInputTokenCost:         2.5e-06,
		CacheCreationInputTokenCostPriority: 5e-06,
		CacheReadInputTokenCost:             2e-07,
		CacheReadInputTokenCostPriority:     4e-07,
		LongContextInputTokenThreshold:      272_000,
		LongContextInputCostMultiplier:      2,
		LongContextOutputCostMultiplier:     1.5,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	// GPT-6 Luna: $0.1/MTok input, $0.5/MTok output; priority 2x.
	openAIGPT6LunaFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   1e-07,
		InputCostPerTokenPriority:           2e-07,
		OutputCostPerToken:                  5e-07,
		OutputCostPerTokenPriority:          1e-06,
		CacheCreationInputTokenCost:         1.25e-07,
		CacheCreationInputTokenCostPriority: 2.5e-07,
		CacheReadInputTokenCost:             1e-08,
		CacheReadInputTokenCostPriority:     2e-08,
		// 与 catalog 及 sol 常量同口径：超 272k 走长上下文倍率。
		LongContextInputTokenThreshold:  272_000,
		LongContextInputCostMultiplier:  2,
		LongContextOutputCostMultiplier: 1.5,
		SupportsServiceTier:             true,
		LiteLLMProvider:                 "openai",
		Mode:                            "chat",
		SupportsPromptCaching:           true,
	}
	// Claude Opus 5.5: $4/MTok input, $20/MTok output; 5m cache write $5/MTok, 1h cache write $8/MTok; priority 2x.
	claudeOpus55FallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   4e-06,
		InputCostPerTokenPriority:           8e-06,
		OutputCostPerToken:                  2e-05,
		OutputCostPerTokenPriority:          4e-05,
		CacheCreationInputTokenCost:         5e-06,
		CacheCreationInputTokenCostPriority: 1e-05,
		CacheCreationInputTokenCostAbove1hr: 8e-06,
		CacheReadInputTokenCost:             2e-07,
		CacheReadInputTokenCostPriority:     4e-07,
		LiteLLMProvider:                     "anthropic",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT6AstraFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   1e-05,
		InputCostPerTokenPriority:           2e-05,
		OutputCostPerToken:                  5e-05,
		OutputCostPerTokenPriority:          1e-04,
		CacheCreationInputTokenCost:         1.25e-05,
		CacheCreationInputTokenCostPriority: 2.5e-05,
		CacheReadInputTokenCost:             1e-06,
		CacheReadInputTokenCostPriority:     2e-06,
		LongContextInputTokenThreshold:      272_000,
		LongContextInputCostMultiplier:      2,
		LongContextOutputCostMultiplier:     1.5,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT61TerraFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   1e-6,
		InputCostPerTokenPriority:           2e-6,
		OutputCostPerToken:                  5e-6,
		OutputCostPerTokenPriority:          10e-6,
		CacheCreationInputTokenCost:         1.25e-6,
		CacheCreationInputTokenCostPriority: 2.5e-6,
		CacheReadInputTokenCost:             0.05e-6,
		CacheReadInputTokenCostPriority:     0.1e-6,
		LongContextInputTokenThreshold:      272_000,
		LongContextInputCostMultiplier:      2,
		LongContextOutputCostMultiplier:     1.5,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT61SolFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   2e-6,
		InputCostPerTokenPriority:           4e-6,
		OutputCostPerToken:                  10e-6,
		OutputCostPerTokenPriority:          20e-6,
		CacheCreationInputTokenCost:         2.5e-6,
		CacheCreationInputTokenCostPriority: 5e-6,
		CacheReadInputTokenCost:             0.1e-6,
		CacheReadInputTokenCostPriority:     0.2e-6,
		LongContextInputTokenThreshold:      272_000,
		LongContextInputCostMultiplier:      2,
		LongContextOutputCostMultiplier:     1.5,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT62SolFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   1e-6,
		InputCostPerTokenPriority:           2e-6,
		OutputCostPerToken:                  5e-6,
		OutputCostPerTokenPriority:          10e-6,
		CacheCreationInputTokenCost:         1.25e-6,
		CacheCreationInputTokenCostPriority: 2.5e-6,
		CacheReadInputTokenCost:             0.05e-6,
		CacheReadInputTokenCostPriority:     0.1e-6,
		LongContextInputTokenThreshold:      272_000,
		LongContextInputCostMultiplier:      2,
		LongContextOutputCostMultiplier:     1.5,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT62AstraFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   8e-6,
		InputCostPerTokenPriority:           16e-6,
		OutputCostPerToken:                  40e-6,
		OutputCostPerTokenPriority:          80e-6,
		CacheCreationInputTokenCost:         10e-6,
		CacheCreationInputTokenCostPriority: 20e-6,
		CacheReadInputTokenCost:             0.4e-6,
		CacheReadInputTokenCostPriority:     0.8e-6,
		LongContextInputTokenThreshold:      272_000,
		LongContextInputCostMultiplier:      2,
		LongContextOutputCostMultiplier:     1.5,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	// Claude Sonnet 5.5: $2/MTok input, $10/MTok output; 5m cache write $2.5/MTok, 1h cache write $4/MTok; cache read $0.1/MTok.
	claudeSonnet55FallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken: 2e-6, OutputCostPerToken: 10e-6,
		CacheCreationInputTokenCost: 2.5e-6, CacheCreationInputTokenCostAbove1hr: 4e-6,
		CacheReadInputTokenCost: 0.1e-6,
		LiteLLMProvider:         "anthropic", Mode: "chat", SupportsPromptCaching: true,
	}
	// Claude Fable 5.2 / Mythos 5.2: $8/$40 per MTok, cache write $10 (5m) / $16 (1h),
	// cache read $0.2. Must be intercepted before the fable-5 family match.
	claude52FallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken: 8e-6, OutputCostPerToken: 40e-6,
		CacheCreationInputTokenCost: 10e-6, CacheCreationInputTokenCostAbove1hr: 16e-6,
		CacheReadInputTokenCost: 0.2e-6,
		LiteLLMProvider:         "anthropic", Mode: "chat", SupportsPromptCaching: true,
	}
	openAIGPT56SolFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   5e-06,
		InputCostPerTokenPriority:           1e-05,
		OutputCostPerToken:                  3e-05,
		OutputCostPerTokenPriority:          6e-05,
		CacheCreationInputTokenCost:         6.25e-06,
		CacheCreationInputTokenCostPriority: 1.25e-05,
		CacheReadInputTokenCost:             5e-07,
		CacheReadInputTokenCostPriority:     1e-06,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT56TerraFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   2e-06,
		InputCostPerTokenPriority:           4e-06,
		OutputCostPerToken:                  1.2e-05,
		OutputCostPerTokenPriority:          2.4e-05,
		CacheCreationInputTokenCost:         2.5e-06,
		CacheCreationInputTokenCostPriority: 5e-06,
		CacheReadInputTokenCost:             2e-07,
		CacheReadInputTokenCostPriority:     4e-07,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT56LunaFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:                   2e-07,
		InputCostPerTokenPriority:           4e-07,
		OutputCostPerToken:                  1.2e-06,
		OutputCostPerTokenPriority:          2.4e-06,
		CacheCreationInputTokenCost:         2.5e-07,
		CacheCreationInputTokenCostPriority: 5e-07,
		CacheReadInputTokenCost:             2e-08,
		CacheReadInputTokenCostPriority:     4e-08,
		SupportsServiceTier:                 true,
		LiteLLMProvider:                     "openai",
		Mode:                                "chat",
		SupportsPromptCaching:               true,
	}
	openAIGPT54MiniFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:       7.5e-07,
		OutputCostPerToken:      4.5e-06,
		CacheReadInputTokenCost: 7.5e-08,
		LiteLLMProvider:         "openai",
		Mode:                    "chat",
		SupportsPromptCaching:   true,
	}
	openAIGPT54NanoFallbackPricing = &LiteLLMModelPricing{
		InputCostPerToken:       2e-07,
		OutputCostPerToken:      1.25e-06,
		CacheReadInputTokenCost: 2e-08,
		LiteLLMProvider:         "openai",
		Mode:                    "chat",
		SupportsPromptCaching:   true,
	}
)

// tokenPriceOverrides tracks explicit nonnegative rates from pricing.override_file.
// Keeping provenance with the parsed card avoids rereading the file on billing hot paths.
type tokenPriceOverrides struct {
	input, output, cacheRead bool
	explicitFields           map[string]bool
}

func cloneExplicitOverrideFields(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]bool, len(src))
	maps.Copy(dst, src)
	return dst
}

// LiteLLMModelPricing LiteLLM价格数据结构
// 只保留我们需要的字段，使用指针来处理可能缺失的值
type LiteLLMModelPricing struct {
	aliasTarget                     string // Final catalog key for model-specific billing policies.
	priceOverrides                  tokenPriceOverrides
	CacheStorageCostPerTokenPerHour float64 `json:"cache_storage_cost_per_token_per_hour"`
	InputCostPerToken               float64 `json:"input_cost_per_token"`
	InputCostPerTokenExplicit       bool    `json:"-"`
	InputCostPerTokenPriority       float64 `json:"input_cost_per_token_priority"`
	OutputCostPerToken              float64 `json:"output_cost_per_token"`
	OutputCostPerTokenExplicit      bool    `json:"-"`
	OutputCostPerTokenPriority      float64 `json:"output_cost_per_token_priority"`
	CacheCreationInputTokenCost     float64 `json:"cache_creation_input_token_cost"`
	// CacheCreationInputTokenCostExplicit 为真表示价格表显式给出了缓存写入价。
	// GPT-6 Sol/Luna/6.1 的官方写入价低于输入价的 1.25 倍，必须靠它阻止按 1.25 倍回填。
	CacheCreationInputTokenCostExplicit bool    `json:"-"`
	CacheCreationInputTokenCostPriority float64 `json:"cache_creation_input_token_cost_priority"`
	CacheCreationInputTokenCostAbove1hr float64 `json:"cache_creation_input_token_cost_above_1hr"`
	CacheReadInputTokenCost             float64 `json:"cache_read_input_token_cost"`
	CacheReadInputTokenCostExplicit     bool    `json:"-"`
	CacheReadInputTokenCostPriority     float64 `json:"cache_read_input_token_cost_priority"`
	LongContextInputTokenThreshold      int     `json:"long_context_input_token_threshold,omitempty"`
	LongContextInputCostMultiplier      float64 `json:"long_context_input_cost_multiplier,omitempty"`
	LongContextOutputCostMultiplier     float64 `json:"long_context_output_cost_multiplier,omitempty"`
	// LongContextExplicit 为真表示价格表或 override 显式给出了 long_context_* 字段
	// （含显式 0 禁用阶梯），阻止回退层在字段级合并时重新注入阶梯。
	LongContextExplicit          bool    `json:"-"`
	SupportsServiceTier          bool    `json:"supports_service_tier"`
	LiteLLMProvider              string  `json:"litellm_provider"`
	Mode                         string  `json:"mode"`
	SupportsPromptCaching        bool    `json:"supports_prompt_caching"`
	MaxTokens                    int     `json:"max_tokens,omitempty"`
	MaxInputTokens               int     `json:"max_input_tokens,omitempty"`
	MaxOutputTokens              int     `json:"max_output_tokens,omitempty"`
	OutputCostPerImage           float64 `json:"output_cost_per_image"`             // 图片生成模型每张图片价格
	OutputCostPerImageToken      float64 `json:"output_cost_per_image_token"`       // 图片输出 token 价格
	InputCostPerImageToken       float64 `json:"input_cost_per_image_token"`        // 图片输入 token 价格（如 gpt-image-2 图片编辑）
	CacheReadInputImageTokenCost float64 `json:"cache_read_input_image_token_cost"` // 图片缓存输入 token 价格

	// TokenPricingAbsent 表示源数据中 input/output token 价格均缺失（仅有图片价）。
	// 此类条目只可用于图片计费，token 计费必须回退到 fallback 或 fail-closed，
	// 否则 token 流量会被按 $0 计费。零值（false）表示条目具备 token 价格。
	TokenPricingAbsent bool `json:"-"`
}

// PricingRemoteClient 远程价格数据获取接口
type PricingRemoteClient interface {
	FetchPricingJSON(ctx context.Context, url string) ([]byte, error)
	FetchHashText(ctx context.Context, url string) (string, error)
}

// PricingConditionalFetchResult 表示带 ETag 条件刷新的远程拉取结果。
type PricingConditionalFetchResult struct {
	Body        []byte
	ETag        string
	NotModified bool
}

// PricingConditionalRemoteClient 是 PricingRemoteClient 的可选扩展接口，
// 支持通过 HTTP If-None-Match / ETag 条件刷新（304 Not Modified）。
type PricingConditionalRemoteClient interface {
	FetchPricingJSONConditional(ctx context.Context, url string, ifNoneMatch string) (*PricingConditionalFetchResult, error)
}

// LiteLLMRawEntry 用于解析原始JSON数据
type LiteLLMRawEntry struct {
	AliasOf                             string   `json:"alias_of,omitempty"`
	CacheStorageCostPerTokenPerHour     *float64 `json:"cache_storage_cost_per_token_per_hour"`
	InputCostPerToken                   *float64 `json:"input_cost_per_token"`
	InputCostPerTokenPriority           *float64 `json:"input_cost_per_token_priority"`
	OutputCostPerToken                  *float64 `json:"output_cost_per_token"`
	OutputCostPerTokenPriority          *float64 `json:"output_cost_per_token_priority"`
	CacheCreationInputTokenCost         *float64 `json:"cache_creation_input_token_cost"`
	CacheCreationInputTokenCostPriority *float64 `json:"cache_creation_input_token_cost_priority"`
	CacheCreationInputTokenCostAbove1hr *float64 `json:"cache_creation_input_token_cost_above_1hr"`
	CacheReadInputTokenCost             *float64 `json:"cache_read_input_token_cost"`
	CacheReadInputTokenCostPriority     *float64 `json:"cache_read_input_token_cost_priority"`
	LongContextInputTokenThreshold      *int     `json:"long_context_input_token_threshold"`
	LongContextInputCostMultiplier      *float64 `json:"long_context_input_cost_multiplier"`
	LongContextOutputCostMultiplier     *float64 `json:"long_context_output_cost_multiplier"`
	SupportsServiceTier                 bool     `json:"supports_service_tier"`
	LiteLLMProvider                     string   `json:"litellm_provider"`
	Mode                                string   `json:"mode"`
	SupportsPromptCaching               bool     `json:"supports_prompt_caching"`
	MaxTokens                           *int     `json:"max_tokens"`
	MaxInputTokens                      *int     `json:"max_input_tokens"`
	MaxOutputTokens                     *int     `json:"max_output_tokens"`
	OutputCostPerImage                  *float64 `json:"output_cost_per_image"`
	OutputCostPerImageToken             *float64 `json:"output_cost_per_image_token"`
	InputCostPerImageToken              *float64 `json:"input_cost_per_image_token"`
	CacheReadInputImageTokenCost        *float64 `json:"cache_read_input_image_token_cost"`
}

const maxLoggedOpenAIImageFallbacks = 512

type openAIImageFallbackLogKey struct {
	model     string
	candidate string
}

// PricingService 动态价格服务
type PricingService struct {
	cfg                    *config.Config
	remoteClient           PricingRemoteClient
	downloadMu             sync.Mutex
	openRouterSyncMu       sync.Mutex
	mu                     sync.RWMutex
	pricingData            map[string]*LiteLLMModelPricing
	pricingKeys            []string
	pricingKeysSourceLen   int
	baseNameIndex          map[string]*LiteLLMModelPricing
	baseNameIndexSourceLen int
	lastUpdated            time.Time
	localHash              string
	localETag              string
	// localBodyDigest 记录已成功落盘到 model_pricing.json 的正文 SHA-256，用于与 ETag 绑定。
	localBodyDigest string
	// catalogGen 每次从下载或本地加载提交新主目录时递增，防止并发本地叠加层重载回写旧目录。
	catalogGen uint64
	// fallback/override 文件在最近一次成功重建时的内容指纹，定时器据此判断是否
	// 需要从本地目录缓存重建叠加层。
	customFilesHash string
	// openRouterDecisionsDigest 记录最近一次并入的 OpenRouter 决策模型目录指纹。
	openRouterDecisionsDigest string
	// openRouterDecisionCards / openRouterDecisionCardsDigest 缓存最新校验通过的远端
	// OpenRouter 决策模型价卡，确保无 data_dir 或落盘失败时仍能直接生效。
	openRouterDecisionCards       map[string]openRouterDecisionPriceCard
	openRouterDecisionCardsDigest string
	// lastPrimaryBody 缓存最近一次加载的主目录原文，供无磁盘缓存目录时叠加决策模型层重建。
	lastPrimaryBody []byte
	// 按 (model, candidate) 去重 OpenAI image fallback 调试日志，避免高频刷屏。
	imageFallbackLogged      sync.Map
	imageFallbackLoggedCount atomic.Int32
	// catalogDegraded 标记最近一次目录刷新失败或目录为空，供缺失定价守卫 fail-open。
	catalogDegraded atomic.Bool

	// 停止信号
	stopCh     chan struct{}
	stopCtx    context.Context
	stopCancel context.CancelFunc
	stopOnce   sync.Once
	wg         sync.WaitGroup
}

// NewPricingService 创建价格服务
func NewPricingService(cfg *config.Config, remoteClient PricingRemoteClient) *PricingService {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	s := &PricingService{
		cfg:          cfg,
		remoteClient: remoteClient,
		pricingData:  make(map[string]*LiteLLMModelPricing),
		stopCh:       make(chan struct{}),
		stopCtx:      stopCtx,
		stopCancel:   stopCancel,
	}
	return s
}

func (s *PricingService) backgroundContext() context.Context {
	if s != nil && s.stopCtx != nil {
		return s.stopCtx
	}
	return context.Background()
}

// Initialize 初始化价格服务
func (s *PricingService) Initialize() error {
	if BackgroundJobsDisabled() {
		// Keep request-time pricing available without startup network/file updates
		// or overwriting a data file that may be shared with the production process.
		fallbackFile := strings.TrimSpace(s.cfg.Pricing.FallbackFile)
		data, usedEmbedded, err := readDefaultOrDiskFallbackPricing(fallbackFile)
		if err != nil {
			return fmt.Errorf("read file failed: %w", err)
		}
		if usedEmbedded {
			return s.loadPricingDataFromBytes(data, "")
		}
		return s.loadPricingDataFromBytes(data, fallbackFile)
	}
	// 确保数据目录存在
	if err := os.MkdirAll(s.cfg.Pricing.DataDir, 0755); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to create data directory: %v", err)
	}

	// 首次加载价格数据
	if err := s.checkAndUpdatePricing(); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Initial load failed, using fallback: %v", err)
		if err := s.useFallbackPricing(); err != nil {
			s.catalogDegraded.Store(true)
			return fmt.Errorf("failed to load pricing data: %w", err)
		}
	}

	// 启动后台补充同步（OpenRouter 决策模型定价）与定时更新
	s.maybeStartOpenRouterDecisionStartupSync()
	s.startUpdateScheduler()

	s.mu.RLock()
	modelCount := len(s.pricingData)
	s.mu.RUnlock()
	logger.LegacyPrintf("service.pricing", "[Pricing] Service initialized with %d models", modelCount)
	return nil
}

// Stop 停止价格服务
func (s *PricingService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		if s.stopCancel != nil {
			s.stopCancel()
		}
		if s.stopCh != nil {
			close(s.stopCh)
		}
	})
	s.wg.Wait()
	logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Service stopped")
}

// startUpdateScheduler 启动定时调度器：每个周期先做远程目录哈希同步（配置了 remote_url 时），
// 再比对 fallback/override 文件指纹做本地热重载（配置了任一文件时）。两者都未配置则不启动。
func (s *PricingService) startUpdateScheduler() {
	if BackgroundJobsDisabled() {
		return
	}
	if s == nil || s.cfg == nil {
		return
	}
	remoteEnabled := strings.TrimSpace(s.cfg.Pricing.RemoteURL) != ""
	openRouterEnabled := strings.TrimSpace(s.cfg.Pricing.OpenRouterDecisionsURL) != ""
	watchCustom := s.hasCustomPricingFiles()
	if !remoteEnabled {
		logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Remote sync disabled: pricing remote URL is empty")
	}
	if !remoteEnabled && !openRouterEnabled && !watchCustom {
		return
	}

	hashInterval := time.Duration(s.cfg.Pricing.HashCheckIntervalMinutes) * time.Minute
	if hashInterval < time.Minute {
		hashInterval = 10 * time.Minute
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(hashInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if remoteEnabled {
					if err := s.syncWithRemote(); err != nil {
						s.catalogDegraded.Store(true)
						logger.LegacyPrintf("service.pricing", "[Pricing] Sync failed: %v", err)
					}
				}
				if openRouterEnabled {
					s.syncOpenRouterDecisionPricing(false)
				}
				if watchCustom {
					s.reloadIfCustomFilesChanged()
				}
			case <-s.stopCh:
				return
			}
		}
	}()

	logger.LegacyPrintf("service.pricing", "[Pricing] Update scheduler started (check every %v, remote sync=%t, custom file watch=%t)", hashInterval, remoteEnabled, watchCustom)
}

// checkAndUpdatePricing 检查并更新价格数据
func (s *PricingService) checkAndUpdatePricing() error {
	pricingFile := s.getPricingFilePath()

	// 检查本地文件是否存在
	if _, err := os.Stat(pricingFile); os.IsNotExist(err) {
		logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Local pricing file not found, downloading...")
		return s.downloadPricingData()
	}

	// 先加载本地文件（确保服务可用），再检查是否需要更新
	if err := s.loadPricingData(pricingFile); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to load local file, downloading: %v", err)
		return s.downloadPricingData()
	}

	// 如果配置了哈希URL，通过远程哈希检查是否有更新。本地文件已加载，服务已可用，
	// 校验放到后台做（带超时与优雅退出）：远端慢或不通时不挡冷启动与蓝绿健康检查。
	if strings.TrimSpace(s.cfg.Pricing.HashURL) != "" {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.checkRemoteHashOnStartup()
		}()
		return nil
	}

	if strings.TrimSpace(s.cfg.Pricing.RemoteURL) == "" {
		return nil
	}

	// 没有哈希URL时：若已有 ETag 且客户端支持条件刷新，走 If-None-Match 轻量校验；
	// 否则检查是否属于跨源切换残留的旧格式缓存，或按文件年龄检查是否需要更新。
	s.mu.RLock()
	localETag := s.localETag
	s.mu.RUnlock()
	if _, supportsConditional := s.remoteClient.(PricingConditionalRemoteClient); supportsConditional {
		if localETag != "" {
			if err := s.downloadPricingDataWithCondition(true); err != nil {
				logger.LegacyPrintf("service.pricing", "[Pricing] Conditional ETag check failed on startup, using existing file: %v", err)
			}
			return nil
		}
		if s.shouldForceRefreshLegacyCatalogForModelsDev(pricingFile) {
			logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Local pricing cache is legacy format while remote is models.dev, refreshing immediately...")
			if err := s.downloadPricingDataWithCondition(false); err != nil {
				logger.LegacyPrintf("service.pricing", "[Pricing] Download failed, using existing file: %v", err)
			}
			return nil
		}
	}

	info, err := os.Stat(pricingFile)
	if err != nil {
		return nil // 已加载本地文件
	}

	fileAge := time.Since(info.ModTime())
	maxAge := time.Duration(s.cfg.Pricing.UpdateIntervalHours) * time.Hour

	if fileAge > maxAge {
		logger.LegacyPrintf("service.pricing", "[Pricing] Local file is %v old, updating...", fileAge.Round(time.Hour))
		if err := s.downloadPricingDataWithCondition(true); err != nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] Download failed, using existing file: %v", err)
		}
	}

	return nil
}

// syncWithRemote 与远程同步（配置 hash_url 时走哈希比对；否则支持 ETag/If-None-Match 条件刷新并回退文件年龄）
func (s *PricingService) syncWithRemote() error {
	// 如果配置了哈希URL，从远程获取哈希进行比对
	if strings.TrimSpace(s.cfg.Pricing.HashURL) != "" {
		remoteHash, err := s.fetchRemoteHash()
		if err != nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] Failed to fetch remote hash: %v", err)
			return nil // 哈希获取失败不影响正常使用
		}

		s.mu.RLock()
		localHash := s.localHash
		hasPricingData := len(s.pricingData) > 0
		s.mu.RUnlock()

		if localHash == "" || remoteHash != localHash {
			logger.LegacyPrintf("service.pricing", "[Pricing] Remote hash differs (local=%s remote=%s), downloading new version...",
				localHash[:min(8, len(localHash))], remoteHash[:min(8, len(remoteHash))])
			return s.downloadPricingData()
		}
		if hasPricingData {
			s.catalogDegraded.Store(false)
		}
		logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Hash check passed, no update needed")
		return nil
	}

	pricingFile := s.getPricingFilePath()
	info, err := os.Stat(pricingFile)
	if err != nil {
		return s.downloadPricingDataWithCondition(false)
	}

	// 同机共享 DATA_DIR（如蓝绿新旧色或侧车）时，另一进程可能已更新磁盘上的 model_pricing.json
	// 并持续在 304 时 Chtimes 刷新 mtime。若磁盘正文哈希与内存不一致，先重载磁盘缓存与 ETag，
	// 避免旧进程因 localETag 为空且 fileAge 恒小于 24h 而永久滞留旧目录。
	if s.reloadIfPricingDiskFileChanged(pricingFile) {
		s.mu.RLock()
		localETag := s.localETag
		s.mu.RUnlock()
		if _, supportsConditional := s.remoteClient.(PricingConditionalRemoteClient); supportsConditional && localETag != "" {
			return s.downloadPricingDataWithCondition(true)
		}
		return nil
	}

	// 未配置 hash_url 时，若服务端提供了 ETag，每次定时周期做轻量 If-None-Match 校验（304 零正文传输）。
	s.mu.RLock()
	localETag := s.localETag
	s.mu.RUnlock()
	if _, supportsConditional := s.remoteClient.(PricingConditionalRemoteClient); supportsConditional && localETag != "" {
		return s.downloadPricingDataWithCondition(true)
	}

	// 服务端未提供 ETag（或旧客户端不支持条件请求）时，基于文件年龄刷新。
	fileAge := time.Since(info.ModTime())
	maxAge := time.Duration(s.cfg.Pricing.UpdateIntervalHours) * time.Hour

	if fileAge > maxAge {
		logger.LegacyPrintf("service.pricing", "[Pricing] File is %v old, downloading...", fileAge.Round(time.Hour))
		return s.downloadPricingDataWithCondition(true)
	}

	return nil
}

// hasCustomPricingFiles 报告是否配置了 fallback/override 任一文件路径（不要求文件存在）。
func (s *PricingService) hasCustomPricingFiles() bool {
	if s == nil || s.cfg == nil {
		return false
	}
	return strings.TrimSpace(s.cfg.Pricing.FallbackFile) != "" || strings.TrimSpace(s.cfg.Pricing.OverrideFile) != ""
}

// customPricingFilesFingerprint 返回 fallback、override 两个文件当前内容的联合 sha256。
// 每个文件以"长度前缀 + 正文"参与计算，不可读的文件按空正文处理；未配置任何文件返回空串。
func (s *PricingService) customPricingFilesFingerprint() string {
	if !s.hasCustomPricingFiles() {
		return ""
	}
	h := sha256.New()
	for _, path := range []string{s.cfg.Pricing.FallbackFile, s.cfg.Pricing.OverrideFile} {
		var body []byte
		if p := strings.TrimSpace(path); p != "" {
			body, _ = os.ReadFile(p)
		}
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(body)))
		_, _ = h.Write(size[:])
		_, _ = h.Write(body)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// validateCustomPricingFiles 要求每个已配置且存在的 fallback/override 文件可读且为 JSON
// 对象，任一不满足即返回带路径的错误；文件不存在视为该层为空，属合法状态。
func (s *PricingService) validateCustomPricingFiles() error {
	for _, path := range []string{s.cfg.Pricing.FallbackFile, s.cfg.Pricing.OverrideFile} {
		p := strings.TrimSpace(path)
		if p == "" {
			continue
		}
		body, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(body, &entries); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return nil
}

// reloadIfCustomFilesChanged 比对 fallback/override 文件指纹，与最近一次重建时不同则从
// 本地目录缓存重建内存数据。文件被删除视为该层清空，照常重建；文件存在但不可读或不是
// JSON 对象时保留当前数据且不更新指纹，下一轮会再次尝试并重复告警。目录正文与远程同步
// 锚点(localHash)不受本路径影响。
func (s *PricingService) reloadIfCustomFilesChanged() {
	fingerprint := s.customPricingFilesFingerprint()
	s.mu.RLock()
	unchanged := fingerprint == s.customFilesHash
	s.mu.RUnlock()
	if unchanged {
		return
	}
	if err := s.reloadCustomPricingLayers(); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Custom pricing file changed but reload failed: %v", err)
	}
}

// reloadCustomPricingLayers 读取本地目录缓存并重新叠加 fallback/override，只替换内存数据
// 与叠加层指纹。
func (s *PricingService) reloadCustomPricingLayers() error {
	pricingFile := s.getPricingFilePath()
	// 定价层文件可能在读取期间被替换。只有构建前后指纹一致时才提交，
	// 否则丢弃这次混合快照并重试，避免短暂应用不匹配的 fallback/override。
	var data map[string]*LiteLLMModelPricing
	var fingerprint, orDigest string
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		s.mu.RLock()
		genBefore := s.catalogGen
		s.mu.RUnlock()

		if validateErr := s.validateCustomPricingFiles(); validateErr != nil {
			return fmt.Errorf("validate custom pricing files: %w", validateErr)
		}
		before := s.customPricingFilesFingerprint()
		body, readErr := os.ReadFile(pricingFile)
		if readErr != nil {
			return fmt.Errorf("read file failed: %w", readErr)
		}
		data, fingerprint, orDigest, err = s.buildPricingDataWithLayers(body)
		if err != nil {
			return fmt.Errorf("parse pricing data: %w", err)
		}
		after := s.customPricingFilesFingerprint()
		if validateErr := s.validateCustomPricingFiles(); validateErr != nil {
			return fmt.Errorf("validate custom pricing files: %w", validateErr)
		}
		if before != after || after != fingerprint {
			if attempt == 2 {
				return fmt.Errorf("custom pricing files changed during reload")
			}
			continue
		}

		baseNameIndex := s.buildBaseNameIndex(data)
		pricingKeys := buildSortedPricingKeys(data)

		s.mu.Lock()
		if s.catalogGen != genBefore {
			s.mu.Unlock()
			if attempt == 2 {
				return fmt.Errorf("pricing catalog updated during custom layer reload")
			}
			continue
		}
		warnDroppedLongContextLadders(s.pricingData, data)
		s.pricingData = data
		s.pricingKeys = pricingKeys
		s.pricingKeysSourceLen = len(data)
		s.baseNameIndex = baseNameIndex
		s.baseNameIndexSourceLen = len(data)
		if s.openRouterDecisionsDigest != orDigest {
			s.catalogGen++
		}
		s.customFilesHash = fingerprint
		s.openRouterDecisionsDigest = orDigest
		s.resetImageFallbackLogCache()
		s.mu.Unlock()

		logger.LegacyPrintf("service.pricing", "[Pricing] Custom pricing files changed, reloaded %d models from %s", len(data), pricingFile)
		return nil
	}

	return fmt.Errorf("custom pricing files changed during reload")
}

// checkRemoteHashOnStartup 启动后在后台比对远程哈希，不同则下载；失败只记日志，沿用已加载的本地文件。
func (s *PricingService) checkRemoteHashOnStartup() {
	bgCtx := s.backgroundContext()
	if bgCtx.Err() != nil {
		return
	}
	remoteHash, err := s.fetchRemoteHashWithContext(bgCtx)
	if err != nil {
		if bgCtx.Err() != nil {
			return
		}
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to fetch remote hash on startup: %v", err)
		return
	}
	if bgCtx.Err() != nil {
		return
	}

	s.mu.RLock()
	localHash := s.localHash
	s.mu.RUnlock()

	if localHash == "" || remoteHash != localHash {
		logger.LegacyPrintf("service.pricing", "[Pricing] Remote hash differs on startup (local=%s remote=%s), downloading...",
			localHash[:min(8, len(localHash))], remoteHash[:min(8, len(remoteHash))])
		if err := s.downloadPricingData(); err != nil {
			if bgCtx.Err() != nil {
				return
			}
			logger.LegacyPrintf("service.pricing", "[Pricing] Download failed, using existing file: %v", err)
		}
	}
}

// downloadPricingData 从远程下载价格数据（强制全量拉取，不附带 If-None-Match）
func (s *PricingService) downloadPricingData() error {
	return s.downloadPricingDataWithCondition(false)
}

// downloadPricingDataWithCondition 从远程下载价格数据；useETag 为 true 且未配置 hash_url 时
// 通过 If-None-Match 请求条件刷新，收到 304 Not Modified 时跳过重建。
func (s *PricingService) downloadPricingDataWithCondition(useETag bool) error {
	if s == nil || s.cfg == nil {
		return fmt.Errorf("pricing service config is nil")
	}
	s.downloadMu.Lock()
	defer s.downloadMu.Unlock()

	remoteURL, err := s.validatePricingURL(s.cfg.Pricing.RemoteURL)
	if err != nil {
		return err
	}
	if s.remoteClient == nil {
		return fmt.Errorf("pricing remote client is nil")
	}
	logger.LegacyPrintf("service.pricing", "[Pricing] Downloading from %s", remoteURL)

	ctx, cancel := context.WithTimeout(s.backgroundContext(), 30*time.Second)
	defer cancel()

	// 获取远程哈希（用于同步锚点，不作为完整性校验）
	var remoteHash string
	hasHashURL := strings.TrimSpace(s.cfg.Pricing.HashURL) != ""
	if hasHashURL {
		remoteHash, err = s.fetchRemoteHashWithContext(ctx)
		if err != nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] Failed to fetch remote hash (continuing): %v", err)
		}
	}

	var (
		body    []byte
		newETag string
	)
	if condClient, ok := s.remoteClient.(PricingConditionalRemoteClient); ok {
		ifNoneMatch := ""
		var requestGen uint64
		if useETag && !hasHashURL {
			s.mu.RLock()
			ifNoneMatch = strings.TrimSpace(s.localETag)
			requestGen = s.catalogGen
			s.mu.RUnlock()
		}
		res, fetchErr := condClient.FetchPricingJSONConditional(ctx, remoteURL, ifNoneMatch)
		if fetchErr != nil {
			return fmt.Errorf("download failed: %w", fetchErr)
		}
		if res == nil {
			return fmt.Errorf("download failed: empty conditional response")
		}
		if res.NotModified {
			if ifNoneMatch == "" {
				return fmt.Errorf("download failed: unexpected 304 Not Modified without validator")
			}
			now := time.Now()
			etag := strings.TrimSpace(res.ETag)
			s.mu.Lock()
			if s.catalogGen != requestGen {
				s.mu.Unlock()
				return nil
			}
			s.lastUpdated = now
			if etag != "" {
				s.localETag = etag
			}
			diskDigest := s.localBodyDigest
			if etag != "" && diskDigest != "" {
				s.saveLocalETag(remoteURL, diskDigest, etag)
			}
			s.mu.Unlock()
			s.catalogDegraded.Store(false)
			_ = os.Chtimes(s.getPricingFilePath(), now, now)
			logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Remote ETag unchanged (304 Not Modified), skipping download")
			return nil
		}
		body = res.Body
		newETag = strings.TrimSpace(res.ETag)
	} else {
		body, err = s.remoteClient.FetchPricingJSON(ctx, remoteURL)
		if err != nil {
			return fmt.Errorf("download failed: %w", err)
		}
	}

	// 哈希校验：不匹配时仅告警，不阻止更新
	// 远程哈希文件可能与数据文件不同步（如维护者更新了数据但未更新哈希文件）
	dataHash := sha256.Sum256(body)
	dataHashStr := hex.EncodeToString(dataHash[:])
	if remoteHash != "" && !strings.EqualFold(remoteHash, dataHashStr) {
		logger.LegacyPrintf("service.pricing", "[Pricing] Hash mismatch warning: remote=%s data=%s (hash file may be out of sync)",
			remoteHash[:min(8, len(remoteHash))], dataHashStr[:8])
	}

	// 保存到本地文件
	pricingFile := s.getPricingFilePath()
	bodySaved := false
	if err := atomicWriteFile(pricingFile, body, 0644); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to save file: %v", err)
	} else {
		bodySaved = true
	}

	// 只有远程哈希与下载正文一致时才将其作为同步锚点。
	// 不匹配时保留正文哈希，让下一轮同步重试，避免旧数据被误标为最新。
	syncHash := dataHashStr
	if strings.EqualFold(remoteHash, dataHashStr) {
		syncHash = remoteHash
	}
	hashFile := s.getHashFilePath()
	if err := atomicWriteFile(hashFile, []byte(syncHash+"\n"), 0644); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to save hash: %v", err)
	}
	diskDigest := ""
	if bodySaved {
		diskDigest = dataHashStr
		s.saveLocalETag(remoteURL, diskDigest, newETag)
	} else {
		// 正文未成功落盘时清除旧 ETag 文件，避免重启后拿新版 ETag 对旧正文发 304。
		s.saveLocalETag(remoteURL, "", "")
	}

	var (
		data            map[string]*LiteLLMModelPricing
		customFilesHash string
		orDigest        string
		baseNameIndex   map[string]*LiteLLMModelPricing
		pricingKeys     []string
		committed       bool
	)
	for attempt := 0; attempt < 3; attempt++ {
		s.mu.RLock()
		genBefore := s.catalogGen
		s.mu.RUnlock()

		data, customFilesHash, orDigest, err = s.buildPricingDataWithLayers(body)
		if err != nil {
			return fmt.Errorf("parse pricing data: %w", err)
		}
		baseNameIndex = s.buildBaseNameIndex(data)
		pricingKeys = buildSortedPricingKeys(data)

		// 更新内存数据：若构建期间决策模型或叠加层已提交新代次，则重建避免回滚到旧价。
		s.mu.Lock()
		if s.catalogGen != genBefore && attempt < 2 {
			s.mu.Unlock()
			continue
		}
		warnDroppedLongContextLadders(s.pricingData, data)
		s.pricingData = data
		s.pricingKeys = pricingKeys
		s.pricingKeysSourceLen = len(data)
		s.baseNameIndex = baseNameIndex
		s.baseNameIndexSourceLen = len(data)
		s.lastUpdated = time.Now()
		s.localHash = syncHash
		if bodySaved {
			s.localETag = newETag
		} else {
			s.localETag = ""
		}
		s.localBodyDigest = diskDigest
		s.lastPrimaryBody = append([]byte(nil), body...)
		s.catalogGen++
		s.customFilesHash = customFilesHash
		s.openRouterDecisionsDigest = orDigest
		s.resetImageFallbackLogCache()
		s.mu.Unlock()
		committed = true
		break
	}
	if !committed {
		return fmt.Errorf("pricing catalog updated concurrently during primary refresh")
	}
	s.catalogDegraded.Store(len(data) == 0)

	logger.LegacyPrintf("service.pricing", "[Pricing] Downloaded %d models successfully", len(data))
	return nil
}

// parsePricingData 解析价格数据（自动识别 models.dev 嵌套 JSON 与 LiteLLM 扁平 JSON 两种格式）
func (s *PricingService) parsePricingData(body []byte) (map[string]*LiteLLMModelPricing, error) {
	// 首先解析为 map[string]json.RawMessage
	var rawData map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawData); err != nil {
		return nil, fmt.Errorf("parse raw JSON: %w", err)
	}
	skipped := 0
	if isModelsDevPricingPayload(rawData) {
		rawData, skipped = convertModelsDevToFlatRawMap(rawData)
	}
	// The remote catalog can retain the older Sonnet 5.5 cache-read rate.
	// Correct its base card before explicit local overrides are merged so both
	// exact catalog matches and family fallbacks use the current base price.
	for modelName, rawEntry := range rawData {
		if !claude.IsSonnet55(modelName) {
			continue
		}
		patch := json.RawMessage(`{"cache_read_input_token_cost": 1e-7}`)
		if corrected, ok := mergePricingOverrideEntry(rawEntry, patch); ok {
			rawData[modelName] = corrected
		}
	}
	priceOverrides, targets := s.resolvePricingEntries(rawData)

	result := make(map[string]*LiteLLMModelPricing)
	var orphanCacheTiers, lopsidedLadders []string

	for modelName, rawEntry := range rawData {
		// 跳过 sample_spec 等文档条目
		if modelName == "sample_spec" {
			continue
		}

		// 尝试解析每个条目
		var entry LiteLLMRawEntry
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			skipped++
			continue
		}

		// 只保留有有效价格的条目
		if !entry.hasPrice() {
			continue
		}

		// 过滤负价、NaN、Inf 等脏数据，防止损坏账单。
		if !isValidPricingFloatPtr(entry.InputCostPerToken) ||
			!isValidPricingFloatPtr(entry.OutputCostPerToken) ||
			!isValidPricingFloatPtr(entry.InputCostPerTokenPriority) ||
			!isValidPricingFloatPtr(entry.OutputCostPerTokenPriority) ||
			!isValidPricingFloatPtr(entry.CacheCreationInputTokenCost) ||
			!isValidPricingFloatPtr(entry.CacheCreationInputTokenCostPriority) ||
			!isValidPricingFloatPtr(entry.CacheCreationInputTokenCostAbove1hr) ||
			!isValidPricingFloatPtr(entry.CacheStorageCostPerTokenPerHour) ||
			!isValidPricingFloatPtr(entry.CacheReadInputTokenCost) ||
			!isValidPricingFloatPtr(entry.CacheReadInputTokenCostPriority) ||
			!isValidPricingFloatPtr(entry.OutputCostPerImage) ||
			!isValidPricingFloatPtr(entry.OutputCostPerImageToken) ||
			!isValidPricingFloatPtr(entry.InputCostPerImageToken) ||
			!isValidPricingFloatPtr(entry.CacheReadInputImageTokenCost) {
			skipped++
			continue
		}

		pricing := &LiteLLMModelPricing{
			aliasTarget:           targets[modelName],
			priceOverrides:        priceOverrides[modelName],
			LiteLLMProvider:       entry.LiteLLMProvider,
			Mode:                  entry.Mode,
			SupportsPromptCaching: entry.SupportsPromptCaching,
			SupportsServiceTier:   entry.SupportsServiceTier,
			TokenPricingAbsent:    entry.InputCostPerToken == nil && entry.OutputCostPerToken == nil,
		}

		if entry.InputCostPerToken != nil {
			pricing.InputCostPerToken = *entry.InputCostPerToken
			pricing.InputCostPerTokenExplicit = true
		}
		if entry.InputCostPerTokenPriority != nil {
			pricing.InputCostPerTokenPriority = *entry.InputCostPerTokenPriority
		}
		if entry.OutputCostPerToken != nil {
			pricing.OutputCostPerToken = *entry.OutputCostPerToken
			pricing.OutputCostPerTokenExplicit = true
		}
		if entry.OutputCostPerTokenPriority != nil {
			pricing.OutputCostPerTokenPriority = *entry.OutputCostPerTokenPriority
		}
		if entry.CacheCreationInputTokenCost != nil {
			pricing.CacheCreationInputTokenCost = *entry.CacheCreationInputTokenCost
			pricing.CacheCreationInputTokenCostExplicit = true
		}
		if entry.CacheCreationInputTokenCostPriority != nil {
			pricing.CacheCreationInputTokenCostPriority = *entry.CacheCreationInputTokenCostPriority
		}
		if entry.CacheCreationInputTokenCostAbove1hr != nil {
			pricing.CacheCreationInputTokenCostAbove1hr = *entry.CacheCreationInputTokenCostAbove1hr
		}
		if entry.CacheStorageCostPerTokenPerHour != nil {
			pricing.CacheStorageCostPerTokenPerHour = *entry.CacheStorageCostPerTokenPerHour
		}
		if entry.CacheReadInputTokenCost != nil {
			pricing.CacheReadInputTokenCost = *entry.CacheReadInputTokenCost
			pricing.CacheReadInputTokenCostExplicit = true
		}
		if entry.CacheReadInputTokenCostPriority != nil {
			pricing.CacheReadInputTokenCostPriority = *entry.CacheReadInputTokenCostPriority
		}
		hasExplicitLongContext := false
		if entry.LongContextInputTokenThreshold != nil {
			if *entry.LongContextInputTokenThreshold == 0 || (*entry.LongContextInputTokenThreshold >= minSaneLongContextThreshold && *entry.LongContextInputTokenThreshold <= maxSaneModelTokens) {
				pricing.LongContextInputTokenThreshold = *entry.LongContextInputTokenThreshold
				hasExplicitLongContext = true
			}
		}
		if entry.LongContextInputCostMultiplier != nil && isValidPricingFloatPtr(entry.LongContextInputCostMultiplier) {
			pricing.LongContextInputCostMultiplier = *entry.LongContextInputCostMultiplier
			hasExplicitLongContext = true
		}
		if entry.LongContextOutputCostMultiplier != nil && isValidPricingFloatPtr(entry.LongContextOutputCostMultiplier) {
			pricing.LongContextOutputCostMultiplier = *entry.LongContextOutputCostMultiplier
			hasExplicitLongContext = true
		}
		if entry.MaxTokens != nil && isValidModelsDevTokenLimit(int64(*entry.MaxTokens)) {
			pricing.MaxTokens = *entry.MaxTokens
		}
		if entry.MaxInputTokens != nil && isValidModelsDevTokenLimit(int64(*entry.MaxInputTokens)) {
			pricing.MaxInputTokens = *entry.MaxInputTokens
		}
		if entry.MaxOutputTokens != nil && isValidModelsDevTokenLimit(int64(*entry.MaxOutputTokens)) {
			pricing.MaxOutputTokens = *entry.MaxOutputTokens
		}
		if entry.OutputCostPerImage != nil {
			pricing.OutputCostPerImage = *entry.OutputCostPerImage
		}
		if entry.OutputCostPerImageToken != nil {
			pricing.OutputCostPerImageToken = *entry.OutputCostPerImageToken
		}
		if entry.InputCostPerImageToken != nil {
			pricing.InputCostPerImageToken = *entry.InputCostPerImageToken
		}
		if entry.CacheReadInputImageTokenCost != nil {
			pricing.CacheReadInputImageTokenCost = *entry.CacheReadInputImageTokenCost
		}

		pricing.LongContextExplicit = hasExplicitLongContext
		if !hasExplicitLongContext {
			deriveLongContextFromAboveTierFields(rawEntry, pricing)
			if isLopsidedLongContextLadder(pricing) {
				lopsidedLadders = append(lopsidedLadders, fmt.Sprintf("%s(input x%.2f, output x%.2f)", modelName,
					pricing.LongContextInputCostMultiplier, pricing.LongContextOutputCostMultiplier))
			}
		}
		if orphans := orphanCacheTierFields(rawEntry); len(orphans) > 0 {
			orphanCacheTiers = append(orphanCacheTiers, modelName+"("+strings.Join(orphans, ",")+")")
		}

		result[modelName] = pricing
	}

	if skipped > 0 {
		logger.LegacyPrintf("service.pricing", "[Pricing] Skipped %d invalid entries", skipped)
	}
	warnOrphanCacheTierFields(orphanCacheTiers)
	warnLopsidedLongContextLadders(lopsidedLadders)

	if len(result) == 0 {
		return nil, fmt.Errorf("no valid pricing entries found")
	}

	return result, nil
}

// deriveLongContextFromAboveTierFields 把 LiteLLM 目录的 *_above_XXXk_tokens 绝对价字段
// 折算成 long_context_* 阈值+倍率（sub2api 计费机制的内部表达）：阈值取自字段名，
// 倍率 = above 价 ÷ 基础价。条目显式携带任一 long_context_* 字段（含显式 0）时由
// 调用方跳过折算，以显式配置为准——显式写 threshold=0 或 multiplier=1 均可关闭该
// 模型的阶梯。多个阈值并存时取最小阈值。
// cache_read/cache_creation 的 above 档在计费中统一跟随输入倍率，不单独折算：
// 目录条目的 cache above 档须恰为基础价 × 输入倍率；缺基础价的 cache above 字段
// 无法参与计费，由 orphanCacheTierFields 哨兵告警。
func deriveLongContextFromAboveTierFields(rawEntry json.RawMessage, pricing *LiteLLMModelPricing) {
	if pricing == nil ||
		pricing.LongContextInputTokenThreshold > 0 ||
		pricing.LongContextInputCostMultiplier > 0 ||
		pricing.LongContextOutputCostMultiplier > 0 {
		return
	}
	if !bytes.Contains(rawEntry, []byte("_above_")) {
		return
	}
	var fields map[string]any
	if err := json.Unmarshal(rawEntry, &fields); err != nil {
		return
	}
	type tierPrices struct{ input, output float64 }
	tiers := make(map[int]*tierPrices)
	for key, value := range fields {
		m := aboveTierPricePattern.FindStringSubmatch(key)
		if m == nil {
			continue
		}
		price, ok := value.(float64)
		if !ok || price <= 0 {
			continue
		}
		thousands, err := strconv.Atoi(m[2])
		if err != nil || thousands <= 0 {
			continue
		}
		threshold := thousands * 1000
		tp := tiers[threshold]
		if tp == nil {
			tp = &tierPrices{}
			tiers[threshold] = tp
		}
		if m[1] == "input" {
			tp.input = price
		} else {
			tp.output = price
		}
	}
	if len(tiers) == 0 {
		return
	}
	threshold := 0
	for t := range tiers {
		if threshold == 0 || t < threshold {
			threshold = t
		}
	}
	tp := tiers[threshold]
	inputMultiplier, outputMultiplier := 1.0, 1.0
	if tp.input > 0 && pricing.InputCostPerToken > 0 {
		inputMultiplier = tp.input / pricing.InputCostPerToken
	}
	if tp.output > 0 && pricing.OutputCostPerToken > 0 {
		outputMultiplier = tp.output / pricing.OutputCostPerToken
	}
	// above 价不高于基础价时视为无附加费，不生成阶梯。
	if inputMultiplier <= 1 && outputMultiplier <= 1 {
		return
	}
	pricing.LongContextInputTokenThreshold = threshold
	pricing.LongContextInputCostMultiplier = inputMultiplier
	pricing.LongContextOutputCostMultiplier = outputMultiplier
}

// isLopsidedLongContextLadder 判断折算出的阶梯是否只有一侧带附加费。官方阶梯（OpenAI、
// Google、Anthropic、xAI）都同时抬高 input 与 output；单侧附加费意味着条目的基础价与
// above 档来自不同价格版本（如基础价被手工 pin、above 档随上游更新），折算出的倍率失真。
func isLopsidedLongContextLadder(pricing *LiteLLMModelPricing) bool {
	if pricing == nil || pricing.LongContextInputTokenThreshold <= 0 {
		return false
	}
	return (pricing.LongContextInputCostMultiplier > 1) != (pricing.LongContextOutputCostMultiplier > 1)
}

// warnLopsidedLongContextLadders 对单侧附加费的折算阶梯打 WARN：应成组修正该条目的
// 基础价与 above 档（目录或 pricing.override_file）。
func warnLopsidedLongContextLadders(entries []string) {
	if len(entries) == 0 {
		return
	}
	sort.Strings(entries)
	total := len(entries)
	if total > 20 {
		entries = append(entries[:20], "...")
	}
	logger.LegacyPrintf("service.pricing", "[Pricing] Warning: %d model(s) derive a one-sided long-context ladder (surcharge on only input or only output); base prices and above-tier prices likely come from different price versions: %s", total, strings.Join(entries, ", "))
}

// orphanCacheTierFields 返回条目中没有对应基础价的 cache 侧 above 档字段名。
// cache 侧 above 档不参与计费取值，计费按"基础价 × 输入倍率"；基础价缺失或为 0 时，
// 该缓存分项在整个阶梯上都按 0 计。计费对变体有回落：服务档变体（_priority/_flex）
// 缺自身基础价时用标准基础价，1h 缓存写入缺 above_1hr 价时全部按 5m 价——因此沿
// 回落链任一基础价存在即不算孤儿。
func orphanCacheTierFields(rawEntry json.RawMessage) []string {
	if !bytes.Contains(rawEntry, []byte("_above_")) {
		return nil
	}
	var fields map[string]any
	if err := json.Unmarshal(rawEntry, &fields); err != nil {
		return nil
	}
	positive := func(key string) bool {
		price, ok := fields[key].(float64)
		return ok && price > 0
	}
	var orphans []string
	for key := range fields {
		m := cacheTierPricePattern.FindStringSubmatch(key)
		if m == nil || !positive(key) {
			continue
		}
		stem, hourly, tier := m[1], m[2], m[3]
		if positive(stem+hourly+tier) || positive(stem+hourly) || positive(stem+tier) || positive(stem) {
			continue
		}
		orphans = append(orphans, key)
	}
	sort.Strings(orphans)
	return orphans
}

// warnOrphanCacheTierFields 对带 cache 侧 above 档却没有基础价的条目打 WARN：
// 该缓存分项按 0 计费，目录或 pricing.override_file 补上基础价即可消除。
func warnOrphanCacheTierFields(entries []string) {
	if len(entries) == 0 {
		return
	}
	sort.Strings(entries)
	total := len(entries)
	if total > 20 {
		entries = append(entries[:20], "...")
	}
	logger.LegacyPrintf("service.pricing", "[Pricing] Warning: %d model(s) carry cache above-tier prices without a base cache price; that cache item bills at $0 until the catalog/override supplies the base: %s", total, strings.Join(entries, ", "))
}

// resolvePricingEntries 解析目录内的 alias_of 引用并逐字段应用 override。目录与回退
// 文件的解析都经过 parsePricingData，因此 override 是最高优先级的数据源。这里只修补
// 已存在的条目：目录/回退里都没有的模型由 mergeOverrideOnlyModels 在两层数据合并后
// 统一并入——若在此处抢先建条目，纯 override 条目会挡住回退文件中同名完整条目的合并。
func (s *PricingService) resolvePricingEntries(rawData map[string]json.RawMessage) (map[string]tokenPriceOverrides, map[string]string) {
	overrides := s.loadPricingOverrideEntries()
	flags := make(map[string]tokenPriceOverrides, len(overrides))
	targets := make(map[string]string)

	// Resolve only reference entries. A catalog card with its own prices wins.
	// Apply patches from the target outwards so a partial alias override keeps
	// the rest of the card, including long-context tiers and explicit zeros.
	pending := make(map[string]string)
	for name, raw := range rawData {
		if !bytes.Contains(raw, []byte(`"alias_of"`)) {
			continue
		}
		var entry LiteLLMRawEntry
		if json.Unmarshal(raw, &entry) == nil && entry.AliasOf != "" && !entry.hasPrice() {
			pending[name] = entry.AliasOf
		}
	}

	// Preserve deterministic case-insensitive override matching (e.g. models.dev
	// normalized "minimax-m2.7" vs fallback "MiniMax-M2.7") when an exact key is
	// not present in rawData.
	overrideLower := make(map[string]string, len(overrides))
	if len(overrides) > 0 {
		overrideNames := make([]string, 0, len(overrides))
		for name := range overrides {
			overrideNames = append(overrideNames, name)
		}
		sort.Strings(overrideNames)
		for _, name := range overrideNames {
			lk := strings.ToLower(name)
			if _, exists := overrideLower[lk]; !exists {
				overrideLower[lk] = name
			}
		}
	}

	apply := func(name string) {
		patchName := name
		patch, ok := overrides[name]
		if !ok {
			if ciName, ciOK := overrideLower[strings.ToLower(name)]; ciOK {
				if _, exactTargetExists := rawData[ciName]; !exactTargetExists {
					patchName = ciName
					patch = overrides[ciName]
					ok = true
				}
			}
		}
		if !ok {
			return
		}
		merged, valid := mergePricingOverrideEntry(rawData[name], patch)
		if !valid {
			logger.LegacyPrintf("service.pricing", "[Pricing] Warning: override entry %q skipped: not a JSON object", patchName)
			return
		}
		rawData[name] = merged
		flags[name] = mergeTokenPriceOverridesFromPatch(flags[name], patch)
	}

	for name := range rawData {
		if pending[name] == "" {
			apply(name)
		}
	}
	// Removing each edge before following it bounds work even for cycles.
	// Iterate pending keys in sorted order for deterministic resolution and
	// detect cycles explicitly so cyclic/self aliases never copy rawData or
	// record self-loop aliasTarget entries.
	pendingNames := make([]string, 0, len(pending))
	for name := range pending {
		pendingNames = append(pendingNames, name)
	}
	sort.Strings(pendingNames)
	for _, start := range pendingNames {
		if pending[start] == "" {
			continue
		}
		var path []string
		inPath := make(map[string]bool)
		target := start
		isCycle := false
		for pending[target] != "" {
			if inPath[target] {
				isCycle = true
				break
			}
			inPath[target] = true
			path = append(path, target)
			next := pending[target]
			delete(pending, target)
			target = next
		}
		if !isCycle && inPath[target] {
			isCycle = true
		}
		for i := len(path) - 1; i >= 0; i-- {
			name := path[i]
			if !isCycle {
				if base, ok := rawData[target]; ok && target != "sample_spec" {
					if trimmedBase := bytes.TrimSpace(base); len(trimmedBase) > 0 && !bytes.Equal(trimmedBase, []byte("null")) {
						rawData[name] = base
						flags[name] = flags[target]
						targets[name] = target
						if canonical := targets[target]; canonical != "" {
							targets[name] = canonical
						}
					}
				}
			}
			apply(name)
			target = name
		}
	}
	return flags, targets
}

func (e *LiteLLMRawEntry) hasPrice() bool {
	return e.InputCostPerToken != nil || e.OutputCostPerToken != nil ||
		e.OutputCostPerImage != nil || e.OutputCostPerImageToken != nil || e.InputCostPerImageToken != nil
}

func isLongContextOverrideField(field string) bool {
	return strings.HasPrefix(field, "long_context_") ||
		aboveTierPricePattern.MatchString(field) ||
		cacheTierPricePattern.MatchString(field)
}

func mergeTokenPriceOverridesFromPatch(base tokenPriceOverrides, patch json.RawMessage) tokenPriceOverrides {
	var fields map[string]json.RawMessage
	if json.Unmarshal(patch, &fields) != nil {
		return base
	}
	applyField := func(cur bool, field string) bool {
		raw, ok := fields[field]
		if !ok {
			return cur
		}
		var rate *float64
		if json.Unmarshal(raw, &rate) != nil {
			return cur
		}
		if rate == nil {
			return false
		}
		if isValidPricingFloatPtr(rate) {
			return true
		}
		return cur
	}
	explicitFields := cloneExplicitOverrideFields(base.explicitFields)
	if len(fields) > 0 {
		if explicitFields == nil {
			explicitFields = make(map[string]bool, len(fields))
		}
		for k := range fields {
			explicitFields[k] = true
			if isLongContextOverrideField(k) {
				explicitFields["__long_context__"] = true
			}
		}
	}
	return tokenPriceOverrides{
		input:          applyField(base.input, "input_cost_per_token"),
		output:         applyField(base.output, "output_cost_per_token"),
		cacheRead:      applyField(base.cacheRead, "cache_read_input_token_cost"),
		explicitFields: explicitFields,
	}
}

// loadPricingOverrideEntries 读取 override 文件的原始条目。未配置返回 nil；
// 读取或解析失败打日志并跳过，不影响目录加载。
func (s *PricingService) loadPricingOverrideEntries() map[string]json.RawMessage {
	if s == nil || s.cfg == nil {
		return nil
	}
	path := strings.TrimSpace(s.cfg.Pricing.OverrideFile)
	if path == "" {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Warning: override merge skipped: %v", err)
		return nil
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(body, &entries); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Warning: override merge skipped: %v", err)
		return nil
	}
	return entries
}

// mergePricingOverrideEntry 在 JSON 字段层浅合并：patch 字段覆盖 base 同名字段，
// 值为 null 的 patch 字段从结果中删除，base 为空时结果即 patch 本身。
// patch 不是 JSON 对象时返回 ok=false。
func mergePricingOverrideEntry(base, patch json.RawMessage) (json.RawMessage, bool) {
	var patchFields map[string]any
	if err := json.Unmarshal(patch, &patchFields); err != nil || patchFields == nil {
		return nil, false
	}
	merged := make(map[string]any, len(patchFields))
	if len(base) > 0 {
		// base 非对象或为 JSON null 时忽略，仅以 patch 为准。
		if err := json.Unmarshal(base, &merged); err != nil || merged == nil {
			merged = make(map[string]any, len(patchFields))
		}
	}
	for k, v := range patchFields {
		if v == nil {
			delete(merged, k)
			continue
		}
		merged[k] = v
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return nil, false
	}
	return out, true
}

// mergeOverrideOnlyModels 把 override 中目录/回退两层都不存在的模型作为独立条目并入
// （条目须自带价格字段才能通过有效性过滤），并对最终仍未生效的条目打 WARN：
// 模型名拼错、或纯补丁条目落在不存在的模型上时会被静默丢弃，让"已改价/已关阶梯"
// 的运营预期与实际计费脱节，这里是唯一的哨兵。
func (s *PricingService) mergeOverrideOnlyModels(data map[string]*LiteLLMModelPricing) map[string]*LiteLLMModelPricing {
	overrides := s.loadPricingOverrideEntries()
	if len(overrides) == 0 {
		return data
	}
	if data == nil {
		data = make(map[string]*LiteLLMModelPricing)
	}
	lowerPresent := make(map[string]bool, len(data))
	for existingName := range data {
		lowerPresent[strings.ToLower(existingName)] = true
	}
	leftover := make(map[string]json.RawMessage)
	for name, patch := range overrides {
		if _, ok := data[name]; ok || lowerPresent[strings.ToLower(name)] {
			continue
		}
		leftover[name] = patch
	}
	if len(leftover) == 0 {
		return data
	}
	// 复用主解析路径（含 above_XXXk 折算与有效性过滤）；resolvePricingEntries
	// 对已存在条目做的自我修补是幂等的，不会二次改值。
	if body, err := json.Marshal(leftover); err == nil {
		if parsed, err := s.parsePricingData(body); err == nil {
			maps.Copy(data, parsed)
		}
	}
	var missing []string
	for name := range leftover {
		if _, ok := data[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return data
	}
	sort.Strings(missing)
	logger.LegacyPrintf("service.pricing", "[Pricing] Warning: override had no effect for %d model(s): %s (unknown model name, or patch-only entry without price fields)", len(missing), strings.Join(missing, ", "))
	return data
}

// buildPricingData 解析目录正文并依次叠加 fallback、OpenRouter 决策模型目录、
// override-only 与 Anthropic 1h 缓存推导，返回合并结果与叠加层文件指纹。
func (s *PricingService) buildPricingData(body []byte) (map[string]*LiteLLMModelPricing, string, error) {
	data, fingerprint, _, err := s.buildPricingDataWithLayers(body)
	return data, fingerprint, err
}

func (s *PricingService) buildPricingDataWithLayers(body []byte) (map[string]*LiteLLMModelPricing, string, string, error) {
	fingerprint := s.customPricingFilesFingerprint()
	data, err := s.parsePricingData(body)
	if err != nil {
		return nil, "", "", err
	}
	data = s.mergeFallbackPricingData(data)
	data, orDigest := s.mergeOpenRouterDecisionPricingData(data)
	data = s.mergeOverrideOnlyModels(data)
	propagateAliasEnrichment(data)
	s.deriveMissingAnthropic1hCacheWritePrices(data)
	return data, fingerprint, orDigest, nil
}

// propagateAliasEnrichment copies fallback/decision-layer advanced field
// enrichments (cache_read, 1h cache write, long-context thresholds, priority
// rates, context limits, etc.) from each enriched canonical target to its
// resolved alias_of dependents in topological dependency order (with cycle
// protection), flattens cross-layer alias chains to their terminal policy
// identity, and preserves inherited override provenance separately from the
// terminal policy name.
func propagateAliasEnrichment(data map[string]*LiteLLMModelPricing) {
	if len(data) == 0 {
		return
	}
	lowerIndex := make(map[string]string, len(data))
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
		lower := strings.ToLower(k)
		prev, ok := lowerIndex[lower]
		if !ok || (k == lower && prev != lower) || (prev != lower && k < prev) {
			lowerIndex[lower] = k
		}
	}
	sort.Strings(keys)

	resolveTargetKey := func(targetName string) (string, *LiteLLMModelPricing) {
		if targetName == "" {
			return "", nil
		}
		if t := data[targetName]; t != nil {
			return targetName, t
		}
		if k, ok := lowerIndex[strings.ToLower(targetName)]; ok {
			return k, data[k]
		}
		return "", nil
	}

	const (
		visitUnseen   = 0
		visitActive   = 1
		visitFinished = 2
	)
	state := make(map[string]uint8, len(data))
	cyclic := make(map[string]bool)

	var resolve func(name string) bool
	resolve = func(name string) bool {
		switch state[name] {
		case visitFinished:
			return cyclic[name]
		case visitActive:
			cyclic[name] = true
			return true
		}
		state[name] = visitActive
		pricing := data[name]
		if pricing == nil || pricing.aliasTarget == "" {
			state[name] = visitFinished
			return false
		}
		targetKey, target := resolveTargetKey(pricing.aliasTarget)
		if target == nil {
			state[name] = visitFinished
			return false
		}
		if target == pricing || strings.EqualFold(targetKey, name) {
			pricing.aliasTarget = ""
			cyclic[name] = true
			state[name] = visitFinished
			return true
		}
		if resolve(targetKey) {
			pricing.aliasTarget = ""
			cyclic[name] = true
			state[name] = visitFinished
			return true
		}

		fb := *target
		if ef := pricing.priceOverrides.explicitFields; len(ef) > 0 {
			if ef["input_cost_per_token_priority"] {
				fb.InputCostPerTokenPriority = 0
			}
			if ef["output_cost_per_token_priority"] {
				fb.OutputCostPerTokenPriority = 0
			}
			if ef["cache_creation_input_token_cost_priority"] {
				fb.CacheCreationInputTokenCostPriority = 0
			}
			if ef["cache_read_input_token_cost_priority"] {
				fb.CacheReadInputTokenCostPriority = 0
			}
			if ef["supports_service_tier"] {
				fb.SupportsServiceTier = false
			}
			if ef["cache_creation_input_token_cost"] {
				fb.CacheCreationInputTokenCost = 0
				fb.CacheCreationInputTokenCostExplicit = false
			}
			if ef["cache_creation_input_token_cost_above_1hr"] {
				fb.CacheCreationInputTokenCostAbove1hr = 0
			}
			if ef["cache_storage_cost_per_token_per_hour"] {
				fb.CacheStorageCostPerTokenPerHour = 0
			}
			if ef["cache_read_input_token_cost"] {
				fb.CacheReadInputTokenCost = 0
				fb.CacheReadInputTokenCostExplicit = false
			}
			if ef["supports_prompt_caching"] {
				fb.SupportsPromptCaching = false
			}
			if ef["__long_context__"] {
				fb.LongContextInputTokenThreshold = 0
				fb.LongContextInputCostMultiplier = 0
				fb.LongContextOutputCostMultiplier = 0
			}
			if ef["output_cost_per_image"] {
				fb.OutputCostPerImage = 0
			}
			if ef["output_cost_per_image_token"] {
				fb.OutputCostPerImageToken = 0
			}
			if ef["input_cost_per_image_token"] {
				fb.InputCostPerImageToken = 0
			}
			if ef["cache_read_input_image_token_cost"] {
				fb.CacheReadInputImageTokenCost = 0
			}
			if ef["mode"] {
				fb.Mode = ""
			}
			if ef["max_tokens"] {
				fb.MaxTokens = 0
			}
			if ef["max_input_tokens"] {
				fb.MaxInputTokens = 0
			}
			if ef["max_output_tokens"] {
				fb.MaxOutputTokens = 0
			}
			if ef["litellm_provider"] {
				fb.LiteLLMProvider = ""
			}
		}
		mergeMissingAdvancedPricingFields(pricing, &fb)

		// Preserve inherited override provenance from intermediate targets before
		// flattening aliasTarget to the terminal catalog identity.
		ownEF := pricing.priceOverrides.explicitFields
		if !ownEF["input_cost_per_token"] && target.priceOverrides.input && pricing.InputCostPerToken == target.InputCostPerToken {
			pricing.priceOverrides.input = true
		}
		if !ownEF["output_cost_per_token"] && target.priceOverrides.output && pricing.OutputCostPerToken == target.OutputCostPerToken {
			pricing.priceOverrides.output = true
		}
		if !ownEF["cache_read_input_token_cost"] && target.priceOverrides.cacheRead && pricing.CacheReadInputTokenCost == target.CacheReadInputTokenCost {
			pricing.priceOverrides.cacheRead = true
		}
		if len(target.priceOverrides.explicitFields) > 0 {
			mergedEF := cloneExplicitOverrideFields(ownEF)
			if mergedEF == nil {
				mergedEF = make(map[string]bool, len(target.priceOverrides.explicitFields))
			}
			for k, v := range target.priceOverrides.explicitFields {
				if v {
					mergedEF[k] = true
				}
			}
			pricing.priceOverrides.explicitFields = mergedEF
		}

		// Resolve terminal policy identity across merged primary/fallback layers.
		terminal := targetKey
		if target.aliasTarget != "" {
			terminal = target.aliasTarget
		}
		if strings.EqualFold(terminal, name) {
			pricing.aliasTarget = ""
		} else {
			pricing.aliasTarget = terminal
		}
		state[name] = visitFinished
		return false
	}

	for _, name := range keys {
		resolve(name)
	}
}

// loadPricingData 从本地文件加载价格数据
func (s *PricingService) loadPricingData(filePath string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read file failed: %w", err)
	}
	return s.loadPricingDataFromBytes(data, filePath)
}

func (s *PricingService) loadPricingDataFromBytes(data []byte, filePath string) error {
	pricingData, customFilesHash, orDigest, err := s.buildPricingDataWithLayers(data)
	if err != nil {
		return fmt.Errorf("parse pricing data: %w", err)
	}

	// 计算哈希
	hash := sha256.Sum256(data)
	hashStr := hex.EncodeToString(hash[:])

	baseNameIndex := s.buildBaseNameIndex(pricingData)
	pricingKeys := buildSortedPricingKeys(pricingData)

	var (
		loadedETag     string
		diskBodyDigest string
	)
	if s.cfg != nil && strings.TrimSpace(s.cfg.Pricing.DataDir) != "" && filePath != "" &&
		filepath.Clean(filePath) == filepath.Clean(s.getPricingFilePath()) {
		diskBodyDigest = hashStr
		loadedETag = s.loadLocalETag(s.canonicalPricingRemoteURL(), hashStr)
	}

	s.mu.Lock()
	warnDroppedLongContextLadders(s.pricingData, pricingData)
	s.pricingData = pricingData
	s.pricingKeys = pricingKeys
	s.pricingKeysSourceLen = len(pricingData)
	s.baseNameIndex = baseNameIndex
	s.baseNameIndexSourceLen = len(pricingData)
	s.localHash = hashStr
	s.localBodyDigest = diskBodyDigest
	s.lastPrimaryBody = append([]byte(nil), data...)
	if loadedETag != "" {
		s.localETag = loadedETag
	} else {
		s.localETag = ""
	}
	s.catalogGen++
	s.customFilesHash = customFilesHash
	s.openRouterDecisionsDigest = orDigest
	s.resetImageFallbackLogCache()

	var info os.FileInfo
	if filePath != "" {
		info, _ = os.Stat(filePath)
	}
	if info != nil {
		s.lastUpdated = info.ModTime()
	} else {
		s.lastUpdated = time.Now()
	}
	s.mu.Unlock()
	s.catalogDegraded.Store(len(pricingData) == 0)

	sourceLabel := filePath
	if sourceLabel == "" {
		sourceLabel = "embedded fallback"
	}
	logger.LegacyPrintf("service.pricing", "[Pricing] Loaded %d models from %s", len(pricingData), sourceLabel)
	return nil
}

func readDefaultOrDiskFallbackPricing(fallbackPath string) ([]byte, bool, error) {
	body, err := os.ReadFile(fallbackPath)
	if err == nil {
		return body, false, nil
	}
	if errors.Is(err, os.ErrNotExist) && isDefaultPricingFallbackFile(fallbackPath) && len(modelpricing.DefaultCatalogJSON) > 0 {
		return modelpricing.DefaultCatalogJSON, true, nil
	}
	return nil, false, err
}

func (s *PricingService) reloadIfPricingDiskFileChanged(pricingFile string) bool {
	// Serialize with concurrent downloadPricingDataWithCondition / ForceUpdate so a stale
	// disk snapshot cannot overwrite a newer catalog committed during parsing.
	s.downloadMu.Lock()
	defer s.downloadMu.Unlock()

	s.mu.RLock()
	currentDigest := s.localBodyDigest
	s.mu.RUnlock()
	if currentDigest == "" {
		return false
	}
	diskBody, err := os.ReadFile(pricingFile)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(diskBody)
	diskDigest := hex.EncodeToString(sum[:])
	if strings.EqualFold(diskDigest, currentDigest) {
		return false
	}
	if err := s.loadPricingDataFromBytes(diskBody, pricingFile); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Disk cache changed but reload failed: %v", err)
		return false
	}
	return true
}

func (s *PricingService) shouldForceRefreshLegacyCatalogForModelsDev(pricingFile string) bool {
	if s == nil || s.cfg == nil {
		return false
	}
	if !strings.Contains(strings.ToLower(strings.TrimSpace(s.cfg.Pricing.RemoteURL)), "models.dev") {
		return false
	}
	body, err := os.ReadFile(pricingFile)
	if err != nil {
		return false
	}
	var rawData map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawData); err != nil {
		return false
	}
	return !isModelsDevPricingPayload(rawData)
}

func (s *PricingService) mergeFallbackPricingData(data map[string]*LiteLLMModelPricing) map[string]*LiteLLMModelPricing {
	if data == nil {
		data = make(map[string]*LiteLLMModelPricing)
	}
	if s == nil || s.cfg == nil {
		return data
	}
	fallbackPath := strings.TrimSpace(s.cfg.Pricing.FallbackFile)
	if fallbackPath == "" {
		return data
	}
	fallbackBody, usedEmbedded, err := readDefaultOrDiskFallbackPricing(fallbackPath)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Fallback merge skipped: %v", err)
		return data
	}
	if usedEmbedded {
		logger.With(zap.String("component", "service.pricing")).
			Debug(fmt.Sprintf("[Pricing] Default fallback file not found on disk (%s), using embedded fallback catalog", fallbackPath))
	}
	fallbackData, err := s.parsePricingData(fallbackBody)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Fallback merge parse skipped: %v", err)
		return data
	}
	merged := 0
	enriched := 0
	lowerIndex := make(map[string]string, len(data))
	for key := range data {
		lower := strings.ToLower(key)
		prev, ok := lowerIndex[lower]
		if !ok || (key == lower && prev != lower) || (prev != lower && key < prev) {
			lowerIndex[lower] = key
		}
	}
	for modelName, pricing := range fallbackData {
		if existing, ok := data[modelName]; ok {
			if mergeMissingAdvancedPricingFields(existing, pricing) {
				enriched++
			}
			continue
		}
		if primaryKey, ok := lowerIndex[strings.ToLower(modelName)]; ok {
			if mergeMissingAdvancedPricingFields(data[primaryKey], pricing) {
				enriched++
			}
			continue
		}
		data[modelName] = pricing
		merged++
	}
	if merged > 0 || enriched > 0 {
		logger.LegacyPrintf("service.pricing", "[Pricing] Merged %d fallback-only models and enriched %d models with advanced pricing fields", merged, enriched)
	}
	return data
}

// warnDroppedLongContextLadders 对比新旧目录数据：原本带长上下文阶梯的条目在新数据里
// 丢失阈值时打 WARN。阶梯已完全数据驱动（无代码兜底），数据源一次误提交就会把阶梯
// 静默变成基础价少收（07-14~08-21 漏收事故的形态），这里是唯一的哨兵。
// 调用方需持有 s.mu 写锁。
func warnDroppedLongContextLadders(old, next map[string]*LiteLLMModelPricing) {
	if len(old) == 0 {
		return
	}
	var dropped []string
	for name, prev := range old {
		if prev == nil || prev.LongContextInputTokenThreshold <= 0 {
			continue
		}
		if cur, ok := next[name]; ok && (cur == nil || cur.LongContextInputTokenThreshold <= 0) {
			dropped = append(dropped, name)
		}
	}
	if len(dropped) == 0 {
		return
	}
	sort.Strings(dropped)
	total := len(dropped)
	if total > 20 {
		dropped = append(dropped[:20], "...")
	}
	logger.LegacyPrintf("service.pricing", "[Pricing] Long-context ladder dropped for %d model(s) after reload: %s (verify catalog/override data if unintended)", total, strings.Join(dropped, ", "))
}

// useFallbackPricing 使用回退价格文件（默认路径缺失时回落到二进制内嵌目录）
func (s *PricingService) useFallbackPricing() error {
	fallbackFile := strings.TrimSpace(s.cfg.Pricing.FallbackFile)
	data, usedEmbedded, err := readDefaultOrDiskFallbackPricing(fallbackFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("fallback file not found: %s", fallbackFile)
		}
		return fmt.Errorf("read fallback failed: %w", err)
	}

	if usedEmbedded {
		logger.LegacyPrintf("service.pricing", "[Pricing] Fallback file %s not found on disk, using embedded fallback catalog", fallbackFile)
	} else {
		logger.LegacyPrintf("service.pricing", "[Pricing] Using fallback file: %s", fallbackFile)
	}

	pricingFile := s.getPricingFilePath()
	wrotePricingFile := false
	if err := atomicWriteFile(pricingFile, data, 0644); err != nil { //nolint:gosec // G703: 路径为配置的数据目录 + 硬编码文件名，非请求输入
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to copy fallback: %v", err)
	} else {
		wrotePricingFile = true
	}

	if wrotePricingFile {
		return s.loadPricingDataFromBytes(data, pricingFile)
	}
	if usedEmbedded {
		return s.loadPricingDataFromBytes(data, "")
	}
	return s.loadPricingDataFromBytes(data, fallbackFile)
}

// fetchRemoteHash 从远程获取哈希值
func (s *PricingService) fetchRemoteHash() (string, error) {
	return s.fetchRemoteHashWithContext(s.backgroundContext())
}

func (s *PricingService) fetchRemoteHashWithContext(parent context.Context) (string, error) {
	hashURL, err := s.validatePricingURL(s.cfg.Pricing.HashURL)
	if err != nil {
		return "", err
	}
	if s.remoteClient == nil {
		return "", fmt.Errorf("pricing remote client is nil")
	}

	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	hash, err := s.remoteClient.FetchHashText(ctx, hashURL)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(hash), nil
}

func (s *PricingService) validatePricingURL(raw string) (string, error) {
	if s.cfg != nil && !s.cfg.Security.URLAllowlist.Enabled {
		normalized, err := urlvalidator.ValidateURLFormat(raw, s.cfg.Security.URLAllowlist.AllowInsecureHTTP)
		if err != nil {
			return "", fmt.Errorf("invalid pricing url: %w", err)
		}
		return normalized, nil
	}
	normalized, err := urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{
		AllowedHosts:     s.cfg.Security.URLAllowlist.PricingHosts,
		RequireAllowlist: true,
		AllowPrivate:     s.cfg.Security.URLAllowlist.AllowPrivateHosts,
	})
	if err != nil {
		return "", fmt.Errorf("invalid pricing url: %w", err)
	}
	return normalized, nil
}

// pricingTrimLower trims whitespace and lowercases modelName without allocating
// on the common case where modelName is already trimmed lowercase ASCII.
func pricingTrimLower(modelName string) string {
	start := 0
	end := len(modelName)
	for start < end && (modelName[start] == ' ' || modelName[start] == '\t' || modelName[start] == '\n' || modelName[start] == '\r') {
		start++
	}
	for end > start && (modelName[end-1] == ' ' || modelName[end-1] == '\t' || modelName[end-1] == '\n' || modelName[end-1] == '\r') {
		end--
	}
	s := modelName[start:end]
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 || (c >= 'A' && c <= 'Z') {
			return strings.ToLower(strings.TrimSpace(s))
		}
	}
	return s
}

// GetModelPricing 获取模型价格（带模糊匹配）
func (s *PricingService) GetModelPricing(modelName string) *LiteLLMModelPricing {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if modelName == "" {
		return nil
	}

	// 标准化模型名称（同时兼容 "models/xxx"、VertexAI 资源名等前缀）
	modelLower := pricingTrimLower(modelName)
	if modelLower != "" {
		// Zero-alloc exact fast path: when canonical normalization leaves modelLower
		// unchanged, modelLower is guaranteed to be candidates[0] across every branch
		// of buildModelLookupCandidates.
		if normalizeModelNameForPricing(modelLower) == modelLower {
			if pricing, ok := s.pricingData[modelLower]; ok && pricing != nil {
				return pricing
			}
		}
	}

	var candidateBuf [16]string
	lookupCandidates := s.fillModelLookupCandidates(candidateBuf[:0], modelLower)

	// 1~3. 确定性识别（精确名 / 已知拼写变体 / 去掉日期版本后缀）
	if pricing := s.lookupIdentifiedModelPricingLocked(lookupCandidates); pricing != nil {
		return pricing
	}

	// 4. 基于模型系列匹配（Claude）
	if pricing := s.matchByModelFamily(lookupCandidates[0]); pricing != nil {
		return pricing
	}

	// 5. OpenAI 模型回退策略
	if strings.HasPrefix(lookupCandidates[0], "gpt-") {
		return s.matchOpenAIModel(lookupCandidates[0])
	}

	return nil
}

// lookupIdentifiedModelPricingLocked 只做"确定性识别"的三步查找：精确键、已知拼写
// 变体、去掉日期/版本后缀后的同名条目。它刻意不包含 matchByModelFamily /
// matchOpenAIModel 这类按子串猜系列的兜底——那些兜底会给任意名字都返回一个价格。
// 调用方必须持有 s.mu 读锁。
func (s *PricingService) lookupIdentifiedModelPricingLocked(lookupCandidates []string) *LiteLLMModelPricing {
	if len(lookupCandidates) == 0 {
		return nil
	}

	// 1. 精确匹配
	for _, candidate := range lookupCandidates {
		if candidate == "" {
			continue
		}
		if pricing, ok := s.pricingData[candidate]; ok {
			return pricing
		}
	}

	// 2. 处理常见的模型名称变体
	// claude-opus-4-5-20251101 -> claude-opus-4.5-20251101
	for _, candidate := range lookupCandidates {
		if !strings.Contains(candidate, "-4-5-") {
			continue
		}
		normalized := strings.ReplaceAll(candidate, "-4-5-", "-4.5-")
		if pricing, ok := s.pricingData[normalized]; ok {
			return pricing
		}
	}

	// 3. 尝试模糊匹配（去掉版本号后缀）
	// claude-opus-4-5-20251101 -> claude-opus-4.5
	baseName := s.extractBaseName(lookupCandidates[0])
	if s.baseNameIndex != nil && s.baseNameIndexSourceLen == len(s.pricingData) {
		return s.baseNameIndex[baseName]
	}
	for _, key := range s.sortedPricingKeysLocked() {
		pricing := s.pricingData[key]
		keyBase := s.extractBaseName(strings.ToLower(key))
		if keyBase == baseName {
			return pricing
		}
	}

	return nil
}

func buildSortedPricingKeys(data map[string]*LiteLLMModelPricing) []string {
	if len(data) == 0 {
		return nil
	}
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (s *PricingService) sortedPricingKeysLocked() []string {
	if len(s.pricingKeys) == len(s.pricingData) && s.pricingKeysSourceLen == len(s.pricingData) {
		return s.pricingKeys
	}
	return buildSortedPricingKeys(s.pricingData)
}

// buildBaseNameIndex precomputes a deterministic baseName -> pricing index when
// pricing data is loaded so step 3 of lookupIdentifiedModelPricingLocked runs in
// O(1) instead of scanning the entire pricing table on every cache/exact miss.
// Tie-breaking prefers non-nil entries, then the canonical unversioned key
// (keyLower == keyBase), then the lexicographically smallest lowercase key,
// and finally the original key for case-only collisions.
func (s *PricingService) buildBaseNameIndex(data map[string]*LiteLLMModelPricing) map[string]*LiteLLMModelPricing {
	if len(data) == 0 {
		return nil
	}
	type baseNameCandidate struct {
		lower string
		raw   string
	}
	index := make(map[string]*LiteLLMModelPricing, len(data))
	chosenKey := make(map[string]baseNameCandidate, len(data))
	for key, pricing := range data {
		keyLower := strings.ToLower(key)
		keyBase := s.extractBaseName(keyLower)
		prev, exists := chosenKey[keyBase]
		if !exists {
			chosenKey[keyBase] = baseNameCandidate{lower: keyLower, raw: key}
			index[keyBase] = pricing
			continue
		}
		prevPricing := index[keyBase]
		if (pricing == nil) != (prevPricing == nil) {
			if pricing != nil {
				chosenKey[keyBase] = baseNameCandidate{lower: keyLower, raw: key}
				index[keyBase] = pricing
			}
			continue
		}
		prevExact := prev.lower == keyBase
		currExact := keyLower == keyBase
		better := (currExact && !prevExact) ||
			(currExact == prevExact && (keyLower < prev.lower || (keyLower == prev.lower && key < prev.raw)))
		if better {
			chosenKey[keyBase] = baseNameCandidate{lower: keyLower, raw: key}
			index[keyBase] = pricing
		}
	}
	return index
}

// GetIdentifiedModelPricing 在价格表中确定性地识别模型，识别不到时返回 nil。
// 与 GetModelPricing 的区别：不会退化成按 "opus"/"haiku" 之类子串猜出的系列兜底价。
// 用于必须区分"这是价格表里已知的模型"和"这只是名字里带某个关键词"的场景。
func (s *PricingService) GetIdentifiedModelPricing(modelName string) *LiteLLMModelPricing {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	modelLower := pricingTrimLower(modelName)
	if modelLower == "" {
		return nil
	}
	if normalizeModelNameForPricing(modelLower) == modelLower {
		if pricing, ok := s.pricingData[modelLower]; ok {
			return pricing
		}
	}
	var candidateBuf [16]string
	return s.lookupIdentifiedModelPricingLocked(s.fillModelLookupCandidates(candidateBuf[:0], modelLower))
}

func appendUniqueTrimmedCandidate(dst []string, raw string) []string {
	c := strings.TrimSpace(raw)
	if c == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == c {
			return dst
		}
	}
	return append(dst, c)
}

func (s *PricingService) fillModelLookupCandidates(dst []string, modelLower string) []string {
	var rawBuf [12]string
	rawCandidates := rawBuf[:0]
	trimmedModels := strings.TrimPrefix(modelLower, "models/")
	modelID := lastSegment(modelLower)
	rawCandidates = appendUniqueTrimmedCandidate(rawCandidates, modelLower)
	rawCandidates = appendUniqueTrimmedCandidate(rawCandidates, trimmedModels)
	rawCandidates = appendUniqueTrimmedCandidate(rawCandidates, modelID)
	rawCandidates = appendUniqueTrimmedCandidate(rawCandidates, lastSegment(trimmedModels))

	// 点号写法变体：用户会打 anthropic/claude-opus-5.5，而目录键是
	// claude-opus-5-5。不补这一条，点号写法匹配不上精确键，只能落到系列模糊匹配，
	// 可能命中错误的旧系列价（超收）。同时补 -thinking 剥离变体。
	baseRawLen := len(rawCandidates)
	for i := 0; i < baseRawLen; i++ {
		c := rawCandidates[i]
		if v := claude.DottedVersionToHyphen(c); v != c {
			rawCandidates = appendUniqueTrimmedCandidate(rawCandidates, v)
		}
		if v := strings.TrimSuffix(c, "-thinking"); v != c {
			rawCandidates = appendUniqueTrimmedCandidate(rawCandidates, v)
		}
	}
	normalized := normalizeModelNameForPricing(modelLower)

	// A tier-specific entry should take precedence when the pricing catalog gains
	// one later. Known Gemini thinking tiers share their base model's rate,
	// so the normalized base remains the fallback after the exact aliases.
	out := dst[:0]
	if base := normalizeGeminiThinkingTierAlias(modelID); base != modelID {
		namespace := strings.TrimSuffix(modelLower, modelID)
		switch {
		case namespace == "":
			for _, c := range rawCandidates {
				out = appendUniqueTrimmedCandidate(out, c)
			}
			out = appendUniqueTrimmedCandidate(out, base)
			if routeBase := geminiRoutePriceModel(base); routeBase != "" {
				out = appendUniqueTrimmedCandidate(out, routeBase)
			}
		case isGeminiModelResourceName(modelLower):
			// Google resource URLs identify the public model without a provider alias.
			out = appendUniqueTrimmedCandidate(out, modelLower)
			out = appendUniqueTrimmedCandidate(out, modelID)
			out = appendUniqueTrimmedCandidate(out, base)
			if routeBase := geminiRoutePriceModel(base); routeBase != "" {
				out = appendUniqueTrimmedCandidate(out, routeBase)
			}
		default:
			// An explicit provider stays within its own price namespace.
			out = appendUniqueTrimmedCandidate(out, modelLower)
			out = appendUniqueTrimmedCandidate(out, namespace+base)
		}
	} else {
		// Prefer canonical model names for all other aliases (including models/xxx).
		out = appendUniqueTrimmedCandidate(out, normalized)
		for _, c := range rawCandidates {
			out = appendUniqueTrimmedCandidate(out, c)
		}
		// Prefer a dedicated price for the exact route or tier when available.
		if routeBase := geminiRoutePriceModel(normalized); routeBase != "" && (modelLower == normalized || isGeminiModelResourceName(modelLower)) {
			out = appendUniqueTrimmedCandidate(out, routeBase)
		}
	}
	if len(out) == 0 {
		return append(out, modelLower)
	}
	return out
}

func normalizeModelNameForPricing(model string) string {
	// Common Gemini/VertexAI forms:
	// - models/gemini-2.0-flash-exp
	// - publishers/google/models/gemini-2.5-pro
	// - projects/.../locations/.../publishers/google/models/gemini-2.5-pro
	model = strings.TrimSpace(model)
	model = strings.TrimLeft(model, "/")
	model = strings.TrimPrefix(model, "models/")
	model = strings.TrimPrefix(model, "publishers/google/models/")

	if idx := strings.LastIndex(model, "/publishers/google/models/"); idx != -1 {
		model = model[idx+len("/publishers/google/models/"):]
	}
	if idx := strings.LastIndex(model, "/models/"); idx != -1 {
		model = model[idx+len("/models/"):]
	}

	model = strings.TrimLeft(model, "/")
	if canonical := canonicalizeOpenAIModelAliasSpelling(model); canonical != "" {
		if canonical == "gpt-6" {
			return "gpt-6-astra"
		}
		if canonical == "gpt-5.6" {
			return "gpt-5.6-sol"
		}
		if suffix, ok := strings.CutPrefix(canonical, "gpt-5.6-"); ok && (suffix == "max" || isKnownCodexModelSuffix(suffix)) {
			return "gpt-5.6-sol"
		}
		return canonical
	}
	return normalizeGeminiThinkingTierAlias(model)
}

// normalizeGeminiThinkingTierAlias only strips known levels from the same
// base model. Exact quotes retain priority over the base lookup.
func isGeminiModelResourceName(model string) bool {
	return strings.HasPrefix(model, "models/") ||
		strings.HasPrefix(model, "publishers/google/models/") ||
		(strings.HasPrefix(model, "projects/") && strings.Contains(model, "/publishers/google/models/"))
}

// geminiRoutePriceModel follows the existing Antigravity route mappings
// and the Helium compatibility ID in the price catalog. No prefix guesses.
func geminiRoutePriceModel(model string) string {
	switch model {
	case "gemini-4-helium", "gemini-4-helium-eap":
		return "gemini-helium"
	case "gemini-3-pro-high", "gemini-3-pro-low":
		return "gemini-3-pro-preview"
	case domain.AntigravityGemini31ProAgentModel:
		return "gemini-3.1-pro-preview"
	case "gemini-2.5-flash-thinking":
		return "gemini-2.5-flash"
	case "gemini-2.5-flash-image-preview":
		return "gemini-2.5-flash-image"
	default:
		return ""
	}
}

func normalizeGeminiThinkingTierAlias(model string) string {
	idx := strings.LastIndexByte(model, '-')
	if idx < 0 {
		return model
	}
	base, level := model[:idx], model[idx+1:]
	switch base {
	case "gemini-3.6-flash", "gemini-3.7-flash", "gemini-3.8-flash":
		switch level {
		case "minimal", "low", "medium", "high", "xhigh", "max", "tiered":
			return base
		}
	case "gemini-4-argon", "gemini-4-carbon", "gemini-4-hydrogen", "gemini-4-neon", "gemini-helium", "gemini-4-helium":
		switch level {
		case "minimal", "low", "medium", "high", "xhigh", "max":
			return base
		case "tiered":
			if base != "gemini-4-hydrogen" {
				return base
			}
		case "sonar":
			if base == "gemini-4-hydrogen" {
				return base
			}
		}
	}
	return model
}

func lastSegment(model string) string {
	if idx := strings.LastIndex(model, "/"); idx != -1 {
		return model[idx+1:]
	}
	return model
}

// extractBaseName 提取基础模型名称（去掉日期版本号）
func (s *PricingService) extractBaseName(model string) string {
	// 移除日期后缀 (如 -20251101, -20241022)
	parts := strings.Split(model, "-")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		// 跳过看起来像日期的部分（8位数字）
		if len(part) == 8 && isNumeric(part) {
			continue
		}
		// 跳过版本号（如 v1:0）
		if strings.Contains(part, ":") {
			continue
		}
		result = append(result, part)
	}
	return strings.Join(result, "-")
}

// matchByModelFamily 基于模型系列匹配
func (s *PricingService) matchByModelFamily(model string) *LiteLLMModelPricing {
	// modelFamily 定义一个模型系列的匹配和定价查找规则。
	type modelFamily struct {
		name    string   // 系列名称
		match   []string // 用于将模型归类到此系列的模式（strings.Contains 匹配）
		pricing []string // 用于在定价数据中查找价格的模式（nil 则复用 match；可包含低版本 fallback）
		exclude []string // Phase 3 模糊查找时排除的更高子版本（避免 "claude-opus-4" 误命中 "claude-opus-4-5"/"4-6" 等）
	}

	// Opus 5.5 精确拦截：claude-opus-5-5 含子串 "claude-opus-5"，
	// 会被下方 opus-5 系列（$5/$25）误捕。必须在 families 循环前先判。
	if claude.IsOpus55(model) {
		return claudeOpus55FallbackPricing
	}

	// Sonnet 5.5 精确拦截：内置目录没有 claude-sonnet-5-5 条目，落到下方 sonnet
	// 系列会被 "4-5" 捕获，按 claude-sonnet-4-5（$3/$15）计费——50% 超收。
	if claude.IsSonnet55(model) {
		return claudeSonnet55FallbackPricing
	}

	// Fable/Mythos 5.2 精确拦截：前缀 "claude-fable-5"/"claude-mythos-5" 会把
	// 5.2 归入 5.0/5.1 系列，按 $10/$50 计费（多收 25%）。
	if claude.IsFable52(model) || claude.IsMythos52(model) {
		return claude52FallbackPricing
	}

	// 按特异性降序排列：高版本号在前，避免 "claude-opus-4"（opus-4 系列）
	// 因子串关系误匹配 "claude-opus-4-7"（opus-4.7 系列）。
	// 注意：原 map 实现存在 Go map 迭代随机性导致的同类 bug，此处改为有序切片修复。
	families := []modelFamily{
		// Opus 5 与 Opus 4.8 同价（$5/$25 per MTok）。定价数据缺失 claude-opus-5 时
		// 必须回退到 4.8，否则会掉进 "opus-4" 系列按 $15/$75 计费（3 倍超收）。
		{
			name:    "opus-5",
			match:   []string{"claude-opus-5"},
			pricing: []string{"claude-opus-5", "claude-opus-4-8"},
			exclude: []string{"claude-opus-5-5", "claude-opus-5.5", "claude-opus-55"},
		},
		{name: "opus-4.8", match: []string{"claude-opus-4-8", "claude-opus-4.8"}, pricing: []string{"claude-opus-4-8", "claude-opus-4.8", "claude-opus-4-7"}},
		{name: "opus-4.7", match: []string{"claude-opus-4-7", "claude-opus-4.7"}, pricing: []string{"claude-opus-4-7", "claude-opus-4.7", "claude-opus-4-6"}},
		{name: "opus-4.6", match: []string{"claude-opus-4-6", "claude-opus-4.6"}},
		{name: "opus-4.5", match: []string{"claude-opus-4-5", "claude-opus-4.5"}},
		{
			name:  "opus-4",
			match: []string{"claude-opus-4", "claude-3-opus"},
			exclude: []string{
				"claude-opus-4-5", "claude-opus-4.5",
				"claude-opus-4-6", "claude-opus-4.6",
				"claude-opus-4-7", "claude-opus-4.7",
				"claude-opus-4-8", "claude-opus-4.8",
				"claude-opus-4-9", "claude-opus-4.9",
			},
		},
		{name: "sonnet-4.7", match: []string{"claude-sonnet-4-7", "claude-sonnet-4.7"}},
		{name: "sonnet-4.6", match: []string{"claude-sonnet-4-6", "claude-sonnet-4.6"}},
		{name: "sonnet-4.5", match: []string{"claude-sonnet-4-5", "claude-sonnet-4.5"}},
		{
			name:  "sonnet-4",
			match: []string{"claude-sonnet-4", "claude-3-5-sonnet"},
			exclude: []string{
				"claude-sonnet-4-5", "claude-sonnet-4.5",
				"claude-sonnet-4-6", "claude-sonnet-4.6",
				"claude-sonnet-4-7", "claude-sonnet-4.7",
			},
		},
		{name: "sonnet-3.5", match: []string{"claude-3-5-sonnet", "claude-3.5-sonnet"}},
		{name: "sonnet-3", match: []string{"claude-3-sonnet"}},
		{name: "haiku-3.5", match: []string{"claude-3-5-haiku", "claude-3.5-haiku"}},
		{name: "haiku-3", match: []string{"claude-3-haiku"}},
	}

	// Phase 1: 按有序切片归类（最具体的系列优先匹配）
	var matched *modelFamily
	for i := range families {
		for _, pattern := range families[i].match {
			if strings.Contains(model, pattern) || strings.Contains(model, strings.ReplaceAll(pattern, "-", "")) {
				matched = &families[i]
				break
			}
		}
		if matched != nil {
			break
		}
	}

	// Phase 2: 二次兜底——当模型 ID 不含已知模式串时，按关键字粗分
	if matched == nil {
		var fallbackName string
		switch {
		case strings.Contains(model, "opus"):
			switch {
			// "opus-5" 必须先判：不能用裸 "5" 匹配，否则 claude-opus-4-5 会被误判。
			case strings.Contains(model, "opus-5") || strings.Contains(model, "opus5"):
				fallbackName = "opus-5"
			case strings.Contains(model, "4.8") || strings.Contains(model, "4-8"):
				fallbackName = "opus-4.8"
			case strings.Contains(model, "4.7") || strings.Contains(model, "4-7"):
				fallbackName = "opus-4.7"
			case strings.Contains(model, "4.6") || strings.Contains(model, "4-6"):
				fallbackName = "opus-4.6"
			case strings.Contains(model, "4.5") || strings.Contains(model, "4-5"):
				fallbackName = "opus-4.5"
			default:
				fallbackName = "opus-4"
			}
		case strings.Contains(model, "sonnet"):
			switch {
			case strings.Contains(model, "4.7") || strings.Contains(model, "4-7"):
				fallbackName = "sonnet-4.7"
			case strings.Contains(model, "4.6") || strings.Contains(model, "4-6"):
				fallbackName = "sonnet-4.6"
			case strings.Contains(model, "4.5") || strings.Contains(model, "4-5"):
				fallbackName = "sonnet-4.5"
			case strings.Contains(model, "3-5") || strings.Contains(model, "3.5"):
				fallbackName = "sonnet-3.5"
			default:
				fallbackName = "sonnet-4"
			}
		case strings.Contains(model, "haiku"):
			switch {
			case strings.Contains(model, "3-5") || strings.Contains(model, "3.5"):
				fallbackName = "haiku-3.5"
			default:
				fallbackName = "haiku-3"
			}
		}
		if fallbackName != "" {
			for i := range families {
				if families[i].name == fallbackName {
					matched = &families[i]
					break
				}
			}
		}
	}

	if matched == nil {
		return nil
	}

	// Phase 3: 在定价数据中查找该系列的价格
	// 先查精确键，再遍历预排序的确定性键切片（禁止直接 range Go map 导致随机计价），
	// 并排除同前缀的更高子版本（如 opus-4 禁止落到 opus-4-5/4-6/4-7/4-8）。
	lookups := matched.pricing
	if lookups == nil {
		lookups = matched.match
	}
	var sortedKeys []string
	for _, pattern := range lookups {
		if pricing, ok := s.pricingData[pattern]; ok && pricing != nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] Exact family matched %s -> %s", model, pattern)
			return pricing
		}
		if sortedKeys == nil {
			sortedKeys = s.sortedPricingKeysLocked()
		}
		for _, key := range sortedKeys {
			pricing := s.pricingData[key]
			if pricing == nil {
				continue
			}
			keyLower := strings.ToLower(key)
			if !strings.Contains(keyLower, pattern) {
				continue
			}
			excluded := false
			for _, ex := range matched.exclude {
				if strings.Contains(keyLower, ex) {
					excluded = true
					break
				}
			}
			if excluded {
				continue
			}
			logger.LegacyPrintf("service.pricing", "[Pricing] Fuzzy matched %s -> %s", model, key)
			return pricing
		}
	}

	return nil
}

// matchOpenAIModel OpenAI 模型回退匹配策略
// 回退顺序：
// 1. gpt-5.3-codex-spark* -> gpt-5.1-codex（按业务要求固定计费）
// 2. gpt-5.2-codex -> gpt-5.2（去掉后缀如 -codex, -mini, -max 等）
// 3. gpt-5.2-20251222 -> gpt-5.2（去掉日期版本号）
// 4. gpt-5.3-codex -> gpt-5.2-codex
// 5. gpt-5.4* -> 业务静态兜底价
// 6. 最终回退到 DefaultTestModel (gpt-5.1-codex)
func (s *PricingService) matchOpenAIModel(model string) *LiteLLMModelPricing {
	if strings.HasPrefix(model, "gpt-5.3-codex-spark") {
		if pricing, ok := s.pricingData["gpt-5.1-codex"]; ok {
			logger.LegacyPrintf("service.pricing", "[Pricing][SparkBilling] %s -> %s billing", model, "gpt-5.1-codex")
			logger.With(zap.String("component", "service.pricing")).
				Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.1-codex"))
			return pricing
		}
	}

	if base := openai.GPT63ModelID(model); base != "" {
		if pricing, ok := s.pricingData[base]; ok {
			return pricing
		}
		return openAIGPT62AstraFallbackPricing // Same published token rates ($8/$40 per 1M).
	}
	if base := openai.GPT62ModelID(model); base != "" {
		if pricing, ok := s.pricingData[base]; ok {
			return pricing
		}
		if base == "gpt-6.2-sol" {
			return openAIGPT62SolFallbackPricing
		}
		return openAIGPT62AstraFallbackPricing
	}
	if openai.IsGPT61TerraModelSpelling(model) {
		if pricing, ok := s.pricingData["gpt-6.1-terra"]; ok {
			return pricing
		}
		return openAIGPT61TerraFallbackPricing
	}
	if openai.IsGPT61SolModelSpelling(model) {
		if pricing, ok := s.pricingData["gpt-6.1-sol"]; ok {
			return pricing
		}
		return openAIGPT61SolFallbackPricing
	}
	if openai.IsGPT6SolOrLunaModelSpelling(model) {
		if pricing, ok := s.pricingData[normalizeKnownOpenAICodexModel(model)]; ok {
			return pricing
		}
		if strings.HasPrefix(model, "gpt-6-sol") {
			return openAIGPT6SolFallbackPricing
		}
		return openAIGPT6LunaFallbackPricing
	}

	// 尝试的回退变体
	variants := s.generateOpenAIModelVariants(model, openAIModelDatePattern)

	for _, variant := range variants {
		if pricing, ok := s.pricingData[variant]; ok {
			logger.With(zap.String("component", "service.pricing")).
				Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, variant))
			return pricing
		}
	}

	if strings.HasPrefix(model, "gpt-5.3-codex") {
		if pricing, ok := s.pricingData["gpt-5.2-codex"]; ok {
			logger.With(zap.String("component", "service.pricing")).
				Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.2-codex"))
			return pricing
		}
	}

	if openai.IsGPT6SolOrLunaModelSpelling(model) {
		canonical := openai.CanonicalizeOpenAIModelAliasSpelling(model)
		if strings.HasPrefix(canonical, "gpt-6-sol") {
			logger.With(zap.String("component", "service.pricing")).
				Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> gpt-6-sol(static)", model))
			return openAIGPT6SolFallbackPricing
		}
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> gpt-6-luna(static)", model))
		return openAIGPT6LunaFallbackPricing
	}

	if isOpenAIGPT6AstraModel(model) {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-6-astra(static)"))
		return openAIGPT6AstraFallbackPricing
	}

	if strings.HasPrefix(model, "gpt-5.6-sol") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.6-sol(static)"))
		return openAIGPT56SolFallbackPricing
	}
	if strings.HasPrefix(model, "gpt-5.6-terra") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.6-terra(static)"))
		return openAIGPT56TerraFallbackPricing
	}
	if strings.HasPrefix(model, "gpt-5.6-luna") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.6-luna(static)"))
		return openAIGPT56LunaFallbackPricing
	}

	// GPT-5.5 回退到 GPT-5.4 定价
	if strings.HasPrefix(model, "gpt-5.5") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.4(static)"))
		return openAIGPT54FallbackPricing
	}

	if strings.HasPrefix(model, "gpt-5.4-mini") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.4-mini(static)"))
		return openAIGPT54MiniFallbackPricing
	}

	if strings.HasPrefix(model, "gpt-5.4-nano") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.4-nano(static)"))
		return openAIGPT54NanoFallbackPricing
	}

	if strings.HasPrefix(model, "gpt-5.4") {
		logger.With(zap.String("component", "service.pricing")).
			Info(fmt.Sprintf("[Pricing] OpenAI fallback matched %s -> %s", model, "gpt-5.4(static)"))
		return openAIGPT54FallbackPricing
	}

	// Remote price mirrors can lag new releases. Never bill GPT Image 2.5 / 2.6
	// using the older image model's rates when the family entry is absent.
	// GPT Image 2.6 keeps the same published image-generation token rates as 2.5.
	for _, imageModel := range []string{
		"gpt-image-2.5-flare", "gpt-image-2.5-sunburst",
		"gpt-image-2.5-flare-2026-09-08", "gpt-image-2.5-sunburst-2026-09-08",
		"gpt-image-2.6-flare", "gpt-image-2.6-sunburst",
		"gpt-image-2.6-flare-2026-11-04", "gpt-image-2.6-sunburst-2026-11-04",
	} {
		if model == imageModel {
			return openAIGPTImage25FallbackPricing
		}
	}
	if isOpenAIImageGenerationModel(model) {
		for _, candidate := range []string{"gpt-image-2", "gpt-image-1.5", "gpt-image-1"} {
			if pricing, ok := s.pricingData[candidate]; ok {
				s.logOpenAIImageFallbackOnce(model, candidate)
				return pricing
			}
		}
		return nil
	}

	// 最终回退到 DefaultTestModel
	defaultModel := strings.ToLower(openai.DefaultTestModel)
	if pricing, ok := s.pricingData[defaultModel]; ok {
		logger.LegacyPrintf("service.pricing", "[Pricing] OpenAI fallback to default model %s -> %s", model, defaultModel)
		return pricing
	}

	return nil
}

func isDefaultPricingFallbackFile(path string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	defaultCleaned := filepath.ToSlash(filepath.Clean(config.DefaultPricingFallbackFile))
	return cleaned == defaultCleaned
}

func (s *PricingService) logOpenAIImageFallbackOnce(model, candidate string) {
	key := openAIImageFallbackLogKey{model: model, candidate: candidate}
	if _, loaded := s.imageFallbackLogged.Load(key); loaded {
		return
	}
	for {
		cur := s.imageFallbackLoggedCount.Load()
		if cur >= maxLoggedOpenAIImageFallbacks {
			return
		}
		if s.imageFallbackLoggedCount.CompareAndSwap(cur, cur+1) {
			break
		}
	}
	if _, loaded := s.imageFallbackLogged.LoadOrStore(key, struct{}{}); loaded {
		s.imageFallbackLoggedCount.Add(-1)
		return
	}
	logger.With(zap.String("component", "service.pricing")).
		Debug(fmt.Sprintf("[Pricing] OpenAI image fallback matched %s -> %s", model, candidate))
}

func (s *PricingService) resetImageFallbackLogCache() {
	s.imageFallbackLogged.Clear()
	s.imageFallbackLoggedCount.Store(0)
}

// stripTrailing8DigitDate strips a trailing "-YYYYMMDD" suffix without regexp.
func stripTrailing8DigitDate(model string) string {
	n := len(model)
	if n < 9 || model[n-9] != '-' {
		return model
	}
	for i := n - 8; i < n; i++ {
		if model[i] < '0' || model[i] > '9' {
			return model
		}
	}
	return model[:n-9]
}

// extractOpenAIModelBase matches ^(gpt-\d+(?:\.\d+)?)(?:-|$) without regexp.
func extractOpenAIModelBase(model string) string {
	if !strings.HasPrefix(model, "gpt-") {
		return ""
	}
	i := 4
	start := i
	for i < len(model) && model[i] >= '0' && model[i] <= '9' {
		i++
	}
	if i == start {
		return ""
	}
	if i < len(model) && model[i] == '.' {
		dotStart := i + 1
		j := dotStart
		for j < len(model) && model[j] >= '0' && model[j] <= '9' {
			j++
		}
		if j == dotStart {
			return ""
		}
		i = j
	}
	if i < len(model) && model[i] != '-' {
		return ""
	}
	return model[:i]
}

// generateOpenAIModelVariants 生成 OpenAI 模型的回退变体列表
func (s *PricingService) generateOpenAIModelVariants(model string, datePattern *regexp.Regexp) []string {
	variants := make([]string, 0, 3)

	addVariant := func(v string) {
		if v == "" || v == model {
			return
		}
		for _, existing := range variants {
			if existing == v {
				return
			}
		}
		variants = append(variants, v)
	}

	// 1. 去掉日期版本号: gpt-5.2-20251222 -> gpt-5.2
	var withoutDate string
	if datePattern == nil || datePattern == openAIModelDatePattern {
		withoutDate = stripTrailing8DigitDate(model)
	} else {
		withoutDate = datePattern.ReplaceAllString(model, "")
	}
	if withoutDate != model {
		addVariant(withoutDate)
	}

	// 2. 提取基础版本号: gpt-5.2-codex -> gpt-5.2
	// 只匹配纯数字版本号格式 gpt-X 或 gpt-X.Y，不匹配 gpt-4o 这种带字母后缀的
	if base := extractOpenAIModelBase(model); base != "" {
		addVariant(base)
	}

	// 3. 同时去掉日期后再提取基础版本号
	if withoutDate != model {
		if base := extractOpenAIModelBase(withoutDate); base != "" {
			addVariant(base)
		}
	}

	return variants
}

// GetStatus 获取服务状态
func (s *PricingService) GetStatus() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return map[string]any{
		"model_count":  len(s.pricingData),
		"last_updated": s.lastUpdated,
		"local_hash":   s.localHash[:min(8, len(s.localHash))],
		"degraded":     s.catalogDegraded.Load() || len(s.pricingData) == 0,
	}
}

// IsCatalogDegraded reports whether the pricing catalog is currently empty or
// failed its most recent refresh (in which case missing-price guards fail-open).
func (s *PricingService) IsCatalogDegraded() bool {
	if s == nil {
		return true
	}
	if s.catalogDegraded.Load() {
		return true
	}
	s.mu.RLock()
	empty := len(s.pricingData) == 0
	s.mu.RUnlock()
	return empty
}

// SetCatalogDegraded overrides the degraded flag (used by tests and recovery probes).
func (s *PricingService) SetCatalogDegraded(degraded bool) {
	if s == nil {
		return
	}
	s.catalogDegraded.Store(degraded)
}

// ForceUpdate 强制更新
func (s *PricingService) ForceUpdate() error {
	err := s.downloadPricingData()
	s.syncOpenRouterDecisionPricing(true)
	return err
}

// getPricingFilePath 获取价格文件路径
func (s *PricingService) getPricingFilePath() string {
	return filepath.Join(s.cfg.Pricing.DataDir, "model_pricing.json")
}

// getHashFilePath 获取哈希文件路径
func (s *PricingService) getHashFilePath() string {
	return filepath.Join(s.cfg.Pricing.DataDir, "model_pricing.sha256")
}

// getETagFilePath 获取 ETag 缓存文件路径
func (s *PricingService) getETagFilePath() string {
	return filepath.Join(s.cfg.Pricing.DataDir, "model_pricing.etag")
}

func (s *PricingService) canonicalPricingRemoteURL() string {
	if s == nil || s.cfg == nil {
		return ""
	}
	raw := strings.TrimSpace(s.cfg.Pricing.RemoteURL)
	if raw == "" {
		return ""
	}
	if normalized, err := s.validatePricingURL(raw); err == nil && normalized != "" {
		return normalized
	}
	return strings.TrimRight(raw, "/")
}

func pricingURLFingerprint(rawURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawURL)))
	return hex.EncodeToString(sum[:8])
}

func (s *PricingService) loadLocalETag(remoteURL, bodyDigest string) string {
	if s == nil || s.cfg == nil || strings.TrimSpace(remoteURL) == "" || strings.TrimSpace(bodyDigest) == "" || strings.TrimSpace(s.cfg.Pricing.DataDir) == "" {
		return ""
	}
	raw, err := os.ReadFile(s.getETagFilePath())
	if err != nil {
		return ""
	}
	fp, rest, ok := strings.Cut(strings.TrimSpace(string(raw)), " ")
	if !ok || fp != pricingURLFingerprint(remoteURL) {
		return ""
	}
	savedDigest, etag, ok := strings.Cut(strings.TrimSpace(rest), " ")
	if !ok || !strings.EqualFold(savedDigest, strings.TrimSpace(bodyDigest)) {
		return ""
	}
	return strings.TrimSpace(etag)
}

func (s *PricingService) saveLocalETag(remoteURL, bodyDigest, etag string) {
	if s == nil || s.cfg == nil || strings.TrimSpace(s.cfg.Pricing.DataDir) == "" {
		return
	}
	etagFile := s.getETagFilePath()
	etag = strings.TrimSpace(etag)
	bodyDigest = strings.TrimSpace(bodyDigest)
	if etag == "" || bodyDigest == "" || strings.TrimSpace(remoteURL) == "" {
		_ = os.Remove(etagFile)
		return
	}
	payload := pricingURLFingerprint(remoteURL) + " " + bodyDigest + " " + etag + "\n"
	if err := atomicWriteFile(etagFile, []byte(payload), 0644); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to save ETag: %v", err)
	}
}

// atomicWriteFile writes data to a sibling temp file, sets perm explicitly
// (os.CreateTemp uses 0600), fsyncs, closes, and renames into place so
// concurrent readers sharing DATA_DIR never observe truncated files.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isValidPricingFloatPtr(v *float64) bool {
	if v == nil {
		return true
	}
	return !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0
}

func canonicalPricingProviderName(provider string) string {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	switch normalized {
	case "grok", "x-ai", "xai":
		return "xai"
	default:
		return normalized
	}
}

// ListModelNamesByProvider returns all model names in the catalog whose
// LiteLLMProvider matches the given provider string (case-insensitive).
// The returned slice is sorted alphabetically.
func (s *PricingService) ListModelNamesByProvider(provider string) []string {
	return s.ListModelNamesForPlatform("", provider)
}

// ListModelNamesForPlatform returns sorted catalog names for channel pricing sync.
// For Antigravity, this also includes cataloged Gemini models present in
// domain.DefaultAntigravityModelMapping regardless of their LiteLLM provider label.
func (s *PricingService) ListModelNamesForPlatform(platform, provider string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	normalizedPlatform := strings.ToLower(strings.TrimSpace(platform))
	target := canonicalPricingProviderName(provider)
	names := make([]string, 0)
	for name, p := range s.pricingData {
		if p == nil {
			continue
		}
		if canonicalPricingProviderName(p.LiteLLMProvider) == target {
			names = append(names, name)
			continue
		}
		// Antigravity also routes Gemini models. Their catalog entries can
		// carry different provider labels (e.g. Gemini or Vertex AI).
		if normalizedPlatform == domain.PlatformAntigravity && strings.HasPrefix(name, "gemini-") {
			if _, supported := domain.DefaultAntigravityModelMapping[name]; supported {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// isNumeric 检查字符串是否为纯数字
func isNumeric(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
