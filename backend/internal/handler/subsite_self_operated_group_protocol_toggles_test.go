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

type subsiteProtocolToggleGroupResponse struct {
	Data struct {
		ID                             int64 `json:"id"`
		AllowMessagesDispatch          bool  `json:"allow_messages_dispatch"`
		CrossProtocolConversionEnabled bool  `json:"cross_protocol_conversion_enabled"`
	} `json:"data"`
}

func TestSubsiteHandlerM2_SelfOperatedGroupProtocolToggles(t *testing.T) {
	h, subsite, _, grpRepo, _, _, _ := newM2TestHandlerEnv(t)
	grpRepo.nextID = 300 // keep pre-seeded main-site/other-tenant group IDs intact

	// 1. Both toggles default to false when omitted.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":     "ProtocolDefault",
		"platform": service.PlatformOpenAI,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var defaultResp subsiteProtocolToggleGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &defaultResp))
	require.NotZero(t, defaultResp.Data.ID)
	require.False(t, defaultResp.Data.AllowMessagesDispatch)
	require.False(t, defaultResp.Data.CrossProtocolConversionEnabled)
	require.False(t, grpRepo.groups[defaultResp.Data.ID].AllowMessagesDispatch)
	require.False(t, grpRepo.groups[defaultResp.Data.ID].CrossProtocolConversionEnabled)

	// 2. OpenAI self-operated group can persist both toggles and GET returns them.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":                              "ProtocolEnabled",
		"platform":                          service.PlatformOpenAI,
		"cross_protocol_conversion_enabled": true,
		"allow_messages_dispatch":           true,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var enabledResp subsiteProtocolToggleGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &enabledResp))
	require.NotZero(t, enabledResp.Data.ID)
	require.True(t, enabledResp.Data.AllowMessagesDispatch)
	require.True(t, enabledResp.Data.CrossProtocolConversionEnabled)
	enabledID := enabledResp.Data.ID
	enabledIDStr := strconv.FormatInt(enabledID, 10)
	require.True(t, grpRepo.groups[enabledID].AllowMessagesDispatch)
	require.True(t, grpRepo.groups[enabledID].CrossProtocolConversionEnabled)

	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups/"+enabledIDStr, nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: enabledIDStr}}
	h.GetSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var getResp subsiteProtocolToggleGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &getResp))
	require.True(t, getResp.Data.AllowMessagesDispatch)
	require.True(t, getResp.Data.CrossProtocolConversionEnabled)

	// 3. Partial PUT updates only the provided toggle and records it in the audit log.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+enabledIDStr, map[string]any{
		"cross_protocol_conversion_enabled": false,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: enabledIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updatedResp subsiteProtocolToggleGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updatedResp))
	require.False(t, updatedResp.Data.CrossProtocolConversionEnabled)
	require.True(t, updatedResp.Data.AllowMessagesDispatch)
	require.False(t, grpRepo.groups[enabledID].CrossProtocolConversionEnabled)
	require.True(t, grpRepo.groups[enabledID].AllowMessagesDispatch)

	subRepo, ok := h.consoleSvc.SubsiteService().Repository().(*r1r2HandlerSubsiteRepo)
	require.True(t, ok)
	subRepo.mu.Lock()
	auditLogs := append([]service.SubsiteAuditLog(nil), subRepo.auditLogs...)
	subRepo.mu.Unlock()
	foundUpdateAudit := false
	for _, entry := range auditLogs {
		if entry.Action != "subsite.self_operated_group.update" || entry.TargetID != enabledIDStr {
			continue
		}
		foundUpdateAudit = true
		require.Equal(t, false, entry.DetailJSON["cross_protocol_conversion_enabled"])
		require.Equal(t, true, entry.DetailJSON["allow_messages_dispatch"])
	}
	require.True(t, foundUpdateAudit, "self-operated group update audit log must include protocol toggles")

	// 4. Non-OpenAI groups cannot enable allow_messages_dispatch, while cross-protocol remains settable.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":                              "ProtocolCN",
		"platform":                          service.PlatformDeepseek,
		"cross_protocol_conversion_enabled": true,
		"allow_messages_dispatch":           true,
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cnResp subsiteProtocolToggleGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cnResp))
	require.True(t, cnResp.Data.CrossProtocolConversionEnabled)
	require.False(t, cnResp.Data.AllowMessagesDispatch)

	// Changing an OpenAI group to another platform clears allow_messages_dispatch.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+enabledIDStr, map[string]any{
		"platform":                          service.PlatformAnthropic,
		"allow_messages_dispatch":           true,
		"cross_protocol_conversion_enabled": true,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: enabledIDStr}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, service.PlatformAnthropic, grpRepo.groups[enabledID].Platform)
	require.True(t, grpRepo.groups[enabledID].CrossProtocolConversionEnabled)
	require.False(t, grpRepo.groups[enabledID].AllowMessagesDispatch)

	// 5. Cross-tenant updates on main-site groups remain rejected.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/1", map[string]any{
		"cross_protocol_conversion_enabled": true,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	h.UpdateSelfOperatedGroup(c)
	require.NotEqual(t, http.StatusOK, w.Code)
	require.False(t, grpRepo.groups[1].CrossProtocolConversionEnabled)
}
