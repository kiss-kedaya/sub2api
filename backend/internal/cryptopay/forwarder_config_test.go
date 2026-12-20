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
