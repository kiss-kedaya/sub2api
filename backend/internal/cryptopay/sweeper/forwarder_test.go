package sweeper

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

const fwdTestOperatorKey = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"

type lockedWalletPanicStub struct{}

func (lockedWalletPanicStub) SignEVM(context.Context, EVMSignRequest) (string, error) {
	return "", errors.New("BUG: Shamir wallet SignEVM must never be called for create2_forwarder sweeps")
}

func (lockedWalletPanicStub) HotAddresses(context.Context) (*HotAddress, error) {
	return nil, errors.New("BUG: Shamir wallet HotAddresses must never be called for create2_forwarder sweeps")
}

type forwarderMockRPC struct {
	mu               sync.Mutex
	hub              common.Address
	treasury         common.Address
	operator         common.Address
	initCodeHash     common.Hash
	token            common.Address
	child            common.Address
	salt             common.Hash
	paused           bool
	operatorAllowed  bool
	tokenBal         *big.Int
	childNativeBal   *big.Int
	operatorNative   *big.Int
	sentRawTxs       []string
	receiptStatus    string
	emitValidLog     bool
	isNative         bool
	receiptLogAmount *big.Int
	nonceHandler     func(addr, tag string) string
	txByHashMissing  bool
}

func (m *forwarderMockRPC) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		res, rpcErr := m.handle(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		if rpcErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": rpcErr.Error()}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func padWordAddr(a common.Address) string {
	return "0x" + strings.Repeat("0", 24) + strings.TrimPrefix(strings.ToLower(a.Hex()), "0x")
}

func padWordUint(v *big.Int) string {
	return "0x" + hex.EncodeToString(common.LeftPadBytes(v.Bytes(), 32))
}

