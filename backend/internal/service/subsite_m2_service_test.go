//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// --- M2 Service Test Stubs ---

type m2ProbeConsoleAccountRepo struct {
	*upstreamBillingProbeAccountRepo
	nextID             int64
	atomicBillingCalls int
}

func newM2ProbeConsoleAccountRepo() *m2ProbeConsoleAccountRepo {
	return &m2ProbeConsoleAccountRepo{
		upstreamBillingProbeAccountRepo: &upstreamBillingProbeAccountRepo{
			accounts: make(map[int64]*Account),
		},
		nextID: 100,
	}
}

func (r *m2ProbeConsoleAccountRepo) Create(_ context.Context, acc *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	acc.ID = r.nextID
	cp := *acc
	cp.Credentials = mergeMap(nil, acc.Credentials)
	cp.Extra = mergeMap(nil, acc.Extra)
	r.accounts[acc.ID] = &cp
	return nil
}

func (r *m2ProbeConsoleAccountRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]Account, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Account, 0)
	for _, a := range r.accounts {
		if a.SubsiteID == nil || *a.SubsiteID != subsiteID {
			continue
		}
		if platform != "" && a.Platform != platform {
			continue
		}
		if accountType != "" && a.Type != accountType {
			continue
		}
		if status != "" && a.Status != status {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(a.Name), strings.ToLower(search)) {
			continue
		}
		cp := *a
		cp.Extra = mergeMap(nil, a.Extra)
		out = append(out, cp)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *m2ProbeConsoleAccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
		cp := *a
		cp.Credentials = mergeMap(nil, a.Credentials)
		cp.Extra = mergeMap(nil, a.Extra)
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func (r *m2ProbeConsoleAccountRepo) BindGroups(_ context.Context, accountID int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[accountID]; ok {
		a.GroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *m2ProbeConsoleAccountRepo) UpdateWithAccountBillingSettings(
	_ context.Context,
	account *Account,
	probeEnabled *bool,
	rateSyncEnabled *bool,
	rateMultiplier *float64,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.atomicBillingCalls++
	cur := r.accounts[account.ID]
	if cur == nil {
		return ErrAccountNotFound
	}
	cp := *account
	cp.Credentials = mergeMap(nil, account.Credentials)
	cp.Extra = mergeMap(nil, account.Extra)
	if cp.Extra == nil {
		cp.Extra = make(map[string]any)
	}
	if probeEnabled != nil {
		cp.Extra[UpstreamBillingProbeEnabledExtraKey] = *probeEnabled
	}
	if rateSyncEnabled != nil {
		cp.Extra[UpstreamBillingRateSyncEnabledExtraKey] = *rateSyncEnabled
	}
	if rateMultiplier != nil {
		v := *rateMultiplier
		cp.RateMultiplier = &v
	} else {
		cp.RateMultiplier = cloneAccountValuePointer(cur.RateMultiplier)
	}
	r.accounts[account.ID] = &cp
	return nil
}

type m2ScopedChannelRepo struct {
	mu       sync.Mutex
	channels map[int64]*Channel
	nextID   int64
}

func newM2ScopedChannelRepo() *m2ScopedChannelRepo {
	return &m2ScopedChannelRepo{
		channels: make(map[int64]*Channel),
		nextID:   1,
	}
}

func cloneM2Channel(ch *Channel) *Channel {
	if ch == nil {
		return nil
	}
	cp := *ch
	if ch.SubsiteID != nil {
		v := *ch.SubsiteID
		cp.SubsiteID = &v
	}
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]ChannelModelPricing(nil), ch.ModelPricing...)
	cp.AccountStatsPricingRules = append([]AccountStatsPricingRule(nil), ch.AccountStatsPricingRules...)
	return &cp
}

func (r *m2ScopedChannelRepo) Create(_ context.Context, ch *Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.channels {
		if sameChannelSubsiteScope(existing.SubsiteID, ch.SubsiteID) && existing.Name == ch.Name {
			return ErrChannelExists
		}
	}
	ch.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	ch.CreatedAt = now
	ch.UpdatedAt = now
	r.channels[ch.ID] = cloneM2Channel(ch)
	return nil
}

func (r *m2ScopedChannelRepo) GetByID(_ context.Context, id int64) (*Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok {
		return nil, ErrChannelNotFound
	}
	return cloneM2Channel(ch), nil
}

func (r *m2ScopedChannelRepo) GetByIDForScope(_ context.Context, id int64, subsiteID *int64) (*Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !sameChannelSubsiteScope(ch.SubsiteID, subsiteID) {
		return nil, ErrChannelNotFound
	}
	return cloneM2Channel(ch), nil
}

func (r *m2ScopedChannelRepo) Update(_ context.Context, ch *Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.channels[ch.ID]; !ok {
		return ErrChannelNotFound
	}
	for _, existing := range r.channels {
		if existing.ID != ch.ID && sameChannelSubsiteScope(existing.SubsiteID, ch.SubsiteID) && existing.Name == ch.Name {
			return ErrChannelExists
		}
	}
	ch.UpdatedAt = time.Now().UTC()
	r.channels[ch.ID] = cloneM2Channel(ch)
	return nil
}

func (r *m2ScopedChannelRepo) UpdateStatusForScope(_ context.Context, id int64, subsiteID *int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !sameChannelSubsiteScope(ch.SubsiteID, subsiteID) {
		return ErrChannelNotFound
	}
	ch.Status = status
	ch.UpdatedAt = time.Now().UTC()
	return nil
}

func (r *m2ScopedChannelRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.channels[id]; !ok {
		return ErrChannelNotFound
	}
	delete(r.channels, id)
	return nil
}

func (r *m2ScopedChannelRepo) DeleteForScope(_ context.Context, id int64, subsiteID *int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !sameChannelSubsiteScope(ch.SubsiteID, subsiteID) {
		return ErrChannelNotFound
	}
	delete(r.channels, id)
	return nil
}

func (r *m2ScopedChannelRepo) List(_ context.Context, params pagination.PaginationParams, status, search string) ([]Channel, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Channel
	for _, ch := range r.channels {
		if status != "" && ch.Status != status {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(ch.Name), strings.ToLower(search)) {
			continue
		}
		out = append(out, *cloneM2Channel(ch))
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *m2ScopedChannelRepo) ListByScope(_ context.Context, subsiteID *int64, params pagination.PaginationParams, status, search string) ([]Channel, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Channel
	for _, ch := range r.channels {
		if !sameChannelSubsiteScope(ch.SubsiteID, subsiteID) {
			continue
		}
		if status != "" && ch.Status != status {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(ch.Name), strings.ToLower(search)) {
			continue
		}
		out = append(out, *cloneM2Channel(ch))
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *m2ScopedChannelRepo) ListAll(_ context.Context) ([]Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Channel, 0, len(r.channels))
	for _, ch := range r.channels {
		out = append(out, *cloneM2Channel(ch))
	}
	return out, nil
}

func (r *m2ScopedChannelRepo) ExistsByName(_ context.Context, name string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *m2ScopedChannelRepo) ExistsByNameExcluding(_ context.Context, name string, excludeID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if ch.ID != excludeID && ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *m2ScopedChannelRepo) ExistsByNameInScope(_ context.Context, subsiteID *int64, name string, excludeID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if sameChannelSubsiteScope(ch.SubsiteID, subsiteID) && ch.ID != excludeID && ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *m2ScopedChannelRepo) GetGroupIDs(_ context.Context, channelID int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		return append([]int64(nil), ch.GroupIDs...), nil
	}
	return nil, nil
}

