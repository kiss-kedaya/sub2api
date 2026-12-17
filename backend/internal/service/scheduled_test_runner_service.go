package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
)

const (
	scheduledTestDefaultMaxWorkers = 10
	scheduledTestSubsiteMaxWorkers = 2
	disableScheduledTestRunnerEnv  = "SUB2API_DISABLE_SCHEDULED_TEST_RUNNER"
	// The runner is instantiated by every API/worker process. Keep the lock
	// longer than the five-minute execution context so a slow run cannot lose
	// leadership before its plans have finished.
	scheduledTestRunnerLeaderLockKey = "scheduled-test-runner"
	scheduledTestRunnerLeaderLockTTL = 10 * time.Minute
)

type subsiteAuditCreateDeferredCtxKey struct{}

func withSubsiteAuditCreateDeferred(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, subsiteAuditCreateDeferredCtxKey{}, true)
}

func isSubsiteAuditCreateDeferred(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(subsiteAuditCreateDeferredCtxKey{}).(bool)
	return v
}

// ScheduledTestRunnerService periodically scans due test plans and executes them.
type ScheduledTestRunnerService struct {
	planRepo       ScheduledTestPlanRepository
	scheduledSvc   *ScheduledTestService
	accountTestSvc *AccountTestService
	rateLimitSvc   *RateLimitService
	subsiteRepo    SubsiteRepository
	cfg            *config.Config
	chanshuiClient *http.Client

	// lockCache/db elect one process to execute each cron tick across all
	// instances. With no backend configured the existing single-instance/test
	// behavior remains ungated.
	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string
	// alignmentDelay is kept injectable so lock behavior can be tested without
	// waiting for the production ten-second alignment delay.
	alignmentDelay time.Duration

	cron      *cron.Cron
	startOnce sync.Once
	stopOnce  sync.Once
}

// NewScheduledTestRunnerService creates a new runner.
func NewScheduledTestRunnerService(
	planRepo ScheduledTestPlanRepository,
	scheduledSvc *ScheduledTestService,
	accountTestSvc *AccountTestService,
	rateLimitSvc *RateLimitService,
	cfg *config.Config,
) *ScheduledTestRunnerService {
	return &ScheduledTestRunnerService{
		planRepo:       planRepo,
		scheduledSvc:   scheduledSvc,
		accountTestSvc: accountTestSvc,
		rateLimitSvc:   rateLimitSvc,
		cfg:            cfg,
		instanceID:     uuid.NewString(),
		alignmentDelay: 10 * time.Second,
	}
}

// SetLeaderLock injects the shared lock backends used to coordinate scheduled
// tests across API and worker instances.
func (s *ScheduledTestRunnerService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

// SetSubsiteRepo injects the subsite repository so the runner can verify subsite
// active status before executing tenant-owned scheduled test plans.
func (s *ScheduledTestRunnerService) SetSubsiteRepo(subsiteRepo SubsiteRepository) {
	if s == nil {
		return
	}
	s.subsiteRepo = subsiteRepo
}

// Start begins the cron ticker (every minute).
func (s *ScheduledTestRunnerService) Start() {
	if s == nil {
		return
	}
	if parseDebugEnvBool(os.Getenv(disableScheduledTestRunnerEnv)) {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] disabled by %s", disableScheduledTestRunnerEnv)
		return
	}
	s.startOnce.Do(func() {
		loc := time.Local
		if s.cfg != nil {
			if parsed, err := time.LoadLocation(s.cfg.Timezone); err == nil && parsed != nil {
				loc = parsed
			}
		}

		c := cron.New(cron.WithParser(scheduledTestCronParser), cron.WithLocation(loc))
		_, err := c.AddFunc("* * * * *", func() { s.runScheduled() })
		if err != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] not started (invalid schedule): %v", err)
			return
		}
		s.cron = c
		s.cron.Start()
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] started (tick=every minute)")
	})
}

// Stop gracefully shuts down the cron scheduler.
func (s *ScheduledTestRunnerService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		if s.cron != nil {
			ctx := s.cron.Stop()
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
				logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] cron stop timed out")
			}
		}
	})
}

