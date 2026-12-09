package opsreconcile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

const (
	routeActionUpdateToTarget      = "update_to_target"
	routeActionDeleteSourceOverlap = "delete_source_overlap"
	routeActionDeleteTargetLater   = "delete_target_later"
	routeActionDeleteStaleDeleted  = "delete_stale_deleted_key"
)

// MergeTableNames holds validated PostgreSQL backup table names for a merge-group run.
type MergeTableNames struct {
	Meta          string `json:"meta"`
	APIKeys       string `json:"api_keys"`
	Routes        string `json:"routes"`
	Allowed       string `json:"allowed"`
	AccountGroups string `json:"account_groups"`
	Group         string `json:"group"`
}

// NewMergeTableNames validates runID and returns the six audit/backup table names.
func NewMergeTableNames(runID string) (MergeTableNames, error) {
	var t MergeTableNames
	var err error
	if t.Meta, err = buildSafeTableName("ops_merge_", runID, "meta"); err != nil {
		return t, err
	}
	if t.APIKeys, err = buildSafeTableName("ops_merge_", runID, "api_keys"); err != nil {
		return t, err
	}
	if t.Routes, err = buildSafeTableName("ops_merge_", runID, "routes"); err != nil {
		return t, err
	}
	if t.Allowed, err = buildSafeTableName("ops_merge_", runID, "allowed"); err != nil {
		return t, err
	}
	if t.AccountGroups, err = buildSafeTableName("ops_merge_", runID, "account_groups"); err != nil {
		return t, err
	}
	if t.Group, err = buildSafeTableName("ops_merge_", runID, "group"); err != nil {
		return t, err
	}
	return t, nil
}

// MergeGroupOptions configures the merge-group workflow.
type MergeGroupOptions struct {
	RunID              string
	SourceGroupID      int64
	TargetGroupID      int64
	Mode               ExecutionMode
	AllowCrossPlatform bool
	DeleteSource       bool
	LockTimeout        time.Duration
	StatementTimeout   time.Duration
}

// Validate checks all input invariants before opening a database transaction.
func (o MergeGroupOptions) Validate() error {
	if err := o.Mode.Validate(); err != nil {
		return err
	}
	if _, err := NewMergeTableNames(o.RunID); err != nil {
		return err
	}
	if o.Mode == ModeRollback {
		if o.SourceGroupID < 0 || o.TargetGroupID < 0 {
			return errors.New("source_group_id and target_group_id must not be negative")
		}
		if o.SourceGroupID > 0 && o.TargetGroupID > 0 && o.SourceGroupID == o.TargetGroupID {
			return errors.New("source_group_id and target_group_id must differ")
		}
		return nil
	}
	if o.SourceGroupID <= 0 || o.TargetGroupID <= 0 {
		return errors.New("source_group_id and target_group_id must be positive")
	}
	if o.SourceGroupID == o.TargetGroupID {
		return errors.New("source_group_id and target_group_id must differ")
	}
	return nil
}

// APIKeyGroupRoute models one row of api_key_group_routes for pure domain
// deduplication planning and testing.
type APIKeyGroupRoute struct {
	APIKeyID   int64
	GroupID    int64
	Position   int
	CreatedAt  time.Time
	KeyDeleted bool
}

// RouteDedupPlan summarizes the deterministic 3-case deduplication plan plus
// stale-route cleanup while keeping all other group routes untouched.
type RouteDedupPlan struct {
	NonOverlappingUpdates []APIKeyGroupRoute // Case 1: target absent -> UPDATE group_id = target in-place
	OverlapDeleteSource   []APIKeyGroupRoute // Case 2: pos(target) < pos(source) -> DELETE source row
	OverlapDeleteTarget   []APIKeyGroupRoute // Case 3a: pos(source) < pos(target) -> DELETE later target row
	OverlapUpdateSource   []APIKeyGroupRoute // Case 3b: pos(source) < pos(target) -> UPDATE source to target
	StaleDeletedKeyRoutes []APIKeyGroupRoute // Soft-deleted keys with source route -> DELETE
	UntouchedOtherRoutes  []APIKeyGroupRoute // Routes for groups other than source/target -> untouched
}

// PlanRouteDeduplication computes the exact 3-case smart-routing deduplication
// plan for migrating sourceGroupID -> targetGroupID without mutating unrelated routes.
func PlanRouteDeduplication(routes []APIKeyGroupRoute, sourceGroupID, targetGroupID int64) RouteDedupPlan {
	var plan RouteDedupPlan
	byKey := make(map[int64][]APIKeyGroupRoute)
	keyIDs := make([]int64, 0)
	for _, r := range routes {
		if _, exists := byKey[r.APIKeyID]; !exists {
			keyIDs = append(keyIDs, r.APIKeyID)
		}
		byKey[r.APIKeyID] = append(byKey[r.APIKeyID], r)
	}
	sort.Slice(keyIDs, func(i, j int) bool { return keyIDs[i] < keyIDs[j] })

	for _, keyID := range keyIDs {
		keyRoutes := byKey[keyID]
		sort.SliceStable(keyRoutes, func(i, j int) bool {
			if keyRoutes[i].Position != keyRoutes[j].Position {
				return keyRoutes[i].Position < keyRoutes[j].Position
			}
			return keyRoutes[i].GroupID < keyRoutes[j].GroupID
		})

		var srcRow, tgtRow *APIKeyGroupRoute
		for i := range keyRoutes {
			r := keyRoutes[i]
			switch r.GroupID {
			case sourceGroupID:
				cp := r
				srcRow = &cp
			case targetGroupID:
				cp := r
				tgtRow = &cp
			default:
				plan.UntouchedOtherRoutes = append(plan.UntouchedOtherRoutes, r)
			}
		}
		if srcRow == nil {
			continue
		}
		if srcRow.KeyDeleted {
			plan.StaleDeletedKeyRoutes = append(plan.StaleDeletedKeyRoutes, *srcRow)
			continue
		}
		if tgtRow == nil {
			plan.NonOverlappingUpdates = append(plan.NonOverlappingUpdates, *srcRow)
			continue
		}
		if tgtRow.Position < srcRow.Position {
			plan.OverlapDeleteSource = append(plan.OverlapDeleteSource, *srcRow)
		} else {
			plan.OverlapDeleteTarget = append(plan.OverlapDeleteTarget, *tgtRow)
			plan.OverlapUpdateSource = append(plan.OverlapUpdateSource, *srcRow)
		}
	}
	return plan
}

