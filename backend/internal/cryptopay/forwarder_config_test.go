package cryptopay

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeConfigEVMForwarderValidation(t *testing.T) {
	const (
		validTreasury = "0x2222222222222222222222222222222222222222"
		validHub      = "0x1111111111111111111111111111111111111111"
		validInitHash = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		validToken    = "0x55d398326f99059ff775485246999027b3197955"
	)

	// Happy path
	cfg, err := NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC, ChainArbitrum},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     "  " + validTreasury + " ",
			InitCodeHash: "  0xAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA ",
			HubAddresses: map[string]string{
				"BSC":      validHub,
				"arbitrum": validHub,
				"base":     "   ",
			},
			AllowedTokens: map[string][]string{
				"bsc": {validToken, validToken},
			},
		},
	})
	require.NoError(t, err)
	require.True(t, cfg.EVMForwarderEnabled())
	require.Equal(t, validTreasury, cfg.EVMForwarder.Treasury)
	require.Equal(t, validInitHash, cfg.EVMForwarder.InitCodeHash)
	require.Equal(t, map[string]string{"bsc": validHub, "arbitrum": validHub}, cfg.EVMForwarder.HubAddresses)
	require.Equal(t, map[string][]string{"bsc": {validToken}}, cfg.EVMForwarder.AllowedTokens)

	hub, ok := cfg.ForwarderHubForChain(ChainBSC)
	require.True(t, ok)
	require.Equal(t, validHub, hub)
	_, ok = cfg.ForwarderHubForChain(ChainSolana)
	require.False(t, ok)

	allocHub, err := cfg.ForwarderAllocationHub()
	require.NoError(t, err)
	require.Equal(t, validHub, allocHub)

	// ValidateSweepReady allows forwarder treasury when HotWalletEVM is empty
	require.NoError(t, cfg.ValidateSweepReady())

	// Reject Solana in hub_addresses or allowed_tokens
	_, err = NormalizeConfig(CryptoConfig{
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      false,
			HubAddresses: map[string]string{ChainSolana: validHub},
		},
	})
	require.Error(t, err)

	_, err = NormalizeConfig(CryptoConfig{
		EVMForwarder: &EVMForwarderConfig{
			Enabled:       false,
			AllowedTokens: map[string][]string{ChainSolana: {validToken}},
		},
	})
	require.Error(t, err)

	// Reject zero / invalid treasury, hub, initCodeHash, hub==treasury
	badCases := []struct {
		name string
		fc   *EVMForwarderConfig
	}{
		{"zero treasury", &EVMForwarderConfig{Treasury: "0x0000000000000000000000000000000000000000"}},
		{"malformed treasury", &EVMForwarderConfig{Treasury: "0x1234"}},
		{"zero initCodeHash", &EVMForwarderConfig{InitCodeHash: "0x0000000000000000000000000000000000000000000000000000000000000000"}},
		{"short initCodeHash", &EVMForwarderConfig{InitCodeHash: "0xabcd"}},
		{"hub equals treasury", &EVMForwarderConfig{Treasury: validTreasury, HubAddresses: map[string]string{ChainBSC: validTreasury}}},
		{"enabled missing treasury", &EVMForwarderConfig{Enabled: true, InitCodeHash: validInitHash, HubAddresses: map[string]string{ChainBSC: validHub}}},
		{"enabled missing initCodeHash", &EVMForwarderConfig{Enabled: true, Treasury: validTreasury, HubAddresses: map[string]string{ChainBSC: validHub}}},
		{"enabled missing hubs", &EVMForwarderConfig{Enabled: true, Treasury: validTreasury, InitCodeHash: validInitHash}},
		{"bad allowed token", &EVMForwarderConfig{AllowedTokens: map[string][]string{ChainBSC: {"0xnotvalid"}}}},
		{"conflicting hubs when enabled", &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     validTreasury,
			InitCodeHash: validInitHash,
			HubAddresses: map[string]string{
				ChainBSC:      validHub,
				ChainEthereum: "0x3333333333333333333333333333333333333333",
			},
		}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, normErr := NormalizeConfig(CryptoConfig{EVMForwarder: tc.fc})
			require.Error(t, normErr)
		})
	}

	// Partially configured enabled EVM chains (missing hub for ethereum) MUST fail closed.
	_, err = NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC, ChainEthereum},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     validTreasury,
			InitCodeHash: validInitHash,
			HubAddresses: map[string]string{ChainBSC: validHub},
		},
	})
	require.Error(t, err, "enabled forwarder must reject missing hub on any enabled EVM chain")

	// ForwarderAllocationHub also fails closed on partial or conflicting hubs.
	partialUnnormalized := CryptoConfig{
		Chains: []string{ChainBSC, ChainEthereum},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     validTreasury,
			InitCodeHash: validInitHash,
			HubAddresses: map[string]string{ChainBSC: validHub},
		},
	}
	_, err = partialUnnormalized.ForwarderAllocationHub()
	require.Error(t, err)

	conflictUnnormalized := CryptoConfig{
		Chains: []string{ChainBSC, ChainEthereum},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     validTreasury,
			InitCodeHash: validInitHash,
			HubAddresses: map[string]string{
				ChainBSC:      validHub,
				ChainEthereum: "0x3333333333333333333333333333333333333333",
			},
		},
	}
	_, err = conflictUnnormalized.ForwarderAllocationHub()
	require.Error(t, err)

	// Patch deep clone isolation
	patch := CryptoConfigPatch{EVMForwarder: cfg.EVMForwarder}
	applied := patch.Apply(DefaultCryptoConfig())
	applied.EVMForwarder.HubAddresses[ChainBSC] = "0x9999999999999999999999999999999999999999"
	require.Equal(t, validHub, cfg.EVMForwarder.HubAddresses[ChainBSC])
}

