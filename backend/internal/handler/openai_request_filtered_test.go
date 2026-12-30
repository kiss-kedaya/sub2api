//go:build unit

package handler

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type filteredPassthroughRepo struct {
	rules []*model.ErrorPassthroughRule
}

func (r *filteredPassthroughRepo) List(context.Context) ([]*model.ErrorPassthroughRule, error) {
	return r.rules, nil
}
func (r *filteredPassthroughRepo) GetByID(context.Context, int64) (*model.ErrorPassthroughRule, error) {
	return nil, nil
}
func (r *filteredPassthroughRepo) Create(_ context.Context, rule *model.ErrorPassthroughRule) (*model.ErrorPassthroughRule, error) {
	return rule, nil
}
func (r *filteredPassthroughRepo) Update(_ context.Context, rule *model.ErrorPassthroughRule) (*model.ErrorPassthroughRule, error) {
	return rule, nil
}
func (r *filteredPassthroughRepo) Delete(context.Context, int64) error { return nil }

type filteredUserRepo struct {
	service.UserRepository
}

func (r *filteredUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	return &service.User{ID: id, Status: service.StatusActive, Balance: 100}, nil
}
func (r *filteredUserRepo) DeductBalance(_ context.Context, _ int64, _ float64) error {
	return nil
}

type filteredSettingRepo struct {
	values map[string]string
}

func (r *filteredSettingRepo) Get(_ context.Context, key string) (*service.Setting, error) {
	if v, ok := r.values[key]; ok {
		return &service.Setting{Key: key, Value: v}, nil
	}
	return nil, service.ErrSettingNotFound
}
func (r *filteredSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}
func (r *filteredSettingRepo) Set(context.Context, string, string) error { return nil }
func (r *filteredSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *filteredSettingRepo) SetMultiple(context.Context, map[string]string) error { return nil }
func (r *filteredSettingRepo) GetAll(context.Context) (map[string]string, error) {
	return maps.Clone(r.values), nil
}
func (r *filteredSettingRepo) Delete(context.Context, string) error { return nil }

