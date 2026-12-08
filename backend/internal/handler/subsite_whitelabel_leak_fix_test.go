//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func activeSubsiteTenantForWLTest() *service.SubsiteTenant {
	return &service.SubsiteTenant{
		ID:           77,
		OwnerUserID:  900,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
	}
}

type wlHandlerSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *wlHandlerSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *wlHandlerSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type wlHandlerSecurityReader struct {
	service.SubsiteSecurityReader
	sec *service.SubsitePublicSecurity
}

func (r *wlHandlerSecurityReader) GetPublicSecurity(_ context.Context, _ int64) (*service.SubsitePublicSecurity, error) {
	return r.sec, nil
}

func TestSubsiteWhiteLabel_WeChatPaymentOAuthStartReturns404OnSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?return_to=/purchase", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), activeSubsiteTenantForWLTest()))

	h.WeChatPaymentOAuthStart(c)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Empty(t, w.Header().Get("Location"))
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
}

func TestSubsiteWhiteLabel_PasskeyEndpointsFailClosedOnSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{
		WebAuthn: config.WebAuthnConfig{
			Enabled:       true,
			RPDisplayName: "MainSecretBrand",
			RPID:          "main.example.com",
			RPOrigins:     []string{"https://main.example.com"},
		},
	}
	settingSvc := service.NewSettingService(&wlHandlerSettingRepo{
		values: map[string]string{service.SettingKeyPasskeyEnabled: "true"},
	}, cfg)

	subTenant := activeSubsiteTenantForWLTest()

	// 1. PasskeyHandler.requirePasskeysEnabled fails closed on active subsite.
	pkHandler := NewPasskeyHandler(nil, nil, settingSvc)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/login/begin", bytes.NewBufferString(`{}`))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	pkHandler.BeginLogin(c)
	require.NotEqual(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "MainSecretBrand")
	require.NotContains(t, w.Body.String(), "main.example.com")

	// 2. APIKeyHandler passkey verification endpoints fail closed on active subsite.
	apiKeyH := &APIKeyHandler{}
	for _, call := range []func(*gin.Context){apiKeyH.BeginKeyPasskeyVerification, apiKeyH.FinishKeyPasskeyVerification} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/security/passkey/verify/begin", bytes.NewBufferString(`{}`))
		c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		call(c)
		require.NotEqual(t, http.StatusOK, w.Code)
		require.NotContains(t, w.Body.String(), "MainSecretBrand")
	}

	// 3. AuthHandler.respondLoginFactorChallenge refuses passkey challenge on active subsite.
	authH := &AuthHandler{}
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	authH.respondLoginFactorChallenge(c, "temp-tok", &service.User{ID: 42}, "u@example.com",
		[]service.Factor{service.FactorPasskey}, nil, []service.Factor{service.FactorPasskey})
	require.NotEqual(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "MainSecretBrand")
}

func TestSubsiteWhiteLabel_PaymentPlansEmptyOnSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewPaymentHandler(nil, nil)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/payment/plans", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), activeSubsiteTenantForWLTest()))

	h.GetPlans(c)

	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"data":[]`)
}

func TestSubsiteWhiteLabel_AvailableChannelsEmptyOnSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingSvc := service.NewSettingService(&wlHandlerSettingRepo{
		values: map[string]string{service.SettingKeyAvailableChannelsEnabled: "true"},
	}, nil)
	h := NewAvailableChannelHandler(nil, nil, settingSvc)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channels/available", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), activeSubsiteTenantForWLTest()))
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})

	h.List(c)

	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"data":[]`)
}

