//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
	"testing"
	"time"
)

func newEmailOAuthAutoAuthService(
	userRepo UserRepository,
	settings map[string]string,
	quotaRepo UserPlatformQuotaRepository,
) *AuthService {
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-secret",
			ExpireHour:               1,
			AccessTokenExpireMinutes: 60,
			RefreshTokenExpireDays:   7,
		},
		Default: config.DefaultConfig{
			UserBalance:     3.5,
			UserConcurrency: 2,
		},
	}

	settingService := NewSettingService(&settingRepoStub{values: settings}, cfg)

	return NewAuthService(
		nil, // entClient — nil, updateUserSignupSource early return
		userRepo,
		nil, // redeemRepo — invitationCode="" 时不触发
		&refreshTokenCacheStub{},
		cfg,
		settingService,
		nil, // emailService
		nil, // turnstileService
		nil, // emailQueueService
		nil, // promoService
		nil, // defaultSubAssigner — nil, assignSubscriptions early return
		nil, // affiliateService — nil, bindOAuthAffiliate early return
		quotaRepo,
	)
}

func TestEmailOAuthAuto_SnapshotsPlatformQuotaDefaults(t *testing.T) {
	userRepo := &userRepoStub{nextID: 88}
	quotaRepo := &userPlatformQuotaRepoStub{}

	svc := newEmailOAuthAutoAuthService(
		userRepo,
		map[string]string{
			SettingKeyRegistrationEnabled:   "true",
			SettingKeyDefaultPlatformQuotas: `{"gemini": {"monthly": 100.0}}`,
		},
		quotaRepo,
	)

	user, created, err := svc.createEmailOAuthUser(
		context.Background(),
		"newoauth@example.com",
		"newoauth",
		"github",
		"", // invitationCode
		"", // affiliateCode
	)
	require.NoError(t, err)
	require.True(t, created)
	require.NotNil(t, user)
	require.Equal(t, int64(88), user.ID)

	require.Len(t, quotaRepo.bulkInsertCalls, 1, "createEmailOAuthUser must snapshot platform quotas via BulkInsertInitial")

	records := quotaRepo.bulkInsertCalls[0]
	var geminiRecord *UserPlatformQuotaRecord
	for i := range records {
		if records[i].Platform == "gemini" {
			geminiRecord = &records[i]
			break
		}
	}
	require.NotNil(t, geminiRecord, "expected gemini platform record")
	require.NotNil(t, geminiRecord.MonthlyLimitUSD)
	require.InDelta(t, 100.0, *geminiRecord.MonthlyLimitUSD, 0.0001)
}

// 第三方登录（OAuth/passkey）不得绕过已启用账号的登录二次验证：
// 该判定必须与密码登录同口径（覆盖 TOTP / Passkey / 双因子），且功能总开关关闭/账号未开 2FA 时不能误伤正常登录。
func TestLoginRequiresTOTPSharedAcrossLoginEntrypoints(t *testing.T) {
	ctx := context.Background()

	t.Run("totp开且账号已启用：必须挑战", func(t *testing.T) {
		svc := newEmailOAuthAutoAuthService(
			&userRepoStub{nextID: 1},
			map[string]string{SettingKeyTotpEnabled: "true"},
			nil,
		)
		factors, err := svc.loginRequiredFactors(ctx, &User{ID: 7, TotpEnabled: true})
		require.NoError(t, err)
		require.Equal(t, []Factor{FactorTOTP}, factors)
	})

	t.Run("账号未启用TOTP：不误伤", func(t *testing.T) {
		svc := newEmailOAuthAutoAuthService(
			&userRepoStub{nextID: 1},
			map[string]string{SettingKeyTotpEnabled: "true"},
			nil,
		)
		factors, err := svc.loginRequiredFactors(ctx, &User{ID: 7, TotpEnabled: false})
		require.NoError(t, err)
		require.Empty(t, factors)
	})

	t.Run("功能总开关关闭：不误伤", func(t *testing.T) {
		svc := newEmailOAuthAutoAuthService(
			&userRepoStub{nextID: 1},
			map[string]string{SettingKeyTotpEnabled: "false"},
			nil,
		)
		factors, err := svc.loginRequiredFactors(ctx, &User{ID: 7, TotpEnabled: true})
		require.NoError(t, err)
		require.Empty(t, factors)
	})

	t.Run("nil用户：fail-closed 返回错误", func(t *testing.T) {
		svc := newEmailOAuthAutoAuthService(&userRepoStub{nextID: 1}, map[string]string{SettingKeyTotpEnabled: "true"}, nil)
		factors, err := svc.loginRequiredFactors(ctx, nil)
		require.ErrorIs(t, err, ErrTwoFactorPolicyUnavailable)
		require.Empty(t, factors)
	})

	t.Run("设置读取失败：fail-closed 仍要求挑战", func(t *testing.T) {
		repo := &settingRepoStub{values: map[string]string{}, err: errors.New("settings db down")}
		svc := NewSettingService(repo, &config.Config{})
		require.True(t, svc.LoginRequiresTOTP(ctx, &User{ID: 7, TotpEnabled: true}))
	})
}

