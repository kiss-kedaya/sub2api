package repository

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstreamTransportConfiguresSharedTLSSessionCache(t *testing.T) {
	settings := defaultPoolSettings(nil)
	tr1, err := buildUpstreamTransportWithPolicy(settings, nil, upstreamProtocolModeDefault, false)
	require.NoError(t, err)
	tr2, err := buildUpstreamTransportWithPolicy(settings, nil, upstreamProtocolModeOpenAIH2, false)
	require.NoError(t, err)

	require.NotNil(t, tr1.TLSClientConfig)
	require.NotNil(t, tr2.TLSClientConfig)
	require.NotSame(t, tr1.TLSClientConfig, tr2.TLSClientConfig, "each transport must own its tls.Config struct")
	require.Same(t, sharedUpstreamTLSSessionCache, tr1.TLSClientConfig.ClientSessionCache)
	require.Same(t, sharedUpstreamTLSSessionCache, tr2.TLSClientConfig.ClientSessionCache)

	noReuse, err := buildUpstreamTransportWithPolicy(settings, nil, upstreamProtocolModeOpenAIH1NoReuse, false)
	require.NoError(t, err)
	require.Nil(t, noReuse.TLSClientConfig, "no-reuse harvest transport must not cache TLS sessions across rotating egress IPs")
}

func TestHTTPUpstreamResolvePoolSettingsFloorsIdleConnsPerHostAtFour(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
		},
	}
	svc := &httpUpstreamService{cfg: cfg}

	for _, conc := range []int{1, 2, 3} {
		settings := svc.resolvePoolSettings(config.ConnectionPoolIsolationAccount, conc)
		require.Equal(t, conc, settings.maxConnsPerHost)
		require.Equal(t, 4, settings.maxIdleConnsPerHost)
		require.Equal(t, 4, settings.maxIdleConns)
	}

	settingsHigh := svc.resolvePoolSettings(config.ConnectionPoolIsolationAccount, 12)
	require.Equal(t, 12, settingsHigh.maxConnsPerHost)
	require.Equal(t, 12, settingsHigh.maxIdleConnsPerHost)
	require.Equal(t, 12, settingsHigh.maxIdleConns)
}
