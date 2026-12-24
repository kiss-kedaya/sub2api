package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	securitySecretKeyJWT        = "jwt_secret"
	securitySecretKeyTOTP       = "totp_encryption_key"
	securitySecretReadRetryMax  = 5
	securitySecretReadRetryWait = 10 * time.Millisecond
)

var readRandomBytes = rand.Read

func ensureBootstrapSecrets(ctx context.Context, client *ent.Client, cfg *config.Config) error {
	if client == nil {
		return fmt.Errorf("nil ent client")
	}
	if cfg == nil {
		return fmt.Errorf("nil config")
	}
	if readOnlyBootstrapSecrets() {
		if err := loadIsolatedTestJWTSecret(cfg); err != nil {
			return err
		}
		return ensureTOTPInstallationKey(ctx, client, cfg, true)
	}

	cfg.JWT.Secret = strings.TrimSpace(cfg.JWT.Secret)
	if cfg.JWT.Secret != "" {
		if isPlaceholderJWTSecret(cfg.JWT.Secret) {
			return fmt.Errorf("configured jwt secret must not be a default placeholder; provide a unique secret of at least 32 bytes")
		}
		if len([]byte(cfg.JWT.Secret)) < 32 {
			return fmt.Errorf("secret %q must be at least 32 bytes", securitySecretKeyJWT)
		}
		// Environment/config JWT_SECRET is authoritative: never write it into
		// security_secrets and never let a database row overwrite it.
		if storedSecret, err := querySecuritySecretValue(ctx, client, securitySecretKeyJWT); err == nil {
			if strings.TrimSpace(storedSecret) != cfg.JWT.Secret {
				log.Println("Warning: JWT_SECRET from the deployment environment differs from the legacy jwt_secret row in security_secrets; using the environment secret and ignoring the database row. Delete the stale security_secrets.jwt_secret row.")
			} else {
				log.Println("Warning: legacy jwt_secret row still exists in security_secrets while JWT_SECRET is configured via environment; using the environment secret. Delete the stale security_secrets.jwt_secret row.")
			}
		} else if !isSecretNotFoundError(err) {
			log.Printf("Warning: unable to check legacy jwt_secret row in security_secrets: %v", err)
		}
		return ensureTOTPInstallationKey(ctx, client, cfg, false)
	}

	secret, created, err := getOrCreateGeneratedSecuritySecret(ctx, client, securitySecretKeyJWT, 32)
	if err != nil {
		return fmt.Errorf("ensure jwt secret: %w", err)
	}
	cfg.JWT.Secret = secret

	if created {
		log.Println("Warning: JWT secret auto-generated and persisted to database. Consider rotating to a managed secret for production.")
	}
	return ensureTOTPInstallationKey(ctx, client, cfg, false)
}

