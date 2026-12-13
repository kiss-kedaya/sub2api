package service

import (
	"context"
	"database/sql"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/backup"
)

// Vertical subpackage compatibility aliases: all backup domain logic lives in
// internal/service/backup while preserving 100% source compatibility for
// existing callers in handler, repository, wire, and sibling services.
const (
	BackupStorageProviderS3     = backup.BackupStorageProviderS3
	BackupStorageProviderGitHub = backup.BackupStorageProviderGitHub
	settingKeyBackupS3Config    = backup.SettingKeyBackupS3Config
)

var (
	DefaultCriticalExcludeTableData = backup.DefaultCriticalExcludeTableData

	ErrBackupS3NotConfigured            = backup.ErrBackupS3NotConfigured
	ErrBackupNotFound                   = backup.ErrBackupNotFound
	ErrBackupInProgress                 = backup.ErrBackupInProgress
	ErrRestoreInProgress                = backup.ErrRestoreInProgress
	ErrBackupRecordsCorrupt             = backup.ErrBackupRecordsCorrupt
	ErrBackupS3ConfigCorrupt            = backup.ErrBackupS3ConfigCorrupt
	ErrS3SecretRequiredOnEndpointChange = backup.ErrS3SecretRequiredOnEndpointChange
	ErrBackupRestoreUnsupported         = backup.ErrBackupRestoreUnsupported
	ErrBackupCriticalNeedsRecipient     = backup.ErrBackupCriticalNeedsRecipient
	ErrBackupArchiveTooLarge            = backup.ErrBackupArchiveTooLarge
	ErrBackupScopedDumperUnsupported    = backup.ErrBackupScopedDumperUnsupported
	ErrBackupScheduleCorrupt            = backup.ErrBackupScheduleCorrupt
	ErrBackupAgePrivateKeyForbidden     = backup.ErrBackupAgePrivateKeyForbidden
	ErrSecretEncryptionKeyNotConfigured = backup.ErrSecretEncryptionKeyNotConfigured

	ErrBackupGitHubNotConfigured       = backup.ErrBackupGitHubNotConfigured
	ErrBackupGitHubConfigCorrupt       = backup.ErrBackupGitHubConfigCorrupt
	ErrBackupGitHubTokenCorrupt        = backup.ErrBackupGitHubTokenCorrupt
	ErrBackupGitHubDestinationMismatch = backup.ErrBackupGitHubDestinationMismatch
	ErrBackupGitHubRepoNotPrivate      = backup.ErrBackupGitHubRepoNotPrivate
	ErrBackupGitHubNeedsRecipient      = backup.ErrBackupGitHubNeedsRecipient
	ErrBackupStorageProviderInvalid    = backup.ErrBackupStorageProviderInvalid
)

type (
	BackupPart                   = backup.BackupPart
	BackupDumpOptions            = backup.BackupDumpOptions
	DBDumper                     = backup.DBDumper
	ScopedDBDumper               = backup.ScopedDBDumper
	BackupOptions                = backup.BackupOptions
	BackupObjectStore            = backup.BackupObjectStore
	BackupObjectStoreWithLocator = backup.BackupObjectStoreWithLocator
	BackupObjectStoreFactory     = backup.BackupObjectStoreFactory
	BackupGitHubStoreFactory     = backup.BackupGitHubStoreFactory
	GitHubReleaseBackupStore     = backup.GitHubReleaseBackupStore
	BackupS3Config               = backup.BackupS3Config
	BackupGitHubConfig           = backup.BackupGitHubConfig
	BackupScheduleConfig         = backup.BackupScheduleConfig
	BackupRecord                 = backup.BackupRecord
	BackupDownloadPart           = backup.BackupDownloadPart
	BackupDownloadResponse       = backup.BackupDownloadResponse
	BackupService                = backup.BackupService
)

// NormalizeBackupStorageProvider delegates to backup.NormalizeBackupStorageProvider.
func NormalizeBackupStorageProvider(raw string) (string, error) {
	return backup.NormalizeBackupStorageProvider(raw)
}

// NormalizeAndValidateBackupAgeRecipients delegates to backup.NormalizeAndValidateBackupAgeRecipients.
func NormalizeAndValidateBackupAgeRecipients(raw []string) ([]string, error) {
	return backup.NormalizeAndValidateBackupAgeRecipients(raw)
}

// NewBackupService constructs backup.BackupService and binds host runtime hooks
// (background job toggle and Redis+Postgres singleton leader lock).
func NewBackupService(
	settingRepo SettingRepository,
	cfg *config.Config,
	encryptor SecretEncryptor,
	storeFactory BackupObjectStoreFactory,
	dumper DBDumper,
) *BackupService {
	svc := backup.NewBackupService(settingRepo, cfg, encryptor, storeFactory, dumper)
	svc.SetRuntimeHooks(backup.RuntimeHooks{
		BackgroundJobsDisabled: BackgroundJobsDisabled,
		AcquireLeaderLock: func(ctx context.Context, cache backup.LeaderLockCache, db *sql.DB, key, owner string, ttl time.Duration) (func(), bool) {
			return tryAcquireSingletonLeaderLock(ctx, cache, db, key, owner, ttl)
		},
	})
	return svc
}
