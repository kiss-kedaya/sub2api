//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// subsiteZeroTraceForbiddenRe guards every public & end-user subsite HTTP response
// against leaking platform brand, multi-tenant architecture, or reseller terminology.
var subsiteZeroTraceForbiddenRe = regexp.MustCompile(`(?i)subsite|sub2api|kedaya|is_self_operated|self_operated_funding_mode|show_on_subsites|主站|分站`)

func assertZeroTraceWhiteLabelBody(t *testing.T, endpoint string, body string) {
	t.Helper()
	match := subsiteZeroTraceForbiddenRe.FindString(body)
	require.Emptyf(t, match, "endpoint %s leaked forbidden white-label token %q in body: %s", endpoint, match, body)
}

type ztChannelRepoStub struct {
	service.ChannelRepository
	channels []service.Channel
}

func (r *ztChannelRepoStub) ListAll(_ context.Context) ([]service.Channel, error) {
	return append([]service.Channel(nil), r.channels...), nil
}

type ztGroupRepoStub struct {
	service.GroupRepository
	groups []service.Group
}

func (r *ztGroupRepoStub) ListActive(_ context.Context) ([]service.Group, error) {
	return append([]service.Group(nil), r.groups...), nil
}

type ztTicketRepoStub struct {
	ticket.TicketRepository
	tickets []ticket.Ticket
	detail  *ticket.TicketDetail
}

func (r *ztTicketRepoStub) List(_ context.Context, _ ticket.TicketActor, _ ticket.TicketFilter) ([]ticket.Ticket, int64, error) {
	out := append([]ticket.Ticket(nil), r.tickets...)
	return out, int64(len(out)), nil
}

func (r *ztTicketRepoStub) Detail(_ context.Context, _ ticket.TicketActor, _ int64, _ int64) (*ticket.TicketDetail, error) {
	if r.detail == nil {
		return nil, ticket.ErrTicketNotFound
	}
	cp := *r.detail
	cp.Ticket = r.detail.Ticket
	return &cp, nil
}

type ztAnnouncementRepoStub struct {
	announcement.AnnouncementRepository
	items []announcement.Announcement
}

func (r *ztAnnouncementRepoStub) ListActiveForScope(_ context.Context, _ time.Time, _ announcement.AnnouncementActiveScope) ([]announcement.Announcement, error) {
	return append([]announcement.Announcement(nil), r.items...), nil
}

type ztAnnouncementReadRepoStub struct {
	announcement.AnnouncementReadRepository
}

func (r *ztAnnouncementReadRepoStub) GetReadMapByUser(_ context.Context, _ int64, _ []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

type ztBonusRepoStub struct {
	service.SubsiteBonusRepository
	wallet *service.SubsiteBonusWallet
	ledger []service.SubsiteBonusLedgerEntry
}

func (r *ztBonusRepoStub) GetWallet(_ context.Context, _, _ int64) (*service.SubsiteBonusWallet, error) {
	if r.wallet == nil {
		return nil, nil
	}
	cp := *r.wallet
	return &cp, nil
}

func (r *ztBonusRepoStub) GetBalance(_ context.Context, _, _ int64) (decimal.Decimal, error) {
	if r.wallet == nil {
		return decimal.Zero, nil
	}
	return r.wallet.Balance, nil
}

func (r *ztBonusRepoStub) ListLedger(_ context.Context, _ service.SubsiteBonusLedgerFilter) ([]service.SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	out := append([]service.SubsiteBonusLedgerEntry(nil), r.ledger...)
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: 1, PageSize: 20}, nil
}

type ztRedeemRepoStub struct {
	service.RedeemCodeRepository
	history []service.RedeemCode
}

func (r *ztRedeemRepoStub) ListByUser(_ context.Context, _ int64, _ int) ([]service.RedeemCode, error) {
	return append([]service.RedeemCode(nil), r.history...), nil
}

