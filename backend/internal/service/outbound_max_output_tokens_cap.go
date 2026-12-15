package service

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

const (
	// DefaultMaxOutputTokensCapEnabled enables automatic clamping of oversized
	// outbound max-output-token request fields by default.
	DefaultMaxOutputTokensCapEnabled = true
	// DefaultMaxOutputTokensGlobalCap is the global fallback and ceiling (1.1M
	// tokens), sized with headroom above 1M (1,048,576) models while blocking
	// absurd client values such as 99999999.
	DefaultMaxOutputTokensGlobalCap = 1_100_000
	MinMaxOutputTokensGlobalCap     = 1024
	MaxMaxOutputTokensGlobalCap     = 10_000_000

	maxOutputTokensCapSettingsCacheKey = "max_output_tokens_cap_settings"

	outboundMaxOutputClampLogWindow = 10 * time.Second
	outboundMaxOutputClampLogBurst  = 20
)

// MaxOutputTokensCapSettings holds the cached global outbound max-output-token
// clamping switch and fallback/ceiling cap.
type MaxOutputTokensCapSettings struct {
	Enabled   bool
	GlobalCap int
}

type cachedMaxOutputTokensCapSettings struct {
	settings  MaxOutputTokensCapSettings
	expiresAt int64
}

// DefaultMaxOutputTokensCapSettings returns the safe built-in defaults.
func DefaultMaxOutputTokensCapSettings() MaxOutputTokensCapSettings {
	return MaxOutputTokensCapSettings{
		Enabled:   DefaultMaxOutputTokensCapEnabled,
		GlobalCap: DefaultMaxOutputTokensGlobalCap,
	}
}

// GetMaxOutputTokensCapSettings returns the cached outbound max-output-tokens
// cap settings without hitting PostgreSQL on the hot path.
func (s *SettingService) GetMaxOutputTokensCapSettings(ctx context.Context) MaxOutputTokensCapSettings {
	def := DefaultMaxOutputTokensCapSettings()
	if s == nil {
		return def
	}
	now := time.Now()
	if cached, ok := s.maxOutputTokensCapCache.Load().(*cachedMaxOutputTokensCapSettings); ok && cached != nil && hotSettingCacheFresh(cached.expiresAt, now) {
		return cached.settings
	}
	if s.settingRepo == nil {
		return def
	}
	val, _, _ := s.maxOutputTokensCapSF.Do(maxOutputTokensCapSettingsCacheKey, func() (any, error) {
		if cached, ok := s.maxOutputTokensCapCache.Load().(*cachedMaxOutputTokensCapSettings); ok && cached != nil && hotSettingCacheFresh(cached.expiresAt, time.Now()) {
			return cached.settings, nil
		}
		loaded, loadErr := s.loadMaxOutputTokensCapSettings(ctx)
		ttl := hotSettingCacheTTL
		if loadErr != nil {
			ttl = settingRefreshBackoffBase
		}
		s.maxOutputTokensCapCache.Store(&cachedMaxOutputTokensCapSettings{
			settings:  loaded,
			expiresAt: time.Now().Add(ttl).UnixNano(),
		})
		return loaded, loadErr
	})
	if res, ok := val.(MaxOutputTokensCapSettings); ok {
		return res
	}
	return def
}

func (s *SettingService) loadMaxOutputTokensCapSettings(ctx context.Context) (MaxOutputTokensCapSettings, error) {
	def := DefaultMaxOutputTokensCapSettings()
	if s == nil || s.settingRepo == nil {
		return def, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hotSettingDBTimeout)
	defer cancel()
	values := make(map[string]string, 2)
	var firstErr error
	for _, key := range []string{
		SettingKeyMaxOutputTokensCapEnabled,
		SettingKeyMaxOutputTokensGlobalCap,
	} {
		v, err := s.settingRepo.GetValue(dbCtx, key)
		if err != nil {
			if errors.Is(err, ErrSettingNotFound) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		values[key] = v
	}
	if firstErr != nil && len(values) == 0 {
		return def, firstErr
	}
	return parseMaxOutputTokensCapSettings(values), firstErr
}

func (s *SettingService) publishMaxOutputTokensCapSettings(cfg MaxOutputTokensCapSettings) {
	if s == nil {
		return
	}
	cfg = sanitizeMaxOutputTokensCapSettings(cfg)
	s.maxOutputTokensCapSF.Forget(maxOutputTokensCapSettingsCacheKey)
	s.maxOutputTokensCapCache.Store(&cachedMaxOutputTokensCapSettings{
		settings:  cfg,
		expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano(),
	})
}

func (s *SettingService) invalidateMaxOutputTokensCapSettingsCache() {
	if s == nil {
		return
	}
	s.maxOutputTokensCapSF.Forget(maxOutputTokensCapSettingsCacheKey)
	s.maxOutputTokensCapCache.Store((*cachedMaxOutputTokensCapSettings)(nil))
}

func parseMaxOutputTokensCapSettings(settings map[string]string) MaxOutputTokensCapSettings {
	cfg := DefaultMaxOutputTokensCapSettings()
	if len(settings) == 0 {
		return cfg
	}
	if raw, ok := settings[SettingKeyMaxOutputTokensCapEnabled]; ok && strings.TrimSpace(raw) != "" {
		cfg.Enabled = !isFalseSettingValue(raw)
	}
	if raw := strings.TrimSpace(settings[SettingKeyMaxOutputTokensGlobalCap]); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= MinMaxOutputTokensGlobalCap && v <= MaxMaxOutputTokensGlobalCap {
			cfg.GlobalCap = v
		}
	}
	return cfg
}

