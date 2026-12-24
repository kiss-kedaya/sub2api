package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

var _ service.SubsiteUserMigrationRepository = (*subsiteRepository)(nil)

const (
	subsiteMigrationExecutePageSize = 500
	subsiteMigrationExecuteMaxPages = 20
)

type migrationUserRow struct {
	ID                   int64
	Email                string
	Username             string
	Role                 string
	Status               string
	SubsiteID            sql.NullInt64
	Balance              decimal.Decimal
	FrozenBalance        decimal.Decimal
	TotalRecharged       decimal.Decimal
	TOTPEnabled          bool
	RestrictPublicGroups bool
	CreatedAt            time.Time
}

type migrationAPIKeyRow struct {
	APIKeyID             int64
	UserID               int64
	APIKeyName           string
	GroupID              int64
	GroupName            string
	Platform             string
	GroupStatus          string
	SubsiteDistributable bool
	SubsiteOnly          bool
	IsExclusive          bool
	GroupSubsiteID       sql.NullInt64
	GroupRateMultiplier  float64
	GroupMinRate         *float64
	GroupDeleted         bool
}

type migrationGroupMeta struct {
	GroupID              int64
	Name                 string
	Platform             string
	Status               string
	SubsiteDistributable bool
	IsExclusive          bool
	GroupSubsiteID       *int64
	RateMultiplier       float64
	SubsiteMinRate       *float64
}

type migrationSubsiteGroupCfg struct {
	GroupID        int64
	Enabled        bool
	RateMultiplier float64
}

type migrationEvaluatedCandidate struct {
	User                     migrationUserRow
	Candidate                service.SubsiteUserMigrationCandidate
	PreBalanceDec            decimal.Decimal
	PreTotalRechargedDec     decimal.Decimal
	PreUserGroupRates        map[int64]float64
	PlannedSubsiteGroupRates map[int64]float64
	IncompatibleKeys         []service.SubsiteMigrationIncompatibleKey
}

type migrationEvaluationBundle struct {
	Subsite              *service.Subsite
	OwnerEmail           string
	Summary              service.SubsiteUserMigrationPreviewSummary
	ExclusionBuckets     map[string]int
	IncompatibleKeys     []service.SubsiteMigrationIncompatibleKeyDetail
	GroupRateComparisons []service.SubsiteMigrationGroupRateComparison
	Evaluated            []migrationEvaluatedCandidate
	RawCandidateCount    int
	LastCandidateID      int64
}

func (r *subsiteRepository) PreviewSubsiteUserMigration(
	ctx context.Context,
	subsiteID int64,
	filter service.SubsiteUserMigrationFilterInput,
) (*service.SubsiteUserMigrationPreviewResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	subsite, ownerEmail, err := loadMigrationTargetSubsite(ctx, r.db, subsiteID, false)
	if err != nil {
		return nil, err
	}
	bundle, err := evaluateSubsiteMigrationCandidates(ctx, r.db, subsite, ownerEmail, filter, false, 0, 0)
	if err != nil {
		return nil, err
	}

	limit := filter.Limit
	if limit <= 0 || limit > service.SubsiteUserMigrationMaxPreviewLimit {
		limit = service.SubsiteUserMigrationMaxPreviewLimit
	}
	truncated := len(bundle.Evaluated) > limit
	returned := len(bundle.Evaluated)
	if truncated {
		returned = limit
	}
	candidates := make([]service.SubsiteUserMigrationCandidate, 0, returned)
	for i := 0; i < returned; i++ {
		candidates = append(candidates, bundle.Evaluated[i].Candidate)
	}
	summary := bundle.Summary
	summary.Truncated = truncated
	summary.ReturnedCount = returned

	return &service.SubsiteUserMigrationPreviewResult{
		SubsiteID:            subsite.ID,
		SubsiteName:          subsite.SiteName,
		SubsiteStatus:        subsite.Status,
		OwnerUserID:          subsite.OwnerUserID,
		OwnerEmail:           ownerEmail,
		SourceType:           filter.SourceType,
		CustomRatePolicy:     filter.CustomRatePolicy,
		Summary:              summary,
		ExclusionBuckets:     bundle.ExclusionBuckets,
		IncompatibleKeys:     bundle.IncompatibleKeys,
		GroupRateComparisons: bundle.GroupRateComparisons,
		Candidates:           candidates,
	}, nil
}

