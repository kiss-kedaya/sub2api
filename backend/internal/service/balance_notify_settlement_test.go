//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type settlementPushSpy struct {
	mu    sync.Mutex
	calls []settlementPushCall
}

type settlementPushCall struct {
	userID int64
	body   string
}

func (s *settlementPushSpy) PushToUser(_ context.Context, userID int64, _, body, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, settlementPushCall{userID: userID, body: body})
	return nil
}

func (s *settlementPushSpy) PushToAdmins(context.Context, string, string, string) error { return nil }

func (s *settlementPushSpy) snapshot() []settlementPushCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]settlementPushCall(nil), s.calls...)
}

func (s *settlementPushSpy) forUser(userID int64) int {
	n := 0
	for _, call := range s.snapshot() {
		if call.userID == userID {
			n++
		}
	}
	return n
}

type settlementUserReaderStub struct {
	mu        sync.Mutex
	users     map[int64]*User
	err       error
	failFirst int // the first N reads fail with a transient error
	calls     int
}

func (r *settlementUserReaderStub) GetByID(_ context.Context, id int64) (*User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls <= r.failFirst {
		return nil, errors.New("transient read error")
	}
	if r.err != nil {
		return nil, r.err
	}
	user, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	return cloneUserForBalanceNotify(user), nil
}

func (r *settlementUserReaderStub) setError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *settlementUserReaderStub) loadCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

type settlementNotifyFixture struct {
	svc    *BalanceNotifyService
	push   *settlementPushSpy
	users  *settlementUserReaderStub
	now    time.Time
	clockM sync.Mutex
}

// newSettlementNotifyFixture wires a notify service whose global alert threshold is
// $10 and whose phone push is observable. Email delivery is a no-op (no verified
// recipients), so a "sent" alert is visible as exactly one push.
func newSettlementNotifyFixture(t *testing.T, userIDs ...int64) *settlementNotifyFixture {
	t.Helper()
	svc, settings := newBalanceNotifyServiceForTest()
	settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
	settings.data[SettingKeyBalanceLowNotifyThreshold] = "10"
	f := &settlementNotifyFixture{
		svc:   svc,
		push:  &settlementPushSpy{},
		users: &settlementUserReaderStub{users: map[int64]*User{}},
		now:   time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	for _, id := range userIDs {
		// No e-mail address on purpose: the alert then has no e-mail recipient, so
		// the test never touches SMTP and a delivered alert is exactly one push.
		f.users.users[id] = &User{ID: id, Username: "u", Status: StatusActive, BalanceNotifyEnabled: true}
	}
	svc.SetPushNotifier(f.push)
	svc.SetUserReader(f.users)
	svc.loadRetryBackoff = time.Millisecond
	svc.clock = func() time.Time {
		f.clockM.Lock()
		defer f.clockM.Unlock()
		return f.now
	}
	return f
}

func (f *settlementNotifyFixture) advance(d time.Duration) {
	f.clockM.Lock()
	defer f.clockM.Unlock()
	f.now = f.now.Add(d)
}

// settled builds the result of one flush that moved a user from `before` to `after`
// (so Amount = before-after, NewBalance = after) with default alert preferences.
func settled(userID int64, before, after float64) UsageBalanceSettlementResult {
	return UsageBalanceSettlementResult{
		UserID: userID, EventCount: 3, Amount: before - after, NewBalance: after,
		NotifyEnabled: true, NotifyThresholdType: "fixed", BarkNotifyEnabled: true,
	}
}

func (f *settlementNotifyFixture) pushed(t *testing.T, userID int64, want int) {
	t.Helper()
	require.Eventually(t, func() bool { return f.push.forUser(userID) == want }, 2*time.Second, 5*time.Millisecond,
		"user %d: want %d pushes, have %d", userID, want, f.push.forUser(userID))
}

func (f *settlementNotifyFixture) neverPushed(t *testing.T, userID int64) {
	t.Helper()
	require.Never(t, func() bool { return f.push.forUser(userID) > 0 }, 150*time.Millisecond, 10*time.Millisecond,
		"user %d must not be alerted", userID)
}

func TestSettlementLowBalance_AlertsOnceWhenAFlushCrossesTheThreshold(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1)
	f.users.users[1].Balance = 9

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
	f.pushed(t, 1, 1)
	require.Contains(t, f.push.snapshot()[0].body, "9.00", "the alert carries the live balance after the flush")
	require.Contains(t, f.push.snapshot()[0].body, "10.00")

	// Every later flush of the same user is already below the threshold: silent,
	// no matter how many requests it coalesced.
	f.users.users[1].Balance = 3
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 9, 7), settled(1, 7, 3)})
	f.neverPushedMore(t, 1, 1)
}

