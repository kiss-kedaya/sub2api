package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/robfig/cron/v3"
)

const (
	DefaultScheduledTestPrompt = "请生成可直接运行的单文件HTML，使用内联SVG绘制鹈鹕骑自行车的二维循环动画。画面以鹈鹕和自行车为主体，展示清晰的身体结构、踩踏动作和车轮转动，配合协调的背景、配色与层次。动画应流畅自然、衔接连续，并适配不同屏幕尺寸。动画必须用 CSS @keyframes 或 SMIL（animate/animateTransform）实现，不要使用 JavaScript 或 <script> 标签。禁止依赖外部资源，只输出完整HTML，不要代码围栏或解释文字。"
	DefaultScheduledTestCron   = "*/5 * * * *"
	maxScheduledTestPromptSize = 32 * 1024
)

var scheduledTestCronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ScheduledTestService provides CRUD operations for scheduled test plans and results.
type ScheduledTestService struct {
	planRepo      ScheduledTestPlanRepository
	resultRepo    ScheduledTestResultRepository
	pauseReleaser ScheduledChanshuiPauseReleaser
}

// NewScheduledTestService creates a new ScheduledTestService.
func NewScheduledTestService(
	planRepo ScheduledTestPlanRepository,
	resultRepo ScheduledTestResultRepository,
) *ScheduledTestService {
	return &ScheduledTestService{
		planRepo:   planRepo,
		resultRepo: resultRepo,
	}
}

// SetChanshuiPauseReleaser wires the account pause releaser used to clean up
// per-plan quality pauses when a quality plan is deleted, disabled, or switched off.
func (s *ScheduledTestService) SetChanshuiPauseReleaser(r ScheduledChanshuiPauseReleaser) {
	if s != nil {
		s.pauseReleaser = r
	}
}

func (s *ScheduledTestService) releasePlanQualityPause(ctx context.Context, accountID, planID int64) {
	if s == nil || s.pauseReleaser == nil || accountID <= 0 || planID <= 0 {
		return
	}
	if _, err := s.pauseReleaser.ReleaseChanshuiQualityPauseForPlan(ctx, accountID, planID); err != nil {
		logger.LegacyPrintf("service.scheduled_test", "[ScheduledTest] plan=%d account=%d quality pause release failed: %v", planID, accountID, err)
	}
}

// CreatePlan validates the cron expression, computes next_run_at, and persists the plan.
func (s *ScheduledTestService) CreatePlan(ctx context.Context, plan *ScheduledTestPlan) (*ScheduledTestPlan, error) {
	if err := normalizeScheduledTestPlan(plan); err != nil {
		return nil, err
	}
	nextRun, err := computeNextRun(plan.CronExpression, time.Now())
	if err != nil {
		return nil, fmt.Errorf("invalid cron expression: %w", err)
	}
	plan.NextRunAt = &nextRun

	if plan.MaxResults <= 0 {
		plan.MaxResults = 50
	}

	return s.planRepo.Create(ctx, plan)
}

// GetPlan retrieves a plan by ID.
func (s *ScheduledTestService) GetPlan(ctx context.Context, id int64) (*ScheduledTestPlan, error) {
	return s.planRepo.GetByID(ctx, id)
}

// ListPlansByAccount returns all plans for a given account.
func (s *ScheduledTestService) ListPlansByAccount(ctx context.Context, accountID int64) ([]*ScheduledTestPlan, error) {
	return s.planRepo.ListByAccountID(ctx, accountID)
}

// UpdatePlan validates cron and updates the plan.
func (s *ScheduledTestService) UpdatePlan(ctx context.Context, plan *ScheduledTestPlan) (*ScheduledTestPlan, error) {
	if err := normalizeScheduledTestPlan(plan); err != nil {
		return nil, err
	}
	if plan.MaxResults <= 0 {
		plan.MaxResults = 50
	}
	nextRun, err := computeNextRun(plan.CronExpression, time.Now())
	if err != nil {
		return nil, fmt.Errorf("invalid cron expression: %w", err)
	}
	plan.NextRunAt = &nextRun

	return s.planRepo.Update(ctx, plan)
}

func normalizeScheduledTestPlan(plan *ScheduledTestPlan) error {
	if plan == nil {
		return fmt.Errorf("scheduled test plan is required")
	}
	if plan.GroupID != nil && *plan.GroupID <= 0 {
		return fmt.Errorf("invalid group_id")
	}
	if err := normalizeScheduledQualityProvider(plan); err != nil {
		return err
	}
	plan.PromptText = strings.TrimSpace(plan.PromptText)
	if plan.PromptText == "" {
		plan.PromptText = DefaultScheduledTestPrompt
	}
	if len([]byte(plan.PromptText)) > maxScheduledTestPromptSize {
		return fmt.Errorf("scheduled test prompt is too long")
	}
	plan.CronExpression = strings.TrimSpace(plan.CronExpression)
	if plan.CronExpression == "" {
		plan.CronExpression = DefaultScheduledTestCron
	}
	return nil
}

// DeletePlan removes a plan and its results (via CASCADE).
func (s *ScheduledTestService) DeletePlan(ctx context.Context, id int64) error {
	return s.planRepo.Delete(ctx, id)
}

// ListResults returns the most recent results for a plan.
func (s *ScheduledTestService) ListResults(ctx context.Context, planID int64, limit int) ([]*ScheduledTestResult, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.resultRepo.ListByPlanID(ctx, planID, min(limit, 200))
}

// Polling reads only newly persisted results, avoiding repeated transfer of
// large HTML/artwork and audit evidence. Authorization remains in the handler.
func (s *ScheduledTestService) ListResultsAfter(ctx context.Context, planID int64, limit int, afterID int64) ([]*ScheduledTestResult, error) {
	if afterID <= 0 {
		return s.ListResults(ctx, planID, limit)
	}
	if limit <= 0 {
		limit = 50
	}
	if repo, ok := s.resultRepo.(interface {
		ListByPlanIDAfter(context.Context, int64, int, int64) ([]*ScheduledTestResult, error)
	}); ok {
		return repo.ListByPlanIDAfter(ctx, planID, min(limit, 200), afterID)
	}
	results, err := s.ListResults(ctx, planID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]*ScheduledTestResult, 0, len(results))
	for _, result := range results {
		if result != nil && result.ID > afterID {
			out = append(out, result)
		}
	}
	return out, nil
}

// SaveResult inserts a result and keeps at least the two records needed for
// consecutive-quality decisions, even when the display retention is one.
func (s *ScheduledTestService) SaveResult(ctx context.Context, planID int64, maxResults int, result *ScheduledTestResult) error {
	if result == nil {
		return fmt.Errorf("scheduled test result is required")
	}
	result.ID = 0
	result.PlanID = planID
	saved, err := s.resultRepo.Create(ctx, result)
	if err != nil {
		return err
	}
	if saved == nil || saved.ID <= 0 || saved.PlanID != planID {
		return fmt.Errorf("scheduled test result was not persisted")
	}
	*result = *saved
	return s.resultRepo.PruneOldResults(ctx, planID, max(maxResults, 2))
}

func computeNextRun(cronExpr string, from time.Time) (time.Time, error) {
	sched, err := scheduledTestCronParser.Parse(cronExpr)
	if err != nil {
		return time.Time{}, err
	}
	return sched.Next(from), nil
}
