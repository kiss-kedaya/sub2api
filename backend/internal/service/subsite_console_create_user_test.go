//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type createOwnerUserTestSubsiteRepo struct {
	SubsiteRepository
	mu                 sync.Mutex
	dailyNewUsersCalls int
	auditLogs          []SubsiteAuditLog
}

func (r *createOwnerUserTestSubsiteRepo) IncrementDailyNewUsers(_ context.Context, _ int64, _ time.Time, delta int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dailyNewUsersCalls += int(delta)
	return nil
}

func (r *createOwnerUserTestSubsiteRepo) CreateAuditLog(_ context.Context, entry *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry != nil {
		r.auditLogs = append(r.auditLogs, *entry)
	}
	return nil
}

type createOwnerUserTestUserRepo struct {
	UserRepository
	mu             sync.Mutex
	nextID         int64
	byEmail        map[string]*User
	byAlias        map[string]*User
	created        []*User
	forceCreateErr error
}

func newCreateOwnerUserTestUserRepo() *createOwnerUserTestUserRepo {
	return &createOwnerUserTestUserRepo{
		nextID:  2000,
		byEmail: make(map[string]*User),
		byAlias: make(map[string]*User),
	}
}

func (r *createOwnerUserTestUserRepo) seed(u *User) {
	r.mu.Lock()
	defer r.mu.Unlock()
	norm := strings.ToLower(strings.TrimSpace(u.Email))
	r.byEmail[norm] = u
	if alias := NormalizeEmailForAliasDedup(norm); alias != "" {
		r.byAlias[alias] = u
	}
}

func (r *createOwnerUserTestUserRepo) ExistsByEmail(_ context.Context, email string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.byEmail[strings.ToLower(strings.TrimSpace(email))]
	return ok, nil
}

func (r *createOwnerUserTestUserRepo) ExistsByEmailAlias(_ context.Context, email string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	alias := NormalizeEmailForAliasDedup(strings.ToLower(strings.TrimSpace(email)))
	if alias == "" {
		return false, nil
	}
	_, ok := r.byAlias[alias]
	return ok, nil
}

func (r *createOwnerUserTestUserRepo) CreateWithEmailAliasGuard(_ context.Context, user *User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forceCreateErr != nil {
		return r.forceCreateErr
	}
	norm := strings.ToLower(strings.TrimSpace(user.Email))
	if _, ok := r.byEmail[norm]; ok {
		return ErrEmailExists
	}
	if alias := NormalizeEmailForAliasDedup(norm); alias != "" {
		if _, ok := r.byAlias[alias]; ok {
			return ErrEmailExists
		}
		r.byAlias[alias] = user
	}
	r.nextID++
	user.ID = r.nextID
	if user.CreatedAt.IsZero() {
		user.CreatedAt = time.Now().UTC()
	}
	cp := *user
	r.byEmail[norm] = &cp
	r.created = append(r.created, &cp)
	return nil
}

type createOwnerUserTestSettingRepo struct {
	SettingRepository
	values map[string]string
}

