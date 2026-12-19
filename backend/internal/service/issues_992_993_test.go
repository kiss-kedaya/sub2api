//go:build unit

package service

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestIssue992_ChineseGroupNames_MainAndSelfOperated(t *testing.T) {
	ctx := context.Background()

	// 1. normalizeGroupName unit checks: CJK + punctuation + spaces + 100 runes pass; XSS stripped; >100 runes / empty fail
	long50Chinese := strings.Repeat("中", 50) // 150 UTF-8 bytes
	got, err := normalizeGroupName("  " + long50Chinese + "  ")
	require.NoError(t, err)
	require.Equal(t, long50Chinese, got)

	exact100Chinese := strings.Repeat("组", 100) // 300 UTF-8 bytes
	got, err = normalizeGroupName(exact100Chinese)
	require.NoError(t, err)
	require.Equal(t, exact100Chinese, got)

	mixed := "「主力」【生图通道】（测试 分组）"
	got, err = normalizeGroupName(mixed)
	require.NoError(t, err)
	require.Equal(t, mixed, got)

	sanitized, err := normalizeGroupName("<script>alert(1)</script>中文通道")
	require.NoError(t, err)
	require.NotContains(t, sanitized, "<script>")
	require.Contains(t, sanitized, "中文通道")

	_, err = normalizeGroupName(strings.Repeat("超", 101))
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVALID_GROUP_NAME")

	_, err = normalizeGroupName("   \t\n  ")
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVALID_GROUP_NAME")

	// 2. Self-operated Create / Update / Duplicate accept Chinese names (including >33 runes / 150+ bytes)
	subRepo := newR1R2SubsiteRepo()
	sub10 := &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	subRepo.subsites[10] = sub10
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(newR1R2AccountRepo(), grpRepo, nil)

	created, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "「自营」" + long50Chinese,
		Platform:                PlatformOpenAI,
		RateMultiplier:          1.2,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
	})
	require.NoError(t, err)
	require.Equal(t, "「自营」"+long50Chinese, created.Name)

	nextName := "【更新】中文 生图分组（二号）"
	updated, err := consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		Name: &nextName,
	})
	require.NoError(t, err)
	require.Equal(t, nextName, updated.Name)

	dup, err := consoleSvc.DuplicateOwnerSelfOperatedGroup(ctx, sub10, created.ID, "<b>复制</b>中文分组", "")
	require.NoError(t, err)
	require.NotContains(t, dup.Name, "<b>")
	require.Contains(t, dup.Name, "中文分组")
}

func TestDuplicateOwnerSelfOperatedGroup_SanitizesMessagesDispatchFields(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subID := int64(10)
	sub10 := &Subsite{ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive}
	subRepo.subsites[subID] = sub10
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(newR1R2AccountRepo(), grpRepo, nil)

	dirty := &Group{
		ID:                    501,
		Name:                  "Dirty DeepSeek",
		Platform:              PlatformDeepseek,
		RateMultiplier:        1.0,
		Status:                StatusActive,
		SubsiteID:             &subID,
		AllowMessagesDispatch: true,
		DefaultMappedModel:    "gpt-5.4",
		MessagesDispatchModelConfig: OpenAIMessagesDispatchModelConfig{
			SonnetMappedModel: "gpt-5.4-mini",
		},
	}
	grpRepo.groups[dirty.ID] = dirty

	dup, err := consoleSvc.DuplicateOwnerSelfOperatedGroup(ctx, sub10, dirty.ID, "Clean DeepSeek Copy", "")
	require.NoError(t, err)
	require.False(t, dup.AllowMessagesDispatch)
	require.Empty(t, dup.DefaultMappedModel)
	require.Equal(t, OpenAIMessagesDispatchModelConfig{}, dup.MessagesDispatchModelConfig)
}

