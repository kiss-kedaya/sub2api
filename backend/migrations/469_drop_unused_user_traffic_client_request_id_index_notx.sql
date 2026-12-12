-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS statements on user_traffic_events.
-- Drops idx_user_traffic_events_client_request_id (from 464): 0 scans over 9 days of live traffic and
-- zero queries in the codebase filter user_traffic_events by client_request_id.
-- Retains user_traffic_events_key_cursor_idx because admin/user traffic pagination still filters by api_key_id.

DROP INDEX CONCURRENTLY IF EXISTS idx_user_traffic_events_client_request_id;
