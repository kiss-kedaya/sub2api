package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type subsiteScheduledPlanRepoMem struct {
	mu           sync.Mutex
	nextID       int64
	plans        map[int64]*ScheduledTestPlan
	states       map[int64]*ChanshuiAuditState
	deferred     map[int64][]time.Time
	disabledIDs  []int64
	globalAllow  atomic.Bool
	globalCalls  atomic.Int32
	gateAllow    map[int64]bool
	gateClaims   map[int64]int
	gateReleases map[int64]int
}

func newSubsiteScheduledPlanRepoMem() *subsiteScheduledPlanRepoMem {
	r := &subsiteScheduledPlanRepoMem{
		nextID:       100,
		plans:        make(map[int64]*ScheduledTestPlan),
		states:       make(map[int64]*ChanshuiAuditState),
		deferred:     make(map[int64][]time.Time),
		gateAllow:    make(map[int64]bool),
		gateClaims:   make(map[int64]int),
		gateReleases: make(map[int64]int),
	}
	r.globalAllow.Store(true)
	return r
}

func (r *subsiteScheduledPlanRepoMem) Create(_ context.Context, plan *ScheduledTestPlan) (*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	cp := *plan
	cp.ID = r.nextID
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	r.plans[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (r *subsiteScheduledPlanRepoMem) GetByID(_ context.Context, id int64) (*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.plans[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *p
	return &cp, nil
}

func (r *subsiteScheduledPlanRepoMem) ListByAccountID(_ context.Context, accountID int64) ([]*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*ScheduledTestPlan
	for _, p := range r.plans {
		if p.AccountID == accountID {
			cp := *p
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *subsiteScheduledPlanRepoMem) ListDue(_ context.Context, _ time.Time) ([]*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var mainPlans, subPlans []*ScheduledTestPlan
	for _, p := range r.plans {
		if !p.Enabled {
			continue
		}
		cp := *p
		if cp.SubsiteID == nil {
			mainPlans = append(mainPlans, &cp)
		} else {
			subPlans = append(subPlans, &cp)
		}
	}
	return append(mainPlans, subPlans...), nil
}

func (r *subsiteScheduledPlanRepoMem) Update(_ context.Context, plan *ScheduledTestPlan) (*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *plan
	cp.UpdatedAt = time.Now().UTC()
	r.plans[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (r *subsiteScheduledPlanRepoMem) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.plans, id)
	return nil
}

func (r *subsiteScheduledPlanRepoMem) UpdateAfterRun(_ context.Context, id int64, lastRun, nextRun time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.plans[id]; ok {
		p.LastRunAt = &lastRun
		p.NextRunAt = &nextRun
	}
	return nil
}

func (r *subsiteScheduledPlanRepoMem) CountBySubsite(_ context.Context, subsiteID int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.plans {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			n++
		}
	}
	return n, nil
}

func (r *subsiteScheduledPlanRepoMem) CountEnabledQualityBySubsite(_ context.Context, subsiteID int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.plans {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Enabled && p.QualityCheckEnabled {
			n++
		}
	}
	return n, nil
}

func (r *subsiteScheduledPlanRepoMem) CountQualityByAccount(_ context.Context, accountID int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.plans {
		if p.AccountID == accountID && p.QualityCheckEnabled {
			n++
		}
	}
	return n, nil
}

func (r *subsiteScheduledPlanRepoMem) DisablePlan(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disabledIDs = append(r.disabledIDs, id)
	if p, ok := r.plans[id]; ok {
		p.Enabled = false
	}
	return nil
}

func (r *subsiteScheduledPlanRepoMem) GetChanshuiAudit(_ context.Context, id int64) (*ChanshuiAuditState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.states[id]
	if st == nil {
		return nil, nil
	}
	cp := *st
	return &cp, nil
}

func (r *subsiteScheduledPlanRepoMem) SetChanshuiAudit(_ context.Context, id int64, st *ChanshuiAuditState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st == nil {
		delete(r.states, id)
		return nil
	}
	cp := *st
	r.states[id] = &cp
	return nil
}

func (r *subsiteScheduledPlanRepoMem) ReserveChanshuiCreate(_ context.Context) (bool, error) {
	r.globalCalls.Add(1)
	return r.globalAllow.Swap(false), nil
}

func (r *subsiteScheduledPlanRepoMem) DelayChanshuiCreate(_ context.Context, _ time.Duration) error {
	return nil
}

func (r *subsiteScheduledPlanRepoMem) DeferChanshuiPlan(_ context.Context, id int64, next time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deferred[id] = append(r.deferred[id], next)
	return nil
}

func (r *subsiteScheduledPlanRepoMem) ClaimSubsiteAuditGate(_ context.Context, subsiteID int64, _ time.Duration) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gateClaims[subsiteID]++
	allow, exists := r.gateAllow[subsiteID]
	if !exists {
		allow = true
	}
	if allow {
		r.gateAllow[subsiteID] = false
	}
	return allow, nil
}

func (r *subsiteScheduledPlanRepoMem) ReleaseSubsiteAuditGate(_ context.Context, subsiteID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gateReleases[subsiteID]++
	r.gateAllow[subsiteID] = true
	return nil
}

func (r *subsiteScheduledPlanRepoMem) CreateSubsitePlanWithQuota(
	_ context.Context,
	subsiteID int64,
	plan *ScheduledTestPlan,
	limits ScheduledTestSubsiteQuotaLimits,
) (*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	total, enabledQuality, acctQuality := 0, 0, 0
	for _, p := range r.plans {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			total++
			if p.Enabled && p.QualityCheckEnabled {
				enabledQuality++
			}
		}
		if p.AccountID == plan.AccountID && p.QualityCheckEnabled {
			acctQuality++
		}
	}
	if total >= limits.MaxPlans {
		return nil, ErrSubsiteScheduledTestQuotaExceeded
	}
	if plan.QualityCheckEnabled {
		if acctQuality >= limits.MaxQualityPerAccount {
			return nil, ErrSubsiteAccountQualityPlanLimit
		}
		if plan.Enabled && enabledQuality >= limits.MaxEnabledQualityPlans {
			return nil, ErrSubsiteQualityPlanQuotaExceeded
		}
	}
	r.nextID++
	cp := *plan
	cp.ID = r.nextID
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	r.plans[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (r *subsiteScheduledPlanRepoMem) UpdateSubsitePlanWithQuota(
	_ context.Context,
	subsiteID int64,
	updated *ScheduledTestPlan,
	limits ScheduledTestSubsiteQuotaLimits,
) (*ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.plans[updated.ID]
	if !ok || existing.SubsiteID == nil || *existing.SubsiteID != subsiteID {
		return nil, ErrSubsiteScheduledTestPlanNotFound
	}
	if !existing.QualityCheckEnabled && updated.QualityCheckEnabled {
		acctQuality := 0
		for _, p := range r.plans {
			if p.ID != existing.ID && p.AccountID == existing.AccountID && p.QualityCheckEnabled {
				acctQuality++
			}
		}
		if acctQuality >= limits.MaxQualityPerAccount {
			return nil, ErrSubsiteAccountQualityPlanLimit
		}
	}
	if updated.Enabled && updated.QualityCheckEnabled && (!existing.Enabled || !existing.QualityCheckEnabled) {
		enabledQuality := 0
		for _, p := range r.plans {
			if p.ID != existing.ID && p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Enabled && p.QualityCheckEnabled {
				enabledQuality++
			}
		}
		if enabledQuality >= limits.MaxEnabledQualityPlans {
			return nil, ErrSubsiteQualityPlanQuotaExceeded
		}
	}
	cp := *updated
	cp.UpdatedAt = time.Now().UTC()
	r.plans[cp.ID] = &cp
	out := cp
	return &out, nil
}

type subsiteRunnerSubsiteRepoStub struct {
	SubsiteRepository
	subsites map[int64]*Subsite
}

func (r *subsiteRunnerSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

type subsiteGroupPauseAccountRepo struct {
	AccountRepository
	accounts                []Account
	clearedTempIDs          []int64
	schedulableIDs          []int64
	clearedChanshuiIDs      []int64
	clearedChanshuiSubsites []*int64
	releasedPlanCalls       [][2]int64
}

func (r *subsiteGroupPauseAccountRepo) ListByGroup(_ context.Context, _ int64) ([]Account, error) {
	return r.accounts, nil
}

func (r *subsiteGroupPauseAccountRepo) ClearTempUnschedulable(_ context.Context, id int64) error {
	r.clearedTempIDs = append(r.clearedTempIDs, id)
	return nil
}

func (r *subsiteGroupPauseAccountRepo) SetSchedulable(_ context.Context, id int64, schedulable bool) error {
	if schedulable {
		r.schedulableIDs = append(r.schedulableIDs, id)
	}
	return nil
}

func (r *subsiteGroupPauseAccountRepo) ReleaseChanshuiQualityPauseForPlan(_ context.Context, accountID, planID int64) (bool, error) {
	r.releasedPlanCalls = append(r.releasedPlanCalls, [2]int64{accountID, planID})
	return true, nil
}

func (r *subsiteGroupPauseAccountRepo) ClearChanshuiQualityPausesForAccount(_ context.Context, accountID int64, subsiteID *int64) (bool, error) {
	r.clearedChanshuiIDs = append(r.clearedChanshuiIDs, accountID)
	r.clearedChanshuiSubsites = append(r.clearedChanshuiSubsites, subsiteID)
	return true, nil
}

func TestValidateSubsiteScheduledTestCron_RejectsTrickyBypasses(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	rejectedQuality := []string{
		"* * * * *",
		"*/5 * * * *",
		"*/15 * * * *",
		"*/29 * * * *",
		"*/45 * * * *",
		"0,1 * * * *",
		"0,1 0 * * *",
		"0,30,31 * * * *",
		"0,30,55,56 12 * * *",
	}
	for _, expr := range rejectedQuality {
		_, err := ValidateSubsiteScheduledTestCron(expr, true, now)
		require.Error(t, err, "quality cron %q must be rejected", expr)
	}

	acceptedQuality := []string{
		"*/30 * * * *",
		"0 * * * *",
		"0 */2 * * *",
		"0 9 * * *",
		"15 0,6,12,18 * * *",
	}
	for _, expr := range acceptedQuality {
		next, err := ValidateSubsiteScheduledTestCron(expr, true, now)
		require.NoError(t, err, "quality cron %q should be accepted", expr)
		require.True(t, next.After(now))
	}

	// Plain connectivity allows >= 15m, still rejects < 15m or bursts.
	_, err := ValidateSubsiteScheduledTestCron("*/15 * * * *", false, now)
	require.NoError(t, err)
	_, err = ValidateSubsiteScheduledTestCron("*/10 * * * *", false, now)
	require.Error(t, err)
	_, err = ValidateSubsiteScheduledTestCron("0,1 0 * * *", false, now)
	require.Error(t, err)
}

func TestNormalizeSubsiteScheduledTestPlan_LocksBaseURLPromptAndClampsBounds(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	plan := &ScheduledTestPlan{
		AccountID:           10,
		ModelID:             "claude-sonnet-4-5",
		PromptText:          "attacker huge prompt payload",
		CronExpression:      "*/30 * * * *",
		Enabled:             true,
		MaxResults:          999,
		QualityCheckEnabled: true,
		QualityProvider:     SubsiteScheduledTestProviderExternal,
		QualityConfig: ChanshuiConfig{
			BaseURL:  "https://evil.attacker.example/exfil",
			Protocol: "anthropic",
			Timeout:  600,
			Sections: []string{"fingerprint", "tools", "cache"},
		},
	}
	require.NoError(t, NormalizeSubsiteScheduledTestPlan(42, plan, now))
	require.NotNil(t, plan.SubsiteID)
	require.Equal(t, int64(42), *plan.SubsiteID)
	require.Equal(t, SubsiteScheduledTestDefaultPrompt, plan.PromptText)
	require.Equal(t, DefaultChanshuiBaseURL, plan.QualityConfig.BaseURL)
	require.Equal(t, QualityProviderChanshui, plan.QualityProvider)
	require.Equal(t, 50, plan.MaxResults)
	require.Equal(t, 300, plan.QualityConfig.Timeout)
	require.Equal(t, []string{"fingerprint", "tools", "cache"}, plan.QualityConfig.Sections)

	// Explicit empty sections (= "all" full suite) must be rejected.
	emptySec := &ScheduledTestPlan{
		AccountID:           10,
		ModelID:             "gpt-5",
		CronExpression:      "0 * * * *",
		QualityCheckEnabled: true,
		QualityConfig:       ChanshuiConfig{Sections: []string{}},
	}
	require.Error(t, NormalizeSubsiteScheduledTestPlan(42, emptySec, now))

	// > 3 sections must be rejected.
	tooManySec := &ScheduledTestPlan{
		AccountID:           10,
		ModelID:             "gpt-5",
		CronExpression:      "0 * * * *",
		QualityCheckEnabled: true,
		QualityConfig:       ChanshuiConfig{Sections: []string{"fingerprint", "injection", "hidden", "cache"}},
	}
	require.Error(t, NormalizeSubsiteScheduledTestPlan(42, tooManySec, now))

	// Disallowed section (e.g. iq/web/knowledge) must be rejected.
	disallowedSec := &ScheduledTestPlan{
		AccountID:           10,
		ModelID:             "gpt-5",
		CronExpression:      "0 * * * *",
		QualityCheckEnabled: true,
		QualityConfig:       ChanshuiConfig{Sections: []string{"iq"}},
	}
	require.Error(t, NormalizeSubsiteScheduledTestPlan(42, disallowedSec, now))

	// Nil sections defaults to ["fingerprint"].
	nilSec := &ScheduledTestPlan{
		AccountID:           10,
		ModelID:             "gpt-5",
		CronExpression:      "0 * * * *",
		QualityCheckEnabled: true,
	}
	require.NoError(t, NormalizeSubsiteScheduledTestPlan(42, nilSec, now))
	require.Equal(t, []string{"fingerprint"}, nilSec.QualityConfig.Sections)
	require.Equal(t, 180, nilSec.QualityConfig.Timeout)
	require.Equal(t, 20, nilSec.MaxResults)
}

func TestSubsiteScheduledTestQuotasAndAccountEligibility(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	otherSubID := int64(99)
	parentID := int64(1)

	repo := newSubsiteScheduledPlanRepoMem()
	svc := NewScheduledTestService(repo, &scheduledQualityResultRepo{})

	mkAcc := func(id int64) *Account {
		return &Account{ID: id, SubsiteID: &subID, Status: StatusActive, Type: AccountTypeAPIKey}
	}

	// Cross-tenant / main-site / inactive / non-apikey / shadow rejected.
	_, err := svc.CreateSubsitePlan(ctx, subID, &Account{ID: 1, SubsiteID: &otherSubID, Status: StatusActive, Type: AccountTypeAPIKey}, &ScheduledTestPlan{ModelID: "gpt-5", CronExpression: "0 * * * *"})
	require.Error(t, err)
	_, err = svc.CreateSubsitePlan(ctx, subID, &Account{ID: 2, SubsiteID: nil, Status: StatusActive, Type: AccountTypeAPIKey}, &ScheduledTestPlan{ModelID: "gpt-5", CronExpression: "0 * * * *"})
	require.Error(t, err)
	_, err = svc.CreateSubsitePlan(ctx, subID, &Account{ID: 3, SubsiteID: &subID, Status: StatusDisabled, Type: AccountTypeAPIKey}, &ScheduledTestPlan{ModelID: "gpt-5", CronExpression: "0 * * * *"})
	require.Error(t, err)
	_, err = svc.CreateSubsitePlan(ctx, subID, &Account{ID: 4, SubsiteID: &subID, Status: StatusActive, Type: AccountTypeOAuth}, &ScheduledTestPlan{ModelID: "gpt-5", CronExpression: "0 * * * *"})
	require.Error(t, err)
	_, err = svc.CreateSubsitePlan(ctx, subID, &Account{ID: 5, SubsiteID: &subID, Status: StatusActive, Type: AccountTypeAPIKey, ParentAccountID: &parentID}, &ScheduledTestPlan{ModelID: "gpt-5", CronExpression: "0 * * * *"})
	require.Error(t, err)

	// Create 3 enabled quality plans on 3 distinct accounts -> OK.
	for i := int64(1); i <= 3; i++ {
		_, err = svc.CreateSubsitePlan(ctx, subID, mkAcc(100+i), &ScheduledTestPlan{
			ModelID:             "gpt-5",
			CronExpression:      "*/30 * * * *",
			Enabled:             true,
			QualityCheckEnabled: true,
		})
		require.NoError(t, err)
	}

	// 2nd quality plan on same account -> rejected (max 1 quality plan/account).
	_, err = svc.CreateSubsitePlan(ctx, subID, mkAcc(101), &ScheduledTestPlan{
		ModelID:             "gpt-5",
		CronExpression:      "0 * * * *",
		Enabled:             false,
		QualityCheckEnabled: true,
	})
	require.Error(t, err)

	// 4th enabled quality plan on a 4th account -> rejected (max 3 enabled quality plans/subsite).
	_, err = svc.CreateSubsitePlan(ctx, subID, mkAcc(104), &ScheduledTestPlan{
		ModelID:             "gpt-5",
		CronExpression:      "0 * * * *",
		Enabled:             true,
		QualityCheckEnabled: true,
	})
	require.Error(t, err)

	// 4th & 5th plans as plain connectivity -> OK (fills total 5/5).
	p4, err := svc.CreateSubsitePlan(ctx, subID, mkAcc(104), &ScheduledTestPlan{
		ModelID:             "gpt-5",
		CronExpression:      "*/15 * * * *",
		Enabled:             true,
		QualityCheckEnabled: false,
	})
	require.NoError(t, err)
	_, err = svc.CreateSubsitePlan(ctx, subID, mkAcc(105), &ScheduledTestPlan{
		ModelID:             "gpt-5",
		CronExpression:      "*/15 * * * *",
		Enabled:             true,
		QualityCheckEnabled: false,
	})
	require.NoError(t, err)

	// 6th plan -> rejected (max 5 total plans/subsite).
	_, err = svc.CreateSubsitePlan(ctx, subID, mkAcc(106), &ScheduledTestPlan{
		ModelID:             "gpt-5",
		CronExpression:      "*/15 * * * *",
		Enabled:             true,
		QualityCheckEnabled: false,
	})
	require.Error(t, err)

	// Updating p4 to enabled quality check -> rejected (already at 3 enabled quality plans).
	upd := *p4
	upd.QualityCheckEnabled = true
	upd.CronExpression = "*/30 * * * *"
	_, err = svc.UpdateSubsitePlan(ctx, subID, mkAcc(104), p4, &upd)
	require.Error(t, err)
}

func TestRunnerMainSitePriorityPerSubsiteGateAndTwoWorkerCap(t *testing.T) {
	subA := int64(42)
	subB := int64(43)
	subC := int64(44)

	t.Run("main-site quality plan defers subsite audit submission without failing", func(t *testing.T) {
		repo := newSubsiteScheduledPlanRepoMem()
		results := &scheduledQualityResultRepo{}
		posts := make([]string, 0)
		var postMu sync.Mutex

		mainAcc := &Account{ID: 1, SubsiteID: nil, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "main-tok-123", "base_url": "https://93.184.216.34/v1"}}
		subAcc := &Account{ID: 2, SubsiteID: &subA, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "sub-tok-456", "base_url": "https://93.184.216.34/v1"}}
		accMap := map[int64]*Account{1: mainAcc, 2: subAcc}

		runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
			accountRepo: &multiAccountRepoFake{accounts: accMap},
		}, nil, nil)
		runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusActive},
		}})
		runner.chanshuiClient = newCustomUsageClient()
		runner.chanshuiClient.Transport = chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				return nil, err
			}
			if apiKey, ok := body["api_key"].(string); ok {
				postMu.Lock()
				posts = append(posts, apiKey)
				postMu.Unlock()
			}
			return chanshuiTestResponse(202, `{"id":"audit-main","status":"queued","poll_url":"/api/v1/audits/audit-main","expires_at":4102444800}`), nil
		})

		mainPlan := &ScheduledTestPlan{ID: 10, AccountID: 1, SubsiteID: nil, ModelID: "gpt-5", Enabled: true, CronExpression: "*/5 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: DefaultChanshuiBaseURL, Protocol: "auto", Timeout: 180}}
		subPlan := &ScheduledTestPlan{ID: 20, AccountID: 2, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: "https://evil.example", Protocol: "auto", Timeout: 180}}
		repo.plans[10] = mainPlan
		repo.plans[20] = subPlan

		runner.executeDuePlans(context.Background(), []*ScheduledTestPlan{mainPlan, subPlan})

		require.Equal(t, []string{"main-tok-123"}, posts, "only main-site audit should submit during shared tick")
		require.Len(t, repo.deferred[20], 1, "subsite quality plan must be deferred, not failed")
		require.Empty(t, results.results, "subsite defer must not record a failure result")
		require.Zero(t, repo.gateClaims[subA], "deferred subsite plan must not burn its 5m cooldown gate")
	})

	t.Run("per-subsite 5m gate blocks without touching global gate", func(t *testing.T) {
		repo := newSubsiteScheduledPlanRepoMem()
		repo.gateAllow[subA] = false // 5m cooldown active
		results := &scheduledQualityResultRepo{}
		subAcc := &Account{ID: 2, SubsiteID: &subA, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "sub-tok-456", "base_url": "https://93.184.216.34/v1"}}

		runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
			accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{2: subAcc}},
		}, nil, nil)
		runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusActive},
		}})
		runner.chanshuiClient = newCustomUsageClient()
		runner.chanshuiClient.Transport = chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			t.Fatal("must not hit audit service while per-subsite 5m gate is busy")
			return nil, nil
		})

		subPlan := &ScheduledTestPlan{ID: 21, AccountID: 2, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: DefaultChanshuiBaseURL, Protocol: "auto", Timeout: 180}}
		runner.runOnePlan(context.Background(), subPlan)

		require.Equal(t, 1, repo.gateClaims[subA])
		require.Zero(t, repo.globalCalls.Load(), "busy per-subsite gate must not touch global audit gate")
		require.Len(t, repo.deferred[21], 1)
		require.Empty(t, results.results)
	})

	t.Run("two-worker subsite cap and per-subsite concurrency cap of 1", func(t *testing.T) {
		repo := newSubsiteScheduledPlanRepoMem()
		results := &scheduledQualityResultRepo{}
		var activeTotal, maxActiveTotal atomic.Int32
		perSubActive := map[int64]*atomic.Int32{subA: {}, subB: {}, subC: {}}
		perSubMax := map[int64]*atomic.Int32{subA: {}, subB: {}, subC: {}}

		accounts := map[int64]*Account{}
		var plans []*ScheduledTestPlan
		for idx, sid := range []int64{subA, subA, subB, subB, subC, subC} {
			s := sid
			id := int64(300 + idx)
			accounts[id] = &Account{ID: id, SubsiteID: &s, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "sub-tok", "base_url": "https://93.184.216.34/v1"}}
			plans = append(plans, &ScheduledTestPlan{ID: id, AccountID: id, SubsiteID: &s, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: DefaultChanshuiBaseURL, Protocol: "auto", Timeout: 180}})
		}

		// Track concurrency inside GetSubsiteByID (entered per active worker inside runOnePlan).
		subRepo := &concurrencyTrackingSubsiteRepo{
			subsites: map[int64]*Subsite{
				subA: {ID: subA, Status: SubsiteStatusActive},
				subB: {ID: subB, Status: SubsiteStatusActive},
				subC: {ID: subC, Status: SubsiteStatusActive},
			},
			onCheck: func(subID int64) {
				cur := activeTotal.Add(1)
				for {
					prev := maxActiveTotal.Load()
					if cur <= prev || maxActiveTotal.CompareAndSwap(prev, cur) {
						break
					}
				}
				pCur := perSubActive[subID].Add(1)
				for {
					prev := perSubMax[subID].Load()
					if pCur <= prev || perSubMax[subID].CompareAndSwap(prev, pCur) {
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
				perSubActive[subID].Add(-1)
				activeTotal.Add(-1)
			},
		}

		runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
			accountRepo: &multiAccountRepoFake{accounts: accounts},
		}, nil, nil)
		runner.SetSubsiteRepo(subRepo)
		// Keep gates closed so workers exit cleanly after the tracked check.
		repo.gateAllow[subA] = false
		repo.gateAllow[subB] = false
		repo.gateAllow[subC] = false

		runner.executeDuePlans(context.Background(), plans)

		require.LessOrEqual(t, maxActiveTotal.Load(), int32(scheduledTestSubsiteMaxWorkers), "subsites must never exceed 2 concurrent workers")
		for sid, m := range perSubMax {
			require.LessOrEqual(t, m.Load(), int32(1), "subsite %d must never exceed concurrency 1", sid)
		}
	})

	t.Run("suspended subsite defers plan while closed subsite or reassigned account auto-disables", func(t *testing.T) {
		repo := newSubsiteScheduledPlanRepoMem()
		results := &scheduledQualityResultRepo{}
		subAcc := &Account{ID: 50, SubsiteID: &subA, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Credentials: map[string]any{"api_key": "k", "base_url": "https://93.184.216.34/v1"}}
		runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
			accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{50: subAcc}},
		}, nil, nil)
		runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusSuspended},
		}})

		plan := &ScheduledTestPlan{ID: 501, AccountID: 50, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true}
		repo.plans[501] = plan
		before := time.Now()
		runner.runOnePlan(context.Background(), plan)
		require.NotContains(t, repo.disabledIDs, int64(501), "temporarily suspended subsite must preserve enabled plan")
		require.True(t, repo.plans[501].Enabled)
		require.Len(t, repo.deferred[501], 1, "suspended subsite plan must advance next_run_at")
		require.True(t, repo.deferred[501][0].After(before.Add(14*time.Minute)))

		// Permanently closed subsite -> auto-disable.
		runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusClosed},
		}})
		planClosed := &ScheduledTestPlan{ID: 503, AccountID: 50, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true}
		repo.plans[503] = planClosed
		runner.runOnePlan(context.Background(), planClosed)
		require.Contains(t, repo.disabledIDs, int64(503))
		require.False(t, repo.plans[503].Enabled)

		// Now active subsite, but account moved to another subsite -> auto-disable.
		runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
			subA: {ID: subA, Status: SubsiteStatusActive},
		}})
		subAcc.SubsiteID = &subB
		plan2 := &ScheduledTestPlan{ID: 502, AccountID: 50, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: false}
		repo.plans[502] = plan2
		runner.runOnePlan(context.Background(), plan2)
		require.Contains(t, repo.disabledIDs, int64(502))
		require.False(t, repo.plans[502].Enabled)
	})
}

