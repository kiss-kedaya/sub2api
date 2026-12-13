package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

const serviceTestAtRestKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func configureServiceAtRest(t *testing.T, sealing bool) {
	t.Helper()
	cipher, err := atrest.New(serviceTestAtRestKeyHex)
	require.NoError(t, err)
	atrest.Configure(cipher)
	atrest.SetSealingEnabled(sealing)
	t.Cleanup(atrest.Reset)
}

func TestSettingService_SMTPRelaysAtRestRoundTripAndOpaquePreservation(t *testing.T) {
	origXAI := xai.RuntimeModelMappingOptions()
	t.Cleanup(func() { xai.SetRuntimeModelMappingOptions(origXAI) })

	configureServiceAtRest(t, true)
	raw, err := email.MarshalSMTPRelaysForStorage([]email.SMTPRelayConfig{
		{
			ID:       "relay-sec",
			Name:     "Encrypted Relay",
			Enabled:  true,
			Priority: 10,
			Weight:   5,
			Host:     "smtp.sec.example",
			Port:     587,
			Username: "mailer-sec",
			Password: "super-relay-secret-pass",
			From:     "noreply@sec.example",
			UseTLS:   true,
		},
		{
			ID:       "relay-empty",
			Name:     "Empty Pass Relay",
			Enabled:  true,
			Priority: 20,
			Weight:   1,
			Host:     "smtp.empty.example",
			Port:     587,
		},
	})
	require.NoError(t, err)

	repo := &contentModerationTestSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: raw,
	}}
	settingSvc := NewSettingService(repo, &config.Config{})
	allSettings, err := settingSvc.GetAllSettings(context.Background())
	require.NoError(t, err)
	require.Len(t, allSettings.SMTPRelays, 2)
	require.Equal(t, "super-relay-secret-pass", allSettings.SMTPRelays[0].Password)

	// Without key, Admin GetAllSettings preserves opaque ciphertext for lossless round-trip.
	atrest.Reset()
	allSettings, err = settingSvc.GetAllSettings(context.Background())
	require.NoError(t, err)
	require.Len(t, allSettings.SMTPRelays, 2)
	require.Equal(t, "", allSettings.SMTPRelays[0].Password)
	require.True(t, allSettings.SMTPRelays[0].PasswordConfigured)
	require.True(t, atrest.IsEncrypted(allSettings.SMTPRelays[0].EncryptedPasswordOpaque))
	maskedOpaque := email.CloneSMTPRelaysMasked(allSettings.SMTPRelays)
	require.Equal(t, "", maskedOpaque[0].Password)
	require.Equal(t, "", maskedOpaque[0].EncryptedPasswordOpaque)
	require.True(t, maskedOpaque[0].PasswordConfigured)
	roundTripped, err := email.MarshalSMTPRelaysForStorage(allSettings.SMTPRelays)
	require.NoError(t, err)
	require.Contains(t, roundTripped, allSettings.SMTPRelays[0].EncryptedPasswordOpaque)
}
