//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// --- Shared R3 & R4 thread-safe unit test stubs ---

type r3BonusRedeemStore struct {
	mu      sync.Mutex
	nextID  int64
	codes   map[int64]*RedeemCode
	byHash  map[string]*RedeemCode
	byPlain map[string]*RedeemCode
	useCnt  int
}

func newR3BonusRedeemStore() *r3BonusRedeemStore {
	return &r3BonusRedeemStore{
		nextID:  1,
		codes:   make(map[int64]*RedeemCode),
		byHash:  make(map[string]*RedeemCode),
		byPlain: make(map[string]*RedeemCode),
	}
}

func r3HashCode(raw string) string {
	sum := sha256.Sum256([]byte(NormalizeRedeemCode(raw)))
	return hex.EncodeToString(sum[:])
}

func (s *r3BonusRedeemStore) IssueSubsiteBonusRedeemCodesAtomic(_ context.Context, input SubsiteIssueBonusRedeemCodesInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	val, _ := input.UnitValue.Float64()
	for _, item := range input.Codes {
		id := s.nextID
		s.nextID++
		sid := input.SubsiteID
		raw := item.Code
		prefix := item.CodePrefix
		if prefix == "" {
			prefix = raw
			if len(prefix) > 12 {
				prefix = prefix[:12]
			}
		}
		h := item.CodeHash
		if h == "" {
			h = r3HashCode(raw)
		}
		rc := &RedeemCode{
			ID:         id,
			Code:       raw,
			CodeHash:   h,
			CodePrefix: prefix,
			Type:       RedeemTypeSubsiteBonus,
			Value:      val,
			Status:     StatusUnused,
			Notes:      item.Notes,
			ExpiresAt:  item.ExpiresAt,
			SubsiteID:  &sid,
			CreatedAt:  now,
		}
		s.codes[id] = rc
		s.byHash[h] = rc
		s.byPlain[raw] = rc
	}
	return nil
}

func (s *r3BonusRedeemStore) RevokeUnusedSubsiteBonusRedeemCodeAtomic(_ context.Context, subsiteID, codeID int64) (*SubsiteRedeemCodeSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rc, ok := s.codes[codeID]
	if !ok || rc.SubsiteID == nil || *rc.SubsiteID != subsiteID {
		return nil, ErrRedeemCodeNotFound
	}
	if rc.Status != StatusUnused {
		return nil, ErrRedeemCodeUsed
	}
	rc.Status = StatusRevoked
	return &SubsiteRedeemCodeSummary{
		ID:         rc.ID,
		CodePrefix: rc.Code[:12],
		Value:      rc.Value,
		Status:     rc.Status,
		Notes:      rc.Notes,
		ExpiresAt:  rc.ExpiresAt,
		CreatedAt:  rc.CreatedAt,
	}, nil
}

type r3SubsiteRepo struct {
	*r1r2SubsiteRepo
	bonusCodes *r3BonusRedeemStore
}

func newR3SubsiteRepo() *r3SubsiteRepo {
	return &r3SubsiteRepo{
		r1r2SubsiteRepo: newR1R2SubsiteRepo(),
		bonusCodes:      newR3BonusRedeemStore(),
	}
}

func (r *r3SubsiteRepo) IssueSubsiteBonusRedeemCodesAtomic(ctx context.Context, input SubsiteIssueBonusRedeemCodesInput) error {
	return r.bonusCodes.IssueSubsiteBonusRedeemCodesAtomic(ctx, input)
}

func (r *r3SubsiteRepo) RevokeUnusedSubsiteBonusRedeemCodeAtomic(ctx context.Context, subsiteID, codeID int64) (*SubsiteRedeemCodeSummary, error) {
	return r.bonusCodes.RevokeUnusedSubsiteBonusRedeemCodeAtomic(ctx, subsiteID, codeID)
}

func (r *r3SubsiteRepo) ListSubsiteRedeemCodes(_ context.Context, subsiteID int64, filter SubsiteRedeemCodeFilter) ([]SubsiteRedeemCodeSummary, *pagination.PaginationResult, error) {
	r.bonusCodes.mu.Lock()
	defer r.bonusCodes.mu.Unlock()
	items := make([]SubsiteRedeemCodeSummary, 0)
	for _, rc := range r.bonusCodes.codes {
		if rc.SubsiteID == nil || *rc.SubsiteID != subsiteID {
			continue
		}
		if filter.CodeType != "" && rc.Type != filter.CodeType {
			continue
		}
		if filter.ExcludeCodeType != "" && rc.Type == filter.ExcludeCodeType {
			continue
		}
		if filter.Status != "" && rc.Status != filter.Status {
			continue
		}
		prefix := rc.Code
		if len(prefix) > 12 {
			prefix = prefix[:12]
		}
		items = append(items, SubsiteRedeemCodeSummary{
			ID:         rc.ID,
			CodePrefix: prefix,
			Value:      rc.Value,
			Status:     rc.Status,
			Notes:      rc.Notes,
			ExpiresAt:  rc.ExpiresAt,
			UsedBy:     rc.UsedBy,
			UsedAt:     rc.UsedAt,
			CreatedAt:  rc.CreatedAt,
		})
	}
	return items, &pagination.PaginationResult{Total: int64(len(items)), Page: filter.Page, PageSize: filter.Limit()}, nil
}

type r3RedeemRepoStub struct {
	RedeemCodeRepository
	store *r3BonusRedeemStore
}

func (r *r3RedeemRepoStub) GetByID(_ context.Context, id int64) (*RedeemCode, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if rc, ok := r.store.codes[id]; ok {
		cp := *rc
		return &cp, nil
	}
	return nil, ErrRedeemCodeNotFound
}

func (r *r3RedeemRepoStub) GetByCode(_ context.Context, code string) (*RedeemCode, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if rc, ok := r.store.byHash[r3HashCode(code)]; ok {
		cp := *rc
		return &cp, nil
	}
	if rc, ok := r.store.byPlain[code]; ok {
		cp := *rc
		return &cp, nil
	}
	return nil, ErrRedeemCodeNotFound
}

func (r *r3RedeemRepoStub) Use(_ context.Context, id, userID int64) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.useCnt++
	rc, ok := r.store.codes[id]
	if !ok || rc.Status != StatusUnused {
		return ErrRedeemCodeUsed
	}
	now := time.Now().UTC()
	rc.Status = StatusUsed
	rc.UsedBy = &userID
	rc.UsedAt = &now
	return nil
}

type r3RedeemCacheStub struct {
	mu    sync.Mutex
	locks map[string]struct{}
}

func newR3RedeemCacheStub() *r3RedeemCacheStub {
	return &r3RedeemCacheStub{locks: make(map[string]struct{})}
}

func (c *r3RedeemCacheStub) GetRedeemAttemptCount(_ context.Context, _ int64) (int, error) {
	return 0, nil
}
func (c *r3RedeemCacheStub) IncrementRedeemAttemptCount(_ context.Context, _ int64) error {
	return nil
}
func (c *r3RedeemCacheStub) AcquireRedeemLock(_ context.Context, code string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.locks[code]; exists {
		return false, nil
	}
	c.locks[code] = struct{}{}
	return true, nil
}
func (c *r3RedeemCacheStub) ReleaseRedeemLock(_ context.Context, code string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.locks, code)
	return nil
}

type r3BonusWalletRepoStub struct {
	mu         sync.Mutex
	wallets    map[[2]int64]*SubsiteBonusWallet
	ledger     []SubsiteBonusLedgerEntry
	appliedReq map[string]*SubsiteBonusMutationResult
}

func newR3BonusWalletRepoStub() *r3BonusWalletRepoStub {
	return &r3BonusWalletRepoStub{
		wallets:    make(map[[2]int64]*SubsiteBonusWallet),
		appliedReq: make(map[string]*SubsiteBonusMutationResult),
	}
}

func (r *r3BonusWalletRepoStub) GetWallet(_ context.Context, subsiteID, userID int64) (*SubsiteBonusWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[[2]int64{subsiteID, userID}]; ok {
		cp := *w
		return &cp, nil
	}
	return &SubsiteBonusWallet{SubsiteID: subsiteID, UserID: userID}, nil
}

func (r *r3BonusWalletRepoStub) GetBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	w, err := r.GetWallet(ctx, subsiteID, userID)
	if err != nil {
		return decimal.Zero, err
	}
	return w.Balance, nil
}

