//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type promoGuardPromoRepoSpy struct {
	PromoCodeRepository
	appliedCalls []string
}

func (s *promoGuardPromoRepoSpy) GetByCodeForUpdate(_ context.Context, code string) (*PromoCode, error) {
	s.appliedCalls = append(s.appliedCalls, code)
	return nil, ErrPromoCodeNotFound
}

type promoGuardUserRepo struct {
	mainHostCompatUserRepo
	client     *dbent.Client
	extraUsers map[int64]*User
	getByIDErr error
}

func (r *promoGuardUserRepo) insertSQLiteUser(ctx context.Context, u *User) error {
	if r.client == nil || u == nil {
		return nil
	}
	execClient := r.client
	if tx := dbent.TxFromContext(ctx); tx != nil {
		execClient = tx.Client()
	}
	var subID any
	if u.SubsiteID != nil {
		subID = *u.SubsiteID
	}
	_, err := execClient.ExecContext(
		ctx,
		`INSERT OR REPLACE INTO users (id, email, password_hash, subsite_id) VALUES (?, ?, ?, ?)`,
		u.ID,
		u.Email,
		"test-hash",
		subID,
	)
	return err
}

func (r *promoGuardUserRepo) Create(ctx context.Context, u *User) error {
	if err := r.mainHostCompatUserRepo.Create(ctx, u); err != nil {
		return err
	}
	return r.insertSQLiteUser(ctx, u)
}

func (r *promoGuardUserRepo) CreateWithEmailAliasGuard(ctx context.Context, u *User) error {
	if err := r.mainHostCompatUserRepo.CreateWithEmailAliasGuard(ctx, u); err != nil {
		return err
	}
	return r.insertSQLiteUser(ctx, u)
}

func (r *promoGuardUserRepo) GetByID(ctx context.Context, id int64) (*User, error) {
	if r.getByIDErr != nil {
		return nil, r.getByIDErr
	}
	if u, ok := r.extraUsers[id]; ok {
		cp := *u
		return &cp, nil
	}
	return r.mainHostCompatUserRepo.GetByID(ctx, id)
}

