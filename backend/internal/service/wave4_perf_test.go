//go:build unit

package service

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type splitMediaBillingJobRepoStub struct {
	*mediaJobMemoryRepo
	activeCalls   atomic.Int32
	recoveryCalls atomic.Int32
	legacyCalls   atomic.Int32
}

func (s *splitMediaBillingJobRepoStub) ListMediaBillingJobs(ctx context.Context, limit int) ([]*MediaBillingJob, error) {
	s.legacyCalls.Add(1)
	return s.mediaJobMemoryRepo.ListMediaBillingJobs(ctx, limit)
}

func (s *splitMediaBillingJobRepoStub) ListActiveMediaBillingJobs(_ context.Context, limit int) ([]*MediaBillingJob, error) {
	s.activeCalls.Add(1)
	return s.listByStatuses(limit, MediaBillingSubmitted, MediaBillingReady, MediaBillingBilled), nil
}

func (s *splitMediaBillingJobRepoStub) ListRecoveryMediaBillingJobs(_ context.Context, limit int) ([]*MediaBillingJob, error) {
	s.recoveryCalls.Add(1)
	return s.listByStatuses(limit, MediaBillingCreating, MediaBillingReconciliation), nil
}

func (s *splitMediaBillingJobRepoStub) listByStatuses(limit int, statuses ...string) []*MediaBillingJob {
	now := time.Now()
	allowed := make(map[string]struct{}, len(statuses))
	for _, st := range statuses {
		allowed[st] = struct{}{}
	}
	var out []*MediaBillingJob
	for _, job := range s.jobs {
		if len(out) >= limit {
			break
		}
		if _, ok := allowed[job.Status]; !ok {
			continue
		}
		if job.AvailableAt.After(now) {
			continue
		}
		job.AvailableAt = now.Add(time.Minute)
		cp := *job
		out = append(out, &cp)
	}
	return out
}

func TestRecoverMediaBillingJobsWithMode_SplitsHotAndColdPolling(t *testing.T) {
	t.Parallel()

	svc, memRepo, input, pending := newMediaBillingServiceTest(t)
	stub := &splitMediaBillingJobRepoStub{mediaJobMemoryRepo: memRepo}
	svc.mediaBillingJobs = stub

	ctx := context.Background()
	job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
	require.NoError(t, err)
	memRepo.jobs[job.ID].CreatedAt = time.Now().Add(-mediaBillingCreatingGrace - time.Minute)
	memRepo.jobs[job.ID].AvailableAt = time.Now().Add(-time.Second)

	// Hot-only tick must touch only the indexed active predicate, leaving the
	// cold creating job untouched and never issuing a recovery scan.
	svc.recoverMediaBillingJobsWithMode(ctx, false)
	require.Equal(t, int32(1), stub.activeCalls.Load())
	require.Equal(t, int32(0), stub.recoveryCalls.Load())
	require.Equal(t, int32(0), stub.legacyCalls.Load())
	stored, err := memRepo.GetMediaBillingJobByID(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, MediaBillingCreating, stored.Status)

	// Recovery tick scans active first, then drains the stale creating job.
	svc.recoverMediaBillingJobsWithMode(ctx, true)
	require.Equal(t, int32(2), stub.activeCalls.Load())
	require.GreaterOrEqual(t, stub.recoveryCalls.Load(), int32(1))
	require.Equal(t, int32(0), stub.legacyCalls.Load())
	stored, err = memRepo.GetMediaBillingJobByID(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, MediaBillingFailed, stored.Status)
}

func TestRecoverMediaBillingJobs_ReservesRecoveryBudgetUnderActiveBacklog(t *testing.T) {
	t.Parallel()

	svc, memRepo, input, pending := newMediaBillingServiceTest(t)
	stub := &splitMediaBillingJobRepoStub{mediaJobMemoryRepo: memRepo}
	svc.mediaBillingJobs = stub

	ctx := context.Background()
	staleJob, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
	require.NoError(t, err)
	memRepo.jobs[staleJob.ID].CreatedAt = time.Now().Add(-mediaBillingCreatingGrace - time.Minute)
	memRepo.jobs[staleJob.ID].AvailableAt = time.Now().Add(-time.Second)

	// Add 18 ready active jobs exceeding the 16-job pass cap so recovery would be
	// starved without a reserved budget slice.
	for i := 0; i < 18; i++ {
		id := staleJob.ID + "-active-" + string(rune('a'+i))
		memRepo.jobs[id] = &MediaBillingJob{
			ID:          id,
			Kind:        MediaBillingKindGrokVideo,
			UserID:      staleJob.UserID,
			APIKeyID:    staleJob.APIKeyID,
			AccountID:   staleJob.AccountID,
			GroupID:     staleJob.GroupID,
			Status:      MediaBillingSubmitted,
			CreatedAt:   time.Now().Add(-grokVideoAutomaticPollMaxAge - time.Minute),
			AvailableAt: time.Now().Add(-time.Second),
		}
	}

	svc.recoverMediaBillingJobs(ctx)

	stored, err := memRepo.GetMediaBillingJobByID(ctx, staleJob.ID)
	require.NoError(t, err)
	require.Equal(t, MediaBillingFailed, stored.Status, "recovery pass must reserve budget and drain stale creating jobs even under active backlog")
	// 12 initial active + 1 recovery + 3 leftover active = 16 jobs processed.
	require.LessOrEqual(t, stub.activeCalls.Load()+stub.recoveryCalls.Load(), int32(mediaBillingMaxJobsPerPass+1))
}

