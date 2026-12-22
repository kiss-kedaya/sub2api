package backup

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
	"go.uber.org/zap"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	settingKeyBackupS3Config = "backup_s3_config"
	settingKeyBackupSchedule = "backup_schedule"
	settingKeyBackupRecords  = "backup_records"

	maxBackupRecords           = 100
	backupObjectCleanupTimeout = 2 * time.Minute

	// maxBackupRetainCount is the largest retain_count the record list can honour:
	// one slot is always taken by the backup in flight.
	maxBackupRetainCount = maxBackupRecords - 1

	// maxBackupAgeRecipients caps the number of admin-configured age X25519 public
	// keys stored in backup_schedule to prevent bloated settings rows and headers.
	maxBackupAgeRecipients = 16

	// maxBackupRateMBps caps the admin-configured dump throughput limit (MB/s).
	// 0 means unlimited.
	maxBackupRateMBps = 500

	// backupRateChunkBytes bounds each Read passed through rateLimitedReader so
	// throttling paces pg_dump smoothly without large bursts.
	backupRateChunkBytes = 32 * 1024

	// backupScopeCritical marks a snapshot taken with backup.exclude_table_data:
	// every table's schema is present but the excluded tables' rows are not.
	backupScopeCritical = "critical"

	// defaultCriticalMaxArchiveBytes bounds a critical snapshot when the operator
	// set no backup.max_archive_bytes. pg_dump does not complain about an exclude
	// entry that matches nothing (a misspelt name, or the children of a partitioned
	// table), and the archive is staged on local disk before it is uploaded, so an
	// unbounded snapshot would keep writing until the disk fills up. A
	// whole-database backup, which has no exclude list, keeps its "no limit".
	defaultCriticalMaxArchiveBytes int64 = 10 << 30

	// Every file a backup stages in the temp directory (the archive, and its parts
	// when it is split) starts with staleBackupFilePrefix, and the startup sweep
	// only ever touches files that do. The prefix is one nobody types by hand: an
	// operator's own sub2api-backup-<date>.sql.gz left in /tmp must survive a
	// restart of a service that runs as root without a private /tmp.
	// A staged file older than staleBackupFileAge was left behind by a process that
	// died mid-backup (a backup is bounded by a 30 minute context).
	staleBackupFilePrefix = "sub2api-backup-stage-"
	staleBackupFileAge    = 2 * time.Hour

	// backupScheduledLeaderLockKey gates the scheduled full-database backup so
	// that only one instance in a clustered deployment performs the
	// dump-and-upload each cycle. Without it every instance runs the cron
	// independently, producing N concurrent pg_dumps against the same database,
	// N× peak memory while the archive is uploaded, and N identical objects that
	// overwrite the same timestamped key. Every other periodic job in this
	// package is already gated the same way; the scheduled backup was the last
	// one that still fanned out across every instance.
	backupScheduledLeaderLockKey = "backup:scheduled:leader"
	// backupScheduledLeaderLockTTL bounds crash recovery only; the lock is
	// released as soon as the backup finishes. It must exceed the job's
	// worst-case runtime (the scheduled backup context is bounded at 30m) so the
	// lock cannot expire mid-dump and let a peer start a second backup.
	backupScheduledLeaderLockTTL = 35 * time.Minute

	// defaultBackupScheduleSyncInterval controls how often each instance polls DB
	// for cross-instance backup_schedule changes as a fallback when Redis pub/sub
	// notifications are unavailable or dropped.
	defaultBackupScheduleSyncInterval = 60 * time.Second
	backupSyncPublishTimeout          = 750 * time.Millisecond
)

var (
	ErrBackupS3NotConfigured = infraerrors.BadRequest("BACKUP_S3_NOT_CONFIGURED", "backup S3 storage is not configured")
	ErrBackupNotFound        = infraerrors.NotFound("BACKUP_NOT_FOUND", "backup record not found")
	ErrBackupInProgress      = infraerrors.Conflict("BACKUP_IN_PROGRESS", "a backup is already in progress")
	ErrRestoreInProgress     = infraerrors.Conflict("RESTORE_IN_PROGRESS", "a restore is already in progress")
	ErrBackupRecordsCorrupt  = infraerrors.InternalServer("BACKUP_RECORDS_CORRUPT", "backup records data is corrupted")
	ErrBackupS3ConfigCorrupt = infraerrors.InternalServer("BACKUP_S3_CONFIG_CORRUPT", "backup S3 config data is corrupted")
	ErrBackupS3SecretCorrupt = infraerrors.InternalServer(
		"BACKUP_S3_SECRET_CORRUPT",
		"stored S3 backup secret_access_key could not be decrypted; please enter a new secret_access_key",
	)

	// ErrS3SecretRequiredOnEndpointChange is returned when an operator changes the
	// S3 endpoint origin without explicitly providing a new SecretAccessKey,
	// preventing stored credentials from being silently forwarded to another host.
	ErrS3SecretRequiredOnEndpointChange = infraerrors.BadRequest(
		"S3_SECRET_REQUIRED_ON_ENDPOINT_CHANGE",
		"changing S3 endpoint requires explicitly providing secret_access_key",
	)

	// ErrBackupRestoreUnsupported is returned for snapshots that the in-app
	// restore must never replay: a partial (critical) snapshot lacks the data of
	// the excluded tables, and an encrypted archive is not gzip. Both are restored
	// by hand into an empty database.
	ErrBackupRestoreUnsupported = infraerrors.BadRequest("BACKUP_RESTORE_UNSUPPORTED", "partial or encrypted snapshots must be restored manually into an empty database")

	// ErrBackupCriticalNeedsRecipient is returned, before pg_dump starts, for a
	// critical snapshot that has no age recipient: it holds users, API keys and
	// upstream credentials and is never uploaded in plaintext. Whole-database
	// backups keep their optional encryption.
	ErrBackupCriticalNeedsRecipient = errors.New("a critical snapshot is never stored in plaintext: backup.age_recipients needs at least one age X25519 public key")

	// ErrBackupArchiveTooLarge is wrapped by the error returned when the archive
	// on disk grows past the size limit: backup.max_archive_bytes, or the built-in
	// limit of a critical snapshot that has none. The wrapping error says which.
	ErrBackupArchiveTooLarge = errors.New("backup archive exceeds the size limit")

	// ErrBackupScopedDumperUnsupported is returned when runtime critical-only
	// table exclusions are requested but the configured DBDumper does not
	// implement ScopedDBDumper, preventing silent fallback to a full dump.
	ErrBackupScopedDumperUnsupported = errors.New("database dumper does not support runtime table exclusions for critical-only backup")

	// ErrBackupScheduleCorrupt is returned when the persisted backup schedule JSON
	// cannot be unmarshaled.
	ErrBackupScheduleCorrupt = infraerrors.InternalServer("BACKUP_SCHEDULE_CORRUPT", "backup schedule config data is corrupted")

	// ErrBackupAgePrivateKeyForbidden rejects an age private key (AGE-SECRET-KEY-...)
	// pasted into an age_recipients field; the server must only ever store public keys.
	ErrBackupAgePrivateKeyForbidden = infraerrors.BadRequest(
		"BACKUP_AGE_PRIVATE_KEY_FORBIDDEN",
		"age private keys (AGE-SECRET-KEY-...) must never be stored on the server; enter age1... public keys only",
	)

	// ErrSecretEncryptionKeyNotConfigured prevents storing an S3 credential
	// before startup has initialized a persistent installation encryption key.
	ErrSecretEncryptionKeyNotConfigured = infraerrors.BadRequest(
		"SECRET_ENCRYPTION_KEY_NOT_CONFIGURED",
		"cannot store the S3 secret access key: persistent installation encryption is not initialized",
	)
)

// ─── 接口定义 ───

// BackupDumpOptions customizes a single database dump invocation.
type BackupDumpOptions struct {
	// ExcludeTableData lists tables (or pg_dump patterns such as public.usage_logs_*)
	// whose rows are skipped while preserving all table schemas.
	ExcludeTableData []string
}

// DBDumper abstracts database dump/restore operations
type DBDumper interface {
	Dump(ctx context.Context) (io.ReadCloser, error)
	Restore(ctx context.Context, data io.Reader) error
}

// ScopedDBDumper is an optional extension of DBDumper supporting per-run dump
// options such as runtime critical-tables-only snapshots.
type ScopedDBDumper interface {
	DBDumper
	DumpWithOptions(ctx context.Context, opts BackupDumpOptions) (io.ReadCloser, error)
}

// BackupOptions controls per-backup runtime behavior.
type BackupOptions struct {
	// CriticalOnly enables critical-tables-only snapshot mode for this backup run
	// (skipping high-volume log/monitoring/trace/ephemeral table rows while
	// keeping all table schemas and core business data).
	CriticalOnly bool
	// StorageProvider selects the destination backend ("s3" or "github"). Empty defaults to "s3".
	StorageProvider string
	// PreserveRemote prevents trimRecordsLocked from deleting remote objects when
	// the local record list rolls past maxBackupRecords (used for "no cleanup" archiving).
	PreserveRemote bool
}

// DefaultCriticalExcludeTableData lists the high-volume log, telemetry,
// monitoring, capture, and ephemeral tables whose rows are skipped when
// "critical tables only" backup mode is enabled without an explicit
// backup.exclude_table_data override. Every table's schema (DDL) is still
// dumped; core business tables (users, balances, API keys, accounts, groups,
// channels, billing settlements, orders, deposits, debt, affiliates,
// subscriptions, redeem/promo codes, support tickets, proxies, settings,
// secrets, auth identities, passkeys, audit logs, and singleton state/watermark
// rows) are always backed up in full.
//
// Foreign-key invariant: no non-excluded table references any table in this
// list (e.g. billing_usage_entries references usage_logs, so both are excluded;
// request_capture_records references request_capture_tasks, so both are
// excluded; prompt_audit_events references prompt_audit_jobs, so both are
// excluded).
var DefaultCriticalExcludeTableData = []string{
	// Usage logs (including monthly partitions) and derived/dedup/rollup rows
	"public.usage_logs",
	"public.usage_logs_*",
	"public.billing_usage_entries",
	"public.usage_billing_dedup",
	"public.usage_billing_dedup_archive",
	"public.usage_cleanup_tasks",
	"public.usage_dashboard_daily",
	"public.usage_dashboard_daily_users",
	"public.usage_dashboard_hourly",
	"public.usage_dashboard_hourly_users",
	"public.usage_dashboard_hourly_dimensions",
	"public.usage_dashboard_hourly_dimension_coverage",
	"public.usage_api_key_hourly",
	"public.usage_api_key_daily",
	"public.usage_account_hourly",
	"public.usage_account_hourly_dimensions",
	"public.usage_group_hourly_dimensions",
	"public.usage_subsite_hourly",
	"public.usage_subsite_hourly_invalidations",
	"public.usage_group_daily_rollups",

	// Request capture, connection traces, small-request retention, traffic & prompt/moderation logs
	"public.request_capture_records",
	"public.request_capture_tasks",
	"public.request_connection_traces",
	"public.usage_zero_output_diagnostics",
	"public.small_request_blobs",
	"public.small_request_records",
	"public.small_request_responses",
	"public.small_request_skips",
	"public.small_request_occurrences",
	"public.user_traffic_events",
	"public.user_traffic_hourly",
	"public.prompt_audit_events",
	"public.prompt_audit_jobs",
	"public.content_moderation_logs",
	"public.security_penalty_events",
	"public.security_penalty_request_context",

	// Channel / upstream monitoring histories, time-series metrics & scheduled test results
	"public.channel_monitor_histories",
	"public.channel_monitor_daily_rollups",
	"public.channel_monitor_v2_metrics_1m",
	"public.channel_monitor_v2_error_metrics_1m",
	"public.channel_monitor_v2_latency_histograms_1m",
	"public.channel_monitor_v2_user_metrics_1m",
	"public.channel_monitor_v2_metrics_rollup",
	"public.channel_monitor_v2_error_metrics_rollup",
	"public.channel_monitor_v2_latency_histograms_rollup",
	"public.channel_monitor_v2_user_metrics_rollup",
	"public.scheduled_test_results",
	"public.upstream_balance_samples",
	"public.upstream_monitor_alerts",
	"public.upstream_monitor_daily",
	"public.upstream_rate_changes",
	"public.local_reasoning_results",
	"public.group_quality_check_results",
	"public.credential_guard_events",

	// Ops logs, metrics, alerts & automation histories
	"public.ops_error_logs",
	"public.ops_system_logs",
	"public.ops_system_log_cleanup_audits",
	"public.ops_system_metrics",
	"public.ops_traffic_metrics_1m",
	"public.ops_metrics_hourly",
	"public.ops_metrics_daily",
	"public.ops_alert_events",
	"public.ops_retry_attempts",
	"public.ops_job_heartbeats",
	"public.ops_ingress_reject_aggregates",
	"public.ops_automation_events",
	"public.ops_automation_outcomes",
	"public.account_ops_alerts",
	"public.account_ops_threshold_events",
	"public.account_schedulable_timer_audit",

	// Ephemeral outboxes, caches, leases & transient event streams
	"public.scheduler_outbox",
	"public.auth_cache_invalidation_outbox",
	"public.idempotency_records",
	"public.oauth_admission_leases",
	"public.gemini_cached_contents",
	"public.batch_image_events",
	"public.notification_deliveries",
}

