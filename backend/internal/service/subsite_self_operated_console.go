package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/gin-gonic/gin"
)

// --- R2: Subsite Owner Self-Operated Accounts & Groups + Super-Admin Supervision ---

type SubsiteSelfOperatedAccountCreateInput struct {
	Name                        string
	Notes                       *string
	Platform                    string
	Type                        string
	Credentials                 map[string]any
	ModelMapping                map[string]string
	Extra                       map[string]any
	Concurrency                 int
	Priority                    int
	RateMultiplier              *float64
	LoadFactor                  *int
	ProxyID                     *int64
	GroupIDs                    []int64
	ExpiresAt                   *int64
	AutoPauseOnExpired          *bool
	ProbeEnabled                *bool
	RateSyncEnabled             *bool
	ProbeIntervalMinutes        *int
	ProbeBalanceIntervalMinutes *int
}

type SubsiteSelfOperatedAccountUpdateInput struct {
	Name                        *string
	Notes                       *string
	Type                        *string
	Credentials                 map[string]any
	ModelMapping                *map[string]string
	Extra                       map[string]any
	Concurrency                 *int
	Priority                    *int
	RateMultiplier              *float64
	LoadFactor                  *int
	Status                      *string
	Schedulable                 *bool
	ProxyID                     *int64
	ClearProxy                  bool
	GroupIDs                    *[]int64
	ExpiresAt                   *int64
	AutoPauseOnExpired          *bool
	ProbeEnabled                *bool
	RateSyncEnabled             *bool
	ProbeIntervalMinutes        *int
	ProbeBalanceIntervalMinutes *int
	SkipAutoProbe               *bool
}

type SubsiteSelfOperatedAccountBatchUpdateFields struct {
	RateMultiplier              *float64
	Concurrency                 *int
	Priority                    *int
	GroupIDs                    *[]int64
	Schedulable                 *bool
	ProxyID                     *int64
	ClearProxy                  bool
	ProbeEnabled                *bool
	RateSyncEnabled             *bool
	ProbeIntervalMinutes        *int
	ProbeBalanceIntervalMinutes *int
}

type SubsiteSelfOperatedGroupCreateInput struct {
	Name                           string
	Description                    string
	Platform                       string
	RateMultiplier                 float64
	IsExclusive                    bool
	SelfOperatedFundingMode        string
	DailyLimitUSD                  *float64
	WeeklyLimitUSD                 *float64
	MonthlyLimitUSD                *float64
	AllowImageGeneration           *bool
	AllowBatchImageGeneration      bool
	ImageRateIndependent           bool
	ImageRateMultiplier            *float64
	ImagePrice1K                   *float64
	ImagePrice2K                   *float64
	ImagePrice4K                   *float64
	VideoPrice480P                 *float64
	VideoPrice720P                 *float64
	VideoPrice1080P                *float64
	VideoModelPrices               map[string]map[string]float64
	SearchPricePer1k               *float64
	SupportedModelScopes           []string
	LongContextPricingEnabled      *bool
	AutoPriorityByRateEnabled      bool
	CrossProtocolConversionEnabled bool
	AllowMessagesDispatch          bool
	CCSPreferredModel              string
	SortOrder                      *int
	AccountIDs                     []int64
}

type SubsiteSelfOperatedGroupUpdateInput struct {
	Name                           *string
	Description                    *string
	Platform                       *string
	RateMultiplier                 *float64
	IsExclusive                    *bool
	Status                         *string
	SelfOperatedFundingMode        *string
	DailyLimitUSD                  *float64
	WeeklyLimitUSD                 *float64
	MonthlyLimitUSD                *float64
	AllowImageGeneration           *bool
	AllowBatchImageGeneration      *bool
	ImageRateIndependent           *bool
	ImageRateMultiplier            *float64
	ImagePrice1K                   *float64
	ImagePrice1KSet                bool
	ImagePrice2K                   *float64
	ImagePrice2KSet                bool
	ImagePrice4K                   *float64
	ImagePrice4KSet                bool
	VideoPrice480P                 *float64
	VideoPrice480PSet              bool
	VideoPrice720P                 *float64
	VideoPrice720PSet              bool
	VideoPrice1080P                *float64
	VideoPrice1080PSet             bool
	VideoModelPrices               map[string]map[string]float64
	SearchPricePer1k               *float64
	SearchPricePer1kSet            bool
	SupportedModelScopes           *[]string
	LongContextPricingEnabled      *bool
	AutoPriorityByRateEnabled      *bool
	CrossProtocolConversionEnabled *bool
	AllowMessagesDispatch          *bool
	CCSPreferredModel              *string
	SortOrder                      *int
	// Explicitly rejected cross-site / unsupported fields if passed by callers:
	FallbackGroupID             *int64
	FallbackGroupIDOnInvalidReq *int64
	ModelRouting                map[string][]int64
	CopyAccountsFromGroupIDs    []int64
	SubscriptionType            *string
}

const (
	subsiteMaxAccountModelMappingEntries = 500
	subsiteMaxAccountModelNameRunes      = 200
)

func isValidSelfOperatedModelName(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > subsiteMaxAccountModelNameRunes {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func normalizeSelfOperatedModelMapping(raw map[string]string) (map[string]any, error) {
	if len(raw) > subsiteMaxAccountModelMappingEntries {
		return nil, infraerrors.BadRequest("INVALID_MODEL_MAPPING", fmt.Sprintf("model_mapping cannot exceed %d entries", subsiteMaxAccountModelMappingEntries))
	}
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(raw))
	for rawSrc, rawDst := range raw {
		src := strings.TrimSpace(rawSrc)
		dst := strings.TrimSpace(rawDst)
		if !isValidSelfOperatedModelName(src) || !isValidSelfOperatedModelName(dst) {
			return nil, infraerrors.BadRequest("INVALID_MODEL_MAPPING", "model_mapping keys and values must be non-empty printable model names")
		}
		if _, dup := out[src]; dup {
			return nil, infraerrors.BadRequest("INVALID_MODEL_MAPPING", fmt.Sprintf("duplicate model_mapping source model %q after trimming whitespace", src))
		}
		out[src] = dst
	}
	return out, nil
}

func normalizeSelfOperatedModelMappingInCredentials(creds map[string]any) error {
	if creds == nil {
		return nil
	}
	rawVal, exists := creds["model_mapping"]
	if !exists || rawVal == nil {
		delete(creds, "model_mapping")
		return nil
	}
	var pairs map[string]string
	switch typed := rawVal.(type) {
	case map[string]string:
		pairs = typed
	case map[string]any:
		pairs = make(map[string]string, len(typed))
		for k, v := range typed {
			sv, ok := v.(string)
			if !ok {
				return infraerrors.BadRequest("INVALID_MODEL_MAPPING", "model_mapping values must be strings")
			}
			pairs[k] = sv
		}
	default:
		return infraerrors.BadRequest("INVALID_MODEL_MAPPING", "model_mapping must be a string map")
	}
	normalized, err := normalizeSelfOperatedModelMapping(pairs)
	if err != nil {
		return err
	}
	if len(normalized) == 0 {
		delete(creds, "model_mapping")
		return nil
	}
	creds["model_mapping"] = normalized
	return nil
}

const maxSelfOperatedAccountLoadFactor = 10000

// normalizeOptionalSelfOperatedLoadFactor aligns subsite account load_factor semantics
// with main-site accounts: nil or <= 0 clears the override (NULL in DB -> inherit concurrency),
// > 10000 is rejected with 400 BadRequest, and 1..10000 returns a defensive copy.
func normalizeOptionalSelfOperatedLoadFactor(raw *int) (*int, error) {
	if raw == nil || *raw <= 0 {
		return nil, nil
	}
	if *raw > maxSelfOperatedAccountLoadFactor {
		return nil, infraerrors.BadRequest("INVALID_LOAD_FACTOR", "load_factor must be <= 10000")
	}
	v := *raw
	return &v, nil
}

// sanitizeLegacySelfOperatedLoadFactor clears legacy non-positive load_factor values (e.g. 0)
// and bounds out-of-range legacy values without failing reads/duplicates/status updates.
func sanitizeLegacySelfOperatedLoadFactor(raw *int) *int {
	if raw == nil || *raw <= 0 {
		return nil
	}
	v := *raw
	if v > maxSelfOperatedAccountLoadFactor {
		v = maxSelfOperatedAccountLoadFactor
	}
	return &v
}

func isValidSelfOperatedPlatform(raw string) bool {
	p := strings.TrimSpace(raw)
	if p == "" || p == PlatformComposite {
		return false
	}
	return IsAllowedQuotaPlatform(p)
}

func isValidSelfOperatedAccountType(raw string) bool {
	switch strings.TrimSpace(raw) {
	case AccountTypeOAuth,
		AccountTypeSetupToken,
		AccountTypeAPIKey,
		AccountTypeUpstream,
		AccountTypeCloudflare,
		AccountTypeBedrock,
		AccountTypeServiceAccount:
		return true
	default:
		return false
	}
}

func normalizeSelfOperatedFundingMode(raw string) (string, error) {
	mode := strings.TrimSpace(raw)
	if mode == "" {
		return SubsiteFundingModeBalanceOnly, nil
	}
	switch mode {
	case SubsiteFundingModeBonusOnly, SubsiteFundingModeBalanceOnly:
		return mode, nil
	default:
		return "", ErrSubsiteFundingModeInvalid
	}
}

func normalizeSelfOperatedStatus(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case StatusActive:
		return StatusActive, nil
	case StatusDisabled, "inactive":
		return StatusDisabled, nil
	default:
		return "", infraerrors.BadRequest("INVALID_STATUS", "status must be active or disabled")
	}
}

func normalizedCredOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.ToLower(trimmed)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		if strings.Contains(host, ":") {
			return scheme + "://[" + host + "]:" + port
		}
		return scheme + "://" + host + ":" + port
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]"
	}
	return scheme + "://" + host
}

func extractCredURLOrigins(creds map[string]any) map[string]string {
	out := make(map[string]string)
	if len(creds) == 0 {
		return out
	}
	if rawBase, ok := creds["base_url"].(string); ok {
		if orig := normalizedCredOrigin(rawBase); orig != "" {
			out["base_url"] = orig
		}
	}
	if rawCustom, ok := creds["custom_base_url"].(string); ok {
		if orig := normalizedCredOrigin(rawCustom); orig != "" {
			out["custom_base_url"] = orig
		}
	}
	if rawMap, ok := creds["api_base_urls"].(map[string]any); ok {
		for k, v := range rawMap {
			if rawURL, ok := v.(string); ok {
				if orig := normalizedCredOrigin(rawURL); orig != "" {
					out["api_base_urls."+strings.TrimSpace(k)] = orig
				}
			}
		}
	}
	if rawStrMap, ok := creds["api_base_urls"].(map[string]string); ok {
		for k, rawURL := range rawStrMap {
			if orig := normalizedCredOrigin(rawURL); orig != "" {
				out["api_base_urls."+strings.TrimSpace(k)] = orig
			}
		}
	}
	return out
}

func extractExtraURLOrigins(extra map[string]any) map[string]string {
	out := make(map[string]string)
	if len(extra) == 0 {
		return out
	}
	if rawCustom, ok := extra["custom_base_url"].(string); ok {
		if orig := normalizedCredOrigin(rawCustom); orig != "" {
			out["extra.custom_base_url"] = orig
		}
	}
	if enabled, ok := extra["custom_base_url_enabled"].(bool); ok && enabled {
		out["extra.custom_base_url_enabled"] = "true"
	}
	return out
}

func originsMapsDiffer(oldOrigins, newOrigins map[string]string) bool {
	if len(oldOrigins) != len(newOrigins) {
		return true
	}
	for k, v := range newOrigins {
		if oldOrigins[k] != v {
			return true
		}
	}
	return false
}

func selfOperatedCredOriginsChanged(existing, incoming map[string]any) bool {
	if len(incoming) == 0 {
		return false
	}
	return originsMapsDiffer(extractCredURLOrigins(existing), extractCredURLOrigins(incoming))
}

func selfOperatedExtraOriginsChanged(existing, incoming map[string]any) bool {
	if incoming == nil {
		return false
	}
	return originsMapsDiffer(extractExtraURLOrigins(existing), extractExtraURLOrigins(incoming))
}

// UpstreamExtraOriginsChanged reports whether the normalized extra origin fields
// (custom_base_url / custom_base_url_enabled) differ between two complete extra maps.
func UpstreamExtraOriginsChanged(existing, next map[string]any) bool {
	return originsMapsDiffer(extractExtraURLOrigins(existing), extractExtraURLOrigins(next))
}

