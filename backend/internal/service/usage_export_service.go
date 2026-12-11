package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usageexport"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

const (
	UsageExportScopeUser  = "user"
	UsageExportScopeAdmin = "admin"

	UsageExportFormatCSV  = "csv"
	UsageExportFormatXLSX = "xlsx"

	UsageExportStatusPending   = "pending"
	UsageExportStatusRunning   = "running"
	UsageExportStatusCompleted = "completed"
	UsageExportStatusFailed    = "failed"
	UsageExportStatusCanceled  = "canceled"
	UsageExportStatusExpired   = "expired"

	usageExportWorkerName           = "usage_export_worker"
	usageExportWorkerInterval       = 3 * time.Second
	usageExportHeartbeatInterval    = 30 * time.Second
	usageExportExpirySweepInterval  = 10 * time.Minute
	usageExportStaleHeartbeatCutoff = 3 * time.Minute
	usageExportFileTTL              = 24 * time.Hour
	usageExportJobTimeout           = 15 * time.Minute
	usageExportBatchSize            = 1000
	usageExportMaxConcurrency       = 2
	usageExportMaxListLimit         = 20

	usageExportMaxActiveUser  = 2
	usageExportMaxActiveAdmin = 3

	usageExportMaxRowsUser  = 100_000
	usageExportMaxRowsAdmin = 200_000
	usageExportMaxFileBytes = 64 << 20 // 64 MiB stored (gzipped CSV / zipped XLSX)
)

var (
	ErrUsageExportNotFound                 = infraerrors.NotFound("USAGE_EXPORT_NOT_FOUND", "export job not found")
	ErrUsageExportTaskLimitReached         = infraerrors.Conflict("USAGE_EXPORT_LIMIT_REACHED", "too many export jobs in progress; wait for an existing export to finish or cancel it first")
	ErrUsageExportInvalidFormat            = infraerrors.BadRequest("USAGE_EXPORT_INVALID_FORMAT", "format must be csv or xlsx")
	ErrUsageExportNotReady                 = infraerrors.Conflict("USAGE_EXPORT_NOT_READY", "export file is not ready for download")
	ErrUsageExportExpired                  = infraerrors.NotFound("USAGE_EXPORT_EXPIRED", "export file has expired; please create a new export")
	ErrUsageExportCancelNotAllowed         = infraerrors.Conflict("USAGE_EXPORT_CANCEL_NOT_ALLOWED", "only pending or running export jobs can be canceled")
	ErrUsageExportServiceUnavailable       = infraerrors.ServiceUnavailable("USAGE_EXPORT_UNAVAILABLE", "usage export service is temporarily unavailable")
	ErrUsageExportPersonalAPIKeyTeamForbid = infraerrors.Forbidden("PERSONAL_API_KEY_FORBIDDEN", "Personal API key cannot access team usage")
	ErrUsageExportTeamAccessRevoked        = infraerrors.Forbidden("TEAM_EXPORT_ACCESS_REVOKED", "team permission changed; no longer authorized to access this team export")
)

// UsageExportFilters is the JSON-persisted filter snapshot for an async export job.
type UsageExportFilters struct {
	UserID                         int64      `json:"user_id,omitempty"`
	TeamID                         *int64     `json:"team_id,omitempty"`
	PersonalOnly                   bool       `json:"personal_only,omitempty"`
	APIKeyID                       int64      `json:"api_key_id,omitempty"`
	AccountID                      int64      `json:"account_id,omitempty"`
	GroupID                        int64      `json:"group_id,omitempty"`
	RequestID                      string     `json:"request_id,omitempty"`
	ExcludeUpstreamRequestIDSearch bool       `json:"exclude_upstream_request_id_search,omitempty"`
	Model                          string     `json:"model,omitempty"`
	RequestType                    *int16     `json:"request_type,omitempty"`
	Stream                         *bool      `json:"stream,omitempty"`
	NativeCompactionV2             *bool      `json:"native_compaction_v2,omitempty"`
	BillingType                    *int8      `json:"billing_type,omitempty"`
	BillingMode                    string     `json:"billing_mode,omitempty"`
	UpstreamModelMismatch          *bool      `json:"upstream_model_mismatch,omitempty"`
	StartTime                      *time.Time `json:"start_time,omitempty"`
	EndTime                        *time.Time `json:"end_time,omitempty"`
	StartDateLabel                 string     `json:"start_date_label,omitempty"`
	EndDateLabel                   string     `json:"end_date_label,omitempty"`
	Timezone                       string     `json:"timezone,omitempty"`
	SortBy                         string     `json:"sort_by,omitempty"`
	SortOrder                      string     `json:"sort_order,omitempty"`
}

func (f UsageExportFilters) toUsageLogFilters(scope string) usagestats.UsageLogFilters {
	out := usagestats.UsageLogFilters{
		UserID:                         f.UserID,
		TeamID:                         f.TeamID,
		PersonalOnly:                   f.PersonalOnly,
		APIKeyID:                       f.APIKeyID,
		AccountID:                      f.AccountID,
		GroupID:                        f.GroupID,
		RequestID:                      f.RequestID,
		ExcludeUpstreamRequestIDSearch: f.ExcludeUpstreamRequestIDSearch,
		Model:                          f.Model,
		ModelFilterSource:              usagestats.ModelSourceRequested,
		RequestType:                    f.RequestType,
		Stream:                         f.Stream,
		NativeCompactionV2:             f.NativeCompactionV2,
		BillingType:                    f.BillingType,
		BillingMode:                    f.BillingMode,
		UpstreamModelMismatch:          f.UpstreamModelMismatch,
		StartTime:                      f.StartTime,
		EndTime:                        f.EndTime,
		CursorMode:                     true,
		CompactAssociations:            true,
		AccountNameOnly:                true,
	}
	if scope == UsageExportScopeUser {
		out.ExcludeUpstreamRequestIDSearch = true
		out.OmitAccountCost = true
		out.AccountID = 0
	}
	return out
}