func newEntTestClientForOAuthStageC(t *testing.T) *dbent.Client {
	t.Helper()
	dbName := fmt.Sprintf("file:auth_email_oauth_stagec_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, EnsureAuthIdentitySQLiteTables(context.Background(), db))
	return client
}

func TestEmailOAuthAuto_StageCSubjectHashLookupAndNoPlaintextEmailMetadata(t *testing.T) {
	ctx := context.Background()
	client := newEntTestClientForOAuthStageC(t)
	svc := &AuthService{entClient: client}

	// Create backing user row required by auth_identities foreign key.
	u, err := CreateUserSQL(ctx, client, &User{Email: "stagec@example.com", PasswordHash: "hashed-password", Role: RoleUser, Status: StatusActive, Concurrency: 1})
	require.NoError(t, err)

	// 1) ensureEmailOAuthIdentity must not persist plaintext "email" into metadata on create or update.
	require.NoError(t, svc.ensureEmailOAuthIdentity(ctx, u.ID, EmailOAuthIdentityInput{
		ProviderType:    "github",
		ProviderKey:     "github",
		ProviderSubject: "gh-subject-123",
		Email:           "stagec@example.com",
		EmailVerified:   true,
		Username:        "stagec",
		DisplayName:     "Stage C",
	}))

	row, err := GetAuthIdentityByProviderSubject(ctx, client, "github", "github", NewAuthIdentitySubjectMatch("github", "gh-subject-123"))
	require.NoError(t, err)
	require.NotContains(t, row.Metadata, "email", "plaintext email must not be written to auth_identities.metadata")
	require.Equal(t, true, row.Metadata["email_verified"])
	require.Equal(t, "stagec", row.Metadata["username"])

	// Update existing identity and confirm plaintext email is still absent.
	require.NoError(t, svc.ensureEmailOAuthIdentity(ctx, u.ID, EmailOAuthIdentityInput{
		ProviderType:    "github",
		ProviderKey:     "github",
		ProviderSubject: "gh-subject-123",
		Email:           "new-email@example.com",
		EmailVerified:   true,
		Username:        "stagec-updated",
	}))
	row, err = GetAuthIdentityByID(ctx, client, row.ID)
	require.NoError(t, err)
	require.NotContains(t, row.Metadata, "email")
	require.Equal(t, "stagec-updated", row.Metadata["username"])

	// 2) lookupOAuthIdentityBoundEmail must resolve rows scrubbed to hash-only (provider_subject = NULL)
	// via NewAuthIdentitySubjectMatch rather than plaintext-only lookup.
	_, err = client.ExecContext(ctx,
		`UPDATE auth_identities SET provider_subject = NULL, metadata = $1 WHERE id = $2`,
		`{"email":"Legacy-Bound@Example.COM"}`, row.ID,
	)
	require.NoError(t, err)

	got := svc.lookupOAuthIdentityBoundEmail(ctx, "github", "github", "gh-subject-123")
	require.Equal(t, "legacy-bound@example.com", got)
}

type emailOAuthRaceUserRepo struct {
	UserRepository
	existing      *User
	getByEmailCnt int
	createErr     error
	updatedUsers  []*User
}

func (r *emailOAuthRaceUserRepo) GetByEmail(_ context.Context, _ string) (*User, error) {
	r.getByEmailCnt++
	// First read simulates a concurrent registration race before the existing user is visible.
	if r.getByEmailCnt == 1 {
		return nil, ErrUserNotFound
	}
	if r.existing == nil {
		return nil, ErrUserNotFound
	}
	cp := *r.existing
	return &cp, nil
}

func (r *emailOAuthRaceUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if r.existing != nil && r.existing.ID == id {
		cp := *r.existing
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func (r *emailOAuthRaceUserRepo) Create(_ context.Context, _ *User) error {
	return r.createErr
}

func (r *emailOAuthRaceUserRepo) CreateWithEmailAliasGuard(_ context.Context, _ *User) error {
	return r.createErr
}

func (r *emailOAuthRaceUserRepo) Update(_ context.Context, u *User, _ UserUpdateFields) error {
	cp := *u
	r.updatedUsers = append(r.updatedUsers, &cp)
	return nil
}

type racePromoCodeRepoSpy struct {
	PromoCodeRepository
	calls int
}

func (s *racePromoCodeRepoSpy) GetByCodeForUpdate(_ context.Context, _ string) (*PromoCode, error) {
	s.calls++
	return nil, ErrPromoCodeNotFound
}

func TestEmailOAuthAuto_ErrEmailExistsRaceReturnsCreatedFalseAndEnforces2FA(t *testing.T) {
	ctx := context.Background()

	t.Run("ErrEmailExists race with 2FA-enabled existing user enforces 2FA and writes no identity", func(t *testing.T) {
		client := newEntTestClientForOAuthStageC(t)
		existingDB, err := CreateUserSQL(ctx, client, &User{
			Email:        "race-2fa@example.com",
			PasswordHash: "hashed-password",
			Role:         RoleUser,
			Status:       StatusActive,
			Concurrency:  1,
			TotpEnabled:  true,
		})
		require.NoError(t, err)
		existingDB.TotpEnabled = true

		raceRepo := &emailOAuthRaceUserRepo{
			existing:  existingDB,
			createErr: ErrEmailExists,
		}
		promoSpy := &racePromoCodeRepoSpy{}
		cfg := &config.Config{
			JWT: config.JWTConfig{
				Secret:                   "test-secret",
				ExpireHour:               1,
				AccessTokenExpireMinutes: 60,
				RefreshTokenExpireDays:   7,
			},
		}
		settings := NewSettingService(&settingRepoStub{values: map[string]string{
			SettingKeyRegistrationEnabled: "true",
			SettingKeyTotpEnabled:         "true",
			SettingKeyPromoCodeEnabled:    "true",
		}}, cfg)
		promoSvc := NewPromoService(promoSpy, raceRepo, nil, client, nil)
		svc := NewAuthService(client, raceRepo, nil, &refreshTokenCacheStub{}, cfg, settings, nil, nil, nil, promoSvc, nil, nil, nil)

		pair, user, err := svc.LoginOrRegisterVerifiedEmailOAuthWithSignupCodes(ctx, EmailOAuthIdentityInput{
			ProviderType:    "github",
			ProviderKey:     "github",
			ProviderSubject: "gh-attacker-race-subj",
			Email:           "race-2fa@example.com",
			EmailVerified:   true,
			Username:        "attacker",
		}, "", "", "WELCOME10")
		require.ErrorIs(t, err, ErrLoginTOTPRequired, "ErrEmailExists race must NOT bypass 2FA enforcement")
		require.Nil(t, pair)
		require.NotNil(t, user)
		require.Equal(t, existingDB.ID, user.ID)
		require.Zero(t, promoSpy.calls, "existing user recovered after ErrEmailExists race must NOT receive signup promo code")
		require.Empty(t, raceRepo.updatedUsers, "must not mutate existing user before 2FA passes")

		_, idErr := GetAuthIdentityByProviderSubject(ctx, client, "github", "github", NewAuthIdentitySubjectMatch("github", "gh-attacker-race-subj"))
		require.True(t, IsAuthIdentitySQLNotFound(idErr), "must NOT bind OAuth identity before 2FA passes")
	})

	t.Run("createEmailOAuthUser returns created=false on ErrEmailExists recovery", func(t *testing.T) {
		existing := &User{
			ID:          909,
			Email:       "race-direct@example.com",
			Role:        RoleUser,
			Status:      StatusActive,
			TotpEnabled: true,
		}
		raceRepo := &emailOAuthRaceUserRepo{
			existing:      existing,
			getByEmailCnt: 1, // direct call to createEmailOAuthUser triggers the second GetByEmail
			createErr:     ErrEmailExists,
		}
		svc := newEmailOAuthAutoAuthService(raceRepo, map[string]string{
			SettingKeyRegistrationEnabled: "true",
		}, nil)

		got, created, err := svc.createEmailOAuthUser(ctx, "race-direct@example.com", "direct", "google", "", "")
		require.NoError(t, err)
		require.False(t, created, "recovering existing user on ErrEmailExists must NEVER return created=true")
		require.NotNil(t, got)
		require.Equal(t, existing.ID, got.ID)
	})

	t.Run("ErrEmailExists race without 2FA still treats user as existing and skips promo code", func(t *testing.T) {
		client := newEntTestClientForOAuthStageC(t)
		existingDB, err := CreateUserSQL(ctx, client, &User{
			Email:        "race-no2fa@example.com",
			PasswordHash: "hashed-password",
			Role:         RoleUser,
			Status:       StatusActive,
			Concurrency:  1,
		})
		require.NoError(t, err)

		raceRepo := &emailOAuthRaceUserRepo{
			existing:  existingDB,
			createErr: ErrEmailExists,
		}
		promoSpy := &racePromoCodeRepoSpy{}
		cfg := &config.Config{
			JWT: config.JWTConfig{
				Secret:                   "test-secret",
				ExpireHour:               1,
				AccessTokenExpireMinutes: 60,
				RefreshTokenExpireDays:   7,
			},
		}
		settings := NewSettingService(&settingRepoStub{values: map[string]string{
			SettingKeyRegistrationEnabled: "true",
			SettingKeyPromoCodeEnabled:    "true",
		}}, cfg)
		promoSvc := NewPromoService(promoSpy, raceRepo, nil, client, nil)
		svc := NewAuthService(client, raceRepo, nil, &refreshTokenCacheStub{}, cfg, settings, nil, nil, nil, promoSvc, nil, nil, nil)

		pair, user, err := svc.LoginOrRegisterVerifiedEmailOAuthWithSignupCodes(ctx, EmailOAuthIdentityInput{
			ProviderType:    "google",
			ProviderKey:     "google",
			ProviderSubject: "g-race-no2fa-subj",
			Email:           "race-no2fa@example.com",
			EmailVerified:   true,
			Username:        "user",
		}, "", "", "WELCOME10")
		require.NoError(t, err)
		require.NotNil(t, pair)
		require.Equal(t, existingDB.ID, user.ID)
		require.Zero(t, promoSpy.calls, "existing user recovered after ErrEmailExists race must NOT apply signup promo code")
	})

	t.Run("ErrEmailExists race returns ErrEmailExists when GetByEmail finds no exact match", func(t *testing.T) {
		raceRepo := &emailOAuthRaceUserRepo{
			existing:      nil,
			getByEmailCnt: 1,
			createErr:     ErrEmailExists,
		}
		svc := newEmailOAuthAutoAuthService(raceRepo, map[string]string{
			SettingKeyRegistrationEnabled: "true",
		}, nil)

		got, created, err := svc.createEmailOAuthUser(ctx, "alias+1@gmail.com", "alias", "github", "", "")
		require.ErrorIs(t, err, ErrEmailExists)
		require.False(t, created)
		require.Nil(t, got)
	})
}
