package service

import (
	"context"
	"net"
	"regexp"
	"strings"
	"time"
	"unicode"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	// MaxAPIKeyDisableReasonRunes bounds persisted plain-text disable reasons.
	MaxAPIKeyDisableReasonRunes = 200
	// APIKeyRestoreBlockedReasonPlatformLocked marks disabled keys that a subsite
	// owner is not permitted to restore (e.g., super-admin, platform risk-control,
	// or legacy pre-metadata disabled keys).
	APIKeyRestoreBlockedReasonPlatformLocked = "platform_locked"
)

var (
	ErrSubsiteAPIKeyLockedByPlatform = infraerrors.Forbidden(
		"API_KEY_LOCKED_BY_PLATFORM",
		"This API key is locked by platform policy and cannot be modified",
	)
	ErrSubsiteAPIKeyRestoreForbidden = infraerrors.Forbidden(
		"API_KEY_RESTORE_FORBIDDEN",
		"This API key cannot be restored",
	)
	ErrSubsiteAPIKeyInactiveByUser = infraerrors.Conflict(
		"API_KEY_INACTIVE_BY_USER",
		"This API key is already paused by the user",
	)

	apiKeyDisableReasonHTMLTagRe = regexp.MustCompile(`<[^>]*>`)
	apiKeyDisableReasonURLRe     = regexp.MustCompile(`(?i)(https?://|wss?://|ftp://|www\.|[a-z0-9-]+\.(ai|dev|com|net|org|io|cn|cc|xyz|top|app|me|co|cloud)\b)`)
	apiKeyDisableReasonIPv4Re    = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

	// Zero-trace white-label blocklist: any disable reason mentioning internal,
	// reseller, subsite, upstream, or brand terminology is suppressed on end-user
	// responses so the frontend renders the neutral default copy instead.
	endUserAPIKeyDisableReasonForbiddenTerms = []string{
		"subsite",
		"sub2api",
		"kedaya",
		"chanshui",
		"upstream",
		"provider",
		"reseller",
		"super_admin",
		"superadmin",
		"platform_admin",
		"account_id",
		"group_id",
		"分站",
		"主站",
		"自营",
		"上游",
		"供应商",
		"代理商",
		"分销",
		"号池",
		"中转",
		"可达鸭",
		"掺水",
	}
)

// SanitizeAPIKeyDisableReason strips HTML tags and control characters,
// collapses whitespace, and caps length at MaxAPIKeyDisableReasonRunes.
func SanitizeAPIKeyDisableReason(raw string) string {
	s := apiKeyDisableReasonHTMLTagRe.ReplaceAllString(raw, " ")
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' || unicode.IsControl(r) {
			if !lastSpace {
				_ = b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace {
				_ = b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		_, _ = b.WriteRune(r)
		lastSpace = false
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > MaxAPIKeyDisableReasonRunes {
		return strings.TrimSpace(string(runes[:MaxAPIKeyDisableReasonRunes]))
	}
	return cleaned
}

// SanitizeEndUserAPIKeyDisableReason returns a neutral, white-label-safe
// disable reason for end-user API responses (GET /api/v1/keys). If the stored
// reason contains URLs, IP addresses, or internal/reseller/upstream/brand terms,
// it returns "" so clients fall back to neutral generic copy.
func SanitizeEndUserAPIKeyDisableReason(raw string) string {
	cleaned := SanitizeAPIKeyDisableReason(raw)
	if cleaned == "" {
		return ""
	}
	if apiKeyDisableReasonURLRe.MatchString(cleaned) ||
		apiKeyDisableReasonIPv4Re.MatchString(cleaned) ||
		containsIPv6Literal(cleaned) {
		return ""
	}
	lower := strings.ToLower(cleaned)
	for _, term := range endUserAPIKeyDisableReasonForbiddenTerms {
		if strings.Contains(lower, term) {
			return ""
		}
	}
	return cleaned
}

func containsIPv6Literal(s string) bool {
	if strings.Count(s, ":") < 2 {
		return false
	}
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ' ', '\t', '\r', '\n', ',', ';', '=', '(', ')', '{', '}', '<', '>', '"', '\'', '/',
			'：', '，', '；', '（', '）':
			return true
		default:
			return unicode.IsSpace(r)
		}
	})
	for _, rawTok := range tokens {
		tok := strings.Trim(rawTok, ".,;!?()<>\"'")
		if isIPv6Token(tok) {
			return true
		}
		// Handle label-prefixed tokens such as "ip:2001:db8::1", "addr:::1", or "host:[::1]:443".
		if idx := strings.IndexByte(tok, ':'); idx > 0 && idx+1 < len(tok) {
			if isIPv6Token(tok[idx+1:]) {
				return true
			}
		}
	}
	return false
}

