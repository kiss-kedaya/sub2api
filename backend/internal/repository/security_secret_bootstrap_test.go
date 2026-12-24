package repository

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newSecuritySecretTestClient(t *testing.T) *dbent.Client {
	t.Helper()
	name := strings.ReplaceAll(t.Name(), "/", "_")
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1", name)

	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	// These durable encrypted fields are SQL-migration-only, outside Ent's
	// generated schema. Mirror their storage for real bootstrap regression tests.
	_, err = db.Exec(`ALTER TABLE users ADD COLUMN bark_device_key_encrypted TEXT NOT NULL DEFAULT ''`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE sub2api_plugin_installations (id INTEGER PRIMARY KEY, config_encrypted TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE channel_monitors (id INTEGER PRIMARY KEY, api_key_encrypted TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE user_notification_channels (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, channel_type TEXT NOT NULL, webhook_url_encrypted TEXT NOT NULL DEFAULT '', secret_encrypted TEXT NOT NULL DEFAULT '', enabled BOOLEAN NOT NULL DEFAULT FALSE)`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS security_secrets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		key TEXT NOT NULL UNIQUE,
		value TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS settings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		key TEXT NOT NULL UNIQUE,
		value TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	require.NoError(t, service.EnsurePaymentSQLiteTables(t.Context(), db))
	require.NoError(t, service.EnsureCoreHubSQLiteTables(t.Context(), db))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func mustInsertTestSetting(t *testing.T, ctx context.Context, client *dbent.Client, key, value string) {
	t.Helper()
	_, err := client.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3)`, key, value, time.Now().UTC())
	require.NoError(t, err)
}

func mustInsertTestSecuritySecret(t *testing.T, ctx context.Context, client *dbent.Client, key, value string) {
	t.Helper()
	now := time.Now().UTC()
	_, err := client.ExecContext(ctx, `INSERT INTO security_secrets (key, value, created_at, updated_at) VALUES ($1, $2, $3, $4)`, key, value, now, now)
	require.NoError(t, err)
}

func testSecuritySecretExists(t *testing.T, ctx context.Context, client *dbent.Client, key string) bool {
	t.Helper()
	var count int
	require.NoError(t, scanSingleRow(ctx, client, `SELECT COUNT(*) FROM security_secrets WHERE key = $1`, []any{key}, &count))
	return count > 0
}

func testSecuritySecretCount(t *testing.T, ctx context.Context, client *dbent.Client, key string) int {
	t.Helper()
	var count int
	if key == "" {
		require.NoError(t, scanSingleRow(ctx, client, `SELECT COUNT(*) FROM security_secrets`, nil, &count))
		return count
	}
	require.NoError(t, scanSingleRow(ctx, client, `SELECT COUNT(*) FROM security_secrets WHERE key = $1`, []any{key}, &count))
	return count
}

func mustLoadTestSecuritySecretValue(t *testing.T, ctx context.Context, client *dbent.Client, key string) string {
	t.Helper()
	val, err := querySecuritySecretValue(ctx, client, key)
	require.NoError(t, err)
	return val
}

func legacyInstallationCiphertextFixtures() map[string]func(*testing.T, *dbent.Client, string, string) {
	settingFixture := func(name string, content func(string) any) func(*testing.T, *dbent.Client, string, string) {
		return func(t *testing.T, client *dbent.Client, _, encrypted string) {
			raw, err := json.Marshal(content(encrypted))
			require.NoError(t, err)
			mustInsertTestSetting(t, t.Context(), client, name, string(raw))
		}
	}
	return map[string]func(*testing.T, *dbent.Client, string, string){
		"totp": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			_, err := service.CreateUserSQL(t.Context(), client, &service.User{Email: "fixture@example.test", PasswordHash: "fixture-hash", TotpSecretEncrypted: service.UserPtr[string](encrypted), TotpEnabled: false})
			require.NoError(t, err)
		},
		"bark": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			u, err := service.CreateUserSQL(t.Context(), client, &service.User{Email: "fixture@example.test", PasswordHash: "fixture-hash"})
			require.NoError(t, err)
			_, err = client.ExecContext(t.Context(), `UPDATE users SET bark_device_key_encrypted = $1 WHERE id = $2`, encrypted, u.ID)
			require.NoError(t, err)
		},
		"user_notification_channel_url": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			u, err := service.CreateUserSQL(t.Context(), client, &service.User{Email: "fixture@example.test", PasswordHash: "fixture-hash"})
			require.NoError(t, err)
			_, err = client.ExecContext(t.Context(), `INSERT INTO user_notification_channels (id, user_id, channel_type, webhook_url_encrypted, enabled) VALUES (1, $1, 'feishu', $2, 1)`, u.ID, encrypted)
			require.NoError(t, err)
		},
		"user_notification_channel_secret": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			u, err := service.CreateUserSQL(t.Context(), client, &service.User{Email: "fixture@example.test", PasswordHash: "fixture-hash"})
			require.NoError(t, err)
			_, err = client.ExecContext(t.Context(), `INSERT INTO user_notification_channels (id, user_id, channel_type, webhook_url_encrypted, secret_encrypted, enabled) VALUES (1, $1, 'feishu', '', $2, 0)`, u.ID, encrypted)
			require.NoError(t, err)
		},
		"channel_monitor": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			_, err := client.ExecContext(t.Context(), `INSERT INTO channel_monitors (id, api_key_encrypted) VALUES (1, $1)`, encrypted)
			require.NoError(t, err)
		},
		"plugin": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			_, err := client.ExecContext(t.Context(), `INSERT INTO sub2api_plugin_installations (id, config_encrypted) VALUES (1, $1)`, encrypted)
			require.NoError(t, err)
		},
		"ollama_session": func(t *testing.T, client *dbent.Client, _, encrypted string) {
			extraJSON, err := json.Marshal(map[string]any{service.OllamaCloudUsageSessionExtraKey: encrypted})
			require.NoError(t, err)
			now := time.Now().UTC()
			_, err = client.ExecContext(
				t.Context(),
				`INSERT INTO accounts (name, platform, type, extra, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)`,
				"fixture", "openai", "api_key", string(extraJSON), now, now,
			)
			require.NoError(t, err)
		},
		"backup_s3": settingFixture("backup_s3_config", func(value string) any {
			return map[string]string{"secret_access_key": value}
		}),
		"image_storage_s3": settingFixture("image_storage_config", func(value string) any {
			return map[string]string{"secret_access_key": value}
		}),
		"audit_node_token": settingFixture("prompt_audit_config", func(value string) any {
			return map[string]any{"endpoints": []map[string]string{{"token_ciphertext": value}}}
		}),
		"legacy_payment_config": func(t *testing.T, client *dbent.Client, keyHex, _ string) {
			key, err := hex.DecodeString(keyHex)
			require.NoError(t, err)
			//nolint:staticcheck // Exercise the real historical payment format.
			encrypted, err := payment.Encrypt(`{"key":"fixture-only"}`, key)
			require.NoError(t, err)
			_, err = service.CreatePaymentProviderInstance(t.Context(), client, &service.PaymentProviderInstance{
				ProviderKey: "fixture",
				Config:      encrypted,
				Enabled:     true,
			})
			require.NoError(t, err)
		},
		"v2_payment_config": func(t *testing.T, client *dbent.Client, keyHex, _ string) {
			key, err := hex.DecodeString(keyHex)
			require.NoError(t, err)
			encrypted, err := payment.EncryptProviderConfig(`{"key":"fixture-only"}`, key)
			require.NoError(t, err)
			_, err = service.CreatePaymentProviderInstance(t.Context(), client, &service.PaymentProviderInstance{
				ProviderKey: "fixture-v2",
				Config:      encrypted,
				Enabled:     true,
			})
			require.NoError(t, err)
		},
		"wallet": func(t *testing.T, client *dbent.Client, keyHex, _ string) {
			key, err := hex.DecodeString(keyHex)
			require.NoError(t, err)
			derived, err := hkdf.Key(sha256.New, key, nil, "sub2api/crypto-wallet/seed-encryption/v2", 32)
			require.NoError(t, err)
			block, err := aes.NewCipher(derived)
			require.NoError(t, err)
			aead, err := cipher.NewGCMWithRandomNonce(block)
			require.NoError(t, err)
			// Public BIP39 test vectors, identical to wallet package fixtures.
			plain, err := json.Marshal(map[string]string{
				"deposit": "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
				"hot":     "legal winner thank year wave sausage worth useful legal winner thank yellow",
			})
			require.NoError(t, err)
			const prefix = "sub2api-wallet:v2:"
			raw := prefix + base64.StdEncoding.EncodeToString(aead.Seal(nil, nil, plain, []byte(prefix))) //nolint:gosec // G407: cipher.NewGCMWithRandomNonce 要求传入 nil nonce 并在内部随机生成
			mustInsertTestSetting(t, t.Context(), client, "crypto.signer.vault", raw)
		},
	}
}