func TestIssue993_SelfOperatedGroupImageConfig(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	sub10 := &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	subRepo.subsites[10] = sub10
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(newR1R2AccountRepo(), grpRepo, nil)

	// 1. Grok defaults allow_image_generation=true, image_rate_multiplier=1.0, batch discount/hold defaults
	grokGrp, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "自营 Grok 生图",
		Platform:                PlatformGrok,
		RateMultiplier:          1.5,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
	})
	require.NoError(t, err)
	require.True(t, grokGrp.AllowImageGeneration)
	require.False(t, grokGrp.AllowBatchImageGeneration)
	require.InDelta(t, 1.0, grokGrp.ImageRateMultiplier, 1e-9)
	require.InDelta(t, defaultBatchImageDiscountMultiplier, grokGrp.BatchImageDiscountMultiplier, 1e-9)
	require.InDelta(t, defaultBatchImageHoldMultiplier, grokGrp.BatchImageHoldMultiplier, 1e-9)

	// 2. Grok can explicitly disable allow_image_generation on create
	grokOff, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "自营 Grok 禁图",
		Platform:                PlatformGrok,
		RateMultiplier:          1.2,
		AllowImageGeneration:    r1r2PtrBool(false),
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
	})
	require.NoError(t, err)
	require.False(t, grokOff.AllowImageGeneration)

	// 3. Gemini supports allow_image_generation + allow_batch_image_generation + independent image_rate_multiplier
	gemGrp, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                      "自营 Gemini 生图",
		Platform:                  PlatformGemini,
		RateMultiplier:            1.0,
		AllowImageGeneration:      r1r2PtrBool(true),
		AllowBatchImageGeneration: true,
		ImageRateIndependent:      true,
		ImageRateMultiplier:       r1r2PtrF64(1.8),
		SelfOperatedFundingMode:   SubsiteFundingModeBonusOnly,
	})
	require.NoError(t, err)
	require.True(t, gemGrp.AllowImageGeneration)
	require.True(t, gemGrp.AllowBatchImageGeneration)
	require.True(t, gemGrp.ImageRateIndependent)
	require.InDelta(t, 1.8, gemGrp.ImageRateMultiplier, 1e-9)

	// 4. Disabling allow_image_generation on Gemini automatically clears allow_batch_image_generation
	gemUpdated, err := consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, gemGrp.ID, SubsiteSelfOperatedGroupUpdateInput{
		AllowImageGeneration: r1r2PtrBool(false),
	})
	require.NoError(t, err)
	require.False(t, gemUpdated.AllowImageGeneration)
	require.False(t, gemUpdated.AllowBatchImageGeneration)

	// 5. Non-Gemini forces allow_batch_image_generation=false even when requested
	oaiGrp, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                      "自营 OpenAI 生图",
		Platform:                  PlatformOpenAI,
		RateMultiplier:            1.0,
		AllowImageGeneration:      r1r2PtrBool(true),
		AllowBatchImageGeneration: true,
		SelfOperatedFundingMode:   SubsiteFundingModeBonusOnly,
	})
	require.NoError(t, err)
	require.True(t, oaiGrp.AllowImageGeneration)
	require.False(t, oaiGrp.AllowBatchImageGeneration)

	// 6. Negative / NaN image_rate_multiplier rejected
	_, err = consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, oaiGrp.ID, SubsiteSelfOperatedGroupUpdateInput{
		ImageRateMultiplier: r1r2PtrF64(-0.5),
	})
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)
	_, err = consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, oaiGrp.ID, SubsiteSelfOperatedGroupUpdateInput{
		ImageRateMultiplier: r1r2PtrF64(math.NaN()),
	})
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)
}