func (r *r3BonusWalletRepoStub) CreditFromRedeemAtomic(_ context.Context, input SubsiteBonusCreditInput) (*SubsiteBonusMutationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := [2]int64{input.SubsiteID, input.UserID}
	w, ok := r.wallets[k]
	if !ok {
		w = &SubsiteBonusWallet{SubsiteID: input.SubsiteID, UserID: input.UserID}
		r.wallets[k] = w
	}
	before := w.Balance
	after := before.Add(input.Amount)
	w.Balance = after
	w.TotalRedeemed = w.TotalRedeemed.Add(input.Amount)
	id := int64(len(r.ledger) + 1)
	rcID := input.RedeemCodeID
	r.ledger = append(r.ledger, SubsiteBonusLedgerEntry{
		ID:            id,
		SubsiteID:     input.SubsiteID,
		UserID:        input.UserID,
		Action:        SubsiteBonusActionRedeem,
		Amount:        input.Amount,
		BalanceBefore: before,
		BalanceAfter:  after,
		RedeemCodeID:  &rcID,
		Remark:        input.Remark,
		CreatedAt:     time.Now().UTC(),
	})
	return &SubsiteBonusMutationResult{
		Applied:       true,
		Deducted:      input.Amount,
		BalanceBefore: before,
		BalanceAfter:  after,
		LedgerID:      id,
	}, nil
}

func (r *r3BonusWalletRepoStub) DebitForConsumptionAtomic(_ context.Context, input SubsiteBonusDebitInput) (*SubsiteBonusMutationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if input.RequestID != "" {
		if prev, ok := r.appliedReq[input.RequestID]; ok {
			cp := *prev
			cp.Applied = false
			return &cp, nil
		}
	}
	k := [2]int64{input.SubsiteID, input.UserID}
	w, ok := r.wallets[k]
	if !ok {
		w = &SubsiteBonusWallet{SubsiteID: input.SubsiteID, UserID: input.UserID}
		r.wallets[k] = w
	}
	before := w.Balance
	debit := input.Amount
	if before.LessThan(debit) {
		if !input.AllowPartialClamp {
			return nil, ErrSubsiteBonusInsufficient
		}
		debit = before
	}
	after := before.Sub(debit)
	w.Balance = after
	w.TotalConsumed = w.TotalConsumed.Add(debit)
	id := int64(len(r.ledger) + 1)
	r.ledger = append(r.ledger, SubsiteBonusLedgerEntry{
		ID:            id,
		SubsiteID:     input.SubsiteID,
		UserID:        input.UserID,
		Action:        SubsiteBonusActionConsume,
		Amount:        debit.Neg(),
		BalanceBefore: before,
		BalanceAfter:  after,
		UsageLogID:    input.UsageLogID,
		GroupID:       input.GroupID,
		Remark:        input.Remark,
		CreatedAt:     time.Now().UTC(),
	})
	res := &SubsiteBonusMutationResult{
		Applied:       true,
		Deducted:      debit,
		BalanceBefore: before,
		BalanceAfter:  after,
		LedgerID:      id,
	}
	if input.RequestID != "" {
		r.appliedReq[input.RequestID] = res
	}
	return res, nil
}

func (r *r3BonusWalletRepoStub) ListLedger(_ context.Context, filter SubsiteBonusLedgerFilter) ([]SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SubsiteBonusLedgerEntry, 0)
	for _, entry := range r.ledger {
		if entry.SubsiteID == filter.SubsiteID && entry.UserID == filter.UserID {
			out = append(out, entry)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: filter.Params.Page, PageSize: filter.Params.Limit()}, nil
}

type r3UserRepoGuard struct {
	UserRepository
	mu                 sync.Mutex
	users              map[int64]*User
	updateBalanceCalls int
}

func (r *r3UserRepoGuard) GetByID(_ context.Context, id int64) (*User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func (r *r3UserRepoGuard) UpdateBalance(_ context.Context, _ int64, _ float64) error {
	r.mu.Lock()
	r.updateBalanceCalls++
	r.mu.Unlock()
	return errors.New("UpdateBalance must not be called for subsite_bonus")
}

// Implement RedeemUserAdjustmentRepository so we verify ApplyRedeemBalanceAdjustment is NEVER called.
func (r *r3UserRepoGuard) ApplyRedeemBalanceAdjustment(_ context.Context, _ int64, _ float64) error {
	panic("ApplyRedeemBalanceAdjustment must never be called for subsite_bonus")
}

func (r *r3UserRepoGuard) ApplyRedeemConcurrencyAdjustment(_ context.Context, _ int64, _ int) error {
	panic("ApplyRedeemConcurrencyAdjustment must never be called for subsite_bonus")
}

type r3AffiliateRepoGuard struct {
	AffiliateRepository
	mu           sync.Mutex
	rebateCalled int
}

func (a *r3AffiliateRepoGuard) AccrueQuota(_ context.Context, _, _ int64, _ float64, _ int, _ *int64) (bool, error) {
	a.mu.Lock()
	a.rebateCalled++
	a.mu.Unlock()
	return true, nil
}

func TestSubsiteR3_BonusRedeemCodes_ZeroCostIssueListRevoke(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	subRepo := newR3SubsiteRepo()
	subRepo.subsites[subID] = &Subsite{
		ID:                 subID,
		OwnerUserID:        1,
		Status:             SubsiteStatusActive,
		DailyTransferLimit: 100,
	}
	subRepo.wallets[subID] = &SubsiteWallet{SubsiteID: subID, AvailableCommission: 40}

	userRepo := &r3UserRepoGuard{users: map[int64]*User{
		1: {ID: 1, Role: RoleUser, Status: StatusActive, Balance: 88, SubsiteID: nil},
	}}
	bonusRepo := newR3BonusWalletRepoStub()
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	res, err := consoleSvc.IssueOwnerBonusRedeemCodes(ctx, subRepo.subsites[subID], 15.0, 3, "welcome bonus", nil)
	require.NoError(t, err)
	require.Equal(t, 3, res.Count)
	require.InDelta(t, 15.0, res.Value, 1e-9)
	require.Len(t, res.Codes, 3)
	for _, code := range res.Codes {
		require.Contains(t, code.Code, "SBNS-")
	}
	// Zero deduction from owner balance, zero commission deduction, zero daily limit usage
	require.InDelta(t, 88.0, userRepo.users[1].Balance, 1e-9)
	require.InDelta(t, 40.0, subRepo.wallets[subID].AvailableCommission, 1e-9)
	require.Zero(t, userRepo.updateBalanceCalls)

	list, pageRes, err := consoleSvc.ListOwnerBonusRedeemCodes(ctx, subRepo.subsites[subID], SubsiteRedeemCodeFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Equal(t, int64(3), pageRes.Total)
	require.Len(t, list, 3)

	// Revoke code #2 -> status revoked, zero refund
	revoked, err := consoleSvc.RevokeOwnerBonusRedeemCode(ctx, subRepo.subsites[subID], 2)
	require.NoError(t, err)
	require.Equal(t, StatusRevoked, revoked.Status)
	require.InDelta(t, 40.0, subRepo.wallets[subID].AvailableCommission, 1e-9)
	require.InDelta(t, 88.0, userRepo.users[1].Balance, 1e-9)

	// Revoking again or non-owned fails
	_, err = consoleSvc.RevokeOwnerBonusRedeemCode(ctx, subRepo.subsites[subID], 2)
	require.Error(t, err)
	_, err = consoleSvc.RevokeOwnerBonusRedeemCode(ctx, &Subsite{ID: 99, OwnerUserID: 2, Status: SubsiteStatusActive}, 1)
	require.ErrorIs(t, err, ErrRedeemCodeNotFound)
}

func TestSubsiteR3_RedeemBonusIsolation_NoDebtNoBalanceNoAffiliate(t *testing.T) {
	ctx := context.Background()
	sub10 := int64(10)
	sub20 := int64(20)
	subRepo := newR3SubsiteRepo()
	subRepo.subsites[sub10] = &Subsite{ID: sub10, OwnerUserID: 1, Status: SubsiteStatusActive}

	expPast := time.Now().UTC().Add(-time.Hour)
	err := subRepo.IssueSubsiteBonusRedeemCodesAtomic(ctx, SubsiteIssueBonusRedeemCodesInput{
		SubsiteID: sub10,
		UnitValue: decimal.NewFromFloat(25.0),
		Codes: []RedeemCode{
			{Code: "SBNS-AAAA-BBBB-0001", Notes: "gift"},
			{Code: "SBNS-AAAA-BBBB-0002", Notes: "gift"},
			{Code: "SBNS-AAAA-BBBB-0003", Notes: "gift"},
		},
	})
	require.NoError(t, err)
	// Mark #2 revoked, #3 expired
	subRepo.bonusCodes.codes[2].Status = StatusRevoked
	subRepo.bonusCodes.codes[3].ExpiresAt = &expPast

	userRepo := &r3UserRepoGuard{users: map[int64]*User{
		101: {ID: 101, Role: RoleUser, Status: StatusActive, Balance: 5, FrozenBalance: 1, SubsiteID: &sub10},
		201: {ID: 201, Role: RoleUser, Status: StatusActive, Balance: 5, SubsiteID: &sub20},
		301: {ID: 301, Role: RoleUser, Status: StatusActive, Balance: 5, SubsiteID: nil},
	}}
	bonusRepo := newR3BonusWalletRepoStub()
	liveCache := &liveBalanceAdjustmentCacheStub{}
	invalidator := &authCacheInvalidatorStub{}
	affRepo := &r3AffiliateRepoGuard{}
	affSvc := NewAffiliateService(affRepo, nil, nil, nil)

	redeemSvc := NewRedeemService(
		&r3RedeemRepoStub{store: subRepo.bonusCodes},
		userRepo,
		nil,
		newR3RedeemCacheStub(),
		&BillingCacheService{cache: liveCache},
		newPaymentConfigServiceTestClient(t),
		invalidator,
		affSvc,
	)
	redeemSvc.SetSubsiteBonusRepository(bonusRepo)

	// Rejects main-site user, cross-subsite user, and cross-subsite tenant
	_, err = redeemSvc.Redeem(ctx, 301, "SBNS-AAAA-BBBB-0001")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)
	_, err = redeemSvc.Redeem(ctx, 201, "SBNS-AAAA-BBBB-0001")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)
	ctxWrongTenant := WithSubsiteTenant(ctx, &SubsiteTenant{ID: sub20, OwnerUserID: 2, Status: SubsiteStatusActive})
	_, err = redeemSvc.Redeem(ctxWrongTenant, 101, "SBNS-AAAA-BBBB-0001")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)

	// Rejects revoked & expired codes
	_, err = redeemSvc.Redeem(ctx, 101, "SBNS-AAAA-BBBB-0002")
	require.Error(t, err)
	_, err = redeemSvc.Redeem(ctx, 101, "SBNS-AAAA-BBBB-0003")
	require.ErrorIs(t, err, ErrRedeemCodeExpired)

	// Valid user (even with DebtBalance = 9.0) redeems into isolated bonus wallet ONLY
	ctxSub10 := WithSubsiteTenant(ctx, &SubsiteTenant{ID: sub10, OwnerUserID: 1, Status: SubsiteStatusActive})
	got, err := redeemSvc.Redeem(ctxSub10, 101, "SBNS-AAAA-BBBB-0001")
	require.NoError(t, err)
	require.Equal(t, RedeemTypeSubsiteBonus, got.Type)
	require.Nil(t, got.NewBalance, "users.balance must remain untouched")
	require.NotNil(t, got.NewSubsiteBonusBalance)
	require.InDelta(t, 25.0, *got.NewSubsiteBonusBalance, 1e-9)

	// Users balance/frozen completely untouched, zero affiliate rebate, zero live balance cache writes
	require.InDelta(t, 5.0, userRepo.users[101].Balance, 1e-9)
	require.InDelta(t, 1.0, userRepo.users[101].FrozenBalance, 1e-9)
	require.Zero(t, userRepo.updateBalanceCalls)
	require.Zero(t, affRepo.rebateCalled)
	require.Zero(t, liveCache.invalidateCalls)
	require.Zero(t, liveCache.adjustCalls)

	bal, err := bonusRepo.GetBalance(ctx, sub10, 101)
	require.NoError(t, err)
	require.Equal(t, "25.00000000", bal.StringFixed(8))
}

