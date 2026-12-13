//go:build unit

package totp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFreshNotificationCodeReusesSharedReplayAndAttemptGuards(t *testing.T) {
	for _, role := range []string{"user", RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			encrypted := "encrypted:" + testReplaySecret
			repo := &totpVMUserRepoStub{
				user: &UserAccount{
					ID:                  7,
					Email:               "u@example.com",
					Role:                role,
					Admin:               role == RoleAdmin,
					Active:              true,
					TotpEnabled:         true,
					TotpSecretEncrypted: &encrypted,
				},
			}
			svc := NewTotpService(repo, totpDisableTestEncryptor{}, newReplayTestCache(), &totpTestSettingsStub{totpEnabled: true}, nil, nil)
			svc.SetCryptoSecurity(newStubCryptoSecurity())

			code := generateTestTOTPCode(t, testReplaySecret)
			require.NoError(t, svc.VerifyFreshCode(context.Background(), 7, code))
			require.ErrorIs(t, svc.VerifyFreshCode(context.Background(), 7, code), ErrTotpCodeReplayed)
		})
	}

	// VerifyFreshCode shares replay marker with cryptoSecurity.Consume and rejects unbound TOTP.
	encrypted := "encrypted:" + testReplaySecret
	repo := &totpVMUserRepoStub{
		user: &UserAccount{
			ID:                  7,
			Role:                RoleAdmin,
			Admin:               true,
			Active:              true,
			TotpEnabled:         true,
			TotpSecretEncrypted: &encrypted,
		},
	}
	cs := newStubCryptoSecurity()
	svc := NewTotpService(repo, totpDisableTestEncryptor{}, newReplayTestCache(), &totpTestSettingsStub{totpEnabled: true}, nil, nil)
	svc.SetCryptoSecurity(cs)
	code := generateTestTOTPCode(t, testReplaySecret)
	counter, err := svc.VerifyLoginCode(context.Background(), 7, code)
	require.NoError(t, err)
	require.NoError(t, cs.Consume(context.Background(), 7, counter, code))
	require.ErrorIs(t, svc.VerifyFreshCode(context.Background(), 7, code), ErrTotpCodeReplayed)

	// Unbound TOTP returns ErrTotpNotSetup.
	repoDisabled := &totpVMUserRepoStub{
		user: &UserAccount{ID: 7, Role: "user", Active: true, TotpEnabled: false},
	}
	svcDisabled := NewTotpService(repoDisabled, totpDisableTestEncryptor{}, newReplayTestCache(), &totpTestSettingsStub{totpEnabled: true}, nil, nil)
	svcDisabled.SetCryptoSecurity(newStubCryptoSecurity())
	require.ErrorIs(t, svcDisabled.VerifyFreshCode(context.Background(), 7, code), ErrTotpNotSetup)
}
