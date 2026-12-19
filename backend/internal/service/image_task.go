package service

import (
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
)

var (
	ErrImageTaskNotFound    = infraerrors.New(http.StatusNotFound, "IMAGE_TASK_NOT_FOUND", "image task not found")
	ErrImageTaskForbidden   = infraerrors.New(http.StatusForbidden, "IMAGE_TASK_FORBIDDEN", "image task does not belong to this API key")
	ErrImageTaskUnavailable = infraerrors.New(http.StatusServiceUnavailable, "IMAGE_TASK_UNAVAILABLE", "image task storage is unavailable")
)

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
	// The native uploader uses deterministic object keys. Acquiring the
	// claim AFTER Rewrite would still let a losing worker replace bytes.
	claim := *task
	claim.UploadClaim = uuid.NewString()
	uploadCtx, cancel := context.WithTimeout(ctx, s.ExecutionTimeout())
	deadline, _ := uploadCtx.Deadline()
	claim.UploadUntil = deadline.UnixMilli()
	ok, err := s.store.CompareAndSwap(ctx, task, &claim, 0)
	if err != nil {
		cancel()
		return nil, nil, nil, false, imageTaskStoreError(err)
	}
	if !ok {
		cancel()
		return nil, nil, nil, false, nil
	}
	return &claim, uploadCtx, cancel, true, nil
}

func (s *ImageTaskService) Complete(ctx context.Context, id string, statusCode int, result json.RawMessage) error {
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
		if err != nil || !ok {
			return err
		}
		defer cancel()
		task = claim
		rewritten, err := uploader.Rewrite(uploadCtx, id, result)
		if err != nil {
			// 转存失败不回退存 base64，避免大 blob 撑爆 Redis：直接把任务标记为失败。
			logger.L().Error("image_task.offload_failed", zap.String("task_id", id))
			return s.finish(ctx, task, ImageTaskStatusFailed, http.StatusBadGateway, nil, imageTaskErrorJSON("api_error", "failed to store generated image to object storage"))
		}
		if task.expired() {
			return s.timeout(ctx, task)
		}
		if firstImageTaskURL(rewritten) == "" {
			return s.finish(ctx, task, ImageTaskStatusFailed, http.StatusBadGateway, nil, imageTaskErrorJSON("api_error", "image storage returned no image"))
		}
		result = rewritten
	}
	return s.finish(ctx, task, ImageTaskStatusCompleted, statusCode, result, nil)
}

func (s *ImageTaskService) StageBilling(ctx context.Context, id string, statusCode int, result json.RawMessage) error {
	if s == nil || s.store == nil {
		return ErrImageTaskUnavailable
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
		original := task
		claim, uploadCtx, cancel, ok, err := s.claimUpload(ctx, task)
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
			// Release the claim with a detached short timeout so persistAsyncImageResult
			// can retry transient failures without stranding a durable-billed task in processing.
			relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			released, relErr := s.store.CompareAndSwap(relCtx, task, original, 0)
			relCancel()
			if relErr != nil {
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
			return s.finish(ctx, task, ImageTaskStatusFailed, http.StatusBadGateway, nil, imageTaskErrorJSON("api_error", "image storage returned no image"))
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
	ok, err := s.store.CompareAndSwap(ctx, task, &next, s.ttl)
	if err != nil {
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
