package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *accountRepository) ScopedAdminList(ctx context.Context, p pagination.PaginationParams, platform, kind, status, search string) ([]service.Account, int64, error) {
	principal := adminaccess.FromContext(ctx)
	if principal == nil {
		return nil, 0, fmt.Errorf("缺少受限身份")
	}
	wb := r.accountListFilteredBuilder(ctx, platform, kind, status, search, 0, "")
	scopeClause, hasScope := scopedAdminAccountClauseSQL(wb, principal.Policy, "accounts.read")
	if !hasScope {
		return []service.Account{}, 0, nil
	}
	wb.add(scopeClause)

	client := clientFromContext(ctx, r.client)
	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM accounts`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, 0, err
	}
	// SQL 只投影模型映射子字段，不加载 Token、API Key、接入地址或其他凭证。
	listArgs := append([]any{}, wb.args...)
	listArgs = append(listArgs, p.Limit(), p.Offset())
	modelMappingExpr := `credentials->'model_mapping'`
	if !isEntPostgresClient(r.client) {
		modelMappingExpr = `json_extract(credentials, '$.model_mapping')`
	}
	rows, err := client.QueryContext(
		ctx,
		`SELECT id, name, notes, platform, type, status, schedulable, concurrency, priority, `+modelMappingExpr+` AS model_mapping FROM accounts`+
			wb.whereSQL()+
			` ORDER BY id ASC LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)),
		listArgs...,
	)
	if err != nil {
		return nil, 0, err
	}

	type scopedRow struct {
		ID           int64
		Name         string
		Notes        *string
		Platform     string
		Type         string
		Status       string
		Schedulable  bool
		Concurrency  int
		Priority     int
		ModelMapping []byte
	}
	var scanned []scopedRow
	for rows.Next() {
		var (
			row   scopedRow
			notes sql.NullString
		)
		if scanErr := rows.Scan(
			&row.ID, &row.Name, &notes, &row.Platform, &row.Type,
			&row.Status, &row.Schedulable, &row.Concurrency, &row.Priority, &row.ModelMapping,
		); scanErr != nil {
			_ = rows.Close()
			return nil, 0, scanErr
		}
		row.Notes = sqlNullStringPtr(notes)
		scanned = append(scanned, row)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return nil, 0, err
	}
	if err = rows.Close(); err != nil {
		return nil, 0, err
	}

	accounts := make([]service.Account, 0, len(scanned))
	for _, row := range scanned {
		groups, e := r.loadAccountGroupIDs(ctx, row.ID)
		if e != nil {
			return nil, 0, e
		}
		var rawMapping map[string]any
		mapping := map[string]string{}
		if len(row.ModelMapping) > 0 && json.Unmarshal(row.ModelMapping, &rawMapping) == nil {
			for source, target := range rawMapping {
				if value, ok := target.(string); ok {
					mapping[source] = value
				}
			}
		}
		var credentials map[string]any
		if len(mapping) > 0 {
			credentials = map[string]any{"model_mapping": mapping}
		}
		accounts = append(accounts, service.Account{
			ID:          row.ID,
			Name:        row.Name,
			Notes:       row.Notes,
			Platform:    row.Platform,
			Type:        row.Type,
			Status:      row.Status,
			Schedulable: row.Schedulable,
			Concurrency: row.Concurrency,
			Priority:    row.Priority,
			GroupIDs:    groups,
			Credentials: credentials,
		})
	}
	return accounts, total, nil
}