func (s *ScheduledTestRunnerService) runScheduled() {
	lockCtx, cancelLock := context.WithTimeout(context.Background(), 2*time.Second)
	release, acquired := s.tryAcquireLeaderLock(lockCtx)
	cancelLock()
	if !acquired {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] tick skipped: this instance is not leader")
		return
	}
	defer release()

	// Delay 10s so execution lands at ~:10 of each minute instead of :00.
	if s.alignmentDelay > 0 {
		time.Sleep(s.alignmentDelay)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	now := time.Now()
	plans, err := s.planRepo.ListDue(ctx, now)
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] ListDue error: %v", err)
		return
	}

	if len(plans) > 0 {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] found %d due plans", len(plans))
		s.executeDuePlans(ctx, plans)
	}
}

func (s *ScheduledTestRunnerService) executeDuePlans(ctx context.Context, plans []*ScheduledTestPlan) {
	var (
		mainPlans             []*ScheduledTestPlan
		subsitePlans          []*ScheduledTestPlan
		hasMainQualityPending bool
	)
	chanshuiRepo, hasChanshuiRepo := s.planRepo.(ScheduledChanshuiRepository)
	for _, plan := range plans {
		if plan == nil {
			continue
		}
		if plan.SubsiteID == nil {
			mainPlans = append(mainPlans, plan)
			if plan.QualityCheckEnabled && !isProbeQualityProvider(plan.QualityProvider) && !hasMainQualityPending {
				if !hasChanshuiRepo {
					hasMainQualityPending = true
				} else if state, err := chanshuiRepo.GetChanshuiAudit(ctx, plan.ID); err != nil || state == nil {
					// Only defer subsite audit creation when a due main-site quality plan
					// needs to submit a new audit (no active in-progress poll state).
					hasMainQualityPending = true
				}
			}
		} else {
			subsitePlans = append(subsitePlans, plan)
		}
	}

	mainSem := make(chan struct{}, scheduledTestDefaultMaxWorkers)
	subsiteSem := make(chan struct{}, scheduledTestSubsiteMaxWorkers)
	perSubsiteSems := make(map[int64]chan struct{})
	var wg sync.WaitGroup

	// Launch main-site plans first so main-site work always gets first access to workers and audit gate.
	for _, plan := range mainPlans {
		wg.Add(1)
		go func(p *ScheduledTestPlan) {
			defer wg.Done()
			mainSem <- struct{}{}
			defer func() { <-mainSem }()
			s.runOnePlan(ctx, p)
		}(plan)
	}

	subCtx := ctx
	if hasMainQualityPending {
		subCtx = withSubsiteAuditCreateDeferred(ctx)
	}
	for _, plan := range subsitePlans {
		subID := *plan.SubsiteID
		tenantSem, exists := perSubsiteSems[subID]
		if !exists {
			tenantSem = make(chan struct{}, 1)
			perSubsiteSems[subID] = tenantSem
		}
		wg.Add(1)
		go func(p *ScheduledTestPlan, tSem chan struct{}) {
			defer wg.Done()
			// Consistent acquisition order (per-subsite -> subsite lane -> global) avoids deadlocks
			// while capping subsites to at most 2 concurrent workers and 1 per subsite.
			tSem <- struct{}{}
			defer func() { <-tSem }()
			subsiteSem <- struct{}{}
			defer func() { <-subsiteSem }()
			mainSem <- struct{}{}
			defer func() { <-mainSem }()
			s.runOnePlan(subCtx, p)
		}(plan, tenantSem)
	}

	wg.Wait()
}

func (s *ScheduledTestRunnerService) tryAcquireLeaderLock(ctx context.Context) (func(), bool) {
	if s.lockCache == nil {
		return tryAcquireSingletonLeaderLock(ctx, nil, s.db, scheduledTestRunnerLeaderLockKey, s.instanceID, scheduledTestRunnerLeaderLockTTL)
	}
	// A peer may still hold Redis leadership when this instance loses Redis.
	// Switching lock backends would allow the same plan to run twice.
	acquired, err := s.lockCache.TryAcquireLeaderLock(ctx, scheduledTestRunnerLeaderLockKey, s.instanceID, scheduledTestRunnerLeaderLockTTL)
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] lock unavailable; skipping tick: %v", err)
		return nil, false
	}
	if !acquired {
		return nil, false
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.lockCache.ReleaseLeaderLock(releaseCtx, scheduledTestRunnerLeaderLockKey, s.instanceID)
	}, true
}