func TestIssue993_MainSiteSubsiteImageConfig_AllInvariants(t *testing.T) {
	ctx := context.Background()
	subID := int64(91)
	userID := int64(9101)
	teamID := int64(9102)
	imgGroupID := int64(31)
	noImgGroupID := int64(32)
	price1K := 0.134
	price2K := 0.201
	price4K := 0.268

	sub := &Subsite{
		ID:                   subID,
		OwnerUserID:          910,
		Status:               SubsiteStatusActive,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
	}
	subRepo := &issue993PersistingSubsiteRepo{
		advSubsiteRepo: &advSubsiteRepo{
			subsites: map[int64]*Subsite{subID: sub},
			distGroups: []SubsiteDistributableGroup{
				{
					ID:                        imgGroupID,
					Name:                      "主站生图分组",
					Platform:                  PlatformGemini,
					RateMultiplier:            1.0,
					SubsiteDistributable:      true,
					AllowImageGeneration:      true,
					AllowBatchImageGeneration: true,
					ImageRateIndependent:      true,
					ImageRateMultiplier:       1.5,
					ImagePrice1K:              &price1K,
					ImagePrice2K:              &price2K,
					ImagePrice4K:              &price4K,
					ImageConfigKnown:          true,
				},
				{
					ID:                   noImgGroupID,
					Name:                 "主站纯文本分组",
					Platform:             PlatformOpenAI,
					RateMultiplier:       1.0,
					SubsiteDistributable: true,
					AllowImageGeneration: false,
					ImageConfigKnown:     true,
				},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				subID: {
					{
						SubsiteID:      subID,
						GroupID:        imgGroupID,
						Enabled:        true,
						RateMultiplier: 1.2,
					},
				},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		},
	}

	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// --- Save validation ---
	// 1. Subsite CANNOT enable allow_image_generation on a main-site group where allow_image_generation=false
	_, err := consoleSvc.UpdateOwnerGroup(ctx, sub, noImgGroupID, SubsiteOwnerGroupUpdateInput{
		Enabled:                 true,
		RateMultiplier:          1.2,
		AllowImageGenerationSet: true,
		AllowImageGeneration:    r1r2PtrBool(true),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "SUBSITE_IMAGE_GENERATION_NOT_SUPPORTED")

	// 2. Subsite CANNOT set image_rate_multiplier below imageFloor (1.5)
	_, err = consoleSvc.UpdateOwnerGroup(ctx, sub, imgGroupID, SubsiteOwnerGroupUpdateInput{
		Enabled:                true,
		RateMultiplier:         1.2,
		ImageRateMultiplierSet: true,
		ImageRateMultiplier:    r1r2PtrF64(1.4),
	})
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)

	// 3. Valid custom image_rate_multiplier=2.5 succeeds and returns read-only base prices + effective rate
	view, err := consoleSvc.UpdateOwnerGroup(ctx, sub, imgGroupID, SubsiteOwnerGroupUpdateInput{
		Enabled:                 true,
		DisplayName:             "分站生图尊享通道",
		RateMultiplier:          1.2,
		AllowImageGenerationSet: true,
		AllowImageGeneration:    r1r2PtrBool(true),
		ImageRateMultiplierSet:  true,
		ImageRateMultiplier:     r1r2PtrF64(2.5),
	})
	require.NoError(t, err)
	require.True(t, view.GroupAllowImageGeneration)
	require.True(t, view.EffectiveAllowImageGeneration)
	require.InDelta(t, 1.5, view.ImageFloorRateMultiplier, 1e-9)
	require.NotNil(t, view.ImageRateMultiplier)
	require.InDelta(t, 2.5, *view.ImageRateMultiplier, 1e-9)
	require.InDelta(t, 2.5, view.EffectiveImageRateMultiplier, 1e-9)
	require.NotNil(t, view.GroupImagePrice1K)
	require.InDelta(t, 0.134, *view.GroupImagePrice1K, 1e-9)

	// 4. Preservation on inline display rename, quick toggle (omitted image fields), and batch update
	renamed, err := consoleSvc.UpdateOwnerGroupDisplayName(ctx, sub, imgGroupID, "分站生图改名版")
	require.NoError(t, err)
	require.Equal(t, "分站生图改名版", renamed.DisplayName)
	require.NotNil(t, renamed.ImageRateMultiplier)
	require.InDelta(t, 2.5, *renamed.ImageRateMultiplier, 1e-9)

	toggled, err := consoleSvc.UpdateOwnerGroup(ctx, sub, imgGroupID, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "分站生图改名版",
		RateMultiplier: 1.3,
	})
	require.NoError(t, err)
	require.NotNil(t, toggled.ImageRateMultiplier)
	require.InDelta(t, 2.5, *toggled.ImageRateMultiplier, 1e-9)

	require.NoError(t, consoleSvc.BatchUpdateOwnerGroups(ctx, sub, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: imgGroupID, Enabled: true, DisplayName: "分站生图批量版", RateMultiplier: 1.4},
	}))
	views, err := consoleSvc.ListOwnerGroups(ctx, sub)
	require.NoError(t, err)
	require.NotNil(t, views[0].ImageRateMultiplier)
	require.InDelta(t, 2.5, *views[0].ImageRateMultiplier, 1e-9)

	// --- Invariant #2: Custom image rate billing + spread + Model Plaza + Inflight ---
	mainGroup := &Group{
		ID:                           imgGroupID,
		Platform:                     PlatformGemini,
		RateMultiplier:               1.0,
		SubsiteDistributable:         true,
		AllowImageGeneration:         true,
		AllowBatchImageGeneration:    true,
		ImageRateIndependent:         true,
		ImageRateMultiplier:          1.5,
		ImagePrice1K:                 &price1K,
		ImagePrice2K:                 &price2K,
		ImagePrice4K:                 &price4K,
		BatchImageDiscountMultiplier: 0.5,
		BatchImageHoldMultiplier:     0.6,
	}
	subUser := &User{ID: userID, Email: "sub-u@example.test", Role: RoleUser, SubsiteID: &subID}

	imgRes := subSvc.ResolveSubsiteImageConfig(ctx, subUser, mainGroup, userID, imgGroupID)
	require.True(t, imgRes.Applied)
	require.True(t, imgRes.AllowImageGeneration)
	require.True(t, imgRes.HasCustomImageRate)
	require.InDelta(t, 2.5, imgRes.EffectiveImageRate, 1e-9)
	require.InDelta(t, 1.5, imgRes.ImageFloorRate, 1e-9)
	require.True(t, imgRes.EligibleForSpread)

	// Batch Image submits at 2.5x and settles spread against 1.5x floor!
	batchSvc, batchRepo, _, _, _ := newTestBatchImagePublicService(true)
	batchSvc.SubsiteService = subSvc
	batchSvc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{imgGroupID: mainGroup}}
	batchRes, err := batchSvc.Submit(ctx, BatchImageOwner{
		UserID:   userID,
		APIKeyID: 55,
		GroupID:  &imgGroupID,
		APIKey:   &APIKey{ID: 55, UserID: userID, User: subUser, GroupID: &imgGroupID, Group: mainGroup},
	}, validBatchImageSubmitRequest(), "")
	require.NoError(t, err)
	job := batchRepo.jobs[batchRes.ID]
	require.InDelta(t, 2.5, job.GroupRateMultiplier, 1e-9)
	require.NotNil(t, job.SubsiteFloorRate)
	require.InDelta(t, 1.5, *job.SubsiteFloorRate, 1e-9)
	require.NotNil(t, job.SubsiteSpreadEligible)
	require.True(t, *job.SubsiteSpreadEligible)

	job.Status = BatchImageJobStatusSettling
	job.SuccessCount = 2
	settleSvc := &BatchImageSettlementService{
		Repo:           batchRepo,
		BillingRepo:    &fakeBatchImageBillingRepo{},
		Pricing:        batchSvc.Pricing,
		SubsiteService: subSvc,
	}
	settled, err := settleSvc.Settle(ctx, job.BatchID)
	require.NoError(t, err)
	// unit=0.134 (Group.ImagePrice1K), groupMult=2.5, discount=0.5 => billableUnit=0.1675 => 2 images = 0.335
	require.InDelta(t, 0.335, settled.ActualCost, 1e-9)
	require.Len(t, subRepo.creditCalls, 1)
	// platformCost = 0.335 * (1.5 / 2.5) = 0.201, spread = 0.134
	require.Equal(t, "0.20100000", subRepo.creditCalls[0].PlatformCost.StringFixed(8))
	require.Equal(t, "0.13400000", subRepo.creditCalls[0].SpreadAmount.StringFixed(8))

	// Inflight reservation uses subsite custom image rate (2.5x)
	gwSvc := &GatewayService{cfg: &config.Config{}, billingService: &BillingService{}, subsiteService: subSvc}
	_, inflightImgRate := gwSvc.inflightEstimateDeps().rates(ctx, &APIKey{ID: 55, UserID: userID, User: subUser, GroupID: &imgGroupID, Group: mainGroup})
	require.InDelta(t, 2.5, inflightImgRate, 1e-9)

	// Model Plaza overlay reflects retail image multiplier (2.5x) for both logged-in user and anonymous tenant
	apiKeySvc := &APIKeyService{
		subsiteService: subSvc,
		userRepo:       &advUserRepo{users: map[int64]*User{userID: subUser}},
	}
	plazaInput := []PlazaGroup{{
		ID:                   imgGroupID,
		Name:                 "主站生图分组",
		Platform:             PlatformGemini,
		RateMultiplier:       1.0,
		ImageRateIndependent: true,
		ImageRateMultiplier:  1.5,
	}}
	plazaUserOut, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, userID, nil, plazaInput, nil, nil)
	require.Len(t, plazaUserOut, 1)
	require.True(t, plazaUserOut[0].ImageRateIndependent)
	require.InDelta(t, 2.5, plazaUserOut[0].ImageRateMultiplier, 1e-9)

	tenant := &SubsiteTenant{ID: subID, Status: SubsiteStatusActive}
	plazaAnonOut, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, tenant, plazaInput, nil, nil)
	require.Len(t, plazaAnonOut, 1)
	require.True(t, plazaAnonOut[0].ImageRateIndependent)
	require.InDelta(t, 2.5, plazaAnonOut[0].ImageRateMultiplier, 1e-9)

	// --- Invariant #2 (Runtime Floor Clamp): Main-site raises floor from 1.5 -> 3.0 while subsite saved 2.5 ---
	subRepo.distGroups[0].ImageRateMultiplier = 3.0
	mainGroup.ImageRateMultiplier = 3.0
	subSvc.InvalidateCaches(ctx)

	clampedRes := subSvc.ResolveSubsiteImageConfig(ctx, subUser, mainGroup, userID, imgGroupID)
	require.True(t, clampedRes.HasCustomImageRate)
	require.InDelta(t, 3.0, clampedRes.EffectiveImageRate, 1e-9, "runtime rate MUST clamp up to raised platform image floor")
	require.InDelta(t, 3.0, clampedRes.ImageFloorRate, 1e-9)
	require.False(t, clampedRes.EligibleForSpread, "clamped rate at floor MUST produce zero spread")

	// --- Invariant #1: Subsite allow_image_generation=false blocks ALL paths ---
	_, err = consoleSvc.UpdateOwnerGroup(ctx, sub, imgGroupID, SubsiteOwnerGroupUpdateInput{
		Enabled:                 true,
		DisplayName:             "分站禁生图",
		RateMultiplier:          1.4,
		AllowImageGenerationSet: true,
		AllowImageGeneration:    r1r2PtrBool(false),
		ImageRateMultiplierSet:  true,
		ImageRateMultiplier:     nil,
	})
	require.NoError(t, err)

	// Personal API key runtime constraints clone Group and flip AllowImageGeneration=false
	keyPersonal := &APIKey{ID: 61, UserID: userID, User: subUser, GroupID: &imgGroupID, Group: mainGroup}
	apiKeySvc.ApplySubsiteRuntimeGroupConstraints(ctx, keyPersonal)
	require.False(t, GroupAllowsImageGeneration(keyPersonal.Group))
	require.False(t, keyPersonal.Group.AllowBatchImageGeneration)
	require.True(t, mainGroup.AllowImageGeneration, "shared Group pointer MUST NOT be mutated in place")

	// Team API key runtime constraints also flip AllowImageGeneration=false
	keyTeam := &APIKey{
		ID:      62,
		UserID:  userID,
		TeamID:  &teamID,
		Team:    &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive, SubsiteID: &subID},
		GroupID: &imgGroupID,
		Group:   mainGroup,
	}
	apiKeySvc.ApplySubsiteRuntimeGroupConstraints(ctx, keyTeam)
	require.False(t, GroupAllowsImageGeneration(keyTeam.Group))

	// Batch Image Submit & ListModels blocked with ErrBatchImageGroupDisabled
	_, err = batchSvc.Submit(ctx, BatchImageOwner{
		UserID:   userID,
		APIKeyID: 61,
		GroupID:  &imgGroupID,
		APIKey:   &APIKey{ID: 61, UserID: userID, User: subUser, GroupID: &imgGroupID, Group: mainGroup},
	}, validBatchImageSubmitRequest(), "")
	require.ErrorIs(t, err, ErrBatchImageGroupDisabled)

	_, err = batchSvc.ListModels(ctx, BatchImageOwner{
		UserID:   userID,
		APIKeyID: 61,
		GroupID:  &imgGroupID,
		APIKey:   &APIKey{ID: 61, UserID: userID, User: subUser, GroupID: &imgGroupID, Group: mainGroup},
	})
	require.ErrorIs(t, err, ErrBatchImageGroupDisabled)

	// Main-site allow_image_generation=false CANNOT be overridden by stale DB allow_image_generation=true
	subRepo.groupConfigs[subID] = []SubsiteGroupConfig{{
		SubsiteID:            subID,
		GroupID:              imgGroupID,
		Enabled:              true,
		RateMultiplier:       1.4,
		AllowImageGeneration: r1r2PtrBool(true),
	}}
	subRepo.distGroups[0].AllowImageGeneration = false
	subSvc.InvalidateCaches(ctx)

	overriddenRes := subSvc.ResolveSubsiteImageConfig(ctx, subUser, mainGroup, userID, imgGroupID)
	require.False(t, overriddenRes.AllowImageGeneration, "subsite true MUST NEVER override main-site allow_image_generation=false")

	// Fail closed when pricing snapshot load fails for a known subsite user
	brokenRepo := &advSubsiteRepo{subsites: map[int64]*Subsite{}} // GetSubsiteByID returns ErrSubsiteNotFound
	brokenSvc := NewSubsiteService(brokenRepo, nil, nil, nil, nil, nil)
	failClosedRes := brokenSvc.ResolveSubsiteImageConfig(ctx, subUser, mainGroup, userID, imgGroupID)
	require.True(t, failClosedRes.Applied)
	require.False(t, failClosedRes.AllowImageGeneration, "known subsite user MUST fail closed on snapshot load error")

	// Also fail closed on transient DB error
	errRepo := &issue993ErrorSubsiteRepo{err: errors.New("db unavailable")}
	errSubSvc := NewSubsiteService(errRepo, nil, nil, nil, nil, nil)
	failClosedErrRes := errSubSvc.ResolveSubsiteImageConfig(ctx, subUser, mainGroup, userID, imgGroupID)
	require.True(t, failClosedErrRes.Applied)
	require.False(t, failClosedErrRes.AllowImageGeneration)
}