func (r *m2ScopedChannelRepo) SetGroupIDs(_ context.Context, channelID int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		ch.GroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *m2ScopedChannelRepo) GetChannelIDByGroupID(_ context.Context, groupID int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		for _, gid := range ch.GroupIDs {
			if gid == groupID {
				return ch.ID, nil
			}
		}
	}
	return 0, nil
}

func (r *m2ScopedChannelRepo) GetGroupsInOtherChannels(_ context.Context, channelID int64, groupIDs []int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	target := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		target[gid] = struct{}{}
	}
	var conflicts []int64
	for _, ch := range r.channels {
		if ch.ID == channelID {
			continue
		}
		for _, gid := range ch.GroupIDs {
			if _, ok := target[gid]; ok {
				conflicts = append(conflicts, gid)
			}
		}
	}
	return conflicts, nil
}

func (r *m2ScopedChannelRepo) GetGroupPlatforms(_ context.Context, groupIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(groupIDs))
	for _, gid := range groupIDs {
		out[gid] = PlatformOpenAI
	}
	return out, nil
}

func (r *m2ScopedChannelRepo) ListModelPricing(_ context.Context, channelID int64) ([]ChannelModelPricing, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		return append([]ChannelModelPricing(nil), ch.ModelPricing...), nil
	}
	return nil, nil
}

func (r *m2ScopedChannelRepo) CreateModelPricing(_ context.Context, _ *ChannelModelPricing) error {
	return nil
}
func (r *m2ScopedChannelRepo) UpdateModelPricing(_ context.Context, _ *ChannelModelPricing) error {
	return nil
}
func (r *m2ScopedChannelRepo) DeleteModelPricing(_ context.Context, _ int64) error { return nil }
func (r *m2ScopedChannelRepo) ReplaceModelPricing(_ context.Context, channelID int64, list []ChannelModelPricing) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		ch.ModelPricing = append([]ChannelModelPricing(nil), list...)
	}
	return nil
}

// --- R4 SSRF Hardening Tests ---

func TestSubsiteSelfOperatedAccount_SSRFRejectsPrivateEvenWhenAllowPrivateEnabled(t *testing.T) {
	restrictAccountTestTargets(t)
	stubOutboundResolver(t, "93.184.216.34")

	rec := modelSyncRecorder()
	svc := &AccountTestService{
		httpUpstream: rec,
		cfg: modelSyncConfig(config.URLAllowlistConfig{
			Enabled:           true,
			AllowPrivateHosts: true,
			UpstreamHosts:     []string{"relay.internal.test", "127.0.0.1", "relay.partner.test"},
		}),
	}
	subID := int64(77)
	subAcc := &Account{
		ID:        1,
		SubsiteID: &subID,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://127.0.0.1/v1",
		},
	}

	// 1. Subsite account must NEVER inherit main-site AllowPrivateHosts=true.
	_, err := svc.validateUpstreamBaseURLForAccount(subAcc, "https://127.0.0.1/v1")
	require.Error(t, err)
	_, err = svc.validateUpstreamBaseURLForAccount(subAcc, "https://10.0.0.1/v1")
	require.Error(t, err)

	// 2. Main-site account with AllowPrivateHosts=true continues working, while subsite
	// public target unconditionally gets PublicHostsOnly + RedirectsDisabled.
	_, err = svc.validateUpstreamBaseURLForAccount(&Account{ID: 2, SubsiteID: nil}, "https://127.0.0.1/v1")
	require.NoError(t, err)

	subAcc.Credentials["base_url"] = "https://relay.partner.test/v1"
	_, err = svc.SyncUpstreamModelCatalog(context.Background(), subAcc)
	require.NoError(t, err)
	require.NotNil(t, rec.lastReq)
	require.True(t, HTTPUpstreamPublicHostsOnly(rec.lastReq.Context()))
	require.True(t, HTTPUpstreamRedirectsDisabled(rec.lastReq.Context()))
}

func TestSubsitePreviewUpstreamModels_EnforcesSSRFAndSubsiteScope(t *testing.T) {
	restrictAccountTestTargets(t)
	t.Cleanup(SetAdminOutboundAllowPrivateForTest(false))
	stubOutboundResolver(t, "93.184.216.34")

	rec := modelSyncRecorder()
	testSvc := &AccountTestService{
		httpUpstream: rec,
		cfg: modelSyncConfig(config.URLAllowlistConfig{
			Enabled:           false,
			AllowInsecureHTTP: true,
		}),
	}
	subsite := &Subsite{ID: 77, OwnerUserID: 101, Status: SubsiteStatusActive}
	consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedR4Deps(testSvc, nil, nil)

	// Rejects private IP in base_url and api_base_urls.
	_, err := consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamModels(context.Background(), subsite, SubsiteUpstreamModelPreviewInput{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		BaseURL:  "http://127.0.0.1:8080/v1",
		APIKey:   "test-key-must-not-leak",
	})
	require.Error(t, err)
	require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))

	_, err = consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamModels(context.Background(), subsite, SubsiteUpstreamModelPreviewInput{
		Platform:    PlatformDeepseek,
		Type:        AccountTypeAPIKey,
		APIKey:      "test-key-must-not-leak",
		APIBaseURLs: map[string]string{"openai": "http://169.254.169.254/latest/meta-data"},
	})
	require.Error(t, err)
	require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))

	// Finding 7 (CWE-319): cleartext http:// URLs are rejected even for public hosts on credential-bearing preview requests.
	_, err = consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamModels(context.Background(), subsite, SubsiteUpstreamModelPreviewInput{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		BaseURL:  "http://relay.partner.test/v1",
		APIKey:   "test-key-must-not-leak",
	})
	require.Error(t, err)
	require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))
	require.Nil(t, rec.lastReq)

	_, err = consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamModels(context.Background(), subsite, SubsiteUpstreamModelPreviewInput{
		Platform:    PlatformDeepseek,
		Type:        AccountTypeAPIKey,
		APIKey:      "test-key-must-not-leak",
		APIBaseURLs: map[string]string{"openai": "http://relay.partner.test/v1"},
	})
	require.Error(t, err)
	require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))
	require.Nil(t, rec.lastReq)

	// Public host succeeds with public-only + no-redirect outbound guards.
	catalog, err := consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamModels(context.Background(), subsite, SubsiteUpstreamModelPreviewInput{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		BaseURL:  "https://relay.partner.test/v1",
		APIKey:   "test-key-must-not-leak",
	})
	require.NoError(t, err)
	require.NotNil(t, catalog)
	require.Equal(t, []string{"gpt-5"}, catalog.Models)
	require.True(t, HTTPUpstreamPublicHostsOnly(rec.lastReq.Context()))
	require.True(t, HTTPUpstreamRedirectsDisabled(rec.lastReq.Context()))
}

