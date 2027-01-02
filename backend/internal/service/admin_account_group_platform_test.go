//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestIsAccountPlatformCompatibleWithGroup(t *testing.T) {
	tests := []struct {
		name            string
		accountPlatform string
		mixedScheduling bool
		groupPlatform   string
		want            bool
	}{
		{name: "same platform", accountPlatform: PlatformOpenAI, groupPlatform: PlatformOpenAI, want: true},
		{name: "cross platform rejected", accountPlatform: PlatformAnthropic, groupPlatform: PlatformOpenAI, want: false},
		{name: "gemini account rejected from openai group", accountPlatform: PlatformGemini, groupPlatform: PlatformOpenAI, want: false},
		{name: "composite group allows gemini", accountPlatform: PlatformGemini, groupPlatform: PlatformComposite, want: true},
		{name: "composite group allows deepseek", accountPlatform: PlatformDeepseek, groupPlatform: PlatformComposite, want: true},
		{name: "composite account rejected", accountPlatform: PlatformComposite, groupPlatform: PlatformComposite, want: false},
		{name: "antigravity mixed anthropic", accountPlatform: PlatformAntigravity, mixedScheduling: true, groupPlatform: PlatformAnthropic, want: true},
		{name: "antigravity mixed gemini", accountPlatform: PlatformAntigravity, mixedScheduling: true, groupPlatform: PlatformGemini, want: true},
		{name: "antigravity mixed openai", accountPlatform: PlatformAntigravity, mixedScheduling: true, groupPlatform: PlatformOpenAI, want: false},
		{name: "antigravity unmixed anthropic", accountPlatform: PlatformAntigravity, groupPlatform: PlatformAnthropic, want: false},
		{name: "fork 6531df29bf openai to gemini allowed", accountPlatform: PlatformOpenAI, groupPlatform: PlatformGemini, want: true},
		{name: "fork 6531df29bf grok to gemini allowed", accountPlatform: PlatformGrok, groupPlatform: PlatformGemini, want: true},
		{name: "fork 6531df29bf kimi to gemini allowed", accountPlatform: PlatformKimi, groupPlatform: PlatformGemini, want: true},
		{name: "fork 6531df29bf zhipu to gemini allowed", accountPlatform: PlatformZhipu, groupPlatform: PlatformGemini, want: true},
		{name: "fork 6531df29bf deepseek to gemini allowed", accountPlatform: PlatformDeepseek, groupPlatform: PlatformGemini, want: true},
		{name: "anthropic to gemini rejected", accountPlatform: PlatformAnthropic, groupPlatform: PlatformGemini, want: false},
		{name: "empty platform rejected", accountPlatform: "", groupPlatform: PlatformOpenAI, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isAccountPlatformCompatibleWithGroup(tc.accountPlatform, tc.mixedScheduling, tc.groupPlatform))
		})
	}
}

