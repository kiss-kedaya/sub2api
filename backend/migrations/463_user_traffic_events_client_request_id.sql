SET LOCAL lock_timeout = '5s';

ALTER TABLE user_traffic_events
    ADD COLUMN IF NOT EXISTS client_request_id VARCHAR(128);
