package service

import (
	"context"
	"time"
)

// TeamBalanceCache defines optional Redis cache operations for team balances.
// Kept as a narrow extension interface so existing BillingCache test stubs remain unaffected.
type TeamBalanceCache interface {
	GetTeamBalance(ctx context.Context, teamID int64) (float64, error)
	SetTeamBalance(ctx context.Context, teamID int64, balance float64) error
	SetTeamBalanceIfAbsent(ctx context.Context, teamID int64, balance float64) error
	SetTeamBalanceAtMost(ctx context.Context, teamID int64, balance float64) error
	DeductTeamBalance(ctx context.Context, teamID int64, amount float64) error
	InvalidateTeamBalance(ctx context.Context, teamID int64) error
}

// TeamBalanceGenerationCache extends TeamBalanceCache with a monotonic generation
// token so delayed read-through cache fills cannot resurrect a stale pre-invalidation balance.
type TeamBalanceGenerationCache interface {
	GetTeamBalanceGeneration(ctx context.Context, teamID int64) (int64, error)
	BumpTeamBalanceGeneration(ctx context.Context, teamID int64) error
	SetTeamBalanceIfAbsentAtGeneration(ctx context.Context, teamID int64, balance float64, expectedGen int64) error
}

// TeamBalanceAtMostGenerationCache extends TeamBalanceCache with a generation-fenced
// monotonic lower-bound publish so delayed post-charge writes cannot resurrect a
// stale pre-deposit balance after invalidation.
type TeamBalanceAtMostGenerationCache interface {
	SetTeamBalanceAtMostAtGeneration(ctx context.Context, teamID int64, balance float64, expectedGen int64) error
}

// TeamInflightBalanceReservationCache reserves, releases, and renews in-flight balance holds keyed by team ID.
type TeamInflightBalanceReservationCache interface {
	ReserveTeamInflightBalance(ctx context.Context, teamID int64, requestID string, amount, availableBalance float64, ttl time.Duration) (allowed bool, currentInflight float64, err error)
	ReleaseTeamInflightBalance(ctx context.Context, teamID int64, requestID string) error
}

// TeamInflightBalanceReservationRenewer renews active in-flight balance holds keyed by team ID.
type TeamInflightBalanceReservationRenewer interface {
	RenewTeamInflightBalance(ctx context.Context, teamID int64, requestID string, ttl time.Duration) (bool, error)
}

// TeamInflightBalanceActivityChecker reports whether a team currently has any
// unexpired in-flight balance reservations in Redis.
type TeamInflightBalanceActivityChecker interface {
	HasActiveTeamInflightBalance(ctx context.Context, teamID int64) (bool, error)
}

// TeamInflightBalanceFence atomically verifies that a team has no active in-flight
// balance reservations and installs a short-lived Redis fence blocking concurrent
// ReserveTeamInflightBalance admissions until the wallet mutation commits and
// balance caches are invalidated.
type TeamInflightBalanceFence interface {
	AcquireTeamInflightBalanceFence(ctx context.Context, teamID int64, token string, ttl time.Duration) (bool, error)
	ReleaseTeamInflightBalanceFence(ctx context.Context, teamID int64, token string) error
}

// TeamLiveBalanceWallet manages persistent Redis preauthorization wallets for teams.
type TeamLiveBalanceWallet interface {
	GetTeamLiveBalance(ctx context.Context, teamID int64) (balance float64, exists bool, err error)
	AuthorizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, fallbackBalance, holdAmount float64) (LiveBalanceResult, error)
	AuthorizeExistingTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, holdAmount float64) (LiveBalanceResult, error)
	AuthorizeTeamLiveBalanceAtWatermarkIfSafe(ctx context.Context, teamID int64, attemptID string, fallbackBalance float64, fallbackWatermark int64, holdAmount float64, allowInitialize bool) (LiveBalanceResult, error)
	TopUpTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, targetHoldAmount float64) (LiveBalanceResult, error)
	ReadTeamLiveBalanceAttempt(ctx context.Context, teamID int64, attemptID string) (LiveBalanceResult, error)
	FinalizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, actualAmount float64) (LiveBalanceResult, error)
	RefundTeamLiveBalance(ctx context.Context, teamID int64, attemptID string) (LiveBalanceResult, error)
	AdjustTeamLiveBalance(ctx context.Context, teamID int64, eventID string, delta float64) (LiveBalanceResult, error)
	InvalidateTeamLiveBalance(ctx context.Context, teamID int64) error
}

// TeamLiveBalanceSnapshotReader loads the authoritative PostgreSQL team balance snapshot.
type TeamLiveBalanceSnapshotReader interface {
	LoadLiveTeamBalanceInitializationSnapshot(ctx context.Context, teamID int64) (LiveBalanceInitializationSnapshot, error)
}
