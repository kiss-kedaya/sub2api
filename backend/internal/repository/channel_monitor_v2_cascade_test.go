package repository

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestMigration424CMV2HistRollupUserBucketIndex(t *testing.T) {
	const filename = "424_cmv2_hist_rollup_user_bucket_index_notx.sql"
	content, err := migrations.FS.ReadFile(filename)
	require.NoError(t, err)

	sqlText := string(content)
	upper := strings.ToUpper(sqlText)
	require.NotContains(t, upper, "SET LOCAL")
	require.NotContains(t, upper, "BEGIN;")
	require.NotContains(t, upper, "COMMIT;")

	nonTx, err := validateMigrationExecutionMode(filename, sqlText)
	require.NoError(t, err)
	require.True(t, nonTx)

	statements := splitSQLStatements(sqlText)
	require.Len(t, statements, 1)
	normalized := strings.Join(strings.Fields(stripSQLLineComment(statements[0])), " ")
	require.Equal(t,
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cmv2_hist_rollup_user_bucket "+
			"ON channel_monitor_v2_latency_histograms_rollup (bucket_seconds, user_id, bucket_start) "+
			"INCLUDE (platform, group_id, model, metric, upper_bound_ms, sample_count) "+
			"WHERE user_id > 0",
		normalized,
	)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	prepareMigrationsBootstrapExpectations(mock)
	mock.ExpectQuery("SELECT checksum FROM schema_migrations WHERE filename = \\$1").
		WithArgs(filename).
		WillReturnError(sql.ErrNoRows)
	expectNonTransactionalTimeoutsDisabled(mock)
	mock.ExpectExec("CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cmv2_hist_rollup_user_bucket").
		WillReturnResult(sqlmock.NewResult(0, 0))
	expectNonTransactionalTimeoutsReset(mock)
	mock.ExpectExec("INSERT INTO schema_migrations \\(filename, checksum\\) VALUES \\(\\$1, \\$2\\)").
		WithArgs(filename, migrationChecksum(sqlText)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("SELECT pg_advisory_unlock\\(\\$1\\)").
		WithArgs(migrationsAdvisoryLockID).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = applyMigrationsFS(context.Background(), db, fstest.MapFS{
		filename: &fstest.MapFile{Data: content},
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestChannelMonitorV2GetUsersHistogramQueryAlignsWithMigration424PartialIndex(t *testing.T) {
	start := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
		GroupIDs:  []int64{10, 20},
	}
	repo := &channelMonitorV2Repository{}

	for _, bucket := range []time.Duration{5 * time.Minute, time.Hour, 12 * time.Hour, 24 * time.Hour} {
		t.Run(fmt.Sprintf("bucket_%ds", int(bucket.Seconds())), func(t *testing.T) {
			filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: bucket}
			q, args := repo.buildHistogramQuery(filter, cfg, channelMonitorV2HistogramQuery{
				withPlatform: true,
				withModel:    true,
				withUserID:   true,
				userIDs:      []int64{7, 42, 99},
			})
			require.Contains(t, q, "FROM channel_monitor_v2_latency_histograms_rollup h")
			require.Contains(t, q, "h.bucket_start >= $1 AND h.bucket_start < $2")
			require.Contains(t, q, "AND h.bucket_seconds = $5")
			require.Contains(t, q, "AND h.user_id > 0 AND h.user_id = ANY($6)")
			require.NotContains(t, q, "h.user_id = 0")
			require.Len(t, args, 6)
			require.Equal(t, int(bucket.Seconds()), args[4])
			require.Equal(t, pq.Array([]int64{7, 42, 99}), args[5])
		})
	}

	t.Run("global_query_still_targets_migration_355_user_id_zero", func(t *testing.T) {
		filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: time.Hour}
		q, _ := repo.buildHistogramQuery(filter, cfg, channelMonitorV2HistogramQuery{byBucket: true})
		require.Contains(t, q, "AND h.user_id = 0")
		require.NotContains(t, q, "h.user_id > 0")
	})
}

func TestChannelMonitorV2CascadeTopologyOrderingAndRetentionInvariants(t *testing.T) {
	// 1. Exact cascade chain: 1m -> 300 -> 3600 -> (43200, 86400).
	// 86400 MUST read from 3600, NEVER 43200 (dropCoarseRollupsStartingIn drops in-progress 43200).
	require.Equal(t, []channelMonitorV2FixedRollupTier{
		{seconds: 300, parentSeconds: 0},
		{seconds: 3600, parentSeconds: 300},
		{seconds: 43200, parentSeconds: 3600},
		{seconds: 86400, parentSeconds: 3600},
	}, channelMonitorV2FixedRollupTiers)

	// Every parent tier must be built earlier in the slice and divide the child tier evenly.
	built := map[int]bool{0: true}
	for _, tier := range channelMonitorV2FixedRollupTiers {
		require.Truef(t, built[tier.parentSeconds], "tier %d parent %d must be computed earlier", tier.seconds, tier.parentSeconds)
		divisor := tier.parentSeconds
		if divisor == 0 {
			divisor = 60
		}
		require.Zero(t, tier.seconds%divisor, "tier %d must be an exact multiple of source %d", tier.seconds, divisor)
		if tier.seconds == 86400 {
			require.NotEqual(t, 43200, tier.parentSeconds, "86400 must never cascade from 43200")
		}
		built[tier.seconds] = true
	}

	// 2. Write order in every tier MUST place user_metrics_rollup BEFORE metrics_rollup.
	wantOrder := []string{
		"channel_monitor_v2_user_metrics_rollup",
		"channel_monitor_v2_metrics_rollup",
		"channel_monitor_v2_latency_histograms_rollup",
		"channel_monitor_v2_error_metrics_rollup",
	}
	for label, syncs := range map[string][]channelMonitorV2RollupSync{
		"from_1m": channelMonitorV2RollupFrom1mSyncs,
		"cascade": channelMonitorV2RollupCascadeSyncs,
	} {
		got := make([]string, len(syncs))
		for i, s := range syncs {
			got[i] = s.table
		}
		require.Equal(t, wantOrder, got, label)
	}

	// 3. Retention monotonicity along the cascade chain.
	require.LessOrEqual(t, channelMonitorV2RetentionUser1m, channelMonitorV2RetentionRollup5m)
	require.LessOrEqual(t, channelMonitorV2RetentionMetrics1m, channelMonitorV2RetentionRollup5m)
	require.LessOrEqual(t, channelMonitorV2RetentionError1m, channelMonitorV2RetentionRollup5m)
	require.LessOrEqual(t, channelMonitorV2RetentionHistogram1m, channelMonitorV2RetentionRollup5m)
	require.LessOrEqual(t, channelMonitorV2RetentionRollup5m, channelMonitorV2RetentionRollup1h)
	require.LessOrEqual(t, channelMonitorV2RetentionRollup1h, channelMonitorV2RetentionRollup12h)
	require.LessOrEqual(t, channelMonitorV2RetentionRollup1h, channelMonitorV2RetentionRollup1d)

	// 4. Cascaded SQL statements never scan *_1m, filter bucket_seconds = $5::integer,
	//    and use scalar InitPlan bounds subqueries (safe under enable_nestloop = off).
	for _, sync := range channelMonitorV2RollupCascadeSyncs {
		require.NotContains(t, sync.sql, "_1m", "%s cascade SQL must not scan 1m facts", sync.table)
		require.Contains(t, sync.sql, "bucket_seconds = $5::integer", sync.table)
		require.Contains(t, sync.sql, "bucket_start >= (SELECT start_at FROM bounds)", sync.table)
		require.Contains(t, sync.sql, "bucket_start < (SELECT end_at FROM bounds)", sync.table)
		require.Contains(t, sync.sql, "INSERT INTO "+sync.table+" AS cur", sync.table)
	}

	// 5. metrics_rollup cascade recomputes cache_filtered_* from parent raw + user_metrics_rollup,
	//    never summing parent cache_filtered_* columns.
	for _, fragment := range []string{
		"FROM channel_monitor_v2_metrics_rollup m",
		"WHERE m.bucket_seconds = $5::integer",
		"FROM channel_monitor_v2_user_metrics_rollup u",
		"WHERE u.bucket_seconds = $5::integer",
		"AND u.group_id > 0",
		"COUNT(*) >= 4",
		"PERCENTILE_CONT(0.50)",
		"PERCENTILE_CONT(0.75)",
		">= 0.50",
		"rate < q3 - 0.35",
		"rate < med - 0.15",
		"FLOOR(n_u * 0.40)",
		"cache_filtered_read_tokens",
		"cache_filtered_total_tokens",
	} {
		require.Contains(t, channelMonitorV2MetricsRollupCascadeSQL, fragment)
	}
	require.NotContains(t, channelMonitorV2MetricsRollupCascadeSQL, "m.cache_filtered_")
	require.NotContains(t, channelMonitorV2MetricsRollupCascadeSQL, "_1m")
}

func channelMonitorV2MultiContainsMatcher() sqlmock.QueryMatcher {
	compact := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	return sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		got := compact(actual)
		for _, part := range strings.Split(expected, "&&") {
			needle := compact(part)
			if needle == "" {
				continue
			}
			if !strings.Contains(got, needle) {
				return fmt.Errorf("statement %q does not contain %q", got, needle)
			}
		}
		return nil
	})
}

