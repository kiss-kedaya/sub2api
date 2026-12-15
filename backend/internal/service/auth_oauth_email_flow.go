package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

func normalizeOAuthSignupSource(signupSource string) string {
	signupSource = strings.TrimSpace(strings.ToLower(signupSource))
	switch signupSource {
	case "", "email":
		return "email"
	case "linuxdo", "wechat", "oidc", "github", "google", "dingtalk":
		return signupSource
	default:
		return "email"
	}
}

// SendPendingOAuthVerifyCode sends a local verification code for pending OAuth
// account-creation flows without relying on the public registration gate.
func (s *AuthService) SendPendingOAuthVerifyCode(ctx context.Context, email string, locale ...string) (*SendVerifyCodeResult, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" {
		return nil, ErrEmailVerifyRequired
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return nil, ErrEmailVerifyRequired
	}
	if isReservedEmail(email) {
		return nil, ErrEmailReserved
	}
	if s == nil || s.emailService == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
		return nil, err
	}

	siteName := defaultSiteName
	if s.settingService != nil {
		siteName = s.settingService.GetSiteName(ctx)
	}
	if err := s.emailService.SendVerifyCode(ctx, email, siteName, subemail.FirstEmailLocale(locale)); err != nil {
		return nil, err
	}
	return &SendVerifyCodeResult{
		Countdown: int(subemail.VerifyCodeCooldown / time.Second),
	}, nil
}

func (s *AuthService) validateOAuthRegistrationInvitation(ctx context.Context, invitationCode string) (*RedeemCode, error) {
	if s == nil || s.settingService == nil || !s.settingService.IsInvitationCodeEnabled(ctx) {
		return nil, nil
	}
	if s.redeemRepo == nil && s.oauthEmailFlowClient(ctx) == nil {
		return nil, ErrServiceUnavailable
	}

	invitationCode = strings.TrimSpace(invitationCode)
	if invitationCode == "" {
		return nil, ErrInvitationCodeRequired
	}

	redeemCode, err := s.loadOAuthRegistrationInvitation(ctx, invitationCode)
	if err != nil {
		return nil, ErrInvitationCodeInvalid
	}
	if redeemCode.Type != RedeemTypeInvitation || !redeemCode.CanUse() {
		return nil, ErrInvitationCodeInvalid
	}
	return redeemCode, nil
}

// VerifyOAuthEmailCode verifies the locally entered email verification code for
// third-party signup and binding flows. This is intentionally independent from
// the global registration email verification toggle.
func (s *AuthService) VerifyOAuthEmailCode(ctx context.Context, email, verifyCode string) error {
	email = strings.TrimSpace(strings.ToLower(email))
	verifyCode = strings.TrimSpace(verifyCode)

	if email == "" {
		return ErrEmailVerifyRequired
	}
	if verifyCode == "" {
		return ErrEmailVerifyRequired
	}
	if s == nil || s.emailService == nil {
		return ErrServiceUnavailable
	}
	return s.emailService.VerifyCode(ctx, email, verifyCode)
}

