//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

type balanceUserRepoStub struct {
	*userRepoStub
	adjustErr error
	// changes 记录每次原子余额变更，顺序与调用顺序一致。
	changes []BalanceChange
}

func (s *balanceUserRepoStub) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	return s.apply(func(current float64) float64 { return current + delta })
}

func (s *balanceUserRepoStub) SetBalance(ctx context.Context, id int64, value float64) (BalanceChange, error) {
	return s.apply(func(float64) float64 { return value })
}

func (s *balanceUserRepoStub) apply(next func(current float64) float64) (BalanceChange, error) {
	if s.adjustErr != nil {
		return BalanceChange{}, s.adjustErr
	}
	if s.userRepoStub == nil || s.user == nil {
		return BalanceChange{}, ErrUserNotFound
	}
	change := BalanceChange{Old: s.user.Balance}
	change.New = next(change.Old)
	if change.New < 0 {
		return change, ErrBalanceNegative
	}
	s.user.Balance = change.New
	s.changes = append(s.changes, change)
	return change, nil
}

type balanceRedeemRepoStub struct {
	*redeemRepoStub
	created   []*RedeemCode
	createErr error
}

func (s *balanceRedeemRepoStub) Create(ctx context.Context, code *RedeemCode) error {
	if s.createErr != nil {
		return s.createErr
	}
	if code == nil {
		return nil
	}
	clone := *code
	s.created = append(s.created, &clone)
	return nil
}

type transactionalBalanceUserRepo struct {
	*userRepoStub
	client *dbent.Client
}

func (r *transactionalBalanceUserRepo) clientFor(ctx context.Context) *dbent.Client {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return tx.Client()
	}
	return r.client
}

func (r *transactionalBalanceUserRepo) GetByID(ctx context.Context, id int64) (*User, error) {
	stored, err := GetUserByIDSQL(ctx, r.clientFor(ctx), id)
	if err != nil {
		return nil, err
	}
	return &User{ID: stored.ID, Email: stored.Email, Username: stored.Username, Balance: stored.Balance}, nil
}

func (r *transactionalBalanceUserRepo) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	client := r.clientFor(ctx)
	current, err := GetUserByIDSQL(ctx, client, id)
	if err != nil {
		return BalanceChange{}, err
	}
	change := BalanceChange{Old: current.Balance, New: current.Balance + delta}
	if change.New < 0 {
		return change, ErrBalanceNegative
	}
	if _, err := AddUserBalanceSQL(ctx, client, id, delta, false); err != nil {
		return BalanceChange{}, err
	}
	updated, err := GetUserByIDSQL(ctx, client, id)
	if err != nil {
		return BalanceChange{}, err
	}
	change.New = updated.Balance
	return change, nil
}

func (r *transactionalBalanceUserRepo) SetBalance(ctx context.Context, id int64, value float64) (BalanceChange, error) {
	client := r.clientFor(ctx)
	current, err := GetUserByIDSQL(ctx, client, id)
	if err != nil {
		return BalanceChange{}, err
	}
	change := BalanceChange{Old: current.Balance, New: value}
	if value < 0 {
		return change, ErrBalanceNegative
	}
	if _, err := client.ExecContext(ctx, `UPDATE users SET balance = $1, updated_at = $2 WHERE id = $3`, value, time.Now().UTC(), id); err != nil {
		return BalanceChange{}, err
	}
	updated, err := GetUserByIDSQL(ctx, client, id)
	if err != nil {
		return BalanceChange{}, err
	}
	change.New = updated.Balance
	return change, nil
}

func (r *transactionalBalanceUserRepo) UpdateBalance(ctx context.Context, id int64, amount float64) error {
	_, err := AddUserBalanceSQL(ctx, r.clientFor(ctx), id, amount, false)
	return err
}

type transactionalBalanceRedeemRepo struct {
	*redeemRepoStub
	client *dbent.Client
	fail   error
}