func TestForwarderRetiredHubsValidationAndAllocationIsolation(t *testing.T) {
	const (
		activeTreasury  = "0x2222222222222222222222222222222222222222"
		activeHub       = "0x1111111111111111111111111111111111111111"
		activeInitHash  = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		retiredTreasury = "0x4444444444444444444444444444444444444444"
		retiredHub      = "0x3333333333333333333333333333333333333333"
		retiredInitHash = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	cfg, err := NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC, ChainEthereum},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     activeTreasury,
			InitCodeHash: activeInitHash,
			HubAddresses: map[string]string{ChainBSC: activeHub, ChainEthereum: activeHub},
			RetiredHubs: []RetiredForwarderHub{
				{
					Treasury:     " " + retiredTreasury + " ",
					InitCodeHash: " 0xBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB ",
					HubAddresses: map[string]string{"BSC": retiredHub, "ethereum": retiredHub},
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, cfg.EVMForwarder.RetiredHubs, 1)
	require.Equal(t, retiredTreasury, cfg.EVMForwarder.RetiredHubs[0].Treasury)
	require.Equal(t, retiredInitHash, cfg.EVMForwarder.RetiredHubs[0].InitCodeHash)
	require.Equal(t, map[string]string{ChainBSC: retiredHub, ChainEthereum: retiredHub}, cfg.EVMForwarder.RetiredHubs[0].HubAddresses)

	// New user allocations strictly use ONLY the active hub.
	allocHub, err := cfg.ForwarderAllocationHub()
	require.NoError(t, err)
	require.Equal(t, activeHub, allocHub)

	// Duplicate (chain, hub) across active and retired MUST be rejected.
	_, err = NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     activeTreasury,
			InitCodeHash: activeInitHash,
			HubAddresses: map[string]string{ChainBSC: activeHub},
			RetiredHubs: []RetiredForwarderHub{
				{Treasury: retiredTreasury, InitCodeHash: retiredInitHash, HubAddresses: map[string]string{ChainBSC: activeHub}},
			},
		},
	})
	require.Error(t, err)

	// Hub == Treasury in retired hub rejected.
	_, err = NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			RetiredHubs: []RetiredForwarderHub{
				{Treasury: retiredTreasury, InitCodeHash: retiredInitHash, HubAddresses: map[string]string{ChainBSC: retiredTreasury}},
			},
		},
	})
	require.Error(t, err)

	// Solana in retired hub rejected.
	_, err = NormalizeConfig(CryptoConfig{
		EVMForwarder: &EVMForwarderConfig{
			RetiredHubs: []RetiredForwarderHub{
				{Treasury: retiredTreasury, InitCodeHash: retiredInitHash, HubAddresses: map[string]string{ChainSolana: retiredHub}},
			},
		},
	})
	require.Error(t, err)
}