type issue993PersistingSubsiteRepo struct {
	*advSubsiteRepo
}

func (r *issue993PersistingSubsiteRepo) UpsertGroupConfig(_ context.Context, cfg *SubsiteGroupConfig) error {
	if r.groupConfigs == nil {
		r.groupConfigs = make(map[int64][]SubsiteGroupConfig)
	}
	list := r.groupConfigs[cfg.SubsiteID]
	for i := range list {
		if list[i].GroupID == cfg.GroupID {
			list[i] = *cfg
			r.groupConfigs[cfg.SubsiteID] = list
			return nil
		}
	}
	r.groupConfigs[cfg.SubsiteID] = append(list, *cfg)
	return nil
}

type issue993ErrorSubsiteRepo struct {
	SubsiteRepository
	err error
}

func (r *issue993ErrorSubsiteRepo) GetSubsiteByID(_ context.Context, _ int64) (*Subsite, error) {
	return nil, r.err
}

func TestIssue993_GeminiAndChatImageGenerationIntentDetection(t *testing.T) {
	require.True(t, IsGeminiImageGenerationRequest("gemini-3-pro-image-preview", "", nil))
	require.True(t, IsGeminiImageGenerationRequest("custom-alias", "gemini-2.5-flash-image", nil))
	require.True(t, IsGeminiImageGenerationRequest("imagen-3.0-generate-002", "", nil))
	require.True(t, IsGeminiImageGenerationRequest("models/imagen-4.0-fast-generate-001", "", nil))
	require.True(t, IsGeminiImageGenerationRequest("custom-alias:predict", "", nil))
	require.True(t, IsGeminiImageGenerationRequest("gemini-2.5-flash", "", []byte(`{"generationConfig":{"responseModalities":["TEXT","IMAGE"]}}`)))
	require.True(t, IsGeminiImageGenerationRequest("gemini-2.5-flash", "", []byte(`{"generation_config":{"image_config":{"imageSize":"2K"}}}`)))
	require.False(t, IsGeminiImageGenerationRequest("gemini-2.5-pro", "", []byte(`{"generationConfig":{"responseModalities":["TEXT"]}}`)))

	require.True(t, IsChatCompletionsImageGenerationRequest("gemini-3-pro-image", "", nil))
	require.True(t, IsChatCompletionsImageGenerationRequest("imagen-3.0-generate-002", "", nil))
	require.True(t, IsChatCompletionsImageGenerationRequest("gpt-image-1", "", nil))
	require.True(t, IsChatCompletionsImageGenerationRequest("grok-imagine", "", nil))
	require.True(t, IsChatCompletionsImageGenerationRequest("grok-imagine-image-2.0", "", nil))
	require.True(t, IsChatCompletionsImageGenerationRequest("xai/grok-imagine-image", "", nil))
	require.False(t, IsChatCompletionsImageGenerationRequest("grok-imagine-video-1.5", "", nil))
	require.True(t, IsChatCompletionsImageGenerationRequest("gpt-4o", "", []byte(`{"model":"gpt-4o","modalities":["text","image"]}`)))
	require.False(t, IsChatCompletionsImageGenerationRequest("gpt-4o", "", []byte(`{"model":"gpt-4o","modalities":["text"]}`)))
}

