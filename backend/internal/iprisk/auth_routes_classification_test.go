//go:build unit

package iprisk

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIPRiskAuthCategory_Passkey2FAAndSubsiteExchangeRoutes(t *testing.T) {
	require.Equal(t, "login", authCategory(http.MethodPost, "/api/v1/auth/login/2fa/passkey/finish"))
	require.Equal(t, "login", authCategory(http.MethodPost, "/api/v1/auth/handoff-exchange"))
	require.Equal(t, "login", authCategory(http.MethodPost, "/api/v1/auth/subsite-exchange"))

	// GET on these POST-only auth endpoints must not be misclassified.
	require.Empty(t, authCategory(http.MethodGet, "/api/v1/auth/login/2fa/passkey/finish"))
	require.Empty(t, authCategory(http.MethodGet, "/api/v1/auth/handoff-exchange"))
	require.Empty(t, authCategory(http.MethodGet, "/api/v1/auth/subsite-exchange"))
}

func TestIPRisk_Passkey2FAAndSubsiteExchange_SharedNATAllowedAndStuffingBanned(t *testing.T) {
	m, _, _ := testManager(t, func(c *Config) {
		c.BlockEmptyUA = true
		// Keep default-like high login attempts (60/60s) vs tight verification attempts (10/600s)
		// to prove shared-NAT SSO logins do NOT hit the aggressive 10/10m verification limit.
		c.LoginAttempts = Threshold{Limit: 60, WindowSeconds: 60}
		c.VerificationAttempts = Threshold{Limit: 10, WindowSeconds: 600}
		c.LoginFailures = Threshold{Limit: 3, WindowSeconds: 900}
		c.BanSeconds = 60
	})
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(nil))
	r.Use(m.Middleware())
	for _, path := range []string{
		"/api/v1/auth/login/2fa/passkey/finish",
		"/api/v1/auth/handoff-exchange",
		"/api/v1/auth/subsite-exchange",
	} {
		r.POST(path, func(c *gin.Context) {
			switch c.GetHeader("Test-Result") {
			case "bad_passkey":
				response.ErrorWithDetails(c, http.StatusUnauthorized, "Passkey failed", "PASSKEY_VERIFICATION_FAILED", nil)
			case "bad_ticket":
				response.ErrorWithDetails(c, http.StatusUnauthorized, "Invalid ticket", "OAUTH_TICKET_INVALID", nil)
			case "not_found":
				response.NotFound(c, "Not found")
			case "rate_limit":
				c.Status(http.StatusTooManyRequests)
			default:
				c.Status(http.StatusOK)
			}
		})
	}

	// 1. Blocked script UA is rejected on all 3 routes.
	for _, path := range []string{
		"/api/v1/auth/login/2fa/passkey/finish",
		"/api/v1/auth/handoff-exchange",
		"/api/v1/auth/subsite-exchange",
	} {
		w := riskRequest(r, http.MethodPost, path, "198.51.100.10", "python-requests/2.32", "")
		require.Equal(t, http.StatusForbidden, w.Code, "script UA must be blocked on %s", path)
	}

	// 2. Legitimate shared-NAT subsite SSO traffic (>10 successes in <60s) is NOT falsely blocked.
	for i := 0; i < 15; i++ {
		path := "/api/v1/auth/handoff-exchange"
		if i%2 == 1 {
			path = "/api/v1/auth/subsite-exchange"
		}
		w := riskRequest(r, http.MethodPost, path, "198.51.100.20", "Mozilla/5.0", "")
		require.Equal(t, http.StatusOK, w.Code, "legitimate shared-NAT SSO request %d on %s must succeed", i+1, path)
	}

	// 3. Non-credential 404/429 responses on handoff-exchange do not auto-ban.
	for i := 0; i < 5; i++ {
		w := riskRequest(r, http.MethodPost, "/api/v1/auth/handoff-exchange", "198.51.100.21", "Mozilla/5.0", "not_found")
		require.Equal(t, http.StatusNotFound, w.Code)
	}
	w := riskRequest(r, http.MethodPost, "/api/v1/auth/handoff-exchange", "198.51.100.21", "Mozilla/5.0", "")
	require.Equal(t, http.StatusOK, w.Code)

	// 4. Token-stuffing (repeated OAUTH_TICKET_INVALID across handoff-exchange & subsite-exchange) triggers auto-ban.
	for i := 0; i < 3; i++ {
		path := "/api/v1/auth/handoff-exchange"
		if i == 1 {
			path = "/api/v1/auth/subsite-exchange"
		}
		w := riskRequest(r, http.MethodPost, path, "198.51.100.30", "Mozilla/5.0", "bad_ticket")
		require.Equal(t, http.StatusUnauthorized, w.Code)
	}
	w = riskRequest(r, http.MethodPost, "/api/v1/auth/handoff-exchange", "198.51.100.30", "Mozilla/5.0", "")
	require.Equal(t, http.StatusTooManyRequests, w.Code, "token-stuffing IP must be auto-banned")

	// 5. Brute-force PASSKEY_VERIFICATION_FAILED on /login/2fa/passkey/finish triggers auto-ban.
	for i := 0; i < 3; i++ {
		w := riskRequest(r, http.MethodPost, "/api/v1/auth/login/2fa/passkey/finish", "198.51.100.31", "Mozilla/5.0", "bad_passkey")
		require.Equal(t, http.StatusUnauthorized, w.Code)
	}
	w = riskRequest(r, http.MethodPost, "/api/v1/auth/login/2fa/passkey/finish", "198.51.100.31", "Mozilla/5.0", "")
	require.Equal(t, http.StatusTooManyRequests, w.Code, "passkey 2FA brute-force IP must be auto-banned")
}
