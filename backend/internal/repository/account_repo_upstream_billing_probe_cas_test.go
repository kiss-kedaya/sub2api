package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateUpstreamBillingProbeSnapshotRequiresSameIdentityAndSnapshot(t *testing.T) {
	tests := []struct {
		name     string
		affected int64
		wantErr  error
	}{
		{name: "same identity and snapshot", affected: 1},
		{name: "identity or snapshot changed", affected: 0, wantErr: service.ErrUpstreamBillingProbeIdentityChanged},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			driver := dbent.OpenDB(dbent.DialectPostgres, db)
			client := dbent.NewClient(dbent.Driver(driver))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectBegin()
			tx, err := client.Tx(context.Background())
			require.NoError(t, err)
			mock.ExpectQuery(`(?s)` + regexp.QuoteMeta("SELECT protocol, host, port") + `.*` + regexp.QuoteMeta("FOR SHARE")).
				WithArgs(int64(9)).
				WillReturnRows(sqlmock.NewRows([]string{"protocol", "host", "port", "username", "password", "status"}).
					AddRow("http", "127.0.0.1", 3128, "user", "pass", service.StatusActive))
			mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE accounts")+`.*`+regexp.QuoteMeta("WHERE id = $2")+`.*`+regexp.QuoteMeta("AND platform = $3")+`.*`+regexp.QuoteMeta("AND type = $4")+`.*`+regexp.QuoteMeta("AND credentials = (CASE WHEN credentials ? '_sealed'")+`.*`+regexp.QuoteMeta("AND proxy_id IS NOT DISTINCT FROM $6")+`.*`+regexp.QuoteMeta("COALESCE(extra -> 'upstream_billing_probe', 'null'::jsonb) = $7::jsonb")+`.*`+regexp.QuoteMeta("COALESCE(extra -> 'upstream_billing_probe_enabled', 'null'::jsonb) = $8::jsonb")+`.*`+regexp.QuoteMeta("COALESCE(extra -> 'upstream_billing_rate_sync_enabled', 'null'::jsonb) = $9::jsonb")+`.*`+regexp.QuoteMeta("AND ($10::numeric IS NULL OR rate_multiplier = $11::numeric)")).
				WithArgs(sqlmock.AnyArg(), int64(17), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test", "base_url": "http://127.0.0.1:8080"}), int64(9), `{"status":"stale"}`, "null", "null", nil, 1.0).
				WillReturnResult(sqlmock.NewResult(0, tt.affected))
			if tt.affected > 0 {
				mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
					WithArgs(service.SchedulerOutboxEventAccountChanged, int64(17), nil, nil, sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 1))
			}
			repo := newAccountRepositoryWithSQL(client, &recordingSQLExecutor{err: errors.New("must use transaction client")}, nil)
			proxyID := int64(9)
			account := &service.Account{
				ID:       17,
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeAPIKey,
				Credentials: map[string]any{
					"api_key":  "sk-test",
					"base_url": "http://127.0.0.1:8080",
				},
				ProxyID: &proxyID,
				Proxy: &service.Proxy{
					ID:       proxyID,
					Protocol: "http",
					Host:     "127.0.0.1",
					Port:     3128,
					Username: "user",
					Password: "pass",
					Status:   service.StatusActive,
				},
				Extra: map[string]any{
					service.UpstreamBillingProbeExtraKey: map[string]any{"status": "stale"},
				},
			}

			txCtx := dbent.NewTxContext(context.Background(), tx)
			err = repo.UpdateUpstreamBillingProbeSnapshot(txCtx, account, &service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK}, nil)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			mock.ExpectRollback()
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUpdateUpstreamBillingProbeSnapshotCommitsSnapshotAndOutboxAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	driver := dbent.OpenDB(dbent.DialectPostgres, db)
	client := dbent.NewClient(dbent.Driver(driver))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE accounts")+`.*`+regexp.QuoteMeta("rate_multiplier = CASE")+`.*`+regexp.QuoteMeta("THEN $10::numeric")+`.*`+regexp.QuoteMeta("AND credentials = (CASE WHEN credentials ? '_sealed'")+`.*`+regexp.QuoteMeta("AND proxy_id IS NOT DISTINCT FROM $6")+`.*`+regexp.QuoteMeta("COALESCE(extra -> 'upstream_billing_probe', 'null'::jsonb) = $7::jsonb")+`.*`+regexp.QuoteMeta("AND ($10::numeric IS NULL OR rate_multiplier = $11::numeric)")).
		WithArgs(sqlmock.AnyArg(), int64(17), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil, "null", "true", "true", 0.065, 1.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, int64(17), nil, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	account := &service.Account{
		ID:          17,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	rateMultiplier := 0.065

	err = repo.UpdateUpstreamBillingProbeSnapshot(
		context.Background(),
		account,
		&service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK},
		&rateMultiplier,
	)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateUpstreamBillingProbeSnapshotRejectsChangedProxyIdentity(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	tx, err := client.Tx(context.Background())
	require.NoError(t, err)
	mock.ExpectQuery(`(?s)` + regexp.QuoteMeta("SELECT protocol, host, port") + `.*` + regexp.QuoteMeta("FOR SHARE")).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"protocol", "host", "port", "username", "password", "status"}).
			AddRow("http", "new.example", 3128, "user", "pass", service.StatusActive))

	proxyID := int64(9)
	account := &service.Account{
		ID:          17,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
		ProxyID:     &proxyID,
		Proxy: &service.Proxy{
			ID: proxyID, Protocol: "http", Host: "old.example", Port: 3128,
			Username: "user", Password: "pass", Status: service.StatusActive,
		},
	}
	repo := newAccountRepositoryWithSQL(client, db, nil)
	err = repo.UpdateUpstreamBillingProbeSnapshot(dbent.NewTxContext(context.Background(), tx), account, &service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK}, nil)

	require.ErrorIs(t, err, service.ErrUpstreamBillingProbeIdentityChanged)
	mock.ExpectRollback()
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateUpstreamBillingProbeSnapshotRollsBackWhenOutboxFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	driver := dbent.OpenDB(dbent.DialectPostgres, db)
	client := dbent.NewClient(dbent.Driver(driver))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE accounts")+`.*`+regexp.QuoteMeta("AND proxy_id IS NOT DISTINCT FROM $6")+`.*`+regexp.QuoteMeta("COALESCE(extra -> 'upstream_billing_probe', 'null'::jsonb) = $7::jsonb")+`.*`+regexp.QuoteMeta("AND ($10::numeric IS NULL OR rate_multiplier = $11::numeric)")).
		WithArgs(sqlmock.AnyArg(), int64(18), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil, "null", "true", "true", 0.7, 1.0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).WillReturnError(errors.New("outbox failed"))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	account := &service.Account{
		ID:          18,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}
	rateMultiplier := 0.7

	err = repo.UpdateUpstreamBillingProbeSnapshot(
		context.Background(),
		account,
		&service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK},
		&rateMultiplier,
	)

	require.EqualError(t, err, "outbox failed")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateUpstreamBillingProbeSnapshotRejectsChangedBaselineRateMultiplier(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	baselineRate := 0.25
	candidateRate := 0.5

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE accounts")+`.*`+regexp.QuoteMeta("AND ($10::numeric IS NULL OR rate_multiplier = $11::numeric)")).
		WithArgs(sqlmock.AnyArg(), int64(19), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil, "null", "true", "true", candidateRate, baselineRate).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	account := &service.Account{
		ID:             19,
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		RateMultiplier: &baselineRate,
		Credentials:    map[string]any{"api_key": "sk-test"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}

	err = repo.UpdateUpstreamBillingProbeSnapshot(
		context.Background(),
		account,
		&service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK},
		&candidateRate,
	)

	require.ErrorIs(t, err, service.ErrUpstreamBillingProbeIdentityChanged)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateUpstreamBillingProbeSnapshotClearsRebaselineOnDeterministicOutcomes(t *testing.T) {
	tests := []struct {
		name            string
		snapshot        *service.UpstreamBillingProbeSnapshot
		rateMultiplier  *float64
		wantClearMarker bool
	}{
		{
			name:            "ok without rate change clears rebaseline",
			snapshot:        &service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK},
			wantClearMarker: true,
		},
		{
			name:            "unsupported clears rebaseline",
			snapshot:        &service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusUnsupported},
			wantClearMarker: true,
		},
		{
			name: "rejected rate sync clears rebaseline",
			snapshot: &service.UpstreamBillingProbeSnapshot{
				Status:                 service.UpstreamBillingProbeStatusOK,
				RateSyncRejectedReason: "out_of_range",
			},
			wantClearMarker: true,
		},
		{
			name:            "transient failure keeps rebaseline until TTL",
			snapshot:        &service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusFailed, LastError: "timeout"},
			wantClearMarker: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			expectedExtraExpr := regexp.QuoteMeta("extra = COALESCE(extra, '{}'::jsonb) || $1::jsonb")
			if tt.wantClearMarker {
				expectedExtraExpr = regexp.QuoteMeta("extra = (COALESCE(extra, '{}'::jsonb) - 'upstream_billing_rate_sync_rebaseline') || $1::jsonb")
			}

			mock.ExpectBegin()
			mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE accounts")+`.*`+expectedExtraExpr).
				WithArgs(sqlmock.AnyArg(), int64(21), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil, "null", "true", "true", tt.rateMultiplier, 1.0).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
				WithArgs(service.SchedulerOutboxEventAccountChanged, int64(21), nil, nil, sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()

			repo := newAccountRepositoryWithSQL(client, db, nil)
			account := &service.Account{
				ID:          21,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "sk-test"},
				Extra: map[string]any{
					service.UpstreamBillingProbeEnabledExtraKey:    true,
					service.UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			}
			require.NoError(t, repo.UpdateUpstreamBillingProbeSnapshot(context.Background(), account, tt.snapshot, tt.rateMultiplier))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUpdateUpstreamBalanceAlertStateMonotonicObservedAtFence(t *testing.T) {
	obsTime := time.Date(2026, 12, 6, 12, 5, 0, 123456000, time.UTC)

	t.Run("binds parsed observed_at timestamp with regex-guarded timestamptz fence", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })

		mock.ExpectExec(
			`(?s)`+regexp.QuoteMeta("UPDATE accounts")+
				`.*`+regexp.QuoteMeta("extra #>> '{upstream_balance_alert,enabled}' = 'true'")+
				`.*`+regexp.QuoteMeta("$6::timestamptz IS NULL")+
				`.*`+regexp.QuoteMeta("COALESCE(extra #>> '{upstream_balance_alert_state,observed_at}', '') ~")+
				`.*`+regexp.QuoteMeta("(extra #>> '{upstream_balance_alert_state,observed_at}')::timestamptz <= $6::timestamptz"),
		).WithArgs(
			sqlmock.AnyArg(),
			int64(71),
			service.PlatformOpenAI,
			service.AccountTypeAPIKey,
			mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-must-not-leak"}),
			obsTime,
		).WillReturnResult(sqlmock.NewResult(0, 1))

		repo := newAccountRepositoryWithSQL(client, db, nil)
		bal := 4.5
		err = repo.UpdateUpstreamBalanceAlertState(context.Background(), &service.Account{
			ID:          71,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		}, &service.UpstreamBalanceAlertState{
			Alerting:    true,
			LastBalance: &bal,
			Unit:        "USD",
			ObservedAt:  obsTime.Format(time.RFC3339Nano),
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("passes nil observed_at parameter when state has no observed_at", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })

		mock.ExpectExec(`(?s)`+regexp.QuoteMeta("UPDATE accounts")+`.*`+regexp.QuoteMeta("$6::timestamptz IS NULL")).
			WithArgs(
				sqlmock.AnyArg(),
				int64(72),
				service.PlatformOpenAI,
				service.AccountTypeAPIKey,
				mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-must-not-leak"}),
				nil,
			).WillReturnResult(sqlmock.NewResult(0, 1))

		repo := newAccountRepositoryWithSQL(client, db, nil)
		err = repo.UpdateUpstreamBalanceAlertState(context.Background(), &service.Account{
			ID:          72,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		}, &service.UpstreamBalanceAlertState{
			Alerting: false,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("allows clean state reset even when alert and auto_pause are disabled", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })

		mock.ExpectExec(
			`(?s)`+regexp.QuoteMeta("UPDATE accounts")+
				`.*`+regexp.QuoteMeta("extra ? 'upstream_balance_alert_state'")+
				`.*`+regexp.QuoteMeta("COALESCE($1::jsonb ->> 'alerting', 'false') = 'false'"),
		).WithArgs(
			sqlmock.AnyArg(),
			int64(73),
			service.PlatformOpenAI,
			service.AccountTypeAPIKey,
			mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-must-not-leak"}),
			nil,
		).WillReturnResult(sqlmock.NewResult(0, 1))

		repo := newAccountRepositoryWithSQL(client, db, nil)
		err = repo.UpdateUpstreamBalanceAlertState(context.Background(), &service.Account{
			ID:          73,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		}, &service.UpstreamBalanceAlertState{
			Alerting: false,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUpdateUpstreamBillingProbeSnapshotClearsRebaselineAtomicallyOnRateSync(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(
		`(?s)`+regexp.QuoteMeta("UPDATE accounts")+
			`.*`+regexp.QuoteMeta("extra = (COALESCE(extra, '{}'::jsonb) - 'upstream_billing_rate_sync_rebaseline') || $1::jsonb"),
	).WithArgs(
		sqlmock.AnyArg(),
		int64(81),
		service.PlatformOpenAI,
		service.AccountTypeAPIKey,
		mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-must-not-leak"}),
		nil,
		"null",
		"true",
		"true",
		0.4,
		0.3,
	).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, int64(81), nil, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	oldRate := 0.3
	newRate := 0.4
	account := &service.Account{
		ID:             81,
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		RateMultiplier: &oldRate,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:       true,
			service.UpstreamBillingRateSyncEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncRebaselineExtraKey: service.NewUpstreamBillingRateSyncRebaselineDeadline(time.Now().UTC()),
		},
	}

	err = repo.UpdateUpstreamBillingProbeSnapshot(
		context.Background(),
		account,
		&service.UpstreamBillingProbeSnapshot{Status: service.UpstreamBillingProbeStatusOK},
		&newRate,
	)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
