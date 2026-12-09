package main

import (
	"database/sql"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/notify/webhook"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

type notificationRuntime struct {
	Bark     *notify.UserBarkService
	Webhooks *notify.UserWebhookService
	Push     *notify.PushAdapter
}

// provideNotificationRuntime preserves the gateway notifications in both payment roles.
func provideNotificationRuntime(db *sql.DB, encryptor service.SecretEncryptor, rdb *redis.Client, settings *service.SettingService, subsiteService *service.SubsiteService, balance *service.BalanceNotifyService, cnBalance *service.CNProviderBalanceCheckService, groupWatch *service.GroupWatchService, userService *service.UserService, upstreamBillingProbe *service.UpstreamBillingProbeService) notificationRuntime {
	adapted := notify.AdaptEncryptor(encryptor)
	bark := notify.NewUserBarkService(db, adapted)
	webhooks := notify.NewUserWebhookService(db, adapted)
	if settings != nil {
		bark.SetUserPushEnabledChecker(settings.IsBarkNotifyEnabled)
		webhooks.SetChannelEnabledChecker(webhook.ProviderFeishu, settings.IsFeishuNotifyEnabled)
		webhooks.SetChannelEnabledChecker(webhook.ProviderWeCom, settings.IsWeComNotifyEnabled)
	}
	webhooks.SetBrandResolver(notify.NewDynamicBrandResolver(settings, subsiteService))
	push := notify.NewPushAdapter(bark)
	push.SetWebhookService(webhooks)
	cooldownCache := repository.NewBalanceNotifyCooldownCache(rdb)
	balance.SetPushNotifier(push)
	balance.SetCooldownCache(cooldownCache)
	if userService != nil {
		userService.SetBalanceNotifyNoEmailCacheInvalidator(balance)
	}
	cnBalance.SetPushNotifier(push)
	groupWatch.SetPushNotifier(push)
	if upstreamBillingProbe != nil {
		upstreamBillingProbe.SetPushNotifier(push)
		upstreamBillingProbe.SetCooldownCache(cooldownCache)
	}
	middleware.SetBalanceExhaustedNotifier(balance.NotifyInsufficientBalance)
	return notificationRuntime{
		Bark:     bark,
		Webhooks: webhooks,
		Push:     push,
	}
}

type localCryptoRuntime struct {
	CryptoService        *cryptopay.Service
	CryptoHandler        *handler.CryptoHandler
	CryptoDepositHandler *handler.CryptoDepositHandler
}

func provideLocalCryptoRuntime(cfg *config.Config, db *sql.DB, client *ent.Client, settings *service.SettingService, payments *service.PaymentService, bark *notify.UserBarkService, push *notify.PushAdapter, totp *service.TotpService, email *service.EmailService, rdb *redis.Client) localCryptoRuntime {
	// The normal constructor checks shared wallet state synchronously, even
	// when this process delegates chain scanning. Skip construction entirely.
	if cfg.Server.DelegatePayments {
		return localCryptoRuntime{}
	}
	addresses := cryptopay.NewAddressService(db, settings)
	creditor := cryptopay.NewDepositCreditor(client, payments, db)
	creditor.SetBarkNotifier(bark)
	creditor.SetPushNotifier(push)
	runtime := cryptopay.NewService(db, settings, creditor, addresses, cfg, rdb)
	runtime.SetPushNotifier(notify.NewOwnerPushAdapter(bark, 1))
	// Operator notifications (webhook/email) are best effort and wired from the
	// same crypto.config row the sweep destination lives in.
	runtime.SetEventNotifier(cryptopay.NewEventNotifier(settings, email))
	payments.SetDepositAddressResolver(runtime)
	return localCryptoRuntime{CryptoService: runtime, CryptoHandler: handler.NewCryptoHandler(addresses, settings, runtime, totp, cfg), CryptoDepositHandler: handler.NewCryptoDepositHandler(runtime)}
}

func provideLocalPaymentOrderExpiry(cfg *config.Config, payments *service.PaymentService, lockCache service.LeaderLockCache, db *sql.DB) *service.PaymentOrderExpiryService {
	if cfg.Server.DelegatePayments {
		return nil
	}
	return service.ProvidePaymentOrderExpiryService(payments, lockCache, db)
}
