//go:build unit

package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSettlementLowBalance_BelowThresholdRepeatsBarkEveryMinute(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10814)
	custom := 100.0
	f.users.users[10814].BalanceNotifyThreshold = &custom

	mkResult := func(before, after float64) UsageBalanceSettlementResult {
		r := settled(10814, before, after)
		r.NotifyThreshold = &custom
		r.BarkNotifyEnabled = true
		return r
	}

	// 1. Cross downward below user's custom 100.0 threshold (global default is 10.0).
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(105, 95)})
	f.pushed(t, 10814, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 95.00，已低于提醒阈值 100.00")
	require.Equal(t, 1, f.users.loadCalls(), "crossing loads user once for email/alert")

	// 2. Still below 100 after 30s -> inside 1-minute Bark cooldown, suppressed.
	f.advance(30 * time.Second)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(95, 88)})
	f.neverPushedMore(t, 10814, 1)

	// 3. At +60s -> reminds again with live balance 80.00 and custom threshold 100.00, no extra user DB lookup.
	f.advance(30 * time.Second)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(88, 80)})
	f.pushed(t, 10814, 2)
	require.Contains(t, f.push.snapshot()[1].body, "当前余额 80.00，已低于提醒阈值 100.00")
	require.Equal(t, 1, f.users.loadCalls(), "repeat below-threshold Bark push must not re-read user from DB")

	// 4. At +90s -> suppressed; at +120s -> third reminder with balance 60.00.
	f.advance(30 * time.Second)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(80, 70)})
	f.neverPushedMore(t, 10814, 2)

	f.advance(30 * time.Second)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(70, 60)})
	f.pushed(t, 10814, 3)
	require.Contains(t, f.push.snapshot()[2].body, "当前余额 60.00，已低于提醒阈值 100.00")

	// 5. After topping up above 100 -> stops reminding.
	f.advance(2 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(150, 140)})
	f.neverPushedMore(t, 10814, 3)

	// 6. Re-crossing inside the 30m email cooldown still sends the 1-minute Bark push.
	f.advance(2 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(105, 92)})
	f.pushed(t, 10814, 4)
	require.Contains(t, f.push.snapshot()[3].body, "当前余额 92.00，已低于提醒阈值 100.00")
}

func TestSettlementLowBalance_BelowThresholdSkipsNonBarkUsers(t *testing.T) {
	f := newSettlementNotifyFixture(t, 99)
	custom := 100.0
	r := settled(99, 90, 80) // already below threshold, BarkNotifyEnabled == false
	r.NotifyThreshold = &custom

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.neverPushed(t, 99)
	require.Zero(t, f.users.loadCalls())
}

func TestNotifyInsufficientBalance_UsesCustomThresholdAndRepeatsEveryMinute(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10814)
	custom := 100.0
	f.users.users[10814] = &User{
		ID:                                10814,
		Email:                             "user@example.com",
		Balance:                           0,
		BalanceNotifyEnabled:              true,
		BalanceNotifyThresholdType:        thresholdTypeFixed,
		BalanceNotifyThreshold:            &custom,
		BalanceNotifyPrimaryEmailDisabled: true, // Bark must still fire when primary email is disabled
	}

	// Pass a stale auth snapshot (nil threshold -> would wrongly fall back to global 10.00).
	staleSnapshot := &User{
		ID:                                10814,
		Email:                             "user@example.com",
		Balance:                           0,
		BalanceNotifyEnabled:              true,
		BalanceNotifyThresholdType:        thresholdTypeFixed,
		BalanceNotifyThreshold:            nil,
		BalanceNotifyPrimaryEmailDisabled: true,
	}

	f.svc.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	f.pushed(t, 10814, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 0.00，已低于提醒阈值 100.00")
	require.NotContains(t, f.push.snapshot()[0].body, "10.00")

	// Within 1 minute -> suppressed.
	f.advance(30 * time.Second)
	f.svc.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	f.neverPushedMore(t, 10814, 1)

	// After 1 minute -> reminds again (not blocked by 24h email interval).
	f.advance(30 * time.Second)
	f.svc.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	f.pushed(t, 10814, 2)
	require.Contains(t, f.push.snapshot()[1].body, "当前余额 0.00，已低于提醒阈值 100.00")

	// Once user tops up above threshold in DB, stale auth snapshot no longer triggers a false push.
	f.advance(time.Minute)
	f.users.mu.Lock()
	f.users.users[10814].Balance = 500
	f.users.mu.Unlock()
	f.svc.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	f.neverPushedMore(t, 10814, 2)
}

