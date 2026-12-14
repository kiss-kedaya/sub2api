//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type integrityGroupRepoStub struct {
	GroupRepository
	groups []Group
}

func (s *integrityGroupRepoStub) ListActive(context.Context) ([]Group, error) {
	return s.groups, nil
}
func (s *integrityGroupRepoStub) GetByID(_ context.Context, id int64) (*Group, error) {
	for i := range s.groups {
		if s.groups[i].ID == id {
			cp := s.groups[i]
			return &cp, nil
		}
	}
	return nil, ErrGroupNotFound
}

type integrityAccountRepoStub struct {
	AccountRepository
	accounts             []Account
	listSchedulableCalls int
	listProjectedCalls   int
}

func (s *integrityAccountRepoStub) ListSchedulable(context.Context) ([]Account, error) {
	s.listSchedulableCalls++
	return s.accounts, nil
}
func (s *integrityAccountRepoStub) ListModelAvailabilityCandidates(_ context.Context, groupID *int64, platforms []string, _ bool) ([]Account, error) {
	s.listProjectedCalls++
	var out []Account
	for _, a := range s.accounts {
		if groupID != nil {
			matchedGroup := false
			for _, gid := range a.GroupIDs {
				if gid == *groupID {
					matchedGroup = true
					break
				}
			}
			if !matchedGroup {
				continue
			}
		}
		matchedPlat := len(platforms) == 0
		for _, p := range platforms {
			if a.Platform == p {
				matchedPlat = true
				break
			}
		}
		if !matchedPlat {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}
func (s *integrityAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			cp := s.accounts[i]
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func TestPricingIntegrityService_DetectsProdAnomaliesAndRedactsCredentials(t *testing.T) {
	ctx := context.Background()
	groups := []Group{
		{
			ID:             32,
			Name:           "openai-relay",
			Platform:       PlatformOpenAI,
			Status:         StatusActive,
			RateMultiplier: 1.0,
			ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"unpriced-allowlist-model"}},
		},
		{
			ID:             36,
			Name:           "deepseek-relay",
			Platform:       PlatformDeepseek,
			Status:         StatusActive,
			RateMultiplier: 1.0,
		},
	}
	channels := []Channel{
		{
			ID:                 32,
			Name:               "ch-32-dangling",
			Status:             StatusActive,
			BillingModelSource: BillingModelSourceChannelMapped,
			GroupIDs:           []int64{32},
			ModelMapping: map[string]map[string]string{
				PlatformOpenAI: {"model-1": ""}, // matches prod ch#32 dangling empty mapping
			},
			ModelPricing: []ChannelModelPricing{
				{
					Platform:    PlatformOpenAI,
					Models:      []string{"explicit-free-card"},
					BillingMode: BillingModeToken,
					InputPrice:  floatPtrUnit(0),
					OutputPrice: floatPtrUnit(0),
				},
				{
					Platform:    PlatformOpenAI,
					Models:      []string{"broken-per-req-card"},
					BillingMode: BillingModePerRequest,
				},
			},
		},
		{
			ID:                 36,
			Name:               "ch-36-empty-card",
			Status:             StatusActive,
			BillingModelSource: BillingModelSourceChannelMapped,
			GroupIDs:           []int64{36},
			ModelPricing: []ChannelModelPricing{
				{
					ID:          1038,
					Platform:    PlatformDeepseek,
					Models:      []string{"deepseek-v4"}, // matches prod ch#36 #1038 empty card
					BillingMode: BillingModeToken,
				},
			},
		},
	}
	secretMarker := "TOP_SECRET_CREDENTIAL_DO_NOT_LEAK_99999"
	accounts := []Account{
		{
			ID:          701,
			Name:        "acct-openai-1",
			Platform:    PlatformOpenAI,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{32},
			Credentials: map[string]any{
				"api_key": secretMarker,
				"model_mapping": map[string]any{
					"alias-a": "gpt-5.4",
					"alias-b": "unpriced-acct-target",
				},
			},
		},
	}

	billingSvc := NewBillingService(&config.Config{}, nil)
	chSvc := newTestChannelServiceFromChannels(channels, map[int64]string{32: PlatformOpenAI, 36: PlatformDeepseek})
	resolver := NewModelPricingResolver(chSvc, billingSvc)
	settingSvc := NewSettingService(&pricingGuardSettingRepoStub{}, &config.Config{})
	settingSvc.publishBillingPricingGuardSettings(BillingPricingGuardSettings{
		Mode:           BillingPricingGuardModeReject,
		FallbackPolicy: BillingFallbackPolicyDefault,
	})
	acctStub := &integrityAccountRepoStub{accounts: accounts}
	integritySvc := NewPricingIntegrityService(
		chSvc,
		&integrityGroupRepoStub{groups: groups},
		acctStub,
		billingSvc,
		resolver,
		settingSvc,
	)

	report, err := integritySvc.AuditPricingIntegrity(ctx, PricingIntegrityFilter{})
	require.NoError(t, err)
	require.NotNil(t, report)
	require.Equal(t, 0, acctStub.listSchedulableCalls, "M5: must never call full ListSchedulable (avoids decrypting all credentials)")
	require.Greater(t, acctStub.listProjectedCalls, 0, "M5: must use projected ListModelAvailabilityCandidates")

	// M5: Second call with same filter hits short singleflight cache without extra repo calls.
	callsBefore := acctStub.listProjectedCalls
	reportCached, err := integritySvc.AuditPricingIntegrity(ctx, PricingIntegrityFilter{})
	require.NoError(t, err)
	require.Equal(t, callsBefore, acctStub.listProjectedCalls, "M5: second call within TTL must hit cache")
	require.Equal(t, report.Summary, reportCached.Summary)

	// M5: Limit bounds returned Items while preserving TotalItems & Truncated.
	reportBounded, err := integritySvc.AuditPricingIntegrity(ctx, PricingIntegrityFilter{Limit: 2})
	require.NoError(t, err)
	require.Len(t, reportBounded.Items, 2)
	require.True(t, reportBounded.Truncated)
	require.Greater(t, reportBounded.TotalItems, 2)
	require.Equal(t, reportBounded.TotalItems, reportBounded.Summary.Total)

	// Verify anomalies are surfaced cleanly.
	var foundDangling, foundEmptyCard, foundPerReqMismatch, foundExplicitFree, foundMissing bool
	for _, it := range report.Items {
		switch {
		case it.Scope == "channel_mapping" && it.ChannelID == 32 && it.Model == "model-1" && it.Status == PricingIntegrityStatusConfigWarning:
			foundDangling = true
		case it.Scope == "channel_pricing" && it.ChannelID == 36 && it.Model == "deepseek-v4" && (it.Status == PricingIntegrityStatusConfigWarning || it.Status == PricingStatusModeMismatch):
			foundEmptyCard = true
		case it.Scope == "channel_pricing" && it.Model == "broken-per-req-card" && it.Status == PricingStatusModeMismatch:
			foundPerReqMismatch = true
		case it.Scope == "channel_pricing" && it.Model == "explicit-free-card" && it.Status == PricingStatusExplicitFree:
			foundExplicitFree = true
		case it.Scope == "account_mapping" && it.MappedModel == "unpriced-acct-target" && it.Status == PricingStatusMissingPrice:
			foundMissing = true
		}
	}
	require.True(t, foundDangling, "must detect prod ch#32 dangling empty mapping")
	require.True(t, foundEmptyCard, "must detect prod ch#36 #1038 empty token card")
	require.True(t, foundPerReqMismatch, "must detect per_request card without price/tiers")
	require.True(t, foundExplicitFree, "must classify explicit $0 card as explicit_free")
	require.True(t, foundMissing, "must detect unpriced account mapping target")

	// Security: credentials must NEVER appear in serialized report or preview!
	reportJSON, err := json.Marshal(report)
	require.NoError(t, err)
	require.NotContains(t, string(reportJSON), secretMarker)

	acctID := int64(701)
	preview, err := integritySvc.PreviewBillingResolution(ctx, BillingPreviewInput{
		GroupID:        32,
		AccountID:      &acctID,
		RequestedModel: "alias-a",
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-5.4", preview.AccountMappedModel)
	require.Equal(t, "gpt-5.4", preview.UpstreamModel)
	require.NotEmpty(t, preview.Trace)
	previewJSON, err := json.Marshal(preview)
	require.NoError(t, err)
	require.NotContains(t, string(previewJSON), secretMarker)

	// Minor 4: Simulated account_mapped_model WITHOUT account_id must align guard_action with pricing_status.
	simPreview, err := integritySvc.PreviewBillingResolution(ctx, BillingPreviewInput{
		GroupID:            32,
		RequestedModel:     "unpriced-alias-sim",
		AccountMappedModel: "gpt-5.4",
	})
	require.NoError(t, err)
	require.Equal(t, PricingStatusOK, simPreview.PricingStatus)
	require.Equal(t, "allow", simPreview.GuardAction, "Minor 4: guard_action must honor simulated account_mapped_model without account_id")
}
