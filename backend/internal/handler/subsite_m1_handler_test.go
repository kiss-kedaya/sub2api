//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type m1StubUsageRepo struct {
	service.UsageLogRepository
	mu            sync.Mutex
	logs          []service.UsageLog
	stats         *usagestats.UsageStats
	lastListQuery usagestats.UsageLogFilters
	lastStatsFilt usagestats.UsageLogFilters
	listCalls     int
	totalOverride int64
}

func (r *m1StubUsageRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listCalls++
	r.lastListQuery = filters
	if filters.CursorMode {
		startIdx := 0
		if filters.Cursor != nil {
			startIdx = int(filters.Cursor.ID)
		}
		limit := params.Limit()
		endIdx := startIdx + limit
		if endIdx > len(r.logs) {
			endIdx = len(r.logs)
		}
		var page []service.UsageLog
		if startIdx < len(r.logs) {
			page = append([]service.UsageLog(nil), r.logs[startIdx:endIdx]...)
		}
		hasMore := endIdx < len(r.logs)
		nextCursor := ""
		if hasMore {
			now := time.Now().UTC()
			nextCursor = usagestats.EncodeUsageLogCursor(usagestats.UsageLogCursor{
				SortBy:    "created_at",
				SortOrder: "desc",
				ID:        int64(endIdx),
				CreatedAt: &now,
				MaxID:     int64(len(r.logs) + 1),
			})
		}
		return page, &pagination.PaginationResult{
			Page:       1,
			PageSize:   limit,
			HasMore:    hasMore,
			NextCursor: nextCursor,
		}, nil
	}
	total := int64(len(r.logs))
	if r.totalOverride > 0 {
		total = r.totalOverride
	}
	return append([]service.UsageLog(nil), r.logs...), &pagination.PaginationResult{
		Total:    total,
		Page:     params.Page,
		PageSize: params.Limit(),
	}, nil
}

func (r *m1StubUsageRepo) GetStatsWithFilters(_ context.Context, filters usagestats.UsageLogFilters) (*usagestats.UsageStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastStatsFilt = filters
	if r.stats != nil {
		cp := *r.stats
		return &cp, nil
	}
	return &usagestats.UsageStats{}, nil
}

type m1StubSubsiteRepo struct {
	*r1r2HandlerSubsiteRepo
	mu                 sync.Mutex
	distGroups         []service.SubsiteDistributableGroup
	groupCfgs          map[int64]service.SubsiteGroupConfig
	usageUsers         []service.SubsiteUsageUserOption
	usageKeys          []service.SubsiteUsageAPIKeyOption
	tickets            map[int64]*ticket.Ticket
	apiKeyOwner        map[int64]int64
	bonusBalances      map[int64]float64
	bonusBalanceLookup int
	userNotes          map[int64]string
	noteUpdatedBy      int64
}

func (r *m1StubSubsiteRepo) UpdateSubsiteUserNote(_ context.Context, subsiteID, userID int64, note string, updatedBy int64) error {
	r.r1r2HandlerSubsiteRepo.mu.Lock()
	defer r.r1r2HandlerSubsiteRepo.mu.Unlock()
	users := r.subUsers[subsiteID]
	for i := range users {
		if users[i].ID == userID {
			users[i].Note = note
			r.subUsers[subsiteID] = users
			r.mu.Lock()
			r.noteUpdatedBy = updatedBy
			r.mu.Unlock()
			return nil
		}
	}
	return service.ErrSubsiteUserNotMember
}

func (r *m1StubSubsiteRepo) ListSubsiteUserNotes(_ context.Context, _ int64, userIDs []int64) (map[int64]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64]string)
	for _, uid := range userIDs {
		if v, ok := r.userNotes[uid]; ok {
			out[uid] = v
		}
	}
	return out, nil
}

func (r *m1StubSubsiteRepo) ListSubsiteBonusBalances(_ context.Context, _ int64, userIDs []int64) (map[int64]float64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bonusBalanceLookup++
	out := make(map[int64]float64)
	for _, uid := range userIDs {
		if v, ok := r.bonusBalances[uid]; ok && v > 0 {
			out[uid] = v
		}
	}
	return out, nil
}

func (r *m1StubSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *m1StubSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.SubsiteGroupConfig, 0, len(r.groupCfgs))
	for _, cfg := range r.groupCfgs {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *m1StubSubsiteRepo) GetGroupConfig(_ context.Context, subsiteID, groupID int64) (*service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg, ok := r.groupCfgs[groupID]; ok && cfg.SubsiteID == subsiteID {
		cp := cfg
		return &cp, nil
	}
	return nil, nil
}

