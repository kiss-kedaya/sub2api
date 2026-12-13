package service

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	subpasskey "github.com/Wei-Shaw/sub2api/internal/service/passkey"
	"github.com/go-webauthn/webauthn/protocol"
)

// Vertical subpackage compatibility bridge: all WebAuthn passkey enrollment,
// login, step-up assertion, and login-disguise ceremony logic lives in
// internal/service/passkey while preserving 100% source compatibility for
// callers in package service, handler, repository, wire, and sibling tests.

const (
	PasskeySessionKindLogin2FA  = subpasskey.PasskeySessionKindLogin2FA
	PasskeySessionKindStepUp    = subpasskey.PasskeySessionKindStepUp
	PasskeySessionKindKeyVerify = subpasskey.PasskeySessionKindKeyVerify

	disguiseIDSpaceTTL         = subpasskey.DisguiseIDSpaceTTL
	disguiseIDSpaceFailureTTL  = subpasskey.DisguiseIDSpaceFailureTTL
	disguiseIDSpaceQueryBudget = subpasskey.DisguiseIDSpaceQueryBudget
)

var (
	ErrPasskeysDisabled         = subpasskey.ErrPasskeysDisabled
	ErrPasskeyNotFound          = subpasskey.ErrPasskeyNotFound
	ErrPasskeyExists            = subpasskey.ErrPasskeyExists
	ErrPasskeySession           = subpasskey.ErrPasskeySession
	ErrPasskeySessionExpired    = subpasskey.ErrPasskeySessionExpired
	ErrPasskeyChallengeMismatch = subpasskey.ErrPasskeyChallengeMismatch
	ErrPasskeyOriginMismatch    = subpasskey.ErrPasskeyOriginMismatch
	ErrPasskeyRPIDMismatch      = subpasskey.ErrPasskeyRPIDMismatch
	ErrPasskeyVerify            = subpasskey.ErrPasskeyVerify
)

type (
	PasskeyCredentialRecord  = subpasskey.PasskeyCredentialRecord
	PasskeyRepository        = subpasskey.PasskeyRepository
	PasskeySession           = subpasskey.PasskeySession
	PasskeySessionStore      = subpasskey.PasskeySessionStore
	PasskeyCredentialSummary = subpasskey.PasskeyCredentialSummary
	UserMaxIDReader          = subpasskey.UserMaxIDReader
)

func nextPowerOfTwo(n int64) int64 {
	return subpasskey.NextPowerOfTwo(n)
}

func toPasskeyUserAccount(u *User) *subpasskey.UserAccount {
	if u == nil {
		return nil
	}
	return &subpasskey.UserAccount{
		ID:            u.ID,
		Email:         u.Email,
		Username:      u.Username,
		Active:        u.IsActive(),
		CheckPassword: u.CheckPassword,
		Original:      u,
	}
}

type passkeyUserRepoAdapter struct {
	repo UserRepository
}

func (a *passkeyUserRepoAdapter) GetByID(ctx context.Context, id int64) (*subpasskey.UserAccount, error) {
	u, err := a.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return toPasskeyUserAccount(u), nil
}

type passkeyUserMaxIDRepoAdapter struct {
	passkeyUserRepoAdapter
	maxIDReader UserMaxIDReader
}

func (a *passkeyUserMaxIDRepoAdapter) MaxUserID(ctx context.Context) (int64, error) {
	return a.maxIDReader.MaxUserID(ctx)
}

func wrapPasskeyUserRepo(repo UserRepository) subpasskey.UserReader {
	if repo == nil {
		return nil
	}
	base := passkeyUserRepoAdapter{repo: repo}
	if maxIDReader, ok := repo.(UserMaxIDReader); ok {
		return &passkeyUserMaxIDRepoAdapter{
			passkeyUserRepoAdapter: base,
			maxIDReader:            maxIDReader,
		}
	}
	return &base
}

