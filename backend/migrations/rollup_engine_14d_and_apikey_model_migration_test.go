package migrations

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRollupEngine14dAndAPIKeyModelMigrations(t *testing.T) {
	cases := []struct {
		file     string
		mustHave []string
		mustNot  []string
	}{
		{
			file: "448_usage_dashboard_hourly_dirty_buckets.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_dashboard_hourly_dirty_buckets",
				"bucket_start TIMESTAMPTZ PRIMARY KEY",
				"dirty_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
				"reason TEXT NOT NULL DEFAULT ''",
				"idx_usage_dashboard_hourly_dirty_buckets_dirty_at",
			},
		},
		{
			file: "449_usage_account_daily.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_account_daily",
				"bucket_date DATE NOT NULL",
				"account_id BIGINT NOT NULL",
				"actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
				"account_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
				"total_duration_ms BIGINT NOT NULL DEFAULT 0",
				"duration_count BIGINT NOT NULL DEFAULT 0",
				"PRIMARY KEY (account_id, bucket_date)",
				"idx_usage_account_daily_bucket_date",
			},
		},
		{
			file: "450_usage_api_key_model_hourly.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_api_key_model_hourly",
				"bucket_start TIMESTAMPTZ NOT NULL",
				"api_key_id BIGINT NOT NULL",
				"model TEXT NOT NULL",
				"user_id BIGINT NOT NULL DEFAULT 0",
				"actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
				"account_cost NUMERIC(28, 16) NOT NULL DEFAULT 0",
				"updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
				"PRIMARY KEY (bucket_start, api_key_id, model)",
				"ON usage_api_key_model_hourly (api_key_id, bucket_start DESC)",
			},
		},
		{
			file: "451_usage_api_key_model_daily.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"CREATE TABLE IF NOT EXISTS usage_api_key_model_daily",
				"bucket_date DATE NOT NULL",
				"api_key_id BIGINT NOT NULL",
				"model TEXT NOT NULL",
				"user_id BIGINT NOT NULL DEFAULT 0",
				"actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
				"account_cost NUMERIC(28, 16) NOT NULL DEFAULT 0",
				"updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
				"PRIMARY KEY (bucket_date, api_key_id, model)",
				"ON usage_api_key_model_daily (api_key_id, bucket_date DESC)",
			},
		},
		{
			file: "452_usage_account_hourly_dimensions_ext_types.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"ALTER TABLE usage_account_hourly_dimensions",
				"DROP CONSTRAINT IF EXISTS usage_account_hourly_dimensions_type_check;",
				"'model'",
				"'model_upstream'",
				"'model_mapping'",
				"'inbound_endpoint'",
				"'upstream_endpoint'",
				"'endpoint_path'",
				"NOT VALID;",
			},
			mustNot: []string{
				"VALIDATE CONSTRAINT",
			},
		},
		{
			file: "453_dashboard_rollup_apikey_model_and_account_daily_coverage.sql",
			mustHave: []string{
				"SET LOCAL lock_timeout = '5s';",
				"ALTER TABLE usage_dashboard_hourly_dimension_coverage",
				"ADD COLUMN IF NOT EXISTS api_key_model_computed_at TIMESTAMPTZ",
				"ADD COLUMN IF NOT EXISTS account_daily_computed_at TIMESTAMPTZ",
				"ADD COLUMN IF NOT EXISTS account_dim_ext_computed_at TIMESTAMPTZ",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(tc.file)
			require.NoError(t, err)
			sqlText := string(raw)
			for _, want := range tc.mustHave {
				require.Contains(t, sqlText, want)
			}
			for _, forbid := range tc.mustNot {
				require.NotContains(t, sqlText, forbid)
			}
		})
	}
}
