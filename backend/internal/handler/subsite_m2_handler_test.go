//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type m2HandlerChannelRepo struct {
	mu       sync.Mutex
	channels map[int64]*service.Channel
	nextID   int64
}

func newM2HandlerChannelRepo() *m2HandlerChannelRepo {
	return &m2HandlerChannelRepo{
		channels: make(map[int64]*service.Channel),
		nextID:   1,
	}
}

func m2SameSubsite(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a != nil && b != nil {
		return *a == *b
	}
	return false
}

func (r *m2HandlerChannelRepo) Create(_ context.Context, ch *service.Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	ch.CreatedAt = now
	ch.UpdatedAt = now
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]service.ChannelModelPricing(nil), ch.ModelPricing...)
	r.channels[ch.ID] = &cp
	return nil
}

func (r *m2HandlerChannelRepo) GetByID(_ context.Context, id int64) (*service.Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok {
		return nil, service.ErrChannelNotFound
	}
	cp := *ch
	return &cp, nil
}

func (r *m2HandlerChannelRepo) GetByIDForScope(_ context.Context, id int64, subsiteID *int64) (*service.Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !m2SameSubsite(ch.SubsiteID, subsiteID) {
		return nil, service.ErrChannelNotFound
	}
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]service.ChannelModelPricing(nil), ch.ModelPricing...)
	return &cp, nil
}

func (r *m2HandlerChannelRepo) Update(_ context.Context, ch *service.Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.channels[ch.ID]; !ok {
		return service.ErrChannelNotFound
	}
	ch.UpdatedAt = time.Now().UTC()
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]service.ChannelModelPricing(nil), ch.ModelPricing...)
	r.channels[ch.ID] = &cp
	return nil
}

func (r *m2HandlerChannelRepo) UpdateStatusForScope(_ context.Context, id int64, subsiteID *int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !m2SameSubsite(ch.SubsiteID, subsiteID) {
		return service.ErrChannelNotFound
	}
	ch.Status = status
	ch.UpdatedAt = time.Now().UTC()
	return nil
}

func (r *m2HandlerChannelRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.channels, id)
	return nil
}

func (r *m2HandlerChannelRepo) DeleteForScope(_ context.Context, id int64, subsiteID *int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !m2SameSubsite(ch.SubsiteID, subsiteID) {
		return service.ErrChannelNotFound
	}
	delete(r.channels, id)
	return nil
}

func (r *m2HandlerChannelRepo) List(_ context.Context, params pagination.PaginationParams, _, _ string) ([]service.Channel, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *m2HandlerChannelRepo) ListByScope(_ context.Context, subsiteID *int64, params pagination.PaginationParams, _, _ string) ([]service.Channel, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.Channel
	for _, ch := range r.channels {
		if m2SameSubsite(ch.SubsiteID, subsiteID) {
			out = append(out, *ch)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *m2HandlerChannelRepo) ListAll(_ context.Context) ([]service.Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Channel, 0, len(r.channels))
	for _, ch := range r.channels {
		out = append(out, *ch)
	}
	return out, nil
}

func (r *m2HandlerChannelRepo) ExistsByName(_ context.Context, _ string) (bool, error) {
	return false, nil
}
func (r *m2HandlerChannelRepo) ExistsByNameExcluding(_ context.Context, _ string, _ int64) (bool, error) {
	return false, nil
}
func (r *m2HandlerChannelRepo) ExistsByNameInScope(_ context.Context, subsiteID *int64, name string, excludeID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if m2SameSubsite(ch.SubsiteID, subsiteID) && ch.ID != excludeID && ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}
func (r *m2HandlerChannelRepo) GetGroupIDs(_ context.Context, channelID int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		return append([]int64(nil), ch.GroupIDs...), nil
	}
	return nil, nil
}
func (r *m2HandlerChannelRepo) SetGroupIDs(_ context.Context, _ int64, _ []int64) error { return nil }
func (r *m2HandlerChannelRepo) GetChannelIDByGroupID(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}
func (r *m2HandlerChannelRepo) GetGroupsInOtherChannels(_ context.Context, _ int64, _ []int64) ([]int64, error) {
	return nil, nil
}
func (r *m2HandlerChannelRepo) GetGroupPlatforms(_ context.Context, groupIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(groupIDs))
	for _, gid := range groupIDs {
		out[gid] = service.PlatformOpenAI
	}
	return out, nil
}
func (r *m2HandlerChannelRepo) ListModelPricing(_ context.Context, _ int64) ([]service.ChannelModelPricing, error) {
	return nil, nil
}
func (r *m2HandlerChannelRepo) CreateModelPricing(_ context.Context, _ *service.ChannelModelPricing) error {
	return nil
}
func (r *m2HandlerChannelRepo) UpdateModelPricing(_ context.Context, _ *service.ChannelModelPricing) error {
	return nil
}
func (r *m2HandlerChannelRepo) DeleteModelPricing(_ context.Context, _ int64) error { return nil }
func (r *m2HandlerChannelRepo) ReplaceModelPricing(_ context.Context, _ int64, _ []service.ChannelModelPricing) error {
	return nil
}

type m2HandlerMonitorRepo struct {
	mu         sync.Mutex
	lastFilter service.ChannelMonitorV2Filter
	lastAdmin  bool
	cfg        service.ChannelMonitorV2Config
}

