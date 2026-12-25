package service

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// GroupModelAllowlist 是 service 层的分组模型白名单（与 domain.GroupModelAllowlist
// 字段一致，ent 持久化用 domain 类型，边界处显式转换）。
type GroupModelAllowlist struct {
	Enabled bool     `json:"enabled"`
	Models  []string `json:"models,omitempty"`
}

// DomainGroupModelAllowlist 把 service 白名单转换为 ent 持久化使用的 domain 类型。
func DomainGroupModelAllowlist(cfg GroupModelAllowlist) domain.GroupModelAllowlist {
	return domain.GroupModelAllowlist{Enabled: cfg.Enabled, Models: cfg.Models}
}

// GroupModelAllowlistFromDomain 把 ent 读出的 domain 白名单转换为 service 类型。
func GroupModelAllowlistFromDomain(cfg domain.GroupModelAllowlist) GroupModelAllowlist {
	return GroupModelAllowlist{Enabled: cfg.Enabled, Models: cfg.Models}
}

// supplementUnmappedOpenAIModels ensures a partial mapping catalog does not
// hide models from unmapped OpenAI accounts. An empty catalog is left unchanged
// so callers retain their existing discovery fallback.
func supplementUnmappedOpenAIModels(accounts []Account, models []string) []string {
	if len(models) == 0 {
		return models
	}
	for i := range accounts {
		account := &accounts[i]
		if account.Platform == PlatformOpenAI && len(account.GetModelMapping()) == 0 {
			return dedupeAndSortModelIDs(slices.Concat(models, openai.DefaultModelIDs()))
		}
	}
	return models
}

// normalizeGroupModelAllowlist 归一化管理端提交的分组模型白名单：
// 条目 TrimSpace、按小写去重保序；`*` 只允许出现在条目末尾；
// enabled=true 且列表为空视为配置错误，返回 400 而不是运行时静默放行/拒绝。
func normalizeGroupModelAllowlist(cfg GroupModelAllowlist) (GroupModelAllowlist, error) {
	out := GroupModelAllowlist{Enabled: cfg.Enabled}
	if len(cfg.Models) == 0 {
		if out.Enabled {
			return out, infraerrors.New(http.StatusBadRequest, "INVALID_MODEL_ALLOWLIST", "model allowlist cannot be enabled with an empty model list")
		}
		return out, nil
	}

	seen := make(map[string]struct{}, len(cfg.Models))
	out.Models = make([]string, 0, len(cfg.Models))
	for _, model := range cfg.Models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if strings.Contains(strings.TrimSuffix(model, "*"), "*") {
			return out, infraerrors.New(http.StatusBadRequest, "INVALID_MODEL_ALLOWLIST", `wildcard "*" is only allowed at the end of an allowlist entry`)
		}
		key := strings.ToLower(model)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out.Models = append(out.Models, model)
	}
	if len(out.Models) == 0 {
		if out.Enabled {
			return out, infraerrors.New(http.StatusBadRequest, "INVALID_MODEL_ALLOWLIST", "model allowlist cannot be enabled with an empty model list")
		}
		out.Models = nil
	}
	return out, nil
}

// ErrGroupModelNotAllowed indicates every candidate group deterministically
// rejected the requested model via group allowlist or subsite blacklist.
var ErrGroupModelNotAllowed = infraerrors.New(
	http.StatusNotFound,
	"MODEL_NOT_AVAILABLE",
	"Model is not available for this group",
)

// ModelAllowlistEnabled 报告该分组是否启用了模型白名单。
// 开启后所有携带模型的网关请求与模型列表接口都受白名单约束。
func (g *Group) ModelAllowlistEnabled() bool {
	return g != nil && g.ModelAllowlist.Enabled
}

// HasSubsiteModelRestrictions reports whether a runtime subsite blacklist or
// fail-closed model gate is active on this group.
func (g *Group) HasSubsiteModelRestrictions() bool {
	return g != nil && (g.SubsiteModelsFailClosed || len(g.SubsiteDisabledModels) > 0)
}

