//go:build unit

package service

import (
	"context"
	"errors"
	"mime"
	"net/mail"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/stretchr/testify/require"
)

type wlSubsiteRepoStub struct {
	*m3StubSubsiteRepo
	primaryDomains map[int64]string
	domainsByName  map[string]*SubsiteDomain
	subErr         error
}

func (r *wlSubsiteRepoStub) GetSubsiteByID(ctx context.Context, id int64) (*Subsite, error) {
	if r.subErr != nil {
		return nil, r.subErr
	}
	return r.m3StubSubsiteRepo.GetSubsiteByID(ctx, id)
}

func (r *wlSubsiteRepoStub) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if dom, ok := r.primaryDomains[subsiteID]; ok && dom != "" {
		return dom, nil
	}
	return "", ErrSubsiteDomainNotFound
}

func (r *wlSubsiteRepoStub) GetDomainByName(_ context.Context, domain string) (*SubsiteDomain, error) {
	if d, ok := r.domainsByName[strings.ToLower(strings.TrimSpace(domain))]; ok && d != nil {
		cp := *d
		return &cp, nil
	}
	return nil, ErrSubsiteDomainNotFound
}

func (r *wlSubsiteRepoStub) GetTenantByDomain(_ context.Context, domain string) (*SubsiteTenant, error) {
	d, ok := r.domainsByName[strings.ToLower(strings.TrimSpace(domain))]
	if !ok || d == nil {
		return nil, ErrSubsiteDomainNotFound
	}
	sub, ok := r.subsites[d.SubsiteID]
	if !ok || sub == nil {
		return nil, ErrSubsiteNotFound
	}
	return sub.ToTenant(d.Domain, d.Status), nil
}

func (r *wlSubsiteRepoStub) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	for _, s := range r.subsites {
		if s != nil && s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *wlSubsiteRepoStub) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	if sid, ok := r.userSubsite[userID]; ok && sid != nil && *sid == subsiteID {
		return &SubsiteUserSummary{ID: userID, SubsiteID: subsiteID}, nil
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *wlSubsiteRepoStub) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

type wlUserRepoStub struct {
	userRepoStub
	byID    map[int64]*User
	byEmail map[string]*User
}

