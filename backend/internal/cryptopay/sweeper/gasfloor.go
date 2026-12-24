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

// defaultForwarderGasBudget returns the baseline safe per-tx native gas budget
// for Mode 3 CREATE2 forwarder sweeps (which deploy + sweep in one hub call up
// to ~300k-450k gas and would otherwise be artificially choked by Mode 1's small
// GasTopUp on Ethereum).
func defaultForwarderGasBudget(chain string) *big.Int {
	switch chain {
	case "ethereum":
		return decimalToRawUnits(0.03, 18) // 0.03 ETH
	case "bsc":
		return decimalToRawUnits(0.01, 18) // 0.01 BNB
	case "polygon":
		return decimalToRawUnits(2.0, 18) // 2.0 POL
	case "plasma":
		return decimalToRawUnits(0.02, 18) // 0.02 XPL
	case "arbitrum":
		return decimalToRawUnits(0.005, 18) // 0.005 ETH
	case "base":
		return decimalToRawUnits(0.005, 18) // 0.005 ETH
	case "xlayer":
		return decimalToRawUnits(0.01, 18) // 0.01 OKB
	default:
		return decimalToRawUnits(0.01, 18)
	}
}

// maxForwarderGasBudget hard-caps per-tx Mode 3 gas spend so an oversized
// gas_topup configuration or extreme fee spike cannot burn unbounded native coin.
func maxForwarderGasBudget(chain string) *big.Int {
	switch chain {
	case "ethereum":
		return decimalToRawUnits(0.15, 18)
	case "bsc":
		return decimalToRawUnits(0.05, 18)
	case "polygon":
		return decimalToRawUnits(10.0, 18)
	case "plasma":
		return decimalToRawUnits(0.1, 18)
	case "arbitrum":
		return decimalToRawUnits(0.02, 18)
	case "base":
		return decimalToRawUnits(0.02, 18)
	case "xlayer":
		return decimalToRawUnits(0.05, 18)
	default:
		return decimalToRawUnits(0.05, 18)
	}
}

// ForwarderEffectiveGasBudget computes the per-tx native gas ceiling for Mode 3
// CREATE2 forwarder sweeps: max(GasTopUp*4, defaultForwarderGasBudget(chain)),
// clamped to maxForwarderGasBudget(chain). Returns 0 when GasTopUp is unset/0
// and ForwarderEnabled is false.
func ForwarderEffectiveGasBudget(config Config, chain string) *big.Int {
	configured := configuredGasBudget(config, chain)
	if configured.Sign() <= 0 {
		if !config.ForwarderEnabled {
			return new(big.Int)
		}
		return defaultForwarderGasBudget(chain)
	}
	scaled := new(big.Int).Mul(configured, big.NewInt(4))
	budget := defaultForwarderGasBudget(chain)
	if scaled.Cmp(budget) > 0 {
		budget = scaled
	}
	if capWei := maxForwarderGasBudget(chain); budget.Cmp(capWei) > 0 {
		budget = capWei
	}
	return budget
}

func forwarderFloorGasBudgetForChain(chain string, gasPrice *big.Int) *big.Int {
	if gasPrice == nil || gasPrice.Sign() <= 0 {
		return new(big.Int)
	}
	need := new(big.Int).Mul(gasPrice, new(big.Int).SetUint64(forwarderDefaultGasLimit))
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		need.Add(need, l1)
	}
	return need
}

// GasBudgetCoversGasFloor reports the configuration defect the fee floor can
// expose: a per-chain native budget (gas_topup) that cannot pay for a single
// transfer at that chain's minimum gas price. When Mode 3 forwarder mode is
// enabled on config, it checks ForwarderEffectiveGasBudget against a Mode 3
// CREATE2 hub sweep at the chain's gas price floor instead of choking on Mode 1's
// smaller child top-up budget.
func GasBudgetCoversGasFloor(config Config, chain string) error {
	if config.ForwarderEnabled {
		fwdBudget := ForwarderEffectiveGasBudget(config, chain)
		if fwdBudget.Sign() <= 0 {
			return nil
		}
		floor := chainGasPriceFloor(chain)
		need := forwarderFloorGasBudgetForChain(chain, floor)
		if need.Cmp(fwdBudget) <= 0 {
			return nil
		}
		return fmt.Errorf("forwarder gas budget %s wei on %s cannot pay one forwarder sweep at the chain's minimum gas price %s wei (%s wei needed): raise gas_topup for %s",
			fwdBudget.String(), chain, floor.String(), need.String(), chain)
	}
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
