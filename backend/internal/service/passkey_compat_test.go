//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type passkeyCompatUserRepo struct {
	UserRepository
	user *User
}

func (r *passkeyCompatUserRepo) GetByID(context.Context, int64) (*User, error) {
	return r.user, nil
}

type passkeyCompatRepo struct {
	PasskeyRepository
	handleCalled bool
	deleteCalled bool
}

func (r *passkeyCompatRepo) EnsureUserHandle(_ context.Context, _ int64, candidate []byte) ([]byte, error) {
	r.handleCalled = true
	return candidate, nil
}

func (r *passkeyCompatRepo) ListByUserID(context.Context, int64) ([]PasskeyCredentialRecord, error) {
	return nil, nil
}

func (r *passkeyCompatRepo) Delete(context.Context, int64, int64) error {
	r.deleteCalled = true
	return nil
}

type passkeyCompatSessions struct {
	PasskeySessionStore
}

func (passkeyCompatSessions) Store(context.Context, *PasskeySession, time.Duration) (string, error) {
	return "compat-session-token", nil
}

func TestPasskeyServiceCompatBridge(t *testing.T) {
	user := &User{ID: 7, Email: "compat@example.com", Status: StatusActive}
	require.NoError(t, user.SetPassword("secret-pass"))

	repo := &passkeyCompatRepo{}
	svc, err := NewPasskeyService(&config.Config{WebAuthn: config.WebAuthnConfig{
		Enabled:       true,
		RPDisplayName: "Sub2API",
		RPID:          "sub2api.example.com",
		RPOrigins:     []string{"https://sub2api.example.com"},
	}}, repo, passkeyCompatSessions{}, &passkeyCompatUserRepo{user: user})
	require.NoError(t, err)
	require.True(t, svc.Enabled())

	creation, token, err := svc.BeginRegistration(context.Background(), user.ID, "secret-pass")
	require.NoError(t, err)
	require.NotNil(t, creation)
	require.Equal(t, "compat-session-token", token)
	require.True(t, repo.handleCalled)

	require.NoError(t, svc.Delete(context.Background(), user.ID, 1, "secret-pass"))
	require.True(t, repo.deleteCalled)

	disguise := NewLoginDisguise("compat-disguise-secret-32-bytes!!")
	require.Equal(t, user.ID, svc.DisguiseScope(context.Background(), disguise, user.Email, user))
}
