//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type mapProxyRepoStub struct {
	*proxyRepoStub
	proxies     map[int64]*Proxy
	nextID      int64
	createCalls int
	updateCalls int
}

func newMapProxyRepoStub(initial ...*Proxy) *mapProxyRepoStub {
	m := make(map[int64]*Proxy, len(initial))
	var maxID int64 = 100
	for _, p := range initial {
		cp := *p
		m[cp.ID] = &cp
		if cp.ID >= maxID {
			maxID = cp.ID + 1
		}
	}
	return &mapProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxies: m, nextID: maxID}
}

func (r *mapProxyRepoStub) GetByID(_ context.Context, id int64) (*Proxy, error) {
	p, ok := r.proxies[id]
	if !ok {
		return nil, ErrProxyNotFound
	}
	cp := *p
	return &cp, nil
}

func (r *mapProxyRepoStub) Create(_ context.Context, p *Proxy) error {
	r.createCalls++
	if p.ID == 0 {
		p.ID = r.nextID
		r.nextID++
	}
	cp := *p
	r.proxies[cp.ID] = &cp
	return nil
}

func (r *mapProxyRepoStub) Update(_ context.Context, p *Proxy) error {
	r.updateCalls++
	cp := *p
	r.proxies[cp.ID] = &cp
	return nil
}

