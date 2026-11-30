SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS live_team_balance_adjustment_heads (
    team_id BIGINT PRIMARY KEY CHECK (team_id > 0),
    last_event_id BIGINT NOT NULL DEFAULT 0 CHECK (last_event_id >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS live_team_balance_adjustment_outbox (
    id BIGSERIAL PRIMARY KEY,
    team_id BIGINT NOT NULL CHECK (team_id > 0),
    predecessor_id BIGINT NOT NULL DEFAULT 0 CHECK (predecessor_id >= 0),
    delta NUMERIC(20, 8) NOT NULL CHECK (delta <> 0 AND delta <> 'NaN'::numeric),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    claimed_at TIMESTAMPTZ,
    claimed_by TEXT,
    delivered_at TIMESTAMPTZ,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_live_team_balance_adjustment_outbox_pending
    ON live_team_balance_adjustment_outbox (available_at, id)
    WHERE delivered_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_live_team_balance_adjustment_outbox_lease
    ON live_team_balance_adjustment_outbox (claimed_at, id)
    WHERE delivered_at IS NULL AND claimed_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_live_team_balance_adjustment_outbox_team_order
    ON live_team_balance_adjustment_outbox (team_id, id)
    WHERE delivered_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_live_team_balance_adjustment_outbox_delivered
    ON live_team_balance_adjustment_outbox (delivered_at, id)
    WHERE delivered_at IS NOT NULL;

ALTER TABLE live_team_balance_adjustment_outbox
    SET (fillfactor = 90,
         autovacuum_vacuum_scale_factor = 0.02,
         autovacuum_vacuum_threshold = 1000,
         autovacuum_analyze_scale_factor = 0.01,
         autovacuum_analyze_threshold = 1000);

CREATE OR REPLACE FUNCTION enqueue_live_team_balance_adjustment()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    skip_outbox TEXT;
    balance_delta NUMERIC(20, 8);
    predecessor BIGINT;
    event_id BIGINT;
BEGIN
    IF OLD.balance IS NOT DISTINCT FROM NEW.balance THEN
        RETURN NEW;
    END IF;

    skip_outbox := current_setting('sub2api.skip_live_balance_outbox', TRUE);
    IF COALESCE(NULLIF(skip_outbox, ''), 'off') = 'on' THEN
        RETURN NEW;
    END IF;

    balance_delta := NEW.balance - OLD.balance;
    IF balance_delta = 0 THEN
        RETURN NEW;
    END IF;

    INSERT INTO live_team_balance_adjustment_heads (team_id)
    VALUES (NEW.id)
    ON CONFLICT (team_id) DO NOTHING;

    SELECT last_event_id
    INTO predecessor
    FROM live_team_balance_adjustment_heads
    WHERE team_id = NEW.id
    FOR UPDATE;

    INSERT INTO live_team_balance_adjustment_outbox (team_id, predecessor_id, delta)
    VALUES (NEW.id, predecessor, balance_delta)
    RETURNING id INTO event_id;

    UPDATE live_team_balance_adjustment_heads
    SET last_event_id = event_id,
        updated_at = NOW()
    WHERE team_id = NEW.id;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_teams_live_balance_adjustment ON teams;
CREATE TRIGGER trg_teams_live_balance_adjustment
AFTER UPDATE OF balance ON teams
FOR EACH ROW EXECUTE FUNCTION enqueue_live_team_balance_adjustment();
