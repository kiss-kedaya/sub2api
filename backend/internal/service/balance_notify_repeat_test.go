//go:build unit

package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

func TestSettlementLowBalance_BelowThresholdRepeatsBarkEveryMinute(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10814)
	custom := 100.0
	f.users.users[10814].BalanceNotifyThreshold = &custom

	mkResult := func(before, after float64) UsageBalanceSettlementResult {
		f.users.mu.Lock()
		f.users.users[10814].Balance = after
		f.users.mu.Unlock()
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

	// 2. Still below 100 after 4m -> inside both 5m no-email cache and 30m cooldown, zero extra loads or pushes.
	f.advance(4 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(95, 88)})
	f.neverPushedMore(t, 10814, 1)
	require.Equal(t, 1, f.users.loadCalls(), "inside 5m no-email cache and 30m cooldown must not re-read user")

	// 2b. Still below 100 after +11m (15m total) -> inside 30m unified cooldown, suppressed.
	f.advance(11 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(95, 88)})
	f.neverPushedMore(t, 10814, 1)

	// 3. At +30m -> reminds again with live balance 80.00 and custom threshold 100.00.
	//    The Bark reminder validates live user state (balance/status/freeze/opt-out).
	f.advance(15 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(88, 80)})
	f.pushed(t, 10814, 2)
	require.Contains(t, f.push.snapshot()[1].body, "当前余额 80.00，已低于提醒阈值 100.00")
	require.GreaterOrEqual(t, f.users.loadCalls(), 2, "at +30m Bark reminder validates live user")

	// 4. At +45m -> suppressed; at +60m -> third reminder with balance 60.00.
	f.advance(15 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(80, 70)})
	f.neverPushedMore(t, 10814, 2)

	f.advance(15 * time.Minute)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(70, 60)})
	f.pushed(t, 10814, 3)
	require.Contains(t, f.push.snapshot()[2].body, "当前余额 60.00，已低于提醒阈值 100.00")

	// 5. After topping up above 100 -> stops reminding.
	f.advance(balanceLowRepeatPushInterval)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(150, 140)})
	f.neverPushedMore(t, 10814, 3)

	// 6. Re-crossing after cooldown expires sends the next Bark push.
	f.advance(balanceLowRepeatPushInterval)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(105, 92)})
	f.pushed(t, 10814, 4)
	require.Contains(t, f.push.snapshot()[3].body, "当前余额 92.00，已低于提醒阈值 100.00")
}

func TestSettlementLowBalance_BelowThresholdSkipsNonBarkUsersForPush(t *testing.T) {
	f := newSettlementNotifyFixture(t, 99)
	custom := 100.0
	f.users.users[99].BalanceNotifyThreshold = &custom
	f.users.users[99].Balance = 80
	r := settled(99, 90, 80) // already below threshold, BarkNotifyEnabled == false
	r.NotifyThreshold = &custom
	r.BarkNotifyEnabled = false

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.neverPushed(t, 99)
	require.Equal(t, 1, f.users.loadCalls(), "checked once for email eligibility")

	// Inside the no-email negative cache / 15-minute email cooldown, repeat flushes perform zero extra DB lookups.
	f.advance(30 * time.Second)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.neverPushed(t, 99)
	require.Equal(t, 1, f.users.loadCalls())
}

func TestSettlementLowBalance_BarkOnlyServiceZeroUserReadsOnRepeat(t *testing.T) {
	f := newSettlementNotifyFixture(t, 88)
	f.svc.emailService = nil // Bark-only service
	custom := 100.0
	r := settled(88, 90, 80)
	r.NotifyThreshold = &custom
	r.BarkNotifyEnabled = true

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.pushed(t, 88, 1)
	require.Zero(t, f.users.loadCalls(), "Bark-only repeat push needs zero user DB reads")
}

