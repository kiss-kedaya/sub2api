SET LOCAL lock_timeout = '5s';

ALTER TABLE channel_model_pricing
    ADD COLUMN IF NOT EXISTS pricing_currency VARCHAR(8) NOT NULL DEFAULT 'USD' CHECK (pricing_currency IN ('USD', 'CNY')),
    ADD COLUMN IF NOT EXISTS cny_exchange_rate NUMERIC(12,6) NULL CHECK (cny_exchange_rate IS NULL OR cny_exchange_rate > 0),
    ADD COLUMN IF NOT EXISTS video_pricing JSONB NULL;

COMMENT ON COLUMN channel_model_pricing.pricing_currency IS
    'Currency of configured prices for this entry: USD (default) or CNY (converted by cny_exchange_rate / channel default)';
COMMENT ON COLUMN channel_model_pricing.cny_exchange_rate IS
    'Optional per-entry CNY per 1 balance unit exchange rate when pricing_currency = CNY; NULL falls back to channel or system default (7.14)';
COMMENT ON COLUMN channel_model_pricing.video_pricing IS
    'Optional structured video billing configuration (unit per_second/per_request, audio surcharge/multiplier, duration+resolution tiers)';
