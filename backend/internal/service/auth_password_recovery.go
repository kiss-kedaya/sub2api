package service

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

var (
	ErrOAuthEmailPasswordResetUnavailable = infraerrors.Forbidden(
		"OAUTH_EMAIL_PASSWORD_RESET_UNAVAILABLE",
		"email-verified password setup is only available for OAuth-registered accounts with a real email",
	)
	ErrAdminPasswordResetSelfTarget = infraerrors.BadRequest(
		"ADMIN_PASSWORD_RESET_SELF_TARGET",
		"cannot send a password reset link to yourself",
	)
	ErrAdminPasswordResetAdminTarget = infraerrors.BadRequest(
		"ADMIN_PASSWORD_RESET_ADMIN_TARGET",
		"cannot send a password reset link to an administrator account",
	)
	ErrAdminPasswordResetEmailUnsendable = infraerrors.BadRequest(
		"EMAIL_UNSENDABLE",
		"target account does not have a real deliverable email address",
	)
)

const (
	oauthPasswordSetCodeExpiresMinutes = 15
	oauthPasswordSetCodeCooldownSec    = 60
	adminPasswordResetExpiresMinutes   = 30
)

// OAuthPasswordSetCodeResult describes a delivered email OTP for setting a
// logged-in OAuth user's local password.
type OAuthPasswordSetCodeResult struct {
	EmailMasked      string `json:"email_masked"`
	ExpiresInMinutes int    `json:"expires_in_minutes"`
	CooldownSeconds  int    `json:"cooldown_seconds"`
}

// AdminSendPasswordResetLinkResult describes a delivered admin-issued one-time
// password reset email. Plaintext reset URLs and tokens are NEVER included.
type AdminSendPasswordResetLinkResult struct {
	UserID           int64  `json:"user_id"`
	EmailMasked      string `json:"email_masked"`
	ExpiresInMinutes int    `json:"expires_in_minutes"`
}

// IsOAuthVerifiedEmailUser reports whether user is an active, non-admin,
// main-site account created via a third-party OAuth provider with a real
// (non-synthetic, non-reserved) deliverable email address.
//
// Security invariant: email-registered accounts (signup_source="" / "email")
// are deliberately excluded so disabling registration email verification
// (email_verify_enabled=false) never opens unverified-email takeover paths.
func IsOAuthVerifiedEmailUser(user *User) bool {
	if user == nil || user.IsAdmin() || !user.IsActive() || user.DeletedAt != nil {
		return false
	}
	if user.SubsiteID != nil && *user.SubsiteID > 0 {
		return false
	}
	if !apiKeyOAuthSignupSource(user.SignupSource) {
		return false
	}
	return isDeliverableRealEmail(user.Email)
}

func isDeliverableRealEmail(raw string) bool {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" || len(normalized) > 255 {
		return false
	}
	addr, err := mail.ParseAddress(normalized)
	if err != nil || addr == nil || !strings.EqualFold(addr.Address, normalized) {
		return false
	}
	atIdx := strings.LastIndex(normalized, "@")
	if atIdx < 1 || atIdx >= len(normalized)-1 {
		return false
	}
	domain := normalized[atIdx+1:]
	if domain == "" || domain == "localhost" || !strings.Contains(domain, ".") ||
		strings.HasSuffix(domain, ".local") || strings.HasSuffix(domain, ".invalid") {
		return false
	}
	if IsSyntheticConnectEmail(normalized) || isReservedEmail(normalized) {
		return false
	}
	return true
}

// IsOAuthEmailPasswordResetEligible reports whether the user can set or reset
// their local password via an email OTP sent to their own OAuth-verified inbox.
func (s *AuthService) IsOAuthEmailPasswordResetEligible(ctx context.Context, user *User) bool {
	if s == nil || s.emailService == nil || !IsOAuthVerifiedEmailUser(user) {
		return false
	}
	sendCtx := WithoutSubsiteTenant(ctx)
	_, err := s.emailService.GetSMTPConfig(sendCtx)
	return err == nil
}

