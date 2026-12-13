package cryptopayhost

import (
	"database/sql"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/redis/go-redis/v9"
)

// RuntimeDeps bundles the main-site dependencies wired into the cryptopay
// domain engine on hosts that run the local payment role.
type RuntimeDeps struct {
	Config   *config.Config
	DB       *sql.DB
	Client   *ent.Client
	Settings *service.SettingService
	Payments *service.PaymentService
	Bark     *notify.UserBarkService
	Push     *notify.PushAdapter
	Email    *email.EmailService
	Redis    *redis.Client
}

// Runtime holds the constructed cryptopay facade and address service exposed
// to HTTP handlers and server lifecycle cleanup.
type Runtime struct {
	Service   *cryptopay.Service
	Addresses *cryptopay.AddressService
}

// ExtractMasterKey returns the persistent installation encryption key only when
// backed by durable configuration/database state, keeping ephemeral keys
// fail-closed for the wallet vault.
func ExtractMasterKey(cfg *config.Config) string {
	if cfg != nil && cfg.Totp.HasPersistentEncryptionKey() {
		return cfg.Totp.EncryptionKey
	}
	return ""
}

// BuildRuntime wires a complete local cryptopay runtime through narrow host
// adapters without exposing cryptopay subpackages to the main site.
func BuildRuntime(deps RuntimeDeps) Runtime {
	var store cryptopay.SettingStore
	if deps.Settings != nil {
		store = NewSettingStore(deps.Settings)
	}
	addrSvc := cryptopay.NewAddressService(deps.DB)
	creditor := cryptopay.NewDepositCreditor(NewEntBalanceOrderHost(deps.Client, deps.Payments), deps.DB)
	var pushNotifier cryptopay.UserPushNotifier
	if deps.Push != nil {
		pushNotifier = deps.Push
	}
	creditor.SetUserPushNotifier(NewUserPushAdapter(pushNotifier, deps.Bark))

	svc := cryptopay.NewService(deps.DB, store, creditor, addrSvc, cryptopay.ServiceOptions{
		MasterKey:   ExtractMasterKey(deps.Config),
		StatusRedis: deps.Redis,
	})
	svc.SetPushNotifier(notify.NewOwnerPushAdapter(deps.Bark, 1))
	// Operator notifications (webhook/email) are best effort and wired from the
	// same crypto.config row the sweep destination lives in.
	var emailSender cryptopay.EmailSender
	if deps.Email != nil {
		emailSender = deps.Email
	}
	svc.SetEventNotifier(cryptopay.NewEventNotifier(store, emailSender))
	if deps.Payments != nil {
		deps.Payments.SetDepositAddressResolver(svc)
	}
	return Runtime{
		Service:   svc,
		Addresses: addrSvc,
	}
}
