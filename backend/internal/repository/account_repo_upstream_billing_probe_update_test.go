package repository

import (
	"context"
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestLockAndMergeAccountProbeExtraUsesCurrentDatabaseSnapshot(t *testing.T) {
	tests := []struct {
		name              string
		identityUnchanged bool
		databaseEnabled   any
		databaseSnapshot  any
		inputExtra        map[string]any
		wantSnapshot      any
		wantEnabled       any
	}{
		{
			name:              "ordinary edit preserves current enable flag and snapshot created after account load",
			identityUnchanged: true,
			databaseEnabled:   []byte(`true`),
			databaseSnapshot:  []byte(`{"status":"ok"}`),
			inputExtra:        map[string]any{service.UpstreamBillingProbeEnabledExtraKey: false},
			wantSnapshot:      map[string]any{"status": "ok"},
			wantEnabled:       true,
		},
		{
			name:              "identity change clears stale snapshot",
			identityUnchanged: false,
			databaseEnabled:   []byte(`true`),
			databaseSnapshot:  []byte(`{"status":"ok"}`),
			inputExtra: map[string]any{
				service.UpstreamBillingProbeEnabledExtraKey: true,
				service.UpstreamBillingProbeExtraKey:        map[string]any{"status": "stale"},
			},
			wantEnabled: true,
		},
		{
			name:              "current explicit disable clears snapshot",
			identityUnchanged: true,
			databaseEnabled:   []byte(`false`),
			databaseSnapshot:  []byte(`{"status":"ok"}`),
			inputExtra: map[string]any{
				service.UpstreamBillingProbeEnabledExtraKey: true,
				service.UpstreamBillingProbeExtraKey:        map[string]any{"status": "stale"},
			},
			wantEnabled: false,
		},
		{
			name:              "missing database snapshot is not resurrected from stale input",
			identityUnchanged: true,
			databaseEnabled:   []byte(`true`),
			databaseSnapshot:  nil,
			inputExtra: map[string]any{
				service.UpstreamBillingProbeEnabledExtraKey: true,
				service.UpstreamBillingProbeExtraKey:        map[string]any{"status": "stale"},
			},
			wantEnabled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(27), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(tt.identityUnchanged, false, true, tt.databaseEnabled, nil, tt.databaseSnapshot, nil, nil, nil, nil, nil, false, ""))

			account := &service.Account{
				ID:          27,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "sk-test"},
				Extra:       tt.inputExtra,
			}
			got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
			require.NoError(t, err)
			if tt.wantSnapshot == nil {
				require.NotContains(t, got, service.UpstreamBillingProbeExtraKey)
			} else {
				require.Equal(t, tt.wantSnapshot, got[service.UpstreamBillingProbeExtraKey])
			}
			require.Equal(t, tt.wantEnabled, got[service.UpstreamBillingProbeEnabledExtraKey])
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func probeBoolPtr(value bool) *bool {
	return &value
}

func TestLockAndMergeAccountProbeExtraClearsStaleUserIDOnIdentityChange(t *testing.T) {
	tests := []struct {
		name              string
		identityUnchanged bool
		currentExtraJSON  []byte
		inputExtra        map[string]any
		wantUserID        any
	}{
		{
			name:              "credential change drops stale carried-over upstream_billing_user_id (including large IDs)",
			identityUnchanged: false,
			currentExtraJSON:  []byte(`{"upstream_billing_user_id":1234567}`),
			inputExtra: map[string]any{
				service.UpstreamBillingUserIDExtraKey: int64(1234567),
			},
			wantUserID: nil,
		},
		{
			name:              "credential change keeps explicitly updated upstream_billing_user_id",
			identityUnchanged: false,
			currentExtraJSON:  []byte(`{"upstream_billing_user_id":7}`),
			inputExtra: map[string]any{
				service.UpstreamBillingUserIDExtraKey: int64(8),
			},
			wantUserID: int64(8),
		},
		{
			name:              "ordinary edit preserves existing upstream_billing_user_id",
			identityUnchanged: true,
			currentExtraJSON:  []byte(`{"upstream_billing_user_id":7}`),
			inputExtra: map[string]any{
				service.UpstreamBillingUserIDExtraKey: int64(7),
			},
			wantUserID: int64(7),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(27), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-changed"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(tt.identityUnchanged, false, true, []byte(`true`), nil, []byte(`{"status":"ok"}`), nil, nil, nil, tt.currentExtraJSON, nil, false, ""))

			account := &service.Account{
				ID:          27,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-key-changed"},
				Extra:       tt.inputExtra,
			}
			got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
			require.NoError(t, err)
			if tt.wantUserID == nil {
				require.NotContains(t, got, service.UpstreamBillingUserIDExtraKey)
			} else {
				require.Equal(t, tt.wantUserID, got[service.UpstreamBillingUserIDExtraKey])
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// The probe switch drives the rate-sync switch and never the other way round:
// syncing depends on probing, so a row where sync is on but the probe key is
// missing must lose the sync flag instead of silently gaining periodic
// outbound calls on the next unrelated edit.
func TestLockAndMergeAccountProbeExtraNeverInfersProbeFromRateSync(t *testing.T) {
	tests := []struct {
		name                 string
		databaseEnabled      any
		databaseRateSync     any
		explicitProbeEnabled *bool
		explicitRateSync     *bool
		wantEnabled          any
		wantRateSync         any
	}{
		{
			name:             "sync on with missing probe key zeroes sync and keeps probing off",
			databaseEnabled:  nil,
			databaseRateSync: []byte(`true`),
			wantEnabled:      nil,
			wantRateSync:     false,
		},
		{
			name:             "sync on with probe off zeroes sync",
			databaseEnabled:  []byte(`false`),
			databaseRateSync: []byte(`true`),
			wantEnabled:      false,
			wantRateSync:     false,
		},
		{
			name:             "both on in database stay on",
			databaseEnabled:  []byte(`true`),
			databaseRateSync: []byte(`true`),
			wantEnabled:      true,
			wantRateSync:     true,
		},
		{
			name:                 "admin enabling both explicitly still turns probing on",
			databaseEnabled:      nil,
			databaseRateSync:     nil,
			explicitProbeEnabled: probeBoolPtr(true),
			explicitRateSync:     probeBoolPtr(true),
			wantEnabled:          true,
			wantRateSync:         true,
		},
		{
			name:                 "explicit probe disable clears sync",
			databaseEnabled:      []byte(`true`),
			databaseRateSync:     []byte(`true`),
			explicitProbeEnabled: probeBoolPtr(false),
			wantEnabled:          false,
			wantRateSync:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(31), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(true, false, true, tt.databaseEnabled, tt.databaseRateSync, nil, nil, nil, nil, nil, nil, false, ""))

			account := &service.Account{
				ID:          31,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "sk-test"},
			}
			got, err := lockAndMergeAccountProbeExtra(
				context.Background(), client, account, tt.explicitProbeEnabled, tt.explicitRateSync,
			)
			require.NoError(t, err)
			if tt.wantEnabled == nil {
				require.NotContains(t, got, service.UpstreamBillingProbeEnabledExtraKey)
			} else {
				require.Equal(t, tt.wantEnabled, got[service.UpstreamBillingProbeEnabledExtraKey])
			}
			if tt.wantRateSync == nil {
				require.NotContains(t, got, service.UpstreamBillingRateSyncEnabledExtraKey)
			} else {
				require.Equal(t, tt.wantRateSync, got[service.UpstreamBillingRateSyncEnabledExtraKey])
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestLockAndMergeAccountProbeExtraProtectsOllamaManagedFields(t *testing.T) {
	for _, identityUnchanged := range []bool{true, false} {
		t.Run(map[bool]string{true: "same identity keeps snapshot", false: "changed identity clears snapshot"}[identityUnchanged], func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(29), service.PlatformAnthropic, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "key", "base_url": "https://ollama.com"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(identityUnchanged, identityUnchanged, true, nil, nil, nil, []byte(`"local-ciphertext"`), []byte(`true`), []byte(`{"status":"ok"}`), nil, nil, false, ""))

			account := &service.Account{
				ID: 29, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "key", "base_url": "https://ollama.com"},
				Extra: map[string]any{
					service.OllamaCloudUsageSessionExtraKey:     "forged-ciphertext",
					service.OllamaCloudUsageAutoRefreshExtraKey: false,
					service.OllamaCloudUsageSnapshotExtraKey:    map[string]any{"status": "forged"},
				},
			}
			got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
			require.NoError(t, err)
			if identityUnchanged {
				require.Equal(t, "local-ciphertext", got[service.OllamaCloudUsageSessionExtraKey])
				require.Equal(t, true, got[service.OllamaCloudUsageAutoRefreshExtraKey])
				require.Equal(t, map[string]any{"status": "ok"}, got[service.OllamaCloudUsageSnapshotExtraKey])
			} else {
				require.NotContains(t, got, service.OllamaCloudUsageSessionExtraKey)
				require.NotContains(t, got, service.OllamaCloudUsageAutoRefreshExtraKey)
				require.NotContains(t, got, service.OllamaCloudUsageSnapshotExtraKey)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUpdateExtraExplicitProbeDisableRemovesSnapshot(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts SET extra = .* - 'upstream_billing_probe'`).
		WithArgs(`{"upstream_billing_probe_enabled":false}`, int64(27)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, int64(27), nil, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	repo := newAccountRepositoryWithSQL(client, db, nil)

	err = repo.UpdateExtra(context.Background(), 27, map[string]any{service.UpstreamBillingProbeEnabledExtraKey: false})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateExtraNilProbeRemovesKeyInsteadOfWritingJSONNull(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts SET extra = .* - 'upstream_billing_probe'`).
		WithArgs(`{"upstream_billing_probe":null}`, int64(27)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, int64(27), nil, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	repo := newAccountRepositoryWithSQL(client, db, nil)

	err = repo.UpdateExtra(context.Background(), 27, map[string]any{service.UpstreamBillingProbeExtraKey: nil})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkUpdateNilProbeRemovesKeyInsteadOfWritingJSONNull(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)

	_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
		Extra: map[string]any{service.UpstreamBillingProbeExtraKey: nil},
	})

	require.NoError(t, err)
	require.NotEmpty(t, exec.execQueries)
	require.Contains(t, normalizeSQLWhitespace(exec.execQueries[0]), "- 'upstream_billing_probe'")
}

func TestBulkUpdateDisablingProbeRemovesSnapshot(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)

	_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
		Extra: map[string]any{service.UpstreamBillingProbeEnabledExtraKey: false},
	})

	require.NoError(t, err)
	require.NotEmpty(t, exec.execQueries)
	require.Contains(t, normalizeSQLWhitespace(exec.execQueries[0]), "- 'upstream_billing_probe'")
	payload, ok := exec.execArgs[0][0].([]byte)
	require.True(t, ok)
	require.Equal(t, `{"upstream_billing_probe_enabled":false}`, string(payload))
}

func TestBulkUpdateProbeEligibilityMismatchRollsBack(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	enabled := true
	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts SET extra = .* WHERE id = ANY\(\$2\) AND deleted_at IS NULL AND type = \$3`).
		WithArgs(sqlmock.AnyArg(), `{27,28}`, service.AccountTypeAPIKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	rows, err := repo.BulkUpdate(context.Background(), []int64{27, 28}, service.AccountBulkUpdate{
		ProbeEnabled: &enabled,
	})

	require.ErrorIs(t, err, service.ErrUpstreamBillingProbeAccountInvalid)
	require.Zero(t, rows)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateCredentialsAtomicallyClearsProbeForOpenAIAPIKeyIdentityChange(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*credentials IS DISTINCT FROM \$1::jsonb.*- 'upstream_billing_probe'`).
		WithArgs(`{"api_key":"sk-new"}`, int64(27)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, int64(27), nil, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	repo := newAccountRepositoryWithSQL(client, db, nil)

	err = repo.UpdateCredentials(context.Background(), 27, map[string]any{"api_key": "sk-new"})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateWithAccountBillingSettingsRollsBackWhenOutboxFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
		WithArgs(int64(27), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "sk-test"}), nil).
		WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
			AddRow(true, false, true, []byte(`true`), []byte(`true`), []byte(`{"status":"ok"}`), nil, nil, nil, nil, nil, false, ""))
	mock.ExpectQuery(`(?s)UPDATE accounts SET .* WHERE id = \$\d+ AND deleted_at IS NULL RETURNING updated_at, schedulable`).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at", "schedulable"}).AddRow(time.Now(), true))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).WillReturnError(errors.New("outbox failed"))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	account := &service.Account{
		ID:          27,
		Name:        "test",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
		Extra: map[string]any{
			service.UpstreamBillingProbeExtraKey: map[string]any{"status": "stale"},
		},
		Concurrency: 1,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
	}

	probeDisabled := false
	err = repo.UpdateWithAccountBillingSettings(context.Background(), account, &probeDisabled, nil, nil)

	require.EqualError(t, err, "outbox failed")
	require.Equal(t, false, account.Extra[service.UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, account.Extra[service.UpstreamBillingRateSyncEnabledExtraKey])
	require.NotContains(t, account.Extra, service.UpstreamBillingProbeExtraKey)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateExtraRollsBackWhenOutboxFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts SET extra = .* - 'upstream_billing_probe'`).
		WithArgs(`{"upstream_billing_probe_enabled":false}`, int64(27)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).WillReturnError(errors.New("outbox failed"))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	err = repo.UpdateExtra(context.Background(), 27, map[string]any{service.UpstreamBillingProbeEnabledExtraKey: false})

	require.EqualError(t, err, "outbox failed")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateCredentialsRollsBackWhenOutboxFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*credentials IS DISTINCT FROM \$1::jsonb.*- 'upstream_billing_probe'`).
		WithArgs(`{"api_key":"sk-new"}`, int64(27)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).WillReturnError(errors.New("outbox failed"))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	err = repo.UpdateCredentials(context.Background(), 27, map[string]any{"api_key": "sk-new"})

	require.EqualError(t, err, "outbox failed")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkUpdateRollsBackWhenOutboxFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	name := "renamed"
	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts SET name = \$1.*WHERE id = ANY\(\$2\)`).
		WithArgs(name, `{27,28}`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).WillReturnError(errors.New("outbox failed"))
	mock.ExpectRollback()

	repo := newAccountRepositoryWithSQL(client, db, nil)
	rows, err := repo.BulkUpdate(context.Background(), []int64{27, 28}, service.AccountBulkUpdate{Name: &name})

	require.EqualError(t, err, "outbox failed")
	require.Zero(t, rows)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestLockAndMergeAccountProbeExtraAlertStateOriginReset(t *testing.T) {
	alertConfig := map[string]any{
		"enabled":          true,
		"threshold":        20.0,
		"cooldown_minutes": 60,
		"notify_email":     true,
		"notify_bark":      true,
	}
	tests := []struct {
		name              string
		accountType       string
		identityUnchanged bool
		currentExtraJSON  []byte
		inputExtra        map[string]any
		wantState         bool
		wantAlerting      bool
		wantLastNotified  string
		wantSnapshot      bool
	}{
		{
			name:              "changing custom_base_url origin clears alerting and snapshot while preserving cooldown last_notified_at",
			accountType:       service.AccountTypeAPIKey,
			identityUnchanged: true,
			currentExtraJSON:  []byte(`{"custom_base_url":"https://relay-a.example.com/v1","upstream_balance_alert_state":{"alerting":true,"last_notified_at":"2026-12-06T10:00:00Z"}}`),
			inputExtra: map[string]any{
				"custom_base_url":                    "https://relay-b.example.com/v1",
				service.UpstreamBalanceAlertExtraKey: alertConfig,
			},
			wantState:        true,
			wantAlerting:     false,
			wantLastNotified: "2026-12-06T10:00:00Z",
			wantSnapshot:     false,
		},
		{
			name:              "rotating api_key clears alerting and snapshot while preserving cooldown last_notified_at",
			accountType:       service.AccountTypeAPIKey,
			identityUnchanged: false,
			currentExtraJSON:  []byte(`{"upstream_balance_alert_state":{"alerting":true,"last_notified_at":"2026-12-06T10:00:00Z","last_balance":2.5}}`),
			inputExtra: map[string]any{
				service.UpstreamBalanceAlertExtraKey: alertConfig,
			},
			wantState:        true,
			wantAlerting:     false,
			wantLastNotified: "2026-12-06T10:00:00Z",
			wantSnapshot:     false,
		},
		{
			name:              "switching account type from apikey to non-probe oauth clears alert state completely",
			accountType:       service.AccountTypeOAuth,
			identityUnchanged: false,
			currentExtraJSON:  []byte(`{"upstream_balance_alert_state":{"alerting":true,"last_notified_at":"2026-12-06T10:00:00Z","last_balance":2.5}}`),
			inputExtra: map[string]any{
				service.UpstreamBalanceAlertExtraKey: alertConfig,
			},
			wantState:    false,
			wantSnapshot: false,
		},
		{
			name:              "enabling custom_base_url_enabled clears alert state when no last_notified_at exists",
			accountType:       service.AccountTypeAPIKey,
			identityUnchanged: true,
			currentExtraJSON:  []byte(`{"custom_base_url":"https://relay-a.example.com","custom_base_url_enabled":false,"upstream_balance_alert_state":{"alerting":true}}`),
			inputExtra: map[string]any{
				"custom_base_url":                    "https://relay-a.example.com",
				"custom_base_url_enabled":            true,
				service.UpstreamBalanceAlertExtraKey: alertConfig,
			},
			wantState:    false,
			wantSnapshot: false,
		},
		{
			name:              "same normalized custom_base_url origin preserves alert state on ordinary edit",
			accountType:       service.AccountTypeAPIKey,
			identityUnchanged: true,
			currentExtraJSON:  []byte(`{"custom_base_url":"https://relay-a.example.com/v1","upstream_balance_alert_state":{"alerting":true,"last_notified_at":"2026-12-06T10:00:00Z"}}`),
			inputExtra: map[string]any{
				"custom_base_url":                    "https://RELAY-A.EXAMPLE.COM:443/v2",
				service.UpstreamBalanceAlertExtraKey: alertConfig,
			},
			wantState:        true,
			wantAlerting:     true,
			wantLastNotified: "2026-12-06T10:00:00Z",
			wantSnapshot:     true,
		},
		{
			name:              "ordinary metadata edit without origin change preserves alert state",
			accountType:       service.AccountTypeAPIKey,
			identityUnchanged: true,
			currentExtraJSON:  []byte(`{"upstream_balance_alert_state":{"alerting":true,"last_notified_at":"2026-12-06T10:00:00Z"}}`),
			inputExtra: map[string]any{
				"notes_flag":                         true,
				service.UpstreamBalanceAlertExtraKey: alertConfig,
			},
			wantState:        true,
			wantAlerting:     true,
			wantLastNotified: "2026-12-06T10:00:00Z",
			wantSnapshot:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(45), service.PlatformAnthropic, tt.accountType, mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-must-not-leak"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(tt.identityUnchanged, false, true, []byte(`true`), nil, []byte(`{"status":"ok"}`), nil, nil, nil, tt.currentExtraJSON, nil, false, ""))

			account := &service.Account{
				ID:          45,
				Platform:    service.PlatformAnthropic,
				Type:        tt.accountType,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
				Extra:       tt.inputExtra,
			}
			got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
			require.NoError(t, err)
			if tt.wantState {
				require.Contains(t, got, service.UpstreamBalanceAlertStateExtraKey)
				state := service.UpstreamBalanceAlertStateFromExtra(got)
				require.NotNil(t, state)
				require.Equal(t, tt.wantAlerting, state.Alerting)
				require.Equal(t, tt.wantLastNotified, state.LastNotifiedAt)
			} else {
				require.NotContains(t, got, service.UpstreamBalanceAlertStateExtraKey)
			}
			if tt.wantSnapshot {
				require.Contains(t, got, service.UpstreamBillingProbeExtraKey)
			} else {
				require.NotContains(t, got, service.UpstreamBillingProbeExtraKey)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestBulkUpdateOpenAITierAddressChange(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		executor := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, executor, nil)
		updates := service.AccountBulkUpdate{Credentials: map[string]any{"base_url": "https://relay.example"}}
		if explicit {
			updates.Extra = map[string]any{service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true}
		}
		_, err := repo.BulkUpdate(context.Background(), []int64{17}, updates)
		require.NoError(t, err)
		require.NotEmpty(t, executor.execQueries)
		query := normalizeSQLWhitespace(executor.execQueries[0])
		if explicit {
			require.NotContains(t, query, "- '"+service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey+"'")
		} else {
			require.Contains(t, query, "platform = 'openai' AND (credentials ->> 'base_url') IS DISTINCT FROM ($1::jsonb ->> 'base_url')")
			require.Contains(t, query, "- '"+service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey+"'")
		}
	}
}

func TestLockAndMergeAccountProbeExtraRebaselineAndIntervalClamp(t *testing.T) {
	t.Run("credential rotation sets rebaseline when rate sync is enabled and strips forged client flag on unchanged edit", func(t *testing.T) {
		for _, unchanged := range []bool{true, false} {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(51), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-rotated"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(unchanged, false, true, []byte(`true`), []byte(`true`), []byte(`{"status":"ok"}`), nil, nil, nil, []byte(`{}`), nil, false, ""))

			account := &service.Account{
				ID:          51,
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-key-rotated"},
				Extra: map[string]any{
					// Client attempting to forge rebaseline on an ordinary edit must have it stripped.
					service.UpstreamBillingRateSyncRebaselineExtraKey: true,
				},
			}
			got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
			require.NoError(t, err)
			if unchanged {
				require.NotContains(t, got, service.UpstreamBillingRateSyncRebaselineExtraKey)
			} else {
				deadlineStr, ok := got[service.UpstreamBillingRateSyncRebaselineExtraKey].(string)
				require.True(t, ok, "rebaseline marker must be an RFC3339 deadline string")
				deadline, parseErr := time.Parse(time.RFC3339, deadlineStr)
				require.NoError(t, parseErr)
				require.WithinDuration(t, time.Now().UTC().Add(service.UpstreamBillingRateSyncRebaselineTTL), deadline, 30*time.Second)
				require.NotContains(t, got, service.UpstreamBillingProbeExtraKey)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		}
	})

	t.Run("manual rate edit and expired deadline both drop pending rebaseline", func(t *testing.T) {
		activeDeadline := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
		expiredDeadline := time.Now().UTC().Add(-1 * time.Minute).Format(time.RFC3339)
		for _, tc := range []struct {
			name           string
			currentExtra   string
			manualRateEdit bool
			wantPreserved  bool
		}{
			{
				name:           "unexpired preserved on ordinary edit",
				currentExtra:   `{"upstream_billing_rate_sync_rebaseline":"` + activeDeadline + `"}`,
				manualRateEdit: false,
				wantPreserved:  true,
			},
			{
				name:           "unexpired cleared on manual rate edit",
				currentExtra:   `{"upstream_billing_rate_sync_rebaseline":"` + activeDeadline + `"}`,
				manualRateEdit: true,
				wantPreserved:  false,
			},
			{
				name:           "expired dropped on ordinary edit",
				currentExtra:   `{"upstream_billing_rate_sync_rebaseline":"` + expiredDeadline + `"}`,
				manualRateEdit: false,
				wantPreserved:  false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
				t.Cleanup(func() { _ = client.Close() })

				mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
					WithArgs(int64(53), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-same"}), nil).
					WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
						AddRow(true, false, true, []byte(`true`), []byte(`true`), nil, nil, nil, nil, []byte(tc.currentExtra), nil, false, ""))

				account := &service.Account{
					ID:          53,
					Platform:    service.PlatformOpenAI,
					Type:        service.AccountTypeAPIKey,
					Credentials: map[string]any{"api_key": "test-key-same"},
				}
				got, _, err := lockAndMergeAccountProbeExtraWithOptions(context.Background(), client, account, nil, nil, tc.manualRateEdit)
				require.NoError(t, err)
				if tc.wantPreserved {
					require.Equal(t, activeDeadline, got[service.UpstreamBillingRateSyncRebaselineExtraKey])
				} else {
					require.NotContains(t, got, service.UpstreamBillingRateSyncRebaselineExtraKey)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	})

	t.Run("shortening per-account probe interval clamps future next_probe_at deadline", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })

		farFuture := time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339)
		snapJSON := []byte(`{"status":"ok","next_probe_at":"` + farFuture + `","balance":{"status":"ok","next_probe_at":"` + farFuture + `"}}`)

		mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
			WithArgs(int64(52), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-same"}), nil).
			WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
				AddRow(true, false, true, []byte(`true`), []byte(`false`), snapJSON, nil, nil, nil, []byte(`{}`), nil, false, ""))

		account := &service.Account{
			ID:          52,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-same"},
			Extra: map[string]any{
				service.UpstreamBillingProbeIntervalMinutesExtraKey:        10,
				service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey: 15,
			},
		}
		got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
		require.NoError(t, err)
		require.Equal(t, 10, got[service.UpstreamBillingProbeIntervalMinutesExtraKey])
		require.Equal(t, 15, got[service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey])
		snapObj, ok := got[service.UpstreamBillingProbeExtraKey].(*service.UpstreamBillingProbeSnapshot)
		require.True(t, ok)
		require.WithinDuration(t, time.Now().UTC().Add(10*time.Minute), snapObj.NextProbeAt, 15*time.Second)
		require.NotNil(t, snapObj.Balance)
		require.NotNil(t, snapObj.Balance.NextProbeAt)
		require.WithinDuration(t, time.Now().UTC().Add(15*time.Minute), *snapObj.Balance.NextProbeAt, 15*time.Second)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestLockAndMergeAccountProbeExtra_NarrowsIdentityCheckToProbeFieldsOnly(t *testing.T) {
	var capturedSQL string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
		capturedSQL = normalizeSQLWhitespace(actual)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectQuery("lock").
		WillReturnRows(sqlmock.NewRows([]string{
			"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged",
			"enabled", "rate_sync_enabled", "snapshot",
			"ollama_session", "ollama_auto", "ollama_snapshot",
			"current_extra", "custom_usage_secrets", "sealed", "credentials_cipher",
		}).AddRow(true, false, true, []byte(`true`), []byte(`true`), []byte(`{"status":"ok"}`), nil, nil, nil, []byte(`{}`), nil, false, ""))

	account := &service.Account{
		ID:       91,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":       "test-key-val",
			"base_url":      "https://relay.example.com/v1",
			"model_mapping": map[string]any{"gpt-4": "gpt-4o"},
			"pool_mode":     true,
		},
	}
	got, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, map[string]any{"status": "ok"}, got[service.UpstreamBillingProbeExtraKey])

	// Must compare ONLY probe-identity fields — NOT full `credentials = ...`!
	require.NotContains(t, capturedSQL, "THEN credentials =")
	require.NotContains(t, capturedSQL, "ELSE credentials =")
	require.Contains(t, capturedSQL, "platform = $2 AND type = $3")
	require.Contains(t, capturedSQL, "credentials -> '_id_api_key'")
	require.Contains(t, capturedSQL, "credentials -> 'api_key'")
	require.Contains(t, capturedSQL, "(credentials -> 'base_url') IS NOT DISTINCT FROM")
	require.Contains(t, capturedSQL, "(credentials -> 'api_base_urls') IS NOT DISTINCT FROM")
	require.Contains(t, capturedSQL, "(credentials -> 'header_override_enabled') IS NOT DISTINCT FROM")
	require.Contains(t, capturedSQL, "(credentials -> 'header_overrides') IS NOT DISTINCT FROM")
}

func TestBulkUpdatePlaintext_WritesConditionalRebaselineOnIdentityChange(t *testing.T) {
	t.Run("api_key or api_base_urls change stamps rebaseline when probe and rate sync are enabled", func(t *testing.T) {
		for _, creds := range []map[string]any{
			{"api_key": "test-rotated-key"},
			{"api_base_urls": map[string]any{"chat_completions": "https://cn.example.com/v1"}},
		} {
			exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
			repo := newAccountRepositoryWithSQL(nil, exec, nil)
			_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
				Credentials: creds,
			})
			require.NoError(t, err)
			require.NotEmpty(t, exec.execQueries)
			q := normalizeSQLWhitespace(exec.execQueries[0])
			require.Contains(t, q, "- 'upstream_billing_probe' - 'upstream_billing_user_id' - 'upstream_balance_alert_state' - 'upstream_balance_pause'")
			require.Contains(t, q, "'upstream_billing_probe_enabled', '') = 'true'")
			require.Contains(t, q, "'upstream_billing_rate_sync_enabled', '') = 'true'")
			require.Contains(t, q, "::jsonb")
			foundRebaselineArg := false
			for _, arg := range exec.execArgs[0] {
				if raw, ok := arg.([]byte); ok && regexp.MustCompile(`"upstream_billing_rate_sync_rebaseline":"20[0-9]{2}-`).Match(raw) {
					foundRebaselineArg = true
				}
			}
			require.True(t, foundRebaselineArg, "expected rebaseline deadline JSONB arg for creds=%v", creds)
		}
	})

	t.Run("manual rate multiplier or explicit probe disable suppresses rebaseline", func(t *testing.T) {
		rate := 1.5
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
			Credentials:    map[string]any{"api_key": "test-rotated-key"},
			RateMultiplier: &rate,
		})
		require.NoError(t, err)
		require.NotEmpty(t, exec.execQueries)
		for _, arg := range exec.execArgs[0] {
			if raw, ok := arg.([]byte); ok {
				require.NotContains(t, string(raw), service.UpstreamBillingRateSyncRebaselineExtraKey)
			}
		}
	})

	t.Run("explicit rebaseline clear suppresses rebaseline on plaintext bulk identity change", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
			Credentials: map[string]any{"api_key": "test-rotated-key"},
			Extra:       map[string]any{service.UpstreamBillingRateSyncRebaselineExtraKey: nil},
		})
		require.NoError(t, err)
		require.NotEmpty(t, exec.execQueries)
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "- 'upstream_billing_rate_sync_rebaseline'")
		for _, arg := range exec.execArgs[0] {
			if raw, ok := arg.([]byte); ok {
				require.NotContains(t, string(raw), `"upstream_billing_rate_sync_rebaseline":"20`)
			}
		}
	})

	t.Run("non-identity credential patch (pool_mode / model_mapping) does not wipe probe or stamp rebaseline", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{
			Credentials: map[string]any{"pool_mode": true, "model_mapping": map[string]any{"a": "b"}},
		})
		require.NoError(t, err)
		require.NotEmpty(t, exec.execQueries)
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.NotContains(t, q, "- 'upstream_billing_probe'")
		require.NotContains(t, q, service.UpstreamBillingRateSyncRebaselineExtraKey)
	})
}