func hasSelfOperatedSensitiveCred(creds map[string]any) bool {
	if len(creds) == 0 {
		return false
	}
	for _, key := range SensitiveCredentialKeys {
		v, ok := creds[key]
		if !ok || v == nil {
			continue
		}
		if s, isStr := v.(string); isStr {
			if strings.TrimSpace(s) != "" {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func validateSelfOperatedAccountCredentialsOutbound(ctx context.Context, creds map[string]any) error {
	if len(creds) == 0 {
		return nil
	}
	if rawBase, ok := creds["base_url"].(string); ok && strings.TrimSpace(rawBase) != "" {
		normalized, err := validateAdminOutboundTarget(ctx, rawBase)
		if err != nil {
			return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
		}
		creds["base_url"] = normalized
	}
	if rawCustom, exists := creds["custom_base_url"]; exists && rawCustom != nil {
		rawStr, ok := rawCustom.(string)
		if !ok {
			return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", ErrAdminOutboundTargetRejected.Error())
		}
		if strings.TrimSpace(rawStr) != "" {
			normalized, err := validateAdminOutboundTarget(ctx, rawStr)
			if err != nil {
				return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
			}
			creds["custom_base_url"] = normalized
		}
	}
	if rawRegion, exists := creds["aws_region"]; exists && rawRegion != nil {
		rawStr, ok := rawRegion.(string)
		if !ok {
			return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", "invalid aws_region")
		}
		if strings.TrimSpace(rawStr) != "" {
			normalizedRegion, err := ValidateBedrockRegion(rawStr)
			if err != nil {
				return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
			}
			creds["aws_region"] = normalizedRegion
		}
	}
	if rawRuntimeID, exists := creds["agent_runtime_id"]; exists && rawRuntimeID != nil {
		rawStr, ok := rawRuntimeID.(string)
		if !ok {
			return infraerrors.BadRequest("INVALID_CREDENTIALS", "agent_runtime_id must be a string")
		}
		if strings.TrimSpace(rawStr) != "" {
			if err := ValidateOpenAIAgentIdentityRuntimeID(rawStr); err != nil {
				return infraerrors.BadRequest("INVALID_CREDENTIALS", err.Error())
			}
			creds["agent_runtime_id"] = strings.TrimSpace(rawStr)
		}
	}
	if rawMap, ok := creds["api_base_urls"].(map[string]any); ok && len(rawMap) > 0 {
		for k, v := range rawMap {
			if rawURL, ok := v.(string); ok && strings.TrimSpace(rawURL) != "" {
				normalized, err := validateAdminOutboundTarget(ctx, rawURL)
				if err != nil {
					return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
				}
				rawMap[k] = normalized
			}
		}
	}
	if rawStrMap, ok := creds["api_base_urls"].(map[string]string); ok && len(rawStrMap) > 0 {
		for k, rawURL := range rawStrMap {
			if strings.TrimSpace(rawURL) != "" {
				normalized, err := validateAdminOutboundTarget(ctx, rawURL)
				if err != nil {
					return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
				}
				rawStrMap[k] = normalized
			}
		}
	}
	return nil
}

func validateSelfOperatedAccountExtraOutbound(ctx context.Context, extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	rawCustom, exists := extra["custom_base_url"]
	if !exists || rawCustom == nil {
		return nil
	}
	rawStr, ok := rawCustom.(string)
	if !ok {
		return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", ErrAdminOutboundTargetRejected.Error())
	}
	if strings.TrimSpace(rawStr) == "" {
		return nil
	}
	normalized, err := validateAdminOutboundTarget(ctx, rawStr)
	if err != nil {
		return infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
	}
	extra["custom_base_url"] = normalized
	return nil
}

func (s *SubsiteConsoleService) scopedAccountRepo() SubsiteScopedAccountRepository {
	if s == nil || s.accountRepo == nil {
		return nil
	}
	scoped, _ := s.accountRepo.(SubsiteScopedAccountRepository)
	return scoped
}

func (s *SubsiteConsoleService) scopedGroupRepo() SubsiteScopedGroupRepository {
	if s == nil || s.groupRepo == nil {
		return nil
	}
	scoped, _ := s.groupRepo.(SubsiteScopedGroupRepository)
	return scoped
}

func (s *SubsiteConsoleService) getOwnedSelfOperatedAccount(ctx context.Context, subsiteID, accountID int64) (*Account, error) {
	if subsiteID <= 0 || accountID <= 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if scoped := s.scopedAccountRepo(); scoped != nil {
		acc, err := scoped.GetByIDForSubsite(ctx, accountID, subsiteID)
		if err != nil {
			return nil, err
		}
		if acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
			return nil, ErrSubsiteSelfOperatedIsolation
		}
		return acc, nil
	}
	if s.accountRepo == nil {
		return nil, ErrServiceUnavailable
	}
	acc, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	return acc, nil
}

func (s *SubsiteConsoleService) getOwnedSelfOperatedGroup(ctx context.Context, subsiteID, groupID int64) (*Group, error) {
	if subsiteID <= 0 || groupID <= 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if scoped := s.scopedGroupRepo(); scoped != nil {
		grp, err := scoped.GetByIDForSubsite(ctx, groupID, subsiteID)
		if err != nil {
			return nil, err
		}
		if grp == nil || grp.SubsiteID == nil || *grp.SubsiteID != subsiteID {
			return nil, ErrSubsiteSelfOperatedIsolation
		}
		return grp, nil
	}
	if s.groupRepo == nil {
		return nil, ErrServiceUnavailable
	}
	grp, err := s.groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if grp == nil || grp.SubsiteID == nil || *grp.SubsiteID != subsiteID {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	return grp, nil
}

func (s *SubsiteConsoleService) notifySelfOperatedGroupChanged(ctx context.Context, groupID int64) {
	if s == nil {
		return
	}
	if s.subsiteService != nil {
		s.subsiteService.InvalidateCaches(ctx)
	}
	if s.authCache != nil && groupID > 0 {
		s.authCache.InvalidateAuthCacheByGroupID(ctx, groupID)
	}
	if s.schedulerSnapshot != nil && groupID > 0 {
		s.schedulerSnapshot.InvalidateGroup(ctx, groupID)
	}
}

func (s *SubsiteConsoleService) notifySelfOperatedAccountChanged(ctx context.Context, account *Account, extraGroupIDs ...int64) {
	if s == nil {
		return
	}
	if s.schedulerSnapshot != nil {
		s.schedulerSnapshot.InvalidateAccount(ctx, account)
		for _, gid := range extraGroupIDs {
			if gid > 0 {
				s.schedulerSnapshot.InvalidateGroup(ctx, gid)
			}
		}
	}
}

// --- Owner Self-Operated Accounts CRUD ---

func (s *SubsiteConsoleService) ListOwnerSelfOperatedAccounts(
	ctx context.Context,
	subsite *Subsite,
	params pagination.PaginationParams,
	platform, accountType, status, search string,
) ([]Account, *pagination.PaginationResult, error) {
	return s.ListOwnerSelfOperatedAccountsWithFilters(ctx, subsite, params, SubsiteAccountListFilter{
		Platform:    platform,
		AccountType: accountType,
		Status:      status,
		Search:      search,
	})
}

func (s *SubsiteConsoleService) ListOwnerSelfOperatedAccountsWithFilters(
	ctx context.Context,
	subsite *Subsite,
	params pagination.PaginationParams,
	filter SubsiteAccountListFilter,
) ([]Account, *pagination.PaginationResult, error) {
	if s == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	if filter.GroupID < 0 && filter.GroupID != AccountListGroupUngrouped {
		return nil, nil, infraerrors.BadRequest("INVALID_GROUP_FILTER", "invalid group filter")
	}
	// Fail-closed tenant isolation: any positive group_id must belong to this subsite.
	if filter.GroupID > 0 {
		if _, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, filter.GroupID); gErr != nil {
			return nil, nil, ErrSubsiteSelfOperatedIsolation
		}
	}
	filter.Platform = strings.TrimSpace(filter.Platform)
	filter.AccountType = strings.TrimSpace(filter.AccountType)
	filter.Status = strings.TrimSpace(filter.Status)
	filter.Search = strings.TrimSpace(filter.Search)
	filter.UpstreamHost = NormalizeAccountUpstreamHostFilter(filter.UpstreamHost)
	if filter.UpstreamHost != "" {
		ctx = WithAccountListUpstreamHost(ctx, filter.UpstreamHost)
	}
	if filtered, ok := s.accountRepo.(SubsiteFilteredAccountRepository); ok && filtered != nil {
		return filtered.ListBySubsiteIDWithFilters(ctx, subsite.ID, params, filter)
	}
	if filter.GroupID != 0 || filter.UpstreamHost != "" {
		return nil, nil, ErrServiceUnavailable
	}
	scoped := s.scopedAccountRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	return scoped.ListBySubsiteID(ctx, subsite.ID, params, filter.Platform, filter.AccountType, filter.Status, filter.Search)
}

// LoadOwnerSelfOperatedAccountsConcurrency fetches live current_concurrency counts
// via concurrencySvc.GetAccountsLoadBatch. Returns (nil, false) on nil service or
// transient error so callers degrade gracefully.
func (s *SubsiteConsoleService) LoadOwnerSelfOperatedAccountsConcurrency(
	ctx context.Context,
	accounts []Account,
) (map[int64]int, bool) {
	if s == nil || s.concurrencySvc == nil || len(accounts) == 0 {
		return nil, false
	}
	loadReq := make([]AccountWithConcurrency, 0, len(accounts))
	for i := range accounts {
		if accounts[i].ID <= 0 {
			continue
		}
		loadReq = append(loadReq, AccountWithConcurrency{
			ID:             accounts[i].ID,
			MaxConcurrency: accounts[i].EffectiveLoadFactor(),
		})
	}
	if len(loadReq) == 0 {
		return nil, false
	}
	loadMap, err := s.concurrencySvc.GetAccountsLoadBatch(ctx, loadReq)
	if err != nil {
		slog.Warn("subsite_self_operated_accounts_load_batch_failed", "error", err)
		return nil, false
	}
	counts := make(map[int64]int, len(loadReq))
	for _, req := range loadReq {
		if info := loadMap[req.ID]; info != nil {
			counts[req.ID] = info.CurrentConcurrency
		} else {
			counts[req.ID] = 0
		}
	}
	return counts, true
}

func (s *SubsiteConsoleService) GetOwnerSelfOperatedAccount(ctx context.Context, subsite *Subsite, accountID int64) (*Account, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	return s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
}

func (s *SubsiteConsoleService) CreateOwnerSelfOperatedAccount(
	ctx context.Context,
	subsite *Subsite,
	actorUserID int64,
	input SubsiteSelfOperatedAccountCreateInput,
) (*Account, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_NAME", "account name must be 1..100 characters")
	}
	if !isValidSelfOperatedPlatform(input.Platform) {
		return nil, infraerrors.BadRequest("INVALID_PLATFORM", "unsupported self-operated platform")
	}
	if !isValidSelfOperatedAccountType(input.Type) {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_TYPE", "unsupported self-operated account type")
	}
	if len(input.Credentials) == 0 {
		return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "credentials are required")
	}
	if input.RateMultiplier != nil && (math.IsNaN(*input.RateMultiplier) || math.IsInf(*input.RateMultiplier, 0) || *input.RateMultiplier < 0) {
		return nil, infraerrors.BadRequest("INVALID_RATE_MULTIPLIER", "rate_multiplier must be >= 0")
	}
	concurrency := input.Concurrency
	if concurrency <= 0 {
		concurrency = 5
	}
	if err := ValidateAccountSchedulingFields(&concurrency, &input.Priority); err != nil {
		return nil, err
	}
	loadFactor, err := normalizeOptionalSelfOperatedLoadFactor(input.LoadFactor)
	if err != nil {
		return nil, err
	}

	creds, err := cloneAccountJSONMap(input.Credentials)
	if err != nil {
		return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "invalid credentials format")
	}
	creds = StripCustomUsageManaged(creds, CustomUsageCredentialsKey)
	if len(creds) == 0 {
		return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "credentials are required")
	}
	if len(input.ModelMapping) > 0 {
		normalizedMM, mmErr := normalizeSelfOperatedModelMapping(input.ModelMapping)
		if mmErr != nil {
			return nil, mmErr
		}
		if len(normalizedMM) > 0 {
			creds["model_mapping"] = normalizedMM
		}
	} else if _, hasMM := creds["model_mapping"]; hasMM {
		if mmErr := normalizeSelfOperatedModelMappingInCredentials(creds); mmErr != nil {
			return nil, mmErr
		}
	}
	if err := validateSelfOperatedAccountCredentialsOutbound(ctx, creds); err != nil {
		return nil, err
	}
	if err := NormalizeHeaderOverrideCredentials(creds); err != nil {
		return nil, err
	}
	if err := ValidateHeaderOverrideVariableUsage(input.Type, creds); err != nil {
		return nil, err
	}
	creds = SanitizeStoredCredentials(input.Platform, creds)

	var extra map[string]any
	if input.Extra != nil {
		extra, err = cloneAccountJSONMap(input.Extra)
		if err != nil {
			return nil, infraerrors.BadRequest("INVALID_EXTRA", "invalid extra format")
		}
		extra = StripCustomUsageManaged(extra, CustomUsageExtraKey)
		if err := validateSelfOperatedAccountExtraOutbound(ctx, extra); err != nil {
			return nil, err
		}
		stripSelfOperatedManagedExtraKeys(extra)
		extra, err = normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(strings.TrimSpace(input.Platform), strings.TrimSpace(input.Type), extra)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(input.Platform) == PlatformOpenAI && strings.TrimSpace(input.Type) == AccountTypeAPIKey && extra[OpenAIIgnoreDefaultServiceTierDowngradeExtraKey] == true {
			if err := validateOpenAITierEndpoint(creds); err != nil {
				return nil, err
			}
		}
		if err := ValidateUpstreamRateGuardExtra(extra); err != nil {
			return nil, err
		}
		if err := ValidateAccountCircuitBreakerExtra(extra); err != nil {
			return nil, err
		}
		if err := ValidateCountTokensRateLimitFallbackExtra(extra); err != nil {
			return nil, err
		}
		if err := ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(extra); err != nil {
			return nil, err
		}
	}
	creds, extra, probeEnabled, rateSyncEnabled := applyAPIKeyAccountCreateDefaults(
		input.Platform,
		input.Type,
		creds,
		extra,
		input.ProbeEnabled,
		input.RateSyncEnabled,
		input.RateMultiplier,
	)
	if extra != nil {
		if err := ValidateUpstreamBalanceAlertExtra(extra); err != nil {
			return nil, err
		}
		if err := s.validateSubsiteUpstreamBalanceAlertCustomEmails(ctx, subsite.ID, nil, extra); err != nil {
			return nil, err
		}
	}
	if input.ProbeIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeIntervalMinutes(*input.ProbeIntervalMinutes); err != nil {
			return nil, err
		}
	}
	if input.ProbeBalanceIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeBalanceIntervalMinutes(*input.ProbeBalanceIntervalMinutes); err != nil {
			return nil, err
		}
	}

	if rateSyncEnabled != nil && *rateSyncEnabled {
		if probeEnabled != nil && !*probeEnabled {
			return nil, infraerrors.BadRequest(
				"UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE",
				"upstream billing rate sync requires upstream billing probe",
			)
		}
		enabled := true
		probeEnabled = &enabled
	}
	if probeEnabled != nil && !*probeEnabled {
		disabled := false
		rateSyncEnabled = &disabled
	}

	uniqueGroups := make([]int64, 0, len(input.GroupIDs))
	if len(input.GroupIDs) > 0 {
		seen := make(map[int64]struct{}, len(input.GroupIDs))
		for _, gid := range input.GroupIDs {
			if gid <= 0 {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if _, ok := seen[gid]; ok {
				continue
			}
			seen[gid] = struct{}{}
			grp, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, gid)
			if gErr != nil {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if !strings.EqualFold(strings.TrimSpace(grp.Platform), strings.TrimSpace(input.Platform)) {
				return nil, infraerrors.BadRequest("SELF_OPERATED_PLATFORM_MISMATCH", "bound self-operated group platform must match account platform")
			}
			uniqueGroups = append(uniqueGroups, gid)
		}
	}

	var validatedProxyID *int64
	if input.ProxyID != nil {
		validatedProxyID, err = s.validateOwnedActiveSubsiteProxyID(ctx, subsite.ID, *input.ProxyID)
		if err != nil {
			return nil, err
		}
	}

	var expiresAt *time.Time
	if input.ExpiresAt != nil && *input.ExpiresAt > 0 {
		t := time.Unix(*input.ExpiresAt, 0).UTC()
		expiresAt = &t
	}
	subID := subsite.ID
	var createdBy *int64
	if actorUserID > 0 {
		createdBy = &actorUserID
	}
	account := &Account{
		Name:               name,
		Notes:              normalizeAccountNotes(input.Notes),
		Platform:           strings.TrimSpace(input.Platform),
		Type:               strings.TrimSpace(input.Type),
		Credentials:        creds,
		Extra:              extra,
		ProxyID:            validatedProxyID,
		Concurrency:        concurrency,
		Priority:           input.Priority,
		RateMultiplier:     input.RateMultiplier,
		LoadFactor:         loadFactor,
		Status:             StatusActive,
		Schedulable:        true,
		ExpiresAt:          expiresAt,
		AutoPauseOnExpired: input.AutoPauseOnExpired != nil && *input.AutoPauseOnExpired,
		SubsiteID:          &subID,
		CreatedBy:          createdBy,
	}
	if (probeEnabled != nil && *probeEnabled) || (rateSyncEnabled != nil && *rateSyncEnabled) ||
		(input.ProbeIntervalMinutes != nil && *input.ProbeIntervalMinutes > 0) ||
		(input.ProbeBalanceIntervalMinutes != nil && *input.ProbeBalanceIntervalMinutes > 0) {
		if !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
	}
	if probeEnabled != nil || rateSyncEnabled != nil ||
		input.ProbeIntervalMinutes != nil || input.ProbeBalanceIntervalMinutes != nil {
		if account.Extra == nil {
			account.Extra = make(map[string]any)
		}
		if probeEnabled != nil {
			account.Extra[UpstreamBillingProbeEnabledExtraKey] = *probeEnabled
		}
		if rateSyncEnabled != nil {
			account.Extra[UpstreamBillingRateSyncEnabledExtraKey] = *rateSyncEnabled
		}
		if input.ProbeIntervalMinutes != nil {
			if *input.ProbeIntervalMinutes > 0 {
				account.Extra[UpstreamBillingProbeIntervalMinutesExtraKey] = *input.ProbeIntervalMinutes
			} else {
				delete(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey)
			}
		}
		if input.ProbeBalanceIntervalMinutes != nil {
			if *input.ProbeBalanceIntervalMinutes > 0 {
				account.Extra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] = *input.ProbeBalanceIntervalMinutes
			} else {
				delete(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
			}
		}
	}
	if !isUpstreamBillingProbeAccount(account) && account.Extra != nil {
		delete(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey)
		delete(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
	}

	if input.ProxyID != nil {
		if err := s.withSubsiteProxyTx(ctx, subsite.ID, func(txCtx context.Context) error {
			validID, pErr := s.validateOwnedActiveSubsiteProxyID(txCtx, subsite.ID, *input.ProxyID)
			if pErr != nil {
				return pErr
			}
			account.ProxyID = validID
			return s.accountRepo.Create(txCtx, account)
		}); err != nil {
			return nil, err
		}
	} else {
		if err := s.accountRepo.Create(ctx, account); err != nil {
			return nil, err
		}
	}
	if len(uniqueGroups) > 0 {
		if err := s.accountRepo.BindGroups(ctx, account.ID, uniqueGroups); err != nil {
			return nil, err
		}
		account.GroupIDs = uniqueGroups
	}
	if cfg, ok := UpstreamRateGuardConfigFromExtra(account.Extra); ok && cfg.Enabled {
		evaluateAndApplyAccountUpstreamRateGuard(ctx, s.accountRepo, s.groupRepo, account.ID, timezone.Now())
	}
	s.notifySelfOperatedAccountChanged(ctx, account, uniqueGroups...)
	return s.getOwnedSelfOperatedAccount(ctx, subsite.ID, account.ID)
}

func (s *SubsiteConsoleService) UpdateOwnerSelfOperatedAccount(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
	input SubsiteSelfOperatedAccountUpdateInput,
) (*Account, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	account, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return nil, err
	}
	prevGroupIDs := append([]int64(nil), account.GroupIDs...)
	previousRate := account.BillingRateMultiplier()
	previousProbeIdentity := upstreamBillingProbeIdentity(account)
	previousProbeEnabled := upstreamBillingProbeEnabled(account)
	previousRateSyncEnabled := upstreamBillingRateSyncEnabled(account)

	if input.Concurrency != nil || input.Priority != nil {
		if err := ValidateAccountSchedulingFields(input.Concurrency, input.Priority); err != nil {
			return nil, err
		}
	}
	if input.RateMultiplier != nil && (math.IsNaN(*input.RateMultiplier) || math.IsInf(*input.RateMultiplier, 0) || *input.RateMultiplier < 0) {
		return nil, infraerrors.BadRequest("INVALID_RATE_MULTIPLIER", "rate_multiplier must be >= 0")
	}
	var normalizedLoadFactor *int
	if input.LoadFactor != nil {
		normalizedLoadFactor, err = normalizeOptionalSelfOperatedLoadFactor(input.LoadFactor)
		if err != nil {
			return nil, err
		}
	}
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 {
			return nil, infraerrors.BadRequest("INVALID_ACCOUNT_NAME", "account name must be 1..100 characters")
		}
		account.Name = name
	}
	if input.Notes != nil {
		account.Notes = normalizeAccountNotes(input.Notes)
	}
	if input.Type != nil && strings.TrimSpace(*input.Type) != "" {
		if !isValidSelfOperatedAccountType(*input.Type) {
			return nil, infraerrors.BadRequest("INVALID_ACCOUNT_TYPE", "unsupported self-operated account type")
		}
		account.Type = strings.TrimSpace(*input.Type)
	}
	var incomingCreds map[string]any
	if len(input.Credentials) > 0 {
		var cErr error
		incomingCreds, cErr = cloneAccountJSONMap(input.Credentials)
		if cErr != nil {
			return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "invalid credentials format")
		}
		incomingCreds = StripCustomUsageManaged(incomingCreds, CustomUsageCredentialsKey)
		if len(incomingCreds) > 0 {
			if err := validateSelfOperatedAccountCredentialsOutbound(ctx, incomingCreds); err != nil {
				return nil, err
			}
		}
	}
	var clonedExtra map[string]any
	if input.Extra != nil {
		var eErr error
		clonedExtra, eErr = cloneAccountJSONMap(input.Extra)
		if eErr != nil {
			return nil, infraerrors.BadRequest("INVALID_EXTRA", "invalid extra format")
		}
		clonedExtra = StripCustomUsageManaged(clonedExtra, CustomUsageExtraKey)
		if err := validateSelfOperatedAccountExtraOutbound(ctx, clonedExtra); err != nil {
			return nil, err
		}
	}
	// Credential-Origin Binding: if base_url / api_base_urls / Extra["custom_base_url"]
	// origin changed (including enabling custom_base_url), never retain previously stored
	// secrets unless explicitly re-supplied in incomingCreds.
	previousTierEndpoint := account.GetCredential("base_url")
	originsChanged := selfOperatedCredOriginsChanged(account.Credentials, incomingCreds) ||
		selfOperatedExtraOriginsChanged(account.Extra, clonedExtra)
	if originsChanged && hasSelfOperatedSensitiveCred(account.Credentials) && !hasSelfOperatedSensitiveCred(incomingCreds) {
		return nil, infraerrors.BadRequest(
			"SELF_OPERATED_SECRET_REQUIRED_ON_ORIGIN_CHANGE",
			"changing upstream base_url origin requires re-entering account credentials",
		)
	}
	if len(incomingCreds) > 0 {
		var merged map[string]any
		if originsChanged {
			merged = incomingCreds
		} else {
			merged = MergePreservingSensitiveCreds(account.Credentials, incomingCreds)
		}
		if _, hasIncomingMM := incomingCreds["model_mapping"]; !hasIncomingMM && input.ModelMapping == nil {
			if existingMM, ok := account.Credentials["model_mapping"]; ok && existingMM != nil {
				merged["model_mapping"] = existingMM
			}
		}
		if _, hasMM := merged["model_mapping"]; hasMM && input.ModelMapping == nil {
			if mmErr := normalizeSelfOperatedModelMappingInCredentials(merged); mmErr != nil {
				return nil, mmErr
			}
		}
		if err := validateSelfOperatedAccountCredentialsOutbound(ctx, merged); err != nil {
			return nil, err
		}
		if err := NormalizeHeaderOverrideCredentials(merged); err != nil {
			return nil, err
		}
		if err := ValidateHeaderOverrideVariableUsage(account.Type, merged); err != nil {
			return nil, err
		}
		account.Credentials = SanitizeStoredCredentials(account.Platform, merged)
	}
	if input.ModelMapping != nil {
		normalizedMM, mmErr := normalizeSelfOperatedModelMapping(*input.ModelMapping)
		if mmErr != nil {
			return nil, mmErr
		}
		nextCreds, cloneErr := cloneAccountJSONMap(account.Credentials)
		if cloneErr != nil {
			return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "invalid credentials format")
		}
		if nextCreds == nil {
			nextCreds = make(map[string]any)
		}
		if len(normalizedMM) == 0 {
			delete(nextCreds, "model_mapping")
		} else {
			nextCreds["model_mapping"] = normalizedMM
		}
		account.Credentials = nextCreds
	}
	requestedProbeEnabledUpdate := input.ProbeEnabled
	requestedRateSyncEnabledUpdate := input.RateSyncEnabled
	if clonedExtra != nil {
		if requestedProbeEnabled, hasRequestedProbeEnabled := clonedExtra[UpstreamBillingProbeEnabledExtraKey]; hasRequestedProbeEnabled {
			enabled, ok := requestedProbeEnabled.(bool)
			if !ok {
				return nil, infraerrors.BadRequest("INVALID_UPSTREAM_BILLING_PROBE_ENABLED", "upstream_billing_probe_enabled must be a boolean")
			}
			if requestedProbeEnabledUpdate != nil && *requestedProbeEnabledUpdate != enabled {
				return nil, infraerrors.BadRequest("CONFLICTING_UPSTREAM_BILLING_PROBE_ENABLED", "conflicting upstream_billing_probe_enabled values")
			}
			requestedProbeEnabledUpdate = &enabled
		}
		stripSelfOperatedManagedExtraKeys(clonedExtra)
		clonedExtra, err = normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(account.Platform, account.Type, clonedExtra)
		if err != nil {
			return nil, err
		}
		if err := ValidateUpstreamRateGuardExtra(clonedExtra); err != nil {
			return nil, err
		}
		if err := ValidateAccountCircuitBreakerExtra(clonedExtra); err != nil {
			return nil, err
		}
		if err := ValidateCountTokensRateLimitFallbackExtra(clonedExtra); err != nil {
			return nil, err
		}
		if err := ValidateUpstreamBalanceAlertExtra(clonedExtra); err != nil {
			return nil, err
		}
		_, rawHadRateInterval := clonedExtra[UpstreamBillingProbeIntervalMinutesExtraKey]
		_, rawHadBalInterval := clonedExtra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey]
		if err := ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(clonedExtra); err != nil {
			return nil, err
		}
		explicitClearRateInterval := rawHadRateInterval && clonedExtra[UpstreamBillingProbeIntervalMinutesExtraKey] == nil
		explicitClearBalInterval := rawHadBalInterval && clonedExtra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] == nil
		if err := s.validateSubsiteUpstreamBalanceAlertCustomEmails(ctx, subsite.ID, account.Extra, clonedExtra); err != nil {
			return nil, err
		}
		preserveManagedAccountExtra(account, clonedExtra)
		if explicitClearRateInterval {
			delete(clonedExtra, UpstreamBillingProbeIntervalMinutesExtraKey)
		}
		if explicitClearBalInterval {
			delete(clonedExtra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
		}
		account.Extra = clonedExtra
	}
	if requestedRateSyncEnabledUpdate != nil && *requestedRateSyncEnabledUpdate {
		if requestedProbeEnabledUpdate != nil && !*requestedProbeEnabledUpdate {
			return nil, infraerrors.BadRequest(
				"UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE",
				"upstream billing rate sync requires upstream billing probe",
			)
		}
		enabled := true
		requestedProbeEnabledUpdate = &enabled
	}
	if requestedProbeEnabledUpdate != nil && !*requestedProbeEnabledUpdate {
		disabled := false
		requestedRateSyncEnabledUpdate = &disabled
	}
	if (requestedProbeEnabledUpdate != nil && *requestedProbeEnabledUpdate) ||
		(requestedRateSyncEnabledUpdate != nil && *requestedRateSyncEnabledUpdate) {
		if !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
	}
	if account.Extra == nil && (requestedProbeEnabledUpdate != nil || requestedRateSyncEnabledUpdate != nil) {
		account.Extra = make(map[string]any)
	}
	if requestedProbeEnabledUpdate != nil {
		account.Extra[UpstreamBillingProbeEnabledExtraKey] = *requestedProbeEnabledUpdate
	}
	if requestedRateSyncEnabledUpdate != nil {
		account.Extra[UpstreamBillingRateSyncEnabledExtraKey] = *requestedRateSyncEnabledUpdate
	}
	if input.ClearProxy {
		account.ProxyID = nil
		account.Proxy = nil
	} else if input.ProxyID != nil {
		validatedProxyID, pErr := s.validateOwnedActiveSubsiteProxyID(ctx, subsite.ID, *input.ProxyID)
		if pErr != nil {
			return nil, pErr
		}
		account.ProxyID = validatedProxyID
		account.Proxy = nil
	}

	if input.ProbeIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeIntervalMinutes(*input.ProbeIntervalMinutes); err != nil {
			return nil, err
		}
		if *input.ProbeIntervalMinutes > 0 && !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
		if *input.ProbeIntervalMinutes > 0 {
			if account.Extra == nil {
				account.Extra = make(map[string]any)
			}
			account.Extra[UpstreamBillingProbeIntervalMinutesExtraKey] = *input.ProbeIntervalMinutes
		} else if account.Extra != nil {
			delete(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey)
		}
	}
	if input.ProbeBalanceIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeBalanceIntervalMinutes(*input.ProbeBalanceIntervalMinutes); err != nil {
			return nil, err
		}
		if *input.ProbeBalanceIntervalMinutes > 0 && !isUpstreamBillingProbeAccount(account) {
			return nil, ErrUpstreamBillingProbeAccountInvalid
		}
		if *input.ProbeBalanceIntervalMinutes > 0 {
			if account.Extra == nil {
				account.Extra = make(map[string]any)
			}
			account.Extra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] = *input.ProbeBalanceIntervalMinutes
		} else if account.Extra != nil {
			delete(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
		}
	}
	if !isUpstreamBillingProbeAccount(account) && account.Extra != nil {
		delete(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey)
		delete(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
	}

	probeIdentityChanged := !reflect.DeepEqual(previousProbeIdentity, upstreamBillingProbeIdentity(account))
	if probeIdentityChanged && account.Extra != nil {
		delete(account.Extra, UpstreamBillingProbeExtraKey)
		delete(account.Extra, UpstreamBillingUserIDExtraKey)
		resetUpstreamBalanceAlertStatePreservingCooldown(account.Extra)
		if !isUpstreamBillingProbeAccount(account) {
			delete(account.Extra, UpstreamBillingProbeEnabledExtraKey)
			delete(account.Extra, UpstreamBillingRateSyncEnabledExtraKey)
			delete(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey)
			delete(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
			delete(account.Extra, UpstreamBillingRateSyncRebaselineExtraKey)
			delete(account.Extra, UpstreamBalanceAlertStateExtraKey)
			disabled := false
			requestedProbeEnabledUpdate = &disabled
			requestedRateSyncEnabledUpdate = &disabled
		} else if upstreamBillingRateSyncEnabled(account) {
			account.Extra[UpstreamBillingRateSyncRebaselineExtraKey] = NewUpstreamBillingRateSyncRebaselineDeadline(time.Now().UTC())
		}
	}
	if account.Extra != nil {
		if (requestedProbeEnabledUpdate != nil && !*requestedProbeEnabledUpdate) || !isUpstreamBillingProbeAccount(account) {
			delete(account.Extra, UpstreamBalanceAlertStateExtraKey)
		} else if originsChanged {
			resetUpstreamBalanceAlertStatePreservingCooldown(account.Extra)
		}
	}
	if account.Platform == PlatformOpenAI && account.Extra[OpenAIIgnoreDefaultServiceTierDowngradeExtraKey] == true {
		if account.Type != AccountTypeAPIKey || (input.Extra == nil && previousTierEndpoint != account.GetCredential("base_url")) {
			delete(account.Extra, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)
		} else if err := validateOpenAITierEndpoint(account.Credentials); err != nil {
			if input.Extra != nil {
				return nil, err
			}
			delete(account.Extra, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)
		}
	}
	if input.Concurrency != nil {
		account.Concurrency = *input.Concurrency
	}
	if input.Priority != nil {
		account.Priority = *input.Priority
	}
	if input.RateMultiplier != nil {
		if upstreamBillingRateSyncEnabled(account) {
			return nil, ErrUpstreamBillingRateSyncConflict
		}
		account.RateMultiplier = input.RateMultiplier
		if account.Extra != nil {
			delete(account.Extra, UpstreamBillingRateSyncRebaselineExtraKey)
		}
	}
	if input.LoadFactor != nil {
		account.LoadFactor = normalizedLoadFactor
	} else {
		account.LoadFactor = sanitizeLegacySelfOperatedLoadFactor(account.LoadFactor)
	}
	if input.Status != nil {
		st, stErr := normalizeSelfOperatedStatus(*input.Status)
		if stErr != nil {
			return nil, stErr
		}
		if shouldClearAccountErrorMessageOnStatusChange(account.Status, st) {
			account.ErrorMessage = ""
		}
		account.Status = st
	}
	if input.Schedulable != nil {
		account.Schedulable = *input.Schedulable
	}
	if input.ExpiresAt != nil {
		if *input.ExpiresAt <= 0 {
			account.ExpiresAt = nil
		} else {
			t := time.Unix(*input.ExpiresAt, 0).UTC()
			account.ExpiresAt = &t
		}
	}
	if input.AutoPauseOnExpired != nil {
		account.AutoPauseOnExpired = *input.AutoPauseOnExpired
	}

	var nextGroupIDs []int64
	if input.GroupIDs != nil {
		seen := make(map[int64]struct{}, len(*input.GroupIDs))
		for _, gid := range *input.GroupIDs {
			if gid <= 0 {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if _, ok := seen[gid]; ok {
				continue
			}
			seen[gid] = struct{}{}
			grp, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, gid)
			if gErr != nil {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if !strings.EqualFold(strings.TrimSpace(grp.Platform), strings.TrimSpace(account.Platform)) {
				return nil, infraerrors.BadRequest("SELF_OPERATED_PLATFORM_MISMATCH", "bound self-operated group platform must match account platform")
			}
			nextGroupIDs = append(nextGroupIDs, gid)
		}
	}

	subID := subsite.ID
	account.SubsiteID = &subID
	persistUpdate := func(runCtx context.Context) error {
		if !input.ClearProxy && input.ProxyID != nil {
			validID, pErr := s.validateOwnedActiveSubsiteProxyID(runCtx, subsite.ID, *input.ProxyID)
			if pErr != nil {
				return pErr
			}
			account.ProxyID = validID
			account.Proxy = nil
		}
		if updater, ok := s.accountRepo.(AccountBillingSettingsRepository); ok && updater != nil {
			return updater.UpdateWithAccountBillingSettings(
				runCtx,
				account,
				requestedProbeEnabledUpdate,
				requestedRateSyncEnabledUpdate,
				input.RateMultiplier,
			)
		}
		return s.accountRepo.Update(runCtx, account)
	}
	if !input.ClearProxy && input.ProxyID != nil {
		if err := s.withSubsiteProxyTx(ctx, subsite.ID, persistUpdate); err != nil {
			return nil, err
		}
	} else if err := persistUpdate(ctx); err != nil {
		return nil, err
	}
	if input.GroupIDs != nil {
		if err := s.accountRepo.BindGroups(ctx, account.ID, nextGroupIDs); err != nil {
			return nil, err
		}
	}
	evaluateAndApplyAccountUpstreamRateGuard(ctx, s.accountRepo, s.groupRepo, account.ID, timezone.Now())
	reconcileAccountUpstreamBalancePauseOnConfigChange(ctx, s.accountRepo, account.ID)
	if !account.IsCircuitBreakerEnabled() && account.TempUnschedulableUntil != nil && isAutoCircuitBreakerTempUnschedReason(account.TempUnschedulableReason) {
		if clearErr := s.accountRepo.ClearTempUnschedulable(ctx, account.ID); clearErr != nil {
			slog.Warn("subsite_account_circuit_breaker_disable_clear_temp_unsched_failed", "account_id", account.ID, "error", clearErr)
		}
	}
	if !equalBillingMultiplier(previousRate, account.BillingRateMultiplier()) {
		effectiveGroupIDs := prevGroupIDs
		if input.GroupIDs != nil {
			effectiveGroupIDs = nextGroupIDs
		}
		ReconcileAutoPriorityGroupsForRateChangedAccounts(
			ctx,
			s.accountRepo,
			s.groupRepo,
			[]autoPriorityRateChangeTarget{autoPriorityTargetFromAccount(account, effectiveGroupIDs...)},
			"subsite_account_update",
			s.notifySelfOperatedGroupChanged,
		)
	}
	if s.upstreamBillingProbeSvc != nil {
		skipAutoProbe := input.SkipAutoProbe != nil && *input.SkipAutoProbe
		shouldAutoProbe := !skipAutoProbe && ShouldAutoProbeAccountAfterUpdate(account) && (probeIdentityChanged || originsChanged ||
			(!previousRateSyncEnabled && upstreamBillingRateSyncEnabled(account)) ||
			(!previousProbeEnabled && upstreamBillingProbeEnabled(account)))
		if shouldAutoProbe {
			s.upstreamBillingProbeSvc.ScheduleAccountProbeAsync(account.ID)
		} else {
			s.upstreamBillingProbeSvc.InvalidateAccountCache(account.ID)
		}
	}
	extraGroups := append(prevGroupIDs, nextGroupIDs...)
	s.notifySelfOperatedAccountChanged(ctx, account, extraGroups...)
	return s.getOwnedSelfOperatedAccount(ctx, subsite.ID, account.ID)
}

func (s *SubsiteConsoleService) ToggleOwnerSelfOperatedAccountStatus(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
	status *string,
	schedulable *bool,
) (*Account, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if status == nil && schedulable == nil {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "status or schedulable must be provided")
	}
	account, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return nil, err
	}
	if status != nil {
		st, stErr := normalizeSelfOperatedStatus(*status)
		if stErr != nil {
			return nil, stErr
		}
		if shouldClearAccountErrorMessageOnStatusChange(account.Status, st) {
			account.ErrorMessage = ""
		}
		account.Status = st
	}
	if schedulable != nil {
		account.Schedulable = *schedulable
	}
	subID := subsite.ID
	account.SubsiteID = &subID
	account.LoadFactor = sanitizeLegacySelfOperatedLoadFactor(account.LoadFactor)
	if err := s.accountRepo.Update(ctx, account); err != nil {
		return nil, err
	}
	s.notifySelfOperatedAccountChanged(ctx, account, account.GroupIDs...)
	return account, nil
}

