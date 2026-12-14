package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScheduledTestPlansSubsiteScopeMigrations(t *testing.T) {
	txRaw, err := FS.ReadFile("480_scheduled_test_plans_subsite_scope.sql")
	require.NoError(t, err)
	txLower := strings.ToLower(string(txRaw))

	require.True(t, strings.HasPrefix(strings.TrimSpace(txLower), "set local lock_timeout = '5s';"))
	require.NotContains(t, txLower, "concurrently")
	require.Contains(t, txLower, "alter table scheduled_test_plans")
	require.Contains(t, txLower, "add column if not exists subsite_id bigint references subsites(id) on delete cascade")
	require.Contains(t, txLower, "update scheduled_test_plans p")
	require.Contains(t, txLower, "set subsite_id = a.subsite_id")
	require.Contains(t, txLower, "row_number() over")
	require.Contains(t, txLower, "partition by account_id")
	require.Contains(t, txLower, "order by enabled desc, id desc")
	require.Contains(t, txLower, "set quality_check_enabled = false")
	require.Greater(t, strings.Index(txLower, "row_number() over"), strings.Index(txLower, "set subsite_id = a.subsite_id"), "duplicate quality reconciliation must run after subsite_id backfill")
	require.Contains(t, txLower, "create table if not exists subsite_scheduled_test_audit_gates")
	require.Contains(t, txLower, "subsite_id      bigint primary key references subsites(id) on delete cascade")
	require.Contains(t, txLower, "next_allowed_at timestamptz not null default now()")
	require.Contains(t, txLower, "grant select, insert, update, delete on table subsite_scheduled_test_audit_gates to sub2api_app")

	notxRaw, err := FS.ReadFile("481_scheduled_test_plans_subsite_indexes_notx.sql")
	require.NoError(t, err)
	notxLower := strings.ToLower(string(notxRaw))

	require.Contains(t, notxLower, "create index concurrently if not exists idx_stp_subsite_enabled_next_run")
	require.Contains(t, notxLower, "on scheduled_test_plans (subsite_id, enabled, next_run_at)")
	require.Contains(t, notxLower, "where subsite_id is not null")
	require.Contains(t, notxLower, "create unique index concurrently if not exists uq_stp_subsite_account_quality")
	require.Contains(t, notxLower, "on scheduled_test_plans (account_id)")
	require.Contains(t, notxLower, "where subsite_id is not null and quality_check_enabled = true")
	require.NotContains(t, notxLower, "begin;")
	require.NotContains(t, notxLower, "commit;")
	require.NotContains(t, notxLower, "set local")
	for _, line := range strings.Split(string(notxRaw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") {
			require.NotContains(t, trimmed, ";")
		}
	}
}