func (r *createOwnerUserTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

type createOwnerUserTestAffiliateBinder struct {
	boundCalls int
	lastUserID int64
	lastOwner  int64
}

func (b *createOwnerUserTestAffiliateBinder) BindInviterIfEmpty(_ context.Context, userID, inviterID int64) (bool, error) {
	b.boundCalls++
	b.lastUserID = userID
	b.lastOwner = inviterID
	return true, nil
}

func TestSubsiteConsoleService_CreateOwnerUser_EnforcesTenantRoleZeroBalanceAndRedaction(t *testing.T) {
	ctx := context.Background()
	subRepo := &createOwnerUserTestSubsiteRepo{}
	userRepo := newCreateOwnerUserTestUserRepo()
	binder := &createOwnerUserTestAffiliateBinder{}
	cfg := &config.Config{
		Default: config.DefaultConfig{
			UserBalance:     100, // Must NOT be inherited
			UserConcurrency: 6,
		},
	}
	settingSvc := NewSettingService(&createOwnerUserTestSettingRepo{
		values: map[string]string{
			SettingKeyDefaultBalance:       "88.8",
			SettingKeyDefaultConcurrency:   "12",
			SettingKeyDefaultUserRPMLimit:  "240",
			SettingKeyDefaultSubscriptions: `[{"group_id":1,"validity_days":30}]`,
		},
	}, cfg)

	subSvc := NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, binder)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	subsite := &Subsite{ID: 42, OwnerUserID: 901, Status: SubsiteStatusActive}

	summary, err := consoleSvc.CreateOwnerUser(ctx, subsite, CreateSubsiteUserInput{
		Email:    "  User.One@Example.COM ",
		Password: "VerySecretPassword!9",
		Username: "  Demo User ",
	})
	require.NoError(t, err)
	require.NotNil(t, summary)
	require.Equal(t, "user.one@example.com", summary.Email)
	require.Equal(t, "Demo User", summary.Username)
	require.Equal(t, StatusActive, summary.Status)
	require.Equal(t, int64(42), summary.SubsiteID)
	require.Zero(t, summary.Balance)

	require.Len(t, userRepo.created, 1)
	persisted := userRepo.created[0]
	require.Equal(t, RoleUser, persisted.Role)
	require.Equal(t, StatusActive, persisted.Status)
	require.Zero(t, persisted.Balance, "manual subsite user must always start with zero balance")
	require.Equal(t, 12, persisted.Concurrency)
	require.Equal(t, 240, persisted.RPMLimit)
	require.NotNil(t, persisted.SubsiteID)
	require.Equal(t, int64(42), *persisted.SubsiteID)
	require.NotNil(t, persisted.SubsiteBoundAt)
	require.True(t, persisted.CheckPassword("VerySecretPassword!9"))
	require.NotEqual(t, "VerySecretPassword!9", persisted.PasswordHash)
	require.Equal(t, 1, subRepo.dailyNewUsersCalls)
	require.Equal(t, 1, binder.boundCalls)
	require.Equal(t, persisted.ID, binder.lastUserID)
	require.Equal(t, int64(901), binder.lastOwner)

	// Verify audit logger scrubs any password fields if accidentally passed.
	consoleSvc.RecordAuditLog(ctx, subsite.ID, subsite.OwnerUserID, "subsite.user.create", "user", "2001", map[string]any{
		"email":    persisted.Email,
		"password": "VerySecretPassword!9",
		"username": persisted.Username,
	}, "127.0.0.1")
	require.Len(t, subRepo.auditLogs, 1)
	rawDetail, err := json.Marshal(subRepo.auditLogs[0].DetailJSON)
	require.NoError(t, err)
	require.NotContains(t, string(rawDetail), "VerySecretPassword!9")
	require.NotContains(t, string(rawDetail), "password")
	require.Contains(t, string(rawDetail), "user.one@example.com")
}