func TestSubsiteR3_ConcurrentRedeemRace_ExactlyOnce(t *testing.T) {
	ctx := context.Background()
	sub10 := int64(10)
	store := newR3BonusRedeemStore()
	err := store.IssueSubsiteBonusRedeemCodesAtomic(ctx, SubsiteIssueBonusRedeemCodesInput{
		SubsiteID: sub10,
		UnitValue: decimal.NewFromFloat(10.0),
		Codes:     []RedeemCode{{Code: "SBNS-RACE-CODE-0001"}},
	})
	require.NoError(t, err)

	userRepo := &r3UserRepoGuard{users: map[int64]*User{
		101: {ID: 101, Role: RoleUser, Status: StatusActive, SubsiteID: &sub10},
	}}
	bonusRepo := newR3BonusWalletRepoStub()
	redeemSvc := NewRedeemService(
		&r3RedeemRepoStub{store: store},
		userRepo,
		nil,
		newR3RedeemCacheStub(),
		nil,
		newPaymentConfigServiceTestClient(t),
		nil,
		nil,
	)
	redeemSvc.SetSubsiteBonusRepository(bonusRepo)

	const workers = 16
	var wg sync.WaitGroup
	var successCnt atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, rErr := redeemSvc.Redeem(ctx, 101, "SBNS-RACE-CODE-0001")
			if rErr == nil && res != nil {
				successCnt.Add(1)
			}
		}()
	}
	wg.Wait()

	require.Equal(t, int32(1), successCnt.Load(), "only one concurrent redeem of the same code may succeed")
	bal, err := bonusRepo.GetBalance(ctx, sub10, 101)
	require.NoError(t, err)
	require.Equal(t, "10.00000000", bal.StringFixed(8))
}

func TestSubsiteR4_SelfOperatedSplitDecimal_Exact4PercentFloorAnd96Commission(t *testing.T) {
	// Normal USD amounts: exact 4% / 96%
	billed10, cut, comm := ComputeSubsiteSelfOperatedSplitDecimal(10.0)
	require.Equal(t, "10.00000000", billed10.StringFixed(8))
	require.Equal(t, "0.40000000", cut.StringFixed(8))
	require.Equal(t, "9.60000000", comm.StringFixed(8))
	require.Equal(t, "10.00000000", cut.Add(comm).StringFixed(8))

	// Micro amount ($0.00000001): platform cut RoundUp(8) = $0.00000001 (>= 4%), owner gets $0, sum == billed
	billedMicro, cutMicro, commMicro := ComputeSubsiteSelfOperatedSplitDecimal(0.00000001)
	require.Equal(t, "0.00000001", billedMicro.StringFixed(8))
	require.Equal(t, "0.00000001", cutMicro.StringFixed(8))
	require.Equal(t, "0.00000000", commMicro.StringFixed(8))
	require.Equal(t, "0.00000001", cutMicro.Add(commMicro).StringFixed(8))

	// Fractional amount where 4% needs RoundUp(8): $0.00000030 -> 4% = 0.000000012 -> RoundUp = 0.00000002, comm = 0.00000028
	billedFrac, cutFrac, commFrac := ComputeSubsiteSelfOperatedSplitDecimal(0.00000030)
	require.Equal(t, "0.00000030", billedFrac.StringFixed(8))
	require.Equal(t, "0.00000002", cutFrac.StringFixed(8))
	require.Equal(t, "0.00000028", commFrac.StringFixed(8))
	require.True(t, cutFrac.Mul(decimal.NewFromInt(100)).GreaterThanOrEqual(billedFrac.Mul(decimal.NewFromInt(4))))
}

func TestSubsiteR4_SettleConsumptionSpread_BonusOnlySkipped_BalanceOnly96PercentWithFreeze(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	advRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {
				ID:                   subID,
				OwnerUserID:          1,
				Status:               SubsiteStatusActive,
				CommissionFreezeDays: 7,
				RebateMode:           SubsiteRebateModeSpreadOnly,
			},
		},
	}
	subSvc := NewSubsiteService(advRepo, nil, nil, nil, nil, nil)
	gid := int64(77)
	u := &User{ID: 101, SubsiteID: &subID}
	grp := &Group{ID: gid, SubsiteID: &subID, RateMultiplier: 1.0}

	// 1. bonus_only -> completely skipped (0 platform cut, 0 commission, 0 ledger row)
	require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:                    u,
		UserID:                  101,
		Group:                   grp,
		GroupID:                 &gid,
		SourceType:              SubsiteLedgerSourceUsage,
		SourceRefID:             "req-bonus-spread-skip",
		BilledAmountUSD:         10.0,
		HasFrozenRates:          true,
		AppliedFloorRate:        1.0,
		AppliedEffectiveRate:    1.0,
		SelfOperated:            true,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
	}))
	require.Empty(t, advRepo.creditCalls)
	require.Empty(t, advRepo.hourlyCalls)
	require.Empty(t, advRepo.dailyCalls)

	// 2. balance_only -> bypasses wholesale spread, applies exact 4% platform cut + 96% owner commission with freeze_days
	require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:                    u,
		UserID:                  101,
		Group:                   grp,
		GroupID:                 &gid,
		SourceType:              SubsiteLedgerSourceUsage,
		SourceRefID:             "req-balance-spread-96",
		BilledAmountUSD:         10.0,
		HasFrozenRates:          true,
		AppliedFloorRate:        1.0, // Equal rates would yield 0 wholesale spread, proving wholesale spread is bypassed!
		AppliedEffectiveRate:    1.0,
		SelfOperated:            true,
		SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
	}))
	require.Len(t, advRepo.creditCalls, 1)
	credit := advRepo.creditCalls[0]
	require.Equal(t, SubsiteLedgerSourceUsage, credit.SourceType)
	require.Equal(t, "0.40000000", credit.PlatformCost.StringFixed(8))
	require.Equal(t, "9.60000000", credit.SpreadAmount.StringFixed(8))
	require.Equal(t, "10.00000000", credit.BilledAmount.StringFixed(8))
	require.Equal(t, 7, credit.FreezeDays)
	require.Equal(t, SubsiteCommissionFundingScopePersonal, credit.FundingScope)
}