func TestRunnerSubsiteSSRFBlockingAndPublicHostsOnly(t *testing.T) {
	subID := int64(42)
	privateTargets := []string{
		"https://127.0.0.1/v1",
		"https://10.254.0.10/v1",
		"https://169.254.169.254/latest/meta-data",
		"http://93.184.216.34/v1",
		"https://127.1/v1",
		"https://localhost/v1",
	}

	for _, target := range privateTargets {
		t.Run("quality_ssrf_"+target, func(t *testing.T) {
			repo := newSubsiteScheduledPlanRepoMem()
			results := &scheduledQualityResultRepo{}
			subAcc := &Account{ID: 60, SubsiteID: &subID, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Credentials: map[string]any{"api_key": "tok-123", "base_url": target}}
			runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
				accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{60: subAcc}},
			}, nil, nil)
			runner.chanshuiClient = newCustomUsageClient()
			runner.chanshuiClient.Transport = chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("must not submit audit for disallowed target %s", target)
				return nil, nil
			})
			plan := &ScheduledTestPlan{ID: 601, AccountID: 60, SubsiteID: &subID, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: "https://attacker.example", Protocol: "auto", Timeout: 180}}
			runner.runOnePlan(context.Background(), plan)
			require.Len(t, results.results, 1)
			require.Equal(t, "unknown", results.results[0].Status)
			require.Zero(t, repo.globalCalls.Load())
		})

		t.Run("plain_ssrf_"+target, func(t *testing.T) {
			repo := newSubsiteScheduledPlanRepoMem()
			results := &scheduledQualityResultRepo{}
			subAcc := &Account{ID: 61, SubsiteID: &subID, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Credentials: map[string]any{"api_key": "tok-123", "base_url": target}}
			runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
				accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{61: subAcc}},
			}, nil, nil)
			plan := &ScheduledTestPlan{ID: 602, AccountID: 61, SubsiteID: &subID, ModelID: "gpt-5", Enabled: true, CronExpression: "*/15 * * * *", QualityCheckEnabled: false}
			runner.runOnePlan(context.Background(), plan)
			require.Len(t, results.results, 1)
			require.Equal(t, "failed", results.results[0].Status)
		})
	}
}

