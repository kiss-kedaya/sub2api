package cryptopay

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCryptoConfigR2R3DefaultsAndNormalization(t *testing.T) {
	def := DefaultCryptoConfig()
	require.True(t, def.AutoGasOnDepositOn())
	require.NotNil(t, def.AutoGasOnDeposit)
	require.True(t, *def.AutoGasOnDeposit)
	require.Equal(t, 4, def.EffectiveSweepConcurrency())
	require.NotNil(t, def.SweepConcurrency)
	require.Equal(t, 4, *def.SweepConcurrency)

	// R1 raised default gas budgets for high-cost chains.
	require.Equal(t, 0.008, def.GasTopUp[ChainEthereum])
	require.Equal(t, 0.005, def.GasTopUp[ChainPlasma])
	require.Equal(t, 0.0008, def.GasTopUp[ChainArbitrum])
	require.Equal(t, 0.0008, def.GasTopUp[ChainBase])

	// Config JSON saved before R2/R3 existed omits both fields: must default to
	// auto_gas_on_deposit=true and sweep_concurrency=4.
	var legacy CryptoConfig
	require.NoError(t, json.Unmarshal([]byte(`{"chains":["bsc"]}`), &legacy))
	require.True(t, legacy.AutoGasOnDepositOn())
	require.Equal(t, 4, legacy.EffectiveSweepConcurrency())

	norm, err := NormalizeConfig(legacy)
	require.NoError(t, err)
	require.True(t, norm.AutoGasOnDepositOn())
	require.Equal(t, 4, norm.EffectiveSweepConcurrency())

	// Clamping bounds 1..8 and <=0 fallback to default 4.
	for _, tc := range []struct {
		in   int
		want int
	}{
		{-5, 4},
		{0, 4},
		{1, 1},
		{6, 6},
		{99, 8},
	} {
		cfg, err := NormalizeConfig(CryptoConfig{
			Chains:           []string{ChainBSC},
			SweepConcurrency: intPtr(tc.in),
		})
		require.NoError(t, err)
		require.Equal(t, tc.want, cfg.EffectiveSweepConcurrency())
	}

	// Patch overlays cleanly without aliasing caller pointers.
	autoGasFalse := false
	concSix := 6
	patch := CryptoConfigPatch{
		AutoGasOnDeposit: &autoGasFalse,
		SweepConcurrency: &concSix,
	}
	patched := patch.Apply(def)
	autoGasFalse = true
	concSix = 2
	require.False(t, patched.AutoGasOnDepositOn())
	require.Equal(t, 6, patched.EffectiveSweepConcurrency())
}
