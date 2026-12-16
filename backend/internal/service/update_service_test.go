//go:build unit

package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type updateServiceCacheStub struct {
	data string
}

func (s *updateServiceCacheStub) GetUpdateInfo(context.Context) (string, error) {
	if s.data == "" {
		return "", errors.New("cache miss")
	}
	return s.data, nil
}

func (s *updateServiceCacheStub) SetUpdateInfo(_ context.Context, data string, _ time.Duration) error {
	s.data = data
	return nil
}

type updateServiceGitHubClientStub struct {
	release        *GitHubRelease
	recentReleases []*GitHubRelease
	recentErr      error
	downloadFn     func(ctx context.Context, url, dest string, maxSize int64) error
	checksumFn     func(ctx context.Context, url string) ([]byte, error)
	downloadCalls  int
	checksumCalls  int
}

func (s *updateServiceGitHubClientStub) FetchLatestRelease(context.Context, string) (*GitHubRelease, error) {
	return s.release, nil
}

func (s *updateServiceGitHubClientStub) FetchRecentReleases(context.Context, string, int) ([]*GitHubRelease, error) {
	return s.recentReleases, s.recentErr
}

func (s *updateServiceGitHubClientStub) DownloadFile(ctx context.Context, url, dest string, maxSize int64) error {
	s.downloadCalls++
	if s.downloadFn != nil {
		return s.downloadFn(ctx, url, dest, maxSize)
	}
	panic("DownloadFile should not be called when no update is available")
}

func (s *updateServiceGitHubClientStub) FetchChecksumFile(ctx context.Context, url string) ([]byte, error) {
	s.checksumCalls++
	if s.checksumFn != nil {
		return s.checksumFn(ctx, url)
	}
	panic("FetchChecksumFile should not be called when no update is available")
}

func TestUpdateServicePerformUpdateNoUpdateReturnsSentinel(t *testing.T) {
	svc := NewUpdateService(
		&updateServiceCacheStub{},
		&updateServiceGitHubClientStub{
			release: &GitHubRelease{
				TagName: "v0.1.132",
				Name:    "v0.1.132",
			},
		},
		"0.1.132",
		"release",
	)

	err := svc.PerformUpdate(context.Background())

	require.Error(t, err)
	require.True(t, errors.Is(err, ErrNoUpdateAvailable))
	require.ErrorIs(t, err, ErrNoUpdateAvailable)
}

func TestUpdateServiceDisabledStrategyRejectsUpdateAndRollback(t *testing.T) {
	t.Setenv("UPDATE_STRATEGY", "disabled")

	svc := NewUpdateService(
		&updateServiceCacheStub{},
		&updateServiceGitHubClientStub{
			release: &GitHubRelease{
				TagName: "v9.9.9",
				Name:    "v9.9.9",
			},
		},
		"0.1.132",
		"release",
	)

	require.ErrorIs(t, svc.PerformUpdate(context.Background()), ErrUpdateDisabled)
	require.ErrorIs(t, svc.Rollback(), ErrUpdateDisabled)
	require.ErrorIs(t, svc.RollbackToVersion(context.Background(), "0.1.131"), ErrUpdateDisabled)
}

func TestUpdateServiceOrchestratedStrategyRequiresConfiguredRunner(t *testing.T) {
	t.Setenv("UPDATE_STRATEGY", "orchestrated")
	t.Setenv("UPDATE_ORCHESTRATOR", "")

	svc := NewUpdateService(
		&updateServiceCacheStub{},
		&updateServiceGitHubClientStub{
			release: &GitHubRelease{
				TagName: "v0.1.133",
				Name:    "v0.1.133",
			},
		},
		"0.1.132",
		"release",
	)

	err := svc.PerformUpdate(context.Background())

	require.ErrorIs(t, err, ErrUpdateOrchestratorMissing)
}

func TestUpdateServiceNeedsRestartDependsOnStrategy(t *testing.T) {
	t.Setenv("UPDATE_STRATEGY", "orchestrated")
	orchestrated := NewUpdateService(&updateServiceCacheStub{}, &updateServiceGitHubClientStub{}, "0.1.132", "release")
	require.False(t, orchestrated.NeedsRestart())

	t.Setenv("UPDATE_STRATEGY", "binary")
	binary := NewUpdateService(&updateServiceCacheStub{}, &updateServiceGitHubClientStub{}, "0.1.132", "release")
	require.True(t, binary.NeedsRestart())
}

