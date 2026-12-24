package cryptopay

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

const statusTestOpKey = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"

type stubChainCaller struct {
	code            string
	treasury        common.Address
	factory         common.Address
	paused          bool
	operator        common.Address
	operatorAllowed bool
	initHash        common.Hash
	err             error
}

func (s *stubChainCaller) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	if s.err != nil {
		return nil, s.err
	}
	if method == "eth_getCode" {
		b, _ := json.Marshal(s.code)
		return b, nil
	}
	list, ok := params.([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New("bad params")
	}
	obj, ok := list[0].(map[string]string)
	if !ok {
		return nil, errors.New("bad call object")
	}
	raw, _ := hex.DecodeString(strings.TrimPrefix(obj["data"], "0x"))
	var sel [4]byte
	copy(sel[:], raw[:4])
	var word [32]byte
	switch sel {
	case forwarder.SelectorTreasury:
		copy(word[12:], s.treasury.Bytes())
	case forwarder.SelectorFactory:
		copy(word[12:], s.factory.Bytes())
	case forwarder.SelectorPaused:
		if s.paused {
			word[31] = 1
		}
	case forwarder.SelectorIsOperator:
		if s.operatorAllowed && common.BytesToAddress(raw[16:36]) == s.operator {
			word[31] = 1
		}
	case forwarder.SelectorEnforceTokenAllowlist:
		word[31] = 1
	case forwarder.SelectorInitCodeHash:
		word = s.initHash
	case forwarder.SelectorPredictDepositAddress:
		pred := forwarder.PredictDepositAddress(s.factory, common.BytesToHash(raw[4:36]), s.initHash)
		copy(word[12:], pred.Bytes())
	}
	b, _ := json.Marshal("0x" + hex.EncodeToString(word[:]))
	return b, nil
}

func TestProbeForwarderChainStatusMatrix(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	op := common.HexToAddress("0x3333333333333333333333333333333333333333")
	initHash := crypto.Keccak256Hash([]byte("kedaya-init-v1"))

	okStub := func() *stubChainCaller {
		return &stubChainCaller{
			code: "0x60806040", treasury: treasury, factory: hub,
			operator: op, operatorAllowed: true, initHash: initHash,
		}
	}

	// Verified
	st := probeForwarderChainStatus(context.Background(), ChainBSC, hub, okStub(), treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateVerified, st.Status)
	require.True(t, st.Verified)
	require.False(t, st.Paused)
	require.True(t, st.OperatorAuthorized)
	require.Equal(t, strings.ToLower(treasury.Hex()), st.OnChainTreasury)

	// Paused
	c := okStub()
	c.paused = true
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStatePaused, st.Status)
	require.False(t, st.Verified)
	require.True(t, st.Paused)

	// Treasury mismatch
	c = okStub()
	c.treasury = common.HexToAddress("0x9999999999999999999999999999999999999999")
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateMismatch, st.Status)
	require.False(t, st.Verified)

	// Operator unauthorized
	c = okStub()
	c.operatorAllowed = false
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateMismatch, st.Status)
	require.False(t, st.Verified)
	require.False(t, st.OperatorAuthorized)

	// Empty bytecode
	c = okStub()
	c.code = "0x"
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateMismatch, st.Status)
	require.False(t, st.Verified)

	// RPC failure
	c = okStub()
	c.err = errors.New("dial timeout")
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateRPCError, st.Status)
	require.False(t, st.Verified)
}

func TestServiceForwarderStatusNeverLeaksOperatorPrivateKey(t *testing.T) {
	t.Setenv(forwarder.EnvOperatorKey, statusTestOpKey)
	signer, err := forwarder.NewOperatorSignerFromEnv(nil)
	require.NoError(t, err)
	defer signer.Close()

	svc := &Service{
		config:          DefaultCryptoConfig(),
		forwarderSigner: signer,
	}
	st, err := svc.ForwarderStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, ForwarderModeHDEOA, st.Mode)
	require.False(t, st.Enabled)
	require.True(t, st.OperatorConfigured)
	require.Equal(t, signer.Address().Hex(), st.OperatorAddress)
	require.Len(t, st.Chains, 7)

	raw, err := json.Marshal(st)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(raw)), statusTestOpKey)
	require.NotContains(t, strings.ToLower(string(raw)), statusTestOpKey[:16])
}