func (s *SubsiteConsoleService) DeleteOwnerSelfOperatedAccount(ctx context.Context, subsite *Subsite, accountID int64) error {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	account, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return err
	}
	if err := s.accountRepo.Delete(ctx, account.ID); err != nil {
		return err
	}
	s.notifySelfOperatedAccountChanged(ctx, account, account.GroupIDs...)
	return nil
}

type subsiteGroupDuplicateOperationFinder interface {
	FindByDuplicateOperationID(ctx context.Context, operationID string) (*Group, error)
}

func duplicateSubsiteAccountOperationID(subsiteID, sourceID int64, operationKey string) string {
	operationKey = strings.TrimSpace(operationKey)
	if operationKey == "" || subsiteID <= 0 || sourceID <= 0 {
		return ""
	}
	payload := "subsite.self_operated_accounts.duplicate\x00" +
		strconv.FormatInt(subsiteID, 10) + "\x00" +
		strconv.FormatInt(sourceID, 10) + "\x00" +
		operationKey
	digest := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%x", digest)
}

func duplicateSubsiteGroupOperationID(subsiteID, sourceID int64, operationKey string) string {
	operationKey = strings.TrimSpace(operationKey)
	if operationKey == "" || subsiteID <= 0 || sourceID <= 0 {
		return ""
	}
	payload := "subsite.self_operated_groups.duplicate\x00" +
		strconv.FormatInt(subsiteID, 10) + "\x00" +
		strconv.FormatInt(sourceID, 10) + "\x00" +
		operationKey
	digest := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%x", digest)
}

func (s *SubsiteConsoleService) findDuplicateSelfOperatedAccountByOperationID(ctx context.Context, subsiteID int64, operationID string) (*Account, error) {
	if operationID == "" || s.accountRepo == nil || subsiteID <= 0 {
		return nil, nil
	}
	accounts, err := s.accountRepo.FindByExtraField(ctx, duplicateAccountOperationIDExtraKey, operationID)
	if err != nil {
		return nil, fmt.Errorf("find duplicate self-operated account operation: %w", err)
	}
	for i := range accounts {
		if accounts[i].SubsiteID != nil && *accounts[i].SubsiteID == subsiteID {
			return s.getOwnedSelfOperatedAccount(ctx, subsiteID, accounts[i].ID)
		}
	}
	return nil, nil
}

func (s *SubsiteConsoleService) findDuplicateSelfOperatedGroupByOperationID(ctx context.Context, subsiteID int64, operationID string) (*Group, error) {
	if operationID == "" || s.groupRepo == nil || subsiteID <= 0 {
		return nil, nil
	}
	finder, ok := s.groupRepo.(subsiteGroupDuplicateOperationFinder)
	if !ok {
		return nil, nil
	}
	grp, err := finder.FindByDuplicateOperationID(ctx, operationID)
	if err != nil {
		return nil, fmt.Errorf("find duplicate self-operated group operation: %w", err)
	}
	if grp == nil || grp.SubsiteID == nil || *grp.SubsiteID != subsiteID {
		return nil, nil
	}
	return s.getOwnedSelfOperatedGroup(ctx, subsiteID, grp.ID)
}