func (f *settlementNotifyFixture) neverPushedMore(t *testing.T, userID int64, total int) {
	t.Helper()
	require.Never(t, func() bool { return f.push.forUser(userID) > total }, 150*time.Millisecond, 10*time.Millisecond)
	require.Equal(t, total, f.push.forUser(userID))
}

func TestSettlementLowBalance_CrossingBoundaries(t *testing.T) {
	// All balances are exactly representable in binary so that
	// NewBalance+Amount reproduces the "before" value bit for bit.
	tests := []struct {
		name          string
		before, after float64
		wantPush      bool
		wantUserLoad  bool
	}{
		{"above to below", 12, 9.5, true, true},
		{"exactly at the threshold before, below after", 10, 9.5, true, true},
		{"lands exactly at the threshold after", 11, 10, true, true},
		{"stays well above", 100, 95, false, false},
		{"already below before the flush", 9, 7, false, true},
		{"crosses by a small step", 10.0625, 9.9375, true, true},
		{"jumps from far above to negative", 50, -2, true, true},
		{"already negative", -1, -3, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSettlementNotifyFixture(t, 1)
			f.users.users[1].Balance = tt.after
			r := settled(1, tt.before, tt.after)
			if !tt.wantPush {
				r.BarkNotifyEnabled = false
			}
			f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
			if tt.wantPush {
				f.pushed(t, 1, 1)
			} else {
				f.neverPushed(t, 1)
			}
			if tt.wantUserLoad {
				require.Equal(t, 1, f.users.loadCalls())
			} else {
				require.Zero(t, f.users.loadCalls(), "above threshold must not read user")
			}
		})
	}
}

func TestSettlementLowBalance_PreferencesDecideTheThreshold(t *testing.T) {
	t.Run("per-user fixed threshold overrides the global one", func(t *testing.T) {
		f := newSettlementNotifyFixture(t, 1)
		custom := 5.0
		f.users.users[1].BalanceNotifyThreshold = &custom
		f.users.users[1].Balance = 9
		r := settled(1, 11, 9) // crosses the global 10, not the user's 5
		r.NotifyThreshold = &custom
		f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		f.neverPushed(t, 1)

		f.users.users[1].Balance = 4
		r = settled(1, 6, 4) // crosses the user's 5, not the global 10 (already below it)
		r.NotifyThreshold = &custom
		f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		f.pushed(t, 1, 1)
	})
	t.Run("percentage threshold uses total recharged", func(t *testing.T) {
		f := newSettlementNotifyFixture(t, 1)
		percent := 10.0
		f.users.users[1].BalanceNotifyThreshold = &percent
		f.users.users[1].BalanceNotifyThresholdType = "percentage"
		f.users.users[1].TotalRecharged = 200
		f.users.users[1].Balance = 15
		r := settled(1, 25, 15) // 10% of 200 recharged = $20
		r.NotifyThreshold = &percent
		r.NotifyThresholdType = "percentage"
		r.TotalRecharged = 200
		f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		f.pushed(t, 1, 1)
	})
	t.Run("user turned alerts off", func(t *testing.T) {
		f := newSettlementNotifyFixture(t, 1)
		r := settled(1, 11, 9)
		r.NotifyEnabled = false
		f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		f.neverPushed(t, 1)
	})
	t.Run("global switch off", func(t *testing.T) {
		svc, settings := newBalanceNotifyServiceForTest()
		settings.data[SettingKeyBalanceLowNotifyEnabled] = "false"
		push := &settlementPushSpy{}
		svc.SetPushNotifier(push)
		svc.SetUserReader(&settlementUserReaderStub{users: map[int64]*User{1: {ID: 1, Status: StatusActive, BalanceNotifyEnabled: true}}})
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
		require.Never(t, func() bool { return len(push.snapshot()) > 0 }, 150*time.Millisecond, 10*time.Millisecond)
	})
	t.Run("zero threshold", func(t *testing.T) {
		svc, settings := newBalanceNotifyServiceForTest()
		settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
		settings.data[SettingKeyBalanceLowNotifyThreshold] = "0"
		push := &settlementPushSpy{}
		svc.SetPushNotifier(push)
		svc.SetUserReader(&settlementUserReaderStub{users: map[int64]*User{1: {ID: 1, Status: StatusActive, BalanceNotifyEnabled: true}}})
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 1, -1)})
		require.Never(t, func() bool { return len(push.snapshot()) > 0 }, 150*time.Millisecond, 10*time.Millisecond)
	})
}

