//go:build unit

package service

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type memoryBurnRateCache struct {
	mu      sync.Mutex
	buckets map[int64]map[int64]int64
	lastAt  map[int64]time.Time
	states  map[int64]RunwayTierState
}

func newMemoryBurnRateCache() *memoryBurnRateCache {
	return &memoryBurnRateCache{
		buckets: make(map[int64]map[int64]int64),
		lastAt:  make(map[int64]time.Time),
		states:  make(map[int64]RunwayTierState),
	}
}

func (m *memoryBurnRateCache) RecordSpends(_ context.Context, deltas map[int64]int64, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	minute := now.Unix() / 60
	for uid, micro := range deltas {
		if micro <= 0 {
			continue
		}
		if m.buckets[uid] == nil {
			m.buckets[uid] = make(map[int64]int64)
		}
		m.buckets[uid][minute] += micro
		if now.After(m.lastAt[uid]) {
			m.lastAt[uid] = now
		}
	}
	return nil
}

func (m *memoryBurnRateCache) GetSpendBuckets(_ context.Context, userID int64) (map[int64]int64, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.buckets[userID]
	out := make(map[int64]int64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out, m.lastAt[userID], nil
}

func (m *memoryBurnRateCache) GetRunwayState(_ context.Context, userID int64) (RunwayTierState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneRunwayTierState(m.states[userID]), nil
}

func (m *memoryBurnRateCache) CompareAndSetRunwayState(_ context.Context, userID int64, expectedLastTier int, state RunwayTierState, claimTighter bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[userID].LastTier
	if claimTighter {
		if cur > 0 && state.LastTier >= cur {
			return false, nil
		}
	} else if expectedLastTier >= 0 && cur != expectedLastTier {
		return false, nil
	}
	m.states[userID] = cloneRunwayTierState(state)
	return true, nil
}

type leveledPushSpy struct {
	mu    sync.Mutex
	calls []struct {
		userID int64
		title  string
		body   string
		level  string
	}
}

func (s *leveledPushSpy) PushToUser(_ context.Context, userID int64, title, body, _ string) error {
	return s.PushToUserWithLevel(context.Background(), userID, title, body, "balance", NotificationLevelWarning)
}

func (s *leveledPushSpy) PushToUserWithLevel(_ context.Context, userID int64, title, body, _, level string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, struct {
		userID int64
		title  string
		body   string
		level  string
	}{userID: userID, title: title, body: body, level: level})
	return nil
}

func (s *leveledPushSpy) PushToAdmins(context.Context, string, string, string) error { return nil }

func TestComputeUserBurnRate_GatesAndBlend(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 20, 0, 0, time.UTC)
	nowMin := now.Unix() / 60

	// Idle when no spend in last 5m.
	mIdle := computeUserBurnRate(map[int64]int64{nowMin - 8: 2_000_000}, now.Add(-6*time.Minute), now, 10)
	require.True(t, mIdle.Idle)
	require.False(t, mIdle.HasETA)

	// Warming up when only 1 active bucket or <$0.05 spend.
	mWarm := computeUserBurnRate(map[int64]int64{nowMin - 1: 1_000_000}, now.Add(-time.Minute), now, 10)
	require.True(t, mWarm.WarmingUp)
	require.False(t, mWarm.HasETA)

	// Steady spend across 10m ($1.00/m) and earlier 50m ($0.50/m):
	// blend = 0.6 * 1.0 + 0.4 * ((10+25)/60) ≈ 0.6 + 0.2333 = 0.8333/min
	buckets := map[int64]int64{
		nowMin - 40: 25_000_000,
		nowMin - 5:  5_000_000,
		nowMin - 1:  5_000_000,
	}
	mTrack := computeUserBurnRate(buckets, now.Add(-time.Minute), now, 25)
	require.False(t, mTrack.Idle)
	require.False(t, mTrack.WarmingUp)
	require.True(t, mTrack.HasETA)
	require.Greater(t, mTrack.RatePerHour, 40.0)
	require.Less(t, mTrack.ETAMinutes, 40.0)
}

func TestBalanceNotify_RunwayTierSuppressesConcurrentLowAndUsesLevels(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 20, 0, 0, time.UTC)
	settings := newMockSettingRepo()
	settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
	settings.data[SettingKeyBalanceLowNotifyThreshold] = "10"
	settings.data[SettingKeyBalanceLowNotifyCooldownMinutes] = "10" // must clamp up to 30m
	settings.data[SettingKeyBalanceLowNotifyRunwayEnabled] = "true"
	settings.data[SettingKeyBalanceLowNotifyRunwayTiers] = "60,30,20,10,5"

	svc := NewBalanceNotifyService(nil, settings, nil)
	svc.clock = func() time.Time { return now }
	push := &leveledPushSpy{}
	svc.SetPushNotifier(push)
	burn := newMemoryBurnRateCache()
	svc.SetBurnRateCache(burn)
	svc.SetUserReader(&settlementUserReaderStub{users: map[int64]*User{
		77: {ID: 77, Status: StatusActive, Balance: 15.0, BalanceNotifyEnabled: true},
	}})

	// Seed active burn so total spend is $5.50 over 5m ($1.10/min), ETA = 15/1.10 ≈ 13.6m
	// (triggers 20m tier, skips 60/30, uses NotificationLevelInfo).
	require.NoError(t, burn.RecordSpends(context.Background(), map[int64]int64{77: 2_500_000}, now.Add(-5*time.Minute)))
	require.NoError(t, burn.RecordSpends(context.Background(), map[int64]int64{77: 2_500_000}, now.Add(-time.Minute)))

	svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{
		{
			UserID:              77,
			EventCount:          1,
			Amount:              0.5,
			NewBalance:          15.0,
			NotifyEnabled:       true,
			NotifyThresholdType: thresholdTypeFixed,
			BarkNotifyEnabled:   true,
		},
	})

	require.Eventually(t, func() bool {
		push.mu.Lock()
		defer push.mu.Unlock()
		return len(push.calls) == 1
	}, 2*time.Second, 10*time.Millisecond)

	push.mu.Lock()
	require.Equal(t, NotificationLevelInfo, push.calls[0].level, "20m tier must use NotificationLevelInfo")
	require.Contains(t, push.calls[0].body, "20 分钟档")
	require.Contains(t, push.calls[0].body, "已跳过 60m/30m")
	push.mu.Unlock()

	// Check GET status reflects clamped 30m cooldown and tier views.
	st, err := svc.GetUserBalanceNotifyStatus(context.Background(), 77)
	require.NoError(t, err)
	require.Equal(t, 30, st.CooldownMinutes)
	require.Equal(t, RunwayTierStatusSuperseded, st.ActiveTiers[0].Status) // 60m
	require.Equal(t, RunwayTierStatusSuperseded, st.ActiveTiers[1].Status) // 30m
	require.Equal(t, RunwayTierStatusSent, st.ActiveTiers[2].Status)       // 20m
	require.Equal(t, RunwayTierStatusPending, st.ActiveTiers[3].Status)    // 10m
	require.Equal(t, RunwayTierStatusPending, st.ActiveTiers[4].Status)    // 5m
}

