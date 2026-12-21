package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/lib/pq"
)

// schemaMigrationsTableDDL 定义迁移记录表的 DDL。
// 该表用于跟踪已应用的迁移文件及其校验和。
// - filename: 迁移文件名，作为主键唯一标识每个迁移
// - checksum: 文件内容的 SHA256 哈希值，用于检测迁移文件是否被篡改
// - applied_at: 迁移应用时间戳
const schemaMigrationsTableDDL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	filename   TEXT PRIMARY KEY,
	checksum   TEXT NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
`

const atlasSchemaRevisionsTableDDL = `
CREATE TABLE IF NOT EXISTS atlas_schema_revisions (
	version TEXT PRIMARY KEY,
	description TEXT NOT NULL,
	type INTEGER NOT NULL,
	applied INTEGER NOT NULL DEFAULT 0,
	total INTEGER NOT NULL DEFAULT 0,
	executed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	execution_time BIGINT NOT NULL DEFAULT 0,
	error TEXT NULL,
	error_stmt TEXT NULL,
	hash TEXT NOT NULL DEFAULT '',
	partial_hashes TEXT[] NULL,
	operator_version TEXT NULL
);
`

// migrationsAdvisoryLockID 是用于序列化迁移操作的 PostgreSQL Advisory Lock ID。
// 在多实例部署场景下，该锁确保同一时间只有一个实例执行迁移。
// 任何稳定的 int64 值都可以，只要不与同一数据库中的其他锁冲突即可。
const migrationsAdvisoryLockID int64 = 694208311321144027
const migrationsLockRetryInterval = 500 * time.Millisecond
const nonTransactionalMigrationSuffix = "_notx.sql"
const paymentOrdersOutTradeNoUniqueMigration = "120_enforce_payment_orders_out_trade_no_unique_notx.sql"
const paymentOrdersOutTradeNoUniqueIndex = "paymentorder_out_trade_no_unique"
const schedulerOutboxPendingDedupKeyMigration = "153_scheduler_outbox_pending_dedup_key_index_notx.sql"
const schedulerOutboxPendingDedupKeyIndex = "idx_scheduler_outbox_pending_dedup_key"
const latestAPIKeyIPIndexMigration = "174_add_usage_logs_api_key_latest_ip_index_notx.sql"
const latestAPIKeyIPIndex = "idx_usage_logs_api_key_latest_ip"
const usageLogsUpstreamModelMismatchIndexMigration = "195_add_usage_log_upstream_model_mismatch_index_notx.sql"
const usageLogsUpstreamModelMismatchIndex = "idx_usage_logs_upstream_model_mismatch_created_at"
const usageLogsEffectiveModelIndexesMigration = "226_add_usage_log_effective_model_indexes_notx.sql"
const usageLogsEffectiveRequestedModelIndex = "idx_usage_logs_effective_requested_model_created"
const usageLogsEffectiveUpstreamModelIndex = "idx_usage_logs_effective_upstream_model_created"
const usageLogsGroupRollupCoveringIndexMigration = "236_usage_logs_group_rollup_covering_index_notx.sql"
const usageLogsGroupRollupCoveringIndexRepairMigration = "237_repair_usage_logs_group_rollup_covering_index_notx.sql"
const usageLogsGroupRollupCoveringIndex = "idx_usage_logs_rollup_created_group_cost"
const usageLogsUpstreamRequestIDIndexMigration = "233_add_usage_log_upstream_request_id_index_notx.sql"
const usageLogsUpstreamRequestIDIndex = "idx_usage_logs_upstream_request_id"
const usageLogsDashboardCoveringIndexesMigration = "317_usage_logs_dashboard_covering_indexes_notx.sql"
const usageLogsUserCreatedDimsIndex = "idx_usage_logs_user_created_dims"
const usageLogsAPIKeyCreatedStatsIndex = "idx_usage_logs_api_key_created_stats"
const opsErrorLogs5xxTimeSourceIndexMigration = "338_ops_error_logs_5xx_time_index_notx.sql"
const opsErrorLogs5xxTimeSourceIndex = "idx_ops_error_logs_5xx_time_source"
const usageLogsResponseIDsIndexesMigration = "348_usage_log_response_ids_indexes_notx.sql"
const usageLogsResponseRequestIDIndex = "idx_usage_logs_response_request_id"
const usageLogsClientRequestIDIndex = "idx_usage_logs_client_request_id"
const usageLogsResponseMsgIDIndex = "idx_usage_logs_response_msg_id"
const usageLogsResponseRequestIDTrgmIndex = "idx_usage_logs_response_request_id_trgm"
const usageLogsClientRequestIDTrgmIndex = "idx_usage_logs_client_request_id_trgm"
const usageLogsResponseMsgIDTrgmIndex = "idx_usage_logs_response_msg_id_trgm"
const billingSettlementsUserUnsettledIndexMigration = "354_billing_settlements_user_unsettled_index_notx.sql"
const billingSettlementsUserUnsettledIndex = "idx_billing_balance_settlements_user_unsettled"
const cmv2HistRollupGlobalBucketIndexMigration = "355_cmv2_hist_rollup_global_bucket_index_notx.sql"
const cmv2HistRollupGlobalBucketIndex = "idx_cmv2_hist_rollup_global_bucket"
const apiKeysTeamIDIndexMigration = "375_api_keys_team_id_index_notx.sql"
const apiKeysTeamIDIndex = "idx_api_keys_team_id"
const usageLogsTeamCreatedIndexMigration = "377_usage_logs_team_created_index_notx.sql"
const usageLogsTeamCreatedIndex = "idx_usage_logs_team_created"
const batchImageJobsTeamIDIndexMigration = "381_batch_image_jobs_team_id_index_notx.sql"
const batchImageJobsTeamIDIndex = "idx_batch_image_jobs_team_id"
const billingSettlementsTeamUnsettledIndexMigration = "382_billing_settlements_team_unsettled_index_notx.sql"
const billingSettlementsTeamUnsettledIndex = "idx_billing_balance_settlements_team_unsettled"
const groupsSubsiteIDIndexMigration = "390_groups_subsite_id_index_notx.sql"
const groupsSubsiteIDIndex = "idx_groups_subsite_id"
const accountsSubsiteIDIndexMigration = "392_accounts_subsite_id_index_notx.sql"
const accountsSubsiteIDIndex = "idx_accounts_subsite_id"
const channelsSubsiteIDIndexesMigration = "403_channels_subsite_id_indexes_notx.sql"
const channelsMainNameUniqueIndex = "idx_channels_main_name_unique"
const channelsSubsiteNameUniqueIndex = "idx_channels_subsite_name_unique"
const channelsSubsiteIDIndex = "idx_channels_subsite_id"
const usageLogsAccountCreatedIndexMigration = "433_usage_logs_account_created_index_notx.sql"
const usageLogsAccountCreatedIndex = "idx_usage_logs_account_created_at"
const cmv2HistRollupUserBucketSlimIndexMigration = "471_cmv2_hist_rollup_user_bucket_slim_index_notx.sql"
const cmv2HistRollupUserBucketSlimIndex = "idx_cmv2_hist_rollup_user_bucket_slim"
const cmv2HistRollupGlobalBucketCoveringIndexMigration = "473_cmv2_hist_rollup_global_bucket_covering_index_notx.sql"
const billingSettlementsUserUnsettledV2IndexMigration = "475_billing_settlements_user_unsettled_v2_index_notx.sql"
const billingSettlementsUserUnsettledV2Index = "idx_billing_balance_settlements_user_unsettled_v2"
const mediaBillingJobsRecoveryIndexMigration = "477_media_billing_jobs_recovery_index_notx.sql"
const mediaBillingJobsRecoveryIndex = "idx_media_billing_jobs_recovery_available_at"
const opsErrorLogsUserSubsiteTimeIndexMigration = "479_ops_error_logs_user_subsite_time_index_notx.sql"
const opsErrorLogsUserSubsiteTimeIndex = "idx_ops_error_logs_user_subsite_time"
const scheduledTestPlansSubsiteIndexesMigration = "481_scheduled_test_plans_subsite_indexes_notx.sql"
const scheduledTestPlansSubsiteEnabledNextRunIndex = "idx_stp_subsite_enabled_next_run"
const scheduledTestPlansSubsiteAccountQualityUniqueIndex = "uq_stp_subsite_account_quality"
const proxiesSubsiteIDIndexMigration = "483_proxies_subsite_id_index_notx.sql"
const proxiesSubsiteActiveIndex = "idx_proxies_subsite_active"
const supportTicketsUserDayIndexMigration = "489_support_tickets_user_day_index_notx.sql"
const supportTicketsUserDayIndex = "idx_support_tickets_user_creation_day"
const usageDashboardHourlyUsersUserIDIndexMigration = "495_usage_dashboard_hourly_users_user_id_index_notx.sql"
const usageDashboardHourlyUsersUserIDIndex = "idx_usage_dashboard_hourly_users_user_id"
const ualWalletTargetIndexMigration = "505_ual_wallet_target_index_notx.sql"
const ualAffiliateFrozenThawIndex = "idx_ual_affiliate_frozen_thaw"
const sclAffiliateFrozenIndexMigration = "506_scl_affiliate_frozen_index_notx.sql"
const sclSubsiteAffiliateFrozenIndex = "idx_scl_subsite_affiliate_frozen"
const swrAffiliateIndexesMigration = "507_swr_affiliate_indexes_notx.sql"
const swrAffiliateIdempotencyIndex = "idx_swr_affiliate_idempotency"
const swrOwnerSourceCreatedIndex = "idx_swr_owner_source_created"
const swrSourceStatusCreatedIndex = "idx_swr_source_status_created"
const usageBillingDedupArchiveCreatedAtBRINIndexMigration = "509_usage_billing_dedup_archive_created_at_brin_notx.sql"
const usageBillingDedupArchiveCreatedAtBRINIndex = "idx_usage_billing_dedup_archive_created_at_brin"

type migrationChecksumCompatibilityRule struct {
	fileChecksum       string
	acceptedDBChecksum map[string]struct{}
	acceptedChecksums  map[string]struct{}
}

// migrationChecksumCompatibilityRules 仅用于兼容历史上误修改过的迁移文件 checksum。
// 规则必须同时匹配「迁移名 + 数据库 checksum + 当前文件 checksum」且两者都落在该迁移的已知版本集合内才会放行，
// 避免放宽全局校验，也允许将误改的历史 migration 回滚为已发布版本而不要求人工修 checksum。
var migrationChecksumCompatibilityRules = map[string]migrationChecksumCompatibilityRule{
	"054_drop_legacy_cache_columns.sql":                       newMigrationChecksumCompatibilityRule("82de761156e03876653e7a6a4eee883cd927847036f779b0b9f34c42a8af7a7d", "182c193f3359946cf094090cd9e57d5c3fd9abaffbc1e8fc378646b8a6fa12b4"),
	"061_add_usage_log_request_type.sql":                      newMigrationChecksumCompatibilityRule("66207e7aa5dd0429c2e2c0fabdaf79783ff157fa0af2e81adff2ee03790ec65c", "08a248652cbab7cfde147fc6ef8cda464f2477674e20b718312faa252e0481c0", "222b4a09c797c22e5922b6b172327c824f5463aaa8760e4f621bc5c22e2be0f3"),
	"109_auth_identity_compat_backfill.sql":                   newMigrationChecksumCompatibilityRule("0580b4602d85435edf9aca1633db580bb3932f26517f75134106f80275ec2ace", "551e498aa5616d2d91096e9d72cf9fb36e418ee22eacc557f8811cadbc9e20ee"),
	"110_pending_auth_and_provider_default_grants.sql":        newMigrationChecksumCompatibilityRule("32cf87ee787b1bb36b5c691367c96eee37518fa3eed6f3322cf68795e3745279", "e3d1f433be2b564cfbdc549adf98fce13c5c7b363ebc20fd05b765d0563b0925"),
	"112_add_payment_order_provider_key_snapshot.sql":         newMigrationChecksumCompatibilityRule("b75f8f56d39455682787696a3d92ad25b055444ca328fb7fca9a460a15d68d99", "ffd3e8a2c9295fa9cbefefd629a78268877e5b51bc970a82d9b3f46ec4ebd15e"),
	"115_auth_identity_legacy_external_backfill.sql":          newMigrationChecksumCompatibilityRule("022aadd97bb53e755f0cf7a3a957e0cb1a1353b0c39ec4de3234acd2871fd04f", "4cf39e508be9fd1a5aa41610cbbebeb80385c9adda45bf78a706de9db4f1385f"),
	"116_auth_identity_legacy_external_safety_reports.sql":    newMigrationChecksumCompatibilityRule("07edb09fa8d04ffb172b0621e3c22f4d1757d20a24ae267b3b36b087ab72d488", "f7757bd929ac67ffb08ce69fa4cf20fad39dbff9d5a5085fb2adabb7607e5877"),
	"118_wechat_dual_mode_and_auth_source_defaults.sql":       newMigrationChecksumCompatibilityRule("b54194d7a3e4fbf710e0a3590d22a2fe7966804c487052a356e0b55f53ef96b0", "e0cdf835d6c688d64100f483d31bc02ac9ebad414bf1837af239a84bf75b8227", "a38243ca0a72c3a01c0a92b7986423054d6133c0399441f853b99802852720fb"),
	"119_enforce_payment_orders_out_trade_no_unique.sql":      newMigrationChecksumCompatibilityRule("0bbe809ae48a9d811dabda1ba1c74955bd71c4a9cc610f9128816818dfa6c11e", "ebd2c67cce0116393fb4f1b5d5116a67c6aceb73820dfb5133d1ff6f36d72d34"),
	"120_enforce_payment_orders_out_trade_no_unique_notx.sql": newMigrationChecksumCompatibilityRule("34aadc0db59a4e390f92a12b73bd74642d9724f33124f73638ae00089ea5e074", "e77921f79d539bc24575cb9c16cbe566d2b23ce816190343d0a7568f6a3fcf61", "707431450603e70a43ce9fbd61e0c12fa67da4875158ccefabacea069587ab22", "04b082b5a239c525154fe9185d324ee2b05ff90da9297e10dba19f9be79aa59a"),
	"123_fix_legacy_auth_source_grant_on_signup_defaults.sql": newMigrationChecksumCompatibilityRule("2ce43c2cd89e9f9e1febd34a407ed9e84d177386c5544b6f02c1f58a21129f57", "6cd33422f215dcd1f486ab6f35c0ea5805d9ca69bb25906d94bc649156657145"),
	"159_batch_image_foundation.sql":                          newMigrationChecksumCompatibilityRule("d902b70982025ec519749faf058aab7631e82c3f48167b9a4ae4db718eb72cce", "82da85b5d98e67a0507647b873a40373e84538e4adafdeed6767c0ac8b6570b2"),
	"161_batch_image_pricing_snapshot.sql":                    newMigrationChecksumCompatibilityRule("4012af3e43636cb6af22e0176d59d1fcc70615c0f310194329461ae462c4fbd6", "96d915c9b7a6941ae99039e0ff3f1a61481eb9bddd933d11c6fadb2274554e87"),
	// 195 originally seeded mode=v2; flipped to v1 (safe default / opt-in v2). Existing DBs
	// that already applied the v2 seed keep their row and the historical checksum.
	"195_channel_monitor_mode.sql": newMigrationChecksumCompatibilityRule("13f3792f3e3e53ee96e26415c884cf8062c77172824b54fcc9a8c0c2b1f185ec", "4c74fe33ef2274cc72e1bb49671e651274532c034b29f5b2982c2a4c88d101a6"),
	// 220 originally cleared video prices for all non-grok platforms (including composite);
	// composite is now preserved because it may route to Grok accounts.
	"220_clear_non_grok_video_generation_config.sql": newMigrationChecksumCompatibilityRule("85e320b9ec64f2d3fcd8cf705b2b4e76a7b49f7a57140c14bff97f32691c818b", "3da48c8fdffe6390325f43d08b8e353e0a365df43d44a78dbbe655d0deb18402"),
	"219_group_search_price_per_1k.sql":              newMigrationChecksumCompatibilityRule("e86786ebcc3b14206fd2d321380a4e50e80cdadbfcf4962c639255e6a14008db", "df6ffd71b97e30ec2c8fe7b95e15783042dea58c553e32701ee7c42a5619af80"),
	"218_group_audio_voice_pricing.sql":              newMigrationChecksumCompatibilityRule("40ee9f3a2af0e0a5e99dabc878fd0fe98be1011f26bcfcefcac7197f7081f0e7", "c2a5e5b4ffd6968ad1c10593289fbc11192cdea19fec3ed9bce3a84eff9a8351"),
	// 242 was applied from the live 0.1.286 binary, then the git file was
	// rewritten. Accept the already-applied checksum so newer binaries can start.
	"242_ops_error_logs_client_errors_time_index_notx.sql": newMigrationChecksumCompatibilityRule("50bb0d4e2c67de882e6b2817110025e5bccd9c9699f00166265e584b11b82b8e", "71055c38b036d9a6e7de26fd6eb463969ead3d8cf3e159be17258e6b9cf5dad0"),
}

// These files shipped under their previous names before e73536827 renumbered
// them without changing their SQL. Only that exact content may reuse history.
type renamedMigration struct {
	previousName string
	fileChecksum string
	checksum     string
}

var renamedMigrations = map[string]renamedMigration{
	"324_user_debt.sql": {
		previousName: "323_user_debt.sql",
		checksum:     "bb2d856401ce96be65bd7e98051e5d5d50e7b09cca2058b2d236a32afb311235",
		fileChecksum: "0170c304bb4b2a3845a183c0e6339da8dc30d2899b13d6fd1cf7de3e088199d2",
	},
	"325_crypto_signer_audit_actor.sql": {
		previousName: "323_crypto_signer_audit_actor.sql",
		checksum:     "2676ba9f5647644f4888dbf7d34c9124cd9a972077544014898995268b3db326",
		fileChecksum: "74d96335e1360f846ecd758b51223e770fe74dd3b65aeae308fce1022a5537ad",
	},
	// 337 已随 #564 发版并在现网执行过。随后发现它不处理「本来就叫
	// gateway_5xx」的标准名存量规则（网关告警会静默），修法、种子改名与
	// 会话级超时统一放进 339_ops_error_5xx_rule_reconcile.sql，337 本身只改名
	// 不改内容：内容未变，已执行过 337 的库按历史名字核对 checksum 后直接跳过。
	// 之后 339（新文件名）自动补跑，两边都执行也不会重复处置同一批规则。
	"337_ops_error_5xx_split_v2.sql": {
		previousName: "337_ops_error_5xx_split.sql",
		checksum:     "41921cc53bf2184206a6aaedf20e2d8a7ae64b3eafcef75d1ff1a609d1bfa090",
		fileChecksum: "1391ceeae4f3a7a26754b1ae6d7ea037e65fba7484e83c89c57c8b793727a7cb",
	},
}

func (r renamedMigration) checkHistory(name, recordedChecksum string) error {
	if recordedChecksum != r.checksum {
		return fmt.Errorf("migration %s checksum mismatch for previous name %s (db=%s expected=%s)",
			name, r.previousName, recordedChecksum, r.checksum)
	}
	return nil
}

// readMigrationSQL preserves the journal's TrimSpace checksum convention.
// A known rename must still match its original SQL, even if the new file
// was accidentally left empty or the database has no record yet.
func readMigrationSQL(fsys fs.FS, name string) (content, checksum string, err error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return "", "", fmt.Errorf("read migration %s: %w", name, err)
	}
	content = strings.TrimSpace(string(data))
	sum := sha256.Sum256([]byte(content))
	checksum = hex.EncodeToString(sum[:])
	if rename, known := renamedMigrations[name]; known {
		fileSum := sha256.Sum256(data)
		fileChecksum := hex.EncodeToString(fileSum[:])
		if fileChecksum != rename.fileChecksum {
			return "", "", fmt.Errorf("migration %s checksum mismatch for renamed file (file=%s expected=%s)", name, fileChecksum, rename.fileChecksum)
		}
	}
	return content, checksum, nil
}

// ApplyMigrations 将嵌入的 SQL 迁移文件应用到指定的数据库。
//
// 该函数可以在每次应用启动时安全调用：
// - 已应用的迁移会被自动跳过（通过校验 filename 判断）
// - 如果迁移文件内容被修改（checksum 不匹配），会返回错误
// - 使用 PostgreSQL Advisory Lock 确保多实例并发安全
//
// 参数：
//   - ctx: 上下文，用于超时控制和取消
//   - db: 数据库连接
//
// 返回：
//   - error: 迁移过程中的任何错误
func ApplyMigrations(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil sql db")
	}
	return applyMigrationsFS(ctx, db, migrations.FS)
}

// CheckMigrations performs a read-only comparison between the embedded
// migration set and schema_migrations. Extra historical rows are allowed, but
// every embedded non-empty migration must have a compatible record under its
// current name or a verified previous name.
func CheckMigrations(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil sql db")
	}
	return checkMigrationsFS(ctx, db, migrations.FS)
}

func checkMigrationsFS(ctx context.Context, db *sql.DB, fsys fs.FS) error {
	if db == nil {
		return errors.New("nil sql db")
	}

	rows, err := db.QueryContext(ctx, "SELECT filename, checksum FROM schema_migrations")
	if err != nil {
		return fmt.Errorf("read schema_migrations (run migrations before starting in validate mode): %w", err)
	}
	defer func() { _ = rows.Close() }()

	applied := make(map[string]string)
	for rows.Next() {
		var name, checksum string
		if err := rows.Scan(&name, &checksum); err != nil {
			return fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[name] = checksum
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate schema_migrations: %w", err)
	}

	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	sort.Strings(files)

	var pending []string
	for _, name := range files {
		content, fileChecksum, err := readMigrationSQL(fsys, name)
		if err != nil {
			return err
		}
		if content == "" {
			continue
		}
		dbChecksum, ok := applied[name]
		if !ok {
			if rename, known := renamedMigrations[name]; known {
				if previous, found := applied[rename.previousName]; found {
					if err := rename.checkHistory(name, previous); err != nil {
						return err
					}
					continue
				}
			}
			pending = append(pending, name)
			continue
		}
		if dbChecksum != fileChecksum && !isMigrationChecksumCompatible(name, dbChecksum, fileChecksum) {
			return fmt.Errorf("migration %s checksum mismatch (db=%s file=%s)", name, dbChecksum, fileChecksum)
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("database has %d pending migration(s): %s", len(pending), strings.Join(pending, ", "))
	}

	return nil
}

// applyMigrationsFS 是迁移执行的核心实现。
// 它从指定的文件系统读取 SQL 迁移文件并按顺序应用。
//
// 迁移执行流程：
//  1. 获取 PostgreSQL Advisory Lock，防止多实例并发迁移
//  2. 确保 schema_migrations 表存在
//  3. 按文件名排序读取所有 .sql 文件
//  4. 对于每个迁移文件：
//     - 计算文件内容的 SHA256 校验和
//     - 检查该迁移是否已应用（通过 filename 查询）
//     - 如果已应用，验证校验和是否匹配
//     - 如果未应用，在事务中执行迁移并记录
//  5. 释放 Advisory Lock
//
// 参数：
//   - ctx: 上下文
//   - db: 数据库连接
//   - fsys: 包含迁移文件的文件系统（通常是 embed.FS）
func applyMigrationsFS(ctx context.Context, db *sql.DB, fsys fs.FS) error {
	if db == nil {
		return errors.New("nil sql db")
	}

	// 获取分布式锁，确保多实例部署时只有一个实例执行迁移。
	// 这是 PostgreSQL 特有的 Advisory Lock 机制。
	lockConn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire migrations lock connection: %w", err)
	}
	defer func() { _ = lockConn.Close() }()
	if err := pgAdvisoryLock(ctx, lockConn); err != nil {
		return err
	}
	defer func() {
		// 无论迁移是否成功，都要释放锁。
		// 独立超时确保原 ctx 取消后仍会尝试释放，但数据库链路异常不会
		// 无限阻塞进程退出。
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = pgAdvisoryUnlock(unlockCtx, lockConn)
	}()

	// 创建迁移记录表（如果不存在）。
	// 该表记录所有已应用的迁移及其校验和。
	if _, err := lockConn.ExecContext(ctx, schemaMigrationsTableDDL); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	// 自动对齐 Atlas 基线（如果检测到 legacy schema_migrations 且缺失 atlas_schema_revisions）。
	if err := ensureAtlasBaselineAligned(ctx, lockConn, fsys); err != nil {
		return err
	}

	// 获取所有 .sql 迁移文件并按文件名排序。
	// 命名规范：使用零填充数字前缀（如 001_init.sql, 002_add_users.sql）。
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	sort.Strings(files) // 确保按文件名顺序执行迁移

	for _, name := range files {
		content, checksum, err := readMigrationSQL(fsys, name)
		if err != nil {
			return err
		}
		if content == "" {
			continue // 跳过空文件
		}

		// 检查该迁移是否已经应用
		var existing string
		rowErr := lockConn.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE filename = $1", name).Scan(&existing)
		if rowErr == nil {
			// 迁移已应用，验证校验和是否匹配
			if existing != checksum {
				// 兼容特定历史误改场景（仅白名单规则），其余仍保持严格不可变约束。
				if isMigrationChecksumCompatible(name, existing, checksum) {
					continue
				}
				// 校验和不匹配意味着迁移文件在应用后被修改，这是危险的。
				// 正确的做法是创建新的迁移文件来进行变更。
				return fmt.Errorf(
					"migration %s checksum mismatch (db=%s file=%s)\n"+
						"This means the migration file was modified after being applied to the database.\n"+
						"Solutions:\n"+
						"  1. Revert to original: git log --oneline -- migrations/%s && git checkout <commit> -- migrations/%s\n"+
						"  2. For new changes, create a new migration file instead of modifying existing ones\n"+
						"Note: Modifying applied migrations breaks the immutability principle and can cause inconsistencies across environments",
					name, existing, checksum, name, name,
				)
			}
			continue // 迁移已应用且校验和匹配，跳过
		}
		if !errors.Is(rowErr, sql.ErrNoRows) {
			return fmt.Errorf("check migration %s: %w", name, rowErr)
		}
		if rename, known := renamedMigrations[name]; known {
			err := lockConn.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE filename = $1", rename.previousName).Scan(&existing)
			switch {
			case err == nil:
				if err := rename.checkHistory(name, existing); err != nil {
					return err
				}
				continue // Keep the verified history as-is and do not execute the SQL again.
			case !errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("check previous migration %s for %s: %w", rename.previousName, name, err)
			}
		}

		nonTx, err := validateMigrationExecutionMode(name, content)
		if err != nil {
			return fmt.Errorf("validate migration %s: %w", name, err)
		}

		if nonTx {
			if err := applyNonTransactionalMigration(ctx, lockConn, name, content); err != nil {
				return err
			}
			if _, err := lockConn.ExecContext(ctx, "INSERT INTO schema_migrations (filename, checksum) VALUES ($1, $2)", name, checksum); err != nil {
				return fmt.Errorf("record migration %s (non-tx): %w", name, err)
			}
			continue
		}

		// 默认迁移在事务中执行，确保原子性：要么完全成功，要么完全回滚。
		tx, err := lockConn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", name, err)
		}

		// 执行迁移 SQL
		if _, err := tx.ExecContext(ctx, content); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", name, err)
		}

		// 记录迁移已完成，保存文件名和校验和
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (filename, checksum) VALUES ($1, $2)", name, checksum); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %s: %w", name, err)
		}

		// 提交事务
		if err := tx.Commit(); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("commit migration %s: %w", name, err)
		}
	}

	return nil
}

func applyNonTransactionalMigration(ctx context.Context, lockConn *sql.Conn, name, content string) (err error) {
	// Large concurrent builds (including invalid-index cleanup) must not inherit
	// the application's short query/lock timeouts. Keep this on the lock session.
	defer func() {
		resetCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var resetErr error
		for _, setting := range []string{"statement_timeout", "lock_timeout"} {
			if _, reset := lockConn.ExecContext(resetCtx, "RESET "+setting); reset != nil {
				resetErr = errors.Join(resetErr, fmt.Errorf("reset %s after migration %s: %w", setting, name, reset))
			}
		}
		if resetErr != nil {
			err = errors.Join(err, resetErr)
			// A session whose settings could not be restored must not reenter the
			// application pool. ErrBadConn closes it, also releasing its advisory lock.
			_ = lockConn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	for _, setting := range []string{"statement_timeout", "lock_timeout"} {
		if _, err := lockConn.ExecContext(ctx, "SET "+setting+" = 0"); err != nil {
			return fmt.Errorf("set %s for migration %s: %w", setting, name, err)
		}
	}
	if err := prepareNonTransactionalMigration(ctx, lockConn, name); err != nil {
		return fmt.Errorf("prepare migration %s: %w", name, err)
	}
	if name == usageLogsAccountCreatedIndexMigration {
		partitioned, partErr := isTablePartitioned(ctx, lockConn, "usage_logs")
		if partErr != nil {
			return fmt.Errorf("check partitioned layout for migration %s: %w", name, partErr)
		}
		if partitioned {
			if err := applyPartitionedUsageLogsAccountCreatedIndex(ctx, lockConn); err != nil {
				return fmt.Errorf("apply partitioned migration %s: %w", name, err)
			}
			return nil
		}
	}

	// Execute separately: multiple CONCURRENTLY statements in one Exec would
	// share an implicit transaction and PostgreSQL would reject them.
	for i, stmt := range splitSQLStatements(content) {
		trimmed := strings.TrimSpace(stmt)
		if stripSQLLineComment(trimmed) == "" {
			continue
		}
		if _, err := lockConn.ExecContext(ctx, trimmed); err != nil {
			return fmt.Errorf("apply migration %s (non-tx statement %d): %w", name, i+1, err)
		}
	}
	return nil
}

type migrationConnection interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

func prepareNonTransactionalMigration(ctx context.Context, db migrationConnection, name string) error {
	switch name {
	case paymentOrdersOutTradeNoUniqueMigration:
		return preparePaymentOrdersOutTradeNoUniqueMigration(ctx, db)
	case schedulerOutboxPendingDedupKeyMigration:
		return dropInvalidIndexIfPresent(ctx, db, schedulerOutboxPendingDedupKeyIndex)
	case latestAPIKeyIPIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, latestAPIKeyIPIndex)
	case usageLogsUpstreamModelMismatchIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, usageLogsUpstreamModelMismatchIndex)
	case usageLogsEffectiveModelIndexesMigration:
		for _, indexName := range []string{usageLogsEffectiveRequestedModelIndex, usageLogsEffectiveUpstreamModelIndex} {
			if err := dropInvalidIndexIfPresent(ctx, db, indexName); err != nil {
				return err
			}
		}
		return nil
	case usageLogsGroupRollupCoveringIndexMigration, usageLogsGroupRollupCoveringIndexRepairMigration:
		return dropInvalidIndexIfPresent(ctx, db, usageLogsGroupRollupCoveringIndex)
	case usageLogsUpstreamRequestIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, usageLogsUpstreamRequestIDIndex)
	case usageLogsDashboardCoveringIndexesMigration:
		for _, indexName := range []string{usageLogsUserCreatedDimsIndex, usageLogsAPIKeyCreatedStatsIndex} {
			if err := dropInvalidIndexIfPresent(ctx, db, indexName); err != nil {
				return err
			}
		}
		return nil
	case opsErrorLogs5xxTimeSourceIndexMigration:
		// CONCURRENTLY 建索引中断会留下 invalid index，重跑前先清掉，
		// 否则 IF NOT EXISTS 会跳过、索引永远不可用。
		return dropInvalidIndexIfPresent(ctx, db, opsErrorLogs5xxTimeSourceIndex)
	case usageLogsResponseIDsIndexesMigration:
		for _, indexName := range []string{
			usageLogsResponseRequestIDIndex,
			usageLogsClientRequestIDIndex,
			usageLogsResponseMsgIDIndex,
			usageLogsResponseRequestIDTrgmIndex,
			usageLogsClientRequestIDTrgmIndex,
			usageLogsResponseMsgIDTrgmIndex,
		} {
			if err := dropInvalidIndexIfPresent(ctx, db, indexName); err != nil {
				return err
			}
		}
		return nil
	case billingSettlementsUserUnsettledIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, billingSettlementsUserUnsettledIndex)
	case cmv2HistRollupGlobalBucketIndexMigration, cmv2HistRollupGlobalBucketCoveringIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, cmv2HistRollupGlobalBucketIndex)
	case apiKeysTeamIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, apiKeysTeamIDIndex)
	case usageLogsTeamCreatedIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, usageLogsTeamCreatedIndex)
	case batchImageJobsTeamIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, batchImageJobsTeamIDIndex)
	case billingSettlementsTeamUnsettledIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, billingSettlementsTeamUnsettledIndex)
	case groupsSubsiteIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, groupsSubsiteIDIndex)
	case accountsSubsiteIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, accountsSubsiteIDIndex)
	case channelsSubsiteIDIndexesMigration:
		for _, indexName := range []string{
			channelsMainNameUniqueIndex,
			channelsSubsiteNameUniqueIndex,
			channelsSubsiteIDIndex,
		} {
			if err := dropInvalidIndexIfPresent(ctx, db, indexName); err != nil {
				return err
			}
		}
		return nil
	case usageLogsAccountCreatedIndexMigration:
		partitioned, err := isTablePartitioned(ctx, db, "usage_logs")
		if err != nil {
			return err
		}
		if partitioned {
			// A partially attached partitioned parent index (relkind = 'I') has
			// indisvalid = false and cannot be dropped with DROP INDEX CONCURRENTLY;
			// applyPartitionedUsageLogsAccountCreatedIndex repairs per-partition
			// invalid child indexes instead.
			return nil
		}
		return dropInvalidIndexIfPresent(ctx, db, usageLogsAccountCreatedIndex)
	case cmv2HistRollupUserBucketSlimIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, cmv2HistRollupUserBucketSlimIndex)
	case billingSettlementsUserUnsettledV2IndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, billingSettlementsUserUnsettledV2Index)
	case mediaBillingJobsRecoveryIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, mediaBillingJobsRecoveryIndex)
	case opsErrorLogsUserSubsiteTimeIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, opsErrorLogsUserSubsiteTimeIndex)
	case scheduledTestPlansSubsiteIndexesMigration:
		for _, indexName := range []string{
			scheduledTestPlansSubsiteEnabledNextRunIndex,
			scheduledTestPlansSubsiteAccountQualityUniqueIndex,
		} {
			if err := dropInvalidIndexIfPresent(ctx, db, indexName); err != nil {
				return err
			}
		}
		return nil
	case proxiesSubsiteIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, proxiesSubsiteActiveIndex)
	case supportTicketsUserDayIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, supportTicketsUserDayIndex)
	case usageDashboardHourlyUsersUserIDIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, usageDashboardHourlyUsersUserIDIndex)
	case ualWalletTargetIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, ualAffiliateFrozenThawIndex)
	case sclAffiliateFrozenIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, sclSubsiteAffiliateFrozenIndex)
	case swrAffiliateIndexesMigration:
		for _, indexName := range []string{
			swrAffiliateIdempotencyIndex,
			swrOwnerSourceCreatedIndex,
			swrSourceStatusCreatedIndex,
		} {
			if err := dropInvalidIndexIfPresent(ctx, db, indexName); err != nil {
				return err
			}
		}
		return nil
	case usageBillingDedupArchiveCreatedAtBRINIndexMigration:
		return dropInvalidIndexIfPresent(ctx, db, usageBillingDedupArchiveCreatedAtBRINIndex)
	default:
		return nil
	}
}

func isTablePartitioned(ctx context.Context, db migrationConnection, tableName string) (bool, error) {
	var partitioned bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_partitioned_table pt
			JOIN pg_class c ON c.oid = pt.partrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema()
			  AND c.relname = $1
		)
	`, tableName).Scan(&partitioned)
	return partitioned, err
}