func TestNotifyInsufficientBalance_PercentageThreshold(t *testing.T) {
	f := newSettlementNotifyFixture(t, 77)
	pct := 10.0
	f.users.users[77] = &User{
		ID:                         77,
		Balance:                    0,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThresholdType: thresholdTypePercentage,
		BalanceNotifyThreshold:     &pct,
		TotalRecharged:             1000, // 10% of 1000 = 100.00
	}

	f.svc.NotifyInsufficientBalance(context.Background(), f.users.users[77])
	f.pushed(t, 77, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 0.00，已低于提醒阈值 100.00")
}

func TestCheckBalanceAfterDeduction_RepeatsBarkEveryMinuteBelowThreshold(t *testing.T) {
	f := newSettlementNotifyFixture(t, 55)
	custom := 100.0
	user := &User{
		ID:                         55,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThresholdType: thresholdTypeFixed,
		BalanceNotifyThreshold:     &custom,
	}

	// First crossing 105 -> 95.
	f.svc.CheckBalanceAfterDeductionWithKey(context.Background(), user, 105, 10, "k1")
	f.pushed(t, 55, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 95.00，已低于提醒阈值 100.00")

	// 30s later: still below, inside 1m cooldown.
	f.advance(30 * time.Second)
	f.svc.CheckBalanceAfterDeductionWithKey(context.Background(), user, 95, 7, "k2")
	f.neverPushedMore(t, 55, 1)

	// 60s later: still below, reminds again.
	f.advance(30 * time.Second)
	f.svc.CheckBalanceAfterDeductionWithKey(context.Background(), user, 88, 8, "k3")
	f.pushed(t, 55, 2)
	require.Contains(t, f.push.snapshot()[1].body, "当前余额 80.00，已低于提醒阈值 100.00")
}

type fakeClusterCooldownCache struct {
	mu      sync.Mutex
	expires map[string]time.Time
	now     func() time.Time
}

func (c *fakeClusterCooldownCache) AcquireCooldown(_ context.Context, key string, ttl time.Duration) (bool, time.Duration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if exp, ok := c.expires[key]; ok && exp.After(now) {
		return false, exp.Sub(now), nil
	}
	if c.expires == nil {
		c.expires = make(map[string]time.Time)
	}
	c.expires[key] = now.Add(ttl)
	return true, ttl, nil
}

func TestBalanceLowPush_ClusterCooldownCoordinatesAcrossReplicas(t *testing.T) {
	custom := 100.0
	var nowMu sync.Mutex
	sharedNow := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return sharedNow
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		sharedNow = sharedNow.Add(d)
		nowMu.Unlock()
	}

	clusterCache := &fakeClusterCooldownCache{now: getNow}
	newNode := func() (*BalanceNotifyService, *settlementPushSpy) {
		svc, settings := newBalanceNotifyServiceForTest()
		settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
		settings.data[SettingKeyBalanceLowNotifyThreshold] = "10"
		push := &settlementPushSpy{}
		svc.SetPushNotifier(push)
		svc.SetCooldownCache(clusterCache)
		svc.SetUserReader(&settlementUserReaderStub{users: map[int64]*User{
			10814: {
				ID:                         10814,
				Balance:                    0,
				BalanceNotifyEnabled:       true,
				BalanceNotifyThresholdType: thresholdTypeFixed,
				BalanceNotifyThreshold:     &custom,
			},
		}})
		svc.clock = getNow
		return svc, push
	}

	nodeOld, pushOld := newNode()
	nodeNew, pushNew := newNode()
	u := &User{ID: 10814, Balance: 0, BalanceNotifyEnabled: true, BalanceNotifyThreshold: &custom}

	// T=0: nodeOld acquires cluster 1-minute cooldown and pushes once.
	nodeOld.NotifyInsufficientBalance(context.Background(), u)
	require.Eventually(t, func() bool { return pushOld.forUser(10814) == 1 }, 2*time.Second, 5*time.Millisecond)

	// T=20s: nodeNew hits cluster cooldown (40s remaining) and must NOT push; its local gate syncs to remaining TTL.
	advance(20 * time.Second)
	nodeNew.NotifyInsufficientBalance(context.Background(), u)
	require.Never(t, func() bool { return pushNew.forUser(10814) > 0 }, 150*time.Millisecond, 10*time.Millisecond)

	// T=45s (still 15s left in cluster cooldown): nodeNew stays suppressed.
	advance(25 * time.Second)
	nodeNew.NotifyInsufficientBalance(context.Background(), u)
	require.Never(t, func() bool { return pushNew.forUser(10814) > 0 }, 150*time.Millisecond, 10*time.Millisecond)

	// T=61s (1s after cluster TTL expired): nodeNew's synced local gate opens and it pushes right on the 1-minute mark.
	advance(16 * time.Second)
	nodeNew.NotifyInsufficientBalance(context.Background(), u)
	require.Eventually(t, func() bool { return pushNew.forUser(10814) == 1 }, 2*time.Second, 5*time.Millisecond)
	require.Contains(t, pushNew.snapshot()[0].body, "当前余额 0.00，已低于提醒阈值 100.00")
}

type deadlinePushSpy struct {
	mu          sync.Mutex
	hasDeadline []bool
}

func (s *deadlinePushSpy) PushToUser(ctx context.Context, _ int64, _, _, _ string) error {
	_, ok := ctx.Deadline()
	s.mu.Lock()
	s.hasDeadline = append(s.hasDeadline, ok)
	s.mu.Unlock()
	return nil
}

func (s *deadlinePushSpy) PushToAdmins(context.Context, string, string, string) error { return nil }

func (s *deadlinePushSpy) count() (total int, allHaveDeadline bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := true
	for _, ok := range s.hasDeadline {
		if !ok {
			all = false
		}
	}
	return len(s.hasDeadline), all
}

func TestBalanceLowPush_EnforcesDeadlineAndNoExtendOnEmailOnlyCheck(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10814)
	dspy := &deadlinePushSpy{}
	f.svc.SetPushNotifier(dspy)
	custom := 100.0
	f.users.users[10814] = &User{
		ID:                                10814,
		Balance:                           0,
		BalanceNotifyEnabled:              true,
		BalanceNotifyThresholdType:        thresholdTypeFixed,
		BalanceNotifyThreshold:            &custom,
		BalanceNotifyPrimaryEmailDisabled: true,
	}

	// T=0: settlement triggers initial push.
	r := settled(10814, 105, 95)
	r.NotifyThreshold = &custom
	r.BarkNotifyEnabled = true
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	require.Eventually(t, func() bool {
		n, ok := dspy.count()
		return n == 1 && ok
	}, 2*time.Second, 5*time.Millisecond)

	// T=30s: email-only insufficient check runs (push in cooldown, 0 email recipients -> vetoEmail).
	f.advance(30 * time.Second)
	f.svc.NotifyInsufficientBalance(context.Background(), f.users.users[10814])
	require.Never(t, func() bool {
		n, _ := dspy.count()
		return n > 1
	}, 120*time.Millisecond, 10*time.Millisecond)

	// T=60s: 1 minute after T=0 push, NotifyInsufficientBalance must still fire on time (not delayed to T=90s).
	f.advance(30 * time.Second)
	f.svc.NotifyInsufficientBalance(context.Background(), f.users.users[10814])
	require.Eventually(t, func() bool {
		n, ok := dspy.count()
		return n == 2 && ok
	}, 2*time.Second, 5*time.Millisecond)
}
