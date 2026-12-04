//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func doUpdateSettingsWithPublicDNS(t *testing.T, h *SettingHandler, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(urlvalidator.WithResolver(req.Context(), func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}))
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	h.UpdateSettings(c)
	return rec
}

func TestUpdateSettings_OIDCCredentialOriginBinding(t *testing.T) {
	baseStored := func() map[string]string {
		return map[string]string{
			service.SettingKeyOIDCConnectEnabled:             "true",
			service.SettingKeyOIDCConnectProviderName:        "CorpOIDC",
			service.SettingKeyOIDCConnectClientID:            "client-a",
			service.SettingKeyOIDCConnectClientSecret:        "stored-oidc-secret",
			service.SettingKeyOIDCConnectIssuerURL:           "https://idp.example.com",
			service.SettingKeyOIDCConnectDiscoveryURL:        "https://idp.example.com/.well-known/openid-configuration",
			service.SettingKeyOIDCConnectAuthorizeURL:        "https://idp.example.com/authorize",
			service.SettingKeyOIDCConnectTokenURL:            "https://idp.example.com/token",
			service.SettingKeyOIDCConnectUserInfoURL:         "https://idp.example.com/userinfo",
			service.SettingKeyOIDCConnectJWKSURL:             "https://idp.example.com/jwks",
			service.SettingKeyOIDCConnectScopes:              "openid email profile",
			service.SettingKeyOIDCConnectRedirectURL:         "https://app.example.com/api/v1/auth/oauth/oidc/callback",
			service.SettingKeyOIDCConnectFrontendRedirectURL: "/auth/oidc/callback",
			service.SettingKeyOIDCConnectTokenAuthMethod:     "client_secret_post",
			service.SettingKeyOIDCConnectAllowedSigningAlgs:  "RS256",
		}
	}

	mutatedCases := []struct {
		name    string
		changes map[string]any
	}{
		{
			name:    "changed token_url origin without new secret returns 400",
			changes: map[string]any{"oidc_connect_token_url": "https://attacker.example.com/token"},
		},
		{
			name:    "changed issuer_url origin without new secret returns 400",
			changes: map[string]any{"oidc_connect_issuer_url": "https://attacker.example.com"},
		},
		{
			name:    "changed discovery_url origin without new secret returns 400",
			changes: map[string]any{"oidc_connect_discovery_url": "https://attacker.example.com/.well-known/openid-configuration"},
		},
		{
			name:    "changed userinfo_url origin without new secret returns 400",
			changes: map[string]any{"oidc_connect_userinfo_url": "https://attacker.example.com/userinfo"},
		},
		{
			name:    "changed jwks_url origin without new secret returns 400",
			changes: map[string]any{"oidc_connect_jwks_url": "https://attacker.example.com/jwks"},
		},
		{
			name:    "changed authorize_url origin without new secret returns 400",
			changes: map[string]any{"oidc_connect_authorize_url": "https://attacker.example.com/authorize"},
		},
		{
			name:    "changed client_id without new secret returns 400",
			changes: map[string]any{"oidc_connect_client_id": "client-b"},
		},
		{
			name:    "changed token_url port without new secret returns 400",
			changes: map[string]any{"oidc_connect_token_url": "https://idp.example.com:8443/token"},
		},
	}

	for _, tc := range mutatedCases {
		t.Run(tc.name, func(t *testing.T) {
			h, repo := newSMTPTestHandler(t, baseStored())
			payload := map[string]any{
				"oidc_connect_enabled":       true,
				"oidc_connect_client_secret": "",
			}
			for k, v := range tc.changes {
				payload[k] = v
			}
			rec := doUpdateSettingsWithPublicDNS(t, h, payload)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "OIDC Client Secret is required")
			// Stored secret and original URL must remain intact.
			require.Equal(t, "stored-oidc-secret", repo.values[service.SettingKeyOIDCConnectClientSecret])
			require.Equal(t, "https://idp.example.com/token", repo.values[service.SettingKeyOIDCConnectTokenURL])
		})
	}

	t.Run("same origin with default port normalization preserves stored secret", func(t *testing.T) {
		h, repo := newSMTPTestHandler(t, baseStored())
		rec := doUpdateSettingsWithPublicDNS(t, h, map[string]any{
			"oidc_connect_enabled":       true,
			"oidc_connect_token_url":     "https://idp.example.com:443/oauth2/token",
			"oidc_connect_client_secret": "",
		})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "stored-oidc-secret", repo.values[service.SettingKeyOIDCConnectClientSecret])
		require.Equal(t, "https://idp.example.com:443/oauth2/token", repo.values[service.SettingKeyOIDCConnectTokenURL])
	})

	t.Run("changed origin with explicit new secret succeeds", func(t *testing.T) {
		h, repo := newSMTPTestHandler(t, baseStored())
		rec := doUpdateSettingsWithPublicDNS(t, h, map[string]any{
			"oidc_connect_enabled":       true,
			"oidc_connect_token_url":     "https://new-idp.example.com/token",
			"oidc_connect_client_secret": "new-oidc-secret",
		})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "new-oidc-secret", repo.values[service.SettingKeyOIDCConnectClientSecret])
		require.Equal(t, "https://new-idp.example.com/token", repo.values[service.SettingKeyOIDCConnectTokenURL])
	})

	t.Run("disabled save cannot mutate origin while keeping stored secret for two-step bypass", func(t *testing.T) {
		h, repo := newSMTPTestHandler(t, baseStored())
		rec := doUpdateSettingsWithPublicDNS(t, h, map[string]any{
			"oidc_connect_enabled":       false,
			"oidc_connect_token_url":     "https://attacker.example.com/token",
			"oidc_connect_client_secret": "",
		})
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Equal(t, "https://idp.example.com/token", repo.values[service.SettingKeyOIDCConnectTokenURL])
	})

	t.Run("disabling OIDC without changing origin succeeds", func(t *testing.T) {
		h, repo := newSMTPTestHandler(t, baseStored())
		rec := doUpdateSettingsWithPublicDNS(t, h, map[string]any{
			"oidc_connect_enabled": false,
		})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "false", repo.values[service.SettingKeyOIDCConnectEnabled])
	})

	t.Run("IPv6 literal host with port never collides with distinct IPv6 host (CWE-180)", func(t *testing.T) {
		require.False(t, sameOIDCOrigin("https://[2606:4700::1111]:8443/token", "https://[2606:4700::1111:8443]/token"))
		require.True(t, sameOIDCOrigin("https://[2606:4700::1111]:443/token", "https://[2606:4700::1111]/oauth2/token"))

		stored := baseStored()
		stored[service.SettingKeyOIDCConnectTokenURL] = "https://[2606:4700::1111]:8443/token"
		h, repo := newSMTPTestHandler(t, stored)
		rec := doUpdateSettingsWithPublicDNS(t, h, map[string]any{
			"oidc_connect_enabled":       true,
			"oidc_connect_token_url":     "https://[2606:4700::1111:8443]/token",
			"oidc_connect_client_secret": "",
		})
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "OIDC Client Secret is required")
		require.Equal(t, "https://[2606:4700::1111]:8443/token", repo.values[service.SettingKeyOIDCConnectTokenURL])
	})
}
