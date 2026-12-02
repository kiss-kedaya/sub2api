package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

func (r *teamRepository) UpsertTeamUsageDaily(ctx context.Context, delta service.TeamUsageDailyDelta) error {
	if r == nil || r.db == nil || delta.TeamID <= 0 || delta.UserID <= 0 || strings.TrimSpace(delta.BucketDate) == "" {
		return nil
	}
	totalCost := decimal.NewFromFloat(delta.TotalCost).Truncate(8).StringFixed(8)
	actualCost := decimal.NewFromFloat(delta.ActualCost).Truncate(8).StringFixed(8)
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO team_usage_daily (
			team_id, user_id, bucket_date,
			requests, input_tokens, output_tokens, cache_tokens,
			total_cost, actual_cost, updated_at
		) VALUES ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (team_id, user_id, bucket_date) DO UPDATE
		SET requests = team_usage_daily.requests + EXCLUDED.requests,
		    input_tokens = team_usage_daily.input_tokens + EXCLUDED.input_tokens,
		    output_tokens = team_usage_daily.output_tokens + EXCLUDED.output_tokens,
		    cache_tokens = team_usage_daily.cache_tokens + EXCLUDED.cache_tokens,
		    total_cost = team_usage_daily.total_cost + EXCLUDED.total_cost,
		    actual_cost = team_usage_daily.actual_cost + EXCLUDED.actual_cost,
		    updated_at = NOW()`,
		delta.TeamID, delta.UserID, strings.TrimSpace(delta.BucketDate),
		delta.Requests, delta.InputTokens, delta.OutputTokens, delta.CacheTokens,
		totalCost, actualCost,
	)
	if err != nil {
		return fmt.Errorf("upsert team_usage_daily: %w", err)
	}
	return nil
}

func (r *teamRepository) AdminListTeams(ctx context.Context, filters service.TeamAdminListFilters) ([]service.TeamAdminListItem, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil {
		return []service.TeamAdminListItem{}, &pagination.PaginationResult{}, nil
	}

	page, pageSize := normalizeTeamPagination(filters.Pagination)
	offset := (page - 1) * pageSize

	whereParts := make([]string, 0, 5)
	args := make([]any, 0, 6)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if !filters.IncludeDeleted {
		whereParts = append(whereParts, "t.deleted_at IS NULL")
	}
	if filters.Status != "" {
		p := addArg(filters.Status)
		whereParts = append(whereParts, "t.status = "+p)
	}
	if filters.OwnerUserID != nil && *filters.OwnerUserID > 0 {
		p := addArg(*filters.OwnerUserID)
		whereParts = append(whereParts, "t.owner_user_id = "+p)
	}
	if filters.SubsiteID != nil {
		if *filters.SubsiteID == 0 {
			whereParts = append(whereParts, "t.subsite_id IS NULL")
		} else if *filters.SubsiteID > 0 {
			p := addArg(*filters.SubsiteID)
			whereParts = append(whereParts, "t.subsite_id = "+p)
		}
	}
	if filters.Search != "" {
		like := "%" + filters.Search + "%"
		pLike := addArg(like)
		if idVal, err := strconv.ParseInt(filters.Search, 10, 64); err == nil && idVal > 0 {
			pID := addArg(idVal)
			whereParts = append(whereParts, fmt.Sprintf("(t.id = %s OR t.name ILIKE %s OR COALESCE(u.email, '') ILIKE %s OR COALESCE(u.username, '') ILIKE %s)", pID, pLike, pLike, pLike))
		} else {
			whereParts = append(whereParts, fmt.Sprintf("(t.name ILIKE %s OR COALESCE(u.email, '') ILIKE %s OR COALESCE(u.username, '') ILIKE %s)", pLike, pLike, pLike))
		}
	}

	whereClause := ""
	if len(whereParts) > 0 {
		whereClause = "WHERE " + strings.Join(whereParts, " AND ")
	}

	var total int64
	countQuery := `SELECT COUNT(*) FROM teams t LEFT JOIN users u ON u.id = t.owner_user_id ` + whereClause
	if err := r.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count admin teams: %w", err)
	}

	limitArg := addArg(pageSize)
	offsetArg := addArg(offset)
	query := `SELECT t.id, t.name, t.description, t.owner_user_id, t.subsite_id, t.status,
	        t.balance::double precision, t.frozen_balance::double precision,
	        t.max_members, t.max_api_keys, t.allow_member_key_creation,
	        t.daily_limit_usd::double precision, t.daily_usage_usd::double precision, t.daily_window_start,
	        t.monthly_limit_usd::double precision, t.monthly_usage_usd::double precision, t.monthly_window_start,
	        t.created_at, t.updated_at, t.deleted_at,
	        COALESCE(u.username, ''), COALESCE(u.email, ''),
	        (SELECT COUNT(*) FROM team_members tm WHERE tm.team_id = t.id AND tm.status = 'active' AND tm.deleted_at IS NULL),
	        (SELECT COUNT(*) FROM api_keys ak WHERE ak.team_id = t.id AND ak.deleted_at IS NULL)
	   FROM teams t
	   LEFT JOIN users u ON u.id = t.owner_user_id ` +
		whereClause +
		` ORDER BY t.id DESC LIMIT ` + limitArg + ` OFFSET ` + offsetArg

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("list admin teams: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.TeamAdminListItem, 0, pageSize)
	for rows.Next() {
		var item service.TeamAdminListItem
		var subsiteID sql.NullInt64
		var dailyLimit, monthlyLimit sql.NullFloat64
		var dailyWin, monthlyWin, deletedAt sql.NullTime
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Description, &item.OwnerUserID, &subsiteID, &item.Status,
			&item.Balance, &item.FrozenBalance, &item.MaxMembers, &item.MaxAPIKeys, &item.AllowMemberKeyCreation,
			&dailyLimit, &item.DailyUsageUSD, &dailyWin,
			&monthlyLimit, &item.MonthlyUsageUSD, &monthlyWin,
			&item.CreatedAt, &item.UpdatedAt, &deletedAt,
			&item.OwnerUsername, &item.OwnerEmail, &item.MemberCount, &item.APIKeyCount,
		); err != nil {
			return nil, nil, fmt.Errorf("scan admin team row: %w", err)
		}
		if subsiteID.Valid {
			v := subsiteID.Int64
			item.SubsiteID = &v
		}
		if dailyLimit.Valid {
			v := dailyLimit.Float64
			item.DailyLimitUSD = &v
		}
		if dailyWin.Valid {
			tm := dailyWin.Time
			item.DailyWindowStart = &tm
		}
		if monthlyLimit.Valid {
			v := monthlyLimit.Float64
			item.MonthlyLimitUSD = &v
		}
		if monthlyWin.Valid {
			tm := monthlyWin.Time
			item.MonthlyWindowStart = &tm
		}
		if deletedAt.Valid {
			tm := deletedAt.Time
			item.DeletedAt = &tm
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate admin teams: %w", err)
	}

	pages := 0
	if pageSize > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	return items, &pagination.PaginationResult{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	}, nil
}

func (r *teamRepository) AdminGetTeamDetail(ctx context.Context, teamID int64) (*service.TeamAdminDetail, error) {
	if r == nil || r.db == nil || teamID <= 0 {
		return nil, service.ErrTeamNotFound
	}
	var team service.Team
	var subsiteID sql.NullInt64
	var dailyLimit, monthlyLimit sql.NullFloat64
	var dailyWin, monthlyWin, deletedAt sql.NullTime
	var detail service.TeamAdminDetail

	err := r.db.QueryRowContext(ctx,
		`SELECT t.id, t.name, t.description, t.owner_user_id, t.subsite_id, t.status,
		        t.balance::double precision, t.frozen_balance::double precision,
		        t.max_members, t.max_api_keys, t.allow_member_key_creation,
		        t.daily_limit_usd::double precision, t.daily_usage_usd::double precision, t.daily_window_start,
		        t.monthly_limit_usd::double precision, t.monthly_usage_usd::double precision, t.monthly_window_start,
		        t.created_at, t.updated_at, t.deleted_at,
		        COALESCE(u.username, ''), COALESCE(u.email, ''),
		        (SELECT COUNT(*) FROM team_members tm WHERE tm.team_id = t.id AND tm.status = 'active' AND tm.deleted_at IS NULL),
		        (SELECT COUNT(*) FROM api_keys ak WHERE ak.team_id = t.id AND ak.deleted_at IS NULL)
		   FROM teams t
		   LEFT JOIN users u ON u.id = t.owner_user_id
		  WHERE t.id = $1 AND t.deleted_at IS NULL`,
		teamID,
	).Scan(
		&team.ID, &team.Name, &team.Description, &team.OwnerUserID, &subsiteID, &team.Status,
		&team.Balance, &team.FrozenBalance, &team.MaxMembers, &team.MaxAPIKeys, &team.AllowMemberKeyCreation,
		&dailyLimit, &team.DailyUsageUSD, &dailyWin,
		&monthlyLimit, &team.MonthlyUsageUSD, &monthlyWin,
		&team.CreatedAt, &team.UpdatedAt, &deletedAt,
		&detail.OwnerUsername, &detail.OwnerEmail, &detail.MemberCount, &detail.APIKeyCount,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrTeamNotFound
		}
		return nil, fmt.Errorf("get admin team detail: %w", err)
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		team.SubsiteID = &v
	}
	if dailyLimit.Valid {
		v := dailyLimit.Float64
		team.DailyLimitUSD = &v
	}
	if dailyWin.Valid {
		tm := dailyWin.Time
		team.DailyWindowStart = &tm
	}
	if monthlyLimit.Valid {
		v := monthlyLimit.Float64
		team.MonthlyLimitUSD = &v
	}
	if monthlyWin.Valid {
		tm := monthlyWin.Time
		team.MonthlyWindowStart = &tm
	}
	if deletedAt.Valid {
		tm := deletedAt.Time
		team.DeletedAt = &tm
	}

	members, err := r.ListMembers(ctx, teamID)
	if err != nil {
		return nil, err
	}
	detail.Team = &team
	detail.Members = members
	return &detail, nil
}

func (r *teamRepository) AdminUpdateTeamAtomic(ctx context.Context, teamID int64, input service.TeamUpdateInput) (*service.Team, bool, error) {
	if r == nil || r.db == nil {
		return nil, false, errors.New("team repository unavailable")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("begin admin update team tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanTeamRow(tx.QueryRowContext(ctx,
		`SELECT `+teamSelectColumns+` FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		teamID,
	))
	if err != nil {
		if errors.Is(err, service.ErrTeamNotFound) {
			return nil, false, service.ErrTeamNotFound
		}
		return nil, false, fmt.Errorf("lock team for admin update: %w", err)
	}

	name := existing.Name
	if input.Name != nil {
		name = *input.Name
	}
	desc := existing.Description
	if input.Description != nil {
		desc = *input.Description
	}
	maxMembers := existing.MaxMembers
	if input.MaxMembers != nil {
		maxMembers = *input.MaxMembers
	}
	maxAPIKeys := existing.MaxAPIKeys
	if input.MaxAPIKeys != nil {
		maxAPIKeys = *input.MaxAPIKeys
	}
	allowMemberKeys := existing.AllowMemberKeyCreation
	if input.AllowMemberKeyCreation != nil {
		allowMemberKeys = *input.AllowMemberKeyCreation
	}
	status := existing.Status
	statusChanged := false
	if input.Status != nil && *input.Status != existing.Status {
		status = *input.Status
		statusChanged = true
	}

	var dailyLimitArg any
	if input.DailyLimitUSD != nil {
		dailyLimitArg = teamTrunc8(*input.DailyLimitUSD).StringFixed(8)
	}

	var monthlyLimitArg any
	if input.MonthlyLimitUSD != nil {
		monthlyLimitArg = teamTrunc8(*input.MonthlyLimitUSD).StringFixed(8)
	}

	updated, err := scanTeamRow(tx.QueryRowContext(ctx,
		`UPDATE teams
		    SET name = $1,
		        description = $2,
		        max_members = $3,
		        max_api_keys = $4,
		        allow_member_key_creation = $5,
		        daily_limit_usd = CASE WHEN $10 THEN NULL WHEN $6::numeric IS NOT NULL THEN $6::numeric ELSE daily_limit_usd END,
		        monthly_limit_usd = CASE WHEN $11 THEN NULL WHEN $7::numeric IS NOT NULL THEN $7::numeric ELSE monthly_limit_usd END,
		        status = $8,
		        updated_at = NOW()
		  WHERE id = $9 AND deleted_at IS NULL
		  RETURNING `+teamSelectColumns,
		name, desc, maxMembers, maxAPIKeys, allowMemberKeys,
		dailyLimitArg, monthlyLimitArg, status, teamID, input.ClearDailyLimit, input.ClearMonthlyLimit,
	))
	if err != nil {
		return nil, false, fmt.Errorf("admin update team row: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit admin update team: %w", err)
	}
	return updated, statusChanged, nil
}