func TestResponsesRequestFiltered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const filtered = filteredEnvelope
	const normal = `{"model":"gpt-5.1","input":"hello","prompt_cache_key":"shared"}`
	reply := func(status int, body string) *http.Response {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
	}
	for _, tc := range []struct {
		name   string
		want   []int64
		status int
	}{
		{"default off", []int64{1}, 400},
		{"different host", []int64{1, 4}, 200},
		{"different inner code", []int64{1}, 400},
		{"suffix", []int64{1}, 400},
		{"read error", []int64{1}, 400},
		{"source bridge", []int64{1}, 400},
		{"alternate bridge", []int64{1}, 400},
		{"stream", []int64{1, 4}, 200},
		{"structured", []int64{1, 4}, 200},
		{"repeat rejection", []int64{1, 4}, 400},
		{"budget exhausted", []int64{1}, 400},
		{"no alternate", []int64{1}, 400},
		{"passthrough account", []int64{1}, 400},
		{"non-pool alternate", []int64{1, 5}, 200},
		{"ineligible alternates", []int64{1}, 400},
		{"shared pool", []int64{1}, 400},
		{"untrusted source", []int64{1}, 400},
		{"private state", []int64{1}, 400},
		{"turn state", []int64{1}, 400},
		{"passthrough rule", []int64{1}, 422},
		{"cyber policy", []int64{1}, 400},
		{"committed", []int64{1}, 200},
		{"alternate failure", []int64{1, 4}, 502},
		{"alternate 405 no chat fallback", []int64{1, 4}, 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := []service.Account{}
			for i, host := range []string{"a.example", "A.example:8443", "untrusted.example", "b.example", "c.example"} {
				accounts = append(accounts, service.Account{
					ID: int64(i + 1), Name: host, Platform: service.PlatformOpenAI, GroupIDs: []int64{3132},
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: i + 1,
					Credentials: map[string]any{"api_key": "test", "base_url": "https://" + host, "pool_mode": true, "pool_mode_retry_count": float64(2)}})
			}
			first := reply(400, filtered)
			second := reply(200, `{"id":"resp_example","model":"gpt-5.1","object":"response","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
			body := normal
			switch tc.name {
			case "different inner code":
				first = reply(400, strings.Replace(filtered, "request_filtered", "content_filter", 1))
			case "suffix":
				first = reply(400, strings.Replace(filtered, "example123)", "example123) extra", 1))
			case "read error":
				first.Body = io.NopCloser(io.MultiReader(first.Body, iotest.ErrReader(io.ErrUnexpectedEOF)))
			case "source bridge", "alternate bridge":
				index := 0
				if tc.name == "alternate bridge" {
					index = 3
				}
				accounts[index].Extra = map[string]any{"codex_image_generation_bridge_enabled": true}
			case "structured":
				first = reply(400, `{"error":{"code":"request_filtered"}}`)
			case "repeat rejection":
				second = reply(400, filtered)
			case "alternate failure":
				second = reply(502, `{"error":{"message":"failure"}}`)
			case "alternate 405 no chat fallback":
				second = reply(405, `405 Method Not Allowed`)
				second.Header.Set("Content-Type", "text/plain")
			case "no alternate":
				accounts = accounts[:3]
			case "passthrough account":
				accounts[0].Extra = map[string]any{"openai_passthrough": true}
			case "non-pool alternate":
				delete(accounts[3].Credentials, "pool_mode")
			case "ineligible alternates":
				accounts[3].Extra = map[string]any{"openai_passthrough": true}
				accounts[4].Extra = map[string]any{"openai_responses_supported": false}
			case "private state":
				body = `{"model":"gpt-5.1","input":"hello","store":true}`
			case "cyber policy":
				first = reply(400, `{"error":{"code":"cyber_policy","message":"Request filtered"}}`)
			case "stream":
				body = `{"model":"gpt-5.1","input":"hello","stream":true}`
				second = reply(200, "data: "+`{"type":"response.completed","response":{"id":"resp_example","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`+"\n\n")
				second.Header.Set("Content-Type", "text/event-stream")
			}
			upstream := newAstraProCapturedUpstream(first, second)
			fixture := &filteredFixture{}
			sticky := tc.name == "different host" || tc.name == "repeat rejection" || tc.name == "non-pool alternate"
			if sticky {
				fixture.cache = &filteredStickyCache{account: 1}
			}
			h, repo := newRequestFilteredHandler(t, accounts, upstream, fixture)
			if tc.name == "passthrough rule" {
				respCode := 422
				msg := "mapped"
				rule := &model.ErrorPassthroughRule{
					ID:              1,
					Name:            "test-400-rule",
					Enabled:         true,
					Priority:        1,
					ErrorCodes:      []int{400},
					MatchMode:       model.MatchModeAny,
					Platforms:       []string{service.PlatformOpenAI},
					PassthroughCode: false,
					ResponseCode:    &respCode,
					PassthroughBody: false,
					CustomMessage:   &msg,
				}
				h.errorPassthroughService = service.NewErrorPassthroughService(&filteredPassthroughRepo{rules: []*model.ErrorPassthroughRule{rule}}, nil)
			}
			if tc.name == "shared pool" {
				h.cfg.RunMode = config.RunModeSimple
			}
			if tc.name == "default off" {
				h.cfg.Gateway.OpenAIRequestFilteredHosts = nil
			}
			if tc.name == "untrusted source" {
				h.cfg.Gateway.OpenAIRequestFilteredHosts = []string{"b.example", "c.example"}
			}
			if tc.name == "budget exhausted" {
				h.maxAccountSwitches = 0
			}
			c, rec := newRequestFilteredContext(t, body)
			if sticky {
				cache, ok := fixture.cache.(*filteredStickyCache)
				require.True(t, ok)
				cache.key = "openai:" + h.gatewayService.GenerateSessionHash(c, []byte(body))
				first.Body = &stickyWritebackBody{Reader: first.Body, finish: func() { cache.afterFirst = true }}
			}
			if strings.HasSuffix(tc.name, "bridge") {
				rawKey, _ := c.Get(string(middleware.ContextKeyAPIKey))
				apiKey, ok := rawKey.(*service.APIKey)
				require.True(t, ok)
				apiKey.Group.AllowImageGeneration = true
				c.Request.Header.Set("User-Agent", "codex_cli_rs/0.112.0")
			}
			if tc.name == "turn state" {
				c.Request.Header.Set("X-Codex-Turn-State", "opaque")
			}
			if tc.name == "committed" {
				service.MarkResponseCommitted(c)
				c.String(200, "done")
			}
			h.Responses(c)
			urls, ids, bodies := upstream.snapshot()
			require.Equal(t, tc.want, ids, rec.Body.String())
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			if len(ids) == 2 {
				target := "https://b.example/v1/responses"
				if tc.name == "non-pool alternate" {
					target = "https://c.example/v1/responses"
				}
				require.Equal(t, []string{"https://a.example/v1/responses", target}, urls)
				for _, b := range bodies {
					require.Equal(t, "gpt-5.1", gjson.GetBytes(b, "model").String())
				}
			}
			if tc.name == "committed" {
				require.Equal(t, "done", rec.Body.String())
			}
			if tc.name == "repeat rejection" || tc.name == "budget exhausted" || tc.name == "no alternate" {
				require.Equal(t, "request_filtered", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
			}
			if tc.status == 200 && tc.name != "committed" {
				require.Contains(t, rec.Body.String(), "resp_example")
				require.NotContains(t, rec.Body.String(), "request_filtered")
			}
			if tc.name == "source bridge" {
				require.Contains(t, string(bodies[0]), "image_generation")
			}
			if tc.name == "alternate bridge" {
				require.NotContains(t, string(bodies[0]), "image_generation")
				require.Equal(t, "request_filtered", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
			}
			if sticky {
				cache, ok := fixture.cache.(*filteredStickyCache)
				require.True(t, ok)
				require.Positive(t, cache.lookups)
				require.True(t, cache.afterFirst)
				require.Zero(t, cache.lateAccesses)
				require.Equal(t, int64(1), cache.account)
				cache.afterFirst = false
				cache.lookups = 0
				if tc.status == 200 {
					require.Len(t, fixture.logs.created, 1)
					require.Equal(t, ids[1], (<-fixture.logs.created).AccountID)
				} else {
					require.Empty(t, fixture.logs.created)
				}
				other, _ := newRequestFilteredContext(t, normal)
				other.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 101})
				rawKey, _ := other.Get(string(middleware.ContextKeyAPIKey))
				otherKey, ok := rawKey.(*service.APIKey)
				require.True(t, ok)
				otherKey.User.ID = 101
				otherKey.ID = 102
				upstream.answers = []*http.Response{astra200()}
				h.Responses(other)
				_, ids, _ = upstream.snapshot()
				require.Equal(t, append(tc.want, 1), ids)
				require.Positive(t, cache.lookups)
			}
			if tc.name != "alternate failure" {
				require.Empty(t, repo.errorIDs())
				require.Empty(t, repo.rateLimitedAccountIDs())
				require.Empty(t, repo.setTempIDs)
			}
		})
	}
}