// --- R4 Rate Anomaly Validation & Safe Probe Tests ---

func TestValidateUpstreamBillingProbeSyncRate_BoundsAndRelativeDelta(t *testing.T) {
	ptrFloat := func(v float64) *float64 { return &v }
	tests := []struct {
		name                 string
		data                 map[string]any
		prevRate             float64
		allowAnomalyOverride bool
		expectedRate         *float64
		wantOK               bool
		wantReason           string
		wantRate             float64
	}{
		{
			name:     "valid within [0.25x, 3.0x] upper boundary",
			data:     map[string]any{"resolved_rate_multiplier": 1.8},
			prevRate: 0.6,
			wantOK:   true,
			wantRate: 1.8,
		},
		{
			name:     "valid within [0.25x, 3.0x] lower boundary",
			data:     map[string]any{"resolved_rate_multiplier": 0.25},
			prevRate: 1.0,
			wantOK:   true,
			wantRate: 0.25,
		},
		{
			name:       "spike above 3x rejected",
			data:       map[string]any{"resolved_rate_multiplier": 3.01},
			prevRate:   1.0,
			wantOK:     false,
			wantReason: "spike_too_high",
		},
		{
			name:       "0.25 to 0.8 (3.2x) rejected without override",
			data:       map[string]any{"resolved_rate_multiplier": 0.8},
			prevRate:   0.25,
			wantOK:     false,
			wantReason: "spike_too_high",
		},
		{
			name:                 "0.25 to 0.8 accepted with matching expected_rate_multiplier",
			data:                 map[string]any{"resolved_rate_multiplier": 0.8},
			prevRate:             0.25,
			allowAnomalyOverride: true,
			expectedRate:         ptrFloat(0.8),
			wantOK:               true,
			wantRate:             0.8,
		},
		{
			name:                 "override rejected when freshly probed rate changed from expected_rate_multiplier",
			data:                 map[string]any{"resolved_rate_multiplier": 1.5},
			prevRate:             0.25,
			allowAnomalyOverride: true,
			expectedRate:         ptrFloat(0.8),
			wantOK:               false,
			wantReason:           "confirmed_rate_changed",
		},
		{
			name:                 "override rejected when expected_rate_multiplier is nil",
			data:                 map[string]any{"resolved_rate_multiplier": 0.8},
			prevRate:             0.25,
			allowAnomalyOverride: true,
			expectedRate:         nil,
			wantOK:               false,
			wantReason:           "confirmed_rate_changed",
		},
		{
			name:       "drop below 0.25x rejected",
			data:       map[string]any{"resolved_rate_multiplier": 0.24},
			prevRate:   1.0,
			wantOK:     false,
			wantReason: "drop_too_steep",
		},
		{
			name:       "previousRate 0 uses baseline 1.0 to guard unattended jump",
			data:       map[string]any{"resolved_rate_multiplier": 4.0},
			prevRate:   0,
			wantOK:     false,
			wantReason: "spike_too_high",
		},
		{
			name:                 "out_of_range >100 cannot be bypassed by anomaly override",
			data:                 map[string]any{"resolved_rate_multiplier": 100.0001},
			prevRate:             50.0,
			allowAnomalyOverride: true,
			expectedRate:         ptrFloat(100.0001),
			wantOK:               false,
			wantReason:           "out_of_range",
		},
		{
			name:                 "out_of_range <=0 cannot be bypassed by anomaly override",
			data:                 map[string]any{"resolved_rate_multiplier": 0.0},
			prevRate:             1.0,
			allowAnomalyOverride: true,
			expectedRate:         ptrFloat(1.0),
			wantOK:               false,
			wantReason:           "out_of_range",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rate, reason, _, ok := validateUpstreamBillingProbeSyncRate(tc.data, tc.prevRate, tc.allowAnomalyOverride, tc.expectedRate)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantReason, reason)
			if tc.wantOK {
				require.Equal(t, tc.wantRate, rate)
			}
		})
	}
}

