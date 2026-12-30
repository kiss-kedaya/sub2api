//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type scopedClaudeResetStub struct{ queries, redeems int }

func (s *scopedClaudeResetStub) Query(context.Context, int64) (*service.ClaudeResetCredits, error) {
	s.queries++
	return &service.ClaudeResetCredits{Eligible: true, AvailableCount: 1, Credits: []service.ClaudeResetCredit{{Label: "reset", ResetsLeft: 1}}}, nil
}
func (s *scopedClaudeResetStub) Redeem(context.Context, int64, string) (*service.ClaudeResetOutcome, error) {
	s.redeems++
	return &service.ClaudeResetOutcome{Outcome: "reset"}, nil
}

type scopedClaudeResetAccounts struct {
	service.AdminService
	accounts map[int64]*service.Account
}

func (s *scopedClaudeResetAccounts) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	a, ok := s.accounts[id]
	if !ok {
		return nil, service.ErrAccountNotFound
	}
	return a, nil
}
func (*scopedClaudeResetAccounts) ScopedAdminList(context.Context, pagination.PaginationParams, string, string, string, string) ([]service.Account, int64, error) {
	return nil, 0, nil
}
func (*scopedClaudeResetAccounts) ScopedAdminWrite(context.Context, int64, string, map[string]json.RawMessage, func(context.Context, *service.Account) (*service.Account, error)) (*service.Account, error) {
	return nil, nil
}

func TestScopedAdminClaudeResetQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	parentID := int64(1)
	for _, tc := range []struct {
		name, permission, path string
		want                   int
	}{
		{"已授权", "claude.resets.read", "/1/claude/reset-credits", 200},
		{"账户读取权限不附带", "accounts.read", "/1/claude/reset-credits", 404},
		{"分组不匹配", "claude.resets.read", "/2/claude/reset-credits", 404},
		{"平台不匹配", "claude.resets.read", "/3/claude/reset-credits", 404},
		{"账户类型不匹配", "claude.resets.read", "/4/claude/reset-credits", 404},
		{"影子账户拒绝", "claude.resets.read", "/5/claude/reset-credits", 404},
		{"账户不存在", "claude.resets.read", "/9/claude/reset-credits", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &scopedClaudeResetStub{}
			h := &AccountHandler{claudeResetCredits: stub, adminService: &scopedClaudeResetAccounts{accounts: map[int64]*service.Account{
				1: {ID: 1, Platform: "anthropic", Type: "oauth", GroupIDs: []int64{1}},
				2: {ID: 2, Platform: "anthropic", Type: "oauth", GroupIDs: []int64{2}},
				3: {ID: 3, Platform: "openai", Type: "oauth", GroupIDs: []int64{1}},
				4: {ID: 4, Platform: "anthropic", Type: "apikey", GroupIDs: []int64{1}},
				5: {ID: 5, Platform: "anthropic", Type: "oauth", GroupIDs: []int64{1}, ParentAccountID: &parentID},
			}}}
			policy := adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{tc.permission}, GroupIDs: []int64{1}, AccountTypes: []string{"oauth"}, Platforms: []string{"anthropic"}}}}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{Policy: policy}))
			})
			r.Use(h.ScopedAdminKeyAccounts)
			r.GET("/api/v1/admin/accounts/:id/claude/reset-credits", func(*gin.Context) { t.Fatal("不得绕过受限处理器") })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/accounts"+tc.path, nil))
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.Zero(t, stub.redeems)
			if tc.want == 200 {
				require.Equal(t, 1, stub.queries)
				require.Contains(t, w.Body.String(), `"available_count":1`)
			} else {
				require.Zero(t, stub.queries)
			}
		})
	}
}
