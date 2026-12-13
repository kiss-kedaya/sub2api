//go:build unit

package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func newTestAESEncryptor(t *testing.T) service.SecretEncryptor {
	t.Helper()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	enc, err := NewAESEncryptor(&config.Config{
		Totp: config.TotpConfig{
			EncryptionKey: hex.EncodeToString(key),
		},
	})
	require.NoError(t, err)
	return enc
}

func TestSubsiteSecurityRepo_AESGCMRoundtripAndNoPlaintextLeak(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	encryptor := newTestAESEncryptor(t)
	repo := NewSubsiteSecurityRepository(db, encryptor)
	ctx := context.Background()

	turnstileSecret := "turnstile-secret-must-be-encrypted"
	oauthSecret := "oauth-client-secret-must-be-encrypted"
	smtpPassword := "smtp-password-must-be-encrypted"

	cfg := &service.SubsiteSecurityConfig{
		SubsiteID:       42,
		CaptchaProvider: service.SubsiteCaptchaProviderTurnstile,
		CaptchaPublic: service.SubsiteCaptchaPublicConfig{
			TurnstileSiteKey: "0xsitekey",
		},
		CaptchaSecrets: service.SubsiteCaptchaSecrets{
			TurnstileSecretKey: turnstileSecret,
		},
		OAuthConfigs: map[string]service.SubsiteOAuthProviderConfig{
			"github": {Mode: service.SubsiteOAuthModeCustom, ClientID: "gh-client-1"},
		},
		OAuthSecrets: map[string]service.SubsiteOAuthProviderSecret{
			"github": {ClientSecret: oauthSecret},
		},
		SMTPMode:      service.SubsiteSMTPModeCustom,
		SMTPProvider:  service.EmailRelayProviderSMTP,
		SMTPHost:      "smtp.example.com",
		SMTPPort:      587,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@example.com",
		SMTPFromName:  "Subsite Mail",
		SMTPUseTLS:    true,
		SMTPPassword:  smtpPassword,
	}

	var capturedCaptchaEnc, capturedOAuthEnc, capturedSMTPEnc string
	var capturedCaptchaPub, capturedOAuthCfg []byte
	now := time.Now().UTC()

	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_security_configs`)).
		WithArgs(
			int64(42),
			service.SubsiteCaptchaProviderTurnstile,
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			service.SubsiteSMTPModeCustom,
			service.EmailRelayProviderSMTP,
			"",
			"smtp.example.com",
			587,
			"mailer",
			"noreply@example.com",
			"Subsite Mail",
			true,
			sqlmock.AnyArg(),
			false,
			false,
			false,
			false,
			"",
			(*int64)(nil),
		).
		WillReturnRows(sqlmock.NewRows([]string{"created_at", "updated_at"}).AddRow(now, now))

	// Intercept arguments cleanly using Query wrapper? Instead, also verify via decrypting ciphertext directly.
	require.NoError(t, repo.Upsert(ctx, cfg))
	require.NoError(t, mock.ExpectationsWereMet())

	// Seal directly via concrete repo to verify ciphertext never contains plaintext.
	concrete := repoMustType[*subsiteSecurityRepository](t, repo)
	var sealErr error
	capturedCaptchaPub, capturedCaptchaEnc, capturedOAuthCfg, capturedOAuthEnc, capturedSMTPEnc, sealErr = concrete.marshalAndSeal(cfg)
	require.NoError(t, sealErr)
	require.NotEmpty(t, capturedCaptchaEnc)
	require.NotEmpty(t, capturedOAuthEnc)
	require.NotEmpty(t, capturedSMTPEnc)
	require.NotContains(t, capturedCaptchaEnc, turnstileSecret)
	require.NotContains(t, capturedOAuthEnc, oauthSecret)
	require.NotContains(t, capturedSMTPEnc, smtpPassword)
	require.NotContains(t, string(capturedCaptchaPub), turnstileSecret)
	require.NotContains(t, string(capturedOAuthCfg), oauthSecret)

	// Read back from DB and verify decrypted roundtrip.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id, captcha_provider`)).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(42), service.SubsiteCaptchaProviderTurnstile, capturedCaptchaPub, capturedCaptchaEnc,
			capturedOAuthCfg, capturedOAuthEnc,
			service.SubsiteSMTPModeCustom, service.EmailRelayProviderSMTP, "", "smtp.example.com", 587, "mailer", "noreply@example.com", "Subsite Mail", true, capturedSMTPEnc, false,
			false, false, false, "", nil,
			now, now,
		))

	loaded, err := repo.GetBySubsiteID(ctx, 42)
	require.NoError(t, err)
	require.Equal(t, turnstileSecret, loaded.CaptchaSecrets.TurnstileSecretKey)
	require.Equal(t, oauthSecret, loaded.OAuthSecrets["github"].ClientSecret)
	require.Equal(t, smtpPassword, loaded.SMTPPassword)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteSecurityRepo_FailsClosedWhenEncryptorNilOrCiphertextCorrupt(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	repoNoEnc := NewSubsiteSecurityRepository(db, nil)

	// Upsert with non-empty secret must fail closed without touching DB.
	err = repoNoEnc.Upsert(ctx, &service.SubsiteSecurityConfig{
		SubsiteID:       10,
		CaptchaProvider: service.SubsiteCaptchaProviderTurnstile,
		CaptchaSecrets:  service.SubsiteCaptchaSecrets{TurnstileSecretKey: "secret-val"},
	})
	require.ErrorIs(t, err, service.ErrSubsiteSecurityEncryptorUnavailable)

	// GetBySubsiteID with encrypted secrets and nil encryptor must fail closed.
	now := time.Now().UTC()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id, captcha_provider`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(10), service.SubsiteCaptchaProviderTurnstile, []byte(`{}`), "ciphertext-present",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
			false, false, false, "", nil,
			now, now,
		))
	_, err = repoNoEnc.GetBySubsiteID(ctx, 10)
	require.ErrorIs(t, err, service.ErrSubsiteSecurityEncryptorUnavailable)

	// Corrupt ciphertext with real encryptor must fail closed.
	repoWithEnc := NewSubsiteSecurityRepository(db, newTestAESEncryptor(t))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id, captcha_provider`)).
		WithArgs(int64(11)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(11), service.SubsiteCaptchaProviderDisabled, []byte(`{}`), "",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeCustom, service.EmailRelayProviderSMTP, "", "smtp.example.com", 587, "u", "a@b.com", "", true, "not-valid-base64!!!", false,
			false, false, false, "", nil,
			now, now,
		))
	_, err = repoWithEnc.GetBySubsiteID(ctx, 11)
	require.Error(t, err)

	// sql.ErrNoRows maps to ErrSubsiteSecurityNotFound.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id, captcha_provider`)).
		WithArgs(int64(99)).
		WillReturnError(sql.ErrNoRows)
	_, err = repoWithEnc.GetBySubsiteID(ctx, 99)
	require.ErrorIs(t, err, service.ErrSubsiteSecurityNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteSecurityRepo_AdminResetOrDisableWipesSecretsInTx(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	encryptor := newTestAESEncryptor(t)
	repo := NewSubsiteSecurityRepository(db, encryptor)
	ctx := context.Background()
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_security_configs (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_security_configs WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	mock.ExpectQuery(
		`UPDATE subsite_security_configs SET[\s\S]*smtp_mode = \$4[\s\S]*smtp_password_enc = ''[\s\S]*admin_disabled_smtp = \$5`,
	).
		WithArgs(
			int64(7),
			"abuse",
			int64(1),
			service.SubsiteSMTPModeInheritPlatform,
			true, // admin_disabled_smtp
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(7), service.SubsiteCaptchaProviderTurnstile, []byte(`{"turnstile_site_key":"k1"}`), "",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
			false, false, true, "abuse", int64(1),
			now, now,
		))
	mock.ExpectCommit()

	res, err := repo.AdminResetOrDisable(ctx, 7, 1, service.SubsiteSecurityScopeSMTP, service.SubsiteSecurityAdminActionDisable, "abuse")
	require.NoError(t, err)
	require.True(t, res.AdminDisabledSMTP)
	require.False(t, res.AdminDisabledCaptcha)
	require.Equal(t, service.SubsiteCaptchaProviderTurnstile, res.CaptchaProvider)
	require.Empty(t, res.SMTPPassword)
	require.Equal(t, service.SubsiteSMTPModeInheritPlatform, res.SMTPMode)
	require.Equal(t, "abuse", res.AdminResetReason)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteSecurityRepo_AdminResetOrDisableSucceedsWhenCiphertextCorrupt(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	encryptor := newTestAESEncryptor(t)
	repo := NewSubsiteSecurityRepository(db, encryptor)
	ctx := context.Background()
	now := time.Now().UTC()

	// scope=smtp succeeds even if unrelated captcha_secrets_enc is corrupt and untouched.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_security_configs (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(8)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_security_configs WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	mock.ExpectQuery(
		`UPDATE subsite_security_configs SET[\s\S]*smtp_mode = \$4[\s\S]*smtp_password_enc = ''[\s\S]*admin_disabled_smtp = \$5`,
	).
		WithArgs(
			int64(8),
			"clear bad smtp",
			int64(1),
			service.SubsiteSMTPModeInheritPlatform,
			false,
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(8), service.SubsiteCaptchaProviderTurnstile, []byte(`{"turnstile_site_key":"k1"}`), "corrupt-captcha-ciphertext!!!",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
			false, false, false, "clear bad smtp", int64(1),
			now, now,
		))
	mock.ExpectCommit()

	res, err := repo.AdminResetOrDisable(ctx, 8, 1, service.SubsiteSecurityScopeSMTP, service.SubsiteSecurityAdminActionReset, "clear bad smtp")
	require.NoError(t, err)
	require.Equal(t, service.SubsiteCaptchaProviderTurnstile, res.CaptchaProvider)
	require.Equal(t, service.SubsiteSMTPModeInheritPlatform, res.SMTPMode)
	require.NoError(t, mock.ExpectationsWereMet())

	// scope=all wipes all corrupt encrypted columns without failing.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_security_configs (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(8)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_security_configs WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	mock.ExpectQuery(
		`UPDATE subsite_security_configs SET[\s\S]*captcha_secrets_enc = ''[\s\S]*oauth_secrets_enc = ''[\s\S]*smtp_password_enc = ''`,
	).
		WithArgs(
			int64(8),
			"emergency wipe",
			int64(1),
			service.SubsiteCaptchaProviderDisabled,
			true,
			true,
			service.SubsiteSMTPModeInheritPlatform,
			true,
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(8), service.SubsiteCaptchaProviderDisabled, []byte(`{}`), "",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
			true, true, true, "emergency wipe", int64(1),
			now, now,
		))
	mock.ExpectCommit()

	resAll, err := repo.AdminResetOrDisable(ctx, 8, 1, service.SubsiteSecurityScopeAll, service.SubsiteSecurityAdminActionDisable, "emergency wipe")
	require.NoError(t, err)
	require.True(t, resAll.AdminDisabledCaptcha)
	require.True(t, resAll.AdminDisabledOAuth)
	require.True(t, resAll.AdminDisabledSMTP)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteSecurityRepo_GetSMTPSettingsBySubsiteIDIsolatesSMTPFromUnrelatedCorruption(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	encryptor := newTestAESEncryptor(t)
	repo := repoMustType[*subsiteSecurityRepository](t, NewSubsiteSecurityRepository(db, encryptor))
	ctx := context.Background()

	// After an SMTP-only admin reset, GetSMTPSettingsBySubsiteID queries only SMTP columns
	// and succeeds even though captcha_secrets_enc may remain corrupt on the row.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, admin_disabled_smtp`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "admin_disabled_smtp",
		}).AddRow(
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
		))

	mode, cfg, disabled, err := repo.GetSMTPSettingsBySubsiteID(ctx, 8)
	require.NoError(t, err)
	require.Equal(t, service.SubsiteSMTPModeInheritPlatform, mode)
	require.Nil(t, cfg)
	require.False(t, disabled)

	// Custom Cloudflare Email Service config resolves cleanly with decrypted token.
	cfEncToken, err := encryptor.Encrypt("cf-subsite-token-abc")
	require.NoError(t, err)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, admin_disabled_smtp`)).
		WithArgs(int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "admin_disabled_smtp",
		}).AddRow(
			service.SubsiteSMTPModeCustom, service.EmailRelayProviderCloudflare, "0123456789abcdef0123456789abcdef", "", 587, "", "noreply@sub12.example.test", "Sub12", true, cfEncToken, false,
		))

	mode, cfg, disabled, err = repo.GetSMTPSettingsBySubsiteID(ctx, 12)
	require.NoError(t, err)
	require.Equal(t, service.SubsiteSMTPModeCustom, mode)
	require.False(t, disabled)
	require.NotNil(t, cfg)
	require.Equal(t, service.EmailRelayProviderCloudflare, cfg.Provider)
	require.Equal(t, "0123456789abcdef0123456789abcdef", cfg.AccountID)
	require.Equal(t, "cf-subsite-token-abc", cfg.Password)
	require.Equal(t, "noreply@sub12.example.test", cfg.From)

	// Custom SMTP with corrupt smtp_password_enc MUST still fail closed.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, admin_disabled_smtp`)).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "admin_disabled_smtp",
		}).AddRow(
			service.SubsiteSMTPModeCustom, service.EmailRelayProviderSMTP, "", "smtp.example.com", 587, "mailer", "noreply@example.com", "Mail", true, "corrupt-smtp-ciphertext!!!", false,
		))

	_, _, _, err = repo.GetSMTPSettingsBySubsiteID(ctx, 9)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

