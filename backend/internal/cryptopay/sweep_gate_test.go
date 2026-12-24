package cryptopay

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

const gateTestEVM = "0x1111111111111111111111111111111111111111"

// The sweep gate matrix is the contract the console renders: exactly one stable
// reason code per blocking prerequisite, and Ready only when every one passes.
func TestEvaluateSweepGateMatrix(t *testing.T) {
	ready := SweepGateInput{
		WalletAvailable:       true,
		ChannelEnabled:        true,
		WalletReady:           true,
		DestinationConfigured: true,
		DestinationLocked:     true,
	}
	tests := map[string]struct {
		mutate func(*SweepGateInput)
		reason string
		ready  bool
	}{
		"all prerequisites met": {
			mutate: func(*SweepGateInput) {},
			reason: SweepGateReady,
			ready:  true,
		},
		"wallet status unavailable": {
			mutate: func(in *SweepGateInput) { in.WalletAvailable = false },
			reason: SweepGateWalletUnavailable,
		},
		"destination missing": {
			mutate: func(in *SweepGateInput) { in.DestinationConfigured = false },
			reason: SweepGateDestinationMissing,
		},
		"destination drifted from the pinned lock": {
			mutate: func(in *SweepGateInput) { in.DestinationError = ErrSweepDestinationLocked },
			reason: SweepGateDestinationMismatch,
		},
		"destination malformed": {
			mutate: func(in *SweepGateInput) { in.DestinationError = errSweepReadyDestinationInvalid },
			reason: SweepGateDestinationInvalid,
		},
		"channel switch off": {
			mutate: func(in *SweepGateInput) { in.ChannelEnabled = false },
			reason: SweepGateChannelDisabled,
		},
		"security guard paused the channel": {
			mutate: func(in *SweepGateInput) { in.SecurityLocked = true },
			reason: SweepGateSecurityLocked,
		},
		"v3 vault locked - needs verify and unlock": {
			mutate: func(in *SweepGateInput) {
				in.WalletReady = false
				in.SignerLocked = true
			},
			reason: SweepGateSignerLocked,
		},
		"vault not ready without a lock": {
			mutate: func(in *SweepGateInput) { in.WalletReady = false },
			reason: SweepGateWalletNotReady,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			in := ready
			tc.mutate(&in)
			gate := EvaluateSweepGate(in)
			require.Equal(t, tc.reason, gate.Reason)
			require.Equal(t, tc.ready, gate.Ready)
			require.Equal(t, in.DestinationConfigured, gate.DestinationConfigured)
			require.Equal(t, in.DestinationLocked, gate.DestinationLocked)
			require.Equal(t, in.SignerUnlockedUntil, gate.SignerUnlockedUntil)
		})
	}
}

// The unlocked lease is reported verbatim so the console can count down by the
// server's deadline instead of inventing its own 15:00.
func TestEvaluateSweepGatePublishesTheUnlockDeadline(t *testing.T) {
	gate := EvaluateSweepGate(SweepGateInput{
		WalletAvailable:       true,
		WalletReady:           true,
		ChannelEnabled:        true,
		DestinationConfigured: true,
		DestinationLocked:     true,
		SignerUnlockedUntil:   "2026-11-23T01:00:00Z",
	})
	require.True(t, gate.Ready)
	require.Equal(t, "2026-11-23T01:00:00Z", gate.SignerUnlockedUntil)

	locked := EvaluateSweepGate(SweepGateInput{
		WalletAvailable:       true,
		SignerLocked:          true,
		ChannelEnabled:        true,
		DestinationConfigured: true,
		DestinationLocked:     true,
	})
	require.False(t, locked.Ready)
	require.True(t, locked.SignerLocked)
	require.Empty(t, locked.SignerUnlockedUntil)
}

func TestValidateSweepReadyKeepsStableSentinels(t *testing.T) {
	require.ErrorIs(t, CryptoConfig{}.ValidateSweepReady(), errSweepReadyDestinationMissing)

	invalid := CryptoConfig{HotWalletEVM: "0xnot-an-address"}
	require.ErrorIs(t, invalid.ValidateSweepReady(), errSweepReadyDestinationInvalid)

	pinned := CryptoConfig{
		HotWalletEVM: gateTestEVM,
		SweepDestinationLock: &SweepDestinationLock{
			EVM: "0x2222222222222222222222222222222222222222",
		},
	}
	require.ErrorIs(t, pinned.ValidateSweepReady(), ErrSweepDestinationLocked)
}