func (r *teamRepository) AdminSetTeamStatusAtomic(ctx context.Context, teamID int64, status string) (*service.Team, bool, error) {
	if r == nil || r.db == nil {
		return nil, false, errors.New("team repository unavailable")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("begin admin set status tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanTeamRow(tx.QueryRowContext(ctx,
		`SELECT `+teamSelectColumns+` FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		teamID,
	))
	if err != nil {
		if errors.Is(err, service.ErrTeamNotFound) {
			return nil, false, service.ErrTeamNotFound
		}
		return nil, false, fmt.Errorf("lock team for admin set status: %w", err)
	}

	changed := existing.Status != status
	updated := existing
	if changed {
		updated, err = scanTeamRow(tx.QueryRowContext(ctx,
			`UPDATE teams SET status = $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL RETURNING `+teamSelectColumns,
			status, teamID,
		))
		if err != nil {
			return nil, false, fmt.Errorf("admin set team status: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit admin set status: %w", err)
	}
	return updated, changed, nil
}

func (r *teamRepository) AdminAdjustTeamBalanceAtomic(
	ctx context.Context,
	teamID, adminUserID int64,
	delta decimal.Decimal,
	refID, note string,
) (*service.TeamWalletTransferResult, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("team repository unavailable")
	}
	delta = teamTrunc8(delta)
	if delta.IsZero() {
		return nil, service.ErrTeamInvalidAmount
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin admin adjust balance tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1::bigint)`, teamBalanceWithdrawLockKey(teamID)); err != nil {
		return nil, fmt.Errorf("lock team admin adjust settlement gate: %w", err)
	}

	var balRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		teamID,
	).Scan(&balRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrTeamNotFound
		}
		return nil, fmt.Errorf("lock team for admin adjust: %w", err)
	}

	if existing, existingAmt, err := r.findExistingLedgerByRefTx(ctx, tx, teamID, refID); err != nil {
		return nil, fmt.Errorf("check admin adjust ref_id: %w", err)
	} else if existing != nil {
		if existing.Action != service.TeamWalletActionAdminAdjust || existing.ActorUserID != adminUserID || !existingAmt.Equal(delta) {
			return nil, service.ErrTeamRefIDConflict
		}
		return &service.TeamWalletTransferResult{
			Ledger:           existing,
			TeamBalance:      existing.TeamBalanceAfter,
			IdempotentReplay: true,
		}, nil
	}

	balDec := teamTrunc8(teamParseDecimal(balRaw))
	if delta.IsNegative() {
		// teams.balance already reflects direct-PG frozen_balance holds; only subtract
		// unsettled team billing_balance_settlements (excluding pg-direct-hold:%).
		unsettledDec, err := sumUnsettledTeamSettlementsTx(ctx, tx, teamID)
		if err != nil {
			return nil, fmt.Errorf("sum unsettled team settlements for admin adjust: %w", err)
		}
		if balDec.Sub(unsettledDec).Add(delta).IsNegative() {
			return nil, service.ErrTeamInsufficientBalance
		}
	}

	var newTeamBalRaw string
	if err := tx.QueryRowContext(ctx,
		`UPDATE teams
		    SET balance = balance + $1,
		        updated_at = NOW()
		  WHERE id = $2 AND deleted_at IS NULL
		  RETURNING balance::text`,
		delta.StringFixed(8), teamID,
	).Scan(&newTeamBalRaw); err != nil {
		return nil, fmt.Errorf("admin update team balance: %w", err)
	}
	newTeamBalDec := teamTrunc8(teamParseDecimal(newTeamBalRaw))

	var ledger service.TeamWalletLedgerEntry
	var amtFloat, teamBalFloat float64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO team_wallet_ledger (
			team_id, actor_user_id, action, amount, team_balance_after, user_balance_after, ref_id, note
		) VALUES ($1, $2, $3, $4, $5, NULL, $6, $7)
		RETURNING id, team_id, actor_user_id, action, amount::double precision, team_balance_after::double precision, ref_id, note, created_at`,
		teamID, adminUserID, service.TeamWalletActionAdminAdjust,
		delta.StringFixed(8), newTeamBalDec.StringFixed(8), refID, note,
	).Scan(
		&ledger.ID, &ledger.TeamID, &ledger.ActorUserID, &ledger.Action,
		&amtFloat, &teamBalFloat, &ledger.RefID, &ledger.Note, &ledger.CreatedAt,
	); err != nil {
		if isPGUniqueViolation(err) {
			return nil, service.ErrTeamRefIDConflict
		}
		return nil, fmt.Errorf("insert admin adjust ledger: %w", err)
	}
	ledger.Amount = amtFloat
	ledger.TeamBalanceAfter = teamBalFloat

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit admin adjust balance: %w", err)
	}
	return &service.TeamWalletTransferResult{
		Ledger:      &ledger,
		TeamBalance: teamBalFloat,
	}, nil
}

func (r *teamRepository) AdminRemoveMemberAtomic(
	ctx context.Context,
	teamID, targetUserID int64,
	deactivateHook service.TeamTxHook,
) error {
	if r == nil || r.db == nil {
		return errors.New("team repository unavailable")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin admin remove member tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var lockedTeamID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM teams WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
		teamID,
	).Scan(&lockedTeamID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrTeamNotFound
		}
		return fmt.Errorf("lock team for admin remove member: %w", err)
	}

	var targetID int64
	var targetRole string
	if err := tx.QueryRowContext(ctx,
		`SELECT id, role FROM team_members WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL FOR UPDATE`,
		teamID, targetUserID,
	).Scan(&targetID, &targetRole); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrTeamNotMember
		}
		return fmt.Errorf("lock target member for admin remove: %w", err)
	}
	if targetRole == service.TeamRoleOwner {
		return service.ErrTeamOwnerCannotLeave
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE team_members
		    SET status = $1,
		        deleted_at = NOW(),
		        updated_at = NOW()
		  WHERE id = $2 AND deleted_at IS NULL`,
		service.TeamMemberStatusRemoved, targetID,
	); err != nil {
		return fmt.Errorf("admin soft remove team member: %w", err)
	}

	if err := revokePendingInvitationsByInviterTx(ctx, tx, teamID, targetUserID); err != nil {
		return err
	}

	if deactivateHook != nil {
		if err := deactivateHook(ctx, tx); err != nil {
			return fmt.Errorf("admin remove member hook: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit admin remove member: %w", err)
	}
	return nil
}