// SimulateRouteDeduplication applies PlanRouteDeduplication to a slice of routes
// and returns the resulting ordered route set (for deterministic verification).
func SimulateRouteDeduplication(routes []APIKeyGroupRoute, sourceGroupID, targetGroupID int64) []APIKeyGroupRoute {
	plan := PlanRouteDeduplication(routes, sourceGroupID, targetGroupID)

	type keyGroup struct {
		apiKeyID int64
		groupID  int64
	}
	toDelete := make(map[keyGroup]struct{})
	toUpdate := make(map[keyGroup]struct{})
	for _, r := range plan.StaleDeletedKeyRoutes {
		toDelete[keyGroup{r.APIKeyID, r.GroupID}] = struct{}{}
	}
	for _, r := range plan.OverlapDeleteSource {
		toDelete[keyGroup{r.APIKeyID, r.GroupID}] = struct{}{}
	}
	for _, r := range plan.OverlapDeleteTarget {
		toDelete[keyGroup{r.APIKeyID, r.GroupID}] = struct{}{}
	}
	for _, r := range plan.NonOverlappingUpdates {
		toUpdate[keyGroup{r.APIKeyID, r.GroupID}] = struct{}{}
	}
	for _, r := range plan.OverlapUpdateSource {
		toUpdate[keyGroup{r.APIKeyID, r.GroupID}] = struct{}{}
	}

	out := make([]APIKeyGroupRoute, 0, len(routes))
	for _, r := range routes {
		kg := keyGroup{r.APIKeyID, r.GroupID}
		if _, del := toDelete[kg]; del {
			continue
		}
		if _, upd := toUpdate[kg]; upd {
			r.GroupID = targetGroupID
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].APIKeyID != out[j].APIKeyID {
			return out[i].APIKeyID < out[j].APIKeyID
		}
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].GroupID < out[j].GroupID
	})
	return out
}

// MergeReconciliation holds all pre-commit/pre-delete and post-delete invariant checks.
type MergeReconciliation struct {
	RemActiveKeysSrc     int64 `json:"rem_active_keys_src"`
	RemRoutesSrc         int64 `json:"rem_routes_src"`
	DuplicateTgtRoutes   int64 `json:"duplicate_tgt_routes"`
	RouteKeysMissingTgt  int64 `json:"route_keys_missing_tgt"`
	OtherRoutesDrift     int64 `json:"other_routes_drift"`
	RemAllowedSrc        int64 `json:"rem_allowed_src"`
	ActiveAccountsBefore int64 `json:"active_accounts_before"`
	ActiveAccountsAfter  int64 `json:"active_accounts_after"`
	ActiveAccountsDrift  int64 `json:"active_accounts_drift"`
}

// PreDeletePassed reports whether all pre-commit/pre-delete merge invariants hold.
func (r MergeReconciliation) PreDeletePassed() bool {
	return r.RemActiveKeysSrc == 0 &&
		r.RemRoutesSrc == 0 &&
		r.DuplicateTgtRoutes == 0 &&
		r.RouteKeysMissingTgt == 0 &&
		r.OtherRoutesDrift == 0 &&
		r.RemAllowedSrc == 0
}

// AllPassed reports whether both pre-delete and post-delete invariants hold.
func (r MergeReconciliation) AllPassed() bool {
	return r.PreDeletePassed() && r.ActiveAccountsDrift == 0
}

// FailureDetail describes every failing invariant for actionable operator output.
func (r MergeReconciliation) FailureDetail() string {
	var parts []string
	if r.RemActiveKeysSrc != 0 {
		parts = append(parts, fmt.Sprintf("rem_active_keys_src=%d", r.RemActiveKeysSrc))
	}
	if r.RemRoutesSrc != 0 {
		parts = append(parts, fmt.Sprintf("rem_routes_src=%d", r.RemRoutesSrc))
	}
	if r.DuplicateTgtRoutes != 0 {
		parts = append(parts, fmt.Sprintf("duplicate_tgt_routes=%d", r.DuplicateTgtRoutes))
	}
	if r.RouteKeysMissingTgt != 0 {
		parts = append(parts, fmt.Sprintf("route_keys_missing_tgt=%d", r.RouteKeysMissingTgt))
	}
	if r.OtherRoutesDrift != 0 {
		parts = append(parts, fmt.Sprintf("other_routes_drift=%d", r.OtherRoutesDrift))
	}
	if r.RemAllowedSrc != 0 {
		parts = append(parts, fmt.Sprintf("rem_allowed_src=%d", r.RemAllowedSrc))
	}
	if r.ActiveAccountsDrift != 0 {
		parts = append(parts, fmt.Sprintf("active_accounts_drift=%d (before=%d after=%d)",
			r.ActiveAccountsDrift, r.ActiveAccountsBefore, r.ActiveAccountsAfter))
	}
	return strings.Join(parts, ", ")
}

// MergeRouteStats breaks down route deduplication mutations by case.
type MergeRouteStats struct {
	StaleDeletedKeyRoutesDeleted int64 `json:"stale_deleted_key_routes_deleted"`
	OverlapSourceDeleted         int64 `json:"overlap_source_deleted"`
	OverlapTargetLaterDeleted    int64 `json:"overlap_target_later_deleted"`
	SourceUpdatedToTarget        int64 `json:"source_updated_to_target"`
}

