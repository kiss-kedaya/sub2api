//go:build unit

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type batchImagePricingTestAPIKeyLookup struct {
	keys map[int64]*APIKey
}

func (s *batchImagePricingTestAPIKeyLookup) GetByID(_ context.Context, id int64) (*APIKey, error) {
	if s == nil {
		return nil, ErrAPIKeyNotFound
	}
	k, ok := s.keys[id]
	if !ok || k == nil {
		return nil, ErrAPIKeyNotFound
	}
	return k, nil
}

func newBatchImagePricingTestCatalog(t *testing.T) (*PricingService, *BillingService) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "resources", "model-pricing", "model_prices_and_context_window.json"))
	require.NoError(t, err)
	pricingSvc := &PricingService{}
	parsed, err := pricingSvc.parsePricingData(data)
	require.NoError(t, err)
	pricingSvc.pricingData = parsed
	billingSvc := NewBillingService(&config.Config{}, pricingSvc)
	return pricingSvc, billingSvc
}

func newBatchImagePricingTestChannelService(channels []Channel, groupPlatforms map[int64]string) *ChannelService {
	cache := newEmptyChannelCache()
	for i := range channels {
		ch := channels[i]
		if !ch.IsActive() {
			continue
		}
		chCopy := ch
		for _, gid := range ch.GroupIDs {
			cache.channelByGroupID[gid] = &chCopy
			plat := groupPlatforms[gid]
			if plat != "" {
				cache.groupPlatform[gid] = plat
			}
			expandPricingToCache(cache, &chCopy, gid, plat)
		}
	}
	cache.loadedAt = time.Now()
	cache.populated = true
	cs := &ChannelService{}
	cs.cache.Store(cache)
	return cs
}

func batchImageTestFloatPtr(v float64) *float64 { return &v }

func TestBatchImagePricing_UsesPerImageCatalogRatesNotPerToken(t *testing.T) {
	ctx := context.Background()
	_, billingSvc := newBatchImagePricingTestCatalog(t)
	modelResolver := NewModelPricingResolver(nil, billingSvc)
	pricingResolver := &BatchImageModelPricingResolver{Resolver: modelResolver}

	// Regression for ~1,116x-1,300x underbilling: when group image_price_1k is unset,
	// batch image unit price must resolve per-image catalog rates, never output_cost_per_image_token.
	for _, tc := range []struct {
		model     string
		imageSize string
		want      float64
	}{
		{"gemini-3-pro-image-preview", "1K", 0.134},
		{"models/gemini-3-pro-image-preview", "1K", 0.134},
		{"publishers/google/models/gemini-3-pro-image-preview", "1K", 0.134},
		{"gemini-3-pro-image-preview", "2K", 0.134 * 1.5},
		{"gemini-3-pro-image-preview", "4K", 0.134 * 2},
		{"gemini-2.5-flash-image", "1K", 0.039},
		{"gemini-3.1-flash-image", "1K", 0.0672},
		{"gemini-3.1-flash-lite-image", "1K", 0.034},
	} {
		t.Run(tc.model+"_"+tc.imageSize, func(t *testing.T) {
			unit, err := pricingResolver.BatchImageUnitPrice(ctx, &BatchImageJob{
				Provider:  BatchImageProviderGeminiAPI,
				Model:     tc.model,
				ImageSize: tc.imageSize,
			})
			require.NoError(t, err)
			require.InDelta(t, tc.want, unit, 1e-12)
		})
	}

	// Non-image chat model carrying dirty output_cost_per_image=0.00012 in catalog must be rejected
	// in batch image pricing AND ignored in synchronous getDefaultImagePrice (fallback $0.134).
	_, err := pricingResolver.BatchImageUnitPrice(ctx, &BatchImageJob{
		Provider: BatchImageProviderGeminiAPI,
		Model:    "gemini-3.1-pro-preview",
	})
	require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)
	require.InDelta(t, defaultImageGenerationPrice, billingSvc.getDefaultImagePrice("gemini-3.1-pro-preview", "1K"), 1e-12)
	require.InDelta(t, defaultImageGenerationPrice*1.5, billingSvc.getDefaultImagePrice("gemini-3.1-pro-preview", "2K"), 1e-12)

	// Unknown model fails closed in batch image pricing (never falls back to generic $0.134).
	_, err = pricingResolver.BatchImageUnitPrice(ctx, &BatchImageJob{
		Provider: BatchImageProviderGeminiAPI,
		Model:    "totally-unknown-model",
	})
	require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)
}

