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
// 邮件与推送（Bark/飞书/企微）按跨节点 30 分钟冷却（可全局上调，硬下限 30 分钟）持续提醒实时余额；
// 同时维护 1 分钟微美元消耗桶并按 60/30/20/10/5 分钟阶梯预警预计耗尽时间。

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
	// settlementLowBalanceObserveConcurrency 限制单次结算批内并发读库检查用户告警的协程上限，
	// 防止一批里多个慢 DB 查询串行阻塞整条 observeCh 导致后续批次被丢弃。
	settlementLowBalanceObserveConcurrency = 6
	// balanceNotifyNoEmailCacheTTL 缓存「无有效/可达邮箱」用户的负结果，避免每分钟重复查库。
	balanceNotifyNoEmailCacheTTL = 5 * time.Minute
	// balanceNotifyNoEmailCacheMaxEntries 限制负缓存进程内最大条目数，防止无界增长。
	balanceNotifyNoEmailCacheMaxEntries = 8192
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

// isInCooldown 只读检查用户当前是否处于冷却期内（不占用冷却槽）。
func (t *settlementAlertTracker) isInCooldown(userID int64, now time.Time, cooldown time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	last, ok := t.at[userID]
	return ok && now.Sub(last) < cooldown
}

// remaining 返回当前用户的剩余冷却时长（未在冷却内返回 0）。
func (t *settlementAlertTracker) remaining(userID int64, now time.Time, cooldown time.Duration) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	last, ok := t.at[userID]
	if !ok {
		return 0
	}
	rem := cooldown - now.Sub(last)
	if rem <= 0 {
		return 0
	}
	return rem
}

// balanceNotifyNoEmailCache 是「无有效/可达邮箱」的有界进程内负缓存。
type balanceNotifyNoEmailCache struct {
	mu      sync.RWMutex
	entries map[int64]time.Time
}

func (c *balanceNotifyNoEmailCache) has(userID int64, now time.Time) bool {
	c.mu.RLock()
	exp, ok := c.entries[userID]
	c.mu.RUnlock()
	return ok && now.Before(exp)
}

func (c *balanceNotifyNoEmailCache) mark(userID int64, now time.Time, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[int64]time.Time)
	}
	if _, exists := c.entries[userID]; !exists && len(c.entries) >= balanceNotifyNoEmailCacheMaxEntries {
		for id, exp := range c.entries {
			if !now.Before(exp) {
				delete(c.entries, id)
			}
		}
		for len(c.entries) >= balanceNotifyNoEmailCacheMaxEntries {
			var oldestID int64
			var oldestExp time.Time
			first := true
			for id, exp := range c.entries {
				if first || exp.Before(oldestExp) {
					oldestID = id
					oldestExp = exp
					first = false
				}
			}
			if first {
				break
			}
			delete(c.entries, oldestID)
		}
	}
	c.entries[userID] = now.Add(ttl)
}

func (c *balanceNotifyNoEmailCache) delete(userID int64) {
	c.mu.Lock()
	delete(c.entries, userID)
	c.mu.Unlock()
}