// applyPartitionedUsageLogsAccountCreatedIndex builds idx_usage_logs_account_created_at
// safely on a partitioned usage_logs table without running CONCURRENTLY on the
// partitioned parent:
//  1. When usage_logs has zero leaf partitions, drop any stale invalid parent
//     index and create a valid parent index directly (metadata-only, instant)
//     so future partitions created by createUsageLogsPartition inherit it.
//  2. When leaf partitions exist and any lack an attached valid child index,
//     create an ON ONLY parent index, then for each unattached partition drop
//     any leftover invalid child index, build CONCURRENTLY on that partition,
//     and ATTACH PARTITION to the parent index (PostgreSQL flips the parent
//     index valid once every partition is attached, and future partitions
//     created via CREATE TABLE ... PARTITION OF inherit it automatically).
func applyPartitionedUsageLogsAccountCreatedIndex(ctx context.Context, db migrationConnection) error {
	rows, err := db.QueryContext(ctx, `
		SELECT
			c.relname,
			EXISTS (
				SELECT 1
				FROM pg_index pi
				JOIN pg_inherits ii ON ii.inhrelid = pi.indexrelid
				JOIN pg_class parent_idx ON parent_idx.oid = ii.inhparent
				JOIN pg_namespace parent_ns ON parent_ns.oid = parent_idx.relnamespace
				WHERE pi.indrelid = c.oid
				  AND pi.indisvalid
				  AND parent_ns.nspname = current_schema()
				  AND parent_idx.relname = $1
			) AS has_attached_index
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_class p ON p.oid = i.inhparent
		JOIN pg_namespace pn ON pn.oid = p.relnamespace
		WHERE pn.nspname = current_schema()
		  AND p.relname = 'usage_logs'
		  AND n.nspname = current_schema()
		  AND c.relkind = 'r'
		ORDER BY c.relname ASC
	`, usageLogsAccountCreatedIndex)
	if err != nil {
		return fmt.Errorf("list usage_logs partitions: %w", err)
	}
	var (
		totalPartitions   int
		missingPartitions []string
	)
	for rows.Next() {
		var (
			partName         string
			hasAttachedIndex bool
		)
		if scanErr := rows.Scan(&partName, &hasAttachedIndex); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan usage_logs partition: %w", scanErr)
		}
		totalPartitions++
		if !hasAttachedIndex {
			missingPartitions = append(missingPartitions, partName)
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate usage_logs partitions: %w", rowsErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return fmt.Errorf("close usage_logs partitions: %w", closeErr)
	}

	if totalPartitions == 0 {
		// On a partitioned table with 0 partitions, ON ONLY would leave the parent
		// index indisvalid=false permanently. Repair any stale invalid parent index
		// and create a valid metadata-only parent index directly.
		invalid, invErr := indexIsInvalid(ctx, db, usageLogsAccountCreatedIndex)
		if invErr != nil {
			return fmt.Errorf("check invalid parent index %s: %w", usageLogsAccountCreatedIndex, invErr)
		}
		if invalid {
			if _, err := db.ExecContext(ctx, fmt.Sprintf(
				"DROP INDEX IF EXISTS %s",
				pq.QuoteIdentifier(usageLogsAccountCreatedIndex),
			)); err != nil {
				return fmt.Errorf("drop invalid parent index %s: %w", usageLogsAccountCreatedIndex, err)
			}
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(
			"CREATE INDEX IF NOT EXISTS %s ON usage_logs (account_id, created_at)",
			pq.QuoteIdentifier(usageLogsAccountCreatedIndex),
		)); err != nil {
			return fmt.Errorf("create partitioned parent index %s: %w", usageLogsAccountCreatedIndex, err)
		}
		return nil
	}

	if len(missingPartitions) == 0 {
		return nil
	}

	if _, err := db.ExecContext(ctx, fmt.Sprintf(
		"CREATE INDEX IF NOT EXISTS %s ON ONLY usage_logs (account_id, created_at)",
		pq.QuoteIdentifier(usageLogsAccountCreatedIndex),
	)); err != nil {
		return fmt.Errorf("create partitioned parent index %s: %w", usageLogsAccountCreatedIndex, err)
	}

	for _, partName := range missingPartitions {
		childIdx := partitionedUsageLogsAccountChildIndexName(partName)
		if err := dropInvalidIndexIfPresent(ctx, db, childIdx); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON %s (account_id, created_at)",
			pq.QuoteIdentifier(childIdx),
			pq.QuoteIdentifier(partName),
		)); err != nil {
			return fmt.Errorf("create concurrent index %s on partition %s: %w", childIdx, partName, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(
			"ALTER INDEX %s ATTACH PARTITION %s",
			pq.QuoteIdentifier(usageLogsAccountCreatedIndex),
			pq.QuoteIdentifier(childIdx),
		)); err != nil {
			return fmt.Errorf("attach index %s to %s: %w", childIdx, usageLogsAccountCreatedIndex, err)
		}
	}
	return nil
}

