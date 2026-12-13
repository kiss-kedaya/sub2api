package service

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

const defaultSubsiteBonusHoldTTL = 15 * time.Minute

// SubsiteBonusInflightCache optionally backs inflight subsite bonus wallet holds
// in Redis so concurrent requests across processes cannot overdraft bonus balance.
type SubsiteBonusInflightCache interface {
	ReserveSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error)
	TopUpSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string, targetAmount, balance float64, ttl time.Duration) (bool, error)
	ReleaseSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string) error
	SubsiteBonusHeldTotal(ctx context.Context, subsiteID, userID int64) (float64, error)
}

type subsiteBonusHoldKey struct {
	subsiteID int64
	userID    int64
}

type subsiteBonusHoldEntry struct {
	amount    float64
	expiresAt time.Time
}

// subsiteBonusHoldStore provides an atomic in-process bonus reservation store
// used directly in tests without Redis and as fallback when Redis cache is absent.
type subsiteBonusHoldStore struct {
	mu    sync.Mutex
	holds map[subsiteBonusHoldKey]map[string]subsiteBonusHoldEntry
}

func newSubsiteBonusHoldStore() *subsiteBonusHoldStore {
	return &subsiteBonusHoldStore{
		holds: make(map[subsiteBonusHoldKey]map[string]subsiteBonusHoldEntry),
	}
}

func (s *subsiteBonusHoldStore) purgeLocked(key subsiteBonusHoldKey, now time.Time) map[string]subsiteBonusHoldEntry {
	entries := s.holds[key]
	if len(entries) == 0 {
		return entries
	}
	for id, entry := range entries {
		if !entry.expiresAt.After(now) {
			delete(entries, id)
		}
	}
	if len(entries) == 0 {
		delete(s.holds, key)
		return nil
	}
	return entries
}

func (s *subsiteBonusHoldStore) Reserve(subsiteID, userID int64, requestID string, balance, amount float64, ttl time.Duration) (bool, float64) {
	if s == nil || subsiteID <= 0 || userID <= 0 || requestID == "" {
		return false, 0
	}
	if ttl <= 0 {
		ttl = defaultSubsiteBonusHoldTTL
	}
	if amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return false, 0
	}
	now := time.Now()
	key := subsiteBonusHoldKey{subsiteID: subsiteID, userID: userID}

	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.purgeLocked(key, now)

	var otherSum float64
	for id, entry := range entries {
		if id == requestID {
			continue
		}
		otherSum += entry.amount
	}
	available := balance - otherSum
	if balance <= 0 || available <= 0 || available+1e-12 < amount {
		return false, otherSum
	}
	if entries == nil {
		entries = make(map[string]subsiteBonusHoldEntry)
		s.holds[key] = entries
	}
	entries[requestID] = subsiteBonusHoldEntry{
		amount:    amount,
		expiresAt: now.Add(ttl),
	}
	return true, otherSum + amount
}

func (s *subsiteBonusHoldStore) TopUp(subsiteID, userID int64, requestID string, balance, targetAmount float64, ttl time.Duration) bool {
	if s == nil || subsiteID <= 0 || userID <= 0 || requestID == "" {
		return false
	}
	if ttl <= 0 {
		ttl = defaultSubsiteBonusHoldTTL
	}
	if targetAmount < 0 || math.IsNaN(targetAmount) || math.IsInf(targetAmount, 0) {
		return false
	}
	now := time.Now()
	key := subsiteBonusHoldKey{subsiteID: subsiteID, userID: userID}

	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.purgeLocked(key, now)

	var otherSum float64
	var current float64
	for id, entry := range entries {
		if id == requestID {
			current = entry.amount
			continue
		}
		otherSum += entry.amount
	}
	if targetAmount < current {
		targetAmount = current
	}
	if balance <= 0 || (balance-otherSum)+1e-12 < targetAmount {
		return false
	}
	if entries == nil {
		entries = make(map[string]subsiteBonusHoldEntry)
		s.holds[key] = entries
	}
	entries[requestID] = subsiteBonusHoldEntry{
		amount:    targetAmount,
		expiresAt: now.Add(ttl),
	}
	return true
}

func (s *subsiteBonusHoldStore) Release(subsiteID, userID int64, requestID string) {
	if s == nil || subsiteID <= 0 || userID <= 0 || requestID == "" {
		return
	}
	key := subsiteBonusHoldKey{subsiteID: subsiteID, userID: userID}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.holds[key]
	if entries == nil {
		return
	}
	delete(entries, requestID)
	if len(entries) == 0 {
		delete(s.holds, key)
	}
}

func (s *subsiteBonusHoldStore) HeldTotal(subsiteID, userID int64) float64 {
	if s == nil || subsiteID <= 0 || userID <= 0 {
		return 0
	}
	now := time.Now()
	key := subsiteBonusHoldKey{subsiteID: subsiteID, userID: userID}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.purgeLocked(key, now)
	var sum float64
	for _, entry := range entries {
		sum += entry.amount
	}
	return sum
}