func TestIssue993_MainSiteTeamKeyNeverLeaksPersonalSubsiteImageConfig(t *testing.T) {
	ctx := context.Background()
	subID := int64(92)
	userID := int64(9201)
	teamID := int64(9202)
	groupID := int64(33)
	disallow := false
	customRate := 2.5

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 920, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{{
			ID:                   groupID,
			Name:                 "MainImageGroup",
			Platform:             PlatformOpenAI,
			RateMultiplier:       1.0,
			SubsiteDistributable: true,
			AllowImageGeneration: true,
			ImageRateIndependent: true,
			ImageRateMultiplier:  1.5,
			ImageConfigKnown:     true,
		}},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {{
				SubsiteID:            subID,
				GroupID:              groupID,
				Enabled:              true,
				RateMultiplier:       1.2,
				AllowImageGeneration: &disallow,
				ImageRateMultiplier:  &customRate,
			}},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	subUser := &User{ID: userID, Email: "sub-member@example.test", Role: RoleUser, SubsiteID: &subID}
	mainGroup := &Group{
		ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.0,
		SubsiteDistributable: true, AllowImageGeneration: true,
		ImageRateIndependent: true, ImageRateMultiplier: 1.5,
	}

	// Main-site team key (Team.SubsiteID == nil) held by a subsite user MUST NOT inherit personal subsite image config.
	mainTeamKey := &APIKey{
		ID: 700, UserID: userID, User: subUser,
		TeamID:  &teamID,
		Team:    &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive, SubsiteID: nil},
		GroupID: &groupID, Group: mainGroup,
	}
	resMainTeam := resolveAPIKeyImageConfigWithSubsite(ctx, subSvc, mainTeamKey, subUser, mainGroup)
	require.False(t, resMainTeam.Applied)
	require.True(t, resMainTeam.AllowImageGeneration)
	require.False(t, resMainTeam.HasCustomImageRate)

	// Main-site team key with nil Team struct still must not fall through to personal subsite.
	mainTeamKeyNilCtx := &APIKey{
		ID: 701, UserID: userID, User: subUser,
		TeamID:  &teamID,
		GroupID: &groupID, Group: mainGroup,
	}
	resMainTeamNil := resolveAPIKeyImageConfigWithSubsite(ctx, subSvc, mainTeamKeyNilCtx, subUser, mainGroup)
	require.False(t, resMainTeamNil.Applied)
	require.True(t, resMainTeamNil.AllowImageGeneration)
	require.False(t, resMainTeamNil.HasCustomImageRate)

	// Subsite-bound team key DOES apply subsite config.
	subTeamID := int64(9203)
	subTeamKey := &APIKey{
		ID: 702, UserID: userID, User: subUser,
		TeamID:  &subTeamID,
		Team:    &APIKeyTeamContext{ID: subTeamID, Status: TeamStatusActive, SubsiteID: &subID},
		GroupID: &groupID, Group: mainGroup,
	}
	resSubTeam := resolveAPIKeyImageConfigWithSubsite(ctx, subSvc, subTeamKey, subUser, mainGroup)
	require.True(t, resSubTeam.Applied)
	require.False(t, resSubTeam.AllowImageGeneration)
}

