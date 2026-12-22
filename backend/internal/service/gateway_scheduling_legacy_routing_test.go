//go:build unit

package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

type gw09AccountRepo struct {
	AccountRepository
	accounts           []Account
	singleListCalls    atomic.Int32
	mixedListCalls     atomic.Int32
	lastSinglePlatform string
	lastMixedPlatforms []string
}

func (r *gw09AccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
	r.singleListCalls.Add(1)
	r.lastSinglePlatform = platform
	return r.filter(groupID, []string{platform}), nil
}

func (r *gw09AccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, groupID int64, platforms []string) ([]Account, error) {
	r.mixedListCalls.Add(1)
	r.lastMixedPlatforms = append([]string(nil), platforms...)
	return r.filter(groupID, platforms), nil
}

func (r *gw09AccountRepo) filter(groupID int64, platforms []string) []Account {
	allowed := make(map[string]struct{}, len(platforms))
	for _, p := range platforms {
		allowed[p] = struct{}{}
	}
	out := make([]Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if _, ok := allowed[acc.Platform]; !ok {
			continue
		}
		for _, ag := range acc.AccountGroups {
			if ag.GroupID == groupID {
				out = append(out, acc)
				break
			}
		}
	}
	return out
}

type gw09GroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *gw09GroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	if g, ok := r.groups[id]; ok {
		return g, nil
	}
	return nil, ErrGroupNotFound
}

func (r *gw09GroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	return r.GetByID(context.Background(), id)
}

type gw09StickyCache struct {
	GatewayCache
	accountID int64
}

func (c *gw09StickyCache) GetSessionAccountID(context.Context, int64, string) (int64, error) {
	if c.accountID > 0 {
		return c.accountID, nil
	}
	return 0, ErrStickySessionNotFound
}

func (c *gw09StickyCache) SetSessionAccountID(_ context.Context, _ int64, _ string, accountID int64, _ time.Duration) error {
	c.accountID = accountID
	return nil
}

func (c *gw09StickyCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (c *gw09StickyCache) DeleteSessionAccountID(context.Context, int64, string) error {
	c.accountID = 0
	return nil
}

func newGW09Account(id int64, groupID int64, platform, accType string, mixed bool) Account {
	extra := map[string]any{}
	if mixed {
		extra["mixed_scheduling"] = true
	}
	return Account{
		ID:          id,
		Name:        "gw09-acc",
		Platform:    platform,
		Type:        accType,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    10,
		Credentials: map[string]any{"api_key": "test-cred-orig"},
		Extra:       extra,
		AccountGroups: []AccountGroup{
			{AccountID: id, GroupID: groupID, Priority: 10},
		},
	}
}

func TestGatewayLegacyModelRouting_ForcePlatformParity(t *testing.T) {
	groupID := int64(501)
	group := &Group{
		ID:                  groupID,
		Name:                "gw09-force-platform",
		Platform:            PlatformAnthropic,
		Status:              StatusActive,
		ModelRoutingEnabled: true,
		ModelRouting: map[string][]int64{
			"claude-sonnet-4-5": {1, 2},
		},
	}

	nativeAcc := newGW09Account(1, groupID, PlatformAnthropic, AccountTypeAPIKey, false)
	mixedAcc := newGW09Account(2, groupID, PlatformAntigravity, AccountTypeOAuth, true)
	mixedAcc.Priority = 1 // higher priority than nativeAcc if included

	t.Run("single_platform_honors_non_empty_force_platform", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{nativeAcc, mixedAcc}}
		svc := &GatewayService{
			accountRepo: repo,
			groupRepo:   &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
		}
		ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAnthropic)
		sel, err := svc.selectAccountForModelWithPlatform(ctx, &groupID, "", "claude-sonnet-4-5", nil, PlatformAnthropic)
		require.NoError(t, err)
		require.NotNil(t, sel)
		require.Equal(t, int64(1), sel.ID)
		require.Equal(t, int32(1), repo.singleListCalls.Load(), "hasForcePlatform=true must query single-platform list")
		require.Equal(t, PlatformAnthropic, repo.lastSinglePlatform)
		require.Equal(t, int32(0), repo.mixedListCalls.Load())
	})

	t.Run("single_platform_treats_empty_force_platform_as_false", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{nativeAcc, mixedAcc}}
		svc := &GatewayService{
			accountRepo: repo,
			groupRepo:   &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
		}
		ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, "")
		sel, err := svc.selectAccountForModelWithPlatform(ctx, &groupID, "", "claude-sonnet-4-5", nil, PlatformAnthropic)
		require.NoError(t, err)
		require.NotNil(t, sel)
		require.Equal(t, int32(0), repo.singleListCalls.Load())
		require.Equal(t, int32(1), repo.mixedListCalls.Load(), "empty ForcePlatform must behave as hasForcePlatform=false")
	})

	t.Run("mixed_scheduling_always_passes_hasForcePlatform_false", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{nativeAcc, mixedAcc}}
		svc := &GatewayService{
			accountRepo: repo,
			groupRepo:   &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
		}
		ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAnthropic)
		sel, err := svc.selectAccountWithMixedScheduling(ctx, &groupID, "", "claude-sonnet-4-5", nil, PlatformAnthropic)
		require.NoError(t, err)
		require.NotNil(t, sel)
		require.Equal(t, int64(2), sel.ID, "mixed path ignores ForcePlatform and selects higher-priority mixed Antigravity account")
		require.Equal(t, int32(0), repo.singleListCalls.Load())
		require.Equal(t, int32(1), repo.mixedListCalls.Load())
		require.Equal(t, []string{PlatformAnthropic, PlatformAntigravity}, repo.lastMixedPlatforms)
	})
}