func TestSettlementLowBalance_BarkRepeatDuringEmailCooldownValidatesLiveUser(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10815)
	custom := 100.0
	f.users.users[10815] = &User{
		ID:                     10815,
		Email:                  "live-check@example.com",
		Status:                 StatusActive,
		Balance:                85,
		BalanceNotifyEnabled:   true,
		BalanceNotifyThreshold: &custom,
	}
	mkResult := func(before, after float64) UsageBalanceSettlementResult {
		r := settled(10815, before, after)
		r.NotifyThreshold = &custom
		r.BarkNotifyEnabled = true
		return r
	}

	// 1. Initial drop below threshold triggers both email (15m cooldown) and Bark push (1m cooldown).
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(110, 85)})
	f.pushed(t, 10815, 1)
	require.Equal(t, 1, f.users.loadCalls())

	// 2. At +70s, push cooldown expired while email is still inside its 15m cooldown.
	//    User has already topped up above threshold in DB, so a delayed settlement must NOT push stale balance.
	f.advance(70 * time.Second)
	f.users.users[10815].Balance = 250
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(85, 80)})
	f.neverPushedMore(t, 10815, 1)
	require.Equal(t, 2, f.users.loadCalls(), "Bark repeat during 15m email cooldown must verify live user balance")
}

func TestNotifyInsufficientBalance_UsesCustomThresholdAndRepeatsEveryMinute(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10814)
	custom := 100.0
	f.users.users[10814] = &User{
		ID:                                10814,
		Email:                             "user@example.com",
		Status:                            StatusActive,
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
		Status:                            StatusActive,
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

	// Within 30 minutes -> suppressed.
	f.advance(15 * time.Minute)
	f.svc.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	f.neverPushedMore(t, 10814, 1)

	// After 30 minutes -> reminds again.
	f.advance(15 * time.Minute)
	f.svc.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	f.pushed(t, 10814, 2)
	require.Contains(t, f.push.snapshot()[1].body, "当前余额 0.00，已低于提醒阈值 100.00")

	// Once user tops up above threshold in DB, stale auth snapshot no longer triggers a false push.
	f.advance(balanceLowRepeatPushInterval)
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
		Status:                     StatusActive,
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
	f.users.users[55].BalanceNotifyThreshold = &custom
	user := &User{
		ID:                         55,
		Status:                     StatusActive,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThresholdType: thresholdTypeFixed,
		BalanceNotifyThreshold:     &custom,
	}

	// First crossing 105 -> 95.
	f.users.mu.Lock()
	f.users.users[55].Balance = 95
	f.users.mu.Unlock()
	f.svc.CheckBalanceAfterDeductionWithKey(context.Background(), user, 105, 10, "k1")
	f.pushed(t, 55, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 95.00，已低于提醒阈值 100.00")

	// 15m later: still below, inside 30m cooldown.
	f.advance(15 * time.Minute)
	f.users.mu.Lock()
	f.users.users[55].Balance = 88
	f.users.mu.Unlock()
	f.svc.CheckBalanceAfterDeductionWithKey(context.Background(), user, 95, 7, "k2")
	f.neverPushedMore(t, 55, 1)

	// 30m later: still below, reminds again.
	f.advance(15 * time.Minute)
	f.users.mu.Lock()
	f.users.users[55].Balance = 80
	f.users.mu.Unlock()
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
				Status:                     StatusActive,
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
	u := &User{ID: 10814, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true, BalanceNotifyThreshold: &custom}

	// T=0: nodeOld acquires cluster 30-minute cooldown and pushes once.
	nodeOld.NotifyInsufficientBalance(context.Background(), u)
	require.Eventually(t, func() bool { return pushOld.forUser(10814) == 1 }, 2*time.Second, 5*time.Millisecond)

	// T=10m: nodeNew hits cluster cooldown (20m remaining) and must NOT push; its local gate syncs to remaining TTL.
	advance(10 * time.Minute)
	nodeNew.NotifyInsufficientBalance(context.Background(), u)
	require.Never(t, func() bool { return pushNew.forUser(10814) > 0 }, 150*time.Millisecond, 10*time.Millisecond)

	// T=25m (still 5m left in cluster cooldown): nodeNew stays suppressed.
	advance(15 * time.Minute)
	nodeNew.NotifyInsufficientBalance(context.Background(), u)
	require.Never(t, func() bool { return pushNew.forUser(10814) > 0 }, 150*time.Millisecond, 10*time.Millisecond)

	// T=30m01s (1s after cluster TTL expired): nodeNew's synced local gate opens and it pushes right on the 30-minute mark.
	advance(5*time.Minute + time.Second)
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
		Status:                            StatusActive,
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

	// T=15m: email-only insufficient check runs (push in cooldown, 0 email recipients).
	f.advance(15 * time.Minute)
	f.svc.NotifyInsufficientBalance(context.Background(), f.users.users[10814])
	require.Never(t, func() bool {
		n, _ := dspy.count()
		return n > 1
	}, 120*time.Millisecond, 10*time.Millisecond)

	// T=30m: 30 minutes after T=0 push, NotifyInsufficientBalance must still fire on time (not delayed to T=45m).
	f.advance(15 * time.Minute)
	f.svc.NotifyInsufficientBalance(context.Background(), f.users.users[10814])
	require.Eventually(t, func() bool {
		n, ok := dspy.count()
		return n == 2 && ok
	}, 2*time.Second, 5*time.Millisecond)
}

func newBalanceLowEmailTestFixture(t *testing.T, clusterCache BalanceNotifyCooldownCache, getNow func() time.Time) (*BalanceNotifyService, *notificationEmailMemorySettingRepo, *notificationEmailTestSMTPServer, *settlementUserReaderStub) {
	t.Helper()
	ctx := context.Background()
	repo := newNotificationEmailMemorySettingRepo()
	smtpSrv := startNotificationEmailTestSMTPServer(t)
	require.NoError(t, repo.SetMultiple(ctx, smtpSrv.settings()))
	require.NoError(t, repo.Set(ctx, SettingKeyBalanceLowNotifyEnabled, "true"))
	require.NoError(t, repo.Set(ctx, SettingKeyBalanceLowNotifyThreshold, "10"))
	require.NoError(t, repo.Set(ctx, SettingKeyBalanceLowNotifyRechargeURL, "https://kedaya.ai/purchase"))
	require.NoError(t, repo.Set(ctx, SettingKeySiteName, "Kedaya AI"))

	emailSvc := NewEmailService(repo, nil)
	notifSvc := NewNotificationEmailService(repo, emailSvc)
	balSvc := NewBalanceNotifyService(emailSvc, repo, nil)
	balSvc.SetNotificationEmailService(notifSvc)
	if clusterCache != nil {
		balSvc.SetCooldownCache(clusterCache)
	}
	users := &settlementUserReaderStub{users: map[int64]*User{}}
	balSvc.SetUserReader(users)
	balSvc.loadRetryBackoff = time.Millisecond
	balSvc.clock = getNow
	return balSvc, repo, smtpSrv, users
}

func TestBalanceLowEmail_SettlementRepeatsEveryMinuteUntilRecharged(t *testing.T) {
	var nowMu sync.Mutex
	cur := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		cur = cur.Add(d)
		nowMu.Unlock()
	}

	balSvc, _, smtpSrv, users := newBalanceLowEmailTestFixture(t, nil, getNow)
	custom := 100.0
	users.users[10814] = &User{
		ID:                         10814,
		Username:                   "duck",
		Email:                      "duck@example.com",
		Status:                     StatusActive,
		Balance:                    95,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThresholdType: thresholdTypeFixed,
		BalanceNotifyThreshold:     &custom,
	}

	mkResult := func(before, after float64) UsageBalanceSettlementResult {
		r := settled(10814, before, after)
		r.NotifyThreshold = &custom
		return r
	}

	// 1. Balance reaches exact threshold (105 -> 100): sends Email #1 immediately.
	users.mu.Lock()
	users.users[10814].Balance = 100
	users.mu.Unlock()
	balSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(105, 100)})
	require.Eventually(t, func() bool { return smtpSrv.messageCount() == 1 }, 3*time.Second, 10*time.Millisecond)
	body1 := smtpSrv.lastMessageBody(t)
	require.Contains(t, body1, "100.00")
	require.Contains(t, body1, "https://kedaya.ai/purchase")

	// 2. +10m: balance keeps dropping (100 -> 92), inside 15-minute cooldown -> suppressed, zero extra DB reads.
	advance(10 * time.Minute)
	users.mu.Lock()
	users.users[10814].Balance = 92
	users.mu.Unlock()
	balSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(100, 92)})
	require.Never(t, func() bool { return smtpSrv.messageCount() > 1 }, 150*time.Millisecond, 10*time.Millisecond)
	require.Equal(t, 1, users.loadCalls())

	// 3. +15m: still below threshold and dropping (92 -> 80) -> sends Email #2.
	advance(balanceLowRepeatEmailInterval - 10*time.Minute)
	users.mu.Lock()
	users.users[10814].Balance = 80
	users.mu.Unlock()
	balSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(92, 80)})
	require.Eventually(t, func() bool { return smtpSrv.messageCount() == 2 }, 3*time.Second, 10*time.Millisecond)
	require.Contains(t, smtpSrv.lastMessageBody(t), "80.00")

	// 4. +30m: zero deduction (balance not dropping) -> silent.
	advance(balanceLowRepeatEmailInterval)
	balSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(80, 80)})
	require.Never(t, func() bool { return smtpSrv.messageCount() > 2 }, 150*time.Millisecond, 10*time.Millisecond)

	// 5. User recharged in DB (Balance=250 > 100) before a stale flush arrives -> DB guard suppresses Email.
	users.mu.Lock()
	users.users[10814].Balance = 250
	users.mu.Unlock()
	balSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(80, 75)})
	require.Never(t, func() bool { return smtpSrv.messageCount() > 2 }, 150*time.Millisecond, 10*time.Millisecond)

	// 6. Normal spending above threshold (250 -> 240) -> silent.
	advance(balanceLowRepeatEmailInterval)
	balSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{mkResult(250, 240)})
	require.Never(t, func() bool { return smtpSrv.messageCount() > 2 }, 150*time.Millisecond, 10*time.Millisecond)
}

