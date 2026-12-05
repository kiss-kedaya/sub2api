package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// 合并结算模式下的低余额提醒。
//
// 合并结算让请求的计费事务不再返回扣费后的余额（NewBalance=nil），请求路径只剩请求开始时
// 的鉴权快照可用：快照最长可滞后数分钟，用它判断既可能重复误报也可能漏掉实时余额。
//
// 这里改由结算 worker 触发：每次结算 flush 的 UPDATE ... RETURNING 同时给出该用户结算后的
// 余额（NewBalance）、本次合并扣掉的总额（Amount）以及提醒偏好（开关/阈值/类型/累计充值/Bark）。
// 只要本次 flush 有实际扣费（Amount > 0）且余额达到或低于用户提醒阈值（NewBalance <= threshold），
// 邮件与 Bark 均按跨节点 1 分钟冷却持续提醒实时余额；用户充值回到阈值以上或停止消耗后立即停止。

const (
	// settlementLowBalanceCooldownMaxEntries 超过这个条目数时清理已过期的冷却记录，
	// 让冷却表的大小与最近一分钟被提醒过的活跃低余额用户数同阶，不会随时间无界增长。
	settlementLowBalanceCooldownMaxEntries = 4096
	// settlementLowBalanceLoadTimeout 限制一次提醒里读设置/读用户（含重试）的总耗时。
	settlementLowBalanceLoadTimeout = 3 * time.Second
	// settlementLowBalanceLoadAttempts 是读用户取收件人的最多尝试次数，避免瞬时读库失败丢掉提醒。
	settlementLowBalanceLoadAttempts = 3
	// settlementLowBalanceLoadBackoff 是重试间隔的基数（第 n 次重试前等 n 倍）。
	settlementLowBalanceLoadBackoff = 150 * time.Millisecond
)

// balanceNotifyUserReader 是提醒服务取完整用户（收件人、用户名）所需的最小接口。
type balanceNotifyUserReader interface {
	GetByID(ctx context.Context, id int64) (*User, error)
}

// SetUserReader 注入读取用户的仓储。合并结算的低余额提醒只在真的穿越阈值时才读一次用户；
// 未注入时结算观察者什么也不做。
func (s *BalanceNotifyService) SetUserReader(reader balanceNotifyUserReader) {
	s.userReader = reader
}

// settlementAlertTracker 是按用户的提醒冷却表。
type settlementAlertTracker struct {
	mu sync.Mutex
	at map[int64]time.Time
}

// claim 在冷却期外登记一次提醒并返回 true；冷却期内返回 false。
func (t *settlementAlertTracker) claim(userID int64, now time.Time, cooldown time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.at[userID]; ok && now.Sub(last) < cooldown {
		return false
	}
	if t.at == nil {
		t.at = make(map[int64]time.Time)
	}
	if len(t.at) >= settlementLowBalanceCooldownMaxEntries {
		for id, last := range t.at {
			if now.Sub(last) >= cooldown {
				delete(t.at, id)
			}
		}
	}
	t.at[userID] = now
	return true
}

// release 撤销一次登记（提醒没能真正发出时，让下一次扣费仍有机会提醒）。
// 仅在记录的时间戳与本次登记一致时删除，避免慢路径回滚误删更新的冷却占位。
func (t *settlementAlertTracker) release(userID int64, claimedAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.at[userID]; ok && last.Equal(claimedAt) {
		delete(t.at, userID)
	}
}

