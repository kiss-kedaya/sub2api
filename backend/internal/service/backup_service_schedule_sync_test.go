//go:build unit

package service

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

type fakeBackupInvalidationBus struct {
	mu           sync.Mutex
	handlers     []func()
	publishCount atomic.Int32
}

func (b *fakeBackupInvalidationBus) PublishSettingsChanged(_ context.Context) error {
	b.publishCount.Add(1)
	b.mu.Lock()
	handlers := append([]func(){}, b.handlers...)
	b.mu.Unlock()
	for _, h := range handlers {
		h()
	}
	return nil
}

func (b *fakeBackupInvalidationBus) SubscribeSettingsChanged(ctx context.Context, handler func()) error {
	b.mu.Lock()
	b.handlers = append(b.handlers, handler)
	b.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

func (s *BackupService) runScheduledBackup() {
	s.runScheduledBackupForCron(s.currentActiveCronExpr())
}

func mustSetBackupSchedule(t *testing.T, repo *mockSettingRepo, cfg BackupScheduleConfig) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, repo.Set(context.Background(), settingKeyBackupSchedule, string(raw)))
}

func TestBackupService_RunScheduledBackup_AbortsWhenDisabledAndRemovesLocalCron(t *testing.T) {
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	dumper := &mockDumper{dumpData: []byte("-- dump\n")}
	svc := newTestBackupService(repo, dumper, store)
	svc.cronSched = cron.New()

	_, err := svc.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "0 3 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)
	require.Equal(t, "0 3 * * *", svc.currentActiveCronExpr())

	// Simulate another cluster instance disabling the schedule directly in DB.
	mustSetBackupSchedule(t, repo, BackupScheduleConfig{
		Enabled:     false,
		CronExpr:    "0 3 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})

	svc.runScheduledBackup()

	store.mu.Lock()
	require.Empty(t, store.objects, "disabled schedule must not run a backup")
	store.mu.Unlock()

	svc.cronMu.Lock()
	require.Zero(t, svc.cronEntryID, "local cron entry must be removed when DB schedule is disabled")
	require.Empty(t, svc.activeCronExpr)
	svc.cronMu.Unlock()
}

func TestBackupService_RunScheduledBackup_HotReloadsAndSkipsStaleCronFiring(t *testing.T) {
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	dumper := &mockDumper{dumpData: []byte("-- dump\n")}
	svc := newTestBackupService(repo, dumper, store)
	svc.cronSched = cron.New()

	_, err := svc.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "0 3 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)
	require.Equal(t, "0 3 * * *", svc.currentActiveCronExpr())

	// Simulate sibling node changing the cron expression in DB.
	mustSetBackupSchedule(t, repo, BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "15 4 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})

	// First firing came from stale "0 3 * * *": must skip backup and hot-reload cron.
	svc.runScheduledBackup()
	store.mu.Lock()
	require.Empty(t, store.objects, "stale cron firing must be skipped after hot reload")
	store.mu.Unlock()
	require.Equal(t, "15 4 * * *", svc.currentActiveCronExpr())

	// Next firing under the updated expression succeeds normally.
	svc.runScheduledBackup()
	store.mu.Lock()
	require.Len(t, store.objects, 1, "fresh firing matching active cron must execute")
	store.mu.Unlock()
}

func TestBackupService_SchedulePollerAndPubSubSyncAcrossInstances(t *testing.T) {
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	bus := &fakeBackupInvalidationBus{}

	nodeA := newTestBackupService(repo, &mockDumper{dumpData: []byte("-- dump\n")}, newMockObjectStore())
	nodeA.scheduleSyncInterval = 20 * time.Millisecond
	nodeA.SetSettingsInvalidationBus(bus)
	nodeA.Start()
	t.Cleanup(nodeA.Stop)

	nodeB := newTestBackupService(repo, &mockDumper{dumpData: []byte("-- dump\n")}, newMockObjectStore())
	nodeB.scheduleSyncInterval = 20 * time.Millisecond
	nodeB.SetSettingsInvalidationBus(bus)
	nodeB.Start()
	t.Cleanup(nodeB.Stop)

	// 1. Node A enables schedule -> Node B picks it up automatically.
	_, err := nodeA.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "0 2 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, bus.publishCount.Load(), int32(1))

	require.Eventually(t, func() bool {
		nodeB.cronMu.Lock()
		defer nodeB.cronMu.Unlock()
		return nodeB.cronEntryID != 0 && nodeB.activeCronExpr == "0 2 * * *"
	}, 2*time.Second, 10*time.Millisecond, "sibling node must enable cron on DB schedule change")

	// 2. Direct DB change (even without pub/sub) -> poller converges cron expression.
	mustSetBackupSchedule(t, repo, BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "30 5 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.Eventually(t, func() bool {
		return nodeB.currentActiveCronExpr() == "30 5 * * *"
	}, 2*time.Second, 10*time.Millisecond, "poller must update cron when DB changes without pubsub")

	// 3. Node A disables schedule -> Node B removes cron cleanly.
	_, err = nodeA.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     false,
		CronExpr:    "30 5 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		nodeB.cronMu.Lock()
		defer nodeB.cronMu.Unlock()
		return nodeB.cronEntryID == 0 && nodeB.activeCronExpr == ""
	}, 2*time.Second, 10*time.Millisecond, "sibling node must remove cron when schedule is disabled")
}