// ensureTOTPInstallationKey supplies the same durable installation key to TOTP,
// payment configuration and the wallet. The deployment configuration
// (TOTP_ENCRYPTION_KEY / totp.encryption_key) is authoritative. A key that is
// still stored in security_secrets is a transition fallback so an environment
// that has not migrated yet keeps working; every fallback is logged. An
// environment key is never persisted into the database, so deleting the
// transitional row is permanent, and a missing key alongside existing
// ciphertext still fails closed instead of silently minting a replacement that
// can decrypt nothing.
func ensureTOTPInstallationKey(ctx context.Context, client *ent.Client, cfg *config.Config, readOnly bool) error {
	configured := cfg.Totp.HasPersistentEncryptionKey()
	configuredKey := strings.TrimSpace(cfg.Totp.EncryptionKey)
	if configured {
		if err := validateTOTPInstallationKey(configuredKey); err != nil {
			return fmt.Errorf("configured TOTP installation key: %w", err)
		}
	}

	storedValue, err := querySecuritySecretValue(ctx, client, securitySecretKeyTOTP)
	rowPresent := err == nil
	if err != nil && !isSecretNotFoundError(err) {
		return fmt.Errorf("load TOTP installation key: %w", err)
	}
	if readOnly && !rowPresent && !configured {
		return fmt.Errorf("read-only crypto test mode requires an existing persistent installation key or an explicitly configured TOTP_ENCRYPTION_KEY")
	}

	var key string
	switch {
	case configured && rowPresent:
		// The environment is authoritative during the migration window. A
		// mismatch is a deployment mistake worth a warning, not a startup
		// failure: refusing to boot would let a stale database row block the
		// change that moves the key out of the database.
		if !strings.EqualFold(strings.TrimSpace(storedValue), configuredKey) {
			log.Println("Warning: TOTP_ENCRYPTION_KEY from the deployment environment differs from the installation key stored in security_secrets; using the environment key. Restore the original value if existing two-factor and wallet ciphertext must stay readable, then delete the stale database row.")
		}
		key = configuredKey
	case configured:
		// Environment-only deployment. The key is not written to the database.
		// Still authenticate every durable secret before serving traffic: a
		// wrong environment key would silently break every two-factor login.
		if !readOnly {
			if err := inspectLegacyInstallationSecrets(ctx, client, configuredKey, true); err != nil {
				return err
			}
		}
		key = configuredKey
	case rowPresent:
		if !readOnly {
			log.Println("Warning: TOTP_ENCRYPTION_KEY is not configured; using the legacy installation key stored in security_secrets. Move that value into the deployment environment (sub2api -export-totp-key) and delete the database row.")
		}
		key = strings.TrimSpace(storedValue)
		cfg.Totp.EncryptionKeySource = config.TotpEncryptionKeySourceDatabase
	default:
		if readOnly {
			return fmt.Errorf("read-only crypto test mode requires an existing persistent installation key or an explicitly configured TOTP_ENCRYPTION_KEY")
		}
		// First boot. A legacy deployment's explicit key must authenticate
		// every durable secret BEFORE it can become the installation key. With
		// no key, even one existing ciphertext forbids creating a replacement.
		if err := inspectLegacyInstallationSecrets(ctx, client, configuredKey, configured); err != nil {
			return err
		}
		if configured {
			key = configuredKey
		} else {
			// Discard config.Load's temporary key. Atomic insert-or-read keeps
			// concurrent first boots on one generated installation key.
			key, _, err = getOrCreateGeneratedSecuritySecret(ctx, client, securitySecretKeyTOTP, 32)
			if err != nil {
				return fmt.Errorf("persist TOTP installation key: %w", err)
			}
			log.Println("Warning: no TOTP_ENCRYPTION_KEY was configured; generated an installation key and persisted it in security_secrets. Export it to the deployment environment (sub2api -export-totp-key) and delete the database row.")
			cfg.Totp.EncryptionKeySource = config.TotpEncryptionKeySourceDatabase
		}
	}
	if configured {
		cfg.Totp.EncryptionKeySource = config.TotpEncryptionKeySourceEnv
	}
	if err := validateTOTPInstallationKey(key); err != nil {
		return fmt.Errorf("stored TOTP installation key: %w", err)
	}
	cfg.Totp.EncryptionKey = key
	cfg.Totp.EncryptionKeyPersistent = true
	return nil
}

// walletCiphertextUsableWithInstallationKey reports whether the installation
// key can still operate the wallet's at-rest ciphertext. A v2 vault is sealed
// with the installation key itself and must decrypt. A v3 vault is sealed with
// a browser-held data key, so the installation key only has to unseal the
// server-held share A: a locked v3 vault is the supported steady state after
// the shard migration, not a wrong-key symptom.
func walletCiphertextUsableWithInstallationKey(ctx context.Context, db *sql.DB, keyHex string) bool {
	return cryptopay.WalletCiphertextUsableWithInstallationKey(ctx, db, keyHex)
}