func TestBalanceLowEmail_CheckBalanceAfterDeductionRepeatsEveryMinute(t *testing.T) {
	var nowMu sync.Mutex
	cur := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		cur = cur.Add(d)
		nowMu.Unlock()
	}

	balSvc, _, smtpSrv, users := newBalanceLowEmailTestFixture(t, nil, getNow)
	custom := 50.0
	user := &User{
		ID:                         202,
		Username:                   "bob",
		Email:                      "bob@example.com",
		Status:                     StatusActive,
		Balance:                    50,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThresholdType: thresholdTypeFixed,
		BalanceNotifyThreshold:     &custom,
	}
	users.users[202] = user
	snapshot := cloneUserForBalanceNotify(user)

	// Drops onto exact threshold (55 -> 50): Email #1.
	balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 55, 5, "k1")
	require.Eventually(t, func() bool { return smtpSrv.messageCount() == 1 }, 3*time.Second, 10*time.Millisecond)

	// +10m: still dropping (50 -> 45), inside 15m cooldown -> suppressed.
	advance(10 * time.Minute)
	users.mu.Lock()
	users.users[202].Balance = 45
	users.mu.Unlock()
	balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 50, 5, "k2")
	require.Never(t, func() bool { return smtpSrv.messageCount() > 1 }, 150*time.Millisecond, 10*time.Millisecond)

	// +15m: still dropping (45 -> 38) -> Email #2.
	advance(balanceLowRepeatEmailInterval - 10*time.Minute)
	users.mu.Lock()
	users.users[202].Balance = 38
	users.mu.Unlock()
	balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 45, 7, "k3")
	require.Eventually(t, func() bool { return smtpSrv.messageCount() == 2 }, 3*time.Second, 10*time.Millisecond)
	require.Contains(t, smtpSrv.lastMessageBody(t), "38.00")

	// +30m: cost == 0 (not dropping) -> silent.
	advance(balanceLowRepeatEmailInterval)
	balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 38, 0, "k4")
	require.Never(t, func() bool { return smtpSrv.messageCount() > 2 }, 150*time.Millisecond, 10*time.Millisecond)

	// After top-up above threshold (120 -> 115) -> silent.
	users.mu.Lock()
	users.users[202].Balance = 115
	users.mu.Unlock()
	balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 120, 5, "k5")
	require.Never(t, func() bool { return smtpSrv.messageCount() > 2 }, 150*time.Millisecond, 10*time.Millisecond)
}