func (r *wlUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.byID[id]; ok && u != nil {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func (r *wlUserRepoStub) GetByEmail(_ context.Context, email string) (*User, error) {
	if u, ok := r.byEmail[strings.ToLower(strings.TrimSpace(email))]; ok && u != nil {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func (r *wlUserRepoStub) ExistsByEmail(_ context.Context, email string) (bool, error) {
	_, ok := r.byEmail[strings.ToLower(strings.TrimSpace(email))]
	return ok, nil
}

func (r *wlUserRepoStub) ExistsByEmailAlias(_ context.Context, email string) (bool, error) {
	_, ok := r.byEmail[strings.ToLower(strings.TrimSpace(email))]
	return ok, nil
}

func (r *wlUserRepoStub) Update(_ context.Context, u *User, _ UserUpdateFields) error {
	if r.byID == nil {
		r.byID = map[int64]*User{}
	}
	cp := *u
	r.byID[u.ID] = &cp
	return nil
}

type wlTotpCacheStub struct {
	TotpCache
	sessions map[int64]*TotpSetupSession
}

func (c *wlTotpCacheStub) SetSetupSession(_ context.Context, userID int64, session *TotpSetupSession, _ time.Duration) error {
	if c.sessions == nil {
		c.sessions = map[int64]*TotpSetupSession{}
	}
	c.sessions[userID] = session
	return nil
}

func decodeMimeHeader(t *testing.T, raw string) string {
	t.Helper()
	dec := new(mime.WordDecoder)
	out, err := dec.DecodeHeader(raw)
	require.NoError(t, err)
	return out
}

func parseLastSMTPMessage(t *testing.T, srv *notificationEmailTestSMTPServer) (fromHeader, subjectHeader, body string) {
	t.Helper()
	raw := srv.lastMessage()
	require.NotEmpty(t, raw)
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	fromHeader = decodeMimeHeader(t, msg.Header.Get("From"))
	subjectHeader = decodeMimeHeader(t, msg.Header.Get("Subject"))
	body = srv.lastMessageBody(t)
	return fromHeader, subjectHeader, body
}

func startWLSMTPServer(t *testing.T) *notificationEmailTestSMTPServer {
	t.Helper()
	prev := subemail.SMTPAllowPrivateTargetsFlag.Load()
	srv := startNotificationEmailTestSMTPServer(t)
	t.Cleanup(func() { subemail.SetSMTPAllowPrivateTargetsForTest(prev) })
	return srv
}

func TestSubsiteWhiteLabel_PasswordResetAndSubsiteConsoleIsolation(t *testing.T) {
	ctx := context.Background()
	subNamedID := int64(31)
	subBlankNameID := int64(32)
	subNoDomainID := int64(33)
	subSuspendedID := int64(34)

	subRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subNamedID:     {ID: subNamedID, OwnerUserID: 901, Status: SubsiteStatusActive, SiteName: "Nova AI"},
				subBlankNameID: {ID: subBlankNameID, OwnerUserID: 902, Status: SubsiteStatusActive, SiteName: "   "},
				subNoDomainID:  {ID: subNoDomainID, OwnerUserID: 903, Status: SubsiteStatusActive, SiteName: "Orphan Sub"},
				subSuspendedID: {ID: subSuspendedID, OwnerUserID: 904, Status: SubsiteStatusSuspended, SiteName: "Paused Sub"},
			},
			userSubsite: map[int64]*int64{
				101: &subNamedID,
				102: &subBlankNameID,
				103: &subNoDomainID,
				104: &subSuspendedID,
			},
		},
		primaryDomains: map[int64]string{
			subNamedID:     "nova.example.test",
			subBlankNameID: "blank.example.test",
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	settingRepo := &subsiteEmailSettingRepo{
		values: map[string]string{
			SettingKeySiteName:             "Main Secret Brand",
			SettingKeyFrontendURL:          "https://main.example.test",
			SettingKeyEmailVerifyEnabled:   "true",
			SettingKeyPasswordResetEnabled: "true",
		},
	}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	userRepo := &wlUserRepoStub{
		byID: map[int64]*User{
			101: {ID: 101, Email: "u1@nova.example.test", Role: RoleUser, Status: StatusActive, SubsiteID: &subNamedID},
			102: {ID: 102, Email: "u2@blank.example.test", Role: RoleUser, Status: StatusActive, SubsiteID: &subBlankNameID},
			103: {ID: 103, Email: "u3@orphan.example.test", Role: RoleUser, Status: StatusActive, SubsiteID: &subNoDomainID},
			104: {ID: 104, Email: "u4@paused.example.test", Role: RoleUser, Status: StatusActive, SubsiteID: &subSuspendedID},
			200: {ID: 200, Email: "main@example.test", Role: RoleUser, Status: StatusActive},
			201: {ID: 201, Email: "admin@example.test", Role: RoleAdmin, Status: StatusActive},
		},
		byEmail: map[string]*User{},
	}
	for _, u := range userRepo.byID {
		userRepo.byEmail[u.Email] = u
	}

	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, nil, nil, nil, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)

	// 1. Subsite user with blank SiteName uses their subsite's domain (NOT main site's name) and subsite reset URL.
	siteName, resetURL, tenant, ok := authSvc.preparePasswordResetWithSubsite(ctx, "u2@blank.example.test", "https://main.example.test")
	require.True(t, ok)
	require.NotNil(t, tenant)
	require.Equal(t, "blank.example.test", siteName)
	require.Equal(t, "https://blank.example.test/reset-password", resetURL)

	// 2. Subsite user visiting a secondary active domain of their OWN subsite preserves that domain.
	aliasCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subNamedID, Status: SubsiteStatusActive, Domain: "eu.nova.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Nova AI",
	})
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(aliasCtx, "u1@nova.example.test", "https://main.example.test")
	require.True(t, ok)
	require.NotNil(t, tenant)
	require.Equal(t, "Nova AI", siteName)
	require.Equal(t, "https://eu.nova.example.test/reset-password", resetURL)
	require.Equal(t, "eu.nova.example.test", tenant.Domain)

	// 3. Subsite user whose active subsite has NO active domain falls back to main
	//    frontendBaseURL for the reset link while preserving the subsite's brand name
	//    (and still fails closed when no fallback URL is configured).
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(ctx, "u3@orphan.example.test", "https://main.example.test")
	require.True(t, ok)
	require.NotNil(t, tenant)
	require.Equal(t, subNoDomainID, tenant.ID)
	require.Equal(t, "Orphan Sub", siteName)
	require.Equal(t, "https://main.example.test/reset-password", resetURL)
	_, _, _, ok = authSvc.preparePasswordResetWithSubsite(ctx, "u3@orphan.example.test", "")
	require.False(t, ok)

	// 4. Suspended subsite user falls back to main platform recovery (preserving stranded-user recovery contract).
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(aliasCtx, "u4@paused.example.test", "https://main.example.test")
	require.True(t, ok)
	require.Nil(t, tenant)
	require.Equal(t, "Main Secret Brand", siteName)
	require.Equal(t, "https://main.example.test/reset-password", resetURL)

	// 5. Main-site user / admin even under ambient subsite ctx keeps MAIN siteName & MAIN frontend_url (never attacker subsite).
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(aliasCtx, "main@example.test", "https://main.example.test")
	require.True(t, ok)
	require.Nil(t, tenant)
	require.Equal(t, "Main Secret Brand", siteName)
	require.Equal(t, "https://main.example.test/reset-password", resetURL)

	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(aliasCtx, "admin@example.test", "https://main.example.test")
	require.True(t, ok)
	require.Nil(t, tenant)
	require.Equal(t, "Main Secret Brand", siteName)
	require.Equal(t, "https://main.example.test/reset-password", resetURL)

	// 6. SubsiteConsoleService.ResetOwnerUserPassword:
	//    (a) Blank SiteName + primaryDomain uses primaryDomain (not "Sub2API", not main brand).
	//    (b) No active domain fails closed with SUBSITE_ORIGIN_UNAVAILABLE even when main frontend_url is configured.
	smtpSrv := startWLSMTPServer(t)
	for k, v := range smtpSrv.settings() {
		settingRepo.values[k] = v
	}
	settingRepo.values[SettingKeySMTPFromName] = "Main Secret Brand"
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	WireEmailSubsiteService(emailSvc, subSvc)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, emailSvc, nil, nil, nil, settingSvc)

	_, err := consoleSvc.ResetOwnerUserPassword(ctx, subRepo.subsites[subNoDomainID], 103, "reset_link", "lost password", "zh")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no active subsite domain")

	res, err := consoleSvc.ResetOwnerUserPassword(ctx, subRepo.subsites[subBlankNameID], 102, "reset_link", "lost password", "zh")
	require.NoError(t, err)
	require.True(t, res.EmailSent)
	fromHdr, subjHdr, body := parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "blank.example.test")
	require.NotContains(t, fromHdr, "Main Secret Brand")
	require.Contains(t, subjHdr, "blank.example.test")
	require.NotContains(t, subjHdr, "Sub2API")
	require.Contains(t, body, "https://blank.example.test/reset-password")
	require.NotContains(t, body, "main.example.test")
	require.NotContains(t, body, "Main Secret Brand")
}