func TestNormalizeUpdateErrorPreservesActionableMessage(t *testing.T) {
	err := normalizeUpdateError(errors.New("checksum mismatch for release asset"))

	require.Equal(t, "UPDATE_FAILED", infraerrors.Reason(err))
	require.Equal(t, "checksum mismatch for release asset", infraerrors.Message(err))
}

func TestOrchestratedRollbackRequiresReleaseVersion(t *testing.T) {
	t.Setenv("UPDATE_STRATEGY", "orchestrated")

	svc := NewUpdateService(&updateServiceCacheStub{}, &updateServiceGitHubClientStub{}, "0.1.132", "release")
	err := svc.Rollback()

	require.Equal(t, "ROLLBACK_VERSION_REQUIRED", infraerrors.Reason(err))
}

func newRollbackTestService(current string, releases []*GitHubRelease) *UpdateService {
	return NewUpdateService(
		&updateServiceCacheStub{},
		&updateServiceGitHubClientStub{recentReleases: releases},
		current,
		"release",
	)
}

func TestUpdateServiceListRollbackVersionsFiltersAndCaps(t *testing.T) {
	releases := []*GitHubRelease{
		{TagName: "v0.1.148", PublishedAt: "2026-07-09T00:00:00Z"},                       // newer than current: excluded
		{TagName: "v0.1.147", PublishedAt: "2026-07-08T00:00:00Z"},                       // current: excluded
		{TagName: "v0.1.146-rc1", PublishedAt: "2026-07-07T12:00:00Z", Prerelease: true}, // prerelease: excluded
		{TagName: "v0.1.146", PublishedAt: "2026-07-07T00:00:00Z"},
		{TagName: "v0.1.145", PublishedAt: "2026-07-06T00:00:00Z", Draft: true}, // draft: excluded
		{TagName: "v0.1.144", PublishedAt: "2026-07-05T00:00:00Z"},
		{TagName: "v0.1.144", PublishedAt: "2026-07-05T00:00:00Z"}, // duplicate: excluded
		{TagName: "v0.1.143", PublishedAt: "2026-07-04T00:00:00Z"},
		{TagName: "v0.1.142", PublishedAt: "2026-07-03T00:00:00Z"}, // beyond cap of 3: excluded
	}
	svc := newRollbackTestService("0.1.147", releases)

	versions, err := svc.ListRollbackVersions(context.Background())

	require.NoError(t, err)
	require.Len(t, versions, 3)
	require.Equal(t, "0.1.146", versions[0].Version)
	require.Equal(t, "0.1.144", versions[1].Version)
	require.Equal(t, "0.1.143", versions[2].Version)
}

func TestUpdateServiceListRollbackVersionsSortsUnorderedInput(t *testing.T) {
	releases := []*GitHubRelease{
		{TagName: "v0.1.144"},
		{TagName: "v0.1.146"},
		{TagName: "v0.1.145"},
	}
	svc := newRollbackTestService("0.1.147", releases)

	versions, err := svc.ListRollbackVersions(context.Background())

	require.NoError(t, err)
	require.Len(t, versions, 3)
	require.Equal(t, "0.1.146", versions[0].Version)
	require.Equal(t, "0.1.145", versions[1].Version)
	require.Equal(t, "0.1.144", versions[2].Version)
}

func TestUpdateServiceListRollbackVersionsEmptyWhenNoneOlder(t *testing.T) {
	releases := []*GitHubRelease{
		{TagName: "v0.1.147"},
		{TagName: "v0.1.148"},
	}
	svc := newRollbackTestService("0.1.147", releases)

	versions, err := svc.ListRollbackVersions(context.Background())

	require.NoError(t, err)
	require.Empty(t, versions)
}

func TestUpdateServiceListRollbackVersionsPropagatesFetchError(t *testing.T) {
	svc := NewUpdateService(
		&updateServiceCacheStub{},
		&updateServiceGitHubClientStub{recentErr: errors.New("github unavailable")},
		"0.1.147",
		"release",
	)

	_, err := svc.ListRollbackVersions(context.Background())

	require.Error(t, err)
	require.Contains(t, err.Error(), "github unavailable")
}