// BackupObjectStore abstracts object storage for backup files
type BackupObjectStore interface {
	Upload(ctx context.Context, key string, body io.Reader, contentType string) (sizeBytes int64, err error)
	UploadFile(ctx context.Context, key string, filePath string, contentType string) (sizeBytes int64, err error)
	Download(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	PresignURL(ctx context.Context, key string, expiry time.Duration) (string, error)
	HeadBucket(ctx context.Context) error
}

// BackupObjectStoreFactory creates an object store from S3 config
type BackupObjectStoreFactory func(ctx context.Context, cfg *BackupS3Config) (BackupObjectStore, error)

// ─── 数据模型 ───

// BackupS3Config S3 兼容存储配置（支持 Cloudflare R2）
type BackupS3Config struct {
	Endpoint         string `json:"endpoint"` // e.g. https://<account_id>.r2.cloudflarestorage.com
	Region           string `json:"region"`   // R2 用 "auto"
	Bucket           string `json:"bucket"`
	AccessKeyID      string `json:"access_key_id"`
	SecretAccessKey  string `json:"secret_access_key,omitempty"` //nolint:revive // field name follows AWS convention
	SecretConfigured bool   `json:"secret_configured,omitempty"` // Read-only status flag returned on GET/PUT
	Prefix           string `json:"prefix"`                      // S3 key 前缀，如 "backups/"
	ForcePathStyle   bool   `json:"force_path_style"`
}

// IsConfigured 检查必要字段是否已配置
func (c *BackupS3Config) IsConfigured() bool {
	return c.Bucket != "" && c.AccessKeyID != "" && c.SecretAccessKey != ""
}

// BackupScheduleConfig 定时备份配置
type BackupScheduleConfig struct {
	Enabled         bool     `json:"enabled"`
	CronExpr        string   `json:"cron_expr"`                  // cron 表达式，如 "0 2 * * *" 每天凌晨2点
	RetainDays      int      `json:"retain_days"`                // 备份文件过期天数，默认14，0=不自动清理
	RetainCount     int      `json:"retain_count"`               // 最多保留份数，0=不限制
	DisableCleanup  bool     `json:"disable_cleanup,omitempty"`  // 一键关闭自动清理：永不过期、不删除远端备份资产
	StorageProvider string   `json:"storage_provider,omitempty"` // ""/"s3"（S3/R2）或 "github"（GitHub 私有仓库 Releases）
	CriticalOnly    bool     `json:"critical_only"`              // 仅备份关键表（跳过用量日志、监控、抓包等大表数据，保留全部表结构）
	AgeRecipients   []string `json:"age_recipients,omitempty"`   // 管理员后台配置的 age X25519 公钥（age1...），服务端仅存公钥不存私钥
	MaxRateMBps     int      `json:"max_rate_mbps,omitempty"`    // 备份导出限速（MB/s），0=不限速，上限 500
}

// BackupRecord 备份记录
type BackupRecord struct {
	ID            string       `json:"id"`
	Status        string       `json:"status"`      // pending, running, completed, failed
	BackupType    string       `json:"backup_type"` // postgres
	FileName      string       `json:"file_name"`
	S3Key         string       `json:"s3_key"`
	Parts         []BackupPart `json:"parts,omitempty"`
	SizeBytes     int64        `json:"size_bytes"`
	TriggeredBy   string       `json:"triggered_by"` // manual, scheduled
	ErrorMsg      string       `json:"error_message,omitempty"`
	StartedAt     string       `json:"started_at"`
	FinishedAt    string       `json:"finished_at,omitempty"`
	ExpiresAt     string       `json:"expires_at,omitempty"`     // 过期时间
	Progress      string       `json:"progress,omitempty"`       // "dumping", "uploading", ""
	RestoreStatus string       `json:"restore_status,omitempty"` // "", "running", "completed", "failed"
	RestoreError  string       `json:"restore_error,omitempty"`
	RestoredAt    string       `json:"restored_at,omitempty"`
	// Scope is "critical" for a snapshot whose excluded tables carry no rows;
	// empty means the whole database was dumped.
	Scope string `json:"scope,omitempty"`
	// Encrypted marks an age-encrypted archive instead of plain gzip.
	Encrypted bool `json:"encrypted,omitempty"`
	// SHA256 is the digest of the archive as written to disk: the age ciphertext
	// when encrypted, the whole archive (not a part) when it was split. It is only
	// recorded for non-default backups, so a default record stays byte-identical.
	// The record lives in the database, not in the bucket, so an object fetched for
	// a manual restore can be checked against it.
	SHA256 string `json:"sha256,omitempty"`
	// StorageProvider identifies where the archive is hosted: "" / "s3" or "github".
	StorageProvider string `json:"storage_provider,omitempty"`
	// StorageLocation records a human-readable location for non-S3 targets (e.g. "owner/repo@sub2api-backup-2026-12").
	StorageLocation string `json:"storage_location,omitempty"`
	// StorageRepository records the canonical GitHub "owner/repo" when StorageProvider == "github".
	StorageRepository string `json:"storage_repository,omitempty"`
	// StorageAPIBase records the GitHub API origin (e.g. "https://api.github.com") when StorageProvider == "github".
	StorageAPIBase string `json:"storage_api_base,omitempty"`
	// PreserveRemote marks archives created under "no cleanup" mode so rolling the
	// local 100-entry record list never deletes the remote archive object/asset.
	PreserveRemote bool `json:"preserve_remote,omitempty"`
}

func recordStorageProvider(record *BackupRecord) string {
	if record != nil && strings.EqualFold(strings.TrimSpace(record.StorageProvider), BackupStorageProviderGitHub) {
		return BackupStorageProviderGitHub
	}
	return BackupStorageProviderS3
}

func recordGitHubDestination(record *BackupRecord) (repo string, apiOrigin string) {
	if record == nil {
		return "", ""
	}
	repo = strings.TrimSpace(record.StorageRepository)
	if repo == "" {
		if idx := strings.Index(record.StorageLocation, "@"); idx > 0 {
			repo = strings.TrimSpace(record.StorageLocation[:idx])
		}
	}
	if strings.TrimSpace(record.StorageAPIBase) != "" {
		apiOrigin = githubURLOrigin(record.StorageAPIBase)
	}
	return repo, apiOrigin
}

// hasCriticalArchiveSuffix reports whether a backup filename or object key ends
// with a critical snapshot archive suffix (.critical.sql.gz or .critical.sql.gz.age).
func hasCriticalArchiveSuffix(name string) bool {
	return strings.HasSuffix(name, ".critical.sql.gz") || strings.HasSuffix(name, ".critical.sql.gz.age")
}

// restoreUnsupported reports whether the in-app restore must refuse this record.
// The .age and .critical.sql.gz[.age] suffixes are second signals for a record
// whose flags were lost: a build that predates them rewrites the whole record
// list without Scope and Encrypted.
func (r *BackupRecord) restoreUnsupported() bool {
	return r.Encrypted || r.Scope == backupScopeCritical ||
		strings.HasSuffix(r.FileName, ".age") || strings.HasSuffix(r.S3Key, ".age") ||
		hasCriticalArchiveSuffix(r.FileName) || hasCriticalArchiveSuffix(r.S3Key)
}

// BackupDownloadPart 描述一个可下载的备份分卷。
type BackupDownloadPart struct {
	Index     int    `json:"index"`
	SizeBytes int64  `json:"size_bytes"`
	URL       string `json:"url"`
}

// BackupDownloadResponse 是单文件和分卷下载响应的兼容表示。
type BackupDownloadResponse struct {
	URL   string               `json:"url,omitempty"`
	Parts []BackupDownloadPart `json:"parts,omitempty"`
}

// BackupService 数据库备份恢复服务
type BackupService struct {
	settingRepo SettingRepository
	dbCfg       *config.DatabaseConfig
	backupCfg   config.BackupConfig
	encryptor   SecretEncryptor
	// encryptionKeyConfigured accepts an explicitly configured key or a stable
	// installation key loaded by bootstrap. Temporary process keys cannot safely
	// protect persisted secrets across restarts (#4524).
	encryptionKeyConfigured bool
	storeFactory            BackupObjectStoreFactory
	dumper                  DBDumper

	opMu      sync.Mutex // 保护 backingUp/restoring 标志
	backingUp bool
	restoring bool

	storeMu sync.Mutex // 保护 store/s3Cfg 缓存
	store   BackupObjectStore
	s3Cfg   *BackupS3Config

	githubStoreFactory BackupGitHubStoreFactory
	githubStoreMu      sync.Mutex // 保护 githubStore/githubCfg 缓存
	githubStore        BackupObjectStore
	githubCfg          *BackupGitHubConfig

	recordsMu sync.Mutex // 保护 records 的 load/save 操作

	scheduleOpMu         sync.Mutex // serializes schedule DB read/write + cron apply/remove + hash tracking
	cronMu               sync.Mutex
	cronSched            *cron.Cron
	cronEntryID          cron.EntryID
	activeCronExpr       string
	lastScheduleRawHash  [32]byte
	lastScheduleEnabled  bool
	lastScheduleCronExpr string
	hasScheduleRawHash   bool

	syncMu               sync.Mutex
	invalidationBus      SettingCacheInvalidationBus
	scheduleSyncInterval time.Duration
	syncCancel           context.CancelFunc
	syncWG               sync.WaitGroup
	syncTriggerCh        chan struct{}

	// lockCache/db elect a single leader for the scheduled backup across
	// instances; instanceID identifies this process as the lock owner. Injected
	// via SetLeaderLock — when both are nil the backup runs ungated
	// (single-instance / test behavior).
	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string
	hooks      RuntimeHooks

	wg            sync.WaitGroup     // 追踪活跃的备份/恢复 goroutine
	shuttingDown  atomic.Bool        // 阻止新备份启动
	bgCtx         context.Context    // 所有后台操作的 parent context
	bgCancel      context.CancelFunc // 取消所有活跃后台操作
	partSizeBytes int64              // 分卷阈值；生产使用 4 GiB，测试可注入更小值

	// ageEncrypt wraps the archive sink in an age encrypting writer; tests swap it
	// to force an encryptor failure.
	ageEncrypt func(io.Writer, ...age.Recipient) (io.WriteCloser, error)

	// criticalMaxArchiveBytes is the size limit of a critical snapshot that has no
	// explicit backup.max_archive_bytes; tests inject a smaller value.
	criticalMaxArchiveBytes int64

	// maxRestoreBytes bounds gzip decompression during restore (default 64 GiB);
	// tests inject a smaller value to verify decompression-bomb rejection.
	maxRestoreBytes int64

	// createArchiveFile creates the staged archive; tests swap it to make Close fail.
	createArchiveFile func(pattern string) (backupArchiveFile, error)
}

func NewBackupService(
	settingRepo SettingRepository,
	cfg *config.Config,
	encryptor SecretEncryptor,
	storeFactory BackupObjectStoreFactory,
	dumper DBDumper,
) *BackupService {
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &BackupService{
		settingRepo:             settingRepo,
		dbCfg:                   &cfg.Database,
		backupCfg:               cfg.Backup,
		encryptor:               encryptor,
		encryptionKeyConfigured: cfg.Totp.HasPersistentEncryptionKey(),
		storeFactory:            storeFactory,
		githubStoreFactory:      defaultGitHubBackupStoreFactory,
		dumper:                  dumper,
		bgCtx:                   bgCtx,
		bgCancel:                bgCancel,
		partSizeBytes:           defaultBackupPartSizeBytes,
		instanceID:              uuid.NewString(),
		ageEncrypt:              age.Encrypt,
		criticalMaxArchiveBytes: defaultCriticalMaxArchiveBytes,
		createArchiveFile:       createStagedArchive,
		scheduleSyncInterval:    defaultBackupScheduleSyncInterval,
		syncTriggerCh:           make(chan struct{}, 1),
	}
}

// SetSettingsInvalidationBus injects an optional cross-instance pub/sub bus so
// backup schedule and storage updates notify sibling instances immediately
// instead of waiting for the 60s periodic poller.
func (s *BackupService) SetSettingsInvalidationBus(bus SettingCacheInvalidationBus) {
	if s == nil {
		return
	}
	s.syncMu.Lock()
	s.invalidationBus = bus
	s.syncMu.Unlock()
}

func (s *BackupService) getSettingsInvalidationBus() SettingCacheInvalidationBus {
	if s == nil {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.invalidationBus
}

// TriggerScheduleSync nudges the background schedule poller to re-check DB immediately.
func (s *BackupService) TriggerScheduleSync() {
	if s == nil {
		return
	}
	s.syncMu.Lock()
	ch := s.syncTriggerCh
	s.syncMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *BackupService) publishBackupConfigChanged(ctx context.Context) {
	bus := s.getSettingsInvalidationBus()
	if bus == nil {
		return
	}
	publishCtx := context.Background()
	if ctx != nil {
		publishCtx = context.WithoutCancel(ctx)
	}
	publishCtx, cancel := context.WithTimeout(publishCtx, backupSyncPublishTimeout)
	defer cancel()
	if err := bus.PublishSettingsChanged(publishCtx); err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 广播配置变更通知失败（对端将由周期轮询收敛）: %v", err)
	}
}

// SetGitHubStoreFactory overrides the GitHub Releases object store factory (used in tests).
func (s *BackupService) SetGitHubStoreFactory(factory BackupGitHubStoreFactory) {
	if s == nil {
		return
	}
	s.githubStoreMu.Lock()
	defer s.githubStoreMu.Unlock()
	if factory == nil {
		s.githubStoreFactory = defaultGitHubBackupStoreFactory
	} else {
		s.githubStoreFactory = factory
	}
	s.githubStore = nil
	s.githubCfg = nil
}

// ServerCriticalModeForced reports whether deployment config
// (backup.exclude_table_data) enforces critical snapshot mode for every backup.
func (s *BackupService) ServerCriticalModeForced() bool {
	return s != nil && len(s.backupCfg.ExcludeTableData) > 0
}

// ServerAgeEncryptionForced reports whether deployment config
// (backup.age_recipients) enforces age public-key encryption for every backup.
func (s *BackupService) ServerAgeEncryptionForced() bool {
	return s != nil && len(s.backupCfg.AgeRecipients) > 0
}

// ServerAgeRecipientCount returns how many age recipients are configured at
// deployment level (backup.age_recipients).
func (s *BackupService) ServerAgeRecipientCount() int {
	if s == nil {
		return 0
	}
	return len(s.backupCfg.AgeRecipients)
}

// AgeEncryptionEnabled reports whether server-side age public-key encryption is
// configured for backup archives.
func (s *BackupService) AgeEncryptionEnabled() bool {
	return s.ServerAgeEncryptionForced()
}

// AgeEncryptionEnabledForSchedule reports whether backups will be age-encrypted
// given deployment config plus the persisted schedule config.
func (s *BackupService) AgeEncryptionEnabledForSchedule(cfg *BackupScheduleConfig) bool {
	if s.ServerAgeEncryptionForced() {
		return true
	}
	return cfg != nil && len(cfg.AgeRecipients) > 0
}

type resolvedBackupMode struct {
	scope            string
	excludeTables    []string
	requireRecipient bool
	nonDefault       bool
}

type resolvedBackupRun struct {
	mode          resolvedBackupMode
	ageRecipients []string
	maxRateMBps   int
}

func (r resolvedBackupRun) encrypted() bool {
	return len(r.ageRecipients) > 0
}

func (s *BackupService) resolveBackupMode(opts BackupOptions) resolvedBackupMode {
	var excludeTables []string
	requireRecipient := false
	if len(s.backupCfg.ExcludeTableData) > 0 {
		excludeTables = append([]string(nil), s.backupCfg.ExcludeTableData...)
		// Deployment-level backup.exclude_table_data always fails closed without
		// age recipients, matching the security contract introduced in #583.
		requireRecipient = true
	} else if opts.CriticalOnly {
		excludeTables = append([]string(nil), DefaultCriticalExcludeTableData...)
	}

	scope := ""
	if len(excludeTables) > 0 {
		scope = backupScopeCritical
	}

	return resolvedBackupMode{
		scope:            scope,
		excludeTables:    excludeTables,
		requireRecipient: requireRecipient,
		nonDefault:       scope != "" || s.backupEncrypted() || s.backupCfg.MaxArchiveBytes > 0,
	}
}

func (s *BackupService) resolveBackupRun(ctx context.Context, opts BackupOptions) (resolvedBackupRun, error) {
	mode := s.resolveBackupMode(opts)
	var schedule *BackupScheduleConfig
	if s.settingRepo != nil {
		var err error
		schedule, err = s.GetSchedule(ctx)
		if err != nil {
			return resolvedBackupRun{}, err
		}
	}

	var scheduleRecipients []string
	maxRateMBps := 0
	if schedule != nil {
		if len(schedule.AgeRecipients) > maxBackupAgeRecipients {
			return resolvedBackupRun{}, ErrBackupScheduleCorrupt
		}
		scheduleRecipients = schedule.AgeRecipients
		if schedule.MaxRateMBps < 0 || schedule.MaxRateMBps > maxBackupRateMBps {
			return resolvedBackupRun{}, ErrBackupScheduleCorrupt
		}
		maxRateMBps = schedule.MaxRateMBps
	}

	recipients := mergeBackupAgeRecipients(s.backupCfg.AgeRecipients, scheduleRecipients)
	if len(recipients) > 0 {
		mode.nonDefault = true
	}

	return resolvedBackupRun{
		mode:          mode,
		ageRecipients: recipients,
		maxRateMBps:   maxRateMBps,
	}, nil
}

// mergeBackupAgeRecipients combines deployment-level and admin-configured
// recipients in order (server keys first so they can never be stripped by DB
// settings), deduplicating non-empty trimmed entries case-insensitively while
// preserving blank entries intact so parseAgeRecipients fails closed.
func mergeBackupAgeRecipients(serverKeys, scheduleKeys []string) []string {
	total := len(serverKeys) + len(scheduleKeys)
	if total == 0 {
		return nil
	}
	merged := make([]string, 0, total)
	seen := make(map[string]struct{}, total)
	appendRaw := func(keys []string) {
		for _, k := range keys {
			trimmed := strings.TrimSpace(k)
			if trimmed == "" {
				merged = append(merged, k)
				continue
			}
			dedupKey := strings.ToLower(trimmed)
			if _, ok := seen[dedupKey]; ok {
				continue
			}
			seen[dedupKey] = struct{}{}
			merged = append(merged, trimmed)
		}
	}
	appendRaw(serverKeys)
	appendRaw(scheduleKeys)
	return merged
}

// NormalizeAndValidateBackupAgeRecipients trims, deduplicates, and validates
// admin-submitted age X25519 public keys. Private keys (AGE-SECRET-KEY-...) and
// invalid public keys are rejected without echoing the input material.
func NormalizeAndValidateBackupAgeRecipients(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	// Scan every entry for private key material before checking line format or
	// input length limits so pasting a full `age-keygen` file always triggers the
	// explicit private-key warning.
	for _, entry := range raw {
		if isAgePrivateKey(entry) {
			return nil, ErrBackupAgePrivateKeyForbidden
		}
	}
	if len(raw) > maxBackupAgeRecipients*4 {
		return nil, infraerrors.BadRequest(
			"BACKUP_AGE_RECIPIENTS_TOO_MANY",
			fmt.Sprintf("at most %d age recipients are allowed", maxBackupAgeRecipients),
		)
	}
	initCap := min(len(raw), maxBackupAgeRecipients)
	normalized := make([]string, 0, initCap)
	seen := make(map[string]struct{}, initCap)
	for i, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		recipient, err := age.ParseX25519Recipient(trimmed)
		if err != nil {
			return nil, infraerrors.BadRequest(
				"BACKUP_AGE_RECIPIENT_INVALID",
				fmt.Sprintf("age recipient #%d is not a valid age X25519 public key (expected age1...)", i+1),
			)
		}
		canonical := recipient.String()
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		normalized = append(normalized, canonical)
		if len(normalized) > maxBackupAgeRecipients {
			return nil, infraerrors.BadRequest(
				"BACKUP_AGE_RECIPIENTS_TOO_MANY",
				fmt.Sprintf("at most %d age recipients are allowed", maxBackupAgeRecipients),
			)
		}
	}
	if len(normalized) == 0 {
		return nil, nil
	}
	return normalized, nil
}