func partitionedUsageLogsAccountChildIndexName(partName string) string {
	candidate := "idx_" + partName + "_account_created_at"
	if len(candidate) <= 63 && isSimplePGIdentifier(candidate) {
		return candidate
	}
	sum := sha256.Sum256([]byte(candidate))
	return "idx_ul_ac_" + hex.EncodeToString(sum[:8])
}

func isSimplePGIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '_' {
			return false
		}
		if i == 0 && isDigit {
			return false
		}
	}
	return true
}

func preparePaymentOrdersOutTradeNoUniqueMigration(ctx context.Context, db migrationConnection) error {
	duplicates, err := findDuplicatePaymentOrderOutTradeNos(ctx, db)
	if err != nil {
		return fmt.Errorf("precheck duplicate out_trade_no: %w", err)
	}
	if len(duplicates) > 0 {
		return fmt.Errorf(
			"duplicate out_trade_no values block %s; remediate duplicates before retrying: %s",
			paymentOrdersOutTradeNoUniqueMigration,
			strings.Join(duplicates, ", "),
		)
	}

	return dropInvalidIndexIfPresent(ctx, db, paymentOrdersOutTradeNoUniqueIndex)
}

func dropInvalidIndexIfPresent(ctx context.Context, db migrationConnection, indexName string) error {
	invalid, err := indexIsInvalid(ctx, db, indexName)
	if err != nil {
		return fmt.Errorf("check invalid index %s: %w", indexName, err)
	}
	if !invalid {
		return nil
	}

	if _, err := db.ExecContext(ctx, fmt.Sprintf("DROP INDEX CONCURRENTLY IF EXISTS %s", indexName)); err != nil {
		return fmt.Errorf("drop invalid index %s: %w", indexName, err)
	}
	return nil
}