type smtpFallbackSettingRepoStub struct{}

func (s *smtpFallbackSettingRepoStub) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}

func (s *smtpFallbackSettingRepoStub) GetValue(context.Context, string) (string, error) {
	return "", service.ErrSettingNotFound
}

func (s *smtpFallbackSettingRepoStub) Set(context.Context, string, string) error {
	return nil
}

func (s *smtpFallbackSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	vals := map[string]string{
		service.SettingKeySMTPHost:     "smtp.platform.example",
		service.SettingKeySMTPPort:     "587",
		service.SettingKeySMTPUsername: "plat-user",
		service.SettingKeySMTPPassword: "plat-password",
		service.SettingKeySMTPFrom:     "noreply@platform.example",
		service.SettingKeySMTPUseTLS:   "true",
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *smtpFallbackSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	return nil
}

func (s *smtpFallbackSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}

func (s *smtpFallbackSettingRepoStub) Delete(context.Context, string) error {
	return nil
}

func TestSubsiteSecurityRepo_EmailServiceGetSMTPConfigSucceedsAfterSMTPResetDespiteCorruptCaptcha(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	encryptor := newTestAESEncryptor(t)
	repo := NewSubsiteSecurityRepository(db, encryptor)
	secSvc := service.NewSubsiteSecurityService(repo, nil, nil, nil, nil)
	emailSvc := service.NewEmailService(&smtpFallbackSettingRepoStub{}, nil)
	emailSvc.SetSubsiteSecurityReader(secSvc)

	ctx := context.Background()
	now := time.Now().UTC()

	// 1. Admin runs SMTP-only reset while captcha_secrets_enc on the row is corrupt.
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_security_configs (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
		WithArgs(int64(8)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM subsite_security_configs WHERE subsite_id = $1 FOR UPDATE`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
	mock.ExpectQuery(`UPDATE subsite_security_configs SET[\s\S]*smtp_mode = \$4[\s\S]*smtp_password_enc = ''[\s\S]*admin_disabled_smtp = \$5`).
		WithArgs(int64(8), "reset smtp", int64(1), service.SubsiteSMTPModeInheritPlatform, false).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(8), service.SubsiteCaptchaProviderTurnstile, []byte(`{"turnstile_site_key":"k1"}`), "corrupt-captcha-ciphertext!!!",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
			false, false, false, "reset smtp", int64(1),
			now, now,
		))
	mock.ExpectCommit()

	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 8, 1, service.SubsiteSecurityScopeSMTP, service.SubsiteSecurityAdminActionReset, "reset smtp", "198.51.100.1")
	require.NoError(t, err)

	// 2. Cache-miss EmailService.GetSMTPConfig hits strict GetBySubsiteID (which fails on corrupt captcha_secrets_enc),
	//    then falls back to GetSMTPSettingsBySubsiteID and resolves platform SMTP cleanly.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id, captcha_provider, captcha_public_json, captcha_secrets_enc`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "captcha_provider", "captcha_public_json", "captcha_secrets_enc",
			"oauth_configs_json", "oauth_secrets_enc",
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "email_verify_enabled",
			"admin_disabled_captcha", "admin_disabled_oauth", "admin_disabled_smtp", "admin_reset_reason", "admin_updated_by",
			"created_at", "updated_at",
		}).AddRow(
			int64(8), service.SubsiteCaptchaProviderTurnstile, []byte(`{"turnstile_site_key":"k1"}`), "corrupt-captcha-ciphertext!!!",
			[]byte(`{}`), "",
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
			false, false, false, "reset smtp", int64(1),
			now, now,
		))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT smtp_mode, smtp_provider, smtp_cloudflare_account_id, smtp_host, smtp_port, smtp_username, smtp_from_email, smtp_from_name, smtp_use_tls, smtp_password_enc, admin_disabled_smtp`)).
		WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{
			"smtp_mode", "smtp_provider", "smtp_cloudflare_account_id", "smtp_host", "smtp_port", "smtp_username", "smtp_from_email", "smtp_from_name", "smtp_use_tls", "smtp_password_enc", "admin_disabled_smtp",
		}).AddRow(
			service.SubsiteSMTPModeInheritPlatform, service.EmailRelayProviderSMTP, "", "", 587, "", "", "", true, "", false,
		))

	subCtx := service.WithSubsiteTenant(ctx, &service.SubsiteTenant{
		ID: 8, Status: service.SubsiteStatusActive, Domain: "sub8.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	})
	smtpCfg, err := emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.NotNil(t, smtpCfg)
	require.Equal(t, "smtp.platform.example", smtpCfg.Host)
	require.NoError(t, mock.ExpectationsWereMet())
}
