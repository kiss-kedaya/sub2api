package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadPricingDefaultsUseModelsDevAndAllowlist(t *testing.T) {
	resetViperWithJWTSecret(t)

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, DefaultPricingRemoteURL, cfg.Pricing.RemoteURL)
	require.Equal(t, "https://models.dev/api.json", cfg.Pricing.RemoteURL)
	require.Empty(t, cfg.Pricing.HashURL, "default models.dev source uses ETag conditional refresh instead of hash_url")
	require.Contains(t, cfg.Security.URLAllowlist.PricingHosts, "models.dev")
	require.Contains(t, cfg.Security.URLAllowlist.PricingHosts, "raw.githubusercontent.com")
}
