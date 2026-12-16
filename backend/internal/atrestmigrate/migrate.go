// Package atrestmigrate 实现 `sub2api -atrest-migrate` 的分批数据迁移：
// 把历史明文敏感列加密进密文列并封存明文列。
//
// 安全约束（2026-11 事故教训）：
//   - 只由新版二进制的显式 CLI 触发，不在启动时自动执行；
//   - 写入前必须同时满足 SUB2API_ATREST_ENABLED=true 与有效 SUB2API_ATREST_KEY；
//     总开关默认关闭，仅配置密钥不会让迁移或业务写入产生密文；
//   - 默认先 dry-run 统计，显式 -atrest-dry-run=false 才写库；
//   - 每行先做「加密 → 解密回读」一致性校验，任何失败立即停止并报告已处理数量；
//   - 幂等：密文已存在的行跳过，重复执行不会二次加密；
//   - 批量 200 行/批、批间 sleep 200ms，避免长时间锁表影响线上请求；
//   - 开启前必须先跑真实网关请求验收（2026-11-22 上游 api_key 读不到导致全站 502）。
package atrestmigrate

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/lib/pq"
)

const (
	TableAccounts = "accounts"
	TableProxies  = "proxies"
	TableSettings = "settings"

	DefaultBatchSize = 200
	DefaultBatchGap  = 200 * time.Millisecond
	DefaultTables    = "accounts,proxies,settings"
)

// Options 是迁移参数。
type Options struct {
	Tables    []string
	BatchSize int
	DryRun    bool
	Verify    bool
	BatchGap  time.Duration
	// ForceSealUndecryptablePrefix 显式开启时，将已知历史明文字段中无法解密的
	// enc:v2: 前缀值当作历史明文封存（仅用于显式转换碰撞前缀的历史明文；默认
	// false，保持对损坏密文的 fail-closed 行为）。
	ForceSealUndecryptablePrefix bool
}

// TableResult 是单表迁移/校验统计。
type TableResult struct {
	Table string
	// Scanned 扫描行数。
	Scanned int64
	// Migrated 本次新写入密文列的行数。
	Migrated int64
	// Sealed 本次完成封存（删除明文敏感值）的行数。
	Sealed int64
	// Already 已有密文、跳过的行数。
	Already int64
	// RemainingPlaintext 剩余明文行数（校验标准：全部归零）。
	RemainingPlaintext int64
	// Broken 密文无法解密、或封存但缺密文的坏行数。
	Broken int64
}

// Result 是整次运行的统计。
type Result struct {
	DryRun  bool
	Verify  bool
	Elapsed time.Duration
	Tables  []TableResult
}

// ParseTables 解析 -atrest-tables 的逗号分隔表名。
func ParseTables(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultTables
	}
	seen := make(map[string]struct{}, 3)
	tables := make([]string, 0, 3)
	for _, part := range strings.Split(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		switch name {
		case TableAccounts, TableProxies, TableSettings:
		default:
			return nil, fmt.Errorf("unsupported at-rest table %q (allowed: accounts,proxies,settings)", name)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		tables = append(tables, name)
	}
	if len(tables) == 0 {
		return nil, errors.New("at least one table is required")
	}
	return tables, nil
}

