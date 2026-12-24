package addresses

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/ethereum/go-ethereum/common"
)

// Deriver supplies public deposit addresses from the unlocked local wallet.
type Deriver interface {
	Derive(ctx context.Context, start, count uint32) ([]Derived, error)
}

// PoolStore is the persistence surface the service needs; *Repo implements
// it and tests substitute an in-memory fake.
type PoolStore interface {
	MaxDerivationIndex(ctx context.Context) (int64, error)
	InsertPoolBatch(ctx context.Context, family string, start int64, addresses []string) error
	FreePoolCount(ctx context.Context, family string) (int64, error)
	ExistingAssignment(ctx context.Context, userID int64, family string) (*Assignment, error)
	AssignFromPool(ctx context.Context, userID int64, family string) (*Assignment, error)
	ListByUser(ctx context.Context, userID int64) ([]Assignment, error)
	SetStatus(ctx context.Context, id int64, status string) error
	ActiveAddresses(ctx context.Context, family string) ([]string, error)
	LookupByFamily(ctx context.Context, family, address string) (*Assignment, error)
	AdminList(ctx context.Context, userID int64, family string, limit, offset int, sortBy, sortDir string) ([]AdminRow, int64, error)
	AdminSummary(ctx context.Context, userID int64, family string) (*AdminSummary, error)
}

// ForwarderPoolStore is an optional extension of PoolStore implemented by *Repo
// for deterministic CREATE2 forwarder EVM addresses. Existing PoolStore test
// fakes remain 100% compatible without implementing it.
type ForwarderPoolStore interface {
	InsertForwarderPoolBatch(ctx context.Context, entries []ForwarderPoolEntry) error
	AssignForwarderFromPool(ctx context.Context, userID int64, hub, initCodeHash string) (*Assignment, error)
	FreeForwarderPoolCount(ctx context.Context, hub, initCodeHash string) (int64, error)
	CountEVMByKind(ctx context.Context) (hdEOA int64, forwarderCount int64, err error)
	LookupAddressKind(ctx context.Context, family, address string) (string, error)
}

// ForwarderRotationStore is an optional extension of ForwarderPoolStore
// implemented by *Repo to seamlessly upgrade existing active EVM assignments
// (Mode 1 hd_eoa or retired Mode 3 create2_forwarder on a different hub or
// init_code_hash) to the active Mode 3 (create2_forwarder) hub while preserving
// historical rows as status='legacy' for continued scanning, auto-crediting,
// and auto-sweeping.
type ForwarderRotationStore interface {
	RotateHDEOAAssignmentToForwarder(ctx context.Context, userID int64, hub, initCodeHash string) (*Assignment, error)
}

// needsForwarderRotation reports whether an existing EVM assignment should be
// rotated to spec's active CREATE2 forwarder hub/init_code_hash. It triggers
// only for active EVM rows when spec.AutoRotateLegacy is enabled and the row is
// either Mode 1 (hd_eoa) or a Mode 3 create2_forwarder bound to a different hub
// or init_code_hash. Admin-disabled rows and rows already matching spec return
// false.
func needsForwarderRotation(assignment *Assignment, spec *ForwarderPoolSpec) bool {
	if assignment == nil || spec == nil || !spec.AutoRotateLegacy {
		return false
	}
	if assignment.Family != FamilyEVM || assignment.Status != AddressStatusActive {
		return false
	}
	if strings.TrimSpace(spec.Hub) == "" || strings.TrimSpace(spec.InitCodeHash) == "" {
		return false
	}
	return !assignmentMatchesForwarder(assignment, spec.Hub, spec.InitCodeHash)
}

// Service coordinates pool top-up and lazy assignment.
type Service struct {
	poolMu             sync.Mutex // serialize top-up and deriver replacement
	guardMu            sync.RWMutex
	beforeAssign       func(context.Context) error
	validateAssignment func(context.Context, Assignment) error
	afterPoolTopUp     func(context.Context) error
	forwarderProvider  func() (*ForwarderPoolSpec, error)
	repo               PoolStore
	deriver            Deriver
	topUpBatch         int
	lowWatermark       int64
	// families limits which address families are assigned/returned. Defaults to
	// both; the HTTP handler narrows it to chains the scanner actually watches.
	families []string
}

