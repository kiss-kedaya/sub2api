package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeAccountUpstreamHostFilter(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "   ", want: ""},
		{name: "default sentinel", in: "__default__", want: AccountListUpstreamHostDefaultFilter},
		{name: "default sentinel mixed case", in: " __DEFAULT__ ", want: AccountListUpstreamHostDefaultFilter},
		{name: "bare host", in: "API.Relay.Example.COM.", want: "api.relay.example.com"},
		{name: "bare host with port", in: "Relay.Example.com:8443", want: "relay.example.com:8443"},
		{name: "https URL strips default 443 and path", in: "https://API.Relay.Example.COM:443/v1/chat", want: "api.relay.example.com"},
		{name: "http URL strips default 80", in: "http://relay.example.com:80/v1", want: "relay.example.com"},
		{name: "https URL keeps custom port", in: "https://relay.example.com:8443/v1", want: "relay.example.com:8443"},
		{name: "ipv6 URL", in: "https://[::1]:8443/v1", want: "[::1]:8443"},
		{name: "rejects unsupported scheme", in: "ftp://relay.example.com", want: ""},
		{name: "rejects whitespace injection", in: "relay.example.com OR 1=1", want: ""},
		{name: "rejects bare path", in: "relay.example.com/v1", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, NormalizeAccountUpstreamHostFilter(tc.in))
		})
	}
}

func TestAccountListUpstreamHostContextRoundTrip(t *testing.T) {
	require.Equal(t, "", AccountListUpstreamHostFromContext(context.Background()))

	ctx := WithAccountListUpstreamHost(context.Background(), "https://API.Relay.Example.COM:443/v1")
	require.Equal(t, "api.relay.example.com", AccountListUpstreamHostFromContext(ctx))

	ctxDefault := WithAccountListUpstreamHost(context.Background(), "__default__")
	require.Equal(t, AccountListUpstreamHostDefaultFilter, AccountListUpstreamHostFromContext(ctxDefault))

	ctxInvalid := WithAccountListUpstreamHost(context.Background(), "bad host value")
	require.Equal(t, "", AccountListUpstreamHostFromContext(ctxInvalid))

	ctxCleared := WithoutAccountListUpstreamHost(ctx)
	require.Equal(t, "", AccountListUpstreamHostFromContext(ctxCleared))
}

func TestBuildAccountUpstreamHostSummaries(t *testing.T) {
	items := BuildAccountUpstreamHostSummaries(map[string]int64{
		"https://user:pass@RELAY-A.example.com:443/v1?x=1": 2,
		"relay-a.example.com":                              3,
		"relay-b.example.com:8443":                         5,
		"alpha.example.com":                                5,
		"":                                                 4,
		"__DEFAULT__":                                      2,
		"invalid host with spaces":                         1,
		"ignored-zero.example.com":                         0,
	})

	require.Equal(t, []AccountUpstreamHostSummary{
		{Key: "alpha.example.com", Host: "alpha.example.com", IsDefault: false, AccountCount: 5},
		{Key: "relay-a.example.com", Host: "relay-a.example.com", IsDefault: false, AccountCount: 5},
		{Key: "relay-b.example.com:8443", Host: "relay-b.example.com:8443", IsDefault: false, AccountCount: 5},
		{Key: AccountListUpstreamHostDefaultFilter, Host: "", IsDefault: true, AccountCount: 7},
	}, items)
}
