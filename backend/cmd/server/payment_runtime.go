package main

import (
	"context"
	"database/sql"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/cryptopayhost"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/notify/webhook"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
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
	burnRateCache := repository.NewBalanceBurnRateCache(rdb)
	balance.SetPushNotifier(push)
	balance.SetCooldownCache(cooldownCache)
	balance.SetBurnRateCache(burnRateCache)
	balance.SetChannelStatusReader(&userNotifyChannelStatusAdapter{
		bark:     bark,
		webhooks: webhooks,
		settings: settings,
	})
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

func provideLocalCryptoRuntime(cfg *config.Config, db *sql.DB, client *ent.Client, settings *service.SettingService, payments *service.PaymentService, bark *notify.UserBarkService, push *notify.PushAdapter, totp *service.TotpService, email *subemail.EmailService, rdb *redis.Client) localCryptoRuntime {
	// The normal constructor checks shared wallet state synchronously, even
	// when this process delegates chain scanning. Skip construction entirely.
	if cfg.Server.DelegatePayments {
		return localCryptoRuntime{}
	}
	rt := cryptopayhost.BuildRuntime(cryptopayhost.RuntimeDeps{
		Config:   cfg,
		DB:       db,
		Client:   client,
		Settings: settings,
		Payments: payments,
		Bark:     bark,
		Push:     push,
		Email:    email,
		Redis:    rdb,
	})
	return localCryptoRuntime{
		CryptoService:        rt.Service,
		CryptoHandler:        handler.NewCryptoHandler(rt.Addresses, settings, rt.Service, totp, cfg),
		CryptoDepositHandler: handler.NewCryptoDepositHandler(rt.Service),
	}
}

type userNotifyChannelStatusAdapter struct {
	bark     *notify.UserBarkService
	webhooks *notify.UserWebhookService
	settings *service.SettingService
}

func (a *userNotifyChannelStatusAdapter) GetUserChannelStatuses(ctx context.Context, userID int64) (bark, feishu, wecom service.BalanceNotifyChannelReady) {
	if a == nil || userID <= 0 {
		return
	}
	if a.bark != nil {
		globalEnabled, err := a.bark.IsUserPushEnabled(ctx)
		if err != nil {
			globalEnabled = false
		}
		bark.GlobalEnabled = globalEnabled
		if cfg, en, sErr := a.bark.Status(ctx, userID); sErr == nil {
			bark.Configured = cfg
			bark.Enabled = en
			bark.Ready = globalEnabled && cfg && en
		}
	}
	if a.webhooks != nil {
		feishuGlobal, _ := a.webhooks.IsChannelGloballyEnabled(ctx, webhook.ProviderFeishu)
		wecomGlobal, _ := a.webhooks.IsChannelGloballyEnabled(ctx, webhook.ProviderWeCom)
		feishu.GlobalEnabled = feishuGlobal
		wecom.GlobalEnabled = wecomGlobal
		if statuses, err := a.webhooks.ListStatuses(ctx, userID); err == nil {
			for _, st := range statuses {
				switch st.ChannelType {
				case webhook.ProviderFeishu:
					feishu.Configured = st.Configured
					feishu.Enabled = st.Enabled
					feishu.Ready = feishuGlobal && st.Configured && st.Enabled
				case webhook.ProviderWeCom:
					wecom.Configured = st.Configured
					wecom.Enabled = st.Enabled
					wecom.Ready = wecomGlobal && st.Configured && st.Enabled
				}
			}
		}
	}
	return
}

func provideLocalPaymentOrderExpiry(cfg *config.Config, payments *service.PaymentService, lockCache service.LeaderLockCache, db *sql.DB) *service.PaymentOrderExpiryService {
	if cfg.Server.DelegatePayments {
		return nil
	}
	return service.ProvidePaymentOrderExpiryService(payments, lockCache, db)
}
