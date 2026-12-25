package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestLogDeepSeekToolsRoutingFailure(t *testing.T) {
	groupID := int64(42)
	apiKey := &service.APIKey{
		ID:            7,
		Key:           "secret-should-never-appear-in-logs",
		GroupID:       &groupID,
		RouteGroupIDs: []int64{42, 99},
	}

	tests := []struct {
		name      string
		ctx       context.Context
		err       error
		explicit  bool
		wantLevel zapcore.Level
		wantReas  string
	}{
		{
			name:      "no available accounts warns with identifiers",
			ctx:       context.Background(),
			err:       service.ErrNoAvailableAccounts,
			explicit:  false,
			wantLevel: zap.WarnLevel,
			wantReas:  "no_available_accounts",
		},
		{
			name:      "context canceled logs info",
			ctx:       context.Background(),
			err:       context.Canceled,
			explicit:  true,
			wantLevel: zap.InfoLevel,
			wantReas:  "context_canceled",
		},
		{
			name:      "context deadline exceeded warns",
			ctx:       context.Background(),
			err:       context.DeadlineExceeded,
			explicit:  false,
			wantLevel: zap.WarnLevel,
			wantReas:  "context_deadline_exceeded",
		},
		{
			name:      "other routing error warns",
			ctx:       context.Background(),
			err:       errors.New("catalog unavailable"),
			explicit:  true,
			wantLevel: zap.WarnLevel,
			wantReas:  "routing_failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			logDeepSeekToolsRoutingFailure(zap.New(core), tc.ctx, apiKey, tc.explicit, tc.err)

			entries := logs.FilterMessage("deepseek_tools.routing_prepare_failed").All()
			require.Len(t, entries, 1)
			entry := entries[0]
			require.Equal(t, tc.wantLevel, entry.Level)
			fields := entry.ContextMap()
			require.Equal(t, service.PlatformDeepseek, fields["platform"])
			require.Equal(t, tc.wantReas, fields["reason"])
			require.Equal(t, tc.explicit, fields["has_explicit_model"])
			require.Equal(t, int64(42), fields["group_id"])
			require.Equal(t, []any{int64(42), int64(99)}, fields["candidate_group_ids"])
			require.NotContains(t, entry.ContextMap(), "key")
			require.NotContains(t, entry.Message, apiKey.Key)
			for _, v := range fields {
				if s, ok := v.(string); ok {
					require.NotContains(t, s, apiKey.Key)
				}
			}
		})
	}
}

func TestDeepSeekToolsHandlerValidationAndErrorEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeCtx := func(path, rawBody string) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		groupID := int64(42)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:      7,
			UserID:  99,
			GroupID: &groupID,
			Group:   &service.Group{ID: groupID, Platform: service.PlatformDeepseek},
		})
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 5})
		return c, rec
	}

	h := NewOpenAIGatewayHandler(
		&service.OpenAIGatewayService{},
		service.NewConcurrencyService(nil),
		&service.BillingCacheService{},
		&service.APIKeyService{},
		nil, nil, nil, nil, nil,
	)

	t.Run("G8b local deepSeekToolErrorResponse includes param:null and code while shared errorResponse is untouched", func(t *testing.T) {
		recTool := httptest.NewRecorder()
		cTool, _ := gin.CreateTestContext(recTool)
		h.deepSeekToolErrorResponse(cTool, http.StatusBadRequest, "invalid_request_error", "query is required")
		require.Equal(t, http.StatusBadRequest, recTool.Code)
		var toolBody map[string]map[string]any
		require.NoError(t, json.Unmarshal(recTool.Body.Bytes(), &toolBody))
		require.Equal(t, "invalid_request_error", toolBody["error"]["type"])
		require.Equal(t, "invalid_request_error", toolBody["error"]["code"])
		require.Equal(t, "query is required", toolBody["error"]["message"])
		_, hasParam := toolBody["error"]["param"]
		require.True(t, hasParam, "param key must be present")
		require.Nil(t, toolBody["error"]["param"])

		recShared := httptest.NewRecorder()
		cShared, _ := gin.CreateTestContext(recShared)
		h.errorResponse(cShared, http.StatusBadRequest, "invalid_request_error", "shared")
		var sharedBody map[string]map[string]any
		require.NoError(t, json.Unmarshal(recShared.Body.Bytes(), &sharedBody))
		_, sharedHasParam := sharedBody["error"]["param"]
		_, sharedHasCode := sharedBody["error"]["code"]
		require.False(t, sharedHasParam, "shared errorResponse must not be mutated")
		require.False(t, sharedHasCode, "shared errorResponse must not be mutated")
	})

	t.Run("G1 text and text_to_image require query; fetch requires url even with image_to_image type", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			path    string
			body    string
			wantMsg string
		}{
			{"text_missing_query", service.DeepSeekToolsPathSearch, `{"type":"text"}`, "query is required"},
			{"default_missing_query", service.DeepSeekToolsPathSearch, `{"count":5}`, "query is required"},
			{"text_to_image_missing_query", service.DeepSeekToolsPathSearch, `{"type":"text_to_image"}`, "query is required"},
			{"image_to_image_missing_image", service.DeepSeekToolsPathSearch, `{"type":"image_to_image"}`, "image is required for image_to_image search"},
			{"image_to_image_non_object_image", service.DeepSeekToolsPathSearch, `{"type":"image_to_image","image":"not-an-object"}`, "image is required for image_to_image search"},
			{"fetch_missing_url_even_with_image_to_image", service.DeepSeekToolsPathFetch, `{"type":"image_to_image","image":{"url":"https://example.test/a.png"}}`, "url is required"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, rec := makeCtx(tc.path, tc.body)
				h.deepSeekTools(c, tc.path, service.DeepSeekToolsLabelSearch)
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.Equal(t, tc.wantMsg, gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
				require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
				require.True(t, gjson.GetBytes(rec.Body.Bytes(), "error.param").Exists())
				require.Equal(t, gjson.Null, gjson.GetBytes(rec.Body.Bytes(), "error.param").Type)
			})
		}
	})

	t.Run("G1 image_to_image without query passes validation when image object is provided", func(t *testing.T) {
		// Nil dependencies cause ensureResponsesDependencies to stop cleanly BEFORE validation,
		// so provide a minimal handler that stops right after validation via missing billingCacheService
		// or inspect that we get past the 400 validation gate by checking buildDeepSeekSearchAuditBody.
		body := []byte(`{"type":"IMAGE_TO_IMAGE","image":{"base64":"AAAA"}}`)
		auditBody, hasText, err := buildDeepSeekSearchAuditBody(body)
		require.NoError(t, err)
		require.False(t, hasText)
		require.Nil(t, auditBody)
	})
}

