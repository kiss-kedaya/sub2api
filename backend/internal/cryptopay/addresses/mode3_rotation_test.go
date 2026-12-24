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

type fakeRotatingForwarderStore struct {
	*fakeForwarderStore
	legacyHistory []Assignment
}

func newFakeRotatingForwarderStore() *fakeRotatingForwarderStore {
	return &fakeRotatingForwarderStore{
		fakeForwarderStore: newFakeForwarderStore(),
	}
}

func (f *fakeRotatingForwarderStore) RotateHDEOAAssignmentToForwarder(_ context.Context, userID int64, hub, initCodeHash string) (*Assignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("%d/%s", userID, FamilyEVM)
	existing, hasExisting := f.assignments[key]
	if hasExisting {
		if existing.Status != AddressStatusActive || existing.AddressKind == AddressKindCreate2Forwarder {
			cp := existing
			return &cp, nil
		}
	}
	for _, e := range f.forwarderRows {
		if f.assigned[e.Index] {
			continue
		}
		if !strings.EqualFold(e.Hub, hub) || !strings.EqualFold(e.InitCodeHash, initCodeHash) {
			continue
		}
		f.assigned[e.Index] = true
		if hasExisting {
			existing.Status = AddressStatusLegacy
			f.legacyHistory = append(f.legacyHistory, existing)
		}
		a := Assignment{
			ID:                    2000 + e.Index,
			UserID:                userID,
			Family:                FamilyEVM,
			Address:               e.Address,
			DerivationIndex:       e.Index,
			Status:                AddressStatusActive,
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

func TestIsCreditableStatus(t *testing.T) {
	require.True(t, IsCreditableStatus(AddressStatusActive))
	require.True(t, IsCreditableStatus(AddressStatusLegacy))
	require.False(t, IsCreditableStatus(AddressStatusDisabled))
	require.False(t, IsCreditableStatus("pool"))
	require.False(t, IsCreditableStatus(""))
}

func TestServiceGetOrAssignAutoRotatesActiveHDEOAToForwarderAndPreservesDisabled(t *testing.T) {
	store := newFakeRotatingForwarderStore()
	deriver := &fakeDeriver{}
	svc := NewService(store, deriver)

	// 1. User 10 and User 11 receive Mode 1 HD EOA addresses before Mode 3 is enabled.
	u10Legacy, err := svc.GetOrAssign(context.Background(), 10, FamilyEVM, FamilySolana)
	require.NoError(t, err)
	u11Legacy, err := svc.GetOrAssign(context.Background(), 11, FamilyEVM)
	require.NoError(t, err)
	require.NotEmpty(t, u10Legacy[FamilyEVM])
	require.NotEmpty(t, u11Legacy[FamilyEVM])

	// Admin disables User 11's EVM address.
	u11Row, err := store.ExistingAssignment(context.Background(), 11, FamilyEVM)
	require.NoError(t, err)
	require.NoError(t, svc.SetStatus(context.Background(), u11Row.ID, AddressStatusDisabled))

	// 2. Enable Mode 3 with nil deriver (Shamir vault locked), first with AutoRotateLegacy=false (rolling upgrade safety).
	hub := common.HexToAddress("0x5B5EeCC35819521A34958c7E44f36430e86FF774")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-v2"))
	svc.SetDeriver(nil)
	autoRotate := false
	svc.SetForwarderProvider(func() (*ForwarderPoolSpec, error) {
		return &ForwarderPoolSpec{Hub: hub.Hex(), InitCodeHash: initHash.Hex(), AutoRotateLegacy: autoRotate}, nil
	})

	// While AutoRotateLegacy=false (canary/rolling deploy), existing user 10 stays on Mode 1.
	u10DuringCanary, err := svc.GetOrAssign(context.Background(), 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, u10Legacy[FamilyEVM], u10DuringCanary[FamilyEVM])
	require.Empty(t, store.legacyHistory)

	// 3. Flip AutoRotateLegacy=true once all nodes are upgraded -> User 10 seamlessly rotates to Mode 3 without calling deriver.
	autoRotate = true
	u10Mode3, err := svc.GetOrAssign(context.Background(), 10, FamilyEVM, FamilySolana)
	require.NoError(t, err)
	require.NotEqual(t, u10Legacy[FamilyEVM], u10Mode3[FamilyEVM])
	require.Equal(t, u10Legacy[FamilySolana], u10Mode3[FamilySolana], "Solana address must remain untouched")
	require.Equal(t, 1, deriver.calls, "Mode 3 rotation must never touch Shamir HD deriver")
	require.Len(t, store.legacyHistory, 1)
	require.Equal(t, u10Legacy[FamilyEVM], store.legacyHistory[0].Address)
	require.Equal(t, AddressStatusLegacy, store.legacyHistory[0].Status)

	activeRow, err := store.ExistingAssignment(context.Background(), 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, AddressKindCreate2Forwarder, activeRow.AddressKind)
	wantSalt := forwarder.SaltFromIndex(uint64(activeRow.DerivationIndex))
	wantAddr := forwarder.PredictDepositAddress(hub, wantSalt, initHash)
	require.True(t, strings.EqualFold(wantAddr.Hex(), u10Mode3[FamilyEVM]))

	// Idempotent on second call (never allocates a second Mode 3 address).
	u10Second, err := svc.GetOrAssign(context.Background(), 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, u10Mode3[FamilyEVM], u10Second[FamilyEVM])
	require.Len(t, store.legacyHistory, 1)

	// 4. Admin-disabled User 11 MUST stay disabled and NEVER auto-rotate.
	_, err = svc.GetOrAssign(context.Background(), 11, FamilyEVM)
	require.Error(t, err)
	require.Contains(t, err.Error(), "disabled")
	require.Len(t, store.legacyHistory, 1)
}

func TestRepoRotateHDEOAAssignmentToForwarderSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	hub := "0x5b5eecc35819521a34958c7e44f36430e86ff774"
	initHash := "0x2443c97eef8fad8cc9fc65067ef038cc6f0c2480787313b4d0f78921eef4983c"
	salt := forwarder.SaltFromIndex(7001).Hex()

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(int64(42), FamilyEVM).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM deposit_addresses d`).WithArgs(int64(42), FamilyEVM).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "chain", "address", "derivation_index", "status",
			"address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash",
		}).AddRow(101, 42, "evm", "0xoldhd", 10, "active", AddressKindHDEOA, "", "", ""))
	mock.ExpectQuery(`FROM crypto_address_pool`).WithArgs(hub, initHash).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "derivation_index", "address", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash",
		}).AddRow(9001, 7001, "0xnewfwd", salt, hub, initHash))
	mock.ExpectExec(`UPDATE deposit_addresses\s+SET status = \$1\s+WHERE id = \$2 AND status = \$3`).
		WithArgs(AddressStatusLegacy, int64(101), AddressStatusActive).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO deposit_addresses`).WithArgs(int64(42), FamilyEVM, "0xnewfwd", int64(7001)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(555))
	mock.ExpectExec(`UPDATE crypto_address_pool`).WithArgs(int64(42), int64(9001)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	got, err := NewRepo(db).RotateHDEOAAssignmentToForwarder(context.Background(), 42, hub, initHash)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, int64(555), got.ID)
	require.Equal(t, "0xnewfwd", got.Address)
	require.Equal(t, AddressStatusActive, got.Status)
	require.Equal(t, AddressKindCreate2Forwarder, got.AddressKind)
	require.NoError(t, mock.ExpectationsWereMet())
}