func isAgePrivateKey(key string) bool {
	return strings.Contains(strings.ToUpper(key), "AGE-SECRET-KEY-")
}

// backupScope is recorded on every backup: "critical" when table data is
// excluded, empty for a whole-database dump.
func (s *BackupService) backupScope() string {
	if len(s.backupCfg.ExcludeTableData) > 0 {
		return backupScopeCritical
	}
	return ""
}

// backupEncrypted reports whether archives are age-encrypted. Any configured
// recipient turns encryption on; there is no plaintext fallback.
func (s *BackupService) backupEncrypted() bool {
	return len(s.backupCfg.AgeRecipients) > 0
}

// archiveLimit is the byte limit for the archive on disk: the configured value,
// else the built-in limit of a critical snapshot, else 0 (no limit). builtin is
// true only for the second case.
func (s *BackupService) archiveLimit() (limit int64, builtin bool) {
	return s.archiveLimitForScope(s.backupScope())
}

func (s *BackupService) archiveLimitForScope(scope string) (limit int64, builtin bool) {
	if s.backupCfg.MaxArchiveBytes > 0 {
		return s.backupCfg.MaxArchiveBytes, false
	}
	if scope != "" {
		return s.criticalMaxArchiveBytes, true
	}
	return 0, false
}

// nonDefaultBackup reports whether the operator opted into any backup.* setting
// that changes how a backup runs. Anything new that touches the host outside a
// backup run stays off while this is false.
func (s *BackupService) nonDefaultBackup() bool {
	return s.backupScope() != "" || s.backupEncrypted() || s.backupCfg.MaxArchiveBytes > 0
}

// backupFileNameForScope names the archive; the .age suffix tells a human (and
// the download link) that it is not plain gzip.
func (s *BackupService) backupFileNameForScope(now time.Time, scope string, encrypted bool) string {
	suffix := ".sql.gz"
	if scope == backupScopeCritical {
		suffix = ".critical.sql.gz"
	}
	name := fmt.Sprintf("%s_%s%s", s.dbCfg.DBName, now.Format("20060102_150405"), suffix)
	if encrypted {
		name += ".age"
	}
	return name
}

// backupContentType is the Content-Type of a single-object upload.
func backupContentType(record *BackupRecord) string {
	if record.Encrypted {
		return "application/octet-stream"
	}
	return "application/gzip"
}

// SetLeaderLock injects the leader-lock cache and DB used to elect a single
// instance for the scheduled backup. When both are nil the scheduled backup runs
// ungated (single-instance / test behavior).
func (s *BackupService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

// Start 启动定时备份调度器并清理孤立记录
func (s *BackupService) Start() {
	if s.backgroundJobsDisabled() {
		return
	}
	s.logSnapshotMode(logger.L())
	if s.nonDefaultBackup() {
		s.sweepStaleBackupFiles(time.Now())
	}
	s.cronMu.Lock()
	if s.cronSched == nil {
		s.cronSched = cron.New()
		s.cronSched.Start()
	}
	s.cronMu.Unlock()

	// 清理重启后孤立的 running 记录
	s.recoverStaleRecords()

	// 加载已有的定时配置（失败时不阻断后台轮询，以便 DB 恢复后自动收敛）
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	schedule, err := s.syncScheduleFromDB(ctx)
	cancel()
	if err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 加载定时备份配置失败: %v", err)
	} else if schedule != nil && !s.nonDefaultBackup() && (schedule.CriticalOnly || len(schedule.AgeRecipients) > 0) {
		s.sweepStaleBackupFiles(time.Now())
	}

	s.startScheduleSyncLoop()
}

func (s *BackupService) startScheduleSyncLoop() {
	if s == nil || s.settingRepo == nil {
		return
	}
	s.syncMu.Lock()
	if s.syncCancel != nil || s.shuttingDown.Load() {
		s.syncMu.Unlock()
		return
	}
	if s.syncTriggerCh == nil {
		s.syncTriggerCh = make(chan struct{}, 1)
	}
	interval := s.scheduleSyncInterval
	if interval <= 0 {
		interval = defaultBackupScheduleSyncInterval
	}
	syncCtx, syncCancel := context.WithCancel(context.Background())
	s.syncCancel = syncCancel
	triggerCh := s.syncTriggerCh
	bus := s.invalidationBus
	s.syncWG.Add(1)
	s.syncMu.Unlock()

	go func() {
		defer s.syncWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-syncCtx.Done():
				return
			case <-ticker.C:
			case <-triggerCh:
			}
			pollCtx, pollCancel := context.WithTimeout(syncCtx, 10*time.Second)
			if _, err := s.syncScheduleFromDB(pollCtx); err != nil && syncCtx.Err() == nil {
				logger.LegacyPrintf("service.backup", "[Backup] 周期同步定时备份配置失败: %v", err)
			}
			pollCancel()
		}
	}()

	if bus != nil {
		s.syncMu.Lock()
		if syncCtx.Err() != nil {
			s.syncMu.Unlock()
			return
		}
		s.syncWG.Add(1)
		s.syncMu.Unlock()
		go func() {
			defer s.syncWG.Done()
			backoff := settingsInvalidationRetryMin
			for {
				err := bus.SubscribeSettingsChanged(syncCtx, func() {
					s.TriggerScheduleSync()
				})
				if syncCtx.Err() != nil {
					return
				}
				if err != nil {
					logger.LegacyPrintf("service.backup", "[Backup] 配置变更订阅中断，稍后重试: %v", err)
				}
				timer := time.NewTimer(backoff)
				select {
				case <-syncCtx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if backoff < settingsInvalidationRetryMax {
					backoff *= 2
					if backoff > settingsInvalidationRetryMax {
						backoff = settingsInvalidationRetryMax
					}
				}
			}
		}()
	}
}

// logSnapshotMode announces a non-default backup configuration once at startup.
// It lists the table entries that will really be passed to pg_dump (pg_dump
// ignores an entry that matches nothing, so this is the one place a misspelt name
// shows up), and otherwise reports flags and a size only: never recipients or
// paths. max_archive_bytes is the limit actually applied, so a critical snapshot
// without an explicit value shows the built-in one. Nothing is logged for the
// default whole-database backup.
func (s *BackupService) logSnapshotMode(l *zap.Logger) {
	if !s.nonDefaultBackup() {
		return
	}
	limit, _ := s.archiveLimit()
	l.Info("[Backup] non-default backup settings in effect",
		zap.String("component", "service.backup"),
		zap.Bool("critical", s.backupScope() != ""),
		zap.Strings("exclude_table_data", s.backupCfg.ExcludeTableData),
		zap.Int("excluded_tables", len(s.backupCfg.ExcludeTableData)),
		zap.Bool("encrypted", s.backupEncrypted()),
		zap.Int64("max_archive_bytes", limit),
	)
}

// sweepStaleBackupFiles removes staged archives (and split parts) that a killed
// process left in the temp directory: a deploy that SIGKILLs the process during a
// backup otherwise strands a file as large as the archive. Only regular files with
// the staging prefix (staleBackupFilePrefix) that are older than staleBackupFileAge
// are touched: never a directory or a symlink, and never a file with a different
// name, such as a dump an operator copied there by hand. Files left by builds that
// staged under the earlier, shorter prefix are not swept. It only runs for a
// non-default backup configuration, so a default install is unchanged.
func (s *BackupService) sweepStaleBackupFiles(now time.Time) int {
	dir := os.TempDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), staleBackupFilePrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) < staleBackupFileAge {
			continue
		}
		if os.Remove(filepath.Join(dir, entry.Name())) == nil {
			removed++
		}
	}
	if removed > 0 {
		logger.L().Info("[Backup] removed stale staged archives",
			zap.String("component", "service.backup"), zap.Int("removed", removed))
	}
	return removed
}

// recoverStaleRecords 启动时将孤立的 running 记录标记为 failed，并清理已上传对象。
func (s *BackupService) recoverStaleRecords() {
	loadCtx, loadCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer loadCancel()

	records, err := s.loadRecords(loadCtx)
	if err != nil {
		return
	}
	for i := range records {
		if records[i].Status == "running" {
			staleRecord := records[i]
			records[i].Status = "failed"
			records[i].ErrorMsg = "interrupted by server restart"
			records[i].Progress = ""
			records[i].FinishedAt = time.Now().Format(time.RFC3339)
			s.saveRecoveredRecord(&records[i])

			if cleanupErr := s.cleanupStaleBackupObjects(&staleRecord); cleanupErr != nil {
				records[i].ErrorMsg = fmt.Sprintf("interrupted by server restart; cleanup failed, manual deletion may be required: %v", cleanupErr)
				s.saveRecoveredRecord(&records[i])
				logger.LegacyPrintf("service.backup", "[Backup] failed to clean stale backup objects for %s: %v", records[i].ID, cleanupErr)
			}
			logger.LegacyPrintf("service.backup", "[Backup] recovered stale running record: %s", records[i].ID)
		}
		if records[i].RestoreStatus == "running" {
			records[i].RestoreStatus = "failed"
			records[i].RestoreError = "interrupted by server restart"
			s.saveRecoveredRecord(&records[i])
			logger.LegacyPrintf("service.backup", "[Backup] recovered stale restoring record: %s", records[i].ID)
		}
	}
}

func (s *BackupService) saveRecoveredRecord(record *BackupRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.saveRecord(ctx, record); err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 保存恢复后的备份记录失败 %s: %v", record.ID, err)
	}
}

func (s *BackupService) cleanupStaleBackupObjects(record *BackupRecord) error {
	if len(backupObjectKeys(record)) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), backupObjectCleanupTimeout)
	defer cancel()
	return s.deleteBackupObjects(ctx, record)
}

// Stop 停止定时备份并等待活跃操作完成
func (s *BackupService) Stop() {
	s.shuttingDown.Store(true)

	s.syncMu.Lock()
	syncCancel := s.syncCancel
	s.syncCancel = nil
	s.syncMu.Unlock()
	if syncCancel != nil {
		syncCancel()
	}
	s.syncWG.Wait()

	s.cronMu.Lock()
	if s.cronSched != nil {
		s.cronSched.Stop()
	}
	s.cronMu.Unlock()

	// 等待活跃备份/恢复完成（最多 5 分钟）
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		logger.LegacyPrintf("service.backup", "[Backup] all active operations finished")
	case <-time.After(5 * time.Minute):
		logger.LegacyPrintf("service.backup", "[Backup] shutdown timeout after 5min, cancelling active operations")
		if s.bgCancel != nil {
			s.bgCancel() // 取消所有后台操作
		}
		// 给 goroutine 时间响应取消并完成清理
		select {
		case <-done:
			logger.LegacyPrintf("service.backup", "[Backup] active operations cancelled and cleaned up")
		case <-time.After(10 * time.Second):
			logger.LegacyPrintf("service.backup", "[Backup] goroutine cleanup timed out")
		}
	}
}

// ─── S3 配置管理 ───

// EncryptionKeyConfigured reports whether the secret encryption key survives
// restarts, either through explicit configuration or installation bootstrap.
func (s *BackupService) EncryptionKeyConfigured() bool {
	return s != nil && s.encryptionKeyConfigured
}

func (s *BackupService) GetS3Config(ctx context.Context) (*BackupS3Config, error) {
	cfg, err := s.loadS3ConfigRaw(ctx)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return &BackupS3Config{}, nil
	}
	secretConfigured := false
	if strings.TrimSpace(cfg.SecretAccessKey) != "" && s.encryptor != nil {
		decrypted, decErr := s.encryptor.Decrypt(cfg.SecretAccessKey)
		if decErr != nil {
			logger.LegacyPrintf("service.backup", "[Backup] S3 SecretAccessKey 解密失败，标记为未配置等待重新输入: %v", decErr)
		} else {
			secretConfigured = strings.TrimSpace(decrypted) != ""
		}
	}
	// 脱敏返回
	cfg.SecretAccessKey = ""
	cfg.SecretConfigured = secretConfigured
	return cfg, nil
}

func (s *BackupService) UpdateS3Config(ctx context.Context, cfg BackupS3Config) (*BackupS3Config, error) {
	// 与 TestS3Connection 保持同一出站安全口径：保存前校验 endpoint，
	// 避免绕过测试入口直接持久化内网/回环/元数据地址。
	if endpoint := strings.TrimSpace(cfg.Endpoint); endpoint != "" {
		normalized, err := validateAdminOutboundTarget(ctx, endpoint)
		if err != nil {
			return nil, err
		}
		cfg.Endpoint = normalized
	} else {
		cfg.Endpoint = ""
	}

	cfg.SecretAccessKey = strings.TrimSpace(cfg.SecretAccessKey)
	// Credential-origin binding: only inherit previously stored secret when the
	// S3 endpoint origin has NOT changed. Reject origin changes without an explicit secret.
	// Explicit replacement secrets bypass loading the previous ciphertext so operators
	// can recover from key rotation or corruption without double-encrypting.
	if cfg.SecretAccessKey == "" {
		old, loadErr := s.loadS3Config(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		if old != nil && strings.TrimSpace(old.SecretAccessKey) != "" {
			if s3EndpointOrigin(old.Endpoint) != s3EndpointOrigin(cfg.Endpoint) {
				return nil, ErrS3SecretRequiredOnEndpointChange
			}
			cfg.SecretAccessKey = old.SecretAccessKey
		}
	}

	// loadS3Config decrypts inherited secrets, so both paths must encrypt before storage.
	secretConfigured := cfg.SecretAccessKey != ""
	if secretConfigured {
		// 拒绝用尚未持久化的临时密钥加密：该密钥每次重启都会变化，落库的密文在
		// 重启/升级后无法解密（#4524）。与支付、TOTP 的处理保持一致。
		if !s.encryptionKeyConfigured {
			return nil, ErrSecretEncryptionKeyNotConfigured
		}
		// 加密 SecretAccessKey
		encrypted, err := s.encryptor.Encrypt(cfg.SecretAccessKey)
		if err != nil {
			return nil, fmt.Errorf("encrypt secret: %w", err)
		}
		cfg.SecretAccessKey = encrypted
	}
	cfg.SecretConfigured = false

	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal s3 config: %w", err)
	}
	if err := s.settingRepo.Set(ctx, settingKeyBackupS3Config, string(data)); err != nil {
		return nil, fmt.Errorf("save s3 config: %w", err)
	}

	// 清除缓存的 S3 客户端
	s.storeMu.Lock()
	s.store = nil
	s.s3Cfg = nil
	s.storeMu.Unlock()
	s.publishBackupConfigChanged(ctx)

	cfg.SecretAccessKey = ""
	cfg.SecretConfigured = secretConfigured
	return &cfg, nil
}

