package service

import (
	"context"
	"time"
)

// ScheduledTestPlan represents a scheduled test plan domain model.
type ScheduledTestPlan struct {
	ID             int64  `json:"id"`
	AccountID      int64  `json:"account_id"`
	SubsiteID      *int64 `json:"subsite_id,omitempty"`
	GroupID        *int64 `json:"group_id,omitempty"`
	ModelID        string `json:"model_id"`
	PromptText     string `json:"prompt_text"`
	CronExpression string `json:"cron_expression"`
	Enabled        bool   `json:"enabled"`
	MaxResults     int    `json:"max_results"`
	AutoRecover    bool   `json:"auto_recover"`
	// QualityCheckEnabled opts the plan into the degradation visual review.
	// Plain plans keep the upstream scheduled-test behavior.
	QualityCheckEnabled bool               `json:"quality_check_enabled"`
	QualityProvider     string             `json:"quality_provider"`
	QualityConfig       ChanshuiConfig     `json:"quality_config"`
	ActiveAudit         *ChanshuiAuditView `json:"active_audit,omitempty"`
	LastRunAt           *time.Time         `json:"last_run_at"`
	NextRunAt           *time.Time         `json:"next_run_at"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
}

// ScheduledTestResult represents a single test execution result.
type ScheduledTestResult struct {
	ID           int64     `json:"id"`
	PlanID       int64     `json:"plan_id"`
	Status       string    `json:"status"`
	ResponseText string    `json:"response_text"`
	ErrorMessage string    `json:"error_message"`
	LatencyMs    int64     `json:"latency_ms"`
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
	CreatedAt    time.Time `json:"created_at"`
}

// ScheduledTestPlanRepository defines the data access interface for test plans.
type ScheduledTestPlanRepository interface {
	Create(ctx context.Context, plan *ScheduledTestPlan) (*ScheduledTestPlan, error)
	GetByID(ctx context.Context, id int64) (*ScheduledTestPlan, error)
	ListByAccountID(ctx context.Context, accountID int64) ([]*ScheduledTestPlan, error)
	ListDue(ctx context.Context, now time.Time) ([]*ScheduledTestPlan, error)
	Update(ctx context.Context, plan *ScheduledTestPlan) (*ScheduledTestPlan, error)
	Delete(ctx context.Context, id int64) error
	UpdateAfterRun(ctx context.Context, id int64, lastRunAt time.Time, nextRunAt time.Time) error
}

// ScheduledTestPlanSubsiteRepository extends ScheduledTestPlanRepository with
// subsite tenant quota counting and runner safety disable hooks.
type ScheduledTestPlanSubsiteRepository interface {
	CountBySubsite(ctx context.Context, subsiteID int64) (int, error)
	CountEnabledQualityBySubsite(ctx context.Context, subsiteID int64) (int, error)
	CountQualityByAccount(ctx context.Context, accountID int64) (int, error)
	DisablePlan(ctx context.Context, id int64) error
}

// ScheduledTestSubsiteQuotaLimits defines the per-subsite quota caps enforced
// atomically inside a serialized DB transaction.
type ScheduledTestSubsiteQuotaLimits struct {
	MaxPlans               int
	MaxEnabledQualityPlans int
	MaxQualityPerAccount   int
}

// ScheduledTestPlanSubsiteTxRepository serializes per-subsite quota checks and
// writes inside a single DB transaction (pg_advisory_xact_lock per subsite) so
// concurrent requests cannot bypass hard plan or quality-check quotas.
type ScheduledTestPlanSubsiteTxRepository interface {
	CreateSubsitePlanWithQuota(ctx context.Context, subsiteID int64, plan *ScheduledTestPlan, limits ScheduledTestSubsiteQuotaLimits) (*ScheduledTestPlan, error)
	UpdateSubsitePlanWithQuota(ctx context.Context, subsiteID int64, updated *ScheduledTestPlan, limits ScheduledTestSubsiteQuotaLimits) (*ScheduledTestPlan, error)
}

// ScheduledTestResultRepository defines the data access interface for test results.
type ScheduledTestResultRepository interface {
	Create(ctx context.Context, result *ScheduledTestResult) (*ScheduledTestResult, error)
	ListByPlanID(ctx context.Context, planID int64, limit int) ([]*ScheduledTestResult, error)
	PruneOldResults(ctx context.Context, planID int64, keepCount int) error
}
