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

func TestForwarderRetiredTreasuriesConfigAndEnvPinning(t *testing.T) {
	const (
		hubV2          = "0x1111111111111111111111111111111111111111"
		treasuryB      = "0x2222222222222222222222222222222222222222"
		treasuryA      = "0x3333333333333333333333333333333333333333"
		treasuryOld    = "0x4444444444444444444444444444444444444444"
		attacker       = "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		initHash       = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		treasuryAUpper = "0x3333333333333333333333333333333333333333"
	)

	// 1. NormalizeConfig: lowercases, dedupes, preserves valid non-zero EVM addresses.
	cfg, err := NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     treasuryB,
			InitCodeHash: initHash,
			HubAddresses: map[string]string{ChainBSC: hubV2},
			RetiredTreasuries: []string{
				"  " + treasuryAUpper + " ",
				"0x4444444444444444444444444444444444444444",
				treasuryA,
				"   ",
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{treasuryA, treasuryOld}, cfg.EVMForwarder.RetiredTreasuries)

	// 2. Reject invalid / zero / active-treasury collision / hub collision.
	for _, tc := range []struct {
		name string
		list []string
	}{
		{"zero address", []string{"0x0000000000000000000000000000000000000000"}},
		{"malformed address", []string{"0x1234"}},
		{"collides with active treasury", []string{treasuryB}},
		{"collides with active hub", []string{hubV2}},
	} {
		t.Run("reject "+tc.name, func(t *testing.T) {
			_, normErr := NormalizeConfig(CryptoConfig{
				Chains: []string{ChainBSC},
				EVMForwarder: &EVMForwarderConfig{
					Enabled:           true,
					Treasury:          treasuryB,
					InitCodeHash:      initHash,
					HubAddresses:      map[string]string{ChainBSC: hubV2},
					RetiredTreasuries: tc.list,
				},
			})
			require.Error(t, normErr)
		})
	}

	// 3. Env pin CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES alone fails closed (requires active pins).
	t.Run("retired treasuries env alone fails closed", func(t *testing.T) {
		t.Setenv(EnvForwarderPinRetiredTreasuries, treasuryA)
		require.True(t, ForwarderEnvPinned())
		_, pinErr := NormalizeConfig(DefaultCryptoConfig())
		require.Error(t, pinErr)
		require.Contains(t, pinErr.Error(), EnvForwarderPinTreasury)
	})

	// 4. Malformed / empty-comma / active-collision env var fails closed.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"commas only", " , , "},
		{"bad address", treasuryA + ",0xnotvalid"},
		{"active treasury collision", treasuryA + "," + treasuryB},
	} {
		t.Run("env reject "+tc.name, func(t *testing.T) {
			t.Setenv(EnvForwarderPinTreasury, treasuryB)
			t.Setenv(EnvForwarderPinHub, hubV2)
			t.Setenv(EnvForwarderPinInitCodeHash, initHash)
			t.Setenv(EnvForwarderPinRetiredTreasuries, tc.raw)
			_, pinErr := NormalizeConfig(DefaultCryptoConfig())
			require.Error(t, pinErr)
		})
	}

	// 5. Valid env pin overlays DB tamper and enforces ValidateForwarderEnvPinMutation.
	t.Run("valid env pin overlays DB and enforces mutation guard", func(t *testing.T) {
		t.Setenv(EnvForwarderPinTreasury, treasuryB)
		t.Setenv(EnvForwarderPinHub, hubV2)
		t.Setenv(EnvForwarderPinInitCodeHash, initHash)
		t.Setenv(EnvForwarderPinRetiredTreasuries, " "+treasuryA+", "+treasuryOld+", "+treasuryA+" ")
		require.True(t, ForwarderEnvPinned())

		norm, pinErr := NormalizeConfig(CryptoConfig{
			Chains: []string{ChainBSC},
			EVMForwarder: &EVMForwarderConfig{
				Enabled:           true,
				Treasury:          attacker,
				InitCodeHash:      initHash,
				HubAddresses:      map[string]string{ChainBSC: hubV2},
				RetiredTreasuries: []string{attacker},
			},
		})
		require.NoError(t, pinErr)
		require.Equal(t, treasuryB, norm.EVMForwarder.Treasury)
		require.Equal(t, []string{treasuryA, treasuryOld}, norm.EVMForwarder.RetiredTreasuries)

		// Same set in reversed order passes mutation check.
		reordered := cloneEVMForwarderConfig(norm.EVMForwarder)
		reordered.RetiredTreasuries = []string{treasuryOld, treasuryA}
		require.NoError(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, reordered, norm.Chains))

		// Mutating or clearing retired_treasuries while env-pinned is rejected with ErrForwarderEnvPinned.
		cleared := cloneEVMForwarderConfig(norm.EVMForwarder)
		cleared.RetiredTreasuries = nil
		require.ErrorIs(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, cleared, norm.Chains), ErrForwarderEnvPinned)

		tampered := cloneEVMForwarderConfig(norm.EVMForwarder)
		tampered.RetiredTreasuries = []string{attacker}
		require.ErrorIs(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, tampered, norm.Chains), ErrForwarderEnvPinned)
	})
}

