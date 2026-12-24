package cryptopay

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// triGenMemStore is a thread-safe in-memory addresses store implementing
// PoolStore, ForwarderPoolStore, and ForwarderRotationStore with full
// multi-row legacy history retention for tri-generation end-to-end tests.
type triGenMemStore struct {
	mu            sync.Mutex
	nextIndex     int64
	nextID        int64
	hdPool        map[string][]addresses.Assignment
	fwdPool       []addresses.ForwarderPoolEntry
	fwdAssigned   map[int64]bool
	activeByKey   map[string]addresses.Assignment // "userID/family" -> active or disabled row
	legacyHistory []addresses.Assignment
}

func newTriGenMemStore() *triGenMemStore {
	return &triGenMemStore{
		nextIndex:   1,
		nextID:      1,
		hdPool:      map[string][]addresses.Assignment{},
		fwdAssigned: map[int64]bool{},
		activeByKey: map[string]addresses.Assignment{},
	}
}

func (s *triGenMemStore) MaxDerivationIndex(context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextIndex - 1, nil
}

func (s *triGenMemStore) InsertPoolBatch(_ context.Context, family string, start int64, addrs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, addr := range addrs {
		idx := start + int64(i)
		s.hdPool[family] = append(s.hdPool[family], addresses.Assignment{
			Family:          family,
			Address:         addr,
			DerivationIndex: idx,
			AddressKind:     addresses.AddressKindHDEOA,
		})
		if idx+1 > s.nextIndex {
			s.nextIndex = idx + 1
		}
	}
	return nil
}

func (s *triGenMemStore) FreePoolCount(_ context.Context, family string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.hdPool[family])), nil
}

func (s *triGenMemStore) ExistingAssignment(_ context.Context, userID int64, family string) (*addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.activeByKey[fmt.Sprintf("%d/%s", userID, family)]; ok {
		cp := a
		return &cp, nil
	}
	return nil, nil
}

func (s *triGenMemStore) AssignFromPool(_ context.Context, userID int64, family string) (*addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := fmt.Sprintf("%d/%s", userID, family)
	if a, ok := s.activeByKey[key]; ok {
		cp := a
		return &cp, nil
	}
	if len(s.hdPool[family]) == 0 {
		return nil, nil
	}
	row := s.hdPool[family][0]
	s.hdPool[family] = s.hdPool[family][1:]
	row.ID = s.nextID
	s.nextID++
	row.UserID = userID
	row.Status = addresses.AddressStatusActive
	s.activeByKey[key] = row
	cp := row
	return &cp, nil
}

func (s *triGenMemStore) InsertForwarderPoolBatch(_ context.Context, entries []addresses.ForwarderPoolEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range entries {
		s.fwdPool = append(s.fwdPool, e)
		if e.Index+1 > s.nextIndex {
			s.nextIndex = e.Index + 1
		}
	}
	return nil
}

func (s *triGenMemStore) AssignForwarderFromPool(_ context.Context, userID int64, hub, initCodeHash string) (*addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := fmt.Sprintf("%d/%s", userID, addresses.FamilyEVM)
	if a, ok := s.activeByKey[key]; ok {
		cp := a
		return &cp, nil
	}
	for _, e := range s.fwdPool {
		if s.fwdAssigned[e.Index] || !strings.EqualFold(e.Hub, hub) || !strings.EqualFold(e.InitCodeHash, initCodeHash) {
			continue
		}
		s.fwdAssigned[e.Index] = true
		a := addresses.Assignment{
			ID:                    s.nextID,
			UserID:                userID,
			Family:                addresses.FamilyEVM,
			Address:               e.Address,
			DerivationIndex:       e.Index,
			Status:                addresses.AddressStatusActive,
			AddressKind:           addresses.AddressKindCreate2Forwarder,
			ForwarderSalt:         e.Salt,
			ForwarderHub:          e.Hub,
			ForwarderInitCodeHash: e.InitCodeHash,
		}
		s.nextID++
		s.activeByKey[key] = a
		cp := a
		return &cp, nil
	}
	return nil, nil
}