func (m *forwarderMockRPC) handle(method string, params []json.RawMessage) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	blockHash := "0x" + strings.Repeat("ab", 32)
	switch method {
	case "eth_chainId":
		return "0x38", nil // BSC 56
	case "eth_blockNumber":
		return "0x200", nil
	case "eth_getBlockByNumber":
		var tag string
		_ = json.Unmarshal(params[0], &tag)
		if tag == "finalized" || tag == "safe" {
			return map[string]any{"number": "0x200", "hash": blockHash}, nil
		}
		return map[string]any{"number": tag, "hash": blockHash}, nil
	case "eth_gasPrice":
		return "0x3b9aca00", nil // 1 gwei
	case "eth_getCode":
		return "0x6080604052", nil
	case "eth_estimateGas":
		return "0x30d40", nil // 200,000
	case "eth_getBalance":
		var addr string
		_ = json.Unmarshal(params[0], &addr)
		if strings.EqualFold(addr, m.operator.Hex()) {
			return "0x" + m.operatorNative.Text(16), nil
		}
		if strings.EqualFold(addr, m.child.Hex()) {
			return "0x" + m.childNativeBal.Text(16), nil
		}
		return "0x0", nil
	case "eth_getTransactionCount":
		var addr, tag string
		_ = json.Unmarshal(params[0], &addr)
		if len(params) > 1 {
			_ = json.Unmarshal(params[1], &tag)
		}
		if m.nonceHandler != nil {
			return m.nonceHandler(addr, tag), nil
		}
		return "0x5", nil
	case "eth_getTransactionByHash":
		if m.txByHashMissing {
			return nil, nil
		}
		return map[string]any{"hash": "0x1234"}, nil
	case "eth_call":
		var callObj struct {
			To   string `json:"to"`
			Data string `json:"data"`
		}
		_ = json.Unmarshal(params[0], &callObj)
		dataHex := strings.TrimPrefix(strings.ToLower(callObj.Data), "0x")
		if strings.HasPrefix(dataHex, "70a08231") { // balanceOf
			return padWordUint(m.tokenBal), nil
		}
		if len(dataHex) < 8 {
			return nil, errors.New("short call")
		}
		switch dataHex[:8] {
		case hex.EncodeToString(forwarder.SelectorTreasury[:]):
			return padWordAddr(m.treasury), nil
		case hex.EncodeToString(forwarder.SelectorFactory[:]):
			return padWordAddr(m.hub), nil
		case hex.EncodeToString(forwarder.SelectorPaused[:]):
			if m.paused {
				return padWordUint(big.NewInt(1)), nil
			}
			return padWordUint(big.NewInt(0)), nil
		case hex.EncodeToString(forwarder.SelectorIsOperator[:]):
			if m.operatorAllowed {
				return padWordUint(big.NewInt(1)), nil
			}
			return padWordUint(big.NewInt(0)), nil
		case hex.EncodeToString(forwarder.SelectorEnforceTokenAllowlist[:]):
			return padWordUint(big.NewInt(1)), nil
		case hex.EncodeToString(forwarder.SelectorInitCodeHash[:]):
			return m.initCodeHash.Hex(), nil
		case hex.EncodeToString(forwarder.SelectorPredictDepositAddress[:]):
			saltBytes, _ := hex.DecodeString(dataHex[8:72])
			pred := forwarder.PredictDepositAddress(m.hub, common.BytesToHash(saltBytes), m.initCodeHash)
			return padWordAddr(pred), nil
		case hex.EncodeToString(forwarder.SelectorHubVersion[:]):
			// Standard v1 Hub deterministically reverts on hubVersion().
			return nil, errors.New("execution reverted")
		default:
			return nil, fmt.Errorf("unexpected eth_call selector %s", dataHex[:8])
		}
	case "eth_sendRawTransaction":
		var raw string
		_ = json.Unmarshal(params[0], &raw)
		m.sentRawTxs = append(m.sentRawTxs, raw)
		rawBytes, _ := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
		var tx types.Transaction
		_ = tx.UnmarshalBinary(rawBytes)
		return tx.Hash().Hex(), nil
	case "eth_getTransactionReceipt":
		var hash string
		_ = json.Unmarshal(params[0], &hash)
		if len(m.sentRawTxs) == 0 {
			return nil, nil
		}
		var logs []map[string]any
		if m.emitValidLog {
			amt := m.receiptLogAmount
			if amt == nil {
				amt = m.tokenBal
			}
			if m.isNative {
				logs = []map[string]any{{
					"address": m.hub.Hex(),
					"topics": []string{
						forwarder.TopicDepositSweptNative.Hex(),
						m.salt.Hex(),
						padWordAddr(m.child),
						padWordAddr(m.treasury),
					},
					"data":    padWordUint(amt),
					"removed": false,
				}}
			} else {
				logs = []map[string]any{{
					"address": m.token.Hex(),
					"topics": []string{
						forwarder.TopicERC20Transfer.Hex(),
						padWordAddr(m.child),
						padWordAddr(m.treasury),
					},
					"data":    padWordUint(amt),
					"removed": false,
				}}
			}
		}
		status := m.receiptStatus
		if status == "" {
			status = "0x1"
		}
		return map[string]any{
			"transactionHash": hash,
			"status":          status,
			"blockNumber":     "0x100",
			"blockHash":       blockHash,
			"logs":            logs,
		}, nil
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

func TestForwarderERC20SweepSkipsShareBAndGasTopUpAndVerifiesLogs(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 42
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	amount := new(big.Int).Mul(big.NewInt(25), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	rpcMock := &forwarderMockRPC{
		hub:              hub,
		treasury:         treasury,
		operator:         opSigner.Address(),
		initCodeHash:     initHash,
		token:            token,
		child:            child,
		salt:             salt,
		operatorAllowed:  true,
		tokenBal:         amount,
		childNativeBal:   big.NewInt(0), // ZERO gas on child deposit address!
		operatorNative:   new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		emitValidLog:     true,
		receiptLogAmount: amount,
	}
	srv := rpcMock.server(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	entry := PlanEntry{
		Chain:           "bsc",
		Address:         child.Hex(),
		DerivationIndex: idx,
		Token:           strings.ToLower(token.Hex()),
		RawAmount:       amount,
		AmountDecimal:   25,
		Decimals:        18,
	}

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hub},
		InitCodeHash: initHash,
		Lookup: func(_ context.Context, gotIdx uint32, gotAddr string) (string, *ForwarderMeta, error) {
			if gotIdx == idx && strings.EqualFold(gotAddr, child.Hex()) {
				return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{
					Salt:         salt,
					Hub:          hub,
					InitCodeHash: initHash,
				}, nil
			}
			return forwarder.AddressKindHDEOA, nil, nil
		},
	}

	pools := map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
	}
	cfg := Config{
		Confirmations: map[string]uint64{"bsc": 3},
		MinPerAddress: map[string]float64{"bsc": 3},
		GasTopUp:      map[string]float64{"bsc": 0.002},
	}

	// lockedWalletPanicStub proves Shamir wallet is NEVER touched!
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, cfg, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	// Expect job insert (destination = treasury!), addressBusy check, in-flight nonce query, saveJob(sweep_pending), saveJob(swept).
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WithArgs("bsc", child.Hex(), treasury.Hex(), strings.ToLower(token.Hex()), "25", amount.String(), 18, int64(idx), "3").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
	mock.ExpectQuery(`SELECT EXISTS`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).
		WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	out, sweepErr := exec.sweepOne(context.Background(), entry, false)
	require.NoError(t, sweepErr)
	require.Equal(t, "swept", out.Status)
	require.Empty(t, out.GasTxHash, "create2_forwarder must never perform per-address gas top-up")
	require.NotEmpty(t, out.SweepTxHash)
	require.Len(t, rpcMock.sentRawTxs, 1, "must execute in a single operator hub transaction")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderRefusesMarkSweptWhenTransferLogMissing(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 42
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	amount := big.NewInt(1_000_000)
	rpcMock := &forwarderMockRPC{
		hub:             hub,
		treasury:        treasury,
		operator:        opSigner.Address(),
		initCodeHash:    initHash,
		token:           token,
		child:           child,
		salt:            salt,
		operatorAllowed: true,
		tokenBal:        amount,
		childNativeBal:  big.NewInt(0),
		operatorNative:  new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		emitValidLog:    false, // Simulate status=0x1 with NO Transfer(child->treasury) log!
	}
	srv := rpcMock.server(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hub},
		InitCodeHash: initHash,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}

	pools := map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 6},
	}
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{
		Confirmations: map[string]uint64{"bsc": 3},
		GasTopUp:      map[string]float64{"bsc": 0.01, "ethereum": 0.01},
	}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	out, sweepErr := exec.sweepOne(context.Background(), PlanEntry{
		Chain: "bsc", Address: child.Hex(), DerivationIndex: idx,
		Token: strings.ToLower(token.Hex()), RawAmount: amount, AmountDecimal: 1, Decimals: 6,
	}, false)
	require.NoError(t, sweepErr)
	require.Equal(t, "manual_review", out.Status, "must NEVER mark swept when Transfer(child->treasury) log is missing")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderNativeSweepVerifiesDepositSweptNativeEvent(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 9
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	amount := big.NewInt(500_000_000_000_000) // 0.0005 BNB — swept in full without child gas reserve!
	rpcMock := &forwarderMockRPC{
		hub:              hub,
		treasury:         treasury,
		operator:         opSigner.Address(),
		initCodeHash:     initHash,
		child:            child,
		salt:             salt,
		operatorAllowed:  true,
		childNativeBal:   amount,
		operatorNative:   new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		emitValidLog:     true,
		isNative:         true,
		receiptLogAmount: amount,
	}
	srv := rpcMock.server(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hub},
		InitCodeHash: initHash,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}

	pools := map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", NativeToken): {Contract: NativeToken, Decimals: 18, Native: true},
	}
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{
		Confirmations: map[string]uint64{"bsc": 3},
		GasTopUp:      map[string]float64{"bsc": 0.01, "ethereum": 0.01},
	}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	out, sweepErr := exec.sweepOne(context.Background(), PlanEntry{
		Chain: "bsc", Address: child.Hex(), DerivationIndex: idx,
		Token: NativeToken, RawAmount: amount, AmountDecimal: 0.0005, Decimals: 18,
	}, false)
	require.NoError(t, sweepErr)
	require.Equal(t, "swept", out.Status)
	require.Empty(t, out.GasTxHash)
	require.NotEmpty(t, out.SweepTxHash)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderPausedHubFailsClosedBeforeSigning(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 42
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	amount := big.NewInt(1_000_000)
	rpcMock := &forwarderMockRPC{
		hub:             hub,
		treasury:        treasury,
		operator:        opSigner.Address(),
		initCodeHash:    initHash,
		token:           token,
		child:           child,
		salt:            salt,
		paused:          true, // Paused hub MUST fail closed before signing!
		operatorAllowed: true,
		tokenBal:        amount,
		operatorNative:  new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
	}
	srv := rpcMock.server(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hub},
		InitCodeHash: initHash,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}

	pools := map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 6},
	}
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{
		Confirmations: map[string]uint64{"bsc": 3},
		GasTopUp:      map[string]float64{"bsc": 0.01, "ethereum": 0.01},
	}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	out, sweepErr := exec.sweepOne(context.Background(), PlanEntry{
		Chain: "bsc", Address: child.Hex(), DerivationIndex: idx,
		Token: strings.ToLower(token.Hex()), RawAmount: amount, AmountDecimal: 1, Decimals: 6,
	}, false)
	require.ErrorIs(t, sweepErr, forwarder.ErrHubPaused)
	require.Equal(t, "pending", out.Status)
	require.Empty(t, rpcMock.sentRawTxs, "must NEVER sign or broadcast when hub is paused")
	require.NoError(t, mock.ExpectationsWereMet())
}

