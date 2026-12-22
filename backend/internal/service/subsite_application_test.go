//go:build unit

package service

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type appTestUserRepo struct {
	UserRepository
	mu    sync.Mutex
	users map[int64]*User
}

func (r *appTestUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type appTestBillingCache struct {
	BillingCache
	mu               sync.Mutex
	invalidatedUsers []int64
}

func (c *appTestBillingCache) InvalidateUserBalance(_ context.Context, userID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidatedUsers = append(c.invalidatedUsers, userID)
	return nil
}

type appTestAuthCache struct {
	mu               sync.Mutex
	invalidatedUsers []int64
}

func (c *appTestAuthCache) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidatedUsers = append(c.invalidatedUsers, userID)
}

func (c *appTestAuthCache) InvalidateAuthCacheByKey(_ context.Context, _ string)      {}
func (c *appTestAuthCache) InvalidateAuthCacheByHash(_ context.Context, _ string)     {}
func (c *appTestAuthCache) InvalidateAuthCacheForAPIKey(_ context.Context, _ *APIKey) {}
func (c *appTestAuthCache) InvalidateAuthCacheByGroupID(_ context.Context, _ int64)   {}

type appTestSubsiteRepo struct {
	SubsiteRepository
	mu          sync.Mutex
	userRepo    *appTestUserRepo
	subsites    map[int64]*Subsite
	apps        map[int64]*SubsiteApplication
	auditLogs   []SubsiteAuditLog
	nextAppID   int64
	nextSubID   int64
	debitCount  int64
	refundCount int64
}

func newAppTestSubsiteRepo(userRepo *appTestUserRepo) *appTestSubsiteRepo {
	return &appTestSubsiteRepo{
		userRepo: userRepo,
		subsites: map[int64]*Subsite{},
		apps:     map[int64]*SubsiteApplication{},
	}
}

func (r *appTestSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *appTestSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	cp := *s
	return &cp, nil
}

func (r *appTestSubsiteRepo) ListDomainsBySubsiteID(_ context.Context, _ int64) ([]SubsiteDomain, error) {
	return []SubsiteDomain{}, nil
}

func (r *appTestSubsiteRepo) CountUsersBySubsiteIDs(_ context.Context, subsiteIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(subsiteIDs))
	return out, nil
}

func (r *appTestSubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return &SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (r *appTestSubsiteRepo) CreateSubsite(_ context.Context, sub *Subsite) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.apps {
		if a.UserID == sub.OwnerUserID && a.Status == SubsiteApplicationStatusPending {
			return ErrSubsiteApplicationPending
		}
	}
	for _, s := range r.subsites {
		if s.OwnerUserID == sub.OwnerUserID {
			return ErrSubsiteAlreadyExists
		}
	}
	r.nextSubID++
	sub.ID = r.nextSubID
	cp := *sub
	r.subsites[sub.ID] = &cp
	return nil
}

func (r *appTestSubsiteRepo) CreateSubsiteApplicationAtomic(_ context.Context, input SubmitSubsiteApplicationAtomicInput) (*SubsiteApplication, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userRepo.mu.Lock()
	defer r.userRepo.mu.Unlock()

	u, ok := r.userRepo.users[input.UserID]
	if !ok {
		return nil, ErrUserNotFound
	}
	if u.Status != StatusActive {
		return nil, ErrUserNotActive
	}
	if u.SubsiteID != nil && *u.SubsiteID > 0 {
		return nil, ErrSubsiteDownstreamUserForbidden
	}
	for _, s := range r.subsites {
		if s.OwnerUserID == input.UserID {
			return nil, ErrSubsiteAlreadyExists
		}
	}
	for _, a := range r.apps {
		if a.UserID == input.UserID && a.Status == SubsiteApplicationStatusPending {
			return nil, ErrSubsiteApplicationPending
		}
	}

	totalRecharged := decimal.NewFromFloat(u.TotalRecharged).Truncate(8)
	minThreshold := input.MinTotalRecharged.Truncate(8)
	feeDec := decimal.Zero
	qualType := SubsiteQualificationCumulativeRecharge
	var feePaidAt *time.Time
	var feeRefID string
	now := time.Now().UTC()

	if totalRecharged.LessThan(minThreshold) {
		qualType = SubsiteQualificationBalanceFee
		feeDec = input.BalanceFee.Truncate(8)
	}
	if input.MaxFeeAmount != nil && feeDec.GreaterThan(input.MaxFeeAmount.Truncate(8)) {
		return nil, ErrSubsiteApplyTermsChanged
	}
	if qualType == SubsiteQualificationBalanceFee && feeDec.IsPositive() {
		spendable := decimal.NewFromFloat(u.Balance)
		if spendable.LessThan(feeDec) {
			return nil, ErrSubsiteInsufficientBalance
		}
		newBal, _ := decimal.NewFromFloat(u.Balance).Sub(feeDec).Float64()
		u.Balance = newBal
		atomic.AddInt64(&r.debitCount, 1)
		t := now
		feePaidAt = &t
		feeRefID = input.FeeRefID
	}

	r.nextAppID++
	threshFloat, _ := minThreshold.Float64()
	rechargedFloat, _ := totalRecharged.Float64()
	feeFloat, _ := feeDec.Float64()
	app := &SubsiteApplication{
		ID:                     r.nextAppID,
		UserID:                 input.UserID,
		UserEmail:              u.Email,
		UserUsername:           u.Username,
		SiteName:               input.SiteName,
		ApplyReason:            input.ApplyReason,
		Status:                 SubsiteApplicationStatusPending,
		QualificationType:      qualType,
		ThresholdSnapshot:      threshFloat,
		TotalRechargedSnapshot: rechargedFloat,
		FeeAmount:              feeFloat,
		FeePaidAt:              feePaidAt,
		FeeRefID:               feeRefID,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	cp := *app
	r.apps[app.ID] = &cp
	return app, nil
}

func (r *appTestSubsiteRepo) GetLatestApplicationByUserID(_ context.Context, userID int64) (*SubsiteApplication, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *SubsiteApplication
	for _, a := range r.apps {
		if a.UserID == userID {
			if best == nil || a.ID > best.ID {
				best = a
			}
		}
	}
	if best == nil {
		return nil, ErrSubsiteApplicationNotFound
	}
	cp := *best
	return &cp, nil
}

func (r *appTestSubsiteRepo) GetApplicationByID(_ context.Context, appID int64) (*SubsiteApplication, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.apps[appID]
	if !ok {
		return nil, ErrSubsiteApplicationNotFound
	}
	cp := *a
	return &cp, nil
}

func (r *appTestSubsiteRepo) ListApplications(_ context.Context, filter SubsiteApplicationFilter) ([]SubsiteApplication, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SubsiteApplication, 0)
	for _, a := range r.apps {
		if filter.Status != "" && filter.Status != "all" && a.Status != filter.Status {
			continue
		}
		out = append(out, *a)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: filter.Page, PageSize: filter.PageSize, Pages: 1}, nil
}

