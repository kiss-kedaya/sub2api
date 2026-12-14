package ent

import (
	"context"
	"database/sql"
	"errors"
)

const (
	// DialectPostgres identifies a PostgreSQL connection.
	DialectPostgres = "postgres"
	// DialectSQLite identifies a SQLite connection.
	DialectSQLite = "sqlite3"
)

// ExecQuerier is the minimal stdlib database/sql execution contract satisfied
// by *sql.DB, *sql.Tx, *DBDriver, *Client, and *Tx.
type ExecQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// SQLTx represents an active SQL transaction. *sql.Tx satisfies this interface directly.
type SQLTx interface {
	ExecQuerier
	Commit() error
	Rollback() error
}

// SQLDriver is the database driver abstraction held by Client.
type SQLDriver interface {
	ExecQuerier
	Tx(ctx context.Context) (SQLTx, error)
	BeginTx(ctx context.Context, opts *sql.TxOptions) (SQLTx, error)
	Close() error
	Dialect() string
}

// DBDriver wraps a pooled stdlib *sql.DB with its SQL dialect name.
type DBDriver struct {
	db      *sql.DB
	dialect string
}

var _ SQLDriver = (*DBDriver)(nil)

// OpenDB wraps an existing *sql.DB as a SQLDriver for the given dialect.
func OpenDB(dialect string, db *sql.DB) *DBDriver {
	return &DBDriver{db: db, dialect: dialect}
}

// Open opens a *sql.DB with database/sql and wraps it in a DBDriver.
func Open(dialect, dsn string) (*DBDriver, error) {
	db, err := sql.Open(dialect, dsn)
	if err != nil {
		return nil, err
	}
	return OpenDB(dialect, db), nil
}

// DB returns the underlying *sql.DB.
func (d *DBDriver) DB() *sql.DB {
	if d == nil {
		return nil
	}
	return d.db
}

// Dialect returns the configured SQL dialect name.
func (d *DBDriver) Dialect() string {
	if d == nil {
		return ""
	}
	return d.dialect
}

// Close closes the underlying *sql.DB.
func (d *DBDriver) Close() error {
	if d == nil || d.db == nil {
		return nil
	}
	return d.db.Close()
}

// ExecContext executes a SQL statement against the underlying *sql.DB.
func (d *DBDriver) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if d == nil || d.db == nil {
		return nil, errors.New("ent: nil sql.DB")
	}
	return d.db.ExecContext(ctx, query, args...)
}

// QueryContext executes a SQL query against the underlying *sql.DB.
func (d *DBDriver) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if d == nil || d.db == nil {
		return nil, errors.New("ent: nil sql.DB")
	}
	return d.db.QueryContext(ctx, query, args...)
}

// Tx begins a transaction with default options.
func (d *DBDriver) Tx(ctx context.Context) (SQLTx, error) {
	return d.BeginTx(ctx, nil)
}

// BeginTx begins a transaction with the specified options.
func (d *DBDriver) BeginTx(ctx context.Context, opts *sql.TxOptions) (SQLTx, error) {
	if d == nil || d.db == nil {
		return nil, errors.New("ent: nil sql.DB")
	}
	return d.db.BeginTx(ctx, opts)
}
