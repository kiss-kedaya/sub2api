//go:build unit

package repository

import (
	"context"
	"io"
	"os/exec"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestNewUpdateBackupDumper_FullDumpWithLockWaitTimeoutAndIgnoresExcludes(t *testing.T) {
	var captured capturedPgDump
	dumper, mock := newTestPgDumper(t, func(ctx context.Context, name string, args ...string) *exec.Cmd {
		captured.name = name
		captured.args = append([]string(nil), args...)
		captured.cmd = pgDumperHelperCommand(ctx, "success")
		return captured.cmd
	})
	dumper.backup = config.BackupConfig{
		PgDumpPath:       "/opt/pg/bin/pg_dump",
		ExcludeTableData: []string{"public.usage_logs", "public.ops_error_logs"},
	}
	dumper.niceAvailable = always(true)
	expectBackupMigrationLock(mock)
	expectBackupMigrationUnlock(mock)

	reader, err := dumper.dumpWithOptions(context.Background(), nil, pgDumpLockWaitTimeout)
	require.NoError(t, err)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NotEmpty(t, data)
	require.NoError(t, reader.Close())
	require.NoError(t, mock.ExpectationsWereMet())

	require.Equal(t, "/opt/pg/bin/pg_dump", captured.name)
	require.Equal(t, []string{
		"-h", "db.example.test",
		"-p", "5432",
		"-U", "sub2api",
		"-d", "sub2api",
		"--no-owner",
		"--no-acl",
		"--clean",
		"--if-exists",
		"--lock-wait-timeout=30s",
	}, captured.args)
	require.Contains(t, captured.cmd.Env, "PGPASSWORD=secret")
	require.Contains(t, captured.cmd.Env, "PGSSLMODE=require")
}

func TestNewUpdateBackupDumper_ReleasesAdvisoryLockOnLockTimeoutFailure(t *testing.T) {
	dumper, mock := newTestPgDumper(t, func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return stderrHelperCommand(ctx, "lock-timeout", fakePassword())
	})
	expectBackupMigrationLock(mock)
	expectBackupMigrationUnlock(mock)

	reader, err := dumper.dumpWithOptions(context.Background(), nil, pgDumpLockWaitTimeout)
	require.NoError(t, err)
	_, _ = io.ReadAll(reader)
	closeErr := reader.Close()
	require.Error(t, closeErr)
	require.Contains(t, closeErr.Error(), "lock timeout")
	require.NoError(t, mock.ExpectationsWereMet(), "advisory lock must be released on pg_dump failure")
}

func TestNewUpdateBackupDumper_FailsFastOnNilDB(t *testing.T) {
	dumpFn := NewUpdateBackupDumper(newWiringConfig(config.BackupConfig{
		ExcludeTableData: []string{"public.usage_logs"},
	}), nil)

	reader, err := dumpFn(context.Background())
	require.Nil(t, reader)
	require.ErrorContains(t, err, "nil sql db")
}
