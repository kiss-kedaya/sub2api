//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// loginTimingUserRepoStub 只实现 Login / ValidatePasswordCredentials 用到的 GetByEmail，其余方法未实现（调用即 panic）。
type loginTimingUserRepoStub struct {
	UserRepository
	byEmail map[string]*User
}

func (r *loginTimingUserRepoStub) GetByEmail(_ context.Context, email string) (*User, error) {
	if u, ok := r.byEmail[strings.ToLower(strings.TrimSpace(email))]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

// newLoginTimingService 返回带计数型比对注入的 AuthService，passwords 记录每次等成本比对收到的口令。
func newLoginTimingService(users ...*User) (*AuthService, *[]string) {
	repo := &loginTimingUserRepoStub{byEmail: make(map[string]*User, len(users))}
	for _, u := range users {
		repo.byEmail[strings.ToLower(u.Email)] = u
	}
	passwords := &[]string{}
	svc := &AuthService{
		userRepo: repo,
		passwordTimingEqualizer: func(password string) {
			*passwords = append(*passwords, password)
		},
	}
	return svc, passwords
}

func requireSameLoginError(t *testing.T, want, got error) {
	t.Helper()
	require.ErrorIs(t, got, ErrInvalidCredentials)
	require.Equal(t, infraerrors.Code(want), infraerrors.Code(got))
	require.Equal(t, infraerrors.Reason(want), infraerrors.Reason(got))
	require.Equal(t, infraerrors.Message(want), infraerrors.Message(got))
}

func TestLoginTiming_MissingUserRunsDummyCompareWithSameErrorAsWrongPassword(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right-password"), passwordHashCost)
	require.NoError(t, err)
	svc, passwords := newLoginTimingService(&User{
		ID: 1, Email: "exists@example.com", PasswordHash: string(hash), Status: StatusActive,
	})

	token, user, missingErr := svc.Login(context.Background(), "missing@example.com", "wrong-password")
	require.Empty(t, token)
	require.Nil(t, user)
	require.ErrorIs(t, missingErr, ErrInvalidCredentials)
	require.Equal(t, []string{"wrong-password"}, *passwords, "账号不存在分支必须做一次等成本比对")

	token, user, wrongErr := svc.Login(context.Background(), "exists@example.com", "wrong-password")
	require.Empty(t, token)
	require.Nil(t, user)
	requireSameLoginError(t, missingErr, wrongErr)
	require.Len(t, *passwords, 1, "正常 cost 哈希的密码错误已做真实 bcrypt，不应再叠加占位比对")
}

func TestLoginTiming_MalformedOrWeakStoredHashRunsDummyCompare(t *testing.T) {
	weak, err := bcrypt.GenerateFromPassword([]byte("right-password"), bcrypt.MinCost)
	require.NoError(t, err)

	cases := map[string]string{
		"empty":     "",
		"malformed": "not-a-bcrypt-hash",
		"weak-cost": string(weak),
	}
	for name, stored := range cases {
		t.Run(name, func(t *testing.T) {
			svc, passwords := newLoginTimingService(&User{
				ID: 2, Email: "legacy@example.com", PasswordHash: stored, Status: StatusActive,
			})
			_, _, err := svc.Login(context.Background(), "legacy@example.com", "wrong-password")
			requireSameLoginError(t, ErrInvalidCredentials, err)
			require.Equal(t, []string{"wrong-password"}, *passwords)
		})
	}
}

func TestLoginTiming_DisabledUserWithWrongPasswordLooksLikeWrongPassword(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right-password"), passwordHashCost)
	require.NoError(t, err)
	svc, _ := newLoginTimingService(&User{
		ID: 3, Email: "disabled@example.com", PasswordHash: string(hash), Status: StatusDisabled,
	})

	_, _, err = svc.Login(context.Background(), "disabled@example.com", "wrong-password")
	requireSameLoginError(t, ErrInvalidCredentials, err)
}

func TestValidatePasswordCredentials_WeakStoredHashRunsDummyCompare(t *testing.T) {
	weak, err := bcrypt.GenerateFromPassword([]byte("right-password"), bcrypt.MinCost)
	require.NoError(t, err)

	cases := map[string]string{
		"empty":     "",
		"malformed": "not-a-bcrypt-hash",
		"weak-cost": string(weak),
	}
	for name, stored := range cases {
		t.Run(name, func(t *testing.T) {
			svc, passwords := newLoginTimingService(&User{
				ID: 4, Email: "legacy@example.com", PasswordHash: stored, Status: StatusActive,
			})
			user, err := svc.ValidatePasswordCredentials(context.Background(), "legacy@example.com", "wrong-password")
			require.Nil(t, user)
			requireSameLoginError(t, ErrInvalidCredentials, err)
			require.Equal(t, []string{"wrong-password"}, *passwords)
		})
	}
}

func TestValidatePasswordCredentials_NormalHashWrongPasswordSkipsDummyCompare(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right-password"), passwordHashCost)
	require.NoError(t, err)
	svc, passwords := newLoginTimingService(&User{
		ID: 5, Email: "exists@example.com", PasswordHash: string(hash), Status: StatusActive,
	})

	user, err := svc.ValidatePasswordCredentials(context.Background(), "exists@example.com", "wrong-password")
	require.Nil(t, user)
	requireSameLoginError(t, ErrInvalidCredentials, err)
	require.Empty(t, *passwords, "正常 cost 哈希的密码错误已做真实 bcrypt，不应再叠加占位比对")
}

func TestLoginTimingDummyHash_ProcessCachedAndMatchesProductionCost(t *testing.T) {
	first := loginTimingDummyHash()
	second := loginTimingDummyHash()
	require.NotEmpty(t, first)
	require.Same(t, &first[0], &second[0], "占位哈希必须进程级缓存，不得每次请求重新生成")

	for name, hash := range map[string][]byte{
		"generated": first,
		"fallback":  []byte(loginTimingFallbackHash),
	} {
		cost, err := bcrypt.Cost(hash)
		require.NoError(t, err, name)
		require.Equal(t, passwordHashCost, cost, name)
		// 必须是完整比对后的不匹配，而不是格式错误导致的立即返回。
		require.ErrorIs(t, bcrypt.CompareHashAndPassword(hash, []byte("wrong-password")), bcrypt.ErrMismatchedHashAndPassword, name)
	}
}

func TestLoginTiming_DefaultEqualizerUsesDummyHash(t *testing.T) {
	svc := &AuthService{}
	require.NotPanics(t, func() { svc.EqualizePasswordTiming("whatever") })
}
