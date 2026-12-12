package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestApplyUpstreamBalancePauseShapesAtomicSQL(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	expectedStamp := time.Date(2026, 12, 11, 8, 30, 0, 0, time.UTC)
	account := &service.Account{
		ID:       42,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-balance-pause-key",
			"base_url": "https://api.example.com",
		},
	}
	changed, err := repo.ApplyUpstreamBalancePause(context.Background(), account, map[string]any{
		"reason":                service.UpstreamBalancePauseReasonLowBalance,
		"balance":               0.5,
		"threshold":             1.0,
		"consecutive_low_count": 2,
	}, expectedStamp)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, exec.execQueries, 1)

	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WITH prior_stamp AS MATERIALIZED")
	require.Contains(t, q, "SET schedulable = FALSE")
	require.NotContains(t, q, "status = 'disabled'", "low-balance auto-pause must never disable account status")
	require.Contains(t, q, "AND status = 'active'")
	require.Contains(t, q, "'{upstream_balance_pause}', $2::jsonb, true")
	require.Contains(t, q, "extra #>> '{upstream_balance_alert,auto_pause_enabled}' = 'true'")
	require.Contains(t, q, "AND (NOT $4::boolean OR accounts.updated_at = $5)")
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
	require.Contains(t, q, "UPDATE local_reasoning_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE local_quality_group_owners o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "UPDATE oauth_admission_leases o SET account_updated_at = c.updated_at")
	require.Contains(t, q, "INSERT INTO scheduler_outbox")
	require.Equal(t, true, exec.execArgs[0][3])
	require.Equal(t, expectedStamp, exec.execArgs[0][4])
}

func TestClearUpstreamBalancePauseRespectsOtherGuards(t *testing.T) {
	exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	repo := newAccountRepositoryWithSQL(nil, exec, nil)
	expectedStamp := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	changed, err := repo.ClearUpstreamBalancePause(context.Background(), 42, true, expectedStamp)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, exec.execQueries, 1)

	q := normalizeSQLWhitespace(exec.execQueries[0])
	require.Contains(t, q, "WITH prior_stamp AS MATERIALIZED")
	require.Contains(t, q, "- 'upstream_balance_pause'")
	require.Contains(t, q, "AND (NOT $4::boolean OR accounts.updated_at = $5)")
	require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
	require.Contains(t, q, "AND NOT "+accounttimer.RateGuardPauseSQL)
	require.Contains(t, q, "chanshui_quality_pauses")
	require.Contains(t, q, "local_reasoning_quality_pauses")
	require.Contains(t, q, "oauth_admission_pause")
	require.Contains(t, q, "AND "+accounttimer.BalancePauseSQL)
}

func TestAutomaticReenablePathsRespectBalancePause(t *testing.T) {
	t.Run("ClearError keeps balance pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		require.NoError(t, repo.ClearError(context.Background(), 2))
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "WHEN "+accounttimer.BalancePauseSQL+" THEN FALSE")
	})

	t.Run("BulkUpdate automatic schedulable=true keeps balance pause off", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		require.NoError(t, repo.SetSchedulable(context.Background(), 2, true))
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "OR "+accounttimer.BalancePauseSQL)
	})

	t.Run("BulkUpdate credential rotation strips balance pause and guards schedulable resume", func(t *testing.T) {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(1)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.BulkUpdate(context.Background(), []int64{2}, service.AccountBulkUpdate{
			Credentials: map[string]any{"api_key": "test-rotated-key"},
		})
		require.NoError(t, err)
		q := normalizeSQLWhitespace(exec.execQueries[0])
		require.Contains(t, q, "- 'upstream_balance_pause'")
		require.Contains(t, q, "AND "+accounttimer.BalancePauseSQL)
		require.Contains(t, q, "AND NOT "+accounttimer.ManualOffSQL)
		require.Contains(t, q, "AND NOT "+accounttimer.RateGuardPauseSQL)
	})
}