func TestAdminProxy_BackupProxyValidationAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	subsiteID := int64(55)
	mainA := &Proxy{ID: 1, Name: "main-a", Protocol: "http", Host: "a.example", Port: 8080, Status: StatusActive, FallbackMode: FallbackModeNone}
	mainB := &Proxy{ID: 2, Name: "main-b", Protocol: "http", Host: "b.example", Port: 8080, Status: StatusActive, FallbackMode: FallbackModeNone}
	subProxy := &Proxy{ID: 3, Name: "sub-p", Protocol: "http", Host: "sub.example", Port: 8080, Status: StatusActive, SubsiteID: &subsiteID}

	t.Run("CreateProxy rejects subsite backup, missing backup, and non-positive ID", func(t *testing.T) {
		repo := newMapProxyRepoStub(mainA, mainB, subProxy)
		svc := &adminServiceImpl{proxyRepo: repo}

		for _, badID := range []int64{0, -5, 999, subProxy.ID} {
			id := badID
			_, err := svc.CreateProxy(ctx, &CreateProxyInput{
				Name:          "new-p",
				Protocol:      "http",
				Host:          "new.example",
				Port:          8080,
				FallbackMode:  FallbackModeProxy,
				BackupProxyID: &id,
			})
			require.ErrorIs(t, err, ErrProxyNotFound, "backup_proxy_id=%d must be rejected", badID)
		}
		require.Zero(t, repo.createCalls)

		validID := mainB.ID
		created, err := svc.CreateProxy(ctx, &CreateProxyInput{
			Name:          "new-ok",
			Protocol:      "http",
			Host:          "ok.example",
			Port:          8080,
			FallbackMode:  FallbackModeProxy,
			BackupProxyID: &validID,
		})
		require.NoError(t, err)
		require.NotNil(t, created.BackupProxyID)
		require.Equal(t, mainB.ID, *created.BackupProxyID)
		require.Equal(t, 1, repo.createCalls)
	})

	t.Run("UpdateProxy rejects assigning subsite or missing backup and self backup", func(t *testing.T) {
		repo := newMapProxyRepoStub(mainA, mainB, subProxy)
		svc := &adminServiceImpl{proxyRepo: repo}

		for _, badID := range []int64{0, 999, subProxy.ID} {
			id := badID
			_, err := svc.UpdateProxy(ctx, mainA.ID, &UpdateProxyInput{
				FallbackMode:  FallbackModeProxy,
				BackupProxyID: &id,
			})
			require.ErrorIs(t, err, ErrProxyNotFound, "backup_proxy_id=%d must be rejected", badID)
		}
		selfID := mainA.ID
		_, err := svc.UpdateProxy(ctx, mainA.ID, &UpdateProxyInput{
			FallbackMode:  FallbackModeProxy,
			BackupProxyID: &selfID,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "itself")
		require.Zero(t, repo.updateCalls)

		validID := mainB.ID
		updated, err := svc.UpdateProxy(ctx, mainA.ID, &UpdateProxyInput{
			FallbackMode:  FallbackModeProxy,
			BackupProxyID: &validID,
		})
		require.NoError(t, err)
		require.NotNil(t, updated.BackupProxyID)
		require.Equal(t, mainB.ID, *updated.BackupProxyID)
		require.Equal(t, 1, repo.updateCalls)
	})

	t.Run("UpdateProxy preserves compatibility when existing row BackupProxyID is unchanged or cleared", func(t *testing.T) {
		legacyMissingBackupID := int64(888)
		legacyRow := &Proxy{
			ID:            10,
			Name:          "legacy",
			Protocol:      "http",
			Host:          "legacy.example",
			Port:          8080,
			Status:        StatusActive,
			FallbackMode:  FallbackModeProxy,
			BackupProxyID: &legacyMissingBackupID,
		}
		repo := newMapProxyRepoStub(legacyRow, mainB)
		svc := &adminServiceImpl{proxyRepo: repo}

		// 1. Omitted BackupProxyID while editing name keeps unchanged legacy BackupProxyID.
		got, err := svc.UpdateProxy(ctx, legacyRow.ID, &UpdateProxyInput{Name: "legacy-renamed"})
		require.NoError(t, err)
		require.NotNil(t, got.BackupProxyID)
		require.Equal(t, legacyMissingBackupID, *got.BackupProxyID)

		// 2. Re-sending identical BackupProxyID while editing status stays allowed.
		sameID := legacyMissingBackupID
		got, err = svc.UpdateProxy(ctx, legacyRow.ID, &UpdateProxyInput{
			Status:        "inactive",
			BackupProxyID: &sameID,
		})
		require.NoError(t, err)
		require.Equal(t, "inactive", got.Status)

		// 3. Clearing BackupProxyID with fallback_mode=none succeeds.
		got, err = svc.UpdateProxy(ctx, legacyRow.ID, &UpdateProxyInput{
			FallbackMode:  FallbackModeNone,
			ClearBackupID: true,
		})
		require.NoError(t, err)
		require.Nil(t, got.BackupProxyID)
	})

	t.Run("UpdateProxy validates existing BackupProxyID when transitioning from none/direct into fallback_mode=proxy", func(t *testing.T) {
		for _, prevMode := range []string{FallbackModeNone, FallbackModeDirect} {
			t.Run("rejects subsite backup from "+prevMode, func(t *testing.T) {
				subBackupID := subProxy.ID
				row := &Proxy{
					ID:            11,
					Name:          "dormant-subsite-backup",
					Protocol:      "http",
					Host:          "row.example",
					Port:          8080,
					Status:        StatusActive,
					FallbackMode:  prevMode,
					BackupProxyID: &subBackupID,
				}
				repo := newMapProxyRepoStub(row, mainB, subProxy)
				svc := &adminServiceImpl{proxyRepo: repo}

				_, err := svc.UpdateProxy(ctx, row.ID, &UpdateProxyInput{FallbackMode: FallbackModeProxy})
				require.ErrorIs(t, err, ErrProxyNotFound)
				require.Zero(t, repo.updateCalls)
			})

			t.Run("allows valid main-site backup from "+prevMode, func(t *testing.T) {
				validBackupID := mainB.ID
				row := &Proxy{
					ID:            12,
					Name:          "dormant-main-backup",
					Protocol:      "http",
					Host:          "row2.example",
					Port:          8080,
					Status:        StatusActive,
					FallbackMode:  prevMode,
					BackupProxyID: &validBackupID,
				}
				repo := newMapProxyRepoStub(row, mainB, subProxy)
				svc := &adminServiceImpl{proxyRepo: repo}

				got, err := svc.UpdateProxy(ctx, row.ID, &UpdateProxyInput{FallbackMode: FallbackModeProxy})
				require.NoError(t, err)
				require.Equal(t, FallbackModeProxy, got.FallbackMode)
				require.Equal(t, 1, repo.updateCalls)
			})
		}
	})
}