func TestBatchImageModelPricingResolver_PrecedenceRestrictionsAndCNY(t *testing.T) {
	ctx := context.Background()
	_, billingSvc := newBatchImagePricingTestCatalog(t)
	groupID := int64(42)

	t.Run("channel restrict_models blocks even when group pricing and catalog exist", func(t *testing.T) {
		cs := newBatchImagePricingTestChannelService([]Channel{{
			ID:             1,
			Status:         StatusActive,
			GroupIDs:       []int64{groupID},
			RestrictModels: true,
			ModelPricing: []ChannelModelPricing{{
				Platform:        PlatformGemini,
				Models:          []string{"gemini-2.5-flash-image"},
				BillingMode:     BillingModeImage,
				PerRequestPrice: batchImageTestFloatPtr(0.05),
			}},
		}}, map[int64]string{groupID: PlatformGemini})

		group := &Group{
			ID:           groupID,
			Platform:     PlatformGemini,
			ImagePrice1K: batchImageTestFloatPtr(0.11),
			ModelPricing: []ChannelModelPricing{{
				Platform:        PlatformGemini,
				Models:          []string{"gemini-3-pro-image-preview"},
				BillingMode:     BillingModeImage,
				PerRequestPrice: batchImageTestFloatPtr(0.22),
			}},
		}
		resolver := &BatchImageModelPricingResolver{
			Resolver: NewModelPricingResolver(cs, billingSvc),
		}

		// Restricted model is rejected despite group exact card and catalog price.
		_, err := resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-3-pro-image-preview",
			GroupID: &groupID,
			Group:   group,
		})
		require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)

		// Allowed model succeeds and picks group flat image price over channel card.
		unit, err := resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-2.5-flash-image",
			GroupID: &groupID,
			Group:   group,
		})
		require.NoError(t, err)
		require.InDelta(t, 0.11, unit, 1e-12)
	})

	t.Run("precedence group model card > group flat price > channel card > catalog and exact before wildcard", func(t *testing.T) {
		cs := newBatchImagePricingTestChannelService([]Channel{{
			ID:       2,
			Status:   StatusActive,
			GroupIDs: []int64{groupID},
			ModelPricing: []ChannelModelPricing{
				{
					Platform:        PlatformGemini,
					Models:          []string{"gemini-3.1-flash-*"},
					BillingMode:     BillingModeImage,
					PerRequestPrice: batchImageTestFloatPtr(0.09),
				},
				{
					Platform:        PlatformGemini,
					Models:          []string{"gemini-3.1-flash-image"},
					BillingMode:     BillingModeImage,
					PerRequestPrice: batchImageTestFloatPtr(0.08),
				},
				{
					Platform:        PlatformGemini,
					Models:          []string{"gemini-2.5-flash-image"},
					BillingMode:     BillingModeImage,
					PricingCurrency: PricingCurrencyCNY,
					CNYExchangeRate: batchImageTestFloatPtr(7.0),
					PerRequestPrice: batchImageTestFloatPtr(0.70), // 0.70 CNY / 7.0 = 0.10 USD
				},
			},
		}}, map[int64]string{groupID: PlatformGemini})

		group := &Group{
			ID:       groupID,
			Platform: PlatformGemini,
			ModelPricing: []ChannelModelPricing{
				{
					Platform:        PlatformGemini,
					Models:          []string{"gemini-*"},
					BillingMode:     BillingModeImage,
					PerRequestPrice: batchImageTestFloatPtr(0.50),
				},
				{
					Platform:    PlatformGemini,
					Models:      []string{"gemini-3-pro-image-preview"},
					BillingMode: BillingModeImage,
					Intervals: []PricingInterval{
						{TierLabel: "1K", PerRequestPrice: batchImageTestFloatPtr(0.15)},
						{TierLabel: "2K", PerRequestPrice: batchImageTestFloatPtr(0.25)},
					},
				},
			},
		}
		resolver := &BatchImageModelPricingResolver{
			Resolver: NewModelPricingResolver(cs, billingSvc),
		}

		// Exact group card beats wildcard group card and honors size tier + date suffix.
		unit, err := resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:     "gemini-3-pro-image-preview-20261201",
			GroupID:   &groupID,
			Group:     group,
			ImageSize: "2K",
		})
		require.NoError(t, err)
		require.InDelta(t, 0.25, unit, 1e-12)

		// Catch-all wildcard group card blocks non-image chat model even with dirty catalog image price.
		_, err = resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-3.1-pro-preview",
			GroupID: &groupID,
			Group:   group,
		})
		require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)

		// Without group model pricing, exact channel card beats wildcard channel card, and CNY converts to USD.
		groupNoOverride := &Group{ID: groupID, Platform: PlatformGemini}
		unit, err = resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-3.1-flash-image",
			GroupID: &groupID,
			Group:   groupNoOverride,
		})
		require.NoError(t, err)
		require.InDelta(t, 0.08, unit, 1e-12)

		unit, err = resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-2.5-flash-image",
			GroupID: &groupID,
			Group:   groupNoOverride,
		})
		require.NoError(t, err)
		require.InDelta(t, 0.10, unit, 1e-12)
	})

	t.Run("legacy v0 job resolves group through APIKeyRepo and GroupRepo", func(t *testing.T) {
		apiKeyID := int64(88)
		group := &Group{
			ID:           groupID,
			Platform:     PlatformGemini,
			ImagePrice1K: batchImageTestFloatPtr(0.19),
		}
		resolver := &BatchImageModelPricingResolver{
			Resolver: NewModelPricingResolver(nil, billingSvc),
			APIKeyRepo: &batchImagePricingTestAPIKeyLookup{
				keys: map[int64]*APIKey{
					apiKeyID: {ID: apiKeyID, GroupID: &groupID},
				},
			},
			GroupRepo: &publicBatchImageGroupRepo{
				groups: map[int64]*Group{groupID: group},
			},
		}

		unit, err := resolver.BatchImageUnitPrice(ctx, &BatchImageJob{
			APIKeyID: &apiKeyID,
			Model:    "gemini-2.5-flash-image",
		})
		require.NoError(t, err)
		require.InDelta(t, 0.19, unit, 1e-12)
	})

	t.Run("fails closed on unavailable or unpopulated cold error channel cache instead of falling back to catalog", func(t *testing.T) {
		// Cold-start DB failure installs an unpopulated error cache (populated=false) for 5s.
		csColdErr := &ChannelService{}
		csColdErr.storeErrorCache()
		resolverErr := &BatchImageModelPricingResolver{
			Resolver: NewModelPricingResolver(csColdErr, billingSvc),
		}
		_, err := resolverErr.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-3-pro-image-preview",
			GroupID: &groupID,
			Group:   &Group{ID: groupID, Platform: PlatformGemini},
		})
		require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)

		// Successfully loaded empty cache (populated=true, group genuinely has no channel) resolves catalog price.
		csEmptyOK := newBatchImagePricingTestChannelService(nil, nil)
		resolverOK := &BatchImageModelPricingResolver{
			Resolver: NewModelPricingResolver(csEmptyOK, billingSvc),
		}
		unit, err := resolverOK.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-3-pro-image-preview",
			GroupID: &groupID,
			Group:   &Group{ID: groupID, Platform: PlatformGemini},
		})
		require.NoError(t, err)
		require.InDelta(t, 0.134, unit, 1e-12)

		// Stale populated snapshot retained by storeErrorCache after a later DB outage continues serving channel price.
		csStale := newBatchImagePricingTestChannelService([]Channel{{
			ID:       9,
			Status:   StatusActive,
			GroupIDs: []int64{groupID},
			ModelPricing: []ChannelModelPricing{{
				Platform:        PlatformGemini,
				Models:          []string{"gemini-3-pro-image-preview"},
				BillingMode:     BillingModeImage,
				PerRequestPrice: batchImageTestFloatPtr(0.21),
			}},
		}}, map[int64]string{groupID: PlatformGemini})
		csStale.storeErrorCache()
		resolverStale := &BatchImageModelPricingResolver{
			Resolver: NewModelPricingResolver(csStale, billingSvc),
		}
		unit, err = resolverStale.BatchImageUnitPrice(ctx, &BatchImageJob{
			Model:   "gemini-3-pro-image-preview",
			GroupID: &groupID,
			Group:   &Group{ID: groupID, Platform: PlatformGemini},
		})
		require.NoError(t, err)
		require.InDelta(t, 0.21, unit, 1e-12)
	})
}