const filteredEnvelope = `{"error":{"code":"request_rejected","type":"new_api_error","param":"","message":"请求被策略拒绝 (code: request_filtered) (request id: example123)"}}`

// Response ownership and sticky selection share a cache, but not a key.
type filteredStickyCache struct {
	service.GatewayCache
	key                   string
	account               int64
	afterFirst            bool
	lookups, lateAccesses int
}

func (c *filteredStickyCache) match(key string) bool {
	if key != c.key {
		return false
	}
	if c.afterFirst {
		c.lateAccesses++
	}
	return true
}
func (c *filteredStickyCache) GetSessionAccountID(_ context.Context, _ int64, key string) (int64, error) {
	if c.match(key) {
		c.lookups++
		return c.account, nil
	}
	return 0, nil
}
func (c *filteredStickyCache) SetSessionAccountID(_ context.Context, _ int64, key string, id int64, _ time.Duration) error {
	if c.match(key) {
		c.account = id
	}
	return nil
}
func (c *filteredStickyCache) RefreshSessionTTL(_ context.Context, _ int64, key string, _ time.Duration) error {
	c.match(key)
	return nil
}
func (c *filteredStickyCache) DeleteSessionAccountID(_ context.Context, _ int64, key string) error {
	if c.match(key) {
		c.account = 0
	}
	return nil
}

type filteredFixture struct {
	cache    service.GatewayCache
	snapshot *service.SchedulerSnapshotService
	slots    *service.ConcurrencyService
	settings *service.SettingService
	logs     openAIWSUsageHandlerUsageLogRepoStub
}

func newRequestFilteredContext(t *testing.T, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	c, rec := newAstraProFailoverContext(t, body)
	key, ok := c.MustGet(string(middleware.ContextKeyAPIKey)).(*service.APIKey)
	require.True(t, ok)
	key.User.Status = service.StatusActive
	key.User.Balance = 100
	return c, rec
}