func TestSubsiteConsoleService_CreateOwnerUser_RejectsBlacklistDuplicatesRaceAndInvalidInputs(t *testing.T) {
	ctx := context.Background()
	subRepo := &createOwnerUserTestSubsiteRepo{}
	userRepo := newCreateOwnerUserTestUserRepo()
	otherSubID := int64(999)
	userRepo.seed(&User{ID: 1, Email: "taken@example.com", SubsiteID: nil})
	userRepo.seed(&User{ID: 2, Email: "alice@gmail.com", SubsiteID: &otherSubID})

	settingSvc := NewSettingService(&createOwnerUserTestSettingRepo{
		values: map[string]string{
			SettingKeyRegistrationEmailBlacklist: `["banned@example.com"]`,
		},
	}, &config.Config{})

	subSvc := NewSubsiteService(subRepo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	activeSub := &Subsite{ID: 42, OwnerUserID: 901, Status: SubsiteStatusActive}

	t.Run("inactive subsite rejected", func(t *testing.T) {
		for _, status := range []string{SubsiteStatusPending, SubsiteStatusSuspended, SubsiteStatusClosed} {
			_, err := consoleSvc.CreateOwnerUser(ctx, &Subsite{ID: 42, OwnerUserID: 901, Status: status}, CreateSubsiteUserInput{
				Email:    "fresh@example.com",
				Password: "Password123!",
			})
			require.ErrorIs(t, err, ErrSubsiteInactive)
		}
	})

	t.Run("blacklisted email rejected", func(t *testing.T) {
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "BANNED@example.com",
			Password: "Password123!",
		})
		require.ErrorIs(t, err, ErrEmailBlocked)
	})

	t.Run("reserved synthetic email rejected", func(t *testing.T) {
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "u1@linuxdo-connect.invalid",
			Password: "Password123!",
		})
		require.ErrorIs(t, err, ErrEmailReserved)
	})

	t.Run("exact duplicate returns neutral ErrEmailExists", func(t *testing.T) {
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "TAKEN@example.com",
			Password: "Password123!",
		})
		require.ErrorIs(t, err, ErrEmailExists)
	})

	t.Run("inbox alias duplicate returns neutral ErrEmailExists", func(t *testing.T) {
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "a.lice+tag@gmail.com",
			Password: "Password123!",
		})
		require.ErrorIs(t, err, ErrEmailExists)
	})

	t.Run("concurrent create ErrEmailExists race preserved", func(t *testing.T) {
		userRepo.forceCreateErr = ErrEmailExists
		defer func() { userRepo.forceCreateErr = nil }()
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "race@example.com",
			Password: "Password123!",
		})
		require.ErrorIs(t, err, ErrEmailExists)
	})

	t.Run("unexpected DB create error returns ErrServiceUnavailable", func(t *testing.T) {
		userRepo.forceCreateErr = errors.New("connection reset")
		defer func() { userRepo.forceCreateErr = nil }()
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "dberr@example.com",
			Password: "Password123!",
		})
		require.ErrorIs(t, err, ErrServiceUnavailable)
	})

	t.Run("invalid password and username rejected", func(t *testing.T) {
		for _, pwd := range []string{"", "1234567", "        ", strings.Repeat("x", 73)} {
			_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
				Email:    "pwdcheck@example.com",
				Password: pwd,
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "INVALID_PASSWORD")
		}
		_, err := consoleSvc.CreateOwnerUser(ctx, activeSub, CreateSubsiteUserInput{
			Email:    "namecheck@example.com",
			Password: "Password123!",
			Username: "<img src=x onerror=alert(1)>",
		})
		require.ErrorIs(t, err, ErrUsernameInvalid)
	})

	require.Empty(t, userRepo.created)
}

func TestSubsiteConsoleService_CreateOwnerUser_HonorsZeroDefaultConcurrency(t *testing.T) {
	ctx := context.Background()
	subRepo := &createOwnerUserTestSubsiteRepo{}
	userRepo := newCreateOwnerUserTestUserRepo()
	cfg := &config.Config{
		Default: config.DefaultConfig{
			UserBalance:     100,
			UserConcurrency: 6,
		},
	}
	settingSvc := NewSettingService(&createOwnerUserTestSettingRepo{
		values: map[string]string{
			SettingKeyDefaultConcurrency: "0",
		},
	}, cfg)

	subSvc := NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	subsite := &Subsite{ID: 42, OwnerUserID: 901, Status: SubsiteStatusActive}

	_, err := consoleSvc.CreateOwnerUser(ctx, subsite, CreateSubsiteUserInput{
		Email:    "unlimited-subsite@example.com",
		Password: "VerySecretPassword!9",
	})
	require.NoError(t, err)
	require.Len(t, userRepo.created, 1)
	require.Equal(t, 0, userRepo.created[0].Concurrency)
}