// UsageExportJob models a row in usage_export_jobs.
type UsageExportJob struct {
	ID            int64              `json:"id"`
	Scope         string             `json:"scope"`
	ActorUserID   int64              `json:"actor_user_id"`
	SubsiteID     *int64             `json:"-"`
	Format        string             `json:"format"`
	Locale        string             `json:"locale"`
	Status        string             `json:"status"`
	Filters       UsageExportFilters `json:"filters"`
	TotalRows     int64              `json:"total_rows"`
	ProcessedRows int64              `json:"processed_rows"`
	Truncated     bool               `json:"truncated"`
	FileName      string             `json:"file_name"`
	ContentType   string             `json:"content_type"`
	FileSizeBytes int64              `json:"file_size_bytes"`
	ErrorMessage  string             `json:"error_message,omitempty"`
	WorkerID      string             `json:"-"`
	HeartbeatAt   *time.Time         `json:"-"`
	StartedAt     *time.Time         `json:"started_at,omitempty"`
	FinishedAt    *time.Time         `json:"finished_at,omitempty"`
	ExpiresAt     *time.Time         `json:"expires_at,omitempty"`
	CreatedAt     time.Time          `json:"created_at"`
	UpdatedAt     time.Time          `json:"updated_at"`
}

// UsageExportJobFile holds the stored export payload for download.
type UsageExportJobFile struct {
	Job        UsageExportJob
	Compressed bool
	RawSize    int64
	SHA256     string
	Data       []byte
}

// CreateUsageExportJobInput holds validated request parameters for creating an async export.
type CreateUsageExportJobInput struct {
	Scope       string
	ActorUserID int64
	SubsiteID   *int64
	Format      string
	Locale      string
	Filters     UsageExportFilters
}

// UsageExportAccessOptions specifies caller credential restrictions on export reads/mutations.
type UsageExportAccessOptions struct {
	ForbidTeamJobs bool
}

// UsageExportTeamAuthorizer revalidates live team membership/role for team-scoped exports.
type UsageExportTeamAuthorizer interface {
	ResolveTeamUsageScope(ctx context.Context, teamID, callerUserID int64) (*int64, error)
}

// UsageExportRepository persists async usage export jobs and their downloadable files.
type UsageExportRepository interface {
	CreateJobWithActiveCap(ctx context.Context, job *UsageExportJob, maxActive int) error
	ListJobsByActor(ctx context.Context, scope string, actorUserID int64, limit int, excludeTeamJobs bool) ([]UsageExportJob, error)
	GetJobByIDForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*UsageExportJob, error)
	GetJobFileForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*UsageExportJobFile, error)
	CancelJobForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*UsageExportJob, error)
	ClaimNextPendingJob(ctx context.Context, workerID string) (*UsageExportJob, error)
	UpdateJobProgress(ctx context.Context, id int64, processedRows int64) (stillRunning bool, err error)
	TouchJobHeartbeat(ctx context.Context, id int64, workerID string) (stillRunning bool, err error)
	CompleteJobWithFile(ctx context.Context, id int64, processedRows int64, truncated bool, fileSizeBytes int64, expiresAt time.Time, compressed bool, rawSize int64, sha256Hex string, data []byte) (completed bool, err error)
	FailJob(ctx context.Context, id int64, errMsg string) error
	RecoverStaleRunningJobs(ctx context.Context, heartbeatCutoff time.Time, reason string) (int64, error)
	ExpireCompletedJobs(ctx context.Context, now time.Time) (int64, error)
}

// UsageExportUsageReader abstracts UsageService.ListWithFilters for testability.
type UsageExportUsageReader interface {
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]UsageLog, *pagination.PaginationResult, error)
}

// UsageExportService orchestrates persistent async CSV/XLSX usage export jobs
// across stateless gateway replicas.
type UsageExportService struct {
	repo        UsageExportRepository
	usageReader UsageExportUsageReader
	teamAuth    UsageExportTeamAuthorizer
	timingWheel *TimingWheelService
	workerID    string

	sem            chan struct{}
	startOnce      sync.Once
	stopOnce       sync.Once
	lifecycleMu    sync.Mutex
	stopping       bool
	shutdownCtx    context.Context
	workersEnabled atomic.Bool
	wg             sync.WaitGroup

	workerCtx    context.Context
	workerCancel context.CancelFunc

	lastSweepUnix     atomic.Int64
	heartbeatInterval time.Duration
	maxRowsUser       int
	maxRowsAdmin      int
	maxFileBytes      int64
	fileTTL           time.Duration
	batchSize         int
}

// NewUsageExportService constructs a UsageExportService.
func NewUsageExportService(
	repo UsageExportRepository,
	usageService *UsageService,
	timingWheel *TimingWheelService,
) *UsageExportService {
	var reader UsageExportUsageReader
	if usageService != nil {
		reader = usageService
	}
	return NewUsageExportServiceWithReader(repo, reader, timingWheel)
}