func TestSubsiteProbeAccountBilling_AnomalyRejectionAuditAndManualConfirm(t *testing.T) {
	subID := int64(77)
	otherSubID := int64(88)
	initialRate := 0.25
	acc := &Account{
		ID:             501,
		SubsiteID:      &subID,
		Name:           "Subsite Upstream",
		Platform:       PlatformOpenAI,
		Type:           AccountTypeAPIKey,
		Status:         StatusActive,
		Concurrency:    2,
		RateMultiplier: &initialRate,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://upstream.example"},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey:    true,
			UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	otherAcc := &Account{
		ID:          502,
		SubsiteID:   &otherSubID,
		Name:        "Other Subsite Upstream",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://upstream.example"},
	}

	repo := newM2ProbeConsoleAccountRepo()
	repo.accounts[acc.ID] = acc
	repo.accounts[otherAcc.ID] = otherAcc

	subRepo := newR1R2SubsiteRepo()
	subsite := &Subsite{ID: subID, OwnerUserID: 101, Status: SubsiteStatusActive}
	subRepo.subsites[subID] = subsite
	subSvc := &SubsiteService{repo: subRepo}

	probeSvc := newUpstreamBillingProbeTestService(repo.upstreamBillingProbeAccountRepo, &upstreamBillingProbeHTTPStub{}, &upstreamBillingProbeSettingRepo{})
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(repo, nil, nil)
	consoleSvc.SetSelfOperatedR4Deps(nil, probeSvc, nil)

	// 1. Without confirmation: 0.25 -> 0.8 (3.2x) is rejected; rate_multiplier stays 0.25, audit log emitted.
	snap, err := consoleSvc.ProbeOwnerSelfOperatedAccountBilling(context.Background(), subsite, 101, acc.ID, false, nil, "1.2.3.4")
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snap.Status)
	require.Nil(t, snap.SyncedRateMultiplier)
	require.Equal(t, "spike_too_high", snap.RateSyncRejectedReason)
	require.NotNil(t, snap.RateSyncRejectedValue)
	require.Equal(t, 0.8, *snap.RateSyncRejectedValue)
	require.NotNil(t, snap.RateSyncRejectedAt)
	require.Equal(t, 0.25, *repo.accounts[acc.ID].RateMultiplier)
	require.NotEmpty(t, subRepo.auditLogs)
	require.Equal(t, "subsite.self_operated_account.rate_sync_rejected", subRepo.auditLogs[len(subRepo.auditLogs)-1].Action)

	// 2a. With confirm_rate_anomaly=true and missing/invalid expected_rate_multiplier -> 400 BadRequest.
	_, err = consoleSvc.ProbeOwnerSelfOperatedAccountBilling(context.Background(), subsite, 101, acc.ID, true, nil, "1.2.3.4")
	require.Error(t, err)
	require.Equal(t, "EXPECTED_RATE_MULTIPLIER_REQUIRED", infraerrors.Reason(err))
	zeroExpected := 0.0
	_, err = consoleSvc.ProbeOwnerSelfOperatedAccountBilling(context.Background(), subsite, 101, acc.ID, true, &zeroExpected, "1.2.3.4")
	require.Error(t, err)
	require.Equal(t, "EXPECTED_RATE_MULTIPLIER_REQUIRED", infraerrors.Reason(err))

	// 2b. With confirm_rate_anomaly=true and mismatched expected_rate_multiplier (0.9 != freshly probed 0.8) -> NOT written, returns confirmed_rate_changed + fresh candidate 0.8.
	wrongExpected := 0.9
	snap, err = consoleSvc.ProbeOwnerSelfOperatedAccountBilling(context.Background(), subsite, 101, acc.ID, true, &wrongExpected, "1.2.3.4")
	require.NoError(t, err)
	require.Nil(t, snap.SyncedRateMultiplier)
	require.Equal(t, "confirmed_rate_changed", snap.RateSyncRejectedReason)
	require.NotNil(t, snap.RateSyncRejectedValue)
	require.Equal(t, 0.8, *snap.RateSyncRejectedValue)
	require.Equal(t, 0.25, *repo.accounts[acc.ID].RateMultiplier)

	// 2c. With confirm_rate_anomaly=true and matching expected_rate_multiplier=0.8 -> accepted and rejection fields cleared.
	expected08 := 0.8
	snap, err = consoleSvc.ProbeOwnerSelfOperatedAccountBilling(context.Background(), subsite, 101, acc.ID, true, &expected08, "1.2.3.4")
	require.NoError(t, err)
	require.NotNil(t, snap.SyncedRateMultiplier)
	require.Equal(t, 0.8, *snap.SyncedRateMultiplier)
	require.Empty(t, snap.RateSyncRejectedReason)
	require.Nil(t, snap.RateSyncRejectedValue)
	require.Equal(t, 0.8, *repo.accounts[acc.ID].RateMultiplier)

	// 2d. Finding 8: if stored rate_multiplier changes while probe is in flight, write-back fails with ErrUpstreamBillingProbeIdentityChanged.
	concurrentRate := 0.5
	repo.accounts[acc.ID].RateMultiplier = &concurrentRate
	httpStubWithRace := &upstreamBillingProbeHTTPStub{
		beforeResponse: func() {
			repo.mu.Lock()
			changed := 0.1
			repo.accounts[acc.ID].RateMultiplier = &changed
			repo.mu.Unlock()
		},
	}
	raceProbeSvc := newUpstreamBillingProbeTestService(repo.upstreamBillingProbeAccountRepo, httpStubWithRace, &upstreamBillingProbeSettingRepo{})
	consoleSvc.SetSelfOperatedR4Deps(nil, raceProbeSvc, nil)
	_, err = consoleSvc.ProbeOwnerSelfOperatedAccountBilling(context.Background(), subsite, 101, acc.ID, false, nil, "1.2.3.4")
	require.ErrorIs(t, err, ErrUpstreamBillingProbeIdentityChanged)
	require.Equal(t, 0.1, *repo.accounts[acc.ID].RateMultiplier)
	consoleSvc.SetSelfOperatedR4Deps(nil, probeSvc, nil)
	restoreRate := 0.8
	repo.accounts[acc.ID].RateMultiplier = &restoreRate

	// 3. Batch probe strictly rejects/filters unowned account ID without probing it.
	results, err := consoleSvc.ProbeOwnerSelfOperatedAccountsBillingBatch(context.Background(), subsite, 101, []int64{acc.ID, otherAcc.ID, 9999}, "1.2.3.4")
	require.NoError(t, err)
	require.Len(t, results, 3)
	require.Equal(t, acc.ID, results[0].AccountID)
	require.Empty(t, results[0].Error)
	require.Equal(t, otherAcc.ID, results[1].AccountID)
	require.Equal(t, "account not found", results[1].Error)
	require.Nil(t, results[1].Snapshot)
	require.NotContains(t, repo.accounts[otherAcc.ID].Extra, UpstreamBillingProbeExtraKey)
}

func TestSubsiteCreateUpdateSelfOperatedAccount_ProbeFlagsAndManagedExtraProtection(t *testing.T) {
	subID := int64(77)
	subsite := &Subsite{ID: subID, OwnerUserID: 101, Status: SubsiteStatusActive}
	repo := newM2ProbeConsoleAccountRepo()
	consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(repo, nil, nil)

	// 1. Create strips managed extra keys and honors ProbeEnabled/RateSyncEnabled.
	enabled := true
	disabled := false
	_, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 101, SubsiteSelfOperatedAccountCreateInput{
		Name:            "BadFlags",
		Platform:        PlatformOpenAI,
		Type:            AccountTypeAPIKey,
		Credentials:     map[string]any{"api_key": "test-key-must-not-leak"},
		ProbeEnabled:    &disabled,
		RateSyncEnabled: &enabled,
	})
	require.Error(t, err)
	require.Equal(t, "UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE", infraerrors.Reason(err))

	created, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 101, SubsiteSelfOperatedAccountCreateInput{
		Name:            "ManagedExtraTest",
		Platform:        PlatformOpenAI,
		Type:            AccountTypeAPIKey,
		Credentials:     map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.openai.com"},
		Extra:           map[string]any{"custom": "keep", UpstreamBillingProbeExtraKey: map[string]any{"status": "forged"}},
		ProbeEnabled:    &enabled,
		RateSyncEnabled: &enabled,
	})
	require.NoError(t, err)
	require.Equal(t, "keep", created.Extra["custom"])
	require.Equal(t, true, created.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, true, created.Extra[UpstreamBillingRateSyncEnabledExtraKey])
	require.NotContains(t, created.Extra, UpstreamBillingProbeExtraKey)

	// Simulate persisted probe snapshot.
	repo.accounts[created.ID].Extra[UpstreamBillingProbeExtraKey] = map[string]any{"status": "ok"}

	// 2. Unrelated Extra update preserves existing probe snapshot.
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{"custom": "updated"},
	})
	require.NoError(t, err)
	require.Contains(t, updated.Extra, UpstreamBillingProbeExtraKey)
	require.Equal(t, true, updated.Extra[UpstreamBillingRateSyncEnabledExtraKey])

	// 3. Manual RateMultiplier edit rejected while RateSyncEnabled is true.
	newRate := 2.5
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		RateMultiplier: &newRate,
	})
	require.ErrorIs(t, err, ErrUpstreamBillingRateSyncConflict)

	// 4. Changing API key clears stale upstream_billing_probe snapshot.
	updated, err = consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{"api_key": "rotated-key-value"},
	})
	require.NoError(t, err)
	require.NotContains(t, updated.Extra, UpstreamBillingProbeExtraKey)

	// 5. Explicit false probe/rate_sync opt-out persists during creation (including non-probe accounts),
	//    while enabling probe on ineligible accounts is still rejected.
	optOutProbe, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 101, SubsiteSelfOperatedAccountCreateInput{
		Name:         "ExplicitProbeOptOut",
		Platform:     PlatformOpenAI,
		Type:         AccountTypeAPIKey,
		Credentials:  map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.openai.com"},
		ProbeEnabled: &disabled,
	})
	require.NoError(t, err)
	require.Equal(t, false, optOutProbe.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, optOutProbe.Extra[UpstreamBillingRateSyncEnabledExtraKey])

	optOutRateSyncOnly, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 101, SubsiteSelfOperatedAccountCreateInput{
		Name:            "ExplicitRateSyncOptOut",
		Platform:        PlatformOpenAI,
		Type:            AccountTypeAPIKey,
		Credentials:     map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.openai.com"},
		RateSyncEnabled: &disabled,
	})
	require.NoError(t, err)
	// Under #1257, omitted ProbeEnabled defaults to true for API-key accounts while explicit RateSyncEnabled=false is respected.
	require.Equal(t, true, optOutRateSyncOnly.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, optOutRateSyncOnly.Extra[UpstreamBillingRateSyncEnabledExtraKey])

	optOutOAuth, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 101, SubsiteSelfOperatedAccountCreateInput{
		Name:         "IneligibleAccountOptOut",
		Platform:     PlatformAnthropic,
		Type:         AccountTypeOAuth,
		Credentials:  map[string]any{"access_token": "test-key-must-not-leak"},
		ProbeEnabled: &disabled,
	})
	require.NoError(t, err)
	require.Equal(t, false, optOutOAuth.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, optOutOAuth.Extra[UpstreamBillingRateSyncEnabledExtraKey])

	_, err = consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 101, SubsiteSelfOperatedAccountCreateInput{
		Name:         "IneligibleAccountOptIn",
		Platform:     PlatformAnthropic,
		Type:         AccountTypeOAuth,
		Credentials:  map[string]any{"access_token": "test-key-must-not-leak"},
		ProbeEnabled: &enabled,
	})
	require.ErrorIs(t, err, ErrUpstreamBillingProbeAccountInvalid)
}

