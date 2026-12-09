package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/opsreconcile"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestResolveExecutionMode(t *testing.T) {
	t.Parallel()

	mode, err := resolveExecutionMode(false, true, false, false, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeDryRun, mode)

	mode, err = resolveExecutionMode(true, true, false, false, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeDryRun, mode)

	mode, err = resolveExecutionMode(false, true, true, false, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeApply, mode)

	mode, err = resolveExecutionMode(false, true, false, true, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeRollback, mode)

	mode, err = resolveExecutionMode(false, true, false, false, true)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeSyncRedisOnly, mode)

	_, err = resolveExecutionMode(false, true, true, true, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "mutually exclusive")

	_, err = resolveExecutionMode(false, true, true, false, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "mutually exclusive")

	_, err = resolveExecutionMode(true, true, false, false, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot be combined")

	_, err = resolveExecutionMode(true, false, false, false, false)
	require.Error(t, err)
}

func TestCLI_UsageAndValidationErrors(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	deps := cliDeps{getenv: func(string) string { return "" }}

	err := runCLI(context.Background(), nil, deps, &stdout, &stderr)
	require.Error(t, err)
	require.Contains(t, err.Error(), "subcommand required")

	err = runCLI(context.Background(), []string{"help"}, deps, &stdout, &stderr)
	require.NoError(t, err)
	require.Contains(t, stdout.String(), "reprice-refund")
	require.Contains(t, stdout.String(), "merge-group")

	err = runCLI(context.Background(), []string{"unknown"}, deps, &stdout, &stderr)
	require.Error(t, err)

	// Missing DSN
	err = runCLI(context.Background(), []string{
		"reprice-refund",
		"--run-id", "test_01",
		"--group-id", "101",
		"--from-rate", "2.0",
		"--to-rate", "1.0",
		"--since", "2026-06-01T00:00:00Z",
		"--until", "2026-06-01T01:00:00Z",
	}, deps, &stdout, &stderr)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--dsn")

	// Reject >4 decimal rate precision early
	err = runCLI(context.Background(), []string{
		"reprice-refund",
		"--dsn", "postgres://example",
		"--run-id", "test_01",
		"--group-id", "101",
		"--from-rate", "2.00001",
		"--to-rate", "1.0",
		"--since", "2026-06-01T00:00:00Z",
		"--until", "2026-06-01T01:00:00Z",
	}, deps, &stdout, &stderr)
	require.Error(t, err)
	require.Contains(t, err.Error(), "4 decimal")

	// --sync-redis-only requires --redis-addr
	err = runCLI(context.Background(), []string{
		"reprice-refund",
		"--dsn", "postgres://example",
		"--run-id", "test_01",
		"--sync-redis-only",
	}, deps, &stdout, &stderr)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--redis-addr")

	// Invalid run-id
	err = runCLI(context.Background(), []string{
		"merge-group",
		"--dsn", "postgres://example",
		"--run-id", "INVALID-RUN!",
		"--source-group-id", "101",
		"--target-group-id", "102",
	}, deps, &stdout, &stderr)
	require.ErrorIs(t, err, opsreconcile.ErrInvalidRunID)

	// Invalid schema
	err = runCLI(context.Background(), []string{
		"merge-group",
		"--dsn", "postgres://example",
		"--schema", "bad-schema!",
		"--run-id", "ok_01",
		"--source-group-id", "101",
		"--target-group-id", "102",
	}, deps, &stdout, &stderr)
	require.ErrorIs(t, err, opsreconcile.ErrInvalidSchema)
}

