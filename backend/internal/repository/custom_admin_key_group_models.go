package repository

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *groupRepository) ScopedAdminUpdateGroupModels(ctx context.Context, id int64, cfg service.GroupModelAllowlist) (*service.Group, error) {
	p := adminaccess.FromContext(ctx)
	if p == nil {
		return nil, infraerrors.Forbidden("SCOPED_GROUP_MODELS_FORBIDDEN", "缺少受限身份")
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txctx := dbent.NewTxContext(ctx, tx)

	selectQuery := `SELECT id, name, platform, model_allowlist FROM groups WHERE id = $1 AND deleted_at IS NULL`
	if isEntPostgresClient(r.client) {
		selectQuery += ` FOR UPDATE`
	}
	var (
		rowID         int64
		rowName       string
		rowPlatform   string
		modelAllowRaw []byte
	)
	if err = scanSingleRow(txctx, tx.Client(), selectQuery, []any{id}, &rowID, &rowName, &rowPlatform, &modelAllowRaw); err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if !p.Policy.AllowsGroupConfig("groups.models.write", rowID, rowPlatform) {
		return nil, infraerrors.NotFound("SCOPED_GROUP_NOT_FOUND", "分组不存在")
	}
	allowlistJSON, err := marshalJSONString(service.DomainGroupModelAllowlist(cfg), "groups.model_allowlist")
	if err != nil {
		return nil, err
	}
	// 只写这一个业务字段，避免完整分组 Update 覆盖并发变化或修改费率等敏感配置。
	if _, err = tx.Client().ExecContext(
		txctx,
		`UPDATE groups SET model_allowlist = $1, updated_at = $2 WHERE id = $3 AND deleted_at IS NULL`,
		allowlistJSON,
		time.Now(),
		id,
	); err != nil {
		return nil, err
	}
	if err = enqueueSchedulerOutbox(txctx, tx.Client(), service.SchedulerOutboxEventGroupChanged, nil, &id, nil); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &service.Group{ID: rowID, Name: rowName, Platform: rowPlatform, ModelAllowlist: cfg}, nil
}

// ScopedAdminListGroupModels 在数据库内过滤范围，分页和总数均只包含已授权分组。
func (r *groupRepository) ScopedAdminListGroupModels(ctx context.Context, params pagination.PaginationParams, all bool, platform, status, search string) ([]service.Group, int64, error) {
	p := adminaccess.FromContext(ctx)
	if p == nil {
		return nil, 0, infraerrors.Forbidden("SCOPED_GROUP_MODELS_FORBIDDEN", "缺少受限身份")
	}
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")

	alternatives := make([]string, 0)
	for _, rule := range p.Policy.RulesFor("groups.models.read") {
		terms := []string{"id > 0"}
		if !rule.AllGroups {
			if len(rule.GroupIDs) == 0 {
				continue
			}
			start := len(wb.args) + 1
			for _, gid := range rule.GroupIDs {
				wb.args = append(wb.args, gid)
			}
			terms = append(terms, "id IN ("+sqlPlaceholders(start, len(rule.GroupIDs))+")")
		}
		if len(rule.Platforms) > 0 {
			start := len(wb.args) + 1
			for _, plat := range rule.Platforms {
				wb.args = append(wb.args, plat)
			}
			terms = append(terms, "platform IN ("+sqlPlaceholders(start, len(rule.Platforms))+")")
		}
		alternatives = append(alternatives, "("+strings.Join(terms, " AND ")+")")
	}
	if len(alternatives) == 0 {
		return []service.Group{}, 0, nil
	}
	wb.add("(" + strings.Join(alternatives, " OR ") + ")")
	if platform != "" {
		wb.eq("platform", platform)
	}
	if status != "" {
		wb.eq("status", status)
	}
	if search != "" {
		wb.add(sqlContainsFoldExpr("name", wb.arg(sqlLikeContainsPattern(search))))
	}

	client := clientFromContext(ctx, r.client)
	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM groups`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, 0, err
	}

	listQuery := `SELECT id, name, platform, model_allowlist FROM groups` + wb.whereSQL() + ` ORDER BY id ASC`
	listArgs := append([]any{}, wb.args...)
	if !all {
		listArgs = append(listArgs, params.Limit(), params.Offset())
		listQuery += ` LIMIT ` + "$" + itoa(len(listArgs)-1) + ` OFFSET ` + "$" + itoa(len(listArgs))
	}
	rows, err := client.QueryContext(ctx, listQuery, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]service.Group, 0)
	for rows.Next() {
		var (
			rowID         int64
			rowName       string
			rowPlatform   string
			modelAllowRaw []byte
		)
		if scanErr := rows.Scan(&rowID, &rowName, &rowPlatform, &modelAllowRaw); scanErr != nil {
			return nil, 0, scanErr
		}
		var domAllowlist domain.GroupModelAllowlist
		if len(modelAllowRaw) > 0 && string(modelAllowRaw) != "null" {
			if unmarshalErr := json.Unmarshal(modelAllowRaw, &domAllowlist); unmarshalErr != nil {
				return nil, 0, unmarshalErr
			}
		}
		result = append(result, service.Group{
			ID:             rowID,
			Name:           rowName,
			Platform:       rowPlatform,
			ModelAllowlist: service.GroupModelAllowlistFromDomain(domAllowlist),
		})
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	return result, total, nil
}
