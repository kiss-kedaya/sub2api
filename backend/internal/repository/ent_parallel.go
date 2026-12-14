package repository

import (
	"context"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// canParallelizeEntClient reports whether client is backed by a pooled SQL
// driver and ctx carries no active Ent transaction. Transaction-derived clients
// (tx.Client()) wrap a single non-goroutine-safe txDriver and must run queries
// sequentially.
func canParallelizeEntClient(ctx context.Context, client *dbent.Client) bool {
	if client == nil || dbent.TxFromContext(ctx) != nil || client.IsTx() {
		return false
	}
	return client.DB() != nil
}
