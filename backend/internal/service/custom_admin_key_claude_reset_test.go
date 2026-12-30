//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/stretchr/testify/require"
)

type countingResetAccountStub struct {
	AccountRepository
	acct  *Account
	reads int
}

func (s *countingResetAccountStub) GetByID(context.Context, int64) (*Account, error) {
	s.reads++
	return s.acct, nil
}

func TestScopedAdminClaudeResetRechecksScopeBeforeUpstream(t *testing.T) {
	parentID := int64(99)
	for _, tc := range []struct {
		name, permission string
		group            int64
		shadow           bool
		allowed          bool
	}{
		{"已授权", "claude.resets.read", 1, false, true},
		{"分组不匹配", "claude.resets.read", 2, false, false},
		{"权限不匹配", "accounts.read", 1, false, false},
		{"影子账户拒绝", "claude.resets.read", 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			acct := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, GroupIDs: []int64{tc.group}, Credentials: map[string]any{"scope": "user:profile"}}
			if tc.shadow {
				acct.ParentAccountID = &parentID
			}
			repo := &countingResetAccountStub{acct: acct}
			s := &ClaudeResetCreditService{
				accounts: repo,
				tokens:   resetTokenStub{}, now: time.Now,
				do: func(*http.Request, string) (*http.Response, error) {
					calls++
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"cedar_ember":null}`))}, nil
				},
			}
			ctx := adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{tc.permission}, GroupIDs: []int64{1}, AccountTypes: []string{"oauth"}, Platforms: []string{"anthropic"}}}}})
			r, err := s.Query(ctx, 1)
			require.Equal(t, 1, repo.reads, "scoped Query must load and authorize the account exactly once")
			if tc.allowed {
				require.NoError(t, err)
				require.NotNil(t, r)
				require.Equal(t, 1, calls)
			} else {
				require.ErrorContains(t, err, "SCOPED_ACCOUNT_NOT_FOUND")
				require.Nil(t, r)
				require.Zero(t, calls)
			}
			// 兑换接口在服务层也拒绝受限密钥（纵深防御）。
			redeemed, redeemErr := s.Redeem(ctx, 1, "test-idem-key")
			require.Nil(t, redeemed)
			require.ErrorContains(t, redeemErr, "SCOPED_ACCOUNT_FORBIDDEN")
		})
	}
}