func findDuplicatePaymentOrderOutTradeNos(ctx context.Context, db migrationConnection) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT out_trade_no, COUNT(*) AS duplicate_count
		FROM payment_orders
		WHERE out_trade_no <> ''
		GROUP BY out_trade_no
		HAVING COUNT(*) > 1
		ORDER BY duplicate_count DESC, out_trade_no
		LIMIT 5
	`)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = rows.Close()
	}()

	duplicates := make([]string, 0, 5)
	for rows.Next() {
		var outTradeNo string
		var duplicateCount int
		if err := rows.Scan(&outTradeNo, &duplicateCount); err != nil {
			return nil, err
		}
		duplicates = append(duplicates, fmt.Sprintf("%s (count=%d)", outTradeNo, duplicateCount))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return duplicates, nil
}

func indexIsInvalid(ctx context.Context, db migrationConnection, indexName string) (bool, error) {
	var invalid bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_class idx
			JOIN pg_namespace ns ON ns.oid = idx.relnamespace
			JOIN pg_index i ON i.indexrelid = idx.oid
			WHERE ns.nspname = current_schema()
			  AND idx.relname = $1
			  AND NOT i.indisvalid
		)
	`, indexName).Scan(&invalid)
	return invalid, err
}

func ensureAtlasBaselineAligned(ctx context.Context, db migrationConnection, fsys fs.FS) error {
	hasLegacy, err := tableExists(ctx, db, "schema_migrations")
	if err != nil {
		return fmt.Errorf("check schema_migrations: %w", err)
	}
	if !hasLegacy {
		return nil
	}

	hasAtlas, err := tableExists(ctx, db, "atlas_schema_revisions")
	if err != nil {
		return fmt.Errorf("check atlas_schema_revisions: %w", err)
	}
	if !hasAtlas {
		if _, err := db.ExecContext(ctx, atlasSchemaRevisionsTableDDL); err != nil {
			return fmt.Errorf("create atlas_schema_revisions: %w", err)
		}
	}

	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM atlas_schema_revisions").Scan(&count); err != nil {
		return fmt.Errorf("count atlas_schema_revisions: %w", err)
	}
	if count > 0 {
		return nil
	}

	version, description, hash, err := latestMigrationBaseline(fsys)
	if err != nil {
		return fmt.Errorf("atlas baseline version: %w", err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO atlas_schema_revisions (version, description, type, applied, total, executed_at, execution_time, hash)
		VALUES ($1, $2, $3, 0, 0, NOW(), 0, $4)
	`, version, description, 1, hash); err != nil {
		return fmt.Errorf("insert atlas baseline: %w", err)
	}
	return nil
}

func tableExists(ctx context.Context, db migrationConnection, tableName string) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = $1
		)
	`, tableName).Scan(&exists)
	return exists, err
}