// MergeGroupReport is the structured execution summary returned to operators.
type MergeGroupReport struct {
	Mode                   ExecutionMode        `json:"mode"`
	RunID                  string               `json:"run_id"`
	SourceGroupID          int64                `json:"source_group_id"`
	TargetGroupID          int64                `json:"target_group_id"`
	SourcePlatform         string               `json:"source_platform,omitempty"`
	TargetPlatform         string               `json:"target_platform,omitempty"`
	DeleteSource           bool                 `json:"delete_source"`
	Tables                 MergeTableNames      `json:"tables"`
	Committed              bool                 `json:"committed"`
	AlreadyApplied         bool                 `json:"already_applied,omitempty"`
	APIKeysMigrated        int64                `json:"api_keys_migrated"`
	RouteStats             MergeRouteStats      `json:"route_stats"`
	RoutesRestored         int64                `json:"routes_restored,omitempty"`
	AllowedMigrated        int64                `json:"allowed_migrated"`
	OutboxEnqueued         int64                `json:"outbox_enqueued"`
	AccountGroupsDetached  int64                `json:"account_groups_detached,omitempty"`
	AccountGroupsRestored  int64                `json:"account_groups_restored,omitempty"`
	CompositeRoutesTouched int64                `json:"composite_routes_touched,omitempty"`
	SourceGroupSoftDeleted bool                 `json:"source_group_soft_deleted,omitempty"`
	SourceGroupRestored    bool                 `json:"source_group_restored,omitempty"`
	Reconciliation         *MergeReconciliation `json:"reconciliation,omitempty"`
	Redis                  RedisSyncSummary     `json:"redis"`
}

type lockedGroupInfo struct {
	ID        int64
	Name      string
	Platform  string
	Status    string
	DeletedAt sql.NullTime
}

type otherRoutesSignature struct {
	Count  int64
	PosSum int64
	GrpSum int64
}

