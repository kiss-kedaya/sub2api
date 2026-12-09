# Operations Reconciliation Workflows (`ops-reconcile`)

`cmd/ops-reconcile` packages two idempotent, auditable PostgreSQL (with optional targeted Redis cache sync) maintenance workflows for `sub2api`:

1. **`reprice-refund`** — Historical billing repricing, user balance refund, API key quota restoration (including `quota_exhausted` recovery), and optional `group_rate_history` cleanup.
2. **`merge-group`** — Active API key migration, 3-case multi-group smart-routing deduplication, `user_allowed_groups` migration, validated auth cache outbox enqueueing, and optional safe source-group soft-delete.

Both workflows default to **`--dry-run`** (`BEGIN; ... ROLLBACK;` with full reconciliation output), commit under **`--apply`** only when every reconciliation invariant equals zero, enforce post-run drift guards under **`--rollback`**, and support **`--sync-redis-only`** to resume failed post-commit Redis refreshes idempotently without re-running business SQL.

---

## Build & Credentials

Build from `backend/`:

```bash
go build -o ops-reconcile ./cmd/ops-reconcile
```

Pass credentials via environment variables so secrets do not appear in process `argv` or shell history:

```bash
export DATABASE_DSN="postgres://<db_user>:<db_password>@127.0.0.1:5432/sub2api?sslmode=disable"
# Optional: pin explicit PostgreSQL schema (default: public; never relies on search_path)
export OPS_RECONCILE_SCHEMA="public"
# Optional: targeted Redis cache synchronization (never runs SCAN)
export REDIS_ADDR="127.0.0.1:6379"
export REDIS_PASSWORD="<redis_password>"
export REDIS_DB="0"
# Enable TLS 1.2+ for remote Redis (required for non-loopback authenticated Redis unless --redis-allow-plaintext is set)
export REDIS_TLS="false"
```

### Identifier Rules (`--run-id` & `--schema`)

- `--run-id` is strictly validated against `^[a-z0-9_]{1,40}$`.
- PostgreSQL enforces a 63-byte identifier limit (`NAMEDATALEN - 1`), so keep `--run-id` at `<= 39` chars for `reprice-refund` (`ops_refund_<run_id>_rate_history`) and `<= 38` chars for `merge-group` (`ops_merge_<run_id>_account_groups`).
- `--schema` defaults to `public` and is strictly validated against `^[a-z_][a-z0-9_]{0,62}$`. Every backup table, application table, and `to_regclass(...)` call is qualified as `"<schema>"."<table>"`, and every transaction executes `SET LOCAL search_path = "<schema>", pg_catalog` right after `BEGIN` so PostgreSQL triggers (such as auth-cache and live-balance outbox triggers) remain scoped to the pinned schema.
- Always use a fresh, descriptive `--run-id` per incident (e.g., `20260601_grp101_ratefix`).

---

## Workflow 1: Historical Billing Repricing & Refund (`reprice-refund`)

### Scope & Safety Guards

- Targets `usage_logs` for `--group-id` where `rate_multiplier = --from-rate` inside the **half-open** window `[--since, --until)` (`created_at >= since AND created_at < until`). Both `--from-rate` and `--to-rate` must have at most 4 decimal places (`DECIMAL(10,4)`).
- Recomputes:
  - `usage_logs.actual_cost` at 10-decimal precision: `new_actual_cost = ROUND((total_cost * to_rate)::numeric, 10)`.
  - Per-row balance & quota refund at 8-decimal billing quantization parity (`service.UsageBillingMonetaryScale`): `row_refund = GREATEST(ROUND(old_actual_cost::numeric, 8) - ROUND(new_actual_cost::numeric, 8), 0)`.
- **Never modifies** `total_cost`, `account_rate_multiplier`, or `account_stats_cost`.
- Filters strictly to pure balance-billed rows (`billing_type = 0 AND subscription_id IS NULL AND team_id IS NULL AND COALESCE(subsite_funding_mode, '') <> 'bonus_only' AND COALESCE(subsite_bonus_deducted, 0) = 0 AND actual_cost > new_actual_cost`) and excludes rows linked to `subsite_commission_ledger`. Preflight reports exact counts of all excluded categories (subscription, team, subsite bonus-funded, subsite commission hits, non-positive rows).
- **Concurrent-run safety**: locks and mutates `usage_logs` in a single atomic `UPDATE ... RETURNING` CTE that feeds `ops_refund_<run_id>_usage`; losing concurrent transactions mutate 0 rows and roll back as clean no-ops.
- Creates idempotent backup tables in the pinned schema:
  - `ops_refund_<run_id>_meta` (including `redis_apply_synced_at` / `redis_rollback_synced_at`)
  - `ops_refund_<run_id>_usage`
  - `ops_refund_<run_id>_users`
  - `ops_refund_<run_id>_keys` (including `old_status` / `new_status`)
  - `ops_refund_<run_id>_rate_history` (including `expected_new_old_rate`)