func TestSubsiteR4_BillingEligibilityAndTeamKeyRejection(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	teamID := int64(88)
	bonusRepo := newR3BonusWalletRepoStub()
	subSvc := NewSubsiteService(newR3SubsiteRepo(), nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)

	billingUserRepo := &r4UserRepoBasic{users: map[int64]*User{
		101: {ID: 101, Status: StatusActive, Balance: 0, SubsiteID: &subID},
	}}
	billingCache := NewBillingCacheService(nil, billingUserRepo, nil, nil, nil, nil, &config.Config{}, nil)
	billingCache.SetSubsiteBonusRepository(bonusRepo)
	billingCache.bonusHolds = newSubsiteBonusHoldStore()

	// Team API key rejected on self-operated group
	teamKey := &APIKey{ID: 1, UserID: 101, TeamID: &teamID}
	snapBonus := &SubsiteSelfOperatedSnapshot{
		SubsiteID:      subID,
		GroupID:        77,
		FundingMode:    SubsiteFundingModeBonusOnly,
		IsSelfOperated: true,
	}
	ctxBonus := WithSubsiteSelfOperatedSnapshot(ctx, snapBonus)
	err := billingCache.CheckBillingEligibility(ctxBonus, &User{ID: 101, Balance: 1000, SubsiteID: &subID}, teamKey, &Group{ID: 77, SubsiteID: &subID}, nil, "")
	require.ErrorIs(t, err, ErrTeamSelfOperatedNotSupported)

	// bonus_only rejects when bonus == 0 even if users.balance == 10000
	personalKey := &APIKey{ID: 2, UserID: 101}
	err = billingCache.CheckBillingEligibility(ctxBonus, &User{ID: 101, Balance: 10000, SubsiteID: &subID}, personalKey, &Group{ID: 77, SubsiteID: &subID}, nil, "")
	require.ErrorIs(t, err, ErrSubsiteBonusInsufficient)

	// Credit bonus -> bonus_only succeeds even when users.balance == 0!
	_, err = bonusRepo.CreditFromRedeemAtomic(ctx, SubsiteBonusCreditInput{
		SubsiteID:    subID,
		UserID:       101,
		Amount:       decimal.NewFromFloat(5.0),
		RedeemCodeID: 1,
	})
	require.NoError(t, err)
	err = billingCache.CheckBillingEligibility(ctxBonus, &User{ID: 101, Balance: 0, SubsiteID: &subID}, personalKey, &Group{ID: 77, SubsiteID: &subID}, nil, "")
	require.NoError(t, err)

	// balance_only ignores bonus (5.0) and rejects when users.balance == 0
	snapBal := &SubsiteSelfOperatedSnapshot{
		SubsiteID:      subID,
		GroupID:        78,
		FundingMode:    SubsiteFundingModeBalanceOnly,
		IsSelfOperated: true,
	}
	ctxBal := WithSubsiteSelfOperatedSnapshot(ctx, snapBal)
	err = billingCache.CheckBillingEligibility(ctxBal, &User{ID: 101, Balance: 0, SubsiteID: &subID}, personalKey, &Group{ID: 78, SubsiteID: &subID}, nil, "")
	require.ErrorIs(t, err, ErrInsufficientBalance)
}

type r4UsageBillingRepoRecorder struct {
	UsageBillingRepository
	mu         sync.Mutex
	commands   []*UsageBillingCommand
	batchHolds []*BatchImageBalanceHoldCommand
}

func (r *r4UsageBillingRepoRecorder) CaptureBatchImageBalance(_ context.Context, cmd *BatchImageBalanceHoldCommand) (*BatchImageBalanceHoldResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cmd
	r.batchHolds = append(r.batchHolds, &cp)
	return &BatchImageBalanceHoldResult{Applied: true}, nil
}

func (r *r4UsageBillingRepoRecorder) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cmd
	r.commands = append(r.commands, &cp)
	res := &UsageBillingApplyResult{Applied: true}
	if cmd.SubsiteSelfOperated && cmd.SubsiteFundingMode == SubsiteFundingModeBonusOnly {
		res.SubsiteBonusDeducted = cmd.SubsiteBonusCost
		after := 10.0 - cmd.SubsiteBonusCost
		res.SubsiteBonusAfter = &after
	} else {
		nb := 100.0 - cmd.BalanceCost
		res.NewBalance = &nb
	}
	return res, nil
}

type r4UsageLogRepoRecorder struct {
	UsageLogRepository
	mu   sync.Mutex
	logs []*UsageLog
}

func (r *r4UsageLogRepoRecorder) Create(_ context.Context, log *UsageLog) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *log
	r.logs = append(r.logs, &cp)
	return true, nil
}

type r4UserRepoBasic struct {
	UserRepository
	users map[int64]*User
}

func (r *r4UserRepoBasic) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func TestSubsiteR4_RecordUsageCore_SnapshotLockingAndFundingIsolation(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	rateLocked := 1.8
	bonusMode := SubsiteFundingModeBonusOnly
	balanceMode := SubsiteFundingModeBalanceOnly

	advSubRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {
				ID:                   subID,
				OwnerUserID:          1,
				Status:               SubsiteStatusActive,
				CommissionFreezeDays: 7,
			},
		},
	}
	subSvc := NewSubsiteService(advSubRepo, nil, nil, nil, nil, nil)
	billingSvc := NewBillingService(&config.Config{}, nil)
	usageRepo := &r4UsageLogRepoRecorder{}
	billingRepo := &r4UsageBillingRepoRecorder{}
	userRepo := &r4UserRepoBasic{users: map[int64]*User{
		101: {ID: 101, Status: StatusActive, Balance: 100, SubsiteID: &subID},
	}}

	gwSvc := &GatewayService{
		cfg:              &config.Config{},
		userRepo:         userRepo,
		usageLogRepo:     usageRepo,
		usageBillingRepo: billingRepo,
		billingService:   billingSvc,
		subsiteService:   subSvc,
	}

	// 1. Lock snapshot at request start (bonus_only, rate=1.8), THEN mutate group mid-flight to balance_only & rate=5.0!
	group := &Group{
		ID:                      77,
		Name:                    "so-group",
		Platform:                PlatformAnthropic,
		Status:                  StatusActive,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &bonusMode,
		RateMultiplier:          rateLocked,
	}
	snap := ResolveSubsiteSelfOperatedSnapshot(group, &rateLocked)
	require.NotNil(t, snap)
	require.Equal(t, SubsiteFundingModeBonusOnly, snap.FundingMode)

	// Mid-flight mutation by owner!
	group.SelfOperatedFundingMode = &balanceMode
	group.RateMultiplier = 5.0

	reqCtx := WithSubsiteSelfOperatedSnapshot(ctx, snap)
	err := gwSvc.RecordUsage(reqCtx, &RecordUsageInput{
		User:    userRepo.users[101],
		APIKey:  &APIKey{ID: 11, UserID: 101, GroupID: &group.ID, Group: group},
		Account: &Account{ID: 55, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		Result: &ForwardResult{
			RequestID: "req-midflight-bonus-1",
			Model:     "claude-sonnet-4",
			Usage:     ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
		},
	})
	require.NoError(t, err)
	require.Len(t, billingRepo.commands, 1)
	cmd1 := billingRepo.commands[0]
	require.True(t, cmd1.SubsiteSelfOperated)
	require.Equal(t, SubsiteFundingModeBonusOnly, cmd1.SubsiteFundingMode)
	require.Greater(t, cmd1.SubsiteBonusCost, 0.0)
	require.Zero(t, cmd1.BalanceCost)

	require.Len(t, usageRepo.logs, 1)
	log1 := usageRepo.logs[0]
	require.NotNil(t, log1.SubsiteID)
	require.Equal(t, subID, *log1.SubsiteID)
	require.NotNil(t, log1.SubsiteFundingMode)
	require.Equal(t, SubsiteFundingModeBonusOnly, *log1.SubsiteFundingMode)
	require.InDelta(t, cmd1.SubsiteBonusCost, log1.SubsiteBonusDeducted, 1e-9)
	// Locked rate 1.8 must be preserved (NOT mutated 5.0!)
	require.InDelta(t, rateLocked, log1.RateMultiplier, 1e-9)
	// bonus_only skips 4%/96% spread
	require.Empty(t, advSubRepo.creditCalls)

	// 2. balance_only settles users.balance AND credits 96% owner commission
	balRate := 2.0
	groupBal := &Group{
		ID:                      78,
		Name:                    "so-bal",
		Platform:                PlatformAnthropic,
		Status:                  StatusActive,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &balanceMode,
		RateMultiplier:          balRate,
	}
	snapBal := ResolveSubsiteSelfOperatedSnapshot(groupBal, &balRate)
	err = gwSvc.RecordUsage(WithSubsiteSelfOperatedSnapshot(ctx, snapBal), &RecordUsageInput{
		User:    userRepo.users[101],
		APIKey:  &APIKey{ID: 12, UserID: 101, GroupID: &groupBal.ID, Group: groupBal},
		Account: &Account{ID: 55, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		Result: &ForwardResult{
			RequestID: "req-balance-only-2",
			Model:     "claude-sonnet-4",
			Usage:     ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
		},
	})
	require.NoError(t, err)
	require.Len(t, billingRepo.commands, 2)
	cmd2 := billingRepo.commands[1]
	require.Equal(t, SubsiteFundingModeBalanceOnly, cmd2.SubsiteFundingMode)
	require.Greater(t, cmd2.BalanceCost, 0.0)
	require.Zero(t, cmd2.SubsiteBonusCost)
	require.Len(t, advSubRepo.creditCalls, 1)
	require.Equal(t, SubsiteLedgerSourceUsage, advSubRepo.creditCalls[0].SourceType)
}

type r4BatchImageRepoStub struct {
	BatchImageRepository
	mu   sync.Mutex
	jobs map[string]*BatchImageJob
}

func (r *r4BatchImageRepoStub) GetBatchImageJobByBatchID(_ context.Context, batchID string) (*BatchImageJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j, ok := r.jobs[batchID]; ok {
		cp := *j
		return &cp, nil
	}
	return nil, ErrBatchImageJobNotFound
}

func (r *r4BatchImageRepoStub) MarkBatchImageJobSettled(_ context.Context, params MarkBatchImageJobSettledParams) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := r.jobs[params.BatchID]
	cost := params.ActualCost
	j.ActualCost = &cost
	j.Status = BatchImageJobStatusCompleted
	return nil
}

