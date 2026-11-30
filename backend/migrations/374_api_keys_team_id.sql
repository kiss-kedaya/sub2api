SET LOCAL lock_timeout = '5s';
-- 为 api_keys 增加团队归属列（单热表 api_keys，索引拆分至 375_api_keys_team_id_index_notx.sql），
-- 并更新认证缓存失效触发器以覆盖 team_id 变更以及 teams / team_members 状态与配额变更。

ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS team_id BIGINT NULL REFERENCES teams(id) ON DELETE SET NULL;

CREATE OR REPLACE FUNCTION enqueue_api_key_auth_cache_invalidation()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM enqueue_api_key_auth_cache_invalidation_for(OLD.key_hash, OLD.key);
        RETURN OLD;
    END IF;

    IF OLD.key IS DISTINCT FROM NEW.key
       OR OLD.key_hash IS DISTINCT FROM NEW.key_hash
       OR OLD.status IS DISTINCT FROM NEW.status
       OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at
       OR OLD.user_id IS DISTINCT FROM NEW.user_id
       OR OLD.group_id IS DISTINCT FROM NEW.group_id
       OR OLD.team_id IS DISTINCT FROM NEW.team_id
       OR OLD.ip_whitelist IS DISTINCT FROM NEW.ip_whitelist
       OR OLD.ip_blacklist IS DISTINCT FROM NEW.ip_blacklist
       OR OLD.expires_at IS DISTINCT FROM NEW.expires_at
       OR OLD.deepseek_tool_injection_enabled IS DISTINCT FROM NEW.deepseek_tool_injection_enabled THEN
        PERFORM enqueue_api_key_auth_cache_invalidation_for(OLD.key_hash, OLD.key);
        IF NEW.deleted_at IS NULL
           AND (NEW.key_hash IS DISTINCT FROM OLD.key_hash OR NEW.key IS DISTINCT FROM OLD.key) THEN
            PERFORM enqueue_api_key_auth_cache_invalidation_for(NEW.key_hash, NEW.key);
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION enqueue_team_auth_cache_invalidation()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    target_team_id BIGINT;
BEGIN
    target_team_id := OLD.id;
    IF TG_OP = 'UPDATE'
       AND OLD.status IS NOT DISTINCT FROM NEW.status
       AND OLD.subsite_id IS NOT DISTINCT FROM NEW.subsite_id
       AND OLD.daily_limit_usd IS NOT DISTINCT FROM NEW.daily_limit_usd
       AND OLD.monthly_limit_usd IS NOT DISTINCT FROM NEW.monthly_limit_usd
       AND OLD.deleted_at IS NOT DISTINCT FROM NEW.deleted_at THEN
        RETURN NEW;
    END IF;

    INSERT INTO auth_cache_invalidation_outbox (cache_key)
    SELECT COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex'))
    FROM api_keys AS k
    WHERE k.team_id = target_team_id
      AND k.deleted_at IS NULL
      AND (NULLIF(k.key_hash, '') IS NOT NULL OR NULLIF(k.key, '') IS NOT NULL);
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_teams_auth_cache_invalidation ON teams;
CREATE TRIGGER trg_teams_auth_cache_invalidation
AFTER UPDATE OR DELETE ON teams
FOR EACH ROW EXECUTE FUNCTION enqueue_team_auth_cache_invalidation();

CREATE OR REPLACE FUNCTION enqueue_team_member_auth_cache_invalidation()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    target_team_id BIGINT;
    target_user_id BIGINT;
BEGIN
    target_team_id := OLD.team_id;
    target_user_id := OLD.user_id;
    IF TG_OP = 'UPDATE'
       AND OLD.status IS NOT DISTINCT FROM NEW.status
       AND OLD.role IS NOT DISTINCT FROM NEW.role
       AND OLD.quota_limit IS NOT DISTINCT FROM NEW.quota_limit
       AND OLD.deleted_at IS NOT DISTINCT FROM NEW.deleted_at THEN
        RETURN NEW;
    END IF;

    INSERT INTO auth_cache_invalidation_outbox (cache_key)
    SELECT COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex'))
    FROM api_keys AS k
    WHERE k.team_id = target_team_id
      AND k.user_id = target_user_id
      AND k.deleted_at IS NULL
      AND (NULLIF(k.key_hash, '') IS NOT NULL OR NULLIF(k.key, '') IS NOT NULL);
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_team_members_auth_cache_invalidation ON team_members;
CREATE TRIGGER trg_team_members_auth_cache_invalidation
AFTER UPDATE OR DELETE ON team_members
FOR EACH ROW EXECUTE FUNCTION enqueue_team_member_auth_cache_invalidation();
