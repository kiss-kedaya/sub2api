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