func (r *transactionalBalanceRedeemRepo) Create(ctx context.Context, code *RedeemCode) error {
	if r.fail != nil {
		return r.fail
	}
	client := r.client
	if tx := dbent.TxFromContext(ctx); tx != nil {
		client = tx.Client()
	}
	var expiresAt, usedBy, usedAt, groupID any
	if code.ExpiresAt != nil {
		expiresAt = *code.ExpiresAt
	}
	if code.UsedBy != nil {
		usedBy = *code.UsedBy
	}
	if code.UsedAt != nil {
		usedAt = *code.UsedAt
	}
	if code.GroupID != nil {
		groupID = *code.GroupID
	}
	_, err := client.ExecContext(
		ctx,
		`INSERT INTO redeem_codes (code, type, value, status, notes, validity_days, expires_at, used_by, used_at, group_id, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		code.Code, code.Type, code.Value, code.Status, code.Notes, code.ValidityDays,
		expiresAt, usedBy, usedAt, groupID, time.Now().UTC(),
	)
	return err
}

func mustEnsureRedeemCodesTable(t *testing.T, client *dbent.Client) {
	t.Helper()
	_, err := client.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS redeem_codes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NULL UNIQUE,
			code_hash TEXT NULL UNIQUE,
			code_prefix TEXT NULL,
			type TEXT NOT NULL DEFAULT 'balance',
			value REAL NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'unused',
			used_by INTEGER NULL,
			used_at TIMESTAMP NULL,
			notes TEXT NULL,
			source_ref TEXT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			expires_at TIMESTAMP NULL,
			group_id INTEGER NULL,
			validity_days INTEGER NOT NULL DEFAULT 30,
			subsite_id INTEGER NULL
		)`)
	require.NoError(t, err)
}

func newTransactionalBalanceUser(t *testing.T, client *dbent.Client, balance float64) *User {
	t.Helper()
	stored, err := CreateUserSQL(context.Background(), client, &User{Email: "balance-provenance@example.test", PasswordHash: "test-hash", Role: RoleUser, Status: StatusActive, Balance: balance, Concurrency: 1})
	require.NoError(t, err)
	return &User{ID: stored.ID, Email: stored.Email, Username: stored.Username, Balance: stored.Balance}
}

type authCacheInvalidatorStub struct {
	userIDs  []int64
	groupIDs []int64
	keys     []string
}

type adminRechargeAffiliateAccruerStub struct {
	calls  []adminRechargeAffiliateAccrual
	rebate float64
	err    error
}

type adminRechargeAffiliateAccrual struct {
	userID int64
	amount float64
}

func (s *adminRechargeAffiliateAccruerStub) AccrueInviteRebate(_ context.Context, userID int64, amount float64) (float64, error) {
	s.calls = append(s.calls, adminRechargeAffiliateAccrual{userID: userID, amount: amount})
	return s.rebate, s.err
}

func adminRechargeSettingService(enabled bool) *SettingService {
	values := map[string]string{
		SettingKeyAffiliateAdminRechargeEnabled: "false",
	}
	if enabled {
		values[SettingKeyAffiliateAdminRechargeEnabled] = "true"
	}
	return NewSettingService(&settingRepoStub{values: values}, nil)
}

func (s *authCacheInvalidatorStub) InvalidateAuthCacheByKey(ctx context.Context, key string) {
	s.keys = append(s.keys, key)
}
func (s *authCacheInvalidatorStub) InvalidateAuthCacheByHash(ctx context.Context, hash string) {
	if hash == "" {
		return
	}
	s.InvalidateAuthCacheByKey(ctx, hash)
}
func (s *authCacheInvalidatorStub) InvalidateAuthCacheForAPIKey(ctx context.Context, apiKey *APIKey) {
	if apiKey == nil {
		return
	}
	if apiKey.KeyHash != "" {
		s.InvalidateAuthCacheByHash(ctx, apiKey.KeyHash)
	}
	if apiKey.Key != "" {
		s.InvalidateAuthCacheByKey(ctx, apiKey.Key)
	}
}

func (s *authCacheInvalidatorStub) InvalidateAuthCacheByUserID(ctx context.Context, userID int64) {
	s.userIDs = append(s.userIDs, userID)
}

func (s *authCacheInvalidatorStub) InvalidateAuthCacheByGroupID(ctx context.Context, groupID int64) {
	s.groupIDs = append(s.groupIDs, groupID)
}

// 管理员调账必须走原子的 AdjustBalance/SetBalance，而不是"读余额→算新值→整行写回"，
// 后者会把并发的计费扣款覆盖掉。userRepoStub.Update 对未预期的调用会 panic，
// 因此这里同时证明它没被走到。
func TestAdminService_UpdateUserBalance_UsesAtomicPrimitives(t *testing.T) {
	tests := []struct {
		name      string
		operation string
		amount    float64
		want      BalanceChange
	}{
		{name: "add", operation: "add", amount: 5, want: BalanceChange{Old: 10, New: 15}},
		{name: "subtract", operation: "subtract", amount: 4, want: BalanceChange{Old: 10, New: 6}},
		{name: "set", operation: "set", amount: 2, want: BalanceChange{Old: 10, New: 2}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 7, Balance: 10}}}
			svc := &adminServiceImpl{
				userRepo:       repo,
				redeemCodeRepo: &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}},
				entClient:      newAdminServiceAuthIdentityBindingTestClient(t),
			}

			user, err := svc.UpdateUserBalance(context.Background(), 7, tt.amount, tt.operation, "")
			require.NoError(t, err)
			require.Equal(t, []BalanceChange{tt.want}, repo.changes)
			require.Equal(t, tt.want.New, user.Balance)
		})
	}
}

