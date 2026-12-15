package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayModels_CNAndUnknownPlatformsDoNotFallbackToClaudeWhenEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)

	platforms := []string{
		service.PlatformKimi,
		service.PlatformDeepseek,
		service.PlatformZhipu,
		service.PlatformMiniMax,
		"unknown-custom-platform",
	}

	for _, platform := range platforms {
		t.Run(platform+"/empty_accounts", func(t *testing.T) {
			groupID := int64(7001)
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
				byGroup: map[int64][]service.Account{},
			})

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
				GroupID: &groupID,
				Group:   &service.Group{ID: groupID, Platform: platform},
			})

			h.Models(c)

			require.Equal(t, http.StatusOK, rec.Code)
			var got gatewayModelsResponseForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, "list", got.Object)
			require.Empty(t, got.Data, "empty %s group must not leak Claude default models", platform)
		})

		t.Run(platform+"/allowlist_empty_accounts", func(t *testing.T) {
			groupID := int64(7002)
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
				byGroup: map[int64][]service.Account{},
			})

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
				GroupID: &groupID,
				Group: &service.Group{
					ID:       groupID,
					Platform: platform,
					ModelAllowlist: service.GroupModelAllowlist{
						Enabled: true,
						Models:  []string{"*"},
					},
				},
			})

			h.Models(c)

			require.Equal(t, http.StatusOK, rec.Code)
			var got gatewayModelsResponseForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Empty(t, got.Data, "allowlisted empty %s group must not leak Claude default models", platform)
		})
	}
}

func TestGatewayModels_SmartRoutingWithEmptyKimiGroupDoesNotPolluteWithClaude(t *testing.T) {
	gin.SetMode(gin.TestMode)

	kimiGroupID := int64(7101)
	deepseekGroupID := int64(7102)
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			deepseekGroupID: {
				{
					ID:       1,
					Platform: service.PlatformDeepseek,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"deepseek-flash": "deepseek-flash",
						},
					},
				},
			},
		},
	})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		GroupID:       &kimiGroupID,
		RouteGroupIDs: []int64{kimiGroupID, deepseekGroupID},
		Group:         &service.Group{ID: kimiGroupID, Platform: service.PlatformKimi, Status: service.StatusActive},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"deepseek-flash"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_AntigravityAndClineUseOwnDefaultsNotClaudeOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("antigravity includes gemini models when empty", func(t *testing.T) {
		groupID := int64(7201)
		h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{}})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			GroupID: &groupID,
			Group:   &service.Group{ID: groupID, Platform: service.PlatformAntigravity},
		})
		h.Models(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var got gatewayModelsResponseForTest
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Contains(t, modelIDsForTest(got.Data), "gemini-2.5-flash")
	})

	t.Run("cline returns cline default model", func(t *testing.T) {
		groupID := int64(7202)
		h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{}})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			GroupID: &groupID,
			Group:   &service.Group{ID: groupID, Platform: service.PlatformCline},
		})
		h.Models(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var got gatewayModelsResponseForTest
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Equal(t, []string{service.DefaultClineTestModel}, modelIDsForTest(got.Data))
	})
}

func TestDefaultModelIDsForPlatform_CNAndUnknownReturnNil(t *testing.T) {
	for _, platform := range []string{
		service.PlatformKimi,
		service.PlatformDeepseek,
		service.PlatformZhipu,
		service.PlatformMiniMax,
		"",
		"nonexistent",
	} {
		require.Nil(t, defaultModelIDsForPlatform(platform), "platform=%q must not return Claude defaults", platform)
	}
	require.Nil(t, defaultCodexModelIDsForPlatform(service.PlatformKimi))
	require.Nil(t, defaultCodexModelIDsForPlatform(service.PlatformZhipu))
}