// SetForwarderProvider configures a callback returning the active CREATE2
// forwarder spec for new EVM allocations. Returning (nil, nil) keeps legacy HD EOA mode.
func (s *Service) SetForwarderProvider(fn func() (*ForwarderPoolSpec, error)) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	s.forwarderProvider = fn
}

// SetAfterPoolTopUp configures a callback invoked after HD pool rows are
// derived and persisted (with poolMu released) so the wallet security snapshot
// authenticates newly derived rows while the data key is still resident.
func (s *Service) SetAfterPoolTopUp(fn func(context.Context) error) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	s.afterPoolTopUp = fn
}

func (s *Service) activeForwarderSpec() (*ForwarderPoolSpec, error) {
	s.guardMu.RLock()
	fn := s.forwarderProvider
	s.guardMu.RUnlock()
	if fn == nil {
		return nil, nil
	}
	return fn()
}

// LookupAddressKind resolves crypto_address_pool.address_kind independently of
// whether evm_forwarder is currently enabled, returning "" if the store does
// not support forwarder metadata.
func (s *Service) LookupAddressKind(ctx context.Context, family, address string) (string, error) {
	if s == nil || s.repo == nil {
		return "", nil
	}
	fs, ok := s.repo.(ForwarderPoolStore)
	if !ok {
		return "", nil
	}
	return fs.LookupAddressKind(ctx, family, address)
}

// CountEVMByKind returns EVM pool row counts split by hd_eoa and create2_forwarder.
func (s *Service) CountEVMByKind(ctx context.Context) (hdEOA int64, forwarderCount int64, err error) {
	if s == nil || s.repo == nil {
		return 0, 0, nil
	}
	fs, ok := s.repo.(ForwarderPoolStore)
	if !ok {
		return 0, 0, nil
	}
	return fs.CountEVMByKind(ctx)
}

// Guards are attached by the wallet facade, including for the direct address
// HTTP endpoint. Every assignment is checked before its public address leaves.
func (s *Service) SetSecurityGuards(before func(context.Context) error, validate func(context.Context, Assignment) error) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	s.beforeAssign, s.validateAssignment = before, validate
}

// NewService wires the address service. topUpBatch is derived per request;
// lowWatermark triggers background top-up (Phase 2 keeps it simple: top up
// synchronously when a request finds the pool empty).
func NewService(repo PoolStore, deriver Deriver) *Service {
	return &Service{
		repo:         repo,
		deriver:      deriver,
		topUpBatch:   50,
		lowWatermark: 10,
		families:     []string{FamilyEVM, FamilySolana},
	}
}

// SetFamilies narrows assignment to the families the caller can actually scan.
// Passing an empty list restores the default (both families).
func (s *Service) SetFamilies(families []string) {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	if len(families) == 0 {
		s.families = []string{FamilyEVM, FamilySolana}
		return
	}
	s.families = append([]string(nil), families...)
}

func (s *Service) familiesSnapshot() []string {
	s.guardMu.RLock()
	defer s.guardMu.RUnlock()
	if len(s.families) == 0 {
		return []string{FamilyEVM, FamilySolana}
	}
	return append([]string(nil), s.families...)
}