// ScopedAdminCommitted 提交后按实际操作删除或更新缓存，避免对已删除账户读取快照。
func (r *accountRepository) ScopedAdminCommitted(ctx context.Context, id int64, deleted bool) {
	if deleted {
		r.deleteSchedulerAccountSnapshot(ctx, id)
		return
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
}

// scopedAdminBindGroups 只增删变化的关联，保留现有关联的优先级和创建时间。
// 调用者已在受限事务内验权并合并不可操作的分组，不得回退到全量重建。
func (r *accountRepository) scopedAdminBindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	if dbent.TxFromContext(ctx) == nil {
		return fmt.Errorf("受限分组写入需要数据库事务")
	}
	existing, err := r.loadAccountGroupIDs(ctx, accountID)
	if err != nil {
		return err
	}
	added, removed := []int64{}, []int64{}
	for _, id := range groupIDs {
		if !slices.Contains(existing, id) && !slices.Contains(added, id) {
			added = append(added, id)
		}
	}
	for _, id := range existing {
		if !slices.Contains(groupIDs, id) {
			removed = append(removed, id)
		}
	}
	if len(added) == 0 && len(removed) == 0 {
		return nil
	}
	if err := lockLiveGroups(ctx, r.client, added); err != nil {
		return err
	}
	client := clientFromContext(ctx, r.client)
	if len(removed) > 0 {
		delArgs := make([]any, 0, len(removed)+1)
		delArgs = append(delArgs, accountID)
		for _, id := range removed {
			delArgs = append(delArgs, id)
		}
		if _, err := client.ExecContext(
			ctx,
			`DELETE FROM account_groups WHERE account_id = $1 AND group_id IN (`+sqlPlaceholders(2, len(removed))+`)`,
			delArgs...,
		); err != nil {
			return err
		}
	}
	if len(added) > 0 {
		toInsert := make([]service.AccountGroup, 0, len(added))
		for _, id := range added {
			toInsert = append(toInsert, service.AccountGroup{
				AccountID: accountID,
				GroupID:   id,
				Priority:  slices.Index(groupIDs, id) + 1,
			})
		}
		if err := insertAccountGroups(ctx, client, toInsert); err != nil {
			return err
		}
	}
	return enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, buildSchedulerGroupPayload(mergeGroupIDs(existing, groupIDs)))
}

// scopedAdminAccountClauseSQL 保证读取和导入候选查询使用相同的范围语义。
func scopedAdminAccountClauseSQL(wb *sqlCondBuilder, policy adminaccess.Policy, permission string) (string, bool) {
	alternatives := make([]string, 0)
	for _, rule := range policy.RulesFor(permission) {
		if len(rule.AccountTypes) == 0 {
			continue
		}
		typeStart := len(wb.args) + 1
		for _, t := range rule.AccountTypes {
			wb.args = append(wb.args, t)
		}
		terms := []string{"type IN (" + sqlPlaceholders(typeStart, len(rule.AccountTypes)) + ")"}
		if len(rule.Platforms) > 0 {
			platStart := len(wb.args) + 1
			for _, plat := range rule.Platforms {
				wb.args = append(wb.args, plat)
			}
			terms = append(terms, "platform IN ("+sqlPlaceholders(platStart, len(rule.Platforms))+")")
		}
		if rule.AllGroups && !rule.IncludeUngrouped {
			terms = append(terms, accountHasAnyGroupSQL("accounts.id"))
		}
		if !rule.AllGroups {
			groups := make([]string, 0, 2)
			if len(rule.GroupIDs) > 0 {
				groups = append(groups, accountHasGroupInSQL(wb, "accounts.id", rule.GroupIDs...))
			}
			if rule.IncludeUngrouped {
				groups = append(groups, "NOT "+accountHasAnyGroupSQL("accounts.id"))
			}
			if len(groups) == 0 {
				continue
			}
			terms = append(terms, "("+strings.Join(groups, " OR ")+")")
		}
		alternatives = append(alternatives, "("+strings.Join(terms, " AND ")+")")
	}
	if len(alternatives) == 0 {
		return "", false
	}
	return "(" + strings.Join(alternatives, " OR ") + ")", true
}

type scopedCodexMatcher struct {
	expr string
	args []any
}