// HasModelRestrictions reports whether either the main-site group allowlist or
// a subsite-level model blacklist/fail-closed gate is active on this group.
func (g *Group) HasModelRestrictions() bool {
	return g != nil && (g.ModelAllowlistEnabled() || g.HasSubsiteModelRestrictions())
}

// IsModelDisabledBySubsite reports whether model is blocked by this group's
// runtime subsite blacklist or fail-closed gate. Empty model names pass through
// so handlers return their standard "model is required" validation error.
func (g *Group) IsModelDisabledBySubsite(model string) bool {
	if g == nil {
		return false
	}
	if strings.TrimSpace(model) == "" {
		return false
	}
	if g.SubsiteModelsFailClosed {
		return true
	}
	return SubsiteDisabledModelsContains(g.SubsiteDisabledModels, model)
}

// AllowsModel reports whether model satisfies both the group's main-site
// ModelAllowlist and any runtime subsite model blacklist/fail-closed gate.
func (g *Group) AllowsModel(model string) bool {
	if g == nil {
		return true
	}
	if g.ModelAllowlistEnabled() && !g.ModelAllowlist.Allows(model) {
		return false
	}
	if g.IsModelDisabledBySubsite(model) {
		return false
	}
	return true
}

// FilterSubsiteDisabledModels removes any model blocked by the group's runtime
// subsite blacklist (or returns nil when fail-closed), preserving order.
func (g *Group) FilterSubsiteDisabledModels(source []string) []string {
	if g == nil || !g.HasSubsiteModelRestrictions() {
		return source
	}
	if g.SubsiteModelsFailClosed {
		return nil
	}
	if len(source) == 0 {
		return source
	}
	filtered := make([]string, 0, len(source))
	for _, model := range source {
		if g.IsModelDisabledBySubsite(model) {
			continue
		}
		filtered = append(filtered, model)
	}
	return filtered
}

// FilterModelsForListing applies the group's main-site allowlist (when enabled)
// followed by any runtime subsite model blacklist.
func (g *Group) FilterModelsForListing(source []string) []string {
	if g == nil {
		return source
	}
	out := source
	if g.ModelAllowlistEnabled() {
		out = g.ModelAllowlist.FilterForListing(out)
	}
	return g.FilterSubsiteDisabledModels(out)
}

// SubsiteDisabledModelsContains checks whether model matches any entry in
// disabled using case-insensitive comparison, Gemini "models/" prefix stripping,
// Claude "-thinking" / dated-vs-short alias normalization, and OpenAI reasoning
// suffix normalization.
func SubsiteDisabledModelsContains(disabled []string, model string) bool {
	if len(disabled) == 0 {
		return false
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	candidates := subsiteDisabledModelCandidates(model)
	if len(candidates) == 0 {
		return false
	}
	for _, entry := range disabled {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		eNoModels := strings.TrimPrefix(e, "models/")
		for _, candidate := range candidates {
			if candidate == e || (eNoModels != "" && candidate == eNoModels) {
				return true
			}
		}
	}
	return false
}

func subsiteDisabledModelCandidates(model string) []string {
	candidates := make([]string, 0, 10)
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			return
		}
		for _, existing := range candidates {
			if existing == value {
				return
			}
		}
		candidates = append(candidates, value)
	}

	trimmed := strings.TrimSpace(model)
	lower := strings.ToLower(trimmed)
	noLongCtx := normalizeClaudeCodeLongContextModel(lower)
	noModels := strings.TrimPrefix(lower, "models/")
	noModelsNoLongCtx := normalizeClaudeCodeLongContextModel(noModels)
	noThinking := normalizeClaudeCodeLongContextModel(strings.TrimSuffix(noModelsNoLongCtx, "-thinking"))

	add(lower)
	add(noLongCtx)
	add(noModels)
	add(noModelsNoLongCtx)
	add(strings.TrimSuffix(noModels, "-thinking"))
	add(noThinking)
	add(claude.NormalizeModelID(noThinking))
	add(claude.DenormalizeModelID(noThinking))
	add(NormalizeOpenAICompatRequestedModel(trimmed))
	add(NormalizeOpenAICompatRequestedModel(noLongCtx))
	add(NormalizeOpenAICompatRequestedModel(noModels))
	add(NormalizeOpenAICompatRequestedModel(noModelsNoLongCtx))
	return candidates
}