func (r *ztRedeemRepoStub) ListByUserPaginated(_ context.Context, _ int64, params pagination.PaginationParams, _ string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	out := append([]service.RedeemCode(nil), r.history...)
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

type ztNilSecurityReader struct{}

func (ztNilSecurityReader) GetPublicSecurity(_ context.Context, _ int64) (*service.SubsitePublicSecurity, error) {
	return nil, nil
}

func (ztNilSecurityReader) GetCaptchaConfig(_ context.Context, _ int64) (service.CaptchaProviderConfig, error) {
	return service.CaptchaProviderConfig{}, nil
}

func (ztNilSecurityReader) GetOAuthProviderConfig(_ context.Context, _ int64, _ string) (*service.SubsiteResolvedOAuthConfig, error) {
	return nil, nil
}

func (ztNilSecurityReader) GetSMTPConfig(_ context.Context, _ int64) (string, *subemail.SMTPConfig, bool, error) {
	return "", nil, false, nil
}

type ztSubsiteRepoStub struct {
	service.SubsiteRepository
	subsites     map[int64]*service.Subsite
	groupConfigs []service.SubsiteGroupConfig
}

func (r *ztSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *ztSubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return append([]service.SubsiteGroupConfig(nil), r.groupConfigs...), nil
}

func (r *ztSubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *ztSubsiteRepoStub) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *ztSubsiteRepoStub) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if userID == 701 {
		id := int64(77)
		return &id, nil
	}
	return nil, nil
}

type ztUserRepoStub struct {
	service.UserRepository
	usersByID    map[int64]*service.User
	usersByEmail map[string]*service.User
}

