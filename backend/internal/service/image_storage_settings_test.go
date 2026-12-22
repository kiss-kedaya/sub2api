//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	subbackup "github.com/Wei-Shaw/sub2api/internal/service/backup"
	"github.com/stretchr/testify/require"
)

type stubSettingRepo struct {
	mu     sync.Mutex
	values map[string]string
}

func newStubSettingRepo() *stubSettingRepo {
	return &stubSettingRepo{values: map[string]string{}}
}

func (r *stubSettingRepo) Get(context.Context, string) (*Setting, error) { return nil, nil }
func (r *stubSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[key], nil
}

func (r *stubSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return nil
}
func (r *stubSettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
}
func (r *stubSettingRepo) SetMultiple(context.Context, map[string]string) error { return nil }
func (r *stubSettingRepo) GetAll(context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}
func (r *stubSettingRepo) Delete(context.Context, string) error { return nil }

// reversibleEncryptor stands in for AES: prefixed so a test can tell ciphertext
// from plaintext, and so decrypting a plaintext value fails like the real one.
type reversibleEncryptor struct{}

func (reversibleEncryptor) Encrypt(plaintext string) (string, error) {
	return "enc:" + plaintext, nil
}

func (reversibleEncryptor) Decrypt(ciphertext string) (string, error) {
	rest, ok := strings.CutPrefix(ciphertext, "enc:")
	if !ok {
		return "", errors.New("not encrypted")
	}
	return rest, nil
}

type recordingStorage struct{ saved []string }

func (s *recordingStorage) Save(_ context.Context, key, _ string, _ []byte) (string, error) {
	s.saved = append(s.saved, key)
	return "https://cdn.example.com/" + key, nil
}

func newImageStorageFixture(t *testing.T, fallback config.ImageStorageConfig) (*ImageStorageSettingService, *stubSettingRepo, *[]config.ImageStorageConfig) {
	return newImageStorageFixtureWithKey(t, fallback, true)
}

func newImageStorageFixtureWithKey(t *testing.T, fallback config.ImageStorageConfig, encryptionKeyConfigured bool) (*ImageStorageSettingService, *stubSettingRepo, *[]config.ImageStorageConfig) {
	t.Helper()
	repo := newStubSettingRepo()
	encryptor := reversibleEncryptor{}
	backup := NewBackupService(repo, &config.Config{
		Totp: config.TotpConfig{EncryptionKeyConfigured: encryptionKeyConfigured},
	}, encryptor, nil, nil)

	var built []config.ImageStorageConfig
	factory := func(_ context.Context, cfg *config.ImageStorageConfig) (ImageStorage, error) {
		built = append(built, *cfg)
		return &recordingStorage{}, nil
	}
	return NewImageStorageSettingService(repo, encryptor, backup, factory, fallback), repo, &built
}

func seedBackupS3(t *testing.T, repo *stubSettingRepo, cfg subbackup.BackupS3Config) {
	t.Helper()
	cfg.SecretAccessKey = "enc:" + cfg.SecretAccessKey
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, repo.Set(context.Background(), subbackup.SettingKeyBackupS3Config, string(data)))
}

// The admin switch must take effect without a restart: that is the entire point
// of moving image_storage out of config.yaml (#4542).
func TestImageTaskOffloadDisabledBetweenAcceptanceAndCompletion(t *testing.T) {
	ctx := t.Context()
	settings, repo, _ := newImageStorageFixture(t, config.ImageStorageConfig{})
	seedBackupS3(t, repo, subbackup.BackupS3Config{Bucket: "local-images", AccessKeyID: t.Name(), SecretAccessKey: t.Name()})
	_, err := settings.Update(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true})
	require.NoError(t, err)
	store := &imageTaskMemoryStore{}
	tasks := NewImageTaskServiceWithResolver(store, settings.Resolver(), 0, 0)
	require.True(t, tasks.Enabled())
	owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
	task, err := tasks.Create(ctx, owner)
	require.NoError(t, err)
	_, err = settings.Update(ctx, ImageStorageSettings{Enabled: false, ReuseBackupS3: true})
	require.NoError(t, err)
	require.False(t, tasks.Enabled())
	require.NoError(t, tasks.Complete(ctx, task.ID, 200, json.RawMessage(`{"data":[{"b64_json":"aW1hZ2U="}]}`)))
	result, err := tasks.Get(ctx, owner, task.ID)
	require.NoError(t, err)
	require.Equal(t, ImageTaskStatusFailed, result.Status)
	require.Equal(t, 503, result.HTTPStatus)
	require.Empty(t, result.Result)
	require.Empty(t, store.task.Result)
}