func TestSubsiteWhiteLabel_ChannelMonitorV1SanitizesNameAndProvider(t *testing.T) {
	gin.SetMode(gin.TestMode)
	monitors := []*service.ChannelMonitor{
		{
			ID:           1,
			Name:         "MainBrand-Internal-Claude-Pool",
			Provider:     "MainBrandCustomVendor",
			PrimaryModel: "claude-sonnet-4-6",
			GroupName:    "platform-claude",
			Enabled:      true,
		},
	}
	authorizer := &channelMonitorV2GroupAuthorizerStub{
		groups: []service.Group{
			{ID: 10, Name: "Partner Claude", OriginalName: "platform-claude"},
		},
	}
	h := newTestChannelMonitorUserHandler(monitors, authorizer)

	// List
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitors", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), activeSubsiteTenantForWLTest()))
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
	c.Set(string(middleware2.ContextKeyUserRole), "user")
	h.List(c)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "MainBrand-Internal-Claude-Pool")
	require.NotContains(t, rec.Body.String(), "MainBrandCustomVendor")
	require.Contains(t, rec.Body.String(), `"name":"Partner Claude"`)
	require.Contains(t, rec.Body.String(), `"group_name":"Partner Claude"`)

	// GetStatus
	recDetail := httptest.NewRecorder()
	cDetail, _ := gin.CreateTestContext(recDetail)
	reqDetail := httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitors/1/status", nil)
	cDetail.Request = reqDetail.WithContext(service.WithSubsiteTenant(reqDetail.Context(), activeSubsiteTenantForWLTest()))
	cDetail.Params = gin.Params{{Key: "id", Value: "1"}}
	cDetail.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
	cDetail.Set(string(middleware2.ContextKeyUserRole), "user")
	h.GetStatus(cDetail)

	require.Equal(t, http.StatusOK, recDetail.Code)
	require.NotContains(t, recDetail.Body.String(), "MainBrand-Internal-Claude-Pool")
	require.NotContains(t, recDetail.Body.String(), "MainBrandCustomVendor")
	require.Contains(t, recDetail.Body.String(), `"name":"Partner Claude"`)
}

func TestSubsiteWhiteLabel_TeamSanitizersStripSubsiteID(t *testing.T) {
	sid := int64(77)
	summary := &service.TeamSummary{ID: 1, Name: "Alpha", SubsiteID: &sid}
	sanitizeTeamSummaryForUser(summary)
	require.Nil(t, summary.SubsiteID)
	raw, err := json.Marshal(summary)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "subsite_id")

	detail := &service.TeamDetail{}
	detail.SubsiteID = &sid
	sanitizeTeamDetailForUser(detail)
	require.Nil(t, detail.SubsiteID)

	team := &service.Team{ID: 1, Name: "Alpha", SubsiteID: &sid}
	sanitizeTeamForUser(team)
	require.Nil(t, team.SubsiteID)
}

