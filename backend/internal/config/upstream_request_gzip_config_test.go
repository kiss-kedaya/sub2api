package config

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestLoadUpstreamRequestGzipDefaults(t *testing.T) {
	resetViperWithJWTSecret(t)

	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Gateway.UpstreamRequestGzipAuto)
	require.Empty(t, cfg.Gateway.UpstreamRequestGzipHosts)
	require.Equal(t, 4096, cfg.Gateway.UpstreamRequestGzipMinBytes)
}

func TestLoadUpstreamRequestGzipFromEnvironment(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("GATEWAY_UPSTREAM_REQUEST_GZIP_AUTO", "false")
	t.Setenv("GATEWAY_UPSTREAM_REQUEST_GZIP_HOSTS", " 198.51.100.10:18080 , api.example.com , ")
	t.Setenv("GATEWAY_UPSTREAM_REQUEST_GZIP_MIN_BYTES", "8192")

	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.UpstreamRequestGzipAuto)
	require.Equal(t, []string{"198.51.100.10:18080", "api.example.com"}, cfg.Gateway.UpstreamRequestGzipHosts)
	require.Equal(t, 8192, cfg.Gateway.UpstreamRequestGzipMinBytes)
}

func TestLoadUpstreamRequestGzipAutoEnabledExplicitlyFromEnvironment(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("GATEWAY_UPSTREAM_REQUEST_GZIP_AUTO", "true")

	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Gateway.UpstreamRequestGzipAuto)
}

func TestLoadUpstreamRequestGzipFromYAML(t *testing.T) {
	resetViperWithJWTSecret(t)
	viper.Set("gateway.upstream_request_gzip_auto", false)
	viper.Set("gateway.upstream_request_gzip_hosts", []string{" relay.example.org ", "203.0.113.5:8443"})
	viper.Set("gateway.upstream_request_gzip_min_bytes", 2048)

	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.UpstreamRequestGzipAuto)
	require.Equal(t, []string{"relay.example.org", "203.0.113.5:8443"}, cfg.Gateway.UpstreamRequestGzipHosts)
	require.Equal(t, 2048, cfg.Gateway.UpstreamRequestGzipMinBytes)
}

func TestValidateUpstreamRequestGzipRejectsNegativeMinBytes(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)

	cfg.Gateway.UpstreamRequestGzipMinBytes = -1
	require.ErrorContains(t, cfg.Validate(), "upstream_request_gzip_min_bytes")
}
