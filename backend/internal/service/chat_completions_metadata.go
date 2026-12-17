package service

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// withChatCompletionsMetadataUserID forwards an explicit metadata.user_id from
// the incoming Chat Completions payload into the translated Anthropic body
// when not already populated.
func withChatCompletionsMetadataUserID(chatBody, anthropicBody []byte) []byte {
	if gjson.GetBytes(anthropicBody, "metadata.user_id").Exists() {
		return anthropicBody
	}
	userID := gjson.GetBytes(chatBody, "metadata.user_id")
	if userID.Type != gjson.String || strings.TrimSpace(userID.Str) == "" {
		return anthropicBody
	}
	out, err := sjson.SetBytes(anthropicBody, "metadata.user_id", userID.Str)
	if err != nil {
		return anthropicBody
	}
	return out
}

// Preserve client-supplied Anthropic identifiers. The upstream request builder
// syncs an existing X-Claude-Code-Session-Id from metadata.user_id.
func withClaudeChatSessionFallback(c *gin.Context, body []byte) []byte {
	if c == nil {
		return body
	}
	session := explicitOpenAIHeaderSessionID(c)
	if session == "" || c.GetHeader("X-Claude-Code-Session-Id") != "" {
		return body
	}
	keyID := getAPIKeyIDFromContext(c)
	if keyID <= 0 || gjson.GetBytes(body, "metadata.user_id").Exists() {
		return body
	}

	// Keep the device stable per API key and scope each conversation to that key.
	scope := fmt.Sprintf("claude-chat:%d", keyID)
	deviceID := fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))
	sessionID := generateSessionUUID(scope + ":" + session)
	userID := FormatMetadataUserID(deviceID, "", sessionID, NewMetadataFormatMinVersion)
	out, err := sjson.SetBytes(body, "metadata.user_id", userID)
	if err != nil {
		return body
	}
	return out
}