// disguiseIDSpaceCache mirrors internal/service/passkey's ID-space cache fields
// for legacy package-internal tests (login_shape_disguise_test.go) that inspect
// or backdate idSpace timestamps directly.
type disguiseIDSpaceCache struct {
	mu           sync.Mutex
	space        int64
	at           time.Time
	failAt       time.Time
	synced       bool
	syncedSpace  int64
	syncedAt     time.Time
	syncedFailAt time.Time
}

// PasskeyService wraps internal/service/passkey.PasskeyService while preserving
// package-level source compatibility and struct-literal test ergonomics.
type PasskeyService struct {
	innerMu  sync.Mutex
	inner    *subpasskey.PasskeyService
	userRepo UserRepository
	idSpace  disguiseIDSpaceCache
}

// NewPasskeyService constructs a PasskeyService backed by internal/service/passkey.
func NewPasskeyService(
	cfg *config.Config,
	repo PasskeyRepository,
	sessions PasskeySessionStore,
	userRepo UserRepository,
) (*PasskeyService, error) {
	inner, err := subpasskey.NewPasskeyService(cfg, repo, sessions, wrapPasskeyUserRepo(userRepo))
	if err != nil {
		return nil, err
	}
	return &PasskeyService{
		inner:    inner,
		userRepo: userRepo,
	}, nil
}

func (s *PasskeyService) core() *subpasskey.PasskeyService {
	if s == nil {
		return nil
	}
	s.innerMu.Lock()
	defer s.innerMu.Unlock()
	if s.inner == nil {
		inner, _ := subpasskey.NewPasskeyService(nil, nil, nil, wrapPasskeyUserRepo(s.userRepo))
		s.inner = inner
	}
	return s.inner
}

// SetPasswordAttemptLimiter 注入按用户维度的密码校验失败预算（由 router 装配）。
func (s *PasskeyService) SetPasswordAttemptLimiter(limiter APIKeyPasswordAttemptLimiter) {
	if s == nil {
		return
	}
	var port subpasskey.PasswordAttemptLimiter
	if limiter != nil {
		port = limiter
	}
	s.core().SetPasswordAttemptLimiter(port)
}

func (s *PasskeyService) Enabled() bool {
	if s == nil {
		return false
	}
	return s.core().Enabled()
}

func (s *PasskeyService) BeginRegistration(
	ctx context.Context,
	userID int64,
	password string,
) (creation *protocol.CredentialCreation, sessionToken string, err error) {
	return s.core().BeginRegistration(ctx, userID, password)
}

func (s *PasskeyService) FinishRegistration(
	ctx context.Context,
	userID int64,
	sessionToken, name string,
	request *http.Request,
) (*PasskeyCredentialSummary, error) {
	return s.core().FinishRegistration(ctx, userID, sessionToken, name, request)
}

func (s *PasskeyService) BeginLogin(
	ctx context.Context,
) (assertion *protocol.CredentialAssertion, sessionToken string, err error) {
	return s.core().BeginLogin(ctx)
}

func (s *PasskeyService) FinishLogin(
	ctx context.Context,
	sessionToken string,
	request *http.Request,
) (*User, error) {
	acc, err := s.core().FinishLogin(ctx, sessionToken, request)
	if err != nil {
		return nil, err
	}
	if acc != nil {
		if orig, ok := acc.Original.(*User); ok {
			return orig, nil
		}
	}
	return nil, ErrPasskeyVerify
}

func (s *PasskeyService) BeginLoginForUser(
	ctx context.Context,
	userID int64,
	kind string,
) (assertion *protocol.CredentialAssertion, sessionToken string, err error) {
	return s.core().BeginLoginForUser(ctx, userID, kind)
}

func (s *PasskeyService) FinishLoginForUser(
	ctx context.Context,
	userID int64,
	kind string,
	sessionToken string,
	request *http.Request,
) (*User, error) {
	acc, err := s.core().FinishLoginForUser(ctx, userID, kind, sessionToken, request)
	if err != nil {
		return nil, err
	}
	if acc != nil {
		if orig, ok := acc.Original.(*User); ok {
			return orig, nil
		}
	}
	return nil, ErrPasskeyVerify
}

