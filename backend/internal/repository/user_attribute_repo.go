package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// UserAttributeDefinitionRepository implementation
type userAttributeDefinitionRepository struct {
	client *dbent.Client
}

// NewUserAttributeDefinitionRepository creates a new repository instance
func NewUserAttributeDefinitionRepository(client *dbent.Client) service.UserAttributeDefinitionRepository {
	return &userAttributeDefinitionRepository{client: client}
}

const userAttributeDefinitionColumns = `
	id, key, name, description, type, options, required,
	validation, placeholder, display_order, enabled, created_at, updated_at`

func (r *userAttributeDefinitionRepository) Create(ctx context.Context, def *service.UserAttributeDefinition) error {
	optionsJSON, err := json.Marshal(toEntOptions(def.Options))
	if err != nil {
		return err
	}
	validationJSON, err := json.Marshal(toEntValidation(def.Validation))
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	const query = `
		INSERT INTO user_attribute_definitions (
			key, name, description, type, options, required,
			validation, placeholder, display_order, enabled, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, display_order, created_at, updated_at`

	err = scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		def.Key,
		def.Name,
		def.Description,
		string(def.Type),
		string(optionsJSON),
		def.Required,
		string(validationJSON),
		def.Placeholder,
		def.DisplayOrder,
		def.Enabled,
		now,
		now,
	}, &def.ID, &def.DisplayOrder, &def.CreatedAt, &def.UpdatedAt)
	if err != nil {
		return translatePersistenceError(err, nil, service.ErrAttributeKeyExists)
	}
	return nil
}

func (r *userAttributeDefinitionRepository) GetByID(ctx context.Context, id int64) (*service.UserAttributeDefinition, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+userAttributeDefinitionColumns+` FROM user_attribute_definitions WHERE id = $1 AND deleted_at IS NULL`,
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
		return nil, translatePersistenceError(sql.ErrNoRows, service.ErrAttributeDefinitionNotFound, nil)
	}
	def, err := scanUserAttributeDefinition(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &def, nil
}

func (r *userAttributeDefinitionRepository) GetByKey(ctx context.Context, key string) (*service.UserAttributeDefinition, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+userAttributeDefinitionColumns+` FROM user_attribute_definitions WHERE key = $1 AND deleted_at IS NULL`,
		key,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, translatePersistenceError(sql.ErrNoRows, service.ErrAttributeDefinitionNotFound, nil)
	}
	def, err := scanUserAttributeDefinition(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &def, nil
}

func (r *userAttributeDefinitionRepository) Update(ctx context.Context, def *service.UserAttributeDefinition) error {
	optionsJSON, err := json.Marshal(toEntOptions(def.Options))
	if err != nil {
		return err
	}
	validationJSON, err := json.Marshal(toEntValidation(def.Validation))
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	const query = `
		UPDATE user_attribute_definitions
		SET name = $2,
		    description = $3,
		    type = $4,
		    options = $5,
		    required = $6,
		    validation = $7,
		    placeholder = $8,
		    display_order = $9,
		    enabled = $10,
		    updated_at = $11
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING updated_at`

	err = scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		def.ID,
		def.Name,
		def.Description,
		string(def.Type),
		string(optionsJSON),
		def.Required,
		string(validationJSON),
		def.Placeholder,
		def.DisplayOrder,
		def.Enabled,
		now,
	}, &def.UpdatedAt)
	if err != nil {
		return translatePersistenceError(err, service.ErrAttributeDefinitionNotFound, service.ErrAttributeKeyExists)
	}
	return nil
}