// NewUsageExportServiceWithReader constructs a UsageExportService with a custom usage reader (used in tests).
func NewUsageExportServiceWithReader(
	repo UsageExportRepository,
	reader UsageExportUsageReader,
	timingWheel *TimingWheelService,
) *UsageExportService {
	host, _ := os.Hostname()
	if host == "" {
		host = "node"
	}
	workerID := fmt.Sprintf("%s-%d", host, os.Getpid())
	if len(workerID) > 64 {
		workerID = workerID[:64]
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &UsageExportService{
		repo:              repo,
		usageReader:       reader,
		timingWheel:       timingWheel,
		workerID:          workerID,
		sem:               make(chan struct{}, usageExportMaxConcurrency),
		workerCtx:         ctx,
		workerCancel:      cancel,
		heartbeatInterval: usageExportHeartbeatInterval,
		maxRowsUser:       usageExportMaxRowsUser,
		maxRowsAdmin:      usageExportMaxRowsAdmin,
		maxFileBytes:      usageExportMaxFileBytes,
		fileTTL:           usageExportFileTTL,
		batchSize:         usageExportBatchSize,
	}
}

// SetTeamAuthorizer attaches a live team permission checker used to revalidate
// team-scoped exports before background generation and file download.
func (s *UsageExportService) SetTeamAuthorizer(auth UsageExportTeamAuthorizer) {
	if s != nil {
		s.teamAuth = auth
	}
}

// Start enables local worker dispatch and schedules the recurring export worker on TimingWheelService.
// Replicas running with SUB2API_DISABLE_BACKGROUND_JOBS never call Start(), keeping CreateJob
// enabled while leaving queue claiming and file cleanup to the designated primary.
func (s *UsageExportService) Start() {
	if s == nil || s.repo == nil || s.usageReader == nil || s.timingWheel == nil {
		return
	}
	s.startOnce.Do(func() {
		s.lifecycleMu.Lock()
		if s.stopping {
			s.lifecycleMu.Unlock()
			return
		}
		s.workersEnabled.Store(true)
		s.lifecycleMu.Unlock()
		s.timingWheel.ScheduleRecurring(usageExportWorkerName, usageExportWorkerInterval, s.tick)
		logger.LegacyPrintf("service.usage_export", "[UsageExport] started (worker_id=%s concurrency=%d)", s.workerID, cap(s.sem))
	})
}

// Stop cancels in-flight workers and waits cleanly for shutdown.
func (s *UsageExportService) Stop() {
	s.StopWithContext(context.Background())
}

// StopWithContext cancels in-flight workers and waits up to ctx's deadline.
func (s *UsageExportService) StopWithContext(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.stopOnce.Do(func() {
		s.workersEnabled.Store(false)
		if s.timingWheel != nil {
			s.timingWheel.Cancel(usageExportWorkerName)
		}
		s.lifecycleMu.Lock()
		s.stopping = true
		s.shutdownCtx = ctx
		if s.workerCancel != nil {
			s.workerCancel()
		}
		s.lifecycleMu.Unlock()

		done := make(chan struct{})
		go func() {
			defer close(done)
			s.wg.Wait()
		}()
		select {
		case <-done:
		case <-ctx.Done():
			logger.LegacyPrintf("service.usage_export", "[UsageExport] shutdown deadline exceeded while waiting for export workers: %v", ctx.Err())
		}
	})
}

// CreateJob creates a persistent pending export job and kicks the worker immediately.
func (s *UsageExportService) CreateJob(ctx context.Context, in CreateUsageExportJobInput) (*UsageExportJob, error) {
	if s == nil || s.repo == nil || s.usageReader == nil {
		return nil, ErrUsageExportServiceUnavailable
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope != UsageExportScopeUser && scope != UsageExportScopeAdmin {
		return nil, infraerrors.BadRequest("USAGE_EXPORT_INVALID_SCOPE", "invalid export scope")
	}
	if in.ActorUserID <= 0 {
		return nil, infraerrors.Unauthorized("UNAUTHORIZED", "authentication required")
	}
	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format != UsageExportFormatCSV && format != UsageExportFormatXLSX {
		return nil, ErrUsageExportInvalidFormat
	}
	locale := normalizeExportLocale(in.Locale)
	fileName := buildUsageExportFileName(in.Filters, format)
	contentType := "text/csv; charset=utf-8"
	if format == UsageExportFormatXLSX {
		contentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	}

	filters := in.Filters
	filters.SortBy, filters.SortOrder = normalizeUsageExportSort(filters.SortBy, filters.SortOrder)
	if scope == UsageExportScopeUser {
		filters.ExcludeUpstreamRequestIDSearch = true
		filters.AccountID = 0
	}

	maxActive := usageExportMaxActiveUser
	if scope == UsageExportScopeAdmin {
		maxActive = usageExportMaxActiveAdmin
	}

	job := &UsageExportJob{
		Scope:       scope,
		ActorUserID: in.ActorUserID,
		SubsiteID:   in.SubsiteID,
		Format:      format,
		Locale:      locale,
		Status:      UsageExportStatusPending,
		Filters:     filters,
		FileName:    fileName,
		ContentType: contentType,
	}
	if err := s.repo.CreateJobWithActiveCap(ctx, job, maxActive); err != nil {
		return nil, err
	}

	// Kick background worker immediately so jobs start without waiting for the next 3s tick.
	s.tryDispatchWorker()
	return job, nil
}

// ListJobs returns recent export jobs owned by actorUserID within scope.
func (s *UsageExportService) ListJobs(ctx context.Context, scope string, actorUserID int64, limit int) ([]UsageExportJob, error) {
	return s.ListJobsWithOptions(ctx, scope, actorUserID, limit, UsageExportAccessOptions{})
}

// ListJobsWithOptions returns recent export jobs owned by actorUserID within scope,
// honoring credential restrictions such as excluding team jobs for personal API keys.
func (s *UsageExportService) ListJobsWithOptions(ctx context.Context, scope string, actorUserID int64, limit int, opts UsageExportAccessOptions) ([]UsageExportJob, error) {
	if s == nil || s.repo == nil {
		return nil, ErrUsageExportServiceUnavailable
	}
	if limit <= 0 || limit > usageExportMaxListLimit {
		limit = usageExportMaxListLimit
	}
	jobs, err := s.repo.ListJobsByActor(ctx, scope, actorUserID, limit, opts.ForbidTeamJobs)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for i := range jobs {
		if jobs[i].Status == UsageExportStatusCompleted && jobs[i].ExpiresAt != nil && !jobs[i].ExpiresAt.After(now) {
			jobs[i].Status = UsageExportStatusExpired
		}
	}
	return jobs, nil
}

// CancelJob cancels a pending or running export job owned by actorUserID.
func (s *UsageExportService) CancelJob(ctx context.Context, id int64, scope string, actorUserID int64) (*UsageExportJob, error) {
	return s.CancelJobWithOptions(ctx, id, scope, actorUserID, UsageExportAccessOptions{})
}

// CancelJobWithOptions cancels a pending or running export job while enforcing caller restrictions.
func (s *UsageExportService) CancelJobWithOptions(ctx context.Context, id int64, scope string, actorUserID int64, opts UsageExportAccessOptions) (*UsageExportJob, error) {
	if s == nil || s.repo == nil {
		return nil, ErrUsageExportServiceUnavailable
	}
	if id <= 0 {
		return nil, ErrUsageExportNotFound
	}
	if opts.ForbidTeamJobs {
		job, err := s.repo.GetJobByIDForActor(ctx, id, scope, actorUserID)
		if err != nil {
			return nil, err
		}
		if isTeamScopedExportJob(job) {
			return nil, ErrUsageExportPersonalAPIKeyTeamForbid
		}
	}
	return s.repo.CancelJobForActor(ctx, id, scope, actorUserID)
}

// GetDownloadFile loads a completed, unexpired export file owned by actorUserID.
func (s *UsageExportService) GetDownloadFile(ctx context.Context, id int64, scope string, actorUserID int64) (*UsageExportJobFile, error) {
	return s.GetDownloadFileWithOptions(ctx, id, scope, actorUserID, UsageExportAccessOptions{})
}

// GetDownloadFileWithOptions validates credential restrictions, live team entitlement,
// status, and expiration before reading the stored export payload.
func (s *UsageExportService) GetDownloadFileWithOptions(ctx context.Context, id int64, scope string, actorUserID int64, opts UsageExportAccessOptions) (*UsageExportJobFile, error) {
	if s == nil || s.repo == nil {
		return nil, ErrUsageExportServiceUnavailable
	}
	if id <= 0 {
		return nil, ErrUsageExportNotFound
	}
	job, err := s.repo.GetJobByIDForActor(ctx, id, scope, actorUserID)
	if err != nil {
		return nil, err
	}
	if opts.ForbidTeamJobs && isTeamScopedExportJob(job) {
		return nil, ErrUsageExportPersonalAPIKeyTeamForbid
	}
	if err := s.authorizeTeamExportScope(ctx, job); err != nil {
		return nil, err
	}
	if job.Status == UsageExportStatusExpired ||
		(job.ExpiresAt != nil && !job.ExpiresAt.After(time.Now())) {
		return nil, ErrUsageExportExpired
	}
	if job.Status != UsageExportStatusCompleted {
		return nil, ErrUsageExportNotReady
	}
	file, err := s.repo.GetJobFileForActor(ctx, id, scope, actorUserID)
	if err != nil {
		return nil, err
	}
	if file.Job.Status == UsageExportStatusExpired ||
		(file.Job.ExpiresAt != nil && !file.Job.ExpiresAt.After(time.Now())) {
		return nil, ErrUsageExportExpired
	}
	if file.Job.Status != UsageExportStatusCompleted {
		return nil, ErrUsageExportNotReady
	}
	if len(file.Data) == 0 {
		return nil, ErrUsageExportExpired
	}
	return file, nil
}

func isTeamScopedExportJob(job *UsageExportJob) bool {
	return job != nil && job.Filters.TeamID != nil && *job.Filters.TeamID > 0
}

func (s *UsageExportService) authorizeTeamExportScope(ctx context.Context, job *UsageExportJob) error {
	if job == nil || job.Scope != UsageExportScopeUser || !isTeamScopedExportJob(job) {
		return nil
	}
	if s.teamAuth == nil {
		return ErrUsageExportTeamAccessRevoked
	}
	onlyUID, err := s.teamAuth.ResolveTeamUsageScope(ctx, *job.Filters.TeamID, job.ActorUserID)
	if err != nil {
		return err
	}
	if onlyUID != nil && job.Filters.UserID != *onlyUID {
		return ErrUsageExportTeamAccessRevoked
	}
	return nil
}

func normalizeUsageExportSort(sortBy, sortOrder string) (string, string) {
	sb := strings.ToLower(strings.TrimSpace(sortBy))
	switch sb {
	case "created_at", "model", "id":
	default:
		sb = "created_at"
	}
	so := strings.ToLower(strings.TrimSpace(sortOrder))
	if so != "asc" {
		so = "desc"
	}
	return sb, so
}

func (s *UsageExportService) tick() {
	if s == nil || s.workerCtx.Err() != nil {
		return
	}
	now := time.Now()
	last := s.lastSweepUnix.Load()
	if now.Unix()-last >= int64(usageExportExpirySweepInterval.Seconds()) && s.lastSweepUnix.CompareAndSwap(last, now.Unix()) {
		sweepCtx, cancel := context.WithTimeout(s.workerCtx, 30*time.Second)
		if n, err := s.repo.RecoverStaleRunningJobs(sweepCtx, now.Add(-usageExportStaleHeartbeatCutoff), "Export interrupted by server restart; please retry"); err != nil {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] recover stale jobs failed: %v", err)
		} else if n > 0 {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] recovered %d stale running job(s)", n)
		}
		if n, err := s.repo.ExpireCompletedJobs(sweepCtx, now); err != nil {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] expire old jobs failed: %v", err)
		} else if n > 0 {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] expired %d completed export file(s)", n)
		}
		cancel()
	}
	s.tryDispatchWorker()
}

