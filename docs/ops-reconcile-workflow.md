# Operations Reconciliation Workflows (`ops-reconcile`)

`cmd/ops-reconcile` packages two idempotent, auditable PostgreSQL (with optional targeted Redis cache sync) maintenance workflows for `sub2api`:

1. **`reprice-refund`** — Historical billing repricing, user balance refund, API key quota restoration, and optional `group_rate_history` cleanup.
2. **`merge-group`** — Active API key migration, 3-case multi-group smart-routing deduplication, `user_allowed_groups` migration, auth cache outbox enqueueing, and optional safe source-group soft-delete.

Both workflows default to **`--dry-run`** (`BEGIN; ... ROLLBACK;` with full reconciliation output), commit under **`--apply`** only when every reconciliation invariant equals zero, and support **`--rollback`** from persisted backup tables.

---

## Build & Credentials

Build from `backend/`:

```bash
go build -o ops-reconcile ./cmd/ops-reconcile
```

Pass credentials via environment variables so secrets do not appear in process `argv` or shell history:

```bash
export DATABASE_DSN="postgres://<db_user>:<db_password>@127.0.0.1:5432/sub2api?sslmode=disable"
# Optional: targeted Redis cache synchronization (never runs SCAN)
export REDIS_ADDR="127.0.0.1:6379"
export REDIS_PASSWORD="<redis_password>"
export REDIS_DB="0"
```

### Run Identifier Rules (`--run-id`)

- Strictly validated against `^[a-z0-9_]{1,40}$`.
- PostgreSQL enforces a 63-byte identifier limit (`NAMEDATALEN - 1`), so keep `--run-id` at `<= 39` chars for `reprice-refund` (`ops_refund_<run_id>_rate_history`) and `<= 38` chars for `merge-group` (`ops_merge_<run_id>_account_groups`).
- Always use a fresh, descriptive `--run-id` per incident (e.g., `20260601_grp101_ratefix`).

---

## Workflow 1: Historical Billing Repricing & Refund (`reprice-refund`)

### Scope & Safety Guards

- Targets `usage_logs` for `--group-id` where `rate_multiplier = --from-rate` inside the closed window `[--since, --until]`.
- Recomputes:
  - `new_actual_cost = ROUND((total_cost * to_rate)::numeric, 10)`
  - `row_refund = actual_cost - new_actual_cost`
- **Never modifies** `total_cost`, `account_rate_multiplier`, or `account_stats_cost`.
- Filters strictly to pure balance-billed rows (`billing_type = 0 AND subscription_id IS NULL AND team_id IS NULL AND actual_cost > new_actual_cost`) and excludes rows linked to `subsite_commission_ledger`. Preflight reports exact counts of all excluded categories (subscription, team, subsite commission hits, non-positive refund rows).
- Creates idempotent backup tables:
  - `ops_refund_<run_id>_meta`
  - `ops_refund_<run_id>_usage`
  - `ops_refund_<run_id>_users`
  - `ops_refund_<run_id>_keys`
  - `ops_refund_<run_id>_rate_history`
- Locks affected `users` in deterministic `ORDER BY u.id FOR UPDATE` and affected `quota > 0` `api_keys` in deterministic `ORDER BY k.id FOR UPDATE`.
- Prevents double-refunds via `redeem_codes.source_ref = 'refund:' || run_id || ':run' || run_no || ':user' || user_id` (`NOT EXISTS` guard on both balance credit and ledger insert).
- Credits `users.balance` (`ROUND(SUM(row_refund)::numeric, 8)`), inserts hash-only user-visible `redeem_codes` (`type='admin_balance'`, `status='used'`, `code=NULL`) + `redeem_code_hashes`, and decrements `api_keys.quota_used = GREATEST(quota_used - refund, 0)`.
- With `--clean-rate-history`: backs up erroneous `group_rate_history` hops matching `prev -> from_rate -> to_rate` overlapping `[--since, --until]`:
  - `prev != to_rate`: deletes `prev -> from_rate` and rewrites `from_rate -> to_rate` to `prev -> to_rate`.
  - `prev == to_rate`: deletes both rows so no zero-delta noise remains.

### Mandatory Reconciliation Assertions (Gate `COMMIT`)