func (r *appTestSubsiteRepo) ApproveApplicationAtomic(_ context.Context, appID, adminUserID int64, note string, opts *AdminCreateSubsiteInput) (*SubsiteApplication, *Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userRepo.mu.Lock()
	defer r.userRepo.mu.Unlock()
	a, ok := r.apps[appID]
	if !ok {
		return nil, nil, ErrSubsiteApplicationNotFound
	}
	u, uok := r.userRepo.users[a.UserID]
	if !uok {
		return nil, nil, ErrUserNotFound
	}
	if u.Status != StatusActive {
		return nil, nil, ErrUserNotActive
	}
	if a.Status != SubsiteApplicationStatusPending {
		return nil, nil, ErrSubsiteApplicationNotPending
	}
	for _, s := range r.subsites {
		if s.OwnerUserID == a.UserID {
			return nil, nil, ErrSubsiteAlreadyExists
		}
	}
	now := time.Now().UTC()
	var approvedBy *int64
	if adminUserID > 0 {
		v := adminUserID
		approvedBy = &v
	}
	rebateMode := SubsiteDefaultRebateMode
	freezeDays := SubsiteDefaultCommissionFreezeDay
	if opts != nil {
		if strings.TrimSpace(opts.RebateMode) != "" {
			rebateMode = strings.TrimSpace(opts.RebateMode)
		}
		if opts.CommissionFreezeDays != nil && *opts.CommissionFreezeDays >= 0 {
			freezeDays = *opts.CommissionFreezeDays
		}
	}
	r.nextSubID++
	sub := &Subsite{
		ID:                   r.nextSubID,
		OwnerUserID:          a.UserID,
		Status:               SubsiteStatusActive,
		SiteName:             a.SiteName,
		RebateMode:           rebateMode,
		CommissionFreezeDays: freezeDays,
		ApprovedAt:           &now,
		ApprovedBy:           approvedBy,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	r.subsites[sub.ID] = sub
	a.Status = SubsiteApplicationStatusApproved
	subID := sub.ID
	a.SubsiteID = &subID
	a.ReviewedBy = approvedBy
	a.ReviewedAt = &now
	a.ReviewNote = note
	a.UpdatedAt = now
	appCopy := *a
	subCopy := *sub
	return &appCopy, &subCopy, nil
}

func (r *appTestSubsiteRepo) RejectOrCloseApplicationAtomic(_ context.Context, appID, adminUserID int64, targetStatus, reviewNote, refundRefID string) (*SubsiteApplication, decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userRepo.mu.Lock()
	defer r.userRepo.mu.Unlock()

	a, ok := r.apps[appID]
	if !ok {
		return nil, decimal.Zero, ErrSubsiteApplicationNotFound
	}
	if a.Status != SubsiteApplicationStatusPending {
		return nil, decimal.Zero, ErrSubsiteApplicationNotPending
	}
	now := time.Now().UTC()
	refunded := decimal.Zero
	if a.FeeAmount > 0 && a.FeeRefundedAt == nil {
		u := r.userRepo.users[a.UserID]
		if u == nil {
			return nil, decimal.Zero, ErrUserNotFound
		}
		feeDec := decimal.NewFromFloat(a.FeeAmount).Truncate(8)
		newBal, _ := decimal.NewFromFloat(u.Balance).Add(feeDec).Float64()
		u.Balance = newBal
		a.FeeRefundedAt = &now
		a.RefundRefID = refundRefID
		refunded = feeDec
		atomic.AddInt64(&r.refundCount, 1)
	}
	a.Status = targetStatus
	a.ReviewedBy = &adminUserID
	a.ReviewedAt = &now
	a.ReviewNote = reviewNote
	a.UpdatedAt = now
	cp := *a
	return &cp, refunded, nil
}

func (r *appTestSubsiteRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *log)
	return nil
}