func (r *subsiteRepository) ExecuteSubsiteUserMigrationAtomic(
	ctx context.Context,
	subsiteID, actorUserID int64,
	input service.SubsiteUserMigrationExecuteInput,
) (*service.SubsiteUserMigrationBatchDetail, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}

	fingerprint := strings.TrimSpace(input.RequestFingerprint)
	if fingerprint == "" {
		fingerprint = service.ComputeSubsiteMigrationRequestFingerprint(input.SubsiteUserMigrationFilterInput, input.Note)
	}

	// Fast path idempotency replay before opening a write transaction.
	if existing, found, err := r.findMigrationBatchByIdempotencyKey(ctx, r.db, subsiteID, input.IdempotencyKey, fingerprint); err != nil {
		return nil, err
	} else if found {
		existing.IdempotentReplay = true
		return existing, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin subsite user migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	subsite, ownerEmail, err := loadMigrationTargetSubsite(ctx, tx, subsiteID, true)
	if err != nil {
		return nil, err
	}
	if subsite.Status != service.SubsiteStatusActive {
		return nil, infraerrors.BadRequest("SUBSITE_NOT_ACTIVE", "target subsite must be active to migrate users")
	}

	// Re-check idempotency inside the transaction in case a concurrent caller committed first.
	if existing, found, err := r.findMigrationBatchByIdempotencyKey(ctx, tx, subsiteID, input.IdempotencyKey, fingerprint); err != nil {
		return nil, err
	} else if found {
		existing.IdempotentReplay = true
		return existing, nil
	}

	now := r.now().UTC().Truncate(time.Microsecond)
	optionsPayload := map[string]any{
		"source_type":                 input.SourceType,
		"custom_rate_policy":          input.CustomRatePolicy,
		"include_negative_balance":    input.IncludeNegativeBalance,
		"include_downstream_inviters": input.IncludeDownstreamInviters,
		"skip_incompatible_key_users": input.SkipIncompatibleKeyUsers,
		"limit":                       input.Limit,
		"request_fingerprint":         fingerprint,
	}
	if input.RegisteredAfter != nil {
		optionsPayload["registered_after"] = input.RegisteredAfter.UTC().Format(time.RFC3339)
	}
	if input.RegisteredBefore != nil {
		optionsPayload["registered_before"] = input.RegisteredBefore.UTC().Format(time.RFC3339)
	}
	if len(input.UserIDs) > 0 {
		optionsPayload["user_ids_count"] = len(input.UserIDs)
	}
	optionsJSON, err := json.Marshal(optionsPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal migration options: %w", err)
	}

	var batch service.SubsiteUserMigrationBatch
	batch.SubsiteID = subsite.ID
	batch.OwnerUserID = subsite.OwnerUserID
	batch.ActorUserID = actorUserID
	batch.SourceType = input.SourceType
	batch.Status = service.SubsiteUserMigrationBatchStatusCompleted
	batch.Options = optionsPayload
	batch.IdempotencyKey = input.IdempotencyKey
	batch.Note = input.Note

	err = tx.QueryRowContext(ctx, `
		INSERT INTO subsite_user_migration_batches (
			subsite_id, owner_user_id, actor_user_id, source_type, status,
			options_json, matched_count, migrated_count, skipped_count, rolled_back_count,
			idempotency_key, note, created_at
		) VALUES ($1, $2, $3, $4, $5, $6::jsonb, 0, 0, 0, 0, $7, $8, $9)
		RETURNING id, created_at
	`,
		batch.SubsiteID, batch.OwnerUserID, batch.ActorUserID, batch.SourceType, batch.Status,
		string(optionsJSON), batch.IdempotencyKey, batch.Note, now,
	).Scan(&batch.ID, &batch.CreatedAt)
	if err != nil {
		if isPGUniqueViolation(err) {
			_ = tx.Rollback()
			existing, found, findErr := r.findMigrationBatchByIdempotencyKey(ctx, r.db, subsiteID, input.IdempotencyKey, fingerprint)
			if findErr != nil {
				return nil, findErr
			}
			if found {
				existing.IdempotentReplay = true
				return existing, nil
			}
		}
		return nil, fmt.Errorf("insert migration batch: %w", err)
	}

	executeLimit := input.Limit
	if executeLimit <= 0 || executeLimit > service.SubsiteUserMigrationMaxExecuteLimit {
		executeLimit = service.SubsiteUserMigrationMaxExecuteLimit
	}

	paginateInviterPool := input.SourceType == service.SubsiteUserMigrationSourceInviterDirect && len(input.UserIDs) == 0
	maxPages := 1
	if paginateInviterPool {
		maxPages = subsiteMigrationExecuteMaxPages
	}

	items := make([]service.SubsiteUserMigrationItem, 0, executeLimit)
	migratedUserIDs := make([]int64, 0, executeLimit)
	migratedCount := 0
	skippedCount := 0
	var cursorID int64

	for page := 0; page < maxPages && migratedCount < executeLimit; page++ {
		scanLimit := subsiteMigrationExecutePageSize
		if !paginateInviterPool {
			scanLimit = 0
		}
		bundle, evalErr := evaluateSubsiteMigrationCandidates(
			ctx, tx, subsite, ownerEmail, input.SubsiteUserMigrationFilterInput, true, scanLimit, cursorID,
		)
		if evalErr != nil {
			return nil, evalErr
		}
		if bundle.RawCandidateCount == 0 {
			break
		}
		cursorID = bundle.LastCandidateID

		for _, ev := range bundle.Evaluated {
			// Cap the number of migrated users per batch; once reached, stop
			// immediately so trailing candidates (eligible or not) stay untouched
			// for subsequent batches rather than being falsely recorded as skipped.
			if migratedCount >= executeLimit {
				break
			}
			if !ev.Candidate.Eligible {
				item, insErr := insertMigrationItemTx(ctx, tx, batch.ID, subsite.ID, ev, service.SubsiteUserMigrationItemStatusSkipped, ev.Candidate.ExclusionReason, nil, nil, now)
				if insErr != nil {
					return nil, insErr
				}
				items = append(items, item)
				skippedCount++
				continue
			}

			res, updErr := tx.ExecContext(ctx, `
				UPDATE users
				   SET subsite_id = $1,
				       subsite_bound_at = $2,
				       subsite_pre_migration_balance = GREATEST(balance, 0),
				       updated_at = NOW()
				 WHERE id = $3
				   AND subsite_id IS NULL
				   AND role = 'user'
				   AND deleted_at IS NULL
			`, subsite.ID, now, ev.User.ID)
			if updErr != nil {
				return nil, fmt.Errorf("migrate user %d to subsite %d: %w", ev.User.ID, subsite.ID, updErr)
			}
			affected, affErr := res.RowsAffected()
			if affErr != nil {
				return nil, fmt.Errorf("check migrated user %d rows affected: %w", ev.User.ID, affErr)
			}
			if affected == 0 {
				item, insErr := insertMigrationItemTx(ctx, tx, batch.ID, subsite.ID, ev, service.SubsiteUserMigrationItemStatusSkipped, service.SubsiteMigrationSkipAlreadyInSubsite, nil, nil, now)
				if insErr != nil {
					return nil, insErr
				}
				items = append(items, item)
				skippedCount++
				continue
			}

			appliedRates := make(map[int64]service.SubsiteMigrationAppliedRate)
			if input.CustomRatePolicy == service.SubsiteUserMigrationRatePolicyCarryOver && len(ev.PlannedSubsiteGroupRates) > 0 {
				groupIDs := make([]int64, 0, len(ev.PlannedSubsiteGroupRates))
				for gid := range ev.PlannedSubsiteGroupRates {
					groupIDs = append(groupIDs, gid)
				}
				sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })
				for _, gid := range groupIDs {
					rate := ev.PlannedSubsiteGroupRates[gid]
					if rate <= 0 {
						continue
					}
					var (
						insertedGroupID int64
						insertedAt      time.Time
					)
					insRateErr := tx.QueryRowContext(ctx, `
						INSERT INTO subsite_user_group_rates (subsite_id, user_id, group_id, rate_multiplier, created_at, updated_at)
						VALUES ($1, $2, $3, $4, NOW(), NOW())
						ON CONFLICT (subsite_id, user_id, group_id) DO NOTHING
						RETURNING group_id, updated_at
					`, subsite.ID, ev.User.ID, gid, rate).Scan(&insertedGroupID, &insertedAt)
					if insRateErr != nil {
						if errors.Is(insRateErr, sql.ErrNoRows) {
							continue
						}
						return nil, fmt.Errorf("carry over subsite user group rate uid=%d gid=%d: %w", ev.User.ID, gid, insRateErr)
					}
					ts := insertedAt.UTC()
					appliedRates[insertedGroupID] = service.SubsiteMigrationAppliedRate{
						RateMultiplier: rate,
						UpdatedAt:      &ts,
					}
				}
			}

			migratedAt := now
			item, insErr := insertMigrationItemTx(ctx, tx, batch.ID, subsite.ID, ev, service.SubsiteUserMigrationItemStatusMigrated, "", appliedRates, &migratedAt, now)
			if insErr != nil {
				return nil, insErr
			}
			items = append(items, item)
			migratedUserIDs = append(migratedUserIDs, ev.User.ID)
			migratedCount++
		}

		if !paginateInviterPool || bundle.RawCandidateCount < subsiteMigrationExecutePageSize {
			break
		}
	}

	batch.MatchedCount = migratedCount + skippedCount
	batch.MigratedCount = migratedCount
	batch.SkippedCount = skippedCount

	if _, err := tx.ExecContext(ctx, `
		UPDATE subsite_user_migration_batches
		   SET matched_count = $1,
		       migrated_count = $2,
		       skipped_count = $3
		 WHERE id = $4
	`, batch.MatchedCount, batch.MigratedCount, batch.SkippedCount, batch.ID); err != nil {
		return nil, fmt.Errorf("update migration batch counts: %w", err)
	}

	if migratedCount > 0 {
		if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{subsite.ID}); err != nil {
			return nil, fmt.Errorf("invalidate subsite usage rollups on migration: %w", err)
		}
	}

	if err := insertMigrationAuditLogTx(ctx, tx, subsite.ID, actorUserID, "admin.subsite.user_migration.execute", "migration_batch", strconv.FormatInt(batch.ID, 10), map[string]any{
		"batch_id":           batch.ID,
		"source_type":        batch.SourceType,
		"custom_rate_policy": input.CustomRatePolicy,
		"idempotency_key":    batch.IdempotencyKey,
		"matched_count":      batch.MatchedCount,
		"migrated_count":     batch.MigratedCount,
		"skipped_count":      batch.SkippedCount,
		"note":               batch.Note,
	}, input.ClientIP); err != nil {
		return nil, fmt.Errorf("insert migration execute audit log: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit subsite user migration tx: %w", err)
	}

	return &service.SubsiteUserMigrationBatchDetail{
		Batch:           batch,
		Items:           items,
		MigratedUserIDs: migratedUserIDs,
	}, nil
}

