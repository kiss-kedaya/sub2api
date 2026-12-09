//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/authidentity"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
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

	user, err := svc.createEmailOAuthUser(
		context.Background(),
		"newoauth@example.com",
		"newoauth",
		"github",
		"", // invitationCode
		"", // affiliateCode
	)
	require.NoError(t, err)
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
	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestEmailOAuthAuto_StageCSubjectHashLookupAndNoPlaintextEmailMetadata(t *testing.T) {
	ctx := context.Background()
	client := newEntTestClientForOAuthStageC(t)
	svc := &AuthService{entClient: client}

	// Create backing user row required by auth_identities foreign key.
	u, err := client.User.Create().
		SetEmail("stagec@example.com").
		SetPasswordHash("hashed-password").
		SetRole(RoleUser).
		SetStatus(StatusActive).
		SetConcurrency(1).
		Save(ctx)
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

	row, err := client.AuthIdentity.Query().
		Where(
			authidentity.ProviderTypeEQ("github"),
			authidentity.ProviderKeyEQ("github"),
			AuthIdentitySubjectLookupPredicate("github", "gh-subject-123"),
		).
		Only(ctx)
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
	row, err = client.AuthIdentity.Get(ctx, row.ID)
	require.NoError(t, err)
	require.NotContains(t, row.Metadata, "email")
	require.Equal(t, "stagec-updated", row.Metadata["username"])

	// 2) lookupOAuthIdentityBoundEmail must resolve rows scrubbed to hash-only (provider_subject = NULL)
	// via AuthIdentitySubjectLookupPredicate rather than ProviderSubjectEQ.
	_, err = client.AuthIdentity.UpdateOneID(row.ID).
		ClearProviderSubject().
		SetMetadata(map[string]any{"email": "Legacy-Bound@Example.COM"}).
		Save(ctx)
	require.NoError(t, err)

	got := svc.lookupOAuthIdentityBoundEmail(ctx, "github", "github", "gh-subject-123")
	require.Equal(t, "legacy-bound@example.com", got)
}
