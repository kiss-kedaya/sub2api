//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// Inline Major #4: Pre-team gateways cap credentials at MaxAPIKeyCredentialBytes (128)
// and hash sha256(presented). The team hash domain prefix must exceed 128 bytes and
// contain NUL/CRLF so no value accepted by a pre-team gateway can reproduce HashTeamAPIKey(k).
func TestHashTeamAPIKey_UnreproducibleByPreTeamGateway(t *testing.T) {
	t.Parallel()

	require.Greater(t, len(teamAPIKeyHashDomainPrefix), MaxAPIKeyCredentialBytes)
	require.True(t, strings.Contains(teamAPIKeyHashDomainPrefix, "\x00"))
	require.True(t, strings.Contains(teamAPIKeyHashDomainPrefix, "\r\n"))

	sampleKey := "team-cred-sample-0123456789abcdef"
	require.LessOrEqual(t, len(sampleKey), MaxAPIKeyCredentialBytes)
	teamDigest := HashTeamAPIKey(sampleKey)
	require.Len(t, teamDigest, APIKeyHashHexLen)
	require.NotEqual(t, HashAPIKey(sampleKey), teamDigest)
	require.Greater(t, len(teamAPIKeyHashDomainPrefix+sampleKey), MaxAPIKeyCredentialBytes)
}

// Outside-Diff Major: enqueueCacheWrite must recheck stopped under cacheWriteMu.RLock
// so concurrent Stop() closing cacheWriteChan can never trigger a send-on-closed-channel panic.
func TestBillingCacheService_EnqueueCacheWriteConcurrentStopNoPanic(t *testing.T) {
	t.Parallel()

	for i := 0; i < 20; i++ {
		svc := NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{}, nil)
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for n := 0; n < 50; n++ {
					svc.enqueueCacheWrite(cacheWriteTask{kind: cacheWriteInvalidateTeamBalance, teamID: 9})
				}
			}()
		}
		svc.Stop()
		wg.Wait()
	}
}

type hookedTeamInvalidationCache struct {
	BillingCache
	onInvalidate func(teamID int64) error
}

func (c *hookedTeamInvalidationCache) GetTeamBalance(_ context.Context, _ int64) (float64, error) {
	return 0, errors.New("miss")
}
func (c *hookedTeamInvalidationCache) SetTeamBalance(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *hookedTeamInvalidationCache) SetTeamBalanceIfAbsent(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *hookedTeamInvalidationCache) SetTeamBalanceAtMost(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *hookedTeamInvalidationCache) DeductTeamBalance(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *hookedTeamInvalidationCache) InvalidateTeamBalance(_ context.Context, teamID int64) error {
	if c.onInvalidate != nil {
		return c.onInvalidate(teamID)
	}
	return nil
}

// Inline Major #5: An older InvalidateTeamBalance completing after a newer invalidation
// failure registered a retry must never delete the newer retry entry.
func TestBillingCacheService_ClearTeamInvalidationRetryPreservesNewerRevision(t *testing.T) {
	t.Parallel()

	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	var callCount atomic.Int32

	cache := &hookedTeamInvalidationCache{
		onInvalidate: func(_ int64) error {
			if callCount.Add(1) == 1 {
				close(enteredA)
				<-releaseA
			}
			return nil
		},
	}
	svc := NewBillingCacheService(cache, nil, nil, nil, nil, nil, &config.Config{}, nil)
	defer svc.Stop()

	doneA := make(chan error, 1)
	go func() {
		doneA <- svc.InvalidateTeamBalance(context.Background(), 42)
	}()

	select {
	case <-enteredA:
	case <-time.After(2 * time.Second):
		t.Fatal("invalidation A did not enter cache")
	}

	// Newer invalidation B fails and records a retry entry with a fresh revision.
	svc.markTeamBalanceInvalidationRetry(42)
	svc.teamRetryMu.Lock()
	revB := svc.teamRetryPending[42].rev
	svc.teamRetryMu.Unlock()
	require.Greater(t, revB, uint64(0))

	// Release A; A must NOT delete B's newer retry entry.
	close(releaseA)
	require.NoError(t, <-doneA)

	svc.teamRetryMu.Lock()
	entry, stillPending := svc.teamRetryPending[42]
	svc.teamRetryMu.Unlock()
	require.True(t, stillPending, "older invalidation A must not clear newer retry B")
	require.Equal(t, revB, entry.rev)

	// A fresh invalidation owning revB clears its own entry upon success.
	require.NoError(t, svc.invalidateTeamBalanceAtRevision(context.Background(), 42, revB))
	svc.teamRetryMu.Lock()
	_, stillPending = svc.teamRetryPending[42]
	svc.teamRetryMu.Unlock()
	require.False(t, stillPending)
}

