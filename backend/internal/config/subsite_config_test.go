//go:build unit

package config

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func setRequiredBaseConfigEnv(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET", "unit-test-jwt-secret-placeholder-value-32chars")
}

func TestSubsiteConfig_EnvBindingsAndDefaults(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	setRequiredBaseConfigEnv(t)

	t.Setenv("SUBSITE_EDGE_SECRET", "edge-secret-value-for-test")
	t.Setenv("SUBSITE_CNAME_TARGET", "CNAME.Example.COM.")
	t.Setenv("SUBSITE_RESERVED_DOMAINS", "example.com,api.example.com")
	t.Setenv("SUBSITE_TLS_CERT_RATE_PER_DOMAIN_PER_DAY", "7")
	t.Setenv("SUBSITE_TLS_CERT_GLOBAL_PER_MINUTE", "25")

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, "edge-secret-value-for-test", cfg.Subsite.EdgeSecret)
	require.Equal(t, "cname.example.com", cfg.Subsite.CnameTarget)
	require.Equal(t, []string{"example.com", "api.example.com"}, cfg.Subsite.ReservedDomains)
	require.Equal(t, 7, cfg.Subsite.TLSCertRatePerDomainPerDay)
	require.Equal(t, 25, cfg.Subsite.TLSCertGlobalPerMinute)
}

func TestSubsiteConfig_Defaults(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	setRequiredBaseConfigEnv(t)

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, "", cfg.Subsite.EdgeSecret)
	require.Equal(t, "", cfg.Subsite.CnameTarget)
	require.Empty(t, cfg.Subsite.ReservedDomains)
	require.Equal(t, 5, cfg.Subsite.TLSCertRatePerDomainPerDay)
	require.Equal(t, 10, cfg.Subsite.TLSCertGlobalPerMinute)
}

func TestSubsiteConfig_ValidateBounds(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	setRequiredBaseConfigEnv(t)

	cfg, err := Load()
	require.NoError(t, err)
	cfg.Subsite.TLSCertRatePerDomainPerDay = -1
	require.Error(t, cfg.Validate())

	cfg.Subsite.TLSCertRatePerDomainPerDay = 5
	cfg.Subsite.TLSCertGlobalPerMinute = 10001
	require.Error(t, cfg.Validate())
}
