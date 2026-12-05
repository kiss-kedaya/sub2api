//go:build unit

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var mediaBillingTestColumns = []string{
	"id", "kind", "user_id", "api_key_id", "account_id", "group_id",
	"subsite_id", "subsite_self_operated", "subsite_funding_mode",
	"subscription_id",
	"upstream_task_id", "status", "reserved_amount", "snapshot", "intent",
	"created_at", "updated_at", "available_at", "attempts",
}

func mediaBillingTestRow(job service.MediaBillingJob) *sqlmock.Rows {
	var subsiteID any
	if job.SubsiteID != nil {
		subsiteID = *job.SubsiteID
	}
	var subsiteFundingMode any
	if job.SubsiteFundingMode != nil {
		subsiteFundingMode = *job.SubsiteFundingMode
	}
	var subscriptionID any
	if job.SubscriptionID != nil {
		subscriptionID = *job.SubscriptionID
	}
	var snapshot any
	if len(job.Snapshot) > 0 {
		snapshot = []byte(job.Snapshot)
	}
	var intent any
	if job.Intent != nil {
		encoded, err := json.Marshal(job.Intent)
		if err != nil {
			panic(err)
		}
		intent = encoded
	}
	now := time.Now().UTC()
	if !job.CreatedAt.IsZero() {
		now = job.CreatedAt
	}
	updatedAt := now
	if !job.UpdatedAt.IsZero() {
		updatedAt = job.UpdatedAt
	}
	availableAt := now
	if !job.AvailableAt.IsZero() {
		availableAt = job.AvailableAt
	}
	return sqlmock.NewRows(mediaBillingTestColumns).AddRow(
		job.ID, job.Kind, job.UserID, job.APIKeyID, job.AccountID, job.GroupID,
		subsiteID, job.SubsiteSelfOperated, subsiteFundingMode,
		subscriptionID,
		job.UpstreamTaskID, job.Status, job.ReservedAmount, snapshot, intent,
		now, updatedAt, availableAt, job.Attempts,
	)
}

func newMediaBillingSQLMock(t *testing.T) (*usageBillingRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &usageBillingRepository{db: db}, mock
}

func testMediaIntent(balanceCost float64) *service.MediaBillingIntent {
	return &service.MediaBillingIntent{
		Command: service.UsageBillingCommand{
			RequestID:       "media:req-1",
			UserID:          42,
			APIKeyID:        7,
			AccountID:       9,
			BillingType:     service.BillingTypeBalance,
			BalanceCost:     balanceCost,
			APIKeyQuotaCost: balanceCost,
		},
		RawAmounts: [5]float64{balanceCost, balanceCost / 2},
	}
}

func testSubscriptionMediaIntent(subscriptionID int64, subscriptionCost float64) *service.MediaBillingIntent {
	intent := testMediaIntent(0)
	intent.Command.BillingType = service.BillingTypeSubscription
	intent.Command.SubscriptionID = &subscriptionID
	intent.Command.SubscriptionCost = subscriptionCost
	return intent
}