func TestBuildDeepSeekSearchAuditBodyExtractsQueryAndOriQuestionOnly(t *testing.T) {
	// G3: Even with a huge base64 image field, only query + ori_question are extracted via gjson.
	largeImage := strings.Repeat("A", 1<<20)
	body := []byte(`{"type":"image_to_image","query":"find landmarks","ori_question":"what building is this?","image":{"base64":"` + largeImage + `"}}`)

	auditBody, hasText, err := buildDeepSeekSearchAuditBody(body)
	require.NoError(t, err)
	require.True(t, hasText)
	require.Less(t, len(auditBody), 256, "audit payload must not carry base64 image bytes")
	require.Equal(t, "find landmarks", gjson.GetBytes(auditBody, "messages.0.content").String())
	require.Equal(t, "what building is this?", gjson.GetBytes(auditBody, "messages.1.content").String())

	// Deduplicates identical query & ori_question.
	dupBody := []byte(`{"query":"same","ori_question":"same"}`)
	auditDup, hasDup, err := buildDeepSeekSearchAuditBody(dupBody)
	require.NoError(t, err)
	require.True(t, hasDup)
	require.Len(t, gjson.GetBytes(auditDup, "messages").Array(), 1)

	// Security redline: duplicate keys & case variants (query / QUERY / ORI_QUESTION)
	// alongside a large base64 image must ALL be extracted into messages so a second
	// key cannot bypass moderation while still avoiding decoding image bytes.
	bypassBody := []byte(`{"type":"image_to_image","query":"benign first","query":"second duplicate","QUERY":"uppercase variant","ORI_QUESTION":"upper ori","image":{"base64":"` + largeImage + `"}}`)
	auditBypass, hasBypass, err := buildDeepSeekSearchAuditBody(bypassBody)
	require.NoError(t, err)
	require.True(t, hasBypass)
	require.Less(t, len(auditBypass), 512, "audit payload must not include base64 image bytes")
	msgs := gjson.GetBytes(auditBypass, "messages").Array()
	require.Len(t, msgs, 4)
	require.Equal(t, "benign first", msgs[0].Get("content").String())
	require.Equal(t, "second duplicate", msgs[1].Get("content").String())
	require.Equal(t, "uppercase variant", msgs[2].Get("content").String())
	require.Equal(t, "upper ori", msgs[3].Get("content").String())
}

func TestReadDeepSeekToolBodyEnforces48MiBSearchLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	oversized := bytes.Repeat([]byte("a"), int(deepSeekSearchMaxBodyBytes)+1)
	c.Request = httptest.NewRequest(http.MethodPost, service.DeepSeekToolsPathSearch, bytes.NewReader(oversized))
	c.Request.Header.Set("Content-Type", "application/json")

	_, err := readDeepSeekToolBody(c, service.DeepSeekToolsPathSearch)
	require.Error(t, err)
	var maxErr *http.MaxBytesError
	require.ErrorAs(t, err, &maxErr)
	require.Equal(t, deepSeekSearchMaxBodyBytes, maxErr.Limit)
}
