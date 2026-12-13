//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOAuthAffiliateCodeCookieAndPendingSessionFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Capture from aff_code query param and read back on callback.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/linuxdo/start?aff_code=SUBCODE1", nil)
	captureOAuthAffiliateCode(c, true)

	cookies := w.Result().Cookies()
	require.Len(t, cookies, 1)
	require.Equal(t, oauthAffiliateCodeCookieName, cookies[0].Name)
	require.True(t, cookies[0].HttpOnly)
	require.True(t, cookies[0].Secure)

	cbRec := httptest.NewRecorder()
	cbCtx, _ := gin.CreateTestContext(cbRec)
	cbCtx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/linuxdo/callback", nil)
	cbCtx.Request.AddCookie(cookies[0])
	require.Equal(t, "SUBCODE1", readOAuthAffiliateCode(cbCtx))

	// 2. Also accepts short ?aff= alias.
	wAlias := httptest.NewRecorder()
	cAlias, _ := gin.CreateTestContext(wAlias)
	cAlias.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/start?aff=ALIAS99", nil)
	captureOAuthAffiliateCode(cAlias, false)
	aliasCookies := wAlias.Result().Cookies()
	require.Len(t, aliasCookies, 1)
	cbAliasCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	cbAliasCtx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback", nil)
	cbAliasCtx.Request.AddCookie(aliasCookies[0])
	require.Equal(t, "ALIAS99", readOAuthAffiliateCode(cbAliasCtx))

	// 3. Clearing cookie emits MaxAge=-1.
	clearRec := httptest.NewRecorder()
	clearCtx, _ := gin.CreateTestContext(clearRec)
	clearCtx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback", nil)
	clearOAuthAffiliateCodeCookie(clearCtx, true)
	cleared := clearRec.Result().Cookies()
	require.Len(t, cleared, 1)
	require.Equal(t, -1, cleared[0].MaxAge)

	// 4. pendingOAuthAffiliateCode reads LocalFlowState first, then falls back to UpstreamIdentityClaims.
	sessLocal := &service.PendingAuthSession{
		LocalFlowState:         map[string]any{oauthAffiliateCodeStateKey: "LOCAL_CODE"},
		UpstreamIdentityClaims: map[string]any{oauthAffiliateCodeStateKey: "UPSTREAM_CODE"},
	}
	require.Equal(t, "LOCAL_CODE", pendingOAuthAffiliateCode(sessLocal))

	sessUpstream := &service.PendingAuthSession{
		LocalFlowState:         map[string]any{},
		UpstreamIdentityClaims: map[string]any{oauthAffiliateCodeStateKey: "UPSTREAM_CODE"},
	}
	require.Equal(t, "UPSTREAM_CODE", pendingOAuthAffiliateCode(sessUpstream))
	require.Equal(t, "", pendingOAuthAffiliateCode(nil))
}
