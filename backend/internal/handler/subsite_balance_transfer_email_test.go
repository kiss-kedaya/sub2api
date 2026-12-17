//go:build unit

package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteAdminHandler_BrandPlainTextContactAndTransferByEmail(t *testing.T) {
	r, repo, _, _, _, _, _, _ := newRedTeamSubsiteAdminFixtureWithEmail(nil)

	doJSON := func(method, target string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, target, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Plain-text support contact (WeChat/QQ/Email) is accepted on PUT /brand.
	w := doJSON(http.MethodPut, "/api/v1/subsite-admin/brand", map[string]any{
		"contact_url": "微信号：kedaya_support / QQ: 123456789",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "微信号：kedaya_support / QQ: 123456789")
	require.Equal(t, "微信号：kedaya_support / QQ: 123456789", repo.subsites[10].ContactURL)

	// Dangerous inputs still return 400.
	for _, bad := range []string{"javascript:alert(1)", "http://insecure.example.test", "<b>tag</b>"} {
		wBad := doJSON(http.MethodPut, "/api/v1/subsite-admin/brand", map[string]any{
			"contact_url": bad,
		})
		require.Equal(t, http.StatusBadRequest, wBad.Code, "expected 400 for %q, got %d %s", bad, wBad.Code, wBad.Body.String())
	}

	// 2. Balance transfer by email resolves downstream user within subsite (case-insensitive)
	// and writes numeric user_id to audit logs.
	wTransfer := doJSON(http.MethodPost, "/api/v1/subsite-admin/balance-transfers", map[string]any{
		"email":          "  Member-A@Example.Test ",
		"amount":         12.5,
		"funding_source": "balance",
		"notes":          "email transfer",
	})
	require.Equal(t, http.StatusOK, wTransfer.Code, wTransfer.Body.String())
	var resp struct {
		Data struct {
			UserID           int64   `json:"user_id"`
			UserEmail        string  `json:"user_email"`
			Amount           float64 `json:"amount"`
			UserBalanceAfter float64 `json:"user_balance_after"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wTransfer.Body.Bytes(), &resp))
	require.Equal(t, int64(101), resp.Data.UserID)
	require.Equal(t, "member-a@example.test", resp.Data.UserEmail)
	require.InDelta(t, 12.5, resp.Data.Amount, 1e-9)
	require.InDelta(t, 22.5, resp.Data.UserBalanceAfter, 1e-9)
	require.Len(t, repo.transfers, 1)
	require.Equal(t, int64(101), repo.transfers[0].TargetUserID)

	// Cross-subsite, main-site, and unknown emails all return 404 (no cross-tenant oracle).
	for _, outsider := range []string{
		"b-secret-pii@example.test",
		"main-secret-pii@example.test",
		"nonexistent@example.test",
	} {
		wOut := doJSON(http.MethodPost, "/api/v1/subsite-admin/balance-transfers", map[string]any{
			"email":          outsider,
			"amount":         5,
			"funding_source": "balance",
		})
		require.Equal(t, http.StatusNotFound, wOut.Code, "expected 404 for %q, got %d %s", outsider, wOut.Code, wOut.Body.String())
	}

	// Platform admin user even within subsite is rejected with neutral 404 (no oracle).
	wAdmin := doJSON(http.MethodPost, "/api/v1/subsite-admin/balance-transfers", map[string]any{
		"email":          "platform-admin@example.test",
		"amount":         5,
		"funding_source": "balance",
	})
	require.Equal(t, http.StatusNotFound, wAdmin.Code, wAdmin.Body.String())

	// Missing both user_id and email, invalid email, or mismatched user_id+email return 400.
	for _, badPayload := range []map[string]any{
		{"amount": 5, "funding_source": "balance"},
		{"email": "not-an-email", "amount": 5, "funding_source": "balance"},
		{"user_id": 101, "email": "other@example.test", "amount": 5, "funding_source": "balance"},
	} {
		wBad := doJSON(http.MethodPost, "/api/v1/subsite-admin/balance-transfers", badPayload)
		require.Equal(t, http.StatusBadRequest, wBad.Code, "expected 400 for %v, got %d %s", badPayload, wBad.Code, wBad.Body.String())
	}
}