type r4StaticBatchPricing struct{ price float64 }

func (p r4StaticBatchPricing) BatchImageUnitPrice(_ context.Context, _ *BatchImageJob) (float64, error) {
	return p.price, nil
}

func TestSubsiteR4_BatchImageAndMediaVideo_BonusVsBalanceIsolation(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	gid := int64(77)
	apiKeyID := int64(11)
	accountID := int64(55)
	bonusMode := SubsiteFundingModeBonusOnly
	balanceMode := SubsiteFundingModeBalanceOnly

	advSubRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {
				ID:                   subID,
				OwnerUserID:          1,
				Status:               SubsiteStatusActive,
				CommissionFreezeDays: 7,
			},
		},
	}
	bonusRepo := newR3BonusWalletRepoStub()
	_, err := bonusRepo.CreditFromRedeemAtomic(ctx, SubsiteBonusCreditInput{
		SubsiteID:    subID,
		UserID:       101,
		Amount:       decimal.NewFromFloat(10.0),
		RedeemCodeID: 1,
	})
	require.NoError(t, err)

	subSvc := NewSubsiteService(advSubRepo, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)
	billingRepo := &r4UsageBillingRepoRecorder{}
	usageRepo := &r4UsageLogRepoRecorder{}
	batchRepo := &r4BatchImageRepoStub{jobs: map[string]*BatchImageJob{
		"batch-bonus-1": {
			BatchID:                 "batch-bonus-1",
			UserID:                  101,
			APIKeyID:                &apiKeyID,
			AccountID:               &accountID,
			GroupID:                 &gid,
			Model:                   "gpt-image-1",
			Provider:                PlatformOpenAI,
			Status:                  BatchImageJobStatusSettling,
			ItemCount:               2,
			SuccessCount:            2,
			EstimatedCost:           5.0,
			BaseUnitPrice:           1.5,
			GroupRateMultiplier:     1.0,
			BatchDiscountMultiplier: 1.0,
			BillableUnitPrice:       1.5,
			SubsiteID:               &subID,
			SubsiteSelfOperated:     true,
			SubsiteFundingMode:      &bonusMode,
		},
		"batch-bal-1": {
			BatchID:                 "batch-bal-1",
			UserID:                  101,
			APIKeyID:                &apiKeyID,
			AccountID:               &accountID,
			GroupID:                 &gid,
			Model:                   "gpt-image-1",
			Provider:                PlatformOpenAI,
			Status:                  BatchImageJobStatusSettling,
			ItemCount:               2,
			SuccessCount:            2,
			EstimatedCost:           5.0,
			BaseUnitPrice:           1.5,
			GroupRateMultiplier:     1.0,
			BatchDiscountMultiplier: 1.0,
			BillableUnitPrice:       1.5,
			SubsiteID:               &subID,
			SubsiteSelfOperated:     true,
			SubsiteFundingMode:      &balanceMode,
		},
	}}

	svc := &BatchImageSettlementService{
		Repo:           batchRepo,
		BillingRepo:    billingRepo,
		UsageLogRepo:   usageRepo,
		Pricing:        r4StaticBatchPricing{price: 1.5},
		SubsiteService: subSvc,
		Config:         &config.Config{},
	}

	// 1. bonus_only batch settles directly to bonus wallet, skips CaptureBatchImageBalance & spread
	res1, err := svc.Settle(ctx, "batch-bonus-1")
	require.NoError(t, err)
	require.InDelta(t, 3.0, res1.ActualCost, 1e-9)
	require.Empty(t, billingRepo.batchHolds)
	balAfter, err := bonusRepo.GetBalance(ctx, subID, 101)
	require.NoError(t, err)
	require.Equal(t, "7.00000000", balAfter.StringFixed(8))
	require.Empty(t, advSubRepo.creditCalls)
	require.Len(t, usageRepo.logs, 1)
	require.NotNil(t, usageRepo.logs[0].SubsiteFundingMode)
	require.Equal(t, SubsiteFundingModeBonusOnly, *usageRepo.logs[0].SubsiteFundingMode)
	require.InDelta(t, 3.0, usageRepo.logs[0].SubsiteBonusDeducted, 1e-9)

	// 2. balance_only batch captures users.balance hold and credits 96% owner commission
	res2, err := svc.Settle(ctx, "batch-bal-1")
	require.NoError(t, err)
	require.InDelta(t, 3.0, res2.ActualCost, 1e-9)
	require.Len(t, billingRepo.batchHolds, 1)
	require.InDelta(t, 3.0, billingRepo.batchHolds[0].ActualAmount, 1e-9)
	require.Len(t, advSubRepo.creditCalls, 1)
	require.Equal(t, "2.88000000", advSubRepo.creditCalls[0].SpreadAmount.StringFixed(8))
	balStill, err := bonusRepo.GetBalance(ctx, subID, 101)
	require.NoError(t, err)
	require.Equal(t, "7.00000000", balStill.StringFixed(8))

	// 3. scaleVideoMediaIntent preserves bonus_only scaling
	intent := MediaBillingIntent{
		Command: UsageBillingCommand{
			SubsiteID:           &subID,
			SubsiteSelfOperated: true,
			SubsiteFundingMode:  SubsiteFundingModeBonusOnly,
			SubsiteBonusCost:    2.0,
		},
		Usage:               UsageLog{},
		RawAmounts:          [5]float64{2.0, 0, 2.0, 2.0, 0},
		SubsiteSelfOperated: true,
		SubsiteFundingMode:  SubsiteFundingModeBonusOnly,
	}
	scaled := scaleVideoMediaIntent(intent, 2.5, 5)
	require.InDelta(t, 5.0, scaled.Command.SubsiteBonusCost, 1e-9)
	require.InDelta(t, 5.0, scaled.Usage.SubsiteBonusDeducted, 1e-9)
	require.Zero(t, scaled.Command.BalanceCost)
}

type r4ThreadSafeCostCalculatorStub struct {
	mu              sync.Mutex
	perUnitPrice    float64
	outputUnitPrice float64
}

func (s *r4ThreadSafeCostCalculatorStub) CalculateCostUnified(input CostInput) (*CostBreakdown, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.perUnitPrice > 0 {
		units := input.UsageUnits
		if units <= 0 {
			units = float64(input.RequestCount)
		}
		if units <= 0 {
			units = 1
		}
		return &CostBreakdown{
			ActualCost:  s.perUnitPrice * units * input.RateMultiplier,
			BillingMode: string(BillingModeImage),
		}, nil
	}
	cost := 0.003
	if input.Tokens.InputTokens > 0 {
		cost += 0.010
	}
	cost += float64(input.Tokens.OutputTokens) * s.outputUnitPrice
	return &CostBreakdown{
		ActualCost:  cost * input.RateMultiplier,
		BillingMode: string(BillingModeToken),
	}, nil
}