// HasAnySubsiteModelRestrictions reports whether the API key (or any of its
// smart-routing candidate groups) has a runtime subsite model blacklist or
// fail-closed gate active.
func (k *APIKey) HasAnySubsiteModelRestrictions() bool {
	if k == nil {
		return false
	}
	return k.SubsiteHasAnyModelRestrictions ||
		k.SubsiteAllGroupsModelsFailClosed ||
		len(k.SubsiteAllGroupsDisabledModels) > 0 ||
		(k.Group != nil && k.Group.HasSubsiteModelRestrictions())
}

// HasModelRestrictionsAtIngress reports whether HTTP/WS ingress admission must
// inspect request model names for this API key.
func (k *APIKey) HasModelRestrictionsAtIngress() bool {
	if k == nil || k.Group == nil {
		return false
	}
	if k.Group.ModelAllowlistEnabled() {
		return true
	}
	if len(k.CandidateGroupIDs()) > 1 {
		return k.SubsiteAllGroupsModelsFailClosed || len(k.SubsiteAllGroupsDisabledModels) > 0
	}
	return k.Group.HasSubsiteModelRestrictions()
}

// AllowsModelAtIngress checks whether model may proceed past ingress admission.
// For single-group keys this enforces both Group.ModelAllowlist and the group's
// subsite blacklist; for multi-group smart-routing keys it blocks models that
// are disabled across ALL candidate groups (or when fail-closed) while letting
// per-group smart routing skip only the candidate groups that blacklisted it.
func (k *APIKey) AllowsModelAtIngress(model string) bool {
	if k == nil || k.Group == nil {
		return true
	}
	if strings.TrimSpace(model) == "" {
		return true
	}
	if len(k.CandidateGroupIDs()) > 1 {
		if k.Group.ModelAllowlistEnabled() && !k.Group.ModelAllowlist.Allows(model) {
			return false
		}
		if k.SubsiteAllGroupsModelsFailClosed {
			return false
		}
		if SubsiteDisabledModelsContains(k.SubsiteAllGroupsDisabledModels, model) {
			return false
		}
		return true
	}
	return k.Group.AllowsModel(model)
}

// IsModelDisabledBySubsiteAtIngress reports whether model is blocked by subsite
// blacklist/fail-closed constraints at ingress (used after composite alias
// resolution so aliases targeting a blacklisted model cannot bypass the gate).
func (k *APIKey) IsModelDisabledBySubsiteAtIngress(model string) bool {
	if k == nil || strings.TrimSpace(model) == "" {
		return false
	}
	if len(k.CandidateGroupIDs()) > 1 {
		return k.SubsiteAllGroupsModelsFailClosed || SubsiteDisabledModelsContains(k.SubsiteAllGroupsDisabledModels, model)
	}
	return k.Group != nil && k.Group.IsModelDisabledBySubsite(model)
}

// Allows 判断客户端请求的模型是否命中白名单。
// 准入只看客户端书写的模型名，与账号映射、渠道映射、合成路由改写无关；
// 候选形式覆盖代码中已有的模型名等价规则（Gemini models/ 前缀、
// Antigravity/Claude -thinking 宽容规则、OpenAI 推理后缀），不做模糊匹配。
func (a GroupModelAllowlist) Allows(model string) bool {
	if !a.Enabled {
		return true
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return true
	}
	candidates := groupModelAllowlistCandidates(model)
	for _, entry := range a.Models {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		entry = strings.ToLower(entry)
		if strings.HasSuffix(entry, "*") {
			prefix := strings.TrimSuffix(entry, "*")
			for _, candidate := range candidates {
				if strings.HasPrefix(candidate, prefix) {
					return true
				}
			}
			continue
		}
		for _, candidate := range candidates {
			if candidate == entry {
				return true
			}
		}
	}
	return false
}