// GetOrAssign returns the user's addresses, assigning from the pool (with a
// synchronous top-up when empty) on first request. Idempotent.
// Optional explicit families scope this call without mutating the shared
// service singleton (avoiding SetFamilies data races across concurrent requests).
func (s *Service) GetOrAssign(ctx context.Context, userID int64, families ...string) (map[string]string, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	s.guardMu.RLock()
	before, validate := s.beforeAssign, s.validateAssignment
	s.guardMu.RUnlock()
	if before != nil {
		if err := before(ctx); err != nil {
			return nil, err
		}
	}
	targetFamilies := families
	if len(targetFamilies) == 0 {
		targetFamilies = s.familiesSnapshot()
	} else {
		dedup := make([]string, 0, len(targetFamilies))
		seen := make(map[string]struct{}, len(targetFamilies))
		for _, f := range targetFamilies {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			if _, ok := seen[f]; ok {
				continue
			}
			seen[f] = struct{}{}
			dedup = append(dedup, f)
		}
		if len(dedup) == 0 {
			targetFamilies = s.familiesSnapshot()
		} else {
			targetFamilies = dedup
		}
	}
	out := map[string]string{}
	for _, family := range targetFamilies {
		assignment, err := s.repo.ExistingAssignment(ctx, userID, family)
		if err != nil {
			return nil, err
		}
		if assignment == nil {
			if family == FamilyEVM {
				spec, specErr := s.activeForwarderSpec()
				if specErr != nil {
					return nil, specErr
				}
				if spec != nil {
					fs, ok := s.repo.(ForwarderPoolStore)
					if !ok {
						return nil, fmt.Errorf("forwarder pool storage unavailable")
					}
					assignment, err = fs.AssignForwarderFromPool(ctx, userID, spec.Hub, spec.InitCodeHash)
					if err != nil {
						return nil, err
					}
					if assignment == nil {
						if err := s.topUpForwarderEVMIfEmpty(ctx, fs, spec, s.topUpBatch); err != nil {
							return nil, fmt.Errorf("top up forwarder pool: %w", err)
						}
						assignment, err = fs.AssignForwarderFromPool(ctx, userID, spec.Hub, spec.InitCodeHash)
						if err != nil {
							return nil, err
						}
						if assignment == nil {
							return nil, fmt.Errorf("forwarder address pool exhausted for %s", family)
						}
					}
				}
			}
		} else if family == FamilyEVM && assignment.Status == AddressStatusActive {
			spec, specErr := s.activeForwarderSpec()
			if specErr != nil {
				return nil, specErr
			}
			// Auto-rotation from Mode 1 (hd_eoa) or retired Mode 3 v1
			// (mismatched hub or init_code_hash) to active Mode 3
			// (create2_forwarder) is gated by spec.AutoRotateLegacy so
			// rolling/canary upgrades never insert multi-row (user_id, 'evm')
			// assignments while older binaries lacking multi-row snapshot
			// support are still running.
			if needsForwarderRotation(assignment, spec) {
				if rotStore, ok := s.repo.(ForwarderRotationStore); ok {
					rotated, rotErr := rotStore.RotateHDEOAAssignmentToForwarder(ctx, userID, spec.Hub, spec.InitCodeHash)
					if rotErr != nil {
						return nil, rotErr
					}
					if rotated == nil {
						fs, ok := s.repo.(ForwarderPoolStore)
						if !ok {
							return nil, fmt.Errorf("forwarder pool storage unavailable")
						}
						if err := s.topUpForwarderEVMIfEmpty(ctx, fs, spec, s.topUpBatch); err != nil {
							return nil, fmt.Errorf("top up forwarder pool: %w", err)
						}
						rotated, rotErr = rotStore.RotateHDEOAAssignmentToForwarder(ctx, userID, spec.Hub, spec.InitCodeHash)
						if rotErr != nil {
							return nil, rotErr
						}
						if rotated == nil {
							return nil, fmt.Errorf("forwarder address pool exhausted for %s", family)
						}
					}
					assignment = rotated
				}
			}
		}
		if assignment == nil {
			assignment, err = s.repo.AssignFromPool(ctx, userID, family)
			if err != nil {
				return nil, err
			}
			if assignment == nil {
				if err := s.topUp(ctx); err != nil {
					return nil, fmt.Errorf("top up pool: %w", err)
				}
				assignment, err = s.repo.AssignFromPool(ctx, userID, family)
				if err != nil {
					return nil, err
				}
				if assignment == nil {
					return nil, fmt.Errorf("address pool exhausted for %s", family)
				}
			}
		}
		if validate != nil {
			if err := validate(ctx, *assignment); err != nil {
				return nil, err
			}
		}
		// The allocator may also return a disabled assignment found after the first lookup.
		if assignment.Status != "active" {
			return nil, fmt.Errorf("your %s deposit address is disabled; contact the operator", family)
		}
		out[family] = assignment.Address
	}
	return out, nil
}