func isIPv6Token(tok string) bool {
	if strings.Count(tok, ":") < 2 {
		return false
	}
	if strings.HasPrefix(tok, "[") {
		if host, _, err := net.SplitHostPort(tok); err == nil {
			tok = host
		} else if end := strings.IndexByte(tok, ']'); end > 1 {
			tok = tok[1:end]
		}
	}
	if zoneIdx := strings.IndexByte(tok, '%'); zoneIdx > 0 {
		tok = tok[:zoneIdx]
	}
	if isValidIPv6Address(tok) {
		return true
	}
	// Tolerate a single trailing colon delimiter (e.g. "IP ::1: blocked") without
	// breaking compressed trailing "::" addresses such as "2001:db8::".
	if strings.HasSuffix(tok, ":") && !strings.HasSuffix(tok, "::") {
		return isValidIPv6Address(strings.TrimSuffix(tok, ":"))
	}
	return false
}

func isValidIPv6Address(candidate string) bool {
	return strings.Count(candidate, ":") >= 2 && net.ParseIP(candidate) != nil
}

// APIKeyOwnerRestorer is an optional APIKeyRepository extension that executes
// a single atomic conditional UPDATE to restore a subsite-owner-disabled API key,
// closing the read-then-write TOCTOU window against concurrent super-admin or
// platform risk-control locks.
type APIKeyOwnerRestorer interface {
	RestoreSubsiteOwnerDisabledKeyAtomic(
		ctx context.Context,
		keyID, userID, subsiteID int64,
		nextStatus string,
	) (bool, error)
}

// APIKeyOwnerDisabler is an optional APIKeyRepository extension that executes
// a single atomic conditional UPDATE applying a subsite-owner disable. The row
// predicate (status active, or already disabled by this same subsite owner)
// closes the read-then-write TOCTOU window against a concurrent super-admin or
// platform risk-control lock, mirroring APIKeyOwnerRestorer.
type APIKeyOwnerDisabler interface {
	DisableSubsiteOwnerAPIKeyAtomic(
		ctx context.Context,
		keyID, userID, subsiteID int64,
		reason string,
		disabledAt time.Time,
	) (bool, error)
}

func isAPIKeyRiskDisabled(k *APIKey) bool {
	if k == nil {
		return false
	}
	if k.DisabledByScope == APIKeyDisabledByScopePlatformRisk {
		return true
	}
	if k.ID > 0 {
		if _, ok := APIKeyRiskInfoFor(k.ID); ok {
			return true
		}
	}
	return false
}

// CanSubsiteOwnerRestoreAPIKey reports whether a subsite owner is permitted to
// restore key k, along with an optional machine-readable block reason for UI display.
// Fail-closed: only keys explicitly disabled by THIS subsite's owner (and not
// platform/risk-locked) may be restored.
func CanSubsiteOwnerRestoreAPIKey(subsiteID int64, k *APIKey) (canRestore bool, blockedReason string) {
	if k == nil || subsiteID <= 0 {
		return false, ""
	}
	if k.TeamID != nil && *k.TeamID > 0 {
		if k.Status == StatusAPIKeyDisabled || k.Status == StatusAPIKeyInactive {
			return false, APIKeyRestoreBlockedReasonPlatformLocked
		}
		return false, ""
	}
	if k.Status == StatusAPIKeyDisabled {
		if k.DisabledByScope == APIKeyDisabledByScopeSubsiteOwner &&
			k.DisabledBySubsiteID != nil && *k.DisabledBySubsiteID == subsiteID &&
			!isAPIKeyRiskDisabled(k) {
			return true, ""
		}
		return false, APIKeyRestoreBlockedReasonPlatformLocked
	}
	if k.Status == StatusAPIKeyInactive {
		// Inactive keys are either user self-paused or gateway risk-disabled;
		// subsite owners cannot override them via the owner restore endpoint.
		return false, APIKeyRestoreBlockedReasonPlatformLocked
	}
	return false, ""
}