func TestBalanceLowEmail_NotifyInsufficientBalanceRepeatsEveryMinuteAcrossReplicas(t *testing.T) {
	var nowMu sync.Mutex
	cur := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		cur = cur.Add(d)
		nowMu.Unlock()
	}

	clusterCache := &fakeClusterCooldownCache{now: getNow}
	nodeA, _, smtpA, usersA := newBalanceLowEmailTestFixture(t, clusterCache, getNow)
	nodeB, _, smtpB, usersB := newBalanceLowEmailTestFixture(t, clusterCache, getNow)

	custom := 100.0
	mkUser := func(bal float64) *User {
		return &User{
			ID:                         303,
			Username:                   "carol",
			Email:                      "carol@example.com",
			Status:                     StatusActive,
			Balance:                    bal,
			BalanceNotifyEnabled:       true,
			BalanceNotifyThresholdType: thresholdTypeFixed,
			BalanceNotifyThreshold:     &custom,
		}
	}
	usersA.users[303] = mkUser(0)
	usersB.users[303] = mkUser(0)
	staleSnapshot := mkUser(0)

	// T=0: nodeA acquires cluster 15m email cooldown and sends Email #1.
	nodeA.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	require.Eventually(t, func() bool { return smtpA.messageCount() == 1 }, 3*time.Second, 10*time.Millisecond)

	// T=5m: nodeB hits shared Redis cluster cooldown and sends 0 emails.
	advance(5 * time.Minute)
	nodeB.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	require.Never(t, func() bool { return smtpB.messageCount() > 0 }, 150*time.Millisecond, 10*time.Millisecond)

	// T=15m1s: cluster TTL expired; nodeB sends Email #2 on time.
	advance(balanceLowRepeatEmailInterval - 5*time.Minute + time.Second)
	nodeB.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	require.Eventually(t, func() bool { return smtpB.messageCount() == 1 }, 3*time.Second, 10*time.Millisecond)

	// T=15m10s: settlement flush on nodeA shares the same cluster email cooldown -> no duplicate inside 15m.
	advance(9 * time.Second)
	r := settled(303, 5, 0)
	r.NotifyThreshold = &custom
	nodeA.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	require.Never(t, func() bool { return smtpA.messageCount() > 1 }, 150*time.Millisecond, 10*time.Millisecond)

	// T=30m10s: user tops up above threshold in DB -> stale auth snapshot sends 0 emails.
	advance(balanceLowRepeatEmailInterval)
	usersA.mu.Lock()
	usersA.users[303].Balance = 200
	usersA.mu.Unlock()
	nodeA.NotifyInsufficientBalance(context.Background(), staleSnapshot)
	require.Never(t, func() bool { return smtpA.messageCount() > 1 }, 150*time.Millisecond, 10*time.Millisecond)
}