func TestSubsiteService_SelfApplyConfig_DefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewSubsiteService(nil, &config.Config{}, settingSvc, nil, nil, nil)

	cfg, err := svc.ResolveSelfApplyConfigStrict(ctx)
	require.NoError(t, err)
	require.False(t, cfg.SelfApplyEnabled)
	require.True(t, cfg.AutoApprove)
	require.InDelta(t, 1000.0, cfg.MinTotalRecharged, 1e-9)
	require.InDelta(t, 188.0, cfg.BalanceFee, 1e-9)

	for _, bad := range []SubsiteSelfApplyConfigUpdate{
		{MinTotalRecharged: appTestPtrFloat64(-1)},
		{MinTotalRecharged: appTestPtrFloat64(math.NaN())},
		{MinTotalRecharged: appTestPtrFloat64(math.Inf(1))},
		{MinTotalRecharged: appTestPtrFloat64(SubsiteMaxMonetaryAmount + 1)},
		{BalanceFee: appTestPtrFloat64(-0.01)},
		{BalanceFee: appTestPtrFloat64(math.NaN())},
		{BalanceFee: appTestPtrFloat64(math.Inf(-1))},
	} {
		_, updErr := svc.UpdateSelfApplyConfig(ctx, bad)
		require.Error(t, updErr)
	}

	enabled := true
	autoOff := false
	minRec := 2500.0
	fee := 99.5
	updated, err := svc.UpdateSelfApplyConfig(ctx, SubsiteSelfApplyConfigUpdate{
		SelfApplyEnabled:  &enabled,
		AutoApprove:       &autoOff,
		MinTotalRecharged: &minRec,
		BalanceFee:        &fee,
	})
	require.NoError(t, err)
	require.True(t, updated.SelfApplyEnabled)
	require.False(t, updated.AutoApprove)
	require.InDelta(t, 2500.0, updated.MinTotalRecharged, 1e-9)
	require.InDelta(t, 99.5, updated.BalanceFee, 1e-9)
}