// Regression for audit Blocker #1a: when evm_forwarder is later disabled or operator key
// is missing on restart, create2_forwarder rows MUST fail closed and NEVER fall through
// into legacy HD EOA gas funding or signing.
func TestForwarderDisabledOrKeyMissingFailsClosedWithoutHDEOAFallback(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 17
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	rpcMock := &forwarderMockRPC{hub: hub, treasury: treasury, initCodeHash: initHash}
	srv := rpcMock.server(t)
	pools := map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 6},
	}

	disabledRT := &ForwarderRuntime{
		Enabled: false, // disabled AND Signer == nil
		Signer:  nil,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}
	exec := NewExecutor(nil, pools, lockedWalletPanicStub{}, Config{
		HotWalletEVM:  treasury.Hex(),
		Confirmations: map[string]uint64{"bsc": 3},
	}, tokens, nil, 0)
	exec.SetForwarder(disabledRT)

	out, err := exec.sweepOne(context.Background(), PlanEntry{
		Chain: "bsc", Address: child.Hex(), DerivationIndex: idx,
		Token: strings.ToLower(token.Hex()), RawAmount: big.NewInt(1_000_000), AmountDecimal: 1, Decimals: 6,
	}, false)
	require.Error(t, err)
	require.Equal(t, "failed", out.Status)
	require.Empty(t, rpcMock.sentRawTxs)
}

// Regression for audit Blocker #1b + Major #4: SweptAudit & observeReleased still
// verify forwarder receipt logs when evm_forwarder is disabled/keyless, and fail closed
// if job.Destination diverges from configured Treasury.
func TestForwarderVerifyWhenDisabledAndRejectsTreasuryMismatch(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	attacker := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 21
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)
	amount := big.NewInt(500_000)

	rpcMock := &forwarderMockRPC{
		hub:              hub,
		treasury:         treasury,
		initCodeHash:     initHash,
		child:            child,
		salt:             salt,
		sentRawTxs:       []string{"0x01"},
		emitValidLog:     true,
		isNative:         true,
		receiptLogAmount: amount,
	}
	srv := rpcMock.server(t)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", NativeToken): {Contract: NativeToken, Decimals: 18, Native: true},
	}

	// Disabled & keyless runtime: checkSwept MUST still verify DepositSweptNative instead of falling back to checkNativeSwept!
	disabledRT := &ForwarderRuntime{
		Enabled:  false,
		Signer:   nil,
		Treasury: treasury,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}
	exec := NewExecutor(nil, map[string]*rpc.Pool{"bsc": pool}, nil, Config{Confirmations: map[string]uint64{"bsc": 3}}, tokens, nil, 0)
	exec.SetForwarder(disabledRT)

	job := &sweepJob{
		PlanEntry:   PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: idx, Token: NativeToken, RawAmount: amount, Decimals: 18},
		ID:          55,
		Version:     1,
		Destination: treasury.Hex(),
		SweepHash:   "0x" + strings.Repeat("11", 32),
	}
	obs, reason, err := exec.checkSwept(context.Background(), pool, job)
	require.NoError(t, err)
	require.Equal(t, sweptStillConfirmed, obs, "valid swept native forwarder tx must stay confirmed even when disabled; reason=%s", reason)

	// Major #4: tampered job.Destination != configured Treasury MUST fail closed!
	tampered := *job
	tampered.Destination = attacker.Hex()
	obs, _, err = exec.checkSwept(context.Background(), pool, &tampered)
	require.NoError(t, err)
	require.Equal(t, sweptRolledBack, obs, "destination mismatch against configured treasury must fail closed")

	// Blocker #1b (observeReleased): status=0x1 with missing DepositSweptNative log MUST NOT mark swept!
	rpcMock.emitValidLog = false
	outRes := &ReconcileResult{JobID: job.ID, Chain: "bsc", Status: "failed"}
	res, err := exec.observeReleased(context.Background(), pool, job, outRes, 3)
	require.NoError(t, err)
	require.Equal(t, ReconcileObserved, res.Action)
	require.NotEqual(t, "swept", res.Status)
}