func TestCLI_RepriceRefundEnvFallbackSchemaAndJSONOutput(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL search_path = "custom_app", pg_catalog`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
	mock.ExpectQuery(`FROM "custom_app"\."usage_logs" ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
			AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
	mock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
		WithArgs(`"custom_app"."ops_refund_cli_json_01_meta"`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectRollback()

	var gotDSN string
	deps := cliDeps{
		openDB: func(dsn string) (*sql.DB, error) {
			gotDSN = dsn
			return db, nil
		},
		openRedis: func(addr, password string, dbIdx int, enableTLS bool) (redis.UniversalClient, error) {
			t.Fatal("dry-run must not connect to Redis")
			return nil, nil
		},
		getenv: func(k string) string {
			switch k {
			case "DATABASE_DSN":
				return "postgres://user:pass@127.0.0.1:5432/sub2api?sslmode=disable"
			case "OPS_RECONCILE_SCHEMA":
				return "custom_app"
			case "REDIS_ADDR":
				return "127.0.0.1:6379"
			default:
				return ""
			}
		},
	}

	var stdout, stderr bytes.Buffer
	err = runCLI(context.Background(), []string{
		"reprice-refund",
		"--run-id", "cli_json_01",
		"--group-id", "101",
		"--from-rate", "2.0",
		"--to-rate", "1.0",
		"--since", "2026-06-01T00:00:00Z",
		"--until", "2026-06-01T01:00:00Z",
		"--json",
	}, deps, &stdout, &stderr)
	require.NoError(t, err)
	require.Equal(t, "postgres://user:pass@127.0.0.1:5432/sub2api?sslmode=disable", gotDSN)

	var decoded opsreconcile.RepriceRefundReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &decoded))
	require.Equal(t, opsreconcile.ModeDryRun, decoded.Mode)
	require.Equal(t, "custom_app", decoded.Tables.Schema)
	require.True(t, decoded.NoOp)
	require.False(t, decoded.Committed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCLI_MergeGroupApplyWithRedisSync(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	mr := miniredis.RunT(t)

	runID := "cli_mg_01"
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL search_path = "public", pg_catalog`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
	for _, suffix := range []string{"meta", "api_keys", "routes", "allowed", "account_groups", "group"} {
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS "public"\."ops_merge_` + runID + `_` + suffix + `"`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectQuery(`FROM "public"\."ops_merge_` + runID + `_meta"`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "del", "status", "synced"}).
			AddRow(int64(101), int64(102), false, "applied", time.Now().UTC()))
	mock.ExpectRollback()

	var gotPassword string
	var gotTLS bool
	deps := cliDeps{
		openDB: func(dsn string) (*sql.DB, error) { return db, nil },
		openRedis: func(addr, password string, dbIdx int, enableTLS bool) (redis.UniversalClient, error) {
			gotPassword = password
			gotTLS = enableTLS
			return redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: dbIdx}), nil
		},
		getenv: func(k string) string {
			if k == "REDIS_PASSWORD" {
				return "  exact-pass-with-spaces  "
			}
			return ""
		},
	}

	var stdout, stderr bytes.Buffer
	err = runCLI(context.Background(), []string{
		"merge-group",
		"--dsn", "postgres://127.0.0.1:5432/sub2api",
		"--redis-addr", mr.Addr(),
		"--run-id", runID,
		"--source-group-id", "101",
		"--target-group-id", "102",
		"--apply",
	}, deps, &stdout, &stderr)
	require.NoError(t, err)
	require.Equal(t, "  exact-pass-with-spaces  ", gotPassword, "REDIS_PASSWORD must not be TrimSpace'd")
	require.False(t, gotTLS, "loopback Redis stays plaintext unless --redis-tls is set")
	require.Contains(t, stdout.String(), "workflow=merge-group")
	require.Contains(t, stdout.String(), "already_applied=true")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCLI_RedisTransportSecurityAndTLSConfig(t *testing.T) {
	t.Parallel()

	// Loopback addresses stay plaintext by default even with credentials.
	for _, addr := range []string{"127.0.0.1:6379", "localhost:6379", "[::1]:6379"} {
		require.True(t, isLoopbackRedisAddr(addr), "expected loopback for %q", addr)
		require.NoError(t, validateRedisTransportSecurity(addr, "secret", false, false))
	}

	// Non-loopback + credentials without TLS or explicit opt-in -> rejected (CWE-319).
	require.False(t, isLoopbackRedisAddr("redis.example.com:6379"))
	err := validateRedisTransportSecurity("redis.example.com:6379", "secret", false, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--redis-tls")
	require.Contains(t, err.Error(), "--redis-allow-plaintext")

	// Non-loopback + credentials with TLS enabled -> allowed, configures TLS 1.2 + ServerName.
	require.NoError(t, validateRedisTransportSecurity("redis.example.com:6379", "secret", true, false))
	opts := buildRedisOptions("redis.example.com:6379", "secret", 2, true)
	require.NotNil(t, opts.TLSConfig)
	require.Equal(t, uint16(tls.VersionTLS12), opts.TLSConfig.MinVersion)
	require.Equal(t, "redis.example.com", opts.TLSConfig.ServerName)

	// Non-loopback + credentials with explicit plaintext opt-in -> allowed.
	require.NoError(t, validateRedisTransportSecurity("redis.example.com:6379", "secret", false, true))

	// CLI end-to-end: rejects non-loopback credentialed plaintext Redis via env.
	var stdout, stderr bytes.Buffer
	err = runCLI(context.Background(), []string{
		"reprice-refund",
		"--dsn", "postgres://127.0.0.1:5432/sub2api",
		"--run-id", "tls_guard_01",
		"--sync-redis-only",
	}, cliDeps{
		getenv: func(k string) string {
			switch k {
			case "REDIS_ADDR":
				return "redis.example.com:6379"
			case "REDIS_PASSWORD":
				return "secret"
			default:
				return ""
			}
		},
	}, &stdout, &stderr)
	require.Error(t, err)
	require.Contains(t, err.Error(), "plaintext")

	// CLI end-to-end: --dry-run skips Redis transport validation (never connects to Redis).
	dryDB, dryMock, err := sqlmock.New()
	require.NoError(t, err)
	dryMock.ExpectBegin()
	dryMock.ExpectExec(`SET LOCAL search_path = "public", pg_catalog`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	dryMock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	dryMock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
	dryMock.ExpectQuery(`FROM "public"\."usage_logs" ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "bonus", "subsite", "nonpos"}).
			AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
	dryMock.ExpectQuery(`SELECT to_regclass\(\$1\) IS NOT NULL`).
		WithArgs(`"public"."ops_refund_dry_skip_redis_meta"`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	dryMock.ExpectRollback()

	stdout.Reset()
	stderr.Reset()
	err = runCLI(context.Background(), []string{
		"reprice-refund",
		"--dsn", "postgres://127.0.0.1:5432/sub2api",
		"--run-id", "dry_skip_redis",
		"--group-id", "101",
		"--from-rate", "2.0",
		"--to-rate", "1.0",
		"--since", "2026-06-01T00:00:00Z",
		"--until", "2026-06-01T01:00:00Z",
	}, cliDeps{
		openDB: func(string) (*sql.DB, error) { return dryDB, nil },
		openRedis: func(string, string, int, bool) (redis.UniversalClient, error) {
			t.Fatal("dry-run must not open Redis")
			return nil, nil
		},
		getenv: func(k string) string {
			switch k {
			case "REDIS_ADDR":
				return "redis.example.com:6379"
			case "REDIS_PASSWORD":
				return "secret"
			default:
				return ""
			}
		},
	}, &stdout, &stderr)
	require.NoError(t, err)
	require.NoError(t, dryMock.ExpectationsWereMet())
}
