package service

import (
	"database/sql"
	"log/slog"

	"github.com/Wei-Shaw/sub2api/internal/config"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
)

func ProvideSecurityPenaltyService(db *sql.DB, settings SettingRepository) *SecurityPenaltyService {
	svc := NewSecurityPenaltyService(db, settings)
	if err := svc.Start(); err != nil {
		slog.Warn("security_penalty.initial_refresh_deferred")
	}
	return svc
}

func ProvideContentModerationWithPenalties(
	cfg *config.Config,
	settings SettingRepository,
	repo ContentModerationRepository,
	hashCache ContentModerationHashCache,
	groups GroupRepository,
	users UserRepository,
	apiKeys APIKeyRepository,
	proxies ProxyRepository,
	invalidator APIKeyAuthCacheInvalidator,
	email *subemail.EmailService,
	penalties *SecurityPenaltyService,
	opsService *OpsService,
	auditLog *AuditLogService,
) *ContentModerationService {
	svc := NewContentModerationService(settings, repo, hashCache, groups, users, proxies, invalidator, email)
	if cfg != nil {
		svc.SetAllowPrivateHosts(cfg.Security.URLAllowlist.AllowPrivateHosts)
	}
	svc.SetAPIKeyRepository(apiKeys)
	svc.SetAuditLogService(auditLog)
	svc.SetSecurityPenalties(penalties)
	// 自动封禁管理员通知优先复用 ops 告警收件人，见 notifyAdminsAutoBan。
	svc.SetOpsService(opsService)
	return svc
}