func sanitizeMaxOutputTokensCapSettings(cfg MaxOutputTokensCapSettings) MaxOutputTokensCapSettings {
	if cfg.GlobalCap < MinMaxOutputTokensGlobalCap || cfg.GlobalCap > MaxMaxOutputTokensGlobalCap {
		cfg.GlobalCap = DefaultMaxOutputTokensGlobalCap
	}
	return cfg
}

// resolveEffectiveMaxOutputTokensCap returns (cap, source) where source is
// "model" or "global". Returns (0, "") when the protection is disabled.
func resolveEffectiveMaxOutputTokensCap(
	ctx context.Context,
	settingSvc *SettingService,
	billingSvc *BillingService,
	account *Account,
	models ...string,
) (int, string) {
	cfg := sanitizeMaxOutputTokensCapSettings(settingSvc.GetMaxOutputTokensCapSettings(ctx))
	if !cfg.Enabled {
		return 0, ""
	}
	modelMax := resolveModelMaxOutputTokens(billingSvc, account, models...)
	if modelMax > 0 && modelMax <= cfg.GlobalCap {
		return modelMax, "model"
	}
	return cfg.GlobalCap, "global"
}

type outboundMaxOutputClampResult struct {
	Clamped               bool
	Field                 string
	Original              string
	ThinkingBudgetClamped bool
}

var (
	jsonKeyEscapeMarker            = []byte(`\u`)
	jsonKeyMaxTokens               = []byte(`"max_tokens"`)
	jsonKeyMaxCompletionTokens     = []byte(`"max_completion_tokens"`)
	jsonKeyMaxOutputTokens         = []byte(`"max_output_tokens"`)
	jsonKeyGeminiMaxOutputCamel    = []byte(`"maxOutputTokens"`)
	jsonKeyGeminiMaxOutputSnake    = []byte(`"max_output_tokens"`)
	outboundMaxOutputClampWinStart atomic.Int64
	outboundMaxOutputClampWinCount atomic.Int64
	outboundMaxOutputClampSupprCnt atomic.Int64
)

func protocolMayHaveOutputTokenKey(body []byte, protocol incompleteRequestProtocol) bool {
	if len(body) == 0 {
		return false
	}
	if bytes.Contains(body, jsonKeyEscapeMarker) {
		return true
	}
	switch protocol {
	case incompleteProtocolAnthropic:
		return bytes.Contains(body, jsonKeyMaxTokens)
	case incompleteProtocolOpenAIChat:
		return bytes.Contains(body, jsonKeyMaxTokens) || bytes.Contains(body, jsonKeyMaxCompletionTokens)
	case incompleteProtocolOpenAIResponses:
		return bytes.Contains(body, jsonKeyMaxOutputTokens)
	case incompleteProtocolGemini:
		return bytes.Contains(body, jsonKeyGeminiMaxOutputCamel) || bytes.Contains(body, jsonKeyGeminiMaxOutputSnake)
	default:
		return false
	}
}

