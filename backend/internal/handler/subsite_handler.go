package handler

import (
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// SubsiteHandler serves internal edge integration endpoints such as Caddy On-Demand TLS ask
// as well as main-site user subsite self-application endpoints.
type SubsiteHandler struct {
	subsiteService *service.SubsiteService
	consoleSvc     *service.SubsiteConsoleService
	cfg            *config.Config
}

func NewSubsiteHandler(subsiteService *service.SubsiteService, cfg *config.Config) *SubsiteHandler {
	return &SubsiteHandler{
		subsiteService: subsiteService,
		cfg:            cfg,
	}
}

// SetConsoleService attaches SubsiteConsoleService for main-site self-service subsite applications.
func (h *SubsiteHandler) SetConsoleService(consoleSvc *service.SubsiteConsoleService) {
	if h == nil {
		return
	}
	h.consoleSvc = consoleSvc
}

func (h *SubsiteHandler) requireMainSiteInteractiveUser(c *gin.Context) (int64, bool) {
	if c == nil || c.Request == nil {
		return 0, false
	}
	authMethod := strings.TrimSpace(c.GetString("auth_method"))
	if authMethod == service.AuditAuthMethodUserAPIKey || (authMethod != "" && authMethod != service.AuditAuthMethodJWT) {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access subsite self-application",
		))
		return 0, false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return 0, false
	}
	if tenant, hasTenant := service.SubsiteTenantFromContext(c.Request.Context()); hasTenant && tenant != nil && tenant.ID > 0 {
		response.ErrorFrom(c, service.ErrSubsiteMainSiteOnly)
		return 0, false
	}
	return subject.UserID, true
}

// GetMyApplication returns the current user's subsite application eligibility & latest status.
// GET /api/v1/user/subsite-application
func (h *SubsiteHandler) GetMyApplication(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireMainSiteInteractiveUser(c)
	if !ok {
		return
	}
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	view, err := h.consoleSvc.GetMySubsiteApplicationStatus(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// SubmitMyApplication submits a main-site subsite application with dual-threshold gating.
// POST /api/v1/user/subsite-application
func (h *SubsiteHandler) SubmitMyApplication(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireMainSiteInteractiveUser(c)
	if !ok {
		return
	}
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		SiteName     string   `json:"site_name" binding:"required"`
		ApplyReason  string   `json:"apply_reason" binding:"required"`
		MaxFeeAmount *float64 `json:"max_fee_amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	view, err := h.consoleSvc.SubmitSubsiteApplication(c.Request.Context(), userID, req.SiteName, req.ApplyReason, req.MaxFeeAmount)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// SubsiteService returns the underlying SubsiteService for router middleware wiring.
func (h *SubsiteHandler) SubsiteService() *service.SubsiteService {
	if h == nil {
		return nil
	}
	return h.subsiteService
}

// TLSAsk handles Caddy's On-Demand TLS pre-issuance ask probe.
// GET /internal/subsites/tls-ask?domain=<host>
//
// Access requires a matching X-Subsite-Edge-Secret header when configured (always
// required in release mode; loopback fallback is restricted to non-release dev/test
// mode and never trusts X-Forwarded-For). Returns 200 on pass, 403 on any denial.
func (h *SubsiteHandler) TLSAsk(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h == nil || h.subsiteService == nil {
		c.JSON(http.StatusForbidden, gin.H{"allowed": false})
		return
	}
	if !h.authorizeTLSAskRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"allowed": false})
		return
	}

	// Pass raw query value without TrimSpace so control characters (e.g. \r\n)
	// are rejected by CheckTLSAsk / NormalizeSubsiteDomain instead of stripped.
	domain := c.Query("domain")
	if err := h.subsiteService.CheckTLSAsk(c.Request.Context(), domain); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"allowed": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"allowed": true})
}

func (h *SubsiteHandler) authorizeTLSAskRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	// Reject any request carrying public edge forwarding headers even when
	// X-Subsite-Edge-Secret matches: public subsite traffic via Caddy :10443
	// attaches X-Subsite-Host, whereas dedicated internal tls-ask probes strip both.
	for _, v := range c.Request.Header.Values(middleware2.SubsiteHostHeader) {
		if v != "" {
			return false
		}
	}
	for _, v := range c.Request.Header.Values("X-Forwarded-Host") {
		if v != "" {
			return false
		}
	}
	expectedSecret := ""
	if h.cfg != nil {
		expectedSecret = strings.TrimSpace(h.cfg.Subsite.EdgeSecret)
	}
	headerSecret := c.GetHeader(middleware2.SubsiteEdgeSecretHeader)
	if expectedSecret != "" {
		// Whenever SUBSITE_EDGE_SECRET is configured (all production deployments),
		// NEVER fall back to loopback IP: behind local Nginx (127.0.0.1:8443 -> sub2api),
		// public requests also arrive from 127.0.0.1 with X-Subsite-Edge-Secret stripped.
		return headerSecret != "" && subtle.ConstantTimeCompare([]byte(headerSecret), []byte(expectedSecret)) == 1
	}

	// Fail closed when SUBSITE_EDGE_SECRET is unset unless explicitly running in
	// dev (server.mode=debug) or unit-test mode (gin.TestMode with non-release config).
	// In production, a missing edge secret MUST NOT fall back to loopback IP because
	// local Nginx proxies public traffic over 127.0.0.1.
	serverMode := ""
	if h.cfg != nil {
		serverMode = strings.TrimSpace(h.cfg.Server.Mode)
	}
	if strings.EqualFold(serverMode, gin.ReleaseMode) {
		return false
	}
	if gin.Mode() != gin.TestMode && !strings.EqualFold(serverMode, gin.DebugMode) {
		return false
	}

	remoteAddr := strings.TrimSpace(c.Request.RemoteAddr)
	host := remoteAddr
	if splitHost, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = splitHost
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