func (s *UsageExportService) tryDispatchWorker() {
	if s == nil || !s.workersEnabled.Load() {
		return
	}
	s.lifecycleMu.Lock()
	if s.stopping || s.workerCtx.Err() != nil {
		s.lifecycleMu.Unlock()
		return
	}
	select {
	case s.sem <- struct{}{}:
		s.wg.Add(1)
	default:
		// All worker slots are already busy draining pending jobs.
		s.lifecycleMu.Unlock()
		return
	}
	s.lifecycleMu.Unlock()

	go func() {
		defer s.wg.Done()
		defer func() { <-s.sem }()
		s.drainPendingLoop()
	}()
}

func (s *UsageExportService) drainPendingLoop() {
	for {
		if s.workerCtx.Err() != nil {
			return
		}
		claimCtx, cancel := context.WithTimeout(s.workerCtx, 10*time.Second)
		job, err := s.repo.ClaimNextPendingJob(claimCtx, s.workerID)
		cancel()
		if err != nil {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] claim pending job failed: %v", err)
			return
		}
		if job == nil {
			return
		}
		s.executeJob(job)
	}
}

// ProcessNextPendingForTest synchronously claims and executes at most one pending job (used in unit tests).
func (s *UsageExportService) ProcessNextPendingForTest(ctx context.Context) (bool, error) {
	job, err := s.repo.ClaimNextPendingJob(ctx, s.workerID)
	if err != nil || job == nil {
		return false, err
	}
	s.executeJob(job)
	return true, nil
}