// RegisterOAuthEmailAccount creates a local account from a third-party first
// login after the user has verified a local email address.
func (s *AuthService) RegisterOAuthEmailAccount(
	ctx context.Context,
	email string,
	password string,
	verifyCode string,
	invitationCode string,
	signupSource string,
) (*TokenPair, *User, error) {
	if s == nil {
		return nil, nil, ErrServiceUnavailable
	}
	if s.settingService == nil || (!s.settingService.IsRegistrationEnabled(ctx) && !s.canBypassRegistrationDisabledForOAuth(ctx, signupSource)) {
		return nil, nil, ErrRegDisabled
	}

	email = strings.TrimSpace(strings.ToLower(email))
	if isReservedEmail(email) {
		return nil, nil, ErrEmailReserved
	}
	if err := s.VerifyOAuthEmailCode(ctx, email, verifyCode); err != nil {
		slog.Error("oauth email register: verify code failed", "email", logredact.MaskEmail(email), "error", err.Error())
		return nil, nil, err
	}

	if _, err := s.validateOAuthRegistrationInvitation(ctx, invitationCode); err != nil {
		slog.Error("oauth email register: invitation failed", "email", logredact.MaskEmail(email), "error", err.Error())
		return nil, nil, err
	}

	// 含 +别名 / Gmail 点号 / FQDN 根点变体归一化：该路径同样发放注册赠额，不能被单个收件箱刷号。
	existsEmail, err := s.existsByEmailOrAlias(ctx, email)
	if err != nil {
		slog.Error("oauth email register: ExistsByEmail failed", "email", logredact.MaskEmail(email), "error", err.Error())
		return nil, nil, ErrServiceUnavailable
	}
	if existsEmail {
		return nil, nil, ErrEmailExists
	}
	if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
		slog.Error("oauth email register: policy rejected", "email", logredact.MaskEmail(email), "error", err.Error())
		return nil, nil, err
	}
	if err := s.validateRegistrationIPLimit(ctx); err != nil {
		slog.Error("oauth email register: ip limit exceeded", "email", logredact.MaskEmail(email), "error", err.Error())
		return nil, nil, err
	}

	hashedPassword, err := s.HashPassword(password)
	if err != nil {
		return nil, nil, fmt.Errorf("hash password: %w", err)
	}

	signupSource = normalizeOAuthSignupSource(signupSource)
	grantPlan := s.resolveSignupGrantPlan(ctx, signupSource)

	user := &User{
		Email:        email,
		PasswordHash: hashedPassword,
		Role:         RoleUser,
		Balance:      grantPlan.Balance,
		Concurrency:  grantPlan.Concurrency,
		Status:       StatusActive,
		SignupSource: signupSource,
	}

	if err := s.createUserWithRegistrationEmailGuard(ctx, user); err != nil {
		switch {
		case errors.Is(err, ErrEmailExists):
			return nil, nil, ErrEmailExists
		case errors.Is(err, ErrEmailSuffixNotAllowed):
			return nil, nil, err
		case errors.Is(err, ErrEmailDomainRegistrationLimit):
			return nil, nil, ErrEmailDomainRegistrationLimit
		case errors.Is(err, ErrRegistrationIPLimitExceeded):
			return nil, nil, ErrRegistrationIPLimitExceeded
		default:
			slog.Error("oauth email register: userRepo.Create failed", "email", logredact.MaskEmail(email), "signup_source", signupSource, "error", err.Error())
			return nil, nil, ErrServiceUnavailable
		}
	}

	tokenPair, err := s.GenerateTokenPair(ctx, user, "")
	if err != nil {
		_ = s.RollbackOAuthEmailAccountCreation(ctx, user.ID, "")
		return nil, nil, fmt.Errorf("generate token pair: %w", err)
	}
	return tokenPair, user, nil
}

// RegisterVerifiedOAuthEmailAccount creates a local account from an OAuth
// provider that has already returned a verified email address.
func (s *AuthService) RegisterVerifiedOAuthEmailAccount(
	ctx context.Context,
	email string,
	password string,
	invitationCode string,
	signupSource string,
) (*TokenPair, *User, error) {
	if s == nil {
		return nil, nil, ErrServiceUnavailable
	}
	if s.settingService == nil || (!s.settingService.IsRegistrationEnabled(ctx) && !s.canBypassRegistrationDisabledForOAuth(ctx, signupSource)) {
		return nil, nil, ErrRegDisabled
	}

	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || len(email) > 255 {
		return nil, nil, ErrEmailVerifyRequired
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return nil, nil, ErrEmailVerifyRequired
	}
	if isReservedEmail(email) {
		return nil, nil, ErrEmailReserved
	}
	if strings.TrimSpace(password) == "" {
		return nil, nil, infraerrors.BadRequest("PASSWORD_REQUIRED", "password is required")
	}
	if _, err := s.validateOAuthRegistrationInvitation(ctx, invitationCode); err != nil {
		return nil, nil, err
	}

	// 与本地注册同口径：同一收件箱的别名变体不能各自建号（该路径也发放注册赠额）。
	existsEmail, err := s.existsByEmailOrAlias(ctx, email)
	if err != nil {
		return nil, nil, ErrServiceUnavailable
	}
	if existsEmail {
		return nil, nil, ErrEmailExists
	}
	if err := s.validateRegistrationEmailQuota(ctx, email); err != nil {
		return nil, nil, err
	}
	if err := s.validateRegistrationIPLimit(ctx); err != nil {
		return nil, nil, err
	}

	hashedPassword, err := s.HashPassword(password)
	if err != nil {
		return nil, nil, fmt.Errorf("hash password: %w", err)
	}

	signupSource = normalizeOAuthSignupSource(signupSource)
	grantPlan := s.resolveSignupGrantPlan(ctx, signupSource)
	var defaultRPMLimit int
	if s.settingService != nil {
		defaultRPMLimit = s.settingService.GetDefaultUserRPMLimit(ctx)
	}
	user := &User{
		Email:        email,
		PasswordHash: hashedPassword,
		Role:         RoleUser,
		Balance:      grantPlan.Balance,
		Concurrency:  grantPlan.Concurrency,
		RPMLimit:     defaultRPMLimit,
		Status:       StatusActive,
		SignupSource: signupSource,
	}

	if err := s.createUserWithRegistrationEmailGuard(ctx, user); err != nil {
		switch {
		case errors.Is(err, ErrEmailExists):
			return nil, nil, ErrEmailExists
		case errors.Is(err, ErrEmailSuffixNotAllowed):
			return nil, nil, err
		case errors.Is(err, ErrEmailDomainRegistrationLimit):
			return nil, nil, ErrEmailDomainRegistrationLimit
		case errors.Is(err, ErrRegistrationIPLimitExceeded):
			return nil, nil, ErrRegistrationIPLimitExceeded
		default:
			return nil, nil, ErrServiceUnavailable
		}
	}

	tokenPair, err := s.GenerateTokenPair(ctx, user, "")
	if err != nil {
		_ = s.RollbackOAuthEmailAccountCreation(ctx, user.ID, "")
		return nil, nil, fmt.Errorf("generate token pair: %w", err)
	}
	return tokenPair, user, nil
}

