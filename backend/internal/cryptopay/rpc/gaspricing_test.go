package rpc

import (
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

// gasPriceNode is one endpoint. It verifies as chainID and answers
// eth_gasPrice with raw verbatim, so a malformed answer can be served too; an
// empty raw is JSON null, which is "no answer at all".
func gasPriceNode(t *testing.T, chainID uint64, raw string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "eth_chainId":
			result = hexutil.EncodeUint64(chainID)
		case "eth_gasPrice":
			if raw != "" {
				result = raw
			}
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(s.Close)
	return s
}

// TestGasPriceNeverSignsBelowTheChainFloor pins the 2026-11-13 BSC incident: an
// endpoint answering 0x1 (1 wei) must not decide what the sweeper signs.
func TestGasPriceNeverSignsBelowTheChainFloor(t *testing.T) {
	ctx := t.Context()
	cases := []struct {
		name    string
		chainID uint64
		floor   int64
	}{
		{name: "bsc", chainID: 56, floor: 50_000_000},           // 0.05 gwei
		{name: "polygon", chainID: 137, floor: 30 * weiPerGwei}, // 30 gwei
		{name: "ethereum", chainID: 1, floor: 1 * weiPerGwei},   // 1 gwei
		{name: "arbitrum", chainID: 42161, floor: 10_000_000},   // 0.01 gwei
		{name: "unknown chain", chainID: 0, floor: unknownChainMinGasPriceWei},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := gasPriceNode(t, tc.chainID, "0x1")
			pool := NewPoolWithHTTPClient(srv.URL, srv.Client())
			if tc.chainID != 0 {
				verified, err := pool.ForChain(ctx, tc.chainID)
				if err != nil {
					t.Fatalf("ForChain: %v", err)
				}
				pool = verified
			}
			price, err := pool.GasPrice(ctx)
			if err != nil {
				t.Fatalf("GasPrice: %v", err)
			}
			if want := big.NewInt(tc.floor); price.Cmp(want) != 0 {
				t.Fatalf("a 1 wei quote was signed as %s, want the %s floor %s", price, tc.name, want)
			}
		})
	}
}

// TestGasPriceRejectsAnswersThatCannotBeSigned keeps a broken answer from
// becoming a transaction: zero, negative, empty and non-canonical quantities are
// not a fee.
func TestGasPriceRejectsAnswersThatCannotBeSigned(t *testing.T) {
	for _, raw := range []string{"0x0", "0x", "", "-0x1", "0x-1", "0x01", "1", "0x1junk"} {
		t.Run(raw, func(t *testing.T) {
			srv := gasPriceNode(t, 56, raw)
			pool := NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(56)
			if price, err := pool.GasPrice(t.Context()); err == nil {
				t.Fatalf("unusable answer %q produced a price: %s", raw, price)
			}
		})
	}
}

// TestGasPriceTakesTheMedianOfThePool: a normal in-range primary quote costs
// only 1 RPC call without fanning out to backups, while an extreme primary
// outlier (5000 gwei or 1 wei below floor) triggers bounded corroboration
// (up to 3 endpoints) and settles by median so one rogue node cannot set the fee.
func TestGasPriceTakesTheMedianOfThePool(t *testing.T) {
	ctx := t.Context()

	// Normal primary (20 gwei on Ethereum): trusted directly in 1 call.
	normalNodes := []string{
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(20*weiPerGwei))).URL,
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(50*weiPerGwei))).URL,
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(5000*weiPerGwei))).URL,
	}
	verified, err := NewPoolWithHTTPClient(strings.Join(normalNodes, ","), http.DefaultClient).ForChain(ctx, 1)
	if err != nil {
		t.Fatalf("ForChain: %v", err)
	}
	price, err := verified.GasPrice(ctx)
	if err != nil {
		t.Fatalf("GasPrice: %v", err)
	}
	if want := big.NewInt(20 * weiPerGwei); price.Cmp(want) != 0 {
		t.Fatalf("normal primary quote = %s, want %s", price, want)
	}

	// Extreme primary outlier (5000 gwei > 100 gwei ceiling): corroborated with
	// peers and settled to median 50 gwei.
	outlierNodes := []string{
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(5000*weiPerGwei))).URL,
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(20*weiPerGwei))).URL,
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(50*weiPerGwei))).URL,
	}
	verified, err = NewPoolWithHTTPClient(strings.Join(outlierNodes, ","), http.DefaultClient).ForChain(ctx, 1)
	if err != nil {
		t.Fatalf("ForChain: %v", err)
	}
	price, err = verified.GasPrice(ctx)
	if err != nil {
		t.Fatalf("GasPrice: %v", err)
	}
	if want := big.NewInt(50 * weiPerGwei); price.Cmp(want) != 0 {
		t.Fatalf("pool quote = %s, want the median %s (not the 5000 gwei outlier)", price, want)
	}

	// A member that cannot answer (0x0) is not a sample and fails over cleanly.
	withBroken := []string{
		gasPriceNode(t, 1, "0x0").URL,
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(50*weiPerGwei))).URL,
		gasPriceNode(t, 1, hexutil.EncodeBig(big.NewInt(20*weiPerGwei))).URL,
	}
	verified, err = NewPoolWithHTTPClient(strings.Join(withBroken, ","), http.DefaultClient).ForChain(ctx, 1)
	if err != nil {
		t.Fatalf("ForChain: %v", err)
	}
	price, err = verified.GasPrice(ctx)
	if err != nil {
		t.Fatalf("GasPrice: %v", err)
	}
	if want := big.NewInt(50 * weiPerGwei); price.Cmp(want) != 0 {
		t.Fatalf("pool quote = %s, want %s from the next healthy member", price, want)
	}
}

