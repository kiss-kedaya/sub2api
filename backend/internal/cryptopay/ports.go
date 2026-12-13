package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/notify"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/redis/go-redis/v9"
)

// Domain-local setting errors matching the shared ApplicationError wire codes
// so host error handlers and errors.Is checks match seamlessly across the boundary.
var (
	ErrSettingNotFound          = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
	ErrAtomicSettingUnavailable = infraerrors.ServiceUnavailable("ATOMIC_SETTING_UNAVAILABLE", "Atomic settings updates are unavailable")
)

// NotifyingSettingStore is an optional SettingStore capability for stores that
// maintain process-local or distributed caches and need invalidation after an
// out-of-band SQL transaction updates crypto.config.
type NotifyingSettingStore interface {
	NotifyCryptoSettingChanged(ctx context.Context, key string)
}

// DirectDBSettingStore marks a SettingStore backed directly by the primary
// settings table on the same PostgreSQL database as Service.db, allowing
// SaveConfigAtomicSharedAdmission to fold the CAS update into one SQL tx.
type DirectDBSettingStore interface {
	UsesPrimarySettingsTable() bool
}

// UserPushNotifier delivers per-user balance credit and rollback alerts.
// Implemented by the host bridge so cryptopay never imports internal/notify
// or internal/service.
type UserPushNotifier interface {
	PushToUser(ctx context.Context, userID int64, title, body, group string) error
}

// Balance order protocol constants shared between DepositCreditor and the host
// order persistence bridge.
const (
	BalanceOrderStatusPaid        = "PAID"
	BalanceOrderStatusCompleted   = "COMPLETED"
	BalanceOrderTypeBalance       = "balance"
	BalanceOrderPaymentTypeCrypto = "crypto"
	MaxOrderIDAllocationAttempts  = 8
)

// ErrBalanceOrderConstraint signals a unique or primary-key constraint error
// from BalanceOrderHost.CreateBalanceOrder so DepositCreditor can reload a
// concurrently created order or retry with a fresh random order ID.
var ErrBalanceOrderConstraint = errors.New("balance order constraint violation")

// BalanceOrder is the minimal host payment-order projection needed by DepositCreditor.
type BalanceOrder struct {
	ID               int64
	UserID           int64
	SubsiteID        *int64
	UserEmail        string
	UserName         string
	PaymentType      string
	OrderType        string
	RechargeCode     string
	PaymentTradeNo   string
	Amount           float64
	PayAmount        float64
	Status           string
	ProviderSnapshot map[string]any
}

// BalanceOrderUser is the minimal host user snapshot copied into a new order.
type BalanceOrderUser struct {
	ID        int64
	SubsiteID *int64
	Email     string
	Username  string
}

// CreateBalanceOrderRequest carries the exact fields written for a new crypto
// balance payment order.
type CreateBalanceOrderRequest struct {
	ID               int64
	UserID           int64
	SubsiteID        *int64
	UserEmail        string
	UserName         string
	Amount           float64
	PayAmount        float64
	FeeRate          float64
	RechargeCode     string
	OutTradeNo       string
	PaymentType      string
	PaymentTradeNo   string
	OrderType        string
	ProviderKey      string
	Status           string
	PaidAt           time.Time
	ExpiresAt        time.Time
	ClientIP         string
	SrcHost          string
	ProviderSnapshot map[string]any
}

// ProvisionalDepositRevocation identifies an instant (0-confirmation) deposit
// credit invalidated by the chain that the host must claw back.
type ProvisionalDepositRevocation struct {
	Chain        string
	TxHash       string
	LogIndex     int
	RevokeReason string
}

// ProvisionalRevocationResult reports whether the host clawed back a
// provisional deposit credit and the user/amount to notify.
type ProvisionalRevocationResult struct {
	Revoked bool
	UserID  int64
	Amount  float64
}

// BalanceOrderHost is the narrow host persistence & fulfillment port injected
// into DepositCreditor, keeping cryptopay decoupled from ent, internal/payment,
// and internal/service.
type BalanceOrderHost interface {
	FindBalanceOrderByOutTradeNo(ctx context.Context, outTradeNo string) (*BalanceOrder, bool, error)
	LoadBalanceOrderUser(ctx context.Context, userID int64) (*BalanceOrderUser, error)
	CreateBalanceOrder(ctx context.Context, req CreateBalanceOrderRequest) (*BalanceOrder, error)
	GetBalanceOrder(ctx context.Context, orderID int64) (*BalanceOrder, error)
	BalanceOrderIDExists(ctx context.Context, orderID int64) (bool, error)
	GenerateBalanceOrderID() (int64, error)
	ExecuteBalanceFulfillment(ctx context.Context, orderID int64) error
	RevokeProvisionalDepositCredit(ctx context.Context, in ProvisionalDepositRevocation) (*ProvisionalRevocationResult, error)
}

