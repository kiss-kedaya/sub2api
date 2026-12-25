package cryptopay

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/notify"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type configCASStore struct {
	value    *string
	expected *string
	writes   int
}

func (s *configCASStore) GetCryptoSetting(context.Context, string) (string, error) {
	return "", errors.New("updates must not use the cached read")
}

func (s *configCASStore) SetCryptoSetting(context.Context, string, string) error {
	return errors.New("updates must not use an unconditional write")
}

func (s *configCASStore) GetCryptoSettingUncached(context.Context, string) (string, error) {
	if s.value == nil {
		return "", ErrSettingNotFound
	}
	return *s.value, nil
}

func (s *configCASStore) CompareAndSwapCryptoSetting(_ context.Context, _ string, expected *string, value string) (bool, error) {
	s.expected = expected
	if (expected == nil) != (s.value == nil) || (expected != nil && *expected != *s.value) {
		return false, nil
	}
	s.writes++
	s.value = &value
	return true, nil
}

func TestConfigCASMatchesExactStoredJSONInsteadOfNormalizedEncoding(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	raw := " {\n  \"rpc\": {\"bsc\": \"https://fixture.test\"}, \"enabled\": false\n}\n"
	store := &configCASStore{value: &raw}
	cfg, expected, err := LoadConfigForUpdate(t.Context(), store)
	require.NoError(t, err)
	require.NotNil(t, expected)
	require.Equal(t, raw, *expected)
	cfg.SweepAuto = true
	require.NoError(t, SaveConfigIfUnchanged(t.Context(), store, cfg, expected))
	require.Equal(t, raw, *store.expected)
	require.Equal(t, 1, store.writes)
}

func TestConfigCASFirstSaveRejectsAnotherReplicaInitialization(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	store := &configCASStore{}
	first, firstExpected, err := LoadConfigForUpdate(t.Context(), store)
	require.NoError(t, err)
	require.Nil(t, firstExpected)
	second, secondExpected, err := LoadConfigForUpdate(t.Context(), store)
	require.NoError(t, err)
	require.Nil(t, secondExpected)
	first.RPC[ChainBSC] = "https://first.example.test"
	require.NoError(t, SaveConfigIfUnchanged(t.Context(), store, first, firstExpected))
	stored := *store.value
	second.HotWalletEVM = "0x2222222222222222222222222222222222222222"
	require.ErrorIs(t, SaveConfigIfUnchanged(t.Context(), store, second, secondExpected), ErrConfigConflict)
	require.Equal(t, 1, store.writes)
	require.Equal(t, stored, *store.value)
}

type nonAtomicConfigStore struct{}

func (nonAtomicConfigStore) GetCryptoSetting(context.Context, string) (string, error) {
	panic("must not downgrade to a cached read")
}

func (nonAtomicConfigStore) SetCryptoSetting(context.Context, string, string) error {
	panic("must not downgrade to an unconditional write")
}

func TestConfigCASDoesNotDowngradeUnsupportedOrReadOnlyStores(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	store := nonAtomicConfigStore{}
	_, _, err := LoadConfigForUpdate(t.Context(), store)
	require.ErrorIs(t, err, ErrAtomicSettingUnavailable)
	require.ErrorIs(t, SaveConfigIfUnchanged(t.Context(), store, DefaultCryptoConfig(), nil), ErrAtomicSettingUnavailable)
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "false")
	require.ErrorIs(t, SaveConfigIfUnchanged(t.Context(), store, DefaultCryptoConfig(), nil), mode.ErrReadOnly)
}

// An operator (or another replica) can turn the channel on after this request
// read its snapshot. The conditional write must then conflict instead of
// restoring the stale enabled=false value it was built from.
func TestConfigCASDoesNotRestoreStaleEnableFlag(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	stale := `{"enabled":false,"chains":["bsc"]}`
	fresh := `{"enabled":true,"chains":["bsc"]}`
	store := &configCASStore{value: &stale}
	cfg, expected, err := LoadConfigForUpdate(t.Context(), store)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
	// The admin switch lands after the snapshot this save is based on.
	store.value = &fresh
	cfg.ScanRange[ChainBSC] = 1500
	require.ErrorIs(t, SaveConfigIfUnchanged(t.Context(), store, cfg, expected), ErrConfigConflict)
	require.Equal(t, 0, store.writes)
	require.Equal(t, fresh, *store.value, "the newer enabled=true row must survive the stale writer")
}

