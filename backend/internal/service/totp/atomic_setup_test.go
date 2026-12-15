//go:build unit

package totp

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	otptotp "github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

type atomicTotpSetupRepo struct {
	mu        sync.Mutex
	user      UserAccount
	bindErr   error
	bindCalls int
}

func (r *atomicTotpSetupRepo) GetByID(context.Context, int64) (*UserAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	user := r.user
	return &user, nil
}

func (r *atomicTotpSetupRepo) BindTotpIfDisabled(_ context.Context, _ int64, secret string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bindCalls++
	if r.bindErr != nil {
		return r.bindErr
	}
	if r.user.TotpEnabled || !r.user.Active {
		return ErrUserSecurityStateChanged
	}
	r.user.TotpEnabled = true
	r.user.TotpSecretEncrypted = &secret
	now := time.Now()
	r.user.TotpEnabledAt = &now
	return nil
}

type atomicTotpSetupCache struct {
	Cache
	session  *TotpSetupSession
	deleted  atomic.Int64
	attempts atomic.Int64
	mu       sync.Mutex
	used     map[string]bool
}

func (c *atomicTotpSetupCache) GetVerifyAttempts(context.Context, int64) (int, error) {
	return int(c.attempts.Load()), nil
}

func (c *atomicTotpSetupCache) IncrementVerifyAttempts(context.Context, int64) (int, error) {
	return int(c.attempts.Add(1)), nil
}

func (c *atomicTotpSetupCache) ClearVerifyAttempts(context.Context, int64) error {
	c.attempts.Store(0)
	return nil
}

func (c *atomicTotpSetupCache) GetSetupSession(context.Context, int64) (*TotpSetupSession, error) {
	session := *c.session
	return &session, nil
}

func (c *atomicTotpSetupCache) DeleteSetupSession(context.Context, int64) error {
	c.deleted.Add(1)
	return nil
}

func (c *atomicTotpSetupCache) MarkLoginCodeUsed(_ context.Context, userID int64, codeDigest string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.used == nil {
		c.used = make(map[string]bool)
	}
	key := codeDigest
	if c.used[key] {
		return false, nil
	}
	c.used[key] = true
	return true, nil
}

type atomicTotpSetupEncryptor struct {
	arrived chan struct{}
	resume  chan struct{}
}

func (e atomicTotpSetupEncryptor) Encrypt(secret string) (string, error) {
	if e.arrived != nil {
		e.arrived <- struct{}{}
		<-e.resume
	}
	return "encrypted:" + secret, nil
}

func (atomicTotpSetupEncryptor) Decrypt(string) (string, error) {
	panic("setup must not decrypt or log the new secret")
}

func newAtomicTotpSetupService(repo UserReader, encryptor SecretEncryptor) (*TotpService, *atomicTotpSetupCache, string) {
	const secret = "JBSWY3DPEHPK3PXP"
	cache := &atomicTotpSetupCache{session: &TotpSetupSession{Secret: secret, SetupToken: "setup-token", CreatedAt: time.Now()}}
	settings := &totpTestSettingsStub{totpEnabled: true}
	return NewTotpService(repo, encryptor, cache, settings, nil, nil), cache, secret
}

func TestTotpCompleteSetupConcurrentRequestsOnlyBindOnce(t *testing.T) {
	repo := &atomicTotpSetupRepo{user: UserAccount{ID: 42, Role: RoleAdmin, Admin: true, Active: true}}
	arrived := make(chan struct{}, 2)
	resume := make(chan struct{})
	svc, cache, secret := newAtomicTotpSetupService(repo, atomicTotpSetupEncryptor{arrived: arrived, resume: resume})
	now := time.Now()
	codeA, err := otptotp.GenerateCode(secret, now)
	require.NoError(t, err)
	codeB, err := otptotp.GenerateCode(secret, now.Add(-30*time.Second))
	require.NoError(t, err)
	results := make(chan error, 2)
	for _, code := range []string{codeA, codeB} {
		code := code
		go func() { results <- svc.CompleteSetup(context.Background(), 42, code, "setup-token") }()
	}
	<-arrived
	<-arrived
	close(resume)
	winners := 0
	for range 2 {
		if err := <-results; err == nil {
			winners++
		} else {
			require.ErrorIs(t, err, ErrUserSecurityStateChanged)
		}
	}
	require.Equal(t, 1, winners)
	// Each verified request consumes the cached setup before writing; the DB
	// precondition remains decisive when both already read that setup.
	require.EqualValues(t, 2, cache.deleted.Load())
	require.True(t, repo.user.TotpEnabled)
	require.NotNil(t, repo.user.TotpSecretEncrypted)
	require.Equal(t, "encrypted:"+secret, *repo.user.TotpSecretEncrypted)
}

func TestTotpCompleteSetupStaleSessionCannotReplaceEnabledAuthenticator(t *testing.T) {
	original := "current-authenticator-secret"
	repo := &atomicTotpSetupRepo{user: UserAccount{ID: 42, Role: RoleAdmin, Admin: true, Active: true, TotpEnabled: true, TotpSecretEncrypted: &original}}
	svc, cache, secret := newAtomicTotpSetupService(repo, atomicTotpSetupEncryptor{})
	code, err := otptotp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	require.ErrorIs(t, svc.CompleteSetup(context.Background(), 42, code, "setup-token"), ErrTotpAlreadyEnabled)
	require.True(t, repo.user.TotpEnabled)
	require.Equal(t, original, *repo.user.TotpSecretEncrypted)
	require.Zero(t, cache.deleted.Load())
}

func TestTotpCompleteSetupFailsClosedWithoutAtomicBinder(t *testing.T) {
	svc, cache, secret := newAtomicTotpSetupService(&totpVMUserRepoStub{user: &UserAccount{ID: 42, Role: RoleAdmin, Admin: true, Active: true}}, atomicTotpSetupEncryptor{})
	code, err := otptotp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	require.ErrorIs(t, svc.CompleteSetup(context.Background(), 42, code, "setup-token"), ErrUserSecurityStateChanged)
	require.Zero(t, cache.deleted.Load())
}

func TestTotpCompleteSetupDatabaseErrorDoesNotMarkBoundAndConsumesSetup(t *testing.T) {
	writeError := errors.New("database write failed")
	repo := &atomicTotpSetupRepo{user: UserAccount{ID: 42, Role: RoleAdmin, Admin: true, Active: true}, bindErr: writeError}
	svc, cache, secret := newAtomicTotpSetupService(repo, atomicTotpSetupEncryptor{})
	code, err := otptotp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	require.ErrorIs(t, svc.CompleteSetup(context.Background(), 42, code, "setup-token"), writeError)
	require.False(t, repo.user.TotpEnabled)
	require.Nil(t, repo.user.TotpSecretEncrypted)
	require.Nil(t, repo.user.TotpEnabledAt)
	// Fail closed: a setup capability is consumed before the database write.
	require.EqualValues(t, 1, cache.deleted.Load())
}
