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

func TestSubsiteConfig_DualEdgeSecretRotation(t *testing.T) {
	t.Run("env binds primary and previous secrets", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		setRequiredBaseConfigEnv(t)

		t.Setenv("SUBSITE_EDGE_SECRET", "  new-primary-secret  ")
		t.Setenv("SUBSITE_EDGE_SECRET_PREVIOUS", "  old-previous-secret  ")

		cfg, err := Load()
		require.NoError(t, err)
		require.Equal(t, "new-primary-secret", cfg.Subsite.EdgeSecret)
		require.Equal(t, "old-previous-secret", cfg.Subsite.EdgeSecretPrevious)
		secrets := cfg.Subsite.EdgeSecrets()
		require.Equal(t, []string{"new-primary-secret", "old-previous-secret"}, secrets)
		require.True(t, MatchSubsiteEdgeSecrets("new-primary-secret", secrets))
		require.True(t, MatchSubsiteEdgeSecrets("old-previous-secret", secrets))
		require.False(t, MatchSubsiteEdgeSecrets("wrong-secret", secrets))
		require.False(t, MatchSubsiteEdgeSecrets("", secrets))
	})

	t.Run("opaque secret containing commas is never split", func(t *testing.T) {
		cfg := SubsiteConfig{
			EdgeSecret:         "sec-part1,sec-part2",
			EdgeSecretPrevious: "sec-prev,part2",
		}
		secrets := cfg.EdgeSecrets()
		require.Equal(t, []string{"sec-part1,sec-part2", "sec-prev,part2"}, secrets)
		require.True(t, MatchSubsiteEdgeSecrets("sec-part1,sec-part2", secrets))
		require.True(t, MatchSubsiteEdgeSecrets("sec-prev,part2", secrets))
		require.False(t, MatchSubsiteEdgeSecrets("sec-part1", secrets))
		require.False(t, MatchSubsiteEdgeSecrets("sec-part2", secrets))
		require.False(t, MatchSubsiteEdgeSecrets("sec-prev", secrets))
	})

	t.Run("identical primary and previous secrets deduplicated", func(t *testing.T) {
		cfg := SubsiteConfig{
			EdgeSecret:         "same-secret",
			EdgeSecretPrevious: "same-secret",
		}
		require.Equal(t, []string{"same-secret"}, cfg.EdgeSecrets())
	})

	t.Run("previous secret alone still counts as configured", func(t *testing.T) {
		cfg := SubsiteConfig{
			EdgeSecret:         "",
			EdgeSecretPrevious: "prev-only",
		}
		require.Equal(t, []string{"prev-only"}, cfg.EdgeSecrets())
		require.True(t, MatchSubsiteEdgeSecrets("prev-only", cfg.EdgeSecrets()))
	})

	t.Run("validate rejects whitespace-only edge secrets while allowing empty", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		setRequiredBaseConfigEnv(t)

		cfg, err := Load()
		require.NoError(t, err)
		require.NoError(t, cfg.Validate())

		cfg.Subsite.EdgeSecret = "   \t  "
		require.Error(t, cfg.Validate())

		cfg.Subsite.EdgeSecret = "valid-secret"
		cfg.Subsite.EdgeSecretPrevious = "   "
		require.Error(t, cfg.Validate())

		cfg.Subsite.EdgeSecretPrevious = ""
		require.NoError(t, cfg.Validate())
	})
}