func (a otherRoutesSignature) driftFrom(b otherRoutesSignature) int64 {
	return absInt64(a.Count-b.Count) + absInt64(a.PosSum-b.PosSum) + absInt64(a.GrpSum-b.GrpSum)
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// RunMergeGroup executes the group merge workflow in dry-run (ROLLBACK),
// apply (COMMIT after all invariants pass), or rollback mode.
func RunMergeGroup(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts MergeGroupOptions,
) (*MergeGroupReport, error) {
	if db == nil {
		return nil, errors.New("database handle is nil")
	}
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	tables, err := NewMergeTableNames(opts.RunID)
	if err != nil {
		return nil, err
	}
	if opts.Mode == ModeRollback {
		return runMergeGroupRollback(ctx, db, redisSync, opts, tables)
	}
	return runMergeGroupApply(ctx, db, redisSync, opts, tables)
}

func runMergeGroupApply(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts MergeGroupOptions,
	tables MergeTableNames,
) (*MergeGroupReport, error) {
	report := &MergeGroupReport{
		Mode:          opts.Mode,
		RunID:         opts.RunID,
		SourceGroupID: opts.SourceGroupID,
		TargetGroupID: opts.TargetGroupID,
		DeleteSource:  opts.DeleteSource,
		Tables:        tables,
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := applyTxTimeouts(ctx, tx, opts.LockTimeout, opts.StatementTimeout); err != nil {
		return nil, err
	}

	// 1. Create idempotent backup tables first so we can check prior run status safely.
	if err := createMergeBackupTables(ctx, tx, tables); err != nil {
		return nil, err
	}

	// 2. Check existing run metadata for idempotency / collision guard.
	var prevSrc, prevTgt int64
	var prevStatus string
	metaErr := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`SELECT source_group_id, target_group_id, status FROM %s WHERE run_id = $1 FOR UPDATE`, tables.Meta),
		opts.RunID,
	).Scan(&prevSrc, &prevTgt, &prevStatus)
	if metaErr == nil {
		if prevSrc != opts.SourceGroupID || prevTgt != opts.TargetGroupID {
			return nil, fmt.Errorf("run_id %q already recorded for merge %d -> %d (requested %d -> %d)",
				opts.RunID, prevSrc, prevTgt, opts.SourceGroupID, opts.TargetGroupID)
		}
		if prevStatus == "rolled_back" {
			return nil, fmt.Errorf("run_id %q was previously rolled back; use a new --run-id to preserve audit trail", opts.RunID)
		}
		if prevStatus == "applied" {
			report.AlreadyApplied = true
			if err := tx.Rollback(); err != nil {
				return nil, fmt.Errorf("rollback idempotent merge transaction: %w", err)
			}
			return report, nil
		}
	} else if !errors.Is(metaErr, sql.ErrNoRows) {
		return nil, fmt.Errorf("check merge metadata: %w", metaErr)
	}

	// 3. Lock groups WHERE id IN (source, target) ORDER BY id FOR UPDATE.
	srcGroup, tgtGroup, err := lockAndValidateMergeGroups(ctx, tx, opts.SourceGroupID, opts.TargetGroupID, opts.AllowCrossPlatform)
	if err != nil {
		return nil, err
	}
	report.SourcePlatform = srcGroup.Platform
	report.TargetPlatform = tgtGroup.Platform

	// 4. Record merge metadata.
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (
				run_id, source_group_id, target_group_id, source_platform, target_platform,
				allow_cross_platform, delete_source, status
			) VALUES ($1, $2, $3, $4, $5, $6, $7, 'applied')`, tables.Meta),
		opts.RunID,
		opts.SourceGroupID,
		opts.TargetGroupID,
		srcGroup.Platform,
		tgtGroup.Platform,
		opts.AllowCrossPlatform,
		opts.DeleteSource,
	); err != nil {
		return nil, fmt.Errorf("insert merge metadata: %w", err)
	}

	// 5. Lock affected api_keys deterministically to prevent concurrent route/group edits.
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		`SELECT id
		 FROM api_keys
		 WHERE (group_id = $1 AND deleted_at IS NULL)
		    OR id IN (SELECT DISTINCT api_key_id FROM api_key_group_routes WHERE group_id = $1)
		 ORDER BY id
		 FOR UPDATE`,
		opts.SourceGroupID,
	); err != nil {
		return nil, fmt.Errorf("lock affected api_keys: %w", err)
	}

	// 6. Snapshot baseline active accounts count and untouched other-group routes signature.
	rec := MergeReconciliation{}
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint FROM accounts WHERE deleted_at IS NULL`,
	).Scan(&rec.ActiveAccountsBefore); err != nil {
		return nil, fmt.Errorf("snapshot active accounts count: %w", err)
	}

	var otherBefore otherRoutesSignature
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint,
		        COALESCE(SUM(r.position::bigint), 0)::bigint,
		        COALESCE(SUM(r.group_id), 0)::bigint
		 FROM api_key_group_routes r
		 WHERE r.api_key_id IN (
		     SELECT DISTINCT api_key_id FROM api_key_group_routes WHERE group_id = $1
		 )
		   AND r.group_id NOT IN ($1, $2)`,
		opts.SourceGroupID,
		opts.TargetGroupID,
	).Scan(&otherBefore.Count, &otherBefore.PosSum, &otherBefore.GrpSum); err != nil {
		return nil, fmt.Errorf("snapshot other-group routes signature: %w", err)
	}

	// 7. Backup & migrate active api_keys.group_id = source -> target.
	// Note: trg_api_keys_auth_cache_invalidation automatically enqueues these keys.
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (api_key_id, old_group_id, new_group_id, key_hash)
			SELECT k.id,
			       k.group_id,
			       $2,
			       COALESCE(NULLIF(k.key_hash, ''), '')
			FROM api_keys k
			WHERE k.group_id = $1
			  AND k.deleted_at IS NULL
			ORDER BY k.id
			ON CONFLICT (api_key_id) DO NOTHING`, tables.APIKeys),
		opts.SourceGroupID,
		opts.TargetGroupID,
	); err != nil {
		return nil, fmt.Errorf("backup api_keys: %w", err)
	}

	res, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			UPDATE api_keys k
			SET group_id = $2,
			    updated_at = NOW()
			FROM %s b
			WHERE k.id = b.api_key_id
			  AND k.group_id = $1
			  AND k.deleted_at IS NULL`, tables.APIKeys),
		opts.SourceGroupID,
		opts.TargetGroupID,
	)
	if err != nil {
		return nil, fmt.Errorf("migrate api_keys.group_id: %w", err)
	}
	report.APIKeysMigrated, _ = res.RowsAffected()

	// 8. Backup & execute exact 3-case deduplication + stale soft-deleted route cleanup.
	if err := backupMergeRoutes(ctx, tx, tables.Routes, opts.SourceGroupID, opts.TargetGroupID); err != nil {
		return nil, err
	}

	// 8a. Clean stale source routes on soft-deleted keys.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM api_key_group_routes r
			USING %s b
			WHERE r.api_key_id = b.api_key_id
			  AND r.group_id = b.group_id
			  AND b.action = $1`, tables.Routes),
		routeActionDeleteStaleDeleted,
	)
	if err != nil {
		return nil, fmt.Errorf("delete stale soft-deleted key routes: %w", err)
	}
	report.RouteStats.StaleDeletedKeyRoutesDeleted, _ = res.RowsAffected()

	// 8b. Case 2: overlapping with pos(target) < pos(source) -> DELETE source row.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM api_key_group_routes r
			USING %s b
			WHERE r.api_key_id = b.api_key_id
			  AND r.group_id = b.group_id
			  AND b.action = $1`, tables.Routes),
		routeActionDeleteSourceOverlap,
	)
	if err != nil {
		return nil, fmt.Errorf("delete overlapping source routes (pos(target) < pos(source)): %w", err)
	}
	report.RouteStats.OverlapSourceDeleted, _ = res.RowsAffected()

	// 8c. Case 3a: overlapping with pos(source) < pos(target) -> DELETE later target row first.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM api_key_group_routes r
			USING %s b
			WHERE r.api_key_id = b.api_key_id
			  AND r.group_id = b.group_id
			  AND b.action = $1`, tables.Routes),
		routeActionDeleteTargetLater,
	)
	if err != nil {
		return nil, fmt.Errorf("delete later target routes (pos(source) < pos(target)): %w", err)
	}
	report.RouteStats.OverlapTargetLaterDeleted, _ = res.RowsAffected()

	// 8d. Case 1 (non-overlapping) + Case 3b (freed source with earlier position):
	// UPDATE group_id = target in-place, preserving position.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			UPDATE api_key_group_routes r
			SET group_id = $1
			FROM %s b
			WHERE r.api_key_id = b.api_key_id
			  AND r.group_id = b.group_id
			  AND b.action = $2`, tables.Routes),
		opts.TargetGroupID,
		routeActionUpdateToTarget,
	)
	if err != nil {
		return nil, fmt.Errorf("update source routes to target group: %w", err)
	}
	report.RouteStats.SourceUpdatedToTarget, _ = res.RowsAffected()

	// 9. Backup & migrate user_allowed_groups (ON CONFLICT DO NOTHING + delete source).
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (user_id, group_id, created_at, target_existed)
			SELECT uag.user_id,
			       uag.group_id,
			       uag.created_at,
			       EXISTS (
			           SELECT 1 FROM user_allowed_groups t
			           WHERE t.user_id = uag.user_id AND t.group_id = $2
			       )
			FROM user_allowed_groups uag
			WHERE uag.group_id = $1
			ORDER BY uag.user_id
			ON CONFLICT (user_id, group_id) DO NOTHING`, tables.Allowed),
		opts.SourceGroupID,
		opts.TargetGroupID,
	); err != nil {
		return nil, fmt.Errorf("backup user_allowed_groups: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO user_allowed_groups (user_id, group_id)
			SELECT user_id, $1
			FROM %s
			ON CONFLICT (user_id, group_id) DO NOTHING`, tables.Allowed),
		opts.TargetGroupID,
	); err != nil {
		return nil, fmt.Errorf("insert target user_allowed_groups: %w", err)
	}

	res, err = tx.ExecContext(
		ctx,
		`DELETE FROM user_allowed_groups WHERE group_id = $1`,
		opts.SourceGroupID,
	)
	if err != nil {
		return nil, fmt.Errorf("delete source user_allowed_groups: %w", err)
	}
	report.AllowedMigrated, _ = res.RowsAffected()

	// 10. Enqueue route-only migrated active keys' key_hash into auth_cache_invalidation_outbox.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO auth_cache_invalidation_outbox (cache_key)
			SELECT DISTINCT lower(COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex')))
			FROM %s r
			JOIN api_keys k ON k.id = r.api_key_id
			WHERE r.key_deleted = FALSE
			  AND k.deleted_at IS NULL
			  AND NOT EXISTS (
			      SELECT 1 FROM %s mk
			      WHERE mk.api_key_id = r.api_key_id
			  )
			  AND (NULLIF(k.key_hash, '') IS NOT NULL OR NULLIF(k.key, '') IS NOT NULL)`,
			tables.Routes, tables.APIKeys),
	)
	if err != nil {
		return nil, fmt.Errorf("enqueue route-only auth_cache_invalidation_outbox: %w", err)
	}
	report.OutboxEnqueued, _ = res.RowsAffected()

	// 11. Assert all pre-commit / pre-delete invariants BEFORE touching source group.
	if err := verifyMergePreDeleteInvariants(ctx, tx, tables, opts.SourceGroupID, opts.TargetGroupID, otherBefore, &rec); err != nil {
		return nil, err
	}
	report.Reconciliation = &rec
	if !rec.PreDeletePassed() {
		return report, fmt.Errorf("%w: %s", ErrReconciliationFailed, rec.FailureDetail())
	}

	// 12. Optional --delete-source: detach account_groups, soft-delete composite_model_routes
	// and source group, and NEVER modify accounts rows.
	if opts.DeleteSource {
		if err := deleteMergeSourceGroup(ctx, tx, tables, srcGroup, report); err != nil {
			return nil, err
		}
	}

	// Verify active accounts count is unchanged regardless of --delete-source.
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint FROM accounts WHERE deleted_at IS NULL`,
	).Scan(&rec.ActiveAccountsAfter); err != nil {
		return nil, fmt.Errorf("verify active accounts count after merge: %w", err)
	}
	rec.ActiveAccountsDrift = absInt64(rec.ActiveAccountsAfter - rec.ActiveAccountsBefore)
	report.Reconciliation = &rec
	if !rec.AllPassed() {
		return report, fmt.Errorf("%w: %s", ErrReconciliationFailed, rec.FailureDetail())
	}

	var migratedHashes []string
	if redisSync != nil && opts.Mode == ModeApply {
		migratedHashes, err = loadMergeMigratedKeyHashes(ctx, tx, tables)
		if err != nil {
			return nil, err
		}
	}

	if opts.Mode == ModeDryRun {
		if err := tx.Rollback(); err != nil {
			return nil, fmt.Errorf("rollback dry-run merge transaction: %w", err)
		}
		report.Committed = false
		return report, nil
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit merge-group transaction: %w", err)
	}
	report.Committed = true

	if redisSync != nil {
		redisSummary, err := redisSync.SyncAuthKeyHashes(ctx, migratedHashes)
		report.Redis = redisSummary
		if err != nil {
			return report, fmt.Errorf("committed PG merge but Redis sync failed: %w", err)
		}
	}
	return report, nil
}

func runMergeGroupRollback(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts MergeGroupOptions,
	tables MergeTableNames,
) (*MergeGroupReport, error) {
	report := &MergeGroupReport{
		Mode:   ModeRollback,
		RunID:  opts.RunID,
		Tables: tables,
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin merge rollback transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := applyTxTimeouts(ctx, tx, opts.LockTimeout, opts.StatementTimeout); err != nil {
		return nil, err
	}

	exists, err := checkTableExists(ctx, tx, tables.Meta)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("backup metadata table %s does not exist", tables.Meta)
	}

	var srcID, tgtID int64
	var srcPlatform, tgtPlatform, status string
	var deleteSource bool
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT source_group_id, target_group_id, source_platform, target_platform, delete_source, status
			FROM %s
			WHERE run_id = $1
			FOR UPDATE`, tables.Meta),
		opts.RunID,
	).Scan(&srcID, &tgtID, &srcPlatform, &tgtPlatform, &deleteSource, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("no merge metadata found for run_id %q", opts.RunID)
		}
		return nil, fmt.Errorf("load merge metadata: %w", err)
	}
	if status != "applied" {
		return nil, fmt.Errorf("merge run_id %q status is %q (expected applied)", opts.RunID, status)
	}
	if opts.SourceGroupID > 0 && opts.SourceGroupID != srcID {
		return nil, fmt.Errorf("run_id %q source_group_id is %d, not %d", opts.RunID, srcID, opts.SourceGroupID)
	}
	if opts.TargetGroupID > 0 && opts.TargetGroupID != tgtID {
		return nil, fmt.Errorf("run_id %q target_group_id is %d, not %d", opts.RunID, tgtID, opts.TargetGroupID)
	}

	report.SourceGroupID = srcID
	report.TargetGroupID = tgtID
	report.SourcePlatform = srcPlatform
	report.TargetPlatform = tgtPlatform
	report.DeleteSource = deleteSource

	// Lock both groups in deterministic ORDER BY id FOR UPDATE (including soft-deleted source).
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		`SELECT id FROM groups WHERE id IN ($1, $2) ORDER BY id FOR UPDATE`,
		srcID, tgtID,
	); err != nil {
		return nil, fmt.Errorf("lock groups for rollback: %w", err)
	}

	// 1. If --delete-source was executed, restore source group, composite_model_routes, and account_groups first.
	if deleteSource {
		var oldDeletedAt sql.NullTime
		var compIDs pq.Int64Array
		if err := tx.QueryRowContext(
			ctx,
			fmt.Sprintf(`SELECT old_deleted_at, composite_route_ids FROM %s WHERE group_id = $1`, tables.Group),
			srcID,
		).Scan(&oldDeletedAt, &compIDs); err != nil {
			return nil, fmt.Errorf("load backed-up source group %d: %w", srcID, err)
		}

		res, err := tx.ExecContext(
			ctx,
			`UPDATE groups SET deleted_at = $2, updated_at = NOW() WHERE id = $1`,
			srcID,
			oldDeletedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("restore source group %d: %w", srcID, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			report.SourceGroupRestored = true
		}

		if len(compIDs) > 0 {
			res, err = tx.ExecContext(
				ctx,
				`UPDATE composite_model_routes SET deleted_at = NULL, updated_at = NOW() WHERE id = ANY($1)`,
				compIDs,
			)
			if err != nil {
				return nil, fmt.Errorf("restore composite_model_routes: %w", err)
			}
			report.CompositeRoutesTouched, _ = res.RowsAffected()
		}

		res, err = tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				INSERT INTO account_groups (account_id, group_id, priority, created_at)
				SELECT account_id, group_id, priority, created_at
				FROM %s
				ON CONFLICT (account_id, group_id) DO NOTHING`, tables.AccountGroups),
		)
		if err != nil {
			return nil, fmt.Errorf("restore account_groups: %w", err)
		}
		report.AccountGroupsRestored, _ = res.RowsAffected()

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload) VALUES ($1, NULL, $2, NULL)`,
			service.SchedulerOutboxEventGroupChanged,
			srcID,
		); err != nil {
			return nil, fmt.Errorf("enqueue scheduler_outbox on rollback: %w", err)
		}
	}

	// 2. Restore user_allowed_groups (remove newly added target entries, re-insert source entries).
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM user_allowed_groups uag
			USING %s b
			WHERE uag.user_id = b.user_id
			  AND uag.group_id = $1
			  AND b.target_existed = FALSE`, tables.Allowed),
		tgtID,
	); err != nil {
		return nil, fmt.Errorf("remove newly migrated target user_allowed_groups: %w", err)
	}
	res, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO user_allowed_groups (user_id, group_id, created_at)
			SELECT user_id, group_id, created_at
			FROM %s
			ON CONFLICT (user_id, group_id) DO NOTHING`, tables.Allowed),
	)
	if err != nil {
		return nil, fmt.Errorf("restore source user_allowed_groups: %w", err)
	}
	report.AllowedMigrated, _ = res.RowsAffected()

	// 3. Restore api_key_group_routes cleanly without unique constraint collisions:
	// First delete target rows that were migrated via update_to_target, then re-insert all backed-up rows.
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM api_key_group_routes r
			USING %s b
			WHERE r.api_key_id = b.api_key_id
			  AND r.group_id = $1
			  AND b.action = $2`, tables.Routes),
		tgtID,
		routeActionUpdateToTarget,
	); err != nil {
		return nil, fmt.Errorf("delete migrated target routes during rollback: %w", err)
	}
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO api_key_group_routes (api_key_id, group_id, position, created_at)
			SELECT api_key_id, group_id, position, created_at
			FROM %s
			ON CONFLICT (api_key_id, group_id) DO NOTHING`, tables.Routes),
	)
	if err != nil {
		return nil, fmt.Errorf("restore backed-up api_key_group_routes: %w", err)
	}
	report.RoutesRestored, _ = res.RowsAffected()

	// 4. Restore api_keys.group_id from ops_merge_<run_id>_api_keys.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			UPDATE api_keys k
			SET group_id = b.old_group_id,
			    updated_at = NOW()
			FROM %s b
			WHERE k.id = b.api_key_id
			  AND k.group_id = b.new_group_id`, tables.APIKeys),
	)
	if err != nil {
		return nil, fmt.Errorf("restore api_keys.group_id: %w", err)
	}
	report.APIKeysMigrated, _ = res.RowsAffected()

	// 5. Enqueue route-only active keys into auth_cache_invalidation_outbox.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO auth_cache_invalidation_outbox (cache_key)
			SELECT DISTINCT lower(COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex')))
			FROM %s r
			JOIN api_keys k ON k.id = r.api_key_id
			WHERE r.key_deleted = FALSE
			  AND k.deleted_at IS NULL
			  AND NOT EXISTS (
			      SELECT 1 FROM %s mk
			      WHERE mk.api_key_id = r.api_key_id
			  )
			  AND (NULLIF(k.key_hash, '') IS NOT NULL OR NULLIF(k.key, '') IS NOT NULL)`,
			tables.Routes, tables.APIKeys),
	)
	if err != nil {
		return nil, fmt.Errorf("enqueue route-only auth_cache_invalidation_outbox on rollback: %w", err)
	}
	report.OutboxEnqueued, _ = res.RowsAffected()

	// 6. Mark metadata rolled_back.
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`UPDATE %s SET status = 'rolled_back', rolled_back_at = NOW() WHERE run_id = $1`, tables.Meta),
		opts.RunID,
	); err != nil {
		return nil, fmt.Errorf("mark merge metadata rolled_back: %w", err)
	}

	var migratedHashes []string
	if redisSync != nil {
		migratedHashes, err = loadMergeMigratedKeyHashes(ctx, tx, tables)
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit merge rollback transaction: %w", err)
	}
	report.Committed = true

	if redisSync != nil {
		redisSummary, err := redisSync.SyncAuthKeyHashes(ctx, migratedHashes)
		report.Redis = redisSummary
		if err != nil {
			return report, fmt.Errorf("committed PG merge rollback but Redis sync failed: %w", err)
		}
	}
	return report, nil
}

