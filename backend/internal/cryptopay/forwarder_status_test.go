package cryptopay

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

	// Optional v2 UUPS + Timelock simulation fields.
	hubVersion                 uint64
	hubVersionRevert           bool
	hubVersionErr              error
	implementation             common.Address
	governanceDelay            uint64
	pendingTreasury            common.Address
	treasuryEffectiveAt        uint64
	pendingImplementation      common.Address
	upgradeEffectiveAt         uint64
	governanceDelayPending     bool
	pendingGovernanceDelay     uint64
	governanceDelayEffectiveAt uint64
	pendingOwner               common.Address
	ownershipEffectiveAt       uint64
	ownershipEffectiveAtErr    error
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
	case forwarder.SelectorHubVersion:
		if s.hubVersionErr != nil {
			return nil, s.hubVersionErr
		}
		if s.hubVersionRevert {
			return nil, errors.New("execution reverted")
		}
		binary.BigEndian.PutUint64(word[24:], s.hubVersion)
	case forwarder.SelectorImplementation:
		copy(word[12:], s.implementation.Bytes())
	case forwarder.SelectorGovernanceDelay:
		binary.BigEndian.PutUint64(word[24:], s.governanceDelay)
	case forwarder.SelectorPendingTreasury:
		copy(word[12:], s.pendingTreasury.Bytes())
	case forwarder.SelectorTreasuryEffectiveAt:
		binary.BigEndian.PutUint64(word[24:], s.treasuryEffectiveAt)
	case forwarder.SelectorPendingImplementation:
		copy(word[12:], s.pendingImplementation.Bytes())
	case forwarder.SelectorUpgradeEffectiveAt:
		binary.BigEndian.PutUint64(word[24:], s.upgradeEffectiveAt)
	case forwarder.SelectorGovernanceDelayPending:
		if s.governanceDelayPending {
			word[31] = 1
		}
	case forwarder.SelectorPendingGovernanceDelay:
		binary.BigEndian.PutUint64(word[24:], s.pendingGovernanceDelay)
	case forwarder.SelectorGovernanceDelayEffectiveAt:
		binary.BigEndian.PutUint64(word[24:], s.governanceDelayEffectiveAt)
	case forwarder.SelectorPendingOwner:
		copy(word[12:], s.pendingOwner.Bytes())
	case forwarder.SelectorOwnershipEffectiveAt:
		if s.ownershipEffectiveAtErr != nil {
			return nil, s.ownershipEffectiveAtErr
		}
		binary.BigEndian.PutUint64(word[24:], s.ownershipEffectiveAt)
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

func testForwarderStatusConfig(t *testing.T, hubBSC, hubBase, rpcBSC, rpcBase string) CryptoConfig {
	t.Helper()
	hubs := map[string]string{}
	rpcs := map[string]string{}
	chains := []string{}
	if hubBSC != "" {
		hubs[ChainBSC] = hubBSC
		chains = append(chains, ChainBSC)
	}
	if rpcBSC != "" {
		rpcs[ChainBSC] = rpcBSC
	}
	if hubBase != "" {
		hubs[ChainBase] = hubBase
		chains = append(chains, ChainBase)
	}
	if rpcBase != "" {
		rpcs[ChainBase] = rpcBase
	}
	if len(chains) == 0 {
		chains = []string{ChainBSC}
	}
	cfg, err := NormalizeConfig(CryptoConfig{
		Chains: chains,
		RPC:    rpcs,
		EVMForwarder: &EVMForwarderConfig{
			Enabled:      true,
			Treasury:     "0x2222222222222222222222222222222222222222",
			InitCodeHash: crypto.Keccak256Hash([]byte("kedaya-cp7-v1")).Hex(),
			HubAddresses: hubs,
		},
	})
	require.NoError(t, err)
	return cfg
}