func (r *m2HandlerMonitorRepo) GetConfig(context.Context) (*service.ChannelMonitorV2Config, error) {
	cp := r.cfg
	return &cp, nil
}
func (r *m2HandlerMonitorRepo) UpdateConfig(context.Context, service.ChannelMonitorV2Config, int) (*service.ChannelMonitorV2Config, error) {
	return nil, nil
}
func (r *m2HandlerMonitorRepo) GetDimensions(_ context.Context, filter service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config) (*service.ChannelMonitorV2Dimensions, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	return &service.ChannelMonitorV2Dimensions{}, nil
}
func (r *m2HandlerMonitorRepo) GetSnapshot(_ context.Context, filter service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, admin bool) (*service.ChannelMonitorV2Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	r.lastAdmin = admin
	cp := r.cfg
	cp.Platforms = append([]service.ChannelMonitorV2PlatformConfig(nil), r.cfg.Platforms...)
	for i := range cp.Platforms {
		cp.Platforms[i].Models = append([]string(nil), r.cfg.Platforms[i].Models...)
	}
	return &service.ChannelMonitorV2Snapshot{Config: cp, Trend: []service.ChannelMonitorV2TrendPoint{}}, nil
}
func (r *m2HandlerMonitorRepo) GetModels(_ context.Context, filter service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, admin bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2ModelRow], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	r.lastAdmin = admin
	return &service.ChannelMonitorV2List[service.ChannelMonitorV2ModelRow]{Items: []service.ChannelMonitorV2ModelRow{}}, nil
}
func (r *m2HandlerMonitorRepo) GetMatrix(_ context.Context, filter service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, groupBy service.ChannelMonitorV2GroupBy, admin bool) (*service.ChannelMonitorV2Matrix, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	r.lastAdmin = admin
	return &service.ChannelMonitorV2Matrix{GroupBy: groupBy, Items: []service.ChannelMonitorV2MatrixRow{}}, nil
}
func (r *m2HandlerMonitorRepo) GetErrors(_ context.Context, filter service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, admin bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2ErrorRow], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	r.lastAdmin = admin
	return &service.ChannelMonitorV2List[service.ChannelMonitorV2ErrorRow]{Items: []service.ChannelMonitorV2ErrorRow{}}, nil
}
func (r *m2HandlerMonitorRepo) GetUsers(_ context.Context, filter service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, _ int64, admin bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2UserRow], error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	r.lastAdmin = admin
	return &service.ChannelMonitorV2List[service.ChannelMonitorV2UserRow]{Items: []service.ChannelMonitorV2UserRow{}}, nil
}
func (r *m2HandlerMonitorRepo) GetAggregationWatermark(context.Context) (*service.ChannelMonitorV2AggregationWatermark, error) {
	return &service.ChannelMonitorV2AggregationWatermark{}, nil
}
func (r *m2HandlerMonitorRepo) RecomputeRange(context.Context, time.Time, time.Time) error {
	return nil
}
func (r *m2HandlerMonitorRepo) RecomputeLiveRange(context.Context, time.Time, time.Time) error {
	return nil
}
func (r *m2HandlerMonitorRepo) PruneRetention(context.Context, time.Time) (service.ChannelMonitorV2PruneResult, error) {
	return service.ChannelMonitorV2PruneResult{}, nil
}

type m2HandlerAccountRepo struct {
	*r1r2HandlerAccountRepo
}

func cloneM2HandlerAccount(a *service.Account) *service.Account {
	if a == nil {
		return nil
	}
	cp := *a
	if a.SubsiteID != nil {
		v := *a.SubsiteID
		cp.SubsiteID = &v
	}
	if a.RateMultiplier != nil {
		v := *a.RateMultiplier
		cp.RateMultiplier = &v
	}
	if a.Credentials != nil {
		creds := make(map[string]any, len(a.Credentials))
		for k, v := range a.Credentials {
			creds[k] = v
		}
		cp.Credentials = creds
	}
	if a.Extra != nil {
		extra := make(map[string]any, len(a.Extra))
		for k, v := range a.Extra {
			extra[k] = v
		}
		cp.Extra = extra
	}
	return &cp
}

func (r *m2HandlerAccountRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	acc, err := r.r1r2HandlerAccountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return cloneM2HandlerAccount(acc), nil
}

func (r *m2HandlerAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		if acc, ok := r.accounts[id]; ok && acc != nil {
			out = append(out, cloneM2HandlerAccount(acc))
		}
	}
	return out, nil
}

func (r *m2HandlerAccountRepo) GetByIDForSubsite(ctx context.Context, id, subsiteID int64) (*service.Account, error) {
	acc, err := r.r1r2HandlerAccountRepo.GetByIDForSubsite(ctx, id, subsiteID)
	if err != nil {
		return nil, err
	}
	return cloneM2HandlerAccount(acc), nil
}

