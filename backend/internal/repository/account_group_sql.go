package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

const accountGroupInsertBatchSize = 500

func insertAccountGroups(ctx context.Context, exec sqlExecutor, rows []service.AccountGroup) error {
	if len(rows) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for start := 0; start < len(rows); start += accountGroupInsertBatchSize {
		end := start + accountGroupInsertBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[start:end]
		var sb strings.Builder
		_, _ = sb.WriteString(`INSERT INTO account_groups (account_id, group_id, priority, created_at) VALUES `)
		args := make([]any, 0, len(chunk)*4)
		for i, ag := range chunk {
			if i > 0 {
				_ = sb.WriteByte(',')
			}
			base := i*4 + 1
			_, _ = fmt.Fprintf(&sb, "($%d,$%d,$%d,$%d)", base, base+1, base+2, base+3)
			createdAt := ag.CreatedAt
			if createdAt.IsZero() {
				createdAt = now
			}
			args = append(args, ag.AccountID, ag.GroupID, ag.Priority, createdAt)
		}
		if _, err := exec.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

func deleteAccountGroupsByAccountID(ctx context.Context, exec sqlExecutor, accountID int64) error {
	_, err := exec.ExecContext(ctx, `DELETE FROM account_groups WHERE account_id = $1`, accountID)
	return err
}

func deleteAccountGroupsByGroupID(ctx context.Context, exec sqlExecutor, groupID int64) error {
	_, err := exec.ExecContext(ctx, `DELETE FROM account_groups WHERE group_id = $1`, groupID)
	return err
}

func listAccountGroupsByGroupID(ctx context.Context, q sqlQueryer, groupID int64) (out []service.AccountGroup, err error) {
	rows, err := q.QueryContext(
		ctx,
		`SELECT account_id, group_id, priority, created_at FROM account_groups WHERE group_id = $1 ORDER BY priority ASC, account_id ASC`,
		groupID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]service.AccountGroup, 0)
	for rows.Next() {
		var ag service.AccountGroup
		if scanErr := rows.Scan(&ag.AccountID, &ag.GroupID, &ag.Priority, &ag.CreatedAt); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, ag)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func listAccountGroupsByAccountIDs(ctx context.Context, q sqlQueryer, accountIDs []int64) (out []service.AccountGroup, err error) {
	if len(accountIDs) == 0 {
		return []service.AccountGroup{}, nil
	}
	args := make([]any, len(accountIDs))
	for i, id := range accountIDs {
		args[i] = id
	}
	rows, err := q.QueryContext(
		ctx,
		`SELECT account_id, group_id, priority, created_at FROM account_groups WHERE account_id IN (`+sqlPlaceholders(1, len(accountIDs))+`) ORDER BY account_id ASC, priority ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]service.AccountGroup, 0)
	for rows.Next() {
		var ag service.AccountGroup
		if scanErr := rows.Scan(&ag.AccountID, &ag.GroupID, &ag.Priority, &ag.CreatedAt); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, ag)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// listLiveAccountGroupsByAccountIDs fetches account_groups rows whose target
// group is not soft-deleted without loading the 83-column groups payload.
func listLiveAccountGroupsByAccountIDs(ctx context.Context, client *dbent.Client, accountIDs []int64) (out []service.AccountGroup, err error) {
	uniqueIDs := uniquePositiveInt64s(accountIDs)
	if len(uniqueIDs) == 0 {
		return []service.AccountGroup{}, nil
	}
	sd := softDeleteClause(ctx, "g.")
	out = make([]service.AccountGroup, 0, len(uniqueIDs))

	if isEntPostgresClient(client) {
		query := `SELECT ag.account_id, ag.group_id, ag.priority, ag.created_at
			FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id`
		if sd != "" {
			query += ` AND ` + sd
		}
		query += ` WHERE ag.account_id = ANY($1) ORDER BY ag.account_id ASC, ag.priority ASC`
		rows, qErr := client.QueryContext(ctx, query, pq.Array(uniqueIDs))
		if qErr != nil {
			return nil, qErr
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}()
		for rows.Next() {
			var ag service.AccountGroup
			if scanErr := rows.Scan(&ag.AccountID, &ag.GroupID, &ag.Priority, &ag.CreatedAt); scanErr != nil {
				return nil, scanErr
			}
			out = append(out, ag)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return nil, rowsErr
		}
		return out, nil
	}

	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		query := `SELECT ag.account_id, ag.group_id, ag.priority, ag.created_at
			FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id`
		if sd != "" {
			query += ` AND ` + sd
		}
		query += ` WHERE ag.account_id IN (` + sqlPlaceholders(1, len(chunk)) + `) ORDER BY ag.account_id ASC, ag.priority ASC`
		rows, qErr := client.QueryContext(ctx, query, args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var ag service.AccountGroup
			if scanErr := rows.Scan(&ag.AccountID, &ag.GroupID, &ag.Priority, &ag.CreatedAt); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			out = append(out, ag)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}

// listOpsAccountGroupsBriefByAccountIDs fetches account_groups joined with only
// (g.id, g.name, g.platform) for non-deleted groups, serving Ops concurrency stats
// without decoding the 83-column/8-JSONB groups schema or loading proxies.
func listOpsAccountGroupsBriefByAccountIDs(
	ctx context.Context,
	client *dbent.Client,
	accountIDs []int64,
) (map[int64][]*service.Group, map[int64][]int64, map[int64][]service.AccountGroup, error) {
	groupsByAccount := make(map[int64][]*service.Group)
	groupIDsByAccount := make(map[int64][]int64)
	accountGroupsByAccount := make(map[int64][]service.AccountGroup)

	uniqueIDs := uniquePositiveInt64s(accountIDs)
	if len(uniqueIDs) == 0 {
		return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, nil
	}
	sd := softDeleteClause(ctx, "g.")
	sharedGroups := make(map[int64]*service.Group)

	scanRows := func(rows interface {
		Next() bool
		Scan(dest ...any) error
		Err() error
		Close() error
	}) error {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				ag            service.AccountGroup
				groupName     string
				groupPlatform string
			)
			if scanErr := rows.Scan(&ag.AccountID, &ag.GroupID, &ag.Priority, &ag.CreatedAt, &groupName, &groupPlatform); scanErr != nil {
				return scanErr
			}
			grp, ok := sharedGroups[ag.GroupID]
			if !ok {
				grp = &service.Group{
					ID:             ag.GroupID,
					Name:           groupName,
					Platform:       groupPlatform,
					Hydrated:       true,
					DailyResetMode: service.DailyResetModeCalendar,
				}
				sharedGroups[ag.GroupID] = grp
			}
			ag.Group = grp
			accountGroupsByAccount[ag.AccountID] = append(accountGroupsByAccount[ag.AccountID], ag)
			groupIDsByAccount[ag.AccountID] = append(groupIDsByAccount[ag.AccountID], ag.GroupID)
			groupsByAccount[ag.AccountID] = append(groupsByAccount[ag.AccountID], grp)
		}
		return rows.Err()
	}

	if isEntPostgresClient(client) {
		query := `SELECT ag.account_id, ag.group_id, ag.priority, ag.created_at, g.name, g.platform
			FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id`
		if sd != "" {
			query += ` AND ` + sd
		}
		query += ` WHERE ag.account_id = ANY($1) ORDER BY ag.account_id ASC, ag.priority ASC`
		rows, err := client.QueryContext(ctx, query, pq.Array(uniqueIDs))
		if err != nil {
			return nil, nil, nil, err
		}
		if err := scanRows(rows); err != nil {
			return nil, nil, nil, err
		}
		return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, nil
	}

	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		query := `SELECT ag.account_id, ag.group_id, ag.priority, ag.created_at, g.name, g.platform
			FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id`
		if sd != "" {
			query += ` AND ` + sd
		}
		query += ` WHERE ag.account_id IN (` + sqlPlaceholders(1, len(chunk)) + `) ORDER BY ag.account_id ASC, ag.priority ASC`
		rows, err := client.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := scanRows(rows); err != nil {
			return nil, nil, nil, err
		}
	}
	return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, nil
}

func accountHasAnyGroupSQL(accountIDCol string) string {
	return `EXISTS (SELECT 1 FROM account_groups ag WHERE ag.account_id = ` + accountIDCol + `)`
}

func accountHasGroupInSQL(wb *sqlCondBuilder, accountIDCol string, groupIDs ...int64) string {
	if len(groupIDs) == 0 {
		return "1 = 0"
	}
	start := len(wb.args) + 1
	for _, id := range groupIDs {
		wb.args = append(wb.args, id)
	}
	return `EXISTS (SELECT 1 FROM account_groups ag WHERE ag.account_id = ` + accountIDCol + ` AND ag.group_id IN (` + sqlPlaceholders(start, len(groupIDs)) + `))`
}

func accountHasSubsiteGroupSQL(wb *sqlCondBuilder, accountIDCol string, subsiteID, groupID int64) string {
	pSub := wb.arg(subsiteID)
	cond := `ag.account_id = ` + accountIDCol + ` AND g.subsite_id = ` + pSub + ` AND g.deleted_at IS NULL`
	if groupID > 0 {
		cond += ` AND ag.group_id = ` + wb.arg(groupID)
	}
	return `EXISTS (SELECT 1 FROM account_groups ag JOIN groups g ON ag.group_id = g.id WHERE ` + cond + `)`
}

func groupHasAccountSQL(wb *sqlCondBuilder, groupIDCol string, accountID int64) string {
	pAcc := wb.arg(accountID)
	return `EXISTS (SELECT 1 FROM account_groups ag JOIN accounts a ON ag.account_id = a.id WHERE ag.group_id = ` + groupIDCol + ` AND ag.account_id = ` + pAcc + ` AND a.deleted_at IS NULL)`
}
