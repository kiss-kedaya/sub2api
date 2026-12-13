package admin

import (
	"errors"
	"io"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/backup"
	"github.com/gin-gonic/gin"
)

type BackupHandler struct {
	backupService *backup.BackupService
	userService   *service.UserService
	imageStorage  *service.ImageStorageSettingService
}

func NewBackupHandler(backupService *backup.BackupService, userService *service.UserService, imageStorage *service.ImageStorageSettingService) *BackupHandler {
	return &BackupHandler{
		backupService: backupService,
		userService:   userService,
		imageStorage:  imageStorage,
	}
}

// ─── S3 配置 ───

func (h *BackupHandler) GetS3Config(c *gin.Context) {
	cfg, err := h.backupService.GetS3Config(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *BackupHandler) UpdateS3Config(c *gin.Context) {
	var req backup.BackupS3Config
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	cfg, err := h.backupService.UpdateS3Config(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *BackupHandler) TestS3Connection(c *gin.Context) {
	var req backup.BackupS3Config
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	err := h.backupService.TestS3Connection(c.Request.Context(), req)
	if err != nil {
		response.Success(c, gin.H{"ok": false, "message": err.Error()})
		return
	}
	response.Success(c, gin.H{"ok": true, "message": "connection successful"})
}

// ─── GitHub Releases 存储配置 ───

func (h *BackupHandler) GetGitHubConfig(c *gin.Context) {
	cfg, err := h.backupService.GetGitHubConfig(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *BackupHandler) UpdateGitHubConfig(c *gin.Context) {
	var req backup.BackupGitHubConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	cfg, err := h.backupService.UpdateGitHubConfig(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *BackupHandler) TestGitHubConnection(c *gin.Context) {
	var req backup.BackupGitHubConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	err := h.backupService.TestGitHubConnection(c.Request.Context(), req)
	if err != nil {
		response.Success(c, gin.H{"ok": false, "message": err.Error()})
		return
	}
	response.Success(c, gin.H{"ok": true, "message": "connection successful"})
}

// ─── 定时备份 ───

// BackupScheduleResponse extends BackupScheduleConfig with read-only server
// capabilities (whether deployment config forces critical mode or enables age
// encryption) without persisting runtime config flags into the settings table.
type BackupScheduleResponse struct {
	backup.BackupScheduleConfig
	ServerCriticalForced      bool `json:"server_critical_forced,omitempty"`
	AgeEncryptionEnabled      bool `json:"age_encryption_enabled,omitempty"`
	ServerAgeEncryptionForced bool `json:"server_age_encryption_forced,omitempty"`
	ServerAgeRecipientCount   int  `json:"server_age_recipient_count,omitempty"`
	S3Configured              bool `json:"s3_configured,omitempty"`
	GitHubConfigured          bool `json:"github_configured,omitempty"`
}

func (h *BackupHandler) scheduleResponse(c *gin.Context, cfg *backup.BackupScheduleConfig) BackupScheduleResponse {
	var base backup.BackupScheduleConfig
	if cfg != nil {
		base = *cfg
	}
	ctx := c.Request.Context()
	return BackupScheduleResponse{
		BackupScheduleConfig:      base,
		ServerCriticalForced:      h.backupService.ServerCriticalModeForced(),
		AgeEncryptionEnabled:      h.backupService.AgeEncryptionEnabledForSchedule(cfg),
		ServerAgeEncryptionForced: h.backupService.ServerAgeEncryptionForced(),
		ServerAgeRecipientCount:   h.backupService.ServerAgeRecipientCount(),
		S3Configured:              h.backupService.IsS3Configured(ctx),
		GitHubConfigured:          h.backupService.IsGitHubConfigured(ctx),
	}
}

func (h *BackupHandler) GetSchedule(c *gin.Context) {
	cfg, err := h.backupService.GetSchedule(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, h.scheduleResponse(c, cfg))
}

func (h *BackupHandler) UpdateSchedule(c *gin.Context) {
	var req backup.BackupScheduleConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	cfg, err := h.backupService.UpdateSchedule(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, h.scheduleResponse(c, cfg))
}

// ─── 备份操作 ───

type CreateBackupRequest struct {
	ExpireDays      *int    `json:"expire_days"`      // nil=使用默认值14，0=永不过期
	CriticalOnly    *bool   `json:"critical_only"`    // true=仅备份关键表（跳过大表/日志表数据）
	StorageProvider *string `json:"storage_provider"` // "s3" 或 "github"，缺省默认 "s3"（兼容既有调用）
}

func (h *BackupHandler) CreateBackup(c *gin.Context) {
	var req CreateBackupRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.BadRequest(c, "Invalid request body")
		return
	}

	expireDays := 14 // 默认14天过期
	if req.ExpireDays != nil {
		expireDays = *req.ExpireDays
	}
	criticalOnly := req.CriticalOnly != nil && *req.CriticalOnly
	rawStorageProvider := ""
	if req.StorageProvider != nil {
		rawStorageProvider = *req.StorageProvider
	}
	storageProvider, err := backup.NormalizeBackupStorageProvider(rawStorageProvider)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	preserveRemote := expireDays == 0 && storageProvider == backup.BackupStorageProviderGitHub

	record, err := h.backupService.StartBackupWithOptions(c.Request.Context(), "manual", expireDays, backup.BackupOptions{
		CriticalOnly:    criticalOnly,
		StorageProvider: storageProvider,
		PreserveRemote:  preserveRemote,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Accepted(c, record)
}

func (h *BackupHandler) ListBackups(c *gin.Context) {
	records, err := h.backupService.ListBackups(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if records == nil {
		records = []backup.BackupRecord{}
	}
	response.Success(c, gin.H{"items": records})
}

func (h *BackupHandler) GetBackup(c *gin.Context) {
	backupID := c.Param("id")
	if backupID == "" {
		response.BadRequest(c, "backup ID is required")
		return
	}
	record, err := h.backupService.GetBackupRecord(c.Request.Context(), backupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, record)
}

func (h *BackupHandler) DeleteBackup(c *gin.Context) {
	backupID := c.Param("id")
	if backupID == "" {
		response.BadRequest(c, "backup ID is required")
		return
	}
	if err := h.backupService.DeleteBackup(c.Request.Context(), backupID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

func (h *BackupHandler) GetDownloadURL(c *gin.Context) {
	backupID := c.Param("id")
	if backupID == "" {
		response.BadRequest(c, "backup ID is required")
		return
	}
	download, err := h.backupService.GetBackupDownloadURL(c.Request.Context(), backupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, download)
}

// ─── 恢复操作（需要重新输入管理员密码） ───

type RestoreBackupRequest struct {
	Password string `json:"password" binding:"required"`
}

func (h *BackupHandler) RestoreBackup(c *gin.Context) {
	backupID := c.Param("id")
	if backupID == "" {
		response.BadRequest(c, "backup ID is required")
		return
	}

	var req RestoreBackupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "password is required for restore operation")
		return
	}

	// 从上下文获取当前管理员用户 ID
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "unauthorized")
		return
	}

	// 获取管理员用户并验证密码
	user, err := h.userService.GetByID(c.Request.Context(), sub.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if !user.CheckPassword(req.Password) {
		response.BadRequest(c, "incorrect admin password")
		return
	}

	record, err := h.backupService.StartRestore(c.Request.Context(), backupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Accepted(c, record)
}

// ─── 异步生图对象存储配置 ───
//
// 与备份共用一套 S3 客户端构造，因此放在同一个页面下：勾选"复用备份 S3"即可直接
// 借用备份已配置的端点与密钥，只用不同的前缀区分对象（备份走 backups/，图片走 images/）。

func (h *BackupHandler) GetImageStorageConfig(c *gin.Context) {
	ctx := c.Request.Context()
	cfg, err := h.imageStorage.Get(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"config":            cfg,
		"secret_configured": h.imageStorage.SecretConfigured(ctx),
	})
}

func (h *BackupHandler) UpdateImageStorageConfig(c *gin.Context) {
	var req service.ImageStorageSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	cfg, err := h.imageStorage.Update(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *BackupHandler) TestImageStorageConnection(c *gin.Context) {
	var req service.ImageStorageSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := h.imageStorage.TestConnection(c.Request.Context(), req); err != nil {
		response.Success(c, gin.H{"ok": false, "message": err.Error()})
		return
	}
	response.Success(c, gin.H{"ok": true, "message": "connection successful"})
}
