//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type stubHandlerSubsiteRepo struct {
	service.SubsiteRepository
	subsites map[int64]*service.Subsite
	domains  map[string]*service.SubsiteDomain
}

func (r *stubHandlerSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*service.SubsiteTenant, error) {
	d, ok := r.domains[domain]
	if !ok {
		return nil, service.ErrSubsiteDomainNotFound
	}
	s, ok := r.subsites[d.SubsiteID]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	return s.ToTenant(d.Domain, d.Status), nil
}

func (r *stubHandlerSubsiteRepo) GetDomainByName(_ context.Context, domain string) (*service.SubsiteDomain, error) {
	d, ok := r.domains[domain]
	if !ok {
		return nil, service.ErrSubsiteDomainNotFound
	}
	dc := *d
	return &dc, nil
}

func (r *stubHandlerSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	s, ok := r.subsites[id]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	sc := *s
	return &sc, nil
}

func (r *stubHandlerSubsiteRepo) GetDomainWithSubsiteByDomain(_ context.Context, domain string) (*service.SubsiteDomain, *service.Subsite, error) {
	d, ok := r.domains[domain]
	if !ok {
		return nil, nil, service.ErrSubsiteDomainNotFound
	}
	s, ok := r.subsites[d.SubsiteID]
	if !ok {
		return nil, nil, service.ErrSubsiteNotFound
	}
	dc := *d
	sc := *s
	return &dc, &sc, nil
}

type stubHandlerDNS struct {
	txt           map[string][]string
	lastTXTLookup string
}

func (d *stubHandlerDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	d.lastTXTLookup = name
	if vals, ok := d.txt[name]; ok {
		return vals, nil
	}
	return d.txt[strings.ToLower(strings.TrimSuffix(name, "."))], nil
}

func (d *stubHandlerDNS) LookupCNAME(_ context.Context, _ string) (string, error) {
	return "", nil
}

type stubHandlerTLSRateLimiter struct {
	allowed bool
}

func (l *stubHandlerTLSRateLimiter) AllowTLSAsk(_ context.Context, _ string, _, _ int) (bool, error) {
	return l.allowed, nil
}

type stubHandlerTicketStore struct {
	mu      sync.Mutex
	tickets map[string]*service.SubsiteOAuthTicket
}

func (s *stubHandlerTicketStore) StoreSubsiteOAuthTicket(_ context.Context, h string, t *service.SubsiteOAuthTicket, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *t
	s.tickets[h] = &cp
	return nil
}

func (s *stubHandlerTicketStore) ConsumeSubsiteOAuthTicket(_ context.Context, h string) (*service.SubsiteOAuthTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[h]
	if !ok {
		return nil, service.ErrSubsiteOAuthTicketInvalid
	}
	delete(s.tickets, h)
	cp := *t
	return &cp, nil
}

type stubHandlerUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *stubHandlerUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *stubHandlerUserRepo) UpdateLastLoginAt(_ context.Context, _ int64, _ time.Time) error {
	return nil
}

func (r *stubHandlerUserRepo) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

type stubHandlerRefreshTokenCache struct {
	service.RefreshTokenCache
	mu                 sync.Mutex
	deletedTokenHashes []string
}

func (c *stubHandlerRefreshTokenCache) StoreRefreshToken(_ context.Context, _ string, _ *service.RefreshTokenData, _ time.Duration) error {
	return nil
}

func (c *stubHandlerRefreshTokenCache) GetRefreshToken(_ context.Context, _ string) (*service.RefreshTokenData, error) {
	return nil, service.ErrRefreshTokenNotFound
}

func (c *stubHandlerRefreshTokenCache) DeleteRefreshToken(_ context.Context, tokenHash string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletedTokenHashes = append(c.deletedTokenHashes, tokenHash)
	return nil
}

func (c *stubHandlerRefreshTokenCache) AddToUserTokenSet(_ context.Context, _ int64, _ string, _ time.Duration) error {
	return nil
}

func (c *stubHandlerRefreshTokenCache) AddToFamilyTokenSet(_ context.Context, _ string, _ string, _ time.Duration) error {
	return nil
}