// FinalizeOAuthEmailAccount applies invitation usage and normal signup bootstrap
// only after the pending OAuth flow has fully reached its last reversible step.
func (s *AuthService) FinalizeOAuthEmailAccount(
	ctx context.Context,
	user *User,
	invitationCode string,
	signupSource string,
	affiliateCode string,
) error {
	if s == nil || user == nil || user.ID <= 0 {
		return ErrServiceUnavailable
	}

	signupSource = normalizeOAuthSignupSource(signupSource)
	invitationRedeemCode, err := s.validateOAuthRegistrationInvitation(ctx, invitationCode)
	if err != nil {
		return err
	}
	if invitationRedeemCode != nil {
		if err := s.useOAuthRegistrationInvitation(ctx, invitationRedeemCode.ID, user.ID); err != nil {
			return ErrInvitationCodeInvalid
		}
	}

	s.updateOAuthSignupSource(ctx, user.ID, signupSource)
	var autoBoundSubsite *Subsite
	if user.SubsiteID == nil {
		if sub, ok := s.resolveAutoBindSubsiteByAffiliateCode(ctx, affiliateCode); ok && sub != nil && sub.OwnerUserID != user.ID && s.subsiteService != nil {
			if repo := s.subsiteService.Repository(); repo != nil {
				bound, bindErr := repo.BindUserSubsiteIfEmpty(ctx, user.ID, sub.ID)
				if bindErr != nil {
					if dbent.TxFromContext(ctx) != nil {
						return bindErr
					}
					slog.Warn("oauth email finalize: auto-bind subsite failed", "user_id", user.ID, "subsite_id", sub.ID, "error", bindErr)
				} else if bound {
					id := sub.ID
					now := time.Now().UTC()
					user.SubsiteID = &id
					user.SubsiteBoundAt = &now
					s.subsiteService.InvalidateUserSubsiteCache(user.ID)
					autoBoundSubsite = sub
				}
			}
		}
	}
	grantPlan := s.resolveSignupGrantPlan(ctx, signupSource)
	if autoBoundSubsite == nil {
		s.assignSubscriptions(ctx, user.ID, grantPlan.Subscriptions, "auto assigned by signup defaults")
	}
	// snapshot user × platform quota（fail-open）
	_ = s.snapshotPlatformQuotaDefaults(ctx, user.ID, &grantPlan)
	s.bindOAuthAffiliate(ctx, user, affiliateCode, autoBoundSubsite)
	return nil
}

