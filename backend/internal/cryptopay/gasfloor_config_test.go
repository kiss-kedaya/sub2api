package cryptopay

import (
	"math/big"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
)

// TestDefaultGasBudgetsCoverEveryChainFloor pins the relationship the deferral
// rule depends on: one transfer at a chain's minimum gas price must fit inside
// that chain's default native budget. When it does not, every sweep job on the
// chain defers with "gas quote above the configured budget" on every run and
// nothing says the budget itself is wrong.
func TestDefaultGasBudgetsCoverEveryChainFloor(t *testing.T) {
	cfg := DefaultCryptoConfig()
	for _, forwarderEnabled := range []bool{false, true} {
		config := sweeper.Config{GasTopUp: cfg.GasTopUp, ForwarderEnabled: forwarderEnabled}
		for _, chain := range evmChains {
			id, ok := chainlistIDs[chain]
			if !ok || id <= 0 {
				t.Fatalf("chain %s has no EIP-155 id, so it has no gas price floor", chain)
			}
			if floor := rpc.GasPriceFloor(uint64(id)); floor.Sign() <= 0 {
				t.Fatalf("chain %s has no positive gas price floor", chain)
			}
			if _, ok := cfg.GasTopUp[chain]; !ok {
				t.Fatalf("chain %s has no default gas_topup to check", chain)
			}
			if err := sweeper.GasBudgetCoversGasFloor(config, chain); err != nil {
				t.Errorf("forwarder=%v %s: %v", forwarderEnabled, chain, err)
			}
		}
	}
}

func TestForwarderEffectiveGasBudgetScalesAndCapsSafely(t *testing.T) {
	cfg := DefaultCryptoConfig()
	ethBudget := sweeper.ForwarderEffectiveGasBudget(sweeper.Config{GasTopUp: cfg.GasTopUp, ForwarderEnabled: true}, ChainEthereum)
	// Default GasTopUp[ethereum]=0.008 ETH -> 4*0.008 = 0.032 ETH >= 0.03 ETH baseline (covers 437k gas first-sweep).
	minWant, _ := new(big.Int).SetString("30000000000000000", 10)  // 0.03 ETH
	maxWant, _ := new(big.Int).SetString("150000000000000000", 10) // 0.15 ETH cap
	if ethBudget.Cmp(minWant) < 0 || ethBudget.Cmp(maxWant) > 0 {
		t.Fatalf("ethereum forwarder effective gas budget = %s wei, want in [%s, %s]", ethBudget, minWant, maxWant)
	}

	// Huge GasTopUp typo must still be bounded by maxForwarderGasBudget.
	huge := sweeper.ForwarderEffectiveGasBudget(sweeper.Config{
		GasTopUp:         map[string]float64{ChainEthereum: 100},
		ForwarderEnabled: true,
	}, ChainEthereum)
	if huge.Cmp(maxWant) != 0 {
		t.Fatalf("huge GasTopUp must clamp to hard cap %s, got %s", maxWant, huge)
	}
}