// jsonPositiveNumberExceeds checks whether a JSON number value is strictly
// positive and exceeds threshold (or >= threshold when inclusive is true).
// It handles arbitrarily large integers and floating-point values without int64
// wraparound so inputs like 999999999999999999999999 or 1e400 never slip past.
func jsonPositiveNumberExceeds(res gjson.Result, threshold int, inclusive bool) (bool, string) {
	if !res.Exists() || res.Type != gjson.Number || threshold <= 0 {
		return false, ""
	}
	raw := strings.TrimSpace(res.Raw)
	if raw == "" || raw[0] == '-' {
		return false, ""
	}

	// Fast path for plain non-negative ASCII integers (zero allocations).
	allDigits := true
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		trimmed := strings.TrimLeft(raw, "0")
		if trimmed == "" {
			return false, ""
		}
		if len(trimmed) > 18 {
			// >= 10^18, guaranteed greater than any valid cap (<= 10^7).
			return true, strings.Clone(raw)
		}
		var n int64
		for i := 0; i < len(trimmed); i++ {
			n = n*10 + int64(trimmed[i]-'0')
		}
		if inclusive {
			if n >= int64(threshold) {
				return true, strings.Clone(raw)
			}
			return false, ""
		}
		if n > int64(threshold) {
			return true, strings.Clone(raw)
		}
		return false, ""
	}

	// Floating-point / scientific notation path.
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) && math.IsInf(f, 1) {
			return true, strings.Clone(raw)
		}
		return false, ""
	}
	if math.IsNaN(f) || f <= 0 {
		return false, ""
	}
	if inclusive {
		if f >= float64(threshold) {
			return true, strings.Clone(raw)
		}
		return false, ""
	}
	if f > float64(threshold) {
		return true, strings.Clone(raw)
	}
	return false, ""
}

type geminiOutputCapFieldPair struct {
	maxPath            string
	thinkingBudgetPath string
}

var geminiOutputCapFieldPairs = [...]geminiOutputCapFieldPair{
	{
		maxPath:            "generationConfig.maxOutputTokens",
		thinkingBudgetPath: "generationConfig.thinkingConfig.thinkingBudget",
	},
	{
		maxPath:            "generation_config.max_output_tokens",
		thinkingBudgetPath: "generation_config.thinking_config.thinking_budget",
	},
	{
		maxPath:            "request.generationConfig.maxOutputTokens",
		thinkingBudgetPath: "request.generationConfig.thinkingConfig.thinkingBudget",
	},
	{
		maxPath:            "request.generation_config.max_output_tokens",
		thinkingBudgetPath: "request.generation_config.thinking_config.thinking_budget",
	},
}

// clampOutboundMaxOutputTokens clamps oversized output-token request fields for
// the given outbound protocol without mutating the caller's slice. When no
// field exceeds effectiveCap, it returns body unchanged with zero allocations.
func clampOutboundMaxOutputTokens(
	body []byte,
	protocol incompleteRequestProtocol,
	effectiveCap int,
) ([]byte, outboundMaxOutputClampResult) {
	if len(body) == 0 || effectiveCap <= 0 || !protocolMayHaveOutputTokenKey(body, protocol) {
		return body, outboundMaxOutputClampResult{}
	}

	var (
		work []byte
		res  outboundMaxOutputClampResult
	)
	ensureWork := func() {
		if work == nil {
			work = append([]byte(nil), body...)
		}
	}
	setField := func(path string, value int, originalRaw string, primary bool) bool {
		ensureWork()
		updated, err := sjson.SetBytes(work, path, value)
		if err != nil {
			return false
		}
		work = updated
		if primary {
			if !res.Clamped {
				res.Clamped = true
				res.Field = path
				res.Original = originalRaw
			} else {
				res.Field += "," + path
			}
		}
		return true
	}

	switch protocol {
	case incompleteProtocolAnthropic:
		if exceeds, orig := jsonPositiveNumberExceeds(gjson.GetBytes(body, "max_tokens"), effectiveCap, false); exceeds {
			if setField("max_tokens", effectiveCap, orig, true) && effectiveCap > 1 {
				if atLeast, _ := jsonPositiveNumberExceeds(gjson.GetBytes(work, "thinking.budget_tokens"), effectiveCap, true); atLeast {
					if setField("thinking.budget_tokens", effectiveCap-1, "", false) {
						res.ThinkingBudgetClamped = true
					}
				}
			}
		}

	case incompleteProtocolOpenAIChat:
		for _, field := range []string{"max_tokens", "max_completion_tokens"} {
			src := body
			if work != nil {
				src = work
			}
			if exceeds, orig := jsonPositiveNumberExceeds(gjson.GetBytes(src, field), effectiveCap, false); exceeds {
				setField(field, effectiveCap, orig, true)
			}
		}

	case incompleteProtocolOpenAIResponses:
		if exceeds, orig := jsonPositiveNumberExceeds(gjson.GetBytes(body, "max_output_tokens"), effectiveCap, false); exceeds {
			setField("max_output_tokens", effectiveCap, orig, true)
		}

	case incompleteProtocolGemini:
		for _, pair := range geminiOutputCapFieldPairs {
			src := body
			if work != nil {
				src = work
			}
			if exceeds, orig := jsonPositiveNumberExceeds(gjson.GetBytes(src, pair.maxPath), effectiveCap, false); exceeds {
				if setField(pair.maxPath, effectiveCap, orig, true) && effectiveCap > 1 {
					if atLeast, _ := jsonPositiveNumberExceeds(gjson.GetBytes(work, pair.thinkingBudgetPath), effectiveCap, true); atLeast {
						if setField(pair.thinkingBudgetPath, effectiveCap-1, "", false) {
							res.ThinkingBudgetClamped = true
						}
					}
				}
			}
		}
	}

	if !res.Clamped || work == nil {
		return body, outboundMaxOutputClampResult{}
	}
	return work, res
}

