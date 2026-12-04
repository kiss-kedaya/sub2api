//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

func (s *OpsCleanupService) runScheduled() {
	s.runScheduledForSchedule("")
}

func (s *runtimeSettingRepoStub) setGetMultipleErr(err error) {
	s.mu.Lock()
	s.getMultipleErr = err
	s.mu.Unlock()
}

type opsCleanupOpsRepoStub struct {
	OpsRepository
}

func (s *opsCleanupOpsRepoStub) UpsertJobHeartbeat(_ context.Context, _ *OpsUpsertJobHeartbeatInput) error {
	return nil
}

func newTestOpsCleanupServiceForSync(t *testing.T, repo *runtimeSettingRepoStub, base config.OpsCleanupConfig) (*OpsCleanupService, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Ops: config.OpsConfig{
			Enabled: true,
			Cleanup: base,
		},
	}
	svc := NewOpsCleanupService(&opsCleanupOpsRepoStub{}, db, nil, cfg, nil, repo)
	svc.syncInterval = 20 * time.Millisecond
	return svc, mock
}

func TestOpsCleanupService_RunScheduled_AbortsWhenDisabledInDB(t *testing.T) {
	repo := newRuntimeSettingRepoStub()
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	svc, mock := newTestOpsCleanupServiceForSync(t, repo, config.OpsCleanupConfig{
		Enabled:                    true,
		Schedule:                   "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})
	// Apply initial schedule without starting background ticker to avoid timing races.
	svc.mu.Lock()
	svc.started = true
	require.NoError(t, svc.applyScheduleLocked(context.Background()))
	require.NotZero(t, svc.cronEntryID)
	require.Equal(t, "43 4 * * *", svc.activeSchedule)
	svc.mu.Unlock()
	t.Cleanup(svc.Stop)

	// Simulate another instance disabling cleanup in DB.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             false,
		CleanupSchedule:            "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	// Must abort before touching DB (sqlmock expects 0 statements) and remove local cron entry without deadlocking.
	svc.runScheduled()
	require.NoError(t, mock.ExpectationsWereMet())

	svc.mu.Lock()
	require.Zero(t, svc.cronEntryID)
	require.False(t, svc.activeEnabled)
	require.Empty(t, svc.activeSchedule)
	svc.mu.Unlock()
}

func TestOpsCleanupService_RunScheduled_SkipsAndReloadsOnScheduleDrift(t *testing.T) {
	repo := newRuntimeSettingRepoStub()
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	svc, mock := newTestOpsCleanupServiceForSync(t, repo, config.OpsCleanupConfig{
		Enabled:  true,
		Schedule: "43 4 * * *",
	})
	svc.mu.Lock()
	svc.started = true
	require.NoError(t, svc.applyScheduleLocked(context.Background()))
	require.Equal(t, "43 4 * * *", svc.activeSchedule)
	svc.mu.Unlock()
	t.Cleanup(svc.Stop)

	// Simulate admin switching daily schedule to hourly on a sibling instance.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "17 * * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	// Stale firing skips DB cleanup and hot-reloads local cron to the new schedule.
	svc.runScheduled()
	require.NoError(t, mock.ExpectationsWereMet())

	svc.mu.Lock()
	require.NotZero(t, svc.cronEntryID)
	require.True(t, svc.activeEnabled)
	require.Equal(t, "17 * * * *", svc.activeSchedule)
	svc.mu.Unlock()
}

func TestOpsCleanupService_PeriodicSyncHotReloadsCronAcrossInstances(t *testing.T) {
	repo := newRuntimeSettingRepoStub()
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	svc, _ := newTestOpsCleanupServiceForSync(t, repo, config.OpsCleanupConfig{
		Enabled:  true,
		Schedule: "43 4 * * *",
	})
	svc.Start()
	t.Cleanup(svc.Stop)

	svc.mu.Lock()
	require.Equal(t, "43 4 * * *", svc.activeSchedule)
	require.True(t, svc.activeEnabled)
	svc.mu.Unlock()

	// 1. Sibling updates schedule from daily to hourly in DB.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "17 * * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	require.Eventually(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.activeEnabled && svc.cronEntryID != 0 && svc.activeSchedule == "17 * * * *"
	}, 2*time.Second, 10*time.Millisecond, "poller must hot-reload updated hourly cleanup schedule")

	// 2. Sibling disables cleanup in DB -> poller removes local cron.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             false,
		CleanupSchedule:            "17 * * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	require.Eventually(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return !svc.activeEnabled && svc.cronEntryID == 0 && svc.activeSchedule == ""
	}, 2*time.Second, 10*time.Millisecond, "poller must disable local cron when cleanup_enabled=false")

	// 3. Sibling re-enables cleanup in DB -> poller reinstalls local cron.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "25 * * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	require.Eventually(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.activeEnabled && svc.cronEntryID != 0 && svc.activeSchedule == "25 * * * *"
	}, 2*time.Second, 10*time.Millisecond, "poller must reinstall local cron when re-enabled")
}