func TestEvaluateSweepGateMode3ForwarderMatrix(t *testing.T) {
	base := SweepGateInput{
		WalletAvailable:         true,
		ChannelEnabled:          true,
		WalletReady:             false,
		SignerLocked:            true,
		DestinationConfigured:   true,
		DestinationLocked:       true,
		ForwarderSweepAvailable: true,
	}

	t.Run("sealed v3 vault with Mode 3 forwarder ready returns Ready=true ForwarderOnly=true", func(t *testing.T) {
		gate := EvaluateSweepGate(base)
		require.True(t, gate.Ready)
		require.True(t, gate.ForwarderOnly)
		require.Empty(t, gate.Reason)
		require.True(t, gate.SignerLocked)
	})

	t.Run("wallet not ready without signer lock still allows Mode 3 ForwarderOnly", func(t *testing.T) {
		in := base
		in.SignerLocked = false
		gate := EvaluateSweepGate(in)
		require.True(t, gate.Ready)
		require.True(t, gate.ForwarderOnly)
		require.Empty(t, gate.Reason)
	})

	t.Run("unlocked wallet with Mode 3 enabled returns Ready=true ForwarderOnly=false", func(t *testing.T) {
		in := base
		in.SignerLocked = false
		in.WalletReady = true
		gate := EvaluateSweepGate(in)
		require.True(t, gate.Ready)
		require.False(t, gate.ForwarderOnly)
		require.Empty(t, gate.Reason)
	})

	t.Run("security lock still blocks and takes priority over channel_disabled even when ForwarderSweepAvailable=true", func(t *testing.T) {
		in := base
		in.SecurityLocked = true
		gate := EvaluateSweepGate(in)
		require.False(t, gate.Ready)
		require.False(t, gate.ForwarderOnly)
		require.Equal(t, SweepGateSecurityLocked, gate.Reason)

		inBoth := in
		inBoth.ChannelEnabled = false
		gateBoth := EvaluateSweepGate(inBoth)
		require.False(t, gateBoth.Ready)
		require.False(t, gateBoth.ForwarderOnly)
		require.Equal(t, SweepGateSecurityLocked, gateBoth.Reason)
	})

	t.Run("channel disabled still blocks even when ForwarderSweepAvailable=true", func(t *testing.T) {
		in := base
		in.ChannelEnabled = false
		gate := EvaluateSweepGate(in)
		require.False(t, gate.Ready)
		require.False(t, gate.ForwarderOnly)
		require.Equal(t, SweepGateChannelDisabled, gate.Reason)
	})

	t.Run("destination mismatch or invalid still blocks even when ForwarderSweepAvailable=true", func(t *testing.T) {
		inMismatch := base
		inMismatch.DestinationError = ErrSweepDestinationLocked
		gate := EvaluateSweepGate(inMismatch)
		require.False(t, gate.Ready)
		require.False(t, gate.ForwarderOnly)
		require.Equal(t, SweepGateDestinationMismatch, gate.Reason)

		inInvalid := base
		inInvalid.DestinationError = errSweepReadyDestinationInvalid
		gate = EvaluateSweepGate(inInvalid)
		require.False(t, gate.Ready)
		require.False(t, gate.ForwarderOnly)
		require.Equal(t, SweepGateDestinationInvalid, gate.Reason)
	})

	t.Run("wallet unavailable still blocks even when ForwarderSweepAvailable=true", func(t *testing.T) {
		in := base
		in.WalletAvailable = false
		gate := EvaluateSweepGate(in)
		require.False(t, gate.Ready)
		require.False(t, gate.ForwarderOnly)
		require.Equal(t, SweepGateWalletUnavailable, gate.Reason)
	})
}

