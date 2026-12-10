package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
)

// withReadOnlySnapshot runs fn against a repository pinned to a single
// REPEATABLE READ READ ONLY transaction when backed by *sql.DB, ensuring
// coverage checks, rollup reads, and raw edge queries observe the exact same
// MVCC snapshot. If r.sql is already a transaction or non-*sql.DB executor,
// fn runs directly against r without opening a nested transaction.
func (r *usageLogRepository) withReadOnlySnapshot(ctx context.Context, fn func(snap *usageLogRepository) error) error {
	if r == nil {
		return fn(nil)
	}
	db, ok := r.sql.(*sql.DB)
	if !ok {
		return fn(r)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	snap := &usageLogRepository{
		client: r.client,
		sql:    tx,
		clock:  r.clock,
	}
	snap.rollupReadEnabled.Store(r.rollupReadEnabled.Load())
	snap.rollupStalenessNanos.Store(r.rollupStalenessNanos.Load())
	return fn(snap)
}

const (
	rollupCoverageColDimension     = "computed_at"
	rollupCoverageColAPIKey        = "api_key_computed_at"
	rollupCoverageColAPIKeyModel   = "api_key_model_computed_at"
	rollupCoverageColAccount       = "account_computed_at"
	rollupCoverageColAccountDaily  = "account_daily_computed_at"
	rollupCoverageColAccountDim    = "account_dim_computed_at"
	rollupCoverageColAccountDimExt = "account_dim_ext_computed_at"
	rollupCoverageColGroupDim      = "group_dim_computed_at"
	rollupCoverageColSubsite       = "subsite_computed_at"

	defaultRollupMaxMissingHours = 6
)

func validRollupCoverageColumn(col string) (string, bool) {
	switch col {
	case rollupCoverageColDimension:
		return rollupCoverageColDimension, true
	case rollupCoverageColAPIKey:
		return rollupCoverageColAPIKey, true
	case rollupCoverageColAPIKeyModel:
		return rollupCoverageColAPIKeyModel, true
	case rollupCoverageColAccount:
		return rollupCoverageColAccount, true
	case rollupCoverageColAccountDaily:
		return rollupCoverageColAccountDaily, true
	case rollupCoverageColAccountDim:
		return rollupCoverageColAccountDim, true
	case rollupCoverageColAccountDimExt:
		return rollupCoverageColAccountDimExt, true
	case rollupCoverageColGroupDim:
		return rollupCoverageColGroupDim, true
	case rollupCoverageColSubsite:
		return rollupCoverageColSubsite, true
	default:
		return "", false
	}
}

func isMissingRelationOrColumnError(err error) bool {
	if err == nil {
		return false
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && (pqErr.Code == "42P01" || pqErr.Code == "42703") {
		return true
	}
	if isMissingRelationError(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "undefined column") || strings.Contains(msg, "no such column")
}

func isInsufficientPrivilegeError(err error) bool {
	if err == nil {
		return false
	}
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "42501"
}

// The reader is intentionally optional. Services type-assert these methods so
// existing repository test doubles and alternate storage implementations keep
// compiling without adopting the rollup schema.
type dashboardRollupMetric struct {
	BucketStart     time.Time
	DimensionKey    string
	UserID          int64
	GroupID         int64
	EndpointType    string
	Requests        int64
	InputTokens     int64
	OutputTokens    int64
	CacheCreation   int64
	CacheRead       int64
	Cost            float64
	ActualCost      float64
	AccountCost     float64
	DurationCount   int64
	TotalDurationMs int64
}

func (r *usageLogRepository) SetDashboardRollupReadEnabled(enabled bool) {
	if r != nil {
		r.rollupReadEnabled.Store(enabled)
	}
}

func (r *usageLogRepository) SetDashboardRollupStaleness(value time.Duration) {
	if r == nil || value <= 0 {
		return
	}
	r.rollupStalenessNanos.Store(int64(value))
}

// rollupWindow is how one requested range [start, end) is answered when the
// hourly rollups can be read. The rollups hold whole hours in the aggregation
// time zone, so a range that does not start on an hour boundary is split in
// three: [start, from) is the part of the first hour before the next boundary
// and [cutoff, to) is the open hour. Both are read from usage_logs by the very
// query the caller runs for a whole range; [from, cutoff) minus missingHours
// are covered closed whole hours read from the rollups, while missingHours are
// patched from usage_logs via rawRanges/rawRangesForEnd.
type rollupWindow struct {
	start, from, cutoff, to time.Time
	missingHours            []time.Time
}

type timeRange struct{ start, end time.Time }

// hourlyExclusionFilter builds an optional SQL predicate excluding uncovered
// closed hours inside [w.from, w.cutoff) so stale hourly rows can never be
// double-counted when missingHours are merged from raw usage_logs.
func (w rollupWindow) hourlyExclusionFilter(colExpr string, nextArgIdx int) (string, any, bool) {
	if len(w.missingHours) == 0 {
		return "", nil, false
	}
	return fmt.Sprintf(" AND NOT (%s = ANY($%d::timestamptz[]))", colExpr, nextArgIdx), pq.Array(w.missingHours), true
}

// coveredRanges partitions [w.from, w.cutoff) into contiguous covered sub-ranges
// strictly excluding every 1-hour hole in w.missingHours.
func (w rollupWindow) coveredRanges() []timeRange {
	if !w.cutoff.After(w.from) {
		return nil
	}
	if len(w.missingHours) == 0 {
		return []timeRange{{start: w.from, end: w.cutoff}}
	}
	ranges := make([]timeRange, 0, len(w.missingHours)+1)
	cursor := w.from
	for _, hole := range w.missingHours {
		if hole.Before(w.from) || !hole.Before(w.cutoff) {
			continue
		}
		if hole.After(cursor) {
			ranges = append(ranges, timeRange{start: cursor, end: hole})
		}
		next := hole.Add(time.Hour)
		if next.After(cursor) {
			cursor = next
		}
	}
	if w.cutoff.After(cursor) {
		ranges = append(ranges, timeRange{start: cursor, end: w.cutoff})
	}
	return ranges
}

type dailyDateRange struct {
	startDate string
	endDate   string
}

type coveredDailyHourlyMultiSplit struct {
	dailyRanges  []dailyDateRange
	hourlyRanges []timeRange
}

// coveredDailyHourlySplit promotes ONLY complete, hole-free local calendar days
// inside w.coveredRanges() to daily rollups and leaves partial days (including
// covered hours on any day containing a missing hole) on the hourly rollup path.
func (w rollupWindow) coveredDailyHourlySplit() coveredDailyHourlyMultiSplit {
	covered := w.coveredRanges()
	if len(covered) == 0 {
		return coveredDailyHourlyMultiSplit{}
	}
	out := coveredDailyHourlyMultiSplit{
		dailyRanges:  make([]dailyDateRange, 0, len(covered)),
		hourlyRanges: make([]timeRange, 0, len(covered)*2),
	}
	for _, rg := range covered {
		part := splitCoveredDailyAndHourly(rg.start, rg.end)
		if part.hasDaily {
			out.dailyRanges = append(out.dailyRanges, dailyDateRange{
				startDate: part.dailyStartDate,
				endDate:   part.dailyEndDate,
			})
		}
		out.hourlyRanges = append(out.hourlyRanges, part.hourlyRanges...)
	}
	return out
}

func coalesceRawTimeRanges(ranges []timeRange) []timeRange {
	if len(ranges) <= 1 {
		return ranges
	}
	out := make([]timeRange, 0, len(ranges))
	cur := ranges[0]
	for _, next := range ranges[1:] {
		if !cur.end.IsZero() && next.start.Equal(cur.end) {
			cur.end = next.end
			continue
		}
		out = append(out, cur)
		cur = next
	}
	out = append(out, cur)
	return out
}

// rawRanges are the parts of the window that still come from usage_logs,
// oldest first: head [start, from), any missing closed hours, and tail [cutoff, to).
func (w rollupWindow) rawRanges() []timeRange {
	ranges := make([]timeRange, 0, 2+len(w.missingHours))
	if w.from.After(w.start) {
		ranges = append(ranges, timeRange{w.start, w.from})
	}
	for _, hole := range w.missingHours {
		if !hole.Before(w.from) && hole.Before(w.cutoff) {
			holeEnd := hole.Add(time.Hour)
			if holeEnd.After(w.cutoff) {
				holeEnd = w.cutoff
			}
			ranges = append(ranges, timeRange{start: hole, end: holeEnd})
		}
	}
	if w.to.After(w.cutoff) {
		ranges = append(ranges, timeRange{w.cutoff, w.to})
	}
	return coalesceRawTimeRanges(ranges)
}

// rawRangesForEnd returns the raw usage_logs ranges needed to complement
// [w.from, w.cutoff) \ missingHours for a caller query covering [w.start, queryEnd).
// A zero queryEnd represents an open-ended tail (created_at >= w.cutoff) so
// live writes are never clipped.
func (w rollupWindow) rawRangesForEnd(queryEnd time.Time) []timeRange {
	ranges := make([]timeRange, 0, 2+len(w.missingHours))
	if w.from.After(w.start) {
		ranges = append(ranges, timeRange{start: w.start, end: w.from})
	}
	for _, hole := range w.missingHours {
		if !hole.Before(w.from) && hole.Before(w.cutoff) {
			holeEnd := hole.Add(time.Hour)
			if holeEnd.After(w.cutoff) {
				holeEnd = w.cutoff
			}
			ranges = append(ranges, timeRange{start: hole, end: holeEnd})
		}
	}
	if queryEnd.IsZero() {
		ranges = append(ranges, timeRange{start: w.cutoff})
	} else if queryEnd.UTC().After(w.cutoff) {
		ranges = append(ranges, timeRange{start: w.cutoff, end: queryEnd.UTC()})
	}
	return coalesceRawTimeRanges(ranges)
}

// intersectRollupWindows combines two coverage windows for the same query range
// (e.g. account hourly + account extended dims) by taking the common covered
// span and the union of missing hours, failing closed if the union exceeds maxMissing.
func intersectRollupWindows(a, b rollupWindow, maxMissing int) (rollupWindow, bool) {
	from := a.from
	if b.from.After(from) {
		from = b.from
	}
	cutoff := a.cutoff
	if b.cutoff.Before(cutoff) {
		cutoff = b.cutoff
	}
	if !cutoff.After(from) || isRepeatedLocalHour(from) || isRepeatedLocalHour(cutoff) {
		return rollupWindow{}, false
	}
	seen := make(map[int64]time.Time, len(a.missingHours)+len(b.missingHours))
	addMissing := func(list []time.Time) {
		for _, h := range list {
			if !h.Before(from) && h.Before(cutoff) {
				seen[h.Unix()] = h.UTC()
			}
		}
	}
	addMissing(a.missingHours)
	addMissing(b.missingHours)
	var missing []time.Time
	if len(seen) > 0 {
		if len(seen) > maxMissing {
			return rollupWindow{}, false
		}
		missing = make([]time.Time, 0, len(seen))
		for _, h := range seen {
			missing = append(missing, h)
		}
		sort.Slice(missing, func(i, j int) bool { return missing[i].Before(missing[j]) })
	}
	to := a.to
	if b.to.Before(to) {
		to = b.to
	}
	out := rollupWindow{
		start:        a.start,
		from:         from,
		cutoff:       cutoff,
		to:           to,
		missingHours: missing,
	}
	if len(out.coveredRanges()) == 0 {
		return rollupWindow{}, false
	}
	return out, true
}

type coveredDailyHourlySplit struct {
	hasDaily       bool
	dailyStartDate string
	dailyEndDate   string
	hourlyRanges   []timeRange
}

func exactLocalMidnight(y int, m time.Month, d int, loc *time.Location) (time.Time, bool) {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if t.Year() != y || t.Month() != m || t.Day() != d || t.Hour() != 0 || t.Minute() != 0 || t.Second() != 0 {
		return time.Time{}, false
	}
	return t, true
}

func civilDateAddDays(y int, m time.Month, d int, deltaDays int) (int, time.Month, int) {
	u := time.Date(y, m, d+deltaDays, 0, 0, 0, 0, time.UTC)
	return u.Year(), u.Month(), u.Day()
}

// splitCoveredDailyAndHourly partitions a proven-covered closed-hour window
// [from, cutoff) into complete local calendar days (eligible for daily rollups)
// and edge hourly slices (eligible for hourly rollups). A local day is only
// promoted to daily when every single hour of that local day (including 23h/25h
// DST days) falls inside [from, cutoff), every day boundary resolves to an exact
// local 00:00:00 midnight (avoiding midnight spring-forward rollbacks/loops in
// zones like America/Santiago and America/Sao_Paulo), and has no sub-hour DST
// transition.
func splitCoveredDailyAndHourly(from, cutoff time.Time) coveredDailyHourlySplit {
	if !cutoff.After(from) {
		return coveredDailyHourlySplit{}
	}
	hourlyFallback := coveredDailyHourlySplit{
		hourlyRanges: []timeRange{{start: from, end: cutoff}},
	}
	loc := timezone.Location()
	fromLocal := from.In(loc)
	cutoffLocal := cutoff.In(loc)

	startY, startM, startD := fromLocal.Year(), fromLocal.Month(), fromLocal.Day()
	dailyStart, ok := exactLocalMidnight(startY, startM, startD, loc)
	if !ok {
		return hourlyFallback
	}
	if dailyStart.Before(from) {
		startY, startM, startD = civilDateAddDays(startY, startM, startD, 1)
		dailyStart, ok = exactLocalMidnight(startY, startM, startD, loc)
		if !ok {
			return hourlyFallback
		}
	}

	endY, endM, endD := cutoffLocal.Year(), cutoffLocal.Month(), cutoffLocal.Day()
	dailyEnd, ok := exactLocalMidnight(endY, endM, endD, loc)
	if !ok {
		return hourlyFallback
	}
	if dailyEnd.After(cutoff) {
		endY, endM, endD = civilDateAddDays(endY, endM, endD, -1)
		dailyEnd, ok = exactLocalMidnight(endY, endM, endD, loc)
		if !ok {
			return hourlyFallback
		}
	}

	if dailyStart.Before(from) || dailyEnd.After(cutoff) || !dailyEnd.After(dailyStart) {
		return hourlyFallback
	}

	// Guard against midnight spring-forward DST transitions (e.g. America/Santiago,
	// America/Sao_Paulo) and sub-hour DST transitions (e.g. Australia/Lord_Howe)
	// where fixed 1-hour coverage series may not align with local midnight.
	curY, curM, curD := startY, startM, startD
	for d := dailyStart; d.Before(dailyEnd); {
		nextY, nextM, nextD := civilDateAddDays(curY, curM, curD, 1)
		next, ok := exactLocalMidnight(nextY, nextM, nextD, loc)
		if !ok || !next.After(d) {
			return hourlyFallback
		}
		_, offA := d.Zone()
		_, offB := next.Zone()
		if (offA-offB)%3600 != 0 {
			return hourlyFallback
		}
		curY, curM, curD = nextY, nextM, nextD
		d = next
	}

	hourly := make([]timeRange, 0, 2)
	if dailyStart.After(from) {
		hourly = append(hourly, timeRange{start: from, end: dailyStart.UTC()})
	}
	if cutoff.After(dailyEnd) {
		hourly = append(hourly, timeRange{start: dailyEnd.UTC(), end: cutoff})
	}
	return coveredDailyHourlySplit{
		hasDaily:       true,
		dailyStartDate: dailyStart.Format("2006-01-02"),
		dailyEndDate:   dailyEnd.Format("2006-01-02"),
		hourlyRanges:   hourly,
	}
}

// floorLocalHour rounds t down to the start of its hour in the aggregation
// time zone, which is how the rollup buckets are cut (date_trunc('hour', ts AT
// TIME ZONE tz)). Truncating the absolute time would put the boundaries of a
// half-hour zone half an hour off the buckets.
func floorLocalHour(t time.Time) time.Time {
	_, offset := t.In(timezone.Location()).Zone()
	shift := time.Duration(offset) * time.Second
	return t.Add(shift).Truncate(time.Hour).Add(-shift).UTC()
}

// ceilLocalHour is the first hour boundary at or after t.
func ceilLocalHour(t time.Time) time.Time {
	floor := floorLocalHour(t)
	if floor.Before(t) {
		floor = floor.Add(time.Hour)
	}
	return floor
}

// isRepeatedLocalHour reports whether t is a repeated (standard-time) occurrence
// of a DST fall-back hour in the aggregation timezone (including multi-hour
// fall-backs such as Antarctica/Troll's 2-hour transition). PostgreSQL maps
// repeated occurrences of the same wall-clock hour into one bucket_start, so
// splitting raw vs rollup right at that bucket would double-count rows.
func isRepeatedLocalHour(t time.Time) bool {
	loc := timezone.Location()
	cur := t.In(loc)
	for back := 1; back <= 3; back++ {
		prev := t.Add(-time.Duration(back) * time.Hour).In(loc)
		if cur.Year() == prev.Year() && cur.Month() == prev.Month() && cur.Day() == prev.Day() && cur.Hour() == prev.Hour() {
			return true
		}
	}
	return false
}

// hasSubHourOffsetShift reports whether the aggregation timezone undergoes a
// non-whole-hour UTC offset change (such as Australia/Lord_Howe's 30-minute DST
// transition) anywhere across [from, cutoff]. In those windows a fixed 1-hour
// generate_series grid drifts off local-hour bucket boundaries (e.g. :30 vs :00),
// which could misclassify valid buckets as holes and double-count raw patches.
func hasSubHourOffsetShift(from, cutoff time.Time) bool {
	if !cutoff.After(from) {
		return false
	}
	loc := timezone.Location()
	_, baseOff := from.In(loc).Zone()
	if _, endOff := cutoff.In(loc).Zone(); (endOff-baseOff)%3600 != 0 {
		return true
	}
	const step = 6 * time.Hour
	for cur := from.Add(step); cur.Before(cutoff); cur = cur.Add(step) {
		_, off := cur.In(loc).Zone()
		if (off-baseOff)%3600 != 0 {
			return true
		}
	}
	return false
}

func (r *usageLogRepository) rollupBounds(ctx context.Context, start, end time.Time) (rollupWindow, bool) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !end.After(start) {
		return rollupWindow{}, false
	}
	return r.computeHourlyRollupBounds(ctx, start, end)
}

func (r *usageLogRepository) computeHourlyRollupBounds(ctx context.Context, start, end time.Time) (rollupWindow, bool) {
	if r == nil || r.sql == nil || !end.After(start) {
		return rollupWindow{}, false
	}
	now := time.Now().UTC()
	effectiveEnd := end.UTC()
	if effectiveEnd.After(now) {
		effectiveEnd = now
	}
	// The first hour that can come from the rollups starts at or after start.
	// What lies before it (up to 59m59s of the first hour) is read from usage_logs.
	from := ceilLocalHour(start)
	rollupEnd := floorLocalHour(effectiveEnd)
	if !rollupEnd.After(from) {
		return rollupWindow{}, false
	}
	var watermark time.Time
	if err := scanSingleRow(ctx, r.sql, "SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1", nil, &watermark); err != nil {
		return rollupWindow{}, false
	}
	watermark = watermark.UTC()
	staleness := time.Duration(r.rollupStalenessNanos.Load())
	if staleness <= 0 {
		staleness = time.Minute
	}
	watermarkHour := floorLocalHour(watermark)
	// The open hour is read from usage_logs. A delayed refresh in that hour
	// does not change which earlier hours can be read from the rollups.
	if now.Sub(watermark) > staleness && !watermarkHour.Equal(floorLocalHour(now)) {
		return rollupWindow{}, false
	}
	var coverageStart time.Time
	if err := scanSingleRow(ctx, r.sql, "SELECT COALESCE(MIN(bucket_start), TIMESTAMPTZ 'epoch') FROM usage_dashboard_hourly", nil, &coverageStart); err != nil || coverageStart.Equal(time.Unix(0, 0).UTC()) {
		return rollupWindow{}, false
	}
	// When the requested range starts earlier than the first rolled-up hour (for
	// example a 30-day preset against 14 days of rollups), keep the covered suffix
	// on the rollup path and read only the uncovered prefix [start, from) from raw
	// usage_logs instead of discarding rollups for the entire window.
	coverageHour := ceilLocalHour(coverageStart.UTC())
	if from.Before(coverageHour) {
		if isRepeatedLocalHour(coverageHour) {
			return rollupWindow{}, false
		}
		from = coverageHour
	}
	// Keep the raw tail and the full-hour rollups disjoint at rollover.
	cutoff := watermarkHour
	if cutoff.After(rollupEnd) {
		cutoff = rollupEnd
	}
	if !cutoff.After(from) {
		return rollupWindow{}, false
	}
	return rollupWindow{start: start.UTC(), from: from, cutoff: cutoff, to: effectiveEnd}, true
}

// getDimensionCoverageWindow validates watermark freshness and proves that every
// closed local hour in [window.from, window.cutoff) has a non-NULL timestamp in
// usage_dashboard_hourly_dimension_coverage.<coverageColumn> (strict 0-hole
// contract for callers that read [window.from, window.cutoff) without filtering
// missingHours). It returns false (cleanly falling back to raw usage_logs) when
// rollups are disabled, the table or coverage column does not yet exist
// (42P01/42703), coverage is empty, or any hour in the range is missing.
func (r *usageLogRepository) getDimensionCoverageWindow(ctx context.Context, start, end time.Time, coverageColumn string) (rollupWindow, bool) {
	win, ok, _ := r.getDimensionCoverageWindowChecked(ctx, start, end, coverageColumn)
	return win, ok
}

// getDimensionCoverageWindowChecked validates watermark freshness and proves
// strict 0-hole coverage in usage_dashboard_hourly_dimension_coverage.<coverageColumn>,
// reporting txAborted=true when a SQL error (such as 42P01/42703) occurred inside
// a REPEATABLE READ snapshot transaction. Callers that do not exclude
// window.missingHours from their rollup SQL MUST use this strict variant.
func (r *usageLogRepository) getDimensionCoverageWindowChecked(ctx context.Context, start, end time.Time, coverageColumn string) (rollupWindow, bool, bool) {
	win, ok, txAborted, _ := r.getDimensionCoverageWindowDetailed(ctx, start, end, coverageColumn, 0)
	return win, ok, txAborted
}

// getDimensionCoverageWindowHoleTolerant validates watermark freshness and
// checks coverage with hole-tolerant partial coverage (up to
// defaultRollupMaxMissingHours, 6). Missing closed hours are returned in
// window.missingHours so hole-aware callers exclude them from rollup SQL (via
// hourlyExclusionFilter / coveredDailyHourlySplit) and merge them via
// window.rawRangesForEnd instead of discarding hundreds of covered rollup hours.
func (r *usageLogRepository) getDimensionCoverageWindowHoleTolerant(ctx context.Context, start, end time.Time, coverageColumn string) (rollupWindow, bool, bool) {
	win, ok, txAborted, _ := r.getDimensionCoverageWindowDetailed(ctx, start, end, coverageColumn, defaultRollupMaxMissingHours)
	return win, ok, txAborted
}

func (r *usageLogRepository) getDimensionCoverageWindowDetailed(ctx context.Context, start, end time.Time, coverageColumn string, maxMissing int) (rollupWindow, bool, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !end.After(start) {
		return rollupWindow{}, false, false, nil
	}
	col, ok := validRollupCoverageColumn(coverageColumn)
	if !ok {
		return rollupWindow{}, false, false, nil
	}
	now := r.dashboardNow().UTC()
	effectiveEnd := end.UTC()
	if effectiveEnd.After(now) {
		effectiveEnd = now
	}
	from := ceilLocalHour(start)
	rollupEnd := floorLocalHour(effectiveEnd)
	if !rollupEnd.After(from) {
		return rollupWindow{}, false, false, nil
	}
	var watermark time.Time
	if err := scanSingleRow(ctx, r.sql, "SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1", nil, &watermark); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return rollupWindow{}, false, false, nil
		}
		return rollupWindow{}, false, true, err
	}
	watermark = watermark.UTC()
	staleness := time.Duration(r.rollupStalenessNanos.Load())
	if staleness <= 0 {
		staleness = time.Minute
	}
	watermarkHour := floorLocalHour(watermark)
	if now.Sub(watermark) > staleness && !watermarkHour.Equal(floorLocalHour(now)) {
		return rollupWindow{}, false, false, nil
	}
	cutoff := watermarkHour
	if cutoff.After(rollupEnd) {
		cutoff = rollupEnd
	}
	if !cutoff.After(from) {
		return rollupWindow{}, false, false, nil
	}

	var coverageStart time.Time
	minQuery := fmt.Sprintf("SELECT COALESCE(MIN(bucket_start), TIMESTAMPTZ 'epoch') FROM usage_dashboard_hourly_dimension_coverage WHERE %s IS NOT NULL", col)
	if err := scanSingleRow(ctx, r.sql, minQuery, nil, &coverageStart); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return rollupWindow{}, false, false, nil
		}
		return rollupWindow{}, false, true, err
	}
	if coverageStart.Equal(time.Unix(0, 0).UTC()) {
		return rollupWindow{}, false, false, nil
	}
	coverageHour := ceilLocalHour(coverageStart.UTC())
	if from.Before(coverageHour) {
		from = coverageHour
	}
	if !cutoff.After(from) || isRepeatedLocalHour(from) || isRepeatedLocalHour(cutoff) || hasSubHourOffsetShift(from, cutoff) {
		return rollupWindow{}, false, false, nil
	}

	if maxMissing <= 0 {
		completeQuery := fmt.Sprintf(`
			SELECT NOT EXISTS (
				SELECT 1
				FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
				WHERE NOT EXISTS (
					SELECT 1
					FROM usage_dashboard_hourly_dimension_coverage c
					WHERE c.bucket_start = hours.bucket_start
					  AND c.%s IS NOT NULL
				)
			)`, col)
		var complete bool
		if err := scanSingleRow(ctx, r.sql, completeQuery, []any{from, cutoff}, &complete); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return rollupWindow{}, false, false, nil
			}
			return rollupWindow{}, false, true, err
		}
		if !complete {
			return rollupWindow{}, false, false, nil
		}
		return rollupWindow{start: start.UTC(), from: from, cutoff: cutoff, to: effectiveEnd}, true, false, nil
	}

	missingQuery := fmt.Sprintf(`
		SELECT hours.bucket_start
		FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
		WHERE NOT EXISTS (
			SELECT 1
			FROM usage_dashboard_hourly_dimension_coverage c
			WHERE c.bucket_start = hours.bucket_start
			  AND c.%s IS NOT NULL
		)
		ORDER BY hours.bucket_start ASC
		LIMIT $3`, col)
	rows, err := r.sql.QueryContext(ctx, missingQuery, from, cutoff, maxMissing+1)
	if err != nil {
		return rollupWindow{}, false, true, err
	}
	var missing []time.Time
	for rows.Next() {
		var bucketStart time.Time
		if scanErr := rows.Scan(&bucketStart); scanErr != nil {
			_ = rows.Close()
			return rollupWindow{}, false, true, scanErr
		}
		missing = append(missing, bucketStart.UTC())
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return rollupWindow{}, false, true, rowsErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return rollupWindow{}, false, true, closeErr
	}
	if len(missing) > maxMissing {
		return rollupWindow{}, false, false, nil
	}
	for _, hole := range missing {
		if isRepeatedLocalHour(hole) || isRepeatedLocalHour(hole.Add(time.Hour)) {
			return rollupWindow{}, false, false, nil
		}
	}
	win := rollupWindow{
		start:        start.UTC(),
		from:         from,
		cutoff:       cutoff,
		to:           effectiveEnd,
		missingHours: missing,
	}
	if len(win.coveredRanges()) == 0 {
		return rollupWindow{}, false, false, nil
	}
	return win, true, false, nil
}