func createMergeBackupTables(ctx context.Context, tx *sql.Tx, tables MergeTableNames) error {
	stmts := []string{
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				run_id TEXT PRIMARY KEY,
				source_group_id BIGINT NOT NULL,
				target_group_id BIGINT NOT NULL,
				source_platform TEXT NOT NULL,
				target_platform TEXT NOT NULL,
				allow_cross_platform BOOLEAN NOT NULL DEFAULT FALSE,
				delete_source BOOLEAN NOT NULL DEFAULT FALSE,
				status TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				rolled_back_at TIMESTAMPTZ NULL
			)`, tables.Meta),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				api_key_id BIGINT PRIMARY KEY,
				old_group_id BIGINT NOT NULL,
				new_group_id BIGINT NOT NULL,
				key_hash TEXT NOT NULL DEFAULT ''
			)`, tables.APIKeys),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				api_key_id BIGINT NOT NULL,
				group_id BIGINT NOT NULL,
				position INT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				key_deleted BOOLEAN NOT NULL DEFAULT FALSE,
				action TEXT NOT NULL,
				PRIMARY KEY (api_key_id, group_id)
			)`, tables.Routes),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				user_id BIGINT NOT NULL,
				group_id BIGINT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				target_existed BOOLEAN NOT NULL DEFAULT FALSE,
				PRIMARY KEY (user_id, group_id)
			)`, tables.Allowed),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				account_id BIGINT NOT NULL,
				group_id BIGINT NOT NULL,
				priority INT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (account_id, group_id)
			)`, tables.AccountGroups),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				group_id BIGINT PRIMARY KEY,
				name TEXT NOT NULL,
				platform TEXT NOT NULL,
				status TEXT NOT NULL,
				old_deleted_at TIMESTAMPTZ NULL,
				composite_route_ids BIGINT[] NOT NULL DEFAULT '{}'
			)`, tables.Group),
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create merge backup table: %w", err)
		}
	}
	return nil
}

