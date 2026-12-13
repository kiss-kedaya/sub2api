package handler

import (
	"context"
	stdsql "database/sql"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func testStrPtr(s string) *string { return &s }
func testInt64Ptr(v int64) *int64 { return &v }

func testQueryCount(ctx context.Context, exec service.AuthIdentitySQLExecutor, query string, args ...any) (int, error) {
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var count int
	if err := rows.Scan(&count); err != nil {
		return 0, err
	}
	return count, rows.Err()
}

func testQuerySingleID(ctx context.Context, exec service.AuthIdentitySQLExecutor, query string, args ...any) (int64, error) {
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, stdsql.ErrNoRows
	}
	var id int64
	if err := rows.Scan(&id); err != nil {
		return 0, err
	}
	if rows.Next() {
		return 0, service.ErrAuthIdentityNotSingular
	}
	return id, rows.Err()
}

func testOnlyPendingAuthSession(ctx context.Context, exec service.AuthIdentitySQLExecutor) (*service.PendingAuthSession, error) {
	id, err := testQuerySingleID(ctx, exec, `SELECT id FROM pending_auth_sessions LIMIT 2`)
	if err != nil {
		return nil, err
	}
	return service.GetPendingAuthSessionByID(ctx, exec, id)
}

func testCountPendingAuthSessions(ctx context.Context, exec service.AuthIdentitySQLExecutor) (int, error) {
	return testQueryCount(ctx, exec, `SELECT COUNT(*) FROM pending_auth_sessions`)
}

func testGetAuthIdentityByProviderAndSubject(ctx context.Context, exec service.AuthIdentitySQLExecutor, providerType, subject string) (*service.AuthIdentity, error) {
	id, err := testQuerySingleID(ctx, exec, `SELECT id FROM auth_identities WHERE provider_type = $1 AND provider_subject = $2 LIMIT 2`, providerType, subject)
	if err != nil {
		return nil, err
	}
	return service.GetAuthIdentityByID(ctx, exec, id)
}

func testCountAuthIdentitiesByProviderAndSubject(ctx context.Context, exec service.AuthIdentitySQLExecutor, providerType, subject string) (int, error) {
	return testQueryCount(ctx, exec, `SELECT COUNT(*) FROM auth_identities WHERE provider_type = $1 AND provider_subject = $2`, providerType, subject)
}

func testCountAuthIdentitiesWhere(ctx context.Context, exec service.AuthIdentitySQLExecutor, where string, args ...any) (int, error) {
	if where == "" {
		return testQueryCount(ctx, exec, `SELECT COUNT(*) FROM auth_identities`, args...)
	}
	return testQueryCount(ctx, exec, fmt.Sprintf(`SELECT COUNT(*) FROM auth_identities WHERE %s`, where), args...)
}

func testCountIdentityAdoptionDecisionsWhere(ctx context.Context, exec service.AuthIdentitySQLExecutor, where string, args ...any) (int, error) {
	if where == "" {
		return testQueryCount(ctx, exec, `SELECT COUNT(*) FROM identity_adoption_decisions`, args...)
	}
	return testQueryCount(ctx, exec, fmt.Sprintf(`SELECT COUNT(*) FROM identity_adoption_decisions WHERE %s`, where), args...)
}