func TestUpdateServiceRollbackToVersionRejectsDisallowedTargets(t *testing.T) {
	releases := []*GitHubRelease{
		{TagName: "v0.1.148"},
		{TagName: "v0.1.147"},
		{TagName: "v0.1.146"},
		{TagName: "v0.1.145"},
		{TagName: "v0.1.144"},
		{TagName: "v0.1.143"},
		{TagName: "v0.1.142"},
	}
	svc := newRollbackTestService("0.1.147", releases)

	for _, target := range []string{
		"",         // empty
		"0.1.147",  // current version
		"v0.1.147", // current version with prefix
		"0.1.148",  // newer than current
		"0.1.142",  // older than the 3 most recent
		"9.9.9",    // nonexistent
	} {
		err := svc.RollbackToVersion(context.Background(), target)
		require.ErrorIs(t, err, ErrRollbackVersionNotAllowed, "target %q should be rejected", target)
	}
}

func TestUpdateServiceRollbackToVersionAcceptsVPrefix(t *testing.T) {
	// No platform asset in the release: the target passes the allowlist check
	// and fails later at asset lookup, proving the version itself was accepted.
	releases := []*GitHubRelease{
		{TagName: "v0.1.147"},
		{TagName: "v0.1.146"},
	}
	svc := newRollbackTestService("0.1.147", releases)

	err := svc.RollbackToVersion(context.Background(), "v0.1.146")

	require.Error(t, err)
	require.NotErrorIs(t, err, ErrRollbackVersionNotAllowed)
	require.Contains(t, err.Error(), "no compatible release found")
}

func testStartupDatabaseConfig() config.DatabaseConfig {
	return config.DatabaseConfig{
		Host:          "db.internal",
		Port:          5432,
		User:          "sub2api",
		Password:      "top-secret-db-pass",
		DBName:        "sub2api",
		SSLMode:       "require",
		MigrationMode: config.DatabaseMigrationModeValidate,
	}
}

func newMigrationTestUpdateService(backupFn UpdateBackupDumper) *UpdateService {
	dbCfg := testStartupDatabaseConfig()
	return &UpdateService{
		migrationMode:            config.DatabaseMigrationModeValidate,
		databaseConfig:           dbCfg,
		databaseConfigConfigured: true,
		loadDatabaseConfig: func() (config.DatabaseConfig, error) {
			return dbCfg, nil
		},
		backupDatabase: backupFn,
	}
}

func writeFakeReleaseTarGz(t *testing.T, destPath string, binaryContent []byte) {
	t.Helper()
	f, err := os.Create(destPath)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: "sub2api",
		Mode: 0o755,
		Size: int64(len(binaryContent)),
	}
	require.NoError(t, tw.WriteHeader(hdr))
	_, err = tw.Write(binaryContent)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
}

func platformAssetName(version string) string {
	return fmt.Sprintf("sub2api_%s_%s_%s.tar.gz", version, runtime.GOOS, runtime.GOARCH)
}

func TestUpdateServiceValidateModeRejectsMissingChecksumsOnUpgrade(t *testing.T) {
	t.Setenv("UPDATE_STRATEGY", "binary")
	assetName := platformAssetName("2.5.12")
	client := &updateServiceGitHubClientStub{
		release: &GitHubRelease{
			TagName: "v2.5.12",
			Name:    "v2.5.12",
			Assets: []GitHubAsset{
				{
					Name:               assetName,
					BrowserDownloadURL: "https://github.com/kiss-kedaya/sub2api/releases/download/v2.5.12/" + assetName,
				},
			},
		},
	}
	svc := NewUpdateService(&updateServiceCacheStub{}, client, "2.5.11", "release")
	svc.migrationMode = config.DatabaseMigrationModeValidate
	svc.databaseConfig = testStartupDatabaseConfig()
	svc.databaseConfigConfigured = true

	err := svc.PerformUpdate(context.Background())
	require.ErrorContains(t, err, "release checksums are required before running database migrations")
	require.Zero(t, client.downloadCalls, "must reject before downloading unverified archive")
}

