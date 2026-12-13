package service

import (
	"github.com/Wei-Shaw/sub2api/internal/config"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
)

func ProvideAccountOpsService(settings SettingRepository, repo AccountOpsRepository, email *subemail.EmailService, accounts AccountRepository, encryptor SecretEncryptor, cfg *config.Config, usageCache *UsageCache, usageLogs UsageLogRepository, quota *GeminiQuotaService, adminChannels AccountOpsAdminChannels) *AccountOpsService {
	svc := NewAccountOpsService(settings, repo, email)
	svc.adminChannels = adminChannels
	// One custom usage cache per process: the admin account page queries and the
	// account rules/alerts resolve the same interval-gated snapshots.
	svc.SetCustomUsageService(NewCustomUsageService(accounts))
	svc.SetNotificationDependencies(accounts, encryptor, cfg.Totp.HasPersistentEncryptionKey(), cfg.Timezone)
	svc.SetNotificationUsageCache(usageCache)
	svc.SetNotificationQuotaReaders(usageLogs, quota)
	// Durable leases deduplicate shared work. Every replica must still persist its
	// own observed signals, including replicas that do not own the test runner.
	if BackgroundJobsDisabled() {
		svc.StartGateway()
	} else {
		svc.Start()
	}
	return svc
}