func (r *subsiteRepository) ListSubsiteUserMigrationBatches(
	ctx context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
) ([]service.SubsiteUserMigrationBatch, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil {
		return nil, nil, service.ErrServiceUnavailable
	}
	if _, _, err := loadMigrationTargetSubsite(ctx, r.db, subsiteID, false); err != nil {
		return nil, nil, err
	}

	page := params.Page
	if page < 1 {
		page = 1
	}
	pageSize := params.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}

	var total int64
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM subsite_user_migration_batches WHERE subsite_id = $1
	`, subsiteID).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count migration batches: %w", err)
	}

	offset := (page - 1) * pageSize
	rows, err := r.db.QueryContext(ctx, `
		SELECT b.id, b.subsite_id, b.owner_user_id, b.actor_user_id, COALESCE(u.email, ''),
		       b.source_type, b.status, b.options_json,
		       b.matched_count, b.migrated_count, b.skipped_count, b.rolled_back_count,
		       b.idempotency_key, b.note, b.created_at, b.rolled_back_at, b.rolled_back_by
		  FROM subsite_user_migration_batches b
		  LEFT JOIN users u ON u.id = b.actor_user_id
		 WHERE b.subsite_id = $1
		 ORDER BY b.created_at DESC, b.id DESC
		 LIMIT $2 OFFSET $3
	`, subsiteID, pageSize, offset)
	if err != nil {
		return nil, nil, fmt.Errorf("list migration batches: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.SubsiteUserMigrationBatch, 0, pageSize)
	for rows.Next() {
		b, scanErr := scanMigrationBatch(rows)
		if scanErr != nil {
			return nil, nil, scanErr
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	pages := 0
	if total > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	return out, &pagination.PaginationResult{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	}, nil
}

func (r *subsiteRepository) GetSubsiteUserMigrationBatchDetail(
	ctx context.Context,
	subsiteID, batchID int64,
) (*service.SubsiteUserMigrationBatchDetail, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("begin repeatable read migration batch detail tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	detail, err := r.loadMigrationBatchDetail(ctx, tx, subsiteID, batchID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit repeatable read migration batch detail tx: %w", err)
	}
	return detail, nil
}

func (r *subsiteRepository) RollbackSubsiteUserMigrationAtomic(
	ctx context.Context,
	subsiteID, batchID, actorUserID int64,
	input service.SubsiteUserMigrationRollbackInput,
) (*service.SubsiteUserMigrationRollbackResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin migration rollback tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	subsite, _, err := loadMigrationTargetSubsite(ctx, tx, subsiteID, true)
	if err != nil {
		return nil, err
	}
	if subsite.Status != service.SubsiteStatusActive && subsite.Status != service.SubsiteStatusSuspended {
		return nil, infraerrors.BadRequest("SUBSITE_ROLLBACK_STATUS_INVALID", "rollback is only allowed for active or suspended subsites")
	}

	batchRow := tx.QueryRowContext(ctx, `
		SELECT b.id, b.subsite_id, b.owner_user_id, b.actor_user_id, COALESCE(u.email, ''),
		       b.source_type, b.status, b.options_json,
		       b.matched_count, b.migrated_count, b.skipped_count, b.rolled_back_count,
		       b.idempotency_key, b.note, b.created_at, b.rolled_back_at, b.rolled_back_by
		  FROM subsite_user_migration_batches b
		  LEFT JOIN users u ON u.id = b.actor_user_id
		 WHERE b.id = $1 AND b.subsite_id = $2
		 FOR UPDATE OF b
	`, batchID, subsiteID)
	batch, err := scanMigrationBatch(batchRow)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.NotFound("MIGRATION_BATCH_NOT_FOUND", "migration batch not found")
		}
		return nil, fmt.Errorf("lock migration batch: %w", err)
	}

	allItems, err := loadMigrationBatchItems(ctx, tx, subsiteID, batchID)
	if err != nil {
		return nil, err
	}

	requestedSet := make(map[int64]struct{}, len(input.UserIDs))
	for _, uid := range input.UserIDs {
		requestedSet[uid] = struct{}{}
	}
	targetItems := make([]service.SubsiteUserMigrationItem, 0, len(allItems))
	for _, item := range allItems {
		if item.Status != service.SubsiteUserMigrationItemStatusMigrated {
			continue
		}
		if len(requestedSet) > 0 {
			if _, ok := requestedSet[item.UserID]; !ok {
				continue
			}
		}
		targetItems = append(targetItems, item)
	}
	if len(targetItems) == 0 {
		return nil, infraerrors.BadRequest("NO_ROLLBACK_CANDIDATES", "no migrated users eligible for rollback in this batch")
	}

	sort.Slice(targetItems, func(i, j int) bool { return targetItems[i].UserID < targetItems[j].UserID })
	targetUIDs := make([]int64, 0, len(targetItems))
	for _, item := range targetItems {
		targetUIDs = append(targetUIDs, item.UserID)
	}

	// Lock all target users in deterministic ascending ID order.
	userSubsiteMap := make(map[int64]*int64, len(targetUIDs))
	userBoundAtMap := make(map[int64]*time.Time, len(targetUIDs))
	userEmailMap := make(map[int64]string, len(targetUIDs))
	uRows, err := tx.QueryContext(ctx, `
		SELECT id, COALESCE(email, ''), subsite_id, subsite_bound_at
		  FROM users
		 WHERE id = ANY($1)
		   AND deleted_at IS NULL
		 ORDER BY id ASC
		 FOR UPDATE
	`, pq.Array(targetUIDs))
	if err != nil {
		return nil, fmt.Errorf("lock rollback target users: %w", err)
	}
	for uRows.Next() {
		var (
			uid     int64
			email   string
			sid     sql.NullInt64
			boundAt sql.NullTime
		)
		if scanErr := uRows.Scan(&uid, &email, &sid, &boundAt); scanErr != nil {
			_ = uRows.Close()
			return nil, scanErr
		}
		userEmailMap[uid] = email
		if sid.Valid {
			v := sid.Int64
			userSubsiteMap[uid] = &v
		} else {
			userSubsiteMap[uid] = nil
		}
		if boundAt.Valid {
			t := boundAt.Time.UTC().Truncate(time.Microsecond)
			userBoundAtMap[uid] = &t
		} else {
			userBoundAtMap[uid] = nil
		}
	}
	if err := uRows.Err(); err != nil {
		_ = uRows.Close()
		return nil, err
	}
	_ = uRows.Close()

	blockedUsers := make([]service.SubsiteUserMigrationRollbackBlockedUser, 0)
	eligibleItems := make([]service.SubsiteUserMigrationItem, 0, len(targetItems))

	for _, item := range targetItems {
		reasons, checkErr := checkUserRollbackGuardsTx(ctx, tx, subsiteID, item.UserID, userSubsiteMap[item.UserID], userBoundAtMap[item.UserID], item.MigratedAt)
		if checkErr != nil {
			return nil, checkErr
		}
		if len(reasons) > 0 {
			email := userEmailMap[item.UserID]
			if email == "" {
				email = item.UserEmail
			}
			blockedUsers = append(blockedUsers, service.SubsiteUserMigrationRollbackBlockedUser{
				UserID:    item.UserID,
				UserEmail: email,
				Reasons:   reasons,
			})
			continue
		}
		eligibleItems = append(eligibleItems, item)
	}

	if len(blockedUsers) > 0 && !input.SkipBlocked {
		return nil, &service.SubsiteUserMigrationRollbackBlockedError{
			BlockedUsers: blockedUsers,
		}
	}

	now := r.now().UTC().Truncate(time.Microsecond)
	rolledBackUIDs := make([]int64, 0, len(eligibleItems))

	for _, item := range eligibleItems {
		res, updErr := tx.ExecContext(ctx, `
			UPDATE users
			   SET subsite_id = NULL,
			       subsite_bound_at = NULL,
			       subsite_pre_migration_balance = 0,
			       updated_at = NOW()
			 WHERE id = $1
			   AND subsite_id = $2
			   AND deleted_at IS NULL
		`, item.UserID, subsiteID)
		if updErr != nil {
			return nil, fmt.Errorf("rollback user %d from subsite %d: %w", item.UserID, subsiteID, updErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return nil, affErr
		}
		if affected == 0 {
			continue
		}

		if len(item.AppliedSubsiteGroupRates) > 0 {
			appliedGroupIDs := make([]int64, 0, len(item.AppliedSubsiteGroupRates))
			for gid := range item.AppliedSubsiteGroupRates {
				if gid > 0 {
					appliedGroupIDs = append(appliedGroupIDs, gid)
				}
			}
			sort.Slice(appliedGroupIDs, func(i, j int) bool { return appliedGroupIDs[i] < appliedGroupIDs[j] })
			for _, gid := range appliedGroupIDs {
				applied := item.AppliedSubsiteGroupRates[gid]
				if applied.UpdatedAt != nil {
					if _, delErr := tx.ExecContext(ctx, `
						DELETE FROM subsite_user_group_rates
						 WHERE subsite_id = $1
						   AND user_id = $2
						   AND group_id = $3
						   AND rate_multiplier = $4
						   AND updated_at = $5
					`, subsiteID, item.UserID, gid, applied.RateMultiplier, *applied.UpdatedAt); delErr != nil {
						return nil, fmt.Errorf("delete migration-applied subsite user group rate uid=%d gid=%d: %w", item.UserID, gid, delErr)
					}
				} else {
					if _, delErr := tx.ExecContext(ctx, `
						DELETE FROM subsite_user_group_rates
						 WHERE subsite_id = $1
						   AND user_id = $2
						   AND group_id = $3
						   AND rate_multiplier = $4
					`, subsiteID, item.UserID, gid, applied.RateMultiplier); delErr != nil {
						return nil, fmt.Errorf("delete legacy migration-applied subsite user group rate uid=%d gid=%d: %w", item.UserID, gid, delErr)
					}
				}
			}
		}

		if _, itemErr := tx.ExecContext(ctx, `
			UPDATE subsite_user_migration_items
			   SET status = $1,
			       rolled_back_at = $2
			 WHERE id = $3
		`, service.SubsiteUserMigrationItemStatusRolledBack, now, item.ID); itemErr != nil {
			return nil, fmt.Errorf("mark migration item %d rolled back: %w", item.ID, itemErr)
		}
		rolledBackUIDs = append(rolledBackUIDs, item.UserID)
	}

	if len(rolledBackUIDs) > 0 {
		var remainingMigrated, totalRolledBack int
		if err := tx.QueryRowContext(ctx, `
			SELECT
				COUNT(*) FILTER (WHERE status = 'migrated'),
				COUNT(*) FILTER (WHERE status = 'rolled_back')
			  FROM subsite_user_migration_items
			 WHERE batch_id = $1
		`, batchID).Scan(&remainingMigrated, &totalRolledBack); err != nil {
			return nil, fmt.Errorf("recount migration batch items: %w", err)
		}

		newStatus := service.SubsiteUserMigrationBatchStatusPartiallyRolledBack
		if remainingMigrated == 0 && totalRolledBack > 0 {
			newStatus = service.SubsiteUserMigrationBatchStatusRolledBack
		}
		batch.Status = newStatus
		batch.RolledBackCount = totalRolledBack
		batch.RolledBackAt = &now
		rbBy := actorUserID
		batch.RolledBackBy = &rbBy

		if _, err := tx.ExecContext(ctx, `
			UPDATE subsite_user_migration_batches
			   SET status = $1,
			       rolled_back_count = $2,
			       rolled_back_at = $3,
			       rolled_back_by = $4
			 WHERE id = $5
		`, batch.Status, batch.RolledBackCount, now, actorUserID, batchID); err != nil {
			return nil, fmt.Errorf("update migration batch rollback state: %w", err)
		}

		if err := invalidateSubsiteUsageRollupsForSubsitesTx(ctx, tx, []int64{subsiteID}); err != nil {
			return nil, fmt.Errorf("invalidate subsite usage rollups on rollback: %w", err)
		}

		if err := insertMigrationAuditLogTx(ctx, tx, subsiteID, actorUserID, "admin.subsite.user_migration.rollback", "migration_batch", strconv.FormatInt(batchID, 10), map[string]any{
			"batch_id":             batchID,
			"rolled_back_count":    len(rolledBackUIDs),
			"blocked_count":        len(blockedUsers),
			"skip_blocked":         input.SkipBlocked,
			"batch_status":         batch.Status,
			"reason":               input.Reason,
			"partial_user_request": len(input.UserIDs) > 0,
		}, input.ClientIP); err != nil {
			return nil, fmt.Errorf("insert migration rollback audit log: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit migration rollback tx: %w", err)
	}

	return &service.SubsiteUserMigrationRollbackResult{
		Batch:             batch,
		RolledBackUserIDs: rolledBackUIDs,
		BlockedUsers:      blockedUsers,
	}, nil
}

// --- Shared evaluation engine & query helpers ---

func insertMigrationAuditLogTx(
	ctx context.Context,
	tx *sql.Tx,
	subsiteID, actorUserID int64,
	action, targetType, targetID string,
	detail map[string]any,
	clientIP string,
) error {
	if tx == nil || subsiteID <= 0 || actorUserID <= 0 {
		return nil
	}
	detailBytes := []byte("{}")
	if len(detail) > 0 {
		if b, err := json.Marshal(detail); err == nil {
			detailBytes = b
		}
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO subsite_audit_logs (subsite_id, actor_user_id, action, target_type, target_id, detail_json, ip)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
	`, subsiteID, actorUserID, action, targetType, targetID, string(detailBytes), strings.TrimSpace(clientIP))
	return err
}