func (s *BackupService) TestS3Connection(ctx context.Context, cfg BackupS3Config) error {
	// 入口校验：endpoint 由管理员任意填写，属于出站目标，必须只允许公网。
	// 字面量私网、解析到私网、DNS 失败统一拒绝，且不把细节回显给前端。
	if endpoint := strings.TrimSpace(cfg.Endpoint); endpoint != "" {
		normalized, err := validateAdminOutboundTarget(ctx, endpoint)
		if err != nil {
			return err
		}
		cfg.Endpoint = normalized
	} else {
		cfg.Endpoint = ""
	}

	cfg.SecretAccessKey = strings.TrimSpace(cfg.SecretAccessKey)
	// Credential-origin binding: refuse to forward stored secret to a different S3 endpoint origin.
	if cfg.SecretAccessKey == "" {
		old, loadErr := s.loadS3Config(ctx)
		if loadErr != nil {
			return loadErr
		}
		if old != nil && strings.TrimSpace(old.SecretAccessKey) != "" {
			if s3EndpointOrigin(old.Endpoint) != s3EndpointOrigin(cfg.Endpoint) {
				return ErrS3SecretRequiredOnEndpointChange
			}
			cfg.SecretAccessKey = old.SecretAccessKey
		}
	}

	if cfg.Bucket == "" || cfg.AccessKeyID == "" || cfg.SecretAccessKey == "" {
		return fmt.Errorf("incomplete S3 config: bucket, access_key_id, secret_access_key are required")
	}

	// 测试连接是管理员的探测原语：真正发请求时再做一次「连接前解析 IP 校验」
	// 与「重定向到私网拒绝」，堵住预校验与实际连接之间的 TOCTOU。
	ctx = WithObjectStoreHTTPClient(ctx, newAdminOutboundHTTPClient())
	store, err := s.storeFactory(ctx, &cfg)
	if err != nil {
		return err
	}
	return store.HeadBucket(ctx)
}

// ─── GitHub Releases 存储配置管理 ───

// IsS3Configured reports whether S3 backup storage currently has usable credentials stored.
func (s *BackupService) IsS3Configured(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	cfg, err := s.loadS3Config(ctx)
	return err == nil && cfg != nil && cfg.IsConfigured()
}

// IsGitHubConfigured reports whether GitHub Releases backup storage currently has repository + token stored.
func (s *BackupService) IsGitHubConfigured(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	cfg, err := s.loadGitHubConfig(ctx)
	return err == nil && cfg != nil && cfg.IsConfigured()
}

func (s *BackupService) GetGitHubConfig(ctx context.Context) (*BackupGitHubConfig, error) {
	cfg, err := s.loadGitHubConfigRaw(ctx)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return &BackupGitHubConfig{
			TagPrefix:  defaultGitHubTagPrefix,
			APIBaseURL: defaultGitHubAPIBaseURL,
		}, nil
	}
	tokenConfigured := false
	if strings.TrimSpace(cfg.Token) != "" {
		decrypted, decErr := s.encryptor.Decrypt(cfg.Token)
		if decErr != nil {
			logger.LegacyPrintf("service.backup", "[Backup] GitHub Token 解密失败，标记为未配置等待重新输入: %v", decErr)
		} else {
			tokenConfigured = strings.TrimSpace(decrypted) != ""
		}
	}
	cfg.Token = ""
	cfg.TokenConfigured = tokenConfigured
	if strings.TrimSpace(cfg.TagPrefix) == "" {
		cfg.TagPrefix = defaultGitHubTagPrefix
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = defaultGitHubAPIBaseURL
	}
	return cfg, nil
}

func (s *BackupService) UpdateGitHubConfig(ctx context.Context, cfg BackupGitHubConfig) (*BackupGitHubConfig, error) {
	apiBaseURL, err := validateGitHubAPIBaseURL(ctx, cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	cfg.APIBaseURL = apiBaseURL

	tagPrefix, err := normalizeGitHubTagPrefix(cfg.TagPrefix)
	if err != nil {
		return nil, err
	}
	cfg.TagPrefix = tagPrefix

	if strings.TrimSpace(cfg.Repository) != "" {
		owner, repo, parseErr := parseGitHubRepository(cfg.Repository)
		if parseErr != nil {
			return nil, parseErr
		}
		cfg.Repository = owner + "/" + repo
	} else {
		cfg.Repository = ""
	}

	cfg.Token = strings.TrimSpace(cfg.Token)
	// Credential-origin binding: only inherit previously stored token when the API origin has NOT changed.
	// Explicit replacement tokens bypass loading the previous ciphertext so operators can recover from key rotation.
	if cfg.Token == "" {
		old, loadErr := s.loadGitHubConfig(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		if old != nil && githubURLOrigin(old.APIBaseURL) == githubURLOrigin(cfg.APIBaseURL) {
			cfg.Token = old.Token
		}
	}

	tokenConfigured := cfg.Token != ""
	if tokenConfigured {
		if !s.encryptionKeyConfigured {
			return nil, ErrSecretEncryptionKeyNotConfigured
		}
		encrypted, encErr := s.encryptor.Encrypt(cfg.Token)
		if encErr != nil {
			return nil, fmt.Errorf("encrypt github token: %w", encErr)
		}
		cfg.Token = encrypted
	}
	cfg.TokenConfigured = false

	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal github config: %w", err)
	}
	if err := s.settingRepo.Set(ctx, settingKeyBackupGitHubConfig, string(data)); err != nil {
		return nil, fmt.Errorf("save github config: %w", err)
	}

	s.githubStoreMu.Lock()
	s.githubStore = nil
	s.githubCfg = nil
	s.githubStoreMu.Unlock()
	s.publishBackupConfigChanged(ctx)

	cfg.Token = ""
	cfg.TokenConfigured = tokenConfigured
	return &cfg, nil
}

func (s *BackupService) TestGitHubConnection(ctx context.Context, cfg BackupGitHubConfig) error {
	apiBaseURL, err := validateGitHubAPIBaseURL(ctx, cfg.APIBaseURL)
	if err != nil {
		return err
	}
	cfg.APIBaseURL = apiBaseURL

	owner, repo, err := parseGitHubRepository(cfg.Repository)
	if err != nil {
		return err
	}
	cfg.Repository = owner + "/" + repo

	if _, err := normalizeGitHubTagPrefix(cfg.TagPrefix); err != nil {
		return err
	}

	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.Token == "" {
		old, loadErr := s.loadGitHubConfig(ctx)
		if loadErr != nil {
			return loadErr
		}
		if old != nil && githubURLOrigin(old.APIBaseURL) == githubURLOrigin(cfg.APIBaseURL) {
			cfg.Token = old.Token
		}
	}
	if cfg.Token == "" {
		return fmt.Errorf("incomplete GitHub config: repository and token are required")
	}

	factory := s.githubStoreFactory
	if factory == nil {
		factory = defaultGitHubBackupStoreFactory
	}
	probeCtx := WithAdminOutboundHTTPClient(ctx, newGitHubBackupHTTPClient(15*time.Second))
	store, err := factory(probeCtx, &cfg)
	if err != nil {
		return err
	}
	return store.HeadBucket(probeCtx)
}

// ─── 定时备份管理 ───

func parseBackupScheduleRaw(raw string) (*BackupScheduleConfig, error) {
	if raw == "" {
		return &BackupScheduleConfig{}, nil
	}
	var cfg BackupScheduleConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, ErrBackupScheduleCorrupt
	}
	for _, entry := range cfg.AgeRecipients {
		if isAgePrivateKey(entry) {
			return nil, ErrBackupScheduleCorrupt
		}
	}
	return &cfg, nil
}

func (s *BackupService) GetSchedule(ctx context.Context) (*BackupScheduleConfig, error) {
	raw, err := s.settingRepo.GetValue(ctx, settingKeyBackupSchedule)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return &BackupScheduleConfig{}, nil
		}
		return nil, err
	}
	return parseBackupScheduleRaw(raw)
}

// syncScheduleFromDB compares the raw DB schedule JSON hash and installed cron
// state against the last applied snapshot and hot-reloads or removes the local
// cron entry when DB settings changed on another replica.
func (s *BackupService) syncScheduleFromDB(ctx context.Context) (*BackupScheduleConfig, error) {
	if s == nil || s.settingRepo == nil {
		return nil, nil
	}
	s.scheduleOpMu.Lock()
	defer s.scheduleOpMu.Unlock()

	raw, err := s.settingRepo.GetValue(ctx, settingKeyBackupSchedule)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			raw = ""
		} else {
			return nil, err
		}
	}
	hash := sha256.Sum256([]byte(raw))
	s.cronMu.Lock()
	cronMatches := true
	if s.cronSched != nil && !s.backgroundJobsDisabled() {
		if s.lastScheduleEnabled && s.lastScheduleCronExpr != "" {
			cronMatches = s.cronEntryID != 0 && s.activeCronExpr == s.lastScheduleCronExpr
		} else {
			cronMatches = s.cronEntryID == 0 && s.activeCronExpr == ""
		}
	}
	unchanged := s.hasScheduleRawHash && s.lastScheduleRawHash == hash && cronMatches
	s.cronMu.Unlock()
	if unchanged {
		return nil, nil
	}

	schedule, err := parseBackupScheduleRaw(raw)
	if err != nil {
		return nil, err
	}

	cronExpr := strings.TrimSpace(schedule.CronExpr)
	if schedule.Enabled && cronExpr != "" {
		s.cronMu.Lock()
		needsApply := s.cronSched != nil && (s.cronEntryID == 0 || s.activeCronExpr != cronExpr)
		s.cronMu.Unlock()
		if needsApply {
			if err := s.applyCronSchedule(schedule); err != nil {
				return schedule, err
			}
		}
	} else {
		s.removeCronSchedule()
	}

	s.recordScheduleSnapshot(hash, schedule.Enabled, cronExpr)
	return schedule, nil
}

func (s *BackupService) recordScheduleSnapshot(hash [32]byte, enabled bool, cronExpr string) {
	s.cronMu.Lock()
	s.lastScheduleRawHash = hash
	s.lastScheduleEnabled = enabled
	s.lastScheduleCronExpr = strings.TrimSpace(cronExpr)
	s.hasScheduleRawHash = true
	s.cronMu.Unlock()
}

func (s *BackupService) currentActiveCronExpr() string {
	s.cronMu.Lock()
	defer s.cronMu.Unlock()
	return s.activeCronExpr
}

func (s *BackupService) UpdateSchedule(ctx context.Context, cfg BackupScheduleConfig) (*BackupScheduleConfig, error) {
	cfg.CronExpr = strings.TrimSpace(cfg.CronExpr)
	if cfg.Enabled && cfg.CronExpr == "" {
		return nil, infraerrors.BadRequest("INVALID_CRON", "cron expression is required when schedule is enabled")
	}
	// 验证 cron 表达式
	if cfg.CronExpr != "" {
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
		if _, err := parser.Parse(cfg.CronExpr); err != nil {
			return nil, infraerrors.BadRequest("INVALID_CRON", fmt.Sprintf("invalid cron expression: %v", err))
		}
	}
	if strings.TrimSpace(cfg.StorageProvider) != "" {
		provider, provErr := NormalizeBackupStorageProvider(cfg.StorageProvider)
		if provErr != nil {
			return nil, provErr
		}
		cfg.StorageProvider = provider
	}
	if cfg.DisableCleanup {
		cfg.RetainDays = 0
		cfg.RetainCount = 0
	}
	if cfg.RetainDays < 0 || cfg.RetainCount < 0 {
		return nil, infraerrors.BadRequest("INVALID_RETENTION", "retain_days and retain_count must be non-negative")
	}
	// A schedule that keeps more completed backups than the record list can hold
	// would push the oldest ones out of the list. A disabled schedule never runs,
	// so it may still carry an old value and must stay switchable off.
	if cfg.Enabled && !cfg.DisableCleanup && cfg.RetainCount > maxBackupRetainCount {
		return nil, infraerrors.BadRequest("INVALID_RETENTION", fmt.Sprintf("retain_count must be at most %d", maxBackupRetainCount))
	}
	if cfg.MaxRateMBps < 0 || cfg.MaxRateMBps > maxBackupRateMBps {
		return nil, infraerrors.BadRequest("INVALID_BACKUP_RATE_LIMIT", fmt.Sprintf("max_rate_mbps must be between 0 and %d", maxBackupRateMBps))
	}
	normalizedRecipients, err := NormalizeAndValidateBackupAgeRecipients(cfg.AgeRecipients)
	if err != nil {
		return nil, err
	}
	cfg.AgeRecipients = normalizedRecipients

	if cfg.Enabled && cfg.StorageProvider == BackupStorageProviderGitHub {
		ghCfg, ghErr := s.loadGitHubConfig(ctx)
		if ghErr != nil {
			return nil, ghErr
		}
		if ghCfg == nil || !ghCfg.IsConfigured() {
			return nil, ErrBackupGitHubNotConfigured
		}
		if len(mergeBackupAgeRecipients(s.backupCfg.AgeRecipients, cfg.AgeRecipients)) == 0 {
			return nil, ErrBackupGitHubNeedsRecipient
		}
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal schedule config: %w", err)
	}

	s.scheduleOpMu.Lock()
	if err := s.settingRepo.Set(ctx, settingKeyBackupSchedule, string(data)); err != nil {
		s.scheduleOpMu.Unlock()
		return nil, fmt.Errorf("save schedule config: %w", err)
	}

	// 应用或停止定时任务
	if cfg.Enabled {
		if err := s.applyCronSchedule(&cfg); err != nil {
			s.scheduleOpMu.Unlock()
			return nil, err
		}
	} else {
		s.removeCronSchedule()
	}
	s.recordScheduleSnapshot(sha256.Sum256(data), cfg.Enabled, cfg.CronExpr)
	s.scheduleOpMu.Unlock()

	s.publishBackupConfigChanged(ctx)

	return &cfg, nil
}

func (s *BackupService) applyCronSchedule(cfg *BackupScheduleConfig) error {
	if s.backgroundJobsDisabled() {
		return nil
	}
	cronExpr := strings.TrimSpace(cfg.CronExpr)
	s.cronMu.Lock()
	defer s.cronMu.Unlock()

	if s.cronSched == nil {
		return fmt.Errorf("cron scheduler not initialized")
	}

	// 移除旧任务
	if s.cronEntryID != 0 {
		s.cronSched.Remove(s.cronEntryID)
		s.cronEntryID = 0
		s.activeCronExpr = ""
	}

	registeredExpr := cronExpr
	entryID, err := s.cronSched.AddFunc(cronExpr, func() {
		s.runScheduledBackupForCron(registeredExpr)
	})
	if err != nil {
		return infraerrors.BadRequest("INVALID_CRON", fmt.Sprintf("failed to schedule: %v", err))
	}
	s.cronEntryID = entryID
	s.activeCronExpr = cronExpr
	provider := cfg.StorageProvider
	if provider == "" {
		provider = BackupStorageProviderS3
	}
	logger.LegacyPrintf("service.backup", "[Backup] 定时备份已启用: %s (存储: %s, 仅关键表: %v, 加密: %v, 不自动清理: %v, 限速MB/s: %d)",
		cronExpr,
		provider,
		cfg.CriticalOnly || s.ServerCriticalModeForced(),
		s.AgeEncryptionEnabledForSchedule(cfg),
		cfg.DisableCleanup,
		cfg.MaxRateMBps,
	)
	return nil
}

