package ent

import (
	"context"
	"errors"
)

// UsersSQLiteSchemaDDL creates the users table and its baseline indexes for
// SQLite unit tests, matching the production migration schema.
const UsersSQLiteSchemaDDL = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	deleted_at TIMESTAMP NULL,
	email TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'user',
	balance REAL NOT NULL DEFAULT 0,
	frozen_balance REAL NOT NULL DEFAULT 0,
	concurrency INTEGER NOT NULL DEFAULT 5,
	status TEXT NOT NULL DEFAULT 'active',
	username TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	totp_secret_encrypted TEXT NULL,
	totp_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	totp_enabled_at TIMESTAMP NULL,
	signup_source TEXT NOT NULL DEFAULT 'email',
	last_login_at TIMESTAMP NULL,
	last_active_at TIMESTAMP NULL,
	restrict_public_groups BOOLEAN NOT NULL DEFAULT FALSE,
	balance_notify_enabled BOOLEAN NOT NULL DEFAULT TRUE,
	balance_notify_threshold_type TEXT NOT NULL DEFAULT 'fixed',
	balance_notify_threshold REAL NULL,
	balance_notify_extra_emails TEXT NOT NULL DEFAULT '[]',
	balance_notify_primary_email_disabled BOOLEAN NOT NULL DEFAULT FALSE,
	total_recharged REAL NOT NULL DEFAULT 0,
	rpm_limit INTEGER NOT NULL DEFAULT 0,
	subsite_id INTEGER NULL,
	subsite_bound_at TIMESTAMP NULL,
	subsite_pre_migration_balance REAL NOT NULL DEFAULT 0,
	balance_disabled BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX IF NOT EXISTS user_status ON users (status);
CREATE INDEX IF NOT EXISTS user_deleted_at ON users (deleted_at);
`

// UsersPostgresSchemaDDL creates the users table and its baseline indexes for
// disposable PostgreSQL integration test databases.
const UsersPostgresSchemaDDL = `
CREATE TABLE IF NOT EXISTS users (
	id BIGSERIAL PRIMARY KEY,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	deleted_at TIMESTAMPTZ NULL,
	email VARCHAR(255) NOT NULL,
	password_hash VARCHAR(255) NOT NULL,
	role VARCHAR(20) NOT NULL DEFAULT 'user',
	balance DECIMAL(20,8) NOT NULL DEFAULT 0,
	frozen_balance DECIMAL(20,8) NOT NULL DEFAULT 0,
	concurrency INTEGER NOT NULL DEFAULT 5,
	status VARCHAR(20) NOT NULL DEFAULT 'active',
	username VARCHAR(100) NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	totp_secret_encrypted TEXT NULL,
	totp_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	totp_enabled_at TIMESTAMPTZ NULL,
	signup_source VARCHAR NOT NULL DEFAULT 'email',
	last_login_at TIMESTAMPTZ NULL,
	last_active_at TIMESTAMPTZ NULL,
	restrict_public_groups BOOLEAN NOT NULL DEFAULT FALSE,
	balance_notify_enabled BOOLEAN NOT NULL DEFAULT TRUE,
	balance_notify_threshold_type VARCHAR NOT NULL DEFAULT 'fixed',
	balance_notify_threshold DECIMAL(20,8) NULL,
	balance_notify_extra_emails TEXT NOT NULL DEFAULT '[]',
	balance_notify_primary_email_disabled BOOLEAN NOT NULL DEFAULT FALSE,
	total_recharged DECIMAL(20,8) NOT NULL DEFAULT 0,
	rpm_limit INTEGER NOT NULL DEFAULT 0,
	subsite_id BIGINT NULL,
	subsite_bound_at TIMESTAMPTZ NULL,
	subsite_pre_migration_balance DECIMAL(20,8) NOT NULL DEFAULT 0,
	balance_disabled BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX IF NOT EXISTS user_status ON users (status);
CREATE INDEX IF NOT EXISTS user_deleted_at ON users (deleted_at);
`

// EnsureUsersTable ensures the baseline users table exists on client's database.
func EnsureUsersTable(ctx context.Context, client *Client) error {
	if client == nil {
		return errors.New("ent: nil client")
	}
	ddl := UsersSQLiteSchemaDDL
	if client.Dialect() == DialectPostgres {
		ddl = UsersPostgresSchemaDDL
	}
	_, err := client.ExecContext(ctx, ddl)
	return err
}
