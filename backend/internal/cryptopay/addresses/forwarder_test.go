package addresses

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

type fakeForwarderStore struct {
	*fakeStore
	forwarderRows []ForwarderPoolEntry
	assigned      map[int64]bool
}

func newFakeForwarderStore() *fakeForwarderStore {
	return &fakeForwarderStore{
		fakeStore: newFakeStore(),
		assigned:  map[int64]bool{},
	}
}

func (f *fakeForwarderStore) InsertForwarderPoolBatch(_ context.Context, entries []ForwarderPoolEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range entries {
		f.forwarderRows = append(f.forwarderRows, e)
		if e.Index+1 > f.nextIndex {
			f.nextIndex = e.Index + 1
		}
	}
	return nil
}

func (f *fakeForwarderStore) AssignForwarderFromPool(_ context.Context, userID int64, hub, initCodeHash string) (*Assignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("%d/%s", userID, FamilyEVM)
	if existing, ok := f.assignments[key]; ok {
		cp := existing
		return &cp, nil
	}
	for _, e := range f.forwarderRows {
		if f.assigned[e.Index] {
			continue
		}
		if !strings.EqualFold(e.Hub, hub) || !strings.EqualFold(e.InitCodeHash, initCodeHash) {
			continue
		}
		f.assigned[e.Index] = true
		a := Assignment{
			ID:                    1000 + e.Index,
			UserID:                userID,
			Family:                FamilyEVM,
			Address:               e.Address,
			DerivationIndex:       e.Index,
			Status:                "active",
			AddressKind:           AddressKindCreate2Forwarder,
			ForwarderSalt:         e.Salt,
			ForwarderHub:          e.Hub,
			ForwarderInitCodeHash: e.InitCodeHash,
		}
		f.assignments[key] = a
		cp := a
		return &cp, nil
	}
	return nil, nil
}

func (f *fakeForwarderStore) FreeForwarderPoolCount(_ context.Context, hub, initCodeHash string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, e := range f.forwarderRows {
		if !f.assigned[e.Index] && strings.EqualFold(e.Hub, hub) && strings.EqualFold(e.InitCodeHash, initCodeHash) {
			n++
		}
	}
	return n, nil
}

func (f *fakeForwarderStore) CountEVMByKind(_ context.Context) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hd int64
	for _, row := range f.rows {
		if row.family == FamilyEVM {
			hd++
		}
	}
	return hd, int64(len(f.forwarderRows)), nil
}

func (f *fakeForwarderStore) LookupAddressKind(_ context.Context, family, address string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if family == FamilySolana {
		return AddressKindHDEOA, nil
	}
	for _, row := range f.forwarderRows {
		if strings.EqualFold(row.Address, address) {
			return AddressKindCreate2Forwarder, nil
		}
	}
	return AddressKindHDEOA, nil
}