func (s *SubsiteConsoleService) RecoverDuplicateOwnerSelfOperatedAccount(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
	operationKey string,
) (*Account, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normalizedKey, err := NormalizeIdempotencyKey(operationKey)
	if err != nil {
		return nil, err
	}
	if _, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID); err != nil {
		return nil, err
	}
	operationID := duplicateSubsiteAccountOperationID(subsite.ID, accountID, normalizedKey)
	return s.findDuplicateSelfOperatedAccountByOperationID(ctx, subsite.ID, operationID)
}

func (s *SubsiteConsoleService) DuplicateOwnerSelfOperatedAccount(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, accountID int64,
	customName, operationKey string,
) (*Account, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normalizedKey, err := NormalizeIdempotencyKey(operationKey)
	if err != nil {
		return nil, err
	}
	source, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return nil, err
	}
	operationID := duplicateSubsiteAccountOperationID(subsite.ID, accountID, normalizedKey)
	if operationID != "" {
		existing, recErr := s.findDuplicateSelfOperatedAccountByOperationID(ctx, subsite.ID, operationID)
		if recErr != nil {
			return nil, recErr
		}
		if existing != nil {
			return existing, nil
		}
	}
	if source.IsCredentialShadow() {
		return nil, infraerrors.BadRequest(
			"ACCOUNT_DUPLICATE_SHADOW_UNSUPPORTED",
			"linked credential shadow accounts cannot be duplicated; duplicate the parent account instead",
		)
	}
	if !canDuplicateAccountType(source.Type) {
		return nil, infraerrors.BadRequest(
			"ACCOUNT_DUPLICATE_CREDENTIAL_TYPE_UNSUPPORTED",
			"accounts with rotating or unsupported credential types cannot be duplicated",
		)
	}
	credentials, err := cloneAccountJSONMap(source.Credentials)
	if err != nil {
		return nil, fmt.Errorf("clone account credentials: %w", err)
	}
	extra, err := duplicateAccountExtra(source.Extra)
	if err != nil {
		return nil, fmt.Errorf("clone account extra configuration: %w", err)
	}
	stripSelfOperatedAdminOnlyExtraKeys(extra)
	if extra != nil && !subsiteHasActiveCustomSMTP(ctx, s.subsiteSecurityReader(), subsite.ID) {
		if alertMap, ok := extra[UpstreamBalanceAlertExtraKey].(map[string]any); ok {
			delete(alertMap, "custom_emails")
		}
	}
	if operationID != "" {
		if extra == nil {
			extra = make(map[string]any, 1)
		}
		extra[duplicateAccountOperationIDExtraKey] = operationID
	}
	extra, err = normalizeOpenAILongContextBillingExtra(source.Platform, extra)
	if err != nil {
		return nil, err
	}
	extra, err = normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(source.Platform, source.Type, extra)
	if err != nil {
		return nil, err
	}
	if source.Platform == PlatformOpenAI && extra[OpenAIIgnoreDefaultServiceTierDowngradeExtraKey] == true {
		if source.Type != AccountTypeAPIKey || validateOpenAITierEndpoint(credentials) != nil {
			delete(extra, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)
		}
	}
	if err := NormalizeHeaderOverrideCredentials(credentials); err != nil {
		return nil, err
	}
	if err := ValidateHeaderOverrideVariableUsage(source.Type, credentials); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(customName)
	if name == "" {
		name = duplicateAccountName(source.Name)
	} else if utf8.RuneCountInString(name) > 100 {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_NAME", "account name must be 1..100 characters")
	}

	rawGroups, rawGroupIDs := duplicateAccountGroups(source)
	ownedGroups := make([]AccountGroup, 0, len(rawGroups))
	ownedGroupIDs := make([]int64, 0, len(rawGroupIDs))
	seen := make(map[int64]struct{}, len(rawGroups))
	for _, ag := range rawGroups {
		if ag.GroupID <= 0 {
			continue
		}
		if _, dup := seen[ag.GroupID]; dup {
			continue
		}
		if _, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, ag.GroupID); gErr != nil {
			continue
		}
		seen[ag.GroupID] = struct{}{}
		ownedGroups = append(ownedGroups, AccountGroup{GroupID: ag.GroupID, Priority: ag.Priority})
		ownedGroupIDs = append(ownedGroupIDs, ag.GroupID)
	}

	var dupProxyID *int64
	if source.ProxyID != nil {
		if validID, pErr := s.validateOwnedActiveSubsiteProxyID(ctx, subsite.ID, *source.ProxyID); pErr == nil {
			dupProxyID = validID
		}
	}

	subID := subsite.ID
	var createdBy *int64
	if actorUserID > 0 {
		createdBy = &actorUserID
	}
	duplicate := &Account{
		Name:               name,
		Notes:              cloneAccountValuePointer(source.Notes),
		Platform:           source.Platform,
		Type:               source.Type,
		Credentials:        credentials,
		Extra:              extra,
		ProxyID:            dupProxyID,
		Concurrency:        source.Concurrency,
		Priority:           source.Priority,
		RateMultiplier:     cloneAccountValuePointer(source.RateMultiplier),
		LoadFactor:         sanitizeLegacySelfOperatedLoadFactor(source.LoadFactor),
		Status:             StatusActive,
		Schedulable:        false,
		ExpiresAt:          cloneAccountValuePointer(source.ExpiresAt),
		AutoPauseOnExpired: source.AutoPauseOnExpired,
		SubsiteID:          &subID,
		CreatedBy:          createdBy,
	}

	persistDuplicate := func(runCtx context.Context) error {
		if source.ProxyID != nil {
			if validID, pErr := s.validateOwnedActiveSubsiteProxyID(runCtx, subsite.ID, *source.ProxyID); pErr == nil {
				duplicate.ProxyID = validID
			} else {
				duplicate.ProxyID = nil
			}
		}
		if dupRepo, ok := s.accountRepo.(AccountDuplicateRepository); ok {
			if err := dupRepo.CreateWithAccountGroups(runCtx, duplicate, ownedGroups); err != nil {
				return fmt.Errorf("create duplicate self-operated account: %w", err)
			}
			return nil
		}
		if len(ownedGroupIDs) > 0 {
			return ErrServiceUnavailable
		}
		return s.accountRepo.Create(runCtx, duplicate)
	}
	if source.ProxyID != nil {
		if err := s.withSubsiteProxyTx(ctx, subsite.ID, persistDuplicate); err != nil {
			return nil, err
		}
	} else if err := persistDuplicate(ctx); err != nil {
		return nil, err
	}
	duplicate.AccountGroups = ownedGroups
	duplicate.GroupIDs = ownedGroupIDs
	s.notifySelfOperatedAccountChanged(ctx, duplicate, ownedGroupIDs...)
	return s.getOwnedSelfOperatedAccount(ctx, subsite.ID, duplicate.ID)
}

func (s *SubsiteConsoleService) BatchOwnerSelfOperatedAccounts(
	ctx context.Context,
	subsite *Subsite,
	rawIDs []int64,
	action string,
	schedulable *bool,
) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	switch act {
	case "enable", "disable", "clear_error", "delete":
	case "set_schedulable":
		if schedulable == nil {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "schedulable is required for set_schedulable")
		}
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be enable, disable, set_schedulable, clear_error, or delete")
	}

	var preloadedDeletedGroupIDs map[int64][]int64
	if act == "delete" && s.schedulerSnapshot != nil {
		preloadedDeletedGroupIDs = make(map[int64][]int64, len(ids))
		for _, aid := range ids {
			if acc, gErr := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, aid); gErr == nil && acc != nil {
				preloadedDeletedGroupIDs[aid] = append([]int64(nil), acc.GroupIDs...)
			}
		}
	}

	if batchRepo, ok := s.accountRepo.(SubsiteSelfOperatedBatchAccountRepository); ok {
		res, err := batchRepo.BatchUpdateForSubsite(ctx, subsite.ID, ids, act, schedulable)
		if err != nil {
			return nil, err
		}
		if s.schedulerSnapshot != nil {
			if act == "delete" {
				if len(res.SuccessIDs) > 0 {
					seenGroups := make(map[int64]struct{})
					groupIDs := make([]int64, 0)
					for _, aid := range res.SuccessIDs {
						for _, gid := range preloadedDeletedGroupIDs[aid] {
							if gid > 0 {
								if _, dup := seenGroups[gid]; !dup {
									seenGroups[gid] = struct{}{}
									groupIDs = append(groupIDs, gid)
								}
							}
						}
					}
					s.notifySelfOperatedAccountChanged(ctx, nil, groupIDs...)
				}
			} else {
				for _, aid := range res.SuccessIDs {
					if acc, gErr := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, aid); gErr == nil && acc != nil {
						s.notifySelfOperatedAccountChanged(ctx, acc, acc.GroupIDs...)
					}
				}
			}
		}
		return res, nil
	}

	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, aid := range ids {
		acc, gErr := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, aid)
		if gErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, aid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: "account not found"})
			continue
		}
		var opErr error
		if act != "delete" {
			acc.LoadFactor = sanitizeLegacySelfOperatedLoadFactor(acc.LoadFactor)
		}
		switch act {
		case "enable":
			acc.Status = StatusActive
			acc.ErrorMessage = ""
			opErr = s.accountRepo.Update(ctx, acc)
		case "disable":
			if shouldClearAccountErrorMessageOnStatusChange(acc.Status, StatusDisabled) {
				acc.ErrorMessage = ""
			}
			acc.Status = StatusDisabled
			opErr = s.accountRepo.Update(ctx, acc)
		case "set_schedulable":
			acc.Schedulable = *schedulable
			opErr = s.accountRepo.Update(ctx, acc)
		case "clear_error":
			acc.Status = StatusActive
			acc.ErrorMessage = ""
			acc.Schedulable = true
			opErr = s.accountRepo.Update(ctx, acc)
		case "delete":
			opErr = s.accountRepo.Delete(ctx, acc.ID)
		}
		if opErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, aid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: opErr.Error()})
			continue
		}
		if act == "delete" {
			s.notifySelfOperatedAccountChanged(ctx, nil, acc.GroupIDs...)
		} else {
			s.notifySelfOperatedAccountChanged(ctx, acc, acc.GroupIDs...)
		}
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, aid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: true})
	}
	return res, nil
}

// BatchUpdateOwnerSelfOperatedAccounts applies strictly allowlisted fields
// (rate_multiplier, concurrency, priority, group_ids, schedulable) to owned
// self-operated accounts in bounded batches while preserving tenant/platform boundaries.
func (s *SubsiteConsoleService) BatchUpdateOwnerSelfOperatedAccounts(
	ctx context.Context,
	subsite *Subsite,
	rawIDs []int64,
	fields SubsiteSelfOperatedAccountBatchUpdateFields,
) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	if fields.RateMultiplier == nil && fields.Concurrency == nil && fields.Priority == nil &&
		fields.GroupIDs == nil && fields.Schedulable == nil &&
		fields.ProxyID == nil && !fields.ClearProxy &&
		fields.ProbeEnabled == nil && fields.RateSyncEnabled == nil &&
		fields.ProbeIntervalMinutes == nil && fields.ProbeBalanceIntervalMinutes == nil {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "at least one batch_update field is required")
	}
	if fields.ProbeIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeIntervalMinutes(*fields.ProbeIntervalMinutes); err != nil {
			return nil, err
		}
	}
	if fields.ProbeBalanceIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeBalanceIntervalMinutes(*fields.ProbeBalanceIntervalMinutes); err != nil {
			return nil, err
		}
	}
	effectiveProbeEnabled := fields.ProbeEnabled
	effectiveRateSyncEnabled := fields.RateSyncEnabled
	if effectiveRateSyncEnabled != nil && *effectiveRateSyncEnabled {
		if effectiveProbeEnabled != nil && !*effectiveProbeEnabled {
			return nil, infraerrors.BadRequest(
				"UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE",
				"upstream billing rate sync requires upstream billing probe",
			)
		}
		if fields.RateMultiplier != nil {
			return nil, ErrUpstreamBillingRateSyncConflict
		}
		enabled := true
		effectiveProbeEnabled = &enabled
	}
	if effectiveProbeEnabled != nil && !*effectiveProbeEnabled {
		disabled := false
		effectiveRateSyncEnabled = &disabled
	}
	var validatedProxyID *int64
	if !fields.ClearProxy && fields.ProxyID != nil {
		validatedProxyID, err = s.validateOwnedActiveSubsiteProxyID(ctx, subsite.ID, *fields.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	if fields.RateMultiplier != nil && (math.IsNaN(*fields.RateMultiplier) || math.IsInf(*fields.RateMultiplier, 0) ||
		*fields.RateMultiplier < 0 || *fields.RateMultiplier > subsiteMaxDBRateMultiplier) {
		return nil, infraerrors.BadRequest("INVALID_RATE_MULTIPLIER", "rate_multiplier must be between 0 and 999999")
	}
	if fields.Concurrency != nil || fields.Priority != nil {
		if err := ValidateAccountSchedulingFields(fields.Concurrency, fields.Priority); err != nil {
			return nil, err
		}
	}

	var validatedGroupIDs []int64
	var groupPlatforms map[int64]string
	if fields.GroupIDs != nil {
		validatedGroupIDs = make([]int64, 0, len(*fields.GroupIDs))
		groupPlatforms = make(map[int64]string, len(*fields.GroupIDs))
		seen := make(map[int64]struct{}, len(*fields.GroupIDs))
		var expectedPlatform string
		for _, gid := range *fields.GroupIDs {
			if gid <= 0 {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if _, dup := seen[gid]; dup {
				continue
			}
			seen[gid] = struct{}{}
			grp, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, gid)
			if gErr != nil {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			plat := strings.TrimSpace(grp.Platform)
			if expectedPlatform == "" {
				expectedPlatform = plat
			} else if !strings.EqualFold(expectedPlatform, plat) {
				return nil, infraerrors.BadRequest("SELF_OPERATED_PLATFORM_MISMATCH", "bound self-operated groups must share the same platform")
			}
			validatedGroupIDs = append(validatedGroupIDs, gid)
			groupPlatforms[gid] = plat
		}
	}

	hasScalarUpdate := fields.RateMultiplier != nil ||
		fields.Concurrency != nil ||
		fields.Priority != nil ||
		fields.Schedulable != nil ||
		fields.ProxyID != nil ||
		fields.ClearProxy ||
		effectiveProbeEnabled != nil ||
		effectiveRateSyncEnabled != nil ||
		fields.ProbeIntervalMinutes != nil ||
		fields.ProbeBalanceIntervalMinutes != nil

	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	subID := subsite.ID
	var rateChangedTargets []autoPriorityRateChangeTarget
	for _, aid := range ids {
		acc, gErr := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, aid)
		if gErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, aid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: "account not found"})
			continue
		}
		if (effectiveProbeEnabled != nil && *effectiveProbeEnabled) ||
			(effectiveRateSyncEnabled != nil && *effectiveRateSyncEnabled) ||
			(fields.ProbeIntervalMinutes != nil && *fields.ProbeIntervalMinutes > 0) ||
			(fields.ProbeBalanceIntervalMinutes != nil && *fields.ProbeBalanceIntervalMinutes > 0) {
			if !isUpstreamBillingProbeAccount(acc) {
				res.FailedCount++
				res.FailedIDs = append(res.FailedIDs, aid)
				res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: ErrUpstreamBillingProbeAccountInvalid.Message})
				continue
			}
		}
		willHaveRateSync := upstreamBillingRateSyncEnabled(acc)
		if effectiveRateSyncEnabled != nil {
			willHaveRateSync = *effectiveRateSyncEnabled
		}
		if fields.RateMultiplier != nil && willHaveRateSync {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, aid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: "rate_multiplier is locked by upstream billing rate sync"})
			continue
		}
		if fields.GroupIDs != nil {
			platformMismatch := false
			for _, gid := range validatedGroupIDs {
				if !strings.EqualFold(groupPlatforms[gid], strings.TrimSpace(acc.Platform)) {
					platformMismatch = true
					break
				}
			}
			if platformMismatch {
				res.FailedCount++
				res.FailedIDs = append(res.FailedIDs, aid)
				res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: "bound self-operated group platform must match account platform"})
				continue
			}
		}

		prevGroupIDs := append([]int64(nil), acc.GroupIDs...)
		prevRate := acc.BillingRateMultiplier()
		if fields.GroupIDs != nil {
			if err := s.accountRepo.BindGroups(ctx, acc.ID, validatedGroupIDs); err != nil {
				res.FailedCount++
				res.FailedIDs = append(res.FailedIDs, aid)
				res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: err.Error()})
				continue
			}
			acc.GroupIDs = append([]int64(nil), validatedGroupIDs...)
		}
		if hasScalarUpdate {
			if fields.RateMultiplier != nil {
				rm := *fields.RateMultiplier
				acc.RateMultiplier = &rm
				if acc.Extra != nil {
					delete(acc.Extra, UpstreamBillingRateSyncRebaselineExtraKey)
				}
			}
			if fields.Concurrency != nil {
				acc.Concurrency = *fields.Concurrency
			}
			if fields.Priority != nil {
				acc.Priority = *fields.Priority
			}
			if fields.Schedulable != nil {
				acc.Schedulable = *fields.Schedulable
			}
			if fields.ClearProxy {
				acc.ProxyID = nil
				acc.Proxy = nil
			} else if validatedProxyID != nil {
				pid := *validatedProxyID
				acc.ProxyID = &pid
				acc.Proxy = nil
			}
			if effectiveProbeEnabled != nil || effectiveRateSyncEnabled != nil ||
				fields.ProbeIntervalMinutes != nil || fields.ProbeBalanceIntervalMinutes != nil {
				if acc.Extra == nil {
					acc.Extra = make(map[string]any)
				}
				if effectiveProbeEnabled != nil {
					acc.Extra[UpstreamBillingProbeEnabledExtraKey] = *effectiveProbeEnabled
					if !*effectiveProbeEnabled {
						delete(acc.Extra, UpstreamBalanceAlertStateExtraKey)
						delete(acc.Extra, UpstreamBillingRateSyncRebaselineExtraKey)
					}
				}
				if effectiveRateSyncEnabled != nil {
					acc.Extra[UpstreamBillingRateSyncEnabledExtraKey] = *effectiveRateSyncEnabled
					if !*effectiveRateSyncEnabled {
						delete(acc.Extra, UpstreamBillingRateSyncRebaselineExtraKey)
					}
				}
				if fields.ProbeIntervalMinutes != nil {
					if *fields.ProbeIntervalMinutes == 0 {
						delete(acc.Extra, UpstreamBillingProbeIntervalMinutesExtraKey)
					} else {
						acc.Extra[UpstreamBillingProbeIntervalMinutesExtraKey] = *fields.ProbeIntervalMinutes
					}
				}
				if fields.ProbeBalanceIntervalMinutes != nil {
					if *fields.ProbeBalanceIntervalMinutes == 0 {
						delete(acc.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
					} else {
						acc.Extra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] = *fields.ProbeBalanceIntervalMinutes
					}
				}
			}
			acc.SubsiteID = &subID
			acc.LoadFactor = sanitizeLegacySelfOperatedLoadFactor(acc.LoadFactor)

			var updateErr error
			persistBatchScalar := func(runCtx context.Context) error {
				if !fields.ClearProxy && validatedProxyID != nil {
					validID, pErr := s.validateOwnedActiveSubsiteProxyID(runCtx, subsite.ID, *validatedProxyID)
					if pErr != nil {
						return pErr
					}
					pid := *validID
					acc.ProxyID = &pid
					acc.Proxy = nil
				}
				if updater, ok := s.accountRepo.(AccountBillingSettingsRepository); ok && updater != nil {
					return updater.UpdateWithAccountBillingSettings(runCtx, acc, effectiveProbeEnabled, effectiveRateSyncEnabled, fields.RateMultiplier)
				}
				return s.accountRepo.Update(runCtx, acc)
			}
			if !fields.ClearProxy && validatedProxyID != nil {
				updateErr = s.withSubsiteProxyTx(ctx, subsite.ID, persistBatchScalar)
			} else {
				updateErr = persistBatchScalar(ctx)
			}
			if updateErr != nil {
				if fields.GroupIDs != nil {
					if rbErr := s.accountRepo.BindGroups(ctx, acc.ID, prevGroupIDs); rbErr != nil {
						slog.Warn("failed to rollback group bindings after batch account update error",
							"subsite_id", subsite.ID, "account_id", acc.ID, "error", rbErr)
					} else {
						acc.GroupIDs = prevGroupIDs
					}
					rollbackAffected := make([]int64, 0, len(prevGroupIDs)+len(validatedGroupIDs))
					rollbackAffected = append(rollbackAffected, prevGroupIDs...)
					rollbackAffected = append(rollbackAffected, validatedGroupIDs...)
					s.notifySelfOperatedAccountChanged(ctx, acc, rollbackAffected...)
				}
				res.FailedCount++
				res.FailedIDs = append(res.FailedIDs, aid)
				res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: false, Error: updateErr.Error()})
				continue
			}
		}
		if effectiveProbeEnabled != nil && !*effectiveProbeEnabled {
			reconcileAccountUpstreamBalancePauseOnConfigChange(ctx, s.accountRepo, acc.ID)
		}
		if fields.RateMultiplier != nil || fields.GroupIDs != nil {
			evaluateAndApplyAccountUpstreamRateGuard(ctx, s.accountRepo, s.groupRepo, acc.ID, timezone.Now())
		}
		if s.upstreamBillingProbeSvc != nil && (effectiveProbeEnabled != nil || effectiveRateSyncEnabled != nil || fields.RateMultiplier != nil) {
			s.upstreamBillingProbeSvc.InvalidateAccountCache(acc.ID)
		}
		affectedGroups := make([]int64, 0, len(prevGroupIDs)+len(acc.GroupIDs))
		affectedGroups = append(affectedGroups, prevGroupIDs...)
		affectedGroups = append(affectedGroups, acc.GroupIDs...)
		s.notifySelfOperatedAccountChanged(ctx, acc, affectedGroups...)
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, aid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: aid, Success: true})
		if fields.RateMultiplier != nil && !equalBillingMultiplier(prevRate, acc.BillingRateMultiplier()) {
			rateChangedTargets = append(rateChangedTargets, autoPriorityTargetFromAccount(acc))
		}
	}
	if len(rateChangedTargets) > 0 {
		ReconcileAutoPriorityGroupsForRateChangedAccounts(
			ctx,
			s.accountRepo,
			s.groupRepo,
			rateChangedTargets,
			"subsite_account_batch_update",
			s.notifySelfOperatedGroupChanged,
		)
	}
	return res, nil
}