func latestMigrationBaseline(fsys fs.FS) (string, string, string, error) {
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return "", "", "", err
	}
	if len(files) == 0 {
		return "baseline", "baseline", "", nil
	}
	sort.Strings(files)
	name := files[len(files)-1]
	contentBytes, err := fs.ReadFile(fsys, name)
	if err != nil {
		return "", "", "", err
	}
	content := strings.TrimSpace(string(contentBytes))
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	version := strings.TrimSuffix(name, ".sql")
	return version, version, hash, nil
}

func checksumSet(values ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}

func newMigrationChecksumCompatibilityRule(fileChecksum string, acceptedDBChecksums ...string) migrationChecksumCompatibilityRule {
	return migrationChecksumCompatibilityRule{
		fileChecksum:       fileChecksum,
		acceptedDBChecksum: checksumSet(acceptedDBChecksums...),
		acceptedChecksums:  checksumSet(append([]string{fileChecksum}, acceptedDBChecksums...)...),
	}
}

func isMigrationChecksumCompatible(name, dbChecksum, fileChecksum string) bool {
	rule, ok := migrationChecksumCompatibilityRules[name]
	if !ok {
		return false
	}
	_, dbOK := rule.acceptedChecksums[dbChecksum]
	if !dbOK {
		return false
	}
	_, fileOK := rule.acceptedChecksums[fileChecksum]
	return fileOK
}