func TestSubsiteConsole_SelfApplyDualThreshold_ConcurrencyAndRefundIdempotency(t *testing.T) {
	ctx := context.Background()
	userRepo := &appTestUserRepo{
		users: map[int64]*User{
			101: {ID: 101, Email: "vip@example.test", Username: "vip", Status: StatusActive, Balance: 10, TotalRecharged: 1000},
			102: {ID: 102, Email: "bal@example.test", Username: "bal", Status: StatusActive, Balance: 300, FrozenBalance: 50, TotalRecharged: 200},
			103: {ID: 103, Email: "poor@example.test", Username: "poor", Status: StatusActive, Balance: 150, FrozenBalance: 50, TotalRecharged: 100},
			104: {ID: 104, Email: "sub@example.test", Username: "sub", Status: StatusActive, Balance: 500, TotalRecharged: 2000, SubsiteID: appTestPtrInt64(9)},
		},
	}
	repo := newAppTestSubsiteRepo(userRepo)
	// Pin manual review mode to verify pending/reject/close/refund/re-apply lifecycle.
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySubsiteEnabled:          "true",
		SettingKeySubsiteSelfApplyEnabled: "true",
		SettingKeySubsiteApplyAutoApprove: "false",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	subSvc := NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	billingCacheRaw := &appTestBillingCache{}
	billingCache := &BillingCacheService{cache: billingCacheRaw}
	authCache := &appTestAuthCache{}
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, billingCache, authCache, settingSvc)

	// 1. Cumulative recharge >= 1000 waives fee completely.
	status101, err := consoleSvc.GetMySubsiteApplicationStatus(ctx, 101)
	require.NoError(t, err)
	require.Equal(t, SubsiteQualificationCumulativeRecharge, status101.QualificationMode)
	require.True(t, status101.CanApply)

	res101, err := consoleSvc.SubmitSubsiteApplication(ctx, 101, "  <b>VIP分站</b> ", "  <script>x</script>日均高并发接入  ", appTestPtrFloat64(0))
	require.NoError(t, err)
	require.NotNil(t, res101.Application)
	require.Equal(t, SubsiteQualificationCumulativeRecharge, res101.Application.QualificationType)
	require.Equal(t, 0.0, res101.Application.FeeAmount)
	require.Equal(t, "VIP分站", res101.Application.SiteName)
	require.Equal(t, "x日均高并发接入", res101.Application.ApplyReason)
	require.InDelta(t, 10.0, userRepo.users[101].Balance, 1e-9)

	// Guard: AdminCreateSubsite must fail with 409 when user has pending application.
	_, err = consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{OwnerUserID: 101, SiteName: "Direct"})
	require.ErrorIs(t, err, ErrSubsiteApplicationPending)

	// 2. Insufficient balance (150 < 188) fails closed without overdraft.
	_, err = consoleSvc.SubmitSubsiteApplication(ctx, 103, "PoorSite", "Need subsite", appTestPtrFloat64(188))
	require.ErrorIs(t, err, ErrSubsiteInsufficientBalance)
	require.InDelta(t, 150.0, userRepo.users[103].Balance, 1e-9)

	// 3. Downstream subsite user (subsite_id != nil) is blocked.
	_, err = consoleSvc.SubmitSubsiteApplication(ctx, 104, "SubUser", "Need subsite", nil)
	require.ErrorIs(t, err, ErrSubsiteDownstreamUserForbidden)

	// 4. Concurrent double-submit on balance-fee user 102 -> strictly 1 pending row & 1 debit.
	const submitWorkers = 10
	var submitOK int64
	var submitErrs sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	wg.Add(submitWorkers)
	for i := 0; i < submitWorkers; i++ {
		go func() {
			defer wg.Done()
			_, sErr := consoleSvc.SubmitSubsiteApplication(ctx, 102, "ConcurrentSite", "Long term partner", appTestPtrFloat64(188))
			if sErr == nil {
				atomic.AddInt64(&submitOK, 1)
			} else {
				submitErrs.Lock()
				errs = append(errs, sErr)
				submitErrs.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int64(1), submitOK)
	require.Len(t, errs, submitWorkers-1)
	for _, e := range errs {
		require.ErrorIs(t, e, ErrSubsiteApplicationPending)
	}
	require.Equal(t, int64(1), atomic.LoadInt64(&repo.debitCount))
	require.InDelta(t, 112.0, userRepo.users[102].Balance, 1e-9) // 300 - 188
	billingCacheRaw.mu.Lock()
	require.Len(t, billingCacheRaw.invalidatedUsers, 1)
	require.Equal(t, int64(102), billingCacheRaw.invalidatedUsers[0])
	billingCacheRaw.mu.Unlock()
	authCache.mu.Lock()
	require.Contains(t, authCache.invalidatedUsers, int64(102))
	authCache.mu.Unlock()

	latest102, err := repo.GetLatestApplicationByUserID(ctx, 102)
	require.NoError(t, err)

	// 5. Concurrent reject/close race -> strictly 1 succeeds and refunds 188 once.
	const reviewWorkers = 10
	var reviewOK int64
	var reviewNotPending int64
	wg.Add(reviewWorkers)
	for i := 0; i < reviewWorkers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			var rErr error
			if idx%2 == 0 {
				_, rErr = consoleSvc.AdminRejectSubsiteApplication(ctx, latest102.ID, 1, "资料不全")
			} else {
				_, rErr = consoleSvc.AdminCloseSubsiteApplication(ctx, latest102.ID, 1, "超时关闭")
			}
			switch rErr {
			case nil:
				atomic.AddInt64(&reviewOK, 1)
			case ErrSubsiteApplicationNotPending:
				atomic.AddInt64(&reviewNotPending, 1)
			default:
				t.Errorf("unexpected error: %v", rErr)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int64(1), reviewOK)
	require.Equal(t, int64(reviewWorkers-1), reviewNotPending)
	require.Equal(t, int64(1), atomic.LoadInt64(&repo.refundCount))
	require.InDelta(t, 300.0, userRepo.users[102].Balance, 1e-9)
	billingCacheRaw.mu.Lock()
	require.Len(t, billingCacheRaw.invalidatedUsers, 2)
	require.Equal(t, int64(102), billingCacheRaw.invalidatedUsers[1])
	billingCacheRaw.mu.Unlock()

	// 6. Re-apply after rejected/closed succeeds cleanly and can then be approved.
	reapplyView, err := consoleSvc.SubmitSubsiteApplication(ctx, 102, "ReappliedSite", "补充完整业务说明", appTestPtrFloat64(188))
	require.NoError(t, err)
	require.NotNil(t, reapplyView.Application)
	require.Equal(t, SubsiteApplicationStatusPending, reapplyView.Application.Status)
	require.InDelta(t, 112.0, userRepo.users[102].Balance, 1e-9)

	approvedApp, subView, err := consoleSvc.AdminApproveSubsiteApplication(ctx, reapplyView.Application.ID, 1, "通过")
	require.NoError(t, err)
	require.Equal(t, SubsiteApplicationStatusApproved, approvedApp.Status)
	require.NotNil(t, approvedApp.SubsiteID)
	require.Equal(t, "ReappliedSite", subView.Subsite.SiteName)

	// 7. Disabled user cannot be approved even if application was pending.
	userRepo.mu.Lock()
	userRepo.users[105] = &User{ID: 105, Email: "ban@example.test", Username: "ban", Status: StatusActive, Balance: 500, TotalRecharged: 2000}
	userRepo.mu.Unlock()
	banView, err := consoleSvc.SubmitSubsiteApplication(ctx, 105, "BanLater", "Active at submit", appTestPtrFloat64(0))
	require.NoError(t, err)
	userRepo.mu.Lock()
	userRepo.users[105].Status = StatusDisabled
	userRepo.mu.Unlock()
	_, _, err = consoleSvc.AdminApproveSubsiteApplication(ctx, banView.Application.ID, 1, "should fail")
	require.ErrorIs(t, err, ErrUserNotActive)

	// 8. Fee-terms confirmation guard rejects silent fee increase (e.g. user saw Free / $0, admin raised threshold).
	userRepo.mu.Lock()
	userRepo.users[106] = &User{ID: 106, Email: "terms@example.test", Username: "terms", Status: StatusActive, Balance: 500, TotalRecharged: 900}
	userRepo.mu.Unlock()
	_, err = consoleSvc.SubmitSubsiteApplication(ctx, 106, "TermsSite", "Expected free", appTestPtrFloat64(0))
	require.ErrorIs(t, err, ErrSubsiteApplyTermsChanged)
	require.InDelta(t, 500.0, userRepo.users[106].Balance, 1e-9)
	// Confirming >= actual fee (or zero-fee/lowered fee) succeeds.
	okTerms, err := consoleSvc.SubmitSubsiteApplication(ctx, 106, "TermsSite", "Confirmed fee", appTestPtrFloat64(188))
	require.NoError(t, err)
	require.InDelta(t, 312.0, userRepo.users[106].Balance, 1e-9)
	require.NotNil(t, okTerms.Application)
}

func appTestPtrFloat64(v float64) *float64 { return &v }
func appTestPtrInt64(v int64) *int64       { return &v }

func TestSubsiteConsole_AdminApproveApplication_EmailNotificationAndDefaults(t *testing.T) {
	ctx := context.Background()

	// Start two local fake SMTP servers: main platform SMTP vs subsite custom SMTP
	platSMTP := startNotificationEmailTestSMTPServer(t)
	subSMTP := startNotificationEmailTestSMTPServer(t)

	settingRepo := newNotificationEmailMemorySettingRepo()
	require.NoError(t, settingRepo.SetMultiple(ctx, platSMTP.settings()))
	require.NoError(t, settingRepo.Set(ctx, SettingKeySiteName, "Kedaya Main"))
	require.NoError(t, settingRepo.Set(ctx, SettingKeyFrontendURL, "https://main.example.test"))
	require.NoError(t, settingRepo.Set(ctx, SettingKeySubsiteEnabled, "true"))
	require.NoError(t, settingRepo.Set(ctx, SettingKeySubsiteSelfApplyEnabled, "true"))
	require.NoError(t, settingRepo.Set(ctx, SettingKeySubsiteApplyAutoApprove, "false"))

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	subHost, subPortStr, _ := netSplitHostPortForTest(t, subSMTP.listener.Addr().String())
	_, err := secSvc.UpdateSMTPConfig(ctx, 1, 201, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      subHost,
		SMTPPort:      subPortStr,
		SMTPUsername:  "sub-user",
		SMTPFromEmail: "noreply@sub.example.test",
		SMTPFromName:  "Subsite Mailer",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub-pass",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	emailSvc := NewEmailService(settingRepo, nil)
	emailSvc.SetSubsiteSecurityReader(secSvc)
	notifSvc := NewNotificationEmailService(settingRepo, emailSvc)
	notifSvc.RememberRecipientLocale(ctx, 201, "owner201@example.test", "zh-CN")

	userRepo := &appTestUserRepo{
		users: map[int64]*User{
			201: {ID: 201, Email: "owner201@example.test", Username: "CatBox", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			202: {ID: 202, Email: "fallback202@example.test", Username: "FallbackOwner", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			203: {ID: 203, Email: "not-an-email", Username: "BadMail", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			204: {ID: 204, Email: "direct204@example.test", Username: "DirectOwner", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
		},
	}
	repo := newAppTestSubsiteRepo(userRepo)
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	subSvc := NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	notifSvc.SetSubsiteService(subSvc)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, emailSvc, nil, nil, nil, settingSvc)

	// 1. AdminCreateSubsite defaults AutoApproveDomains to true and RebateMode to hybrid
	directView, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
		OwnerUserID: 204,
		SiteName:    "DirectDefaultTrue",
	})
	require.NoError(t, err)
	require.True(t, directView.Subsite.AutoApproveDomains)
	require.Equal(t, SubsiteRebateModeHybrid, directView.Subsite.RebateMode)

	// 2. Approving an application sends email asynchronously via main-site SMTP (never subsite SMTP)
	view201, err := consoleSvc.SubmitSubsiteApplication(ctx, 201, "猫盒ai", "申请开通分站", appTestPtrFloat64(0))
	require.NoError(t, err)
	approvedApp, subView, err := consoleSvc.AdminApproveSubsiteApplication(ctx, view201.Application.ID, 1, "欢迎开通分站")
	require.NoError(t, err)
	require.Equal(t, SubsiteApplicationStatusApproved, approvedApp.Status)
	require.Equal(t, "猫盒ai", subView.Subsite.SiteName)

	require.Eventually(t, func() bool {
		return platSMTP.messageCount() == 1
	}, 3*time.Second, 20*time.Millisecond)
	require.Equal(t, int64(0), subSMTP.messageCount())
	body := platSMTP.lastMessageBody(t)
	require.Contains(t, body, "猫盒ai")
	require.Contains(t, body, "欢迎开通分站")
	require.Contains(t, body, "https://main.example.test/subsite-admin")

	// 3. Synchronous helper strips ambient subsite tenant context and falls back to userRepo when app.UserEmail is empty
	now := time.Now().UTC()
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           1,
		Status:       SubsiteStatusActive,
		Domain:       "sub1.example.test",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "WrongSubsiteBrand",
	})
	sent := consoleSvc.sendSubsiteApplicationApprovedEmail(subCtx, &SubsiteApplication{
		ID:         9002,
		UserID:     202,
		UserEmail:  "", // force lookup via userRepo.GetByID
		SiteName:   "星河分站",
		ReviewNote: "审核备注A",
		ReviewedAt: &now,
	}, &Subsite{ID: 99, SiteName: "星河分站", ApprovedAt: &now})
	require.True(t, sent)
	require.Equal(t, int64(2), platSMTP.messageCount())
	require.Equal(t, int64(0), subSMTP.messageCount())
	body2 := platSMTP.lastMessageBody(t)
	require.Contains(t, body2, "星河分站")
	require.Contains(t, body2, "https://main.example.test/subsite-admin")
	require.NotContains(t, body2, "WrongSubsiteBrand")

	// 4. Invalid email or broken SMTP never fails or rolls back AdminApproveSubsiteApplication
	view203, err := consoleSvc.SubmitSubsiteApplication(ctx, 203, "NoMailSite", "Need subsite", appTestPtrFloat64(0))
	require.NoError(t, err)
	approvedBadMail, _, err := consoleSvc.AdminApproveSubsiteApplication(ctx, view203.Application.ID, 1, "ok")
	require.NoError(t, err)
	require.Equal(t, SubsiteApplicationStatusApproved, approvedBadMail.Status)
	require.False(t, consoleSvc.sendSubsiteApplicationApprovedEmail(ctx, approvedBadMail, nil))

	// Broken SMTP (unconfigured host) returns false without panicking or failing approval
	brokenEmailSvc := NewEmailService(newNotificationEmailMemorySettingRepo(), nil)
	brokenConsoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, brokenEmailSvc, nil, nil, nil, settingSvc)
	require.False(t, brokenConsoleSvc.sendSubsiteApplicationApprovedEmail(ctx, &SubsiteApplication{
		ID:        9004,
		UserID:    201,
		UserEmail: "owner201@example.test",
		SiteName:  "BrokenSMTP",
	}, nil))

	// 5. Fallback path (notificationEmailService == nil) escapes HTML & strips unsafe javascript: URL
	fallbackEmailSvc := NewEmailService(settingRepo, nil)
	fallbackEmailSvc.SetSubsiteSecurityReader(secSvc)
	okFallback := fallbackEmailSvc.SendSubsiteApplicationApprovedNotice(subCtx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  9005,
		UserID:         201,
		RecipientEmail: "owner201@example.test",
		RecipientName:  `<img src=x onerror=alert(1)>`,
		SubsiteName:    `<script>evil()</script>SafeSub`,
		ReviewNote:     `<b>note</b>`,
		ConsoleURL:     `javascript:alert(1)`,
		Locale:         "zh",
	})
	require.True(t, okFallback)
	require.Equal(t, int64(3), platSMTP.messageCount())
	require.Equal(t, int64(0), subSMTP.messageCount())
	fallbackBody := platSMTP.lastMessageBody(t)
	require.Contains(t, fallbackBody, `&lt;script&gt;evil()&lt;/script&gt;SafeSub`)
	require.Contains(t, fallbackBody, `&lt;b&gt;note&lt;/b&gt;`)
	require.NotContains(t, fallbackBody, `javascript:alert(1)`)
	require.Contains(t, fallbackBody, `https://main.example.test/subsite-admin`)
}