// rollupBoundsForDimension additionally proves that every processed hour in
// the rollup part of the range has a row for the selected dimension. This keeps
// partial backfills and failed bucket writes on the raw-query path instead of
// silently returning incomplete aggregates. The raw head is not part of that
// proof: it never reads the rollups.
func (r *usageLogRepository) rollupBoundsForDimension(ctx context.Context, start, end time.Time, dimensionType string, userID int64) (rollupWindow, bool) {
	window, ok := r.rollupBounds(ctx, start, end)
	if !ok {
		return rollupWindow{}, false
	}

	expected := `
		SELECT bucket_start
		FROM usage_dashboard_hourly
		WHERE bucket_start >= $1 AND bucket_start < $2 AND total_requests > 0
	`
	args := []any{window.from, window.cutoff, dimensionType}
	if userID > 0 {
		expected = `
			SELECT bucket_start
			FROM usage_dashboard_hourly_dimensions
			WHERE dimension_type = 'user' AND user_id = $4
			  AND bucket_start >= $1 AND bucket_start < $2
		`
		args = append(args, userID)
	}
	query := fmt.Sprintf(`
		SELECT (
			NOT EXISTS (
				SELECT 1
				FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
				WHERE NOT EXISTS (
					SELECT 1 FROM usage_dashboard_hourly_dimension_coverage c
					WHERE c.bucket_start = hours.bucket_start
				)
			)
			AND NOT EXISTS (
				SELECT 1
				FROM (%s) expected
				WHERE NOT EXISTS (
					SELECT 1
					FROM usage_dashboard_hourly_dimensions d
					WHERE d.dimension_type = $3
					  AND d.bucket_start = expected.bucket_start
					%s
				)
			)
		)`, expected, func() string {
		if userID > 0 {
			return " AND d.user_id = $4"
		}
		return ""
	}())
	var complete bool
	if err := scanSingleRow(ctx, r.sql, query, args, &complete); err != nil || !complete {
		return rollupWindow{}, false
	}
	return window, true
}