func TestSubsiteWhiteLabel_AuthTicketExchangeAndPromoInviteGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subTenant := activeSubsiteTenantForWLTest()

	// 1. IssueSubsiteOAuthTicket returns 404 on active subsite.
	authH := &AuthHandler{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", bytes.NewBufferString(`{}`))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	authH.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")

	// 2. ExchangeSubsiteOAuthTicket returns 404 when subsite has no inherit_platform OAuth provider,
	//    and returns static "Invalid request" (no Go struct name) when inherit_platform is enabled.
	settingSvc := service.NewSettingService(&wlHandlerSettingRepo{
		values: map[string]string{
			service.SettingKeyPromoCodeEnabled:      "true",
			service.SettingKeyInvitationCodeEnabled: "true",
		},
	}, nil)
	settingSvc.SetSubsiteSecurityReader(&wlHandlerSecurityReader{
		sec: &service.SubsitePublicSecurity{
			OAuthProviders: map[string]service.SubsitePublicOAuthProvider{
				service.SubsiteOAuthProviderGitHub: {Mode: service.SubsiteOAuthModeDisabled},
			},
		},
	})
	subSvc := service.NewSubsiteService(&stubHandlerSubsiteRepo{}, &config.Config{}, nil, nil, nil, nil)
	broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)
	authWithBroker := &AuthHandler{
		authService:        &service.AuthService{},
		settingSvc:         settingSvc,
		subsiteOAuthBroker: broker,
	}

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/handoff-exchange", bytes.NewBufferString(`{}`))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	authWithBroker.ExchangeSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusNotFound, w.Code)

	// Enable inherit_platform and pass invalid body: must NOT leak Go struct name SubsiteOAuthExchangeRequest.
	settingSvc.SetSubsiteSecurityReader(&wlHandlerSecurityReader{
		sec: &service.SubsitePublicSecurity{
			OAuthProviders: map[string]service.SubsitePublicOAuthProvider{
				service.SubsiteOAuthProviderLinuxDo: {Mode: service.SubsiteOAuthModeInheritPlatform},
			},
		},
	})
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/handoff-exchange", bytes.NewBufferString(`{}`))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	authWithBroker.ExchangeSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.NotContains(t, w.Body.String(), "SubsiteOAuthExchangeRequest")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")

	// 3. ValidatePromoCode & ValidateInvitationCode return DISABLED on active subsite even if main-site enabled.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/validate-promo-code", bytes.NewBufferString(`{"code":"SAVE10"}`))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	authWithBroker.ValidatePromoCode(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"error_code":"PROMO_CODE_DISABLED"`)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/validate-invitation-code", bytes.NewBufferString(`{"code":"INV123"}`))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
	authWithBroker.ValidateInvitationCode(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"error_code":"INVITATION_CODE_DISABLED"`)
}

func TestSubsiteWhiteLabel_RedeemHistoryBonusQueryAndTLSAsk404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subTenant := activeSubsiteTenantForWLTest()

	// 1. type=bonus maps to RedeemTypeSubsiteBonus on both main site and subsite.
	for _, withSubsite := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?type=bonus", nil)
		if withSubsite {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), subTenant))
		}
		c.Request = req
		got, ok := parseRedeemHistoryTypeQuery(c)
		require.True(t, ok)
		require.Equal(t, service.RedeemTypeSubsiteBonus, got)
	}

	// 2. Literal type=subsite_bonus is rejected on active subsite, accepted on main site.
	wSub := httptest.NewRecorder()
	cSub, _ := gin.CreateTestContext(wSub)
	reqSub := httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?type=subsite_bonus", nil)
	cSub.Request = reqSub.WithContext(service.WithSubsiteTenant(reqSub.Context(), subTenant))
	_, ok := parseRedeemHistoryTypeQuery(cSub)
	require.False(t, ok)

	wMain := httptest.NewRecorder()
	cMain, _ := gin.CreateTestContext(wMain)
	cMain.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?type=subsite_bonus", nil)
	got, ok := parseRedeemHistoryTypeQuery(cMain)
	require.True(t, ok)
	require.Equal(t, service.RedeemTypeSubsiteBonus, got)

	// 3. TLSAsk returns neutral 404 (not 403 {"allowed":false}) when active subsite tenant is in context.
	subH := NewSubsiteHandler(nil, &config.Config{})
	wTLS := httptest.NewRecorder()
	cTLS, _ := gin.CreateTestContext(wTLS)
	reqTLS := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=partner.example.org", nil)
	cTLS.Request = reqTLS.WithContext(service.WithSubsiteTenant(reqTLS.Context(), subTenant))
	subH.TLSAsk(cTLS)
	require.Equal(t, http.StatusNotFound, wTLS.Code)
	require.NotContains(t, wTLS.Body.String(), "allowed")
}

func TestSubsiteWhiteLabel_OpenAIWSCloseReasonsNeutral(t *testing.T) {
	_, reason := openAIWSAPIKeyCloseStatusAndReason(errOpenAIWSTeamSubsiteMismatch)
	require.NotContains(t, strings.ToLower(reason), "subsite")

	subID := int64(77)
	teamID := int64(5)
	_, _, err := resolveOpenAIWSTurnSelfOperatedContext(context.Background(), context.Background(), &service.APIKey{
		TeamID: &teamID,
		Group:  &service.Group{ID: 1, SubsiteID: &subID},
	})
	require.Error(t, err)
	require.NotContains(t, strings.ToLower(err.Error()), "self-operated")
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")
}

func TestSubsiteWhiteLabel_UserErrorRequestGroupIDHiddenFromJSON(t *testing.T) {
	gid := int64(9)
	out := service.ToUserErrorRequest(&service.OpsErrorLog{
		ID:        100,
		GroupID:   &gid,
		GroupName: "MainInternalGroup",
	})
	require.NotNil(t, out)
	require.NotNil(t, out.GroupID)
	require.Equal(t, int64(9), *out.GroupID)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "group_id")
}
