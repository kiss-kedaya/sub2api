//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestGrokOAuthClientExchangeAndRefreshUseFormFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, r.ParseForm())
		require.Equal(t, "client-id", r.Form.Get("client_id"))

		switch r.Form.Get("grant_type") {
		case "authorization_code":
			require.Equal(t, "auth-code", r.Form.Get("code"))
			require.Equal(t, "http://127.0.0.1:56121/callback", r.Form.Get("redirect_uri"))
			require.Equal(t, "verifier", r.Form.Get("code_verifier"))
			require.Empty(t, r.Form.Get("code_challenge"))
			require.Empty(t, r.Form.Get("code_challenge_method"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "exchange-access",
				"refresh_token": "exchange-refresh",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         "openid api:access",
			})
		case "refresh_token":
			require.Equal(t, "refresh-token", r.Form.Get("refresh_token"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "refresh-access",
				"refresh_token": "refresh-rotated",
				"token_type":    "Bearer",
				"expires_in":    7200,
			})
		default:
			http.Error(w, "unexpected grant_type", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	// Tests inject a synthetic public token endpoint routed via race-free
	// reqClientSafeDialFactory after real ValidateOutboundHost checks.
	t.Setenv(xai.EnvAllowUnsafeURLOverrides, "true")
	t.Setenv(xai.EnvTokenURL, withMockPublicReqServer(t, server))

	client := NewGrokOAuthClient()
	exchanged, err := client.ExchangeCode(context.Background(), "auth-code", "verifier", "http://127.0.0.1:56121/callback", "", "client-id")
	require.NoError(t, err)
	require.Equal(t, "exchange-access", exchanged.AccessToken)
	require.Equal(t, "exchange-refresh", exchanged.RefreshToken)
	require.Equal(t, int64(3600), exchanged.ExpiresIn)
	require.Equal(t, "openid api:access", exchanged.Scope)

	refreshed, err := client.RefreshToken(context.Background(), "refresh-token", "", "client-id")
	require.NoError(t, err)
	require.Equal(t, "refresh-access", refreshed.AccessToken)
	require.Equal(t, "refresh-rotated", refreshed.RefreshToken)
	require.Equal(t, int64(7200), refreshed.ExpiresIn)
}

func TestGrokOAuthClientRefreshForbiddenClassifiesOnlyExplicitEntitlement(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantReason string
	}{
		{name: "explicit entitlement", body: `{"error":"access_denied"}`, wantReason: "GROK_OAUTH_ENTITLEMENT_DENIED"},
		{name: "generic forbidden", body: `{"error":"forbidden"}`, wantReason: "GROK_OAUTH_TOKEN_REFRESH_FAILED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			t.Setenv(xai.EnvAllowUnsafeURLOverrides, "true")
			t.Setenv(xai.EnvTokenURL, withMockPublicReqServer(t, server))

			client := NewGrokOAuthClient()
			_, err := client.RefreshToken(context.Background(), "refresh-token", "", "client-id")
			require.Error(t, err)
			require.Contains(t, strings.ToUpper(err.Error()), tt.wantReason)
		})
	}
}

func TestGrokOAuthClientStatusErrorRedactsSensitiveResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","access_token":"access-secret","refresh_token":"refresh-secret","code_verifier":"verifier-secret"}`))
	}))
	defer server.Close()
	t.Setenv(xai.EnvAllowUnsafeURLOverrides, "true")
	t.Setenv(xai.EnvTokenURL, withMockPublicReqServer(t, server))

	client := NewGrokOAuthClient()
	_, err := client.RefreshToken(context.Background(), "refresh-secret", "", "client-id")
	require.Error(t, err)

	errText := err.Error()
	require.Contains(t, errText, "status 400")
	require.Contains(t, errText, `\"refresh_token\":\"***\"`)
	require.NotContains(t, errText, "access-secret")
	require.NotContains(t, errText, "refresh-secret")
	require.NotContains(t, errText, "verifier-secret")
}

func TestGrokOAuthEntitlementDenialRequiresExplicitEvidence(t *testing.T) {
	t.Parallel()

	require.True(t, grokOAuthHasExplicitEntitlementDenial(`{"error":"access_denied"}`))
	require.True(t, grokOAuthHasExplicitEntitlementDenial(`{"code":"entitlement_denied"}`))
	require.True(t, grokOAuthHasExplicitEntitlementDenial(`{"message":"no active Grok subscription"}`))
	require.False(t, grokOAuthHasExplicitEntitlementDenial(`{"error":"forbidden","message":"request forbidden"}`))
	require.False(t, grokOAuthHasExplicitEntitlementDenial(`<html>403 Forbidden</html>`))
	require.False(t, grokOAuthHasExplicitEntitlementDenial(`{"error":"access_denied","message":"You have run out of credits"}`))
	require.False(t, grokOAuthHasExplicitEntitlementDenial(`{"code":"subscription_required","message":"included free usage exhausted"}`))
}

