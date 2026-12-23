package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadPricingDefaultsUseModelsDevAndAllowlist(t *testing.T) {
	resetViperWithJWTSecret(t)
	emptyCfg := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(emptyCfg, []byte("{}\n"), 0o600))
	t.Setenv("CONFIG_FILE", emptyCfg)
	t.Setenv("PRICING_REMOTE_URL", "")
	t.Setenv("PRICING_OPENROUTER_DECISIONS_URL", "")
	t.Setenv("PRICING_HASH_URL", "")
	t.Setenv("SECURITY_URL_ALLOWLIST_ENABLED", "")
	t.Setenv("SECURITY_URL_ALLOWLIST_PRICING_HOSTS", "")

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, DefaultPricingRemoteURL, cfg.Pricing.RemoteURL)
	require.Equal(t, "https://models.dev/api.json", cfg.Pricing.RemoteURL)
	require.Equal(t, DefaultPricingOpenRouterDecisionsURL, cfg.Pricing.OpenRouterDecisionsURL)
	require.Empty(t, cfg.Pricing.HashURL, "default models.dev source uses ETag conditional refresh instead of hash_url")
	require.Contains(t, cfg.Security.URLAllowlist.PricingHosts, "models.dev")
	require.Contains(t, cfg.Security.URLAllowlist.PricingHosts, "raw.githubusercontent.com")
	require.Contains(t, cfg.Security.URLAllowlist.PricingHosts, "openrouter.ai")
}
