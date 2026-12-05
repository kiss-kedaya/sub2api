package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *opsRepository) ListRequestDetails(ctx context.Context, filter *service.OpsRequestDetailFilter) ([]*service.OpsRequestDetail, int64, error) {
	if r == nil || r.db == nil {
		return nil, 0, fmt.Errorf("nil ops repository")
	}
	return r.listRequestDetailsWithMode(ctx, filter, canParallelizeWave6SQLDB(r.db))
}

func (r *opsRepository) listRequestDetailsWithMode(ctx context.Context, filter *service.OpsRequestDetailFilter, parallel bool) ([]*service.OpsRequestDetail, int64, error) {
	if r == nil || r.db == nil {
		return nil, 0, fmt.Errorf("nil ops repository")
	}

	page, pageSize, startTime, endTime := filter.Normalize()
	offset := (page - 1) * pageSize

	sort := "ORDER BY created_at DESC, request_id DESC, error_id DESC NULLS LAST"
	if filter != nil {
		switch strings.TrimSpace(strings.ToLower(filter.Sort)) {
		case "", "created_at_desc":
			// default
		case "duration_desc":
			sort = "ORDER BY duration_ms DESC NULLS LAST, created_at DESC, request_id DESC, error_id DESC NULLS LAST"
		case "ttft_desc":
			sort = "ORDER BY first_token_ms DESC NULLS LAST, created_at DESC, request_id DESC, error_id DESC NULLS LAST"
		default:
			return nil, 0, fmt.Errorf("invalid sort")
		}
	}

	kindFilter := ""
	platformFilter := ""
	args := make([]any, 0, 24)

	// Placeholders $1/$2 reserved for time window inside each branch.
	args = append(args, startTime.UTC(), endTime.UTC())

	ulConds := []string{"ul.created_at >= $1", "ul.created_at < $2"}
	errConds := []string{"o.created_at >= $1", "o.created_at < $2", "COALESCE(o.status_code, 0) >= 400"}

	if filter != nil {
		if kind := strings.TrimSpace(strings.ToLower(filter.Kind)); kind != "" && kind != "all" {
			if kind != string(service.OpsRequestKindSuccess) && kind != string(service.OpsRequestKindError) {
				return nil, 0, fmt.Errorf("invalid kind")
			}
			kindFilter = kind
		}

		if platform := strings.TrimSpace(strings.ToLower(filter.Platform)); platform != "" {
			platformFilter = platform
			pos := len(args) + 1
			args = append(args, platform)
			ulConds = append(ulConds, fmt.Sprintf("COALESCE(NULLIF(g.platform, ''), NULLIF(a.platform, ''), '') = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("COALESCE(NULLIF(o.platform, ''), NULLIF(g.platform, ''), NULLIF(a.platform, ''), '') = $%d", pos))
		}
		if filter.GroupID != nil && *filter.GroupID > 0 {
			pos := len(args) + 1
			args = append(args, *filter.GroupID)
			ulConds = append(ulConds, fmt.Sprintf("ul.group_id = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.group_id = $%d", pos))
		}

		if filter.UserID != nil && *filter.UserID > 0 {
			pos := len(args) + 1
			args = append(args, *filter.UserID)
			ulConds = append(ulConds, fmt.Sprintf("ul.user_id = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.user_id = $%d", pos))
		}
		if filter.APIKeyID != nil && *filter.APIKeyID > 0 {
			pos := len(args) + 1
			args = append(args, *filter.APIKeyID)
			ulConds = append(ulConds, fmt.Sprintf("ul.api_key_id = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.api_key_id = $%d", pos))
		}
		if filter.AccountID != nil && *filter.AccountID > 0 {
			pos := len(args) + 1
			args = append(args, *filter.AccountID)
			ulConds = append(ulConds, fmt.Sprintf("ul.account_id = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.account_id = $%d", pos))
		}

		if model := strings.TrimSpace(filter.Model); model != "" {
			pos := len(args) + 1
			args = append(args, model)
			ulConds = append(ulConds, fmt.Sprintf("ul.model = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.model = $%d", pos))
		}
		if requestID := strings.TrimSpace(filter.RequestID); requestID != "" {
			pos := len(args) + 1
			args = append(args, requestID)
			ulConds = append(ulConds, fmt.Sprintf("ul.request_id = $%d", pos))
			errConds = append(errConds, fmt.Sprintf("COALESCE(NULLIF(o.request_id,''), NULLIF(o.client_request_id,''), '') = $%d", pos))
		}
		if q := strings.TrimSpace(filter.Query); q != "" {
			like := "%" + escapeLikePattern(strings.ToLower(q)) + "%"
			pos := len(args) + 1
			args = append(args, like)
			ulConds = append(ulConds, fmt.Sprintf("(LOWER(COALESCE(ul.request_id,'')) LIKE $%d OR LOWER(COALESCE(ul.model,'')) LIKE $%d)", pos, pos))
			errConds = append(errConds, fmt.Sprintf("(LOWER(COALESCE(NULLIF(o.request_id,''), NULLIF(o.client_request_id,''), '')) LIKE $%d OR LOWER(COALESCE(o.model,'')) LIKE $%d OR LOWER(COALESCE(o.error_message,'')) LIKE $%d)", pos, pos, pos))
		}

		if filter.MinDurationMs != nil {
			pos := len(args) + 1
			args = append(args, *filter.MinDurationMs)
			ulConds = append(ulConds, fmt.Sprintf("ul.duration_ms >= $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.duration_ms >= $%d", pos))
		}
		if filter.MaxDurationMs != nil {
			pos := len(args) + 1
			args = append(args, *filter.MaxDurationMs)
			ulConds = append(ulConds, fmt.Sprintf("ul.duration_ms <= $%d", pos))
			errConds = append(errConds, fmt.Sprintf("o.duration_ms <= $%d", pos))
		}
	}

	includeSuccess := kindFilter == "" || kindFilter == string(service.OpsRequestKindSuccess)
	includeError := kindFilter == "" || kindFilter == string(service.OpsRequestKindError)
	ulWhere := "WHERE " + strings.Join(ulConds, " AND ")
	errWhere := "WHERE " + strings.Join(errConds, " AND ")

	// Omit groups/accounts JOINs during COUNT when platform is not filtered.
	countJoinsSuccess := ""
	countJoinsError := ""
	if platformFilter != "" {
		countJoinsSuccess = "\n  LEFT JOIN groups g ON g.id = ul.group_id\n  LEFT JOIN accounts a ON a.id = ul.account_id"
		countJoinsError = "\n  LEFT JOIN groups g ON g.id = o.group_id\n  LEFT JOIN accounts a ON a.id = o.account_id"
	}
	countBranches := make([]string, 0, 2)
	if includeSuccess {
		countBranches = append(countBranches, "SELECT 1 FROM usage_logs ul"+countJoinsSuccess+"\n  "+ulWhere)
	}
	if includeError {
		countBranches = append(countBranches, "SELECT 1 FROM ops_error_logs o"+countJoinsError+"\n  "+errWhere)
	}
	countCap := boundedListCountLimit(offset, pageSize)
	countArgs := append(append([]any{}, args...), countCap)
	countQuery := fmt.Sprintf("WITH combined AS (\n  %s\n) SELECT COUNT(1) FROM (SELECT 1 FROM combined LIMIT $%d) _c",
		strings.Join(countBranches, "\n\n  UNION ALL\n\n  "), len(countArgs))

	listBranches := make([]string, 0, 2)
	if includeSuccess {
		listBranches = append(listBranches, `  SELECT
    'success'::TEXT AS kind,
    ul.created_at AS created_at,
    ul.request_id AS request_id,
    COALESCE(NULLIF(g.platform, ''), NULLIF(a.platform, ''), '') AS platform,
    ul.model AS model,
    ul.duration_ms AS duration_ms,
    ul.first_token_ms AS first_token_ms,
    NULL::INT AS status_code,
    NULL::BIGINT AS error_id,
    NULL::TEXT AS phase,
    NULL::TEXT AS severity,
    NULL::TEXT AS message,
    ul.user_id AS user_id,
    ul.api_key_id AS api_key_id,
    ul.account_id AS account_id,
    ul.group_id AS group_id,
    ul.stream AS stream
  FROM usage_logs ul
  LEFT JOIN groups g ON g.id = ul.group_id
  LEFT JOIN accounts a ON a.id = ul.account_id
  `+ulWhere)
	}
	if includeError {
		listBranches = append(listBranches, `  SELECT
    'error'::TEXT AS kind,
    o.created_at AS created_at,
    COALESCE(NULLIF(o.request_id,''), NULLIF(o.client_request_id,''), '') AS request_id,
    COALESCE(NULLIF(o.platform, ''), NULLIF(g.platform, ''), NULLIF(a.platform, ''), '') AS platform,
    o.model AS model,
    o.duration_ms AS duration_ms,
    o.time_to_first_token_ms AS first_token_ms,
    o.status_code AS status_code,
    o.id AS error_id,
    o.error_phase AS phase,
    o.severity AS severity,
    o.error_message AS message,
    o.user_id AS user_id,
    o.api_key_id AS api_key_id,
    o.account_id AS account_id,
    o.group_id AS group_id,
    o.stream AS stream
  FROM ops_error_logs o
  LEFT JOIN groups g ON g.id = o.group_id
  LEFT JOIN accounts a ON a.id = o.account_id
  `+errWhere)
	}
	cte := "WITH combined AS (\n" + strings.Join(listBranches, "\n\n  UNION ALL\n\n") + "\n)\n"

	listQuery := fmt.Sprintf(`
%s
SELECT
  kind,
  created_at,
  request_id,
  platform,
  model,
  duration_ms,
  first_token_ms,
  status_code,
  error_id,
  phase,
  severity,
  message,
  user_id,
  api_key_id,
  account_id,
  group_id,
  stream
FROM combined
%s
LIMIT $%d OFFSET $%d
`, cte, sort, len(args)+1, len(args)+2)

	listArgs := append(append([]any{}, args...), pageSize, offset)

	toIntPtr := func(v sql.NullInt64) *int {
		if !v.Valid {
			return nil
		}
		i := int(v.Int64)
		return &i
	}
	toInt64Ptr := func(v sql.NullInt64) *int64 {
		if !v.Valid {
			return nil
		}
		i := v.Int64
		return &i
	}

	var (
		total int64
		out   []*service.OpsRequestDetail
	)
	if err := runWave6Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			if err := r.db.QueryRowContext(taskCtx, countQuery, countArgs...).Scan(&total); err != nil {
				if err == sql.ErrNoRows {
					total = 0
					return nil
				}
				return err
			}
			return nil
		},
		func(taskCtx context.Context) error {
			rows, err := r.db.QueryContext(taskCtx, listQuery, listArgs...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()

			items := make([]*service.OpsRequestDetail, 0, pageSize)
			for rows.Next() {
				var (
					kind      string
					createdAt time.Time
					requestID sql.NullString
					platform  sql.NullString
					model     sql.NullString

					durationMs   sql.NullInt64
					firstTokenMs sql.NullInt64
					statusCode   sql.NullInt64
					errorID      sql.NullInt64

					phase    sql.NullString
					severity sql.NullString
					message  sql.NullString

					userID    sql.NullInt64
					apiKeyID  sql.NullInt64
					accountID sql.NullInt64
					groupID   sql.NullInt64

					stream bool
				)

				if err := rows.Scan(
					&kind,
					&createdAt,
					&requestID,
					&platform,
					&model,
					&durationMs,
					&firstTokenMs,
					&statusCode,
					&errorID,
					&phase,
					&severity,
					&message,
					&userID,
					&apiKeyID,
					&accountID,
					&groupID,
					&stream,
				); err != nil {
					return err
				}

				item := &service.OpsRequestDetail{
					Kind:      service.OpsRequestKind(kind),
					CreatedAt: createdAt,
					RequestID: strings.TrimSpace(requestID.String),
					Platform:  strings.TrimSpace(platform.String),
					Model:     strings.TrimSpace(model.String),

					DurationMs:   toIntPtr(durationMs),
					FirstTokenMs: toIntPtr(firstTokenMs),
					StatusCode:   toIntPtr(statusCode),
					ErrorID:      toInt64Ptr(errorID),
					Phase:        phase.String,
					Severity:     severity.String,
					Message:      message.String,

					UserID:    toInt64Ptr(userID),
					APIKeyID:  toInt64Ptr(apiKeyID),
					AccountID: toInt64Ptr(accountID),
					GroupID:   toInt64Ptr(groupID),

					Stream: stream,
				}

				if item.Platform == "" {
					item.Platform = "unknown"
				}

				items = append(items, item)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			out = items
			return nil
		},
	); err != nil {
		return nil, 0, err
	}

	return out, total, nil
}