// SubsiteSelfOperatedGroupConcurrency holds live in-flight request count and
// total schedulable concurrency capacity for one subsite self-operated group.
type SubsiteSelfOperatedGroupConcurrency struct {
	CurrentConcurrency int
	MaxConcurrency     int
}

// LoadOwnerSelfOperatedGroupsConcurrency fetches live in-flight concurrency
// counts for verified subsite-owned self-operated groups using Redis counters
// via concurrencySvc.GetAccountsLoadBatch (zero DB hot-path usage_logs scans).
// Returns (nil, false) on missing dependency or transient error so callers
// degrade gracefully.
func (s *SubsiteConsoleService) LoadOwnerSelfOperatedGroupsConcurrency(
	ctx context.Context,
	subsite *Subsite,
	groups []Group,
) (map[int64]SubsiteSelfOperatedGroupConcurrency, bool) {
	if s == nil || s.concurrencySvc == nil || s.accountRepo == nil || subsite == nil || subsite.ID <= 0 || len(groups) == 0 {
		return nil, false
	}
	groupIDs := make([]int64, 0, len(groups))
	seenGroups := make(map[int64]struct{}, len(groups))
	for i := range groups {
		g := &groups[i]
		if g.ID <= 0 || g.SubsiteID == nil || *g.SubsiteID != subsite.ID {
			continue
		}
		if _, dup := seenGroups[g.ID]; dup {
			continue
		}
		seenGroups[g.ID] = struct{}{}
		groupIDs = append(groupIDs, g.ID)
	}
	if len(groupIDs) == 0 {
		return nil, false
	}

	var rows []GroupAccountCapacityRow
	if lister, ok := s.accountRepo.(groupCapacityAccountLister); ok && lister != nil {
		var err error
		rows, err = lister.ListSchedulableCapacityByGroupIDs(ctx, groupIDs)
		if err != nil {
			slog.Warn("subsite_self_operated_groups_capacity_rows_failed", "subsite_id", subsite.ID, "error", err)
			return nil, false
		}
	} else {
		for _, gid := range groupIDs {
			accounts, err := s.accountRepo.ListSchedulableByGroupID(ctx, gid)
			if err != nil {
				slog.Warn("subsite_self_operated_groups_schedulable_failed", "subsite_id", subsite.ID, "group_id", gid, "error", err)
				return nil, false
			}
			for i := range accounts {
				if accounts[i].SubsiteID == nil || *accounts[i].SubsiteID != subsite.ID {
					continue
				}
				rows = append(rows, GroupAccountCapacityRow{
					GroupID:     gid,
					AccountID:   accounts[i].ID,
					Concurrency: accounts[i].Concurrency,
				})
			}
		}
	}

	out := make(map[int64]SubsiteSelfOperatedGroupConcurrency, len(groupIDs))
	for _, gid := range groupIDs {
		out[gid] = SubsiteSelfOperatedGroupConcurrency{}
	}
	if len(rows) == 0 {
		return out, true
	}

	type groupAccountKey struct {
		groupID   int64
		accountID int64
	}
	seenPair := make(map[groupAccountKey]struct{}, len(rows))
	loadReqByAccount := make(map[int64]AccountWithConcurrency, len(rows))
	dedupRows := make([]GroupAccountCapacityRow, 0, len(rows))
	for _, row := range rows {
		if row.AccountID <= 0 {
			continue
		}
		if _, ok := seenGroups[row.GroupID]; !ok {
			continue
		}
		pair := groupAccountKey{groupID: row.GroupID, accountID: row.AccountID}
		if _, dup := seenPair[pair]; dup {
			continue
		}
		seenPair[pair] = struct{}{}
		dedupRows = append(dedupRows, row)
		if _, exists := loadReqByAccount[row.AccountID]; !exists {
			maxConc := row.Concurrency
			if maxConc <= 0 {
				maxConc = 1
			}
			loadReqByAccount[row.AccountID] = AccountWithConcurrency{
				ID:             row.AccountID,
				MaxConcurrency: maxConc,
			}
		}
	}
	if len(loadReqByAccount) == 0 {
		return out, true
	}

	loadReq := make([]AccountWithConcurrency, 0, len(loadReqByAccount))
	for _, item := range loadReqByAccount {
		loadReq = append(loadReq, item)
	}
	loadMap, err := s.concurrencySvc.GetAccountsLoadBatch(ctx, loadReq)
	if err != nil {
		slog.Warn("subsite_self_operated_groups_load_batch_failed", "subsite_id", subsite.ID, "error", err)
		return nil, false
	}

	for _, row := range dedupRows {
		stat := out[row.GroupID]
		if row.Concurrency > 0 {
			stat.MaxConcurrency += row.Concurrency
		}
		if info := loadMap[row.AccountID]; info != nil && info.CurrentConcurrency > 0 {
			stat.CurrentConcurrency += info.CurrentConcurrency
		}
		out[row.GroupID] = stat
	}
	return out, true
}

func (s *SubsiteConsoleService) loadOwnerSelfOperatedGroupAccountsForAutoPriority(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
) (*Group, []Account, error) {
	if s == nil || s.groupRepo == nil || s.accountRepo == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	grp, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, nil, err
	}
	collected, err := loadSubsiteGroupAccountsForAutoPriorityFromRepo(ctx, s.accountRepo, subsite.ID, grp.ID)
	if err != nil {
		return nil, nil, err
	}
	return grp, collected, nil
}

// PreviewOwnerSelfOperatedGroupAutoPriorityByRate computes the deterministic
// 1..N priority plan for a subsite-owned self-operated group sorted by
// effective account rate multiplier ascending.
func (s *SubsiteConsoleService) PreviewOwnerSelfOperatedGroupAutoPriorityByRate(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
) (*GroupAutoPriorityResult, error) {
	grp, accounts, err := s.loadOwnerSelfOperatedGroupAccountsForAutoPriority(ctx, subsite, groupID)
	if err != nil {
		return nil, err
	}
	plan := PlanGroupAccountPrioritiesByRate(grp.ID, grp.Name, accounts)
	plan.AutoPriorityByRateEnabled = grp.AutoPriorityByRateEnabled
	return plan, nil
}

// AutoConfigureOwnerSelfOperatedGroupPriorityByRate atomically sets
// deterministic 1..N priorities (lowest effective rate multiplier = highest
// priority 1) for all self-operated accounts bound to a verified subsite-owned
// group and syncs scheduler_outbox + snapshots.
func (s *SubsiteConsoleService) AutoConfigureOwnerSelfOperatedGroupPriorityByRate(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
) (*GroupAutoPriorityResult, error) {
	if s == nil || s.groupRepo == nil || s.accountRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	grp, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, err
	}
	subID := subsite.ID
	plan, err := func() (*GroupAutoPriorityResult, error) {
		unlock := lockGroupAutoPriority(grp.ID)
		defer unlock()

		accounts, loadErr := loadSubsiteGroupAccountsForAutoPriorityFromRepo(ctx, s.accountRepo, subID, grp.ID)
		if loadErr != nil {
			return nil, loadErr
		}
		return applyGroupAutoPriorityByRate(ctx, s.accountRepo, grp, accounts, &subID)
	}()
	if err != nil {
		return nil, err
	}
	if plan != nil && plan.UpdatedCount > 0 {
		s.notifySelfOperatedGroupChanged(ctx, grp.ID)
	}
	return plan, nil
}

// --- Owner Self-Operated Groups CRUD, Account Binding & Mode Switch ---

func (s *SubsiteConsoleService) ListOwnerSelfOperatedGroups(
	ctx context.Context,
	subsite *Subsite,
	params pagination.PaginationParams,
	platform, status, search string,
) ([]Group, *pagination.PaginationResult, error) {
	if s == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	scoped := s.scopedGroupRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	return scoped.ListBySubsiteID(ctx, subsite.ID, params, platform, status, search)
}

func (s *SubsiteConsoleService) GetOwnerSelfOperatedGroup(ctx context.Context, subsite *Subsite, groupID int64) (*Group, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	return s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
}