func TestSettlementLowBalance_CooldownStopsRepeatAlertsPerUser(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1, 2)

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
	f.pushed(t, 1, 1)

	// Another crossing 30s later is inside the 1-minute cooldown: suppressed.
	f.advance(30 * time.Second)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 10.5, 9.5)})
	f.neverPushedMore(t, 1, 1)

	// Another user is unaffected by user 1's cooldown.
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(2, 11, 9)})
	f.pushed(t, 2, 1)

	// Past both push (1m) and email (15m) cooldowns the next deduction alerts again.
	f.advance(balanceLowRepeatEmailInterval)
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 10.5, 9.5)})
	f.pushed(t, 1, 2)
}

func TestSettlementLowBalance_CooldownBoundaryIsExclusive(t *testing.T) {
	var tracker settlementAlertTracker
	start := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	require.True(t, tracker.claim(1, start, time.Minute))
	require.False(t, tracker.claim(1, start.Add(time.Minute-time.Nanosecond), time.Minute))
	require.True(t, tracker.claim(1, start.Add(time.Minute), time.Minute), "exactly one cooldown later the user may be alerted again")
	require.False(t, tracker.claim(1, start.Add(time.Minute+time.Second), time.Minute), "the new alert restarts the cooldown")
}

func TestSettlementLowBalance_CooldownTableStaysBounded(t *testing.T) {
	var tracker settlementAlertTracker
	start := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	for id := int64(1); id <= settlementLowBalanceCooldownMaxEntries; id++ {
		require.True(t, tracker.claim(id, start, time.Minute))
	}
	// A later claim past every cooldown prunes the expired entries instead of growing.
	require.True(t, tracker.claim(1_000_000, start.Add(2*time.Minute), time.Minute))
	require.LessOrEqual(t, len(tracker.at), 2)
	// Entries still inside their cooldown are never pruned.
	require.False(t, tracker.claim(1_000_000, start.Add(2*time.Minute+time.Second), time.Minute))
}

func TestSettlementLowBalance_CooldownTableRetainsActiveEntriesAtCapacity(t *testing.T) {
	var tracker settlementAlertTracker
	start := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	for id := int64(1); id <= settlementLowBalanceCooldownMaxEntries; id++ {
		require.True(t, tracker.claim(id, start.Add(time.Duration(id)*time.Millisecond), 15*time.Minute))
	}
	require.Len(t, tracker.at, settlementLowBalanceCooldownMaxEntries)

	// When every entry is still active, new claims are rejected at capacity so
	// existing users never lose their active cooldown protection.
	for i := int64(1); i <= 25; i++ {
		now := start.Add(time.Duration(settlementLowBalanceCooldownMaxEntries+i) * time.Millisecond)
		require.False(t, tracker.claim(1_000_000+i, now, 15*time.Minute))
		require.Len(t, tracker.at, settlementLowBalanceCooldownMaxEntries)
	}
	_, oldestStillPresent := tracker.at[1]
	require.True(t, oldestStillPresent, "active cooldown entry must be retained when tracker is at capacity")
	require.False(t, tracker.claim(1, start.Add(time.Minute), 15*time.Minute))
}