func TestForwarderAllocationWithoutShamirDeriverAndPreservesLegacyHDEOA(t *testing.T) {
	store := newFakeForwarderStore()
	deriver := &fakeDeriver{}
	svc := NewService(store, deriver)

	// 1. Legacy user 10 gets an HD EOA address before forwarder mode is enabled.
	legacyAddrs, err := svc.GetOrAssign(context.Background(), 10, FamilyEVM, FamilySolana)
	require.NoError(t, err)
	require.Equal(t, 1, deriver.calls)
	legacyEVM := legacyAddrs[FamilyEVM]
	require.NotEmpty(t, legacyEVM)

	// 2. Enable forwarder mode with nil HD deriver (simulating locked Share B).
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-v1"))
	svc.SetDeriver(nil)
	svc.SetForwarderProvider(func() (*ForwarderPoolSpec, error) {
		return &ForwarderPoolSpec{Hub: hub.Hex(), InitCodeHash: initHash.Hex()}, nil
	})

	// Existing user 10 keeps their legacy HD EOA address untouched!
	stillLegacy, err := svc.GetOrAssign(context.Background(), 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, legacyEVM, stillLegacy[FamilyEVM])

	// New user 20 gets a deterministic CREATE2 forwarder address WITHOUT calling deriver!
	newAddrs, err := svc.GetOrAssign(context.Background(), 20, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, 1, deriver.calls, "forwarder top-up must never invoke HD deriver")

	assigned, err := store.ExistingAssignment(context.Background(), 20, FamilyEVM)
	require.NoError(t, err)
	require.NotNil(t, assigned)
	require.Equal(t, AddressKindCreate2Forwarder, assigned.AddressKind)
	wantSalt := forwarder.SaltFromIndex(uint64(assigned.DerivationIndex))
	wantAddr := forwarder.PredictDepositAddress(hub, wantSalt, initHash)
	require.True(t, strings.EqualFold(wantAddr.Hex(), newAddrs[FamilyEVM]))
	require.True(t, strings.EqualFold(wantSalt.Hex(), assigned.ForwarderSalt))

	// Solana stays on HD pool (untouched by forwarder mode).
	solAddrs, err := svc.GetOrAssign(context.Background(), 20, FamilySolana)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(solAddrs[FamilySolana], "sol"))

	hdCount, fwdCount, err := svc.CountEVMByKind(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(50), hdCount)
	require.Equal(t, int64(50), fwdCount)

	kind, err := svc.LookupAddressKind(context.Background(), FamilyEVM, newAddrs[FamilyEVM])
	require.NoError(t, err)
	require.Equal(t, AddressKindCreate2Forwarder, kind)
}

func TestRepoFreePoolCountFiltersHDEOAOnly(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\) FROM crypto_address_pool.*COALESCE\(address_kind, 'hd_eoa'\) = 'hd_eoa'`).
		WithArgs(FamilyEVM).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(7)))

	repo := NewRepo(db)
	got, err := repo.FreePoolCount(context.Background(), FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, int64(7), got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPoolStatusReportsForwarderFreeCountWhenActive(t *testing.T) {
	store := newFakeForwarderStore()
	deriver := &fakeDeriver{}
	svc := NewService(store, deriver)

	// Populate legacy HD EOA pool (50 EVM + 50 Solana).
	require.NoError(t, svc.EnsurePool(context.Background()))
	stHD, err := svc.PoolStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(50), stHD.Free[FamilyEVM])
	require.Equal(t, int64(50), stHD.Free[FamilySolana])

	// Enable CREATE2 forwarder mode: PoolStatus for EVM MUST report forwarder free count (initially 0), not 50 HD EOA!
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-pool-status"))
	svc.SetForwarderProvider(func() (*ForwarderPoolSpec, error) {
		return &ForwarderPoolSpec{Hub: hub.Hex(), InitCodeHash: initHash.Hex()}, nil
	})
	stBeforeTopUp, err := svc.PoolStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(0), stBeforeTopUp.Free[FamilyEVM])
	require.Equal(t, int64(50), stBeforeTopUp.Free[FamilySolana])

	// Assign one forwarder user -> tops up 50 forwarder rows, assigns 1 -> 49 free forwarder EVM rows.
	_, err = svc.GetOrAssign(context.Background(), 99, FamilyEVM)
	require.NoError(t, err)
	stAfterAssign, err := svc.PoolStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(49), stAfterAssign.Free[FamilyEVM])
	require.Equal(t, int64(50), stAfterAssign.Free[FamilySolana])
}

func TestTopUpCountInvokesAfterPoolTopUpAfterRelease(t *testing.T) {
	store := newFakeForwarderStore()
	svc := NewService(store, &fakeDeriver{})
	afterCalls := 0
	svc.SetAfterPoolTopUp(func(ctx context.Context) error {
		afterCalls++
		// Must not hold poolMu (calling PoolStatus / re-entering service works cleanly).
		st, err := svc.PoolStatus(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(5), st.Free[FamilyEVM])
		require.Equal(t, int64(5), st.Free[FamilySolana])
		return nil
	})
	require.NoError(t, svc.TopUpBy(context.Background(), 5))
	require.Equal(t, 1, afterCalls)
}