func (r *m1StubSubsiteRepo) SearchSubsiteUsageUsers(_ context.Context, _ int64, keyword string, limit int) ([]service.SubsiteUsageUserOption, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteUsageUserOption
	for _, u := range r.usageUsers {
		if keyword != "" && !strings.Contains(strings.ToLower(u.Email), strings.ToLower(keyword)) {
			continue
		}
		out = append(out, u)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *m1StubSubsiteRepo) SearchSubsiteAPIKeys(_ context.Context, _ int64, userID, apiKeyID int64, keyword string, limit int) ([]service.SubsiteUsageAPIKeyOption, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteUsageAPIKeyOption
	for _, k := range r.usageKeys {
		if userID > 0 && k.UserID != userID {
			continue
		}
		if apiKeyID > 0 && k.ID != apiKeyID {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(k.Name), strings.ToLower(keyword)) {
			continue
		}
		out = append(out, k)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *m1StubSubsiteRepo) VerifySubsiteUserBelongs(ctx context.Context, subsiteID, userID int64) (bool, error) {
	_, err := r.GetSubsiteUserByID(ctx, subsiteID, userID)
	return err == nil, nil
}

func (r *m1StubSubsiteRepo) VerifySubsiteAPIKeyBelongs(_ context.Context, _ int64, apiKeyID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.apiKeyOwner[apiKeyID]
	return ok, nil
}

func (r *m1StubSubsiteRepo) UpdateSubsiteUserStatus(_ context.Context, subsiteID, userID int64, status string) error {
	r.r1r2HandlerSubsiteRepo.mu.Lock()
	defer r.r1r2HandlerSubsiteRepo.mu.Unlock()
	users := r.subUsers[subsiteID]
	for i := range users {
		if users[i].ID == userID {
			users[i].Status = status
			r.subUsers[subsiteID] = users
			return nil
		}
	}
	return service.ErrSubsiteUserNotMember
}

func (r *m1StubSubsiteRepo) SetSubsiteUserAllowedGroups(_ context.Context, subsiteID, userID int64, groupIDs []int64, _ bool) error {
	r.r1r2HandlerSubsiteRepo.mu.Lock()
	defer r.r1r2HandlerSubsiteRepo.mu.Unlock()
	users := r.subUsers[subsiteID]
	for i := range users {
		if users[i].ID == userID {
			users[i].AllowedGroups = append([]int64(nil), groupIDs...)
			r.subUsers[subsiteID] = users
			return nil
		}
	}
	return service.ErrSubsiteUserNotMember
}

func (r *m1StubSubsiteRepo) BatchUpdateSubsiteTicketStatus(_ context.Context, subsiteID, _ int64, ids []int64, status string) (*service.SubsiteBatchUpdateResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := &service.SubsiteBatchUpdateResult{Total: len(ids), SuccessIDs: []int64{}, FailedIDs: []int64{}}
	for _, id := range ids {
		t, ok := r.tickets[id]
		if !ok || t.SubsiteID == nil || *t.SubsiteID != subsiteID {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, id)
			res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: false, Error: "ticket not found"})
			continue
		}
		t.Status = status
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, id)
		res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: true})
	}
	return res, nil
}

type m1StubAnnouncementRepo struct {
	announcement.AnnouncementRepository
	mu    sync.Mutex
	items map[int64]*announcement.Announcement
}

func (r *m1StubAnnouncementRepo) GetByID(_ context.Context, id int64) (*announcement.Announcement, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.items[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, announcement.ErrAnnouncementNotFound
}

func (r *m1StubAnnouncementRepo) BatchUpdateStatusForSubsite(_ context.Context, subsiteID, _ int64, ids []int64, status string) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []int64
	for _, id := range ids {
		a, ok := r.items[id]
		if ok && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
			a.Status = status
			out = append(out, id)
		}
	}
	return out, nil
}

func (r *m1StubAnnouncementRepo) BatchDeleteForSubsite(_ context.Context, subsiteID int64, ids []int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []int64
	for _, id := range ids {
		a, ok := r.items[id]
		if ok && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
			delete(r.items, id)
			out = append(out, id)
		}
	}
	return out, nil
}

type m1StubGroupRepo struct {
	*r1r2HandlerGroupRepo
}

func (r *m1StubGroupRepo) ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, status, search string) ([]service.Group, *pagination.PaginationResult, error) {
	if subsiteID != nil {
		return r.ListBySubsiteID(ctx, *subsiteID, params, platform, status, search)
	}
	return []service.Group{}, &pagination.PaginationResult{}, nil
}

func (r *m1StubGroupRepo) ListSelfOperatedActiveBySubsite(ctx context.Context, subsiteID int64) ([]service.Group, error) {
	items, _, err := r.ListBySubsiteID(ctx, subsiteID, pagination.PaginationParams{Page: 1, PageSize: 500}, "", service.StatusActive, "")
	return items, err
}

func newM1TestHarness(t *testing.T) (*SubsiteAdminHandler, *m1StubSubsiteRepo, *m1StubUsageRepo, *m1StubGroupRepo, *r1r2HandlerAccountRepo, *m1StubAnnouncementRepo, *service.Subsite) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	subID := int64(77)
	ownerID := int64(1)
	baseSubRepo := newR1R2HandlerSubsiteRepo()
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: ownerID,
		Status:      service.SubsiteStatusActive,
		SiteName:    "M1 Subsite",
	}
	baseSubRepo.subsites[subID] = sub
	baseSubRepo.subUsers[subID] = []service.SubsiteUserSummary{
		{ID: 101, Email: "alice@sub.test", Username: "alice", Status: service.StatusActive},
	}

	subRepo := &m1StubSubsiteRepo{
		r1r2HandlerSubsiteRepo: baseSubRepo,
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 500, Name: "Main-Pro-Original", Platform: service.PlatformOpenAI, RateMultiplier: 1.0},
		},
		groupCfgs: map[int64]service.SubsiteGroupConfig{
			500: {SubsiteID: subID, GroupID: 500, Enabled: true, DisplayName: "Subsite Custom Pro", RateMultiplier: 1.4},
		},
		usageUsers: []service.SubsiteUsageUserOption{
			{ID: 101, Email: "alice@sub.test", Username: "alice"},
		},
		usageKeys: []service.SubsiteUsageAPIKeyOption{
			{ID: 201, UserID: 101, Name: "alice-key", KeyPrefix: "sk-1234", Status: service.StatusAPIKeyActive},
		},
		tickets: map[int64]*ticket.Ticket{
			10: {ID: 10, SubsiteID: &subID, UserID: 101, Subject: "help", Status: "open"},
		},
		apiKeyOwner: map[int64]int64{201: 101},
	}

	userRepo := &r1r2HandlerUserRepo{users: map[int64]*service.User{
		ownerID: {ID: ownerID, Role: service.RoleUser, Balance: 50},
		101:     {ID: 101, Role: service.RoleUser, Email: "alice@sub.test", SubsiteID: &subID},
		999:     {ID: 999, Role: service.RoleUser, Email: "other@main.test"},
	}}

	annRepo := &m1StubAnnouncementRepo{
		items: map[int64]*announcement.Announcement{
			1: {ID: 1, SubsiteID: &subID, Title: "Owned", Status: announcement.AnnouncementStatusDraft},
			2: {ID: 2, SubsiteID: nil, Title: "Main Site", Status: announcement.AnnouncementStatusActive},
		},
	}
	annSvc := service.NewAnnouncementService(annRepo, nil, userRepo, nil)

	settingSvc := service.NewSettingService(&r1r2HandlerSettingRepo{vals: map[string]string{
		service.SettingKeyAffiliateRebateRate: "5",
	}}, &config.Config{})
	subSvc := service.NewSubsiteService(subRepo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, annSvc, nil, nil, nil, nil, nil, settingSvc)

	accRepo := &r1r2HandlerAccountRepo{accounts: make(map[int64]*service.Account)}
	grpRepo := &m1StubGroupRepo{r1r2HandlerGroupRepo: &r1r2HandlerGroupRepo{groups: make(map[int64]*service.Group)}}
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	usageRepo := &m1StubUsageRepo{}
	usageSvc := service.NewUsageService(usageRepo, userRepo, nil, nil)

	h := NewSubsiteAdminHandler(consoleSvc)
	h.SetUsageService(usageSvc)
	return h, subRepo, usageRepo, grpRepo, accRepo, annRepo, sub
}