func (r *m2HandlerAccountRepo) ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]service.Account, *pagination.PaginationResult, error) {
	if subsiteID != nil {
		return r.ListBySubsiteID(ctx, *subsiteID, params, platform, accountType, status, search)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Account, 0)
	for _, a := range r.accounts {
		if a.SubsiteID != nil {
			out = append(out, *cloneM2HandlerAccount(a))
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

type m2HandlerGroupRepo struct {
	*r1r2HandlerGroupRepo
}

func (r *m2HandlerGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

func (r *m2HandlerGroupRepo) ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, status, search string) ([]service.Group, *pagination.PaginationResult, error) {
	if subsiteID != nil {
		return r.ListBySubsiteID(ctx, *subsiteID, params, platform, status, search)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *m2HandlerGroupRepo) ListSelfOperatedActiveBySubsite(_ context.Context, subsiteID int64) ([]service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID && g.Status == service.StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *m2HandlerAccountRepo) Update(_ context.Context, acc *service.Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[acc.ID] = cloneM2HandlerAccount(acc)
	return nil
}

func (r *m2HandlerAccountRepo) UpdateWithAccountBillingSettings(
	_ context.Context,
	account *service.Account,
	probeEnabled *bool,
	rateSyncEnabled *bool,
	rateMultiplier *float64,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.accounts[account.ID]
	if cur == nil {
		return service.ErrAccountNotFound
	}
	cp := cloneM2HandlerAccount(account)
	if cp.Extra == nil {
		cp.Extra = make(map[string]any)
	}
	if probeEnabled != nil {
		cp.Extra[service.UpstreamBillingProbeEnabledExtraKey] = *probeEnabled
	}
	if rateSyncEnabled != nil {
		cp.Extra[service.UpstreamBillingRateSyncEnabledExtraKey] = *rateSyncEnabled
	}
	if rateMultiplier != nil {
		v := *rateMultiplier
		cp.RateMultiplier = &v
	} else if cur.RateMultiplier != nil {
		v := *cur.RateMultiplier
		cp.RateMultiplier = &v
	}
	r.accounts[account.ID] = cp
	return nil
}

func (r *m2HandlerAccountRepo) UpdateUpstreamBillingProbeSnapshot(
	_ context.Context,
	expected *service.Account,
	snapshot *service.UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc := r.accounts[expected.ID]
	if acc == nil || acc.Platform != expected.Platform || acc.Type != expected.Type {
		return service.ErrUpstreamBillingProbeIdentityChanged
	}
	if snapshot != nil && snapshot.Status == service.UpstreamBillingProbeStatusOK && rateMultiplier != nil && acc.BillingRateMultiplier() != expected.BillingRateMultiplier() {
		return service.ErrUpstreamBillingProbeIdentityChanged
	}
	if acc.Extra == nil {
		acc.Extra = make(map[string]any)
	}
	acc.Extra[service.UpstreamBillingProbeExtraKey] = snapshot
	if snapshot != nil && snapshot.Status == service.UpstreamBillingProbeStatusOK && rateMultiplier != nil {
		if syncOn, ok := acc.Extra[service.UpstreamBillingRateSyncEnabledExtraKey].(bool); ok && syncOn {
			v := *rateMultiplier
			acc.RateMultiplier = &v
		}
	}
	return nil
}

type m2HandlerHTTPUpstream struct {
	calls atomic.Int64
	do    func(*http.Request) (*http.Response, error)
}

func (u *m2HandlerHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
	if u.do != nil {
		return u.do(req)
	}
	return &http.Response{
		StatusCode: http.StatusInternalServerError,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("")),
	}, nil
}

func (u *m2HandlerHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func newM2TestHandlerEnv(t *testing.T) (*SubsiteAdminHandler, *service.Subsite, *m2HandlerAccountRepo, *m2HandlerGroupRepo, *m2HandlerChannelRepo, *m2HandlerMonitorRepo, *m2HandlerHTTPUpstream) {
	t.Helper()
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(false))
	service.SetAccountTestAllowPrivateTargetsForTest(false)
	t.Cleanup(func() { service.SetAccountTestAllowPrivateTargetsForTest(false) })

	subID := int64(77)
	otherSubID := int64(88)
	subsite := &service.Subsite{ID: subID, OwnerUserID: 101, Status: service.SubsiteStatusActive, SiteName: "Sub77"}
	otherSubsite := &service.Subsite{ID: otherSubID, OwnerUserID: 202, Status: service.SubsiteStatusActive, SiteName: "Sub88"}

	subRepo := newR1R2HandlerSubsiteRepo()
	subRepo.subsites[subID] = subsite
	subRepo.subsites[otherSubID] = otherSubsite
	subSvc := service.NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	accRepo := &m2HandlerAccountRepo{
		r1r2HandlerAccountRepo: &r1r2HandlerAccountRepo{accounts: map[int64]*service.Account{
			10: {ID: 10, SubsiteID: &subID, Name: "OwnedAcc", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "test-key-must-not-leak"}},
			20: {ID: 20, SubsiteID: &otherSubID, Name: "OtherAcc", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true},
			30: {ID: 30, SubsiteID: nil, Name: "MainAcc", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true},
		}},
	}
	grpRepo := &m2HandlerGroupRepo{
		r1r2HandlerGroupRepo: &r1r2HandlerGroupRepo{groups: map[int64]*service.Group{
			1:   {ID: 1, SubsiteID: nil, Name: "MainGrp", Platform: service.PlatformOpenAI, Status: service.StatusActive},
			101: {ID: 101, SubsiteID: &subID, Name: "OwnedGrp101", Platform: service.PlatformOpenAI, Status: service.StatusActive},
			201: {ID: 201, SubsiteID: &otherSubID, Name: "OtherGrp201", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		}},
	}

	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	testUpstream := &m2HandlerHTTPUpstream{}
	testSvc := service.NewAccountTestService(accRepo, nil, nil, nil, nil, testUpstream, &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true},
		},
	}, nil)
	probeSvc := service.NewUpstreamBillingProbeService(accRepo, testSvc, nil)
	consoleSvc.SetSelfOperatedR4Deps(testSvc, probeSvc, nil)

	chRepo := newM2HandlerChannelRepo()
	chSvc := service.NewChannelService(chRepo, grpRepo, nil, nil, nil)
	chSvc.SetAccountRepository(accRepo)

	updatedBy := int64(1)
	monRepo := &m2HandlerMonitorRepo{
		cfg: service.ChannelMonitorV2Config{
			Version:                2,
			Enabled:                true,
			RefreshIntervalSeconds: 60,
			GroupIDs:               []int64{1},
			IgnoredErrorCategories: []string{"client_cancelled"},
			UpdatedBy:              &updatedBy,
			Platforms:              []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true, Models: []string{"main-secret-model"}}},
		},
	}
	monSvc := service.NewChannelMonitorV2Service(monRepo)

	h := NewSubsiteAdminHandler(consoleSvc)
	h.SetChannelDeps(chSvc, nil, nil)
	h.SetChannelMonitorV2Deps(monSvc, nil)

	return h, subsite, accRepo, grpRepo, chRepo, monRepo, testUpstream
}