func (s *BillingCacheService) ensureBonusHoldStore() *subsiteBonusHoldStore {
	if s == nil {
		return nil
	}
	s.bonusHoldsMu.Lock()
	defer s.bonusHoldsMu.Unlock()
	if s.bonusHolds == nil {
		s.bonusHolds = newSubsiteBonusHoldStore()
	}
	return s.bonusHolds
}

// ReserveSubsiteBonusHold atomically reserves amount against balance for (subsiteID, userID)
// using the Redis SubsiteBonusInflightCache when available or the in-process bonusHoldStore.
func (s *BillingCacheService) ReserveSubsiteBonusHold(
	ctx context.Context,
	subsiteID, userID int64,
	requestID string,
	balance, amount float64,
	ttl time.Duration,
) error {
	if s == nil {
		return ErrBillingServiceUnavailable
	}
	if subsiteID <= 0 || userID <= 0 || strings.TrimSpace(requestID) == "" || amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return ErrInvalidBillingPreauthorizationEstimate
	}
	if balance <= 0 || balance+1e-12 < amount {
		return ErrSubsiteBonusInsufficient
	}
	if ttl <= 0 {
		ttl = defaultSubsiteBonusHoldTTL
	}
	if rc, ok := s.cache.(SubsiteBonusInflightCache); ok && rc != nil {
		allowed, _, err := rc.ReserveSubsiteBonusHold(ctx, subsiteID, userID, requestID, amount, balance, ttl)
		if err != nil {
			return ErrBillingServiceUnavailable.WithCause(err)
		}
		if !allowed {
			return ErrSubsiteBonusInsufficient
		}
		return nil
	}
	store := s.ensureBonusHoldStore()
	if allowed, _ := store.Reserve(subsiteID, userID, requestID, balance, amount, ttl); !allowed {
		return ErrSubsiteBonusInsufficient
	}
	return nil
}

// ReleaseSubsiteBonusHold releases a previously reserved subsite bonus hold.
func (s *BillingCacheService) ReleaseSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string) {
	if s == nil || subsiteID <= 0 || userID <= 0 || strings.TrimSpace(requestID) == "" {
		return
	}
	if rc, ok := s.cache.(SubsiteBonusInflightCache); ok && rc != nil {
		_ = rc.ReleaseSubsiteBonusHold(ctx, subsiteID, userID, requestID)
		return
	}
	if store := s.ensureBonusHoldStore(); store != nil {
		store.Release(subsiteID, userID, requestID)
	}
}

func (s *BalancePreauthorizationService) bonusHoldCache() SubsiteBonusInflightCache {
	if s != nil && s.switchSource != nil && s.switchSource.cache != nil {
		if rc, ok := s.switchSource.cache.(SubsiteBonusInflightCache); ok && rc != nil {
			return rc
		}
	}
	return nil
}

func (s *BalancePreauthorizationService) resolveBonusRepo() SubsiteBonusRepository {
	if s == nil {
		return nil
	}
	if s.subsiteBonusRepo != nil {
		return s.subsiteBonusRepo
	}
	if s.switchSource != nil {
		return s.switchSource.subsiteBonusRepo
	}
	return nil
}

func (s *BalancePreauthorizationService) resolveBonusHoldStore() *subsiteBonusHoldStore {
	if s == nil {
		return nil
	}
	if s.bonusHolds != nil {
		return s.bonusHolds
	}
	if s.switchSource != nil && s.switchSource.bonusHolds != nil {
		return s.switchSource.bonusHolds
	}
	return nil
}

func (s *BalancePreauthorizationService) preauthorizeSubsiteBonus(
	ctx context.Context,
	request BalancePreauthorizationRequest,
	snap *SubsiteSelfOperatedSnapshot,
) (*BalancePreauthorizationGuard, error) {
	if err := validateBalancePreauthorizationRequest(&request); err != nil {
		return nil, balancePreauthorizationUnavailable(err)
	}
	if snap == nil || !snap.IsSelfOperated || snap.SubsiteID <= 0 {
		return nil, ErrBalanceWithholdingFailed
	}
	ctx = nonNilContext(ctx)
	var holdAmount float64
	var outputWindow int
	var outputUnitPrice float64
	if s.costCalculator != nil {
		estimate, err := s.estimateHold(ctx, request)
		if err != nil {
			return nil, balancePreauthorizationUnavailable(err)
		}
		holdAmount = estimate.HoldAmount
		outputWindow = estimate.OutputWindow
		outputUnitPrice = estimate.OutputUnitPrice
	}
	requestID := strings.TrimSpace(request.RequestID)
	attemptID := BalancePreauthorizationAttemptID(requestID, request.APIKeyID)
	if err := s.reserveSubsiteBonusHold(ctx, snap.SubsiteID, request.UserID, attemptID, holdAmount); err != nil {
		return nil, err
	}
	core := &balancePreauthorizationGuardCore{
		service:        s,
		requestID:      requestID,
		apiKeyID:       request.APIKeyID,
		userID:         request.UserID,
		attemptID:      attemptID,
		holdAmount:     holdAmount,
		outputWindow:   outputWindow,
		ownerToken:     1,
		terminalState:  balancePreauthorizationGuardActive,
		isSubsiteBonus: true,
		subsiteID:      snap.SubsiteID,
	}
	if outputWindow > 0 && outputUnitPrice > 0 {
		core.outputHoldTracker = NewBillingOutputHoldTracker(
			outputWindow,
			outputWindow,
			holdAmount,
			outputUnitPrice,
			1,
		)
	}
	return &BalancePreauthorizationGuard{core: core, ownerToken: 1}, nil
}