func TestOpsCleanupService_TransientDBErrorPreservesEffectiveAndCronState(t *testing.T) {
	repo := newRuntimeSettingRepoStub()
	// DB explicitly disables cleanup even though static cfg has Enabled=true.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             false,
		CleanupSchedule:            "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	svc, mock := newTestOpsCleanupServiceForSync(t, repo, config.OpsCleanupConfig{
		Enabled:  true,
		Schedule: "43 4 * * *",
	})
	svc.mu.Lock()
	svc.started = true
	require.NoError(t, svc.applyScheduleLocked(context.Background()))
	require.False(t, svc.effective.Enabled)
	require.Zero(t, svc.cronEntryID)
	svc.mu.Unlock()
	t.Cleanup(svc.Stop)

	// Simulate transient DB error during periodic sync: must NOT fall back to cfg.Enabled=true.
	repo.setGetMultipleErr(errors.New("transient db timeout"))
	require.Error(t, svc.syncScheduleFromDB(context.Background()))
	svc.mu.Lock()
	require.False(t, svc.effective.Enabled, "transient DB error must not overwrite DB-disabled effective state with cfg fallback")
	require.Zero(t, svc.cronEntryID, "transient DB error must not re-install cron for a DB-disabled cleanup")
	svc.mu.Unlock()

	// Clear error and enable in DB.
	repo.setGetMultipleErr(nil)
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "17 * * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})
	require.NoError(t, svc.syncScheduleFromDB(context.Background()))
	svc.mu.Lock()
	require.True(t, svc.effective.Enabled)
	require.NotZero(t, svc.cronEntryID)
	require.Equal(t, "17 * * * *", svc.activeSchedule)
	svc.mu.Unlock()

	// Transient DB error during runScheduled must skip DB cleanup fail-closed while preserving installed cron.
	repo.setGetMultipleErr(errors.New("transient db timeout"))
	svc.runScheduled()
	require.NoError(t, mock.ExpectationsWereMet())
	svc.mu.Lock()
	require.True(t, svc.effective.Enabled)
	require.NotZero(t, svc.cronEntryID)
	require.Equal(t, "17 * * * *", svc.activeSchedule)
	svc.mu.Unlock()
}

func TestOpsCleanupService_StaleCronCallbackClosureSkipsAfterReload(t *testing.T) {
	repo := newRuntimeSettingRepoStub()
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "43 4 * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})

	svc, mock := newTestOpsCleanupServiceForSync(t, repo, config.OpsCleanupConfig{
		Enabled:  true,
		Schedule: "43 4 * * *",
	})
	svc.mu.Lock()
	svc.started = true
	require.NoError(t, svc.applyScheduleLocked(context.Background()))
	require.Equal(t, "43 4 * * *", svc.activeSchedule)
	svc.mu.Unlock()
	t.Cleanup(svc.Stop)

	// Poller/reload installs a new hourly schedule before the old daily callback executes.
	writeAdvancedSettings(t, repo, OpsDataRetentionSettings{
		CleanupEnabled:             true,
		CleanupSchedule:            "17 * * * *",
		ErrorLogRetentionDays:      7,
		MinuteMetricsRetentionDays: 30,
		HourlyMetricsRetentionDays: 30,
	})
	require.NoError(t, svc.Reload(context.Background()))

	// Old callback closure capturing "43 4 * * *" must skip cleanly without touching DB.
	svc.runScheduledForSchedule("43 4 * * *")
	require.NoError(t, mock.ExpectationsWereMet())

	svc.mu.Lock()
	require.True(t, svc.activeEnabled)
	require.Equal(t, "17 * * * *", svc.activeSchedule)
	svc.mu.Unlock()
}
