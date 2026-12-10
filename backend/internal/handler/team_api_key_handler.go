package handler

import (
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// TeamAPIKeyHandler handles team-scoped API key endpoints (/api/v1/teams/:id/api-keys*).
type TeamAPIKeyHandler struct {
	apiKeyService       *service.APIKeyService
	secretService       *service.APIKeySecretService
	verificationService *service.APIKeyVerificationService
}

// NewTeamAPIKeyHandler creates a TeamAPIKeyHandler.
func NewTeamAPIKeyHandler(apiKeyService *service.APIKeyService, secretService *service.APIKeySecretService) *TeamAPIKeyHandler {
	return &TeamAPIKeyHandler{
		apiKeyService: apiKeyService,
		secretService: secretService,
	}
}

// SetVerificationService attaches the identity verification service for key creation/rotation.
func (h *TeamAPIKeyHandler) SetVerificationService(verificationService *service.APIKeyVerificationService) {
	if h == nil {
		return
	}
	h.verificationService = verificationService
}

// SetPasswordAttemptLimiter attaches the per-user password verification failure limiter.
func (h *TeamAPIKeyHandler) SetPasswordAttemptLimiter(limiter service.APIKeyPasswordAttemptLimiter) {
	if h == nil || h.verificationService == nil {
		return
	}
	h.verificationService.SetPasswordAttemptLimiter(limiter)
}

func (h *TeamAPIKeyHandler) requireInteractiveUser(c *gin.Context) (int64, bool) {
	if c == nil || c.Request == nil {
		return 0, false
	}
	authMethod := strings.TrimSpace(c.GetString("auth_method"))
	if authMethod == service.AuditAuthMethodUserAPIKey || (authMethod != "" && authMethod != service.AuditAuthMethodJWT) {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access team endpoints",
		))
		return 0, false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return 0, false
	}
	if h == nil || h.apiKeyService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return 0, false
	}
	return subject.UserID, true
}

func (h *TeamAPIKeyHandler) verifyCreateOrRotate(
	c *gin.Context,
	userID int64,
	verification *apiKeyVerificationRequest,
) (string, error) {
	if h == nil || h.verificationService == nil {
		return "", nil
	}
	if userID <= 0 {
		return "", service.ErrAPIKeyVerificationUnavailable
	}
	if c != nil && c.GetString("auth_method") == service.AuditAuthMethodUserAPIKey {
		setVerificationAudit(c, nil, auditVerificationRejected, "PERSONAL_API_KEY_FORBIDDEN")
		return "", infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot create, modify, or rotate API keys",
		)
	}
	result, err := h.verificationService.VerifyForCreate(c.Request.Context(), userID, verification.toService())
	if err != nil {
		setVerificationAudit(c, nil, auditVerificationRejected, infraerrors.Reason(err))
		return "", err
	}
	method := ""
	if result != nil {
		method = result.Factor
		if result.SkippedByUserSetting {
			c.Set(apiKeyVerificationSkippedByUserKey, true)
		}
	}
	c.Set(service.ApiKeyVerificationGuardPassedKey, true)
	return method, nil
}

// List handles listing API keys belonging to a team.
// GET /api/v1/teams/:id/api-keys
func (h *TeamAPIKeyHandler) List(c *gin.Context) {
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}

	page, pageSize := response.ParsePagination(c)
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "created_at"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}

	var filters service.APIKeyListFilters
	if search := strings.TrimSpace(c.Query("search")); search != "" {
		if len(search) > 100 {
			search = search[:100]
		}
		filters.Search = search
	}
	filters.Status = c.Query("status")
	if groupIDStr := c.Query("group_id"); groupIDStr != "" {
		gid, err := strconv.ParseInt(groupIDStr, 10, 64)
		if err == nil {
			filters.GroupID = &gid
		}
	}

	keys, result, err := h.apiKeyService.ListTeamAPIKeys(c.Request.Context(), teamID, userID, params, filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.apiKeyService.AnnotateKeyRotations(keys)

	out := make([]dto.APIKey, 0, len(keys))
	for i := range keys {
		out = append(out, *dto.APIKeyFromService(&keys[i]))
	}
	if h.secretService != nil && len(keys) > 0 {
		ownKeys := make([]service.APIKey, 0, len(keys))
		ownIdx := make([]int, 0, len(keys))
		for i := range keys {
			if keys[i].UserID == userID {
				ownKeys = append(ownKeys, keys[i])
				ownIdx = append(ownIdx, i)
			}
		}
		if len(ownKeys) > 0 {
			ownDTO := make([]dto.APIKey, len(ownKeys))
			for j := range ownKeys {
				ownDTO[j] = out[ownIdx[j]]
			}
			(&APIKeyHandler{secretService: h.secretService}).attachSealedSecretPresence(c.Request.Context(), userID, ownKeys, ownDTO)
			for j, idx := range ownIdx {
				out[idx].HasSealedSecret = ownDTO[j].HasSealedSecret
				out[idx].SealAuthFactor = ownDTO[j].SealAuthFactor
			}
		}
	}
	response.Paginated(c, out, result.Total, page, pageSize)
}

