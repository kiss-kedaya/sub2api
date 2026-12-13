package email

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// Task type constants
const (
	TaskTypeVerifyCode    = "verify_code"
	TaskTypePasswordReset = "password_reset"

	// emailQueueTaskTimeout provides sufficient budget for multi-relay failover
	// across Cloudflare + backup SMTP relays (each relay has 10s dial / 20s I/O).
	emailQueueTaskTimeout = 60 * time.Second
)

// EmailTask 邮件发送任务
type EmailTask struct {
	Email     string
	SiteName  string
	TaskType  string // "verify_code" or "password_reset"
	ResetURL  string // Only used for password_reset task type
	Locale    string // Optional Accept-Language locale hint
	SubsiteID int64  // Active subsite ID for per-subsite SMTP routing
}

// EmailQueueService 异步邮件队列服务
type EmailQueueService struct {
	emailService    *EmailService
	subsiteResolver SubsiteTenantResolver
	taskChan        chan EmailTask
	wg              sync.WaitGroup
	stopChan        chan struct{}
	workers         int
}

// SetSubsiteTenantResolver attaches a subsite tenant resolver so queued emails
// restore active subsite tenant context before resolving SMTP configuration.
func (s *EmailQueueService) SetSubsiteTenantResolver(resolver SubsiteTenantResolver) {
	if s == nil {
		return
	}
	s.subsiteResolver = resolver
}

// SubsiteTenantResolver returns the attached subsite tenant resolver, or nil.
func (s *EmailQueueService) SubsiteTenantResolver() SubsiteTenantResolver {
	if s == nil {
		return nil
	}
	return s.subsiteResolver
}

// TaskChan returns the underlying task channel.
func (s *EmailQueueService) TaskChan() chan EmailTask {
	if s == nil {
		return nil
	}
	return s.taskChan
}

// WaitGroup returns the queue's worker WaitGroup so host background workers
// sharing the queue shutdown lifecycle can synchronize cleanly.
func (s *EmailQueueService) WaitGroup() *sync.WaitGroup {
	if s == nil {
		return nil
	}
	return &s.wg
}

// StopChan returns the channel closed when Stop is called.
func (s *EmailQueueService) StopChan() chan struct{} {
	if s == nil {
		return nil
	}
	return s.stopChan
}

// NewEmailQueueService 创建邮件队列服务
func NewEmailQueueService(emailService *EmailService, workers int) *EmailQueueService {
	if workers <= 0 {
		workers = 3 // 默认3个工作协程
	}

	service := &EmailQueueService{
		emailService: emailService,
		taskChan:     make(chan EmailTask, 100), // 缓冲100个任务
		stopChan:     make(chan struct{}),
		workers:      workers,
	}

	// 启动工作协程
	service.start()

	return service
}

// start 启动工作协程
func (s *EmailQueueService) start() {
	for i := 0; i < s.workers; i++ {
		s.wg.Add(1)
		go s.worker(i)
	}
	logger.LegacyPrintf("service.email_queue", "[EmailQueue] Started %d workers", s.workers)
}

// worker 工作协程
func (s *EmailQueueService) worker(id int) {
	defer s.wg.Done()

	for {
		select {
		case task := <-s.taskChan:
			s.processTask(id, task)
		case <-s.stopChan:
			logger.LegacyPrintf("service.email_queue", "[EmailQueue] Worker %d stopping", id)
			return
		}
	}
}