func newChannelMonitorV2CascadeRollupTx(t *testing.T) (*sql.Tx, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(channelMonitorV2MultiContainsMatcher()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	return tx, mock
}

func TestChannelMonitorV2CascadeBoundaryWindows(t *testing.T) {
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }

	expectTierSQL := func(mock sqlmock.Sqlmock, seconds, parentSeconds int, start, end time.Time) {
		interval := fmt.Sprintf("%d seconds", seconds)
		for _, table := range channelMonitorV2RollupWriteOrder {
			if parentSeconds == 0 {
				mock.ExpectExec("_1m&&INSERT INTO "+table+" AS cur").
					WithArgs(interval, seconds, start, end).
					WillReturnResult(sqlmock.NewResult(0, 0))
				continue
			}
			mock.ExpectExec("bucket_seconds = $5::integer&&INSERT INTO "+table+" AS cur").
				WithArgs(interval, seconds, start, end, parentSeconds).
				WillReturnResult(sqlmock.NewResult(0, 0))
		}
	}

	t.Run("empty_and_inverted_windows_are_noop", func(t *testing.T) {
		for _, rng := range [][2]time.Time{
			{at(10, 0), at(10, 0)},
			{at(10, 5), at(10, 0)},
		} {
			tx, mock := newChannelMonitorV2CascadeRollupTx(t)
			repo := &channelMonitorV2Repository{}
			require.NoError(t, repo.recomputeFixedRollups(context.Background(), tx, rng[0], rng[1], rng[1], false))
			require.NoError(t, mock.ExpectationsWereMet())
		}
	})

	t.Run("live_tick_mid_hour_cascades_300_to_3600_only", func(t *testing.T) {
		tx, mock := newChannelMonitorV2CascadeRollupTx(t)
		start, end := at(10, 32), at(10, 34)
		expectTierSQL(mock, 300, 0, start, end)
		expectTierSQL(mock, 3600, 300, start, end)
		repo := &channelMonitorV2Repository{}
		require.NoError(t, repo.recomputeFixedRollups(context.Background(), tx, start, end, end, false))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("live_tick_mid_12h_noon_cross_cascades_43200_from_3600", func(t *testing.T) {
		tx, mock := newChannelMonitorV2CascadeRollupTx(t)
		start, end := at(11, 59), at(12, 1)
		expectTierSQL(mock, 300, 0, start, end)
		expectTierSQL(mock, 3600, 300, start, end)
		expectTierSQL(mock, 43200, 3600, start, end)
		repo := &channelMonitorV2Repository{}
		require.NoError(t, repo.recomputeFixedRollups(context.Background(), tx, start, end, end, false))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("live_tick_mid_24h_midnight_cross_cascades_both_43200_and_86400_from_3600", func(t *testing.T) {
		tx, mock := newChannelMonitorV2CascadeRollupTx(t)
		start, end := at(23, 59), at(24, 1)
		expectTierSQL(mock, 300, 0, start, end)
		expectTierSQL(mock, 3600, 300, start, end)
		expectTierSQL(mock, 43200, 3600, start, end)
		expectTierSQL(mock, 86400, 3600, start, end)
		repo := &channelMonitorV2Repository{}
		require.NoError(t, repo.recomputeFixedRollups(context.Background(), tx, start, end, end, false))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// Backfill >7d and >30d: RecomputeRange populates 1m -> 300 -> 3600 -> 43200 -> 86400
	// inside the transaction BEFORE pruneChannelMonitorV2Retention drops temporary rows.
	for _, tc := range []struct {
		name           string
		daysAgo        int
		backfillDone   bool
		expectPruneSQL bool
	}{
		{name: "backfill_10d_active_bootstrap_skips_prune", daysAgo: 10, backfillDone: false, expectPruneSQL: false},
		{name: "backfill_40d_completed_cursor_cascades_before_prune", daysAgo: 40, backfillDone: true, expectPruneSQL: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(channelMonitorV2MultiContainsMatcher()))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			repo := &channelMonitorV2Repository{db: db}

			anchor := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -tc.daysAgo)
			start := anchor.Add(-time.Hour) // crosses midnight so all 4 tiers run
			end := anchor.Add(time.Hour)

			mock.ExpectBegin()
			mock.ExpectExec("SET LOCAL statement_timeout = '180s'").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("SET LOCAL work_mem = '256MB'").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("SET LOCAL enable_nestloop = off").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("SET LOCAL enable_mergejoin = off").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("usage_m AS MATERIALIZED").
				WithArgs(start, end, int64(channelMonitorV2ErrorLookbackBackfill/time.Second)).
				WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("new_h AS MATERIALIZED").
				WithArgs(start, end).
				WillReturnResult(sqlmock.NewResult(0, 0))

			expectTierSQL(mock, 300, 0, start, end)
			expectTierSQL(mock, 3600, 300, start, end)
			expectTierSQL(mock, 43200, 3600, start, end)
			expectTierSQL(mock, 86400, 3600, start, end)

			cursor := time.Now().UTC().AddDate(0, 0, -5)
			if tc.backfillDone {
				cursor = time.Now().UTC().AddDate(0, 0, -95)
			}
			mock.ExpectQuery("SELECT backfill_cursor FROM channel_monitor_v2_watermarks WHERE id = 1").
				WillReturnRows(sqlmock.NewRows([]string{"backfill_cursor"}).AddRow(cursor))
			if tc.expectPruneSQL {
				for _, rule := range channelMonitorV2RetentionRules {
					if rule.bucketSeconds == 0 {
						mock.ExpectExec("DELETE FROM " + rule.table + " WHERE bucket_start < $1").
							WithArgs(sqlmock.AnyArg()).
							WillReturnResult(sqlmock.NewResult(0, 0))
					} else {
						mock.ExpectExec("DELETE FROM "+rule.table+" WHERE bucket_seconds = $1 AND bucket_start < $2").
							WithArgs(rule.bucketSeconds, sqlmock.AnyArg()).
							WillReturnResult(sqlmock.NewResult(0, 0))
					}
				}
			}
			mock.ExpectExec("INSERT INTO channel_monitor_v2_watermarks").
				WithArgs(start, end).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			require.NoError(t, repo.RecomputeRange(context.Background(), start, end))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("retention_boundary_beyond_90d_is_clamped_to_noop", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &channelMonitorV2Repository{db: db}

		old := time.Now().UTC().Truncate(time.Minute).Add(-channelMonitorV2RetentionMax - 2*time.Hour)
		require.NoError(t, repo.RecomputeRange(context.Background(), old, old.Add(time.Hour)))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ---- Pure-Go mathematical equivalence oracle: flat 1m vs cascaded 1m -> 300 -> 3600 -> (43200, 86400) ----

type cmv2MetricKey struct {
	bucket   time.Time
	platform string
	groupID  int64
	model    string
}

type cmv2MetricVal struct {
	success, errors, upstreamAffected, upstreamAttempts int64
	input, output, cacheCreation, cacheRead             int64
	ttftSum, ttftCount, durationSum, durationCount      int64
	cacheFilteredRead, cacheFilteredTotal               int64
}

type cmv2UserMetricKey struct {
	bucket   time.Time
	platform string
	groupID  int64
	model    string
	userID   int64
}

type cmv2UserMetricVal struct {
	success, errors                                int64
	input, output, cacheCreation, cacheRead        int64
	ttftSum, ttftCount, durationSum, durationCount int64
}

type cmv2HistKey struct {
	bucket     time.Time
	platform   string
	groupID    int64
	model      string
	userID     int64
	metric     string
	upperBound int32
}

type cmv2ErrKey struct {
	bucket          time.Time
	platform        string
	groupID         int64
	model           string
	errorCategory   string
	taxonomyVersion int16
}

type cmv2TierState struct {
	metrics map[cmv2MetricKey]cmv2MetricVal
	users   map[cmv2UserMetricKey]cmv2UserMetricVal
	hists   map[cmv2HistKey]int64
	errs    map[cmv2ErrKey]int64
}

func newCMV2TierState() *cmv2TierState {
	return &cmv2TierState{
		metrics: make(map[cmv2MetricKey]cmv2MetricVal),
		users:   make(map[cmv2UserMetricKey]cmv2UserMetricVal),
		hists:   make(map[cmv2HistKey]int64),
		errs:    make(map[cmv2ErrKey]int64),
	}
}

func cmv2DateBinUTC(ts time.Time, seconds int) time.Time {
	unix := ts.UTC().Unix()
	s := int64(seconds)
	rem := unix % s
	if rem < 0 {
		rem += s
	}
	return time.Unix(unix-rem, 0).UTC()
}

func cmv2Bounds(start, end time.Time, seconds int) (time.Time, time.Time) {
	startAt := cmv2DateBinUTC(start, seconds)
	endAt := cmv2DateBinUTC(end.Add(-time.Microsecond), seconds).Add(time.Duration(seconds) * time.Second)
	return startAt, endAt
}

// pgPercentileCont reproduces PostgreSQL PERCENTILE_CONT(p) WITHIN GROUP (ORDER BY vals).
func pgPercentileCont(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	rn := p * float64(n-1)
	lo := int(math.Floor(rn))
	hi := int(math.Ceil(rn))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (rn-float64(lo))*(sorted[hi]-sorted[lo])
}

// aggregateCMV2Tier executes the exact SQL semantics of channelMonitorV2*RollupSQL
// (when src is 1m) or channelMonitorV2*RollupCascadeSQL (when src is a parent rollup tier)
// over [startAt, endAt) and replaces only buckets in [startAt, endAt) of dst.
func aggregateCMV2Tier(src, dst *cmv2TierState, seconds int, start, end time.Time) {
	startAt, endAt := cmv2Bounds(start, end, seconds)
	inBounds := func(t time.Time) bool {
		return !t.Before(startAt) && t.Before(endAt)
	}

	// 1. user_metrics_rollup (written BEFORE metrics_rollup).
	for k := range dst.users {
		if inBounds(k.bucket) {
			delete(dst.users, k)
		}
	}
	for k, v := range src.users {
		if !inBounds(k.bucket) {
			continue
		}
		dk := k
		dk.bucket = cmv2DateBinUTC(k.bucket, seconds)
		cur := dst.users[dk]
		cur.success += v.success
		cur.errors += v.errors
		cur.input += v.input
		cur.output += v.output
		cur.cacheCreation += v.cacheCreation
		cur.cacheRead += v.cacheRead
		cur.ttftSum += v.ttftSum
		cur.ttftCount += v.ttftCount
		cur.durationSum += v.durationSum
		cur.durationCount += v.durationCount
		dst.users[dk] = cur
	}

	// 2. metrics_rollup: raw_m from src.metrics (12 raw columns only; never src cache_filtered_*)
	//    + outlier filtering from src.users (exact mirror of channelMonitorV2MetricsRollupOutlierTailSQL).
	for k := range dst.metrics {
		if inBounds(k.bucket) {
			delete(dst.metrics, k)
		}
	}
	rawM := make(map[cmv2MetricKey]cmv2MetricVal)
	for k, v := range src.metrics {
		if !inBounds(k.bucket) {
			continue
		}
		dk := k
		dk.bucket = cmv2DateBinUTC(k.bucket, seconds)
		cur := rawM[dk]
		cur.success += v.success
		cur.errors += v.errors
		cur.upstreamAffected += v.upstreamAffected
		cur.upstreamAttempts += v.upstreamAttempts
		cur.input += v.input
		cur.output += v.output
		cur.cacheCreation += v.cacheCreation
		cur.cacheRead += v.cacheRead
		cur.ttftSum += v.ttftSum
		cur.ttftCount += v.ttftCount
		cur.durationSum += v.durationSum
		cur.durationCount += v.durationCount
		rawM[dk] = cur
	}

	type uModelKey struct {
		bucket   time.Time
		platform string
		groupID  int64
		model    string
		userID   int64
	}
	type uModelAgg struct {
		cr    int64
		denom int64
	}
	uModel := make(map[uModelKey]uModelAgg)
	for k, v := range src.users {
		if !inBounds(k.bucket) || k.groupID <= 0 {
			continue
		}
		uk := uModelKey{
			bucket:   cmv2DateBinUTC(k.bucket, seconds),
			platform: k.platform,
			groupID:  k.groupID,
			model:    k.model,
			userID:   k.userID,
		}
		cur := uModel[uk]
		cur.cr += v.cacheRead
		cur.denom += v.input + v.cacheCreation + v.cacheRead
		uModel[uk] = cur
	}
	for uk, agg := range uModel {
		if agg.denom <= 0 {
			delete(uModel, uk)
		}
	}

	type groupBucketKey struct {
		bucket   time.Time
		platform string
		groupID  int64
	}
	type userGroupRow struct {
		userID int64
		cr     int64
		denom  int64
		rate   float64
	}
	byGroup := make(map[groupBucketKey]map[int64]*userGroupRow)
	for uk, agg := range uModel {
		gk := groupBucketKey{bucket: uk.bucket, platform: uk.platform, groupID: uk.groupID}
		if byGroup[gk] == nil {
			byGroup[gk] = make(map[int64]*userGroupRow)
		}
		r := byGroup[gk][uk.userID]
		if r == nil {
			r = &userGroupRow{userID: uk.userID}
			byGroup[gk][uk.userID] = r
		}
		r.cr += agg.cr
		r.denom += agg.denom
	}

	type outlierKey struct {
		bucket   time.Time
		platform string
		groupID  int64
		userID   int64
	}
	outliers := make(map[outlierKey]bool)
	for gk, usersMap := range byGroup {
		if len(usersMap) < 4 {
			continue
		}
		rows := make([]userGroupRow, 0, len(usersMap))
		rates := make([]float64, 0, len(usersMap))
		for _, r := range usersMap {
			if r.denom > 0 {
				r.rate = float64(r.cr) / float64(r.denom)
			}
			rows = append(rows, *r)
			rates = append(rates, r.rate)
		}
		sort.Float64s(rates)
		q3 := pgPercentileCont(rates, 0.75)
		if q3 < 0.50 {
			continue
		}
		med := pgPercentileCont(rates, 0.50)
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].rate != rows[j].rate {
				return rows[i].rate < rows[j].rate
			}
			if rows[i].denom != rows[j].denom {
				return rows[i].denom > rows[j].denom
			}
			return rows[i].userID < rows[j].userID
		})
		capOutliers := int(math.Floor(float64(len(rows)) * 0.40))
		if capOutliers < 1 {
			capOutliers = 1
		}
		for idx, r := range rows {
			rn := idx + 1
			if r.rate < q3-0.35 && r.rate < med-0.15 && rn <= capOutliers {
				outliers[outlierKey{bucket: gk.bucket, platform: gk.platform, groupID: gk.groupID, userID: r.userID}] = true
			}
		}
	}

	outliersM := make(map[cmv2MetricKey]uModelAgg)
	for uk, agg := range uModel {
		if !outliers[outlierKey{bucket: uk.bucket, platform: uk.platform, groupID: uk.groupID, userID: uk.userID}] {
			continue
		}
		mk := cmv2MetricKey{bucket: uk.bucket, platform: uk.platform, groupID: uk.groupID, model: uk.model}
		cur := outliersM[mk]
		cur.cr += agg.cr
		cur.denom += agg.denom
		outliersM[mk] = cur
	}

	for mk, rm := range rawM {
		om := outliersM[mk]
		rawTotal := rm.input + rm.cacheCreation + rm.cacheRead
		filteredTotal := rawTotal - om.denom
		if filteredTotal < 0 {
			filteredTotal = 0
		}
		filteredRead := rm.cacheRead - om.cr
		if filteredRead < 0 {
			filteredRead = 0
		}
		if filteredRead > filteredTotal {
			filteredRead = filteredTotal
		}
		rm.cacheFilteredRead = filteredRead
		rm.cacheFilteredTotal = filteredTotal
		dst.metrics[mk] = rm
	}

	// 3. latency_histograms_rollup
	for k := range dst.hists {
		if inBounds(k.bucket) {
			delete(dst.hists, k)
		}
	}
	for k, cnt := range src.hists {
		if !inBounds(k.bucket) {
			continue
		}
		dk := k
		dk.bucket = cmv2DateBinUTC(k.bucket, seconds)
		dst.hists[dk] += cnt
	}

	// 4. error_metrics_rollup
	for k := range dst.errs {
		if inBounds(k.bucket) {
			delete(dst.errs, k)
		}
	}
	for k, cnt := range src.errs {
		if !inBounds(k.bucket) {
			continue
		}
		dk := k
		dk.bucket = cmv2DateBinUTC(k.bucket, seconds)
		dst.errs[dk] += cnt
	}
}

func dropCMV2TierRange(dst *cmv2TierState, seconds int, start, end time.Time) {
	size := time.Duration(seconds) * time.Second
	first := start.Truncate(size)
	if first.Before(start) {
		first = first.Add(size)
	}
	if !first.Before(end) {
		return
	}
	inRange := func(t time.Time) bool {
		return !t.Before(start) && t.Before(end)
	}
	for k := range dst.metrics {
		if inRange(k.bucket) {
			delete(dst.metrics, k)
		}
	}
	for k := range dst.users {
		if inRange(k.bucket) {
			delete(dst.users, k)
		}
	}
	for k := range dst.hists {
		if inRange(k.bucket) {
			delete(dst.hists, k)
		}
	}
	for k := range dst.errs {
		if inRange(k.bucket) {
			delete(dst.errs, k)
		}
	}
}

func recomputeCMV2Model(facts1m *cmv2TierState, rollups map[int]*cmv2TierState, start, end, now time.Time, cascade, rebuildBoundaryAligned bool) {
	for _, tier := range channelMonitorV2FixedRollupTiers {
		if tier.seconds >= 43200 && shouldSkipFixedRollup(start, end, now, tier.seconds, rebuildBoundaryAligned) {
			dropCMV2TierRange(rollups[tier.seconds], tier.seconds, start, end)
			continue
		}
		src := facts1m
		if cascade && tier.parentSeconds > 0 {
			src = rollups[tier.parentSeconds]
		}
		aggregateCMV2Tier(src, rollups[tier.seconds], tier.seconds, start, end)
	}
}

func newCMV2RollupMap() map[int]*cmv2TierState {
	return map[int]*cmv2TierState{
		300:   newCMV2TierState(),
		3600:  newCMV2TierState(),
		43200: newCMV2TierState(),
		86400: newCMV2TierState(),
	}
}

func assertCMV2RollupsEqual(t *testing.T, want, got map[int]*cmv2TierState, label string) {
	t.Helper()
	for _, tier := range channelMonitorV2FixedRollupTiers {
		require.Equal(t, want[tier.seconds].users, got[tier.seconds].users, "%s: user_metrics_rollup %ds", label, tier.seconds)
		require.Equal(t, want[tier.seconds].metrics, got[tier.seconds].metrics, "%s: metrics_rollup %ds", label, tier.seconds)
		require.Equal(t, want[tier.seconds].hists, got[tier.seconds].hists, "%s: histograms_rollup %ds", label, tier.seconds)
		require.Equal(t, want[tier.seconds].errs, got[tier.seconds].errs, "%s: error_metrics_rollup %ds", label, tier.seconds)
	}
}

func syncCMV2FactsWindow(source, facts1m *cmv2TierState, start, end time.Time) {
	inWin := func(t time.Time) bool {
		return !t.Before(start) && t.Before(end)
	}
	for k := range facts1m.metrics {
		if inWin(k.bucket) {
			delete(facts1m.metrics, k)
		}
	}
	for k, v := range source.metrics {
		if inWin(k.bucket) {
			facts1m.metrics[k] = v
		}
	}
	for k := range facts1m.users {
		if inWin(k.bucket) {
			delete(facts1m.users, k)
		}
	}
	for k, v := range source.users {
		if inWin(k.bucket) {
			facts1m.users[k] = v
		}
	}
	for k := range facts1m.hists {
		if inWin(k.bucket) {
			delete(facts1m.hists, k)
		}
	}
	for k, v := range source.hists {
		if inWin(k.bucket) {
			facts1m.hists[k] = v
		}
	}
	for k := range facts1m.errs {
		if inWin(k.bucket) {
			delete(facts1m.errs, k)
		}
	}
	for k, v := range source.errs {
		if inWin(k.bucket) {
			facts1m.errs[k] = v
		}
	}
}

func TestChannelMonitorV2CascadeMathematicalEquivalence(t *testing.T) {
	t.Run("cross_bucket_outlier_emergence_recovery_group0_and_null_user", func(t *testing.T) {
		day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		facts := newCMV2TierState()

		addSample := func(ts time.Time, platform string, groupID int64, model string, userID int64, input, cc, cr int64) {
			mk := cmv2MetricKey{bucket: ts, platform: platform, groupID: groupID, model: model}
			mv := facts.metrics[mk]
			mv.success++
			mv.input += input
			mv.cacheCreation += cc
			mv.cacheRead += cr
			mv.ttftSum += 250
			mv.ttftCount++
			mv.durationSum += 1200
			mv.durationCount++
			facts.metrics[mk] = mv

			if userID > 0 {
				uk := cmv2UserMetricKey{bucket: ts, platform: platform, groupID: groupID, model: model, userID: userID}
				uv := facts.users[uk]
				uv.success++
				uv.input += input
				uv.cacheCreation += cc
				uv.cacheRead += cr
				uv.ttftSum += 250
				uv.ttftCount++
				uv.durationSum += 1200
				uv.durationCount++
				facts.users[uk] = uv
			}
			facts.hists[cmv2HistKey{bucket: ts, platform: platform, groupID: groupID, model: model, userID: 0, metric: "ttft", upperBound: 250}]++
			if userID > 0 {
				facts.hists[cmv2HistKey{bucket: ts, platform: platform, groupID: groupID, model: model, userID: userID, metric: "ttft", upperBound: 250}]++
			}
		}

		// Hour 10:00 — 3 healthy users in 10:00 (5m), 1 bad 0%-cache user in 10:05 (5m).
		// Neither 5m bucket reaches 4 active users, so 300s excludes NO outliers;
		// 3600s sees all 4 users and MUST exclude user 4 from cache_filtered_*.
		addSample(day.Add(10*time.Hour+1*time.Minute), "anthropic", 10, "claude-sonnet-4", 1, 1000, 0, 9000)
		addSample(day.Add(10*time.Hour+2*time.Minute), "anthropic", 10, "claude-sonnet-4", 2, 1000, 0, 9000)
		addSample(day.Add(10*time.Hour+3*time.Minute), "anthropic", 10, "claude-opus-4", 3, 1000, 0, 9000)
		addSample(day.Add(10*time.Hour+6*time.Minute), "anthropic", 10, "claude-sonnet-4", 4, 10000, 0, 0)

		// Hour 11:00 — user 4 is a 0% outlier in 11:00 (5m) alongside 3 healthy users,
		// then achieves 99% cache in 11:05 (5m), recovering to 90% over the full hour.
		addSample(day.Add(11*time.Hour+1*time.Minute), "anthropic", 10, "claude-sonnet-4", 1, 1000, 0, 9000)
		addSample(day.Add(11*time.Hour+1*time.Minute), "anthropic", 10, "claude-sonnet-4", 2, 1000, 0, 9000)
		addSample(day.Add(11*time.Hour+1*time.Minute), "anthropic", 10, "claude-sonnet-4", 3, 1000, 0, 9000)
		addSample(day.Add(11*time.Hour+2*time.Minute), "anthropic", 10, "claude-sonnet-4", 4, 10000, 0, 0)
		addSample(day.Add(11*time.Hour+6*time.Minute), "anthropic", 10, "claude-sonnet-4", 4, 1000, 0, 99000)

		// group_id = 0 and user_id IS NULL (0 here) rows + error-only row.
		addSample(day.Add(10*time.Hour+4*time.Minute), "openai", 0, "gpt-5", 1, 5000, 0, 5000)
		addSample(day.Add(10*time.Hour+4*time.Minute), "anthropic", 10, "claude-sonnet-4", 0, 2000, 0, 8000)
		errKey := cmv2MetricKey{bucket: day.Add(10*time.Hour + 7*time.Minute), platform: "anthropic", groupID: 10, model: "claude-haiku"}
		facts.metrics[errKey] = cmv2MetricVal{errors: 3, upstreamAffected: 2, upstreamAttempts: 4}
		facts.errs[cmv2ErrKey{bucket: errKey.bucket, platform: "anthropic", groupID: 10, model: "claude-haiku", errorCategory: "timeout", taxonomyVersion: 1}] = 3

		flat := newCMV2RollupMap()
		casc := newCMV2RollupMap()
		// Window crosses midnight so 300, 3600, 43200, and 86400 all compute.
		start, end := day.Add(10*time.Hour), day.Add(25*time.Hour)
		recomputeCMV2Model(facts, flat, start, end, day.Add(48*time.Hour), false, false)
		recomputeCMV2Model(facts, casc, start, end, day.Add(48*time.Hour), true, false)
		assertCMV2RollupsEqual(t, flat, casc, "tricky_outliers")

		// Explicitly assert the emergence/recovery behaviors on the cascaded 3600s tier.
		h10 := casc[3600].metrics[cmv2MetricKey{bucket: day.Add(10 * time.Hour), platform: "anthropic", groupID: 10, model: "claude-sonnet-4"}]
		require.Equal(t, int64(26000), h10.cacheRead, "raw cache_read_tokens stays untouched")
		require.Equal(t, int64(26000), h10.cacheFilteredRead, "outlier user 4 had 0 cache_read")
		require.Equal(t, int64(30000), h10.cacheFilteredTotal, "outlier user 4's 10000 denom excluded at 3600s despite 0 exclusions at 300s")

		h11 := casc[3600].metrics[cmv2MetricKey{bucket: day.Add(11 * time.Hour), platform: "anthropic", groupID: 10, model: "claude-sonnet-4"}]
		require.Equal(t, int64(126000), h11.cacheFilteredRead, "user 4 recovered over 11:00 hour so none excluded at 3600s")
		require.Equal(t, int64(140000), h11.cacheFilteredTotal)
	})

	t.Run("dropped_43200_does_not_corrupt_86400_because_86400_reads_3600", func(t *testing.T) {
		day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		source := newCMV2TierState()
		for h := 0; h < 24; h++ {
			ts := day.Add(time.Duration(h)*time.Hour + 15*time.Minute)
			source.metrics[cmv2MetricKey{bucket: ts, platform: "anthropic", groupID: 1, model: "claude-sonnet-4"}] = cmv2MetricVal{
				success: 10, input: 1000, cacheRead: 9000,
			}
			source.users[cmv2UserMetricKey{bucket: ts, platform: "anthropic", groupID: 1, model: "claude-sonnet-4", userID: 1}] = cmv2UserMetricVal{
				success: 10, input: 1000, cacheRead: 9000,
			}
		}

		facts := newCMV2TierState()
		flat := newCMV2RollupMap()
		casc := newCMV2RollupMap()

		// Process morning [00:00, 12:00) on the live path: sameFixedRollupBucket=true
		// for 43200 and 86400, so 43200 at 00:00 is DROPPED while 3600 for 00:00..11:00 is built.
		syncCMV2FactsWindow(source, facts, day, day.Add(12*time.Hour))
		recomputeCMV2Model(facts, flat, day, day.Add(12*time.Hour), day.Add(12*time.Hour), false, false)
		recomputeCMV2Model(facts, casc, day, day.Add(12*time.Hour), day.Add(12*time.Hour), true, false)
		require.Empty(t, casc[43200].metrics, "43200 morning bucket dropped while in-progress")
		require.Len(t, casc[3600].metrics, 12)

		// Process afternoon+midnight crossing [12:00, 24:01): 43200 covers [12:00, 36:00)
		// (still no 43200 at 00:00!), while 86400 covers [00:00, 48:00) and MUST capture all 24h via 3600!
		syncCMV2FactsWindow(source, facts, day.Add(12*time.Hour), day.Add(24*time.Hour+time.Minute))
		recomputeCMV2Model(facts, flat, day.Add(12*time.Hour), day.Add(24*time.Hour+time.Minute), day.Add(24*time.Hour+time.Minute), false, false)
		recomputeCMV2Model(facts, casc, day.Add(12*time.Hour), day.Add(24*time.Hour+time.Minute), day.Add(24*time.Hour+time.Minute), true, false)
		assertCMV2RollupsEqual(t, flat, casc, "midnight_after_dropped_43200")

		d0 := casc[86400].metrics[cmv2MetricKey{bucket: day, platform: "anthropic", groupID: 1, model: "claude-sonnet-4"}]
		require.Equal(t, int64(240), d0.success, "86400 must include all 24 hours even when morning 43200 was never materialized")
	})

	t.Run("mid_hour_upgrade_from_flat_to_cascade_and_48h_backfill_live_ticks", func(t *testing.T) {
		rng := rand.New(rand.NewSource(20261205))
		day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		platforms := []string{"anthropic", "openai"}
		models := []string{"claude-sonnet-4", "claude-opus-4", "gpt-5"}
		bounds := []int32{100, 500, 2000, 10000}
		errCats := []string{"timeout", "rate_or_capacity", "upstream_5xx"}

		// source mirrors usage_logs + ops_error_logs; facts1m mirrors *_1m tables,
		// populated strictly per [start, end) inside each RecomputeRange/RecomputeLiveRange tx.
		source := newCMV2TierState()
		populateMinute := func(dst *cmv2TierState, ts time.Time, n int) {
			for range n {
				p := platforms[rng.Intn(len(platforms))]
				g := int64(rng.Intn(3)) // 0, 1, 2
				m := models[rng.Intn(len(models))]
				uid := int64(rng.Intn(7)) // 0 = null user, 1..6 = real users
				inTok := int64(1000 + rng.Intn(9000))
				ccTok := int64(rng.Intn(4000))
				crTok := int64(0)
				if uid != 1 { // user 1 frequently has 0% cache to trigger outlier filter
					crTok = int64(10000 + rng.Intn(30000))
				}
				mk := cmv2MetricKey{bucket: ts, platform: p, groupID: g, model: m}
				mv := dst.metrics[mk]
				mv.success++
				mv.input += inTok
				mv.output += 500
				mv.cacheCreation += ccTok
				mv.cacheRead += crTok
				mv.ttftSum += 300
				mv.ttftCount++
				mv.durationSum += 1500
				mv.durationCount++
				dst.metrics[mk] = mv

				if uid > 0 {
					uk := cmv2UserMetricKey{bucket: ts, platform: p, groupID: g, model: m, userID: uid}
					uv := dst.users[uk]
					uv.success++
					uv.input += inTok
					uv.output += 500
					uv.cacheCreation += ccTok
					uv.cacheRead += crTok
					uv.ttftSum += 300
					uv.ttftCount++
					uv.durationSum += 1500
					uv.durationCount++
					dst.users[uk] = uv
				}
				b := bounds[rng.Intn(len(bounds))]
				dst.hists[cmv2HistKey{bucket: ts, platform: p, groupID: g, model: m, userID: 0, metric: "ttft", upperBound: b}]++
				if uid > 0 {
					dst.hists[cmv2HistKey{bucket: ts, platform: p, groupID: g, model: m, userID: uid, metric: "ttft", upperBound: b}]++
				}
				if rng.Intn(5) == 0 {
					mv = dst.metrics[mk]
					mv.errors++
					mv.upstreamAffected++
					mv.upstreamAttempts += 2
					dst.metrics[mk] = mv
					cat := errCats[rng.Intn(len(errCats))]
					dst.errs[cmv2ErrKey{bucket: ts, platform: p, groupID: g, model: m, errorCategory: cat, taxonomyVersion: 1}]++
				}
			}
		}

		wipeMinute := func(dst *cmv2TierState, ts time.Time) {
			for k := range dst.metrics {
				if k.bucket.Equal(ts) {
					delete(dst.metrics, k)
				}
			}
			for k := range dst.users {
				if k.bucket.Equal(ts) {
					delete(dst.users, k)
				}
			}
			for k := range dst.hists {
				if k.bucket.Equal(ts) {
					delete(dst.hists, k)
				}
			}
			for k := range dst.errs {
				if k.bucket.Equal(ts) {
					delete(dst.errs, k)
				}
			}
		}

		// Seed 48h of raw source logs at 5-minute intervals + dense boundary minutes.
		for m := 0; m < 48*60; m++ {
			if m%5 == 0 || m%60 == 59 || m%60 == 0 || m%60 == 1 {
				populateMinute(source, day.Add(time.Duration(m)*time.Minute), 4+rng.Intn(5))
			}
		}

		facts1m := newCMV2TierState()
		flat := newCMV2RollupMap()
		casc := newCMV2RollupMap()

		// Out-of-order backfill chunks covering awkward shapes across the 48h range.
		// Chunks 0..1 run on the legacy flat engine on BOTH sides to simulate an existing
		// production DB before upgrading to cascading mid-stream at chunk 2.
		chunks := [][2]time.Time{
			{day.Add(46*time.Hour + 17*time.Minute), day.Add(47*time.Hour + 32*time.Minute)}, // mid-hour bootstrap (flat pre-upgrade)
			{day.Add(42 * time.Hour), day.Add(46*time.Hour + 17*time.Minute)},                // flat pre-upgrade
			{day.Add(36 * time.Hour), day.Add(42 * time.Hour)},                               // cascade takes over!
			{day.Add(24 * time.Hour), day.Add(36 * time.Hour)},
			{day.Add(23*time.Hour + 50*time.Minute), day.Add(24*time.Hour + 10*time.Minute)}, // straddles midnight mid-hour
			{day.Add(12 * time.Hour), day.Add(24 * time.Hour)},
			{day.Add(0), day.Add(12 * time.Hour)},
			{day.Add(11*time.Hour + 55*time.Minute), day.Add(12*time.Hour + 5*time.Minute)}, // straddles noon
			{day.Add(23 * time.Hour), day.Add(25 * time.Hour)},
		}
		backfillNow := day.Add(72 * time.Hour)
		for i, c := range chunks {
			syncCMV2FactsWindow(source, facts1m, c[0], c[1])
			recomputeCMV2Model(facts1m, flat, c[0], c[1], backfillNow, false, true)
			recomputeCMV2Model(facts1m, casc, c[0], c[1], backfillNow, i >= 2, true)
			assertCMV2RollupsEqual(t, flat, casc, fmt.Sprintf("backfill_chunk_%d", i))
		}

		// Simulate 160 consecutive 1m live ticks starting mid-hour (47:32) and crossing
		// 5m, 1h, 12h, and 24h boundaries, including late writes and full-minute deletions.
		liveBase := day.Add(47*time.Hour + 32*time.Minute)
		for tick := 1; tick <= 160; tick++ {
			now := liveBase.Add(time.Duration(tick) * time.Minute)
			populateMinute(source, now.Add(-time.Minute), 3+rng.Intn(4))
			if tick%7 == 0 {
				populateMinute(source, now.Add(-2*time.Minute), 2)
			}
			if tick%19 == 0 {
				wipeMinute(source, now.Add(-time.Minute))
			}
			start, end := now.Add(-2*time.Minute), now
			syncCMV2FactsWindow(source, facts1m, start, end)
			recomputeCMV2Model(facts1m, flat, start, end, now, false, false)
			recomputeCMV2Model(facts1m, casc, start, end, now, true, false)
			if tick%10 == 0 || tick == 160 {
				assertCMV2RollupsEqual(t, flat, casc, fmt.Sprintf("live_tick_%d", tick))
			}
		}
	})
}