func makeSubsiteGinCtx(method, target string, body any, subsite *service.Subsite, actorID int64) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.Request = req
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: actorID})
	return c, w
}

func TestSubsiteHandlerM2_R4EndpointsIsolationAndETag(t *testing.T) {
	h, subsite, accRepo, _, _, _, testUpstream := newM2TestHandlerEnv(t)

	// 1. TestSelfOperatedAccount rejects cross-subsite account before writing SSE headers.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/20/test", map[string]any{}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "20"}}
	h.TestSelfOperatedAccount(c)
	require.NotEqual(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Header().Get("Content-Type"), "text/event-stream")

	// 2. GetSelfOperatedAccountModels returns 200 for owned account, 404/403 for unowned.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/accounts/10/models", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "10"}}
	h.GetSelfOperatedAccountModels(c)
	require.Equal(t, http.StatusOK, w.Code)

	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/accounts/20/models", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "20"}}
	h.GetSelfOperatedAccountModels(c)
	require.NotEqual(t, http.StatusOK, w.Code)

	// 3. SyncSelfOperatedAccountUpstreamModelsPreview sets SkipAudit and rejects private IP before outbound dial.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/models/sync-upstream-preview", map[string]any{
		"platform": "openai",
		"type":     "apikey",
		"base_url": "http://127.0.0.1:8080/v1",
		"api_key":  "test-key-must-not-leak",
	}, subsite, 101)
	h.SyncSelfOperatedAccountUpstreamModelsPreview(c)
	require.True(t, middleware2.IsAuditSkipped(c))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "SUBSITE_ACCOUNT_SSRF_REJECTED")
	require.Zero(t, testUpstream.calls.Load(), "SSRF-rejected preview must not issue outbound HTTP requests")

	// Finding 7: cleartext http:// public target is also rejected before outbound dial.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/models/sync-upstream-preview", map[string]any{
		"platform": "openai",
		"type":     "apikey",
		"base_url": "http://93.184.216.34/v1",
		"api_key":  "test-key-must-not-leak",
	}, subsite, 101)
	h.SyncSelfOperatedAccountUpstreamModelsPreview(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "SUBSITE_ACCOUNT_SSRF_REJECTED")
	require.Zero(t, testUpstream.calls.Load(), "cleartext http preview must not transmit credentials")

	// 4. GetSelfOperatedAccountUpstreamBillingRates returns ONLY subsite 77 accounts + supports ETag 304.
	accRepo.accounts[10].Extra = map[string]any{
		service.UpstreamBillingProbeExtraKey: map[string]any{"status": "ok"},
	}
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/accounts/upstream-billing-rates", nil, subsite, 101)
	h.GetSelfOperatedAccountUpstreamBillingRates(c)
	require.Equal(t, http.StatusOK, w.Code)
	etag := w.Header().Get("ETag")
	require.NotEmpty(t, etag)
	require.Contains(t, w.Body.String(), `"account_id":10`)
	require.NotContains(t, w.Body.String(), `"account_id":20`)
	require.NotContains(t, w.Body.String(), `"account_id":30`)

	r := gin.New()
	r.GET("/subsite-admin/self-operated/accounts/upstream-billing-rates", func(c *gin.Context) {
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 101})
		h.GetSelfOperatedAccountUpstreamBillingRates(c)
	})
	w304 := httptest.NewRecorder()
	req304 := httptest.NewRequest(http.MethodGet, "/subsite-admin/self-operated/accounts/upstream-billing-rates", nil)
	req304.Header.Set("If-None-Match", etag)
	r.ServeHTTP(w304, req304)
	require.Equal(t, http.StatusNotModified, w304.Code)
	require.Empty(t, w304.Body.String())
}