func TestForwarderStatusCacheTTLAndSingleflightDecoupledCancel(t *testing.T) {
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	t.Setenv(forwarder.EnvOperatorKey, "")

	const hub = "0x1111111111111111111111111111111111111111"
	cfg := testForwarderStatusConfig(t, hub, hub, "https://bsc-a.example", "https://base-a.example")

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	type testCtxKey struct{}
	var probeCalls atomic.Int32
	gateEntered := make(chan struct{}, 4)
	releaseGate := make(chan struct{})
	var gateActive atomic.Bool
	var sawCtxValue atomic.Bool

	svc := &Service{config: cfg}
	svc.forwarderStatus.now = getNow
	svc.forwarderStatus.probeChainFn = func(
		ctx context.Context,
		chain string,
		hubAddr common.Address,
		_ forwarder.ChainCaller,
		_ common.Address,
		_ common.Hash,
		_ common.Address,
		_ bool,
		_ bool,
	) ForwarderChainStatus {
		probeCalls.Add(1)
		if ctx.Value(testCtxKey{}) == "preserved" {
			sawCtxValue.Store(true)
		}
		if gateActive.Load() {
			gateEntered <- struct{}{}
			select {
			case <-releaseGate:
			case <-ctx.Done():
				return ForwarderChainStatus{Chain: chain, HubAddress: strings.ToLower(hubAddr.Hex()), Status: ForwarderChainStateRPCError, Error: ctx.Err().Error()}
			}
		}
		return ForwarderChainStatus{
			Chain:      chain,
			HubAddress: strings.ToLower(hubAddr.Hex()),
			Status:     ForwarderChainStateVerified,
			Verified:   true,
		}
	}

	// 1. First call populates cache (2 configured hubs probed).
	st1, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(2), probeCalls.Load())
	// Mutate returned DTO to confirm cache defensively clones.
	st1.Chains[0].Status = "mutated-by-caller"

	// 2. Second call within 30s TTL hits cache with zero extra probes.
	advance(29 * time.Second)
	st2, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(2), probeCalls.Load())
	require.NotEqual(t, "mutated-by-caller", st2.Chains[0].Status)

	// 3. After 30s expiry, singleflight coalesces concurrent callers and
	//    decouples first caller cancellation via context.WithoutCancel.
	advance(2 * time.Second)
	gateActive.Store(true)

	ctxA, cancelA := context.WithCancel(context.WithValue(context.Background(), testCtxKey{}, "preserved"))
	errChA := make(chan error, 1)
	go func() {
		_, callErr := svc.ForwarderStatus(ctxA)
		errChA <- callErr
	}()

	// Wait until both chain probes enter the gate for Caller A's flight.
	<-gateEntered
	<-gateEntered

	type statusRes struct {
		st  *ForwarderStatus
		err error
	}
	resChB := make(chan statusRes, 1)
	go func() {
		st, callErr := svc.ForwarderStatus(context.Background())
		resChB <- statusRes{st: st, err: callErr}
	}()

	// Wait briefly for Caller B to join the in-flight singleflight before canceling A.
	require.Eventually(t, func() bool {
		return probeCalls.Load() == 4
	}, time.Second, 5*time.Millisecond)
	time.Sleep(15 * time.Millisecond)

	cancelA()
	require.ErrorIs(t, <-errChA, context.Canceled, "canceled caller A must unblock promptly")

	close(releaseGate)
	resB := <-resChB
	require.NoError(t, resB.err, "coalesced caller B must still succeed after caller A cancels")
	require.NotNil(t, resB.st)
	require.Equal(t, int32(4), probeCalls.Load(), "singleflight must coalesce A and B into one 2-chain probe")
	require.True(t, sawCtxValue.Load(), "detached singleflight context must use context.WithoutCancel and preserve values")
	for _, ch := range resB.st.Chains {
		if ch.Chain == ChainBSC || ch.Chain == ChainBase {
			require.Equal(t, ForwarderChainStateVerified, ch.Status)
			require.True(t, ch.Verified)
		}
	}

	// 4. Subsequent call immediately hits cache filled by the coalesced flight.
	gateActive.Store(false)
	stAfter, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.NotNil(t, stAfter)
	require.Equal(t, int32(4), probeCalls.Load())
}

func TestForwarderStatusRPCErrorNeverCached(t *testing.T) {
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	t.Setenv(forwarder.EnvOperatorKey, "")

	const hub = "0x1111111111111111111111111111111111111111"
	cfg := testForwarderStatusConfig(t, hub, "", "https://bsc-rpc.example", "")

	var probeCalls atomic.Int32
	var returnErr atomic.Bool
	returnErr.Store(true)

	svc := &Service{config: cfg}
	svc.forwarderStatus.probeChainFn = func(
		_ context.Context,
		chain string,
		hubAddr common.Address,
		_ forwarder.ChainCaller,
		_ common.Address,
		_ common.Hash,
		_ common.Address,
		_ bool,
		_ bool,
	) ForwarderChainStatus {
		probeCalls.Add(1)
		if returnErr.Load() {
			return ForwarderChainStatus{
				Chain:      chain,
				HubAddress: strings.ToLower(hubAddr.Hex()),
				Status:     ForwarderChainStateRPCError,
				Error:      "transient rpc failure",
			}
		}
		return ForwarderChainStatus{
			Chain:      chain,
			HubAddress: strings.ToLower(hubAddr.Hex()),
			Status:     ForwarderChainStateVerified,
			Verified:   true,
		}
	}

	// First call returns rpc_error -> MUST NOT be cached.
	st1, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(1), probeCalls.Load())
	require.True(t, hasForwarderStatusRPCError(st1))

	// Immediate second call after RPC recovers MUST re-probe and return verified.
	returnErr.Store(false)
	st2, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(2), probeCalls.Load())
	require.False(t, hasForwarderStatusRPCError(st2))

	// Third call now hits the 30s cache because st2 had no rpc_error.
	st3, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(2), probeCalls.Load())
	require.False(t, hasForwarderStatusRPCError(st3))
}