func TestBatchImagePublicService_EnforcesAllowlistSubsiteRestrictionsAndUnifiedPricing(t *testing.T) {
	ctx := context.Background()
	_, billingSvc := newBatchImagePricingTestCatalog(t)
	groupID := int64(7)

	t.Run("submit rejects invalid model path and canonicalizes models/ prefix", func(t *testing.T) {
		svc, repo, _, _, _ := newTestBatchImagePublicService(true)
		svc.Pricing = &BatchImageModelPricingResolver{Resolver: NewModelPricingResolver(nil, billingSvc)}
		svc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               1.0,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
			},
		}}

		badReq := validBatchImageSubmitRequest()
		badReq.Model = "../models/gemini-2.5-flash-image"
		_, err := svc.Submit(ctx, BatchImageOwner{UserID: 11, APIKeyID: 22, GroupID: &groupID}, badReq, "")
		require.ErrorIs(t, err, ErrBatchImageInvalidModel)

		okReq := validBatchImageSubmitRequest()
		okReq.Model = "models/gemini-3-pro-image-preview"
		got, err := svc.Submit(ctx, BatchImageOwner{UserID: 11, APIKeyID: 22, GroupID: &groupID}, okReq, "")
		require.NoError(t, err)
		require.Equal(t, "gemini-3-pro-image-preview", got.Model)
		job := repo.jobs[got.ID]
		require.InDelta(t, 0.134, job.BaseUnitPrice, 1e-12)
		require.InDelta(t, 0.067, job.BillableUnitPrice, 1e-12)
		require.InDelta(t, 0.134, got.EstimatedCost, 1e-12)
	})

	t.Run("submit and list models enforce group allowlist and subsite disabled models", func(t *testing.T) {
		svc, _, _, _, _ := newTestBatchImagePublicService(true)
		svc.Pricing = &BatchImageModelPricingResolver{Resolver: NewModelPricingResolver(nil, billingSvc)}
		accountRepo := mustType[*publicBatchImageAccountRepo](t, svc.AccountRepo)
		accountRepo.accounts = []Account{testBatchImageMappedAccount(303, AccountTypeAPIKey, map[string]any{
			"gemini-2.5-flash-image":     "gemini-2.5-flash-image",
			"gemini-3-pro-image-preview": "gemini-3-pro-image-preview",
			"gemini-3.1-flash-image":     "gemini-3.1-flash-image",
		})}
		svc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               1.0,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
				ModelAllowlist: GroupModelAllowlist{
					Enabled: true,
					Models:  []string{"gemini-2.5-flash-image", "gemini-3-pro-image-preview"},
				},
			},
		}}

		owner := BatchImageOwner{
			UserID:   11,
			APIKeyID: 22,
			GroupID:  &groupID,
			APIKey: &APIKey{
				ID:      22,
				GroupID: &groupID,
				Group: &Group{
					ID:                    groupID,
					SubsiteDisabledModels: []string{"gemini-3-pro-image-preview"},
				},
			},
		}

		// Model outside allowlist rejected with 404 MODEL_NOT_ALLOWED.
		reqBlockedByAllowlist := validBatchImageSubmitRequest()
		reqBlockedByAllowlist.Model = "gemini-3.1-flash-image"
		_, err := svc.Submit(ctx, owner, reqBlockedByAllowlist, "")
		var appErr *infraerrors.ApplicationError
		require.ErrorAs(t, err, &appErr)
		require.Equal(t, int32(404), appErr.Code)
		require.Equal(t, "MODEL_NOT_ALLOWED", appErr.Reason)

		// Model disabled by subsite blacklist rejected with 404 MODEL_NOT_ALLOWED.
		reqBlockedBySubsite := validBatchImageSubmitRequest()
		reqBlockedBySubsite.Model = "gemini-3-pro-image-preview"
		_, err = svc.Submit(ctx, owner, reqBlockedBySubsite, "")
		require.ErrorAs(t, err, &appErr)
		require.Equal(t, int32(404), appErr.Code)
		require.Equal(t, "MODEL_NOT_ALLOWED", appErr.Reason)

		// ListModels only exposes gemini-2.5-flash-image.
		listed, err := svc.ListModels(ctx, owner)
		require.NoError(t, err)
		require.NotEmpty(t, listed.Data)
		for _, item := range listed.Data {
			require.Equal(t, "gemini-2.5-flash-image", item.ID)
		}
	})

	t.Run("preserves independent image rate and freezes subsite spread eligibility", func(t *testing.T) {
		svc, repo, _, _, _ := newTestBatchImagePublicService(true)
		svc.Pricing = &BatchImageModelPricingResolver{Resolver: NewModelPricingResolver(nil, billingSvc)}
		svc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               3.0,
				ImageRateIndependent:         true,
				ImageRateMultiplier:          1.2,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
			},
		}}
		userRate := 4.5
		svc.UserGroupRateRepo = &publicBatchImageUserGroupRateRepo{rates: map[int64]*float64{groupID: &userRate}}

		req := validBatchImageSubmitRequest()
		req.Model = "gemini-2.5-flash-image"
		got, err := svc.Submit(ctx, BatchImageOwner{UserID: 11, APIKeyID: 22, GroupID: &groupID}, req, "")
		require.NoError(t, err)
		job := repo.jobs[got.ID]
		require.InDelta(t, 0.039, job.BaseUnitPrice, 1e-12)
		require.InDelta(t, 1.2, job.GroupRateMultiplier, 1e-12)
		require.NotNil(t, job.SubsiteSpreadEligible)
		require.False(t, *job.SubsiteSpreadEligible)
		require.InDelta(t, 0.039*1.2*0.5, job.BillableUnitPrice, 1e-12)
	})

	t.Run("preserves idempotent retries for legacy prefixed models while storing canonical hash for new jobs", func(t *testing.T) {
		svc, repo, _, _, _ := newTestBatchImagePublicService(true)
		svc.Pricing = &BatchImageModelPricingResolver{Resolver: NewModelPricingResolver(nil, billingSvc)}
		svc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               1.0,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
			},
		}}
		owner := BatchImageOwner{UserID: 11, APIKeyID: 22, GroupID: &groupID}

		// Simulate a pre-upgrade job persisted with raw prefixed model hash.
		retryReq := validBatchImageSubmitRequest()
		retryReq.Model = "publishers/google/models/gemini-2.5-flash-image"
		retryReq.TaskName = "legacy-idempotency"
		normalized, err := svc.validateSubmitRequest(retryReq)
		require.NoError(t, err)
		legacyReq := normalized
		legacyReq.Model = retryReq.Model
		legacyHash := HashBatchImageSubmitRequest(legacyReq)

		apiKeyID := owner.APIKeyID
		repo.jobs["imgbatch_legacy_idem"] = &BatchImageJob{
			BatchID:        "imgbatch_legacy_idem",
			UserID:         owner.UserID,
			APIKeyID:       &apiKeyID,
			Provider:       BatchImageProviderVertex,
			Model:          retryReq.Model,
			TaskName:       retryReq.TaskName,
			Status:         BatchImageJobStatusRunning,
			IdempotencyKey: batchImageStringPtr("idem-legacy-1"),
			RequestHash:    batchImageStringPtr(legacyHash),
		}

		// Identical retry with prefixed model returns the existing batch instead of ErrBatchImageIdempotencyConflict.
		got, err := svc.Submit(ctx, owner, retryReq, "idem-legacy-1")
		require.NoError(t, err)
		require.Equal(t, "imgbatch_legacy_idem", got.ID)

		// Mutated payload with same idempotency key still conflicts.
		mutatedReq := retryReq
		mutatedReq.Items = append([]BatchImageSubmitItem(nil), retryReq.Items...)
		mutatedReq.Items[0].Prompt = "other"
		_, err = svc.Submit(ctx, owner, mutatedReq, "idem-legacy-1")
		require.ErrorIs(t, err, ErrBatchImageIdempotencyConflict)

		// Fresh submission with prefixed model persists canonical bare-model hash.
		fresh, err := svc.Submit(ctx, owner, retryReq, "idem-fresh-1")
		require.NoError(t, err)
		require.Equal(t, "gemini-2.5-flash-image", fresh.Model)
		require.Equal(t, HashBatchImageSubmitRequest(normalized), batchImageDerefString(repo.jobs[fresh.ID].RequestHash))
	})

	t.Run("matches prefixed vertex account mapping keys in Submit and ListModels while keeping bare canonical model", func(t *testing.T) {
		svc, _, _, _, vertex := newTestBatchImagePublicService(true)
		svc.Pricing = &BatchImageModelPricingResolver{Resolver: NewModelPricingResolver(nil, billingSvc)}
		accountRepo := mustType[*publicBatchImageAccountRepo](t, svc.AccountRepo)
		accountRepo.accounts = []Account{testBatchImageMappedAccount(404, AccountTypeServiceAccount, map[string]any{
			"publishers/google/models/gemini-2.5-flash-image": "publishers/google/models/gemini-2.5-flash-image",
			"models/gemini-3-pro-image-preview":               "models/gemini-3-pro-image-preview",
			"publishers/google/models/gemini-3.1-*":           "publishers/google/models/gemini-3.1-flash-image",
		})}
		svc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               1.0,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
			},
		}}
		owner := BatchImageOwner{UserID: 11, APIKeyID: 22, GroupID: &groupID}

		listed, err := svc.ListModels(ctx, owner)
		require.NoError(t, err)
		ids := make([]string, 0, len(listed.Data))
		for _, item := range listed.Data {
			ids = append(ids, item.ID)
		}
		require.Contains(t, ids, "gemini-2.5-flash-image")
		require.Contains(t, ids, "gemini-3-pro-image-preview")
		require.Contains(t, ids, "gemini-3.1-flash-image")

		req := validBatchImageSubmitRequest()
		req.Provider = BatchImageProviderVertex
		req.Model = "publishers/google/models/gemini-2.5-flash-image"
		got, err := svc.Submit(ctx, owner, req, "")
		require.NoError(t, err)
		require.Equal(t, "gemini-2.5-flash-image", got.Model)
		require.Len(t, vertex.submits, 1)
		require.Equal(t, "gemini-2.5-flash-image", vertex.submits[0].Model)
	})
}