func loadMigrationTargetSubsite(ctx context.Context, q subsiteSQLQuerier, subsiteID int64, lockShare bool) (*service.Subsite, string, error) {
	query := `
		SELECT s.id, s.owner_user_id, s.status, COALESCE(s.site_name, ''),
		       s.max_markup_ratio::double precision, COALESCE(u.email, '')
		  FROM subsites s
		  LEFT JOIN users u ON u.id = s.owner_user_id
		 WHERE s.id = $1`
	if lockShare {
		query += ` FOR SHARE OF s`
	}
	var (
		sub        service.Subsite
		ownerEmail string
	)
	if err := q.QueryRowContext(ctx, query, subsiteID).Scan(
		&sub.ID, &sub.OwnerUserID, &sub.Status, &sub.SiteName, &sub.MaxMarkupRatio, &ownerEmail,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", service.ErrSubsiteNotFound
		}
		return nil, "", fmt.Errorf("load target subsite %d: %w", subsiteID, err)
	}
	return &sub, ownerEmail, nil
}

func evaluateSubsiteMigrationCandidates(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsite *service.Subsite,
	ownerEmail string,
	filter service.SubsiteUserMigrationFilterInput,
	lockUsers bool,
	scanLimit int,
	afterUserID int64,
) (*migrationEvaluationBundle, error) {
	bundle := &migrationEvaluationBundle{
		Subsite:              subsite,
		OwnerEmail:           ownerEmail,
		ExclusionBuckets:     make(map[string]int),
		IncompatibleKeys:     make([]service.SubsiteMigrationIncompatibleKeyDetail, 0),
		GroupRateComparisons: make([]service.SubsiteMigrationGroupRateComparison, 0),
		Evaluated:            make([]migrationEvaluatedCandidate, 0),
	}

	candidateIDs, err := queryMigrationCandidateIDs(ctx, q, subsite.OwnerUserID, filter, scanLimit, afterUserID)
	if err != nil {
		return nil, err
	}
	bundle.RawCandidateCount = len(candidateIDs)
	if len(candidateIDs) == 0 {
		return bundle, nil
	}
	bundle.LastCandidateID = candidateIDs[len(candidateIDs)-1]

	users, err := loadMigrationCandidateUsers(ctx, q, candidateIDs, lockUsers)
	if err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return bundle, nil
	}
	lockedIDs := make([]int64, 0, len(users))
	for _, u := range users {
		lockedIDs = append(lockedIDs, u.ID)
	}

	ownsSubsiteSet, err := queryUserIDSet(ctx, q, `
		SELECT DISTINCT owner_user_id
		  FROM subsites
		 WHERE owner_user_id = ANY($1)
		   AND status IN ('pending', 'active', 'suspended')
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check owns_subsite: %w", err)
	}

	inMainTeamSet, err := queryUserIDSet(ctx, q, `
		SELECT owner_user_id AS uid
		  FROM teams
		 WHERE owner_user_id = ANY($1)
		   AND subsite_id IS NULL
		   AND deleted_at IS NULL
		UNION
		SELECT tm.user_id AS uid
		  FROM team_members tm
		  JOIN teams t ON t.id = tm.team_id
		 WHERE tm.user_id = ANY($1)
		   AND tm.status = 'active'
		   AND tm.deleted_at IS NULL
		   AND t.subsite_id IS NULL
		   AND t.deleted_at IS NULL
		UNION
		SELECT u.id AS uid
		  FROM users u
		  JOIN team_invitations ti
		    ON (ti.invitee_user_id = u.id OR (ti.invitee_email <> '' AND LOWER(ti.invitee_email) = LOWER(u.email)))
		  JOIN teams t ON t.id = ti.team_id
		 WHERE u.id = ANY($1)
		   AND ti.status = 'pending'
		   AND ti.expires_at > NOW()
		   AND t.subsite_id IS NULL
		   AND t.deleted_at IS NULL
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check in_main_team: %w", err)
	}

	activeSubSet, err := queryUserIDSet(ctx, q, `
		SELECT DISTINCT user_id
		  FROM user_subscriptions
		 WHERE user_id = ANY($1)
		   AND status = 'active'
		   AND expires_at > NOW()
		   AND deleted_at IS NULL
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check has_active_subscription: %w", err)
	}

	inflightOrderSet, err := queryUserIDSet(ctx, q, `
		SELECT DISTINCT user_id
		  FROM payment_orders
		 WHERE user_id = ANY($1)
		   AND status IN ('PENDING', 'PAID', 'RECHARGING')
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check has_inflight_order: %w", err)
	}

	pendingRefundInvoiceSet, err := queryUserIDSet(ctx, q, `
		SELECT user_id AS uid
		  FROM payment_orders
		 WHERE user_id = ANY($1)
		   AND status IN ('REFUND_REQUESTED', 'REFUNDING', 'REFUND_PENDING')
		UNION
		SELECT user_id AS uid
		  FROM invoice_requests
		 WHERE user_id = ANY($1)
		   AND status IN ('PENDING_REVIEW', 'SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING')
		UNION
		SELECT o.user_id AS uid
		  FROM deposit_transactions d
		  JOIN payment_orders o ON o.id = d.order_id
		 WHERE o.user_id = ANY($1)
		   AND d.provisional = TRUE
		   AND d.status = 'credited'
		   AND d.revoked_at IS NULL
		UNION
		SELECT da.user_id AS uid
		  FROM deposit_transactions d
		  JOIN deposit_addresses da
		    ON ((da.chain IN ('evm', d.chain) AND d.chain <> 'solana' AND lower(da.address) = lower(d.to_address))
		        OR (da.chain = 'solana' AND d.chain = 'solana' AND da.address = d.to_address))
		 WHERE da.user_id = ANY($1)
		   AND d.provisional = TRUE
		   AND d.status = 'credited'
		   AND d.revoked_at IS NULL
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check has_pending_refund_or_invoice: %w", err)
	}

	downstreamInviterSet, err := queryUserIDSet(ctx, q, `
		SELECT DISTINCT ua.inviter_id
		  FROM user_affiliates ua
		  JOIN users u2 ON u2.id = ua.user_id
		 WHERE ua.inviter_id = ANY($1)
		   AND u2.deleted_at IS NULL
		   AND u2.subsite_id IS NULL
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check has_downstream_invitees: %w", err)
	}

	passkeyUserSet, err := queryUserIDSet(ctx, q, `
		SELECT DISTINCT user_id
		  FROM passkey_credentials
		 WHERE user_id = ANY($1)
	`, pq.Array(lockedIDs))
	if err != nil {
		return nil, fmt.Errorf("check passkey_credentials: %w", err)
	}

	userMainRatesMap, rateGroupIDs, err := queryUserMainGroupRates(ctx, q, lockedIDs)
	if err != nil {
		return nil, fmt.Errorf("load user_group_rate_multipliers: %w", err)
	}

	uninvoicedAmountsMap, err := queryUninvoicedMainOrders(ctx, q, lockedIDs)
	if err != nil {
		return nil, fmt.Errorf("load uninvoiced main orders: %w", err)
	}

	ownerAllowedGroups, err := queryUserIDSet(ctx, q, `
		SELECT group_id FROM user_allowed_groups WHERE user_id = $1
	`, subsite.OwnerUserID)
	if err != nil {
		return nil, fmt.Errorf("load owner allowed groups: %w", err)
	}

	candidateAllowedGroups, err := queryUserAllowedGroupsMap(ctx, q, lockedIDs)
	if err != nil {
		return nil, fmt.Errorf("load candidate allowed groups: %w", err)
	}

	ownerPersonalRates, err := querySingleUserGroupRates(ctx, q, subsite.OwnerUserID)
	if err != nil {
		return nil, fmt.Errorf("load owner personal group rates: %w", err)
	}

	subsiteGroupConfigs, err := querySubsiteGroupConfigsMap(ctx, q, subsite.ID)
	if err != nil {
		return nil, fmt.Errorf("load subsite group configs: %w", err)
	}

	apiKeyRowsByUser, groupMetaMap, err := queryCandidateActiveAPIKeys(ctx, q, lockedIDs)
	if err != nil {
		return nil, fmt.Errorf("load candidate active api keys: %w", err)
	}

	missingGroupIDs := make([]int64, 0)
	for _, gid := range rateGroupIDs {
		if _, ok := groupMetaMap[gid]; !ok {
			missingGroupIDs = append(missingGroupIDs, gid)
		}
	}
	if len(missingGroupIDs) > 0 {
		if err := loadMissingGroupMetas(ctx, q, missingGroupIDs, groupMetaMap); err != nil {
			return nil, fmt.Errorf("load extra group metadata: %w", err)
		}
	}

	type rateCompAcc struct {
		comp  service.SubsiteMigrationGroupRateComparison
		users map[int64]struct{}
	}
	rateCompMap := make(map[int64]*rateCompAcc)

	uninvoicedTotalDec := decimal.Zero
	preMigBalTotalDec := decimal.Zero
	seenIncompatKeyIDs := make(map[int64]struct{})

	for _, u := range users {
		incompatKeys := make([]service.SubsiteMigrationIncompatibleKey, 0)
		userKeys := apiKeyRowsByUser[u.ID]
		userAllowed := candidateAllowedGroups[u.ID]
		for _, ak := range userKeys {
			reason := classifyMigrationAPIKeyIncompatibility(ak, subsite.ID, ownerAllowedGroups, subsiteGroupConfigs, userAllowed, u.RestrictPublicGroups)
			if reason != "" {
				ik := service.SubsiteMigrationIncompatibleKey{
					APIKeyID:   ak.APIKeyID,
					APIKeyName: ak.APIKeyName,
					GroupID:    ak.GroupID,
					GroupName:  ak.GroupName,
					Platform:   ak.Platform,
					Reason:     reason,
				}
				incompatKeys = append(incompatKeys, ik)
			}

			if ak.GroupID > 0 && !ak.GroupDeleted {
				acc := rateCompMap[ak.GroupID]
				if acc == nil {
					cfg, hasCfg := subsiteGroupConfigs[ak.GroupID]
					enabled := hasCfg && cfg.Enabled
					subsiteRate := ak.GroupRateMultiplier
					if hasCfg && cfg.RateMultiplier > 0 {
						subsiteRate = cfg.RateMultiplier
					}
					floorRate := computeMigrationFloorRate(ak.GroupRateMultiplier, ak.GroupMinRate, ownerPersonalRates, ak.GroupID)
					acc = &rateCompAcc{
						comp: service.SubsiteMigrationGroupRateComparison{
							GroupID:          ak.GroupID,
							GroupName:        ak.GroupName,
							Platform:         ak.Platform,
							MainRate:         ak.GroupRateMultiplier,
							SubsiteRate:      subsiteRate,
							FloorRate:        floorRate,
							EnabledOnSubsite: enabled,
						},
						users: make(map[int64]struct{}),
					}
					rateCompMap[ak.GroupID] = acc
				}
				acc.comp.AffectedKeyCount++
				acc.users[u.ID] = struct{}{}
			}
		}

		// Determine hard exclusion first (priority order matching spec).
		exclusionReason := ""
		isHard := false
		switch {
		case !strings.EqualFold(strings.TrimSpace(u.Role), "user"):
			exclusionReason = service.SubsiteMigrationSkipNonStandardRole
			isHard = true
		case ownsSubsiteSet[u.ID]:
			exclusionReason = service.SubsiteMigrationSkipOwnsSubsite
			isHard = true
		case u.SubsiteID.Valid:
			exclusionReason = service.SubsiteMigrationSkipAlreadyInSubsite
			isHard = true
		case inMainTeamSet[u.ID]:
			exclusionReason = service.SubsiteMigrationSkipInMainTeam
			isHard = true
		case activeSubSet[u.ID]:
			exclusionReason = service.SubsiteMigrationSkipHasActiveSubscription
			isHard = true
		case u.FrozenBalance.IsPositive():
			exclusionReason = service.SubsiteMigrationSkipHasFrozenBalance
			isHard = true
		case inflightOrderSet[u.ID]:
			exclusionReason = service.SubsiteMigrationSkipHasInflightOrder
			isHard = true
		case pendingRefundInvoiceSet[u.ID]:
			exclusionReason = service.SubsiteMigrationSkipHasPendingRefundOrInvoice
			isHard = true
		case u.Balance.IsNegative() && !filter.IncludeNegativeBalance:
			exclusionReason = service.SubsiteMigrationSkipNegativeBalance
		case downstreamInviterSet[u.ID] && !filter.IncludeDownstreamInviters:
			exclusionReason = service.SubsiteMigrationSkipHasDownstreamInvitees
		case filter.SkipIncompatibleKeyUsers && len(incompatKeys) > 0:
			exclusionReason = service.SubsiteMigrationSkipHasIncompatibleAPIKeys
		}

		eligible := exclusionReason == ""

		preRates := userMainRatesMap[u.ID]
		hasCustomRates := len(preRates) > 0
		plannedRates := make(map[int64]float64)
		if filter.CustomRatePolicy == service.SubsiteUserMigrationRatePolicyCarryOver && hasCustomRates {
			for gid, mainUserRate := range preRates {
				cfg, hasCfg := subsiteGroupConfigs[gid]
				if !hasCfg || !cfg.Enabled {
					continue
				}
				meta, ok := groupMetaMap[gid]
				if !ok || !strings.EqualFold(meta.Status, "active") {
					continue
				}
				if meta.GroupSubsiteID == nil {
					if !meta.SubsiteDistributable {
						continue
					}
					if meta.IsExclusive && !ownerAllowedGroups[gid] {
						continue
					}
				} else if *meta.GroupSubsiteID != subsite.ID {
					continue
				}
				floorRate := computeMigrationFloorRate(meta.RateMultiplier, meta.SubsiteMinRate, ownerPersonalRates, gid)
				plannedRates[gid] = service.ComputeSubsiteMigrationCarriedRate(mainUserRate, floorRate)
			}
		}

		passkeyOnlyNoTOTP := passkeyUserSet[u.ID] && !u.TOTPEnabled
		uninvoicedDec := uninvoicedAmountsMap[u.ID]
		uninvoicedFloat, _ := uninvoicedDec.Truncate(2).Float64()

		warnings := make([]string, 0, 4)
		if len(incompatKeys) > 0 {
			warnings = append(warnings, "incompatible_api_keys")
		}
		if passkeyOnlyNoTOTP {
			warnings = append(warnings, "passkey_only_no_totp")
		}
		if hasCustomRates {
			warnings = append(warnings, "has_custom_main_rates")
		}
		if uninvoicedDec.IsPositive() {
			warnings = append(warnings, "uninvoiced_main_orders")
		}

		balFloat, _ := u.Balance.Truncate(8).Float64()
		totRechargedFloat, _ := u.TotalRecharged.Truncate(8).Float64()

		cand := service.SubsiteUserMigrationCandidate{
			UserID:                     u.ID,
			Email:                      u.Email,
			Username:                   u.Username,
			Status:                     u.Status,
			Balance:                    balFloat,
			TotalRecharged:             totRechargedFloat,
			CreatedAt:                  u.CreatedAt,
			Eligible:                   eligible,
			ExclusionReason:            exclusionReason,
			IsHardExclusion:            isHard,
			Warnings:                   warnings,
			PasskeyOnlyNoTOTP:          passkeyOnlyNoTOTP,
			HasCustomMainRates:         hasCustomRates,
			UninvoicedMainOrdersAmount: uninvoicedFloat,
			IncompatibleKeys:           incompatKeys,
			PreUserGroupRates:          preRates,
			PlannedSubsiteGroupRates:   plannedRates,
		}

		bundle.Summary.TotalMatched++
		if eligible {
			bundle.Summary.EligibleCount++
			if u.Balance.IsPositive() {
				preMigBalTotalDec = preMigBalTotalDec.Add(u.Balance)
			}
			if len(warnings) > 0 {
				bundle.Summary.WarningUserCount++
			}
			if len(incompatKeys) > 0 {
				bundle.Summary.IncompatibleKeyUserCount++
				for _, ik := range incompatKeys {
					seenIncompatKeyIDs[ik.APIKeyID] = struct{}{}
					bundle.IncompatibleKeys = append(bundle.IncompatibleKeys, service.SubsiteMigrationIncompatibleKeyDetail{
						UserID:                          u.ID,
						UserEmail:                       u.Email,
						SubsiteMigrationIncompatibleKey: ik,
					})
				}
			}
			if passkeyOnlyNoTOTP {
				bundle.Summary.PasskeyOnlyCount++
			}
			if hasCustomRates {
				bundle.Summary.CustomMainRateUserCount++
			}
			if uninvoicedDec.IsPositive() {
				uninvoicedTotalDec = uninvoicedTotalDec.Add(uninvoicedDec)
			}
		} else {
			bundle.Summary.ExcludedCount++
			if isHard {
				bundle.Summary.HardExcludedCount++
			} else {
				bundle.Summary.SoftSkippedCount++
			}
			bundle.ExclusionBuckets[exclusionReason]++
		}

		bundle.Evaluated = append(bundle.Evaluated, migrationEvaluatedCandidate{
			User:                     u,
			Candidate:                cand,
			PreBalanceDec:            u.Balance,
			PreTotalRechargedDec:     u.TotalRecharged,
			PreUserGroupRates:        preRates,
			PlannedSubsiteGroupRates: plannedRates,
			IncompatibleKeys:         incompatKeys,
		})
	}

	bundle.Summary.IncompatibleKeyCount = len(seenIncompatKeyIDs)
	bundle.Summary.UninvoicedMainOrdersTotal, _ = uninvoicedTotalDec.Truncate(2).Float64()
	bundle.Summary.TotalPreMigrationBalance, _ = preMigBalTotalDec.Truncate(8).Float64()

	for _, acc := range rateCompMap {
		acc.comp.AffectedUserCount = len(acc.users)
		bundle.GroupRateComparisons = append(bundle.GroupRateComparisons, acc.comp)
	}
	sort.Slice(bundle.GroupRateComparisons, func(i, j int) bool {
		if bundle.GroupRateComparisons[i].AffectedKeyCount != bundle.GroupRateComparisons[j].AffectedKeyCount {
			return bundle.GroupRateComparisons[i].AffectedKeyCount > bundle.GroupRateComparisons[j].AffectedKeyCount
		}
		return bundle.GroupRateComparisons[i].GroupID < bundle.GroupRateComparisons[j].GroupID
	})

	return bundle, nil
}