func TestBackupService_GetOrCreateStore_RebuildsOnS3ConfigChange(t *testing.T) {
	stubOutboundResolver(t, "93.184.216.34")
	repo := newMockSettingRepo()
	var createdBuckets []string
	svc := NewBackupService(
		repo,
		&config.Config{},
		&plainEncryptor{},
		func(_ context.Context, cfg *BackupS3Config) (BackupObjectStore, error) {
			createdBuckets = append(createdBuckets, cfg.Bucket)
			return newMockObjectStore(), nil
		},
		&mockDumper{},
	)

	cfgA := &BackupS3Config{
		Endpoint:        "https://s3.example.com",
		Region:          "auto",
		Bucket:          "bucket-a",
		AccessKeyID:     "ak-1",
		SecretAccessKey: "secret-1",
	}
	store1, err := svc.getOrCreateStore(context.Background(), cfgA)
	require.NoError(t, err)
	store2, err := svc.getOrCreateStore(context.Background(), cfgA)
	require.NoError(t, err)
	require.Same(t, store1, store2, "unchanged S3 config should reuse cached store")
	require.Equal(t, []string{"bucket-a"}, createdBuckets)

	// Simulate S3 config updated on a sibling replica (local cache wasn't cleared).
	cfgB := *cfgA
	cfgB.Bucket = "bucket-b"
	store3, err := svc.getOrCreateStore(context.Background(), &cfgB)
	require.NoError(t, err)
	require.NotSame(t, store1, store3, "changed S3 config must rebuild store instead of serving stale handle")
	require.Equal(t, []string{"bucket-a", "bucket-b"}, createdBuckets)
}

func TestBackupService_StaleCronCallbackClosureSkipsAfterPollerUpdatedOrDisabledCron(t *testing.T) {
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	store := newMockObjectStore()
	dumper := &mockDumper{dumpData: []byte("-- dump\n")}
	svc := newTestBackupService(repo, dumper, store)
	svc.cronSched = cron.New()

	_, err := svc.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "0 3 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)

	// Poller/admin updates the installed cron to a new expression while an old
	// cron callback capturing "0 3 * * *" is still about to execute.
	_, err = svc.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "15 4 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)

	svc.runScheduledBackupForCron("0 3 * * *")
	store.mu.Lock()
	require.Empty(t, store.objects, "stale callback capturing old cron expression must skip")
	store.mu.Unlock()

	// Disable schedule: stale callback capturing "15 4 * * *" must also skip.
	_, err = svc.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     false,
		CronExpr:    "15 4 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)

	svc.runScheduledBackupForCron("15 4 * * *")
	store.mu.Lock()
	require.Empty(t, store.objects, "stale callback after cron removal must skip")
	store.mu.Unlock()
}

func TestBackupService_SyncScheduleFromDB_ReconcilesMismatchedCronStateEvenWhenHashMatches(t *testing.T) {
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	svc := newTestBackupService(repo, &mockDumper{dumpData: []byte("-- dump\n")}, newMockObjectStore())
	svc.cronSched = cron.New()

	_, err := svc.UpdateSchedule(context.Background(), BackupScheduleConfig{
		Enabled:     true,
		CronExpr:    "0 3 * * *",
		RetainDays:  7,
		RetainCount: 5,
	})
	require.NoError(t, err)

	// Simulate an uninstalled local cron entry while lastScheduleRawHash still
	// matches DB (e.g. after a race or failed apply).
	svc.removeCronSchedule()
	svc.cronMu.Lock()
	require.Zero(t, svc.cronEntryID)
	require.True(t, svc.hasScheduleRawHash)
	svc.cronMu.Unlock()

	// syncScheduleFromDB must notice the installed cron mismatch and re-apply it.
	_, err = svc.syncScheduleFromDB(context.Background())
	require.NoError(t, err)

	svc.cronMu.Lock()
	require.NotZero(t, svc.cronEntryID, "syncScheduleFromDB must reconcile uninstalled cron even when raw hash matches")
	require.Equal(t, "0 3 * * *", svc.activeCronExpr)
	svc.cronMu.Unlock()
}
