package service

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

// --- R2: Subsite Owner Self-Operated Accounts & Groups + Super-Admin Supervision ---

type SubsiteSelfOperatedAccountCreateInput struct {
	Name               string
	Notes              *string
	Platform           string
	Type               string
	Credentials        map[string]any
	Extra              map[string]any
	Concurrency        int
	Priority           int
	RateMultiplier     *float64
	LoadFactor         *int
	GroupIDs           []int64
	ExpiresAt          *int64
	AutoPauseOnExpired *bool
}

type SubsiteSelfOperatedAccountUpdateInput struct {
	Name               *string
	Notes              *string
	Type               *string
	Credentials        map[string]any
	Extra              map[string]any
	Concurrency        *int
	Priority           *int
	RateMultiplier     *float64
	LoadFactor         *int
	Status             *string
	Schedulable        *bool
	GroupIDs           *[]int64
	ExpiresAt          *int64
	AutoPauseOnExpired *bool
}

type SubsiteSelfOperatedGroupCreateInput struct {
	Name                    string
	Description             string
	Platform                string
	RateMultiplier          float64
	IsExclusive             bool
	SelfOperatedFundingMode string
	DailyLimitUSD           *float64
	WeeklyLimitUSD          *float64
	MonthlyLimitUSD         *float64
	SupportedModelScopes    []string
	AccountIDs              []int64
}