func (s *BackupService) removeCronSchedule() {
	s.cronMu.Lock()
	defer s.cronMu.Unlock()
	s.activeCronExpr = ""
	if s.cronSched != nil && s.cronEntryID != 0 {
		s.cronSched.Remove(s.cronEntryID)
		s.cronEntryID = 0
		logger.LegacyPrintf("service.backup", "[Backup] 定时备份已停用")
	}
}

func (s *BackupService) runScheduledBackupForCron(expectedCronExpr string) {
	s.wg.Add(1)
	defer s.wg.Done()

	if expectedCronExpr != "" {
		if activeCronExpr := s.currentActiveCronExpr(); activeCronExpr != expectedCronExpr {
			logger.LegacyPrintf("service.backup", "[Backup] 定时备份跳过: 过期回调 (%s != 当前 %s)", expectedCronExpr, activeCronExpr)
			return
		}
	}

	ctx, cancel := context.WithTimeout(s.bgCtx, 30*time.Minute)
	defer cancel()

	// 多实例保护: 集群部署时只让 leader 执行定时备份, 避免每个实例各自对同一个
	// 数据库跑一次全量 dump、上传时峰值内存翻倍、以及多份同名对象互相覆盖。
	// 手动触发的备份 (CreateBackup/StartBackup) 不受此限, 运维仍可随时在任一节点强制备份。
	release, ok := s.acquireLeaderLock(ctx, backupScheduledLeaderLockKey, s.instanceID, backupScheduledLeaderLockTTL)
	if !ok {
		logger.LegacyPrintf("service.backup", "[Backup] 定时备份跳过: 本实例非 leader")
		return
	}
	defer release()

	// 读取定时备份配置中的过期天数与备份范围；读取失败或配置损坏时宁可跳过本次定时任务，
	// 也绝不能静默退化成 CriticalOnly=false 的无限制全库备份。
	schedule, err := s.GetSchedule(ctx)
	if err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 定时备份跳过: 读取定时备份配置失败: %v", err)
		return
	}
	if schedule == nil || !schedule.Enabled || strings.TrimSpace(schedule.CronExpr) == "" {
		logger.LegacyPrintf("service.backup", "[Backup] 定时备份跳过: 定时备份已停用或未配置 cron 表达式")
		s.removeCronSchedule()
		return
	}
	dbCronExpr := strings.TrimSpace(schedule.CronExpr)
	activeCronExpr := s.currentActiveCronExpr()
	if (expectedCronExpr != "" && dbCronExpr != expectedCronExpr) || (activeCronExpr != "" && dbCronExpr != activeCronExpr) {
		logger.LegacyPrintf("service.backup", "[Backup] 定时备份跳过: cron 表达式已变更 (回调=%s 当前=%s DB=%s)，热重载本地调度", expectedCronExpr, activeCronExpr, dbCronExpr)
		if activeCronExpr != dbCronExpr {
			if applyErr := s.applyCronSchedule(schedule); applyErr != nil {
				logger.LegacyPrintf("service.backup", "[Backup] 热重载定时备份配置失败: %v", applyErr)
			}
		}
		return
	}
	expireDays := 14 // 默认14天过期
	criticalOnly := false
	storageProvider := ""
	preserveRemote := false
	if schedule != nil {
		storageProvider = schedule.StorageProvider
		if schedule.DisableCleanup {
			expireDays = 0
			preserveRemote = true
		} else {
			expireDays = schedule.RetainDays
			if expireDays < 0 {
				expireDays = 0
			}
			if storageProvider == BackupStorageProviderGitHub && schedule.RetainDays == 0 && schedule.RetainCount == 0 {
				preserveRemote = true
			}
		}
		criticalOnly = schedule.CriticalOnly
	}

	logger.LegacyPrintf("service.backup", "[Backup] 开始执行定时备份, 存储: %s, 过期天数: %d, 仅关键表: %v, 保留远端: %v",
		storageProvider, expireDays, criticalOnly || s.ServerCriticalModeForced(), preserveRemote)
	record, err := s.CreateBackupWithOptions(ctx, "scheduled", expireDays, BackupOptions{
		CriticalOnly:    criticalOnly,
		StorageProvider: storageProvider,
		PreserveRemote:  preserveRemote,
	})
	if err != nil {
		if errors.Is(err, ErrBackupInProgress) {
			logger.LegacyPrintf("service.backup", "[Backup] 定时备份跳过: 已有备份正在进行中")
		} else {
			logger.LegacyPrintf("service.backup", "[Backup] 定时备份失败: %v", err)
		}
		return
	}
	logger.LegacyPrintf("service.backup", "[Backup] 定时备份完成: id=%s storage=%s scope=%s size=%d",
		record.ID, recordStorageProvider(record), record.Scope, record.SizeBytes)

	// 清理过期备份（复用已加载的 schedule）
	if schedule == nil || schedule.DisableCleanup {
		return
	}
	if err := s.cleanupOldBackups(ctx, schedule); err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 清理过期备份失败: %v", err)
	}
}

// ─── 备份/恢复核心 ───

// CreateBackup 创建数据库备份并上传到 S3。
// expireDays: 备份过期天数，0=永不过期，默认14天
func (s *BackupService) CreateBackup(ctx context.Context, triggeredBy string, expireDays int) (*BackupRecord, error) {
	return s.CreateBackupWithOptions(ctx, triggeredBy, expireDays, BackupOptions{})
}

type resolvedBackupTarget struct {
	provider string
	store    BackupObjectStore
	s3Cfg    *BackupS3Config
	ghCfg    *BackupGitHubConfig
}

func (s *BackupService) resolveBackupTarget(ctx context.Context, rawProvider string) (resolvedBackupTarget, error) {
	provider, err := NormalizeBackupStorageProvider(rawProvider)
	if err != nil {
		return resolvedBackupTarget{}, err
	}
	if provider == BackupStorageProviderGitHub {
		ghCfg, loadErr := s.loadGitHubConfig(ctx)
		if loadErr != nil {
			return resolvedBackupTarget{}, loadErr
		}
		if ghCfg == nil || !ghCfg.IsConfigured() {
			return resolvedBackupTarget{}, ErrBackupGitHubNotConfigured
		}
		store, storeErr := s.getOrCreateGitHubStore(ctx, ghCfg)
		if storeErr != nil {
			return resolvedBackupTarget{}, fmt.Errorf("init GitHub backup store: %w", storeErr)
		}
		return resolvedBackupTarget{
			provider: BackupStorageProviderGitHub,
			store:    store,
			ghCfg:    ghCfg,
		}, nil
	}

	s3Cfg, loadErr := s.loadS3Config(ctx)
	if loadErr != nil {
		return resolvedBackupTarget{}, loadErr
	}
	if s3Cfg == nil || !s3Cfg.IsConfigured() {
		return resolvedBackupTarget{}, ErrBackupS3NotConfigured
	}
	store, storeErr := s.getOrCreateStore(ctx, s3Cfg)
	if storeErr != nil {
		return resolvedBackupTarget{}, fmt.Errorf("init object store: %w", storeErr)
	}
	return resolvedBackupTarget{
		provider: BackupStorageProviderS3,
		store:    store,
		s3Cfg:    s3Cfg,
	}, nil
}

func (s *BackupService) buildGitHubMonthlyTag(cfg *BackupGitHubConfig, now time.Time) string {
	prefix := defaultGitHubTagPrefix
	if cfg != nil && strings.TrimSpace(cfg.TagPrefix) != "" {
		prefix = strings.TrimSpace(cfg.TagPrefix)
	}
	return fmt.Sprintf("%s-%s", prefix, now.Format("2006-01"))
}

func (s *BackupService) buildGitHubKey(cfg *BackupGitHubConfig, now time.Time, backupID string, fileName string) (key string, location string) {
	tag := s.buildGitHubMonthlyTag(cfg, now)
	assetName := fileName
	if backupID != "" {
		if idx := strings.Index(fileName, "."); idx > 0 {
			assetName = fileName[:idx] + "_" + backupID + fileName[idx:]
		} else {
			assetName = fileName + "_" + backupID
		}
	}
	repo := ""
	if cfg != nil {
		repo = strings.TrimSpace(cfg.Repository)
	}
	return tag + "/" + assetName, fmt.Sprintf("%s@%s", repo, tag)
}

// CreateBackupWithOptions 创建数据库备份并上传到所选存储（S3 或 GitHub Releases），支持单次备份范围选项（如仅备份关键表）。
func (s *BackupService) CreateBackupWithOptions(ctx context.Context, triggeredBy string, expireDays int, opts BackupOptions) (*BackupRecord, error) {
	if s.shuttingDown.Load() {
		return nil, infraerrors.ServiceUnavailable("SERVER_SHUTTING_DOWN", "server is shutting down")
	}

	s.opMu.Lock()
	if s.backingUp {
		s.opMu.Unlock()
		return nil, ErrBackupInProgress
	}
	s.backingUp = true
	s.opMu.Unlock()
	defer func() {
		s.opMu.Lock()
		s.backingUp = false
		s.opMu.Unlock()
	}()

	target, err := s.resolveBackupTarget(ctx, opts.StorageProvider)
	if err != nil {
		return nil, err
	}

	run, err := s.resolveBackupRun(ctx, opts)
	if err != nil {
		return nil, err
	}
	if target.provider == BackupStorageProviderGitHub && !run.encrypted() {
		return nil, ErrBackupGitHubNeedsRecipient
	}
	now := time.Now()
	backupID := uuid.New().String()[:8]
	fileName := s.backupFileNameForScope(now, run.mode.scope, run.encrypted())
	var objectKey, storageProvider, storageLocation, storageRepository, storageAPIBase string
	if target.provider == BackupStorageProviderGitHub {
		objectKey, storageLocation = s.buildGitHubKey(target.ghCfg, now, backupID, fileName)
		storageProvider = BackupStorageProviderGitHub
		if target.ghCfg != nil {
			storageRepository = strings.TrimSpace(target.ghCfg.Repository)
			storageAPIBase = githubURLOrigin(target.ghCfg.APIBaseURL)
		}
	} else {
		objectKey = s.buildS3Key(target.s3Cfg, fileName)
	}

	var expiresAt string
	if expireDays > 0 {
		expiresAt = now.AddDate(0, 0, expireDays).Format(time.RFC3339)
	}

	record := &BackupRecord{
		ID:                backupID,
		Status:            "running",
		BackupType:        "postgres",
		Scope:             run.mode.scope,
		Encrypted:         run.encrypted(),
		FileName:          fileName,
		S3Key:             objectKey,
		TriggeredBy:       triggeredBy,
		StartedAt:         now.Format(time.RFC3339),
		ExpiresAt:         expiresAt,
		StorageProvider:   storageProvider,
		StorageLocation:   storageLocation,
		StorageRepository: storageRepository,
		StorageAPIBase:    storageAPIBase,
		PreserveRemote:    opts.PreserveRemote,
	}

	archivePath, sizeBytes, digest, err := s.createCompressedBackupFileForRun(ctx, run)
	if err != nil {
		record.Status = "failed"
		record.ErrorMsg = err.Error()
		record.FinishedAt = time.Now().Format(time.RFC3339)
		_ = s.saveRecord(ctx, record)
		return record, err
	}
	defer func() { _ = cleanupBackupFiles(archivePath) }()
	record.SizeBytes = sizeBytes
	record.SHA256 = recordedDigestForMode(run.mode, digest)
	if err := s.saveRecord(ctx, record); err != nil {
		return nil, fmt.Errorf("save initial record: %w", err)
	}
	if err := s.uploadBackupArchiveForTarget(ctx, record, target, now, archivePath); err != nil {
		record.Status = "failed"
		record.ErrorMsg = err.Error()
		record.FinishedAt = time.Now().Format(time.RFC3339)
		_ = s.saveRecord(ctx, record)
		return record, err
	}

	record.Status = "completed"
	record.FinishedAt = time.Now().Format(time.RFC3339)
	if err := s.saveRecord(ctx, record); err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 保存备份记录失败: %v", err)
	}

	return record, nil
}

// StartBackup 异步创建备份，立即返回 running 状态的记录
func (s *BackupService) StartBackup(ctx context.Context, triggeredBy string, expireDays int) (*BackupRecord, error) {
	return s.StartBackupWithOptions(ctx, triggeredBy, expireDays, BackupOptions{})
}

// StartBackupWithOptions 异步创建备份，支持单次备份范围选项（如仅备份关键表）与存储目标。
func (s *BackupService) StartBackupWithOptions(ctx context.Context, triggeredBy string, expireDays int, opts BackupOptions) (*BackupRecord, error) {
	if s.shuttingDown.Load() {
		return nil, infraerrors.ServiceUnavailable("SERVER_SHUTTING_DOWN", "server is shutting down")
	}

	s.opMu.Lock()
	if s.backingUp {
		s.opMu.Unlock()
		return nil, ErrBackupInProgress
	}
	s.backingUp = true
	s.opMu.Unlock()

	// 初始化阶段出错时自动重置标志
	launched := false
	defer func() {
		if !launched {
			s.opMu.Lock()
			s.backingUp = false
			s.opMu.Unlock()
		}
	}()

	// 在返回前加载存储配置和创建 store，避免 goroutine 中配置被修改
	target, err := s.resolveBackupTarget(ctx, opts.StorageProvider)
	if err != nil {
		return nil, err
	}

	run, err := s.resolveBackupRun(ctx, opts)
	if err != nil {
		return nil, err
	}
	recipients, err := parseAgeRecipients(run.ageRecipients)
	if err != nil {
		return nil, err
	}
	if run.mode.requireRecipient && len(recipients) == 0 {
		return nil, ErrBackupCriticalNeedsRecipient
	}
	if target.provider == BackupStorageProviderGitHub && len(recipients) == 0 {
		return nil, ErrBackupGitHubNeedsRecipient
	}

	now := time.Now()
	backupID := uuid.New().String()[:8]
	fileName := s.backupFileNameForScope(now, run.mode.scope, run.encrypted())
	var objectKey, storageProvider, storageLocation, storageRepository, storageAPIBase string
	if target.provider == BackupStorageProviderGitHub {
		objectKey, storageLocation = s.buildGitHubKey(target.ghCfg, now, backupID, fileName)
		storageProvider = BackupStorageProviderGitHub
		if target.ghCfg != nil {
			storageRepository = strings.TrimSpace(target.ghCfg.Repository)
			storageAPIBase = githubURLOrigin(target.ghCfg.APIBaseURL)
		}
	} else {
		objectKey = s.buildS3Key(target.s3Cfg, fileName)
	}

	var expiresAt string
	if expireDays > 0 {
		expiresAt = now.AddDate(0, 0, expireDays).Format(time.RFC3339)
	}

	record := &BackupRecord{
		ID:                backupID,
		Status:            "running",
		BackupType:        "postgres",
		Scope:             run.mode.scope,
		Encrypted:         run.encrypted(),
		FileName:          fileName,
		S3Key:             objectKey,
		TriggeredBy:       triggeredBy,
		StartedAt:         now.Format(time.RFC3339),
		ExpiresAt:         expiresAt,
		Progress:          "pending",
		StorageProvider:   storageProvider,
		StorageLocation:   storageLocation,
		StorageRepository: storageRepository,
		StorageAPIBase:    storageAPIBase,
		PreserveRemote:    opts.PreserveRemote,
	}

	if err := s.saveRecord(ctx, record); err != nil {
		return nil, fmt.Errorf("save initial record: %w", err)
	}

	launched = true
	// 在启动 goroutine 前完成拷贝，避免数据竞争
	result := *record

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.opMu.Lock()
			s.backingUp = false
			s.opMu.Unlock()
		}()
		defer func() {
			if r := recover(); r != nil {
				logger.LegacyPrintf("service.backup", "[Backup] panic recovered: %v", r)
				record.Status = "failed"
				record.ErrorMsg = fmt.Sprintf("internal panic: %v", r)
				record.Progress = ""
				record.FinishedAt = time.Now().Format(time.RFC3339)
				_ = s.saveRecord(context.Background(), record)
			}
		}()
		s.executeBackup(record, target, now, run)
	}()

	return &result, nil
}