func TestCreateMediaBillingJob_DuplicateReturnsPersistedIntentWithoutRepricing(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	existing := service.MediaBillingJob{
		ID: "img-duplicate", Kind: service.MediaBillingKindImage,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, Intent: testMediaIntent(1.25),
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*ON CONFLICT \(id\) DO NOTHING.*RETURNING`).
		WillReturnRows(sqlmock.NewRows(mediaBillingTestColumns))
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(existing.ID).
		WillReturnRows(mediaBillingTestRow(existing))
	mock.ExpectCommit()

	requested := existing
	requested.AccountID = 99
	requested.GroupID = 101
	requested.Intent = testMediaIntent(9.99)
	got, err := repo.CreateMediaBillingJob(context.Background(), &requested)
	require.NoError(t, err)
	require.NotNil(t, got.Intent)
	require.Equal(t, 1.25, got.Intent.Command.BalanceCost)
	require.Equal(t, [5]float64{1.25, 0.625}, got.Intent.RawAmounts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateMediaBillingJob_DuplicateRejectsOwnerKindOrReserveConflict(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*service.MediaBillingJob)
	}{
		{name: "user", mutate: func(job *service.MediaBillingJob) { job.UserID++ }},
		{name: "api key", mutate: func(job *service.MediaBillingJob) { job.APIKeyID++ }},
		{name: "kind", mutate: func(job *service.MediaBillingJob) { job.Kind = service.MediaBillingKindGrokVideo }},
		{name: "reserve", mutate: func(job *service.MediaBillingJob) { job.ReservedAmount = 0.5 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := &service.MediaBillingJob{
				ID: "duplicate-conflict", Kind: service.MediaBillingKindImage,
				UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
				Status: service.MediaBillingReady, Intent: testMediaIntent(1.25),
			}
			requested := *existing
			test.mutate(&requested)
			require.False(t, sameMediaBillingCreate(existing, &requested))
		})
	}
}

func TestCreateMediaBillingJob_InsufficientBalanceRollsBackEntry(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	job := service.MediaBillingJob{
		ID: "video-no-balance", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingCreating, ReservedAmount: 5,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*RETURNING`).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(reserveBatchImageHoldSQL).
		WithArgs(5.0, int64(42)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(userBillingHoldStateSQL).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance_disabled"}).AddRow(false))
	mock.ExpectRollback()

	_, err := repo.CreateMediaBillingJob(context.Background(), &job)
	require.ErrorIs(t, err, service.ErrBalanceWithholdingFailed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateMediaBillingJob_BalanceDisabledRejected(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	job := service.MediaBillingJob{
		ID: "video-balance-disabled", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingCreating, ReservedAmount: 5,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*RETURNING`).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(reserveBatchImageHoldSQL).
		WithArgs(5.0, int64(42)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(userBillingHoldStateSQL).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance_disabled"}).AddRow(true))
	mock.ExpectRollback()

	_, err := repo.CreateMediaBillingJob(context.Background(), &job)
	require.ErrorIs(t, err, service.ErrBalanceDisabled)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateMediaBillingJob_SubscriptionIncludesOutstandingReservations(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	subscriptionID := int64(13)
	job := service.MediaBillingJob{
		ID: "video-sub-limit", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11, SubscriptionID: &subscriptionID,
		Status: service.MediaBillingCreating, ReservedAmount: 2,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*RETURNING`).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(`(?s)SELECT us.user_id.*FOR UPDATE OF us`).
		WithArgs(subscriptionID).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "group_id", "status", "starts_at", "expires_at",
			"daily_usage_usd", "weekly_usage_usd", "monthly_usage_usd",
			"daily_limit_usd", "weekly_limit_usd", "monthly_limit_usd",
		}).AddRow(
			int64(42), int64(11), service.SubscriptionStatusActive, time.Now().Add(-time.Hour), time.Now().Add(time.Hour),
			9.0, 0.0, 0.0, 10.0, nil, nil,
		))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(reserved_amount\), 0\).*subscription_id.*status IN \('creating', 'submitted', 'reconciliation', 'ready'\)`).
		WithArgs(subscriptionID).
		WillReturnRows(sqlmock.NewRows([]string{"reserved"}).AddRow(2.0))
	mock.ExpectRollback()

	_, err := repo.CreateMediaBillingJob(context.Background(), &job)
	require.ErrorIs(t, err, service.ErrDailyLimitExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateMediaBillingJob_ImageSubscriptionPersistsWithoutReadmission(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	subscriptionID := int64(13)
	job := service.MediaBillingJob{
		ID: "image-subscription-ready", Kind: service.MediaBillingKindImage,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11, SubscriptionID: &subscriptionID,
		Status: service.MediaBillingReady, Intent: testSubscriptionMediaIntent(subscriptionID, 1.25),
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*RETURNING`).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectCommit()

	created, err := repo.CreateMediaBillingJob(context.Background(), &job)
	require.NoError(t, err)
	require.Equal(t, job.ID, created.ID)
	require.Equal(t, subscriptionID, *created.SubscriptionID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateMediaBillingJob_ImageSubscriptionStillValidatesIntentOwner(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	subscriptionID := int64(13)
	otherSubscriptionID := int64(14)
	job := service.MediaBillingJob{
		ID: "image-subscription-owner-mismatch", Kind: service.MediaBillingKindImage,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11, SubscriptionID: &subscriptionID,
		Status: service.MediaBillingReady, Intent: testSubscriptionMediaIntent(otherSubscriptionID, 1.25),
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*RETURNING`).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectRollback()

	_, err := repo.CreateMediaBillingJob(context.Background(), &job)
	require.ErrorIs(t, err, service.ErrUsageBillingRequestConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateMediaBillingJob_SubscriptionZeroLimitsAreUnlimited(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	subscriptionID := int64(13)
	job := service.MediaBillingJob{
		ID: "video-sub-zero-limits", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11, SubscriptionID: &subscriptionID,
		Status: service.MediaBillingCreating, ReservedAmount: 2,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)INSERT INTO media_billing_jobs.*RETURNING`).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(`(?s)SELECT us.user_id.*FOR UPDATE OF us`).
		WithArgs(subscriptionID).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "group_id", "status", "starts_at", "expires_at",
			"daily_usage_usd", "weekly_usage_usd", "monthly_usage_usd",
			"daily_limit_usd", "weekly_limit_usd", "monthly_limit_usd",
		}).AddRow(
			int64(42), int64(11), service.SubscriptionStatusActive, time.Now().Add(-time.Hour), time.Now().Add(time.Hour),
			9.0, 9.0, 9.0, 0.0, 0.0, 0.0,
		))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(reserved_amount\), 0\).*subscription_id`).
		WithArgs(subscriptionID).
		WillReturnRows(sqlmock.NewRows([]string{"reserved"}).AddRow(2.0))
	mock.ExpectCommit()

	created, err := repo.CreateMediaBillingJob(context.Background(), &job)
	require.NoError(t, err)
	require.Equal(t, job.ID, created.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPrepareMediaBillingIntent_FirstWriterFreezesPrice(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	existing := service.MediaBillingJob{
		ID: "video-frozen", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, ReservedAmount: 2, Intent: testMediaIntent(1.5),
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(existing.ID).
		WillReturnRows(mediaBillingTestRow(existing))
	mock.ExpectCommit()

	got, err := repo.PrepareMediaBillingIntent(context.Background(), existing.ID, testMediaIntent(8.5))
	require.NoError(t, err)
	require.Equal(t, 1.5, got.Command.BalanceCost)
	require.Equal(t, [5]float64{1.5, 0.75}, got.RawAmounts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMediaBillingJob_ExistingClaimReleasesJobHoldWithoutCharging(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	intent := testMediaIntent(0.5)
	intent.Command.Normalize()
	job := service.MediaBillingJob{
		ID: "video-legacy-claimed", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, ReservedAmount: 1, Intent: intent,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(dedupClaimCTESQL).
		WithArgs(intent.Command.RequestID, intent.Command.APIKeyID, intent.Command.RequestFingerprint).
		WillReturnRows(dedupClaimConflictRows())
	mock.ExpectQuery(`(?s)SELECT request_fingerprint.*FROM usage_billing_dedup.*WHERE request_id`).
		WithArgs(intent.Command.RequestID, intent.Command.APIKeyID).
		WillReturnRows(sqlmock.NewRows([]string{"request_fingerprint"}).AddRow(intent.Command.RequestFingerprint))
	mock.ExpectQuery(captureBatchImageHoldSQL).
		WithArgs(1.0, 0.0, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(10.0, 0.0))
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*SET status = \$2.*WHERE id = \$1`).
		WithArgs(job.ID, service.MediaBillingBilled, service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := repo.ApplyMediaBillingJob(context.Background(), job.ID)
	require.NoError(t, err)
	require.False(t, result.Applied)
	require.NotNil(t, result.NewBalance)
	require.Equal(t, 10.0, *result.NewBalance)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMediaBillingJob_CaptureFailureRollsBackBeforeBilled(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	intent := testMediaIntent(0.5)
	intent.Command.Normalize()
	job := service.MediaBillingJob{
		ID: "video-capture-fails", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, ReservedAmount: 1, Intent: intent,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(dedupClaimCTESQL).
		WithArgs(intent.Command.RequestID, intent.Command.APIKeyID, intent.Command.RequestFingerprint).
		WillReturnRows(dedupClaimClaimedRows(101))
	mock.ExpectQuery(captureBatchImageHoldSQL).
		WithArgs(1.0, 0.5, int64(42)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(userExistsForBillingSQL).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	mock.ExpectRollback()

	result, err := repo.ApplyMediaBillingJob(context.Background(), job.ID)
	require.Nil(t, result)
	require.Error(t, err)
	require.False(t, errors.Is(err, service.ErrUsageBillingRequestConflict))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMediaBillingJob_TopUpFailureRollsBackClaimAndKeepsHold(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	intent := testMediaIntent(1.5)
	intent.Command.Normalize()
	job := service.MediaBillingJob{
		ID: "video-topup-fails", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, ReservedAmount: 1, Intent: intent,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(dedupClaimCTESQL).
		WithArgs(intent.Command.RequestID, intent.Command.APIKeyID, intent.Command.RequestFingerprint).
		WillReturnRows(dedupClaimClaimedRows(102))
	mock.ExpectQuery(reserveBatchImageSettlementTopUpSQL).
		WithArgs(0.5, int64(42)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(userExistsForBillingSQL).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	mock.ExpectRollback()

	result, err := repo.ApplyMediaBillingJob(context.Background(), job.ID)
	require.Nil(t, result)
	require.ErrorIs(t, err, service.ErrBalanceWithholdingFailed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMediaBillingJob_TopUpAllowsBalanceDisabledForExistingJob(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	intent := testMediaIntent(1.5)
	intent.Command.Normalize()
	job := service.MediaBillingJob{
		ID: "video-topup-balance-disabled", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, ReservedAmount: 1.0, Intent: intent,
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).
		WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(dedupClaimCTESQL).
		WithArgs(intent.Command.RequestID, intent.Command.APIKeyID, intent.Command.RequestFingerprint).
		WillReturnRows(dedupClaimClaimedRows(103))
	// Existing media settlement top-up must NOT filter by balance_disabled = FALSE so
	// a user frozen after job creation still settles delivered usage and releases the hold.
	mock.ExpectQuery(reserveBatchImageSettlementTopUpSQL).
		WithArgs(0.5, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(8.5, 1.5))
	mock.ExpectQuery(captureBatchImageHoldSQL).
		WithArgs(1.5, 1.5, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(8.5, 0.0))
	mock.ExpectQuery(`(?s)UPDATE api_keys\s+SET quota_used = quota_used \+ \$1`).
		WithArgs(1.5, int64(7), service.StatusAPIKeyActive, service.StatusAPIKeyQuotaExhausted).
		WillReturnRows(sqlmock.NewRows([]string{"exhausted"}).AddRow(false))
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*SET status = \$2.*WHERE id = \$1 AND status = \$3`).
		WithArgs(job.ID, service.MediaBillingBilled, service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := repo.ApplyMediaBillingJob(context.Background(), job.ID)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.NotNil(t, result.NewBalance)
	require.InDelta(t, 8.5, *result.NewBalance, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListMediaBillingJobs_CapsBatchAndLeasesForSixtySeconds(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	job := service.MediaBillingJob{
		ID: "leased-job", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingSubmitted, ReservedAmount: 1,
	}
	mock.ExpectQuery(`(?s)WITH picked AS.*FOR UPDATE SKIP LOCKED.*LIMIT \$1.*UPDATE media_billing_jobs AS jobs.*available_at = NOW\(\) \+ \(\$2::bigint \* INTERVAL '1 millisecond'\).*RETURNING jobs.id`).
		WithArgs(32, int64(60000)).
		WillReturnRows(mediaBillingTestRow(job))

	jobs, err := repo.ListMediaBillingJobs(context.Background(), 100)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.Equal(t, job.ID, jobs[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListActiveAndRecoveryMediaBillingJobs_SplitPredicates(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	activeJob := service.MediaBillingJob{
		ID: "active-job", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingSubmitted, ReservedAmount: 1,
	}
	mock.ExpectQuery(`(?s)WITH picked AS.*WHERE status IN \('submitted', 'ready', 'billed'\).*AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED.*LIMIT \$1`).
		WithArgs(1, int64(60000)).
		WillReturnRows(mediaBillingTestRow(activeJob))

	activeJobs, err := repo.ListActiveMediaBillingJobs(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, activeJobs, 1)
	require.Equal(t, activeJob.ID, activeJobs[0].ID)

	recoveryJob := service.MediaBillingJob{
		ID: "recovery-job", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingCreating, ReservedAmount: 1,
	}
	mock.ExpectQuery(`(?s)WITH picked AS.*WHERE status IN \('creating', 'reconciliation'\).*AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED.*LIMIT \$1`).
		WithArgs(1, int64(60000)).
		WillReturnRows(mediaBillingTestRow(recoveryJob))

	recoveryJobs, err := repo.ListRecoveryMediaBillingJobs(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, recoveryJobs, 1)
	require.Equal(t, recoveryJob.ID, recoveryJobs[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReconcileMediaBillingJob_OnlyPausesUnsettledVideoWithoutTouchingWallet(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs\s+SET status = \$2, updated_at = NOW\(\)\s+WHERE id = \$1 AND kind = \$3 AND status = \$4 AND intent IS NULL`).
		WithArgs("unresolved-video", service.MediaBillingReconciliation, service.MediaBillingKindGrokVideo, service.MediaBillingSubmitted).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// No transaction or user-balance update belongs to this state transition.
	require.NoError(t, repo.ReconcileMediaBillingJob(context.Background(), " unresolved-video "))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReconcileMediaBillingJob_ExistingResultIsAnIdempotentNoop(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*AND kind = \$3 AND status = \$4 AND intent IS NULL`).
		WithArgs("already-advanced", service.MediaBillingReconciliation, service.MediaBillingKindGrokVideo, service.MediaBillingSubmitted).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM media_billing_jobs WHERE id = \$1\)`).
		WithArgs("already-advanced").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	require.NoError(t, repo.ReconcileMediaBillingJob(context.Background(), "already-advanced"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReconcileMediaBillingJob_MissingJobIsNotFound(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*AND intent IS NULL`).
		WithArgs("missing-video", service.MediaBillingReconciliation, service.MediaBillingKindGrokVideo, service.MediaBillingSubmitted).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM media_billing_jobs WHERE id = \$1\)`).
		WithArgs("missing-video").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	require.ErrorIs(t, repo.ReconcileMediaBillingJob(context.Background(), "missing-video"), service.ErrMediaBillingJobNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReconcileMediaBillingJob_WriteFailureIsNotReportedAsSuccess(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	failure := errors.New("database unavailable")
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*AND intent IS NULL`).
		WithArgs("unresolved-video", service.MediaBillingReconciliation, service.MediaBillingKindGrokVideo, service.MediaBillingSubmitted).
		WillReturnError(failure)

	require.ErrorIs(t, repo.ReconcileMediaBillingJob(context.Background(), "unresolved-video"), failure)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPrepareMediaBillingIntent_ReconciliationCanFreezeVerifiedCompletion(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	job := service.MediaBillingJob{
		ID: "reconciled-completion", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReconciliation, ReservedAmount: 2,
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*SET intent = \$2, status = \$3.*WHERE id = \$1 AND intent IS NULL`).
		WithArgs(job.ID, sqlmock.AnyArg(), service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	got, err := repo.PrepareMediaBillingIntent(context.Background(), job.ID, testMediaIntent(1.25))
	require.NoError(t, err)
	require.Equal(t, 1.25, got.Command.BalanceCost)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFailMediaBillingJob_ReconciliationReleasesOnlyItsReservedAmount(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	job := service.MediaBillingJob{
		ID: "reconciled-failure", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReconciliation, ReservedAmount: 2,
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(captureBatchImageHoldSQL).
		WithArgs(2.0, 0.0, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(10.0, 0.0))
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*WHERE id = \$1 AND status IN \(\$3, \$4, \$5\) AND intent IS NULL`).
		WithArgs(job.ID, service.MediaBillingFailed, service.MediaBillingCreating, service.MediaBillingSubmitted, service.MediaBillingReconciliation).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := repo.FailMediaBillingJob(context.Background(), job.ID)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.Equal(t, 10.0, *result.NewBalance)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRetryMediaBillingJob_DoesNotReopenReconciliation(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs\s+SET attempts = attempts \+ 1,.*WHERE id = \$1 AND status IN \('submitted', 'ready', 'billed'\)`).
		WithArgs("reconciled-video", int64(time.Minute/time.Millisecond)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM media_billing_jobs WHERE id = \$1\)`).
		WithArgs("reconciled-video").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	require.ErrorIs(t, repo.RetryMediaBillingJob(context.Background(), "reconciled-video", time.Minute), service.ErrUsageBillingRequestConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPrepareMediaBillingIntent_ResetsAttemptsToZero(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	job := service.MediaBillingJob{
		ID: "video-polled-many-times", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingSubmitted, ReservedAmount: 2, Attempts: 18,
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs\s+SET intent = \$2, status = \$3, attempts = 0, available_at = NOW\(\), updated_at = NOW\(\)\s+WHERE id = \$1 AND intent IS NULL`).
		WithArgs(job.ID, sqlmock.AnyArg(), service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	got, err := repo.PrepareMediaBillingIntent(context.Background(), job.ID, testMediaIntent(1.25))
	require.NoError(t, err)
	require.Equal(t, 1.25, got.Command.BalanceCost)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMediaBillingJob_SettlesQuarantinedReadyJobAfterTopUp(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	intent := testMediaIntent(1.5)
	intent.Command.Normalize()
	job := service.MediaBillingJob{
		ID: "video-quarantined-ready", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		Status: service.MediaBillingReady, ReservedAmount: 1.0, Intent: intent,
		Attempts: 6, AvailableAt: time.Now().Add(24 * time.Hour),
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
		WithArgs(job.ID).WillReturnRows(mediaBillingTestRow(job))
	mock.ExpectQuery(dedupClaimCTESQL).
		WithArgs(intent.Command.RequestID, intent.Command.APIKeyID, intent.Command.RequestFingerprint).
		WillReturnRows(dedupClaimClaimedRows(201))
	mock.ExpectQuery(reserveBatchImageSettlementTopUpSQL).
		WithArgs(0.5, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(8.5, 1.5))
	mock.ExpectQuery(captureBatchImageHoldSQL).
		WithArgs(1.5, 1.5, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(8.5, 0.0))
	mock.ExpectQuery(`(?s)UPDATE api_keys\s+SET quota_used = quota_used \+ \$1`).
		WithArgs(1.5, int64(7), service.StatusAPIKeyActive, service.StatusAPIKeyQuotaExhausted).
		WillReturnRows(sqlmock.NewRows([]string{"exhausted"}).AddRow(false))
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*SET status = \$2.*WHERE id = \$1 AND status = \$3`).
		WithArgs(job.ID, service.MediaBillingBilled, service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := repo.ApplyMediaBillingJob(context.Background(), job.ID)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.NotNil(t, result.NewBalance)
	require.InDelta(t, 8.5, *result.NewBalance, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAbandonMediaBillingJob_QuarantinesReadyJobWith24hCooldownKeepingValidStatus(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs\s+SET attempts = attempts \+ 1,\s+available_at = NOW\(\) \+ INTERVAL '24 hours',\s+updated_at = NOW\(\)\s+WHERE id = \$1 AND status = \$2 AND intent IS NOT NULL`).
		WithArgs("poison-ready-job", service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 1))

	abandoned, err := repo.AbandonMediaBillingJob(context.Background(), " poison-ready-job ")
	require.NoError(t, err)
	require.True(t, abandoned)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAbandonMediaBillingJob_AlreadyBilledOrDoneReturnsFalseWithoutError(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs\s+SET attempts = attempts \+ 1,\s+available_at = NOW\(\) \+ INTERVAL '24 hours',\s+updated_at = NOW\(\)\s+WHERE id = \$1 AND status = \$2 AND intent IS NOT NULL`).
		WithArgs("already-billed-job", service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM media_billing_jobs WHERE id = \$1\)`).
		WithArgs("already-billed-job").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

	abandoned, err := repo.AbandonMediaBillingJob(context.Background(), "already-billed-job")
	require.NoError(t, err)
	require.False(t, abandoned)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAbandonMediaBillingJob_MissingJobReturnsNotFound(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)
	mock.ExpectExec(`(?s)UPDATE media_billing_jobs\s+SET attempts = attempts \+ 1,\s+available_at = NOW\(\) \+ INTERVAL '24 hours',\s+updated_at = NOW\(\)\s+WHERE id = \$1 AND status = \$2 AND intent IS NOT NULL`).
		WithArgs("missing-poison-job", service.MediaBillingReady).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM media_billing_jobs WHERE id = \$1\)`).
		WithArgs("missing-poison-job").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	abandoned, err := repo.AbandonMediaBillingJob(context.Background(), "missing-poison-job")
	require.ErrorIs(t, err, service.ErrMediaBillingJobNotFound)
	require.False(t, abandoned)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyMediaBillingJob_PreauthorizedRetryChecksFinalizationPendingStatus(t *testing.T) {
	cases := []struct {
		name        string
		jobStatus   string
		rowStatus   int16
		wantPending bool
	}{
		{
			name:        "already_billed_finalization_pending_true",
			jobStatus:   service.MediaBillingBilled,
			rowStatus:   service.BalanceSettlementFinalizationPending,
			wantPending: true,
		},
		{
			name:        "already_billed_settlement_pending_false",
			jobStatus:   service.MediaBillingBilled,
			rowStatus:   service.BalanceSettlementPending,
			wantPending: false,
		},
		{
			name:        "ready_unclaimed_finalization_pending_true",
			jobStatus:   service.MediaBillingReady,
			rowStatus:   service.BalanceSettlementFinalizationPending,
			wantPending: true,
		},
		{
			name:        "ready_unclaimed_already_applied_false",
			jobStatus:   service.MediaBillingReady,
			rowStatus:   service.BalanceSettlementApplied,
			wantPending: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock := newMediaBillingSQLMock(t)
			intent := testMediaIntent(0.75)
			intent.Command.BalancePreauthorized = true
			intent.Command.Normalize()
			job := service.MediaBillingJob{
				ID:        "image-preauth-retry-" + tc.name,
				Kind:      service.MediaBillingKindImage,
				UserID:    42,
				APIKeyID:  7,
				AccountID: 9,
				GroupID:   11,
				Status:    tc.jobStatus,
				Intent:    intent,
			}

			mock.ExpectBegin()
			mock.ExpectQuery(`(?s)SELECT.*FROM media_billing_jobs WHERE id = \$1 FOR UPDATE`).
				WithArgs(job.ID).WillReturnRows(mediaBillingTestRow(job))
			if tc.jobStatus == service.MediaBillingReady {
				mock.ExpectQuery(dedupClaimCTESQL).
					WithArgs(intent.Command.RequestID, intent.Command.APIKeyID, intent.Command.RequestFingerprint).
					WillReturnRows(dedupClaimConflictRows())
				mock.ExpectQuery(`(?s)SELECT request_fingerprint\s+FROM usage_billing_dedup\s+WHERE request_id = \$1 AND api_key_id = \$2`).
					WithArgs(intent.Command.RequestID, intent.Command.APIKeyID).
					WillReturnRows(sqlmock.NewRows([]string{"request_fingerprint"}).AddRow(intent.Command.RequestFingerprint))
			}
			mock.ExpectQuery(`(?s)SELECT status\s+FROM billing_balance_settlements\s+WHERE request_id = \$1 AND api_key_id = \$2`).
				WithArgs(intent.Command.RequestID, intent.Command.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(tc.rowStatus))
			if tc.jobStatus == service.MediaBillingReady {
				mock.ExpectExec(`(?s)UPDATE media_billing_jobs.*SET status = \$2.*WHERE id = \$1 AND status = \$3`).
					WithArgs(job.ID, service.MediaBillingBilled, service.MediaBillingReady).
					WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectCommit()

			res, err := repo.ApplyMediaBillingJob(context.Background(), job.ID)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.False(t, res.Applied)
			require.Equal(t, tc.wantPending, res.BalanceFinalizationPending)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestGetMediaBillingJob_EmptyTaskIDReturnsNotFoundWithoutQuery(t *testing.T) {
	repo, mock := newMediaBillingSQLMock(t)

	for _, taskID := range []string{"", "   ", "\t\n"} {
		job, err := repo.GetMediaBillingJob(context.Background(), 42, 7, taskID)
		require.Nil(t, job)
		require.ErrorIs(t, err, service.ErrMediaBillingJobNotFound)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetMediaBillingJob_UsesUpstreamOwnerPartialUniqueIndexPredicate(t *testing.T) {
	require.Equal(t, "grok_video", service.MediaBillingKindGrokVideo)
	require.Equal(t, "image_usage", service.MediaBillingKindImage)

	repo, mock := newMediaBillingSQLMock(t)
	want := service.MediaBillingJob{
		ID: "video-job-1", Kind: service.MediaBillingKindGrokVideo,
		UserID: 42, APIKeyID: 7, AccountID: 9, GroupID: 11,
		UpstreamTaskID: "task-123", Status: service.MediaBillingSubmitted, ReservedAmount: 1.5,
	}

	mock.ExpectQuery(`(?s)SELECT .*FROM media_billing_jobs\s+WHERE kind IN \('grok_video', 'image_usage'\)\s+AND user_id = \$1\s+AND api_key_id = \$2\s+AND upstream_task_id = \$3\s+AND BTRIM\(upstream_task_id\) <> ''`).
		WithArgs(int64(42), int64(7), "task-123").
		WillReturnRows(mediaBillingTestRow(want))

	got, err := repo.GetMediaBillingJob(context.Background(), 42, 7, "  task-123  ")
	require.NoError(t, err)
	require.Equal(t, want.ID, got.ID)
	require.Equal(t, want.UpstreamTaskID, got.UpstreamTaskID)
	require.NoError(t, mock.ExpectationsWereMet())
}