func TestImageTaskStageBillingOffloadDisabledBetweenAcceptanceAndStage(t *testing.T) {
	ctx := t.Context()
	settings, repo, _ := newImageStorageFixture(t, config.ImageStorageConfig{})
	seedBackupS3(t, repo, subbackup.BackupS3Config{Bucket: "local-images", AccessKeyID: t.Name(), SecretAccessKey: t.Name()})
	_, err := settings.Update(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true})
	require.NoError(t, err)
	store := &imageTaskMemoryStore{}
	tasks := NewImageTaskServiceWithResolver(store, settings.Resolver(), 0, 0)
	owner := ImageTaskOwner{UserID: 1, APIKeyID: 2}
	task, err := tasks.Create(ctx, owner)
	require.NoError(t, err)
	_, err = settings.Update(ctx, ImageStorageSettings{Enabled: false, ReuseBackupS3: true})
	require.NoError(t, err)
	require.NoError(t, tasks.StageBilling(ctx, task.ID, 200, json.RawMessage(`{"data":[{"b64_json":"aW1hZ2U="}]}`)))
	result, err := tasks.Get(ctx, owner, task.ID)
	require.NoError(t, err)
	require.Equal(t, ImageTaskStatusFailed, result.Status)
	require.Equal(t, 503, result.HTTPStatus)
	require.Empty(t, result.Result)
	require.Empty(t, store.task.Result)
	require.Empty(t, store.task.PendingResult)
}

func TestImageStorageSettingsToggleTakesEffectWithoutRestart(t *testing.T) {
	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})
	ctx := context.Background()
	seedBackupS3(t, repo, subbackup.BackupS3Config{
		Endpoint: "https://acct.r2.cloudflarestorage.com", Region: "auto",
		Bucket: "backup-bucket", AccessKeyID: "ak", SecretAccessKey: "sk",
		Prefix: "backups/",
	})

	uploader, enabled := svc.resolve()
	require.False(t, enabled, "disabled until an admin turns it on")
	require.Nil(t, uploader)

	_, err := svc.Update(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true})
	require.NoError(t, err)

	uploader, enabled = svc.resolve()
	require.True(t, enabled, "saving the setting must enable the feature immediately")
	require.NotNil(t, uploader)

	_, err = svc.Update(ctx, ImageStorageSettings{Enabled: false, ReuseBackupS3: true})
	require.NoError(t, err)
	_, enabled = svc.resolve()
	require.False(t, enabled, "turning it back off must also apply immediately")

	require.Len(t, *built, 1, "the S3 client is built only when the feature is on")
}

func TestImageStorageSettingsReuseBackupCredentials(t *testing.T) {
	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})
	ctx := context.Background()
	seedBackupS3(t, repo, subbackup.BackupS3Config{
		Endpoint: "https://acct.r2.cloudflarestorage.com", Region: "wnam",
		Bucket: "backup-bucket", AccessKeyID: "backup-ak", SecretAccessKey: "backup-sk",
		Prefix: "backups/", ForcePathStyle: true,
	})

	_, err := svc.Update(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true, Prefix: "images"})
	require.NoError(t, err)
	_, enabled := svc.resolve()
	require.True(t, enabled)

	require.Len(t, *built, 1)
	got := (*built)[0]
	require.Equal(t, "https://acct.r2.cloudflarestorage.com", got.Endpoint)
	require.Equal(t, "wnam", got.Region)
	require.Equal(t, "backup-ak", got.AccessKeyID)
	require.Equal(t, "backup-sk", got.SecretAccessKey, "the backup secret must be decrypted before use")
	require.True(t, got.ForcePathStyle)
	require.Equal(t, "backup-bucket", got.Bucket, "an empty bucket falls back to the backup bucket")
	require.Equal(t, "images/", got.Prefix, "images stay under their own prefix so they never collide with backups/")

	// Reusing must not duplicate the secret into a second row.
	raw, err := repo.GetValue(ctx, settingKeyImageStorageConfig)
	require.NoError(t, err)
	require.NotContains(t, raw, "backup-sk")
	require.NotContains(t, raw, "enc:")
}

