//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/stretchr/testify/require"
)

func TestUpstreamBillingProfile_ValidateExtra(t *testing.T) {
	t.Run("valid_values_normalized", func(t *testing.T) {
		extra := map[string]any{
			AccountExtraZeroOutputClientCancelPolicy: "  WAIVE_ALWAYS ",
			AccountExtraRelayKeepaliveEvents:         []any{" Response.Relay_Ready ", "codex.client.keepalive", "response.relay_ready", "  "},
			AccountExtraUpstreamVendorFingerprint:    "  New-API ",
		}
		require.NoError(t, ValidateZeroOutputBillingProfileExtra(extra))
		require.Equal(t, "waive_always", extra[AccountExtraZeroOutputClientCancelPolicy])
		require.Equal(t, []string{"response.relay_ready", "codex.client.keepalive"}, extra[AccountExtraRelayKeepaliveEvents])
		require.Equal(t, "new-api", extra[AccountExtraUpstreamVendorFingerprint])
	})

	t.Run("default_and_empty_values_cleaned", func(t *testing.T) {
		extra := map[string]any{
			AccountExtraZeroOutputClientCancelPolicy: "default",
			AccountExtraRelayKeepaliveEvents:         []string{" ", ""},
			AccountExtraUpstreamVendorFingerprint:    "   ",
		}
		require.NoError(t, ValidateZeroOutputBillingProfileExtra(extra))
		_, hasPolicy := extra[AccountExtraZeroOutputClientCancelPolicy]
		_, hasEvents := extra[AccountExtraRelayKeepaliveEvents]
		_, hasFP := extra[AccountExtraUpstreamVendorFingerprint]
		require.False(t, hasPolicy)
		require.False(t, hasEvents)
		require.False(t, hasFP)
	})

	t.Run("rejects_invalid_policy", func(t *testing.T) {
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraZeroOutputClientCancelPolicy: "free_forever",
		}))
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraZeroOutputClientCancelPolicy: 123,
		}))
	})

	t.Run("rejects_invalid_keepalive_events", func(t *testing.T) {
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraRelayKeepaliveEvents: "not-a-slice",
		}))
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraRelayKeepaliveEvents: []string{"bad\nevent"},
		}))
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraRelayKeepaliveEvents: []string{strings.Repeat("x", 65)},
		}))
		tooMany := make([]string, 21)
		for i := range tooMany {
			tooMany[i] = "ev-" + string(rune('a'+i))
		}
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraRelayKeepaliveEvents: tooMany,
		}))
	})

	t.Run("rejects_invalid_vendor_fingerprint", func(t *testing.T) {
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraUpstreamVendorFingerprint: "bad/vendor",
		}))
		require.Error(t, ValidateZeroOutputBillingProfileExtra(map[string]any{
			AccountExtraUpstreamVendorFingerprint: strings.Repeat("a", 33),
		}))
	})
}

func TestUpstreamBillingProfile_PolicyResolutionAndRecommendations(t *testing.T) {
	acctInherit := &Account{ID: 10, Extra: map[string]any{}}
	acctWaive := &Account{ID: 11, Extra: map[string]any{AccountExtraZeroOutputClientCancelPolicy: "waive_always"}}
	acctBillAlways := &Account{ID: 12, Extra: map[string]any{AccountExtraZeroOutputClientCancelPolicy: "bill_always"}}

	require.Equal(t, ZeroOutputPolicyBillAfterAccepted, ResolveEffectiveZeroOutputCancelPolicy(acctInherit, ZeroOutputPolicyDefault))
	require.Equal(t, ZeroOutputPolicyWaiveAlways, ResolveEffectiveZeroOutputCancelPolicy(acctInherit, ZeroOutputPolicyWaiveAlways))
	require.Equal(t, ZeroOutputPolicyWaiveAlways, ResolveEffectiveZeroOutputCancelPolicy(acctWaive, ZeroOutputPolicyBillAlways))
	require.Equal(t, ZeroOutputPolicyBillAlways, ResolveEffectiveZeroOutputCancelPolicy(acctBillAlways, ZeroOutputPolicyWaiveAlways))

	profileNewAPI := BuildAccountZeroOutputProfile(acctInherit, ZeroOutputPolicyBillAfterAccepted, &AccountZeroOutputProfileAggregate{
		DetectedVendorFingerprint: zerooutputdiag.VendorFingerprintNewAPI,
		Buckets: []AccountZeroOutputProfileBucket{{
			Progress:                 zerooutputdiag.UpstreamProgressAccepted,
			Phase:                    ZeroOutputPhasePostHeaderClientCancel,
			Count:                    15,
			TotalPreWaiveCost:        0.42,
			SampleUpstreamRequestIDs: []string{"one-1", "one-2"},
		}},
	})
	require.Equal(t, int64(10), profileNewAPI.AccountID)
	require.Equal(t, "bill_after_accepted", profileNewAPI.EffectivePolicy)
	require.Equal(t, "", profileNewAPI.ConfiguredPolicy)
	require.Equal(t, "bill_after_accepted", profileNewAPI.DefaultPolicy)
	require.Equal(t, zerooutputdiag.VendorFingerprintNewAPI, profileNewAPI.VendorFingerprint)
	require.Equal(t, "waive_always", profileNewAPI.Recommendation)
	require.NotEmpty(t, profileNewAPI.RecommendationReason)
	require.Len(t, profileNewAPI.Buckets, 1)
	require.Equal(t, []string{"one-1", "one-2"}, profileNewAPI.Buckets[0].SampleUpstreamRequestIDs)

	profileEmpty := BuildAccountZeroOutputProfile(acctInherit, ZeroOutputPolicyBillAfterAccepted, nil)
	require.Equal(t, "bill_after_accepted", profileEmpty.Recommendation)
	require.NotNil(t, profileEmpty.Buckets)
	require.NotNil(t, profileEmpty.RelayKeepaliveEvents)
}

func TestUpstreamBillingProfile_SettingServiceDefaultsAndCache(t *testing.T) {
	var nilSvc *SettingService
	got := nilSvc.GetZeroOutputBillingSettings(context.Background())
	require.Equal(t, ZeroOutputPolicyBillAfterAccepted, got.DefaultPolicy)
	require.True(t, got.CancelGuardEnabled)
	require.Equal(t, 100, got.CancelGuardHourlyLimit)
	require.InDelta(t, 0.60, got.CancelGuardRatio, 1e-9)

	parsed := parseZeroOutputBillingSettings(map[string]string{
		SettingKeyZeroOutputClientCancelDefaultPolicy:  "bill_always",
		SettingKeyZeroOutputCancelGuardEnabled:         "false",
		SettingKeyZeroOutputCancelGuardHourlyThreshold: "250",
		SettingKeyZeroOutputCancelGuardRatioThreshold:  "0.75",
	})
	require.Equal(t, ZeroOutputPolicyBillAlways, parsed.DefaultPolicy)
	require.False(t, parsed.CancelGuardEnabled)
	require.Equal(t, 250, parsed.CancelGuardHourlyLimit)
	require.InDelta(t, 0.75, parsed.CancelGuardRatio, 1e-9)
}