func TestNewGrokOAuthClient_UnvalidatedTokenURLFallsBackToDefault(t *testing.T) {
	// Without unsafe overrides, a random env TokenURL must not be used (fail-closed).
	t.Setenv(xai.EnvAllowUnsafeURLOverrides, "")
	t.Setenv(xai.EnvTokenURL, "https://evil.example/oauth/token")

	client := repoMustType[*grokOAuthClient](t, NewGrokOAuthClient())
	require.Equal(t, xai.DefaultTokenURL, client.tokenURL)
}

func TestCreateGrokHTTPAndSSOClients_BlockPrivateHostsProxySSRFAndRedirects(t *testing.T) {
	hits := 0
	privateServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer privateServer.Close()

	// Direct private target blocked + noRedirect blocks redirects.
	directClient, err := createGrokHTTPClient("", true, false)
	require.NoError(t, err)
	require.ErrorIs(t, directClient.CheckRedirect(nil, nil), http.ErrUseLastResponse)
	_, err = directClient.Get(privateServer.URL)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits)

	// Private proxy hop blocked when allowPrivateProxy=false + redirect guard enforced when noRedirect=false.
	proxiedClient, err := createGrokHTTPClient(privateServer.URL, false, false)
	require.NoError(t, err)
	require.NotNil(t, proxiedClient.CheckRedirect)
	privReq := httptest.NewRequest(http.MethodGet, "https://127.0.0.1/steal", nil)
	require.ErrorIs(t, proxiedClient.CheckRedirect(privReq, []*http.Request{{URL: privReq.URL}}), urlvalidator.ErrOutboundTargetNotAllowed)
	_, err = proxiedClient.Get("http://93.184.216.34/api/rpc")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits)

	// SSO HTTP client blocks private proxy hop when allowPrivateProxy=false and blocks redirects.
	ssoClient, err := createGrokSSOHTTPClient(privateServer.URL, false)
	require.NoError(t, err)
	require.ErrorIs(t, ssoClient.CheckRedirect(nil, nil), http.ErrUseLastResponse)
	_, err = ssoClient.Get("http://93.184.216.34/api/rpc")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, hits)
}

func TestGrokOAuthClient_AllowPrivateProxyPolicyAndPublicOnlyOverride(t *testing.T) {
	hits := 0
	privateProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer privateProxy.Close()

	// Policy helper honors allow_private_hosts for main site and forces false on HTTPUpstreamPublicHostsOnly.
	mainClient := repoMustType[*grokOAuthClient](t, NewGrokOAuthClientWithConfig(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	}))
	require.True(t, mainClient.allowPrivateProxyForContext(context.Background()))
	require.False(t, mainClient.allowPrivateProxyForContext(service.WithHTTPUpstreamPublicHostsOnly(context.Background())))

	strictClient := repoMustType[*grokOAuthClient](t, NewGrokOAuthClientWithConfig(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: false},
		},
	}))
	require.False(t, strictClient.allowPrivateProxyForContext(context.Background()))

	// With allowPrivateProxy=true, both createGrokHTTPClient and createGrokSSOHTTPClient allow
	// a private proxy hop to a public target, while still blocking private targets and redirects.
	httpClient, err := createGrokHTTPClient(privateProxy.URL, false, true)
	require.NoError(t, err)
	resp, err := httpClient.Get("http://93.184.216.34/public")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, 1, hits)
	_, err = httpClient.Get("http://127.0.0.1:9999/internal")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 1, hits)

	ssoClient, err := createGrokSSOHTTPClient(privateProxy.URL, true)
	require.NoError(t, err)
	require.ErrorIs(t, ssoClient.CheckRedirect(nil, nil), http.ErrUseLastResponse)
	resp2, err := ssoClient.Get("http://93.184.216.34/public")
	require.NoError(t, err)
	_ = resp2.Body.Close()
	require.Equal(t, 2, hits)
	_, err = ssoClient.Get("http://169.254.169.254/latest/meta-data")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 2, hits)
}
