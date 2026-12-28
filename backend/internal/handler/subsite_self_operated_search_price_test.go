//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type subsiteSearchPriceGroupResp struct {
	Data struct {
		ID               int64    `json:"id"`
		SearchPricePer1k *float64 `json:"search_price_per_1k"`
	} `json:"data"`
}

type subsiteSearchPriceGroupListResp struct {
	Data struct {
		Items []struct {
			ID               int64    `json:"id"`
			SearchPricePer1k *float64 `json:"search_price_per_1k"`
		} `json:"items"`
	} `json:"data"`
}

func TestSubsiteHandlerM2_SelfOperatedGroupSearchPricePer1k(t *testing.T) {
	h, subsite, _, grpRepo, _, _, _ := newM2TestHandlerEnv(t)
	grpRepo.nextID = 300

	// 1. Create with omitted search_price_per_1k -> nil.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":     "SearchDefault",
		"platform": service.PlatformOpenAI,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var defaultResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &defaultResp))
	require.NotZero(t, defaultResp.Data.ID)
	require.Nil(t, defaultResp.Data.SearchPricePer1k)
	require.Nil(t, grpRepo.groups[defaultResp.Data.ID].SearchPricePer1k)

	// 2. Create with positive search_price_per_1k -> persisted and returned on Create/Get/List.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":                "SearchPositive",
		"platform":            service.PlatformGrok,
		"search_price_per_1k": 8.5,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var posResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &posResp))
	posID := posResp.Data.ID
	posIDStr := strconv.FormatInt(posID, 10)
	require.NotNil(t, posResp.Data.SearchPricePer1k)
	require.InDelta(t, 8.5, *posResp.Data.SearchPricePer1k, 1e-9)

	// GET single returns search_price_per_1k.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups/"+posIDStr, nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.GetSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var getResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &getResp))
	require.NotNil(t, getResp.Data.SearchPricePer1k)
	require.InDelta(t, 8.5, *getResp.Data.SearchPricePer1k, 1e-9)

	// 3. Create with explicit 0 -> preserved as free (non-nil pointer to 0).
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":                "SearchFree",
		"platform":            service.PlatformAnthropic,
		"search_price_per_1k": 0,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var freeResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &freeResp))
	require.NotNil(t, freeResp.Data.SearchPricePer1k)
	require.Equal(t, 0.0, *freeResp.Data.SearchPricePer1k)
	require.NotNil(t, grpRepo.groups[freeResp.Data.ID].SearchPricePer1k)
	require.Equal(t, 0.0, *grpRepo.groups[freeResp.Data.ID].SearchPricePer1k)

	// LIST returns search_price_per_1k for all owned groups.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups?page=1&page_size=20", nil, subsite, 101)
	h.ListSelfOperatedGroups(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listResp subsiteSearchPriceGroupListResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	byID := make(map[int64]*float64, len(listResp.Data.Items))
	for _, item := range listResp.Data.Items {
		byID[item.ID] = item.SearchPricePer1k
	}
	require.NotNil(t, byID[posID])
	require.InDelta(t, 8.5, *byID[posID], 1e-9)
	require.NotNil(t, byID[freeResp.Data.ID])
	require.Equal(t, 0.0, *byID[freeResp.Data.ID])
	require.Nil(t, byID[defaultResp.Data.ID])

	// 4. Create with negative value clears to nil (matches main-site normalizePrice semantics).
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":                "SearchNegativeClears",
		"platform":            service.PlatformOpenAI,
		"search_price_per_1k": -1,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var negResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &negResp))
	require.Nil(t, negResp.Data.SearchPricePer1k)

	// 5. Partial PUT omitting search_price_per_1k preserves existing value.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"description": "updated without touching search price",
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, grpRepo.groups[posID].SearchPricePer1k)
	require.InDelta(t, 8.5, *grpRepo.groups[posID].SearchPricePer1k, 1e-9)

	// 6. PUT with explicit 0 switches positive -> explicit free (non-nil 0).
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"search_price_per_1k": 0,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updZeroResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updZeroResp))
	require.NotNil(t, updZeroResp.Data.SearchPricePer1k)
	require.Equal(t, 0.0, *updZeroResp.Data.SearchPricePer1k)

	// 7. PUT with explicit null clears search_price_per_1k back to nil.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"search_price_per_1k": nil,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updNullResp subsiteSearchPriceGroupResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updNullResp))
	require.Nil(t, updNullResp.Data.SearchPricePer1k)
	require.Nil(t, grpRepo.groups[posID].SearchPricePer1k)

	// 8. PUT with positive value then negative value clears back to nil.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"search_price_per_1k": 12.25,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, grpRepo.groups[posID].SearchPricePer1k)
	require.InDelta(t, 12.25, *grpRepo.groups[posID].SearchPricePer1k, 1e-9)

	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"search_price_per_1k": -5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Nil(t, grpRepo.groups[posID].SearchPricePer1k)

	// 9. Reject out-of-range (> 999999) and invalid non-numeric JSON values.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":                "SearchTooBig",
		"platform":            service.PlatformOpenAI,
		"search_price_per_1k": 1000000,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"search_price_per_1k": "NaN",
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+posIDStr, map[string]any{
		"search_price_per_1k": 1000000,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: posIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 10. Strict tenant isolation: cannot update main-site group (ID 1) or another subsite's group (ID 201).
	for _, forbiddenID := range []int64{1, 201} {
		idStr := strconv.FormatInt(forbiddenID, 10)
		c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+idStr, map[string]any{
			"search_price_per_1k": 9.9,
		}, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: idStr}}
		h.UpdateSelfOperatedGroup(c)
		require.NotEqual(t, http.StatusOK, w.Code, "group %d must be rejected by tenant isolation", forbiddenID)
		require.Nil(t, grpRepo.groups[forbiddenID].SearchPricePer1k, "group %d must not be mutated", forbiddenID)
	}
}