func TestImageStorageSettingsOwnCredentialsAreEncryptedAndMasked(t *testing.T) {
	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})
	ctx := context.Background()

	saved, err := svc.Update(ctx, ImageStorageSettings{
		Enabled: true, Bucket: "my-images",
		Endpoint:    "https://acct.r2.cloudflarestorage.com",
		AccessKeyID: "ak", SecretAccessKey: "super-secret",
	})
	require.NoError(t, err)
	require.Empty(t, saved.SecretAccessKey, "the response must never echo the secret back")

	raw, err := repo.GetValue(ctx, settingKeyImageStorageConfig)
	require.NoError(t, err)
	require.NotContains(t, raw, `"secret_access_key":"super-secret"`, "the secret must be encrypted at rest")
	require.Contains(t, raw, "enc:super-secret")

	fetched, err := svc.Get(ctx)
	require.NoError(t, err)
	require.Empty(t, fetched.SecretAccessKey)
	require.True(t, svc.SecretConfigured(ctx))

	_, enabled := svc.resolve()
	require.True(t, enabled)
	require.Equal(t, "super-secret", (*built)[0].SecretAccessKey, "the stored secret must be decrypted before use")

	// An update that omits the secret keeps the stored one rather than wiping it.
	_, err = svc.Update(ctx, ImageStorageSettings{
		Enabled: true, Bucket: "my-images",
		Endpoint: "https://acct.r2.cloudflarestorage.com", AccessKeyID: "ak",
	})
	require.NoError(t, err)
	svc.resolve()
	require.Equal(t, "super-secret", (*built)[1].SecretAccessKey)
}

// Persisting the service's own S3 secret must be refused when the encryption key
// is auto-generated, otherwise the ciphertext cannot be decrypted after a
// restart (#4524). Reusing the backup credentials stays allowed because it does
// not persist a second copy of the secret.
func TestImageStorageSettingsRejectSecretWithEphemeralKey(t *testing.T) {
	svc, repo, built := newImageStorageFixtureWithKey(t, config.ImageStorageConfig{}, false)
	ctx := context.Background()

	_, err := svc.Update(ctx, ImageStorageSettings{
		Enabled: true, Bucket: "my-images",
		Endpoint:    "https://acct.r2.cloudflarestorage.com",
		AccessKeyID: "ak", SecretAccessKey: "super-secret",
	})
	require.ErrorIs(t, err, subbackup.ErrSecretEncryptionKeyNotConfigured)

	raw, _ := repo.GetValue(ctx, settingKeyImageStorageConfig)
	require.Empty(t, raw, "nothing must be persisted when the secret is rejected")
	require.Empty(t, *built)

	// Reusing backup credentials does not persist a secret, so it stays allowed.
	seedBackupS3(t, repo, subbackup.BackupS3Config{
		Endpoint: "https://acct.r2.cloudflarestorage.com", Region: "auto",
		Bucket: "backup-bucket", AccessKeyID: "ak", SecretAccessKey: "sk", Prefix: "backups/",
	})
	_, err = svc.Update(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true})
	require.NoError(t, err)
}

func TestImageStorageSettingsIncompleteStaysDisabled(t *testing.T) {
	svc, _, built := newImageStorageFixture(t, config.ImageStorageConfig{})
	ctx := context.Background()

	_, err := svc.Update(ctx, ImageStorageSettings{Enabled: true, Bucket: "my-images"})
	require.NoError(t, err)

	_, enabled := svc.resolve()
	require.False(t, enabled, "missing credentials must not enable the feature")
	require.Empty(t, *built, "no client is built from an incomplete configuration")
}

// Deployments that already enabled the feature through config.yaml must keep
// working after the setting moves into the database.
func TestImageStorageSettingsFallBackToConfigFile(t *testing.T) {
	svc, _, built := newImageStorageFixture(t, config.ImageStorageConfig{
		Enabled: true, Endpoint: "https://acct.r2.cloudflarestorage.com", Region: "auto",
		Bucket: "yaml-bucket", AccessKeyID: "yaml-ak", SecretAccessKey: "yaml-sk",
		Prefix: "images/", MaxDownloadByte: 1024,
	})

	_, enabled := svc.resolve()
	require.True(t, enabled, "config.yaml still enables the feature when nothing is stored yet")
	require.Equal(t, "yaml-bucket", (*built)[0].Bucket)

	fetched, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.True(t, fetched.Enabled)
	require.Equal(t, "yaml-bucket", fetched.Bucket)
	require.Empty(t, fetched.SecretAccessKey)
}