func TestInstallationKeyFirstRegistrationAuthenticatesEveryDurableCiphertext(t *testing.T) {
	const original = "11223344556677889900aabbccddeeff00112233445566778899aabbccddeeff"
	for name, fixture := range legacyInstallationCiphertextFixtures() {
		t.Run(name, func(t *testing.T) {
			client := newSecuritySecretTestClient(t)
			encryptor, err := NewAESEncryptor(&config.Config{Totp: config.TotpConfig{EncryptionKey: original}})
			require.NoError(t, err)
			encrypted, err := encryptor.Encrypt("fixture-only-durable-secret")
			require.NoError(t, err)
			fixture(t, client, original, encrypted)

			// Temporary defaults cannot silently replace any legacy key.
			withoutKey := &config.Config{Totp: config.TotpConfig{EncryptionKey: strings.Repeat("ab", 32)}}
			err = ensureBootstrapSecrets(t.Context(), client, withoutKey)
			require.ErrorContains(t, err, "requires the original TOTP_ENCRYPTION_KEY")
			require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP))

			// A syntactically valid but incorrect key must never be registered.
			wrong := &config.Config{Totp: config.TotpConfig{EncryptionKey: strings.Repeat("ab", 32), EncryptionKeyConfigured: true}}
			err = ensureBootstrapSecrets(t.Context(), client, wrong)
			require.ErrorContains(t, err, "cannot decrypt existing")
			require.NotContains(t, err.Error(), encrypted)
			require.NotContains(t, err.Error(), wrong.Totp.EncryptionKey)
			require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP))

			correct := &config.Config{Totp: config.TotpConfig{EncryptionKey: original, EncryptionKeyConfigured: true}}
			require.NoError(t, ensureBootstrapSecrets(t.Context(), client, correct))
			require.True(t, correct.Totp.EncryptionKeyPersistent)
			require.Equal(t, config.TotpEncryptionKeySourceEnv, correct.Totp.EncryptionKeySource)
			// An environment key is authoritative and is never written back: the
			// transitional row stays absent so deleting it in the database is
			// permanent.
			require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP), "environment key must not be persisted into security_secrets")
			restarted := &config.Config{Totp: config.TotpConfig{EncryptionKey: original, EncryptionKeyConfigured: true}}
			require.NoError(t, ensureBootstrapSecrets(t.Context(), client, restarted))
			require.True(t, restarted.Totp.EncryptionKey == original, "restart must keep using the environment key")
			// Without either source a restart must fail closed instead of
			// generating a replacement that cannot decrypt the fixtures.
			missing := &config.Config{}
			require.ErrorContains(t, ensureBootstrapSecrets(t.Context(), client, missing), "requires the original TOTP_ENCRYPTION_KEY")
		})
	}
}

