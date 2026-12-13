package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/internal/service"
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

func accountHasAnyGroupPredicate() dbpredicate.Account {
	return dbpredicate.Account(func(s *entsql.Selector) {
		ag := entsql.Table("account_groups").As("ag")
		sub := entsql.Dialect(s.Dialect()).
			Select().
			SelectExpr(entsql.Expr("1")).
			From(ag).
			Where(entsql.ColumnsEQ(ag.C("account_id"), s.C(dbaccount.FieldID)))
		s.Where(entsql.Exists(sub))
	})
}

func accountHasGroupInPredicate(groupIDs ...int64) dbpredicate.Account {
	return dbpredicate.Account(func(s *entsql.Selector) {
		ag := entsql.Table("account_groups").As("ag")
		vals := make([]any, len(groupIDs))
		for i, id := range groupIDs {
			vals[i] = id
		}
		sub := entsql.Dialect(s.Dialect()).
			Select().
			SelectExpr(entsql.Expr("1")).
			From(ag).
			Where(entsql.And(
				entsql.ColumnsEQ(ag.C("account_id"), s.C(dbaccount.FieldID)),
				entsql.In(ag.C("group_id"), vals...),
			))
		s.Where(entsql.Exists(sub))
	})
}

func accountHasSubsiteGroupPredicate(subsiteID, groupID int64) dbpredicate.Account {
	return dbpredicate.Account(func(s *entsql.Selector) {
		ag := entsql.Table("account_groups").As("ag")
		g := entsql.Table("groups").As("g")
		conds := []*entsql.Predicate{
			entsql.ColumnsEQ(ag.C("account_id"), s.C(dbaccount.FieldID)),
			entsql.EQ(g.C("subsite_id"), subsiteID),
			entsql.IsNull(g.C("deleted_at")),
		}
		if groupID > 0 {
			conds = append(conds, entsql.EQ(ag.C("group_id"), groupID))
		}
		sub := entsql.Dialect(s.Dialect()).
			Select().
			SelectExpr(entsql.Expr("1")).
			From(ag).
			Join(g).On(ag.C("group_id"), g.C("id")).
			Where(entsql.And(conds...))
		s.Where(entsql.Exists(sub))
	})
}

func groupHasAccountPredicate(accountID int64) dbpredicate.Group {
	return dbpredicate.Group(func(s *entsql.Selector) {
		ag := entsql.Table("account_groups").As("ag")
		a := entsql.Table("accounts").As("a")
		sub := entsql.Dialect(s.Dialect()).
			Select().
			SelectExpr(entsql.Expr("1")).
			From(ag).
			Join(a).On(ag.C("account_id"), a.C("id")).
			Where(entsql.And(
				entsql.ColumnsEQ(ag.C("group_id"), s.C(dbgroup.FieldID)),
				entsql.EQ(ag.C("account_id"), accountID),
				entsql.IsNull(a.C("deleted_at")),
			))
		s.Where(entsql.Exists(sub))
	})
}
