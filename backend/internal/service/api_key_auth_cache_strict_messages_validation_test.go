package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyAuthSnapshotStrictMessagesValidationRoundTripAndLegacyDefault(t *testing.T) {
	for _, test := range []struct {
		name    string
		enabled bool
		legacy  bool
		want    bool
	}{
		{name: "enabled", enabled: true, want: true},
		{name: "explicit false"},
		{name: "older snapshot is off", enabled: true, legacy: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			groupID := int64(42)
			apiKey := &APIKey{
				ID: 29, UserID: 31, GroupID: &groupID, Key: "sk-strict-fix", Status: StatusActive,
				User: &User{ID: 31, Status: StatusActive},
				Group: &Group{ID: groupID, Name: "minimax-strict", Platform: PlatformMiniMax,
					Status: StatusActive, Hydrated: true, StrictMessagesValidation: test.enabled},
			}
			svc := &APIKeyService{}
			payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(t.Context(), apiKey)})
			require.NoError(t, err)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(payload, &raw))
			snapshot, ok := raw["snapshot"].(map[string]any)
			require.True(t, ok)
			group, ok := snapshot["group"].(map[string]any)
			require.True(t, ok)
			require.Contains(t, group, "strict_messages_validation")
			if test.legacy {
				delete(group, "strict_messages_validation")
			}
			payload, err = json.Marshal(raw)
			require.NoError(t, err)
			var decoded APIKeyAuthCacheEntry
			require.NoError(t, json.Unmarshal(payload, &decoded))
			materialized, used, err := svc.applyAuthCacheEntry(apiKey.Key, &decoded)
			require.NoError(t, err)
			require.True(t, used)
			require.NotNil(t, materialized.Group)
			require.True(t, materialized.Group.Hydrated)
			require.Equal(t, test.want, materialized.Group.StrictMessagesValidation)
		})
	}
}

func TestContextShouldStrictMessagesValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.False(t, ContextShouldStrictMessagesValidation(nil))

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	require.False(t, ContextShouldStrictMessagesValidation(c))

	c.Set("api_key", &APIKey{Group: &Group{ID: 1, StrictMessagesValidation: true}})
	require.True(t, ContextShouldStrictMessagesValidation(c))

	// Selected ctxkey.Group overrides primary api_key.Group.
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, &Group{ID: 2, StrictMessagesValidation: false}))
	require.False(t, ContextShouldStrictMessagesValidation(c))

	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, &Group{ID: 3, StrictMessagesValidation: true}))
	require.True(t, ContextShouldStrictMessagesValidation(c))
}