func TestBalanceLowEmail_RateGuardExemptsDailyCapButSkipsSyntheticDomains(t *testing.T) {
	guard := email.NewRateGuard()
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	guard.SetNowFunc(func() time.Time { return now })

	// Balance-low reminders must NOT stop after the 10/day global non-transactional cap.
	for i := 0; i < email.EmailGuardGlobalNonTransactionalDailyCap+5; i++ {
		allowed, reason := guard.Allow(context.Background(), nil, email.NotificationSendInput{
			Event:          NotificationEmailEventBalanceLow,
			RecipientEmail: "active-user@example.com",
		})
		require.True(t, allowed, "attempt %d must not be capped (reason=%s)", i+1, reason)
	}

	// Synthetic/unroutable domains must still be fast-skipped before SMTP.
	for _, synthetic := range []string{"u@fake.local", "u@demo.test", "u@localhost"} {
		allowed, reason := guard.Allow(context.Background(), nil, email.NotificationSendInput{
			Event:          NotificationEmailEventBalanceLow,
			RecipientEmail: synthetic,
		})
		require.False(t, allowed)
		require.Equal(t, "synthetic_domain", reason)
	}
}

func TestCheckBalanceAfterDeduction_LiveUserRefreshNoEmailCacheAndZeroRecipientRelease(t *testing.T) {
	cur := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	getNow := func() time.Time { return cur }

	t.Run("stale snapshot skips when live DB user topped up and releases cooldown", func(t *testing.T) {
		balSvc, _, smtpSrv, users := newBalanceLowEmailTestFixture(t, nil, getNow)
		push := &settlementPushSpy{}
		balSvc.SetPushNotifier(push)
		custom := 100.0
		users.users[401] = &User{
			ID:                         401,
			Username:                   "dave",
			Email:                      "dave@example.com",
			Status:                     StatusActive,
			Balance:                    250,
			BalanceNotifyEnabled:       true,
			BalanceNotifyThresholdType: thresholdTypeFixed,
			BalanceNotifyThreshold:     &custom,
		}
		staleSnapshot := &User{
			ID:                         401,
			Username:                   "dave",
			Email:                      "dave@example.com",
			Status:                     StatusActive,
			Balance:                    50,
			BalanceNotifyEnabled:       true,
			BalanceNotifyThresholdType: thresholdTypeFixed,
			BalanceNotifyThreshold:     &custom,
		}

		balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), staleSnapshot, 55, 5, "k-stale")
		require.Eventually(t, func() bool { return users.loadCalls() == 1 }, 2*time.Second, 5*time.Millisecond)
		require.Never(t, func() bool { return smtpSrv.messageCount() > 0 || push.forUser(401) > 0 }, 150*time.Millisecond, 10*time.Millisecond)

		// Because skipped notification released both cooldowns, a genuine low balance alerts immediately.
		users.mu.Lock()
		users.users[401].Balance = 40
		users.mu.Unlock()
		balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), staleSnapshot, 45, 5, "k-real")
		require.Eventually(t, func() bool { return smtpSrv.messageCount() == 1 && push.forUser(401) == 1 }, 3*time.Second, 10*time.Millisecond)
		require.Contains(t, push.snapshot()[0].body, "当前余额 40.00，已低于提醒阈值 100.00")
		require.Contains(t, smtpSrv.lastMessageBody(t), "40.00")
	})

	t.Run("zero recipients marks noEmailCache and releases email cooldown", func(t *testing.T) {
		balSvc, _, smtpSrv, users := newBalanceLowEmailTestFixture(t, nil, getNow)
		custom := 100.0
		users.users[402] = &User{
			ID:                         402,
			Username:                   "eve",
			Email:                      "eve@internal.local",
			Status:                     StatusActive,
			Balance:                    40,
			BalanceNotifyEnabled:       true,
			BalanceNotifyThresholdType: thresholdTypeFixed,
			BalanceNotifyThreshold:     &custom,
		}
		snapshot := cloneUserForBalanceNotify(users.users[402])

		// 1st deduction resolves 0 routable recipients -> caches noEmail and releases email cooldown.
		balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 45, 5, "k-no-email-1")
		require.Eventually(t, func() bool { return balSvc.noEmailCache.has(402, cur) }, 2*time.Second, 5*time.Millisecond)
		require.Zero(t, smtpSrv.messageCount())
		require.False(t, balSvc.emailAlerts.isInCooldown(402, cur, balanceLowRepeatEmailInterval), "0-recipient path must release email cooldown")

		// 2nd deduction hits noEmailCache before claiming cooldown or querying DB.
		balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 40, 5, "k-no-email-2")
		require.Never(t, func() bool { return users.loadCalls() > 1 }, 120*time.Millisecond, 10*time.Millisecond)

		// Once user adds a real email and invalidates negative cache, alert fires immediately without waiting 15m.
		users.mu.Lock()
		users.users[402].Email = "eve@example.com"
		users.mu.Unlock()
		balSvc.InvalidateUserNoEmailCache(402)
		balSvc.CheckBalanceAfterDeductionWithKey(context.Background(), snapshot, 35, 5, "k-email-added")
		require.Eventually(t, func() bool { return smtpSrv.messageCount() == 1 }, 3*time.Second, 10*time.Millisecond)
	})
}