// classifyMigrationAPIKeyIncompatibility aligns with subsite_pricing.go's
// IsGroupAllowedForSubsiteUser semantics (including direct platform-admin grants on
// non-distributable non-subsite_only groups when no subsite_group_configs override exists).
func classifyMigrationAPIKeyIncompatibility(
	ak migrationAPIKeyRow,
	targetSubsiteID int64,
	ownerAllowedGroups map[int64]bool,
	subsiteGroupConfigs map[int64]migrationSubsiteGroupCfg,
	userAllowedGroups map[int64]bool,
	userRestrictPublicGroups bool,
) string {
	if ak.GroupDeleted || !strings.EqualFold(strings.TrimSpace(ak.GroupStatus), "active") {
		return service.SubsiteMigrationKeyReasonGroupInactive
	}
	// Self-operated group belonging directly to the target subsite is always compatible.
	if ak.GroupSubsiteID.Valid {
		if ak.GroupSubsiteID.Int64 == targetSubsiteID {
			return ""
		}
		return service.SubsiteMigrationKeyReasonGroupNotDistributable
	}
	cfg, hasCfg := subsiteGroupConfigs[ak.GroupID]
	if ak.SubsiteDistributable && ak.IsExclusive && !ownerAllowedGroups[ak.GroupID] {
		return service.SubsiteMigrationKeyReasonGroupNotDistributable
	}
	// Explicitly disabled subsite group config ALWAYS denies access, even if in user_allowed_groups.
	if hasCfg && !cfg.Enabled {
		return service.SubsiteMigrationKeyReasonGroupNotEnabledOnSubsite
	}
	if !ak.SubsiteDistributable {
		if ak.SubsiteOnly {
			return service.SubsiteMigrationKeyReasonGroupNotDistributable
		}
		// Preserve direct platform-admin grants matching subsite_pricing.go:2423.
		if !hasCfg && userAllowedGroups[ak.GroupID] && (ak.IsExclusive || !userRestrictPublicGroups) {
			return ""
		}
		return service.SubsiteMigrationKeyReasonGroupNotDistributable
	}
	if !hasCfg || !cfg.Enabled {
		return service.SubsiteMigrationKeyReasonGroupNotEnabledOnSubsite
	}
	return ""
}