func TestSubsiteHandler_TLSAskAuthAndDecision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verifiedAt := time.Now().UTC()
	repo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub-a.example.com": {ID: 1, SubsiteID: 1, Domain: "sub-a.example.com", Status: service.SubsiteDomainStatusDNSVerified, VerifyToken: "verify-tok", DNSVerifiedAt: &verifiedAt},
		},
	}
	cfg := &config.Config{
		Subsite: config.SubsiteConfig{
			EdgeSecret:                 "edge-secret-test-1234",
			TLSCertRatePerDomainPerDay: 5,
			TLSCertGlobalPerMinute:     10,
		},
	}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, &stubHandlerTLSRateLimiter{allowed: true}, nil)
	subSvc.SetDNSResolver(&stubHandlerDNS{txt: map[string][]string{"_kedaya-verify.sub-a.example.com": {"verify-tok"}}})

	h := NewSubsiteHandler(subSvc, cfg)
	r := gin.New()
	r.GET("/internal/subsites/tls-ask", h.TLSAsk)

	// 1. Remote non-loopback peer without secret MUST be denied even with spoofed X-Forwarded-For
	req := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "198.51.100.25:55555"
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 1b. RED-TEAM: Loopback peer (e.g. main-site Nginx stripping X-Subsite-Edge-Secret) WITHOUT secret
	// MUST be denied whenever SUBSITE_EDGE_SECRET is configured!
	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 2. Wrong secret even on loopback MUST be denied
	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set(middleware2.SubsiteEdgeSecretHeader, "wrong-secret")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 3. Matching secret passes valid domain, denies unknown domain
	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "198.51.100.25:55555"
	req.Header.Set(middleware2.SubsiteEdgeSecretHeader, "edge-secret-test-1234")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=unknown.example.com", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set(middleware2.SubsiteEdgeSecretHeader, "edge-secret-test-1234")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 4. Dev fallback when EdgeSecret is empty: direct loopback allowed, remote peer denied
	devCfg := &config.Config{
		Subsite: config.SubsiteConfig{
			TLSCertRatePerDomainPerDay: 5,
			TLSCertGlobalPerMinute:     10,
		},
	}
	devH := NewSubsiteHandler(subSvc, devCfg)
	devR := gin.New()
	devR.GET("/internal/subsites/tls-ask", devH.TLSAsk)

	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	w = httptest.NewRecorder()
	devR.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "198.51.100.25:55555"
	w = httptest.NewRecorder()
	devR.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestAuthHandler_SubsiteOAuthBrokerTicketAndExchange(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "SubB"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub-a.example.com": {ID: 1, SubsiteID: 1, Domain: "sub-a.example.com", Status: service.SubsiteDomainStatusActive},
			"sub-b.example.com": {ID: 2, SubsiteID: 2, Domain: "sub-b.example.com", Status: service.SubsiteDomainStatusActive},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:     "unit-test-jwt-secret-value-123456",
			ExpireHour: 1,
		},
	}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	ticketStore := &stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}
	broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)

	sub1ID := int64(1)
	sub2ID := int64(2)
	userRepo := &stubHandlerUserRepo{
		users: map[int64]*service.User{
			88: {ID: 88, Email: "alice@example.com", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &sub1ID},
			89: {ID: 89, Email: "main-old@example.com", Role: service.RoleUser, Status: service.StatusActive},
			90: {ID: 90, Email: "sub2-user@example.com", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &sub2ID},
		},
	}
	authSvc := service.NewAuthService(nil, userRepo, nil, &stubHandlerRefreshTokenCache{}, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	authHandler := NewAuthHandler(cfg, authSvc, nil, nil, nil, nil, nil, nil)
	authHandler.SetSubsiteServices(subSvc, broker)

	// 1. captureOAuthSubsiteOriginForProvider rejects untrusted subsite_domain with 400
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?subsite_domain=evil.example.com", nil)
	require.False(t, authHandler.captureOAuthSubsiteOriginForProvider(c, "github", true))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 2. captureOAuthSubsiteOriginForProvider accepts active subsite_domain and sets signed cookie
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?subsite_domain=sub-a.example.com", nil)
	require.True(t, authHandler.captureOAuthSubsiteOriginForProvider(c, "github", true))
	require.NotEmpty(t, w.Result().Cookies())

	// 3. POST /subsite-ticket rejects personal API key (uak_) with 403
	body := bytes.NewBufferString(`{"subsite_domain":"sub-a.example.com","redirect":"/keys"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", body)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 88})
	authHandler.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 3b. POST /subsite-ticket rejects main-site user and cross-subsite user with neutral INVALID_CREDENTIALS
	body = bytes.NewBufferString(`{"subsite_domain":"sub-a.example.com","redirect":"/keys"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", body)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 89})
	authHandler.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_CREDENTIALS")

	body = bytes.NewBufferString(`{"subsite_domain":"sub-a.example.com","redirect":"/keys"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", body)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 90})
	authHandler.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_CREDENTIALS")

	// 4. POST /subsite-ticket mints 30s opaque ticket for interactive JWT user belonging to subsite 1
	body = bytes.NewBufferString(`{"subsite_domain":"sub-a.example.com","redirect":"/keys"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-ticket", body)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 88})
	authHandler.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusOK, w.Code)

	var ticketEnvelope struct {
		Data SubsiteOAuthTicketResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ticketEnvelope))
	require.NotEmpty(t, ticketEnvelope.Data.Ticket)
	require.Equal(t, "sub-a.example.com", ticketEnvelope.Data.SubsiteDomain)
	require.Contains(t, ticketEnvelope.Data.CallbackURL, "https://sub-a.example.com/auth/handoff-callback#")

	// 5. POST /subsite-exchange without active SubsiteTenant context fails (401)
	exBody := bytes.NewBufferString(`{"ticket":"` + ticketEnvelope.Data.Ticket + `"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-exchange", exBody)
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.ExchangeSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 6. POST /subsite-exchange on matching subsite tenant succeeds once and returns AuthResponse
	exBody = bytes.NewBufferString(`{"ticket":"` + ticketEnvelope.Data.Ticket + `"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-exchange", exBody)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(service.WithSubsiteTenant(req.Context(), &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub-a.example.com", DomainStatus: service.SubsiteDomainStatusActive,
	}))
	c.Request = req
	authHandler.ExchangeSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"access_token"`)
	require.Contains(t, w.Body.String(), `"redirect":"/keys"`)

	// 7. Replay on same ticket fails (401)
	exBody = bytes.NewBufferString(`{"ticket":"` + ticketEnvelope.Data.Ticket + `"}`)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-exchange", exBody)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(service.WithSubsiteTenant(req.Context(), &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub-a.example.com", DomainStatus: service.SubsiteDomainStatusActive,
	}))
	c.Request = req
	authHandler.ExchangeSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 8. Signed origin cookie fails closed when secret is empty
	require.Empty(t, buildSubsiteOriginCookieValue(1, "sub-a.example.com", ""))
	_, _, ok := parseSubsiteOriginCookieValue("1:sub-a.example.com", "")
	require.False(t, ok)
}

type stubHandlerTotpCache struct {
	mu       sync.Mutex
	sessions map[string]*service.TotpLoginSession
	used     map[string]bool
}

func (c *stubHandlerTotpCache) GetSetupSession(context.Context, int64) (*service.TotpSetupSession, error) {
	return nil, nil
}
func (c *stubHandlerTotpCache) SetSetupSession(context.Context, int64, *service.TotpSetupSession, time.Duration) error {
	return nil
}
func (c *stubHandlerTotpCache) DeleteSetupSession(context.Context, int64) error { return nil }
func (c *stubHandlerTotpCache) GetLoginSession(_ context.Context, tempToken string) (*service.TotpLoginSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[tempToken]
	if s == nil {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}
func (c *stubHandlerTotpCache) SetLoginSession(_ context.Context, tempToken string, session *service.TotpLoginSession, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *session
	c.sessions[tempToken] = &cp
	return nil
}
func (c *stubHandlerTotpCache) DeleteLoginSession(_ context.Context, tempToken string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sessions, tempToken)
	return nil
}
func (c *stubHandlerTotpCache) IncrementVerifyAttempts(context.Context, int64) (int, error) {
	return 1, nil
}
func (c *stubHandlerTotpCache) GetVerifyAttempts(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *stubHandlerTotpCache) ClearVerifyAttempts(context.Context, int64) error { return nil }
func (c *stubHandlerTotpCache) SetStepUpGrant(context.Context, int64, string, service.Factor, time.Duration) error {
	return nil
}
func (c *stubHandlerTotpCache) HasStepUpGrant(context.Context, int64, string, service.Factor) (bool, error) {
	return false, nil
}
func (c *stubHandlerTotpCache) StepUpGrantRemaining(context.Context, int64, string, service.Factor) (time.Duration, bool, error) {
	return 0, false, nil
}
func (c *stubHandlerTotpCache) MarkLoginCodeUsed(_ context.Context, _ int64, digest string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.used[digest] {
		return false, nil
	}
	c.used[digest] = true
	return true, nil
}

type stubHandlerEncryptor struct{}

func (e *stubHandlerEncryptor) Encrypt(p string) (string, error) { return p, nil }
func (e *stubHandlerEncryptor) Decrypt(c string) (string, error) { return c, nil }

func TestAuthHandler_Login2FA_SubsiteHandoffAndDualFactorGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	totpSecret := "JBSWY3DPEHPK3PXP"
	repo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub-a.example.com": {ID: 1, SubsiteID: 1, Domain: "sub-a.example.com", Status: service.SubsiteDomainStatusActive},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:     "unit-test-jwt-secret-value-123456",
			ExpireHour: 1,
		},
	}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, &stubHandlerTLSRateLimiter{allowed: true}, nil)
	ticketStore := &stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}
	broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)

	sub1ID := int64(1)
	userRepo := &stubHandlerUserRepo{
		users: map[int64]*service.User{
			88: {
				ID:                  88,
				Email:               "alice@example.com",
				Role:                service.RoleUser,
				Status:              service.StatusActive,
				SubsiteID:           &sub1ID,
				TotpEnabled:         true,
				TotpSecretEncrypted: &totpSecret,
			},
		},
	}
	totpCache := &stubHandlerTotpCache{
		sessions: map[string]*service.TotpLoginSession{},
		used:     map[string]bool{},
	}
	totpSvc := service.NewTotpService(userRepo, &stubHandlerEncryptor{}, totpCache, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	authSvc := service.NewAuthService(nil, userRepo, nil, &stubHandlerRefreshTokenCache{}, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	authHandler := NewAuthHandler(cfg, authSvc, userSvc, nil, nil, nil, totpSvc, nil)
	authHandler.SetSubsiteServices(subSvc, broker)

	tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub-a.example.com", DomainStatus: service.SubsiteDomainStatusActive,
	}

	// 1. Single-factor TOTP session with subsite handoff mints ticket ONLY after valid TOTP passes.
	tempToken, err := totpSvc.CreateLoginSessionForFactors(ctx, 88, "alice@example.com", []service.Factor{service.FactorTOTP}, nil)
	require.NoError(t, err)
	authHandler.attachTotpLoginSubsiteHandoff(ctx, tempToken, tenant, "/keys", "github")

	code, err := totp.GenerateCode(totpSecret, time.Now())
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
		bytes.NewBufferString(`{"temp_token":"`+tempToken+`","totp_code":"`+code+`"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login2FA(c)
	require.Equal(t, http.StatusOK, w.Code)

	var env struct {
		Data AuthResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Empty(t, env.Data.AccessToken, "subsite 2FA handoff MUST clear platform access_token")
	require.Empty(t, env.Data.RefreshToken, "subsite 2FA handoff MUST clear platform refresh_token")
	require.Equal(t, "sub-a.example.com", env.Data.SubsiteDomain)
	require.NotEmpty(t, env.Data.SubsiteTicket)
	require.Contains(t, env.Data.SubsiteCallbackURL, "https://sub-a.example.com/auth/handoff-callback#")
	require.Equal(t, env.Data.SubsiteCallbackURL, env.Data.SubsiteHandoffURL)

	// Ticket minted by Login2FA exchanges cleanly once on the target subsite domain
	ticketData, err := broker.ConsumeTicket(ctx, env.Data.SubsiteTicket, "sub-a.example.com")
	require.NoError(t, err)
	require.Equal(t, int64(88), ticketData.UserID)
	require.Equal(t, "/keys", ticketData.RedirectTo)

	// 2. Dual-factor [TOTP, Passkey]: passing TOTP via Login2FA returns next-factor challenge,
	// preserves SubsiteHandoff across MarkLoginFactorPassed, and MUST NOT mint a subsite ticket early.
	dualToken, err := totpSvc.CreateLoginSessionForFactors(ctx, 88, "alice@example.com", []service.Factor{service.FactorTOTP, service.FactorPasskey}, nil)
	require.NoError(t, err)
	authHandler.attachTotpLoginSubsiteHandoff(ctx, dualToken, tenant, "/billing", "oidc")
	totpCache.used = map[string]bool{} // allow fresh TOTP verification for second login session

	wDual := httptest.NewRecorder()
	cDual, _ := gin.CreateTestContext(wDual)
	cDual.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
		bytes.NewBufferString(`{"temp_token":"`+dualToken+`","totp_code":"`+code+`"}`))
	cDual.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login2FA(cDual)
	// h.passkeys is nil in this test harness: Login2FA MUST fail-closed on the remaining passkey factor,
	// NEVER issue tokens or mint a subsite ticket early, and MUST preserve SubsiteHandoff on the session.
	require.Equal(t, http.StatusForbidden, wDual.Code)
	require.NotContains(t, wDual.Body.String(), `"access_token"`)
	require.NotContains(t, wDual.Body.String(), `"subsite_ticket"`)
	require.Empty(t, ticketStore.tickets)

	updated, err := totpSvc.GetLoginSession(ctx, dualToken)
	require.NoError(t, err)
	require.NotNil(t, updated.SubsiteHandoff)
	require.Equal(t, "sub-a.example.com", updated.SubsiteHandoff.Domain)
	require.Equal(t, "/billing", updated.SubsiteHandoff.RedirectTo)
	require.Equal(t, []service.Factor{service.FactorPasskey}, service.LoginSessionMissingFactors(updated))
}

type stubHandlerSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *stubHandlerSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *stubHandlerSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func TestAuthHandler_ForgotPassword_DoesNotOverrideMainURLFromSubsiteHost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// When main-site frontend_url is empty, ForgotPassword MUST NOT substitute the incoming
	// request's SubsiteTenant domain (otherwise an attacker's subsite host could take over
	// password reset links for main-site users and admins).
	cfg := &config.Config{
		Server: config.ServerConfig{FrontendURL: ""},
	}
	settingSvc := service.NewSettingService(&stubHandlerSettingRepo{values: map[string]string{}}, cfg)
	authSvc := service.NewAuthService(nil, nil, nil, nil, cfg, settingSvc, nil, nil, nil, nil, nil, nil, nil)
	authHandler := NewAuthHandler(cfg, authSvc, nil, settingSvc, nil, nil, nil, nil)

	tenant := &service.SubsiteTenant{
		ID:           10,
		OwnerUserID:  100,
		Status:       service.SubsiteStatusActive,
		Domain:       "evil-sub.example.com",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Evil Subsite",
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password",
		bytes.NewBufferString(`{"email":"admin@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
	c.Set(middleware2.SubsiteTenantContextKey, tenant)

	authHandler.ForgotPassword(c)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "Password reset is not configured")
}

func TestSubsiteHandler_TLSAskFailsClosedInReleaseModeWhenEdgeSecretEmpty(t *testing.T) {
	// N-13: In production/release mode, empty SUBSITE_EDGE_SECRET MUST fail closed (403)
	// even for 127.0.0.1 loopback requests.
	prevMode := gin.Mode()
	t.Cleanup(func() { gin.SetMode(prevMode) })

	verifiedAt := time.Now().UTC()
	repo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub-a.example.com": {ID: 1, SubsiteID: 1, Domain: "sub-a.example.com", Status: service.SubsiteDomainStatusDNSVerified, VerifyToken: "verify-tok", DNSVerifiedAt: &verifiedAt},
		},
	}
	releaseCfg := &config.Config{
		Server: config.ServerConfig{Mode: "release"},
		Subsite: config.SubsiteConfig{
			EdgeSecret:                 "",
			TLSCertRatePerDomainPerDay: 5,
			TLSCertGlobalPerMinute:     10,
		},
	}
	subSvc := service.NewSubsiteService(repo, releaseCfg, nil, nil, &stubHandlerTLSRateLimiter{allowed: true}, nil)
	subSvc.SetDNSResolver(&stubHandlerDNS{txt: map[string][]string{"_kedaya-verify.sub-a.example.com": {"verify-tok"}}})

	gin.SetMode(gin.ReleaseMode)
	h := NewSubsiteHandler(subSvc, releaseCfg)
	r := gin.New()
	r.GET("/internal/subsites/tls-ask", h.TLSAsk)

	req := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}

type stubSelfApplyUserRepo struct {
	service.UserRepository
	mu    sync.Mutex
	users map[int64]*service.User
}

func (r *stubSelfApplyUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type stubSelfApplySubsiteRepo struct {
	service.SubsiteRepository
	mu       sync.Mutex
	userRepo *stubSelfApplyUserRepo
	subsites map[int64]*service.Subsite
	apps     map[int64]*service.SubsiteApplication
	nextID   int64
}

func (r *stubSelfApplySubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *stubSelfApplySubsiteRepo) GetLatestApplicationByUserID(_ context.Context, userID int64) (*service.SubsiteApplication, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var latest *service.SubsiteApplication
	for _, a := range r.apps {
		if a.UserID == userID && (latest == nil || a.ID > latest.ID) {
			latest = a
		}
	}
	if latest == nil {
		return nil, service.ErrSubsiteApplicationNotFound
	}
	cp := *latest
	return &cp, nil
}

func (r *stubSelfApplySubsiteRepo) CreateSubsiteApplicationAtomic(_ context.Context, input service.SubmitSubsiteApplicationAtomicInput) (*service.SubsiteApplication, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userRepo.mu.Lock()
	defer r.userRepo.mu.Unlock()
	u, ok := r.userRepo.users[input.UserID]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	if u.Status != service.StatusActive {
		return nil, service.ErrUserNotActive
	}
	if u.SubsiteID != nil && *u.SubsiteID > 0 {
		return nil, service.ErrSubsiteDownstreamUserForbidden
	}
	for _, a := range r.apps {
		if a.UserID == input.UserID && a.Status == service.SubsiteApplicationStatusPending {
			return nil, service.ErrSubsiteApplicationPending
		}
	}
	totalRecharged := decimal.NewFromFloat(u.TotalRecharged).Truncate(8)
	qual := service.SubsiteQualificationCumulativeRecharge
	feeDec := decimal.Zero
	var feePaidAt *time.Time
	var feeRef string
	now := time.Now().UTC()
	if totalRecharged.LessThan(input.MinTotalRecharged) {
		qual = service.SubsiteQualificationBalanceFee
		feeDec = input.BalanceFee.Truncate(8)
	}
	if input.MaxFeeAmount != nil && feeDec.GreaterThan(input.MaxFeeAmount.Truncate(8)) {
		return nil, service.ErrSubsiteApplyTermsChanged
	}
	if qual == service.SubsiteQualificationBalanceFee && feeDec.IsPositive() {
		spendable := decimal.NewFromFloat(u.Balance).Sub(decimal.NewFromFloat(u.FrozenBalance))
		if spendable.LessThan(feeDec) {
			return nil, service.ErrSubsiteInsufficientBalance
		}
		newBal, _ := decimal.NewFromFloat(u.Balance).Sub(feeDec).Float64()
		u.Balance = newBal
		t := now
		feePaidAt = &t
		feeRef = input.FeeRefID
	}
	r.nextID++
	thresh, _ := input.MinTotalRecharged.Float64()
	recharged, _ := totalRecharged.Float64()
	fee, _ := feeDec.Float64()
	app := &service.SubsiteApplication{
		ID:                     r.nextID,
		UserID:                 input.UserID,
		UserEmail:              u.Email,
		SiteName:               input.SiteName,
		ApplyReason:            input.ApplyReason,
		Status:                 service.SubsiteApplicationStatusPending,
		QualificationType:      qual,
		ThresholdSnapshot:      thresh,
		TotalRechargedSnapshot: recharged,
		FeeAmount:              fee,
		FeePaidAt:              feePaidAt,
		FeeRefID:               feeRef,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	cp := *app
	r.apps[app.ID] = &cp
	return app, nil
}

func (r *stubSelfApplySubsiteRepo) ApproveApplicationAtomic(_ context.Context, appID, adminUserID int64, note string, _ *service.AdminCreateSubsiteInput) (*service.SubsiteApplication, *service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.apps[appID]
	if !ok {
		return nil, nil, service.ErrSubsiteApplicationNotFound
	}
	if a.Status != service.SubsiteApplicationStatusPending {
		return nil, nil, service.ErrSubsiteApplicationNotPending
	}
	now := time.Now().UTC()
	var approvedBy *int64
	if adminUserID > 0 {
		v := adminUserID
		approvedBy = &v
	}
	r.nextID++
	sub := &service.Subsite{
		ID:          r.nextID,
		OwnerUserID: a.UserID,
		Status:      service.SubsiteStatusActive,
		SiteName:    a.SiteName,
		ApprovedAt:  &now,
		ApprovedBy:  approvedBy,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	r.subsites[sub.ID] = sub
	subID := sub.ID
	a.Status = service.SubsiteApplicationStatusApproved
	a.SubsiteID = &subID
	a.ReviewedBy = approvedBy
	a.ReviewedAt = &now
	a.ReviewNote = note
	a.UpdatedAt = now
	appCopy := *a
	subCopy := *sub
	return &appCopy, &subCopy, nil
}

func (r *stubSelfApplySubsiteRepo) CreateAuditLog(_ context.Context, _ *service.SubsiteAuditLog) error {
	return nil
}

func (r *stubSelfApplySubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if r != nil && r.userRepo != nil {
		if u, ok := r.userRepo.users[userID]; ok && u != nil && u.SubsiteID != nil {
			cp := *u.SubsiteID
			return &cp, nil
		}
	}
	return nil, nil
}

func TestSubsiteHandler_SelfApplication_GuardsSanitizationAndPublicSettings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(9)
	userRepo := &stubSelfApplyUserRepo{
		users: map[int64]*service.User{
			10: {ID: 10, Email: "main@example.test", Status: service.StatusActive, Balance: 300, TotalRecharged: 200},
			20: {ID: 20, Email: "subuser@example.test", Status: service.StatusActive, Balance: 500, TotalRecharged: 2000, SubsiteID: &subID},
		},
	}
	subRepo := &stubSelfApplySubsiteRepo{
		userRepo: userRepo,
		subsites: map[int64]*service.Subsite{},
		apps:     map[int64]*service.SubsiteApplication{},
	}
	settingRepo := &stubHandlerSettingRepo{values: map[string]string{}}
	cfg := &config.Config{}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subSvc := service.NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	h := NewSubsiteHandler(subSvc, cfg)
	h.SetConsoleService(consoleSvc)
	settingH := NewSettingHandler(settingSvc, "2.4.7")

	// 0. When unset in DB, PublicSettings & SSR injection default to subsite_enabled=false and subsite_self_apply_enabled=false.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	settingH.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subsite_enabled":false`)
	require.Contains(t, w.Body.String(), `"subsite_self_apply_enabled":false`)

	defaultInj, err := settingSvc.GetPublicSettingsForInjection(context.Background())
	require.NoError(t, err)
	defaultInjPayload, ok := defaultInj.(*service.PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.NotNil(t, defaultInjPayload.SubsiteEnabled)
	require.False(t, *defaultInjPayload.SubsiteEnabled)
	require.NotNil(t, defaultInjPayload.SubsiteSelfApplyEnabled)
	require.False(t, *defaultInjPayload.SubsiteSelfApplyEnabled)

	// 1. After opting in subsite_enabled=true and subsite_self_apply_enabled=true, main site reports true while subsite still omits them.
	settingRepo.values[service.SettingKeySubsiteEnabled] = "true"
	settingRepo.values[service.SettingKeySubsiteSelfApplyEnabled] = "true"

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	settingH.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subsite_enabled":true`)
	require.Contains(t, w.Body.String(), `"subsite_self_apply_enabled":true`)

	tenant := &service.SubsiteTenant{
		ID: 9, OwnerUserID: 99, Status: service.SubsiteStatusActive, Domain: "sub.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
	settingH.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "subsite_enabled")
	require.NotContains(t, w.Body.String(), "subsite_self_apply_enabled")
	require.Contains(t, w.Body.String(), `"tenant_isolated":true`)

	inj, err := settingSvc.GetPublicSettingsForInjection(service.WithSubsiteTenant(context.Background(), tenant))
	require.NoError(t, err)
	injPayload, ok := inj.(*service.PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.Nil(t, injPayload.SubsiteEnabled)
	require.Nil(t, injPayload.SubsiteSelfApplyEnabled)
	require.True(t, injPayload.TenantIsolated)

	mainInj, err := settingSvc.GetPublicSettingsForInjection(context.Background())
	require.NoError(t, err)
	mainInjPayload, ok := mainInj.(*service.PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.NotNil(t, mainInjPayload.SubsiteEnabled)
	require.True(t, *mainInjPayload.SubsiteEnabled)

	// 2. uak_ personal API key is rejected (403) on both GET and POST.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/api/v1/user/subsite-application", bytes.NewBufferString(`{"site_name":"A","apply_reason":"B"}`))
		c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 10})
		if method == http.MethodGet {
			h.GetMyApplication(c)
		} else {
			h.SubmitMyApplication(c)
		}
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")
	}

	// 3. Active subsite domain tenant returns neutral 404 NOT_FOUND on both GET and POST.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		rReq := httptest.NewRequest(method, "/api/v1/user/subsite-application", bytes.NewBufferString(`{"site_name":"A","apply_reason":"B"}`))
		c.Request = rReq.WithContext(service.WithSubsiteTenant(rReq.Context(), tenant))
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 10})
		if method == http.MethodGet {
			h.GetMyApplication(c)
		} else {
			h.SubmitMyApplication(c)
		}
		require.Equal(t, http.StatusNotFound, w.Code)
		require.Contains(t, w.Body.String(), `"code":"NOT_FOUND"`)
		require.NotContains(t, w.Body.String(), "SUBSITE")
	}

	// 4. Downstream subsite user (subsite_id != nil) gets neutral 404 on both GET and POST (even on main host).
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/subsite-application", nil)
	c.Set("auth_method", service.AuditAuthMethodJWT)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 20})
	h.GetMyApplication(c)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), `"code":"NOT_FOUND"`)
	require.NotContains(t, w.Body.String(), "SUBSITE")

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/subsite-application", bytes.NewBufferString(`{"site_name":"Sub","apply_reason":"Want"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_method", service.AuditAuthMethodJWT)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 20})
	h.SubmitMyApplication(c)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), `"code":"NOT_FOUND"`)
	require.NotContains(t, w.Body.String(), "SUBSITE")

	// 5. Main-site JWT user GET & POST strips XSS, debits 188, and updates spendable_balance.
	// First verify max_fee_amount guard rejects higher fee without debiting.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/subsite-application",
		bytes.NewBufferString(`{"site_name":"极光云","apply_reason":"团队长期推广","max_fee_amount":0}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_method", service.AuditAuthMethodJWT)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 10})
	h.SubmitMyApplication(c)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_APPLY_TERMS_CHANGED")
	require.InDelta(t, 300.0, userRepo.users[10].Balance, 1e-9)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/subsite-application",
		bytes.NewBufferString(`{"site_name":"<img src=x onerror=alert(1)>极光云","apply_reason":"<b>团队长期推广</b>","max_fee_amount":188}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_method", service.AuditAuthMethodJWT)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 10})
	h.SubmitMyApplication(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_name":"极光云"`)
	require.Contains(t, w.Body.String(), `"apply_reason":"团队长期推广"`)
	require.Contains(t, w.Body.String(), `"spendable_balance":112`)
	// Auto-approve is ON by default: application immediately activates the subsite.
	require.Contains(t, w.Body.String(), `"auto_approve":true`)
	require.Contains(t, w.Body.String(), `"owns_subsite":true`)
	require.Contains(t, w.Body.String(), `"owned_subsite_status":"active"`)
	require.Contains(t, w.Body.String(), `"block_reason":"already_owns_subsite"`)

	// 6. When auto_approve is disabled, a new applicant stays in pending_application.
	settingRepo.values[service.SettingKeySubsiteApplyAutoApprove] = "false"
	userRepo.users[30] = &service.User{ID: 30, Email: "manual@example.test", Status: service.StatusActive, Balance: 300, TotalRecharged: 200}
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/subsite-application",
		bytes.NewBufferString(`{"site_name":"星辰云","apply_reason":"人工审核模式","max_fee_amount":188}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("auth_method", service.AuditAuthMethodJWT)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 30})
	h.SubmitMyApplication(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"auto_approve":false`)
	require.Contains(t, w.Body.String(), `"owns_subsite":false`)
	require.Contains(t, w.Body.String(), `"block_reason":"pending_application"`)

	// 7. When global subsite_enabled=false, main-site public settings report false, subsite host still omits it,
	// main-site GET/POST subsite-application return 403 SUBSITE_DISABLED, and subsite host still returns neutral 404.
	settingRepo.values[service.SettingKeySubsiteEnabled] = "false"

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	settingH.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subsite_enabled":false`)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
	settingH.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "subsite_enabled")

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/api/v1/user/subsite-application",
			bytes.NewBufferString(`{"site_name":"关闭测试","apply_reason":"测试关闭开关"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 30})
		if method == http.MethodGet {
			h.GetMyApplication(c)
		} else {
			h.SubmitMyApplication(c)
		}
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_DISABLED")

		// Subsite host must still receive neutral 404 rather than leaking SUBSITE_DISABLED.
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		subReq := httptest.NewRequest(method, "/api/v1/user/subsite-application",
			bytes.NewBufferString(`{"site_name":"关闭测试","apply_reason":"测试关闭开关"}`))
		subReq.Header.Set("Content-Type", "application/json")
		c.Request = subReq.WithContext(service.WithSubsiteTenant(subReq.Context(), tenant))
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 20})
		if method == http.MethodGet {
			h.GetMyApplication(c)
		} else {
			h.SubmitMyApplication(c)
		}
		require.Equal(t, http.StatusNotFound, w.Code)
		require.NotContains(t, w.Body.String(), "SUBSITE_DISABLED")
	}
}

func TestSubsiteHandler_TLSAskDualKeyRotation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verifiedAt := time.Now().UTC()
	repo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub-a.example.com": {ID: 1, SubsiteID: 1, Domain: "sub-a.example.com", Status: service.SubsiteDomainStatusDNSVerified, VerifyToken: "verify-tok", DNSVerifiedAt: &verifiedAt},
		},
	}

	cases := []struct {
		name      string
		subCfg    config.SubsiteConfig
		validKeys []string
	}{
		{
			name: "primary and previous env fields",
			subCfg: config.SubsiteConfig{
				EdgeSecret:                 "tls-ask-secret-v2",
				EdgeSecretPrevious:         "tls-ask-secret-v1",
				TLSCertRatePerDomainPerDay: 5,
				TLSCertGlobalPerMinute:     10,
			},
			validKeys: []string{"tls-ask-secret-v2", "tls-ask-secret-v1"},
		},
		{
			name: "opaque secret with comma is not split",
			subCfg: config.SubsiteConfig{
				EdgeSecret:                 "tls-ask,with-comma",
				EdgeSecretPrevious:         "tls-ask-prev",
				TLSCertRatePerDomainPerDay: 5,
				TLSCertGlobalPerMinute:     10,
			},
			validKeys: []string{"tls-ask,with-comma", "tls-ask-prev"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Subsite: tc.subCfg}
			subSvc := service.NewSubsiteService(repo, cfg, nil, nil, &stubHandlerTLSRateLimiter{allowed: true}, nil)
			subSvc.SetDNSResolver(&stubHandlerDNS{txt: map[string][]string{"_kedaya-verify.sub-a.example.com": {"verify-tok"}}})
			require.True(t, subSvc.EdgeSecretConfigured())

			h := NewSubsiteHandler(subSvc, cfg)
			r := gin.New()
			r.GET("/internal/subsites/tls-ask", h.TLSAsk)

			for _, key := range tc.validKeys {
				req := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
				req.RemoteAddr = "198.51.100.25:55555"
				req.Header.Set(middleware2.SubsiteEdgeSecretHeader, key)
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				require.Equal(t, http.StatusOK, w.Code, "expected secret %q to pass", key)
			}

			// Mismatched secret denied (even on loopback)
			req := httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
			req.RemoteAddr = "127.0.0.1:44444"
			req.Header.Set(middleware2.SubsiteEdgeSecretHeader, "wrong-secret")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code)

			// Duplicate secret headers denied
			req = httptest.NewRequest(http.MethodGet, "/internal/subsites/tls-ask?domain=sub-a.example.com", nil)
			req.RemoteAddr = "127.0.0.1:44444"
			req.Header.Add(middleware2.SubsiteEdgeSecretHeader, tc.validKeys[0])
			req.Header.Add(middleware2.SubsiteEdgeSecretHeader, tc.validKeys[1])
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code)
		})
	}
}