type failingTeamHashAPIKeyRepo struct {
	APIKeyRepository
	TeamAPIKeyRepository
	mu        sync.Mutex
	key       *APIKey
	dbLookups int
	listCalls int
}

func (r *failingTeamHashAPIKeyRepo) GetByKeyForAuth(_ context.Context, _ string) (*APIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dbLookups++
	cp := *r.key
	if r.key.Team != nil {
		t := *r.key.Team
		cp.Team = &t
	}
	if r.key.TeamMember != nil {
		m := *r.key.TeamMember
		cp.TeamMember = &m
	}
	if r.key.User != nil {
		u := *r.key.User
		cp.User = &u
	}
	return &cp, nil
}

func (r *failingTeamHashAPIKeyRepo) ListKeyHashesByTeamID(_ context.Context, _ int64) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listCalls++
	return nil, errors.New("db temporarily unavailable")
}

type teamEpochAuthCacheStub struct {
	mu        sync.Mutex
	entries   map[string]*APIKeyAuthCacheEntry
	epochs    map[int64]int64
	published []string
}

func (c *teamEpochAuthCacheStub) GetCreateAttemptCount(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *teamEpochAuthCacheStub) IncrementCreateAttemptCount(context.Context, int64) error {
	return nil
}
func (c *teamEpochAuthCacheStub) IncrementCreateCount(context.Context, int64, time.Duration) (int64, error) {
	return 1, nil
}
func (c *teamEpochAuthCacheStub) IncrementDailyUsage(context.Context, string) error { return nil }
func (c *teamEpochAuthCacheStub) SetDailyUsageExpiry(context.Context, string, time.Duration) error {
	return nil
}
func (c *teamEpochAuthCacheStub) GetAuthCache(_ context.Context, key string) (*APIKeyAuthCacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, errors.New("miss")
	}
	cp := *e
	if e.Snapshot != nil {
		snap := *e.Snapshot
		cp.Snapshot = &snap
	}
	return &cp, nil
}
func (c *teamEpochAuthCacheStub) SetAuthCache(_ context.Context, key string, entry *APIKeyAuthCacheEntry, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*APIKeyAuthCacheEntry)
	}
	cp := *entry
	if entry.Snapshot != nil {
		snap := *entry.Snapshot
		cp.Snapshot = &snap
	}
	c.entries[key] = &cp
	return nil
}
func (c *teamEpochAuthCacheStub) DeleteAuthCache(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
	return nil
}
func (c *teamEpochAuthCacheStub) PublishAuthCacheInvalidation(_ context.Context, cacheKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.published = append(c.published, cacheKey)
	return nil
}
func (c *teamEpochAuthCacheStub) SubscribeAuthCacheInvalidation(context.Context, func(string)) error {
	return nil
}
func (c *teamEpochAuthCacheStub) GetTeamAuthEpoch(_ context.Context, teamID int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epochs[teamID], nil
}
func (c *teamEpochAuthCacheStub) BumpTeamAuthEpoch(_ context.Context, teamID int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epochs == nil {
		c.epochs = make(map[int64]int64)
	}
	c.epochs[teamID]++
	return c.epochs[teamID], nil
}