func computeMigrationFloorRate(groupDefault float64, subsiteMinRate *float64, ownerPersonalRates map[int64]float64, groupID int64) float64 {
	var ownerPtr *float64
	if r, ok := ownerPersonalRates[groupID]; ok && r > 0 {
		v := r
		ownerPtr = &v
	}
	return service.ComputeSubsiteFloorRateWithOwnerDiscount(groupDefault, subsiteMinRate, ownerPtr)
}

func queryMigrationCandidateIDs(
	ctx context.Context,
	q subsiteSQLQuerier,
	ownerUserID int64,
	filter service.SubsiteUserMigrationFilterInput,
	scanLimit int,
	afterUserID int64,
) ([]int64, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if filter.SourceType == service.SubsiteUserMigrationSourceExplicitUserIDs {
		if len(filter.UserIDs) == 0 {
			return nil, nil
		}
		query := `
			SELECT u.id
			  FROM users u
			 WHERE u.id = ANY($1)
			   AND u.deleted_at IS NULL
			   AND ($2::timestamptz IS NULL OR u.created_at >= $2)
			   AND ($3::timestamptz IS NULL OR u.created_at <= $3)`
		args := []any{pq.Array(filter.UserIDs), filter.RegisteredAfter, filter.RegisteredBefore}
		nextIdx := 4
		if afterUserID > 0 {
			query += fmt.Sprintf(` AND u.id > $%d`, nextIdx)
			args = append(args, afterUserID)
			nextIdx++
		}
		query += ` ORDER BY u.id ASC`
		if scanLimit > 0 {
			query += fmt.Sprintf(` LIMIT $%d`, nextIdx)
			args = append(args, scanLimit)
		}
		rows, err = q.QueryContext(ctx, query, args...)
	} else {
		query := `
			SELECT u.id
			  FROM user_affiliates ua
			  JOIN users u ON u.id = ua.user_id
			 WHERE ua.inviter_id = $1
			   AND u.subsite_id IS NULL
			   AND u.deleted_at IS NULL
			   AND ($2::timestamptz IS NULL OR u.created_at >= $2)
			   AND ($3::timestamptz IS NULL OR u.created_at <= $3)`
		args := []any{ownerUserID, filter.RegisteredAfter, filter.RegisteredBefore}
		nextIdx := 4
		if len(filter.UserIDs) > 0 {
			query += fmt.Sprintf(` AND u.id = ANY($%d)`, nextIdx)
			args = append(args, pq.Array(filter.UserIDs))
			nextIdx++
		}
		if afterUserID > 0 {
			query += fmt.Sprintf(` AND u.id > $%d`, nextIdx)
			args = append(args, afterUserID)
			nextIdx++
		}
		query += ` ORDER BY u.id ASC`
		if scanLimit > 0 {
			query += fmt.Sprintf(` LIMIT $%d`, nextIdx)
			args = append(args, scanLimit)
		}
		rows, err = q.QueryContext(ctx, query, args...)
	}
	if err != nil {
		return nil, fmt.Errorf("query migration candidate IDs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		if id > 0 {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func loadMigrationCandidateUsers(ctx context.Context, q subsiteSQLQuerier, ids []int64, lockUsers bool) ([]migrationUserRow, error) {
	query := `
		SELECT u.id, COALESCE(u.email, ''), COALESCE(u.username, ''), COALESCE(u.role, 'user'),
		       COALESCE(u.status, 'active'), u.subsite_id,
		       u.balance::text, COALESCE(u.frozen_balance, 0)::text,
		       COALESCE(u.total_recharged, 0)::text, COALESCE(u.totp_enabled, FALSE),
		       COALESCE(u.restrict_public_groups, FALSE), u.created_at
		  FROM users u
		 WHERE u.id = ANY($1)
		   AND u.deleted_at IS NULL
		 ORDER BY u.id ASC`
	if lockUsers {
		query += ` FOR UPDATE`
	}
	rows, err := q.QueryContext(ctx, query, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("load migration candidate users: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]migrationUserRow, 0, len(ids))
	for rows.Next() {
		var (
			u                           migrationUserRow
			balStr, frozenStr, rechgStr string
		)
		if scanErr := rows.Scan(
			&u.ID, &u.Email, &u.Username, &u.Role, &u.Status, &u.SubsiteID,
			&balStr, &frozenStr, &rechgStr, &u.TOTPEnabled, &u.RestrictPublicGroups, &u.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		u.Balance = subsiteParseDecimal(balStr)
		u.FrozenBalance = subsiteParseDecimal(frozenStr)
		u.TotalRecharged = subsiteParseDecimal(rechgStr)
		out = append(out, u)
	}
	return out, rows.Err()
}

func queryUserAllowedGroupsMap(ctx context.Context, q subsiteSQLQuerier, userIDs []int64) (map[int64]map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT user_id, group_id
		  FROM user_allowed_groups
		 WHERE user_id = ANY($1)
	`, pq.Array(userIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]map[int64]bool)
	for rows.Next() {
		var uid, gid int64
		if scanErr := rows.Scan(&uid, &gid); scanErr != nil {
			return nil, scanErr
		}
		if out[uid] == nil {
			out[uid] = make(map[int64]bool)
		}
		out[uid][gid] = true
	}
	return out, rows.Err()
}

func queryUserIDSet(ctx context.Context, q subsiteSQLQuerier, query string, args ...any) (map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		if id > 0 {
			out[id] = true
		}
	}
	return out, rows.Err()
}

func queryUserMainGroupRates(ctx context.Context, q subsiteSQLQuerier, userIDs []int64) (map[int64]map[int64]float64, []int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT user_id, group_id, rate_multiplier::double precision
		  FROM user_group_rate_multipliers
		 WHERE user_id = ANY($1)
		   AND rate_multiplier IS NOT NULL
		 ORDER BY user_id ASC, group_id ASC
	`, pq.Array(userIDs))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	byUser := make(map[int64]map[int64]float64)
	seenGroups := make(map[int64]struct{})
	groupIDs := make([]int64, 0)
	for rows.Next() {
		var (
			uid, gid int64
			rate     float64
		)
		if scanErr := rows.Scan(&uid, &gid, &rate); scanErr != nil {
			return nil, nil, scanErr
		}
		if byUser[uid] == nil {
			byUser[uid] = make(map[int64]float64)
		}
		byUser[uid][gid] = rate
		if _, ok := seenGroups[gid]; !ok {
			seenGroups[gid] = struct{}{}
			groupIDs = append(groupIDs, gid)
		}
	}
	return byUser, groupIDs, rows.Err()
}

func querySingleUserGroupRates(ctx context.Context, q subsiteSQLQuerier, userID int64) (map[int64]float64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT group_id, rate_multiplier::double precision
		  FROM user_group_rate_multipliers
		 WHERE user_id = $1
		   AND rate_multiplier IS NOT NULL
	`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]float64)
	for rows.Next() {
		var (
			gid  int64
			rate float64
		)
		if scanErr := rows.Scan(&gid, &rate); scanErr != nil {
			return nil, scanErr
		}
		out[gid] = rate
	}
	return out, rows.Err()
}

func queryUninvoicedMainOrders(ctx context.Context, q subsiteSQLQuerier, userIDs []int64) (map[int64]decimal.Decimal, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT po.user_id, COALESCE(SUM(GREATEST(po.pay_amount - COALESCE(po.refund_amount, 0), 0)), 0)::text
		  FROM payment_orders po
		  LEFT JOIN invoice_request_orders iro
		    ON iro.payment_order_id = po.id AND iro.active = TRUE
		 WHERE po.user_id = ANY($1)
		   AND po.subsite_id IS NULL
		   AND po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED')
		   AND GREATEST(po.pay_amount - COALESCE(po.refund_amount, 0), 0) > 0
		   AND iro.id IS NULL
		 GROUP BY po.user_id
	`, pq.Array(userIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]decimal.Decimal)
	for rows.Next() {
		var (
			uid    int64
			amtStr string
		)
		if scanErr := rows.Scan(&uid, &amtStr); scanErr != nil {
			return nil, scanErr
		}
		d := subsiteParseDecimal(amtStr)
		if d.IsPositive() {
			out[uid] = d
		}
	}
	return out, rows.Err()
}

func querySubsiteGroupConfigsMap(ctx context.Context, q subsiteSQLQuerier, subsiteID int64) (map[int64]migrationSubsiteGroupCfg, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT group_id, enabled, rate_multiplier::double precision
		  FROM subsite_group_configs
		 WHERE subsite_id = $1
	`, subsiteID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]migrationSubsiteGroupCfg)
	for rows.Next() {
		var cfg migrationSubsiteGroupCfg
		if scanErr := rows.Scan(&cfg.GroupID, &cfg.Enabled, &cfg.RateMultiplier); scanErr != nil {
			return nil, scanErr
		}
		out[cfg.GroupID] = cfg
	}
	return out, rows.Err()
}

// queryCandidateActiveAPIKeys inspects both primary api_keys.group_id and all
// secondary smart-routing groups in api_key_group_routes for each active personal key.
func queryCandidateActiveAPIKeys(
	ctx context.Context,
	q subsiteSQLQuerier,
	userIDs []int64,
) (map[int64][]migrationAPIKeyRow, map[int64]migrationGroupMeta, error) {
	rows, err := q.QueryContext(ctx, `
		WITH key_groups AS (
			SELECT ak.id AS api_key_id, ak.user_id, COALESCE(ak.name, '') AS api_key_name, ak.group_id
			  FROM api_keys ak
			 WHERE ak.user_id = ANY($1)
			   AND ak.deleted_at IS NULL
			   AND ak.status = 'active'
			   AND ak.team_id IS NULL
			   AND ak.group_id IS NOT NULL
			UNION
			SELECT ak.id AS api_key_id, ak.user_id, COALESCE(ak.name, '') AS api_key_name, r.group_id
			  FROM api_keys ak
			  JOIN api_key_group_routes r ON r.api_key_id = ak.id
			 WHERE ak.user_id = ANY($1)
			   AND ak.deleted_at IS NULL
			   AND ak.status = 'active'
			   AND ak.team_id IS NULL
		)
		SELECT kg.api_key_id, kg.user_id, kg.api_key_name, kg.group_id,
		       COALESCE(g.name, ''), COALESCE(g.platform, ''), COALESCE(g.status, ''),
		       COALESCE(g.subsite_distributable, FALSE), COALESCE(g.subsite_only, FALSE), COALESCE(g.is_exclusive, FALSE),
		       g.subsite_id, COALESCE(g.rate_multiplier, 1)::double precision,
		       g.subsite_min_rate_multiplier::double precision,
		       (g.id IS NULL OR g.deleted_at IS NOT NULL) AS group_deleted
		  FROM key_groups kg
		  LEFT JOIN groups g ON g.id = kg.group_id
		 ORDER BY kg.user_id ASC, kg.api_key_id ASC, kg.group_id ASC
	`, pq.Array(userIDs))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	byUser := make(map[int64][]migrationAPIKeyRow)
	groupMetas := make(map[int64]migrationGroupMeta)
	for rows.Next() {
		var (
			row     migrationAPIKeyRow
			minRate sql.NullFloat64
		)
		if scanErr := rows.Scan(
			&row.APIKeyID, &row.UserID, &row.APIKeyName, &row.GroupID,
			&row.GroupName, &row.Platform, &row.GroupStatus,
			&row.SubsiteDistributable, &row.SubsiteOnly, &row.IsExclusive,
			&row.GroupSubsiteID, &row.GroupRateMultiplier,
			&minRate, &row.GroupDeleted,
		); scanErr != nil {
			return nil, nil, scanErr
		}
		if minRate.Valid && minRate.Float64 > 0 {
			v := minRate.Float64
			row.GroupMinRate = &v
		}
		byUser[row.UserID] = append(byUser[row.UserID], row)
		if !row.GroupDeleted && row.GroupID > 0 {
			var gSubID *int64
			if row.GroupSubsiteID.Valid {
				v := row.GroupSubsiteID.Int64
				gSubID = &v
			}
			groupMetas[row.GroupID] = migrationGroupMeta{
				GroupID:              row.GroupID,
				Name:                 row.GroupName,
				Platform:             row.Platform,
				Status:               row.GroupStatus,
				SubsiteDistributable: row.SubsiteDistributable,
				IsExclusive:          row.IsExclusive,
				GroupSubsiteID:       gSubID,
				RateMultiplier:       row.GroupRateMultiplier,
				SubsiteMinRate:       row.GroupMinRate,
			}
		}
	}
	return byUser, groupMetas, rows.Err()
}

func loadMissingGroupMetas(ctx context.Context, q subsiteSQLQuerier, groupIDs []int64, target map[int64]migrationGroupMeta) error {
	rows, err := q.QueryContext(ctx, `
		SELECT id, COALESCE(name, ''), COALESCE(platform, ''), COALESCE(status, ''),
		       COALESCE(subsite_distributable, FALSE), COALESCE(is_exclusive, FALSE),
		       subsite_id, COALESCE(rate_multiplier, 1)::double precision,
		       subsite_min_rate_multiplier::double precision
		  FROM groups
		 WHERE id = ANY($1)
		   AND deleted_at IS NULL
	`, pq.Array(groupIDs))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			meta    migrationGroupMeta
			gSubID  sql.NullInt64
			minRate sql.NullFloat64
		)
		if scanErr := rows.Scan(
			&meta.GroupID, &meta.Name, &meta.Platform, &meta.Status,
			&meta.SubsiteDistributable, &meta.IsExclusive,
			&gSubID, &meta.RateMultiplier, &minRate,
		); scanErr != nil {
			return scanErr
		}
		if gSubID.Valid {
			v := gSubID.Int64
			meta.GroupSubsiteID = &v
		}
		if minRate.Valid && minRate.Float64 > 0 {
			v := minRate.Float64
			meta.SubsiteMinRate = &v
		}
		target[meta.GroupID] = meta
	}
	return rows.Err()
}

func insertMigrationItemTx(
	ctx context.Context,
	tx *sql.Tx,
	batchID, subsiteID int64,
	ev migrationEvaluatedCandidate,
	status, skipReason string,
	appliedRates map[int64]service.SubsiteMigrationAppliedRate,
	migratedAt *time.Time,
	now time.Time,
) (service.SubsiteUserMigrationItem, error) {
	preRates := ev.PreUserGroupRates
	if preRates == nil {
		preRates = map[int64]float64{}
	}
	if appliedRates == nil {
		appliedRates = map[int64]service.SubsiteMigrationAppliedRate{}
	}
	incompatKeys := ev.IncompatibleKeys
	if incompatKeys == nil {
		incompatKeys = []service.SubsiteMigrationIncompatibleKey{}
	}
	preRatesJSON, err := json.Marshal(preRates)
	if err != nil {
		return service.SubsiteUserMigrationItem{}, err
	}
	appliedRatesJSON, err := json.Marshal(appliedRates)
	if err != nil {
		return service.SubsiteUserMigrationItem{}, err
	}
	incompatJSON, err := json.Marshal(incompatKeys)
	if err != nil {
		return service.SubsiteUserMigrationItem{}, err
	}

	preBalFloat, _ := ev.PreBalanceDec.Truncate(8).Float64()
	preRechgFloat, _ := ev.PreTotalRechargedDec.Truncate(8).Float64()

	item := service.SubsiteUserMigrationItem{
		BatchID:                   batchID,
		SubsiteID:                 subsiteID,
		UserID:                    ev.User.ID,
		UserEmail:                 ev.User.Email,
		Username:                  ev.User.Username,
		Status:                    status,
		SkipReason:                skipReason,
		PreBalanceSnapshot:        preBalFloat,
		PreTotalRechargedSnapshot: preRechgFloat,
		PreUserGroupRates:         preRates,
		AppliedSubsiteGroupRates:  appliedRates,
		IncompatibleKeys:          incompatKeys,
		CreatedAt:                 now,
		MigratedAt:                migratedAt,
	}

	err = tx.QueryRowContext(ctx, `
		INSERT INTO subsite_user_migration_items (
			batch_id, subsite_id, user_id, status, skip_reason,
			pre_balance_snapshot, pre_total_recharged_snapshot,
			pre_user_group_rates_json, applied_subsite_group_rates_json, incompatible_keys_json,
			created_at, migrated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11, $12)
		RETURNING id, created_at
	`,
		batchID, subsiteID, ev.User.ID, status, skipReason,
		ev.PreBalanceDec.Truncate(8).StringFixed(8), ev.PreTotalRechargedDec.Truncate(8).StringFixed(8),
		string(preRatesJSON), string(appliedRatesJSON), string(incompatJSON),
		now, migratedAt,
	).Scan(&item.ID, &item.CreatedAt)
	if err != nil {
		return service.SubsiteUserMigrationItem{}, fmt.Errorf("insert migration item uid=%d: %w", ev.User.ID, err)
	}
	return item, nil
}

func checkUserRollbackGuardsTx(
	ctx context.Context,
	tx *sql.Tx,
	subsiteID, userID int64,
	currentSubsiteID *int64,
	currentBoundAt *time.Time,
	itemMigratedAt *time.Time,
) ([]string, error) {
	reasons := make([]string, 0)
	if currentSubsiteID == nil || *currentSubsiteID != subsiteID {
		reasons = append(reasons, service.SubsiteMigrationRollbackBlockedNotInSubsite)
	} else if currentBoundAt == nil || itemMigratedAt == nil ||
		!currentBoundAt.UTC().Truncate(time.Microsecond).Equal(itemMigratedAt.UTC().Truncate(time.Microsecond)) {
		reasons = append(reasons, service.SubsiteMigrationRollbackBlockedSuperseded)
	}

	var bonusStr string
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(balance, 0)::text
		  FROM subsite_bonus_wallets
		 WHERE subsite_id = $1 AND user_id = $2
	`, subsiteID, userID).Scan(&bonusStr); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check rollback bonus wallet uid=%d: %w", userID, err)
	} else if err == nil && subsiteParseDecimal(bonusStr).IsPositive() {
		reasons = append(reasons, service.SubsiteMigrationRollbackBlockedBonusBalance)
	}

	ownerNetFunded, err := computeOwnerNetFundedQuery(ctx, tx, subsiteID, userID)
	if err != nil {
		return nil, fmt.Errorf("check rollback owner_net_funded uid=%d: %w", userID, err)
	}
	if ownerNetFunded.IsPositive() {
		reasons = append(reasons, service.SubsiteMigrationRollbackBlockedOwnerNetFunded)
	}

	var inflightMarker int
	if err := tx.QueryRowContext(ctx, `
		SELECT 1
		  FROM payment_orders
		 WHERE user_id = $1
		   AND subsite_id = $2
		   AND (
		        status IN ('PENDING', 'PAID', 'RECHARGING', 'REFUND_REQUESTED', 'REFUNDING', 'REFUND_PENDING')
		        OR (status = 'FAILED' AND paid_at IS NOT NULL)
		   )
		 LIMIT 1
	`, userID, subsiteID).Scan(&inflightMarker); err == nil {
		reasons = append(reasons, service.SubsiteMigrationRollbackBlockedInflightOrder)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check rollback inflight subsite order uid=%d: %w", userID, err)
	}

	var teamMarker int
	if err := tx.QueryRowContext(ctx, `
		SELECT 1
		  FROM teams
		 WHERE owner_user_id = $1
		   AND subsite_id = $2
		   AND deleted_at IS NULL
		UNION ALL
		SELECT 1
		  FROM team_members tm
		  JOIN teams t ON t.id = tm.team_id
		 WHERE tm.user_id = $1
		   AND tm.status = 'active'
		   AND tm.deleted_at IS NULL
		   AND t.subsite_id = $2
		   AND t.deleted_at IS NULL
		 LIMIT 1
	`, userID, subsiteID).Scan(&teamMarker); err == nil {
		reasons = append(reasons, service.SubsiteMigrationRollbackBlockedSubsiteTeam)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check rollback subsite team uid=%d: %w", userID, err)
	}

	return reasons, nil
}

func (r *subsiteRepository) findMigrationBatchByIdempotencyKey(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsiteID int64,
	idempotencyKey string,
	expectedFingerprint string,
) (*service.SubsiteUserMigrationBatchDetail, bool, error) {
	row := q.QueryRowContext(ctx, `
		SELECT b.id, b.subsite_id, b.owner_user_id, b.actor_user_id, COALESCE(u.email, ''),
		       b.source_type, b.status, b.options_json,
		       b.matched_count, b.migrated_count, b.skipped_count, b.rolled_back_count,
		       b.idempotency_key, b.note, b.created_at, b.rolled_back_at, b.rolled_back_by
		  FROM subsite_user_migration_batches b
		  LEFT JOIN users u ON u.id = b.actor_user_id
		 WHERE b.subsite_id = $1 AND b.idempotency_key = $2
	`, subsiteID, idempotencyKey)
	batch, err := scanMigrationBatch(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lookup migration batch by idempotency_key: %w", err)
	}
	if expectedFingerprint != "" {
		storedFP, _ := batch.Options["request_fingerprint"].(string)
		if storedFP != "" && storedFP != expectedFingerprint {
			return nil, false, infraerrors.Conflict(
				"IDEMPOTENCY_KEY_CONFLICT",
				"idempotency_key was already used with different migration parameters",
			)
		}
	}
	items, err := loadMigrationBatchItems(ctx, q, subsiteID, batch.ID)
	if err != nil {
		return nil, false, err
	}
	return &service.SubsiteUserMigrationBatchDetail{
		Batch: batch,
		Items: items,
	}, true, nil
}

func (r *subsiteRepository) loadMigrationBatchDetail(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsiteID, batchID int64,
) (*service.SubsiteUserMigrationBatchDetail, error) {
	row := q.QueryRowContext(ctx, `
		SELECT b.id, b.subsite_id, b.owner_user_id, b.actor_user_id, COALESCE(u.email, ''),
		       b.source_type, b.status, b.options_json,
		       b.matched_count, b.migrated_count, b.skipped_count, b.rolled_back_count,
		       b.idempotency_key, b.note, b.created_at, b.rolled_back_at, b.rolled_back_by
		  FROM subsite_user_migration_batches b
		  LEFT JOIN users u ON u.id = b.actor_user_id
		 WHERE b.id = $1 AND b.subsite_id = $2
	`, batchID, subsiteID)
	batch, err := scanMigrationBatch(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.NotFound("MIGRATION_BATCH_NOT_FOUND", "migration batch not found")
		}
		return nil, fmt.Errorf("load migration batch %d: %w", batchID, err)
	}
	items, err := loadMigrationBatchItems(ctx, q, subsiteID, batch.ID)
	if err != nil {
		return nil, err
	}
	return &service.SubsiteUserMigrationBatchDetail{
		Batch: batch,
		Items: items,
	}, nil
}

