//go:build unit

package service

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
}

func (s *updateServiceGitHubClientStub) FetchLatestRelease(context.Context, string) (*GitHubRelease, error) {
	return s.release, nil
}

func (s *updateServiceGitHubClientStub) FetchRecentReleases(context.Context, string, int) ([]*GitHubRelease, error) {
	return s.recentReleases, s.recentErr
}

func (s *updateServiceGitHubClientStub) DownloadFile(context.Context, string, string, int64) error {
	panic("DownloadFile should not be called when no update is available")
}

func (s *updateServiceGitHubClientStub) FetchChecksumFile(context.Context, string) ([]byte, error) {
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

func TestUpdateServicePreparesPendingMigrations(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	ctx := context.Background()
	var steps []string
	svc := &UpdateService{
		backupDatabase: func(context.Context) (io.ReadCloser, error) {
			steps = append(steps, "backup")
			return io.NopCloser(strings.NewReader("SELECT 1;")), nil
		},
	}

	err := svc.prepareMigrationWith(ctx, t.TempDir(), func(_ context.Context, flag string) ([]byte, error) {
		steps = append(steps, flag)
		if len(steps) == 1 {
			return []byte("database has 2 pending migration(s): 468_notx.sql, 469_notx.sql"), errors.New("exit status 1")
		}
		if flag == "-migrate-only" {
			files, err := filepath.Glob(filepath.Join(dataDir, "update-backups", "*.sql.gz"))
			require.NoError(t, err)
			require.Len(t, files, 1)
			file, err := os.Open(files[0])
			require.NoError(t, err)
			defer file.Close()
			archive, err := gzip.NewReader(file)
			require.NoError(t, err)
			defer archive.Close()
			dump, err := io.ReadAll(archive)
			require.NoError(t, err)
			require.Equal(t, "SELECT 1;", string(dump))
		}
		return nil, nil
	})

	require.NoError(t, err)
	require.Equal(t, []string{"-check-migrations", "backup", "-migrate-only", "-check-migrations"}, steps)
}

func TestUpdateServiceSkipsMigrationWhenPreparationFails(t *testing.T) {
	for _, tc := range []struct {
		name        string
		checkOutput string
		wantBackup  bool
		wantError   string
	}{
		{
			name: "checksum mismatch", checkOutput: "migration checksum mismatch",
			wantError: "check target version's database migrations",
		},
		{
			name: "backup failed", checkOutput: "database has 1 pending migration(s): 468_notx.sql",
			wantBackup: true, wantError: "back up database before updating",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATA_DIR", t.TempDir())
			backedUp := false
			svc := &UpdateService{
				backupDatabase: func(context.Context) (io.ReadCloser, error) {
					backedUp = true
					return nil, errors.New("pg_dump failed")
				},
			}
			err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, flag string) ([]byte, error) {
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
	svc := &UpdateService{
		backupDatabase: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("SELECT 1;")), nil
		},
	}
	var steps []string
	err := svc.prepareMigrationWith(context.Background(), t.TempDir(), func(_ context.Context, flag string) ([]byte, error) {
		steps = append(steps, flag)
		if flag == "-check-migrations" {
			return []byte("database has 1 pending migration(s): 468_notx.sql"), errors.New("exit status 1")
		}
		return nil, errors.New("target migration failed")
	})
	require.Equal(t, []string{"-check-migrations", "-migrate-only"}, steps)
	require.ErrorContains(t, err, "apply target version's database migrations")
	backups, err := filepath.Glob(filepath.Join(dataDir, "update-backups", "*.sql.gz"))
	require.NoError(t, err)
	require.Len(t, backups, 1)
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
