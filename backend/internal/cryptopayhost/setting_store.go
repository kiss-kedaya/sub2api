// Package cryptopayhost is the thin main-site host bridge that connects
// sub2api's concrete settings, Ent orders, payment fulfillment, and push
// notification services to the standalone internal/cryptopay domain module.
package cryptopayhost

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// SettingStore adapts *service.SettingService to the narrow cryptopay setting
// ports (SettingStore, AtomicSettingStore, NotifyingSettingStore, and
// DirectDBSettingStore) so internal/cryptopay never imports internal/service.
type SettingStore struct {
	settings *service.SettingService
}

var (
	_ cryptopay.SettingStore          = (*SettingStore)(nil)
	_ cryptopay.AtomicSettingStore    = (*SettingStore)(nil)
	_ cryptopay.NotifyingSettingStore = (*SettingStore)(nil)
	_ cryptopay.DirectDBSettingStore  = (*SettingStore)(nil)
)

// NewSettingStore returns a host-backed SettingStore over settings.
func NewSettingStore(settings *service.SettingService) *SettingStore {
	return &SettingStore{settings: settings}
}

func mapSettingError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, service.ErrSettingNotFound):
		return cryptopay.ErrSettingNotFound
	case errors.Is(err, service.ErrAtomicSettingUnavailable):
		return cryptopay.ErrAtomicSettingUnavailable
	default:
		return err
	}
}

func (s *SettingStore) GetCryptoSetting(ctx context.Context, key string) (string, error) {
	if s == nil {
		return "", nil
	}
	v, err := s.settings.GetRawSetting(ctx, key)
	return v, mapSettingError(err)
}

func (s *SettingStore) SetCryptoSetting(ctx context.Context, key, value string) error {
	if err := cryptopay.CheckWritable(); err != nil {
		return err
	}
	if s == nil {
		return errors.New("setting store unavailable")
	}
	return mapSettingError(s.settings.SetRawSetting(ctx, key, value))
}

func (s *SettingStore) GetCryptoSettingUncached(ctx context.Context, key string) (string, error) {
	if s == nil {
		return "", cryptopay.ErrAtomicSettingUnavailable
	}
	v, err := s.settings.GetRawSettingUncached(ctx, key)
	return v, mapSettingError(err)
}

func (s *SettingStore) CompareAndSwapCryptoSetting(ctx context.Context, key string, expected *string, value string) (bool, error) {
	if err := cryptopay.CheckWritable(); err != nil {
		return false, err
	}
	if s == nil {
		return false, cryptopay.ErrAtomicSettingUnavailable
	}
	changed, err := s.settings.CompareAndSwapRawSetting(ctx, key, expected, value)
	return changed, mapSettingError(err)
}

func (s *SettingStore) NotifyCryptoSettingChanged(ctx context.Context, key string) {
	if s == nil || s.settings == nil {
		return
	}
	s.settings.NotifyRawSettingChanged(ctx, key)
}

func (s *SettingStore) UsesPrimarySettingsTable() bool {
	return s != nil && s.settings != nil
}