func TestSettlementLowBalance_UserReadFailureDoesNotConsumeTheCooldown(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1)
	f.users.setError(errors.New("db timeout"))

	firstFail := settled(1, 11, 9)
	firstFail.BarkNotifyEnabled = false
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{firstFail})
	f.neverPushed(t, 1)
	require.Equal(t, settlementLowBalanceLoadAttempts, f.users.loadCalls(), "a bounded number of attempts, then give up")

	// The alert could not be delivered, so the next crossing still gets its chance
	// (it must not be swallowed by a cooldown that nothing was sent for).
	f.users.setError(nil)
	retry := settled(1, 10.5, 9.5)
	retry.BarkNotifyEnabled = false
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{retry})
	f.neverPushed(t, 1)
	require.Greater(t, f.users.loadCalls(), settlementLowBalanceLoadAttempts, "retry after transient failure must re-read live user instead of staying in cooldown")
}

// 穿越是只会出现一次的边沿：之后的 flush 看到的余额都已经在阈值以下。读用户偶发失败不能
// 成为这条提醒丢失的原因，所以在放弃之前重试几次。
func TestSettlementLowBalance_TransientUserReadFailureIsRetried(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1)
	f.users.failFirst = settlementLowBalanceLoadAttempts - 1

	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})

	f.pushed(t, 1, 1)
	require.Equal(t, settlementLowBalanceLoadAttempts, f.users.loadCalls())
	f.neverPushedMore(t, 1, 1)
}

// 用户已经被删掉时没有收件人可发，也没有重试的意义。
func TestSettlementLowBalance_DeletedUserIsNotRetried(t *testing.T) {
	f := newSettlementNotifyFixture(t) // user 1 does not exist
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
	f.neverPushed(t, 1)
	require.Equal(t, 1, f.users.loadCalls())
}

func TestSettlementLowBalance_UserWhoJustDisabledAlertsIsNotAlerted(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1)
	f.users.users[1].BalanceNotifyEnabled = false
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
	f.neverPushed(t, 1)
	require.Equal(t, 1, f.users.loadCalls())

	// Cooldown must be released because no alert was dispatched; if the user
	// re-enables notifications and crosses again immediately, they must be alerted.
	f.users.users[1].BalanceNotifyEnabled = true
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 10.5, 9.5)})
	f.pushed(t, 1, 1)
}

func TestSettlementLowBalance_OnlyThresholdEligibleUsersInABatchAreAlerted(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1, 2, 3, 4)
	f.users.users[1].Balance = 9
	f.users.users[2].Balance = 90
	f.users.users[3].Balance = 8
	f.users.users[4].Balance = 10
	nonBarkUser3 := settled(3, 9, 8)
	nonBarkUser3.BarkNotifyEnabled = false
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{
		settled(1, 11, 9),    // crosses below threshold
		settled(2, 100, 90),  // far above threshold: never read or alerted
		nonBarkUser3,         // already below (non-Bark): checked for email, no Bark push
		settled(4, 10.5, 10), // lands exactly at the threshold: alerted
	})
	f.pushed(t, 1, 1)
	f.neverPushed(t, 2)
	f.neverPushed(t, 3)
	f.pushed(t, 4, 1)
	var foundUser4 bool
	for _, call := range f.push.snapshot() {
		if call.userID == 4 {
			require.Contains(t, call.body, "当前余额 10.00，已达到提醒阈值 10.00")
			foundUser4 = true
		}
	}
	require.True(t, foundUser4, "expected push for user 4")
	require.Equal(t, 3, f.users.loadCalls(), "only at-or-below-threshold users are read; above-threshold user 2 is skipped")
}