func (r *userAttributeDefinitionRepository) Delete(ctx context.Context, id int64) error {
	now := time.Now().UTC()
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE user_attribute_definitions SET deleted_at = $2, updated_at = $2 WHERE id = $1 AND deleted_at IS NULL`,
		id, now,
	)
	return translatePersistenceError(err, service.ErrAttributeDefinitionNotFound, nil)
}

func (r *userAttributeDefinitionRepository) List(ctx context.Context, enabledOnly bool) ([]service.UserAttributeDefinition, error) {
	query := `SELECT ` + userAttributeDefinitionColumns + ` FROM user_attribute_definitions WHERE deleted_at IS NULL`
	if enabledOnly {
		query += ` AND enabled = TRUE`
	}
	query += ` ORDER BY display_order ASC`

	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]service.UserAttributeDefinition, 0)
	for rows.Next() {
		def, err := scanUserAttributeDefinition(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, def)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *userAttributeDefinitionRepository) UpdateDisplayOrders(ctx context.Context, orders map[int64]int) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	txClient := tx.Client()
	for id, order := range orders {
		res, err := txClient.ExecContext(
			ctx,
			`UPDATE user_attribute_definitions SET display_order = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL`,
			id, order, now,
		)
		if err != nil {
			return translatePersistenceError(err, service.ErrAttributeDefinitionNotFound, nil)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return translatePersistenceError(sql.ErrNoRows, service.ErrAttributeDefinitionNotFound, nil)
		}
	}

	return tx.Commit()
}

func (r *userAttributeDefinitionRepository) ExistsByKey(ctx context.Context, key string) (bool, error) {
	var exists bool
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT EXISTS(SELECT 1 FROM user_attribute_definitions WHERE key = $1 AND deleted_at IS NULL)`,
		[]any{key},
		&exists,
	)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// UserAttributeValueRepository implementation
type userAttributeValueRepository struct {
	client *dbent.Client
}

// NewUserAttributeValueRepository creates a new repository instance
func NewUserAttributeValueRepository(client *dbent.Client) service.UserAttributeValueRepository {
	return &userAttributeValueRepository{client: client}
}

func (r *userAttributeValueRepository) GetByUserID(ctx context.Context, userID int64) ([]service.UserAttributeValue, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT id, user_id, attribute_id, value, created_at, updated_at FROM user_attribute_values WHERE user_id = $1`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]service.UserAttributeValue, 0)
	for rows.Next() {
		var (
			item  service.UserAttributeValue
			value sql.NullString
		)
		if err := rows.Scan(&item.ID, &item.UserID, &item.AttributeID, &value, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if value.Valid {
			item.Value = value.String
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *userAttributeValueRepository) GetByUserIDs(ctx context.Context, userIDs []int64) ([]service.UserAttributeValue, error) {
	if len(userIDs) == 0 {
		return []service.UserAttributeValue{}, nil
	}

	args := make([]any, 0, len(userIDs))
	for _, id := range userIDs {
		args = append(args, id)
	}
	query := fmt.Sprintf(
		`SELECT id, user_id, attribute_id, value, created_at, updated_at FROM user_attribute_values WHERE user_id IN (%s)`,
		sqlPlaceholders(1, len(userIDs)),
	)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]service.UserAttributeValue, 0)
	for rows.Next() {
		var (
			item  service.UserAttributeValue
			value sql.NullString
		)
		if err := rows.Scan(&item.ID, &item.UserID, &item.AttributeID, &value, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if value.Valid {
			item.Value = value.String
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *userAttributeValueRepository) UpsertBatch(ctx context.Context, userID int64, inputs []service.UpdateUserAttributeInput) error {
	if len(inputs) == 0 {
		return nil
	}

	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	txClient := tx.Client()
	const query = `
		INSERT INTO user_attribute_values (user_id, attribute_id, value, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (user_id, attribute_id)
		DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`
	for _, input := range inputs {
		if _, err := txClient.ExecContext(ctx, query, userID, input.AttributeID, input.Value, now); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (r *userAttributeValueRepository) DeleteByAttributeID(ctx context.Context, attributeID int64) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM user_attribute_values WHERE attribute_id = $1`,
		attributeID,
	)
	return err
}