func TestSubsiteHandlerM2_SelfOperatedChannelCRUDAndIsolation(t *testing.T) {
	h, subsite, _, _, chRepo, _, _ := newM2TestHandlerEnv(t)
	otherSubID := int64(88)
	chRepo.channels[99] = &service.Channel{ID: 99, SubsiteID: &otherSubID, Name: "OtherSubChannel", Status: service.StatusActive}

	// 1. Create channel with peak/valley time_pricing succeeds and strips features_config.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/channels", map[string]any{
		"name":            "DeepSeek Peak",
		"description":     "<script>alert(1)</script>Peak channel",
		"group_ids":       []int64{101},
		"features_config": map[string]any{"web_search_emulation": true},
		"model_pricing": []map[string]any{{
			"platform":     "openai",
			"models":       []string{"deepseek-chat"},
			"billing_mode": "token",
			"input_price":  0.000002,
			"output_price": 0.000008,
			"time_pricing": map[string]any{
				"timezone": "Asia/Shanghai",
				"periods": []map[string]any{{
					"start_time": "00:30",
					"end_time":   "08:30",
					"multiplier": 0.5,
				}},
			},
		}},
	}, subsite, 101)
	h.CreateSelfOperatedChannel(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "DeepSeek Peak")
	require.Contains(t, w.Body.String(), `"multiplier":0.5`)
	require.NotContains(t, w.Body.String(), "web_search_emulation")
	require.NotContains(t, w.Body.String(), "<script>")

	// 2. Cross-subsite group rejected.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/channels", map[string]any{
		"name":      "BadGroupChannel",
		"group_ids": []int64{201},
	}, subsite, 101)
	h.CreateSelfOperatedChannel(c)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 3. List returns only subsite 77 channels.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/channels", nil, subsite, 101)
	h.ListSelfOperatedChannels(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "DeepSeek Peak")
	require.NotContains(t, w.Body.String(), "OtherSubChannel")

	// 4. Get/Delete cross-subsite channel returns 404.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/channels/99", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "99"}}
	h.GetSelfOperatedChannel(c)
	require.Equal(t, http.StatusNotFound, w.Code)

	c, w = makeSubsiteGinCtx(http.MethodDelete, "/subsite-admin/self-operated/channels/99", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "99"}}
	h.DeleteSelfOperatedChannel(c)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestSubsiteHandlerM2_SelfOperatedChannelMonitorV2Isolation(t *testing.T) {
	h, subsite, _, _, _, monRepo, _ := newM2TestHandlerEnv(t)

	// 1. Snapshot forces SubsiteID, BypassGlobalGroupFilter, AllowedGroupIDs=[101] and redacts main-site config.
	c, w := makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/channel-monitor-v2/snapshot", nil, subsite, 101)
	h.GetSelfOperatedChannelMonitorSnapshot(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, monRepo.lastFilter.RestrictGroups)
	require.True(t, monRepo.lastFilter.BypassGlobalGroupFilter)
	require.Equal(t, []int64{101}, monRepo.lastFilter.AllowedGroupIDs)
	require.NotNil(t, monRepo.lastFilter.SubsiteID)
	require.Equal(t, subsite.ID, *monRepo.lastFilter.SubsiteID)
	require.NotContains(t, w.Body.String(), "main-secret-model")
	require.NotContains(t, w.Body.String(), "client_cancelled")
	require.NotContains(t, w.Body.String(), `"updated_by":1`)

	// 2. Users endpoint sets SubsiteID and AllowedGroupIDs.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/channel-monitor-v2/users", nil, subsite, 101)
	h.GetSelfOperatedChannelMonitorUsers(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, monRepo.lastFilter.SubsiteID)
	require.Equal(t, subsite.ID, *monRepo.lastFilter.SubsiteID)
	require.True(t, monRepo.lastFilter.BypassGlobalGroupFilter)

	// 3. QualityEvents rejects unowned group_id=201.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/channel-monitor-v2/quality-events?group_id=201", nil, subsite, 101)
	h.GetSelfOperatedChannelMonitorQualityEvents(c)
	require.NotEqual(t, http.StatusOK, w.Code)
}

func TestSubsiteHandlerM2_UpdateAccountRateSyncAndBillingProbeAnomalyOverride(t *testing.T) {
	h, subsite, accRepo, _, _, _, testUpstream := newM2TestHandlerEnv(t)
	subID := subsite.ID

	initialRate := 1.0
	accRepo.accounts[10].RateMultiplier = &initialRate
	accRepo.accounts[10].Credentials["base_url"] = "https://93.184.216.34"
	accRepo.accounts[10].Extra = map[string]any{
		service.UpstreamBillingProbeEnabledExtraKey:    true,
		service.UpstreamBillingRateSyncEnabledExtraKey: true,
	}

	// 1. Updating rate_multiplier alone while rate_sync_enabled==true returns 409 conflict.
	c, w := makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/10", map[string]any{
		"rate_multiplier": 2.5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "10"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "UPSTREAM_BILLING_RATE_SYNC_CONFLICT")
	require.Equal(t, 1.0, *accRepo.accounts[10].RateMultiplier)

	// 2. Atomically disabling rate_sync_enabled alongside rate_multiplier succeeds with 200.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/10", map[string]any{
		"rate_sync_enabled": false,
		"rate_multiplier":   2.5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "10"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, accRepo.accounts[10].RateMultiplier)
	require.Equal(t, 2.5, *accRepo.accounts[10].RateMultiplier)
	require.Equal(t, false, accRepo.accounts[10].Extra[service.UpstreamBillingRateSyncEnabledExtraKey])
	require.Equal(t, true, accRepo.accounts[10].Extra[service.UpstreamBillingProbeEnabledExtraKey])

	// 3. ProbeSelfOperatedAccountUpstreamBilling honors confirm_rate_anomaly (and ignores confirm_override).
	lowRate := 0.25
	accRepo.accounts[11] = &service.Account{
		ID:             11,
		SubsiteID:      &subID,
		Name:           "ProbeAccount",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Status:         service.StatusActive,
		Schedulable:    true,
		Concurrency:    2,
		RateMultiplier: &lowRate,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://93.184.216.34"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	upstreamRate := 0.8
	testUpstream.do = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{
					"object":"sub2api.key_billing",
					"schema_version":1,
					"billing_scope":"token",
					"group_rate_multiplier":%.4f,
					"resolved_rate_multiplier":%.4f,
					"peak_rate_enabled":false,
					"effective_rate_multiplier":%.4f,
					"observed_at":"2026-12-03T01:00:00Z"
				}`, upstreamRate, upstreamRate, upstreamRate))),
			}, nil
		}
		if strings.HasSuffix(req.URL.Path, "/v1/usage") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"isValid":true,"remaining":5,"unit":"USD","balance":5}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	}

	// confirm_override must NOT override spike protection (0.25 -> 0.8 = 3.2x).
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/11/upstream-billing-probe", map[string]any{
		"confirm_override": true,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "11"}}
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rate_sync_rejected_reason":"spike_too_high"`)
	require.Equal(t, 0.25, *accRepo.accounts[11].RateMultiplier)

	// Wire step-up dependencies with a valid subsite owner TOTP grant so the anomaly
	// confirmation validation/persistence cases below execute past the step-up gate.
	ownerUser := &service.User{ID: 101, Role: service.RoleUser, Status: service.StatusActive, TotpEnabled: true}
	ownerUserRepo := &twoFactorGrantUserRepo{user: ownerUser}
	stepUpCache := &teamHandlerTotpStoreStub{}
	h.SetStepUpDependencies(
		service.NewTotpService(ownerUserRepo, nil, stepUpCache, nil, nil, nil),
		service.NewUserService(ownerUserRepo, nil, nil, nil),
	)
	grantStepUp := func(ctx *gin.Context) {
		ctx.Set(middleware2.ContextKeySessionID, "subsite-owner-session")
		require.NoError(t, stepUpCache.SetStepUpGrant(
			context.Background(),
			101,
			middleware2.StepUpSessionKey(ctx, 101),
			service.FactorTOTP,
			4*time.Minute,
		))
	}

	// #17: confirm_rate_anomaly: true WITHOUT expected_rate_multiplier MUST fail 400 BadRequest.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/11/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly": true,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "11"}}
	grantStepUp(c)
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "EXPECTED_RATE_MULTIPLIER_REQUIRED")
	require.Equal(t, 0.25, *accRepo.accounts[11].RateMultiplier)

	// #17: confirm_rate_anomaly: true with <=0 expected_rate_multiplier MUST fail 400 BadRequest.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/11/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly":     true,
		"expected_rate_multiplier": 0,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "11"}}
	grantStepUp(c)
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "EXPECTED_RATE_MULTIPLIER_REQUIRED")

	// #17: if freshly probed upstream rate changed (0.8 -> 1.5) from expected_rate_multiplier (0.8),
	// DO NOT write it; return confirmed_rate_changed with fresh candidate 1.5.
	upstreamRate = 1.5
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/11/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly":     true,
		"expected_rate_multiplier": 0.8,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "11"}}
	grantStepUp(c)
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rate_sync_rejected_reason":"confirmed_rate_changed"`)
	require.Contains(t, w.Body.String(), `"rate_sync_rejected_value":1.5`)
	require.Equal(t, 0.25, *accRepo.accounts[11].RateMultiplier)

	// #17: confirming the fresh candidate rate (1.5) applies it cleanly.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/11/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly":     true,
		"expected_rate_multiplier": 1.5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "11"}}
	grantStepUp(c)
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), `"rate_sync_rejected_reason"`)
	require.Contains(t, w.Body.String(), `"synced_rate_multiplier":1.5`)
	require.Equal(t, 1.5, *accRepo.accounts[11].RateMultiplier)
}