func TestIssue993_GetUserSubsiteIDErrorFailsClosed(t *testing.T) {
	ctx := context.Background()
	groupID := int64(34)
	userID := int64(9301)
	mainGroup := &Group{
		ID: groupID, Platform: PlatformGemini, RateMultiplier: 1.0,
		SubsiteDistributable: true, AllowImageGeneration: true,
	}

	// Partial user (empty Email/Role) forces GetUserSubsiteIDCached lookup.
	partialUser := &User{ID: userID}

	errRepo := &advSubsiteRepo{
		getUserSubsiteErr: errors.New("pg connection timeout"),
	}
	errSvc := NewSubsiteService(errRepo, nil, nil, nil, nil, nil)

	imgRes := errSvc.ResolveSubsiteImageConfig(ctx, partialUser, mainGroup, userID, groupID)
	require.True(t, imgRes.Applied, "DB error on GetUserSubsiteIDCached MUST fail closed with Applied=true")
	require.False(t, imgRes.AllowImageGeneration, "DB error on GetUserSubsiteIDCached MUST deny image generation")

	proj := errSvc.ProjectSubsiteGroupForUser(ctx, userID, nil, groupID, "MainGroup", "desc", 1.0)
	require.NotNil(t, proj.AllowImageGeneration, "ProjectSubsiteGroupForUser MUST fail closed on GetUserSubsiteIDCached error")
	require.False(t, *proj.AllowImageGeneration)

	// Confirmed non-subsite (err == nil, subsiteID == nil) keeps main-site behavior.
	okRepo := &advSubsiteRepo{userSubsite: map[int64]*int64{}}
	okSvc := NewSubsiteService(okRepo, nil, nil, nil, nil, nil)
	okRes := okSvc.ResolveSubsiteImageConfig(ctx, partialUser, mainGroup, userID, groupID)
	require.False(t, okRes.Applied)
	require.True(t, okRes.AllowImageGeneration)

	okProj := okSvc.ProjectSubsiteGroupForUser(ctx, userID, nil, groupID, "MainGroup", "desc", 1.0)
	require.Nil(t, okProj.AllowImageGeneration)
}