// inspectLegacyInstallationSecrets runs only before first registration. Every
// durable consumer of the shared AES key belongs here, including disabled and
// soft-deleted records. Queries stream values and never include user identities
// or secret material in errors. JWT-derived Live attestations, plugin UI tokens,
// and other short-lived capabilities do not use this persistent-key inventory.
func inspectLegacyInstallationSecrets(ctx context.Context, client *ent.Client, keyHex string, verify bool) error {
	var encryptor service.SecretEncryptor
	var key []byte
	if verify {
		var err error
		encryptor, err = NewAESEncryptor(&config.Config{Totp: config.TotpConfig{EncryptionKey: keyHex}})
		if err != nil {
			return fmt.Errorf("invalid installation encryption key")
		}
		key, _ = hex.DecodeString(keyHex)
		defer clear(key)
	}
	check := func(source, format, value string) error {
		if value == "" {
			return nil
		}
		if format == "aes_optional_plaintext" {
			// Classify the legacy plaintext compatibility case before requiring
			// any key: plaintext has no installation-key dependency.
			decoded, err := base64.StdEncoding.DecodeString(value)
			if err != nil || len(decoded) < 12+16 {
				return nil
			}
		}
		if !verify {
			return fmt.Errorf("existing encrypted %s requires the original TOTP_ENCRYPTION_KEY before installation-key bootstrap", source)
		}
		valid := false
		switch format {
		case "aes", "aes_optional_plaintext":
			_, err := encryptor.Decrypt(value)
			valid = err == nil
		case "payment":
			// Support both current v2-prefixed ciphertext ("v2:iv:authTag:ciphertext")
			// and legacy 3-part ciphertext ("iv:authTag:ciphertext"). Non-ciphertext
			// values fail closed here (plaintext JSON rows are already filtered above).
			if payment.IsEncryptedProviderConfig(value) {
				_, err := payment.DecryptProviderConfig(value, key)
				valid = err == nil
			}
		case "wallet":
			// Reuse the wallet's domain-separated cipher and format checks.
			// This call occurs after settings rows are closed, so a one-connection
			// pool cannot deadlock on the wallet's read.
			db, err := ProvideSQLDB(client)
			if err == nil {
				valid = walletCiphertextUsableWithInstallationKey(ctx, db, keyHex)
			}
		}
		if !valid {
			return fmt.Errorf("configured installation key cannot decrypt existing %s; no installation key was registered", source)
		}
		return nil
	}
	stream := func(source, query string, visit func(string) error) error {
		rows, err := client.QueryContext(ctx, query)
		if err != nil {
			return fmt.Errorf("inspect installation secrets in %s failed", source)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var value string
			if rows.Scan(&value) != nil {
				return fmt.Errorf("inspect installation secrets in %s failed", source)
			}
			if err := visit(value); err != nil {
				return err
			}
		}
		if rows.Err() != nil {
			return fmt.Errorf("inspect installation secrets in %s failed", source)
		}
		return nil
	}
	for _, field := range []struct{ source, query string }{
		{"TOTP authenticators", `SELECT totp_secret_encrypted FROM users WHERE totp_secret_encrypted IS NOT NULL AND totp_secret_encrypted <> ''`},
		{"Bark device keys", `SELECT bark_device_key_encrypted FROM users WHERE bark_device_key_encrypted <> ''`},
		{"user notification webhook URLs", `SELECT webhook_url_encrypted FROM user_notification_channels WHERE webhook_url_encrypted <> ''`},
		{"user notification webhook secrets", `SELECT secret_encrypted FROM user_notification_channels WHERE secret_encrypted <> ''`},
		{"channel monitor keys", `SELECT api_key_encrypted FROM channel_monitors WHERE api_key_encrypted <> ''`},
		{"plugin configuration", `SELECT config_encrypted FROM sub2api_plugin_installations WHERE config_encrypted <> ''`},
	} {
		if err := stream(field.source, field.query, func(value string) error { return check(field.source, "aes", value) }); err != nil {
			return err
		}
	}
	if err := stream("Ollama sessions", `SELECT extra FROM accounts WHERE extra IS NOT NULL`, func(raw string) error {
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &fields) != nil {
			return fmt.Errorf("inspect installation secrets in account metadata failed")
		}
		if session, ok := fields[service.OllamaCloudUsageSessionExtraKey]; ok && string(session) != "null" {
			var value string
			if json.Unmarshal(session, &value) != nil {
				return fmt.Errorf("inspect installation secrets in Ollama sessions failed")
			}
			return check("Ollama sessions", "aes", value)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := stream("payment provider configuration", `SELECT config FROM payment_provider_instances WHERE config <> ''`, func(value string) error {
		if json.Valid([]byte(value)) {
			return nil // Pre-encryption plaintext JSON has no installation-key dependency.
		}
		return check("payment provider configuration", "payment", value)
	}); err != nil {
		return err
	}
	// Collect this bounded settings subset before wallet validation re-reads it.
	rows, err := client.QueryContext(ctx, `SELECT key, value FROM settings WHERE key IN ('backup_s3_config','image_storage_config','prompt_audit_config','crypto.signer.vault') AND value <> ''`)
	if err != nil {
		return fmt.Errorf("inspect installation secrets in settings failed")
	}
	values := map[string]string{}
	for rows.Next() {
		var name, value string
		if rows.Scan(&name, &value) != nil {
			_ = rows.Close()
			return fmt.Errorf("inspect installation secrets in settings failed")
		}
		values[name] = value
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return fmt.Errorf("inspect installation secrets in settings failed")
	}
	for _, name := range []string{"backup_s3_config", "image_storage_config", "prompt_audit_config"} {
		raw := values[name]
		if raw == "" {
			continue
		}
		var stored struct {
			SecretAccessKey string `json:"secret_access_key"`
			Endpoints       []struct {
				TokenCiphertext string `json:"token_ciphertext"`
			} `json:"endpoints"`
		}
		if json.Unmarshal([]byte(raw), &stored) != nil {
			return fmt.Errorf("inspect installation secrets in %s failed", name)
		}
		if name == "prompt_audit_config" {
			for _, endpoint := range stored.Endpoints {
				if err := check("prompt audit node tokens", "aes", endpoint.TokenCiphertext); err != nil {
					return err
				}
			}
		} else if err := check(name, "aes_optional_plaintext", stored.SecretAccessKey); err != nil {
			return err
		}
	}
	return check("wallet seeds", "wallet", values["crypto.signer.vault"])
}

func validateTOTPInstallationKey(value string) error {
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return fmt.Errorf("must be 32 bytes encoded as 64 hexadecimal characters")
	}
	return nil
}

func readOnlyBootstrapSecrets() bool {
	return service.CryptoAdminTestMode()
}

func loadIsolatedTestJWTSecret(cfg *config.Config) error {
	secret := strings.TrimSpace(cfg.JWT.Secret)
	if len([]byte(secret)) < 32 {
		return fmt.Errorf("a separate JWT_SECRET of at least 32 bytes is required in read-only test mode")
	}
	cfg.JWT.Secret = secret
	return nil
}

func getOrCreateGeneratedSecuritySecret(ctx context.Context, client *ent.Client, key string, byteLength int) (string, bool, error) {
	existingValue, err := querySecuritySecretValue(ctx, client, key)
	if err == nil {
		value := strings.TrimSpace(existingValue)
		if len([]byte(value)) < 32 {
			return "", false, fmt.Errorf("stored secret %q must be at least 32 bytes", key)
		}
		return value, false, nil
	}
	if !isSecretNotFoundError(err) {
		return "", false, err
	}

	generated, err := generateHexSecret(byteLength)
	if err != nil {
		return "", false, err
	}

	if err := insertSecuritySecretIfAbsent(ctx, client, key, generated); err != nil {
		if !isSQLNoRowsError(err) {
			return "", false, err
		}
	}

	storedValue, err := querySecuritySecretWithRetry(ctx, client, key)
	if err != nil {
		return "", false, err
	}
	value := strings.TrimSpace(storedValue)
	if len([]byte(value)) < 32 {
		return "", false, fmt.Errorf("stored secret %q must be at least 32 bytes", key)
	}
	return value, value == generated, nil
}

func isPlaceholderJWTSecret(secret string) bool {
	switch strings.ToLower(strings.TrimSpace(secret)) {
	case "change-me-in-production",
		"changeme",
		"secret",
		"password",
		"123456",
		"12345678",
		"admin",
		"jwt-secret",
		"00000000000000000000000000000000":
		return true
	default:
		return false
	}
}

func querySecuritySecretValue(ctx context.Context, client *ent.Client, key string) (string, error) {
	var value string
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, client),
		`SELECT value FROM security_secrets WHERE key = $1`,
		[]any{key},
		&value,
	)
	if err != nil {
		return "", err
	}
	return value, nil
}