func TestSubsiteHandlerM2_SelfOperatedUpstreamBalanceProbeAndIsolation(t *testing.T) {
	h, subsite, accRepo, _, _, _, testUpstream := newM2TestHandlerEnv(t)
	subID := subsite.ID

	// Owned New API style account (/v1/sub2api/billing 404, /api/usage/token/ returns balance).
	accRepo.accounts[12] = &service.Account{
		ID:          12,
		SubsiteID:   &subID,
		Name:        "OwnedNewAPI",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://93.184.216.34"},
		Extra:       map[string]any{service.UpstreamBillingProbeEnabledExtraKey: true},
	}
	// Owned account with private/loopback target to verify SSRF rejection.
	accRepo.accounts[13] = &service.Account{
		ID:          13,
		SubsiteID:   &subID,
		Name:        "LoopbackTarget",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://127.0.0.1/v1"},
		Extra:       map[string]any{service.UpstreamBillingProbeEnabledExtraKey: true},
	}

	testUpstream.do = func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/usage/token/":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"code":true,"data":{"object":"token_usage","name":"k","total_granted":5000000,"total_used":1000000,"total_available":4000000,"unlimited_quota":false}}`)),
			}, nil
		case "/api/status":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"success":true,"data":{"quota_per_unit":500000,"system_name":"New API"}}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}
	}

	// 1. Owned single probe fetches upstream balance and persists it into list & rates endpoints.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/12/upstream-billing-probe", map[string]any{}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "12"}}
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"upstream_kind":"newapi"`)
	require.Contains(t, w.Body.String(), `"balance":{"status":"ok"`)
	require.Contains(t, w.Body.String(), `"remaining":8`)

	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/accounts/upstream-billing-rates", nil, subsite, 101)
	h.GetSelfOperatedAccountUpstreamBillingRates(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"account_id":12`)
	require.Contains(t, w.Body.String(), `"remaining":8`)
	require.NotContains(t, w.Body.String(), `"account_id":20`)
	require.NotContains(t, w.Body.String(), `"account_id":30`)

	// 2. Cross-tenant single probe (other subsite 20 & main site 30) rejected with zero outbound HTTP.
	callsBefore := testUpstream.calls.Load()
	for _, foreignID := range []string{"20", "30"} {
		c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/"+foreignID+"/upstream-billing-probe", map[string]any{}, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: foreignID}}
		h.ProbeSelfOperatedAccountUpstreamBilling(c)
		require.NotEqual(t, http.StatusOK, w.Code)
	}
	require.Equal(t, callsBefore, testUpstream.calls.Load(), "cross-tenant balance probes must never dial upstream")

	// 3. Batch probe rejects foreign IDs while probing owned ones.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/upstream-billing-probe/batch", map[string]any{
		"account_ids": []int64{12, 20, 30},
	}, subsite, 101)
	h.ProbeSelfOperatedAccountsUpstreamBillingBatch(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"account_id":20,"error":"account not found"`)
	require.Contains(t, w.Body.String(), `"account_id":30,"error":"account not found"`)

	// 4. SSRF-unsafe loopback target records invalid_base_url with zero outbound HTTP calls.
	callsBefore = testUpstream.calls.Load()
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/13/upstream-billing-probe", map[string]any{}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "13"}}
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"last_error":"invalid_base_url"`)
	require.Equal(t, callsBefore, testUpstream.calls.Load(), "SSRF loopback balance probe must not dial upstream")
}