// ServiceOptions carries optional host-supplied dependencies for NewService.
type ServiceOptions struct {
	// MasterKey is the persistent hex-encoded 32-byte installation encryption key.
	// Leave empty when no persistent installation key is configured so the wallet
	// stays fail-closed.
	MasterKey string
	// StatusRedis optionally backs cross-instance deposit network status snapshots.
	StatusRedis *redis.Client
}

// Facade re-exports so callers outside internal/cryptopay never import internal
// cryptopay subpackages (addresses, ledger, mode, notify, scanner, sweeper, wallet).
const (
	FamilyEVM    = addresses.FamilyEVM
	FamilySolana = addresses.FamilySolana
	NativeToken  = scanner.NativeToken
)

type (
	AddressService          = addresses.Service
	PoolStatus              = addresses.PoolStatus
	Creditor                = ledger.Creditor
	CreditRequest           = ledger.CreditRequest
	EmailSender             = notify.EmailSender
	EventNotifier           = notify.Notifier
	MnemonicExport          = sweeper.MnemonicExport
	BlockedJob              = sweeper.BlockedJob
	AuditActor              = wallet.AuditActor
	ShardStatus             = wallet.ShardStatus
	AddressPrivateKeyExport = wallet.AddressPrivateKeyExport
)

var (
	ErrReadOnly                 = mode.ErrReadOnly
	ErrLegacySweepRecord        = sweeper.ErrLegacySweepRecord
	ErrExportAddressNotFound    = wallet.ErrExportAddressNotFound
	ErrSignerShareRequired      = wallet.ErrSignerShareRequired
	ErrSignerShareInvalid       = wallet.ErrSignerShareInvalid
	ErrSignerRateLimited        = wallet.ErrSignerRateLimited
	ErrShardsNotConfigured      = wallet.ErrShardsNotConfigured
	ErrShardsAlreadyConfigured  = wallet.ErrShardsAlreadyConfigured
	ErrShardsNotAllowed         = wallet.ErrShardsNotAllowed
	ErrReorgedDuplicateTransfer = ledger.ErrReorgedDuplicateTransfer
)

// TestInstance reports whether CRYPTO_ADMIN_TEST_MODE is active (fail-closed on malformed values).
func TestInstance() bool { return mode.TestInstance() }

// ReadOnly reports whether this process refuses crypto mutations.
func ReadOnly() bool { return mode.ReadOnly() }

// CheckWritable returns ErrReadOnly when the process is in read-only mode.
func CheckWritable() error { return mode.CheckWritable() }

// InstanceEnabled reports whether this host runs crypto background workers.
func InstanceEnabled() bool { return mode.InstanceEnabled() }

// BackgroundJobsDisabled reports whether proactive background jobs are suppressed.
func BackgroundJobsDisabled() bool { return mode.BackgroundJobsDisabled() }

// WithAuditActor attaches operator identity metadata to ctx for wallet audit logs.
func WithAuditActor(ctx context.Context, actor AuditActor) context.Context {
	return wallet.WithAuditActor(ctx, actor)
}

// AuditActorFromContext reads operator identity metadata attached via WithAuditActor.
func AuditActorFromContext(ctx context.Context) AuditActor {
	return wallet.AuditActorFromContext(ctx)
}

// OrderIdentity computes the deterministic (rechargeCode, outTradeNo) pair for one deposit.
func OrderIdentity(chain, txHash string, logIndex int) (rechargeCode, outTradeNo string) {
	return ledger.OrderIdentity(chain, txHash, logIndex)
}

// NewAddressService builds deposit-address persistence; Service attaches its local wallet.
func NewAddressService(db *sql.DB) *AddressService {
	return addresses.NewService(addresses.NewRepo(db), nil)
}

// WalletCiphertextUsableWithInstallationKey reports whether keyHex can operate
// the wallet's at-rest ciphertext (v2 vault directly, or v3 locked vault via share A).
func WalletCiphertextUsableWithInstallationKey(ctx context.Context, db *sql.DB, keyHex string) bool {
	if db == nil {
		return false
	}
	manager := wallet.New(db, keyHex)
	defer manager.Close()
	status, err := manager.Status(ctx)
	if err != nil || status == nil || !status.Configured {
		return false
	}
	if status.Ready {
		return true
	}
	if status.Locked && status.Shards != nil && status.Shards.Configured {
		return manager.VerifyInstallationKey(ctx) == nil
	}
	return false
}