func TestAdminService_BulkUpdateAccounts_GroupPlatformCompatibility(t *testing.T) {
	subsiteID := int64(88)
	groups := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			10: {ID: 10, Name: "openai-g", Platform: PlatformOpenAI},
			11: {ID: 11, Name: "anthropic-g", Platform: PlatformAnthropic},
			12: {ID: 12, Name: "gemini-g", Platform: PlatformGemini},
			13: {ID: 13, Name: "antigravity-g", Platform: PlatformAntigravity},
			20: {ID: 20, Name: "composite-g", Platform: PlatformComposite},
			30: {ID: 30, Name: "subsite-openai-g", Platform: PlatformOpenAI, SubsiteID: &subsiteID},
		},
	}

	tests := []struct {
		name          string
		cfg           *config.Config
		accounts      []*Account
		input         *BulkUpdateAccountsInput
		wantErrReason string
		wantErrIs     error
		wantBound     map[int64][]int64
	}{
		{
			name: "rejects mixed ids for openai group",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
				{ID: 2, Name: "claude-1", Platform: PlatformAnthropic, Status: StatusActive},
				{ID: 3, Name: "gemini-1", Platform: PlatformGemini, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{1, 2, 3},
				GroupIDs:              &[]int64{10},
				SkipMixedChannelCheck: true,
			},
			wantErrReason: "ACCOUNT_GROUP_PLATFORM_MISMATCH",
		},
		{
			name: "rejects ungrouped filter across platforms",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
				{ID: 2, Name: "claude-1", Platform: PlatformAnthropic, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				Filters:  &BulkUpdateAccountFilters{Group: "ungrouped"},
				GroupIDs: &[]int64{10},
			},
			wantErrReason: "ACCOUNT_GROUP_PLATFORM_MISMATCH",
		},
		{
			name: "rejects missing account id",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{1, 999},
				GroupIDs:              &[]int64{10},
				SkipMixedChannelCheck: true,
			},
			wantErrIs: ErrAccountNotFound,
		},
		{
			name: "preserves subsite self-operated isolation",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{1},
				GroupIDs:              &[]int64{30},
				SkipMixedChannelCheck: true,
			},
			wantErrIs: ErrSubsiteSelfOperatedIsolation,
		},
		{
			name: "allows same platform",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
				{ID: 2, Name: "oai-2", Platform: PlatformOpenAI, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{1, 2},
				GroupIDs:              &[]int64{10},
				SkipMixedChannelCheck: true,
			},
			wantBound: map[int64][]int64{1: {10}, 2: {10}},
		},
		{
			name: "allows openai and deepseek into gemini group per fork 6531df29bf",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
				{ID: 2, Name: "ds-1", Platform: PlatformDeepseek, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{1, 2},
				GroupIDs:              &[]int64{12},
				SkipMixedChannelCheck: true,
			},
			wantBound: map[int64][]int64{1: {12}, 2: {12}},
		},
		{
			name: "allows composite group in standard mode including deepseek",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
				{ID: 2, Name: "ds-1", Platform: PlatformDeepseek, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{1, 2},
				GroupIDs:              &[]int64{20},
				SkipMixedChannelCheck: true,
			},
			wantBound: map[int64][]int64{1: {20}, 2: {20}},
		},
		{
			name: "rejects composite group in simple mode",
			cfg:  &config.Config{RunMode: config.RunModeSimple},
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{1},
				GroupIDs:   &[]int64{20},
			},
			wantErrReason: "SIMPLE_MODE_GROUP_NOT_BINDABLE",
		},
		{
			name: "allows clearing groups",
			accounts: []*Account{
				{ID: 1, Name: "oai-1", Platform: PlatformOpenAI, Status: StatusActive},
				{ID: 2, Name: "claude-1", Platform: PlatformAnthropic, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{1, 2},
				GroupIDs:   &[]int64{},
			},
			wantBound: map[int64][]int64{1: {}, 2: {}},
		},
		{
			name: "allows antigravity with mixed_scheduling",
			accounts: []*Account{
				{ID: 4, Name: "ag-1", Platform: PlatformAntigravity, Status: StatusActive, Extra: map[string]any{"mixed_scheduling": true}},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{4},
				GroupIDs:              &[]int64{11, 12},
				SkipMixedChannelCheck: true,
			},
			wantBound: map[int64][]int64{4: {11, 12}},
		},
		{
			name: "allows antigravity enabling mixed_scheduling",
			accounts: []*Account{
				{ID: 4, Name: "ag-1", Platform: PlatformAntigravity, Status: StatusActive},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{4},
				Extra:                 map[string]any{"mixed_scheduling": true},
				GroupIDs:              &[]int64{11},
				SkipMixedChannelCheck: true,
			},
			wantBound: map[int64][]int64{4: {11}},
		},
		{
			name: "rejects antigravity disabling mixed_scheduling with anthropic group",
			accounts: []*Account{
				{ID: 4, Name: "ag-1", Platform: PlatformAntigravity, Status: StatusActive, Extra: map[string]any{"mixed_scheduling": true}},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs:            []int64{4},
				Extra:                 map[string]any{"mixed_scheduling": false},
				GroupIDs:              &[]int64{11},
				SkipMixedChannelCheck: true,
			},
			wantErrReason: "ACCOUNT_GROUP_PLATFORM_MISMATCH",
		},
		{
			name: "rejects antigravity disabling mixed_scheduling without group_ids",
			accounts: []*Account{
				{ID: 4, Name: "ag-1", Platform: PlatformAntigravity, Status: StatusActive, Extra: map[string]any{"mixed_scheduling": true}, GroupIDs: []int64{11}},
			},
			input: &BulkUpdateAccountsInput{
				AccountIDs: []int64{4},
				Extra:      map[string]any{"mixed_scheduling": false},
			},
			wantErrReason: "ACCOUNT_GROUP_PLATFORM_MISMATCH",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			listAccounts := make([]Account, 0, len(tc.accounts))
			for _, acc := range tc.accounts {
				listAccounts = append(listAccounts, *acc)
			}
			repo := &accountRepoStubForBulkUpdate{
				getByIDsAccounts: tc.accounts,
				listData:         listAccounts,
			}
			svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups, cfg: tc.cfg}

			res, err := svc.BulkUpdateAccounts(context.Background(), tc.input)
			if tc.wantErrReason != "" {
				require.Nil(t, res)
				require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
				requireApplicationErrorReason(t, err, tc.wantErrReason)
				require.Zero(t, repo.bulkUpdateCalls)
				require.Empty(t, repo.bindGroupsCalls)
				return
			}
			if tc.wantErrIs != nil {
				require.Nil(t, res)
				require.ErrorIs(t, err, tc.wantErrIs)
				require.Zero(t, repo.bulkUpdateCalls)
				require.Empty(t, repo.bindGroupsCalls)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, tc.wantBound, repo.bindGroupsByAccount)
		})
	}
}