func TestSettlementLowBalance_IgnoresEmptyBatchesAndUnchangedBalances(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1)
	unchanged := settled(1, 9, 9) // Amount 0: nothing was deducted, nothing can have crossed
	require.NotPanics(t, func() { f.svc.ObserveBalanceSettlements(context.Background(), nil) })
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{unchanged})
	f.neverPushed(t, 1)
	require.Zero(t, f.users.loadCalls())
}

func TestSettlementLowBalance_NeedsAUserReaderAndServices(t *testing.T) {
	var nilSvc *BalanceNotifyService
	require.NotPanics(t, func() {
		nilSvc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
	})

	svc, settings := newBalanceNotifyServiceForTest()
	settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
	settings.data[SettingKeyBalanceLowNotifyThreshold] = "10"
	push := &settlementPushSpy{}
	svc.SetPushNotifier(push)
	require.NotPanics(t, func() {
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9)})
	}, "without a user reader the observer does nothing")
	require.Never(t, func() bool { return len(push.snapshot()) > 0 }, 100*time.Millisecond, 10*time.Millisecond)
}

// 同一次扣费从「逐请求」改成「按 flush 合并」之后，提醒次数不能变多：
// 一个把用户压到阈值以下的 flush 合并了 200 个请求，也只提醒一次。
func TestSettlementLowBalance_CoalescedRequestsAlertOnce(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1)
	r := settled(1, 10.2, 9.0)
	r.EventCount = 200
	f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
	f.pushed(t, 1, 1)
	f.neverPushedMore(t, 1, 1)
}

type countingSettingRepoStub struct {
	*mockSettingRepo
	getMultipleCalls atomic.Int64
	blockGetMultiple chan struct{}
	onGetMultiple    func()
}

func (s *countingSettingRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	s.getMultipleCalls.Add(1)
	if s.onGetMultiple != nil {
		s.onGetMultiple()
	}
	if s.blockGetMultiple != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.blockGetMultiple:
		}
	}
	return s.mockSettingRepo.GetMultiple(ctx, keys)
}

type blockingUserReaderStub struct {
	entered chan struct{}
	calls   atomic.Int64
}

func (r *blockingUserReaderStub) GetByID(ctx context.Context, _ int64) (*User, error) {
	if r.calls.Add(1) == 1 && r.entered != nil {
		close(r.entered)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSettlementLowBalance_LoadsGlobalConfigOncePerBatch(t *testing.T) {
	base := newMockSettingRepo()
	base.data[SettingKeyBalanceLowNotifyEnabled] = "true"
	base.data[SettingKeyBalanceLowNotifyThreshold] = "10"
	settings := &countingSettingRepoStub{mockSettingRepo: base}
	users := &settlementUserReaderStub{users: map[int64]*User{}}
	batch := make([]UsageBalanceSettlementResult, 0, 50)
	for id := int64(1); id <= 50; id++ {
		users.users[id] = &User{ID: id, Username: "u", Status: StatusActive, BalanceNotifyEnabled: true}
		if id == 25 {
			batch = append(batch, settled(id, 11, 9))
		} else {
			batch = append(batch, settled(id, 100, 99))
		}
	}
	push := &settlementPushSpy{}
	svc := NewBalanceNotifyService(NewEmailService(settings, nil), settings, nil)
	svc.SetPushNotifier(push)
	svc.SetUserReader(users)

	// Empty batch must not query settings at all.
	svc.ObserveBalanceSettlements(context.Background(), nil)
	require.Zero(t, settings.getMultipleCalls.Load())

	// 50 users in one batch must load global settings exactly once, not 50 times.
	svc.ObserveBalanceSettlements(context.Background(), batch)
	require.Equal(t, int64(1), settings.getMultipleCalls.Load())
	require.Equal(t, 1, users.loadCalls())
	require.Eventually(t, func() bool { return push.forUser(25) == 1 }, 2*time.Second, 5*time.Millisecond)

	// Globally disabled: one settings read, zero user reads.
	base.data[SettingKeyBalanceLowNotifyEnabled] = "false"
	svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(1, 11, 9), settled(2, 11, 9)})
	require.Equal(t, int64(2), settings.getMultipleCalls.Load())
	require.Equal(t, 1, users.loadCalls())
}

