//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type waveAEmailCache struct {
	email.EmailCache
}

func (c *waveAEmailCache) IsPasswordResetEmailInCooldown(_ context.Context, _ string) bool {
	return false
}
func (c *waveAEmailCache) SetPasswordResetEmailCooldown(_ context.Context, _ string, _ time.Duration) error {
	return nil
}
func (c *waveAEmailCache) SetPasswordResetToken(_ context.Context, _ string, _ *email.PasswordResetTokenData, _ time.Duration) error {
	return nil
}
func (c *waveAEmailCache) GetPasswordResetToken(_ context.Context, _ string) (*email.PasswordResetTokenData, error) {
	return nil, nil
}
func (c *waveAEmailCache) DeletePasswordResetToken(_ context.Context, _ string) error {
	return nil
}

type waveAQualityRepoStub struct {
	service.GroupQualityCheckRepository
	events []*service.GroupQualityEvent
}

func (r *waveAQualityRepoStub) GetSettings(_ context.Context, groupID int64) (*service.GroupQualityCheckSettings, error) {
	return &service.GroupQualityCheckSettings{GroupID: groupID, Enabled: true}, nil
}

func (r *waveAQualityRepoStub) ListGroupEvents(_ context.Context, _ int64, _ int) ([]*service.GroupQualityEvent, error) {
	out := make([]*service.GroupQualityEvent, 0, len(r.events))
	for _, ev := range r.events {
		if ev == nil {
			continue
		}
		cp := *ev
		out = append(out, &cp)
	}
	return out, nil
}

func TestSubsiteWaveA_Handler_ModelMappingAndBatchUpdateAllowlist(t *testing.T) {
	h, subsite, accRepo, _, _, _, _ := newM2TestHandlerEnv(t)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	// 1. Create self-operated account with model_mapping -> persisted into credentials.model_mapping
	c, w := makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts", map[string]any{
		"name":     "Mapped OAI",
		"platform": service.PlatformOpenAI,
		"type":     service.AccountTypeAPIKey,
		"credentials": map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://api.openai.example",
		},
		"model_mapping": map[string]string{
			"gpt-4o": "gpt-4o",
		},
	}, subsite, subsite.OwnerUserID)
	h.CreateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var createResp struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &createResp))
	require.Greater(t, createResp.Data.ID, int64(0))
	stored := accRepo.accounts[createResp.Data.ID]
	require.NotNil(t, stored)
	mm, ok := stored.Credentials["model_mapping"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "gpt-4o", mm["gpt-4o"])

	// 2. Batch update MUST reject forbidden fields (top-level or nested under updates) with 400 FORBIDDEN_BATCH_UPDATE_FIELD.
	for _, forbidden := range []string{"subsite_id", "proxy_id", "parent_account_id", "type"} {
		c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
			"ids":    []int64{10},
			"action": "batch_update",
			"updates": map[string]any{
				forbidden: 999,
			},
		}, subsite, subsite.OwnerUserID)
		h.BatchSelfOperatedAccounts(c)
		require.Equal(t, http.StatusBadRequest, w.Code, "field=%s body=%s", forbidden, w.Body.String())
		require.Contains(t, w.Body.String(), "FORBIDDEN_BATCH_UPDATE_FIELD")
	}

	// Unknown extra field inside updates is also rejected
	c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
		"ids":    []int64{10},
		"action": "batch_update",
		"updates": map[string]any{
			"unknown_field": "nope",
		},
	}, subsite, subsite.OwnerUserID)
	h.BatchSelfOperatedAccounts(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "FORBIDDEN_BATCH_UPDATE_FIELD")

	// Unknown or sensitive top-level fields (e.g. credentials, extra, subsite_id, status) MUST also be rejected.
	for _, topForbidden := range []string{"credentials", "extra", "subsite_id", "proxy_id", "parent_account_id", "type", "status", "unknown_top_field"} {
		c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
			"ids":        []int64{10},
			"action":     "batch_update",
			"priority":   50,
			topForbidden: map[string]any{"injected": true},
		}, subsite, subsite.OwnerUserID)
		h.BatchSelfOperatedAccounts(c)
		require.Equal(t, http.StatusBadRequest, w.Code, "top_field=%s body=%s", topForbidden, w.Body.String())
		require.Contains(t, w.Body.String(), "FORBIDDEN_BATCH_UPDATE_FIELD")
	}

	// 3. Valid allowlisted batch_update succeeds for owned account 10.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{
		"ids":    []int64{10},
		"action": "batch_update",
		"updates": map[string]any{
			"rate_multiplier": 0.75,
			"concurrency":     15,
			"priority":        60,
			"schedulable":     false,
			"group_ids":       []int64{101},
		},
	}, subsite, subsite.OwnerUserID)
	h.BatchSelfOperatedAccounts(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 0.75, *accRepo.accounts[10].RateMultiplier)
	require.Equal(t, 15, accRepo.accounts[10].Concurrency)
	require.Equal(t, 60, accRepo.accounts[10].Priority)
	require.False(t, accRepo.accounts[10].Schedulable)
}

