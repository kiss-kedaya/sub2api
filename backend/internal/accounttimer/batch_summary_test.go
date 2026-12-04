package accounttimer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
)

func batchSummaryRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"kind", "account_id", "action", "version", "execute_at", "timezone",
		"requested_by", "status", "attempts", "actual_at", "reason",
		"weekdays_only", "periods", "enabled", "updated_at", "next_check_at",
		"last_applied_state", "last_applied_at",
	})
}

func TestBatchSummaryEmptyInputSkipsDatabase(t *testing.T) {
	s, _ := testStore(t)
	for _, ids := range [][]int64{nil, {}, {0, -3}} {
		res, err := s.BatchSummary(context.Background(), ids)
		if err != nil {
			t.Fatalf("unexpected error for %v: %v", ids, err)
		}
		if len(res.Summaries) != 0 {
			t.Fatalf("expected empty summaries for %v, got %+v", ids, res.Summaries)
		}
		if !res.ServerNow.Equal(s.now()) {
			t.Fatalf("expected server_now=%v, got %v", s.now(), res.ServerNow)
		}
	}
}

func TestBatchSummaryRejectsOverCap(t *testing.T) {
	s, _ := testStore(t)
	ids := make([]int64, MaxBatchSummaryAccountIDs+1)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	if _, err := s.BatchSummary(context.Background(), ids); ErrorCode(err) != "request" {
		t.Fatalf("want request error, got %v", err)
	}
}

func TestBatchSummarySingleQueryScansPendingRecurringAndUnscheduled(t *testing.T) {
	s, m := testStore(t)
	due := time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
	updatedAt := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
	nextCheckAt := time.Date(2026, 10, 22, 0, 0, 30, 0, time.UTC)
	lastAppliedAt := time.Date(2026, 10, 21, 13, 0, 0, 0, time.UTC)
	appliedState := true

	m.ExpectQuery("(?s)FROM account_schedulable_timers.*UNION ALL.*FROM account_schedulable_recurring").
		WithArgs(pq.Array([]int64{7, 8, 9})).
		WillReturnRows(batchSummaryRows().
			AddRow("task", int64(7), "open", int64(3), due, "Asia/Shanghai", int64(1), "pending", 0, nil, "", false, []byte("[]"), false, nil, nil, nil, nil).
			AddRow("recurring", int64(8), "recurring", int64(2), updatedAt, "Asia/Shanghai", int64(1), "pending", 0, nil, "", true, []byte(`[{"start":"09:00","end":"18:00"}]`), true, updatedAt, nextCheckAt, appliedState, lastAppliedAt))

	res, err := s.BatchSummary(context.Background(), []int64{9, 7, 8, 7, -1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Summaries) != 3 {
		t.Fatalf("want 3 summaries, got %+v", res.Summaries)
	}

	s7 := res.Summaries["7"]
	if !s7.HasSchedule || len(s7.Pending) != 1 || s7.Recurring != nil {
		t.Fatalf("unexpected summary for 7: %+v", s7)
	}
	if s7.Pending[0].Action != "open" || s7.Pending[0].LocalDate != "2026-10-23" || s7.Pending[0].LocalTime != "08:00" || s7.Pending[0].Offset != "+08:00" {
		t.Fatalf("local time not filled for pending task: %+v", s7.Pending[0])
	}

	s8 := res.Summaries["8"]
	if !s8.HasSchedule || len(s8.Pending) != 0 || s8.Recurring == nil || !s8.Recurring.Enabled || !s8.Recurring.WeekdaysOnly || len(s8.Recurring.Periods) != 1 || s8.Recurring.Periods[0].Start != "09:00" {
		t.Fatalf("unexpected summary for 8: %+v", s8)
	}
	if s8.Recurring.LastAppliedState == nil || !*s8.Recurring.LastAppliedState || s8.Recurring.LastAppliedAt == nil || !s8.Recurring.LastAppliedAt.Equal(lastAppliedAt) {
		t.Fatalf("unexpected recurring last_applied fields for 8: %+v", s8.Recurring)
	}

	s9 := res.Summaries["9"]
	if s9.HasSchedule || len(s9.Pending) != 0 || s9.Recurring != nil || s9.AccountID != 9 {
		t.Fatalf("unexpected summary for unscheduled 9: %+v", s9)
	}
}

func TestBatchSummaryPropagatesQueryError(t *testing.T) {
	s, m := testStore(t)
	dbErr := errors.New("fixture query error")
	m.ExpectQuery("(?s)FROM account_schedulable_timers.*UNION ALL.*FROM account_schedulable_recurring").
		WithArgs(pq.Array([]int64{7})).
		WillReturnError(dbErr)
	if _, err := s.BatchSummary(context.Background(), []int64{7}); !errors.Is(err, dbErr) {
		t.Fatalf("want %v, got %v", dbErr, err)
	}
}