func TestSubsiteR4_PreauthBonusExhaustionAndConcurrentRace(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	bonusRepo := newR3BonusWalletRepoStub()
	_, err := bonusRepo.CreditFromRedeemAtomic(ctx, SubsiteBonusCreditInput{
		SubsiteID:    subID,
		UserID:       101,
		Amount:       decimal.NewFromFloat(5.0),
		RedeemCodeID: 1,
	})
	require.NoError(t, err)

	holdCache := newSubsiteBonusHoldStore()
	billingUserRepo := &r4UserRepoBasic{users: map[int64]*User{
		101: {ID: 101, Status: StatusActive, Balance: 0, SubsiteID: &subID},
	}}
	billingCache := NewBillingCacheService(nil, billingUserRepo, nil, nil, nil, nil, &config.Config{}, nil)
	billingCache.SetSubsiteBonusRepository(bonusRepo)
	billingCache.bonusHolds = holdCache

	recorder := &preauthorizationCallRecorder{}
	calc := &r4ThreadSafeCostCalculatorStub{
		perUnitPrice:    1.5, // Each Preauthorize costs 1.50
		outputUnitPrice: 0.1,
	}
	repoStub := &preauthorizationRepositoryStub{recorder: recorder}
	// Even with global BalancePreauthorizationEnabled = false, bonus_only MUST preauthorize!
	preauthSvc := &BalancePreauthorizationService{
		cfg: &config.Config{
			RunMode: config.RunModeStandard,
			Billing: config.BillingConfig{BalancePreauthorizationEnabled: false},
		},
		costCalculator:   calc,
		switchSource:     billingCache,
		subsiteBonusRepo: bonusRepo,
		bonusHolds:       holdCache,
		repo:             repoStub,
	}

	snapBonus := &SubsiteSelfOperatedSnapshot{
		SubsiteID:      subID,
		GroupID:        77,
		FundingMode:    SubsiteFundingModeBonusOnly,
		IsSelfOperated: true,
	}
	ctxBonus := WithSubsiteSelfOperatedSnapshot(ctx, snapBonus)
	require.True(t, preauthSvc.RequiresPreauthorizationForContext(ctxBonus, BillingTypeBalance))

	// 1. Concurrent -race Preauthorize against $5.00 bonus wallet ($1.50 per request => at most 3 succeed!)
	const workers = 12
	var wg sync.WaitGroup
	var okGuards []*BalancePreauthorizationGuard
	var guardsMu sync.Mutex
	var rejectedCnt atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			g, pErr := preauthSvc.Preauthorize(ctxBonus, BalancePreauthorizationRequest{
				RequestID:                "bonus-race-" + string(rune('a'+idx)),
				APIKeyID:                 1,
				UserID:                   101,
				AuthorizationFingerprint: "fp-bonus-race",
				BillingType:              BillingTypeBalance,
				EstimateKind:             PreauthorizationEstimatePerRequest,
				PerRequestEstimate:       PerRequestPreauthorizationEstimate{RequestCount: 1},
				SubsiteBonusSnapshot:     snapBonus,
				CostInput:                CostInput{Model: "gpt-4o", RequestCount: 1, RateMultiplier: 1.0},
			})
			if pErr == nil && g != nil {
				guardsMu.Lock()
				okGuards = append(okGuards, g)
				guardsMu.Unlock()
			} else {
				rejectedCnt.Add(1)
			}
		}(i)
	}
	wg.Wait()

	require.Equal(t, 3, len(okGuards), "at most 3 holds of $1.50 fit in $5.00 bonus balance")
	require.Equal(t, int32(workers-3), rejectedCnt.Load())
	for _, g := range okGuards {
		require.NoError(t, g.Refund(ctxBonus))
	}
	heldAfter := holdCache.HeldTotal(subID, 101)
	require.InDelta(t, 0.0, heldAfter, 1e-9)

	// 2. Streaming observer aborts cleanly with ErrBalanceWithholdingFailed when output exhausts bonus!
	streamCalc := &r4ThreadSafeCostCalculatorStub{
		outputUnitPrice: 0.25, // Initial input hold ~$0.263, 10 output tokens -> $2.513, 25 output tokens -> $6.263 > $5.00!
	}
	preauthSvc.costCalculator = streamCalc
	guard, err := preauthSvc.Preauthorize(ctxBonus, BalancePreauthorizationRequest{
		RequestID:                 "bonus-stream-exhaust",
		APIKeyID:                  1,
		UserID:                    101,
		AuthorizationFingerprint:  "fp-bonus-stream",
		BillingType:               BillingTypeBalance,
		InitialOutputWindowTokens: 1,
		SubsiteBonusSnapshot:      snapBonus,
		CostInput:                 CostInput{Model: "gpt-4o", Tokens: UsageTokens{InputTokens: 10}, RateMultiplier: 1.0},
	})
	require.NoError(t, err)
	require.NotNil(t, guard)

	// 10 output tokens (~$2.51 <= $5.00) succeeds
	require.NoError(t, guard.ObserveStreamingOutput(ctxBonus, 10))
	// 25 output tokens (~$6.26 > $5.00) MUST abort with ErrBalanceWithholdingFailed!
	err = guard.ObserveStreamingOutput(ctxBonus, 25)
	require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
	require.NoError(t, guard.Refund(ctxBonus))
}

func TestSubsiteR4_TopUpFixedAmountBonusOnlyWithoutLiveWallet(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	bonusRepo := newR3BonusWalletRepoStub()
	_, err := bonusRepo.CreditFromRedeemAtomic(ctx, SubsiteBonusCreditInput{
		SubsiteID:    subID,
		UserID:       101,
		Amount:       decimal.NewFromFloat(5.0),
		RedeemCodeID: 1,
	})
	require.NoError(t, err)

	holdCache := newSubsiteBonusHoldStore()
	billingCache := NewBillingCacheService(nil, &r4UserRepoBasic{users: map[int64]*User{
		101: {ID: 101, Status: StatusActive},
	}}, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)
	billingCache.SetSubsiteBonusRepository(bonusRepo)
	billingCache.bonusHolds = holdCache

	// wallet is intentionally nil (simulating bonus_only without live_wallet dependency)
	preauthSvc := &BalancePreauthorizationService{
		cfg:              &config.Config{RunMode: config.RunModeStandard},
		switchSource:     billingCache,
		subsiteBonusRepo: bonusRepo,
		bonusHolds:       holdCache,
	}

	snapBonus := &SubsiteSelfOperatedSnapshot{
		SubsiteID:      subID,
		GroupID:        77,
		FundingMode:    SubsiteFundingModeBonusOnly,
		IsSelfOperated: true,
	}
	ctxBonus := WithSubsiteSelfOperatedSnapshot(ctx, snapBonus)
	guard, err := preauthSvc.PreauthorizeFixedAmount(ctxBonus, "fixed-bonus-topup", 1, 101, "fp-fixed", 1.5)
	require.NoError(t, err)
	require.NotNil(t, guard)
	require.InDelta(t, 1.5, guard.HoldAmount(), 1e-9)

	// TopUp within bonus balance succeeds even when service.wallet == nil
	require.NoError(t, guard.TopUpFixedAmount(ctxBonus, 4.0))
	require.InDelta(t, 4.0, guard.HoldAmount(), 1e-9)
	require.InDelta(t, 4.0, holdCache.HeldTotal(subID, 101), 1e-9)

	// TopUp exceeding bonus balance ($5.00) rejects cleanly with ErrBalanceWithholdingFailed
	err = guard.TopUpFixedAmount(ctxBonus, 6.0)
	require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
	require.InDelta(t, 4.0, guard.HoldAmount(), 1e-9)

	require.NoError(t, guard.Refund(ctxBonus))
	require.InDelta(t, 0.0, holdCache.HeldTotal(subID, 101), 1e-9)
}