func TestUpdateServiceRollbackToVersionAllowedWithoutChecksumsInValidateMode(t *testing.T) {
	runtimeDir := t.TempDir()
	targetBin := filepath.Join(runtimeDir, "sub2api-runtime")
	require.NoError(t, os.WriteFile(targetBin, []byte("old-binary"), 0o755))

	t.Setenv("UPDATE_STRATEGY", "runtime")
	t.Setenv("UPDATE_RUNTIME_BINARY_PATH", targetBin)

	assetName := platformAssetName("2.5.10")
	client := &updateServiceGitHubClientStub{
		recentReleases: []*GitHubRelease{
			{
				TagName: "v2.5.10",
				Name:    "v2.5.10",
				Assets: []GitHubAsset{
					{
						Name:               assetName,
						BrowserDownloadURL: "https://github.com/kiss-kedaya/sub2api/releases/download/v2.5.10/" + assetName,
					},
				},
			},
		},
		downloadFn: func(ctx context.Context, _ string, dest string, _ int64) error {
			_, hasDeadline := ctx.Deadline()
			require.True(t, hasDeadline, "download context must carry sub-budget deadline")
			writeFakeReleaseTarGz(t, dest, []byte("rolled-back-binary"))
			return nil
		},
	}

	svc := NewUpdateService(&updateServiceCacheStub{}, client, "2.5.11", "release")
	svc.migrationMode = config.DatabaseMigrationModeValidate
	svc.databaseConfig = testStartupDatabaseConfig()
	svc.databaseConfigConfigured = true

	require.NoError(t, svc.RollbackToVersion(context.Background(), "2.5.10"))
	require.Equal(t, 1, client.downloadCalls)

	got, err := os.ReadFile(targetBin)
	require.NoError(t, err)
	require.Equal(t, "rolled-back-binary", string(got))

	backupGot, err := os.ReadFile(targetBin + ".backup")
	require.NoError(t, err)
	require.Equal(t, "old-binary", string(backupGot))
}

func TestUpdateServiceZeroPendingMigrationsSkipsBackupAndMigrate(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	backedUp := false
	svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
		backedUp = true
		return io.NopCloser(strings.NewReader("SELECT 1;")), nil
	})

	var steps []string
	err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, flag string, capture bool) ([]byte, error) {
		steps = append(steps, flag)
		require.True(t, capture, "initial -check-migrations must capture bounded output")
		return nil, nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"-check-migrations"}, steps)
	require.False(t, backedUp, "0 pending migrations must skip backup")
}

func TestUpdateServicePreparesPendingMigrations(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	ctx := context.Background()
	var steps []string
	var captures []bool
	dumpClosed := false

	svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
		steps = append(steps, "backup")
		return &updateBackupTrackingReadCloser{
			Reader: strings.NewReader("SELECT 1;"),
			onClose: func() error {
				dumpClosed = true
				return nil
			},
		}, nil
	})

	err := svc.prepareMigrationWith(ctx, t.TempDir(), func(runCtx context.Context, flag string, capture bool) ([]byte, error) {
		steps = append(steps, flag)
		captures = append(captures, capture)
		_, hasDeadline := runCtx.Deadline()
		require.True(t, hasDeadline, "migration command %s must carry a bounded timeout", flag)
		if len(steps) == 1 {
			return []byte("database has 2 pending migration(s): 468_notx.sql, 469_notx.sql"), errors.New("exit status 1")
		}
		if flag == "-migrate-only" {
			require.True(t, dumpClosed, "dump (and PG advisory lock) must be closed strictly before -migrate-only")
			files, globErr := filepath.Glob(filepath.Join(dataDir, "update-backups", "sub2api-before-update-*.sql.gz"))
			require.NoError(t, globErr)
			require.Len(t, files, 1)
			file, openErr := os.Open(files[0])
			require.NoError(t, openErr)
			defer func() { _ = file.Close() }()
			archive, gzErr := gzip.NewReader(file)
			require.NoError(t, gzErr)
			defer func() { _ = archive.Close() }()
			dump, readErr := io.ReadAll(archive)
			require.NoError(t, readErr)
			require.Equal(t, "SELECT 1;", string(dump))
		}
		return nil, nil
	})

	require.NoError(t, err)
	require.Equal(t, []string{"-check-migrations", "backup", "-migrate-only", "-check-migrations"}, steps)
	require.Equal(t, []bool{true, false, false}, captures, "only initial -check-migrations should buffer output")
}

type updateBackupTrackingReadCloser struct {
	io.Reader
	onClose func() error
}

func (r *updateBackupTrackingReadCloser) Close() error {
	if r.onClose != nil {
		return r.onClose()
	}
	return nil
}

