//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestListSchedulableAccountLoadsMatchesListSchedulable(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	repo := newAccountRepositoryWithSQL(client, tx, nil)
	now := time.Now()
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	create := func(name string) *service.Account {
		return mustCreateAccount(t, client, &service.Account{Name: name, Schedulable: true})
	}

	positiveLoad := create("projection-positive-load")
	_, err := client.ExecContext(ctx, `UPDATE accounts SET concurrency = $1, load_factor = $2, priority = $3 WHERE id = $4`, 2, 9, 30, positiveLoad.ID)
	require.NoError(t, err)
	concurrencyFallback := create("projection-concurrency-fallback")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET concurrency = $1, priority = $2 WHERE id = $3`, 4, 10, concurrencyFallback.ID)
	require.NoError(t, err)
	zeroFallback := create("projection-zero-fallback")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET concurrency = $1, load_factor = $2, priority = $3 WHERE id = $4`, 0, 0, 20, zeroFallback.ID)
	require.NoError(t, err)

	disabled := create("projection-disabled")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET status = $1 WHERE id = $2`, service.StatusDisabled, disabled.ID)
	require.NoError(t, err)
	unschedulable := create("projection-unschedulable")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET schedulable = $1 WHERE id = $2`, false, unschedulable.ID)
	require.NoError(t, err)
	expired := create("projection-expired")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET expires_at = $1, auto_pause_on_expired = $2 WHERE id = $3`, past, true, expired.ID)
	require.NoError(t, err)
	expiredAllowed := create("projection-expired-allowed")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET expires_at = $1, auto_pause_on_expired = $2 WHERE id = $3`, past, false, expiredAllowed.ID)
	require.NoError(t, err)
	overloaded := create("projection-overloaded")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET overload_until = $1 WHERE id = $2`, future, overloaded.ID)
	require.NoError(t, err)
	overloadCleared := create("projection-overload-cleared")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET overload_until = $1 WHERE id = $2`, past, overloadCleared.ID)
	require.NoError(t, err)
	rateLimited := create("projection-rate-limited")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET rate_limit_reset_at = $1 WHERE id = $2`, future, rateLimited.ID)
	require.NoError(t, err)
	rateLimitCleared := create("projection-rate-limit-cleared")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET rate_limit_reset_at = $1 WHERE id = $2`, past, rateLimitCleared.ID)
	require.NoError(t, err)
	tempBlocked := create("projection-temp-blocked")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET temp_unschedulable_until = $1 WHERE id = $2`, future, tempBlocked.ID)
	require.NoError(t, err)
	tempCleared := create("projection-temp-cleared")
	_, err = client.ExecContext(ctx, `UPDATE accounts SET temp_unschedulable_until = $1 WHERE id = $2`, past, tempCleared.ID)
	require.NoError(t, err)

	accounts, err := repo.ListSchedulable(ctx)
	require.NoError(t, err)
	loads, err := repo.ListSchedulableAccountLoads(ctx)
	require.NoError(t, err)

	accountIDs := make([]int64, 0, len(accounts))
	wantByID := make(map[int64]int, len(accounts))
	for i := range accounts {
		accountIDs = append(accountIDs, accounts[i].ID)
		wantByID[accounts[i].ID] = accounts[i].EffectiveLoadFactor()
	}

	loadIDs := make([]int64, 0, len(loads))
	byID := make(map[int64]int, len(loads))
	for _, load := range loads {
		loadIDs = append(loadIDs, load.ID)
		byID[load.ID] = load.MaxConcurrency
	}
	require.Equal(t, accountIDs, loadIDs)
	targetIDs := map[int64]struct{}{
		positiveLoad.ID: {}, concurrencyFallback.ID: {}, zeroFallback.ID: {},
	}
	targetOrder := make([]int64, 0, len(targetIDs))
	for _, id := range loadIDs {
		if _, ok := targetIDs[id]; ok {
			targetOrder = append(targetOrder, id)
		}
	}
	require.Equal(t, []int64{concurrencyFallback.ID, zeroFallback.ID, positiveLoad.ID}, targetOrder)
	require.Equal(t, wantByID, byID)
	require.Equal(t, 9, byID[positiveLoad.ID])
	require.Equal(t, 4, byID[concurrencyFallback.ID])
	require.Equal(t, 1, byID[zeroFallback.ID])
	for _, included := range []*service.Account{expiredAllowed, overloadCleared, rateLimitCleared, tempCleared} {
		require.Contains(t, byID, included.ID)
	}
	for _, excluded := range []*service.Account{disabled, unschedulable, expired, overloaded, rateLimited, tempBlocked} {
		require.NotContains(t, byID, excluded.ID)
	}
}
