package ent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Client is a lightweight database/sql-backed handle providing transaction
// lifecycle, dialect discovery, and ExecContext/QueryContext forwarding.
type Client struct {
	driver SQLDriver
}

// Option configures a Client during construction.
type Option func(*Client)

// Driver configures the SQLDriver used by Client.
func Driver(drv SQLDriver) Option {
	return func(c *Client) {
		c.driver = drv
	}
}

// NewClient creates a new Client with the given options.
func NewClient(opts ...Option) *Client {
	c := &Client{}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// ErrTxStarted is returned when trying to start a new transaction from a
// transactional client (tx.Client()).
var ErrTxStarted = errors.New("ent: cannot start a transaction within a transaction")

// Driver returns the underlying SQLDriver.
func (c *Client) Driver() SQLDriver {
	if c == nil {
		return nil
	}
	return c.driver
}

// Dialect returns the dialect name of the underlying driver, or "" if unavailable.
func (c *Client) Dialect() string {
	if c == nil || c.driver == nil {
		return ""
	}
	return c.driver.Dialect()
}

// IsTx reports whether this client is bound to an active transaction.
func (c *Client) IsTx() bool {
	if c == nil || c.driver == nil {
		return false
	}
	_, ok := c.driver.(*txDriver)
	return ok
}

// DB returns the underlying pooled *sql.DB if this client is backed by one and
// is not bound to a transaction. Transaction-scoped clients always return nil.
func (c *Client) DB() *sql.DB {
	if c == nil || c.driver == nil || c.IsTx() {
		return nil
	}
	if provider, ok := c.driver.(interface{ DB() *sql.DB }); ok {
		return provider.DB()
	}
	return nil
}

// Close closes the underlying database driver. For transactional clients this is a no-op.
func (c *Client) Close() error {
	if c == nil || c.driver == nil {
		return nil
	}
	return c.driver.Close()
}

// ExecContext executes a SQL statement on the client's driver (or active transaction).
func (c *Client) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if c == nil || c.driver == nil {
		return nil, errors.New("ent: client driver is nil")
	}
	return c.driver.ExecContext(ctx, query, args...)
}

// QueryContext executes a SQL query on the client's driver (or active transaction).
func (c *Client) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if c == nil || c.driver == nil {
		return nil, errors.New("ent: client driver is nil")
	}
	return c.driver.QueryContext(ctx, query, args...)
}

// Tx begins a new transaction with default options.
func (c *Client) Tx(ctx context.Context) (*Tx, error) {
	if c == nil || c.driver == nil {
		return nil, errors.New("ent: client driver is nil")
	}
	if _, ok := c.driver.(*txDriver); ok {
		return nil, ErrTxStarted
	}
	sqlTx, err := c.driver.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("ent: starting a transaction: %w", err)
	}
	return &Tx{
		ctx:    ctx,
		driver: &txDriver{drv: c.driver, tx: sqlTx},
	}, nil
}

// BeginTx begins a new transaction with the given sql.TxOptions.
func (c *Client) BeginTx(ctx context.Context, opts *sql.TxOptions) (*Tx, error) {
	if c == nil || c.driver == nil {
		return nil, errors.New("ent: client driver is nil")
	}
	if _, ok := c.driver.(*txDriver); ok {
		return nil, ErrTxStarted
	}
	sqlTx, err := c.driver.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("ent: starting a transaction: %w", err)
	}
	return &Tx{
		ctx:    ctx,
		driver: &txDriver{drv: c.driver, tx: sqlTx},
	}, nil
}