func TestUpdateServiceSkipsMigrationWhenPreparationFails(t *testing.T) {
	for _, tc := range []struct {
		name        string
		checkOutput string
		backupCfg   config.BackupConfig
		wantBackup  bool
		wantError   string
	}{
		{
			name:        "checksum mismatch",
			checkOutput: "migration checksum mismatch",
			wantError:   "check target version's database migrations",
		},
		{
			name:        "backup failed",
			checkOutput: "database has 1 pending migration(s): 468_notx.sql",
			wantBackup:  true,
			wantError:   "back up database before updating",
		},
		{
			name:        "invalid age recipient fails before acquiring backup lock",
			checkOutput: "database has 1 pending migration(s): 468_notx.sql",
			backupCfg:   config.BackupConfig{AgeRecipients: []string{"invalid-recipient"}},
			wantBackup:  false,
			wantError:   "back up database before updating",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATA_DIR", t.TempDir())
			backedUp := false
			svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
				backedUp = true
				return nil, errors.New("pg_dump failed")
			})
			svc.backupConfig = tc.backupCfg
			err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, flag string, _ bool) ([]byte, error) {
				require.Equal(t, "-check-migrations", flag)
				return []byte(tc.checkOutput), errors.New("exit status 1")
			})
			require.ErrorContains(t, err, tc.wantError)
			require.Equal(t, tc.wantBackup, backedUp)
		})
	}
}

func TestUpdateServiceRetainsBackupWhenTargetMigrationFails(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("SELECT 1;")), nil
	})
	var steps []string
	err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, flag string, _ bool) ([]byte, error) {
		steps = append(steps, flag)
		if flag == "-check-migrations" {
			return []byte("database has 1 pending migration(s): 468_notx.sql"), errors.New("exit status 1")
		}
		return nil, errors.New("target migration failed")
	})
	require.Equal(t, []string{"-check-migrations", "-migrate-only"}, steps)
	require.ErrorContains(t, err, "apply target version's database migrations")
	backups, err := filepath.Glob(filepath.Join(dataDir, "update-backups", "sub2api-before-update-*.sql.gz"))
	require.NoError(t, err)
	require.Len(t, backups, 1)
}

func TestUpdateServiceRejectsDriftedDatabaseConfig(t *testing.T) {
	startup := testStartupDatabaseConfig()

	for _, tc := range []struct {
		name   string
		mutate func(*config.DatabaseConfig)
	}{
		{"host changed", func(c *config.DatabaseConfig) { c.Host = "new-db.internal" }},
		{"port changed", func(c *config.DatabaseConfig) { c.Port = 5433 }},
		{"user changed", func(c *config.DatabaseConfig) { c.User = "other_user" }},
		{"password changed", func(c *config.DatabaseConfig) { c.Password = "rotated-secret-pass" }},
		{"dbname changed", func(c *config.DatabaseConfig) { c.DBName = "sub2api_v2" }},
		{"sslmode changed", func(c *config.DatabaseConfig) { c.SSLMode = "disable" }},
		{"migration_mode changed", func(c *config.DatabaseConfig) { c.MigrationMode = config.DatabaseMigrationModeApply }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drifted := startup
			tc.mutate(&drifted)

			runCalled := false
			backedUp := false
			svc := &UpdateService{
				migrationMode:            config.DatabaseMigrationModeValidate,
				databaseConfig:           startup,
				databaseConfigConfigured: true,
				loadDatabaseConfig: func() (config.DatabaseConfig, error) {
					return drifted, nil
				},
				backupDatabase: func(context.Context) (io.ReadCloser, error) {
					backedUp = true
					return io.NopCloser(strings.NewReader("SELECT 1;")), nil
				},
			}

			err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, _ string, _ bool) ([]byte, error) {
				runCalled = true
				return nil, nil
			})
			require.ErrorContains(t, err, "database configuration changed since service startup")
			require.ErrorContains(t, err, "restart the service")
			require.NotContains(t, err.Error(), startup.Password)
			require.NotContains(t, err.Error(), drifted.Password)
			require.False(t, runCalled)
			require.False(t, backedUp)
		})
	}

	t.Run("TOCTOU drift detected right before -migrate-only preserves backup", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)

		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeCfg := func(password string) {
			require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf(
				"database:\n  host: %s\n  port: %d\n  user: %s\n  password: %q\n  dbname: %s\n  sslmode: %s\n  migration_mode: %s\n",
				startup.Host, startup.Port, startup.User, password, startup.DBName, startup.SSLMode, startup.MigrationMode,
			)), 0o600))
		}
		writeCfg(startup.Password)
		t.Setenv("CONFIG_FILE", cfgPath)
		for _, k := range []string{"DATABASE_HOST", "DATABASE_PORT", "DATABASE_USER", "DATABASE_PASSWORD", "DATABASE_DBNAME", "DATABASE_SSLMODE", "DATABASE_MIGRATION_MODE"} {
			t.Setenv(k, "")
		}

		svc := &UpdateService{
			migrationMode:            config.DatabaseMigrationModeValidate,
			databaseConfig:           startup,
			databaseConfigConfigured: true,
			loadDatabaseConfig:       config.LoadCurrentDatabaseConfig,
			backupDatabase: func(context.Context) (io.ReadCloser, error) {
				// Simulate operator mutating config.yaml while pg_dump runs.
				writeCfg("mutated-during-pg-dump")
				return io.NopCloser(strings.NewReader("SELECT 1;")), nil
			},
		}

		var steps []string
		err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, flag string, _ bool) ([]byte, error) {
			steps = append(steps, flag)
			return []byte("database has 1 pending migration(s): 468_notx.sql"), errors.New("exit status 1")
		})
		require.ErrorContains(t, err, "database configuration changed since service startup")
		require.NotContains(t, err.Error(), "mutated-during-pg-dump")
		require.Equal(t, []string{"-check-migrations"}, steps, "-migrate-only must not run after mid-backup config drift")
		backups, globErr := filepath.Glob(filepath.Join(dataDir, "update-backups", "sub2api-before-update-*.sql.gz"))
		require.NoError(t, globErr)
		require.Len(t, backups, 1)
	})

	t.Run("fails closed when startup database config is unconfigured", func(t *testing.T) {
		svc := &UpdateService{migrationMode: config.DatabaseMigrationModeValidate}
		err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, _ string, _ bool) ([]byte, error) {
			t.Fatal("command must not run when startup DB config is unconfigured")
			return nil, nil
		})
		require.ErrorContains(t, err, "startup database configuration is unavailable")
	})

	t.Run("fails closed when disk config reload fails", func(t *testing.T) {
		svc := newMigrationTestUpdateService(nil)
		svc.loadDatabaseConfig = func() (config.DatabaseConfig, error) {
			return config.DatabaseConfig{}, errors.New("yaml syntax error near secret-value")
		}
		err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, _ string, _ bool) ([]byte, error) {
			t.Fatal("command must not run when config reload fails")
			return nil, nil
		})
		require.ErrorContains(t, err, "unable to verify current database configuration")
		require.NotContains(t, err.Error(), "secret-value")
	})
}