type SubsiteSelfOperatedGroupUpdateInput struct {
	Name                    *string
	Description             *string
	Platform                *string
	RateMultiplier          *float64
	IsExclusive             *bool
	Status                  *string
	SelfOperatedFundingMode *string
	DailyLimitUSD           *float64
	WeeklyLimitUSD          *float64
	MonthlyLimitUSD         *float64
	SupportedModelScopes    *[]string
	// Explicitly rejected cross-site / unsupported fields if passed by callers:
	FallbackGroupID             *int64
	FallbackGroupIDOnInvalidReq *int64
	ModelRouting                map[string][]int64
	CopyAccountsFromGroupIDs    []int64
	SubscriptionType            *string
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
	if s == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	scoped := s.scopedAccountRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	return scoped.ListBySubsiteID(ctx, subsite.ID, params, platform, accountType, status, search)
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

	creds, err := cloneAccountJSONMap(input.Credentials)
	if err != nil {
		return nil, infraerrors.BadRequest("INVALID_CREDENTIALS", "invalid credentials format")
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
		if err := validateSelfOperatedAccountExtraOutbound(ctx, extra); err != nil {
			return nil, err
		}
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
		Concurrency:        concurrency,
		Priority:           input.Priority,
		RateMultiplier:     input.RateMultiplier,
		LoadFactor:         input.LoadFactor,
		Status:             StatusActive,
		Schedulable:        true,
		ExpiresAt:          expiresAt,
		AutoPauseOnExpired: input.AutoPauseOnExpired != nil && *input.AutoPauseOnExpired,
		SubsiteID:          &subID,
		CreatedBy:          createdBy,
	}

	if err := s.accountRepo.Create(ctx, account); err != nil {
		return nil, err
	}
	if len(uniqueGroups) > 0 {
		if err := s.accountRepo.BindGroups(ctx, account.ID, uniqueGroups); err != nil {
			return nil, err
		}
		account.GroupIDs = uniqueGroups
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

	if input.Concurrency != nil || input.Priority != nil {
		if err := ValidateAccountSchedulingFields(input.Concurrency, input.Priority); err != nil {
			return nil, err
		}
	}
	if input.RateMultiplier != nil && (math.IsNaN(*input.RateMultiplier) || math.IsInf(*input.RateMultiplier, 0) || *input.RateMultiplier < 0) {
		return nil, infraerrors.BadRequest("INVALID_RATE_MULTIPLIER", "rate_multiplier must be >= 0")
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
		if err := validateSelfOperatedAccountCredentialsOutbound(ctx, incomingCreds); err != nil {
			return nil, err
		}
	}
	var clonedExtra map[string]any
	if input.Extra != nil {
		var eErr error
		clonedExtra, eErr = cloneAccountJSONMap(input.Extra)
		if eErr != nil {
			return nil, infraerrors.BadRequest("INVALID_EXTRA", "invalid extra format")
		}
		if err := validateSelfOperatedAccountExtraOutbound(ctx, clonedExtra); err != nil {
			return nil, err
		}
	}
	// Credential-Origin Binding: if base_url / api_base_urls / Extra["custom_base_url"]
	// origin changed (including enabling custom_base_url), never retain previously stored
	// secrets unless explicitly re-supplied in incomingCreds.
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
	if clonedExtra != nil {
		account.Extra = clonedExtra
	}
	if input.Concurrency != nil {
		account.Concurrency = *input.Concurrency
	}
	if input.Priority != nil {
		account.Priority = *input.Priority
	}
	if input.RateMultiplier != nil {
		account.RateMultiplier = input.RateMultiplier
	}
	if input.LoadFactor != nil {
		account.LoadFactor = input.LoadFactor
	}
	if input.Status != nil {
		st, stErr := normalizeSelfOperatedStatus(*input.Status)
		if stErr != nil {
			return nil, stErr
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
	if err := s.accountRepo.Update(ctx, account); err != nil {
		return nil, err
	}
	if input.GroupIDs != nil {
		if err := s.accountRepo.BindGroups(ctx, account.ID, nextGroupIDs); err != nil {
			return nil, err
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
		account.Status = st
	}
	if schedulable != nil {
		account.Schedulable = *schedulable
	}
	subID := subsite.ID
	account.SubsiteID = &subID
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
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return nil, infraerrors.BadRequest("INVALID_GROUP_NAME", "group name must be 1..100 characters")
	}
	if !isValidSelfOperatedPlatform(input.Platform) {
		return nil, infraerrors.BadRequest("INVALID_PLATFORM", "unsupported self-operated group platform")
	}
	rateMult := input.RateMultiplier
	if rateMult == 0 {
		rateMult = 1.0
	}
	if math.IsNaN(rateMult) || math.IsInf(rateMult, 0) || rateMult <= 0 || rateMult > subsiteMaxDBRateMultiplier {
		return nil, ErrSubsiteRateOutOfBounds
	}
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
	group := &Group{
		Name:                    name,
		Description:             SanitizeSubsitePlainText(input.Description, 500),
		Platform:                strings.TrimSpace(input.Platform),
		RateMultiplier:          rateMult,
		IsExclusive:             false,
		Status:                  StatusActive,
		SubscriptionType:        SubscriptionTypeStandard,
		DailyResetMode:          "calendar",
		DailyLimitUSD:           input.DailyLimitUSD,
		WeeklyLimitUSD:          input.WeeklyLimitUSD,
		MonthlyLimitUSD:         input.MonthlyLimitUSD,
		SupportedModelScopes:    input.SupportedModelScopes,
		SubsiteDistributable:    false,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &fundingMode,
	}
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
		name := strings.TrimSpace(*input.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 {
			return nil, infraerrors.BadRequest("INVALID_GROUP_NAME", "group name must be 1..100 characters")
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
	if input.SupportedModelScopes != nil {
		group.SupportedModelScopes = *input.SupportedModelScopes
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

	if err := s.groupRepo.Update(ctx, group); err != nil {
		return nil, err
	}
	s.notifySelfOperatedGroupChanged(ctx, group.ID)
	return s.getOwnedSelfOperatedGroup(ctx, subsite.ID, group.ID)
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

func (s *SubsiteConsoleService) DeleteOwnerSelfOperatedGroup(ctx context.Context, subsite *Subsite, groupID int64) error {
	if s == nil || s.groupRepo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if _, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID); err != nil {
		return err
	}
	if err := s.groupRepo.Delete(ctx, groupID); err != nil {
		return err
	}
	s.notifySelfOperatedGroupChanged(ctx, groupID)
	return nil
}

// --- Super-Admin Supervision for Subsite Self-Operated Groups & Accounts ---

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
		account.Status = st
	}
	if schedulable != nil {
		account.Schedulable = *schedulable
	}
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