// groupModelAllowlistCandidates 返回客户端模型名在白名单匹配中的候选形式（均已小写）。
func groupModelAllowlistCandidates(model string) []string {
	candidates := make([]string, 0, 8)
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			return
		}
		for _, existing := range candidates {
			if existing == value {
				return
			}
		}
		candidates = append(candidates, value)
	}

	trimmed := strings.TrimSpace(model)
	noLongCtx := normalizeClaudeCodeLongContextModel(trimmed)
	noModels := strings.TrimPrefix(trimmed, "models/")
	noModelsNoLongCtx := normalizeClaudeCodeLongContextModel(noModels)
	noThinking := normalizeClaudeCodeLongContextModel(strings.TrimSuffix(noModelsNoLongCtx, "-thinking"))

	add(trimmed)
	add(noLongCtx)
	add(noModels)
	add(noModelsNoLongCtx)
	add(claude.NormalizeModelID(strings.TrimSuffix(trimmed, "-thinking")))
	add(claude.NormalizeModelID(noThinking))
	add(NormalizeOpenAICompatRequestedModel(trimmed))
	add(NormalizeOpenAICompatRequestedModel(noLongCtx))
	return candidates
}

// FilterForListing 按白名单条目顺序生成模型列表输出。
// 精确条目沿用既有规则：只有出现在 source（账号映射键 ∪ 平台默认列表）的模式
// 集合中才输出；通配条目展开为 source 中所有匹配项并保持 source 顺序；全局去重。
func (a GroupModelAllowlist) FilterForListing(source []string) []string {
	if !a.Enabled {
		return source
	}
	if len(a.Models) == 0 {
		// 开启但为空的配置在管理端已被拒绝；对遗留脏数据保持“看到什么 = 能调什么”，
		// 列表与准入同时返回空。
		return nil
	}

	patterns := make([]string, 0, len(source))
	for _, pattern := range source {
		pattern = strings.TrimSpace(pattern)
		if pattern != "" {
			patterns = append(patterns, pattern)
		}
	}
	if len(patterns) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(a.Models)+len(patterns))
	filtered := make([]string, 0, len(patterns))
	add := func(model string) {
		key := strings.ToLower(model)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		filtered = append(filtered, model)
	}

	for _, entry := range a.Models {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.HasSuffix(entry, "*") {
			// 空 前缀（裸 `*` 条目）匹配全部来源，与 Allows 的全放行语义一致。
			prefix := strings.ToLower(strings.TrimSuffix(entry, "*"))
			for _, pattern := range patterns {
				if strings.HasPrefix(strings.ToLower(pattern), prefix) {
					add(pattern)
				}
			}
			continue
		}
		if allowlistSourcePatternAllowsModel(patterns, entry) {
			add(entry)
		}
	}
	return filtered
}

// allowlistSourcePatternAllowsModel 沿用 filterModelsByCustomList 时代的匹配规则：
// 精确相等、source 通配模式的前缀匹配，以及 Claude 归一化（-thinking 后缀）
// 后的精确匹配。比较与 Allows 一律大小写不敏感，保证「准入允许 ⇒ 列表可见」。
func allowlistSourcePatternAllowsModel(patterns []string, model string) bool {
	for _, pattern := range patterns {
		if strings.EqualFold(pattern, model) {
			return true
		}
		if strings.HasSuffix(pattern, "*") && strings.HasPrefix(strings.ToLower(model), strings.ToLower(strings.TrimSuffix(pattern, "*"))) {
			return true
		}
	}
	normalizedClaudeModel := claude.NormalizeModelID(strings.TrimSuffix(model, "-thinking"))
	if !strings.EqualFold(normalizedClaudeModel, model) {
		for _, pattern := range patterns {
			if strings.EqualFold(pattern, normalizedClaudeModel) {
				return true
			}
		}
	}
	return false
}