func TestPinDatabaseEnvReplacesExistingKeysCaseInsensitivelyAndOmitsEmptyPassword(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"database_host=stale-host",
		"DATABASE_PORT=9999",
		"DATABASE_USER=stale-user",
		"DATABASE_PASSWORD=stale-secret",
		"DATABASE_DBNAME=stale-db",
		"DATABASE_SSLMODE=disable",
		"DATABASE_MIGRATION_MODE=apply",
		"KEEP_ME=ok",
	}

	pinned := pinDatabaseEnv(base, config.DatabaseConfig{
		Host:          "db.prod",
		Port:          5432,
		User:          "sub2api",
		Password:      "pinned-pass",
		DBName:        "sub2api",
		SSLMode:       "verify-full",
		MigrationMode: config.DatabaseMigrationModeValidate,
	})
	require.Contains(t, pinned, "PATH=/usr/bin")
	require.Contains(t, pinned, "KEEP_ME=ok")
	require.Contains(t, pinned, "DATABASE_HOST=db.prod")
	require.Contains(t, pinned, "DATABASE_PORT=5432")
	require.Contains(t, pinned, "DATABASE_USER=sub2api")
	require.Contains(t, pinned, "DATABASE_PASSWORD=pinned-pass")
	require.Contains(t, pinned, "DATABASE_DBNAME=sub2api")
	require.Contains(t, pinned, "DATABASE_SSLMODE=verify-full")
	require.Contains(t, pinned, "DATABASE_MIGRATION_MODE=validate")
	require.NotContains(t, pinned, "database_host=stale-host")
	require.NotContains(t, pinned, "DATABASE_PASSWORD=stale-secret")

	// When startup password is empty, stale DATABASE_PASSWORD is stripped and no empty var is appended.
	noPass := pinDatabaseEnv(base, config.DatabaseConfig{
		Host:          "db.prod",
		Port:          5432,
		User:          "sub2api",
		Password:      "",
		DBName:        "sub2api",
		SSLMode:       "prefer",
		MigrationMode: config.DatabaseMigrationModeValidate,
	})
	for _, entry := range noPass {
		require.False(t, strings.HasPrefix(strings.ToUpper(entry), "DATABASE_PASSWORD="), "empty startup password must not emit DATABASE_PASSWORD: %s", entry)
	}
}

