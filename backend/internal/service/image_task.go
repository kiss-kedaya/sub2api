package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	ImageTaskStatusProcessing = "processing"
	ImageTaskStatusBilling    = "billing"
	ImageTaskStatusCompleted  = "completed"
	ImageTaskStatusFailed     = "failed"

	defaultImageTaskTTL              = 24 * time.Hour
	defaultImageTaskExecutionTimeout = 30 * time.Minute
	imageTaskCASMaxAttempts          = 3
)

var (
	ErrImageTaskNotFound       = infraerrors.New(http.StatusNotFound, "IMAGE_TASK_NOT_FOUND", "image task not found")
	ErrImageTaskForbidden      = infraerrors.New(http.StatusForbidden, "IMAGE_TASK_FORBIDDEN", "image task does not belong to this API key")
	ErrImageTaskUnavailable    = infraerrors.New(http.StatusServiceUnavailable, "IMAGE_TASK_UNAVAILABLE", "image task storage is unavailable")
	ErrImageStorageUnavailable = infraerrors.New(http.StatusServiceUnavailable, "IMAGE_STORAGE_UNAVAILABLE", "image storage unavailable")

	errImageTaskExpired = errors.New("image task expired")
)

type imageTaskRetryStateKey struct{}

type imageTaskPendingCommit struct {
	taskID         string
	claimToken     string
	next           *ImageTaskRecord
	allowCompleted bool
}

type imageTaskRetryState struct {
	pendingReleaseClaim string
	pendingCommit       *imageTaskPendingCommit
}

// ContextWithImageTaskRetryState attaches caller-scoped retry state so
// persistence retries can finish releasing an owned upload claim or committing
// an already-uploaded result without clearing another worker's claim or
// uploading twice.
func ContextWithImageTaskRetryState(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if imageTaskRetryStateFromContext(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, imageTaskRetryStateKey{}, &imageTaskRetryState{})
}

func imageTaskRetryStateFromContext(ctx context.Context) *imageTaskRetryState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(imageTaskRetryStateKey{}).(*imageTaskRetryState)
	return state
}

func imageTaskCASBackoff(attempt int) time.Duration {
	return 20 * time.Millisecond * time.Duration(1<<attempt)
}

func imageTaskSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ImageTaskRecord is the private Redis representation of an asynchronous image
// request. Ownership fields are intentionally omitted from the public view.
type ImageTaskRecord struct {
	ExecutionUntil int64 `json:"execution_until,omitempty"`
	// An upload claim is private. A reader sees processing until its owner
	// publishes a billing or terminal record. Never re-upload after a lost response.
	UploadClaim   string          `json:"upload_claim,omitempty"`
	UploadUntil   int64           `json:"upload_until,omitempty"`
	ID            string          `json:"id"`
	UserID        int64           `json:"user_id"`
	APIKeyID      int64           `json:"api_key_id"`
	Status        string          `json:"status"`
	HTTPStatus    int             `json:"http_status,omitempty"`
	Result        json.RawMessage `json:"result,omitempty"`
	PendingResult json.RawMessage `json:"pending_result,omitempty"`
	Error         json.RawMessage `json:"error,omitempty"`
	CreatedAt     int64           `json:"created_at"`
	CompletedAt   *int64          `json:"completed_at,omitempty"`
	ExpiresAt     int64           `json:"expires_at"`
}