func (s *SubsiteConsoleService) CreateOwnerSelfOperatedGroup(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteSelfOperatedGroupCreateInput,
) (*Group, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	name, err := normalizeGroupName(input.Name)
	if err != nil {
		return nil, err
	}
	platform := strings.TrimSpace(input.Platform)
	if !isValidSelfOperatedPlatform(platform) {
		return nil, infraerrors.BadRequest("INVALID_PLATFORM", "unsupported self-operated group platform")
	}
	rateMult := input.RateMultiplier
	if rateMult == 0 {
		rateMult = 1.0
	}
	if math.IsNaN(rateMult) || math.IsInf(rateMult, 0) || rateMult <= 0 || rateMult > subsiteMaxDBRateMultiplier {
		return nil, ErrSubsiteRateOutOfBounds
	}
	imageRateMult := 1.0
	if input.ImageRateMultiplier != nil {
		ir := *input.ImageRateMultiplier
		if math.IsNaN(ir) || math.IsInf(ir, 0) || ir < 0 || ir > subsiteMaxDBRateMultiplier {
			return nil, ErrSubsiteRateOutOfBounds
		}
		imageRateMult = ir
	}
	allowImageGen := defaultAllowImageGenerationForPlatform(platform)
	if input.AllowImageGeneration != nil {
		allowImageGen = *input.AllowImageGeneration
	}
	allowBatchImageGen := input.AllowBatchImageGeneration && allowImageGen && platform == PlatformGemini
	fundingMode, err := normalizeSelfOperatedFundingMode(input.SelfOperatedFundingMode)
	if err != nil {
		return nil, err
	}
	if input.IsExclusive {
		return nil, infraerrors.BadRequest("SELF_OPERATED_EXCLUSIVE_NOT_SUPPORTED", "self-operated groups cannot be exclusive")
	}
	if err := validateGroupLimitValues(input.DailyLimitUSD, input.WeeklyLimitUSD, input.MonthlyLimitUSD); err != nil {
		return nil, err
	}
	imagePrice1K, err := validateAndNormalizeSubsiteMediaPrice("image_price_1k", input.ImagePrice1K)
	if err != nil {
		return nil, err
	}
	imagePrice2K, err := validateAndNormalizeSubsiteMediaPrice("image_price_2k", input.ImagePrice2K)
	if err != nil {
		return nil, err
	}
	imagePrice4K, err := validateAndNormalizeSubsiteMediaPrice("image_price_4k", input.ImagePrice4K)
	if err != nil {
		return nil, err
	}
	videoPrice480P, err := validateAndNormalizeSubsiteMediaPrice("video_price_480p", input.VideoPrice480P)
	if err != nil {
		return nil, err
	}
	videoPrice720P, err := validateAndNormalizeSubsiteMediaPrice("video_price_720p", input.VideoPrice720P)
	if err != nil {
		return nil, err
	}
	videoPrice1080P, err := validateAndNormalizeSubsiteMediaPrice("video_price_1080p", input.VideoPrice1080P)
	if err != nil {
		return nil, err
	}
	if err := validateSubsiteVideoModelPrices(input.VideoModelPrices); err != nil {
		return nil, err
	}
	videoModelPrices := NormalizeVideoModelPrices(input.VideoModelPrices)
	searchPricePer1k, err := validateAndNormalizeSubsiteSearchPrice(input.SearchPricePer1k)
	if err != nil {
		return nil, err
	}

	uniqueAccounts := make([]int64, 0, len(input.AccountIDs))
	if len(input.AccountIDs) > 0 {
		seen := make(map[int64]struct{}, len(input.AccountIDs))
		for _, aid := range input.AccountIDs {
			if aid <= 0 {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if _, ok := seen[aid]; ok {
				continue
			}
			seen[aid] = struct{}{}
			acc, aErr := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, aid)
			if aErr != nil {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if !strings.EqualFold(strings.TrimSpace(acc.Platform), strings.TrimSpace(input.Platform)) {
				return nil, infraerrors.BadRequest("SELF_OPERATED_PLATFORM_MISMATCH", "bound self-operated account platform must match group platform")
			}
			uniqueAccounts = append(uniqueAccounts, aid)
		}
	}

	subID := subsite.ID
	longContextPricingEnabled := false
	if input.LongContextPricingEnabled != nil {
		longContextPricingEnabled = *input.LongContextPricingEnabled
	}
	sortOrder := 0
	if input.SortOrder != nil {
		if err := validateSubsiteGroupSortOrder(*input.SortOrder); err != nil {
			return nil, err
		}
		sortOrder = *input.SortOrder
	}
	ccsPreferredModel, err := NormalizeCCSPreferredModel(input.CCSPreferredModel)
	if err != nil {
		return nil, err
	}
	group := &Group{
		Name:                           name,
		Description:                    SanitizeSubsitePlainText(input.Description, 500),
		Platform:                       platform,
		RateMultiplier:                 rateMult,
		IsExclusive:                    false,
		Status:                         StatusActive,
		SubscriptionType:               SubscriptionTypeStandard,
		DailyResetMode:                 "calendar",
		DailyLimitUSD:                  input.DailyLimitUSD,
		WeeklyLimitUSD:                 input.WeeklyLimitUSD,
		MonthlyLimitUSD:                input.MonthlyLimitUSD,
		AllowImageGeneration:           allowImageGen,
		AllowBatchImageGeneration:      allowBatchImageGen,
		ImageRateIndependent:           input.ImageRateIndependent,
		ImageRateMultiplier:            imageRateMult,
		BatchImageDiscountMultiplier:   defaultBatchImageDiscountMultiplier,
		BatchImageHoldMultiplier:       defaultBatchImageHoldMultiplier,
		ImagePrice1K:                   imagePrice1K,
		ImagePrice2K:                   imagePrice2K,
		ImagePrice4K:                   imagePrice4K,
		VideoPrice480P:                 videoPrice480P,
		VideoPrice720P:                 videoPrice720P,
		VideoPrice1080P:                videoPrice1080P,
		VideoModelPrices:               videoModelPrices,
		SearchPricePer1k:               searchPricePer1k,
		SupportedModelScopes:           input.SupportedModelScopes,
		LongContextPricingEnabled:      longContextPricingEnabled,
		AutoPriorityByRateEnabled:      input.AutoPriorityByRateEnabled,
		CrossProtocolConversionEnabled: input.CrossProtocolConversionEnabled,
		AllowMessagesDispatch:          input.AllowMessagesDispatch,
		CCSPreferredModel:              ccsPreferredModel,
		SortOrder:                      sortOrder,
		SubsiteDistributable:           false,
		SubsiteID:                      &subID,
		SelfOperatedFundingMode:        &fundingMode,
	}
	sanitizeGroupMessagesDispatchFields(group)
	if err := s.groupRepo.Create(ctx, group); err != nil {
		return nil, err
	}
	if len(uniqueAccounts) > 0 {
		if err := s.groupRepo.BindAccountsToGroup(ctx, group.ID, uniqueAccounts); err != nil {
			return nil, err
		}
	}
	s.notifySelfOperatedGroupChanged(ctx, group.ID)
	return s.getOwnedSelfOperatedGroup(ctx, subsite.ID, group.ID)
}

func (s *SubsiteConsoleService) UpdateOwnerSelfOperatedGroup(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
	input SubsiteSelfOperatedGroupUpdateInput,
) (*Group, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if input.FallbackGroupID != nil || input.FallbackGroupIDOnInvalidReq != nil ||
		len(input.ModelRouting) > 0 || len(input.CopyAccountsFromGroupIDs) > 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if input.SubscriptionType != nil && strings.TrimSpace(*input.SubscriptionType) != "" &&
		strings.TrimSpace(*input.SubscriptionType) != SubscriptionTypeStandard {
		return nil, infraerrors.BadRequest("INVALID_SUBSCRIPTION_TYPE", "self-operated groups only support standard billing")
	}
	group, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, err
	}

	if input.Name != nil {
		name, nErr := normalizeGroupName(*input.Name)
		if nErr != nil {
			return nil, nErr
		}
		group.Name = name
	}
	if input.Description != nil {
		group.Description = SanitizeSubsitePlainText(*input.Description, 500)
	}
	if input.Platform != nil && strings.TrimSpace(*input.Platform) != "" {
		nextPlatform := strings.TrimSpace(*input.Platform)
		if !isValidSelfOperatedPlatform(nextPlatform) {
			return nil, infraerrors.BadRequest("INVALID_PLATFORM", "unsupported self-operated group platform")
		}
		if !strings.EqualFold(strings.TrimSpace(group.Platform), nextPlatform) && group.AccountCount > 0 {
			return nil, infraerrors.BadRequest("SELF_OPERATED_PLATFORM_MISMATCH", "unbind accounts before changing self-operated group platform")
		}
		group.Platform = nextPlatform
	}
	if input.RateMultiplier != nil {
		r := *input.RateMultiplier
		if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 || r > subsiteMaxDBRateMultiplier {
			return nil, ErrSubsiteRateOutOfBounds
		}
		group.RateMultiplier = r
	}
	if input.IsExclusive != nil {
		if *input.IsExclusive {
			return nil, infraerrors.BadRequest("SELF_OPERATED_EXCLUSIVE_NOT_SUPPORTED", "self-operated groups cannot be exclusive")
		}
		group.IsExclusive = false
	}
	if input.Status != nil {
		st, stErr := normalizeSelfOperatedStatus(*input.Status)
		if stErr != nil {
			return nil, stErr
		}
		group.Status = st
	}
	if input.SelfOperatedFundingMode != nil {
		mode, mErr := normalizeSelfOperatedFundingMode(*input.SelfOperatedFundingMode)
		if mErr != nil {
			return nil, mErr
		}
		group.SelfOperatedFundingMode = &mode
	}
	if err := validateGroupLimitValues(input.DailyLimitUSD, input.WeeklyLimitUSD, input.MonthlyLimitUSD); err != nil {
		return nil, err
	}
	if input.DailyLimitUSD != nil {
		group.DailyLimitUSD = input.DailyLimitUSD
	}
	if input.WeeklyLimitUSD != nil {
		group.WeeklyLimitUSD = input.WeeklyLimitUSD
	}
	if input.MonthlyLimitUSD != nil {
		group.MonthlyLimitUSD = input.MonthlyLimitUSD
	}
	if input.AllowImageGeneration != nil {
		group.AllowImageGeneration = *input.AllowImageGeneration
	}
	if input.AllowBatchImageGeneration != nil {
		group.AllowBatchImageGeneration = *input.AllowBatchImageGeneration
	}
	if !group.AllowImageGeneration || group.Platform != PlatformGemini {
		group.AllowBatchImageGeneration = false
	}
	if input.ImageRateIndependent != nil {
		group.ImageRateIndependent = *input.ImageRateIndependent
	}
	if input.ImageRateMultiplier != nil {
		ir := *input.ImageRateMultiplier
		if math.IsNaN(ir) || math.IsInf(ir, 0) || ir < 0 || ir > subsiteMaxDBRateMultiplier {
			return nil, ErrSubsiteRateOutOfBounds
		}
		group.ImageRateMultiplier = ir
	}
	if input.ImagePrice1KSet || input.ImagePrice1K != nil {
		val, vErr := validateAndNormalizeSubsiteMediaPrice("image_price_1k", input.ImagePrice1K)
		if vErr != nil {
			return nil, vErr
		}
		group.ImagePrice1K = val
	}
	if input.ImagePrice2KSet || input.ImagePrice2K != nil {
		val, vErr := validateAndNormalizeSubsiteMediaPrice("image_price_2k", input.ImagePrice2K)
		if vErr != nil {
			return nil, vErr
		}
		group.ImagePrice2K = val
	}
	if input.ImagePrice4KSet || input.ImagePrice4K != nil {
		val, vErr := validateAndNormalizeSubsiteMediaPrice("image_price_4k", input.ImagePrice4K)
		if vErr != nil {
			return nil, vErr
		}
		group.ImagePrice4K = val
	}
	if input.VideoPrice480PSet || input.VideoPrice480P != nil {
		val, vErr := validateAndNormalizeSubsiteMediaPrice("video_price_480p", input.VideoPrice480P)
		if vErr != nil {
			return nil, vErr
		}
		group.VideoPrice480P = val
	}
	if input.VideoPrice720PSet || input.VideoPrice720P != nil {
		val, vErr := validateAndNormalizeSubsiteMediaPrice("video_price_720p", input.VideoPrice720P)
		if vErr != nil {
			return nil, vErr
		}
		group.VideoPrice720P = val
	}
	if input.VideoPrice1080PSet || input.VideoPrice1080P != nil {
		val, vErr := validateAndNormalizeSubsiteMediaPrice("video_price_1080p", input.VideoPrice1080P)
		if vErr != nil {
			return nil, vErr
		}
		group.VideoPrice1080P = val
	}
	if input.VideoModelPrices != nil {
		if vErr := validateSubsiteVideoModelPrices(input.VideoModelPrices); vErr != nil {
			return nil, vErr
		}
		group.VideoModelPrices = NormalizeVideoModelPrices(input.VideoModelPrices)
	}
	if input.SearchPricePer1kSet || input.SearchPricePer1k != nil {
		val, vErr := validateAndNormalizeSubsiteSearchPrice(input.SearchPricePer1k)
		if vErr != nil {
			return nil, vErr
		}
		group.SearchPricePer1k = val
	}
	if input.SupportedModelScopes != nil {
		group.SupportedModelScopes = *input.SupportedModelScopes
	}
	if input.LongContextPricingEnabled != nil {
		group.LongContextPricingEnabled = *input.LongContextPricingEnabled
	}
	if input.AutoPriorityByRateEnabled != nil {
		group.AutoPriorityByRateEnabled = *input.AutoPriorityByRateEnabled
	}
	if input.CrossProtocolConversionEnabled != nil {
		group.CrossProtocolConversionEnabled = *input.CrossProtocolConversionEnabled
	}
	if input.AllowMessagesDispatch != nil {
		group.AllowMessagesDispatch = *input.AllowMessagesDispatch
	}
	if input.CCSPreferredModel != nil {
		ccsModel, cErr := NormalizeCCSPreferredModel(*input.CCSPreferredModel)
		if cErr != nil {
			return nil, cErr
		}
		group.CCSPreferredModel = ccsModel
	}
	if input.SortOrder != nil {
		if err := validateSubsiteGroupSortOrder(*input.SortOrder); err != nil {
			return nil, err
		}
		group.SortOrder = *input.SortOrder
	}

	subID := subsite.ID
	group.SubsiteID = &subID
	group.IsExclusive = false
	group.SubsiteDistributable = false
	group.SubsiteMinRateMultiplier = nil
	group.FallbackGroupID = nil
	group.FallbackGroupIDOnInvalidRequest = nil
	group.ModelRouting = nil
	group.ModelRoutingEnabled = false
	group.SubscriptionType = SubscriptionTypeStandard
	sanitizeGroupMessagesDispatchFields(group)

	if err := s.groupRepo.Update(ctx, group); err != nil {
		return nil, err
	}
	s.notifySelfOperatedGroupChanged(ctx, group.ID)
	return s.getOwnedSelfOperatedGroup(ctx, subsite.ID, group.ID)
}

func validateAndNormalizeSubsiteMediaPrice(field string, price *float64) (*float64, error) {
	if price == nil {
		return nil, nil
	}
	v := *price
	if math.IsNaN(v) || math.IsInf(v, 0) || v > 999999 {
		return nil, infraerrors.BadRequest("INVALID_MEDIA_PRICE", fmt.Sprintf("%s must be a finite number <= 999999", field))
	}
	// Negative values clear back to platform default (matching main-site admin_group.go normalizePrice);
	// explicit 0 is preserved as free.
	if v < 0 {
		return nil, nil
	}
	cp := v
	return &cp, nil
}

func validateAndNormalizeSubsiteSearchPrice(price *float64) (*float64, error) {
	if err := validateToolPricingInputs(price, nil, nil); err != nil {
		return nil, err
	}
	if price != nil && *price > 999999 {
		return nil, infraerrors.BadRequest("INVALID_SEARCH_PRICE", "search_price_per_1k must be a finite number <= 999999")
	}
	normalized := normalizePrice(price)
	if normalized == nil {
		return nil, nil
	}
	cp := *normalized
	if cp == 0 {
		cp = 0
	}
	return &cp, nil
}

func validateSubsiteVideoModelPrices(prices map[string]map[string]float64) error {
	if err := ValidateVideoModelPrices(prices); err != nil {
		return err
	}
	if len(prices) > 64 {
		return infraerrors.BadRequest("INVALID_MEDIA_PRICE", "video_model_prices cannot exceed 64 models")
	}
	for modelKey, tiers := range prices {
		if utf8.RuneCountInString(strings.TrimSpace(modelKey)) > 120 {
			return infraerrors.BadRequest("INVALID_MEDIA_PRICE", "video_model_prices model key is too long")
		}
		if len(tiers) > 32 {
			return infraerrors.BadRequest("INVALID_MEDIA_PRICE", "video_model_prices cannot exceed 32 tiers per model")
		}
		for tierKey, price := range tiers {
			if utf8.RuneCountInString(strings.TrimSpace(tierKey)) > 64 {
				return infraerrors.BadRequest("INVALID_MEDIA_PRICE", "video_model_prices tier key is too long")
			}
			if math.IsNaN(price) || math.IsInf(price, 0) || price < 0 || price > 999999 {
				return infraerrors.BadRequest("INVALID_MEDIA_PRICE", fmt.Sprintf("invalid video price for %s.%s: must be between 0 and 999999", modelKey, tierKey))
			}
		}
	}
	return nil
}

func (s *SubsiteConsoleService) ToggleOwnerSelfOperatedGroupStatus(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
	status string,
) (*Group, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	st, err := normalizeSelfOperatedStatus(status)
	if err != nil {
		return nil, err
	}
	group, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, err
	}
	group.Status = st
	subID := subsite.ID
	group.SubsiteID = &subID
	group.SubsiteDistributable = false
	if err := s.groupRepo.Update(ctx, group); err != nil {
		return nil, err
	}
	s.notifySelfOperatedGroupChanged(ctx, group.ID)
	return group, nil
}

func (s *SubsiteConsoleService) SwitchOwnerSelfOperatedGroupFundingMode(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
	fundingMode string,
) (*Group, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	trimmed := strings.TrimSpace(fundingMode)
	if trimmed != SubsiteFundingModeBonusOnly && trimmed != SubsiteFundingModeBalanceOnly {
		return nil, ErrSubsiteFundingModeInvalid
	}
	group, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, err
	}
	group.SelfOperatedFundingMode = &trimmed
	subID := subsite.ID
	group.SubsiteID = &subID
	group.SubsiteDistributable = false
	if err := s.groupRepo.Update(ctx, group); err != nil {
		return nil, err
	}
	s.notifySelfOperatedGroupChanged(ctx, group.ID)
	return group, nil
}

func (s *SubsiteConsoleService) BindOwnerSelfOperatedGroupAccounts(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
	accountIDs []int64,
) ([]int64, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	grp, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, err
	}
	unique := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, aid := range accountIDs {
		if aid <= 0 {
			return nil, ErrSubsiteSelfOperatedIsolation
		}
		if _, ok := seen[aid]; ok {
			continue
		}
		seen[aid] = struct{}{}
		acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, aid)
		if err != nil {
			return nil, ErrSubsiteSelfOperatedIsolation
		}
		if !strings.EqualFold(strings.TrimSpace(acc.Platform), strings.TrimSpace(grp.Platform)) {
			return nil, infraerrors.BadRequest("SELF_OPERATED_PLATFORM_MISMATCH", "bound self-operated account platform must match group platform")
		}
		unique = append(unique, aid)
	}

	if _, err := s.groupRepo.DeleteAccountGroupsByGroupID(ctx, groupID); err != nil {
		return nil, fmt.Errorf("clear self-operated group accounts: %w", err)
	}
	if len(unique) > 0 {
		if err := s.groupRepo.BindAccountsToGroup(ctx, groupID, unique); err != nil {
			return nil, err
		}
	}
	s.notifySelfOperatedGroupChanged(ctx, groupID)
	return unique, nil
}

func (s *SubsiteConsoleService) deleteOwnedSelfOperatedGroup(ctx context.Context, subsiteID, groupID int64) error {
	if delRepo, ok := s.groupRepo.(SubsiteSelfOperatedDeleteGroupRepository); ok && delRepo != nil {
		return delRepo.DeleteForSubsite(ctx, groupID, subsiteID)
	}
	if _, err := s.groupRepo.DeleteAccountGroupsByGroupID(ctx, groupID); err != nil {
		return fmt.Errorf("clear self-operated group accounts: %w", err)
	}
	return s.groupRepo.Delete(ctx, groupID)
}

func (s *SubsiteConsoleService) DeleteOwnerSelfOperatedGroup(ctx context.Context, subsite *Subsite, groupID int64) error {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if _, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID); err != nil {
		return err
	}
	if err := s.deleteOwnedSelfOperatedGroup(ctx, subsite.ID, groupID); err != nil {
		return err
	}
	s.notifySelfOperatedGroupChanged(ctx, groupID)
	return nil
}

func (s *SubsiteConsoleService) RecoverDuplicateOwnerSelfOperatedGroup(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
	operationKey string,
) (*Group, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normalizedKey, err := NormalizeIdempotencyKey(operationKey)
	if err != nil {
		return nil, err
	}
	if _, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID); err != nil {
		return nil, err
	}
	operationID := duplicateSubsiteGroupOperationID(subsite.ID, groupID, normalizedKey)
	return s.findDuplicateSelfOperatedGroupByOperationID(ctx, subsite.ID, operationID)
}

func (s *SubsiteConsoleService) DuplicateOwnerSelfOperatedGroup(
	ctx context.Context,
	subsite *Subsite,
	groupID int64,
	customName, operationKey string,
) (*Group, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normalizedKey, err := NormalizeIdempotencyKey(operationKey)
	if err != nil {
		return nil, err
	}
	source, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID)
	if err != nil {
		return nil, err
	}
	operationID := duplicateSubsiteGroupOperationID(subsite.ID, groupID, normalizedKey)
	if operationID != "" {
		existing, recErr := s.findDuplicateSelfOperatedGroupByOperationID(ctx, subsite.ID, operationID)
		if recErr != nil {
			return nil, recErr
		}
		if existing != nil {
			return existing, nil
		}
	}

	duplicate := cloneGroupForDuplicate(source, operationID)
	subID := subsite.ID
	mode := source.NormalizedSelfOperatedFundingMode()
	duplicate.SubsiteID = &subID
	duplicate.IsExclusive = false
	duplicate.SubsiteDistributable = false
	duplicate.SubsiteMinRateMultiplier = nil
	duplicate.FallbackGroupID = nil
	duplicate.FallbackGroupIDOnInvalidRequest = nil
	duplicate.ModelRouting = nil
	duplicate.ModelRoutingEnabled = false
	duplicate.SubscriptionType = SubscriptionTypeStandard
	duplicate.Status = StatusDisabled
	duplicate.SelfOperatedFundingMode = &mode
	sanitizeGroupReasoningEffortPolicy(duplicate)
	sanitizeGroupMessagesDispatchFields(duplicate)

	createGroupCopy := func() error {
		if dupRepo, ok := s.groupRepo.(SubsiteSelfOperatedDuplicateGroupRepository); ok {
			return dupRepo.CreateFromSourceForSubsite(ctx, duplicate, source.ID, subsite.ID)
		}
		for _, ag := range source.AccountGroups {
			if ag.AccountID > 0 {
				return ErrServiceUnavailable
			}
		}
		return s.groupRepo.Create(ctx, duplicate)
	}

	if strings.TrimSpace(customName) != "" {
		normalizedName, nErr := normalizeGroupName(customName)
		if nErr != nil {
			return nil, nErr
		}
		duplicate.Name = normalizedName
		if err := createGroupCopy(); err != nil {
			if errors.Is(err, ErrGroupExists) && operationID != "" {
				recovered, recErr := s.findDuplicateSelfOperatedGroupByOperationID(ctx, subsite.ID, operationID)
				if recErr != nil {
					return nil, recErr
				}
				if recovered != nil {
					return recovered, nil
				}
			}
			return nil, err
		}
		s.notifySelfOperatedGroupChanged(ctx, duplicate.ID)
		return s.getOwnedSelfOperatedGroup(ctx, subsite.ID, duplicate.ID)
	}

	for copyNumber := 1; copyNumber <= 50; copyNumber++ {
		duplicate.Name = duplicateGroupName(source.Name, copyNumber)
		duplicate.ID = 0
		duplicate.CreatedAt = time.Time{}
		duplicate.UpdatedAt = time.Time{}
		err := createGroupCopy()
		if err == nil {
			s.notifySelfOperatedGroupChanged(ctx, duplicate.ID)
			return s.getOwnedSelfOperatedGroup(ctx, subsite.ID, duplicate.ID)
		}
		if !errors.Is(err, ErrGroupExists) {
			return nil, fmt.Errorf("create duplicate self-operated group: %w", err)
		}
		if operationID != "" {
			recovered, recErr := s.findDuplicateSelfOperatedGroupByOperationID(ctx, subsite.ID, operationID)
			if recErr != nil {
				return nil, recErr
			}
			if recovered != nil {
				return recovered, nil
			}
		}
	}
	return nil, ErrGroupExists
}

