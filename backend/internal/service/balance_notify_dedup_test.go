//go:build unit

package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBalanceNotifyDeductionKey(t *testing.T) {
	require.Equal(t, "42:req-1", balanceNotifyDeductionKey(42, "req-1"))
	require.Equal(t, "42:req-1", balanceNotifyDeductionKey(42, "  req-1  "))
	require.Empty(t, balanceNotifyDeductionKey(42, "   "))
}

func TestBalanceLowEmailsDoNotPersistSettingsDeliveryReceipts(t *testing.T) {
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpServer := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpServer.settings()))
	require.NoError(t, repo.Set(ctx, SettingKeyBalanceLowNotifyEnabled, "true"))
	require.NoError(t, repo.Set(ctx, SettingKeyBalanceLowNotifyThreshold, "10"))
	require.NoError(t, repo.Set(ctx, SettingKeyBalanceLowNotifyRechargeURL, "https://kedaya.ai/purchase"))

	emailSvc := NewEmailService(repo, nil)
	notifSvc := NewNotificationEmailService(repo, emailSvc)
	balSvc := NewBalanceNotifyService(emailSvc, repo, nil)
	balSvc.SetNotificationEmailService(notifSvc)

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	balSvc.clock = func() time.Time { return now }

	user := &User{
		ID:                   7,
		Username:             "alice",
		Email:                "alice@example.com",
		Status:               StatusActive,
		BalanceNotifyEnabled: true,
	}

	balSvc.CheckBalanceAfterDeductionWithKey(ctx, user, 12, 4, "42:req-1")
	require.Eventually(t, func() bool { return smtpServer.messageCount() == 1 }, 3*time.Second, 10*time.Millisecond)

	now = now.Add(balanceLowRepeatEmailInterval)
	balSvc.CheckBalanceAfterDeductionWithKey(ctx, user, 8, 2, "42:req-2")
	require.Eventually(t, func() bool { return smtpServer.messageCount() == 2 }, 3*time.Second, 10*time.Millisecond)

	repo.mu.RLock()
	defer repo.mu.RUnlock()
	for k := range repo.values {
		require.False(t, strings.HasPrefix(k, notificationEmailDeliveryKeyPrefix),
			"15-minute balance-low reminders must not bloat settings with delivery receipt key %q", k)
	}
}

type balanceNotifyDeductionKeyRepoStub struct {
	UsageBillingRepository
}

func (balanceNotifyDeductionKeyRepoStub) Apply(_ context.Context, _ *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	return &UsageBillingApplyResult{Applied: false}, nil
}

func TestApplyUsageBillingSetsBalanceNotifyDeductionKey(t *testing.T) {
	p := &postUsageBillingParams{
		Cost:    &CostBreakdown{ActualCost: 3.25, TotalCost: 3.25},
		User:    &User{ID: 7},
		APIKey:  &APIKey{ID: 13, Quota: 100},
		Account: &Account{ID: 9, Type: AccountTypeAPIKey},
	}

	_, err := applyUsageBilling(context.Background(), "req-42", nil, p, &billingDeps{deferredService: &DeferredService{}}, balanceNotifyDeductionKeyRepoStub{})
	require.NoError(t, err)
	require.Equal(t, "13:req-42", p.DeductionKey)
}
