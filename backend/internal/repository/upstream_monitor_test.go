package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Check the SQL sent by every CTE consumer, not just an isolated SQL fragment.
func TestUpstreamMonitorQueriesHaveDefinedUniqueColumns(t *testing.T) {
	var queries []string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
		queries = append(queries, actual)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := NewUpstreamMonitorRepository(db)
	now := time.Now().UTC().Truncate(time.Second)
	accountRow := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{
			"id", "name", "notes", "platform", "type", "status", "upstream_kind",
			"balance_text", "wallet_balance_text", "wallet_status", "unit_assumed_text", "unit", "unlimited_text", "balance_status", "balance_received_at", "balance_fresh_until", "balance_error",
			"rate_text", "rate_status", "rate_received_at", "rate_error", "rate_synced_text", "rate_sync_text",
			"last_sample_at", "threshold", "enabled", "balance_json",
		}).AddRow(7, "monitor", "notes", "openai", "apikey", "active", "newapi",
			"7.25", "19.6", "available", "true", "USD", "false", "failed", now.Format(time.RFC3339), now.Format(time.RFC3339), "unavailable",
			"0.75", "ok", now.Format(time.RFC3339), "", "0.7", "true", now, 10.0, true, `{"status":"failed","data":{"plan_name":"my-key"}}`)
	}
	mock.ExpectQuery("overview").WillReturnRows(sqlmock.NewRows([]string{"total", "balance", "healthy", "pending", "failed", "unsupported", "stale", "unknown", "rate"}).AddRow(1, 0, 0, 0, 1, 0, 0, 0, 1))
	mock.ExpectQuery("currencies").WillReturnRows(sqlmock.NewRows([]string{"unit", "total", "accounts", "unique_wallets", "unique_sites", "dedup_mode"}))
	mock.ExpectQuery("attention").WillReturnRows(accountRow())
	mock.ExpectQuery("rate count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("last sample").WillReturnRows(sqlmock.NewRows([]string{"sampled_at"}).AddRow(now))
	mock.ExpectQuery("list count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("list").WillReturnRows(accountRow())
	mock.ExpectQuery("export").WillReturnRows(accountRow())

	overview, err := repo.Overview(context.Background(), now)
	require.NoError(t, err)
	items, total, err := repo.ListAccounts(context.Background(), service.UpstreamMonitorFilter{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	exported, err := repo.ListAccountsForExport(context.Background(), service.UpstreamMonitorFilter{}, 10)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, queries, 8)
	require.Len(t, overview.Attention, 1)
	require.Equal(t, items, overview.Attention)
	require.Equal(t, items, exported)
	require.Equal(t, "notes", items[0].Notes)
	require.Equal(t, "newapi", items[0].UpstreamKind)
	require.Equal(t, 7.25, *items[0].Balance)
	require.NotNil(t, items[0].WalletBalance)
	require.Equal(t, 19.6, *items[0].WalletBalance)
	require.Equal(t, "available", items[0].WalletStatus)
	require.True(t, items[0].UnitAssumed)
	require.NotNil(t, items[0].Usage)
	require.Equal(t, "my-key", items[0].Usage.PlanName)
	require.Equal(t, 0.75, *items[0].Rate)
	require.Equal(t, 0.7, *items[0].RateSynced)
	require.True(t, items[0].RateSyncEnabled)
	require.Equal(t, now, *items[0].LastSampledAt)
	require.Equal(t, 10.0, *items[0].AlertThreshold)
	require.True(t, items[0].AlertEnabled)

	// Verify overview & currencies queries isolate main-site accounts (subsite_id IS NULL),
	// exclude disabled accounts, normalize currency (UPPER, RMB->CNY, empty->USD),
	// exclude negative sentinels and non-wallet unlimited rows, parse arbitrary timezone offsets,
	// and deduplicate shared wallets via site+uid -> wallet_group_key -> acct:<id>.
	require.Contains(t, queries[0], "subsite_id IS NULL")
	require.Contains(t, queries[0], "status <> 'disabled'")
	require.Contains(t, queries[0], "NOT IN ('', 'failed', 'unsupported', 'pending')")
	require.Contains(t, queries[0], "NOT IN ('ok', 'pending', 'failed', 'unsupported', 'stale')")
	require.Contains(t, queries[1], "subsite_id IS NULL")
	require.Contains(t, queries[1], "status <> 'disabled'")
	require.Contains(t, queries[1], "SUM(CASE WHEN wallet_rn = 1 THEN effective_balance_num ELSE 0 END)::float8")
	require.Contains(t, queries[1], "COUNT(*) FILTER (WHERE wallet_rn = 1)")
	require.Contains(t, queries[1], "dedup_mode")
	require.Contains(t, queries[1], "ROW_NUMBER() OVER")
	require.Contains(t, queries[1], "= 'RMB' THEN 'CNY'")
	require.Contains(t, queries[1], "IS NULL THEN 'USD'")
	require.Contains(t, queries[1], "v.effective_balance_num >= 0")
	require.Contains(t, queries[1], "v.upstream_user_id <> '' AND v.upstream_site <> ''")
	require.Contains(t, queries[1], "v.wallet_group_key LIKE 'u1:%'")
	require.Contains(t, queries[1], "v.wallet_route_identity <> ''")
	require.NotContains(t, queries[1], "WHEN v.wallet_group_key <> '' THEN")
	require.Contains(t, queries[1], "000[1-9]|00[1-9][0-9]")
	require.Contains(t, queries[1], "^[1-9][0-9]{0,17}$")
	require.Contains(t, queries[1], "'/(v1|v1beta)$'")
	require.Contains(t, queries[1], "ORDER BY received_ts DESC NULLS LAST, id ASC")
	require.Contains(t, queries[1], "make_timestamp(")
	require.Contains(t, queries[1], "rpad(regexp_replace(substring(v.balance_received_at FROM 20)")
	require.NotContains(t, queries[1], "balance_received_at::timestamptz")
	require.Equal(t, 1, strings.Count(queries[1], "credentials ->> 'base_url'"), "raw_site_url must be hoisted into a prior CTE instead of expanded per branch")
	require.Contains(t, queries[1], "NOT IN ('', 'failed', 'unsupported', 'pending')")
	require.Contains(t, queries[1], "COALESCE(")
	require.Contains(t, queries[2], "NOT IN ('pending', 'unsupported')")
	require.Contains(t, queries[2], "LIMIT 50")
	require.Contains(t, queries[5], "a.subsite_id IS NULL")
	require.Contains(t, queries[5], "a.status <> 'disabled'")
	require.Contains(t, queries[6], "a.subsite_id IS NULL")
	require.Contains(t, queries[7], "a.subsite_id IS NULL")

	shaped := regexp.MustCompile(`(?s)shaped AS \(\s*SELECT (.*?)\s+FROM (src|accounts)\b`)
	alias := regexp.MustCompile(`\bAS ([a-z_]+)$`)
	bare := regexp.MustCompile(`^[a-z_]+$`)
	listExpected := strings.Fields(`id name notes platform type status rate_sync_text upstream_kind balance_text wallet_balance_text wallet_status unit_assumed_text unit unlimited_text balance_status balance_received_at balance_fresh_until balance_error rate_text rate_status rate_received_at rate_error rate_synced_text balance_json`)
	overviewExpected := append(append([]string(nil), listExpected...), "wallet_group_key", "wallet_route_identity", "upstream_user_id", "upstream_site")
	checked := 0
	for _, query := range queries {
		if !strings.HasPrefix(strings.TrimSpace(query), "WITH") {
			continue
		}
		checked++
		isOverview := strings.Contains(query, "upstream_user_id")
		match := shaped.FindStringSubmatch(query)
		require.Len(t, match, 3, "full query must include shaped CTE: %s", query)
		seen := map[string]bool{}
		// These projections have no commas in identifiers or aliases. Function
		// argument fragments cannot match either a bare identifier or an alias.
		for _, part := range strings.Split(match[1], ",") {
			part = strings.TrimSpace(part)
			var name string
			if output := alias.FindStringSubmatch(part); output != nil {
				name = output[1]
			} else if bare.MatchString(part) {
				name = part
				if isOverview {
					require.Contains(t, strings.Fields("id name notes platform type status"), name, "overview src has no bare column %s", name)
				} else {
					require.Contains(t, strings.Fields("id name notes platform type status rate_sync_text"), name)
				}
			} else {
				continue
			}
			require.False(t, seen[name], "duplicate output %s in full query: %s", name, query)
			seen[name] = true
		}
		expected := listExpected
		if isOverview {
			expected = overviewExpected
		}
		require.Len(t, seen, len(expected))
		for _, name := range expected {
			require.True(t, seen[name], "missing CTE output %s", name)
		}
		for _, ref := range regexp.MustCompile(`\bv\.([a-z_]+)`).FindAllStringSubmatch(query, -1) {
			require.True(t, seen[ref[1]] || ref[1] == "balance_num" || ref[1] == "wallet_balance_num" || ref[1] == "effective_balance_num" || ref[1] == "raw_unit", "undefined projected column %s", ref[1])
		}
	}
	require.Equal(t, 6, checked, "overview, currencies, attention, list count, list and export must be checked")
}

func TestUpstreamMonitorListProbeSnapshotsExcludesFailedAndUsesWalletFallback(t *testing.T) {
	var captured string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
		captured = actual
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery("snapshots").WillReturnRows(sqlmock.NewRows([]string{
		"id", "balance_status", "balance_text", "balance_scope", "unit", "unlimited", "wallet_status", "wallet_group_key", "wallet_route_identity", "wallet_user_id", "upstream_site", "rate_text", "balance_json",
	}).AddRow(11, "ok", "209.88", "wallet", "USD", true, "available", "u1:abc", "v2:proof", 42, "relay.example.com", "", `{"status":"ok","data":{"plan_name":"默认令牌"}}`))

	items, err := NewUpstreamMonitorRepository(db).ListProbeSnapshots(context.Background())
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, items, 1)
	require.Equal(t, "ok", items[0].BalanceStatus)
	require.Equal(t, "209.88", items[0].BalanceText)
	require.Equal(t, "wallet", items[0].BalanceScope)
	require.True(t, items[0].Unlimited)
	require.Equal(t, "available", items[0].WalletStatus)
	require.Equal(t, "u1:abc", items[0].WalletGroupKey)
	require.Equal(t, "v2:proof", items[0].WalletRouteIdentity)
	require.EqualValues(t, 42, items[0].WalletUserID)
	require.Equal(t, "relay.example.com", items[0].UpstreamSite)
	require.Contains(t, captured, "^[1-9][0-9]{0,17}$")
	require.Contains(t, captured, "'/(v1|v1beta)$'")
	require.Contains(t, captured, "a.subsite_id IS NULL")
	require.Contains(t, captured, "a.status <> 'disabled'")
	require.Contains(t, captured, "IN ('', 'failed', 'unsupported', 'pending')")
	require.Contains(t, captured, "wallet_balance")
	require.Contains(t, captured, "'wallet'")
}

func TestUpstreamMonitorRateChangesAcceptsFractionalPercentage(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	filter := service.UpstreamRateFilter{From: time.Now().UTC().Add(-time.Hour), AccountID: 7, MinPct: 0.5, Page: 1, PageSize: 20}
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM upstream_rate_changes[\s\S]+\$3::numeric = 0`).
		WithArgs(filter.From, filter.AccountID, filter.MinPct).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT c.id,[\s\S]+\$3::numeric = 0`).
		WithArgs(filter.From, filter.AccountID, filter.MinPct, filter.PageSize, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "account_id", "name", "old_rate", "new_rate", "changed_at"}).
			AddRow(1, 7, "monitor", 1.0, 1.005, time.Now().UTC()))
	items, total, err := NewUpstreamMonitorRepository(db).RateChanges(context.Background(), filter)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, items, 1)
	require.InDelta(t, 0.5, items[0].ChangePct, 0.000001)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpstreamMonitorRecordAlertsUsesExplicitParameterTypes(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, time.November, 17, 0, 0, 0, 0, time.UTC)
	alert := service.UpstreamAlert{
		AccountID: 7,
		Kind:      service.UpstreamAlertKindBalanceLow,
		Level:     "warning",
		Unit:      "USD",
		Message:   "Low balance",
		CreatedAt: now,
	}
	cooldownSince := now.Add(-6 * time.Hour)
	mock.ExpectBegin()
	mock.ExpectExec(`
INSERT INTO upstream_monitor_alerts(account_id, kind, level, balance, threshold, unit, old_rate, new_rate, message, created_at)
SELECT $1::bigint, $2::varchar, $3, $4, $5, $6, $7, $8, $9, $10
WHERE NOT EXISTS (
  SELECT 1 FROM upstream_monitor_alerts
  WHERE account_id = $1::bigint AND kind = $2::varchar AND created_at >= $11::timestamptz
)
AND EXISTS (SELECT 1 FROM accounts monitor_owner WHERE monitor_owner.id = $1::bigint AND monitor_owner.subsite_id IS NULL AND monitor_owner.deleted_at IS NULL AND monitor_owner.status <> 'disabled')`).WithArgs(alert.AccountID, alert.Kind, alert.Level, nil, nil, alert.Unit, nil, nil,
		alert.Message, alert.CreatedAt, cooldownSince).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	recorded, err := NewUpstreamMonitorRepository(db).RecordAlerts(context.Background(), []service.UpstreamAlert{alert}, cooldownSince)
	require.NoError(t, err)
	require.Equal(t, 1, recorded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpstreamMonitorHistoryAndOpsQueriesScopeMainSiteAccounts(t *testing.T) {
	var queries []string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
		queries = append(queries, actual)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := NewUpstreamMonitorRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	mock.ExpectQuery("balance history").WillReturnRows(sqlmock.NewRows([]string{"balance", "unit", "sampled_at"}))
	_, err = repo.BalanceHistory(ctx, 7, now.Add(-time.Hour))
	require.NoError(t, err)

	mock.ExpectQuery("rate count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	_, _, err = repo.RateChanges(ctx, service.UpstreamRateFilter{From: now.Add(-time.Hour), Page: 1, PageSize: 20})
	require.NoError(t, err)

	mock.ExpectQuery("alerts count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	_, _, err = repo.Alerts(ctx, service.UpstreamAlertFilter{From: now.Add(-time.Hour), Page: 1, PageSize: 20})
	require.NoError(t, err)

	mock.ExpectQuery("spend totals").WillReturnRows(sqlmock.NewRows([]string{"unit", "today", "last7", "last30"}))
	_, err = repo.SpendTotals(ctx, now)
	require.NoError(t, err)

	mock.ExpectQuery("open alert count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	_, err = repo.OpenAlertCount(ctx, now.Add(-time.Hour))
	require.NoError(t, err)

	mock.ExpectQuery("trend").WillReturnRows(sqlmock.NewRows([]string{"day", "unit", "spend", "balance_close", "accounts"}))
	_, err = repo.Trend(ctx, now.AddDate(0, 0, -7))
	require.NoError(t, err)
	require.NotContains(t, queries[len(queries)-1], "COALESCE(v.unlimited_text, 'false') = 'true'", "Trend must not filter historical balance_close using current account unlimited state")

	mock.ExpectQuery("sample states").WillReturnRows(sqlmock.NewRows([]string{"account_id", "last_balance", "last_unit", "last_rate", "last_sample_at"}))
	_, err = repo.LoadSampleStates(ctx)
	require.NoError(t, err)

	mock.ExpectQuery("alert rules").WillReturnRows(sqlmock.NewRows([]string{"account_id", "threshold", "unit", "rate_min_pct", "usage_min_pct", "expire_days", "enabled", "updated_at"}))
	_, err = repo.LoadAlertRules(ctx)
	require.NoError(t, err)

	mock.ExpectQuery("upsert alert rule").WillReturnRows(sqlmock.NewRows([]string{"account_id", "threshold", "unit", "rate_min_pct", "usage_min_pct", "expire_days", "enabled", "updated_at"}).
		AddRow(7, 10.0, "USD", 10.0, 20.0, 7, true, now))
	_, err = repo.UpsertAlertRule(ctx, service.UpstreamAlertRule{AccountID: 7, Threshold: 10, Unit: "USD", RateMinPct: 10, UsageMinPct: 20, ExpireDays: 7, Enabled: true})
	require.NoError(t, err)

	mock.ExpectExec("delete alert rule").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.DeleteAlertRule(ctx, 7))

	mock.ExpectExec("ack alert").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.AckAlert(ctx, 1))

	mock.ExpectQuery("open alerts by kind").WillReturnRows(sqlmock.NewRows([]string{"kind", "count"}).AddRow("rate_jump", 3))
	byKind, err := repo.OpenAlertCountsByKind(ctx, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Equal(t, 3, byKind["rate_jump"])

	mock.ExpectQuery("ack alerts batch").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10).AddRow(11))
	ackedCount, err := repo.AckAlertsBatch(ctx, service.UpstreamAlertAckBatchRequest{Kind: "rate_jump"}, nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, ackedCount)

	mock.ExpectQuery("list unhealthy").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7).AddRow(8))
	unhealthyIDs, err := repo.ListUnhealthyAccountIDs(ctx, []string{"failed", "stale"}, 20)
	require.NoError(t, err)
	require.Equal(t, []int64{7, 8}, unhealthyIDs)

	mock.ExpectQuery("filter main site active").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	filteredIDs, err := repo.FilterMainSiteActiveAccountIDs(ctx, []int64{7, 99})
	require.NoError(t, err)
	require.Equal(t, []int64{7}, filteredIDs)

	require.NoError(t, mock.ExpectationsWereMet())
	require.NotEmpty(t, queries)
	for _, query := range queries {
		require.Contains(t, query, "subsite_id IS NULL", "query must scope main-site accounts: %s", query)
		require.Contains(t, query, "deleted_at IS NULL", "query must exclude deleted accounts: %s", query)
		require.Contains(t, query, "status <> 'disabled'", "query must exclude disabled accounts: %s", query)
	}
}