// Arch Major #1: Even if both ListKeyHashesByTeamID lookups fail during team
// disablement, team-level epoch invalidation must evict stale L1 and L2 snapshots
// immediately so cached team keys cannot retain gateway authority.
func TestAPIKeyService_InvalidateAuthCacheByTeamID_EvictsEvenWhenHashLookupFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	teamID := int64(77)
	plaintext := "team-auth-evict-test-credential"
	repo := &failingTeamHashAPIKeyRepo{
		key: &APIKey{
			ID:     101,
			UserID: 55,
			TeamID: &teamID,
			Status: StatusActive,
			User:   &User{ID: 55, Status: StatusActive},
			Team:   &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive},
			TeamMember: &APIKeyTeamMemberContext{
				ID:     1,
				Role:   TeamRoleMember,
				Status: TeamMemberStatusActive,
			},
		},
	}
	cache := &teamEpochAuthCacheStub{}
	cfg := &config.Config{
		APIKeyAuth: config.APIKeyAuthCacheConfig{
			L1Size:       100,
			L1TTLSeconds: 60,
			L2TTLSeconds: 300,
		},
	}
	svcA := NewAPIKeyService(repo, nil, nil, nil, nil, cache, cfg)
	svcB := NewAPIKeyService(repo, nil, nil, nil, nil, cache, cfg)

	// Warm both L1 (svcA) and shared L2 (Redis).
	loaded, err := svcA.GetByKey(ctx, plaintext)
	require.NoError(t, err)
	require.Equal(t, TeamStatusActive, loaded.Team.Status)
	if svcA.authCacheL1 != nil {
		svcA.authCacheL1.Wait()
	}

	// Disable the team in DB; ListKeyHashesByTeamID fails on both attempts.
	repo.mu.Lock()
	repo.key.Team.Status = TeamStatusDisabled
	repo.mu.Unlock()
	svcA.InvalidateAuthCacheByTeamID(ctx, teamID)

	repo.mu.Lock()
	require.Equal(t, 2, repo.listCalls, "both initial and retry hash lookups must have been attempted")
	repo.mu.Unlock()

	// Local L1 on svcA must reject stale snapshot and reload disabled team immediately.
	afterA, err := svcA.GetByKey(ctx, plaintext)
	require.NoError(t, err)
	require.Equal(t, TeamStatusDisabled, afterA.Team.Status)

	// Peer instance svcB reading stale L2 entry (never deleted by hash) must also
	// reject it via the bumped Redis TeamAuthEpoch and reload disabled team from DB.
	afterB, err := svcB.GetByKey(ctx, plaintext)
	require.NoError(t, err)
	require.Equal(t, TeamStatusDisabled, afterB.Team.Status)

	// Verify pubsub broadcast message can evict a peer's L1 directly.
	cache.mu.Lock()
	published := append([]string(nil), cache.published...)
	cache.mu.Unlock()
	require.Contains(t, published, formatTeamAuthCacheInvalidation(teamID, 1))
}

// Inline Major #6: When adjustClaudeFallbackMultiplierWithSubsite selects an
// Anthropic candidate group different from billingGroup, settlement must use the
// selected candidate's paired multiplier and floor rate rather than billingGroup's.
func TestGatewayService_ClaudeFallbackPairsAnthropicCandidateSpreadMetadata(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	subID := int64(89)
	grokGID := int64(21)
	anthropicGID := int64(31)
	teamID := int64(45)
	userID := int64(502)

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 890, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
		},
		distGroups: []SubsiteDistributableGroup{
			// Grok billingGroup: rate 0.8, floor 0.6 (spread ratio 0.2/0.8 = 0.25).
			{ID: grokGID, RateMultiplier: 0.6, SubsiteDistributable: true},
			// Anthropic candidate: rate 1.5, floor 1.2 (spread ratio 0.3/1.5 = 0.20).
			{ID: anthropicGID, RateMultiplier: 1.2, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: grokGID, Enabled: true, RateMultiplier: 0.8},
				{SubsiteID: subID, GroupID: anthropicGID, Enabled: true, RateMultiplier: 1.5},
			},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	billingSvc := NewBillingService(nil, nil)
	deferred := NewDeferredService(nil, nil, time.Minute)
	defer deferred.Stop()

	inputPrice := 1.0
	outputPrice := 1.0
	grokGroup := &Group{
		ID:             grokGID,
		Platform:       PlatformGrok,
		RateMultiplier: 0.6,
		Status:         StatusActive,
		ModelPricing: []ChannelModelPricing{{
			Platform:    PlatformGrok,
			Models:      []string{"claude-sonnet-4-5"},
			BillingMode: BillingModeToken,
			InputPrice:  &inputPrice,
			OutputPrice: &outputPrice,
		}},
	}
	anthropicGroup := &Group{
		ID:             anthropicGID,
		Platform:       PlatformAnthropic,
		RateMultiplier: 1.2,
		Status:         StatusActive,
	}

	newBal := 90.0
	gw := &GatewayService{
		cfg:                   &config.Config{RunMode: config.RunModeStandard},
		billingService:        billingSvc,
		usageLogRepo:          &noopUsageLogRepo{},
		usageBillingRepo:      &stubApplyUsageBillingRepo{res: &UsageBillingApplyResult{Applied: true, TeamUsageDailyRecorded: true, NewBalance: &newBal}},
		deferredService:       deferred,
		subsiteService:        subSvc,
		userGroupRateResolver: newUserGroupRateResolver(nil, nil, time.Minute, nil, "test"),
		groupRepo: &stubGroupRepoByID{groups: map[int64]*Group{
			grokGID:      grokGroup,
			anthropicGID: anthropicGroup,
		}},
	}
	gw.userGroupRateResolver.SetSubsiteService(subSvc)

	apiKey := &APIKey{
		ID:            702,
		UserID:        userID,
		TeamID:        &teamID,
		GroupID:       &grokGID,
		Group:         grokGroup,
		RouteGroupIDs: []int64{grokGID, anthropicGID},
		Team:          &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive, SubsiteID: &subID},
	}
	user := &User{ID: userID, Status: StatusActive, SubsiteID: &subID}
	account := &Account{ID: 902, Platform: PlatformGrok, Type: AccountTypeAPIKey}

	err := gw.RecordUsage(ctx, &RecordUsageInput{
		Result: &ForwardResult{
			RequestID: "req-inline-major-6",
			Model:     "claude-sonnet-4-5",
			Usage:     ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})
	require.NoError(t, err)

	require.Len(t, subRepo.creditCalls, 1)
	credit := subRepo.creditCalls[0]
	billedF, _ := credit.BilledAmount.Float64()
	spreadF, _ := credit.SpreadAmount.Float64()
	platformF, _ := credit.PlatformCost.Float64()
	require.Greater(t, billedF, 0.0)
	// Must use Anthropic candidate's 1.2/1.5 = 0.80 platform ratio and 0.3/1.5 = 0.20 spread ratio
	// (NOT Grok billingGroup's 0.6/0.8 = 0.75 platform ratio and 0.2/0.8 = 0.25 spread ratio!).
	require.InDelta(t, 1.2/1.5, platformF/billedF, 1e-6)
	require.InDelta(t, 0.3/1.5, spreadF/billedF, 1e-6)
}