func TestAdminService_UpdateUserBalance_RejectsNegativeResult(t *testing.T) {
	repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 7, Balance: 3}}}
	svc := &adminServiceImpl{
		userRepo:       repo,
		redeemCodeRepo: &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}},
		entClient:      newAdminServiceAuthIdentityBindingTestClient(t),
	}

	_, err := svc.UpdateUserBalance(context.Background(), 7, 4, "subtract", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "balance cannot be negative")
	require.Empty(t, repo.changes, "refused adjustment must not be applied")
	require.Equal(t, 3.0, repo.user.Balance)
}

func TestAdminService_UpdateUserBalance_RejectsUnknownOperation(t *testing.T) {
	repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 7, Balance: 10}}}
	svc := &adminServiceImpl{
		userRepo:       repo,
		redeemCodeRepo: &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}},
		entClient:      newAdminServiceAuthIdentityBindingTestClient(t),
	}

	_, err := svc.UpdateUserBalance(context.Background(), 7, 1, "multiply", "")
	require.Error(t, err)
	require.Empty(t, repo.changes)
}

func TestAdminService_UpdateUserBalance_InvalidatesAuthCache(t *testing.T) {
	baseRepo := &userRepoStub{user: &User{ID: 7, Balance: 10}}
	repo := &balanceUserRepoStub{userRepoStub: baseRepo}
	redeemRepo := &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}}
	invalidator := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{
		userRepo:             repo,
		redeemCodeRepo:       redeemRepo,
		authCacheInvalidator: invalidator,
		entClient:            newAdminServiceAuthIdentityBindingTestClient(t),
	}

	_, err := svc.UpdateUserBalance(context.Background(), 7, 5, "add", "")
	require.NoError(t, err)
	require.Equal(t, []int64{7}, invalidator.userIDs)
	require.Len(t, redeemRepo.created, 1)
}

func TestAdminService_UpdateUserBalance_NoChangeNoInvalidate(t *testing.T) {
	baseRepo := &userRepoStub{user: &User{ID: 7, Balance: 10}}
	repo := &balanceUserRepoStub{userRepoStub: baseRepo}
	redeemRepo := &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}}
	invalidator := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{
		userRepo:             repo,
		redeemCodeRepo:       redeemRepo,
		authCacheInvalidator: invalidator,
		entClient:            newAdminServiceAuthIdentityBindingTestClient(t),
	}

	_, err := svc.UpdateUserBalance(context.Background(), 7, 10, "set", "")
	require.NoError(t, err)
	require.Empty(t, invalidator.userIDs)
	require.Empty(t, redeemRepo.created)
}

func TestAdminService_UpdateUserBalance_AdminRechargeAffiliateRebate(t *testing.T) {
	tests := []struct {
		name      string
		setting   *SettingService
		operation string
		amount    float64
		wantCalls []adminRechargeAffiliateAccrual
	}{
		{
			name:      "enabled by default when setting unset",
			setting:   NewSettingService(&settingRepoStub{values: map[string]string{}}, nil),
			operation: "add",
			amount:    5,
			wantCalls: []adminRechargeAffiliateAccrual{{userID: 7, amount: 5}},
		},
		{
			name:      "explicitly disabled",
			setting:   adminRechargeSettingService(false),
			operation: "add",
			amount:    5,
		},
		{
			name:      "enabled add",
			setting:   adminRechargeSettingService(true),
			operation: "add",
			amount:    0.1,
			wantCalls: []adminRechargeAffiliateAccrual{{userID: 7, amount: 0.1}},
		},
		{
			name:      "enabled set increase accrues on balanceDiff",
			setting:   adminRechargeSettingService(true),
			operation: "set",
			amount:    15,
			wantCalls: []adminRechargeAffiliateAccrual{{userID: 7, amount: 5}},
		},
		{
			name:      "enabled subtract",
			setting:   adminRechargeSettingService(true),
			operation: "subtract",
			amount:    5,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			baseRepo := &userRepoStub{user: &User{ID: 7, Balance: 10}}
			repo := &balanceUserRepoStub{userRepoStub: baseRepo}
			redeemRepo := &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}}
			affiliate := &adminRechargeAffiliateAccruerStub{}
			svc := &adminServiceImpl{
				userRepo:         repo,
				redeemCodeRepo:   redeemRepo,
				settingService:   tt.setting,
				affiliateService: affiliate,
				entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
			}

			_, err := svc.UpdateUserBalance(context.Background(), 7, tt.amount, tt.operation, "")
			require.NoError(t, err)
			require.Equal(t, tt.wantCalls, affiliate.calls)
		})
	}
}