func TestImageStorageSettingsUpdateAndResolveRejectPrivateEndpoints(t *testing.T) {
	restore := SetAdminOutboundAllowPrivateForTest(false)
	defer restore()

	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})
	ctx := context.Background()

	for name, endpoint := range map[string]string{
		"loopback":       "http://127.0.0.1:9000",
		"rfc1918":        "https://10.0.0.5:9000",
		"link-local":     "http://169.254.169.254",
		"cgnat-metadata": "http://100.100.100.200/latest/meta-data",
	} {
		t.Run("update/"+name, func(t *testing.T) {
			_, err := svc.Update(ctx, ImageStorageSettings{
				Enabled: true, Bucket: "images", Endpoint: endpoint,
				AccessKeyID: "ak", SecretAccessKey: "sk",
			})
			require.ErrorIs(t, err, ErrAdminOutboundTargetRejected)
		})
	}

	t.Run("update rejects unsafe public_base_url", func(t *testing.T) {
		stubOutboundResolver(t, "93.184.216.34")
		for _, bad := range []string{
			"javascript:alert(1)",
			"https://cdn.example.com?token=1",
			"https://cdn.example.com#frag",
			"https://user:pass@cdn.example.com",
			`https://cdn.example.com\evil`,
			"https://cdn.example.com\r\n",
		} {
			_, err := svc.Update(ctx, ImageStorageSettings{
				Enabled: true, Bucket: "images", Endpoint: "https://s3.example.com",
				PublicBaseURL: bad,
				AccessKeyID:   "ak", SecretAccessKey: "sk",
			})
			require.Error(t, err, "public_base_url %q must be rejected", bad)
			require.Contains(t, err.Error(), "public_base_url")
		}
	})

	t.Run("resolve blocks private endpoint even if written directly to settings", func(t *testing.T) {
		raw, err := json.Marshal(ImageStorageSettings{
			Enabled: true, Bucket: "images", Endpoint: "http://169.254.169.254",
			AccessKeyID: "ak", SecretAccessKey: "enc:sk",
		})
		require.NoError(t, err)
		require.NoError(t, repo.Set(ctx, settingKeyImageStorageConfig, string(raw)))
		svc.Invalidate()

		uploader, enabled := svc.resolve()
		require.False(t, enabled)
		require.Nil(t, uploader)
		require.Empty(t, *built)
	})

	t.Run("transient endpoint validation failure retries after backoff without restart", func(t *testing.T) {
		svc2, repo2, built2 := newImageStorageFixture(t, config.ImageStorageConfig{})
		now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
		svc2.now = func() time.Time { return now }

		raw, err := json.Marshal(ImageStorageSettings{
			Enabled: true, Bucket: "images", Endpoint: "https://transient.s3.example.com",
			AccessKeyID: "ak", SecretAccessKey: "enc:sk",
		})
		require.NoError(t, err)
		require.NoError(t, repo2.Set(ctx, settingKeyImageStorageConfig, string(raw)))

		// Simulate transient validation failure (e.g. temporary bad resolver answer).
		stubOutboundResolver(t, "127.0.0.1")
		uploader, enabled := svc2.resolve()
		require.False(t, enabled)
		require.Nil(t, uploader)
		require.Empty(t, *built2)

		// Within retry backoff window, resolve stays disabled without retrying.
		stubOutboundResolver(t, "93.184.216.34")
		now = now.Add(10 * time.Second)
		_, enabled = svc2.resolve()
		require.False(t, enabled)

		// After retry backoff window expires, resolve retries and recovers automatically.
		now = now.Add(imageStorageResolveRetryInterval)
		uploader, enabled = svc2.resolve()
		require.True(t, enabled)
		require.NotNil(t, uploader)
		require.Len(t, *built2, 1)
	})
}