type stubGroupRepoByID struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *stubGroupRepoByID) GetByID(_ context.Context, id int64) (*Group, error) {
	if g, ok := r.groups[id]; ok {
		return g, nil
	}
	return nil, ErrGroupNotFound
}

func (r *stubGroupRepoByID) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	return r.GetByID(ctx, id)
}

type blockingOwnerTeamSubsiteRepo struct {
	advSubsiteRepo
	createCalled       bool
	updateStatusCalled bool
}

func (r *blockingOwnerTeamSubsiteRepo) CreateSubsite(_ context.Context, _ *Subsite) error {
	r.createCalled = true
	return nil
}

func (r *blockingOwnerTeamSubsiteRepo) UpdateSubsiteStatus(_ context.Context, id int64, status string, _ *int64, _ *string) (*Subsite, error) {
	r.updateStatusCalled = true
	sub := r.subsites[id]
	cp := *sub
	cp.Status = status
	return &cp, nil
}

func (r *blockingOwnerTeamSubsiteRepo) ClearUserSubsiteID(_ context.Context, _ int64) error {
	return ErrSubsiteOwnerInSubsiteTeam
}

// Inline Major #9: ApplySubsite and ApproveSubsite must check owner subsite-team
// conflicts BEFORE committing the subsite write so ErrSubsiteOwnerInSubsiteTeam
// never leaves behind a committed subsite creation or activation.
func TestSubsiteService_ApplyAndApproveCheckOwnerTeamBeforeWrite(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := &blockingOwnerTeamSubsiteRepo{
		advSubsiteRepo: advSubsiteRepo{
			subsites: map[int64]*Subsite{
				55: {ID: 55, OwnerUserID: 505, Status: SubsiteStatusPending, SiteName: "PendingSite"},
			},
		},
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	_, err := svc.ApplySubsite(ctx, 505, "BlockedSite", "", "", "")
	require.ErrorIs(t, err, ErrSubsiteOwnerInSubsiteTeam)
	require.False(t, repo.createCalled, "ApplySubsite must not commit CreateSubsite when owner holds a subsite-scoped team")

	_, err = svc.ApproveSubsite(ctx, 55, 1, "approve")
	require.ErrorIs(t, err, ErrSubsiteOwnerInSubsiteTeam)
	require.False(t, repo.updateStatusCalled, "ApproveSubsite must not commit UpdateSubsiteStatus when owner holds a subsite-scoped team")
}