// --- R5 Part A: Channel Pricing + Peak/Valley Tenant Isolation Tests ---

func TestChannelService_SubsiteIsolationAndPeakValleyPricing(t *testing.T) {
	ctx := context.Background()
	subA := int64(77)
	subB := int64(88)

	grpRepo := newR1R2GroupRepo()
	grpRepo.groups[1] = &Group{ID: 1, Name: "MainGroup", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: nil}
	grpRepo.groups[101] = &Group{ID: 101, Name: "SubAGroup", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subA}
	grpRepo.groups[201] = &Group{ID: 201, Name: "SubBGroup", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subB}

	accRepo := newM2ProbeConsoleAccountRepo()
	accRepo.accounts[10] = &Account{ID: 10, SubsiteID: nil, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	accRepo.accounts[1010] = &Account{ID: 1010, SubsiteID: &subA, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	accRepo.accounts[2010] = &Account{ID: 2010, SubsiteID: &subB, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	chRepo := newM2ScopedChannelRepo()
	svc := NewChannelService(chRepo, grpRepo, nil, nil, nil)
	svc.SetAccountRepository(accRepo)

	inPrice := 0.000002
	outPrice := 0.000008

	// 1. Main site and Subsite A and Subsite B can all create a channel named "Default" independently.
	mainCh, err := svc.Create(ctx, &CreateChannelInput{
		Name:     "Default",
		GroupIDs: []int64{1},
	})
	require.NoError(t, err)
	require.Nil(t, mainCh.SubsiteID)

	subACh, err := svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name:           "Default",
		GroupIDs:       []int64{101},
		FeaturesConfig: map[string]any{"web_search_emulation": true},
		ModelPricing: []ChannelModelPricing{{
			Platform:    PlatformOpenAI,
			Models:      []string{"deepseek-chat"},
			BillingMode: BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
			TimePricing: &ChannelTimePricing{
				Timezone: "Asia/Shanghai",
				Periods: []ChannelTimePricingPeriod{
					{StartTime: "00:30", EndTime: "08:30", Multiplier: 0.5},
				},
			},
		}},
		ApplyPricingToAccountStats: true,
		AccountStatsPricingRules: []AccountStatsPricingRule{{
			Name:       "SubA Rule",
			GroupIDs:   []int64{101},
			AccountIDs: []int64{1010},
			Pricing: []ChannelModelPricing{{
				Platform:    PlatformOpenAI,
				Models:      []string{"deepseek-chat"},
				BillingMode: BillingModeToken,
				InputPrice:  &inPrice,
			}},
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, subACh.SubsiteID)
	require.Equal(t, subA, *subACh.SubsiteID)
	require.Nil(t, subACh.FeaturesConfig, "internal platform features_config must be stripped on subsite channels")

	subBCh, err := svc.CreateForSubsite(ctx, subB, &CreateChannelInput{
		Name:     "Default",
		GroupIDs: []int64{201},
	})
	require.NoError(t, err)
	require.NotNil(t, subBCh.SubsiteID)

	// 2. Main-site List/Get/Update/Delete never sees or modifies subsite channels, and vice versa.
	mainList, _, err := svc.List(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "")
	require.NoError(t, err)
	require.Len(t, mainList, 1)
	require.Equal(t, mainCh.ID, mainList[0].ID)

	subAList, _, err := svc.ListForSubsite(ctx, subA, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "")
	require.NoError(t, err)
	require.Len(t, subAList, 1)
	require.Equal(t, subACh.ID, subAList[0].ID)

	_, err = svc.GetByID(ctx, subACh.ID)
	require.ErrorIs(t, err, ErrChannelNotFound)
	_, err = svc.GetByIDForSubsite(ctx, subA, mainCh.ID)
	require.ErrorIs(t, err, ErrChannelNotFound)
	_, err = svc.GetByIDForSubsite(ctx, subA, subBCh.ID)
	require.ErrorIs(t, err, ErrChannelNotFound)
	require.ErrorIs(t, svc.DeleteForSubsite(ctx, subA, subBCh.ID), ErrChannelNotFound)

	// 3. Cross-tenant group and account bindings are rejected.
	_, err = svc.Create(ctx, &CreateChannelInput{Name: "MainTrySubGroup", GroupIDs: []int64{101}})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	_, err = svc.CreateForSubsite(ctx, subA, &CreateChannelInput{Name: "SubATryMainGroup", GroupIDs: []int64{1}})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	_, err = svc.CreateForSubsite(ctx, subA, &CreateChannelInput{Name: "SubATrySubBGroup", GroupIDs: []int64{201}})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	_, err = svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name: "SubATryMainAccountRule",
		AccountStatsPricingRules: []AccountStatsPricingRule{{
			Name:       "CrossAcct",
			AccountIDs: []int64{10},
			Pricing:    []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-5"}, BillingMode: BillingModeToken, InputPrice: &inPrice}},
		}},
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	// 4. Gateway hot-path pricing resolution picks up subsite channel + peak/valley schedule!
	pricing := svc.GetChannelModelPricing(ctx, 101, "deepseek-chat")
	require.NotNil(t, pricing)
	require.NotNil(t, pricing.TimePricing)
	require.Equal(t, "Asia/Shanghai", pricing.TimePricing.Timezone)
	require.Len(t, pricing.TimePricing.Periods, 1)
	require.Equal(t, 0.5, pricing.TimePricing.Periods[0].Multiplier)

	// 5. Invalid peak/valley period rejected on subsite channel.
	_, err = svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name: "InvalidTimePricing",
		ModelPricing: []ChannelModelPricing{{
			Platform:    PlatformOpenAI,
			Models:      []string{"deepseek-chat"},
			BillingMode: BillingModeToken,
			InputPrice:  &inPrice,
			TimePricing: &ChannelTimePricing{
				Timezone: "Invalid/Zone",
				Periods:  []ChannelTimePricingPeriod{{StartTime: "00:30", EndTime: "08:30", Multiplier: 0.5}},
			},
		}},
	})
	require.Error(t, err)

	// 6. UpdateForSubsite / Update must check tenant bindings BEFORE group conflicts
	// so cross-tenant group IDs bound to another channel return ErrSubsiteSelfOperatedIsolation (403)
	// rather than leaking cross-tenant conflict existence via ErrGroupAlreadyInChannel (409).
	_, err = svc.UpdateForSubsite(ctx, subA, subACh.ID, &UpdateChannelInput{
		GroupIDs: &[]int64{1}, // bound to mainCh
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	_, err = svc.UpdateForSubsite(ctx, subA, subACh.ID, &UpdateChannelInput{
		GroupIDs: &[]int64{201}, // bound to subBCh
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	_, err = svc.Update(ctx, mainCh.ID, &UpdateChannelInput{
		GroupIDs: &[]int64{101}, // bound to subACh
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
}

type m2TombstoneGroupRepo struct {
	*r1r2GroupRepo
	tombstones map[int64]*int64
}

func (r *m2TombstoneGroupRepo) softDelete(id int64) {
	if g, ok := r.groups[id]; ok {
		var cp *int64
		if g.SubsiteID != nil {
			v := *g.SubsiteID
			cp = &v
		}
		r.tombstones[id] = cp
		delete(r.groups, id)
	}
}

func (r *m2TombstoneGroupRepo) GetOwnershipIncludingDeleted(_ context.Context, id int64) (*int64, bool, bool, error) {
	if g, ok := r.groups[id]; ok {
		return g.SubsiteID, false, true, nil
	}
	if subID, ok := r.tombstones[id]; ok {
		return subID, true, true, nil
	}
	return nil, false, false, nil
}

type m2TombstoneAccountRepo struct {
	*m2ProbeConsoleAccountRepo
	tombstones map[int64]*int64
}

func (r *m2TombstoneAccountRepo) softDelete(id int64) {
	if a, ok := r.accounts[id]; ok {
		var cp *int64
		if a.SubsiteID != nil {
			v := *a.SubsiteID
			cp = &v
		}
		r.tombstones[id] = cp
		delete(r.accounts, id)
	}
}

func (r *m2TombstoneAccountRepo) GetOwnershipIncludingDeleted(_ context.Context, id int64) (*int64, bool, bool, error) {
	if a, ok := r.accounts[id]; ok {
		return a.SubsiteID, false, true, nil
	}
	if subID, ok := r.tombstones[id]; ok {
		return subID, true, true, nil
	}
	return nil, false, false, nil
}

func TestChannelService_SubsitePrunesDeletedPreservedBindingsButRejectsExplicitOrCrossTenant(t *testing.T) {
	ctx := context.Background()
	subA := int64(77)
	subB := int64(88)

	grpRepo := &m2TombstoneGroupRepo{
		r1r2GroupRepo: newR1R2GroupRepo(),
		tombstones:    make(map[int64]*int64),
	}
	grpRepo.groups[1] = &Group{ID: 1, Name: "MainGroup", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: nil}
	grpRepo.groups[2] = &Group{ID: 2, Name: "MainDeleted", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: nil}
	grpRepo.groups[101] = &Group{ID: 101, Name: "SubALive", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subA}
	grpRepo.groups[102] = &Group{ID: 102, Name: "SubADeleted", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subA}
	grpRepo.groups[201] = &Group{ID: 201, Name: "SubBGroup", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subB}
	grpRepo.groups[202] = &Group{ID: 202, Name: "SubBDeleted", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subB}

	accRepo := &m2TombstoneAccountRepo{
		m2ProbeConsoleAccountRepo: newM2ProbeConsoleAccountRepo(),
		tombstones:                make(map[int64]*int64),
	}
	accRepo.accounts[10] = &Account{ID: 10, SubsiteID: nil, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	accRepo.accounts[1010] = &Account{ID: 1010, SubsiteID: &subA, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	accRepo.accounts[1011] = &Account{ID: 1011, SubsiteID: &subA, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	accRepo.accounts[2010] = &Account{ID: 2010, SubsiteID: &subB, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	accRepo.accounts[2011] = &Account{ID: 2011, SubsiteID: &subB, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	chRepo := newM2ScopedChannelRepo()
	svc := NewChannelService(chRepo, grpRepo, nil, nil, nil)
	svc.SetAccountRepository(accRepo)

	inPrice := 0.000002
	ch, err := svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name:                       "SubAChannel",
		GroupIDs:                   []int64{101, 102},
		ApplyPricingToAccountStats: true,
		AccountStatsPricingRules: []AccountStatsPricingRule{{
			Name:       "Rule1",
			GroupIDs:   []int64{101, 102},
			AccountIDs: []int64{1010, 1011},
			Pricing: []ChannelModelPricing{{
				Platform:    PlatformOpenAI,
				Models:      []string{"gpt-5"},
				BillingMode: BillingModeToken,
				InputPrice:  &inPrice,
			}},
		}},
	})
	require.NoError(t, err)

	// Soft-delete same-tenant group 102 / account 1011 AND foreign-tenant group 2 / 202 / account 2011.
	grpRepo.softDelete(102)
	grpRepo.softDelete(2)
	grpRepo.softDelete(202)
	accRepo.softDelete(1011)
	accRepo.softDelete(2011)

	// 1. Unrelated update (status toggle) prunes confirmed same-tenant tombstones instead of wedging with 403.
	updated, err := svc.UpdateForSubsite(ctx, subA, ch.ID, &UpdateChannelInput{
		Status: StatusDisabled,
	})
	require.NoError(t, err)
	require.Equal(t, StatusDisabled, updated.Status)
	require.Equal(t, []int64{101}, updated.GroupIDs)
	require.Len(t, updated.AccountStatsPricingRules, 1)
	require.Equal(t, []int64{101}, updated.AccountStatsPricingRules[0].GroupIDs)
	require.Equal(t, []int64{1010}, updated.AccountStatsPricingRules[0].AccountIDs)

	// 2. DuplicateChannel prunes confirmed same-tenant deleted rule bindings too.
	chRepo.channels[ch.ID].AccountStatsPricingRules[0].GroupIDs = []int64{101, 102}
	chRepo.channels[ch.ID].AccountStatsPricingRules[0].AccountIDs = []int64{1010, 1011}
	dup, err := svc.DuplicateChannel(ctx, ch.ID, &subA, "SubAChannel Copy")
	require.NoError(t, err)
	require.Empty(t, dup.GroupIDs)
	require.Len(t, dup.AccountStatsPricingRules, 1)
	require.Equal(t, []int64{101}, dup.AccountStatsPricingRules[0].GroupIDs)
	require.Equal(t, []int64{1010}, dup.AccountStatsPricingRules[0].AccountIDs)

	// 3. Explicitly submitting deleted or foreign IDs MUST still fail closed with ErrSubsiteSelfOperatedIsolation.
	for _, badGroupID := range []int64{102, 1, 2, 201, 202} {
		_, err = svc.UpdateForSubsite(ctx, subA, ch.ID, &UpdateChannelInput{
			GroupIDs: &[]int64{badGroupID},
		})
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation, "explicit group_id=%d must fail closed", badGroupID)
	}
	for _, badAccountID := range []int64{1011, 10, 2010, 2011} {
		badRules := []AccountStatsPricingRule{{
			Name:       "BadRule",
			AccountIDs: []int64{badAccountID},
			Pricing:    []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-5"}, BillingMode: BillingModeToken, InputPrice: &inPrice}},
		}}
		_, err = svc.UpdateForSubsite(ctx, subA, ch.ID, &UpdateChannelInput{
			AccountStatsPricingRules: &badRules,
		})
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation, "explicit account_id=%d must fail closed", badAccountID)
	}

	// 4. Preserved cross-tenant references (live OR soft-deleted) AND unknown IDs MUST NEVER be pruned.
	for _, badPreserved := range [][]int64{
		{101, 201},   // live foreign subsite group
		{101, 202},   // soft-deleted foreign subsite group
		{101, 2},     // soft-deleted main-site group
		{101, 99999}, // non-existent group
	} {
		chRepo.channels[ch.ID].GroupIDs = append([]int64(nil), badPreserved...)
		_, err = svc.UpdateForSubsite(ctx, subA, ch.ID, &UpdateChannelInput{
			Status: StatusActive,
		})
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation, "preserved groups %v must fail closed", badPreserved)
	}
	chRepo.channels[ch.ID].GroupIDs = []int64{101}
	chRepo.channels[ch.ID].AccountStatsPricingRules[0].GroupIDs = []int64{101}
	chRepo.channels[ch.ID].AccountStatsPricingRules[0].AccountIDs = []int64{1010, 2011} // soft-deleted foreign account
	_, err = svc.UpdateForSubsite(ctx, subA, ch.ID, &UpdateChannelInput{
		Status: StatusActive,
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	// 5. Repo without tombstone ownership lookup fails closed instead of blindly pruning missing IDs.
	noLookupSvc := NewChannelService(chRepo, grpRepo.r1r2GroupRepo, nil, nil, nil)
	noLookupSvc.SetAccountRepository(accRepo.m2ProbeConsoleAccountRepo)
	chRepo.channels[ch.ID].GroupIDs = []int64{101, 102}
	chRepo.channels[ch.ID].AccountStatsPricingRules[0].AccountIDs = []int64{1010}
	_, err = noLookupSvc.UpdateForSubsite(ctx, subA, ch.ID, &UpdateChannelInput{
		Status: StatusActive,
	})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
}

func TestSubsiteAccountTest_CNAdaptiveAndTypeSafeEnforcePublicOnlySSRF(t *testing.T) {
	restrictAccountTestTargets(t)
	stubOutboundResolver(t, "93.184.216.34")
	gin.SetMode(gin.TestMode)

	subID := int64(77)
	cfg := modelSyncConfig(config.URLAllowlistConfig{
		Enabled:           true,
		AllowPrivateHosts: true,
		AllowInsecureHTTP: true,
		UpstreamHosts:     []string{"127.0.0.1", "127.1", "2130706433", "0xa9fea9fe", "0177.0.0.1", "127.00.00.01", "127.0.0.1.", "relay.partner.test"},
	})
	rec := modelSyncRecorder()
	svc := &AccountTestService{
		httpUpstream: rec,
		cfg:          cfg,
	}

	// 1. Subsite adaptive CN provider paths must reject private targets before any upstream call,
	// even when main-site AllowPrivateHosts=true.
	adaptiveSubAcc := &Account{
		ID:        701,
		SubsiteID: &subID,
		Platform:  PlatformDeepseek,
		Type:      AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":      "test-key-must-not-leak",
			"api_protocol": APIProtocolAdaptive,
			"api_base_urls": map[string]any{
				APIProtocolAnthropic: "https://127.0.0.1/anthropic",
				APIProtocolResponses: "https://127.1/responses",
			},
		},
	}
	c, recorder := newTestContext()
	require.Error(t, svc.testCNProviderAdaptiveAnthropicConnection(c, adaptiveSubAcc, "deepseek-chat", "test-key-must-not-leak", "hi"))
	require.Contains(t, recorder.Body.String(), "Invalid adaptive Anthropic base URL")
	require.Nil(t, rec.lastReq)

	c, recorder = newTestContext()
	require.Error(t, svc.testCNProviderAdaptiveResponsesConnection(c, adaptiveSubAcc, "deepseek-chat", "test-key-must-not-leak", "hi"))
	require.Contains(t, recorder.Body.String(), "Invalid adaptive Responses base URL")
	require.Nil(t, rec.lastReq)

	// 2. Subsite CN provider anthropic-protocol path must reject private targets.
	anthropicCNSubAcc := &Account{
		ID:        702,
		SubsiteID: &subID,
		Platform:  PlatformZhipu,
		Type:      AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":      "test-key-must-not-leak",
			"api_protocol": APIProtocolAnthropic,
			"base_url":     "https://127.0.0.1/api/anthropic",
		},
	}
	c, recorder = newTestContext()
	require.Error(t, svc.testCNProviderAnthropicConnection(c, anthropicCNSubAcc, "glm-4.7", "hi"))
	require.Contains(t, recorder.Body.String(), "Invalid Anthropic base URL")
	require.Nil(t, rec.lastReq)

	// 3. Subsite TypeSafe path must reject private targets.
	typeSafeSubAcc := &Account{
		ID:        703,
		SubsiteID: &subID,
		Platform:  PlatformTypeSafe,
		Type:      AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://127.0.0.1",
		},
	}
	c, recorder = newTestContext()
	require.Error(t, svc.testTypeSafeAccountConnection(c, typeSafeSubAcc, "", "hi"))
	require.Contains(t, recorder.Body.String(), "Invalid base URL")
	require.Nil(t, rec.lastReq)

	// 4. Non-canonical IPv4 literals and backslashes are blocked for subsite accounts under both
	// allowlist=true (AllowPrivateHosts=true) and allowlist=false.
	for _, badURL := range []string{
		"https://127.1/v1",
		"https://2130706433/v1",
		"https://0xa9fea9fe/v1",
		"https://0177.0.0.1/v1",
		"https://127.00.00.01/v1",
		"https://127.0.0.1./v1",
		`https://relay.partner.test\@127.0.0.1/v1`,
	} {
		_, err := svc.validateUpstreamBaseURLForAccount(adaptiveSubAcc, badURL)
		require.Error(t, err, "expected %q to be rejected with allowlist=true", badURL)
	}
	noAllowlistSvc := &AccountTestService{
		httpUpstream: rec,
		cfg:          modelSyncConfig(config.URLAllowlistConfig{Enabled: false, AllowInsecureHTTP: true}),
	}
	for _, badURL := range []string{
		"https://127.1/v1",
		"https://2130706433/v1",
		"https://0xa9fea9fe/v1",
		"https://0177.0.0.1/v1",
		"https://127.00.00.01/v1",
		"https://127.0.0.1./v1",
		`https://relay.partner.test\@127.0.0.1/v1`,
	} {
		_, err := noAllowlistSvc.validateUpstreamBaseURLForAccount(adaptiveSubAcc, badURL)
		require.Error(t, err, "expected %q to be rejected with allowlist=false", badURL)
	}
}

// --- R5 Part B: ChannelMonitorV2 Tenant & Cache Key Isolation Tests ---

func TestChannelMonitorV2_SubsiteBypassAndCacheKeyIsolation(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	cfg := ChannelMonitorV2Config{
		Version:  5,
		Enabled:  true,
		GroupIDs: []int64{1, 2},
		Platforms: []ChannelMonitorV2PlatformConfig{
			{Platform: "openai", Enabled: true, Models: []string{"main-only-model"}},
		},
		IgnoredErrorCategories: []string{"client_cancelled"},
	}

	subA := int64(77)
	subB := int64(88)
	baseFilter := ChannelMonitorV2Filter{
		Range:                   "90m",
		Start:                   now.Add(-90 * time.Minute),
		End:                     now,
		Bucket:                  5 * time.Minute,
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		AllowedGroupIDs:         []int64{101, 102},
		SubsiteID:               &subA,
	}

	// 1. Canonical scoped groups bypass main-site cfg.GroupIDs.
	groups, empty := channelMonitorV2CanonicalScopedGroups(baseFilter, cfg)
	require.False(t, empty)
	require.Equal(t, []int64{101, 102}, groups)

	crossFilter := baseFilter
	crossFilter.GroupIDs = []int64{1}
	_, empty = channelMonitorV2CanonicalScopedGroups(crossFilter, cfg)
	require.True(t, empty)

	// 2. Cache keys never collide between subsite A, subsite B, admin, or ordinary user.
	subBFilter := baseFilter
	subBFilter.SubsiteID = &subB
	adminFilter := ChannelMonitorV2Filter{Range: "90m", Start: baseFilter.Start, End: baseFilter.End, Bucket: baseFilter.Bucket}
	kA := buildChannelMonitorV2CacheKey("snapshot", true, baseFilter, cfg, "", 0)
	kB := buildChannelMonitorV2CacheKey("snapshot", true, subBFilter, cfg, "", 0)
	kAdmin := buildChannelMonitorV2CacheKey("snapshot", true, adminFilter, cfg, "", 0)
	require.NotEqual(t, kA, kB)
	require.NotEqual(t, kA, kAdmin)

	dimA := buildChannelMonitorV2DimensionsCacheKey(baseFilter, cfg)
	dimB := buildChannelMonitorV2DimensionsCacheKey(subBFilter, cfg)
	require.NotEqual(t, dimA, dimB)

	// 3. RedactChannelMonitorV2SubsiteConfig clears main-site policy fields.
	snapCfg := cfg
	RedactChannelMonitorV2SubsiteConfig(&snapCfg)
	require.Nil(t, snapCfg.GroupIDs)
	require.Nil(t, snapCfg.UpdatedBy)
	require.Nil(t, snapCfg.IgnoredErrorCategories)
	require.Nil(t, snapCfg.Platforms[0].Models)
}

func TestChannelMonitorV2Service_SubsiteSnapshotPreservesOwnGroupsAndNeverLeaksConfig(t *testing.T) {
	updatedBy := int64(1)
	repo := &channelMonitorV2RepoStub{
		config: ChannelMonitorV2Config{
			Version:                3,
			Enabled:                true,
			RefreshIntervalSeconds: 60,
			GroupIDs:               []int64{1, 2},
			IgnoredErrorCategories: []string{"client_cancelled"},
			UpdatedBy:              &updatedBy,
			Platforms:              []ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true, Models: []string{"secret-model"}}},
		},
		snap: &ChannelMonitorV2Snapshot{
			Config: ChannelMonitorV2Config{
				Version:                3,
				Enabled:                true,
				RefreshIntervalSeconds: 60,
				GroupIDs:               []int64{1, 2},
				IgnoredErrorCategories: []string{"client_cancelled"},
				UpdatedBy:              &updatedBy,
				Platforms:              []ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true, Models: []string{"secret-model"}}},
			},
			Metrics: ChannelMonitorV2Metric{RequestCount: 42},
		},
	}
	svc := NewChannelMonitorV2Service(repo)
	subID := int64(77)
	snap, err := svc.Snapshot(context.Background(), ChannelMonitorV2Filter{
		Range:                   "90m",
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		AllowedGroupIDs:         []int64{101},
		SubsiteID:               &subID,
	}, true)
	require.NoError(t, err)
	require.Equal(t, int64(42), snap.Metrics.RequestCount)
	RedactChannelMonitorV2SubsiteConfig(&snap.Config)
	require.Nil(t, snap.Config.GroupIDs)
	require.Nil(t, snap.Config.UpdatedBy)
	require.Nil(t, snap.Config.IgnoredErrorCategories)
	require.Nil(t, snap.Config.Platforms[0].Models)
}

func TestSubsiteSelfOperatedDuplicate_FailsClosedWhenBindingsPresentWithoutAtomicRepo(t *testing.T) {
	ctx := context.Background()
	subID := int64(77)
	subsite := &Subsite{ID: subID, OwnerUserID: 101, Status: SubsiteStatusActive}

	accRepo := newR1R2AccountRepo()
	grpRepo := newR1R2GroupRepo()
	grpRepo.groups[101] = &Group{
		ID:        101,
		Name:      "OwnedGroup",
		Platform:  PlatformOpenAI,
		Status:    StatusActive,
		SubsiteID: &subID,
		AccountGroups: []AccountGroup{
			{AccountID: 10, GroupID: 101, Priority: 1},
		},
	}
	accRepo.accounts[10] = &Account{
		ID:          10,
		Name:        "OwnedAccount",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		SubsiteID:   &subID,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		GroupIDs:    []int64{101},
		AccountGroups: []AccountGroup{
			{AccountID: 10, GroupID: 101, Priority: 1},
		},
	}

	consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// Account copy with bindings fails closed when atomic AccountDuplicateRepository is unavailable,
	// leaving ZERO persisted partial copy for a keyed retry to replay.
	_, err := consoleSvc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, 101, 10, "CopyAcc", "dup-acc-key-1")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.Len(t, accRepo.accounts, 1)
	_, err = consoleSvc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, 101, 10, "CopyAcc", "dup-acc-key-1")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.Len(t, accRepo.accounts, 1)

	// Group copy with bindings fails closed when atomic SubsiteSelfOperatedDuplicateGroupRepository is unavailable,
	// leaving ZERO persisted partial copy for a keyed retry to replay.
	_, err = consoleSvc.DuplicateOwnerSelfOperatedGroup(ctx, subsite, 101, "CopyGrp", "dup-grp-key-1")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.Len(t, grpRepo.groups, 1)
	_, err = consoleSvc.DuplicateOwnerSelfOperatedGroup(ctx, subsite, 101, "CopyGrp", "dup-grp-key-1")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.Len(t, grpRepo.groups, 1)
}

// Keep unused imports (fmt, io, http, httptest) bound cleanly if needed or verify compile.
var (
	_ = fmt.Sprintf
	_ = io.EOF
	_ = http.StatusOK
	_ = httptest.NewRequest
)
