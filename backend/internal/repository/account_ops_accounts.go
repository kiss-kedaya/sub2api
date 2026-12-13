package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListAccountOpsSnapshots reads the fields used by monitor grouping, threshold
// checks, and wallet route identity verification (including proxy hydration),
// without loading routing groups. Nil ids means all accounts; an empty, non-nil
// slice means no accounts. Soft-delete and observer visibility filtering are
// applied just as in the full account repository.
func (r *accountRepository) ListAccountOpsSnapshots(ctx context.Context, ids []int64) (accounts []service.Account, err error) {
	if ids != nil && len(ids) == 0 {
		return []service.Account{}, nil
	}
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	applyAccountOwnerScopeSQL(ctx, wb)
	if ids != nil {
		wb.inInt64("id", ids)
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(
		ctx,
		`SELECT id, name, platform, type, credentials, credentials_cipher, proxy_id, extra, session_window_end, status, schedulable FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	accounts = make([]service.Account, 0)
	proxyIDs := make([]int64, 0)
	for rows.Next() {
		var (
			id                int64
			name              string
			platform          string
			accType           string
			credentialsRaw    []byte
			credentialsCipher sql.NullString
			proxyID           sql.NullInt64
			extraRaw          []byte
			sessionWindowEnd  sql.NullTime
			status            string
			schedulable       bool
		)
		if scanErr := rows.Scan(
			&id, &name, &platform, &accType,
			&credentialsRaw, &credentialsCipher, &proxyID,
			&extraRaw, &sessionWindowEnd, &status, &schedulable,
		); scanErr != nil {
			return nil, scanErr
		}
		var rawCreds map[string]any
		if len(credentialsRaw) > 0 && string(credentialsRaw) != "null" {
			if unmarshalErr := json.Unmarshal(credentialsRaw, &rawCreds); unmarshalErr != nil {
				return nil, fmt.Errorf("unmarshal accounts.credentials (id=%d): %w", id, unmarshalErr)
			}
		}
		creds, credErr := accountCredentialsFromStored(id, rawCreds, sqlNullStringPtr(credentialsCipher))
		if credErr != nil {
			return nil, credErr
		}
		var extra map[string]any
		if len(extraRaw) > 0 && string(extraRaw) != "null" {
			if unmarshalErr := json.Unmarshal(extraRaw, &extra); unmarshalErr != nil {
				return nil, fmt.Errorf("unmarshal accounts.extra (id=%d): %w", id, unmarshalErr)
			}
		}
		zero := 0.0
		acc := service.Account{
			ID:               id,
			Name:             name,
			Platform:         platform,
			Type:             accType,
			Credentials:      creds,
			Extra:            copyJSONMap(extra),
			ProxyID:          sqlNullInt64Ptr(proxyID),
			RateMultiplier:   &zero,
			Status:           status,
			Schedulable:      schedulable,
			SessionWindowEnd: sqlNullTimePtr(sessionWindowEnd),
		}
		if acc.ProxyID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyID)
		}
		accounts = append(accounts, acc)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	proxyMap, err := loadProxiesByIDs(ctx, client, proxyIDs)
	if err != nil {
		return nil, err
	}
	for i := range accounts {
		if accounts[i].ProxyID != nil {
			if proxyModel, ok := proxyMap[*accounts[i].ProxyID]; ok && proxyModel != nil {
				copied := *proxyModel
				accounts[i].Proxy = &copied
				if err := service.DecodeManagedProxyCredential(accounts[i].Proxy, r.proxySecretEncryptor); err != nil {
					return nil, err
				}
			}
		}
	}
	return accounts, nil
}
