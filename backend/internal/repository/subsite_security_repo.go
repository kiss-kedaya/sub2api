package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type subsiteSecurityRepository struct {
	db        *sql.DB
	encryptor service.SecretEncryptor
}

// NewSubsiteSecurityRepository creates the pure database/sql repository for
// subsite_security_configs with AES-256-GCM encryption via service.SecretEncryptor.
func NewSubsiteSecurityRepository(db *sql.DB, encryptor service.SecretEncryptor) service.SubsiteSecurityRepository {
	return &subsiteSecurityRepository{
		db:        db,
		encryptor: encryptor,
	}
}

func (r *subsiteSecurityRepository) sealJSON(v any, empty bool) (string, error) {
	if empty {
		return "", nil
	}
	if r == nil || r.encryptor == nil {
		return "", service.ErrSubsiteSecurityEncryptorUnavailable
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal subsite security secrets: %w", err)
	}
	enc, err := r.encryptor.Encrypt(string(raw))
	if err != nil {
		return "", fmt.Errorf("encrypt subsite security secrets: %w", err)
	}
	return enc, nil
}

func (r *subsiteSecurityRepository) sealString(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if r == nil || r.encryptor == nil {
		return "", service.ErrSubsiteSecurityEncryptorUnavailable
	}
	enc, err := r.encryptor.Encrypt(plaintext)
	if err != nil {
		return "", fmt.Errorf("encrypt subsite security secret: %w", err)
	}
	return enc, nil
}

func (r *subsiteSecurityRepository) unsealString(ciphertext string) (string, error) {
	if strings.TrimSpace(ciphertext) == "" {
		return "", nil
	}
	if r == nil || r.encryptor == nil {
		return "", service.ErrSubsiteSecurityEncryptorUnavailable
	}
	plain, err := r.encryptor.Decrypt(ciphertext)
	if err != nil {
		return "", fmt.Errorf("decrypt subsite security secret: %w", err)
	}
	return plain, nil
}

func oauthSecretsEmpty(m map[string]service.SubsiteOAuthProviderSecret) bool {
	for _, v := range m {
		if !v.IsEmpty() {
			return false
		}
	}
	return true
}

func (r *subsiteSecurityRepository) scanRow(scanner interface{ Scan(...any) error }) (*service.SubsiteSecurityConfig, error) {
	return r.scanRowInternal(scanner, false)
}

func (r *subsiteSecurityRepository) scanRowInternal(scanner interface{ Scan(...any) error }, ignoreCorruptSecrets bool) (*service.SubsiteSecurityConfig, error) {
	var cfg service.SubsiteSecurityConfig
	var captchaPubRaw, oauthCfgRaw []byte
	var captchaSecretsEnc, oauthSecretsEnc, smtpPasswordEnc string
	var adminUpdatedBy sql.NullInt64

	err := scanner.Scan(
		&cfg.SubsiteID,
		&cfg.CaptchaProvider,
		&captchaPubRaw,
		&captchaSecretsEnc,
		&oauthCfgRaw,
		&oauthSecretsEnc,
		&cfg.SMTPMode,
		&cfg.SMTPProvider,
		&cfg.SMTPCloudflareAccountID,
		&cfg.SMTPHost,
		&cfg.SMTPPort,
		&cfg.SMTPUsername,
		&cfg.SMTPFromEmail,
		&cfg.SMTPFromName,
		&cfg.SMTPUseTLS,
		&smtpPasswordEnc,
		&cfg.EmailVerifyEnabled,
		&cfg.AdminDisabledCaptcha,
		&cfg.AdminDisabledOAuth,
		&cfg.AdminDisabledSMTP,
		&cfg.AdminResetReason,
		&adminUpdatedBy,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteSecurityNotFound
		}
		return nil, err
	}

	if adminUpdatedBy.Valid {
		v := adminUpdatedBy.Int64
		cfg.AdminUpdatedBy = &v
	}

	if len(captchaPubRaw) > 0 {
		if err := json.Unmarshal(captchaPubRaw, &cfg.CaptchaPublic); err != nil {
			return nil, fmt.Errorf("unmarshal captcha_public_json: %w", err)
		}
	}
	if len(oauthCfgRaw) > 0 {
		if err := json.Unmarshal(oauthCfgRaw, &cfg.OAuthConfigs); err != nil {
			return nil, fmt.Errorf("unmarshal oauth_configs_json: %w", err)
		}
	}
	if cfg.OAuthConfigs == nil {
		cfg.OAuthConfigs = make(map[string]service.SubsiteOAuthProviderConfig)
	}
	cfg.OAuthSecrets = make(map[string]service.SubsiteOAuthProviderSecret)

	if plain, err := r.unsealString(captchaSecretsEnc); err != nil {
		if !ignoreCorruptSecrets {
			return nil, err
		}
	} else if plain != "" {
		if err := json.Unmarshal([]byte(plain), &cfg.CaptchaSecrets); err != nil {
			if !ignoreCorruptSecrets {
				return nil, fmt.Errorf("unmarshal captcha_secrets: %w", err)
			}
		}
	}

	if plain, err := r.unsealString(oauthSecretsEnc); err != nil {
		if !ignoreCorruptSecrets {
			return nil, err
		}
	} else if plain != "" {
		if err := json.Unmarshal([]byte(plain), &cfg.OAuthSecrets); err != nil {
			if !ignoreCorruptSecrets {
				return nil, fmt.Errorf("unmarshal oauth_secrets: %w", err)
			}
		}
	}

	if plain, err := r.unsealString(smtpPasswordEnc); err != nil {
		if !ignoreCorruptSecrets {
			return nil, err
		}
	} else {
		cfg.SMTPPassword = plain
	}

	return &cfg, nil
}

