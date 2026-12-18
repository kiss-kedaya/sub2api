//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type clearErrorStatusStubAccountRepo struct {
	AccountRepository
	accounts    map[int64]*Account
	bulkUpdates []AccountBulkUpdate
}

func (r *clearErrorStatusStubAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	return &cp, nil
}

func (r *clearErrorStatusStubAccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Account, error) {
	acc, ok := r.accounts[id]
	if !ok || acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	return &cp, nil
}

func (r *clearErrorStatusStubAccountRepo) ListBySubsiteID(_ context.Context, _ int64, _ pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *clearErrorStatusStubAccountRepo) ListAllSelfOperated(_ context.Context, _ *int64, _ pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *clearErrorStatusStubAccountRepo) Update(_ context.Context, account *Account) error {
	cp := *account
	r.accounts[account.ID] = &cp
	return nil
}

func (r *clearErrorStatusStubAccountRepo) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.bulkUpdates = append(r.bulkUpdates, updates)
	return int64(len(ids)), nil
}

func TestAccountStatusTransitionsClearErrorMessageAcrossAllPaths(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	subsite := &Subsite{ID: subID}
	active := StatusActive
	disabled := StatusDisabled

	t.Run("UpdateOwnerSelfOperatedAccount clears error_message on active or leaving error", func(t *testing.T) {
		repo := &clearErrorStatusStubAccountRepo{accounts: map[int64]*Account{
			1: {ID: 1, Name: "a1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "upstream 401", SubsiteID: &subID},
			2: {ID: 2, Name: "a2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "upstream 403", SubsiteID: &subID},
		}}
		svc := &SubsiteConsoleService{}
		svc.SetSelfOperatedDeps(repo, nil, nil)

		got1, err := svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, 1, SubsiteSelfOperatedAccountUpdateInput{Status: &active})
		require.NoError(t, err)
		require.Equal(t, StatusActive, got1.Status)
		require.Empty(t, got1.ErrorMessage)

		got2, err := svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, 2, SubsiteSelfOperatedAccountUpdateInput{Status: &disabled})
		require.NoError(t, err)
		require.Equal(t, StatusDisabled, got2.Status)
		require.Empty(t, got2.ErrorMessage)
	})

	t.Run("ToggleOwnerSelfOperatedAccountStatus clears error_message", func(t *testing.T) {
		repo := &clearErrorStatusStubAccountRepo{accounts: map[int64]*Account{
			3: {ID: 3, Name: "a3", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "expired token", SubsiteID: &subID},
			4: {ID: 4, Name: "a4", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "revoked", SubsiteID: &subID},
		}}
		svc := &SubsiteConsoleService{}
		svc.SetSelfOperatedDeps(repo, nil, nil)

		got3, err := svc.ToggleOwnerSelfOperatedAccountStatus(ctx, subsite, 3, &active, nil)
		require.NoError(t, err)
		require.Equal(t, StatusActive, got3.Status)
		require.Empty(t, got3.ErrorMessage)

		got4, err := svc.ToggleOwnerSelfOperatedAccountStatus(ctx, subsite, 4, &disabled, nil)
		require.NoError(t, err)
		require.Equal(t, StatusDisabled, got4.Status)
		require.Empty(t, got4.ErrorMessage)
	})

	t.Run("BatchOwnerSelfOperatedAccounts enable and disable clear error_message in fallback loop", func(t *testing.T) {
		repo := &clearErrorStatusStubAccountRepo{accounts: map[int64]*Account{
			5: {ID: 5, Name: "a5", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "bad key", SubsiteID: &subID},
			6: {ID: 6, Name: "a6", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "bad key 2", SubsiteID: &subID},
		}}
		svc := &SubsiteConsoleService{}
		svc.SetSelfOperatedDeps(repo, nil, nil)

		resEnable, err := svc.BatchOwnerSelfOperatedAccounts(ctx, subsite, []int64{5}, "enable", nil)
		require.NoError(t, err)
		require.Equal(t, 1, resEnable.SuccessCount)
		require.Equal(t, StatusActive, repo.accounts[5].Status)
		require.Empty(t, repo.accounts[5].ErrorMessage)

		resDisable, err := svc.BatchOwnerSelfOperatedAccounts(ctx, subsite, []int64{6}, "disable", nil)
		require.NoError(t, err)
		require.Equal(t, 1, resDisable.SuccessCount)
		require.Equal(t, StatusDisabled, repo.accounts[6].Status)
		require.Empty(t, repo.accounts[6].ErrorMessage)
	})

	t.Run("Admin UpdateAccount and BulkUpdateAccounts clear error_message", func(t *testing.T) {
		repo := &clearErrorStatusStubAccountRepo{accounts: map[int64]*Account{
			7: {ID: 7, Name: "main-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "err1"},
			8: {ID: 8, Name: "main-2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "err2"},
		}}
		adminSvc := &adminServiceImpl{accountRepo: repo}

		got7, err := adminSvc.UpdateAccount(ctx, 7, &UpdateAccountInput{Status: StatusActive})
		require.NoError(t, err)
		require.Equal(t, StatusActive, got7.Status)
		require.Empty(t, got7.ErrorMessage)

		got8, err := adminSvc.UpdateAccount(ctx, 8, &UpdateAccountInput{Status: StatusDisabled})
		require.NoError(t, err)
		require.Equal(t, StatusDisabled, got8.Status)
		require.Empty(t, got8.ErrorMessage)

		bulkRes, err := adminSvc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{
			AccountIDs: []int64{7, 8},
			Status:     StatusActive,
		})
		require.NoError(t, err)
		require.Equal(t, 2, bulkRes.Success)
		require.Len(t, repo.bulkUpdates, 1)
		require.NotNil(t, repo.bulkUpdates[0].Status)
		require.Equal(t, StatusActive, *repo.bulkUpdates[0].Status)
		require.True(t, repo.bulkUpdates[0].ClearErrorMessage)
	})

	t.Run("AccountService.Update clears error_message on active or leaving error", func(t *testing.T) {
		repo := &clearErrorStatusStubAccountRepo{accounts: map[int64]*Account{
			9:  {ID: 9, Name: "svc-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "err9"},
			10: {ID: 10, Name: "svc-2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "err10"},
		}}
		accSvc := &AccountService{accountRepo: repo}

		got9, err := accSvc.Update(ctx, 9, UpdateAccountRequest{Status: &active})
		require.NoError(t, err)
		require.Equal(t, StatusActive, got9.Status)
		require.Empty(t, got9.ErrorMessage)

		got10, err := accSvc.Update(ctx, 10, UpdateAccountRequest{Status: &disabled})
		require.NoError(t, err)
		require.Equal(t, StatusDisabled, got10.Status)
		require.Empty(t, got10.ErrorMessage)
	})
}
