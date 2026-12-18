package sweeper

import (
	"fmt"
	"math/big"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

const (
	// arbitrumDefaultTransferGasLimit covers Arbitrum's L1 calldata gas units
	// (billed in L2 gas) when eth_estimateGas is unavailable.
	arbitrumDefaultTransferGasLimit uint64 = 300_000
	// arbitrumNativeTopUpGasLimit covers L2 intrinsic gas (21,000) plus
	// Arbitrum's L1 poster gas units for a plain ETH transfer.
	arbitrumNativeTopUpGasLimit uint64 = 100_000
	// arbitrumMaxSweepGasLimit caps Arbitrum ERC-20 transfer gas limits.
	arbitrumMaxSweepGasLimit uint64 = 1_000_000
	// defaultMaxSweepGasLimit caps non-Arbitrum ERC-20 transfer gas limits.
	defaultMaxSweepGasLimit uint64 = 200_000
	// nativeSweepMaxGasLimit caps non-Arbitrum native sweep gas limits. It is
	// high enough for EIP-7702 delegated hot wallets plus headroom while staying
	// strictly below legacyTransferGasLimit (65,000) for ERC-20 contract calls.
	nativeSweepMaxGasLimit uint64 = 60_000

	// Conservative L1 data fee reserves for OP-Stack L2 chains so child gas
	// top-ups cover both L2 execution gas and the L1 calldata/blob posting fee.
	baseL1DataFeeReserveWei   int64 = 50_000_000_000_000  // 0.00005 ETH
	xlayerL1DataFeeReserveWei int64 = 100_000_000_000_000 // 0.0001 OKB
)

// chainGasPriceFloor is the lowest gas price, in wei, that the RPC pool may
// sign with on chain (rpc.GasPriceFloor). It is exported from the rpc package
// because the pool is what signs; the sweeper only needs it to prove that the
// operator's native budget can still pay for one transfer.
func chainGasPriceFloor(chain string) *big.Int {
	return rpc.GasPriceFloor(uint64(ChainIDs[chain]))
}

// gasFeeCapWithHeadroom adds a 25% EIP-1559 maxFeePerGas headroom above the
// quoted gas price so a +12.5% block baseFee increase does not reject or stall
// pending transactions.
func gasFeeCapWithHeadroom(price *big.Int) *big.Int {
	if price == nil || price.Sign() <= 0 {
		return new(big.Int)
	}
	headroom := new(big.Int).Div(price, big.NewInt(4))
	if headroom.Sign() == 0 {
		headroom.SetInt64(1)
	}
	return new(big.Int).Add(price, headroom)
}

func defaultTransferGasLimitForChain(chain string) uint64 {
	if chain == "arbitrum" {
		return arbitrumDefaultTransferGasLimit
	}
	return transferGasLimit
}

func maxSweepGasLimitForChain(chain string) uint64 {
	if chain == "arbitrum" {
		return arbitrumMaxSweepGasLimit
	}
	return defaultMaxSweepGasLimit
}

func maxNativeSweepGasLimitForChain(chain string) uint64 {
	if chain == "arbitrum" {
		return arbitrumMaxSweepGasLimit
	}
	return nativeSweepMaxGasLimit
}

func opStackL1FeeReserve(chain string) *big.Int {
	switch chain {
	case "base":
		return big.NewInt(baseL1DataFeeReserveWei)
	case "xlayer":
		return big.NewInt(xlayerL1DataFeeReserveWei)
	default:
		return new(big.Int)
	}
}

func nativeTopUpGasLimitForChain(chain string) uint64 {
	if chain == "arbitrum" {
		return arbitrumNativeTopUpGasLimit
	}
	return nativeSweepGasLimit
}

// payerNativeTransferFeeForChain computes the gas wallet's worst-case native
// transfer fee at feeCap using the chain's baseline native top-up gas limit
// (100,000 on Arbitrum for L1 poster gas units; 21,000 elsewhere) plus any
// OP-Stack L1 security fee charged on plain native transfers (Base, XLayer).
func payerNativeTransferFeeForChain(chain string, feeCap *big.Int) *big.Int {
	return payerNativeTransferFeeForChainWithLimit(chain, feeCap, nativeTopUpGasLimitForChain(chain))
}

func payerNativeTransferFeeForChainWithLimit(chain string, feeCap *big.Int, gasLimit uint64) *big.Int {
	if gasLimit == 0 {
		gasLimit = nativeTopUpGasLimitForChain(chain)
	}
	fee := new(big.Int)
	if feeCap != nil && feeCap.Sign() > 0 {
		fee.Mul(feeCap, new(big.Int).SetUint64(gasLimit))
	}
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		fee.Add(fee, l1)
	}
	return fee
}