func TestSettlementLowBalance_UsesLiveDBThresholdAndBalance(t *testing.T) {
	f := newSettlementNotifyFixture(t, 501)
	oldThreshold := 100.0
	loweredThreshold := 50.0
	f.users.users[501].BalanceNotifyThreshold = &loweredThreshold
	f.users.users[501].Balance = 95

	r := settled(501, 105, 95)
	r.NotifyThreshold = &oldThreshold
	r.BarkNotifyEnabled = true

	// Flush saw old threshold 100, but live DB threshold was lowered to 50 while balance is 95 -> skip & release cooldown.
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.neverPushed(t, 501)
	require.Equal(t, 1, f.users.loadCalls())

	// Live DB now has threshold 60 and balance 42.50 while stale flush carries 80/100 -> alert must carry live 42.50 / 60.00.
	updatedThreshold := 60.0
	f.users.mu.Lock()
	f.users.users[501].BalanceNotifyThreshold = &updatedThreshold
	f.users.users[501].Balance = 42.50
	f.users.mu.Unlock()

	r2 := settled(501, 90, 80)
	r2.NotifyThreshold = &oldThreshold
	r2.BarkNotifyEnabled = true
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r2})
	f.pushed(t, 501, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 42.50，已低于提醒阈值 60.00")
}