func (c *balanceNotifyNoEmailCache) clear() {
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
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
	if _, exists := t.at[userID]; !exists && len(t.at) >= settlementLowBalanceCooldownMaxEntries {
		for id, last := range t.at {
			if now.Sub(last) >= cooldown {
				delete(t.at, id)
			}
		}
		// Retain all active cooldown records when still at capacity instead of
		// evicting a user's active cooldown window and allowing premature duplicate sends.
		if len(t.at) >= settlementLowBalanceCooldownMaxEntries {
			return false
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

type settlementBatchSiteName struct {
	mu     sync.Mutex
	loaded bool
	value  string
}

func (b *settlementBatchSiteName) get(ctx context.Context, s *BalanceNotifyService) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded {
		return b.value, true
	}
	if ctx.Err() != nil {
		return "", false
	}
	name := s.getSiteName(WithoutSubsiteTenant(ctx))
	if ctx.Err() != nil {
		return "", false
	}
	b.value = name
	b.loaded = true
	return b.value, true
}

type settlementObserveTask struct {
	userID               int64
	newBalance           float64
	threshold            float64
	barkNotifyEnabled    bool
	webhookNotifyEnabled bool
	needEmail            bool
	needPush             bool
	claimedAt            time.Time
}

func (s *BalanceNotifyService) releaseClaimedSettlementTask(task settlementObserveTask) {
	if task.needEmail {
		s.emailAlerts.release(task.userID, task.claimedAt)
	}
	if task.needPush {
		s.pushAlerts.release(task.userID, task.claimedAt)
	}
}

// ObserveBalanceSettlements 实现 UsageBalanceSettlementObserver：对一次已提交的结算 flush
// 里的每个用户先通过单次 Redis Pipeline 记录 1m 微美元消耗分桶，再评估 60/30/20/10/5m 耗尽预警
// 与低于阈值提醒（邮件与 Bark/飞书/企微统一按跨节点 >=30 分钟冷却；同批触发 runway 时跳过并发 threshold_low）。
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
	burnDeltas := make(map[int64]int64)
	hasCandidate := false
	for i := range results {
		r := &results[i]
		if r.NotifyEnabled && r.Amount > 0 && (r.TeamID == nil || *r.TeamID <= 0) {
			hasCandidate = true
			if micro := usdToMicroUSD(r.Amount); micro > 0 {
				burnDeltas[r.UserID] += micro
			}
		}
	}
	if !hasCandidate {
		return
	}
	if len(burnDeltas) > 0 {
		s.recordBurnSpendsSync(ctx, burnDeltas, s.settlementNow())
	}
	cfgCtx, cancel := context.WithTimeout(ctx, settlementLowBalanceLoadTimeout)
	cfg := s.getBalanceNotifyRuntimeConfig(cfgCtx)
	cancel()
	if !cfg.Enabled || ctx.Err() != nil {
		return
	}

	var siteNameState settlementBatchSiteName
	runwayTriggered := make(map[int64]bool)
	if cfg.RunwayEnabled && s.getBurnRateCache() != nil {
		evalNow := s.settlementNow()
		for i := range results {
			if ctx.Err() != nil {
				return
			}
			r := &results[i]
			if !r.NotifyEnabled || r.Amount <= 0 || r.NewBalance <= 0 || (r.TeamID != nil && *r.TeamID > 0) {
				continue
			}
			if !r.BarkNotifyEnabled && !r.WebhookNotifyEnabled && s.emailService == nil {
				continue
			}
			probe := &User{
				ID:                         r.UserID,
				BalanceNotifyEnabled:       true,
				BalanceNotifyThreshold:     r.NotifyThreshold,
				BalanceNotifyThresholdType: r.NotifyThresholdType,
				TotalRecharged:             r.TotalRecharged,
			}
			effThr, ok := resolveUserEffectiveThresholdFromGlobal(probe, cfg.Threshold)
			belowThr := ok && r.NewBalance <= effThr
			// Throttle above-threshold runway evaluations to once per 15s per user so
			// high-traffic flushes never hammer GetByID + Redis HGETALL for healthy balances.
			if !belowThr && !s.runwayEvalTracker.claim(r.UserID, evalNow, 15*time.Second) {
				continue
			}
			userCtx, uCancel := context.WithTimeout(ctx, settlementLowBalanceLoadTimeout)
			user, err := s.loadAlertUser(userCtx, r.UserID)
			if err != nil || !isUserBalanceAlertEligible(user) || user.Balance <= 0 {
				uCancel()
				continue
			}
			var siteName string
			if s.emailService != nil {
				siteName, _ = siteNameState.get(userCtx, s)
			}
			fired := s.evaluateAndNotifyRunway(userCtx, user, user.Balance, cfg, siteName, nil)
			uCancel()
			if fired {
				runwayTriggered[r.UserID] = true
			}
		}
	}

	var dbTasks []settlementObserveTask
	for i := range results {
		if ctx.Err() != nil {
			for _, pending := range dbTasks {
				s.releaseClaimedSettlementTask(pending)
			}
			return
		}
		if runwayTriggered[results[i].UserID] {
			continue
		}
		if task, ok := s.prepareSettledBalanceTask(&results[i], cfg); ok {
			dbTasks = append(dbTasks, task)
		}
	}
	if len(dbTasks) == 0 {
		return
	}

	if len(dbTasks) == 1 {
		s.observeSettledBalanceTask(ctx, dbTasks[0], cfg, &siteNameState)
		return
	}

	concurrency := settlementLowBalanceObserveConcurrency
	if len(dbTasks) < concurrency {
		concurrency = len(dbTasks)
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i := range dbTasks {
		task := dbTasks[i]
		select {
		case <-ctx.Done():
			s.releaseClaimedSettlementTask(task)
			continue
		case sem <- struct{}{}:
		}
		if ctx.Err() != nil {
			<-sem
			s.releaseClaimedSettlementTask(task)
			continue
		}
		wg.Add(1)
		go func(t settlementObserveTask) {
			defer func() {
				<-sem
				wg.Done()
			}()
			s.observeSettledBalanceTask(ctx, t, cfg, &siteNameState)
		}(task)
	}
	wg.Wait()
}

func (s *BalanceNotifyService) prepareSettledBalanceTask(
	r *UsageBalanceSettlementResult,
	cfg balanceNotifyRuntimeConfig,
) (settlementObserveTask, bool) {
	if !r.NotifyEnabled || r.Amount <= 0 || (r.TeamID != nil && *r.TeamID > 0) {
		return settlementObserveTask{}, false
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
	threshold, ok := resolveUserEffectiveThresholdFromGlobal(probe, cfg.Threshold)
	if !ok {
		return settlementObserveTask{}, false
	}
	newBalance := r.NewBalance
	if newBalance > threshold {
		return settlementObserveTask{}, false
	}
	claimedAt := s.settlementNow()

	noEmailCached := s.noEmailCache.has(r.UserID, claimedAt)
	needEmail := false
	if !noEmailCached {
		needEmail = s.claimLocalEmailCooldownWith(r.UserID, claimedAt, cfg.Cooldown)
	}
	needPush := false
	// Only claim push cooldown when the user actually has Bark or a personal webhook enabled
	// so unconfigured users never trigger unnecessary hub_bark.go DB lookups.
	if r.BarkNotifyEnabled || r.WebhookNotifyEnabled {
		needPush = s.claimLocalPushCooldownWith(r.UserID, claimedAt, cfg.Cooldown)
	}
	if !needEmail && !needPush {
		return settlementObserveTask{}, false
	}

	// 仅在纯 Bark 模式（未配置邮件服务且未启用个人 Webhook 渠道）时保留免查库直推快捷路径；
	// 只要启用了邮件服务或个人 Webhook 渠道（飞书/企微），重复推送都必须先校验
	// 实时用户状态与余额，防止已停用/冻结/刚充值的用户因延迟结算收到陈旧余额推送。
	if s.emailService == nil && !needEmail && needPush && r.BarkNotifyEnabled && !r.WebhookNotifyEnabled {
		displayBalance := newBalance
		if displayBalance < 0 {
			displayBalance = 0
		}
		s.dispatchLowBalancePushAsyncWith(r.UserID, displayBalance, threshold, claimedAt, cfg.Cooldown)
		return settlementObserveTask{}, false
	}

	return settlementObserveTask{
		userID:               r.UserID,
		newBalance:           newBalance,
		threshold:            threshold,
		barkNotifyEnabled:    r.BarkNotifyEnabled,
		webhookNotifyEnabled: r.WebhookNotifyEnabled,
		needEmail:            needEmail,
		needPush:             needPush,
		claimedAt:            claimedAt,
	}, true
}

func (s *BalanceNotifyService) observeSettledBalanceTask(
	ctx context.Context,
	task settlementObserveTask,
	cfg balanceNotifyRuntimeConfig,
	siteNameState *settlementBatchSiteName,
) {
	if ctx.Err() != nil {
		s.releaseClaimedSettlementTask(task)
		return
	}
	userCtx, cancel := context.WithTimeout(ctx, settlementLowBalanceLoadTimeout)
	defer cancel()

	user, err := s.loadAlertUser(userCtx, task.userID)
	if err != nil {
		if task.needEmail {
			s.emailAlerts.release(task.userID, task.claimedAt)
		}
		if task.needPush {
			if task.barkNotifyEnabled && !task.webhookNotifyEnabled && !errors.Is(err, ErrUserNotFound) {
				// 纯 Bark 模式不依赖完整用户记录，邮件查库瞬时失败时不阻塞手机推送；
				// 启用个人 Webhook 渠道时必须通过实时用户校验，失败则释放冷却槽等待下次结算重试。
				displayBalance := task.newBalance
				if displayBalance < 0 {
					displayBalance = 0
				}
				s.dispatchLowBalancePushAsyncWith(task.userID, displayBalance, task.threshold, task.claimedAt, cfg.Cooldown)
			} else {
				s.pushAlerts.release(task.userID, task.claimedAt)
			}
		}
		slog.Warn("settlement low balance alert skipped: user unavailable", "user_id", task.userID, "error", err)
		return
	}
	liveThreshold, ok := resolveUserEffectiveThresholdFromGlobal(user, cfg.Threshold)
	if !isUserBalanceAlertEligible(user) || !ok || user.Balance > liveThreshold {
		// 用户在这次 flush 之后已停用/冻结余额/关闭提醒、调整阈值或已充值到阈值以上；未发出提醒时释放冷却槽。
		s.releaseClaimedSettlementTask(task)
		return
	}
	displayBalance := user.Balance
	if displayBalance < 0 {
		displayBalance = 0
	}
	if task.needEmail && s.isNoEmailCached(userCtx, user.ID, s.settlementNow()) {
		s.emailAlerts.release(task.userID, task.claimedAt)
		task.needEmail = false
	}
	if !task.needEmail && !task.needPush {
		return
	}
	if ctx.Err() != nil {
		s.releaseClaimedSettlementTask(task)
		return
	}
	s.dispatchBalanceLowWithContext(userCtx, user, displayBalance, liveThreshold, "", cfg.RechargeURL, task.needPush, task.needEmail, task.claimedAt, task.claimedAt, cfg.Cooldown)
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
