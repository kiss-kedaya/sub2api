package repository

import (
	"context"
	"database/sql"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"golang.org/x/sync/errgroup"
)

// canParallelizeWave6SQLDB reports whether db is a pooled PostgreSQL *sql.DB
// safe for concurrent read queries (excluding single-connection transactions
// and strictly-ordered sqlmock test drivers).
func canParallelizeWave6SQLDB(db *sql.DB) bool {
	return isPostgresDriver(db)
}

func canParallelizeWave6SQLExecutor(exec sqlExecutor) bool {
	db, ok := exec.(*sql.DB)
	return ok && canParallelizeWave6SQLDB(db)
}

func canParallelizeWave6EntClient(ctx context.Context, client *dbent.Client) bool {
	if client == nil || dbent.TxFromContext(ctx) != nil || client.IsTx() {
		return false
	}
	sqlDB := client.DB()
	if sqlDB == nil {
		return false
	}
	return canParallelizeWave6SQLDB(sqlDB)
}

// runWave6Tasks executes fns concurrently via errgroup when parallel is true,
// or sequentially when parallel is false.
func runWave6Tasks(ctx context.Context, parallel bool, fns ...func(context.Context) error) error {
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
