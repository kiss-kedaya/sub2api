//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteSelfOperated_UserCustomRateHonoredAcrossAllBillingPaths(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	userCustomID := int64(14736)
	userDefaultID := int64(14737)
	userHigherID := int64(14738)
	groupID := int64(229)
	bonusGroupID := int64(231)
	balanceMode := SubsiteFundingModeBalanceOnly
	bonusMode := SubsiteFundingModeBonusOnly

	advSubRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {
				ID:                   subID,
				OwnerUserID:          8299,
				Status:               SubsiteStatusActive,
				CommissionFreezeDays: 7,
			},
		},
		userRates: map[int64][]SubsiteUserGroupRate{
			subID: {
				{SubsiteID: subID, UserID: userCustomID, GroupID: groupID, RateMultiplier: 0.05},
				{SubsiteID: subID, UserID: userHigherID, GroupID: groupID, RateMultiplier: 0.35},
				{SubsiteID: subID, UserID: userCustomID, GroupID: bonusGroupID, RateMultiplier: 0.04},
			},
		},
	}
	subSvc := NewSubsiteService(advSubRepo, nil, nil, nil, nil, nil)
	billingSvc := NewBillingService(&config.Config{}, nil)
	usageRepo := &r4UsageLogRepoRecorder{}
	billingRepo := &r4UsageBillingRepoRecorder{}
	userRepo := &r4UserRepoBasic{users: map[int64]*User{
		userCustomID:  {ID: userCustomID, Status: StatusActive, Balance: 100, SubsiteID: &subID},
		userDefaultID: {ID: userDefaultID, Status: StatusActive, Balance: 100, SubsiteID: &subID},
		userHigherID:  {ID: userHigherID, Status: StatusActive, Balance: 100, SubsiteID: &subID},
	}}

	group := &Group{
		ID:                      groupID,
		Name:                    "self-op-0.2x",
		Platform:                PlatformOpenAI,
		Status:                  StatusActive,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &balanceMode,
		RateMultiplier:          0.20,
	}
	bonusGroup := &Group{
		ID:                      bonusGroupID,
		Name:                    "self-op-bonus-0.2x",
		Platform:                PlatformOpenAI,
		Status:                  StatusActive,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &bonusMode,
		RateMultiplier:          0.20,
	}

	apiKeyCustom := &APIKey{ID: 101, UserID: userCustomID, GroupID: &group.ID, Group: group, User: userRepo.users[userCustomID]}
	apiKeyDefault := &APIKey{ID: 102, UserID: userDefaultID, GroupID: &group.ID, Group: group, User: userRepo.users[userDefaultID]}
	apiKeyHigher := &APIKey{ID: 103, UserID: userHigherID, GroupID: &group.ID, Group: group, User: userRepo.users[userHigherID]}
	apiKeyBonus := &APIKey{ID: 104, UserID: userCustomID, GroupID: &bonusGroup.ID, Group: bonusGroup, User: userRepo.users[userCustomID]}

	// 1. Admission snapshot freezes L2 custom user rate (0.05 / 0.35), default user gets 0.20.
	apiKeySvc := &APIKeyService{}
	apiKeySvc.SetSubsiteService(subSvc)

	snapCustom := apiKeySvc.ResolveSelfOperatedSnapshot(ctx, apiKeyCustom)
	require.NotNil(t, snapCustom)
	require.NotNil(t, snapCustom.EffectiveRate)
	require.InDelta(t, 0.05, *snapCustom.EffectiveRate, 1e-12)

	snapDefault := apiKeySvc.ResolveSelfOperatedSnapshot(ctx, apiKeyDefault)
	require.NotNil(t, snapDefault)
	require.NotNil(t, snapDefault.EffectiveRate)
	require.InDelta(t, 0.20, *snapDefault.EffectiveRate, 1e-12)

	snapHigher := apiKeySvc.ResolveSelfOperatedSnapshot(ctx, apiKeyHigher)
	require.NotNil(t, snapHigher)
	require.NotNil(t, snapHigher.EffectiveRate)
	require.InDelta(t, 0.35, *snapHigher.EffectiveRate, 1e-12)

	// 2. Preauthorization base multiplier honors L2 custom rate from admission snapshot.
	preauthMult := resolveBalancePreauthorizationBaseMultiplier(
		WithSubsiteSelfOperatedSnapshot(ctx, snapCustom),
		&config.Config{},
		apiKeyCustom,
		func(_ context.Context, _ *APIKey, _ int64, def float64) float64 { return def },
	)
	require.InDelta(t, 0.05, preauthMult, 1e-12)

	// 3. GatewayService.RecordUsage (Anthropic/Gemini) honors 0.05x BOTH with admission snapshot AND nil-snapshot fallback!
	gwSvc := &GatewayService{
		cfg:              &config.Config{},
		userRepo:         userRepo,
		usageLogRepo:     usageRepo,
		usageBillingRepo: billingRepo,
		billingService:   billingSvc,
	}
	gwSvc.SetSubsiteService(subSvc)

	// 3a. With admission snapshot + mid-flight group mutation (group bumped to 0.90x mid-flight): must stay 0.05x!
	mutatedGroup := *group
	mutatedGroup.RateMultiplier = 0.90
	mutatedKey := *apiKeyCustom
	mutatedKey.Group = &mutatedGroup
	err := gwSvc.RecordUsage(WithSubsiteSelfOperatedSnapshot(ctx, snapCustom), &RecordUsageInput{
		User:    userRepo.users[userCustomID],
		APIKey:  &mutatedKey,
		Account: &Account{ID: 55, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		Result: &ForwardResult{
			RequestID: "req-gw-snap-custom-005",
			Model:     "claude-sonnet-4",
			Usage:     ClaudeUsage{InputTokens: 100000, OutputTokens: 10000},
		},
	})
	require.NoError(t, err)
	require.Len(t, usageRepo.logs, 1)
	logGW1 := usageRepo.logs[0]
	require.InDelta(t, 0.05, logGW1.RateMultiplier, 1e-12)
	require.InDelta(t, logGW1.TotalCost*0.05, logGW1.ActualCost, 1e-8)

	// 3b. Without ctx snapshot (fallback path): SubsiteSelfOperatedSnapshotForBilling must NOT clobber 0.05x back to 0.20x!
	err = gwSvc.RecordUsage(ctx, &RecordUsageInput{
		User:    userRepo.users[userCustomID],
		APIKey:  apiKeyCustom,
		Account: &Account{ID: 55, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		Result: &ForwardResult{
			RequestID: "req-gw-fallback-custom-005",
			Model:     "claude-sonnet-4",
			Usage:     ClaudeUsage{InputTokens: 100000, OutputTokens: 10000},
		},
	})
	require.NoError(t, err)
	require.Len(t, usageRepo.logs, 2)
	logGW2 := usageRepo.logs[1]
	require.InDelta(t, 0.05, logGW2.RateMultiplier, 1e-12)
	require.InDelta(t, logGW2.TotalCost*0.05, logGW2.ActualCost, 1e-8)

	// 3c. Verify 4%/96% split is computed from the 0.05x ActualCost (NOT 0.20x)!
	require.Len(t, advSubRepo.creditCalls, 2)
	expBilled, expPlatform, expSpread := ComputeSubsiteSelfOperatedSplitDecimal(logGW2.ActualCost)
	require.True(t, advSubRepo.creditCalls[1].BilledAmount.Equal(expBilled))
	require.True(t, advSubRepo.creditCalls[1].PlatformCost.Equal(expPlatform))
	require.True(t, advSubRepo.creditCalls[1].SpreadAmount.Equal(expSpread))

	// 4. OpenAIGatewayService.RecordUsage honors 0.05x (admission snapshot + nil fallback), 0.20x default, and 0.04x bonus_only!
	oaiSvc := &OpenAIGatewayService{
		cfg:              &config.Config{},
		userRepo:         userRepo,
		usageLogRepo:     usageRepo,
		usageBillingRepo: billingRepo,
		billingService:   billingSvc,
	}
	oaiSvc.SetSubsiteService(subSvc)

	// 4a. With admission snapshot (0.05x)
	err = oaiSvc.RecordUsage(WithSubsiteSelfOperatedSnapshot(ctx, snapCustom), &OpenAIRecordUsageInput{
		User:    userRepo.users[userCustomID],
		APIKey:  apiKeyCustom,
		Account: &Account{ID: 56, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		Result: &OpenAIForwardResult{
			RequestID: "req-oai-snap-custom-005",
			Model:     "gpt-4o",
			Usage:     OpenAIUsage{InputTokens: 100000, OutputTokens: 10000},
		},
	})
	require.NoError(t, err)
	logOAI1 := usageRepo.logs[len(usageRepo.logs)-1]
	require.InDelta(t, 0.05, logOAI1.RateMultiplier, 1e-12)
	require.InDelta(t, logOAI1.TotalCost*0.05, logOAI1.ActualCost, 1e-8)

	// 4b. Without ctx snapshot (fallback path must keep 0.05x, NOT overwrite with 0.20x!)
	err = oaiSvc.RecordUsage(ctx, &OpenAIRecordUsageInput{
		User:    userRepo.users[userCustomID],
		APIKey:  apiKeyCustom,
		Account: &Account{ID: 56, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		Result: &OpenAIForwardResult{
			RequestID: "req-oai-fallback-custom-005",
			Model:     "gpt-4o",
			Usage:     OpenAIUsage{InputTokens: 100000, OutputTokens: 10000},
		},
	})
	require.NoError(t, err)
	logOAI2 := usageRepo.logs[len(usageRepo.logs)-1]
	require.InDelta(t, 0.05, logOAI2.RateMultiplier, 1e-12)
	require.InDelta(t, logOAI2.TotalCost*0.05, logOAI2.ActualCost, 1e-8)

	// 4c. Default user without L2 override still bills at 0.20x
	err = oaiSvc.RecordUsage(WithSubsiteSelfOperatedSnapshot(ctx, snapDefault), &OpenAIRecordUsageInput{
		User:    userRepo.users[userDefaultID],
		APIKey:  apiKeyDefault,
		Account: &Account{ID: 56, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		Result: &OpenAIForwardResult{
			RequestID: "req-oai-default-020",
			Model:     "gpt-4o",
			Usage:     OpenAIUsage{InputTokens: 100000, OutputTokens: 10000},
		},
	})
	require.NoError(t, err)
	logOAI3 := usageRepo.logs[len(usageRepo.logs)-1]
	require.InDelta(t, 0.20, logOAI3.RateMultiplier, 1e-12)
	require.InDelta(t, logOAI3.TotalCost*0.20, logOAI3.ActualCost, 1e-8)

	// 4d. bonus_only self-operated group with L2 0.04x deducts bonus at 0.04x (NOT 0.20x)
	snapBonus := oaiSvc.ResolveSelfOperatedSnapshot(ctx, apiKeyBonus, bonusGroup)
	require.NotNil(t, snapBonus)
	require.NotNil(t, snapBonus.EffectiveRate)
	require.InDelta(t, 0.04, *snapBonus.EffectiveRate, 1e-12)
	err = oaiSvc.RecordUsage(WithSubsiteSelfOperatedSnapshot(ctx, snapBonus), &OpenAIRecordUsageInput{
		User:    userRepo.users[userCustomID],
		APIKey:  apiKeyBonus,
		Account: &Account{ID: 56, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		Result: &OpenAIForwardResult{
			RequestID: "req-oai-bonus-004",
			Model:     "gpt-4o",
			Usage:     OpenAIUsage{InputTokens: 100000, OutputTokens: 10000},
		},
	})
	require.NoError(t, err)
	logOAI4 := usageRepo.logs[len(usageRepo.logs)-1]
	require.InDelta(t, 0.04, logOAI4.RateMultiplier, 1e-12)
	require.InDelta(t, logOAI4.TotalCost*0.04, logOAI4.ActualCost, 1e-8)
	require.InDelta(t, logOAI4.ActualCost, logOAI4.SubsiteBonusDeducted, 1e-8)
}

func TestSubsiteSelfOperated_BatchImageHonorsUserCustomRateWithoutCtxSnapshot(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	userID := int64(14736)
	groupID := int64(229)
	balanceMode := SubsiteFundingModeBalanceOnly

	advSubRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 8299, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
		},
		userRates: map[int64][]SubsiteUserGroupRate{
			subID: {{SubsiteID: subID, UserID: userID, GroupID: groupID, RateMultiplier: 0.05}},
		},
	}
	subSvc := NewSubsiteService(advSubRepo, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(newR3BonusWalletRepoStub())

	group := &Group{
		ID:                           groupID,
		Name:                         "self-op-batch-0.2x",
		Platform:                     PlatformGemini,
		Status:                       StatusActive,
		SubsiteID:                    &subID,
		SelfOperatedFundingMode:      &balanceMode,
		RateMultiplier:               0.20,
		AllowImageGeneration:         true,
		AllowBatchImageGeneration:    true,
		BatchImageDiscountMultiplier: 0.5,
		BatchImageHoldMultiplier:     0.6,
	}
	acc := testBatchImageAccount(101, AccountTypeAPIKey)
	acc.SubsiteID = &subID
	repo := &r4ThreadSafeBatchRepo{
		fakeBatchImageRepository: newFakeBatchImageRepository(),
	}
	geminiProvider := &r4ThreadSafeBatchProvider{name: BatchImageProviderGeminiAPI}
	billingCache := NewBillingCacheService(nil, &r4UserRepoBasic{users: map[int64]*User{
		userID: {ID: userID, Status: StatusActive, Balance: 50.0, SubsiteID: &subID},
	}}, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)
	cfg := &config.Config{
		RunMode: config.RunModeStandard,
		BatchImage: config.BatchImageConfig{
			Enabled:                 true,
			MaxItemsPerJobDefault:   10,
			MaxPromptCharsPerItem:   100,
			DefaultResponseMimeType: "image/png",
			DefaultImageSize:        "1K",
		},
	}
	publicSvc := &BatchImagePublicService{
		Repo:             repo,
		AccountRepo:      &publicBatchImageAccountRepo{accounts: []Account{acc}},
		GroupRepo:        &r4BatchGroupPricingRepo{group: group},
		Queue:            &r4ThreadSafeBatchQueue{},
		ProviderRegistry: NewBatchImageProviderRegistry(geminiProvider),
		Pricing:          &fakeBatchImagePricingResolver{unitPrice: 10.0},
		BillingRepo:      &fakeBatchImageBillingRepo{},
		BillingCache:     billingCache,
		AuthCache:        &r4ThreadSafeBatchAuthCache{},
		SubsiteService:   subSvc,
		Config:           cfg,
	}
	owner := BatchImageOwner{
		UserID:   userID,
		APIKeyID: 901,
		GroupID:  &groupID,
		APIKey: &APIKey{
			ID:      901,
			UserID:  userID,
			GroupID: &groupID,
			Group:   group,
			User:    &User{ID: userID, Status: StatusActive, Balance: 50.0, SubsiteID: &subID},
		},
	}

	// Call WITHOUT ctx snapshot: must resolve L2 0.05x (NOT 0.20x)!
	req := BatchImageSubmitRequest{
		Model: "gemini-3-pro-image-preview",
		Items: []BatchImageSubmitItem{{CustomID: "img-1", Prompt: "duck"}},
	}
	res, err := publicSvc.SubmitWithPreCreateCheck(ctx, owner, req, "", nil)
	require.NoError(t, err)
	require.NotNil(t, res)

	job := repo.jobs[res.ID]
	require.NotNil(t, job)
	require.NotNil(t, job.SubsiteEffectiveRate)
	require.InDelta(t, 0.05, *job.SubsiteEffectiveRate, 1e-12)
	// Batch image applies 0.5x batch discount on top of group multiplier: 10.0 * 0.5 * 0.05 = 0.25 (NOT 1.00!)
	require.InDelta(t, 0.25, job.EstimatedCost, 1e-9)

	// Main-site UserGroupRateRepo must NEVER override a self-operated group when SubsiteService is nil / not applied.
	mainRate := 0.70
	publicNoSubsite := &BatchImagePublicService{
		Repo:              repo,
		AccountRepo:       &publicBatchImageAccountRepo{accounts: []Account{acc}},
		GroupRepo:         &r4BatchGroupPricingRepo{group: group},
		UserGroupRateRepo: &fixedUserGroupRateRepo{rate: &mainRate},
		Queue:             &r4ThreadSafeBatchQueue{},
		ProviderRegistry:  NewBatchImageProviderRegistry(geminiProvider),
		Pricing:           &fakeBatchImagePricingResolver{unitPrice: 10.0},
		BillingRepo:       &fakeBatchImageBillingRepo{},
		BillingCache:      billingCache,
		AuthCache:         &r4ThreadSafeBatchAuthCache{},
		SubsiteService:    nil,
		Config:            cfg,
	}
	resNoSub, err := publicNoSubsite.SubmitWithPreCreateCheck(ctx, owner, req, "", nil)
	require.NoError(t, err)
	jobNoSub := repo.jobs[resNoSub.ID]
	require.NotNil(t, jobNoSub)
	require.NotNil(t, jobNoSub.SubsiteEffectiveRate)
	require.InDelta(t, 0.20, *jobNoSub.SubsiteEffectiveRate, 1e-12)
	require.InDelta(t, 1.00, jobNoSub.EstimatedCost, 1e-9)
	_ = time.Second
	_ = decimal.Zero
}

type fixedUserGroupRateRepo struct {
	UserGroupRateRepository
	rate *float64
}

func (r *fixedUserGroupRateRepo) GetByUserAndGroup(_ context.Context, _, _ int64) (*float64, error) {
	return r.rate, nil
}