func TestLockAndMergeAccountProbeExtra_BalancePauseCredentialRotationAndResumeGuards(t *testing.T) {
	pauseExtraJSON := []byte(`{"custom_base_url":"https://relay-a.example.com/v1","upstream_balance_pause":{"reason":"low_balance","balance":0.1,"threshold":1},"upstream_balance_alert_state":{"alerting":true,"consecutive_low_count":2,"auto_paused_at":"2026-12-11T00:00:00Z","last_notified_at":"2026-12-11T00:00:00Z"}}`)
	alertCfg := map[string]any{
		"enabled":                  true,
		"threshold":                1.0,
		"auto_pause_enabled":       true,
		"auto_pause_threshold":     1.0,
		"auto_pause_confirm_count": 2,
		"auto_resume_enabled":      false,
	}

	cases := []struct {
		name              string
		identityUnchanged bool
		customBaseURL     string
		wantCleared       bool
	}{
		{
			name:              "unchanged_identity_and_origin_preserves_balance_pause",
			identityUnchanged: true,
			customBaseURL:     "https://relay-a.example.com/v1",
			wantCleared:       false,
		},
		{
			name:              "credential_rotation_clears_stale_balance_pause",
			identityUnchanged: false,
			customBaseURL:     "https://relay-a.example.com/v1",
			wantCleared:       true,
		},
		{
			name:              "origin_change_clears_stale_balance_pause",
			identityUnchanged: true,
			customBaseURL:     "https://relay-b.example.com/v1",
			wantCleared:       true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })

			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
				WithArgs(int64(45), service.PlatformAnthropic, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "test-key-must-not-leak"}), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
					AddRow(tc.identityUnchanged, false, true, []byte(`true`), nil, []byte(`{"status":"ok"}`), nil, nil, nil, pauseExtraJSON, nil, false, ""))

			account := &service.Account{
				ID:          45,
				Platform:    service.PlatformAnthropic,
				Type:        service.AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
				Extra: map[string]any{
					"custom_base_url":                    tc.customBaseURL,
					service.UpstreamBalanceAlertExtraKey: alertCfg,
				},
			}
			got, cleared, err := lockAndMergeAccountProbeExtraDetailed(context.Background(), client, account, nil, nil)
			require.NoError(t, err)
			require.Equal(t, tc.wantCleared, cleared)
			if tc.wantCleared {
				require.NotContains(t, got, accounttimer.BalancePauseExtraKey)
			} else {
				require.Contains(t, got, accounttimer.BalancePauseExtraKey)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("resume_helper_respects_all_other_pause_guards", func(t *testing.T) {
		now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
		base := &service.Account{ID: 1, Status: service.StatusActive}
		require.True(t, accountCanResumeAfterBalancePauseClear(base, map[string]any{}, now))
		require.False(t, accountCanResumeAfterBalancePauseClear(base, map[string]any{accounttimer.ManualOffExtraKey: map[string]any{"source": "manual"}}, now))
		require.False(t, accountCanResumeAfterBalancePauseClear(base, map[string]any{accounttimer.RateGuardPauseExtraKey: map[string]any{"reason": "custom"}}, now))
		require.False(t, accountCanResumeAfterBalancePauseClear(base, map[string]any{"chanshui_quality_pauses": map[string]any{"1": "tok"}}, now))
		require.False(t, accountCanResumeAfterBalancePauseClear(base, map[string]any{service.OAuthAdmissionPauseKey: map[string]any{"token": "abc"}}, now))

		expired := now.Add(-time.Minute)
		expAcc := &service.Account{ID: 2, Status: service.StatusActive, AutoPauseOnExpired: true, ExpiresAt: &expired}
		require.False(t, accountCanResumeAfterBalancePauseClear(expAcc, map[string]any{}, now))
	})

	t.Run("updateLockedAccount_with_PreserveSchedulable_sets_schedulable_true_when_rotation_clears_balance_pause", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, nil, nil)

		creds := map[string]any{"api_key": "test-rotated-key-new"}
		mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT")+`.*`+regexp.QuoteMeta("FOR NO KEY UPDATE")).
			WithArgs(int64(45), service.PlatformAnthropic, service.AccountTypeAPIKey, mustCredentialsCASParam(t, creds), nil).
			WillReturnRows(sqlmock.NewRows([]string{"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged", "enabled", "rate_sync_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "current_extra", "custom_usage_secrets", "sealed", "credentials_cipher"}).
				AddRow(false, false, true, []byte(`true`), nil, []byte(`{"status":"ok"}`), nil, nil, nil, pauseExtraJSON, nil, false, ""))

		// Verify ent UPDATE explicitly includes "schedulable" = true even under WithPreservedSchedulable(ctx).
		mock.ExpectBegin()
		mock.ExpectExec(`(?s)UPDATE "accounts" SET .*"schedulable" = \$\d+.*WHERE "id" = \$\d+`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" WHERE "id" = \$1`).
			WithArgs(int64(45)).
			WillReturnError(sqlmock.ErrCancelled)
		mock.ExpectRollback()

		account := &service.Account{
			ID:          45,
			Name:        "rotated-account",
			Platform:    service.PlatformAnthropic,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: false,
			Credentials: creds,
			Extra: map[string]any{
				"custom_base_url":                    "https://relay-a.example.com/v1",
				service.UpstreamBalanceAlertExtraKey: alertCfg,
			},
		}
		ctx := accounttimer.WithPreservedSchedulable(context.Background())
		_, err = repo.updateLockedAccount(ctx, client, account, nil, nil, nil)
		require.ErrorIs(t, err, sqlmock.ErrCancelled)
		require.NotContains(t, account.Extra, accounttimer.BalancePauseExtraKey)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestBulkUpdateAtRest_ClearsBalancePauseAndResumesSchedulable(t *testing.T) {
	configureRepositoryAtRest(t)

	oldCreds := map[string]any{
		"api_key":  "test-old-balance-key",
		"base_url": "https://relay-a.example.com/v1",
	}
	_, sealedJSON, cipherVal, err := credentialsStorageParams(oldCreds)
	require.NoError(t, err)
	cipherStr, ok := cipherVal.(string)
	require.True(t, ok)
	require.True(t, atrest.IsEncrypted(cipherStr))

	selectCols := []string{
		"id", "credentials", "credentials_cipher", "sealed",
		"platform", "type", "extra",
		"status", "temp_unschedulable_reason", "temp_unschedulable_until",
		"auto_pause_on_expired", "expires_at",
	}

	t.Run("resumes_schedulable_when_balance_pause_was_only_guard", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, nil, nil)

		extraJSON, err := json.Marshal(map[string]any{
			accounttimer.BalancePauseExtraKey: map[string]any{"reason": "low_balance"},
			service.UpstreamBalanceAlertStateExtraKey: map[string]any{
				"alerting":              true,
				"consecutive_low_count": 2,
				"last_notified_at":      "2026-12-11T00:00:00Z",
			},
			service.UpstreamBillingProbeExtraKey: map[string]any{"status": "ok"},
			"keep_key":                           "keep_val",
		})
		require.NoError(t, err)

		var capturedExtra []byte
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT id, credentials, COALESCE\(credentials_cipher, ''\), \(credentials \? '_sealed'\).*FROM accounts WHERE id = ANY\(\$1\).*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows(selectCols).
				AddRow(int64(77), []byte(sealedJSON), cipherStr, true, service.PlatformOpenAI, service.AccountTypeAPIKey, extraJSON, service.StatusActive, "", nil, false, nil))
		mock.ExpectExec(`(?s)UPDATE accounts\s+SET credentials = \$1::jsonb,\s+credentials_cipher = COALESCE\(\$2, credentials_cipher\),\s+extra = CASE WHEN \$3::boolean THEN \$4::jsonb ELSE extra END,\s+schedulable = CASE WHEN \$5::boolean THEN TRUE ELSE schedulable END,\s+updated_at = NOW\(\)\s+WHERE id = \$6 AND deleted_at IS NULL`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), true, captureBytesArg{dst: &capturedExtra}, true, int64(77)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		affected, err := repo.BulkUpdate(context.Background(), []int64{77}, service.AccountBulkUpdate{
			Credentials: map[string]any{"api_key": "test-new-balance-key"},
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), affected)
		require.NoError(t, mock.ExpectationsWereMet())

		var extra map[string]any
		require.NoError(t, json.Unmarshal(capturedExtra, &extra))
		require.NotContains(t, extra, accounttimer.BalancePauseExtraKey)
		require.NotContains(t, extra, service.UpstreamBillingProbeExtraKey)
		alertState, ok := extra[service.UpstreamBalanceAlertStateExtraKey].(map[string]any)
		require.True(t, ok, "cooldown-only alert state must preserve last_notified_at")
		require.Equal(t, "2026-12-11T00:00:00Z", alertState["last_notified_at"])
		require.Equal(t, false, alertState["alerting"])
		require.NotContains(t, alertState, "consecutive_low_count")
		require.Equal(t, "keep_val", extra["keep_key"])
	})

	t.Run("does_not_resume_schedulable_when_bulk_update_sets_non_active_status", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, nil, nil)

		extraJSON, err := json.Marshal(map[string]any{
			accounttimer.BalancePauseExtraKey:         map[string]any{"reason": "low_balance"},
			service.UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": true},
		})
		require.NoError(t, err)

		// Stage 1: at-rest credential merge must NOT resume schedulable when updates.Status is non-active.
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT id, credentials, COALESCE\(credentials_cipher, ''\), \(credentials \? '_sealed'\).*FROM accounts WHERE id = ANY\(\$1\).*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows(selectCols).
				AddRow(int64(79), []byte(sealedJSON), cipherStr, true, service.PlatformOpenAI, service.AccountTypeAPIKey, extraJSON, service.StatusActive, "", nil, false, nil))
		mock.ExpectExec(`(?s)UPDATE accounts\s+SET credentials = \$1::jsonb,.*schedulable = CASE WHEN \$5::boolean THEN TRUE ELSE schedulable END`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), true, sqlmock.AnyArg(), false, int64(79)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		// Stage 2: remaining BulkUpdate applies status = 'disabled'.
		mock.ExpectBegin()
		mock.ExpectExec(`(?s)UPDATE accounts SET status = \$1, updated_at = NOW\(\) WHERE id = ANY\(\$2\) AND deleted_at IS NULL`).
			WithArgs(service.StatusDisabled, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		disabled := service.StatusDisabled
		affected, err := repo.BulkUpdate(context.Background(), []int64{79}, service.AccountBulkUpdate{
			Credentials: map[string]any{"api_key": "test-new-balance-key"},
			Status:      &disabled,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), affected)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("strips_balance_pause_but_keeps_paused_when_manual_off_present", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, nil, nil)

		extraJSON, err := json.Marshal(map[string]any{
			accounttimer.BalancePauseExtraKey:         map[string]any{"reason": "low_balance"},
			service.UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": true},
			accounttimer.ManualOffExtraKey:            map[string]any{"source": "manual"},
		})
		require.NoError(t, err)

		var capturedExtra []byte
		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT id, credentials, COALESCE\(credentials_cipher, ''\), \(credentials \? '_sealed'\).*FROM accounts WHERE id = ANY\(\$1\).*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows(selectCols).
				AddRow(int64(78), []byte(sealedJSON), cipherStr, true, service.PlatformOpenAI, service.AccountTypeAPIKey, extraJSON, service.StatusActive, "", nil, false, nil))
		mock.ExpectExec(`(?s)UPDATE accounts\s+SET credentials = \$1::jsonb,.*schedulable = CASE WHEN \$5::boolean THEN TRUE ELSE schedulable END`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), true, captureBytesArg{dst: &capturedExtra}, false, int64(78)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO scheduler_outbox`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		affected, err := repo.BulkUpdate(context.Background(), []int64{78}, service.AccountBulkUpdate{
			Credentials: map[string]any{"api_key": "test-new-balance-key"},
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), affected)
		require.NoError(t, mock.ExpectationsWereMet())

		var extra map[string]any
		require.NoError(t, json.Unmarshal(capturedExtra, &extra))
		require.NotContains(t, extra, accounttimer.BalancePauseExtraKey)
		require.NotContains(t, extra, service.UpstreamBalanceAlertStateExtraKey)
		require.Contains(t, extra, accounttimer.ManualOffExtraKey)
	})
}

type captureBytesArg struct {
	dst *[]byte
}

func (c captureBytesArg) Match(v driver.Value) bool {
	if b, ok := v.([]byte); ok {
		*c.dst = append([]byte(nil), b...)
		return true
	}
	if s, ok := v.(string); ok {
		*c.dst = []byte(s)
		return true
	}
	return false
}