func TestGatewayLegacyModelRouting_GeminiOnlyOAuthTieBreak(t *testing.T) {
	groupID := int64(502)
	geminiAPIKey := newGW09Account(10, groupID, PlatformGemini, AccountTypeAPIKey, false)
	antigravityOAuth := newGW09Account(11, groupID, PlatformAntigravity, AccountTypeOAuth, true)
	geminiOAuth := newGW09Account(12, groupID, PlatformGemini, AccountTypeOAuth, false)

	t.Run("mixed_path_geminiOnlyOAuthTieBreak_blocks_antigravity_oauth_over_gemini_apikey", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{geminiAPIKey, antigravityOAuth}}
		svc := &GatewayService{accountRepo: repo}
		res, err := svc.selectLegacyModelRoutedAccount(context.Background(), legacyModelRoutingOptions{
			groupID:                 &groupID,
			platform:                PlatformGemini,
			routingAccountIDs:       []int64{10, 11},
			preferOAuth:             true,
			mixedScheduling:         true,
			allowForcePlatform:      false,
			geminiOnlyOAuthTieBreak: true,
			debugPrefix:             "legacy mixed routed",
		})
		require.NoError(t, err)
		require.NotNil(t, res.selected)
		require.Equal(t, int64(10), res.selected.ID, "Antigravity OAuth must NOT beat Gemini APIKey under geminiOnlyOAuthTieBreak")
	})

	t.Run("mixed_path_geminiOnlyOAuthTieBreak_prefers_gemini_oauth_over_gemini_apikey", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{geminiAPIKey, geminiOAuth}}
		svc := &GatewayService{accountRepo: repo}
		res, err := svc.selectLegacyModelRoutedAccount(context.Background(), legacyModelRoutingOptions{
			groupID:                 &groupID,
			platform:                PlatformGemini,
			routingAccountIDs:       []int64{10, 12},
			preferOAuth:             true,
			mixedScheduling:         true,
			allowForcePlatform:      false,
			geminiOnlyOAuthTieBreak: true,
			debugPrefix:             "legacy mixed routed",
		})
		require.NoError(t, err)
		require.NotNil(t, res.selected)
		require.Equal(t, int64(12), res.selected.ID, "Gemini OAuth must beat Gemini APIKey when both are never-used")
	})

	t.Run("single_platform_rule_prefers_oauth_without_gemini_only_guard", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{geminiAPIKey, antigravityOAuth}}
		svc := &GatewayService{accountRepo: repo}
		res, err := svc.selectLegacyModelRoutedAccount(context.Background(), legacyModelRoutingOptions{
			groupID:                 &groupID,
			platform:                PlatformGemini,
			routingAccountIDs:       []int64{10, 11},
			preferOAuth:             true,
			mixedScheduling:         false,
			allowForcePlatform:      false,
			geminiOnlyOAuthTieBreak: false,
			debugPrefix:             "legacy routed",
		})
		require.NoError(t, err)
		require.NotNil(t, res.selected)
		require.Equal(t, int64(11), res.selected.ID, "single-platform tie-break does not require both accounts to be PlatformGemini")
	})
}