func (s *UsageExportService) executeJob(job *UsageExportJob) {
	runCtx, cancel := context.WithTimeout(s.workerCtx, usageExportJobTimeout)
	defer cancel()

	var lostOwnership atomic.Bool
	hbInterval := s.heartbeatInterval
	if hbInterval <= 0 {
		hbInterval = usageExportHeartbeatInterval
	}
	hbCtx, stopHB := context.WithCancel(runCtx)
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				touchCtx, touchCancel := context.WithTimeout(hbCtx, 5*time.Second)
				stillRunning, err := s.repo.TouchJobHeartbeat(touchCtx, job.ID, s.workerID)
				touchCancel()
				if err != nil {
					if hbCtx.Err() == nil {
						logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d heartbeat failed: %v", job.ID, err)
					}
					continue
				}
				if !stillRunning {
					lostOwnership.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		stopHB()
		<-hbDone
	}()

	if err := s.authorizeTeamExportScope(runCtx, job); err != nil {
		s.handleTeamAuthError(job.ID, runCtx, lostOwnership.Load())
		return
	}

	maxRows := s.maxRowsUser
	if job.Scope == UsageExportScopeAdmin {
		maxRows = s.maxRowsAdmin
	}
	if maxRows <= 0 {
		maxRows = usageExportMaxRowsUser
	}
	batchSize := s.batchSize
	if batchSize <= 0 {
		batchSize = usageExportBatchSize
	}

	writer, err := usageexport.NewWriter(job.Format, s.maxFileBytes)
	if err != nil {
		s.failJobSafe(job.ID, "Unsupported export format")
		return
	}
	if err := writer.WriteHeader(usageExportHeaders(job.Scope, job.Locale)); err != nil {
		s.failJobSafe(job.ID, "Failed to initialize export file")
		return
	}

	loc := resolveExportLocation(job.Filters.Timezone)
	sortBy, sortOrder := normalizeUsageExportSort(job.Filters.SortBy, job.Filters.SortOrder)
	filters := job.Filters.toUsageLogFilters(job.Scope)
	var cursor *usagestats.UsageLogCursor
	var processed int64
	truncated := false

	for {
		if runCtx.Err() != nil {
			s.handleRunInterruption(job.ID, runCtx, lostOwnership.Load())
			return
		}
		if err := s.authorizeTeamExportScope(runCtx, job); err != nil {
			s.handleTeamAuthError(job.ID, runCtx, lostOwnership.Load())
			return
		}

		filters.Cursor = cursor
		records, pageRes, err := s.usageReader.ListWithFilters(runCtx, pagination.PaginationParams{
			Page:      1,
			PageSize:  batchSize,
			SortBy:    sortBy,
			SortOrder: sortOrder,
		}, filters)
		if err != nil {
			if lostOwnership.Load() || runCtx.Err() != nil {
				s.handleRunInterruption(job.ID, runCtx, lostOwnership.Load())
				return
			}
			logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d query failed: %v", job.ID, err)
			s.failJobSafe(job.ID, "Failed to query usage records; please retry")
			return
		}

		for i := range records {
			if processed >= int64(maxRows) {
				truncated = true
				break
			}
			row := formatUsageExportRow(job.Scope, job.Locale, loc, &records[i])
			if err := writer.WriteRow(row); err != nil {
				if errors.Is(err, usageexport.ErrOutputLimitExceeded) {
					s.failJobSafe(job.ID, "Export file exceeds 64MB limit; please narrow the date range or filters")
					return
				}
				logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d write row failed: %v", job.ID, err)
				s.failJobSafe(job.ID, "Failed to write export row")
				return
			}
			processed++
		}

		stillRunning, progErr := s.repo.UpdateJobProgress(runCtx, job.ID, processed)
		if progErr != nil {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d update progress failed: %v", job.ID, progErr)
		} else if !stillRunning {
			// Job was canceled concurrently; stop cleanly without saving output.
			return
		}

		if truncated {
			break
		}
		if pageRes == nil || !pageRes.HasMore || strings.TrimSpace(pageRes.NextCursor) == "" || len(records) == 0 {
			break
		}
		if processed >= int64(maxRows) {
			truncated = true
			break
		}
		nextCursor, parseErr := usagestats.ParseUsageLogCursor(pageRes.NextCursor, sortBy, sortOrder)
		if parseErr != nil {
			logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d cursor parse failed: %v", job.ID, parseErr)
			s.failJobSafe(job.ID, "Failed to paginate usage records; please retry")
			return
		}
		cursor = nextCursor
	}

	if runCtx.Err() != nil {
		s.handleRunInterruption(job.ID, runCtx, lostOwnership.Load())
		return
	}
	if err := s.authorizeTeamExportScope(runCtx, job); err != nil {
		s.handleTeamAuthError(job.ID, runCtx, lostOwnership.Load())
		return
	}

	out, err := writer.Close()
	if err != nil {
		if errors.Is(err, usageexport.ErrOutputLimitExceeded) {
			s.failJobSafe(job.ID, "Export file exceeds 64MB limit; please narrow the date range or filters")
			return
		}
		logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d finalize failed: %v", job.ID, err)
		s.failJobSafe(job.ID, "Failed to finalize export file")
		return
	}

	sum := sha256.Sum256(out.Data)
	shaHex := hex.EncodeToString(sum[:])
	ttl := s.fileTTL
	if ttl <= 0 {
		ttl = usageExportFileTTL
	}
	expiresAt := time.Now().UTC().Add(ttl)

	// Derive saveCtx from runCtx so file publication respects both the job deadline
	// and server shutdown cancellation while still capping DB commit time at 30s.
	saveCtx, saveCancel := context.WithTimeout(runCtx, 30*time.Second)
	defer saveCancel()
	if _, err := s.repo.CompleteJobWithFile(
		saveCtx,
		job.ID,
		processed,
		truncated,
		out.RawSize,
		expiresAt,
		out.Compressed,
		out.RawSize,
		shaHex,
		out.Data,
	); err != nil {
		if lostOwnership.Load() || runCtx.Err() != nil {
			s.handleRunInterruption(job.ID, runCtx, lostOwnership.Load())
			return
		}
		logger.LegacyPrintf("service.usage_export", "[UsageExport] job=%d save file failed: %v", job.ID, err)
		s.failJobSafe(job.ID, "Failed to store export file; please retry")
	}
}

