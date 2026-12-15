//go:build unit

package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCompletePendingOAuthRegistration_EnforcesProviderTypeBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	handler, client := newOAuthPendingFlowTestHandler(t, false)

	session, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
		SessionToken:      "m4-provider-mismatch-session-tok",
		Intent:            oauthIntentLogin,
		ProviderType:      "dingtalk",
		ProviderKey:       "dingtalk",
		ProviderSubject:   testStrPtr("dt-subj-42"),
		ResolvedEmail:     "dt-42@dingtalk-connect.invalid",
		BrowserSessionKey: "m4-browser-key",
		UpstreamIdentityClaims: map[string]any{
			"username": "dingtalk_user",
		},
		LocalFlowState: map[string]any{
			"completion_response": map[string]any{
				"invitation_required": true,
			},
		},
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	callComplete := func(specProvider string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/auth/oauth/"+specProvider+"/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"INV-1234"}`),
		)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(encodedCookie(oauthPendingSessionCookieName, session.SessionToken))
		req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, session.BrowserSessionKey))
		c.Request = req

		handler.completePendingOAuthRegistration(c, completePendingOAuthRegistrationSpec{
			Provider: specProvider,
		})
		return rec
	}

	t.Run("cross-provider consumption is rejected with 400 and leaves session unconsumed", func(t *testing.T) {
		rec := callComplete("linuxdo")
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Pending oauth session provider mismatch")

		reloaded, reloadErr := service.GetPendingAuthSessionByToken(ctx, client, session.SessionToken)
		require.NoError(t, reloadErr)
		require.Nil(t, reloaded.ConsumedAt, "mismatched provider attempt must not consume pending session")
	})

	t.Run("empty spec provider fails closed with 400", func(t *testing.T) {
		rec := callComplete("")
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Pending oauth session provider mismatch")
	})

	t.Run("case-insensitive matching provider passes provider binding check", func(t *testing.T) {
		rec := callComplete("DINGTALK")
		require.NotContains(t, rec.Body.String(), "Pending oauth session provider mismatch")
	})
}