// transferGasBudgetForChain computes the buffered native-coin gas budget for a
// token transfer on chain, accounting for Arbitrum L1-in-L2 gas units and
// OP-Stack L1 data fees.
func transferGasBudgetForChain(chain string, gasPrice *big.Int, gasLimit uint64) *big.Int {
	if gasPrice == nil || gasPrice.Sign() <= 0 {
		return new(big.Int)
	}
	if gasLimit == 0 {
		gasLimit = defaultTransferGasLimitForChain(chain)
	}
	budget := new(big.Int).Mul(gasPrice, new(big.Int).SetUint64(gasLimit))
	budget = budget.Div(budget.Mul(budget, big.NewInt(3)), big.NewInt(2))
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		budget.Add(budget, l1)
	}
	return budget
}

// sweepRequiredGasBudgetForChain returns the native balance a child address
// must hold before signing a sweep with gasLimit at gasFeeCapWithHeadroom(gasPrice).
// It covers at least both the chain's baseline buffered transfer budget and the
// exact worst-case signed cost (gasLimit * feeCap + L1 reserve) so the node
// never rejects the broadcast for insufficient funds.
func sweepRequiredGasBudgetForChain(chain string, gasPrice *big.Int, gasLimit uint64) *big.Int {
	budget := transferGasBudgetForChain(chain, gasPrice, 0)
	if gasPrice == nil || gasPrice.Sign() <= 0 {
		return budget
	}
	if gasLimit == 0 {
		gasLimit = defaultTransferGasLimitForChain(chain)
	}
	feeCap := gasFeeCapWithHeadroom(gasPrice)
	signedMax := new(big.Int).Mul(feeCap, new(big.Int).SetUint64(gasLimit))
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		signedMax.Add(signedMax, l1)
	}
	if signedMax.Cmp(budget) > 0 {
		return signedMax
	}
	return budget
}

// GasWalletRequirementForChain estimates one unfunded child's buffered token fee
// (including L2/L1 data fee reserves) plus the gas wallet's own native transfer
// fee (with EIP-1559 fee headroom and OP-Stack L1 security fee where applicable).
func GasWalletRequirementForChain(chain string, gasPrice *big.Int) *big.Int {
	child := transferGasBudgetForChain(chain, gasPrice, 0)
	if gasPrice == nil || gasPrice.Sign() <= 0 {
		return child
	}
	payerFee := payerNativeTransferFeeForChain(chain, gasFeeCapWithHeadroom(gasPrice))
	return new(big.Int).Add(child, payerFee)
}

// GasBudgetCoversGasFloor reports the configuration defect the fee floor can
// expose: a per-chain native budget (gas_topup) that cannot pay for a single
// transfer at that chain's minimum gas price. A high quote is temporary and
// clears up; this never does. Without an early, explicit report every run
// defers the job with "gas quote above the configured budget" and nothing
// says the budget itself is the problem.
//
// A missing budget is a different, already-handled state: it is not a defect
// of the floor, so it is not reported here.
//
// It is exported because the operator configuration is validated where it is
// loaded, not only where a sweep happens to run.
func GasBudgetCoversGasFloor(config Config, chain string) error {
	budget := configuredGasBudget(config, chain)
	if budget.Sign() <= 0 {
		return nil
	}
	floor := chainGasPriceFloor(chain)
	need := transferGasBudgetForChain(chain, floor, 0)
	if need.Cmp(budget) <= 0 {
		return nil
	}
	return fmt.Errorf("gas budget %s wei on %s cannot pay one transfer at the chain's minimum gas price %s wei (%s wei needed): raise gas_topup for %s",
		budget.String(), chain, floor.String(), need.String(), chain)
}