func newRequestFilteredHandler(t *testing.T, accounts []service.Account, upstream service.HTTPUpstream, f *filteredFixture) (*OpenAIGatewayHandler, *grokCredentialHandlerRepo) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	cfg.Gateway.OpenAIRequestFilteredHosts = []string{"a.example", "b.example", "c.example"}
	f.logs.created = make(chan *service.UsageLog, 4)
	repo := &grokCredentialHandlerRepo{accounts: accounts}
	userRepo := &filteredUserRepo{}
	billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	gateway := service.NewOpenAIGatewayService(repo, &f.logs, nil, userRepo, nil, nil, f.cache, cfg, f.snapshot, f.slots,
		service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, f.settings, nil)
	return NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg), repo
}

func filteredAccounts(count int) []service.Account {
	accounts := make([]service.Account, count)
	for i := range accounts {
		a := profitSlotTestAccount(int64(i+1), 0.3)
		host := "b.example"
		if i == 0 {
			host = "a.example"
		}
		a.GroupIDs = []int64{3132}
		a.Priority = i + 1
		a.Credentials = map[string]any{"api_key": "test", "base_url": "https://" + host, "pool_mode": true}
		accounts[i] = *a
	}
	return accounts
}

// Mirror the repository's per-request redirect policy using an in-memory
// transport. Even an unexpected third request never reaches the network.
type filteredRedirectTransport struct {
	service.HTTPUpstream
	hosts      []string
	disabled   []bool
	redirectAt int
}

func (u *filteredRedirectTransport) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	disabled := service.HTTPUpstreamRedirectsDisabled(req.Context())
	u.disabled = append(u.disabled, disabled)
	client := http.Client{Transport: u}
	if disabled {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client.Do(req)
}

func (u *filteredRedirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer func() { _ = r.Body.Close() }()
	u.hosts = append(u.hosts, r.URL.Hostname())
	resp := &http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(filteredEnvelope)), Request: r}
	if len(u.hosts) == u.redirectAt {
		resp.StatusCode = http.StatusTemporaryRedirect
		if u.redirectAt == 2 {
			resp.StatusCode = http.StatusPermanentRedirect
		}
		resp.Header.Set("Location", "https://other.example/v1/responses")
	}
	return resp, nil
}

func TestResponsesRequestFilteredRedirect(t *testing.T) {
	for _, tc := range []struct {
		name       string
		at, status int
		hosts      []string
	}{
		{"source", 1, 502, []string{"a.example"}},
		{"alternate", 2, 400, []string{"a.example", "b.example"}},
		{"disabled", 1, 400, []string{"a.example", "other.example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &filteredRedirectTransport{redirectAt: tc.at}
			f := &filteredFixture{}
			h, _ := newRequestFilteredHandler(t, filteredAccounts(2), transport, f)
			if tc.name == "disabled" {
				h.cfg.Gateway.OpenAIRequestFilteredHosts = nil
			}
			c, rec := newRequestFilteredContext(t, `{"model":"gpt-5.1","input":"hello"}`)
			h.Responses(c)
			require.Equal(t, tc.hosts, transport.hosts)
			for _, disabled := range transport.disabled {
				require.Equal(t, tc.name != "disabled", disabled)
			}
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Empty(t, f.logs.created)
		})
	}
}

// Our fork deduplicates pre-slot hydration via the per-request hydrated cache,
// so post-slot selection reuses that snapshot and the optional profit gate
// performs one post-slot refresh.
type filteredSnapshot struct {
	fakeSchedulerCache
	acquired, released, reads map[int64]int
	mode                      string
}

func (s *filteredSnapshot) GetSnapshot(ctx context.Context, bucket service.SchedulerBucket) ([]*service.Account, bool, error) {
	return s.fakeSchedulerCache.GetSnapshot(ctx, bucket)
}

// cloneFilteredAccount copies exported fields into a fresh Account value so
// unexported modelMappingCache / headerOverrideCache pointers are never
// inherited when Credentials["model_mapping"] is mutated in tests.
func cloneFilteredAccount(a *service.Account) service.Account {
	return service.Account{
		ID:             a.ID,
		Name:           a.Name,
		Platform:       a.Platform,
		Type:           a.Type,
		Credentials:    maps.Clone(a.Credentials),
		Extra:          maps.Clone(a.Extra),
		Concurrency:    a.Concurrency,
		Priority:       a.Priority,
		RateMultiplier: a.RateMultiplier,
		Status:         a.Status,
		Schedulable:    a.Schedulable,
		AccountGroups:  append([]service.AccountGroup(nil), a.AccountGroups...),
		GroupIDs:       append([]int64(nil), a.GroupIDs...),
		Groups:         append([]*service.Group(nil), a.Groups...),
	}
}