func TestInstallationKeyChecksAllCiphertextsBeforePersisting(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	key := strings.Repeat("ab", 32)
	encryptor, err := NewAESEncryptor(&config.Config{Totp: config.TotpConfig{EncryptionKey: key}})
	require.NoError(t, err)
	good, err := encryptor.Encrypt("fixture-only")
	require.NoError(t, err)
	fixtures := legacyInstallationCiphertextFixtures()
	fixtures["totp"](t, client, key, good)
	fixtures["plugin"](t, client, key, "corrupted-fixture-ciphertext")
	cfg := &config.Config{Totp: config.TotpConfig{EncryptionKey: key, EncryptionKeyConfigured: true}}
	require.ErrorContains(t, ensureBootstrapSecrets(t.Context(), client, cfg), "cannot decrypt existing plugin")
	require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP))
}

func TestInstallationKeyRejectsMalformedV2PaymentConfigWithoutPanic(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	key := strings.Repeat("ab", 32)
	_, err := service.CreatePaymentProviderInstance(t.Context(), client, &service.PaymentProviderInstance{
		ProviderKey: "fixture-malformed-v2",
		Config:      "v2:AA==:AA==:AA==",
		Enabled:     true,
	})
	require.NoError(t, err)

	cfg := &config.Config{Totp: config.TotpConfig{EncryptionKey: key, EncryptionKeyConfigured: true}}
	require.ErrorContains(t, ensureBootstrapSecrets(t.Context(), client, cfg), "cannot decrypt existing payment provider configuration")
	require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP))
}