// executeBackup 后台执行备份（独立于 HTTP context）
func (s *BackupService) executeBackup(record *BackupRecord, target resolvedBackupTarget, now time.Time, run resolvedBackupRun) {
	ctx, cancel := context.WithTimeout(s.bgCtx, 30*time.Minute)
	defer cancel()

	// 阶段1: pg_dump -> gzip -> (可选 age) 临时文件
	record.Progress = "dumping"
	_ = s.saveRecord(ctx, record)
	archivePath, sizeBytes, digest, err := s.createCompressedBackupFileForRun(ctx, run)
	if err != nil {
		record.Status = "failed"
		record.ErrorMsg = err.Error()
		record.Progress = ""
		record.FinishedAt = time.Now().Format(time.RFC3339)
		_ = s.saveRecord(context.Background(), record)
		return
	}
	defer func() { _ = cleanupBackupFiles(archivePath) }()
	record.SizeBytes = sizeBytes
	record.SHA256 = recordedDigestForMode(run.mode, digest)

	// 阶段2: 单对象或分卷上传
	record.Progress = "uploading"
	_ = s.saveRecord(ctx, record)
	if err := s.uploadBackupArchiveForTarget(ctx, record, target, now, archivePath); err != nil {
		record.Status = "failed"
		record.ErrorMsg = err.Error()
		record.Progress = ""
		record.FinishedAt = time.Now().Format(time.RFC3339)
		_ = s.saveRecord(context.Background(), record)
		return
	}

	record.SizeBytes = sizeBytes
	record.Status = "completed"
	record.Progress = ""
	record.FinishedAt = time.Now().Format(time.RFC3339)
	if err := s.saveRecord(context.Background(), record); err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 保存备份记录失败: %v", err)
	}
}

func (s *BackupService) createCompressedBackupFileForRun(ctx context.Context, run resolvedBackupRun) (string, int64, string, error) {
	mode := run.mode

	// Resolve the recipients before pg_dump starts or anything touches the disk:
	// a bad key must fail the backup, never degrade it into a plaintext archive.
	recipients, err := parseAgeRecipients(run.ageRecipients)
	if err != nil {
		return "", 0, "", err
	}
	// Fail closed: deployment-level backup.exclude_table_data without a recipient
	// must never turn a critical snapshot into plaintext.
	if mode.requireRecipient && len(recipients) == 0 {
		return "", 0, "", ErrBackupCriticalNeedsRecipient
	}

	// Cancelling this context kills pg_dump at once when the copy aborts (size
	// limit, disk error) instead of waiting for it to hit the closed pipe.
	dumpCtx, cancelDump := context.WithCancel(ctx)
	defer cancelDump()
	dumpReader, err := s.dumpDatabase(dumpCtx, mode.excludeTables)
	if err != nil {
		return "", 0, "", fmt.Errorf("pg_dump: %w", err)
	}
	pattern := staleBackupFilePrefix + "*.sql.gz"
	if len(recipients) > 0 {
		pattern += ".age"
	}
	archive, err := s.createArchiveFile(pattern)
	if err != nil {
		// Close waits for pg_dump to exit; if it is still waiting for a table lock
		// that could take the whole lock timeout (or forever for a whole dump).
		cancelDump()
		_ = dumpReader.Close()
		return "", 0, "", fmt.Errorf("create backup archive: %w", err)
	}
	archivePath := archive.Name()

	limit, builtinLimit := s.archiveLimitForScope(mode.scope)
	digest := sha256.New()
	sink := &limitedArchiveWriter{w: io.MultiWriter(archive, digest), limit: limit, builtin: builtinLimit}
	var src io.Reader = dumpReader
	if run.maxRateMBps > 0 {
		src = newRateLimitedReader(dumpCtx, dumpReader, int64(run.maxRateMBps)<<20)
	}
	copyErr := s.writeBackupArchiveForScope(sink, src, recipients, mode.scope)
	if copyErr != nil {
		cancelDump()
	}
	if closeErr := dumpReader.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if closeErr := archive.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = cleanupBackupFiles(archivePath)
		return "", 0, "", fmt.Errorf("gzip/dump failed: %w", copyErr)
	}

	info, err := os.Stat(archivePath)
	if err != nil {
		_ = cleanupBackupFiles(archivePath)
		return "", 0, "", fmt.Errorf("stat backup archive: %w", err)
	}
	return archivePath, info.Size(), hex.EncodeToString(digest.Sum(nil)), nil
}

func (s *BackupService) dumpDatabase(ctx context.Context, excludeTables []string) (io.ReadCloser, error) {
	if s.dumper == nil {
		return nil, errors.New("database dumper is not configured")
	}
	if len(excludeTables) > 0 {
		if scoped, ok := s.dumper.(ScopedDBDumper); ok {
			return scoped.DumpWithOptions(ctx, BackupDumpOptions{ExcludeTableData: excludeTables})
		}
		// When exclusions came from runtime options rather than deployment config
		// (backup.exclude_table_data), never silently fall back to Dump(ctx) which
		// would run a whole-database dump under a "critical" record.
		if len(s.backupCfg.ExcludeTableData) == 0 {
			return nil, ErrBackupScopedDumperUnsupported
		}
	}
	return s.dumper.Dump(ctx)
}

// backupArchiveFile is the staged archive. It is an *os.File in production; tests
// wrap it to make Close fail.
type backupArchiveFile interface {
	io.WriteCloser
	Name() string
}

func createStagedArchive(pattern string) (backupArchiveFile, error) {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// recordedDigestForMode returns the archive SHA256 digest to store in the
// backup record so every backup (including default whole-database dumps) is
// integrity-checked on restore.
func recordedDigestForMode(_ resolvedBackupMode, digest string) string {
	return digest
}

// writeBackupArchiveForScope streams src through gzip into dst, with an age
// encryptor in between when recipients are set (dump -> gzip -> age -> dst).
// Closers run innermost first, so the gzip trailer and the age final chunk are
// both in dst before the caller closes the file. A partial snapshot is re-taken
// often, so it trades compression ratio for CPU; the whole-database dump keeps
// the default.
func (s *BackupService) writeBackupArchiveForScope(dst io.Writer, src io.Reader, recipients []age.Recipient, scope string) (err error) {
	return writeBackupArchive(dst, src, recipients, scope, s.ageEncrypt)
}

// ValidateUpgradeArchiveConfig validates backup archive settings (such as age
// recipients) before acquiring database locks or starting pg_dump.
func ValidateUpgradeArchiveConfig(cfg config.BackupConfig) error {
	_, err := parseAgeRecipients(cfg.AgeRecipients)
	return err
}

// WriteUpgradeArchive writes a full local snapshot using the configured
// encryption and size limit prior to a database migration.
func WriteUpgradeArchive(dst io.Writer, src io.Reader, cfg config.BackupConfig) error {
	recipients, err := parseAgeRecipients(cfg.AgeRecipients)
	if err != nil {
		return err
	}
	reader := bufio.NewReader(src)
	if _, err := reader.Peek(1); err != nil {
		return fmt.Errorf("read database dump: %w", err)
	}
	return writeBackupArchive(&limitedArchiveWriter{w: dst, limit: cfg.MaxArchiveBytes}, reader, recipients, "", age.Encrypt)
}

func writeBackupArchive(dst io.Writer, src io.Reader, recipients []age.Recipient, scope string, encrypt func(io.Writer, ...age.Recipient) (io.WriteCloser, error)) (err error) {
	out := dst
	if len(recipients) > 0 {
		enc, encErr := encrypt(dst, recipients...)
		if encErr != nil {
			return fmt.Errorf("create age encryptor: %w", encErr)
		}
		defer func() {
			if closeErr := enc.Close(); err == nil && closeErr != nil {
				err = closeErr
			}
		}()
		out = enc
	}

	level := gzip.DefaultCompression
	if scope != "" {
		level = gzip.BestSpeed
	}
	gzWriter, _ := gzip.NewWriterLevel(out, level) // the error is only for an invalid level
	_, err = io.Copy(gzWriter, src)
	if closeErr := gzWriter.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	return err
}

// parseAgeRecipients turns configured age public keys into recipients. The key
// text is left out of the error on purpose.
func parseAgeRecipients(keys []string) ([]age.Recipient, error) {
	for _, key := range keys {
		if isAgePrivateKey(key) {
			return nil, ErrBackupAgePrivateKeyForbidden
		}
	}
	recipients := make([]age.Recipient, 0, len(keys))
	for i, key := range keys {
		trimmed := strings.TrimSpace(key)
		recipient, err := age.ParseX25519Recipient(trimmed)
		if err != nil {
			return nil, infraerrors.BadRequest(
				"BACKUP_AGE_RECIPIENT_INVALID",
				fmt.Sprintf("backup age recipient %d is not a valid age X25519 public key", i+1),
			)
		}
		recipients = append(recipients, recipient)
	}
	return recipients, nil
}

// rateLimitedReader paces reads from r to at most bytesPerSec bytes/sec while
// honouring ctx cancellation. Throttling pg_dump's stdout pipe backpressures
// PostgreSQL reads, gzip/age CPU, and staged disk writes together.
type rateLimitedReader struct {
	ctx         context.Context
	r           io.Reader
	bytesPerSec int64
	nextAllowed time.Time
	now         func() time.Time
}

func newRateLimitedReader(ctx context.Context, r io.Reader, bytesPerSec int64) io.Reader {
	if bytesPerSec <= 0 {
		return r
	}
	return &rateLimitedReader{
		ctx:         ctx,
		r:           r,
		bytesPerSec: bytesPerSec,
		now:         time.Now,
	}
}

func (rl *rateLimitedReader) Read(p []byte) (int, error) {
	if err := rl.ctx.Err(); err != nil {
		return 0, err
	}
	now := rl.now()
	if !rl.nextAllowed.IsZero() {
		if wait := rl.nextAllowed.Sub(now); wait >= time.Millisecond {
			timer := time.NewTimer(wait)
			select {
			case <-rl.ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return 0, rl.ctx.Err()
			case <-timer.C:
			}
			now = rl.now()
		}
	}
	if len(p) > backupRateChunkBytes {
		p = p[:backupRateChunkBytes]
	}
	n, err := rl.r.Read(p)
	if n > 0 {
		cost := time.Duration(float64(n) / float64(rl.bytesPerSec) * float64(time.Second))
		if rl.nextAllowed.IsZero() || rl.nextAllowed.Before(now) {
			rl.nextAllowed = now.Add(cost)
		} else {
			rl.nextAllowed = rl.nextAllowed.Add(cost)
		}
	}
	return n, err
}

// limitedArchiveWriter counts the bytes that reach the archive on disk and fails
// the write that takes the total past limit (0 = unlimited). After the first
// failure it refuses everything, so a trailing flush cannot keep growing the file.
type limitedArchiveWriter struct {
	w       io.Writer
	limit   int64
	builtin bool // limit is the built-in one of a critical snapshot, not backup.max_archive_bytes
	written int64
	err     error
}

func (l *limitedArchiveWriter) Write(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	n, err := l.w.Write(p)
	l.written += int64(n)
	if err == nil && l.limit > 0 && l.written > l.limit {
		source := "backup.max_archive_bytes"
		if l.builtin {
			source = "built-in default for a critical snapshot; set backup.max_archive_bytes to change it"
		}
		err = fmt.Errorf("%w: limit %d bytes (%s), written %d bytes", ErrBackupArchiveTooLarge, l.limit, source, l.written)
	}
	l.err = err
	return n, err
}

func (s *BackupService) uploadSingleObject(ctx context.Context, objectStore BackupObjectStore, key string, filePath string, contentType string) (string, error) {
	if located, ok := objectStore.(BackupObjectStoreWithLocator); ok {
		_, resolvedKey, err := located.UploadFileLocated(ctx, key, filePath, contentType)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(resolvedKey) != "" {
			return resolvedKey, nil
		}
		return key, nil
	}
	if _, err := objectStore.UploadFile(ctx, key, filePath, contentType); err != nil {
		return "", err
	}
	return key, nil
}

func (s *BackupService) uploadBackupArchiveForTarget(ctx context.Context, record *BackupRecord, target resolvedBackupTarget, now time.Time, archivePath string) error {
	objectStore := target.store
	info, err := os.Stat(archivePath)
	if err != nil {
		return fmt.Errorf("stat backup archive: %w", err)
	}
	partSize := s.partSizeBytes
	if partSize <= 0 {
		partSize = defaultBackupPartSizeBytes
	}
	if target.provider == BackupStorageProviderGitHub && partSize > githubMaxAssetPartBytes {
		partSize = githubMaxAssetPartBytes
	}
	if info.Size() <= partSize {
		resolvedKey, upErr := s.uploadSingleObject(ctx, objectStore, record.S3Key, archivePath, backupContentType(record))
		if upErr != nil {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), backupObjectCleanupTimeout)
			cleanupErr := deleteBackupObjectKeys(cleanupCtx, objectStore, record)
			cleanupCancel()
			return errors.Join(fmt.Errorf("backup upload: %w", upErr), cleanupErr)
		}
		record.S3Key = resolvedKey
		if target.provider == BackupStorageProviderGitHub && target.ghCfg != nil {
			if _, actualTag, _ := parseGitHubObjectKey(resolvedKey); actualTag != "" {
				record.StorageLocation = fmt.Sprintf("%s@%s", target.ghCfg.Repository, actualTag)
			}
		}
		record.Parts = nil
		return nil
	}

	localParts, err := splitBackupFile(archivePath, partSize)
	if err != nil {
		return fmt.Errorf("split backup archive: %w", err)
	}
	defer func() {
		paths := make([]string, 0, len(localParts))
		for _, part := range localParts {
			paths = append(paths, part.Path)
		}
		_ = cleanupBackupFiles(paths...)
	}()
	if target.provider == BackupStorageProviderS3 && target.s3Cfg == nil {
		return errors.New("backup S3 config is unavailable for split upload")
	}

	record.S3Key = ""
	record.Parts = make([]BackupPart, 0, len(localParts))
	var partRoot string
	var ghTag string
	if target.provider == BackupStorageProviderGitHub {
		ghTag = s.buildGitHubMonthlyTag(target.ghCfg, now)
	} else {
		partRoot = strings.TrimRight(s.buildS3Key(target.s3Cfg, record.ID), "/")
	}
	for _, part := range localParts {
		var partKey string
		if target.provider == BackupStorageProviderGitHub {
			partKey = fmt.Sprintf("%s/%s.part-%06d", ghTag, record.FileName+"_"+record.ID, part.Index)
		} else {
			partKey = s.buildBackupPartKey(partRoot, part.Index)
		}
		record.Parts = append(record.Parts, BackupPart{
			Index:     part.Index,
			S3Key:     partKey,
			SizeBytes: part.SizeBytes,
			SHA256:    part.SHA256,
		})
	}
	if err := s.saveRecord(ctx, record); err != nil {
		return fmt.Errorf("save split backup plan: %w", err)
	}
	for i, part := range localParts {
		resolvedKey, upErr := s.uploadSingleObject(ctx, objectStore, record.Parts[i].S3Key, part.Path, "application/octet-stream")
		if upErr != nil {
			// PUT 可能已经在对象存储端成功、但客户端因超时收到错误；
			// 因此失败时清理整份分卷计划，而不只清理此前返回成功的卷。
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), backupObjectCleanupTimeout)
			cleanupErr := deleteBackupObjectKeys(cleanupCtx, objectStore, record)
			cleanupCancel()
			return errors.Join(fmt.Errorf("upload backup part %d: %w", part.Index, upErr), cleanupErr)
		}
		record.Parts[i].S3Key = resolvedKey
	}
	if target.provider == BackupStorageProviderGitHub && target.ghCfg != nil {
		var actualTags []string
		seenTags := make(map[string]struct{}, len(record.Parts))
		for _, part := range record.Parts {
			if _, actualTag, _ := parseGitHubObjectKey(part.S3Key); actualTag != "" {
				if _, exists := seenTags[actualTag]; !exists {
					seenTags[actualTag] = struct{}{}
					actualTags = append(actualTags, actualTag)
				}
			}
		}
		if len(actualTags) > 0 {
			record.StorageLocation = fmt.Sprintf("%s@%s", target.ghCfg.Repository, strings.Join(actualTags, ","))
		}
	}
	return nil
}