func (s *SubsiteConsoleService) BatchOwnerSelfOperatedGroups(
	ctx context.Context,
	subsite *Subsite,
	rawIDs []int64,
	action, fundingMode string,
) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	var normalizedMode string
	switch act {
	case "enable", "disable", "delete":
	case "funding_mode":
		mode := strings.TrimSpace(fundingMode)
		if mode != SubsiteFundingModeBonusOnly && mode != SubsiteFundingModeBalanceOnly {
			return nil, ErrSubsiteFundingModeInvalid
		}
		normalizedMode = mode
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be enable, disable, funding_mode, or delete")
	}

	if batchRepo, ok := s.groupRepo.(SubsiteSelfOperatedBatchGroupRepository); ok {
		res, err := batchRepo.BatchUpdateForSubsite(ctx, subsite.ID, ids, act, normalizedMode)
		if err != nil {
			return nil, err
		}
		for _, gid := range res.SuccessIDs {
			s.notifySelfOperatedGroupChanged(ctx, gid)
		}
		return res, nil
	}

	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, gid := range ids {
		grp, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, gid)
		if gErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, gid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: gid, Success: false, Error: "group not found"})
			continue
		}
		var opErr error
		switch act {
		case "enable":
			grp.Status = StatusActive
			opErr = s.groupRepo.Update(ctx, grp)
		case "disable":
			grp.Status = StatusDisabled
			opErr = s.groupRepo.Update(ctx, grp)
		case "funding_mode":
			m := normalizedMode
			grp.SelfOperatedFundingMode = &m
			opErr = s.groupRepo.Update(ctx, grp)
		case "delete":
			opErr = s.deleteOwnedSelfOperatedGroup(ctx, subsite.ID, gid)
		}
		if opErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, gid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: gid, Success: false, Error: opErr.Error()})
			continue
		}
		s.notifySelfOperatedGroupChanged(ctx, gid)
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, gid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: gid, Success: true})
	}
	return res, nil
}

// --- Super-Admin Supervision for Subsite Self-Operated Groups & Accounts ---

type AdminSubsiteDisplayMeta struct {
	Name   string
	Domain string
}

func (s *SubsiteConsoleService) AdminResolveSubsiteNames(ctx context.Context, subsiteIDs []int64) map[int64]string {
	out := make(map[int64]string)
	repo := s.repo()
	if repo == nil || len(subsiteIDs) == 0 {
		return out
	}
	seen := make(map[int64]struct{}, len(subsiteIDs))
	for _, id := range subsiteIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		sub, err := repo.GetSubsiteByID(ctx, id)
		if err == nil && sub != nil && strings.TrimSpace(sub.SiteName) != "" {
			out[id] = sub.SiteName
		}
	}
	return out
}

func (s *SubsiteConsoleService) AdminResolveSubsiteDisplayMeta(ctx context.Context, subsiteIDs []int64) map[int64]AdminSubsiteDisplayMeta {
	out := make(map[int64]AdminSubsiteDisplayMeta)
	repo := s.repo()
	if repo == nil || len(subsiteIDs) == 0 {
		return out
	}
	seen := make(map[int64]struct{}, len(subsiteIDs))
	for _, id := range subsiteIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		sub, err := repo.GetSubsiteByID(ctx, id)
		if err != nil || sub == nil {
			continue
		}
		entry := AdminSubsiteDisplayMeta{Name: strings.TrimSpace(sub.SiteName)}
		if domains, dErr := repo.ListDomainsBySubsiteID(ctx, id); dErr == nil && len(domains) > 0 {
			bestIdx := -1
			for i := range domains {
				d := domains[i]
				if strings.TrimSpace(d.Domain) == "" {
					continue
				}
				if bestIdx < 0 {
					bestIdx = i
					continue
				}
				best := domains[bestIdx]
				dActive := d.Status == SubsiteDomainStatusActive
				bActive := best.Status == SubsiteDomainStatusActive
				if dActive != bActive {
					if dActive {
						bestIdx = i
					}
					continue
				}
				if d.IsPrimary != best.IsPrimary {
					if d.IsPrimary {
						bestIdx = i
					}
					continue
				}
				if d.ID < best.ID {
					bestIdx = i
				}
			}
			if bestIdx >= 0 {
				entry.Domain = strings.TrimSpace(domains[bestIdx].Domain)
			}
		}
		if entry.Name != "" || entry.Domain != "" {
			out[id] = entry
		}
	}
	return out
}

func (s *SubsiteConsoleService) AdminListSelfOperatedGroups(
	ctx context.Context,
	subsiteID *int64,
	params pagination.PaginationParams,
	platform, status, search string,
) ([]Group, *pagination.PaginationResult, error) {
	scoped := s.scopedGroupRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	return scoped.ListAllSelfOperated(ctx, subsiteID, params, platform, status, search)
}

func (s *SubsiteConsoleService) AdminUpdateSelfOperatedGroupStatus(
	ctx context.Context,
	groupID, adminUserID int64,
	status, reason string,
) (*Group, error) {
	if s == nil || s.groupRepo == nil {
		return nil, ErrServiceUnavailable
	}
	st, err := normalizeSelfOperatedStatus(status)
	if err != nil {
		return nil, err
	}
	group, err := s.groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if group == nil || group.SubsiteID == nil || *group.SubsiteID <= 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	group.Status = st
	if err := s.groupRepo.Update(ctx, group); err != nil {
		return nil, err
	}
	s.notifySelfOperatedGroupChanged(ctx, group.ID)
	s.RecordAuditLog(ctx, *group.SubsiteID, adminUserID, "admin.subsite.self_operated_group.status", "group", fmt.Sprintf("%d", group.ID), map[string]any{
		"status": st,
		"reason": strings.TrimSpace(reason),
	}, "")
	return group, nil
}

func (s *SubsiteConsoleService) AdminListSelfOperatedAccounts(
	ctx context.Context,
	subsiteID *int64,
	params pagination.PaginationParams,
	platform, accountType, status, search string,
) ([]Account, *pagination.PaginationResult, error) {
	scoped := s.scopedAccountRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	return scoped.ListAllSelfOperated(ctx, subsiteID, params, platform, accountType, status, search)
}

func (s *SubsiteConsoleService) AdminUpdateSelfOperatedAccountStatus(
	ctx context.Context,
	accountID, adminUserID int64,
	status *string,
	schedulable *bool,
	reason string,
) (*Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrServiceUnavailable
	}
	if status == nil && schedulable == nil {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "status or schedulable must be provided")
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if account == nil || account.SubsiteID == nil || *account.SubsiteID <= 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if status != nil {
		st, stErr := normalizeSelfOperatedStatus(*status)
		if stErr != nil {
			return nil, stErr
		}
		if shouldClearAccountErrorMessageOnStatusChange(account.Status, st) {
			account.ErrorMessage = ""
		}
		account.Status = st
	}
	if schedulable != nil {
		account.Schedulable = *schedulable
	}
	account.LoadFactor = sanitizeLegacySelfOperatedLoadFactor(account.LoadFactor)
	if err := s.accountRepo.Update(ctx, account); err != nil {
		return nil, err
	}
	s.notifySelfOperatedAccountChanged(ctx, account, account.GroupIDs...)
	s.RecordAuditLog(ctx, *account.SubsiteID, adminUserID, "admin.subsite.self_operated_account.status", "account", fmt.Sprintf("%d", account.ID), map[string]any{
		"status":      account.Status,
		"schedulable": account.Schedulable,
		"reason":      strings.TrimSpace(reason),
	}, "")
	return account, nil
}

func stripSelfOperatedAdminOnlyExtraKeys(extra map[string]any) {
	if len(extra) == 0 {
		return
	}
	delete(extra, "enable_tls_fingerprint")
	delete(extra, "tls_fingerprint_profile_id")
	delete(extra, featureKeyWebSearchEmulation)
	delete(extra, "mixed_scheduling")
	delete(extra, GrokMediaEligibleExtraKey)
	delete(extra, OpenAIAutoResetCreditEnabledExtraKey)
	delete(extra, OpenAIAutoResetCredit5hThresholdExtraKey)
	delete(extra, OpenAIAutoResetCredit7dThresholdExtraKey)
	delete(extra, OpenAIAutoResetCredit5hDisabledExtraKey)
	delete(extra, OpenAIAutoResetCredit7dDisabledExtraKey)
	delete(extra, OpenAIAutoResetCreditExpiryEnabledExtraKey)
	delete(extra, OpenAIAutoResetCreditExpiryMinutesExtraKey)
	delete(extra, OpenAIAutoResetCreditStateExtraKey)
	for k := range extra {
		if strings.HasPrefix(k, "quota_notify_") ||
			strings.HasPrefix(k, "auto_reset_credit_") ||
			strings.HasPrefix(k, "openai_auto_reset_credit") {
			delete(extra, k)
		}
	}
}

func stripSelfOperatedManagedExtraKeys(extra map[string]any) {
	if len(extra) == 0 {
		return
	}
	delete(extra, UpstreamBillingProbeEnabledExtraKey)
	delete(extra, UpstreamBillingRateSyncEnabledExtraKey)
	delete(extra, UpstreamBillingProbeExtraKey)
	delete(extra, UpstreamBillingRateSyncRebaselineExtraKey)
	delete(extra, OllamaCloudUsageSessionExtraKey)
	delete(extra, OllamaCloudUsageAutoRefreshExtraKey)
	delete(extra, OllamaCloudUsageSnapshotExtraKey)
	delete(extra, CustomUsageExtraKey)
	delete(extra, ModelWhitelistAutoSyncExtraKey)
	delete(extra, ModelWhitelistAutoSyncStateExtraKey)
	delete(extra, UpstreamBalanceAlertStateExtraKey)
	delete(extra, UpstreamBalancePauseExtraKey)
	delete(extra, UpstreamRateGuardPauseExtraKey)
	delete(extra, ChanshuiQualityPausesExtraKey)
	delete(extra, "quality_pauses")
	delete(extra, accounttimer.ManualOffExtraKey)
	stripSelfOperatedAdminOnlyExtraKeys(extra)
}

func (s *SubsiteConsoleService) subsiteSecurityReader() SubsiteSecurityReader {
	if s == nil {
		return nil
	}
	if s.securityService != nil {
		return s.securityService
	}
	if s.emailService != nil {
		if reader, ok := s.emailService.SubsiteSecurityReader().(SubsiteSecurityReader); ok && reader != nil {
			return reader
		}
	}
	if s.settingService != nil && s.settingService.subsiteSecurityReader != nil {
		return s.settingService.subsiteSecurityReader
	}
	return nil
}

func (s *SubsiteConsoleService) validateSubsiteUpstreamBalanceAlertCustomEmails(
	ctx context.Context,
	subsiteID int64,
	existingExtra map[string]any,
	nextExtra map[string]any,
) error {
	if nextExtra == nil {
		return nil
	}
	if _, exists := nextExtra[UpstreamBalanceAlertExtraKey]; !exists {
		return nil
	}
	cfg, ok := UpstreamBalanceAlertConfigFromExtra(nextExtra)
	if !ok || len(cfg.CustomEmails) == 0 {
		return nil
	}
	// After a subsite revokes custom SMTP, allow saving unrelated account edits when
	// custom_emails is completely unchanged; adding or modifying any custom email still
	// fails closed with 400, and delivery-time still enforces fail-closed dropping.
	if existingExtra != nil {
		if prevCfg, prevOK := UpstreamBalanceAlertConfigFromExtra(existingExtra); prevOK &&
			reflect.DeepEqual(prevCfg.CustomEmails, cfg.CustomEmails) {
			return nil
		}
	}
	if !subsiteHasActiveCustomSMTP(ctx, s.subsiteSecurityReader(), subsiteID) {
		return ErrUpstreamBalanceAlertCustomEmailsRequireCustomSMTP
	}
	return nil
}

// --- R4: Self-Operated Account Test, Model Sync & Safe Billing Probe ---

type SubsiteUpstreamModelPreviewInput struct {
	Platform                  string
	Type                      string
	BaseURL                   string
	AccountID                 string
	APIKey                    string
	APIProtocol               string
	APIBaseURLs               map[string]string
	AccountMode               string
	AnthropicAPIKeyAuthScheme string
	ModelMapping              map[string]string
}

func (s *SubsiteConsoleService) TestOwnerSelfOperatedAccount(
	c *gin.Context,
	subsite *Subsite,
	accountID int64,
	modelID, prompt, mode string,
	opts AccountTestOptions,
) error {
	if s == nil || subsite == nil || s.accountTestSvc == nil {
		return ErrServiceUnavailable
	}
	ctx := c.Request.Context()
	acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return err
	}
	if opts.GroupID != nil {
		if *opts.GroupID <= 0 {
			return infraerrors.BadRequest("INVALID_GROUP_ID", "invalid group id")
		}
		if _, grpErr := s.GetOwnerSelfOperatedGroup(ctx, subsite, *opts.GroupID); grpErr != nil {
			return grpErr
		}
	}
	if err := s.accountTestSvc.TestAccountConnection(c, acc.ID, modelID, prompt, mode, opts); err != nil {
		return err
	}
	if s.rateLimitSvc != nil {
		if _, recErr := s.rateLimitSvc.RecoverAccountAfterSuccessfulTest(ctx, acc.ID); recErr != nil {
			_ = c.Error(recErr)
		}
	}
	return nil
}

func (s *SubsiteConsoleService) AccountTestService() *AccountTestService {
	if s == nil {
		return nil
	}
	return s.accountTestSvc
}

func (s *SubsiteConsoleService) SyncOwnerSelfOperatedAccountUpstreamModels(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
) (*UpstreamModelCatalog, error) {
	if s == nil || subsite == nil || s.accountTestSvc == nil {
		return nil, ErrServiceUnavailable
	}
	acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return nil, err
	}
	if acc.ProxyID != nil {
		if _, err := ResolveAccountProxyURL(ctx, acc, s.proxyRepo); err != nil {
			return nil, infraerrors.BadRequest("SUBSITE_PROXY_UNAVAILABLE", "failed to resolve account proxy").WithCause(err)
		}
	}
	return s.accountTestSvc.SyncUpstreamModelCatalog(ctx, acc)
}

func (s *SubsiteConsoleService) PreviewOwnerSelfOperatedAccountUpstreamModels(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteUpstreamModelPreviewInput,
) (*UpstreamModelCatalog, error) {
	if s == nil || subsite == nil || s.accountTestSvc == nil {
		return nil, ErrServiceUnavailable
	}
	platform := strings.TrimSpace(input.Platform)
	accountType := strings.TrimSpace(input.Type)
	if !isValidSelfOperatedPlatform(platform) {
		return nil, infraerrors.BadRequest("INVALID_PLATFORM", "unsupported self-operated platform")
	}
	if !isValidSelfOperatedAccountType(accountType) {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_TYPE", "unsupported self-operated account type")
	}
	apiKey := strings.TrimSpace(input.APIKey)
	if apiKey == "" {
		return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "api_key is required")
	}

	credentials := map[string]any{
		"api_key": apiKey,
	}
	if rawBase := strings.TrimSpace(input.BaseURL); rawBase != "" {
		normalizedBase, err := validateAdminHTTPSOutboundTarget(ctx, rawBase)
		if err != nil {
			return nil, infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
		}
		credentials["base_url"] = normalizedBase
	}
	if len(input.APIBaseURLs) > 0 {
		apiBaseURLs := make(map[string]any, len(input.APIBaseURLs))
		for protocol, rawURL := range input.APIBaseURLs {
			trimmed := strings.TrimSpace(rawURL)
			if trimmed == "" {
				continue
			}
			normalized, err := validateAdminHTTPSOutboundTarget(ctx, trimmed)
			if err != nil {
				return nil, infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
			}
			apiBaseURLs[strings.TrimSpace(protocol)] = normalized
		}
		if len(apiBaseURLs) > 0 {
			credentials["api_base_urls"] = apiBaseURLs
		}
	}
	if len(input.ModelMapping) > 0 {
		modelMapping := make(map[string]any, len(input.ModelMapping))
		for src, dst := range input.ModelMapping {
			modelMapping[src] = dst
		}
		credentials["model_mapping"] = modelMapping
	}
	if accountID := strings.TrimSpace(input.AccountID); accountID != "" {
		credentials["account_id"] = accountID
	}
	if protocol := strings.TrimSpace(input.APIProtocol); protocol != "" {
		credentials["api_protocol"] = protocol
	}

	subID := subsite.ID
	tempAccount := &Account{
		Platform:    platform,
		Type:        accountType,
		Credentials: credentials,
		SubsiteID:   &subID,
	}
	return s.accountTestSvc.SyncUpstreamModelCatalog(ctx, tempAccount)
}

func (s *SubsiteConsoleService) DetectOwnerSelfOperatedAccountUpstreamRequestIDHeader(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
) (*UpstreamRequestIDHeaderDetectResult, error) {
	if s == nil || subsite == nil || s.accountTestSvc == nil {
		return nil, ErrServiceUnavailable
	}
	acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return nil, err
	}
	if acc.ProxyID != nil {
		if _, err := ResolveAccountProxyURL(ctx, acc, s.proxyRepo); err != nil {
			return nil, infraerrors.BadRequest("SUBSITE_PROXY_UNAVAILABLE", "failed to resolve account proxy").WithCause(err)
		}
	}
	return s.accountTestSvc.DetectUpstreamRequestIDHeader(ctx, acc)
}

