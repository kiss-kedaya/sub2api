package totp

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	// FactorTOTP and FactorPasskey match service.Factor values for cross-package parity.
	FactorTOTP    = "totp"
	FactorPasskey = "passkey"

	// RoleAdmin matches service.RoleAdmin.
	RoleAdmin = "admin"

	// DefaultSiteName matches service.defaultSiteName.
	DefaultSiteName = "AI API Gateway"
)

// Domain-local error definitions matching the shared ApplicationError wire
// codes so errors.Is checks match seamlessly across package boundaries.
var (
	ErrPasswordIncorrect           = infraerrors.BadRequest("PASSWORD_INCORRECT", "current password is incorrect")
	ErrUserSecurityStateChanged    = infraerrors.Conflict("USER_SECURITY_STATE_CHANGED", "user security state changed; refresh and retry")
	ErrServiceUnavailable          = infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable")
	ErrEmailNotConfigured          = infraerrors.ServiceUnavailable("EMAIL_NOT_CONFIGURED", "email service not configured")
	ErrAdmin2FAApprovalUnavailable = infraerrors.ServiceUnavailable("ADMIN_2FA_APPROVAL_UNAVAILABLE", "server authorization is unavailable")

	ErrCryptoTotpRequired    = infraerrors.Forbidden("CRYPTO_TOTP_REQUIRED", "a fresh six-digit payment TOTP code is required")
	ErrCryptoTotpNotSetup    = infraerrors.Forbidden("CRYPTO_TOTP_NOT_SETUP", "bind TOTP before performing payment operations")
	ErrCryptoTotpReplayed    = infraerrors.Conflict("CRYPTO_TOTP_REPLAYED", "this verification code or setup token has already been used")
	ErrCryptoTotpRateLimited = infraerrors.TooManyRequests("CRYPTO_TOTP_RATE_LIMITED", "too many payment verification attempts")
	ErrCryptoTotpUnavailable = infraerrors.ServiceUnavailable("CRYPTO_TOTP_REQUIRED", "payment verification unavailable")
	ErrCryptoAdminRequired   = infraerrors.Forbidden("CRYPTO_ADMIN_REQUIRED", "an active administrator JWT session is required")
)

// UserAccount holds the minimal user fields required for TOTP operations.
type UserAccount struct {
	ID                  int64
	Email               string
	Role                string
	Active              bool
	Admin               bool
	Deleted             bool
	SubsiteID           *int64
	OAuthVerifiedEmail  bool
	TotpEnabled         bool
	TotpEnabledAt       *time.Time
	TotpSecretEncrypted *string
	CheckPassword       func(password string) bool
	// Original carries the host user object (e.g. *service.User) for callers that
	// need the exact verified snapshot without performing a second repository read.
	Original any
}

// IsAdmin reports whether the account has administrator privileges.
func (u *UserAccount) IsAdmin() bool {
	return u != nil && (u.Admin || u.Role == RoleAdmin)
}

// IsActive reports whether the account is active.
func (u *UserAccount) IsActive() bool {
	return u != nil && u.Active
}

// VerifyPassword delegates to the attached password verifier.
func (u *UserAccount) VerifyPassword(password string) bool {
	if u == nil || u.CheckPassword == nil {
		return false
	}
	return u.CheckPassword(password)
}

// UserReader is the narrow user lookup port required by TotpService.
type UserReader interface {
	GetByID(ctx context.Context, id int64) (*UserAccount, error)
}

// AtomicBinder optionally implemented by UserReader for conditional TOTP binding.
type AtomicBinder interface {
	BindTotpIfDisabled(ctx context.Context, userID int64, encryptedSecret string) error
}

// RoleConditionalDisabler optionally implemented by UserReader for atomic TOTP disable.
type RoleConditionalDisabler interface {
	DisableTotpWithExpectedRole(ctx context.Context, userID int64, expectedRole string, expectedSecret *string) error
}

// LoginSession represents a pending 2FA login session inside package totp.
type LoginSession struct {
	UserID             int64
	Email              string
	TokenExpiry        time.Time
	PendingOAuthBind   *PendingOAuthBindLoginSession
	SubsiteHandoff     *SubsiteOAuthHandoffSession
	RequiredFactors    []string
	PassedFactors      []string
	Decoy              bool
	DecoyPasswordProbe string
	DecoyScope         int64
	DecoyAccountID     int64
}

// Cache defines the narrow cache port required by TotpService.
type Cache interface {
	GetSetupSession(ctx context.Context, userID int64) (*TotpSetupSession, error)
	SetSetupSession(ctx context.Context, userID int64, session *TotpSetupSession, ttl time.Duration) error
	DeleteSetupSession(ctx context.Context, userID int64) error

	GetLoginSession(ctx context.Context, tempToken string) (*LoginSession, error)
	SetLoginSession(ctx context.Context, tempToken string, session *LoginSession, ttl time.Duration) error
	DeleteLoginSession(ctx context.Context, tempToken string) error

	IncrementVerifyAttempts(ctx context.Context, userID int64) (int, error)
	GetVerifyAttempts(ctx context.Context, userID int64) (int, error)
	ClearVerifyAttempts(ctx context.Context, userID int64) error

	SetStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor string, ttl time.Duration) error
	HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor string) (bool, error)
	StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor string) (time.Duration, bool, error)

	MarkLoginCodeUsed(ctx context.Context, userID int64, codeDigest string, ttl time.Duration) (bool, error)
}

// StepUpGrantRevoker optionally implemented by Cache to revoke step-up grants across sessions.
type StepUpGrantRevoker interface {
	RevokeStepUpGrantsForUser(ctx context.Context, userID int64, sessionKeys []string) (int64, error)
}