func TestAdminService_UpdateUserBalance_AffiliateFailureDoesNotRollbackRecharge(t *testing.T) {
	baseRepo := &userRepoStub{user: &User{ID: 7, Balance: 10}}
	repo := &balanceUserRepoStub{userRepoStub: baseRepo}
	redeemRepo := &balanceRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}}
	affiliate := &adminRechargeAffiliateAccruerStub{err: errors.New("affiliate unavailable")}
	svc := &adminServiceImpl{
		userRepo:         repo,
		redeemCodeRepo:   redeemRepo,
		settingService:   adminRechargeSettingService(true),
		affiliateService: affiliate,
		entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
	}

	user, err := svc.UpdateUserBalance(context.Background(), 7, 5, "add", "")
	require.NoError(t, err)
	require.Equal(t, 15.0, user.Balance)
	require.Equal(t, []adminRechargeAffiliateAccrual{{userID: 7, amount: 5}}, affiliate.calls)
	require.Len(t, redeemRepo.created, 1)
}

func TestAdminService_UpdateUserBalance_SourceFailureRollsBackBalance(t *testing.T) {
	client := newAdminServiceAuthIdentityBindingTestClient(t)
	mustEnsureRedeemCodesTable(t, client)
	stored := newTransactionalBalanceUser(t, client, 10)
	repo := &transactionalBalanceUserRepo{client: client}
	svc := &adminServiceImpl{
		userRepo:       repo,
		redeemCodeRepo: &transactionalBalanceRedeemRepo{redeemRepoStub: &redeemRepoStub{}, client: client, fail: errors.New("source store unavailable")},
		entClient:      client,
	}

	_, err := svc.UpdateUserBalance(context.Background(), stored.ID, 5, "add", "incident adjustment")
	require.ErrorContains(t, err, "create balance adjustment source record")

	current, err := GetUserByIDSQL(context.Background(), client, stored.ID)
	require.NoError(t, err)
	require.Equal(t, 10.0, current.Balance)
	rows, err := client.QueryContext(context.Background(), `SELECT COUNT(*) FROM redeem_codes`)
	require.NoError(t, err)
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	require.NoError(t, rows.Close())
	require.Zero(t, count)
}

func TestAdminService_UpdateUserBalance_CommitsBalanceWithSource(t *testing.T) {
	client := newAdminServiceAuthIdentityBindingTestClient(t)
	mustEnsureRedeemCodesTable(t, client)
	stored := newTransactionalBalanceUser(t, client, 10)
	svc := &adminServiceImpl{
		userRepo:       &transactionalBalanceUserRepo{client: client},
		redeemCodeRepo: &transactionalBalanceRedeemRepo{redeemRepoStub: &redeemRepoStub{}, client: client},
		entClient:      client,
	}

	user, err := svc.UpdateUserBalance(context.Background(), stored.ID, 5, "add", "incident adjustment")
	require.NoError(t, err)
	require.Equal(t, 15.0, user.Balance)

	current, err := GetUserByIDSQL(context.Background(), client, stored.ID)
	require.NoError(t, err)
	require.Equal(t, 15.0, current.Balance)
	rows, err := client.QueryContext(context.Background(), `SELECT type, value, status, used_by, notes FROM redeem_codes`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	var (
		codeType string
		value    float64
		status   string
		usedBy   sql.NullInt64
		notes    sql.NullString
	)
	require.NoError(t, rows.Scan(&codeType, &value, &status, &usedBy, &notes))
	require.False(t, rows.Next())
	require.Equal(t, AdjustmentTypeAdminBalance, codeType)
	require.Equal(t, 5.0, value)
	require.Equal(t, StatusUsed, status)
	require.True(t, usedBy.Valid)
	require.Equal(t, stored.ID, usedBy.Int64)
	require.True(t, notes.Valid)
	require.Equal(t, "incident adjustment", notes.String)
}