func TestPaymentServiceDashboardAndListOrders_NarrowSelectAndParallel(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", "file:wave4_payment_perf?mode=memory&cache=shared&_fk=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()
	now := time.Now()
	yesterday := now.AddDate(0, 0, -1)
	expires := now.Add(time.Hour)

	alice, err := client.User.Create().
		SetEmail("alice@example.com").
		SetPasswordHash("hash").
		SetUsername("alice").
		Save(ctx)
	require.NoError(t, err)
	bob, err := client.User.Create().
		SetEmail("bob@example.com").
		SetPasswordHash("hash").
		SetUsername("bob").
		Save(ctx)
	require.NoError(t, err)

	_, err = client.PaymentOrder.Create().
		SetID(1000000001).
		SetUserID(alice.ID).
		SetUserEmail(alice.Email).
		SetUserName(alice.Username).
		SetAmount(100).
		SetPayAmount(100).
		SetFeeRate(0).
		SetRechargeCode("WAVE4-RC-1").
		SetOutTradeNo("sub2_wave4_1").
		SetPaymentType("alipay").
		SetPaymentTradeNo("").
		SetOrderType("balance").
		SetStatus(OrderStatusCompleted).
		SetPaidAt(now).
		SetExpiresAt(expires).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetQrCodeImg("data:image/png;base64,HUGE_PAYLOAD_SHOULD_NOT_BE_LOADED").
		SetProviderSnapshot(map[string]any{"currency": "CNY"}).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.PaymentOrder.Create().
		SetID(1000000002).
		SetUserID(bob.ID).
		SetUserEmail(bob.Email).
		SetUserName(bob.Username).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("WAVE4-RC-2").
		SetOutTradeNo("sub2_wave4_2").
		SetPaymentType("stripe").
		SetPaymentTradeNo("").
		SetOrderType("balance").
		SetStatus(OrderStatusCompleted).
		SetPaidAt(yesterday).
		SetExpiresAt(expires).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetProviderSnapshot(map[string]any{"currency": "USD"}).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.PaymentOrder.Create().
		SetID(1000000003).
		SetUserID(alice.ID).
		SetUserEmail(alice.Email).
		SetUserName(alice.Username).
		SetAmount(25).
		SetPayAmount(25).
		SetFeeRate(0).
		SetRechargeCode("WAVE4-RC-3").
		SetOutTradeNo("sub2_wave4_3").
		SetPaymentType("alipay").
		SetPaymentTradeNo("").
		SetOrderType("balance").
		SetStatus(OrderStatusPending).
		SetExpiresAt(expires).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		Save(ctx)
	require.NoError(t, err)

	svc := &PaymentService{entClient: client}

	stats, err := svc.GetDashboardStats(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, 2, stats.TotalCount)
	require.Equal(t, 1, stats.TodayCount)
	require.Equal(t, 1, stats.PendingOrders)
	require.Equal(t, CurrencyAmounts{"CNY": 100, "USD": 50}, stats.TotalAmount)
	require.Equal(t, CurrencyAmounts{"CNY": 100}, stats.TodayAmount)
	require.Len(t, stats.PaymentMethods, 2)
	require.Len(t, stats.TopUsers["CNY"], 1)
	require.Equal(t, alice.ID, stats.TopUsers["CNY"][0].UserID)
	require.Len(t, stats.TopUsers["USD"], 1)
	require.Equal(t, bob.ID, stats.TopUsers["USD"][0].UserID)

	userOrders, userTotal, err := svc.GetUserOrders(ctx, alice.ID, OrderListParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, 2, userTotal)
	require.Len(t, userOrders, 2)

	adminOrders, adminTotal, err := svc.AdminListOrders(ctx, 0, OrderListParams{Page: 1, PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, 3, adminTotal)
	require.Len(t, adminOrders, 2)
}
