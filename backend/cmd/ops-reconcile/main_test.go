package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/opsreconcile"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestResolveExecutionMode(t *testing.T) {
	t.Parallel()

	mode, err := resolveExecutionMode(false, true, false, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeDryRun, mode)

	mode, err = resolveExecutionMode(true, true, false, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeDryRun, mode)

	mode, err = resolveExecutionMode(false, true, true, false)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeApply, mode)

	mode, err = resolveExecutionMode(false, true, false, true)
	require.NoError(t, err)
	require.Equal(t, opsreconcile.ModeRollback, mode)

	_, err = resolveExecutionMode(false, true, true, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "mutually exclusive")

	_, err = resolveExecutionMode(true, true, true, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot be combined")

	_, err = resolveExecutionMode(true, false, false, false)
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

	// Invalid run-id
	err = runCLI(context.Background(), []string{
		"merge-group",
		"--dsn", "postgres://example",
		"--run-id", "INVALID-RUN!",
		"--source-group-id", "101",
		"--target-group-id", "102",
	}, deps, &stdout, &stderr)
	require.ErrorIs(t, err, opsreconcile.ErrInvalidRunID)
}

func TestCLI_RepriceRefundEnvFallbackAndJSONOutput(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
	mock.ExpectQuery(`FROM usage_logs ul`).
		WillReturnRows(sqlmock.NewRows([]string{"total", "eligible", "sub", "team", "subsite", "nonpos"}).
			AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
	mock.ExpectRollback()

	var gotDSN string
	deps := cliDeps{
		openDB: func(dsn string) (*sql.DB, error) {
			gotDSN = dsn
			return db, nil
		},
		openRedis: func(addr, password string, dbIdx int) (redis.UniversalClient, error) {
			t.Fatal("dry-run must not connect to Redis")
			return nil, nil
		},
		getenv: func(k string) string {
			switch k {
			case "DATABASE_DSN":
				return "postgres://user:pass@127.0.0.1:5432/sub2api?sslmode=disable"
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
	mock.ExpectQuery(`SELECT set_config\('lock_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("5000ms"))
	mock.ExpectQuery(`SELECT set_config\('statement_timeout'`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("60000ms"))
	for _, suffix := range []string{"meta", "api_keys", "routes", "allowed", "account_groups", "group"} {
		mock.ExpectExec(`CREATE TABLE IF NOT EXISTS ops_merge_` + runID + `_` + suffix).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectQuery(`FROM ops_merge_` + runID + `_meta`).
		WithArgs(runID).
		WillReturnRows(sqlmock.NewRows([]string{"src", "tgt", "status"}).AddRow(int64(101), int64(102), "applied"))
	mock.ExpectRollback()

	deps := cliDeps{
		openDB: func(dsn string) (*sql.DB, error) { return db, nil },
		openRedis: func(addr, password string, dbIdx int) (redis.UniversalClient, error) {
			return redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: dbIdx}), nil
		},
		getenv: func(k string) string { return "" },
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
	require.Contains(t, stdout.String(), "workflow=merge-group")
	require.Contains(t, stdout.String(), "already_applied=true")
	require.NoError(t, mock.ExpectationsWereMet())
}
