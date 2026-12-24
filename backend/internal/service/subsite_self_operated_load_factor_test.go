//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestCreateOwnerSelfOperatedAccount_LoadFactorNormalizationAndValidation(t *testing.T) {
	ctx := context.Background()
	subID := int64(710)
	subsite := &Subsite{ID: subID, OwnerUserID: 7101, Status: SubsiteStatusActive}

	baseInput := func(lf *int) SubsiteSelfOperatedAccountCreateInput {
		return SubsiteSelfOperatedAccountCreateInput{
			Name:        "Subsite LF Account",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Concurrency: 5,
			LoadFactor:  lf,
			Credentials: map[string]any{
				"api_key":  "local-test-val",
				"base_url": "https://api.openai.com",
			},
		}
	}

	t.Run("nil, zero, and negative load_factor persist as nil", func(t *testing.T) {
		zero := 0
		neg := -5
		for _, tc := range []struct {
			name string
			lf   *int
		}{
			{name: "nil", lf: nil},
			{name: "zero", lf: &zero},
			{name: "negative", lf: &neg},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := newM2ProbeConsoleAccountRepo()
				svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				svc.SetSelfOperatedDeps(repo, nil, nil)

				created, err := svc.CreateOwnerSelfOperatedAccount(ctx, subsite, 7101, baseInput(tc.lf))
				require.NoError(t, err)
				require.Nil(t, created.LoadFactor)
				require.Nil(t, repo.accounts[created.ID].LoadFactor)
				require.Equal(t, 5, created.EffectiveLoadFactor())
			})
		}
	})

	t.Run("positive load_factor within bounds persists as defensive copy", func(t *testing.T) {
		for _, want := range []int{1, 20, 10000} {
			repo := newM2ProbeConsoleAccountRepo()
			svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			svc.SetSelfOperatedDeps(repo, nil, nil)

			v := want
			created, err := svc.CreateOwnerSelfOperatedAccount(ctx, subsite, 7101, baseInput(&v))
			require.NoError(t, err)
			v = 999 // Mutating caller pointer must not mutate persisted account.
			require.NotNil(t, created.LoadFactor)
			require.Equal(t, want, *created.LoadFactor)
			require.NotNil(t, repo.accounts[created.ID].LoadFactor)
			require.Equal(t, want, *repo.accounts[created.ID].LoadFactor)
		}
	})

	t.Run("load_factor above 10000 returns 400 before repo write", func(t *testing.T) {
		repo := newM2ProbeConsoleAccountRepo()
		svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		svc.SetSelfOperatedDeps(repo, nil, nil)

		tooHigh := 10001
		created, err := svc.CreateOwnerSelfOperatedAccount(ctx, subsite, 7101, baseInput(&tooHigh))
		require.Nil(t, created)
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		require.Equal(t, "INVALID_LOAD_FACTOR", infraerrors.Reason(err))
		require.Empty(t, repo.accounts)
	})
}

func TestUpdateOwnerSelfOperatedAccount_LoadFactorNormalizationAndValidation(t *testing.T) {
	ctx := context.Background()
	subID := int64(711)
	subsite := &Subsite{ID: subID, OwnerUserID: 7111, Status: SubsiteStatusActive}

	repo := newM2ProbeConsoleAccountRepo()
	svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.SetSelfOperatedDeps(repo, nil, nil)

	created, err := svc.CreateOwnerSelfOperatedAccount(ctx, subsite, 7111, SubsiteSelfOperatedAccountCreateInput{
		Name:        "Subsite LF Update",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 8,
		Credentials: map[string]any{
			"api_key":  "local-test-val",
			"base_url": "https://api.openai.com",
		},
	})
	require.NoError(t, err)
	require.Nil(t, created.LoadFactor)

	// Set valid positive load_factor.
	lf25 := 25
	updated, err := svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		LoadFactor: &lf25,
	})
	require.NoError(t, err)
	require.NotNil(t, updated.LoadFactor)
	require.Equal(t, 25, *updated.LoadFactor)

	// Partial update omitting LoadFactor preserves existing positive value.
	renamed := "Subsite LF Renamed"
	updated, err = svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Name: &renamed,
	})
	require.NoError(t, err)
	require.NotNil(t, updated.LoadFactor)
	require.Equal(t, 25, *updated.LoadFactor)

	// Out-of-range value rejected with 400 and leaves existing value intact.
	tooHigh := 10001
	_, err = svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		LoadFactor: &tooHigh,
	})
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Equal(t, "INVALID_LOAD_FACTOR", infraerrors.Reason(err))
	require.NotNil(t, repo.accounts[created.ID].LoadFactor)
	require.Equal(t, 25, *repo.accounts[created.ID].LoadFactor)

	// Explicit 0 clears LoadFactor to nil (never persists literal 0).
	zero := 0
	updated, err = svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		LoadFactor: &zero,
	})
	require.NoError(t, err)
	require.Nil(t, updated.LoadFactor)
	require.Nil(t, repo.accounts[created.ID].LoadFactor)

	// Explicit negative also clears LoadFactor to nil.
	lf12 := 12
	_, err = svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		LoadFactor: &lf12,
	})
	require.NoError(t, err)
	neg := -3
	updated, err = svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		LoadFactor: &neg,
	})
	require.NoError(t, err)
	require.Nil(t, updated.LoadFactor)
	require.Nil(t, repo.accounts[created.ID].LoadFactor)

	// Legacy DB row with literal 0 is healed to nil even on partial updates omitting LoadFactor.
	legacyZero := 0
	repo.accounts[created.ID].LoadFactor = &legacyZero
	renamed2 := "Subsite LF Healed"
	updated, err = svc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Name: &renamed2,
	})
	require.NoError(t, err)
	require.Nil(t, updated.LoadFactor)
	require.Nil(t, repo.accounts[created.ID].LoadFactor)
}

