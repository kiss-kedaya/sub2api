//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestGatewayScheduling_AutoPriorityPerGroupVsManualGlobalPriority(t *testing.T) {
	groupAutoA := &Group{
		ID:                        10,
		Name:                      "auto-group-a",
		Platform:                  PlatformAnthropic,
		Status:                    StatusActive,
		AutoPriorityByRateEnabled: true,
	}
	groupAutoB := &Group{
		ID:                        20,
		Name:                      "auto-group-b",
		Platform:                  PlatformAnthropic,
		Status:                    StatusActive,
		AutoPriorityByRateEnabled: true,
	}
	groupManual := &Group{
		ID:                        30,
		Name:                      "manual-group",
		Platform:                  PlatformAnthropic,
		Status:                    StatusActive,
		AutoPriorityByRateEnabled: false,
	}

	// Shared accounts bound across auto groups AND a normal manual group:
	// - Global Priority: acc1=1 (higher priority), acc2=50 (lower priority)
	// - groupAutoA (auto=true): acc2 has ag.Priority=1, acc1 has ag.Priority=2
	// - groupAutoB (auto=true): acc1 has ag.Priority=1, acc2 has ag.Priority=2
	// - groupManual (auto=false): acc1 has legacy/BindGroups ag.Priority=50, acc2 has ag.Priority=1
	//   -> Manual group MUST IGNORE ag.Priority=50/1 and strictly select acc1 (global Priority=1)!
	acc1 := Account{
		ID:          1,
		Name:        "global-high-prio",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    1,
		AccountGroups: []AccountGroup{
			{AccountID: 1, GroupID: groupAutoA.ID, Priority: 2},
			{AccountID: 1, GroupID: groupAutoB.ID, Priority: 1},
			{AccountID: 1, GroupID: groupManual.ID, Priority: 50},
		},
	}
	acc2 := Account{
		ID:          2,
		Name:        "global-low-prio",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		AccountGroups: []AccountGroup{
			{AccountID: 2, GroupID: groupAutoA.ID, Priority: 1},
			{AccountID: 2, GroupID: groupAutoB.ID, Priority: 2},
			{AccountID: 2, GroupID: groupManual.ID, Priority: 1},
		},
	}

	available := []accountWithLoad{
		{account: &acc1, loadInfo: &AccountLoadInfo{AccountID: 1, LoadRate: 0}},
		{account: &acc2, loadInfo: &AccountLoadInfo{AccountID: 2, LoadRate: 0}},
	}

	// 1. Helper-level checks: auto groups respect ag.Priority; manual group ignores ag.Priority=1/50.
	gotAutoA := filterByMinPriorityForGroup(available, groupAutoA)
	require.Len(t, gotAutoA, 1)
	require.Equal(t, int64(2), gotAutoA[0].account.ID, "auto groupA must honor ag.Priority=1 for acc2")

	gotAutoB := filterByMinPriorityForGroup(available, groupAutoB)
	require.Len(t, gotAutoB, 1)
	require.Equal(t, int64(1), gotAutoB[0].account.ID, "auto groupB must honor ag.Priority=1 for acc1")

	gotManual := filterByMinPriorityForGroup(available, groupManual)
	require.Len(t, gotManual, 1)
	require.Equal(t, int64(1), gotManual[0].account.ID, "non-auto group must ignore ag.Priority=1/50 and strictly use global Account.Priority")

	// 2. End-to-end GatewayService selection checks (Anthropic platform).
	repo := &stubPerGroupPriorityAccountRepo{accounts: []Account{acc1, acc2}}
	groupRepo := &stubPerGroupPriorityGroupRepo{groups: map[int64]*Group{
		groupAutoA.ID:  groupAutoA,
		groupAutoB.ID:  groupAutoB,
		groupManual.ID: groupManual,
	}}
	svc := &GatewayService{accountRepo: repo, groupRepo: groupRepo}

	selAutoA, err := svc.selectAccountForModelWithPlatform(context.Background(), &groupAutoA.ID, "", "", nil, PlatformAnthropic)
	require.NoError(t, err)
	require.Equal(t, int64(2), selAutoA.ID)

	selAutoB, err := svc.selectAccountForModelWithPlatform(context.Background(), &groupAutoB.ID, "", "", nil, PlatformAnthropic)
	require.NoError(t, err)
	require.Equal(t, int64(1), selAutoB.ID)

	selManual, err := svc.selectAccountForModelWithPlatform(context.Background(), &groupManual.ID, "", "", nil, PlatformAnthropic)
	require.NoError(t, err)
	require.Equal(t, int64(1), selManual.ID, "normal group must NOT invert priority due to BindGroups/legacy ag.Priority")
}

