package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type errorPassthroughRepository struct {
	client *ent.Client
}

// NewErrorPassthroughRepository 创建错误透传规则仓库
func NewErrorPassthroughRepository(client *ent.Client) service.ErrorPassthroughRepository {
	return &errorPassthroughRepository{client: client}
}

const errorPassthroughRuleColumns = `
	id, name, enabled, priority, error_codes, keywords, match_mode,
	platforms, passthrough_code, response_code, passthrough_body,
	custom_message, skip_monitoring, description, created_at, updated_at`

// List 获取所有规则
func (r *errorPassthroughRepository) List(ctx context.Context) ([]*model.ErrorPassthroughRule, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+errorPassthroughRuleColumns+` FROM error_passthrough_rules ORDER BY priority ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]*model.ErrorPassthroughRule, 0)
	for rows.Next() {
		rule, scanErr := scanErrorPassthroughRule(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetByID 根据 ID 获取规则
func (r *errorPassthroughRepository) GetByID(ctx context.Context, id int64) (*model.ErrorPassthroughRule, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+errorPassthroughRuleColumns+` FROM error_passthrough_rules WHERE id = $1`,
		id,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	rule, err := scanErrorPassthroughRule(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rule, nil
}

// Create 创建规则
func (r *errorPassthroughRepository) Create(ctx context.Context, rule *model.ErrorPassthroughRule) (*model.ErrorPassthroughRule, error) {
	args, err := errorPassthroughRuleWriteArgs(rule)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	args = append(args, now, now)

	const query = `
		INSERT INTO error_passthrough_rules (
			name, enabled, priority, error_codes, keywords, match_mode,
			platforms, passthrough_code, response_code, passthrough_body,
			custom_message, skip_monitoring, description, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING ` + errorPassthroughRuleColumns

	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	created, err := scanErrorPassthroughRule(rows)
	if err != nil {
		return nil, err
	}
	return created, rows.Err()
}

// Update 更新规则
func (r *errorPassthroughRepository) Update(ctx context.Context, rule *model.ErrorPassthroughRule) (*model.ErrorPassthroughRule, error) {
	writeArgs, err := errorPassthroughRuleWriteArgs(rule)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	args := make([]any, 0, len(writeArgs)+2)
	args = append(args, rule.ID)
	args = append(args, writeArgs...)
	args = append(args, now)

	const query = `
		UPDATE error_passthrough_rules
		SET name = $2,
		    enabled = $3,
		    priority = $4,
		    error_codes = $5,
		    keywords = $6,
		    match_mode = $7,
		    platforms = $8,
		    passthrough_code = $9,
		    response_code = $10,
		    passthrough_body = $11,
		    custom_message = $12,
		    skip_monitoring = $13,
		    description = $14,
		    updated_at = $15
		WHERE id = $1
		RETURNING ` + errorPassthroughRuleColumns

	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	updated, err := scanErrorPassthroughRule(rows)
	if err != nil {
		return nil, err
	}
	return updated, rows.Err()
}

// Delete 删除规则
func (r *errorPassthroughRepository) Delete(ctx context.Context, id int64) error {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM error_passthrough_rules WHERE id = $1`,
		id,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("error_passthrough_rule not found")
	}
	return nil
}

func errorPassthroughRuleWriteArgs(rule *model.ErrorPassthroughRule) ([]any, error) {
	var errorCodes any
	if len(rule.ErrorCodes) > 0 {
		b, err := json.Marshal(rule.ErrorCodes)
		if err != nil {
			return nil, err
		}
		errorCodes = string(b)
	}
	var keywords any
	if len(rule.Keywords) > 0 {
		b, err := json.Marshal(rule.Keywords)
		if err != nil {
			return nil, err
		}
		keywords = string(b)
	}
	var platforms any
	if len(rule.Platforms) > 0 {
		b, err := json.Marshal(rule.Platforms)
		if err != nil {
			return nil, err
		}
		platforms = string(b)
	}
	var responseCode any
	if rule.ResponseCode != nil {
		responseCode = *rule.ResponseCode
	}
	var customMessage any
	if rule.CustomMessage != nil {
		customMessage = *rule.CustomMessage
	}
	var description any
	if rule.Description != nil {
		description = *rule.Description
	}
	return []any{
		rule.Name,
		rule.Enabled,
		rule.Priority,
		errorCodes,
		keywords,
		rule.MatchMode,
		platforms,
		rule.PassthroughCode,
		responseCode,
		rule.PassthroughBody,
		customMessage,
		rule.SkipMonitoring,
		description,
	}, nil
}

func scanErrorPassthroughRule(rows *sql.Rows) (*model.ErrorPassthroughRule, error) {
	var (
		rule                         model.ErrorPassthroughRule
		errorCodesRaw, kwRaw, pltRaw []byte
		responseCode                 sql.NullInt64
		customMessage, description   sql.NullString
	)
	if err := rows.Scan(
		&rule.ID,
		&rule.Name,
		&rule.Enabled,
		&rule.Priority,
		&errorCodesRaw,
		&kwRaw,
		&rule.MatchMode,
		&pltRaw,
		&rule.PassthroughCode,
		&responseCode,
		&rule.PassthroughBody,
		&customMessage,
		&rule.SkipMonitoring,
		&description,
		&rule.CreatedAt,
		&rule.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if responseCode.Valid {
		v := int(responseCode.Int64)
		rule.ResponseCode = &v
	}
	if customMessage.Valid {
		v := customMessage.String
		rule.CustomMessage = &v
	}
	if description.Valid {
		v := description.String
		rule.Description = &v
	}

	rule.ErrorCodes = []int{}
	if len(errorCodesRaw) > 0 && string(errorCodesRaw) != "null" {
		if err := json.Unmarshal(errorCodesRaw, &rule.ErrorCodes); err != nil {
			return nil, err
		}
		if rule.ErrorCodes == nil {
			rule.ErrorCodes = []int{}
		}
	}
	rule.Keywords = []string{}
	if len(kwRaw) > 0 && string(kwRaw) != "null" {
		if err := json.Unmarshal(kwRaw, &rule.Keywords); err != nil {
			return nil, err
		}
		if rule.Keywords == nil {
			rule.Keywords = []string{}
		}
	}
	rule.Platforms = []string{}
	if len(pltRaw) > 0 && string(pltRaw) != "null" {
		if err := json.Unmarshal(pltRaw, &rule.Platforms); err != nil {
			return nil, err
		}
		if rule.Platforms == nil {
			rule.Platforms = []string{}
		}
	}
	return &rule, nil
}