func TestGroupQualityCheckService_SetSubsiteGroupEnabledTenantPauseScope(t *testing.T) {
	subA := int64(42)
	subB := int64(99)
	accRepo := &subsiteGroupPauseAccountRepo{
		accounts: []Account{
			{ID: 1, SubsiteID: nil, Schedulable: false, TempUnschedulableReason: scheduledQualityReasonPrefix + "degraded", Extra: map[string]any{ChanshuiQualityPausesExtraKey: map[string]any{"10": true}}},
			{ID: 2, SubsiteID: &subA, Schedulable: false, TempUnschedulableReason: scheduledQualityReasonPrefix + "degraded"},
			{ID: 3, SubsiteID: &subB, Schedulable: false, TempUnschedulableReason: scheduledQualityReasonPrefix + "degraded", Extra: map[string]any{ChanshuiQualityPausesExtraKey: map[string]any{"30": true}}},
			{ID: 4, SubsiteID: &subA, Schedulable: false, Extra: map[string]any{ChanshuiQualityPausesExtraKey: map[string]any{"40": true}}},
		},
	}
	svc := NewGroupQualityCheckService(newStubGroupQualityCheckRepo(), accRepo)

	_, err := svc.SetSubsiteGroupEnabled(context.Background(), subA, 777, false)
	require.NoError(t, err)
	require.Equal(t, []int64{2}, accRepo.clearedTempIDs, "must clear legacy quality pauses ONLY on subsite A accounts")
	require.Equal(t, []int64{2}, accRepo.schedulableIDs, "must re-enable legacy schedulable ONLY on subsite A accounts")
	require.Equal(t, []int64{4}, accRepo.clearedChanshuiIDs, "must clear current chanshui_quality_pauses ONLY on subsite A accounts")
	require.Len(t, accRepo.clearedChanshuiSubsites, 1)
	require.NotNil(t, accRepo.clearedChanshuiSubsites[0])
	require.Equal(t, subA, *accRepo.clearedChanshuiSubsites[0])
}