func TestImageStorageSettings_CorruptedSecretFailClosedAndRecoverable(t *testing.T) {
	ctx := context.Background()
	stubOutboundResolver(t, "93.184.216.34")
	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})

	// 1. Store an undecryptable ciphertext (simulating encryption key rotation / DB corruption).
	corruptPayload, err := json.Marshal(ImageStorageSettings{
		Enabled:         true,
		Bucket:          "images-bucket",
		Endpoint:        "https://s3.example.com",
		Region:          "auto",
		AccessKeyID:     "AKIA_IMG",
		SecretAccessKey: "CORRUPT_CIPHERTEXT_BASE64==",
	})
	require.NoError(t, err)
	require.NoError(t, repo.Set(ctx, settingKeyImageStorageConfig, string(corruptPayload)))

	// Get must NOT 500; admin UI stays usable and SecretConfigured reports false.
	got, err := svc.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, "images-bucket", got.Bucket)
	require.Empty(t, got.SecretAccessKey)
	require.False(t, svc.SecretConfigured(ctx))

	// Update with empty secret must FAIL CLOSED instead of carrying/double-encrypting corrupt ciphertext.
	_, err = svc.Update(ctx, ImageStorageSettings{
		Enabled:     true,
		Bucket:      "images-bucket",
		Endpoint:    "https://s3.example.com",
		AccessKeyID: "AKIA_IMG_2",
	})
	require.ErrorIs(t, err, ErrImageStorageSecretCorrupt)
	rawAfter, err := repo.GetValue(ctx, settingKeyImageStorageConfig)
	require.NoError(t, err)
	require.Equal(t, string(corruptPayload), rawAfter, "failed save must not mutate or double-encrypt stored row")

	// TestConnection with empty secret fails closed without invoking factory.
	err = svc.TestConnection(ctx, ImageStorageSettings{
		Enabled:     true,
		Bucket:      "images-bucket",
		Endpoint:    "https://s3.example.com",
		AccessKeyID: "AKIA_IMG",
	})
	require.ErrorIs(t, err, ErrImageStorageSecretCorrupt)

	// Runtime effectiveConfig and resolve fail closed; factory NEVER receives ciphertext as secret.
	_, err = svc.effectiveConfig(ctx)
	require.ErrorIs(t, err, ErrImageStorageSecretCorrupt)
	uploader, enabled := svc.resolve()
	require.False(t, enabled)
	require.Nil(t, uploader)
	require.Empty(t, *built, "storage factory must never be called with undecryptable ciphertext")

	// TestConnection with a freshly supplied plaintext secret MUST work directly (not erroneously decrypted).
	require.NoError(t, svc.TestConnection(ctx, ImageStorageSettings{
		Enabled:         true,
		Bucket:          "images-bucket",
		Endpoint:        "https://s3.example.com",
		AccessKeyID:     "AKIA_IMG",
		SecretAccessKey: "fresh-plaintext-secret",
	}))
	require.Len(t, *built, 1)
	require.Equal(t, "fresh-plaintext-secret", (*built)[0].SecretAccessKey)

	// Recovery: Update with fresh secret overwrites cleanly and re-enables runtime resolution.
	saved, err := svc.Update(ctx, ImageStorageSettings{
		Enabled:         true,
		Bucket:          "images-bucket",
		Endpoint:        "https://s3.example.com",
		AccessKeyID:     "AKIA_IMG",
		SecretAccessKey: "fresh-plaintext-secret",
	})
	require.NoError(t, err)
	require.Empty(t, saved.SecretAccessKey)
	require.True(t, svc.SecretConfigured(ctx))

	uploader, enabled = svc.resolve()
	require.True(t, enabled)
	require.NotNil(t, uploader)
	require.Len(t, *built, 2)
	require.Equal(t, "fresh-plaintext-secret", (*built)[1].SecretAccessKey)
}

func TestImageStorageSettings_ReuseBackupS3FailClosedWhenBackupSecretCorrupt(t *testing.T) {
	ctx := context.Background()
	svc, repo, built := newImageStorageFixture(t, config.ImageStorageConfig{})

	corruptBackup, err := json.Marshal(subbackup.BackupS3Config{
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		Region:          "auto",
		Bucket:          "backup-bucket",
		AccessKeyID:     "backup-ak",
		SecretAccessKey: "UNDECRYPTABLE_BACKUP_SECRET",
	})
	require.NoError(t, err)
	require.NoError(t, repo.Set(ctx, subbackup.SettingKeyBackupS3Config, string(corruptBackup)))

	_, err = svc.Update(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true})
	require.NoError(t, err)
	require.False(t, svc.SecretConfigured(ctx))

	_, err = svc.effectiveConfig(ctx)
	require.ErrorIs(t, err, subbackup.ErrBackupS3SecretCorrupt)

	err = svc.TestConnection(ctx, ImageStorageSettings{Enabled: true, ReuseBackupS3: true})
	require.ErrorIs(t, err, subbackup.ErrBackupS3SecretCorrupt)

	_, enabled := svc.resolve()
	require.False(t, enabled)
	require.Empty(t, *built)
}
