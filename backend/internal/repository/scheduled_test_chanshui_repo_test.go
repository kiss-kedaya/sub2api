package repository_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestScheduledChanshuiPlanConfigAndPrivateStateRoundTrip(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := repository.NewScheduledTestPlanRepository(db)
	now := time.Now().UTC()
	next := now.Add(5 * time.Minute)
	config := service.ChanshuiConfig{BaseURL: "https://audit.example", Protocol: "auto", Timeout: 360, Sections: []string{"tools", "cache"}}
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	columns := []string{"id", "account_id", "subsite_id", "group_id", "model_id", "prompt_text", "cron_expression", "enabled", "max_results", "auto_recover", "quality_check_enabled", "quality_provider", "quality_config", "quality_audit_state", "last_run_at", "next_run_at", "created_at", "updated_at"}
	rows := func(state string) *sqlmock.Rows {
		return sqlmock.NewRows(columns).AddRow(1, 2, nil, nil, "gpt-test", "", "*/5 * * * *", true, 20, false, true, "chanshui", string(raw), state, nil, next, now, now)
	}
	plan := &service.ScheduledTestPlan{AccountID: 2, ModelID: "gpt-test", CronExpression: "*/5 * * * *", Enabled: true, MaxResults: 20, QualityCheckEnabled: true, QualityProvider: "chanshui", QualityConfig: config, NextRunAt: &next}
	mock.ExpectQuery("INSERT INTO scheduled_test_plans").WithArgs(int64(2), (*int64)(nil), (*int64)(nil), "gpt-test", "", "*/5 * * * *", true, 20, false, true, "chanshui", string(raw), next).WillReturnRows(rows(`{}`))
	saved, err := repo.Create(context.Background(), plan)
	require.NoError(t, err)
	require.Equal(t, config, saved.QualityConfig)
	state := `{"id":"audit-fixture","status":"running","key_fingerprint":"private-hash","poll_url":"https://audit.example/api/v1/audits/audit-fixture"}`
	mock.ExpectQuery("SELECT.*FROM scheduled_test_plans WHERE id").WithArgs(int64(1)).WillReturnRows(rows(state))
	saved, err = repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "audit-fixture", saved.ActiveAudit.ID)
	exposed, err := json.Marshal(saved)
	require.NoError(t, err)
	require.NotContains(t, string(exposed), "private-hash")
	require.NotContains(t, string(exposed), "poll_url")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScheduledChanshuiGateAndRetryAfterAreSharedAndPersistent(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo, ok := repository.NewScheduledTestPlanRepository(db).(service.ScheduledChanshuiRepository)
	require.True(t, ok)
	for _, rows := range []int64{1, 0} {
		mock.ExpectExec("UPDATE scheduled_test_audit_gate SET next_allowed_at=NOW\\(\\)\\+INTERVAL '60 seconds' WHERE id=1 AND next_allowed_at<=NOW\\(\\)").WillReturnResult(sqlmock.NewResult(0, rows))
		reserved, err := repo.ReserveChanshuiCreate(context.Background())
		require.NoError(t, err)
		require.Equal(t, rows == 1, reserved)
	}
	mock.ExpectExec("UPDATE scheduled_test_audit_gate SET next_allowed_at=GREATEST").WithArgs(int64(137)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.DelayChanshuiCreate(context.Background(), 137*time.Second))
	mock.ExpectExec("UPDATE scheduled_test_plans SET quality_audit_state").WithArgs(int64(1), `{}`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.SetChanshuiAudit(context.Background(), 1, nil))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScheduledTestSubsiteScopeRepoQueriesAndGate(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := repository.NewScheduledTestPlanRepository(db)
	subRepo, ok := repo.(service.ScheduledTestPlanSubsiteRepository)
	require.True(t, ok)
	gateRepo, ok := repo.(service.ScheduledSubsiteAuditGateRepository)
	require.True(t, ok)

	now := time.Now().UTC()
	next := now.Add(30 * time.Minute)
	subID := int64(42)
	groupID := int64(77)
	columns := []string{"id", "account_id", "subsite_id", "group_id", "model_id", "prompt_text", "cron_expression", "enabled", "max_results", "auto_recover", "quality_check_enabled", "quality_provider", "quality_config", "quality_audit_state", "last_run_at", "next_run_at", "created_at", "updated_at"}
	mock.ExpectQuery(`ORDER BY \(subsite_id IS NOT NULL\) ASC, next_run_at ASC, id ASC\s+LIMIT 100`).
		WithArgs(now).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(10, 100, nil, nil, "gpt-main", "", "*/5 * * * *", true, 20, false, true, "chanshui", `{}`, `{}`, nil, next, now, now).
			AddRow(11, 200, subID, groupID, "gpt-sub", "Reply with OK.", "*/30 * * * *", true, 20, false, true, "chanshui", `{}`, `{}`, nil, next, now, now))

	due, err := repo.ListDue(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, due, 2)
	require.Nil(t, due[0].SubsiteID)
	require.Nil(t, due[0].GroupID)
	require.NotNil(t, due[1].SubsiteID)
	require.Equal(t, subID, *due[1].SubsiteID)
	require.NotNil(t, due[1].GroupID)
	require.Equal(t, groupID, *due[1].GroupID)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1`).
		WithArgs(subID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(4))
	cnt, err := subRepo.CountBySubsite(context.Background(), subID)
	require.NoError(t, err)
	require.Equal(t, 4, cnt)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1 AND enabled = true AND quality_check_enabled = true`).
		WithArgs(subID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	qCnt, err := subRepo.CountEnabledQualityBySubsite(context.Background(), subID)
	require.NoError(t, err)
	require.Equal(t, 2, qCnt)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE account_id = \$1 AND quality_check_enabled = true`).
		WithArgs(int64(200)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	aCnt, err := subRepo.CountQualityByAccount(context.Background(), 200)
	require.NoError(t, err)
	require.Equal(t, 1, aCnt)

	mock.ExpectExec(`UPDATE scheduled_test_plans SET enabled = false, updated_at = NOW\(\) WHERE id = \$1`).
		WithArgs(int64(11)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, subRepo.DisablePlan(context.Background(), 11))

	for _, rows := range []int64{1, 0} {
		mock.ExpectExec(`INSERT INTO subsite_scheduled_test_audit_gates \(subsite_id, next_allowed_at\)`).
			WithArgs(subID, int64(300)).WillReturnResult(sqlmock.NewResult(0, rows))
		claimed, err := gateRepo.ClaimSubsiteAuditGate(context.Background(), subID, 5*time.Minute)
		require.NoError(t, err)
		require.Equal(t, rows == 1, claimed)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScheduledTestSubsiteQuotaTx_AdvisoryLockAndUniqueViolation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := repository.NewScheduledTestPlanRepository(db)
	txRepo, ok := repo.(service.ScheduledTestPlanSubsiteTxRepository)
	require.True(t, ok)

	now := time.Now().UTC()
	next := now.Add(30 * time.Minute)
	subID := int64(42)
	groupID := int64(88)
	cfg := service.ChanshuiConfig{BaseURL: service.DefaultChanshuiBaseURL, Protocol: "auto", Timeout: 180, Sections: []string{"fingerprint"}}
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)
	columns := []string{"id", "account_id", "subsite_id", "group_id", "model_id", "prompt_text", "cron_expression", "enabled", "max_results", "auto_recover", "quality_check_enabled", "quality_provider", "quality_config", "quality_audit_state", "last_run_at", "next_run_at", "created_at", "updated_at"}
	limits := service.ScheduledTestSubsiteQuotaLimits{MaxPlans: 5, MaxEnabledQualityPlans: 3, MaxQualityPerAccount: 1}
	plan := &service.ScheduledTestPlan{
		AccountID:           200,
		SubsiteID:           &subID,
		GroupID:             &groupID,
		ModelID:             "gpt-5",
		PromptText:          service.SubsiteScheduledTestDefaultPrompt,
		CronExpression:      "*/30 * * * *",
		Enabled:             true,
		MaxResults:          20,
		QualityCheckEnabled: true,
		QualityProvider:     service.QualityProviderChanshui,
		QualityConfig:       cfg,
		NextRunAt:           &next,
	}

	// 1. CreateSubsitePlanWithQuota acquires per-subsite advisory xact lock, checks quotas, inserts, commits.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\(\$1, 0\)\)`).
		WithArgs("subsite_scheduled_test_plans:42").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1`).
		WithArgs(subID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE account_id = \$1 AND quality_check_enabled = true`).
		WithArgs(int64(200)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1 AND enabled = true AND quality_check_enabled = true`).
		WithArgs(subID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO scheduled_test_plans`).
		WithArgs(int64(200), &subID, &groupID, "gpt-5", service.SubsiteScheduledTestDefaultPrompt, "*/30 * * * *", true, 20, false, true, service.QualityProviderChanshui, string(rawCfg), next).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(55, 200, subID, groupID, "gpt-5", service.SubsiteScheduledTestDefaultPrompt, "*/30 * * * *", true, 20, false, true, service.QualityProviderChanshui, string(rawCfg), `{}`, nil, next, now, now))
	mock.ExpectCommit()

	saved, err := txRepo.CreateSubsitePlanWithQuota(context.Background(), subID, plan, limits)
	require.NoError(t, err)
	require.Equal(t, int64(55), saved.ID)
	require.NotNil(t, saved.GroupID)
	require.Equal(t, groupID, *saved.GroupID)

	// 2. Partial unique index violation maps cleanly to ErrSubsiteAccountQualityPlanLimit.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\(\$1, 0\)\)`).
		WithArgs("subsite_scheduled_test_plans:42").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1`).
		WithArgs(subID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE account_id = \$1 AND quality_check_enabled = true`).
		WithArgs(int64(200)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1 AND enabled = true AND quality_check_enabled = true`).
		WithArgs(subID).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO scheduled_test_plans`).
		WillReturnError(&pq.Error{Code: "23505", Constraint: "uq_stp_subsite_account_quality"})
	mock.ExpectRollback()

	_, err = txRepo.CreateSubsitePlanWithQuota(context.Background(), subID, plan, limits)
	require.ErrorIs(t, err, service.ErrSubsiteAccountQualityPlanLimit)

	// 3. UpdateSubsitePlanWithQuota acquires advisory lock + FOR UPDATE, checks delta quota, updates, commits.
	upd := *saved
	upd.Enabled = true
	upd.QualityCheckEnabled = true
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\(\$1, 0\)\)`).
		WithArgs("subsite_scheduled_test_plans:42").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT account_id, enabled, quality_check_enabled\s+FROM scheduled_test_plans\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
		WithArgs(int64(55), subID).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "enabled", "quality_check_enabled"}).AddRow(200, false, false))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE account_id = \$1 AND quality_check_enabled = true AND id <> \$2`).
		WithArgs(int64(200), int64(55)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM scheduled_test_plans WHERE subsite_id = \$1 AND enabled = true AND quality_check_enabled = true AND id <> \$2`).
		WithArgs(subID, int64(55)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectRollback()

	_, err = txRepo.UpdateSubsitePlanWithQuota(context.Background(), subID, &upd, limits)
	require.ErrorIs(t, err, service.ErrSubsiteQualityPlanQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScheduledTestPlanUpdateClearsAuditStateForProbeOrDisabledQuality(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := repository.NewScheduledTestPlanRepository(db)
	now := time.Now().UTC()
	next := now.Add(5 * time.Minute)
	config := service.ChanshuiConfig{Protocol: "auto", Timeout: 30, Probes: []service.TextProbe{{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: 16, Weight: 1}}}
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	columns := []string{"id", "account_id", "subsite_id", "group_id", "model_id", "prompt_text", "cron_expression", "enabled", "max_results", "auto_recover", "quality_check_enabled", "quality_provider", "quality_config", "quality_audit_state", "last_run_at", "next_run_at", "created_at", "updated_at"}
	plan := &service.ScheduledTestPlan{ID: 1, AccountID: 2, ModelID: "gpt-test", CronExpression: "*/5 * * * *", Enabled: true, MaxResults: 20, QualityCheckEnabled: true, QualityProvider: "probe", QualityConfig: config, NextRunAt: &next}
	mock.ExpectQuery(`UPDATE scheduled_test_plans\s+SET .*quality_provider = \$10::text.*quality_audit_state = CASE WHEN \$9::boolean AND \$10::text = 'chanshui' THEN quality_audit_state ELSE '\{\}'::jsonb END`).
		WithArgs(int64(1), (*int64)(nil), "gpt-test", "", "*/5 * * * *", true, 20, false, true, "probe", string(raw), next).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(1, 2, nil, nil, "gpt-test", "", "*/5 * * * *", true, 20, false, true, "probe", string(raw), `{}`, nil, next, now, now))
	saved, err := repo.Update(context.Background(), plan)
	require.NoError(t, err)
	require.Nil(t, saved.ActiveAudit)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestScheduledTestPlanUpdateSubsiteCastsQualityProviderParamAsText(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := repository.NewScheduledTestPlanRepository(db)
	txRepo, ok := repo.(service.ScheduledTestPlanSubsiteTxRepository)
	require.True(t, ok)

	now := time.Now().UTC()
	next := now.Add(5 * time.Minute)
	subID := int64(42)
	config := service.ChanshuiConfig{Protocol: "auto", Timeout: 30}
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	columns := []string{"id", "account_id", "subsite_id", "group_id", "model_id", "prompt_text", "cron_expression", "enabled", "max_results", "auto_recover", "quality_check_enabled", "quality_provider", "quality_config", "quality_audit_state", "last_run_at", "next_run_at", "created_at", "updated_at"}
	upd := &service.ScheduledTestPlan{
		ID:                  55,
		AccountID:           200,
		SubsiteID:           &subID,
		ModelID:             "gpt-test",
		CronExpression:      "*/5 * * * *",
		Enabled:             false,
		MaxResults:          20,
		QualityCheckEnabled: true,
		QualityProvider:     "chanshui",
		QualityConfig:       config,
		NextRunAt:           &next,
	}
	limits := service.ScheduledTestSubsiteQuotaLimits{MaxPlans: 10, MaxEnabledQualityPlans: 5, MaxQualityPerAccount: 1}

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\(\$1, 0\)\)`).
		WithArgs("subsite_scheduled_test_plans:42").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT account_id, enabled, quality_check_enabled\s+FROM scheduled_test_plans\s+WHERE id = \$1 AND subsite_id = \$2\s+FOR UPDATE`).
		WithArgs(int64(55), subID).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "enabled", "quality_check_enabled"}).AddRow(int64(200), true, true))
	mock.ExpectQuery(`UPDATE scheduled_test_plans\s+SET .*quality_provider = \$11::text.*quality_audit_state = CASE WHEN \$10::boolean AND \$11::text = 'chanshui' THEN quality_audit_state ELSE '\{\}'::jsonb END`).
		WithArgs(int64(55), subID, (*int64)(nil), "gpt-test", "", "*/5 * * * *", false, 20, false, true, "chanshui", string(raw), next).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(55, 200, subID, nil, "gpt-test", "", "*/5 * * * *", false, 20, false, true, "chanshui", string(raw), `{}`, nil, next, now, now))
	mock.ExpectCommit()

	saved, err := txRepo.UpdateSubsitePlanWithQuota(context.Background(), subID, upd, limits)
	require.NoError(t, err)
	require.False(t, saved.Enabled)
	require.NoError(t, mock.ExpectationsWereMet())
}