// A legacy deployment with a previously saved public http:// explorer or Bark
// webhook URL must still load cleanly on upgrade (so boot/reload and Admin API
// patching are not locked out), while saving http:// or sending credentials
// over http:// at runtime remains strictly rejected.
func TestLegacyHTTPConfigLoadsForPatchToHTTPSWhileRuntimeAndSavesRejectHTTP(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	legacyRaw := `{
		"enabled": true,
		"chains": ["bsc"],
		"explorer_api_key": "legacy-secret-key",
		"explorer_api_url": {"bsc": "http://api.bscscan.com/v2/api"},
		"notify": {"enabled": true, "webhook_url": "http://api.day.app/legacy-bark-secret"}
	}`

	// 1. LoadConfig tolerates legacy public http:// so boot/reload never locks out.
	readStore := &recordingSettingStore{raw: legacyRaw}
	loaded, err := LoadConfig(t.Context(), readStore)
	require.NoError(t, err)
	require.Equal(t, "http://api.bscscan.com/v2/api", loaded.ExplorerAPIURL[ChainBSC])
	require.NotNil(t, loaded.Notify)
	require.Equal(t, "http://api.day.app/legacy-bark-secret", loaded.Notify.WebhookURL)

	// 2. Runtime clients still refuse plaintext http:// with zero credential leak.
	_, expErr := newExplorerClient(loaded)
	require.Error(t, expErr)
	require.NotContains(t, expErr.Error(), "legacy-secret-key")

	notifyErr := notify.NewWebhookSink().Send(t.Context(), notify.Config{
		Enabled:    true,
		WebhookURL: loaded.Notify.WebhookURL,
	}, notify.Event{Event: "signer.setup"})
	require.ErrorIs(t, notifyErr, urlvalidator.ErrOutboundTargetNotAllowed)
	require.NotContains(t, notifyErr.Error(), "legacy-bark-secret")

	// 3. LoadConfigForUpdate succeeds so admins can patch http:// -> https://.
	casStore := &configCASStore{value: &legacyRaw}
	existing, expected, err := LoadConfigForUpdate(t.Context(), casStore)
	require.NoError(t, err)
	require.NotNil(t, expected)

	// Saving back without migrating to https:// is strictly rejected.
	require.Error(t, SaveConfigIfUnchanged(t.Context(), casStore, existing, expected))
	require.Equal(t, 0, casStore.writes)

	// Patching both URLs to https:// succeeds via CAS.
	patchedExplorer := map[string]string{ChainBSC: "https://api.bscscan.com/v2/api"}
	patched := CryptoConfigPatch{
		ExplorerAPIURL: &patchedExplorer,
		Notify:         &CryptoNotifyConfig{Enabled: true, WebhookURL: "https://api.day.app/upgraded-bark-key"},
	}.Apply(existing)
	require.NoError(t, SaveConfigIfUnchanged(t.Context(), casStore, patched, expected))
	require.Equal(t, 1, casStore.writes)

	// 4. Private/loopback/control-char http:// URLs remain rejected even on read.
	for _, badRaw := range []string{
		`{"explorer_api_url":{"bsc":"http://127.0.0.1:8080/api"}}`,
		`{"notify":{"enabled":true,"webhook_url":"http://169.254.169.254/latest/meta-data"}}`,
		`{"notify":{"enabled":true,"webhook_url":"http://api.day.app/key\r\n"}}`,
	} {
		_, readErr := LoadConfig(t.Context(), &recordingSettingStore{raw: badRaw})
		require.Error(t, readErr, "unsafe legacy URL must still be rejected on read: %s", badRaw)
	}
}

func TestSharedAddressEnvDisablePreservesStoredBlockAcrossAdminSave(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	t.Setenv(EnvSharedAddressDisabled, "true")
	raw := `{"enabled":false,"chains":["bsc"],"rpc":{"bsc":"https://bsc-dataseed.binance.org"},"shared_address":{"enabled":true,"chains":{"bsc":{"enabled":true,"receive_address":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","tokens":["USDT"]}}}}`
	store := &configCASStore{value: &raw}

	loaded, expected, err := LoadConfigForUpdate(t.Context(), store)
	require.NoError(t, err)
	require.NotNil(t, loaded.SharedAddress)
	require.False(t, loaded.SharedAddress.Enabled)
	require.False(t, loaded.SharedAddressEnabled())

	// Saving an unrelated field must not delete the operator's stored shared
	// addresses; otherwise drainable shared orders lose discovery permanently.
	loaded.RPCThrottleMs = 25
	require.NoError(t, SaveConfigIfUnchanged(t.Context(), store, loaded, expected))
	require.Equal(t, 1, store.writes)
	require.Contains(t, *store.value, `"shared_address"`)
	require.Contains(t, *store.value, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")

	reloaded, err := LoadConfig(t.Context(), &recordingSettingStore{raw: *store.value})
	require.NoError(t, err)
	require.NotNil(t, reloaded.SharedAddress)
	require.False(t, reloaded.SharedAddressEnabled())
	require.Equal(t, "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", reloaded.SharedAddress.Chains[ChainBSC].ReceiveAddress)
}

func TestSharedAddressEnvDisableValidatesBlockOnWrite(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	t.Setenv(EnvSharedAddressDisabled, "true")
	raw := `{"enabled":false,"chains":["bsc"],"rpc":{"bsc":"https://bsc-dataseed.binance.org"},"shared_address":{"enabled":true,"min_amount":-1,"chains":{"bsc":{"enabled":true,"receive_address":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","tokens":["USDT"]}}}}`

	// A stored row written before the switch is still readable for drain work.
	loaded, err := LoadConfig(t.Context(), &recordingSettingStore{raw: raw})
	require.NoError(t, err)
	require.NotNil(t, loaded.SharedAddress)

	// A write request carrying the same invalid block must be rejected instead
	// of persisting values no later read can repair.
	_, err = NormalizeConfig(loaded)
	require.Error(t, err)
	require.Contains(t, err.Error(), "min_amount")
}

func TestSharedAddressEnvDisableWithoutBlockDoesNotPanic(t *testing.T) {
	t.Setenv(EnvSharedAddressDisabled, "true")
	cfg := DefaultCryptoConfig()
	require.Nil(t, cfg.SharedAddress)

	for _, forRead := range []bool{true, false} {
		err := normalizeSharedAddressConfig(&cfg, DefaultCryptoConfig(), forRead)
		require.NoError(t, err)
		require.Nil(t, cfg.SharedAddress)
	}
	_, err := NormalizeConfig(DefaultCryptoConfig())
	require.NoError(t, err)
}