func (s *BalancePreauthorizationService) preauthorizeSubsiteBonusFixed(
	ctx context.Context,
	snap *SubsiteSelfOperatedSnapshot,
	requestID string,
	apiKeyID, userID int64,
	holdAmount float64,
) (*BalancePreauthorizationGuard, error) {
	if snap == nil || !snap.IsSelfOperated || snap.SubsiteID <= 0 {
		return nil, ErrBalanceWithholdingFailed
	}
	attemptID := BalancePreauthorizationAttemptID(requestID, apiKeyID)
	if err := s.reserveSubsiteBonusHold(ctx, snap.SubsiteID, userID, attemptID, holdAmount); err != nil {
		return nil, err
	}
	core := &balancePreauthorizationGuardCore{
		service:        s,
		requestID:      requestID,
		apiKeyID:       apiKeyID,
		userID:         userID,
		attemptID:      attemptID,
		holdAmount:     holdAmount,
		ownerToken:     1,
		terminalState:  balancePreauthorizationGuardActive,
		isSubsiteBonus: true,
		subsiteID:      snap.SubsiteID,
	}
	return &BalancePreauthorizationGuard{core: core, ownerToken: 1}, nil
}

func (s *BalancePreauthorizationService) getSubsiteBonusBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	bonusRepo := s.resolveBonusRepo()
	if bonusRepo == nil {
		return decimal.Zero, errors.New("subsite bonus repository is unavailable")
	}
	if s.switchSource != nil {
		return s.switchSource.getSubsiteBonusBalanceWithRepo(ctx, bonusRepo, subsiteID, userID, false)
	}
	return bonusRepo.GetBalance(ctx, subsiteID, userID)
}

func (s *BalancePreauthorizationService) reserveSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, attemptID string, holdAmount float64) error {
	balDec, err := s.getSubsiteBonusBalance(ctx, subsiteID, userID)
	if err != nil {
		return balancePreauthorizationUnavailable(err)
	}
	bal, _ := balDec.Float64()
	if bal <= 0 {
		return ErrBalanceWithholdingFailed
	}
	if rc := s.bonusHoldCache(); rc != nil {
		allowed, _, rErr := rc.ReserveSubsiteBonusHold(ctx, subsiteID, userID, attemptID, holdAmount, bal, defaultSubsiteBonusHoldTTL)
		if rErr != nil {
			return balancePreauthorizationUnavailable(rErr)
		}
		if !allowed {
			return ErrBalanceWithholdingFailed
		}
		return nil
	}
	store := s.resolveBonusHoldStore()
	if store == nil {
		return balancePreauthorizationUnavailable(errors.New("subsite bonus hold store is unavailable"))
	}
	allowed, _ := store.Reserve(subsiteID, userID, attemptID, bal, holdAmount, defaultSubsiteBonusHoldTTL)
	if !allowed {
		return ErrBalanceWithholdingFailed
	}
	return nil
}

func (s *BalancePreauthorizationService) topUpSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, attemptID string, target float64) error {
	balDec, err := s.getSubsiteBonusBalance(ctx, subsiteID, userID)
	if err != nil {
		return balancePreauthorizationUnavailable(err)
	}
	bal, _ := balDec.Float64()
	if bal <= 0 {
		return ErrBalanceWithholdingFailed
	}
	if rc := s.bonusHoldCache(); rc != nil {
		allowed, rErr := rc.TopUpSubsiteBonusHold(ctx, subsiteID, userID, attemptID, target, bal, defaultSubsiteBonusHoldTTL)
		if rErr != nil {
			return balancePreauthorizationUnavailable(rErr)
		}
		if !allowed {
			return ErrBalanceWithholdingFailed
		}
		return nil
	}
	store := s.resolveBonusHoldStore()
	if store == nil {
		return balancePreauthorizationUnavailable(errors.New("subsite bonus hold store is unavailable"))
	}
	if !store.TopUp(subsiteID, userID, attemptID, bal, target, defaultSubsiteBonusHoldTTL) {
		return ErrBalanceWithholdingFailed
	}
	return nil
}

func (s *BalancePreauthorizationService) releaseSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, attemptID string) {
	if rc := s.bonusHoldCache(); rc != nil {
		_ = rc.ReleaseSubsiteBonusHold(ctx, subsiteID, userID, attemptID)
		return
	}
	if store := s.resolveBonusHoldStore(); store != nil {
		store.Release(subsiteID, userID, attemptID)
	}
}