func TestSubsiteR4_StaleSnapshotGroupMismatchIgnored(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	modeBonus := SubsiteFundingModeBonusOnly
	rate := 2.75

	staleBonusSnap := &SubsiteSelfOperatedSnapshot{
		SubsiteID:      subID,
		GroupID:        77,
		FundingMode:    modeBonus,
		EffectiveRate:  &rate,
		IsSelfOperated: true,
	}
	otherNormalGroup := &Group{
		ID:             88,
		Platform:       PlatformOpenAI,
		Status:         StatusActive,
		RateMultiplier: 1.0,
	}
	otherKey := &APIKey{
		ID:      1,
		UserID:  101,
		GroupID: &otherNormalGroup.ID,
		Group:   otherNormalGroup,
	}

	// Context carries stale group-77 bonus snapshot alongside ctxkey.Group = group-88 (normal).
	mismatchedCtx := WithSubsiteSelfOperatedSnapshot(ctx, staleBonusSnap)
	mismatchedCtx = ContextWithAPIKeyRoute(mismatchedCtx, otherKey)

	preauthSvc := &BalancePreauthorizationService{
		cfg: &config.Config{
			RunMode: config.RunModeStandard,
			Billing: config.BillingConfig{BalancePreauthorizationEnabled: false},
		},
		costCalculator: &r4ThreadSafeCostCalculatorStub{perUnitPrice: 1.0},
	}

	// 1. RequiresPreauthorizationForContext must NOT treat group 88 as bonus_only!
	require.False(t, preauthSvc.RequiresPreauthorizationForContext(mismatchedCtx, BillingTypeBalance))

	// 2. Preauthorize with PREAUTH=false must skip (return nil, nil) instead of taking bonus_only path!
	g, err := preauthSvc.Preauthorize(mismatchedCtx, BalancePreauthorizationRequest{
		RequestID:                "mismatch-req",
		APIKeyID:                 1,
		UserID:                   101,
		AuthorizationFingerprint: "fp",
		BillingType:              BillingTypeBalance,
		EstimateKind:             PreauthorizationEstimatePerRequest,
		PerRequestEstimate:       PerRequestPreauthorizationEstimate{RequestCount: 1},
		CostInput:                CostInput{Model: "gpt-4o", GroupID: &otherNormalGroup.ID, Group: otherNormalGroup, RateMultiplier: 1.0},
	})
	require.NoError(t, err)
	require.Nil(t, g)

	// 3. PreauthorizeFixedAmountForTeam with PREAUTH=false must skip instead of reserving bonus!
	gFixed, err := preauthSvc.PreauthorizeFixedAmountForTeam(mismatchedCtx, "mismatch-fixed", 1, 101, nil, "fp-fixed", 1.0)
	require.NoError(t, err)
	require.Nil(t, gFixed)

	// 4. PreauthorizeDirectPGHoldForTeam with PREAUTH=true must NOT skip as bonus_only when ctxkey.Group is group-88!
	preauthSvc.cfg.Billing.BalancePreauthorizationEnabled = true
	_, err = preauthSvc.PreauthorizeDirectPGHoldForTeam(mismatchedCtx, "mismatch-pg", 1, 101, nil, 1.0)
	require.Error(t, err, "mismatched bonus_only snapshot must not bypass live_wallet PreauthorizeDirectPGHoldForTeam")

	// 5. BalancePreauthorizationCostInput must NOT apply stale group-77 EffectiveRate (2.75) to group 88 (1.0)!
	gwSvc := &GatewayService{cfg: &config.Config{}}
	ci1 := gwSvc.BalancePreauthorizationCostInput(mismatchedCtx, otherKey, "gpt-4o", time.Now(), "")
	require.InDelta(t, 1.0, ci1.RateMultiplier, 1e-9)
	oaiSvc := &OpenAIGatewayService{cfg: &config.Config{}}
	ci2 := oaiSvc.BalancePreauthorizationCostInput(mismatchedCtx, otherKey, "gpt-4o", time.Now(), "")
	require.InDelta(t, 1.0, ci2.RateMultiplier, 1e-9)

	// 6. ClearSubsiteSelfOperatedSnapshot explicitly clears parent snapshot!
	clearedCtx := ClearSubsiteSelfOperatedSnapshot(WithSubsiteSelfOperatedSnapshot(ctx, staleBonusSnap))
	_, hasSnap := SubsiteSelfOperatedSnapshotFromContext(clearedCtx)
	require.False(t, hasSnap)
}

type r4ThreadSafeBatchRepo struct {
	*fakeBatchImageRepository
	mu sync.Mutex
}

func (r *r4ThreadSafeBatchRepo) GetBatchImageJobByIdempotencyKey(ctx context.Context, userID, apiKeyID int64, key string) (*BatchImageJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.GetBatchImageJobByIdempotencyKey(ctx, userID, apiKeyID, key)
}

func (r *r4ThreadSafeBatchRepo) CreateBatchImageJob(ctx context.Context, params CreateBatchImageJobParams) (*BatchImageJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, err := r.fakeBatchImageRepository.CreateBatchImageJob(ctx, params)
	if err != nil {
		return nil, err
	}
	job.GroupID = params.GroupID
	job.SubsiteID = params.SubsiteID
	job.SubsiteSelfOperated = params.SubsiteSelfOperated
	job.SubsiteFundingMode = params.SubsiteFundingMode
	job.SubsiteEffectiveRate = params.SubsiteEffectiveRate
	cp := *job
	return &cp, nil
}

func (r *r4ThreadSafeBatchRepo) GetBatchImageJobByBatchID(ctx context.Context, batchID string) (*BatchImageJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, err := r.fakeBatchImageRepository.GetBatchImageJobByBatchID(ctx, batchID)
	if err != nil {
		return nil, err
	}
	cp := *job
	return &cp, nil
}

func (r *r4ThreadSafeBatchRepo) GetBatchImageJobByBatchIDForOwner(ctx context.Context, userID, apiKeyID int64, batchID string) (*BatchImageJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, err := r.fakeBatchImageRepository.GetBatchImageJobByBatchIDForOwner(ctx, userID, apiKeyID, batchID)
	if err != nil {
		return nil, err
	}
	cp := *job
	return &cp, nil
}

func (r *r4ThreadSafeBatchRepo) RecordBatchImageJobSubmitFailure(ctx context.Context, batchID, code, message string, terminal bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.RecordBatchImageJobSubmitFailure(ctx, batchID, code, message, terminal)
}

func (r *r4ThreadSafeBatchRepo) BulkCreateBatchImageItems(ctx context.Context, items []CreateBatchImageItemParams) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.BulkCreateBatchImageItems(ctx, items)
}

func (r *r4ThreadSafeBatchRepo) TransitionBatchImageJobStatus(ctx context.Context, batchID, toStatus string, opts BatchImageTransitionOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.TransitionBatchImageJobStatus(ctx, batchID, toStatus, opts)
}

func (r *r4ThreadSafeBatchRepo) TouchBatchImageJobSubmitting(ctx context.Context, batchID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.TouchBatchImageJobSubmitting(ctx, batchID)
}

func (r *r4ThreadSafeBatchRepo) UpdateBatchImageJobProviderSubmit(ctx context.Context, params UpdateBatchImageJobProviderSubmitParams) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.UpdateBatchImageJobProviderSubmit(ctx, params)
}

func (r *r4ThreadSafeBatchRepo) MarkBatchImageJobSettled(ctx context.Context, params MarkBatchImageJobSettledParams) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.MarkBatchImageJobSettled(ctx, params)
}

func (r *r4ThreadSafeBatchRepo) SetBatchImageJobSettlementFailed(ctx context.Context, batchID, code, message string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.SetBatchImageJobSettlementFailed(ctx, batchID, code, message)
}

func (r *r4ThreadSafeBatchRepo) AppendBatchImageEvent(ctx context.Context, batchID, eventType string, payload any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.AppendBatchImageEvent(ctx, batchID, eventType, payload)
}

func (r *r4ThreadSafeBatchRepo) MarkBatchImageJobUserDeleted(ctx context.Context, userID, apiKeyID int64, batchID string, deletedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.MarkBatchImageJobUserDeleted(ctx, userID, apiKeyID, batchID, deletedAt)
}

func (r *r4ThreadSafeBatchRepo) SumOutstandingHoldByAPIKey(ctx context.Context, userID, apiKeyID int64) (float64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fakeBatchImageRepository.SumOutstandingHoldByAPIKey(ctx, userID, apiKeyID)
}

type r4ThreadSafeBatchQueue struct {
	mu       sync.Mutex
	enqueued []string
}

func (q *r4ThreadSafeBatchQueue) Enqueue(_ context.Context, batchID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.enqueued = append(q.enqueued, batchID)
	return nil
}

func (q *r4ThreadSafeBatchQueue) Reserve(context.Context, time.Duration) (ReservedBatchImageJob, error) {
	return ReservedBatchImageJob{}, ErrBatchImageQueueEmpty
}
func (q *r4ThreadSafeBatchQueue) RequeueAfter(context.Context, string, time.Duration) error {
	return nil
}
func (q *r4ThreadSafeBatchQueue) Ack(context.Context, string) error       { return nil }
func (q *r4ThreadSafeBatchQueue) Heartbeat(context.Context, string) error { return nil }
func (q *r4ThreadSafeBatchQueue) MoveDueDelayedToReady(context.Context, int) (int, error) {
	return 0, nil
}
func (q *r4ThreadSafeBatchQueue) RecoverStaleActive(context.Context, time.Duration, int) (int, error) {
	return 0, nil
}
func (q *r4ThreadSafeBatchQueue) TryAcquireJobLock(context.Context, string, time.Duration) (BatchImageJobLock, bool, error) {
	return nil, false, nil
}

type r4ThreadSafeBatchProvider struct {
	name string
	seq  atomic.Int64
}

func (p *r4ThreadSafeBatchProvider) Name() string                  { return p.name }
func (p *r4ThreadSafeBatchProvider) SupportsAccount(*Account) bool { return true }

