package passkey

import (
	"context"
	"strconv"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	// DefaultUserIDSpaceFallback matches service.loginDisguiseUserIDSpaceFallback.
	DefaultUserIDSpaceFallback int64 = 1 << 14
	// DefaultUserIDSpaceFloor matches service.loginDisguiseUserIDSpaceFloor.
	DefaultUserIDSpaceFloor int64 = 1 << 10
)

// Domain-local error definitions matching the shared ApplicationError wire
// codes so errors.Is checks match seamlessly across package boundaries.
var (
	ErrUserNotActive                 = infraerrors.Forbidden("USER_NOT_ACTIVE", "user is not active")
	ErrPasswordRequired              = infraerrors.BadRequest("PASSWORD_REQUIRED", "password is required")
	ErrPasswordIncorrect             = infraerrors.BadRequest("PASSWORD_INCORRECT", "current password is incorrect")
	ErrAPIKeyVerificationUnavailable = infraerrors.ServiceUnavailable("VERIFY_UNAVAILABLE", "identity verification is temporarily unavailable")
	ErrAPIKeyPasswordRateLimited     = infraerrors.TooManyRequests("VERIFY_PASSWORD_RATE_LIMITED", "too many password verification attempts, please try again later")
)

func passwordRateLimitedError(retryAfter time.Duration) error {
	if retryAfter <= 0 {
		retryAfter = time.Minute
	}
	seconds := int64(retryAfter / time.Second)
	if retryAfter%time.Second > 0 {
		seconds++
	}
	return ErrAPIKeyPasswordRateLimited.WithMetadata(map[string]string{"retry_after": strconv.FormatInt(seconds, 10)})
}

// UserAccount holds the minimal user fields required by PasskeyService.
type UserAccount struct {
	ID            int64
	Email         string
	Username      string
	Active        bool
	CheckPassword func(password string) bool
	// Original carries the host user object (e.g. *service.User) so login
	// completion can return the exact verified user without an extra DB lookup.
	Original any
}

// IsActive reports whether the account is active.
func (u *UserAccount) IsActive() bool {
	return u != nil && u.Active
}

// VerifyPassword delegates to the attached password verifier.
func (u *UserAccount) VerifyPassword(password string) bool {
	if u == nil || u.CheckPassword == nil {
		return false
	}
	return u.CheckPassword(password)
}

// UserReader is the narrow user lookup port required by PasskeyService.
type UserReader interface {
	GetByID(ctx context.Context, id int64) (*UserAccount, error)
}

// UserMaxIDReader 由用户仓储可选实现，返回当前最大的用户 ID（没有用户时为 0）。
// 只用来估算伪造 token 里用户 ID 段的取值范围。
type UserMaxIDReader interface {
	MaxUserID(ctx context.Context) (int64, error)
}

// PasswordAttemptLimiter limits per-user password verification attempts during
// passkey enrollment and revocation.
type PasswordAttemptLimiter interface {
	Check(ctx context.Context, userID int64) (allowed bool, retryAfter time.Duration, err error)
	Reset(ctx context.Context, userID int64)
}

// LoginDisguiseProvider supplies deterministic per-email disguise primitives for
// login-shape uniformity without coupling package passkey to package service.
type LoginDisguiseProvider interface {
	UserIDScope(email string, space int64) int64
	UserHandle(email string) []byte
	PasskeyCredentials(email string) []webauthn.Credential
}