func lockAndValidateMergeGroups(
	ctx context.Context,
	tx *sql.Tx,
	sourceGroupID, targetGroupID int64,
	allowCrossPlatform bool,
) (lockedGroupInfo, lockedGroupInfo, error) {
	var src, tgt lockedGroupInfo
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id, name, platform, status, deleted_at
		 FROM groups
		 WHERE id IN ($1, $2)
		 ORDER BY id
		 FOR UPDATE`,
		sourceGroupID,
		targetGroupID,
	)
	if err != nil {
		return src, tgt, fmt.Errorf("lock source and target groups: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var foundSrc, foundTgt bool
	for rows.Next() {
		var g lockedGroupInfo
		if err := rows.Scan(&g.ID, &g.Name, &g.Platform, &g.Status, &g.DeletedAt); err != nil {
			return src, tgt, fmt.Errorf("scan group: %w", err)
		}
		switch g.ID {
		case sourceGroupID:
			src = g
			foundSrc = true
		case targetGroupID:
			tgt = g
			foundTgt = true
		}
	}
	if err := rows.Err(); err != nil {
		return src, tgt, fmt.Errorf("iterate groups: %w", err)
	}
	if !foundSrc {
		return src, tgt, fmt.Errorf("source group %d not found", sourceGroupID)
	}
	if !foundTgt {
		return src, tgt, fmt.Errorf("target group %d not found", targetGroupID)
	}
	if src.DeletedAt.Valid {
		return src, tgt, fmt.Errorf("source group %d is already soft-deleted", sourceGroupID)
	}
	if tgt.DeletedAt.Valid {
		return src, tgt, fmt.Errorf("target group %d is soft-deleted", targetGroupID)
	}
	if !allowCrossPlatform && !strings.EqualFold(src.Platform, tgt.Platform) {
		return src, tgt, fmt.Errorf("platform mismatch: source group %d is %q, target group %d is %q (pass --allow-cross-platform to override)",
			sourceGroupID, src.Platform, targetGroupID, tgt.Platform)
	}
	return src, tgt, nil
}

func backupMergeRoutes(ctx context.Context, tx *sql.Tx, routesTable string, sourceGroupID, targetGroupID int64) error {
	// Back up all source rows (categorized into stale deleted, non-overlap, overlap-src-later, overlap-src-earlier)
	// plus any target rows that will be deleted because pos(source) < pos(target).
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (api_key_id, group_id, position, created_at, key_deleted, action)
			SELECT
				s.api_key_id,
				s.group_id,
				s.position,
				s.created_at,
				(k.deleted_at IS NOT NULL) AS key_deleted,
				CASE
					WHEN k.deleted_at IS NOT NULL THEN $3
					WHEN t.api_key_id IS NULL THEN $4
					WHEN t.position < s.position THEN $5
					ELSE $4
				END AS action
			FROM api_key_group_routes s
			JOIN api_keys k ON k.id = s.api_key_id
			LEFT JOIN api_key_group_routes t
			       ON t.api_key_id = s.api_key_id AND t.group_id = $2
			WHERE s.group_id = $1
			ORDER BY s.api_key_id
			ON CONFLICT (api_key_id, group_id) DO NOTHING`, routesTable),
		sourceGroupID,
		targetGroupID,
		routeActionDeleteStaleDeleted,
		routeActionUpdateToTarget,
		routeActionDeleteSourceOverlap,
	); err != nil {
		return fmt.Errorf("backup source api_key_group_routes: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (api_key_id, group_id, position, created_at, key_deleted, action)
			SELECT
				t.api_key_id,
				t.group_id,
				t.position,
				t.created_at,
				FALSE,
				$3
			FROM api_key_group_routes s
			JOIN api_keys k ON k.id = s.api_key_id
			JOIN api_key_group_routes t
			  ON t.api_key_id = s.api_key_id AND t.group_id = $2
			WHERE s.group_id = $1
			  AND k.deleted_at IS NULL
			  AND s.position < t.position
			ORDER BY t.api_key_id
			ON CONFLICT (api_key_id, group_id) DO NOTHING`, routesTable),
		sourceGroupID,
		targetGroupID,
		routeActionDeleteTargetLater,
	); err != nil {
		return fmt.Errorf("backup later-position target api_key_group_routes: %w", err)
	}
	return nil
}

func verifyMergePreDeleteInvariants(
	ctx context.Context,
	tx *sql.Tx,
	tables MergeTableNames,
	sourceGroupID, targetGroupID int64,
	otherBefore otherRoutesSignature,
	rec *MergeReconciliation,
) error {
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint FROM api_keys WHERE group_id = $1 AND deleted_at IS NULL`,
		sourceGroupID,
	).Scan(&rec.RemActiveKeysSrc); err != nil {
		return fmt.Errorf("verify rem_active_keys_src: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint FROM api_key_group_routes WHERE group_id = $1`,
		sourceGroupID,
	).Scan(&rec.RemRoutesSrc); err != nil {
		return fmt.Errorf("verify rem_routes_src: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint FROM (
			SELECT api_key_id
			FROM api_key_group_routes
			WHERE group_id = $1
			GROUP BY api_key_id
			HAVING COUNT(*) > 1
		) dup`,
		targetGroupID,
	).Scan(&rec.DuplicateTgtRoutes); err != nil {
		return fmt.Errorf("verify duplicate_tgt_routes: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COUNT(DISTINCT b.api_key_id)::bigint
			FROM %s b
			WHERE b.key_deleted = FALSE
			  AND NOT EXISTS (
			      SELECT 1 FROM api_key_group_routes r
			      WHERE r.api_key_id = b.api_key_id
			        AND r.group_id = $1
			  )`, tables.Routes),
		targetGroupID,
	).Scan(&rec.RouteKeysMissingTgt); err != nil {
		return fmt.Errorf("verify route_keys_missing_tgt: %w", err)
	}

	var otherAfter otherRoutesSignature
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COUNT(*)::bigint,
			       COALESCE(SUM(r.position::bigint), 0)::bigint,
			       COALESCE(SUM(r.group_id), 0)::bigint
			FROM api_key_group_routes r
			WHERE r.api_key_id IN (SELECT DISTINCT api_key_id FROM %s)
			  AND r.group_id NOT IN ($1, $2)`, tables.Routes),
		sourceGroupID,
		targetGroupID,
	).Scan(&otherAfter.Count, &otherAfter.PosSum, &otherAfter.GrpSum); err != nil {
		return fmt.Errorf("verify other_routes_drift: %w", err)
	}
	rec.OtherRoutesDrift = otherAfter.driftFrom(otherBefore)

	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint FROM user_allowed_groups WHERE group_id = $1`,
		sourceGroupID,
	).Scan(&rec.RemAllowedSrc); err != nil {
		return fmt.Errorf("verify rem_allowed_src: %w", err)
	}
	return nil
}

