package repository

import (
	"context"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// canParallelizeEntClient reports whether client is backed by a pooled SQL
// driver and ctx carries no active Ent transaction. Transaction-derived clients
// (tx.Client()) wrap a single non-goroutine-safe txDriver and must run queries
// sequentially.
func canParallelizeEntClient(ctx context.Context, client *dbent.Client) bool {
	if client == nil || dbent.TxFromContext(ctx) != nil {
		return false
	}
	drv := client.Driver()
	if dbg, ok := drv.(*dialect.DebugDriver); ok {
		drv = dbg.Driver
	}
	_, ok := drv.(*entsql.Driver)
	return ok
}