func runSubsiteHandlerReq(handlerFn gin.HandlerFunc, sub *service.Subsite, method, target string, body any) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, bytes.NewReader(raw))
	if body != nil {
		c.Request.Header.Set("Content-Type", "application/json")
	}
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
	handlerFn(c)
	return w
}

func TestSubsiteUsage_TenantIsolationAndRedaction(t *testing.T) {
	h, subRepo, usageRepo, _, _, _, sub := newM1TestHarness(t)
	now := time.Now().UTC()
	distAcctName := "Main-Secret-Pool-1"
	selfAcctName := "Sub-SelfOp-Pool-A"
	upEndpoint := "/v1/responses"
	upModel := "claude-3-7-sonnet-internal"
	upRespModel := "claude-3-7-sonnet-20250219"
	upReqID := "req_upstream_secret_999"
	chain := "sonnet->sonnet-internal"
	tier := "token"
	channelID := int64(42)
	statsCost := 0.88
	accMult := 1.25
	distGroupID := int64(500)
	selfGroupID := int64(600)
	otherSubID := int64(888)
	subRepo.bonusBalances = map[int64]float64{101: 9.25}

	usageRepo.logs = []service.UsageLog{
		{
			ID:                    1,
			UserID:                101,
			APIKeyID:              201,
			AccountID:             9001,
			RequestID:             "req_dist_1",
			Model:                 "gpt-4o",
			GroupID:               &distGroupID,
			UpstreamEndpoint:      &upEndpoint,
			UpstreamModel:         &upModel,
			UpstreamResponseModel: &upRespModel,
			UpstreamRequestID:     &upReqID,
			ChannelID:             &channelID,
			ModelMappingChain:     &chain,
			AccountRateMultiplier: &accMult,
			AccountStatsCost:      &statsCost,
			BillingTier:           &tier,
			SubsiteID:             nil, // distributed main-site traffic
			AccountNameOnly:       true,
			AssociationsCompact:   true,
			User:                  &service.User{ID: 101, Email: "alice@sub.test", Balance: 33.5, SubsiteID: &sub.ID},
			Account:               &service.Account{ID: 9001, Name: distAcctName, UpstreamHost: "secret-main.internal"},
			Group:                 &service.Group{ID: distGroupID, Name: "Main-Pro-Original"},
			CreatedAt:             now,
		},
		{
			ID:                    2,
			UserID:                101,
			APIKeyID:              201,
			AccountID:             7001,
			RequestID:             "req_self_2",
			Model:                 "gpt-4o",
			GroupID:               &selfGroupID,
			UpstreamEndpoint:      &upEndpoint,
			UpstreamModel:         &upModel,
			UpstreamResponseModel: &upRespModel,
			UpstreamRequestID:     &upReqID,
			ChannelID:             &channelID,
			ModelMappingChain:     &chain,
			AccountRateMultiplier: &accMult,
			AccountStatsCost:      &statsCost,
			BillingTier:           &tier,
			SubsiteID:             &sub.ID, // self-operated traffic
			AccountNameOnly:       true,
			AssociationsCompact:   true,
			User:                  &service.User{ID: 101, Email: "alice@sub.test", Balance: 33.5, SubsiteID: &sub.ID},
			Account:               &service.Account{ID: 7001, Name: selfAcctName, SubsiteID: &sub.ID, UpstreamHost: "self.upstream.test"},
			Group:                 &service.Group{ID: selfGroupID, Name: "Sub-SelfOp-Group"},
			CreatedAt:             now,
		},
		{
			ID:                  3,
			UserID:              999,
			APIKeyID:            201,
			AccountID:           7002,
			RequestID:           "req_cross_guard",
			Model:               "gpt-4o",
			SubsiteID:           &sub.ID,
			AccountNameOnly:     true,
			AssociationsCompact: true,
			// Defense-in-depth: foreign user / foreign account must NOT expose balance or account info.
			User:      &service.User{ID: 999, Email: "foreign@other.test", Balance: 888.0, SubsiteID: &otherSubID},
			Account:   &service.Account{ID: 7002, Name: "Foreign-Sub-Acct", SubsiteID: &otherSubID, UpstreamHost: "foreign.upstream.test"},
			CreatedAt: now,
		},
		{
			ID:                  4,
			UserID:              101,
			APIKeyID:            201,
			AccountID:           7003,
			RequestID:           "req_reclaimed_main_acct",
			Model:               "gpt-4o",
			SubsiteID:           &sub.ID,
			AccountNameOnly:     true,
			AssociationsCompact: true,
			// Defense-in-depth: historical self-operated row whose account was moved back to main site (SubsiteID==nil)
			// must NOT expose main-site AccountSummary or upstream_host.
			User:      &service.User{ID: 101, Email: "alice@sub.test", Balance: 33.5, SubsiteID: &sub.ID},
			Account:   &service.Account{ID: 7003, Name: "Reclaimed-Main-Acct", SubsiteID: nil, UpstreamHost: "reclaimed-main.internal"},
			CreatedAt: now,
		},
	}

	w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?team_id=88", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Verify query whitelist & hard overrides
	require.Equal(t, sub.ID, usageRepo.lastListQuery.UserSubsiteID)
	require.Equal(t, int64(0), usageRepo.lastListQuery.AccountID)
	require.Nil(t, usageRepo.lastListQuery.TeamID)
	require.True(t, usageRepo.lastListQuery.ExcludeUpstreamRequestIDSearch)

	var resp struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 4)

	distRow := resp.Data.Items[0]
	require.Equal(t, false, distRow["is_self_operated"])
	for _, redactedKey := range []string{
		"account_id", "account", "account_summary", "account_rate_multiplier",
		"upstream_endpoint", "upstream_model", "upstream_response_model",
		"upstream_request_id", "upstream_reasoning_effort", "model_mapping_chain",
		"channel_id", "account_stats_cost",
	} {
		_, exists := distRow[redactedKey]
		require.False(t, exists, "distributed row must redact %s", redactedKey)
	}
	require.NotContains(t, w.Body.String(), distAcctName)
	require.NotContains(t, w.Body.String(), "secret-main.internal")
	groupSummary := handlerMustType[map[string]any](t, distRow["group_summary"])
	require.Equal(t, "Subsite Custom Pro", groupSummary["name"])
	distUserSummary := handlerMustType[map[string]any](t, distRow["user_summary"])
	require.Equal(t, 33.5, distUserSummary["balance"])
	require.Equal(t, 9.25, distUserSummary["bonus_balance"])

	selfRow := resp.Data.Items[1]
	require.Equal(t, true, selfRow["is_self_operated"])
	require.Equal(t, float64(7001), selfRow["account_id"])
	selfAcct := handlerMustType[map[string]any](t, selfRow["account"])
	require.Equal(t, selfAcctName, selfAcct["name"])
	require.Equal(t, "self.upstream.test", selfAcct["upstream_host"])
	require.Equal(t, upEndpoint, selfRow["upstream_endpoint"])
	require.Equal(t, upModel, selfRow["upstream_model"])
	require.Equal(t, upRespModel, selfRow["upstream_response_model"])
	require.Equal(t, upReqID, selfRow["upstream_request_id"])
	require.Equal(t, chain, selfRow["model_mapping_chain"])
	_, hasChannel := selfRow["channel_id"]
	require.False(t, hasChannel)
	_, hasAccountStatsCost := selfRow["account_stats_cost"]
	require.False(t, hasAccountStatsCost)

	// Foreign user & foreign account defense-in-depth redaction
	foreignRow := resp.Data.Items[2]
	foreignUserSummary := handlerMustType[map[string]any](t, foreignRow["user_summary"])
	_, hasForeignBal := foreignUserSummary["balance"]
	require.False(t, hasForeignBal, "foreign user balance must never be exposed")
	_, hasForeignAcct := foreignRow["account"]
	require.False(t, hasForeignAcct, "foreign account must never be exposed")
	require.NotContains(t, w.Body.String(), "foreign.upstream.test")

	// Historical self-operated row whose account moved back to main site (SubsiteID == nil) must be redacted.
	reclaimedRow := resp.Data.Items[3]
	_, hasReclaimedAcct := reclaimedRow["account"]
	require.False(t, hasReclaimedAcct, "main-site account (SubsiteID==nil) must never be exposed")
	_, hasReclaimedAcctID := reclaimedRow["account_id"]
	require.False(t, hasReclaimedAcctID, "main-site account_id must not be exposed when account is nil-subsite")
	require.NotContains(t, w.Body.String(), "reclaimed-main.internal")
	require.NotContains(t, w.Body.String(), "Reclaimed-Main-Acct")
}