// Regression for audit Major #5: monotonic operator nonce tracking (max of RPC, DB in-flight,
// and in-memory watermark) + stale-tx release checking GasPayer (operator) instead of deposit child.
func TestForwarderOperatorNonceMonotonicAndStaleReleaseUsesGasPayer(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-test-v1"))
	const idx uint32 = 33
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	var checkedNonceAddrs []string
	rpcMock := &forwarderMockRPC{
		hub:             hub,
		treasury:        treasury,
		operator:        opSigner.Address(),
		initCodeHash:    initHash,
		child:           child,
		salt:            salt,
		txByHashMissing: true,
		nonceHandler: func(addr, tag string) string {
			checkedNonceAddrs = append(checkedNonceAddrs, strings.ToLower(addr)+":"+tag)
			if strings.EqualFold(addr, opSigner.Address().Hex()) {
				if tag == "latest" {
					return "0x9" // operator confirmed nonce 9 > job nonce 6 => consumed!
				}
				return "0x5" // lagging pending RPC returns 5
			}
			return "0x0" // deposit child contract nonce is 0
		},
	}
	srv := rpcMock.server(t)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hub},
		InitCodeHash: initHash,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}
	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, nil, Config{Confirmations: map[string]uint64{"bsc": 3}}, nil, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	// 1. DB reports in-flight sweep_pending nonce 10 while lagging RPC returns 5 -> must pick 11!
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).
		WithArgs("bsc", opSigner.Address().Hex()).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(int64(10)))
	n1, err := exec.nextForwarderOperatorNonceLocked(context.Background(), pool, "bsc", opSigner.Address())
	require.NoError(t, err)
	require.Equal(t, uint64(11), n1)
	rt.recordNonceLocked("bsc", n1)

	// 2. Next call when DB returns NULL & RPC still returns 5 -> in-memory watermark forces 12!
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).
		WithArgs("bsc", opSigner.Address().Hex()).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	n2, err := exec.nextForwarderOperatorNonceLocked(context.Background(), pool, "bsc", opSigner.Address())
	require.NoError(t, err)
	require.Equal(t, uint64(12), n2)

	// 3. Stale-tx release checks ConfirmedNonce on operator (GasPayer), NOT child deposit contract!
	checkedNonceAddrs = nil
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	staleJob := &sweepJob{
		PlanEntry:  PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: idx, AddressKind: forwarder.AddressKindCreate2Forwarder},
		ID:         77,
		Version:    1,
		Status:     "sweep_pending",
		GasPayer:   opSigner.Address().Hex(),
		SweepNonce: "6",
		SweepRaw:   "0xdead",
		SweepHash:  "0x" + strings.Repeat("22", 32),
	}
	released, err := exec.releaseStaleTransaction(context.Background(), pool, staleJob, false, false)
	require.NoError(t, err)
	require.True(t, released, "consumed operator nonce must release stale forwarder sweep")
	require.Equal(t, "failed", staleJob.Status)
	require.Contains(t, checkedNonceAddrs, strings.ToLower(opSigner.Address().Hex())+":latest")
	require.NotContains(t, checkedNonceAddrs, strings.ToLower(child.Hex())+":latest")
	require.NoError(t, mock.ExpectationsWereMet())
}

type staticPlannerReader struct {
	balances []AddressBalance
}

func (r *staticPlannerReader) UnsweptBalances(_ context.Context, _ string) ([]AddressBalance, error) {
	return r.balances, nil
}