func TestInstallationKeyAcceptsLegacyPlaintextS3Compatibility(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprintf("configured_%v", configured), func(t *testing.T) {
			client := newSecuritySecretTestClient(t)
			for _, name := range []string{"backup_s3_config", "image_storage_config"} {
				mustInsertTestSetting(t, t.Context(), client, name, `{"secret_access_key":"legacy-plaintext-credential"}`)
			}
			cfg := &config.Config{Totp: config.TotpConfig{EncryptionKey: strings.Repeat("ab", 32), EncryptionKeyConfigured: configured}}
			require.NoError(t, ensureBootstrapSecrets(t.Context(), client, cfg))
			require.True(t, cfg.Totp.EncryptionKeyPersistent)
			if configured {
				// The environment key is authoritative and is never written
				// back; the same environment value keeps every restart stable.
				require.Equal(t, config.TotpEncryptionKeySourceEnv, cfg.Totp.EncryptionKeySource)
				restarted := &config.Config{Totp: config.TotpConfig{EncryptionKey: cfg.Totp.EncryptionKey, EncryptionKeyConfigured: true}}
				require.NoError(t, ensureBootstrapSecrets(t.Context(), client, restarted))
				require.Equal(t, cfg.Totp.EncryptionKey, restarted.Totp.EncryptionKey)
				return
			}
			restarted := &config.Config{}
			require.NoError(t, ensureBootstrapSecrets(t.Context(), client, restarted))
			require.Equal(t, cfg.Totp.EncryptionKey, restarted.Totp.EncryptionKey, "plaintext legacy settings must permit a stable automatic installation key")
		})
	}
}

func TestInstallationKeyConcurrentFirstBootConverges(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	const instances = 6
	configs := make([]*config.Config, instances)
	errors := make([]error, instances)
	var group sync.WaitGroup
	for i := range instances {
		configs[i] = &config.Config{}
		group.Add(1)
		go func(index int) {
			defer group.Done()
			errors[index] = ensureBootstrapSecrets(t.Context(), client, configs[index])
		}(i)
	}
	group.Wait()
	for i := range instances {
		require.NoError(t, errors[i])
		require.True(t, configs[i].Totp.EncryptionKey == configs[0].Totp.EncryptionKey, "concurrent instances must share one persisted key")
	}
}

func TestEnsureBootstrapSecretsNilInputs(t *testing.T) {
	err := ensureBootstrapSecrets(context.Background(), nil, &config.Config{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "nil ent client")

	client := newSecuritySecretTestClient(t)
	err = ensureBootstrapSecrets(context.Background(), client, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "nil config")
}

func TestEnsureBootstrapSecretsGenerateAndPersistJWTSecret(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	cfg := &config.Config{}

	err := ensureBootstrapSecrets(context.Background(), client, cfg)
	require.NoError(t, err)
	require.NotEmpty(t, cfg.JWT.Secret)
	require.GreaterOrEqual(t, len([]byte(cfg.JWT.Secret)), 32)

	require.Equal(t, cfg.JWT.Secret, mustLoadTestSecuritySecretValue(t, context.Background(), client, securitySecretKeyJWT))
}

func TestEnsureBootstrapSecretsLoadExistingJWTSecret(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	mustInsertTestSecuritySecret(t, context.Background(), client, securitySecretKeyJWT, "existing-jwt-secret-32bytes-long!!!!")

	cfg := &config.Config{}
	err := ensureBootstrapSecrets(context.Background(), client, cfg)
	require.NoError(t, err)
	require.Equal(t, "existing-jwt-secret-32bytes-long!!!!", cfg.JWT.Secret)
}

func TestEnsureBootstrapSecretsReadOnlyTestModeNeverCreatesJWTSecret(t *testing.T) {
	for _, mode := range []string{"1", "t", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CRYPTO_ADMIN_TEST_MODE", mode)
			client := newSecuritySecretTestClient(t)
			cfg := &config.Config{
				JWT:  config.JWTConfig{Secret: "crypto-test-jwt-secret-never-reused-0001"},
				Totp: config.TotpConfig{EncryptionKey: strings.Repeat("a1", 32), EncryptionKeyConfigured: true},
			}
			err := ensureBootstrapSecrets(context.Background(), client, cfg)
			require.NoError(t, err)
			require.Equal(t, "crypto-test-jwt-secret-never-reused-0001", cfg.JWT.Secret)
			require.Zero(t, testSecuritySecretCount(t, context.Background(), client, ""))

			missing := &config.Config{}
			require.ErrorContains(t, ensureBootstrapSecrets(context.Background(), client, missing), "separate JWT_SECRET")
		})
	}
}