func (s *BackupService) buildBackupPartKey(root string, index int) string {
	return fmt.Sprintf("%s/payload.part-%06d", strings.TrimRight(root, "/"), index)
}

// RestoreBackup 从 S3 下载备份并流式恢复到数据库
func (s *BackupService) RestoreBackup(ctx context.Context, backupID string) error {
	s.opMu.Lock()
	if s.restoring {
		s.opMu.Unlock()
		return ErrRestoreInProgress
	}
	s.restoring = true
	s.opMu.Unlock()
	defer func() {
		s.opMu.Lock()
		s.restoring = false
		s.opMu.Unlock()
	}()

	record, err := s.GetBackupRecord(ctx, backupID)
	if err != nil {
		return err
	}
	if record.restoreUnsupported() {
		return ErrBackupRestoreUnsupported
	}
	if record.Status != "completed" {
		return infraerrors.BadRequest("BACKUP_NOT_COMPLETED", "can only restore from a completed backup")
	}

	s3Cfg, err := s.loadS3Config(ctx)
	if err != nil {
		return err
	}
	objectStore, err := s.getOrCreateStore(ctx, s3Cfg)
	if err != nil {
		return fmt.Errorf("init object store: %w", err)
	}

	if len(record.Parts) > 0 {
		archivePath, err := s.downloadBackupPartsWithDigest(ctx, objectStore, record.Parts, record.SHA256)
		if err != nil {
			return err
		}
		defer func() { _ = cleanupBackupFiles(archivePath) }()
		return s.restoreArchive(ctx, archivePath)
	}

	archivePath, err := s.downloadSingleBackupArchive(ctx, objectStore, record)
	if err != nil {
		return err
	}
	defer func() { _ = cleanupBackupFiles(archivePath) }()
	return s.restoreArchive(ctx, archivePath)
}

// StartRestore 异步恢复备份，立即返回
func (s *BackupService) StartRestore(ctx context.Context, backupID string) (*BackupRecord, error) {
	if s.shuttingDown.Load() {
		return nil, infraerrors.ServiceUnavailable("SERVER_SHUTTING_DOWN", "server is shutting down")
	}

	s.opMu.Lock()
	if s.restoring {
		s.opMu.Unlock()
		return nil, ErrRestoreInProgress
	}
	s.restoring = true
	s.opMu.Unlock()

	// 初始化阶段出错时自动重置标志
	launched := false
	defer func() {
		if !launched {
			s.opMu.Lock()
			s.restoring = false
			s.opMu.Unlock()
		}
	}()

	record, err := s.GetBackupRecord(ctx, backupID)
	if err != nil {
		return nil, err
	}
	if record.restoreUnsupported() {
		return nil, ErrBackupRestoreUnsupported
	}
	if record.Status != "completed" {
		return nil, infraerrors.BadRequest("BACKUP_NOT_COMPLETED", "can only restore from a completed backup")
	}

	s3Cfg, err := s.loadS3Config(ctx)
	if err != nil {
		return nil, err
	}
	objectStore, err := s.getOrCreateStore(ctx, s3Cfg)
	if err != nil {
		return nil, fmt.Errorf("init object store: %w", err)
	}

	record.RestoreStatus = "running"
	_ = s.saveRecord(ctx, record)

	launched = true
	result := *record

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.opMu.Lock()
			s.restoring = false
			s.opMu.Unlock()
		}()
		defer func() {
			if r := recover(); r != nil {
				logger.LegacyPrintf("service.backup", "[Backup] restore panic recovered: %v", r)
				record.RestoreStatus = "failed"
				record.RestoreError = fmt.Sprintf("internal panic: %v", r)
				_ = s.saveRecord(context.Background(), record)
			}
		}()
		s.executeRestore(record, objectStore)
	}()

	return &result, nil
}

// executeRestore 后台执行恢复
func (s *BackupService) executeRestore(record *BackupRecord, objectStore BackupObjectStore) {
	// StartRestore already refused these; this is the last guard before psql, so a
	// future caller of executeRestore cannot replay a partial or encrypted snapshot.
	if record.restoreUnsupported() {
		record.RestoreStatus = "failed"
		record.RestoreError = ErrBackupRestoreUnsupported.Message
		_ = s.saveRecord(context.Background(), record)
		return
	}

	ctx, cancel := context.WithTimeout(s.bgCtx, 30*time.Minute)
	defer cancel()

	if len(record.Parts) > 0 {
		archivePath, err := s.downloadBackupPartsWithDigest(ctx, objectStore, record.Parts, record.SHA256)
		if err != nil {
			record.RestoreStatus = "failed"
			record.RestoreError = err.Error()
			_ = s.saveRecord(context.Background(), record)
			return
		}
		defer func() { _ = cleanupBackupFiles(archivePath) }()
		if err := s.restoreArchive(ctx, archivePath); err != nil {
			record.RestoreStatus = "failed"
			record.RestoreError = fmt.Sprintf("pg restore: %v", err)
			_ = s.saveRecord(context.Background(), record)
			return
		}
		record.RestoreStatus = "completed"
		record.RestoredAt = time.Now().Format(time.RFC3339)
		if err := s.saveRecord(context.Background(), record); err != nil {
			logger.LegacyPrintf("service.backup", "[Backup] 保存恢复记录失败: %v", err)
		}
		return
	}

	archivePath, err := s.downloadSingleBackupArchive(ctx, objectStore, record)
	if err != nil {
		record.RestoreStatus = "failed"
		record.RestoreError = err.Error()
		_ = s.saveRecord(context.Background(), record)
		return
	}
	defer func() { _ = cleanupBackupFiles(archivePath) }()

	if err := s.restoreArchive(ctx, archivePath); err != nil {
		record.RestoreStatus = "failed"
		record.RestoreError = fmt.Sprintf("pg restore: %v", err)
		_ = s.saveRecord(context.Background(), record)
		return
	}

	record.RestoreStatus = "completed"
	record.RestoredAt = time.Now().Format(time.RFC3339)
	if err := s.saveRecord(context.Background(), record); err != nil {
		logger.LegacyPrintf("service.backup", "[Backup] 保存恢复记录失败: %v", err)
	}
}

func (s *BackupService) downloadSingleBackupArchive(ctx context.Context, objectStore BackupObjectStore, record *BackupRecord) (path string, err error) {
	if record == nil || strings.TrimSpace(record.S3Key) == "" {
		return "", errors.New("backup object key is empty")
	}
	body, err := objectStore.Download(ctx, record.S3Key)
	if err != nil {
		return "", fmt.Errorf("S3 download failed: %w", err)
	}

	archive, err := os.CreateTemp("", "sub2api-restore-*.sql.gz")
	if err != nil {
		_ = body.Close()
		return "", fmt.Errorf("create restore archive: %w", err)
	}
	path = archive.Name()
	cleanup := func() {
		_ = archive.Close()
		_ = cleanupBackupFiles(path)
	}

	hash := sha256.New()
	var src io.Reader = body
	if record.SizeBytes > 0 {
		src = io.LimitReader(body, record.SizeBytes+1)
	}
	written, copyErr := io.Copy(io.MultiWriter(archive, hash), src)
	closeErr := body.Close()
	if copyErr != nil {
		cleanup()
		return "", fmt.Errorf("read backup archive: %w", copyErr)
	}
	if closeErr != nil {
		cleanup()
		return "", fmt.Errorf("close backup archive stream: %w", closeErr)
	}
	if record.SizeBytes > 0 && written != record.SizeBytes {
		cleanup()
		return "", fmt.Errorf("backup archive size mismatch: got %d, want %d", written, record.SizeBytes)
	}
	expectedDigest := strings.TrimSpace(record.SHA256)
	if expectedDigest != "" {
		actualDigest := hex.EncodeToString(hash.Sum(nil))
		if !strings.EqualFold(expectedDigest, actualDigest) {
			cleanup()
			return "", errors.New("backup archive checksum mismatch")
		}
	} else {
		// Default whole-database records intentionally omit SHA256 for backward
		// record compatibility; log so operators see when an unhashed legacy
		// single-file backup is being replayed.
		logger.LegacyPrintf("service.backup", "[Backup] restoring single-file backup %s without recorded SHA256 digest", record.ID)
	}
	if err := archive.Close(); err != nil {
		_ = cleanupBackupFiles(path)
		return "", fmt.Errorf("close restore archive: %w", err)
	}
	return path, nil
}

func (s *BackupService) downloadBackupPartsWithDigest(ctx context.Context, objectStore BackupObjectStore, parts []BackupPart, expectedArchiveSHA256 string) (path string, err error) {
	if len(parts) == 0 {
		return "", errors.New("backup parts are empty")
	}
	ordered := append([]BackupPart(nil), parts...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Index < ordered[j].Index })
	for i, part := range ordered {
		if part.Index != i+1 || part.S3Key == "" || part.SizeBytes <= 0 {
			return "", fmt.Errorf("invalid backup part metadata at index %d", i+1)
		}
	}

	archive, err := os.CreateTemp("", "sub2api-restore-*.sql.gz")
	if err != nil {
		return "", fmt.Errorf("create restore archive: %w", err)
	}
	path = archive.Name()
	cleanup := func() {
		_ = archive.Close()
		_ = cleanupBackupFiles(path)
	}

	totalHash := sha256.New()
	for _, part := range ordered {
		body, downloadErr := objectStore.Download(ctx, part.S3Key)
		if downloadErr != nil {
			cleanup()
			return "", fmt.Errorf("download backup part %d: %w", part.Index, downloadErr)
		}
		hash := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(archive, hash, totalHash), io.LimitReader(body, part.SizeBytes+1))
		closeErr := body.Close()
		if copyErr != nil {
			cleanup()
			return "", fmt.Errorf("read backup part %d: %w", part.Index, copyErr)
		}
		if closeErr != nil {
			cleanup()
			return "", fmt.Errorf("close backup part %d: %w", part.Index, closeErr)
		}
		if written != part.SizeBytes {
			cleanup()
			return "", fmt.Errorf("backup part %d size mismatch: got %d, want %d", part.Index, written, part.SizeBytes)
		}
		expectedPartSHA := strings.TrimSpace(part.SHA256)
		if expectedPartSHA == "" {
			cleanup()
			return "", fmt.Errorf("backup part %d checksum is missing", part.Index)
		}
		if !strings.EqualFold(expectedPartSHA, hex.EncodeToString(hash.Sum(nil))) {
			cleanup()
			return "", fmt.Errorf("backup part %d checksum mismatch", part.Index)
		}
	}
	if expectedArchive := strings.TrimSpace(expectedArchiveSHA256); expectedArchive != "" {
		if !strings.EqualFold(expectedArchive, hex.EncodeToString(totalHash.Sum(nil))) {
			cleanup()
			return "", errors.New("backup archive checksum mismatch")
		}
	}
	if err := archive.Close(); err != nil {
		_ = cleanupBackupFiles(path)
		return "", fmt.Errorf("close restore archive: %w", err)
	}
	return path, nil
}

const defaultBackupMaxRestoreBytes int64 = 64 << 30

var errBackupDecompressLimitExceeded = errors.New("backup SQL exceeds maximum decompressed size")

type restoreDecompressLimitReader struct {
	r         io.Reader
	remaining int64
}

func (l *restoreDecompressLimitReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, errBackupDecompressLimitExceeded
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

func (s *BackupService) restoreArchive(ctx context.Context, archivePath string) error {
	archive, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open restore archive: %w", err)
	}
	defer func() { _ = archive.Close() }()

	gzReader, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer func() { _ = gzReader.Close() }()
	maxBytes := s.maxRestoreBytes
	if maxBytes <= 0 {
		maxBytes = defaultBackupMaxRestoreBytes
	}
	limited := &restoreDecompressLimitReader{r: gzReader, remaining: maxBytes}
	if err := s.dumper.Restore(ctx, limited); err != nil {
		return fmt.Errorf("pg restore: %w", err)
	}
	return nil
}

// ─── 备份记录管理 ───

func (s *BackupService) ListBackups(ctx context.Context) ([]BackupRecord, error) {
	records, err := s.loadRecords(ctx)
	if err != nil {
		return nil, err
	}
	// 倒序返回（最新在前）
	sort.Slice(records, func(i, j int) bool {
		return records[i].StartedAt > records[j].StartedAt
	})
	return records, nil
}

func (s *BackupService) GetBackupRecord(ctx context.Context, backupID string) (*BackupRecord, error) {
	records, err := s.loadRecords(ctx)
	if err != nil {
		return nil, err
	}
	for i := range records {
		if records[i].ID == backupID {
			return &records[i], nil
		}
	}
	return nil, ErrBackupNotFound
}

func (s *BackupService) DeleteBackup(ctx context.Context, backupID string) error {
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()

	records, err := s.loadRecordsLocked(ctx)
	if err != nil {
		return err
	}

	var found *BackupRecord
	var remaining []BackupRecord
	for i := range records {
		if records[i].ID == backupID {
			found = &records[i]
		} else {
			remaining = append(remaining, records[i])
		}
	}
	if found == nil {
		return ErrBackupNotFound
	}
	if found.Status == "running" {
		// 后台上传仍可能依赖 Parts 计划；删除对象会让随后完成的记录引用失效卷。
		return ErrBackupInProgress
	}

	// 从对象存储删除所有单文件或分卷对象。删除不完整时保留记录，便于重试。
	if err := s.deleteBackupObjects(ctx, found); err != nil {
		return err
	}

	return s.saveRecordsLocked(ctx, remaining)
}

// GetBackupDownloadURL 获取备份文件预签名下载 URL
func (s *BackupService) GetBackupDownloadURL(ctx context.Context, backupID string) (BackupDownloadResponse, error) {
	var download BackupDownloadResponse
	record, err := s.GetBackupRecord(ctx, backupID)
	if err != nil {
		return download, err
	}
	if record.Status != "completed" {
		return download, infraerrors.BadRequest("BACKUP_NOT_COMPLETED", "backup is not completed")
	}

	objectStore, err := s.getStoreForRecord(ctx, record)
	if err != nil {
		return download, err
	}

	if len(record.Parts) > 0 {
		parts := append([]BackupPart(nil), record.Parts...)
		sort.Slice(parts, func(i, j int) bool { return parts[i].Index < parts[j].Index })
		for i, part := range parts {
			if part.Index != i+1 || part.S3Key == "" || part.SizeBytes <= 0 {
				return download, fmt.Errorf("invalid backup part metadata at index %d", i+1)
			}
			url, presignErr := objectStore.PresignURL(ctx, part.S3Key, 1*time.Hour)
			if presignErr != nil {
				return download, fmt.Errorf("presign backup part %d: %w", part.Index, presignErr)
			}
			download.Parts = append(download.Parts, BackupDownloadPart{
				Index:     part.Index,
				SizeBytes: part.SizeBytes,
				URL:       url,
			})
		}
		return download, nil
	}
	if record.S3Key == "" {
		return download, errors.New("backup object key is empty")
	}
	url, err := objectStore.PresignURL(ctx, record.S3Key, 1*time.Hour)
	if err != nil {
		return download, fmt.Errorf("presign url: %w", err)
	}
	download.URL = url
	return download, nil
}