func TestPlannerIsForwarderBalancePropagatesDBErrorsFailClosed(t *testing.T) {
	const (
		addr  = "0x3333333333333333333333333333333333333333"
		token = "0x55d398326f99059ff775485246999027b3197955"
	)
	amount := new(big.Int).Mul(big.NewInt(20), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	reader := &staticPlannerReader{
		balances: []AddressBalance{{
			Chain: "bsc", Address: addr, DerivationIndex: 5,
			Token: token, Raw: amount, Decimals: 18,
		}},
	}
	cfg := Config{
		GlobalThreshold: 10,
		MinPerAddress:   map[string]float64{"bsc": 3},
		GasTopUp:        map[string]float64{"bsc": 0.01},
	}

	t.Run("Lookup error fails closed in BuildPlan instead of guessing HD EOA", func(t *testing.T) {
		dbErr := errors.New("postgres read timeout")
		p := NewPlanner(nil, reader, cfg, nil)
		p.SetForwarder(&ForwarderRuntime{
			Enabled: true,
			Lookup: func(context.Context, uint32, string) (string, *ForwarderMeta, error) {
				return "", nil, dbErr
			},
		})
		isFwd, err := p.isForwarderBalance(context.Background(), "bsc", 5, addr)
		require.ErrorIs(t, err, dbErr)
		require.False(t, isFwd)

		plan, err := p.BuildPlan(context.Background())
		require.ErrorIs(t, err, dbErr)
		require.Nil(t, plan)
	})

	t.Run("pool DB query error fails closed in BuildPlan", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`FROM crypto_address_pool`).
			WithArgs(int64(5), addr).
			WillReturnError(errors.New("db connection dropped"))

		p := NewPlanner(db, reader, cfg, nil)
		p.SetForwarder(&ForwarderRuntime{Enabled: true})
		plan, err := p.BuildPlan(context.Background())
		require.Error(t, err)
		require.Nil(t, plan)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unsupported address_kind fails closed", func(t *testing.T) {
		p := NewPlanner(nil, reader, cfg, nil)
		p.SetForwarder(&ForwarderRuntime{
			Enabled: true,
			Lookup: func(context.Context, uint32, string) (string, *ForwarderMeta, error) {
				return "unexpected_kind", nil, nil
			},
		})
		plan, err := p.BuildPlan(context.Background())
		require.Error(t, err)
		require.Nil(t, plan)
	})

	t.Run("sql.ErrNoRows still resolves cleanly as legacy HD EOA", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`FROM crypto_address_pool`).
			WithArgs(int64(5), addr).
			WillReturnError(sql.ErrNoRows)

		p := NewPlanner(db, reader, cfg, nil)
		p.SetForwarder(&ForwarderRuntime{Enabled: true})
		plan, err := p.BuildPlan(context.Background())
		require.NoError(t, err)
		require.Len(t, plan.Entries, 1)
		require.Empty(t, plan.Entries[0].AddressKind)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestForwarderRetiredHubSweepRoutesToRetiredTreasury(t *testing.T) {
	hubV2 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasuryV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHashV2 := crypto.Keccak256Hash([]byte("kedaya-receiver-v2"))
	hubV1 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	treasuryV1 := common.HexToAddress("0x4444444444444444444444444444444444444444")
	initHashV1 := crypto.Keccak256Hash([]byte("kedaya-receiver-v1"))
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")

	const idx uint32 = 12
	salt := forwarder.SaltFromIndex(uint64(idx))
	childV1 := forwarder.PredictDepositAddress(hubV1, salt, initHashV1)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{
		56: {hubV2, hubV1},
	})
	require.NoError(t, err)
	defer opSigner.Close()

	amount := big.NewInt(5_000_000)
	rpcMock := &forwarderMockRPC{
		hub:              hubV1,
		treasury:         treasuryV1,
		operator:         opSigner.Address(),
		initCodeHash:     initHashV1,
		token:            token,
		child:            childV1,
		salt:             salt,
		operatorAllowed:  true,
		tokenBal:         amount,
		childNativeBal:   big.NewInt(0),
		operatorNative:   new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		emitValidLog:     true,
		receiptLogAmount: amount,
	}
	srv := rpcMock.server(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasuryV2,
		Hubs:         map[string]common.Address{"bsc": hubV2},
		InitCodeHash: initHashV2,
		RetiredHubs: []ForwarderHubSpec{
			{
				Treasury:     treasuryV1,
				Hubs:         map[string]common.Address{"bsc": hubV1},
				InitCodeHash: initHashV1,
			},
		},
		Lookup: func(_ context.Context, gotIdx uint32, gotAddr string) (string, *ForwarderMeta, error) {
			if gotIdx == idx && strings.EqualFold(gotAddr, childV1.Hex()) {
				return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{
					Salt:         salt,
					Hub:          hubV1,
					InitCodeHash: initHashV1,
				}, nil
			}
			return forwarder.AddressKindHDEOA, nil, nil
		},
	}

	pools := map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())}
	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 6},
	}
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 3},
		GasTopUp:         map[string]float64{"bsc": 0.002},
		ForwarderEnabled: true,
	}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	// Destination MUST be retired treasuryV1 (not active treasuryV2!).
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WithArgs("bsc", childV1.Hex(), treasuryV1.Hex(), strings.ToLower(token.Hex()), "5", amount.String(), 6, int64(idx), "3").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(201)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	out, sweepErr := exec.sweepOne(context.Background(), PlanEntry{
		Chain: "bsc", Address: childV1.Hex(), DerivationIndex: idx,
		Token: strings.ToLower(token.Hex()), RawAmount: amount, AmountDecimal: 5, Decimals: 6,
	}, false)
	require.NoError(t, sweepErr)
	require.Equal(t, "swept", out.Status)
	require.Len(t, rpcMock.sentRawTxs, 1)

	rawBytes, decErr := hex.DecodeString(strings.TrimPrefix(rpcMock.sentRawTxs[0], "0x"))
	require.NoError(t, decErr)
	var signed types.Transaction
	require.NoError(t, signed.UnmarshalBinary(rawBytes))
	require.Equal(t, hubV1, *signed.To(), "retired pool row must invoke retired HubV1")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderEIP1559EthereumGasBudgetAndFeeSplit(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0xdac17f958d2ee523a2206206994597c13d831ec7")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-eth-v1"))
	const idx uint32 = 8
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{1: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	amount := big.NewInt(100_000_000)
	baseFee := big.NewInt(25_000_000_000) // 25 gwei
	tip := big.NewInt(1_500_000_000)      // 1.5 gwei
	wantFeeCap := big.NewInt(51_500_000_000)
	blockHash := "0x" + strings.Repeat("cd", 32)
	var sentRaw []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x1"
		case "eth_blockNumber":
			res = "0x200"
		case "eth_getBlockByNumber":
			res = map[string]any{"number": "0x200", "hash": blockHash, "baseFeePerGas": "0x" + baseFee.Text(16)}
		case "eth_maxPriorityFeePerGas":
			res = "0x" + tip.Text(16)
		case "eth_gasPrice":
			res = "0x" + new(big.Int).Add(baseFee, tip).Text(16)
		case "eth_getCode":
			res = "0x6080604052"
		case "eth_estimateGas":
			res = "0x4e200" // 320,000 -> +25% = 400,000 gas (cost at 51.5 gwei = 0.0206 ETH > 0.008 ETH Mode 1 budget, <= 0.032 ETH Mode 3 budget!)
		case "eth_getBalance":
			res = "0x" + new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil).Text(16)
		case "eth_getTransactionCount":
			res = "0x2"
		case "eth_call":
			var callObj struct{ Data string }
			_ = json.Unmarshal(req.Params[0], &callObj)
			d := strings.TrimPrefix(strings.ToLower(callObj.Data), "0x")
			switch {
			case strings.HasPrefix(d, "70a08231"):
				res = padWordUint(amount)
			case d[:8] == hex.EncodeToString(forwarder.SelectorTreasury[:]):
				res = padWordAddr(treasury)
			case d[:8] == hex.EncodeToString(forwarder.SelectorFactory[:]):
				res = padWordAddr(hub)
			case d[:8] == hex.EncodeToString(forwarder.SelectorPaused[:]):
				res = padWordUint(big.NewInt(0))
			case d[:8] == hex.EncodeToString(forwarder.SelectorIsOperator[:]):
				res = padWordUint(big.NewInt(1))
			case d[:8] == hex.EncodeToString(forwarder.SelectorEnforceTokenAllowlist[:]):
				res = padWordUint(big.NewInt(1))
			case d[:8] == hex.EncodeToString(forwarder.SelectorInitCodeHash[:]):
				res = initHash.Hex()
			case d[:8] == hex.EncodeToString(forwarder.SelectorPredictDepositAddress[:]):
				saltBytes, _ := hex.DecodeString(d[8:72])
				res = padWordAddr(forwarder.PredictDepositAddress(hub, common.BytesToHash(saltBytes), initHash))
			case d[:8] == hex.EncodeToString(forwarder.SelectorHubVersion[:]):
				// Standard v1 Hub returns empty bytes or reverts on hubVersion().
				res = "0x"
			}
		case "eth_sendRawTransaction":
			var raw string
			_ = json.Unmarshal(req.Params[0], &raw)
			sentRaw = append(sentRaw, raw)
			b, _ := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
			var tx types.Transaction
			_ = tx.UnmarshalBinary(b)
			res = tx.Hash().Hex()
		case "eth_getTransactionReceipt":
			var h string
			_ = json.Unmarshal(req.Params[0], &h)
			res = map[string]any{
				"transactionHash": h, "status": "0x1", "blockNumber": "0x100", "blockHash": blockHash,
				"logs": []map[string]any{{
					"address": token.Hex(),
					"topics":  []string{forwarder.TopicERC20Transfer.Hex(), padWordAddr(child), padWordAddr(treasury)},
					"data":    padWordUint(amount),
					"removed": false,
				}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"ethereum": hub},
		InitCodeHash: initHash,
		Lookup: func(_ context.Context, _ uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash}, nil
		},
	}
	pools := map[string]*rpc.Pool{"ethereum": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(1)}
	tokens := map[string]TokenSpec{
		tokenSpecKey("ethereum", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 6},
	}
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"ethereum": 64},
		GasTopUp:         map[string]float64{"ethereum": 0.008}, // Mode 1 default (0.008 ETH); Mode 3 effective = 0.032 ETH!
		ForwarderEnabled: true,
	}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(301)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	out, sweepErr := exec.sweepOne(context.Background(), PlanEntry{
		Chain: "ethereum", Address: child.Hex(), DerivationIndex: idx,
		Token: strings.ToLower(token.Hex()), RawAmount: amount, AmountDecimal: 100, Decimals: 6,
	}, false)
	require.NoError(t, sweepErr)
	require.Equal(t, "swept", out.Status)
	require.Len(t, sentRaw, 1)

	rawBytes, decErr := hex.DecodeString(strings.TrimPrefix(sentRaw[0], "0x"))
	require.NoError(t, decErr)
	var tx types.Transaction
	require.NoError(t, tx.UnmarshalBinary(rawBytes))
	require.Equal(t, 0, tx.GasTipCap().Cmp(tip), "EIP-1559 tip must be bounded priority fee, not full gasPrice")
	require.Equal(t, 0, tx.GasFeeCap().Cmp(wantFeeCap), "EIP-1559 feeCap must be 2*baseFee + tip")
	require.Equal(t, uint64(400_000), tx.Gas())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderInFlightCapFeeReservationAndPreBroadcastRollback(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-inflight-v1"))
	salt := forwarder.SaltFromIndex(1)
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	var sendErrMsg string
	operatorBal := big.NewInt(500_000_000_000_000) // 0.0005 BNB (covers 1 tx of 250k * 1 gwei = 0.00025 BNB, NOT 2 concurrent!)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "eth_sendRawTransaction" && sendErrMsg != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"error": map[string]any{"code": -32000, "message": sendErrMsg},
			})
			return
		}
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_getBlockByNumber":
			res = map[string]any{"number": "0x100"}
		case "eth_gasPrice":
			res = "0x3b9aca00" // 1 gwei
		case "eth_estimateGas":
			res = "0x30d40" // 200k -> buffered 250k -> fee = 0.00025 BNB
		case "eth_getBalance":
			res = "0x" + operatorBal.Text(16)
		case "eth_getTransactionCount":
			res = "0x5"
		case "eth_sendRawTransaction":
			var raw string
			_ = json.Unmarshal(req.Params[0], &raw)
			b, _ := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
			var tx types.Transaction
			_ = tx.UnmarshalBinary(b)
			res = tx.Hash().Hex()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hub},
		InitCodeHash: initHash,
		MaxInFlight:  2,
	}
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(56)
	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 3},
		GasTopUp:         map[string]float64{"bsc": 0.002},
		ForwarderEnabled: true,
	}, nil, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	calldata, err := forwarder.EncodeSweepERC20(salt, token)
	require.NoError(t, err)
	meta := &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash, Treasury: treasury}

	// 1. Pre-broadcast rejection ("fee cap below base fee") MUST roll back DB job and NOT advance nonce watermark!
	sendErrMsg = "max fee per gas less than block base fee"
	job1 := &sweepJob{
		PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: 1, Token: token.Hex(), RawAmount: big.NewInt(1000)},
		ID:        401, Version: 1, Status: "planned", Destination: treasury.Hex(), Confirmations: 3,
	}
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1)) // persist sweep_pending
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1)) // rollback to planned!

	_, prepErr := exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job1, meta, opSigner.Address(), calldata)
	require.Error(t, prepErr)
	require.Equal(t, "planned", job1.Status)
	require.Empty(t, job1.SweepRaw)
	require.Empty(t, job1.SweepNonce)
	_, hasMemNonce := rt.nextMinNonceLocked("bsc")
	require.False(t, hasMemNonce, "pre-broadcast rejection must NOT advance in-memory nonce watermark")

	// 2. Subsequent successful broadcast reuses nonce 5 (not 6!) and reserves 0.00025 BNB in-flight fee.
	sendErrMsg = ""
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	justBroadcast, prepErr := exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job1, meta, opSigner.Address(), calldata)
	require.NoError(t, prepErr)
	require.True(t, justBroadcast)
	require.Equal(t, "5", job1.SweepNonce, "next broadcast must reuse rolled-back nonce 5")

	// 3. Second concurrent broadcast succeeds (2nd tx fits in 0.0005 BNB, hits MaxInFlight=2).
	job2 := &sweepJob{
		PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: 1, Token: token.Hex(), RawAmount: big.NewInt(1000)},
		ID:        402, Version: 1, Status: "planned", Destination: treasury.Hex(), Confirmations: 3,
	}
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(int64(5)))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	justBroadcast, prepErr = exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job2, meta, opSigner.Address(), calldata)
	require.NoError(t, prepErr)
	require.True(t, justBroadcast)
	require.Equal(t, "6", job2.SweepNonce)

	// 4. Third concurrent broadcast hits MaxInFlight=2 cap -> defers with errGasPayerPending!
	job3 := &sweepJob{
		PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: 1, Token: token.Hex(), RawAmount: big.NewInt(1000)},
		ID:        403, Version: 1, Status: "planned", Destination: treasury.Hex(), Confirmations: 3,
	}
	_, prepErr = exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job3, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, prepErr, errGasPayerPending)

	// 5. Raise MaxInFlight to 8 while operatorBal is still 0.0005 BNB (0.0005 already reserved) -> defers with errGasPayerUnderfunded!
	rt.MaxInFlight = 8
	_, prepErr = exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job3, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, prepErr, errGasPayerUnderfunded)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderRestartHydratesPendingInFlightCapAndFeeReservations(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-hydrate-v1"))
	salt := forwarder.SaltFromIndex(1)
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	calldata, err := forwarder.EncodeSweepERC20(salt, token)
	require.NoError(t, err)
	meta := &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash, Treasury: treasury}

	// Build two persisted signed transactions (nonces 5 and 6) costing 0.00025 BNB each.
	feeCap := big.NewInt(1_000_000_000) // 1 gwei * 250,000 = 0.00025 BNB
	raw5, _, err := opSigner.SignHubCall(forwarder.HubCallRequest{
		ChainID: 56, To: hub, Data: calldata, Nonce: 5, GasLimit: 250_000, GasTipCap: feeCap, GasFeeCap: feeCap,
	})
	require.NoError(t, err)
	raw6, _, err := opSigner.SignHubCall(forwarder.HubCallRequest{
		ChainID: 56, To: hub, Data: calldata, Nonce: 6, GasLimit: 250_000, GasTipCap: feeCap, GasFeeCap: feeCap,
	})
	require.NoError(t, err)

	operatorBal := big.NewInt(500_000_000_000_000) // 0.0005 BNB
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_getBlockByNumber":
			res = map[string]any{"number": "0x200", "baseFeePerGas": "0x1dcd6500"}
		case "eth_maxPriorityFeePerGas", "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_estimateGas":
			res = "0x30d40" // 200,000 -> +25% = 250,000
		case "eth_getBalance":
			res = "0x" + operatorBal.Text(16)
		case "eth_getTransactionCount":
			res = "0x5"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(56)

	// Case 1: Fresh ForwarderRuntime (after restart/reload) with MaxInFlight=2 MUST
	// hydrate nonces 5 & 6 from sweep_records and reject new work with errGasPayerPending.
	db1, mock1, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db1.Close() }()
	rt1 := &ForwarderRuntime{
		Enabled: true, Signer: opSigner, Treasury: treasury,
		Hubs: map[string]common.Address{"bsc": hub}, InitCodeHash: initHash, MaxInFlight: 2,
	}
	exec1 := NewExecutor(db1, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations: map[string]uint64{"bsc": 3}, GasTopUp: map[string]float64{"bsc": 0.002}, ForwarderEnabled: true,
	}, nil, nil, 0)
	exec1.SetForwarder(rt1)
	exec1.store = db1
	mock1.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).
		WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}).AddRow("5", raw5).AddRow("6", raw6))

	job := &sweepJob{
		PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: 1, Token: token.Hex(), RawAmount: big.NewInt(1000)},
		ID:        501, Version: 1, Status: "planned", Destination: treasury.Hex(), Confirmations: 3,
	}
	_, err = exec1.prepareAndBroadcastForwarderSweep(t.Context(), pool, job, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, err, errGasPayerPending, "restarted runtime must enforce MaxInFlight from persisted pending rows")
	require.NoError(t, mock1.ExpectationsWereMet())

	// Case 2: Fresh ForwarderRuntime with MaxInFlight=8 and 0.0005 BNB balance MUST
	// count persisted 0.00025 + 0.00025 BNB reservations and fail with errGasPayerUnderfunded.
	db2, mock2, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db2.Close() }()
	rt2 := &ForwarderRuntime{
		Enabled: true, Signer: opSigner, Treasury: treasury,
		Hubs: map[string]common.Address{"bsc": hub}, InitCodeHash: initHash, MaxInFlight: 8,
	}
	exec2 := NewExecutor(db2, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations: map[string]uint64{"bsc": 3}, GasTopUp: map[string]float64{"bsc": 0.002}, ForwarderEnabled: true,
	}, nil, nil, 0)
	exec2.SetForwarder(rt2)
	exec2.store = db2
	mock2.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).
		WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}).AddRow("5", raw5).AddRow("6", raw6))

	_, err = exec2.prepareAndBroadcastForwarderSweep(t.Context(), pool, job, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, err, errGasPayerUnderfunded, "restarted runtime must enforce reserved fee balance from persisted pending rows")
	require.NoError(t, mock2.ExpectationsWereMet())
}

