package repository

import (
	"context"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListAccountOpsSnapshots reads the fields used by monitor grouping, threshold
// checks, and wallet route identity verification (including proxy hydration),
// without loading routing groups. Nil ids means all accounts; an empty, non-nil
// slice means no accounts. Ent retains soft-delete and observer visibility
// filtering, just as the full account repository does.
func (r *accountRepository) ListAccountOpsSnapshots(ctx context.Context, ids []int64) ([]service.Account, error) {
	if ids != nil && len(ids) == 0 {
		return []service.Account{}, nil
	}
	query := r.applyAccountOwnerScope(ctx, r.client.Account.Query().Where(dbaccount.DeletedAtIsNil()))
	if ids != nil {
		query = query.Where(dbaccount.IDIn(ids...))
	}
	rows, err := query.Select(dbaccount.FieldID, dbaccount.FieldName,
		dbaccount.FieldPlatform, dbaccount.FieldType, dbaccount.FieldCredentials,
		dbaccount.FieldCredentialsCipher, dbaccount.FieldProxyID,
		dbaccount.FieldExtra, dbaccount.FieldSessionWindowEnd,
		dbaccount.FieldStatus, dbaccount.FieldSchedulable).All(ctx)
	if err != nil {
		return nil, err
	}
	proxyIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.ProxyID != nil {
			proxyIDs = append(proxyIDs, *row.ProxyID)
		}
	}
	proxyMap, err := loadProxiesByIDs(ctx, clientFromContext(ctx, r.client), proxyIDs)
	if err != nil {
		return nil, err
	}

	accounts := make([]service.Account, 0, len(rows))
	for _, row := range rows {
		account, convErr := accountEntityToService(row)
		if convErr != nil {
			return nil, convErr
		}
		if account == nil {
			continue
		}
		if row.ProxyID != nil {
			if proxyModel, ok := proxyMap[*row.ProxyID]; ok && proxyModel != nil {
				copied := *proxyModel
				account.Proxy = &copied
				if err := service.DecodeManagedProxyCredential(account.Proxy, r.proxySecretEncryptor); err != nil {
					return nil, err
				}
			}
		}
		accounts = append(accounts, *account)
	}
	return accounts, nil
}