func TestForwarderEnvPinEnabledForcesEnabledAndRejectsDisable(t *testing.T) {
	const (
		pinTreasury = "0x2222222222222222222222222222222222222222"
		pinHub      = "0x1111111111111111111111111111111111111111"
		pinInitHash = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		token       = "0x55d398326f99059ff775485246999027b3197955"
	)

	t.Run("CRYPTO_FORWARDER_PIN_ENABLED alone fails closed without active pins", func(t *testing.T) {
		t.Setenv(EnvForwarderPinEnabled, "true")
		require.True(t, ForwarderEnvPinEnabled())
		require.True(t, ForwarderEnvPinned())
		_, err := NormalizeConfig(DefaultCryptoConfig())
		require.Error(t, err)
		require.Contains(t, err.Error(), EnvForwarderPinTreasury)
		_, err = LoadConfig(t.Context(), nil)
		require.Error(t, err)
	})

	t.Run("malformed CRYPTO_FORWARDER_PIN_ENABLED fails closed", func(t *testing.T) {
		t.Setenv(EnvForwarderPinEnabled, "maybe")
		t.Setenv(EnvForwarderPinTreasury, pinTreasury)
		t.Setenv(EnvForwarderPinHub, pinHub)
		t.Setenv(EnvForwarderPinInitCodeHash, pinInitHash)
		require.True(t, ForwarderEnvPinEnabled())
		_, err := NormalizeConfig(DefaultCryptoConfig())
		require.Error(t, err)
		require.Contains(t, err.Error(), EnvForwarderPinEnabled)
	})

	t.Run("explicit false keeps enabled toggleable", func(t *testing.T) {
		t.Setenv(EnvForwarderPinEnabled, "false")
		t.Setenv(EnvForwarderPinTreasury, pinTreasury)
		t.Setenv(EnvForwarderPinHub, pinHub)
		t.Setenv(EnvForwarderPinInitCodeHash, pinInitHash)
		require.False(t, ForwarderEnvPinEnabled())
		require.True(t, ForwarderEnvPinned())

		norm, err := NormalizeConfig(CryptoConfig{
			Chains:       []string{ChainBSC},
			EVMForwarder: &EVMForwarderConfig{Enabled: false},
		})
		require.NoError(t, err)
		require.False(t, norm.EVMForwarder.Enabled)

		disableReq := cloneEVMForwarderConfig(norm.EVMForwarder)
		disableReq.Enabled = false
		require.NoError(t, ValidateForwarderEnvPinMutation(norm.EVMForwarder, disableReq, norm.Chains))
	})

	for _, envVal := range []string{"true", "1"} {
		t.Run("forces enabled and rejects disable mutation env="+envVal, func(t *testing.T) {
			t.Setenv(EnvForwarderPinEnabled, envVal)
			t.Setenv(EnvForwarderPinTreasury, pinTreasury)
			t.Setenv(EnvForwarderPinHub, pinHub)
			t.Setenv(EnvForwarderPinInitCodeHash, pinInitHash)
			require.True(t, ForwarderEnvPinEnabled())
			require.True(t, ForwarderEnvPinned())

			// DB with evm_forwarder.enabled=false is forced to enabled=true.
			normFromDisabled, err := NormalizeConfig(CryptoConfig{
				Chains: []string{ChainBSC, ChainEthereum},
				EVMForwarder: &EVMForwarderConfig{
					Enabled: false,
				},
			})
			require.NoError(t, err)
			require.NotNil(t, normFromDisabled.EVMForwarder)
			require.True(t, normFromDisabled.EVMForwarder.Enabled)
			require.Equal(t, pinTreasury, normFromDisabled.EVMForwarder.Treasury)
			require.Equal(t, pinHub, normFromDisabled.EVMForwarder.HubAddresses[ChainBSC])
			require.Equal(t, pinHub, normFromDisabled.EVMForwarder.HubAddresses[ChainEthereum])

			// DB with evm_forwarder=nil is also forced to enabled=true via LoadConfig.
			loadedNil, err := LoadConfig(t.Context(), nil)
			require.NoError(t, err)
			require.NotNil(t, loadedNil.EVMForwarder)
			require.True(t, loadedNil.EVMForwarder.Enabled)

			// Attempting to disable via ValidateForwarderEnvPinMutation is rejected.
			disableReq := cloneEVMForwarderConfig(normFromDisabled.EVMForwarder)
			disableReq.Enabled = false
			require.ErrorIs(t, ValidateForwarderEnvPinMutation(normFromDisabled.EVMForwarder, disableReq, normFromDisabled.Chains), ErrForwarderEnvPinned)

			// Nil request trying to clear forwarder while force-enabled is rejected.
			require.ErrorIs(t, ValidateForwarderEnvPinMutation(normFromDisabled.EVMForwarder, nil, normFromDisabled.Chains), ErrForwarderEnvPinned)

			// Keeping enabled=true while editing non-pinned fields (allowed_tokens/auto_rotate_legacy) succeeds.
			okReq := cloneEVMForwarderConfig(normFromDisabled.EVMForwarder)
			okReq.Enabled = true
			autoRot := true
			okReq.AutoRotateLegacy = &autoRot
			okReq.AllowedTokens = map[string][]string{ChainBSC: {token}}
			require.NoError(t, ValidateForwarderEnvPinMutation(normFromDisabled.EVMForwarder, okReq, normFromDisabled.Chains))
		})
	}
}