- Locks affected `users` (`ORDER BY u.id FOR UPDATE`) and `quota > 0` `api_keys` (`ORDER BY k.id FOR UPDATE`).
- Atomically inserts hash-only user-visible `redeem_codes` (`type='admin_balance'`, `status='used'`, `code=NULL`, `source_ref='refund:<run_id>:run<run_no>:user<uid>'`) guarded by `NOT EXISTS` + `redeem_code_hashes`, and credits `users.balance` strictly `FROM inserted_redeems`.
- Decrements `api_keys.quota_used = GREATEST(quota_used - refund, 0)` and recovers `status = 'active'` **only** when current `status = 'quota_exhausted'` and `new_quota_used < quota` (never touching `'disabled'`).
- With `--clean-rate-history`: backs up erroneous `group_rate_history` hops matching `prev -> from_rate -> to_rate` overlapping half-open `[--since, --until)`:
  - `prev != to_rate`: deletes `prev -> from_rate` and rewrites `from_rate -> to_rate` to `prev -> to_rate`.
  - `prev == to_rate`: deletes both rows so no zero-delta noise remains.
- **Rollback drift guard**: `--rollback` locks affected `usage_logs` and `group_rate_history` and aborts (`ErrRollbackDrift`) if a newer overlapping correction changed either table since this run. On API keys, rollback restores `'quota_exhausted'` only when pre-run status was `'quota_exhausted'`, current status is `'active'`, and restored `quota_used >= quota`.

### Mandatory Reconciliation Assertions (Gate `COMMIT`)

`--apply` commits only when all four assertions equal zero; any non-zero value aborts and rolls back:

| Assertion | Requirement |
| --- | --- |
| `max_balance_drift` | `0` (`MAX(ABS(u.balance - (old_balance + refund_amount)))`) |
| `users_missing_redeem` | `0` (every refunded user has a matching `admin_balance` `redeem_codes` row) |
| `remaining_from_rate_rows` | `0` (no eligible balance-billed `from_rate` rows remain in `[since, until)`) |
| `quota_drift` | `0` (`MAX(ABS(k.quota_used - new_quota_used))` on affected `quota > 0` keys) |

### Commands

```bash
# 1. Dry-run first (default mode: executes full workflow inside BEGIN; ... ROLLBACK;)
./ops-reconcile reprice-refund \
  --run-id 20260601_grp101_fix \
  --group-id 101 \
  --from-rate 2.0 \
  --to-rate 1.0 \
  --since 2026-06-01T08:00:00Z \
  --until 2026-06-01T10:00:00Z \
  --clean-rate-history \
  --json

# 2. Apply after verifying preflight exclusions, total refund, and reconciliation == passed
./ops-reconcile reprice-refund \
  --run-id 20260601_grp101_fix \
  --group-id 101 \
  --from-rate 2.0 \
  --to-rate 1.0 \
  --since 2026-06-01T08:00:00Z \
  --until 2026-06-01T10:00:00Z \
  --clean-rate-history \
  --apply

# 3. If PG committed but Redis sync failed mid-way, resume Redis sync idempotently
./ops-reconcile reprice-refund \
  --run-id 20260601_grp101_fix \
  --sync-redis-only

# 4. Rollback if needed (drift-checked restoration)
./ops-reconcile reprice-refund \
  --run-id 20260601_grp101_fix \
  --group-id 101 \
  --rollback
```

### Redis Cache Behavior (`reprice-refund`)

When `REDIS_ADDR` / `--redis-addr` is configured (skipped during `--dry-run`; never uses `SCAN`):

- **`billing:balance:<uid>` (both `--apply` and `--rollback`)**:
  - Uses an atomic, event-scoped idempotent Lua script (`ops:reconcile:bal:<run_id>:<action>:r<runs>:u<uid>` marker with 24h TTL) to apply `+delta` (apply) or `-delta` (rollback) with `KEEPTTL` only when the key exists.
  - Never deletes `billing:balance:<uid>`, preventing races with unsettled rows in `billing_balance_settlements` under merge settlement; meanwhile PostgreSQL's `trg_users_live_balance_adjustment` trigger durably syncs the persistent live wallet via `live_balance_adjustment_outbox`.
  - Safe to retry via `--sync-redis-only` without double-crediting or double-deducting.
- **`apikey:quota:{<key_id>}` (both `--apply` and `--rollback`)**:
  - `DEL apikey:quota:{<key_id>}` invalidates only the quota mirror hash (preserving `apikey:quota_inflight:{<id>}` and `apikey:quota_inflight_amt:{<id>}`), avoiding double-adds onto already-reseeded hashes.
- **Auth cache invalidation**:
  - `INCR apikey:auth:user_gen:<uid>` + `PUBLISH auth:cache:invalidate user:<uid>:<epoch>` and per-key `DEL apikey:auth:v<ver>:<hash>` + `PUBLISH auth:cache:invalidate <hash>`.

---

## Workflow 2: Group Merge & Safe Soft-Delete (`merge-group`)

### Scope & Safety Guards

