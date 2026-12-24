package service

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestValidateSubsiteScheduledUpstreamURL_ValidPublicHTTPS(t *testing.T) {
	t.Parallel()

	publicIPv4 := netip.MustParseAddr("93.184.216.34")
	publicIPv6 := netip.MustParseAddr("2606:2800:220:1:248:1893:25c8:1946")

	cases := []struct {
		name     string
		raw      string
		addrs    []netip.Addr
		expected string
	}{
		{
			name:     "public domain with trailing slash",
			raw:      "https://api.public-vendor.example/v1/",
			addrs:    []netip.Addr{publicIPv4},
			expected: "https://api.public-vendor.example/v1",
		},
		{
			name:     "public domain with explicit port and ipv6",
			raw:      "https://api.public-vendor.example:8443/v1",
			addrs:    []netip.Addr{publicIPv6},
			expected: "https://api.public-vendor.example:8443/v1",
		},
		{
			name:     "public domain with surrounding ascii spaces",
			raw:      "  https://api.public-vendor.example/v1/  ",
			addrs:    []netip.Addr{publicIPv4},
			expected: "https://api.public-vendor.example/v1",
		},
		{
			name:     "public ipv4 literal",
			raw:      "https://93.184.216.34/v1/",
			addrs:    nil,
			expected: "https://93.184.216.34/v1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
				if len(tc.addrs) == 0 {
					t.Fatalf("unexpected DNS lookup for %q", tc.raw)
				}
				return tc.addrs, nil
			})
			got, err := validateSubsiteScheduledUpstreamURL(ctx, tc.raw)
			require.NoError(t, err)
			require.Equal(t, tc.expected, got)
		})
	}
}