func TestSubsiteWhiteLabel_OutboundEmailsFromNameAndFallbacks(t *testing.T) {
	ctx := context.Background()
	smtpSrv := startWLSMTPServer(t)

	subID := int64(41)
	subNoDomID := int64(42)
	subUserID := int64(410)
	subNoDomUserID := int64(420)
	mainUserID := int64(430)

	subRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID:      {ID: subID, OwnerUserID: 941, Status: SubsiteStatusActive, SiteName: "Orbit Studio"},
				subNoDomID: {ID: subNoDomID, OwnerUserID: 942, Status: SubsiteStatusActive, SiteName: "Domainless Sub"},
			},
			userSubsite: map[int64]*int64{
				subUserID:      &subID,
				subNoDomUserID: &subNoDomID,
			},
		},
		primaryDomains: map[int64]string{
			subID: "orbit.example.test",
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	settings := smtpSrv.settings()
	settings[SettingKeySiteName] = "Main Secret Brand"
	settings[SettingKeySMTPFrom] = "Main Secret Brand <noreply@main.example.test>"
	settings[SettingKeySMTPFromName] = "Main Secret Brand"
	settings[SettingKeyFrontendURL] = "https://main.example.test"
	settings[SettingKeyBalanceLowNotifyEnabled] = "true"
	settings[SettingKeyBalanceLowNotifyThreshold] = "10"
	settings[SettingKeyBalanceLowNotifyRechargeURL] = "https://shop.main.example.test/pay"

	settingRepo := &subsiteEmailSettingRepo{values: settings}
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	WireEmailSubsiteService(emailSvc, subSvc)
	notifSvc := NewNotificationEmailService(settingRepo, emailSvc)
	notifSvc.SetSubsiteService(subSvc)

	// 1. Platform SMTP pool under active subsite MUST override From display name with subsite brand.
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "orbit.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Orbit Studio",
	})
	require.NoError(t, emailSvc.SendEmail(subCtx, "u@orbit.example.test", "[Orbit Studio] Hi", "<p>hello</p>"))
	fromHdr, _, _ := parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.NotContains(t, fromHdr, "Main Secret Brand")

	// 2. Active subsite with BOTH SiteName and Domain blank MUST still clear platform FromName & embedded From display name.
	blankTenantCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 49, Status: SubsiteStatusActive, Domain: "", DomainStatus: SubsiteDomainStatusActive, SiteName: "",
	})
	require.NoError(t, emailSvc.SendEmail(blankTenantCtx, "u@orbit.example.test", "Blank Test", "<p>ok</p>"))
	fromHdr, _, _ = parseLastSMTPMessage(t, smtpSrv)
	require.NotContains(t, fromHdr, "Main Secret Brand")

	// 3. NotificationEmailService runtimeVariables:
	//    (a) 2FA admin reset rewrites BOTH rebind_url AND rebind_link_display even if original URL came from config FrontendURL (not DB).
	vars := notifSvc.runtimeVariables(ctx, NotificationEmailEventAdminSecurityTwoFactorReset, notificationEmailLocaleChinese, NotificationEmailSendInput{
		Event:          NotificationEmailEventAdminSecurityTwoFactorReset,
		UserID:         subUserID,
		RecipientEmail: "u@orbit.example.test",
		Variables: map[string]string{
			"reset_reason":        "lost phone",
			"rebind_url":          "https://cfg-only.main.example.test/profile",
			"rebind_link_display": "https://cfg-only.main.example.test/profile",
		},
	})
	require.Equal(t, "Orbit Studio", vars["site_name"])
	require.Equal(t, "https://orbit.example.test/profile", vars["rebind_url"])
	require.Equal(t, "https://orbit.example.test/profile", vars["rebind_link_display"])

	//    (b) Active subsite WITHOUT domain still uses subsite SiteName and clears main-site URLs + unsubscribe_url.
	varsNoDom := notifSvc.runtimeVariables(
		WithSubsiteTenant(ctx, &SubsiteTenant{ID: subNoDomID, Status: SubsiteStatusActive, SiteName: "Domainless Sub"}),
		NotificationEmailEventBalanceLow,
		notificationEmailLocaleChinese,
		NotificationEmailSendInput{
			Event:          NotificationEmailEventBalanceLow,
			UserID:         subNoDomUserID,
			RecipientEmail: "u@nodom.example.test",
			Variables: map[string]string{
				"current_balance": "1.00",
				"threshold":       "10.00",
				"recharge_url":    "https://main.example.test/purchase",
			},
		},
	)
	require.Equal(t, "Domainless Sub", varsNoDom["site_name"])
	require.Empty(t, varsNoDom["recharge_url"])
	require.Empty(t, varsNoDom["unsubscribe_url"])

	// 4. UserService.sendNotifyVerifyEmail (with fallback path where NotificationEmailService is nil) uses subsite SiteName & FromName.
	fallbackEmailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	WireEmailSubsiteService(fallbackEmailSvc, subSvc)
	userSvc := NewUserService(nil, settingRepo, nil, nil)
	require.NoError(t, userSvc.sendNotifyVerifyEmail(ctx, fallbackEmailSvc, subUserID, "extra@orbit.example.test", "654321", "zh"))
	fromHdr, subjHdr, body := parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.NotContains(t, fromHdr, "Main Secret Brand")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.NotContains(t, subjHdr, "Main Secret Brand")
	require.Contains(t, body, "Orbit Studio")
	require.NotContains(t, body, "Main Secret Brand")

	// 5. ContentModerationService (violation, disabled, cyber_policy) for subsite user in background ctx (fallback path too).
	modSvc := NewContentModerationService(settingRepo, nil, nil, nil, nil, nil, nil, fallbackEmailSvc)
	uid := subUserID
	modLog := &ContentModerationLog{
		ID:              10,
		UserID:          &uid,
		UserEmail:       "u@orbit-user.example.com",
		GroupName:       "pro",
		Model:           "claude-sonnet",
		HighestCategory: "policy",
		HighestScore:    0.95,
		ViolationCount:  2,
		CreatedAt:       time.Now().UTC(),
	}
	sent, err := modSvc.sendViolationEmail(context.Background(), &ContentModerationConfig{BanThreshold: 3}, modLog)
	require.NoError(t, err)
	require.True(t, sent)
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.NotContains(t, body, "Main Secret Brand")

	sent, err = modSvc.sendAccountDisabledEmail(context.Background(), &ContentModerationConfig{BanThreshold: 3}, modLog)
	require.NoError(t, err)
	require.True(t, sent)
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.NotContains(t, body, "Main Secret Brand")

	sent, err = modSvc.sendCyberPolicyEmail(context.Background(), &ContentModerationConfig{BanThreshold: 3}, modLog)
	require.NoError(t, err)
	require.True(t, sent)
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.NotContains(t, body, "Main Secret Brand")

	// 6. BalanceNotifyService for subsite user (background context, fallback path): uses Orbit Studio + https://orbit.example.test/purchase.
	balSvc := NewBalanceNotifyService(fallbackEmailSvc, settingRepo, nil)
	subUser := &User{
		ID:                   subUserID,
		Email:                "u@orbit-user.example.com",
		Username:             "orbituser",
		Status:               StatusActive,
		SubsiteID:            &subID,
		BalanceNotifyEnabled: true,
	}
	beforeCount := smtpSrv.messageCount()
	balSvc.CheckBalanceAfterDeduction(context.Background(), subUser, 12.0, 5.0)
	require.Eventually(t, func() bool {
		return smtpSrv.messageCount() > beforeCount
	}, 5*time.Second, 20*time.Millisecond)
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.NotContains(t, fromHdr, "Main Secret Brand")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.Contains(t, body, "https://orbit.example.test/purchase")
	require.NotContains(t, body, "shop.main.example.test")
	require.NotContains(t, body, "Main Secret Brand")

	// 7. Main-site user even under ambient subCtx retains Main Secret Brand & main recharge URL.
	mainUser := &User{
		ID:                   mainUserID,
		Email:                "main@main-user.example.com",
		Username:             "mainuser",
		Status:               StatusActive,
		BalanceNotifyEnabled: true,
	}
	beforeCount = smtpSrv.messageCount()
	balSvc.CheckBalanceAfterDeduction(subCtx, mainUser, 12.0, 5.0)
	require.Eventually(t, func() bool {
		return smtpSrv.messageCount() > beforeCount
	}, 5*time.Second, 20*time.Millisecond)
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Main Secret Brand")
	require.Contains(t, subjHdr, "Main Secret Brand")
	require.Contains(t, body, "https://shop.main.example.test/pay")
	require.NotContains(t, body, "orbit.example.test")

	// 8. BalanceNotifyService merge-settlement worker (ObserveBalanceSettlements, background ctx):
	//    subsite user gets Orbit Studio + https://orbit.example.test/purchase (never main site).
	//    Use a fresh BalanceNotifyService instance so step 6's 1-minute per-user email cooldown
	//    on subUserID does not suppress step 8's independent settlement-worker assertion.
	settlementBalSvc := NewBalanceNotifyService(fallbackEmailSvc, settingRepo, nil)
	settlementUserRepo := &wlUserRepoStub{
		byID: map[int64]*User{
			subUserID: subUser,
		},
	}
	settlementBalSvc.SetUserReader(settlementUserRepo)
	beforeCount = smtpSrv.messageCount()
	settlementBalSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{
		{
			UserID:        subUserID,
			Amount:        6.0,
			NewBalance:    7.0,
			NotifyEnabled: true,
		},
	})
	require.Eventually(t, func() bool {
		return smtpSrv.messageCount() > beforeCount
	}, 5*time.Second, 20*time.Millisecond)
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.Contains(t, body, "https://orbit.example.test/purchase")
	require.NotContains(t, body, "Main Secret Brand")

	// 9. SendBindEmailVerifyCode: subsite user gets subsite branding even with plain ctx;
	//    main-site user under ambient subCtx gets main site branding.
	bindUserRepo := &wlUserRepoStub{
		byID: map[int64]*User{
			subUserID:  {ID: subUserID, Email: "old@orbit-user.example.com", Role: RoleUser, Status: StatusActive, SubsiteID: &subID},
			mainUserID: {ID: mainUserID, Email: "old@main-user.example.com", Role: RoleUser, Status: StatusActive},
		},
		byEmail: map[string]*User{},
	}
	bindSettingSvc := NewSettingService(settingRepo, &config.Config{})
	bindAuthSvc := NewAuthService(nil, bindUserRepo, nil, nil, &config.Config{}, bindSettingSvc, fallbackEmailSvc, nil, nil, nil, nil, nil, nil)
	bindAuthSvc.SetSubsiteService(subSvc)

	require.NoError(t, bindAuthSvc.SendEmailIdentityBindCode(context.Background(), subUserID, "new-sub@orbit-user.example.com", "zh"))
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, subjHdr, "Orbit Studio")
	require.NotContains(t, body, "Main Secret Brand")

	require.NoError(t, bindAuthSvc.SendEmailIdentityBindCode(subCtx, mainUserID, "new-main@main-user.example.com", "zh"))
	fromHdr, subjHdr, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Main Secret Brand")
	require.Contains(t, subjHdr, "Main Secret Brand")
	require.NotContains(t, body, "Orbit Studio")

	// 10. Ticket user reply email & Admin 2FA reset email:
	//     Subsite user receives subsite origin links even when main frontend_url is empty,
	//     and subsite without active domain receives NO main-site URL.
	noMainURLSettings := smtpSrv.settings()
	noMainURLSettings[SettingKeySiteName] = "Main Secret Brand"
	noMainURLSettings[SettingKeySMTPFromName] = "Main Secret Brand"
	noMainURLRepo := &subsiteEmailSettingRepo{values: noMainURLSettings}
	noMainEmailSvc := NewEmailService(noMainURLRepo, &subsiteEmailTestCache{})
	WireEmailSubsiteService(noMainEmailSvc, subSvc)
	noMainNotifSvc := NewNotificationEmailService(noMainURLRepo, noMainEmailSvc)
	noMainNotifSvc.SetSubsiteService(subSvc)

	ticketUsers := &wlUserRepoStub{
		byID: map[int64]*User{
			subUserID:      {ID: subUserID, Email: "ticket-sub@orbit-user.example.com", Username: "orbituser", SubsiteID: &subID},
			subNoDomUserID: {ID: subNoDomUserID, Email: "ticket-nodom@orbit-user.example.com", Username: "nodomuser", SubsiteID: &subNoDomID},
		},
	}
	ticketSvc := NewTicketService(nil, ticketUsers)
	ticketSvc.SetEmailSender(&ticketNotificationEmailAdapter{svc: noMainNotifSvc})
	ticketDetail := &ticket.TicketDetail{
		Ticket: &ticket.Ticket{ID: 777, UserID: subUserID, Subject: "Need Help"},
		Messages: []ticket.TicketMessage{
			{ID: 1, AuthorRole: "admin", Kind: "reply", Content: "Fixed!", CreatedAt: time.Now().UTC()},
		},
	}
	require.NoError(t, ticketSvc.SendUserReplyEmail(context.Background(), ticketDetail, 1))
	fromHdr, _, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, body, "https://orbit.example.test/tickets/777")
	require.NotContains(t, body, "Main Secret Brand")

	// Subsite user with no active domain must NOT get main-site ticket URL even if main frontend_url IS configured.
	ticketSvcWithMain := NewTicketService(nil, ticketUsers)
	ticketSvcWithMain.SetEmailSender(&ticketNotificationEmailAdapter{svc: notifSvc})
	ticketDetailNoDom := &ticket.TicketDetail{
		Ticket: &ticket.Ticket{ID: 778, UserID: subNoDomUserID, Subject: "No Domain Help"},
		Messages: []ticket.TicketMessage{
			{ID: 2, AuthorRole: "admin", Kind: "reply", Content: "Checked!", CreatedAt: time.Now().UTC()},
		},
	}
	require.NoError(t, ticketSvcWithMain.SendUserReplyEmail(context.Background(), ticketDetailNoDom, 2))
	fromHdr, _, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Domainless Sub")
	require.NotContains(t, body, "main.example.test")
	require.NotContains(t, body, "Main Secret Brand")

	// Admin 2FA reset email for subsite user builds https://orbit.example.test/profile and syncs rebind_link_display.
	resetSvc := NewAdmin2FAResetService(Admin2FAResetDeps{Notifications: noMainNotifSvc})
	okNotice := resetSvc.sendNotice(context.Background(), Admin2FAResetInput{ActorUserID: 1}, ticketUsers.byID[subUserID], &Admin2FAResetResult{
		UserID:  subUserID,
		Reason:  "lost authenticator",
		ResetAt: time.Now().UTC(),
	})
	require.True(t, okNotice)
	fromHdr, _, body = parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Orbit Studio")
	require.Contains(t, body, "https://orbit.example.test/profile")
	require.NotContains(t, body, "Main Secret Brand")
}