func netSplitHostPortForTest(t *testing.T, addr string) (string, int, error) {
	t.Helper()
	idx := len(addr) - 1
	for idx >= 0 && addr[idx] != ':' {
		idx--
	}
	require.Greater(t, idx, 0)
	host := addr[:idx]
	portStr := addr[idx+1:]
	port := 0
	for i := 0; i < len(portStr); i++ {
		port = port*10 + int(portStr[i]-'0')
	}
	return host, port, nil
}

func TestSubsiteConsole_SelfApply_AutoApproveImmediateActivationAndConcurrency(t *testing.T) {
	ctx := context.Background()
	userRepo := &appTestUserRepo{
		users: map[int64]*User{
			301: {ID: 301, Email: "auto-vip@example.test", Username: "auto-vip", Status: StatusActive, Balance: 5, TotalRecharged: 1200},
			302: {ID: 302, Email: "auto-fee@example.test", Username: "auto-fee", Status: StatusActive, Balance: 300, FrozenBalance: 50, TotalRecharged: 100},
			303: {ID: 303, Email: "auto-poor@example.test", Username: "auto-poor", Status: StatusActive, Balance: 150, FrozenBalance: 0, TotalRecharged: 100},
		},
	}
	repo := newAppTestSubsiteRepo(userRepo)
	// Explicitly enable subsite + self-apply while leaving auto-approve unset to verify SubsiteDefaultApplyAutoApprove == true.
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySubsiteEnabled:          "true",
		SettingKeySubsiteSelfApplyEnabled: "true",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	subSvc := NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	billingCacheRaw := &appTestBillingCache{}
	billingCache := &BillingCacheService{cache: billingCacheRaw}
	authCache := &appTestAuthCache{}
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, billingCache, authCache, settingSvc)

	// 1. Cumulative recharge user gets immediate auto-approved active subsite with nil reviewer/approver.
	view301, err := consoleSvc.SubmitSubsiteApplication(ctx, 301, "极速分站", "自动审核测试", appTestPtrFloat64(0))
	require.NoError(t, err)
	require.True(t, view301.AutoApprove)
	require.True(t, view301.OwnsSubsite)
	require.Equal(t, SubsiteStatusActive, view301.OwnedSubsiteStatus)
	require.NotNil(t, view301.OwnedSubsiteID)
	require.NotNil(t, view301.Application)
	require.Equal(t, SubsiteApplicationStatusApproved, view301.Application.Status)
	require.Nil(t, view301.Application.ReviewedBy, "system auto-approve must keep reviewed_by NULL")
	require.Equal(t, "already_owns_subsite", view301.BlockReason)
	require.InDelta(t, 5.0, userRepo.users[301].Balance, 1e-9)

	repo.mu.Lock()
	sub301 := repo.subsites[*view301.OwnedSubsiteID]
	require.NotNil(t, sub301)
	require.Nil(t, sub301.ApprovedBy, "system auto-approve must keep approved_by NULL")
	foundAudit := false
	for _, a := range repo.auditLogs {
		if a.Action == "subsite_application.auto_approve" && a.SubsiteID == sub301.ID {
			foundAudit = true
			break
		}
	}
	repo.mu.Unlock()
	require.True(t, foundAudit, "auto-approve must record subsite_application.auto_approve audit log")

	// 2. Insufficient balance fails closed without creating subsite.
	_, err = consoleSvc.SubmitSubsiteApplication(ctx, 303, "PoorAuto", "need subsite", appTestPtrFloat64(188))
	require.ErrorIs(t, err, ErrSubsiteInsufficientBalance)
	_, err = repo.GetSubsiteByOwnerUserID(ctx, 303)
	require.ErrorIs(t, err, ErrSubsiteNotFound)

	// 3. Concurrent balance-fee double-submit under auto-approve: strictly 1 debit & 1 active subsite.
	const workers = 10
	var okCnt int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			v, sErr := consoleSvc.SubmitSubsiteApplication(ctx, 302, "ConcurrentAuto", "高并发", appTestPtrFloat64(188))
			if sErr == nil {
				require.True(t, v.OwnsSubsite)
				atomic.AddInt64(&okCnt, 1)
			} else if !errors.Is(sErr, ErrSubsiteAlreadyExists) && !errors.Is(sErr, ErrSubsiteApplicationPending) {
				t.Errorf("unexpected concurrent submit error: %v", sErr)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int64(1), okCnt)
	require.Equal(t, int64(1), atomic.LoadInt64(&repo.debitCount))
	require.InDelta(t, 112.0, userRepo.users[302].Balance, 1e-9)
	sub302, err := repo.GetSubsiteByOwnerUserID(ctx, 302)
	require.NoError(t, err)
	require.Equal(t, SubsiteStatusActive, sub302.Status)

	// P1-6: balance=50 with frozen_balance=40 must allow a 45 fee (no double-deduction).
	userRepo.users[304] = &User{ID: 304, Email: "bal50@example.test", Username: "bal50", Status: StatusActive, Balance: 50, FrozenBalance: 40, TotalRecharged: 100}
	appSettingSvc := NewSettingService(&stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySubsiteEnabled:                "true",
		SettingKeySubsiteSelfApplyEnabled:       "true",
		SettingKeySubsiteApplyAutoApprove:       "false",
		SettingKeySubsiteApplyBalanceFee:        "45",
		SettingKeySubsiteApplyMinTotalRecharged: "1000",
	}}, &config.Config{})
	appSubSvc := NewSubsiteService(repo, &config.Config{}, appSettingSvc, nil, nil, nil)
	appConsole := NewSubsiteConsoleService(appSubSvc, userRepo, nil, nil, nil, nil, nil, billingCache, authCache, appSettingSvc)
	st304, err := appConsole.GetMySubsiteApplicationStatus(ctx, 304)
	require.NoError(t, err)
	require.True(t, st304.CanApply)
	res304, err := appConsole.SubmitSubsiteApplication(ctx, 304, "FrozenOKSite", "enough balance", appTestPtrFloat64(45))
	require.NoError(t, err)
	require.NotNil(t, res304.Application)
	require.InDelta(t, 5.0, userRepo.users[304].Balance, 1e-9)
}

