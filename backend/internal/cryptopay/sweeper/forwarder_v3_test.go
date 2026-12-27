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
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

type v3MockRPC struct {
	mu               sync.Mutex
	hubs             map[common.Address]v3HubMockSpec
	operator         common.Address
	token            common.Address
	tokenBalances    map[string]*big.Int
	incidentalNative map[string]*big.Int // lower(child) -> native wei swept alongside ERC20
	operatorNative   *big.Int
	nonce            uint64
	sentTxs          []*types.Transaction
	receiptByTxHash  map[string]map[string]any
	blockTxsByNumber map[string][]string
}

type v3HubMockSpec struct {
	version    uint64
	treasury   common.Address
	initHash   common.Hash
	impl       common.Address
	isV1Revert bool
}

func (m *v3MockRPC) server(t *testing.T) *httptest.Server {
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
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32000, "message": rpcErr.Error()},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (m *v3MockRPC) handle(method string, params []json.RawMessage) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	blockHash := "0x" + strings.Repeat("ab", 32)
	const gp = "0x3b9aca00" // 1 gwei
	switch method {
	case "eth_chainId":
		return "0x38", nil // BSC 56
	case "eth_blockNumber":
		return "0x200", nil
	case "eth_getBlockByNumber":
		var tag string
		_ = json.Unmarshal(params[0], &tag)
		if tag == "finalized" || tag == "safe" {
			return map[string]any{"number": "0x200", "hash": blockHash, "baseFeePerGas": gp}, nil
		}
		res := map[string]any{"number": tag, "hash": blockHash, "baseFeePerGas": gp}
		if txs := m.blockTxsByNumber[strings.ToLower(tag)]; len(txs) > 0 {
			res["transactions"] = txs
		}
		return res, nil
	case "eth_gasPrice", "eth_maxPriorityFeePerGas":
		return gp, nil
	case "eth_getCode":
		return "0x6080604052", nil
	case "eth_estimateGas":
		return "0x30d40", nil // 200,000 gas
	case "eth_getBalance":
		var addr string
		_ = json.Unmarshal(params[0], &addr)
		if strings.EqualFold(addr, m.operator.Hex()) {
			return "0x" + m.operatorNative.Text(16), nil
		}
		return "0x0", nil
	case "eth_getTransactionCount":
		return fmt.Sprintf("0x%x", m.nonce), nil
	case "eth_call":
		var callObj struct {
			To   string `json:"to"`
			Data string `json:"data"`
		}
		_ = json.Unmarshal(params[0], &callObj)
		dataHex := strings.TrimPrefix(strings.ToLower(callObj.Data), "0x")
		if strings.HasPrefix(dataHex, "70a08231") && len(dataHex) >= 72 {
			addr := common.HexToAddress("0x" + dataHex[32:72])
			bal := m.tokenBalances[strings.ToLower(addr.Hex())]
			if bal == nil {
				bal = big.NewInt(0)
			}
			return padWordUint(bal), nil
		}
		target := common.HexToAddress(callObj.To)
		spec, ok := m.hubs[target]
		if !ok {
			return nil, fmt.Errorf("unknown hub %s", target.Hex())
		}
		switch dataHex[:8] {
		case hex.EncodeToString(forwarder.SelectorTreasury[:]):
			return padWordAddr(spec.treasury), nil
		case hex.EncodeToString(forwarder.SelectorFactory[:]):
			return padWordAddr(target), nil
		case hex.EncodeToString(forwarder.SelectorPaused[:]):
			return padWordUint(big.NewInt(0)), nil
		case hex.EncodeToString(forwarder.SelectorIsOperator[:]):
			return padWordUint(big.NewInt(1)), nil
		case hex.EncodeToString(forwarder.SelectorEnforceTokenAllowlist[:]):
			return padWordUint(big.NewInt(1)), nil
		case hex.EncodeToString(forwarder.SelectorInitCodeHash[:]):
			return spec.initHash.Hex(), nil
		case hex.EncodeToString(forwarder.SelectorPredictDepositAddress[:]):
			saltBytes, _ := hex.DecodeString(dataHex[8:72])
			return padWordAddr(forwarder.PredictDepositAddress(target, common.BytesToHash(saltBytes), spec.initHash)), nil
		case hex.EncodeToString(forwarder.SelectorHubVersion[:]):
			if spec.isV1Revert {
				return nil, errors.New("execution reverted")
			}
			return padWordUint64(spec.version), nil
		case hex.EncodeToString(forwarder.SelectorImplementation[:]):
			return padWordAddr(spec.impl), nil
		case hex.EncodeToString(forwarder.SelectorGovernanceDelay[:]):
			return padWordUint64(172800), nil
		case hex.EncodeToString(forwarder.SelectorPendingTreasury[:]),
			hex.EncodeToString(forwarder.SelectorPendingImplementation[:]),
			hex.EncodeToString(forwarder.SelectorPendingOwner[:]):
			return padWordAddr(common.Address{}), nil
		case hex.EncodeToString(forwarder.SelectorTreasuryEffectiveAt[:]),
			hex.EncodeToString(forwarder.SelectorUpgradeEffectiveAt[:]),
			hex.EncodeToString(forwarder.SelectorGovernanceDelayPending[:]),
			hex.EncodeToString(forwarder.SelectorPendingGovernanceDelay[:]),
			hex.EncodeToString(forwarder.SelectorGovernanceDelayEffectiveAt[:]),
			hex.EncodeToString(forwarder.SelectorOwnershipEffectiveAt[:]):
			return padWordUint64(0), nil
		default:
			return nil, fmt.Errorf("unexpected selector %s", dataHex[:8])
		}
	case "eth_sendRawTransaction":
		var rawHex string
		_ = json.Unmarshal(params[0], &rawHex)
		rawBytes, err := hex.DecodeString(strings.TrimPrefix(rawHex, "0x"))
		if err != nil {
			return nil, err
		}
		var tx types.Transaction
		if err := tx.UnmarshalBinary(rawBytes); err != nil {
			return nil, err
		}
		m.sentTxs = append(m.sentTxs, &tx)
		m.nonce++
		target := *tx.To()
		spec := m.hubs[target]
		salt, tok, decErr := forwarder.DecodeSweepERC20Calldata(tx.Data())
		if decErr != nil {
			return nil, decErr
		}
		child := forwarder.PredictDepositAddress(target, salt, spec.initHash)
		bal := m.tokenBalances[strings.ToLower(child.Hex())]
		if bal == nil {
			bal = big.NewInt(0)
		}
		logs := []map[string]any{
			{
				"address": tok.Hex(),
				"topics": []string{
					forwarder.TopicERC20Transfer.Hex(),
					padWordAddr(child),
					padWordAddr(spec.treasury),
				},
				"data": padWordUint(bal),
			},
		}
		if inc := m.incidentalNative[strings.ToLower(child.Hex())]; inc != nil && inc.Sign() > 0 {
			logs = append(logs, map[string]any{
				"address": target.Hex(),
				"topics": []string{
					forwarder.TopicDepositSweptNative.Hex(),
					salt.Hex(),
					padWordAddr(child),
					padWordAddr(spec.treasury),
				},
				"data": padWordUint(inc),
			})
		}
		if m.receiptByTxHash == nil {
			m.receiptByTxHash = make(map[string]map[string]any)
		}
		m.receiptByTxHash[strings.ToLower(tx.Hash().Hex())] = map[string]any{
			"transactionHash": tx.Hash().Hex(),
			"status":          "0x1",
			"blockNumber":     "0x1f0",
			"blockHash":       blockHash,
			"logs":            logs,
		}
		return tx.Hash().Hex(), nil
	case "eth_getTransactionReceipt":
		var hash string
		_ = json.Unmarshal(params[0], &hash)
		if rcpt, ok := m.receiptByTxHash[strings.ToLower(hash)]; ok {
			return rcpt, nil
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

func TestForwarderV3_IncidentalNativeSweepRecordedOnERC20Receipt(t *testing.T) {
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV3 := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHashV3 := crypto.Keccak256Hash([]byte("kedaya-receiver-v3-ephemeral"))

	const idx uint32 = 301
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hubV3, salt, initHashV3)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hubV3}})
	require.NoError(t, err)
	defer opSigner.Close()

	usdtAmt := new(big.Int).Mul(big.NewInt(50), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	bnbAmt := big.NewInt(50_000_000_000_000_000)     // 0.05 BNB
	bnbDustAmt := big.NewInt(50_100_000_000_000_000) // 0.0501 BNB (0.05 credited + 0.0001 uncredited dust)

	for _, tc := range []struct {
		name               string
		trackNativeOnChain bool
		onChainNative      *big.Int
		trackedNativeStr   string // result of deposit_transactions(credited+pending) - swept
		expectedRecorded   string
		expectedRaw        string
		existingPlanned    bool
	}{
		{"inserts new swept native row when no planned native job exists", true, bnbAmt, "0.05", "0.05", bnbAmt.String(), false},
		{"settles existing unsigned planned native job in place", true, bnbAmt, "0.05", "0.05", bnbAmt.String(), true},
		{"caps recorded native amount to tracked balance when uncredited dust is co-swept", true, bnbDustAmt, "0.05", "0.05", bnbAmt.String(), false},
		{"skips native DB write when only uncredited dust was co-swept (tracked=0)", true, big.NewInt(100_000_000_000_000), "0", "", "", false},
		{"skips native DB write when chain does not track native token", false, bnbAmt, "", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpcMock := &v3MockRPC{
				hubs: map[common.Address]v3HubMockSpec{
					hubV3: {version: 3, treasury: treasury, initHash: initHashV3, impl: implV3},
				},
				operator: opSigner.Address(),
				token:    token,
				tokenBalances: map[string]*big.Int{
					strings.ToLower(child.Hex()): usdtAmt,
				},
				incidentalNative: map[string]*big.Int{
					strings.ToLower(child.Hex()): tc.onChainNative,
				},
				operatorNative: new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
				nonce:          7,
			}
			srv := rpcMock.server(t)
			pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()

			tokens := map[string]TokenSpec{
				tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
			}
			if tc.trackNativeOnChain {
				tokens[tokenSpecKey("bsc", NativeToken)] = TokenSpec{Contract: NativeToken, Decimals: 18, Native: true}
			}

			rt := &ForwarderRuntime{
				Enabled:      true,
				Signer:       opSigner,
				Treasury:     treasury,
				Hubs:         map[string]common.Address{"bsc": hubV3},
				InitCodeHash: initHashV3,
				Lookup: func(_ context.Context, gotIdx uint32, gotAddr string) (string, *ForwarderMeta, error) {
					if gotIdx == idx && strings.EqualFold(gotAddr, child.Hex()) {
						return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{
							Salt: salt, Hub: hubV3, InitCodeHash: initHashV3,
						}, nil
					}
					return forwarder.AddressKindHDEOA, nil, nil
				},
			}

			exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
				Confirmations:    map[string]uint64{"bsc": 3},
				MinPerAddress:    map[string]float64{"bsc": 1.0},
				GasTopUp:         map[string]float64{"bsc": 0.01},
				ForwarderEnabled: true,
			}, tokens, nil, 0)
			exec.SetForwarder(rt)
			exec.store = db

			mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
			mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
			mock.ExpectQuery(`SELECT MAX\(updated_at\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}))
			mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
			mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1)) // sweep_pending

			if tc.trackNativeOnChain {
				mock.ExpectQuery(`SELECT\s+GREATEST\(\s*LEAST\(`).
					WithArgs("bsc", child.Hex(), NativeToken, int64(0x1f0), ",", sqlmock.AnyArg(), int64(901)).
					WillReturnRows(sqlmock.NewRows([]string{"tracked", "existing", "total_unswept"}).
						AddRow(tc.trackedNativeStr, "0", tc.trackedNativeStr))
				if tc.expectedRaw != "" {
					if tc.existingPlanned {
						mock.ExpectExec(`UPDATE sweep_records\s+SET to_address = \$1`).
							WithArgs(
								treasury.Hex(), tc.expectedRecorded, tc.expectedRaw, 18, "3",
								opSigner.Address().Hex(), "7", sqlmock.AnyArg(), sqlmock.AnyArg(),
								"bsc", child.Hex(), NativeToken,
							).
							WillReturnResult(sqlmock.NewResult(0, 1))
					} else {
						mock.ExpectExec(`UPDATE sweep_records\s+SET to_address = \$1`).
							WillReturnResult(sqlmock.NewResult(0, 0))
						mock.ExpectExec(`INSERT INTO sweep_records\s+\(chain, from_address, to_address, token`).
							WithArgs(
								"bsc", child.Hex(), treasury.Hex(), NativeToken,
								tc.expectedRecorded, tc.expectedRaw, 18, int64(idx),
								"3", opSigner.Address().Hex(), "7", sqlmock.AnyArg(), sqlmock.AnyArg(),
							).
							WillReturnResult(sqlmock.NewResult(902, 1))
					}
				}
			}

			mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1)) // swept (ERC-20)

			out, sweepErr := exec.sweepOne(t.Context(), PlanEntry{
				Chain: "bsc", Address: child.Hex(), DerivationIndex: idx,
				Token: strings.ToLower(token.Hex()), RawAmount: usdtAmt, AmountDecimal: 50, Decimals: 18,
			}, false)
			require.NoError(t, sweepErr)
			require.Equal(t, "swept", out.Status)
			require.NotEmpty(t, out.SweepTxHash)
			require.NoError(t, mock.ExpectationsWereMet())

			// Verify AuditSweptRecent independently validates the (even capped!) incidental native row against the same tx hash.
			if tc.trackNativeOnChain && tc.expectedRaw != "" {
				mock.ExpectQuery(`SELECT id, chain, from_address, to_address, token, raw_amount`).
					WillReturnRows(sqlmock.NewRows([]string{
						"id", "chain", "from_address", "to_address", "token", "raw_amount", "token_decimals", "sweep_tx_hash",
					}).AddRow(int64(902), "bsc", child.Hex(), treasury.Hex(), NativeToken, tc.expectedRaw, 18, out.SweepTxHash))
				rt.Lookup = func(_ context.Context, _ uint32, gotAddr string) (string, *ForwarderMeta, error) {
					if strings.EqualFold(gotAddr, child.Hex()) {
						return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{
							Salt: salt, Hub: hubV3, InitCodeHash: initHashV3,
						}, nil
					}
					return forwarder.AddressKindHDEOA, nil, nil
				}
				audited, rolledBack, auditErr := exec.AuditSweptRecent(t.Context())
				require.NoError(t, auditErr)
				require.Equal(t, 1, audited)
				require.Equal(t, 0, rolledBack, "incidental V3 native sweep row (including dust-capped amount) must pass AuditSweptRecent cleanly")
				require.NoError(t, mock.ExpectationsWereMet())
			}
		})
	}
}

func TestForwarderV3_StalePlannedCASAndTxWideRollbackCascade(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	exec := NewExecutor(db, nil, lockedWalletPanicStub{}, Config{}, nil, nil, 0)
	exec.store = db
	exec.incidentalNativeSettledMu = &sync.Mutex{}
	exec.incidentalNativeSettled = make(map[string]bool)

	// 1. Run-scoped settled tracker marks & recalls (chain, address) case-insensitively.
	require.False(t, exec.wasIncidentalNativeSettled("bsc", "0xAbCd"))
	exec.markIncidentalNativeSettled("bsc", "0xABCD")
	require.True(t, exec.wasIncidentalNativeSettled("bsc", "0xabcd"))

	// 2. jobError(errStaleSweepPlan) MUST guard against overwriting an already-swept row (RowsAffected=0 -> error, never claims failed).
	staleJob := &sweepJob{
		ID: 802, Version: 1, Status: "planned",
		PlanEntry: PlanEntry{Chain: "bsc", Address: "0xabcd", Token: NativeToken},
	}
	mock.ExpectExec(`UPDATE sweep_records SET status='failed', error=\$2, revision=revision\+1, updated_at=NOW\(\)\s+WHERE id=\$1 AND job_version=1 AND status NOT IN \('swept','failed'\) AND sweep_raw_tx=''`).
		WithArgs(int64(802), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	out, jobErr := exec.jobError(t.Context(), staleJob, fmt.Errorf("%w: live native balance is zero", errStaleSweepPlan))
	require.Error(t, jobErr)
	require.Equal(t, "pending", out.Status, "must not falsely claim failed when CAS prevented overwriting an already-swept row")

	// 3. markSweptRolledBack cascades to sibling incidental native rows on tx-wide rollback (affected == 2 -> returns true!).
	mock.ExpectExec(`(?s)UPDATE sweep_records\s+SET status = 'failed', error = \$2.*EXISTS \(\s*SELECT 1 FROM sweep_records src`).
		WithArgs(int64(901), sweptRollbackPrefix+"sweep block is no longer canonical").
		WillReturnResult(sqlmock.NewResult(0, 2))
	changed, rbErr := exec.markSweptRolledBack(t.Context(), 901, "sweep block is no longer canonical")
	require.NoError(t, rbErr)
	require.True(t, changed, "tx-wide rollback affecting primary ERC-20 + sibling incidental native (2 rows) must report changed=true")

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderV3_RecoverMinedSweepsRecordsIncidentalNative(t *testing.T) {
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV3 := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHashV3 := crypto.Keccak256Hash([]byte("kedaya-receiver-v3-recovery"))
	const idx uint32 = 404
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hubV3, salt, initHashV3)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hubV3}})
	require.NoError(t, err)
	defer opSigner.Close()

	usdtAmt := new(big.Int).Mul(big.NewInt(25), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	bnbAmt := big.NewInt(40_000_000_000_000_000) // 0.04 BNB
	txHash := "0x" + strings.Repeat("55", 32)
	blockHash := "0x" + strings.Repeat("ab", 32)

	rpcMock := &v3MockRPC{
		hubs: map[common.Address]v3HubMockSpec{
			hubV3: {version: 3, treasury: treasury, initHash: initHashV3, impl: implV3},
		},
		operator:       opSigner.Address(),
		token:          token,
		operatorNative: new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		receiptByTxHash: map[string]map[string]any{
			strings.ToLower(txHash): {
				"transactionHash": txHash,
				"status":          "0x1",
				"blockNumber":     "0x1f0",
				"blockHash":       blockHash,
				"logs": []map[string]any{
					{
						"address": token.Hex(),
						"topics":  []string{forwarder.TopicERC20Transfer.Hex(), padWordAddr(child), padWordAddr(treasury)},
						"data":    padWordUint(usdtAmt),
					},
					{
						"address": hubV3.Hex(),
						"topics":  []string{forwarder.TopicDepositSweptNative.Hex(), salt.Hex(), padWordAddr(child), padWordAddr(treasury)},
						"data":    padWordUint(bnbAmt),
					},
				},
			},
		},
	}
	srv := rpcMock.server(t)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 3},
		ForwarderEnabled: true,
	}, map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
		tokenSpecKey("bsc", NativeToken):                  {Contract: NativeToken, Decimals: 18, Native: true},
	}, nil, 0)
	exec.SetForwarder(&ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hubV3},
		InitCodeHash: initHashV3,
		Lookup: func(_ context.Context, gotIdx uint32, gotAddr string) (string, *ForwarderMeta, error) {
			if gotIdx == idx && strings.EqualFold(gotAddr, child.Hex()) {
				return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hubV3, InitCodeHash: initHashV3}, nil
			}
			return forwarder.AddressKindHDEOA, nil, nil
		},
	})
	exec.store = db

	mock.ExpectQuery(`SELECT id FROM sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(777)))
	mock.ExpectQuery(`SELECT id, chain, from_address`).WithArgs(int64(777)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "chain", "from_address", "to_address", "token", "raw_amount",
			"token_decimals", "derivation_index", "status", "error", "job_version", "revision",
			"confirmations_required", "gas_payer", "gas_amount", "gas_nonce", "gas_raw_tx",
			"gas_tx_hash", "gas_confirmed", "sweep_nonce", "sweep_raw_tx", "sweep_tx_hash",
		}).AddRow(777, "bsc", child.Hex(), treasury.Hex(), strings.ToLower(token.Hex()), usdtAmt.String(),
			18, int64(idx), "sweep_pending", "", 1, 1, "3", opSigner.Address().Hex(), "", "", "", "", false, "9", "0xrawtx", txHash))
	mock.ExpectQuery(`SELECT\s+GREATEST\(\s*LEAST\(`).
		WithArgs("bsc", child.Hex(), NativeToken, int64(0x1f0), ",", txHash, int64(777)).
		WillReturnRows(sqlmock.NewRows([]string{"tracked", "existing", "total_unswept"}).AddRow("0.04", "0", "0.04"))
	mock.ExpectExec(`UPDATE sweep_records\s+SET to_address = \$1`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO sweep_records\s+\(chain, from_address, to_address, token`).
		WithArgs("bsc", child.Hex(), treasury.Hex(), NativeToken, "0.04", bnbAmt.String(), 18, int64(idx), "3", opSigner.Address().Hex(), "9", "0xrawtx", txHash).
		WillReturnResult(sqlmock.NewResult(778, 1))
	mock.ExpectExec(`UPDATE sweep_records\s+SET status = 'swept'`).
		WithArgs(int64(777), txHash, "25", usdtAmt.String()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	recovered, recErr := exec.recoverMinedSweeps(t.Context())
	require.NoError(t, recErr)
	require.Equal(t, 1, recovered)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderV3_DailyCapHydrationDeduplicatesSharedTxHash(t *testing.T) {
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hubV3}})
	require.NoError(t, err)
	defer opSigner.Close()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	rt := &ForwarderRuntime{
		Enabled:            true,
		Signer:             opSigner,
		Hubs:               map[string]common.Address{"bsc": hubV3},
		MaxDailyTxPerChain: 2,
		Now:                func() time.Time { return now },
	}
	exec := NewExecutor(db, nil, lockedWalletPanicStub{}, Config{
		GasTopUp: map[string]float64{"bsc": 0.01},
	}, nil, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).
		WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	// Must GROUP BY sweep_tx_hash so one V3 ERC20+native tx counts as 1, not 2!
	mock.ExpectQuery(`SELECT MAX\(updated_at\)\s+FROM sweep_records[\s\S]*GROUP BY CASE WHEN sweep_tx_hash <> '' THEN lower\(sweep_tx_hash\) ELSE id::text END`).
		WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(now.Add(-10 * time.Minute)))

	unlock := rt.lockChain("bsc")
	err = exec.hydrateForwarderInFlightLocked(t.Context(), "bsc", opSigner.Address(), 0)
	unlock()
	require.NoError(t, err)
	require.False(t, rt.dailyCapReached("bsc"), "1 deduplicated tx out of cap 2 must not trigger daily cap")
	rt.recordDailyBroadcast("bsc")
	require.True(t, rt.dailyCapReached("bsc"), "2nd tx reaches cap of 2")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderV3_ThreeGenerationCoexistence(t *testing.T) {
	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hubV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV2 := common.HexToAddress("0x2020202020202020202020202020202020202020")
	implV3 := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")

	initV1 := crypto.Keccak256Hash([]byte("kedaya-receiver-v1"))
	initV2 := crypto.Keccak256Hash([]byte("kedaya-receiver-v2"))
	initV3 := crypto.Keccak256Hash([]byte("kedaya-receiver-v3"))

	salt1, salt2, salt3 := forwarder.SaltFromIndex(11), forwarder.SaltFromIndex(22), forwarder.SaltFromIndex(33)
	child1 := forwarder.PredictDepositAddress(hubV1, salt1, initV1)
	child2 := forwarder.PredictDepositAddress(hubV2, salt2, initV2)
	child3 := forwarder.PredictDepositAddress(hubV3, salt3, initV3)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{
		56: {hubV3, hubV1, hubV2},
	})
	require.NoError(t, err)
	defer opSigner.Close()

	amt10 := new(big.Int).Mul(big.NewInt(10), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	rpcMock := &v3MockRPC{
		hubs: map[common.Address]v3HubMockSpec{
			hubV1: {version: 1, treasury: treasury, initHash: initV1, isV1Revert: true},
			hubV2: {version: 2, treasury: treasury, initHash: initV2, impl: implV2},
			hubV3: {version: 3, treasury: treasury, initHash: initV3, impl: implV3},
		},
		operator: opSigner.Address(),
		token:    token,
		tokenBalances: map[string]*big.Int{
			strings.ToLower(child1.Hex()): amt10,
			strings.ToLower(child2.Hex()): amt10,
			strings.ToLower(child3.Hex()): amt10,
		},
		operatorNative: new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		nonce:          100,
	}
	srv := rpcMock.server(t)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasury,
		Hubs:         map[string]common.Address{"bsc": hubV3},
		InitCodeHash: initV3,
		RetiredHubs: []ForwarderHubSpec{
			{Treasury: treasury, Hubs: map[string]common.Address{"bsc": hubV1}, InitCodeHash: initV1},
			{Treasury: treasury, Hubs: map[string]common.Address{"bsc": hubV2}, InitCodeHash: initV2},
		},
		Lookup: func(_ context.Context, gotIdx uint32, gotAddr string) (string, *ForwarderMeta, error) {
			switch {
			case gotIdx == 11 && strings.EqualFold(gotAddr, child1.Hex()):
				return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt1, Hub: hubV1, InitCodeHash: initV1}, nil
			case gotIdx == 22 && strings.EqualFold(gotAddr, child2.Hex()):
				return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt2, Hub: hubV2, InitCodeHash: initV2}, nil
			case gotIdx == 33 && strings.EqualFold(gotAddr, child3.Hex()):
				return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt3, Hub: hubV3, InitCodeHash: initV3}, nil
			default:
				return forwarder.AddressKindHDEOA, nil, nil
			}
		},
	}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 3},
		MinPerAddress:    map[string]float64{"bsc": 1.0},
		GasTopUp:         map[string]float64{"bsc": 0.01},
		ForwarderEnabled: true,
	}, map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
	}, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	for i, tc := range []struct {
		id    int64
		idx   uint32
		child common.Address
		hub   common.Address
	}{
		{1001, 11, child1, hubV1},
		{1002, 22, child2, hubV2},
		{1003, 33, child3, hubV3},
	} {
		mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(tc.id))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		if i == 0 {
			mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
			mock.ExpectQuery(`SELECT MAX\(updated_at\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}))
			mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
		} else {
			mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(int64(100 + i - 1)))
		}
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

		res, sweepErr := exec.sweepOne(t.Context(), PlanEntry{
			Chain: "bsc", Address: tc.child.Hex(), DerivationIndex: tc.idx,
			Token: strings.ToLower(token.Hex()), RawAmount: amt10, AmountDecimal: 10, Decimals: 18,
		}, false)
		require.NoError(t, sweepErr)
		require.Equal(t, "swept", res.Status)
		require.Equal(t, tc.hub, *rpcMock.sentTxs[i].To())
	}

	require.Len(t, rpcMock.sentTxs, 3)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderV3_BoundaryExcludesSameBlockLaterTxAndPreservesPlannedPostSweep(t *testing.T) {
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV3 := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHashV3 := crypto.Keccak256Hash([]byte("kedaya-receiver-v3-boundary"))
	const idx uint32 = 505
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hubV3, salt, initHashV3)

	usdtAmt := new(big.Int).Mul(big.NewInt(20), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	bnbEventAmt := big.NewInt(100_000_000_000_000_000)  // 0.10 BNB (0.05 credited + 0.05 ignored dust)
	bnbBoundedAmt := big.NewInt(50_000_000_000_000_000) // 0.05 BNB strictly at/before sweep tx
	priorTx := "0x" + strings.Repeat("11", 32)
	sweepTx := "0x" + strings.Repeat("22", 32)
	laterSameBlockTx := "0x" + strings.Repeat("33", 32)
	blockHash := "0x" + strings.Repeat("ab", 32)

	rpcMock := &v3MockRPC{
		hubs: map[common.Address]v3HubMockSpec{
			hubV3: {version: 3, treasury: treasury, initHash: initHashV3, impl: implV3},
		},
		token: token,
		blockTxsByNumber: map[string][]string{
			"0x1f0": {strings.ToUpper(priorTx), sweepTx, laterSameBlockTx},
		},
		receiptByTxHash: map[string]map[string]any{
			strings.ToLower(sweepTx): {
				"transactionHash": sweepTx,
				"status":          "0x1",
				"blockNumber":     "0x1f0",
				"blockHash":       blockHash,
				"logs": []map[string]any{
					{
						"address": token.Hex(),
						"topics":  []string{forwarder.TopicERC20Transfer.Hex(), padWordAddr(child), padWordAddr(treasury)},
						"data":    padWordUint(usdtAmt),
					},
					{
						"address": hubV3.Hex(),
						"topics":  []string{forwarder.TopicDepositSweptNative.Hex(), salt.Hex(), padWordAddr(child), padWordAddr(treasury)},
						"data":    padWordUint(bnbEventAmt),
					},
				},
			},
		},
	}
	srv := rpcMock.server(t)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 3},
		ForwarderEnabled: true,
	}, map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
		tokenSpecKey("bsc", NativeToken):                  {Contract: NativeToken, Decimals: 18, Native: true},
	}, nil, 0)
	exec.store = db

	erc20Job := &sweepJob{
		ID: 950, Version: 1, Status: "sweep_pending",
		PlanEntry: PlanEntry{
			Chain: "bsc", Address: child.Hex(), DerivationIndex: idx,
			Token: strings.ToLower(token.Hex()), RawAmount: usdtAmt, Decimals: 18,
		},
		Destination: treasury.Hex(), Confirmations: 3,
		GasPayer:   "0x4444444444444444444444444444444444444444",
		SweepNonce: "12", SweepRaw: "0xraw", SweepHash: sweepTx,
	}
	meta := &ForwarderMeta{Salt: salt, Hub: hubV3, InitCodeHash: initHashV3}

	_, incAmt, boundary, okLogs, _, verifyErr := exec.verifyForwarderReceiptLogsWithIncidental(t.Context(), pool, erc20Job, meta)
	require.NoError(t, verifyErr)
	require.True(t, okLogs)
	require.Equal(t, bnbEventAmt.String(), incAmt.String())
	require.Equal(t, uint64(0x1f0), boundary.BlockNumber)
	require.Equal(t, []string{strings.ToLower(priorTx)}, boundary.PriorTxHashes,
		"only transactions strictly preceding sweepTx in the same block may enter priorTxHashes")

	// Bounded cap returns 0.05 (excluding laterSameBlockTx's 0.05), while totalUnswept is 0.10.
	// Because totalUnswept > recordAmt, the recorder MUST NOT consume an active planned job
	// and MUST insert only the bounded 0.05 BNB swept row so laterSameBlockTx remains unswept.
	mock.ExpectQuery(`SELECT\s+GREATEST\(\s*LEAST\(`).
		WithArgs("bsc", child.Hex(), NativeToken, int64(0x1f0), ","+strings.ToLower(priorTx)+",", sweepTx, int64(950)).
		WillReturnRows(sqlmock.NewRows([]string{"tracked", "existing", "total_unswept"}).AddRow("0.05", "0", "0.10"))
	mock.ExpectExec(`INSERT INTO sweep_records\s+\(chain, from_address, to_address, token`).
		WithArgs("bsc", child.Hex(), treasury.Hex(), NativeToken, "0.05", bnbBoundedAmt.String(), 18, int64(idx), "3", erc20Job.GasPayer, "12", "0xraw", sweepTx).
		WillReturnResult(sqlmock.NewResult(951, 1))

	recorded, recErr := exec.recordIncidentalForwarderNativeSweep(t.Context(), erc20Job, incAmt, boundary)
	require.NoError(t, recErr)
	require.True(t, recorded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderV3_LateScannedNativeReconcilesFromZeroAndPartial(t *testing.T) {
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV3 := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHashV3 := crypto.Keccak256Hash([]byte("kedaya-receiver-v3-late-scan"))
	const idx uint32 = 606
	salt := forwarder.SaltFromIndex(uint64(idx))
	child := forwarder.PredictDepositAddress(hubV3, salt, initHashV3)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hubV3}})
	require.NoError(t, err)
	defer opSigner.Close()

	usdtAmt := new(big.Int).Mul(big.NewInt(30), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	bnbFull := big.NewInt(50_000_000_000_000_000) // 0.05 BNB
	sweepTx := "0x" + strings.Repeat("77", 32)
	blockHash := "0x" + strings.Repeat("ab", 32)

	newTestSetup := func(t *testing.T) (*Executor, sqlmock.Sqlmock, *rpc.Pool) {
		t.Helper()
		rpcMock := &v3MockRPC{
			hubs: map[common.Address]v3HubMockSpec{
				hubV3: {version: 3, treasury: treasury, initHash: initHashV3, impl: implV3},
			},
			operator:       opSigner.Address(),
			token:          token,
			operatorNative: new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
			receiptByTxHash: map[string]map[string]any{
				strings.ToLower(sweepTx): {
					"transactionHash": sweepTx,
					"status":          "0x1",
					"blockNumber":     "0x1f0",
					"blockHash":       blockHash,
					"logs": []map[string]any{
						{
							"address": token.Hex(),
							"topics":  []string{forwarder.TopicERC20Transfer.Hex(), padWordAddr(child), padWordAddr(treasury)},
							"data":    padWordUint(usdtAmt),
						},
						{
							"address": hubV3.Hex(),
							"topics":  []string{forwarder.TopicDepositSweptNative.Hex(), salt.Hex(), padWordAddr(child), padWordAddr(treasury)},
							"data":    padWordUint(bnbFull),
						},
					},
				},
			},
		}
		srv := rpcMock.server(t)
		pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
			Confirmations:    map[string]uint64{"bsc": 3},
			ForwarderEnabled: true,
		}, map[string]TokenSpec{
			tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
			tokenSpecKey("bsc", NativeToken):                  {Contract: NativeToken, Decimals: 18, Native: true},
		}, nil, 0)
		exec.SetForwarder(&ForwarderRuntime{
			Enabled:      true,
			Signer:       opSigner,
			Treasury:     treasury,
			Hubs:         map[string]common.Address{"bsc": hubV3},
			InitCodeHash: initHashV3,
			Lookup: func(_ context.Context, gotIdx uint32, gotAddr string) (string, *ForwarderMeta, error) {
				if gotIdx == idx && strings.EqualFold(gotAddr, child.Hex()) {
					return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: salt, Hub: hubV3, InitCodeHash: initHashV3}, nil
				}
				return forwarder.AddressKindHDEOA, nil, nil
			},
		})
		exec.store = db
		return exec, mock, pool
	}

	t.Run("zero scanned at ERC-20 settle -> late planned native job reconciles to swept in place", func(t *testing.T) {
		exec, mock, pool := newTestSetup(t)
		mock.ExpectQuery(`SELECT id, chain, from_address.*FROM sweep_records\s+WHERE chain = \$1\s+AND lower\(from_address\) = lower\(\$2\)\s+AND lower\(token\) <> \$3`).
			WithArgs("bsc", child.Hex(), NativeToken).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "chain", "from_address", "to_address", "token", "raw_amount",
				"token_decimals", "derivation_index", "status", "error", "job_version", "revision",
				"confirmations_required", "gas_payer", "gas_amount", "gas_nonce", "gas_raw_tx",
				"gas_tx_hash", "gas_confirmed", "sweep_nonce", "sweep_raw_tx", "sweep_tx_hash",
			}).AddRow(960, "bsc", child.Hex(), treasury.Hex(), strings.ToLower(token.Hex()), usdtAmt.String(),
				18, int64(idx), "swept", "", 1, 2, "3", opSigner.Address().Hex(), "", "", "", "", false, "15", "0xrawerc20", sweepTx))
		mock.ExpectQuery(`SELECT\s+GREATEST\(\s*LEAST\(`).
			WithArgs("bsc", child.Hex(), NativeToken, int64(0x1f0), ",", sweepTx, int64(960)).
			WillReturnRows(sqlmock.NewRows([]string{"tracked", "existing", "total_unswept"}).AddRow("0.05", "0", "0.05"))
		mock.ExpectExec(`UPDATE sweep_records\s+SET to_address = \$1`).
			WithArgs(treasury.Hex(), "0.05", bnbFull.String(), 18, "3", opSigner.Address().Hex(), "15", "0xrawerc20", sweepTx, "bsc", child.Hex(), NativeToken).
			WillReturnResult(sqlmock.NewResult(0, 1))

		plannedNative := &sweepJob{
			ID: 961, Version: 1, Status: "planned",
			PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: idx, Token: NativeToken, RawAmount: bnbFull, Decimals: 18},
		}
		reconciled, recErr := exec.reconcileLateIncidentalNativeSweeps(t.Context(), pool, plannedNative)
		require.NoError(t, recErr)
		require.True(t, reconciled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("partial 0.02 scanned earlier -> remaining 0.03 scanned later upgrades existing swept row to 0.05", func(t *testing.T) {
		exec, mock, pool := newTestSetup(t)
		mock.ExpectQuery(`SELECT id, chain, from_address.*FROM sweep_records\s+WHERE chain = \$1\s+AND lower\(from_address\) = lower\(\$2\)\s+AND lower\(token\) <> \$3`).
			WithArgs("bsc", child.Hex(), NativeToken).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "chain", "from_address", "to_address", "token", "raw_amount",
				"token_decimals", "derivation_index", "status", "error", "job_version", "revision",
				"confirmations_required", "gas_payer", "gas_amount", "gas_nonce", "gas_raw_tx",
				"gas_tx_hash", "gas_confirmed", "sweep_nonce", "sweep_raw_tx", "sweep_tx_hash",
			}).AddRow(970, "bsc", child.Hex(), treasury.Hex(), strings.ToLower(token.Hex()), usdtAmt.String(),
				18, int64(idx), "swept", "", 1, 2, "3", opSigner.Address().Hex(), "", "", "", "", false, "16", "0xrawerc20", sweepTx))
		// Bounded tracked total is now 0.05, existing partial swept row for sweepTx has 0.02.
		mock.ExpectQuery(`SELECT\s+GREATEST\(\s*LEAST\(`).
			WithArgs("bsc", child.Hex(), NativeToken, int64(0x1f0), ",", sweepTx, int64(970)).
			WillReturnRows(sqlmock.NewRows([]string{"tracked", "existing", "total_unswept"}).AddRow("0.05", "0.02", "0.05"))
		mock.ExpectExec(`UPDATE sweep_records\s+SET amount = \$1,\s+raw_amount = \$2,\s+revision = revision \+ 1`).
			WithArgs("0.05", bnbFull.String(), "bsc", child.Hex(), NativeToken, sweepTx).
			WillReturnResult(sqlmock.NewResult(0, 1))

		plannedNative := &sweepJob{
			ID: 971, Version: 1, Status: "planned",
			PlanEntry: PlanEntry{Chain: "bsc", Address: child.Hex(), DerivationIndex: idx, Token: NativeToken, RawAmount: big.NewInt(30_000_000_000_000_000), Decimals: 18},
		}
		reconciled, recErr := exec.reconcileLateIncidentalNativeSweeps(t.Context(), pool, plannedNative)
		require.NoError(t, recErr)
		require.True(t, reconciled)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