// TestGasPriceFloorIsNeverZero: a missing floor is the defect being fixed, so
// every chain id, known or not, must resolve to a positive minimum.
func TestGasPriceFloorIsNeverZero(t *testing.T) {
	for _, id := range []uint64{0, 1, 56, 137, 196, 8453, 9745, 42161, 999999} {
		if floor := GasPriceFloor(id); floor.Sign() <= 0 {
			t.Fatalf("chain %d has no positive gas price floor: %s", id, floor)
		}
	}
}

func eip1559Node(t *testing.T, chainID uint64, baseFeeHex, tipHex, gasPriceHex string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "eth_chainId":
			result = hexutil.EncodeUint64(chainID)
		case "eth_getBlockByNumber":
			block := map[string]any{"number": "0x100"}
			if baseFeeHex != "" {
				block["baseFeePerGas"] = baseFeeHex
			}
			result = block
		case "eth_maxPriorityFeePerGas":
			if tipHex == "ERR" {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "method not found"}})
				return
			}
			result = tipHex
		case "eth_gasPrice":
			result = gasPriceHex
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(s.Close)
	return s
}

func TestEIP1559FeeQuoteSplitsBaseFeeAndPriorityFee(t *testing.T) {
	ctx := t.Context()

	t.Run("ethereum splits tip and 2*baseFee+tip instead of overpaying gasPrice", func(t *testing.T) {
		baseFee := big.NewInt(20 * weiPerGwei)
		tip := big.NewInt(1_500_000_000) // 1.5 gwei
		srv := eip1559Node(t, 1, hexutil.EncodeBig(baseFee), hexutil.EncodeBig(tip), hexutil.EncodeBig(big.NewInt(25*weiPerGwei)))
		pool := NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(1)
		q, err := pool.EIP1559FeeQuote(ctx)
		if err != nil {
			t.Fatalf("EIP1559FeeQuote: %v", err)
		}
		if q.TipCap.Cmp(tip) != 0 {
			t.Fatalf("TipCap = %s, want %s", q.TipCap, tip)
		}
		wantFeeCap := big.NewInt(41_500_000_000) // 2*20 + 1.5 gwei
		if q.FeeCap.Cmp(wantFeeCap) != 0 {
			t.Fatalf("FeeCap = %s, want %s", q.FeeCap, wantFeeCap)
		}
	})

	t.Run("ethereum clamps extreme tip outlier and zero tip", func(t *testing.T) {
		baseFee := big.NewInt(10 * weiPerGwei)
		highSrv := eip1559Node(t, 1, hexutil.EncodeBig(baseFee), hexutil.EncodeBig(big.NewInt(500*weiPerGwei)), "0x3b9aca00")
		qHigh, err := NewPoolWithHTTPClient(highSrv.URL, highSrv.Client()).WithChainID(1).EIP1559FeeQuote(ctx)
		if err != nil {
			t.Fatalf("high tip quote: %v", err)
		}
		if wantMaxTip := big.NewInt(10 * weiPerGwei); qHigh.TipCap.Cmp(wantMaxTip) != 0 {
			t.Fatalf("high TipCap = %s, want clamped %s", qHigh.TipCap, wantMaxTip)
		}

		zeroSrv := eip1559Node(t, 1, hexutil.EncodeBig(baseFee), "0x0", "0x3b9aca00")
		qZero, err := NewPoolWithHTTPClient(zeroSrv.URL, zeroSrv.Client()).WithChainID(1).EIP1559FeeQuote(ctx)
		if err != nil {
			t.Fatalf("zero tip quote: %v", err)
		}
		if wantMinTip := big.NewInt(100_000_000); qZero.TipCap.Cmp(wantMinTip) != 0 {
			t.Fatalf("zero TipCap = %s, want clamped %s", qZero.TipCap, wantMinTip)
		}
	})

	t.Run("polygon respects 30 gwei chain floor", func(t *testing.T) {
		srv := eip1559Node(t, 137, "0x64", hexutil.EncodeBig(big.NewInt(25*weiPerGwei)), hexutil.EncodeBig(big.NewInt(30*weiPerGwei)))
		q, err := NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(137).EIP1559FeeQuote(ctx)
		if err != nil {
			t.Fatalf("polygon quote: %v", err)
		}
		if wantFloor := big.NewInt(30 * weiPerGwei); q.FeeCap.Cmp(wantFloor) < 0 {
			t.Fatalf("polygon FeeCap = %s below floor %s", q.FeeCap, wantFloor)
		}
	})

	t.Run("bsc with zero baseFee keeps TipCap == FeeCap == gasPrice", func(t *testing.T) {
		gasPrice := big.NewInt(1 * weiPerGwei)
		srv := eip1559Node(t, 56, "0x0", "ERR", hexutil.EncodeBig(gasPrice))
		q, err := NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(56).EIP1559FeeQuote(ctx)
		if err != nil {
			t.Fatalf("bsc quote: %v", err)
		}
		if q.BaseFee.Sign() != 0 || q.TipCap.Cmp(gasPrice) != 0 || q.FeeCap.Cmp(gasPrice) != 0 {
			t.Fatalf("bsc quote = %+v, want baseFee=0 tip=fee=%s", q, gasPrice)
		}
	})
}
