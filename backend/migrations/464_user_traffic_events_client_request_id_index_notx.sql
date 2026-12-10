-- Non-transactional migration: CREATE INDEX CONCURRENTLY cannot run inside a transaction
-- and avoids blocking concurrent writes on hot user_traffic_events.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_traffic_events_client_request_id
    ON user_traffic_events (client_request_id)
    WHERE client_request_id IS NOT NULL;