func (r *ztUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.usersByID[id]; ok && u != nil {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *ztUserRepoStub) GetByEmail(_ context.Context, email string) (*service.User, error) {
	if u, ok := r.usersByEmail[email]; ok && u != nil {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *ztUserRepoStub) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

func (r *ztUserRepoStub) ListUserAuthIdentities(_ context.Context, _ int64) ([]service.UserAuthIdentityRecord, error) {
	return nil, nil
}

func TestSubsiteZeroTraceWhiteLabel_EndUserHTTPMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subsiteID := int64(77)
	otherSubsiteID := int64(88)
	fundingModeBonusOnly := service.SubsiteFundingModeBonusOnly

	tenant := &service.SubsiteTenant{
		ID:                    subsiteID,
		OwnerUserID:           900,
		Status:                service.SubsiteStatusActive,
		Domain:                "portal.alpha-ai.test",
		DomainStatus:          service.SubsiteDomainStatusActive,
		SiteName:              "Alpha AI",
		FooterText:            "Alpha AI Services",
		ContactURL:            "https://support.alpha-ai.test",
		ModelPlazaDescription: "Alpha Model Directory",
	}

	withTenant := func(req *http.Request) *http.Request {
		req.Host = tenant.Domain
		return req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
	}

	pwHash, err := bcrypt.GenerateFromPassword([]byte("Pass123456!"), bcrypt.MinCost)
	require.NoError(t, err)

	subUser := &service.User{
		ID:           701,
		Email:        "member@alpha-ai.test",
		Username:     "alpha_member",
		PasswordHash: string(pwHash),
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		Balance:      50.0,
		SubsiteID:    &subsiteID,
	}
	mainUser := &service.User{
		ID:           702,
		Email:        "main-user@example.test",
		Username:     "main_user",
		PasswordHash: string(pwHash),
		Role:         service.RoleUser,
		Status:       service.StatusActive,
	}
	otherSubUser := &service.User{
		ID:           703,
		Email:        "other@beta-ai.test",
		Username:     "beta_user",
		PasswordHash: string(pwHash),
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		SubsiteID:    &otherSubsiteID,
	}
	adminUser := &service.User{
		ID:           704,
		Email:        "admin@example.test",
		Username:     "root_admin",
		PasswordHash: string(pwHash),
		Role:         service.RoleAdmin,
		Status:       service.StatusActive,
	}

	userRepo := &ztUserRepoStub{
		usersByID: map[int64]*service.User{
			subUser.ID:      subUser,
			mainUser.ID:     mainUser,
			otherSubUser.ID: otherSubUser,
			adminUser.ID:    adminUser,
		},
		usersByEmail: map[string]*service.User{
			subUser.Email:      subUser,
			mainUser.Email:     mainUser,
			otherSubUser.Email: otherSubUser,
			adminUser.Email:    adminUser,
		},
	}

	bonusGroup := service.Group{
		ID:                      301,
		Name:                    "Alpha Direct",
		Description:             "Direct route",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &subsiteID,
		SelfOperatedFundingMode: &fundingModeBonusOnly,
		Hydrated:                true,
	}

	cfg := &config.Config{
		RunMode: config.RunModeStandard,
		JWT:     config.JWTConfig{Secret: "zero-trace-jwt-secret-key-32bytes!", ExpireHour: 1},
		OIDC:    config.OIDCConnectConfig{Enabled: true, ProviderName: "Main SSO"},
	}

	settingRepo := &wlPlazaSettingRepoStub{
		values: map[string]string{
			service.SettingKeySiteName:                 "Sub2API Main",
			service.SettingKeySiteSubtitle:             "kedaya.ai main subtitle",
			service.SettingKeyAPIBaseURL:               "https://kedaya.ai",
			service.SettingKeyDocURL:                   "https://docs.kedaya.ai",
			service.SettingKeySubsiteSelfApplyEnabled:  "true",
			service.SettingKeyAvailableChannelsEnabled: "true",
			service.SettingKeyModelPlazaEnabled:        "true",
			service.SettingKeyModelPlazaDescription:    "Main kedaya.ai description",
			service.SettingKeyGitHubOAuthEnabled:       "true",
			service.SettingKeyGoogleOAuthEnabled:       "true",
			service.SettingKeyLinuxDoConnectEnabled:    "true",
			service.SettingKeyWeChatConnectEnabled:     "true",
			service.SettingKeyDingTalkConnectEnabled:   "true",
			service.SettingKeyFrontendURL:              "https://kedaya.ai",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	// Exercise the sec == nil edge case: all OAuth flags + oauth_broker_origin must fail closed.
	settingSvc.SetSubsiteSecurityReader(ztNilSecurityReader{})

	subRepo := &ztSubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subsiteID: {
				ID:                    subsiteID,
				OwnerUserID:           900,
				Status:                service.SubsiteStatusActive,
				SiteName:              tenant.SiteName,
				ModelPlazaDescription: tenant.ModelPlazaDescription,
			},
		},
		groupConfigs: []service.SubsiteGroupConfig{
			{
				SubsiteID:      subsiteID,
				GroupID:        bonusGroup.ID,
				Enabled:        true,
				RateMultiplier: 1.0,
			},
		},
	}
	bonusRepo := &ztBonusRepoStub{
		wallet: &service.SubsiteBonusWallet{
			SubsiteID:     subsiteID,
			UserID:        subUser.ID,
			Balance:       decimal.NewFromFloat(12.5),
			TotalRedeemed: decimal.NewFromFloat(20.0),
			TotalConsumed: decimal.NewFromFloat(7.5),
		},
		ledger: []service.SubsiteBonusLedgerEntry{
			{
				ID:            1,
				SubsiteID:     subsiteID,
				UserID:        subUser.ID,
				Action:        "redeem",
				Amount:        decimal.NewFromFloat(20.0),
				BalanceBefore: decimal.Zero,
				BalanceAfter:  decimal.NewFromFloat(20.0),
				Remark:        "Voucher credit",
				CreatedAt:     time.Now().UTC(),
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)
	subConsoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	// 1. SSR injection payload & GET /api/v1/settings/public (including sec == nil fail-closed check)
	t.Run("public_settings_and_injection", func(t *testing.T) {
		inj, injErr := settingSvc.GetPublicSettingsForInjection(service.WithSubsiteTenant(context.Background(), tenant))
		require.NoError(t, injErr)
		injBytes, mErr := json.Marshal(inj)
		require.NoError(t, mErr)
		assertZeroTraceWhiteLabelBody(t, "GetPublicSettingsForInjection", string(injBytes))
		require.Contains(t, string(injBytes), `"tenant_isolated":true`)
		require.NotContains(t, string(injBytes), `"oauth_broker_origin"`)
		require.NotContains(t, string(injBytes), `"version"`)

		settingH := NewSettingHandler(settingSvc, "2.9.99")
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil))
		settingH.GetPublicSettings(c)
		require.Equal(t, http.StatusOK, w.Code)
		body := w.Body.String()
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/settings/public", body)
		require.Contains(t, body, `"tenant_isolated":true`)
		require.Contains(t, body, `"site_footer_text":"Alpha AI Services"`)
		require.Contains(t, body, `"site_contact_url":"https://support.alpha-ai.test"`)
		require.NotContains(t, body, `"oauth_broker_origin"`)
		require.NotContains(t, body, `"version"`)
	})

	// 2. GET /api/v1/auth/me (both $0 bonus omitted and >$0 bonus projected neutrally)
	t.Run("auth_me", func(t *testing.T) {
		userSvc := service.NewUserService(userRepo, nil, nil, nil)
		authH := NewAuthHandler(cfg, nil, userSvc, settingSvc, nil, nil, nil, nil)
		authH.SetSubsiteServices(subSvc, nil)

		// > $0 bonus -> neutral bonus_balance present, zero subsite_* keys
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/auth/me?fresh=1", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		authH.GetCurrentUser(c)
		require.Equal(t, http.StatusOK, w.Code)
		body := w.Body.String()
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/auth/me (bonus>0)", body)
		require.Contains(t, body, `"tenant_isolated":true`)
		require.Contains(t, body, `"bonus_balance":12.5`)

		// $0 bonus -> bonus_balance omitted completely
		bonusRepo.wallet.Balance = decimal.Zero
		wZero := httptest.NewRecorder()
		cZero, _ := gin.CreateTestContext(wZero)
		cZero.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/auth/me?fresh=1", nil))
		cZero.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		authH.GetCurrentUser(cZero)
		require.Equal(t, http.StatusOK, wZero.Code)
		bodyZero := wZero.Body.String()
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/auth/me (bonus==0)", bodyZero)
		require.NotContains(t, bodyZero, `"bonus_balance"`)
		bonusRepo.wallet.Balance = decimal.NewFromFloat(12.5)
	})

	// 3. GET /api/v1/channels/available, /api/v1/model-plaza, /api/v1/groups/available, /api/v1/keys DTO
	t.Run("channels_plaza_groups_keys", func(t *testing.T) {
		chRepo := &ztChannelRepoStub{
			channels: []service.Channel{
				{
					ID:          1,
					Name:        "Alpha Channel",
					Description: "Fast direct access",
					Status:      service.StatusActive,
					SubsiteID:   &subsiteID,
					GroupIDs:    []int64{bonusGroup.ID},
					ModelPricing: []service.ChannelModelPricing{
						{Platform: service.PlatformOpenAI, Models: []string{"gpt-5"}},
					},
				},
			},
		}
		grpRepo := &ztGroupRepoStub{groups: []service.Group{bonusGroup}}
		channelSvc := service.NewChannelService(chRepo, grpRepo, nil, nil, nil)
		apiKeySvc := service.NewAPIKeyService(&keyInfoAPIKeyRepo{}, userRepo, grpRepo, &wlPlazaUserSubRepoStub{}, &keyInfoRateRepo{}, nil, cfg)
		apiKeySvc.SetSubsiteService(subSvc)

		availH := NewAvailableChannelHandler(channelSvc, apiKeySvc, settingSvc)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/channels/available", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		availH.List(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/channels/available", w.Body.String())

		plazaSvc := service.NewModelPlazaService(chRepo, grpRepo, nil, nil, nil)
		plazaH := NewModelPlazaHandler(plazaSvc, apiKeySvc, settingSvc, nil)
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		plazaH.Get(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/model-plaza", w.Body.String())
		require.Contains(t, w.Body.String(), `"custom_description":true`)
		require.Contains(t, w.Body.String(), `"wallet_mode":"bonus_only"`)

		apiKeyH := NewAPIKeyHandler(apiKeySvc, nil)
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/groups/available", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		apiKeyH.GetAvailableGroups(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/groups/available", w.Body.String())
		require.Contains(t, w.Body.String(), `"wallet_mode":"bonus_only"`)

		keyDTO := dto.APIKeyFromService(&service.APIKey{
			ID:      901,
			UserID:  subUser.ID,
			Name:    "Alpha Key",
			Key:     "test-key-must-not-leak",
			Status:  service.StatusActive,
			GroupID: &bonusGroup.ID,
			Group:   &bonusGroup,
		})
		keyJSON, kErr := json.Marshal(keyDTO)
		require.NoError(t, kErr)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/keys DTO", string(keyJSON))
		require.Contains(t, string(keyJSON), `"wallet_mode":"bonus_only"`)
	})

	// 4. GET /api/v1/tickets (list + detail) & GET /api/v1/announcements
	t.Run("tickets_and_announcements", func(t *testing.T) {
		tk := ticket.Ticket{
			ID:        501,
			UserID:    subUser.ID,
			SubsiteID: &subsiteID,
			Subject:   "Need help",
			Category:  "general",
			Priority:  "normal",
			Status:    "open",
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}
		tkCopy := tk
		tkRepo := &ztTicketRepoStub{
			tickets: []ticket.Ticket{tk},
			detail:  &ticket.TicketDetail{Ticket: &tkCopy},
		}
		tkH := NewTicketHandler(service.NewTicketService(tkRepo, userRepo))

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/tickets", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		tkH.List(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/tickets", w.Body.String())

		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: "501"}}
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/tickets/501", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		tkH.Detail(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/tickets/501", w.Body.String())

		annRepo := &ztAnnouncementRepoStub{
			items: []announcement.Announcement{
				{
					ID:             601,
					Title:          "Alpha Maintenance Notice",
					Content:        "Scheduled upgrade at 02:00 UTC.",
					Status:         announcement.AnnouncementStatusActive,
					NotifyMode:     announcement.AnnouncementNotifyModeSilent,
					SubsiteID:      &subsiteID,
					ShowOnSubsites: true,
					CreatedAt:      time.Now().UTC(),
					UpdatedAt:      time.Now().UTC(),
				},
			},
		}
		annSvc := service.NewAnnouncementService(annRepo, &ztAnnouncementReadRepoStub{}, userRepo, &wlPlazaUserSubRepoStub{})
		annSvc.SetSubsiteVisibilityChecker(subSvc)
		annH := NewAnnouncementHandler(annSvc)

		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/announcements", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		annH.List(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/announcements", w.Body.String())
		require.Contains(t, w.Body.String(), "Alpha Maintenance Notice")
	})

	// 5. GET /api/v1/user/bonus-wallet & GET /api/v1/redeem/history + sanitized redeem DTO
	t.Run("bonus_wallet_and_redeem", func(t *testing.T) {
		subH := NewSubsiteHandler(subSvc, cfg)
		subH.SetConsoleService(subConsoleSvc)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/user/bonus-wallet", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		subH.GetMySubsiteBonus(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/user/bonus-wallet", w.Body.String())
		require.Contains(t, w.Body.String(), `"balance":12.5`)

		now := time.Now().UTC()
		redeemRepo := &ztRedeemRepoStub{
			history: []service.RedeemCode{
				{
					ID:        801,
					Code:      "ALPHA-VOUCHER-1",
					Type:      service.RedeemTypeSubsiteBonus,
					Value:     20.0,
					Status:    service.StatusUsed,
					SubsiteID: &subsiteID,
					UsedAt:    &now,
					CreatedAt: now,
				},
			},
		}
		redeemH := NewRedeemHandler(service.NewRedeemService(redeemRepo, nil, nil, nil, nil, nil, nil, nil))
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = withTenant(httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?page=1&page_size=20", nil))
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
		redeemH.GetHistory(c)
		require.Equal(t, http.StatusOK, w.Code)
		assertZeroTraceWhiteLabelBody(t, "GET /api/v1/redeem/history", w.Body.String())
		require.Contains(t, w.Body.String(), `"type":"bonus"`)

		bal := 32.5
		sanitized := sanitizeUserRedeemCodeDTO(&dto.RedeemCode{
			ID:                     802,
			Code:                   "ALPHA-VOUCHER-2",
			Type:                   service.RedeemTypeSubsiteBonus,
			Value:                  12.5,
			SubsiteID:              &subsiteID,
			NewSubsiteBonusBalance: &bal,
		})
		sanBytes, sErr := json.Marshal(sanitized)
		require.NoError(t, sErr)
		assertZeroTraceWhiteLabelBody(t, "POST /api/v1/redeem DTO", string(sanBytes))
		require.Contains(t, string(sanBytes), `"type":"bonus"`)
		require.Contains(t, string(sanBytes), `"new_bonus_balance":32.5`)
	})

	// 6. Main-site-only routes return neutral 404 NOT_FOUND on subsite host (both authenticated & unauthenticated)
	t.Run("main_site_only_routes_return_neutral_404", func(t *testing.T) {
		subH := NewSubsiteHandler(subSvc, cfg)
		subH.SetConsoleService(subConsoleSvc)

		rejectUnauth := func(c *gin.Context) {
			if c.GetHeader("Authorization") == "" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "UNAUTHORIZED", "message": "User not authenticated"})
				return
			}
			c.Set("auth_method", service.AuditAuthMethodJWT)
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subUser.ID})
			c.Next()
		}

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Request = withTenant(c.Request)
			c.Next()
		})
		// mainSiteOnly MUST run before jwtAuth so unauthenticated probes on subsite hosts receive 404, not 401.
		r.GET("/api/v1/user/subsite-application", middleware2.NewMainSiteOnlyMiddleware(), rejectUnauth, subH.GetMyApplication)
		r.POST("/api/v1/user/subsite-application", middleware2.NewMainSiteOnlyMiddleware(), rejectUnauth, subH.SubmitMyApplication)
		r.GET("/api/v1/subsite-admin/overview", middleware2.NewMainSiteOnlyMiddleware(), rejectUnauth, func(c *gin.Context) {
			c.Status(http.StatusOK)
		})

		for _, tc := range []struct {
			method, path string
			withAuth     bool
		}{
			{http.MethodGet, "/api/v1/user/subsite-application", false},
			{http.MethodPost, "/api/v1/user/subsite-application", false},
			{http.MethodGet, "/api/v1/user/subsite-application", true},
			{http.MethodPost, "/api/v1/user/subsite-application", true},
			{http.MethodGet, "/api/v1/subsite-admin/overview", false},
			{http.MethodGet, "/api/v1/subsite-admin/overview", true},
		} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
			req.Header.Set("Content-Type", "application/json")
			if tc.withAuth {
				req.Header.Set("Authorization", "Bearer dummy-subsite-token")
			}
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusNotFound, w.Code, "%s %s (auth=%v)", tc.method, tc.path, tc.withAuth)
			require.Contains(t, w.Body.String(), `"code":"NOT_FOUND"`)
			assertZeroTraceWhiteLabelBody(t, tc.method+" "+tc.path, w.Body.String())
		}
	})

	// 7. Cross-tenant password login returns neutral 401 INVALID_CREDENTIALS
	t.Run("cross_tenant_login_neutral_invalid_credentials", func(t *testing.T) {
		authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
		authSvc.SetSubsiteService(subSvc)
		authH := NewAuthHandler(cfg, authSvc, service.NewUserService(userRepo, nil, nil, nil), settingSvc, nil, nil, nil, nil)
		authH.SetSubsiteServices(subSvc, nil)

		for _, email := range []string{adminUser.Email, mainUser.Email, otherSubUser.Email} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = withTenant(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				bytes.NewBufferString(`{"email":"`+email+`","password":"Pass123456!"}`)))
			c.Request.Header.Set("Content-Type", "application/json")
			authH.Login(c)
			require.Equal(t, http.StatusUnauthorized, w.Code, "email=%s", email)
			require.Contains(t, w.Body.String(), `"reason":"INVALID_CREDENTIALS"`)
			assertZeroTraceWhiteLabelBody(t, "POST /api/v1/auth/login ("+email+")", w.Body.String())
		}
	})

	// 8. Neutral gateway self-check alias /v1/account/* emits object="account.*" with zero brand traces
	t.Run("gateway_account_self_check_alias", func(t *testing.T) {
		kf := newKeyInfoFixture(t)
		for _, tc := range []struct {
			path   string
			handle func(*gin.Context)
			object string
		}{
			{"/v1/account/key", kf.handler.KeyInfo, "account.key"},
			{"/v1/account/groups", kf.handler.KeyGroups, "account.key_groups"},
			{"/v1/account/usage", kf.handler.KeyUsage, "account.key_usage"},
		} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = withTenant(httptest.NewRequest(http.MethodGet, tc.path, nil))
			c.Set(string(middleware2.ContextKeyAPIKey), kf.apiKey)
			tc.handle(c)
			require.Equal(t, http.StatusOK, w.Code, tc.path)
			require.Contains(t, w.Body.String(), `"object":"`+tc.object+`"`)
			assertZeroTraceWhiteLabelBody(t, "GET "+tc.path, w.Body.String())
		}

		af := newKeyAccountFixture(t)
		wAcc := httptest.NewRecorder()
		cAcc, _ := gin.CreateTestContext(wAcc)
		cAcc.Request = withTenant(httptest.NewRequest(http.MethodGet, "/v1/account", nil))
		cAcc.Set(string(middleware2.ContextKeyAPIKey), af.apiKey)
		af.handler.KeyAccount(cAcc)
		require.Equal(t, http.StatusOK, wAcc.Code)
		require.Contains(t, wAcc.Body.String(), `"object":"account.summary"`)
		assertZeroTraceWhiteLabelBody(t, "GET /v1/account", wAcc.Body.String())

		gid := bonusGroup.ID
		billKey := &service.APIKey{
			UserID:  subUser.ID,
			GroupID: &gid,
			Key:     "test-key-must-not-leak",
			Group:   &bonusGroup,
		}
		wBill := httptest.NewRecorder()
		cBill, _ := gin.CreateTestContext(wBill)
		cBill.Request = withTenant(httptest.NewRequest(http.MethodGet, "/v1/account/billing", nil))
		cBill.Set(string(middleware2.ContextKeyAPIKey), billKey)
		newKeyBillingHandler(nil).KeyBillingInfo(cBill)
		require.Equal(t, http.StatusOK, wBill.Code)
		require.Contains(t, wBill.Body.String(), `"object":"account.key_billing"`)
		assertZeroTraceWhiteLabelBody(t, "GET /v1/account/billing", wBill.Body.String())
	})
}