func (r *usageLogRepository) queryRollupMetrics(ctx context.Context, start, end time.Time, dimensionType string, userID int64, endpointType string) ([]dashboardRollupMetric, error) {
	query := `
		SELECT bucket_start, dimension_key, user_id, group_id, endpoint_type,
		       total_requests, input_tokens, output_tokens, cache_creation_tokens,
		       cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
		FROM usage_dashboard_hourly_dimensions
		WHERE dimension_type = $1 AND bucket_start >= $2 AND bucket_start < $3`
	args := []any{dimensionType, start, end}
	if userID > 0 {
		query += " AND user_id = $4"
		args = append(args, userID)
	}
	if endpointType != "" {
		query += fmt.Sprintf(" AND endpoint_type = $%d", len(args)+1)
		args = append(args, endpointType)
	}
	query += " ORDER BY bucket_start ASC, dimension_key ASC"
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	metrics := make([]dashboardRollupMetric, 0)
	for rows.Next() {
		var m dashboardRollupMetric
		if err := rows.Scan(&m.BucketStart, &m.DimensionKey, &m.UserID, &m.GroupID, &m.EndpointType,
			&m.Requests, &m.InputTokens, &m.OutputTokens, &m.CacheCreation, &m.CacheRead,
			&m.Cost, &m.ActualCost, &m.AccountCost, &m.DurationCount, &m.TotalDurationMs); err != nil {
			return nil, err
		}
		metrics = append(metrics, m)
	}
	return metrics, rows.Err()
}

func formatRollupDate(t time.Time, granularity string) string {
	t = t.In(timezone.Location())
	if granularity == "hour" {
		return t.Format("2006-01-02 15:00")
	}
	return t.Format("2006-01-02")
}

func (r *usageLogRepository) GetUserUsageTrendWithRollups(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) ([]UserUsageTrendPoint, bool, error) {
	if granularity != "hour" && granularity != "day" {
		return nil, false, nil
	}
	window, ok := r.rollupBoundsForDimension(ctx, startTime, endTime, "user", 0)
	if !ok {
		return nil, false, nil
	}
	metrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, "user", 0, "")
	if err != nil || len(metrics) == 0 {
		return nil, false, err
	}
	points, err := r.mergeUserTrendMetrics(ctx, metrics, window, granularity)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = 12
	}
	return topUserTrendPoints(points, limit), true, nil
}

func (r *usageLogRepository) GetUserSpendingRankingWithRollups(ctx context.Context, startTime, endTime time.Time, limit int) (*UserSpendingRankingResponse, bool, error) {
	window, ok := r.rollupBoundsForDimension(ctx, startTime, endTime, "user", 0)
	if !ok {
		return nil, false, nil
	}
	metrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, "user", 0, "")
	if err != nil || len(metrics) == 0 {
		return nil, false, err
	}
	byUser := make(map[int64]UserSpendingRankingItem)
	for _, m := range metrics {
		item := byUser[m.UserID]
		item.UserID = m.UserID
		item.Requests += m.Requests
		item.Tokens += m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead
		item.ActualCost += m.ActualCost
		byUser[m.UserID] = item
	}
	for _, raw := range window.rawRanges() {
		part, err := r.getUserSpendingRankingRaw(ctx, raw.start, raw.end, 1_000_000)
		if err != nil {
			return nil, false, err
		}
		for _, item := range part.Ranking {
			merged := byUser[item.UserID]
			merged.UserID = item.UserID
			merged.Requests += item.Requests
			merged.Tokens += item.Tokens
			merged.ActualCost += item.ActualCost
			byUser[item.UserID] = merged
		}
	}
	items := make([]UserSpendingRankingItem, 0, len(byUser))
	for _, item := range byUser {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ActualCost != items[j].ActualCost {
			return items[i].ActualCost > items[j].ActualCost
		}
		if items[i].Tokens != items[j].Tokens {
			return items[i].Tokens > items[j].Tokens
		}
		return items[i].UserID < items[j].UserID
	})
	if limit <= 0 {
		limit = 12
	}
	if len(items) > limit {
		items = items[:limit]
	}
	if err := r.populateUserNames(ctx, items); err != nil {
		return nil, false, err
	}
	var totalActualCost float64
	var totalRequests, totalTokens int64
	for _, item := range byUser {
		totalActualCost += item.ActualCost
		totalRequests += item.Requests
		totalTokens += item.Tokens
	}
	return &UserSpendingRankingResponse{Ranking: items, TotalActualCost: totalActualCost, TotalRequests: totalRequests, TotalTokens: totalTokens}, true, nil
}

func (r *usageLogRepository) mergeUserTrendMetrics(ctx context.Context, metrics []dashboardRollupMetric, window rollupWindow, granularity string) ([]UserUsageTrendPoint, error) {
	points := make(map[string]UserUsageTrendPoint)
	add := func(date string, m dashboardRollupMetric) {
		key := strconv.FormatInt(m.UserID, 10) + "\x00" + date
		p := points[key]
		p.Date, p.UserID = date, m.UserID
		p.Requests += m.Requests
		p.Tokens += m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead
		p.Cost += m.Cost
		p.ActualCost += m.ActualCost
		points[key] = p
	}
	for _, m := range metrics {
		add(formatRollupDate(m.BucketStart, granularity), m)
	}
	for _, raw := range window.rawRanges() {
		part, err := r.getUserUsageTrendRawAll(ctx, raw.start, raw.end, granularity)
		if err != nil {
			return nil, err
		}
		for _, p := range part {
			add(p.Date, dashboardRollupMetric{UserID: p.UserID, Requests: p.Requests, InputTokens: p.Tokens, Cost: p.Cost, ActualCost: p.ActualCost})
		}
	}
	result := make([]UserUsageTrendPoint, 0, len(points))
	for _, p := range points {
		result = append(result, p)
	}
	if err := r.populateUserNames(ctx, result); err != nil {
		return nil, err
	}
	return result, nil
}

func topUserTrendPoints(points []UserUsageTrendPoint, limit int) []UserUsageTrendPoint {
	totals := make(map[int64]int64)
	for _, p := range points {
		totals[p.UserID] += p.Tokens
	}
	ids := make([]int64, 0, len(totals))
	for id := range totals {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if totals[ids[i]] != totals[ids[j]] {
			return totals[ids[i]] > totals[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > limit {
		ids = ids[:limit]
	}
	allowed := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		allowed[id] = struct{}{}
	}
	result := make([]UserUsageTrendPoint, 0)
	for _, p := range points {
		if _, ok := allowed[p.UserID]; ok {
			result = append(result, p)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Date != result[j].Date {
			return result[i].Date < result[j].Date
		}
		return result[i].Tokens > result[j].Tokens
	})
	return result
}

func unsupportedRollupModelSource(source string) bool {
	trimmed := strings.TrimSpace(source)
	return trimmed != "" && usagestats.NormalizeModelSource(trimmed) != usagestats.ModelSourceRequested
}

func (r *usageLogRepository) populateUserNames(ctx context.Context, values any) error {
	ids := make(map[int64]struct{})
	switch rows := values.(type) {
	case []UserUsageTrendPoint:
		for _, row := range rows {
			ids[row.UserID] = struct{}{}
		}
	case []UserSpendingRankingItem:
		for _, row := range rows {
			ids[row.UserID] = struct{}{}
		}
	default:
		return nil
	}
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids))
	placeholders := make([]string, 0, len(ids))
	for id := range ids {
		args = append(args, id)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	rows, err := r.sql.QueryContext(ctx, "SELECT id, COALESCE(email,''), COALESCE(username,'') FROM users WHERE id IN ("+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	names := make(map[int64][2]string)
	for rows.Next() {
		var id int64
		var email, username string
		if err := rows.Scan(&id, &email, &username); err != nil {
			return err
		}
		names[id] = [2]string{email, username}
	}
	switch rows := values.(type) {
	case []UserUsageTrendPoint:
		for i := range rows {
			if name, ok := names[rows[i].UserID]; ok {
				rows[i].Email, rows[i].Username = name[0], name[1]
			}
		}
	case []UserSpendingRankingItem:
		for i := range rows {
			if name, ok := names[rows[i].UserID]; ok {
				rows[i].Email, rows[i].Username = name[0], name[1]
			}
		}
	}
	return rows.Err()
}

func (r *usageLogRepository) getUserUsageTrendRawAll(ctx context.Context, startTime, endTime time.Time, granularity string) ([]UserUsageTrendPoint, error) {
	dateFormat := safeDateFormat(granularity)
	query := fmt.Sprintf(`SELECT TO_CHAR(created_at, '%s'), user_id, COUNT(*),
		COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0),
		COALESCE(SUM(total_cost), 0), COALESCE(SUM(actual_cost), 0)
		FROM usage_logs WHERE created_at >= $1 AND created_at < $2 GROUP BY 1, 2 ORDER BY 1 ASC`, dateFormat)
	rows, err := r.sql.QueryContext(ctx, query, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]UserUsageTrendPoint, 0)
	for rows.Next() {
		var p UserUsageTrendPoint
		if err := rows.Scan(&p.Date, &p.UserID, &p.Requests, &p.Tokens, &p.Cost, &p.ActualCost); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func rollupDimensionType(source, userScoped string) string {
	switch usagestats.NormalizeModelSource(source) {
	case usagestats.ModelSourceUpstream:
		return userScoped + "_upstream"
	case usagestats.ModelSourceMapping:
		return userScoped + "_mapping"
	default:
		return userScoped
	}
}

func (r *usageLogRepository) GetUsageTrendWithRollups(ctx context.Context, startTime, endTime time.Time, granularity string, filters UsageLogFilters) ([]TrendDataPoint, bool, error) {
	if granularity != "hour" && granularity != "day" {
		return nil, false, nil
	}
	if isAccountOnlyUsageRollupEligible(filters) {
		return r.getAccountUsageTrendWithRollups(ctx, startTime, endTime, granularity, filters)
	}
	if isGroupOnlyUsageRollupEligible(filters) {
		return r.getGroupUsageTrendWithRollups(ctx, startTime, endTime, granularity, filters)
	}
	if filters.UserSubsiteID != 0 || filters.TeamID != nil || filters.PersonalOnly || filters.APIKeyID != 0 || filters.AccountID != 0 || filters.GroupID != 0 || filters.Model != "" || unsupportedRollupModelSource(filters.ModelFilterSource) || filters.RequestType != nil || filters.Stream != nil || filters.BillingType != nil || filters.BillingMode != "" || filters.UpstreamModelMismatch != nil || filters.NativeCompactionV2 != nil {
		return nil, false, nil
	}
	var window rollupWindow
	var ok bool
	if filters.UserID > 0 {
		window, ok = r.rollupBoundsForDimension(ctx, startTime, endTime, "user", filters.UserID)
	} else {
		window, ok = r.rollupBounds(ctx, startTime, endTime)
	}
	if !ok {
		return nil, false, nil
	}
	byDate := make(map[string]TrendDataPoint)
	merge := func(p TrendDataPoint) {
		row := byDate[p.Date]
		row.Date = p.Date
		row.Requests += p.Requests
		row.InputTokens += p.InputTokens
		row.OutputTokens += p.OutputTokens
		row.CacheCreationTokens += p.CacheCreationTokens
		row.CacheReadTokens += p.CacheReadTokens
		row.TotalTokens += p.TotalTokens
		row.Cost += p.Cost
		row.ActualCost += p.ActualCost
		byDate[p.Date] = row
	}
	if filters.UserID > 0 {
		metrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, "user", filters.UserID, "")
		if err != nil || len(metrics) == 0 {
			return nil, false, err
		}
		for _, m := range metrics {
			merge(TrendDataPoint{Date: formatRollupDate(m.BucketStart, granularity), Requests: m.Requests, InputTokens: m.InputTokens, OutputTokens: m.OutputTokens, CacheCreationTokens: m.CacheCreation, CacheReadTokens: m.CacheRead, TotalTokens: m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead, Cost: m.Cost, ActualCost: m.ActualCost})
		}
	} else {
		metrics, err := r.queryGlobalHourlyMetrics(ctx, window.from, window.cutoff)
		if err != nil || len(metrics) == 0 {
			return nil, false, err
		}
		for _, m := range metrics {
			merge(TrendDataPoint{Date: formatRollupDate(m.BucketStart, granularity), Requests: m.Requests, InputTokens: m.InputTokens, OutputTokens: m.OutputTokens, CacheCreationTokens: m.CacheCreation, CacheReadTokens: m.CacheRead, TotalTokens: m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead, Cost: m.Cost, ActualCost: m.ActualCost})
		}
	}
	for _, raw := range window.rawRanges() {
		part, err := r.getUsageTrendWithFilters(ctx, raw.start, raw.end, granularity, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.ModelFilterSource, filters.RequestType, filters.Stream, filters.BillingType, filters.BillingMode, filters.UpstreamModelMismatch, filters.NativeCompactionV2)
		if err != nil {
			return nil, false, err
		}
		for _, p := range part {
			merge(p)
		}
	}
	result := make([]TrendDataPoint, 0, len(byDate))
	for _, p := range byDate {
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Date < result[j].Date })
	return result, true, nil
}

func (r *usageLogRepository) GetModelStatsWithRollups(ctx context.Context, startTime, endTime time.Time, filters UsageLogFilters, source string) ([]ModelStat, bool, error) {
	if isAPIKeyModelRollupEligible(filters, source) {
		return r.getAPIKeyModelStatsWithRollups(ctx, startTime, endTime, filters)
	}
	if isAccountOnlyUsageRollupEligible(filters) {
		return r.getAccountModelStatsWithRollups(ctx, startTime, endTime, filters, source)
	}
	if isGroupOnlyUsageRollupEligible(filters) {
		return r.getGroupModelStatsWithRollups(ctx, startTime, endTime, filters, source)
	}
	if filters.UserSubsiteID != 0 || filters.TeamID != nil || filters.PersonalOnly || filters.APIKeyID != 0 || filters.AccountID != 0 || filters.GroupID != 0 || filters.Model != "" || unsupportedRollupModelSource(filters.ModelFilterSource) || filters.RequestType != nil || filters.Stream != nil || filters.BillingType != nil || filters.BillingMode != "" || filters.UpstreamModelMismatch != nil || filters.NativeCompactionV2 != nil {
		return nil, false, nil
	}
	userScoped := "model"
	if filters.UserID > 0 {
		userScoped = "user_model"
	}
	dimensionType := rollupDimensionType(source, userScoped)
	window, ok := r.rollupBoundsForDimension(ctx, startTime, endTime, dimensionType, filters.UserID)
	if !ok {
		return nil, false, nil
	}
	metrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, dimensionType, filters.UserID, "")
	if err != nil || len(metrics) == 0 {
		return nil, false, err
	}
	byModel := make(map[string]ModelStat)
	merge := func(m ModelStat) {
		row := byModel[m.Model]
		row.Model = m.Model
		row.Requests += m.Requests
		row.InputTokens += m.InputTokens
		row.OutputTokens += m.OutputTokens
		row.CacheCreationTokens += m.CacheCreationTokens
		row.CacheReadTokens += m.CacheReadTokens
		row.TotalTokens += m.TotalTokens
		row.Cost += m.Cost
		row.ActualCost += m.ActualCost
		row.AccountCost += m.AccountCost
		byModel[m.Model] = row
	}
	for _, m := range metrics {
		accountCost := m.AccountCost
		if filters.OmitAccountCost {
			accountCost = 0
		}
		merge(ModelStat{Model: m.DimensionKey, Requests: m.Requests, InputTokens: m.InputTokens, OutputTokens: m.OutputTokens, CacheCreationTokens: m.CacheCreation, CacheReadTokens: m.CacheRead, TotalTokens: m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead, Cost: m.Cost, ActualCost: m.ActualCost, AccountCost: accountCost})
	}
	for _, raw := range window.rawRanges() {
		part, err := r.getModelStatsWithFiltersBySourceWithOptions(ctx, raw.start, raw.end, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, nil, nil, nil, source, filters.BillingMode, filters.UpstreamModelMismatch, filters.NativeCompactionV2, filters.OmitAccountCost)
		if err != nil {
			return nil, false, err
		}
		for _, m := range part {
			merge(m)
		}
	}
	result := make([]ModelStat, 0, len(byModel))
	for _, m := range byModel {
		result = append(result, m)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].TotalTokens != result[j].TotalTokens {
			return result[i].TotalTokens > result[j].TotalTokens
		}
		return result[i].Model < result[j].Model
	})
	return result, true, nil
}

