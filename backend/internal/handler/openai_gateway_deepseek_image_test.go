//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStripDeepSeekUnsupportedImagesPreservesNonDeepSeekAggregatorModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	chatBody := []byte(`{"model":"minimax-m4","messages":[{"role":"user","content":[{"type":"text","text":"Read digits"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AQID"}}]}]}`)
	responsesBody := []byte(`{"model":"minimax-m4","input":[{"role":"user","content":[{"type":"input_text","text":"Read digits"},{"type":"input_image","image_url":"data:image/png;base64,AQID"}]}]}`)

	compositeKey := &service.APIKey{
		Group: &service.Group{
			ID:       294,
			Platform: service.PlatformComposite,
		},
	}

	makeCtx := func(targetPlatform, upstreamModel string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		ctx := service.WithCompositeRouteDecision(req.Context(), service.CompositeRouteDecision{
			Matched:        true,
			Source:         service.CompositeRouteSourceAccount,
			GroupID:        294,
			TargetPlatform: targetPlatform,
			UpstreamModel:  upstreamModel,
		})
		c.Request = req.WithContext(ctx)
		return c
	}

	t.Run("preserves minimax-m4 images on chat_completions and responses", func(t *testing.T) {
		c := makeCtx(service.PlatformDeepseek, "minimax-m4")

		gotChat, removedChat := stripDeepSeekUnsupportedImages(c, compositeKey, "minimax-m4", chatBody, "chat_completions")
		require.Zero(t, removedChat)
		require.Equal(t, string(chatBody), string(gotChat))

		gotResp, removedResp := stripDeepSeekUnsupportedImages(c, compositeKey, "minimax-m4", responsesBody, "responses")
		require.Zero(t, removedResp)
		require.Equal(t, string(responsesBody), string(gotResp))
	})

	t.Run("preserves custom alias mapped to non-DeepSeek upstream model", func(t *testing.T) {
		c := makeCtx(service.PlatformDeepseek, "minimax-m4")

		got, removed := stripDeepSeekUnsupportedImages(c, compositeKey, "custom-fast-alias", chatBody, "chat_completions")
		require.Zero(t, removed)
		require.Equal(t, string(chatBody), string(got))
	})

	t.Run("preserves qwen4-max and kimi-k3.1-pro images", func(t *testing.T) {
		for _, model := range []string{"qwen4-max", "kimi-k3.1-pro", "glm-5.3"} {
			c := makeCtx(service.PlatformDeepseek, model)
			got, removed := stripDeepSeekUnsupportedImages(c, compositeKey, model, chatBody, "chat_completions")
			require.Zero(t, removed, model)
			require.Equal(t, string(chatBody), string(got), model)
		}
	})

	t.Run("still strips text-only deepseek-v4-pro images", func(t *testing.T) {
		c := makeCtx(service.PlatformDeepseek, "deepseek-v4-pro")
		proBody := []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":[{"type":"text","text":"Read digits"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AQID"}}]}]}`)

		got, removed := stripDeepSeekUnsupportedImages(c, compositeKey, "deepseek-v4-pro", proBody, "chat_completions")
		require.Equal(t, 1, removed)
		require.NotContains(t, string(got), "data:image/png")
	})
}