func (s *UsageExportService) handleTeamAuthError(jobID int64, runCtx context.Context, lostOwnership bool) {
	if lostOwnership || runCtx.Err() != nil {
		s.handleRunInterruption(jobID, runCtx, lostOwnership)
		return
	}
	s.failJobSafe(jobID, "Team permission changed; export canceled")
}

func (s *UsageExportService) handleRunInterruption(jobID int64, runCtx context.Context, lostOwnership bool) {
	if lostOwnership {
		return
	}
	if s.workerCtx.Err() != nil {
		// Release the actor's active-job slot promptly during graceful shutdown using
		// the remaining shutdown deadline; stale-heartbeat recovery remains the fallback.
		s.failJobOnShutdown(jobID, "Export interrupted by server restart; please retry")
		return
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		s.failJobSafe(jobID, "Export timed out; please narrow the date range or filters")
	}
}

func (s *UsageExportService) failJobOnShutdown(jobID int64, msg string) {
	s.lifecycleMu.Lock()
	base := s.shutdownCtx
	s.lifecycleMu.Unlock()
	if base == nil {
		base = context.Background()
	}
	if base.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(base, 3*time.Second)
	defer cancel()
	if err := s.repo.FailJob(ctx, jobID, msg); err != nil {
		logger.LegacyPrintf("service.usage_export", "[UsageExport] mark interrupted job=%d failed error: %v", jobID, err)
	}
}

func (s *UsageExportService) failJobSafe(jobID int64, msg string) {
	if s.workerCtx.Err() != nil {
		s.failJobOnShutdown(jobID, msg)
		return
	}
	ctx, cancel := context.WithTimeout(s.workerCtx, 10*time.Second)
	defer cancel()
	if err := s.repo.FailJob(ctx, jobID, msg); err != nil {
		logger.LegacyPrintf("service.usage_export", "[UsageExport] mark job=%d failed error: %v", jobID, err)
	}
}

func normalizeExportLocale(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(v, "en") {
		return "en"
	}
	return "zh"
}

func resolveExportLocation(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return timezone.Location()
}

func buildUsageExportFileName(f UsageExportFilters, format string) string {
	startPart := strings.TrimSpace(f.StartDateLabel)
	endPart := strings.TrimSpace(f.EndDateLabel)
	if startPart == "" && f.StartTime != nil {
		startPart = f.StartTime.In(resolveExportLocation(f.Timezone)).Format("2006-01-02")
	}
	if endPart == "" && f.EndTime != nil {
		endPart = f.EndTime.In(resolveExportLocation(f.Timezone)).Format("2006-01-02")
	}
	var base string
	switch {
	case startPart != "" && endPart != "":
		base = fmt.Sprintf("usage_%s_to_%s", startPart, endPart)
	case startPart != "":
		base = fmt.Sprintf("usage_from_%s", startPart)
	case endPart != "":
		base = fmt.Sprintf("usage_until_%s", endPart)
	default:
		base = fmt.Sprintf("usage_%s", time.Now().Format("2006-01-02"))
	}
	ext := ".csv"
	if format == UsageExportFormatXLSX {
		ext = ".xlsx"
	}
	return sanitizeExportFileName(base) + ext
}