func (r *usageLogRepository) GetGroupStatsWithRollups(ctx context.Context, startTime, endTime time.Time, filters UsageLogFilters) ([]usagestats.GroupStat, bool, error) {
	if isGroupOnlyUsageRollupEligible(filters) {
		return r.getSingleGroupStatsWithRollups(ctx, startTime, endTime, filters)
	}
	if filters.UserSubsiteID != 0 || filters.TeamID != nil || filters.PersonalOnly || filters.APIKeyID != 0 || filters.AccountID != 0 || filters.GroupID != 0 || filters.Model != "" || unsupportedRollupModelSource(filters.ModelFilterSource) || filters.RequestType != nil || filters.Stream != nil || filters.BillingType != nil || filters.BillingMode != "" || filters.UpstreamModelMismatch != nil || filters.NativeCompactionV2 != nil {
		return nil, false, nil
	}
	userID := filters.UserID
	dimensionType := "group"
	if userID > 0 {
		dimensionType = "user_group"
	}
	window, ok := r.rollupBoundsForDimension(ctx, startTime, endTime, dimensionType, userID)
	if !ok {
		return nil, false, nil
	}
	metrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, dimensionType, userID, "")
	if err != nil || len(metrics) == 0 {
		return nil, false, err
	}
	byGroup := make(map[int64]usagestats.GroupStat)
	merge := func(m usagestats.GroupStat) {
		row := byGroup[m.GroupID]
		row.GroupID = m.GroupID
		row.Requests += m.Requests
		row.TotalTokens += m.TotalTokens
		row.Cost += m.Cost
		row.ActualCost += m.ActualCost
		row.AccountCost += m.AccountCost
		byGroup[m.GroupID] = row
	}
	for _, m := range metrics {
		merge(usagestats.GroupStat{GroupID: m.GroupID, Requests: m.Requests, TotalTokens: m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead, Cost: m.Cost, ActualCost: m.ActualCost, AccountCost: m.AccountCost})
	}
	for _, raw := range window.rawRanges() {
		part, err := r.getGroupStatsWithFilters(ctx, raw.start, raw.end, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.RequestType, filters.Stream, filters.BillingType, filters.BillingMode, filters.UpstreamModelMismatch, filters.NativeCompactionV2, filters.OmitAccountCost)
		if err != nil {
			return nil, false, err
		}
		for _, m := range part {
			merge(m)
		}
	}
	result := make([]usagestats.GroupStat, 0, len(byGroup))
	for _, m := range byGroup {
		result = append(result, m)
	}
	if err := r.populateGroupNames(ctx, result); err != nil {
		return nil, false, err
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].TotalTokens != result[j].TotalTokens {
			return result[i].TotalTokens > result[j].TotalTokens
		}
		return result[i].GroupID < result[j].GroupID
	})
	return result, true, nil
}