// Run 执行迁移或只读校验。
func Run(ctx context.Context, db *sql.DB, opts Options) (*Result, error) {
	if db == nil {
		return nil, errors.New("database is not configured")
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.BatchGap <= 0 {
		opts.BatchGap = DefaultBatchGap
	}
	if len(opts.Tables) == 0 {
		parsed, err := ParseTables(DefaultTables)
		if err != nil {
			return nil, err
		}
		opts.Tables = parsed
	}
	if !opts.DryRun && !opts.Verify && !atrest.Enabled() {
		return nil, fmt.Errorf("at-rest sealing is disabled: set %s=true and configure a valid %s before running an encryption migration", atrest.EnabledEnv, atrest.KeyEnv)
	}

	started := time.Now()
	result := &Result{DryRun: opts.DryRun, Verify: opts.Verify}
	for _, table := range opts.Tables {
		var (
			tableResult TableResult
			err         error
		)
		switch table {
		case TableAccounts:
			tableResult, err = migrateAccounts(ctx, db, opts)
		case TableProxies:
			tableResult, err = migrateProxies(ctx, db, opts)
		case TableSettings:
			tableResult, err = migrateSettings(ctx, db, opts)
		}
		if err != nil {
			result.Elapsed = time.Since(started)
			return result, fmt.Errorf("%s: %w", table, err)
		}
		tableResult.Table = table
		result.Tables = append(result.Tables, tableResult)
	}
	result.Elapsed = time.Since(started)
	return result, nil
}

// ── accounts ────────────────────────────────────────────────────────────────

func migrateAccounts(ctx context.Context, db *sql.DB, opts Options) (TableResult, error) {
	var stats TableResult
	lastID := int64(0)
	for {
		rows, err := db.QueryContext(ctx, `
			SELECT id, credentials, COALESCE(credentials_cipher, '')
			FROM accounts
			WHERE id > $1
			ORDER BY id ASC
			LIMIT $2
		`, lastID, opts.BatchSize)
		if err != nil {
			return stats, err
		}
		type accountRow struct {
			id          int64
			credentials []byte
			cipher      string
		}
		batch := make([]accountRow, 0, opts.BatchSize)
		for rows.Next() {
			var row accountRow
			if err := rows.Scan(&row.id, &row.credentials, &row.cipher); err != nil {
				_ = rows.Close()
				return stats, err
			}
			batch = append(batch, row)
		}
		rowErr := rows.Err()
		_ = rows.Close()
		if rowErr != nil {
			return stats, rowErr
		}
		if len(batch) == 0 {
			break
		}
		for _, row := range batch {
			lastID = row.id
			stats.Scanned++
			if err := migrateOneAccount(ctx, db, &stats, row.id, row.credentials, row.cipher, opts); err != nil {
				return stats, fmt.Errorf("account id=%d: %w", row.id, err)
			}
		}
		if err := sleepBetweenBatches(ctx, opts.BatchGap); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func decodeCredentialsMap(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return obj, nil
}

func migrateOneAccount(
	ctx context.Context,
	db *sql.DB,
	stats *TableResult,
	id int64,
	credentialsJSON []byte,
	ciphertext string,
	opts Options,
) error {
	credentials, err := decodeCredentialsMap(credentialsJSON)
	if err != nil {
		return fmt.Errorf("decode credentials: %w", err)
	}
	if strings.TrimSpace(ciphertext) != "" {
		// 已有密文：校验可解密，统计是否已经封存；
		// - 明文为空 `{}` / NULL 时，按 atrest_credentials.go 约定密文列为权威，仅基于密文生成封存投影；
		// - 明文非空且未封存时，若与密文不一致（双写漂移），以权威明文重新加密而非直接封存覆盖。
		plaintext, err := atrest.DecryptString(ciphertext)
		if err != nil {
			stats.Already++
			stats.Broken++
			slog.Error("at-rest verify: credentials_cipher cannot be decrypted", "table", TableAccounts, "id", id, "err", err)
			return nil
		}
		decoded, err := decodeCredentialsMap([]byte(plaintext))
		if err != nil {
			stats.Already++
			stats.Broken++
			slog.Error("at-rest verify: decrypted credentials is not JSON", "table", TableAccounts, "id", id, "err", err)
			return nil
		}
		if sealedCredentials(credentials) {
			stats.Already++
			return nil
		}
		if len(credentials) == 0 {
			// 明文列为空 `{}` 或 NULL 但密文有效：credentials_cipher 为权威，绝不能用 `{}` 覆写密文。
			stats.Already++
			stats.RemainingPlaintext++
			if opts.Verify || opts.DryRun {
				return nil
			}
			sealedJSON, err := marshalSealed(decoded)
			if err != nil {
				return err
			}
			affected, err := updateAccountSealed(ctx, db, id, sealedJSON, "{}", ciphertext)
			if err != nil {
				return err
			}
			if affected == 0 {
				slog.Warn("at-rest migrate: account changed concurrently during empty-plaintext seal, skipped", "table", TableAccounts, "id", id)
				return nil
			}
			stats.Sealed++
			stats.RemainingPlaintext--
			return nil
		}
		plainJSON, err := json.Marshal(credentials)
		if err != nil {
			return err
		}
		decodedJSON, err := json.Marshal(decoded)
		if err != nil {
			return err
		}
		inSync := bytes.Equal(plainJSON, decodedJSON)
		if inSync {
			stats.Already++
		} else {
			slog.Warn("at-rest migrate: account credentials_cipher drifted from authoritative plaintext", "table", TableAccounts, "id", id)
		}
		stats.RemainingPlaintext++
		if opts.Verify || opts.DryRun {
			return nil
		}
		sealedJSON, err := marshalSealed(credentials)
		if err != nil {
			return err
		}
		if inSync {
			affected, err := updateAccountSealed(ctx, db, id, sealedJSON, string(plainJSON), ciphertext)
			if err != nil {
				return err
			}
			if affected == 0 {
				slog.Warn("at-rest migrate: account changed concurrently during seal, skipped", "table", TableAccounts, "id", id)
				return nil
			}
			stats.Sealed++
			stats.RemainingPlaintext--
			return nil
		}
		newCipher, err := atrest.EncryptString(string(plainJSON))
		if err != nil {
			return err
		}
		readBack, err := atrest.DecryptString(newCipher)
		if err != nil || readBack != string(plainJSON) {
			return fmt.Errorf("encrypt read-back verification failed: %v", err)
		}
		affected, err := updateAccountResealFromPlaintext(ctx, db, id, sealedJSON, newCipher, string(plainJSON), ciphertext)
		if err != nil {
			return err
		}
		if affected == 0 {
			slog.Warn("at-rest migrate: account changed concurrently during drift reseal, skipped", "table", TableAccounts, "id", id)
			return nil
		}
		stats.Migrated++
		stats.Sealed++
		stats.RemainingPlaintext--
		return nil
	}

	stats.RemainingPlaintext++
	if sealedCredentials(credentials) {
		// 明文列已封存但密文缺失：明文已丢失，无法恢复，属于坏行。
		stats.Broken++
		slog.Error("at-rest verify: account is sealed but credentials_cipher is empty", "table", TableAccounts, "id", id)
		return nil
	}
	if opts.Verify || opts.DryRun {
		return nil
	}
	plainJSON, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	newCipher, err := atrest.EncryptString(string(plainJSON))
	if err != nil {
		return err
	}
	// 回读校验：确保密文可解密且与明文逐字节一致后再落库。
	readBack, err := atrest.DecryptString(newCipher)
	if err != nil || readBack != string(plainJSON) {
		return fmt.Errorf("encrypt read-back verification failed: %v", err)
	}
	sealedJSON, err := marshalSealed(credentials)
	if err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `
		UPDATE accounts
		SET credentials = $1::jsonb,
			credentials_cipher = $2
		WHERE id = $3
			AND COALESCE(credentials, '{}'::jsonb) = $4::jsonb
			AND COALESCE(credentials_cipher, '') = ''
	`, sealedJSON, newCipher, id, string(plainJSON))
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// 并发写入了新凭据：本次跳过，保留 RemainingPlaintext 计数，下一轮迁移会重新处理。
		slog.Warn("at-rest migrate: account changed concurrently, skipped", "table", TableAccounts, "id", id)
		return nil
	}
	stats.Migrated++
	stats.Sealed++
	stats.RemainingPlaintext--
	return nil
}

func updateAccountSealed(ctx context.Context, db *sql.DB, id int64, sealedJSON, expectedPlainJSON, expectedCipher string) (int64, error) {
	result, err := db.ExecContext(ctx, `
		UPDATE accounts
		SET credentials = $1::jsonb
		WHERE id = $2
			AND COALESCE(credentials, '{}'::jsonb) = $3::jsonb
			AND COALESCE(credentials_cipher, '') = $4
			AND NOT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')
	`, sealedJSON, id, expectedPlainJSON, expectedCipher)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func updateAccountResealFromPlaintext(ctx context.Context, db *sql.DB, id int64, sealedJSON, newCipher, expectedPlainJSON, expectedCipher string) (int64, error) {
	result, err := db.ExecContext(ctx, `
		UPDATE accounts
		SET credentials = $1::jsonb,
			credentials_cipher = $2
		WHERE id = $3
			AND COALESCE(credentials, '{}'::jsonb) = $4::jsonb
			AND COALESCE(credentials_cipher, '') = $5
			AND NOT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')
	`, sealedJSON, newCipher, id, expectedPlainJSON, expectedCipher)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ── proxies ─────────────────────────────────────────────────────────────────

func migrateProxies(ctx context.Context, db *sql.DB, opts Options) (TableResult, error) {
	var stats TableResult
	lastID := int64(0)
	for {
		rows, err := db.QueryContext(ctx, `
			SELECT id, COALESCE(password, ''), COALESCE(password_cipher, '')
			FROM proxies
			WHERE id > $1
			ORDER BY id ASC
			LIMIT $2
		`, lastID, opts.BatchSize)
		if err != nil {
			return stats, err
		}
		type proxyRow struct {
			id       int64
			password string
			cipher   string
		}
		batch := make([]proxyRow, 0, opts.BatchSize)
		for rows.Next() {
			var row proxyRow
			if err := rows.Scan(&row.id, &row.password, &row.cipher); err != nil {
				_ = rows.Close()
				return stats, err
			}
			batch = append(batch, row)
		}
		rowErr := rows.Err()
		_ = rows.Close()
		if rowErr != nil {
			return stats, rowErr
		}
		if len(batch) == 0 {
			break
		}
		for _, row := range batch {
			lastID = row.id
			stats.Scanned++
			if err := migrateOneProxy(ctx, db, &stats, row.id, row.password, row.cipher, opts); err != nil {
				return stats, fmt.Errorf("proxy id=%d: %w", row.id, err)
			}
		}
		if err := sleepBetweenBatches(ctx, opts.BatchGap); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func migrateOneProxy(ctx context.Context, db *sql.DB, stats *TableResult, id int64, password, ciphertext string, opts Options) error {
	if strings.TrimSpace(ciphertext) != "" {
		decrypted, err := atrest.DecryptString(ciphertext)
		if err != nil {
			stats.Already++
			stats.Broken++
			slog.Error("at-rest verify: password_cipher cannot be decrypted", "table", TableProxies, "id", id, "err", err)
			return nil
		}
		if strings.TrimSpace(password) == "" {
			// 明文列为空或纯空白时，以有效 password_cipher 为权威，视为已封存并保留密文。
			stats.Already++
			return nil
		}
		if strings.HasPrefix(password, "enc:") {
			// 托管代理（enc:managed:v1:）等既有密文绝不覆盖，仅清理残留的旧 password_cipher。
			stats.Already++
			if opts.Verify || opts.DryRun {
				return nil
			}
			affected, err := clearStaleProxyCipherForManaged(ctx, db, id, password, ciphertext)
			if err != nil {
				return err
			}
			if affected == 0 {
				slog.Warn("at-rest migrate: managed proxy changed concurrently during stale cipher cleanup, skipped", "table", TableProxies, "id", id)
			}
			return nil
		}
		inSync := decrypted == password
		if inSync {
			stats.Already++
		} else {
			slog.Warn("at-rest migrate: proxy password_cipher drifted from authoritative plaintext", "table", TableProxies, "id", id)
		}
		stats.RemainingPlaintext++
		if opts.Verify || opts.DryRun {
			return nil
		}
		if inSync {
			affected, err := clearProxyPlaintext(ctx, db, id, password, ciphertext)
			if err != nil {
				return err
			}
			if affected == 0 {
				slog.Warn("at-rest migrate: proxy changed concurrently during plaintext clear, skipped", "table", TableProxies, "id", id)
				return nil
			}
			stats.Sealed++
			stats.RemainingPlaintext--
			return nil
		}
		newCipher, err := atrest.EncryptString(password)
		if err != nil {
			return err
		}
		readBack, err := atrest.DecryptString(newCipher)
		if err != nil || readBack != password {
			return fmt.Errorf("encrypt read-back verification failed: %v", err)
		}
		affected, err := resealProxyFromPlaintext(ctx, db, id, newCipher, password, ciphertext)
		if err != nil {
			return err
		}
		if affected == 0 {
			slog.Warn("at-rest migrate: proxy changed concurrently during drift reseal, skipped", "table", TableProxies, "id", id)
			return nil
		}
		stats.Migrated++
		stats.Sealed++
		stats.RemainingPlaintext--
		return nil
	}
	if strings.TrimSpace(password) == "" {
		return nil
	}
	if strings.HasPrefix(password, "enc:") {
		// 托管代理（enc:managed:v1:）等既有密文不算明文，保持原样。
		return nil
	}
	stats.RemainingPlaintext++
	if opts.Verify || opts.DryRun {
		return nil
	}
	newCipher, err := atrest.EncryptString(password)
	if err != nil {
		return err
	}
	readBack, err := atrest.DecryptString(newCipher)
	if err != nil || readBack != password {
		return fmt.Errorf("encrypt read-back verification failed: %v", err)
	}
	result, err := db.ExecContext(ctx, `
		UPDATE proxies
		SET password = '',
			password_cipher = $1,
			updated_at = NOW()
		WHERE id = $2
			AND password = $3
			AND COALESCE(password_cipher, '') = ''
	`, newCipher, id, password)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		slog.Warn("at-rest migrate: proxy changed concurrently, skipped", "table", TableProxies, "id", id)
		return nil
	}
	stats.Migrated++
	stats.Sealed++
	stats.RemainingPlaintext--
	return nil
}

func clearStaleProxyCipherForManaged(ctx context.Context, db *sql.DB, id int64, expectedPassword, expectedCipher string) (int64, error) {
	result, err := db.ExecContext(ctx, `
		UPDATE proxies
		SET password_cipher = NULL, updated_at = NOW()
		WHERE id = $1
			AND password = $2
			AND COALESCE(password_cipher, '') = $3
	`, id, expectedPassword, expectedCipher)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func clearProxyPlaintext(ctx context.Context, db *sql.DB, id int64, expectedPassword, expectedCipher string) (int64, error) {
	result, err := db.ExecContext(ctx, `
		UPDATE proxies
		SET password = '', updated_at = NOW()
		WHERE id = $1
			AND password = $2
			AND COALESCE(password_cipher, '') = $3
	`, id, expectedPassword, expectedCipher)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func resealProxyFromPlaintext(ctx context.Context, db *sql.DB, id int64, newCipher, expectedPassword, expectedCipher string) (int64, error) {
	result, err := db.ExecContext(ctx, `
		UPDATE proxies
		SET password = '',
			password_cipher = $1,
			updated_at = NOW()
		WHERE id = $2
			AND password = $3
			AND COALESCE(password_cipher, '') = $4
	`, newCipher, id, expectedPassword, expectedCipher)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ── settings ────────────────────────────────────────────────────────────────

func settingsMigrationKeys() []string {
	keys := make([]string, 0, len(repository.SensitiveSettingKeys)+2)
	keys = append(keys, repository.SensitiveSettingKeys...)
	keys = append(keys, service.SettingKeySMTPRelays, service.SettingKeyContentModerationConfig)
	return keys
}

func migrateSettings(ctx context.Context, db *sql.DB, opts Options) (TableResult, error) {
	var stats TableResult
	rows, err := db.QueryContext(ctx, `
		SELECT key, value
		FROM settings
		WHERE key = ANY($1)
		ORDER BY key ASC
	`, pq.Array(settingsMigrationKeys()))
	if err != nil {
		return stats, err
	}
	type settingRow struct {
		key   string
		value string
	}
	batch := make([]settingRow, 0, 32)
	for rows.Next() {
		var row settingRow
		if err := rows.Scan(&row.key, &row.value); err != nil {
			_ = rows.Close()
			return stats, err
		}
		batch = append(batch, row)
	}
	rowErr := rows.Err()
	_ = rows.Close()
	if rowErr != nil {
		return stats, rowErr
	}
	for _, row := range batch {
		stats.Scanned++
		if row.value == "" {
			continue
		}
		switch row.key {
		case service.SettingKeySMTPRelays:
			if err := migrateSMTPRelaysSetting(ctx, db, &stats, row.key, row.value, opts); err != nil {
				return stats, err
			}
			continue
		case service.SettingKeyContentModerationConfig:
			if err := migrateContentModerationSetting(ctx, db, &stats, row.key, row.value, opts); err != nil {
				return stats, err
			}
			continue
		}
		// SQL 已过滤白名单；这里再校验一次，防止误把非密钥配置改成密文。
		if !repository.IsSensitiveSettingKey(row.key) {
			continue
		}
		if atrest.IsEncrypted(row.value) {
			stats.Already++
			if _, err := atrest.DecryptString(row.value); err != nil {
				stats.Broken++
				slog.Error("at-rest verify: setting cannot be decrypted", "table", TableSettings, "key", row.key, "err", err)
			}
			continue
		}
		stats.RemainingPlaintext++
		if opts.Verify || opts.DryRun {
			continue
		}
		newCipher, err := atrest.EncryptString(row.value)
		if err != nil {
			return stats, fmt.Errorf("setting %s: %w", row.key, err)
		}
		readBack, err := atrest.DecryptString(newCipher)
		if err != nil || readBack != row.value {
			return stats, fmt.Errorf("setting %s: encrypt read-back verification failed: %v", row.key, err)
		}
		if err := casUpdateSettingValue(ctx, db, &stats, row.key, row.value, newCipher); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func casUpdateSettingValue(ctx context.Context, db *sql.DB, stats *TableResult, key, oldValue, newValue string) error {
	result, err := db.ExecContext(ctx, `
		UPDATE settings
		SET value = $1, updated_at = NOW()
		WHERE key = $2 AND value = $3
	`, newValue, key, oldValue)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		slog.Warn("at-rest migrate: setting changed concurrently, skipped", "table", TableSettings, "key", key)
		return nil
	}
	stats.Migrated++
	stats.Sealed++
	stats.RemainingPlaintext--
	return nil
}

func inspectOrSealSecretField(raw string, seal, forceLegacyPrefix bool) (updated string, isPlain, isEncrypted, isBroken bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, false, false, false, nil
	}
	if atrest.IsEncrypted(trimmed) {
		if _, decErr := atrest.DecryptString(trimmed); decErr == nil {
			return raw, false, true, false, nil
		}
		if !forceLegacyPrefix {
			return raw, false, false, true, nil
		}
	}
	if !seal {
		return raw, true, false, false, nil
	}
	newCipher, encErr := atrest.EncryptString(trimmed)
	if encErr != nil {
		return "", false, false, false, encErr
	}
	readBack, decErr := atrest.DecryptString(newCipher)
	if decErr != nil || readBack != trimmed {
		return "", false, false, false, fmt.Errorf("encrypt read-back verification failed: %v", decErr)
	}
	return newCipher, true, false, false, nil
}

func migrateSMTPRelaysSetting(ctx context.Context, db *sql.DB, stats *TableResult, key, raw string, opts Options) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var items []map[string]any
	if err := dec.Decode(&items); err != nil {
		stats.Broken++
		slog.Error("at-rest verify: smtp_relays is not valid JSON array", "table", TableSettings, "key", key, "err", err)
		return nil
	}
	shouldSeal := !opts.Verify && !opts.DryRun
	var hasPlain, hasEncrypted, hasBroken bool
	for i := range items {
		if items[i] == nil {
			continue
		}
		passVal, ok := items[i]["password"]
		if !ok || passVal == nil {
			continue
		}
		passStr, ok := passVal.(string)
		if !ok {
			hasBroken = true
			continue
		}
		updated, plain, enc, broken, err := inspectOrSealSecretField(passStr, shouldSeal, opts.ForceSealUndecryptablePrefix)
		if err != nil {
			return fmt.Errorf("setting %s[%d]: %w", key, i, err)
		}
		if plain {
			hasPlain = true
			if shouldSeal {
				items[i]["password"] = updated
			}
		}
		if enc {
			hasEncrypted = true
		}
		if broken {
			hasBroken = true
		}
	}
	if hasPlain {
		stats.RemainingPlaintext++
	}
	if hasBroken {
		stats.Broken++
		slog.Error("at-rest verify: smtp_relays contains undecryptable password ciphertext", "table", TableSettings, "key", key)
		return nil
	}
	if !hasPlain {
		if hasEncrypted {
			stats.Already++
		}
		return nil
	}
	if !shouldSeal {
		return nil
	}
	marshaled, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("setting %s: marshal sealed json: %w", key, err)
	}
	if _, err := email.ParseSMTPRelaysStrict(string(marshaled)); err != nil {
		return fmt.Errorf("setting %s: verify sealed smtp relays failed: %w", key, err)
	}
	return casUpdateSettingValue(ctx, db, stats, key, raw, string(marshaled))
}

func migrateContentModerationSetting(ctx context.Context, db *sql.DB, stats *TableResult, key, raw string, opts Options) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		stats.Broken++
		slog.Error("at-rest verify: content_moderation_config is not valid JSON object", "table", TableSettings, "key", key, "err", err)
		return nil
	}
	shouldSeal := !opts.Verify && !opts.DryRun
	var hasPlain, hasEncrypted, hasBroken bool

	sealKeySlice := func(container map[string]any, field, scope string) error {
		val, ok := container[field]
		if !ok || val == nil {
			return nil
		}
		arr, ok := val.([]any)
		if !ok {
			hasBroken = true
			return nil
		}
		for i, elem := range arr {
			if elem == nil {
				continue
			}
			s, ok := elem.(string)
			if !ok {
				hasBroken = true
				continue
			}
			updated, plain, enc, broken, err := inspectOrSealSecretField(s, shouldSeal, opts.ForceSealUndecryptablePrefix)
			if err != nil {
				return fmt.Errorf("setting %s.%s[%d]: %w", key, scope, i, err)
			}
			if plain {
				hasPlain = true
				if shouldSeal {
					arr[i] = updated
				}
			}
			if enc {
				hasEncrypted = true
			}
			if broken {
				hasBroken = true
			}
		}
		if shouldSeal {
			container[field] = arr
		}
		return nil
	}

	if val, ok := obj["api_key"]; ok && val != nil {
		s, ok := val.(string)
		if !ok {
			hasBroken = true
		} else {
			updated, plain, enc, broken, err := inspectOrSealSecretField(s, shouldSeal, opts.ForceSealUndecryptablePrefix)
			if err != nil {
				return fmt.Errorf("setting %s.api_key: %w", key, err)
			}
			if plain {
				hasPlain = true
				if shouldSeal {
					obj["api_key"] = updated
				}
			}
			if enc {
				hasEncrypted = true
			}
			if broken {
				hasBroken = true
			}
		}
	}
	if err := sealKeySlice(obj, "api_keys", "api_keys"); err != nil {
		return err
	}
	if tsVal, ok := obj["typesafe"]; ok && tsVal != nil {
		if tsObj, ok := tsVal.(map[string]any); ok {
			if err := sealKeySlice(tsObj, "api_keys", "typesafe.api_keys"); err != nil {
				return err
			}
		} else {
			hasBroken = true
		}
	}

	if hasPlain {
		stats.RemainingPlaintext++
	}
	if hasBroken {
		stats.Broken++
		slog.Error("at-rest verify: content_moderation_config contains undecryptable API key ciphertext", "table", TableSettings, "key", key)
		return nil
	}
	if !hasPlain {
		if hasEncrypted {
			stats.Already++
		}
		return nil
	}
	if !shouldSeal {
		return nil
	}
	marshaled, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("setting %s: marshal sealed json: %w", key, err)
	}
	return casUpdateSettingValue(ctx, db, stats, key, raw, string(marshaled))
}

// ── shared ──────────────────────────────────────────────────────────────────

func sealedCredentials(credentials map[string]any) bool {
	marker, ok := credentials["_sealed"].(bool)
	return ok && marker
}

// marshalSealed 计算与 repository.SealCredentials 同构的封存投影。
// （迁移器不导入 repository，避免把整棵依赖带进 CLI；两处逻辑有单测把关一致性。）
func marshalSealed(credentials map[string]any) (string, error) {
	sealed := make(map[string]any, len(credentials)+3)
	keys := make([]string, 0, len(credentials))
	for key, value := range credentials {
		if service.IsSensitiveCredentialKey(key) {
			if value != nil {
				keys = append(keys, key)
			}
			continue
		}
		sealed[key] = value
	}
	sortStrings(keys)
	sealed["_sealed"] = true
	if len(keys) > 0 {
		sealed["_sealed_keys"] = keys
	}
	for _, key := range []string{"api_key", "access_token"} {
		value, ok := credentials[key].(string)
		if !ok || value == "" {
			continue
		}
		if key == "access_token" {
			value = strings.TrimSpace(value)
		}
		sealed["_id_"+key] = atrest.IdentityDigest(key, value)
	}
	raw, err := json.Marshal(sealed)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func sleepBetweenBatches(ctx context.Context, gap time.Duration) error {
	if gap <= 0 {
		return nil
	}
	timer := time.NewTimer(gap)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