// processTask 处理任务
func (s *EmailQueueService) processTask(workerID int, task EmailTask) {
	ctx, cancel := context.WithTimeout(context.Background(), emailQueueTaskTimeout)
	defer cancel()
	if task.SubsiteID > 0 && s.subsiteResolver != nil {
		ctx = s.subsiteResolver.AttachActiveTenantByID(ctx, task.SubsiteID)
	}

	maskedEmail := logredact.MaskEmail(task.Email)
	domain := emailRecipientDomain(task.Email)

	switch task.TaskType {
	case TaskTypeVerifyCode:
		if err := s.emailService.SendVerifyCode(ctx, task.Email, task.SiteName, task.Locale); err != nil {
			slog.Error("email queue failed to send verify code",
				"worker_id", workerID,
				"subsite_id", task.SubsiteID,
				"recipient_masked", maskedEmail,
				"recipient_domain", domain,
				"error", err,
			)
		} else {
			logger.LegacyPrintf("service.email_queue", "[EmailQueue] Worker %d sent verify code to %s (domain=%s)", workerID, maskedEmail, domain)
		}
	case TaskTypePasswordReset:
		if err := s.emailService.SendPasswordResetEmailWithCooldown(ctx, task.Email, task.SiteName, task.ResetURL, task.Locale); err != nil {
			slog.Error("email queue failed to send password reset",
				"worker_id", workerID,
				"subsite_id", task.SubsiteID,
				"recipient_masked", maskedEmail,
				"recipient_domain", domain,
				"error", err,
			)
		} else {
			logger.LegacyPrintf("service.email_queue", "[EmailQueue] Worker %d sent password reset to %s (domain=%s)", workerID, maskedEmail, domain)
		}
	default:
		slog.Error("email queue unknown task type", "worker_id", workerID, "task_type", task.TaskType)
	}
}

// EnqueueVerifyCode 将验证码发送任务加入队列
func (s *EmailQueueService) EnqueueVerifyCode(email, siteName string, locale ...string) error {
	return s.EnqueueVerifyCodeWithSubsite(0, email, siteName, locale...)
}

// EnqueueVerifyCodeWithSubsite 将验证码发送任务加入队列并携带分站上下文 ID
func (s *EmailQueueService) EnqueueVerifyCodeWithSubsite(subsiteID int64, email, siteName string, locale ...string) error {
	task := EmailTask{
		Email:     email,
		SiteName:  siteName,
		TaskType:  TaskTypeVerifyCode,
		Locale:    FirstEmailLocale(locale),
		SubsiteID: subsiteID,
	}

	select {
	case s.taskChan <- task:
		logger.LegacyPrintf("service.email_queue", "[EmailQueue] Enqueued verify code task for %s", logredact.MaskEmail(email))
		return nil
	default:
		return fmt.Errorf("email queue is full")
	}
}

// EnqueuePasswordReset 将密码重置邮件任务加入队列
func (s *EmailQueueService) EnqueuePasswordReset(email, siteName, resetURL string, locale ...string) error {
	return s.EnqueuePasswordResetWithSubsite(0, email, siteName, resetURL, locale...)
}

// EnqueuePasswordResetWithSubsite 将密码重置邮件任务加入队列并携带分站上下文 ID
func (s *EmailQueueService) EnqueuePasswordResetWithSubsite(subsiteID int64, email, siteName, resetURL string, locale ...string) error {
	task := EmailTask{
		Email:     email,
		SiteName:  siteName,
		TaskType:  TaskTypePasswordReset,
		ResetURL:  resetURL,
		Locale:    FirstEmailLocale(locale),
		SubsiteID: subsiteID,
	}

	select {
	case s.taskChan <- task:
		logger.LegacyPrintf("service.email_queue", "[EmailQueue] Enqueued password reset task for %s", logredact.MaskEmail(email))
		return nil
	default:
		return fmt.Errorf("email queue is full")
	}
}

// NewEmailQueueServiceForTest creates a buffered EmailQueueService without starting worker goroutines.
func NewEmailQueueServiceForTest(bufferSize int) *EmailQueueService {
	if bufferSize <= 0 {
		bufferSize = 1
	}
	return &EmailQueueService{
		taskChan: make(chan EmailTask, bufferSize),
		stopChan: make(chan struct{}),
	}
}

// Stop 停止队列服务
func (s *EmailQueueService) Stop() {
	if s == nil {
		return
	}
	if s.stopChan != nil {
		close(s.stopChan)
	}
	s.wg.Wait()
	logger.LegacyPrintf("service.email_queue", "%s", "[EmailQueue] All workers stopped")
}