func (s *PasskeyService) List(ctx context.Context, userID int64) ([]PasskeyCredentialSummary, error) {
	return s.core().List(ctx, userID)
}

func (s *PasskeyService) Rename(ctx context.Context, userID, credentialID int64, name string) error {
	return s.core().Rename(ctx, userID, credentialID, name)
}

func (s *PasskeyService) Delete(ctx context.Context, userID, credentialID int64, password string) error {
	return s.core().Delete(ctx, userID, credentialID, password)
}

func (s *PasskeyService) syncIDSpaceToInner(inner *subpasskey.PasskeyService) {
	if s == nil || inner == nil {
		return
	}
	s.idSpace.mu.Lock()
	if s.idSpace.synced && (s.idSpace.space != s.idSpace.syncedSpace ||
		!s.idSpace.at.Equal(s.idSpace.syncedAt) ||
		!s.idSpace.failAt.Equal(s.idSpace.syncedFailAt)) {
		inner.RestoreIDSpace(s.idSpace.space, s.idSpace.at, s.idSpace.failAt)
		s.idSpace.syncedSpace = s.idSpace.space
		s.idSpace.syncedAt = s.idSpace.at
		s.idSpace.syncedFailAt = s.idSpace.failAt
	}
	s.idSpace.mu.Unlock()
}

func (s *PasskeyService) syncIDSpaceFromInner(inner *subpasskey.PasskeyService) {
	if s == nil || inner == nil {
		return
	}
	curSpace, curAt, curFailAt := inner.SnapshotIDSpace()
	s.idSpace.mu.Lock()
	s.idSpace.space = curSpace
	s.idSpace.at = curAt
	s.idSpace.failAt = curFailAt
	s.idSpace.synced = true
	s.idSpace.syncedSpace = curSpace
	s.idSpace.syncedAt = curAt
	s.idSpace.syncedFailAt = curFailAt
	s.idSpace.mu.Unlock()
}

func (s *PasskeyService) disguiseUserIDSpace(ctx context.Context) int64 {
	if s == nil {
		return subpasskey.DefaultUserIDSpaceFallback
	}
	inner := s.core()
	s.syncIDSpaceToInner(inner)
	space := inner.DisguiseUserIDSpace(ctx)
	s.syncIDSpaceFromInner(inner)
	return space
}

func (s *PasskeyService) DisguiseScope(ctx context.Context, disguise *LoginDisguise, email string, mirror *User) int64 {
	var provider subpasskey.LoginDisguiseProvider
	if disguise != nil {
		provider = disguise
	}
	inner := s.core()
	s.syncIDSpaceToInner(inner)
	scope := inner.DisguiseScope(ctx, provider, email, toPasskeyUserAccount(mirror))
	s.syncIDSpaceFromInner(inner)
	return scope
}

func (s *PasskeyService) BeginDisguisedLogin(
	ctx context.Context,
	disguise *LoginDisguise,
	email string,
	mirror *User,
) (assertion *protocol.CredentialAssertion, sessionToken string, err error) {
	var provider subpasskey.LoginDisguiseProvider
	if disguise != nil {
		provider = disguise
	}
	inner := s.core()
	s.syncIDSpaceToInner(inner)
	assertion, sessionToken, err = inner.BeginDisguisedLogin(ctx, provider, email, toPasskeyUserAccount(mirror))
	s.syncIDSpaceFromInner(inner)
	return assertion, sessionToken, err
}

func (s *PasskeyService) FinishDisguisedLogin(
	ctx context.Context,
	sessionToken string,
	request *http.Request,
	loginScope int64,
) error {
	return s.core().FinishDisguisedLogin(ctx, sessionToken, request, loginScope)
}
