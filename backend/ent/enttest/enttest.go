package enttest

import (
	"context"

	"github.com/Wei-Shaw/sub2api/ent"
)

// TestingT is the minimal testing interface shared by *testing.T and *testing.B.
type TestingT interface {
	FailNow()
	Error(...any)
}

// Option configures client creation in tests.
type Option func(*options)

type options struct {
	opts []ent.Option
}

// WithOptions forwards ent.Option values to ent.NewClient.
func WithOptions(opts ...ent.Option) Option {
	return func(o *options) {
		o.opts = append(o.opts, opts...)
	}
}

func newOptions(opts []Option) *options {
	o := &options{}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	return o
}

// Open opens a SQL connection, creates a Client, and initializes the baseline test schema.
func Open(t TestingT, driverName, dataSourceName string, opts ...Option) *ent.Client {
	o := newOptions(opts)
	drv, err := ent.Open(driverName, dataSourceName)
	if err != nil {
		t.Error(err)
		t.FailNow()
	}
	c := ent.NewClient(append([]ent.Option{ent.Driver(drv)}, o.opts...)...)
	if err := ent.EnsureUsersTable(context.Background(), c); err != nil {
		t.Error(err)
		t.FailNow()
	}
	return c
}

// NewClient constructs a Client with the given options and initializes the baseline test schema.
func NewClient(t TestingT, opts ...Option) *ent.Client {
	o := newOptions(opts)
	c := ent.NewClient(o.opts...)
	if err := ent.EnsureUsersTable(context.Background(), c); err != nil {
		t.Error(err)
		t.FailNow()
	}
	return c
}