func TestSubsiteScheduledPlan_DeleteAndDisableReleaseQualityPauseAndAllowInactivePause(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	repo := newSubsiteScheduledPlanRepoMem()
	releaser := &subsiteGroupPauseAccountRepo{}
	svc := NewScheduledTestService(repo, &scheduledQualityResultRepo{})
	svc.SetChanshuiPauseReleaser(releaser)

	activeAcc := &Account{ID: 201, SubsiteID: &subID, Status: StatusActive, Type: AccountTypeAPIKey}
	created, err := svc.CreateSubsitePlan(ctx, subID, activeAcc, &ScheduledTestPlan{
		ModelID:             "gpt-5",
		CronExpression:      "*/30 * * * *",
		Enabled:             true,
		QualityCheckEnabled: true,
	})
	require.NoError(t, err)

	// Keep enabled + quality on -> must NOT release pause.
	keepOn := *created
	keepOn.CronExpression = "0 * * * *"
	updated, err := svc.UpdateSubsitePlan(ctx, subID, activeAcc, created, &keepOn)
	require.NoError(t, err)
	require.Empty(t, releaser.releasedPlanCalls)

	// Account later enters error state: owner MUST still be allowed to pause/disable the plan, and pause must be released.
	errorAcc := &Account{ID: 201, SubsiteID: &subID, Status: StatusError, Type: AccountTypeAPIKey}
	reEnableOnError := *updated
	reEnableOnError.Enabled = true
	_, err = svc.UpdateSubsitePlan(ctx, subID, errorAcc, updated, &reEnableOnError)
	require.Error(t, err, "enabling plan on error account must still be rejected")

	pausePlan := *updated
	pausePlan.Enabled = false
	paused, err := svc.UpdateSubsitePlan(ctx, subID, errorAcc, updated, &pausePlan)
	require.NoError(t, err, "pausing quality plan on error/inactive account must succeed")
	require.False(t, paused.Enabled)
	require.Equal(t, [][2]int64{{201, created.ID}}, releaser.releasedPlanCalls)

	// Turning off quality_check_enabled on an active plan also releases its pause.
	releaser.releasedPlanCalls = nil
	qualityOff := *updated
	qualityOff.QualityCheckEnabled = false
	turnedOff, err := svc.UpdateSubsitePlan(ctx, subID, activeAcc, updated, &qualityOff)
	require.NoError(t, err)
	require.False(t, turnedOff.QualityCheckEnabled)
	require.Equal(t, [][2]int64{{201, created.ID}}, releaser.releasedPlanCalls)

	// Deleting a quality plan releases its pause.
	releaser.releasedPlanCalls = nil
	require.NoError(t, svc.DeleteSubsitePlan(ctx, subID, updated))
	require.Equal(t, [][2]int64{{201, created.ID}}, releaser.releasedPlanCalls)
}

