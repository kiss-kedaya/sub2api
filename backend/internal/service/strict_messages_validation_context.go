package service

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
)

// ContextShouldStrictMessagesValidation reads the effective group's
// strict_messages_validation policy (including rejecting unknown top-level
// fields on POST /v1/messages). Prefers ctxkey.Group set by smart-routing
// selection and falls back to the authenticated api_key's primary group.
func ContextShouldStrictMessagesValidation(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if c.Request != nil {
		if group, ok := c.Request.Context().Value(ctxkey.Group).(*Group); ok && group != nil {
			return group.StrictMessagesValidation
		}
	}
	if value, ok := c.Get("api_key"); ok {
		if key, ok := value.(*APIKey); ok && key != nil && key.Group != nil {
			return key.Group.StrictMessagesValidation
		}
	}
	return false
}