// syncCooldown 将本地冷却截止点对齐到集群 Redis 剩余 TTL，避免跨节点命中冷却后本地窗口漂移。
func (t *settlementAlertTracker) syncCooldown(userID int64, claimedAt, now time.Time, cooldown, retryAfter time.Duration) {
	if retryAfter <= 0 {
		retryAfter = time.Second
	}
	if retryAfter > cooldown {
		retryAfter = cooldown
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.at[userID]; ok && last.Equal(claimedAt) {
		t.at[userID] = now.Add(retryAfter - cooldown)
	}
}

func (s *BalanceNotifyService) settlementNow() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// ObserveBalanceSettlements 实现 UsageBalanceSettlementObserver：对一次已提交的结算 flush
// 里的每个用户判断余额提醒：只要本次有实际扣费（Amount > 0）且结算后余额达到或低于提醒阈值
// （NewBalance <= threshold），邮件与 Bark 均按跨节点 1 分钟冷却持续提醒实时余额；用户充值
// 回到阈值以上后立即停止。
func (s *BalanceNotifyService) ObserveBalanceSettlements(ctx context.Context, results []UsageBalanceSettlementResult) {
	if s == nil || s.userReader == nil || (s.emailService == nil && s.getPushNotifier() == nil) || s.settingRepo == nil || len(results) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	hasCandidate := false
	for i := range results {
		if results[i].NotifyEnabled && results[i].Amount > 0 {
			hasCandidate = true
			break
		}
	}
	if !hasCandidate {
		return
	}
	cfgCtx, cancel := context.WithTimeout(ctx, settlementLowBalanceLoadTimeout)
	globalEnabled, globalThreshold, rechargeURL := s.getBalanceNotifyConfig(cfgCtx)
	cancel()
	if !globalEnabled || ctx.Err() != nil {
		return
	}
	var siteName string
	var siteNameLoaded bool
	for i := range results {
		if ctx.Err() != nil {
			return
		}
		s.observeSettledBalance(ctx, &results[i], globalThreshold, rechargeURL, &siteName, &siteNameLoaded)
	}
}

func (s *BalanceNotifyService) observeSettledBalance(
	ctx context.Context,
	r *UsageBalanceSettlementResult,
	globalThreshold float64,
	rechargeURL string,
	siteName *string,
	siteNameLoaded *bool,
) {
	if !r.NotifyEnabled || r.Amount <= 0 || (r.TeamID != nil && *r.TeamID > 0) {
		return
	}
	// 提醒偏好来自结算那条 UPDATE 的 RETURNING，全局设置已在批次入口读过一次，
	// 这里不需要任何额外的读库查询就能解析出有效阈值。
	probe := &User{
		ID:                         r.UserID,
		BalanceNotifyEnabled:       true,
		BalanceNotifyThreshold:     r.NotifyThreshold,
		BalanceNotifyThresholdType: r.NotifyThresholdType,
		TotalRecharged:             r.TotalRecharged,
	}
	threshold, ok := resolveUserEffectiveThresholdFromGlobal(probe, globalThreshold)
	if !ok {
		return
	}
	newBalance := r.NewBalance
	if newBalance > threshold {
		return
	}
	if ctx.Err() != nil {
		return
	}
	oldBalance := newBalance + r.Amount
	enteredOrCrossed := (oldBalance > threshold && newBalance <= threshold) || crossedDownward(oldBalance, newBalance, threshold)
	claimedAt := s.settlementNow()

	needEmail := s.claimLocalEmailCooldown(r.UserID, claimedAt)
	needPush := false
	if r.BarkNotifyEnabled || enteredOrCrossed {
		needPush = s.claimLocalPushCooldown(r.UserID, claimedAt)
	}
	if !needEmail && !needPush {
		return
	}

	// 仅需 Bark 推送且 RETURNING 已确认开启 Bark：无需再查一次用户表。
	if !needEmail && r.BarkNotifyEnabled {
		s.dispatchLowBalancePushAsync(r.UserID, newBalance, threshold, claimedAt)
		return
	}

	userCtx, cancel := context.WithTimeout(ctx, settlementLowBalanceLoadTimeout)
	defer cancel()

	user, err := s.loadAlertUser(userCtx, r.UserID)
	if err != nil {
		if needEmail {
			s.emailAlerts.release(r.UserID, claimedAt)
		}
		if needPush {
			if r.BarkNotifyEnabled {
				// Bark 不依赖完整用户记录，邮件查库瞬时失败时不阻塞手机推送。
				s.dispatchLowBalancePushAsync(r.UserID, newBalance, threshold, claimedAt)
			} else {
				s.pushAlerts.release(r.UserID, claimedAt)
			}
		}
		slog.Warn("settlement low balance alert skipped: user unavailable", "user_id", r.UserID, "error", err)
		return
	}
	if !user.BalanceNotifyEnabled || user.Balance > threshold {
		// 用户在这次 flush 之后刚把提醒关掉或已充值到阈值以上；未发出提醒时释放冷却槽。
		if needEmail {
			s.emailAlerts.release(r.UserID, claimedAt)
		}
		if needPush {
			s.pushAlerts.release(r.UserID, claimedAt)
		}
		return
	}
	if ctx.Err() != nil {
		if needEmail {
			s.emailAlerts.release(r.UserID, claimedAt)
		}
		if needPush {
			s.pushAlerts.release(r.UserID, claimedAt)
		}
		return
	}
	if needEmail && !*siteNameLoaded {
		*siteName = s.getSiteName(WithoutSubsiteTenant(userCtx))
		if ctx.Err() != nil {
			s.emailAlerts.release(r.UserID, claimedAt)
			if needPush {
				s.pushAlerts.release(r.UserID, claimedAt)
			}
			return
		}
		*siteNameLoaded = true
	}
	s.dispatchBalanceLowWithContext(userCtx, user, newBalance, threshold, *siteName, rechargeURL, needPush, needEmail, claimedAt, claimedAt)
}

// loadAlertUser 读取收件人所需的完整用户，瞬时失败时有限次重试。用户已不存在或上下文取消时不重试。
func (s *BalanceNotifyService) loadAlertUser(ctx context.Context, userID int64) (*User, error) {
	backoff := settlementLowBalanceLoadBackoff
	if s.loadRetryBackoff > 0 {
		backoff = s.loadRetryBackoff
	}
	var lastErr error
	for attempt := 0; attempt < settlementLowBalanceLoadAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, errors.Join(lastErr, ctx.Err())
		}
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, errors.Join(lastErr, ctx.Err())
			case <-timer.C:
			}
		}
		user, err := s.userReader.GetByID(ctx, userID)
		if err == nil && user != nil && user.ID == userID {
			return user, nil
		}
		if err == nil {
			err = ErrUserNotFound
		}
		lastErr = err
		if errors.Is(err, ErrUserNotFound) || ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}