func TestGatewayLegacyModelRouting_AccountsLoadedReuseOnFallback(t *testing.T) {
	groupID := int64(503)
	group := &Group{
		ID:                  groupID,
		Name:                "gw09-fallback-reuse",
		Platform:            PlatformAnthropic,
		Status:              StatusActive,
		ModelRoutingEnabled: true,
		ModelRouting: map[string][]int64{
			"claude-sonnet-4-5": {999}, // unavailable/missing routed account -> fallback to normal selection
		},
	}
	fallbackAcc := newGW09Account(20, groupID, PlatformAnthropic, AccountTypeAPIKey, false)

	t.Run("single_platform_reuses_loaded_accounts_without_second_query", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{fallbackAcc}}
		svc := &GatewayService{
			accountRepo: repo,
			groupRepo:   &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
		}
		ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAnthropic)
		sel, err := svc.selectAccountForModelWithPlatform(ctx, &groupID, "", "claude-sonnet-4-5", nil, PlatformAnthropic)
		require.NoError(t, err)
		require.NotNil(t, sel)
		require.Equal(t, int64(20), sel.ID)
		require.Equal(t, int32(1), repo.singleListCalls.Load()+repo.mixedListCalls.Load(), "fallback must reuse accountsLoaded instead of re-querying")
	})

	t.Run("mixed_scheduling_reuses_loaded_accounts_without_second_query", func(t *testing.T) {
		repo := &gw09AccountRepo{accounts: []Account{fallbackAcc}}
		svc := &GatewayService{
			accountRepo: repo,
			groupRepo:   &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
		}
		sel, err := svc.selectAccountWithMixedScheduling(context.Background(), &groupID, "", "claude-sonnet-4-5", nil, PlatformAnthropic)
		require.NoError(t, err)
		require.NotNil(t, sel)
		require.Equal(t, int64(20), sel.ID)
		require.Equal(t, int32(1), repo.singleListCalls.Load()+repo.mixedListCalls.Load(), "mixed fallback must reuse accountsLoaded instead of re-querying")
	})
}

func TestGatewayLegacyModelRouting_IsolateSelectedAccountParity(t *testing.T) {
	groupID := int64(504)
	group := &Group{
		ID:                  groupID,
		Name:                "gw09-isolate",
		Platform:            PlatformAnthropic,
		Status:              StatusActive,
		ModelRoutingEnabled: true,
		ModelRouting: map[string][]int64{
			"claude-sonnet-4-5": {30, 31},
		},
	}

	t.Run("sticky_hit_isolates_snapshot_account_pointer_and_maps", func(t *testing.T) {
		for _, mixed := range []bool{false, true} {
			name := "single_platform"
			if mixed {
				name = "mixed_scheduling"
			}
			t.Run(name, func(t *testing.T) {
				cachedAcc := newGW09Account(30, groupID, PlatformAnthropic, AccountTypeAPIKey, false)
				cachedAcc.Extra["tag"] = "orig-tag"
				cachedPtr := &cachedAcc

				snapCache := &snapshotHydrationCache{
					accounts: map[int64]*Account{cachedAcc.ID: cachedPtr},
					snapshot: []*Account{cachedPtr},
				}
				svc := &GatewayService{
					groupRepo:         &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
					cache:             &gw09StickyCache{accountID: cachedAcc.ID},
					schedulerSnapshot: NewSchedulerSnapshotService(snapCache, nil, nil, nil, nil),
				}

				var (
					sel *Account
					err error
				)
				if mixed {
					sel, err = svc.selectAccountWithMixedScheduling(context.Background(), &groupID, "sess-gw09", "claude-sonnet-4-5", nil, PlatformAnthropic)
				} else {
					sel, err = svc.selectAccountForModelWithPlatform(context.Background(), &groupID, "sess-gw09", "claude-sonnet-4-5", nil, PlatformAnthropic)
				}
				require.NoError(t, err)
				require.NotNil(t, sel)
				require.Equal(t, int64(30), sel.ID)
				require.NotSame(t, cachedPtr, sel, "sticky hit must return an isolated clone, not raw snapshot pointer")

				// Mutating returned account maps must NOT mutate the cached snapshot entry.
				sel.Credentials["api_key"] = "mutated-cred"
				sel.Extra["tag"] = "mutated-tag"
				require.Equal(t, "test-cred-orig", cachedPtr.Credentials["api_key"])
				require.Equal(t, "orig-tag", cachedPtr.Extra["tag"])
			})
		}
	})

	t.Run("candidate_select_returns_slice_element_without_extra_clone", func(t *testing.T) {
		acc := newGW09Account(31, groupID, PlatformAnthropic, AccountTypeAPIKey, false)
		acc.Extra["tag"] = "orig-tag"
		repo := &gw09AccountRepo{accounts: []Account{acc}}
		svc := &GatewayService{
			accountRepo: repo,
			groupRepo:   &gw09GroupRepo{groups: map[int64]*Group{groupID: group}},
		}

		res, err := svc.selectLegacyModelRoutedAccount(context.Background(), legacyModelRoutingOptions{
			groupID:                 &groupID,
			requestedModel:          "claude-sonnet-4-5",
			platform:                PlatformAnthropic,
			routingAccountIDs:       []int64{31},
			mixedScheduling:         false,
			allowForcePlatform:      false,
			geminiOnlyOAuthTieBreak: false,
			debugPrefix:             "legacy routed",
		})
		require.NoError(t, err)
		require.NotNil(t, res.selected)
		require.Len(t, res.accounts, 1)
		// selected points directly into the freshly loaded accounts slice (no redundant double clone).
		require.Same(t, &res.accounts[0], res.selected)
	})
}