func TestUpdateServiceRejectsInsufficientDeadlineBeforeBackupAndBeforeMigrate(t *testing.T) {
	t.Run("insufficient remaining deadline before backup aborts immediately", func(t *testing.T) {
		t.Setenv("DATA_DIR", t.TempDir())
		now := time.Now()
		ctx, cancel := context.WithDeadline(context.Background(), now.Add(4*time.Minute))
		defer cancel()

		backedUp := false
		svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
			backedUp = true
			return io.NopCloser(strings.NewReader("SELECT 1;")), nil
		})
		svc.minMigrationBudget = 5 * time.Minute
		svc.now = func() time.Time { return now }

		var steps []string
		err := svc.prepareMigrationWith(ctx, t.TempDir(), func(_ context.Context, flag string, _ bool) ([]byte, error) {
			steps = append(steps, flag)
			return []byte("database has 1 pending migration(s): 468_notx.sql"), errors.New("exit status 1")
		})
		require.ErrorContains(t, err, "insufficient remaining update timeout budget before database backup and migration")
		require.Equal(t, []string{"-check-migrations"}, steps)
		require.False(t, backedUp)
	})

	t.Run("backup budget is clamped and insufficient remaining deadline before -migrate-only aborts preserving backup", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)
		baseTime := time.Now()
		current := baseTime
		// Total remaining = 8m, minMigrationBudget = 5m, backupTimeout = 6m -> backupCtx must be clamped to 3m!
		deadline := baseTime.Add(8 * time.Minute)
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		defer cancel()

		var observedBackupBudget time.Duration
		svc := newMigrationTestUpdateService(func(backupCtx context.Context) (io.ReadCloser, error) {
			backupDeadline, ok := backupCtx.Deadline()
			require.True(t, ok)
			observedBackupBudget = backupDeadline.Sub(baseTime)
			// Advance clock so after backup sync only 4m30s (< 5m floor) remains.
			current = baseTime.Add(3*time.Minute + 30*time.Second)
			return io.NopCloser(strings.NewReader("SELECT 1;")), nil
		})
		svc.backupTimeout = 6 * time.Minute
		svc.minMigrationBudget = 5 * time.Minute
		svc.now = func() time.Time { return current }

		var steps []string
		err := svc.prepareMigrationWith(ctx, t.TempDir(), func(_ context.Context, flag string, _ bool) ([]byte, error) {
			steps = append(steps, flag)
			return []byte("database has 1 pending migration(s): 468_notx.sql"), errors.New("exit status 1")
		})
		require.ErrorContains(t, err, "insufficient remaining update timeout budget to run migrations safely")
		require.Equal(t, []string{"-check-migrations"}, steps, "-migrate-only must not start without sufficient remaining budget")
		require.InDelta(t, (3 * time.Minute).Seconds(), observedBackupBudget.Seconds(), 2.0, "backup sub-budget must be clamped to remaining - minMigrationBudget")

		backups, globErr := filepath.Glob(filepath.Join(dataDir, "update-backups", "sub2api-before-update-*.sql.gz"))
		require.NoError(t, globErr)
		require.Len(t, backups, 1, "completed backup must be preserved")
	})
}