const subsiteSecuritySelectCols = `
	SELECT subsite_id, captcha_provider, captcha_public_json, captcha_secrets_enc,
	       oauth_configs_json, oauth_secrets_enc,
	       smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, email_verify_enabled,
	       admin_disabled_captcha, admin_disabled_oauth, admin_disabled_smtp, admin_reset_reason, admin_updated_by,
	       created_at, updated_at
	  FROM subsite_security_configs`

func (r *subsiteSecurityRepository) GetBySubsiteID(ctx context.Context, subsiteID int64) (*service.SubsiteSecurityConfig, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, service.ErrSubsiteSecurityNotFound
	}
	return r.scanRow(r.db.QueryRowContext(ctx, subsiteSecuritySelectCols+` WHERE subsite_id = $1`, subsiteID))
}

// GetSMTPSettingsBySubsiteID reads and decrypts only the SMTP columns for a subsite.
// This keeps tenant email resolution (including platform fallback after an SMTP-only
// admin reset) operational even when an unrelated column (e.g. captcha_secrets_enc)
// holds corrupt ciphertext, while still failing closed if smtp_password_enc is corrupt.
func (r *subsiteSecurityRepository) GetSMTPSettingsBySubsiteID(
	ctx context.Context,
	subsiteID int64,
) (string, *service.SMTPConfig, bool, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return service.SubsiteSMTPModeInheritPlatform, nil, false, nil
	}
	var (
		smtpMode                string
		smtpProvider            string
		smtpCloudflareAccountID string
		smtpHost                string
		smtpPort                int
		smtpUsername            string
		smtpFromEmail           string
		smtpFromName            string
		smtpUseTLS              bool
		smtpPasswordEnc         string
		adminDisabled           bool
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, admin_disabled_smtp
		  FROM subsite_security_configs
		 WHERE subsite_id = $1`,
		subsiteID,
	).Scan(
		&smtpMode,
		&smtpProvider,
		&smtpCloudflareAccountID,
		&smtpHost,
		&smtpPort,
		&smtpUsername,
		&smtpFromEmail,
		&smtpFromName,
		&smtpUseTLS,
		&smtpPasswordEnc,
		&adminDisabled,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.SubsiteSMTPModeInheritPlatform, nil, false, nil
		}
		return "", nil, false, err
	}
	if adminDisabled {
		return service.SubsiteSMTPModeInheritPlatform, nil, true, nil
	}
	mode := strings.ToLower(strings.TrimSpace(smtpMode))
	switch mode {
	case service.SubsiteSMTPModeCustom:
	case service.SubsiteSMTPModeDisabled:
		return service.SubsiteSMTPModeDisabled, nil, false, nil
	default:
		return service.SubsiteSMTPModeInheritPlatform, nil, false, nil
	}
	provider := service.NormalizeEmailRelayProvider(smtpProvider)
	// Mixed-version safety: new Cloudflare writers always store an empty smtp_host;
	// if a pre-upgrade SMTP writer overwrote smtp_host + smtp_password_enc without
	// resetting smtp_provider, never send that SMTP password as a Cloudflare Bearer token.
	if provider == service.EmailRelayProviderCloudflare && strings.TrimSpace(smtpHost) == "" {
		accountID := strings.ToLower(strings.TrimSpace(smtpCloudflareAccountID))
		if !service.IsValidCloudflareAccountID(accountID) || strings.TrimSpace(smtpFromEmail) == "" {
			return service.SubsiteSMTPModeInheritPlatform, nil, false, nil
		}
		password, err := r.unsealString(smtpPasswordEnc)
		if err != nil {
			return "", nil, false, err
		}
		if strings.TrimSpace(password) == "" {
			return service.SubsiteSMTPModeInheritPlatform, nil, false, nil
		}
		return service.SubsiteSMTPModeCustom, &service.SMTPConfig{
			Provider:  service.EmailRelayProviderCloudflare,
			AccountID: accountID,
			Password:  password,
			From:      smtpFromEmail,
			FromName:  smtpFromName,
		}, false, nil
	}
	if strings.TrimSpace(smtpHost) == "" {
		return service.SubsiteSMTPModeInheritPlatform, nil, false, nil
	}
	password, err := r.unsealString(smtpPasswordEnc)
	if err != nil {
		return "", nil, false, err
	}
	if smtpPort <= 0 || smtpPort > 65535 {
		smtpPort = 587
	}
	return service.SubsiteSMTPModeCustom, &service.SMTPConfig{
		Provider: service.EmailRelayProviderSMTP,
		Host:     smtpHost,
		Port:     smtpPort,
		Username: smtpUsername,
		Password: password,
		From:     smtpFromEmail,
		FromName: smtpFromName,
		UseTLS:   smtpUseTLS,
	}, false, nil
}

func (r *subsiteSecurityRepository) marshalAndSeal(cfg *service.SubsiteSecurityConfig) (
	captchaPubJSON []byte,
	captchaSecretsEnc string,
	oauthCfgJSON []byte,
	oauthSecretsEnc string,
	smtpPasswordEnc string,
	err error,
) {
	captchaPubJSON, err = json.Marshal(cfg.CaptchaPublic)
	if err != nil {
		return nil, "", nil, "", "", fmt.Errorf("marshal captcha_public_json: %w", err)
	}
	captchaSecretsEnc, err = r.sealJSON(cfg.CaptchaSecrets, cfg.CaptchaSecrets.IsEmpty())
	if err != nil {
		return nil, "", nil, "", "", err
	}

	oauthMap := cfg.OAuthConfigs
	if oauthMap == nil {
		oauthMap = map[string]service.SubsiteOAuthProviderConfig{}
	}
	oauthCfgJSON, err = json.Marshal(oauthMap)
	if err != nil {
		return nil, "", nil, "", "", fmt.Errorf("marshal oauth_configs_json: %w", err)
	}
	oauthSecretsEnc, err = r.sealJSON(cfg.OAuthSecrets, oauthSecretsEmpty(cfg.OAuthSecrets))
	if err != nil {
		return nil, "", nil, "", "", err
	}

	smtpPasswordEnc, err = r.sealString(cfg.SMTPPassword)
	if err != nil {
		return nil, "", nil, "", "", err
	}
	return captchaPubJSON, captchaSecretsEnc, oauthCfgJSON, oauthSecretsEnc, smtpPasswordEnc, nil
}

func (r *subsiteSecurityRepository) Upsert(ctx context.Context, cfg *service.SubsiteSecurityConfig) error {
	if r == nil || r.db == nil || cfg == nil || cfg.SubsiteID <= 0 {
		return service.ErrSubsiteNotFound
	}
	if cfg.SMTPPort <= 0 || cfg.SMTPPort > 65535 {
		cfg.SMTPPort = 587
	}
	cfg.SMTPProvider = service.NormalizeEmailRelayProvider(cfg.SMTPProvider)
	captchaPubJSON, captchaSecretsEnc, oauthCfgJSON, oauthSecretsEnc, smtpPasswordEnc, err := r.marshalAndSeal(cfg)
	if err != nil {
		return err
	}

	return r.db.QueryRowContext(ctx, `
		INSERT INTO subsite_security_configs (
			subsite_id,
			captcha_provider, captcha_public_json, captcha_secrets_enc,
			oauth_configs_json, oauth_secrets_enc,
			smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, email_verify_enabled,
			admin_disabled_captcha, admin_disabled_oauth, admin_disabled_smtp, admin_reset_reason, admin_updated_by
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22
		)
		ON CONFLICT (subsite_id) DO UPDATE SET
			captcha_provider = EXCLUDED.captcha_provider,
			captcha_public_json = EXCLUDED.captcha_public_json,
			captcha_secrets_enc = EXCLUDED.captcha_secrets_enc,
			oauth_configs_json = EXCLUDED.oauth_configs_json,
			oauth_secrets_enc = EXCLUDED.oauth_secrets_enc,
			smtp_mode = EXCLUDED.smtp_mode,
			smtp_provider = EXCLUDED.smtp_provider,
			smtp_cloudflare_account_id = EXCLUDED.smtp_cloudflare_account_id,
			smtp_host = EXCLUDED.smtp_host,
			smtp_port = EXCLUDED.smtp_port,
			smtp_username = EXCLUDED.smtp_username,
			smtp_from_email = EXCLUDED.smtp_from_email,
			smtp_from_name = EXCLUDED.smtp_from_name,
			smtp_use_tls = EXCLUDED.smtp_use_tls,
			smtp_password_enc = EXCLUDED.smtp_password_enc,
			email_verify_enabled = EXCLUDED.email_verify_enabled,
			admin_disabled_captcha = EXCLUDED.admin_disabled_captcha,
			admin_disabled_oauth = EXCLUDED.admin_disabled_oauth,
			admin_disabled_smtp = EXCLUDED.admin_disabled_smtp,
			admin_reset_reason = EXCLUDED.admin_reset_reason,
			admin_updated_by = EXCLUDED.admin_updated_by,
			updated_at = NOW()
		RETURNING created_at, updated_at`,
		cfg.SubsiteID,
		cfg.CaptchaProvider, captchaPubJSON, captchaSecretsEnc,
		oauthCfgJSON, oauthSecretsEnc,
		cfg.SMTPMode, cfg.SMTPProvider, cfg.SMTPCloudflareAccountID, cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPFromEmail, cfg.SMTPFromName, cfg.SMTPUseTLS, smtpPasswordEnc, cfg.EmailVerifyEnabled,
		cfg.AdminDisabledCaptcha, cfg.AdminDisabledOAuth, cfg.AdminDisabledSMTP, cfg.AdminResetReason, cfg.AdminUpdatedBy,
	).Scan(&cfg.CreatedAt, &cfg.UpdatedAt)
}

// UpsertScopeAtomic locks the subsite_security_configs row with FOR UPDATE inside
// a transaction so concurrent owner updates and admin reset/disable cannot clobber each other.
func (r *subsiteSecurityRepository) UpsertScopeAtomic(
	ctx context.Context,
	subsiteID int64,
	mutate func(current *service.SubsiteSecurityConfig) error,
) (*service.SubsiteSecurityConfig, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin subsite security mutate tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_security_configs (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, fmt.Errorf("ensure subsite security row: %w", err)
	}

	cur, err := r.scanRow(tx.QueryRowContext(ctx, subsiteSecuritySelectCols+` WHERE subsite_id = $1 FOR UPDATE`, subsiteID))
	if err != nil {
		return nil, err
	}

	if err := mutate(cur); err != nil {
		return nil, err
	}
	if cur.SMTPPort <= 0 || cur.SMTPPort > 65535 {
		cur.SMTPPort = 587
	}
	cur.SMTPProvider = service.NormalizeEmailRelayProvider(cur.SMTPProvider)

	captchaPubJSON, captchaSecretsEnc, oauthCfgJSON, oauthSecretsEnc, smtpPasswordEnc, err := r.marshalAndSeal(cur)
	if err != nil {
		return nil, err
	}

	if err := tx.QueryRowContext(ctx, `
		UPDATE subsite_security_configs SET
			captcha_provider = $2,
			captcha_public_json = $3,
			captcha_secrets_enc = $4,
			oauth_configs_json = $5,
			oauth_secrets_enc = $6,
			smtp_mode = $7,
			smtp_provider = $8,
			smtp_cloudflare_account_id = $9,
			smtp_host = $10,
			smtp_port = $11,
			smtp_username = $12,
			smtp_from_email = $13,
			smtp_from_name = $14,
			smtp_use_tls = $15,
			smtp_password_enc = $16,
			email_verify_enabled = $17,
			admin_disabled_captcha = $18,
			admin_disabled_oauth = $19,
			admin_disabled_smtp = $20,
			admin_reset_reason = $21,
			admin_updated_by = $22,
			updated_at = NOW()
		WHERE subsite_id = $1
		RETURNING created_at, updated_at`,
		subsiteID,
		cur.CaptchaProvider, captchaPubJSON, captchaSecretsEnc,
		oauthCfgJSON, oauthSecretsEnc,
		cur.SMTPMode, cur.SMTPProvider, cur.SMTPCloudflareAccountID, cur.SMTPHost, cur.SMTPPort, cur.SMTPUsername, cur.SMTPFromEmail, cur.SMTPFromName, cur.SMTPUseTLS, smtpPasswordEnc, cur.EmailVerifyEnabled,
		cur.AdminDisabledCaptcha, cur.AdminDisabledOAuth, cur.AdminDisabledSMTP, cur.AdminResetReason, cur.AdminUpdatedBy,
	).Scan(&cur.CreatedAt, &cur.UpdatedAt); err != nil {
		return nil, fmt.Errorf("update subsite security config: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit subsite security mutate tx: %w", err)
	}
	return cur, nil
}

func (r *subsiteSecurityRepository) AdminResetOrDisable(
	ctx context.Context,
	subsiteID, adminUserID int64,
	scope, mode, reason string,
) (*service.SubsiteSecurityConfig, error) {
	if r == nil || r.db == nil || subsiteID <= 0 {
		return nil, service.ErrSubsiteNotFound
	}
	disableFlag := mode == service.SubsiteSecurityAdminActionDisable
	touchCaptcha := scope == service.SubsiteSecurityScopeAll || scope == service.SubsiteSecurityScopeCaptcha
	touchOAuth := scope == service.SubsiteSecurityScopeAll || scope == service.SubsiteSecurityScopeOAuth
	touchSMTP := scope == service.SubsiteSecurityScopeAll || scope == service.SubsiteSecurityScopeSMTP

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin subsite security admin reset tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_security_configs (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, fmt.Errorf("ensure subsite security row: %w", err)
	}

	var locked int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM subsite_security_configs WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	).Scan(&locked); err != nil {
		return nil, fmt.Errorf("lock subsite security row: %w", err)
	}

	setClauses := []string{
		"admin_reset_reason = $2",
		"admin_updated_by = $3",
		"updated_at = NOW()",
	}
	args := []any{subsiteID, reason, adminUserID}
	nextArg := 4

	if touchCaptcha {
		setClauses = append(setClauses,
			fmt.Sprintf("captcha_provider = $%d", nextArg),
			"captcha_public_json = '{}'::jsonb",
			"captcha_secrets_enc = ''",
			fmt.Sprintf("admin_disabled_captcha = $%d", nextArg+1),
		)
		args = append(args, service.SubsiteCaptchaProviderDisabled, disableFlag)
		nextArg += 2
	}
	if touchOAuth {
		setClauses = append(setClauses,
			"oauth_configs_json = '{}'::jsonb",
			"oauth_secrets_enc = ''",
			fmt.Sprintf("admin_disabled_oauth = $%d", nextArg),
		)
		args = append(args, disableFlag)
		nextArg++
	}
	if touchSMTP {
		setClauses = append(setClauses,
			fmt.Sprintf("smtp_mode = $%d", nextArg),
			"smtp_provider = 'smtp'",
			"smtp_cloudflare_account_id = ''",
			"smtp_host = ''",
			"smtp_port = 587",
			"smtp_username = ''",
			"smtp_from_email = ''",
			"smtp_from_name = ''",
			"smtp_use_tls = TRUE",
			"smtp_password_enc = ''",
			"email_verify_enabled = FALSE",
			fmt.Sprintf("admin_disabled_smtp = $%d", nextArg+1),
		)
		args = append(args, service.SubsiteSMTPModeInheritPlatform, disableFlag)
	}

	query := `
		UPDATE subsite_security_configs SET
			` + strings.Join(setClauses, ",\n\t\t\t") + `
		WHERE subsite_id = $1
		RETURNING subsite_id, captcha_provider, captcha_public_json, captcha_secrets_enc,
		          oauth_configs_json, oauth_secrets_enc,
		          smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, email_verify_enabled,
		          admin_disabled_captcha, admin_disabled_oauth, admin_disabled_smtp, admin_reset_reason, admin_updated_by,
		          created_at, updated_at`

	cur, err := r.scanRowInternal(tx.QueryRowContext(ctx, query, args...), true)
	if err != nil {
		return nil, fmt.Errorf("admin reset subsite security config: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit subsite security admin reset tx: %w", err)
	}
	return cur, nil
}
