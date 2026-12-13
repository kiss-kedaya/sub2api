//go:build unit

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

type invoiceCompatSettingRepo struct {
	mu   sync.RWMutex
	vals map[string]string
}

func newInvoiceCompatSettingRepo() *invoiceCompatSettingRepo {
	return &invoiceCompatSettingRepo{vals: map[string]string{}}
}

func (r *invoiceCompatSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.vals[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *invoiceCompatSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.vals[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *invoiceCompatSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vals[key] = value
	return nil
}

func (r *invoiceCompatSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *invoiceCompatSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range settings {
		r.vals[k] = v
	}
	return nil
}

func (r *invoiceCompatSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.vals))
	for k, v := range r.vals {
		out[k] = v
	}
	return out, nil
}

func (r *invoiceCompatSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.vals, key)
	return nil
}

func TestSettingServiceGetPublicSettingsInvoiceInheritsOnSubsitesAndRespectsGuards(t *testing.T) {
	settingRepo := newInvoiceCompatSettingRepo()
	settingSvc := NewSettingService(settingRepo, nil)
	ctx := context.Background()
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 42, Domain: "sub.example.com", Status: SubsiteStatusActive})

	// Default OFF on both main site and active subsite.
	pubDefault, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.False(t, pubDefault.InvoiceEnabled)

	pubSubDefault, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.True(t, pubSubDefault.TenantIsolated)
	require.False(t, pubSubDefault.InvoiceEnabled)

	// Enabled on platform -> true on both main site and active subsite.
	require.NoError(t, settingRepo.Set(ctx, SettingKeyInvoiceEnabled, "true"))
	pubMain, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.True(t, pubMain.InvoiceEnabled)

	pubSub, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.True(t, pubSub.TenantIsolated)
	require.True(t, pubSub.InvoiceEnabled, "active subsites must inherit platform invoice_enabled")
	require.Nil(t, pubSub.SubsiteID)
	require.Empty(t, pubSub.SubsiteDomain)

	// DelegatePayments=true nodes must still hide invoice entrypoints on both main and subsite hosts.
	delegatedSvc := NewSettingService(settingRepo, &config.Config{Server: config.ServerConfig{DelegatePayments: true}})
	pubDelegated, err := delegatedSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.False(t, pubDelegated.InvoiceEnabled)

	pubDelegatedSub, err := delegatedSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, pubDelegatedSub.InvoiceEnabled)
}

func TestInvoiceServiceCompatBridge_SettingsCallbackAndSubsiteGuard(t *testing.T) {
	ctx := context.Background()
	settingRepo := newInvoiceCompatSettingRepo()
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	var onUpdateCalls, listenerCalls atomic.Int64
	settingSvc.SetOnUpdateCallback(func() { onUpdateCalls.Add(1) })
	settingSvc.SubscribeSettingsChange(func() { listenerCalls.Add(1) })

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := NewInvoiceService(nil, settingRepo, settingSvc, nil, nil, encKey)

	item := "云算力技术服务费"
	_, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{DefaultItem: &item})
	require.NoError(t, err)
	require.Equal(t, int64(1), onUpdateCalls.Load())
	require.Equal(t, int64(1), listenerCalls.Load())

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 99, Status: SubsiteStatusActive})
	_, err = svc.GetUserOptions(subCtx, 7)
	require.ErrorIs(t, err, ErrInvoiceDisabled)
}