func TestOpenAISchedulerAndGateway_AutoPriorityPerGroupVsManualGlobalPriority(t *testing.T) {
	groupAuto := &Group{
		ID:                        101,
		Name:                      "openai-auto",
		Platform:                  PlatformOpenAI,
		Status:                    StatusActive,
		Hydrated:                  true,
		AutoPriorityByRateEnabled: true,
	}
	groupManual := &Group{
		ID:                        102,
		Name:                      "openai-manual",
		Platform:                  PlatformOpenAI,
		Status:                    StatusActive,
		Hydrated:                  true,
		AutoPriorityByRateEnabled: false,
	}

	acc1 := &Account{
		ID:          11,
		Name:        "openai-global-high",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    1,
		AccountGroups: []AccountGroup{
			{AccountID: 11, GroupID: groupAuto.ID, Priority: 2},
			{AccountID: 11, GroupID: groupManual.ID, Priority: 50},
		},
	}
	acc2 := &Account{
		ID:          12,
		Name:        "openai-global-low",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		AccountGroups: []AccountGroup{
			{AccountID: 12, GroupID: groupAuto.ID, Priority: 1},
			{AccountID: 12, GroupID: groupManual.ID, Priority: 1},
		},
	}

	gatewaySvc := &OpenAIGatewayService{}
	scheduler := &defaultOpenAIAccountScheduler{service: gatewaySvc}
	loadMap := map[int64]*AccountLoadInfo{
		acc1.ID: {AccountID: acc1.ID, LoadRate: 0},
		acc2.ID: {AccountID: acc2.ID, LoadRate: 0},
	}

	// 1. OpenAI load-balance + fill scheduler path: auto-priority group uses ag.Priority; manual group ignores it.
	ctxAuto := context.WithValue(context.Background(), ctxkey.Group, groupAuto)
	planAuto := scheduler.buildOpenAIAccountLoadPlan(ctxAuto, OpenAIAccountScheduleRequest{
		GroupID:        &groupAuto.ID,
		Platform:       PlatformOpenAI,
		FillScheduling: true,
	}, []*Account{acc1, acc2}, loadMap)
	require.Len(t, planAuto.selectionOrder, 2)
	require.Equal(t, acc2.ID, planAuto.selectionOrder[0].account.ID, "OpenAI auto-priority group must rank acc2 (ag.Priority=1) first")
	require.Equal(t, 1, planAuto.selectionOrder[0].priority)

	ctxManual := context.WithValue(context.Background(), ctxkey.Group, groupManual)
	planManual := scheduler.buildOpenAIAccountLoadPlan(ctxManual, OpenAIAccountScheduleRequest{
		GroupID:        &groupManual.ID,
		Platform:       PlatformOpenAI,
		FillScheduling: true,
	}, []*Account{acc1, acc2}, loadMap)
	require.Len(t, planManual.selectionOrder, 2)
	require.Equal(t, acc1.ID, planManual.selectionOrder[0].account.ID, "OpenAI manual group must ignore ag.Priority=1/50 and rank acc1 (global Priority=1) first")
	require.Equal(t, 1, planManual.selectionOrder[0].priority)

	// 2. OpenAI compact retry sort path also respects candidate priorityKey from group context.
	compactAuto := sortOpenAICompactRetryCandidates(planAuto.allCandidates)
	require.Equal(t, acc2.ID, compactAuto[0].account.ID)
	compactManual := sortOpenAICompactRetryCandidates(planManual.allCandidates)
	require.Equal(t, acc1.ID, compactManual[0].account.ID)

	// 3. OpenAI legacy selectBestAccountPtrs path honors per-group priority ONLY for auto-priority groups.
	bestAuto, _, _ := gatewaySvc.selectBestAccountPtrs(ctxAuto, &groupAuto.ID, PlatformOpenAI, []*Account{acc1, acc2}, "", nil, false, "", false)
	require.NotNil(t, bestAuto)
	require.Equal(t, acc2.ID, bestAuto.ID)

	bestManual, _, _ := gatewaySvc.selectBestAccountPtrs(ctxManual, &groupManual.ID, PlatformOpenAI, []*Account{acc1, acc2}, "", nil, false, "", false)
	require.NotNil(t, bestManual)
	require.Equal(t, acc1.ID, bestManual.ID)
}