func TestUpdateServicePrunesOldUpdateBackupsSafely(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	backupDir := filepath.Join(dataDir, "update-backups")
	require.NoError(t, os.MkdirAll(backupDir, 0o700))

	baseTime := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	existingNames := []string{
		"sub2api-before-update-legacy1.sql.gz",                // oldest (#1) -> pruned
		"sub2api-before-update-20261210T000000Z-a.sql.gz",     // (#2) -> pruned
		"sub2api-before-update-20261211T000000Z-b.sql.gz.age", // (#3) -> pruned
		"sub2api-before-update-20261212T000000Z-c.sql.gz",     // (#4) -> kept
		"sub2api-before-update-20261213T000000Z-d.sql.gz.age", // (#5) -> kept
		"sub2api-before-update-20261214T000000Z-e.sql.gz",     // (#6) -> kept
		"sub2api-before-update-20261215T000000Z-f.sql.gz",     // newest existing (#7) -> kept
	}
	for i, name := range existingNames {
		p := filepath.Join(backupDir, name)
		require.NoError(t, os.WriteFile(p, []byte("old"), 0o600))
		ts := baseTime.Add(time.Duration(i) * time.Hour)
		require.NoError(t, os.Chtimes(p, ts, ts))
	}

	// Unrelated operator file and subdirectory with managed-like name must never be deleted.
	manualFile := filepath.Join(backupDir, "operator-manual-backup.sql.gz")
	require.NoError(t, os.WriteFile(manualFile, []byte("keep-me"), 0o600))
	managedLikeDir := filepath.Join(backupDir, "sub2api-before-update-dir.sql.gz")
	require.NoError(t, os.Mkdir(managedLikeDir, 0o700))

	// Optional symlink check (skipped gracefully on Windows environments lacking symlink privilege).
	outsideTarget := filepath.Join(dataDir, "outside-precious.txt")
	require.NoError(t, os.WriteFile(outsideTarget, []byte("precious"), 0o600))
	symlinkPath := filepath.Join(backupDir, "sub2api-before-update-20260101T000000Z-link.sql.gz")
	symlinkCreated := os.Symlink(outsideTarget, symlinkPath) == nil

	svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("SELECT 1;")), nil
	})
	svc.now = func() time.Time { return baseTime.Add(24 * time.Hour) }

	createdPath, err := svc.backupBeforeMigration(context.Background(), t.TempDir())
	require.NoError(t, err)
	require.FileExists(t, createdPath)

	// New backup + 4 newest existing backups = 5 retained; oldest 3 pruned.
	for _, pruned := range existingNames[:3] {
		require.NoFileExists(t, filepath.Join(backupDir, pruned))
	}
	for _, kept := range existingNames[3:] {
		require.FileExists(t, filepath.Join(backupDir, kept))
	}
	require.FileExists(t, manualFile)
	require.DirExists(t, managedLikeDir)
	require.FileExists(t, outsideTarget)
	if symlinkCreated {
		_, lstatErr := os.Lstat(symlinkPath)
		require.NoError(t, lstatErr, "symlink inside update-backups must not be removed or followed")
	}

	// Also confirm keepPath is never deleted even if its mtime is older than all other backups.
	oldTime := baseTime.Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(createdPath, oldTime, oldTime))
	pruneUpdateBackups(backupDir, createdPath, 2)
	require.FileExists(t, createdPath, "newly created backup must never be pruned regardless of mtime")
}

func TestUpdateServiceRejectsUnsafeUpdateBackupsPath(t *testing.T) {
	t.Run("regular file at update-backups path is rejected", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)
		require.NoError(t, os.WriteFile(filepath.Join(dataDir, "update-backups"), []byte("not-a-dir"), 0o600))

		svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
			t.Fatal("backupDatabase must not be called when update-backups path is invalid")
			return nil, nil
		})
		_, err := svc.backupBeforeMigration(context.Background(), t.TempDir())
		require.ErrorContains(t, err, "not a directory")
	})

	t.Run("symlink at update-backups path is rejected", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)
		realDir := t.TempDir()
		linkPath := filepath.Join(dataDir, "update-backups")
		if err := os.Symlink(realDir, linkPath); err != nil {
			t.Skipf("symlink creation unavailable on this host: %v", err)
		}

		svc := newMigrationTestUpdateService(func(context.Context) (io.ReadCloser, error) {
			t.Fatal("backupDatabase must not be called when update-backups is a symlink")
			return nil, nil
		})
		_, err := svc.backupBeforeMigration(context.Background(), t.TempDir())
		require.ErrorContains(t, err, "must not be a symlink")
	})
}

func TestCappedTailBufferBoundsMemoryAndPreservesPendingMessage(t *testing.T) {
	buf := newCappedTailBuffer(updateMigrationOutputCapBytes)
	noise := strings.Repeat("startup log line with verbose details\n", 6000) // > 220 KiB
	_, err := buf.Write([]byte(noise))
	require.NoError(t, err)

	trailer := "2026/12/16 Migration validation failed: database has 3 pending migration(s): 468_notx.sql, 469_notx.sql, 470.sql\n"
	_, err = buf.Write([]byte(trailer))
	require.NoError(t, err)

	got := buf.Bytes()
	require.Equal(t, updateMigrationOutputCapBytes, len(got))
	require.LessOrEqual(t, cap(buf.buf), updateMigrationOutputCapBytes)
	require.True(t, pendingMigrationMessage.Match(got))
	require.True(t, strings.HasSuffix(string(got), trailer))
}