func (r *usageLogRepository) populateGroupNames(ctx context.Context, values []usagestats.GroupStat) error {
	if len(values) == 0 {
		return nil
	}
	args := make([]any, 0, len(values))
	placeholders := make([]string, 0, len(values))
	seen := make(map[int64]struct{})
	for _, value := range values {
		if _, ok := seen[value.GroupID]; ok {
			continue
		}
		seen[value.GroupID] = struct{}{}
		args = append(args, value.GroupID)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	rows, err := r.sql.QueryContext(ctx, "SELECT id, COALESCE(name,'') FROM groups WHERE id IN ("+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	names := make(map[int64]string)
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		names[id] = name
	}
	for i := range values {
		values[i].GroupName = names[values[i].GroupID]
	}
	return rows.Err()
}

func (r *usageLogRepository) GetStatsWithRollups(ctx context.Context, filters UsageLogFilters) (*UsageStats, bool, error) {
	if filters.StartTime == nil || filters.EndTime == nil {
		return nil, false, nil
	}
	if filters.StatsScope == usagestats.StatsScopeSummary {
		if isAPIKeySummaryRollupEligible(filters) {
			return r.getAPIKeySummaryStatsWithRollups(ctx, filters)
		}
		if isAccountSummaryRollupEligible(filters) {
			return r.getAccountSummaryStatsWithRollups(ctx, filters)
		}
		if isSubsiteSummaryRollupEligible(filters) {
			return r.getSubsiteSummaryStatsWithRollups(ctx, filters)
		}
	}
	if isAccountSummaryRollupEligible(filters) {
		return r.getAccountStatsSummaryAndEndpointsWithRollups(ctx, filters)
	}
	if isGroupOnlyUsageRollupEligible(filters) {
		return r.getGroupStatsSummaryAndEndpointsWithRollups(ctx, filters)
	}
	if filters.UserSubsiteID != 0 || filters.TeamID != nil || filters.PersonalOnly || filters.APIKeyID != 0 || filters.AccountID != 0 || filters.GroupID != 0 || filters.Model != "" || unsupportedRollupModelSource(filters.ModelFilterSource) || filters.RequestType != nil || filters.Stream != nil || filters.BillingType != nil || filters.BillingMode != "" || filters.UpstreamModelMismatch != nil || filters.NativeCompactionV2 != nil {
		return nil, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	userID := filters.UserID
	endpointType := "user_endpoint"
	if userID == 0 {
		endpointType = "endpoint"
	}
	window, ok := r.rollupBoundsForDimension(ctx, start, end, endpointType, userID)
	if !ok {
		return nil, false, nil
	}
	// A scoped request only needs half of the answer: skip the other half's rollup rows and its raw queries.
	wantTotals := filters.StatsScope != usagestats.StatsScopeEndpoints
	wantEndpoints := filters.StatsScope != usagestats.StatsScopeSummary
	stats := &UsageStats{}
	var totalDuration float64
	var durationCount int64
	if wantTotals {
		if userID > 0 {
			metrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, "user", userID, "")
			if err != nil || len(metrics) == 0 {
				return nil, false, err
			}
			for _, m := range metrics {
				addUsageMetric(stats, m)
				totalDuration += float64(m.TotalDurationMs)
				durationCount += m.DurationCount
			}
		} else {
			metrics, err := r.queryGlobalHourlyMetrics(ctx, window.from, window.cutoff)
			if err != nil || len(metrics) == 0 {
				return nil, false, err
			}
			for _, m := range metrics {
				addUsageMetric(stats, m)
				totalDuration += float64(m.TotalDurationMs)
				durationCount += m.DurationCount
			}
		}
	}
	if wantEndpoints {
		endpointMetrics, err := r.queryRollupMetrics(ctx, window.from, window.cutoff, endpointType, userID, "")
		if err != nil {
			return nil, false, err
		}
		if !wantTotals && len(endpointMetrics) == 0 {
			// Same guard as the totals above: no rollup rows means "not covered", let the raw path answer.
			return nil, false, nil
		}
		for _, m := range endpointMetrics {
			accountCost := m.AccountCost
			if filters.OmitAccountCost {
				accountCost = 0
			}
			endpoint := usagestats.EndpointStat{
				Endpoint:    m.DimensionKey,
				Requests:    m.Requests,
				TotalTokens: m.InputTokens + m.OutputTokens + m.CacheCreation + m.CacheRead,
				Cost:        m.Cost,
				ActualCost:  m.ActualCost,
				AccountCost: accountCost,
			}
			switch m.EndpointType {
			case "inbound":
				stats.Endpoints = append(stats.Endpoints, endpoint)
			case "upstream":
				stats.UpstreamEndpoints = append(stats.UpstreamEndpoints, endpoint)
			case "path":
				stats.EndpointPaths = append(stats.EndpointPaths, endpoint)
			}
		}
		// The rollups hold one row per endpoint and hour. Without a raw edge to merge (an hour-aligned start and a
		// closed end) nothing else would add the hours of one endpoint up.
		stats.Endpoints = consolidateEndpointStats(stats.Endpoints)
		stats.UpstreamEndpoints = consolidateEndpointStats(stats.UpstreamEndpoints)
		stats.EndpointPaths = consolidateEndpointStats(stats.EndpointPaths)
	}
	for _, raw := range window.rawRanges() {
		rawFilters := filters
		rawStart, rawEnd := raw.start, raw.end
		rawFilters.StartTime, rawFilters.EndTime = &rawStart, &rawEnd
		part, err := r.getStatsWithFiltersRaw(ctx, rawFilters)
		if err != nil {
			return nil, false, err
		}
		mergeUsageStats(stats, part)
		if wantTotals {
			rawDuration, rawCount, err := r.queryRawDurationSummary(ctx, rawStart, rawEnd, userID)
			if err != nil {
				return nil, false, err
			}
			totalDuration += rawDuration
			durationCount += rawCount
		}
	}
	if durationCount > 0 {
		stats.AverageDurationMs = totalDuration / float64(durationCount)
	}
	sortEndpointStatsForRollup(stats.Endpoints)
	sortEndpointStatsForRollup(stats.UpstreamEndpoints)
	sortEndpointStatsForRollup(stats.EndpointPaths)
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	if stats.TotalAccountCost == nil {
		stats.TotalAccountCost = ptrFloat64(0)
	}
	return stats, true, nil
}

func (r *usageLogRepository) queryRawDurationSummary(ctx context.Context, start, end time.Time, userID int64) (float64, int64, error) {
	query := "SELECT COALESCE(SUM(duration_ms), 0), COUNT(duration_ms) FROM usage_logs WHERE created_at >= $1 AND created_at < $2"
	args := []any{start, end}
	if userID > 0 {
		query += " AND user_id = $3"
		args = append(args, userID)
	}
	var total float64
	var count int64
	if err := scanSingleRow(ctx, r.sql, query, args, &total, &count); err != nil {
		return 0, 0, err
	}
	return total, count, nil
}

func addUsageMetric(stats *UsageStats, m dashboardRollupMetric) {
	stats.TotalRequests += m.Requests
	stats.TotalInputTokens += m.InputTokens
	stats.TotalOutputTokens += m.OutputTokens
	stats.TotalCacheCreationTokens += m.CacheCreation
	stats.TotalCacheReadTokens += m.CacheRead
	stats.TotalCacheTokens += m.CacheCreation + m.CacheRead
	stats.TotalCost += m.Cost
	stats.TotalActualCost += m.ActualCost
	value := m.AccountCost
	if stats.TotalAccountCost == nil {
		stats.TotalAccountCost = &value
	} else {
		*stats.TotalAccountCost += value
	}
}

func mergeUsageStats(dst, src *UsageStats) {
	if src == nil {
		return
	}
	addUsageMetric(dst, dashboardRollupMetric{Requests: src.TotalRequests, InputTokens: src.TotalInputTokens, OutputTokens: src.TotalOutputTokens, CacheCreation: src.TotalCacheCreationTokens, CacheRead: src.TotalCacheReadTokens, Cost: src.TotalCost, ActualCost: src.TotalActualCost, AccountCost: derefFloat64(src.TotalAccountCost)})
	dst.Endpoints = append(dst.Endpoints, src.Endpoints...)
	dst.UpstreamEndpoints = append(dst.UpstreamEndpoints, src.UpstreamEndpoints...)
	dst.EndpointPaths = append(dst.EndpointPaths, src.EndpointPaths...)
	dst.Endpoints = consolidateEndpointStats(dst.Endpoints)
	dst.UpstreamEndpoints = consolidateEndpointStats(dst.UpstreamEndpoints)
	dst.EndpointPaths = consolidateEndpointStats(dst.EndpointPaths)
	// AverageDurationMs cannot be merged from UsageStats alone: its denominator
	// is COUNT(duration_ms), while TotalRequests also includes rows with a NULL
	// duration. Callers that combine rollups and raw tails must use the explicit
	// duration sum/count query below and assign the final average once.
}

func derefFloat64(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}
func ptrFloat64(value float64) *float64 { return &value }
func sortEndpointStatsForRollup(values []usagestats.EndpointStat) {
	sort.Slice(values, func(i, j int) bool {
		if values[i].Requests != values[j].Requests {
			return values[i].Requests > values[j].Requests
		}
		return values[i].Endpoint < values[j].Endpoint
	})
}

func consolidateEndpointStats(values []usagestats.EndpointStat) []usagestats.EndpointStat {
	if len(values) < 2 {
		return values
	}
	byEndpoint := make(map[string]usagestats.EndpointStat, len(values))
	for _, value := range values {
		row := byEndpoint[value.Endpoint]
		row.Endpoint = value.Endpoint
		row.Requests += value.Requests
		row.TotalTokens += value.TotalTokens
		row.Cost += value.Cost
		row.ActualCost += value.ActualCost
		row.AccountCost += value.AccountCost
		byEndpoint[value.Endpoint] = row
	}
	result := make([]usagestats.EndpointStat, 0, len(byEndpoint))
	for _, value := range byEndpoint {
		result = append(result, value)
	}
	return result
}

func (r *usageLogRepository) queryGlobalHourlyMetrics(ctx context.Context, start, end time.Time) ([]dashboardRollupMetric, error) {
	rows, err := r.sql.QueryContext(ctx, `SELECT bucket_start, total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms FROM usage_dashboard_hourly WHERE bucket_start >= $1 AND bucket_start < $2 ORDER BY bucket_start`, start, end)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]dashboardRollupMetric, 0)
	for rows.Next() {
		var m dashboardRollupMetric
		if err := rows.Scan(&m.BucketStart, &m.Requests, &m.InputTokens, &m.OutputTokens, &m.CacheCreation, &m.CacheRead, &m.Cost, &m.ActualCost, &m.AccountCost, &m.DurationCount, &m.TotalDurationMs); err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func hasNoExtraUsageRollupFilters(filters UsageLogFilters) bool {
	return filters.TeamID == nil &&
		!filters.PersonalOnly &&
		filters.AccountID == 0 &&
		filters.GroupID == 0 &&
		strings.TrimSpace(filters.Model) == "" &&
		!unsupportedRollupModelSource(filters.ModelFilterSource) &&
		filters.RequestType == nil &&
		filters.Stream == nil &&
		filters.NativeCompactionV2 == nil &&
		filters.BillingType == nil &&
		strings.TrimSpace(filters.BillingMode) == "" &&
		filters.UpstreamModelMismatch == nil
}

func isAPIKeySummaryRollupEligible(filters UsageLogFilters) bool {
	return filters.APIKeyID > 0 &&
		filters.UserSubsiteID == 0 &&
		filters.StartTime != nil &&
		filters.EndTime != nil &&
		hasNoExtraUsageRollupFilters(filters)
}

func isAPIKeyModelRollupEligible(filters UsageLogFilters, source string) bool {
	return filters.APIKeyID > 0 &&
		filters.UserSubsiteID == 0 &&
		usagestats.NormalizeModelSource(source) == usagestats.ModelSourceRequested &&
		hasNoExtraUsageRollupFilters(filters)
}

func isAccountOnlyUsageRollupEligible(filters UsageLogFilters) bool {
	return filters.AccountID > 0 &&
		filters.UserID == 0 &&
		filters.APIKeyID == 0 &&
		filters.GroupID == 0 &&
		filters.UserSubsiteID == 0 &&
		filters.TeamID == nil &&
		!filters.PersonalOnly &&
		strings.TrimSpace(filters.Model) == "" &&
		!unsupportedRollupModelSource(filters.ModelFilterSource) &&
		filters.RequestType == nil &&
		filters.Stream == nil &&
		filters.NativeCompactionV2 == nil &&
		filters.BillingType == nil &&
		strings.TrimSpace(filters.BillingMode) == "" &&
		filters.UpstreamModelMismatch == nil
}

func isAccountSummaryRollupEligible(filters UsageLogFilters) bool {
	return isAccountOnlyUsageRollupEligible(filters) &&
		filters.StartTime != nil &&
		filters.EndTime != nil
}

func isGroupOnlyUsageRollupEligible(filters UsageLogFilters) bool {
	return filters.GroupID > 0 &&
		filters.UserID == 0 &&
		filters.APIKeyID == 0 &&
		filters.AccountID == 0 &&
		filters.UserSubsiteID == 0 &&
		filters.TeamID == nil &&
		!filters.PersonalOnly &&
		strings.TrimSpace(filters.Model) == "" &&
		!unsupportedRollupModelSource(filters.ModelFilterSource) &&
		filters.RequestType == nil &&
		filters.Stream == nil &&
		filters.NativeCompactionV2 == nil &&
		filters.BillingType == nil &&
		strings.TrimSpace(filters.BillingMode) == "" &&
		filters.UpstreamModelMismatch == nil
}

func isSubsiteSummaryRollupEligible(filters UsageLogFilters) bool {
	return filters.UserSubsiteID > 0 &&
		filters.UserID == 0 &&
		filters.APIKeyID == 0 &&
		filters.OmitAccountCost &&
		filters.StartTime != nil &&
		filters.EndTime != nil &&
		hasNoExtraUsageRollupFilters(filters)
}

func (r *usageLogRepository) getAPIKeySummaryStatsWithRollups(ctx context.Context, filters UsageLogFilters) (*UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	if !end.After(start) {
		return nil, false, nil
	}
	var (
		stats   *UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok := snap.getDimensionCoverageWindow(ctx, start, end, rollupCoverageColAPIKey)
		if !ok {
			return nil
		}

		accountCostExpr := "COALESCE(SUM(account_cost), 0)"
		if filters.OmitAccountCost {
			accountCostExpr = "0::double precision"
		}
		query := fmt.Sprintf(`
			SELECT
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				%s,
				COALESCE(SUM(total_duration_ms), 0)::bigint,
				COALESCE(SUM(duration_count), 0)::bigint
			FROM usage_api_key_hourly
			WHERE api_key_id = $1 AND bucket_start >= $2 AND bucket_start < $3
		`, accountCostExpr)
		args := []any{filters.APIKeyID, window.from, window.cutoff}
		if filters.UserID > 0 {
			query += " AND user_id = $4"
			args = append(args, filters.UserID)
		}

		acc := &UsageStats{}
		var accountCost float64
		var totalDurationMs, durationCount int64
		if err := scanSingleRow(
			ctx, snap.sql, query, args,
			&acc.TotalRequests,
			&acc.TotalInputTokens,
			&acc.TotalOutputTokens,
			&acc.TotalCacheCreationTokens,
			&acc.TotalCacheReadTokens,
			&acc.TotalCost,
			&acc.TotalActualCost,
			&accountCost,
			&totalDurationMs,
			&durationCount,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		acc.TotalAccountCost = &accountCost

		for _, raw := range window.rawRangesForEnd(end) {
			rawFilters := filters
			rawStart, rawEnd := raw.start, raw.end
			rawFilters.StartTime, rawFilters.EndTime = &rawStart, &rawEnd
			part, partDurMs, partDurCnt, err := snap.queryUsageStatsSummaryWithDuration(ctx, rawFilters)
			if err != nil {
				return err
			}
			mergeUsageStats(acc, part)
			totalDurationMs += partDurMs
			durationCount += partDurCnt
		}

		acc.TotalCacheTokens = acc.TotalCacheCreationTokens + acc.TotalCacheReadTokens
		acc.TotalTokens = acc.TotalInputTokens + acc.TotalOutputTokens + acc.TotalCacheTokens
		if durationCount > 0 {
			acc.AverageDurationMs = float64(totalDurationMs) / float64(durationCount)
		}
		stats = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return stats, covered, nil
}

// getSubsiteCoverageWindow checks global subsite_computed_at coverage and then
// verifies causal MVCC visibility of every per-subsite invalidation marker in
// usage_subsite_hourly_invalidations (both membership epoch sentinels and
// per-hour consumption-ledger commits) against each covered hour's
// subsite_snapshot via pg_visible_in_snapshot.
//
// Because visibility is evaluated purely on PostgreSQL 64-bit xid8/pg_snapshot
// causal ordering (never wall-clock timestamps), membership changes and late
// consumption credits always force raw fallback for both owner-summary and
// owner-cost reads even after a backward database clock step, while unrelated
// subsites keep hitting historical rollups.
func (r *usageLogRepository) getSubsiteCoverageWindow(ctx context.Context, start, end time.Time, subsiteID int64) (rollupWindow, bool, error) {
	if subsiteID <= 0 {
		return rollupWindow{}, false, nil
	}
	// Subsite financial reconciliation uses strict 0-hole MVCC snapshot proof.
	window, ok, txAborted := r.getDimensionCoverageWindowChecked(ctx, start, end, rollupCoverageColSubsite)
	if !ok || txAborted {
		return rollupWindow{}, false, nil
	}
	var valid bool
	snapshotQuery := `WITH current_cluster AS (
			SELECT
				(SELECT system_identifier::text FROM pg_control_system()) AS sys_id,
				pg_snapshot_xmax(pg_current_snapshot()) AS cur_xmax
		)
		SELECT COALESCE(
			BOOL_AND(
				CASE
					WHEN c.subsite_snapshot IS NOT NULL
					 AND position('|' IN c.subsite_snapshot) > 1
					 AND split_part(c.subsite_snapshot, '|', 1) = cur.sys_id
					 AND split_part(c.subsite_snapshot, '|', 2) <> ''
					THEN (
						pg_snapshot_xmax(split_part(c.subsite_snapshot, '|', 2)::pg_snapshot) <= cur.cur_xmax
						AND NOT EXISTS (
							SELECT 1
							FROM usage_subsite_hourly_invalidations inv
							WHERE inv.subsite_id = $1
							  AND (inv.bucket_start = TIMESTAMPTZ 'epoch' OR inv.bucket_start = c.bucket_start)
							  AND NOT pg_visible_in_snapshot(inv.tx_xid, split_part(c.subsite_snapshot, '|', 2)::pg_snapshot)
						)
					)
					ELSE FALSE
				END
			),
			FALSE
		)
		FROM usage_dashboard_hourly_dimension_coverage c
		CROSS JOIN current_cluster cur
		WHERE c.bucket_start >= $2 AND c.bucket_start < $3`
	snapshotArgs := []any{subsiteID, window.from, window.cutoff}
	if excl, exclArg, hasExcl := window.hourlyExclusionFilter("c.bucket_start", len(snapshotArgs)+1); hasExcl {
		snapshotQuery += excl
		snapshotArgs = append(snapshotArgs, exclArg)
	}
	err := scanSingleRow(
		ctx,
		r.sql,
		snapshotQuery,
		snapshotArgs,
		&valid,
	)
	if err != nil {
		if isMissingRelationOrColumnError(err) || isInsufficientPrivilegeError(err) {
			return rollupWindow{}, false, nil
		}
		return rollupWindow{}, false, err
	}
	if !valid {
		return rollupWindow{}, false, nil
	}
	return window, true, nil
}

func (r *usageLogRepository) getSubsiteSummaryStatsWithRollups(ctx context.Context, filters UsageLogFilters) (*UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	if !end.After(start) {
		return nil, false, nil
	}
	var (
		stats   *UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, err := snap.getSubsiteCoverageWindow(ctx, start, end, filters.UserSubsiteID)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}

		query := `
			SELECT
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(total_duration_ms), 0)::bigint,
				COALESCE(SUM(duration_count), 0)::bigint
			FROM usage_subsite_hourly
			WHERE subsite_id = $1 AND bucket_start >= $2 AND bucket_start < $3 AND bucket_start > TIMESTAMPTZ 'epoch'
		`
		subsiteArgs := []any{filters.UserSubsiteID, window.from, window.cutoff}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(subsiteArgs)+1); hasExcl {
			query += excl
			subsiteArgs = append(subsiteArgs, exclArg)
		}
		acc := &UsageStats{TotalAccountCost: ptrFloat64(0)}
		var totalDurationMs, durationCount int64
		if err := scanSingleRow(
			ctx, snap.sql, query, subsiteArgs,
			&acc.TotalRequests,
			&acc.TotalInputTokens,
			&acc.TotalOutputTokens,
			&acc.TotalCacheCreationTokens,
			&acc.TotalCacheReadTokens,
			&acc.TotalCost,
			&acc.TotalActualCost,
			&totalDurationMs,
			&durationCount,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}

		for _, raw := range window.rawRangesForEnd(end) {
			rawFilters := filters
			rawStart, rawEnd := raw.start, raw.end
			rawFilters.StartTime, rawFilters.EndTime = &rawStart, &rawEnd
			part, partDurMs, partDurCnt, err := snap.queryUsageStatsSummaryWithDuration(ctx, rawFilters)
			if err != nil {
				return err
			}
			mergeUsageStats(acc, part)
			totalDurationMs += partDurMs
			durationCount += partDurCnt
		}

		acc.TotalCacheTokens = acc.TotalCacheCreationTokens + acc.TotalCacheReadTokens
		acc.TotalTokens = acc.TotalInputTokens + acc.TotalOutputTokens + acc.TotalCacheTokens
		if durationCount > 0 {
			acc.AverageDurationMs = float64(totalDurationMs) / float64(durationCount)
		}
		stats = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return stats, covered, nil
}

// resolveSubsiteUsageUserIDsForRollupEdge mirrors resolveSubsiteUsageUserIDs
// while also working inside a REPEATABLE READ READ ONLY snapshot *sql.Tx so
// subsite raw edge queries keep the fast user_id = ANY($1) index plan and read
// users from the exact same MVCC snapshot as usage_subsite_hourly and usage_logs.
func (r *usageLogRepository) resolveSubsiteUsageUserIDsForRollupEdge(ctx context.Context, subsiteID int64) ([]int64, bool, bool, bool, error) {
	if r == nil || r.sql == nil || subsiteID <= 0 {
		return nil, false, false, true, nil
	}
	if _, ok := r.sql.(*sql.DB); ok {
		ids, isEmpty, useList, hasBoundAt := r.resolveSubsiteUsageUserIDs(ctx, subsiteID)
		return ids, isEmpty, useList, hasBoundAt, nil
	}
	if _, ok := r.sql.(*sql.Tx); !ok {
		return nil, false, false, true, nil
	}
	rows, err := r.sql.QueryContext(ctx, "SELECT id, subsite_bound_at FROM users WHERE subsite_id = $1 LIMIT $2", subsiteID, maxSubsiteUsageUserIDs+1)
	if err != nil {
		return nil, false, false, true, err
	}
	ids := make([]int64, 0, 64)
	hasBoundAt := false
	overflow := false
	for rows.Next() {
		var (
			id      int64
			boundAt sql.NullTime
		)
		if err := rows.Scan(&id, &boundAt); err != nil {
			_ = rows.Close()
			return nil, false, false, true, err
		}
		if boundAt.Valid {
			hasBoundAt = true
		}
		ids = append(ids, id)
		if len(ids) > maxSubsiteUsageUserIDs {
			overflow = true
			break
		}
	}
	if !overflow {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, false, false, true, err
		}
	}
	_ = rows.Close()
	if overflow {
		if hasBoundAt {
			return nil, false, false, true, nil
		}
		boundExists, boundErr := r.subsiteHasBoundAtCutoff(ctx, subsiteID)
		if boundErr != nil {
			return nil, false, false, true, boundErr
		}
		return nil, false, false, boundExists, nil
	}
	if len(ids) == 0 {
		return nil, true, true, false, nil
	}
	return ids, false, true, hasBoundAt, nil
}

func (r *usageLogRepository) queryUsageStatsSummaryWithDuration(ctx context.Context, filters UsageLogFilters) (*UsageStats, int64, int64, error) {
	var (
		subsiteUserIDs []int64
		hasBoundAt     bool
	)
	if filters.UserSubsiteID > 0 && filters.UserID == 0 {
		ids, isEmpty, useList, boundAt, err := r.resolveSubsiteUsageUserIDsForRollupEdge(ctx, filters.UserSubsiteID)
		if err != nil {
			return nil, 0, 0, err
		}
		if useList {
			if isEmpty {
				return &UsageStats{TotalAccountCost: ptrFloat64(0)}, 0, 0, nil
			}
			subsiteUserIDs = ids
			hasBoundAt = boundAt
		}
	}
	conditions, args := usageStatsFilterConditionsWithSubsiteUsers(filters, subsiteUserIDs, hasBoundAt)
	accountCostExpr := "COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)"
	if filters.OmitAccountCost {
		accountCostExpr = "0::double precision"
	}
	query := fmt.Sprintf(`
		SELECT
			COUNT(*),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(total_cost), 0),
			COALESCE(SUM(actual_cost), 0),
			%s,
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0),
			COUNT(duration_ms)
		FROM usage_logs
		%s
	`, accountCostExpr, buildWhere(conditions))

	var requests, inputTokens, outputTokens, cacheCreationTokens, cacheReadTokens, durationMs, durationCount int64
	var cost, actualCost, accountCost float64
	if err := scanSingleRow(
		ctx, r.sql, query, args,
		&requests, &inputTokens, &outputTokens, &cacheCreationTokens, &cacheReadTokens,
		&cost, &actualCost, &accountCost, &durationMs, &durationCount,
	); err != nil {
		return nil, 0, 0, err
	}
	stats := &UsageStats{
		TotalRequests:            requests,
		TotalInputTokens:         inputTokens,
		TotalOutputTokens:        outputTokens,
		TotalCacheCreationTokens: cacheCreationTokens,
		TotalCacheReadTokens:     cacheReadTokens,
		TotalCacheTokens:         cacheCreationTokens + cacheReadTokens,
		TotalCost:                cost,
		TotalActualCost:          actualCost,
		TotalAccountCost:         &accountCost,
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return stats, durationMs, durationCount, nil
}

func buildAPIKeyUsageTrendRollupQuery(window rollupWindow, endTime time.Time, granularity, tzName string, limit int) (string, []any) {
	var sb strings.Builder
	args := make([]any, 0, 10)
	tzArgIdx := 0
	ensureTZArg := func() string {
		if tzArgIdx == 0 {
			args = append(args, tzName)
			tzArgIdx = len(args)
		}
		return "$" + strconv.Itoa(tzArgIdx)
	}
	branchCount := 0
	beginBranch := func() {
		if branchCount > 0 {
			_, _ = sb.WriteString("\nUNION ALL\n")
		}
		branchCount++
	}

	_, _ = sb.WriteString("WITH parts AS (\n")
	if granularity == "day" {
		split := splitCoveredDailyAndHourly(window.from, window.cutoff)
		if split.hasDaily {
			beginBranch()
			args = append(args, split.dailyStartDate, split.dailyEndDate)
			startArg := "$" + strconv.Itoa(len(args)-1)
			endArg := "$" + strconv.Itoa(len(args))
			_, _ = sb.WriteString(`	SELECT
		TO_CHAR(bucket_date::timestamp, 'YYYY-MM-DD') AS date,
		api_key_id,
		total_requests::bigint AS requests,
		(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens)::bigint AS tokens
	FROM usage_api_key_daily
	WHERE bucket_date >= `)
			_, _ = sb.WriteString(startArg)
			_, _ = sb.WriteString("::date AND bucket_date < ")
			_, _ = sb.WriteString(endArg)
			_, _ = sb.WriteString("::date")
		}
		for _, hr := range split.hourlyRanges {
			beginBranch()
			tzArg := ensureTZArg()
			args = append(args, hr.start, hr.end)
			startArg := "$" + strconv.Itoa(len(args)-1)
			endArg := "$" + strconv.Itoa(len(args))
			_, _ = sb.WriteString(`	SELECT
		TO_CHAR(bucket_start AT TIME ZONE `)
			_, _ = sb.WriteString(tzArg)
			_, _ = sb.WriteString(`, 'YYYY-MM-DD') AS date,
		api_key_id,
		total_requests::bigint AS requests,
		(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens)::bigint AS tokens
	FROM usage_api_key_hourly
	WHERE bucket_start >= `)
			_, _ = sb.WriteString(startArg)
			_, _ = sb.WriteString(" AND bucket_start < ")
			_, _ = sb.WriteString(endArg)
		}
	} else {
		beginBranch()
		tzArg := ensureTZArg()
		args = append(args, window.from, window.cutoff)
		startArg := "$" + strconv.Itoa(len(args)-1)
		endArg := "$" + strconv.Itoa(len(args))
		_, _ = sb.WriteString(`	SELECT
		TO_CHAR(bucket_start AT TIME ZONE `)
		_, _ = sb.WriteString(tzArg)
		_, _ = sb.WriteString(`, 'YYYY-MM-DD HH24:00') AS date,
		api_key_id,
		total_requests::bigint AS requests,
		(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens)::bigint AS tokens
	FROM usage_api_key_hourly
	WHERE bucket_start >= `)
		_, _ = sb.WriteString(startArg)
		_, _ = sb.WriteString(" AND bucket_start < ")
		_, _ = sb.WriteString(endArg)
	}

	rawDateFmtLiteral := "'YYYY-MM-DD'"
	if granularity == "hour" {
		rawDateFmtLiteral = "'YYYY-MM-DD HH24:00'"
	}
	for _, raw := range window.rawRangesForEnd(endTime) {
		beginBranch()
		tzArg := ensureTZArg()
		args = append(args, raw.start)
		startArg := "$" + strconv.Itoa(len(args))
		_, _ = sb.WriteString(`	SELECT
		TO_CHAR(created_at AT TIME ZONE `)
		_, _ = sb.WriteString(tzArg)
		_, _ = sb.WriteString(", ")
		_, _ = sb.WriteString(rawDateFmtLiteral)
		_, _ = sb.WriteString(`) AS date,
		api_key_id,
		COUNT(*)::bigint AS requests,
		COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint AS tokens
	FROM usage_logs
	WHERE created_at >= `)
		_, _ = sb.WriteString(startArg)
		if !raw.end.IsZero() {
			args = append(args, raw.end)
			endArg := "$" + strconv.Itoa(len(args))
			_, _ = sb.WriteString(" AND created_at < ")
			_, _ = sb.WriteString(endArg)
		}
		_, _ = sb.WriteString("\n\tGROUP BY 1, 2")
	}

	args = append(args, limit)
	limitArg := "$" + strconv.Itoa(len(args))
	_, _ = sb.WriteString(`
),
combined AS MATERIALIZED (
	SELECT
		date,
		api_key_id,
		COALESCE(SUM(requests), 0)::bigint AS requests,
		COALESCE(SUM(tokens), 0)::bigint AS tokens
	FROM parts
	GROUP BY date, api_key_id
),
top_keys AS (
	SELECT api_key_id
	FROM combined
	GROUP BY api_key_id
	ORDER BY SUM(tokens) DESC, api_key_id ASC
	LIMIT `)
	_, _ = sb.WriteString(limitArg)
	_, _ = sb.WriteString(`
)
SELECT
	c.date,
	c.api_key_id,
	COALESCE(k.name, '') AS key_name,
	c.requests,
	c.tokens
FROM combined c
JOIN top_keys tk ON tk.api_key_id = c.api_key_id
LEFT JOIN api_keys k ON k.id = c.api_key_id
ORDER BY c.date ASC, c.tokens DESC, c.api_key_id ASC`)

	return sb.String(), args
}

func (r *usageLogRepository) GetAPIKeyUsageTrendWithRollups(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) ([]APIKeyUsageTrendPoint, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || (granularity != "hour" && granularity != "day") || limit <= 0 || !endTime.After(startTime) {
		return nil, false, nil
	}
	var (
		result  []APIKeyUsageTrendPoint
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok := snap.getDimensionCoverageWindow(ctx, startTime, endTime, rollupCoverageColAPIKey)
		if !ok {
			return nil
		}
		query, args := buildAPIKeyUsageTrendRollupQuery(window, endTime, granularity, timezone.Name(), limit)
		rows, err := snap.sql.QueryContext(ctx, query, args...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		points := make([]APIKeyUsageTrendPoint, 0)
		for rows.Next() {
			var p APIKeyUsageTrendPoint
			if err := rows.Scan(&p.Date, &p.APIKeyID, &p.KeyName, &p.Requests, &p.Tokens); err != nil {
				return err
			}
			points = append(points, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		result = points
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getAccountSummaryStatsWithRollups(ctx context.Context, filters UsageLogFilters) (*UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	if !end.After(start) {
		return nil, false, nil
	}
	var (
		stats   *UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, start, end, rollupCoverageColAccount)
		if !ok || txAborted {
			return nil
		}
		accountCostExpr := "COALESCE(SUM(account_cost), 0)"
		if filters.OmitAccountCost {
			accountCostExpr = "0::double precision"
		}
		query := fmt.Sprintf(`
			SELECT
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				%s,
				COALESCE(SUM(total_duration_ms), 0)::bigint,
				COALESCE(SUM(duration_count), 0)::bigint
			FROM usage_account_hourly
			WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3
		`, accountCostExpr)
		accArgs := []any{filters.AccountID, window.from, window.cutoff}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(accArgs)+1); hasExcl {
			query += excl
			accArgs = append(accArgs, exclArg)
		}
		acc := &UsageStats{}
		var accountCost float64
		var totalDurationMs, durationCount int64
		if err := scanSingleRow(
			ctx, snap.sql, query, accArgs,
			&acc.TotalRequests,
			&acc.TotalInputTokens,
			&acc.TotalOutputTokens,
			&acc.TotalCacheCreationTokens,
			&acc.TotalCacheReadTokens,
			&acc.TotalCost,
			&acc.TotalActualCost,
			&accountCost,
			&totalDurationMs,
			&durationCount,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		acc.TotalAccountCost = &accountCost

		for _, raw := range window.rawRangesForEnd(end) {
			rawFilters := filters
			rawStart, rawEnd := raw.start, raw.end
			rawFilters.StartTime, rawFilters.EndTime = &rawStart, &rawEnd
			part, partDurMs, partDurCnt, err := snap.queryUsageStatsSummaryWithDuration(ctx, rawFilters)
			if err != nil {
				return err
			}
			mergeUsageStats(acc, part)
			totalDurationMs += partDurMs
			durationCount += partDurCnt
		}

		acc.TotalCacheTokens = acc.TotalCacheCreationTokens + acc.TotalCacheReadTokens
		acc.TotalTokens = acc.TotalInputTokens + acc.TotalOutputTokens + acc.TotalCacheTokens
		if durationCount > 0 {
			acc.AverageDurationMs = float64(totalDurationMs) / float64(durationCount)
		}
		stats = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return stats, covered, nil
}

func (r *usageLogRepository) getAccountUsageTrendWithRollups(ctx context.Context, startTime, endTime time.Time, granularity string, filters UsageLogFilters) ([]TrendDataPoint, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	var (
		result  []TrendDataPoint
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColAccount)
		if !ok || txAborted {
			return nil
		}
		trendQuery := `
			SELECT bucket_start, total_requests, input_tokens, output_tokens,
			       cache_creation_tokens, cache_read_tokens, total_cost, actual_cost
			FROM usage_account_hourly
			WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3`
		trendArgs := []any{filters.AccountID, window.from, window.cutoff}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(trendArgs)+1); hasExcl {
			trendQuery += excl
			trendArgs = append(trendArgs, exclArg)
		}
		trendQuery += "\n\t\t\tORDER BY bucket_start ASC"
		rows, err := snap.sql.QueryContext(ctx, trendQuery, trendArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		byDate := make(map[string]TrendDataPoint)
		merge := func(p TrendDataPoint) {
			row := byDate[p.Date]
			row.Date = p.Date
			row.Requests += p.Requests
			row.InputTokens += p.InputTokens
			row.OutputTokens += p.OutputTokens
			row.CacheCreationTokens += p.CacheCreationTokens
			row.CacheReadTokens += p.CacheReadTokens
			row.TotalTokens += p.TotalTokens
			row.Cost += p.Cost
			row.ActualCost += p.ActualCost
			byDate[p.Date] = row
		}
		for rows.Next() {
			var bucketStart time.Time
			var reqs, inTok, outTok, ccTok, crTok int64
			var cost, actualCost float64
			if err := rows.Scan(&bucketStart, &reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actualCost); err != nil {
				return err
			}
			merge(TrendDataPoint{
				Date:                formatRollupDate(bucketStart, granularity),
				Requests:            reqs,
				InputTokens:         inTok,
				OutputTokens:        outTok,
				CacheCreationTokens: ccTok,
				CacheReadTokens:     crTok,
				TotalTokens:         inTok + outTok + ccTok + crTok,
				Cost:                cost,
				ActualCost:          actualCost,
			})
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getUsageTrendWithFilters(ctx, raw.start, raw.end, granularity, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.ModelFilterSource, filters.RequestType, filters.Stream, filters.BillingType, filters.BillingMode, filters.UpstreamModelMismatch, filters.NativeCompactionV2)
			if err != nil {
				return err
			}
			for _, p := range part {
				merge(p)
			}
		}

		out := make([]TrendDataPoint, 0, len(byDate))
		for _, p := range byDate {
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getAPIKeyModelStatsWithRollups(ctx context.Context, startTime, endTime time.Time, filters UsageLogFilters) ([]ModelStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) || filters.APIKeyID <= 0 {
		return nil, false, nil
	}
	var (
		result  []ModelStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColAPIKeyModel)
		if !ok || txAborted {
			return nil
		}

		byModel := make(map[string]ModelStat)
		merge := func(m ModelStat) {
			row := byModel[m.Model]
			row.Model = m.Model
			row.Requests += m.Requests
			row.InputTokens += m.InputTokens
			row.OutputTokens += m.OutputTokens
			row.CacheCreationTokens += m.CacheCreationTokens
			row.CacheReadTokens += m.CacheReadTokens
			row.TotalTokens += m.TotalTokens
			row.Cost += m.Cost
			row.ActualCost += m.ActualCost
			row.AccountCost += m.AccountCost
			byModel[m.Model] = row
		}
		scanRows := func(rows *sql.Rows) error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var m ModelStat
				if err := rows.Scan(
					&m.Model, &m.Requests, &m.InputTokens, &m.OutputTokens,
					&m.CacheCreationTokens, &m.CacheReadTokens,
					&m.Cost, &m.ActualCost, &m.AccountCost,
				); err != nil {
					return err
				}
				m.TotalTokens = m.InputTokens + m.OutputTokens + m.CacheCreationTokens + m.CacheReadTokens
				if filters.OmitAccountCost {
					m.AccountCost = 0
				}
				merge(m)
			}
			return rows.Err()
		}

		split := window.coveredDailyHourlySplit()
		for _, dr := range split.dailyRanges {
			dailyQuery := `
				SELECT
					model,
					COALESCE(SUM(total_requests), 0)::bigint,
					COALESCE(SUM(input_tokens), 0)::bigint,
					COALESCE(SUM(output_tokens), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(cache_read_tokens), 0)::bigint,
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(account_cost), 0)
				FROM usage_api_key_model_daily
				WHERE api_key_id = $1 AND bucket_date >= $2::date AND bucket_date < $3::date`
			dailyArgs := []any{filters.APIKeyID, dr.startDate, dr.endDate}
			if filters.UserID > 0 {
				dailyQuery += " AND user_id = $4"
				dailyArgs = append(dailyArgs, filters.UserID)
			}
			dailyQuery += " GROUP BY model"
			rows, err := snap.sql.QueryContext(ctx, dailyQuery, dailyArgs...)
			if err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			if err := scanRows(rows); err != nil {
				return err
			}
		}

		for _, hr := range split.hourlyRanges {
			hourlyQuery := `
				SELECT
					model,
					COALESCE(SUM(total_requests), 0)::bigint,
					COALESCE(SUM(input_tokens), 0)::bigint,
					COALESCE(SUM(output_tokens), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(cache_read_tokens), 0)::bigint,
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(account_cost), 0)
				FROM usage_api_key_model_hourly
				WHERE api_key_id = $1 AND bucket_start >= $2 AND bucket_start < $3`
			hourlyArgs := []any{filters.APIKeyID, hr.start, hr.end}
			if filters.UserID > 0 {
				hourlyQuery += " AND user_id = $4"
				hourlyArgs = append(hourlyArgs, filters.UserID)
			}
			hourlyQuery += " GROUP BY model"
			rows, err := snap.sql.QueryContext(ctx, hourlyQuery, hourlyArgs...)
			if err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			if err := scanRows(rows); err != nil {
				return err
			}
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getModelStatsWithFiltersBySourceWithOptions(ctx, raw.start, raw.end, filters.UserID, filters.APIKeyID, 0, 0, "", nil, nil, nil, usagestats.ModelSourceRequested, "", nil, nil, filters.OmitAccountCost)
			if err != nil {
				return err
			}
			for _, m := range part {
				merge(m)
			}
		}

		out := make([]ModelStat, 0, len(byModel))
		for _, m := range byModel {
			out = append(out, m)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].TotalTokens != out[j].TotalTokens {
				return out[i].TotalTokens > out[j].TotalTokens
			}
			return out[i].Model < out[j].Model
		})
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getAccountModelStatsWithRollups(ctx context.Context, startTime, endTime time.Time, filters UsageLogFilters, source string) ([]ModelStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	dimType := groupDimTypeForModelSource(source)
	coverageCol := rollupCoverageColAccountDim
	if dimType != "model" {
		coverageCol = rollupCoverageColAccountDimExt
	}
	var (
		result  []ModelStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, coverageCol)
		if !ok || txAborted {
			return nil
		}
		query := `
			SELECT
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_account_hourly_dimensions
			WHERE account_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = $4`
		args := []any{filters.AccountID, window.from, window.cutoff, dimType}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(args)+1); hasExcl {
			query += excl
			args = append(args, exclArg)
		}
		query += "\n\t\t\tGROUP BY dimension_key"
		rows, err := snap.sql.QueryContext(ctx, query, args...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		byModel := make(map[string]ModelStat)
		merge := func(m ModelStat) {
			row := byModel[m.Model]
			row.Model = m.Model
			row.Requests += m.Requests
			row.InputTokens += m.InputTokens
			row.OutputTokens += m.OutputTokens
			row.CacheCreationTokens += m.CacheCreationTokens
			row.CacheReadTokens += m.CacheReadTokens
			row.TotalTokens += m.TotalTokens
			row.Cost += m.Cost
			row.ActualCost += m.ActualCost
			row.AccountCost += m.AccountCost
			byModel[m.Model] = row
		}
		for rows.Next() {
			var m ModelStat
			if err := rows.Scan(
				&m.Model, &m.Requests, &m.InputTokens, &m.OutputTokens,
				&m.CacheCreationTokens, &m.CacheReadTokens,
				&m.Cost, &m.ActualCost, &m.AccountCost,
			); err != nil {
				return err
			}
			m.TotalTokens = m.InputTokens + m.OutputTokens + m.CacheCreationTokens + m.CacheReadTokens
			if filters.OmitAccountCost {
				m.AccountCost = 0
			}
			merge(m)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getModelStatsWithFiltersBySourceWithOptions(ctx, raw.start, raw.end, 0, 0, filters.AccountID, 0, "", nil, nil, nil, source, "", nil, nil, filters.OmitAccountCost)
			if err != nil {
				return err
			}
			for _, m := range part {
				merge(m)
			}
		}

		out := make([]ModelStat, 0, len(byModel))
		for _, m := range byModel {
			out = append(out, m)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].TotalTokens != out[j].TotalTokens {
				return out[i].TotalTokens > out[j].TotalTokens
			}
			return out[i].Model < out[j].Model
		})
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) queryRawDurationSummaryByAccount(ctx context.Context, start, end time.Time, accountID int64) (float64, int64, error) {
	var total float64
	var count int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT COALESCE(SUM(duration_ms), 0), COUNT(duration_ms) FROM usage_logs WHERE account_id = $1 AND created_at >= $2 AND created_at < $3",
		[]any{accountID, start, end},
		&total,
		&count,
	); err != nil {
		return 0, 0, err
	}
	return total, count, nil
}

func (r *usageLogRepository) getAccountStatsSummaryAndEndpointsWithRollups(ctx context.Context, filters UsageLogFilters) (*UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || filters.StartTime == nil || filters.EndTime == nil {
		return nil, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	if !end.After(start) {
		return nil, false, nil
	}
	wantTotals := filters.StatsScope != usagestats.StatsScopeEndpoints
	var dimTypes []string
	var dimCoverageCol string
	if filters.StatsScope == usagestats.StatsScopeEndpoints {
		dimTypes = []string{"inbound_endpoint"}
		dimCoverageCol = rollupCoverageColAccountDim
	} else {
		dimTypes = []string{"inbound_endpoint", "upstream_endpoint", "endpoint_path"}
		dimCoverageCol = rollupCoverageColAccountDimExt
	}

	var (
		stats   *UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		dimWin, dimOK, dimAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, start, end, dimCoverageCol)
		if !dimOK || dimAborted {
			return nil
		}
		window := dimWin
		if wantTotals {
			accWin, accOK, accAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, start, end, rollupCoverageColAccount)
			if !accOK || accAborted {
				return nil
			}
			joint, ok := intersectRollupWindows(accWin, dimWin, defaultRollupMaxMissingHours)
			if !ok {
				return nil
			}
			window = joint
		}

		acc := &UsageStats{}
		var totalDuration float64
		var durationCount int64
		if wantTotals {
			accountCostExpr := "COALESCE(SUM(account_cost), 0)"
			if filters.OmitAccountCost {
				accountCostExpr = "0::double precision"
			}
			sumQuery := fmt.Sprintf(`
				SELECT
					COALESCE(SUM(total_requests), 0)::bigint,
					COALESCE(SUM(input_tokens), 0)::bigint,
					COALESCE(SUM(output_tokens), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(cache_read_tokens), 0)::bigint,
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					%s,
					COALESCE(SUM(total_duration_ms), 0)::bigint,
					COALESCE(SUM(duration_count), 0)::bigint
				FROM usage_account_hourly
				WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3`, accountCostExpr)
			sumArgs := []any{filters.AccountID, window.from, window.cutoff}
			if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(sumArgs)+1); hasExcl {
				sumQuery += excl
				sumArgs = append(sumArgs, exclArg)
			}
			var reqs, inTok, outTok, ccTok, crTok, durMs, durCnt int64
			var cost, actualCost, accountCost float64
			if err := scanSingleRow(
				ctx, snap.sql, sumQuery, sumArgs,
				&reqs, &inTok, &outTok, &ccTok, &crTok,
				&cost, &actualCost, &accountCost, &durMs, &durCnt,
			); err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			addUsageMetric(acc, dashboardRollupMetric{
				Requests:      reqs,
				InputTokens:   inTok,
				OutputTokens:  outTok,
				CacheCreation: ccTok,
				CacheRead:     crTok,
				Cost:          cost,
				ActualCost:    actualCost,
				AccountCost:   accountCost,
			})
			totalDuration += float64(durMs)
			durationCount += durCnt
		}

		epQuery := `
			SELECT
				dimension_type,
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_account_hourly_dimensions
			WHERE account_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = ANY($4::text[])`
		epArgs := []any{filters.AccountID, window.from, window.cutoff, pq.Array(dimTypes)}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(epArgs)+1); hasExcl {
			epQuery += excl
			epArgs = append(epArgs, exclArg)
		}
		epQuery += "\n\t\t\tGROUP BY dimension_type, dimension_key"

		rows, err := snap.sql.QueryContext(ctx, epQuery, epArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var (
				dimType, dimKey              string
				reqs, totalTok               int64
				cost, actualCost, accountCos float64
			)
			if err := rows.Scan(&dimType, &dimKey, &reqs, &totalTok, &cost, &actualCost, &accountCos); err != nil {
				return err
			}
			if filters.OmitAccountCost {
				accountCos = 0
			}
			ep := usagestats.EndpointStat{
				Endpoint:    dimKey,
				Requests:    reqs,
				TotalTokens: totalTok,
				Cost:        cost,
				ActualCost:  actualCost,
				AccountCost: accountCos,
			}
			switch dimType {
			case "inbound_endpoint":
				acc.Endpoints = append(acc.Endpoints, ep)
			case "upstream_endpoint":
				acc.UpstreamEndpoints = append(acc.UpstreamEndpoints, ep)
			case "endpoint_path":
				acc.EndpointPaths = append(acc.EndpointPaths, ep)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		acc.Endpoints = consolidateEndpointStats(acc.Endpoints)
		acc.UpstreamEndpoints = consolidateEndpointStats(acc.UpstreamEndpoints)
		acc.EndpointPaths = consolidateEndpointStats(acc.EndpointPaths)

		for _, raw := range window.rawRangesForEnd(end) {
			rawFilters := filters
			rawStart, rawEnd := raw.start, raw.end
			rawFilters.StartTime, rawFilters.EndTime = &rawStart, &rawEnd
			part, err := snap.getStatsWithFiltersRaw(ctx, rawFilters)
			if err != nil {
				return err
			}
			if filters.OmitAccountCost && part != nil {
				part.TotalAccountCost = ptrFloat64(0)
				for i := range part.Endpoints {
					part.Endpoints[i].AccountCost = 0
				}
				for i := range part.UpstreamEndpoints {
					part.UpstreamEndpoints[i].AccountCost = 0
				}
				for i := range part.EndpointPaths {
					part.EndpointPaths[i].AccountCost = 0
				}
			}
			mergeUsageStats(acc, part)
			if wantTotals {
				rawDur, rawCnt, err := snap.queryRawDurationSummaryByAccount(ctx, rawStart, rawEnd, filters.AccountID)
				if err != nil {
					return err
				}
				totalDuration += rawDur
				durationCount += rawCnt
			}
		}
		if durationCount > 0 {
			acc.AverageDurationMs = totalDuration / float64(durationCount)
		}
		sortEndpointStatsForRollup(acc.Endpoints)
		sortEndpointStatsForRollup(acc.UpstreamEndpoints)
		sortEndpointStatsForRollup(acc.EndpointPaths)
		acc.TotalTokens = acc.TotalInputTokens + acc.TotalOutputTokens + acc.TotalCacheTokens
		if acc.TotalAccountCost == nil {
			acc.TotalAccountCost = ptrFloat64(0)
		}
		stats = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return stats, covered, nil
}

func (r *usageLogRepository) getAccountEndpointStatsWithRollups(ctx context.Context, startTime, endTime time.Time, accountID int64, endpointColumn string) ([]EndpointStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) || accountID <= 0 {
		return nil, false, nil
	}
	if endpointColumn != "inbound_endpoint" && endpointColumn != "upstream_endpoint" {
		return nil, false, nil
	}
	var (
		result  []EndpointStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColAccountDim)
		if !ok || txAborted {
			return nil
		}
		query := `
			SELECT
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_account_hourly_dimensions
			WHERE account_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = $4`
		args := []any{accountID, window.from, window.cutoff, endpointColumn}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(args)+1); hasExcl {
			query += excl
			args = append(args, exclArg)
		}
		query += "\n\t\t\tGROUP BY dimension_key"
		rows, err := snap.sql.QueryContext(ctx, query, args...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		var acc []EndpointStat
		for rows.Next() {
			var row EndpointStat
			if err := rows.Scan(&row.Endpoint, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost, &row.AccountCost); err != nil {
				return err
			}
			acc = append(acc, row)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getEndpointStatsByColumnWithFilters(ctx, endpointColumn, raw.start, raw.end, 0, 0, accountID, 0, "", "", nil, nil, nil, "")
			if err != nil {
				return err
			}
			acc = append(acc, part...)
		}
		acc = consolidateEndpointStats(acc)
		sortEndpointStatsForRollup(acc)
		if acc == nil {
			acc = make([]EndpointStat, 0)
		}
		result = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func groupDimTypeForModelSource(source string) string {
	switch usagestats.NormalizeModelSource(source) {
	case usagestats.ModelSourceUpstream:
		return "model_upstream"
	case usagestats.ModelSourceMapping:
		return "model_mapping"
	default:
		return "model"
	}
}

func (r *usageLogRepository) queryRawDurationSummaryByGroup(ctx context.Context, start, end time.Time, groupID int64) (float64, int64, error) {
	var total float64
	var count int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT COALESCE(SUM(duration_ms), 0), COUNT(duration_ms) FROM usage_logs WHERE group_id = $1 AND created_at >= $2 AND created_at < $3",
		[]any{groupID, start, end},
		&total,
		&count,
	); err != nil {
		return 0, 0, err
	}
	return total, count, nil
}

func (r *usageLogRepository) getGroupStatsSummaryAndEndpointsWithRollups(ctx context.Context, filters UsageLogFilters) (*UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || filters.StartTime == nil || filters.EndTime == nil {
		return nil, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	if !end.After(start) {
		return nil, false, nil
	}
	wantTotals := filters.StatsScope != usagestats.StatsScopeEndpoints
	wantEndpoints := filters.StatsScope != usagestats.StatsScopeSummary
	var dimTypes []string
	switch filters.StatsScope {
	case usagestats.StatsScopeSummary:
		dimTypes = []string{"summary"}
	case usagestats.StatsScopeEndpoints:
		dimTypes = []string{"inbound_endpoint"}
	default:
		dimTypes = []string{"summary", "inbound_endpoint", "upstream_endpoint", "endpoint_path"}
	}

	var (
		stats   *UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, start, end, rollupCoverageColGroupDim)
		if !ok || txAborted {
			return nil
		}
		grpStatsQuery := `
			SELECT
				dimension_type,
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0),
				COALESCE(SUM(total_duration_ms), 0)::bigint,
				COALESCE(SUM(duration_count), 0)::bigint
			FROM usage_group_hourly_dimensions
			WHERE group_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = ANY($4::text[])`
		grpStatsArgs := []any{filters.GroupID, window.from, window.cutoff, pq.Array(dimTypes)}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(grpStatsArgs)+1); hasExcl {
			grpStatsQuery += excl
			grpStatsArgs = append(grpStatsArgs, exclArg)
		}
		grpStatsQuery += "\n\t\t\tGROUP BY dimension_type, dimension_key"
		rows, err := snap.sql.QueryContext(ctx, grpStatsQuery, grpStatsArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		acc := &UsageStats{}
		var totalDuration float64
		var durationCount int64
		for rows.Next() {
			var (
				dimType, dimKey                   string
				reqs, inTok, outTok, ccTok, crTok int64
				cost, actualCost, accountCost     float64
				durMs, durCnt                     int64
			)
			if err := rows.Scan(
				&dimType, &dimKey,
				&reqs, &inTok, &outTok, &ccTok, &crTok,
				&cost, &actualCost, &accountCost,
				&durMs, &durCnt,
			); err != nil {
				return err
			}
			if filters.OmitAccountCost {
				accountCost = 0
			}
			if dimType == "summary" {
				addUsageMetric(acc, dashboardRollupMetric{
					Requests:      reqs,
					InputTokens:   inTok,
					OutputTokens:  outTok,
					CacheCreation: ccTok,
					CacheRead:     crTok,
					Cost:          cost,
					ActualCost:    actualCost,
					AccountCost:   accountCost,
				})
				totalDuration += float64(durMs)
				durationCount += durCnt
				continue
			}
			ep := usagestats.EndpointStat{
				Endpoint:    dimKey,
				Requests:    reqs,
				TotalTokens: inTok + outTok + ccTok + crTok,
				Cost:        cost,
				ActualCost:  actualCost,
				AccountCost: accountCost,
			}
			switch dimType {
			case "inbound_endpoint":
				acc.Endpoints = append(acc.Endpoints, ep)
			case "upstream_endpoint":
				acc.UpstreamEndpoints = append(acc.UpstreamEndpoints, ep)
			case "endpoint_path":
				acc.EndpointPaths = append(acc.EndpointPaths, ep)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if wantEndpoints {
			acc.Endpoints = consolidateEndpointStats(acc.Endpoints)
			acc.UpstreamEndpoints = consolidateEndpointStats(acc.UpstreamEndpoints)
			acc.EndpointPaths = consolidateEndpointStats(acc.EndpointPaths)
		}

		for _, raw := range window.rawRangesForEnd(end) {
			rawFilters := filters
			rawStart, rawEnd := raw.start, raw.end
			rawFilters.StartTime, rawFilters.EndTime = &rawStart, &rawEnd
			part, err := snap.getStatsWithFiltersRaw(ctx, rawFilters)
			if err != nil {
				return err
			}
			if filters.OmitAccountCost && part != nil {
				part.TotalAccountCost = ptrFloat64(0)
			}
			mergeUsageStats(acc, part)
			if wantTotals {
				rawDur, rawCnt, err := snap.queryRawDurationSummaryByGroup(ctx, rawStart, rawEnd, filters.GroupID)
				if err != nil {
					return err
				}
				totalDuration += rawDur
				durationCount += rawCnt
			}
		}
		if durationCount > 0 {
			acc.AverageDurationMs = totalDuration / float64(durationCount)
		}
		sortEndpointStatsForRollup(acc.Endpoints)
		sortEndpointStatsForRollup(acc.UpstreamEndpoints)
		sortEndpointStatsForRollup(acc.EndpointPaths)
		acc.TotalTokens = acc.TotalInputTokens + acc.TotalOutputTokens + acc.TotalCacheTokens
		if acc.TotalAccountCost == nil {
			acc.TotalAccountCost = ptrFloat64(0)
		}
		stats = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return stats, covered, nil
}

func (r *usageLogRepository) getGroupUsageTrendWithRollups(ctx context.Context, startTime, endTime time.Time, granularity string, filters UsageLogFilters) ([]TrendDataPoint, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	var (
		result  []TrendDataPoint
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColGroupDim)
		if !ok || txAborted {
			return nil
		}
		grpTrendQuery := `
			SELECT bucket_start, total_requests, input_tokens, output_tokens,
			       cache_creation_tokens, cache_read_tokens, total_cost, actual_cost
			FROM usage_group_hourly_dimensions
			WHERE group_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = 'summary'`
		grpTrendArgs := []any{filters.GroupID, window.from, window.cutoff}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(grpTrendArgs)+1); hasExcl {
			grpTrendQuery += excl
			grpTrendArgs = append(grpTrendArgs, exclArg)
		}
		grpTrendQuery += "\n\t\t\tORDER BY bucket_start ASC"
		rows, err := snap.sql.QueryContext(ctx, grpTrendQuery, grpTrendArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		byDate := make(map[string]TrendDataPoint)
		merge := func(p TrendDataPoint) {
			row := byDate[p.Date]
			row.Date = p.Date
			row.Requests += p.Requests
			row.InputTokens += p.InputTokens
			row.OutputTokens += p.OutputTokens
			row.CacheCreationTokens += p.CacheCreationTokens
			row.CacheReadTokens += p.CacheReadTokens
			row.TotalTokens += p.TotalTokens
			row.Cost += p.Cost
			row.ActualCost += p.ActualCost
			byDate[p.Date] = row
		}
		for rows.Next() {
			var bucketStart time.Time
			var reqs, inTok, outTok, ccTok, crTok int64
			var cost, actualCost float64
			if err := rows.Scan(&bucketStart, &reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actualCost); err != nil {
				return err
			}
			merge(TrendDataPoint{
				Date:                formatRollupDate(bucketStart, granularity),
				Requests:            reqs,
				InputTokens:         inTok,
				OutputTokens:        outTok,
				CacheCreationTokens: ccTok,
				CacheReadTokens:     crTok,
				TotalTokens:         inTok + outTok + ccTok + crTok,
				Cost:                cost,
				ActualCost:          actualCost,
			})
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getUsageTrendWithFilters(ctx, raw.start, raw.end, granularity, filters.UserID, filters.APIKeyID, filters.AccountID, filters.GroupID, filters.Model, filters.ModelFilterSource, filters.RequestType, filters.Stream, filters.BillingType, filters.BillingMode, filters.UpstreamModelMismatch, filters.NativeCompactionV2)
			if err != nil {
				return err
			}
			for _, p := range part {
				merge(p)
			}
		}

		out := make([]TrendDataPoint, 0, len(byDate))
		for _, p := range byDate {
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getGroupModelStatsWithRollups(ctx context.Context, startTime, endTime time.Time, filters UsageLogFilters, source string) ([]ModelStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	dimType := groupDimTypeForModelSource(source)
	var (
		result  []ModelStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColGroupDim)
		if !ok || txAborted {
			return nil
		}
		grpModelQuery := `
			SELECT
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_group_hourly_dimensions
			WHERE group_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = $4`
		grpModelArgs := []any{filters.GroupID, window.from, window.cutoff, dimType}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(grpModelArgs)+1); hasExcl {
			grpModelQuery += excl
			grpModelArgs = append(grpModelArgs, exclArg)
		}
		grpModelQuery += "\n\t\t\tGROUP BY dimension_key"
		rows, err := snap.sql.QueryContext(ctx, grpModelQuery, grpModelArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		byModel := make(map[string]ModelStat)
		merge := func(m ModelStat) {
			row := byModel[m.Model]
			row.Model = m.Model
			row.Requests += m.Requests
			row.InputTokens += m.InputTokens
			row.OutputTokens += m.OutputTokens
			row.CacheCreationTokens += m.CacheCreationTokens
			row.CacheReadTokens += m.CacheReadTokens
			row.TotalTokens += m.TotalTokens
			row.Cost += m.Cost
			row.ActualCost += m.ActualCost
			row.AccountCost += m.AccountCost
			byModel[m.Model] = row
		}
		for rows.Next() {
			var m ModelStat
			if err := rows.Scan(
				&m.Model, &m.Requests, &m.InputTokens, &m.OutputTokens,
				&m.CacheCreationTokens, &m.CacheReadTokens,
				&m.Cost, &m.ActualCost, &m.AccountCost,
			); err != nil {
				return err
			}
			m.TotalTokens = m.InputTokens + m.OutputTokens + m.CacheCreationTokens + m.CacheReadTokens
			if filters.OmitAccountCost {
				m.AccountCost = 0
			}
			merge(m)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getModelStatsWithFiltersBySourceWithOptions(ctx, raw.start, raw.end, 0, 0, 0, filters.GroupID, "", nil, nil, nil, source, "", nil, nil, filters.OmitAccountCost)
			if err != nil {
				return err
			}
			for _, m := range part {
				merge(m)
			}
		}

		out := make([]ModelStat, 0, len(byModel))
		for _, m := range byModel {
			out = append(out, m)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].TotalTokens != out[j].TotalTokens {
				return out[i].TotalTokens > out[j].TotalTokens
			}
			return out[i].Model < out[j].Model
		})
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getSingleGroupStatsWithRollups(ctx context.Context, startTime, endTime time.Time, filters UsageLogFilters) ([]usagestats.GroupStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	var (
		result  []usagestats.GroupStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColGroupDim)
		if !ok || txAborted {
			return nil
		}
		var (
			reqs, inTok, outTok, ccTok, crTok int64
			cost, actualCost, accountCost     float64
		)
		singleGrpQuery := `
			SELECT
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_group_hourly_dimensions
			WHERE group_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = 'summary'`
		singleGrpArgs := []any{filters.GroupID, window.from, window.cutoff}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(singleGrpArgs)+1); hasExcl {
			singleGrpQuery += excl
			singleGrpArgs = append(singleGrpArgs, exclArg)
		}
		if err := scanSingleRow(ctx, snap.sql, singleGrpQuery, singleGrpArgs,
			&reqs, &inTok, &outTok, &ccTok, &crTok,
			&cost, &actualCost, &accountCost,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		if filters.OmitAccountCost {
			accountCost = 0
		}
		agg := usagestats.GroupStat{
			GroupID:     filters.GroupID,
			Requests:    reqs,
			TotalTokens: inTok + outTok + ccTok + crTok,
			Cost:        cost,
			ActualCost:  actualCost,
			AccountCost: accountCost,
		}
		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getGroupStatsWithFilters(ctx, raw.start, raw.end, 0, 0, 0, filters.GroupID, "", nil, nil, nil, "", nil, nil, filters.OmitAccountCost)
			if err != nil {
				return err
			}
			for _, m := range part {
				if m.GroupID != filters.GroupID {
					continue
				}
				agg.Requests += m.Requests
				agg.TotalTokens += m.TotalTokens
				agg.Cost += m.Cost
				agg.ActualCost += m.ActualCost
				agg.AccountCost += m.AccountCost
			}
		}
		if agg.Requests == 0 {
			result = []usagestats.GroupStat{}
			covered = true
			return nil
		}
		out := []usagestats.GroupStat{agg}
		if err := snap.populateGroupNames(ctx, out); err != nil {
			return err
		}
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getGroupEndpointStatsWithRollups(ctx context.Context, startTime, endTime time.Time, groupID int64, endpointColumn string) ([]EndpointStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) || groupID <= 0 {
		return nil, false, nil
	}
	if endpointColumn != "inbound_endpoint" && endpointColumn != "upstream_endpoint" {
		return nil, false, nil
	}
	var (
		result  []EndpointStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColGroupDim)
		if !ok || txAborted {
			return nil
		}
		grpEpQuery := `
			SELECT
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_group_hourly_dimensions
			WHERE group_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type = $4`
		grpEpArgs := []any{groupID, window.from, window.cutoff, endpointColumn}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(grpEpArgs)+1); hasExcl {
			grpEpQuery += excl
			grpEpArgs = append(grpEpArgs, exclArg)
		}
		grpEpQuery += "\n\t\t\tGROUP BY dimension_key"
		rows, err := snap.sql.QueryContext(ctx, grpEpQuery, grpEpArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		var acc []EndpointStat
		for rows.Next() {
			var row EndpointStat
			if err := rows.Scan(&row.Endpoint, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost, &row.AccountCost); err != nil {
				return err
			}
			acc = append(acc, row)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getEndpointStatsByColumnWithFilters(ctx, endpointColumn, raw.start, raw.end, 0, 0, 0, groupID, "", "", nil, nil, nil, "")
			if err != nil {
				return err
			}
			acc = append(acc, part...)
		}
		acc = consolidateEndpointStats(acc)
		sortEndpointStatsForRollup(acc)
		if acc == nil {
			acc = make([]EndpointStat, 0)
		}
		result = acc
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}