type cooldownCtxCall struct {
	key         string
	ttl         time.Duration
	hasDeadline bool
	remaining   time.Duration
	ctxErr      error
}

type cooldownCtxSpy struct {
	mu    sync.Mutex
	calls []cooldownCtxCall
}

func (c *cooldownCtxSpy) AcquireCooldown(ctx context.Context, key string, ttl time.Duration) (bool, time.Duration, error) {
	deadline, hasDeadline := ctx.Deadline()
	var rem time.Duration
	if hasDeadline {
		rem = time.Until(deadline)
	}
	c.mu.Lock()
	c.calls = append(c.calls, cooldownCtxCall{
		key:         key,
		ttl:         ttl,
		hasDeadline: hasDeadline,
		remaining:   rem,
		ctxErr:      ctx.Err(),
	})
	c.mu.Unlock()
	return true, ttl, nil
}

func (c *cooldownCtxSpy) snapshot() []cooldownCtxCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]cooldownCtxCall(nil), c.calls...)
}

func TestNotifyInsufficientBalance_ClusterCooldownUsesDedicatedContext(t *testing.T) {
	cur := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	spy := &cooldownCtxSpy{}
	balSvc, _, smtpSrv, users := newBalanceLowEmailTestFixture(t, spy, func() time.Time { return cur })
	push := &settlementPushSpy{}
	balSvc.SetPushNotifier(push)

	custom := 100.0
	u := &User{
		ID:                         601,
		Username:                   "frank",
		Email:                      "frank@example.com",
		Status:                     StatusActive,
		Balance:                    0,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThresholdType: thresholdTypeFixed,
		BalanceNotifyThreshold:     &custom,
	}
	users.users[601] = u

	balSvc.NotifyInsufficientBalance(context.Background(), u)
	require.Eventually(t, func() bool {
		return len(spy.snapshot()) == 2 && push.forUser(601) == 1 && smtpSrv.messageCount() == 1
	}, 3*time.Second, 10*time.Millisecond)

	calls := spy.snapshot()
	var sawPush, sawEmail bool
	for _, call := range calls {
		require.NoError(t, call.ctxErr)
		require.True(t, call.hasDeadline)
		require.Greater(t, call.remaining, time.Duration(0))
		require.LessOrEqual(t, call.remaining, balanceLowCooldownAcquireTimeout+100*time.Millisecond)
		switch call.key {
		case balanceLowPushCooldownKeyPrefix + "601":
			sawPush = true
			require.Equal(t, balanceLowRepeatPushInterval, call.ttl)
		case balanceLowEmailCooldownKeyPrefix + "601":
			sawEmail = true
			require.Equal(t, balanceLowRepeatEmailInterval, call.ttl)
		}
	}
	require.True(t, sawPush, "expected push cluster cooldown call")
	require.True(t, sawEmail, "expected email cluster cooldown call")
}

