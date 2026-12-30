SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS api_key_platform_order JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS channel_status_group_order JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS default_smart_routing_enabled BOOLEAN NOT NULL DEFAULT FALSE;