func TestGeminiScheduler_AutoPriorityPerGroupVsManualGlobalPriority(t *testing.T) {
	groupAuto := &Group{
		ID:                        201,
		Name:                      "gemini-auto",
		Platform:                  PlatformGemini,
		Status:                    StatusActive,
		AutoPriorityByRateEnabled: true,
	}
	groupManual := &Group{
		ID:                        202,
		Name:                      "gemini-manual",
		Platform:                  PlatformGemini,
		Status:                    StatusActive,
		AutoPriorityByRateEnabled: false,
	}

	acc1 := Account{
		ID:          21,
		Name:        "gemini-global-high",
		Platform:    PlatformGemini,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    1,
		Credentials: map[string]any{"api_key": "local-test-val-gem1"},
		AccountGroups: []AccountGroup{
			{AccountID: 21, GroupID: groupAuto.ID, Priority: 2},
			{AccountID: 21, GroupID: groupManual.ID, Priority: 50},
		},
	}
	acc2 := Account{
		ID:          22,
		Name:        "gemini-global-low",
		Platform:    PlatformGemini,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		Credentials: map[string]any{"api_key": "local-test-val-gem2"},
		AccountGroups: []AccountGroup{
			{AccountID: 22, GroupID: groupAuto.ID, Priority: 1},
			{AccountID: 22, GroupID: groupManual.ID, Priority: 1},
		},
	}

	repo := &stubPerGroupPriorityAccountRepo{accounts: []Account{acc1, acc2}}
	groupRepo := &stubPerGroupPriorityGroupRepo{groups: map[int64]*Group{
		groupAuto.ID:   groupAuto,
		groupManual.ID: groupManual,
	}}
	svc := &GeminiMessagesCompatService{
		accountRepo: repo,
		groupRepo:   groupRepo,
	}

	// 1. SelectAccountForModelWithExclusions path.
	selAuto, err := svc.SelectAccountForModelWithExclusions(context.Background(), &groupAuto.ID, "", "", nil)
	require.NoError(t, err)
	require.Equal(t, int64(22), selAuto.ID, "Gemini auto-priority group must pick acc2 (ag.Priority=1)")

	selManual, err := svc.SelectAccountForModelWithExclusions(context.Background(), &groupManual.ID, "", "", nil)
	require.NoError(t, err)
	require.Equal(t, int64(21), selManual.ID, "Gemini manual group must ignore ag.Priority=1/50 and pick acc1 (global Priority=1)")

	// 2. SelectAccountForAIStudioEndpoints path.
	aiStudioAuto, err := svc.SelectAccountForAIStudioEndpoints(context.Background(), &groupAuto.ID)
	require.NoError(t, err)
	require.Equal(t, int64(22), aiStudioAuto.ID)

	aiStudioManual, err := svc.SelectAccountForAIStudioEndpoints(context.Background(), &groupManual.ID)
	require.NoError(t, err)
	require.Equal(t, int64(21), aiStudioManual.ID)
}

type stubPerGroupPriorityAccountRepo struct {
	AccountRepository
	accounts []Account
}

func (r *stubPerGroupPriorityAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
	return r.ListSchedulableByGroupIDAndPlatforms(context.Background(), groupID, []string{platform})
}

func (r *stubPerGroupPriorityAccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, groupID int64, platforms []string) ([]Account, error) {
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
	return out, nil
}

type stubPerGroupPriorityGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *stubPerGroupPriorityGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	if g, ok := r.groups[id]; ok {
		return g, nil
	}
	return nil, ErrGroupNotFound
}