func TestUpstreamMonitorApplySamplesGuardsCrossCurrencySpend(t *testing.T) {
	var queries []string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
		queries = append(queries, actual)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectExec("insert sample").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("upsert daily").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("upsert state").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("prune samples").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("prune rates").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("prune daily").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("prune alerts").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err = NewUpstreamMonitorRepository(db).ApplySamples(context.Background(), []service.UpstreamSampleWrite{
		{AccountID: 7, HasBalance: true, Balance: 50, Unit: "rmb", BalanceStateUnit: "CNY", SampledAt: &now, Spend: 10},
	}, now.Add(-time.Hour), now.Add(-time.Hour), now.Add(-time.Hour))
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Contains(t, queries[1], "WHEN CASE WHEN NULLIF(UPPER(BTRIM(COALESCE(upstream_monitor_daily.unit")
	require.Contains(t, queries[1], "ELSE EXCLUDED.spend")
}

func TestUpstreamMonitorListAccountsByAccountID(t *testing.T) {
	var captured []string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
		captured = append(captured, actual)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery("list count").
		WithArgs("", "", "", "", "all", int64(0), int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	items, total, err := NewUpstreamMonitorRepository(db).ListAccounts(context.Background(), service.UpstreamMonitorFilter{
		AccountID:     42,
		BalanceStatus: "all",
		Page:          1,
		PageSize:      20,
	})
	require.NoError(t, err)
	require.Empty(t, items)
	require.Zero(t, total)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Contains(t, captured[0], "$7::bigint = 0 OR a.id = $7::bigint")
}

func TestUpstreamMonitorDedupModesSQL(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		mode            string
		wantMode        string
		returnedWallets int64
		returnedSites   int64
		returnedTier    string
		wantCollapsed   int64
		mustContain     []string
		mustNotContain  []string
	}{
		{
			mode:            "site",
			wantMode:        "site",
			returnedWallets: 6,
			returnedSites:   6,
			returnedTier:    "site",
			wantCollapsed:   74,
			mustContain: []string{
				"v.upstream_user_id <> '' AND v.upstream_site <> ''",
				"v.wallet_group_key LIKE 'u1:%'",
				"openai\\.com|anthropic\\.com|googleapis\\.com",
				"COUNT(DISTINCT site_key)",
				"'host:' ||",
			},
		},
		{
			mode:            "wallet",
			wantMode:        "wallet",
			returnedWallets: 65,
			returnedSites:   6,
			returnedTier:    "partial",
			wantCollapsed:   15,
			mustContain: []string{
				"v.upstream_user_id <> '' AND v.upstream_site <> ''",
				"v.wallet_group_key LIKE 'u1:%'",
				"v.wallet_route_identity <> ''",
			},
			mustNotContain: []string{
				"WHEN v.wallet_route_identity <> '' THEN 'exact'",
			},
		},
		{
			mode:            "account",
			wantMode:        "account",
			returnedWallets: 80,
			returnedSites:   6,
			returnedTier:    "account",
			wantCollapsed:   0,
			mustContain: []string{
				"'acct:' || v.id::text AS wallet_dedup_key",
				"'account' AS dedup_tier",
			},
		},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var queries []string
			matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error {
				queries = append(queries, actual)
				return nil
			})
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			repo, ok := NewUpstreamMonitorRepository(db).(service.UpstreamMonitorDedupModeRepository)
			require.True(t, ok)
			mock.ExpectQuery("overview").WillReturnRows(sqlmock.NewRows([]string{"total", "balance", "healthy", "pending", "failed", "unsupported", "stale", "unknown", "rate"}).AddRow(80, 80, 80, 0, 0, 0, 0, 0, 80))
			mock.ExpectQuery("currencies").WillReturnRows(sqlmock.NewRows([]string{"unit", "total", "accounts", "unique_wallets", "unique_sites", "dedup_mode"}).AddRow("USD", 2850.0, 80, tc.returnedWallets, tc.returnedSites, tc.returnedTier))
			mock.ExpectQuery("attention").WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "notes", "platform", "type", "status", "upstream_kind",
				"balance_text", "wallet_balance_text", "wallet_status", "unit_assumed_text", "unit", "unlimited_text", "balance_status", "balance_received_at", "balance_fresh_until", "balance_error",
				"rate_text", "rate_status", "rate_received_at", "rate_error", "rate_synced_text", "rate_sync_text",
				"last_sample_at", "threshold", "enabled", "balance_json",
			}))
			mock.ExpectQuery("rate count").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			mock.ExpectQuery("last sample").WillReturnRows(sqlmock.NewRows([]string{"sampled_at"}).AddRow(now))
			mock.ExpectQuery("trend").WillReturnRows(sqlmock.NewRows([]string{"day", "unit", "spend", "balance_close", "accounts"}).AddRow("2026-12-22", "USD", 12.5, 2850.0, tc.returnedWallets))

			ov, err := repo.OverviewWithDedupMode(context.Background(), now, tc.mode)
			require.NoError(t, err)
			require.Equal(t, tc.wantMode, ov.DedupMode)
			require.EqualValues(t, tc.returnedWallets, ov.UniqueWallets)
			require.EqualValues(t, tc.returnedSites, ov.UniqueSites)
			require.Len(t, ov.Currencies, 1)
			require.EqualValues(t, tc.wantCollapsed, ov.Currencies[0].CollapsedAccounts)
			require.Equal(t, tc.returnedTier, ov.Currencies[0].DedupMode)

			points, err := repo.TrendWithDedupMode(context.Background(), now.AddDate(0, 0, -6), tc.mode)
			require.NoError(t, err)
			require.Len(t, points, 1)
			require.NoError(t, mock.ExpectationsWereMet())

			currencySQL := queries[1]
			trendSQL := queries[5]
			for _, sub := range tc.mustContain {
				require.Contains(t, currencySQL, sub)
			}
			for _, sub := range tc.mustNotContain {
				require.NotContains(t, currencySQL, sub)
			}
			switch tc.mode {
			case "account":
				require.Contains(t, trendSQL, "'acct:' || v.id::text AS wallet_dedup_key")
			case "site":
				require.Contains(t, trendSQL, "'host:' ||")
			default:
				require.Contains(t, trendSQL, "v.wallet_route_identity <> ''")
			}
		})
	}
}