// Create handles creating a new team API key.
// POST /api/v1/teams/:id/api-keys
func (h *TeamAPIKeyHandler) Create(c *gin.Context) {
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}

	var req CreateAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := validateAPIKeyCreateRequest(req); err != nil {
		response.BadRequest(c, "Invalid request: numeric limits must be finite and non-negative, and expires_in_days must be between 1 and 36500")
		return
	}

	svcReq := service.CreateAPIKeyRequest{
		Name:                         req.Name,
		GroupID:                      req.GroupID,
		GroupIDs:                     req.GroupIDs,
		CustomKey:                    req.CustomKey,
		IPWhitelist:                  req.IPWhitelist,
		IPBlacklist:                  req.IPBlacklist,
		ExpiresInDays:                req.ExpiresInDays,
		ConcurrencyLimit:             req.ConcurrencyLimit,
		AnthropicCacheTTLMode:        req.AnthropicCacheTTLMode,
		DeepSeekToolInjectionEnabled: req.DeepSeekToolInjectionEnabled,
		AutoBlockDatacenterIPs:       req.AutoBlockDatacenterIPs,
	}
	if req.Quota != nil {
		svcReq.Quota = *req.Quota
	}
	if req.RateLimit5h != nil {
		svcReq.RateLimit5h = *req.RateLimit5h
	}
	if req.RateLimit1d != nil {
		svcReq.RateLimit1d = *req.RateLimit1d
	}
	if req.RateLimit7d != nil {
		svcReq.RateLimit7d = *req.RateLimit7d
	}

	c.Header("Cache-Control", "no-store")
	verifiedMethod, err := h.verifyCreateOrRotate(c, userID, req.Verification)
	if err != nil {
		respondVerificationError(c, err)
		return
	}

	key, err := h.apiKeyService.CreateTeamAPIKey(c.Request.Context(), teamID, userID, svcReq)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.apiKeyService.AnnotateKeyRotation(key)
	annotateKeyShowVerification(c, verifiedMethod)
	response.Success(c, dto.APIKeySecretFromService(key))
}

// Update handles updating or rotating a team API key.
// PUT /api/v1/teams/:id/api-keys/:key_id
func (h *TeamAPIKeyHandler) Update(c *gin.Context) {
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	keyID, ok := parseTeamPathID(c, "key_id")
	if !ok {
		return
	}

	var req UpdateAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := validateAPIKeyUpdateRequest(req); err != nil {
		response.BadRequest(c, "Invalid request: numeric limits must be finite and non-negative")
		return
	}

	_, _, targetKey, authErr := h.apiKeyService.AuthorizeTeamAPIKeyEdit(c.Request.Context(), teamID, keyID, userID)
	if authErr != nil {
		response.ErrorFrom(c, authErr)
		return
	}
	if req.RegenerateKey && targetKey.UserID != userID {
		response.ErrorFrom(c, service.ErrTeamForbidden)
		return
	}

	svcReq := service.UpdateAPIKeyRequest{
		IPWhitelist:                  req.IPWhitelist,
		IPBlacklist:                  req.IPBlacklist,
		Quota:                        req.Quota,
		ResetQuota:                   req.ResetQuota,
		RateLimit5h:                  req.RateLimit5h,
		RateLimit1d:                  req.RateLimit1d,
		RateLimit7d:                  req.RateLimit7d,
		ResetRateLimitUsage:          req.ResetRateLimitUsage,
		AnthropicCacheTTLMode:        req.AnthropicCacheTTLMode,
		DeepSeekToolInjectionEnabled: req.DeepSeekToolInjectionEnabled,
		AutoBlockDatacenterIPs:       req.AutoBlockDatacenterIPs,
		ConcurrencyLimit:             req.ConcurrencyLimit,
		RegenerateKey:                req.RegenerateKey,
		GroupID:                      req.GroupID,
		GroupIDs:                     req.GroupIDs,
	}
	if req.Name != "" {
		svcReq.Name = &req.Name
	}
	if req.Status != "" {
		svcReq.Status = &req.Status
	}
	if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			svcReq.ExpiresAt = nil
			svcReq.ClearExpiration = true
		} else {
			t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
			if err != nil {
				response.BadRequest(c, "Invalid expires_at format: "+err.Error())
				return
			}
			svcReq.ExpiresAt = &t
		}
	}

	middleware2.SetAuditAction(c, service.AuditActionAPIKeyUpdate)
	if keyUpdateEmitsPlaintext(req) {
		c.Header("Cache-Control", "no-store")
		verifiedMethod, verr := h.verifyCreateOrRotate(c, userID, req.Verification)
		if verr != nil {
			respondVerificationError(c, verr)
			return
		}
		annotateKeyShowVerification(c, verifiedMethod)
	}

	key, err := h.apiKeyService.UpdateTeamAPIKey(c.Request.Context(), teamID, keyID, userID, svcReq)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.apiKeyService.AnnotateKeyRotation(key)

	if req.RegenerateKey {
		middleware2.SetAuditAction(c, service.AuditActionAPIKeyRotate)
		middleware2.SetAuditExtra(c, map[string]any{
			"batch":          false,
			"rotate":         true,
			"team_id":        teamID,
			"api_key_id":     key.ID,
			"api_key_prefix": key.DisplayPrefix(),
		})
		response.Success(c, dto.APIKeySecretFromService(key))
		return
	}
	out := dto.APIKeyFromService(key)
	if h.secretService != nil && key.UserID == userID {
		(&APIKeyHandler{secretService: h.secretService}).annotateSealedSecretPresence(c.Request.Context(), userID, key.ID, out)
	}
	response.Success(c, out)
}

// Delete handles deleting a team API key.
// DELETE /api/v1/teams/:id/api-keys/:key_id
func (h *TeamAPIKeyHandler) Delete(c *gin.Context) {
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	keyID, ok := parseTeamPathID(c, "key_id")
	if !ok {
		return
	}

	if err := h.apiKeyService.DeleteTeamAPIKey(c.Request.Context(), teamID, keyID, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "API key deleted successfully"})
}