func TestTOTPInstallationKeyPersistsAcrossRestartsAndInstances(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	ctx := t.Context()
	first := &config.Config{Totp: config.TotpConfig{EncryptionKey: strings.Repeat("ab", 32)}}
	require.NoError(t, ensureBootstrapSecrets(ctx, client, first))
	require.True(t, first.Totp.EncryptionKeyPersistent)
	require.False(t, first.Totp.EncryptionKeyConfigured)
	require.NotEqual(t, strings.Repeat("ab", 32), first.Totp.EncryptionKey, "process-local default must be discarded")
	writer, err := NewAESEncryptor(first)
	require.NoError(t, err)
	ciphertext, err := writer.Encrypt("existing-authenticator-secret")
	require.NoError(t, err)

	second := &config.Config{Totp: config.TotpConfig{EncryptionKey: strings.Repeat("cd", 32)}}
	require.NoError(t, ensureBootstrapSecrets(ctx, client, second))
	require.Equal(t, first.Totp.EncryptionKey, second.Totp.EncryptionKey)
	reader, err := NewAESEncryptor(second)
	require.NoError(t, err)
	plaintext, err := reader.Decrypt(ciphertext)
	require.NoError(t, err)
	require.Equal(t, "existing-authenticator-secret", plaintext)
}

func TestTOTPInstallationKeyEnvironmentIsAuthoritativeAndNeverPersisted(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	legacy := strings.Repeat("ef", 32)
	mustInsertTestSecuritySecret(t, t.Context(), client, securitySecretKeyTOTP, legacy)

	// Without an environment key the transitional database row is used and
	// reported as the database source.
	fallback := &config.Config{}
	require.NoError(t, ensureBootstrapSecrets(t.Context(), client, fallback))
	require.Equal(t, legacy, fallback.Totp.EncryptionKey)
	require.Equal(t, config.TotpEncryptionKeySourceDatabase, fallback.Totp.EncryptionKeySource)

	// A configured environment key wins over a conflicting row and the row is
	// left untouched; deleting the row is the operator's final migration step.
	replacement := strings.Repeat("ab", 32)
	env := &config.Config{Totp: config.TotpConfig{EncryptionKey: replacement, EncryptionKeyConfigured: true}}
	require.NoError(t, ensureBootstrapSecrets(t.Context(), client, env))
	require.Equal(t, replacement, env.Totp.EncryptionKey)
	require.Equal(t, config.TotpEncryptionKeySourceEnv, env.Totp.EncryptionKeySource)
	require.Equal(t, legacy, mustLoadTestSecuritySecretValue(t, t.Context(), client, securitySecretKeyTOTP), "environment migration must not rewrite the transitional row")
}

func TestTOTPInstallationKeyEnvironmentOnlyBootstrapDoesNotWriteRow(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	key := strings.Repeat("cd", 32)
	cfg := &config.Config{Totp: config.TotpConfig{EncryptionKey: key, EncryptionKeyConfigured: true}}
	require.NoError(t, ensureBootstrapSecrets(t.Context(), client, cfg))
	require.Equal(t, key, cfg.Totp.EncryptionKey)
	require.Equal(t, config.TotpEncryptionKeySourceEnv, cfg.Totp.EncryptionKeySource)
	require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP), "an environment key must never create the transitional database row")
}

