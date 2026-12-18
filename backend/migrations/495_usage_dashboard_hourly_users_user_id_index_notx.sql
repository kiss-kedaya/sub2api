-- 非阻塞创建 usage_dashboard_hourly_users(user_id) INCLUDE (actual_cost) 覆盖索引，加速按 user_id 聚合历史消费查询
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_dashboard_hourly_users_user_id
    ON usage_dashboard_hourly_users (user_id) INCLUDE (actual_cost);