func (s *triGenMemStore) RotateHDEOAAssignmentToForwarder(_ context.Context, userID int64, hub, initCodeHash string) (*addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := fmt.Sprintf("%d/%s", userID, addresses.FamilyEVM)
	existing, hasExisting := s.activeByKey[key]
	if hasExisting {
		alreadyMatches := existing.AddressKind == addresses.AddressKindCreate2Forwarder &&
			strings.EqualFold(existing.ForwarderHub, hub) &&
			strings.EqualFold(existing.ForwarderInitCodeHash, initCodeHash)
		if existing.Status != addresses.AddressStatusActive || alreadyMatches {
			cp := existing
			return &cp, nil
		}
	}
	for _, e := range s.fwdPool {
		if s.fwdAssigned[e.Index] || !strings.EqualFold(e.Hub, hub) || !strings.EqualFold(e.InitCodeHash, initCodeHash) {
			continue
		}
		s.fwdAssigned[e.Index] = true
		if hasExisting {
			existing.Status = addresses.AddressStatusLegacy
			s.legacyHistory = append(s.legacyHistory, existing)
		}
		a := addresses.Assignment{
			ID:                    s.nextID,
			UserID:                userID,
			Family:                addresses.FamilyEVM,
			Address:               e.Address,
			DerivationIndex:       e.Index,
			Status:                addresses.AddressStatusActive,
			AddressKind:           addresses.AddressKindCreate2Forwarder,
			ForwarderSalt:         e.Salt,
			ForwarderHub:          e.Hub,
			ForwarderInitCodeHash: e.InitCodeHash,
		}
		s.nextID++
		s.activeByKey[key] = a
		cp := a
		return &cp, nil
	}
	return nil, nil
}

func (s *triGenMemStore) FreeForwarderPoolCount(_ context.Context, hub, initCodeHash string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, e := range s.fwdPool {
		if !s.fwdAssigned[e.Index] && strings.EqualFold(e.Hub, hub) && strings.EqualFold(e.InitCodeHash, initCodeHash) {
			n++
		}
	}
	return n, nil
}

func (s *triGenMemStore) CountEVMByKind(context.Context) (int64, int64, error) {
	return 0, 0, nil
}

func (s *triGenMemStore) LookupAddressKind(_ context.Context, _ string, address string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.fwdPool {
		if strings.EqualFold(e.Address, address) {
			return addresses.AddressKindCreate2Forwarder, nil
		}
	}
	return addresses.AddressKindHDEOA, nil
}

