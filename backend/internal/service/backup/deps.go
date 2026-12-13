package backup

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/outbound"
)

// SettingKeyBackupS3Config is the settings key persisting BackupS3Config JSON.
const SettingKeyBackupS3Config = settingKeyBackupS3Config

const (
	settingsInvalidationRetryMin = time.Second
	settingsInvalidationRetryMax = 30 * time.Second
	disableBackgroundJobsEnv     = "SUB2API_DISABLE_BACKGROUND_JOBS"
)

// Domain-local setting error matching the shared ApplicationError wire code so
// errors.Is checks match seamlessly across package boundaries.
var (
	ErrSettingNotFound               = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
	ErrAdminOutboundTargetRejected   = outbound.ErrAdminOutboundTargetRejected
	adminOutboundAllowPrivateForTest = &outbound.AllowPrivateForTestFlag
)

// SettingRepository is the narrow settings persistence port required by BackupService.
type SettingRepository interface {
	GetValue(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

// SecretEncryptor encrypts and decrypts backup storage credentials at rest.
type SecretEncryptor interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}

// LeaderLockCache provides cross-instance mutual exclusion for scheduled backups.
type LeaderLockCache interface {
	TryAcquireLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error)
	ReleaseLeaderLock(ctx context.Context, key, owner string) error
}

// SettingCacheInvalidationBus carries cross-instance "settings changed" broadcasts.
type SettingCacheInvalidationBus interface {
	PublishSettingsChanged(ctx context.Context) error
	SubscribeSettingsChanged(ctx context.Context, handler func()) error
}

// RuntimeHooks injects host-level process switches and distributed leader-lock
// coordination so package backup stays decoupled from package service.
type RuntimeHooks struct {
	BackgroundJobsDisabled func() bool
	AcquireLeaderLock      func(ctx context.Context, cache LeaderLockCache, db *sql.DB, key, owner string, ttl time.Duration) (func(), bool)
}

// SetRuntimeHooks attaches optional host runtime hooks to BackupService.
func (s *BackupService) SetRuntimeHooks(hooks RuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

func (s *BackupService) backgroundJobsDisabled() bool {
	if s != nil && s.hooks.BackgroundJobsDisabled != nil {
		return s.hooks.BackgroundJobsDisabled()
	}
	v := strings.ToLower(strings.TrimSpace(os.Getenv(disableBackgroundJobsEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func (s *BackupService) acquireLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (func(), bool) {
	if s != nil && s.hooks.AcquireLeaderLock != nil {
		return s.hooks.AcquireLeaderLock(ctx, s.lockCache, s.db, key, owner, ttl)
	}
	return defaultAcquireLeaderLock(ctx, s.lockCache, key, owner, ttl)
}

func defaultAcquireLeaderLock(ctx context.Context, cache LeaderLockCache, key, owner string, ttl time.Duration) (func(), bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cache != nil {
		ok, err := cache.TryAcquireLeaderLock(ctx, key, owner, ttl)
		if err == nil {
			if !ok {
				return nil, false
			}
			return func() {
				ctx2, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = cache.ReleaseLeaderLock(ctx2, key, owner)
			}, true
		}
	}
	return func() {}, true
}

// SetAdminOutboundAllowPrivateForTest forwards to outbound.SetAllowPrivateForTest.
func SetAdminOutboundAllowPrivateForTest(allow bool) func() {
	return outbound.SetAllowPrivateForTest(allow)
}

func validateAdminOutboundTarget(ctx context.Context, raw string) (string, error) {
	return outbound.ValidateTarget(ctx, raw)
}

func newAdminOutboundHTTPClient() *http.Client {
	return outbound.NewHTTPClient()
}

// WithAdminOutboundHTTPClient forwards to outbound.WithHTTPClient.
func WithAdminOutboundHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return outbound.WithHTTPClient(ctx, client)
}

func adminOutboundHTTPClientFromContext(ctx context.Context) *http.Client {
	return outbound.HTTPClientFromContext(ctx)
}

// WithObjectStoreHTTPClient forwards to outbound.WithObjectStoreHTTPClient.
func WithObjectStoreHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return outbound.WithObjectStoreHTTPClient(ctx, client)
}

// ObjectStoreHTTPClientFromContext forwards to outbound.ObjectStoreHTTPClientFromContext.
func ObjectStoreHTTPClientFromContext(ctx context.Context) *http.Client {
	return outbound.ObjectStoreHTTPClientFromContext(ctx)
}

func s3EndpointOrigin(raw string) string {
	return outbound.S3EndpointOrigin(raw)
}

func newObjectStoreSafeHTTPClient() *http.Client {
	return outbound.NewObjectStoreSafeHTTPClient()
}