func TestTOTPInstallationKeyLogsFallbackAndMismatchWarningsWithoutKeyMaterial(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	legacy := strings.Repeat("ef", 32)
	mustInsertTestSecuritySecret(t, t.Context(), client, securitySecretKeyTOTP, legacy)

	var captured bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&captured)
	t.Cleanup(func() { log.SetOutput(previous) })

	require.NoError(t, ensureBootstrapSecrets(t.Context(), client, &config.Config{}))
	require.Contains(t, captured.String(), "using the legacy installation key stored in security_secrets")
	require.NotContains(t, captured.String(), legacy, "installation key material must never reach the logs")

	captured.Reset()
	replacement := strings.Repeat("ab", 32)
	env := &config.Config{Totp: config.TotpConfig{EncryptionKey: replacement, EncryptionKeyConfigured: true}}
	require.NoError(t, ensureBootstrapSecrets(t.Context(), client, env))
	require.Contains(t, captured.String(), "differs from the installation key stored in security_secrets")
	require.NotContains(t, captured.String(), legacy)
	require.NotContains(t, captured.String(), replacement)
}

func TestTOTPInstallationKeyMissingEverywhereFailsWithoutDataLoss(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	key := strings.Repeat("11", 32)
	encryptor, err := NewAESEncryptor(&config.Config{Totp: config.TotpConfig{EncryptionKey: key}})
	require.NoError(t, err)
	encrypted, err := encryptor.Encrypt("existing-authenticator-secret")
	require.NoError(t, err)
	user, err := service.CreateUserSQL(t.Context(), client, &service.User{Email: "fixture@example.test", PasswordHash: "fixture-hash", TotpSecretEncrypted: service.UserPtr[string](encrypted), TotpEnabled: false})
	require.NoError(t, err)

	err = ensureBootstrapSecrets(t.Context(), client, &config.Config{})
	require.ErrorContains(t, err, "requires the original TOTP_ENCRYPTION_KEY")

	// Fail closed without deleting or replacing anything: no generated row and
	// the existing ciphertext is untouched.
	require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP))
	reloaded, err := service.GetUserByIDSQL(t.Context(), client, user.ID)
	require.NoError(t, err)
	require.Equal(t, encrypted, *reloaded.TotpSecretEncrypted)
}

func TestTOTPInstallationKeyRejectsMalformedStoredKey(t *testing.T) {
	for _, value := range []string{strings.Repeat("x", 64), strings.Repeat("a", 32), strings.Repeat("ab", 33)} {
		t.Run(value, func(t *testing.T) {
			client := newSecuritySecretTestClient(t)
			mustInsertTestSecuritySecret(t, t.Context(), client, securitySecretKeyTOTP, value)
			require.ErrorContains(t, ensureBootstrapSecrets(t.Context(), client, &config.Config{}), "stored TOTP installation key")
		})
	}
}

func TestTOTPInstallationKeyNeverReplacesExistingWalletCiphertext(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	mustInsertTestSetting(t, t.Context(), client, "crypto.signer.vault", "opaque-existing-encrypted-vault")
	require.ErrorContains(t, ensureBootstrapSecrets(t.Context(), client, &config.Config{}), "requires the original")
	require.False(t, testSecuritySecretExists(t, t.Context(), client, securitySecretKeyTOTP))
}

func TestReadOnlyTOTPInstallationKeyLoadsWithoutWriting(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	client := newSecuritySecretTestClient(t)
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "isolated-review-jwt-secret-at-least-32-bytes"}}
	require.ErrorContains(t, ensureBootstrapSecrets(t.Context(), client, cfg), "existing persistent installation key")
	key := strings.Repeat("ba", 32)
	mustInsertTestSecuritySecret(t, t.Context(), client, securitySecretKeyTOTP, key)
	require.NoError(t, ensureBootstrapSecrets(t.Context(), client, cfg))
	require.Equal(t, key, cfg.Totp.EncryptionKey)
	require.True(t, cfg.Totp.EncryptionKeyPersistent)
	require.Equal(t, 1, testSecuritySecretCount(t, t.Context(), client, ""), "read-only bootstrap must not create a JWT or TOTP secret")
}

