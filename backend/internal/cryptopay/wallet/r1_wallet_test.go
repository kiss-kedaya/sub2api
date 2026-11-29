package wallet

import (
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSignEVMArbitrumGasLimitCeilingAndFeeCapHeadroom(t *testing.T) {
	// Arbitrum (42161) permits ERC-20 GasLimit up to 1,000,000 for L1 calldata units.
	m, mock, raw := residentManager(t)
	req := sweepRequest()
	req.ChainID = 42161
	req.GasLimit = 450_000
	req.GasPrice = "100000000"
	req.GasFeeCap = "125000000"
	signExpectation(mock, raw, req)

	signed, err := m.SignEVM(t.Context(), req)
	require.NoError(t, err)
	tx := decodeTransaction(t, signed)
	require.Equal(t, uint64(450_000), tx.Gas())
	require.Equal(t, big.NewInt(125_000_000), tx.GasFeeCap())
	require.Equal(t, big.NewInt(100_000_000), tx.GasTipCap())

	// Non-Arbitrum chains (e.g. BSC 56) still reject GasLimit > 200,000.
	bscReq := sweepRequest()
	bscReq.ChainID = 56
	bscReq.GasLimit = 250_000
	_, err = m.SignEVM(t.Context(), bscReq)
	require.Error(t, err)
	require.Contains(t, err.Error(), "gas limit")

	// Arbitrum (42161) permits native gas top-ups above 21,000 (for L1 poster gas),
	// while non-Arbitrum chains still enforce exact 21,000 for Kind="gas".
	gasIdx := uint32(0)
	arbGasReq := EVMSignRequest{
		Index: 0, Kind: "gas", GasIndex: &gasIdx, ChainID: 42161,
		Token: "native", To: req.To, Amount: "100000000000000", Nonce: 1,
		GasPrice: "100000000", GasFeeCap: "125000000", GasLimit: 150_000,
	}
	_, _, err = validateEVMRequest(arbGasReq)
	require.NoError(t, err)

	bscGasReq := arbGasReq
	bscGasReq.ChainID = 56
	_, _, err = validateEVMRequest(bscGasReq)
	require.Error(t, err)
	require.Contains(t, err.Error(), "gas limit")
}

func TestV3DataKeyLeaseDurationAndExtendSignerLease(t *testing.T) {
	require.GreaterOrEqual(t, dataKeyLease, 35*time.Minute,
		"v3 data-key lease must cover the 30-minute manual sweep deadline")

	m, mock, fixture := shardTestManager(t)
	// Locked initially: ExtendSignerLease must return false and never unseal.
	require.False(t, m.ExtendSignerLease())

	expectShareAttempts(mock, 0)
	expectSettingValue(mock, fixture.record)
	expectSettingValue(mock, fixture.vaultRaw)
	require.NoError(t, m.UnlockSigner(t.Context(), fixture.shareB))

	firstDeadline, ok := m.SignerLeaseDeadline()
	require.True(t, ok)
	require.True(t, time.Until(firstDeadline) > 34*time.Minute)

	// Force a nearly-expired deadline and verify ExtendSignerLease renews it.
	m.mu.Lock()
	m.dataKeyDeadline = time.Now().Add(2 * time.Minute)
	m.mu.Unlock()

	require.True(t, m.ExtendSignerLease())
	renewed, ok := m.SignerLeaseDeadline()
	require.True(t, ok)
	require.True(t, renewed.After(firstDeadline.Add(-time.Minute)),
		"renewed deadline=%v should extend back to full ~35m lease", renewed)
	require.NoError(t, mock.ExpectationsWereMet())
}
