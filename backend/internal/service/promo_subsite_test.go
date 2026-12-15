//go:build unit

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type promoV02RepoStub struct {
	PromoCodeRepository
	code                *PromoCode
	getByCodeCalls      atomic.Int32
	getForUpdateCalls   atomic.Int32
	createUsageCalls    atomic.Int32
	incrementUsageCalls atomic.Int32
}

func (r *promoV02RepoStub) GetByCode(_ context.Context, _ string) (*PromoCode, error) {
	r.getByCodeCalls.Add(1)
	if r.code == nil {
		return nil, ErrPromoCodeNotFound
	}
	cp := *r.code
	return &cp, nil
}

func (r *promoV02RepoStub) GetByCodeForUpdate(_ context.Context, _ string) (*PromoCode, error) {
	r.getForUpdateCalls.Add(1)
	if r.code == nil {
		return nil, ErrPromoCodeNotFound
	}
	cp := *r.code
	return &cp, nil
}

func (r *promoV02RepoStub) GetUsageByPromoCodeAndUser(_ context.Context, _, _ int64) (*PromoCodeUsage, error) {
	return nil, nil
}

func (r *promoV02RepoStub) CreateUsage(_ context.Context, _ *PromoCodeUsage) error {
	r.createUsageCalls.Add(1)
	return nil
}

func (r *promoV02RepoStub) IncrementUsedCount(_ context.Context, _ int64) error {
	r.incrementUsageCalls.Add(1)
	return nil
}

type promoV02UserRepoStub struct {
	UserRepository
	updateBalanceCalls atomic.Int32
	lastDelta          float64
}

func (r *promoV02UserRepoStub) UpdateBalance(_ context.Context, _ int64, delta float64) error {
	r.updateBalanceCalls.Add(1)
	r.lastDelta = delta
	return nil
}

func newPostgresMockEntClientForPromoTest(t *testing.T) (*dbent.Client, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	drv := dbent.OpenDB(dbent.DialectPostgres, db)
	client := dbent.NewClient(dbent.Driver(drv))
	t.Cleanup(func() { _ = client.Close() })
	return client, mock
}

func TestV02_SettingService_GetPublicSettings_DisablesPromoCodeOnActiveSubsite(t *testing.T) {
	ctx := context.Background()
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyPromoCodeEnabled: "true",
			SettingKeySiteName:         "Main Brand",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	mainPub, err := svc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.True(t, mainPub.PromoCodeEnabled)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           10,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.net",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "Partner",
	})
	subPub, err := svc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.PromoCodeEnabled)

	injAny, err := svc.GetPublicSettingsForInjection(subCtx)
	require.NoError(t, err)
	inj, ok := injAny.(*PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.False(t, inj.PromoCodeEnabled)
}

func TestV02_PromoService_BlocksSubsiteHostAndSubsiteUser(t *testing.T) {
	activePromo := &PromoCode{
		ID:          55,
		Code:        "WELCOME50",
		BonusAmount: 50,
		MaxUses:     100,
		UsedCount:   0,
		Status:      PromoCodeStatusActive,
	}
	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID:           10,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.net",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "Partner",
	})

	t.Run("ValidatePromoCode rejects active subsite context without hitting repo", func(t *testing.T) {
		pRepo := &promoV02RepoStub{code: activePromo}
		svc := NewPromoService(pRepo, nil, nil, nil, nil)

		got, err := svc.ValidatePromoCode(subCtx, "WELCOME50")
		require.Nil(t, got)
		require.ErrorIs(t, err, ErrPromoCodeDisabled)
		require.Zero(t, pRepo.getByCodeCalls.Load())

		gotMain, err := svc.ValidatePromoCode(context.Background(), "WELCOME50")
		require.NoError(t, err)
		require.NotNil(t, gotMain)
		require.Equal(t, int32(1), pRepo.getByCodeCalls.Load())
	})

	t.Run("ApplyPromoCode rejects active subsite context before opening tx", func(t *testing.T) {
		client, mock := newPostgresMockEntClientForPromoTest(t)
		pRepo := &promoV02RepoStub{code: activePromo}
		uRepo := &promoV02UserRepoStub{}
		svc := NewPromoService(pRepo, uRepo, nil, client, nil)

		err := svc.ApplyPromoCode(subCtx, 101, "WELCOME50")
		require.ErrorIs(t, err, ErrPromoCodeDisabled)
		require.Zero(t, pRepo.getForUpdateCalls.Load())
		require.Zero(t, uRepo.updateBalanceCalls.Load())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ApplyPromoCode locks users.subsite_id FOR UPDATE on Postgres and rejects subsite user even on main host", func(t *testing.T) {
		client, mock := newPostgresMockEntClientForPromoTest(t)
		pRepo := &promoV02RepoStub{code: activePromo}
		uRepo := &promoV02UserRepoStub{}
		svc := NewPromoService(pRepo, uRepo, nil, client, nil)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT subsite_id FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
			WithArgs(int64(202)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(10)))
		mock.ExpectRollback()

		// Main-site context (e.g. OAuth callback or direct API call on main host),
		// but DB row has subsite_id = 10 -> MUST fail closed with ErrPromoCodeDisabled!
		err := svc.ApplyPromoCode(context.Background(), 202, "WELCOME50")
		require.ErrorIs(t, err, ErrPromoCodeDisabled)
		require.Zero(t, pRepo.getForUpdateCalls.Load())
		require.Zero(t, uRepo.updateBalanceCalls.Load())
		require.Zero(t, pRepo.createUsageCalls.Load())
		require.Zero(t, pRepo.incrementUsageCalls.Load())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ApplyPromoCode succeeds for main-site user with NULL subsite_id", func(t *testing.T) {
		client, mock := newPostgresMockEntClientForPromoTest(t)
		pRepo := &promoV02RepoStub{code: activePromo}
		uRepo := &promoV02UserRepoStub{}
		svc := NewPromoService(pRepo, uRepo, nil, client, nil)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT subsite_id FROM users WHERE id = \$1 AND deleted_at IS NULL FOR UPDATE`).
			WithArgs(int64(303)).
			WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(nil))
		mock.ExpectCommit()

		err := svc.ApplyPromoCode(context.Background(), 303, "WELCOME50")
		require.NoError(t, err)
		require.Equal(t, int32(1), pRepo.getForUpdateCalls.Load())
		require.Equal(t, int32(1), uRepo.updateBalanceCalls.Load())
		require.InDelta(t, 50.0, uRepo.lastDelta, 1e-9)
		require.Equal(t, int32(1), pRepo.createUsageCalls.Load())
		require.Equal(t, int32(1), pRepo.incrementUsageCalls.Load())
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ApplyPromoCode rejects concurrent subsite host requests with zero side effects", func(t *testing.T) {
		pRepo := &promoV02RepoStub{code: activePromo}
		uRepo := &promoV02UserRepoStub{}
		svc := NewPromoService(pRepo, uRepo, nil, nil, nil)

		var wg sync.WaitGroup
		const workers = 16
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(uid int64) {
				defer wg.Done()
				errs <- svc.ApplyPromoCode(subCtx, uid, "WELCOME50")
			}(int64(400 + i))
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.ErrorIs(t, err, ErrPromoCodeDisabled)
		}
		require.Zero(t, pRepo.getForUpdateCalls.Load())
		require.Zero(t, uRepo.updateBalanceCalls.Load())
	})
}
