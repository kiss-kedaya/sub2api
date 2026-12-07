package cryptopay

import (
	"context"
	"encoding/base64"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet/shards"
	"github.com/stretchr/testify/require"
)

type memoryPoolStore struct {
	addresses.PoolStore
	mu        sync.Mutex
	nextIndex int64
	free      map[string]int64
}

func newMemoryPoolStore() *memoryPoolStore {
	return &memoryPoolStore{free: map[string]int64{}}
}

func (m *memoryPoolStore) MaxDerivationIndex(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextIndex - 1, nil
}

func (m *memoryPoolStore) InsertPoolBatch(_ context.Context, family string, start int64, addrs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.free[family] += int64(len(addrs))
	if end := start + int64(len(addrs)); end > m.nextIndex {
		m.nextIndex = end
	}
	return nil
}

func (m *memoryPoolStore) FreePoolCount(_ context.Context, family string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.free[family], nil
}

type fakePoolDeriver struct {
	mu      sync.Mutex
	calls   int
	wallet  *wallet.Manager
}

func (d *fakePoolDeriver) Derive(ctx context.Context, start, count uint32) ([]addresses.Derived, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	locked, err := d.wallet.SignerLocked(ctx)
	if err != nil {
		return nil, err
	}
	if locked {
		return nil, wallet.ErrSignerShareRequired
	}
	d.calls++
	out := make([]addresses.Derived, 0, count)
	for i := uint32(0); i < count; i++ {
		idx := start + i
		out = append(out, addresses.Derived{
			Index:  int64(idx),
			EVM:    fmt.Sprintf("0x%040d", idx),
			Solana: fmt.Sprintf("sol%040d", idx),
		})
	}
	return out, nil
}

// buildLockedV3VaultForPoolTests initializes a v3 sharded vault using sqlmock
// and returns the sealed vault ciphertext, shard record JSON, and one operator
// recovery share (share B).
func buildLockedV3VaultForPoolTests(t *testing.T) (vaultV3, shardsJSON, shareB string) {
	t.Helper()
	const (
		depositMnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
		hotMnemonic     = "legal winner thank year wave sausage worth useful legal winner thank yellow"
	)
	setupDB, setupMock, err := sqlmock.New()
	require.NoError(t, err)
	setupDB.SetMaxOpenConns(1)
	defer func() { _ = setupDB.Close() }()

	setupMgr := wallet.New(setupDB, masterKeyForTest)
	var vaultV2 string
	setupMock.ExpectBegin()
	setupMock.ExpectQuery("pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR UPDATE`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	setupMock.ExpectQuery(`SELECT chain_family, derivation_index, address FROM crypto_address_pool`).
		WillReturnRows(sqlmock.NewRows([]string{"chain_family", "derivation_index", "address"}))
	setupMock.ExpectExec(`INSERT INTO settings`).WithArgs(settingVaultForTest, captureStringArg{&vaultV2}).
		WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectCommit()
	require.NoError(t, setupMgr.Initialize(t.Context(), depositMnemonic, hotMnemonic))

	dataKey := make([]byte, 32)
	for i := range dataKey {
		dataKey[i] = byte(i + 11)
	}
	split, err := shards.Split(dataKey, shards.DefaultThreshold, shards.DefaultTotal)
	require.NoError(t, err)
	commitment := shards.Commitment(dataKey)
	commitmentB64 := base64.StdEncoding.EncodeToString(commitment[:])

	setupMock.ExpectBegin()
	setupMock.ExpectQuery("pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR UPDATE`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV2))
	setupMock.ExpectQuery(`SELECT chain_family, derivation_index, address FROM crypto_address_pool`).
		WillReturnRows(sqlmock.NewRows([]string{"chain_family", "derivation_index", "address"}))
	setupMock.ExpectExec(`UPDATE settings SET value = \$2`).WithArgs(settingVaultForTest, captureStringArg{&vaultV3}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	setupMock.ExpectExec(`INSERT INTO settings`).WithArgs("crypto.signer.vault.shards", captureStringArg{&shardsJSON}).
		WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO settings`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectCommit()
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsJSON))
	_, err = setupMgr.SetupShards(t.Context(), wallet.ShardSetupRequest{
		DataKey:          dataKey,
		ShareA:           split[0].String(),
		ConfirmShare:     split[1].String(),
		Commitment:       commitmentB64,
		RiskAcknowledged: true,
	})
	require.NoError(t, err)
	require.NoError(t, setupMock.ExpectationsWereMet())
	return vaultV3, shardsJSON, split[1].String()
}

func TestUnlockSignerWindowPrewarmsPoolTo500AndManualTopUpAdds500(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	vaultV3, shardsJSON, shareB := buildLockedV3VaultForPoolTests(t)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()

	mgr := wallet.New(db, masterKeyForTest)
	store := newMemoryPoolStore()
	deriver := &fakePoolDeriver{wallet: mgr}
	addrSvc := addresses.NewService(store, deriver)
	svc := &Service{wallet: mgr, addresses: addrSvc}

	// 1. Before unlock, manual top-up fails closed with ErrSignerShareRequired.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	_, err = svc.TopUpAddressPool(t.Context(), 500)
	require.ErrorIs(t, err, wallet.ErrSignerShareRequired)
	require.Zero(t, deriver.calls)

	// 2. UnlockSignerWindow unlocks the v3 vault and immediately prewarms the
	// empty pool to SignerPoolTarget (500) in a single Derive call.
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM crypto_signer_audit`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsJSON))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	// topUpAddressPoolIfUnlocked checks SignerLocked, then Deriver checks SignerLocked.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	// ShardStatus reads vault + shards.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsJSON))

	status, err := svc.UnlockSignerWindow(t.Context(), shareB)
	require.NoError(t, err)
	require.False(t, status.Locked)
	require.Equal(t, 1, deriver.calls)
	evmFree, _ := store.FreePoolCount(t.Context(), addresses.FamilyEVM)
	solFree, _ := store.FreePoolCount(t.Context(), addresses.FamilySolana)
	require.Equal(t, int64(500), evmFree)
	require.Equal(t, int64(500), solFree)

	// 3. While unlocked, manual TopUpAddressPool(500) appends another 500 to both families.
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	poolStatus, err := svc.TopUpAddressPool(t.Context(), 500)
	require.NoError(t, err)
	require.Equal(t, 2, deriver.calls)
	require.Equal(t, int64(1000), poolStatus.Free[addresses.FamilyEVM])
	require.Equal(t, int64(1000), poolStatus.Free[addresses.FamilySolana])

	// 4. While a sweep holds sweepMu, TopUpAddressPool answers ErrSweepBusy instead of hanging.
	withAdminSweepLockWait(t, 60*time.Millisecond)
	holdSweepLock(t, svc)
	_, err = svc.TopUpAddressPool(t.Context(), 500)
	require.ErrorIs(t, err, ErrSweepBusy)
	require.NoError(t, mock.ExpectationsWereMet())
}
