SET LOCAL lock_timeout = '5s';

ALTER TABLE channels
    ADD COLUMN IF NOT EXISTS domestic_default_pricing_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS domestic_cny_exchange_rate NUMERIC(12,6) NULL CHECK (domestic_cny_exchange_rate IS NULL OR domestic_cny_exchange_rate > 0),
    ADD COLUMN IF NOT EXISTS domestic_official_peak_enabled BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN channels.domestic_default_pricing_enabled IS
    'Opt-in: fall back to canonical domestic CNY official pricing catalog for domestic models without an explicit channel override';
COMMENT ON COLUMN channels.domestic_cny_exchange_rate IS
    'Optional channel-level CNY per 1 balance unit exchange rate (defaults to 7.14 when NULL)';
COMMENT ON COLUMN channels.domestic_official_peak_enabled IS
    'Opt-in: apply official vendor peak/valley schedules automatically for domestic models when no explicit time_pricing rule overrides';