// ScopedAdminCodexCandidates 按导入身份逐级匹配，最多返回一个候选的身份字段。
// 不向应用加载其他账户的凭证；真正合并凭证仍在写事务锁内进行。
func (r *accountRepository) ScopedAdminCodexCandidates(ctx context.Context, identity service.ScopedCodexIdentity) ([]service.Account, error) {
	principal := adminaccess.FromContext(ctx)
	if principal == nil {
		return nil, fmt.Errorf("缺少受限身份")
	}
	baseWB := r.accountListFilteredBuilder(ctx, service.PlatformOpenAI, service.AccountTypeOAuth, "", "", 0, "")
	scopeClause, hasScope := scopedAdminAccountClauseSQL(baseWB, principal.Policy, "accounts.credentials")
	if !hasScope {
		return []service.Account{}, nil
	}
	baseWB.add(scopeClause)

	client := clientFromContext(ctx, r.client)
	for _, matcher := range scopedCodexIdentityMatchers(identity) {
		wb := baseWB.clone()
		parts := strings.Split(matcher.expr, "?")
		clauseParts := make([]string, 0, len(parts)*2)
		for i, part := range parts {
			clauseParts = append(clauseParts, part)
			if i < len(matcher.args) {
				clauseParts = append(clauseParts, wb.arg(matcher.args[i]))
			}
		}
		wb.add("(" + strings.Join(clauseParts, "") + ")")

		query := `SELECT id, jsonb_build_object('chatgpt_account_id', "accounts"."credentials"->'chatgpt_account_id', 'chatgpt_user_id', "accounts"."credentials"->'chatgpt_user_id', 'email', "accounts"."credentials"->'email', 'access_token', "accounts"."credentials"->'access_token', 'credentials_cipher', COALESCE("accounts"."credentials_cipher", '')) AS credentials FROM accounts` + wb.whereSQL() + ` ORDER BY id DESC LIMIT 1`
		var (
			rowID    int64
			credsRaw []byte
		)
		err := scanSingleRow(ctx, client, query, wb.args, &rowID, &credsRaw)
		if err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return nil, err
		}
		var projected map[string]any
		if err := json.Unmarshal(credsRaw, &projected); err != nil {
			return nil, err
		}
		ciphertext, _ := projected["credentials_cipher"].(string)
		delete(projected, "credentials_cipher")
		if strings.TrimSpace(ciphertext) != "" {
			// at-rest 封存行：access_token 已从明文列删除，用密文副本还原
			// 同样的身份字段，保持导入匹配语义不变。
			decrypted, decErr := decryptCredentialsCipher(ciphertext)
			if decErr != nil {
				return nil, decErr
			}
			for key := range projected {
				projected[key] = decrypted[key]
			}
		}
		return []service.Account{{ID: rowID, Credentials: projected}}, nil
	}
	return []service.Account{}, nil
}

// 与导入器的 account_user / user / email / access / account 优先级保持一致。
// account 回退必须排除明确属于其他用户的账户；仅 access token 和 Agent Identity 各有独立匹配规则。
func scopedCodexIdentityMatchers(identity service.ScopedCodexIdentity) []scopedCodexMatcher {
	accountID, userID := strings.TrimSpace(identity.AccountID), strings.TrimSpace(identity.UserID)
	email, token := strings.ToLower(strings.TrimSpace(identity.Email)), strings.TrimSpace(identity.AccessToken)
	// 与 Go strings.TrimSpace 的 Unicode 空白集合一致，兼容旧凭证中的首尾空白。
	const whitespace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
	field := func(key string) string {
		// 字段名均为下方固定常量；非法 JSON 类型按导入器规则视为空值。
		raw := `"accounts"."credentials"->'` + key + `'`
		value := `"accounts"."credentials"->>'` + key + `'`
		// 旧 JSON 数值经 Go 解码为 float64：保留同样的精度，展开指数并去掉尾随小数零。
		number := "trim_scale(((" + value + ")::double precision)::text::numeric)::text"
		return "btrim(CASE jsonb_typeof(" + raw + ") WHEN 'string' THEN " + value + " WHEN 'number' THEN " + number + " ELSE '' END, '" + whitespace + "')"
	}
	a, u, e, access := field("chatgpt_account_id"), field("chatgpt_user_id"), field("email"), field("access_token")
	match := func(expr string, args ...any) scopedCodexMatcher {
		return scopedCodexMatcher{expr: expr, args: args}
	}
	matchers := []scopedCodexMatcher{}
	if !identity.AgentIdentity && !identity.AccessTokenOnly {
		switch {
		case accountID != "" && userID != "":
			matchers = append(matchers, match(a+" = ? AND "+u+" = ?", accountID, userID))
		case userID != "":
			matchers = append(matchers, match(a+" = '' AND "+u+" = ?", userID))
		case accountID == "" && email != "":
			matchers = append(matchers, match(a+" = '' AND "+u+" = '' AND lower("+e+") = ?", email))
		}
	}
	if !identity.AgentIdentity && token != "" {
		// 历史明支行按明文 access_token 匹配；at-rest 封存行按不可逆身份摘要匹配。
		matchers = append(matchers, match(
			"("+access+" = ? OR COALESCE(\"accounts\".\"credentials\"->>'_id_access_token', '') = ?)",
			token, SealedIdentityDigest("access_token", token)))
	}
	if accountID != "" && (identity.AgentIdentity || !identity.AccessTokenOnly) {
		if userID == "" {
			matchers = append(matchers, match(a+" = ?", accountID))
		} else {
			matchers = append(matchers, match(a+" = ? AND ("+u+" = '' OR "+u+" = ?)", accountID, userID))
		}
	}
	return matchers
}
