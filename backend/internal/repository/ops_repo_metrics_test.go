package repository

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestInsertSystemMetricsNullableIntegerMetrics(t *testing.T) {
	createdAt := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	zero := 0

	tests := []struct {
		name         string
		dbConnActive *int
		wantDBActive driver.Value
	}{
		{name: "explicit zero is preserved", dbConnActive: &zero, wantDBActive: int64(0)},
		{name: "unavailable metric remains null", dbConnActive: nil, wantDBActive: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })

			args := make([]driver.Value, 40)
			args[0] = createdAt
			args[1] = int64(1)
			for i := 4; i <= 12; i++ {
				args[i] = int64(0)
			}
			args[35] = tt.wantDBActive

			mock.ExpectExec("INSERT INTO ops_system_metrics").
				WithArgs(args...).
				WillReturnResult(sqlmock.NewResult(1, 1))

			repo := &opsRepository{db: db}
			err = repo.InsertSystemMetrics(context.Background(), &service.OpsInsertSystemMetricsInput{
				CreatedAt:    createdAt,
				DBConnActive: tt.dbConnActive,
			})
			if err != nil {
				t.Fatalf("InsertSystemMetrics: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("unmet SQL expectations: %v", err)
			}
		})
	}
}

func TestGetSystemMetricsTrendAggregatesAndPreservesNullGaps(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC)
	end := start.Add(15 * time.Minute)
	b0 := start
	b2 := start.Add(10 * time.Minute)

	cols := []string{
		"bucket",
		"cpu_avg", "cpu_peak",
		"mem_pct_avg", "mem_pct_peak",
		"mem_used_mb", "mem_total_mb",
		"goroutine_count",
		"db_conn_active", "db_conn_idle", "db_conn_waiting",
		"redis_conn_total", "redis_conn_idle",
		"concurrency_queue_depth",
		"sample_count",
	}
	rows := sqlmock.NewRows(cols).
		AddRow(b0, 34.56, 51.24, 62.12, 63.88, int64(8192), int64(16384), int64(420), int64(12), int64(8), int64(0), int64(18), int64(14), int64(2), int64(5)).
		AddRow(b2, 48.04, 66.96, 65.45, 67.05, int64(8704), int64(16384), int64(510), nil, int64(5), nil, int64(20), int64(15), int64(0), int64(5))

	mock.ExpectQuery("FROM ops_system_metrics").
		WithArgs(start, end).
		WillReturnRows(rows)

	repo := &opsRepository{db: db}
	resp, err := repo.GetSystemMetricsTrend(context.Background(), start, end, 300)
	if err != nil {
		t.Fatalf("GetSystemMetricsTrend: %v", err)
	}
	if resp.Bucket != "5m" {
		t.Fatalf("expected bucket 5m, got %q", resp.Bucket)
	}
	if len(resp.Points) != 3 {
		t.Fatalf("expected 3 buckets (0m, 5m gap, 10m), got %d", len(resp.Points))
	}

	// Bucket 0: populated and rounded to 1 decimal place.
	p0 := resp.Points[0]
	if !p0.BucketStart.Equal(b0) || p0.SampleCount != 5 {
		t.Fatalf("unexpected bucket 0 metadata: %+v", p0)
	}
	if p0.CPUUsagePercent == nil || *p0.CPUUsagePercent != 34.6 {
		t.Fatalf("expected cpu_avg 34.6, got %v", p0.CPUUsagePercent)
	}
	if p0.CPUUsagePeakPercent == nil || *p0.CPUUsagePeakPercent != 51.2 {
		t.Fatalf("expected cpu_peak 51.2, got %v", p0.CPUUsagePeakPercent)
	}
	if p0.MemoryUsedMB == nil || *p0.MemoryUsedMB != 8192 || p0.MemoryTotalMB == nil || *p0.MemoryTotalMB != 16384 {
		t.Fatalf("unexpected memory MB: used=%v total=%v", p0.MemoryUsedMB, p0.MemoryTotalMB)
	}
	if p0.DBConnWaiting == nil || *p0.DBConnWaiting != 0 {
		t.Fatalf("expected explicit zero db_conn_waiting to be preserved, got %v", p0.DBConnWaiting)
	}

	// Bucket 1 (missing collection window): must keep metric pointers nil instead of fabricating 0%.
	p1 := resp.Points[1]
	if !p1.BucketStart.Equal(start.Add(5*time.Minute)) || p1.SampleCount != 0 {
		t.Fatalf("unexpected gap bucket metadata: %+v", p1)
	}
	if p1.CPUUsagePercent != nil || p1.MemoryUsagePercent != nil || p1.GoroutineCount != nil || p1.DBConnActive != nil {
		t.Fatalf("expected nil metrics for missing collection bucket, got %+v", p1)
	}

	// Bucket 2: nullable DB fields preserved as nil alongside valid values.
	p2 := resp.Points[2]
	if p2.DBConnActive != nil || p2.DBConnWaiting != nil {
		t.Fatalf("expected nil db_conn_active/waiting, got active=%v waiting=%v", p2.DBConnActive, p2.DBConnWaiting)
	}
	if p2.ConcurrencyQueueDepth == nil || *p2.ConcurrencyQueueDepth != 0 {
		t.Fatalf("expected explicit zero concurrency_queue_depth, got %v", p2.ConcurrencyQueueDepth)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet SQL expectations: %v", err)
	}
}