func TestSubsiteHandlerM2_SelfOperatedGroupImageAndVideoPricing(t *testing.T) {
	h, subsite, _, grpRepo, _, _, _ := newM2TestHandlerEnv(t)

	// 1. Create self-operated group with image & domestic video pricing fields.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/groups", map[string]any{
		"name":              "DomesticMediaGroup",
		"platform":          service.PlatformOpenAI,
		"rate_multiplier":   1.2,
		"image_price_1k":    0.03,
		"image_price_2k":    0.05,
		"image_price_4k":    0.09,
		"video_price_480p":  0.04,
		"video_price_720p":  0.07,
		"video_price_1080p": 0.12,
		"video_model_prices": map[string]map[string]float64{
			"kling-v2":                {"720p": 0.06, "1080p": 0.10},
			"doubao-seedance-1-0-pro": {"720p": 0.07, "1080p": 0.13},
		},
	}, subsite, 101)
	h.CreateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var created struct {
		Data struct {
			ID               int64                         `json:"id"`
			ImagePrice1K     *float64                      `json:"image_price_1k"`
			ImagePrice2K     *float64                      `json:"image_price_2k"`
			ImagePrice4K     *float64                      `json:"image_price_4k"`
			VideoPrice480P   *float64                      `json:"video_price_480p"`
			VideoPrice720P   *float64                      `json:"video_price_720p"`
			VideoPrice1080P  *float64                      `json:"video_price_1080p"`
			VideoModelPrices map[string]map[string]float64 `json:"video_model_prices"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotZero(t, created.Data.ID)
	require.NotNil(t, created.Data.ImagePrice1K)
	require.Equal(t, 0.03, *created.Data.ImagePrice1K)
	require.Equal(t, 0.05, *created.Data.ImagePrice2K)
	require.Equal(t, 0.09, *created.Data.ImagePrice4K)
	require.Equal(t, 0.04, *created.Data.VideoPrice480P)
	require.Equal(t, 0.07, *created.Data.VideoPrice720P)
	require.Equal(t, 0.12, *created.Data.VideoPrice1080P)
	require.Equal(t, 0.06, created.Data.VideoModelPrices["kling-v2"]["720p"])
	require.Equal(t, 0.13, created.Data.VideoModelPrices["doubao-seedance-1-0-pro"]["1080p"])

	// 2. Partial update omitting media prices leaves existing values intact; explicit null clears image_price_4k; 0 is preserved as free.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+strconv.FormatInt(created.Data.ID, 10), map[string]any{
		"image_price_1k": 0.0,
		"image_price_4k": nil,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(created.Data.ID, 10)}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	saved := grpRepo.groups[created.Data.ID]
	require.NotNil(t, saved)
	require.NotNil(t, saved.ImagePrice1K)
	require.Equal(t, 0.0, *saved.ImagePrice1K, "explicit 0 must be preserved as free")
	require.NotNil(t, saved.ImagePrice2K)
	require.Equal(t, 0.05, *saved.ImagePrice2K, "omitted field must remain unchanged")
	require.Nil(t, saved.ImagePrice4K, "explicit null must clear back to default")
	require.Equal(t, 0.07, *saved.VideoPrice720P, "omitted video price must remain unchanged")

	// 3. Reject negative video_model_prices value.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+strconv.FormatInt(created.Data.ID, 10), map[string]any{
		"video_model_prices": map[string]map[string]float64{
			"kling-v2": {"720p": -0.5},
		},
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(created.Data.ID, 10)}}
	h.UpdateSelfOperatedGroup(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 4. Cross-tenant update on main-site group (ID 301) is rejected.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/301", map[string]any{
		"image_price_1k": 0.01,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "301"}}
	h.UpdateSelfOperatedGroup(c)
	require.NotEqual(t, http.StatusOK, w.Code)
}

// M1 分站同口径回归：分站自营 upstream-billing-probe 在 confirm_rate_anomaly=true 时
// 必须强制执行 fail-closed step-up 2FA（与 SubsiteOwnerStepUpMiddleware 同口径），
// 常规探测（confirm_rate_anomaly=false/省略）仍免弹码。
func TestSubsiteHandlerM2_ProbeUpstreamBillingConfirmRateAnomalyRequiresStepUp(t *testing.T) {
	h, subsite, accRepo, _, _, _, testUpstream := newM2TestHandlerEnv(t)
	subID := subsite.ID
	lowRate := 0.25
	accRepo.accounts[15] = &service.Account{
		ID:             15,
		SubsiteID:      &subID,
		Name:           "SubsiteStepUpProbeAccount",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Status:         service.StatusActive,
		Schedulable:    true,
		Concurrency:    2,
		RateMultiplier: &lowRate,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://93.184.216.34"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	testUpstream.do = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"object":"sub2api.key_billing",
					"schema_version":1,
					"billing_scope":"token",
					"group_rate_multiplier":1.5,
					"resolved_rate_multiplier":1.5,
					"peak_rate_enabled":false,
					"effective_rate_multiplier":1.5,
					"observed_at":"2026-12-15T01:00:00Z"
				}`)),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	}

	// 1. Unwired step-up deps: confirm_rate_anomaly=true fails closed with 503 STEP_UP_UNAVAILABLE and makes 0 upstream calls.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/15/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly":     true,
		"expected_rate_multiplier": 1.5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "15"}}
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "STEP_UP_UNAVAILABLE")
	require.Zero(t, testUpstream.calls.Load())
	require.Equal(t, 0.25, *accRepo.accounts[15].RateMultiplier)

	// 2. Normal probe (confirm_rate_anomaly omitted/false) skips step-up even without a grant.
	ownerUser := &service.User{ID: 101, Role: service.RoleUser, Status: service.StatusActive, TotpEnabled: true}
	ownerUserRepo := &twoFactorGrantUserRepo{user: ownerUser}
	stepUpCache := &teamHandlerTotpStoreStub{}
	h.SetStepUpDependencies(
		service.NewTotpService(ownerUserRepo, nil, stepUpCache, nil, nil, nil),
		service.NewUserService(ownerUserRepo, nil, nil, nil),
	)
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/15/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly": false,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "15"}}
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rate_sync_rejected_reason":"spike_too_high"`)
	require.Equal(t, 0.25, *accRepo.accounts[15].RateMultiplier)

	// 3. confirm_rate_anomaly=true without step-up grant returns 403 STEP_UP_REQUIRED with zero outbound HTTP calls.
	callsBefore := testUpstream.calls.Load()
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/15/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly":     true,
		"expected_rate_multiplier": 1.5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "15"}}
	c.Set(middleware2.ContextKeySessionID, "subsite-owner-no-grant")
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
	require.Equal(t, callsBefore, testUpstream.calls.Load())
	require.Equal(t, 0.25, *accRepo.accounts[15].RateMultiplier)

	// 4. confirm_rate_anomaly=true with valid step-up grant passes gate and persists confirmed multiplier.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/accounts/15/upstream-billing-probe", map[string]any{
		"confirm_rate_anomaly":     true,
		"expected_rate_multiplier": 1.5,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "15"}}
	c.Set(middleware2.ContextKeySessionID, "subsite-owner-granted")
	require.NoError(t, stepUpCache.SetStepUpGrant(
		context.Background(),
		101,
		middleware2.StepUpSessionKey(c, 101),
		service.FactorTOTP,
		4*time.Minute,
	))
	h.ProbeSelfOperatedAccountUpstreamBilling(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"synced_rate_multiplier":1.5`)
	require.Equal(t, 1.5, *accRepo.accounts[15].RateMultiplier)
}

func TestSubsiteHandlerM2_AccountUpdateProbeIntervalsAndKeyRotationRefresh(t *testing.T) {
	h, subsite, accRepo, _, _, _, testUpstream := newM2TestHandlerEnv(t)
	subID := subsite.ID
	oldRate := 0.3
	accRepo.accounts[18] = &service.Account{
		ID:             18,
		SubsiteID:      &subID,
		Name:           "SubsiteKeyRotateAccount",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Status:         service.StatusActive,
		Schedulable:    true,
		Concurrency:    2,
		RateMultiplier: &oldRate,
		Credentials:    map[string]any{"api_key": "test-old-key-value", "base_url": "https://93.184.216.34"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	var billingProbeCalls atomic.Int32
	testUpstream.do = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
			billingProbeCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":0.4,"resolved_rate_multiplier":0.4,"peak_rate_enabled":false,"effective_rate_multiplier":0.4,"observed_at":"2026-12-16T01:00:00Z"}`)),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	}

	// 1. Out-of-bounds per-account probe interval is rejected with 400.
	c, w := makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/18", map[string]any{
		"probe_interval_minutes": 4,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "18"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 2. Valid per-account probe intervals persist cleanly and strip any forged rebaseline flag in extra.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/18", map[string]any{
		"probe_interval_minutes":         15,
		"probe_balance_interval_minutes": 45,
		"extra": map[string]any{
			service.UpstreamBillingRateSyncRebaselineExtraKey: true,
		},
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "18"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 15, accRepo.accounts[18].Extra[service.UpstreamBillingProbeIntervalMinutesExtraKey])
	require.Equal(t, 45, accRepo.accounts[18].Extra[service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey])
	require.NotContains(t, accRepo.accounts[18].Extra, service.UpstreamBillingRateSyncRebaselineExtraKey)

	// 3. Clearing interval with 0 removes the per-account override.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/18", map[string]any{
		"probe_interval_minutes": 0,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "18"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, accRepo.accounts[18].Extra, service.UpstreamBillingProbeIntervalMinutesExtraKey)
	require.Equal(t, 45, accRepo.accounts[18].Extra[service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey])

	// 4. Updating probe config endpoint also supports per-account intervals.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/18/upstream-billing-probe", map[string]any{
		"enabled":                  true,
		"interval_minutes":         12,
		"balance_interval_minutes": 20,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "18"}}
	h.SetSelfOperatedAccountUpstreamBillingProbeEnabled(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 12, accRepo.accounts[18].Extra[service.UpstreamBillingProbeIntervalMinutesExtraKey])
	require.Equal(t, 20, accRepo.accounts[18].Extra[service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey])

	// 5. Rotating api_key with skip_auto_probe=true suppresses backend background probe (frontend runs single probe).
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/18", map[string]any{
		"credentials":     map[string]any{"api_key": "test-skip-probe-key", "base_url": "https://93.184.216.34"},
		"skip_auto_probe": true,
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "18"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	time.Sleep(80 * time.Millisecond)
	require.Equal(t, int32(0), billingProbeCalls.Load(), "skip_auto_probe=true must suppress backend async probe")

	// 6. Rotating api_key without skip_auto_probe triggers immediate background probe and updates rate multiplier from 0.3 -> 0.4.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/accounts/18", map[string]any{
		"credentials": map[string]any{"api_key": "test-new-key-value", "base_url": "https://93.184.216.34"},
	}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "18"}}
	h.UpdateSelfOperatedAccount(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Eventually(t, func() bool {
		return accRepo.accounts[18].RateMultiplier != nil && math.Abs(*accRepo.accounts[18].RateMultiplier-0.4) < 1e-9
	}, 2*time.Second, 20*time.Millisecond, "rotating api_key must refresh rate_multiplier from 0.3 to 0.4")
	require.GreaterOrEqual(t, billingProbeCalls.Load(), int32(1))
}