func validateMigrationExecutionMode(name, content string) (bool, error) {
	normalizedName := strings.ToLower(strings.TrimSpace(name))
	upperContent := strings.ToUpper(content)
	nonTx := strings.HasSuffix(normalizedName, nonTransactionalMigrationSuffix)

	if !nonTx {
		if strings.Contains(upperContent, "CONCURRENTLY") {
			return false, errors.New("CONCURRENTLY statements must be placed in *_notx.sql migrations")
		}
		return false, nil
	}

	if strings.Contains(upperContent, "BEGIN") || strings.Contains(upperContent, "COMMIT") || strings.Contains(upperContent, "ROLLBACK") {
		return false, errors.New("*_notx.sql must not contain transaction control statements (BEGIN/COMMIT/ROLLBACK)")
	}

	statements := splitSQLStatements(content)
	for _, stmt := range statements {
		normalizedStmt := strings.ToUpper(stripSQLLineComment(strings.TrimSpace(stmt)))
		if normalizedStmt == "" {
			continue
		}

		if strings.Contains(normalizedStmt, "CONCURRENTLY") {
			fields := strings.Fields(normalizedStmt)
			verb := ""
			if len(fields) > 0 {
				verb = fields[0]
			}
			isCreateIndex := verb == "CREATE" && strings.Contains(normalizedStmt, "INDEX")
			isDropIndex := verb == "DROP" && strings.Contains(normalizedStmt, "INDEX")
			if !isCreateIndex && !isDropIndex {
				return false, errors.New("*_notx.sql currently only supports CREATE/DROP INDEX CONCURRENTLY statements")
			}
			if isCreateIndex && !strings.Contains(normalizedStmt, "IF NOT EXISTS") {
				return false, errors.New("CREATE INDEX CONCURRENTLY in *_notx.sql must include IF NOT EXISTS for idempotency")
			}
			if isDropIndex && !strings.Contains(normalizedStmt, "IF EXISTS") {
				return false, errors.New("DROP INDEX CONCURRENTLY in *_notx.sql must include IF EXISTS for idempotency")
			}
			continue
		}

		return false, errors.New("*_notx.sql must not mix non-CONCURRENTLY SQL statements")
	}

	return true, nil
}

