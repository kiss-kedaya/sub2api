-- Narrow SECURITY DEFINER helpers so a least-privilege NOSUPERUSER app role
-- (sub2api_app) can create and drop monthly usage_logs partitions without
-- holding table ownership or SUPERUSER privileges.
--
-- IMPORTANT: Preserve the exact date-only ('YYYY-MM-DD') session-timezone
-- partition boundary convention used by existing monthly partitions so no
-- timezone offset gap is ever introduced (e.g. Asia/Shanghai +08 servers).
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION public.ensure_usage_logs_partition(
    p_name text,
    p_from date,
    p_to date
)
RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $function$
DECLARE
    v_year INT;
    v_month INT;
    v_expected_from DATE;
    v_expected_to DATE;
BEGIN
    IF p_name IS NULL OR p_name !~ '^usage_logs_[0-9]{6}$' THEN
        RAISE EXCEPTION 'invalid usage_logs partition name: %', COALESCE(p_name, '<null>');
    END IF;

    v_year := substr(p_name, 12, 4)::INT;
    v_month := substr(p_name, 16, 2)::INT;
    IF v_year < 2020 OR v_year > 2100 OR v_month < 1 OR v_month > 12 THEN
        RAISE EXCEPTION 'usage_logs partition date out of range: %', p_name;
    END IF;

    v_expected_from := make_date(v_year, v_month, 1);
    v_expected_to := (v_expected_from + INTERVAL '1 month')::date;
    IF p_from IS NULL
        OR p_to IS NULL
        OR p_from <> v_expected_from
        OR p_to <> v_expected_to
        OR p_name <> ('usage_logs_' || to_char(p_from, 'YYYYMM'))
    THEN
        RAISE EXCEPTION 'usage_logs partition bounds mismatch for %: expected [%, %), got [%, %)',
            p_name, v_expected_from, v_expected_to, p_from, p_to;
    END IF;

    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS public.%I PARTITION OF public.usage_logs FOR VALUES FROM (%L) TO (%L)',
        p_name,
        to_char(p_from, 'YYYY-MM-DD'),
        to_char(p_to, 'YYYY-MM-DD')
    );
END
$function$;

CREATE OR REPLACE FUNCTION public.drop_usage_logs_partition(p_name text)
RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $function$
DECLARE
    v_year INT;
    v_month INT;
    v_rel REGCLASS;
BEGIN
    IF p_name IS NULL OR p_name !~ '^usage_logs_[0-9]{6}$' THEN
        RAISE EXCEPTION 'invalid usage_logs partition name: %', COALESCE(p_name, '<null>');
    END IF;

    v_year := substr(p_name, 12, 4)::INT;
    v_month := substr(p_name, 16, 2)::INT;
    IF v_year < 2020 OR v_year > 2100 OR v_month < 1 OR v_month > 12 THEN
        RAISE EXCEPTION 'usage_logs partition date out of range: %', p_name;
    END IF;

    v_rel := to_regclass(format('public.%I', p_name));
    IF v_rel IS NULL THEN
        RETURN;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_catalog.pg_inherits
        WHERE inhparent = 'public.usage_logs'::regclass
          AND inhrelid = v_rel
    ) THEN
        RAISE EXCEPTION 'relation % is not a child partition of public.usage_logs', p_name;
    END IF;

    EXECUTE format('DROP TABLE IF EXISTS public.%I', p_name);
END
$function$;

REVOKE ALL ON FUNCTION public.ensure_usage_logs_partition(text, date, date) FROM PUBLIC;
REVOKE ALL ON FUNCTION public.drop_usage_logs_partition(text) FROM PUBLIC;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api') THEN
        ALTER FUNCTION public.ensure_usage_logs_partition(text, date, date) OWNER TO sub2api;
        ALTER FUNCTION public.drop_usage_logs_partition(text) OWNER TO sub2api;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT EXECUTE ON FUNCTION public.ensure_usage_logs_partition(text, date, date) TO sub2api_app;
        GRANT EXECUTE ON FUNCTION public.drop_usage_logs_partition(text) TO sub2api_app;
    END IF;
END $$;
