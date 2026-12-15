package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountHandlerGetAvailableModels_CNPlatformsNeverFallbackToClaude(t *testing.T) {
	for _, platform := range []string{
		service.PlatformKimi,
		service.PlatformDeepseek,
		service.PlatformZhipu,
		service.PlatformMiniMax,
	} {
		t.Run(platform+"/unmapped_returns_empty", func(t *testing.T) {
			svc := &availableModelsAdminService{
				stubAdminService: newStubAdminService(),
				account: service.Account{
					ID:       801,
					Name:     platform + "-empty",
					Platform: platform,
					Type:     service.AccountTypeAPIKey,
					Status:   service.StatusActive,
				},
			}
			router := setupAvailableModelsRouter(svc)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/801/models", nil)
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			var resp struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			require.Empty(t, resp.Data, "unmapped %s account must not return Claude models", platform)
		})

		t.Run(platform+"/unmapped_uses_upstream_metadata_snapshot", func(t *testing.T) {
			svc := &availableModelsAdminService{
				stubAdminService: newStubAdminService(),
				account: service.Account{
					ID:       802,
					Name:     platform + "-meta",
					Platform: platform,
					Type:     service.AccountTypeAPIKey,
					Status:   service.StatusActive,
					Extra: map[string]any{
						service.UpstreamModelMetadataExtraKey: map[string]any{
							"source": "builtin",
							"models": map[string]any{
								"kimi-k2": map[string]any{"id": "kimi-k2", "display_name": "Kimi K2"},
							},
						},
					},
				},
			}
			router := setupAvailableModelsRouter(svc)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/802/models", nil)
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			var resp struct {
				Data []struct {
					ID          string `json:"id"`
					DisplayName string `json:"display_name"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			require.Len(t, resp.Data, 1)
			require.Equal(t, "kimi-k2", resp.Data[0].ID)
			require.Equal(t, "Kimi K2", resp.Data[0].DisplayName)
		})
	}
}