func (r *teamRepository) AdminDissolveTeamAtomic(
	ctx context.Context,
	teamID int64,
	refID string,
	txHook service.TeamTxHook,
) (*service.TeamDissolveResult, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("team repository unavailable")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin admin dissolve team tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1::bigint)`, teamBalanceWithdrawLockKey(teamID)); err != nil {
		return nil, fmt.Errorf("lock team admin dissolution settlement gate: %w", err)
	}

	var ownerUserID int64
	var balRaw, frozenRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT owner_user_id, balance::text, frozen_balance::text
		   FROM teams
		  WHERE id = $1 AND deleted_at IS NULL
		  FOR UPDATE`,
		teamID,
	).Scan(&ownerUserID, &balRaw, &frozenRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrTeamNotFound
		}
		return nil, fmt.Errorf("lock team for admin dissolve: %w", err)
	}

	frozenDec := teamTrunc8(teamParseDecimal(frozenRaw))
	if !frozenDec.IsZero() {
		return nil, service.ErrTeamFrozenBalanceNonZero
	}
	if err := ensureNoUnsettledTeamBillingTx(ctx, tx, teamID); err != nil {
		return nil, err
	}

	balDec := teamTrunc8(teamParseDecimal(balRaw))
	if balDec.IsNegative() {
		return nil, service.ErrTeamNegativeBalance
	}
	var ownerBalFloat, refundedFloat float64

	if balDec.IsPositive() {
		var lockedUID int64
		if err := tx.QueryRowContext(ctx,
			`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
			ownerUserID,
		).Scan(&lockedUID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrUserNotFound
			}
			return nil, fmt.Errorf("lock owner user for admin dissolve refund: %w", err)
		}

		var newOwnerBalRaw string
		if err := tx.QueryRowContext(ctx,
			`UPDATE users
			    SET balance = balance + $1,
			        updated_at = NOW()
			  WHERE id = $2 AND deleted_at IS NULL
			  RETURNING balance::text`,
			balDec.StringFixed(8), ownerUserID,
		).Scan(&newOwnerBalRaw); err != nil {
			return nil, fmt.Errorf("refund team balance to owner on admin dissolve: %w", err)
		}
		ownerBalFloat, _ = teamTrunc8(teamParseDecimal(newOwnerBalRaw)).Float64()
		refundedFloat, _ = balDec.Float64()

		negAmt := balDec.Neg().StringFixed(8)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO team_wallet_ledger (
				team_id, actor_user_id, action, amount, team_balance_after, user_balance_after, ref_id, note
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			teamID, ownerUserID, service.TeamWalletActionWithdraw,
			negAmt, "0.00000000", teamTrunc8(teamParseDecimal(newOwnerBalRaw)).StringFixed(8),
			refID, "admin team dissolved refund",
		); err != nil {
			return nil, fmt.Errorf("insert admin dissolve refund ledger: %w", err)
		}
	} else {
		var curOwnerBalRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT balance::text FROM users WHERE id = $1 AND deleted_at IS NULL`,
			ownerUserID,
		).Scan(&curOwnerBalRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrUserNotFound
			}
			return nil, fmt.Errorf("load owner balance for admin dissolve: %w", err)
		}
		ownerBalFloat, _ = teamTrunc8(teamParseDecimal(curOwnerBalRaw)).Float64()
	}

	if txHook != nil {
		if err := txHook(ctx, tx); err != nil {
			return nil, fmt.Errorf("admin dissolve tx hook: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE teams
		    SET status = $1,
		        balance = 0,
		        deleted_at = NOW(),
		        updated_at = NOW()
		  WHERE id = $2 AND deleted_at IS NULL`,
		service.TeamStatusDisabled, teamID,
	); err != nil {
		return nil, fmt.Errorf("admin soft delete team: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE team_members
		    SET status = $1,
		        deleted_at = NOW(),
		        updated_at = NOW()
		  WHERE team_id = $2 AND deleted_at IS NULL`,
		service.TeamMemberStatusRemoved, teamID,
	); err != nil {
		return nil, fmt.Errorf("admin remove team members on dissolve: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE team_invitations
		    SET status = $1,
		        updated_at = NOW()
		  WHERE team_id = $2 AND status = $3`,
		service.TeamInviteStatusRevoked, teamID, service.TeamInviteStatusPending,
	); err != nil {
		return nil, fmt.Errorf("admin revoke invitations on dissolve: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit admin dissolve team: %w", err)
	}
	return &service.TeamDissolveResult{
		TeamID:         teamID,
		OwnerUserID:    ownerUserID,
		RefundedAmount: refundedFloat,
		OwnerBalance:   ownerBalFloat,
	}, nil
}

func (r *teamRepository) ListUserTeamMemberships(ctx context.Context, userID int64) ([]service.UserTeamMembershipItem, error) {
	if r == nil || r.db == nil || userID <= 0 {
		return []service.UserTeamMembershipItem{}, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT t.id, t.name, t.status, t.owner_user_id, t.subsite_id,
		        tm.role, tm.status, tm.quota_limit::double precision, tm.quota_used::double precision,
		        t.balance::double precision, tm.joined_at, t.created_at
		   FROM team_members tm
		   INNER JOIN teams t ON t.id = tm.team_id
		  WHERE tm.user_id = $1
		    AND tm.deleted_at IS NULL
		    AND t.deleted_at IS NULL
		  ORDER BY CASE tm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, t.id DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list user team memberships: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.UserTeamMembershipItem, 0)
	for rows.Next() {
		var item service.UserTeamMembershipItem
		var subsiteID sql.NullInt64
		if err := rows.Scan(
			&item.TeamID, &item.TeamName, &item.TeamStatus, &item.OwnerUserID, &subsiteID,
			&item.Role, &item.Status, &item.QuotaLimit, &item.QuotaUsed,
			&item.Balance, &item.JoinedAt, &item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan user team membership: %w", err)
		}
		if subsiteID.Valid {
			v := subsiteID.Int64
			item.SubsiteID = &v
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user team memberships: %w", err)
	}
	return items, nil
}