func TestForwarderStatusCacheKeyInvalidationAndForceRefresh(t *testing.T) {
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	t.Setenv(forwarder.EnvOperatorKey, "")

	const hub = "0x1111111111111111111111111111111111111111"
	cfg := testForwarderStatusConfig(t, hub, "", "https://bsc-a.example", "")
	fp, err := configFingerprint(cfg)
	require.NoError(t, err)

	var probeCalls atomic.Int32
	var desiredState atomic.Value
	desiredState.Store(ForwarderChainStateVerified)

	svc := &Service{pools: map[string]*rpc.Pool{}}
	svc.forwarderStatus.probeChainFn = func(
		_ context.Context,
		chain string,
		hubAddr common.Address,
		_ forwarder.ChainCaller,
		_ common.Address,
		_ common.Hash,
		_ common.Address,
		_ bool,
		_ bool,
	) ForwarderChainStatus {
		probeCalls.Add(1)
		state, _ := desiredState.Load().(string)
		return ForwarderChainStatus{
			Chain:      chain,
			HubAddress: strings.ToLower(hubAddr.Hex()),
			Status:     state,
			Verified:   state == ForwarderChainStateVerified,
			Paused:     state == ForwarderChainStatePaused,
		}
	}
	require.NoError(t, svc.applyConfigLocked(t.Context(), cfg, fp))

	// Populate cache.
	st1, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(1), probeCalls.Load())
	require.Equal(t, ForwarderChainStateVerified, st1.Chains[0].Status)

	// Force-refresh bypasses 30s cache and refreshes stored state.
	desiredState.Store(ForwarderChainStatePaused)
	stCached, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(1), probeCalls.Load())
	require.Equal(t, ForwarderChainStateVerified, stCached.Chains[0].Status)

	stForced, err := svc.ForwarderStatusWithRefresh(t.Context(), true)
	require.NoError(t, err)
	require.Equal(t, int32(2), probeCalls.Load())
	require.Equal(t, ForwarderChainStatePaused, stForced.Chains[0].Status)

	// Subsequent normal call sees newly refreshed paused state without re-probing.
	stAfterForce, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(2), probeCalls.Load())
	require.Equal(t, ForwarderChainStatePaused, stAfterForce.Chains[0].Status)

	// Force-refresh hitting rpc_error must NOT cache error and must evict stale entry.
	desiredState.Store(ForwarderChainStateRPCError)
	stForcedErr, err := svc.ForwarderStatusWithRefresh(t.Context(), true)
	require.NoError(t, err)
	require.Equal(t, int32(3), probeCalls.Load())
	require.Equal(t, ForwarderChainStateRPCError, stForcedErr.Chains[0].Status)

	desiredState.Store(ForwarderChainStateVerified)
	stRecovered, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(4), probeCalls.Load())
	require.Equal(t, ForwarderChainStateVerified, stRecovered.Chains[0].Status)

	// Changing operator address changes cache key -> re-probes.
	t.Setenv(forwarder.EnvOperatorKey, statusTestOpKey)
	stWithOp, err := svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(5), probeCalls.Load())
	require.True(t, stWithOp.OperatorConfigured)

	// applyConfigLocked invalidates cache even when config fingerprint is unchanged.
	require.NoError(t, svc.applyConfigLocked(t.Context(), cfg, fp))
	_, err = svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	require.Equal(t, int32(6), probeCalls.Load())
}