type migrationRowScanner interface {
	Scan(dest ...any) error
}

func scanMigrationBatch(s migrationRowScanner) (service.SubsiteUserMigrationBatch, error) {
	var (
		b            service.SubsiteUserMigrationBatch
		optionsRaw   []byte
		rolledBackAt sql.NullTime
		rolledBackBy sql.NullInt64
	)
	if err := s.Scan(
		&b.ID, &b.SubsiteID, &b.OwnerUserID, &b.ActorUserID, &b.ActorEmail,
		&b.SourceType, &b.Status, &optionsRaw,
		&b.MatchedCount, &b.MigratedCount, &b.SkippedCount, &b.RolledBackCount,
		&b.IdempotencyKey, &b.Note, &b.CreatedAt, &rolledBackAt, &rolledBackBy,
	); err != nil {
		return b, err
	}
	b.Options = make(map[string]any)
	if len(optionsRaw) > 0 {
		_ = json.Unmarshal(optionsRaw, &b.Options)
	}
	if rolledBackAt.Valid {
		t := rolledBackAt.Time
		b.RolledBackAt = &t
	}
	if rolledBackBy.Valid {
		v := rolledBackBy.Int64
		b.RolledBackBy = &v
	}
	return b, nil
}

func loadMigrationBatchItems(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsiteID, batchID int64,
) ([]service.SubsiteUserMigrationItem, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT i.id, i.batch_id, i.subsite_id, i.user_id,
		       COALESCE(u.email, ''), COALESCE(u.username, ''),
		       i.status, i.skip_reason,
		       i.pre_balance_snapshot::text, i.pre_total_recharged_snapshot::text,
		       i.pre_user_group_rates_json, i.applied_subsite_group_rates_json, i.incompatible_keys_json,
		       i.created_at, i.migrated_at, i.rolled_back_at
		  FROM subsite_user_migration_items i
		  LEFT JOIN users u ON u.id = i.user_id
		 WHERE i.batch_id = $1 AND i.subsite_id = $2
		 ORDER BY i.id ASC
	`, batchID, subsiteID)
	if err != nil {
		return nil, fmt.Errorf("load migration batch items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.SubsiteUserMigrationItem, 0)
	for rows.Next() {
		var (
			item            service.SubsiteUserMigrationItem
			preBalStr       string
			preRechgStr     string
			preRatesRaw     []byte
			appliedRatesRaw []byte
			incompatRaw     []byte
			migratedAt      sql.NullTime
			rolledBackAt    sql.NullTime
		)
		if scanErr := rows.Scan(
			&item.ID, &item.BatchID, &item.SubsiteID, &item.UserID,
			&item.UserEmail, &item.Username,
			&item.Status, &item.SkipReason,
			&preBalStr, &preRechgStr,
			&preRatesRaw, &appliedRatesRaw, &incompatRaw,
			&item.CreatedAt, &migratedAt, &rolledBackAt,
		); scanErr != nil {
			return nil, scanErr
		}
		item.PreBalanceSnapshot, _ = subsiteParseDecimal(preBalStr).Truncate(8).Float64()
		item.PreTotalRechargedSnapshot, _ = subsiteParseDecimal(preRechgStr).Truncate(8).Float64()
		item.PreUserGroupRates = make(map[int64]float64)
		if len(preRatesRaw) > 0 {
			_ = json.Unmarshal(preRatesRaw, &item.PreUserGroupRates)
		}
		item.AppliedSubsiteGroupRates = make(map[int64]service.SubsiteMigrationAppliedRate)
		if len(appliedRatesRaw) > 0 {
			_ = json.Unmarshal(appliedRatesRaw, &item.AppliedSubsiteGroupRates)
		}
		item.IncompatibleKeys = make([]service.SubsiteMigrationIncompatibleKey, 0)
		if len(incompatRaw) > 0 {
			_ = json.Unmarshal(incompatRaw, &item.IncompatibleKeys)
		}
		if migratedAt.Valid {
			t := migratedAt.Time
			item.MigratedAt = &t
		}
		if rolledBackAt.Valid {
			t := rolledBackAt.Time
			item.RolledBackAt = &t
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