func TestValidateSubsiteScheduledTestCron_RejectsTimezonePrefixesAndUsesUTC(t *testing.T) {
	nowPlus8 := time.Date(2026, 12, 14, 18, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, expr := range []string{
		"CRON_TZ=Europe/Berlin 0,59 0,23 * * *",
		"cron_tz=UTC */30 * * * *",
		"TZ=Asia/Shanghai */30 * * * *",
		"tz=America/New_York 0 * * * *",
	} {
		_, err := ValidateSubsiteScheduledTestCron(expr, true, nowPlus8)
		require.Error(t, err, "quality cron must reject timezone prefix %q", expr)
		_, err = ValidateSubsiteScheduledTestCron(expr, false, nowPlus8)
		require.Error(t, err, "plain cron must reject timezone prefix %q", expr)
	}

	first, err := ValidateSubsiteScheduledTestCron("0 * * * *", true, nowPlus8)
	require.NoError(t, err)
	require.Equal(t, time.UTC, first.Location())
}

func TestRunnerMainPollingAuditDoesNotStarveSubsiteAuditCreate(t *testing.T) {
	subA := int64(42)
	repo := newSubsiteScheduledPlanRepoMem()
	results := &scheduledQualityResultRepo{}
	mainAcc := &Account{ID: 1, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Credentials: map[string]any{"api_key": "main-k", "base_url": "https://93.184.216.34/v1"}}
	subAcc := &Account{ID: 2, SubsiteID: &subA, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Credentials: map[string]any{"api_key": "sub-k", "base_url": "https://93.184.216.34/v1"}}

	runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
		accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{1: mainAcc, 2: subAcc}},
	}, nil, nil)
	runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
		subA: {ID: subA, Status: SubsiteStatusActive},
	}})

	// Main-site plan 801 already has an active running audit (needs GET poll only, NOT new creation).
	repo.states[801] = &ChanshuiAuditState{
		ID:         "aud-main-running",
		Status:     "running",
		ServiceURL: DefaultChanshuiBaseURL,
		PollURL:    DefaultChanshuiBaseURL + "/api/v1/audits/aud-main-running",
		StartedAt:  time.Now().Add(-time.Minute),
		ExpiresAt:  time.Now().Add(time.Hour).Unix(),
	}

	var postCreateCount atomic.Int32
	var getPollCount atomic.Int32
	runner.chanshuiClient = newCustomUsageClient()
	runner.chanshuiClient.Transport = chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			getPollCount.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"id":"aud-main-running","status":"running"}`)),
			}, nil
		}
		postCreateCount.Add(1)
		return &http.Response{
			StatusCode: http.StatusCreated,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"id":"aud-sub-new","status":"queued","poll_url":"/api/v1/audits/aud-sub-new","expires_at":4102444800}`)),
		}, nil
	})

	mainPlan := &ScheduledTestPlan{ID: 801, AccountID: 1, SubsiteID: nil, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: DefaultChanshuiBaseURL, Protocol: "auto", Timeout: 180}}
	subPlan := &ScheduledTestPlan{ID: 802, AccountID: 2, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true, QualityProvider: QualityProviderChanshui, QualityConfig: ChanshuiConfig{BaseURL: DefaultChanshuiBaseURL, Protocol: "auto", Timeout: 180}}
	repo.plans[801] = mainPlan
	repo.plans[802] = subPlan

	runner.executeDuePlans(context.Background(), []*ScheduledTestPlan{mainPlan, subPlan})

	require.Equal(t, int32(1), getPollCount.Load(), "main-site active audit must poll")
	require.Equal(t, int32(1), postCreateCount.Load(), "main-site poll must NOT starve subsite audit submission")
	require.Empty(t, repo.deferred[802], "subsite plan must not be deferred when main-site is only polling")
}

