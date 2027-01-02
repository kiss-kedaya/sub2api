package addresses

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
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
	topUpBatches  int
}

func newFakeRotatingForwarderStore() *fakeRotatingForwarderStore {
	return &fakeRotatingForwarderStore{
		fakeForwarderStore: newFakeForwarderStore(),
	}
}

func (f *fakeRotatingForwarderStore) InsertForwarderPoolBatch(ctx context.Context, entries []ForwarderPoolEntry) error {
	f.mu.Lock()
	f.topUpBatches++
	f.mu.Unlock()
	return f.fakeForwarderStore.InsertForwarderPoolBatch(ctx, entries)
}

func (f *fakeRotatingForwarderStore) ListByUser(_ context.Context, userID int64) ([]Assignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Assignment
	for _, a := range f.legacyHistory {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	for _, a := range f.assignments {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeRotatingForwarderStore) ActiveAddresses(_ context.Context, family string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.legacyHistory {
		if a.Family == family {
			out = append(out, a.Address)
		}
	}
	for _, a := range f.assignments {
		if a.Family == family {
			out = append(out, a.Address)
		}
	}
	return out, nil
}

func (f *fakeRotatingForwarderStore) LookupByFamily(_ context.Context, family, address string) (*Assignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	match := func(a Assignment) bool {
		if a.Family != family {
			return false
		}
		if family == FamilySolana {
			return a.Address == address
		}
		return strings.EqualFold(a.Address, address)
	}
	for _, a := range f.assignments {
		if match(a) {
			cp := a
			return &cp, nil
		}
	}
	for _, a := range f.legacyHistory {
		if match(a) {
			cp := a
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeRotatingForwarderStore) RotateHDEOAAssignmentToForwarder(_ context.Context, userID int64, hub, initCodeHash string) (*Assignment, error) {
	hub = strings.TrimSpace(hub)
	initCodeHash = strings.TrimSpace(initCodeHash)
	if hub == "" || initCodeHash == "" {
		return nil, fmt.Errorf("rotate forwarder assignment: hub and init_code_hash are required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("%d/%s", userID, FamilyEVM)
	existing, hasExisting := f.assignments[key]
	if hasExisting {
		if existing.Status != AddressStatusActive || assignmentMatchesForwarder(&existing, hub, initCodeHash) {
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

func TestServiceTriGenerationRotationMode1ToV1ToV2AndDisabledProtection(t *testing.T) {
	store := newFakeRotatingForwarderStore()
	deriver := &fakeDeriver{}
	svc := NewService(store, deriver)
	ctx := context.Background()

	// 1. User 10 and User 11 receive Mode 1 HD EOA addresses.
	u10Mode1, err := svc.GetOrAssign(ctx, 10, FamilyEVM, FamilySolana)
	require.NoError(t, err)
	_, err = svc.GetOrAssign(ctx, 11, FamilyEVM)
	require.NoError(t, err)
	u11Row, err := store.ExistingAssignment(ctx, 11, FamilyEVM)
	require.NoError(t, err)
	require.NoError(t, svc.SetStatus(ctx, u11Row.ID, AddressStatusDisabled))

	// 2. Enable Mode 3 v1 with AutoRotateLegacy=true; Vault deriver locked (nil).
	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hashV1 := crypto.Keccak256Hash([]byte("kedaya-receiver-v1"))
	hubV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	hashV2 := crypto.Keccak256Hash([]byte("kedaya-receiver-v2"))
	hashV2b := crypto.Keccak256Hash([]byte("kedaya-receiver-v2b"))

	svc.SetDeriver(nil)
	var curSpec *ForwarderPoolSpec
	svc.SetForwarderProvider(func() (*ForwarderPoolSpec, error) {
		return curSpec, nil
	})

	curSpec = &ForwarderPoolSpec{Hub: hubV1.Hex(), InitCodeHash: hashV1.Hex(), AutoRotateLegacy: true}
	u10V1, err := svc.GetOrAssign(ctx, 10, FamilyEVM, FamilySolana)
	require.NoError(t, err)
	require.NotEqual(t, u10Mode1[FamilyEVM], u10V1[FamilyEVM])
	require.Equal(t, u10Mode1[FamilySolana], u10V1[FamilySolana])

	// User 12 receives Mode 3 v1 directly, then admin disables User 12.
	_, err = svc.GetOrAssign(ctx, 12, FamilyEVM)
	require.NoError(t, err)
	u12Row, err := store.ExistingAssignment(ctx, 12, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, AddressKindCreate2Forwarder, u12Row.AddressKind)
	require.NoError(t, svc.SetStatus(ctx, u12Row.ID, AddressStatusDisabled))

	// 3. Upgrade active hub to Mode 3 v2 with AutoRotateLegacy=false first -> User 10 stays on v1.
	curSpec = &ForwarderPoolSpec{Hub: hubV2.Hex(), InitCodeHash: hashV2.Hex(), AutoRotateLegacy: false}
	u10StillV1, err := svc.GetOrAssign(ctx, 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, u10V1[FamilyEVM], u10StillV1[FamilyEVM])

	// 4. Flip AutoRotateLegacy=true -> User 10 seamlessly rotates Mode 3 v1 -> Mode 3 v2!
	curSpec = &ForwarderPoolSpec{Hub: hubV2.Hex(), InitCodeHash: hashV2.Hex(), AutoRotateLegacy: true}
	u10V2, err := svc.GetOrAssign(ctx, 10, FamilyEVM, FamilySolana)
	require.NoError(t, err)
	require.Len(t, u10V2, 2)
	require.NotEqual(t, u10Mode1[FamilyEVM], u10V2[FamilyEVM])
	require.NotEqual(t, u10V1[FamilyEVM], u10V2[FamilyEVM])
	require.Equal(t, u10Mode1[FamilySolana], u10V2[FamilySolana])
	require.Equal(t, 1, deriver.calls, "Mode 3 v1->v2 rotation must never touch HD deriver")

	// Verify active v2 derivation and idempotency.
	activeV2, err := store.ExistingAssignment(ctx, 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, AddressStatusActive, activeV2.Status)
	require.Equal(t, AddressKindCreate2Forwarder, activeV2.AddressKind)
	require.True(t, strings.EqualFold(hubV2.Hex(), activeV2.ForwarderHub))
	require.True(t, strings.EqualFold(hashV2.Hex(), activeV2.ForwarderInitCodeHash))
	wantV2 := forwarder.PredictDepositAddress(hubV2, forwarder.SaltFromIndex(uint64(activeV2.DerivationIndex)), hashV2)
	require.True(t, strings.EqualFold(wantV2.Hex(), u10V2[FamilyEVM]))

	// Idempotent call on v2 must NOT rotate again or create extra legacy rows.
	u10V2Again, err := svc.GetOrAssign(ctx, 10, FamilyEVM)
	require.NoError(t, err)
	require.Equal(t, u10V2[FamilyEVM], u10V2Again[FamilyEVM])

	// Verify tri-generation retention: Mode 1 legacy + Mode 3 v1 legacy + Mode 3 v2 active.
	allU10, err := svc.ListByUser(ctx, 10)
	require.NoError(t, err)
	var evmRows []Assignment
	for _, r := range allU10 {
		if r.Family == FamilyEVM {
			evmRows = append(evmRows, r)
		}
	}
	require.Len(t, evmRows, 3)
	statusByAddr := map[string]string{}
	for _, r := range evmRows {
		statusByAddr[strings.ToLower(r.Address)] = r.Status
	}
	require.Equal(t, AddressStatusLegacy, statusByAddr[strings.ToLower(u10Mode1[FamilyEVM])])
	require.Equal(t, AddressStatusLegacy, statusByAddr[strings.ToLower(u10V1[FamilyEVM])])
	require.Equal(t, AddressStatusActive, statusByAddr[strings.ToLower(u10V2[FamilyEVM])])

	// All 3 EVM addresses remain watched & auto-creditable.
	watched, err := svc.ActiveAddresses(ctx, FamilyEVM)
	require.NoError(t, err)
	for _, addr := range []string{u10Mode1[FamilyEVM], u10V1[FamilyEVM], u10V2[FamilyEVM]} {
		require.Contains(t, watched, addr)
		looked, lookErr := svc.LookupAny(ctx, FamilyEVM, addr)
		require.NoError(t, lookErr)
		require.NotNil(t, looked)
		require.Equal(t, int64(10), looked.UserID)
		require.True(t, IsCreditableStatus(looked.Status))
	}

	// Admin-disabled Mode 1 (User 11) and Mode 3 v1 (User 12) MUST NEVER rotate.
	_, err = svc.GetOrAssign(ctx, 11, FamilyEVM)
	require.ErrorContains(t, err, "disabled")
	_, err = svc.GetOrAssign(ctx, 12, FamilyEVM)
	require.ErrorContains(t, err, "disabled")

	// Same hub with a different initCodeHash MUST also trigger rotation when AutoRotateLegacy=true.
	curSpec = &ForwarderPoolSpec{Hub: hubV2.Hex(), InitCodeHash: hashV2b.Hex(), AutoRotateLegacy: true}
	u10V2b, err := svc.GetOrAssign(ctx, 10, FamilyEVM)
	require.NoError(t, err)
	require.NotEqual(t, u10V2[FamilyEVM], u10V2b[FamilyEVM])
	activeV2b, err := store.ExistingAssignment(ctx, 10, FamilyEVM)
	require.NoError(t, err)
	require.True(t, strings.EqualFold(hashV2b.Hex(), activeV2b.ForwarderInitCodeHash))
}

func TestServiceConcurrent20GoroutinesV1ToV2Rotation(t *testing.T) {
	store := newFakeRotatingForwarderStore()
	deriver := &fakeDeriver{}
	svc := NewService(store, deriver)
	ctx := context.Background()

	// Seed User 77 on Mode 1 -> Mode 3 v1.
	u77Mode1, err := svc.GetOrAssign(ctx, 77, FamilyEVM)
	require.NoError(t, err)

	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hashV1 := crypto.Keccak256Hash([]byte("kedaya-conc-v1"))
	hubV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	hashV2 := crypto.Keccak256Hash([]byte("kedaya-conc-v2"))

	var specMu sync.RWMutex
	curSpec := &ForwarderPoolSpec{Hub: hubV1.Hex(), InitCodeHash: hashV1.Hex(), AutoRotateLegacy: true}
	svc.SetDeriver(nil)
	svc.SetForwarderProvider(func() (*ForwarderPoolSpec, error) {
		specMu.RLock()
		defer specMu.RUnlock()
		return curSpec, nil
	})

	u77V1, err := svc.GetOrAssign(ctx, 77, FamilyEVM)
	require.NoError(t, err)
	require.NotEqual(t, u77Mode1[FamilyEVM], u77V1[FamilyEVM])
	batchesBeforeV2 := store.topUpBatches

	// Switch to Mode 3 v2 with EMPTY v2 pool and hammer with 20 concurrent GetOrAssign calls.
	specMu.Lock()
	curSpec = &ForwarderPoolSpec{Hub: hubV2.Hex(), InitCodeHash: hashV2.Hex(), AutoRotateLegacy: true}
	specMu.Unlock()

	const workers = 20
	results := make([]string, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			addrs, callErr := svc.GetOrAssign(ctx, 77, FamilyEVM)
			errs[idx] = callErr
			if callErr == nil {
				results[idx] = addrs[FamilyEVM]
			}
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 0; i < workers; i++ {
		require.NoError(t, errs[i], "worker %d failed", i)
		require.Equal(t, results[0], results[i], "all 20 goroutines must observe the exact same single active v2 address")
	}
	require.NotEqual(t, u77Mode1[FamilyEVM], results[0])
	require.NotEqual(t, u77V1[FamilyEVM], results[0])

	// Exactly 2 legacy rows (Mode 1 + Mode 3 v1) and 1 active v2 row; only 1 v2 pool batch inserted.
	require.Len(t, store.legacyHistory, 2)
	require.Equal(t, AddressStatusLegacy, store.legacyHistory[0].Status)
	require.Equal(t, AddressStatusLegacy, store.legacyHistory[1].Status)
	require.Equal(t, batchesBeforeV2+1, store.topUpBatches, "concurrent rotation on empty v2 pool must top up only once")

	freeV2, err := store.FreeForwarderPoolCount(ctx, hubV2.Hex(), hashV2.Hex())
	require.NoError(t, err)
	require.Equal(t, int64(svc.topUpBatch-1), freeV2, "only 1 v2 pool row should be consumed")
}

func TestRepoRotateMode3V1ToV2AndIdempotentSQL(t *testing.T) {
	hubV1 := "0x1111111111111111111111111111111111111111"
	hashV1 := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	saltV1 := forwarder.SaltFromIndex(7001).Hex()
	hubV2 := "0x2222222222222222222222222222222222222222"
	hashV2 := "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	saltV2 := forwarder.SaltFromIndex(8001).Hex()

	t.Run("rotates active v1 forwarder to v2 and demotes v1 to legacy", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(int64(42), FamilyEVM).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_addresses d`).WithArgs(int64(42), FamilyEVM).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "chain", "address", "derivation_index", "status",
				"address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash",
			}).AddRow(201, 42, "evm", "0xoldv1", 7001, "active", AddressKindCreate2Forwarder, saltV1, hubV1, hashV1))
		mock.ExpectQuery(`FROM crypto_address_pool`).WithArgs(hubV2, hashV2).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "derivation_index", "address", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash",
			}).AddRow(9501, 8001, "0xnewv2", saltV2, hubV2, hashV2))
		mock.ExpectExec(`UPDATE deposit_addresses\s+SET status = \$1\s+WHERE id = \$2 AND status = \$3`).
			WithArgs(AddressStatusLegacy, int64(201), AddressStatusActive).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`INSERT INTO deposit_addresses`).WithArgs(int64(42), FamilyEVM, "0xnewv2", int64(8001)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(666))
		mock.ExpectExec(`UPDATE crypto_address_pool`).WithArgs(int64(42), int64(9501)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := NewRepo(db).RotateHDEOAAssignmentToForwarder(context.Background(), 42, hubV2, hashV2)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, int64(666), got.ID)
		require.Equal(t, "0xnewv2", got.Address)
		require.Equal(t, AddressStatusActive, got.Status)
		require.Equal(t, hubV2, got.ForwarderHub)
		require.Equal(t, hashV2, got.ForwarderInitCodeHash)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("idempotent no-op when active row already matches v2 (case-insensitive)", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(int64(42), FamilyEVM).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_addresses d`).WithArgs(int64(42), FamilyEVM).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "chain", "address", "derivation_index", "status",
				"address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash",
			}).AddRow(666, 42, "evm", "0xnewv2", 8001, "active", AddressKindCreate2Forwarder, saltV2, strings.ToUpper(hubV2), strings.ToUpper(hashV2)))
		mock.ExpectRollback()

		got, err := NewRepo(db).RotateHDEOAAssignmentToForwarder(context.Background(), 42, hubV2, hashV2)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, int64(666), got.ID)
		require.Equal(t, "0xnewv2", got.Address)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("disabled row is never rotated", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(int64(99), FamilyEVM).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_addresses d`).WithArgs(int64(99), FamilyEVM).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "chain", "address", "derivation_index", "status",
				"address_kind", "forwarder_salt", "forwarder_hub", "forwarder_init_code_hash",
			}).AddRow(301, 99, "evm", "0xdisabledv1", 7005, AddressStatusDisabled, AddressKindCreate2Forwarder, saltV1, hubV1, hashV1))
		mock.ExpectRollback()

		got, err := NewRepo(db).RotateHDEOAAssignmentToForwarder(context.Background(), 99, hubV2, hashV2)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, AddressStatusDisabled, got.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects empty hub or init_code_hash fail-closed", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		_, err = NewRepo(db).RotateHDEOAAssignmentToForwarder(context.Background(), 42, "", hashV2)
		require.Error(t, err)
		_, err = NewRepo(db).RotateHDEOAAssignmentToForwarder(context.Background(), 42, hubV2, "")
		require.Error(t, err)
	})
}

func TestRepoAdminListIncludesAddressKindAndForwarderHubSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	hubV2 := "0x2222222222222222222222222222222222222222"
	hubV1 := "0x1111111111111111111111111111111111111111"

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM deposit_addresses a`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))
	mock.ExpectQuery(`(?s)SELECT a\.id, a\.user_id, a\.chain, a\.address, a\.status,\s+COALESCE\(p\.address_kind, 'hd_eoa'\),\s+LOWER\(COALESCE\(p\.forwarder_hub, ''\)\).*LEFT JOIN crypto_address_pool p`).
		WithArgs(int64(42), 50, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "chain", "address", "status",
			"address_kind", "forwarder_hub",
			"has_active_sibling", "credited_total", "swept_total", "deposit_count",
		}).
			AddRow(300, 42, "evm", "0xv2addr", "active", AddressKindCreate2Forwarder, hubV2, false, 100.0, 100.0, 2).
			AddRow(200, 42, "evm", "0xv1addr", "legacy", AddressKindCreate2Forwarder, hubV1, true, 50.0, 50.0, 1).
			AddRow(100, 42, "evm", "0xhdaddr", "legacy", AddressKindHDEOA, "", true, 25.0, 25.0, 1))

	rows, total, err := NewRepo(db).AdminList(context.Background(), 42, "", 50, 0, "id", "desc")
	require.NoError(t, err)
	require.Equal(t, int64(3), total)
	require.Len(t, rows, 3)

	require.Equal(t, AddressKindCreate2Forwarder, rows[0].AddressKind)
	require.Equal(t, hubV2, rows[0].ForwarderHub)
	require.Equal(t, AddressKindCreate2Forwarder, rows[1].AddressKind)
	require.Equal(t, hubV1, rows[1].ForwarderHub)
	require.Equal(t, AddressKindHDEOA, rows[2].AddressKind)
	require.Empty(t, rows[2].ForwarderHub)

	rawHD, err := json.Marshal(rows[2])
	require.NoError(t, err)
	require.Contains(t, string(rawHD), `"address_kind":"hd_eoa"`)
	require.NotContains(t, string(rawHD), `"forwarder_hub"`)

	rawV2, err := json.Marshal(rows[0])
	require.NoError(t, err)
	require.Contains(t, string(rawV2), `"address_kind":"create2_forwarder"`)
	require.Contains(t, string(rawV2), `"forwarder_hub":"`+hubV2+`"`)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRepoAdminListAndSummaryUseEquiJoinSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Verify both AdminList and AdminSummary avoid OR join predicates so
	// PostgreSQL can execute Hash Left Joins instead of O(N*M) nested loops.
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM deposit_addresses a`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(`(?s)GROUP BY 1, 2\s+\) d ON d\.family = a\.chain\s+AND d\.norm_addr = \(CASE WHEN a\.chain = 'solana' THEN a\.address ELSE lower\(a\.address\) END\).*GROUP BY 1, 2\s+\) s ON s\.family = a\.chain\s+AND s\.norm_addr = \(CASE WHEN a\.chain = 'solana' THEN a\.address ELSE lower\(a\.address\) END\)`).
		WithArgs(50, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "chain", "address", "status",
			"address_kind", "forwarder_hub",
			"has_active_sibling", "credited_total", "swept_total", "deposit_count",
		}).AddRow(1, 7, "evm", "0xabc", "active", AddressKindCreate2Forwarder, "", false, 10.0, 10.0, 1))

	rows, total, err := NewRepo(db).AdminList(context.Background(), 0, "", 50, 0, "credited_total", "desc")
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\).*GROUP BY 1, 2\s+\) d ON d\.family = a\.chain\s+AND d\.norm_addr = \(CASE WHEN a\.chain = 'solana' THEN a\.address ELSE lower\(a\.address\) END\).*GROUP BY 1, 2\s+\) s ON s\.family = a\.chain\s+AND s\.norm_addr = \(CASE WHEN a\.chain = 'solana' THEN a\.address ELSE lower\(a\.address\) END\)`).
		WillReturnRows(sqlmock.NewRows([]string{"count", "cnt", "credited", "swept"}).AddRow(int64(10), int64(5), 100.5, 90.25))

	summary, err := NewRepo(db).AdminSummary(context.Background(), 0, "")
	require.NoError(t, err)
	require.Equal(t, int64(10), summary.AddressCount)
	require.Equal(t, int64(5), summary.DepositCount)
	require.InDelta(t, 100.5, summary.CreditedTotal, 1e-9)
	require.InDelta(t, 90.25, summary.SweptTotal, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}
