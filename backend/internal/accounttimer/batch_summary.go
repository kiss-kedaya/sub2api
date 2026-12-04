package accounttimer

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/lib/pq"
)

// MaxBatchSummaryAccountIDs bounds a single batch-summary request so a caller
// cannot trigger unbounded IN/ANY scans across the timer tables.
const MaxBatchSummaryAccountIDs = 200

// Summary is the compact per-account schedule status rendered in table cells
// without loading per-row audit history or firing N+1 GET requests.
type Summary struct {
	AccountID   int64              `json:"account_id"`
	HasSchedule bool               `json:"has_schedule"`
	Pending     []Task             `json:"pending"`
	Recurring   *RecurringSchedule `json:"recurring,omitempty"`
}

// BatchSummaryResult maps stringified account IDs to their compact schedule summary.
type BatchSummaryResult struct {
	Summaries map[string]Summary `json:"summaries"`
	ServerNow time.Time          `json:"server_now"`
}

const batchSummarySQL = `SELECT
	'task'::text AS kind,
	account_id,
	action,
	version,
	execute_at,
	timezone,
	requested_by,
	status,
	attempts,
	actual_at,
	reason,
	FALSE AS weekdays_only,
	'[]'::jsonb AS periods,
	FALSE AS enabled,
	NULL::timestamptz AS updated_at,
	NULL::timestamptz AS next_check_at,
	NULL::boolean AS last_applied_state,
	NULL::timestamptz AS last_applied_at
FROM account_schedulable_timers
WHERE account_id = ANY($1) AND status = 'pending'
UNION ALL
SELECT
	'recurring'::text AS kind,
	account_id,
	'recurring'::text AS action,
	version,
	updated_at AS execute_at,
	timezone,
	requested_by,
	'pending'::text AS status,
	0 AS attempts,
	NULL::timestamptz AS actual_at,
	''::text AS reason,
	weekdays_only,
	periods,
	enabled,
	updated_at,
	next_check_at,
	last_applied_state,
	last_applied_at
FROM account_schedulable_recurring
WHERE account_id = ANY($1) AND enabled = TRUE
ORDER BY account_id, kind, action`

func normalizeAccountIDs(raw []int64) []int64 {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(raw))
	out := make([]int64, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// BatchSummary returns compact pending/recurring timer summaries for up to
// MaxBatchSummaryAccountIDs accounts in a single SQL query.
func (s *Store) BatchSummary(ctx context.Context, accountIDs []int64) (BatchSummaryResult, error) {
	out := BatchSummaryResult{
		Summaries: map[string]Summary{},
		ServerNow: s.now(),
	}
	if len(accountIDs) > MaxBatchSummaryAccountIDs {
		return out, invalid("request")
	}
	ids := normalizeAccountIDs(accountIDs)
	if len(ids) == 0 {
		return out, nil
	}
	for _, id := range ids {
		out.Summaries[strconv.FormatInt(id, 10)] = Summary{
			AccountID:   id,
			HasSchedule: false,
			Pending:     []Task{},
		}
	}

	rows, err := s.DB.QueryContext(ctx, batchSummarySQL, pq.Array(ids))
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			kind             string
			accountID        int64
			action           string
			version          int64
			executeAt        time.Time
			timezone         string
			requestedBy      int64
			status           string
			attempts         int
			actualAt         *time.Time
			reason           string
			weekdaysOnly     bool
			rawPeriods       []byte
			enabled          bool
			updatedAt        *time.Time
			nextCheckAt      *time.Time
			lastAppliedState *bool
			lastAppliedAt    *time.Time
		)
		if err = rows.Scan(
			&kind,
			&accountID,
			&action,
			&version,
			&executeAt,
			&timezone,
			&requestedBy,
			&status,
			&attempts,
			&actualAt,
			&reason,
			&weekdaysOnly,
			&rawPeriods,
			&enabled,
			&updatedAt,
			&nextCheckAt,
			&lastAppliedState,
			&lastAppliedAt,
		); err != nil {
			return out, err
		}

		key := strconv.FormatInt(accountID, 10)
		summary, exists := out.Summaries[key]
		if !exists {
			summary = Summary{AccountID: accountID, Pending: []Task{}}
		}

		switch kind {
		case "task":
			t := Task{
				AccountID:   accountID,
				Action:      action,
				Version:     version,
				ExecuteAt:   executeAt.UTC(),
				Timezone:    timezone,
				RequestedBy: requestedBy,
				Status:      status,
				Attempts:    attempts,
				Reason:      reason,
			}
			fillLocalTime(&t)
			if actualAt != nil {
				utc := actualAt.UTC()
				t.ActualAt = &utc
			}
			summary.Pending = append(summary.Pending, t)
			summary.HasSchedule = true
		case "recurring":
			var periods []Period
			if err = json.Unmarshal(rawPeriods, &periods); err != nil {
				return out, fmt.Errorf("decode recurring periods: %w", err)
			}
			rec := RecurringSchedule{
				AccountID:        accountID,
				Version:          version,
				Timezone:         timezone,
				WeekdaysOnly:     weekdaysOnly,
				Periods:          periods,
				RequestedBy:      requestedBy,
				Enabled:          enabled,
				LastAppliedState: lastAppliedState,
			}
			if updatedAt != nil {
				rec.UpdatedAt = updatedAt.UTC()
			}
			if nextCheckAt != nil {
				rec.NextCheckAt = nextCheckAt.UTC()
			}
			if lastAppliedAt != nil {
				utc := lastAppliedAt.UTC()
				rec.LastAppliedAt = &utc
			}
			summary.Recurring = &rec
			if rec.Enabled {
				summary.HasSchedule = true
			}
		}
		out.Summaries[key] = summary
	}
	return out, rows.Err()
}