func TestSubsiteUsage_AccountIDFilterFailClosedAntiEnumeration(t *testing.T) {
	h, subRepo, usageRepo, _, accRepo, _, sub := newM1TestHarness(t)
	otherSubID := int64(888)
	accRepo.accounts[7001] = &service.Account{ID: 7001, Name: "Owned-SelfOp", SubsiteID: &sub.ID}
	accRepo.accounts[7002] = &service.Account{ID: 7002, Name: "Main-Pool", SubsiteID: nil}
	accRepo.accounts[7003] = &service.Account{ID: 7003, Name: "Other-Sub", SubsiteID: &otherSubID}

	// Non-existent, main-site, and cross-subsite account_id MUST uniformly return 404 (fail-closed, anti-enumeration).
	for _, badID := range []string{"9999", "7002", "7003"} {
		w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?account_id="+badID, nil)
		require.Equal(t, http.StatusNotFound, w.Code, "account_id=%s must fail closed with 404", badID)
		require.Contains(t, w.Body.String(), "ACCOUNT_NOT_FOUND")
	}
	// Invalid account_id -> 400
	wBad := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?account_id=abc", nil)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// Owned self-operated account_id -> 200 with AccountID & SelfOperatedSubsiteID enforced,
	// and empty result makes ZERO bonus balance lookups.
	usageRepo.logs = nil
	wOK := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?account_id=7001", nil)
	require.Equal(t, http.StatusOK, wOK.Code)
	require.Equal(t, int64(7001), usageRepo.lastListQuery.AccountID)
	require.Equal(t, sub.ID, usageRepo.lastListQuery.SelfOperatedSubsiteID)
	require.Equal(t, 0, subRepo.bonusBalanceLookup, "empty usage page must trigger zero bonus balance queries")
}