func deleteMergeSourceGroup(
	ctx context.Context,
	tx *sql.Tx,
	tables MergeTableNames,
	srcGroup lockedGroupInfo,
	report *MergeGroupReport,
) error {
	// 1. Back up account_groups join rows (accounts table itself is NEVER touched).
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (account_id, group_id, priority, created_at)
			SELECT account_id, group_id, priority, created_at
			FROM account_groups
			WHERE group_id = $1
			ORDER BY account_id
			ON CONFLICT (account_id, group_id) DO NOTHING`, tables.AccountGroups),
		srcGroup.ID,
	); err != nil {
		return fmt.Errorf("backup account_groups: %w", err)
	}

	// 2. Capture active composite_model_routes IDs and back up source group row.
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id FROM composite_model_routes WHERE group_id = $1 AND deleted_at IS NULL ORDER BY id`,
		srcGroup.ID,
	)
	if err != nil {
		return fmt.Errorf("select active composite_model_routes: %w", err)
	}
	var compIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan composite_model_route id: %w", err)
		}
		compIDs = append(compIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate composite_model_routes: %w", err)
	}
	_ = rows.Close()

	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (group_id, name, platform, status, old_deleted_at, composite_route_ids)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (group_id) DO NOTHING`, tables.Group),
		srcGroup.ID,
		srcGroup.Name,
		srcGroup.Platform,
		srcGroup.Status,
		srcGroup.DeletedAt,
		pq.Array(compIDs),
	); err != nil {
		return fmt.Errorf("backup source group metadata: %w", err)
	}

	// 3. Detach account_groups (NEVER modify accounts).
	res, err := tx.ExecContext(ctx, `DELETE FROM account_groups WHERE group_id = $1`, srcGroup.ID)
	if err != nil {
		return fmt.Errorf("detach account_groups: %w", err)
	}
	report.AccountGroupsDetached, _ = res.RowsAffected()

	// 4. Soft-delete composite_model_routes.
	res, err = tx.ExecContext(
		ctx,
		`UPDATE composite_model_routes SET deleted_at = NOW(), updated_at = NOW() WHERE group_id = $1 AND deleted_at IS NULL`,
		srcGroup.ID,
	)
	if err != nil {
		return fmt.Errorf("soft-delete composite_model_routes: %w", err)
	}
	report.CompositeRoutesTouched, _ = res.RowsAffected()

	// 5. Soft-delete source group.
	res, err = tx.ExecContext(
		ctx,
		`UPDATE groups SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`,
		srcGroup.ID,
	)
	if err != nil {
		return fmt.Errorf("soft-delete source group: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		report.SourceGroupSoftDeleted = true
	}

	// 6. Notify scheduler snapshot workers of group change.
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload) VALUES ($1, NULL, $2, NULL)`,
		service.SchedulerOutboxEventGroupChanged,
		srcGroup.ID,
	); err != nil {
		return fmt.Errorf("enqueue scheduler_outbox: %w", err)
	}
	return nil
}

