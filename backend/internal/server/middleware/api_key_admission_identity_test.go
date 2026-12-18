package middleware

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyQueueIdentityReentersGroupClientGateAfterPolicyChange(t *testing.T) {
	for _, initiallyRestricted := range []bool{false, true} {
		groupID := int64(11)
		key := &service.APIKey{ID: 8, UserID: 12, GroupID: &groupID, Group: &service.Group{
			ID: groupID, Platform: service.PlatformAnthropic, ClaudeCodeOnly: initiallyRestricted,
		}}
		initial := captureAPIKeyQueueIdentity(key)
		require.False(t, apiKeyQueueCoreIdentityChanged(initial, key))
		key.Group.ClaudeCodeOnly = !initiallyRestricted
		require.True(t, apiKeyQueueCoreIdentityChanged(initial, key))
	}
}

func TestAPIKeyAuthRevalidator_SkipBillingAllowsExhaustedOrZeroBalanceTeam(t *testing.T) {
	teamID := int64(55)
	groupID := int64(12)
	now := time.Now()
	makeTeamKey := func(balance, budgetLimit, budgetUsed, memberQuota, memberUsed float64) *service.APIKey {
		limit := budgetLimit
		windowStart := now
		return &service.APIKey{
			ID:      9,
			UserID:  101,
			TeamID:  &teamID,
			GroupID: &groupID,
			Status:  service.StatusActive,
			User:    &service.User{ID: 101, Status: service.StatusActive},
			Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
			Team: &service.APIKeyTeamContext{
				ID:               teamID,
				Status:           service.TeamStatusActive,
				Balance:          balance,
				DailyLimitUSD:    &limit,
				DailyUsageUSD:    budgetUsed,
				DailyWindowStart: &windowStart,
			},
			TeamMember: &service.APIKeyTeamMemberContext{
				ID:         1,
				Status:     service.TeamMemberStatusActive,
				QuotaLimit: memberQuota,
				QuotaUsed:  memberUsed,
			},
		}
	}

	t.Run("zero team balance rejected when skipBilling=false and allowed when skipBilling=true", func(t *testing.T) {
		k := makeTeamKey(0, 100, 10, 0, 0)
		lookup := func(context.Context, string) (*service.APIKey, error) { return k, nil }

		revalBilled := newAPIKeyAuthRevalidatorWithOptions(lookup, nil, "cred", "127.0.0.1", k, false)
		_, err := revalBilled(context.Background())
		require.Error(t, err)
		require.Contains(t, err.Error(), "Insufficient team balance")

		revalSkip := newAPIKeyAuthRevalidatorWithOptions(lookup, nil, "cred", "127.0.0.1", k, true)
		_, err = revalSkip(context.Background())
		require.NoError(t, err)
	})

	t.Run("exhausted team budget rejected when skipBilling=false and allowed when skipBilling=true", func(t *testing.T) {
		k := makeTeamKey(50, 100, 100, 0, 0)
		lookup := func(context.Context, string) (*service.APIKey, error) { return k, nil }

		revalBilled := newAPIKeyAuthRevalidatorWithOptions(lookup, nil, "cred", "127.0.0.1", k, false)
		_, err := revalBilled(context.Background())
		require.Error(t, err)
		require.Contains(t, err.Error(), "Team budget limit exceeded")

		revalSkip := newAPIKeyAuthRevalidatorWithOptions(lookup, nil, "cred", "127.0.0.1", k, true)
		_, err = revalSkip(context.Background())
		require.NoError(t, err)
	})

	t.Run("exhausted team member quota remains rejected even when skipBilling=true", func(t *testing.T) {
		k := makeTeamKey(50, 100, 10, 20, 20)
		lookup := func(context.Context, string) (*service.APIKey, error) { return k, nil }

		revalSkip := newAPIKeyAuthRevalidatorWithOptions(lookup, nil, "cred", "127.0.0.1", k, true)
		_, err := revalSkip(context.Background())
		require.Error(t, err)
		require.Contains(t, err.Error(), "Team member quota exhausted")
	})
}