func (s *triGenMemStore) ListByUser(_ context.Context, userID int64) ([]addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []addresses.Assignment
	for _, a := range s.legacyHistory {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	for _, a := range s.activeByKey {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *triGenMemStore) SetStatus(_ context.Context, id int64, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.activeByKey {
		if a.ID == id {
			a.Status = status
			s.activeByKey[k] = a
			return nil
		}
	}
	return nil
}

func (s *triGenMemStore) ActiveAddresses(_ context.Context, family string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, a := range s.legacyHistory {
		if a.Family == family {
			out = append(out, a.Address)
		}
	}
	for _, a := range s.activeByKey {
		if a.Family == family {
			out = append(out, a.Address)
		}
	}
	return out, nil
}

func (s *triGenMemStore) LookupByFamily(_ context.Context, family, address string) (*addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	match := func(a addresses.Assignment) bool {
		if a.Family != family {
			return false
		}
		if family == addresses.FamilySolana {
			return a.Address == address
		}
		return strings.EqualFold(a.Address, address)
	}
	for _, a := range s.activeByKey {
		if match(a) {
			cp := a
			return &cp, nil
		}
	}
	for _, a := range s.legacyHistory {
		if match(a) {
			cp := a
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *triGenMemStore) AdminList(context.Context, int64, string, int, int, string, string) ([]addresses.AdminRow, int64, error) {
	return nil, 0, nil
}

func (s *triGenMemStore) AdminSummary(context.Context, int64, string) (*addresses.AdminSummary, error) {
	return &addresses.AdminSummary{}, nil
}

type triGenDeriver struct{}

func (triGenDeriver) Derive(_ context.Context, start, count uint32) ([]addresses.Derived, error) {
	out := make([]addresses.Derived, 0, count)
	for i := uint32(0); i < count; i++ {
		idx := start + i
		out = append(out, addresses.Derived{
			Index:  int64(idx),
			EVM:    fmt.Sprintf("0x%040x", idx+0x1000),
			Solana: fmt.Sprintf("sol%08d", idx),
		})
	}
	return out, nil
}

func TestTriGenerationMode1V1V2EndToEndCreditVerifyTxValidatorAndOutflow(t *testing.T) {
	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasuryV1 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	hashV1 := crypto.Keccak256Hash([]byte("kedaya-e2e-trigen-v1"))

	hubV2 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	treasuryV2 := common.HexToAddress("0x4444444444444444444444444444444444444444")
	hashV2 := crypto.Keccak256Hash([]byte("kedaya-e2e-trigen-v2"))
	attacker := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	token := "0x55d398326f99059ff775485246999027b3197955"
	txHash := "0x" + strings.Repeat("cc", 32)

	store := newTriGenMemStore()
	addrSvc := addresses.NewService(store, triGenDeriver{})
	ctx := t.Context()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	svc := &Service{
		db:        db,
		addresses: addrSvc,
	}
	addrSvc.SetForwarderProvider(svc.forwarderPoolSpec)

	// 1. Mode 1: User 42 receives HD EOA; User 43 receives HD EOA and is admin-disabled.
	svc.mu.Lock()
	svc.config = DefaultCryptoConfig()
	svc.mu.Unlock()

	u42Mode1, err := addrSvc.GetOrAssign(ctx, 42, addresses.FamilyEVM)
	require.NoError(t, err)
	u43Disabled, err := addrSvc.GetOrAssign(ctx, 43, addresses.FamilyEVM)
	require.NoError(t, err)
	u43Row, err := store.ExistingAssignment(ctx, 43, addresses.FamilyEVM)
	require.NoError(t, err)
	require.NoError(t, addrSvc.SetStatus(ctx, u43Row.ID, addresses.AddressStatusDisabled))

	// 2. Upgrade to Mode 3 v1 with AutoRotateLegacy=true -> User 42 rotates Mode 1 -> v1.
	autoRot := true
	cfgV1, err := NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:          true,
			AutoRotateLegacy: &autoRot,
			Treasury:         treasuryV1.Hex(),
			InitCodeHash:     hashV1.Hex(),
			HubAddresses:     map[string]string{ChainBSC: hubV1.Hex()},
		},
	})
	require.NoError(t, err)
	svc.mu.Lock()
	svc.config = cfgV1
	svc.refreshForwarderValidator(cfgV1)
	svc.mu.Unlock()
	addrSvc.SetDeriver(nil)

	u42V1, err := addrSvc.GetOrAssign(ctx, 42, addresses.FamilyEVM)
	require.NoError(t, err)
	require.NotEqual(t, u42Mode1[addresses.FamilyEVM], u42V1[addresses.FamilyEVM])

	// 3. Upgrade to Mode 3 v2 with v1 moved into RetiredHubs and hammer with 20 concurrent GetOrAssign calls.
	cfgV2, err := NormalizeConfig(CryptoConfig{
		Chains: []string{ChainBSC},
		EVMForwarder: &EVMForwarderConfig{
			Enabled:          true,
			AutoRotateLegacy: &autoRot,
			Treasury:         treasuryV2.Hex(),
			InitCodeHash:     hashV2.Hex(),
			HubAddresses:     map[string]string{ChainBSC: hubV2.Hex()},
			RetiredHubs: []RetiredForwarderHub{{
				Treasury:     treasuryV1.Hex(),
				InitCodeHash: hashV1.Hex(),
				HubAddresses: map[string]string{ChainBSC: hubV1.Hex()},
			}},
		},
	})
	require.NoError(t, err)
	svc.mu.Lock()
	svc.config = cfgV2
	svc.refreshForwarderValidator(cfgV2)
	svc.mu.Unlock()

	const goroutines = 20
	gotV2 := make([]string, goroutines)
	errs := make([]error, goroutines)
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-gate
			addrs, callErr := addrSvc.GetOrAssign(ctx, 42, addresses.FamilyEVM)
			errs[idx] = callErr
			if callErr == nil {
				gotV2[idx] = addrs[addresses.FamilyEVM]
			}
		}(i)
	}
	close(gate)
	wg.Wait()
	for i := 0; i < goroutines; i++ {
		require.NoError(t, errs[i])
		require.Equal(t, gotV2[0], gotV2[i])
	}

	mode1Addr := u42Mode1[addresses.FamilyEVM]
	v1Addr := u42V1[addresses.FamilyEVM]
	v2Addr := gotV2[0]
	require.NotEqual(t, mode1Addr, v1Addr)
	require.NotEqual(t, v1Addr, v2Addr)
	require.NotEqual(t, mode1Addr, v2Addr)

	// 4. Scanner / Ledger addressResolver auto-credits ALL 3 generations for User 42,
	//    while disabled User 43 resolves to (userID=0, ours=true) for manual reconciliation.
	resolver := newAddressResolver(addrSvc)
	for _, addr := range []string{mode1Addr, v1Addr, v2Addr} {
		uid, ours, resErr := resolver.ResolveDeposit(ctx, ChainBSC, addr)
		require.NoError(t, resErr)
		require.True(t, ours)
		require.Equal(t, int64(42), uid, "address %s must remain auto-creditable", addr)
	}
	uidDis, oursDis, err := resolver.ResolveDeposit(ctx, ChainBSC, u43Disabled[addresses.FamilyEVM])
	require.NoError(t, err)
	require.True(t, oursDis)
	require.Equal(t, int64(0), uidDis, "admin-disabled address must route to manual reconciliation, never auto-credit")

	// 5. verify_tx_user.go loadUserActiveEVMAddresses returns ALL 3 creditable EVM addresses for User 42.
	creditableSet, err := svc.loadUserActiveEVMAddresses(ctx, 42)
	require.NoError(t, err)
	require.Len(t, creditableSet, 3)
	require.Contains(t, creditableSet, strings.ToLower(mode1Addr))
	require.Contains(t, creditableSet, strings.ToLower(v1Addr))
	require.Contains(t, creditableSet, strings.ToLower(v2Addr))

	// 6. wallet/security forwarder validator accepts BOTH retired v1 and active v2, rejects forged.
	allRows, err := addrSvc.ListByUser(ctx, 42)
	require.NoError(t, err)
	var v1Row, v2Row addresses.Assignment
	for _, r := range allRows {
		if strings.EqualFold(r.Address, v1Addr) {
			v1Row = r
		}
		if strings.EqualFold(r.Address, v2Addr) {
			v2Row = r
		}
	}
	require.True(t, svc.validateForwarderAddress(v1Row.DerivationIndex, v1Addr), "retired v1 address must pass forwarder derivation validation")
	require.True(t, svc.validateForwarderAddress(v2Row.DerivationIndex, v2Addr), "active v2 address must pass forwarder derivation validation")
	require.False(t, svc.validateForwarderAddress(v2Row.DerivationIndex, attacker.Hex()), "forged v2 address must fail closed")

	// 7. authorizeForwarderOutflow accepts authorized sweeps on BOTH active v2 (-> treasuryV2)
	//    and retired v1 (-> treasuryV1) while locking on unauthorized destination!
	expectPool := func(addr string, idx int64, kind, salt, hub, initHash string) {
		mock.ExpectQuery(`FROM crypto_address_pool`).
			WithArgs(addr).
			WillReturnRows(sqlmock.NewRows([]string{"idx", "kind", "salt", "hub", "init"}).
				AddRow(idx, kind, salt, hub, initHash))
	}
	expectPool(v2Addr, v2Row.DerivationIndex, addresses.AddressKindCreate2Forwarder, v2Row.ForwarderSalt, hubV2.Hex(), hashV2.Hex())
	isFwd, ok, err := svc.authorizeForwarderOutflow(ctx, 56, v2Addr, treasuryV2.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd && ok)

	expectPool(v1Addr, v1Row.DerivationIndex, addresses.AddressKindCreate2Forwarder, v1Row.ForwarderSalt, hubV1.Hex(), hashV1.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(ctx, 56, v1Addr, treasuryV1.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd && ok)

	expectPool(v2Addr, v2Row.DerivationIndex, addresses.AddressKindCreate2Forwarder, v2Row.ForwarderSalt, hubV2.Hex(), hashV2.Hex())
	isFwd, ok, err = svc.authorizeForwarderOutflow(ctx, 56, v2Addr, attacker.Hex(), token, txHash)
	require.NoError(t, err)
	require.True(t, isFwd)
	require.False(t, ok, "unauthorized outflow to attacker MUST be denied")

	require.NoError(t, mock.ExpectationsWereMet())
}