func TestForwarderAmbiguousPoolFailureDoesNotRollbackSignedState(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-ambig-v1"))
	salt := forwarder.SaltFromIndex(2)
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	defer opSigner.Close()

	baseRPC := func(w http.ResponseWriter, req struct {
		ID     any               `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}) bool {
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_getBlockByNumber":
			res = map[string]any{"number": "0x200", "baseFeePerGas": "0x1dcd6500"}
		case "eth_maxPriorityFeePerGas", "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_estimateGas":
			res = "0x30d40"
		case "eth_getBalance":
			res = "0xde0b6b3a7640000"
		case "eth_getTransactionCount":
			res = "0x7"
		default:
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		return true
	}

	// Endpoint A fails with HTTP 502 on eth_sendRawTransaction (ambiguous: may have accepted tx!).
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if baseRPC(w, req) {
			return
		}
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer srvA.Close()

	// Endpoint B rejects eth_sendRawTransaction with "transaction pool is full" (CategoryRejectedKnown).
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if baseRPC(w, req) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"error": map[string]any{"code": -32000, "message": "txpool is full"},
		})
	}))
	defer srvB.Close()

	pool := rpc.NewPoolWithHTTPClient(srvA.URL+","+srvB.URL, srvA.Client()).WithChainID(56)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rt := &ForwarderRuntime{
		Enabled: true, Signer: opSigner, Treasury: treasury,
		Hubs: map[string]common.Address{"bsc": hub}, InitCodeHash: initHash, MaxInFlight: 4,
	}
	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations: map[string]uint64{"bsc": 3}, GasTopUp: map[string]float64{"bsc": 0.002}, ForwarderEnabled: true,
	}, nil, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	calldata, err := forwarder.EncodeSweepERC20(salt, token)
	require.NoError(t, err)
	meta := &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash, Treasury: treasury}
	job := &sweepJob{
		PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: 2, Token: token.Hex(), RawAmount: big.NewInt(1000)},
		ID:        601, Version: 1, Status: "planned", Destination: treasury.Hex(), Confirmations: 3,
	}

	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1)) // ONLY sweep_pending persist; NO rollback UPDATE!

	justBroadcast, prepErr := exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job, meta, opSigner.Address(), calldata)
	require.NoError(t, prepErr)
	require.False(t, justBroadcast)
	require.Equal(t, "sweep_pending", job.Status, "ambiguous multi-endpoint broadcast MUST retain sweep_pending state")
	require.NotEmpty(t, job.SweepRaw)
	require.NotEmpty(t, job.SweepHash)
	require.Equal(t, "7", job.SweepNonce)
	nextMin, hasMem := rt.nextMinNonceLocked("bsc")
	require.True(t, hasMem)
	require.Equal(t, uint64(8), nextMin, "ambiguous broadcast must advance in-memory nonce watermark")
	require.NoError(t, mock.ExpectationsWereMet())
}