func splitSQLStatements(content string) []string {
	parts := strings.Split(content, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

func stripSQLLineComment(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if idx := strings.Index(line, "--"); idx >= 0 {
			lines[i] = line[:idx]
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// pgAdvisoryLock 获取 PostgreSQL Advisory Lock。
// Advisory Lock 是一种轻量级的锁机制，不与任何特定的数据库对象关联。
// 它非常适合用于应用层面的分布式锁场景，如迁移序列化。
type advisoryLockConnection interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func pgAdvisoryLock(ctx context.Context, db advisoryLockConnection) error {
	ticker := time.NewTicker(migrationsLockRetryInterval)
	defer ticker.Stop()

	for {
		var locked bool
		if err := db.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", migrationsAdvisoryLockID).Scan(&locked); err != nil {
			return fmt.Errorf("acquire migrations lock: %w", err)
		}
		if locked {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("acquire migrations lock: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// pgAdvisoryUnlock 释放 PostgreSQL Advisory Lock。
// 必须在获取锁后确保释放，否则会阻塞其他实例的迁移操作。
func pgAdvisoryUnlock(ctx context.Context, db advisoryLockConnection) error {
	_, err := db.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", migrationsAdvisoryLockID)
	if err != nil {
		return fmt.Errorf("release migrations lock: %w", err)
	}
	return nil
}