func TestSettlementLowBalance_CancelStopsSlowSettingsAndUserLookupsPromptly(t *testing.T) {
	t.Run("cancelling ctx unblocks slow settingRepo lookup", func(t *testing.T) {
		entered := make(chan struct{})
		base := newMockSettingRepo()
		base.data[SettingKeyBalanceLowNotifyEnabled] = "true"
		base.data[SettingKeyBalanceLowNotifyThreshold] = "10"
		settings := &countingSettingRepoStub{
			mockSettingRepo:  base,
			blockGetMultiple: make(chan struct{}),
			onGetMultiple:    func() { close(entered) },
		}
		users := &settlementUserReaderStub{users: map[int64]*User{1: {ID: 1, Status: StatusActive, BalanceNotifyEnabled: true}}}
		svc := NewBalanceNotifyService(NewEmailService(settings, nil), settings, nil)
		svc.SetUserReader(users)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			svc.ObserveBalanceSettlements(ctx, []UsageBalanceSettlementResult{settled(1, 11, 9)})
		}()

		<-entered
		start := time.Now()
		cancel()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("ObserveBalanceSettlements did not exit promptly after ctx cancel during settings load")
		}
		require.Less(t, time.Since(start), 500*time.Millisecond)
		require.Zero(t, users.loadCalls())
	})

	t.Run("cancelling ctx unblocks slow userReader lookup and skips remaining users", func(t *testing.T) {
		svc, settings := newBalanceNotifyServiceForTest()
		settings.data[SettingKeyBalanceLowNotifyEnabled] = "true"
		settings.data[SettingKeyBalanceLowNotifyThreshold] = "10"
		reader := &blockingUserReaderStub{entered: make(chan struct{})}
		svc.SetUserReader(reader)

		batch := make([]UsageBalanceSettlementResult, 0, 20)
		for id := int64(1); id <= 20; id++ {
			batch = append(batch, settled(id, 11, 9))
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			svc.ObserveBalanceSettlements(ctx, batch)
		}()

		<-reader.entered
		start := time.Now()
		cancel()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("ObserveBalanceSettlements did not exit promptly after ctx cancel during user load")
		}
		require.Less(t, time.Since(start), 500*time.Millisecond)
		require.LessOrEqual(t, reader.calls.Load(), int64(settlementLowBalanceObserveConcurrency), "at most bounded concurrent workers may start before cancellation")
		require.Less(t, reader.calls.Load(), int64(len(batch)), "must skip remaining users after cancellation")
	})
}

func TestBalanceNotifyService_SetPushNotifierConcurrentWithAlerts(t *testing.T) {
	f := newSettlementNotifyFixture(t, 1, 2)
	pushA := &settlementPushSpy{}
	pushB := &settlementPushSpy{}

	var wg sync.WaitGroup
	start := make(chan struct{})

	wg.Add(3)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 200; i++ {
			f.svc.SetPushNotifier(pushA)
			f.svc.SetPushNotifier(nil)
			f.svc.SetPushNotifier(pushB)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 100; i++ {
			f.svc.CheckBalanceAfterDeduction(context.Background(), &User{
				ID:                   1,
				Username:             "u1",
				Status:               StatusActive,
				BalanceNotifyEnabled: true,
			}, 11, 2)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 100; i++ {
			f.advance(balanceLowRepeatEmailInterval + time.Second)
			f.svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{settled(2, 11, 9)})
		}
	}()

	close(start)
	wg.Wait()

	// Final steady state: setting pushA must deliver subsequent alerts cleanly.
	f.advance(balanceLowRepeatPushInterval + time.Second)
	f.svc.SetPushNotifier(pushA)
	before := pushA.forUser(1)
	f.svc.CheckBalanceAfterDeduction(context.Background(), &User{
		ID:                   1,
		Username:             "u1",
		Status:               StatusActive,
		BalanceNotifyEnabled: true,
	}, 11, 2)
	require.Eventually(t, func() bool { return pushA.forUser(1) > before }, 2*time.Second, 5*time.Millisecond)
}