func TestSubsiteFeatureToggleDefaultsFalseAndEnablesOnOptIn(t *testing.T) {
	ctx := context.Background()
	userRepo := &appTestUserRepo{
		users: map[int64]*User{
			401: {ID: 401, Email: "toggle@example.test", Username: "toggle", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
		},
	}
	repo := newAppTestSubsiteRepo(userRepo)
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	subSvc := NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	// Default when unset in DB must be false (opt-in) and block applications with ErrSubsiteDisabled.
	enabled, err := settingSvc.IsSubsiteEnabled(ctx)
	require.NoError(t, err)
	require.False(t, enabled)
	subEnabled, err := subSvc.IsSubsiteEnabled(ctx)
	require.NoError(t, err)
	require.False(t, subEnabled)

	_, err = consoleSvc.GetMySubsiteApplicationStatus(ctx, 401)
	require.ErrorIs(t, err, ErrSubsiteDisabled)
	_, err = consoleSvc.SubmitSubsiteApplication(ctx, 401, "BlockedSite", "Should fail when unset", appTestPtrFloat64(0))
	require.ErrorIs(t, err, ErrSubsiteDisabled)

	// Opting in subsite_enabled=true unlocks status, while self-apply stays off until explicitly enabled.
	settingRepo.values[SettingKeySubsiteEnabled] = "true"
	enabled, err = settingSvc.IsSubsiteEnabled(ctx)
	require.NoError(t, err)
	require.True(t, enabled)
	status, err := consoleSvc.GetMySubsiteApplicationStatus(ctx, 401)
	require.NoError(t, err)
	require.False(t, status.SelfApplyEnabled)
	require.False(t, status.CanApply)

	// Opting in subsite_self_apply_enabled=true allows application.
	settingRepo.values[SettingKeySubsiteSelfApplyEnabled] = "true"
	status, err = consoleSvc.GetMySubsiteApplicationStatus(ctx, 401)
	require.NoError(t, err)
	require.True(t, status.SelfApplyEnabled)
	require.True(t, status.CanApply)

	// Turning subsite_enabled back off blocks application status and submission with ErrSubsiteDisabled.
	settingRepo.values[SettingKeySubsiteEnabled] = "false"
	enabled, err = settingSvc.IsSubsiteEnabled(ctx)
	require.NoError(t, err)
	require.False(t, enabled)

	_, err = consoleSvc.GetMySubsiteApplicationStatus(ctx, 401)
	require.ErrorIs(t, err, ErrSubsiteDisabled)

	_, err = consoleSvc.SubmitSubsiteApplication(ctx, 401, "BlockedSite", "Should fail when disabled", appTestPtrFloat64(0))
	require.ErrorIs(t, err, ErrSubsiteDisabled)
}

func TestSubsiteService_NewSubsiteDefaults_ConfigAndAllCreationPaths(t *testing.T) {
	ctx := context.Background()
	userRepo := &appTestUserRepo{
		users: map[int64]*User{
			500: {ID: 500, Email: "existing@example.test", Username: "existing", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			501: {ID: 501, Email: "manual@example.test", Username: "manual", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			502: {ID: 502, Email: "override@example.test", Username: "override", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			503: {ID: 503, Email: "approve@example.test", Username: "approve", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			504: {ID: 504, Email: "auto@example.test", Username: "auto", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
			505: {ID: 505, Email: "zero@example.test", Username: "zero", Status: StatusActive, Balance: 500, TotalRecharged: 2000},
		},
	}
	repo := newAppTestSubsiteRepo(userRepo)
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	subSvc := NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	// 1. Unset defaults preserve legacy behavior (hybrid, 7 days).
	cfg, err := subSvc.ResolveSelfApplyConfigStrict(ctx)
	require.NoError(t, err)
	require.Equal(t, SubsiteRebateModeHybrid, cfg.DefaultRebateMode)
	require.Equal(t, 7, cfg.DefaultCommissionFreezeDays)

	// Create an existing subsite before changing defaults.
	existingView, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
		OwnerUserID: 500,
		SiteName:    "ExistingSub",
	})
	require.NoError(t, err)
	require.Equal(t, SubsiteRebateModeHybrid, existingView.Subsite.RebateMode)
	require.Equal(t, 7, existingView.Subsite.CommissionFreezeDays)

	// 2. Reject invalid enum & out-of-range freeze days without mutating settings.
	emptyMode := ""
	badMode := "invalid_mode"
	negDays := -1
	overDays := 366
	for _, bad := range []SubsiteSelfApplyConfigUpdate{
		{DefaultRebateMode: &emptyMode},
		{DefaultRebateMode: &badMode},
		{DefaultCommissionFreezeDays: &negDays},
		{DefaultCommissionFreezeDays: &overDays},
	} {
		_, updErr := subSvc.UpdateSelfApplyConfig(ctx, bad)
		require.Error(t, updErr)
	}
	require.Empty(t, settingRepo.values)

	// 3. Persist new defaults (spread_only, 14 days). Partial updates preserve them.
	spread := SubsiteRebateModeSpreadOnly
	days14 := 14
	updated, err := subSvc.UpdateSelfApplyConfig(ctx, SubsiteSelfApplyConfigUpdate{
		DefaultRebateMode:           &spread,
		DefaultCommissionFreezeDays: &days14,
	})
	require.NoError(t, err)
	require.Equal(t, SubsiteRebateModeSpreadOnly, updated.DefaultRebateMode)
	require.Equal(t, 14, updated.DefaultCommissionFreezeDays)

	autoOff := false
	partial, err := subSvc.UpdateSelfApplyConfig(ctx, SubsiteSelfApplyConfigUpdate{
		AutoApprove: &autoOff,
	})
	require.NoError(t, err)
	require.False(t, partial.AutoApprove)
	require.Equal(t, SubsiteRebateModeSpreadOnly, partial.DefaultRebateMode)
	require.Equal(t, 14, partial.DefaultCommissionFreezeDays)

	// Existing subsite remains untouched.
	require.Equal(t, SubsiteRebateModeHybrid, repo.subsites[existingView.Subsite.ID].RebateMode)
	require.Equal(t, 7, repo.subsites[existingView.Subsite.ID].CommissionFreezeDays)

	// 4. Path 1: Manual creation uses defaults when omitted, explicit values override (including 0 days).
	manualView, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
		OwnerUserID: 501,
		SiteName:    "ManualDefaultSub",
	})
	require.NoError(t, err)
	require.Equal(t, SubsiteRebateModeSpreadOnly, manualView.Subsite.RebateMode)
	require.Equal(t, 14, manualView.Subsite.CommissionFreezeDays)

	zero := 0
	overrideView, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
		OwnerUserID:          502,
		SiteName:             "ManualOverrideSub",
		RebateMode:           SubsiteRebateModeHybrid,
		CommissionFreezeDays: &zero,
	})
	require.NoError(t, err)
	require.Equal(t, SubsiteRebateModeHybrid, overrideView.Subsite.RebateMode)
	require.Equal(t, 0, overrideView.Subsite.CommissionFreezeDays)

	// 5. Path 2: Manual approval of pending application uses saved defaults.
	settingRepo.values[SettingKeySubsiteEnabled] = "true"
	settingRepo.values[SettingKeySubsiteSelfApplyEnabled] = "true"
	pendingView, err := consoleSvc.SubmitSubsiteApplication(ctx, 503, "ManualApproveSub", "Apply", appTestPtrFloat64(0))
	require.NoError(t, err)
	require.NotNil(t, pendingView.Application)
	require.Equal(t, SubsiteApplicationStatusPending, pendingView.Application.Status)

	approvedApp, approvedView, err := consoleSvc.AdminApproveSubsiteApplication(ctx, pendingView.Application.ID, 1, "ok")
	require.NoError(t, err)
	require.Equal(t, SubsiteApplicationStatusApproved, approvedApp.Status)
	require.Equal(t, SubsiteRebateModeSpreadOnly, approvedView.Subsite.RebateMode)
	require.Equal(t, 14, approvedView.Subsite.CommissionFreezeDays)

	// 6. Path 3: Auto-approval uses saved defaults.
	autoOn := true
	_, err = subSvc.UpdateSelfApplyConfig(ctx, SubsiteSelfApplyConfigUpdate{
		AutoApprove: &autoOn,
	})
	require.NoError(t, err)

	autoStatus, err := consoleSvc.SubmitSubsiteApplication(ctx, 504, "AutoApproveSub", "Instant", appTestPtrFloat64(0))
	require.NoError(t, err)
	require.True(t, autoStatus.OwnsSubsite)
	require.NotNil(t, autoStatus.OwnedSubsiteID)
	autoSub := repo.subsites[*autoStatus.OwnedSubsiteID]
	require.NotNil(t, autoSub)
	require.Equal(t, SubsiteRebateModeSpreadOnly, autoSub.RebateMode)
	require.Equal(t, 14, autoSub.CommissionFreezeDays)

	// Boundary value 0 freeze days is honored (not coerced back to 7).
	_, err = subSvc.UpdateSelfApplyConfig(ctx, SubsiteSelfApplyConfigUpdate{
		DefaultCommissionFreezeDays: &zero,
	})
	require.NoError(t, err)
	zeroStatus, err := consoleSvc.SubmitSubsiteApplication(ctx, 505, "ZeroDaysSub", "Instant zero", appTestPtrFloat64(0))
	require.NoError(t, err)
	require.NotNil(t, zeroStatus.OwnedSubsiteID)
	require.Equal(t, 0, repo.subsites[*zeroStatus.OwnedSubsiteID].CommissionFreezeDays)

	// Corrupted DB values safely fall back to historical defaults.
	settingRepo.values[SettingKeySubsiteDefaultRebateMode] = "corrupted"
	settingRepo.values[SettingKeySubsiteDefaultCommissionFreezeDays] = "999"
	defMode, defDays, err := subSvc.ResolveNewSubsiteDefaultsStrict(ctx)
	require.NoError(t, err)
	require.Equal(t, SubsiteDefaultRebateMode, defMode)
	require.Equal(t, SubsiteDefaultCommissionFreezeDay, defDays)
}