func TestAdminService_CreateAndUpdateAccount_GroupPlatformCompatibility(t *testing.T) {
	subsiteID := int64(88)
	groups := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			10: {ID: 10, Name: "openai-g", Platform: PlatformOpenAI},
			11: {ID: 11, Name: "anthropic-g", Platform: PlatformAnthropic},
			12: {ID: 12, Name: "gemini-g", Platform: PlatformGemini},
			13: {ID: 13, Name: "antigravity-g", Platform: PlatformAntigravity},
			20: {ID: 20, Name: "composite-g", Platform: PlatformComposite},
			30: {ID: 30, Name: "subsite-openai-g", Platform: PlatformOpenAI, SubsiteID: &subsiteID},
		},
	}

	t.Run("create rejects cross platform", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{createID: 1}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		acc, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                  "claude-acc",
			Platform:              PlatformAnthropic,
			Type:                  AccountTypeAPIKey,
			Credentials:           map[string]any{"api_key": "test-key-must-not-leak"},
			GroupIDs:              []int64{10},
			SkipDefaultGroupBind:  true,
			SkipMixedChannelCheck: true,
		})
		require.Nil(t, acc)
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
		require.Nil(t, repo.createAccount)
		require.Empty(t, repo.bindGroupsCalls)
	})

	t.Run("create preserves subsite isolation", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{createID: 2}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		acc, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                  "oai-acc",
			Platform:              PlatformOpenAI,
			Type:                  AccountTypeAPIKey,
			Credentials:           map[string]any{"api_key": "test-key-must-not-leak"},
			GroupIDs:              []int64{30},
			SkipDefaultGroupBind:  true,
			SkipMixedChannelCheck: true,
		})
		require.Nil(t, acc)
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
		require.Nil(t, repo.createAccount)
	})

	t.Run("create allows openai into gemini group and deepseek into composite", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{createID: 3}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		acc, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                  "oai-gemini",
			Platform:              PlatformOpenAI,
			Type:                  AccountTypeAPIKey,
			Credentials:           map[string]any{"api_key": "test-key-must-not-leak"},
			GroupIDs:              []int64{12},
			SkipDefaultGroupBind:  true,
			SkipMixedChannelCheck: true,
		})
		require.NoError(t, err)
		require.Equal(t, []int64{12}, repo.bindGroupsByAccount[acc.ID])

		repo.createID = 4
		dsAcc, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                  "ds-composite",
			Platform:              PlatformDeepseek,
			Type:                  AccountTypeAPIKey,
			Credentials:           map[string]any{"api_key": "test-key-must-not-leak"},
			GroupIDs:              []int64{20},
			SkipDefaultGroupBind:  true,
			SkipMixedChannelCheck: true,
		})
		require.NoError(t, err)
		require.Equal(t, []int64{20}, repo.bindGroupsByAccount[dsAcc.ID])
	})

	t.Run("create allows antigravity mixed_scheduling", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{createID: 5}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		acc, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
			Name:                  "ag-mixed",
			Platform:              PlatformAntigravity,
			Type:                  AccountTypeOAuth,
			Credentials:           map[string]any{"refresh_token": "rt"},
			Extra:                 map[string]any{"mixed_scheduling": true},
			GroupIDs:              []int64{11, 20},
			SkipDefaultGroupBind:  true,
			SkipMixedChannelCheck: true,
		})
		require.NoError(t, err)
		require.Equal(t, []int64{11, 20}, repo.bindGroupsByAccount[acc.ID])
	})

	t.Run("update rejects cross platform", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{
			getByIDAccounts: map[int64]*Account{
				7: {ID: 7, Name: "claude-7", Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive},
			},
		}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		updated, err := svc.UpdateAccount(context.Background(), 7, &UpdateAccountInput{
			GroupIDs:              &[]int64{10},
			SkipMixedChannelCheck: true,
		})
		require.Nil(t, updated)
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
		require.Empty(t, repo.updatedAccounts)
	})

	t.Run("update toggles antigravity mixed_scheduling", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{
			getByIDAccounts: map[int64]*Account{
				8: {ID: 8, Name: "ag-8", Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Extra: map[string]any{}},
			},
		}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		updated, err := svc.UpdateAccount(context.Background(), 8, &UpdateAccountInput{
			Extra:                 map[string]any{"mixed_scheduling": true},
			GroupIDs:              &[]int64{11},
			SkipMixedChannelCheck: true,
		})
		require.NoError(t, err)
		require.NotNil(t, updated)
		require.Equal(t, []int64{11}, repo.bindGroupsByAccount[8])

		repo.getByIDAccounts[8].GroupIDs = []int64{11}
		repo.updatedAccounts = nil
		rejected, err := svc.UpdateAccount(context.Background(), 8, &UpdateAccountInput{
			Extra: map[string]any{},
		})
		require.Nil(t, rejected)
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
		require.Empty(t, repo.updatedAccounts)
	})

	t.Run("update extra rejects disabling antigravity mixed_scheduling with anthropic group", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{
			getByIDAccounts: map[int64]*Account{
				9: {
					ID:       9,
					Name:     "ag-9",
					Platform: PlatformAntigravity,
					Type:     AccountTypeOAuth,
					Status:   StatusActive,
					Extra:    map[string]any{"mixed_scheduling": true},
					GroupIDs: []int64{11},
				},
			},
		}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		err := svc.UpdateAccountExtra(context.Background(), 9, map[string]any{"mixed_scheduling": false})
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
	})

	t.Run("validate account extra update rejects disabling antigravity mixed_scheduling without mutating input or repo", func(t *testing.T) {
		repo := &accountRepoStubForBulkUpdate{
			getByIDAccounts: map[int64]*Account{
				9: {
					ID:       9,
					Name:     "ag-9",
					Platform: PlatformAntigravity,
					Type:     AccountTypeOAuth,
					Status:   StatusActive,
					Extra:    map[string]any{"mixed_scheduling": true},
					GroupIDs: []int64{11},
				},
				10: {
					ID:       10,
					Name:     "ag-10",
					Platform: PlatformAntigravity,
					Type:     AccountTypeOAuth,
					Status:   StatusActive,
					Extra:    map[string]any{"mixed_scheduling": true},
					GroupIDs: []int64{13, 20},
				},
			},
		}
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}

		patch := map[string]any{
			"mixed_scheduling":     false,
			CustomUsageExtraKey:    map[string]any{"enabled": true},
			"email_note_preserved": "keep",
		}
		err := svc.ValidateAccountExtraUpdate(context.Background(), 9, patch)
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
		require.Contains(t, patch, CustomUsageExtraKey, "preflight validation must not mutate caller map")
		require.Equal(t, "keep", patch["email_note_preserved"])

		require.NoError(t, svc.ValidateAccountExtraUpdate(context.Background(), 10, map[string]any{"mixed_scheduling": false}))
	})
}