// SendOAuthPasswordSetCode sends a purpose-isolated 6-digit verification code
// to a logged-in OAuth user's verified email address for setting a local password.
func (s *AuthService) SendOAuthPasswordSetCode(ctx context.Context, userID int64, locale ...string) (*OAuthPasswordSetCodeResult, error) {
	if s == nil || s.userRepo == nil || s.emailService == nil {
		return nil, ErrServiceUnavailable
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, ErrServiceUnavailable
	}
	if !IsOAuthVerifiedEmailUser(user) {
		return nil, ErrOAuthEmailPasswordResetUnavailable
	}
	sendCtx := WithoutSubsiteTenant(ctx)
	if _, cfgErr := s.emailService.GetSMTPConfig(sendCtx); cfgErr != nil {
		if errors.Is(cfgErr, subemail.ErrEmailNotConfigured) {
			return nil, subemail.ErrEmailNotConfigured
		}
		return nil, ErrServiceUnavailable
	}

	siteName := defaultSiteName
	if s.settingService != nil {
		if name := strings.TrimSpace(s.settingService.GetSiteName(sendCtx)); name != "" {
			siteName = name
		}
	}
	if err := s.emailService.SendPasswordSetVerifyCode(sendCtx, user.ID, user.Email, siteName, subemail.FirstEmailLocale(locale)); err != nil {
		return nil, err
	}
	return &OAuthPasswordSetCodeResult{
		EmailMasked:      MaskEmail(user.Email),
		ExpiresInMinutes: oauthPasswordSetCodeExpiresMinutes,
		CooldownSeconds:  oauthPasswordSetCodeCooldownSec,
	}, nil
}

// SetPasswordByEmailCode verifies the purpose-isolated email OTP for a logged-in
// OAuth user, sets a new local password, revokes personal API keys (uak_) and
// active sessions, and clears any login lockout.
func (s *AuthService) SetPasswordByEmailCode(ctx context.Context, userID int64, verifyCode, newPassword string) error {
	if s == nil || s.userRepo == nil || s.emailService == nil {
		return ErrServiceUnavailable
	}
	if utf8.RuneCountInString(newPassword) < 8 {
		return infraerrors.BadRequest("PASSWORD_TOO_SHORT", "password must be at least 8 characters")
	}
	if len(newPassword) > 72 {
		return infraerrors.BadRequest("PASSWORD_TOO_LONG", "password must not exceed 72 bytes")
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return ErrUserNotFound
		}
		return ErrServiceUnavailable
	}
	if !IsOAuthVerifiedEmailUser(user) {
		return ErrOAuthEmailPasswordResetUnavailable
	}

	if err := s.emailService.VerifyPasswordSetCode(ctx, user.ID, user.Email, verifyCode); err != nil {
		return err
	}

	hashedPassword, err := s.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	// Persist password update atomically with an email/status/role/tenant
	// precondition AND personal API key (uak_) deletion in a single DB transaction
	// so concurrent email replacement cannot apply an old-email OTP to a newly bound
	// email and a DB outage can never commit a password while leaving uak_ valid.
	if s.entClient != nil {
		if err := s.commitOAuthPasswordAndRevokePersonalKeyTx(ctx, user.ID, user.Email, hashedPassword); err != nil {
			return err
		}
	} else {
		// Unit-test path without entClient: re-check verified email snapshot before update.
		freshUser, reloadErr := s.userRepo.GetByID(ctx, user.ID)
		if reloadErr != nil {
			return ErrServiceUnavailable
		}
		if !IsOAuthVerifiedEmailUser(freshUser) || !strings.EqualFold(strings.TrimSpace(freshUser.Email), strings.TrimSpace(user.Email)) {
			return ErrUserSecurityStateChanged
		}
		freshUser.PasswordHash = hashedPassword
		freshUser.TokenVersion++
		if err := s.userRepo.Update(ctx, freshUser, UserUpdateFields{PasswordHash: true}); err != nil {
			logger.LegacyPrintf("service.auth", "[Auth] Database error setting OAuth user password for user %d: %v", user.ID, err)
			return ErrServiceUnavailable
		}
	}

	// Revoke uak_ (cache eviction / non-ent fallback) BEFORE Redis token revocation
	// inside a bounded non-cancellable context so an immediate client disconnect
	// cannot abort security revocations.
	revokeCtx, cancelRevoke := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelRevoke()
	s.RevokePersonalAPIKeyQuietly(revokeCtx, user.ID, "oauth email password set")
	if err := s.RevokeAllUserTokens(revokeCtx, user.ID); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Failed to revoke sessions after OAuth password set for user %d: %v", user.ID, err)
	}
	_ = s.ClearLoginLockout(revokeCtx, user.Email)
	return nil
}

