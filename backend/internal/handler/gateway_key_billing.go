package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const keyBillingInfoSchemaVersion = 1

type keyBillingInfoResponse struct {
	Object                  string                                 `json:"object"`
	SchemaVersion           int                                    `json:"schema_version"`
	BillingScope            string                                 `json:"billing_scope"`
	GroupRateMultiplier     float64                                `json:"group_rate_multiplier"`
	UserRateMultiplier      *float64                               `json:"user_rate_multiplier,omitempty"`
	ResolvedRateMultiplier  float64                                `json:"resolved_rate_multiplier"`
	PeakRateEnabled         bool                                   `json:"peak_rate_enabled"`
	PeakStart               *string                                `json:"peak_start,omitempty"`
	PeakEnd                 *string                                `json:"peak_end,omitempty"`
	PeakRateMultiplier      *float64                               `json:"peak_rate_multiplier,omitempty"`
	AppliedPeakMultiplier   *float64                               `json:"applied_peak_multiplier,omitempty"`
	EffectiveRateMultiplier float64                                `json:"effective_rate_multiplier"`
	Timezone                *string                                `json:"timezone,omitempty"`
	ModelTimePricing        map[string]*service.ChannelTimePricing `json:"model_time_pricing,omitempty"`
	UnscheduledModels       []string                               `json:"unscheduled_time_pricing_models,omitempty"`
	ObservedAt              time.Time                              `json:"observed_at"`
}

// KeyBillingInfo returns the token billing multiplier effective for the authenticated API key.
// GET /v1/sub2api/billing
func (h *GatewayHandler) KeyBillingInfo(c *gin.Context) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if h.cfg != nil && h.cfg.RunMode == config.RunModeSimple {
		h.errorResponse(c, http.StatusNotFound, "not_found_error", "Billing information is not supported in simple mode")
		return
	}
	if apiKey.GroupID == nil {
		h.errorResponse(c, http.StatusForbidden, "permission_error", "API key is not assigned to a group")
		return
	}
	if apiKey.Group == nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Billing information is unavailable")
		return
	}
	if !apiKey.Group.IsActiveForSubsiteID(apiKey.EffectiveSubsiteID()) && (apiKey.Group.Status != "" || apiKey.Group.SubsiteOnly) {
		h.errorResponse(c, http.StatusForbidden, "permission_error", "API Key 所属分组已停用")
		return
	}

	resolvedRate, ok := h.resolveKeyBillingRate(c, apiKey)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Billing information is unavailable")
		return
	}

	baseGroupRate := apiKey.Group.RateMultiplier
	if h.apiKeyService != nil && h.apiKeyService.SubsiteService() != nil {
		var userSubsiteID *int64
		if apiKey.User != nil {
			userSubsiteID = apiKey.User.SubsiteID
		}
		if userSubsiteID != nil || apiKey.User == nil {
			proj := h.apiKeyService.SubsiteService().ProjectSubsiteGroupForUser(
				c.Request.Context(),
				apiKey.UserID,
				userSubsiteID,
				*apiKey.GroupID,
				apiKey.Group.Name,
				apiKey.Group.Description,
				apiKey.Group.RateMultiplier,
			)
			if proj.Applied {
				baseGroupRate = proj.L1Rate
				resolvedRate = proj.EffectiveRate
			}
		}
	}

	resp := buildKeyBillingInfoWithBaseRate(apiKey, baseGroupRate, resolvedRate, timezone.Now())
	if (c.Query("include_time_pricing") == "1" || strings.EqualFold(c.Query("include_time_pricing"), "true")) &&
		h.gatewayService != nil && h.gatewayService.ChannelService() != nil && apiKey.GroupID != nil {
		requestedPlatform := strings.ToLower(strings.TrimSpace(c.Query("platform")))
		lookupPlatform := apiKey.Group.Platform
		if strings.EqualFold(apiKey.Group.Platform, service.PlatformComposite) && requestedPlatform != "" {
			lookupPlatform = requestedPlatform
		} else if requestedPlatform != "" && !strings.EqualFold(requestedPlatform, apiKey.Group.Platform) {
			lookupPlatform = ""
		}
		if lookupPlatform != "" {
			modelTP, unscheduled := h.gatewayService.ChannelService().GetGroupModelTimePricingWithExemptions(
				c.Request.Context(),
				*apiKey.GroupID,
				lookupPlatform,
			)
			if len(modelTP) > 0 {
				resp.ModelTimePricing = modelTP
				if len(unscheduled) > 0 {
					resp.UnscheduledModels = unscheduled
				}
			}
		}
	}
	resp.Object = keySelfServiceObjectName(c, "account.key_billing", "sub2api.key_billing")
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, resp)
}

func (h *GatewayHandler) resolveKeyBillingRate(c *gin.Context, apiKey *service.APIKey) (float64, bool) {
	groupRate := apiKey.Group.RateMultiplier
	switch apiKey.Group.Platform {
	case service.PlatformOpenAI, service.PlatformGrok:
		if h.openAIGatewayService == nil {
			return 0, false
		}
		return h.openAIGatewayService.ResolveUserGroupRateMultiplier(c.Request.Context(), apiKey.UserID, *apiKey.GroupID, groupRate), true
	default:
		if h.gatewayService == nil {
			return 0, false
		}
		return h.gatewayService.ResolveUserGroupRateMultiplier(c.Request.Context(), apiKey.UserID, *apiKey.GroupID, groupRate), true
	}
}

func buildKeyBillingInfo(apiKey *service.APIKey, resolvedRate float64, now time.Time) keyBillingInfoResponse {
	return buildKeyBillingInfoWithBaseRate(apiKey, apiKey.Group.RateMultiplier, resolvedRate, now)
}

func buildKeyBillingInfoWithBaseRate(apiKey *service.APIKey, groupRate, resolvedRate float64, now time.Time) keyBillingInfoResponse {
	var userRate *float64
	if resolvedRate != groupRate {
		userRate = &resolvedRate
	}
	appliedPeak := apiKey.Group.PeakMultiplierAt(now)

	response := keyBillingInfoResponse{
		Object:                  "sub2api.key_billing",
		SchemaVersion:           keyBillingInfoSchemaVersion,
		BillingScope:            "token",
		GroupRateMultiplier:     groupRate,
		UserRateMultiplier:      userRate,
		ResolvedRateMultiplier:  resolvedRate,
		PeakRateEnabled:         apiKey.Group.PeakRateEnabled,
		EffectiveRateMultiplier: resolvedRate * appliedPeak,
		ObservedAt:              now.UTC(),
	}
	if apiKey.Group.PeakRateEnabled {
		response.PeakStart = &apiKey.Group.PeakStart
		response.PeakEnd = &apiKey.Group.PeakEnd
		response.PeakRateMultiplier = &apiKey.Group.PeakRateMultiplier
		response.AppliedPeakMultiplier = &appliedPeak
		tz := timezone.Location().String()
		response.Timezone = &tz
	}
	return response
}
