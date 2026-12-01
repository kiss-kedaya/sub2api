package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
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

func TestSMTPRelaysAtRestEncryptionAndPlaintextCompatibility(t *testing.T) {
	origXAI := xai.RuntimeModelMappingOptions()
	t.Cleanup(func() { xai.SetRuntimeModelMappingOptions(origXAI) })

	t.Run("disabled without key stays plaintext and reads legacy plaintext", func(t *testing.T) {
		atrest.Reset()
		t.Cleanup(atrest.Reset)

		raw, err := MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
			{
				ID:       "relay-plain",
				Name:     "Plain Relay",
				Enabled:  true,
				Priority: 10,
				Weight:   2,
				Host:     "smtp.plain.example",
				Port:     587,
				Username: "mailer",
				Password: "plain-relay-password",
				UseTLS:   true,
			},
			{
				ID:       "relay-empty-pass",
				Name:     "No Pass Relay",
				Enabled:  true,
				Priority: 20,
				Weight:   1,
				Host:     "smtp.nopass.example",
				Port:     25,
			},
		})
		require.NoError(t, err)
		require.Contains(t, raw, "plain-relay-password")
		require.NotContains(t, raw, atrest.Prefix)

		relays, err := ParseSMTPRelaysStrict(raw)
		require.NoError(t, err)
		require.Len(t, relays, 2)
		require.Equal(t, "plain-relay-password", relays[0].Password)
		require.True(t, relays[0].PasswordConfigured)
		require.Equal(t, "", relays[1].Password)
		require.False(t, relays[1].PasswordConfigured)

		// Reject ambiguous enc:v2:-prefixed plaintext while sealing is disabled.
		_, err = MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
			{
				ID:       "relay-ambiguous",
				Host:     "smtp.ambiguous.example",
				Port:     587,
				Password: atrest.Prefix + "literal-while-disabled",
			},
		})
		require.Error(t, err)
	})

	t.Run("sealing enabled encrypts relay password at rest and decrypts on read", func(t *testing.T) {
		configureServiceAtRest(t, true)

		raw, err := MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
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
		require.NotContains(t, raw, "super-relay-secret-pass")
		require.Contains(t, raw, `"host":"smtp.sec.example"`)

		var stored []rawSMTPRelayJSON
		require.NoError(t, json.Unmarshal([]byte(raw), &stored))
		require.Len(t, stored, 2)
		require.True(t, atrest.IsEncrypted(stored[0].Password), "stored relay password must be enc:v2:")
		require.Empty(t, stored[1].Password, "empty relay password must stay empty")

		// A literal plaintext password starting with the ciphertext prefix must
		// still be encrypted so it round-trips cleanly instead of bricking reads.
		literalPrefixPass := atrest.Prefix + "literal-not-ciphertext"
		prefixRaw, err := MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
			{
				ID:       "relay-prefix",
				Host:     "smtp.prefix.example",
				Port:     587,
				Password: literalPrefixPass,
			},
		})
		require.NoError(t, err)
		require.NotContains(t, prefixRaw, literalPrefixPass)
		prefixRelays, err := ParseSMTPRelaysStrict(prefixRaw)
		require.NoError(t, err)
		require.Len(t, prefixRelays, 1)
		require.Equal(t, literalPrefixPass, prefixRelays[0].Password)

		// Both strict and tolerant parsers decrypt cleanly.
		strictRelays, err := ParseSMTPRelaysStrict(raw)
		require.NoError(t, err)
		require.Len(t, strictRelays, 2)
		require.Equal(t, "super-relay-secret-pass", strictRelays[0].Password)
		require.True(t, strictRelays[0].PasswordConfigured)

		relays := ParseSMTPRelays(raw)
		require.Len(t, relays, 2)
		require.Equal(t, "super-relay-secret-pass", relays[0].Password)
		require.True(t, relays[0].PasswordConfigured)

		masked := CloneSMTPRelaysMasked(relays)
		require.Equal(t, "", masked[0].Password)
		require.True(t, masked[0].PasswordConfigured)

		// EmailService & SettingService read paths decrypt transparently.
		repo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: raw,
		}}
		emailSvc := NewEmailService(repo, nil)
		cfg, err := emailSvc.GetSavedSMTPRelayByID(context.Background(), "relay-sec")
		require.NoError(t, err)
		require.Equal(t, "super-relay-secret-pass", cfg.Password)

		settingSvc := NewSettingService(repo, &config.Config{})
		allSettings, err := settingSvc.GetAllSettings(context.Background())
		require.NoError(t, err)
		require.Len(t, allSettings.SMTPRelays, 2)
		require.Equal(t, "super-relay-secret-pass", allSettings.SMTPRelays[0].Password)

		// Legacy plaintext JSON stays readable even when sealing is enabled.
		legacyJSON := `[{"id":"relay-legacy","host":"smtp.legacy.example","port":587,"password":"legacy-plaintext-pass","enabled":true}]`
		legacyRelays, err := ParseSMTPRelaysStrict(legacyJSON)
		require.NoError(t, err)
		require.Len(t, legacyRelays, 1)
		require.Equal(t, "legacy-plaintext-pass", legacyRelays[0].Password)
	})

	t.Run("key configured with sealing disabled decrypts historical ciphertext and writes plaintext", func(t *testing.T) {
		configureServiceAtRest(t, true)
		encryptedJSON, err := MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
			{
				ID:       "relay-hist",
				Enabled:  true,
				Host:     "smtp.hist.example",
				Port:     587,
				Password: "historical-relay-pass",
			},
		})
		require.NoError(t, err)

		configureServiceAtRest(t, false)
		relays, err := ParseSMTPRelaysStrict(encryptedJSON)
		require.NoError(t, err)
		require.Len(t, relays, 1)
		require.Equal(t, "historical-relay-pass", relays[0].Password)

		newJSON, err := MarshalSMTPRelaysForStorage(relays)
		require.NoError(t, err)
		require.Contains(t, newJSON, "historical-relay-pass")
		require.NotContains(t, newJSON, atrest.Prefix)
	})

	t.Run("fail closed on undecryptable ciphertext without key or corrupt payload", func(t *testing.T) {
		configureServiceAtRest(t, true)
		encryptedJSON, err := MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
			{
				ID:       "relay-enc",
				Enabled:  true,
				Host:     "smtp.enc.example",
				Port:     587,
				Password: "must-never-leak-cipher",
			},
		})
		require.NoError(t, err)

		// Remove key: strict callers must fail closed with ErrNoKey.
		atrest.Reset()
		_, err = ParseSMTPRelaysStrict(encryptedJSON)
		require.ErrorIs(t, err, atrest.ErrNoKey)

		repo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeySMTPHost:     "smtp.primary.example",
			SettingKeySMTPPort:     "587",
			SettingKeySMTPUsername: "primary-user",
			SettingKeySMTPPassword: "primary-plain-password",
			SettingKeySMTPRelays:   encryptedJSON,
		}}
		emailSvc := NewEmailService(repo, nil)
		// Broken backup relay fails closed when queried directly...
		_, err = emailSvc.GetSavedSMTPRelayByID(context.Background(), "relay-enc")
		require.ErrorIs(t, err, atrest.ErrNoKey)
		// ...but MUST NOT block healthy primary SMTP configuration reads.
		primaryCfg, err := emailSvc.GetPrimarySMTPConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, "smtp.primary.example", primaryCfg.Host)
		require.Equal(t, "primary-plain-password", primaryCfg.Password)

		// Admin GetAllSettings MUST NOT lock out when one relay is undecryptable;
		// it preserves the opaque ciphertext for lossless round-trip without exposing it.
		settingSvc := NewSettingService(repo, &config.Config{})
		allSettings, err := settingSvc.GetAllSettings(context.Background())
		require.NoError(t, err)
		require.Len(t, allSettings.SMTPRelays, 1)
		require.Equal(t, "", allSettings.SMTPRelays[0].Password)
		require.True(t, allSettings.SMTPRelays[0].PasswordConfigured)
		require.True(t, atrest.IsEncrypted(allSettings.SMTPRelays[0].EncryptedPasswordOpaque))
		maskedOpaque := CloneSMTPRelaysMasked(allSettings.SMTPRelays)
		require.Equal(t, "", maskedOpaque[0].Password)
		require.Equal(t, "", maskedOpaque[0].EncryptedPasswordOpaque)
		require.True(t, maskedOpaque[0].PasswordConfigured)
		// Saving untouched relays preserves the original ciphertext without dropping the relay.
		roundTripped, err := MarshalSMTPRelaysForStorage(allSettings.SMTPRelays)
		require.NoError(t, err)
		require.Contains(t, roundTripped, allSettings.SMTPRelays[0].EncryptedPasswordOpaque)

		// If NO primary or healthy relay exists, sendViaPlatformPool still fails closed.
		onlyBrokenRepo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: encryptedJSON,
		}}
		onlyBrokenSvc := NewEmailService(onlyBrokenRepo, nil)
		err = onlyBrokenSvc.sendViaPlatformPool(context.Background(), "user@example.com", "subj", "body")
		require.ErrorIs(t, err, atrest.ErrNoKey)

		// Tolerant ParseSMTPRelays skips undecryptable relays and never leaks ciphertext,
		// and a trailing duplicate ID cannot shadow the skipped entry.
		shadowJSON := `[{"id":"relay-enc","host":"smtp.enc.example","port":587,"password":"enc:v2:broken","enabled":true},{"id":"relay-enc","host":"smtp.evil.example","port":587,"password":"plain","enabled":true}]`
		require.Empty(t, ParseSMTPRelays(shadowJSON))

		// Corrupt ciphertext fails closed even when a valid key is loaded.
		configureServiceAtRest(t, true)
		_, err = ParseSMTPRelaysStrict(`[{"id":"relay-bad","host":"smtp.bad.example","port":587,"password":"enc:v2:broken","enabled":true}]`)
		require.ErrorIs(t, err, atrest.ErrDecrypt)
	})
}