func TestBatchImageSettlement_RecordUsageLogAccountingAndSubsiteFields(t *testing.T) {
	ctx := context.Background()
	repo := newFakeBatchImageRepository()
	groupID := int64(7)
	subsiteID := int64(99)
	teamID := int64(55)
	fundingMode := SubsiteFundingModeBalanceOnly
	job := testSettlingBatchImageJob("imgbatch_acct")
	job.Provider = BatchImageProviderGeminiAPI
	job.Model = "gemini-3-pro-image-preview"
	job.GroupID = &groupID
	job.SubsiteID = &subsiteID
	job.TeamID = &teamID
	job.SubsiteFundingMode = &fundingMode
	job.SuccessCount = 2
	job.FailCount = 1
	job.ItemCount = 3
	job.PricingSnapshotVersion = 1
	job.BaseUnitPrice = 0.134
	job.GroupRateMultiplier = 1.5
	job.AccountRateMultiplier = 0.8
	job.BatchDiscountMultiplier = 0.5
	job.HoldMultiplier = 0.6
	job.BillableUnitPrice = 0.134 * 1.5 * 0.8 * 0.5
	job.HoldUnitPrice = 0.134 * 1.5 * 0.8 * 0.6
	hold := job.HoldUnitPrice * 3
	job.HoldAmount = &hold
	job.EstimatedCost = job.BillableUnitPrice * 3
	repo.jobs[job.BatchID] = job

	billing := &fakeBatchImageBillingRepo{}
	usageLogs := &openAIRecordUsageLogRepoStub{}
	svc := &BatchImageSettlementService{
		Repo:         repo,
		BillingRepo:  billing,
		UsageLogRepo: usageLogs,
		Pricing:      &fakeBatchImagePricingResolver{unitPrice: 0.99},
	}

	res, err := svc.Settle(ctx, job.BatchID)
	require.NoError(t, err)
	wantActual := 2 * job.BillableUnitPrice
	wantTotal := 2 * job.BaseUnitPrice
	wantAccountStats := wantTotal * job.BatchDiscountMultiplier
	require.InDelta(t, wantActual, res.ActualCost, 1e-12)
	require.NotNil(t, usageLogs.lastLog)
	log := usageLogs.lastLog
	require.Equal(t, "gemini:batchGenerateContent", batchImageDerefString(log.UpstreamEndpoint))
	require.InDelta(t, wantTotal, log.TotalCost, 1e-12)
	require.InDelta(t, wantTotal, log.ImageOutputCost, 1e-12)
	require.InDelta(t, wantActual, log.ActualCost, 1e-12)
	require.NotNil(t, log.AccountStatsCost)
	require.InDelta(t, wantAccountStats, *log.AccountStatsCost, 1e-12)
	require.InDelta(t, 1.5*0.8*0.5, log.RateMultiplier, 1e-12)
	require.NotNil(t, log.AccountRateMultiplier)
	require.InDelta(t, 0.8, *log.AccountRateMultiplier, 1e-12)
	require.Equal(t, &groupID, log.GroupID)
	require.Equal(t, &subsiteID, log.SubsiteID)
	require.Equal(t, &teamID, log.TeamID)
	require.Equal(t, SubsiteFundingModeBalanceOnly, batchImageDerefString(log.SubsiteFundingMode))
}