func sanitizeExportFileName(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			_, _ = b.WriteRune(r)
		case r == ':' || r == ' ' || r == '/':
			_ = b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "usage_export"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

func usageExportHeaders(scope, locale string) []string {
	if scope == UsageExportScopeAdmin {
		if locale == "en" {
			return []string{
				"Time", "User", "API Key", "Account",
				"Requested Model", "Sent Upstream Model", "Upstream Response Model", "Upstream Model Mismatch",
				"Requested Reasoning Effort", "Reasoning Effort", "Group",
				"Inbound Endpoint", "Upstream Endpoint", "Type",
				"Input Tokens", "Output Tokens", "Cache Read Tokens", "Cache Creation Tokens",
				"Input Cost", "Output Cost", "Cache Read Cost", "Cache Creation Cost",
				"Rate Multiplier", "Account Multiplier", "Original Cost", "User Billed", "Account Billed",
				"First Token (ms)", "Duration (ms)",
				"Request ID", "X-Request-Id", "X-Client-Request-Id", "Message ID", "Upstream Request ID",
				"User Agent", "IP Address",
			}
		}
		return []string{
			"时间", "用户", "API 密钥", "账号",
			"请求模型", "实际发往上游模型", "上游响应模型", "上游模型不一致",
			"请求推理强度", "推理强度", "分组",
			"入口端点", "上游端点", "类型",
			"输入 Token", "输出 Token", "缓存读取 Token", "缓存创建 Token",
			"输入费用", "输出费用", "缓存读取费用", "缓存创建费用",
			"倍率", "账号倍率", "原价", "实际扣费", "账号计费",
			"首字耗时 (ms)", "总耗时 (ms)",
			"请求 ID", "X-Request-Id", "X-Client-Request-Id", "Message ID", "上游请求 ID",
			"User Agent", "IP 地址",
		}
	}

	if locale == "en" {
		return []string{
			"Time", "API Key Name", "Model", "Reasoning Effort",
			"Inbound Endpoint", "IP Address", "Type", "Billing Mode",
			"Input Tokens", "Output Tokens", "Cache Read Tokens", "Cache Creation Tokens",
			"Rate Multiplier", "Billed Cost", "Original Cost",
			"First Token (ms)", "Duration (ms)",
			"X-Request-Id", "X-Client-Request-Id", "Message ID",
		}
	}
	return []string{
		"时间", "API 密钥名称", "模型", "推理强度",
		"入口端点", "IP 地址", "类型", "计费方式",
		"输入 Token", "输出 Token", "缓存读取 Token", "缓存创建 Token",
		"倍率", "实际扣费", "原价",
		"首字耗时 (ms)", "总耗时 (ms)",
		"X-Request-Id", "X-Client-Request-Id", "Message ID",
	}
}

func formatUsageExportRow(scope, locale string, loc *time.Location, log *UsageLog) []usageexport.Cell {
	timeStr := log.CreatedAt.In(loc).Format(time.RFC3339)
	reqModel := strings.TrimSpace(log.RequestedModel)
	if reqModel == "" {
		reqModel = log.Model
	}
	apiKeyName := ""
	if log.APIKey != nil {
		apiKeyName = log.APIKey.Name
	}

	if scope == UsageExportScopeAdmin {
		userEmail := ""
		if log.User != nil {
			userEmail = log.User.Email
		}
		accountName := ""
		if log.Account != nil {
			accountName = log.Account.Name
		}
		groupName := ""
		if log.Group != nil {
			groupName = log.Group.Name
		}
		upstreamModel := reqModel
		if log.UpstreamModel != nil && strings.TrimSpace(*log.UpstreamModel) != "" {
			upstreamModel = strings.TrimSpace(*log.UpstreamModel)
		}
		upstreamRespModel := exportDerefStr(log.UpstreamResponseModel)
		mismatchStr := ""
		if log.UpstreamModelMismatch != nil {
			if locale == "en" {
				if *log.UpstreamModelMismatch {
					mismatchStr = "Yes"
				} else {
					mismatchStr = "No"
				}
			} else {
				if *log.UpstreamModelMismatch {
					mismatchStr = "是"
				} else {
					mismatchStr = "否"
				}
			}
		}
		reqEffort := exportDerefStr(log.RequestedReasoningEffort)
		effEffort := exportDerefStr(log.ReasoningEffort)
		if reqEffort == "" {
			reqEffort = effEffort
		}
		if effEffort == "" {
			effEffort = reqEffort
		}
		accMult := 1.0
		if log.AccountRateMultiplier != nil {
			accMult = *log.AccountRateMultiplier
		}
		accBase := log.TotalCost
		if log.AccountStatsCost != nil {
			accBase = *log.AccountStatsCost
		}
		accBilled := accBase * accMult
		if math.IsNaN(accBilled) || math.IsInf(accBilled, 0) {
			accBilled = 0
		}

		return []usageexport.Cell{
			usageexport.TextCell(timeStr),
			usageexport.TextCell(userEmail),
			usageexport.TextCell(apiKeyName),
			usageexport.TextCell(accountName),
			usageexport.TextCell(reqModel),
			usageexport.TextCell(upstreamModel),
			usageexport.TextCell(upstreamRespModel),
			usageexport.TextCell(mismatchStr),
			usageexport.TextCell(reqEffort),
			usageexport.TextCell(effEffort),
			usageexport.TextCell(groupName),
			usageexport.TextCell(exportDerefStr(log.InboundEndpoint)),
			usageexport.TextCell(exportDerefStr(log.UpstreamEndpoint)),
			usageexport.TextCell(exportRequestTypeLabel(log, locale)),
			usageexport.IntCell(int64(log.InputTokens)),
			usageexport.IntCell(int64(log.OutputTokens)),
			usageexport.IntCell(int64(log.CacheReadTokens)),
			usageexport.IntCell(int64(log.CacheCreationTokens)),
			usageexport.FloatCell(log.InputCost, usageexport.StyleFixed6, 6),
			usageexport.FloatCell(log.OutputCost, usageexport.StyleFixed6, 6),
			usageexport.FloatCell(log.CacheReadCost, usageexport.StyleFixed6, 6),
			usageexport.FloatCell(log.CacheCreationCost, usageexport.StyleFixed6, 6),
			usageexport.FloatCell(log.RateMultiplier, usageexport.StyleDefault, -1),
			usageexport.FloatCell(accMult, usageexport.StyleDefault, -1),
			usageexport.FloatCell(log.TotalCost, usageexport.StyleFixed6, 6),
			usageexport.FloatCell(log.ActualCost, usageexport.StyleFixed6, 6),
			usageexport.FloatCell(accBilled, usageexport.StyleFixed6, 6),
			usageexport.OptionalIntCell(log.FirstTokenMs),
			usageexport.OptionalIntCell(log.DurationMs),
			usageexport.TextCell(log.RequestID),
			usageexport.TextCell(exportDerefStr(log.ResponseRequestID)),
			usageexport.TextCell(exportDerefStr(log.ClientRequestID)),
			usageexport.TextCell(exportDerefStr(log.ResponseMsgID)),
			usageexport.TextCell(exportDerefStr(log.UpstreamRequestID)),
			usageexport.TextCell(exportDerefStr(log.UserAgent)),
			usageexport.TextCell(exportDerefStr(log.IPAddress)),
		}
	}

	// User scope: strictly end-user visible columns only (zero internal/admin/reseller fields).
	userEffort := exportDerefStr(log.RequestedReasoningEffort)
	if userEffort == "" {
		userEffort = exportDerefStr(log.ReasoningEffort)
	}
	return []usageexport.Cell{
		usageexport.TextCell(timeStr),
		usageexport.TextCell(apiKeyName),
		usageexport.TextCell(reqModel),
		usageexport.TextCell(userEffort),
		usageexport.TextCell(exportDerefStr(log.InboundEndpoint)),
		usageexport.TextCell(exportDerefStr(log.IPAddress)),
		usageexport.TextCell(exportRequestTypeLabel(log, locale)),
		usageexport.TextCell(exportBillingModeLabel(log, locale)),
		usageexport.IntCell(int64(log.InputTokens)),
		usageexport.IntCell(int64(log.OutputTokens)),
		usageexport.IntCell(int64(log.CacheReadTokens)),
		usageexport.IntCell(int64(log.CacheCreationTokens)),
		usageexport.FloatCell(log.RateMultiplier, usageexport.StyleDefault, -1),
		usageexport.FloatCell(log.ActualCost, usageexport.StyleFixed8, 8),
		usageexport.FloatCell(log.TotalCost, usageexport.StyleFixed8, 8),
		usageexport.OptionalIntCell(log.FirstTokenMs),
		usageexport.OptionalIntCell(log.DurationMs),
		usageexport.TextCell(exportDerefStr(log.ResponseRequestID)),
		usageexport.TextCell(exportDerefStr(log.ClientRequestID)),
		usageexport.TextCell(exportDerefStr(log.ResponseMsgID)),
	}
}

func exportDerefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func exportRequestTypeLabel(log *UsageLog, locale string) string {
	rt := log.EffectiveRequestType()
	if locale == "en" {
		switch rt {
		case RequestTypeStream:
			return "Stream"
		case RequestTypeSync:
			return "Sync"
		case RequestTypeWSV2:
			return "WS v2"
		case RequestTypeCyberBlocked:
			return "Cyber Policy"
		case RequestTypeClaudeRefusal:
			return "Policy Refusal"
		case RequestTypeUpstreamZeroOutput:
			return "Upstream Zero Output"
		case RequestTypeLive:
			return "Live"
		default:
			return "Unknown"
		}
	}
	switch rt {
	case RequestTypeStream:
		return "流式"
	case RequestTypeSync:
		return "非流式"
	case RequestTypeWSV2:
		return "WS v2"
	case RequestTypeCyberBlocked:
		return "安全策略拦截"
	case RequestTypeClaudeRefusal:
		return "合规拒答"
	case RequestTypeUpstreamZeroOutput:
		return "上游零输出"
	case RequestTypeLive:
		return "进行中"
	default:
		return "未知"
	}
}

func exportBillingModeLabel(log *UsageLog, locale string) string {
	mode := ""
	if log.BillingMode != nil {
		mode = strings.ToLower(strings.TrimSpace(*log.BillingMode))
	}
	if mode == "" {
		if log.VideoCount > 0 {
			mode = string(BillingModeVideo)
		} else if log.ImageCount > 0 {
			mode = string(BillingModeImage)
		} else {
			mode = string(BillingModeToken)
		}
	}
	if locale == "en" {
		switch mode {
		case string(BillingModeImage):
			return "Image"
		case string(BillingModeVideo):
			return "Video"
		case string(BillingModePerRequest):
			return "Per Request"
		default:
			return "Token"
		}
	}
	switch mode {
	case string(BillingModeImage):
		return "按图计费"
	case string(BillingModeVideo):
		return "按视频计费"
	case string(BillingModePerRequest):
		return "按次计费"
	default:
		return "按 Token"
	}
}

// ParseUsageExportJobID parses a positive int64 job ID from URL params.
func ParseUsageExportJobID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrUsageExportNotFound
	}
	return id, nil
}