func insertSecuritySecretIfAbsent(ctx context.Context, client *ent.Client, key, value string) error {
	if len(key) == 0 || len(key) > 100 {
		return fmt.Errorf("security secret key length must be between 1 and 100 bytes")
	}
	if len(value) == 0 {
		return fmt.Errorf("security secret value must not be empty")
	}
	now := time.Now().UTC()
	_, err := clientFromContext(ctx, client).ExecContext(
		ctx,
		`INSERT INTO security_secrets (key, value, created_at, updated_at) VALUES ($1, $2, $3, $4) ON CONFLICT (key) DO NOTHING`,
		key,
		value,
		now,
		now,
	)
	return err
}

func querySecuritySecretWithRetry(ctx context.Context, client *ent.Client, key string) (string, error) {
	var lastErr error
	for attempt := 0; attempt <= securitySecretReadRetryMax; attempt++ {
		stored, err := querySecuritySecretValue(ctx, client, key)
		if err == nil {
			return stored, nil
		}
		if !isSecretNotFoundError(err) {
			return "", err
		}
		lastErr = err
		if attempt == securitySecretReadRetryMax {
			break
		}

		timer := time.NewTimer(securitySecretReadRetryWait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	return "", lastErr
}

func isSecretNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	return ent.IsNotFound(err) || isSQLNoRowsError(err)
}

func isSQLNoRowsError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), "no rows in result set")
}

func generateHexSecret(byteLength int) (string, error) {
	if byteLength <= 0 {
		byteLength = 32
	}
	buf := make([]byte, byteLength)
	if _, err := readRandomBytes(buf); err != nil {
		return "", fmt.Errorf("generate random secret: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