func TestIssue993_VideoInflightReservationIgnoresSubsiteImageRate(t *testing.T) {
	ctx := context.Background()
	subID := int64(93)
	userID := int64(9305)
	groupID := int64(35)
	imgPrice := 0.10
	vidPrice := 0.10
	subImgRate := 5.0

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 930, Status: SubsiteStatusActive, MaxMarkupRatio: 6.0},
		},
		distGroups: []SubsiteDistributableGroup{{
			ID:                   groupID,
			Name:                 "GrokMediaGroup",
			Platform:             PlatformGrok,
			RateMultiplier:       1.0,
			SubsiteDistributable: true,
			AllowImageGeneration: true,
			ImageRateIndependent: true,
			ImageRateMultiplier:  1.5,
			ImageConfigKnown:     true,
		}},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {{
				SubsiteID:           subID,
				GroupID:             groupID,
				Enabled:             true,
				RateMultiplier:      1.0,
				ImageRateMultiplier: &subImgRate,
			}},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	subUser := &User{ID: userID, Email: "vid-sub@example.test", Role: RoleUser, SubsiteID: &subID}

	// Case 1: VideoRateIndependent=true (1.5x) while subsite image_rate_multiplier=5.0x.
	grpIndep := &Group{
		ID:                   groupID,
		Platform:             PlatformGrok,
		RateMultiplier:       1.0,
		SubsiteDistributable: true,
		AllowImageGeneration: true,
		ImageRateIndependent: true,
		ImageRateMultiplier:  1.5,
		ImagePrice1K:         &imgPrice,
		ImagePrice2K:         &imgPrice,
		ImagePrice4K:         &imgPrice,
		VideoRateIndependent: true,
		VideoRateMultiplier:  1.5,
		VideoPrice480P:       &vidPrice,
	}
	gwSvc := &OpenAIGatewayService{cfg: &config.Config{}, billingService: &BillingService{}, subsiteService: subSvc}
	keyIndep := &APIKey{ID: 710, UserID: userID, User: subUser, GroupID: &groupID, Group: grpIndep}

	imgEst, imgOK := gwSvc.EstimateInflightReservation(ctx, keyIndep, InflightEstimateRequest{
		Model: "grok-imagine-image", Kind: InflightEstimateImage, Units: 1,
	})
	require.True(t, imgOK)
	require.InDelta(t, 0.50, imgEst, 1e-9, "image inflight should use subsite image rate 5.0x")

	vidEst, vidOK := gwSvc.EstimateInflightReservation(ctx, keyIndep, InflightEstimateRequest{
		Model: "grok-imagine-video", Kind: InflightEstimateVideo, Units: 1, VideoResolution: "480p", VideoDurationSeconds: 1,
	})
	require.True(t, vidOK)
	require.InDelta(t, 0.15, vidEst, 1e-9, "video inflight must use video rate 1.5x, NOT subsite image rate 5.0x")

	// Case 2: VideoRateIndependent=false -> uses text/base rate 1.0x, still NOT subsite image rate 5.0x.
	grpShared := *grpIndep
	grpShared.VideoRateIndependent = false
	keyShared := &APIKey{ID: 711, UserID: userID, User: subUser, GroupID: &groupID, Group: &grpShared}
	vidSharedEst, vidSharedOK := gwSvc.EstimateInflightReservation(ctx, keyShared, InflightEstimateRequest{
		Model: "grok-imagine-video", Kind: InflightEstimateVideo, Units: 1, VideoResolution: "480p", VideoDurationSeconds: 1,
	})
	require.True(t, vidSharedOK)
	require.InDelta(t, 0.10, vidSharedEst, 1e-9, "video inflight must not be magnified by subsite image_rate_multiplier")
}

func TestIssue993_OpenAIUsageMixedImageSearchSpreadAndBranchClassification(t *testing.T) {
	ctx := context.Background()
	subID := int64(94)
	userID := int64(9401)
	groupID := int64(36)
	imgPrice := 0.10
	searchPrice1k := 10.0 // $0.01 per search
	subImgRate := 2.5

	makeSubsiteFixture := func() (*advSubsiteRepo, *SubsiteService) {
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 940, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			},
			distGroups: []SubsiteDistributableGroup{{
				ID:                   groupID,
				Name:                 "OpenAIImageGroup",
				Platform:             PlatformOpenAI,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
				AllowImageGeneration: true,
				ImageRateIndependent: true,
				ImageRateMultiplier:  1.5,
				ImagePrice1K:         &imgPrice,
				ImageConfigKnown:     true,
			}},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				subID: {{
					SubsiteID:           subID,
					GroupID:             groupID,
					Enabled:             true,
					RateMultiplier:      1.2,
					ImageRateMultiplier: &subImgRate,
				}},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		}
		return repo, NewSubsiteService(repo, nil, nil, nil, nil, nil)
	}

	group := &Group{
		ID:                   groupID,
		Platform:             PlatformOpenAI,
		RateMultiplier:       1.0,
		SubsiteDistributable: true,
		AllowImageGeneration: true,
		ImageRateIndependent: true,
		ImageRateMultiplier:  1.5,
		ImagePrice1K:         &imgPrice,
		SearchPricePer1k:     &searchPrice1k,
		ToolRateIndependent:  false,
	}
	subUser := &User{ID: userID, Email: "oai-sub@example.test", Role: RoleUser, SubsiteID: &subID}
	apiKey := &APIKey{ID: 720, UserID: userID, User: subUser, GroupID: &groupID, Group: group}
	account := &Account{ID: 721, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	// Case A: Pure per-image request accrues spread at subsite image rate (2.5 vs floor 1.5).
	t.Run("pure per-image uses subsite image rate and spread", func(t *testing.T) {
		subRepo, subSvc := makeSubsiteFixture()
		logs := &openAIRecordUsageLogRepoStub{inserted: true}
		settlement := &openAIRecordUsageBillingRepoStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, settlement, nil, nil, nil)
		svc.SetSubsiteService(subSvc)

		err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:  "req-pure-image",
				Model:      "gpt-image-2",
				ImageCount: 1,
				ImageSize:  "1K",
			},
			APIKey: apiKey, User: subUser, Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, logs.lastLog)
		require.InDelta(t, 2.5, logs.lastLog.RateMultiplier, 1e-9)
		require.Len(t, subRepo.creditCalls, 1)
		// billed = 0.10 * 2.5 = 0.25; platformCost = 0.25 * (1.5 / 2.5) = 0.15; spread = 0.10
		require.Equal(t, "0.15000000", subRepo.creditCalls[0].PlatformCost.StringFixed(8))
		require.Equal(t, "0.10000000", subRepo.creditCalls[0].SpreadAmount.StringFixed(8))
	})

	// Case B: Mixed per-image + built-in search surcharge with diverging image/text rates disables spread (no inflation).
	t.Run("mixed image and search disables spread when rates diverge", func(t *testing.T) {
		subRepo, subSvc := makeSubsiteFixture()
		logs := &openAIRecordUsageLogRepoStub{inserted: true}
		settlement := &openAIRecordUsageBillingRepoStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, settlement, nil, nil, nil)
		svc.SetSubsiteService(subSvc)

		err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:   "req-mixed-image-search",
				Model:       "gpt-image-2",
				ImageCount:  1,
				ImageSize:   "1K",
				SearchCount: 1,
			},
			APIKey: apiKey, User: subUser, Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, logs.lastLog)
		require.Empty(t, subRepo.creditCalls, "mixed image+search with diverging image/text subsite rates must not inflate spread")
	})

	// Case C: WebSearchCalls early-return branch with ImageCount>0 MUST NOT classify as isPerImageCharge.
	t.Run("web search early-return branch not misclassified as per-image", func(t *testing.T) {
		subRepo, subSvc := makeSubsiteFixture()
		logs := &openAIRecordUsageLogRepoStub{inserted: true}
		settlement := &openAIRecordUsageBillingRepoStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, settlement, nil, nil, nil)
		svc.SetSubsiteService(subSvc)

		err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:      "req-websearch-with-imgcount",
				Model:          "gpt-5.4",
				WebSearchCalls: 2,
				ImageCount:     1,
				ImageSize:      "1K",
			},
			APIKey: apiKey, User: subUser, Account: account,
		})
		require.NoError(t, err)
		require.NotNil(t, logs.lastLog)
		require.InDelta(t, 1.2, logs.lastLog.RateMultiplier, 1e-9, "WebSearch early-return must not record imageMultiplier")
		require.Len(t, subRepo.creditCalls, 1)
		// Search billed = 2 * 0.01 * 1.2 = 0.024; floor 1.0 => platformCost = 0.02, spread = 0.004 (NOT image floor/rate!)
		require.Equal(t, "0.02000000", subRepo.creditCalls[0].PlatformCost.StringFixed(8))
		require.Equal(t, "0.00400000", subRepo.creditCalls[0].SpreadAmount.StringFixed(8))
	})
}