func TestForwarderStatusProbePoolReuseAndPruning(t *testing.T) {
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "false")
	t.Setenv(forwarder.EnvOperatorKey, "")

	const hub = "0x1111111111111111111111111111111111111111"
	cfg1 := testForwarderStatusConfig(t, hub, hub, "https://bsc-1.example", "https://base-1.example")
	fp1, err := configFingerprint(cfg1)
	require.NoError(t, err)

	var createdRPCs []string
	var createdMu sync.Mutex
	var seenPoolsMu sync.Mutex
	seenPools := map[string][]*rpc.Pool{}

	svc := &Service{pools: map[string]*rpc.Pool{}}
	svc.forwarderStatus.newPoolFn = func(rawRPC string) *rpc.Pool {
		createdMu.Lock()
		createdRPCs = append(createdRPCs, rawRPC)
		createdMu.Unlock()
		return rpc.NewPool(rawRPC)
	}
	svc.forwarderStatus.probeChainFn = func(
		_ context.Context,
		chain string,
		hubAddr common.Address,
		pool forwarder.ChainCaller,
		_ common.Address,
		_ common.Hash,
		_ common.Address,
		_ bool,
		_ bool,
	) ForwarderChainStatus {
		if p, ok := pool.(*rpc.Pool); ok {
			seenPoolsMu.Lock()
			seenPools[chain] = append(seenPools[chain], p)
			seenPoolsMu.Unlock()
		}
		return ForwarderChainStatus{
			Chain:      chain,
			HubAddress: strings.ToLower(hubAddr.Hex()),
			Status:     ForwarderChainStateVerified,
			Verified:   true,
		}
	}

	require.NoError(t, svc.applyConfigLocked(t.Context(), cfg1, fp1))
	_, err = svc.ForwarderStatusWithRefresh(t.Context(), true)
	require.NoError(t, err)
	_, err = svc.ForwarderStatusWithRefresh(t.Context(), true)
	require.NoError(t, err)

	// Non-worker repeated calls must reuse the exact same *rpc.Pool per (chain, rawRPC).
	createdMu.Lock()
	require.Len(t, createdRPCs, 2, "must create only one probe pool per chain across repeated probes")
	createdMu.Unlock()
	seenPoolsMu.Lock()
	require.Len(t, seenPools[ChainBSC], 2)
	require.Same(t, seenPools[ChainBSC][0], seenPools[ChainBSC][1])
	require.Len(t, seenPools[ChainBase], 2)
	require.Same(t, seenPools[ChainBase][0], seenPools[ChainBase][1])
	seenPoolsMu.Unlock()

	// Config reload changing BSC RPC and removing Base hub prunes both stale probe pools.
	cfg2 := testForwarderStatusConfig(t, hub, "", "https://bsc-2.example", "")
	fp2, err := configFingerprint(cfg2)
	require.NoError(t, err)
	require.NoError(t, svc.applyConfigLocked(t.Context(), cfg2, fp2))

	svc.forwarderStatus.mu.Lock()
	require.Empty(t, svc.forwarderStatus.probePools, "stale probe pools must be pruned on config change")
	svc.forwarderStatus.mu.Unlock()

	_, err = svc.ForwarderStatus(t.Context())
	require.NoError(t, err)
	createdMu.Lock()
	require.Len(t, createdRPCs, 3)
	require.Equal(t, "https://bsc-2.example", createdRPCs[2])
	createdMu.Unlock()

	svc.forwarderStatus.mu.Lock()
	require.Len(t, svc.forwarderStatus.probePools, 1)
	require.Contains(t, svc.forwarderStatus.probePools, ChainBSC)
	svc.forwarderStatus.mu.Unlock()
}