func TestSubsiteWhiteLabel_TotpIssuerAndVerifyCodeQueue(t *testing.T) {
	ctx := context.Background()
	subNamedID := int64(51)
	subBlankID := int64(52)
	subColonID := int64(53)

	subRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subNamedID: {ID: subNamedID, OwnerUserID: 951, Status: SubsiteStatusActive, SiteName: "Apex Cloud"},
				subBlankID: {ID: subBlankID, OwnerUserID: 952, Status: SubsiteStatusActive, SiteName: ""},
				subColonID: {ID: subColonID, OwnerUserID: 953, Status: SubsiteStatusActive, SiteName: "Brand:Pro"},
			},
			userSubsite: map[int64]*int64{
				501: &subNamedID,
				502: &subBlankID,
				503: &subColonID,
			},
		},
		primaryDomains: map[int64]string{
			subNamedID: "apex.example.test",
			subBlankID: "blank52.example.test",
			subColonID: "colon.example.test",
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	settingRepo := &subsiteEmailSettingRepo{
		values: map[string]string{
			SettingKeySiteName:           "Main Secret Brand",
			SettingKeyTotpEnabled:        "true",
			SettingKeyEmailVerifyEnabled: "false",
		},
	}
	settingSvc := NewSettingService(settingRepo, &config.Config{})

	mkUser := func(id int64, email, role string, sid *int64) *User {
		u := &User{ID: id, Email: email, Role: role, Status: StatusActive, SubsiteID: sid}
		require.NoError(t, u.SetPassword("CorrectPass123!"))
		return u
	}
	userRepo := &wlUserRepoStub{
		byID: map[int64]*User{
			501: mkUser(501, "u501@apex.example.test", RoleUser, &subNamedID),
			502: mkUser(502, "u502@blank52.example.test", RoleUser, &subBlankID),
			503: mkUser(503, "u503@colon.example.test", RoleUser, &subColonID),
			504: mkUser(504, "main@example.test", RoleUser, nil),
			505: mkUser(505, "admin@example.test", RoleAdmin, nil),
		},
	}

	totpSvc := NewTotpService(userRepo, nil, &wlTotpCacheStub{}, settingSvc, nil, nil)
	totpSvc.SetSubsiteService(subSvc)

	// 1. Named subsite user -> Issuer is "Apex Cloud" (even with plain ctx).
	resp, err := totpSvc.InitiateSetup(ctx, 501, "", "CorrectPass123!")
	require.NoError(t, err)
	parsed, err := url.Parse(resp.QRCodeURL)
	require.NoError(t, err)
	require.Equal(t, "Apex Cloud", parsed.Query().Get("issuer"))

	// 2. Blank-name subsite user -> Issuer falls back to subsite domain (NOT "Sub2API", NOT main brand).
	resp, err = totpSvc.InitiateSetup(ctx, 502, "", "CorrectPass123!")
	require.NoError(t, err)
	parsed, err = url.Parse(resp.QRCodeURL)
	require.NoError(t, err)
	require.Equal(t, "blank52.example.test", parsed.Query().Get("issuer"))

	// 3. Colon in subsite name is sanitized to '-' so Key URI Format stays valid.
	resp, err = totpSvc.InitiateSetup(ctx, 503, "", "CorrectPass123!")
	require.NoError(t, err)
	parsed, err = url.Parse(resp.QRCodeURL)
	require.NoError(t, err)
	require.Equal(t, "Brand-Pro", parsed.Query().Get("issuer"))

	// 4. Main-site user -> uses main site name.
	resp, err = totpSvc.InitiateSetup(ctx, 504, "", "CorrectPass123!")
	require.NoError(t, err)
	parsed, err = url.Parse(resp.QRCodeURL)
	require.NoError(t, err)
	require.Equal(t, "Main Secret Brand", parsed.Query().Get("issuer"))

	// 5. Admin even under ambient subsite ctx -> uses main site name (never subsite name).
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subNamedID, Status: SubsiteStatusActive, Domain: "apex.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Apex Cloud",
	})
	_, err = totpSvc.initiateSetup(subCtx, 505, "", "CorrectPass123!", "", true)
	// Admin requires encryptor; check resolveTotpIssuer directly for admin.
	require.Error(t, err)
	require.Equal(t, "Main Secret Brand", totpSvc.resolveTotpIssuer(subCtx, userRepo.byID[505]))

	// 6. TotpService.SendVerifyCode propagates subsite ID through EmailQueueService so subsite SMTP/FromName is used!
	smtpSrv := startWLSMTPServer(t)
	for k, v := range smtpSrv.settings() {
		settingRepo.values[k] = v
	}
	settingRepo.values[SettingKeyEmailVerifyEnabled] = "true"
	settingRepo.values[SettingKeySMTPFromName] = "Main Secret Brand"
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	WireEmailSubsiteService(emailSvc, subSvc)
	queueSvc := NewEmailQueueService(emailSvc, 1)
	WireEmailQueueSubsiteService(queueSvc, subSvc)
	defer queueSvc.Stop()

	totpWithQueue := NewTotpService(userRepo, nil, &wlTotpCacheStub{}, settingSvc, emailSvc, queueSvc)
	totpWithQueue.SetSubsiteService(subSvc)

	beforeCount := smtpSrv.messageCount()
	require.NoError(t, totpWithQueue.SendVerifyCode(ctx, 501, "zh"))
	require.Eventually(t, func() bool {
		return smtpSrv.messageCount() > beforeCount
	}, 5*time.Second, 20*time.Millisecond)
	fromHdr, subjHdr, body := parseLastSMTPMessage(t, smtpSrv)
	require.Contains(t, fromHdr, "Apex Cloud")
	require.NotContains(t, fromHdr, "Main Secret Brand")
	require.Contains(t, subjHdr, "Apex Cloud")
	require.NotContains(t, body, "Main Secret Brand")
}