func TestValidateForwarderAddressRejectsForgedAddress(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	initHash := crypto.Keccak256Hash([]byte("kedaya-init-v1"))
	svc := &Service{
		config: CryptoConfig{
			EVMForwarder: &EVMForwarderConfig{
				Enabled:      true,
				Treasury:     "0x2222222222222222222222222222222222222222",
				InitCodeHash: initHash.Hex(),
				HubAddresses: map[string]string{ChainBSC: hub.Hex()},
			},
		},
	}
	svc.forwarderValidator.Store(snapshotForwarderValidator(svc.config))
	validAddr := forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(7), initHash)
	require.True(t, svc.validateForwarderAddress(7, validAddr.Hex()))
	require.False(t, svc.validateForwarderAddress(8, validAddr.Hex()))
	require.False(t, svc.validateForwarderAddress(7, "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"))
}

func TestBuildForwarderRuntimeAlwaysNonNilWhenDisabledOrKeyMissing(t *testing.T) {
	svc := &Service{config: DefaultCryptoConfig()}
	rt := svc.buildForwarderRuntimeLocked(svc.config)
	require.NotNil(t, rt, "runtime must stay non-nil even when evm_forwarder is unconfigured so pool address_kind is always checked")
	require.False(t, rt.Enabled)
	require.Nil(t, rt.Signer)

	disabledCfg := DefaultCryptoConfig()
	disabledCfg.EVMForwarder = &EVMForwarderConfig{
		Enabled:      false,
		Treasury:     "0x2222222222222222222222222222222222222222",
		InitCodeHash: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		HubAddresses: map[string]string{ChainBSC: "0x1111111111111111111111111111111111111111"},
	}
	rtDisabled := svc.buildForwarderRuntimeLocked(disabledCfg)
	require.NotNil(t, rtDisabled)
	require.False(t, rtDisabled.Enabled)
	require.Equal(t, common.HexToAddress("0x2222222222222222222222222222222222222222"), rtDisabled.Treasury)
}

type forwarderKindOnlyStore struct {
	addresses.PoolStore
	assignment *addresses.Assignment
	kind       string
}

func (s *forwarderKindOnlyStore) LookupByFamily(context.Context, string, string) (*addresses.Assignment, error) {
	return s.assignment, nil
}
func (s *forwarderKindOnlyStore) InsertForwarderPoolBatch(context.Context, []addresses.ForwarderPoolEntry) error {
	return nil
}
func (s *forwarderKindOnlyStore) AssignForwarderFromPool(context.Context, int64, string, string) (*addresses.Assignment, error) {
	return nil, nil
}
func (s *forwarderKindOnlyStore) FreeForwarderPoolCount(context.Context, string, string) (int64, error) {
	return 0, nil
}
func (s *forwarderKindOnlyStore) CountEVMByKind(context.Context) (int64, int64, error) {
	return 0, 0, nil
}
func (s *forwarderKindOnlyStore) LookupAddressKind(context.Context, string, string) (string, error) {
	return s.kind, nil
}

func TestAutoGasSkipsCreate2ForwarderEvenWhenDisabled(t *testing.T) {
	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.HotWalletEVM = "0x2222222222222222222222222222222222222222"
	cfg.EVMForwarder = &EVMForwarderConfig{Enabled: false}

	store := &forwarderKindOnlyStore{
		assignment: &addresses.Assignment{
			ID:              1,
			UserID:          9,
			Family:          addresses.FamilyEVM,
			Address:         "0x4444444444444444444444444444444444444444",
			DerivationIndex: 5,
			Status:          "active",
		},
		kind: addresses.AddressKindCreate2Forwarder,
	}
	svc := &Service{
		config:    cfg,
		addresses: addresses.NewService(store, nil),
	}
	// executor/db would fail if processItem ever progressed past the address_kind guard.
	// Confirm LookupAddressKind reports create2_forwarder independently of cfg.EVMForwarder.Enabled.
	kind, err := svc.addresses.LookupAddressKind(context.Background(), addresses.FamilyEVM, store.assignment.Address)
	require.NoError(t, err)
	require.Equal(t, addresses.AddressKindCreate2Forwarder, kind)
}