// maxTopUpBatch matches wallet.Manager.Derive's single-call ceiling (500).
const maxTopUpBatch = 500

// topUp derives one default maintenance batch starting after the current
// maximum index and stores it for both families.
func (s *Service) topUp(ctx context.Context) error {
	return s.topUpCount(ctx, s.topUpBatch)
}

// topUpCount derives exactly count addresses (1..maxTopUpBatch) starting after
// the current maximum index and stores them for both families in a single
// derivation call, then runs afterPoolTopUp (if wired) after releasing poolMu
// so newly derived rows are authenticated into the wallet security snapshot
// before any surrounding Unseal reseals the vault.
func (s *Service) topUpCount(ctx context.Context, count int) error {
	inserted, err := s.topUpCountLocked(ctx, count)
	if inserted {
		s.guardMu.RLock()
		after := s.afterPoolTopUp
		s.guardMu.RUnlock()
		if after != nil {
			if syncErr := after(ctx); syncErr != nil && err == nil {
				return syncErr
			}
		}
	}
	return err
}

func (s *Service) topUpCountLocked(ctx context.Context, count int) (bool, error) {
	if err := mode.CheckWritable(); err != nil {
		return false, err
	}
	if count <= 0 || count > maxTopUpBatch {
		return false, fmt.Errorf("invalid pool top-up count %d", count)
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	if s.deriver == nil {
		return false, fmt.Errorf("wallet is not initialized")
	}
	maxIndex, err := s.repo.MaxDerivationIndex(ctx)
	if err != nil {
		return false, err
	}
	start := uint32(maxIndex + 1)
	// Index 0 is the hot/gas wallet and must never be handed to a user:
	// sweeping an address to itself is a no-op and its balance would mix
	// platform funds with a user's deposit.
	if maxIndex < 0 {
		start = hotWalletIndex + 1
	}
	derived, err := s.deriver.Derive(ctx, start, uint32(count))
	if err != nil {
		return false, err
	}
	if len(derived) != count {
		return false, fmt.Errorf("deriver returned %d addresses, expected %d", len(derived), count)
	}
	evm := make([]string, 0, len(derived))
	solana := make([]string, 0, len(derived))
	for i, d := range derived {
		if d.Index != int64(start)+int64(i) || strings.TrimSpace(d.EVM) == "" || strings.TrimSpace(d.Solana) == "" {
			return false, fmt.Errorf("deriver returned an invalid address/index at offset %d", i)
		}
		evm = append(evm, d.EVM)
		solana = append(solana, d.Solana)
	}
	if err := s.repo.InsertPoolBatch(ctx, FamilyEVM, int64(start), evm); err != nil {
		return false, err
	}
	if err := s.repo.InsertPoolBatch(ctx, FamilySolana, int64(start), solana); err != nil {
		return true, err
	}
	return true, nil
}

// topUpForwarderEVM deterministically computes count new CREATE2 forwarder EVM
// deposit addresses without touching the Shamir-locked HD wallet seed.
func (s *Service) topUpForwarderEVM(ctx context.Context, fs ForwarderPoolStore, spec *ForwarderPoolSpec, count int) error {
	hub, initHash, err := validateForwarderTopUpArgs(spec, count)
	if err != nil {
		return err
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	return s.topUpForwarderEVMLocked(ctx, fs, hub, initHash, count)
}

// topUpForwarderEVMIfEmpty re-checks FreeForwarderPoolCount under poolMu before
// inserting a batch so concurrent GetOrAssign/rotation callers on a freshly
// activated hub do not insert redundant pool batches.
func (s *Service) topUpForwarderEVMIfEmpty(ctx context.Context, fs ForwarderPoolStore, spec *ForwarderPoolSpec, count int) error {
	hub, initHash, err := validateForwarderTopUpArgs(spec, count)
	if err != nil {
		return err
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()

	free, err := fs.FreeForwarderPoolCount(ctx, spec.Hub, spec.InitCodeHash)
	if err != nil {
		return err
	}
	if free > 0 {
		return nil
	}
	return s.topUpForwarderEVMLocked(ctx, fs, hub, initHash, count)
}

func validateForwarderTopUpArgs(spec *ForwarderPoolSpec, count int) (common.Address, common.Hash, error) {
	if err := mode.CheckWritable(); err != nil {
		return common.Address{}, common.Hash{}, err
	}
	if spec == nil || !common.IsHexAddress(spec.Hub) || common.HexToAddress(spec.Hub) == (common.Address{}) {
		return common.Address{}, common.Hash{}, fmt.Errorf("invalid forwarder hub address")
	}
	hub := common.HexToAddress(spec.Hub)
	initHash := common.HexToHash(spec.InitCodeHash)
	if initHash == (common.Hash{}) {
		return common.Address{}, common.Hash{}, fmt.Errorf("invalid forwarder init_code_hash")
	}
	if count <= 0 || count > maxTopUpBatch {
		return common.Address{}, common.Hash{}, fmt.Errorf("invalid pool top-up count %d", count)
	}
	return hub, initHash, nil
}

func (s *Service) topUpForwarderEVMLocked(ctx context.Context, fs ForwarderPoolStore, hub common.Address, initHash common.Hash, count int) error {
	maxIndex, err := s.repo.MaxDerivationIndex(ctx)
	if err != nil {
		return err
	}
	start := maxIndex + 1
	if maxIndex < 0 {
		start = hotWalletIndex + 1
	}
	entries := make([]ForwarderPoolEntry, 0, count)
	for i := 0; i < count; i++ {
		idx := start + int64(i)
		salt := forwarder.SaltFromIndex(uint64(idx))
		predicted := forwarder.PredictDepositAddress(hub, salt, initHash)
		entries = append(entries, ForwarderPoolEntry{
			Index:        idx,
			Address:      predicted.Hex(),
			Salt:         strings.ToLower(salt.Hex()),
			Hub:          strings.ToLower(hub.Hex()),
			InitCodeHash: strings.ToLower(initHash.Hex()),
		})
	}
	return fs.InsertForwarderPoolBatch(ctx, entries)
}

// SetDeriver replaces the derivation client only after the caller has checked
// that the replacement derives the existing pool's seed. No old top-up can
// publish a batch after this switch.
func (s *Service) SetDeriver(deriver Deriver) {
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	s.deriver = deriver
}

// hotWalletIndex is the HD index reserved for the hot/gas wallet. It must
// match the built-in Gas wallet index (zero).
const hotWalletIndex = 0

// EnsurePool tops the pool up when below the low watermark. Called by the
// background worker; safe to call repeatedly.
func (s *Service) EnsurePool(ctx context.Context) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if spec, err := s.activeForwarderSpec(); err == nil && spec != nil {
		if fs, ok := s.repo.(ForwarderPoolStore); ok {
			count, countErr := fs.FreeForwarderPoolCount(ctx, spec.Hub, spec.InitCodeHash)
			if countErr != nil {
				return countErr
			}
			if count < s.lowWatermark {
				if err := s.topUpForwarderEVM(ctx, fs, spec, s.topUpBatch); err != nil {
					return err
				}
			}
		}
		// Only check Solana HD pool below; EVM is served by forwarder pool.
		solCount, err := s.repo.FreePoolCount(ctx, FamilySolana)
		if err != nil {
			return err
		}
		if solCount < s.lowWatermark && s.deriver != nil {
			if err := s.topUp(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	for _, family := range []string{FamilyEVM, FamilySolana} {
		count, err := s.repo.FreePoolCount(ctx, family)
		if err != nil {
			return err
		}
		if count < s.lowWatermark {
			if err := s.topUp(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// TopUpTo grows the free pool to at least target entries per family. It is the
// unlocked-window prewarm for a vault whose data key is not resident: callers
// must hold the wallet data key (the deriver fails closed otherwise).
func (s *Service) TopUpTo(ctx context.Context, target int64) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if target <= 0 || target > 100000 {
		return fmt.Errorf("invalid pool target")
	}
	for _, family := range []string{FamilyEVM, FamilySolana} {
		for round := 0; round < 200; round++ {
			count, err := s.repo.FreePoolCount(ctx, family)
			if err != nil {
				return err
			}
			deficit := target - count
			if deficit <= 0 {
				break
			}
			batch := int(deficit)
			if batch > maxTopUpBatch {
				batch = maxTopUpBatch
			}
			if err := s.topUpCount(ctx, batch); err != nil {
				return err
			}
		}
	}
	return nil
}

// TopUpBy appends exactly count new free addresses (1..500) to both chain
// families in a single derivation call.
func (s *Service) TopUpBy(ctx context.Context, count int) error {
	return s.topUpCount(ctx, count)
}

// ListByUser exposes the user's assignments to the HTTP layer.
func (s *Service) ListByUser(ctx context.Context, userID int64) ([]Assignment, error) {
	return s.repo.ListByUser(ctx, userID)
}

// PoolStatus reports how many unassigned addresses remain per family. An
// empty pool means new users cannot be given a deposit address at all, so the
// console surfaces it before it runs dry.
type PoolStatus struct {
	Free         map[string]int64 `json:"free"`
	LowWatermark int64            `json:"low_watermark"`
}

func (s *Service) PoolStatus(ctx context.Context) (*PoolStatus, error) {
	out := &PoolStatus{Free: map[string]int64{}, LowWatermark: s.lowWatermark}
	spec, specErr := s.activeForwarderSpec()
	if specErr != nil {
		return nil, specErr
	}
	for _, family := range []string{FamilyEVM, FamilySolana} {
		if family == FamilyEVM && spec != nil {
			if fs, ok := s.repo.(ForwarderPoolStore); ok {
				count, err := fs.FreeForwarderPoolCount(ctx, spec.Hub, spec.InitCodeHash)
				if err != nil {
					return nil, err
				}
				out.Free[family] = count
				continue
			}
		}
		count, err := s.repo.FreePoolCount(ctx, family)
		if err != nil {
			return nil, err
		}
		out.Free[family] = count
	}
	return out, nil
}

// SetStatus exposes assignment status changes to the admin layer.
func (s *Service) SetStatus(ctx context.Context, id int64, status string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	return s.repo.SetStatus(ctx, id, status)
}

// ActiveAddresses returns every active address for a chain family (the
// scanners' watch list).
func (s *Service) ActiveAddresses(ctx context.Context, family string) ([]string, error) {
	return s.repo.ActiveAddresses(ctx, family)
}

// LookupAny resolves an address regardless of status so incoming funds are
// never dropped: unknown-to-us addresses return nil.
func (s *Service) LookupAny(ctx context.Context, family, address string) (*Assignment, error) {
	return s.repo.LookupByFamily(ctx, family, address)
}

// AdminList exposes the aggregated address list to the admin console.
func (s *Service) AdminList(ctx context.Context, userID int64, family string, limit, offset int, sortBy, sortDir string) ([]AdminRow, int64, error) {
	return s.repo.AdminList(ctx, userID, family, limit, offset, sortBy, sortDir)
}

// AdminSummary exposes the whole-set totals for the console header.
func (s *Service) AdminSummary(ctx context.Context, userID int64, family string) (*AdminSummary, error) {
	return s.repo.AdminSummary(ctx, userID, family)
}