// SettingsReader is the narrow settings lookup port required by TotpService.
type SettingsReader interface {
	IsTotpEnabled(ctx context.Context) bool
	IsEmailVerifyEnabled(ctx context.Context) bool
	IsEmailVerifyEnabledChecked(ctx context.Context) (bool, error)
	GetSiteName(ctx context.Context) string
}

// EmailVerifier abstracts email verification code checking and tenant SMTP readiness check.
type EmailVerifier interface {
	VerifyCode(ctx context.Context, email, code string) error
	HasSMTPConfigCheck() bool
	CheckSMTPConfig(ctx context.Context) error
}

// EmailQueue enqueues asynchronous verification code emails with subsite propagation.
type EmailQueue interface {
	EnqueueVerifyCodeWithSubsite(subsiteID int64, email, siteName string, locale ...string) error
}

// CryptoSecurity abstracts payment/risk TOTP controls so package totp stays decoupled
// from CryptoSecurityService in package service.
type CryptoSecurity interface {
	Ready() bool
	Digest(purpose string, userID int64, value string) string
	CurrentAdmin(ctx context.Context, userID int64) (*UserAccount, error)
	Limit(ctx context.Context, userID int64, action string, max int, ttl time.Duration) error
	LockSetup(ctx context.Context, userID int64) (func(), error)
	Consume(ctx context.Context, userID int64, counter int64, code string) error
	VerifyAdminRiskUser(ctx context.Context, userID int64, code string) (*UserAccount, error)
}

// PersonalAPIKeyRevoker revokes user personal API keys (uak_) on 2FA disable/reset.
type PersonalAPIKeyRevoker interface {
	Delete(ctx context.Context, userID int64) (bool, error)
}

// UnconditionalPersonalAPIKeyRevoker revokes personal API keys regardless of status.
type UnconditionalPersonalAPIKeyRevoker interface {
	Revoke(ctx context.Context, userID int64) (bool, error)
}

// SubsiteTenantInfo captures the active subsite tenant fields needed for issuer/email routing.
type SubsiteTenantInfo struct {
	ID          int64
	DisplayName string
	Active      bool
	// AttachToContext re-attaches the host subsite tenant to ctx when checking SMTP config.
	AttachToContext func(ctx context.Context) context.Context
}

// SubsiteResolver resolves active subsite tenants by ID.
type SubsiteResolver interface {
	GetActiveTenantByID(ctx context.Context, subsiteID int64) (*SubsiteTenantInfo, bool)
}

// RuntimeHooks injects host-level callbacks for context tenant handling, grant revocation,
// and server-CLI admin approval consumption.
type RuntimeHooks struct {
	SubsiteTenantFromContext     func(ctx context.Context) (*SubsiteTenantInfo, bool)
	WithoutSubsiteTenant         func(ctx context.Context) context.Context
	RevokeTwoFactorGrantsQuietly func(ctx context.Context, userID int64)
	ActiveSessionFamilyIDs       func(ctx context.Context, userID int64) []string
	ConsumeAdminApproval         func(ctx context.Context, userID int64, code string) (*UserAccount, error)
	ResolveSubsite               func() SubsiteResolver
}

// SetRuntimeHooks attaches optional host runtime hooks to TotpService.
func (s *TotpService) SetRuntimeHooks(hooks RuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

// ValidFactor reports whether factor is a supported 2FA factor name.
func ValidFactor(factor string) bool {
	return factor == FactorTOTP || factor == FactorPasskey
}

// HasFactor reports whether target appears in factors.
func HasFactor(factors []string, target string) bool {
	for _, f := range factors {
		if f == target {
			return true
		}
	}
	return false
}

// MissingFactors returns factors in required that are not yet in satisfied (preserving order).
func MissingFactors(required, satisfied []string) []string {
	if len(required) == 0 {
		return nil
	}
	missing := make([]string, 0, len(required))
	for _, factor := range required {
		if !HasFactor(satisfied, factor) {
			missing = append(missing, factor)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return missing
}

// SortFactorsForChallenge orders factors deterministically: TOTP first, Passkey second.
func SortFactorsForChallenge(factors []string) []string {
	if len(factors) < 2 {
		return factors
	}
	rank := func(factor string) int {
		switch factor {
		case FactorTOTP:
			return 0
		case FactorPasskey:
			return 1
		default:
			return 2
		}
	}
	sorted := append([]string(nil), factors...)
	sort.SliceStable(sorted, func(i, j int) bool { return rank(sorted[i]) < rank(sorted[j]) })
	return sorted
}

func mapCryptoTotpError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrTotpNotSetup):
		return ErrCryptoTotpNotSetup
	case errors.Is(err, ErrTotpTooManyAttempts):
		return ErrCryptoTotpRateLimited
	case errors.Is(err, ErrTotpInvalidCode), errors.Is(err, ErrTotpSetupExpired):
		return ErrCryptoTotpRequired
	case errors.Is(err, ErrTotpAlreadyEnabled), errors.Is(err, ErrTotpCodeReplayed):
		return ErrCryptoTotpReplayed
	case errors.Is(err, ErrTotpUnavailable):
		return ErrCryptoTotpUnavailable
	case errors.Is(err, ErrCryptoTotpRequired), errors.Is(err, ErrCryptoTotpReplayed), errors.Is(err, ErrCryptoTotpUnavailable):
		return err
	default:
		return ErrCryptoTotpUnavailable
	}
}

func firstEmailLocale(locales []string) string {
	for _, locale := range locales {
		if trimmed := strings.TrimSpace(locale); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