func TestEnsureBootstrapSecretsRejectInvalidStoredSecret(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	mustInsertTestSecuritySecret(t, context.Background(), client, securitySecretKeyJWT, "too-short")

	cfg := &config.Config{}
	err := ensureBootstrapSecrets(context.Background(), client, cfg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "at least 32 bytes")
}

func TestEnsureBootstrapSecretsConfiguredJWTSecretIsAuthoritativeAndNeverPersisted(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "configured-jwt-secret-32bytes-long!!"},
	}

	err := ensureBootstrapSecrets(context.Background(), client, cfg)
	require.NoError(t, err)
	require.Equal(t, "configured-jwt-secret-32bytes-long!!", cfg.JWT.Secret)
	require.False(t, testSecuritySecretExists(t, context.Background(), client, securitySecretKeyJWT),
		"explicitly configured JWT_SECRET must never be persisted into security_secrets")
}

func TestEnsureBootstrapSecretsConfiguredSecretTooShort(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "short"}}

	err := ensureBootstrapSecrets(context.Background(), client, cfg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "at least 32 bytes")
	require.False(t, testSecuritySecretExists(t, context.Background(), client, securitySecretKeyJWT))
}

func TestEnsureBootstrapSecretsRejectsPlaceholderJWTSecret(t *testing.T) {
	for _, placeholder := range []string{
		"change-me-in-production",
		"CHANGE-ME-IN-PRODUCTION",
		"00000000000000000000000000000000",
	} {
		t.Run(placeholder, func(t *testing.T) {
			client := newSecuritySecretTestClient(t)
			cfg := &config.Config{JWT: config.JWTConfig{Secret: placeholder}}
			err := ensureBootstrapSecrets(context.Background(), client, cfg)
			require.Error(t, err)
			require.Contains(t, err.Error(), "placeholder")
			require.False(t, testSecuritySecretExists(t, context.Background(), client, securitySecretKeyJWT))
		})
	}
}

func TestEnsureBootstrapSecretsConfiguredJWTSecretNeverOverwrittenByDatabaseRow(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	const dbSecret = "existing-jwt-secret-32bytes-long!!!!"
	const envSecret = "another-configured-jwt-secret-32!!!!"
	mustInsertTestSecuritySecret(t, context.Background(), client, securitySecretKeyJWT, dbSecret)

	var captured bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&captured)
	t.Cleanup(func() { log.SetOutput(previous) })

	cfg := &config.Config{JWT: config.JWTConfig{Secret: envSecret}}
	err := ensureBootstrapSecrets(context.Background(), client, cfg)
	require.NoError(t, err)

	require.Equal(t, envSecret, cfg.JWT.Secret, "environment JWT_SECRET must remain authoritative over DB row")
	require.Equal(t, dbSecret, mustLoadTestSecuritySecretValue(t, context.Background(), client, securitySecretKeyJWT),
		"existing legacy DB row must not be overwritten with env JWT_SECRET")
	require.Contains(t, captured.String(), "using the environment secret and ignoring the database row")
	require.NotContains(t, captured.String(), envSecret, "JWT_SECRET must never leak into logs")
	require.NotContains(t, captured.String(), dbSecret, "legacy DB secret must never leak into logs")
}

func TestGetOrCreateGeneratedSecuritySecretTrimmedExistingValue(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	mustInsertTestSecuritySecret(t, context.Background(), client, "trimmed_key", "  existing-trimmed-secret-32bytes-long!!  ")

	value, created, err := getOrCreateGeneratedSecuritySecret(context.Background(), client, "trimmed_key", 32)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, "existing-trimmed-secret-32bytes-long!!", value)
}

func TestGetOrCreateGeneratedSecuritySecretQueryError(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	require.NoError(t, client.Close())

	_, _, err := getOrCreateGeneratedSecuritySecret(context.Background(), client, "closed_client_key", 32)
	require.Error(t, err)
}

func TestGetOrCreateGeneratedSecuritySecretCreateValidationError(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	tooLongKey := strings.Repeat("k", 101)

	_, _, err := getOrCreateGeneratedSecuritySecret(context.Background(), client, tooLongKey, 32)
	require.Error(t, err)
}