func TestForwarderEnvPinningFailClosedAndOverlay(t *testing.T) {
	const (
		pinTreasury     = "0x2222222222222222222222222222222222222222"
		pinHub          = "0x1111111111111111111111111111111111111111"
		pinInitHash     = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		retiredTreasury = "0x4444444444444444444444444444444444444444"
		retiredHub      = "0x3333333333333333333333333333333333333333"
		retiredInitHash = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		attacker        = "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		token           = "0x55d398326f99059ff775485246999027b3197955"
	)

	require.False(t, ForwarderEnvPinned())

	// Partial env MUST fail closed.
	t.Run("partial env fails closed", func(t *testing.T) {
		t.Setenv(EnvForwarderPinTreasury, pinTreasury)
		require.True(t, ForwarderEnvPinned())
		_, err := NormalizeConfig(DefaultCryptoConfig())
		require.Error(t, err)
		require.Contains(t, err.Error(), EnvForwarderPinHub)
		_, err = LoadConfig(t.Context(), nil)
		require.Error(t, err)
	})

	// Malformed retired_hubs JSON fails closed.
	t.Run("malformed retired_hubs env fails closed", func(t *testing.T) {
		t.Setenv(EnvForwarderPinTreasury, pinTreasury)
		t.Setenv(EnvForwarderPinHub, pinHub)
		t.Setenv(EnvForwarderPinInitCodeHash, pinInitHash)
		t.Setenv(EnvForwarderPinRetiredHubs, `[{"treasury":"bad"}]`)
		_, err := NormalizeConfig(DefaultCryptoConfig())
		require.Error(t, err)
	})

	// Valid env pins overlay DB mutations while keeping enabled & allowed_tokens toggleable.
	t.Run("valid env pins overlay DB tamper and reject API mutation", func(t *testing.T) {
		t.Setenv(EnvForwarderPinTreasury, pinTreasury)
		t.Setenv(EnvForwarderPinHub, pinHub)
		t.Setenv(EnvForwarderPinInitCodeHash, pinInitHash)
		t.Setenv(EnvForwarderPinRetiredHubs, `[{"treasury":"`+retiredTreasury+`","init_code_hash":"`+retiredInitHash+`","hub_addresses":{"bsc":"`+retiredHub+`"}}]`)
		require.True(t, ForwarderEnvPinned())

		tamperedDB := CryptoConfig{
			Chains: []string{ChainBSC, ChainEthereum},
			EVMForwarder: &EVMForwarderConfig{
				Enabled:       true,
				Treasury:      attacker,
				InitCodeHash:  "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
				HubAddresses:  map[string]string{ChainBSC: attacker, ChainBase: attacker},
				AllowedTokens: map[string][]string{ChainBSC: {token}},
				RetiredHubs: []RetiredForwarderHub{
					{Treasury: attacker, InitCodeHash: retiredInitHash, HubAddresses: map[string]string{ChainBSC: "0x9999999999999999999999999999999999999999"}},
				},
			},
		}
		norm, err := NormalizeConfig(tamperedDB)
		require.NoError(t, err)
		require.True(t, norm.EVMForwarder.Enabled)
		require.Equal(t, pinTreasury, norm.EVMForwarder.Treasury)
		require.Equal(t, pinInitHash, norm.EVMForwarder.InitCodeHash)
		require.Equal(t, pinHub, norm.EVMForwarder.HubAddresses[ChainBSC])
		require.Equal(t, pinHub, norm.EVMForwarder.HubAddresses[ChainEthereum])
		require.Equal(t, pinHub, norm.EVMForwarder.HubAddresses[ChainBase])
		require.Equal(t, map[string][]string{ChainBSC: {token}}, norm.EVMForwarder.AllowedTokens)
		require.Len(t, norm.EVMForwarder.RetiredHubs, 1)
		require.Equal(t, retiredTreasury, norm.EVMForwarder.RetiredHubs[0].Treasury)

		// Mutating treasury/hub/initCodeHash/retired_hubs via API must return ErrForwarderEnvPinned.
		badTreasury := cloneEVMForwarderConfig(norm.EVMForwarder)
		badTreasury.Treasury = attacker
		require.ErrorIs(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, badTreasury, norm.Chains), ErrForwarderEnvPinned)

		badHub := cloneEVMForwarderConfig(norm.EVMForwarder)
		badHub.HubAddresses[ChainBSC] = attacker
		require.ErrorIs(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, badHub, norm.Chains), ErrForwarderEnvPinned)

		badRetired := cloneEVMForwarderConfig(norm.EVMForwarder)
		badRetired.RetiredHubs = nil
		require.ErrorIs(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, badRetired, norm.Chains), ErrForwarderEnvPinned)

		// Toggling enabled, auto_rotate_legacy, and editing allowed_tokens while keeping pinned fields is allowed.
		okToggle := cloneEVMForwarderConfig(norm.EVMForwarder)
		okToggle.Enabled = false
		autoRot := true
		okToggle.AutoRotateLegacy = &autoRot
		okToggle.AllowedTokens = nil
		require.NoError(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, okToggle, norm.Chains))

		// Mutating init_code_hash via API must also be rejected with ErrForwarderEnvPinned.
		badInitHash := cloneEVMForwarderConfig(norm.EVMForwarder)
		badInitHash.InitCodeHash = "0xdddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
		require.ErrorIs(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, badInitHash, norm.Chains), ErrForwarderEnvPinned)
	})
}
