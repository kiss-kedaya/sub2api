//go:build unit

package backup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type toggleDecryptEncryptor struct {
	failDecrypt bool
}

func (e *toggleDecryptEncryptor) Encrypt(plaintext string) (string, error) {
	return "ENC:" + plaintext, nil
}

func (e *toggleDecryptEncryptor) Decrypt(ciphertext string) (string, error) {
	if e.failDecrypt {
		return "", errors.New("cipher: message authentication failed")
	}
	if strings.HasPrefix(ciphertext, "ENC:") {
		return strings.TrimPrefix(ciphertext, "ENC:"), nil
	}
	return "", errors.New("invalid ciphertext format")
}

func TestBackupService_S3CorruptedSecretRecoveryAndFailClosed(t *testing.T) {
	ctx := context.Background()
	repo := newMockSettingRepo()
	enc := &toggleDecryptEncryptor{}
	var factoryCalls atomic.Int32
	var lastFactorySecret string
	factory := func(_ context.Context, cfg *BackupS3Config) (BackupObjectStore, error) {
		factoryCalls.Add(1)
		lastFactorySecret = cfg.SecretAccessKey
		return newMockObjectStore(), nil
	}
	cfg := &config.Config{
		Database: config.DatabaseConfig{Host: "localhost", Port: 5432, User: "test", DBName: "testdb"},
		Totp:     config.TotpConfig{EncryptionKey: "0123456789abcdef0123456789abcdef", EncryptionKeyConfigured: true},
	}
	svc := NewBackupService(repo, cfg, enc, factory, &mockDumper{dumpData: []byte("dump")})

	// 1. Save valid S3 config.
	saved, err := svc.UpdateS3Config(ctx, BackupS3Config{
		Bucket:          "prod-backups",
		Region:          "auto",
		AccessKeyID:     "AKIA_ORIG",
		SecretAccessKey: "plain-secret-v1",
		Prefix:          "backups",
	})
	require.NoError(t, err)
	require.Empty(t, saved.SecretAccessKey)
	require.True(t, saved.SecretConfigured)

	rawBefore, err := repo.GetValue(ctx, settingKeyBackupS3Config)
	require.NoError(t, err)
	require.Contains(t, rawBefore, "ENC:plain-secret-v1")

	// 2. Simulate encryption key mismatch / ciphertext corruption.
	enc.failDecrypt = true

	// GetS3Config must NOT 500; returns editable config with SecretConfigured=false.
	got, err := svc.GetS3Config(ctx)
	require.NoError(t, err)
	require.Equal(t, "prod-backups", got.Bucket)
	require.Equal(t, "AKIA_ORIG", got.AccessKeyID)
	require.Empty(t, got.SecretAccessKey)
	require.False(t, got.SecretConfigured)
	require.False(t, svc.IsS3Configured(ctx))

	// UpdateS3Config with empty secret MUST fail closed and NOT double-encrypt ciphertext.
	_, err = svc.UpdateS3Config(ctx, BackupS3Config{
		Bucket:      "prod-backups",
		Region:      "auto",
		AccessKeyID: "AKIA_CHANGED",
		Prefix:      "backups-v2",
	})
	require.ErrorIs(t, err, ErrBackupS3SecretCorrupt)

	rawAfterFailedSave, err := repo.GetValue(ctx, settingKeyBackupS3Config)
	require.NoError(t, err)
	require.Equal(t, rawBefore, rawAfterFailedSave, "failed save must never double-encrypt or overwrite stored ciphertext")
	require.NotContains(t, rawAfterFailedSave, "ENC:ENC:")

	// Runtime S3 load, TestS3Connection (empty secret), and backup execution MUST fail closed
	// rather than passing ciphertext as AWS secret access key.
	_, err = svc.LoadS3Config(ctx)
	require.ErrorIs(t, err, ErrBackupS3SecretCorrupt)

	err = svc.TestS3Connection(ctx, BackupS3Config{
		Bucket:      "prod-backups",
		Region:      "auto",
		AccessKeyID: "AKIA_ORIG",
	})
	require.ErrorIs(t, err, ErrBackupS3SecretCorrupt)

	_, err = svc.StartBackup(ctx, "manual", 14)
	require.ErrorIs(t, err, ErrBackupS3SecretCorrupt)
	require.Zero(t, factoryCalls.Load(), "S3 client factory must never be called with undecryptable ciphertext")

	// 3. Recovery: operator enters a fresh secret_access_key -> bypasses corrupt load and overwrites cleanly.
	enc.failDecrypt = false
	recovered, err := svc.UpdateS3Config(ctx, BackupS3Config{
		Bucket:          "prod-backups",
		Region:          "auto",
		AccessKeyID:     "AKIA_NEW",
		SecretAccessKey: "plain-secret-v2",
		Prefix:          "backups",
	})
	require.NoError(t, err)
	require.Empty(t, recovered.SecretAccessKey)
	require.True(t, recovered.SecretConfigured)

	rawRecovered, err := repo.GetValue(ctx, settingKeyBackupS3Config)
	require.NoError(t, err)
	var persisted BackupS3Config
	require.NoError(t, json.Unmarshal([]byte(rawRecovered), &persisted))
	require.Equal(t, "ENC:plain-secret-v2", persisted.SecretAccessKey)

	require.NoError(t, svc.TestS3Connection(ctx, BackupS3Config{
		Bucket:      "prod-backups",
		Region:      "auto",
		AccessKeyID: "AKIA_NEW",
	}))
	require.Equal(t, int32(1), factoryCalls.Load())
	require.Equal(t, "plain-secret-v2", lastFactorySecret)
}