func TestGetOrCreateGeneratedSecuritySecretConcurrentCreation(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	const goroutines = 8
	key := "concurrent_bootstrap_key"

	values := make([]string, goroutines)
	createdFlags := make([]bool, goroutines)
	errs := make([]error, goroutines)

	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			values[idx], createdFlags[idx], errs[idx] = getOrCreateGeneratedSecuritySecret(context.Background(), client, key, 32)
		}(i)
	}
	wg.Wait()

	for i := range errs {
		require.NoError(t, errs[i])
		require.NotEmpty(t, values[i])
	}
	for i := 1; i < len(values); i++ {
		require.Equal(t, values[0], values[i])
	}

	createdCount := 0
	for _, created := range createdFlags {
		if created {
			createdCount++
		}
	}
	require.GreaterOrEqual(t, createdCount, 1)
	require.LessOrEqual(t, createdCount, 1)

	require.Equal(t, 1, testSecuritySecretCount(t, context.Background(), client, key))
}

func TestGetOrCreateGeneratedSecuritySecretGenerateError(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	originalRead := readRandomBytes
	readRandomBytes = func([]byte) (int, error) {
		return 0, errors.New("boom")
	}
	t.Cleanup(func() {
		readRandomBytes = originalRead
	})

	_, _, err := getOrCreateGeneratedSecuritySecret(context.Background(), client, "gen_error_key", 32)
	require.Error(t, err)
	require.Contains(t, err.Error(), "boom")
}

func TestQuerySecuritySecretWithRetrySuccess(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	mustInsertTestSecuritySecret(t, context.Background(), client, "retry_success_key", "retry-success-jwt-secret-value-32!!")

	got, err := querySecuritySecretWithRetry(context.Background(), client, "retry_success_key")
	require.NoError(t, err)
	require.Equal(t, "retry-success-jwt-secret-value-32!!", got)
}

func TestQuerySecuritySecretWithRetryExhausted(t *testing.T) {
	client := newSecuritySecretTestClient(t)

	_, err := querySecuritySecretWithRetry(context.Background(), client, "retry_missing_key")
	require.Error(t, err)
	require.True(t, isSecretNotFoundError(err))
}

func TestQuerySecuritySecretWithRetryContextCanceled(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), securitySecretReadRetryWait/2)
	defer cancel()

	_, err := querySecuritySecretWithRetry(ctx, client, "retry_ctx_cancel_key")
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestQuerySecuritySecretWithRetryNonNotFoundError(t *testing.T) {
	client := newSecuritySecretTestClient(t)
	require.NoError(t, client.Close())

	_, err := querySecuritySecretWithRetry(context.Background(), client, "retry_closed_client_key")
	require.Error(t, err)
	require.False(t, isSecretNotFoundError(err))
}

func TestSecretNotFoundHelpers(t *testing.T) {
	require.False(t, isSecretNotFoundError(nil))
	require.False(t, isSQLNoRowsError(nil))

	require.True(t, isSQLNoRowsError(sql.ErrNoRows))
	require.True(t, isSQLNoRowsError(fmt.Errorf("wrapped: %w", sql.ErrNoRows)))
	require.True(t, isSQLNoRowsError(errors.New("sql: no rows in result set")))

	require.True(t, isSecretNotFoundError(sql.ErrNoRows))
	require.True(t, isSecretNotFoundError(errors.New("sql: no rows in result set")))
	require.False(t, isSecretNotFoundError(errors.New("some other error")))
}

func TestGenerateHexSecretReadError(t *testing.T) {
	originalRead := readRandomBytes
	readRandomBytes = func([]byte) (int, error) {
		return 0, errors.New("read random failed")
	}
	t.Cleanup(func() {
		readRandomBytes = originalRead
	})

	_, err := generateHexSecret(32)
	require.Error(t, err)
	require.Contains(t, err.Error(), "read random failed")
}

func TestGenerateHexSecretLengths(t *testing.T) {
	v1, err := generateHexSecret(0)
	require.NoError(t, err)
	require.Len(t, v1, 64)
	_, err = hex.DecodeString(v1)
	require.NoError(t, err)

	v2, err := generateHexSecret(16)
	require.NoError(t, err)
	require.Len(t, v2, 32)
	_, err = hex.DecodeString(v2)
	require.NoError(t, err)

	require.NotEqual(t, v1, v2)
}