func (s *SubsiteConsoleService) PreviewOwnerSelfOperatedAccountUpstreamRequestIDHeader(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteUpstreamModelPreviewInput,
) (*UpstreamRequestIDHeaderDetectResult, error) {
	if s == nil || subsite == nil || s.accountTestSvc == nil {
		return nil, ErrServiceUnavailable
	}
	platform := strings.TrimSpace(input.Platform)
	accountType := strings.TrimSpace(input.Type)
	if !isValidSelfOperatedPlatform(platform) {
		return nil, infraerrors.BadRequest("INVALID_PLATFORM", "unsupported self-operated platform")
	}
	if !isValidSelfOperatedAccountType(accountType) {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_TYPE", "unsupported self-operated account type")
	}

	credentials := make(map[string]any, 5)
	if apiKey := strings.TrimSpace(input.APIKey); apiKey != "" {
		credentials["api_key"] = apiKey
	}
	if rawBase := strings.TrimSpace(input.BaseURL); rawBase != "" {
		normalizedBase, err := validateAdminHTTPSOutboundTarget(ctx, rawBase)
		if err != nil {
			return nil, infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
		}
		credentials["base_url"] = normalizedBase
	}
	if len(input.APIBaseURLs) > 0 {
		apiBaseURLs := make(map[string]any, len(input.APIBaseURLs))
		for protocol, rawURL := range input.APIBaseURLs {
			trimmed := strings.TrimSpace(rawURL)
			if trimmed == "" {
				continue
			}
			normalized, err := validateAdminHTTPSOutboundTarget(ctx, trimmed)
			if err != nil {
				return nil, infraerrors.BadRequest("SUBSITE_ACCOUNT_SSRF_REJECTED", err.Error())
			}
			apiBaseURLs[strings.TrimSpace(protocol)] = normalized
		}
		if len(apiBaseURLs) > 0 {
			credentials["api_base_urls"] = apiBaseURLs
		}
	}
	if accountID := strings.TrimSpace(input.AccountID); accountID != "" {
		credentials["account_id"] = accountID
	}
	if protocol := strings.TrimSpace(input.APIProtocol); protocol != "" {
		credentials["api_protocol"] = protocol
	}
	if mode := strings.TrimSpace(input.AccountMode); mode != "" {
		credentials["account_mode"] = mode
	}

	var extra map[string]any
	if scheme := strings.TrimSpace(input.AnthropicAPIKeyAuthScheme); scheme == "authorization_bearer" || scheme == "x_api_key" {
		extra = map[string]any{"anthropic_apikey_auth_scheme": scheme}
	}

	subID := subsite.ID
	tempAccount := &Account{
		Platform:    platform,
		Type:        accountType,
		Credentials: credentials,
		Extra:       extra,
		SubsiteID:   &subID,
	}
	return s.accountTestSvc.DetectUpstreamRequestIDHeader(ctx, tempAccount)
}

func (s *SubsiteConsoleService) ProbeOwnerSelfOperatedAccountBilling(
	ctx context.Context,
	subsite *Subsite,
	actorUserID int64,
	accountID int64,
	confirmRateAnomaly bool,
	expectedRateMultiplier *float64,
	clientIP string,
) (*UpstreamBillingProbeSnapshot, error) {
	if s == nil || subsite == nil || s.upstreamBillingProbeSvc == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	if confirmRateAnomaly {
		if expectedRateMultiplier == nil ||
			math.IsNaN(*expectedRateMultiplier) ||
			math.IsInf(*expectedRateMultiplier, 0) ||
			*expectedRateMultiplier <= 0 {
			return nil, infraerrors.BadRequest(
				"EXPECTED_RATE_MULTIPLIER_REQUIRED",
				"expected_rate_multiplier must be a positive number when confirm_rate_anomaly is true",
			)
		}
	}
	acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return nil, err
	}
	snapshot, err := s.upstreamBillingProbeSvc.ProbeAccountWithOptions(ctx, acc.ID, UpstreamBillingProbeOptions{
		ConfirmRateAnomaly:     confirmRateAnomaly,
		ExpectedRateMultiplier: expectedRateMultiplier,
	})
	if err != nil {
		return nil, err
	}
	if snapshot != nil && snapshot.RateSyncRejectedReason != "" {
		var rejectedVal any
		if snapshot.RateSyncRejectedValue != nil {
			rejectedVal = *snapshot.RateSyncRejectedValue
		}
		detail := map[string]any{
			"reason":                  snapshot.RateSyncRejectedReason,
			"rejected_value":          rejectedVal,
			"current_rate_multiplier": acc.BillingRateMultiplier(),
			"confirm_rate_anomaly":    confirmRateAnomaly,
		}
		if expectedRateMultiplier != nil {
			detail["expected_rate_multiplier"] = *expectedRateMultiplier
		}
		s.RecordAuditLog(ctx, subsite.ID, actorUserID, "subsite.self_operated_account.rate_sync_rejected", "account", strconv.FormatInt(acc.ID, 10), detail, clientIP)
		slog.Warn("subsite_upstream_billing_rate_sync_rejected",
			"subsite_id", subsite.ID,
			"account_id", acc.ID,
			"reason", snapshot.RateSyncRejectedReason,
			"rejected_value", rejectedVal,
			"current_rate_multiplier", acc.BillingRateMultiplier(),
		)
	}
	return snapshot, nil
}

func (s *SubsiteConsoleService) ProbeOwnerSelfOperatedAccountsBillingBatch(
	ctx context.Context,
	subsite *Subsite,
	actorUserID int64,
	rawIDs []int64,
	clientIP string,
) ([]UpstreamBillingProbeResult, error) {
	if s == nil || subsite == nil || s.upstreamBillingProbeSvc == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	if len(rawIDs) == 0 || len(rawIDs) > UpstreamBillingProbeMaxBatchSize {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("account_ids must contain between 1 and %d items", UpstreamBillingProbeMaxBatchSize))
	}
	seen := make(map[int64]struct{}, len(rawIDs))
	deduped := make([]int64, 0, len(rawIDs))
	for _, id := range rawIDs {
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "account_ids must contain positive IDs")
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, id)
	}

	ownedIDs := make([]int64, 0, len(deduped))
	ownedRates := make(map[int64]float64, len(deduped))
	unowned := make(map[int64]struct{})
	for _, id := range deduped {
		acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, id)
		if err != nil || acc == nil {
			unowned[id] = struct{}{}
			continue
		}
		ownedIDs = append(ownedIDs, acc.ID)
		ownedRates[acc.ID] = acc.BillingRateMultiplier()
	}

	var probedByID map[int64]UpstreamBillingProbeResult
	if len(ownedIDs) > 0 {
		probed := s.upstreamBillingProbeSvc.ProbeAccounts(ctx, ownedIDs)
		probedByID = make(map[int64]UpstreamBillingProbeResult, len(probed))
		for _, res := range probed {
			probedByID[res.AccountID] = res
			if res.Snapshot != nil && res.Snapshot.RateSyncRejectedReason != "" {
				var rejectedVal any
				if res.Snapshot.RateSyncRejectedValue != nil {
					rejectedVal = *res.Snapshot.RateSyncRejectedValue
				}
				s.RecordAuditLog(ctx, subsite.ID, actorUserID, "subsite.self_operated_account.rate_sync_rejected", "account", strconv.FormatInt(res.AccountID, 10), map[string]any{
					"reason":                  res.Snapshot.RateSyncRejectedReason,
					"rejected_value":          rejectedVal,
					"current_rate_multiplier": ownedRates[res.AccountID],
					"batch":                   true,
				}, clientIP)
			}
		}
	}

	results := make([]UpstreamBillingProbeResult, 0, len(deduped))
	for _, id := range deduped {
		if _, isUnowned := unowned[id]; isUnowned {
			results = append(results, UpstreamBillingProbeResult{
				AccountID: id,
				Error:     "account not found",
			})
			continue
		}
		if res, ok := probedByID[id]; ok {
			results = append(results, res)
		} else {
			results = append(results, UpstreamBillingProbeResult{
				AccountID: id,
				Error:     "account not found",
			})
		}
	}
	return results, nil
}

func (s *SubsiteConsoleService) SetOwnerSelfOperatedAccountBillingProbeSettings(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
	enabled bool,
	rateSyncEnabled *bool,
) error {
	return s.SetOwnerSelfOperatedAccountBillingProbeSettingsWithIntervals(ctx, subsite, accountID, enabled, rateSyncEnabled, nil, nil)
}

func (s *SubsiteConsoleService) SetOwnerSelfOperatedAccountBillingProbeSettingsWithIntervals(
	ctx context.Context,
	subsite *Subsite,
	accountID int64,
	enabled bool,
	rateSyncEnabled *bool,
	intervalMinutes *int,
	balanceIntervalMinutes *int,
) error {
	if s == nil || subsite == nil || s.upstreamBillingProbeSvc == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil {
		return err
	}
	if err := s.upstreamBillingProbeSvc.SetAccountProbeSettingsWithIntervals(ctx, acc.ID, enabled, rateSyncEnabled, intervalMinutes, balanceIntervalMinutes); err != nil {
		return err
	}
	return nil
}

const (
	subsiteNeutralUpstreamKindStandardRelay  = "standard_relay"
	subsiteNeutralBalanceSourceStandardUsage = "standard_usage"
)

func sanitizeSubsiteProbeUpstreamKind(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), UpstreamKindSub2API) {
		return subsiteNeutralUpstreamKindStandardRelay
	}
	return raw
}

func sanitizeSubsiteBalanceSource(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), UpstreamBalanceSourceSub2APIUsage) {
		return subsiteNeutralBalanceSourceStandardUsage
	}
	return raw
}

func sanitizeSubsiteProbeJSONValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = sanitizeSubsiteProbeJSONValue(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = sanitizeSubsiteProbeJSONValue(x)
		}
		return out
	case string:
		if v == "" {
			return v
		}
		return SanitizeSubsiteErrorMessage(v)
	default:
		return value
	}
}

func sanitizeSubsiteProbeDataMap(raw map[string]any, dropSub2APIObject bool) map[string]any {
	if raw == nil {
		return nil
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		if dropSub2APIObject && k == "object" {
			if s, ok := v.(string); ok && strings.Contains(strings.ToLower(s), "sub2api") {
				continue
			}
		}
		out[k] = sanitizeSubsiteProbeJSONValue(v)
	}
	return out
}

// SanitizeSubsiteBillingProbeSnapshot returns a white-label-safe copy of snap with
// brand-revealing kinds/sources normalized and free-text strings scrubbed.
func SanitizeSubsiteBillingProbeSnapshot(snap *UpstreamBillingProbeSnapshot) *UpstreamBillingProbeSnapshot {
	if snap == nil {
		return nil
	}
	copied := *snap
	copied.UpstreamKind = sanitizeSubsiteProbeUpstreamKind(copied.UpstreamKind)
	if copied.LastError != "" {
		copied.LastError = SanitizeSubsiteErrorMessage(copied.LastError)
	}
	if copied.RateSyncRejectedReason != "" {
		copied.RateSyncRejectedReason = SanitizeSubsiteErrorMessage(copied.RateSyncRejectedReason)
	}
	if len(copied.Data) > 0 {
		copied.Data = sanitizeSubsiteProbeDataMap(copied.Data, true)
	}
	if copied.Balance != nil {
		balCopy := *copied.Balance
		balCopy.Source = sanitizeSubsiteBalanceSource(balCopy.Source)
		if balCopy.LastError != "" {
			balCopy.LastError = SanitizeSubsiteErrorMessage(balCopy.LastError)
		}
		if len(balCopy.Data) > 0 {
			balCopy.Data = sanitizeSubsiteProbeDataMap(balCopy.Data, false)
		}
		copied.Balance = &balCopy
	}
	return &copied
}

// SanitizeSubsiteBillingRateSnapshotItems returns a white-label-safe projection of
// upstream billing rate polling items for subsite owners.
func SanitizeSubsiteBillingRateSnapshotItems(items []UpstreamBillingRateSnapshotItem) []UpstreamBillingRateSnapshotItem {
	if len(items) == 0 {
		return items
	}
	out := make([]UpstreamBillingRateSnapshotItem, len(items))
	for i, item := range items {
		cp := item
		cp.Snapshot = SanitizeSubsiteBillingProbeSnapshot(item.Snapshot)
		if item.BalanceAlertState != nil {
			st := *item.BalanceAlertState
			if st.LastError != "" {
				st.LastError = SanitizeSubsiteErrorMessage(st.LastError)
			}
			cp.BalanceAlertState = &st
		}
		out[i] = cp
	}
	return out
}

// SanitizeSubsiteSelfOperatedExtra clones an account's Extra map for subsite owner
// responses, scrubbing main-site/sister-site brand tokens and projecting internal
// quality pauses under the neutral "quality_pauses" key.
func SanitizeSubsiteSelfOperatedExtra(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}
	out := make(map[string]any, len(extra))
	for k, v := range extra {
		switch k {
		case "quality_pauses":
			// Strictly server-projected from ChanshuiQualityPausesExtraKey; never pass through raw client keys.
			continue
		case ChanshuiQualityPausesExtraKey:
			if pauses, ok := v.(map[string]any); ok && len(pauses) > 0 {
				sanitizedPauses := make(map[string]any, len(pauses))
				for pk, pv := range pauses {
					sanitizedPauses[pk] = sanitizeSubsiteQualityJSONValue(pv)
				}
				out["quality_pauses"] = sanitizedPauses
			}
		case UpstreamBillingProbeExtraKey:
			if rawProbe, ok := v.(map[string]any); ok {
				out[k] = sanitizeSubsiteProbeMap(rawProbe)
			} else if snap, ok := v.(*UpstreamBillingProbeSnapshot); ok {
				out[k] = SanitizeSubsiteBillingProbeSnapshot(snap)
			} else if snap, ok := v.(UpstreamBillingProbeSnapshot); ok {
				out[k] = SanitizeSubsiteBillingProbeSnapshot(&snap)
			} else {
				out[k] = v
			}
		case UpstreamBalanceAlertStateExtraKey, ModelWhitelistAutoSyncStateExtraKey:
			if rawState, ok := v.(map[string]any); ok {
				stCopy := make(map[string]any, len(rawState))
				for sk, sv := range rawState {
					if sk == "last_error" {
						if s, isStr := sv.(string); isStr && s != "" {
							stCopy[sk] = SanitizeSubsiteErrorMessage(s)
							continue
						}
					}
					stCopy[sk] = sv
				}
				out[k] = stCopy
			} else {
				out[k] = v
			}
		case OpenAIMultimodalLastErrorExtraKey:
			if s, ok := v.(string); ok && s != "" {
				out[k] = SanitizeSubsiteErrorMessage(s)
			} else {
				out[k] = v
			}
		default:
			out[k] = v
		}
	}
	return out
}

func sanitizeSubsiteProbeMap(raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		switch k {
		case "upstream_kind":
			if s, ok := v.(string); ok {
				out[k] = sanitizeSubsiteProbeUpstreamKind(s)
				continue
			}
		case "last_error", "error_message", "rate_sync_rejected_reason":
			if s, ok := v.(string); ok && s != "" {
				out[k] = SanitizeSubsiteErrorMessage(s)
				continue
			}
		case "data":
			if dataMap, ok := v.(map[string]any); ok {
				out[k] = sanitizeSubsiteProbeDataMap(dataMap, true)
				continue
			}
		case "balance":
			if balMap, ok := v.(map[string]any); ok {
				bc := make(map[string]any, len(balMap))
				for bk, bv := range balMap {
					switch bk {
					case "source":
						if s, isStr := bv.(string); isStr {
							bc[bk] = sanitizeSubsiteBalanceSource(s)
							continue
						}
					case "last_error", "error_message":
						if s, isStr := bv.(string); isStr && s != "" {
							bc[bk] = SanitizeSubsiteErrorMessage(s)
							continue
						}
					case "data":
						if balData, isMap := bv.(map[string]any); isMap {
							bc[bk] = sanitizeSubsiteProbeDataMap(balData, false)
							continue
						}
					}
					bc[bk] = bv
				}
				out[k] = bc
				continue
			}
		}
		out[k] = v
	}
	return out
}

func (s *SubsiteConsoleService) ListOwnerSelfOperatedAccountBillingRates(
	ctx context.Context,
	subsite *Subsite,
	params pagination.PaginationParams,
	platform, accountType, status, search string,
) ([]UpstreamBillingRateSnapshotItem, int64, error) {
	return s.ListOwnerSelfOperatedAccountBillingRatesWithFilters(ctx, subsite, params, SubsiteAccountListFilter{
		Platform:    platform,
		AccountType: accountType,
		Status:      status,
		Search:      search,
	})
}

func (s *SubsiteConsoleService) ListOwnerSelfOperatedAccountBillingRatesWithFilters(
	ctx context.Context,
	subsite *Subsite,
	params pagination.PaginationParams,
	filter SubsiteAccountListFilter,
) ([]UpstreamBillingRateSnapshotItem, int64, error) {
	items, pageRes, err := s.ListOwnerSelfOperatedAccountsWithFilters(ctx, subsite, params, filter)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	return BuildUpstreamBillingRateSnapshotItems(items), total, nil
}

// ListOwnerSelfOperatedGroupIDs returns all self-operated group IDs owned by subsite.
func (s *SubsiteConsoleService) ListOwnerSelfOperatedGroupIDs(ctx context.Context, subsite *Subsite) ([]int64, error) {
	ids, _, err := s.ListOwnerSelfOperatedMonitorScope(ctx, subsite)
	return ids, err
}

// ListOwnerSelfOperatedMonitorScope returns all self-operated group IDs owned by subsite
// along with the distinct normalized platforms of its active self-operated groups.
func (s *SubsiteConsoleService) ListOwnerSelfOperatedMonitorScope(ctx context.Context, subsite *Subsite) ([]int64, []string, error) {
	if s == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	scoped := s.scopedGroupRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	var ids []int64
	platformSet := make(map[string]struct{})
	page := 1
	for {
		groups, pageRes, err := scoped.ListBySubsiteID(ctx, subsite.ID, pagination.PaginationParams{Page: page, PageSize: 100}, "", "", "")
		if err != nil {
			return nil, nil, err
		}
		for i := range groups {
			g := groups[i]
			ids = append(ids, g.ID)
			if g.Status == StatusActive {
				if p := strings.ToLower(strings.TrimSpace(g.Platform)); p != "" {
					platformSet[p] = struct{}{}
				}
			}
		}
		if pageRes == nil || len(groups) == 0 || int64(len(ids)) >= pageRes.Total || page >= pageRes.Pages {
			break
		}
		page++
	}
	platforms := make([]string, 0, len(platformSet))
	for p := range platformSet {
		platforms = append(platforms, p)
	}
	return ids, platforms, nil
}