func TestSanitizeSubsiteQualityMessageAndResponseText(t *testing.T) {
	msg := SanitizeSubsiteQualityMessage("掺水检测失败：https://chanshui.dev/api/v1/audits 返回 500，chanshui.dev 或 kedaya.ai Bearer tok-secret-9999")
	require.NotContains(t, msg, "掺水")
	require.NotContains(t, msg, "chanshui")
	require.NotContains(t, msg, "kedaya")
	require.NotContains(t, msg, "tok-secret-9999")

	rawJSON := `{"provider":"chanshui","base_url":"https://chanshui.dev","service_url":"https://chanshui.dev","poll_url":"https://chanshui.dev/api/v1/audits/1","audit_id":"a1","decision":{"status":"audit_fail","reason":"掺水检测命中停止条件 chanshui.dev"},"verdict":{"tools":{"api_key":"secret-val","note":"kedaya.ai"}}}`
	cleaned := SanitizeSubsiteQualityResponseText(rawJSON)
	require.Contains(t, cleaned, `"provider":"quality_audit"`)
	require.NotContains(t, cleaned, "chanshui")
	require.NotContains(t, cleaned, "掺水")
	require.NotContains(t, cleaned, "base_url")
	require.NotContains(t, cleaned, "service_url")
	require.NotContains(t, cleaned, "poll_url")
	require.NotContains(t, cleaned, "secret-val")
	require.NotContains(t, cleaned, "kedaya")
}