func TestDuplicateOwnerSelfOperatedAccount_LoadFactorNormalization(t *testing.T) {
	ctx := context.Background()
	subID := int64(712)
	subsite := &Subsite{ID: subID, OwnerUserID: 7121, Status: SubsiteStatusActive}

	repo := newM2ProbeConsoleAccountRepo()
	svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.SetSelfOperatedDeps(repo, nil, nil)

	legacyZero := 0
	neg := -2
	valid := 30
	repo.accounts[1] = &Account{
		ID:          1,
		SubsiteID:   &subID,
		Name:        "Legacy Zero Source",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "local-test-val", "base_url": "https://api.openai.com"},
		Concurrency: 5,
		LoadFactor:  &legacyZero,
		Status:      StatusActive,
		Schedulable: true,
	}
	repo.accounts[2] = &Account{
		ID:          2,
		SubsiteID:   &subID,
		Name:        "Legacy Neg Source",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "local-test-val", "base_url": "https://api.openai.com"},
		Concurrency: 5,
		LoadFactor:  &neg,
		Status:      StatusActive,
		Schedulable: true,
	}
	repo.accounts[3] = &Account{
		ID:          3,
		SubsiteID:   &subID,
		Name:        "Positive LF Source",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "local-test-val", "base_url": "https://api.openai.com"},
		Concurrency: 5,
		LoadFactor:  &valid,
		Status:      StatusActive,
		Schedulable: true,
	}

	dupZero, err := svc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, 7121, 1, "Dup Zero", "")
	require.NoError(t, err)
	require.Nil(t, dupZero.LoadFactor)
	require.Nil(t, repo.accounts[dupZero.ID].LoadFactor)

	dupNeg, err := svc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, 7121, 2, "Dup Neg", "")
	require.NoError(t, err)
	require.Nil(t, dupNeg.LoadFactor)
	require.Nil(t, repo.accounts[dupNeg.ID].LoadFactor)

	dupPos, err := svc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, 7121, 3, "Dup Pos", "")
	require.NoError(t, err)
	require.NotNil(t, dupPos.LoadFactor)
	require.Equal(t, 30, *dupPos.LoadFactor)
	require.NotSame(t, repo.accounts[3].LoadFactor, dupPos.LoadFactor)
}

func TestBatchUpdateOwnerSelfOperatedAccounts_LoadFactorSanitizesLegacyZero(t *testing.T) {
	ctx := context.Background()
	subID := int64(713)
	subsite := &Subsite{ID: subID, OwnerUserID: 7131, Status: SubsiteStatusActive}

	repo := newM2ProbeConsoleAccountRepo()
	svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.SetSelfOperatedDeps(repo, nil, nil)

	legacyZero := 0
	valid := 15
	repo.accounts[201] = &Account{
		ID:          201,
		SubsiteID:   &subID,
		Name:        "Batch Legacy Zero",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    10,
		LoadFactor:  &legacyZero,
		Status:      StatusActive,
		Schedulable: true,
	}
	repo.accounts[202] = &Account{
		ID:          202,
		SubsiteID:   &subID,
		Name:        "Batch Positive LF",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    10,
		LoadFactor:  &valid,
		Status:      StatusActive,
		Schedulable: true,
	}

	nextPriority := 40
	res, err := svc.BatchUpdateOwnerSelfOperatedAccounts(ctx, subsite, []int64{201, 202}, SubsiteSelfOperatedAccountBatchUpdateFields{
		Priority: &nextPriority,
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.SuccessCount)
	require.Nil(t, repo.accounts[201].LoadFactor)
	require.NotNil(t, repo.accounts[202].LoadFactor)
	require.Equal(t, 15, *repo.accounts[202].LoadFactor)
}
