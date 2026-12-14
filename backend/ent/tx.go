package ent

import (
	"context"
	"database/sql"
	"sync"
)

// Tx wraps an active SQL transaction with commit/rollback hooks and a
// transaction-bound Client view.
type Tx struct {
	driver     *txDriver
	client     *Client
	clientOnce sync.Once
	ctx        context.Context
}

type (
	// Committer wraps the Commit method for transaction commit hooks.
	Committer interface {
		Commit(context.Context, *Tx) error
	}

	// CommitFunc adapts an ordinary function to the Committer interface.
	CommitFunc func(context.Context, *Tx) error

	// CommitHook wraps a Committer to run logic before or after commit.
	CommitHook func(Committer) Committer
)

// Commit invokes f(ctx, tx).
func (f CommitFunc) Commit(ctx context.Context, tx *Tx) error {
	return f(ctx, tx)
}

// Commit commits the transaction, executing registered OnCommit hooks.
func (tx *Tx) Commit() error {
	var fn Committer = CommitFunc(func(context.Context, *Tx) error {
		return tx.driver.tx.Commit()
	})
	tx.driver.mu.Lock()
	hooks := append([]CommitHook(nil), tx.driver.onCommit...)
	tx.driver.mu.Unlock()
	for i := len(hooks) - 1; i >= 0; i-- {
		fn = hooks[i](fn)
	}
	return fn.Commit(tx.ctx, tx)
}

// OnCommit registers a hook to run when the transaction commits.
func (tx *Tx) OnCommit(f CommitHook) {
	tx.driver.mu.Lock()
	tx.driver.onCommit = append(tx.driver.onCommit, f)
	tx.driver.mu.Unlock()
}

type (
	// Rollbacker wraps the Rollback method for transaction rollback hooks.
	Rollbacker interface {
		Rollback(context.Context, *Tx) error
	}

	// RollbackFunc adapts an ordinary function to the Rollbacker interface.
	RollbackFunc func(context.Context, *Tx) error

	// RollbackHook wraps a Rollbacker to run logic before or after rollback.
	RollbackHook func(Rollbacker) Rollbacker
)

// Rollback invokes f(ctx, tx).
func (f RollbackFunc) Rollback(ctx context.Context, tx *Tx) error {
	return f(ctx, tx)
}

// Rollback rolls back the transaction, executing registered OnRollback hooks.
func (tx *Tx) Rollback() error {
	var fn Rollbacker = RollbackFunc(func(context.Context, *Tx) error {
		return tx.driver.tx.Rollback()
	})
	tx.driver.mu.Lock()
	hooks := append([]RollbackHook(nil), tx.driver.onRollback...)
	tx.driver.mu.Unlock()
	for i := len(hooks) - 1; i >= 0; i-- {
		fn = hooks[i](fn)
	}
	return fn.Rollback(tx.ctx, tx)
}

// OnRollback registers a hook to run when the transaction rolls back.
func (tx *Tx) OnRollback(f RollbackHook) {
	tx.driver.mu.Lock()
	tx.driver.onRollback = append(tx.driver.onRollback, f)
	tx.driver.mu.Unlock()
}

// Client returns a Client bound to this transaction. All queries and statements
// executed on the returned Client run inside this transaction.
func (tx *Tx) Client() *Client {
	tx.clientOnce.Do(func() {
		tx.client = &Client{driver: tx.driver}
	})
	return tx.client
}

// ExecContext executes a SQL statement inside this transaction.
func (tx *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.driver.ExecContext(ctx, query, args...)
}

// QueryContext executes a SQL query inside this transaction.
func (tx *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return tx.driver.QueryContext(ctx, query, args...)
}

type txDriver struct {
	drv        SQLDriver
	tx         SQLTx
	mu         sync.Mutex
	onCommit   []CommitHook
	onRollback []RollbackHook
}

var _ SQLDriver = (*txDriver)(nil)

func (d *txDriver) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.tx.ExecContext(ctx, query, args...)
}

func (d *txDriver) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.tx.QueryContext(ctx, query, args...)
}

func (d *txDriver) Tx(context.Context) (SQLTx, error) {
	return nil, ErrTxStarted
}

func (d *txDriver) BeginTx(context.Context, *sql.TxOptions) (SQLTx, error) {
	return nil, ErrTxStarted
}

func (d *txDriver) Dialect() string {
	return d.drv.Dialect()
}

func (*txDriver) Close() error {
	return nil
}