func TestAdminService_CreateShadow_GroupPlatformCompatibility(t *testing.T) {
	ctx := context.Background()
	groups := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			10: {ID: 10, Name: "openai-g", Platform: PlatformOpenAI},
			11: {ID: 11, Name: "anthropic-g", Platform: PlatformAnthropic},
			12: {ID: 12, Name: "gemini-g", Platform: PlatformGemini},
			13: {ID: 13, Name: "antigravity-g", Platform: PlatformAntigravity},
			20: {ID: 20, Name: "composite-g", Platform: PlatformComposite},
		},
	}

	t.Run("rejects incompatible explicit group", func(t *testing.T) {
		repo := newSparkShadowRepoStub()
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}
		parent := &Account{
			Name: "p", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Status: StatusActive, Credentials: map[string]any{"chatgpt_account_id": "o"},
		}
		require.NoError(t, repo.Create(ctx, parent))

		shadow, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{Name: "s", GroupIDs: []int64{11}})
		require.Nil(t, shadow)
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
		shadows, qerr := repo.ListShadowsByParent(ctx, parent.ID)
		require.NoError(t, qerr)
		require.Empty(t, shadows)
	})

	t.Run("rejects inherited incompatible group", func(t *testing.T) {
		repo := newSparkShadowRepoStub()
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}
		parent := &Account{
			Name: "p", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Status: StatusActive, Credentials: map[string]any{"chatgpt_account_id": "o"},
			GroupIDs: []int64{11},
		}
		require.NoError(t, repo.Create(ctx, parent))

		shadow, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{Name: "s"})
		require.Nil(t, shadow)
		requireApplicationErrorReason(t, err, "ACCOUNT_GROUP_PLATFORM_MISMATCH")
	})

	t.Run("allows openai gemini and composite groups", func(t *testing.T) {
		repo := newSparkShadowRepoStub()
		svc := &adminServiceImpl{accountRepo: repo, groupRepo: groups}
		parent := &Account{
			Name: "p", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Status: StatusActive, Credentials: map[string]any{"chatgpt_account_id": "o"},
		}
		require.NoError(t, repo.Create(ctx, parent))

		shadow, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{Name: "s", GroupIDs: []int64{10, 12, 20}})
		require.NoError(t, err)
		require.Equal(t, []int64{10, 12, 20}, shadow.GroupIDs)
	})
}
