package sweeper

import (
	"context"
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
		return "0x5", nil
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
		case hex.EncodeToString(forwarder.SelectorInitCodeHash[:]):
			return m.initCodeHash.Hex(), nil
		case hex.EncodeToString(forwarder.SelectorPredictDepositAddress[:]):
			saltBytes, _ := hex.DecodeString(dataHex[8:72])
			pred := forwarder.PredictDepositAddress(m.hub, common.BytesToHash(saltBytes), m.initCodeHash)
			return padWordAddr(pred), nil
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

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64]common.Address{56: hub})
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

	// Expect job insert (destination = treasury!), addressBusy check, saveJob(sweep_pending), saveJob(swept).
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WithArgs("bsc", child.Hex(), treasury.Hex(), strings.ToLower(token.Hex()), "25", amount.String(), 18, int64(idx), "3").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
	mock.ExpectQuery(`SELECT EXISTS`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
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

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64]common.Address{56: hub})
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
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{Confirmations: map[string]uint64{"bsc": 3}}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(88)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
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

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64]common.Address{56: hub})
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
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{Confirmations: map[string]uint64{"bsc": 3}}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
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

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64]common.Address{56: hub})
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
	exec := NewExecutor(db, pools, lockedWalletPanicStub{}, Config{Confirmations: map[string]uint64{"bsc": 3}}, tokens, nil, 0)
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