func (s *filteredSnapshot) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	a, err := s.fakeSchedulerCache.GetAccount(ctx, id)
	if a == nil || err != nil {
		return a, err
	}
	if id == 1 {
		return a, nil
	}
	if s.acquired[id] == 0 {
		if s.mode == "hydrated revoked no gate" {
			s.reads[id]++
			changed := cloneFilteredAccount(a)
			changed.Credentials["model_mapping"] = map[string]any{"other": "other"}
			return &changed, nil
		}
		return a, nil
	}
	s.reads[id]++
	changed := cloneFilteredAccount(a)
	switch s.mode {
	case "profit veto limit":
		rate := 0.9
		changed.RateMultiplier = &rate
		changed.UpdatedAt = a.UpdatedAt.Add(time.Second)
	case "privacy revoked":
		delete(changed.Extra, "privacy_mode")
		changed.UpdatedAt = a.UpdatedAt.Add(time.Second)
	case "unschedulable":
		changed.Schedulable = false
		changed.UpdatedAt = a.UpdatedAt.Add(time.Second)
	case "mapped target changed":
		changed.Credentials["model_mapping"] = map[string]any{"gpt-5.1": "gpt-5.2"}
		changed.UpdatedAt = a.UpdatedAt.Add(time.Second)
	case "group changed":
		changed.GroupIDs = []int64{12345}
		changed.UpdatedAt = a.UpdatedAt.Add(time.Second)
	case "model revoked", "hydrated revoked":
		changed.Credentials["model_mapping"] = map[string]any{"other": "other"}
		changed.UpdatedAt = a.UpdatedAt.Add(time.Second)
	}
	return &changed, nil
}

type filteredSlots struct {
	fakeConcurrencyCache
	state *filteredSnapshot
}

func (s *filteredSlots) AcquireAccountSlot(_ context.Context, id int64, _ int, _ string) (bool, error) {
	s.state.acquired[id]++
	return true, nil
}
func (s *filteredSlots) ReleaseAccountSlot(_ context.Context, id int64, _ string) error {
	s.state.released[id]++
	return nil
}

func TestResponsesRequestFilteredTerminalCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
	}{
		{"fresh equivalent", 2},
		{"hydrated revoked", 2},
		{"hydrated revoked no gate", 2},
		{"advanced projection", 2},
		{"model revoked", 2},
		{"group changed", 2},
		{"privacy revoked", 2},
		{"unschedulable", 2},
		{"mapped target changed", 2},
		{"profit veto limit", maxProfitVetoAttempts + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := filteredAccounts(tc.count)
			if tc.name == "privacy revoked" {
				for i := range accounts {
					accounts[i].Extra["privacy_mode"] = service.PrivacyModeTrainingOff
				}
			}
			state := &filteredSnapshot{acquired: map[int64]int{}, released: map[int64]int{}, reads: map[int64]int{}, mode: tc.name}
			var settings *service.SettingService
			if tc.name == "advanced projection" {
				settings = service.NewSettingService(&filteredSettingRepo{values: map[string]string{
					"openai_advanced_scheduler_enabled":                            "true",
					service.SettingKeyOpenAIAdvancedSchedulerStickyWeightedEnabled: "true",
				}}, nil)
				group := &service.Group{ID: 3132, Platform: service.PlatformOpenAI}
				accounts[1].Groups = []*service.Group{group}
				accounts[1].AccountGroups = []service.AccountGroup{{AccountID: 2, GroupID: group.ID, Priority: 2, Group: group}}
			}
			for i := range accounts {
				cached := accounts[i]
				if tc.name == "advanced projection" && i == 1 {
					cached.Groups = nil
					cached.AccountGroups = []service.AccountGroup{{AccountID: 2, GroupID: 3132, Priority: 2}}
				}
				state.accounts = append(state.accounts, &cached)
			}
			f := &filteredFixture{
				snapshot: service.NewSchedulerSnapshotService(state, nil, nil, nil, &config.Config{}),
				slots:    service.NewConcurrencyService(&filteredSlots{state: state}),
				settings: settings,
			}
			upstream := newAstraProCapturedUpstream(&http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(filteredEnvelope))}, astra200())
			h, _ := newRequestFilteredHandler(t, accounts, upstream, f)
			c, rec := newRequestFilteredContext(t, `{"model":"gpt-5.1","input":"hello"}`)
			ctx := profitSlotTestContext(t, h.gatewayService, 3132, tc.name == "hydrated revoked no gate")
			if tc.name == "privacy revoked" {
				rawKey, _ := c.Get(string(middleware.ContextKeyAPIKey))
				apiKey, ok := rawKey.(*service.APIKey)
				require.True(t, ok)
				apiKey.Group.RequirePrivacySet = true
				if g, ok := ctx.Value(ctxkey.Group).(*service.Group); ok && g != nil {
					g.RequirePrivacySet = true
				}
			}
			c.Request = c.Request.WithContext(ctx)
			h.Responses(c)
			_, ids, _ := upstream.snapshot()
			if tc.name == "fresh equivalent" || tc.name == "advanced projection" {
				require.Equal(t, []int64{1, 2}, ids, "status=%d body=%s acquired=%v", rec.Code, rec.Body.String(), state.acquired)
				require.Equal(t, 200, rec.Code)
				require.Len(t, f.logs.created, 1)
				require.Equal(t, int64(2), (<-f.logs.created).AccountID)
			} else {
				require.Equal(t, []int64{1}, ids, "status=%d body=%s acquired=%v reads=%v", rec.Code, rec.Body.String(), state.acquired, state.reads)
				require.Equal(t, 400, rec.Code, rec.Body.String())
				require.Equal(t, "request_filtered", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
				require.Empty(t, f.logs.created)
			}
			if tc.name == "hydrated revoked no gate" {
				// Pre-slot hydration catches revocation before acquiring a slot; also
				// verify CanForwardOpenAIRequestFilteredRetry rejects a revoked hydrated
				// account directly when latest == selected (no profit gate).
				require.Equal(t, map[int64]int{1: 1}, state.acquired)
				require.Equal(t, state.acquired, state.released)
				require.Equal(t, 1, state.reads[2])
				revoked := cloneFilteredAccount(&accounts[1])
				revoked.Credentials["model_mapping"] = map[string]any{"other": "other"}
				rawKey, _ := c.Get(string(middleware.ContextKeyAPIKey))
				apiKey, ok := rawKey.(*service.APIKey)
				require.True(t, ok)
				require.False(t, h.gatewayService.CanForwardOpenAIRequestFilteredRetry(c.Request.Context(), apiKey.Group, &revoked, &revoked, "gpt-5.1", service.OpenAIEndpointCapabilityResponses))
				return
			}
			require.Len(t, state.acquired, tc.count)
			require.Equal(t, state.acquired, state.released)
			for id, count := range state.acquired {
				require.Equal(t, 1, count)
				if id != 1 {
					require.Equal(t, 1, state.reads[id])
				}
			}
		})
	}
}

func TestResponsesRequestFilteredSelectionBound(t *testing.T) {
	accounts := filteredAccounts(101)
	for i := 1; i < len(accounts); i++ {
		delete(accounts[i].Credentials, "pool_mode")
	}
	upstream := newAstraProCapturedUpstream(&http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(filteredEnvelope))})
	h, repo := newRequestFilteredHandler(t, accounts, upstream, &filteredFixture{})
	c, rec := newRequestFilteredContext(t, `{"model":"gpt-5.1","input":"hello"}`)
	h.Responses(c)
	_, ids, _ := upstream.snapshot()
	require.Equal(t, []int64{1}, ids)
	require.Equal(t, 400, rec.Code)
	require.LessOrEqual(t, repo.selectorCalls(), 2+maxProfitVetoAttempts)
}

func TestResponsesRequestFilteredEmitsTerminalErrorAfterHeartbeat(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, rec := newRequestFilteredContext(t, `{"model":"gpt-5.1","input":"hello","stream":true}`)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Status(http.StatusOK)
	heartbeat := ": keep-alive\n\n"
	written, err := c.Writer.WriteString(heartbeat)
	require.NoError(t, err)
	recordGatewayStreamHeartbeat(c, written)

	h := &OpenAIGatewayHandler{}
	h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
		StatusCode: http.StatusBadRequest,
		Reason:     service.OpenAIRequestFilteredReason,
	}, true)

	body := rec.Body.String()
	require.Contains(t, body, "event: response.failed")
	require.Contains(t, body, `"code":"request_filtered"`)
	require.True(t, service.IsResponseCommitted(c))
}
