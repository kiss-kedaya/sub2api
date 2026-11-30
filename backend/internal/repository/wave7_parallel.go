package repository

import (
	"context"
	"database/sql"

	"golang.org/x/sync/errgroup"
)

func canParallelizeWave7SQLDB(db *sql.DB) bool {
	return isPostgresDriver(db)
}

func canParallelizeWave7SQLExecutor(exec sqlExecutor) bool {
	db, ok := exec.(*sql.DB)
	return ok && canParallelizeWave7SQLDB(db)
}

func canParallelizeWave7StatsGate(cache *usageStatsCache, partCount int) bool {
	if cache == nil || cache.gate == nil || partCount <= 1 {
		return true
	}
	g := cache.gate
	return cap(g.slots) >= partCount && g.ownerSlots >= partCount && g.queueTimeout > 0
}

func runWave7Tasks(ctx context.Context, parallel bool, fns ...func(context.Context) error) error {
	if !parallel || len(fns) <= 1 {
		for _, fn := range fns {
			if fn == nil {
				continue
			}
			if err := fn(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	g, gCtx := errgroup.WithContext(ctx)
	for _, fn := range fns {
		if fn == nil {
			continue
		}
		task := fn
		g.Go(func() error {
			return task(gCtx)
		})
	}
	return g.Wait()
}
