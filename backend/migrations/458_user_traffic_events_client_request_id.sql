SET LOCAL lock_timeout = '5s';

ALTER TABLE user_traffic_events
    ADD COLUMN IF NOT EXISTS client_request_id VARCHAR(128);

CREATE INDEX IF NOT EXISTS idx_user_traffic_events_client_request_id
    ON user_traffic_events (client_request_id)
    WHERE client_request_id IS NOT NULL;