func TestServiceSweepGatePureMode3SealedVaultAndCrossNodeSecurityLock(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "true")

	masterHex := strings.Repeat("55", 32)
	hub := common.HexToAddress("0x5B5EeCC35819521A34958c7E44f36430e86FF774")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	opSigner, err := forwarder.NewOperatorSignerFromHex(
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		map[int64][]common.Address{56: {hub}},
	)
	require.NoError(t, err)
	defer opSigner.Close()

	// Sealed v3 vault ciphertext (prefix triggers locked v3 path without needing Share B).
	v3VaultRaw := "sub2api-wallet:v3:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 48))

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	w := wallet.New(db, masterHex)
	w.EnableSecurityMonitoring()
	w.SetEnabled(true)
	w.SetForwarderEnabled(true)

	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.HotWalletEVM = "" // pure Mode 3: empty HotWalletEVM!
	cfg.HotWalletSolana = ""
	cfg.Chains = []string{ChainBSC}
	cfg.EVMForwarder = &EVMForwarderConfig{
		Enabled:      true,
		Treasury:     treasury.Hex(),
		InitCodeHash: "0x" + strings.Repeat("ab", 32),
		HubAddresses: map[string]string{ChainBSC: hub.Hex()},
	}

	svc := &Service{
		db:              db,
		wallet:          w,
		config:          cfg,
		forwarderSigner: opSigner,
	}

	expectV3Prelude := func() {
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
			WillReturnRows(sqlmock.NewRows([]string{"value"}))
	}
	expectV3FullSecurity := func(secEnvelope, ver string) {
		mock.ExpectQuery(`SELECT value, COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
			WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value", "ver"}).AddRow(secEnvelope, ver))
	}
	expectV3VersionProbe := func(ver string) {
		mock.ExpectQuery(`SELECT COALESCE\(updated_at::text \|\| ':' \|\| xmin::text, ''\) FROM settings WHERE key = \$1`).
			WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"ver"}).AddRow(ver))
	}

	// 1) Pure Mode 3 + sealed v3 vault + initialized & unlocked persisted security -> Ready=true, ForwarderOnly=true!
	unlockedEnvelope := testSignedSecurityEnvelope(t, masterHex, false, "")
	expectV3Prelude()
	expectV3FullSecurity(unlockedEnvelope, "2026-12-24 17:00:00+00:101")

	gate, err := svc.SweepGate(t.Context())
	require.NoError(t, err)
	require.True(t, gate.Ready, "pure Mode 3 sealed v3 vault must be Ready=true")
	require.True(t, gate.ForwarderOnly)
	require.True(t, gate.ChannelEnabled, "pure Mode 3 must not falsely report channel_disabled")
	require.True(t, gate.SignerLocked)
	require.False(t, gate.SecurityLocked)
	require.Empty(t, gate.Reason)

	// 2) Cross-node persisted security lock on the same sealed v3 vault -> xmin bump -> Ready=false, Reason=security_locked!
	lockedEnvelope := testSignedSecurityEnvelope(t, masterHex, true, "unauthorized_token_outflow")
	expectV3Prelude()
	expectV3VersionProbe("2026-12-24 17:00:05+00:202")
	expectV3FullSecurity(lockedEnvelope, "2026-12-24 17:00:05+00:202")

	lockedGate, err := svc.SweepGate(t.Context())
	require.NoError(t, err)
	require.False(t, lockedGate.Ready)
	require.False(t, lockedGate.ForwarderOnly)
	require.True(t, lockedGate.SecurityLocked)
	require.Equal(t, SweepGateSecurityLocked, lockedGate.Reason)

	// 2b) Second consecutive SweepGate() call (after m.securityStatus is locked and even with cfg.Enabled=false)
	// hits lightweight version probe AND must STILL report security_locked (never shadowed by channel_disabled)!
	svc.mu.Lock()
	svc.config.Enabled = false
	svc.mu.Unlock()
	expectV3Prelude()
	expectV3VersionProbe("2026-12-24 17:00:05+00:202")

	lockedGate2, err := svc.SweepGate(t.Context())
	require.NoError(t, err)
	require.False(t, lockedGate2.Ready)
	require.False(t, lockedGate2.ForwarderOnly)
	require.True(t, lockedGate2.SecurityLocked)
	require.Equal(t, SweepGateSecurityLocked, lockedGate2.Reason)

	// 3) Same sealed v3 vault with cached locked security blocks depositConfirmGate via lightweight probe!
	expectV3Prelude()
	expectV3VersionProbe("2026-12-24 17:00:05+00:202")
	require.ErrorIs(t, svc.depositConfirmGate(t.Context()), ErrDepositConfirmSecurityLocked)

	require.NoError(t, mock.ExpectationsWereMet())
}

func testSignedSecurityEnvelope(t *testing.T, masterHex string, locked bool, reason string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"version":     1,
		"assignments": map[string]any{},
		"pool":        map[string]any{},
		"locked":      locked,
		"reason":      reason,
		"locked_at":   "2026-12-24T16:35:00Z",
	})
	require.NoError(t, err)
	return signTestSecurityPayload(t, masterHex, payload)
}

func signTestSecurityPayload(t *testing.T, masterHex string, payload []byte) string {
	t.Helper()
	master, err := hex.DecodeString(masterHex)
	require.NoError(t, err)
	key, err := hkdf.Key(sha256.New, master, nil, "sub2api/crypto-wallet/security-snapshot/v1", 32)
	require.NoError(t, err)
	mac := hmac.New(sha256.New, key)
	_, err = mac.Write(payload)
	require.NoError(t, err)
	env, err := json.Marshal(map[string]any{
		"payload": json.RawMessage(payload),
		"mac":     hex.EncodeToString(mac.Sum(nil)),
	})
	require.NoError(t, err)
	return string(env)
}