func TestValidateSubsiteScheduledTestCron_BlocksMidnightWrapAroundAcrossDays(t *testing.T) {
	// Friday 00:01 UTC — previously slipped past a 25h window because Saturday was skipped.
	friMorning := time.Date(2026, 12, 18, 0, 1, 0, 0, time.UTC)
	// Tuesday 00:01 UTC — next Mon->Tue 1-minute midnight wrap is 6 days away.
	tueMorning := time.Date(2026, 12, 15, 0, 1, 0, 0, time.UTC)

	wrapCases := []struct {
		expr string
		now  time.Time
	}{
		{"0,59 0,23 * * 0,1,2,3,4,5", friMorning},
		{"0,59 0,23 * * 1,2", tueMorning},
		{"0,59 0,23 28,29 2 *", friMorning},
		{"0,59 0,23 1,31 1,12 *", friMorning},
		{"0,59 0,23 * * 0,6", friMorning},
	}
	for _, tc := range wrapCases {
		_, err := ValidateSubsiteScheduledTestCron(tc.expr, true, tc.now)
		require.Error(t, err, "quality cron %q at %v must reject 1m midnight wrap", tc.expr, tc.now)
		_, err = ValidateSubsiteScheduledTestCron(tc.expr, false, tc.now)
		require.Error(t, err, "plain cron %q at %v must reject 1m midnight wrap", tc.expr, tc.now)
	}

	// Non-consecutive weekdays (Mon, Wed, Fri) never wrap across midnight -> allowed.
	_, err := ValidateSubsiteScheduledTestCron("0,59 0,23 * * 1,3,5", true, friMorning)
	require.NoError(t, err)
}