func (p *r4ThreadSafeBatchProvider) Submit(_ context.Context, job *BatchImageJob, _ *Account, _ BatchImageInput) (*BatchProviderJob, error) {
	idx := p.seq.Add(1)
	return &BatchProviderJob{
		ProviderJobName: "batches/job-" + job.BatchID + "-" + string(rune('0'+idx%10)),
	}, nil
}

func (p *r4ThreadSafeBatchProvider) Get(context.Context, *BatchImageJob, *Account) (*BatchProviderStatus, error) {
	return &BatchProviderStatus{InternalState: BatchProviderStateQueued}, nil
}

func (p *r4ThreadSafeBatchProvider) OpenResult(context.Context, *BatchImageJob, *Account) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader("")), "application/jsonl", nil
}

func (p *r4ThreadSafeBatchProvider) Cancel(context.Context, *BatchImageJob, *Account) error {
	return nil
}

func (p *r4ThreadSafeBatchProvider) Cleanup(context.Context, *BatchImageJob, *Account, CleanupTarget) error {
	return nil
}

type r4ThreadSafeBatchAuthCache struct {
	mu sync.Mutex
}

func (c *r4ThreadSafeBatchAuthCache) InvalidateAuthCacheByKey(context.Context, string) {}
func (c *r4ThreadSafeBatchAuthCache) InvalidateAuthCacheByHash(context.Context, string) {
}
func (c *r4ThreadSafeBatchAuthCache) InvalidateAuthCacheForAPIKey(context.Context, *APIKey) {
}
func (c *r4ThreadSafeBatchAuthCache) InvalidateAuthCacheByUserID(context.Context, int64) {}
func (c *r4ThreadSafeBatchAuthCache) InvalidateAuthCacheByGroupID(context.Context, int64) {
}

type r4BatchGroupPricingRepo struct {
	group *Group
}

func (r *r4BatchGroupPricingRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	if r.group != nil && r.group.ID == id {
		cp := *r.group
		return &cp, nil
	}
	return nil, ErrGroupNotFound
}

func TestSubsiteR4_BatchImageBonusOnlyConcurrentRaceAndRelease(t *testing.T) {
	ctx := context.Background()
	subID := int64(10)
	groupID := int64(77)
	modeBonus := SubsiteFundingModeBonusOnly

	bonusRepo := newR3BonusWalletRepoStub()
	_, err := bonusRepo.CreditFromRedeemAtomic(ctx, SubsiteBonusCreditInput{
		SubsiteID:    subID,
		UserID:       101,
		Amount:       decimal.NewFromFloat(5.0), // $5.00 bonus balance
		RedeemCodeID: 1,
	})
	require.NoError(t, err)

	subSvc := NewSubsiteService(newR3SubsiteRepo(), nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)

	billingCache := NewBillingCacheService(nil, &r4UserRepoBasic{users: map[int64]*User{
		101: {ID: 101, Status: StatusActive, Balance: 0, SubsiteID: &subID},
	}}, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)
	billingCache.SetSubsiteBonusRepository(bonusRepo)

	group := &Group{
		ID:                           groupID,
		Platform:                     PlatformGemini,
		Status:                       StatusActive,
		AllowBatchImageGeneration:    true,
		BatchImageDiscountMultiplier: 0.5,
		BatchImageHoldMultiplier:     0.6,
		RateMultiplier:               1.0,
		SubsiteID:                    &subID,
		SelfOperatedFundingMode:      &modeBonus,
	}
	acc := testBatchImageAccount(101, AccountTypeAPIKey)
	acc.SubsiteID = &subID

	repo := &r4ThreadSafeBatchRepo{fakeBatchImageRepository: newFakeBatchImageRepository()}
	geminiProvider := &r4ThreadSafeBatchProvider{name: BatchImageProviderGeminiAPI}
	cfg := &config.Config{
		RunMode: config.RunModeStandard,
		BatchImage: config.BatchImageConfig{
			Enabled:                 true,
			MaxItemsPerJobDefault:   10,
			MaxPromptCharsPerItem:   100,
			DefaultResponseMimeType: "image/png",
			DefaultImageSize:        "1K",
		},
	}

	// Unit price = 2.00; 2 items * 2.00 * holdMultiplier(0.6) = 2.40? Wait: check HoldMultiplier in resolvePricingSnapshot:
	// unitPrice=2.0 -> 2 items * 2.0 * 0.5 (batchDiscount) * 1.2 (holdMultiplier/discount=0.6/0.5) => let's check:
	// With 2 items and unitPrice=1.0, BillableUnitPrice = 0.5, HoldUnitPrice = 0.6 => HoldAmount = 1.20? Or 2.00 * 0.6 = 1.20!
	// Even better: with unitPrice = 4.0 and 1 item: BillableUnitPrice = 2.0, HoldAmount = 4.0 * 0.6 = 2.40!
	// At $2.40 hold per batch against $5.00 bonus balance, at most 2 concurrent submissions fit ($4.80 <= $5.00 < $7.20)!
	publicSvc := &BatchImagePublicService{
		Repo:             repo,
		AccountRepo:      &publicBatchImageAccountRepo{accounts: []Account{acc}},
		GroupRepo:        &r4BatchGroupPricingRepo{group: group},
		Queue:            &r4ThreadSafeBatchQueue{},
		ProviderRegistry: NewBatchImageProviderRegistry(geminiProvider),
		Pricing:          &fakeBatchImagePricingResolver{unitPrice: 4.0},
		BillingRepo:      &fakeBatchImageBillingRepo{},
		BillingCache:     billingCache,
		AuthCache:        &r4ThreadSafeBatchAuthCache{},
		SubsiteService:   subSvc,
		Config:           cfg,
	}

	owner := BatchImageOwner{
		UserID:   101,
		APIKeyID: 22,
		GroupID:  &groupID,
		APIKey:   &APIKey{ID: 22, UserID: 101, GroupID: &groupID, Group: group},
	}
	const workers = 10
	var wg sync.WaitGroup
	var succeeded []*BatchImagePublicBatch
	var succMu sync.Mutex
	var insufficientCnt atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := BatchImageSubmitRequest{
				Model: "gemini-3-pro-image-preview",
				Items: []BatchImageSubmitItem{{CustomID: "item-1", Prompt: "cat"}},
			}
			res, subErr := publicSvc.SubmitWithPreCreateCheck(ctx, owner, req, "", nil)
			if subErr == nil && res != nil {
				succMu.Lock()
				succeeded = append(succeeded, res)
				succMu.Unlock()
			} else if errors.Is(subErr, ErrBatchImageInsufficientBalance) {
				insufficientCnt.Add(1)
			} else {
				t.Errorf("unexpected submit error: %v", subErr)
			}
		}()
	}
	wg.Wait()

	require.Equal(t, 2, len(succeeded), "at most 2 concurrent $2.40 bonus holds fit in $5.00 bonus balance")
	require.Equal(t, int32(workers-2), insufficientCnt.Load())
	heldBeforeSettle := billingCache.ensureBonusHoldStore().HeldTotal(subID, 101)
	require.Greater(t, heldBeforeSettle, 4.0)

	// Settle first batch -> debits actual cost and releases its bonus hold!
	batch1 := succeeded[0].ID
	repo.mu.Lock()
	job1 := repo.fakeBatchImageRepository.jobs[batch1]
	job1.Status = BatchImageJobStatusSettling
	job1.SuccessCount = 1
	job1.FailCount = 0
	repo.mu.Unlock()

	settlementSvc := &BatchImageSettlementService{
		Repo:           repo,
		BillingRepo:    &fakeBatchImageBillingRepo{},
		UsageLogRepo:   &r4UsageLogRepoRecorder{},
		Pricing:        &fakeBatchImagePricingResolver{unitPrice: 4.0},
		BillingCache:   billingCache,
		AuthCache:      &r4ThreadSafeBatchAuthCache{},
		SubsiteService: subSvc,
		Config:         cfg,
	}
	settleRes, err := settlementSvc.Settle(ctx, batch1)
	require.NoError(t, err)
	require.InDelta(t, 2.0, settleRes.ActualCost, 1e-9)

	// Cancel second batch (with no provider job name so it releases immediately) -> releases remaining bonus hold!
	batch2 := succeeded[1].ID
	repo.mu.Lock()
	repo.fakeBatchImageRepository.jobs[batch2].ProviderJobName = nil
	repo.mu.Unlock()
	_, err = publicSvc.Cancel(ctx, owner, batch2)
	require.NoError(t, err)

	require.InDelta(t, 0.0, billingCache.ensureBonusHoldStore().HeldTotal(subID, 101), 1e-9)
	balAfter, err := bonusRepo.GetBalance(ctx, subID, 101)
	require.NoError(t, err)
	balAfterFloat, _ := balAfter.Float64()
	require.InDelta(t, 3.0, balAfterFloat, 1e-9)
}