func TestSettlementLowBalance_WebhookRequiresFreshUserCheckAndNoStaleFallback(t *testing.T) {
	f := newSettlementNotifyFixture(t, 10899)
	f.svc.emailService = nil // Even without email service, webhook channels MUST NOT skip live user validation.
	custom := 100.0
	f.users.users[10899] = &User{
		ID:                     10899,
		Email:                  "webhook-user@example.com",
		Status:                 StatusActive,
		Balance:                80,
		BalanceNotifyEnabled:   true,
		BalanceNotifyThreshold: &custom,
	}

	// 1. Transient user-read failure for a webhook-enabled user (even when Bark is also enabled):
	//    must NOT emit a stale snapshot push and must release the cooldown slot for retry.
	f.users.mu.Lock()
	f.users.err = context.DeadlineExceeded
	f.users.mu.Unlock()
	r := settled(10899, 90, 80)
	r.NotifyThreshold = &custom
	r.BarkNotifyEnabled = true
	r.WebhookNotifyEnabled = true

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.neverPushed(t, 10899)
	require.GreaterOrEqual(t, f.users.loadCalls(), 1, "webhook repeat must attempt live user read")

	// 2. Once user DB recovers, immediate next settlement retries (cooldown slot was released!)
	//    and delivers using the fresh balance (not stale 80).
	f.users.mu.Lock()
	f.users.err = nil
	f.users.users[10899].Balance = 72.5
	f.users.mu.Unlock()
	r2 := settled(10899, 80, 72.5)
	r2.NotifyThreshold = &custom
	r2.BarkNotifyEnabled = false
	r2.WebhookNotifyEnabled = true

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r2})
	f.pushed(t, 10899, 1)
	require.Contains(t, f.push.snapshot()[0].body, "当前余额 72.50，已低于提醒阈值 100.00")

	// 3. If user becomes frozen/opted-out before the next repeat window, webhook push is suppressed.
	f.advance(2 * time.Minute)
	f.users.mu.Lock()
	f.users.users[10899].BalanceDisabled = true
	f.users.mu.Unlock()
	r3 := settled(10899, 72.5, 65)
	r3.NotifyThreshold = &custom
	r3.WebhookNotifyEnabled = true

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r3})
	f.neverPushedMore(t, 10899, 1)
}