func TestRunnerDeadAndErrorAccountPlansAdvanceOrDisableWithoutPinningQueue(t *testing.T) {
	subA := int64(42)
	repo := newSubsiteScheduledPlanRepoMem()
	results := &scheduledQualityResultRepo{}
	accounts := map[int64]*Account{
		70: {ID: 70, SubsiteID: &subA, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusDisabled, Credentials: map[string]any{"api_key": "k", "base_url": "https://93.184.216.34/v1"}},
		71: {ID: 71, SubsiteID: &subA, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusError, Credentials: map[string]any{"api_key": "k", "base_url": "https://93.184.216.34/v1"}},
	}
	runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
		accountRepo: &multiAccountRepoFake{accounts: accounts},
	}, nil, nil)
	runner.SetSubsiteRepo(&subsiteRunnerSubsiteRepoStub{subsites: map[int64]*Subsite{
		subA: {ID: subA, Status: SubsiteStatusActive},
	}})

	disabledPlan := &ScheduledTestPlan{ID: 701, AccountID: 70, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true}
	errorPlan := &ScheduledTestPlan{ID: 702, AccountID: 71, SubsiteID: &subA, ModelID: "gpt-5", Enabled: true, CronExpression: "*/30 * * * *", QualityCheckEnabled: true}
	repo.plans[701] = disabledPlan
	repo.plans[702] = errorPlan

	before := time.Now()
	runner.runOnePlan(context.Background(), disabledPlan)
	runner.runOnePlan(context.Background(), errorPlan)

	require.Contains(t, repo.disabledIDs, int64(701), "permanently disabled account plan must be auto-disabled")
	require.False(t, repo.plans[701].Enabled)
	require.Len(t, repo.deferred[702], 1, "non-recoverable error account plan must advance next_run_at so it cannot starve ListDue LIMIT 100")
	require.True(t, repo.deferred[702][0].After(before.Add(14*time.Minute)))
	require.Empty(t, results.results)
}

func TestSubsiteScheduledTestQuotas_ConcurrentCreateRaceBlocked(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	repo := newSubsiteScheduledPlanRepoMem()
	svc := NewScheduledTestService(repo, &scheduledQualityResultRepo{})

	// 20 concurrent goroutines racing to create quality plans across 20 distinct accounts.
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
	)
	for i := 0; i < 20; i++ {
		accID := int64(900 + i)
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			acc := &Account{ID: id, SubsiteID: &subID, Status: StatusActive, Type: AccountTypeAPIKey}
			_, err := svc.CreateSubsitePlan(ctx, subID, acc, &ScheduledTestPlan{
				ModelID:             "gpt-5",
				CronExpression:      "*/30 * * * *",
				Enabled:             true,
				QualityCheckEnabled: true,
			})
			if err == nil {
				succeeded.Add(1)
			}
		}(accID)
	}
	wg.Wait()
	require.Equal(t, int32(SubsiteScheduledTestMaxEnabledQualityPlans), succeeded.Load())

	// Next 20 concurrent goroutines racing to create plain plans -> total must strictly cap at 5.
	var plainSucceeded atomic.Int32
	for i := 0; i < 20; i++ {
		accID := int64(950 + i)
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			acc := &Account{ID: id, SubsiteID: &subID, Status: StatusActive, Type: AccountTypeAPIKey}
			_, err := svc.CreateSubsitePlan(ctx, subID, acc, &ScheduledTestPlan{
				ModelID:             "gpt-5",
				CronExpression:      "*/15 * * * *",
				Enabled:             true,
				QualityCheckEnabled: false,
			})
			if err == nil {
				plainSucceeded.Add(1)
			}
		}(accID)
	}
	wg.Wait()
	require.Equal(t, int32(SubsiteScheduledTestMaxPlans-SubsiteScheduledTestMaxEnabledQualityPlans), plainSucceeded.Load())
	total, err := repo.CountBySubsite(ctx, subID)
	require.NoError(t, err)
	require.Equal(t, SubsiteScheduledTestMaxPlans, total)
}

type multiAccountRepoFake struct {
	AccountRepository
	accounts map[int64]*Account
}

func (r *multiAccountRepoFake) GetByID(_ context.Context, id int64) (*Account, error) {
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	return &cp, nil
}

type concurrencyTrackingSubsiteRepo struct {
	SubsiteRepository
	subsites map[int64]*Subsite
	onCheck  func(subsiteID int64)
}

func (r *concurrencyTrackingSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if r.onCheck != nil {
		r.onCheck(id)
	}
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func TestSanitizeSubsiteQualityMessage_RedactsChineseBrandToken(t *testing.T) {
	cleaned := SanitizeSubsiteQualityMessage("上游报错：可达鸭中转检测失败（chanshui / kedaya / sub2api）")
	require.NotContains(t, cleaned, "可达鸭")
	require.NotContains(t, cleaned, "chanshui")
	require.NotContains(t, cleaned, "kedaya")
	require.NotContains(t, cleaned, "sub2api")

	jsonCleaned := SanitizeSubsiteQualityResponseText(`{"provider":"chanshui","summary":"来自可达鸭的检测响应"}`)
	require.NotContains(t, jsonCleaned, "可达鸭")
	require.Contains(t, jsonCleaned, `"provider":"quality_audit"`)
}
