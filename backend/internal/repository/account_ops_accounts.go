package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
	wb.add("subsite_id IS NULL")
	applyAccountOwnerScopeSQL(ctx, wb)
	if ids != nil {
		wb.inInt64("id", ids)
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(
		ctx,
		`SELECT id, name, platform, type, credentials, credentials_cipher, proxy_id, subsite_id, extra, session_window_end, status, schedulable FROM accounts`+wb.whereSQL(),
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
			subsiteID         sql.NullInt64
			extraRaw          []byte
			sessionWindowEnd  sql.NullTime
			status            string
			schedulable       bool
		)
		if scanErr := rows.Scan(
			&id, &name, &platform, &accType,
			&credentialsRaw, &credentialsCipher, &proxyID, &subsiteID,
			&extraRaw, &sessionWindowEnd, &status, &schedulable,
		); scanErr != nil {
			return nil, scanErr
		}
		// Defense in depth: main-site AccountOps must never load subsite self-operated accounts.
		if subsiteID.Valid {
			continue
		}
		creds, credErr := accountCredentialsFromRawBytes(id, credentialsRaw, sqlNullStringPtr(credentialsCipher))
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
			Extra:            extra,
			ProxyID:          sqlNullInt64Ptr(proxyID),
			SubsiteID:        sqlNullInt64Ptr(subsiteID),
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
			if proxyModel, ok := proxyMap[*accounts[i].ProxyID]; ok && proxyModel != nil && service.ProxySubsiteIDEqual(accounts[i].SubsiteID, proxyModel.SubsiteID) {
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

// ListUpstreamAlertPeers loads a lightweight, bounded projection of active API-key
// accounts sharing the same tenant scope and canonical upstream host, without
// decrypting credentials or loading proxies/groups, for consolidated #1365 alerts.
func (r *accountRepository) ListUpstreamAlertPeers(ctx context.Context, subsiteID *int64, upstreamHost string, limit int) (accounts []service.Account, err error) {
	normalizedHost := service.NormalizeAccountUpstreamHostDisplay(upstreamHost)
	if normalizedHost == "" {
		return []service.Account{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.eq("status", service.StatusActive)
	wb.eq("type", service.AccountTypeAPIKey)
	if subsiteID == nil {
		wb.add("subsite_id IS NULL")
	} else {
		wb.eq("subsite_id", *subsiteID)
	}
	hostExpr := accountUpstreamHostNormalizedSQLExpr("credentials", "extra")
	hostArg := wb.arg(normalizedHost)
	wb.add("((" + hostExpr + ") = " + hostArg + " OR LOWER(BTRIM(COALESCE(extra ->> 'upstream_billing_site', ''))) = " + hostArg + ")")

	client := clientFromContext(ctx, r.client)
	limitArg := wb.arg(limit)
	rows, err := client.QueryContext(
		ctx,
		`SELECT id, name, platform, type, status, subsite_id, extra FROM accounts`+wb.whereSQL()+` ORDER BY id ASC LIMIT `+limitArg,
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

	accounts = make([]service.Account, 0, 8)
	for rows.Next() {
		var (
			id       int64
			name     string
			platform string
			accType  string
			status   string
			subID    sql.NullInt64
			extraRaw []byte
		)
		if scanErr := rows.Scan(&id, &name, &platform, &accType, &status, &subID, &extraRaw); scanErr != nil {
			return nil, scanErr
		}
		var extra map[string]any
		if len(extraRaw) > 0 && string(extraRaw) != "null" {
			if unmarshalErr := json.Unmarshal(extraRaw, &extra); unmarshalErr != nil {
				return nil, fmt.Errorf("unmarshal accounts.extra (id=%d): %w", id, unmarshalErr)
			}
		}
		accounts = append(accounts, service.Account{
			ID:           id,
			Name:         strings.TrimSpace(name),
			Platform:     platform,
			Type:         accType,
			Status:       status,
			SubsiteID:    sqlNullInt64Ptr(subID),
			UpstreamHost: normalizedHost,
			Extra:        extra,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return accounts, nil
}