func (s *ScheduledTestRunnerService) disablePlanSafely(ctx context.Context, planID int64) {
	if subRepo, ok := s.planRepo.(ScheduledTestPlanSubsiteRepository); ok {
		if err := subRepo.DisablePlan(ctx, planID); err != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d auto-disable failed: %v", planID, err)
		}
	}
}

func (s *ScheduledTestRunnerService) advanceSkippedPlanNextRun(ctx context.Context, plan *ScheduledTestPlan, minDelay time.Duration) {
	if plan == nil || s.planRepo == nil {
		return
	}
	now := time.Now()
	nextRun := now.Add(minDelay)
	if computed, err := computeNextRun(plan.CronExpression, now); err == nil && computed.After(nextRun) {
		nextRun = computed
	}
	if repo, ok := s.planRepo.(ScheduledChanshuiRepository); ok {
		if err := repo.DeferChanshuiPlan(ctx, plan.ID, nextRun); err != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d defer skipped plan failed: %v", plan.ID, err)
		}
		return
	}
	lastRun := now
	if plan.LastRunAt != nil {
		lastRun = *plan.LastRunAt
	}
	if err := s.planRepo.UpdateAfterRun(ctx, plan.ID, lastRun, nextRun); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d advance skipped plan failed: %v", plan.ID, err)
	}
}

func (s *ScheduledTestRunnerService) runOnePlan(ctx context.Context, plan *ScheduledTestPlan) {
	if plan == nil {
		return
	}
	isSubsite := plan.SubsiteID != nil
	var account *Account

	if plan.SubsiteID != nil {
		if s.subsiteRepo != nil {
			sub, err := s.subsiteRepo.GetSubsiteByID(ctx, *plan.SubsiteID)
			if err != nil {
				if errors.Is(err, ErrSubsiteNotFound) {
					s.disablePlanSafely(ctx, plan.ID)
				} else {
					logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d subsite=%d lookup error: %v", plan.ID, *plan.SubsiteID, err)
				}
				return
			}
			if sub == nil {
				s.disablePlanSafely(ctx, plan.ID)
				return
			}
			if sub.Status == SubsiteStatusSuspended {
				// Preserve enabled plans across temporary subsite suspension so
				// reactivating the subsite automatically resumes monitoring.
				s.advanceSkippedPlanNextRun(ctx, plan, SubsiteScheduledTestMinPlainInterval)
				return
			}
			if sub.Status != SubsiteStatusActive {
				s.disablePlanSafely(ctx, plan.ID)
				return
			}
		}
		if s.accountTestSvc != nil && s.accountTestSvc.accountRepo != nil {
			acc, err := s.accountTestSvc.accountRepo.GetByID(ctx, plan.AccountID)
			if err != nil {
				if errors.Is(err, ErrAccountNotFound) {
					s.disablePlanSafely(ctx, plan.ID)
				} else {
					logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d account=%d lookup error: %v", plan.ID, plan.AccountID, err)
				}
				return
			}
			if acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != *plan.SubsiteID || acc.Type != AccountTypeAPIKey || acc.IsCredentialShadow() {
				s.disablePlanSafely(ctx, plan.ID)
				return
			}
			if acc.Status != StatusActive && (!plan.AutoRecover || plan.QualityCheckEnabled || acc.Status != StatusError) {
				// Advance next_run_at (or disable if permanently disabled) so dead/error
				// account plans never stay pinned at the head of ListDue LIMIT 100.
				if acc.Status == StatusDisabled || acc.Status == "inactive" {
					s.disablePlanSafely(ctx, plan.ID)
				} else {
					s.advanceSkippedPlanNextRun(ctx, plan, SubsiteScheduledTestMinPlainInterval)
				}
				return
			}
			account = acc
		}
	} else if !plan.QualityCheckEnabled && s.accountTestSvc != nil && s.accountTestSvc.accountRepo != nil {
		if acc, err := s.accountTestSvc.accountRepo.GetByID(ctx, plan.AccountID); err == nil && acc != nil && acc.SubsiteID != nil {
			isSubsite = true
			account = acc
		}
	}

	if isSubsite {
		ctx = WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(ctx))
	}

	if plan.QualityCheckEnabled {
		var (
			result *ScheduledTestResult
			wait   time.Duration
			err    error
		)
		if isProbeQualityProvider(plan.QualityProvider) {
			result, wait, err = s.runProbePlan(ctx, plan)
		} else {
			result, wait, err = s.runChanshuiPlan(ctx, plan)
		}
		if err != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d audit step failed: %v", plan.ID, err)
			return
		}
		if wait > 0 {
			if repo, ok := s.planRepo.(ScheduledChanshuiRepository); ok {
				if err := repo.DeferChanshuiPlan(ctx, plan.ID, time.Now().Add(wait)); err != nil {
					logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d audit defer failed", plan.ID)
				}
			}
			return
		}
		s.completePlanRun(ctx, plan, result)
		return
	}
	if s.accountTestSvc == nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d skipped: account test service unavailable", plan.ID)
		return
	}
	var (
		result *ScheduledTestResult
		err    error
	)
	if isSubsite {
		if account != nil {
			upstreamBase := resolveScheduledAccountUpstreamBaseURL(account, "auto")
			if upstreamBase != "" {
				if _, valErr := validateSubsiteScheduledUpstreamURL(ctx, upstreamBase); valErr != nil {
					now := time.Now()
					s.completePlanRun(ctx, plan, &ScheduledTestResult{
						Status:       "failed",
						ErrorMessage: valErr.Error(),
						StartedAt:    now,
						FinishedAt:   now,
					})
					return
				}
			}
		}
		result, err = s.accountTestSvc.RunTestBackgroundWithOptions(ctx, plan.AccountID, plan.ModelID, SubsiteScheduledTestDefaultPrompt, AccountTestOptions{GroupID: plan.GroupID})
	} else {
		// Plain plans keep the upstream behavior: the platform default test
		// prompt, no artwork generation.
		result, err = s.accountTestSvc.RunTestBackgroundWithOptions(ctx, plan.AccountID, plan.ModelID, "", AccountTestOptions{GroupID: plan.GroupID})
	}
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d RunTestBackground error: %v", plan.ID, err)
		return
	}

	s.completePlanRun(ctx, plan, result)
}