// applyOutboundMaxOutputTokensCap clamps absurd outbound max-output-token
// fields strictly against the configured global safety ceiling (default 1.1M)
// on a copy of body, and emits a rate-limited structured log when clamping
// fires.
//
// Outbound requests are intentionally NOT clamped down to per-model
// max_output_tokens metadata (unlike local preauth estimation in
// resolveEffectiveMaxOutputTokensCap): silently truncating e.g. 393,217 or
// 1,000,000 down to 393,216 turns upstream HTTP 400 parameter-range rejections
// into HTTP 200 responses, breaking official API fidelity and causing false
// negatives in parameter-boundary verification checks.
func applyOutboundMaxOutputTokensCap(
	ctx context.Context,
	c *gin.Context,
	settingSvc *SettingService,
	_ *BillingService,
	account *Account,
	body []byte,
	protocol incompleteRequestProtocol,
	models ...string,
) []byte {
	if len(body) == 0 || !protocolMayHaveOutputTokenKey(body, protocol) {
		return body
	}
	cfg := sanitizeMaxOutputTokensCapSettings(settingSvc.GetMaxOutputTokensCapSettings(ctx))
	if !cfg.Enabled {
		return body
	}

	effectiveCap := cfg.GlobalCap
	clampedBody, res := clampOutboundMaxOutputTokens(body, protocol, effectiveCap)
	if res.Clamped {
		candidates := models
		hasModelCandidate := false
		for _, m := range models {
			if strings.TrimSpace(m) != "" {
				hasModelCandidate = true
				break
			}
		}
		if !hasModelCandidate {
			if bodyModel := strings.TrimSpace(gjson.GetBytes(body, "model").String()); bodyModel != "" {
				candidates = []string{strings.Clone(bodyModel)}
			}
		}
		logOutboundMaxOutputTokensClamped(c, account, res, effectiveCap, "global", candidates...)
	}
	return clampedBody
}

func allowOutboundMaxOutputClampLog(now time.Time) (allow bool, suppressed int64) {
	nowNs := now.UnixNano()
	windowNs := int64(outboundMaxOutputClampLogWindow)
	start := outboundMaxOutputClampWinStart.Load()
	if start == 0 || nowNs-start >= windowNs {
		if outboundMaxOutputClampWinStart.CompareAndSwap(start, nowNs) {
			outboundMaxOutputClampWinCount.Store(1)
			suppressed = outboundMaxOutputClampSupprCnt.Swap(0)
			return true, suppressed
		}
	}
	if outboundMaxOutputClampWinCount.Add(1) <= outboundMaxOutputClampLogBurst {
		return true, 0
	}
	outboundMaxOutputClampSupprCnt.Add(1)
	return false, 0
}

func logOutboundMaxOutputTokensClamped(
	c *gin.Context,
	account *Account,
	res outboundMaxOutputClampResult,
	effectiveCap int,
	capSource string,
	models ...string,
) {
	allow, suppressed := allowOutboundMaxOutputClampLog(time.Now())
	if !allow {
		return
	}
	logModel := ""
	for _, m := range models {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			logModel = trimmed
			break
		}
	}
	var accountID int64
	if account != nil {
		accountID = account.ID
	}
	requestID := ""
	if c != nil {
		if v, exists := c.Get("request_id"); exists {
			if s, ok := v.(string); ok {
				requestID = strings.TrimSpace(s)
			}
		}
		if requestID == "" && c.Request != nil {
			requestID = strings.TrimSpace(c.GetHeader("X-Request-ID"))
		}
	}
	fields := []zap.Field{
		zap.String("field", res.Field),
		zap.String("original", res.Original),
		zap.Int("effective_cap", effectiveCap),
		zap.String("cap_source", capSource),
		zap.String("model", logModel),
		zap.Int64("account_id", accountID),
		zap.String("request_id", requestID),
	}
	if res.ThinkingBudgetClamped {
		fields = append(fields, zap.Bool("thinking_budget_clamped", true))
	}
	if suppressed > 0 {
		fields = append(fields, zap.Int64("suppressed_since_last_window", suppressed))
	}
	logger.L().Info("max_output_tokens_clamped", fields...)
}