func newPromoGuardTestEntClient(t *testing.T) *dbent.Client {
	t.Helper()
	dbName := fmt.Sprintf("file:auth_promo_guard_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestAuthService_BlocksPromoCodeForSubsiteAndAutoBindRegistrations(t *testing.T) {
	ctx := context.Background()
	client := newPromoGuardTestEntClient(t)

	ownerAuto := int64(3101)
	subAutoID := int64(51)

	base := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subAutoID: {
				ID:                subAutoID,
				OwnerUserID:       ownerAuto,
				Status:            SubsiteStatusActive,
				SiteName:          "AutoPromoSub",
				MainSiteAffPolicy: SubsiteMainSiteAffPolicyAutoBindSubsite,
			},
		},
		userSubsite: map[int64]*int64{},
	}
	subRepo := &mainHostCompatSubsiteRepo{
		wlSubsiteRepoStub: &wlSubsiteRepoStub{m3StubSubsiteRepo: base},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	affRepo := &mainHostCompatAffRepo{
		advAffiliateRepo: advAffiliateRepo{
			summaries: map[int64]*AffiliateSummary{
				ownerAuto: {UserID: ownerAuto, AffCode: "AUTO9999"},
			},
		},
		byCode: map[string]*AffiliateSummary{
			"AUTO9999": {UserID: ownerAuto, AffCode: "AUTO9999"},
		},
	}

	userRepo := &promoGuardUserRepo{
		client:     client,
		extraUsers: map[int64]*User{},
	}

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-secret",
			ExpireHour:               1,
			AccessTokenExpireMinutes: 60,
			RefreshTokenExpireDays:   7,
		},
	}
	settingSvc := NewSettingService(&settingRepoStub{values: map[string]string{
		SettingKeyRegistrationEnabled: "true",
		SettingKeyPromoCodeEnabled:    "true",
		SettingKeyAffiliateEnabled:    "true",
	}}, cfg)
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)
	subSvc.SetAffiliateBinder(affSvc)

	promoSpy := &promoGuardPromoRepoSpy{}
	promoSvc := NewPromoService(promoSpy, userRepo, nil, client, nil)

	authSvc := NewAuthService(
		client,
		userRepo,
		nil,
		&refreshTokenCacheStub{},
		cfg,
		settingSvc,
		nil,
		nil,
		nil,
		promoSvc,
		nil,
		affSvc,
		nil,
	)
	authSvc.SetSubsiteService(subSvc)

	subsiteCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:          subAutoID,
		OwnerUserID: ownerAuto,
		Status:      SubsiteStatusActive,
		SiteName:    "AutoPromoSub",
	})

	t.Run("email registration blocks promo code in active subsite context", func(t *testing.T) {
		promoSpy.appliedCalls = nil
		_, u, err := authSvc.RegisterWithVerification(subsiteCtx, "sub-email@example.test", "StrongPass123!", "", "MAINPROMO", "", "")
		require.NoError(t, err)
		require.NotNil(t, u.SubsiteID)
		require.Empty(t, promoSpy.appliedCalls, "active subsite email signup must not apply main-site promo code")
	})

	t.Run("email registration blocks promo code on main-host auto_bind_subsite", func(t *testing.T) {
		promoSpy.appliedCalls = nil
		_, u, err := authSvc.RegisterWithVerification(ctx, "autobind-email@example.test", "StrongPass123!", "", "MAINPROMO", "", "AUTO9999")
		require.NoError(t, err)
		require.NotNil(t, u.SubsiteID)
		require.Equal(t, subAutoID, *u.SubsiteID)
		require.Empty(t, promoSpy.appliedCalls, "auto_bind_subsite email signup must not apply main-site promo code")
	})

	t.Run("email registration applies promo code for normal main-site user", func(t *testing.T) {
		promoSpy.appliedCalls = nil
		_, u, err := authSvc.RegisterWithVerification(ctx, "main-email@example.test", "StrongPass123!", "", "MAINPROMO", "", "")
		require.NoError(t, err)
		require.Nil(t, u.SubsiteID)
		require.Equal(t, []string{"MAINPROMO"}, promoSpy.appliedCalls)
	})

	t.Run("OAuth registration blocks promo code in active subsite context and auto_bind_subsite", func(t *testing.T) {
		promoSpy.appliedCalls = nil
		_, uSub, err := authSvc.LoginOrRegisterOAuthWithTokenPairAndPromoCode(subsiteCtx, "sub-oauth@example.test", "suboauth", "", "", "MAINPROMO", "linuxdo")
		require.NoError(t, err)
		require.NotNil(t, uSub.SubsiteID)
		require.Empty(t, promoSpy.appliedCalls, "active subsite OAuth signup must not apply main-site promo code")

		promoSpy.appliedCalls = nil
		_, uAuto, err := authSvc.LoginOrRegisterOAuthWithTokenPairAndPromoCode(ctx, "auto-oauth@example.test", "autooauth", "", "AUTO9999", "MAINPROMO", "linuxdo")
		require.NoError(t, err)
		require.NotNil(t, uAuto.SubsiteID)
		require.Equal(t, subAutoID, *uAuto.SubsiteID)
		require.Empty(t, promoSpy.appliedCalls, "auto_bind_subsite OAuth signup must not apply main-site promo code")

		promoSpy.appliedCalls = nil
		_, uMain, err := authSvc.LoginOrRegisterOAuthWithTokenPairAndPromoCode(ctx, "main-oauth@example.test", "mainoauth", "", "", "MAINPROMO", "linuxdo")
		require.NoError(t, err)
		require.Nil(t, uMain.SubsiteID)
		require.Equal(t, []string{"MAINPROMO"}, promoSpy.appliedCalls)
	})

	t.Run("ApplyOAuthSignupPromoCode checks persisted user.SubsiteID and fails closed on lookup error", func(t *testing.T) {
		subID := subAutoID
		subUser := &User{ID: 8801, Email: "persisted-sub@example.test", SubsiteID: &subID}
		mainUser := &User{ID: 8802, Email: "persisted-main@example.test", SubsiteID: nil}
		userRepo.extraUsers[subUser.ID] = subUser
		userRepo.extraUsers[mainUser.ID] = mainUser
		require.NoError(t, userRepo.insertSQLiteUser(ctx, subUser))
		require.NoError(t, userRepo.insertSQLiteUser(ctx, mainUser))

		// Even on main-host ctx (cross-origin callback host), persisted SubsiteID blocks promo.
		promoSpy.appliedCalls = nil
		authSvc.ApplyOAuthSignupPromoCode(ctx, subUser.ID, "MAINPROMO")
		require.Empty(t, promoSpy.appliedCalls, "ApplyOAuthSignupPromoCode must block users with SubsiteID != nil")

		// Active subsite ctx blocks promo even for mainUser.
		promoSpy.appliedCalls = nil
		authSvc.ApplyOAuthSignupPromoCode(subsiteCtx, mainUser.ID, "MAINPROMO")
		require.Empty(t, promoSpy.appliedCalls, "ApplyOAuthSignupPromoCode must block in active subsite context")

		// Repo error fails closed.
		promoSpy.appliedCalls = nil
		userRepo.getByIDErr = errors.New("db down")
		authSvc.ApplyOAuthSignupPromoCode(ctx, mainUser.ID, "MAINPROMO")
		userRepo.getByIDErr = nil
		require.Empty(t, promoSpy.appliedCalls, "ApplyOAuthSignupPromoCode must fail closed when user lookup errors")

		// Nil userRepo fails closed without applying promo code.
		promoSpy.appliedCalls = nil
		authSvcNoUserRepo := NewAuthService(
			client,
			nil,
			nil,
			&refreshTokenCacheStub{},
			cfg,
			settingSvc,
			nil,
			nil,
			nil,
			promoSvc,
			nil,
			affSvc,
			nil,
		)
		authSvcNoUserRepo.ApplyOAuthSignupPromoCode(ctx, mainUser.ID, "MAINPROMO")
		require.Empty(t, promoSpy.appliedCalls, "ApplyOAuthSignupPromoCode must fail closed when userRepo is nil")

		// Normal main-site user still applies promo.
		promoSpy.appliedCalls = nil
		authSvc.ApplyOAuthSignupPromoCode(ctx, mainUser.ID, "MAINPROMO")
		require.Equal(t, []string{"MAINPROMO"}, promoSpy.appliedCalls)
	})
}