const scheduledTestFinalizeTimeout = 15 * time.Second

func (s *ScheduledTestRunnerService) completePlanRun(ctx context.Context, plan *ScheduledTestPlan, result *ScheduledTestResult) {
	// Persist and advance the plan even when the shared batch context expired
	// during execution, so a cancelled probe run still records its outcome.
	if ctx == nil {
		ctx = context.Background()
	}
	persistCtx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), scheduledTestFinalizeTimeout)
	defer cancelPersist()
	if err := s.scheduledSvc.SaveResult(persistCtx, plan.ID, plan.MaxResults, result); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d SaveResult error: %v", plan.ID, err)
	} else if result != nil {
		if plan.QualityCheckEnabled {
			if result.Status == "audit_pass" || result.Status == "audit_fail" {
				if s.accountTestSvc == nil {
					return
				}
				stateRepo, ok := s.accountTestSvc.accountRepo.(ScheduledChanshuiAccountState)
				if !ok {
					logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d conditional audit scheduling unavailable", plan.ID)
					return
				}
				if _, err := stateRepo.ApplyChanshuiQualityState(persistCtx, plan.AccountID, plan.ID, plan.UpdatedAt, result.Status == "audit_fail"); err != nil {
					logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d audit scheduling update failed", plan.ID)
					return
				}
			}
			if repo, ok := s.planRepo.(ScheduledChanshuiRepository); ok {
				if err := repo.SetChanshuiAudit(persistCtx, plan.ID, nil); err != nil {
					logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d audit state clear failed", plan.ID)
					return
				}
			}
		} else if result.Status == "success" && plan.AutoRecover && s.rateLimitSvc != nil {
			// Upstream parity for plain plans: a passing test clears recoverable
			// runtime state only when the plan opted into auto recovery.
			if _, err := s.rateLimitSvc.RecoverAccountAfterSuccessfulTest(persistCtx, plan.AccountID); err != nil {
				logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d auto-recover failed: %v", plan.ID, err)
			}
		}
	}

	now := time.Now()
	nextRun, err := computeNextRun(plan.CronExpression, now)
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d computeNextRun error: %v", plan.ID, err)
		return
	}
	if err := s.planRepo.UpdateAfterRun(persistCtx, plan.ID, now, nextRun); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d UpdateAfterRun error: %v", plan.ID, err)
	}
}