// DisableOwnerUserAPIKeyWithReason disables a downstream subsite user's personal
// API key and persists the sanitized reason & subsite-owner scope metadata.
// Fail-closed guard: refuses to overwrite an existing super-admin, platform-risk,
// or legacy non-subsite-owner disable lock.
func (s *SubsiteConsoleService) DisableOwnerUserAPIKeyWithReason(
	ctx context.Context,
	subsite *Subsite,
	targetUserID, keyID int64,
	rawReason string,
) (string, error) {
	repo := s.repo()
	if repo == nil || s.apiKeyRepo == nil || subsite == nil {
		return "", ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return "", err
	}
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return "", err
	}
	key, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return "", err
	}
	if key == nil || key.UserID != targetUserID || (key.TeamID != nil && *key.TeamID > 0) {
		return "", ErrAPIKeyNotFound
	}

	// Security guard: NEVER allow a subsite owner to overwrite a super-admin,
	// legacy, other-subsite, or platform-risk lock (which would let them later
	// call /restore on a platform-locked key), nor a user-self-paused inactive key
	// (which would let them subsequently force-reactivate it via /restore).
	if isAPIKeyRiskDisabled(key) {
		return "", ErrSubsiteAPIKeyLockedByPlatform
	}
	if key.Status == StatusAPIKeyDisabled {
		if key.DisabledByScope != APIKeyDisabledByScopeSubsiteOwner ||
			key.DisabledBySubsiteID == nil || *key.DisabledBySubsiteID != subsite.ID {
			return "", ErrSubsiteAPIKeyLockedByPlatform
		}
	}
	if key.Status == StatusAPIKeyInactive {
		return "", ErrSubsiteAPIKeyInactiveByUser
	}

	cleanReason := SanitizeAPIKeyDisableReason(rawReason)
	now := time.Now().UTC()
	subID := subsite.ID

	if atomicDisabler, ok := s.apiKeyRepo.(APIKeyOwnerDisabler); ok && atomicDisabler != nil {
		disabled, err := atomicDisabler.DisableSubsiteOwnerAPIKeyAtomic(
			ctx, key.ID, targetUserID, subID, cleanReason, now,
		)
		if err != nil {
			return "", err
		}
		if !disabled {
			return "", ErrSubsiteAPIKeyLockedByPlatform
		}
	} else {
		key.Status = StatusAPIKeyDisabled
		key.DisabledByScope = APIKeyDisabledByScopeSubsiteOwner
		key.DisabledBySubsiteID = &subID
		key.DisableReason = cleanReason
		key.DisabledAt = &now

		if err := s.apiKeyRepo.Update(ctx, key, APIKeyUpdateFields{Status: true, DisableMetadata: true}); err != nil {
			return "", err
		}
	}
	if s.authCache != nil {
		if key.KeyHash != "" {
			s.authCache.InvalidateAuthCacheByHash(ctx, key.KeyHash)
		} else {
			s.authCache.InvalidateAuthCacheForAPIKey(ctx, key)
		}
		s.authCache.InvalidateAuthCacheByUserID(ctx, targetUserID)
	}
	return cleanReason, nil
}

// RestoreOwnerUserAPIKey restores a subsite user's API key that was disabled
// by this subsite's owner, clearing disable metadata and invalidating auth caches.
// Fail-closed: rejects keys disabled by super-admin, platform risk control,
// legacy records without scope, another subsite, or non-disabled keys.
func (s *SubsiteConsoleService) RestoreOwnerUserAPIKey(
	ctx context.Context,
	subsite *Subsite,
	targetUserID, keyID int64,
) (string, error) {
	repo := s.repo()
	if repo == nil || s.apiKeyRepo == nil || subsite == nil {
		return "", ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return "", err
	}
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return "", err
	}
	key, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return "", err
	}
	if key == nil || key.UserID != targetUserID || (key.TeamID != nil && *key.TeamID > 0) {
		return "", ErrAPIKeyNotFound
	}

	canRestore, _ := CanSubsiteOwnerRestoreAPIKey(subsite.ID, key)
	if !canRestore {
		return "", ErrSubsiteAPIKeyRestoreForbidden
	}

	nextStatus := StatusAPIKeyActive
	if key.IsExpired() {
		nextStatus = StatusAPIKeyExpired
	} else if key.IsQuotaExhausted() {
		nextStatus = StatusAPIKeyQuotaExhausted
	}

	if atomicRestorer, ok := s.apiKeyRepo.(APIKeyOwnerRestorer); ok && atomicRestorer != nil {
		restored, err := atomicRestorer.RestoreSubsiteOwnerDisabledKeyAtomic(
			ctx, key.ID, targetUserID, subsite.ID, nextStatus,
		)
		if err != nil {
			return "", err
		}
		if !restored {
			return "", ErrSubsiteAPIKeyRestoreForbidden
		}
	} else {
		key.Status = nextStatus
		key.DisabledByScope = APIKeyDisabledByScopeNone
		key.DisabledBySubsiteID = nil
		key.DisableReason = ""
		key.DisabledAt = nil

		if err := s.apiKeyRepo.Update(ctx, key, APIKeyUpdateFields{Status: true, DisableMetadata: true}); err != nil {
			return "", err
		}
	}
	if s.authCache != nil {
		if key.KeyHash != "" {
			s.authCache.InvalidateAuthCacheByHash(ctx, key.KeyHash)
		} else {
			s.authCache.InvalidateAuthCacheForAPIKey(ctx, key)
		}
		s.authCache.InvalidateAuthCacheByUserID(ctx, targetUserID)
	}
	return nextStatus, nil
}
