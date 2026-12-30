package service

import (
	"context"
	stdsql "database/sql"
	"errors"
	"unicode/utf8"
)

// CoreHubSQLExecutor is satisfied by *ent.Client, tx.Client(), *sql.DB, and *sql.Tx.
type CoreHubSQLExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (stdsql.Result, error)
}

// ValidateGroupName validates group name length by Unicode runes (not UTF-8 bytes)
// to match PostgreSQL VARCHAR(100) semantics and allow up to 100 CJK characters.
func ValidateGroupName(name string) error {
	if name == "" {
		return errors.New("group name cannot be empty")
	}
	if utf8.RuneCountInString(name) > 100 {
		return errors.New("value out of range")
	}
	return nil
}

// CoreHubSQLiteSchemaDDL creates the 3 core hub tables (groups, api_keys, accounts)
// and their join tables (account_groups, user_allowed_groups) for SQLite unit tests.
// Matches PostgreSQL migrations and historical Ent schema definitions.
const CoreHubSQLiteSchemaDDL = `
CREATE TABLE IF NOT EXISTS groups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	deleted_at TIMESTAMP NULL,
	name TEXT NOT NULL CHECK (name <> ''),
	description TEXT NULL,
	rate_multiplier REAL NOT NULL DEFAULT 1.0,
	peak_rate_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	peak_start TEXT NOT NULL DEFAULT '',
	peak_end TEXT NOT NULL DEFAULT '',
	peak_rate_multiplier REAL NOT NULL DEFAULT 1.0,
	is_exclusive BOOLEAN NOT NULL DEFAULT FALSE,
	status TEXT NOT NULL DEFAULT 'active',
	duplicate_operation_id TEXT NULL,
	platform TEXT NOT NULL DEFAULT 'anthropic',
	subscription_type TEXT NOT NULL DEFAULT 'standard',
	daily_reset_mode TEXT NOT NULL DEFAULT 'calendar',
	daily_limit_usd REAL NULL,
	weekly_limit_usd REAL NULL,
	monthly_limit_usd REAL NULL,
	default_validity_days INTEGER NOT NULL DEFAULT 30,
	allow_image_generation BOOLEAN NOT NULL DEFAULT FALSE,
	allow_batch_image_generation BOOLEAN NOT NULL DEFAULT FALSE,
	image_rate_independent BOOLEAN NOT NULL DEFAULT FALSE,
	image_rate_multiplier REAL NOT NULL DEFAULT 1.0,
	image_price_1k REAL NULL,
	image_price_2k REAL NULL,
	image_price_4k REAL NULL,
	batch_image_discount_multiplier REAL NOT NULL DEFAULT 0.5,
	batch_image_hold_multiplier REAL NOT NULL DEFAULT 0.6,
	video_rate_independent BOOLEAN NOT NULL DEFAULT FALSE,
	video_rate_multiplier REAL NOT NULL DEFAULT 1.0,
	video_price_480p REAL NULL,
	video_price_720p REAL NULL,
	video_price_1080p REAL NULL,
	video_model_prices TEXT NULL,
	web_search_price_per_call REAL NULL,
	tool_rate_independent BOOLEAN NOT NULL DEFAULT FALSE,
	tool_rate_multiplier REAL NOT NULL DEFAULT 1.0,
	search_price_per_1k REAL NULL,
	fetch_price_per_1k REAL NULL,
	ocr_price_per_1k_pages REAL NULL,
	search_provider_base_url TEXT NULL,
	search_provider_api_key TEXT NULL,
	grok_moderation_refusal_price REAL NULL,
	audio_realtime_price_per_min REAL NULL,
	audio_tts_price_per_million_chars REAL NULL,
	audio_stt_price_per_hour REAL NULL,
	long_context_pricing_enabled BOOLEAN NOT NULL DEFAULT TRUE,
	model_pricing TEXT NULL,
	claude_code_only BOOLEAN NOT NULL DEFAULT FALSE,
	fallback_group_id INTEGER NULL,
	fallback_group_id_on_invalid_request INTEGER NULL,
	model_routing TEXT NULL,
	model_routing_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	mcp_xml_inject BOOLEAN NOT NULL DEFAULT TRUE,
	supported_model_scopes TEXT NOT NULL DEFAULT '["claude","gemini_text","gemini_image"]',
	sort_order INTEGER NOT NULL DEFAULT 0,
	allow_messages_dispatch BOOLEAN NOT NULL DEFAULT FALSE,
	cross_protocol_conversion_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	return_requested_model BOOLEAN NOT NULL DEFAULT FALSE,
	save_response_msg_id BOOLEAN NOT NULL DEFAULT FALSE,
	redact_upstream_errors BOOLEAN NOT NULL DEFAULT FALSE,
	auto_priority_by_rate_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	strict_messages_validation BOOLEAN NOT NULL DEFAULT FALSE,
	ccs_preferred_model VARCHAR(128) NOT NULL DEFAULT '',
	allow_live BOOLEAN NOT NULL DEFAULT FALSE,
	force_openai_fast BOOLEAN NOT NULL DEFAULT FALSE,
	free_openai_fast BOOLEAN NOT NULL DEFAULT FALSE,
	openai_fast_multiplier REAL NULL,
	openai_ultrafast_multiplier REAL NULL,
	require_oauth_only BOOLEAN NOT NULL DEFAULT FALSE,
	require_privacy_set BOOLEAN NOT NULL DEFAULT FALSE,
	default_mapped_model TEXT NOT NULL DEFAULT '',
	messages_dispatch_model_config TEXT NOT NULL DEFAULT '{}',
	model_allowlist TEXT NOT NULL DEFAULT '{}',
	codex_models_manifest_config TEXT NOT NULL DEFAULT '{}',
	rpm_limit INTEGER NOT NULL DEFAULT 0,
	max_reasoning_effort TEXT NOT NULL DEFAULT '',
	max_reasoning_effort_over_limit TEXT NOT NULL DEFAULT 'downgrade',
	reasoning_effort_mappings TEXT NOT NULL DEFAULT '[]',
	profit_control_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	profit_min_margin REAL NOT NULL DEFAULT 0,
	profit_safety_buffer REAL NOT NULL DEFAULT 0,
	subsite_distributable BOOLEAN NOT NULL DEFAULT FALSE,
	subsite_only BOOLEAN NOT NULL DEFAULT FALSE,
	subsite_min_rate_multiplier REAL NULL,
	subsite_id INTEGER NULL,
	self_operated_funding_mode TEXT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_groups_name_active
	ON groups (name) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_groups_duplicate_operation_id_active
	ON groups (duplicate_operation_id) WHERE duplicate_operation_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS group_status ON groups (status);
CREATE INDEX IF NOT EXISTS group_platform ON groups (platform);
CREATE INDEX IF NOT EXISTS group_subscription_type ON groups (subscription_type);
CREATE INDEX IF NOT EXISTS group_is_exclusive ON groups (is_exclusive);
CREATE INDEX IF NOT EXISTS group_deleted_at ON groups (deleted_at);
CREATE INDEX IF NOT EXISTS group_sort_order ON groups (sort_order);

CREATE TABLE IF NOT EXISTS api_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	deleted_at TIMESTAMP NULL,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE NO ACTION,
	key TEXT NULL UNIQUE,
	key_hash TEXT NULL UNIQUE,
	key_prefix TEXT NULL,
	name TEXT NOT NULL CHECK (name <> ''),
	group_id INTEGER NULL REFERENCES groups(id) ON DELETE SET NULL,
	team_id INTEGER NULL,
	status TEXT NOT NULL DEFAULT 'active',
	last_used_at TIMESTAMP NULL,
	key_rotated_at TIMESTAMP NULL,
	ip_whitelist TEXT NULL,
	ip_blacklist TEXT NULL,
	auto_block_datacenter_ips BOOLEAN NOT NULL DEFAULT FALSE,
	quota REAL NOT NULL DEFAULT 0,
	quota_used REAL NOT NULL DEFAULT 0,
	expires_at TIMESTAMP NULL,
	rate_limit_5h REAL NOT NULL DEFAULT 0,
	rate_limit_1d REAL NOT NULL DEFAULT 0,
	rate_limit_7d REAL NOT NULL DEFAULT 0,
	usage_5h REAL NOT NULL DEFAULT 0,
	usage_1d REAL NOT NULL DEFAULT 0,
	usage_7d REAL NOT NULL DEFAULT 0,
	window_5h_start TIMESTAMP NULL,
	window_1d_start TIMESTAMP NULL,
	window_7d_start TIMESTAMP NULL,
	concurrency_limit INTEGER NOT NULL DEFAULT 0,
	anthropic_cache_ttl_mode TEXT NOT NULL DEFAULT 'inherit',
	deepseek_tool_injection_enabled BOOLEAN NOT NULL DEFAULT TRUE,
	disabled_by_scope TEXT NOT NULL DEFAULT '',
	disabled_by_subsite_id INTEGER NULL,
	disable_reason TEXT NOT NULL DEFAULT '',
	disabled_at TIMESTAMP NULL
);
CREATE INDEX IF NOT EXISTS apikey_user_id ON api_keys (user_id);
CREATE INDEX IF NOT EXISTS apikey_group_id ON api_keys (group_id);
CREATE INDEX IF NOT EXISTS apikey_status ON api_keys (status);
CREATE INDEX IF NOT EXISTS apikey_deleted_at ON api_keys (deleted_at);
CREATE INDEX IF NOT EXISTS apikey_last_used_at ON api_keys (last_used_at);
CREATE INDEX IF NOT EXISTS apikey_quota_quota_used ON api_keys (quota, quota_used);
CREATE INDEX IF NOT EXISTS apikey_expires_at ON api_keys (expires_at);

CREATE TABLE IF NOT EXISTS accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	deleted_at TIMESTAMP NULL,
	name TEXT NOT NULL CHECK (name <> ''),
	notes TEXT NULL,
	platform TEXT NOT NULL CHECK (platform <> ''),
	type TEXT NOT NULL CHECK (type <> ''),
	credentials TEXT NOT NULL DEFAULT '{}',
	credentials_cipher TEXT NULL,
	extra TEXT NOT NULL DEFAULT '{}',
	proxy_id INTEGER NULL,
	proxy_fallback_origin_id INTEGER NULL,
	concurrency INTEGER NOT NULL DEFAULT 3,
	load_factor INTEGER NULL,
	priority INTEGER NOT NULL DEFAULT 50,
	rate_multiplier REAL NOT NULL DEFAULT 1.0,
	status TEXT NOT NULL DEFAULT 'active',
	error_message TEXT NULL,
	last_used_at TIMESTAMP NULL,
	expires_at TIMESTAMP NULL,
	auto_pause_on_expired BOOLEAN NOT NULL DEFAULT TRUE,
	schedulable BOOLEAN NOT NULL DEFAULT TRUE,
	rate_limited_at TIMESTAMP NULL,
	rate_limit_reset_at TIMESTAMP NULL,
	overload_until TIMESTAMP NULL,
	temp_unschedulable_until TIMESTAMP NULL,
	temp_unschedulable_reason TEXT NULL,
	session_window_start TIMESTAMP NULL,
	session_window_end TIMESTAMP NULL,
	session_window_status TEXT NULL,
	quota_dimension TEXT NOT NULL DEFAULT 'global' CHECK (quota_dimension IN ('global', 'spark')),
	subsite_id INTEGER NULL,
	parent_account_id INTEGER NULL REFERENCES accounts(id) ON DELETE RESTRICT,
	created_by INTEGER NULL
);
CREATE INDEX IF NOT EXISTS account_platform ON accounts (platform);
CREATE INDEX IF NOT EXISTS account_type ON accounts (type);
CREATE INDEX IF NOT EXISTS account_status ON accounts (status);
CREATE INDEX IF NOT EXISTS account_proxy_id ON accounts (proxy_id);
CREATE INDEX IF NOT EXISTS account_priority ON accounts (priority);
CREATE INDEX IF NOT EXISTS account_last_used_at ON accounts (last_used_at);
CREATE INDEX IF NOT EXISTS account_schedulable ON accounts (schedulable);
CREATE INDEX IF NOT EXISTS account_rate_limited_at ON accounts (rate_limited_at);
CREATE INDEX IF NOT EXISTS account_rate_limit_reset_at ON accounts (rate_limit_reset_at);
CREATE INDEX IF NOT EXISTS account_overload_until ON accounts (overload_until);
CREATE INDEX IF NOT EXISTS account_platform_priority ON accounts (platform, priority);
CREATE INDEX IF NOT EXISTS account_priority_status ON accounts (priority, status);
CREATE INDEX IF NOT EXISTS account_deleted_at ON accounts (deleted_at);
CREATE INDEX IF NOT EXISTS account_parent_account_id ON accounts (parent_account_id);

CREATE TABLE IF NOT EXISTS account_groups (
	account_id INTEGER NOT NULL,
	group_id INTEGER NOT NULL,
	priority INTEGER NOT NULL DEFAULT 50,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (account_id, group_id)
);

CREATE TABLE IF NOT EXISTS user_allowed_groups (
	user_id INTEGER NOT NULL,
	group_id INTEGER NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_id, group_id)
);

CREATE TABLE IF NOT EXISTS user_registration_ips (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ip_key TEXT NOT NULL,
	raw_ip TEXT NOT NULL DEFAULT '',
	user_id INTEGER NOT NULL UNIQUE,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_user_registration_ips_ip_created ON user_registration_ips (ip_key, created_at DESC);
`

// EnsureCoreHubSQLiteTables ensures groups, api_keys, accounts, account_groups,
// and user_allowed_groups exist on a SQLite connection/client used in unit tests.
func EnsureCoreHubSQLiteTables(ctx context.Context, exec CoreHubSQLExecutor) error {
	if exec == nil {
		return errors.New("nil core hub sql executor")
	}
	_, err := exec.ExecContext(ctx, CoreHubSQLiteSchemaDDL)
	return err
}