func TestSubsiteWaveA_Handler_QualityEventsAccountOwnershipAndMonitorDecoupling(t *testing.T) {
	h, subsite, _, _, _, monRepo, _ := newM2TestHandlerEnv(t)

	// Main-site monitor disabled, and main-site excludes subsite platform -> subsite V2 still succeeds!
	monRepo.cfg.Enabled = false
	monRepo.cfg.Platforms = []service.ChannelMonitorV2PlatformConfig{{Platform: service.PlatformAnthropic, Enabled: true}}
	c, w := makeSubsiteGinCtx(http.MethodGet, "/api/v1/subsite-admin/self-operated/channel-monitor-v2/snapshot?range=90m", nil, subsite, subsite.OwnerUserID)
	h.GetSelfOperatedChannelMonitorSnapshot(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, monRepo.lastFilter.BypassGlobalEnabled)
	require.True(t, monRepo.lastFilter.RestrictGroups)
	require.Equal(t, []int64{101}, monRepo.lastFilter.AllowedGroupIDs)
	require.Equal(t, []string{service.PlatformOpenAI}, monRepo.lastFilter.AllowedPlatforms)

	// QualityEvents MUST preserve AccountID only for owned account 10, and zero out other-subsite (20) & platform (30) accounts.
	qualityRepo := &waveAQualityRepoStub{
		events: []*service.GroupQualityEvent{
			{ID: 1, GroupID: 101, AccountID: 10, ModelID: "gpt-4o", Status: "success", CreatedAt: time.Now().UTC()},
			{ID: 2, GroupID: 101, AccountID: 20, ModelID: "gpt-4o", Status: "degraded", CreatedAt: time.Now().UTC()},
			{ID: 3, GroupID: 101, AccountID: 30, ModelID: "gpt-4o", Status: "degraded", CreatedAt: time.Now().UTC()},
		},
	}
	h.channelMonitorV2Svc.SetGroupQualityCheckService(service.NewGroupQualityCheckService(qualityRepo, nil))

	c, w = makeSubsiteGinCtx(http.MethodGet, "/api/v1/subsite-admin/self-operated/channel-monitor-v2/quality-events?group_id=101", nil, subsite, subsite.OwnerUserID)
	h.GetSelfOperatedChannelMonitorQualityEvents(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var evResp struct {
		Data struct {
			Events []struct {
				ID        int64 `json:"id"`
				AccountID int64 `json:"account_id"`
			} `json:"events"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &evResp))
	require.Len(t, evResp.Data.Events, 3)
	require.Equal(t, int64(10), evResp.Data.Events[0].AccountID, "owned account_id should be preserved")
	require.Equal(t, int64(0), evResp.Data.Events[1].AccountID, "other-subsite account_id must be zeroed")
	require.Equal(t, int64(0), evResp.Data.Events[2].AccountID, "platform account_id must be zeroed")
}

func TestSubsiteWaveA_Handler_UsageSelfOperatedObservabilityAndChannelOps(t *testing.T) {
	// 1. Usage DTO exposes UpstreamModelMismatch + owned ChannelID on self-operated rows only.
	h, _, usageRepo, _, _, _, sub := newM1TestHarness(t)
	chRepo := newM2HandlerChannelRepo()
	ownedCh := &service.Channel{SubsiteID: &sub.ID, Name: "Owned Ch", Status: service.StatusActive}
	require.NoError(t, chRepo.Create(context.Background(), ownedCh))
	otherSubID := int64(999)
	otherCh := &service.Channel{SubsiteID: &otherSubID, Name: "Other Ch", Status: service.StatusActive}
	require.NoError(t, chRepo.Create(context.Background(), otherCh))
	chSvc := service.NewChannelService(chRepo, nil, nil, nil, nil)
	h.SetChannelDeps(chSvc, nil, nil)

	distGroupID := int64(5)
	selfGroupID := int64(801)
	now := time.Now().UTC()
	mismatchTrue := true
	mismatchFalse := false
	upModel := "deepseek-chat"
	usageRepo.logs = []service.UsageLog{
		{
			ID:                    1,
			UserID:                101,
			APIKeyID:              201,
			AccountID:             5001,
			Model:                 "claude-sonnet",
			GroupID:               &distGroupID,
			ChannelID:             &ownedCh.ID,
			UpstreamModel:         &upModel,
			UpstreamModelMismatch: &mismatchTrue,
			SubsiteID:             nil, // distributed row
			CreatedAt:             now,
		},
		{
			ID:                    2,
			UserID:                101,
			APIKeyID:              201,
			AccountID:             7001,
			Model:                 "deepseek-chat",
			GroupID:               &selfGroupID,
			ChannelID:             &ownedCh.ID,
			UpstreamModel:         &upModel,
			UpstreamModelMismatch: &mismatchTrue,
			SubsiteID:             &sub.ID, // self-operated with owned channel
			CreatedAt:             now,
		},
		{
			ID:                    3,
			UserID:                101,
			APIKeyID:              201,
			AccountID:             7001,
			Model:                 "deepseek-chat",
			GroupID:               &selfGroupID,
			ChannelID:             &otherCh.ID,
			UpstreamModel:         &upModel,
			UpstreamModelMismatch: &mismatchFalse,
			SubsiteID:             &sub.ID, // self-operated referencing unowned channel -> channel_id stripped
			CreatedAt:             now,
		},
	}

	w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 3)

	// Distributed row strips BOTH channel_id and upstream_model_mismatch
	_, hasDistCh := resp.Data.Items[0]["channel_id"]
	_, hasDistMismatch := resp.Data.Items[0]["upstream_model_mismatch"]
	require.False(t, hasDistCh)
	require.False(t, hasDistMismatch)

	// Self-operated row with owned channel exposes both channel_id and upstream_model_mismatch=true
	require.Equal(t, float64(ownedCh.ID), resp.Data.Items[1]["channel_id"])
	require.Equal(t, true, resp.Data.Items[1]["upstream_model_mismatch"])

	// Self-operated row with unowned channel omits channel_id, preserves upstream_model_mismatch=false
	_, hasUnownedCh := resp.Data.Items[2]["channel_id"]
	require.False(t, hasUnownedCh)
	require.Equal(t, false, resp.Data.Items[2]["upstream_model_mismatch"])

	// 2. Subsite self-operated channel duplicate + batch endpoints
	h2, sub2, _, _, chRepo2, _, _ := newM2TestHandlerEnv(t)
	sub2Ch := &service.Channel{SubsiteID: &sub2.ID, Name: "Sub2 Channel", Status: service.StatusActive}
	require.NoError(t, chRepo2.Create(context.Background(), sub2Ch))

	c, wDup := makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/channels/1/duplicate", map[string]any{}, sub2, sub2.OwnerUserID)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	h2.DuplicateSelfOperatedChannel(c)
	require.Equal(t, http.StatusOK, wDup.Code, wDup.Body.String())
	require.Contains(t, wDup.Body.String(), "Sub2 Channel (Copy)")

	var dupResp struct {
		Data struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDup.Body.Bytes(), &dupResp))
	require.Equal(t, service.StatusDisabled, dupResp.Data.Status)

	c, wBatch := makeSubsiteGinCtx(http.MethodPost, "/api/v1/subsite-admin/self-operated/channels/batch", map[string]any{
		"ids":    []int64{dupResp.Data.ID},
		"action": "enable",
	}, sub2, sub2.OwnerUserID)
	h2.BatchSelfOperatedChannels(c)
	require.Equal(t, http.StatusOK, wBatch.Code, wBatch.Body.String())
	require.Equal(t, service.StatusActive, chRepo2.channels[dupResp.Data.ID].Status)
}