// RollbackOAuthEmailAccountCreation removes a partially-created local account
// and restores any invitation code already consumed by that account.
func (s *AuthService) RollbackOAuthEmailAccountCreation(ctx context.Context, userID int64, invitationCode string) error {
	if s == nil || s.userRepo == nil || userID <= 0 {
		return ErrServiceUnavailable
	}
	if err := s.restoreOAuthRegistrationInvitation(ctx, invitationCode, userID); err != nil {
		return err
	}
	if s.settingService != nil && s.settingService.IsRegistrationIPLimitEnabled(ctx) {
		if ipRepo, ok := s.userRepo.(RegistrationIPRepository); ok {
			if err := ipRepo.DeleteRegistrationIPByUserID(ctx, userID); err != nil {
				slog.Warn("oauth rollback: failed to delete registration IP record", "user_id", userID, "error", err)
			}
		}
	}
	if err := s.userRepo.Delete(ctx, userID); err != nil {
		return fmt.Errorf("delete created oauth user: %w", err)
	}
	return nil
}

func (s *AuthService) restoreOAuthRegistrationInvitation(ctx context.Context, invitationCode string, userID int64) error {
	if s == nil || s.settingService == nil || !s.settingService.IsInvitationCodeEnabled(ctx) {
		return nil
	}
	if s.redeemRepo == nil && s.oauthEmailFlowClient(ctx) == nil {
		return ErrServiceUnavailable
	}

	invitationCode = strings.TrimSpace(invitationCode)
	if invitationCode == "" || userID <= 0 {
		return nil
	}

	redeemCode, err := s.loadOAuthRegistrationInvitation(ctx, invitationCode)
	if err != nil {
		if errors.Is(err, ErrRedeemCodeNotFound) {
			return nil
		}
		return fmt.Errorf("load invitation code: %w", err)
	}
	if redeemCode.Type != RedeemTypeInvitation || redeemCode.Status != StatusUsed || redeemCode.UsedBy == nil || *redeemCode.UsedBy != userID {
		return nil
	}

	redeemCode.Status = StatusUnused
	redeemCode.UsedBy = nil
	redeemCode.UsedAt = nil
	if err := s.updateOAuthRegistrationInvitation(ctx, redeemCode); err != nil {
		return fmt.Errorf("restore invitation code: %w", err)
	}
	return nil
}

func (s *AuthService) oauthEmailFlowClient(ctx context.Context) *dbent.Client {
	if s == nil || s.entClient == nil {
		return nil
	}
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return tx.Client()
	}
	return s.entClient
}

func (s *AuthService) loadOAuthRegistrationInvitation(ctx context.Context, invitationCode string) (*RedeemCode, error) {
	normalized := NormalizeRedeemCode(invitationCode)
	if client := s.oauthEmailFlowClient(ctx); client != nil {
		// 与 repository.GetByCode 同一契约：先按 sha256 命中（迁移 328 之后所有
		// 新行），未命中再回退历史明文列（尚未回填的行）。事务内不能走 repo，
		// 所以在这里显式实现两段查询。
		code, err := queryOAuthRegistrationInvitationByColumn(ctx, client, "code_hash", HashRedeemCode(normalized))
		if errors.Is(err, sql.ErrNoRows) {
			code, err = queryOAuthRegistrationInvitationByColumn(ctx, client, "code", normalized)
		}
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrRedeemCodeNotFound
			}
			return nil, err
		}
		return code, nil
	}
	return s.redeemRepo.GetByCode(ctx, invitationCode)
}

func queryOAuthRegistrationInvitationByColumn(ctx context.Context, client *dbent.Client, column, value string) (out *RedeemCode, err error) {
	var query string
	switch column {
	case "code_hash":
		query = `SELECT id, code_hash, code_prefix, type, value, status, used_by, used_at, notes, created_at, expires_at, group_id, validity_days FROM redeem_codes WHERE code_hash = $1 LIMIT 1`
	case "code":
		query = `SELECT id, code_hash, code_prefix, type, value, status, used_by, used_at, notes, created_at, expires_at, group_id, validity_days FROM redeem_codes WHERE code = $1 LIMIT 1`
	default:
		return nil, fmt.Errorf("unsupported redeem_codes lookup column %q", column)
	}
	rows, err := client.QueryContext(ctx, query, value)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	var (
		rc           RedeemCode
		codeHash     sql.NullString
		codePrefix   sql.NullString
		usedBy       sql.NullInt64
		usedAt       sql.NullTime
		notes        sql.NullString
		expiresAt    sql.NullTime
		groupID      sql.NullInt64
		validityDays sql.NullInt64
	)
	if err := rows.Scan(
		&rc.ID, &codeHash, &codePrefix, &rc.Type, &rc.Value, &rc.Status,
		&usedBy, &usedAt, &notes, &rc.CreatedAt, &expiresAt, &groupID, &validityDays,
	); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if codeHash.Valid {
		rc.CodeHash = codeHash.String
	}
	if codePrefix.Valid {
		rc.CodePrefix = codePrefix.String
	}
	if usedBy.Valid {
		v := usedBy.Int64
		rc.UsedBy = &v
	}
	if usedAt.Valid {
		t := usedAt.Time
		rc.UsedAt = &t
	}
	if notes.Valid {
		rc.Notes = notes.String
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		rc.ExpiresAt = &t
	}
	if groupID.Valid {
		v := groupID.Int64
		rc.GroupID = &v
	}
	if validityDays.Valid {
		rc.ValidityDays = int(validityDays.Int64)
	}
	return &rc, nil
}