// ImageTask is the API-safe task representation returned to callers.
type ImageTask struct {
	ID          string          `json:"id"`
	TaskID      string          `json:"task_id"`
	Object      string          `json:"object"`
	Status      string          `json:"status"`
	HTTPStatus  int             `json:"http_status,omitempty"`
	ImageURL    string          `json:"image_url,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       json.RawMessage `json:"error,omitempty"`
	CreatedAt   int64           `json:"created_at"`
	CompletedAt *int64          `json:"completed_at,omitempty"`
	ExpiresAt   int64           `json:"expires_at"`
}

type ImageTaskOwner struct {
	UserID   int64
	APIKeyID int64
}

type ImageTaskStore interface {
	// CompareAndSwap must not recreate an expired record. A zero ttl
	// preserves the existing retention during the upload claim.
	CompareAndSwap(ctx context.Context, before, after *ImageTaskRecord, ttl time.Duration) (bool, error)
	Save(ctx context.Context, task *ImageTaskRecord, ttl time.Duration) error
	Get(ctx context.Context, id string) (*ImageTaskRecord, error)
}

// ImageStorageResolver reports the currently effective object-storage binding.
// It exists so the async image feature can be switched on and off from the admin
// UI without a restart: the wiring below is fixed at startup, but the answer to
// "is object storage configured right now" is re-read (and cached) per call.
type ImageStorageResolver func() (uploader *ImageResultUploader, enabled bool)

type ImageTaskService struct {
	store            ImageTaskStore
	uploader         *ImageResultUploader
	enabled          bool
	resolve          ImageStorageResolver
	ttl              time.Duration
	executionTimeout time.Duration
}

func NewImageTaskService(store ImageTaskStore) *ImageTaskService {
	return NewImageTaskServiceWithOptions(store, defaultImageTaskTTL, defaultImageTaskExecutionTimeout)
}

func NewImageTaskServiceWithOptions(store ImageTaskStore, ttl, executionTimeout time.Duration) *ImageTaskService {
	if ttl <= 0 {
		ttl = defaultImageTaskTTL
	}
	if executionTimeout <= 0 {
		executionTimeout = defaultImageTaskExecutionTimeout
	}
	return &ImageTaskService{store: store, ttl: ttl, executionTimeout: executionTimeout}
}

// NewImageTaskServiceWithUploader 构造一个已启用的图片任务服务：结果会先经 uploader
// 转存到对象存储再落 Redis。uploader 为 nil 时不做转存（仅用于测试）。
func NewImageTaskServiceWithUploader(store ImageTaskStore, uploader *ImageResultUploader, ttl, executionTimeout time.Duration) *ImageTaskService {
	s := NewImageTaskServiceWithOptions(store, ttl, executionTimeout)
	s.uploader = uploader
	s.enabled = true
	return s
}

// NewImageTaskServiceWithResolver 构造一个由 resolver 决定启用状态的服务：
// 开关与凭证来自后台设置，保存后立即生效，无需重启。
func NewImageTaskServiceWithResolver(store ImageTaskStore, resolve ImageStorageResolver, ttl, executionTimeout time.Duration) *ImageTaskService {
	s := NewImageTaskServiceWithOptions(store, ttl, executionTimeout)
	s.resolve = resolve
	return s
}

// current 返回当前生效的 uploader 与启用状态。
// 注入了 resolver 时以 resolver 为准（后台设置可热切换），否则回落到构造时固定的值。
func (s *ImageTaskService) current() (*ImageResultUploader, bool) {
	if s == nil {
		return nil, false
	}
	if s.resolve != nil {
		return s.resolve()
	}
	return s.uploader, s.enabled
}

// Enabled 表示异步图片任务功能是否可用（总开关 + 凭证齐全）。
// 关闭时 handler 直接返回 404，不创建任务、不写 Redis。
func (s *ImageTaskService) Enabled() bool {
	if s == nil || s.store == nil {
		return false
	}
	_, enabled := s.current()
	return enabled
}

// Pollable 表示已创建的任务能否被查询。
// 比 Enabled 弱：只要 store 可用即可，从而在功能被关掉后仍能取回进行中的任务结果。
func (s *ImageTaskService) Pollable() bool {
	return s != nil && s.store != nil
}

func (s *ImageTaskService) storageReady() bool {
	if s == nil {
		return false
	}
	if s.resolve == nil {
		return true
	}
	uploader, enabled := s.current()
	return enabled && uploader != nil
}

// PrepareSettlement checks runtime storage availability and extends the private
// processing deadline before durable media billing starts, so a successful
// generation near ExecutionUntil is not timed out into 504 while billing runs.
func (s *ImageTaskService) PrepareSettlement(ctx context.Context, id string, window time.Duration) error {
	if s == nil || s.store == nil {
		return ErrImageTaskUnavailable
	}
	prepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for attempt := 0; attempt < imageTaskCASMaxAttempts; attempt++ {
		task, err := s.loadRecord(prepCtx, id)
		if err != nil {
			return err
		}
		if task.Status != ImageTaskStatusProcessing {
			return fmt.Errorf("image task %s cannot settle from status %s", id, task.Status)
		}
		if task.expired() {
			if timeoutErr := s.timeout(prepCtx, task); timeoutErr != nil {
				return timeoutErr
			}
			return fmt.Errorf("image task %s timed out", id)
		}
		if !s.storageReady() {
			if failErr := s.finish(prepCtx, task, ImageTaskStatusFailed, http.StatusServiceUnavailable, nil, imageTaskErrorJSON("api_error", "image storage unavailable")); failErr != nil {
				return failErr
			}
			return ErrImageStorageUnavailable
		}
		if task.UploadClaim != "" || window <= 0 {
			return nil
		}
		extended := time.Now().UTC().Add(window).UnixMilli()
		if extended <= task.ExecutionUntil {
			return nil
		}
		next := *task
		next.ExecutionUntil = extended
		ok, err := s.store.CompareAndSwap(prepCtx, task, &next, 0)
		if err != nil {
			if errors.Is(err, ErrImageTaskNotFound) {
				return ErrImageTaskNotFound
			}
			stored, getErr := s.loadRecord(prepCtx, id)
			if getErr == nil {
				if stored.Status != ImageTaskStatusProcessing {
					return fmt.Errorf("image task %s cannot settle from status %s", id, stored.Status)
				}
				if stored.ExecutionUntil >= extended {
					return nil
				}
			}
			if attempt == imageTaskCASMaxAttempts-1 {
				return imageTaskStoreError(err)
			}
			if sleepErr := imageTaskSleep(prepCtx, imageTaskCASBackoff(attempt)); sleepErr != nil {
				return imageTaskStoreError(err)
			}
			continue
		}
		if ok {
			return nil
		}
		if attempt == imageTaskCASMaxAttempts-1 {
			return fmt.Errorf("image task %s changed before settlement could start", id)
		}
	}
	return ErrImageTaskUnavailable
}

func (s *ImageTaskService) ExecutionTimeout() time.Duration {
	if s == nil || s.executionTimeout <= 0 {
		return defaultImageTaskExecutionTimeout
	}
	return s.executionTimeout
}

func (s *ImageTaskService) Create(ctx context.Context, owner ImageTaskOwner) (*ImageTask, error) {
	if s == nil || s.store == nil {
		return nil, ErrImageTaskUnavailable
	}
	now := time.Now().UTC()
	task := &ImageTaskRecord{
		ExecutionUntil: now.Add(s.ExecutionTimeout()).UnixMilli(),
		ID:             "imgtask_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		UserID:         owner.UserID,
		APIKeyID:       owner.APIKeyID,
		Status:         ImageTaskStatusProcessing,
		CreatedAt:      now.Unix(),
		ExpiresAt:      now.Add(s.ttl).Unix(),
	}
	if err := s.store.Save(ctx, task, s.ttl); err != nil {
		return nil, ErrImageTaskUnavailable.WithCause(err)
	}
	return imageTaskToPublic(task), nil
}

func (s *ImageTaskService) Get(ctx context.Context, owner ImageTaskOwner, id string) (*ImageTask, error) {
	if s == nil || s.store == nil {
		return nil, ErrImageTaskUnavailable
	}
	task, err := s.store.Get(ctx, strings.TrimSpace(id))
	if err != nil {
		if errors.Is(err, ErrImageTaskNotFound) {
			return nil, ErrImageTaskNotFound
		}
		return nil, ErrImageTaskUnavailable.WithCause(err)
	}
	if task.UserID != owner.UserID || task.APIKeyID != owner.APIKeyID {
		// Do not reveal whether a random task ID exists for another caller.
		return nil, ErrImageTaskNotFound
	}
	if task.expired() {
		// Time out abandoned work only after verifying ownership. This never
		// authorizes a retry, a refund or a second model execution.
		if err := s.timeout(ctx, task); err != nil {
			return nil, err
		}
		task, err = s.loadRecord(ctx, task.ID)
		if err != nil {
			return nil, err
		}
		if task.UserID != owner.UserID || task.APIKeyID != owner.APIKeyID {
			return nil, ErrImageTaskNotFound
		}
	}
	return imageTaskToPublic(task), nil
}

func (task *ImageTaskRecord) expired() bool {
	until := task.ExecutionUntil
	if task.UploadClaim != "" {
		until = task.UploadUntil
	}
	return task.Status == ImageTaskStatusProcessing && until > 0 && time.Now().UnixMilli() >= until
}

func (s *ImageTaskService) timeout(ctx context.Context, task *ImageTaskRecord) error {
	return s.finish(ctx, task, ImageTaskStatusFailed, http.StatusGatewayTimeout, nil, imageTaskErrorJSON("timeout_error", "image task timed out"))
}

func imageTaskStoreError(err error) error {
	if errors.Is(err, ErrImageTaskNotFound) {
		return ErrImageTaskNotFound
	}
	return ErrImageTaskUnavailable.WithCause(err)
}

func (s *ImageTaskService) pending(ctx context.Context, id string) (*ImageTaskRecord, error) {
	if s == nil || s.store == nil {
		return nil, ErrImageTaskUnavailable
	}
	task, err := s.loadRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.expired() {
		return nil, s.timeout(ctx, task)
	}
	if task.Status != ImageTaskStatusProcessing || task.UploadClaim != "" {
		return nil, nil
	}
	return task, nil
}

func (s *ImageTaskService) claimUpload(ctx context.Context, task *ImageTaskRecord) (*ImageTaskRecord, context.Context, context.CancelFunc, bool, error) {
	// Enforce the processing deadline at claim time so storage resolution
	// cannot silently replace an expired ExecutionUntil with a new UploadUntil.
	if task.expired() {
		return nil, nil, nil, false, errImageTaskExpired
	}
	// The native uploader uses deterministic object keys. Acquiring the
	// claim AFTER Rewrite would still let a losing worker replace bytes.
	claim := *task
	claim.UploadClaim = uuid.NewString()
	uploadCtx, cancel := context.WithTimeout(ctx, s.ExecutionTimeout())
	deadline, _ := uploadCtx.Deadline()
	claim.UploadUntil = deadline.UnixMilli()
	ok, err := s.store.CompareAndSwap(ctx, task, &claim, 0)
	if err != nil {
		// The reply may be lost after the claim applied. Reconcile with the stored token.
		stored, getErr := s.loadRecord(ctx, task.ID)
		if getErr != nil || stored.Status != ImageTaskStatusProcessing || stored.UploadClaim != claim.UploadClaim {
			cancel()
			return nil, nil, nil, false, imageTaskStoreError(err)
		}
		claim = *stored
		ok = true
	}
	if !ok {
		cancel()
		return nil, nil, nil, false, nil
	}
	return &claim, uploadCtx, cancel, true, nil
}

func (s *ImageTaskService) releaseClaimWithRetry(ctx context.Context, task *ImageTaskRecord) (bool, error) {
	relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer relCancel()
	current := task
	var lastErr error
	for attempt := 0; attempt < imageTaskCASMaxAttempts; attempt++ {
		cleared := *current
		cleared.UploadClaim = ""
		cleared.UploadUntil = 0
		released, relErr := s.store.CompareAndSwap(relCtx, current, &cleared, 0)
		if relErr == nil {
			return released, nil
		}
		if errors.Is(relErr, ErrImageTaskNotFound) {
			return false, ErrImageTaskNotFound
		}
		lastErr = relErr
		stored, getErr := s.loadRecord(relCtx, current.ID)
		if errors.Is(getErr, ErrImageTaskNotFound) {
			return false, ErrImageTaskNotFound
		}
		if getErr == nil {
			if stored.Status == ImageTaskStatusProcessing && stored.UploadClaim == "" {
				return true, nil
			}
			// Never clear a claim owned by another worker or overwrite a transitioned record.
			if stored.Status != ImageTaskStatusProcessing || stored.UploadClaim != task.UploadClaim {
				return false, nil
			}
			current = stored
		}
		if attempt == imageTaskCASMaxAttempts-1 {
			break
		}
		if sleepErr := imageTaskSleep(relCtx, imageTaskCASBackoff(attempt)); sleepErr != nil {
			return false, lastErr
		}
	}
	return false, lastErr
}

func imageTaskMatchesCommit(stored, intended *ImageTaskRecord) bool {
	if stored == nil || intended == nil {
		return false
	}
	return stored.Status == intended.Status &&
		stored.HTTPStatus == intended.HTTPStatus &&
		stored.UploadClaim == "" &&
		bytes.Equal(bytes.TrimSpace(stored.Result), bytes.TrimSpace(intended.Result)) &&
		bytes.Equal(bytes.TrimSpace(stored.PendingResult), bytes.TrimSpace(intended.PendingResult)) &&
		bytes.Equal(bytes.TrimSpace(stored.Error), bytes.TrimSpace(intended.Error))
}

func (s *ImageTaskService) commitWithRetry(ctx context.Context, task, next *ImageTaskRecord, allowCompleted bool) (bool, error) {
	current := task
	var lastErr error
	for attempt := 0; attempt < imageTaskCASMaxAttempts; attempt++ {
		ok, err := s.store.CompareAndSwap(ctx, current, next, s.ttl)
		if err == nil {
			return ok, nil
		}
		if errors.Is(err, ErrImageTaskNotFound) {
			return false, ErrImageTaskNotFound
		}
		lastErr = err
		stored, getErr := s.loadRecord(ctx, current.ID)
		if errors.Is(getErr, ErrImageTaskNotFound) {
			return false, ErrImageTaskNotFound
		}
		if getErr == nil {
			if imageTaskMatchesCommit(stored, next) || (allowCompleted && stored.Status == ImageTaskStatusCompleted) {
				return true, nil
			}
			if stored.Status != ImageTaskStatusProcessing || stored.UploadClaim != task.UploadClaim {
				return false, nil
			}
			if stored.expired() {
				_ = s.timeout(ctx, stored)
				return false, errImageTaskExpired
			}
			current = stored
		}
		if attempt == imageTaskCASMaxAttempts-1 {
			break
		}
		if sleepErr := imageTaskSleep(ctx, imageTaskCASBackoff(attempt)); sleepErr != nil {
			return false, lastErr
		}
	}
	return false, lastErr
}

func (s *ImageTaskService) retryPendingCommit(ctx context.Context, state *imageTaskRetryState, id string) (bool, error) {
	if state == nil || state.pendingCommit == nil || state.pendingCommit.taskID != id || state.pendingCommit.next == nil {
		return false, nil
	}
	pc := state.pendingCommit
	stored, err := s.loadRecord(ctx, id)
	if err != nil {
		if errors.Is(err, ErrImageTaskNotFound) {
			state.pendingCommit = nil
		}
		return true, err
	}
	if imageTaskMatchesCommit(stored, pc.next) || (pc.allowCompleted && stored.Status == ImageTaskStatusCompleted) {
		state.pendingCommit = nil
		return true, nil
	}
	if stored.Status != ImageTaskStatusProcessing || stored.UploadClaim != pc.claimToken {
		state.pendingCommit = nil
		if pc.allowCompleted {
			return true, fmt.Errorf("image task %s changed before billing could be staged", id)
		}
		return true, nil
	}
	if stored.expired() {
		state.pendingCommit = nil
		timeoutErr := s.timeout(ctx, stored)
		if pc.allowCompleted {
			if timeoutErr != nil {
				return true, timeoutErr
			}
			return true, fmt.Errorf("image task %s timed out", id)
		}
		return true, timeoutErr
	}
	next := *pc.next
	next.ExpiresAt = time.Now().UTC().Add(s.ttl).Unix()
	ok, err := s.commitWithRetry(ctx, stored, &next, pc.allowCompleted)
	if err != nil {
		if errors.Is(err, ErrImageTaskNotFound) {
			state.pendingCommit = nil
			return true, ErrImageTaskNotFound
		}
		if errors.Is(err, errImageTaskExpired) {
			state.pendingCommit = nil
			if pc.allowCompleted {
				return true, fmt.Errorf("image task %s timed out", id)
			}
			return true, nil
		}
		return true, imageTaskStoreError(err)
	}
	state.pendingCommit = nil
	if !ok && pc.allowCompleted {
		return true, fmt.Errorf("image task %s changed before billing could be staged", id)
	}
	return true, nil
}

func (s *ImageTaskService) finishWithRetry(ctx context.Context, task *ImageTaskRecord, status string, statusCode int, result, taskErr json.RawMessage) error {
	next := *task
	now := time.Now().UTC()
	completedAt := now.Unix()
	next.UploadClaim, next.UploadUntil, next.ExecutionUntil = "", 0, 0
	next.Status = status
	next.HTTPStatus = statusCode
	next.Result = result
	next.PendingResult = nil
	next.Error = taskErr
	next.CompletedAt = &completedAt
	next.ExpiresAt = now.Add(s.ttl).Unix()
	_, err := s.commitWithRetry(ctx, task, &next, false)
	if err != nil {
		if errors.Is(err, errImageTaskExpired) {
			return nil
		}
		if !errors.Is(err, ErrImageTaskNotFound) {
			if state := imageTaskRetryStateFromContext(ctx); state != nil {
				saved := next
				state.pendingCommit = &imageTaskPendingCommit{
					taskID:     task.ID,
					claimToken: task.UploadClaim,
					next:       &saved,
				}
			}
		}
		return imageTaskStoreError(err)
	}
	return nil
}

func (s *ImageTaskService) Complete(ctx context.Context, id string, statusCode int, result json.RawMessage) error {
	retryState := imageTaskRetryStateFromContext(ctx)
	if handled, err := s.retryPendingCommit(ctx, retryState, id); handled {
		return err
	}
	if !json.Valid(result) {
		return s.Fail(ctx, id, http.StatusBadGateway, imageTaskErrorJSON("api_error", "upstream returned a non-JSON image response"))
	}
	task, err := s.pending(ctx, id)
	if err != nil || task == nil {
		return err
	}
	uploader, enabled := s.current()
	if s.resolve != nil && (!enabled || uploader == nil) {
		return s.finish(ctx, task, ImageTaskStatusFailed, http.StatusServiceUnavailable, nil, imageTaskErrorJSON("api_error", "image storage unavailable"))
	}
	if uploader != nil {
		claim, uploadCtx, cancel, ok, err := s.claimUpload(ctx, task)
		if errors.Is(err, errImageTaskExpired) {
			return s.timeout(ctx, task)
		}
		if err != nil || !ok {
			return err
		}
		defer cancel()
		task = claim
		rewritten, err := uploader.Rewrite(uploadCtx, id, result)
		if err != nil {
			// 转存失败不回退存 base64，避免大 blob 撑爆 Redis：直接把任务标记为失败。
			logger.L().Error("image_task.offload_failed", zap.String("task_id", id))
			return s.finishWithRetry(ctx, task, ImageTaskStatusFailed, http.StatusBadGateway, nil, imageTaskErrorJSON("api_error", "failed to store generated image to object storage"))
		}
		if task.expired() {
			return s.timeout(ctx, task)
		}
		if firstImageTaskURL(rewritten) == "" {
			return s.finishWithRetry(ctx, task, ImageTaskStatusFailed, http.StatusBadGateway, nil, imageTaskErrorJSON("api_error", "image storage returned no image"))
		}
		result = rewritten
	}
	return s.finishWithRetry(ctx, task, ImageTaskStatusCompleted, statusCode, result, nil)
}

func (s *ImageTaskService) StageBilling(ctx context.Context, id string, statusCode int, result json.RawMessage) error {
	if s == nil || s.store == nil {
		return ErrImageTaskUnavailable
	}
	retryState := imageTaskRetryStateFromContext(ctx)
	if handled, err := s.retryPendingCommit(ctx, retryState, id); handled {
		return err
	}
	if retryState != nil && retryState.pendingReleaseClaim != "" {
		task, err := s.loadRecord(ctx, id)
		if err != nil {
			return err
		}
		if task.Status == ImageTaskStatusBilling || task.Status == ImageTaskStatusCompleted {
			retryState.pendingReleaseClaim = ""
			return nil
		}
		if task.Status != ImageTaskStatusProcessing {
			retryState.pendingReleaseClaim = ""
			return fmt.Errorf("image task %s cannot stage billing from status %s", id, task.Status)
		}
		if task.UploadClaim == retryState.pendingReleaseClaim {
			if task.expired() {
				retryState.pendingReleaseClaim = ""
				if timeoutErr := s.timeout(ctx, task); timeoutErr != nil {
					return timeoutErr
				}
				return fmt.Errorf("image task %s timed out", id)
			}
			released, relErr := s.releaseClaimWithRetry(ctx, task)
			if relErr != nil {
				logger.L().Error("image_task.billing_stage_claim_release_failed", zap.String("task_id", id), zap.Error(relErr))
				return fmt.Errorf("release upload claim: %w", relErr)
			}
			retryState.pendingReleaseClaim = ""
			if !released {
				logger.L().Error("image_task.billing_stage_claim_release_lost", zap.String("task_id", id))
				return fmt.Errorf("release upload claim: compare-and-swap lost")
			}
		} else {
			retryState.pendingReleaseClaim = ""
		}
	}
	task, err := s.loadRecord(ctx, id)
	if err != nil {
		return err
	}
	if task.Status == ImageTaskStatusBilling || task.Status == ImageTaskStatusCompleted {
		return nil
	}
	if task.Status != ImageTaskStatusProcessing {
		return fmt.Errorf("image task %s cannot stage billing from status %s", id, task.Status)
	}
	if task.expired() {
		if err := s.timeout(ctx, task); err != nil {
			return err
		}
		return fmt.Errorf("image task %s timed out", id)
	}
	if task.UploadClaim != "" {
		return nil
	}
	if !json.Valid(result) {
		return errors.New("upstream returned a non-JSON image response")
	}
	uploader, enabled := s.current()
	if s.resolve != nil && (!enabled || uploader == nil) {
		return s.finish(ctx, task, ImageTaskStatusFailed, http.StatusServiceUnavailable, nil, imageTaskErrorJSON("api_error", "image storage unavailable"))
	}
	if uploader != nil {
		claim, uploadCtx, cancel, ok, err := s.claimUpload(ctx, task)
		if errors.Is(err, errImageTaskExpired) {
			if timeoutErr := s.timeout(ctx, task); timeoutErr != nil {
				return timeoutErr
			}
			return fmt.Errorf("image task %s timed out", id)
		}
		if err != nil || !ok {
			return err
		}
		defer cancel()
		task = claim
		rewritten, err := uploader.Rewrite(uploadCtx, id, result)
		if err != nil {
			logger.L().Error("image_task.billing_stage_prepare_failed", zap.String("task_id", id))
			if task.expired() {
				if timeoutErr := s.timeout(ctx, task); timeoutErr != nil {
					return timeoutErr
				}
				return fmt.Errorf("image task %s timed out", id)
			}
			// Release the claim with a detached short timeout and bounded retry so
			// persistAsyncImageResult can retry transient failures without stranding
			// a durable-billed task in processing or clearing another worker's claim.
			released, relErr := s.releaseClaimWithRetry(ctx, task)
			if relErr != nil {
				if retryState != nil {
					retryState.pendingReleaseClaim = task.UploadClaim
				}
				logger.L().Error("image_task.billing_stage_claim_release_failed", zap.String("task_id", id), zap.Error(relErr))
				return fmt.Errorf("store generated image in object storage: %w (release upload claim: %w)", err, relErr)
			}
			if !released {
				logger.L().Error("image_task.billing_stage_claim_release_lost", zap.String("task_id", id))
				return fmt.Errorf("store generated image in object storage: %w (release upload claim: compare-and-swap lost)", err)
			}
			return fmt.Errorf("store generated image in object storage: %w", err)
		}
		if task.expired() {
			if timeoutErr := s.timeout(ctx, task); timeoutErr != nil {
				return timeoutErr
			}
			return fmt.Errorf("image task %s timed out", id)
		}
		if firstImageTaskURL(rewritten) == "" {
			return s.finishWithRetry(ctx, task, ImageTaskStatusFailed, http.StatusBadGateway, nil, imageTaskErrorJSON("api_error", "image storage returned no image"))
		}
		result = rewritten
	}
	next := *task
	next.UploadClaim, next.UploadUntil, next.ExecutionUntil = "", 0, 0
	next.Status = ImageTaskStatusBilling
	next.HTTPStatus = statusCode
	// Older readers publish Result regardless of status, so pending data must
	// live in a separate private field throughout a rolling upgrade.
	next.PendingResult = result
	next.Result = nil
	next.Error = nil
	next.CompletedAt = nil
	next.ExpiresAt = time.Now().UTC().Add(s.ttl).Unix()
	ok, err := s.commitWithRetry(ctx, task, &next, true)
	if err != nil {
		if errors.Is(err, errImageTaskExpired) {
			return fmt.Errorf("image task %s timed out", id)
		}
		if !errors.Is(err, ErrImageTaskNotFound) && retryState != nil {
			saved := next
			retryState.pendingCommit = &imageTaskPendingCommit{
				taskID:         id,
				claimToken:     task.UploadClaim,
				next:           &saved,
				allowCompleted: true,
			}
		}
		logger.L().Error("image_task.billing_stage_store_failed", zap.String("task_id", id), zap.Error(err))
		return imageTaskStoreError(err)
	}
	if !ok {
		logger.L().Warn("image_task.billing_stage_cas_lost", zap.String("task_id", id))
		return fmt.Errorf("image task %s changed before billing could be staged", id)
	}
	return nil
}

func (s *ImageTaskService) PublishBilled(ctx context.Context, id string) error {
	if s == nil || s.store == nil {
		return ErrImageTaskUnavailable
	}
	task, err := s.loadRecord(ctx, id)
	if err != nil {
		return err
	}
	if task.Status == ImageTaskStatusCompleted {
		return nil
	}
	if task.Status != ImageTaskStatusBilling {
		return fmt.Errorf("image task %s cannot publish from status %s", id, task.Status)
	}
	if !json.Valid(task.PendingResult) {
		return errors.New("image task pending result is unavailable")
	}
	next := *task
	now := time.Now().UTC()
	completedAt := now.Unix()
	next.UploadClaim, next.UploadUntil, next.ExecutionUntil = "", 0, 0
	next.Status = ImageTaskStatusCompleted
	next.Result = task.PendingResult
	next.PendingResult = nil
	next.CompletedAt = &completedAt
	next.ExpiresAt = now.Add(s.ttl).Unix()
	if _, err := s.store.CompareAndSwap(ctx, task, &next, s.ttl); err != nil {
		logger.L().Error("image_task.billing_publish_store_failed", zap.String("task_id", id), zap.Error(err))
		return imageTaskStoreError(err)
	}
	return nil
}

func (s *ImageTaskService) loadRecord(ctx context.Context, id string) (*ImageTaskRecord, error) {
	task, err := s.store.Get(ctx, strings.TrimSpace(id))
	if err != nil {
		return nil, imageTaskStoreError(err)
	}
	return task, nil
}

func (s *ImageTaskService) Fail(ctx context.Context, id string, statusCode int, taskErr json.RawMessage) error {
	task, err := s.pending(ctx, id)
	if task == nil || err != nil {
		return err
	}
	if !json.Valid(taskErr) {
		taskErr = imageTaskErrorJSON("api_error", "image generation failed")
	}
	return s.finish(ctx, task, ImageTaskStatusFailed, statusCode, nil, taskErr)
}

func (s *ImageTaskService) finish(ctx context.Context, task *ImageTaskRecord, status string, statusCode int, result, taskErr json.RawMessage) error {
	next := *task
	now := time.Now().UTC()
	completedAt := now.Unix()
	next.UploadClaim, next.UploadUntil, next.ExecutionUntil = "", 0, 0
	next.Status = status
	next.HTTPStatus = statusCode
	next.Result = result
	next.PendingResult = nil
	next.Error = taskErr
	next.CompletedAt = &completedAt
	next.ExpiresAt = now.Add(s.ttl).Unix()
	if _, err := s.store.CompareAndSwap(ctx, task, &next, s.ttl); err != nil {
		return imageTaskStoreError(err)
	}
	return nil
}

func imageTaskToPublic(task *ImageTaskRecord) *ImageTask {
	if task == nil {
		return nil
	}
	public := &ImageTask{
		ID:          task.ID,
		TaskID:      task.ID,
		Object:      "image.generation.task",
		Status:      task.Status,
		HTTPStatus:  task.HTTPStatus,
		ImageURL:    firstImageTaskURL(task.Result),
		Result:      task.Result,
		Error:       task.Error,
		CreatedAt:   task.CreatedAt,
		CompletedAt: task.CompletedAt,
		ExpiresAt:   task.ExpiresAt,
	}
	if task.Status == ImageTaskStatusBilling {
		public.ImageURL = ""
		public.Result = nil
		public.Error = nil
	}
	if task.Status == ImageTaskStatusFailed && !imageTaskHasLocalBillingError(task.Error) && IsUpstreamFinancialError(task.HTTPStatus, task.Error) {
		public.HTTPStatus = http.StatusBadGateway
		public.Error = imageTaskErrorJSON("upstream_error", UpstreamUnavailableMessage)
	}
	return public
}

func imageTaskHasLocalBillingError(body []byte) bool {
	switch gjson.GetBytes(body, "type").String() {
	case "insufficient_quota", "billing_error", "billing_service_error", "rate_limit_exceeded":
		return true
	}
	return false
}

func firstImageTaskURL(result json.RawMessage) string {
	if len(result) == 0 || !json.Valid(result) {
		return ""
	}
	var response struct {
		Data []struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if json.Unmarshal(result, &response) != nil || len(response.Data) == 0 {
		return ""
	}
	return strings.TrimSpace(response.Data[0].URL)
}

func imageTaskErrorJSON(errorType, message string) json.RawMessage {
	data, _ := json.Marshal(map[string]string{"type": errorType, "message": message})
	return data
}