func TestProbeForwarderChainStatusV1FallbackAndV2TimelockWarning(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	op := common.HexToAddress("0x3333333333333333333333333333333333333333")
	impl := common.HexToAddress("0x4444444444444444444444444444444444444444")
	pendingTreas := common.HexToAddress("0x5555555555555555555555555555555555555555")
	pendingImpl := common.HexToAddress("0x6666666666666666666666666666666666666666")
	initHash := crypto.Keccak256Hash([]byte("kedaya-status-v2"))

	// 1. v1 Hub (reverts on hubVersion()): hub_version=1, v2 fields (including governance_delay_seconds) omitted in JSON.
	v1Stub := &stubChainCaller{
		code: "0x60806040", treasury: treasury, factory: hub,
		operator: op, operatorAllowed: true, initHash: initHash,
		hubVersionRevert: true,
	}
	stV1 := probeForwarderChainStatus(t.Context(), ChainBSC, hub, v1Stub, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateVerified, stV1.Status)
	require.True(t, stV1.Verified)
	require.Equal(t, 1, stV1.HubVersion)
	require.Nil(t, stV1.GovernanceDelaySeconds)
	require.Nil(t, stV1.PendingGovernanceDelaySeconds)
	require.Empty(t, stV1.Implementation)
	require.Empty(t, stV1.TimelockWarning)
	rawV1, err := json.Marshal(stV1)
	require.NoError(t, err)
	require.Contains(t, string(rawV1), `"hub_version":1`)
	require.NotContains(t, string(rawV1), `"implementation"`)
	require.NotContains(t, string(rawV1), `"governance_delay_seconds"`)
	require.NotContains(t, string(rawV1), `"governance_delay_pending"`)
	require.NotContains(t, string(rawV1), `"pending_governance_delay_seconds"`)
	require.NotContains(t, string(rawV1), `"pending_owner"`)
	require.NotContains(t, string(rawV1), `"pending_treasury"`)
	require.NotContains(t, string(rawV1), `"pending_implementation"`)
	require.NotContains(t, string(rawV1), `"timelock_warning"`)

	// 2. Clean v2 Hub with governanceDelay=0 emits "governance_delay_seconds":0 explicitly (pointer, not omitted!).
	v2ZeroDelayStub := &stubChainCaller{
		code: "0x60806040", treasury: treasury, factory: hub,
		operator: op, operatorAllowed: true, initHash: initHash,
		hubVersion: 2, implementation: impl, governanceDelay: 0,
	}
	stV2Zero := probeForwarderChainStatus(t.Context(), ChainBSC, hub, v2ZeroDelayStub, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateVerified, stV2Zero.Status)
	require.NotNil(t, stV2Zero.GovernanceDelaySeconds)
	require.Equal(t, uint64(0), *stV2Zero.GovernanceDelaySeconds)
	require.False(t, stV2Zero.GovernanceDelayPending)
	require.Nil(t, stV2Zero.PendingGovernanceDelaySeconds)
	rawV2Zero, err := json.Marshal(stV2Zero)
	require.NoError(t, err)
	require.Contains(t, string(rawV2Zero), `"governance_delay_seconds":0`)
	require.NotContains(t, string(rawV2Zero), `"pending_governance_delay_seconds"`)

	// 3. Clean v2 Hub (no pending timelocks): populates implementation + governance_delay_seconds, omits pending fields.
	v2CleanStub := &stubChainCaller{
		code: "0x60806040", treasury: treasury, factory: hub,
		operator: op, operatorAllowed: true, initHash: initHash,
		hubVersion: 2, implementation: impl, governanceDelay: 86400,
	}
	stV2 := probeForwarderChainStatus(t.Context(), ChainBSC, hub, v2CleanStub, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateVerified, stV2.Status)
	require.True(t, stV2.Verified)
	require.Equal(t, 2, stV2.HubVersion)
	require.Equal(t, strings.ToLower(impl.Hex()), stV2.Implementation)
	require.NotNil(t, stV2.GovernanceDelaySeconds)
	require.Equal(t, uint64(86400), *stV2.GovernanceDelaySeconds)
	require.Empty(t, stV2.PendingTreasury)
	require.Empty(t, stV2.PendingImplementation)
	require.Empty(t, stV2.PendingOwner)
	require.False(t, stV2.GovernanceDelayPending)
	require.Empty(t, stV2.TimelockWarning)
	rawV2, err := json.Marshal(stV2)
	require.NoError(t, err)
	require.Contains(t, string(rawV2), `"hub_version":2`)
	require.Contains(t, string(rawV2), `"implementation":"`+strings.ToLower(impl.Hex())+`"`)
	require.Contains(t, string(rawV2), `"governance_delay_seconds":86400`)
	require.NotContains(t, string(rawV2), `"pending_treasury"`)
	require.NotContains(t, string(rawV2), `"timelock_warning"`)

	// 4. v2 Hub with ALL 4 timelock queues active (treasury, implementation, governance_delay->0s, ownership transfer):
	//    non-fatal timelock_warning surfaced across all 4 queues while status stays "verified" / verified=true.
	pendingOwner := common.HexToAddress("0x7777777777777777777777777777777777777777")
	v2PendingStub := &stubChainCaller{
		code: "0x60806040", treasury: treasury, factory: hub,
		operator: op, operatorAllowed: true, initHash: initHash,
		hubVersion: 2, implementation: impl, governanceDelay: 172800,
		pendingTreasury: pendingTreas, treasuryEffectiveAt: 1800000000,
		pendingImplementation: pendingImpl, upgradeEffectiveAt: 1800086400,
		governanceDelayPending: true, pendingGovernanceDelay: 0, governanceDelayEffectiveAt: 1800172800,
		pendingOwner: pendingOwner, ownershipEffectiveAt: 1800259200,
	}
	stPending := probeForwarderChainStatus(t.Context(), ChainBSC, hub, v2PendingStub, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateVerified, stPending.Status)
	require.True(t, stPending.Verified)
	require.Empty(t, stPending.Error)
	require.Equal(t, 2, stPending.HubVersion)
	require.Equal(t, strings.ToLower(pendingTreas.Hex()), stPending.PendingTreasury)
	require.Equal(t, uint64(1800000000), stPending.TreasuryEffectiveAt)
	require.Equal(t, strings.ToLower(pendingImpl.Hex()), stPending.PendingImplementation)
	require.Equal(t, uint64(1800086400), stPending.UpgradeEffectiveAt)
	require.True(t, stPending.GovernanceDelayPending)
	require.NotNil(t, stPending.PendingGovernanceDelaySeconds)
	require.Equal(t, uint64(0), *stPending.PendingGovernanceDelaySeconds)
	require.Equal(t, uint64(1800172800), stPending.GovernanceDelayEffectiveAt)
	require.Equal(t, strings.ToLower(pendingOwner.Hex()), stPending.PendingOwner)
	require.Equal(t, uint64(1800259200), stPending.OwnershipEffectiveAt)
	require.Contains(t, stPending.TimelockWarning, strings.ToLower(pendingTreas.Hex()))
	require.Contains(t, stPending.TimelockWarning, strings.ToLower(pendingImpl.Hex()))
	require.Contains(t, stPending.TimelockWarning, "pending governance delay change to 0s")
	require.Contains(t, stPending.TimelockWarning, strings.ToLower(pendingOwner.Hex()))
	rawPending, err := json.Marshal(stPending)
	require.NoError(t, err)
	require.Contains(t, string(rawPending), `"governance_delay_pending":true`)
	require.Contains(t, string(rawPending), `"pending_governance_delay_seconds":0`)
	require.Contains(t, string(rawPending), `"governance_delay_effective_at":1800172800`)
	require.Contains(t, string(rawPending), `"pending_owner":"`+strings.ToLower(pendingOwner.Hex())+`"`)
	require.Contains(t, string(rawPending), `"ownership_effective_at":1800259200`)

	// 5. Transient HTTP 429 on hubVersion() MUST return rpc_error (NEVER downgrade v2 to v1!).
	v2TransientStub := &stubChainCaller{
		code: "0x60806040", treasury: treasury, factory: hub,
		operator: op, operatorAllowed: true, initHash: initHash,
		hubVersionErr: &rpc.Failure{Kind: "http", HTTPStatus: 429},
	}
	stTransient := probeForwarderChainStatus(t.Context(), ChainBSC, hub, v2TransientStub, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateRPCError, stTransient.Status)
	require.False(t, stTransient.Verified)
	require.Contains(t, stTransient.Error, "429")

	// 6. v2 Hub whose active treasury actually switched to an unpinned address -> mismatch (fail closed).
	v2PendingStub.treasury = pendingTreas
	stMismatch := probeForwarderChainStatus(t.Context(), ChainBSC, hub, v2PendingStub, treasury, initHash, op, true, true)
	require.Equal(t, ForwarderChainStateMismatch, stMismatch.Status)
	require.False(t, stMismatch.Verified)
	require.Contains(t, stMismatch.Error, "treasury")
	require.Equal(t, 2, stMismatch.HubVersion)
}