func TestSubsiteUsage_RejectsCrossTenantFiltersAndUpstreamReqIDSearch(t *testing.T) {
	h, _, _, _, _, _, sub := newM1TestHarness(t)

	// Cross-subsite user_id -> 404
	w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?user_id=999", nil)
	require.Equal(t, http.StatusNotFound, w.Code)

	// Cross-subsite api_key_id -> 404
	w = runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?api_key_id=888", nil)
	require.Equal(t, http.StatusNotFound, w.Code)

	// Cross-subsite / unauthorized group_id -> 404
	w = runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?group_id=9999", nil)
	require.Equal(t, http.StatusNotFound, w.Code)

	// Short <3 char request_id without bounded 24h range -> 400
	w = runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?request_id=ab", nil)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSubsiteUsageStats_OmitsAccountCostAndUpstreamEndpoints(t *testing.T) {
	h, _, usageRepo, _, _, _, sub := newM1TestHarness(t)
	acctCost := 12.34
	usageRepo.stats = &usagestats.UsageStats{
		TotalRequests:     42,
		TotalCost:         20.5,
		TotalActualCost:   25.0,
		TotalAccountCost:  &acctCost,
		Endpoints:         []usagestats.EndpointStat{{Endpoint: "/v1/messages", Requests: 42}},
		UpstreamEndpoints: []usagestats.EndpointStat{{Endpoint: "/v1/upstream", Requests: 42}},
		EndpointPaths:     []usagestats.EndpointStat{{Endpoint: "/v1/messages -> /v1/upstream", Requests: 42}},
	}

	w := runSubsiteHandlerReq(h.GetUsageStats, sub, http.MethodGet, "/api/v1/subsite-admin/usage/stats", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, usageRepo.lastStatsFilt.OmitAccountCost)
	require.Equal(t, sub.ID, usageRepo.lastStatsFilt.UserSubsiteID)

	body := w.Body.String()
	require.NotContains(t, body, "total_account_cost")
	require.NotContains(t, body, "upstream_endpoints")
	require.NotContains(t, body, "endpoint_paths")
	require.Contains(t, body, `"endpoints"`)
}