func (s *AuthService) useOAuthRegistrationInvitation(ctx context.Context, invitationID, userID int64) error {
	if client := s.oauthEmailFlowClient(ctx); client != nil {
		now := time.Now().UTC()
		res, err := client.ExecContext(
			ctx,
			`UPDATE redeem_codes
			 SET status = $1, used_by = $2, used_at = $3
			 WHERE id = $4 AND status = $5 AND (expires_at IS NULL OR expires_at > $6)`,
			StatusUsed, userID, now, invitationID, StatusUnused, now,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrRedeemCodeUsed
		}
		return nil
	}
	return s.redeemRepo.Use(ctx, invitationID, userID)
}

func (s *AuthService) updateOAuthRegistrationInvitation(ctx context.Context, code *RedeemCode) error {
	if code == nil {
		return nil
	}
	if client := s.oauthEmailFlowClient(ctx); client != nil {
		// 凭据本体不可变：这里绝不 SetCode 回写明文，否则回填过的行会重新长出
		// 明文卡密。恢复邀请码只需要改状态/使用者/过期时间这些可变字段。
		var expiresAt, usedBy, usedAt, groupID any
		if code.ExpiresAt != nil {
			expiresAt = *code.ExpiresAt
		}
		if code.UsedBy != nil {
			usedBy = *code.UsedBy
		}
		if code.UsedAt != nil {
			usedAt = *code.UsedAt
		}
		if code.GroupID != nil {
			groupID = *code.GroupID
		}
		res, err := client.ExecContext(
			ctx,
			`UPDATE redeem_codes
			 SET type = $2, value = $3, status = $4, notes = $5, validity_days = $6,
			     expires_at = $7, used_by = $8, used_at = $9, group_id = $10
			 WHERE id = $1`,
			code.ID, code.Type, code.Value, code.Status, code.Notes, code.ValidityDays,
			expiresAt, usedBy, usedAt, groupID,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrRedeemCodeNotFound
		}
		return nil
	}
	return s.redeemRepo.Update(ctx, code)
}

func (s *AuthService) updateOAuthSignupSource(ctx context.Context, userID int64, signupSource string) {
	client := s.oauthEmailFlowClient(ctx)
	if client == nil || userID <= 0 || strings.TrimSpace(signupSource) == "" {
		return
	}
	_ = UpdateUserSignupSourceSQL(ctx, client, userID, signupSource)
}

// ValidatePasswordCredentials checks the local password without completing the
// login flow. This is used by pending third-party account adoption flows before
// the external identity has been bound.
func (s *AuthService) ValidatePasswordCredentials(ctx context.Context, email, password string) (*User, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}

	user, err := s.userRepo.GetByEmail(ctx, strings.TrimSpace(strings.ToLower(email)))
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			s.EqualizePasswordTiming(password)
			return nil, ErrInvalidCredentials
		}
		return nil, ErrServiceUnavailable
	}
	if !user.IsActive() {
		return nil, ErrUserNotActive
	}
	if !s.CheckPassword(password, user.PasswordHash) {
		return nil, ErrInvalidCredentials
	}
	return user, nil
}

// RecordSuccessfulLogin updates last-login activity after a non-standard login
// flow finishes with a real session.
func (s *AuthService) RecordSuccessfulLogin(ctx context.Context, userID int64) {
	if s != nil && s.userRepo != nil && userID > 0 {
		user, err := s.userRepo.GetByID(ctx, userID)
		if err == nil && user != nil && !isReservedEmail(user.Email) {
			s.backfillEmailIdentityOnSuccessfulLogin(ctx, user)
		}
	}
	s.touchUserLogin(ctx, userID)
}