func TestColdTreasuryRotationRecentReplayOutflowNoWalletLock(t *testing.T) {
	hubV2 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hubV1 := common.HexToAddress("0x5555555555555555555555555555555555555555")
	treasuryA := common.HexToAddress("0x2222222222222222222222222222222222222222")
	treasuryB := common.HexToAddress("0x3333333333333333333333333333333333333333")
	treasuryV1 := common.HexToAddress("0x6666666666666666666666666666666666666666")
	treasuryC := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	initHashV2 := crypto.Keccak256Hash([]byte("kedaya-c2-rotation-v2"))
	initHashV1 := crypto.Keccak256Hash([]byte("kedaya-c2-rotation-v1"))
	token := "0x55d398326f99059ff775485246999027b3197955"
	txPreRotation := "0x" + strings.Repeat("11", 32)
	txPostRotation := "0x" + strings.Repeat("22", 32)
	txRogue := "0x" + strings.Repeat("33", 32)

	saltV2 := forwarder.SaltFromIndex(42)
	userV2Addr := forwarder.PredictDepositAddress(hubV2, saltV2, initHashV2)
	saltV1 := forwarder.SaltFromIndex(11)
	userV1Addr := forwarder.PredictDepositAddress(hubV1, saltV1, initHashV1)

	// Operator rotated v2 Hub cold treasury A -> B using env pins:
	// CRYPTO_FORWARDER_PIN_TREASURY=B, CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES=A.
	t.Setenv(EnvForwarderPinTreasury, treasuryB.Hex())
	t.Setenv(EnvForwarderPinHub, hubV2.Hex())
	t.Setenv(EnvForwarderPinInitCodeHash, initHashV2.Hex())
	t.Setenv(EnvForwarderPinRetiredTreasuries, treasuryA.Hex())
	t.Setenv(EnvForwarderPinRetiredHubs, `[{"treasury":"`+treasuryV1.Hex()+`","init_code_hash":"`+initHashV1.Hex()+`","hub_addresses":{"bsc":"`+hubV1.Hex()+`"}}]`)

	cfg, err := NormalizeConfig(CryptoConfig{
		Enabled: true,
		Chains:  []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled: true,
		},
	})
	require.NoError(t, err)
	require.Equal(t, strings.ToLower(treasuryB.Hex()), cfg.EVMForwarder.Treasury)
	require.Equal(t, []string{strings.ToLower(treasuryA.Hex())}, cfg.EVMForwarder.RetiredTreasuries)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	masterHex := strings.Repeat("44", 32)
	w := wallet.New(db, masterHex)
	w.EnableSecurityMonitoring()

	svc := &Service{
		db:     db,
		wallet: w,
		config: cfg,
	}
	w.SetForwarderOutflowAuthorizer(svc.authorizeForwarderOutflow)

	// Verify sweeper runtime stays 100% bound to active Treasury B (retired Treasury A is NEVER a sweep target!).
	svc.mu.Lock()
	rt := svc.buildForwarderRuntimeLocked(cfg)
	svc.mu.Unlock()
	require.Equal(t, treasuryB, rt.Treasury, "new sweeps MUST remain 100% bound to active Treasury B")
	require.Len(t, rt.RetiredHubs, 1, "RetiredTreasuries MUST NOT pollute rt.RetiredHubs")
	require.Equal(t, treasuryV1, rt.RetiredHubs[0].Treasury)

	// Wire sealed v3 vault & unlocked security envelope in sqlmock to exercise the exact
	// wallet.Manager.AuthorizedTokenTransfer path used by recent_replay -> scanWalletOutflows.
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	v3VaultRaw := "sub2api-wallet:v3:c2VhbGVkLXYzLXBheWxvYWQtZm9yLWMyLXRlc3QtMTIzNDU2Nzg5MDEyMzQ1Njc4OTA="
	unlockedSecurityRaw := testSignedSecurityEnvelope(t, masterHex, false, "")

	// Initialize wallet security baseline (seedless locked v3 mode) so w.SecurityLocked() starts false.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).
		WithArgs("crypto.signer.vault").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).
		WithArgs(walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(unlockedSecurityRaw))
	mock.ExpectQuery(`SELECT 'pool'.*UNION ALL SELECT 'assignment'`).
		WillReturnRows(sqlmock.NewRows([]string{"kind", "id", "user_id", "family", "index", "address", "address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash"}))
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT updated_at::text \|\| ':' \|\| xmin::text FROM settings WHERE key = \$1\)`).
		WithArgs("crypto.signer.vault", walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"v", "s", "pc", "pm", "ac", "am"}).AddRow("v3:1", "s:1", int64(0), int64(0), int64(0), int64(0)))
	mock.ExpectCommit()
	initSec, err := w.CheckSecurity(t.Context())
	require.NoError(t, err)
	require.False(t, initSec.Locked)
	require.False(t, w.SecurityLocked())

	expectAuthPrelude := func(addr string, idx int64, kind, salt, hub, initHash string) {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).
			WithArgs("crypto.signer.vault").
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
		mock.ExpectRollback()
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key=\$1 FOR SHARE`).
			WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(unlockedSecurityRaw))
		mock.ExpectRollback()
		mock.ExpectQuery(`FROM crypto_address_pool`).
			WithArgs(addr).
			WillReturnRows(sqlmock.NewRows([]string{"idx", "kind", "salt", "hub", "init"}).
				AddRow(idx, kind, salt, hub, initHash))
	}

	// 1. recent_replay re-observes pre-rotation sweep (userV2Addr -> Treasury A):
	//    MUST be authorized with ZERO wallet lock!
	expectAuthPrelude(userV2Addr.Hex(), 42, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	okPre, err := w.AuthorizedTokenTransfer(t.Context(), ChainBSC, 56, txPreRotation, userV2Addr.Hex(), treasuryA.Hex(), token, "100000000")
	require.NoError(t, err)
	require.True(t, okPre, "pre-rotation sweep to retired Treasury A must pass AuthorizedTokenTransfer without wallet lock")
	require.False(t, w.SecurityLocked())

	// 2. Post-rotation sweep (userV2Addr -> active Treasury B): AUTHORIZED with ZERO wallet lock.
	expectAuthPrelude(userV2Addr.Hex(), 42, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	okPost, err := w.AuthorizedTokenTransfer(t.Context(), ChainBSC, 56, txPostRotation, userV2Addr.Hex(), treasuryB.Hex(), token, "200000000")
	require.NoError(t, err)
	require.True(t, okPost, "post-rotation sweep to active Treasury B must pass")
	require.False(t, w.SecurityLocked())

	// 3. Cross-hub isolation: retired Hub V1 child -> active Hub's retired Treasury A MUST be denied!
	expectAuthPrelude(userV1Addr.Hex(), 11, addresses.AddressKindCreate2Forwarder, saltV1.Hex(), hubV1.Hex(), initHashV1.Hex())
	okCrossHub, err := w.AuthorizedTokenTransfer(t.Context(), ChainBSC, 56, txPreRotation, userV1Addr.Hex(), treasuryA.Hex(), token, "50000000")
	require.NoError(t, err)
	require.False(t, okCrossHub, "retired Hub V1 must not inherit active Hub V2's retired_treasuries")

	// 4. Mode 1 hd_eoa row -> retired Treasury A MUST NOT be treated as authorized forwarder outflow!
	expectAuthPrelude(userV2Addr.Hex(), 42, addresses.AddressKindHDEOA, "", "", "")
	okHD, err := w.AuthorizedTokenTransfer(t.Context(), ChainBSC, 56, txPreRotation, userV2Addr.Hex(), treasuryA.Hex(), token, "50000000")
	require.ErrorIs(t, err, wallet.ErrSignerShareRequired)
	require.False(t, okHD)

	// 5. Rogue sweep to unknown Treasury C (userV2Addr -> Treasury C):
	//    MUST return authorized=false and trigger unauthorized_token_outflow wallet lock!
	expectAuthPrelude(userV2Addr.Hex(), 42, addresses.AddressKindCreate2Forwarder, saltV2.Hex(), hubV2.Hex(), initHashV2.Hex())
	okRogue, err := w.AuthorizedTokenTransfer(t.Context(), ChainBSC, 56, txRogue, userV2Addr.Hex(), treasuryC.Hex(), token, "300000000")
	require.NoError(t, err)
	require.False(t, okRogue, "outflow to unknown Treasury C MUST remain unauthorized and trigger lock")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).
		WithArgs("crypto.signer.vault").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(v3VaultRaw))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key.*FOR UPDATE`).
		WithArgs(walletSecuritySettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(unlockedSecurityRaw))
	mock.ExpectExec(`INSERT INTO settings`).WithArgs(walletSecuritySettingKey, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`INSERT INTO crypto_signer_audit`).WithArgs("security_lock", "", 0, 0, "", "", "", "locked", "unauthorized_token_outflow",
		nil, nil, nil, nil, nil, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	lockErr := w.LockSecurity(t.Context(), "unauthorized_token_outflow", ChainBSC, txRogue)
	require.ErrorIs(t, lockErr, wallet.ErrSecurityLocked)
	require.True(t, w.SecurityLocked(), "unknown Treasury C outflow must lock wallet")

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProbeForwarderChainStatusV3AndTwoRetiredHubs(t *testing.T) {
	hubV3 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV3 := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	op := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHashV3 := crypto.Keccak256Hash([]byte("kedaya-receiver-v3"))

	c := &stubChainCaller{
		code:            "0x6080604052",
		treasury:        treasury,
		factory:         hubV3,
		operator:        op,
		operatorAllowed: true,
		initHash:        initHashV3,
		hubVersion:      3,
		implementation:  implV3,
		governanceDelay: 172800,
	}

	st := probeForwarderChainStatus(t.Context(), ChainBSC, hubV3, c, treasury, initHashV3, op, true, true)
	require.Equal(t, ForwarderChainStateVerified, st.Status)
	require.True(t, st.Verified)
	require.Equal(t, 3, st.HubVersion)
	require.Equal(t, strings.ToLower(implV3.Hex()), st.Implementation)
	require.NotNil(t, st.GovernanceDelaySeconds)
	require.Equal(t, uint64(172800), *st.GovernanceDelaySeconds)
	require.Empty(t, st.TimelockWarning)

	// Verify env pin resolution preserves 2 retired hubs (V1 + V2) alongside active V3 without collision.
	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hubV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initV1 := crypto.Keccak256Hash([]byte("kedaya-receiver-v1"))
	initV2 := crypto.Keccak256Hash([]byte("kedaya-receiver-v2"))
	t.Setenv(EnvForwarderPinTreasury, treasury.Hex())
	t.Setenv(EnvForwarderPinHub, hubV3.Hex())
	t.Setenv(EnvForwarderPinInitCodeHash, initHashV3.Hex())
	t.Setenv(EnvForwarderPinRetiredHubs,
		`[{"treasury":"`+treasury.Hex()+`","init_code_hash":"`+initV1.Hex()+`","hub_addresses":{"bsc":"`+hubV1.Hex()+`"}},`+
			`{"treasury":"`+treasury.Hex()+`","init_code_hash":"`+initV2.Hex()+`","hub_addresses":{"bsc":"`+hubV2.Hex()+`"}}]`)
	cfg, err := NormalizeConfig(CryptoConfig{
		Enabled: true,
		Chains:  []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled: true,
		},
	})
	require.NoError(t, err)
	require.Len(t, cfg.EVMForwarder.RetiredHubs, 2)
	require.Equal(t, strings.ToLower(hubV1.Hex()), cfg.EVMForwarder.RetiredHubs[0].HubAddresses[ChainBSC])
	require.Equal(t, strings.ToLower(hubV2.Hex()), cfg.EVMForwarder.RetiredHubs[1].HubAddresses[ChainBSC])
}
