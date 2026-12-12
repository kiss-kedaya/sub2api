//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubDomesticBatchGroupRepo struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (r *stubDomesticBatchGroupRepo) GetByIDLite(_ context.Context, id int64) (*service.Group, error) {
	grp, ok := r.groups[id]
	if !ok {
		return nil, service.ErrGroupNotFound
	}
	cp := *grp
	return &cp, nil
}

type stubDomesticBatchAccountRepo struct {
	service.AccountRepository
	byGroup map[int64][]service.Account
}

func (r *stubDomesticBatchAccountRepo) ListByGroup(_ context.Context, groupID int64) ([]service.Account, error) {
	return r.byGroup[groupID], nil
}

func (r *stubDomesticBatchAccountRepo) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]service.Account, error) {
	return r.byGroup[groupID], nil
}

func TestChannelDomesticPricingBatch_AdminAndSubsiteIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subA := int64(101)
	subB := int64(202)
	groupRepo := &stubDomesticBatchGroupRepo{
		groups: map[int64]*service.Group{
			1: {ID: 1, Name: "main-ds", Platform: service.PlatformDeepseek},
			2: {ID: 2, Name: "main-openai", Platform: service.PlatformOpenAI},
			3: {ID: 3, Name: "subA-ds", Platform: service.PlatformDeepseek, SubsiteID: &subA},
			4: {ID: 4, Name: "subB-zhipu", Platform: service.PlatformZhipu, SubsiteID: &subB},
		},
	}
	accountRepo := &stubDomesticBatchAccountRepo{
		byGroup: map[int64][]service.Account{
			1: {
				{
					ID:       10,
					Platform: service.PlatformDeepseek,
					Status:   service.StatusActive,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"deepseek-chat":     "deepseek-chat",
							"deepseek-reasoner": "deepseek-reasoner",
						},
					},
				},
			},
			2: {
				{
					ID:       11,
					Platform: service.PlatformOpenAI,
					Status:   service.StatusActive,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"qwen3-max":     "qwen3-max",
							"deepseek-chat": "deepseek-chat", // duplicate across groups
						},
					},
				},
			},
			3: {
				{
					ID:        12,
					Platform:  service.PlatformDeepseek,
					Status:    service.StatusActive,
					SubsiteID: &subA,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"deepseek-chat": "deepseek-chat",
						},
					},
				},
			},
		},
	}

	chSvc := service.NewChannelService(newStubAdminDupChannelRepo(), groupRepo, nil, nil, nil)
	chSvc.SetAccountRepository(accountRepo)
	h := NewChannelHandler(chSvc, nil, nil)

	t.Run("admin_batches_deduped_domestic_models_and_skips_audit", func(t *testing.T) {
		var auditSkipped bool
		r := gin.New()
		r.POST("/api/v1/admin/channels/domestic-pricing-batch", func(c *gin.Context) {
			h.DomesticPricingBatch(c)
			auditSkipped = middleware.IsAuditSkipped(c)
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/domestic-pricing-batch",
			bytes.NewBufferString(`{"group_ids":[1,2,1],"cny_exchange_rate":7.2}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.True(t, auditSkipped, "read-only domestic-pricing-batch must call middleware.SkipAudit")

		var envelope struct {
			Code int                          `json:"code"`
			Data domesticPricingBatchResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		require.Equal(t, 0, envelope.Code)
		require.InDelta(t, 7.2, envelope.Data.ExchangeRate, 1e-9)
		require.Equal(t, 4, envelope.Data.MatchedCount)
		require.Len(t, envelope.Data.Entries, 4)
		require.NotEmpty(t, envelope.Data.UnmatchedModels)

		byPlatformModel := make(map[string]domesticPricingBatchEntryResponse, len(envelope.Data.Entries))
		for _, entry := range envelope.Data.Entries {
			require.Equal(t, service.PricingCurrencyCNY, entry.PricingCurrency)
			require.NotNil(t, entry.CNYExchangeRate)
			require.InDelta(t, 7.2, *entry.CNYExchangeRate, 1e-9)
			require.Equal(t, []string{entry.SourceModel}, entry.Models)
			byPlatformModel[entry.Platform+":"+entry.SourceModel] = entry
		}
		dsChat := byPlatformModel[service.PlatformDeepseek+":deepseek-chat"]
		require.Equal(t, "deepseek", dsChat.MatchedProvider)
		require.Equal(t, service.PlatformDeepseek, dsChat.Platform)
		require.NotNil(t, dsChat.InputPrice)
		require.InDelta(t, 2.0e-6, *dsChat.InputPrice, 1e-12)
		require.NotNil(t, dsChat.TimePricing)

		openaiDSChat := byPlatformModel[service.PlatformOpenAI+":deepseek-chat"]
		require.Equal(t, "deepseek", openaiDSChat.MatchedProvider)
		require.Equal(t, service.PlatformOpenAI, openaiDSChat.Platform)

		qwen := byPlatformModel[service.PlatformOpenAI+":qwen3-max"]
		require.Equal(t, "qwen", qwen.MatchedProvider)
		require.Equal(t, service.PlatformOpenAI, qwen.Platform)
	})

	t.Run("default_exchange_rate_and_invalid_rate_guard", func(t *testing.T) {
		r := gin.New()
		r.POST("/api/v1/admin/channels/domestic-pricing-batch", h.DomesticPricingBatch)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/domestic-pricing-batch",
			bytes.NewBufferString(`{"group_ids":[1]}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)

		var envelope struct {
			Data domesticPricingBatchResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		require.InDelta(t, service.DefaultDomesticCNYExchangeRate, envelope.Data.ExchangeRate, 1e-9)
		for _, entry := range envelope.Data.Entries {
			if entry.PricingCurrency == service.PricingCurrencyCNY {
				require.Nil(t, entry.CNYExchangeRate, "omitted request rate must leave CNY entry rate nil to inherit channel rate")
			}
		}

		badReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/channels/domestic-pricing-batch",
			bytes.NewBufferString(`{"group_ids":[1],"cny_exchange_rate":-1}`))
		badReq.Header.Set("Content-Type", "application/json")
		badRec := httptest.NewRecorder()
		r.ServeHTTP(badRec, badReq)
		require.Equal(t, http.StatusBadRequest, badRec.Code)
	})

	t.Run("subsite_rejects_foreign_or_main_groups_and_accepts_owned", func(t *testing.T) {
		r := gin.New()
		r.POST("/subsite/batch", func(c *gin.Context) {
			RespondChannelDomesticPricingBatch(c, chSvc, &subA)
		})

		// Foreign subsite group (4 belongs to subB) must be rejected.
		reqForeign := httptest.NewRequest(http.MethodPost, "/subsite/batch",
			bytes.NewBufferString(`{"group_ids":[3,4]}`))
		reqForeign.Header.Set("Content-Type", "application/json")
		recForeign := httptest.NewRecorder()
		r.ServeHTTP(recForeign, reqForeign)
		require.Equal(t, http.StatusForbidden, recForeign.Code, recForeign.Body.String())

		// Main-site group (1) must also be rejected.
		reqMain := httptest.NewRequest(http.MethodPost, "/subsite/batch",
			bytes.NewBufferString(`{"group_ids":[1]}`))
		reqMain.Header.Set("Content-Type", "application/json")
		recMain := httptest.NewRecorder()
		r.ServeHTTP(recMain, reqMain)
		require.Equal(t, http.StatusForbidden, recMain.Code, recMain.Body.String())

		// Owned group (3) succeeds.
		reqOwned := httptest.NewRequest(http.MethodPost, "/subsite/batch",
			bytes.NewBufferString(`{"group_ids":[3]}`))
		reqOwned.Header.Set("Content-Type", "application/json")
		recOwned := httptest.NewRecorder()
		r.ServeHTTP(recOwned, reqOwned)
		require.Equal(t, http.StatusOK, recOwned.Code, recOwned.Body.String())

		var envelope struct {
			Data domesticPricingBatchResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recOwned.Body.Bytes(), &envelope))
		require.Equal(t, 1, envelope.Data.MatchedCount)
		require.Equal(t, "deepseek-chat", envelope.Data.Entries[0].SourceModel)
	})
}