type issue993DistGroupsRaceRepo struct {
	*advSubsiteRepo
	onList func()
}

func (r *issue993DistGroupsRaceRepo) ListDistributableGroups(ctx context.Context) ([]SubsiteDistributableGroup, error) {
	if r.onList != nil {
		r.onList()
	}
	return r.advSubsiteRepo.ListDistributableGroups(ctx)
}

type issue993ExclusiveRevokeFailRepo struct {
	*advSubsiteRepo
	revokeErr error
}

func (r *issue993ExclusiveRevokeFailRepo) RevokeUnauthorizedExclusiveGroupOnSubsites(_ context.Context, _ int64) ([]int64, error) {
	return nil, r.revokeErr
}

func TestIssue993_CacheInvalidationHardening(t *testing.T) {
	ctx := context.Background()

	// 1. loadDistributableGroupsMap must NOT write stale result to distGroupsCache if pricingCacheGen advanced mid-flight.
	var subSvc *SubsiteService
	raceRepo := &issue993DistGroupsRaceRepo{
		advSubsiteRepo: &advSubsiteRepo{
			distGroups: []SubsiteDistributableGroup{{ID: 1, Name: "Stale", SubsiteDistributable: true}},
		},
	}
	subSvc = NewSubsiteService(raceRepo, nil, nil, nil, nil, nil)
	invalidatedOnce := false
	raceRepo.onList = func() {
		if !invalidatedOnce {
			invalidatedOnce = true
			subSvc.InvalidateLocalCaches()
		}
	}
	_, err := subSvc.loadDistributableGroupsMap(ctx)
	require.NoError(t, err)
	_, hit := subSvc.getDistributableGroupsCachedOnly()
	require.False(t, hit, "stale in-flight ListDistributableGroups result MUST NOT populate distGroupsCache after invalidation")

	// 2. AdminService.UpdateGroup MUST still invalidate subsite caches when RevokeUnauthorizedExclusiveGroup returns an error.
	groupID := int64(50)
	failSubRepo := &issue993ExclusiveRevokeFailRepo{
		advSubsiteRepo: &advSubsiteRepo{
			distGroups: []SubsiteDistributableGroup{{ID: groupID, Name: "DistGroup", SubsiteDistributable: true}},
		},
		revokeErr: errors.New("revoke failed"),
	}
	failSubSvc := NewSubsiteService(failSubRepo, nil, nil, nil, nil, nil)
	// Warm distGroupsCache before UpdateGroup.
	_, err = failSubSvc.loadDistributableGroupsMap(ctx)
	require.NoError(t, err)
	_, hit = failSubSvc.getDistributableGroupsCachedOnly()
	require.True(t, hit)

	grpRepo := newR1R2GroupRepo()
	grpRepo.groups[groupID] = &Group{
		ID:                   groupID,
		Name:                 "DistGroup",
		Platform:             PlatformOpenAI,
		Status:               StatusActive,
		RateMultiplier:       1.0,
		SubsiteDistributable: true,
		IsExclusive:          false,
	}
	adminSvc := &adminServiceImpl{
		groupRepo:      grpRepo,
		subsiteService: failSubSvc,
	}
	exclusiveTrue := true
	_, err = adminSvc.UpdateGroup(ctx, groupID, &UpdateGroupInput{
		IsExclusive: &exclusiveTrue,
	})
	require.NoError(t, err)
	_, hitAfter := failSubSvc.getDistributableGroupsCachedOnly()
	require.False(t, hitAfter, "AdminService.UpdateGroup MUST invalidate subsite caches even when RevokeUnauthorizedExclusiveGroup errors")
}