func TestBalanceNotify_ValidationHelpers(t *testing.T) {
	require.Error(t, ValidateBalanceLowNotifyThreshold(math.NaN()))
	require.Error(t, ValidateBalanceLowNotifyThreshold(math.Inf(1)))
	require.Error(t, ValidateBalanceLowNotifyThreshold(-0.01))
	require.Error(t, ValidateBalanceLowNotifyThreshold(1e9+1))
	require.NoError(t, ValidateBalanceLowNotifyThreshold(0))
	require.NoError(t, ValidateBalanceLowNotifyThreshold(12.5))
	require.NoError(t, ValidateBalanceLowNotifyThreshold(1e9))

	require.NoError(t, ValidateBalanceLowNotifyRechargeURL(""))
	require.NoError(t, ValidateBalanceLowNotifyRechargeURL("https://example.com/purchase"))
	require.NoError(t, ValidateBalanceLowNotifyRechargeURL("http://localhost:8080/purchase"))
	require.Error(t, ValidateBalanceLowNotifyRechargeURL("javascript:alert(1)"))
	require.Error(t, ValidateBalanceLowNotifyRechargeURL("ftp://example.com/pay"))
	require.Error(t, ValidateBalanceLowNotifyRechargeURL("https:///no-host"))
	require.Error(t, ValidateBalanceLowNotifyRechargeURL("https://example.com/\r\nX-Injected: 1"))
	require.Error(t, ValidateBalanceLowNotifyRechargeURL("https://example.com\\evil"))

	require.Error(t, ValidateBalanceLowNotifyCooldownMinutes(29))
	require.Error(t, ValidateBalanceLowNotifyCooldownMinutes(1441))
	require.NoError(t, ValidateBalanceLowNotifyCooldownMinutes(30))
	require.NoError(t, ValidateBalanceLowNotifyCooldownMinutes(60))

	norm, err := ValidateAndNormalizeRunwayTiersCSV("5, 60, 10, 30, 20")
	require.NoError(t, err)
	require.Equal(t, "60,30,20,10,5", norm)
	_, err = ValidateAndNormalizeRunwayTiersCSV("60,0,5")
	require.Error(t, err)
	_, err = ValidateAndNormalizeRunwayTiersCSV("60,,5")
	require.Error(t, err)
}

func TestBalanceNotify_RunwayDoesNotRollbackWhenPushSucceededBeforeSMTPFailure(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 20, 0, 0, time.UTC)
	settings := newMockSettingRepo()
	settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
	settings.data[SettingKeyBalanceLowNotifyThreshold] = "10"
	settings.data[SettingKeyBalanceLowNotifyRunwayEnabled] = "true"
	settings.data[SettingKeyBalanceLowNotifyRunwayTiers] = "60,30,20,10,5"
	// Intentionally leave SMTP unconfigured so sendBalanceRunwayEmails returns hadTransientErr=true.
	emailSvc := NewEmailService(settings, nil)
	svc := NewBalanceNotifyService(emailSvc, settings, nil)
	svc.clock = func() time.Time { return now }
	push := &leveledPushSpy{}
	svc.SetPushNotifier(push)
	burn := newMemoryBurnRateCache()
	svc.SetBurnRateCache(burn)

	user := &User{
		ID:                   88,
		Email:                "pushok@example.com",
		Status:               StatusActive,
		Balance:              15.0,
		BalanceNotifyEnabled: true,
	}
	require.NoError(t, burn.RecordSpends(context.Background(), map[int64]int64{88: 2_500_000}, now.Add(-5*time.Minute)))
	require.NoError(t, burn.RecordSpends(context.Background(), map[int64]int64{88: 3_000_000}, now.Add(-time.Minute)))

	cfg := svc.getBalanceNotifyRuntimeConfig(context.Background())
	require.True(t, svc.evaluateAndNotifyRunway(context.Background(), user, 15.0, cfg, "TestSite", nil))
	require.Eventually(t, func() bool {
		push.mu.Lock()
		defer push.mu.Unlock()
		return len(push.calls) == 1
	}, 2*time.Second, 10*time.Millisecond)
	time.Sleep(120 * time.Millisecond)

	// Because Push already delivered, LastTier must stay claimed (no duplicate push storm).
	st, err := burn.GetRunwayState(context.Background(), 88)
	require.NoError(t, err)
	require.Equal(t, 20, st.LastTier)
}