func TestSubsiteWhiteLabel_PaymentSubjectAndDefaultReturnURL(t *testing.T) {
	ctx := context.Background()
	subID := int64(61)
	subBlankID := int64(62)

	subRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID:      {ID: subID, OwnerUserID: 961, Status: SubsiteStatusActive, SiteName: "Prism Cloud"},
				subBlankID: {ID: subBlankID, OwnerUserID: 962, Status: SubsiteStatusActive, SiteName: ""},
			},
			userSubsite: map[int64]*int64{
				601: &subID,
				602: &subBlankID,
			},
		},
		primaryDomains: map[int64]string{
			subID:      "prism.example.test",
			subBlankID: "pay62.example.test",
		},
		domainsByName: map[string]*SubsiteDomain{
			"prism.example.test": {ID: 1, SubsiteID: subID, Domain: "prism.example.test", Status: SubsiteDomainStatusActive, IsPrimary: true},
			"pay62.example.test": {ID: 2, SubsiteID: subBlankID, Domain: "pay62.example.test", Status: SubsiteDomainStatusActive, IsPrimary: true},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	paySvc := &PaymentService{}
	paySvc.SetSubsiteService(subSvc)

	mainCfg := &PaymentConfig{
		ProductNamePrefix: "MainBrand",
		ProductNameSuffix: "Official",
	}

	// 1. Subsite balance order subject uses subsite SiteName (never "Sub2API", never main affixes).
	subOrder := &PaymentOrder{ID: 1, SubsiteID: &subID}
	got := paySvc.buildPaymentSubjectForOrder(ctx, subOrder, nil, 100, mainCfg, nil)
	require.Equal(t, "Prism Cloud 100.00 CNY", got)

	// 2. Subsite with blank SiteName uses subsite domain.
	blankOrder := &PaymentOrder{ID: 2, SubsiteID: &subBlankID}
	got = paySvc.buildPaymentSubjectForOrder(ctx, blankOrder, nil, 50, mainCfg, nil)
	require.Equal(t, "pay62.example.test 50.00 CNY", got)

	// 3. Subsite subscription order without custom ProductName uses subsite brand, no main affixes.
	got = paySvc.buildPaymentSubjectForOrder(ctx, subOrder, &SubscriptionPlan{Name: "Pro"}, 0, mainCfg, nil)
	require.Equal(t, "Prism Cloud Subscription Pro", got)

	// 4. Main-site order preserves existing main affixes & default behavior.
	mainOrder := &PaymentOrder{ID: 3}
	got = paySvc.buildPaymentSubjectForOrder(ctx, mainOrder, nil, 100, mainCfg, nil)
	require.Equal(t, "MainBrand 100.00 Official", got)

	// 5. Missing/default return_url on active subsite tenant defaults to https://<tenant.Domain>/payment/result.
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "prism.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Prism Cloud",
	})
	subUser := &User{ID: 601, SubsiteID: &subID}
	gotURL, matched, err := paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(subCtx, "", "", subUser)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://prism.example.test/payment/result", gotURL)

	gotURL, matched, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(subCtx, "/payment/result", "", subUser)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://prism.example.test/payment/result", gotURL)

	// 6. Missing return_url for subsite user without tenant in ctx defaults to user's subsite domain.
	gotURL, matched, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "", "", subUser)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://prism.example.test/payment/result", gotURL)

	// 7. Spoofed / unverified tenant domain in ctx is NOT trusted (fails closed).
	spoofCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "evil.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	_, matched, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(spoofCtx, "", "", &User{ID: 999})
	require.NoError(t, err)
	require.False(t, matched)
}

