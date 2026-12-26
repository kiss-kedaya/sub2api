package service

import (
	"context"
	"time"
)

// The PostgreSQL repository can read monitor snapshots in one query without
// hydrating routing groups and proxies. Other repositories retain their existing
// lookup behavior, including per-account failures.
type accountOpsSnapshotReader interface {
	ListAccountOpsSnapshots(context.Context, []int64) ([]Account, error)
}

func isMainSiteAccountOpsAccount(a *Account) bool {
	return a != nil && a.SubsiteID == nil
}

func filterMainSiteAccountOpsAccounts(accounts []Account) []Account {
	if len(accounts) == 0 {
		return accounts
	}
	out := make([]Account, 0, len(accounts))
	for i := range accounts {
		if isMainSiteAccountOpsAccount(&accounts[i]) {
			out = append(out, accounts[i])
		}
	}
	return out
}

func (s *AccountOpsService) listAccountOpsAccounts(ctx context.Context) ([]Account, error) {
	var (
		accounts []Account
		err      error
	)
	if reader, ok := s.accounts.(accountOpsSnapshotReader); ok {
		accounts, err = reader.ListAccountOpsSnapshots(ctx, nil)
	} else {
		accounts, err = s.accounts.ListAllWithFilters(ctx, "", "", "", "", 0, "")
	}
	if err != nil {
		return nil, err
	}
	return filterMainSiteAccountOpsAccounts(accounts), nil
}

func (s *AccountOpsService) loadThresholdAccounts(ctx context.Context, ids []int64) map[int64]accountOpsThresholdMember {
	members := make(map[int64]accountOpsThresholdMember, len(ids))
	if len(ids) == 0 {
		return members
	}
	timeout := s.thresholdLookupTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if reader, ok := s.accounts.(accountOpsSnapshotReader); ok {
		query, cancel := context.WithTimeout(ctx, timeout)
		accounts, err := reader.ListAccountOpsSnapshots(query, ids)
		cancel()
		for _, id := range ids {
			lookupErr := err
			if lookupErr == nil {
				lookupErr = ErrAccountNotFound
			}
			members[id] = accountOpsThresholdMember{id: id, lookupErr: lookupErr}
		}
		// A failed batch is unknown even if a reader also returns partial data.
		if err == nil {
			for i := range accounts {
				account := &accounts[i]
				if !isMainSiteAccountOpsAccount(account) {
					continue
				}
				members[account.ID] = accountOpsThresholdMember{id: account.ID, account: account}
			}
		}
		return members
	}
	for _, id := range ids {
		query, cancel := context.WithTimeout(ctx, timeout)
		account, err := s.accounts.GetByID(query, id)
		cancel()
		if err == nil && !isMainSiteAccountOpsAccount(account) {
			members[id] = accountOpsThresholdMember{id: id, lookupErr: ErrAccountNotFound}
			continue
		}
		members[id] = accountOpsThresholdMember{id: id, account: account, lookupErr: err}
	}
	return members
}