// ─── 内部方法 ───

func (s *BackupService) loadGitHubConfigRaw(ctx context.Context) (*BackupGitHubConfig, error) {
	raw, err := s.settingRepo.GetValue(ctx, settingKeyBackupGitHubConfig)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return nil, nil //nolint:nilnil // no config is a valid state
		}
		return nil, fmt.Errorf("load backup GitHub config: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil //nolint:nilnil // no config is a valid state
	}
	var cfg BackupGitHubConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, ErrBackupGitHubConfigCorrupt
	}
	return &cfg, nil
}

func (s *BackupService) loadGitHubConfig(ctx context.Context) (*BackupGitHubConfig, error) {
	cfg, err := s.loadGitHubConfigRaw(ctx)
	if err != nil || cfg == nil {
		return cfg, err
	}
	if cfg.Token != "" {
		decrypted, decErr := s.encryptor.Decrypt(cfg.Token)
		if decErr != nil {
			logger.LegacyPrintf("service.backup", "[Backup] GitHub Token 解密失败: %v", decErr)
			return nil, ErrBackupGitHubTokenCorrupt
		}
		cfg.Token = decrypted
	}
	return cfg, nil
}

func (s *BackupService) getOrCreateGitHubStore(ctx context.Context, cfg *BackupGitHubConfig) (BackupObjectStore, error) {
	if cfg == nil || !cfg.IsConfigured() {
		return nil, ErrBackupGitHubNotConfigured
	}
	owner, repo, err := parseGitHubRepository(cfg.Repository)
	if err != nil {
		return nil, err
	}
	apiBaseURL, err := validateGitHubAPIBaseURL(ctx, cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	validated := *cfg
	validated.Repository = owner + "/" + repo
	validated.APIBaseURL = apiBaseURL
	validated.Token = strings.TrimSpace(validated.Token)

	s.githubStoreMu.Lock()
	defer s.githubStoreMu.Unlock()

	if s.githubStore != nil && s.githubCfg != nil && githubConfigsMatch(s.githubCfg, &validated) {
		return s.githubStore, nil
	}

	storeCtx := ctx
	if ObjectStoreHTTPClientFromContext(storeCtx) == nil && adminOutboundHTTPClientFromContext(storeCtx) == nil {
		storeCtx = WithObjectStoreHTTPClient(storeCtx, newGitHubBackupHTTPClient(0))
	}
	factory := s.githubStoreFactory
	if factory == nil {
		factory = defaultGitHubBackupStoreFactory
	}
	store, err := factory(storeCtx, &validated)
	if err != nil {
		return nil, err
	}
	s.githubStore = store
	s.githubCfg = &validated
	return store, nil
}

func (s *BackupService) getGitHubStoreForRecord(ctx context.Context, record *BackupRecord) (BackupObjectStore, error) {
	ghCfg, err := s.loadGitHubConfig(ctx)
	if err != nil {
		return nil, err
	}
	if ghCfg == nil || !ghCfg.IsConfigured() {
		return nil, ErrBackupGitHubNotConfigured
	}
	recRepo, recOrigin := recordGitHubDestination(record)
	if recRepo != "" && !strings.EqualFold(strings.TrimSpace(ghCfg.Repository), recRepo) {
		return nil, fmt.Errorf("%w: record belongs to %s, current config targets %s", ErrBackupGitHubDestinationMismatch, recRepo, ghCfg.Repository)
	}
	if recOrigin != "" && githubURLOrigin(ghCfg.APIBaseURL) != recOrigin {
		return nil, fmt.Errorf("%w: record belongs to %s, current config targets %s", ErrBackupGitHubDestinationMismatch, recOrigin, githubURLOrigin(ghCfg.APIBaseURL))
	}
	return s.getOrCreateGitHubStore(ctx, ghCfg)
}

func (s *BackupService) getStoreForRecord(ctx context.Context, record *BackupRecord) (BackupObjectStore, error) {
	if recordStorageProvider(record) == BackupStorageProviderGitHub {
		return s.getGitHubStoreForRecord(ctx, record)
	}
	s3Cfg, err := s.loadS3Config(ctx)
	if err != nil {
		return nil, err
	}
	return s.getOrCreateStore(ctx, s3Cfg)
}

// LoadS3Config loads and decrypts the persisted BackupS3Config (nil when unconfigured).
func (s *BackupService) LoadS3Config(ctx context.Context) (*BackupS3Config, error) {
	return s.loadS3Config(ctx)
}

func (s *BackupService) loadS3ConfigRaw(ctx context.Context) (*BackupS3Config, error) {
	raw, err := s.settingRepo.GetValue(ctx, settingKeyBackupS3Config)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return nil, nil //nolint:nilnil // no config is a valid state
		}
		return nil, fmt.Errorf("load backup S3 config: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil //nolint:nilnil // no config is a valid state
	}
	var cfg BackupS3Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, ErrBackupS3ConfigCorrupt
	}
	return &cfg, nil
}

func (s *BackupService) loadS3Config(ctx context.Context) (*BackupS3Config, error) {
	cfg, err := s.loadS3ConfigRaw(ctx)
	if err != nil || cfg == nil {
		return cfg, err
	}
	// 解密 SecretAccessKey；解密失败一律 fail-closed，严禁把密文当明文使用或再次加密。
	if cfg.SecretAccessKey != "" {
		if s.encryptor == nil {
			return nil, ErrBackupS3SecretCorrupt
		}
		decrypted, decErr := s.encryptor.Decrypt(cfg.SecretAccessKey)
		if decErr != nil {
			logger.LegacyPrintf("service.backup", "[Backup] S3 SecretAccessKey 解密失败: %v", decErr)
			return nil, ErrBackupS3SecretCorrupt
		}
		cfg.SecretAccessKey = decrypted
	}
	return cfg, nil
}

func s3ConfigsMatch(a, b *BackupS3Config) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.TrimRight(strings.TrimSpace(a.Endpoint), "/") == strings.TrimRight(strings.TrimSpace(b.Endpoint), "/") &&
		strings.TrimSpace(a.Region) == strings.TrimSpace(b.Region) &&
		strings.TrimSpace(a.Bucket) == strings.TrimSpace(b.Bucket) &&
		strings.TrimSpace(a.AccessKeyID) == strings.TrimSpace(b.AccessKeyID) &&
		strings.TrimSpace(a.SecretAccessKey) == strings.TrimSpace(b.SecretAccessKey) &&
		strings.TrimSpace(a.Prefix) == strings.TrimSpace(b.Prefix) &&
		a.ForcePathStyle == b.ForcePathStyle
}

func (s *BackupService) getOrCreateStore(ctx context.Context, cfg *BackupS3Config) (BackupObjectStore, error) {
	if cfg == nil {
		return nil, ErrBackupS3NotConfigured
	}

	validated := *cfg
	if endpoint := strings.TrimSpace(validated.Endpoint); endpoint != "" {
		normalized, err := validateAdminOutboundTarget(ctx, endpoint)
		if err != nil {
			return nil, err
		}
		validated.Endpoint = normalized
	} else {
		validated.Endpoint = ""
	}

	s.storeMu.Lock()
	defer s.storeMu.Unlock()

	if s.store != nil && s.s3Cfg != nil && s3ConfigsMatch(s.s3Cfg, &validated) {
		return s.store, nil
	}

	storeCtx := ctx
	if ObjectStoreHTTPClientFromContext(storeCtx) == nil {
		storeCtx = WithObjectStoreHTTPClient(storeCtx, newObjectStoreSafeHTTPClient())
	}

	store, err := s.storeFactory(storeCtx, &validated)
	if err != nil {
		return nil, err
	}
	s.store = store
	s.s3Cfg = &validated
	return store, nil
}

func (s *BackupService) buildS3Key(cfg *BackupS3Config, fileName string) string {
	prefix := strings.TrimRight(cfg.Prefix, "/")
	if prefix == "" {
		prefix = "backups"
	}
	return fmt.Sprintf("%s/%s/%s", prefix, time.Now().Format("2006/01/02"), fileName)
}

// loadRecords 加载备份记录，区分"无数据"和"数据损坏"
func (s *BackupService) loadRecords(ctx context.Context) ([]BackupRecord, error) {
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()
	return s.loadRecordsLocked(ctx)
}

// loadRecordsLocked 在已持有 recordsMu 锁的情况下加载记录
func (s *BackupService) loadRecordsLocked(ctx context.Context) ([]BackupRecord, error) {
	raw, err := s.settingRepo.GetValue(ctx, settingKeyBackupRecords)
	if err != nil || raw == "" {
		return nil, nil //nolint:nilnil // no records is a valid state
	}
	var records []BackupRecord
	if err := json.Unmarshal([]byte(raw), &records); err != nil {
		return nil, ErrBackupRecordsCorrupt
	}
	return records, nil
}

// saveRecordsLocked 在已持有 recordsMu 锁的情况下保存记录
func (s *BackupService) saveRecordsLocked(ctx context.Context, records []BackupRecord) error {
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	return s.settingRepo.Set(ctx, settingKeyBackupRecords, string(data))
}

// saveRecord 保存单条记录（带互斥锁保护）
func (s *BackupService) saveRecord(ctx context.Context, record *BackupRecord) error {
	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()

	records, _ := s.loadRecordsLocked(ctx)

	// 更新已有记录或追加
	found := false
	for i := range records {
		if records[i].ID == record.ID {
			records[i] = *record
			found = true
			break
		}
	}
	if !found {
		records = append(records, *record)
	}

	return s.saveRecordsLocked(ctx, s.trimRecordsLocked(records))
}

// trimRecordsLocked keeps the record list within maxBackupRecords. The oldest
// records go first and failed ones before completed ones: a failed record owns no
// object (its upload was rolled back), but a completed record is the only handle
// on an object in the bucket, so it is dropped only after that object is deleted.
// A completed record whose object cannot be deleted stays in the list, because an
// object nobody can see can never be cleaned up; the next save retries it. Running
// and pending records are never dropped. The caller holds recordsMu.
func (s *BackupService) trimRecordsLocked(records []BackupRecord) []BackupRecord {
	excess := len(records) - maxBackupRecords
	if excess <= 0 {
		return records
	}

	// By start time, not by position: cleanupOldBackups stores the list newest first.
	order := make([]int, len(records))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return records[order[a]].StartedAt < records[order[b]].StartedAt })

	ctx, cancel := context.WithTimeout(context.Background(), backupObjectCleanupTimeout)
	defer cancel()
	drop := make(map[int]bool, excess)
	for _, status := range []string{"failed", "completed"} {
		for _, i := range order {
			if excess == 0 {
				break
			}
			if records[i].Status != status {
				continue
			}
			if status == "completed" && !records[i].PreserveRemote {
				if err := s.deleteBackupObjects(ctx, &records[i]); err != nil {
					logger.LegacyPrintf("service.backup", "[Backup] 记录数已达上限，但备份 %s 的对象删除失败，保留记录待下次重试: %v", records[i].ID, err)
					continue
				}
			}
			drop[i] = true
			excess--
		}
	}
	if len(drop) == 0 {
		return records
	}
	kept := make([]BackupRecord, 0, len(records)-len(drop))
	for i := range records {
		if !drop[i] {
			kept = append(kept, records[i])
		}
	}
	return kept
}

func (s *BackupService) cleanupOldBackups(ctx context.Context, schedule *BackupScheduleConfig) error {
	if schedule == nil || schedule.DisableCleanup {
		return nil
	}

	s.recordsMu.Lock()
	defer s.recordsMu.Unlock()

	records, err := s.loadRecordsLocked(ctx)
	if err != nil {
		return err
	}

	// 按时间倒序
	sort.Slice(records, func(i, j int) bool {
		return records[i].StartedAt > records[j].StartedAt
	})

	var toDelete []BackupRecord
	var toKeep []BackupRecord

	for i, r := range records {
		if r.PreserveRemote {
			toKeep = append(toKeep, r)
			continue
		}
		shouldDelete := false

		// 按保留份数清理
		if schedule.RetainCount > 0 && i >= schedule.RetainCount {
			shouldDelete = true
		}

		// 按保留天数清理
		if schedule.RetainDays > 0 && r.StartedAt != "" {
			startedAt, err := time.Parse(time.RFC3339, r.StartedAt)
			if err == nil && time.Since(startedAt) > time.Duration(schedule.RetainDays)*24*time.Hour {
				shouldDelete = true
			}
		}

		if shouldDelete && r.Status == "completed" {
			toDelete = append(toDelete, r)
		} else {
			toKeep = append(toKeep, r)
		}
	}

	var cleanupErrs []error
	deletedCount := 0
	for _, r := range toDelete {
		if err := s.deleteBackupObjects(ctx, &r); err != nil {
			// 对象删除失败时保留记录，避免丢失后续重试所需的 key。
			toKeep = append(toKeep, r)
			cleanupErrs = append(cleanupErrs, fmt.Errorf("cleanup backup %s: %w", r.ID, err))
			continue
		}
		deletedCount++
	}

	if len(toDelete) > 0 {
		if err := s.saveRecordsLocked(ctx, toKeep); err != nil {
			cleanupErrs = append(cleanupErrs, fmt.Errorf("save backup records after cleanup: %w", err))
		}
		if deletedCount > 0 {
			logger.LegacyPrintf("service.backup", "[Backup] 自动清理了 %d 个过期备份", deletedCount)
		}
		return errors.Join(cleanupErrs...)
	}
	return nil
}

// backupObjectKeys 返回一条备份记录关联的全部对象 key。
// 新记录使用 Parts，旧记录使用 S3Key；两者同时存在时也全部返回，便于清理异常残留对象。
func backupObjectKeys(record *BackupRecord) []string {
	if record == nil {
		return nil
	}
	keys := make([]string, 0, len(record.Parts)+1)
	seen := make(map[string]struct{}, len(record.Parts)+1)
	appendKey := func(key string) {
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	appendKey(record.S3Key)
	parts := append([]BackupPart(nil), record.Parts...)
	sort.Slice(parts, func(i, j int) bool { return parts[i].Index < parts[j].Index })
	for _, part := range parts {
		appendKey(part.S3Key)
	}
	return keys
}

// deleteBackupObjects 尝试删除记录关联的所有对象，并聚合删除错误。
func (s *BackupService) deleteBackupObjects(ctx context.Context, record *BackupRecord) error {
	if len(backupObjectKeys(record)) == 0 {
		return nil
	}
	if recordStorageProvider(record) == BackupStorageProviderGitHub {
		objectStore, err := s.getGitHubStoreForRecord(ctx, record)
		if err != nil {
			return err
		}
		return deleteBackupObjectKeys(ctx, objectStore, record)
	}
	s3Cfg, err := s.loadS3Config(ctx)
	if err != nil {
		return err
	}
	if s3Cfg == nil || !s3Cfg.IsConfigured() {
		// 兼容没有配置对象存储的旧记录：记录仍可被删除。
		return nil
	}
	objectStore, err := s.getOrCreateStore(ctx, s3Cfg)
	if err != nil {
		return err
	}
	return deleteBackupObjectKeys(ctx, objectStore, record)
}

func deleteBackupObjectKeys(ctx context.Context, objectStore BackupObjectStore, record *BackupRecord) error {
	keys := backupObjectKeys(record)
	if len(keys) == 0 {
		return nil
	}
	var errs []error
	for _, key := range keys {
		if deleteErr := objectStore.Delete(ctx, key); deleteErr != nil {
			errs = append(errs, fmt.Errorf("delete backup object %q: %w", key, deleteErr))
		}
	}
	return errors.Join(errs...)
}
