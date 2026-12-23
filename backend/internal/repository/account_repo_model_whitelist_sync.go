package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListDueModelWhitelistAutoSyncAccounts returns active API-key accounts that
// opted into model whitelist auto-sync, ordered by their stored next_run_at so
// the earliest due accounts survive the LIMIT. Timestamps are stored as
// RFC3339 UTC strings, which sort chronologically; accounts that never ran sort
// first (empty string).
//
// The SQL only filters candidates; run-state parsing stays in Go so a malformed
// value cannot break the whole scan (the runner treats it as "never ran").
func (r *accountRepository) ListDueModelWhitelistAutoSyncAccounts(ctx context.Context, now time.Time, limit int) ([]service.Account, error) {
	return r.ListDueModelWhitelistAutoSyncAccountsWithDefault(ctx, now, limit, true)
}

// ListDueModelWhitelistAutoSyncAccountsWithDefault returns active main-site
// API-key accounts that are due for model whitelist auto-sync, honoring the
// global default_enabled switch for accounts without an explicit override.
func (r *accountRepository) ListDueModelWhitelistAutoSyncAccountsWithDefault(ctx context.Context, now time.Time, limit int, defaultEnabled bool) ([]service.Account, error) {
	if limit <= 0 {
		return []service.Account{}, nil
	}
	if r.sql == nil {
		return nil, errors.New("account repository SQL executor not configured")
	}

	enabledClause := "COALESCE(extra #>> '{model_whitelist_auto_sync,enabled}', 'true') <> 'false'"
	if !defaultEnabled {
		enabledClause = "extra #>> '{model_whitelist_auto_sync,enabled}' = 'true'"
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT id
		FROM accounts
		WHERE deleted_at IS NULL
			AND status = 'active'
			AND type = 'apikey'
			AND subsite_id IS NULL
			AND `+enabledClause+`
			AND (
				extra #>> '{model_whitelist_auto_sync_state,next_run_at}' IS NULL
				OR extra #>> '{model_whitelist_auto_sync_state,next_run_at}' = ''
				OR extra #>> '{model_whitelist_auto_sync_state,next_run_at}' !~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T'
				OR extra #>> '{model_whitelist_auto_sync_state,next_run_at}' <= $1
			)
		ORDER BY COALESCE(extra #>> '{model_whitelist_auto_sync_state,next_run_at}', '') ASC,
			id ASC
		LIMIT $2
	`, now.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []service.Account{}, nil
	}

	loaded, err := r.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	accounts := make([]service.Account, 0, len(loaded))
	for _, account := range loaded {
		if account == nil {
			continue
		}
		accounts = append(accounts, *account)
	}
	return accounts, nil
}

// UpdateAccountModelMappingCAS replaces credentials.model_mapping only when the
// stored mapping still equals expected. It returns false (no error) when a
// concurrent edit changed the mapping or deleted the account, which the runner
// reports as skipped instead of overwriting somebody else's work.
//
// A single statement is used so the guard and the write cannot interleave. Only
// the model_mapping key is touched: credentials.tokens and every other
// credential stay exactly as they are, so a token refresh racing this job is
// never clobbered.
func (r *accountRepository) UpdateAccountModelMappingCAS(ctx context.Context, account *service.Account, expected, next map[string]string, expectedConfig map[string]any) (bool, error) {
	if r.sql == nil {
		return false, errors.New("account repository SQL executor not configured")
	}
	if account == nil || account.ID <= 0 || account.Credentials == nil {
		return false, errors.New("account snapshot is required for model mapping CAS")
	}
	id := account.ID
	nextPayload, err := json.Marshal(next)
	if err != nil {
		return false, err
	}
	expectedPayload, err := json.Marshal(expected)
	if err != nil {
		return false, err
	}

	expectedConfigPayload, err := json.Marshal(normalizeJSONMap(expectedConfig))
	if err != nil {
		return false, err
	}

	var tx *dbent.Tx
	queryCtx := ctx
	var queryExec sqlExecutor
	var outboxExec sqlExecutor
	commit := false
	if contextTx := dbent.TxFromContext(ctx); contextTx != nil {
		queryExec = contextTx
		outboxExec = contextTx
	} else if r.client != nil {
		var txErr error
		tx, txErr = r.client.Tx(ctx)
		if txErr != nil {
			return false, txErr
		}
		defer func() { _ = tx.Rollback() }()
		queryCtx = dbent.NewTxContext(ctx, tx)
		queryExec = tx
		outboxExec = tx
		commit = true
	} else {
		return false, errors.New("account repository does not support atomic scheduler outbox writes")
	}

	// 总开关关闭（默认）：仅允许对未封存（明文）行做 jsonb_set 并清掉旧密文列。
	// 对已封存行（credentials ? '_sealed'）严禁清 credentials_cipher：明文列不含
	// api_key，直接置 NULL 会永久丢失凭据；必须在 WHERE 兜底排除并 fail-closed 报错。
	cipherColumnClause := ""
	sealedGuardClause := ""
	if !atrest.Enabled() {
		cipherColumnClause = "credentials_cipher = NULL,\n\t\t\t"
		sealedGuardClause = "\n\t\t\tAND NOT (COALESCE(credentials, '{}'::jsonb) ? '" + sealedCredentialsMarker + "')"
	}
	result, err := queryExec.ExecContext(queryCtx, `
		UPDATE accounts
		SET credentials = jsonb_set(COALESCE(credentials, '{}'::jsonb), '{model_mapping}', $1::jsonb, true),
			`+cipherColumnClause+`updated_at = NOW()
		WHERE id = $2
			AND deleted_at IS NULL
			AND status = 'active'
			AND type = 'apikey'
			AND subsite_id IS NULL`+sealedGuardClause+`
			AND COALESCE(credentials -> 'model_mapping', '{}'::jsonb) = $3::jsonb
			AND (
				(extra -> 'model_whitelist_auto_sync' IS NULL AND $4::jsonb IN ('null'::jsonb, '{}'::jsonb))
				OR extra -> 'model_whitelist_auto_sync' = $4::jsonb
			)
			AND COALESCE(extra #>> '{model_whitelist_auto_sync,enabled}', 'true') <> 'false' 
	`, string(nextPayload), id, string(expectedPayload), string(expectedConfigPayload))
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		if !atrest.Enabled() {
			sealed, checkErr := isAccountCredentialsSealed(queryCtx, queryExec, id)
			if checkErr != nil {
				return false, checkErr
			}
			if sealed {
				return false, fmt.Errorf("refusing to update model_mapping on sealed account %d while sealing is disabled: %w", id, atrest.ErrSealingDisabled)
			}
		}
		return false, nil
	}
	// at-rest：model_mapping 属于结构键，jsonb_set 会改明文列；封存行的读取
	// 走密文，因此开启 sealing 时必须同事务刷新，否则下一次读取会把这次同步
	// 「抵消」。总开关关闭时上面已把密文列清成 NULL。
	if atrest.Enabled() {
		if err := refreshAccountCredentialsCipher(queryCtx, queryExec, id, func(credentials map[string]any) {
			credentials["model_mapping"] = next
		}); err != nil {
			return false, err
		}
	}
	if outboxExec != nil {
		if err := enqueueSchedulerOutbox(queryCtx, outboxExec, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			return false, err
		}
	}
	if commit {
		if err := tx.Commit(); err != nil {
			return false, err
		}
		r.syncSchedulerAccountSnapshot(ctx, id)
	}
	return true, nil
}

// ApplyModelWhitelistAutoSyncGlobalDefaults applies the global model whitelist
// auto-sync defaults to existing main-site API-key accounts without altering
// any unrelated JSONB keys. When resetOverrides is true, per-account
// model_whitelist_auto_sync overrides are removed so accounts follow global
// default_enabled and default_interval_hours; in both modes, future non-backoff
// next_run_at deadlines exceeding the new global interval are tightened.
func (r *accountRepository) ApplyModelWhitelistAutoSyncGlobalDefaults(ctx context.Context, now time.Time, defaultHours int, resetOverrides bool) (int64, error) {
	if r.sql == nil {
		return 0, errors.New("account repository SQL executor not configured")
	}
	filterClause := `
		extra ? 'model_whitelist_auto_sync_state'
		AND (
			extra -> 'model_whitelist_auto_sync' IS NULL
			OR extra -> 'model_whitelist_auto_sync' = 'null'::jsonb
			OR COALESCE(extra #>> '{model_whitelist_auto_sync,use_global_default_interval}', 'false') = 'true'
		)
	`
	if resetOverrides {
		filterClause = `(extra ? 'model_whitelist_auto_sync' OR extra ? 'model_whitelist_auto_sync_state')`
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT id, COALESCE(extra, '{}'::jsonb)
		FROM accounts
		WHERE deleted_at IS NULL
			AND type = 'apikey'
			AND subsite_id IS NULL
			AND `+filterClause+`
		ORDER BY id ASC
	`)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		id    int64
		extra map[string]any
	}
	candidates := make([]candidate, 0, 64)
	for rows.Next() {
		var id int64
		var raw []byte
		if scanErr := rows.Scan(&id, &raw); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		extra := map[string]any{}
		if len(raw) > 0 {
			if unmarshalErr := json.Unmarshal(raw, &extra); unmarshalErr != nil {
				continue
			}
		}
		candidates = append(candidates, candidate{id: id, extra: extra})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	var affected int64
	for _, item := range candidates {
		_, hasOverride := item.extra[service.ModelWhitelistAutoSyncExtraKey]
		removeOverride := resetOverrides && hasOverride
		clampedState, stateChanged := service.ClampModelWhitelistAutoSyncStateNextRunAt(
			item.extra[service.ModelWhitelistAutoSyncStateExtraKey],
			defaultHours,
			now,
		)
		if !removeOverride && !stateChanged {
			continue
		}

		expr := "COALESCE(extra, '{}'::jsonb)"
		args := make([]any, 0, 2)
		argIdx := 1
		if removeOverride {
			expr = "(" + expr + ") - '" + service.ModelWhitelistAutoSyncExtraKey + "'"
		}
		if stateChanged {
			stateJSON, marshalErr := json.Marshal(clampedState)
			if marshalErr != nil {
				return affected, marshalErr
			}
			expr = fmt.Sprintf("jsonb_set(%s, '{%s}', $%d::jsonb, true)", expr, service.ModelWhitelistAutoSyncStateExtraKey, argIdx)
			args = append(args, string(stateJSON))
			argIdx++
		}
		args = append(args, item.id)
		res, execErr := r.sql.ExecContext(ctx, fmt.Sprintf(`
			UPDATE accounts
			SET extra = %s, updated_at = NOW()
			WHERE id = $%d AND deleted_at IS NULL AND type = 'apikey' AND subsite_id IS NULL
		`, expr, argIdx), args...)
		if execErr != nil {
			return affected, execErr
		}
		n, _ := res.RowsAffected()
		affected += n
	}
	return affected, nil
}