func loadMergeMigratedKeyHashes(ctx context.Context, tx *sql.Tx, tables MergeTableNames) ([]string, error) {
	rows, err := tx.QueryContext(
		ctx,
		fmt.Sprintf(`
			SELECT DISTINCT h FROM (
				SELECT lower(COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex'))) AS h
				FROM %s mk
				JOIN api_keys k ON k.id = mk.api_key_id
				WHERE k.deleted_at IS NULL
				  AND (NULLIF(k.key_hash, '') IS NOT NULL OR NULLIF(k.key, '') IS NOT NULL)
				UNION
				SELECT lower(COALESCE(NULLIF(k.key_hash, ''), encode(sha256(convert_to(k.key, 'UTF8')), 'hex'))) AS h
				FROM %s r
				JOIN api_keys k ON k.id = r.api_key_id
				WHERE r.key_deleted = FALSE
				  AND k.deleted_at IS NULL
				  AND (NULLIF(k.key_hash, '') IS NOT NULL OR NULLIF(k.key, '') IS NOT NULL)
			) hashes
			ORDER BY h`, tables.APIKeys, tables.Routes),
	)
	if err != nil {
		return nil, fmt.Errorf("load migrated api_key hashes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("scan key hash: %w", err)
		}
		hashes = append(hashes, h)
	}
	return hashes, rows.Err()
}