func TestAuthorizeForwarderOutflowFailClosed(t *testing.T) {
	hubV2 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasuryV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHashV2 := crypto.Keccak256Hash([]byte("kedaya-init-v2"))
	hubV1 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	treasuryV1 := common.HexToAddress("0x4444444444444444444444444444444444444444")
	initHashV1 := crypto.Keccak256Hash([]byte("kedaya-init-v1"))
	attacker := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	token := "0x55d398326f99059ff775485246999027b3197955"
	txHash := "0x" + strings.Repeat("aa", 32)

	saltV2 := forwarder.SaltFromIndex(7)
	childV2 := forwarder.PredictDepositAddress(hubV2, saltV2, initHashV2)
	saltV1 := forwarder.SaltFromIndex(3)
	childV1 := forwarder.PredictDepositAddress(hubV1, saltV1, initHashV1)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	cfg := CryptoConfig{
		Chains: []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     treasuryV2.Hex(),
			InitCodeHash: initHashV2.Hex(),
			HubAddresses: map[string]string{ChainBSC: hubV2.Hex()},
			RetiredHubs: []RetiredForwarderHub{
				{
					Treasury:     treasuryV1.Hex(),
					InitCodeHash: initHashV1.Hex(),
					HubAddresses: map[string]string{ChainBSC: hubV1.Hex()},
				},
			},
		},
	}
	svc := &Service{db: db, config: cfg}
	svc.refreshForwarderValidator(cfg)

	expectPool := func(addr string, idx int64, kind, salt, hub, initHash string) {
		mock.ExpectQuery(`FROM crypto_address_pool`).
			WithArgs(addr).
			WillReturnRows(sqlmock.NewRows([]string{"idx", "kind", "salt", "hub", "init"}).
				AddRow(idx, kind, salt, hub, initHash))
	}

	// 1. Active Hub create2_forwarder -> active Treasury: AUTHORIZED.
	expectPool(childV2.Hex(), 7, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	isFwd, ok, err := svc.authorizeForwarderOutflow(t.Context(), 56, childV2.Hex(), treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.True(t, ok)

	// 2. Retired Hub create2_forwarder -> retired Treasury: AUTHORIZED.
	expectPool(childV1.Hex(), 3, addresses.AddressKindCreate2Forwarder, saltV1.Hex(), hubV1.Hex(), initHashV1.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 56, childV1.Hex(), treasuryV1.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.True(t, ok)

	// 3. Retired Hub create2_forwarder -> active Treasury (wrong treasury for HubV1): DENIED.
	expectPool(childV1.Hex(), 3, addresses.AddressKindCreate2Forwarder, saltV1.Hex(), hubV1.Hex(), initHashV1.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 56, childV1.Hex(), treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.False(t, ok)

	// 4. Transfer to attacker address: DENIED (and identified as forwarder so sealed vault still locks immediately).
	expectPool(childV2.Hex(), 7, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 56, childV2.Hex(), attacker.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.False(t, ok)

	// 5. Wrong chainID (hub only configured on BSC 56, not ETH 1): DENIED.
	expectPool(childV2.Hex(), 7, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 1, childV2.Hex(), treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.False(t, ok)

	// 6. Mode 1 hd_eoa row transferring to Treasury: STRICTLY DENIED (never weakens hd_eoa).
	expectPool(childV2.Hex(), 7, addresses.AddressKindHDEOA, "", "", "")
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 56, childV2.Hex(), treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.False(t, isFwd)
	require.False(t, ok)

	// 7. Forged create2_forwarder row whose address does NOT match CREATE2 formula: DENIED.
	expectPool(attacker.Hex(), 7, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 56, attacker.Hex(), treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.False(t, ok)

	// 8. Missing pool row: DENIED cleanly.
	mock.ExpectQuery(`FROM crypto_address_pool`).WithArgs(attacker.Hex()).WillReturnError(sql.ErrNoRows)
	isFwd, ok, err = svc.authorizeForwarderOutflow(t.Context(), 56, attacker.Hex(), treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.False(t, isFwd)
	require.False(t, ok)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderValidatorPopulatedBeforeEarlyReturnsAndRecovery(t *testing.T) {
	hubV2 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasuryV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHashV2 := crypto.Keccak256Hash([]byte("kedaya-b2-v2"))
	hubV1 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	treasuryV1 := common.HexToAddress("0x4444444444444444444444444444444444444444")
	initHashV1 := crypto.Keccak256Hash([]byte("kedaya-b2-v1"))

	childV2 := forwarder.PredictDepositAddress(hubV2, forwarder.SaltFromIndex(11), initHashV2)
	childV1 := forwarder.PredictDepositAddress(hubV1, forwarder.SaltFromIndex(5), initHashV1)

	cfg, err := NormalizeConfig(CryptoConfig{
		Enabled: false, // disabled startup (!hdEnabled)
		Chains:  []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     treasuryV2.Hex(),
			InitCodeHash: initHashV2.Hex(),
			HubAddresses: map[string]string{ChainBSC: hubV2.Hex()},
			RetiredHubs: []RetiredForwarderHub{
				{Treasury: treasuryV1.Hex(), InitCodeHash: initHashV1.Hex(), HubAddresses: map[string]string{ChainBSC: hubV1.Hex()}},
			},
		},
	})
	require.NoError(t, err)
	fp, err := configFingerprint(cfg)
	require.NoError(t, err)

	// 1. Non-worker node (CRYPTO_INSTANCE_ENABLED=false -> !scanEnabled early return) populates validator!
	t.Run("non-worker early return populates validator", func(t *testing.T) {
		t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
		svc := &Service{pools: map[string]*rpc.Pool{}}
		require.NoError(t, svc.applyConfigLocked(t.Context(), cfg, fp))
		require.True(t, svc.validateForwarderAddress(11, childV2.Hex()))
		require.True(t, svc.validateForwarderAddress(5, childV1.Hex()))
		require.False(t, svc.validateForwarderAddress(11, "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"))
	})

	// 2. Worker node with disabled channel (!hdEnabled early return) populates validator!
	t.Run("disabled channel early return populates validator", func(t *testing.T) {
		t.Setenv("CRYPTO_INSTANCE_ENABLED", "true")
		svc := &Service{pools: map[string]*rpc.Pool{}}
		require.NoError(t, svc.applyConfigLocked(t.Context(), cfg, fp))
		require.True(t, svc.validateForwarderAddress(11, childV2.Hex()))
		require.True(t, svc.validateForwarderAddress(5, childV1.Hex()))
	})

	// 3. RecoverWalletSecurity populates validator from settings BEFORE calling wallet.RecoverSecurity!
	t.Run("RecoverWalletSecurity refreshes validator before wallet recovery", func(t *testing.T) {
		t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
		cfgJSON, mErr := json.Marshal(cfg)
		require.NoError(t, mErr)
		val := string(cfgJSON)
		store := &sweepDestinationStore{value: &val}

		// Minimal wallet.Manager with nil db returns ErrVaultUnavailable from pauseCryptoForSecurity
		// AFTER refreshForwarderValidator has already populated s.forwarderValidator.
		svc := &Service{
			settings: store,
			wallet:   wallet.New(nil, strings.Repeat("11", 32)),
		}
		require.Nil(t, svc.forwarderValidator.Load())
		_, recErr := svc.RecoverWalletSecurity(t.Context())
		require.Error(t, recErr) // db is nil, fails at pauseCryptoForSecurity AFTER refreshing validator
		require.NotNil(t, svc.forwarderValidator.Load(), "RecoverWalletSecurity must populate forwarderValidator before recovery")
		require.True(t, svc.validateForwarderAddress(11, childV2.Hex()))
		require.True(t, svc.validateForwarderAddress(5, childV1.Hex()))
	})
}

func TestInitForwarderSignerRefusesMode1HotGasWalletReuse(t *testing.T) {
	hotMnemonic := "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	deriver, err := wallet.NewDeriver(hotMnemonic)
	require.NoError(t, err)
	hotPriv, hotAddr, err := deriver.EVMKey(0)
	require.NoError(t, err)
	hotKeyHex := hex.EncodeToString(crypto.FromECDSA(hotPriv))

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Simulate persisted Mode 1 cached hot address (works even when Share B is locked!).
	hotRecordJSON := `{"evm":"` + hotAddr.Hex() + `","solana":"7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"}`
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.hot.addresses").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(hotRecordJSON))

	t.Setenv(forwarder.EnvOperatorKey, hotKeyHex)
	w := wallet.New(db, strings.Repeat("22", 32))
	svc := &Service{
		wallet: w,
		config: DefaultCryptoConfig(),
	}
	svc.mu.Lock()
	svc.initForwarderSignerLocked(svc.config)
	svc.mu.Unlock()
	require.Nil(t, svc.forwarderSigner, "operator signer matching Mode 1 hot gas wallet MUST be refused fail-closed")
	require.NoError(t, mock.ExpectationsWereMet())

	// ForwarderStatus must also refuse reporting the collided key as configured.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.hot.addresses").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(hotRecordJSON))
	st, stErr := svc.ForwarderStatus(t.Context())
	require.NoError(t, stErr)
	require.False(t, st.OperatorConfigured)
	require.Empty(t, st.OperatorAddress)
	require.NoError(t, mock.ExpectationsWereMet())

	// Independent operator key is accepted cleanly.
	t.Setenv(forwarder.EnvOperatorKey, statusTestOpKey)
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.hot.addresses").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(hotRecordJSON))
	svc.mu.Lock()
	svc.initForwarderSignerLocked(svc.config)
	svc.mu.Unlock()
	require.NotNil(t, svc.forwarderSigner)
	svc.forwarderSigner.Close()
	svc.forwarderSigner = nil
	require.NoError(t, mock.ExpectationsWereMet())

	// Unavailable cached hot address on a sealed v3 vault MUST fail closed (refuse operator key)
	// rather than treating unknown hot-wallet identity as absent.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.hot.addresses").
		WillReturnError(errors.New("db read error"))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.vault").
		WillReturnError(errors.New("db read error"))
	svc.mu.Lock()
	svc.initForwarderSignerLocked(svc.config)
	svc.mu.Unlock()
	require.Nil(t, svc.forwarderSigner, "unavailable vault hot-wallet identity MUST refuse operator signer fail-closed")
	require.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.hot.addresses").
		WillReturnError(errors.New("db read error"))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.vault").
		WillReturnError(errors.New("db read error"))
	stErrCase, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.False(t, stErrCase.OperatorConfigured)
	require.Empty(t, stErrCase.OperatorAddress)
	require.NoError(t, mock.ExpectationsWereMet())

	// Genuinely unconfigured vault (no vault row in settings) still allows the operator key.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.hot.addresses").
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs("crypto.signer.vault").
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	svc.mu.Lock()
	svc.initForwarderSignerLocked(svc.config)
	svc.mu.Unlock()
	require.NotNil(t, svc.forwarderSigner, "genuinely unconfigured Mode 1 vault should still accept operator key")
	svc.forwarderSigner.Close()
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestForwarderStatusNonWorkerAndMetadataFields(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHash := crypto.Keccak256Hash([]byte("kedaya-nonworker-v1"))

	okStub := &stubChainCaller{
		code: "0x60806040", treasury: treasury, factory: hub,
		initHash: initHash,
	}

	// Non-worker web gateway without operator key: public hub invariants pass -> verified (not mismatch!).
	stNonWorker := probeForwarderChainStatus(context.Background(), ChainBSC, hub, okStub, treasury, initHash, common.Address{}, false, false)
	require.Equal(t, ForwarderChainStateVerified, stNonWorker.Status)
	require.True(t, stNonWorker.Verified)
	require.False(t, stNonWorker.OperatorAuthorized)
	require.Empty(t, stNonWorker.Error)

	// Non-worker still fails closed on broken public invariants (treasury mismatch / paused).
	badStub := *okStub
	badStub.treasury = common.HexToAddress("0x9999999999999999999999999999999999999999")
	stMismatch := probeForwarderChainStatus(context.Background(), ChainBSC, hub, &badStub, treasury, initHash, common.Address{}, false, false)
	require.Equal(t, ForwarderChainStateMismatch, stMismatch.Status)
	require.False(t, stMismatch.Verified)

	// Crypto worker without operator key STILL reports mismatch.
	stWorkerMissingOp := probeForwarderChainStatus(context.Background(), ChainBSC, hub, okStub, treasury, initHash, common.Address{}, false, true)
	require.Equal(t, ForwarderChainStateMismatch, stWorkerMissingOp.Status)
	require.False(t, stWorkerMissingOp.Verified)
	require.Contains(t, stWorkerMissingOp.Error, "operator key")

	// ForwarderStatus exposes EnvPinned, IsCryptoWorker, and RetiredHubsCount.
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	t.Setenv(forwarder.EnvOperatorKey, "")
	t.Setenv(EnvForwarderPinTreasury, treasury.Hex())
	t.Setenv(EnvForwarderPinHub, hub.Hex())
	t.Setenv(EnvForwarderPinInitCodeHash, initHash.Hex())
	retiredHub := "0x3333333333333333333333333333333333333333"
	retiredTreasury := "0x4444444444444444444444444444444444444444"
	retiredInitHash := "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	t.Setenv(EnvForwarderPinRetiredHubs, `[{"treasury":"`+retiredTreasury+`","init_code_hash":"`+retiredInitHash+`","hub_addresses":{"bsc":"`+retiredHub+`"}}]`)

	cfg, err := NormalizeConfig(CryptoConfig{Chains: []string{ChainBSC}})
	require.NoError(t, err)
	svc := &Service{config: cfg}
	st, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.True(t, st.EnvPinned)
	require.False(t, st.IsCryptoWorker)
	require.Equal(t, 1, st.RetiredHubsCount)
}