func TestValidateSubsiteScheduledUpstreamURL_FormatSchemeQueryFragmentAndCredentials(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		raw        string
		mustNotSee []string
	}{
		{
			name:       "http scheme domain",
			raw:        "http://api.insecure-vendor.example/v1",
			mustNotSee: []string{"api.insecure-vendor.example", "insecure-vendor"},
		},
		{
			name:       "http scheme public ip",
			raw:        "http://93.184.216.34/v1",
			mustNotSee: []string{"93.184.216.34"},
		},
		{
			name:       "non-http scheme",
			raw:        "ftp://files.secret-vendor.example/v1",
			mustNotSee: []string{"files.secret-vendor.example", "ftp"},
		},
		{
			name: "empty url",
			raw:  "   ",
		},
		{
			name:       "missing scheme",
			raw:        "api.noscheme.example/v1",
			mustNotSee: []string{"api.noscheme.example"},
		},
		{
			name:       "invalid port",
			raw:        "https://api.badport.example:99999/v1",
			mustNotSee: []string{"api.badport.example", "99999"},
		},
		{
			name:       "control character prefix",
			raw:        "\thttps://api.ctrl-vendor.example/v1",
			mustNotSee: []string{"api.ctrl-vendor.example"},
		},
		{
			name:       "backslash in url",
			raw:        "https://api.backslash.example\\v1",
			mustNotSee: []string{"api.backslash.example"},
		},
		{
			name:       "query string",
			raw:        "https://api.query-vendor.example/v1?token=secret-param",
			mustNotSee: []string{"api.query-vendor.example", "secret-param"},
		},
		{
			name:       "empty trailing query marker",
			raw:        "https://api.query-vendor.example/v1?",
			mustNotSee: []string{"api.query-vendor.example"},
		},
		{
			name:       "fragment",
			raw:        "https://api.frag-vendor.example/v1#internal-section",
			mustNotSee: []string{"api.frag-vendor.example", "internal-section"},
		},
		{
			name:       "empty trailing fragment marker",
			raw:        "https://api.frag-vendor.example/v1#",
			mustNotSee: []string{"api.frag-vendor.example"},
		},
		{
			name:       "embedded user and password",
			raw:        "https://alice:topsecret@api.cred-vendor.example/v1",
			mustNotSee: []string{"alice", "topsecret", "api.cred-vendor.example"},
		},
		{
			name:       "embedded username only",
			raw:        "https://alice@api.cred-vendor.example/v1",
			mustNotSee: []string{"alice", "api.cred-vendor.example"},
		},
		{
			name:       "empty userinfo marker",
			raw:        "https://@api.cred-vendor.example/v1",
			mustNotSee: []string{"api.cred-vendor.example"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
				t.Fatalf("DNS resolver must not be invoked before format/scheme validation for host %q", host)
				return nil, nil
			})
			got, err := validateSubsiteScheduledUpstreamURL(ctx, tc.raw)
			require.Empty(t, got)
			require.ErrorIs(t, err, errSubsiteUpstreamURLFormat)
			require.Equal(t, "account upstream base URL must use HTTPS without query, fragment, or embedded credentials", err.Error())
			require.NotErrorIs(t, err, errSubsiteUpstreamURLDNSFailed)
			require.NotErrorIs(t, err, errSubsiteUpstreamURLNotPublic)
			for _, secret := range tc.mustNotSee {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestValidateSubsiteScheduledUpstreamURL_DNSFailureAndTimeout(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		raw        string
		makeCtx    func() context.Context
		mustNotSee []string
	}{
		{
			name: "dns deadline exceeded",
			raw:  "https://slow-upstream.tenant-a.example/v1",
			makeCtx: func() context.Context {
				return urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
					return nil, context.DeadlineExceeded
				})
			},
			mustNotSee: []string{"slow-upstream", "tenant-a.example", "deadline"},
		},
		{
			name: "net dns timeout error",
			raw:  "https://flaky-dns.tenant-b.example/v1",
			makeCtx: func() context.Context {
				return urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
					return nil, &net.DNSError{
						Err:       "i/o timeout",
						Name:      host,
						Server:    "10.0.0.53:53",
						IsTimeout: true,
					}
				})
			},
			mustNotSee: []string{"flaky-dns", "tenant-b.example", "10.0.0.53", "i/o timeout"},
		},
		{
			name: "net dns nxdomain error",
			raw:  "https://missing-host.tenant-c.example/v1",
			makeCtx: func() context.Context {
				return urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
					return nil, &net.DNSError{
						Err:        "no such host",
						Name:       host,
						Server:     "10.0.0.53:53",
						IsNotFound: true,
					}
				})
			},
			mustNotSee: []string{"missing-host", "tenant-c.example", "10.0.0.53", "no such host"},
		},
		{
			name: "dns returns empty addresses",
			raw:  "https://empty-rr.tenant-d.example/v1",
			makeCtx: func() context.Context {
				return urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
					return nil, nil
				})
			},
			mustNotSee: []string{"empty-rr", "tenant-d.example"},
		},
		{
			name: "canceled caller context during lookup",
			raw:  "https://canceled.tenant-e.example/v1",
			makeCtx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return urlvalidator.WithResolver(ctx, func(lookupCtx context.Context, _ string) ([]netip.Addr, error) {
					return nil, lookupCtx.Err()
				})
			},
			mustNotSee: []string{"canceled", "tenant-e.example"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := validateSubsiteScheduledUpstreamURL(tc.makeCtx(), tc.raw)
			require.Empty(t, got)
			require.ErrorIs(t, err, errSubsiteUpstreamURLDNSFailed)
			require.Equal(t, "account upstream base URL DNS resolution failed or timed out", err.Error())
			require.NotErrorIs(t, err, errSubsiteUpstreamURLFormat)
			require.NotErrorIs(t, err, errSubsiteUpstreamURLNotPublic)
			for _, secret := range tc.mustNotSee {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestValidateSubsiteScheduledUpstreamURL_NonPublicLiteralAndResolvedIPs(t *testing.T) {
	t.Parallel()

	literalCases := []struct {
		name       string
		raw        string
		mustNotSee []string
	}{
		{name: "loopback ipv4", raw: "https://127.0.0.1/v1", mustNotSee: []string{"127.0.0.1"}},
		{name: "loopback ipv6", raw: "https://[::1]/v1", mustNotSee: []string{"::1"}},
		{name: "rfc1918 10/8", raw: "https://10.254.0.10/v1", mustNotSee: []string{"10.254.0.10"}},
		{name: "rfc1918 172.16/12", raw: "https://172.16.5.4/v1", mustNotSee: []string{"172.16.5.4"}},
		{name: "rfc1918 192.168/16", raw: "https://192.168.1.9/v1", mustNotSee: []string{"192.168.1.9"}},
		{name: "link-local metadata", raw: "https://169.254.169.254/latest/meta-data", mustNotSee: []string{"169.254.169.254"}},
		{name: "cgnat 100.64/10", raw: "https://100.64.0.1/v1", mustNotSee: []string{"100.64.0.1"}},
		{name: "cgnat cloud metadata", raw: "https://100.100.100.200/v1", mustNotSee: []string{"100.100.100.200"}},
		{name: "shorthand ipv4", raw: "https://127.1/v1", mustNotSee: []string{"127.1"}},
		{name: "hex ipv4", raw: "https://0x7f000001/v1", mustNotSee: []string{"0x7f000001"}},
		{name: "localhost", raw: "https://localhost/v1", mustNotSee: []string{"localhost"}},
		{name: "subdomain localhost", raw: "https://api.localhost/v1", mustNotSee: []string{"localhost"}},
	}

	for _, tc := range literalCases {
		t.Run("literal_"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
				t.Fatalf("DNS resolver must not be invoked for blocked literal/host %q", host)
				return nil, nil
			})
			got, err := validateSubsiteScheduledUpstreamURL(ctx, tc.raw)
			require.Empty(t, got)
			require.ErrorIs(t, err, errSubsiteUpstreamURLNotPublic)
			require.Equal(t, "account upstream base URL must resolve to a public address", err.Error())
			require.NotErrorIs(t, err, errSubsiteUpstreamURLFormat)
			require.NotErrorIs(t, err, errSubsiteUpstreamURLDNSFailed)
			for _, secret := range tc.mustNotSee {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}

	resolvedCases := []struct {
		name       string
		raw        string
		addrs      []netip.Addr
		mustNotSee []string
	}{
		{
			name:       "resolves to loopback",
			raw:        "https://rebind-loopback.secret.example/v1",
			addrs:      []netip.Addr{netip.MustParseAddr("127.0.0.1")},
			mustNotSee: []string{"rebind-loopback", "secret.example", "127.0.0.1"},
		},
		{
			name:       "resolves to rfc1918",
			raw:        "https://internal-gw.secret.example/v1",
			addrs:      []netip.Addr{netip.MustParseAddr("10.10.10.10")},
			mustNotSee: []string{"internal-gw", "secret.example", "10.10.10.10"},
		},
		{
			name:       "resolves to cgnat",
			raw:        "https://cgnat-gw.secret.example/v1",
			addrs:      []netip.Addr{netip.MustParseAddr("100.64.12.34")},
			mustNotSee: []string{"cgnat-gw", "secret.example", "100.64.12.34"},
		},
		{
			name:       "resolves to ipv6 ula",
			raw:        "https://ula-gw.secret.example/v1",
			addrs:      []netip.Addr{netip.MustParseAddr("fd00::1")},
			mustNotSee: []string{"ula-gw", "secret.example", "fd00::1"},
		},
		{
			name:       "resolves to mixed public and private",
			raw:        "https://mixed-rr.secret.example/v1",
			addrs:      []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.1")},
			mustNotSee: []string{"mixed-rr", "secret.example", "93.184.216.34", "10.0.0.1"},
		},
	}

	for _, tc := range resolvedCases {
		t.Run("resolved_"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
				return tc.addrs, nil
			})
			got, err := validateSubsiteScheduledUpstreamURL(ctx, tc.raw)
			require.Empty(t, got)
			require.ErrorIs(t, err, errSubsiteUpstreamURLNotPublic)
			require.Equal(t, "account upstream base URL must resolve to a public address", err.Error())
			require.NotErrorIs(t, err, errSubsiteUpstreamURLFormat)
			require.NotErrorIs(t, err, errSubsiteUpstreamURLDNSFailed)
			for _, secret := range tc.mustNotSee {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestSubsiteUpstreamValidationErrorPropagationInChanshuiAndRunner(t *testing.T) {
	t.Parallel()

	subID := int64(42)
	dnsTimeoutCtx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		return nil, &net.DNSError{Err: "i/o timeout", Name: host, Server: "10.0.0.53:53", IsTimeout: true}
	})
	privateDNSCtx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("100.64.0.9")}, nil
	})

	t.Run("chanshuiUpstreamForContext distinguishes dns timeout from non-public and format", func(t *testing.T) {
		t.Parallel()
		acc := &Account{
			ID:        101,
			SubsiteID: &subID,
			Type:      AccountTypeAPIKey,
			Platform:  PlatformOpenAI,
			Status:    StatusActive,
			Credentials: map[string]any{
				"api_key":  "fixture-subsite-token",
				"base_url": "https://upstream.tenant-dns.example/v1",
			},
		}

		_, _, _, err := chanshuiUpstreamForContext(dnsTimeoutCtx, acc, ChanshuiConfig{Protocol: "auto"})
		require.ErrorIs(t, err, errSubsiteUpstreamURLDNSFailed)
		require.NotContains(t, err.Error(), "tenant-dns.example")
		require.NotContains(t, err.Error(), "fixture-subsite-token")

		_, _, _, err = chanshuiUpstreamForContext(privateDNSCtx, acc, ChanshuiConfig{Protocol: "auto"})
		require.ErrorIs(t, err, errSubsiteUpstreamURLNotPublic)
		require.NotContains(t, err.Error(), "100.64.0.9")

		accHTTP := *acc
		accHTTP.Credentials = map[string]any{
			"api_key":  "fixture-subsite-token",
			"base_url": "http://upstream.tenant-http.example/v1",
		}
		_, _, _, err = chanshuiUpstreamForContext(dnsTimeoutCtx, &accHTTP, ChanshuiConfig{Protocol: "auto"})
		require.ErrorIs(t, err, errSubsiteUpstreamURLFormat)
		require.NotContains(t, err.Error(), "tenant-http.example")
	})

	t.Run("plain subsite scheduled runner records dns timeout message cleanly", func(t *testing.T) {
		t.Parallel()
		repo := newSubsiteScheduledPlanRepoMem()
		results := &scheduledQualityResultRepo{}
		subAcc := &Account{
			ID:        602,
			SubsiteID: &subID,
			Type:      AccountTypeAPIKey,
			Platform:  PlatformOpenAI,
			Status:    StatusActive,
			Credentials: map[string]any{
				"api_key":  "fixture-subsite-token",
				"base_url": "https://flaky-upstream.tenant-plain.example/v1",
			},
		}
		runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
			accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{602: subAcc}},
		}, nil, nil)
		plan := &ScheduledTestPlan{
			ID:                  7001,
			AccountID:           602,
			SubsiteID:           &subID,
			ModelID:             "gpt-5",
			Enabled:             true,
			CronExpression:      "*/15 * * * *",
			QualityCheckEnabled: false,
		}
		runner.runOnePlan(dnsTimeoutCtx, plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "failed", results.results[0].Status)
		require.Equal(t, errSubsiteUpstreamURLDNSFailed.Error(), results.results[0].ErrorMessage)
		require.NotContains(t, results.results[0].ErrorMessage, "tenant-plain.example")
		require.NotContains(t, results.results[0].ErrorMessage, "10.0.0.53")
	})

	t.Run("quality subsite scheduled runner records dns timeout message cleanly", func(t *testing.T) {
		t.Parallel()
		repo := newSubsiteScheduledPlanRepoMem()
		results := &scheduledQualityResultRepo{}
		subAcc := &Account{
			ID:        603,
			SubsiteID: &subID,
			Type:      AccountTypeAPIKey,
			Platform:  PlatformOpenAI,
			Status:    StatusActive,
			Credentials: map[string]any{
				"api_key":  "fixture-subsite-token",
				"base_url": "https://flaky-upstream.tenant-quality.example/v1",
			},
		}
		runner := NewScheduledTestRunnerService(repo, NewScheduledTestService(repo, results), &AccountTestService{
			accountRepo: &multiAccountRepoFake{accounts: map[int64]*Account{603: subAcc}},
		}, nil, nil)
		runner.chanshuiClient = newCustomUsageClient()
		runner.chanshuiClient.Transport = chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("must not submit audit when upstream DNS resolution fails")
			return nil, nil
		})
		plan := &ScheduledTestPlan{
			ID:                  7002,
			AccountID:           603,
			SubsiteID:           &subID,
			ModelID:             "gpt-5",
			Enabled:             true,
			CronExpression:      "*/30 * * * *",
			QualityCheckEnabled: true,
			QualityProvider:     QualityProviderChanshui,
			QualityConfig: ChanshuiConfig{
				BaseURL:  DefaultChanshuiBaseURL,
				Protocol: "auto",
				Timeout:  180,
			},
		}
		runner.runOnePlan(dnsTimeoutCtx, plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "unknown", results.results[0].Status)
		require.Equal(t, errSubsiteUpstreamURLDNSFailed.Error(), results.results[0].ErrorMessage)
		require.Zero(t, repo.globalCalls.Load())
		require.NotContains(t, results.results[0].ErrorMessage, "tenant-quality.example")
		require.NotContains(t, results.results[0].ErrorMessage, "10.0.0.53")
	})
}
