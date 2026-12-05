package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestListRecoverableBalancePreauthorizationsReturnsFinalizationData(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	authorizationCutoff := time.Now().UTC()
	finalizationCutoff := authorizationCutoff.Add(-30 * time.Second)
	expiresAt := authorizationCutoff.Add(-time.Minute)
	updatedAt := finalizationCutoff.Add(-time.Second)
	mock.ExpectQuery(`(?s)WITH auth_expired AS \(.*WHERE status IN \(0, 1\)\s+AND expires_at <= \$1\s+ORDER BY expires_at, id\s+LIMIT \$3\s+FOR UPDATE SKIP LOCKED\s*\).*finalization_stale AS \(.*WHERE status = 2\s+AND updated_at <= \$2\s+ORDER BY updated_at, id\s+LIMIT \$3\s+FOR UPDATE SKIP LOCKED\s*\).*UNION ALL.*ORDER BY sort_at, id\s+LIMIT \$3`).
		WithArgs(authorizationCutoff, finalizationCutoff, 500).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "api_key_id", "user_id", "team_id", "request_fingerprint", "authorization_fingerprint",
			"hold_usd", "amount_usd", "status", "expires_at", "updated_at",
		}).AddRow("request", 7, 42, nil, "actual", "authorization", "0.50", "0.25", 2, expiresAt, updatedAt))

	repo := &usageBillingRepository{db: db}
	records, err := repo.ListRecoverableBalancePreauthorizations(
		context.Background(), authorizationCutoff, finalizationCutoff, 0,
	)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "request", records[0].RequestID)
	require.Equal(t, "actual", records[0].RequestFingerprint)
	require.Equal(t, "authorization", records[0].AuthorizationFingerprint)
	require.Equal(t, service.BalanceSettlementFinalizationPending, records[0].Status)
	require.InDelta(t, 0.25, records[0].Amount, 1e-12)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListRecoverableBalancePreauthorizationsClampsBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cutoff := time.Now().UTC()
	mock.ExpectQuery(`(?s)WITH auth_expired AS \(.*FOR UPDATE SKIP LOCKED\s*\).*finalization_stale AS \(.*FOR UPDATE SKIP LOCKED\s*\).*UNION ALL.*LIMIT \$3`).
		WithArgs(cutoff, cutoff, 5000).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "api_key_id", "user_id", "team_id", "request_fingerprint", "authorization_fingerprint",
			"hold_usd", "amount_usd", "status", "expires_at", "updated_at",
		}))

	repo := &usageBillingRepository{db: db}
	records, err := repo.ListRecoverableBalancePreauthorizations(context.Background(), cutoff, cutoff, 99999)
	require.NoError(t, err)
	require.Empty(t, records)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListRecoverableBalancePreauthorizationsSQLUsesPartialIndexLiterals(t *testing.T) {
	require.Equal(t, int16(0), service.BalanceSettlementPrepared)
	require.Equal(t, int16(1), service.BalanceSettlementAuthorized)
	require.Equal(t, int16(2), service.BalanceSettlementFinalizationPending)
	require.Contains(t, listRecoverableBalancePreauthorizationsSQL, "WHERE status IN (0, 1)")
	require.Contains(t, listRecoverableBalancePreauthorizationsSQL, "WHERE status = 2")
	require.Contains(t, listRecoverableBalancePreauthorizationsSQL, "UNION ALL")
	require.Contains(t, listRecoverableBalancePreauthorizationsSQL, "LIMIT $3\n\t\tFOR UPDATE SKIP LOCKED")
	require.NotContains(t, listRecoverableBalancePreauthorizationsSQL, "status IN ($")
	require.NotContains(t, listRecoverableBalancePreauthorizationsSQL, "status = $")
}