func TestSubsiteWhiteLabel_PublicSettingsAndAnnouncementsHardening(t *testing.T) {
	ctx := context.Background()
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeySiteName:                "Main Secret Brand",
			SettingKeyFrontendURL:             "https://main.example.test",
			SettingKeyLoginAgreementEnabled:   "true",
			SettingKeyLoginAgreementMode:      "checkbox",
			SettingKeyLoginAgreementUpdatedAt: "2026-11-01",
			SettingKeyLoginAgreementDocuments: `[{"id":"terms","title":"Main Terms","content_md":"Copyright Main Secret Brand https://main.example.test"}]`,
			SettingKeyOIDCConnectEnabled:      "false",
			SettingKeyOIDCConnectProviderName: "Main Secret SSO",
		},
	}
	settingSvc := NewSettingService(repo, &config.Config{})

	// Main site retains legal agreements.
	mainPub, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.True(t, mainPub.LoginAgreementEnabled)
	require.NotEmpty(t, mainPub.LoginAgreementDocuments)

	// Active subsite clears legal agreements, clears OIDC provider name when OIDC disabled,
	// and clears OAuthBrokerOrigin when zero platform OAuth providers are enabled.
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 71, Status: SubsiteStatusActive, Domain: "sub71.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Sub71",
	})
	subPub, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.LoginAgreementEnabled)
	require.Empty(t, subPub.LoginAgreementDocuments)
	require.Empty(t, subPub.LoginAgreementUpdatedAt)
	require.Empty(t, subPub.LoginAgreementRevision)
	require.Empty(t, subPub.OIDCOAuthProviderName)
	require.Empty(t, subPub.OAuthBrokerOrigin)

	injAny, err := settingSvc.GetPublicSettingsForInjection(subCtx)
	require.NoError(t, err)
	inj := mustType[*PublicSettingsInjectionPayload](t, injAny)
	require.False(t, inj.LoginAgreementEnabled)
	require.Empty(t, inj.LoginAgreementDocuments)
	require.Empty(t, inj.OIDCOAuthProviderName)
	require.Empty(t, inj.OAuthBrokerOrigin)

	// Announcements: ShouldShowMainAnnouncementsForSubsite fails closed on DB error,
	// and owner previewing subsite with ShowMainAnnouncements==nil honors DB=false.
	subID := int64(72)
	errRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{},
		subErr:            errors.New("db timeout"),
	}
	errSubSvc := NewSubsiteService(errRepo, &config.Config{}, nil, nil, nil, nil)
	require.False(t, errSubSvc.ShouldShowMainAnnouncementsForSubsite(ctx, subID))

	hideRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 720, Status: SubsiteStatusActive, ShowMainAnnouncements: false},
			},
		},
	}
	hideSubSvc := NewSubsiteService(hideRepo, &config.Config{}, nil, nil, nil, nil)
	annSvc := NewAnnouncementService(nil, nil, nil, nil)
	annSvc.SetSubsiteVisibilityChecker(hideSubSvc)

	previewCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "sub72.example.test", DomainStatus: SubsiteDomainStatusActive, ShowMainAnnouncements: nil,
	})
	mainBroadcast := announcement.Announcement{ID: 1, Status: announcement.AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: true}
	subOwn := announcement.Announcement{ID: 2, Status: announcement.AnnouncementStatusActive, SubsiteID: &subID}
	ownerUser := &User{ID: 720, SubsiteID: nil}
	require.False(t, annSvc.IsVisibleForUser(previewCtx, toAnnouncementUserAccount(ownerUser), mainBroadcast))
	require.True(t, annSvc.IsVisibleForUser(previewCtx, toAnnouncementUserAccount(ownerUser), subOwn))
}