func TestBulkMergeCredentialsAtRest_HonorsEffectiveRebaselineOptions(t *testing.T) {
	t.Run("enabling probe and rate sync in same bulk update stamps rebaseline even when stored extra had them off", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)

		var recordedExtra string
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT id, credentials,.*FROM accounts WHERE id = ANY\(\$1\)`).
			WithArgs(`{31}`).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "credentials", "credentials_cipher", "sealed",
				"platform", "type", "extra",
				"status", "temp_unschedulable_reason", "temp_unschedulable_until",
				"auto_pause_on_expired", "expires_at",
			}).AddRow(
				int64(31), []byte(`{"api_key":"old-key"}`), "", false,
				service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"upstream_billing_probe_enabled":false,"upstream_billing_rate_sync_enabled":false}`),
				service.StatusActive, "", nil, false, nil,
			))
		mock.ExpectExec(`(?s)UPDATE accounts SET credentials = \$1::jsonb,.*extra = CASE WHEN \$3::boolean THEN \$4::jsonb ELSE extra END`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), true, captureArgValue{dst: &recordedExtra}, false, int64(31)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		boolTrue := true
		affected, err := repo.bulkMergeCredentialsAtRest(
			context.Background(),
			[]int64{31},
			map[string]any{"api_key": "new-key"},
			false,
			false,
			true,
			bulkCredentialsRebaselineOptions{
				canRebaseline: true,
				probeEnabled:  &boolTrue,
				rateSyncOn:    &boolTrue,
			},
			nil,
		)
		require.NoError(t, err)
		require.Equal(t, int64(1), affected)
		require.Contains(t, recordedExtra, service.UpstreamBillingRateSyncRebaselineExtraKey)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("canRebaseline false clears existing rebaseline instead of stamping a new one", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)

		var recordedExtra string
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT id, credentials,.*FROM accounts WHERE id = ANY\(\$1\)`).
			WithArgs(`{32}`).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "credentials", "credentials_cipher", "sealed",
				"platform", "type", "extra",
				"status", "temp_unschedulable_reason", "temp_unschedulable_until",
				"auto_pause_on_expired", "expires_at",
			}).AddRow(
				int64(32), []byte(`{"api_key":"old-key"}`), "", false,
				service.PlatformOpenAI, service.AccountTypeAPIKey, []byte(`{"upstream_billing_probe_enabled":true,"upstream_billing_rate_sync_enabled":true,"upstream_billing_rate_sync_rebaseline":"2026-12-18T00:00:00Z"}`),
				service.StatusActive, "", nil, false, nil,
			))
		mock.ExpectExec(`(?s)UPDATE accounts SET credentials = \$1::jsonb,.*extra = CASE WHEN \$3::boolean THEN \$4::jsonb ELSE extra END`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), true, captureArgValue{dst: &recordedExtra}, false, int64(32)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		affected, err := repo.bulkMergeCredentialsAtRest(
			context.Background(),
			[]int64{32},
			map[string]any{"api_key": "new-key"},
			false,
			false,
			true,
			bulkCredentialsRebaselineOptions{canRebaseline: false},
			nil,
		)
		require.NoError(t, err)
		require.Equal(t, int64(1), affected)
		require.NotContains(t, recordedExtra, service.UpstreamBillingRateSyncRebaselineExtraKey)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

type captureArgValue struct {
	dst *string
}

func (c captureArgValue) Match(v driver.Value) bool {
	switch val := v.(type) {
	case []byte:
		*c.dst = string(val)
	case string:
		*c.dst = val
	}
	return true
}