`--apply` commits only when all four assertions equal zero; any non-zero value aborts and rolls back:

| Assertion | Requirement |
| --- | --- |
| `max_balance_drift` | `0` (`MAX(ABS(u.balance - (old_balance + refund_amount)))`) |
| `users_missing_redeem` | `0` (every refunded user has a matching `admin_balance` `redeem_codes` row) |
| `remaining_from_rate_rows` | `0` (no eligible balance-billed `from_rate` rows remain in `[since, until]`) |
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

# 3. Rollback if needed (restores usage_logs, balances, redeem_codes, quota_used, rate_history)
./ops-reconcile reprice-refund \
  --run-id 20260601_grp101_fix \
  --group-id 101 \
  --rollback
```

### Redis Cache Behavior (`reprice-refund`)

When `REDIS_ADDR` / `--redis-addr` is configured (skipped during `--dry-run`; never uses `SCAN`):

- **`--apply` (positive refund)**:
  - `DEL billing:balance:<uid>`
  - `DEL apikey:quota:{<key_id>}`
  - `INCR apikey:auth:user_gen:<uid>` + `PUBLISH auth:cache:invalidate user:<uid>:<epoch>` (plus key-hash invalidations for quota-updated keys)
- **`--rollback` (merge-settlement safe)**:
  - Runs an atomic Lua relative deduction on `billing:balance:<uid>` with `KEEPTTL` (`current - delta`), preserving TTL and avoiding resurrection of unsettled charges in `billing_balance_settlements`. Missing keys stay missing.
  - Runs an atomic Lua relative `HINCRBYFLOAT` on `apikey:quota:{<key_id>}` only if the hash exists.
  - Publishes `auth:cache:invalidate` invalidations.

---

## Workflow 2: Group Merge & Safe Soft-Delete (`merge-group`)

### Scope & Safety Guards

- Locks `groups WHERE id IN (source, target) ORDER BY id FOR UPDATE`; verifies both exist, neither is soft-deleted, `source != target`, and both share the same `platform` (unless `--allow-cross-platform` is set).
- Creates idempotent backup tables:
  - `ops_merge_<run_id>_meta`
  - `ops_merge_<run_id>_api_keys`
  - `ops_merge_<run_id>_routes`
  - `ops_merge_<run_id>_allowed`
  - `ops_merge_<run_id>_account_groups`
  - `ops_merge_<run_id>_group`
- Migrates active `api_keys.group_id` from `source` to `target` (existing DB trigger enqueues auth cache invalidations).
- Deduplicates active `api_key_group_routes` across all 3 cases while keeping unrelated group routes completely untouched:
  1. **Non-overlapping (`target` absent)**: `UPDATE group_id = target` in-place (preserves `position`).
  2. **Overlapping with `pos(target) < pos(source)`**: `DELETE` source row (keeps earlier `target` position).
  3. **Overlapping with `pos(source) < pos(target)`**: `DELETE` later target row first, then `UPDATE` source row `group_id = target` (keeps earlier `source` position).
- Cleans stale `source` routes on soft-deleted keys.
- Migrates `user_allowed_groups` (`INSERT ... ON CONFLICT DO NOTHING`, then `DELETE` source rows; records `target_existed` in backup for exact rollback).
- Enqueues route-only migrated active keys' `key_hash` into `auth_cache_invalidation_outbox`.
- With `--delete-source` (executed only after all pre-delete invariants pass):
  - Backs up and detaches `account_groups WHERE group_id = source`.
  - Soft-deletes `composite_model_routes` and the source row in `groups` (`deleted_at = NOW()`).
  - Enqueues `group_changed` in `scheduler_outbox`.
  - **Never modifies `accounts`** and asserts active `accounts` count is unchanged.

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

# 3. Rollback if needed (restores source group, composite routes, account_groups, allowed groups, routes, and api_keys)
./ops-reconcile merge-group \
  --run-id 20260601_merge_101_102 \
  --rollback
```

---

## Post-Run Hygiene

- Keep `ops_refund_<run_id>_*` and `ops_merge_<run_id>_*` backup tables until post-incident financial reconciliation and customer verification are complete (recommended retention: at least 7–30 days).
- Never drop backup tables while a rollback window is still open.