- Locks `groups WHERE id IN (source, target) ORDER BY id FOR UPDATE`; verifies both exist, neither is soft-deleted, target group has `status = 'active'` (a disabled source may still merge into an active target), `source != target`, and both share the same `platform` (unless `--allow-cross-platform` is set).
- When the target group has `subscription_type = 'subscription'`, preflight rejects any active team-scoped migrated keys (`team_id IS NOT NULL`, preventing `403 TEAM_SUBSCRIPTION_NOT_SUPPORTED`) and verifies all non-team migrated key owners hold an active target subscription (`status = 'active' AND deleted_at IS NULL AND expires_at > NOW()`, preventing `403 SUBSCRIPTION_NOT_FOUND`).
- Creates idempotent backup tables in the pinned schema:
  - `ops_merge_<run_id>_meta` (including `redis_apply_synced_at` / `redis_rollback_synced_at`)
  - `ops_merge_<run_id>_api_keys`
  - `ops_merge_<run_id>_routes`
  - `ops_merge_<run_id>_allowed` (records `target_existed` and `target_created_at` from `INSERT ... RETURNING`)
  - `ops_merge_<run_id>_account_groups`
  - `ops_merge_<run_id>_group`
- Validates directly-bound active keys do not carry malformed non-empty `key_hash` values (which would fail the `auth_cache_invalidation_outbox` 64-hex CHECK inside the DB trigger), then migrates active `api_keys.group_id` from `source` to `target`.
- Deduplicates active `api_key_group_routes` across all 3 cases while keeping unrelated group routes completely untouched:
  1. **Non-overlapping (`target` absent)**: `UPDATE group_id = target` in-place (preserves `position`).
  2. **Overlapping with `pos(target) < pos(source)`**: `DELETE` source row (keeps earlier `target` position).
  3. **Overlapping with `pos(source) < pos(target)`**: `DELETE` later target row first, then `UPDATE` source row `group_id = target` (keeps earlier `source` position).
- Cleans stale `source` routes on soft-deleted keys.
- Validates every route-only migrated active key resolves a valid `^[0-9a-f]{64}$` hash (falling back to `sha256(key)` if stored `key_hash` is empty/malformed, or aborting preflight with the offending `api_key_id` if neither is valid), then enqueues into `auth_cache_invalidation_outbox`.
- Migrates `user_allowed_groups` (`INSERT ... ON CONFLICT DO NOTHING RETURNING user_id, created_at`, recording `target_existed = FALSE` and `target_created_at` for newly inserted target grants, then `DELETE` source rows).
- With `--delete-source` (executed only after all pre-delete invariants pass):
  - Backs up and detaches `account_groups WHERE group_id = source`.
  - Soft-deletes `composite_model_routes` and the source row in `groups` (`deleted_at = NOW()`).
  - Enqueues `group_changed` in `scheduler_outbox`.
  - **Never modifies `accounts`** and asserts active `accounts` count is unchanged.
- **Rollback drift guard**: `--rollback` locks both groups (aborting with `ErrRollbackDrift` if `delete_source = false` and source was independently soft-deleted after the merge) and all affected `api_keys`, verifying current `api_keys.group_id`, `api_key_group_routes`, and newly granted `user_allowed_groups` (`created_at` identity) still match expected post-merge state before reverting.

### Mandatory Invariant Assertions

| Assertion | Requirement |
| --- | --- |
| `rem_active_keys_src` | `0` active `api_keys` remain on `source` |
| `rem_routes_src` | `0` rows remain in `api_key_group_routes` for `source` |
| `duplicate_tgt_routes` | `0` keys have duplicate `target` rows |
| `route_keys_missing_tgt` | `0` migrated active route keys lack a `target` row |
| `other_routes_drift` | `0` changes to unrelated group routes on migrated keys |
| `rem_allowed_src` | `0` rows remain in `user_allowed_groups` for `source` |
| `active_accounts_drift` | `0` change to `COUNT(*) FROM accounts WHERE deleted_at IS NULL` |

### Commands

```bash
# 1. Dry-run first (full migration + --delete-source preview inside ROLLBACK)
./ops-reconcile merge-group \
  --run-id 20260601_merge_101_102 \
  --source-group-id 101 \
  --target-group-id 102 \
  --delete-source \
  --json

# 2. Apply after verifying invariants
./ops-reconcile merge-group \
  --run-id 20260601_merge_101_102 \
  --source-group-id 101 \
  --target-group-id 102 \
  --delete-source \
  --apply

# 3. Resume pending Redis auth-cache invalidations if Redis failed after PG commit
./ops-reconcile merge-group \
  --run-id 20260601_merge_101_102 \
  --sync-redis-only

# 4. Rollback if needed (drift-checked restoration)
./ops-reconcile merge-group \
  --run-id 20260601_merge_101_102 \
  --rollback
```

---

## Post-Run Hygiene

- Keep `ops_refund_<run_id>_*` and `ops_merge_<run_id>_*` backup tables until post-incident financial reconciliation and customer verification are complete (recommended retention: at least 7–30 days).
- Never drop backup tables while a rollback window is still open.
