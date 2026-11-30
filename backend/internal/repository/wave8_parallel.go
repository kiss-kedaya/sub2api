package repository

import (
	"context"
	"database/sql"

	"golang.org/x/sync/errgroup"
)

func canParallelizeWave8SQLDB(db *sql.DB) bool {
	return db != nil && isPostgresDriver(db)
}

func canParallelizeWave8SQLExecutor(exec sqlExecutor) bool {
	db, ok := exec.(*sql.DB)
	return ok && canParallelizeWave8SQLDB(db)
}

func canParallelizeWave8CachedParts(r *usageLogRepository, partCount int) bool {
	if r == nil || !canParallelizeWave8SQLExecutor(r.sql) {
		return false
	}
	return canParallelizeWave8StatsGate(r.statsCache, partCount)
}

func canParallelizeWave8StatsGate(cache *usageStatsCache, partCount int) bool {
	if cache == nil || cache.gate == nil {
		return true
	}
	g := cache.gate
	if partCount <= 1 {
		return true
	}
	if cap(g.slots) < partCount || g.ownerSlots < partCount || g.queueTimeout <= 0 {
		return false
	}
	return true
}

func runWave8Tasks(ctx context.Context, parallel bool, tasks ...func(context.Context) error) error {
	if len(tasks) == 0 {
		return nil
	}
	if !parallel || len(tasks) == 1 {
		for _, task := range tasks {
			if err := task(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	g, gctx := errgroup.WithContext(ctx)
	for _, task := range tasks {
		fn := task
		g.Go(func() error {
			return fn(gctx)
		})
	}
	return g.Wait()
}
