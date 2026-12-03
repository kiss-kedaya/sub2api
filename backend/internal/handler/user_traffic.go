// Adapted from ranxi2001/sub2api @ 9620d315, licensed under LGPL-3.0-or-later.
package handler

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/trafficquery"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *UsageHandler) TrafficKeys(c *gin.Context) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	userID, query, ok := trafficquery.ParseKeys(c, subject.UserID, false)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	var (
		options []service.TrafficKeyOption
		err     error
	)
	if isPersonalAPIKeyAuth(c) {
		options, err = h.usageService.TrafficKeyOptionsForScope(ctx, userID, query, true)
	} else {
		options, err = h.usageService.TrafficKeyOptions(ctx, userID, query)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, options)
}

func (h *UsageHandler) Traffic(c *gin.Context) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	// Observer mode has a separate authorization model. Traffic v1 is personal
	// usage only and must never expose another user's records to an observer.
	f, ok := trafficquery.Parse(c, subject.UserID, false)
	if !ok {
		return
	}
	if isPersonalAPIKeyAuth(c) {
		f.PersonalOnly = true
		if f.APIKeyID > 0 && h.apiKeyService != nil {
			apiKey, err := h.apiKeyService.GetByID(c.Request.Context(), f.APIKeyID)
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			if apiKey.UserID != subject.UserID || apiKey.TeamID != nil {
				response.ErrorFrom(c, infraerrors.Forbidden(
					"PERSONAL_API_KEY_FORBIDDEN",
					"Personal API key cannot access team API key traffic",
				))
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	report, err := h.usageService.Traffic(ctx, f)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, report)
}