func (r *userAttributeValueRepository) DeleteByUserID(ctx context.Context, userID int64) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM user_attribute_values WHERE user_id = $1`,
		userID,
	)
	return err
}

func scanUserAttributeDefinition(rows *sql.Rows) (service.UserAttributeDefinition, error) {
	var (
		def           service.UserAttributeDefinition
		desc          sql.NullString
		attrType      string
		optionsRaw    []byte
		validationRaw []byte
		placeholder   sql.NullString
	)
	if err := rows.Scan(
		&def.ID,
		&def.Key,
		&def.Name,
		&desc,
		&attrType,
		&optionsRaw,
		&def.Required,
		&validationRaw,
		&placeholder,
		&def.DisplayOrder,
		&def.Enabled,
		&def.CreatedAt,
		&def.UpdatedAt,
	); err != nil {
		return service.UserAttributeDefinition{}, err
	}
	if desc.Valid {
		def.Description = desc.String
	}
	def.Type = service.UserAttributeType(attrType)
	if placeholder.Valid {
		def.Placeholder = placeholder.String
	}

	var optsMap []map[string]any
	if len(optionsRaw) > 0 && string(optionsRaw) != "null" {
		if err := json.Unmarshal(optionsRaw, &optsMap); err != nil {
			return service.UserAttributeDefinition{}, err
		}
	}
	def.Options = toServiceOptions(optsMap)

	var valMap map[string]any
	if len(validationRaw) > 0 && string(validationRaw) != "null" {
		if err := json.Unmarshal(validationRaw, &valMap); err != nil {
			return service.UserAttributeDefinition{}, err
		}
	}
	def.Validation = toServiceValidation(valMap)
	return def, nil
}

// Type conversion helpers (map types <-> service types)
func toEntOptions(opts []service.UserAttributeOption) []map[string]any {
	if opts == nil {
		return []map[string]any{}
	}
	result := make([]map[string]any, len(opts))
	for i, o := range opts {
		result[i] = map[string]any{"value": o.Value, "label": o.Label}
	}
	return result
}

func toServiceOptions(opts []map[string]any) []service.UserAttributeOption {
	if opts == nil {
		return []service.UserAttributeOption{}
	}
	result := make([]service.UserAttributeOption, len(opts))
	for i, o := range opts {
		result[i] = service.UserAttributeOption{
			Value: getString(o, "value"),
			Label: getString(o, "label"),
		}
	}
	return result
}

func toEntValidation(v service.UserAttributeValidation) map[string]any {
	result := map[string]any{}
	if v.MinLength != nil {
		result["min_length"] = *v.MinLength
	}
	if v.MaxLength != nil {
		result["max_length"] = *v.MaxLength
	}
	if v.Min != nil {
		result["min"] = *v.Min
	}
	if v.Max != nil {
		result["max"] = *v.Max
	}
	if v.Pattern != nil {
		result["pattern"] = *v.Pattern
	}
	if v.Message != nil {
		result["message"] = *v.Message
	}
	return result
}

func toServiceValidation(v map[string]any) service.UserAttributeValidation {
	result := service.UserAttributeValidation{}
	if val := getInt(v, "min_length"); val != nil {
		result.MinLength = val
	}
	if val := getInt(v, "max_length"); val != nil {
		result.MaxLength = val
	}
	if val := getInt(v, "min"); val != nil {
		result.Min = val
	}
	if val := getInt(v, "max"); val != nil {
		result.Max = val
	}
	if val := getStringPtr(v, "pattern"); val != nil {
		result.Pattern = val
	}
	if val := getStringPtr(v, "message"); val != nil {
		result.Message = val
	}
	return result
}

// Helper functions for type conversion
func getString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func getStringPtr(m map[string]any, key string) *string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return &s
		}
	}
	return nil
}

func getInt(m map[string]any, key string) *int {
	if v, ok := m[key]; ok {
		switch n := v.(type) {
		case int:
			return &n
		case int64:
			i := int(n)
			return &i
		case float64:
			i := int(n)
			return &i
		}
	}
	return nil
}