func TestSubsiteUsageExport_BOMFormulaNeutralizationAndTruncation(t *testing.T) {
	h, _, usageRepo, _, _, _, sub := newM1TestHarness(t)
	now := time.Now().UTC()

	// >90 days rejected with 400
	w := runSubsiteHandlerReq(h.ExportUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage/export?start_date=2026-01-01&end_date=2026-04-05", nil)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_DATE_RANGE")

	usageRepo.logs = []service.UsageLog{
		{
			ID:                  1,
			UserID:              101,
			APIKeyID:            201,
			AccountID:           9001,
			RequestID:           "=HYPERLINK(\"http://evil\",\"click\")",
			Model:               "+SUM(A1:A2)",
			SubsiteID:           nil, // distributed: account_name must be blank
			AssociationsCompact: true,
			AccountNameOnly:     true,
			User:                &service.User{ID: 101, Email: "@evil.com"},
			APIKey:              &service.APIKey{ID: 201, Name: "\t=cmd|' /C calc'!A0"},
			Account:             &service.Account{ID: 9001, Name: "Main-Pool-Secret"},
			CreatedAt:           now,
		},
		{
			ID:                  2,
			UserID:              101,
			APIKeyID:            201,
			AccountID:           7001,
			RequestID:           " -1+1",
			Model:               "\tplain-tab",
			SubsiteID:           &sub.ID, // self-operated: account_name included & neutralized
			AssociationsCompact: true,
			AccountNameOnly:     true,
			User:                &service.User{ID: 101, Email: "alice@sub.test"},
			APIKey:              &service.APIKey{ID: 201, Name: "ok-key"},
			Account:             &service.Account{ID: 7001, Name: "=SelfOpPool", SubsiteID: &sub.ID},
			CreatedAt:           now,
		},
	}

	w = runSubsiteHandlerReq(h.ExportUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage/export?start_date=2026-11-01&end_date=2026-11-10", nil)
	require.Equal(t, http.StatusOK, w.Code)
	raw := w.Body.Bytes()
	require.True(t, len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF, "CSV must start with UTF-8 BOM")
	require.NotContains(t, string(raw), "Main-Pool-Secret", "distributed row must not leak main account name")

	records, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 3)

	// Row 1 (distributed)
	require.Equal(t, "'@evil.com", records[1][3])
	require.Equal(t, "'\t=cmd|' /C calc'!A0", records[1][5])
	require.Equal(t, "", records[1][9]) // account_name empty
	require.Equal(t, "'+SUM(A1:A2)", records[1][10])
	require.Equal(t, "'=HYPERLINK(\"http://evil\",\"click\")", records[1][23])

	// Row 2 (self-operated)
	require.Equal(t, "'=SelfOpPool", records[2][9])
	require.Equal(t, "'\tplain-tab", records[2][10])
	require.Equal(t, "' -1+1", records[2][23])

	// Test truncation header when > 50,000 rows
	big := make([]service.UsageLog, 50005)
	for i := range big {
		big[i] = service.UsageLog{ID: int64(i + 1), UserID: 101, APIKeyID: 201, Model: "gpt-4o", CreatedAt: now}
	}
	usageRepo.logs = big
	wCap := runSubsiteHandlerReq(h.ExportUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage/export?start_date=2026-11-01&end_date=2026-11-10", nil)
	require.Equal(t, http.StatusOK, wCap.Code)
	require.Equal(t, "true", wCap.Header().Get("X-Export-Truncated"))
	capRecords, err := csv.NewReader(bytes.NewReader(wCap.Body.Bytes()[3:])).ReadAll()
	require.NoError(t, err)
	require.Len(t, capRecords, 50001) // header + 50,000 data rows
}

func TestSubsiteUsageFilterHelpers_TenantScoped(t *testing.T) {
	h, _, _, grpRepo, _, _, sub := newM1TestHarness(t)
	grpRepo.groups[600] = &service.Group{
		ID:        600,
		Name:      "Sub-SelfOp",
		Platform:  service.PlatformOpenAI,
		SubsiteID: &sub.ID,
	}

	wUsers := runSubsiteHandlerReq(h.SearchUsageUsers, sub, http.MethodGet, "/api/v1/subsite-admin/usage/users?q=alice", nil)
	require.Equal(t, http.StatusOK, wUsers.Code)
	require.Contains(t, wUsers.Body.String(), "alice@sub.test")

	wKeys := runSubsiteHandlerReq(h.SearchUsageAPIKeys, sub, http.MethodGet, "/api/v1/subsite-admin/usage/api-keys?user_id=101", nil)
	require.Equal(t, http.StatusOK, wKeys.Code)
	require.Contains(t, wKeys.Body.String(), "alice-key")

	wGroups := runSubsiteHandlerReq(h.ListUsageGroups, sub, http.MethodGet, "/api/v1/subsite-admin/usage/groups", nil)
	require.Equal(t, http.StatusOK, wGroups.Code)
	require.Contains(t, wGroups.Body.String(), "Subsite Custom Pro")
	require.Contains(t, wGroups.Body.String(), "Sub-SelfOp")
}

func TestSubsiteSelfOperatedGroupDetail_HydratesBoundAccountMultipliers(t *testing.T) {
	h, _, _, grpRepo, _, _, sub := newM1TestHarness(t)
	mult := 2.35
	grpRepo.groups[601] = &service.Group{
		ID:        601,
		Name:      "SelfOp-With-Bound",
		Platform:  service.PlatformOpenAI,
		Status:    service.StatusActive,
		SubsiteID: &sub.ID,
		AccountGroups: []service.AccountGroup{
			{
				AccountID: 7001,
				GroupID:   601,
				Priority:  3,
				Account: &service.Account{
					ID:             7001,
					Name:           "SelfOp-Acc-1",
					Platform:       service.PlatformOpenAI,
					Type:           service.AccountTypeAPIKey,
					Status:         service.StatusActive,
					Schedulable:    true,
					RateMultiplier: &mult,
					Credentials:    map[string]any{"api_key": "test-key-must-not-leak-detail"},
				},
			},
		},
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/self-operated/groups/601", nil)
	c.Params = gin.Params{{Key: "id", Value: "601"}}
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
	h.GetSelfOperatedGroup(c)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "test-key-must-not-leak-detail")
	var resp struct {
		Data struct {
			BoundAccounts []subsiteSelfOperatedBoundAccountDTO `json:"bound_accounts"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.BoundAccounts, 1)
	require.Equal(t, int64(7001), resp.Data.BoundAccounts[0].AccountID)
	require.Equal(t, 3, resp.Data.BoundAccounts[0].Priority)
	require.InDelta(t, 2.35, resp.Data.BoundAccounts[0].RateMultiplier, 1e-9)
}

func TestSubsiteR3_DuplicateAndBatchHandlers(t *testing.T) {
	h, subRepo, _, grpRepo, accRepo, _, sub := newM1TestHarness(t)
	otherSubID := int64(88)
	rate := 1.85
	accRepo.accounts[1] = &service.Account{
		ID:             1,
		Name:           "Acc One",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak-r3"},
		Extra:          map[string]any{"quota_used": 12.0},
		Concurrency:    5,
		Priority:       1,
		RateMultiplier: &rate,
		Status:         service.StatusActive,
		Schedulable:    true,
		SubsiteID:      &sub.ID,
	}
	accRepo.nextID = 10
	grpRepo.groups[1] = &service.Group{
		ID:                      1,
		Name:                    "Grp One",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.2,
		SubsiteID:               &sub.ID,
		SelfOperatedFundingMode: ptrSubsiteString(service.SubsiteFundingModeBonusOnly),
	}
	grpRepo.nextID = 10

	// Duplicate Account
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/1/duplicate", bytes.NewReader([]byte(`{}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
	h.DuplicateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"schedulable":false`)
	require.Contains(t, w.Body.String(), `"rate_multiplier":1.85`)

	// Duplicate Group
	wGrp := httptest.NewRecorder()
	cGrp, _ := gin.CreateTestContext(wGrp)
	cGrp.Request = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/self-operated/groups/1/duplicate", bytes.NewReader([]byte(`{}`)))
	cGrp.Request.Header.Set("Content-Type", "application/json")
	cGrp.Params = gin.Params{{Key: "id", Value: "1"}}
	cGrp.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	cGrp.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
	h.DuplicateSelfOperatedGroup(cGrp)
	require.Equal(t, http.StatusOK, wGrp.Code)
	require.Contains(t, wGrp.Body.String(), `"status":"disabled"`)
	require.Contains(t, wGrp.Body.String(), `"self_operated_funding_mode":"bonus_only"`)

	// Batch Users (mixed owned 101 + foreign 999)
	wUsers := runSubsiteHandlerReq(h.BatchUsers, sub, http.MethodPost, "/api/v1/subsite-admin/users/batch", map[string]any{
		"ids":    []int64{101, 999},
		"action": "disable",
	})
	require.Equal(t, http.StatusOK, wUsers.Code)
	require.Contains(t, wUsers.Body.String(), `"success_count":1`)
	require.Contains(t, wUsers.Body.String(), `"failed_count":1`)

	// Batch Tickets (mixed owned 10 + foreign 99)
	subRepo.tickets[99] = &ticket.Ticket{ID: 99, SubsiteID: &otherSubID, UserID: 999, Status: "open"}
	wTickets := runSubsiteHandlerReq(h.BatchTickets, sub, http.MethodPost, "/api/v1/subsite-admin/tickets/batch", map[string]any{
		"ids":    []int64{10, 99},
		"action": "resolve",
	})
	require.Equal(t, http.StatusOK, wTickets.Code)
	require.Contains(t, wTickets.Body.String(), `"success_ids":[10]`)
	require.Contains(t, wTickets.Body.String(), `"failed_ids":[99]`)

	// Batch Announcements (mixed owned 1 + main-site 2)
	wAnns := runSubsiteHandlerReq(h.BatchAnnouncements, sub, http.MethodPost, "/api/v1/subsite-admin/announcements/batch", map[string]any{
		"ids":    []int64{1, 2},
		"action": "enable",
	})
	require.Equal(t, http.StatusOK, wAnns.Code)
	require.Contains(t, wAnns.Body.String(), `"success_ids":[1]`)
	require.Contains(t, wAnns.Body.String(), `"failed_ids":[2]`)

	require.NotEmpty(t, subRepo.auditLogs)
}

func TestSubsiteUsage_SearchFallbackAndDeletedFlagAndNativeCompactionV2(t *testing.T) {
	h, subRepo, usageRepo, _, _, _, sub := newM1TestHarness(t)
	deletedAt := time.Now().UTC().Add(-time.Hour)
	subRepo.usageUsers = []service.SubsiteUsageUserOption{
		{ID: 101, Email: "alice@sub.test", Username: "alice"},
		{ID: 102, Email: "bob@sub.test", Username: "bob", DeletedAt: &deletedAt},
	}
	subRepo.usageKeys = []service.SubsiteUsageAPIKeyOption{
		{ID: 201, UserID: 101, Name: "alice-key", KeyPrefix: "tk-1234", Status: service.StatusAPIKeyActive},
		{ID: 202, UserID: 102, Name: "bob-key", KeyPrefix: "tk-5678", Status: service.StatusAPIKeyActive},
	}

	// 1. SearchUsageUsers: ?q= and ?search= fallback both filter, and Deleted flag is populated from DeletedAt
	for _, queryParam := range []string{"q=bob", "search=bob"} {
		w := runSubsiteHandlerReq(h.SearchUsageUsers, sub, http.MethodGet, "/api/v1/subsite-admin/usage/users?"+queryParam, nil)
		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []struct {
				ID      int64  `json:"id"`
				Email   string `json:"email"`
				Deleted bool   `json:"deleted"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Data, 1, "query %s must filter to bob only", queryParam)
		require.Equal(t, int64(102), resp.Data[0].ID)
		require.True(t, resp.Data[0].Deleted, "soft-deleted user must carry deleted=true")
	}

	wActive := runSubsiteHandlerReq(h.SearchUsageUsers, sub, http.MethodGet, "/api/v1/subsite-admin/usage/users?search=alice", nil)
	require.Equal(t, http.StatusOK, wActive.Code)
	require.Contains(t, wActive.Body.String(), `"deleted":false`)

	// 2. SearchUsageAPIKeys: ?q= and ?search= fallback both filter
	for _, queryParam := range []string{"q=alice-key", "search=alice-key"} {
		w := runSubsiteHandlerReq(h.SearchUsageAPIKeys, sub, http.MethodGet, "/api/v1/subsite-admin/usage/api-keys?"+queryParam, nil)
		require.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Data []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Data, 1, "query %s must filter to alice-key only", queryParam)
		require.Equal(t, int64(201), resp.Data[0].ID)
	}

	// 3. native_compaction_v2 parsed on /usage, /usage/stats, /usage/export and 400 on invalid bool
	wList := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?native_compaction_v2=true", nil)
	require.Equal(t, http.StatusOK, wList.Code)
	require.NotNil(t, usageRepo.lastListQuery.NativeCompactionV2)
	require.True(t, *usageRepo.lastListQuery.NativeCompactionV2)

	wStats := runSubsiteHandlerReq(h.GetUsageStats, sub, http.MethodGet, "/api/v1/subsite-admin/usage/stats?native_compaction_v2=false", nil)
	require.Equal(t, http.StatusOK, wStats.Code)
	require.NotNil(t, usageRepo.lastStatsFilt.NativeCompactionV2)
	require.False(t, *usageRepo.lastStatsFilt.NativeCompactionV2)

	wExport := runSubsiteHandlerReq(h.ExportUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage/export?native_compaction_v2=true&start_date=2026-11-01&end_date=2026-11-10", nil)
	require.Equal(t, http.StatusOK, wExport.Code)
	require.NotNil(t, usageRepo.lastListQuery.NativeCompactionV2)
	require.True(t, *usageRepo.lastListQuery.NativeCompactionV2)

	wInvalid := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?native_compaction_v2=notabool", nil)
	require.Equal(t, http.StatusBadRequest, wInvalid.Code)
	require.Contains(t, wInvalid.Body.String(), "INVALID_REQUEST")
}

func TestSubsiteR3_DuplicateIdempotencyKeyAndBatchUsersReason(t *testing.T) {
	prevCoord := service.DefaultIdempotencyCoordinator()
	service.SetDefaultIdempotencyCoordinator(nil)
	t.Cleanup(func() { service.SetDefaultIdempotencyCoordinator(prevCoord) })

	h, subRepo, _, grpRepo, accRepo, _, sub := newM1TestHarness(t)
	accRepo.accounts[1] = &service.Account{
		ID:          1,
		Name:        "Acc Source",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-idem"},
		Concurrency: 5,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub.ID,
	}
	accRepo.accounts[2] = &service.Account{
		ID:          2,
		Name:        "Acc Source Two",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-idem2"},
		Concurrency: 5,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub.ID,
	}
	accRepo.nextID = 10

	grpRepo.groups[1] = &service.Group{
		ID:               1,
		Name:             "Grp Source",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.2,
		SubsiteID:        &sub.ID,
	}
	grpRepo.groups[2] = &service.Group{
		ID:               2,
		Name:             "Grp Source Two",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.2,
		SubsiteID:        &sub.ID,
	}
	grpRepo.nextID = 10

	dupAccReq := func(idParam, idemKey string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/"+idParam+"/duplicate", bytes.NewReader([]byte(`{}`)))
		c.Request.Header.Set("Content-Type", "application/json")
		if idemKey != "" {
			c.Request.Header.Set("Idempotency-Key", idemKey)
		}
		c.Params = gin.Params{{Key: "id", Value: idParam}}
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
		h.DuplicateSelfOperatedAccount(c)
		return w
	}

	dupGrpReq := func(idParam, idemKey string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/self-operated/groups/"+idParam+"/duplicate", bytes.NewReader([]byte(`{}`)))
		c.Request.Header.Set("Content-Type", "application/json")
		if idemKey != "" {
			c.Request.Header.Set("Idempotency-Key", idemKey)
		}
		c.Params = gin.Params{{Key: "id", Value: idParam}}
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
		h.DuplicateSelfOperatedGroup(c)
		return w
	}

	parseID := func(t *testing.T, body []byte) int64 {
		t.Helper()
		var resp struct {
			Data struct {
				ID int64 `json:"id"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &resp))
		return resp.Data.ID
	}

	// 1. Account duplicate retry with same Idempotency-Key returns same ID (no second copy)
	wAcc1 := dupAccReq("1", "idem-acc-same")
	require.Equal(t, http.StatusOK, wAcc1.Code)
	accID1 := parseID(t, wAcc1.Body.Bytes())
	require.Equal(t, int64(11), accID1)

	wAcc2 := dupAccReq("1", "idem-acc-same")
	require.Equal(t, http.StatusOK, wAcc2.Code)
	require.Equal(t, accID1, parseID(t, wAcc2.Body.Bytes()))
	require.Len(t, accRepo.accounts, 3, "retry must not create a second duplicate account")

	// Same key against a different source ID must NOT collide
	wAccOther := dupAccReq("2", "idem-acc-same")
	require.Equal(t, http.StatusOK, wAccOther.Code)
	require.Equal(t, int64(12), parseID(t, wAccOther.Body.Bytes()))

	// Invalid Idempotency-Key rejected with 400
	wAccInvalid := dupAccReq("1", "bad\x00key")
	require.Equal(t, http.StatusBadRequest, wAccInvalid.Code)

	// 2. Group duplicate retry with same Idempotency-Key returns same ID (no second copy)
	wGrp1 := dupGrpReq("1", "idem-grp-same")
	require.Equal(t, http.StatusOK, wGrp1.Code)
	grpID1 := parseID(t, wGrp1.Body.Bytes())
	require.Equal(t, int64(11), grpID1)

	wGrp2 := dupGrpReq("1", "idem-grp-same")
	require.Equal(t, http.StatusOK, wGrp2.Code)
	require.Equal(t, grpID1, parseID(t, wGrp2.Body.Bytes()))
	require.Len(t, grpRepo.groups, 3, "retry must not create a second duplicate group")

	// Same key against a different source ID creates a separate copy
	wGrpOther := dupGrpReq("2", "idem-grp-same")
	require.Equal(t, http.StatusOK, wGrpOther.Code)
	require.Equal(t, int64(12), parseID(t, wGrpOther.Body.Bytes()))

	// 3. Coordinator replay + store-unavailable recovery paths
	coordRepo := newUserMemoryIdempotencyRepoStub()
	service.SetDefaultIdempotencyCoordinator(service.NewIdempotencyCoordinator(coordRepo, service.DefaultIdempotencyConfig()))
	wCoord1 := dupAccReq("1", "idem-acc-coord")
	require.Equal(t, http.StatusOK, wCoord1.Code)
	coordAccID := parseID(t, wCoord1.Body.Bytes())
	require.Empty(t, wCoord1.Header().Get("X-Idempotency-Replayed"))

	wCoord2 := dupAccReq("1", "idem-acc-coord")
	require.Equal(t, http.StatusOK, wCoord2.Code)
	require.Equal(t, "true", wCoord2.Header().Get("X-Idempotency-Replayed"))
	require.Equal(t, coordAccID, parseID(t, wCoord2.Body.Bytes()))

	// Store unavailable falls back to DB-level duplicate_operation_id recovery
	service.SetDefaultIdempotencyCoordinator(service.NewIdempotencyCoordinator(userStoreUnavailableRepoStub{}, service.DefaultIdempotencyConfig()))
	wRecover := dupAccReq("1", "idem-acc-coord")
	require.Equal(t, http.StatusOK, wRecover.Code)
	require.Equal(t, "true", wRecover.Header().Get("X-Idempotency-Recovered"))
	require.Equal(t, coordAccID, parseID(t, wRecover.Body.Bytes()))
	service.SetDefaultIdempotencyCoordinator(nil)

	// 4. BatchUsers binds, sanitizes, and audits reason
	subRepo.auditLogs = nil
	wBatch := runSubsiteHandlerReq(h.BatchUsers, sub, http.MethodPost, "/api/v1/subsite-admin/users/batch", map[string]any{
		"ids":    []int64{101},
		"action": "disable",
		"reason": "  chargeback\x00abuse  ",
	})
	require.Equal(t, http.StatusOK, wBatch.Code)
	require.Len(t, subRepo.auditLogs, 1)
	require.Equal(t, "chargebackabuse", subRepo.auditLogs[0].DetailJSON["reason"])
}

func ptrSubsiteString(s string) *string { return &s }