func (s *AuthService) commitOAuthPasswordAndRevokePersonalKeyTx(
	ctx context.Context,
	userID int64,
	verifiedEmail string,
	hashedPassword string,
) error {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return ErrServiceUnavailable
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Client().ExecContext(
		ctx,
		`UPDATE users
		    SET password_hash = $1, updated_at = $2
		  WHERE id = $3
		    AND LOWER(email) = LOWER($4)
		    AND status = $5
		    AND deleted_at IS NULL
		    AND role <> $6
		    AND subsite_id IS NULL`,
		hashedPassword, time.Now().UTC(), userID, strings.TrimSpace(verifiedEmail), StatusActive, RoleAdmin,
	)
	if err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Conditional password update failed for user %d: %v", userID, err)
		return ErrServiceUnavailable
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return ErrServiceUnavailable
	}
	if affected == 0 {
		return ErrUserSecurityStateChanged
	}

	if _, err := tx.Client().ExecContext(
		ctx,
		`DELETE FROM user_personal_api_keys WHERE user_id = $1`,
		userID,
	); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Atomic personal API key deletion failed for user %d: %v", userID, err)
		return ErrServiceUnavailable
	}

	if err := tx.Commit(); err != nil {
		logger.LegacyPrintf("service.auth", "[Auth] Commit OAuth password update failed for user %d: %v", userID, err)
		return ErrServiceUnavailable
	}
	return nil
}

// AdminSendPasswordResetLink sends a one-time, admin-issued password reset link
// solely via email to targetUserID. Never returns the reset URL or token.
func (s *AuthService) AdminSendPasswordResetLink(
	ctx context.Context,
	actorAdminID int64,
	targetUserID int64,
	locale ...string,
) (*AdminSendPasswordResetLinkResult, error) {
	if s == nil || s.userRepo == nil || s.emailService == nil || s.settingService == nil {
		return nil, ErrServiceUnavailable
	}
	if targetUserID <= 0 {
		return nil, ErrUserNotFound
	}
	if actorAdminID > 0 && actorAdminID == targetUserID {
		return nil, ErrAdminPasswordResetSelfTarget
	}

	user, err := s.userRepo.GetByID(ctx, targetUserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, ErrServiceUnavailable
	}
	if user == nil || !user.IsActive() || user.DeletedAt != nil {
		return nil, ErrUserNotFound
	}
	if user.IsAdmin() {
		return nil, ErrAdminPasswordResetAdminTarget
	}
	if !isDeliverableRealEmail(user.Email) {
		return nil, ErrAdminPasswordResetEmailUnsendable
	}

	sendCtx := WithoutSubsiteTenant(ctx)
	var siteName string
	var resetURLBase string

	if user.SubsiteID != nil && *user.SubsiteID > 0 {
		if s.subsiteService == nil {
			return nil, ErrServiceUnavailable
		}
		tenant, ok := s.subsiteService.GetActiveTenantByID(ctx, *user.SubsiteID)
		if !ok || tenant == nil || !tenant.IsActive() {
			return nil, infraerrors.BadRequest("SUBSITE_ORIGIN_UNAVAILABLE", "target user's subsite is not active")
		}
		domain := strings.TrimSpace(tenant.Domain)
		if domain == "" {
			return nil, infraerrors.BadRequest("SUBSITE_ORIGIN_UNAVAILABLE", "no active subsite domain configured for reset link")
		}
		sendCtx = WithSubsiteTenant(WithoutSubsiteTenant(ctx), tenant)
		siteName = strings.TrimSpace(tenant.DisplayName())
		if siteName == "" {
			siteName = domain
		}
		resetURLBase = fmt.Sprintf("https://%s/reset-password", domain)
	} else {
		frontendBaseURL := strings.TrimSuffix(strings.TrimSpace(s.settingService.GetFrontendURL(sendCtx)), "/")
		if frontendBaseURL == "" {
			return nil, infraerrors.InternalServer("FRONTEND_URL_NOT_CONFIGURED", "frontend_url is not configured")
		}
		siteName = strings.TrimSpace(s.settingService.GetSiteName(sendCtx))
		if siteName == "" {
			siteName = defaultSiteName
		}
		resetURLBase = frontendBaseURL + "/reset-password"
	}

	if _, cfgErr := s.emailService.GetSMTPConfig(sendCtx); cfgErr != nil {
		if errors.Is(cfgErr, subemail.ErrEmailNotConfigured) {
			return nil, subemail.ErrEmailNotConfigured
		}
		return nil, ErrServiceUnavailable
	}

	if err := s.emailService.SendAdminPasswordResetLink(sendCtx, user.ID, user.Email, siteName, resetURLBase, subemail.FirstEmailLocale(locale)); err != nil {
		return nil, err
	}

	logger.LegacyPrintf("service.auth", "[Auth] Admin %d sent one-time password reset link to user %d (%s)",
		actorAdminID, user.ID, logredact.MaskEmail(user.Email))

	return &AdminSendPasswordResetLinkResult{
		UserID:           user.ID,
		EmailMasked:      MaskEmail(user.Email),
		ExpiresInMinutes: adminPasswordResetExpiresMinutes,
	}, nil
}
